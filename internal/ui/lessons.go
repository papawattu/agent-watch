package ui

import (
	"fmt"
	"sort"
)

// The :lessons view (D203): the lessons the coach filed, proposed first, each with the command
// that decides it (a proposed one) or shows it. Read-only: the human decides with aw lesson.
var lessonsRes *resource

func init() {
	lessonsRes = &resource{
		name: "Lessons", crumb: "lessons",
		cols: []string{"ID", "STATE", "TARGET", "BY", "AGE", "SUMMARY", "COMMAND"},
		wide: 5,
		rows: func(a *App, _ string) []row {
			ls := append([]LessonRow{}, a.snap.Lessons...)
			sort.SliceStable(ls, func(i, j int) bool { return ls[i].State == "proposed" && ls[j].State != "proposed" })
			var out []row
			for _, l := range ls {
				cmd, style := "aw lesson show "+l.ID, "idle"
				if l.State == "proposed" {
					cmd, style = fmt.Sprintf("aw lesson accept %s | aw lesson reject %s -m \"why\"", l.ID, l.ID), "busy"
				}
				out = append(out, row{key: l.ID, style: style, data: l, cells: []string{l.ID, l.State, l.Target, l.By, l.Age, l.Summary, cmd}})
			}
			return out
		},
		none: "no lessons (the coach files them: aw lesson new)",
	}
}
