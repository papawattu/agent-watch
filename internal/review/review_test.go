package review

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agent-watch/internal/groom"
)

var t0 = time.Date(2026, 12, 21, 9, 0, 0, 0, time.Local)

const good = "FINDING 14 wakes with no turn, T-4 | PROPOSAL Skip status mail | WHERE config | RISK low"

func one(t *testing.T, line string) Proposal {
	t.Helper()
	ps, err := Parse(line)
	if err != nil || len(ps) != 1 {
		t.Fatalf("%q: %v %v", line, ps, err)
	}
	return ps[0]
}

// D219 (Q3): the fixed format, each FINDING with evidence, each WHERE and RISK one of its words;
// every bad line is named.
func TestParse(t *testing.T) {
	p := one(t, "\n  FINDING 14  wakes, T-4 | PROPOSAL Skip status mail | WHERE config | RISK med \n\n")
	if p.Finding != "14 wakes, T-4" || p.Proposal != "Skip status mail" || p.Where != Config || p.Risk != "med" {
		t.Fatalf("%+v", p)
	}
	if again := one(t, p.Line()); again != p {
		t.Fatalf("%+v", again)
	}
	for line, want := range map[string]string{
		"skip status mail": "1 parts",
		"FINDING 1 | PROPOSAL a | b | WHERE config | RISK low":          "5 parts",
		"PROPOSAL a | FINDING 1 | WHERE config | RISK low":              "want FINDING",
		"FINDING 1 | PROPOSAL | WHERE config | RISK low":                "PROPOSAL is empty",
		"FINDING too many wakes | PROPOSAL a | WHERE config | RISK low": "no evidence",
		"FINDING 1 | PROPOSAL a | WHERE code | RISK low":                "WHERE \"code\"",
		"FINDING 1 | PROPOSAL a | WHERE habit | RISK none":              "RISK \"none\"",
	} {
		if _, err := Parse(good + "\n" + line); err == nil || !strings.Contains(err.Error(), "line 2: ") || !strings.Contains(err.Error(), want) || !strings.Contains(err.Error(), Format) {
			t.Errorf("%q: want %q, got %v", line, want, err)
		}
	}
	if _, err := Parse("x\n" + good + "\ny"); err == nil || !strings.Contains(err.Error(), "line 1") || !strings.Contains(err.Error(), "line 3") {
		t.Errorf("not every bad line: %v", err)
	}
	if ps, err := Parse(" \n"); err != nil || len(ps) != 0 {
		t.Errorf("%v %v", ps, err)
	}
	if _, err := Parse(strings.Repeat(good+"\n", Max+1)); err == nil {
		t.Error("too many accepted")
	}
}

// D219: a proposal that repeats one not adopted, or itself, or groom's findings, is dropped.
func TestDedup(t *testing.T) {
	found := []groom.Finding{{Key: "blocked:T-4", Tasks: []string{"T-4"}}, {Key: "duplicate:T-8:T-9", Tasks: []string{"T-8", "T-9"}}}
	mk := func(id, verdict, text string) Proposal {
		return Proposal{ID: id, Verdict: verdict, Reason: "no", Finding: "1", Proposal: text, Where: Habit}
	}
	earlier := []Proposal{mk("R-1", Reject, "Ask once"), mk("R-2", Defer, "Batch mail"), mk("R-3", "", "Check who is idle"),
		mk("R-4", Adopt, "Assign one task"), mk("R-5", Defer, "Name the branch"), mk("R-6", Adopt, "Name the branch")}
	for _, c := range []struct{ finding, proposal, where, why string }{
		{"2 threads", "once, ASK", Habit, "R-1 says the same, and was rejected: no"},
		{"2 threads", "Ask once", Persona, ""}, // elsewhere
		{"2 threads", "Batch mail", Habit, "R-2 says the same, and is deferred"},
		{"2 threads", "Check who is idle", Habit, "R-3 says the same, and waits"},
		{"2 threads", "Assign one task", Habit, ""}, // adopted, and it didn't help
		{"2 threads", "Name the branch", Habit, ""}, // adopted since it was deferred
		{"T-4 blocked 3d", "Unblock sooner", Habit, "groom already found it (blocked:T-4)"},
		{"T-4, T-9", "Look at the board", Habit, "blocked:T-4, duplicate:T-8:T-9"},
		{"T-4, T-5 stalled", "Look daily", Habit, ""},                        // T-5 isn't groom's
		{"T-4, asked in a2dfdc0b0e", "Answer blocked mail first", Habit, ""}, // the mail is more than groom has
		{"3 stalls", "Look twice", Habit, ""},
	} {
		kept, dropped := Dedup([]Proposal{{Finding: c.finding, Proposal: c.proposal, Where: c.where}}, earlier, found)
		if c.why == "" && len(kept) != 1 || c.why != "" && (len(dropped) != 1 || !strings.Contains(dropped[0].Why, c.why)) {
			t.Errorf("%+v: kept %v, dropped %v", c, kept, dropped)
		}
	}
	if kept, dropped := Dedup([]Proposal{one(t, good), one(t, good)}, nil, nil); len(kept) != 1 || len(dropped) != 1 {
		t.Errorf("twice in one review: %v %v", kept, dropped)
	}
}

// D219: proposals are kept by day and numbered across days, each with its own patch, and ruled
// once; deferring isn't settling.
func TestStore(t *testing.T) {
	s := &Store{Dir: filepath.Join(t.TempDir(), "reviews")}
	if ps, err := s.List(); err != nil || len(ps) != 0 {
		t.Fatalf("%v %v", ps, err)
	}
	a, b := one(t, good), one(t, "FINDING 3 threads | PROPOSAL Ask once | WHERE habit | RISK low")
	c := one(t, "FINDING 9 | PROPOSAL Say: which | WHERE persona | RISK high")
	kept, dropped, err := s.Add([]Proposal{a, a, c}, map[int][]byte{2: []byte("dropped"), 3: []byte("patch c")}, nil, "orchestrator", t0)
	if err != nil || len(kept) != 2 || len(dropped) != 1 || kept[1].ID != "R-2" || kept[0].Patch != "" || kept[1].Patch != "R-2.diff" {
		t.Fatalf("%+v %+v %v", kept, dropped, err)
	}
	if raw, _ := os.ReadFile(filepath.Join(s.Dir, "R-2.diff")); string(raw) != "patch c" {
		t.Fatalf("patch: %q", raw)
	}
	if raw, err := s.Patch(kept[1]); err != nil || string(raw) != "patch c" {
		t.Fatalf("Patch: %q %v", raw, err)
	}
	if raw, err := s.Patch(kept[0]); err != nil || raw != nil {
		t.Fatalf("Patch of one without: %q %v", raw, err)
	}
	if got := s.Show(kept[1]); !strings.HasSuffix(got, "patch: .aw/state/reviews/R-2.diff\n    patch c\n") {
		t.Fatalf("Show: %q", got)
	}
	os.WriteFile(filepath.Join(s.Dir, "R-2.diff"), []byte("patch d"), 0o644)
	if _, err := s.Patch(kept[1]); err == nil || !strings.Contains(err.Error(), "R-2.diff has changed since it was proposed") {
		t.Fatalf("a changed patch: %v", err)
	}
	if got := s.Show(kept[1]); strings.Contains(got, "patch d") || !strings.Contains(got, "has changed since") {
		t.Fatalf("Show, changed: %q", got)
	}
	if kept, _, err := s.Add([]Proposal{b}, nil, nil, "orchestrator", t0.Add(Every)); err != nil || kept[0].ID != "R-3" {
		t.Fatalf("%+v %v", kept, err)
	}
	if kept, dropped, err := s.Add([]Proposal{b}, nil, nil, "orchestrator", t0.Add(2*Every)); err != nil || len(kept) != 0 || len(dropped) != 1 {
		t.Fatalf("%+v %+v %v", kept, dropped, err)
	}
	raw, err := os.ReadFile(filepath.Join(s.Dir, "2026-12-21.md"))
	if err != nil || !strings.Contains(string(raw), "\nR-1 "+good+"\n") {
		t.Fatalf("%v\n%s", err, raw)
	}
	set := func(v string) func(*Proposal) error {
		return func(p *Proposal) error { p.Verdict, p.Decided = v, t0; return nil }
	}
	if _, err := s.Rule("R-1", set(Defer)); err != nil {
		t.Fatal(err)
	}
	ps, err := s.List()
	if err != nil || len(ps) != 3 || ps[0].Verdict != Defer || len(Waiting(ps)) != 2 || !ps[2].At.Equal(t0.Add(Every)) {
		t.Fatalf("%+v %v", ps, err)
	}
	if ds := Decisions(ps); len(ds) != 1 || !strings.Contains(ds[0].Text, "2 proposals to rule (R-2, R-3)") || !ds[0].Since.Equal(t0) {
		t.Fatalf("%+v", ds)
	}
	if _, err := s.Rule("R-1", set(Reject)); err != nil {
		t.Fatalf("a deferred one can't be ruled: %v", err)
	}
	if _, err := s.Rule("R-1", set(Adopt)); err == nil || !strings.Contains(err.Error(), "already ruled: reject") {
		t.Fatalf("%v", err)
	}
	if _, err := s.Rule("R-9", set(Adopt)); err == nil {
		t.Fatal("no such proposal")
	}
}

// D219: weekly, with a week's evidence; the summary has one line for a review, whichever way it went.
func TestState(t *testing.T) {
	dir := t.TempDir()
	st, err := LoadState(dir)
	if err != nil || !st.Due(t0) || !st.Since(t0).Equal(t0.Add(-Every)) {
		t.Fatalf("%+v %v", st, err)
	}
	st = State{Last: t0, To: []string{"orchestrator"}}
	if err := SaveState(dir, st); err != nil {
		t.Fatal(err)
	}
	if st, err = LoadState(dir); err != nil || st.Due(t0.Add(6*24*time.Hour)) || !st.Due(t0.Add(Every-time.Minute)) {
		t.Fatalf("%+v %v", st, err)
	}
	if got := st.Since(t0.Add(time.Hour)); !got.Equal(t0.Add(time.Hour - Every)) {
		t.Errorf("asked for early: since %s", got)
	}
	if got := st.Since(t0.Add(3 * Every)); !got.Equal(t0) {
		t.Errorf("late: since %s", got)
	}
	before, after := t0.Add(-time.Hour), t0.Add(48*time.Hour)
	answered := func(n int) State {
		return State{Last: t0, To: []string{"orchestrator"}, Answered: t0.Add(time.Hour), Proposed: n}
	}
	for _, c := range []struct {
		st    State
		ps    []Proposal
		since time.Time
		want  string
	}{
		{State{}, nil, before, ""},
		{State{Last: t0}, nil, before, "Self-review 2026-12-21: nothing to review"},
		{State{Last: t0}, nil, after, ""},
		{st, nil, after, "Self-review: asked orchestrator on 2026-12-21, no answer yet"},
		{answered(0), nil, before, "Self-review 2026-12-21: nothing proposed"},
		{answered(0), nil, after, ""},
		{answered(1), []Proposal{{Verdict: Adopt}}, before, "Self-review 2026-12-21: 1 proposal, all ruled"},
		{answered(1), []Proposal{{ID: "R-1"}}, before, ""}, // the decision is its line
		{State{Last: t0.Add(Every), To: []string{"o"}, Answered: t0}, nil, before, "Self-review: asked o on 2026-12-28, no answer yet"},
	} {
		if got := Line(c.st, c.ps, c.since); got != c.want {
			t.Errorf("%+v: %q, want %q", c, got, c.want)
		}
	}
}

// D219: the prompt has the evidence, what was proposed and found before, the format and the commands.
func TestAsk(t *testing.T) {
	a := one(t, good)
	a.ID, a.Verdict, a.Reason, a.Decided = "R-1", Reject, "status mail matters", t0
	b := a
	b.ID, b.Verdict = "R-2", Adopt
	out := Ask(t0.Add(-Every), t0, "\nSECTIONS\n", []Proposal{a, b}, []groom.Finding{{Kind: "blocked", Text: "T-4 is blocked"}})
	for _, want := range []string{"2026-12-14 09:00 to 2026-12-21 09:00", "\nSECTIONS\n", "aw lessons read --thread <id>", "aw task show T-n",
		".aw/notes/", "R-1 " + good, "reject 2026-12-21: status mail matters", "blocked T-4 is blocked", Format, "aw lessons propose <<'EOF'", "--none"} {
		if !strings.Contains(out, want) {
			t.Errorf("lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "R-2") {
		t.Errorf("lists an adopted one:\n%s", out)
	}
	if out := Ask(t0, t0, "", nil, nil); strings.Contains(out, "Already") || !strings.Contains(out, "nothing for this time") {
		t.Errorf("empty:\n%s", out)
	}
}
