// Package config loads aw.toml and expands the team into agents.
package config

import (
	"bytes"
	"cmp"
	"fmt"
	"os"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/BurntSushi/toml"

	"agent-watch/internal/mail"
	"agent-watch/internal/names"
	"agent-watch/internal/persona"
	"agent-watch/internal/runtime"
	"agent-watch/internal/task"
	"agent-watch/internal/usage"
)

type Settings struct {
	Project           string `toml:"project"`
	PollMS            int    `toml:"poll_ms"`
	Nudge             string `toml:"nudge"` // off | idle | always
	MaxHops           int    `toml:"max_hops"`
	IntegrationBranch string `toml:"integration_branch"`
	RateLimit         int    `toml:"rate_limit"` // messages per sender per minute

	// MergedAfterPush holds a merge's merged mail, and the move to in-qa, until the integration
	// branch's remote-tracking ref has the merge (D233).
	MergedAfterPush bool `toml:"merged_after_push"`

	// Keeping agents working (D55).
	IdleAfter    Duration `toml:"idle_after"`    // idle this long with work before a work nudge
	RemindAfter  Duration `toml:"remind_after"`  // between work-nudge reminders for one task and state
	MaxReminders *int     `toml:"max_reminders"` // then escalate; nil = default, 0 is allowed
	BusyStall    Duration `toml:"busy_stall"`    // busy with an unchanged screen this long = stalled
	StallCheck   Duration `toml:"stall_check"`   // how often screens are captured for that
	WaitingAlert Duration `toml:"waiting_alert"` // at a permission prompt this long = tell the human
	TaskStale    Duration `toml:"task_stale"`    // an open, unblocked task unchanged this long = tell the orchestrator

	// Fewer wake-ups (D204): mail of these kinds, and mail where the agent is only on cc, sends no
	// 📬 (nil = status and done); and mail to an idle agent waits this long for more (default 20s).
	NudgeSkip  *[]string `toml:"nudge_skip"`
	NudgeDelay Duration  `toml:"nudge_delay"`

	// MailListCap is how many of a mailbox's messages the TUI lists, the newest; older ones it only
	// counts, until asked for more. nil = 2000; 0 = all (D218).
	MailListCap *int `toml:"mail_list_cap"`

	PlansExclude []string `toml:"plans_exclude"` // globs (relative to the project root) the plan views skip

	DailyBudget float64  `toml:"daily_budget"` // USD per day; the human is mailed once a day past it; 0 = off (D77)
	BurnAlert   int      `toml:"burn_alert"`   // tokens per minute per agent; mailed after burn_for; 0 = off
	BurnFor     Duration `toml:"burn_for"`     // default 5m

	// Context hand-off (D131): at this % of its context window a local agent is asked to write a
	// hand-off to its notes, then restarted with a fresh context. nil = 80; 0 = off.
	ContextHandoff *int     `toml:"context_handoff"`
	HandoffWait    Duration `toml:"handoff_wait"` // how long to wait for the hand-off before telling the human; default 15m
}

// Duration is a time.Duration written as a Go duration string ("3m") in aw.toml.
type Duration struct{ D time.Duration }

func (d *Duration) UnmarshalText(b []byte) error {
	v, err := time.ParseDuration(string(b))
	if err != nil {
		return err
	}
	if v <= 0 {
		return fmt.Errorf("duration %q must be positive", b)
	}
	d.D = v
	return nil
}

// Agent is one fully resolved team member.
type Agent struct {
	Name    string
	Persona *persona.Persona
	Cwd     string
	Model   string // effective model: agent override, else persona default
	Cmd     string // optional override of the runtime command
	// Runtime "coxswain" makes a remote team member: no session, each task is a Loop (D105).
	Runtime  string
	Template string // .aw/loops/<template>.yaml; default the persona's name
	// CacheLife and Warmer are this agent's own, over its endpoint's and the project's (D249).
	CacheLife time.Duration
	Warmer    CacheWarmer
}

// Remote reports whether the agent runs on coxswain rather than in tmux.
func (a Agent) Remote() bool { return a.Runtime == "coxswain" }

// Themes are the names of the TUI's built-in themes, for [ui] theme and a skin file's extends (D260).
// internal/ui has their colours.
var Themes = []string{"dark", "light", "high-contrast"}

// ThemeNames is Themes in words: dark, light or high-contrast.
func ThemeNames() string {
	last := len(Themes) - 1
	return strings.Join(Themes[:last], ", ") + " or " + Themes[last]
}

// UI is [ui] in aw.toml: how aw tui looks and starts (D86).
type UI struct {
	RefreshMS   int      `toml:"refresh_ms"`   // default 1000, at least 100
	DefaultView string   `toml:"default_view"` // a : command; checked by aw tui
	Favorites   []string `toml:"favorites"`    // agents for the number keys 2-9
	Headless    bool     `toml:"headless"`
	Logoless    bool     `toml:"logoless"`
	Crumbsless  bool     `toml:"crumbsless"`
	// The built-in theme, one of Themes (D260); default dark. A skin file's extends wins over it.
	Theme string `toml:"theme"`
	// The colours the terminal can show (D220); default auto: from NO_COLOR, COLORTERM and TERM.
	ColorProfile ColorProfile `toml:"color_profile"`
	// The ACTIVITY meters on :agents (D222): how far back they go, 15m, 1h (default), 6h or 24h, and
	// what a full bar is: the team's peak (default) or burn, [settings] burn_alert.
	Activity       string `toml:"activity"` // where: auto (default), column, panel or off (D224)
	ActivityWindow string `toml:"activity_window"`
	ActivityScale  string `toml:"activity_scale"`
	// The list of open tasks under :agents (D237): auto (default) or off.
	TaskList string `toml:"task_list"`
	// Of the timeline that was there before (D226): timeline is task_list's old name, and
	// timeline_window does nothing. A view named timeline is :agents now.
	Timeline       string `toml:"timeline"`
	TimelineWindow string `toml:"timeline_window"`
}

// ColorProfile is auto, truecolor, 256, 16 or ascii. The numbers may be written without quotes.
type ColorProfile string

func (c *ColorProfile) UnmarshalText(b []byte) error {
	switch s := string(b); s {
	case "auto", "truecolor", "256", "16", "ascii":
		*c = ColorProfile(s)
		return nil
	}
	return fmt.Errorf("color_profile: %q is not auto, truecolor, 256, 16 or ascii", b)
}

// Run is [run] in aw.toml: where aw run runs a command, as a Kubernetes Job on the cluster's
// sandbox nodes (D154). Fields left out come from [coxswain]. nil = aw run is off.
type Run struct {
	Image     string   `toml:"image"`     // required: the toolchain the command runs in
	GitImage  string   `toml:"git_image"` // the clone step's image (default alpine/git)
	Context   string   `toml:"context"`
	Namespace string   `toml:"namespace"` // default: [coxswain]'s first namespace
	Repo      string   `toml:"repo"`
	GitRemote string   `toml:"git_remote"`
	GitSecret string   `toml:"git_secret"` // a basic-auth Secret for the clone; empty = a public repo
	CPU       string   `toml:"cpu"`        // the Job's requests; empty = none
	Memory    string   `toml:"memory"`
	Timeout   Duration `toml:"timeout"` // default 30m
	Kubectl   string   `toml:"kubectl"`
}

// Coxswain is [coxswain] in aw.toml: watching and driving coxswain Loops (D95). nil = off.
type Coxswain struct {
	Context    string   `toml:"context"` // required: aw never uses the ambient kubeconfig context
	Namespaces []string `toml:"namespaces"`
	Selector   string   `toml:"selector"`
	Poll       Duration `toml:"poll"`
	// PollTimeout is how long one kubectl read may take before the Loops count as unavailable (D213).
	PollTimeout Duration `toml:"poll_timeout"`
	Kubectl     string   `toml:"kubectl"`
	Cox         string   `toml:"cox"`
	Alert       []string `toml:"alert"` // which Loop events mail the human
	// Phase B: remote team members (docs/specs/coxswain-remote-agents.md).
	Repo      string `toml:"repo"`
	GitRemote string `toml:"git_remote"`
	GitSecret string `toml:"git_secret"`
	MaxLoops  int    `toml:"max_loops"`
	MaxRounds int    `toml:"max_rounds"`
	// LoopRetention is how long a finished Loop aw no longer needs is kept, for its logs (D126).
	LoopRetention Duration `toml:"loop_retention"`
	// LoopStall is how long a remote task's Loop may make no progress before aw blocks the task (D127).
	LoopStall Duration `toml:"loop_stall"`
	// MaxRestarts is how many times a Loop's agent container may restart before aw pauses the
	// Loop and blocks its task (D130).
	MaxRestarts int `toml:"max_restarts"`
	// FoldMail folds a remote agent's unread mail into its next Loop's goal (D156); nil = on,
	// false = D144 only.
	FoldMail *bool `toml:"fold_mail"`
	// ReviewLoops makes a remote agent whose persona may review run each review as a read-only
	// coxswain Loop on the delivered branch, which returns a verdict (D179). Off, a remote
	// reviewer is a placeholder: a person reads its review-requests.
	ReviewLoops bool `toml:"review_loops"`
}

// LoopAlerts are the Loop events the watcher can mail about.
var LoopAlerts = []string{"approval", "failed", "paused", "delivered", "suspicious"}

type Config struct {
	Auto     Auto     // [auto]: what aw does by itself with remote Loops (auto-loops)
	Schedule Schedule // [schedule]: jobs the watcher runs on a timer (D192)
	Cleanup  Cleanup  // [cleanup]: the cleanup job's settings (D200)
	Health   Health   // [health]: the health job's thresholds (D201)
	Groom    Groom    // [groom]: the groom job's thresholds (D202)
	Lessons  Lessons  // [lessons]: where aw lessons are filed (D203)
	Review   Review   // [review]: the digest's process sections (D215)
	Coxswain *Coxswain
	Run      *Run
	UI       UI
	Settings Settings
	Agents   []Agent                // sorted by name
	Prices   map[string]usage.Price // per model, USD per million tokens (D71)
	// ContextWindows overrides a model's context window in tokens (D131).
	ContextWindows map[string]int64
	// Endpoints sets how many concurrent requests a serving endpoint takes well (D151).
	Endpoints map[string]Endpoint
	// Pools name interchangeable provider/model choices; a harness model "pool:<name>" takes the
	// member with the fewest agents on it (D151).
	Pools map[string][]string
	// Warmer is [cache_warmer] (D249), see CacheWarmer.
	Warmer CacheWarmer
}

// Endpoint is [endpoints.<name>] in aw.toml: a pi provider, or "anthropic" (D151).
type Endpoint struct {
	Slots *int `toml:"slots"` // concurrent requests before it slows down; 0 = no limit; nil = the default
	// CacheLife is how long the provider keeps a prompt in its cache after its last use (D249). It wins
	// over the lifetime in the transcript.
	CacheLife Duration    `toml:"cache_life"`
	Warmer    CacheWarmer `toml:"cache_warmer"`
}

type agentSpec struct {
	Name     string `toml:"name"`
	Persona  string `toml:"persona"`
	Cwd      string `toml:"cwd"`
	Model    string `toml:"model"`
	Cmd      string `toml:"cmd"`
	Runtime  string `toml:"runtime"`
	Template string `toml:"template"`

	CacheLife Duration    `toml:"cache_life"`
	Warmer    CacheWarmer `toml:"cache_warmer"`
}

type file struct {
	Settings       Settings                  `toml:"settings"`
	Team           map[string]int            `toml:"team"`
	Agent          []agentSpec               `toml:"agent"`
	Prices         map[string]usage.Price    `toml:"prices"`
	ContextWindows map[string]int64          `toml:"context_windows"`
	Endpoints      map[string]Endpoint       `toml:"endpoints"`
	Pools          map[string][]string       `toml:"pools"`
	Warmer         CacheWarmer               `toml:"cache_warmer"`
	UI             UI                        `toml:"ui"`
	Coxswain       *Coxswain                 `toml:"coxswain"`
	Run            *Run                      `toml:"run"`
	Auto           Auto                      `toml:"auto"`
	Schedule       map[string]toml.Primitive `toml:"schedule"`
	Cleanup        Cleanup                   `toml:"cleanup"`
	Health         Health                    `toml:"health"`
	Groom          Groom                     `toml:"groom"`
	Lessons        Lessons                   `toml:"lessons"`
	Review         Review                    `toml:"review"`
}

// Auto is [auto] in aw.toml (docs/specs/auto-loops.md).
type Auto struct {
	// Dark runs the project's Loops with nobody watching (D262): Assign, Approve, Merge and Push are
	// "rules" unless set. AutoProblem says what it needs.
	Dark bool `toml:"dark"`
	// Approve is who decides on a Loop's plan: "human" (the default), "orchestrator", which may
	// approve only a plan that passes aw's rules (A3, D170), or "rules": the watcher approves each plan
	// that passes them (D262).
	Approve string `toml:"approve"`
	// Protect are path globs a plan the orchestrator approves mustn't change (D197); the project's are
	// added to DefaultProtect.
	Protect      []string `toml:"protect"`
	MaxPlanBytes int      `toml:"max_plan_bytes"` // default 8 KiB
	ApproveWait  Duration `toml:"approve_wait"`   // before the plan goes to the human; default 30m
	// Merge is who merges a remote agent's approved task: "human" (the default: devops or the
	// human runs aw merge) or "rules", the watcher, when aw's rules pass (A5, D174).
	Merge string `toml:"merge"`
	// Assign is who hands out tasks: "human" (the default: the human or an agent with task.manage) or
	// "rules", the watcher, which gives ready tasks to builders with room (D261). It isn't auto mode by
	// itself (AutoOn).
	Assign string `toml:"assign"`
	// MaxBlocked stops Assign while this many tasks are blocked, so that a fault which blocks every
	// task doesn't go through the whole board (D262); 0 = 3.
	MaxBlocked int `toml:"max_blocked"`
	// Push is who pushes the integration branch: "human" (the default) or "rules", the watcher, once
	// no check of a merge is running (D262). It never forces.
	Push string `toml:"push"`
	// Unprotect takes paths out of DefaultProtect, such as go.mod in a new project (D262).
	Unprotect []string `toml:"unprotect"`
	// AfterMergeCheck runs after the watcher merges, e.g. "aw run -- go test ./..."; a failure
	// reverts the merge (D175). AfterAccept runs after a task is accepted, e.g. "make install".
	AfterMergeCheck string `toml:"after_merge_check"`
	// BeforeMergeCheck runs on a trial merge of an approved branch before the watcher merges it;
	// a failure merges nothing and sends the task back (D199).
	BeforeMergeCheck string `toml:"before_merge_check"`
	AfterAccept      string `toml:"after_accept"`
}

// Reviewer is the project's default reviewer (D173, D179): its first local agent whose persona
// may review, or with [coxswain] review_loops its first remote one, which reviews in Loops.
func (c *Config) Reviewer() (string, bool) {
	for _, a := range c.Agents {
		if !a.Remote() && a.Persona.Has("review") {
			return a.Name, true
		}
	}
	if c.Coxswain != nil && c.Coxswain.ReviewLoops {
		for _, a := range c.Agents {
			if a.Remote() && a.Persona.Has("review") {
				return a.Name, true
			}
		}
	}
	return "", false
}

// AutoOn reports whether the project runs in auto mode: the orchestrator approves plans or the
// watcher merges by rules (D177).
func (c *Config) AutoOn() bool {
	return c.Auto.Approve != "" && c.Auto.Approve != "human" || c.Auto.Merge == "rules"
}

// AutoProblem is why the project can't run in auto mode as configured, or "" (D173): merging by
// rules needs a real reviewer, a local agent whose persona may review. A remote placeholder
// (such as agent-watch's) doesn't count until review Loops exist.
func (c *Config) AutoProblem() string {
	if c.Auto.Dark { // D262: nobody looks, so something must
		builder := func(remote bool) bool {
			return slices.ContainsFunc(c.Agents, func(a Agent) bool { return a.Remote() == remote && a.Persona != nil && a.Persona.Name == "builder" })
		}
		if !builder(true) && !builder(false) {
			return "[auto] dark = true needs a builder: add builder = 1 to [team], or an [[agent]] with persona = \"builder\" and runtime = \"coxswain\""
		}
		if builder(false) { // D264: an agent merges a local builder's work, with aw merge
			if !slices.ContainsFunc(c.Agents, func(a Agent) bool { return !a.Remote() && a.Persona.Has("merge") }) {
				return "[auto] dark = true has a local builder, and nobody to merge its work: add devops = 1 to [team]"
			}
			if c.Auto.BeforeMergeCheck == "" {
				return "[auto] dark = true has a local builder, and nothing checks a merge of its work: set before_merge_check, e.g. \"go test ./...\""
			}
		}
		if c.Auto.Merge == "rules" && c.Auto.BeforeMergeCheck == "" && c.Auto.AfterMergeCheck == "" {
			return "[auto] dark = true merges with nobody watching, and nothing checks a merge: set before_merge_check, e.g. \"go test ./...\", or merge = \"human\""
		}
	}
	if c.Auto.Merge != "rules" {
		return ""
	}
	if _, ok := c.Reviewer(); ok {
		return ""
	}
	return "[auto] merge = \"rules\" needs a reviewer, and there is no reviewer: add a local agent with a persona that can review (reviewer = 1 in [team]), or a remote one with [coxswain] review_loops = true, or set merge = \"human\""
}

// DefaultProtect are the paths a plan the orchestrator approves may never change (D170, D197). Not
// PLAN.md (D181): coxswain's planner writes its plan as PLAN.md, so every plan names it. A repo
// whose own PLAN.md matters lists it in [auto] protect.
var DefaultProtect = []string{".github/**", "go.mod", "go.sum", "**/*secret*", "**/*credential*", ".aw/**"}

// Load reads and parses an aw.toml file.
func Load(path string, personas map[string]*persona.Persona) (*Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	c, err := Parse(data, personas)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return c, nil
}

// Parse decodes aw.toml content, applies defaults and expands [team] + [[agent]].
func Parse(data []byte, personas map[string]*persona.Persona) (*Config, error) {
	var f file
	md, err := toml.NewDecoder(bytes.NewReader(data)).Decode(&f)
	if err != nil {
		return nil, err
	}
	sched, err := parseSchedule(md, f.Schedule) // D192; decoded first, so its unknown keys are known
	if err != nil {
		return nil, err
	}
	if und := md.Undecoded(); len(und) > 0 {
		keys := make([]string, len(und))
		for i, k := range und {
			keys[i] = k.String()
		}
		return nil, fmt.Errorf("unknown keys: %s", strings.Join(keys, ", "))
	}
	if m := f.Settings.MaxReminders; m != nil && *m < 0 {
		return nil, fmt.Errorf("settings: max_reminders must be >= 0, got %d", *m)
	}
	if n := f.Settings.MailListCap; n != nil && *n < 0 {
		return nil, fmt.Errorf("settings: mail_list_cap must be >= 0 (0 lists all mail), got %d", *n)
	}
	if err := checkNudgeSkip(f.Settings.NudgeSkip); err != nil { // D204
		return nil, err
	}
	if h := f.Settings.ContextHandoff; h != nil && (*h < 0 || *h > 99) {
		return nil, fmt.Errorf("settings: context_handoff is a percentage from 1 to 99, or 0 for off; got %d", *h)
	}
	for model, n := range f.ContextWindows {
		if n <= 0 {
			return nil, fmt.Errorf("context_windows: %q must be a positive number of tokens", model)
		}
	}
	if f.Settings.DailyBudget < 0 || f.Settings.BurnAlert < 0 {
		return nil, fmt.Errorf("settings: daily_budget and burn_alert must be >= 0")
	}
	for model, p := range f.Prices {
		if p.Input < 0 || p.Output < 0 || p.CacheWrite < 0 || p.CacheRead < 0 {
			return nil, fmt.Errorf("prices: %s has a negative price", model)
		}
	}
	if err := checkWarmer("cache_warmer", f.Warmer, &CacheWarmer{}, 0, ""); err != nil { // D249
		return nil, err
	}
	for name, e := range f.Endpoints {
		key := "endpoints." + name
		if err := checkWarmer(key+".cache_warmer", e.Warmer, &f.Warmer, e.CacheLife.D, key+".cache_life"); err != nil {
			return nil, err
		}
		if e.Slots != nil && *e.Slots < 0 {
			return nil, fmt.Errorf("endpoints.%s: slots must be >= 0 (0 = no limit), got %d", name, *e.Slots)
		}
	}
	for name, members := range f.Pools {
		if len(members) == 0 {
			return nil, fmt.Errorf("pools.%s: no members", name)
		}
		seen := map[string]bool{}
		for _, m := range members {
			if p, id, ok := strings.Cut(m, "/"); !ok || p == "" || id == "" {
				return nil, fmt.Errorf("pools.%s: %q is not provider/model", name, m)
			}
			if seen[m] {
				return nil, fmt.Errorf("pools.%s: %q is listed twice", name, m)
			}
			seen[m] = true
		}
	}
	applyDefaults(&f.Settings)
	if x := f.Coxswain; x != nil {
		if x.Context == "" {
			return nil, fmt.Errorf("coxswain: context is required (a kubeconfig context; aw never uses the current one)")
		}
		if x.Poll.D == 0 {
			x.Poll.D = 15 * time.Second
		}
		if x.PollTimeout.D == 0 {
			x.PollTimeout.D = 10 * time.Second
		}
		if x.Kubectl == "" {
			x.Kubectl = "kubectl"
		}
		if x.Cox == "" {
			x.Cox = "kubectl-cox"
		}
		if x.Alert == nil {
			x.Alert = []string{"approval", "failed", "paused", "suspicious"}
		}
		for _, a := range x.Alert {
			if !slices.Contains(LoopAlerts, a) {
				return nil, fmt.Errorf("coxswain: alert %q is not one of %s", a, strings.Join(LoopAlerts, ", "))
			}
		}
		if x.MaxLoops == 0 {
			x.MaxLoops = 1
		}
		if x.MaxRestarts == 0 {
			x.MaxRestarts = 3
		}
		if x.LoopStall.D == 0 {
			x.LoopStall.D = 30 * time.Minute
		}
		if x.LoopRetention.D == 0 {
			x.LoopRetention.D = 24 * time.Hour
		}
		if x.MaxRounds == 0 {
			x.MaxRounds = 2
		}
		if x.FoldMail == nil {
			t := true
			x.FoldMail = &t
		}
	}
	if f.Auto.Dark { // D262: what is set wins
		for _, s := range []*string{&f.Auto.Assign, &f.Auto.Approve, &f.Auto.Merge, &f.Auto.Push} {
			if *s == "" {
				*s = "rules"
			}
		}
	}
	switch f.Auto.Push { // D262
	case "":
		f.Auto.Push = "human"
	case "human", "rules":
	default:
		return nil, fmt.Errorf("auto: push must be human or rules, got %q", f.Auto.Push)
	}
	if f.Auto.MaxBlocked < 0 {
		return nil, fmt.Errorf("auto: max_blocked must not be negative")
	}
	if f.Auto.MaxBlocked == 0 {
		f.Auto.MaxBlocked = 3
	}
	switch f.Auto.Approve { // D170
	case "":
		f.Auto.Approve = "human"
	case "human", "orchestrator", "rules":
	default:
		return nil, fmt.Errorf("auto: approve must be human, orchestrator or rules, got %q", f.Auto.Approve)
	}
	switch f.Auto.Merge { // D173
	case "":
		f.Auto.Merge = "human"
	case "human", "rules":
	default:
		return nil, fmt.Errorf("auto: merge must be human or rules, got %q", f.Auto.Merge)
	}
	switch f.Auto.Assign { // D261
	case "":
		f.Auto.Assign = "human"
	case "human", "rules":
	default:
		return nil, fmt.Errorf("auto: assign must be human or rules, got %q", f.Auto.Assign)
	}
	if f.Auto.MaxPlanBytes < 0 {
		return nil, fmt.Errorf("auto: max_plan_bytes must not be negative")
	}
	if f.Auto.MaxPlanBytes == 0 {
		f.Auto.MaxPlanBytes = 8192
	}
	if f.Auto.ApproveWait.D == 0 {
		f.Auto.ApproveWait.D = 30 * time.Minute
	}
	protect := slices.Clone(DefaultProtect)
	for _, u := range f.Auto.Unprotect { // D262
		if u == ".aw/**" {
			return nil, fmt.Errorf("auto: unprotect can't have .aw/**: a Loop could change the rules it runs under")
		}
		i := slices.Index(protect, u)
		if i < 0 {
			return nil, fmt.Errorf("auto: unprotect %q is not one of the paths aw protects by itself (%s)", u, strings.Join(DefaultProtect, ", "))
		}
		protect = slices.Delete(protect, i, i+1)
	}
	f.Auto.Protect = append(protect, f.Auto.Protect...)
	if f.UI.RefreshMS == 0 {
		f.UI.RefreshMS = 1000
	}
	f.UI.Theme = cmp.Or(f.UI.Theme, "dark")
	if !slices.Contains(Themes, f.UI.Theme) {
		return nil, fmt.Errorf("ui: theme: %q is not %s", f.UI.Theme, ThemeNames())
	}
	if f.UI.ColorProfile == "" {
		f.UI.ColorProfile = "auto"
	}
	if f.UI.Activity == "" {
		f.UI.Activity = "auto"
	}
	if a := f.UI.Activity; !slices.Contains([]string{"auto", "column", "panel", "off"}, a) {
		return nil, fmt.Errorf("ui: activity: %q is not auto, column, panel or off", a)
	}
	if f.UI.ActivityWindow == "" {
		f.UI.ActivityWindow = "1h"
	}
	if f.UI.ActivityScale == "" {
		f.UI.ActivityScale = "peak"
	}
	if w := f.UI.ActivityWindow; !slices.Contains([]string{"15m", "1h", "6h", "24h"}, w) {
		return nil, fmt.Errorf("ui: activity_window: %q is not 15m, 1h, 6h or 24h", w)
	}
	if s := f.UI.ActivityScale; s != "peak" && s != "burn" {
		return nil, fmt.Errorf("ui: activity_scale: %q is not peak or burn", s)
	}
	if s := f.UI.Timeline; s != "" && s != "auto" && s != "off" {
		return nil, fmt.Errorf("ui: timeline: %q is not auto or off (it is now task_list)", s)
	}
	f.UI.TaskList = cmp.Or(f.UI.TaskList, f.UI.Timeline, "auto")
	if s := f.UI.TaskList; s != "auto" && s != "off" {
		return nil, fmt.Errorf("ui: task_list: %q is not auto or off", s)
	}
	if v := f.UI.DefaultView; v == "timeline" || v == "tl" { // a view until D237; the tasks are on :agents
		f.UI.DefaultView = ""
	}
	if f.UI.RefreshMS < 100 {
		return nil, fmt.Errorf("ui: refresh_ms must be at least 100, got %d", f.UI.RefreshMS)
	}

	agents := map[string]*Agent{}
	newAgent := func(name, personaName string) (*Agent, error) {
		if err := names.Valid(name); err != nil {
			return nil, fmt.Errorf("agent: %w", err)
		}
		p, ok := personas[personaName]
		if !ok {
			return nil, fmt.Errorf("agent %s: unknown persona %q", name, personaName)
		}
		return &Agent{Name: name, Persona: p, Cwd: ".", Model: p.Model}, nil
	}

	for pname, n := range f.Team {
		if n < 0 {
			return nil, fmt.Errorf("team: %s count must be >= 0, got %d", pname, n)
		}
		for i := 1; i <= n; i++ {
			name := pname
			if n > 1 {
				name = fmt.Sprintf("%s-%d", pname, i)
			}
			a, err := newAgent(name, pname)
			if err != nil {
				return nil, fmt.Errorf("team: %w", err)
			}
			agents[name] = a
		}
	}

	seen := map[string]bool{}
	for _, s := range f.Agent {
		if seen[s.Name] {
			return nil, fmt.Errorf("duplicate [[agent]] name %q", s.Name)
		}
		seen[s.Name] = true
		a, exists := agents[s.Name]
		switch {
		case exists && s.Persona != "" && s.Persona != a.Persona.Name:
			return nil, fmt.Errorf("agent %s: persona %q conflicts with [team] persona %q", s.Name, s.Persona, a.Persona.Name)
		case !exists && s.Persona == "":
			return nil, fmt.Errorf("agent %s: persona is required (it is not part of [team])", s.Name)
		case !exists:
			if a, err = newAgent(s.Name, s.Persona); err != nil {
				return nil, err
			}
			agents[s.Name] = a
		}
		if s.Cwd != "" {
			a.Cwd = s.Cwd
		}
		if s.Runtime != "" && s.Runtime != "coxswain" { // D139: this agent runs on one local harness
			if _, err := runtime.For(s.Runtime); err != nil {
				return nil, fmt.Errorf("agent %s: %w (or \"coxswain\")", s.Name, err)
			}
			if s.Template != "" {
				return nil, fmt.Errorf("agent %s: template is for runtime coxswain, not %s", s.Name, s.Runtime)
			}
			model := s.Model
			if model == "" {
				for _, h := range a.Persona.Harnesses {
					if h.Runtime == s.Runtime {
						model = h.Model
						break
					}
				}
			}
			pinned := *a.Persona // the persona is shared: only this agent's copy changes
			pinned.Harnesses = []persona.Harness{{Runtime: s.Runtime, Model: model}}
			a.Persona, a.Model = &pinned, model
		}
		// D29: a model or program for one harness is wrong for the others.
		for key, v := range map[string]string{"model": s.Model, "cmd": s.Cmd} {
			if v != "" && len(a.Persona.Harnesses) > 1 {
				return nil, fmt.Errorf("agent %s: %s needs a single harness (persona %s lists %d)",
					s.Name, key, a.Persona.Name, len(a.Persona.Harnesses))
			}
		}
		if s.Model != "" {
			a.Model = s.Model
		}
		a.Cmd = s.Cmd
		// Only what the table itself says: which endpoint's lies under it isn't known here. The watcher
		// tells the human about a margin that turns out too long.
		if err := checkWarmer("cache_warmer", s.Warmer, nil, s.CacheLife.D, "cache_life"); err != nil {
			return nil, fmt.Errorf("agent %s: %w", s.Name, err)
		}
		a.CacheLife, a.Warmer = s.CacheLife.D, s.Warmer
		switch s.Runtime {
		case "":
		case "coxswain": // D105
			x := f.Coxswain
			if x == nil {
				return nil, fmt.Errorf("agent %s: runtime coxswain needs a [coxswain] section", s.Name)
			}
			if x.Repo == "" || x.GitRemote == "" || len(x.Namespaces) == 0 {
				return nil, fmt.Errorf("agent %s: runtime coxswain needs [coxswain] repo, git_remote and namespaces (its Loops go in the first)", s.Name)
			}
			a.Runtime, a.Template = s.Runtime, s.Template
			if a.Template == "" {
				a.Template = a.Persona.Name
			}
		}
	}

	run, err := runConfig(f.Run, f.Coxswain)
	if err != nil {
		return nil, err
	}
	cleanupDefaults(&f.Cleanup)                       // D200
	if err := healthDefaults(&f.Health); err != nil { // D201
		return nil, err
	}
	if r := f.Groom.Refill; r != nil && *r < 0 { // D205
		return nil, fmt.Errorf("groom: refill is a number of tasks, or 0 for off; got %d", *r)
	}
	groomDefaults(&f.Groom)                           // D202
	if err := reviewDefaults(&f.Review); err != nil { // D215
		return nil, err
	}
	c := &Config{Auto: f.Auto, Schedule: sched, Cleanup: f.Cleanup, Health: f.Health, Groom: f.Groom, Lessons: f.Lessons, Review: f.Review, Settings: f.Settings, Prices: f.Prices, ContextWindows: f.ContextWindows, UI: f.UI, Coxswain: f.Coxswain,
		Endpoints: f.Endpoints, Pools: f.Pools, Warmer: f.Warmer, Run: run}
	for _, a := range agents {
		c.Agents = append(c.Agents, *a)
	}
	for _, fav := range f.UI.Favorites {
		if agents[fav] == nil {
			return nil, fmt.Errorf("ui: favorites: %q is not an agent", fav)
		}
	}
	sort.Slice(c.Agents, func(i, j int) bool { return c.Agents[i].Name < c.Agents[j].Name })
	return c, nil
}

// checkNudgeSkip refuses a nudge_skip kind that isn't a mail kind, or whose mail moves a task to
// its recipient, who has to act on it (D204): such mail always wakes them.
func checkNudgeSkip(kinds *[]string) error {
	if kinds == nil {
		return nil
	}
	for _, k := range *kinds {
		if k == "" {
			return fmt.Errorf("settings: nudge_skip: empty kind")
		}
		if err := mail.ValidKind(k); err != nil {
			return fmt.Errorf("settings: nudge_skip: %w", err)
		}
		if task.MovesTask(k) {
			return fmt.Errorf("settings: nudge_skip: %s moves a task to its recipient, who must act on it, so it always wakes them", k)
		}
	}
	return nil
}

// DefaultNudgeSkip is nudge_skip when aw.toml doesn't set it (D204, Q4).
var DefaultNudgeSkip = []string{"status", "done"}

func applyDefaults(s *Settings) {
	if s.NudgeSkip == nil {
		skip := slices.Clone(DefaultNudgeSkip)
		s.NudgeSkip = &skip
	}
	if s.NudgeDelay.D == 0 {
		s.NudgeDelay.D = 20 * time.Second
	}
	if s.PollMS == 0 {
		s.PollMS = 500
	}
	if s.Nudge == "" {
		s.Nudge = "idle"
	}
	if s.MaxHops == 0 {
		s.MaxHops = 10
	}
	if s.IntegrationBranch == "" {
		s.IntegrationBranch = "main"
	}
	if s.RateLimit == 0 {
		s.RateLimit = 20
	}
	for _, d := range []struct {
		v   *Duration
		def time.Duration
	}{{&s.IdleAfter, 3 * time.Minute}, {&s.RemindAfter, 15 * time.Minute}, {&s.BusyStall, 20 * time.Minute},
		{&s.StallCheck, time.Minute}, {&s.WaitingAlert, 5 * time.Minute}, {&s.TaskStale, time.Hour}} {
		if d.v.D == 0 {
			d.v.D = d.def
		}
	}
	if s.MaxReminders == nil {
		two := 2
		s.MaxReminders = &two
	}
	if s.MailListCap == nil {
		n := 2000
		s.MailListCap = &n
	}
	if s.ContextHandoff == nil {
		pct := 80
		s.ContextHandoff = &pct
	}
	if s.HandoffWait.D == 0 {
		s.HandoffWait.D = 15 * time.Minute
	}
}

// Agent looks up an agent by name.
func (c *Config) Agent(name string) (*Agent, bool) {
	for i := range c.Agents {
		if c.Agents[i].Name == name {
			return &c.Agents[i], true
		}
	}
	return nil, false
}

// Directory returns the mail addressing view of the team.
func (c *Config) Directory() mail.Directory {
	d := mail.Directory{}
	for _, a := range c.Agents {
		d.Agents = append(d.Agents, mail.AgentInfo{Name: a.Name, Persona: a.Persona.Name})
	}
	return d
}

// Policy reports whether recipient `to` accepts mail from `from` under its persona's allow_from.
// An allow_from entry matches the sender's agent name, its persona, or "*". The human and the
// watcher may always send, and the human always receives.
func (c *Config) Policy(from, to string) error {
	if from == mail.Human || from == mail.Watcher || to == mail.Human {
		return nil
	}
	rcpt, ok := c.Agent(to)
	if !ok {
		return fmt.Errorf("unknown recipient %q", to)
	}
	sender, ok := c.Agent(from)
	if !ok {
		return fmt.Errorf("%s does not accept mail from unknown sender %q", to, from)
	}
	for _, a := range rcpt.Persona.Mail.AllowFrom {
		if a == "*" || a == sender.Name || a == sender.Persona.Name {
			return nil
		}
	}
	return fmt.Errorf("%s does not accept mail from %s (allow_from: %s)",
		to, from, strings.Join(rcpt.Persona.Mail.AllowFrom, ", "))
}

// runConfig resolves [run]: what it leaves out comes from [coxswain] (D154).
func runConfig(r *Run, x *Coxswain) (*Run, error) {
	if r == nil {
		return nil, nil
	}
	if x != nil {
		fill := func(v *string, from string) {
			if *v == "" {
				*v = from
			}
		}
		fill(&r.Context, x.Context)
		if len(x.Namespaces) > 0 {
			fill(&r.Namespace, x.Namespaces[0])
		}
		fill(&r.Repo, x.Repo)
		fill(&r.GitRemote, x.GitRemote)
		fill(&r.GitSecret, x.GitSecret)
		fill(&r.Kubectl, x.Kubectl)
	}
	for _, f := range []struct{ name, v string }{{"image", r.Image}, {"context", r.Context}, {"namespace", r.Namespace},
		{"repo", r.Repo}, {"git_remote", r.GitRemote}} {
		if f.v == "" {
			return nil, fmt.Errorf("run: %s is required (or set it in [coxswain])", f.name)
		}
	}
	if r.GitImage == "" {
		r.GitImage = "alpine/git"
	}
	if r.Kubectl == "" {
		r.Kubectl = "kubectl"
	}
	if r.Timeout.D == 0 {
		r.Timeout.D = 30 * time.Minute
	}
	return r, nil
}
