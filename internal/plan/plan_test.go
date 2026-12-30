package plan

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"agent-watch/internal/task"
)

func parseFile(t *testing.T, path string) *Plan {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("testdata", path))
	if err != nil {
		t.Fatal(err)
	}
	return Parse(path, raw)
}

func slice(t *testing.T, p *Plan, id string) Slice {
	t.Helper()
	for _, s := range p.Slices {
		if s.ID == id {
			return s
		}
	}
	t.Fatalf("%s: no slice %s in %v", p.Path, id, ids(p))
	return Slice{}
}

func ids(p *Plan) []string {
	var out []string
	for _, s := range p.Slices {
		out = append(out, s.ID)
	}
	return out
}

func items(p *Plan, kind string) []Item {
	var out []Item
	for _, it := range p.Backlog {
		if it.Kind == kind {
			out = append(out, it)
		}
	}
	return out
}

// P1
func TestParseBeta(t *testing.T) {
	p := parseFile(t, "coxswain/docs/PLAN-BETA.md")
	if p.Title != "Next phase: beta (v0.1.0)" || p.Status != "accepted" || p.Kind != "plan" {
		t.Fatalf("title %q status %q kind %q", p.Title, p.Status, p.Kind)
	}
	if got := strings.Join(ids(p), ","); got != "B1,B2,B3,B4,B5,B6" {
		t.Fatalf("slices %s", got)
	}
	b1 := slice(t, p, "B1")
	if b1.Title != "Checkpoints (PLAN.md Phase 3, part 1)" || strings.Join(b1.Markers, ",") != "needs D59" {
		t.Fatalf("B1: %q %v", b1.Title, b1.Markers)
	}
	if !strings.HasPrefix(b1.Text, "### B1. ") || strings.Contains(b1.Text, "### B2") || len(b1.Text) < 100 {
		t.Fatalf("B1 text:\n%s", b1.Text)
	}
	if b5 := slice(t, p, "B5"); strings.Join(b5.Markers, ",") != "needs D61, D62" {
		t.Fatalf("B5 markers %v", b5.Markers)
	}
	def := items(p, "deferred")
	if len(def) != 4 || def[0].Text != "Phase 5: shared memory and the Memory Curator (D58)." || def[0].Ref != "D58" {
		t.Fatalf("deferred: %+v", def)
	}
	if !strings.Contains(def[2].Full, "unscheduled.") {
		t.Fatalf("continuation lines belong to the item: %q", def[2].Full)
	}
	dec := items(p, "decision")
	if len(dec) != 5 || dec[0].Ref != "D58" || dec[0].Open {
		t.Fatalf("decisions (table rows, all decided): %+v", dec)
	}
	if p.OpenDecisions() != 0 {
		t.Fatalf("open decisions: %d", p.OpenDecisions())
	}
}

// P2
func TestParseMarkers(t *testing.T) {
	p := parseFile(t, "coxswain/docs/PLAN-PHASE7.md")
	k1 := slice(t, p, "K1")
	if strings.Join(k1.Markers, ",") != "conditional,dropped" || strings.Contains(k1.Title, "DROPPED") || k1.Title != "The canary channel" {
		t.Fatalf("K1: %q %v", k1.Title, k1.Markers)
	}
	if j2 := slice(t, p, "J2"); strings.Join(j2.Markers, ",") != "conditional" || j2.Title != "The Judge as a gate" {
		t.Fatalf("J2: %q %v", j2.Title, j2.Markers)
	}
	if j0 := slice(t, p, "J0"); strings.Join(j0.Markers, ",") != "docs only" || j0.Title != "ADR-0011: the Judge" {
		t.Fatalf("J0: %q %v", j0.Title, j0.Markers)
	}
}

// P3
func TestParseAdoption(t *testing.T) {
	p := parseFile(t, "coxswain/docs/PLAN-PHASE9-ADOPTION.md")
	if p.Status != "PLANNED — not started" {
		t.Fatalf("status %q", p.Status)
	}
	if got := strings.Join(ids(p), ","); got != "A0,A0.1,A1,A1-defects,A2,A3" {
		t.Fatalf("slices %s", got)
	}
	dec := items(p, "decision")
	if len(dec) < 4 || !strings.HasPrefix(dec[0].Text, "A1. Which owner repos?") || dec[0].Ref != "D140" {
		t.Fatalf("assumptions as decisions: %+v", dec)
	}
}

// P4
func TestParsePhases(t *testing.T) {
	p := parseFile(t, "coxswain/docs/PLAN.md")
	if len(p.Slices) != 9 || p.Slices[0].ID != "Phase 0" || p.Slices[0].Title != "Foundations (week 1)" || p.Slices[8].ID != "Phase 8" {
		t.Fatalf("phases: %v", ids(p))
	}
	if n := len(items(p, "risk")); n != 6 {
		t.Fatalf("risks: %d", n)
	}
	if n := len(items(p, "decision")); n != 0 {
		t.Fatalf("'Decisions already made' isn't open work: %d decision items", n)
	}
}

// P5
func TestParseTDDBacklog(t *testing.T) {
	p := parseFile(t, "agent-watch/docs/tdd/LOG.md")
	lim := items(p, "limitation")
	if p.Kind != "backlog" || len(lim) != 3 || lim[1].Text != "Mail:" || !strings.Contains(lim[1].Full, "no `trash` view") {
		t.Fatalf("kind %q limitations %+v", p.Kind, lim)
	}
}

func write(t *testing.T, root, rel, body string) {
	t.Helper()
	p := filepath.Join(root, rel)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func paths(ps []*Plan) map[string]*Plan {
	out := map[string]*Plan{}
	for _, p := range ps {
		out[p.Path] = p
	}
	return out
}

// P6
func TestScan(t *testing.T) {
	root := t.TempDir()
	write(t, root, "docs/PLAN-X.md", "# X\n\n### A1. Thing\n")
	write(t, root, "BACKLOG.md", "just words\n")
	write(t, root, "docs/design.md", "# Design\n\n## Risks\n- it may fall over\n")
	write(t, root, "docs/notes.md", "# Notes\n\n## Ideas\n- one\n")
	write(t, root, ".samples/PLAN.md", "# hidden\n")
	write(t, root, "node_modules/a/PLAN.md", "# vendored\n")
	write(t, root, "docs/old/PLAN-OLD.md", "# old\n")
	write(t, root, "PLAN.md", "# Root plan\n")
	write(t, root, "sub/PLAN.md", "")
	s := &Scanner{Root: root, Exclude: []string{"docs/old/**"}, Now: time.Now}
	ps, err := s.Scan()
	if err != nil {
		t.Fatal(err)
	}
	got := paths(ps)
	for _, want := range []string{"docs/PLAN-X.md", "BACKLOG.md", "docs/design.md", "PLAN.md", "sub/PLAN.md"} {
		if got[want] == nil {
			t.Errorf("missing %s (have %v)", want, keys(got))
		}
	}
	for _, not := range []string{"docs/notes.md", ".samples/PLAN.md", "node_modules/a/PLAN.md", "docs/old/PLAN-OLD.md"} {
		if got[not] != nil {
			t.Errorf("shouldn't list %s", not)
		}
	}
	if got["PLAN.md"] != nil && (got["PLAN.md"].Name != "PLAN" || got["sub/PLAN.md"].Name != "sub/PLAN") {
		// Two PLAN.md files: the second gets its path as its name.
		if got["PLAN.md"].Name == got["sub/PLAN.md"].Name {
			t.Errorf("duplicate names: %q", got["PLAN.md"].Name)
		}
	}
	if e := got["sub/PLAN.md"]; e != nil && (e.Title != "PLAN" || e.Kind != "plan") {
		t.Errorf("an empty plan lists with its file name: %+v", e)
	}
	if d := got["docs/design.md"]; d != nil && d.Kind != "backlog" {
		t.Errorf("design.md is a backlog source: %q", d.Kind)
	}
}

// P7
func TestScanCache(t *testing.T) {
	root := t.TempDir()
	write(t, root, "PLAN.md", "# One\n")
	now := time.Date(2026, 12, 5, 9, 0, 0, 0, time.UTC)
	s := &Scanner{Root: root, Now: func() time.Time { return now }}
	if _, err := s.Scan(); err != nil {
		t.Fatal(err)
	}
	write(t, root, "PLAN.md", "# Two\n")
	future := time.Now().Add(time.Hour)
	os.Chtimes(filepath.Join(root, "PLAN.md"), future, future)
	now = now.Add(time.Second)
	ps, _ := s.Scan()
	if len(ps) != 1 || ps[0].Title != "One" {
		t.Fatalf("within 2s the last scan is reused: %+v", ps)
	}
	now = now.Add(2 * time.Second)
	ps, _ = s.Scan()
	if len(ps) != 1 || ps[0].Title != "Two" {
		t.Fatalf("a changed file is parsed again: %+v", ps)
	}
}

// T-44: a directory is listed again only when it changes, and a plan that comes, goes or changes
// is seen by the next scan.
func TestScanSeesChanges(t *testing.T) {
	root := t.TempDir()
	write(t, root, "docs/a/PLAN.md", "# One\n")
	now := time.Date(2026, 12, 5, 9, 0, 0, 0, time.UTC)
	s := &Scanner{Root: root, Now: func() time.Time { return now }}
	check := func(what string, want ...string) {
		t.Helper()
		old := time.Now().Add(-time.Hour) // the scan after the next change starts from settled directories
		defer func() {
			for _, d := range []string{"", "docs", "docs/a"} {
				os.Chtimes(filepath.Join(root, d), old, old)
			}
			now = now.Add(3 * time.Second)
			s.Scan()
			now = now.Add(3 * time.Second)
		}()
		ps, err := s.Scan()
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, p := range ps {
			got = append(got, p.Path+" "+p.Title)
		}
		if !slices.Equal(got, want) {
			t.Fatalf("%s: %q, want %q", what, got, want)
		}
	}
	check("first", "docs/a/PLAN.md One")
	write(t, root, "docs/a/PLAN.md", "# Longer\n")
	check("rewritten in place", "docs/a/PLAN.md Longer")
	write(t, root, "docs/a/PLAN-b.md", "# B\n")
	check("a new file", "docs/a/PLAN-b.md B", "docs/a/PLAN.md Longer")
	write(t, root, "docs/c/PLAN.md", "# C\n")
	check("a new directory", "docs/a/PLAN-b.md B", "docs/a/PLAN.md Longer", "docs/c/PLAN.md C")
	os.Remove(filepath.Join(root, "docs/a/PLAN-b.md"))
	check("removed", "docs/a/PLAN.md Longer", "docs/c/PLAN.md C")
}

// P8 (rule 37: a task linked to another plan's B1 must not count).
func TestProgress(t *testing.T) {
	p := parseFile(t, "coxswain/docs/PLAN-BETA.md")
	p.Path = "docs/PLAN-BETA.md"
	tasks := []*task.Task{
		{ID: "T-1", State: task.Accepted, Spec: "docs/PLAN-BETA.md#b1"},
		{ID: "T-2", State: task.InProgress, Spec: "docs/plan-beta.md#B2"},
		{ID: "T-3", State: task.Accepted, Spec: "docs/PLAN-ALPHA.md#b1"},
		{ID: "T-4", State: task.Accepted, Spec: "docs/PLAN-BETA.md"},
	}
	done, total := p.Progress(tasks)
	if done != 1 || total != 6 {
		t.Fatalf("progress %d/%d", done, total)
	}
	if lt := p.Linked(tasks, "B1"); lt == nil || lt.ID != "T-1" {
		t.Fatalf("B1 linked: %+v", lt)
	}
	if lt := p.Linked(tasks, "B2"); lt == nil || lt.ID != "T-2" {
		t.Fatalf("B2 linked: %+v", lt)
	}
	if lt := p.Linked(tasks, "B3"); lt != nil {
		t.Fatalf("B3 has no task: %+v", lt)
	}
	if SpecFor("docs/PLAN-BETA.md", "A0.1") != "docs/PLAN-BETA.md#a0.1" {
		t.Fatalf("spec: %s", SpecFor("docs/PLAN-BETA.md", "A0.1"))
	}
}

func keys(m map[string]*Plan) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	return out
}

// P9 (D68): slices written as table rows under ## Slices or ## Phases and slices.
func TestParseTableSlices(t *testing.T) {
	p := parseFile(t, "coxswain/docs/PLAN-AGENT-ADAPTERS.md")
	if got := strings.Join(ids(p), ","); got != "S0,S1,S2,S3,S4,S5,S6,S7,S8,S9,S10" {
		t.Fatalf("adapters slices %s", got)
	}
	if s1 := slice(t, p, "S1"); !strings.HasPrefix(s1.Title, "Engine interface split") || len([]rune(s1.Title)) > 80 {
		t.Fatalf("S1 title %q", s1.Title)
	}
	r := parseFile(t, "coxswain/docs/PLAN-STANDARD-AGENT-RUNTIME.md")
	if got := strings.Join(ids(r), ","); got != "SA0,SA1,SA2,SA3,SA4,SA5,SA6,SA7" {
		t.Fatalf("runtime slices %s", got)
	}
	if sa0 := slice(t, r, "SA0"); sa0.Title != "spike (no merge)" {
		t.Fatalf("SA0 title %q", sa0.Title)
	}
	if sa3 := slice(t, r, "SA3"); !strings.HasPrefix(sa3.Title, "All hook positions") {
		t.Fatalf("SA3 title %q", sa3.Title)
	}
}

// P10 (D68): look-alikes aren't plans. A review's findings aren't slices, and a heading that
// only mentions "owner decisions" in brackets isn't a decision section.
func TestParseLookAlikes(t *testing.T) {
	if p := parseFile(t, "coxswain/docs/REVIEW-PHASE0-R4.md"); len(p.Slices) != 0 || p.Kind != "" {
		t.Fatalf("review doc: kind %q slices %v", p.Kind, ids(p))
	}
	if p := parseFile(t, "coxswain/AGENTS.md"); len(items(p, "decision")) != 0 {
		t.Fatalf("AGENTS.md decisions: %+v", items(p, "decision"))
	}
	if p := parseFile(t, "coxswain/docs/PLAN-STANDARD-AGENT-RUNTIME.md"); len(items(p, "deferred")) == 0 || len(items(p, "decision")) == 0 {
		t.Fatalf("runtime backlog: %+v", p.Backlog)
	}
}

// A new plan is one aw can read: its slices are found, and none of the template is taken for backlog.
func TestTemplateIsReadable(t *testing.T) {
	p := Parse("PLAN-X.md", []byte(Template("x")))
	if p.Title != "Plan: x" || p.Status != "draft" || p.Kind != "plan" || len(p.Slices) != 2 || len(p.Backlog) != 0 {
		t.Fatalf("template read as %+v", p)
	}
	if p.Slices[0].ID != "A1" || p.Slices[1].ID != "A2" || len(p.Slices[1].Markers) != 1 {
		t.Fatalf("slices %+v", p.Slices)
	}
}

func TestNewPath(t *testing.T) {
	for in, want := range map[string]string{
		"beta": "PLAN-BETA.md", "PLAN-beta.md": "PLAN-BETA.md", "plan": "PLAN.md", "photo share": "PLAN-PHOTO-SHARE.md",
		"docs/v0.2": "docs/PLAN-V0.2.md", "docs/": "", "": "", "../x": "", "/etc/x": "", ".aw/x": "", "a/../../x": "", "a#b": "", "-x": "",
		"vendor/x": "", "docs//x": "",
	} {
		got, err := NewPath(in)
		if got != want || (err == nil) != (want != "") {
			t.Errorf("NewPath(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
}

// The plan names a slice's tasks: under its heading, or in its table row. The rest stays as it was.
func TestAddTask(t *testing.T) {
	const doc = "# P\n\n## Slices\n\n### A1. One\n\nDo it.\n\n### A2. Two\nDo that.\n\n| ID | What |\n|---|---|\n| A3 | Three |\n"
	add := func(s, slice, id string) string {
		t.Helper()
		b, err := AddTask([]byte(s), slice, id)
		if err != nil {
			t.Fatal(err)
		}
		if p := Parse("PLAN.md", b); len(p.Slices) != 3 {
			t.Fatalf("slices lost:\n%s", b)
		}
		return string(b)
	}
	for _, c := range []struct{ slice, old, new string }{
		{"A1", "One\n\nDo", "One\n\n**Task:** T-5\n\nDo"},
		{"a2", "Two\nDo", "Two\n\n**Task:** T-5\n\nDo"},
		{"A3", "| Three |", "| Three (T-5) |"},
	} {
		if got, want := add(doc, c.slice, "T-5"), strings.Replace(doc, c.old, c.new, 1); got != want {
			t.Errorf("%s:\n%s\nwant\n%s", c.slice, got, want)
		}
		crlf := strings.ReplaceAll(doc, "\n", "\r\n")
		if got, want := add(crlf, c.slice, "T-5"), strings.ReplaceAll(strings.Replace(doc, c.old, c.new, 1), "\n", "\r\n"); got != want {
			t.Errorf("%s with CRLF:\n%q", c.slice, got)
		}
	}
	twice := add(add(doc, "A1", "T-5"), "A1", "T-9")
	if !strings.Contains(twice, "**Task:** T-5, T-9\n") || strings.Count(twice, "**Task:**") != 1 {
		t.Errorf("a second task:\n%s", twice)
	}
	for _, s := range Parse("PLAN.md", []byte(twice)).Slices {
		if body := WithoutTasks(s.Text); s.ID == "A1" && body != "### A1. One\n\nDo it." {
			t.Errorf("body %q", body)
		}
	}
	if _, err := AddTask([]byte(doc), "A9", "T-5"); err == nil {
		t.Error("a slice that isn't there was named")
	}
}
