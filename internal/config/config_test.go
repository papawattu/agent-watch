package config

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"agent-watch/internal/persona"
)

func personas(t *testing.T) map[string]*persona.Persona {
	t.Helper()
	ps, err := persona.Builtins()
	if err != nil {
		t.Fatal(err)
	}
	return ps
}

func parse(t *testing.T, doc string) *Config {
	t.Helper()
	c, err := Parse([]byte(doc), personas(t))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	return c
}

func agentNames(c *Config) string {
	var n []string
	for _, a := range c.Agents {
		n = append(n, a.Name)
	}
	return strings.Join(n, ",")
}

// C1
func TestDefaults(t *testing.T) {
	c := parse(t, "")
	if c.Settings.PollMS != 500 || c.Settings.Nudge != "idle" || c.Settings.MaxHops != 10 || c.Settings.IntegrationBranch != "main" ||
		c.Settings.RateLimit != 20 {
		t.Fatalf("defaults: %+v", c.Settings)
	}
}

// C2
func TestTeamExpansion(t *testing.T) {
	c := parse(t, `
[team]
orchestrator = 1
builder = 2
qa = 0
reviewer = 1
`)
	if got := agentNames(c); got != "builder-1,builder-2,orchestrator,reviewer" {
		t.Fatalf("agents = %s", got)
	}
	a, ok := c.Agent("builder-2")
	if !ok || a.Persona.Name != "builder" {
		t.Fatalf("builder-2: %+v", a)
	}
}

// C3 + C6 + C9
func TestAgentOverridesAndAdditions(t *testing.T) {
	c := parse(t, `
[team]
builder = 2

[[agent]]
name = "builder-1"
cwd = "./web"
model = "claude-opus-5-5"

[[agent]]
name = "builder-ui"
persona = "builder"
`)
	if got := agentNames(c); got != "builder-1,builder-2,builder-ui" {
		t.Fatalf("agents = %s", got)
	}
	b1, _ := c.Agent("builder-1")
	if b1.Cwd != "./web" || b1.Model != "claude-opus-5-5" || b1.Persona.Name != "builder" {
		t.Fatalf("override: %+v", b1)
	}
	b2, _ := c.Agent("builder-2")
	if b2.Model != b2.Persona.Model || b2.Cwd != "." {
		t.Fatalf("defaults from persona: model=%q cwd=%q", b2.Model, b2.Cwd)
	}
}

// C3b, C4, C5, C8
func TestConfigErrors(t *testing.T) {
	cases := map[string]struct{ doc, mention string }{
		"new agent without persona": {"[[agent]]\nname = \"x\"\n", "persona"},
		"unknown persona in team":   {"[team]\nwizard = 1\n", "wizard"},
		"unknown persona in agent":  {"[[agent]]\nname = \"x\"\npersona = \"wizard\"\n", "wizard"},
		"duplicate agent":           {"[[agent]]\nname = \"x\"\npersona = \"qa\"\n[[agent]]\nname = \"x\"\npersona = \"qa\"\n", "duplicate"},
		"reserved name":             {"[[agent]]\nname = \"human\"\npersona = \"qa\"\n", "human"},
		"path name":                 {"[[agent]]\nname = \"a/b\"\npersona = \"qa\"\n", "a/b"},
		"unknown key":               {"[teams]\nqa = 1\n", "teams"},
		"negative count":            {"[team]\nqa = -1\n", "qa"},
		"persona conflicts w/ team": {"[team]\nqa = 1\n[[agent]]\nname = \"qa\"\npersona = \"builder\"\n", "conflicts"},
	}
	for name, tc := range cases {
		_, err := Parse([]byte(tc.doc), personas(t))
		if err == nil || !strings.Contains(err.Error(), tc.mention) {
			t.Errorf("%s: want error mentioning %q, got %v", name, tc.mention, err)
		}
	}
}

// C7
func TestDirectory(t *testing.T) {
	c := parse(t, "[team]\nbuilder = 2\nreviewer = 1\n")
	got, err := c.Directory().Resolve("reviewer", []string{"@builder"})
	if err != nil || strings.Join(got, ",") != "builder-1,builder-2" {
		t.Fatalf("directory: %v %v", got, err)
	}
}

func TestLoadFile(t *testing.T) {
	p := filepath.Join(t.TempDir(), "aw.toml")
	os.WriteFile(p, []byte("[settings]\nproject = \"acme\"\n[team]\nqa = 1\n"), 0o644)
	c, err := Load(p, personas(t))
	if err != nil || c.Settings.Project != "acme" || agentNames(c) != "qa" {
		t.Fatalf("Load: %+v %v", c, err)
	}
	if _, err := Load(filepath.Join(t.TempDir(), "nope.toml"), personas(t)); err == nil {
		t.Fatal("missing file should error")
	}
}

// W7 + W7c: allow_from matches agent name, persona, or *; human and watcher always send; human always receives.
func TestPolicy(t *testing.T) {
	c := parse(t, "[team]\nbuilder = 2\nreviewer = 1\nqa = 1\ndevops = 1\narchitect = 1\norchestrator = 1\nproduct-owner = 1\n")
	allowed := [][2]string{
		{"orchestrator", "builder-1"}, // builder allow_from lists orchestrator (agent name == persona name)
		{"qa", "builder-2"},           // by persona
		{"builder-2", "reviewer"},     // reviewer allows persona "builder"
		{"devops", "architect"},       // architect allows *
		{"human", "product-owner"},    // human always sends
		{"watcher", "reviewer"},       // watcher always sends
		{"builder-1", "human"},        // human always receives
	}
	for _, p := range allowed {
		if err := c.Policy(p[0], p[1]); err != nil {
			t.Errorf("%s -> %s should be allowed: %v", p[0], p[1], err)
		}
	}
	refused := [][2]string{
		{"devops", "reviewer"},         // not in reviewer allow_from (devops -> builder is allowed since D19)
		{"builder-1", "product-owner"}, // product-owner: human, orchestrator, architect, qa
		{"ghost", "architect"},         // unknown sender, even with *
	}
	for _, p := range refused {
		err := c.Policy(p[0], p[1])
		if err == nil || !strings.Contains(err.Error(), p[0]) || !strings.Contains(err.Error(), p[1]) {
			t.Errorf("%s -> %s should be refused with both names in the error, got %v", p[0], p[1], err)
		}
	}
}

// H3 (D29): aw.toml model/cmd can't override a persona with several harnesses.
func TestOverrideNeedsSingleHarness(t *testing.T) {
	ps, err := persona.Builtins()
	if err != nil {
		t.Fatal(err)
	}
	two, err := persona.Parse([]byte("---\nname: picky\nharnesses:\n  - runtime: pi\n    model: vllm/q\n  - runtime: claude-code\n---\nb\n"))
	if err != nil {
		t.Fatal(err)
	}
	ps["picky"] = two
	for _, key := range []string{"model", "cmd"} {
		_, err := Parse([]byte("[[agent]]\nname = \"p\"\npersona = \"picky\"\n"+key+" = \"x\"\n"), ps)
		if err == nil || !strings.Contains(err.Error(), "agent p") || !strings.Contains(err.Error(), key+" needs a single harness") {
			t.Errorf("%s: want refusal naming agent p and %s, got %v", key, key, err)
		}
	}
	if _, err := Parse([]byte("[[agent]]\nname = \"p\"\npersona = \"picky\"\ncwd = \"web\"\n"), ps); err != nil {
		t.Fatalf("other overrides still work: %v", err)
	}
}

// C1 (cycle 13, D55): the keep-working timings.
func TestKeepWorkingSettings(t *testing.T) {
	s := parse(t, "").Settings
	got := []time.Duration{s.IdleAfter.D, s.RemindAfter.D, s.BusyStall.D, s.StallCheck.D, s.WaitingAlert.D, s.TaskStale.D}
	want := []time.Duration{3 * time.Minute, 15 * time.Minute, 20 * time.Minute, time.Minute, 5 * time.Minute, time.Hour}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("defaults: got %v, want %v", got, want)
		}
	}
	if s.MaxReminders == nil || *s.MaxReminders != 2 {
		t.Fatalf("max_reminders default: %v", s.MaxReminders)
	}
	s = parse(t, "[settings]\nidle_after = \"90s\"\nremind_after = \"1h\"\nmax_reminders = 0\nbusy_stall = \"2m\"\n"+
		"stall_check = \"10s\"\nwaiting_alert = \"30s\"\ntask_stale = \"2h30m\"\n").Settings
	got = []time.Duration{s.IdleAfter.D, s.RemindAfter.D, s.BusyStall.D, s.StallCheck.D, s.WaitingAlert.D, s.TaskStale.D}
	want = []time.Duration{90 * time.Second, time.Hour, 2 * time.Minute, 10 * time.Second, 30 * time.Second, 150 * time.Minute}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("explicit: got %v, want %v", got, want)
		}
	}
	if s.MaxReminders == nil || *s.MaxReminders != 0 {
		t.Fatalf("max_reminders = 0 must be kept, got %v", s.MaxReminders)
	}
	for _, bad := range []string{"idle_after = \"soon\"", "task_stale = \"-5m\"", "max_reminders = -1"} {
		key := strings.Fields(bad)[0]
		if _, err := Parse([]byte("[settings]\n"+bad+"\n"), personas(t)); err == nil || !strings.Contains(err.Error(), key) {
			t.Errorf("%s: want error naming %s, got %v", bad, key, err)
		}
	}
}

// D218: how many of a mailbox's messages the TUI lists; 0 is all of them.
func TestMailListCap(t *testing.T) {
	for doc, want := range map[string]int{"": 2000, "[settings]\nmail_list_cap = 50\n": 50, "[settings]\nmail_list_cap = 0\n": 0} {
		if got := *parse(t, doc).Settings.MailListCap; got != want {
			t.Errorf("%q: %d, want %d", doc, got, want)
		}
	}
	if _, err := Parse([]byte("[settings]\nmail_list_cap = -1\n"), personas(t)); err == nil || !strings.Contains(err.Error(), "mail_list_cap") {
		t.Errorf("-1: %v", err)
	}
}

// C2 (D71): [prices] per model, USD per million tokens.
func TestPrices(t *testing.T) {
	c, err := Parse([]byte("[prices.\"claude-opus-5-5\"]\ninput = 5\noutput = 25\ncache_write = 6.25\ncache_read = 0.5\n"), personas(t))
	if err != nil {
		t.Fatal(err)
	}
	if p := c.Prices["claude-opus-5-5"]; p.Input != 5 || p.Output != 25 || p.CacheWrite != 6.25 || p.CacheRead != 0.5 {
		t.Fatalf("prices: %+v", c.Prices)
	}
	for _, bad := range []string{
		"[prices.m]\ninput = -1\n",
		"[prices.m]\ninputs = 1\n",
	} {
		if _, err := Parse([]byte(bad), personas(t)); err == nil {
			t.Errorf("want an error for %q", bad)
		}
	}
	if c, _ := Parse(nil, personas(t)); len(c.Prices) != 0 {
		t.Errorf("no prices by default: %+v", c.Prices)
	}
}

// B3 (D77): budget settings.
func TestBudgetSettings(t *testing.T) {
	c := parse(t, "[settings]\ndaily_budget = 20.5\nburn_alert = 50000\nburn_for = \"10m\"\n")
	if s := c.Settings; s.DailyBudget != 20.5 || s.BurnAlert != 50000 || s.BurnFor.D != 10*time.Minute {
		t.Fatalf("settings: %+v", s)
	}
	for _, bad := range []string{"[settings]\ndaily_budget = -1\n", "[settings]\nburn_alert = -5\n"} {
		if _, err := Parse([]byte(bad), personas(t)); err == nil {
			t.Errorf("want an error for %q", bad)
		}
	}
}

// C1 (cycle 19, D86)
func TestUISettings(t *testing.T) {
	c := parse(t, "[team]\norchestrator = 1\n[ui]\nrefresh_ms = 250\ndefault_view = \"tasks\"\nfavorites = [\"orchestrator\"]\nheadless = true\nlogoless = true\ncrumbsless = true\n")
	u := c.UI
	if u.RefreshMS != 250 || u.DefaultView != "tasks" || strings.Join(u.Favorites, ",") != "orchestrator" || !u.Headless || !u.Logoless || !u.Crumbsless {
		t.Fatalf("ui: %+v", u)
	}
	if c := parse(t, "[team]\norchestrator = 1\n"); c.UI.RefreshMS != 1000 {
		t.Fatalf("default refresh: %d", c.UI.RefreshMS)
	}
	// D220: the numbers with or without quotes.
	for doc, want := range map[string]ColorProfile{"": "auto", "color_profile = \"auto\"\n": "auto", "color_profile = \"truecolor\"\n": "truecolor",
		"color_profile = \"256\"\n": "256", "color_profile = 16\n": "16", "color_profile = \"ascii\"\n": "ascii"} {
		if c := parse(t, "[team]\norchestrator = 1\n[ui]\n"+doc); c.UI.ColorProfile != want {
			t.Errorf("%q: color_profile %q, want %q", doc, c.UI.ColorProfile, want)
		}
	}
	// D222: the ACTIVITY meters.
	if u := parse(t, "[team]\norchestrator = 1\n").UI; u.ActivityWindow != "1h" || u.ActivityScale != "peak" {
		t.Errorf("activity defaults: %q %q", u.ActivityWindow, u.ActivityScale)
	}
	if u := parse(t, "[team]\norchestrator = 1\n[ui]\nactivity_window = \"24h\"\nactivity_scale = \"burn\"\n").UI; u.ActivityWindow != "24h" || u.ActivityScale != "burn" {
		t.Errorf("activity: %q %q", u.ActivityWindow, u.ActivityScale)
	}
	// D224: where they are shown.
	for doc, want := range map[string]string{"": "auto", "activity = \"auto\"\n": "auto", "activity = \"column\"\n": "column", "activity = \"panel\"\n": "panel", "activity = \"off\"\n": "off"} {
		if u := parse(t, "[team]\norchestrator = 1\n[ui]\n"+doc).UI; u.Activity != want {
			t.Errorf("%q: activity %q, want %q", doc, u.Activity, want)
		}
	}
	// D237: the task list, and the settings and the view of the timeline that was there before.
	for doc, want := range map[string]string{"": "auto", "task_list = \"auto\"\n": "auto", "task_list = \"off\"\n": "off",
		"timeline = \"auto\"\n": "auto", "timeline = \"off\"\ntimeline_window = \"7d\"\n": "off", "timeline = \"off\"\ntask_list = \"auto\"\n": "auto"} {
		if u := parse(t, "[team]\norchestrator = 1\n[ui]\n"+doc).UI; u.TaskList != want {
			t.Errorf("%q: task_list %q, want %q", doc, u.TaskList, want)
		}
	}
	for _, view := range []string{"timeline", "tl"} {
		if u := parse(t, "[team]\norchestrator = 1\n[ui]\ndefault_view = \""+view+"\"\n").UI; u.DefaultView != "" {
			t.Errorf("default_view %s: %q, want :agents", view, u.DefaultView)
		}
	}
	// D260: the built-in theme.
	for doc, want := range map[string]string{"": "dark", "theme = \"dark\"\n": "dark", "theme = \"light\"\n": "light", "theme = \"high-contrast\"\n": "high-contrast"} {
		if u := parse(t, "[team]\norchestrator = 1\n[ui]\n"+doc).UI; u.Theme != want {
			t.Errorf("%q: theme %q, want %q", doc, u.Theme, want)
		}
	}
	for bad, mention := range map[string]string{
		"[ui]\ntheme = \"Light\"\n":        `theme: "Light" is not dark, light or high-contrast`,
		"[ui]\ntask_list = \"on\"\n":       "task_list",
		"[ui]\ntimeline = \"on\"\n":        "timeline",
		"[ui]\nactivity = \"side\"\n":      "activity",
		"[ui]\nactivity_window = \"2h\"\n": "activity_window",
		"[ui]\nactivity_scale = \"max\"\n": "activity_scale",
		"[ui]\ncolor_profile = \"88\"\n":   "color_profile",
		"[ui]\nrefresh_ms = 50\n":          "refresh_ms",
		"[ui]\nfavorites = [\"nobody\"]\n": "nobody",
	} {
		if _, err := Parse([]byte("[team]\norchestrator = 1\n"+bad), personas(t)); err == nil || !strings.Contains(err.Error(), mention) {
			t.Errorf("%q: want an error naming %q, got %v", bad, mention, err)
		}
	}
}

// C1 (cycle 21, D95)
func TestCoxswainSettings(t *testing.T) {
	if c := parse(t, "[team]\norchestrator = 1\n"); c.Coxswain != nil {
		t.Fatal("no section: off")
	}
	c := parse(t, "[team]\norchestrator = 1\n[coxswain]\ncontext = \"kind-coxswain\"\nnamespaces = [\"samples\"]\n")
	x := c.Coxswain
	if x == nil || x.Context != "kind-coxswain" || strings.Join(x.Namespaces, ",") != "samples" || x.Poll.D != 15*time.Second ||
		x.Kubectl != "kubectl" || x.Cox != "kubectl-cox" || strings.Join(x.Alert, ",") != "approval,failed,paused,suspicious" ||
		x.MaxLoops != 1 || x.MaxRounds != 2 || x.LoopRetention.D != 24*time.Hour || x.LoopStall.D != 30*time.Minute ||
		x.MaxRestarts != 3 || x.PollTimeout.D != 10*time.Second {
		t.Fatalf("defaults: %+v", x)
	}
	if c := parse(t, "[team]\norchestrator = 1\n[coxswain]\ncontext = \"k\"\npoll_timeout = \"3s\"\n"); c.Coxswain.PollTimeout.D != 3*time.Second { // D213
		t.Fatalf("poll_timeout: %+v", c.Coxswain)
	}
	if c := parse(t, "[team]\norchestrator = 1\n[coxswain]\ncontext = \"k\"\nloop_stall = \"1h\"\nloop_retention = \"2h\"\n"); c.Coxswain.LoopStall.D != time.Hour ||
		c.Coxswain.LoopRetention.D != 2*time.Hour {
		t.Fatalf("loop_stall/loop_retention: %+v", c.Coxswain)
	}

	if x := c.Coxswain; x.FoldMail == nil || !*x.FoldMail { // D156: fold_mail defaults on when unset
		t.Fatalf("fold_mail default: %+v", x.FoldMail)
	}
	if c := parse(t, "[team]\norchestrator = 1\n[coxswain]\ncontext = \"k\"\nfold_mail = false\n"); c.Coxswain.FoldMail == nil || *c.Coxswain.FoldMail {
		t.Fatalf("fold_mail = false should be false: %+v", c.Coxswain.FoldMail)
	}
	c = parse(t, "[team]\norchestrator = 1\n[coxswain]\ncontext = \"k\"\nalert = [\"approval\"]\npoll = \"1m\"\n")
	if strings.Join(c.Coxswain.Alert, ",") != "approval" || c.Coxswain.Poll.D != time.Minute {
		t.Fatalf("set: %+v", c.Coxswain)
	}
	for bad, mention := range map[string]string{
		"[coxswain]\nnamespaces = [\"x\"]\n":             "context",
		"[coxswain]\ncontext = \"k\"\nalert = [\"x\"]\n": "x",
	} {
		if _, err := Parse([]byte("[team]\norchestrator = 1\n"+bad), personas(t)); err == nil || !strings.Contains(err.Error(), mention) {
			t.Errorf("%q: want an error naming %q, got %v", bad, mention, err)
		}
	}
}

// R1 (cycle 24, D105)
func TestRemoteAgent(t *testing.T) {
	cox := "[coxswain]\ncontext = \"kc\"\nrepo = \"http://gitea/x.git\"\ngit_remote = \"cox\"\nnamespaces = [\"aw\"]\n"
	c := parse(t, "[team]\norchestrator = 1\n[[agent]]\nname = \"cox-builder-1\"\npersona = \"builder\"\nruntime = \"coxswain\"\n"+cox)
	a, ok := c.Agent("cox-builder-1")
	if !ok || !a.Remote() || a.Template != "builder" || a.Runtime != "coxswain" {
		t.Fatalf("agent: %+v", a)
	}
	if o, _ := c.Agent("orchestrator"); o.Remote() {
		t.Fatal("a local agent is remote")
	}
	for doc, mention := range map[string]string{
		"[[agent]]\nname = \"c\"\npersona = \"builder\"\nruntime = \"coxswain\"\n":                                                                 "[coxswain]",
		"[[agent]]\nname = \"c\"\npersona = \"builder\"\nruntime = \"coxswain\"\n[coxswain]\ncontext = \"kc\"\ngit_remote = \"o\"\n":               "repo",
		"[[agent]]\nname = \"c\"\npersona = \"builder\"\nruntime = \"coxswain\"\n[coxswain]\ncontext = \"kc\"\nrepo = \"r\"\ngit_remote = \"o\"\n": "namespaces",
		"[[agent]]\nname = \"c\"\npersona = \"builder\"\nruntime = \"codex\"\n":                                                                    "codex",
	} {
		if _, err := Parse([]byte("[team]\norchestrator = 1\n"+doc), personas(t)); err == nil || !strings.Contains(err.Error(), mention) {
			t.Errorf("%q: want an error naming %q, got %v", doc, mention, err)
		}
	}
}

// H4 (D131): context hand-off settings.
func TestHandoffSettings(t *testing.T) {
	c := parse(t, "")
	if s := c.Settings; s.ContextHandoff == nil || *s.ContextHandoff != 80 || s.HandoffWait.D != 15*time.Minute || len(c.ContextWindows) != 0 {
		t.Fatalf("defaults: %+v %v", s, c.ContextWindows)
	}
	c = parse(t, "[settings]\ncontext_handoff = 0\nhandoff_wait = \"5m\"\n[context_windows]\n\"vllm/qwen3.8-27b\" = 65536\n")
	if s := c.Settings; *s.ContextHandoff != 0 || s.HandoffWait.D != 5*time.Minute || c.ContextWindows["vllm/qwen3.8-27b"] != 65536 {
		t.Fatalf("set: %+v %v", s, c.ContextWindows)
	}
	for _, bad := range []string{"[settings]\ncontext_handoff = -1\n", "[settings]\ncontext_handoff = 100\n", "[context_windows]\nm = 0\n"} {
		if _, err := Parse([]byte(bad), personas(t)); err == nil {
			t.Errorf("want an error for %q", bad)
		}
	}
}

// P0 (D151): endpoints and pools.
func TestEndpointsAndPools(t *testing.T) {
	c := parse(t, "[endpoints.vllm]\nslots = 2\n[endpoints.anthropic]\nslots = 0\n[endpoints.vllm-pi6]\n"+
		"[pools]\nqwen = [\"vllm/qwen3.8-27b\", \"vllm-pi6/qwen3.8-27b\"]\n")
	if e := c.Endpoints["vllm"]; e.Slots == nil || *e.Slots != 2 {
		t.Fatalf("vllm: %+v", c.Endpoints)
	}
	if e := c.Endpoints["anthropic"]; e.Slots == nil || *e.Slots != 0 {
		t.Fatalf("explicit 0 is kept: %+v", c.Endpoints)
	}
	if e, ok := c.Endpoints["vllm-pi6"]; !ok || e.Slots != nil {
		t.Fatalf("an entry without slots: %+v", c.Endpoints)
	}
	if p := c.Pools["qwen"]; len(p) != 2 || p[1] != "vllm-pi6/qwen3.8-27b" {
		t.Fatalf("pools: %+v", c.Pools)
	}
	for bad, want := range map[string]string{
		"[endpoints.vllm]\nslots = -1\n":             "slots",
		"[endpoints.vllm]\nslot = 1\n":               "unknown keys",
		"[pools]\nqwen = []\n":                       "no members",
		"[pools]\nqwen = [\"qwen3.8-27b\"]\n":        "provider/model",
		"[pools]\nqwen = [\"vllm/a\", \"vllm/a\"]\n": "twice",
	} {
		if _, err := Parse([]byte(bad), personas(t)); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: want an error with %q, got %v", bad, want, err)
		}
	}
}

// R1 (D154): [run] takes what it leaves out from [coxswain], and needs an image and a cluster.
func TestRunSettings(t *testing.T) {
	if c := parse(t, "[team]\norchestrator = 1\n"); c.Run != nil {
		t.Fatal("no section: off")
	}
	cox := "[coxswain]\ncontext = \"homelab\"\nnamespaces = [\"aw-x\", \"other\"]\nrepo = \"https://g/r.git\"\ngit_remote = \"origin\"\ngit_secret = \"git-cred\"\n"
	c := parse(t, "[team]\norchestrator = 1\n"+cox+"[run]\nimage = \"golang:1.26\"\n")
	r := c.Run
	if r == nil || r.Image != "golang:1.26" || r.Context != "homelab" || r.Namespace != "aw-x" || r.Repo != "https://g/r.git" ||
		r.GitRemote != "origin" || r.GitSecret != "git-cred" || r.Timeout.D != 30*time.Minute || r.Kubectl != "kubectl" ||
		r.GitImage != "alpine/git" || r.CPU != "" || r.Memory != "" {
		t.Fatalf("defaults: %+v", r)
	}
	c = parse(t, "[team]\norchestrator = 1\n"+cox+"[run]\nimage = \"i\"\ncontext = \"c2\"\nnamespace = \"n2\"\nrepo = \"r2\"\n"+
		"git_remote = \"up\"\ngit_secret = \"s2\"\ngit_image = \"g2\"\ncpu = \"4\"\nmemory = \"8Gi\"\ntimeout = \"1h\"\nkubectl = \"k2\"\n")
	if r = c.Run; r.Context != "c2" || r.Namespace != "n2" || r.Repo != "r2" || r.GitRemote != "up" || r.GitSecret != "s2" ||
		r.GitImage != "g2" || r.CPU != "4" || r.Memory != "8Gi" || r.Timeout.D != time.Hour || r.Kubectl != "k2" {
		t.Fatalf("set: %+v", r)
	}
	if r := parse(t, "[team]\norchestrator = 1\n[run]\nimage = \"i\"\ncontext = \"c\"\nnamespace = \"n\"\nrepo = \"r\"\ngit_remote = \"o\"\n").Run; r.GitSecret != "" {
		t.Fatalf("without [coxswain]: %+v", r)
	}
	for bad, mention := range map[string]string{
		cox + "[run]\n": "image",
		"[run]\nimage = \"i\"\nnamespace = \"n\"\nrepo = \"r\"\ngit_remote = \"o\"\n":    "context",
		"[run]\nimage = \"i\"\ncontext = \"c\"\nrepo = \"r\"\ngit_remote = \"o\"\n":      "namespace",
		"[run]\nimage = \"i\"\ncontext = \"c\"\nnamespace = \"n\"\ngit_remote = \"o\"\n": "repo",
		"[run]\nimage = \"i\"\ncontext = \"c\"\nnamespace = \"n\"\nrepo = \"r\"\n":       "git_remote",
	} {
		if _, err := Parse([]byte("[team]\norchestrator = 1\n"+bad), personas(t)); err == nil || !strings.Contains(err.Error(), mention) {
			t.Fatalf("%q: want error mentioning %q, got %v", bad, mention, err)
		}
	}
}

// D170 (auto-loops A3): [auto] approve, with protected paths added to the defaults, a plan size
// limit and how long the orchestrator has to decide.
func TestAutoApprove(t *testing.T) {
	c := parse(t, "[team]\norchestrator = 1\n")
	if c.Auto.Approve != "human" || c.Auto.MaxPlanBytes != 8192 || c.Auto.ApproveWait.D != 30*time.Minute ||
		slices.Contains(c.Auto.Protect, "PLAN.md") || !slices.Contains(c.Auto.Protect, ".aw/**") { // D181: not PLAN.md
		t.Fatalf("defaults: %+v", c.Auto)
	}
	c = parse(t, "[team]\norchestrator = 1\n[auto]\napprove = \"orchestrator\"\nprotect = [\"deploy/**\"]\nmax_plan_bytes = 4096\napprove_wait = \"10m\"\n")
	if c.Auto.Approve != "orchestrator" || c.Auto.MaxPlanBytes != 4096 || c.Auto.ApproveWait.D != 10*time.Minute ||
		!slices.Contains(c.Auto.Protect, "deploy/**") || !slices.Contains(c.Auto.Protect, "go.mod") {
		t.Fatalf("set: %+v", c.Auto)
	}
	for _, bad := range []string{"approve = \"robot\"", "max_plan_bytes = -1"} {
		if _, err := Parse([]byte("[team]\norchestrator = 1\n[auto]\n"+bad+"\n"), personas(t)); err == nil {
			t.Fatalf("accepted %s", bad)
		}
	}
}

// D173 (auto-loops A4, A5): [auto] merge, with the check after merging and the accept hook; auto
// merging needs a real reviewer: a local agent whose persona may review.
func TestAutoMergeNeedsReviewer(t *testing.T) {
	c := parse(t, "[team]\norchestrator = 1\nreviewer = 1\n")
	if c.Auto.Merge != "human" || c.AutoProblem() != "" {
		t.Fatalf("default: %q %q", c.Auto.Merge, c.AutoProblem())
	}
	c = parse(t, "[team]\norchestrator = 1\nreviewer = 1\n[auto]\nmerge = \"rules\"\nafter_merge_check = \"go test ./...\"\nafter_accept = \"make install\"\n")
	if c.Auto.Merge != "rules" || c.Auto.AfterMergeCheck != "go test ./..." || c.Auto.AfterAccept != "make install" || c.AutoProblem() != "" {
		t.Fatalf("set: %+v %q", c.Auto, c.AutoProblem())
	}
	if p := parse(t, "[team]\norchestrator = 1\n[auto]\nmerge = \"rules\"\n").AutoProblem(); !strings.Contains(p, "no reviewer") {
		t.Fatalf("no reviewer: %q", p)
	}
	remote := "[team]\norchestrator = 1\n[[agent]]\nname = \"reviewer\"\npersona = \"reviewer\"\nruntime = \"coxswain\"\n" +
		"[coxswain]\ncontext = \"kc\"\nnamespaces = [\"aw\"]\nrepo = \"https://x/y.git\"\ngit_remote = \"cox\"\n[auto]\nmerge = \"rules\"\n"
	if p := parse(t, remote).AutoProblem(); !strings.Contains(p, "no reviewer") {
		t.Fatalf("a remote reviewer doesn't count: %q", p)
	}
	// D179: with review_loops it does: it reviews in Loops.
	loops := strings.Replace(remote, "git_remote = \"cox\"\n", "git_remote = \"cox\"\nreview_loops = true\n", 1)
	if c := parse(t, loops); c.AutoProblem() != "" {
		t.Fatalf("a review-Loop reviewer counts: %q", c.AutoProblem())
	} else if r, _ := c.Reviewer(); r != "reviewer" {
		t.Fatalf("reviewer %q", r)
	}
	if _, err := Parse([]byte("[team]\norchestrator = 1\n[auto]\nmerge = \"yolo\"\n"), personas(t)); err == nil {
		t.Fatal("accepted merge = yolo")
	}
}

// D177: auto mode is on when the orchestrator approves or the watcher merges.
func TestAutoOn(t *testing.T) {
	if parse(t, "[team]\norchestrator = 1\n").AutoOn() {
		t.Fatal("on by default")
	}
	for _, a := range []string{"approve = \"orchestrator\"", "merge = \"rules\""} {
		if !parse(t, "[team]\norchestrator = 1\nreviewer = 1\n[auto]\n"+a+"\n").AutoOn() {
			t.Fatalf("%s: off", a)
		}
	}
}

// D233: merged_after_push is off unless aw.toml sets it.
func TestMergedAfterPushSetting(t *testing.T) {
	if parse(t, "").Settings.MergedAfterPush || !parse(t, "[settings]\nmerged_after_push = true\n").Settings.MergedAfterPush {
		t.Fatal("merged_after_push isn't off by default, or can't be set")
	}
}

// D204: nudge_skip (default status and done) and nudge_delay (default 20s); a kind that moves a
// task, or an unknown one, is refused.
func TestNudgeSettings(t *testing.T) {
	s := parse(t, "").Settings
	if s.NudgeSkip == nil || strings.Join(*s.NudgeSkip, ",") != "status,done" || s.NudgeDelay.D != 20*time.Second {
		t.Fatalf("defaults: skip %v, delay %v", s.NudgeSkip, s.NudgeDelay.D)
	}
	if err := checkNudgeSkip(&DefaultNudgeSkip); err != nil {
		t.Fatalf("the default must not silence a task-moving kind: %v", err)
	}
	s = parse(t, "[settings]\nnudge_skip = []\nnudge_delay = \"5s\"\n").Settings
	if s.NudgeSkip == nil || len(*s.NudgeSkip) != 0 || s.NudgeDelay.D != 5*time.Second {
		t.Fatalf("explicit: skip %v, delay %v", s.NudgeSkip, s.NudgeDelay.D)
	}
	s = parse(t, "[settings]\nnudge_skip = [\"status\", \"answer\"]\n").Settings
	if strings.Join(*s.NudgeSkip, ",") != "status,answer" {
		t.Fatalf("answer may be skipped: %v", *s.NudgeSkip)
	}
	for bad, want := range map[string]string{
		"nudge_skip = [\"changes-requested\"]": "changes-requested moves a task",
		"nudge_skip = [\"task\"]":              "task moves a task",
		"nudge_skip = [\"merged\", \"done\"]":  "merged moves a task",
		"nudge_skip = [\"gossip\"]":            "unknown kind",
		"nudge_skip = [\"\"]":                  "empty kind",
		"nudge_delay = \"-1s\"":                "nudge_delay",
	} {
		_, err := Parse([]byte("[settings]\n"+bad+"\n"), personas(t))
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: want an error with %q, got %v", bad, want, err)
		}
	}
}

// D261: [auto] assign is human unless set to rules, and isn't auto mode by itself.
func TestAutoAssign(t *testing.T) {
	const team = "[team]\norchestrator = 1\n[auto]\n"
	if c := parse(t, team); c.Auto.Assign != "human" {
		t.Fatalf("default: %q", c.Auto.Assign)
	}
	if c := parse(t, team+"assign = \"rules\"\n"); c.Auto.Assign != "rules" || c.AutoOn() {
		t.Fatalf("rules: %q, auto mode %v", c.Auto.Assign, c.AutoOn())
	}
	if _, err := Parse([]byte(team+"assign = \"yolo\"\n"), personas(t)); err == nil {
		t.Fatal("accepted assign = yolo")
	}
}

// D262: dark sets assign, approve, merge and push to rules unless they are set, and needs a remote
// builder, a reviewer and a check of each merge. unprotect takes paths out of the defaults, but not .aw.
func TestDark(t *testing.T) {
	const loops = "[team]\n[[agent]]\nname = \"b\"\npersona = \"builder\"\nruntime = \"coxswain\"\n[[agent]]\nname = \"r\"\npersona = \"reviewer\"\nruntime = \"coxswain\"\n" +
		"[coxswain]\ncontext = \"kc\"\nnamespaces = [\"aw\"]\nrepo = \"https://x/y.git\"\ngit_remote = \"cox\"\n"
	const review, check = "review_loops = true\n", "before_merge_check = \"go test ./...\"\n"
	c := parse(t, loops+review+"[auto]\ndark = true\n"+check)
	if a := c.Auto; a.Assign != "rules" || a.Approve != "rules" || a.Merge != "rules" || a.Push != "rules" || a.MaxBlocked != 3 || !c.AutoOn() || c.AutoProblem() != "" {
		t.Fatalf("%+v %q", a, c.AutoProblem())
	}
	if a := parse(t, loops+review+"[auto]\ndark = true\npush = \"human\"\napprove = \"orchestrator\"\n"+check).Auto; a.Push != "human" || a.Approve != "orchestrator" || a.Merge != "rules" {
		t.Fatalf("what is set wins: %+v", a)
	}
	if a := parse(t, loops+review).Auto; a.Assign != "human" || a.Approve != "human" || a.Merge != "human" || a.Push != "human" {
		t.Fatalf("defaults: %+v", a)
	}
	for want, cfg := range map[string]string{
		"nothing checks a merge": loops + review + "[auto]\ndark = true\n",
		"no reviewer":            loops + "[auto]\ndark = true\n" + check,
		"needs a builder":        "[team]\nreviewer = 1\ndevops = 1\n[auto]\ndark = true\n" + check,
		"nobody to merge":        "[team]\nbuilder = 1\nreviewer = 1\n[auto]\ndark = true\n" + check, // D264: local
		"a merge of its work":    "[team]\nbuilder = 1\nreviewer = 1\ndevops = 1\n[auto]\ndark = true\nafter_merge_check = \"true\"\n",
	} {
		if p := parse(t, cfg).AutoProblem(); !strings.Contains(p, want) {
			t.Errorf("want %q, got %q", want, p)
		}
	}
	a := parse(t, "[team]\norchestrator = 1\n[auto]\nunprotect = [\"go.mod\", \"go.sum\"]\nprotect = [\"x\"]\n").Auto
	if slices.Contains(a.Protect, "go.mod") || slices.Contains(a.Protect, "go.sum") || !slices.Contains(a.Protect, ".aw/**") || !slices.Contains(a.Protect, "x") || !slices.Contains(DefaultProtect, "go.mod") {
		t.Fatalf("unprotect: %v, defaults %v", a.Protect, DefaultProtect)
	}
	for _, bad := range []string{`unprotect = [".aw/**"]`, `unprotect = ["nope"]`, `push = "force"`, `approve = "yolo"`, `max_blocked = -1`} {
		if _, err := Parse([]byte("[team]\norchestrator = 1\n[auto]\n"+bad+"\n"), personas(t)); err == nil {
			t.Errorf("accepted %s", bad)
		}
	}
}
