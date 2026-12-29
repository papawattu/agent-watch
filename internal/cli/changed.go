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

// unseen marks a task that was on the board at the first look, and that a filter hid.
const unseen = -1

// printChanged prints the tasks of ts that others changed since me last asked, with what happened
// (D232): how a manager keeps up without a mail per transition. What it has shown is kept as the
// number of events per task, not a time, so an event written while it runs isn't missed. Only the
// tasks in ts count as shown: one that a filter kept out of the first look has its first look when it
// is shown (D234). all is the whole board.
func printChanged(w io.Writer, p *project, me string, all, ts []*task.Task, asJSON bool) error {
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
	if first {
		for _, t := range all {
			seen[t.ID] = unseen
		}
	}
	rows := []changedRow{}
	for _, t := range ts {
		notes := t.ID + " notes" // how many of its notes were shown
		first := seen[t.ID] < 0
		since := t.Since(max(seen[t.ID], 0), max(seen[notes], 0))
		seen[t.ID], seen[notes] = len(t.History), len(t.Notes)
		if first && !t.Open() {
			continue
		}
		r := changedRow{ID: t.ID, Title: t.Title, State: t.State, Owner: t.Owner}
		for _, e := range since {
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

// String is the event in a few words: "in-review by builder-1", or the first line of its note where
// nothing moved.
func (e changeEvent) String() string {
	if e.From != e.To {
		return e.To + " by " + e.By
	}
	note, _, more := strings.Cut(e.Note, "\n")
	note = strings.ReplaceAll(note, "\t", " ") // a tab would start the next column
	if r := []rune(note); len(r) > 60 {
		note = string(r[:59]) + "…"
	} else if more {
		note += "…"
	}
	if task.Event(e).IsNote() {
		note = "note: " + note
	}
	return note + " (" + e.By + ")"
}
