package runtime

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func launchErr(t *testing.T, runtime string, s Spec) error {
	t.Helper()
	a, err := For(runtime)
	if err != nil {
		t.Fatal(err)
	}
	_, err = a.Launch(s)
	return err
}

func servers(names ...string) *Servers {
	s := Servers{}
	for _, n := range names {
		s[n] = json.RawMessage(`{"command":"` + n + `-mcp"}`)
	}
	return &s
}

func mcpFile(t *testing.T, l Launch, path string) map[string]json.RawMessage {
	t.Helper()
	raw, ok := l.Files[path]
	if !ok {
		t.Fatalf("%s not written; files: %v", path, keys(l.Files))
	}
	var f struct {
		MCPServers map[string]json.RawMessage `json:"mcpServers"`
	}
	if err := json.Unmarshal(raw, &f); err != nil || f.MCPServers == nil {
		t.Fatalf("%s: want {\"mcpServers\": {...}}, got %s (%v)", path, raw, err)
	}
	return f.MCPServers
}

func compact(raw json.RawMessage) string {
	var b bytes.Buffer
	json.Compact(&b, raw)
	return b.String()
}

func keys[V any](m map[string]V) []string {
	var ks []string
	for k := range m {
		ks = append(ks, k)
	}
	return ks
}

// S1 (AC 8): claude-code gets a strict per-agent MCP config; absent key = no flags.
func TestClaudeCodeMCP(t *testing.T) {
	s := spec()
	s.MCP = servers("honcho")
	l := launch(t, "claude-code", s)
	if !strings.HasSuffix(l.Command, " --mcp-config /w/.aw/state/builder-1.mcp.json --strict-mcp-config") {
		t.Fatalf("command: %s", l.Command)
	}
	if got := mcpFile(t, l, "/w/.aw/state/builder-1.mcp.json"); len(got) != 1 || compact(got["honcho"]) != `{"command":"honcho-mcp"}` {
		t.Fatalf("servers: %v", got)
	}
	s.MCP = &Servers{}
	l = launch(t, "claude-code", s)
	if !strings.Contains(l.Command, "--strict-mcp-config") || len(mcpFile(t, l, "/w/.aw/state/builder-1.mcp.json")) != 0 {
		t.Fatalf("[] must still be strict and empty: %s", l.Command)
	}
	l = launch(t, "claude-code", spec())
	if strings.Contains(l.Command, "mcp") || len(l.Files) != 1 {
		t.Fatalf("absent mcp adds nothing: %s %v", l.Command, keys(l.Files))
	}
}

// S3 (D33): pi [] = --no-mcp; a list = its own agent dir with mcp.json and a models.json link.
func TestPiMCP(t *testing.T) {
	s := piSpec()
	s.PiHome = "/home/u/.pi/agent"
	s.MCP = &Servers{}
	if l := launch(t, "pi", s); !strings.HasSuffix(l.Command, " --no-mcp") || strings.Contains(l.Command, "--agent-dir") {
		t.Fatalf("[]: %s", l.Command)
	}
	s.MCP = servers("honcho")
	l := launch(t, "pi", s)
	if !strings.HasSuffix(l.Command, " --agent-dir /w/.aw/state/builder-1.pi") || strings.Contains(l.Command, "--no-mcp") {
		t.Fatalf("list: %s", l.Command)
	}
	if got := mcpFile(t, l, "/w/.aw/state/builder-1.pi/mcp.json"); len(got) != 1 || got["honcho"] == nil {
		t.Fatalf("servers: %v", got)
	}
	if l.Links["/w/.aw/state/builder-1.pi/models.json"] != "/home/u/.pi/agent/models.json" {
		t.Fatalf("models.json must be a link to the pi home's: %v", l.Links)
	}
	if _, copied := l.Files["/w/.aw/state/builder-1.pi/models.json"]; copied {
		t.Fatal("models.json must not be copied (it holds API keys)")
	}
	if l = launch(t, "pi", piSpec()); strings.Contains(l.Command, "mcp") || strings.Contains(l.Command, "--agent-dir") {
		t.Fatalf("absent adds nothing: %s", l.Command)
	}
}

// S4: shell can't run MCP servers.
func TestShellMCP(t *testing.T) {
	s := spec()
	s.MCP = servers("honcho")
	if err := launchErr(t, "shell", s); err == nil || !strings.Contains(err.Error(), "shell") || !strings.Contains(err.Error(), "mcp") {
		t.Fatalf("want error naming shell and mcp, got %v", err)
	}
	s.MCP = &Servers{}
	launch(t, "shell", s)
	s.Allow = []string{"read"} // rule 24, kept: shell has no tools to allow
	if err := launchErr(t, "shell", s); err == nil || !strings.Contains(err.Error(), "shell has no tools") {
		t.Fatalf("shell allow: %v", err)
	}
}

func flagValue(t *testing.T, cmd, flag string) string {
	t.Helper()
	f := strings.Fields(cmd)
	for i := range f {
		if f[i] == flag && i+1 < len(f) {
			return f[i+1]
		}
	}
	return ""
}

// T1 (AC 10) + T2 (AC 11): deny maps per harness and merges with readonly.
func TestToolDeny(t *testing.T) {
	s := spec()
	s.Deny = []string{"web"}
	if got := flagValue(t, launch(t, "claude-code", s).Command, "--disallowedTools"); got != "WebFetch,WebSearch" {
		t.Fatalf("claude deny web: %q", got)
	}
	p := piSpec()
	p.Deny = []string{"bash"}
	if got := flagValue(t, launch(t, "pi", p).Command, "--exclude-tools"); got != "bash" {
		t.Fatalf("pi deny bash: %q", got)
	}
	p.Deny = []string{"web"}
	if c := launch(t, "pi", p).Command; strings.Contains(c, "--exclude-tools") {
		t.Fatalf("pi has no web tool, so denying it adds nothing (D32): %s", c)
	}
	s = spec()
	s.Readonly, s.Deny = true, []string{"bash"}
	if got := flagValue(t, launch(t, "claude-code", s).Command, "--disallowedTools"); got != "Edit,Write,NotebookEdit,Bash" {
		t.Fatalf("claude readonly+bash: %q", got)
	}
	p = piSpec()
	p.Readonly, p.Deny = true, []string{"bash"}
	if got := flagValue(t, launch(t, "pi", p).Command, "--exclude-tools"); got != "edit,write,bash" {
		t.Fatalf("pi readonly+bash: %q", got)
	}
	if got := strings.Join(EffectiveDeny(true, []string{"bash", "edit"}), ","); got != "edit,write,notebook,bash" {
		t.Fatalf("EffectiveDeny: %q", got)
	}
}

// T3: allow limits the tool set.
func TestToolAllow(t *testing.T) {
	s := spec()
	s.Allow = []string{"read", "bash"}
	if got := flagValue(t, launch(t, "claude-code", s).Command, "--tools"); got != "Read,Glob,Grep,Bash" {
		t.Fatalf("claude allow: %q", got)
	}
	p := piSpec()
	p.Allow = []string{"read", "bash"}
	if got := flagValue(t, launch(t, "pi", p).Command, "--tools"); got != "read,grep,find,ls,bash" {
		t.Fatalf("pi allow: %q", got)
	}
}

// T4 (AC 12): a tool an adapter can't express stops the start, naming tool and runtime.
func TestToolErrors(t *testing.T) {
	for _, rt := range []string{"claude-code", "pi"} {
		s := spec()
		s.Deny = []string{"telnet"}
		if err := launchErr(t, rt, s); err == nil || !strings.Contains(err.Error(), `"telnet"`) || !strings.Contains(err.Error(), rt) {
			t.Errorf("%s: want error naming telnet and %s, got %v", rt, rt, err)
		}
	}
	p := piSpec()
	p.Allow = []string{"read", "web"}
	if err := launchErr(t, "pi", p); err == nil || !strings.Contains(err.Error(), `"web"`) || !strings.Contains(err.Error(), "pi") {
		t.Fatalf("pi allow web: %v", err)
	}
}

// T5 (AC 14): every new argument survives a real shell unchanged.
func TestNewArgsSurviveShell(t *testing.T) {
	hostile := "/tmp/it's a \"dir\" $(id) `id`;\n"
	run := func(rt string, s Spec) []string {
		t.Helper()
		s.Cmd = `printf '%s\0'` // NUL-separated: the hostile paths contain newlines
		out, err := exec.Command("sh", "-c", launch(t, rt, s).Command).Output()
		if err != nil {
			t.Fatalf("sh: %v", err)
		}
		return strings.Split(strings.TrimSuffix(string(out), "\x00"), "\x00")
	}
	p := piSpec()
	p.Model, p.PromptFile, p.SettingsFile = "x; touch pwned", hostile+"p.md", hostile+"/state/builder-1.settings.json"
	p.MCP, p.Allow, p.Deny = servers("honcho"), []string{"read"}, []string{"bash"}
	got := strings.Join(run("pi", p), "|")
	want := strings.Join([]string{"--model", p.Model, "--append-system-prompt", p.PromptFile, "--name", "builder-1", "--approve",
		"-e", hostile + "/state/builder-1.pi-status.ts", "--tools", "read,grep,find,ls", "--exclude-tools", "bash",
		"--agent-dir", hostile + "/state/builder-1.pi"}, "|")
	if got != want {
		t.Fatalf("pi args through sh:\n got %q\nwant %q", got, want)
	}
	c := spec()
	c.SettingsFile = hostile + "/state/builder-1.settings.json"
	c.MCP, c.Deny = servers("honcho"), []string{"web"}
	args := run("claude-code", c)
	if strings.Join(args[len(args)-5:], "|") != strings.Join([]string{"--disallowedTools", "WebFetch,WebSearch",
		"--mcp-config", hostile + "/state/builder-1.mcp.json", "--strict-mcp-config"}, "|") {
		t.Fatalf("claude args through sh: %q", args)
	}
}

// R9 (AC 7): node loads the generated extension, which runs aw status and never runs a hostile path.
// Needs node with --experimental-strip-types; it skips without it (rule 29: this branch is only
// covered where node is installed).
func TestPiExtensionRunsInNode(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not installed")
	}
	dir := t.TempDir()
	rec := filepath.Join(dir, "calls")
	aw := filepath.Join(dir, "aw")
	if err := os.WriteFile(aw, []byte("#!/bin/sh\necho \"$@\" >> "+rec+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	load := func(awBin string) string {
		t.Helper()
		s := piSpec()
		s.AwBin = awBin
		ext := filepath.Join(dir, "ext.ts")
		if err := os.WriteFile(ext, launch(t, "pi", s).Files["/w/.aw/state/builder-1.pi-status.ts"], 0o644); err != nil {
			t.Fatal(err)
		}
		harness := filepath.Join(dir, "load.mjs")
		os.WriteFile(harness, []byte(`const m = await import(process.argv[2]);
const on = {};
m.default({ on: (e, f) => { on[e] = f; } });
console.log(Object.keys(on).sort().join(","));
on["agent_start"]();
await new Promise(r => setTimeout(r, 300));
on["session_compact_failed"]({ aborted: true });
await new Promise(r => setTimeout(r, 300));
on["session_compact_failed"]({ aborted: false });
await new Promise(r => setTimeout(r, 300));
`), 0o644)
		out, err := exec.Command(node, "--experimental-strip-types", "--no-warnings", harness, ext).CombinedOutput()
		if err != nil {
			t.Fatalf("node: %v\n%s", err, out)
		}
		return strings.TrimSpace(string(out))
	}
	if got := load(aw); got != "agent_settled,agent_start,session_compact_failed,session_start,ui_prompt_end,ui_prompt_start" {
		t.Fatalf("registered events: %q", got)
	}
	if b, _ := os.ReadFile(rec); string(b) != "status busy\nstatus compact-failed\n" {
		t.Fatalf("agent_start must run `aw status busy`, and only a compaction that failed, not one cancelled, `aw status compact-failed` (D206); recorded %q", b)
	}
	pwned := filepath.Join(dir, "pwned")
	// ESM has no require; getBuiltinModule works there, so a quoting bug would really write the file.
	load("/nonexistent/a\"; process.getBuiltinModule('fs').writeFileSync('" + pwned + "', 'x'); \"")
	if _, err := os.Stat(pwned); err == nil {
		t.Fatal("hostile aw path ran as code")
	}
}

// D212: a read-only agent that may edit its notes keeps Edit and Write, behind a hook; without
// NotesFile, or when the persona denies them itself, nothing changes.
func TestClaudeEditNotes(t *testing.T) {
	settings := func(l Launch) string { return string(l.Files["/w/.aw/state/builder-1.settings.json"]) }
	s := spec()
	s.Readonly, s.NotesFile = true, "/w/.aw/notes/builder-1.md"
	l := launch(t, "claude-code", s)
	if got := flagValue(t, l.Command, "--disallowedTools"); got != "NotebookEdit" {
		t.Fatalf("denied: %q", got)
	}
	for _, want := range []string{"edit-guard /w/.aw/notes/builder-1.md || exit 2", "\"Edit(//w/.aw/notes/builder-1.md)\"", "SessionStart"} {
		if !strings.Contains(settings(l), want) {
			t.Fatalf("settings lack %q:\n%s", want, settings(l))
		}
	}
	s.NotesFile = "/w*/.aw/notes/builder-1.md"
	if got := settings(launch(t, "claude-code", s)); strings.Contains(got, "permissions") || !strings.Contains(got, "edit-guard") {
		t.Fatalf("a path that is a pattern allowed more than one file:\n%s", got)
	}
	for name, f := range map[string]func(*Spec){
		"no notes":     func(s *Spec) { s.NotesFile = "" },
		"denies edit":  func(s *Spec) { s.Deny = []string{"edit"} },
		"denies write": func(s *Spec) { s.Deny = []string{"write"} },
	} {
		s := spec()
		s.Readonly, s.NotesFile = true, "/w/.aw/notes/builder-1.md"
		f(&s)
		l := launch(t, "claude-code", s)
		if got := flagValue(t, l.Command, "--disallowedTools"); got != "Edit,Write,NotebookEdit" || strings.Contains(settings(l), "edit-guard") {
			t.Errorf("%s: denied %q\n%s", name, got, settings(l))
		}
	}
	s = spec()
	s.NotesFile = "/w/.aw/notes/builder-1.md"
	if got := settings(launch(t, "claude-code", s)); strings.Contains(got, "edit-guard") {
		t.Error("an agent that isn't read-only is held to its notes")
	}
	p := piSpec()
	p.Readonly, p.NotesFile = true, "/w/.aw/notes/builder-1.md"
	if got := flagValue(t, launch(t, "pi", p).Command, "--exclude-tools"); got != "edit,write" {
		t.Errorf("pi: %q", got)
	}
}
