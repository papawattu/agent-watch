package watch

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agent-watch/internal/coxswain"
	"agent-watch/internal/decisions"
	"agent-watch/internal/mail"
	"agent-watch/internal/persona"
	"agent-watch/internal/task"
)

type cluster struct {
	loops []coxswain.Loop
	err   error
	lists int
}

func (c *cluster) list() ([]coxswain.Loop, error) {
	c.lists++
	if c.err != nil {
		return nil, c.err
	}
	return append([]coxswain.Loop{}, c.loops...), nil
}

func (c *cluster) set(name string, f func(l *coxswain.Loop)) {
	for i := range c.loops {
		if c.loops[i].Name == name {
			f(&c.loops[i])
			return
		}
	}
	l := coxswain.Loop{Name: name, Namespace: "samples", Phase: "Pending", Goal: "goal of " + name}
	f(&l)
	c.loops = append(c.loops, l)
}

func loopFixture(t *testing.T) (*fixture, *cluster) {
	fx := setup(t, "[team]\norchestrator = 1\n")
	raw, err := os.ReadFile("../coxswain/testdata/states.json")
	if err != nil {
		t.Fatal(err)
	}
	ls, err := coxswain.Decode(raw)
	if err != nil {
		t.Fatal(err)
	}
	c := &cluster{loops: ls}
	fx.w.Loops, fx.w.LoopAlerts = c.list, []string{"approval", "failed", "paused", "suspicious"}
	return fx, c
}

// W1 (D102, D103)
func TestLoopAlertsOnce(t *testing.T) {
	fx, c := loopFixture(t)
	fx.tick()
	if ms := human(fx, "loop "); len(ms) != 0 {
		t.Fatalf("the first pass mails nothing: %d", len(ms))
	}
	c.set("awaiting", func(l *coxswain.Loop) { l.PlanAttempt = 3 })
	fx.clk.t = fx.clk.t.Add(time.Minute)
	r := fx.tick()
	ms := human(fx, "loop awaiting")
	if len(ms) != 1 || !strings.Contains(ms[0].Subject, "awaiting approval") || !strings.Contains(ms[0].Body, "aw loop approve samples/awaiting") ||
		ms[0].Kind != "status" || len(r.LoopEvents) != 1 {
		t.Fatalf("re-plan: %d mails %+v, events %q", len(ms), ms, r.LoopEvents)
	}
	fx.clk.t = fx.clk.t.Add(time.Minute)
	fx.tick()
	fx.w = fx.newWatcher() // a restart
	fx.w.Loops, fx.w.LoopAlerts = c.list, []string{"approval"}
	fx.clk.t = fx.clk.t.Add(time.Minute)
	fx.tick()
	if ms := human(fx, "loop "); len(ms) != 1 {
		t.Fatalf("again after a pass and a restart: %d", len(ms))
	}
}

// W2
func TestLoopAlertKinds(t *testing.T) {
	fx, c := loopFixture(t)
	fx.tick()
	c.set("crashy", func(l *coxswain.Loop) { l.Phase, l.FailedReason = "Failed", "SandboxFailed" })
	c.set("held", func(l *coxswain.Loop) { l.Phase, l.PausedReason, l.Iteration = "Paused", "BudgetExceeded", 2 })
	fx.clk.t = fx.clk.t.Add(time.Minute)
	fx.tick()
	if ms := human(fx, "loop crashy"); len(ms) != 1 || !strings.Contains(ms[0].Body, "aw loop retry samples/crashy") {
		t.Fatalf("failed: %+v", ms)
	}
	if ms := human(fx, "loop held"); len(ms) != 1 || !strings.Contains(ms[0].Body, "BudgetExceeded") {
		t.Fatalf("paused: %+v", ms)
	}
	// A deleted Loop is forgotten, so one recreated under its name alerts again.
	var kept []coxswain.Loop
	for _, l := range c.loops {
		if l.Name != "crashy" {
			kept = append(kept, l)
		}
	}
	c.loops = kept
	fx.clk.t = fx.clk.t.Add(time.Minute)
	fx.tick()
	c.set("crashy", func(l *coxswain.Loop) { l.Phase, l.FailedReason = "Failed", "SandboxFailed" })
	fx.clk.t = fx.clk.t.Add(time.Minute)
	fx.tick()
	if ms := human(fx, "loop crashy"); len(ms) != 2 {
		t.Fatalf("recreated: %d mails", len(ms))
	}
	fx.w.LoopAlerts = []string{"approval"}
	c.set("quiet", func(l *coxswain.Loop) { l.Phase, l.FailedReason = "Failed", "VerifyInfraFailed" })
	fx.clk.t = fx.clk.t.Add(time.Minute)
	fx.tick()
	if ms := human(fx, "loop quiet"); len(ms) != 0 {
		t.Fatal("failed isn't an alert kind any more")
	}
	fx.w.LoopAlerts = []string{"approval", "failed"}
	fx.clk.t = fx.clk.t.Add(time.Minute)
	fx.tick()
	if ms := human(fx, "loop quiet"); len(ms) != 0 {
		t.Fatal("an event seen while its kind was off isn't mailed later")
	}
}

// W3: an outage is reported once and mails nothing.
func TestLoopOutage(t *testing.T) {
	fx, c := loopFixture(t)
	c.err = errors.New("connection refused")
	r := fx.tick()
	if !strings.Contains(r.LoopsDown, "connection refused") {
		t.Fatalf("first: %q", r.LoopsDown)
	}
	fx.clk.t = fx.clk.t.Add(time.Minute)
	if r := fx.tick(); r.LoopsDown != "" {
		t.Fatalf("reported twice: %q", r.LoopsDown)
	}
	c.err = nil
	fx.clk.t = fx.clk.t.Add(time.Minute)
	fx.tick()
	c.err = errors.New("timeout")
	fx.clk.t = fx.clk.t.Add(time.Minute)
	if r := fx.tick(); !strings.Contains(r.LoopsDown, "timeout") {
		t.Fatalf("a new outage: %q", r.LoopsDown)
	}
	if ms := human(fx, "loop"); len(ms) != 0 {
		t.Fatalf("an outage mails nothing: %d", len(ms))
	}
}

// W4 (D104)
func TestLoopSubject(t *testing.T) {
	fx, c := loopFixture(t)
	fx.tick()
	c.set(strings.Repeat("n", 50), func(l *coxswain.Loop) {
		l.Phase, l.FailedReason = "Failed", "Bad\x1b[31m\nreason"+strings.Repeat("x", 200)
	})
	fx.clk.t = fx.clk.t.Add(time.Minute)
	fx.tick()
	ms := human(fx, "loop n")
	if len(ms) != 1 {
		t.Fatalf("%d mails", len(ms))
	}
	if s := ms[0].Subject; len([]rune(s)) > 60 || strings.ContainsAny(s, "\x1b\n") {
		t.Fatalf("subject %q", s)
	}
}

// W5
func TestLoopPoll(t *testing.T) {
	fx, c := loopFixture(t)
	fx.w.LoopPoll = 15 * time.Second
	fx.tick()
	fx.clk.t = fx.clk.t.Add(5 * time.Second)
	fx.tick()
	if c.lists != 1 {
		t.Fatalf("listed %d times within a poll", c.lists)
	}
	fx.clk.t = fx.clk.t.Add(15 * time.Second)
	fx.tick()
	if c.lists != 2 {
		t.Fatalf("listed %d times after it", c.lists)
	}
}

// R5 (cycle 24, D106): the watcher leaves remote agents alone.
func TestWatcherSkipsRemote(t *testing.T) {
	fx := setup(t, "[team]\norchestrator = 1\n[[agent]]\nname = \"cox-builder-1\"\npersona = \"builder\"\nruntime = \"coxswain\"\n"+
		"[coxswain]\ncontext = \"kc\"\nrepo = \"http://gitea/x.git\"\ngit_remote = \"cox\"\nnamespaces = [\"aw\"]\n")
	fx.spawn("orchestrator")
	fx.mail("orchestrator", "cox-builder-1", "hello")
	fx.ready("orchestrator")
	fx.clk.t = fx.clk.t.Add(10 * time.Minute)
	r := fx.tick()
	if len(fx.sent("cox-builder-1")) != 0 || r.Nudged["cox-builder-1"] != 0 || r.Kicked["cox-builder-1"] != "" {
		t.Fatalf("the remote agent was touched: %+v sent %q", r, fx.sent("cox-builder-1"))
	}
	for _, a := range r.Orphans {
		if a == "cox-builder-1" {
			t.Fatal("remote reported as an orphan")
		}
	}
}

// D111: dispatch problems mail the human once each; dispatches are reported.
func TestRemoteDispatchReport(t *testing.T) {
	fx, _ := loopFixture(t)
	problems := map[string]string{"T-1": "no Loop template .aw/loops/builder.yaml"}
	var dispatched []string
	var moved []string
	var deleted, redelivered, branches, resumed, retried []string
	fx.w.Remote = func([]coxswain.Loop) RemoteResult {
		return RemoteResult{Dispatched: dispatched, Moved: moved, Deleted: deleted, Redelivered: redelivered, Branches: branches, Resumed: resumed,
			Retried: retried, Problems: problems}
	}
	fx.tick()
	if ms := human(fx, "T-1"); len(ms) != 1 || !strings.Contains(ms[0].Body, "no Loop template") {
		t.Fatalf("problem mail: %+v", ms)
	}
	fx.clk.t = fx.clk.t.Add(time.Minute)
	fx.tick()
	if ms := human(fx, "T-1"); len(ms) != 1 {
		t.Fatalf("mailed again: %d", len(ms))
	}
	problems, dispatched, moved = map[string]string{}, []string{"T-1 cox-builder-1-t-1-1"}, []string{"T-2 review-request"}
	deleted, redelivered = []string{"cox-builder-1-t-1-1"}, []string{"T-3 cox-builder-1-t-3-1"}
	branches, resumed = []string{"aw/cox-builder-1/T-1-base"}, []string{"T-4 cox-builder-1-t-4-1"}
	retried = []string{"T-5 cox-builder-1-t-5-1 SandboxFailed"} // D150
	fx.clk.t = fx.clk.t.Add(time.Minute)
	if r := fx.tick(); strings.Join(r.Dispatched, ",") != "T-1 cox-builder-1-t-1-1" || strings.Join(r.RemoteMoved, ",") != "T-2 review-request" ||
		strings.Join(r.LoopsDeleted, ",") != "cox-builder-1-t-1-1" || strings.Join(r.Redelivered, ",") != "T-3 cox-builder-1-t-3-1" ||
		strings.Join(r.BranchesDeleted, ",") != "aw/cox-builder-1/T-1-base" || strings.Join(r.Resumed, ",") != "T-4 cox-builder-1-t-4-1" ||
		strings.Join(r.Retried, ",") != "T-5 cox-builder-1-t-5-1 SandboxFailed" {
		t.Fatalf("dispatched: %+v %+v %+v %+v %+v", r.Dispatched, r.RemoteMoved, r.LoopsDeleted, r.Redelivered, r.Retried)
	}
	redelivered, branches, resumed, retried = nil, nil, nil, nil
	// D126: an old Loop that can't be deleted is reported as that, not as a dispatch.
	deleted, problems = nil, map[string]string{"loop cox-builder-1-t-1-1": "forbidden"}
	fx.clk.t = fx.clk.t.Add(time.Minute)
	fx.tick()
	if ms := human(fx, "couldn't delete old Loop cox-builder-1-t-1-1"); len(ms) != 1 || !strings.Contains(ms[0].Body, "forbidden") || !strings.Contains(ms[0].Body, "couldn't delete the old Loop") {
		t.Fatalf("delete problem mail: %+v", ms)
	}
	problems = map[string]string{"branches": "git push: denied"}
	fx.clk.t = fx.clk.t.Add(time.Minute)
	fx.tick()
	if ms := human(fx, "couldn't clean up finished tasks' branches"); len(ms) != 1 || !strings.Contains(ms[0].Body, "git push: denied") ||
		!strings.Contains(ms[0].Body, "couldn't list or delete") {
		t.Fatalf("branches problem mail: %+v", ms)
	}
	problems = map[string]string{"restarts": "pods is forbidden"}
	fx.clk.t = fx.clk.t.Add(time.Minute)
	fx.tick()
	if ms := human(fx, "couldn't read remote agents' restarts"); len(ms) != 1 || !strings.Contains(ms[0].Body, "pods is forbidden") ||
		!strings.Contains(ms[0].Body, "crash-looping") {
		t.Fatalf("restarts problem mail: %+v", ms)
	}
	problems = map[string]string{"T-1": "no Loop template .aw/loops/builder.yaml"}
	fx.clk.t = fx.clk.t.Add(time.Minute)
	fx.tick()
	if ms := human(fx, "T-1"); len(ms) != 2 {
		t.Fatalf("a problem that went away and came back is new: %d", len(ms))
	}
}

// D144 (as it was before D156): with fold_mail off, a remote agent's unread mail gets one reply
// and is then marked read, so it is answered once. Mail its work takes in (task, changes-requested,
// approved, merged, and review-request since D179) is left alone.
func TestRemoteMailBounced(t *testing.T) {
	fx := setup(t, "[team]\norchestrator = 1\n[[agent]]\nname = \"cox-builder-1\"\npersona = \"builder\"\nruntime = \"coxswain\"\n"+
		"[coxswain]\ncontext = \"kc\"\nrepo = \"http://gitea/x.git\"\ngit_remote = \"cox\"\nnamespaces = [\"aw\"]\n")
	fx.foldMail(false) // D144 as it was
	fx.spawn("orchestrator")
	fx.ready("orchestrator")
	send := func(kind, subject string) {
		if _, err := fx.store.Send(&mail.Message{From: "orchestrator", To: []string{"cox-builder-1"}, Kind: kind, Task: "T-64",
			Subject: subject, Body: "b\n"}); err != nil {
			t.Fatal(err)
		}
		fx.clk.Add(time.Millisecond)
	}
	send("question", "T-64: still waiting on the AC2 sweep?")
	send("", "close the old drafts")
	send("task", "T-64: Docs drift")
	send("changes-requested", "T-64 review: CHANGES")
	send("approved", "T-64 OK")
	send("merged", "T-64 merged into main")
	send("review-request", "Review T-64") // D179: a remote reviewer reviews it in a Loop
	r := fx.tick()
	fx.tick()
	if len(r.Bounced) != 2 {
		t.Fatalf("want the question and the plain message bounced, got %v", r.Bounced)
	}
	var replies []*mail.Message
	for _, m := range fx.inbox("orchestrator") {
		if m.From == mail.Watcher {
			replies = append(replies, m)
		}
	}
	if len(replies) != 2 {
		t.Fatalf("want one reply per bounced message, got %d", len(replies))
	}
	for _, m := range replies {
		if m.InReplyTo == "" || m.Task != "T-64" || !strings.HasPrefix(m.Subject, "Re: ") ||
			!strings.Contains(m.Body, "cox-builder-1 is a remote agent") || !strings.Contains(m.Body, "won't see this message") {
			t.Fatalf("reply: %+v", m)
		}
	}
	unread, err := fx.store.List("cox-builder-1", true)
	if err != nil {
		t.Fatal(err)
	}
	var kinds []string
	for _, e := range unread {
		kinds = append(kinds, e.Message.Kind)
	}
	if strings.Join(kinds, ",") != "task,changes-requested,approved,merged,review-request" {
		t.Fatalf("the mail its work takes in stays unread, got %v", kinds)
	}
	if len(fx.sent("cox-builder-1")) != 0 {
		t.Fatalf("nothing is typed for a remote agent, got %q", fx.sent("cox-builder-1"))
	}
}

// D156: with fold_mail on (the default), a remote agent's unread message is not read: the watcher
// replies once with the queued wording and flags it Replied, and leaves it unread to fold into the
// agent's next Loop. The same message gets only one reply over any number of passes.
func TestBounceQueued(t *testing.T) {
	fx := setup(t, "[team]\norchestrator = 1\n[[agent]]\nname = \"cox-builder-1\"\npersona = \"builder\"\nruntime = \"coxswain\"\n"+
		"[coxswain]\ncontext = \"kc\"\nrepo = \"http://gitea/x.git\"\ngit_remote = \"cox\"\nnamespaces = [\"aw\"]\n")
	fx.spawn("orchestrator")
	fx.ready("orchestrator")
	_, err := fx.store.Send(&mail.Message{From: "orchestrator", To: []string{"cox-builder-1"}, Kind: "question", Task: "T-64",
		Subject: "T-64: still waiting on the AC2 sweep?", Body: "b\n"})
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ { // one reply over several passes
		fx.clk.Add(time.Second)
		fx.tick()
	}
	var replies []*mail.Message
	for _, m := range fx.inbox("orchestrator") {
		if m.From == mail.Watcher {
			replies = append(replies, m)
		}
	}
	if len(replies) != 1 {
		t.Fatalf("one queued reply over 3 passes, got %d", len(replies))
	}
	if m := replies[0]; m.InReplyTo == "" || m.Task != "T-64" || !strings.HasPrefix(m.Subject, "Re: ") ||
		!strings.Contains(m.Body, "cox-builder-1 is a remote agent") || !strings.Contains(m.Body, "queued") {
		t.Fatalf("reply: %+v", m)
	}
	// The message is flagged Replied and left unread, so it can fold into the next Loop.
	unread, err := fx.store.List("cox-builder-1", true)
	if err != nil {
		t.Fatal(err)
	}
	if len(unread) != 1 || unread[0].Message.Kind != "question" || !unread[0].Replied {
		t.Fatalf("the queued message stays unread and Replied, got %+v", unread)
	}
	// A new message gets its own queued reply too.
	if _, err := fx.store.Send(&mail.Message{From: "orchestrator", To: []string{"cox-builder-1"}, Kind: "question", Task: "T-64",
		Subject: "T-64: and this one?", Body: "b\n"}); err != nil {
		t.Fatal(err)
	}
	fx.clk.Add(time.Second)
	fx.tick()
	var replies2 []*mail.Message
	for _, m := range fx.inbox("orchestrator") {
		if m.From == mail.Watcher {
			replies2 = append(replies2, m)
		}
	}
	if len(replies2) != 2 {
		t.Fatalf("the new message gets its own reply, got %d", len(replies2))
	}
	if len(fx.sent("cox-builder-1")) != 0 {
		t.Fatalf("nothing is typed for a remote agent, got %q", fx.sent("cox-builder-1"))
	}
	// The watcher's own mail is never answered and is read in both modes (D144); it is not
	// queued and not flagged Replied.
	if _, err := fx.store.Send(&mail.Message{From: mail.Watcher, To: []string{"cox-builder-1"}, Kind: "status", Task: "T-64",
		Subject: "T-64: from the watcher", Body: "b\n"}); err != nil {
		t.Fatal(err)
	}
	repliesBefore := len(fx.inbox("orchestrator")) // nothing else lands on the orchestrator
	fx.clk.Add(time.Second)
	fx.tick()
	if got := len(fx.inbox("orchestrator")); got != repliesBefore {
		t.Fatalf("a watcher message gets no reply, orchestrator inbox %d -> %d", repliesBefore, got)
	}
	// The watcher's own mail is read (not left unread or flagged Replied) in fold mode too.
	unread2, err := fx.store.List("cox-builder-1", true)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range unread2 {
		if e.Message.From == mail.Watcher {
			t.Fatalf("a watcher message is read in both modes, got it unread: %+v", e.Message)
		}
	}
}

// D146: a plan waiting for approval is mailed to the human and to each local agent whose persona
// has loop.approve; not to one without it, and not to a remote one (it reads no mail). Other Loop
// events still go to the human only.
func TestApprovalMailToPlanDeciders(t *testing.T) {
	fx := setup(t, "[team]\norchestrator = 1\nreviewer = 1\n[[agent]]\nname = \"cox-builder-1\"\npersona = \"builder\"\nruntime = \"coxswain\"\n"+
		"[coxswain]\ncontext = \"kc\"\nrepo = \"http://gitea/x.git\"\ngit_remote = \"cox\"\nnamespaces = [\"aw\"]\n")
	for _, a := range fx.w.Manager.Config.Agents {
		if a.Name == "orchestrator" || a.Name == "cox-builder-1" {
			a.Persona.Capabilities = append(a.Persona.Capabilities, persona.LoopApprove)
		}
	}
	c := &cluster{}
	c.set("plan", func(l *coxswain.Loop) { l.Phase = "Implementing" })
	fx.w.Loops, fx.w.LoopAlerts = c.list, []string{"approval", "failed"}
	fx.tick()
	c.set("plan", func(l *coxswain.Loop) { l.Phase = "AwaitingApproval"; l.PlanAttempt = 1 })
	c.set("broke", func(l *coxswain.Loop) { l.Phase = "Failed"; l.FailedReason = "Stalled" })
	fx.clk.t = fx.clk.t.Add(time.Minute)
	fx.tick()
	got := func(box, subject string) int {
		es, err := fx.store.List(box, false)
		if err != nil {
			t.Fatal(err)
		}
		n := 0
		for _, e := range es {
			if strings.Contains(e.Message.Subject, subject) {
				n++
			}
		}
		return n
	}
	for box, want := range map[string]int{"human": 1, "orchestrator": 1, "reviewer": 0, "cox-builder-1": 0} {
		if n := got(box, "loop plan: awaiting approval"); n != want {
			t.Errorf("%s got %d approval mails, want %d", box, n, want)
		}
	}
	if got("human", "loop broke: failed") != 1 || got("orchestrator", "loop broke: failed") != 0 {
		t.Errorf("a failure goes to the human only")
	}
}

// D150: the human's alert for a failed Loop names its class; for an aw agent's infra failure it
// says aw retries it, not to run aw loop retry.
func TestLoopEventsFailed(t *testing.T) {
	body := func(l coxswain.Loop) string {
		for _, e := range loopEvents(l) {
			if e.kind == "failed" {
				return e.body
			}
		}
		return ""
	}
	mine := coxswain.Loop{Name: "x", Namespace: "ns", Phase: "Failed", FailedReason: "SandboxFailed"}
	if b := body(mine); !strings.Contains(b, "aw loop retry ns/x") || !strings.Contains(b, "infra") {
		t.Errorf("the human's own Loop:\n%s", b)
	}
	agents := mine
	agents.Labels = map[string]string{coxswain.AgentLabel: "cox-builder-1"}
	if b := body(agents); strings.Contains(b, "aw loop retry") || !strings.Contains(b, "aw retries it once by itself") {
		t.Errorf("an agent's Loop:\n%s", b)
	}
	agents.FailedReason = "BudgetExceeded"
	if b := body(agents); !strings.Contains(b, "budget") || !strings.Contains(b, coxswain.Classify("BudgetExceeded").Hint) || strings.Contains(b, "retries it") {
		t.Errorf("a budget failure:\n%s", b)
	}
}

// D159: a task waiting for a cluster slot is reported when it starts waiting or its reason
// changes, not on every pass, and it mails nobody. A failed count of the cluster's Loops is
// mailed to the human once, as that.
func TestRemoteWaitingReport(t *testing.T) {
	fx, _ := loopFixture(t)
	waiting := map[string]string{"T-1": "1/1 Loops active"}
	problems := map[string]string{}
	fx.w.Remote = func([]coxswain.Loop) RemoteResult { return RemoteResult{Waiting: waiting, Problems: problems} }
	if r := fx.tick(); r.Waiting["T-1"] != "1/1 Loops active" {
		t.Fatalf("first pass: %+v", r.Waiting)
	}
	fx.clk.t = fx.clk.t.Add(time.Minute)
	if r := fx.tick(); len(r.Waiting) != 0 {
		t.Fatalf("the same reason is reported once: %+v", r.Waiting)
	}
	waiting = map[string]string{"T-1": "2/2 Loops active", "T-2": "2/2 Loops active"}
	fx.clk.t = fx.clk.t.Add(time.Minute)
	if r := fx.tick(); len(r.Waiting) != 2 {
		t.Fatalf("a changed reason and a new task are reported: %+v", r.Waiting)
	}
	if ms := human(fx, "T-1"); len(ms) != 0 {
		t.Fatalf("waiting mails nobody: %+v", ms)
	}
	waiting, problems = map[string]string{}, map[string]string{"cluster": "loops is forbidden"}
	fx.clk.t = fx.clk.t.Add(time.Minute)
	fx.tick()
	fx.clk.t = fx.clk.t.Add(10 * time.Minute) // D267: mailed once it has lasted
	fx.tick()
	if ms := human(fx, "couldn't count the cluster's Loops"); len(ms) != 1 || !strings.Contains(ms[0].Body, "loops is forbidden") ||
		!strings.Contains(ms[0].Body, "max_active") {
		t.Fatalf("cluster problem mail: %+v", ms)
	}
	problems = map[string]string{"budget": "today's Loop tokens reached tokens_per_day (50.0M)"} // D166
	fx.clk.t = fx.clk.t.Add(time.Minute)
	fx.tick()
	if ms := human(fx, "no Loop starts: budget"); len(ms) != 1 || !strings.Contains(ms[0].Body, "50.0M") {
		t.Fatalf("budget problem mail: %+v", ms)
	}
	problems = map[string]string{"merge T-4": "T-4's branch touches .github/x.yml (protected: .github/**)"} // D174
	fx.clk.t = fx.clk.t.Add(time.Minute)
	fx.tick()
	if ms := human(fx, "T-4 not merged automatically"); len(ms) != 1 || ms[0].Task != "T-4" || !strings.Contains(ms[0].Body, ".github") {
		t.Fatalf("merge problem mail: %+v", ms)
	}
	waiting, problems = map[string]string{"T-1": "2/2 Loops active"}, map[string]string{}
	fx.clk.t = fx.clk.t.Add(time.Minute)
	if r := fx.tick(); r.Waiting["T-1"] == "" {
		t.Fatalf("waiting again after it stopped is new: %+v", r.Waiting)
	}
}

// D167: Waiting reads the latest wait reasons from the state file, for aw queue and :queue. A
// missing state file means no reasons.
func TestWaitingFromStateFile(t *testing.T) {
	fx, _ := loopFixture(t)
	if got, err := Waiting(fx.w.StateFile + ".missing"); err != nil || len(got) != 0 {
		t.Fatalf("missing file: %+v %v", got, err)
	}
	waiting := map[string]string{"T-1": "1/1 Loops active", "T-2": "qwen-gpus is full (2 of 2 slots busy, 1 by Loops)"}
	fx.w.Remote = func([]coxswain.Loop) RemoteResult {
		return RemoteResult{Waiting: waiting, Problems: map[string]string{}}
	}
	fx.tick()
	got, err := Waiting(fx.w.StateFile)
	if err != nil || len(got) != 2 || got["T-1"] != waiting["T-1"] || got["T-2"] != waiting["T-2"] {
		t.Fatalf("waiting: %+v %v", got, err)
	}
	waiting = map[string]string{}
	fx.clk.t = fx.clk.t.Add(time.Minute)
	fx.tick()
	if got, err = Waiting(fx.w.StateFile); err != nil || len(got) != 0 {
		t.Fatalf("after the wait: %+v %v", got, err)
	}
	os.WriteFile(fx.w.StateFile, []byte("{"), 0o644)
	if _, err = Waiting(fx.w.StateFile); err == nil {
		t.Fatal("a damaged state file is an error")
	}
}

// D170 (auto-loops A3): with approve = orchestrator, a plan that passes aw's rules goes to the
// plan deciders only, and to the human once approve_wait passes with no decision. One a rule
// stops goes to the human only, naming the rule. A plan that can't be read yet is tried again.
func TestAutoApproveRouting(t *testing.T) {
	fx := setup(t, "[team]\norchestrator = 1\n[auto]\napprove = \"orchestrator\"\n")
	for _, a := range fx.w.Manager.Config.Agents {
		if a.Name == "orchestrator" {
			a.Persona.Capabilities = append(a.Persona.Capabilities, persona.LoopApprove)
		}
	}
	c := &cluster{}
	c.set("good", func(l *coxswain.Loop) { l.Phase = "Implementing" })
	c.set("bad", func(l *coxswain.Loop) { l.Phase = "Implementing" })
	fx.w.Loops, fx.w.LoopAlerts = c.list, []string{"approval"}
	fx.w.Approve, fx.w.ApproveWait = "orchestrator", 30*time.Minute
	stops := t.TempDir()
	fx.w.Decide = &decisions.Sources{StateDir: stops}
	peekErr := errors.New("plan peek pod did not run (phase=Pending)")
	fx.w.CheckPlan = func(l coxswain.Loop) (string, string, error) {
		if peekErr != nil {
			return "", "", peekErr
		}
		if l.Name == "bad" {
			return "the plan is 9000 bytes, over max_plan_bytes (8192)", "", nil
		}
		return "", `It mentions protected path ".github/workflows/ci.yml"`, nil
	}
	count := func(box, subject string) int {
		n := 0
		for _, m := range fx.inbox(box) {
			if strings.Contains(m.Subject, subject) {
				n++
			}
		}
		return n
	}
	fx.tick()
	c.set("good", func(l *coxswain.Loop) { l.Phase = "AwaitingApproval"; l.PlanAttempt = 1 })
	c.set("bad", func(l *coxswain.Loop) { l.Phase = "AwaitingApproval"; l.PlanAttempt = 1 })
	fx.clk.t = fx.clk.t.Add(time.Minute)
	fx.tick()
	if n := count("human", "loop ") + count("orchestrator", "loop "); n != 0 {
		t.Fatalf("an unreadable plan mails nobody yet: %d", n)
	}
	peekErr = nil
	fx.clk.t = fx.clk.t.Add(time.Minute)
	fx.tick()
	if count("orchestrator", "loop good: awaiting approval") != 1 || count("human", "loop good") != 0 {
		t.Fatalf("a clean plan goes to the orchestrator only: orch %d, human %d", count("orchestrator", "loop good"), count("human", "loop good"))
	}
	if count("orchestrator", "loop bad") != 0 || count("human", "loop bad: plan stopped by a rule") != 1 {
		t.Fatalf("a stopped plan goes to the human only")
	}
	if ms := human(fx, "loop bad"); !strings.Contains(ms[0].Body, "max_plan_bytes") {
		t.Fatalf("names the rule: %s", ms[0].Body)
	}
	// D198: the stopped plan is a decision for the summary, with both commands; the clean one isn't.
	noGit := func(...string) (string, error) { return "", errors.New("no git") }
	l, err := decisions.Sources{StateDir: stops, Git: noGit}.Current(fx.clk.t)
	if err != nil || len(l.Decisions) != 1 {
		t.Fatalf("decisions: %v %+v", err, l)
	}
	if d := l.Decisions[0]; d.Kind != decisions.Plan || !strings.HasSuffix(d.Key, "/bad") || !strings.Contains(d.Text, "max_plan_bytes") ||
		!strings.Contains(d.Command, "aw loop approve "+strings.TrimPrefix(d.Key, "plan:")) || !strings.Contains(d.Command, "aw loop reject ") {
		t.Fatalf("the stopped plan: %+v", d)
	}
	if ms := fx.inbox("orchestrator"); len(ms) == 0 || !strings.Contains(ms[len(ms)-1].Body, `".github/workflows/ci.yml"`) {
		t.Fatalf("the orchestrator is told what the plan mentions (D197)")
	}
	fx.clk.t = fx.clk.t.Add(29 * time.Minute)
	fx.tick()
	if count("human", "loop good") != 0 {
		t.Fatal("handed to the human early")
	}
	fx.clk.t = fx.clk.t.Add(2 * time.Minute)
	fx.tick()
	fx.clk.t = fx.clk.t.Add(time.Minute)
	fx.tick()
	if ms := human(fx, "loop good: orchestrator hasn't decided"); len(ms) != 1 || !strings.Contains(ms[0].Body, "aw loop approve") {
		t.Fatalf("after approve_wait, once, to the human: %+v", ms)
	}
	// A new plan attempt starts again with the orchestrator.
	c.set("good", func(l *coxswain.Loop) { l.PlanAttempt = 2 })
	fx.clk.t = fx.clk.t.Add(time.Minute)
	fx.tick()
	if count("orchestrator", "loop good: awaiting approval") != 2 {
		t.Fatal("a re-plan goes to the orchestrator again")
	}
}

// D176 (auto-loops A5): [auto] after_accept runs once per batch of newly accepted tasks, never
// for tasks accepted before the watcher first looked, and not while one of the project's Loops
// is running. A failure is mailed to the human once.
func TestAfterAccept(t *testing.T) {
	fx, c := loopFixture(t)
	c.loops = nil
	var tasks []*task.Task
	fx.w.Tasks = func() ([]*task.Task, error) { return tasks, nil }
	var runs int
	var fail error
	fx.w.AfterAccept = func() (string, error) { runs++; return "installed", fail }
	tasks = []*task.Task{{ID: "T-1", State: task.Accepted}}
	fx.tick()
	if runs != 0 {
		t.Fatal("ran for a task accepted before the watcher looked")
	}
	tasks = append(tasks, &task.Task{ID: "T-2", State: task.Accepted}, &task.Task{ID: "T-3", State: task.Accepted})
	c.set("busy", func(l *coxswain.Loop) { l.Phase = "Implementing" })
	fx.clk.t = fx.clk.t.Add(time.Minute)
	if r := fx.tick(); runs != 0 || !strings.Contains(r.AfterAccept, "Loop") {
		t.Fatalf("ran while a Loop is running: %d %q", runs, r.AfterAccept)
	}
	c.set("busy", func(l *coxswain.Loop) { l.Phase = "Succeeded" })
	fx.clk.t = fx.clk.t.Add(time.Minute)
	if r := fx.tick(); runs != 1 || !strings.Contains(r.AfterAccept, "T-2 T-3") {
		t.Fatalf("one run for the batch: %d %q", runs, r.AfterAccept)
	}
	fx.clk.t = fx.clk.t.Add(time.Minute)
	if fx.tick(); runs != 1 {
		t.Fatal("ran again")
	}
	fail = errors.New("exit status 2")
	tasks = append(tasks, &task.Task{ID: "T-4", State: task.Accepted})
	fx.clk.t = fx.clk.t.Add(time.Minute)
	fx.tick()
	if ms := human(fx, "after_accept failed"); runs != 2 || len(ms) != 1 || !strings.Contains(ms[0].Body, "installed") {
		t.Fatalf("failure: %d %+v", runs, ms)
	}
}

// D177 (auto-loops A7), D198 (scheduled-jobs S6): the daily summary replaces the digest. Loop
// event mail goes to the orchestrator in auto mode, not the human. At summary_at (08:00 local)
// The human, and only the human, gets the decisions only they can make with their commands and
// ages, then what's blocked and the Loop work since the last summary. A missed time sends one
// summary, not one per day missed; a watcher upgraded from the digest sends its first at once.
func TestSummary(t *testing.T) {
	fx, c := loopFixture(t)
	c.loops = nil
	fx.clk.t = time.Date(2026, 12, 3, 9, 0, 0, 0, time.Local)
	fx.w.Summary = true // SummaryAt "" = 08:00
	fx.w.LoopMailTo = []string{"orchestrator"}
	var tokensDay time.Time
	fx.w.DayTokens = func(day time.Time) (int64, error) { tokensDay = day; return 1_500_000, nil }
	var tasks []*task.Task
	fx.w.Tasks = func() ([]*task.Task, error) { return tasks, nil }
	ahead := "2\n"
	fx.w.Decide = &decisions.Sources{StateDir: filepath.Join(fx.m.Home, "state"), Branch: "main",
		Git: func(args ...string) (string, error) {
			switch strings.Join(args, " ") {
			case "rev-parse --abbrev-ref --symbolic-full-name main@{upstream}":
				return "origin/main\n", nil
			case "rev-list --count origin/main..main":
				return ahead, nil
			case "log --format=%s origin/main..main":
				return "Merge T-2: Thing (aw/t-2)\n", nil
			}
			return "", errors.New("unexpected git")
		}}
	moves := []RemoteResult{
		{Dispatched: []string{"T-1 cox-t-1-1"}},
		{Moved: []string{"T-1 review-request", "T-2 merged abc123", "T-3 reverted, T-9 filed"}},
	}
	fx.w.Remote = func([]coxswain.Loop) RemoteResult {
		if len(moves) == 0 {
			return RemoteResult{}
		}
		m := moves[0]
		moves = moves[1:]
		return m
	}
	fx.tick()
	c.set("l1", func(l *coxswain.Loop) { l.Phase = "Implementing" })
	fx.clk.Add(time.Minute)
	fx.tick()
	c.set("l1", func(l *coxswain.Loop) {
		l.Phase, l.FailedReason, l.FailedMessage, l.FailedAt = "Failed", "Error", "boom", fx.clk.t
	})
	fx.clk.Add(time.Minute)
	fx.tick()
	if n := len(inbox(fx, "orchestrator", "loop l1")); n != 1 {
		t.Fatalf("the orchestrator got %d Loop event mails", n)
	}
	// Midnight passes: no mail yet (the digest went then); 07:59 neither.
	tasks = []*task.Task{{ID: "T-3", Title: "Thing", State: task.Blocked, Updated: time.Date(2026, 12, 3, 6, 0, 0, 0, time.Local)}}
	fx.clk.t = time.Date(2026, 12, 4, 0, 30, 0, 0, time.Local)
	fx.tick()
	fx.clk.t = time.Date(2026, 12, 4, 7, 59, 0, 0, time.Local)
	fx.tick()
	if ms := human(fx, "summary"); len(ms) != 0 {
		t.Fatalf("a summary before 08:00: %s", ms[0].Body)
	}
	fx.clk.t = time.Date(2026, 12, 4, 8, 0, 0, 0, time.Local)
	fx.tick()
	ms := human(fx, "summary")
	if len(ms) != 1 || ms[0].Subject != "summary 2026-12-04" {
		t.Fatalf("summaries: %d", len(ms))
	}
	body := ms[0].Body
	t.Logf("summary:\n%s", body)
	for _, want := range []string{"Needs you (1):\n", "push", "new", "main is 2 commits ahead of origin/main (T-2 merged)", "git push origin main",
		"Blocked (1): T-3 Thing (26h)", "Done since 2026-12-03 09:00:", "1 dispatched (T-1)", "1 to review (T-1)", "1 merged (T-2)",
		"1 reverted (T-3 reverted, T-9 filed)", "1 failed (l1)", "Loop tokens 2026-12-03: 1.5M"} {
		if !strings.Contains(body, want) {
			t.Errorf("summary lacks %q:\n%s", want, body)
		}
	}
	if !strings.HasPrefix(body, "Needs you") {
		t.Errorf("the decisions come first:\n%s", body)
	}
	if tokensDay.Format("2006-01-02") != "2026-12-03" {
		t.Errorf("tokens of %s, want yesterday's", tokensDay)
	}
	if n := len(inbox(fx, "orchestrator", "summary")); n != 0 {
		t.Fatalf("the managers get no copy: %d", n)
	}
	fx.clk.Add(time.Hour)
	fx.tick()
	if n := len(human(fx, "summary")); n != 1 {
		t.Fatalf("one summary a day: %d", n)
	}
	// A quiet day: still a summary, and the open push shows its age, not as new.
	tasks = nil
	fx.clk.t = time.Date(2026, 12, 5, 8, 0, 30, 0, time.Local)
	fx.tick()
	ms = human(fx, "summary")
	if len(ms) != 2 || !strings.Contains(ms[1].Body, "no Loop work") || !strings.Contains(ms[1].Body, "push  24h") || strings.Contains(ms[1].Body, "Blocked") {
		t.Fatalf("a quiet day's summary (%d):\n%s", len(ms), ms[len(ms)-1].Body)
	}
	// Down from 07:00 on the 6th until 11:00 on the 9th: one summary when it's back.
	fx.clk.t = time.Date(2026, 12, 9, 11, 0, 0, 0, time.Local)
	ahead = "0\n"
	fx.tick()
	fx.clk.Add(time.Minute)
	fx.tick()
	ms = human(fx, "summary")
	if len(ms) != 3 || !strings.Contains(ms[2].Body, "Needs you: nothing.") {
		t.Fatalf("after missing three: %d\n%s", len(ms), ms[len(ms)-1].Body)
	}
}

// D198: a watcher state from the digest (a day log, no summary yet) counts from that day's start,
// so the first summary isn't a day late.
func TestSummaryFromDigestState(t *testing.T) {
	fx := setup(t, "[team]\norchestrator = 1\n")
	fx.clk.t = time.Date(2026, 12, 4, 9, 0, 0, 0, time.Local)
	fx.w.Summary = true
	os.MkdirAll(filepath.Dir(fx.w.StateFile), 0o755)
	os.WriteFile(fx.w.StateFile, []byte(`{"agents":{},"day":{"date":"2026-12-04","Merged":["T-5"]}}`), 0o644)
	fx.tick()
	if ms := human(fx, "summary"); len(ms) != 1 || !strings.Contains(ms[0].Body, "1 merged (T-5)") || !strings.Contains(ms[0].Body, "Done since 2026-12-04 00:00") {
		t.Fatalf("first summary after the upgrade: %+v", ms)
	}
	// With no state at all, the first summary waits for 08:00.
	fx2 := setup(t, "[team]\norchestrator = 1\n")
	fx2.clk.t = time.Date(2026, 12, 4, 9, 0, 0, 0, time.Local)
	fx2.w.Summary = true
	fx2.tick()
	if ms := human(fx2, "summary"); len(ms) != 0 {
		t.Fatal("a new watcher mails a summary at once")
	}
}

func inbox(fx *fixture, box, about string) []*mail.Message {
	var out []*mail.Message
	for _, m := range fx.inbox(box) {
		if strings.Contains(m.Subject, about) {
			out = append(out, m)
		}
	}
	return out
}

// D207 (lesson L-2): the mail asking a plan decider to approve a Loop's plan wakes it, though
// status mail is in nudge_skip (D204), and at once, without waiting out nudge_delay. Other Loop
// events, and the copy of a plan a rule stopped, still go to the human as plain status mail.
func TestApprovalMailWakesDecider(t *testing.T) {
	for _, mode := range []string{"", "orchestrator"} {
		t.Run("approve="+mode, func(t *testing.T) {
			fx := setup(t, "[team]\norchestrator = 1\n")
			for _, a := range fx.w.Manager.Config.Agents {
				if a.Name == "orchestrator" && !a.Persona.Has(persona.LoopApprove) {
					a.Persona.Capabilities = append(a.Persona.Capabilities, persona.LoopApprove)
				}
			}
			fx.w.NudgeSkip, fx.w.NudgeDelay, fx.w.Approve = []string{"status", "done"}, 20*time.Second, mode
			c := &cluster{}
			c.set("plan", func(l *coxswain.Loop) { l.Phase = "Implementing" })
			fx.w.Loops, fx.w.LoopAlerts = c.list, []string{"approval", "failed"}
			fx.spawn("orchestrator")
			fx.ready("orchestrator")
			fx.tick()
			c.set("plan", func(l *coxswain.Loop) { l.Phase = "AwaitingApproval"; l.PlanAttempt = 1 })
			fx.clk.t = fx.clk.t.Add(time.Minute)
			fx.tick()
			fx.clk.t = fx.clk.t.Add(time.Second) // well inside nudge_delay
			fx.tick()
			if s := fx.sent("orchestrator"); len(s) != 1 || !strings.Contains(s[0], "📬") || !strings.Contains(s[0], "awaiting approval") {
				t.Fatalf("the orchestrator is woken for the plan at once: %q", s)
			}
			es, err := fx.store.List("orchestrator", false)
			if err != nil || len(es) != 1 || es[0].Message.Priority != "urgent" || es[0].Message.Kind != "status" {
				t.Fatalf("one urgent status mail for the orchestrator: %v %+v", err, es[0].Message)
			}
			c.set("plan", func(l *coxswain.Loop) { l.Phase = "Failed"; l.FailedReason = "Stalled" })
			fx.clk.t = fx.clk.t.Add(time.Minute)
			fx.tick()
			for _, e := range human(fx, "loop plan: failed") {
				if e.Priority == "urgent" {
					t.Fatalf("a failure isn't urgent: %+v", e)
				}
			}
		})
	}
}

// D267: a machine too busy to answer now and then mails nobody; 10 minutes without an answer does, once,
// and the time starts again after an answer.
func TestClusterMailWaits(t *testing.T) {
	fx, _ := loopFixture(t)
	down := map[string]string{"cluster": "no answer in 10s"}
	problems := down
	fx.w.Remote = func([]coxswain.Loop) RemoteResult { return RemoteResult{Problems: problems} }
	step := func(d time.Duration, p map[string]string, want int) {
		t.Helper()
		problems = p
		fx.clk.t = fx.clk.t.Add(d)
		fx.tick()
		if ms := human(fx, "couldn't count the cluster's Loops"); len(ms) != want {
			t.Fatalf("%d mails, want %d", len(ms), want)
		}
	}
	step(time.Minute, down, 0)
	step(9*time.Minute, down, 0)
	step(time.Minute/2, map[string]string{}, 0)
	step(time.Minute, down, 0)
	step(9*time.Minute, down, 0)
	step(time.Minute, down, 1)
	step(time.Minute, down, 1)
}
