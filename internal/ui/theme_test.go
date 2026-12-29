package ui

import (
	"maps"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/muesli/termenv"

	"agent-watch/internal/config"
	"agent-watch/internal/task"
)

func fg(name string) lipgloss.TerminalColor { return styles[name].GetForeground() }

// H1 (D221): extends names a built-in theme, and the file's own keys win over it.
func TestSkinExtends(t *testing.T) {
	s, err := ParseSkin([]byte("extends: high-contrast\nstatus.busy: \"21\"\nmeter.burn: \"#123456\"\n"), "dark")
	if err != nil {
		t.Fatal(err)
	}
	defer ApplySkin(s)()
	if fg("busy") != lipgloss.Color("21") || fg("meter.burn") != lipgloss.Color("#123456") {
		t.Errorf("the file's keys: busy %v, burn %v", fg("busy"), fg("meter.burn"))
	}
	if want := lipgloss.Color(themes["high-contrast"]["status.error"]); want == "" || fg("error") != want {
		t.Errorf("the theme's error: %v, want %v", fg("error"), want)
	}
}

// H2 (D221): dark is the built-in look, so extending it changes nothing.
func TestSkinExtendsDark(t *testing.T) {
	was := map[string]lipgloss.TerminalColor{}
	for k := range styles {
		was[k] = fg(k)
	}
	s, err := ParseSkin([]byte("extends: dark\n"), "dark")
	if err != nil {
		t.Fatal(err)
	}
	defer ApplySkin(s)()
	for k, c := range was {
		if fg(k) != c {
			t.Errorf("%q: %v, was %v", k, fg(k), c)
		}
	}
}

// H3 (D221): bad themes and bad new keys are refused by name.
func TestSkinRefuses(t *testing.T) {
	for doc, mention := range map[string]string{
		"extends: solarized\n":       `"solarized" (want dark, light or high-contrast)`,
		"extends:\n":                 "extends",
		"meter.lo: \"1\"\n":          "meter.lo",
		"timeline.new: \"256\"\n":    "timeline.new",
		"slice.active: \"green\"\n":  "slice.active",
		"loop.deliver: \"#12345\"\n": "loop.deliver",
	} {
		if _, err := ParseSkin([]byte(doc), "dark"); err == nil || !strings.Contains(err.Error(), mention) {
			t.Errorf("%q: want an error with %q, got %v", doc, mention, err)
		}
	}
	home := t.TempDir()
	p := filepath.Join(home, "skin.yaml")
	os.WriteFile(p, []byte("extends: nope\n"), 0o644)
	if _, err := LoadSkin(home, "", "dark"); err == nil || !strings.Contains(err.Error(), p) {
		t.Errorf("a bad theme names its file: %v", err)
	}
}

// H4 (D221): each new key sets its own style, and unset it follows the base key it falls back to,
// also when the skin changes that one.
func TestThemeKeys(t *testing.T) {
	falls := map[string]string{
		"meter.low": "status.stopped", "meter.mid": "status.busy", "meter.high": "status.waiting", "meter.burn": "status.error",
	}
	for key, base := range falls {
		if _, plain := fg(key).(lipgloss.Color); !plain {
			t.Errorf("%s has no colour before a skin is applied: %v", key, fg(key))
		}
		for doc, want := range map[string]string{
			base + ": \"#010203\"\n":                           "#010203",
			base + ": \"#010203\"\n" + key + ": \"#040506\"\n": "#040506",
			key + ": \"7\"\n":                                  "7",
		} {
			s, err := ParseSkin([]byte(doc), "dark")
			if err != nil {
				t.Errorf("%q: %v", doc, err)
				continue
			}
			restore := ApplySkin(s)
			got := fg(key)
			restore()
			if got != lipgloss.Color(want) {
				t.Errorf("%q: %s is %v", doc, key, got)
			}
		}
	}
	if fg("meter.low") != fg("stopped") {
		t.Error("restore left a meter colour behind")
	}
}

// H4b (D237): the keys of the timeline that is gone still load, and change nothing.
func TestSkinTimelineKeys(t *testing.T) {
	doc := "status.busy: \"#010203\"\n"
	for _, k := range []string{"timeline.new", "timeline.assigned", "timeline.progress", "timeline.review", "timeline.failed", "timeline.done", "timeline.waiting",
		"slice.done", "slice.pending", "slice.active", "loop.build", "loop.verify", "loop.deliver"} {
		doc += k + ": \"#040506\"\n"
	}
	s, err := ParseSkin([]byte(doc), "dark")
	if err != nil {
		t.Fatal(err)
	}
	defer ApplySkin(s)()
	if fg("busy") != lipgloss.Color("#010203") {
		t.Errorf("busy is %v", fg("busy"))
	}
	for k, st := range styles {
		if st.GetForeground() == lipgloss.Color("#040506") {
			t.Errorf("%s has an old key's colour", k)
		}
	}
}

// H5 (D221): the built-in themes hold only valid keys and colours, and high-contrast sets every
// base key, each at 7:1 or better on black (WCAG AAA).
func TestThemes(t *testing.T) {
	for name, s := range themes {
		for k, c := range s {
			if err := checkColour(k, c); err != nil {
				t.Errorf("%s: %v", name, err)
			}
		}
	}
	hc := themes["high-contrast"]
	for k := range skinKeys {
		c, ok := hc[k]
		if !ok {
			if themed[k] == nil {
				t.Errorf("high-contrast leaves %s out", k)
			}
			continue
		}
		if r := contrast(t, c, "#000000"); r < 7 {
			t.Errorf("%s %s: contrast %.1f:1 on black", k, c, r)
		}
	}
	// D260: aw.toml and extends know the same names, and each has its colours.
	if got, want := slices.Sorted(maps.Keys(themes)), slices.Sorted(slices.Values(config.Themes)); !slices.Equal(got, want) {
		t.Errorf("themes %q, config.Themes %q", got, want)
	}
}

func contrast(t *testing.T, a, b string) float64 {
	t.Helper()
	x, y := luminance(t, a), luminance(t, b)
	return (max(x, y) + 0.05) / (min(x, y) + 0.05)
}

func luminance(t *testing.T, hex string) float64 {
	t.Helper()
	l := 0.0
	for i, w := range []float64{0.2126, 0.7152, 0.0722} {
		n, err := strconv.ParseUint(hex[1+2*i:3+2*i], 16, 8)
		if err != nil {
			t.Fatal(err)
		}
		c := float64(n) / 255
		if c <= 0.03928 {
			c /= 12.92
		} else {
			c = math.Pow((c+0.055)/1.055, 2.4)
		}
		l += w * c
	}
	return l
}

// H6 (D221): the ramp goes from low to burn over any number of levels, never back, and clamps.
func TestRamp(t *testing.T) {
	defer ApplySkin(Skin{"meter.low": "1", "meter.mid": "2", "meter.high": "3", "meter.burn": "4"})()
	for _, c := range []struct {
		n    int
		want string // the colour of each level
	}{
		{1, "1"}, {2, "14"}, {3, "134"}, {4, "1234"}, {5, "12334"}, {8, "11223344"}, {10, "1122233344"},
	} {
		got := ""
		for l := 0; l < c.n; l++ {
			got += string(ramp(l, c.n).GetForeground().(lipgloss.Color))
		}
		if got != c.want {
			t.Errorf("n=%d: %s, want %s", c.n, got, c.want)
		}
	}
	for _, c := range []struct {
		level, n int
		want     lipgloss.Color
	}{{-1, 8, "1"}, {-100, 8, "1"}, {8, 8, "4"}, {1000, 8, "4"}, {0, 0, "1"}, {3, 0, "1"}, {3, -2, "1"}} {
		if got := ramp(c.level, c.n).GetForeground(); got != c.want {
			t.Errorf("ramp(%d, %d): %v, want %v", c.level, c.n, got, c.want)
		}
	}
	if n := testing.AllocsPerRun(100, func() { ramp(5, 8) }); n != 0 {
		t.Errorf("ramp builds something on each call: %v allocations", n)
	}
}

// H7 (Q10, D221): :agents in full RGB, colours and all.
func TestAgentsTruecolorGolden(t *testing.T) {
	h := newH(t, 100, 20)
	defer SetColorProfile(termenv.TrueColor)()
	golden(t, "agents-truecolor", h.view())
}

// H8 (D221): without colours the selected row has a > in the margin, and no column moves.
func TestSelectedRowInAscii(t *testing.T) {
	h := newH(t, 100, 20)
	pointed := func() (out []string) {
		for _, l := range strings.Split(h.view(), "\n") {
			if strings.HasPrefix(l, "│>") {
				out = append(out, strings.Fields(l)[0]+" "+strings.Fields(l)[1])
			}
		}
		return out
	}
	want := func(when, name string) {
		t.Helper()
		if got := pointed(); len(got) != 1 || !strings.HasPrefix(got[0], "│>"+name+" ") {
			t.Errorf("%s: the > is at %q, want %s", when, got, name)
		}
	}
	want("at first", "builder-1")
	ascii := h.view()
	h.keys("j")
	want("after j", "builder-2")
	h.keys("k")
	restore := SetColorProfile(termenv.ANSI)
	if v := h.view(); strings.Contains(v, "│>") || strings.Contains(v, ">builder-1") {
		t.Errorf("a > with colours on:\n%s", v)
	}
	restore()
	if got := strings.Replace(ascii, "│>builder-1", "│ builder-1", 1); strings.Contains(got, "│>") || !strings.Contains(got, "\n│ builder-1  running ") {
		t.Errorf("the columns moved:\n%s", ascii)
	}

	// With a line above the table, scrolled, and under a box that covers the row.
	h.cmd("tasks")
	h.keys("j")
	want("on tasks", "T-2")
	h.keys(":")
	if got := pointed(); len(got) != 0 {
		t.Errorf("a > beside the command list: %q", got)
	}
	h.key(tea.KeyEsc)
	h.keys("/nothing-like-it")
	h.key(tea.KeyEnter)
	if got := pointed(); len(got) != 0 {
		t.Errorf("a > in an empty table: %q", got)
	}
}

// H8b: the > keeps to its row below a note, and when the table has scrolled.
func TestSelectedRowBelowNote(t *testing.T) {
	res := *tasksRes
	res.note = func(*App, string) string { return "a note" }
	f := fixture()
	for i := 3; i < 40; i++ {
		f.snap.Tasks = append(f.snap.Tasks, &task.Task{ID: "T-" + strconv.Itoa(i), Title: "x", State: task.New, Created: t0})
	}
	h := newWith(t, f, 100, 20)
	v := newTable(&res, "", "")
	h.a.stack = append(h.a.stack, v)
	v.recompute(h.a)
	h.has("│  a note", "│>"+v.rows[0].key)
	h.keys("G")
	h.has("│>" + v.rows[len(v.rows)-1].key)
}

// H9 (D221): what a row's colour says, its cells say too.
func TestNoStateByColourAlone(t *testing.T) {
	f := fixture()
	f.snap.Agents, f.snap.Tasks = nil, nil
	for _, st := range []string{"busy", "idle", "waiting", "error"} {
		f.snap.Agents = append(f.snap.Agents, AgentRow{Name: "a-" + st, State: "running", Status: st})
	}
	for _, st := range []string{"exited", "stopped", "orphan"} {
		f.snap.Agents = append(f.snap.Agents, AgentRow{Name: "a-" + st, State: st})
	}
	all := []string{task.New, task.Assigned, task.InProgress, task.Blocked, task.InReview, task.ChangesRequested, task.Approved, task.InQA, task.QAFailed, task.Accepted, task.Rejected, task.Closed}
	for i, st := range all {
		f.snap.Tasks = append(f.snap.Tasks, &task.Task{ID: "T-" + strconv.Itoa(i+1), Title: "x", State: st, Created: t0})
	}
	h := newWith(t, f, 160, 40)
	check := func(words func(row) []string) {
		t.Helper()
		byText := map[string]string{}
		rows := h.a.top().(*tableView).rows
		if len(rows) == 0 {
			t.Fatal("no rows")
		}
		for _, r := range rows {
			w := strings.Join(words(r), " ")
			if st, seen := byText[w]; seen && st != r.style {
				t.Errorf("%q is drawn in two colours: %s and %s", w, st, r.style)
			}
			byText[w] = r.style
		}
	}
	col := func(names ...string) func(row) []string {
		return func(r row) (out []string) {
			for i, c := range h.a.top().(*tableView).res.cols {
				for _, n := range names {
					if c == n {
						out = append(out, r.cells[i])
					}
				}
			}
			if len(out) != len(names) {
				t.Fatalf("columns %v", names)
			}
			return out
		}
	}
	check(col("STATE", "STATUS"))
	h.cmd("tasks")
	check(col("STATE"))
}
