package ui

// The :decisions view (D198): what only the human can decide, each with its age and the command
// that settles it. Read-only; the rows are the last list the summary or aw decisions worked out.
var decisionsRes *resource

func init() {
	decisionsRes = &resource{
		name: "Decisions", crumb: "decisions",
		cols: []string{"KIND", "AGE", "WHAT", "COMMAND"},
		wide: 2,
		rows: func(a *App, _ string) []row {
			var out []row
			for _, d := range a.snap.Decisions {
				out = append(out, row{key: d.Key, style: "idle", data: d, cells: []string{d.Kind, d.Age, d.Text, d.Command}})
			}
			return out
		},
		none: "nothing needs you (aw decisions works it out afresh)",
	}
}
