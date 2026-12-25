package lessons

import (
	"strings"
	"testing"
	"time"

	"agent-watch/internal/decisions"
	"agent-watch/internal/mail"
	"agent-watch/internal/task"
	"agent-watch/internal/usage"
)

var t0 = time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC)

func h(n float64) time.Time { return t0.Add(time.Duration(n * float64(time.Hour))) }

func ev(at time.Time, by, from, to, note string) task.Event {
	return task.Event{At: at, By: by, From: from, To: to, Note: note}
}

// inputs is a day of evidence from h(0) to h(24), with some from before it.
func inputs() Inputs {
	msg := func(id, from, to string, at time.Time, f func(*mail.Message)) *mail.Message {
		m := &mail.Message{ID: id, From: from, To: []string{to}, Date: at, Subject: "s " + id, Body: "a long enough body " + strings.Repeat("word ", 20)}
		if f != nil {
			f(m)
		}
		return m
	}
	ms := []*mail.Message{
		msg("m1", "qa", "orchestrator", h(1), func(m *mail.Message) { m.InReplyTo, m.References, m.Body = "m0", []string{"m0"}, "ok, thanks!" }),
		msg("m2", "qa", "orchestrator", h(1), func(m *mail.Message) { m.InReplyTo, m.Task, m.Body = "m0", "T-1", "ok" }), // has a task
		msg("m3", "human", "builder-1", h(2), func(m *mail.Message) { m.InReplyTo, m.Body = "m0", "ok" }),                // the human's
		msg("m4", "qa", "orchestrator", h(-2), func(m *mail.Message) { m.InReplyTo, m.Body = "m0", "ok" }),               // before
		msg("m5", "orchestrator", "builder-1", h(3), func(m *mail.Message) { m.Body = "Run   the tests\nbefore review." }),
		msg("m6", "human", "builder-1", h(3), func(m *mail.Message) { m.Body = "Run the tests before review." }),
		msg("m7", "human", "builder-2", h(4), func(m *mail.Message) { m.Body = "run the tests before   review." }),
		msg("m8", "human", "builder-2", h(-1), func(m *mail.Message) { m.Body = "Rebase first." }),
		msg("m9", "human", "builder-2", h(5), func(m *mail.Message) { m.Body = "Rebase first." }),
		msg("m10", "builder-1", "orchestrator", h(5), func(m *mail.Message) {
			m.Kind, m.Task, m.Body = "blocked", "T-9", "T-9 can't be reviewed automatically: its review Loop failed, twice, on branch x"
		}),
	}
	// A thread of 7 in the period (root t1), one of 6 (root t2).
	ms = append(ms, msg("t1", "orchestrator", "architect", h(6), nil), msg("t2", "orchestrator", "qa", h(6), nil))
	for i := 0; i < 6; i++ {
		ms = append(ms, msg("t1r"+string(rune('a'+i)), "architect", "orchestrator", h(6.5), func(m *mail.Message) { m.References = []string{"t1"} }))
	}
	for i := 0; i < 5; i++ {
		ms = append(ms, msg("t2r"+string(rune('a'+i)), "qa", "orchestrator", h(6.5), func(m *mail.Message) { m.References = []string{"t2"} }))
	}
	revert := func(id, parent, state string, created time.Time, closed ...task.Event) *task.Task {
		hist := append([]task.Event{ev(created, mail.Watcher, "", task.New, "")}, closed...)
		return &task.Task{ID: id, Parent: parent, Title: parent + " broke the check after merging", Type: "bug", State: state, Created: created, History: hist}
	}
	ts := []*task.Task{
		revert("T-11", "T-10", task.Closed, h(2), ev(h(3), "human", task.New, task.Closed, "close not a bug: the check lacked DEDUP_ENABLED")),
		revert("T-13", "T-12", task.New, h(7)),  // open
		revert("T-15", "T-14", task.New, h(-5)), // before, but merged again unchanged in the period
		revert("T-17", "T-16", task.Closed, h(-30), ev(h(-29), "human", task.New, task.Closed, "close not a bug")),                                          // judged before: left out
		{ID: "T-19", Parent: "T-18", Title: "T-18 broke the check after merging", State: task.New, History: []task.Event{ev(h(8), "qa", "", task.New, "")}}, // qa's, not aw's
		{ID: "T-20", Title: "Upload", State: task.ChangesRequested, History: []task.Event{
			ev(h(-3), "human", "", task.New, ""),
			ev(h(9), mail.Watcher, task.Approved, task.ChangesRequested, "changes-requested: T-20: the check before merging failed"),
			ev(h(10), "reviewer", task.InReview, task.ChangesRequested, "changes-requested: please fix"),
			ev(h(11), "builder-1", task.InProgress, task.InProgress, "auto-steps: maxSteps 200 after Loop b-t-20-1 ran out of steps"),
			ev(h(12), "builder-1", task.InProgress, task.InProgress, "auto-retry: infrastructure (SandboxFailed)"),
			ev(h(-4), "builder-1", task.InProgress, task.InProgress, "auto-retry: before"),
		}},
	}
	turns := []usage.Turn{
		{Agent: "builder-1", Time: h(1), In: 900_000, Tools: []string{"bash", "bash"}, ToolErrors: 1, Wake: "mail: merged"},
		{Agent: "qa", Time: h(2), In: 50_000, Wake: "work: in-qa"},
		{Agent: "coach", Time: h(0.5), In: 40_000, Out: 1_000, Wake: "mail: lessons"},
		{Agent: "coach", Time: h(0.6), In: 2_000, Wake: "mail: lessons,status"},
		{Agent: "coach", Time: h(0.7), In: 3_000, Wake: "prompt"},
		{Agent: "builder-2", Time: h(-1), In: 9_000_000, Wake: "mail: lessons"}, // before
	}
	wakes := []usage.Wake{
		{At: h(3), Agent: "builder-1", Kind: "prompt", Detail: "run the linter"},
		{At: h(4), Agent: "builder-2", Kind: "prompt", Detail: "Run the  linter"},
		{At: h(4), Agent: "builder-2", Kind: "mail", Detail: "run the linter"},
		{At: h(-4), Agent: "builder-2", Kind: "prompt", Detail: "say hi"},
		{At: h(5), Agent: "builder-2", Kind: "prompt", Detail: "say hi"},
	}
	ls := []*Lesson{
		{ID: "L-1", State: Proposed, Target: "persona:builder", Summary: "Read the API doc", Created: h(-24)},
		{ID: "L-2", State: Rejected, Target: "settings", Summary: "Skip status", Decided: h(3), Reason: "it's needed"},
		{ID: "L-3", State: Rejected, Target: "tools", Summary: "Old", Decided: h(-3), Reason: "old"},
		{ID: "L-4", State: Applied, Target: "protocol", Summary: "Done"},
	}
	return Inputs{Since: h(0), Now: h(24), Last: h(0), Turns: turns, Tasks: ts, Mail: ms, Wakes: wakes,
		Reapplied: map[string][]time.Time{"T-14": {h(13)}, "T-12": {h(6)}}, Lessons: ls}
}

// D203 (lessons §3, scheduled-jobs S3): the digest's sections, each from the period only.
func TestBuild(t *testing.T) {
	d := Build(inputs())
	if len(d.Agents) != 3 || d.Agents[0].Key != "builder-1" || d.Agents[1].Key != "qa" || d.Agents[2].Key != "coach" {
		t.Fatalf("agents: %+v", d.Agents)
	}
	if d.Wakes[0].Key != "mail: merged" || len(d.ToolFailures) != 1 || d.ToolFailures[0].Key != "builder-1" {
		t.Fatalf("wakes %+v tools %+v", d.Wakes, d.ToolFailures)
	}
	if len(d.ReviewCost) != 1 || d.ReviewCost[0].Key != "coach" || d.ReviewCost[0].Turns != 2 || d.ReviewCost[0].Tokens() != 43_000 {
		t.Fatalf("review cost: %+v", d.ReviewCost)
	}
	if len(d.ShortReplies) != 1 || d.ShortReplies[0].ID != "m1" || d.ShortReplies[0].Text != "ok, thanks!" {
		t.Fatalf("short: %+v", d.ShortReplies)
	}
	if len(d.LongThreads) != 1 || d.LongThreads[0].ID != "t1" || d.LongThreads[0].Count != 7 || d.LongThreads[0].From != "orchestrator,architect" {
		t.Fatalf("threads: %+v", d.LongThreads)
	}
	if len(d.Reverts) != 3 || d.Reverts[0].Task != "T-10" || d.Reverts[0].False != "T-11 closed: not a bug: the check lacked DEDUP_ENABLED" ||
		d.Reverts[1].Task != "T-12" || d.Reverts[1].False != "" || d.Reverts[2].Task != "T-14" || d.Reverts[2].False != "T-14 merged again unchanged" {
		t.Fatalf("reverts: %+v", d.Reverts)
	}
	if len(d.SentBack) != 1 || d.SentBack[0].Task != "T-20" || !d.SentBack[0].At.Equal(h(9)) {
		t.Fatalf("sent back: %+v", d.SentBack)
	}
	if len(d.Retries) != 3 || d.Retries[0].Task != "T-9" || !strings.Contains(d.Retries[0].Kind, "D185") ||
		d.Retries[1].Kind != "maxSteps doubled (D172)" || d.Retries[1].Note != "maxSteps 200 after Loop b-t-20-1 ran out of steps" ||
		d.Retries[2].Kind != "infrastructure retry (D150)" || d.Retries[2].Note != "infrastructure (SandboxFailed)" {
		t.Fatalf("retries: %+v", d.Retries)
	}
	if len(d.HandFixes) != 2 || d.HandFixes[0].How != "typed" || d.HandFixes[0].Count != 2 || strings.Join(d.HandFixes[0].Where, ",") != "builder-1,builder-2" ||
		d.HandFixes[1].How != "mailed" || d.HandFixes[1].Text != "Run the tests before review." || d.HandFixes[1].Count != 2 {
		t.Fatalf("hand fixes: %+v", d.HandFixes)
	}
	if len(d.Proposed) != 1 || !strings.HasPrefix(d.Proposed[0], "L-1 persona:builder: Read the API doc (2d)") ||
		len(d.Rejected) != 1 || d.Rejected[0] != "L-2 settings: Skip status (rejected: it's needed)" {
		t.Fatalf("lessons: %v %v", d.Proposed, d.Rejected)
	}
}

func TestFormat(t *testing.T) {
	out := Format(Build(inputs()))
	for _, want := range []string{
		"Tokens by agent:\n  builder-1        1 turn, 900.0k tokens\n",
		"What woke them (by tokens):\n  mail: merged",
		"Failed tool calls: builder-1 1 of 2\n",
		"Replies under 15 words with no task (aw lessons read <id>):\n  m1 qa to orchestrator: \"ok, thanks!\"\n",
		"Threads over 6 messages (aw lessons read --thread <id>):\n  t1 \"s t1\": 7 messages (orchestrator,architect)\n",
		"Reverted by the check after merging:\n  T-10 at ",
		", bug T-11: judged false: T-11 closed: not a bug: the check lacked DEDUP_ENABLED\n",
		", bug T-13: not judged yet\n",
		"Sent back by the check before merging: T-20 (",
		"Retries:\n  T-9 review Loop re-run, failed again (D185)\n  T-20 maxSteps doubled (D172): maxSteps 200",
		"The human repeated themselves:\n  typed 2 times (to builder-1, builder-2): \"run the linter\"\n  mailed 2 times (to builder-1, builder-2): \"Run the tests before review.\"\n",
		"The last review (mailed ", ") cost: coach 2 turns, 43.0k tokens\n",
		"Lessons waiting for the human: L-1 persona:builder: Read the API doc (2d)\n",
		"Rejected since the last review: L-2 settings: Skip status (rejected: it's needed)\n",
		"aw lesson new --target persona:<name>|protocol|skill|settings|tools|aw",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("lacks %q:\n%s", want, out)
		}
	}
	t.Logf("the digest:\n%s", out)
	// A section only when it has something.
	in := inputs()
	in.Mail, in.Tasks, in.Wakes, in.Lessons, in.Turns = nil, nil, nil, nil, nil
	out = Format(Build(in))
	if !strings.Contains(out, "Nothing happened worth a lesson.") || strings.Contains(out, "Tokens") || strings.Contains(out, "Reverted") {
		t.Fatalf("empty:\n%s", out)
	}
	in = inputs()
	in.Last = time.Time{}
	if out := Format(Build(in)); strings.Contains(out, "The last review") {
		t.Fatalf("a first review has no previous cost:\n%s", out)
	}
}

func TestDue(t *testing.T) {
	var st State
	if !st.Due(t0, 24*time.Hour) || !st.Since(t0, 24*time.Hour).Equal(t0.Add(-24*time.Hour)) {
		t.Fatal("never reviewed: due, over the last period")
	}
	st.Last = t0
	if st.Due(t0.Add(23*time.Hour), 24*time.Hour) || !st.Due(t0.Add(24*time.Hour-Slack), 24*time.Hour) || st.Due(t0.Add(24*time.Hour-Slack-time.Second), 24*time.Hour) {
		t.Fatal("due once a period (less the slack) has passed")
	}
	if !st.Since(t0.Add(30*time.Hour), 24*time.Hour).Equal(t0) {
		t.Fatal("since the last review")
	}
	dir := t.TempDir()
	if err := SaveState(dir, State{Last: t0, To: []string{"coach"}}); err != nil {
		t.Fatal(err)
	}
	if got, err := LoadState(dir); err != nil || !got.Last.Equal(t0) || got.To[0] != "coach" {
		t.Fatalf("%+v %v", got, err)
	}
}

// D210 (lesson L-4): what waits for the human, oldest first, even when nothing else happened.
func TestDigestGated(t *testing.T) {
	wait := func(id, state string, at time.Time, what string) *task.Task {
		return &task.Task{ID: id, State: state, History: []task.Event{ev(at, "orchestrator", state, state, "waiting: "+what)}}
	}
	in := Inputs{Since: h(0), Now: h(24), Tasks: []*task.Task{
		wait("T-1", task.Blocked, h(20), "human merge of #706"),
		wait("T-2", task.New, h(-6), "human: retry the Loop"),
		wait("T-3", task.New, h(1), "T-2 merged"),
		wait("T-4", task.Closed, h(1), "human retry"),
	}, Decisions: []decisions.Decision{
		{Kind: decisions.Plan, Text: "b-1 stopped: too long", Since: h(12)},
		{Kind: decisions.Cleanup, Text: "remove 2 run records", Since: h(-90)},
		{Kind: decisions.Lesson, Text: "L-9", Since: h(-90)},
	}}
	d := Build(in)
	if d.Empty() {
		t.Fatal("a team that idles on the human has an empty digest")
	}
	want := "\nWaiting for the human: 3, oldest 30h. Check that each still needs them, and settle those that don't:\n" +
		"  T-2 30h: human: retry the Loop\n  plan 12h: b-1 stopped: too long\n  T-1 4h: human merge of #706\n"
	if out := Format(d); !strings.Contains(out, want) {
		t.Fatalf("lacks %q:\n%s", want, out)
	}
	if out := Format(Build(inputs())); strings.Contains(out, "Waiting for the human") {
		t.Fatalf("a section with nothing in it:\n%s", out)
	}
}

// D209: the retries section says which review Loops weren't re-run.
func TestDigestNotRerun(t *testing.T) {
	d := Build(Inputs{Since: h(0), Now: h(24), Mail: []*mail.Message{{ID: "m", From: "reviewer", To: []string{"human"}, Date: h(1), Kind: "blocked", Task: "T-1",
		Body: "T-1's review Loop failed the same way as the one before it, so aw didn't run it again"}}})
	if len(d.Retries) != 1 || d.Retries[0].Kind != "review Loop failed like the last one, not re-run (D209)" {
		t.Fatalf("%+v", d.Retries)
	}
}
