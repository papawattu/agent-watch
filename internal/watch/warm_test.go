package watch

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agent-watch/internal/mail"
	"agent-watch/internal/task"
	"agent-watch/internal/usage"
)

const inputLine = "● ok\n──────\n\x1b[38;5;248m❯ \x1b[39m\n──────\n  auto mode on\n"

// warmFixture is an idle builder with an open task, whose last turn just left 80k tokens in a prompt
// cache of the given lifetime (0 = its transcript doesn't say).
type warmFixture struct {
	*fixture
	turns []usage.Turn
	life  time.Duration
}

func warmSetup(t *testing.T, cfg string, life time.Duration, before ...func(*warmFixture)) *warmFixture {
	t.Helper()
	fx := &warmFixture{fixture: setup(t, "[team]\nbuilder = 1\nreviewer = 1\norchestrator = 1\n"+cfg), life: life}
	fx.w.Usage = func() ([]usage.Turn, error) { return fx.turns, nil }
	fx.w.WakeLog = filepath.Join(fx.m.Home, "state", "typed.jsonl")
	fx.w.ReportTo = []string{"orchestrator"}
	fx.w.IdleAfter = 1000 * time.Hour // reminders have tests of their own
	for _, f := range before {
		f(fx)
	}
	fx.spawn("builder")
	fx.ready("builder")
	if fx.f.Screens["aw-builder"] == "" {
		fx.f.Screens["aw-builder"] = inputLine
	}
	fx.setTasks(fx.task("T-1", task.InProgress, "builder", 0))
	fx.clk.Add(time.Minute)
	fx.status("builder", "idle")
	fx.used(80_000)
	fx.tick()
	return fx
}

const warmerOn = "[cache_warmer]\non = true\n"

// used is a turn of the builder's now, with n tokens of context.
func (fx *warmFixture) used(n int64, tools ...string) {
	fx.turns = append(fx.turns, usage.Turn{Agent: "builder", Time: fx.clk.Now(), CacheRead: n, CacheLife: fx.life, Tools: tools})
}

// beat passes d and says how many heartbeats the next pass sent.
func (fx *warmFixture) beat(d time.Duration) int {
	fx.t.Helper()
	fx.clk.Add(d)
	return len(fx.tick().Heartbeats)
}

// answer is the turn that answers a heartbeat: the hooks report busy and then idle.
func (fx *warmFixture) answer(passBetween bool) {
	fx.t.Helper()
	fx.status("builder", "busy")
	if passBetween {
		fx.tick()
	}
	fx.clk.Add(2 * time.Second)
	fx.used(80_100)
	fx.status("builder", "idle")
	fx.tick()
}

func (fx *warmFixture) state() *agentState {
	fx.t.Helper()
	st, err := fx.w.load()
	if err != nil {
		fx.t.Fatal(err)
	}
	return st.Agents["builder"]
}

func (fx *warmFixture) humanMail() []*mail.Message {
	fx.t.Helper()
	es, err := fx.store.List(mail.Human, false)
	if err != nil {
		fx.t.Fatal(err)
	}
	var out []*mail.Message
	for _, e := range es {
		out = append(out, e.Message)
	}
	return out
}

func TestHeartbeatBeforeTheCacheRunsOut(t *testing.T) {
	for _, x := range []struct {
		life, margin time.Duration
		most         int
	}{{time.Hour, 5 * time.Minute, 3}, {5 * time.Minute, time.Minute, 10}} {
		t.Run(x.life.String(), func(t *testing.T) {
			fx := warmSetup(t, warmerOn, x.life)
			sent := len(fx.f.Sent["aw-builder"])
			if fx.beat(x.life-x.margin-time.Second) != 0 {
				t.Fatal("sent before the margin")
			}
			for i := range x.most {
				if fx.beat(time.Second) != 1 {
					t.Fatalf("heartbeat %d didn't go", i+1)
				}
				if fx.beat(time.Second) != 0 {
					t.Fatal("sent twice for one turn")
				}
				fx.answer(i%2 == 0)
				if fx.beat(x.life-x.margin-time.Second) != 0 {
					t.Fatal("the answer didn't start the lifetime again")
				}
			}
			if fx.beat(time.Second) != 0 {
				t.Fatalf("more than %d in a row", x.most)
			}
			lines := fx.f.Sent["aw-builder"][sent:]
			if len(lines) != x.most || !strings.Contains(lines[0], "Heartbeat from the aw watcher") {
				t.Fatalf("typed %q", lines)
			}
			n := 0
			for _, k := range fx.wakes() {
				if k.Kind == usage.Heartbeat {
					n++
				}
			}
			if n != x.most {
				t.Errorf("%d heartbeats in the wake log", n)
			}
			// Work resets the count.
			fx.status("builder", "busy")
			fx.tick()
			fx.used(81_000, "Bash")
			fx.status("builder", "idle")
			fx.tick()
			if fx.beat(x.life-x.margin) != 1 {
				t.Error("none after new work")
			}
		})
	}
}

func TestNoHeartbeat(t *testing.T) {
	const due = 56 * time.Minute
	for name, x := range map[string]struct {
		cfg string
		do  func(fx *warmFixture)
	}{
		"off":               {"", nil},
		"off for endpoint":  {warmerOn + "[endpoints.anthropic.cache_warmer]\non = false\n", nil},
		"off for agent":     {warmerOn + "[[agent]]\nname = \"builder\"\n[agent.cache_warmer]\non = false\n", nil},
		"busy":              {warmerOn, func(fx *warmFixture) { fx.status("builder", "busy") }},
		"waiting":           {warmerOn, func(fx *warmFixture) { fx.status("builder", "waiting") }},
		"nudge off":         {warmerOn, func(fx *warmFixture) { fx.w.Nudge = "off" }},
		"small context":     {warmerOn, func(fx *warmFixture) { fx.used(49_999) }},
		"Claude compacts":   {warmerOn, func(fx *warmFixture) { fx.used(200_000) }},
		"above max_context": {warmerOn + "max_context = 70000\n", nil},
		"summarized since":  {warmerOn, func(fx *warmFixture) { fx.turns[len(fx.turns)-1].Compacted = true }},
		"attached":          {warmerOn, func(fx *warmFixture) { fx.f.Sessions["aw-builder"].Attached = true }},
		"text typed": {warmerOn, func(fx *warmFixture) {
			fx.f.Screens["aw-builder"] = "──────\n❯ wait, first\n──────\n"
		}},
		"no input line":  {warmerOn, func(fx *warmFixture) { fx.f.Screens["aw-builder"] = "Select a model\n" }},
		"no task":        {warmerOn, func(fx *warmFixture) { fx.setTasks() }},
		"closed task":    {warmerOn, func(fx *warmFixture) { fx.setTasks(fx.task("T-1", task.Closed, "builder", 0)) }},
		"another's task": {warmerOn, func(fx *warmFixture) { fx.setTasks(fx.task("T-1", task.InProgress, "qa", 0)) }},
		"task waits outside": {warmerOn, func(fx *warmFixture) {
			x := fx.task("T-1", task.Blocked, "builder", 0)
			x.History = append(x.History, task.Event{At: fx.clk.Now(), By: "builder", To: task.Blocked, Note: "waiting: the vendor answers"})
			fx.setTasks(x)
		}},
		"quiet hours": {warmerOn + "[schedule]\nquiet = \"00:00-23:59\"\n", nil},
		"endpoint full": {warmerOn + "[endpoints.anthropic]\nslots = 1\n", func(fx *warmFixture) {
			fx.w.OtherBusy = func() map[string]int { return map[string]int{"anthropic": 1} }
		}},
		"hand-off": {warmerOn, func(fx *warmFixture) {
			fx.w.ContextHandoff, fx.w.ContextWindow = 50, func(string) int64 { return 100_000 }
			fx.tick() // asks for it
		}},
	} {
		t.Run(name, func(t *testing.T) {
			fx := warmSetup(t, x.cfg, time.Hour)
			if x.do != nil {
				x.do(fx)
			}
			if fx.beat(due) != 0 {
				t.Fatal("a heartbeat went out")
			}
			for _, m := range fx.humanMail() { // a hand-off that is late is told too
				if strings.Contains(m.Subject, "heartbeats") {
					t.Errorf("mailed the human: %q", m.Subject)
				}
			}
		})
	}
	t.Run("run out already", func(t *testing.T) {
		if warmSetup(t, warmerOn, time.Hour).beat(time.Hour) != 0 {
			t.Fatal("a heartbeat wrote a cold cache")
		}
	})
}

func TestHeartbeatForThoseWhoWillWorkAgain(t *testing.T) {
	for _, x := range []struct{ name, owner, reviewer string }{{"reviewer", "builder-9", "builder"}, {"manager", "someone", ""}, {"mover", "someone", "reviewer"}} {
		t.Run(x.name, func(t *testing.T) {
			fx := warmSetup(t, warmerOn, time.Hour)
			if x.name == "manager" {
				fx.w.ReportTo = []string{"builder"}
			}
			tk := fx.task("T-1", task.InProgress, x.owner, 0)
			tk.Reviewer = x.reviewer
			if x.name == "mover" { // nothing but the next move, a merge, is the builder's
				tk.State = task.Approved
				a, _ := fx.m.Config.Agent("builder")
				p := *a.Persona
				p.Capabilities = []string{"merge"}
				a.Persona = &p
			}
			fx.setTasks(tk)
			if fx.beat(56*time.Minute) != 1 {
				t.Fatal("no heartbeat")
			}
		})
	}
}

// Mail that is due goes out instead, and the work it brings resets the count.
func TestMailGoesBeforeTheHeartbeat(t *testing.T) {
	fx := warmSetup(t, warmerOn+"max_beats = 1\n", time.Hour)
	if fx.beat(56*time.Minute) != 1 {
		t.Fatal("no heartbeat")
	}
	fx.answer(true)
	fx.mail("orchestrator", "builder", "go")
	fx.clk.Add(56 * time.Minute)
	if r := fx.tick(); r.Nudged["builder"] != 1 || len(r.Heartbeats) != 0 {
		t.Fatalf("nudged %v, heartbeats %v", r.Nudged, r.Heartbeats)
	}
	if n := fx.state().Beats; n != 0 {
		t.Errorf("%d heartbeats in a row after mail", n)
	}
}

func TestReminderGoesBeforeTheHeartbeat(t *testing.T) {
	fx := warmSetup(t, warmerOn, time.Hour)
	fx.w.IdleAfter = 50 * time.Minute
	fx.clk.Add(56 * time.Minute)
	if r := fx.tick(); r.Worked["builder"] != "T-1" || len(r.Heartbeats) != 0 {
		t.Fatalf("worked %v, heartbeats %v", r.Worked, r.Heartbeats)
	}
	// D252: pi reports busy only when its extensions have let the line through, half a minute later at times.
	// By then the line has left the input, so it counts as taken (D251).
	if fx.beat(25*time.Second) != 0 {
		t.Fatal("a heartbeat behind the reminder, before its turn began")
	}
	fx.answer(true)
	fx.w.IdleAfter = 1000 * time.Hour // the next reminder would go first
	if fx.beat(56*time.Minute) != 1 {
		t.Error("none after the reminder's turn")
	}
}

// A reminder whose Enter was lost (D251) holds the heartbeat only until its turn has come.
func TestHeartbeatAfterALostEnter(t *testing.T) {
	fx := warmSetup(t, warmerOn, time.Hour)
	fx.w.IdleAfter = 50 * time.Minute
	fx.clk.Add(56 * time.Minute)
	if r := fx.tick(); r.Worked["builder"] != "T-1" {
		t.Fatalf("worked %v", r.Worked)
	}
	sent := fx.f.Sent["aw-builder"]
	fx.f.Screens["aw-builder"] = "──────\n❯ " + sent[len(sent)-1] + "\n──────\n"
	if fx.beat(10*time.Second) != 0 {
		t.Fatal("a heartbeat behind the line")
	}
	if now := fx.f.Sent["aw-builder"]; len(now) != len(sent)+1 || now[len(sent)] != "" {
		t.Fatalf("no Enter: %q", now[len(sent):])
	}
	fx.f.Screens["aw-builder"] = inputLine
	fx.answer(true)
	fx.w.IdleAfter = 1000 * time.Hour
	if fx.beat(56*time.Minute) != 1 {
		t.Error("none after the reminder's turn")
	}
}

// The idle clock, and with it the reminder, goes on as if there had been no heartbeat.
func TestHeartbeatMovesNoClock(t *testing.T) {
	for _, passBetween := range []bool{true, false} {
		fx := warmSetup(t, warmerOn, time.Hour)
		fx.w.IdleAfter = 70 * time.Minute
		idle := fx.state().Since
		if fx.beat(56*time.Minute) != 1 {
			t.Fatal("no heartbeat")
		}
		fx.answer(passBetween)
		if as := fx.state(); !as.Since.Equal(idle) || as.Status != "idle" || as.Beats != 1 {
			t.Fatalf("idle since %s, was %s; %d heartbeats", as.Since, idle, as.Beats)
		}
		fx.clk.Add(idle.Add(70 * time.Minute).Sub(fx.clk.Now()))
		if r := fx.tick(); r.Worked["builder"] != "T-1" {
			t.Errorf("the reminder didn't come at idle_after (pass between: %v)", passBetween)
		}
	}
}

// An agent that went to work on a heartbeat, or was given some while it answered, did work.
func TestWorkOnAHeartbeatCounts(t *testing.T) {
	fx := warmSetup(t, warmerOn, time.Hour)
	idle := fx.state().Since
	if fx.beat(56*time.Minute) != 1 {
		t.Fatal("no heartbeat")
	}
	fx.status("builder", "busy")
	fx.tick()
	fx.clk.Add(2 * time.Second)
	fx.used(80_000, "Bash")
	fx.clk.Add(10 * time.Minute)
	fx.used(90_000)
	fx.status("builder", "idle")
	fx.tick()
	if as := fx.state(); as.Beats != 0 || !as.Since.After(idle.Add(time.Hour)) {
		t.Errorf("idle since %s (was %s), %d in a row", as.Since, idle, as.Beats)
	}
}

// Work without a tool shows by its further turns; an answer that called a tool by that.
func TestMoreThanAnAnswer(t *testing.T) {
	for name, turns := range map[string][][]string{"two turns": {nil, nil}, "one with a tool": {{"Bash"}}} {
		fx := warmSetup(t, warmerOn, time.Hour)
		if fx.beat(56*time.Minute) != 1 {
			t.Fatal("no heartbeat")
		}
		for _, tools := range turns {
			fx.clk.Add(time.Second)
			fx.used(80_000, tools...)
		}
		fx.status("builder", "idle")
		fx.tick()
		if n := fx.state().Beats; n != 0 {
			t.Errorf("%s: %d in a row", name, n)
		}
	}
}

// A heartbeat that was lost mustn't take the hand-off's idle report for its own: the hand-off would
// never end.
func TestLostHeartbeatThenHandoff(t *testing.T) {
	fx := warmSetup(t, warmerOn, time.Hour)
	if fx.beat(56*time.Minute) != 1 {
		t.Fatal("no heartbeat")
	}
	fx.clk.Add(lineWait) // until then nothing is typed after the heartbeat (D251)
	fx.w.ContextHandoff, fx.w.ContextWindow = 50, func(string) int64 { return 100_000 }
	if r := fx.tick(); r.Handoff["builder"] == "" {
		t.Fatalf("no hand-off asked: %+v", r.Handoff)
	}
	fx.clk.Add(time.Minute)
	fx.status("builder", "idle") // busy came and went between two passes
	fx.tick()
	if as := fx.state(); !as.Since.Equal(fx.clk.Now()) {
		t.Errorf("idle since %s, now %s", as.Since, fx.clk.Now())
	}
}

// The lifetime counts from the request, not from the end of a long answer.
func TestLifetimeCountsFromTheRequest(t *testing.T) {
	fx := warmSetup(t, warmerOn, time.Hour)
	last := &fx.turns[len(fx.turns)-1]
	last.Began = last.Time.Add(-20 * time.Minute)
	if fx.beat(34*time.Minute) != 0 || fx.beat(time.Minute) != 1 {
		t.Error("not 55 minutes after the request")
	}
}

func TestSetLifetimeWins(t *testing.T) {
	fx := warmSetup(t, warmerOn+"[endpoints.anthropic]\ncache_life = \"20m\"\n", time.Hour)
	if fx.beat(18*time.Minute) != 0 || fx.beat(20*time.Second) != 1 {
		t.Error("not by the endpoint's 20m")
	}
	fx = warmSetup(t, warmerOn+"[endpoints.anthropic]\ncache_life = \"20m\"\n[[agent]]\nname = \"builder\"\ncache_life = \"10m\"\n", 0)
	if fx.beat(8*time.Minute) != 0 || fx.beat(time.Minute) != 1 {
		t.Error("not by the agent's 10m")
	}
}

// Claude Code goes by the cache it has, whatever cache_life says; only an unknown one is taken from there.
func TestIdleCompactionGoesByTheRealCache(t *testing.T) {
	for _, x := range []struct {
		real, set string
		life      time.Duration
		want      int
	}{{"1h", "55m", time.Hour, 0}, {"unknown", "1h", 0, 0}, {"5m", "1h", 5 * time.Minute, 1}} {
		fx := warmSetup(t, warmerOn+"[endpoints.anthropic]\ncache_life = \""+x.set+"\"\n", x.life)
		fx.used(250_000)
		set, err := time.ParseDuration(x.set)
		if err != nil {
			t.Fatal(err)
		}
		if n := fx.beat(set - time.Minute); n != x.want {
			t.Errorf("cache %s, cache_life %s: %d heartbeats, want %d", x.real, x.set, n, x.want)
		}
	}
}

// Where the warmer is on but can't work, the human is told, once.
func TestWarmerThatCantIsSaidOnce(t *testing.T) {
	for name, x := range map[string]struct {
		cfg  string
		life time.Duration
		want string
	}{
		"no lifetime":      {warmerOn, 0, "cache_life"},
		"margin":           {warmerOn + "margin = \"6m\"\n", 5 * time.Minute, "margin"},
		"min above Claude": {warmerOn + "min_context = 300000\n", time.Hour, "min_context"},
		"runtime":          {warmerOn + "[[agent]]\nname = \"builder\"\nruntime = \"shell\"\n", time.Hour, "runtime shell"},
	} {
		t.Run(name, func(t *testing.T) {
			fx := warmSetup(t, x.cfg, x.life)
			if fx.beat(4*time.Minute)+fx.beat(52*time.Minute) != 0 {
				t.Fatal("a heartbeat went out")
			}
			fx.w = func(old *Watcher) *Watcher { // a watcher started again remembers it
				w := fx.newWatcher()
				w.Usage, w.Tasks, w.IdleAfter = old.Usage, old.Tasks, old.IdleAfter
				return w
			}(fx.w)
			fx.tick()
			ms := fx.humanMail()
			if len(ms) != 1 || !strings.Contains(ms[0].Subject, "builder") || !strings.Contains(ms[0].Body, x.want) {
				t.Fatalf("mail to the human: %+v", ms)
			}
		})
	}
}

// A heartbeat isn't a runaway agent, however large the context it reads.
func TestHeartbeatsDontBurn(t *testing.T) {
	fx := warmSetup(t, warmerOn, 5*time.Minute)
	fx.w.BurnAlert, fx.w.BurnFor = 1000, time.Second
	fx.turns[len(fx.turns)-1].Time = fx.clk.Now().Add(-time.Hour)
	for range 5 {
		fx.turns = append(fx.turns, usage.Turn{Agent: "builder", Time: fx.clk.Now(), CacheRead: 80_000, Wake: usage.Heartbeat})
		if r := fx.tick(); len(r.Burning) != 0 {
			t.Fatal("reported as burning")
		}
		fx.clk.Add(time.Minute)
	}
}

// T-45: a hand-off asked for while a heartbeat's answer is still to come: that answer isn't the answer
// to the request, so notes written before the request don't count yet.
func TestHeartbeatIsNoHandoffAnswer(t *testing.T) {
	fx := warmSetup(t, warmerOn, 5*time.Minute)
	if fx.beat(4*time.Minute) != 1 {
		t.Fatal("no heartbeat")
	}
	fx.clk.Add(time.Second)
	fx.writeNotes("builder", "hand-off\n")
	fx.clk.Add(time.Second)
	fx.clk.Add(lineWait) // until then nothing is typed after the heartbeat (D251)
	fx.w.ContextHandoff, fx.w.ContextWindow = 50, func(string) int64 { return 100_000 }
	if r := fx.tick(); r.Handoff["builder"] == "" {
		t.Fatalf("no hand-off asked: %+v", r.Handoff)
	}
	before := fx.session("builder")
	fx.clk.Add(time.Second)
	fx.answer(true) // the heartbeat's
	if fx.session("builder") != before {
		t.Fatal("restarted on the heartbeat's answer")
	}
	fx.writeNotes("builder", "hand-off, looked at again\n")
	fx.clk.Add(time.Second)
	fx.answer(true)
	if fx.session("builder") == before {
		t.Fatal("not restarted once the notes changed")
	}
}

// onPi is a builder on pi, with an endpoint of the LAN and a hosted one.
func onPi(model string) (cfg string, before func(*warmFixture)) {
	return "[[agent]]\nname = \"builder\"\nruntime = \"pi\"\nmodel = \"" + model + "\"\n", func(fx *warmFixture) {
		fx.t.Helper()
		fx.m.PiHome = fx.t.TempDir()
		if err := os.WriteFile(filepath.Join(fx.m.PiHome, "models.json"), []byte(`{"providers":{"vllm":{"baseUrl":"http://192.168.1.20:8000/v1"}}}`), 0o644); err != nil {
			fx.t.Fatal(err)
		}
		fx.f.Screens["aw-builder"] = " ok\n\n" + piInput
	}
}

const piInput = "\x1b[38;5;6m──────────\n\x1b[7m\x1b[39m \x1b[0m\n\x1b[38;5;6m──────────\n~/work\n0.0%/131k (auto)\n"

// T-46 (D252): pi's transcript seldom says how long a cache lives, so aw.toml does, for each provider.
func TestPiHeartbeat(t *testing.T) {
	const lives = warmerOn + "[endpoints.openai]\ncache_life = \"30m\"\n[endpoints.other]\ncache_life = \"10m\"\n[endpoints.vllm]\ncache_life = \"1h\"\n"
	for _, x := range []struct {
		model    string
		tooEarly time.Duration // the margin is a twelfth of the lifetime
	}{{"openai/gpt", 27 * time.Minute}, {"other/m", 8*time.Minute + 59*time.Second}, {"vllm/qwen", 54 * time.Minute}} {
		t.Run(x.model, func(t *testing.T) {
			cfg, before := onPi(x.model)
			fx := warmSetup(t, lives+cfg, 0, before)
			if fx.beat(x.tooEarly) != 0 {
				t.Fatal("too early")
			}
			if fx.beat(time.Minute) != 1 {
				t.Fatal("no heartbeat")
			}
			lines := fx.f.Sent["aw-builder"]
			if !strings.Contains(lines[len(lines)-1], "Heartbeat from the aw watcher") {
				t.Errorf("typed %q", lines)
			}
			fx.answer(true)
			if fx.state().Beats != 1 || len(fx.humanMail()) != 0 {
				t.Errorf("%d in a row, mail %v", fx.state().Beats, fx.humanMail())
			}
		})
	}
}

func TestNoPiHeartbeat(t *testing.T) {
	const vllm = "[endpoints.vllm]\ncache_life = \"1h\"\n"
	for name, x := range map[string]struct {
		cfg string
		do  func(*warmFixture)
	}{
		"another agent works there": {warmerOn + vllm, func(fx *warmFixture) { // a local endpoint has 1 slot by default
			fx.w.OtherBusy = func() map[string]int { return map[string]int{"vllm": 1} }
		}},
		"text typed": {warmerOn + vllm, func(fx *warmFixture) {
			fx.f.Screens["aw-builder"] = strings.Replace(piInput, "\x1b[7m", "wait\x1b[7m", 1)
		}},
		"off for the provider": {warmerOn + vllm + "[endpoints.vllm.cache_warmer]\non = false\n", nil},
		"pi used the cache itself": {warmerOn + vllm, func(fx *warmFixture) {
			fx.turns[len(fx.turns)-1].Warmed = fx.clk.Now().Add(30 * time.Minute)
		}},
	} {
		t.Run(name, func(t *testing.T) {
			cfg, before := onPi("vllm/qwen")
			fx := warmSetup(t, x.cfg+cfg, 0, before)
			if x.do != nil {
				x.do(fx)
			}
			if fx.beat(56*time.Minute) != 0 {
				t.Fatal("a heartbeat went out")
			}
			if ms := fx.humanMail(); len(ms) != 0 {
				t.Errorf("mail to the human: %+v", ms[0])
			}
			switch name {
			case "another agent works there": // it waits, and goes when there is room
				fx.w.OtherBusy = nil
				if fx.beat(time.Minute) != 1 {
					t.Error("none once there was room")
				}
			case "pi used the cache itself":
				if fx.beat(30*time.Minute) != 1 {
					t.Error("none before the end of the lifetime that pi began")
				}
			}
		})
	}
}

// Without a lifetime nothing is typed. For a local server that is as it should be, and the mail says so.
func TestPiWithoutLifetime(t *testing.T) {
	for model, local := range map[string]bool{"vllm/qwen": true, "openai/gpt": false} {
		cfg, before := onPi(model)
		fx := warmSetup(t, warmerOn+cfg, 0, before)
		if fx.beat(4*time.Minute)+fx.beat(50*time.Minute) != 0 {
			t.Fatalf("%s: a heartbeat went out", model)
		}
		ms := fx.humanMail()
		if len(ms) != 1 || !strings.Contains(ms[0].Body, "cache_life") || strings.Contains(ms[0].Body, "local server") != local {
			t.Errorf("%s: mail %+v", model, ms)
		}
	}
}
