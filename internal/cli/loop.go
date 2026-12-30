package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"path/filepath"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"agent-watch/internal/auto"
	"agent-watch/internal/capacity"
	"agent-watch/internal/coxswain"
	"agent-watch/internal/persona"
)

// execRunner runs kubectl and kubectl-cox for real, killed after timeout (0 = no limit); the
// error carries their stderr.
type execRunner struct{ timeout time.Duration }

// coxTimeout bounds kubectl-cox and the writes (D213). It's longer than poll_timeout because plan,
// diff, approve and reject may wait 30s for coxswain's plan-reading pod (D160).
const coxTimeout = 2 * time.Minute

func (r execRunner) Run(argv []string) ([]byte, error) {
	ctx := context.Background()
	if r.timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, r.timeout)
		defer cancel()
	}
	var stderr bytes.Buffer
	c := exec.CommandContext(ctx, argv[0], argv[1:]...)
	c.Stderr = &stderr
	c.WaitDelay = 500 * time.Millisecond // a child of kubectl's (a credential plugin) may hold the pipes open
	out, err := c.Output()
	if err != nil {
		if ctx.Err() != nil {
			return out, fmt.Errorf("%s: no answer in %s", filepath.Base(argv[0]), r.timeout)
		}
		if msg := strings.TrimSpace(stderr.String()); msg != "" {
			return out, errors.New(msg)
		}
		return out, err
	}
	return out, nil
}

type runFunc func(argv []string) ([]byte, error)

func (f runFunc) Run(argv []string) ([]byte, error) { return f(argv) }

// cox is the project's coxswain client, or an error when [coxswain] isn't configured.
func (d Deps) cox(p *project) (*coxswain.Client, error) {
	x := p.Config.Coxswain
	if x == nil {
		return nil, errors.New("coxswain is not configured (add [coxswain] with a context to .aw/aw.toml)")
	}
	var run, poll coxswain.Runner = execRunner{timeout: max(coxTimeout, x.PollTimeout.D)}, execRunner{timeout: x.PollTimeout.D}
	if d.Run != nil {
		run, poll = runFunc(d.Run), runFunc(d.Run)
	}
	return &coxswain.Client{Context: x.Context, Namespaces: x.Namespaces, Selector: x.Selector,
		KubectlBin: x.Kubectl, CoxBin: x.Cox, Run: run, Poll: poll}, nil
}

// findLoop resolves "ns/name" or a name unique across the listed loops.
func findLoop(c *coxswain.Client, ref string) (ns, name string, err error) {
	ns, name, qualified := strings.Cut(ref, "/")
	if !qualified {
		ns, name = "", ref
	}
	if err := coxswain.ValidName(name); err != nil {
		return "", "", err
	}
	if qualified {
		if err := coxswain.ValidName(ns); err != nil {
			return "", "", fmt.Errorf("namespace: %w", err)
		}
		if c.Selector == "" {
			return ns, name, nil
		}
		ls, err := c.List()
		if err != nil {
			return "", "", err
		}
		// D158: with a selector, a qualified ref must name a Loop the selector lists, so one
		// project can't act on another's Loops in a shared namespace.
		for _, l := range ls {
			if l.Namespace == ns && l.Name == name {
				return ns, name, nil
			}
		}
		return "", "", fmt.Errorf("loop %q is not one of this project's Loops (selector %s)", ns+"/"+name, c.Selector)
	}
	ls, err := c.List()
	if err != nil {
		return "", "", err
	}
	var found []string
	for _, l := range ls {
		if l.Name == name {
			found = append(found, l.Namespace)
		}
	}
	switch len(found) {
	case 0:
		if c.Selector != "" {
			return "", "", fmt.Errorf("no loop %q in %s (selector %s)", name, c.Context, c.Selector)
		}
		return "", "", fmt.Errorf("no loop %q in %s", name, c.Context)
	case 1:
		return found[0], name, nil
	}
	return "", "", fmt.Errorf("loop %q is in several namespaces (%s): name it as ns/%s", name, strings.Join(found, ", "), name)
}

// loopSummary is aw who's coxswain line (D97).
func loopSummary(c *coxswain.Client) string {
	ls, err := c.List()
	if err != nil {
		first, _, _ := strings.Cut(err.Error(), "\n")
		return "coxswain: unreachable (" + first + ")"
	}
	counts := map[string]int{}
	for _, l := range ls {
		counts[loopGroup(l)]++
	}
	var parts []string
	for _, g := range []string{"awaiting approval", "paused", "failed", "running", "done"} {
		if counts[g] > 0 {
			parts = append(parts, fmt.Sprintf("%d %s", counts[g], g))
		}
	}
	s := fmt.Sprintf("coxswain (%s): %d loops", c.Context, len(ls))
	if len(parts) > 0 {
		s += " — " + strings.Join(parts, ", ")
	}
	return s
}

func loopGroup(l coxswain.Loop) string {
	switch l.Phase {
	case "AwaitingApproval":
		return "awaiting approval"
	case "Paused":
		return "paused"
	case "Failed":
		return "failed"
	case "Succeeded":
		return "done"
	}
	return "running"
}

func loopCmd(d Deps) *cobra.Command {
	c := &cobra.Command{Use: "loop", Short: "Watch and drive coxswain Loops (needs [coxswain] in aw.toml)"}
	client := func() (*coxswain.Client, error) {
		p, err := d.load()
		if err != nil {
			return nil, err
		}
		return d.cox(p)
	}
	list := &cobra.Command{
		Use:   "list",
		Short: "List Loops",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			cx, err := client()
			if err != nil {
				return err
			}
			ls, err := cx.List()
			if err != nil {
				return err
			}
			now := d.Now()
			tw := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 4, 2, ' ', 0)
			fmt.Fprintln(tw, "NAME\tNS\tPHASE\tITER\tWAITING\tTOKENS\tPR\tAGE")
			for _, l := range ls {
				fmt.Fprintf(tw, "%s\t%s\t%s\t%d\t%s\t%d\t%s\t%s\n", l.Name, l.Namespace, l.PhaseLabel(), l.Iteration,
					dash(l.Waiting()), l.Tokens, dash(l.PR), ago(now, l.Created))
			}
			return tw.Flush()
		},
	}
	c.AddCommand(list)
	c.AddCommand(&cobra.Command{
		Use:   "template",
		Short: "Print a starter Loop template for a remote agent (save it as .aw/loops/<persona>.yaml)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			_, err := io.WriteString(cmd.OutOrStdout(), loopStarter)
			return err
		},
	})
	// Reading: anyone (Q4).
	for _, r := range []struct{ use, cox, short string }{
		{"show", "describe", "Describe a Loop"},
		{"history", "history", "A Loop's decisions"},
		{"plan", "plan", "A Loop's current plan"},
		{"diff", "diff", "A Loop's plan against the last approved one"},
	} {
		c.AddCommand(&cobra.Command{
			Use: r.use + " <loop>", Short: r.short, Args: cobra.ExactArgs(1),
			RunE: func(cmd *cobra.Command, args []string) error { return passThrough(cmd, client, args[0], r.cox) },
		})
	}
	var component string
	logs := &cobra.Command{
		Use: "logs <loop>", Short: "A Loop's logs", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return passThrough(cmd, client, args[0], "logs", "--component", component, "--tail", "500")
		},
	}
	logs.Flags().StringVar(&component, "component", "agent", "agent, proxy, verify or deliver")
	c.AddCommand(logs)
	// Acting: the human only (Principle 2, Q3), except a plan decision, which an agent whose
	// persona has loop.approve may make too (D146).
	human := func(verb string) error {
		if a := d.Getenv("AW_AGENT"); a != "" {
			return fmt.Errorf("aw loop %s is for the human (you are %s)", verb, a)
		}
		return nil
	}
	planDecision := func(verb string) error {
		if d.Getenv("AW_AGENT") == "" {
			return nil
		}
		p, me, err := d.caller()
		if err != nil {
			return err
		}
		if err := require(p, me, persona.LoopApprove); err != nil {
			return fmt.Errorf("aw loop %s: %w", verb, err)
		}
		return nil
	}
	approve := &cobra.Command{
		Use: "approve <loop>", Short: "Approve a Loop's plan (the human, or " + persona.LoopApprove + ")", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := planDecision("approve"); err != nil {
				return err
			}
			if d.Getenv("AW_AGENT") != "" { // D170: an agent can't approve past aw's rules
				if err := d.rulesAllow(client, args[0]); err != nil {
					return err
				}
			}
			return d.planPassThrough(cmd, client, args[0], "approve")
		},
	}
	c.AddCommand(approve)
	for _, v := range []struct{ verb, short string }{
		{"pause", "Pause a Loop"},
		{"resume", "Resume a paused Loop"},
		{"retry", "Retry a Loop that failed in its sandbox"},
		{"redeliver", "Retry a Loop's failed delivery"},
	} {
		c.AddCommand(&cobra.Command{
			Use: v.verb + " <loop>", Short: v.short + " (human only)", Args: cobra.ExactArgs(1),
			RunE: func(cmd *cobra.Command, args []string) error {
				if err := human(v.verb); err != nil {
					return err
				}
				return passThrough(cmd, client, args[0], v.verb)
			},
		})
	}
	var reason string
	reject := &cobra.Command{
		Use: "reject <loop> --reason <why>", Short: "Reject a Loop's plan (the human, or " + persona.LoopApprove + ")", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := planDecision("reject"); err != nil {
				return err
			}
			if strings.TrimSpace(reason) == "" {
				return errors.New("reject needs --reason: the Loop re-plans with it")
			}
			return d.planPassThrough(cmd, client, args[0], "reject", "--reason", reason)
		},
	}
	reject.Flags().StringVar(&reason, "reason", "", "why (the Loop re-plans with it)")
	c.AddCommand(reject)
	var all, dryRun bool
	purge := &cobra.Command{
		Use:   "purge",
		Short: "Delete finished Loops aw no longer needs, without waiting for loop_retention (human only)",
		Long: "Delete this project's finished Loops that a later round replaced, or whose task is closed or\n" +
			"gone. The watcher does this itself once they've been finished for [coxswain] loop_retention\n" +
			"(default 24h). With --all, also delete open tasks' finished latest rounds: aw then can't retry\n" +
			"or redeliver them. A running Loop is never deleted.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := human("purge"); err != nil {
				return err
			}
			p, err := d.load()
			if err != nil {
				return err
			}
			cx, err := d.cox(p)
			if err != nil {
				return err
			}
			ls, err := cx.List()
			if err != nil {
				return err
			}
			got, err := p.dispatcher(cx, d.Now).Purge(ls, all, dryRun)
			out := cmd.OutOrStdout()
			verb := "deleted"
			if dryRun {
				verb = "would delete"
			}
			for _, n := range got.Loops {
				fmt.Fprintf(out, "%s %s\n", verb, n)
			}
			for _, b := range got.Branches {
				fmt.Fprintf(out, "%s branch %s\n", verb, b)
			}
			if len(got.Loops)+len(got.Branches) == 0 && err == nil {
				fmt.Fprintln(out, "nothing to purge")
			}
			return err
		},
	}
	purge.Flags().BoolVar(&all, "all", false, "also open tasks' finished latest rounds")
	purge.Flags().BoolVar(&dryRun, "dry-run", false, "list what would be deleted")
	c.AddCommand(purge)
	return c
}

// passThrough runs kubectl-cox <verb> <loop> <extra...> and prints its output.
func passThrough(cmd *cobra.Command, client func() (*coxswain.Client, error), ref, verb string, extra ...string) error {
	cx, err := client()
	if err != nil {
		return err
	}
	ns, name, err := findLoop(cx, ref)
	if err != nil {
		return err
	}
	out, err := cx.Cox(ns, append([]string{verb, name}, extra...)...)
	cmd.OutOrStdout().Write(out)
	return err
}

// D160: approve and reject read the plan before writing anything, so while coxswain's
// plan-reading peek pod is still pending they fail harmlessly; retry them.
const (
	peekPending  = "plan peek pod did not run"
	peekTries    = 3
	peekInterval = 15 * time.Second
)

// planPassThrough is passThrough for approve and reject: a pending peek pod is retried up to
// peekTries times in all, peekInterval apart (D160). Any other error fails at once.
func (d Deps) planPassThrough(cmd *cobra.Command, client func() (*coxswain.Client, error), ref, verb string, extra ...string) error {
	cx, err := client()
	if err != nil {
		return err
	}
	ns, name, err := findLoop(cx, ref)
	if err != nil {
		return err
	}
	sleep := d.Sleep
	if sleep == nil {
		sleep = time.Sleep
	}
	for try := 1; ; try++ {
		out, err := cx.Cox(ns, append([]string{verb, name}, extra...)...)
		if err == nil || !strings.Contains(err.Error()+string(out), peekPending) {
			cmd.OutOrStdout().Write(out)
			return err
		}
		if try == peekTries {
			return fmt.Errorf("aw loop %s: tried %d times and coxswain's plan-reading pod never started; try again shortly", verb, peekTries)
		}
		fmt.Fprintf(cmd.ErrOrStderr(), "plan-reading pod pending, retrying in %s (%d/%d)\n", peekInterval, try+1, peekTries)
		sleep(peekInterval)
	}
}

func ago(now, t time.Time) string {
	if t.IsZero() {
		return "-"
	}
	d := now.Sub(t)
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%ds", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%dh", int(d.Hours()))
	}
	return fmt.Sprintf("%dd", int(d.Hours()/24))
}

// loopStarter is what aw loop template prints (D112). aw sets the Loop's name, labels, goal,
// workspace, delivery and approval itself, so a template holds only the rest.
const loopStarter = `# A Loop template for a remote agent: aw fills in metadata, spec.goal, spec.workspace,
# spec.delivery and spec.approval (Manual) when it dispatches a task. A task body's
# ` + "```checks" + ` block (one command a line) replaces verify.acceptanceChecks.
spec:
  # policyRefs: [go-toolchain]   # AgentPolicies in the namespace: a go build/test check needs
  #                              # proxy.golang.org, sum.golang.org and storage.googleapis.com,
  #                              # where the proxy redirects large module zips (coxswain's go-toolchain sample)
  agent:
    # harness: claude-code   # an adapter the operator lists; empty = the reference runner
    model: qwen4-35b-a3b-pool
    modelEndpoint: 192.168.1.20:8000
    endpointSecretRef: aw-model
  verify:
    preset: go
    acceptanceChecks:
      - go build ./...
      - go test ./...
`

// rulesAllow refuses an agent's approve of a plan that breaks aw's rules (D170), naming the rule.
func (d Deps) rulesAllow(client func() (*coxswain.Client, error), ref string) error {
	p, err := d.load()
	if err != nil {
		return err
	}
	cx, err := client()
	if err != nil {
		return err
	}
	ns, name, err := findLoop(cx, ref)
	if err != nil {
		return err
	}
	sleep := d.Sleep
	if sleep == nil {
		sleep = time.Sleep
	}
	var reason string
	for try := 1; ; try++ { // D160: the plan is read by the same peek pod, which may be pending
		if reason, _, err = p.checkPlan(cx, coxswain.Loop{Namespace: ns, Name: name}); err == nil || !strings.Contains(err.Error(), peekPending) || try == peekTries {
			break
		}
		sleep(peekInterval)
	}
	if err != nil {
		return fmt.Errorf("aw loop approve: couldn't read the plan to check it against aw's rules: %w", err)
	}
	if reason != "" {
		return fmt.Errorf("aw loop approve: refused: %s. Reject it with the reason, or leave it for the human", reason)
	}
	return nil
}

// checkPlan reads a Loop's plan and returns the first of aw's rules it breaks, or "" (D170).
func (p *project) checkPlan(cx *coxswain.Client, l coxswain.Loop) (stop, note string, err error) {
	out, err := cx.Cox(l.Namespace, "plan", l.Name)
	if err != nil {
		return "", "", err
	}
	a := p.Config.Auto
	r := auto.Rules{Protect: a.Protect, MaxPlanBytes: a.MaxPlanBytes, TokensPerDay: p.Cluster.Loops.TokensPerDay}
	if r.TokensPerDay > 0 && p.stateDir != "" {
		if r.Spent, err = capacity.SpentToday(filepath.Join(p.stateDir, "loop-tokens.json"), time.Now()); err != nil {
			return "", "", err
		}
	}
	return r.Check(string(out)), r.Mentions(string(out)), nil
}
