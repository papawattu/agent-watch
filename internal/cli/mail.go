package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"agent-watch/internal/mail"
	"agent-watch/internal/task"
)

func mailCmd(d Deps) *cobra.Command {
	c := &cobra.Command{Use: "mail", Short: "Send and read mail between agents and the human"}
	c.AddCommand(sendCmd(d), inboxCmd(d), readCmd(d), replyCmd(d), threadCmd(d), purgeCmd(d))
	return c
}

// body returns -m if given, else stdin.
func body(cmd *cobra.Command, m string) (string, error) {
	if m == "" {
		b, err := io.ReadAll(cmd.InOrStdin())
		if err != nil {
			return "", err
		}
		m = string(b)
	}
	if m != "" && !strings.HasSuffix(m, "\n") {
		m += "\n"
	}
	return m, nil
}

func sendCmd(d Deps) *cobra.Command {
	var subject, kind, taskID, msg, priority string
	var cc []string
	c := &cobra.Command{
		Use:   "send [<to>[,<to>...]]",
		Short: "Send a message (body from -m or stdin). Addresses: agent, persona, @persona, @team, human",
		Long: `Sends a message, with the body from -m or stdin. Addresses: agent, persona, @persona, @team, human.

A kind that moves a task (approved, changes-requested, merged, qa-passed, qa-failed, accepted,
rejected, blocked, with --task) goes to whoever acts on the task next, whomever you name: leave <to>
out. Other agents you name don't get it, and the output says so. The human gets it when named.`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			p, err := d.load()
			if err != nil {
				return err
			}
			me, err := d.me(p)
			if err != nil {
				return err
			}
			var to []string
			if len(args) > 0 {
				to = strings.Split(args[0], ",")
			} else if taskID == "" || !task.Routed(kind) {
				return fmt.Errorf("say who to mail: only a kind that moves a task, with --task, goes to whoever acts next without it")
			} else {
				to, cc = cc, nil // --cc human alone
			}
			b, err := body(cmd, msg)
			if err != nil {
				return err
			}
			m, err := p.Store.Send(&mail.Message{From: me, To: to, Cc: cc,
				Subject: subject, Kind: kind, Task: taskID, Priority: priority, Body: b})
			if err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "sent %s to %s\n%s", m.ID, sentTo(m), noteHint(p, m))
			return nil
		},
	}
	f := c.Flags()
	f.StringVarP(&subject, "subject", "s", "", "subject")
	f.StringVarP(&msg, "message", "m", "", "body (default: read stdin)")
	f.StringVar(&kind, "kind", "", "message kind, e.g. task, review-request, approved, bug")
	f.StringVar(&taskID, "task", "", "task id, e.g. T-7")
	f.StringVar(&priority, "priority", "", "low | normal | urgent")
	f.StringSliceVar(&cc, "cc", nil, "cc recipients")
	return c
}

// noteHint tells an agent that mailed another one the status of a task that a note would do (D234), or
// is "": where the human is the only one told, or the sender can't write one.
func noteHint(p *project, m *mail.Message) string {
	if m.Kind != "status" || m.Task == "" || m.From == mail.Human ||
		!slices.ContainsFunc(slices.Concat(m.To, m.Cc), func(n string) bool { return n != mail.Human }) {
		return ""
	}
	if t, err := p.Tasks.Get(m.Task); err != nil || p.Tasks.MayNote(t, m.From) != nil {
		return ""
	}
	return fmt.Sprintf("Next time a note would do, if nobody has to act on it: aw task note %s -m \"...\" (no mail, and it stays with the task)\n", m.Task)
}

type inboxRow struct {
	ID      string    `json:"id"`
	From    string    `json:"from"`
	To      []string  `json:"to"`
	Subject string    `json:"subject"`
	Kind    string    `json:"kind"`
	Task    string    `json:"task"`
	Date    time.Time `json:"date"`
	Seen    bool      `json:"seen"`
}

func inboxCmd(d Deps) *cobra.Command {
	var unread, asJSON bool
	var box string
	c := &cobra.Command{
		Use:   "inbox",
		Short: "List your messages (* = unread)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			p, err := d.load()
			if err != nil {
				return err
			}
			if box == "" {
				if box, err = d.me(p); err != nil {
					return err
				}
			}
			es, err := p.Store.List(box, unread)
			if err != nil {
				return err
			}
			rows := []inboxRow{}
			for _, e := range es {
				m := e.Message
				rows = append(rows, inboxRow{ID: m.ID, From: m.From, To: m.To, Subject: m.Subject, Kind: m.Kind, Task: m.Task, Date: m.Date, Seen: e.Seen})
			}
			out := cmd.OutOrStdout()
			if asJSON {
				return json.NewEncoder(out).Encode(rows)
			}
			if len(rows) == 0 {
				fmt.Fprintf(out, "no messages for %s\n", box)
				return nil
			}
			tw := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
			fmt.Fprintln(tw, " \tID\tFROM\tSUBJECT\tKIND\tTASK\tAGE")
			for _, r := range rows {
				mark := "*"
				if r.Seen {
					mark = " "
				}
				fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%s\n", mark, r.ID, r.From, r.Subject, dash(r.Kind), dash(r.Task), age(d.Now(), r.Date))
			}
			return tw.Flush()
		},
	}
	c.Flags().BoolVar(&unread, "unread", false, "only unread")
	c.Flags().BoolVar(&asJSON, "json", false, "JSON output")
	c.Flags().StringVar(&box, "box", "", "read another mailbox (operator use)")
	return c
}

func dash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

func age(now, t time.Time) string {
	d := now.Sub(t)
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%ds", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%dh", int(d.Hours()))
	default:
		return fmt.Sprintf("%dd", int(d.Hours()/24))
	}
}

func printMessage(w io.Writer, m *mail.Message) {
	fmt.Fprintf(w, "ID: %s\nFrom: %s\nTo: %s\n", m.ID, m.From, strings.Join(m.To, ", "))
	if len(m.Cc) > 0 {
		fmt.Fprintf(w, "Cc: %s\n", strings.Join(m.Cc, ", "))
	}
	fmt.Fprintf(w, "Date: %s\nSubject: %s\n", m.Date.Format(time.RFC3339), m.Subject)
	if m.Kind != "" {
		fmt.Fprintf(w, "Kind: %s\n", m.Kind)
	}
	if m.Task != "" {
		fmt.Fprintf(w, "Task: %s\n", m.Task)
	}
	if m.Priority != "" {
		fmt.Fprintf(w, "Priority: %s\n", m.Priority)
	}
	fmt.Fprintf(w, "\n%s", m.Body)
}

func readCmd(d Deps) *cobra.Command {
	return &cobra.Command{
		Use:   "read <id|latest>",
		Short: "Print a message and mark it read",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			p, err := d.load()
			if err != nil {
				return err
			}
			me, err := d.me(p)
			if err != nil {
				return err
			}
			e, err := p.Store.Read(me, args[0])
			if err != nil {
				return err
			}
			printMessage(cmd.OutOrStdout(), e.Message)
			return nil
		},
	}
}

func replyCmd(d Deps) *cobra.Command {
	var kind, msg, priority string
	c := &cobra.Command{
		Use:   "reply <id|latest>",
		Short: "Reply to the sender of a message (body from -m or stdin)",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			p, err := d.load()
			if err != nil {
				return err
			}
			me, err := d.me(p)
			if err != nil {
				return err
			}
			b, err := body(cmd, msg)
			if err != nil {
				return err
			}
			m, err := p.Store.Reply(me, args[0], mail.Message{Body: b, Kind: kind, Priority: priority})
			if err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "sent %s to %s\n%s", m.ID, sentTo(m), noteHint(p, m))
			return nil
		},
	}
	c.Flags().StringVarP(&msg, "message", "m", "", "body (default: read stdin)")
	c.Flags().StringVar(&kind, "kind", "", "message kind")
	c.Flags().StringVar(&priority, "priority", "", "low | normal | urgent")
	return c
}

func threadCmd(d Deps) *cobra.Command {
	return &cobra.Command{
		Use:   "thread <id|latest>",
		Short: "Print the whole conversation a message belongs to",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			p, err := d.load()
			if err != nil {
				return err
			}
			me, err := d.me(p)
			if err != nil {
				return err
			}
			es, err := p.Store.Thread(me, args[0])
			if err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			for i, e := range es {
				if i > 0 {
					fmt.Fprintln(out, "\n----------------------------------------")
				}
				printMessage(out, e.Message)
			}
			return nil
		},
	}
}
