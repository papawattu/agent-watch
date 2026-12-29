package task

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"
)

// newBoard uses a clock that advances 1s per call (rule 20).
func newBoard(t *testing.T) *Board {
	t.Helper()
	var mu sync.Mutex
	clk := time.Date(2026, 12, 4, 9, 0, 0, 0, time.UTC)
	return &Board{Dir: filepath.Join(t.TempDir(), "tasks"), Now: func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		clk = clk.Add(time.Second)
		return clk
	}}
}

func mustNew(t *testing.T, b *Board, title string) *Task {
	t.Helper()
	k, err := b.New("orchestrator", Task{Title: title, Body: "do it\n"})
	if err != nil {
		t.Fatalf("New(%q): %v", title, err)
	}
	return k
}

func wantErr(t *testing.T, err error, mentions ...string) {
	t.Helper()
	if err == nil {
		t.Fatalf("want error mentioning %q, got nil", mentions)
	}
	for _, m := range mentions {
		if !strings.Contains(err.Error(), m) {
			t.Fatalf("error %q does not mention %q", err, m)
		}
	}
}

func deliverOK() error { return nil }

// mail applies a kind through OnMail and fails the test if refused.
func mail(t *testing.T, b *Board, by, id, kind string) {
	t.Helper()
	if err := b.OnMail(by, id, kind, "", deliverOK); err != nil {
		t.Fatalf("%s sends %s about %s: %v", by, kind, id, err)
	}
}

func state(t *testing.T, b *Board, id string) string {
	t.Helper()
	k, err := b.Get(id)
	if err != nil {
		t.Fatalf("Get(%s): %v", id, err)
	}
	return k.State
}

// Round trip: New then Get returns the same fields, and the file is frontmatter + body.
func TestNewAndGet(t *testing.T) {
	b := newBoard(t)
	k, err := b.New("orchestrator", Task{Title: "Login form", Spec: "docs/login.md", Body: "Acceptance: it logs in\n"})
	if err != nil {
		t.Fatal(err)
	}
	if k.ID != "T-1" || k.State != New || k.Type != "task" || k.Created.IsZero() || len(k.History) != 1 {
		t.Fatalf("new task: %+v", k)
	}
	if k.History[0].By != "orchestrator" || k.History[0].To != New {
		t.Fatalf("history: %+v", k.History)
	}
	got, err := b.Get("T-1")
	if err != nil {
		t.Fatal(err)
	}
	if got.Title != "Login form" || got.Spec != "docs/login.md" || got.Body != "Acceptance: it logs in\n" || !got.Created.Equal(k.Created) {
		t.Fatalf("round trip: %+v", got)
	}
	raw, _ := os.ReadFile(filepath.Join(b.Dir, "T-1.md"))
	if !strings.HasPrefix(string(raw), "---\n") || !strings.Contains(string(raw), "state: new") || !strings.HasSuffix(string(raw), "Acceptance: it logs in\n") {
		t.Fatalf("file:\n%s", raw)
	}
	if _, err := b.Get("T-2"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Get missing: %v", err)
	}
}

// K0
func TestConcurrentNewGivesUniqueIDs(t *testing.T) {
	b := newBoard(t)
	var wg sync.WaitGroup
	ids := make(chan string, 20)
	errs := make(chan error, 20)
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			k, err := b.New("orchestrator", Task{Title: fmt.Sprintf("task %d", i)})
			if err != nil {
				errs <- err
				return
			}
			ids <- k.ID
		}(i)
	}
	wg.Wait()
	close(ids)
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for id := range ids {
		if seen[id] {
			t.Fatalf("duplicate %s", id)
		}
		seen[id] = true
	}
	for i := 1; i <= 20; i++ {
		if !seen[fmt.Sprintf("T-%d", i)] {
			t.Fatalf("missing T-%d (got %v)", i, seen)
		}
	}
	all, err := b.List()
	if err != nil || len(all) != 20 || all[0].ID != "T-1" || all[1].ID != "T-2" || all[19].ID != "T-20" {
		t.Fatalf("List: %d tasks, err %v", len(all), err)
	}
}

// K1: the transition table, every (state × transition kind) pair.
func TestTransitionTable(t *testing.T) {
	open := []string{New, Assigned, InProgress, InReview, ChangesRequested, Approved, InQA, QAPassed, QAFailed}
	table := map[string]struct {
		from []string
		to   string
	}{
		"review-request":    {[]string{Assigned, InProgress, ChangesRequested}, InReview},
		"changes-requested": {[]string{InReview, Approved}, ChangesRequested}, // D12: merge conflicts
		"approved":          {[]string{InReview}, Approved},
		"merged":            {[]string{Approved}, InQA},
		"qa-passed":         {[]string{InQA}, QAPassed},
		"qa-failed":         {[]string{InQA}, QAFailed},
		"accepted":          {[]string{QAPassed}, Accepted},
		"rejected":          {[]string{QAPassed}, Rejected},
		"blocked":           {open, Blocked},
	}
	for kind, row := range table {
		allowed := map[string]bool{}
		for _, s := range row.from {
			allowed[s] = true
		}
		for _, s := range States {
			to, moves, err := Next(s, kind)
			if allowed[s] {
				if err != nil || !moves || to != row.to {
					t.Errorf("%s in %s: want → %s, got %q moves=%v err=%v", kind, s, row.to, to, moves, err)
				}
				continue
			}
			if err == nil {
				t.Errorf("%s in %s: want refusal, got → %q", kind, s, to)
				continue
			}
			if !strings.Contains(err.Error(), kind) || !strings.Contains(err.Error(), s) {
				t.Errorf("%s in %s: error should name kind and state: %v", kind, s, err)
			}
			if s != Accepted && s != Rejected && s != Closed && !strings.Contains(err.Error(), row.from[0]) {
				t.Errorf("%s in %s: error should say where it is allowed from: %v", kind, s, err)
			}
		}
	}
	// Kinds that don't move a task are fine in any state, terminal ones included.
	for _, kind := range []string{"", "question", "answer", "status", "done", "task", "bug", "request", "spec", "design"} {
		for _, s := range States {
			to, moves, err := Next(s, kind)
			if err != nil || moves || to != s {
				t.Errorf("%q in %s: want no change, got %q moves=%v err=%v", kind, s, to, moves, err)
			}
		}
	}
	// Terminal states say so.
	_, _, err := Next(Accepted, "review-request")
	wantErr(t, err, "accepted", "finished")
}

// K5
func TestHostileIDsAndTitles(t *testing.T) {
	for _, id := range []string{"", "t-1", "T-0", "T-01", "T-1/../x", "../T-1", "T-", "T-1 ", "T-1\n", "T-1234567890"} {
		if err := ValidID(id); err == nil || !strings.Contains(err.Error(), fmt.Sprintf("%q", id)) {
			t.Errorf("ValidID(%q) = %v, want error quoting the id", id, err)
		}
	}
	for _, id := range []string{"T-1", "T-42", "T-999999999"} {
		if err := ValidID(id); err != nil {
			t.Errorf("ValidID(%q) = %v", id, err)
		}
	}
	for _, title := range []string{"", "   ", "two\nlines", "cr\rhere", strings.Repeat("é", 121)} {
		if err := ValidTitle(title); err == nil || !strings.Contains(err.Error(), "title") {
			t.Errorf("ValidTitle(%q) = %v", title, err)
		}
	}
	if err := ValidTitle(strings.Repeat("é", 120)); err != nil {
		t.Errorf("120 runes should be fine: %v", err)
	}
	b := newBoard(t)
	_, err := b.New("orchestrator", Task{Title: "a\nb"})
	wantErr(t, err, "title")
	_, err = b.Get("../T-1")
	wantErr(t, err, `"../T-1"`)
	err = b.OnMail("builder-1", "T-1/../x", "question", "", deliverOK)
	wantErr(t, err, `"T-1/../x"`)
	if ents, _ := os.ReadDir(b.Dir); len(ents) > 2 { // at most .lock and .next
		t.Fatalf("hostile calls wrote files: %v", ents)
	}
}

// K6 (board side): OnMail moves the task only if delivery succeeds, and refuses before delivering.
func TestOnMailOrdering(t *testing.T) {
	b := newBoard(t)
	k := mustNew(t, b, "x")
	if _, err := b.Assign("orchestrator", k.ID, "builder-1", "reviewer"); err != nil {
		t.Fatal(err)
	}

	delivered := false
	err := b.OnMail("reviewer", k.ID, "approved", "", func() error { delivered = true; return nil })
	wantErr(t, err, "approved", Assigned)
	if delivered {
		t.Fatal("a refused message must not be delivered")
	}

	err = b.OnMail("builder-1", k.ID, "review-request", "", func() error { return errors.New("disk full") })
	wantErr(t, err, "disk full")
	if s := state(t, b, k.ID); s != Assigned {
		t.Fatalf("failed delivery changed state to %s", s)
	}

	err = b.OnMail("builder-1", "T-9", "question", "", func() error { delivered = true; return nil })
	if !errors.Is(err, ErrNotFound) || !strings.Contains(err.Error(), "T-9") || delivered {
		t.Fatalf("missing task: err=%v delivered=%v", err, delivered)
	}

	mail(t, b, "builder-1", k.ID, "review-request")
	got, _ := b.Get(k.ID)
	last := got.History[len(got.History)-1]
	if got.State != InReview || last.By != "builder-1" || last.From != Assigned || last.To != InReview || !strings.Contains(last.Note, "review-request") {
		t.Fatalf("after review-request: state %s, last event %+v", got.State, last)
	}
	// A kind that doesn't move the task still needs it to exist, and adds no history.
	mail(t, b, "reviewer", k.ID, "question")
	if again, _ := b.Get(k.ID); len(again.History) != len(got.History) {
		t.Fatal("a non-moving kind added history")
	}
}

func TestAssignStartBlockClose(t *testing.T) {
	b := newBoard(t)
	k := mustNew(t, b, "x")

	_, err := b.Start("builder-1", k.ID, nil)
	wantErr(t, err, "new") // can't start before assignment

	got, err := b.Assign("orchestrator", k.ID, "builder-1", "reviewer")
	if err != nil || got.State != Assigned || got.Owner != "builder-1" || got.Reviewer != "reviewer" {
		t.Fatalf("assign: %+v %v", got, err)
	}
	_, err = b.Start("builder-2", k.ID, nil)
	wantErr(t, err, "builder-1", "owner")
	if got, err = b.Start("builder-1", k.ID, nil); err != nil || got.State != InProgress {
		t.Fatalf("start: %+v %v", got, err)
	}

	// Reassigning an in-progress task keeps its state and the reviewer.
	if got, err = b.Assign("orchestrator", k.ID, "builder-2", ""); err != nil || got.State != InProgress || got.Owner != "builder-2" || got.Reviewer != "reviewer" {
		t.Fatalf("reassign: %+v %v", got, err)
	}

	if got, err = b.Block("builder-2", k.ID, "waiting for API key"); err != nil || got.State != Blocked || got.BlockedFrom != InProgress {
		t.Fatalf("block: %+v %v", got, err)
	}
	_, err = b.Block("builder-2", k.ID, "again")
	wantErr(t, err, "blocked")
	if got, err = b.Unblock("orchestrator", k.ID); err != nil || got.State != InProgress || got.BlockedFrom != "" {
		t.Fatalf("unblock: %+v %v", got, err)
	}
	_, err = b.Unblock("orchestrator", k.ID)
	wantErr(t, err, "not blocked")

	if got, err = b.Close("orchestrator", k.ID, "duplicate of T-2"); err != nil || got.State != Closed {
		t.Fatalf("close: %+v %v", got, err)
	}
	if !strings.Contains(got.History[len(got.History)-1].Note, "duplicate of T-2") {
		t.Fatalf("close note lost: %+v", got.History)
	}
	_, err = b.Close("orchestrator", k.ID, "")
	wantErr(t, err, "closed")
	_, err = b.Assign("orchestrator", k.ID, "builder-1", "")
	wantErr(t, err, "closed")
}

// K3: a task that fails QA returns to in-qa once all its bugs are resolved.
func TestBugLifecycle(t *testing.T) {
	b := newBoard(t)
	parent := mustNew(t, b, "feature")
	id := parent.ID
	b.Assign("orchestrator", id, "builder-1", "reviewer")
	for _, k := range []string{"review-request", "approved", "merged"} {
		mail(t, b, "x", id, k)
	}
	if s := state(t, b, id); s != InQA {
		t.Fatalf("want in-qa, got %s", s)
	}

	bug1, err := b.Report("qa", id, Task{Title: "crash on empty input", Body: "steps\n"})
	if err != nil || bug1.Type != "bug" || bug1.Parent != id || bug1.State != New {
		t.Fatalf("report: %+v %v", bug1, err)
	}
	bug2, _ := b.Report("qa", id, Task{Title: "typo"})
	if p, _ := b.Get(id); len(p.Bugs) != 2 || p.Bugs[0] != bug1.ID || p.Bugs[1] != bug2.ID {
		t.Fatalf("parent bugs: %v", p.Bugs)
	}
	_, err = b.Report("qa", "T-99", Task{Title: "x"})
	if !errors.Is(err, ErrNotFound) {
		t.Fatalf("report for missing parent: %v", err)
	}

	mail(t, b, "qa", id, "qa-failed")

	// bug1 goes all the way to merged; the parent waits for bug2.
	b.Assign("orchestrator", bug1.ID, "builder-2", "reviewer")
	for _, k := range []string{"review-request", "approved", "merged"} {
		mail(t, b, "x", bug1.ID, k)
	}
	if s := state(t, b, id); s != QAFailed {
		t.Fatalf("parent moved before all bugs were resolved: %s", s)
	}
	// Closing bug2 resolves it too.
	if _, err := b.Close("orchestrator", bug2.ID, "won't fix"); err != nil {
		t.Fatal(err)
	}
	p, _ := b.Get(id)
	last := p.History[len(p.History)-1]
	if p.State != InQA || last.From != QAFailed || !strings.Contains(last.Note, bug2.ID) {
		t.Fatalf("parent should return to in-qa: %s, %+v", p.State, last)
	}

	mail(t, b, "qa", id, "qa-passed")
	mail(t, b, "product-owner", id, "accepted")
	if s := state(t, b, id); s != Accepted {
		t.Fatalf("want accepted, got %s", s)
	}
}

// A bug resolved while its parent is still in-qa (not yet failed) leaves the parent alone.
func TestBugResolvedBeforeParentFails(t *testing.T) {
	b := newBoard(t)
	p := mustNew(t, b, "feature")
	b.Assign("o", p.ID, "builder-1", "")
	for _, k := range []string{"review-request", "approved", "merged"} {
		mail(t, b, "x", p.ID, k)
	}
	bug, _ := b.Report("qa", p.ID, Task{Title: "bug"})
	b.Close("o", bug.ID, "")
	if s := state(t, b, p.ID); s != InQA {
		t.Fatalf("parent: %s", s)
	}
	// Failing QA with every bug already resolved doesn't bounce back on its own.
	mail(t, b, "qa", p.ID, "qa-failed")
	if s := state(t, b, p.ID); s != QAFailed {
		t.Fatalf("parent: %s", s)
	}
}

// D188: a qa-failed task blocked to wait for its bug returns to qa on unblock once the bug is
// resolved, and to qa-failed while it isn't.
func TestUnblockAfterBugs(t *testing.T) {
	b := newBoard(t)
	p := mustNew(t, b, "feature")
	b.Assign("o", p.ID, "builder-1", "")
	for _, k := range []string{"review-request", "approved", "merged"} {
		mail(t, b, "x", p.ID, k)
	}
	bug, _ := b.Report("qa", p.ID, Task{Title: "broken spec"})
	bug2, _ := b.Report("qa", p.ID, Task{Title: "typo"})
	mail(t, b, "qa", p.ID, "qa-failed")
	if _, err := b.Block("orchestrator", p.ID, "waits for the bugs"); err != nil {
		t.Fatal(err)
	}
	b.Close("o", bug.ID, "")
	if s := state(t, b, p.ID); s != Blocked {
		t.Fatalf("still blocked until unblocked: %s", s)
	}
	b.Unblock("o", p.ID)
	if s := state(t, b, p.ID); s != QAFailed {
		t.Fatalf("one bug open: %s", s)
	}
	b.Block("orchestrator", p.ID, "waits")
	b.Close("o", bug2.ID, "")
	b.Unblock("o", p.ID)
	if s := state(t, b, p.ID); s != InQA {
		t.Fatalf("all resolved: %s", s)
	}
	// No bugs filed: nothing says it's fixed, so it stays qa-failed.
	q := mustNew(t, b, "other")
	b.Assign("o", q.ID, "builder-1", "")
	for _, k := range []string{"review-request", "approved", "merged", "qa-failed"} {
		mail(t, b, "x", q.ID, k)
	}
	b.Block("o", q.ID, "x")
	b.Unblock("o", q.ID)
	if s := state(t, b, q.ID); s != QAFailed {
		t.Fatalf("no bugs: %s", s)
	}
}

// K4: commands and mail on one task at once never corrupt it or lose a history entry.
func TestConcurrentUpdates(t *testing.T) {
	b := newBoard(t)
	k := mustNew(t, b, "x")
	b.Assign("o", k.ID, "builder-1", "")
	b.Start("builder-1", k.ID, nil)
	before, _ := b.Get(k.ID)

	var wg sync.WaitGroup
	var mu sync.Mutex
	ok := 0
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			var err error
			switch i % 3 {
			case 0:
				err = b.OnMail("builder-1", k.ID, "review-request", "", deliverOK)
			case 1:
				err = b.OnMail("reviewer", k.ID, "changes-requested", "", deliverOK)
			default:
				_, err = b.Assign("o", k.ID, fmt.Sprintf("builder-%d", i), "")
			}
			if err == nil {
				mu.Lock()
				ok++
				mu.Unlock()
			}
		}(i)
	}
	wg.Wait()
	after, err := b.Get(k.ID)
	if err != nil {
		t.Fatalf("task corrupted: %v", err)
	}
	if got := len(after.History) - len(before.History); got != ok {
		t.Fatalf("%d successful changes but %d new history entries", ok, got)
	}
	if after.State != InReview && after.State != ChangesRequested {
		t.Fatalf("final state %s", after.State)
	}
}

// K9: leftovers from crashes don't break anything, and IDs are never reused.
func TestLeftovers(t *testing.T) {
	b := newBoard(t)
	mustNew(t, b, "one")
	mustNew(t, b, "two")
	mustNew(t, b, "three")
	os.WriteFile(filepath.Join(b.Dir, "T-3.md.tmp"), []byte("half a fi"), 0o644)
	os.WriteFile(filepath.Join(b.Dir, ".lock"), []byte("stale"), 0o644)
	os.WriteFile(filepath.Join(b.Dir, "notes.txt"), []byte("hi"), 0o644)
	os.Remove(filepath.Join(b.Dir, "T-3.md"))

	all, err := b.List()
	if err != nil || len(all) != 2 {
		t.Fatalf("List with leftovers: %d %v", len(all), err)
	}
	k := mustNew(t, b, "four")
	if k.ID != "T-4" {
		t.Fatalf("ID reused after delete: %s", k.ID)
	}

	// Losing the counter file still never reuses an existing ID.
	os.Remove(filepath.Join(b.Dir, ".next"))
	if k := mustNew(t, b, "five"); k.ID != "T-5" {
		t.Fatalf("without counter: %s", k.ID)
	}

	for raw, why := range map[string]string{
		"---\nstate: [unclosed\n---\n": "",
		"no frontmatter\n":             "missing frontmatter",
		"---\nid: T-2\nstate: new\n":   "unterminated",
		"---\ntitle: x\n---\n":         "id and state",
	} {
		os.WriteFile(filepath.Join(b.Dir, "T-2.md"), []byte(raw), 0o644)
		_, err = b.List()
		wantErr(t, err, "T-2.md", why)
		_, err = b.Get("T-2")
		wantErr(t, err, "T-2.md", why)
	}
	_, err = b.Report("qa", "T-1", Task{Title: "two\nlines"})
	wantErr(t, err, "title")
}

func TestListOrder(t *testing.T) {
	b := newBoard(t)
	for i := 0; i < 11; i++ {
		mustNew(t, b, fmt.Sprintf("t%d", i))
	}
	all, _ := b.List()
	var ids []string
	for _, k := range all {
		ids = append(ids, k.ID)
	}
	if !sort.SliceIsSorted(all, func(i, j int) bool {
		return len(all[i].ID) < len(all[j].ID) || (len(all[i].ID) == len(all[j].ID) && all[i].ID < all[j].ID)
	}) || ids[10] != "T-11" {
		t.Fatalf("order: %v", ids)
	}
}

// caps is a capability table for Allowed tests.
func caps(have ...string) func(string) bool {
	return func(c string) bool {
		for _, h := range have {
			if h == c {
				return true
			}
		}
		return false
	}
}

// R0 + R0a: who may send which kind (D11, D12).
func TestAllowed(t *testing.T) {
	inReview := &Task{ID: "T-1", State: InReview, Owner: "builder-1", Reviewer: "reviewer"}
	noReviewer := &Task{ID: "T-1", State: InReview, Owner: "builder-1"}
	approved := &Task{ID: "T-1", State: Approved, Owner: "builder-1", Reviewer: "reviewer"}
	inQA := &Task{ID: "T-1", State: InQA, Owner: "builder-1"}
	passed := &Task{ID: "T-1", State: QAPassed, Owner: "builder-1"}
	assigned := &Task{ID: "T-1", State: Assigned, Owner: "builder-1"}

	cases := []struct {
		name    string
		t       *Task
		by      string
		kind    string
		can     func(string) bool
		mention string // "" = allowed
	}{
		{"owner asks for review", assigned, "builder-1", "review-request", caps(), ""},
		{"someone else asks for review", assigned, "builder-2", "review-request", caps(), "owner"},
		{"the reviewer approves", inReview, "reviewer", "approved", caps("review"), ""},
		{"the reviewer requests changes", inReview, "reviewer", "changes-requested", caps("review"), ""},
		{"builder approves own work (cycle 7 bypass)", inReview, "builder-1", "approved", caps(), "review capability"},
		{"no reviewer set and no capability", noReviewer, "builder-2", "approved", caps(), "review capability"},
		{"no reviewer set, changes without capability", noReviewer, "architect", "changes-requested", caps(), "review capability"},
		{"another reviewer when one is set", inReview, "reviewer-2", "approved", caps("review"), "reviewer"},
		{"any reviewer when none is set", noReviewer, "reviewer-2", "approved", caps("review"), ""},
		{"devops merges", approved, "devops", "merged", caps("merge"), ""},
		{"reviewer can't merge", approved, "reviewer", "merged", caps("review"), "merge capability"},
		{"merge conflict sends it back", approved, "devops", "changes-requested", caps("merge"), ""},
		{"reviewer can't reopen an approved task", approved, "reviewer", "changes-requested", caps("review"), "merge"},
		{"qa passes", inQA, "qa", "qa-passed", caps("qa"), ""},
		{"qa fails", inQA, "qa", "qa-failed", caps("qa"), ""},
		{"builder can't pass qa", inQA, "builder-1", "qa-passed", caps(), "qa capability"},
		{"product-owner accepts", passed, "product-owner", "accepted", caps("accept"), ""},
		{"product-owner rejects", passed, "product-owner", "rejected", caps("accept"), ""},
		{"orchestrator can't accept", passed, "orchestrator", "accepted", caps("task.manage"), "accept capability"},
		{"anyone can block", inReview, "architect", "blocked", caps(), ""},
		{"anyone can ask a question", passed, "architect", "question", caps(), ""},
		{"no kind", passed, "architect", "", caps(), ""},
		{"the human does anything", inReview, Human, "approved", caps(), ""},
		{"the human accepts", passed, Human, "accepted", caps(), ""},
	}
	for _, c := range cases {
		err := Allowed(c.t, c.by, c.kind, c.can)
		switch {
		case c.mention == "" && err != nil:
			t.Errorf("%s: want allowed, got %v", c.name, err)
		case c.mention != "" && (err == nil || !strings.Contains(err.Error(), c.mention) || !strings.Contains(err.Error(), c.by)):
			t.Errorf("%s: want refusal naming %q and %q, got %v", c.name, c.by, c.mention, err)
		}
	}
}

// Board.Can turns permissions on for mail and commands alike.
func TestBoardEnforcesPermissions(t *testing.T) {
	b := newBoard(t)
	b.Can = func(agent, c string) bool { return agent == "reviewer" && c == "review" }
	k := mustNew(t, b, "x")
	b.Assign("orchestrator", k.ID, "builder-1", "reviewer")
	mail(t, b, "builder-1", k.ID, "review-request")
	delivered := false
	err := b.OnMail("builder-1", k.ID, "approved", "", func() error { delivered = true; return nil })
	wantErr(t, err, "builder-1", "review")
	if delivered || state(t, b, k.ID) != InReview {
		t.Fatal("a refused kind was delivered or moved the task")
	}
	mail(t, b, "reviewer", k.ID, "approved")
}

// R0b: Start runs its hook under the lock; a failing hook means the task doesn't start.
func TestStartHook(t *testing.T) {
	b := newBoard(t)
	k := mustNew(t, b, "x")
	b.Assign("orchestrator", k.ID, "builder-1", "")
	_, err := b.Start("builder-1", k.ID, func(t *Task) error { return errors.New("git: worktree is dirty") })
	wantErr(t, err, "worktree is dirty")
	if got, _ := b.Get(k.ID); got.State != Assigned || got.Branch != "" {
		t.Fatalf("failed hook still started the task: %+v", got)
	}
	var seen string
	got, err := b.Start("builder-1", k.ID, func(t *Task) error {
		seen = t.State
		t.Branch = "aw/builder-1/" + t.ID
		return nil
	})
	if err != nil || got.State != InProgress || got.Branch != "aw/builder-1/T-1" {
		t.Fatalf("start: %+v %v", got, err)
	}
	if seen != Assigned {
		t.Fatalf("hook should run before the state changes, saw %s", seen)
	}
	if again, _ := b.Get(k.ID); again.Branch != "aw/builder-1/T-1" {
		t.Fatal("branch not saved")
	}
}

// D145: Amend appends a dated amendment to an open task's description, notes it in the history,
// and leaves the state, checks block and earlier text alone.
func TestAmend(t *testing.T) {
	b := newBoard(t)
	k, err := b.New("orchestrator", Task{Title: "x", Body: "Do the thing.\n\n```checks\ngo test ./...\n```\n"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b.Assign("orchestrator", k.ID, "builder-1", "reviewer"); err != nil {
		t.Fatal(err)
	}
	got, err := b.Amend("orchestrator", k.ID, "  Also fix exifdate.go:48.\nSame PR.  ")
	if err != nil {
		t.Fatal(err)
	}
	if got.State != Assigned {
		t.Fatalf("state moved: %s", got.State)
	}
	again, err := b.Get(k.ID) // saved, not only returned
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(again.Body, "Do the thing.") || !strings.Contains(again.Body, "```checks\ngo test ./...\n```") ||
		!strings.Contains(again.Body, "## Amendment (orchestrator, ") || !strings.HasSuffix(again.Body, "Also fix exifdate.go:48.\nSame PR.\n") {
		t.Fatalf("body:\n%s", again.Body)
	}
	last := again.History[len(again.History)-1]
	if last.By != "orchestrator" || last.Note != "amend: Also fix exifdate.go:48." || last.To != Assigned {
		t.Fatalf("history: %+v", last)
	}
	if _, err := b.Amend("orchestrator", k.ID, "Second."); err != nil {
		t.Fatal(err)
	}
	if again, _ = b.Get(k.ID); strings.Count(again.Body, "## Amendment") != 2 || !strings.Contains(again.Body, "Same PR.") {
		t.Fatalf("a second amendment adds, keeping the first:\n%s", again.Body)
	}
	_, err = b.Amend("orchestrator", k.ID, "  \n")
	wantErr(t, err, "nothing to amend")
	if _, err := b.Close("orchestrator", k.ID, ""); err != nil {
		t.Fatal(err)
	}
	_, err = b.Amend("orchestrator", k.ID, "late")
	wantErr(t, err, "closed")
}

// D150: RetryAs is Retry with its own note; Retry still notes "retry".
func TestRetryAs(t *testing.T) {
	b := newBoard(t)
	k, err := b.New("orchestrator", Task{Title: "x"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b.Assign("orchestrator", k.ID, "builder-1", "reviewer"); err != nil {
		t.Fatal(err)
	}
	if _, err := b.RetryAs("builder-1", k.ID, "auto-retry: infra (SandboxFailed)", func(*Task) error { return nil }); err == nil {
		t.Fatal("retried an assigned task")
	}
	if _, err := b.Start("builder-1", k.ID, nil); err != nil {
		t.Fatal(err)
	}
	got, err := b.RetryAs("builder-1", k.ID, "auto-retry: infra (SandboxFailed)", func(*Task) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	if e := got.History[len(got.History)-1]; got.State != InProgress || e.Note != "auto-retry: infra (SandboxFailed)" || e.From != InProgress {
		t.Fatalf("%s %+v", got.State, e)
	}
	if got, _ = b.Retry("builder-1", k.ID, func(*Task) error { return nil }); got.History[len(got.History)-1].Note != "retry" {
		t.Fatalf("retry: %+v", got.History)
	}
}

// The parse cache: a change to a returned task doesn't reach the next read, and a changed file
// is parsed again.
func TestReadCacheIsolated(t *testing.T) {
	b := newBoard(t)
	k, err := b.New("orchestrator", Task{Title: "x"})
	if err != nil {
		t.Fatal(err)
	}
	got, err := b.Get(k.ID)
	if err != nil {
		t.Fatal(err)
	}
	got.Title, got.Bugs = "changed", append(got.Bugs, "B-1")
	got.History[0].Note = "changed"
	again, err := b.Get(k.ID)
	if err != nil {
		t.Fatal(err)
	}
	if again.Title != "x" || len(again.Bugs) != 0 || again.History[0].Note == "changed" {
		t.Fatalf("a caller's change leaked: %+v", again)
	}
	if _, err := b.Assign("orchestrator", k.ID, "builder-1", "reviewer"); err != nil {
		t.Fatal(err)
	}
	if again, _ = b.Get(k.ID); again.State != Assigned {
		t.Fatalf("a changed file wasn't parsed again: %s", again.State)
	}
}

// D157: setting a task's branch again records nothing.
func TestSetBranchSameIsNoop(t *testing.T) {
	b := newBoard(t)
	k := mustNew(t, b, "x")
	// Set the branch.
	if err := b.SetBranch("builder-1", k.ID, "aw/builder-1/T-1"); err != nil {
		t.Fatal(err)
	}
	// Set the same branch again: no new event.
	if err := b.SetBranch("builder-1", k.ID, "aw/builder-1/T-1"); err != nil {
		t.Fatal(err)
	}
	got, err := b.Get(k.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Branch != "aw/builder-1/T-1" {
		t.Fatalf("branch: %q", got.Branch)
	}
	var branchEvents int
	for _, e := range got.History {
		if e.Note == "branch aw/builder-1/T-1" {
			branchEvents++
		}
	}
	if branchEvents != 1 {
		t.Fatalf("expected exactly one branch event, got %d: %+v", branchEvents, got.History)
	}
	// Set a different branch: records a second event.
	if err := b.SetBranch("builder-1", k.ID, "aw/builder-1/T-1-v2"); err != nil {
		t.Fatal(err)
	}
	got, err = b.Get(k.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Branch != "aw/builder-1/T-1-v2" {
		t.Fatalf("branch: %q", got.Branch)
	}
	branchEvents = 0
	for _, e := range got.History {
		if strings.HasPrefix(e.Note, "branch ") {
			branchEvents++
		}
	}
	if branchEvents != 2 {
		t.Fatalf("expected two branch events, got %d: %+v", branchEvents, got.History)
	}
}

// D163: a task's priority is urgent, normal or low; normal is the default and isn't written.
// Rank sorts urgent first, then normal (or empty), then low.
func TestPriority(t *testing.T) {
	for p, want := range map[string]int{Urgent: 0, Normal: 1, "": 1, Low: 2} {
		if got := Rank(p); got != want {
			t.Errorf("Rank(%q) = %d, want %d", p, got, want)
		}
		if got := (&Task{Priority: p}).Rank(); got != want {
			t.Errorf("Task{%q}.Rank() = %d, want %d", p, got, want)
		}
	}
	wantErr(t, ValidPriority("high"), `"high"`, "urgent, normal, low")
	for _, p := range []string{"", Urgent, Normal, Low} {
		if err := ValidPriority(p); err != nil {
			t.Errorf("ValidPriority(%q): %v", p, err)
		}
	}

	b := newBoard(t)
	_, err := b.New("orchestrator", Task{Title: "x", Priority: "high"})
	wantErr(t, err, `"high"`)
	if ids, _ := b.ids(); len(ids) != 0 {
		t.Fatalf("a refused priority created %v", ids)
	}
	u, err := b.New("orchestrator", Task{Title: "u", Priority: Urgent})
	if err != nil {
		t.Fatal(err)
	}
	n, err := b.New("orchestrator", Task{Title: "n", Priority: Normal})
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := b.Get(u.ID); got.Priority != Urgent {
		t.Fatalf("urgent not saved: %q", got.Priority)
	}
	raw, _ := os.ReadFile(b.path(n.ID))
	if got, _ := b.Get(n.ID); got.Priority != "" || strings.Contains(string(raw), "priority") {
		t.Fatalf("normal is written as nothing: %q\n%s", got.Priority, raw)
	}
	raw, _ = os.ReadFile(b.path(u.ID))
	if !strings.Contains(string(raw), "priority: urgent") {
		t.Fatalf("urgent not in the file:\n%s", raw)
	}
}

// D163: SetPriority changes an open task's priority with one history event; the same priority
// again records nothing, normal clears it, and an unknown value or a finished task is refused.
func TestSetPriority(t *testing.T) {
	b := newBoard(t)
	k := mustNew(t, b, "x")
	got, err := b.SetPriority("orchestrator", k.ID, Low)
	if err != nil {
		t.Fatal(err)
	}
	if got.Priority != Low || got.State != New {
		t.Fatalf("%q %s", got.Priority, got.State)
	}
	again, _ := b.Get(k.ID)
	last := again.History[len(again.History)-1]
	if again.Priority != Low || last.Note != "priority low" || last.By != "orchestrator" || last.To != New {
		t.Fatalf("saved %q, history %+v", again.Priority, last)
	}
	events := len(again.History)
	if _, err := b.SetPriority("orchestrator", k.ID, Low); err != nil {
		t.Fatal(err)
	}
	if again, _ = b.Get(k.ID); len(again.History) != events {
		t.Fatalf("the same priority recorded again: %+v", again.History)
	}
	if _, err := b.SetPriority("orchestrator", k.ID, Normal); err != nil {
		t.Fatal(err)
	}
	if again, _ = b.Get(k.ID); again.Priority != "" || again.History[len(again.History)-1].Note != "priority normal" {
		t.Fatalf("normal: %q %+v", again.Priority, again.History[len(again.History)-1])
	}
	_, err = b.SetPriority("orchestrator", k.ID, "asap")
	wantErr(t, err, `"asap"`)
	if _, err := b.Close("orchestrator", k.ID, ""); err != nil {
		t.Fatal(err)
	}
	_, err = b.SetPriority("orchestrator", k.ID, Urgent)
	wantErr(t, err, "closed")
}

// D171: a new or blocked task can be put to wait for something outside the team. The wait lasts
// until anything else happens to the task: a move, an amendment, a priority change.
func TestWait(t *testing.T) {
	b := newBoard(t)
	k := mustNew(t, b, "x")
	got, err := b.Wait("orchestrator", k.ID, "the next release cut")
	if err != nil || got.Waiting() != "the next release cut" || got.State != New {
		t.Fatalf("wait: %q %s %v", got.Waiting(), got.State, err)
	}
	if again, _ := b.Get(k.ID); again.Waiting() != "the next release cut" {
		t.Fatal("not saved")
	}
	if _, err := b.Wait("orchestrator", k.ID, "  "); err == nil {
		t.Fatal("a wait needs a reason")
	}
	got, _ = b.Amend("orchestrator", k.ID, "more detail")
	if got.Waiting() != "" {
		t.Fatal("an amendment ends the wait")
	}
	b.Wait("orchestrator", k.ID, "T-216 merged")
	got, _ = b.Block("orchestrator", k.ID, "needs T-216")
	if got.Waiting() != "" {
		t.Fatal("a move ends the wait")
	}
	if got, _ = b.Wait("orchestrator", k.ID, "T-216 merged"); got.Waiting() != "T-216 merged" {
		t.Fatal("a blocked task can wait")
	}
	if got, _ = b.SetPriority("orchestrator", k.ID, Urgent); got.Waiting() != "" {
		t.Fatal("a priority change ends the wait")
	}
	b.Unblock("orchestrator", k.ID)
	b.Assign("orchestrator", k.ID, "builder-1", "")
	if _, err := b.Wait("orchestrator", k.ID, "x"); err == nil {
		t.Fatal("an assigned task is its owner's to move, not to wait")
	}
}

// D174: the watcher, merging by rules in a project with no merge holder, may send merged and a
// merge conflict's changes-requested for an approved task; nothing else.
func TestWatcherMayMerge(t *testing.T) {
	k := &Task{ID: "T-1", State: Approved, Owner: "builder-1", Reviewer: "reviewer"}
	none := func(string) bool { return false }
	for _, kind := range []string{"merged", "changes-requested"} {
		if err := Allowed(k, "watcher", kind, none); err != nil {
			t.Fatalf("%s: %v", kind, err)
		}
	}
	for _, kind := range []string{"approved", "qa-passed", "accepted"} {
		if Allowed(k, "watcher", kind, none) == nil {
			t.Fatalf("the watcher may not send %s", kind)
		}
	}
	k.State = InReview
	if Allowed(k, "watcher", "changes-requested", none) == nil {
		t.Fatal("only an approved task's merge conflict")
	}
}

// D175: with no qa agent, the watcher passes QA and accepts a task it merged; only from in-qa
// and qa-passed.
func TestWatcherMayAccept(t *testing.T) {
	none := func(string) bool { return false }
	if Allowed(&Task{State: InQA}, "watcher", "qa-passed", none) != nil || Allowed(&Task{State: QAPassed}, "watcher", "accepted", none) != nil {
		t.Fatal("refused")
	}
	if Allowed(&Task{State: InQA}, "watcher", "qa-failed", none) == nil || Allowed(&Task{State: QAPassed}, "watcher", "rejected", none) == nil {
		t.Fatal("the watcher only passes")
	}
}

// D202 (scheduled-jobs S2, Open question 5): an agent may close a task it (or another agent, or
// aw) created, and close any task as a duplicate of an open one; a task the human created is
// closed only by the human, and an agent is told to propose it instead.
func TestCloseHumanCreatedAndDuplicate(t *testing.T) {
	b := newBoard(t)
	mine := mustNew(t, b, "mine")
	theirs, err := b.New(Human, Task{Title: "the human's"})
	if err != nil {
		t.Fatal(err)
	}
	keep := mustNew(t, b, "keep")

	_, err = b.Close("orchestrator", theirs.ID, "stale")
	wantErr(t, err, "created by the human", "propose", "aw mail send human")
	if state(t, b, theirs.ID) != New {
		t.Fatal("a refused close changed the task")
	}
	_, err = b.CloseDuplicate("orchestrator", theirs.ID, keep.ID, "")
	wantErr(t, err, "created by the human", "propose")
	if got, err := b.Close("orchestrator", mine.ID, "not needed"); err != nil || got.State != Closed {
		t.Fatalf("an agent closing its own task: %+v %v", got, err)
	}

	// --duplicate-of: the other task must exist, be open and be another task.
	dup := mustNew(t, b, "dup")
	_, err = b.CloseDuplicate("orchestrator", dup.ID, "T-99", "")
	wantErr(t, err, "T-99", "not found")
	_, err = b.CloseDuplicate("orchestrator", dup.ID, mine.ID, "")
	wantErr(t, err, mine.ID, "closed")
	_, err = b.CloseDuplicate("orchestrator", dup.ID, dup.ID, "")
	wantErr(t, err, "itself")
	_, err = b.CloseDuplicate("orchestrator", dup.ID, "x", "")
	wantErr(t, err, "T-<n>")
	if state(t, b, dup.ID) != New {
		t.Fatal("a refused duplicate close changed the task")
	}
	got, err := b.CloseDuplicate("orchestrator", dup.ID, keep.ID, "same words")
	if err != nil || got.State != Closed || got.History[len(got.History)-1].Note != "close: duplicate of "+keep.ID+": same words" {
		t.Fatalf("duplicate: %+v %v", got, err)
	}
	// A task an agent created, closed as a duplicate of the human's: fine.
	dup2 := mustNew(t, b, "dup2")
	if _, err := b.CloseDuplicate("orchestrator", dup2.ID, theirs.ID, ""); err != nil {
		t.Fatal(err)
	}
	// The human may close their own.
	if got, err := b.Close(Human, theirs.ID, "done with"); err != nil || got.State != Closed || got.Creator() != Human {
		t.Fatalf("the human closing theirs: %+v %v", got, err)
	}
}

// D204: the kinds whose mail moves a task to its recipient (or hands one over), so they always
// wake it: every kind in the transition table, and task (an assignment).
func TestMovesTask(t *testing.T) {
	for _, k := range []string{"review-request", "changes-requested", "approved", "merged", "qa-passed", "qa-failed",
		"accepted", "rejected", "blocked", "task"} {
		if !MovesTask(k) {
			t.Errorf("%s moves a task", k)
		}
	}
	for _, k := range []string{"", "status", "done", "question", "answer", "request", "spec", "design", "bug", "groom"} {
		if MovesTask(k) {
			t.Errorf("%s doesn't move a task", k)
		}
	}
}

// D210: a wait on the human, by its text, aged from when they were first asked.
func TestWaitsForHuman(t *testing.T) {
	at := func(h int) time.Time { return time.Date(2026, 12, 20, h, 0, 0, 0, time.UTC) }
	wait := func(h int, what string) Event {
		return Event{At: at(h), From: Blocked, To: Blocked, Note: waitNote + what}
	}
	for name, c := range map[string]struct {
		hist  []Event
		since time.Time // zero: not on the human
	}{
		"asked again":    {[]Event{wait(1, "T-3 merged"), wait(2, "human retry"), {At: at(3), From: Blocked, To: Blocked, Note: "amend"}, wait(4, "HUMAN merge of #706")}, at(2)},
		"the human":      {[]Event{wait(5, "the human's answer")}, at(5)},
		"moved between":  {[]Event{wait(1, "human retry"), {At: at(2), From: Blocked, To: InReview}, {At: at(3), From: InReview, To: Blocked}, wait(4, "human: merge")}, at(4)},
		"only named":     {[]Event{wait(1, "T-313 (per human) on main")}, time.Time{}},
		"another word":   {[]Event{wait(1, "humanize the dates")}, time.Time{}},
		"no longer":      {[]Event{wait(1, "human retry"), {At: at(2), From: Blocked, To: Blocked, Note: "amend"}}, time.Time{}},
		"nothing at all": {nil, time.Time{}},
	} {
		if since, ok := (&Task{History: c.hist}).WaitsForHuman(); ok == c.since.IsZero() || !since.Equal(c.since) {
			t.Errorf("%s: %v %v", name, since, ok)
		}
	}
}

// D232: who hears about each kind that moves a task, by the capabilities on the team.
func TestHears(t *testing.T) {
	full := map[string][]string{"merge": {"dev"}, "qa": {"qa"}, "accept": {"po"}, "task.manage": {"orc"}}
	for _, tc := range []struct {
		kind, by string
		team     map[string][]string
		want     []string
	}{
		{"approved", "rev", full, []string{"dev"}},
		{"changes-requested", "rev", full, []string{"own"}},
		{"merged", "dev", full, []string{"qa"}},
		{"qa-passed", "qa", full, []string{"po"}},
		{"qa-failed", "qa", full, []string{"orc"}},
		{"accepted", "po", full, nil},
		{"rejected", "po", full, []string{"orc"}},
		{"blocked", "own", full, []string{"orc"}},
		// nobody can act: the human, unless they sent it
		{"approved", "rev", nil, []string{Human}},
		{"merged", "dev", nil, []string{Human}},
		{"qa-passed", "qa", nil, []string{Human}},
		{"qa-failed", "qa", nil, []string{Human}},
		{"rejected", "po", nil, []string{Human}},
		{"blocked", "own", nil, []string{Human}},
		{"accepted", "po", nil, nil},
		{"merged", Human, nil, nil},
		// the sender acts next: nobody, and not the human in its place; another holder still hears
		{"approved", "rev", map[string][]string{"merge": {"rev"}}, nil},
		{"merged", "dev", map[string][]string{"qa": {"dev", "qa2"}}, []string{"qa2"}},
	} {
		tk := &Task{Owner: "own", Reviewer: "rev", State: InReview}
		got := tk.Hears(tc.by, tc.kind, func(c string) []string { return tc.team[c] })
		if !slices.Equal(got, tc.want) {
			t.Errorf("%s by %s with %v: %v, want %v", tc.kind, tc.by, tc.team, got, tc.want)
		}
		if !Routed(tc.kind) || tk.State != InReview {
			t.Errorf("%s: routed %v, state %s", tc.kind, Routed(tc.kind), tk.State)
		}
	}
	for _, k := range []string{"review-request", "task", "status", "done", ""} {
		if Routed(k) {
			t.Errorf("%q goes where it is addressed", k)
		}
	}
}
