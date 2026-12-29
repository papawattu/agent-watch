package cli

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agent-watch/internal/groom"
	"agent-watch/internal/task"
)

// D202 (scheduled-jobs S2, acceptance criterion 4): aw groom prints the findings now; the
// built-in job "groom" mails the orchestrator once per run with the findings it hasn't been
// sent, outside quiet hours only; the orchestrator settles some (a duplicate closed, a task
// assigned) and is refused closing the human's; what's still open past escalate is the human's
// decision in aw decisions and the summary.
func TestGroomCommand(t *testing.T) {
	t.Parallel()
	e := initialised(t)
	board := &task.Board{Dir: filepath.Join(e.root, ".aw", "tasks"), Now: func() time.Time { e.clk = e.clk.Add(time.Second); return e.clk }}
	move := func(id string, steps ...string) {
		t.Helper()
		for i := 0; i < len(steps); i += 2 {
			if err := board.OnMail(steps[i], id, steps[i+1], "", func() error { return nil }); err != nil {
				t.Fatal(err)
			}
		}
	}
	// T-1, the human's, assigned 8 days ago and untouched since: stale.
	e.run("", "task", "new", "-s", "Write the docs")
	e.run("", "task", "assign", "T-1", "builder-2")
	e.clk = e.clk.Add(7 * 24 * time.Hour)
	// T-2 blocked for 28h.
	e.run("orchestrator", "task", "new", "-s", "Payments")
	e.run("orchestrator", "task", "assign", "T-2", "builder-1")
	e.run("orchestrator", "task", "block", "T-2", "-m", "waiting for the API key")
	e.clk = e.clk.Add(25 * time.Hour)
	e.run("", "task", "new", "-s", "Login form")              // T-3: the human's, unassigned 3h
	e.run("orchestrator", "task", "new", "-s", "form: LOGIN") // T-4: its duplicate
	e.run("orchestrator", "task", "assign", "T-4", "builder-1")
	e.run("orchestrator", "task", "new", "-s", "Upload") // T-5: failed QA, no bug
	e.run("orchestrator", "task", "assign", "T-5", "builder-1")
	move("T-5", "builder-1", "review-request", "reviewer", "approved", "devops", "merged", "qa", "qa-failed")
	e.run("orchestrator", "task", "new", "-s", "Old feature") // T-6, closed; its bug T-7 open
	e.run("qa", "task", "report", "--for", "T-6", "-s", "Old feature breaks")
	e.run("orchestrator", "task", "assign", "T-7", "builder-2")
	e.run("", "task", "close", "T-6", "-m", "dropped")
	e.clk = e.clk.Add(3 * time.Hour)
	e.run("orchestrator", "task", "new", "-s", "Search") // T-8: unassigned, but only just

	out := e.run("", "groom")
	for _, want := range []string{
		"unassigned T-3 \"Login form\": new and unassigned for 3h\n           aw task assign T-3 <agent>\n",
		"blocked    T-2 \"Payments\": blocked for 28h (builder-1): waiting for the API key\n           aw task unblock T-2\n",
		"qa-failed  T-5 \"Upload\": failed QA and has no open bug\n",
		"bug        bug T-7 \"Old feature breaks\": open, but its task T-6 is closed\n           aw task close T-7 -m \"T-6 is closed\"\n",
		"stale      T-1 \"Write the docs\": assigned (builder-2), nothing has happened for 8d\n",
		"(the human created T-1: an agent may only propose closing it)",
		"duplicate  T-4 \"form: LOGIN\" has the same words as T-3 \"Login form\"\n           aw task close T-4 --duplicate-of T-3\n",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("aw groom lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "T-8") {
		t.Fatalf("a task unassigned under 2h found:\n%s", out)
	}
	var fs []groom.Finding
	if err := json.Unmarshal([]byte(e.run("", "groom", "--json")), &fs); err != nil || len(fs) != 6 {
		t.Fatalf("json: %v %+v", err, fs)
	}
	state := filepath.Join(e.root, ".aw", "state", "groom.json")
	if _, err := os.Stat(state); err == nil || unreadIn(e, "orchestrator") != 0 {
		t.Fatal("aw groom wrote the job's state or mailed")
	}

	// The job: off outside auto mode until [schedule.groom]; quiet hours hold its mail.
	if out := e.run("", "schedule"); strings.Contains(out, "groom") {
		t.Fatalf("groom listed while off:\n%s", out)
	}
	h := e.clk.Local().Hour()
	quiet := fmt.Sprintf("quiet = \"%02d:00-%02d:00\"\n", h, (h+2)%24)
	e.appendConfig("[schedule]\n" + quiet + "\n[schedule.groom]\n\n[schedule.summary]\n")
	if out := e.run("", "schedule"); !strings.Contains(out, "groom    built-in  every 6h") {
		t.Fatalf("groom not listed:\n%s", out)
	}
	if out := e.run("", "schedule", "run", "groom"); !strings.Contains(out, "quiet hours") || unreadIn(e, "orchestrator") != 0 {
		t.Fatalf("mailed in quiet hours:\n%s", out)
	}
	cfg := filepath.Join(e.root, ".aw", "aw.toml")
	raw, _ := os.ReadFile(cfg)
	os.WriteFile(cfg, []byte(strings.Replace(string(raw), quiet, "", 1)), 0o644)

	out = e.run("", "schedule", "run", "groom")
	if !strings.Contains(out, "mailed orchestrator 6 new findings") || unreadIn(e, "orchestrator") != 1 {
		t.Fatalf("the run:\n%s", out)
	}
	m := e.latest("orchestrator")
	for _, want := range []string{"Subject: groom: 6 findings\n", "Kind: groom\n", "Priority: normal\n",
		"T-3 \"Login form\": new and unassigned for 3h\n  aw task assign T-3 <agent>\n",
		"T-2 \"Payments\": blocked for 28h (builder-1): waiting for the API key\n  aw task unblock T-2\n",
		"  the human created T-1: propose closing it (aw mail send human --task T-1 -s \"Close T-1?\" -m \"<why>\"), don't close it\n",
		"T-4 \"form: LOGIN\" has the same words as T-3 \"Login form\"\n  aw task close T-4 --duplicate-of T-3\n"} {
		if !strings.Contains(m, want) {
			t.Fatalf("the mail lacks %q:\n%s", want, m)
		}
	}
	t.Logf("the groom mail:\n%s", m)
	e.run("", "schedule", "run", "groom")
	if unreadIn(e, "orchestrator") != 0 {
		t.Fatal("the same findings mailed twice")
	}

	// The orchestrator settles some; aw re-checks each against its rules.
	e.fails("orchestrator", "propose it instead", "task", "close", "T-1", "-m", "stale")
	e.fails("orchestrator", "propose it instead", "task", "close", "T-3", "--duplicate-of", "T-4")
	if out := e.run("orchestrator", "task", "close", "T-4", "--duplicate-of", "T-3"); out != "T-4 is closed as a duplicate of T-3\n" {
		t.Fatalf("close --duplicate-of: %q", out)
	}
	if out := e.run("", "task", "show", "T-4"); !strings.Contains(out, "close: duplicate of T-3") {
		t.Fatalf("the history:\n%s", out)
	}
	e.fails("orchestrator", "T-4 is closed", "task", "close", "T-5", "--duplicate-of", "T-4")
	e.fails("builder-1", "task.manage", "task", "close", "T-5", "--duplicate-of", "T-3")
	e.run("orchestrator", "task", "assign", "T-3", "builder-1")

	// A new finding later is mailed alone.
	e.clk = e.clk.Add(2 * time.Hour)
	e.run("", "schedule", "run", "groom")
	if m := e.latest("orchestrator"); !strings.Contains(m, "Subject: groom: 1 finding\n") || !strings.Contains(m, "T-8 \"Search\"") || strings.Contains(m, "T-2") {
		t.Fatalf("the second mail:\n%s", m)
	}

	// A day after the first mail, what's still open is the human's.
	e.clk = e.clk.Add(23 * time.Hour)
	out = e.run("", "decisions")
	for _, want := range []string{"groom  25h", "T-2 \"Payments\": blocked for 2d (builder-1): waiting for the API key (mailed to the orchestrator 25h ago)",
		"aw task unblock T-2", "T-5 \"Upload\"", "bug T-7", "T-1 \"Write the docs\""} {
		if !strings.Contains(out, want) {
			t.Fatalf("aw decisions lacks %q:\n%s", want, out)
		}
	}
	for _, not := range []string{"T-3", "T-4", "T-8"} {
		if strings.Contains(out, not) {
			t.Fatalf("aw decisions has %s, settled or mailed under a day ago:\n%s", not, out)
		}
	}
	e.run("", "schedule", "run", "summary")
	if m := e.latest(""); !strings.Contains(m, "groom") || !strings.Contains(m, "aw task unblock T-2") {
		t.Fatalf("the summary:\n%s", m)
	}
}

// D202: with no agent holding task.manage there's no one to mail: the findings go straight to
// the human's decisions.
func TestGroomWithoutOrchestrator(t *testing.T) {
	t.Parallel()
	e := harnessProject(t, map[string]string{"builder": ""})
	e.run("", "task", "new", "-s", "Login form")
	e.clk = e.clk.Add(3 * time.Hour)
	e.appendConfig("[schedule.groom]\n")
	mails := unreadIn(e, "human")
	if out := e.run("", "schedule", "run", "groom"); !strings.Contains(out, "no agent holds task.manage") {
		t.Fatalf("the run:\n%s", out)
	}
	if unreadIn(e, "human") != mails {
		t.Fatal("mailed")
	}
	if out := e.run("", "decisions"); !strings.Contains(out, "groom  new  T-1 \"Login form\": new and unassigned for 3h  aw task assign T-1 <agent>") {
		t.Fatalf("aw decisions:\n%s", out)
	}
}

// D202: on by default in auto mode, like the other built-in jobs; off = true turns it off there too.
func TestGroomOnInAutoMode(t *testing.T) {
	t.Parallel()
	e := initialised(t)
	p := e.project()
	if p.groomOn() {
		t.Fatal("on outside auto mode")
	}
	p.Config.Auto.Approve = "orchestrator"
	if !p.groomOn() {
		t.Fatal("off in auto mode")
	}
	p.Config.Schedule.GroomOff = true
	if p.groomOn() {
		t.Fatal("off = true ignored")
	}
}
