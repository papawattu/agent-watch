package ui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

// K1 (D85)
func TestSkin(t *testing.T) {
	s, err := ParseSkin([]byte("status.busy: \"#00ff00\"\nframe.crumbs: \"21\"\n"), "dark")
	if err != nil {
		t.Fatal(err)
	}
	if s["status.busy"] != "#00ff00" || s["frame.crumbs"] != "21" {
		t.Fatalf("skin: %v", s)
	}
	for doc, mention := range map[string]string{
		"status.bsy: \"1\"\n":    "status.bsy",
		"status.busy: \"300\"\n": "300",
		"body: \"#12\"\n":        "#12",
	} {
		if _, err := ParseSkin([]byte(doc), "dark"); err == nil || !strings.Contains(err.Error(), mention) {
			t.Errorf("%q: want an error naming %q, got %v", doc, mention, err)
		}
	}
	busy, crumbs := styles["busy"].GetForeground(), crumbStyle.GetBackground()
	restore := ApplySkin(s)
	if styles["busy"].GetForeground() != lipgloss.Color("#00ff00") || crumbStyle.GetBackground() != lipgloss.Color("21") {
		t.Fatalf("applied: %v %v", styles["busy"].GetForeground(), crumbStyle.GetBackground())
	}
	if styles["idle"].GetForeground() != lipgloss.Color("#00ffff") {
		t.Fatal("a partial skin keeps the other colours")
	}
	restore()
	if styles["busy"].GetForeground() != busy || crumbStyle.GetBackground() != crumbs {
		t.Fatal("restore")
	}
}

// K2 (D85)
func TestLoadSkin(t *testing.T) {
	home, user := t.TempDir(), t.TempDir()
	if s, err := LoadSkin(home, user, "dark"); err != nil || len(s) != 0 {
		t.Fatalf("no files: %v %v", s, err)
	}
	os.MkdirAll(filepath.Join(user, "aw"), 0o755)
	os.WriteFile(filepath.Join(user, "aw", "skin.yaml"), []byte("body: \"1\"\n"), 0o644)
	if s, _ := LoadSkin(home, user, "dark"); s["body"] != "1" {
		t.Fatalf("user skin: %v", s)
	}
	os.WriteFile(filepath.Join(home, "skin.yaml"), []byte("body: \"2\"\n"), 0o644)
	if s, _ := LoadSkin(home, user, "dark"); s["body"] != "2" {
		t.Fatalf("project skin wins: %v", s)
	}
	os.WriteFile(filepath.Join(home, "skin.yaml"), []byte("bdy: \"2\"\n"), 0o644)
	if _, err := LoadSkin(home, user, "dark"); err == nil || !strings.Contains(err.Error(), filepath.Join(home, "skin.yaml")) {
		t.Fatalf("a broken skin names its file: %v", err)
	}
}

func newOpts(t *testing.T, f *fake, w, h int, o Options) *harness {
	hs := &harness{t: t, f: f, now: t0, w: w, h: h}
	o.Now = func() time.Time { return hs.now }
	o.Version = "test"
	hs.a = New(f, o)
	hs.send(tea.WindowSizeMsg{Width: w, Height: h})
	hs.run(hs.a.Init())
	hs.send(tickMsg{})
	return hs
}

// K3 (D86)
func TestUIOptions(t *testing.T) {
	plain := newOpts(t, fixture(), 100, 20, Options{})
	plain.has("Project:", "┌─┐┬ ┬", "<agents>")
	h := newOpts(t, fixture(), 100, 20, Options{Headless: true})
	h.lacks("Project:")
	h.has("<agents>")
	h = newOpts(t, fixture(), 100, 20, Options{Logoless: true})
	h.has("Project:")
	h.lacks("┌─┐┬ ┬")
	h = newOpts(t, fixture(), 100, 20, Options{Crumbsless: true})
	h.lacks("<agents>")
	if h.a.bodyHeight() != plain.a.bodyHeight()+1 {
		t.Fatalf("crumbsless body %d, plain %d", h.a.bodyHeight(), plain.a.bodyHeight())
	}
	h = newOpts(t, fixture(), 100, 20, Options{DefaultView: "tasks"})
	h.has("Tasks(all)")
	if !ValidView("tasks") || !ValidView("usage") || ValidView("nope") || ValidView("quit") {
		t.Fatal("ValidView")
	}
}

// K4 (D87)
func TestNumberScopes(t *testing.T) {
	h := newOpts(t, fixture(), 120, 30, Options{Favorites: []string{"reviewer", "builder-2"}})
	h.cmd("mail")
	h.keys("1")
	h.has("Mail(human)")
	h.keys("2")
	h.has("Mail(reviewer)")
	h.keys("0")
	h.has("Mail(all)")
	h.cmd("agents")
	h.keys("3")
	if got := h.rowKeys(); got != "builder-2" {
		t.Fatalf("favourite 3: %s", got)
	}
	h.keys("0")
	if got := h.rowKeys(); got != "builder-1,builder-2,reviewer" {
		t.Fatalf("0 clears: %s", got)
	}
	h.keys("4") // two favourites: 2 and 3
	h.has("no favourite 4")
	h.keys("1")
	h.has("1 is the human")
	h.cmd("tasks")
	h.keys("2") // reviewer: reviews both tasks
	if got := h.rowKeys(); got != "T-1,T-2" {
		t.Fatalf("tasks naming reviewer: %s", got)
	}
	h.keys("3") // builder-2 owns T-2
	if got := h.rowKeys(); got != "T-2" {
		t.Fatalf("tasks naming builder-2: %s", got)
	}
	h.cmd("usage")
	h.keys("1")
	h.has("Usage(hour)")
}

// K5 (D88)
func TestEdit(t *testing.T) {
	f := teamFixture()
	h := newWith(t, f, 120, 30)
	_, cmd := h.a.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("e")})
	if cmd == nil || h.f.count("edit config ") != 1 {
		t.Fatalf("e on agents: cmd=%v calls=%q", cmd != nil, h.f.calls)
	}
	loads := h.f.count("load")
	h.send(editedMsg{what: "aw.toml"})
	if h.f.count("load") != loads+1 {
		t.Fatal("no reload after edit")
	}
	h.has("restart")
	h.cmd("personas")
	_, cmd = h.a.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("e")})
	if cmd == nil || h.f.count("edit persona builder") != 1 {
		t.Fatalf("e on personas: %q", h.f.calls)
	}
	h.f.actErr = os.ErrPermission
	_, cmd = h.a.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("e")})
	if cmd != nil {
		t.Fatal("a failed Edit execs nothing")
	}
	h.has("permission denied")
}
