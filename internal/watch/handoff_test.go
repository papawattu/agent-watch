package watch

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agent-watch/internal/agent"
	"agent-watch/internal/usage"
)

// handoffFixture is one running, kicked-off agent whose context window is 100k tokens, with
// turns the test appends to.
func handoffFixture(t *testing.T) (*fixture, *[]usage.Turn) {
	fx := setup(t, oneAgent)
	turns := &[]usage.Turn{}
	fx.w.Usage = func() ([]usage.Turn, error) { return *turns, nil }
	fx.w.WakeLog = filepath.Join(fx.m.Home, "state", "typed.jsonl")
	fx.w.ContextHandoff = 80
	fx.w.ContextWindow = func(a string) int64 {
		if a == "architect" {
			return 100_000
		}
		return 0
	}
	fx.spawn("architect")
	fx.ready("architect")
	fx.clk.Add(time.Minute)
	return fx, turns
}

func (fx *fixture) turn(turns *[]usage.Turn, agent string, in, cacheRead int64) {
	*turns = append(*turns, usage.Turn{Agent: agent, Time: fx.clk.Now(), In: in, CacheRead: cacheRead, Out: 500})
}

func (fx *fixture) notesPath(agent string) string {
	return filepath.Join(fx.m.Home, "notes", agent+".md")
}

// writeNotes writes an agent's notes with a modification time on the test clock.
func (fx *fixture) writeNotes(agent, text string) {
	fx.t.Helper()
	p := fx.notesPath(agent)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		fx.t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
		fx.t.Fatal(err)
	}
	if err := os.Chtimes(p, fx.clk.Now(), fx.clk.Now()); err != nil {
		fx.t.Fatal(err)
	}
}

// H1 (D131): at context_handoff % of its window, an idle agent is asked once for a hand-off in
// its notes; once the notes are written and it's idle again, it's restarted, and the new
// session's first line points at the hand-off.
func TestContextHandoff(t *testing.T) {
	fx, turns := handoffFixture(t)
	started := fx.clk.Now().Add(-time.Minute)
	fx.writeNotes("architect", "old notes\n")
	fx.clk.Add(handoffFresh)                   // too old to be the hand-off (T-45)
	fx.turn(turns, "architect", 1_000, 78_000) // 79.5%
	fx.status("architect", "idle")
	if r := fx.tick(); len(fx.sent("architect")) != 0 || len(r.Handoff) != 0 {
		t.Fatalf("under 80%%: %q %+v", fx.sent("architect"), r.Handoff)
	}
	fx.clk.Add(time.Minute)
	fx.turn(turns, "architect", 2_000, 82_000) // 84.5%
	fx.status("architect", "busy")
	if fx.tick(); len(fx.sent("architect")) != 0 {
		t.Fatalf("asked while busy: %q", fx.sent("architect"))
	}
	fx.status("architect", "idle")
	r := fx.tick()
	line := one(t, "hand-off request", fx.sent("architect"))
	if !strings.Contains(line, "84% full") || !strings.Contains(line, fx.notesPath("architect")) || !strings.Contains(line, "hand-off") ||
		len(line) > maxLine || r.Handoff["architect"] != "asked 84%" {
		t.Fatalf("request %q (%d chars), report %+v", line, len(line), r.Handoff)
	}
	// D224: the TUI's panel says the same. It goes by the session's start, a little before the
	// watcher first saw it.
	if pct := usage.ContextPct(*turns, "architect", started, 100_000); r.Handoff["architect"] != fmt.Sprintf("asked %d%%", pct) {
		t.Fatalf("the panel would say %d%%, the watcher %s", pct, r.Handoff["architect"])
	}
	ws := fx.wakes()
	if last := ws[len(ws)-1]; last.Kind != "handoff" {
		t.Fatalf("wake: %+v", last)
	}
	sessionBefore := fx.session("architect")

	// Asked once; no mail nudge while it writes; not restarted before its notes change.
	fx.mail("orchestrator", "architect", "news")
	fx.clk.Add(time.Minute)
	fx.status("architect", "busy")
	fx.tick()
	fx.status("architect", "idle")
	fx.tick()
	if n := len(fx.sent("architect")); n != 1 || fx.session("architect") != sessionBefore {
		t.Fatalf("one line and no restart until the notes change: %q", fx.sent("architect"))
	}

	// The notes change with no new report from it (it may be mid-turn): not restarted.
	fx.clk.Add(time.Minute)
	fx.writeNotes("architect", "half a hand-off\n")
	fx.tick()
	if fx.session("architect") != sessionBefore {
		t.Fatal("restarted on a notes change with no new idle report")
	}

	// The notes are written while it's busy: still not restarted until it's idle.
	fx.clk.Add(time.Minute)
	fx.status("architect", "busy")
	fx.writeNotes("architect", "hand-off\n")
	fx.tick()
	if fx.session("architect") != sessionBefore {
		t.Fatal("restarted while busy")
	}
	fx.clk.Add(time.Minute)
	fx.status("architect", "idle")
	r = fx.tick()
	if fx.session("architect") == sessionBefore || r.Handoff["architect"] != "restarted" {
		t.Fatalf("want a restart, report %+v", r.Handoff)
	}

	// The new session's first line is the hand-off line, once; the old turns don't count.
	fx.f.Sent["aw-architect"] = nil
	fx.clk.Add(time.Minute)
	fx.status("architect", "idle")
	r = fx.tick()
	line = one(t, "hand-off restart line", fx.sent("architect"))
	if !strings.Contains(line, "🔁") || !strings.Contains(line, "fresh context") || !strings.Contains(line, "84%") ||
		!strings.Contains(line, fx.notesPath("architect")) || !strings.Contains(line, "aw task mine") || len(line) > maxLine ||
		r.Kicked["architect"] != "restart" {
		t.Fatalf("hand-off line %q (%d chars), kicked %+v", line, len(line), r.Kicked)
	}
	fx.status("architect", "idle")
	fx.tick() // the mail held during the hand-off is nudged now
	for _, l := range fx.sent("architect") {
		if strings.Contains(l, "🧠") {
			t.Fatalf("old session's turns asked again: %q", fx.sent("architect"))
		}
	}
	if n := len(fx.sent("architect")); n != 2 {
		t.Fatalf("want the hand-off line and the held mail's nudge: %q", fx.sent("architect"))
	}

	// A later plain restart gets the plain restart line.
	fx.f.Sent["aw-architect"] = nil
	if err := fx.m.Restart("architect"); err != nil {
		t.Fatal(err)
	}
	fx.status("architect", "idle")
	fx.tick()
	if line := one(t, "plain restart", fx.sent("architect")); strings.Contains(line, "fresh context") {
		t.Fatalf("plain restart got the hand-off line: %q", line)
	}

	// The new session fills up too: asked again.
	fx.f.Sent["aw-architect"] = nil
	fx.clk.Add(time.Minute)
	fx.turn(turns, "architect", 0, 90_000)
	fx.status("architect", "idle")
	if r = fx.tick(); r.Handoff["architect"] != "asked 90%" {
		t.Fatalf("new session: %+v", r.Handoff)
	}
}

// H2 (D131): a hand-off that doesn't come within handoff_wait is reported to the human once;
// the agent is still restarted when it comes.
func TestHandoffLate(t *testing.T) {
	fx, turns := handoffFixture(t)
	fx.w.HandoffWait = 10 * time.Minute
	fx.turn(turns, "architect", 0, 85_000)
	fx.status("architect", "idle")
	fx.tick()
	sessionBefore := fx.session("architect")
	fx.clk.Add(9 * time.Minute)
	if fx.tick(); len(human(fx, "hand-off")) != 0 {
		t.Fatal("mailed before handoff_wait")
	}
	fx.clk.Add(2 * time.Minute)
	r := fx.tick()
	m := one(t, "late mail", human(fx, "hand-off"))
	if !strings.Contains(m.Subject, "architect") || !strings.Contains(m.Body, "85%") || !strings.Contains(m.Body, "aw restart architect") ||
		r.Handoff["architect"] != "late" {
		t.Fatalf("late mail %q\n%s\nreport %+v", m.Subject, m.Body, r.Handoff)
	}
	fx.clk.Add(time.Minute)
	fx.tick()
	if n := len(human(fx, "hand-off")); n != 1 {
		t.Fatalf("mailed %d times", n)
	}
	fx.writeNotes("architect", "hand-off\n")
	fx.clk.Add(time.Minute)
	fx.status("architect", "idle")
	fx.tick()
	if fx.session("architect") == sessionBefore {
		t.Fatal("not restarted once the hand-off came")
	}
}

// H3 (D131): no hand-off when it's off, when the model's window is unknown, or for turns from
// before the session started.
func TestHandoffNot(t *testing.T) {
	fx, turns := handoffFixture(t)
	*turns = append(*turns, usage.Turn{Agent: "architect", Time: fx.clk.Now().Add(-2 * time.Minute), In: 95_000}) // the last session's
	fx.status("architect", "idle")
	fx.tick()
	if n := len(fx.sent("architect")); n != 0 {
		t.Fatalf("asked on an earlier session's turn: %q", fx.sent("architect"))
	}
	fx.w.ContextHandoff = 0
	fx.w.BurnAlert = 1_000_000 // turns are still read
	fx.turn(turns, "architect", 95_000, 0)
	fx.status("architect", "idle")
	fx.tick()
	if n := len(fx.sent("architect")); n != 0 {
		t.Fatalf("asked with context_handoff = 0: %q", fx.sent("architect"))
	}
	fx.w.ContextHandoff = 80
	fx.w.ContextWindow = func(string) int64 { return 0 }
	fx.status("architect", "idle")
	fx.tick()
	if n := len(fx.sent("architect")); n != 0 {
		t.Fatalf("asked with an unknown window: %q", fx.sent("architect"))
	}
}

func (fx *fixture) session(agent string) string {
	fx.t.Helper()
	s, err := fx.m.Session(agent)
	if err != nil {
		fx.t.Fatal(err)
	}
	return s.ID
}

// H7 (D131): exactly context_handoff % asks; a request is dropped when the session is restarted
// some other way, and nudges go on.
func TestHandoffEdges(t *testing.T) {
	fx, turns := handoffFixture(t)
	fx.turn(turns, "architect", 79_500, 0) // 80.0%
	fx.status("architect", "idle")
	if r := fx.tick(); r.Handoff["architect"] != "asked 80%" {
		t.Fatalf("at 80%%: %+v", r.Handoff)
	}
	if err := fx.m.Restart("architect"); err != nil {
		t.Fatal(err)
	}
	fx.clk.Add(time.Minute)
	fx.status("architect", "idle")
	fx.tick() // the plain restart line
	fx.f.Sent["aw-architect"] = nil
	fx.mail("orchestrator", "architect", "news")
	fx.clk.Add(time.Minute)
	fx.status("architect", "idle")
	fx.tick()
	if line := one(t, "nudge", fx.sent("architect")); !strings.Contains(line, "New mail") {
		t.Fatalf("held by a dropped request: %q", line)
	}
}

// compactFailed records a failed compaction for the agent, as aw status compact-failed does, at
// a time on the test clock.
func (fx *fixture) compactFailed(agent string, at time.Time) {
	fx.t.Helper()
	if err := fx.m.NoteCompactFailed(agent); err != nil {
		fx.t.Fatal(err)
	}
	p := filepath.Join(fx.m.Home, "state", agent+".compact-failed")
	if err := os.Chtimes(p, at, at); err != nil {
		fx.t.Fatal(err)
	}
}

// H5 (D206): a failed compaction in this session gets a hand-off request at the agent's next
// idle moment, even with context hand-offs off and its context under the threshold; the
// restarted session's first line says why. One from before the session doesn't count.
func TestCompactFailedHandoff(t *testing.T) {
	fx, turns := handoffFixture(t)
	fx.w.ContextHandoff = 0
	fx.writeNotes("architect", "old notes\n")
	fx.clk.Add(handoffFresh)                                    // too old to be the hand-off (T-45)
	fx.turn(turns, "architect", 1_000, 64_000)                  // 65%
	fx.compactFailed("architect", fx.clk.Now().Add(-time.Hour)) // the last session's
	fx.clk.Add(time.Minute)
	fx.status("architect", "idle")
	if r := fx.tick(); len(fx.sent("architect")) != 0 || len(r.Handoff) != 0 {
		t.Fatalf("a failure before this session: %q %+v", fx.sent("architect"), r.Handoff)
	}
	fx.clk.Add(time.Minute)
	fx.compactFailed("architect", fx.clk.Now())
	fx.status("architect", "busy")
	if fx.tick(); len(fx.sent("architect")) != 0 {
		t.Fatalf("asked while busy: %q", fx.sent("architect"))
	}
	fx.status("architect", "idle")
	r := fx.tick()
	line := one(t, "hand-off request", fx.sent("architect"))
	if !strings.Contains(line, "couldn't compact") || !strings.Contains(line, fx.notesPath("architect")) || len(line) > maxLine ||
		r.Handoff["architect"] != "asked (compaction failed)" {
		t.Fatalf("request %q, report %+v", line, r.Handoff)
	}
	if ws := fx.wakes(); ws[len(ws)-1].Kind != "handoff" || ws[len(ws)-1].Detail != "compact" {
		t.Fatalf("wake: %+v", ws[len(ws)-1])
	}
	before := fx.session("architect")
	fx.clk.Add(time.Minute)
	fx.status("architect", "idle")
	if fx.tick(); len(fx.sent("architect")) != 1 {
		t.Fatalf("asked twice: %q", fx.sent("architect"))
	}
	fx.clk.Add(time.Minute)
	fx.status("architect", "busy")
	fx.writeNotes("architect", "hand-off\n")
	fx.tick()
	fx.clk.Add(time.Minute)
	fx.status("architect", "idle")
	if r = fx.tick(); fx.session("architect") == before || r.Handoff["architect"] != "restarted" {
		t.Fatalf("want a restart, report %+v", r.Handoff)
	}
	fx.f.Sent["aw-architect"] = nil
	fx.clk.Add(time.Minute)
	fx.status("architect", "idle")
	fx.tick()
	line = one(t, "restart line", fx.sent("architect"))
	if !strings.Contains(line, "couldn't be compacted") || !strings.Contains(line, fx.notesPath("architect")) || strings.Contains(line, "0%") {
		t.Fatalf("restart line %q", line)
	}
	// The failure was the last session's: the new one isn't asked.
	fx.f.Sent["aw-architect"] = nil
	fx.clk.Add(time.Minute)
	fx.status("architect", "idle")
	if r = fx.tick(); len(r.Handoff) != 0 {
		t.Fatalf("asked again in the new session: %+v %q", r.Handoff, fx.sent("architect"))
	}
}

// H6 (D206): a hand-off asked after a failed compaction that doesn't come is reported to the
// human as such.
func TestCompactFailedHandoffLate(t *testing.T) {
	fx, _ := handoffFixture(t)
	fx.clk.Add(time.Minute)
	fx.compactFailed("architect", fx.clk.Now())
	fx.status("architect", "idle")
	fx.tick()
	fx.clk.Add(16 * time.Minute)
	fx.status("architect", "idle")
	if r := fx.tick(); r.Handoff["architect"] != "late" {
		t.Fatalf("report %+v", r.Handoff)
	}
	msgs := fx.inbox("human")
	if len(msgs) != 1 || !strings.Contains(msgs[0].Subject, "failed compaction") || !strings.Contains(msgs[0].Body, "couldn't compact") {
		t.Fatalf("human mail: %+v", msgs)
	}
}

// H7 (D206): a compaction failing again within an hour of a restart for one isn't handed off
// again: the human is told once. A failure later than that is handed off as usual.
func TestCompactFailedAgain(t *testing.T) {
	fx, _ := handoffFixture(t)
	fx.clk.Add(time.Minute)
	fx.compactFailed("architect", fx.clk.Now())
	fx.status("architect", "idle")
	fx.tick() // asked
	fx.clk.Add(time.Minute)
	fx.status("architect", "busy")
	fx.writeNotes("architect", "hand-off\n")
	fx.tick()
	fx.clk.Add(time.Minute)
	fx.status("architect", "idle")
	if r := fx.tick(); r.Handoff["architect"] != "restarted" {
		t.Fatalf("want a restart: %+v", r.Handoff)
	}
	fx.clk.Add(time.Minute)
	fx.status("architect", "idle")
	fx.tick() // the new session's first line
	fx.f.Sent["aw-architect"] = nil

	fx.clk.Add(30 * time.Minute)
	fx.compactFailed("architect", fx.clk.Now())
	fx.status("architect", "idle")
	r := fx.tick()
	h := one(t, "human mail", fx.inbox("human"))
	if r.Handoff["architect"] != "compaction failing again" || len(fx.sent("architect")) != 0 ||
		!strings.Contains(h.Subject, "even after a restart") || !strings.Contains(h.Body, "maxTokens") {
		t.Fatalf("report %+v, sent %q, mail %+v", r.Handoff, fx.sent("architect"), h)
	}
	fx.clk.Add(10 * time.Minute)
	fx.compactFailed("architect", fx.clk.Now())
	fx.status("architect", "idle")
	if fx.tick(); len(fx.inbox("human")) != 1 || len(fx.sent("architect")) != 0 {
		t.Fatalf("told twice, or asked: %d %q", len(fx.inbox("human")), fx.sent("architect"))
	}
	fx.clk.Add(time.Hour)
	fx.compactFailed("architect", fx.clk.Now())
	fx.status("architect", "idle")
	if r = fx.tick(); r.Handoff["architect"] != "asked (compaction failed)" {
		t.Fatalf("an hour on, handed off again: %+v", r.Handoff)
	}
}

// answer is one turn of the agent that leaves its notes as they are: its reply to a request.
func (fx *fixture) answer(agent string) Report {
	fx.t.Helper()
	fx.clk.Add(10 * time.Second)
	fx.status(agent, "busy")
	fx.tick()
	fx.clk.Add(10 * time.Second)
	fx.status(agent, "idle")
	return fx.tick()
}

// H8 (T-45): an agent that wrote its hand-off just before it was asked has nothing to add. Once it
// has answered the request it is restarted, whichever of the three hand-offs it was asked for.
func TestHandoffWrittenBefore(t *testing.T) {
	asks := map[string]struct {
		ask  func(fx *fixture, turns *[]usage.Turn)
		want string
	}{
		"context":    {func(fx *fixture, turns *[]usage.Turn) { fx.turn(turns, "architect", 0, 85_000) }, "restarted"},
		"compaction": {func(fx *fixture, _ *[]usage.Turn) { fx.compactFailed("architect", fx.clk.Now()) }, "restarted"},
		"switch": {func(fx *fixture, _ *[]usage.Turn) {
			fx.m.LookPath = func(string) error { return nil }
			fx.request(&agent.Override{Runtime: "pi"})
		}, "switched"},
	}
	for name, a := range asks {
		for _, c := range []struct {
			what     string
			before   time.Duration // the notes' age at the request
			restarts bool
		}{
			{"just before", 1300 * time.Millisecond, true},
			{"at the limit", handoffFresh, true},
			{"older than the limit", handoffFresh + time.Second, false},
			{"from an earlier session", 20 * time.Minute, false},
		} {
			t.Run(name+" "+c.what, func(t *testing.T) {
				fx, turns := handoffFixture(t)
				fx.w.HandoffWait = time.Hour
				start := fx.clk.Now()
				fx.clk.Add(10 * time.Minute)
				fx.writeNotes("architect", "hand-off\n")
				at := fx.clk.Now().Add(-c.before)
				if err := os.Chtimes(fx.notesPath("architect"), at, at); err != nil {
					t.Fatal(err)
				}
				if early := at.Before(start); early != (c.what == "from an earlier session") {
					t.Fatalf("notes at %s, session at %s", at, start)
				}
				a.ask(fx, turns)
				fx.status("architect", "idle")
				before := fx.session("architect")
				fx.tick()
				if line := one(t, "request", fx.sent("architect")); !strings.Contains(line, "Already there?") {
					t.Fatalf("request %q", line)
				}
				fx.clk.Add(time.Minute)
				if fx.tick(); fx.session("architect") != before {
					t.Fatal("restarted before it answered")
				}
				r := fx.answer("architect")
				if restarted := fx.session("architect") != before; restarted != c.restarts || restarted && r.Handoff["architect"] != a.want {
					t.Fatalf("restarted %v, want %v; report %+v", restarted, c.restarts, r.Handoff)
				}
				if !c.restarts { // it still comes when the notes change
					fx.writeNotes("architect", "hand-off, looked at again\n")
					if r := fx.answer("architect"); r.Handoff["architect"] != a.want {
						t.Fatalf("after a change: %+v", r.Handoff)
					}
				}
			})
		}
	}
}

// H9 (T-45): notes from just before this session began are the last one's, however fresh they are.
func TestHandoffWrittenByLastSession(t *testing.T) {
	fx, turns := handoffFixture(t)
	fx.clk.Add(10 * time.Minute)
	fx.writeNotes("architect", "hand-off\n")
	fx.clk.Add(10 * time.Second)
	if err := fx.m.Restart("architect"); err != nil {
		t.Fatal(err)
	}
	fx.status("architect", "idle")
	fx.tick() // the session's first line
	fx.clk.Add(time.Minute)
	fx.turn(turns, "architect", 0, 85_000)
	fx.status("architect", "idle")
	if r := fx.tick(); r.Handoff["architect"] != "asked 85%" {
		t.Fatalf("report %+v", r.Handoff)
	}
	before := fx.session("architect")
	if fx.answer("architect"); fx.session("architect") != before {
		t.Fatal("restarted on the last session's notes")
	}
}

// H11 (T-45): with nudge = "always" a busy agent is asked too. The end of the turn it was in isn't an
// answer, so only notes written after the request count.
func TestHandoffAskedWhileBusy(t *testing.T) {
	fx, turns := handoffFixture(t)
	fx.w.Nudge = "always"
	fx.clk.Add(10 * time.Minute)
	fx.turn(turns, "architect", 0, 85_000)
	fx.writeNotes("architect", "hand-off\n")
	fx.status("architect", "busy")
	if r := fx.tick(); r.Handoff["architect"] != "asked 85%" {
		t.Fatalf("report %+v", r.Handoff)
	}
	before := fx.session("architect")
	fx.clk.Add(10 * time.Second)
	fx.status("architect", "idle")
	if fx.tick(); fx.session("architect") != before {
		t.Fatal("restarted at the end of the turn it was asked in")
	}
	fx.writeNotes("architect", "hand-off, looked at again\n")
	if r := fx.answer("architect"); r.Handoff["architect"] != "restarted" {
		t.Fatalf("after a change: %+v", r.Handoff)
	}
}

// H10 (T-45): the turn before the request can end during the pass that asks. Its idle report isn't
// an answer.
func TestHandoffOldTurnIsNoAnswer(t *testing.T) {
	fx, turns := handoffFixture(t)
	fx.clk.Add(10 * time.Minute)
	fx.turn(turns, "architect", 0, 85_000)
	fx.writeNotes("architect", "hand-off\n")
	fx.status("architect", "busy")
	fx.w.ContextWindow = func(string) int64 { // asked for in the pass, after it has looked at the status
		fx.status("architect", "idle")
		return 100_000
	}
	if r := fx.tick(); r.Handoff["architect"] != "asked 85%" {
		t.Fatalf("report %+v", r.Handoff)
	}
	fx.w.ContextWindow = func(string) int64 { return 100_000 }
	before := fx.session("architect")
	fx.clk.Add(10 * time.Second)
	if fx.tick(); fx.session("architect") != before {
		t.Fatal("restarted before it answered")
	}
	if r := fx.answer("architect"); r.Handoff["architect"] != "restarted" {
		t.Fatalf("answered: %+v", r.Handoff)
	}
}

// T-45: a typed line is cut at maxLine. With a long path and a long harness name, each request still
// says where the notes go and to stop, and what happens then.
func TestHandoffRequestsKeepTheirEnd(t *testing.T) {
	const harness = "claude-code vllm-pi6/qwen3-coder-next-80b-a3b-instruct-fp8"
	w := &Watcher{Manager: &agent.Manager{Home: "/home/" + strings.Repeat("long-directory/", 6) + ".aw"}}
	path := w.notes("cox-builder-1")
	for name, line := range map[string]string{
		"context":    w.contextRequest("cox-builder-1", 100),
		"compaction": w.compactRequest("cox-builder-1"),
		"switch":     w.switchRequest("cox-builder-1", harness, false),
		"coxswain":   w.switchRequest("cox-builder-1", harness, true),
	} {
		got := oneLine(line, maxLine)
		if !strings.Contains(got, path) || !strings.Contains(got, "hen stop") {
			t.Errorf("%s: %q", name, got)
		}
		if name == "switch" && (!strings.Contains(got, harness) || !strings.Contains(got, "aw restarts you on the new harness.")) {
			t.Errorf("%s: %q", name, got)
		}
	}
}
