// Package ui is the k9s-style terminal UI (aw tui). It holds no state of its own: everything
// comes from a Backend, which the CLI builds on top of tmux and .aw/ (D21).
package ui

import (
	"agent-watch/internal/coxswain"
	"os/exec"
	"strconv"
	"time"

	"agent-watch/internal/plan"
	"agent-watch/internal/task"
	"agent-watch/internal/usage"
)

// AgentRow is one agent as the agents view shows it.
type AgentRow struct {
	Name, Persona string
	State         string // running | exited | stopped | orphan
	Status        string // hook status: busy | idle | waiting | error, or ""
	Alert         string // the watcher's alert, e.g. "stalled 25m", or "" (D53)
	Task          string // the agent's current task, or ""
	Model         string
	Runtime       string // effective runtime, "claude-code (fallback)" when it fell back
	Unread        int
	ExitStatus    int
	Activity      time.Time
	Restarts      int       // starts in sessions.jsonl minus one; -1 = unknown (D83)
	Started       time.Time // the last start; zero = unknown
	// Tokens, Cost and CostKnown are today's usage; the agents view fills them from Snapshot.Turns.
	Tokens    int64
	Cost      float64
	CostKnown bool
	Rate      float64 // tokens per minute now (usage.Rate), filled as Tokens is (D222)
	// ContextWindow is the context window of a running local agent's model, in tokens; 0 = unknown (D224).
	ContextWindow int64
}

// MailRow is one message in one mailbox.
type MailRow struct {
	Box, ID, From, Subject, Kind, Task string
	Root                               string // the thread's first message ID (D42)
	To                                 []string
	Date                               time.Time
	Seen, Flagged                      bool
}

// OlderMail is how much of a mailbox a Snapshot leaves out, and how much of that is unread (D218).
type OlderMail struct{ N, Unread int }

// Snapshot is everything the views show: Load's fields, and Turns when they have been read.
type Snapshot struct {
	Project string
	Agents  []AgentRow
	Tasks   []*task.Task // by number
	// AwAssigns and AwMerges: the watcher makes these moves by aw's rules ([auto] assign, merge; D265).
	AwAssigns, AwMerges bool
	Mail                []MailRow            // the newest of each mailbox
	MailOlder           map[string]OlderMail // the rest, by mailbox; a mailbox listed whole isn't in it
	WatcherUp           bool
	Plans               []*plan.Plan // plan and backlog documents (D64)
	Turns               []usage.Turn // model turns of the sessions aw started (D70); from Backend.Turns, not Load
	BurnAlert           int          // tokens per minute per agent; above it a row shows burning (D78); 0 = off
	// ContextHandoff is the % of its context at which the watcher asks an agent for a hand-off; 0 = off (D224).
	ContextHandoff int
	Personas       []PersonaRow // every persona the project knows (D79)
	Nudges         []NudgeRow   // the watcher's view of each agent's mail (D82)
	// coxswain (D98): Coxswain is the context ("" = not configured); LoopsErr is why Loops is stale.
	Coxswain string
	Loops    []coxswain.Loop
	LoopsErr string
	// LoopsLoading: no list has answered yet, so an empty Loops says nothing. LoopsBusy: a list is
	// under way, and AwaitLoops waits for it (D228).
	LoopsLoading, LoopsBusy bool
	// ConfigErr is why an edit to aw.toml wasn't applied: the TUI keeps the last good config (D114).
	ConfigErr string
	// Problems are the doctor's findings, worst first (D132): duplicate teams, a damaged state.
	Problems []string
	// Projects are the agent-watch projects on this machine, this one included (D134).
	Projects []ProjectRow
	// Endpoints are the serving endpoints the running agents use, by name (D152).
	Endpoints []EndpointRow
	// Queue is the remote agents' queued tasks in the dispatcher's order, with why each waits (D167).
	Queue []QueueRow
	// AfterUnblock is what aw does next with a blocked task once it is unblocked, by task, where that
	// is known (D244).
	AfterUnblock map[string]string
	// Decisions are what only the human can decide (D198), as last worked out by the summary or
	// aw decisions.
	Decisions []DecisionRow
	// Lessons are the lessons in .aw/lessons (D203).
	Lessons []LessonRow
}

// LessonRow is one lesson in :lessons (D203).
type LessonRow struct {
	ID, State, Target, By, Age, Summary string
}

// DecisionRow is one decision in :decisions (D198): its kind, age, what it is and the command.
type DecisionRow struct {
	Kind, Age, Text, Command, Key string
}

// QueueRow is one task queued for a remote agent (D167): aw queue's row and :queue's.
type QueueRow struct {
	Position int    `json:"position"`
	ID       string `json:"id"`
	Mark     string `json:"-"` // the ID's priority mark, as in aw task list (D163)
	Priority string `json:"priority,omitempty"`
	Title    string `json:"title"`
	Owner    string `json:"owner"`
	State    string `json:"state"`
	Why      string `json:"why"` // the watcher's wait reason, or next / queued when none is recorded
}

// Pos is the row's place in the queue, or "-" for a task waiting outside it (D187).
func (q QueueRow) Pos() string {
	if q.Position == 0 {
		return "-"
	}
	return strconv.Itoa(q.Position)
}

// EndpointRow is one serving endpoint: its slots and the running agents on it (D151, D152).
type EndpointRow struct {
	Name  string
	Slots int  // concurrent requests it takes well; 0 = no limit
	Local bool // served from a loopback, private or .local address
	// Agents are the running agents on it, Busy those reporting busy, and Held those whose mail
	// or work nudge the watcher is holding back, with why. All sorted.
	Agents, Busy []string
	Held         map[string]string
}

// ProjectRow is one agent-watch project: one the user has used, or one with a team running.
type ProjectRow struct {
	Name, Root, Home string
	Agents, Running  int // agents in its config, and how many of them are running
	WatcherUp        bool
	Current          bool   // the project the TUI is showing
	Err              string // why it couldn't be read; it can't be switched to
}

// PersonaRow is one persona definition.
type PersonaRow struct {
	Name, Runtime, Model, Workspace string
	Caps                            []string
}

// NudgeRow is what the watcher has and hasn't told an agent about.
type NudgeRow struct {
	Agent        string
	Queued, Told int // unread messages not yet nudged / already nudged
	LastWake     string
	LastWakeAt   time.Time
}

// Backend is the TUI's only way to read or change anything.
type Backend interface {
	// Load returns the snapshot without its Turns. It must be quick: the first view waits for it.
	Load() (Snapshot, error)
	// Turns reads the harness transcripts, in time order; the first read of a big project takes many
	// seconds. A later call may return the same turns again, so the UI doesn't change them (T-44).
	// It must not hold up Load, which runs beside it (T-4).
	Turns() ([]usage.Turn, error)
	Capture(agent string, lines int) (string, error)
	Prompt(agent, text string) error
	Kill(agent string) error
	// Start starts a stopped agent; a running one is an error (D148).
	Start(agent string) error
	Restart(agent string) error
	Attach(agent string) (*exec.Cmd, error)
	// Terminal is the command that shows the human's shell, starting it if none runs (D247).
	Terminal() (*exec.Cmd, error)
	// Describe returns a kubectl-describe style text. kind is agent, task or mail;
	// for mail the id is "<box>/<message id>".
	Describe(kind, id string) (string, error)
	// Open returns a message's text. It marks the message read only in the human's mailbox (D26).
	Open(box, id string) (string, error)
	// Send sends mail from the human (D35).
	Send(m Outgoing) error
	// Reply replies from the human's mailbox to message id in box (D36: box must be human).
	Reply(box, id, kind, body string) error
	// Assign, Block, FromBlocked and Diff act on a task as the human (D37).
	Assign(id, owner, reviewer string) error
	Block(id, note string) error
	// FromBlocked does one of the things the human can do with a blocked task (D244), and says what
	// came of it. It does nothing if the task has changed since x.Events.
	FromBlocked(x BlockedAction) (string, error)
	// BlockReason is the whole reason a task is blocked when its history has only the start, else "".
	BlockReason(id string) (string, error)
	Diff(id string) (string, error)
	// SetSeen, SetFlagged and Delete change one message in any mailbox (D41).
	SetSeen(box, id string, seen bool) error
	SetFlagged(box, id string, flagged bool) error
	Delete(box, id string) error
	// OlderMail makes the next Load list more of box's mail, or of every mailbox's with "" (D218).
	OlderMail(box string) error
	// Thread is the conversation of message id: box's view (inbox and sent), or with box ""
	// the whole conversation across every mailbox (D42).
	Thread(box, id string) (string, error)
	// PlanTask makes a task from a plan's slice, as the human (D66). PlanFile is a plan's text.
	PlanTask(plan, slice string) error
	PlanFile(path string) (string, error)
	// Edit returns the editor command for a persona (name) or the config (D88).
	Edit(kind, name string) (*exec.Cmd, error)
	// Loop runs kubectl-cox <args...> for a Loop and returns its output (D99).
	Loop(ns, name string, args ...string) (string, error)
	// AwaitLoops returns when the list of Loops under way, if there is one, has ended. The next Load
	// has its Loops (D228).
	AwaitLoops()
	// Switch makes the backend show the project whose .aw is home (D134).
	Switch(home string) error
	// SetHarness switches an agent to "<runtime> [model]", or back to its persona's harnesses
	// with "" (D135), restarting it if it runs; with handoff, after the agent's hand-off (D136).
	// It returns what happened.
	SetHarness(agent, harness string, handoff bool) (string, error)
	// SaveHarness writes an agent's switched harness into aw.toml as its own (D139).
	SaveHarness(agent string) (string, error)
}

// What the human can do with a blocked task (D244).
const (
	Unblock   = "unblock"
	Answer    = "answer"   // amend it with Text, then unblock it
	Reassign  = "reassign" // to Owner, and Reviewer unless empty; it stays blocked
	WaitFor   = "wait"     // for Text; it stays blocked
	CloseTask = "close"    // because of Text
)

// BlockedAction is one of those for task ID, whose history had Events entries when the human looked.
type BlockedAction struct {
	ID, Do                string
	Events                int
	Text, Owner, Reviewer string
}

// Outgoing is a new message from the human.
type Outgoing struct {
	To                        []string
	Subject, Kind, Task, Body string
}
