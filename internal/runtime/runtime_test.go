package runtime

import (
	"encoding/json"
	"os/exec"
	"strings"
	"testing"
)

func spec() Spec {
	return Spec{Agent: "builder-1", Persona: "builder", Model: "claude-sonnet-5-5",
		PromptFile: "/w/.aw/prompts/builder-1.md", SettingsFile: "/w/.aw/state/builder-1.settings.json", AwBin: "/usr/local/bin/aw"}
}

func launch(t *testing.T, runtime string, s Spec) Launch {
	t.Helper()
	a, err := For(runtime)
	if err != nil {
		t.Fatal(err)
	}
	l, err := a.Launch(s)
	if err != nil {
		t.Fatal(err)
	}
	return l
}

// R1
func TestClaudeCodeCommand(t *testing.T) {
	l := launch(t, "claude-code", spec())
	want := "claude --model claude-sonnet-5-5 --append-system-prompt-file /w/.aw/prompts/builder-1.md --settings /w/.aw/state/builder-1.settings.json"
	if l.Command != want {
		t.Fatalf("command:\n got %s\nwant %s", l.Command, want)
	}
	s := spec()
	s.Readonly = true
	s.Cmd = "/opt/claude/bin/claude --verbose"
	l = launch(t, "claude-code", s)
	if !strings.HasPrefix(l.Command, "/opt/claude/bin/claude --verbose --model ") ||
		!strings.HasSuffix(l.Command, " --disallowedTools Edit,Write,NotebookEdit") {
		t.Fatalf("override/readonly: %s", l.Command)
	}
}

// R2
func TestClaudeCodeHooks(t *testing.T) {
	l := launch(t, "claude-code", spec())
	raw, ok := l.Files["/w/.aw/state/builder-1.settings.json"]
	if !ok {
		t.Fatalf("settings file not produced: %v", l.Files)
	}
	var settings struct {
		Hooks map[string][]struct {
			Matcher string                           `json:"matcher"`
			Hooks   []struct{ Type, Command string } `json:"hooks"`
		} `json:"hooks"`
	}
	if err := json.Unmarshal(raw, &settings); err != nil {
		t.Fatalf("invalid JSON: %v\n%s", err, raw)
	}
	// W12: SessionStart reports idle, or a fresh agent would never be nudged.
	// D142: Notification only for a prompt or a question, and aw checks the hook's input too.
	for event, want := range map[string][2]string{"SessionStart": {"idle", ""}, "UserPromptSubmit": {"busy", ""}, "Stop": {"idle", ""},
		"Notification": {"waiting --notification", "permission_prompt|elicitation_dialog"}} {
		h := settings.Hooks[event]
		if len(h) != 1 || len(h[0].Hooks) != 1 || h[0].Hooks[0].Type != "command" ||
			h[0].Hooks[0].Command != "/usr/local/bin/aw status "+want[0] || h[0].Matcher != want[1] {
			t.Errorf("%s hook: %+v", event, h)
		}
	}
}

// R3
func TestShellAdapter(t *testing.T) {
	l := launch(t, "shell", spec())
	if l.Command != "bash" || l.Env["AW_PERSONA_PROMPT"] != "/w/.aw/prompts/builder-1.md" {
		t.Fatalf("shell launch: %+v", l)
	}
}

// R4
func TestUnknownRuntime(t *testing.T) {
	if _, err := For("gpt-cli"); err == nil || !strings.Contains(err.Error(), "gpt-cli") {
		t.Fatalf("want error naming runtime, got %v", err)
	}
}

// R5 (rule 6): hostile values survive a real shell unchanged.
func TestCommandSurvivesShell(t *testing.T) {
	s := spec()
	s.Model = "x; touch pwned $(id) `id`"
	s.PromptFile = "/tmp/it's a \"prompt\"\n.md"
	s.SettingsFile = "/tmp/set tings.json"
	s.Cmd = `printf '%s\n'` // print each argument on its own line instead of running claude
	l := launch(t, "claude-code", s)
	out, err := exec.Command("sh", "-c", l.Command).Output()
	if err != nil {
		t.Fatalf("sh: %v", err)
	}
	want := strings.Join([]string{"--model", s.Model, "--append-system-prompt-file", s.PromptFile, "--settings", s.SettingsFile}, "\n") + "\n"
	if string(out) != want {
		t.Fatalf("args through sh:\n got %q\nwant %q", out, want)
	}
	if ShellQuote("") != "''" {
		t.Fatal("empty string must quote to ''")
	}
}

func piSpec() Spec {
	s := spec()
	s.Model = "vllm/qwen3.8-27b"
	return s
}

// R6: pi gets the persona prompt, the model, a name, and the status extension.
func TestPiCommand(t *testing.T) {
	l := launch(t, "pi", piSpec())
	want := "pi --model vllm/qwen3.8-27b --append-system-prompt /w/.aw/prompts/builder-1.md --name builder-1 --approve -e /w/.aw/state/builder-1.pi-status.ts"
	if l.Command != want {
		t.Fatalf("command:\n got %s\nwant %s", l.Command, want)
	}
	s := piSpec()
	s.Readonly = true
	s.Cmd = "/opt/pi/bin/pi --verbose"
	l = launch(t, "pi", s)
	if !strings.HasPrefix(l.Command, "/opt/pi/bin/pi --verbose --model ") ||
		!strings.HasSuffix(l.Command, " --exclude-tools edit,write") {
		t.Fatalf("override/readonly: %s", l.Command)
	}
	s = piSpec()
	s.Model = ""
	if l = launch(t, "pi", s); strings.Contains(l.Command, "--model") {
		t.Fatalf("empty model must leave pi's default: %s", l.Command)
	}
}

// R7: the status extension reports the same states as the Claude Code hooks.
func TestPiStatusExtension(t *testing.T) {
	l := launch(t, "pi", piSpec())
	raw, ok := l.Files["/w/.aw/state/builder-1.pi-status.ts"]
	if !ok {
		t.Fatalf("extension not produced: %v", l.Files)
	}
	src := string(raw)
	for event, state := range map[string]string{"session_start": "idle", "agent_start": "busy", "agent_settled": "idle", "ui_prompt_start": "waiting", "ui_prompt_end": "busy"} {
		if !strings.Contains(src, `pi.on("`+event+`", () => report("`+state+`"))`) {
			t.Errorf("%s -> %s missing:\n%s", event, state, src)
		}
	}
	if !strings.Contains(src, `pi.on("session_compact_failed", (e: any) => { if (!e?.aborted) report("compact-failed"); });`) { // D206
		t.Errorf("failed compaction not reported:\n%s", src)
	}
	if !strings.Contains(src, `const AW = "/usr/local/bin/aw";`) {
		t.Errorf("aw binary not baked in:\n%s", src)
	}
}

// R8: a hostile aw path is a valid JS string literal, not code.
func TestPiExtensionQuotesAwBin(t *testing.T) {
	s := piSpec()
	s.AwBin = "/tmp/a\"; process.exit(1); \"\n"
	src := string(launch(t, "pi", s).Files["/w/.aw/state/builder-1.pi-status.ts"])
	if !strings.Contains(src, `const AW = "/tmp/a\"; process.exit(1); \"\n";`) {
		t.Fatalf("aw path not escaped:\n%s", src)
	}
}
