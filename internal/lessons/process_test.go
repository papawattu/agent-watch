package lessons

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"agent-watch/internal/mail"
	"agent-watch/internal/task"
	"agent-watch/internal/usage"
)

func pm(id, from, to, kind, tk string, at float64, f ...func(*mail.Message)) *mail.Message {
	m := &mail.Message{ID: id, From: from, To: strings.Split(to, ","), Kind: kind, Task: tk, Date: h(at), Subject: "s " + id, Body: "body"}
	for _, g := range f {
		g(m)
	}
	return m
}

func re(root, id string, hops int) func(*mail.Message) {
	return func(m *mail.Message) { m.InReplyTo, m.References, m.Hops = id, []string{root}, hops }
}

func processOf(in Inputs) *Process {
	if in.Now.IsZero() {
		in.Since, in.Now = h(0), h(24)
	}
	if in.IdleAfter == 0 {
		in.IdleAfter = 3 * time.Minute
	}
	if in.TaskStale == 0 {
		in.TaskStale = time.Hour
	}
	if in.Sections == nil {
		in.Sections = []string{Mail, Wakes, Orchestration, Reviews}
	}
	return Build(in).Process
}

func ids(ms []MailRef) string {
	var out []string
	for _, m := range ms {
		out = append(out, m.ID)
	}
	return strings.Join(out, ",")
}

// D215: volume by kind and route, hops, and what nobody answered, from the period's mail only.
func TestProcessMail(t *testing.T) {
	ts := []*task.Task{{ID: "T-5", State: task.InProgress, History: []task.Event{ev(h(6), "human", task.Blocked, task.InProgress, "unblock")}}}
	m := processOf(Inputs{Tasks: ts, Mail: []*mail.Message{
		pm("s0", "orchestrator", "human", "status", "", -2),  // the period before
		pm("s9", "orchestrator", "human", "status", "", -30), // before that
		pm("s1", "orchestrator", "human", "status", "", 1),
		pm("s2", "watcher", "human", "status", "", 2),
		pm("s3", "qa", "orchestrator", "status", "", 2, func(m *mail.Message) { m.Cc = []string{"human"} }),
		pm("q1", "builder-1", "architect", "question", "", 3),
		pm("a1", "architect", "builder-1", "answer", "", 4, re("q1", "q1", 1)),
		pm("q2", "builder-1", "architect", "question", "", 5),                 // nobody answers
		pm("q3", "orchestrator", "builder-1", "request", "T-7", 5),            // answered by fresh mail on its task
		pm("d3", "builder-1", "reviewer,orchestrator", "request", "T-7", 5.5), // to the reviewer too, who doesn't answer
		pm("w1", "watcher", "orchestrator", "request", "", 5),                 // aw's own can't be replied to
		pm("h1", "orchestrator", "human", "question", "", 6),                  // never answered
		pm("h2", "orchestrator", "human", "question", "", 6),
		pm("h2a", "human", "orchestrator", "", "", 7, re("h2", "h2", 1)),
		pm("h2b", "orchestrator", "human", "question", "", 8, re("h2", "h2a", 2)), // asked again: not answered since
		pm("h3", "builder-1", "human", "blocked", "T-5", 5),                       // the human unblocked it
		pm("n1", "orchestrator", "human", "question", "", 25),                     // after now
		pm("a2", "architect", "builder-1", "answer", "", 25, re("q2", "q2", 1)),
	}}).Mail
	if m == nil || m.Messages != 14 {
		t.Fatalf("%+v", m)
	}
	if got := fmt.Sprint(m.Kinds[:2]); got != "[{question 5} {request 3}]" {
		t.Fatalf("kinds: %v", m.Kinds)
	}
	if m.Routes[0] != (Count{"orchestrator>human", 4}) {
		t.Fatalf("routes: %v", m.Routes)
	}
	if m.Hops < 0.28 || m.Hops > 0.29 { // 4 hops in 14 messages
		t.Fatalf("hops: %v", m.Hops)
	}
	if m.NoReply != 11 { // q1, h2 and h2a have one
		t.Fatalf("no reply: %d", m.NoReply)
	}
	if m.HumanStatus != 3 || m.HumanStatusBefore != 1 || ids(m.HumanStatusMail) != "s1,s2,s3" {
		t.Fatalf("status to the human: %d, before %d, %s", m.HumanStatus, m.HumanStatusBefore, ids(m.HumanStatusMail))
	}
	if ids(m.Unanswered) != "q2,d3" {
		t.Fatalf("unanswered: %s", ids(m.Unanswered))
	}
	if ids(m.HumanUnanswered) != "h1,h2" || m.HumanUnanswered[1].Count != 3 {
		t.Fatalf("the human's: %+v", m.HumanUnanswered)
	}
}

// D215: which wakes gave turns, and the nudges no turn followed within idle_after.
func TestProcessWakes(t *testing.T) {
	w := func(at float64, agent, kind, detail, tk string) usage.Wake {
		return usage.Wake{At: h(at), Agent: agent, Kind: kind, Detail: detail, Task: tk}
	}
	p := processOf(Inputs{
		Wakes: []usage.Wake{
			w(-1, "b", "mail", "task", ""),        // before
			w(1, "b", "mail", "task", "T-1"),      // two turns
			w(2, "b", "mail", "task", "T-2"),      // none
			w(2.2, "b", usage.Heartbeat, "1", ""), // D249: not a wake, and its turn is nobody's work
			w(2.5, "b", "skip", "status", ""),     // not typed
			w(3, "b", "work", "assigned", "T-3"),  // a turn, but an hour later
			w(3.5, "b", "enter", "", ""),          // the same line, sent again: T-3's wake has the turn
			w(5, "b", "prompt", "go", ""),         // none; not a nudge
			w(6, "x", "mail", "task", "T-9"),      // no transcript to go by
			w(23.99, "b", "mail", "task", "T-10"), // too new to judge
		},
		Turns: []usage.Turn{{Agent: "b", Time: h(1.01)}, {Agent: "b", Time: h(1.5)}, {Agent: "b", Time: h(2.21), Wake: usage.Heartbeat}, {Agent: "b", Time: h(4)}},
	})
	if got := fmt.Sprint(p.Wakes); got != "[{mail: task 2 2 1} {prompt 1 0 1} {work: assigned 1 1 0}]" {
		t.Fatalf("wakes: %s", got)
	}
	if len(p.Ignored) != 2 || p.Ignored[0].Task != "T-2" || p.Ignored[0].Agent != "b" || p.Ignored[1].Task != "T-3" || !p.Ignored[1].At.Equal(h(3)) {
		t.Fatalf("ignored: %+v", p.Ignored)
	}
}

// days are two digests in a row, over the same inputs: h(0) to h(24), then to h(48).
func days(in Inputs) (first, second *Process) {
	in.Since, in.Now = h(0), h(24)
	first = processOf(in)
	in.Since, in.Now = h(24), h(48)
	return first, processOf(in)
}

// D216: a wake is judged once, in the digest of the period its idle_after ends in.
func TestProcessWakesOnce(t *testing.T) {
	w := func(at time.Time, tk string) usage.Wake {
		return usage.Wake{At: at, Agent: "b", Kind: "mail", Detail: "task", Task: tk}
	}
	first, second := days(Inputs{
		Wakes: []usage.Wake{
			w(h(12), "T-1"),
			w(h(24).Add(-3*time.Minute), "T-2"), // due just as the first digest is made
			w(h(24).Add(-time.Minute), "T-3"),   // too new for the first
			w(h(48).Add(-time.Minute), "T-4"),   // too new for both
		},
		Turns: []usage.Turn{{Agent: "b", Time: h(1)}, {Agent: "b", Time: h(30)}},
	})
	ignored := func(p *Process) string {
		var out []string
		for _, i := range p.Ignored {
			out = append(out, i.Task)
		}
		return strings.Join(out, ",")
	}
	if a, b := ignored(first), ignored(second); a != "T-1,T-2" || b != "T-3" {
		t.Fatalf("ignored: first %q, second %q", a, b)
	}
	if a, b := fmt.Sprint(first.Wakes), fmt.Sprint(second.Wakes); a != "[{mail: task 2 0 2}]" || b != "[{mail: task 1 1 0}]" {
		t.Fatalf("wakes: first %s, second %s", a, b)
	}
}

// D216: mail has task_stale to be answered in, and is listed once, in the digest of the period
// that ends in. Volume still goes by when it was sent.
func TestProcessMailGrace(t *testing.T) {
	first, second := days(Inputs{Mail: []*mail.Message{
		pm("q1", "qa", "architect", "question", "", 12),
		pm("q2", "qa", "architect", "question", "", 23), // its hour ends just as the first digest is made
		pm("q3", "qa", "architect", "question", "", 23.9),
		pm("q4", "qa", "architect", "question", "", 23.9), // answered in time for neither to list it
		pm("a4", "architect", "qa", "answer", "", 24.5, re("q4", "q4", 1)),
		pm("h1", "qa", "human", "question", "", 23.9),
		pm("q5", "qa", "architect", "question", "", 47.9),
	}})
	if a, b := ids(first.Mail.Unanswered), ids(second.Mail.Unanswered); a != "q1,q2" || b != "q3" {
		t.Fatalf("unanswered: first %q, second %q", a, b)
	}
	if a, b := ids(first.Mail.HumanUnanswered), ids(second.Mail.HumanUnanswered); a != "" || b != "h1" {
		t.Fatalf("the human's: first %q, second %q", a, b)
	}
	if first.Mail.Messages != 5 || second.Mail.Messages != 2 {
		t.Fatalf("volume: first %d, second %d", first.Mail.Messages, second.Mail.Messages)
	}
}

// D216: a period nobody wrote in still lists what is left unanswered from just before it.
func TestProcessMailQuiet(t *testing.T) {
	in := Inputs{Since: h(24), Now: h(48), TaskStale: time.Hour, Sections: []string{Mail},
		Mail: []*mail.Message{pm("q1", "qa", "architect", "question", "", 23.9)}}
	d := Build(in)
	if d.Empty() || d.Process == nil || ids(d.Process.Mail.Unanswered) != "q1" {
		t.Fatalf("%+v", d.Process)
	}
	if _, err := json.Marshal(d); err != nil { // an average over no messages isn't a number
		t.Fatal(err)
	}
	if out := Format(d); !strings.Contains(out, "nobody answered:\n    q1 qa to architect") || strings.Contains(out, "0 messages") || strings.Contains(out, "routes:") {
		t.Fatalf("%s", out)
	}
	in.Mail[0].Date = h(12) // the last digest had it
	if d := Build(in); d.Process != nil {
		t.Fatalf("%+v", d.Process.Mail)
	}
}

// D215: how fast assigned work starts, who sits on what, and how it was handed out.
func TestProcessOrchestration(t *testing.T) {
	tk := func(id, state, owner string, hist ...task.Event) *task.Task {
		return &task.Task{ID: id, State: state, Owner: owner, Reviewer: "reviewer", History: hist}
	}
	assign := func(at float64, owner string) task.Event {
		return ev(h(at), "orchestrator", task.New, task.Assigned, "owner "+owner)
	}
	start := func(at float64, by string) task.Event { return ev(h(at), by, task.Assigned, task.InProgress, "start") }
	p := processOf(Inputs{
		Holders: func(c string) []string { return map[string][]string{"qa": {"qa"}}[c] },
		Tasks: []*task.Task{
			tk("T-1", task.Accepted, "b1", assign(1, "b1"), start(2, "b1"), ev(h(4), "x", task.QAPassed, task.Accepted, "accepted")),
			tk("T-2", task.InProgress, "b1", assign(3, "b1"), start(6, "b1")), // while b1 had T-1; stalled
			tk("T-3", task.InReview, "b2", // reassigned from b1, who had T-2
				assign(7, "b1"), ev(h(8), "orchestrator", task.Assigned, task.Assigned, "owner b2"), start(8.5, "b2"),
				ev(h(23.5), "b2", task.InProgress, task.InReview, "review-request: x")), // 30m: not stalled
			tk("T-4", task.Approved, "b3", assign(-9, "b3"), start(-8, "b3"), ev(h(9), "reviewer", task.InReview, task.Approved, "approved")), // nobody merges
			tk("T-5", task.Blocked, "b3", assign(9.5, "b3"), ev(h(10), "b3", task.Assigned, task.Blocked, "blocked")),                         // T-4 is approved, so b3 was free
			tk("T-6", task.New, "", ev(h(1), "human", "", task.New, "")),                                                                      // groom's
			tk("T-7", task.InQA, "b2", ev(h(5), "devops", task.Approved, task.InQA, "merged")),
			tk("T-8", task.Assigned, "b4", assign(1, "b4"), ev(h(2), "orchestrator", task.Assigned, task.Assigned, "owner b4"), // the same owner again
				ev(h(23.9), "orchestrator", task.Assigned, task.Assigned, "amend: owner b9")),
		}}).Orchestration
	if p == nil {
		t.Fatal("nothing")
	}
	if got := fmt.Sprint(p.Started); got != "[{b1 2 2h0m0s 3h0m0s T-2} {b2 1 30m0s 30m0s T-3}]" {
		t.Fatalf("started: %s", got)
	}
	var st []string
	for _, s := range p.Stalled {
		st = append(st, s.Task+" "+s.State+" "+strings.Join(s.On, "+"))
	}
	if got := strings.Join(st, ", "); got != "T-7 in-qa qa, T-2 in-progress b1, T-4 approved " {
		t.Fatalf("stalled: %q", got)
	}
	if got := fmt.Sprint(p.Busy); got != "[{T-2 b1 [T-1]} {T-3 b1 [T-2]}]" {
		t.Fatalf("busy: %s", got)
	}
	if got := fmt.Sprint(p.Reassigned); got != "[{T-3 b1 b2}]" {
		t.Fatalf("reassigned: %s", got)
	}
}

// D215: how long verdicts take, and the tasks reviewed again.
func TestProcessReviews(t *testing.T) {
	req := func(at float64) task.Event {
		return ev(h(at), "b1", task.InProgress, task.InReview, "review-request: x")
	}
	sent := func(at float64) task.Event {
		return ev(h(at), "reviewer", task.InReview, task.ChangesRequested, "changes-requested: x")
	}
	ok := func(at float64) task.Event { return ev(h(at), "reviewer", task.InReview, task.Approved, "approved: x") }
	r := processOf(Inputs{Tasks: []*task.Task{
		{ID: "T-1", State: task.Approved, History: []task.Event{req(-2), sent(1), req(2), ok(3)}},
		{ID: "T-2", State: task.Approved, History: []task.Event{req(4), ev(h(5), "b1", task.InReview, task.Blocked, "blocked"), ev(h(6), "o", task.Blocked, task.InReview, "unblock"), ok(9)}},
		{ID: "T-3", State: task.Approved, History: []task.Event{req(-9), sent(-8), req(-7), ok(-6)}}, // before
	}}).Reviews
	if r == nil || fmt.Sprint(r.Verdicts) != "[{reviewer 3 3h0m0s 5h0m0s T-2}]" {
		t.Fatalf("verdicts: %+v", r)
	}
	if fmt.Sprint(r.Again) != "[{T-1 2}]" {
		t.Fatalf("again: %+v", r.Again)
	}
}

// D215: a section is there only when it has something, and only when [review] sections has it.
// Mail volume isn't something: yesterday's digest is mail too, so no digest would ever be empty.
func TestProcessSections(t *testing.T) {
	in := Inputs{Since: h(0), Now: h(24), IdleAfter: time.Minute, TaskStale: time.Hour, Sections: []string{Mail, Wakes, Orchestration, Reviews}}
	if d := Build(in); d.Process != nil || !d.Empty() || strings.Contains(Format(d), "process") {
		t.Fatalf("nothing: %s", Format(d))
	}
	in.Mail = []*mail.Message{pm("l1", "watcher", "orchestrator", "lessons", "", 1), pm("s1", "watcher", "human", "status", "", 1)}
	if d := Build(in); !d.Empty() || d.Process.Mail.Messages != 2 {
		t.Fatalf("volume alone: %+v", d.Process)
	}
	in.Mail = append(in.Mail, pm("q1", "qa", "human", "question", "", 2))
	if d := Build(Inputs{Since: h(0), Now: h(24), TaskStale: 48 * time.Hour, Sections: in.Sections, Tasks: []*task.Task{{ID: "T-1", State: task.InProgress, Owner: "b1",
		History: []task.Event{ev(h(1), "o", task.New, task.Assigned, "owner b1"), ev(h(2), "b1", task.Assigned, task.InProgress, "start")}}}}); !d.Empty() || len(d.Process.Orchestration.Started) != 1 {
		t.Fatalf("a task that just started: %+v", d.Process)
	}
	in.Tasks = []*task.Task{{ID: "T-1", State: task.InProgress, Owner: "b1", History: []task.Event{ev(h(1), "b1", task.Assigned, task.InProgress, "start")}}}
	if d := Build(in); d.Empty() || d.Process.Orchestration == nil {
		t.Fatal("findings are something")
	}
	in.Sections = []string{Mail}
	if d := Build(in); d.Process.Orchestration != nil || d.Process.Mail == nil {
		t.Fatalf("only mail: %+v", d.Process)
	}
	in.Sections = nil
	if d := Build(in); d.Process != nil {
		t.Fatalf("off: %+v", d.Process)
	}
}

func TestProcessFormat(t *testing.T) {
	var many []*mail.Message
	for i := 0; i < 8; i++ {
		many = append(many, pm(fmt.Sprintf("s%d", i), "orchestrator", "human", "status", "", 1))
	}
	in := Inputs{Since: h(0), Now: h(24), IdleAfter: 3 * time.Minute, TaskStale: time.Hour, Sections: []string{Mail, Wakes, Orchestration, Reviews},
		Mail:  append(many, pm("q1", "qa", "architect", "question", "", 2), pm("h1", "qa", "human", "question", "", 3)),
		Wakes: []usage.Wake{{At: h(1), Agent: "b1", Kind: "mail", Detail: "task", Task: "T-1"}},
		Turns: []usage.Turn{{Agent: "b1", Time: h(5)}},
		Tasks: []*task.Task{
			{ID: "T-1", State: task.Approved, History: []task.Event{ev(h(1), "o", task.New, task.Assigned, "owner b1"), ev(h(2), "b1", task.Assigned, task.InProgress, "start"),
				ev(h(3), "b1", task.InProgress, task.InReview, "review-request"), ev(h(4), "r", task.InReview, task.ChangesRequested, "changes-requested"),
				ev(h(5), "b1", task.InProgress, task.InReview, "review-request"), ev(h(6), "r", task.InReview, task.Approved, "approved")}},
			{ID: "T-2", State: task.Assigned, Owner: "b2", History: []task.Event{ev(h(2.5), "o", task.New, task.Assigned, "owner b1"), ev(h(4), "o", task.Assigned, task.Assigned, "owner b2")}},
		}}
	d := Build(in)
	out := Format(d)
	for _, want := range []string{
		"\nOrchestrator process, mail flow (every message sent, counted from the store):\n  10 messages: status 8, question 2\n",
		"  routes: orchestrator>human 8, qa>architect 1, qa>human 1\n",
		"  average hops 0.0; 10 got no reply\n",
		"  status mail to the human: 8 (0 in the same time before): s0, s1, s2, s3, s4 +3 more\n",
		"  questions and requests nobody answered:\n    q1 qa to architect, 22h: \"s q1\"\n",
		"  threads the human never answered:\n    h1 qa, 21h: \"s h1\"\n",
		"\nOrchestrator process, wakes:\n  mail: task               1 wake, 1 turn, 0 with none\n",
		"  nudges ignored (no turn within 3m): b1 mail: task (T-1) at ",
		"\nOrchestrator process, orchestration:\n  assigned to started: b1 1h (longest 1h, T-1; 1 task)\n",
		"  stalled over 1h: T-2 assigned on b2 for 20h, T-1 approved on nobody for 18h\n",
		"  assigned to a busy builder: T-2 to b1 (had T-1)\n",
		"  reassigned: T-2 b1 to b2\n",
		"\nOrchestrator process, review loop:\n  review-request to verdict: r 1h (longest 1h, T-1; 2 reviews)\n  reviewed again: T-1 2 times\n",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("lacks %q:\n%s", want, out)
		}
	}
	raw, err := json.Marshal(d)
	var back Digest
	if err != nil || json.Unmarshal(raw, &back) != nil || len(back.Process.Mail.HumanStatusMail) != 8 || back.Process.Reviews.Verdicts[0].Longest != Span(time.Hour) {
		t.Fatalf("json: %v %s", err, raw)
	}
	t.Logf("the digest:\n%s", out)
}
