package cli

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"agent-watch/internal/runtime"
)

// D212: a read-only agent with edit_notes may edit its notes and nothing else. This runs the
// generated hook command itself, with the real aw, as Claude Code does: exit 0 lets the edit
// through and only exit 2 blocks it, so every failure must be a 2.
func TestEditGuardHook(t *testing.T) {
	t.Parallel()
	aw := filepath.Join(t.TempDir(), "aw")
	if out, err := exec.Command("go", "build", "-o", aw, "agent-watch/cmd/aw").CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	home := filepath.Join(t.TempDir(), "it's here", ".aw")
	notes := filepath.Join(home, "notes", "orchestrator.md")
	other := filepath.Join(home, "notes", "qa.md")
	os.MkdirAll(filepath.Dir(notes), 0o755)
	hook := func(bin string) string {
		t.Helper()
		a, _ := runtime.For("claude-code")
		l, err := a.Launch(runtime.Spec{Agent: "orchestrator", Readonly: true, NotesFile: notes, AwBin: bin, PromptFile: "/p", SettingsFile: "/s.json"})
		if err != nil {
			t.Fatal(err)
		}
		var s struct {
			Hooks map[string][]struct {
				Matcher string
				Hooks   []struct{ Command string }
			}
		}
		if err := json.Unmarshal(l.Files["/s.json"], &s); err != nil || len(s.Hooks["PreToolUse"]) != 1 {
			t.Fatalf("%v\n%s", err, l.Files["/s.json"])
		}
		return s.Hooks["PreToolUse"][0].Hooks[0].Command
	}
	run := func(bin, in string) (int, string) {
		c := exec.Command("sh", "-c", hook(bin))
		c.Stdin = strings.NewReader(in)
		out, _ := c.CombinedOutput()
		return c.ProcessState.ExitCode(), string(out)
	}
	call := func(cwd, key, file string) string {
		b, _ := json.Marshal(map[string]any{"tool_name": "Write", "cwd": cwd, "tool_input": map[string]string{key: file, "content": "x"}})
		return string(b)
	}
	for name, c := range map[string]struct {
		in   string
		want int
	}{
		"its notes, not there yet": {call("/", "file_path", notes), 0},
		"by a relative path":       {call(home, "file_path", "notes/orchestrator.md"), 0},
		"another's notes":          {call("/", "file_path", other), 2},
		"through its notes":        {call("/", "file_path", filepath.Dir(notes)+"/orchestrator.md/../qa.md"), 2},
		"a longer name":            {call("/", "file_path", notes+".sh"), 2},
		"a relative path":          {call("/tmp", "file_path", "notes/orchestrator.md"), 2},
		"a notebook":               {call("/", "notebook_path", notes), 2},
		"no file":                  {`{"tool_input": {}}`, 2},
		"not JSON":                 {"hello", 2},
		"nothing":                  {"", 2},
	} {
		if got, out := run(aw, c.in); got != c.want || (c.want == 2 && out == "") {
			t.Errorf("%s: exit %d, want %d: %s", name, got, c.want, out)
		}
	}
	if got, _ := run(filepath.Join(home, "no-such-aw"), call("/", "file_path", notes)); got != 2 {
		t.Errorf("a missing aw lets the edit through: exit %d", got)
	}
	os.WriteFile(notes, []byte("x"), 0o644)
	if got, out := run(aw, call("/", "file_path", notes)); got != 0 {
		t.Errorf("its notes: exit %d: %s", got, out)
	}
	os.Remove(notes)
	os.Symlink(other, notes)
	if got, _ := run(aw, call("/", "file_path", notes)); got != 2 {
		t.Errorf("a link in place of its notes: exit %d", got)
	}
}
