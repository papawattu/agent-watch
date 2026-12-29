package ui

import (
	"fmt"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"agent-watch/internal/usage"
)

// counted is a table that counts how often its rows are built.
func counted(name string, n *int) *resource {
	return &resource{name: name, crumb: name, cols: []string{"NAME", "NEXT"}, rows: func(a *App, _ string) []row {
		*n++
		return []row{{key: "k", cells: []string{a.snap.Project, "next"}}, {key: "l", cells: []string{"other", "next"}}}
	}}
}

// D218: a refresh rebuilds the table on screen only; the one below is rebuilt when it shows again.
func TestRefreshRebuildsTopTable(t *testing.T) {
	h := newH(t, 100, 20)
	var below, top int
	h.run(h.a.reset(newTable(counted("below", &below), "", "")))
	h.run(h.a.push(newTable(counted("top", &top), "", "")))
	below, top = 0, 0
	h.f.snap.Project = "renamed"
	h.send(tickMsg{})
	if below != 0 || top == 0 {
		t.Fatalf("built the hidden table %d times, the shown one %d", below, top)
	}
	h.has("renamed")
	h.key(tea.KeyEsc)
	if below != 1 {
		t.Fatalf("built the table below %d times when it showed again", below)
	}
	h.has("below(all)", "renamed")
}

// D218: mail has nothing from the turns, so their arrival doesn't rebuild it. The agents' tokens do.
func TestTurnsRebuildOnlyTheirTables(t *testing.T) {
	h := newH(t, 160, 20)
	turns := turnsMsg{turns: []usage.Turn{{Agent: "builder-1", Time: h.now, In: 1234}}, gen: h.a.gen}
	h.cmd("mail")
	v := h.a.top().(*tableView)
	before := &v.rows[0]
	h.send(turns)
	if &v.rows[0] != before {
		t.Fatal("the mail was rebuilt for the turns")
	}
	for _, r := range []*resource{mailRes, threadsRes, logRes} {
		if !r.noTurns {
			t.Errorf("%s waits for the turns", r.name)
		}
	}
	h.cmd("agents")
	turns.turns = []usage.Turn{{Agent: "builder-1", Time: h.now, In: 5678}}
	h.send(turns)
	h.has("5.68k")
}

// D218: a filter is compiled once, and again only when it changes.
func TestFilterCompiledOnce(t *testing.T) {
	h := newOpts(t, fixture(), 100, 20, Options{TaskList: "off"}) // it names agents too
	h.keys("/build")
	h.key(tea.KeyEnter)
	v := h.a.top().(*tableView)
	re := v.re
	if re == nil {
		t.Fatal("not kept")
	}
	h.send(tickMsg{})
	if v.re != re {
		t.Fatal("compiled again by a refresh")
	}
	h.has("Agents(/build)[2]", "builder-1")
	h.keys("/!build")
	h.key(tea.KeyEnter)
	if v.re == re || !v.exclude {
		t.Fatal("not compiled again for another filter")
	}
	h.lacks("builder-1 ")
}

// D218: the cells are measured once per rebuild, not on every frame.
func TestWidthsMeasuredOnce(t *testing.T) {
	h := newH(t, 100, 20)
	n := 0
	h.run(h.a.reset(newTable(counted("wide", &n), "", "")))
	at := func() int {
		for _, l := range strings.Split(h.view(), "\n") {
			if i := strings.Index(l, "NEXT"); i >= 0 {
				return i
			}
		}
		t.Fatalf("no header:\n%s", h.view())
		return 0
	}
	was := at()
	v := h.a.top().(*tableView)
	v.rows[1].cells[0] = strings.Repeat("x", 30) // no rebuild: a frame that measures would see it
	h.a.doing = "working"
	h.a.spinning = true
	h.a.Update(spinMsg{})
	if got := at(); got != was {
		t.Fatalf("a spinner frame measured the cells: the column moved from %d to %d", was, got)
	}
	h.f.snap.Project = strings.Repeat("y", 30)
	h.send(tickMsg{})
	wide := at()
	if wide <= was {
		t.Fatalf("a refresh with a longer cell didn't widen the column (%d, was %d)", wide, was)
	}
	h.send(tea.WindowSizeMsg{Width: 30, Height: 20}) // too narrow for it: cut on screen, but still measured whole
	h.view()
	h.send(tea.WindowSizeMsg{Width: 100, Height: 20})
	if got := at(); got != wide {
		t.Fatalf("the column stayed cut after a narrow window (%d, was %d)", got, wide)
	}
}

// D218: the views made of mail say what they leave out, and o lists more of it.
func TestOlderMail(t *testing.T) {
	h := newH(t, 140, 20)
	h.cmd("mail")
	h.lacks("older")
	h.keys("o")
	h.has("no older mail")
	if h.f.count("older-mail") != 0 {
		t.Fatal("asked for mail that isn't there")
	}
	h.now = h.now.Add(time.Minute)

	h.f.snap.MailOlder = map[string]OlderMail{"human": {N: 7, Unread: 2}, "qa": {N: 2000, Unread: 1}}
	h.send(tickMsg{})
	h.has("2007 older messages not listed (3 unread); o lists more")
	h.cmd("threads")
	h.has("2007 older messages not listed")
	h.cmd("log")
	h.has("2007 older messages not listed")
	h.cmd("agents")
	h.lacks("older")
	h.cmd("inbox")
	h.has("7 older messages not listed (2 unread)")
	h.lacks("2007")
	loads := h.f.count("load")
	h.keys("o")
	if h.last("older-mail") != "older-mail human" || h.f.count("load") != loads+1 {
		t.Fatalf("%v", h.f.calls)
	}
	h.cmd("mail architect")
	h.lacks("older messages")
	h.cmd("mail qa")
	h.f.snap.MailOlder = map[string]OlderMail{"qa": {N: 1}}
	h.send(tickMsg{})
	h.has("1 older message not listed;")
	h.f.snap.Mail = nil // a filter or a scope without rows: o still works
	h.send(tickMsg{})
	h.keys("o")
	if h.last("older-mail") != "older-mail qa" {
		t.Fatalf("%v", h.f.calls)
	}
}

// D218: the header's unread count takes the human's older mail too.
func TestOlderUnreadInHeader(t *testing.T) {
	h := newH(t, 100, 20)
	unread := func() string {
		_, after, _ := strings.Cut(h.view(), "Unread:")
		return strings.Fields(after)[0]
	}
	var n int
	fmt.Sscan(unread(), &n)
	h.f.snap.MailOlder = map[string]OlderMail{"human": {N: 9, Unread: 4}, "qa": {N: 9, Unread: 9}}
	h.send(tickMsg{})
	if got := unread(); got != fmt.Sprint(n+4) {
		t.Fatalf("%s unread, want %d", got, n+4)
	}
}

// bigMail is an App showing :mail with n messages.
func bigMail(b *testing.B, n int) *App {
	f := fixture()
	f.snap.Mail = nil
	for i := range n {
		f.snap.Mail = append(f.snap.Mail, MailRow{Box: "orchestrator", ID: fmt.Sprintf("%010x", i), From: "builder-1", To: []string{"orchestrator"},
			Subject: fmt.Sprintf("T-%d: tests are green, and the branch is ready for a review", i), Kind: "review-request", Task: fmt.Sprintf("T-%d", i%500),
			Date: t0.Add(-time.Duration(i) * time.Minute), Seen: true})
	}
	a := New(f, Options{Now: func() time.Time { return t0 }, Version: "v0.2.0"})
	a.Update(tea.WindowSizeMsg{Width: 160, Height: 50})
	a.Update(loadedMsg{snap: f.snap})
	a.run("mail")
	a.View()
	return a
}

// 10731 is what pixme's mailboxes held on 2026-12-28.
func BenchmarkMailFrame(b *testing.B) {
	a := bigMail(b, 10731)
	for b.Loop() {
		a.View()
	}
}

// A refresh with :mail open over the agents: the load, the turns and the frame after each.
func BenchmarkMailRefresh(b *testing.B) {
	a := bigMail(b, 10731)
	a.push(newTable(mailRes, "", ""))
	for b.Loop() {
		a.Update(loadedMsg{snap: a.snap})
		a.View()
		a.Update(turnsMsg{})
		a.View()
	}
}
