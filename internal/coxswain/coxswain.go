// Package coxswain reads and drives coxswain Loops through kubectl and kubectl-cox, using only
// coxswain's own interfaces (no client-go, no writes except through kubectl-cox) (D94).
package coxswain

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"time"
)

// Resource is the Loop CRD as kubectl names it.
const Resource = "loops.coxswain.wattu.com"

// Loop is the part of a coxswain Loop aw uses. Missing fields are empty: the CRD is v1alpha1.
type Loop struct {
	Name, Namespace, Goal, Repo, Phase string
	Created, Active                    time.Time // creation; status.progress.lastActivityTime
	Iteration, PlanAttempt, Tokens     int
	Requests                           int // budget.requests: the model calls so far (D268)
	PausedFrom, PausedReason           string
	Blocked, Rejection, Judge          string    // progress.blockedReason, approval.lastRejectionReason, judgeSummary
	Branch, PR, Cost                   string    // delivery.branch, delivery.prURL, budget.costUsd
	FailedReason, FailedMessage        string    // the Failed condition's reason and message, when it's True
	FailedAt                           time.Time // when the Failed condition last changed (D150)
	Delivered, Suspicious              bool      // the Delivered and VerifySuspicious conditions
	DeliveryFailed                     bool      // the Delivered condition is False with reason DeliveryFailed (D128)
	DeliveryAt                         time.Time // when the Delivered condition last changed
	Labels                             map[string]string
	Ref                                string       // spec.workspace.ref: the branch it started from (D179)
	CheckOutputs                       []string     // what each check printed on the passing verify (coxswain T-73, D179)
	LastFailure                        CheckFailure // the last failed verify, if any (D209)
}

// CheckFailure is a failed verify, from the last entry of status.stallHistory (D209). Hash is
// coxswain's hash of the check's normalised output, with the normalisation's version.
type CheckFailure struct {
	Check, Hash, Job string
	Iteration        int
}

// SameFailure reports whether two Loops failed the same way: the same reason, and the same check
// with the same output at the same iteration (D209). Without a recorded output they never match.
func SameFailure(a, b Loop) bool {
	x, y := a.LastFailure, b.LastFailure
	return a.Phase == "Failed" && b.Phase == "Failed" && a.FailedReason == b.FailedReason &&
		x.Hash != "" && x.Hash == y.Hash && x.Check == y.Check && x.Iteration == y.Iteration
}

// Waiting says what the Loop waits on, if anything: "approval" or "blocked: <reason>".
func (l Loop) Waiting() string {
	switch {
	case l.Phase == "AwaitingApproval":
		return "approval"
	case l.Blocked != "":
		return "blocked: " + l.Blocked
	}
	return ""
}

// PhaseLabel is the phase, with where a pause came from: Paused←Implementing.
func (l Loop) PhaseLabel() string {
	if l.Phase == "Paused" && l.PausedFrom != "" {
		return l.Phase + "←" + l.PausedFrom
	}
	return l.Phase
}

type wire struct {
	Items []struct {
		Metadata struct {
			Name, Namespace   string
			CreationTimestamp time.Time
			Labels            map[string]string
		}
		Spec struct {
			Goal      string
			Workspace struct{ Repo, Ref string }
		}
		Status *struct {
			Phase                                  string
			Iteration, PlanAttempt                 int
			PausedFrom, PausedReason, JudgeSummary string
			Approval                               struct{ LastRejectionReason string }
			Progress                               struct {
				LastActivityTime *time.Time
				BlockedReason    string
			}
			Verify struct {
				CheckOutputs []struct{ Check, State, Output string }
			}
			Delivery struct {
				Branch string
				PRURL  string `json:"prURL"`
			}
			StallHistory []struct {
				Iteration                                  int
				JobName, Hash, Check, NormalisationVersion string
			}
			Budget struct {
				PromptTokens, CompletionTokens int
				Requests                       int
				CostUsd                        string
			}
			Conditions []struct {
				Type, Status, Reason, Message string
				LastTransitionTime            time.Time
			}
		}
	}
}

// Decode reads `kubectl get loops -o json` output.
func Decode(raw []byte) ([]Loop, error) {
	var w wire
	if err := json.Unmarshal(raw, &w); err != nil {
		return nil, fmt.Errorf("decoding loops: %w", err)
	}
	var out []Loop
	for _, it := range w.Items {
		l := Loop{Name: it.Metadata.Name, Namespace: it.Metadata.Namespace, Created: it.Metadata.CreationTimestamp,
			Labels: it.Metadata.Labels, Goal: it.Spec.Goal, Repo: it.Spec.Workspace.Repo, Ref: it.Spec.Workspace.Ref, Phase: "Pending"}
		if s := it.Status; s != nil {
			if s.Phase != "" {
				l.Phase = s.Phase
			}
			l.Iteration, l.PlanAttempt = s.Iteration, s.PlanAttempt
			l.PausedFrom, l.PausedReason, l.Judge = s.PausedFrom, s.PausedReason, s.JudgeSummary
			l.Rejection, l.Blocked = s.Approval.LastRejectionReason, s.Progress.BlockedReason
			if s.Progress.LastActivityTime != nil {
				l.Active = *s.Progress.LastActivityTime
			}
			l.Branch, l.PR = s.Delivery.Branch, s.Delivery.PRURL
			for _, o := range s.Verify.CheckOutputs {
				l.CheckOutputs = append(l.CheckOutputs, o.Output)
			}
			if n := len(s.StallHistory); n > 0 {
				e := s.StallHistory[n-1]
				l.LastFailure = CheckFailure{Check: e.Check, Job: e.JobName, Iteration: e.Iteration}
				if e.Hash != "" {
					l.LastFailure.Hash = e.NormalisationVersion + ":" + e.Hash
				}
			}
			l.Tokens, l.Cost = s.Budget.PromptTokens+s.Budget.CompletionTokens, s.Budget.CostUsd
			l.Requests = s.Budget.Requests
			for _, c := range s.Conditions {
				if c.Type == "Delivered" {
					l.DeliveryAt = c.LastTransitionTime
					l.DeliveryFailed = c.Status == "False" && c.Reason == "DeliveryFailed"
				}
				if c.Status != "True" {
					continue
				}
				switch c.Type {
				case "Failed":
					l.FailedReason, l.FailedMessage, l.FailedAt = c.Reason, c.Message, c.LastTransitionTime
				case "Delivered":
					l.Delivered = true
				case "VerifySuspicious":
					l.Suspicious = true
				}
			}
		}
		out = append(out, l)
	}
	return out, nil
}

// Class is what kind of failure a Loop's Failed reason is, and what to do about it (D150).
type Class struct {
	Name  string // infra, budget, integrity, setup or unknown
	Retry bool   // aw re-runs the round once by itself
	Hint  string // what a person can do, for the blocked mail
}

// failClasses sorts the reasons coxswain puts on a Loop's Failed condition (D150).
var failClasses = map[string]string{
	"SandboxFailed": "infra", "VerifyInfraFailed": "infra", "WorkspaceLost": "infra",
	"BudgetExceeded": "budget", "MaxIterationsExceeded": "budget", "Stalled": "budget", "PhaseBlocked": "budget",
	"TamperedVerify": "integrity", "SubvertedVerify": "integrity", "TestsRemoved": "integrity", "PinNotDescendant": "integrity",
	"PodUnschedulable": "setup", "CheckpointUnavailable": "setup", "VerifyToolchainMismatch": "setup",
}

var classHints = map[string]string{
	"infra": "the cluster failed, not the agent's work. If it keeps failing, look at the cluster and the Loop's logs",
	"budget": "the Loop ran out of budget, iterations or progress, so the task may be too big or unclear for one Loop. " +
		"Split it into smaller tasks, or amend it (`aw task amend`) with what's missing",
	"integrity": "the agent's change broke verify's rules (protected files changed, tests removed, or a check subverted). " +
		"Look at its work before running it again, and amend the task to say what's off limits",
	"setup": "the cluster or the Loop's setup needs fixing first (scheduling, checkpoints or the verify toolchain): " +
		"a new round fails the same way until it's fixed",
}

// Classify sorts a Failed reason from coxswain into a Class (D150).
func Classify(reason string) Class {
	name, ok := failClasses[reason]
	if !ok {
		return Class{Name: "unknown"}
	}
	return Class{Name: name, Retry: name == "infra", Hint: classHints[name]}
}

// Runner runs an argv without a shell, returning stdout, or an error carrying stderr.
type Runner interface {
	Run(argv []string) ([]byte, error)
}

// Client reaches one cluster context.
type Client struct {
	Context            string
	Namespaces         []string // none = all (-A)
	Selector           string
	KubectlBin, CoxBin string
	Run                Runner
	Poll               Runner // the reads aw repeats (List, AgentRestarts), with a shorter limit (D213); nil = Run
}

func (c *Client) poll(argv []string) ([]byte, error) {
	if c.Poll != nil {
		return c.Poll.Run(argv)
	}
	return c.Run.Run(argv)
}

// List gets the Loops in every configured namespace.
func (c *Client) List() ([]Loop, error) {
	scopes := [][]string{{"-A"}}
	if len(c.Namespaces) > 0 {
		scopes = nil
		for _, ns := range c.Namespaces {
			scopes = append(scopes, []string{"-n", ns})
		}
	}
	var out []Loop
	for _, sc := range scopes {
		argv := append([]string{c.KubectlBin, "--context", c.Context, "get", Resource}, sc...)
		if c.Selector != "" {
			argv = append(argv, "-l", c.Selector)
		}
		raw, err := c.poll(append(argv, "-o", "json"))
		if err != nil {
			return nil, fmt.Errorf("coxswain (%s): %w", c.Context, err)
		}
		ls, err := Decode(raw)
		if err != nil {
			return nil, err
		}
		out = append(out, ls...)
	}
	return out, nil
}

// Cox runs kubectl-cox with the context and namespace.
func (c *Client) Cox(ns string, args ...string) ([]byte, error) {
	return c.Run.Run(append([]string{c.CoxBin, "--context", c.Context, "-n", ns}, args...))
}

var dns1035 = regexp.MustCompile(`^[a-z]([-a-z0-9]*[a-z0-9])?$`)

// ValidName checks a Loop name against coxswain's DNS-1035 rule before it reaches an argv.
func ValidName(name string) error {
	if len(name) > 63 || !dns1035.MatchString(name) {
		return fmt.Errorf("%q is not a Loop name (lower-case letters, digits and -, starting with a letter)", oneLine(name))
	}
	return nil
}

func oneLine(s string) string {
	s = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return ' '
		}
		return r
	}, s)
	if len(s) > 60 {
		s = s[:57] + "..."
	}
	return s
}

// AgentLabel labels the Loops aw creates for a remote agent; TaskLabel, the task each is for.
const (
	AgentLabel = "agent-watch/agent"
	TaskLabel  = "agent-watch/task"
	// ProjectLabel is the project they are of.
	ProjectLabel = "agent-watch/project"
)

// AgentStatus is a remote agent's status from the Loops labelled for it (D108): busy while any
// works, else waiting while any waits on the human, else error if its newest one failed, else idle.
// D143: a failed Loop is an error only while its task is still the agent's to do: owns reports
// that (nil: always). A task moved to another agent, closed or finished leaves it idle.
func AgentStatus(loops []Loop, agent string, owns func(task string) bool) string {
	var newest *Loop
	waiting := false
	for i, l := range loops {
		if l.Labels[AgentLabel] != agent {
			continue
		}
		switch l.Phase {
		case "Pending", "Planning", "Implementing", "Verifying", "CleaningUp":
			return "busy"
		case "AwaitingApproval", "Paused":
			waiting = true
		}
		if newest == nil || l.Created.After(newest.Created) {
			newest = &loops[i]
		}
	}
	switch {
	case waiting:
		return "waiting"
	case newest != nil && newest.Phase == "Failed" && (owns == nil || owns(newest.Labels[TaskLabel])):
		return "error"
	}
	return "idle"
}

// Create runs kubectl create -f <path> in a namespace: how aw makes a remote agent's Loop. aw
// never edits a Loop; it deletes only its own finished ones (Delete, D126).
func (c *Client) Create(ns, path string) ([]byte, error) {
	return c.Run.Run([]string{c.KubectlBin, "--context", c.Context, "-n", ns, "create", "-f", path})
}

// Restart is a Loop's agent container's restart count and how its last run ended (D130).
type Restart struct {
	Count    int
	Reason   string // e.g. OOMKilled, Error
	ExitCode int
}

// AgentRestarts lists the agent containers of the Loops' sandbox pods in a namespace, by Loop.
func (c *Client) AgentRestarts(ns string) (map[string]Restart, error) {
	raw, err := c.poll([]string{c.KubectlBin, "--context", c.Context, "-n", ns, "get", "pods",
		"-l", "app.kubernetes.io/component=agent," + loopLabel, "-o", "json"})
	if err != nil {
		return nil, fmt.Errorf("coxswain (%s): %w", c.Context, err)
	}
	var w struct {
		Items []struct {
			Metadata struct{ Labels map[string]string }
			Status   struct {
				ContainerStatuses []struct {
					Name         string
					RestartCount int
					LastState    struct {
						Terminated *struct {
							Reason   string
							ExitCode int
						}
					}
				}
			}
		}
	}
	if err := json.Unmarshal(raw, &w); err != nil {
		return nil, fmt.Errorf("decoding pods: %w", err)
	}
	out := map[string]Restart{}
	for _, it := range w.Items {
		for _, cs := range it.Status.ContainerStatuses {
			if cs.Name != "agent" {
				continue
			}
			r := Restart{Count: cs.RestartCount}
			if t := cs.LastState.Terminated; t != nil {
				r.Reason, r.ExitCode = t.Reason, t.ExitCode
			}
			out[it.Metadata.Labels[loopLabel]] = r
		}
	}
	return out, nil
}

// loopLabel is the label coxswain puts on a Loop's pods, valued with the Loop's name.
const loopLabel = "coxswain.io/loop"

// Delete deletes a Loop without waiting for coxswain to clean up after it (D126).
func (c *Client) Delete(ns, name string) error {
	if err := ValidName(name); err != nil {
		return err
	}
	_, err := c.Run.Run([]string{c.KubectlBin, "--context", c.Context, "-n", ns, "delete", Resource, name, "--wait=false"})
	return err
}
