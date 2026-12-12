package ui

import (
	"fmt"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"agent-watch/internal/task"
)

// pgup/pgdown move a list's cursor by the rows on screen, stopping at the ends; home/end
// go to the first and last rows, like g/G. Text views page the same way.
func TestPageKeys(t *testing.T) {
	f := fixture()
	f.snap.Tasks = nil
	for i := 1; i <= 50; i++ {
		f.snap.Tasks = append(f.snap.Tasks, &task.Task{ID: fmt.Sprintf("T-%d", i), Title: "task", State: task.New, Created: t0.Add(time.Duration(i) * time.Minute)})
	}
	h := newWith(t, f, 120, 24)
	h.cmd("tasks")
	v := h.a.top().(*tableView)
	h.view() // the screen renders before the next key
	if v.page < 5 {
		t.Fatalf("page = %d after a render", v.page)
	}
	h.key(tea.KeyPgDown)
	if v.cursor != v.page {
		t.Fatalf("pgdown: cursor %d, want %d", v.cursor, v.page)
	}
	h.key(tea.KeyPgUp)
	h.key(tea.KeyPgUp)
	if v.cursor != 0 {
		t.Fatalf("pgup past the top: cursor %d", v.cursor)
	}
	h.key(tea.KeyEnd)
	if v.cursor != 49 {
		t.Fatalf("end: cursor %d", v.cursor)
	}
	h.key(tea.KeyPgDown)
	if v.cursor != 49 {
		t.Fatalf("pgdown past the end: cursor %d", v.cursor)
	}
	h.key(tea.KeyHome)
	if v.cursor != 0 {
		t.Fatalf("home: cursor %d", v.cursor)
	}

	var lines []string
	for i := 1; i <= 200; i++ {
		lines = append(lines, fmt.Sprintf("line %03d", i))
	}
	tv := newStatic("long", "long", strings.Join(lines, "\n"))
	h.run(h.a.push(tv))
	h.send(tickMsg{})
	h.has("line 001")
	h.key(tea.KeyPgDown)
	h.lacks("line 001")
	if tv.offset != tv.page {
		t.Fatalf("text pgdown: offset %d, want %d", tv.offset, tv.page)
	}
	h.key(tea.KeyPgUp)
	h.has("line 001")
	h.key(tea.KeyEnd)
	h.has("line 200")
}
