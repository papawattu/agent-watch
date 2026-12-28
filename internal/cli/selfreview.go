package cli

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"agent-watch/internal/decisions"
	"agent-watch/internal/lessons"
	"agent-watch/internal/mail"
	"agent-watch/internal/review"
)

// reviewOn reports whether the watcher runs the self-review job (D219): in auto mode, or as
// [review] enabled says.
func (p *project) reviewOn() bool {
	if on := p.Config.Review.Enabled; on != nil {
		return *on
	}
	return p.Config.AutoOn()
}

func (p *project) reviews() *review.Store {
	return &review.Store{Dir: filepath.Join(p.Home, "state", "reviews")}
}

// reviewJob is the built-in job review (D219): once a week, outside [schedule] quiet hours, one
// --kind lessons mail to the task.manage holders asking them to review their own process, with
// the week's process sections. With nothing in those it isn't mailed: it would wake the
// orchestrator for nothing. force (aw lessons self-review) asks now, whatever they hold.
func (p *project) reviewJob(d Deps, w io.Writer, force bool) error {
	now, dir := d.Now(), filepath.Join(p.Home, "state")
	st, err := review.LoadState(dir)
	if err != nil {
		return err
	}
	if !force && !st.Due(now) {
		fmt.Fprintf(w, "review: the next self-review is due at %s\n", stampOf(st.Last.Add(review.Every)))
		return nil
	}
	if !force && p.Config.Schedule.InQuiet(now) {
		fmt.Fprintf(w, "review: quiet hours (%s): the self-review waits for the next look\n", p.Config.Schedule.Quiet)
		return nil
	}
	to := p.holders("task.manage")
	if len(to) == 0 {
		fmt.Fprintln(w, "review: no agent holds task.manage: nobody to ask")
		return nil
	}
	since := st.Since(now)
	dg, err := p.lessonsDigest(d, since, now, time.Time{})
	if err != nil {
		return err
	}
	if !force && !dg.Process.Findings() {
		fmt.Fprintf(w, "review: the process sections found nothing since %s\n", stampOf(since))
		return review.SaveState(dir, review.State{Last: now})
	}
	earlier, err := p.reviews().List()
	if err != nil {
		return err
	}
	found, err := p.groomFind(now)
	if err != nil {
		return err
	}
	if _, err := p.Store.Send(&mail.Message{From: mail.Watcher, To: to, Kind: "lessons", Priority: "normal",
		Subject: "self-review " + now.Local().Format("2006-01-02"),
		Body:    review.Ask(since, now, lessons.FormatProcess(dg.Process, now), earlier, found)}); err != nil {
		return fmt.Errorf("mailing the self-review: %w", err)
	}
	fmt.Fprintf(w, "review: asked %s for a self-review since %s\n", strings.Join(to, ", "), stampOf(since))
	return review.SaveState(dir, review.State{Last: now, To: to})
}

// reviewDecisions are the proposals waiting for the human, as one decision (D198).
func (p *project) reviewDecisions() ([]decisions.Decision, error) {
	ps, err := p.reviews().List()
	if err != nil {
		return nil, err
	}
	return review.Decisions(ps), nil
}

// reviewLine is the self-review's line in the summary when no proposal waits ("" = none).
func (p *project) reviewLine(since time.Time) string {
	st, err := review.LoadState(filepath.Join(p.Home, "state"))
	if err != nil {
		return "Self-review: " + err.Error()
	}
	ps, err := p.reviews().List()
	if err != nil {
		return "Self-review: " + err.Error()
	}
	return review.Line(st, ps, since)
}

func selfReviewCmd(d Deps) *cobra.Command {
	return &cobra.Command{
		Use: "self-review", Short: "Ask the orchestrator to review its own process now (human only)", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if d.Getenv("AW_AGENT") != "" {
				return errors.New("aw lessons self-review is for the human: the watcher asks once a week by itself")
			}
			p, err := d.load()
			if err != nil {
				return err
			}
			return p.reviewJob(d, cmd.OutOrStdout(), true)
		},
	}
}

// proposalPatch checks a proposal's patch: one file, under .aw/, the kind of file its WHERE says.
func (p *project) proposalPatch(pr review.Proposal, patch []byte) error {
	if pr.Where != review.Persona && pr.Where != review.Config {
		return fmt.Errorf("a %s proposal takes no patch: it goes in your notes", pr.Where)
	}
	_, err := p.patchTarget(pr, patch)
	return err
}

// patchTarget is the lesson target (D203) of a proposal with its patch: persona:<name> or settings.
func (p *project) patchTarget(pr review.Proposal, patch []byte) (string, error) {
	files, err := lessons.CheckPatch(p.Root, p.homeRel(), patch)
	if err != nil {
		return "", err
	}
	if len(files) != 1 {
		return "", fmt.Errorf("the patch changes %d files: a proposal changes one", len(files))
	}
	rest := strings.TrimPrefix(files[0], p.homeRel()+"/")
	if pr.Where == review.Config {
		if rest != "aw.toml" {
			return "", fmt.Errorf("a config proposal changes aw.toml, not %s", files[0])
		}
		return "settings", nil
	}
	name, ok := strings.CutPrefix(rest, "personas/")
	name, ok2 := strings.CutSuffix(name, ".md")
	if !ok || !ok2 || p.Personas[name] == nil {
		return "", fmt.Errorf("a persona proposal changes a persona's file, not %s", files[0])
	}
	return "persona:" + name, nil
}

func proposeCmd(d Deps) *cobra.Command {
	var msg string
	var patches []string
	var none bool
	c := &cobra.Command{
		Use:   "propose [-m <lines>] [--patch 1=file.diff]... | --none",
		Short: "Answer a self-review: proposals in the fixed format, one a line, from -m or stdin (task.manage)",
		Long: `Files the proposals of a self-review (D219), one a line, from -m or stdin:

  ` + review.Format + `

FINDING needs evidence (counts, or task and mail ids). A line not in the format refuses them all;
at most ` + strconv.Itoa(review.Max) + ` go in one review. One that repeats an earlier proposal not adopted, or what aw groom
already found, is dropped, with why.

--patch n=file.diff adds the change for the n-th proposal, a persona or config one: a unified
diff, relative to the project root, of one persona file or aw.toml under .aw/. It's applied only
when the human adopts the proposal. --none says nothing is worth proposing.

They're kept in .aw/state/reviews/<date>.md and mailed to the human, who rules each one, and to
the orchestrator.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			p, me, err := d.caller()
			if err != nil {
				return err
			}
			if err := require(p, me, "task.manage"); err != nil {
				return err
			}
			if none && (cmd.Flags().Changed("message") || len(patches) > 0) {
				return errors.New("--none or proposals, not both")
			}
			var ps []review.Proposal
			if !none {
				if !cmd.Flags().Changed("message") {
					raw, err := io.ReadAll(d.Stdin)
					if err != nil {
						return err
					}
					msg = string(raw)
				}
				if ps, err = review.Parse(msg); err != nil {
					return err
				}
				if len(ps) == 0 {
					return errors.New("no proposals: give them with -m or on stdin, or say --none")
				}
			}
			diffs := map[int][]byte{}
			for _, x := range patches {
				at, name, ok := strings.Cut(x, "=")
				n, err := strconv.Atoi(at)
				if !ok || err != nil || n < 1 || n > len(ps) || diffs[n] != nil {
					return fmt.Errorf("--patch %s: want n=file.diff, with n a proposal from 1 to %d, once each", x, len(ps))
				}
				if !filepath.IsAbs(name) {
					cwd, err := d.Getwd()
					if err != nil {
						return err
					}
					name = filepath.Join(cwd, name)
				}
				if diffs[n], err = os.ReadFile(name); err != nil {
					return err
				}
				if err := p.proposalPatch(ps[n-1], diffs[n]); err != nil {
					return fmt.Errorf("proposal %d: %w", n, err)
				}
			}
			now := d.Now()
			found, err := p.groomFind(now)
			if err != nil {
				return err
			}
			kept, dropped, err := p.reviews().Add(ps, diffs, found, me, now)
			if err != nil {
				return err
			}
			dir := filepath.Join(p.Home, "state")
			st, err := review.LoadState(dir)
			if err != nil {
				return err
			}
			st.Answered, st.Proposed = now, len(kept)
			if err := review.SaveState(dir, st); err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			for _, x := range dropped {
				fmt.Fprintf(out, "dropped: %s\n  %s\n", x.Proposal.Line(), x.Why)
			}
			if len(kept) == 0 {
				fmt.Fprintln(out, "nothing proposed")
				return nil
			}
			to := []string{mail.Human}
			for _, a := range p.holders("task.manage") {
				to = append(to, a)
			}
			var b strings.Builder
			fmt.Fprintf(&b, "%s reviewed its own process and proposes:\n\n", me)
			for _, pr := range kept {
				b.WriteString(p.reviews().Show(pr) + "\n")
			}
			b.WriteString("The human rules each one; nothing changes before that:\n" +
				"  aw lessons rule R-n adopt | reject -m \"why\" | defer\n" +
				"Adopting one with a patch applies it, so read the patch first. aw lessons proposals lists what waits.\n")
			if _, err := p.Store.Send(&mail.Message{From: mail.Watcher, To: to, Kind: "lessons", Priority: "normal",
				Subject: fmt.Sprintf("self-review %s: %d proposed", now.Local().Format("2006-01-02"), len(kept)), Body: b.String()}); err != nil {
				return fmt.Errorf("the proposals are filed, but mailing them failed: %w", err)
			}
			ids := make([]string, len(kept))
			for i, pr := range kept {
				ids[i] = pr.ID
			}
			fmt.Fprintf(out, "filed %s and mailed %s\n", strings.Join(ids, ", "), strings.Join(to, ", "))
			return nil
		},
	}
	f := c.Flags()
	f.StringVarP(&msg, "message", "m", "", "the proposals, one a line (default: read stdin)")
	f.StringArrayVar(&patches, "patch", nil, "n=file.diff: the change the n-th proposal makes")
	f.BoolVar(&none, "none", false, "nothing is worth proposing")
	return c
}

// shownProposal is a proposal in --json, with what its patch changes.
type shownProposal struct {
	review.Proposal
	Diff      string `json:"diff,omitempty"`
	DiffError string `json:"diff_error,omitempty"`
}

func proposalsCmd(d Deps) *cobra.Command {
	var asJSON, all bool
	c := &cobra.Command{
		Use: "proposals", Short: "The self-review's proposals you haven't settled (--all: every one)", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			p, err := d.load()
			if err != nil {
				return err
			}
			ps, err := p.reviews().List()
			if err != nil {
				return err
			}
			if !all {
				ps = slices.DeleteFunc(ps, review.Proposal.Settled)
			}
			out := cmd.OutOrStdout()
			if asJSON {
				shown := make([]shownProposal, len(ps))
				for i, pr := range ps {
					shown[i].Proposal = pr
					raw, err := p.reviews().Patch(pr)
					if err != nil {
						shown[i].DiffError = err.Error()
					}
					shown[i].Diff = string(raw)
				}
				return writeJSON(out, shown)
			}
			if len(ps) == 0 {
				fmt.Fprintln(out, "no proposals")
				return nil
			}
			for _, pr := range ps {
				fmt.Fprint(out, p.reviews().Show(pr))
			}
			if !all {
				fmt.Fprintln(out, "\naw lessons rule R-n adopt | reject -m \"why\" | defer")
			}
			return nil
		},
	}
	c.Flags().BoolVar(&asJSON, "json", false, "JSON output")
	c.Flags().BoolVar(&all, "all", false, "the adopted and rejected ones too")
	return c
}

// adopt does what adopting a proposal means, and says it. With a patch: a lesson with it, accepted
// at once (D203). Otherwise the agent that proposed it is told to go on: to file the patch as a
// lesson, which the human accepts, or to write a habit or an observation in its own notes (D212).
func (p *project) adopt(d Deps, pr *review.Proposal) error {
	if pr.Patch != "" {
		s := p.lessonStore(d)
		patch, err := p.reviews().Patch(*pr) // these bytes are what's applied, whatever the lesson's copy says
		if err != nil {
			return err
		}
		var l *lessons.Lesson
		if pr.Lesson != "" { // adopting it failed before: the same lesson again
			l, err = s.Get(pr.Lesson)
		} else {
			var target string
			if target, err = p.patchTarget(*pr, patch); err != nil {
				return err
			}
			l, err = s.New(pr.By, target, pr.Proposal, fmt.Sprintf("Evidence: %s\nChange: %s (self-review %s, risk %s)\n", pr.Finding, pr.Proposal, pr.ID, pr.Risk), patch)
		}
		if err != nil {
			return err
		}
		pr.Lesson = l.ID
		switch l.State {
		case lessons.Proposed:
			if pr.Outcome, err = p.acceptLesson(d, l, patch); err != nil {
				return err
			}
		default: // the human settled it with aw lesson meanwhile
			pr.Outcome = l.ID + " " + l.State
		}
		return nil
	}
	var do string
	switch pr.Where {
	case review.Persona:
		do = "File the change as a lesson with its patch: aw lesson new --target persona:<name> -s \"...\" -m \"...\" --patch file.diff. The human accepts it."
		pr.Outcome = "a lesson with the patch to follow"
	case review.Config:
		do = "File the change as a lesson with its patch: aw lesson new --target settings -s \"...\" -m \"...\" --patch file.diff. The human accepts it."
		pr.Outcome = "a lesson with the patch to follow"
	default:
		do = "Write it in your notes (.aw/notes/<your name>.md), and work by it from now on."
		pr.Outcome = "for its notes"
	}
	to := []string{pr.By}
	if _, ok := p.Config.Agent(pr.By); !ok { // the human's own, or an agent that's gone
		to = p.holders("task.manage")
	}
	if len(to) == 0 {
		pr.Outcome = "no agent to carry it out: make the change by hand"
		return nil
	}
	if _, err := p.Store.Send(&mail.Message{From: mail.Watcher, To: to, Kind: "lessons", Priority: "normal",
		Subject: pr.ID + " adopted: " + pr.Proposal, Body: "The human adopted " + pr.ID + ":\n\n" + pr.Line() + "\n\n" + do + "\n"}); err != nil {
		return fmt.Errorf("telling %s: %w", strings.Join(to, ", "), err)
	}
	pr.Outcome += ", told " + strings.Join(to, ", ")
	return nil
}

func ruleCmd(d Deps) *cobra.Command {
	var why string
	c := &cobra.Command{
		Use:   "rule <R-n> adopt|reject|defer [-m <why>]",
		Short: "Rule a self-review's proposal (human only); reject needs -m",
		Long: `Rules one proposal of a self-review (D219). The human only.

  adopt   with a patch: files it as a lesson and accepts it, which applies the patch, only to files
          under .aw/ (as aw lesson accept does). Read it first: aw lessons proposals shows it. One
          that has changed since it was proposed is refused. Without one, the agent that proposed it is mailed:
          to file the patch as a lesson for you to accept (persona, config), or to write it in its
          own notes (habit, notes).
  reject  needs -m "why", which is recorded, and shown to the orchestrator at its next review
  defer   not now: it leaves aw decisions and stays in aw lessons proposals, to rule later`,
		Args: cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			p, me, err := d.caller()
			if err != nil {
				return err
			}
			if me != mail.Human {
				return fmt.Errorf("only the human rules proposals (you are %s)", me)
			}
			id, verdict := args[0], args[1]
			why = strings.Join(strings.Fields(why), " ")
			if !slices.Contains(review.Verdicts, verdict) {
				return fmt.Errorf("%q is not a verdict (%s)", verdict, strings.Join(review.Verdicts, ", "))
			}
			if verdict == review.Reject && why == "" {
				return errors.New("say why with -m, so the orchestrator doesn't propose it again")
			}
			pr, err := p.reviews().Rule(id, func(pr *review.Proposal) error {
				if verdict == review.Adopt {
					if err := p.adopt(d, pr); err != nil {
						return fmt.Errorf("%s not adopted: %w", pr.ID, err)
					}
				}
				pr.Verdict, pr.Reason, pr.Decided = verdict, why, d.Now()
				return nil
			})
			if err != nil {
				return err
			}
			msg := pr.ID + " " + map[string]string{review.Adopt: "adopted", review.Reject: "rejected", review.Defer: "deferred"}[verdict]
			if pr.Outcome != "" {
				msg += ": " + pr.Outcome
			}
			fmt.Fprintln(cmd.OutOrStdout(), msg)
			return nil
		},
	}
	c.Flags().StringVarP(&why, "message", "m", "", "why")
	return c
}
