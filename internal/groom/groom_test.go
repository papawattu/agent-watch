package groom

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agent-watch/internal/task"
)

var (
	now = time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
	set = Settings{Unassigned: 2 * time.Hour, Blocked: 24 * time.Hour, Stale: 7 * 24 * time.Hour, Escalate: 24 * time.Hour}
)

// mk is a task made by by at created, whose last history entry is at last.
func mk(id, title, state, by string, created, last time.Time) *task.Task {
	t := &task.Task{ID: id, Title: title, Type: "task", State: state, Created: created, Updated: last,
		History: []task.Event{{At: created, By: by, To: task.New}}}
	if !last.Equal(created) {
		t.History = append(t.History, task.Event{At: last, By: "orchestrator", From: task.New, To: state})
	}
	return t
}

func keys(fs []Finding) string {
	var ks []string
	for _, f := range fs {
		ks = append(ks, f.Key)
	}
	return strings.Join(ks, " ")
}

// D202 (scheduled-jobs S2): aw's findings, each over its threshold (not at it), with the command
// that might settle it.
func TestFind(t *testing.T) {
	ago := func(d time.Duration) time.Time { return now.Add(-d) }
	sec := time.Second
	unassigned := mk("T-1", "Login form", task.New, task.Human, ago(2*time.Hour+sec), ago(2*time.Hour+sec))
	young := mk("T-2", "Search", task.New, "orchestrator", ago(2*time.Hour), ago(2*time.Hour))
	owned := mk("T-3", "Cart", task.Assigned, "orchestrator", ago(3*time.Hour), ago(3*time.Hour))
	owned.Owner = "builder-1"
	blocked := mk("T-4", "Payments", task.Blocked, "orchestrator", ago(48*time.Hour), ago(24*time.Hour+sec))
	blocked.History[1].Note = "blocked: waiting for the API key"
	blocked.Owner = "builder-1"
	blockedNow := mk("T-5", "Refunds", task.Blocked, "orchestrator", ago(48*time.Hour), ago(24*time.Hour))
	blockedNow.Owner = "builder-1"
	waits := mk("T-6", "Release", task.Blocked, "orchestrator", ago(48*time.Hour), ago(30*time.Hour))
	waits.History = append(waits.History, task.Event{At: ago(29 * time.Hour), By: "orchestrator", From: task.Blocked, To: task.Blocked, Note: "waiting: the release cut"})
	failed := mk("T-7", "Upload", task.QAFailed, "orchestrator", ago(time.Hour), ago(time.Hour))
	failedBug := mk("T-8", "Download", task.QAFailed, "orchestrator", ago(time.Hour), ago(time.Hour))
	bug := mk("T-9", "Download breaks", task.New, "qa", ago(time.Hour), ago(time.Hour))
	bug.Type, bug.Parent, bug.Owner = "bug", "T-8", "builder-1"
	closedParent := mk("T-10", "Old", task.Closed, "orchestrator", ago(time.Hour), ago(time.Hour))
	orphan := mk("T-11", "Old breaks", task.InProgress, "qa", ago(time.Hour), ago(time.Hour))
	orphan.Type, orphan.Parent, orphan.Owner = "bug", "T-10", "builder-2"
	closedBug := mk("T-12", "Upload breaks", task.Closed, "qa", ago(time.Hour), ago(time.Hour))
	closedBug.Type, closedBug.Parent = "bug", "T-7"
	stale := mk("T-13", "Docs", task.InProgress, task.Human, ago(30*24*time.Hour), ago(7*24*time.Hour+sec))
	stale.Owner = "builder-2"
	notStale := mk("T-14", "Docs 2", task.InProgress, "orchestrator", ago(30*24*time.Hour), ago(7*24*time.Hour))
	notStale.Owner = "builder-2"
	staleClosed := mk("T-15", "Docs 3", task.Closed, "orchestrator", ago(30*24*time.Hour), ago(20*24*time.Hour))
	ts := []*task.Task{unassigned, young, owned, blocked, blockedNow, waits, failed, failedBug, bug, closedParent, orphan, closedBug, stale, notStale, staleClosed}

	fs := Find(ts, set, now)
	if got := keys(fs); got != "unassigned:T-1 blocked:T-4 qa-failed:T-7 bug:T-11 stale:T-13" {
		t.Fatalf("findings: %s", got)
	}
	want := []struct{ text, command string }{
		{"T-1 \"Login form\": new and unassigned for 2h", "aw task assign T-1 <agent>"},
		{"T-4 \"Payments\": blocked for 24h (builder-1): waiting for the API key", "aw task unblock T-4"},
		{"T-7 \"Upload\": failed QA and has no open bug", "aw task close T-7 -m \"<why>\""},
		{"bug T-11 \"Old breaks\": open, but its task T-10 is closed", "aw task close T-11 -m \"T-10 is closed\""},
		{"T-13 \"Docs\": in-progress (builder-2), nothing has happened for 7d", "aw task close T-13 -m \"<why>\""},
	}
	for i, w := range want {
		if fs[i].Text != w.text || fs[i].Command != w.command {
			t.Errorf("finding %d: %q / %q, want %q / %q", i, fs[i].Text, fs[i].Command, w.text, w.command)
		}
	}
	if !fs[4].Human || fs[0].Human || fs[2].Human {
		t.Errorf("human-created: %+v", fs)
	}

	// A blocked task found as blocked isn't stale as well; a finished one is neither.
	blocked.History[1].At = ago(8 * 24 * time.Hour)
	if got := keys(Find([]*task.Task{blocked, staleClosed}, set, now)); got != "blocked:T-4" {
		t.Fatalf("blocked and stale: %s", got)
	}
}

// D202: near-duplicate titles among open tasks: the same set of words, ignoring order, case,
// punctuation and a leading "P1:" to "P4:" or "T12 follow-up:". The task kept is the oldest the
// human created, else the oldest; each other one is a finding.
func TestDuplicates(t *testing.T) {
	at := now.Add(-time.Hour)
	ts := []*task.Task{
		mk("T-1", "Fix the login form", task.New, "orchestrator", at, at),
		mk("T-2", "login form: fix THE", task.Assigned, "product-owner", at, at),
		mk("T-3", "P2: Fix the login-form!", task.New, task.Human, at, at),
		mk("T-4", "T-1 follow-up: fix the login form", task.New, "orchestrator", at, at),
		mk("T-5", "Fix the login form now", task.New, "orchestrator", at, at),
		mk("T-6", "Fix the login form", task.Closed, "orchestrator", at, at),
		mk("T-7", "P5: fix the login form", task.New, "orchestrator", at, at),
		mk("T-8", "?!", task.New, "orchestrator", at, at),
		mk("T-9", "...", task.New, "orchestrator", at, at),
	}
	for _, x := range ts {
		x.Owner = "o" // not unassigned
	}
	fs := Find(ts, set, now)
	if got := keys(fs); got != "duplicate:T-1:T-3 duplicate:T-2:T-3 duplicate:T-4:T-3" {
		t.Fatalf("duplicates: %s", got)
	}
	if fs[0].Text != "T-1 \"Fix the login form\" has the same words as T-3 \"P2: Fix the login-form!\"" || fs[0].Command != "aw task close T-1 --duplicate-of T-3" || fs[0].Human {
		t.Fatalf("finding: %+v", fs[0])
	}
	// No human's task among them: the oldest is kept; a human's task to close is marked.
	ts[2].History[0].By = "orchestrator"
	ts[0].History[0].By = task.Human
	ts[0].ID, ts[2].ID = "T-10", "T-11"
	fs = Find(ts, set, now)
	if got := keys(fs); got != "duplicate:T-2:T-10 duplicate:T-4:T-10 duplicate:T-11:T-10" {
		t.Fatalf("keeping the human's: %s", got)
	}
	ts[0].History[0].By = "orchestrator"
	fs = Find(ts, set, now)
	if got := keys(fs); got != "duplicate:T-4:T-2 duplicate:T-10:T-2 duplicate:T-11:T-2" {
		t.Fatalf("keeping the oldest: %s", got)
	}
}

func findings(ks ...string) []Finding {
	var fs []Finding
	for _, k := range ks {
		fs = append(fs, Finding{Key: k, Tasks: []string{strings.SplitN(k, ":", 2)[1]}, Text: "text " + k, Command: "cmd " + k})
	}
	return fs
}

// D202: one mail per run with the findings not mailed before and still open; first-seen and sent
// times kept in groom.json; nothing while quiet, nothing new, or with no orchestrator; a send that
// fails is tried again next run.
func TestRun(t *testing.T) {
	dir := t.TempDir()
	var mails []string
	send := func(subject, body string) error { mails = append(mails, subject+"\n"+body); return nil }

	r, err := Run(dir, findings("unassigned:T-1", "blocked:T-2"), now, 24*time.Hour, false, send)
	if err != nil || len(mails) != 1 || len(r.Mailed) != 2 {
		t.Fatalf("first run: %v %d %+v", err, len(mails), r)
	}
	if !strings.HasPrefix(mails[0], "groom: 2 findings\n") || !strings.Contains(mails[0], "text unassigned:T-1\n  cmd unassigned:T-1\n") {
		t.Fatalf("mail:\n%s", mails[0])
	}
	if r, _ = Run(dir, findings("unassigned:T-1", "blocked:T-2"), now.Add(time.Hour), 24*time.Hour, false, send); len(mails) != 1 || len(r.Mailed) != 0 || len(r.Findings) != 2 {
		t.Fatalf("again: %d %+v", len(mails), r)
	}
	// A new one is mailed alone; a settled one is forgotten, and mailed again if it comes back.
	Run(dir, findings("blocked:T-2", "stale:T-3"), now.Add(2*time.Hour), 24*time.Hour, false, send)
	if len(mails) != 2 || strings.Contains(mails[1], "blocked:T-2") || !strings.HasPrefix(mails[1], "groom: 1 finding\n") {
		t.Fatalf("new only: %v", mails)
	}
	Run(dir, findings("unassigned:T-1", "blocked:T-2", "stale:T-3"), now.Add(3*time.Hour), 24*time.Hour, false, send)
	if len(mails) != 3 || !strings.Contains(mails[2], "unassigned:T-1") {
		t.Fatalf("back again: %v", mails)
	}
	st, _ := Load(dir)
	if e := st.Findings["blocked:T-2"]; e == nil || !e.First.Equal(now) || !e.Sent.Equal(now) {
		t.Fatalf("blocked:T-2 kept: %+v", e)
	}
	if e := st.Findings["unassigned:T-1"]; !e.First.Equal(now.Add(3 * time.Hour)) {
		t.Fatalf("a finding that went away starts again: %+v", e)
	}

	// Quiet hours: recorded, not mailed, mailed after.
	Run(dir, findings("unassigned:T-1", "blocked:T-2", "stale:T-3", "stale:T-4"), now.Add(4*time.Hour), 24*time.Hour, true, send)
	if len(mails) != 3 {
		t.Fatal("mailed in quiet hours")
	}
	Run(dir, findings("unassigned:T-1", "blocked:T-2", "stale:T-3", "stale:T-4"), now.Add(5*time.Hour), 24*time.Hour, false, send)
	if len(mails) != 4 || !strings.Contains(mails[3], "stale:T-4") {
		t.Fatalf("after quiet: %v", mails)
	}
	// A failed send: an error, and tried again.
	fail := func(string, string) error { return errors.New("disk full") }
	if _, err := Run(dir, findings("stale:T-5"), now.Add(6*time.Hour), 24*time.Hour, false, fail); err == nil {
		t.Fatal("a failed send isn't an error")
	}
	Run(dir, findings("stale:T-5"), now.Add(7*time.Hour), 24*time.Hour, false, send)
	if len(mails) != 5 || !strings.Contains(mails[4], "stale:T-5") {
		t.Fatalf("retry: %v", mails)
	}
	// No orchestrator: recorded, nothing sent.
	if r, err := Run(dir, findings("stale:T-5", "stale:T-6"), now.Add(8*time.Hour), 24*time.Hour, false, nil); err != nil || len(r.Mailed) != 0 || len(r.Findings) != 2 {
		t.Fatalf("no orchestrator: %v %+v", err, r)
	}
	if _, err := os.Stat(filepath.Join(dir, "groom.json")); err != nil {
		t.Fatal(err)
	}
}

// D202: the mail names the human's tasks as ones to propose, not close.
func TestMailBody(t *testing.T) {
	fs := []Finding{{Key: "stale:T-13", Text: "T-13 \"Docs\": in-progress (builder-2), nothing has happened for 7d", Command: "aw task close T-13 -m \"<why>\"", Human: true, Tasks: []string{"T-13"}}}
	body := Body(fs, 24*time.Hour)
	for _, want := range []string{"T-13 \"Docs\"", "  aw task close T-13 -m \"<why>\"\n", "  the human created T-13: propose closing it (aw mail send human --task T-13", "still open in 24h"} {
		if !strings.Contains(body, want) {
			t.Fatalf("body lacks %q:\n%s", want, body)
		}
	}
}

// D202: a finding mailed and still open past escalate is the human's decision, with its age from
// when it was first seen; with no orchestrator every finding is, at once. Only findings still
// found count.
func TestDecisions(t *testing.T) {
	dir := t.TempDir()
	send := func(string, string) error { return nil }
	Run(dir, findings("unassigned:T-1", "blocked:T-2"), now, 24*time.Hour, false, send)
	cur := findings("unassigned:T-1", "blocked:T-2")
	if ds, _ := Decisions(dir, cur, now.Add(24*time.Hour), 24*time.Hour, false); len(ds) != 0 {
		t.Fatalf("at escalate: %+v", ds)
	}
	ds, err := Decisions(dir, cur[1:], now.Add(24*time.Hour+time.Second), 24*time.Hour, false)
	if err != nil || len(ds) != 1 || ds[0].Kind != "groom" || ds[0].Key != "groom:blocked:T-2" || !ds[0].Since.Equal(now) ||
		ds[0].Text != "text blocked:T-2 (mailed to the orchestrator 24h ago)" || ds[0].Command != "cmd blocked:T-2" {
		t.Fatalf("past escalate: %v %+v", err, ds)
	}
	// Not yet mailed (quiet hours): not escalated.
	Run(dir, findings("unassigned:T-1", "blocked:T-2", "stale:T-3"), now.Add(30*time.Hour), 24*time.Hour, true, send)
	if ds, _ := Decisions(dir, findings("stale:T-3"), now.Add(60*time.Hour), 24*time.Hour, false); len(ds) != 0 {
		t.Fatalf("unsent: %+v", ds)
	}
	// No orchestrator: straight to the human, with no "mailed" note.
	if ds, _ := Decisions(dir, findings("stale:T-3"), now.Add(30*time.Hour), 24*time.Hour, true); len(ds) != 1 || ds[0].Text != "text stale:T-3" {
		t.Fatalf("no orchestrator: %+v", ds)
	}
	// A finding the job hasn't seen yet isn't a decision.
	if ds, _ := Decisions(dir, findings("stale:T-9"), now.Add(30*time.Hour), 24*time.Hour, true); len(ds) != 0 {
		t.Fatalf("unseen: %+v", ds)
	}
}
