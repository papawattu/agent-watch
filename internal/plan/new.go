package plan

import (
	"fmt"
	"path"
	"regexp"
	"strings"
)

// Layout says in one line what Parse takes for a slice.
const Layout = "aw reads `### A1. Title` under a `## Slices` heading, a table there with the IDs, or `## Phase 1: Title`"

var newNameRE = regexp.MustCompile(`^[A-Z0-9][A-Z0-9._-]*$`)

// NewPath is the file for a new plan: "docs/beta" -> "docs/PLAN-BETA.md". It stays in the project, in
// a directory that Scan looks in.
func NewPath(name string) (string, error) {
	dir, base := path.Split(name)
	for _, d := range strings.Split(strings.TrimSuffix(dir, "/"), "/") {
		if dir != "" && (d == "" || strings.HasPrefix(d, ".") || d == "node_modules" || d == "vendor") {
			return "", fmt.Errorf("bad plan name %q: aw doesn't look for plans in %s", name, dir)
		}
	}
	base = strings.ToUpper(strings.Join(strings.Fields(base), "-"))
	base = strings.TrimSuffix(base, ".MD")
	if !newNameRE.MatchString(base) {
		return "", fmt.Errorf("bad plan name %q: use letters, digits, dots and dashes, such as beta or docs/beta", name)
	}
	if base != "PLAN" && !strings.HasPrefix(base, "PLAN-") {
		base = "PLAN-" + base
	}
	return path.Join(dir, base+".md"), nil
}

// Template is a new plan in the layout Parse reads.
func Template(title string) string {
	return fmt.Sprintf(`# Plan: %s

**Status:** draft

## Goal

What will be different when this is done, and for whom.

## Slices

One heading for each slice, with an ID and a full stop. aw makes a task from a slice, and its text
becomes the task's description.

### A1. First slice

What to do.

Acceptance criteria:
1. How to tell that it's done.

### A2. Second slice. Needs **A1**

What to do.

Acceptance criteria:
1. How to tell that it's done.
`, title)
}

var taskLineRE = regexp.MustCompile(`^\*\*Task:\*\* .*\S`)

// AddTask is the document raw with the task named at a slice: in a line "**Task:** T-5" under its
// heading, or at the end of its table row. A slice's later tasks go after its first.
func AddTask(raw []byte, slice, id string) ([]byte, error) {
	var sl *Slice
	p := Parse("", raw)
	for i := range p.Slices {
		if strings.EqualFold(p.Slices[i].ID, slice) {
			sl = &p.Slices[i]
		}
	}
	if sl == nil {
		return nil, fmt.Errorf("no slice %s", slice)
	}
	eol := "\n"
	if strings.Contains(string(raw), "\r\n") {
		eol = "\r\n"
	}
	lines := strings.Split(strings.ReplaceAll(string(raw), "\r\n", "\n"), "\n")
	at := sl.Line - 1
	if row := strings.TrimRight(lines[at], " \t"); strings.HasPrefix(strings.TrimSpace(row), "|") {
		cell := strings.TrimSuffix(row, "|")
		lines[at] = strings.TrimRight(cell, " \t") + " (" + id + ")" + " |"
		if cell == row { // the row has no closing bar
			lines[at] = row + " (" + id + ")"
		}
		return []byte(strings.Join(lines, eol)), nil
	}
	next := at + 1
	for next < len(lines) && strings.TrimSpace(lines[next]) == "" {
		next++
	}
	if next < len(lines) && taskLineRE.MatchString(lines[next]) {
		lines[next] = strings.TrimRight(lines[next], " \t") + ", " + id
		return []byte(strings.Join(lines, eol)), nil
	}
	out := append([]string{}, lines[:at+1]...)
	out = append(out, "", "**Task:** "+id, "")
	out = append(out, lines[next:]...)
	return []byte(strings.Join(out, eol)), nil
}

// WithoutTasks is a slice's text without the line AddTask wrote, for the next task's description.
func WithoutTasks(text string) string {
	lines := strings.Split(text, "\n")
	for i := 1; i < len(lines); i++ {
		if strings.TrimSpace(lines[i]) == "" {
			continue
		}
		if taskLineRE.MatchString(lines[i]) {
			end := i + 1
			if end < len(lines) && strings.TrimSpace(lines[end]) == "" {
				end++
			}
			lines = append(lines[:i:i], lines[end:]...)
		}
		break
	}
	return strings.TrimRight(strings.Join(lines, "\n"), "\n ")
}
