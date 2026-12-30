package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"agent-watch/internal/mail"
	"agent-watch/internal/task"
)

// taskGuard makes mail about a task move it (or be refused) atomically with delivery.
func taskGuard(b *task.Board) func(*mail.Message, func() error) error {
	return func(m *mail.Message, deliver func() error) error {
		if m.Task == "" {
			return deliver()
		}
		if err := b.OnMail(m.From, m.Task, m.Kind, m.Subject, deliver); err != nil {
			return fmt.Errorf("not sent: %w", err)
		}
		return nil
	}
}

func taskCmd(d Deps) *cobra.Command {
	c := &cobra.Command{Use: "task", Short: "Create, assign and track tasks"}
	c.AddCommand(taskNewCmd(d), taskReportCmd(d), taskListCmd(d), taskMineCmd(d), taskShowCmd(d),
		taskAssignCmd(d), taskStartCmd(d), taskBlockCmd(d), taskUnblockCmd(d), taskCloseCmd(d), taskAmendCmd(d), taskWaitCmd(d), taskNoteCmd(d), taskAcceptCmd(d), taskNextCmd(d))
	return c
}

// caller loads the project and returns who is running the command.
func (d Deps) caller() (*project, string, error) {
	p, err := d.load()
	if err != nil {
		return nil, "", err
	}
	me, err := d.me(p)
	return p, me, err
}

// require checks that me may use capability. The human may do everything.
func require(p *project, me, capability string) error {
	if me == mail.Human {
		return nil
	}
	a, _ := p.Config.Agent(me)
	if a.Persona.Has(capability) {
		return nil
	}
	return fmt.Errorf("%s (%s) doesn't have the %s capability", me, a.Persona.Name, capability)
}

// managed is a task.manage command on one task.
func managed(d Deps, use, short string, run func(p *project, me string, args []string) (string, error)) *cobra.Command {
	return &cobra.Command{
		Use: use, Short: short, Args: cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			p, me, err := d.caller()
			if err != nil {
				return err
			}
			if err := require(p, me, "task.manage"); err != nil {
				return err
			}
			out, err := run(p, me, args)
			if err != nil {
				return err
			}
			fmt.Fprintln(cmd.OutOrStdout(), out)
			return nil
		},
	}
}

func taskNewCmd(d Deps) *cobra.Command {
	var title, msg, spec, priority string
	var after []string
	c := &cobra.Command{
		Use: "new", Short: "Create a task (task.manage)", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			p, me, err := d.caller()
			if err != nil {
				return err
			}
			if err := require(p, me, "task.manage"); err != nil {
				return err
			}
			t, err := p.Tasks.New(me, task.Task{Title: title, Spec: spec, Priority: priority, After: after, Body: msg})
			if err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "created %s: %s\n", t.ID, t.Title)
			return nil
		},
	}
	c.Flags().StringVarP(&title, "subject", "s", "", "title (one line)")
	c.Flags().StringVarP(&msg, "message", "m", "", "description and acceptance criteria")
	c.Flags().StringVar(&spec, "spec", "", "path to the spec")
	c.Flags().StringVar(&priority, "priority", "", "urgent, normal (the default) or low")
	c.Flags().StringSliceVar(&after, "after", nil, "tasks that must be merged before aw assigns this one by itself, e.g. T-1,T-2")
	return c
}

func taskReportCmd(d Deps) *cobra.Command {
	var title, msg, parent string
	var checks []string
	c := &cobra.Command{
		Use: "report", Short: "File a bug against a task (task.report)", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			p, me, err := d.caller()
			if err != nil {
				return err
			}
			if err := require(p, me, "task.report"); err != nil {
				return err
			}
			text, err := withChecks(msg, checks)
			if err != nil {
				return err
			}
			t, err := p.Tasks.Report(me, parent, task.Task{Title: title, Body: text})
			if err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "created bug %s for %s: %s\n", t.ID, parent, t.Title)
			return nil
		},
	}
	c.Flags().StringVarP(&title, "subject", "s", "", "title (one line)")
	c.Flags().StringVarP(&msg, "message", "m", "", "steps to reproduce, expected vs actual, failing test")
	c.Flags().StringArrayVar(&checks, "check", nil, "a command that fails because of the bug and can run unattended: it goes into the bug's text, and isn't run (repeatable)")
	c.Flags().StringVar(&parent, "for", "", "the task that failed (required)")
	c.MarkFlagRequired("for")
	return c
}

func taskAssignCmd(d Deps) *cobra.Command {
	var reviewer string
	c := managed(d, "assign <id> <agent>", "Assign a task and mail its new owner (task.manage)",
		func(p *project, me string, args []string) (string, error) {
			if len(args) != 2 {
				return "", fmt.Errorf("usage: aw task assign <id> <agent>")
			}
			return assignTask(p, me, args[0], args[1], reviewer)
		})
	c.Flags().StringVar(&reviewer, "reviewer", "", "reviewer agent")
	return c
}

// Remote is the owner that aw task assign resolves to one of the project's remote agents (D163).
const Remote = "@remote"

// pickRemote is the remote agent (runtime = "coxswain") owning the fewest open tasks, ties going
// to config order. Task id itself isn't counted, so reassigning it doesn't weigh against its owner.
func pickRemote(p *project, id string) (string, error) {
	all, err := p.Tasks.List()
	if err != nil {
		return "", err
	}
	open := map[string]int{}
	for _, t := range all {
		if t.Open() && t.ID != id {
			open[t.Owner]++
		}
	}
	best := ""
	for _, a := range p.Config.Agents {
		if a.Remote() && (best == "" || open[a.Name] < open[best]) {
			best = a.Name
		}
	}
	if best == "" {
		return "", fmt.Errorf("no remote agents: add one with runtime = \"coxswain\"")
	}
	return best, nil
}

// assignTask assigns a task and mails its new owner. aw task assign and the TUI's a share it (D37).
// An owner of @remote is resolved to a remote agent first (D163).
func assignTask(p *project, me, id, owner, reviewer string) (string, error) {
	return assignOn(p, p.Tasks, me, id, owner, reviewer)
}

// assignOn is assignTask on b, the project's board or one that checks the task first (D244).
func assignOn(p *project, b *task.Board, me, id, owner, reviewer string) (string, error) {
	via := ""
	if owner == Remote {
		picked, err := pickRemote(p, id)
		if err != nil {
			return "", err
		}
		owner, via = picked, " (@remote)"
	}
	for _, who := range []string{owner, reviewer} {
		if _, ok := p.Config.Agent(who); who != "" && !ok {
			return "", fmt.Errorf("%q is not an agent in this project", who)
		}
	}
	t, err := b.Assign(me, id, owner, reviewer)
	if err != nil {
		return "", err
	}
	_, err = p.Store.Send(&mail.Message{From: me, To: []string{owner}, Kind: "task", Task: t.ID,
		Subject: t.ID + ": " + t.Title, Body: t.Body})
	if err != nil {
		return "", fmt.Errorf("assigned %s to %s, but the mail to them failed: %w", t.ID, owner, err)
	}
	return fmt.Sprintf("assigned %s to %s%s (%s), and mailed them", t.ID, owner, via, t.State), nil
}

func taskStartCmd(d Deps) *cobra.Command {
	return &cobra.Command{
		Use: "start <id>", Short: "Start work on your assigned task", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			p, me, err := d.caller()
			if err != nil {
				return err
			}
			t, err := p.Tasks.Start(me, args[0], p.branchHook)
			if err != nil {
				return err
			}
			if t.Branch != "" {
				fmt.Fprintf(cmd.OutOrStdout(), "%s is %s on branch %s\n", t.ID, t.State, t.Branch)
				return nil
			}
			fmt.Fprintf(cmd.OutOrStdout(), "%s is %s\n", t.ID, t.State)
			return nil
		},
	}
}

func taskBlockCmd(d Deps) *cobra.Command {
	var note string
	c := managed(d, "block <id>", "Mark a task blocked (task.manage; agents send --kind blocked)",
		func(p *project, me string, args []string) (string, error) {
			t, err := p.Tasks.Block(me, args[0], note)
			if err != nil {
				return "", err
			}
			return fmt.Sprintf("%s is blocked (was %s)", t.ID, t.BlockedFrom), nil
		})
	c.Flags().StringVarP(&note, "message", "m", "", "why")
	return c
}

func taskUnblockCmd(d Deps) *cobra.Command {
	return managed(d, "unblock <id>", "Return a blocked task to where it was (task.manage)",
		func(p *project, me string, args []string) (string, error) {
			t, err := p.Tasks.Unblock(me, args[0])
			if err != nil {
				return "", err
			}
			return fmt.Sprintf("%s is %s", t.ID, t.State), nil
		})
}

// taskAmendCmd appends to an open task's description and tells its owner (D145).
func taskAmendCmd(d Deps) *cobra.Command {
	var text, priority string
	var after []string
	c := managed(d, "amend <id>", "Add to an open task's description, or change its priority or what it comes after (task.manage)",
		func(p *project, me string, args []string) (string, error) {
			var pri string
			if len(after) > 0 { // D261
				ids := after
				if len(ids) == 1 && ids[0] == "none" {
					ids = nil
				}
				t, err := p.Tasks.SetAfter(me, args[0], ids)
				if err != nil {
					return "", err
				}
				pri = t.ID + " comes after nothing"
				if len(t.After) > 0 {
					pri = t.ID + " comes after " + strings.Join(t.After, ", ")
				}
				if text == "" && priority == "" {
					return pri, nil
				}
				pri += "; "
			}
			if priority != "" {
				t, err := p.Tasks.SetPriority(me, args[0], priority)
				if err != nil {
					return "", err
				}
				pri += t.ID + " is now " + priority
				if text == "" { // a priority change alone tells no one: it orders the queue
					return pri, nil
				}
				pri += "; "
			}
			out, err := amendOn(p, p.Tasks, me, args[0], text)
			if err != nil {
				return "", err
			}
			return pri + out, nil
		})
	c.Flags().StringVarP(&text, "message", "m", "", "the text to add")
	c.Flags().StringVar(&priority, "priority", "", "set the priority: urgent, normal or low")
	c.Flags().StringSliceVar(&after, "after", nil, "set the tasks that must be merged before aw assigns this one by itself, e.g. T-1,T-2; none clears them")
	return c
}

// amendOn amends a task on b, the project's board or one that checks the task first, and tells its
// owner. aw task amend and the TUI's answer to a blocked task share it (D145, D244).
func amendOn(p *project, b *task.Board, me, id, text string) (string, error) {
	t, err := b.Amend(me, id, text)
	if err != nil {
		return "", err
	}
	out := t.ID + " amended"
	if t.Owner == "" || t.Owner == me {
		return out, nil
	}
	if o, _ := p.Manager.HarnessOverride(t.Owner); p.Manager.RemoteAfter(t.Owner, o) {
		// A remote agent reads no mail (D144): the task's text is what its next Loop is told.
		return out + "; " + t.Owner + " is remote: its next Loop for " + t.ID + " is told this, a Loop already running isn't", nil
	}
	if _, err := p.Store.Send(&mail.Message{From: me, To: []string{t.Owner}, Kind: "task", Task: t.ID,
		Subject: t.ID + " amended: " + t.Title,
		Body:    "Amendment to " + t.ID + ", now part of its description (aw task show " + t.ID + "):\n\n" + strings.TrimSpace(text) + "\n"}); err != nil {
		return "", fmt.Errorf("%s is amended, but mailing %s failed: %w", t.ID, t.Owner, err)
	}
	return out + ", and " + t.Owner + " told", nil
}

func taskCloseCmd(d Deps) *cobra.Command {
	var note, dupOf string
	c := managed(d, "close <id>", "Close a task without finishing it (task.manage); only the human closes a task the human created",
		func(p *project, me string, args []string) (string, error) {
			if dupOf != "" { // D202
				t, err := p.Tasks.CloseDuplicate(me, args[0], dupOf, note)
				if err != nil {
					return "", err
				}
				return fmt.Sprintf("%s is closed as a duplicate of %s", t.ID, dupOf), nil
			}
			t, err := p.Tasks.Close(me, args[0], note)
			if err != nil {
				return "", err
			}
			return fmt.Sprintf("%s is closed", t.ID), nil
		})
	c.Flags().StringVarP(&note, "message", "m", "", "why")
	c.Flags().StringVar(&dupOf, "duplicate-of", "", "close it as a duplicate of this open task (T-n)")
	return c
}

// taskWaitCmd marks a new or blocked task as waiting for something outside the team, so the
// watcher stops nudging and escalating about it until anything else happens to it (D171).
func taskWaitCmd(d Deps) *cobra.Command {
	var until string
	c := managed(d, "wait <id>", "Mark a new or blocked task as waiting for something outside the team (task.manage)",
		func(p *project, me string, args []string) (string, error) {
			if strings.TrimSpace(until) == "" {
				return "", fmt.Errorf("say what the task waits for: --until \"...\"")
			}
			t, err := p.Tasks.Wait(me, args[0], until)
			if err != nil {
				return "", err
			}
			return fmt.Sprintf("%s waits for %s; the watcher won't nudge about it until anything else happens to it", t.ID, t.Waiting()), nil
		})
	c.Flags().StringVar(&until, "until", "", "what it waits for, e.g. \"the next release cut\" or \"T-216 merged\"; start with \"human\" if it's the human's to do, and the lessons digest lists it with its age")
	return c
}

// taskAcceptCmd is mail of kind accepted without the mail to write (D255): the store and the board
// check it, record it and route it to nobody, as they do for aw mail send.
func taskAcceptCmd(d Deps) *cobra.Command {
	var why string
	c := &cobra.Command{
		Use: "accept <id>...", Short: "Accept tasks that passed QA (accept)", Args: cobra.MinimumNArgs(1),
		Long: `Accepts each task that is qa-passed, which finishes it. It does what aw mail send --kind accepted
--task T-n does: the task's history has it, and nobody is mailed. A task that can't be accepted is
named with the reason, and the others are still accepted; the command then fails.`,
		RunE: func(cmd *cobra.Command, args []string) error {
			p, me, err := d.caller()
			if err != nil {
				return err
			}
			reason, _, _ := strings.Cut(strings.TrimSpace(why), "\n") // the subject is one line
			var errs []error
			for _, id := range args {
				subject := id + " accepted"
				if reason != "" {
					subject += ": " + reason
				}
				if _, err := p.Store.Send(&mail.Message{From: me, Kind: "accepted", Task: id, Subject: subject, Body: why}); err != nil {
					errs = append(errs, fmt.Errorf("%s isn't accepted: %s", id, strings.TrimPrefix(err.Error(), "not sent: ")))
					continue
				}
				fmt.Fprintf(cmd.OutOrStdout(), "%s is accepted\n", id)
			}
			return errors.Join(errs...)
		},
	}
	c.Flags().StringVarP(&why, "message", "m", "", "why; its first line goes in the task's history")
	return c
}

func taskNoteCmd(d Deps) *cobra.Command {
	var msg string
	c := &cobra.Command{
		Use: "note <id>", Short: "Write progress on a task without mail (its owner, its reviewer, and task.manage, merge, qa, accept)", Args: cobra.ExactArgs(1),
		Long: `Adds a progress note to an open task, for whoever looks at it: aw task show has it whole, aw task
list --changed and the TUI's :tasks cut to a line. Nobody gets mail or is woken, and the task doesn't
move: one that stays still is still reported. A question, a request or a hand-off is mail.`,
		RunE: func(cmd *cobra.Command, args []string) error {
			p, me, err := d.caller()
			if err != nil {
				return err
			}
			t, err := p.Tasks.Note(me, args[0], msg)
			if err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "noted on %s\n", t.ID)
			return nil
		},
	}
	c.Flags().StringVarP(&msg, "message", "m", "", "the note")
	return c
}

type taskRow struct {
	ID       string    `json:"id"`
	Title    string    `json:"title"`
	Type     string    `json:"type"`
	State    string    `json:"state"`
	Owner    string    `json:"owner"`
	Reviewer string    `json:"reviewer"`
	Priority string    `json:"priority,omitempty"`
	Parent   string    `json:"parent,omitempty"`
	Bugs     []string  `json:"bugs,omitempty"`
	Unpushed string    `json:"unpushed,omitempty"` // the merge that waits for the push (D233)
	word     string    // the state as the table has it
	Updated  time.Time `json:"updated"`
}

func printTasks(w io.Writer, d Deps, p *project, ts []*task.Task, asJSON bool) error {
	rows := []taskRow{}
	for _, t := range ts {
		rows = append(rows, taskRow{ID: t.ID, Title: t.Title, Type: t.Type, State: t.State, Owner: t.Owner,
			Reviewer: t.Reviewer, Priority: t.Priority, Parent: t.Parent, Bugs: t.Bugs, Updated: t.Updated, word: t.StateWord()})
		if m := t.NotPushed(); m != nil {
			rows[len(rows)-1].Unpushed = m.Head
		}
	}
	if asJSON {
		return json.NewEncoder(w).Encode(rows)
	}
	if len(rows) == 0 {
		fmt.Fprintln(w, "no tasks")
		return nil
	}
	tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "ID\tTITLE\tTYPE\tSTATE\tOWNER\tREVIEWER\tAGE")
	for _, r := range rows {
		fmt.Fprintf(tw, "%s%s\t%s\t%s\t%s\t%s\t%s\t%s\n", r.ID, priorityMark[r.Priority], r.Title, r.Type, r.word,
			who(p, r.Owner), who(p, r.Reviewer), age(d.Now(), r.Updated))
	}
	return tw.Flush()
}

// priorityMark follows a task's ID in aw task list: urgent and low are marked, normal isn't (D163).
var priorityMark = map[string]string{task.Urgent: "!", task.Low: "↓"}

// who shows an agent name, marking names that are no longer in the config.
func who(p *project, name string) string {
	if name == "" {
		return "-"
	}
	if _, ok := p.Config.Agent(name); !ok && name != mail.Human {
		return name + " (gone)"
	}
	return name
}

func validState(s string) error {
	for _, x := range task.States {
		if x == s {
			return nil
		}
	}
	return fmt.Errorf("unknown state %q (states: %s)", s, strings.Join(task.States, ", "))
}

func taskListCmd(d Deps) *cobra.Command {
	var state, owner string
	var asJSON, changed bool
	c := &cobra.Command{
		Use: "list", Short: "List tasks", Args: cobra.NoArgs,
		Long: `Lists the tasks on the board.

--changed lists only those that others changed since you last ran it, with what happened to each,
and remembers what it showed. Each agent and the human have their own memory. The first time it
lists every open task.`,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if state != "" {
				if err := validState(state); err != nil {
					return err
				}
			}
			p, err := d.load()
			if err != nil {
				return err
			}
			all, err := p.Tasks.List()
			if err != nil {
				return err
			}
			var out []*task.Task
			for _, t := range all {
				if (state == "" || t.State == state) && (owner == "" || t.Owner == owner) {
					out = append(out, t)
				}
			}
			if changed {
				me, err := d.me(p)
				if err != nil {
					return err
				}
				return printChanged(cmd.OutOrStdout(), p, me, all, out, asJSON)
			}
			return printTasks(cmd.OutOrStdout(), d, p, out, asJSON)
		},
	}
	c.Flags().BoolVar(&changed, "changed", false, "only tasks others changed since you last asked, and what happened")
	c.Flags().StringVar(&state, "state", "", "only tasks in this state")
	c.Flags().StringVar(&owner, "owner", "", "only tasks owned by this agent")
	c.Flags().BoolVar(&asJSON, "json", false, "JSON output")
	return c
}

func taskMineCmd(d Deps) *cobra.Command {
	var asJSON bool
	c := &cobra.Command{
		Use: "mine", Short: "List your open tasks", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			p, me, err := d.caller()
			if err != nil {
				return err
			}
			all, err := p.Tasks.List()
			if err != nil {
				return err
			}
			var out []*task.Task
			for _, t := range all {
				if t.Open() && (t.Owner == me || (t.Reviewer == me && t.State == task.InReview)) {
					out = append(out, t)
				}
			}
			return printTasks(cmd.OutOrStdout(), d, p, out, asJSON)
		},
	}
	c.Flags().BoolVar(&asJSON, "json", false, "JSON output")
	return c
}

func taskShowCmd(d Deps) *cobra.Command {
	return &cobra.Command{
		Use: "show <id>", Short: "Show a task with its history", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			p, err := d.load()
			if err != nil {
				return err
			}
			t, err := p.Tasks.Get(args[0])
			if err != nil {
				return err
			}
			showTask(cmd.OutOrStdout(), p, t)
			return nil
		},
	}
}

// showTask prints a task with its history (aw task show, and describe in the TUI).
func showTask(w io.Writer, p *project, t *task.Task) {
	fmt.Fprintf(w, "ID: %s\nTitle: %s\nType: %s\nState: %s\nOwner: %s\nReviewer: %s\n",
		t.ID, t.Title, t.Type, t.StateWord(), who(p, t.Owner), who(p, t.Reviewer))
	if m := t.NotPushed(); m != nil { // D233
		fmt.Fprintf(w, "Merged: %.10s by %s, %s\n", m.Head, m.By, p.pushHint())
	}
	if t.Priority != "" {
		fmt.Fprintf(w, "Priority: %s\n", t.Priority)
	}
	if wf := t.Waiting(); wf != "" { // D171
		fmt.Fprintf(w, "Waiting for: %s\n", wf)
	}
	if len(t.After) > 0 { // D261
		fmt.Fprintf(w, "After: %s\n", strings.Join(t.After, ", "))
	}
	if t.Spec != "" {
		fmt.Fprintf(w, "Spec: %s\n", t.Spec)
	}
	if t.Branch != "" {
		fmt.Fprintf(w, "Branch: %s\n", t.Branch)
	}
	if t.Parent != "" {
		fmt.Fprintf(w, "Bug for: %s\n", t.Parent)
	}
	if len(t.Bugs) > 0 {
		fmt.Fprintf(w, "Bugs: %s\n", strings.Join(t.Bugs, ", "))
	}
	if t.State == task.Blocked {
		fmt.Fprintf(w, "Blocked from: %s\n", t.BlockedFrom)
	}
	if t.Body != "" {
		fmt.Fprintf(w, "\n%s", t.Body)
	}
	fmt.Fprintln(w, "\nHistory:")
	for _, e := range t.Since(0, 0) {
		if e.IsNote() { // D234
			fmt.Fprintf(w, "  %s  %-14s note: %s\n", e.At.Format(time.RFC3339), e.By, strings.ReplaceAll(e.Note, "\n", "\n        "))
			continue
		}
		move := e.To
		if e.From != "" && e.From != e.To {
			move = e.From + " → " + e.To
		}
		note := ""
		if e.Note != "" {
			note = " (" + e.Note + ")"
		}
		fmt.Fprintf(w, "  %s  %-14s %s%s\n", e.At.Format(time.RFC3339), e.By, move, note)
	}
}
