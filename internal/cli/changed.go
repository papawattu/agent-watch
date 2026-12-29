package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"text/tabwriter"
	"time"

	"agent-watch/internal/fsutil"
	"agent-watch/internal/task"
)

// changedRow is one task in aw task list --changed.
type changedRow struct {
	ID     string        `json:"id"`
	Title  string        `json:"title"`
	State  string        `json:"state"`
	Owner  string        `json:"owner,omitempty"`
	Events []changeEvent `json:"events"`
}

type changeEvent struct {
	At   time.Time `json:"at"`
	By   string    `json:"by"`
	From string    `json:"from,omitempty"`
	To   string    `json:"to,omitempty"`
	Note string    `json:"note,omitempty"`
}

// printChanged prints the tasks of ts that others changed since me last asked, with what happened
// (D232): how a manager keeps up without a mail per transition. What it has shown is kept as the
// number of events per task, not a time, so an event written while it runs isn't missed. Only the
// tasks in ts count as shown.
func printChanged(w io.Writer, p *project, me string, ts []*task.Task, asJSON bool) error {
	path := filepath.Join(p.Home, "state", "task-seen", me+".json")
	seen, first := map[string]int{}, false
	raw, err := os.ReadFile(path)
	switch {
	case errors.Is(err, os.ErrNotExist):
		first = true
	case err != nil:
		return err
	case json.Unmarshal(raw, &seen) != nil || seen == nil: // damaged: start over
		seen, first = map[string]int{}, true
	}
	rows := []changedRow{}
	for _, t := range ts {
		from := min(seen[t.ID], len(t.History))
		seen[t.ID] = len(t.History)
		if first && !t.Open() {
			continue
		}
		r := changedRow{ID: t.ID, Title: t.Title, State: t.State, Owner: t.Owner}
		for _, e := range t.History[from:] {
			if first || e.By != me {
				r.Events = append(r.Events, changeEvent(e))
			}
		}
		if first && len(r.Events) > 1 { // where it stands, not its whole history
			r.Events = r.Events[len(r.Events)-1:]
		}
		if len(r.Events) > 0 {
			rows = append(rows, r)
		}
	}
	if err := writeChanged(w, p, rows, asJSON); err != nil {
		return err
	}
	b, err := json.Marshal(seen)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return fsutil.WriteAtomic(path, b, 0o644)
}

func writeChanged(w io.Writer, p *project, rows []changedRow, asJSON bool) error {
	if asJSON {
		return json.NewEncoder(w).Encode(rows)
	}
	if len(rows) == 0 {
		_, err := fmt.Fprintln(w, "nothing changed since you last asked")
		return err
	}
	tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "ID\tSTATE\tOWNER\tTITLE\tCHANGED")
	for _, r := range rows {
		var what []string
		for _, e := range r.Events {
			what = append(what, e.String())
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", r.ID, r.State, who(p, r.Owner), r.Title, strings.Join(what, "; "))
	}
	return tw.Flush()
}

// String is the event in a few words: "in-review by builder-1", or its note where nothing moved.
func (e changeEvent) String() string {
	if e.From != e.To {
		return e.To + " by " + e.By
	}
	note, _, _ := strings.Cut(e.Note, "\n")
	if r := []rune(note); len(r) > 60 {
		note = string(r[:59]) + "…"
	}
	return note + " (" + e.By + ")"
}
