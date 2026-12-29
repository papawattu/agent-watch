package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"agent-watch/internal/lessons"
)

// D215: aw lessons digest has the process sections, with mail counted from the sent folders (so
// neither a deleted inbox copy nor a cap on listing an inbox changes a count), and [review]
// sections = [] turns them off. Mail volume alone doesn't get a digest mailed.
func TestLessonsProcess(t *testing.T) {
	t.Parallel()
	e := initialised(t)
	digest := func() lessons.Digest {
		t.Helper()
		var dg lessons.Digest
		if err := json.Unmarshal([]byte(e.run("", "lessons", "digest", "--json")), &dg); err != nil {
			t.Fatal(err)
		}
		return dg
	}
	e.appendConfig("[schedule.lessons]\n")
	e.run("orchestrator", "mail", "send", "human", "--kind", "status", "-s", "all well", "-m", "nothing to report")
	if out := e.run("", "schedule", "run", "lessons"); !strings.Contains(out, "nothing since") {
		t.Fatalf("mailed for volume alone:\n%s", out)
	}
	os.Remove(filepath.Join(e.root, ".aw", "state", "lessons.json"))
	e.run("qa", "mail", "send", "human", "--kind", "question", "-s", "which db?", "-m", "postgres or sqlite?")
	inbox := filepath.Join(e.root, ".aw", "mail", "human", "new")
	es, err := os.ReadDir(inbox)
	if err != nil || len(es) != 2 {
		t.Fatalf("%v %v", es, err)
	}
	for _, f := range es {
		os.Remove(filepath.Join(inbox, f.Name()))
	}
	if m := digest().Process.Mail; len(m.HumanUnanswered) != 0 { // the human has task_stale to answer (D216)
		t.Fatalf("%+v", m)
	}
	e.clk = e.clk.Add(e.project().Config.Settings.TaskStale.D)
	m := digest().Process.Mail
	if m == nil || m.Messages != 2 || m.HumanStatus != 1 || len(m.HumanUnanswered) != 1 {
		t.Fatalf("%+v", m)
	}
	if out := e.run("", "lessons", "digest"); !strings.Contains(out, "threads the human never answered:") {
		t.Fatalf("%s", out)
	}
	p := e.project()
	if in := p.processInputs(); in.IdleAfter != p.Config.Settings.IdleAfter.D || in.TaskStale != p.Config.Settings.TaskStale.D ||
		len(in.Sections) != 4 || strings.Join(in.Holders("task.manage"), ",") != "orchestrator" {
		t.Fatalf("inputs: %+v", in)
	}
	e.appendConfig("[review]\nsections = []\n")
	if dg := digest(); dg.Process != nil {
		t.Fatalf("off: %+v", dg.Process)
	}
}
