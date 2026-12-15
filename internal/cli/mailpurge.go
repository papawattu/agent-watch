package cli

import (
	"fmt"
	"io"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"agent-watch/internal/mail"
)

// parseAge reads --older-than: a Go duration, or a number of days with a d suffix ("7d").
func parseAge(s string) (time.Duration, error) {
	var d time.Duration
	if n, ok := strings.CutSuffix(s, "d"); ok {
		f, err := strconv.ParseFloat(n, 64)
		if err != nil {
			return 0, fmt.Errorf("--older-than %q: want a duration such as 72h or 7d", s)
		}
		d = time.Duration(f * float64(24*time.Hour))
	} else {
		var err error
		if d, err = time.ParseDuration(s); err != nil {
			return 0, fmt.Errorf("--older-than %q: want a duration such as 72h or 7d", s)
		}
	}
	if d < 0 {
		return 0, fmt.Errorf("--older-than %q: must not be negative", s)
	}
	return d, nil
}

// purgeTally counts one mailbox's purge, or the total.
type purgeTally struct{ finished, old, left int }

func (t *purgeTally) add(o purgeTally) {
	t.finished += o.finished
	t.old += o.old
	t.left += o.left
}

// line is "<box>: 41 marked read (39 finished task, 2 older than 72h), 4 left unread".
func (t purgeTally) line(box, olderThan string, dry bool) string {
	verb := "marked read"
	if dry {
		verb = "would be marked read"
	}
	var why []string
	if t.finished > 0 {
		why = append(why, fmt.Sprintf("%d finished task", t.finished))
	}
	if t.old > 0 {
		why = append(why, fmt.Sprintf("%d older than %s", t.old, olderThan))
	}
	s := fmt.Sprintf("%s: %d %s", box, t.finished+t.old, verb)
	if len(why) > 0 {
		s += " (" + strings.Join(why, ", ") + ")"
	}
	return s + fmt.Sprintf(", %d left unread", t.left)
}

// purgeBoxes is whose inbox aw mail purge works on: an agent only its own; the human its own by
// default, the agents it names, or with all every agent's and its own.
func purgeBoxes(p *project, me string, args []string, all bool) ([]string, error) {
	if me != mail.Human {
		for _, a := range args {
			if a != me {
				return nil, fmt.Errorf("%s may purge only its own mailbox, not %s", me, a)
			}
		}
		if all {
			return nil, fmt.Errorf("%s may purge only its own mailbox, not --all", me)
		}
		return []string{me}, nil
	}
	if all && len(args) > 0 {
		return nil, fmt.Errorf("name mailboxes or pass --all, not both")
	}
	if all {
		var boxes []string
		for _, a := range p.Config.Agents {
			boxes = append(boxes, a.Name)
		}
		return append(boxes, mail.Human), nil
	}
	if len(args) == 0 {
		return []string{mail.Human}, nil
	}
	for _, a := range args {
		if _, ok := p.Config.Agent(a); !ok && a != mail.Human {
			return nil, fmt.Errorf("%q is not an agent in this project", a)
		}
	}
	return args, nil
}

func purgeCmd(d Deps) *cobra.Command {
	var olderThan string
	var keepFinished, all, dry bool
	c := &cobra.Command{
		Use:   "purge [agent...]",
		Short: "Mark stale unread mail read: older than --older-than, or about a finished task (D169)",
		Long: `Mark stale unread mail read (new/ to cur/, as aw mail read does). Nothing is deleted.

Stale: unread and older than --older-than (default 72h; 7d works; 0 turns it off), or naming a
task that is closed, accepted or rejected (--keep-finished turns that off). Mail from the human
to an agent goes only by age. Nothing younger than 1h is touched.

An agent purges its own inbox. The human purges the human inbox, the agents it names, or with
--all every mailbox in the project.`,
		RunE: func(cmd *cobra.Command, args []string) error {
			age, err := parseAge(olderThan)
			if err != nil {
				return err
			}
			p, me, err := d.caller()
			if err != nil {
				return err
			}
			boxes, err := purgeBoxes(p, me, args, all)
			if err != nil {
				return err
			}
			rule := p.purgeRule(age, keepFinished)
			out := cmd.OutOrStdout()
			now := d.Now()
			var total purgeTally
			for _, box := range boxes {
				t, err := purgeBox(out, p.Store, box, rule, now, olderThan, dry)
				if err != nil {
					return err
				}
				total.add(t)
			}
			if len(boxes) > 1 {
				fmt.Fprintln(out, total.line("total", olderThan, dry))
			}
			return nil
		},
	}
	f := c.Flags()
	f.StringVar(&olderThan, "older-than", "72h", "unread and older than this is stale (Go duration or days, e.g. 7d; 0 = off)")
	f.BoolVar(&keepFinished, "keep-finished", false, "don't purge mail about closed, accepted or rejected tasks")
	f.BoolVar(&all, "all", false, "every mailbox in the project (human only)")
	f.BoolVar(&dry, "dry-run", false, "list what would be marked read and change nothing")
	return c
}

// purgeRule is aw mail purge's rule (D169): unread and older than age (0 = off), or, unless
// keepFinished, about a closed, accepted or rejected task. The cleanup job uses it too (D200).
func (p *project) purgeRule(age time.Duration, keepFinished bool) mail.PurgeRule {
	rule := mail.PurgeRule{OlderThan: age}
	if !keepFinished {
		done := map[string]bool{}
		rule.Finished = func(id string) bool {
			f, ok := done[id]
			if !ok {
				t, err := p.Tasks.Get(id)
				f = err == nil && !t.Open()
				done[id] = f
			}
			return f
		}
	}
	return rule
}

// purgeBox marks box's stale unread mail read (or with dry only lists it) and prints its line.
func purgeBox(out io.Writer, s *mail.Store, box string, rule mail.PurgeRule, now time.Time, olderThan string, dry bool) (purgeTally, error) {
	es, err := s.List(box, true)
	if err != nil {
		return purgeTally{}, err
	}
	var t purgeTally
	var listed strings.Builder
	tw := tabwriter.NewWriter(&listed, 0, 4, 2, ' ', 0)
	for _, e := range es {
		m := e.Message
		var why string
		switch rule.Why(m, box, now) {
		case mail.FinishedTask:
			t.finished++
			why = "finished task " + m.Task
		case mail.OlderThan:
			t.old++
			why = "older than " + olderThan
		default:
			t.left++
			continue
		}
		if dry {
			fmt.Fprintf(tw, "  %s\t%s\t%s\t%s\t%s\n", m.ID, m.From, age(now, m.Date), m.Subject, why)
			continue
		}
		if _, err := s.MarkSeen(e); err != nil {
			return t, err
		}
	}
	tw.Flush()
	fmt.Fprintln(out, t.line(box, olderThan, dry))
	fmt.Fprint(out, listed.String())
	return t, nil
}
