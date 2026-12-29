package cli

import (
	"fmt"
	"io"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"agent-watch/internal/agent"
	"agent-watch/internal/task"
	"agent-watch/internal/usage"
)

// claudeHome is where Claude Code keeps its transcripts: $CLAUDE_CONFIG_DIR, else ~/.claude.
func (d Deps) claudeHome() string {
	if h := d.Getenv("CLAUDE_CONFIG_DIR"); h != "" {
		return h
	}
	return filepath.Join(d.Getenv("HOME"), ".claude")
}

// usageSources are the transcripts of every session aw started for the team's agents (D69).
func (p *project) usageSources(claudeHome string, agents []string, sessions func(name string) ([]agent.SessionRecord, error)) ([]usage.Source, error) {
	var out []usage.Source
	find := usage.NewFinder(claudeHome)
	for _, name := range agents {
		recs, err := sessions(name)
		if err != nil {
			return nil, err
		}
		var ss []usage.Session
		for _, r := range recs {
			ss = append(ss, usage.Session{ID: r.ID, Runtime: r.Runtime})
		}
		out = append(out, find.Sources(name, ss, p.Manager.SessionDir(name))...)
	}
	return out, nil
}

func (p *project) wakeLog() string { return filepath.Join(p.Home, "state", "typed.jsonl") }

// logPrompt records a line the human typed into an agent (D75), with its text, so the lessons
// digest can find the same fix typed twice (D203), or with usage.Unsent that the one typed at that time
// wasn't sent. A log failure only warns.
func (p *project) logPrompt(d Deps, at time.Time, agent, kind, text string) {
	if err := usage.LogWake(p.wakeLog(), usage.Wake{At: at, Agent: agent, Kind: kind, Detail: text}); err != nil && d.Stderr != nil {
		fmt.Fprintf(d.Stderr, "aw: the wake log failed: %v\n", err)
	}
}

// taskWindows are when each task's owner held it: from the event that took it out of new to
// its terminal event, or open (D76).
func taskWindows(tasks []*task.Task) []usage.Window {
	var out []usage.Window
	for _, t := range tasks {
		if t.Owner == "" {
			continue
		}
		w := usage.Window{Task: t.ID, Agent: t.Owner, From: t.Created}
		for _, e := range t.History {
			if e.From == task.New && e.To != "" && e.To != task.New {
				w.From = e.At
				break
			}
		}
		if !t.Open() && len(t.History) > 0 {
			w.To = t.History[len(t.History)-1].At
		}
		out = append(out, w)
	}
	return out
}

// turns reads the team's transcripts with r and attributes each turn to a wake and a task.
func (p *project) turns(claudeHome string, r *usage.Reader) ([]usage.Turn, error) {
	r.Lives = p.Config.CacheLives()
	return p.readTurns(claudeHome, p.agentNames(), r,
		turnFiles{p.Manager.Sessions, func() ([]usage.Wake, error) { return usage.ReadWakes(p.wakeLog()) }, p.Tasks.List})
}

func (p *project) agentNames() []string {
	var out []string
	for _, a := range p.Config.Agents {
		out = append(out, a.Name)
	}
	return out
}

// turnFiles is how readTurns reads what it needs beside the transcripts: the TUI keeps what it has read.
type turnFiles struct {
	sessions func(name string) ([]agent.SessionRecord, error)
	wakes    func() ([]usage.Wake, error)
	tasks    func() ([]*task.Task, error)
}

// readTurns is turns for the named agents. It reads nothing of p that changes after it was
// loaded, so the TUI runs it without its lock (T-4): finding the transcripts is a glob over every
// Claude Code project, and parsing them takes longer still. The turns are Attributed's: callers mustn't
// change them, nor keep them past the second call after with the same r (T-44).
func (p *project) readTurns(claudeHome string, agents []string, r *usage.Reader,
	from turnFiles) ([]usage.Turn, error) {
	srcs, err := p.usageSources(claudeHome, agents, from.sessions)
	if err != nil {
		return nil, err
	}
	wakes, err := from.wakes()
	if err != nil {
		return nil, err
	}
	tasks, err := from.tasks()
	if err != nil {
		return nil, err
	}
	return r.Attributed(srcs, wakes, taskWindows(tasks))
}

// usageRow is a usage.Row with its total and its prompt cache, for --json.
type usageRow struct {
	usage.Row
	Tokens int64 `json:"tokens"`
	usage.CacheRow
}

// cacheTable is aw usage's second table (D245): each agent's cold starts, what they wrote again,
// and the times the cache was written again for another reason.
func cacheTable(w io.Writer, rows []usageRow) error {
	tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "AGENT\tCACHE\tCOLD\tREWRITTEN\tOTHER REBUILDS")
	for _, x := range rows {
		cold, again := "-", "-"
		if x.ColdStarts != nil {
			cold, again = fmt.Sprint(*x.ColdStarts), usage.Human(x.ColdTokens)
		}
		var other []string
		for _, c := range slices.Sorted(maps.Keys(x.Rebuilds)) {
			other = append(other, fmt.Sprintf("%d %s", x.Rebuilds[c], c))
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", dash(x.Key), dash(strings.Join(x.Lifetimes, ",")), cold, again, dash(strings.Join(other, ", ")))
	}
	return tw.Flush()
}

func usageCmd(d Deps) *cobra.Command {
	var since, by string
	var asJSON bool
	c := &cobra.Command{
		Use: "usage", Short: "Tokens, cost and tool calls per agent or model, from the harness transcripts", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			group := map[string]func(usage.Turn) string{"agent": usage.ByAgent, "model": usage.ByModel,
				"wake": usage.ByWake, "task": usage.ByTask}[by]
			if group == nil {
				return fmt.Errorf("--by must be agent, model, wake or task, not %q", by)
			}
			from, err := usage.Since(since, d.Now())
			if err != nil {
				return err
			}
			p, err := d.load()
			if err != nil {
				return err
			}
			r := &usage.Reader{Prices: p.Config.Prices, Since: from}
			turns, err := p.turns(d.claudeHome(), r)
			if err != nil {
				return err
			}
			var rows []usageRow
			cache := usage.SumCache(turns, from, group)
			for _, row := range usage.Sum(turns, from, group) {
				rows = append(rows, usageRow{row, row.Tokens(), cache[row.Key]})
			}
			w := cmd.OutOrStdout()
			if asJSON {
				if rows == nil {
					rows = []usageRow{}
				}
				return writeJSON(w, rows)
			}
			head := strings.ToUpper(by)
			tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
			fmt.Fprintf(tw, "%s\tTURNS\tIN\tOUT\tCACHE\tTOKENS\tCOST\tTOOLS\tERRS\n", head)
			for _, x := range rows {
				fmt.Fprintf(tw, "%s\t%d\t%s\t%s\t%s\t%s\t%s\t%d\t%d\n", dash(x.Key), x.Turns, usage.Human(x.In), usage.Human(x.Out),
					usage.Human(x.CacheWrite+x.CacheRead), usage.Human(x.Tokens), usage.Money(x.Cost, x.CostKnown), x.Tools, x.ToolErrors)
			}
			if r.Skipped > 0 {
				fmt.Fprintf(tw, "(%d transcript lines didn't parse)\n", r.Skipped)
			}
			if err := tw.Flush(); err != nil {
				return err
			}
			if by == "agent" && len(rows) > 0 {
				fmt.Fprintln(w)
				if err := cacheTable(w, rows); err != nil {
					return err
				}
			}
			// D204: the wakes the watcher saved (mail not woken for, batches), from the wake log.
			if wakes, err := usage.ReadWakes(p.wakeLog()); err == nil {
				if line := usage.Saved(wakes, from).String(); line != "" {
					fmt.Fprintln(w, line)
				}
			}
			return nil
		},
	}
	c.Flags().StringVar(&since, "since", "all", "hour, today, 7d, all, or a duration such as 24h")
	c.Flags().StringVar(&by, "by", "agent", "agent, model, wake (what woke the agent) or task")
	c.Flags().BoolVar(&asJSON, "json", false, "JSON output")
	return c
}
