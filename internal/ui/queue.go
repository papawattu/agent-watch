package ui

import "strconv"

// The :queue view (D167): the tasks queued for remote agents, in the dispatcher's order, with
// why each waits. Read-only; the rows come from the backend, as aw queue's do.
var queueRes *resource

func init() {
	queueRes = &resource{
		name: "Queue", crumb: "queue",
		cols: []string{"#", "ID", "TITLE", "OWNER", "STATE", "WHY"},
		wide: 2,
		rows: func(a *App, _ string) []row {
			var out []row
			for _, q := range a.snap.Queue {
				out = append(out, row{key: q.ID, style: "idle", data: q,
					cells: []string{strconv.Itoa(q.Position), q.ID + q.Mark, q.Title, q.Owner, q.State, q.Why}})
			}
			return out
		},
		none: "nothing queued for remote agents",
	}
}
