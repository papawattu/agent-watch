package watch

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agent-watch/internal/decisions"
	"agent-watch/internal/mail"
	"agent-watch/internal/task"
)

// refillFixture is a team with a product owner, an orchestrator and a builder whose board needs
// two tasks with builder work; nobody is running, so only the watcher's own mail is sent.
func refillFixture(t *testing.T) *fixture {
	fx := setup(t, "[team]\nproduct-owner = 1\norchestrator = 1\nbuilder = 1\n")
	fx.w.ReportTo = []string{"orchestrator"}
	fx.w.RefillMin = 2
	fx.w.RefillEscalate = 24 * time.Hour
	fx.w.Decide = &decisions.Sources{StateDir: filepath.Join(fx.m.Home, "state")}
	return fx
}

// RF1 (D205): a board with fewer tasks of builder work than wanted is dry; after refill_after
// (30m) the product owner is asked once, with the orchestrator on cc and the blocked and waiting
// tasks listed; reminded once after refill_remind (2h); the human told after escalate.
func TestRefill(t *testing.T) {
	fx := refillFixture(t)
	waiting := fx.task("T-3", task.New, "", time.Hour)
	waiting.History = []task.Event{{Note: "waiting: the human's release number"}}
	fx.setTasks(fx.task("T-1", task.InProgress, "builder", time.Hour), fx.task("T-2", task.Blocked, "builder", time.Hour), waiting,
		fx.task("T-4", task.InQA, "builder", time.Hour), fx.task("T-5", task.Accepted, "builder", time.Hour))
	if r := fx.tick(); r.Refill != "" || len(fx.inbox("product-owner")) != 0 {
		t.Fatalf("mailed as soon as it's dry: %q", r.Refill)
	}
	fx.clk.Add(29 * time.Minute)
	if fx.tick(); len(fx.inbox("product-owner")) != 0 {
		t.Fatal("mailed before refill_after")
	}
	fx.clk.Add(time.Minute)
	r := fx.tick()
	m := one(t, "refill mail", fx.inbox("product-owner"))
	if r.Refill != "asked" || m.From != mail.Watcher || m.Kind != "request" || len(m.Cc) != 1 || m.Cc[0] != "orchestrator" ||
		!strings.Contains(m.Subject, "dry") || !strings.Contains(m.Body, "1 open task with work for builders for 30m") ||
		!strings.Contains(m.Body, "take 2 at once") || !strings.Contains(m.Body, "aw backlog") ||
		!strings.Contains(m.Body, "T-2 blocked") || !strings.Contains(m.Body, "T-3 waiting for the human's release number") ||
		strings.Contains(m.Body, "T-4") || strings.Contains(m.Body, "T-1:") {
		t.Fatalf("report %q, mail %+v\n%s", r.Refill, m, m.Body)
	}
	if n := len(fx.inbox("orchestrator")); n != 1 {
		t.Fatalf("the orchestrator's copy: %d", n)
	}
	fx.clk.Add(time.Hour)
	if fx.tick(); len(fx.inbox("product-owner")) != 1 {
		t.Fatal("asked twice in one dry spell")
	}
	fx.clk.Add(time.Hour)
	if r = fx.tick(); r.Refill != "reminded" || len(fx.inbox("product-owner")) != 1 || len(fx.inbox("orchestrator")) != 1 || !strings.Contains(fx.inbox("product-owner")[0].Subject, "Still dry") { // D235: it replaces the unread ask
		t.Fatalf("reminder: %q %d", r.Refill, len(fx.inbox("product-owner")))
	}
	fx.clk.Add(10 * time.Hour)
	if r = fx.tick(); r.Refill != "" || len(fx.inbox(mail.Human)) != 0 {
		t.Fatal("reminded twice, or the human told before escalate")
	}
	fx.clk.Add(12 * time.Hour)
	r = fx.tick()
	h := one(t, "human mail", fx.inbox(mail.Human))
	if r.Refill != "escalated" || !strings.Contains(h.Subject, "dry for") || !strings.Contains(h.Body, "product-owner") {
		t.Fatalf("escalation %q %+v", r.Refill, h)
	}
	pend := func() string {
		b, _ := os.ReadFile(filepath.Join(fx.w.Decide.StateDir, "pending.json"))
		return string(b)
	}
	if p := pend(); !strings.Contains(p, "board:dry") || !strings.Contains(p, "\"kind\": \"board\"") {
		t.Fatalf("no decision recorded: %s", p)
	}
	fx.clk.Add(48 * time.Hour)
	if r = fx.tick(); r.Refill != "" || len(fx.inbox(mail.Human)) != 1 {
		t.Fatal("told the human twice")
	}
	fx.setTasks(fx.task("T-6", task.New, "", 0), fx.task("T-7", task.New, "", 0))
	fx.tick()
	if p := pend(); strings.Contains(p, "board:dry") {
		t.Fatalf("decision kept after work arrived: %s", p)
	}
}

// RF2 (D205): work arriving ends the dry spell; the next one starts over and is asked again
// only after refill_after. Assigned, new and changes-requested tasks are builder work.
func TestRefillEndsAndStartsOver(t *testing.T) {
	fx := refillFixture(t)
	fx.setTasks(fx.task("T-1", task.InReview, "builder", time.Hour))
	fx.tick()
	fx.clk.Add(30 * time.Minute)
	fx.tick()
	if n := len(fx.inbox("product-owner")); n != 1 {
		t.Fatalf("first spell: %d mails", n)
	}
	fx.setTasks(fx.task("T-2", task.New, "", 0), fx.task("T-3", task.ChangesRequested, "builder", 0))
	fx.clk.Add(time.Minute)
	if r := fx.tick(); r.Refill != "" {
		t.Fatalf("not dry: %q", r.Refill)
	}
	fx.setTasks(fx.task("T-2", task.Assigned, "builder", 0))
	fx.clk.Add(time.Minute)
	fx.tick()
	fx.clk.Add(29 * time.Minute)
	if fx.tick(); len(fx.inbox("product-owner")) != 1 {
		t.Fatal("a new spell mailed before refill_after")
	}
	fx.clk.Add(time.Minute)
	if r := fx.tick(); r.Refill != "asked" || len(fx.inbox("product-owner")) != 1 { // D235: the unread one is replaced
		t.Fatalf("second spell: %q", r.Refill)
	}
}

// RF3 (D205): refill 0 is off; with nobody who accepts work, the managers are asked.
func TestRefillOffAndNoProductOwner(t *testing.T) {
	fx := refillFixture(t)
	fx.w.RefillMin = 0
	fx.setTasks()
	fx.tick()
	fx.clk.Add(time.Hour)
	if r := fx.tick(); r.Refill != "" || len(fx.inbox("product-owner")) != 0 {
		t.Fatalf("off: %q", r.Refill)
	}

	fx = setup(t, "[team]\norchestrator = 1\nbuilder = 1\n")
	fx.w.ReportTo = []string{"orchestrator"}
	fx.w.RefillMin = 1
	fx.setTasks()
	fx.tick()
	fx.clk.Add(30 * time.Minute)
	fx.tick()
	if m := one(t, "to the orchestrator", fx.inbox("orchestrator")); len(m.Cc) != 0 || !strings.Contains(m.Body, "0 open tasks") {
		t.Fatalf("mail %+v", m)
	}
}
