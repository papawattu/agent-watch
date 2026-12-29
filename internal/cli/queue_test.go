package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"agent-watch/internal/task"
)

// queueEnv has two remote agents and a local builder, and tasks in every queue case:
// T-1 a local agent's, T-2 normal, T-3 urgent, T-4 low, T-5 started, T-6 changes-requested
// (assigned before T-2), T-7 unassigned.
func queueEnv(t *testing.T) *env {
	t.Helper()
	e := coxEnv(t)
	os.WriteFile(filepath.Join(e.root, ".aw", "aw.toml"), []byte("[team]\norchestrator = 1\nbuilder = 1\nreviewer = 1\n"+
		"[[agent]]\nname = \"cox-builder-1\"\npersona = \"builder\"\nruntime = \"coxswain\"\n"+
		"[[agent]]\nname = \"cox-builder-2\"\npersona = \"builder\"\nruntime = \"coxswain\"\n"+
		"[coxswain]\ncontext = \"kc\"\nnamespaces = [\"samples\"]\nrepo = \"http://gitea/x.git\"\ngit_remote = \"cox\"\n"), 0o644)
	for i := 1; i <= 7; i++ {
		args := []string{"task", "new", "-s", "job " + string(rune('0'+i))}
		switch i {
		case 3:
			args = append(args, "--priority", "urgent")
		case 4:
			args = append(args, "--priority", "low")
		}
		e.run("", args...)
	}
	e.run("", "task", "assign", "T-1", "builder")
	e.run("", "task", "assign", "T-6", "cox-builder-2")
	e.run("", "task", "assign", "T-2", "cox-builder-1")
	e.run("", "task", "assign", "T-3", "cox-builder-2")
	e.run("", "task", "assign", "T-4", "cox-builder-1")
	e.run("", "task", "assign", "T-5", "cox-builder-1")
	b := &task.Board{Dir: filepath.Join(e.root, ".aw", "tasks")}
	if _, err := b.Start(task.Human, "T-5", nil); err != nil {
		t.Fatal(err)
	}
	for _, kind := range []string{"review-request", "changes-requested"} {
		if err := b.OnMail(task.Human, "T-6", kind, "", nil); err != nil {
			t.Fatal(err)
		}
	}
	return e
}

func writeWaiting(t *testing.T, e *env, waiting map[string]string) {
	t.Helper()
	b, _ := json.Marshal(map[string]any{"remote_waiting": waiting})
	dir := filepath.Join(e.root, ".aw", "state")
	os.MkdirAll(dir, 0o755)
	if err := os.WriteFile(filepath.Join(dir, "watcher.json"), b, 0o644); err != nil {
		t.Fatal(err)
	}
}

// queueLines are aw queue's rows as fields split on runs of two or more spaces.
func queueLines(t *testing.T, out string) [][]string {
	t.Helper()
	lines := strings.Split(strings.TrimRight(out, "\n"), "\n")
	if !strings.HasPrefix(lines[0], "#") || !strings.Contains(lines[0], "WHY") {
		t.Fatalf("header: %q", lines[0])
	}
	var rows [][]string
	for _, l := range lines[1:] {
		var f []string
		for _, c := range strings.Split(l, "  ") {
			if c = strings.TrimSpace(c); c != "" {
				f = append(f, c)
			}
		}
		rows = append(rows, f)
	}
	return rows
}

// D167 (auto-loops A2): aw queue lists remote agents' assigned and changes-requested tasks in the
// dispatcher's order, each with the watcher's wait reason, or next/queued when none is recorded.
func TestQueue(t *testing.T) {
	t.Parallel()
	e := initialised(t)
	if out := e.run("", "queue"); out != "nothing queued for remote agents\n" {
		t.Fatalf("empty: %q", out)
	}
	if out := strings.TrimSpace(e.run("", "queue", "--json")); out != "[]" {
		t.Fatalf("empty json: %q", out)
	}

	e = queueEnv(t)
	want := func(rows [][]string, exp ...string) {
		t.Helper()
		if len(rows) != len(exp) {
			t.Fatalf("rows: %q", rows)
		}
		for i, r := range rows {
			if got := strings.Join(r, "|"); got != exp[i] {
				t.Errorf("row %d = %q, want %q", i+1, got, exp[i])
			}
		}
	}
	// No watcher state: the first is next, the rest queued.
	want(queueLines(t, e.run("", "queue")),
		"1|T-3!|job 3|cox-builder-2|assigned|next",
		"2|T-6|job 6|cox-builder-2|changes-requested|queued",
		"3|T-2|job 2|cox-builder-1|assigned|queued",
		"4|T-4↓|job 4|cox-builder-1|assigned|queued")

	writeWaiting(t, e, map[string]string{"T-3": "3/3 Loops active", "T-4": "qwen-gpus is full (2 of 2 slots busy, 1 by Loops)",
		"T-5": "not queued, not shown"})
	out := e.run("", "queue")
	want(queueLines(t, out),
		"1|T-3!|job 3|cox-builder-2|assigned|3/3 Loops active",
		"2|T-6|job 6|cox-builder-2|changes-requested|queued",
		"3|T-2|job 2|cox-builder-1|assigned|queued",
		"4|T-4↓|job 4|cox-builder-1|assigned|qwen-gpus is full (2 of 2 slots busy, 1 by Loops)")
	if strings.Contains(out, "not shown") {
		t.Fatalf("a task that isn't queued is shown:\n%s", out)
	}

	var rows []map[string]any
	if err := json.Unmarshal([]byte(e.run("", "queue", "--json")), &rows); err != nil {
		t.Fatal(err)
	}
	if len(rows) != 4 || rows[0]["position"] != 1.0 || rows[0]["id"] != "T-3" || rows[0]["priority"] != "urgent" ||
		rows[0]["title"] != "job 3" || rows[0]["owner"] != "cox-builder-2" || rows[0]["state"] != "assigned" ||
		rows[0]["why"] != "3/3 Loops active" || rows[1]["why"] != "queued" || rows[3]["position"] != 4.0 {
		t.Fatalf("json: %+v", rows)
	}
	if _, ok := rows[1]["priority"]; ok {
		t.Fatalf("normal priority is left out: %+v", rows[1])
	}

	// The TUI's :queue gets the same rows.
	s, err := e.backend("").Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(s.Queue) != 4 || s.Queue[0].ID != "T-3" || s.Queue[0].Mark != "!" || s.Queue[0].Why != "3/3 Loops active" ||
		s.Queue[2].ID != "T-2" || s.Queue[2].Why != "queued" || s.Queue[3].Position != 4 {
		t.Fatalf("snapshot queue: %+v", s.Queue)
	}

	writeWaiting(t, e, nil)
	os.WriteFile(filepath.Join(e.root, ".aw", "state", "watcher.json"), []byte("{"), 0o644)
	e.fails("", "watcher.json", "queue")
}

// D187: a task waiting for a review Loop or to merge is listed after the queue, unnumbered; an
// in-progress task's wait still isn't.
func TestQueueWaitingOutside(t *testing.T) {
	t.Parallel()
	e := queueEnv(t)
	e.run("", "task", "assign", "T-7", "cox-builder-1")
	b := &task.Board{Dir: filepath.Join(e.root, ".aw", "tasks")}
	if _, err := b.Start(task.Human, "T-7", nil); err != nil {
		t.Fatal(err)
	}
	if err := b.OnMail(task.Human, "T-7", "review-request", "", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Start(task.Human, "T-2", nil); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"review-request", "approved"} {
		if err := b.OnMail(task.Human, "T-2", k, "", nil); err != nil {
			t.Fatal(err)
		}
	}
	writeWaiting(t, e, map[string]string{"T-7": "3/3 Loops active", "T-2": "merged as abc; after_merge_check running for 2m",
		"T-5": "in progress, not shown", "T-1": "local, not shown"})
	rows := queueLines(t, e.run("", "queue"))
	got := []string{}
	for _, r := range rows[len(rows)-2:] {
		got = append(got, strings.Join(r, "|"))
	}
	if strings.Join(got, "\n") != "-|T-2|job 2|cox-builder-1|approved|merged as abc; after_merge_check running for 2m\n-|T-7|job 7|cox-builder-1|in-review|3/3 Loops active" ||
		len(rows) != 5 {
		t.Fatalf("rows: %q", rows)
	}
	s, err := e.backend("").Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(s.Queue) != 5 || s.Queue[4].ID != "T-7" || s.Queue[4].Pos() != "-" || s.Queue[0].Pos() != "1" {
		// T-2 left the queue (approved), so 3 queued + 2 waiting outside
		t.Fatalf("snapshot: %+v", s.Queue)
	}
}
