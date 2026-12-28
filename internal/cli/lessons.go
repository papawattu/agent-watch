package cli

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"agent-watch/internal/decisions"
	"agent-watch/internal/lessons"
	"agent-watch/internal/mail"
	"agent-watch/internal/usage"
)

// lessonsOn reports whether the watcher runs the lessons job (D203): in auto mode, or with
// [schedule.lessons]; off = true turns it off either way.
func (p *project) lessonsOn() bool {
	s := p.Config.Schedule
	return !s.LessonsOff && (p.Config.AutoOn() || s.Lessons)
}

// lessonsCheck is how often the job looks whether a digest is due: hourly (or every period, if
// shorter), so quiet hours delay a digest by hours, not by a day.
func (p *project) lessonsCheck() time.Duration {
	return min(time.Hour, p.Config.Schedule.LessonsEvery())
}

func (p *project) lessonStore(d Deps) *lessons.Store {
	return &lessons.Store{Dir: filepath.Join(p.Home, "lessons"), Now: d.Now}
}

// lessonsTo is who reviews the digest (Q1): the agent named coach, else the task.manage holders.
func (p *project) lessonsTo() []string {
	if _, ok := p.Config.Agent("coach"); ok {
		return []string{"coach"}
	}
	return p.holders("task.manage")
}

// mailBoxes are every mailbox of the team: the agents', the human's and the watcher's.
func (p *project) mailBoxes() []string {
	boxes := []string{mail.Human, mail.Watcher}
	for _, a := range p.Config.Agents {
		boxes = append(boxes, a.Name)
	}
	return boxes
}

// allMail is every message the team sent, once each, from the senders' sent folders. It reads all
// of them: the digest's counts must not depend on a cap on listing an inbox (#17, D215).
func (p *project) allMail() ([]*mail.Message, error) {
	seen := map[string]bool{}
	var out []*mail.Message
	for _, box := range p.mailBoxes() {
		es, err := p.Store.Sent(box)
		if err != nil {
			return nil, err
		}
		for _, e := range es {
			if !seen[e.Message.ID] {
				seen[e.Message.ID] = true
				out = append(out, e.Message)
			}
		}
	}
	return out, nil
}

// reapplied are the times each task's reverted merge was merged again unchanged: git's
// "Reapply T-n:" commits (D190). Not a git repository: none.
func (p *project) reapplied() map[string][]time.Time {
	out := map[string][]time.Time{}
	raw, err := exec.Command("git", "-C", p.Root, "log", "--format=%ct %s", "HEAD").Output()
	if err != nil {
		return out
	}
	for _, line := range strings.Split(string(raw), "\n") {
		ts, subject, _ := strings.Cut(line, " ")
		rest, ok := strings.CutPrefix(subject, "Reapply ")
		if !ok {
			continue
		}
		id, _, ok := strings.Cut(rest, ":")
		sec, err := strconv.ParseInt(ts, 10, 64)
		if ok && err == nil {
			out[id] = append(out[id], time.Unix(sec, 0))
		}
	}
	return out
}

// lessonsDigest builds the digest from since to now; last is the previous digest's mail.
func (p *project) lessonsDigest(d Deps, since, now, last time.Time) (lessons.Digest, error) {
	turns, err := p.turns(d.claudeHome(), &usage.Reader{Prices: p.Config.Prices})
	if err != nil {
		return lessons.Digest{}, err
	}
	ts, err := p.Tasks.List()
	if err != nil {
		return lessons.Digest{}, err
	}
	ms, err := p.allMail()
	if err != nil {
		return lessons.Digest{}, err
	}
	wakes, err := usage.ReadWakes(p.wakeLog())
	if err != nil {
		return lessons.Digest{}, err
	}
	ls, err := p.lessonStore(d).List()
	if err != nil {
		return lessons.Digest{}, err
	}
	ds, err := p.decide(d).Current(now)
	if err != nil {
		return lessons.Digest{}, err
	}
	in := p.processInputs()
	in.Since, in.Now, in.Last, in.Turns, in.Tasks, in.Mail, in.Wakes = since, now, last, turns, ts, ms, wakes
	in.Reapplied, in.Lessons, in.Decisions = p.reapplied(), ls, ds.Decisions
	return lessons.Build(in), nil
}

// processInputs is what the digest's process sections go by (D215), from the config.
func (p *project) processInputs() lessons.Inputs {
	s := p.Config.Settings
	return lessons.Inputs{Sections: *p.Config.Review.Sections, IdleAfter: s.IdleAfter.D, TaskStale: s.TaskStale.D, Holders: p.holders}
}

// lessonsJob is the built-in job (D203): once a period, outside [schedule] quiet hours, one
// --kind lessons mail at Normal priority with the digest since the last, to the coach or the
// task.manage holders. force (aw lessons review) sends one now, even an empty one. Otherwise a
// digest with nothing in it isn't mailed: it would wake the coach for nothing.
func (p *project) lessonsJob(d Deps, w io.Writer, force bool) error {
	now := d.Now()
	dir := filepath.Join(p.Home, "state")
	st, err := lessons.LoadState(dir)
	if err != nil {
		return err
	}
	period := p.Config.Schedule.LessonsEvery()
	if !force && !st.Due(now, period) {
		fmt.Fprintf(w, "lessons: the next digest is due at %s\n", stampOf(st.Last.Add(period)))
		return nil
	}
	if !force && p.Config.Schedule.InQuiet(now) {
		fmt.Fprintf(w, "lessons: quiet hours (%s): the digest waits for the next look\n", p.Config.Schedule.Quiet)
		return nil
	}
	to := p.lessonsTo()
	if len(to) == 0 {
		fmt.Fprintln(w, "lessons: no coach and no agent holds task.manage: nobody to mail (aw lessons digest prints it)")
		return nil
	}
	since := st.Since(now, period)
	dg, err := p.lessonsDigest(d, since, now, st.Last)
	if err != nil {
		return err
	}
	if dg.Empty() && !force {
		fmt.Fprintf(w, "lessons: nothing since %s worth a review\n", stampOf(since))
	} else {
		if _, err := p.Store.Send(&mail.Message{From: mail.Watcher, To: to, Kind: "lessons", Priority: "normal",
			Subject: "lessons digest " + now.Local().Format("2006-01-02"), Body: lessons.Format(dg)}); err != nil {
			return fmt.Errorf("mailing the lessons digest: %w", err)
		}
		fmt.Fprintf(w, "lessons: mailed %s the lessons digest since %s\n", strings.Join(to, ", "), stampOf(since))
	}
	return lessons.SaveState(dir, lessons.State{Last: now, To: to})
}

func stampOf(t time.Time) string { return t.Local().Format("2006-01-02 15:04") }

// lessonDecisions are the proposed lessons, for aw decisions and the summary (D198).
func (p *project) lessonDecisions(d Deps) func() ([]decisions.Decision, error) {
	return func() ([]decisions.Decision, error) {
		ls, err := p.lessonStore(d).List()
		if err != nil {
			return nil, err
		}
		return lessons.Decisions(ls), nil
	}
}

// homeRel is the .aw dir relative to the project root, as a patch names its files.
func (p *project) homeRel() string {
	rel, err := filepath.Rel(p.Root, p.Home)
	if err != nil {
		return p.Home
	}
	return filepath.ToSlash(rel)
}

func lessonsCmd(d Deps) *cobra.Command {
	c := &cobra.Command{Use: "lessons", Short: "The lessons digest: what the team's tokens, mail and checks did since the last review (D203)"}
	var asJSON, thread bool
	digest := &cobra.Command{
		Use: "digest", Short: "Print the lessons digest since the last review, without mailing it", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			p, err := d.load()
			if err != nil {
				return err
			}
			st, err := lessons.LoadState(filepath.Join(p.Home, "state"))
			if err != nil {
				return err
			}
			now := d.Now()
			dg, err := p.lessonsDigest(d, st.Since(now, p.Config.Schedule.LessonsEvery()), now, st.Last)
			if err != nil {
				return err
			}
			if asJSON {
				return writeJSON(cmd.OutOrStdout(), dg)
			}
			fmt.Fprint(cmd.OutOrStdout(), lessons.Format(dg))
			return nil
		},
	}
	digest.Flags().BoolVar(&asJSON, "json", false, "JSON output")
	review := &cobra.Command{
		Use: "review", Short: "Mail the lessons digest to the coach (or the orchestrator) now (human only)", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if d.Getenv("AW_AGENT") != "" {
				return errors.New("aw lessons review is for the human: the watcher sends the digest by itself")
			}
			p, err := d.load()
			if err != nil {
				return err
			}
			return p.lessonsJob(d, cmd.OutOrStdout(), true)
		},
	}
	read := &cobra.Command{
		Use: "read <id>", Short: "Print a message the digest names, from any mailbox (--thread: its whole thread)", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			p, err := d.load()
			if err != nil {
				return err
			}
			es, err := p.Store.Conversation(p.mailBoxes(), args[0])
			if err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			for i, e := range es {
				if !thread && !strings.HasPrefix(e.Message.ID, args[0]) {
					continue
				}
				if i > 0 && thread {
					fmt.Fprintln(out, "\n----------------------------------------")
				}
				printMessage(out, e.Message)
			}
			return nil
		},
	}
	read.Flags().BoolVar(&thread, "thread", false, "the whole thread")
	c.AddCommand(digest, review, read, selfReviewCmd(d), proposeCmd(d), proposalsCmd(d), ruleCmd(d))
	return c
}

// decider checks that only the human accepts or rejects a lesson (Q3).
func decider(d Deps, p *project) error {
	me, err := d.me(p)
	if err != nil {
		return err
	}
	if me != mail.Human {
		return fmt.Errorf("only the human accepts or rejects lessons (you are %s): propose changes with aw lesson new", me)
	}
	return nil
}

func lessonCmd(d Deps) *cobra.Command {
	c := &cobra.Command{Use: "lesson", Short: "Lessons: changes to personas, protocol, skill, settings, tools or aw, proposed with evidence, decided by the human (D203)"}
	c.AddCommand(lessonNewCmd(d), lessonListCmd(d), lessonShowCmd(d), lessonAcceptCmd(d), lessonRejectCmd(d))
	return c
}

func lessonNewCmd(d Deps) *cobra.Command {
	var target, summary, msg, patchFile string
	c := &cobra.Command{
		Use:   "new --target <t> -s <summary> -m <evidence and change> [--patch file.diff]",
		Short: "File a lesson (any agent); the human is mailed and decides",
		Long: `Files a proposed lesson in .aw/lessons/L-<n>.md and mails the human (--kind lesson).

Targets: persona:<name>, protocol, skill, settings, tools, and aw (a fault in agent-watch itself:
accepting it files an item in agent-watch's backlog, [lessons] aw_backlog, instead of patching
the project). -m holds the evidence (message and task IDs, numbers) and the concrete change.
--patch is a unified diff, relative to the project root, that changes only files under .aw/
(personas, aw.toml); it's kept beside the lesson as L-<n>.diff and applied only when the human
accepts.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			p, me, err := d.caller()
			if err != nil {
				return err
			}
			if err := lessons.ValidTarget(target, func(n string) bool { return p.Personas[n] != nil }); err != nil {
				return err
			}
			var patch []byte
			if patchFile != "" {
				if target == lessons.AW {
					return errors.New("a lesson about aw is filed in aw's backlog, so it takes no patch")
				}
				if !filepath.IsAbs(patchFile) {
					cwd, err := d.Getwd()
					if err != nil {
						return err
					}
					patchFile = filepath.Join(cwd, patchFile)
				}
				if patch, err = os.ReadFile(patchFile); err != nil {
					return err
				}
				if _, err := lessons.CheckPatch(p.Root, p.homeRel(), patch); err != nil {
					return err
				}
			}
			l, err := p.lessonStore(d).New(me, target, summary, msg, patch)
			if err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			if me == mail.Human {
				fmt.Fprintf(out, "filed %s (%s)\n", l.ID, l.Target)
				return nil
			}
			body := l.Body + fmt.Sprintf("\naw lesson show %s\naw lesson accept %s | aw lesson reject %s -m \"why\"\n", l.ID, l.ID, l.ID)
			if _, err := p.Store.Send(&mail.Message{From: me, To: []string{mail.Human}, Kind: "lesson",
				Subject: fmt.Sprintf("%s: %s (%s)", l.ID, l.Summary, l.Target), Body: body}); err != nil {
				return fmt.Errorf("filed %s, but mailing the human failed: %w", l.ID, err)
			}
			fmt.Fprintf(out, "filed %s (%s) and mailed the human\n", l.ID, l.Target)
			return nil
		},
	}
	c.Flags().StringVar(&target, "target", "", "persona:<name>, protocol, skill, settings, tools or aw")
	c.Flags().StringVarP(&summary, "summary", "s", "", "the lesson in one line")
	c.Flags().StringVarP(&msg, "message", "m", "", "the evidence and the change")
	c.Flags().StringVar(&patchFile, "patch", "", "a unified diff changing files under .aw/")
	return c
}

func lessonListCmd(d Deps) *cobra.Command {
	var asJSON bool
	c := &cobra.Command{
		Use: "list", Short: "Every lesson, with its state", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			p, err := d.load()
			if err != nil {
				return err
			}
			ls, err := p.lessonStore(d).List()
			if err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			if asJSON {
				if ls == nil {
					ls = []*lessons.Lesson{}
				}
				return writeJSON(out, ls)
			}
			if len(ls) == 0 {
				fmt.Fprintln(out, "no lessons")
				return nil
			}
			tw := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
			fmt.Fprintln(tw, "ID\tSTATE\tTARGET\tBY\tAGE\tSUMMARY")
			for _, l := range ls {
				fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\n", l.ID, l.State, l.Target, l.By, age(d.Now(), l.Created), short(l.Summary, 80))
			}
			return tw.Flush()
		},
	}
	c.Flags().BoolVar(&asJSON, "json", false, "JSON output")
	return c
}

func lessonShowCmd(d Deps) *cobra.Command {
	return &cobra.Command{
		Use: "show <L-n>", Short: "A lesson: its state, evidence and patch", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			p, err := d.load()
			if err != nil {
				return err
			}
			s := p.lessonStore(d)
			l, err := s.Get(args[0])
			if err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			fmt.Fprintf(out, "%s %s %s: %s\nfiled by %s %s\n", l.ID, l.State, l.Target, l.Summary, l.By, stampOf(l.Created))
			if !l.Decided.IsZero() {
				fmt.Fprintf(out, "decided by %s %s\n", l.DecidedBy, stampOf(l.Decided))
			}
			if l.Reason != "" {
				fmt.Fprintf(out, "rejected: %s\n", l.Reason)
			}
			if l.Outcome != "" {
				fmt.Fprintf(out, "outcome: %s\n", l.Outcome)
			}
			fmt.Fprintf(out, "\n%s", l.Body)
			if path := s.PatchPath(l); path != "" {
				raw, err := os.ReadFile(path)
				if err != nil {
					return err
				}
				fmt.Fprintf(out, "\n%s:\n%s", l.Patch, raw)
			}
			return nil
		},
	}
}

func lessonAcceptCmd(d Deps) *cobra.Command {
	return &cobra.Command{
		Use:   "accept <L-n>",
		Short: "Accept a lesson and apply its patch, which may change only files under .aw/ (human only)",
		Long: `Accepts a proposed lesson (the human only). Its patch is checked to change only files under
.aw/ (else nothing happens and the lesson stays proposed) and applied with git apply; one that
doesn't apply leaves every file as it was, and the lesson is accepted for you to make the change
by hand. Applied, a persona's change takes effect at the agent's next restart. A lesson about aw
is added to agent-watch's backlog ([lessons] aw_backlog), or kept in .aw/lessons only.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			p, err := d.load()
			if err != nil {
				return err
			}
			if err := decider(d, p); err != nil {
				return err
			}
			s := p.lessonStore(d)
			l, err := s.Get(args[0])
			if err != nil {
				return err
			}
			if l.State != lessons.Proposed {
				return fmt.Errorf("%s is %s: only a proposed lesson is decided", l.ID, l.State)
			}
			var patch []byte
			if path := p.lessonStore(d).PatchPath(l); path != "" {
				if patch, err = os.ReadFile(path); err != nil {
					return err
				}
			}
			msg, err := p.acceptLesson(d, l, patch)
			if err != nil {
				return err
			}
			fmt.Fprintln(cmd.OutOrStdout(), msg)
			return nil
		},
	}
}

// acceptLesson accepts a proposed lesson for the human: it applies patch (nil = it has none),
// confined to .aw/, or files an aw lesson in aw's backlog, and saves what came of it. On an error
// it stays proposed.
func (p *project) acceptLesson(d Deps, l *lessons.Lesson, patch []byte) (string, error) {
	s, now := p.lessonStore(d), d.Now()
	state, outcome := lessons.Accepted, "it has no patch: make the change by hand"
	switch {
	case l.Target == lessons.AW:
		state, outcome = lessons.Accepted, "kept in .aw/lessons only: set [lessons] aw_backlog to agent-watch's PLAN.md to file it there"
		if plan := p.Config.Lessons.AWBacklog; plan != "" {
			if !filepath.IsAbs(plan) {
				plan = filepath.Join(p.Root, plan)
			}
			line := fmt.Sprintf("%s (lesson %s from %s, %s): %s", l.Summary, l.ID, p.Config.Settings.Project, now.Local().Format("2006-01-02"),
				strings.Join(strings.Fields(l.Body), " "))
			if err := lessons.AppendBacklog(plan, line); err != nil {
				return "", fmt.Errorf("filing %s in aw's backlog: %w", l.ID, err)
			}
			state, outcome = lessons.Applied, "filed in "+plan
		}
	case patch != nil:
		files, err := lessons.Apply(p.Root, p.homeRel(), patch)
		var na lessons.NotApplied
		switch {
		case errors.As(err, &na):
			outcome = err.Error()
		case err != nil:
			return "", fmt.Errorf("%s not accepted: %w", l.ID, err)
		default:
			state, outcome = lessons.Applied, "patched "+strings.Join(files, ", ")
			if restart := personasIn(files, p.homeRel()); restart != "" {
				outcome += " (" + restart + " at its next restart)"
			}
		}
	}
	l.State, l.Outcome, l.Decided, l.DecidedBy = state, outcome, now, mail.Human
	if err := s.Save(l); err != nil {
		return "", err
	}
	if state == lessons.Accepted && patch != nil && l.Target != lessons.AW {
		return fmt.Sprintf("%s accepted, but %s", l.ID, outcome), nil
	}
	return fmt.Sprintf("%s %s: %s", l.ID, state, outcome), nil
}

// personasIn names the personas among the patched files, as "builder takes it" for the output.
func personasIn(files []string, home string) string {
	var names []string
	for _, f := range files {
		if n, ok := strings.CutPrefix(f, home+"/personas/"); ok && strings.HasSuffix(n, ".md") {
			names = append(names, strings.TrimSuffix(n, ".md"))
		}
	}
	switch len(names) {
	case 0:
		return ""
	case 1:
		return names[0] + " takes it"
	}
	return strings.Join(names, ", ") + " take it"
}

func lessonRejectCmd(d Deps) *cobra.Command {
	var why string
	c := &cobra.Command{
		Use: "reject <L-n> -m <why>", Short: "Reject a lesson, with why (human only)", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			p, err := d.load()
			if err != nil {
				return err
			}
			if err := decider(d, p); err != nil {
				return err
			}
			if strings.TrimSpace(why) == "" {
				return errors.New("say why with -m, so the coach doesn't propose it again")
			}
			s := p.lessonStore(d)
			l, err := s.Get(args[0])
			if err != nil {
				return err
			}
			if l.State != lessons.Proposed {
				return fmt.Errorf("%s is %s: only a proposed lesson is decided", l.ID, l.State)
			}
			l.State, l.Reason, l.Decided, l.DecidedBy = lessons.Rejected, strings.TrimSpace(why), d.Now(), mail.Human
			if err := s.Save(l); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "%s rejected\n", l.ID)
			return nil
		},
	}
	c.Flags().StringVarP(&why, "message", "m", "", "why")
	return c
}
