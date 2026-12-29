// Package runtime turns an agent + persona into the command that starts its agent CLI.
package runtime

import (
	"bytes"
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
)

// Spec is everything an adapter needs to start one agent.
type Spec struct {
	Agent, Persona string
	Model          string
	Cmd            string // optional override of the program (trusted, from aw.toml)
	Readonly       bool
	NotesFile      string // read-only, but may edit this one file (D212); "" = none
	PromptFile     string
	SettingsFile   string
	AwBin          string   // absolute path of the aw binary, used in hooks
	MCP            *Servers // nil = the harness's own default; empty = none
	Allow, Deny    []string // harness-neutral tool names (D32)
	PiHome         string   // the user's pi agent dir, for models.json (D33)
	// Skill is the agent-watch skill's files (path in the skill dir -> content); nil = none (D59).
	Skill map[string][]byte
	// SessionID (claude-code) and SessionDir (pi) give each agent session its own transcript (D69).
	SessionID, SessionDir string
}

// Servers are MCP server definitions by name, as in .aw/mcp.json.
type Servers map[string]json.RawMessage

// Launch is what to run, plus env and files to write first.
type Launch struct {
	Command string            // shell command string for tmux new-session
	Env     map[string]string // extra env
	Files   map[string][]byte // files to write before starting (path -> content)
	Links   map[string]string // symlinks to make before starting (path -> target)
	Clean   []string          // directories to remove before writing Files (D59)
}

// Adapter knows how to start one kind of agent CLI with a persona applied.
type Adapter interface {
	Launch(s Spec) (Launch, error)
	Program() string // the program it runs when aw.toml sets no cmd
	// Warming is how its prompt cache is kept from running out, or why aw can't do that (D249).
	Warming() (Warming, error)
	// Input finds the input line on a screen captured with its colours, and what stands in it (D251).
	// seen: there is one; without, the screen shows something else, such as a dialog.
	Input(screen string) (text string, seen bool)
	// ShowsInput is whether Input knows this CLI's input line at all.
	ShowsInput() bool
}

// ToolNames are the harness-neutral tool names, in canonical order (D32).
var ToolNames = []string{"read", "edit", "write", "notebook", "bash", "web"}

// readonlyDeny is what readonly: true denies.
var readonlyDeny = []string{"edit", "write", "notebook"}

// EffectiveDeny is deny plus readonly's edit, write and notebook, in canonical order.
func EffectiveDeny(readonly bool, deny []string) []string {
	if readonly {
		deny = append(append([]string{}, readonlyDeny...), deny...)
	}
	return canonical(deny)
}

// canonical orders tool names as ToolNames does and drops duplicates; unknown names go last.
func canonical(names []string) []string {
	var out []string
	seen := map[string]bool{}
	for _, n := range ToolNames {
		for _, x := range names {
			if x == n && !seen[n] {
				out, seen[n] = append(out, n), true
			}
		}
	}
	for _, x := range names {
		if !seen[x] {
			out, seen[x] = append(out, x), true
		}
	}
	return out
}

// toolFlags maps allow and deny through one harness's names (D32). Allowing a tool the harness
// doesn't have is an error; denying one is already true, so it adds nothing.
func toolFlags(runtime string, names map[string][]string, allow, deny []string) (allowed, denied string, err error) {
	known := map[string]bool{}
	for _, n := range ToolNames {
		known[n] = true
	}
	mapNames := func(list []string, mustExist bool) (string, error) {
		var out []string
		for _, n := range list {
			if !known[n] {
				return "", fmt.Errorf("unknown tool %q for runtime %s (known: %s)", n, runtime, strings.Join(ToolNames, ", "))
			}
			mapped, ok := names[n]
			if !ok && mustExist {
				return "", fmt.Errorf("runtime %s has no %q tool to allow", runtime, n)
			}
			out = append(out, mapped...)
		}
		return strings.Join(out, ","), nil
	}
	if allowed, err = mapNames(canonical(allow), true); err != nil {
		return "", "", err
	}
	denied, err = mapNames(deny, false)
	return allowed, denied, err
}

// mcpConfig is a {"mcpServers": ...} document holding only s.
func mcpConfig(s Servers) ([]byte, error) {
	if s == nil {
		s = Servers{}
	}
	return json.MarshalIndent(map[string]Servers{"mcpServers": s}, "", "  ")
}

// For returns the adapter for a persona's runtime name.
func For(name string) (Adapter, error) {
	switch name {
	case "claude-code":
		return claudeCode{}, nil
	case "pi":
		return pi{}, nil
	case "shell":
		return shell{}, nil
	}
	return nil, fmt.Errorf("unknown runtime %q (known: claude-code, pi, shell)", name)
}

// ShellQuote quotes s for POSIX sh.
func ShellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// command joins a trusted program prefix with untrusted, quoted arguments.
// Arguments that are plain words are left unquoted for readability.
func command(program string, args ...string) string {
	parts := []string{program}
	for _, a := range args {
		if a != "" && strings.Trim(a, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789-_./,=:") == "" {
			parts = append(parts, a)
		} else {
			parts = append(parts, ShellQuote(a))
		}
	}
	return strings.Join(parts, " ")
}

type claudeCode struct{}

// claudeTools maps the neutral tool names to Claude Code's.
var claudeTools = map[string][]string{
	"read": {"Read", "Glob", "Grep"}, "edit": {"Edit"}, "write": {"Write"}, "notebook": {"NotebookEdit"},
	"bash": {"Bash"}, "web": {"WebFetch", "WebSearch"},
}

func (claudeCode) Launch(s Spec) (Launch, error) {
	program := s.Cmd
	if program == "" {
		program = "claude"
	}
	var args []string
	if s.Model != "" {
		args = append(args, "--model", s.Model)
	}
	args = append(args, "--append-system-prompt-file", s.PromptFile, "--settings", s.SettingsFile)
	if s.SessionID != "" {
		args = append(args, "--session-id", s.SessionID) // D69: one transcript per agent session
	}
	deny, notes := EffectiveDeny(s.Readonly, s.Deny), ""
	if s.Readonly && s.NotesFile != "" && !slices.Contains(s.Deny, "edit") && !slices.Contains(s.Deny, "write") {
		// D212: it has Edit and Write, and a hook refuses every file but its notes.
		notes = s.NotesFile
		deny = slices.DeleteFunc(deny, func(n string) bool { return n == "edit" || n == "write" })
	}
	allowed, denied, err := toolFlags("claude-code", claudeTools, s.Allow, deny)
	if err != nil {
		return Launch{}, err
	}
	if allowed != "" {
		// --tools limits the built-in tools; --allowedTools would only skip permission prompts (D32).
		args = append(args, "--tools", allowed)
	}
	if denied != "" {
		args = append(args, "--disallowedTools", denied)
	}
	settings, err := hookSettings(s.AwBin, notes)
	if err != nil {
		return Launch{}, err
	}
	files := map[string][]byte{s.SettingsFile: settings}
	if s.MCP != nil {
		path := filepath.Join(filepath.Dir(s.SettingsFile), s.Agent+".mcp.json")
		if files[path], err = mcpConfig(*s.MCP); err != nil {
			return Launch{}, err
		}
		args = append(args, "--mcp-config", path, "--strict-mcp-config")
	}
	l := Launch{Files: files}
	if s.Skill != nil {
		// D59: a per-agent plugin dir holds the skill; nothing goes into the user's ~/.claude.
		dir := filepath.Join(filepath.Dir(s.SettingsFile), s.Agent+".plugin")
		manifest, err := json.MarshalIndent(map[string]string{"name": skillName, "version": "1",
			"description": "agent-watch: mail, tasks and hand-offs with the aw command"}, "", "  ")
		if err != nil {
			return Launch{}, err
		}
		files[filepath.Join(dir, ".claude-plugin", "plugin.json")] = manifest
		addSkill(files, filepath.Join(dir, "skills", skillName), s.Skill)
		l.Clean = []string{dir}
		args = append(args, "--plugin-dir", dir)
	}
	l.Command = command(program, args...)
	return l, nil
}

const skillName = "agent-watch"

// skillDir is where pi and shell agents get the skill: <state>/<agent>.skills/agent-watch.
func skillDir(s Spec) (parent, dir string) {
	parent = filepath.Join(filepath.Dir(s.SettingsFile), s.Agent+".skills")
	return parent, filepath.Join(parent, skillName)
}

func addSkill(files map[string][]byte, dir string, skill map[string][]byte) {
	for rel, b := range skill {
		files[filepath.Join(dir, filepath.FromSlash(rel))] = b
	}
}

// hookSettings is a Claude Code settings document whose hooks report status to the watcher. With
// notes, it also lets the agent edit that one file and no other (D212).
func hookSettings(awBin, notes string) ([]byte, error) {
	if awBin == "" {
		awBin = "aw"
	}
	type hook struct {
		Type    string `json:"type"`
		Command string `json:"command"`
	}
	type group struct {
		Matcher string `json:"matcher,omitempty"`
		Hooks   []hook `json:"hooks"`
	}
	status := func(state string) []group {
		return []group{{Hooks: []hook{{Type: "command", Command: command(awBin, "status", state)}}}}
	}
	hooks := map[string][]group{
		// A new session is idle; without this the watcher would never nudge a fresh agent.
		"SessionStart":     status("idle"),
		"UserPromptSubmit": status("busy"),
		"Stop":             status("idle"),
		// D142: Notification also fires after ~60s of plain idleness ("waiting for your input"),
		// which isn't waiting on the human: only a permission prompt or a question is. The
		// matcher keeps the rest out, and the hook's input is checked too (--notification).
		"Notification": {{Matcher: "permission_prompt|elicitation_dialog",
			Hooks: []hook{{Type: "command", Command: command(awBin, "status", "waiting", "--notification")}}}},
	}
	doc := map[string]any{"hooks": hooks}
	if notes != "" {
		// Only exit code 2 blocks a tool call, so any failure of the guard itself has to become one.
		hooks["PreToolUse"] = []group{{Matcher: "Edit|Write|MultiEdit|NotebookEdit",
			Hooks: []hook{{Type: "command", Command: command(awBin, "edit-guard", notes) + " || exit 2"}}}}
		if !strings.ContainsAny(notes, "*?[](){}!\\") { // it's a pattern: only a plain path means just this file
			doc["permissions"] = map[string][]string{"allow": {"Edit(/" + notes + ")"}}
		}
	}
	return json.MarshalIndent(doc, "", "  ")
}

type pi struct{}

// piTools maps the neutral tool names to pi's. pi has no web or notebook tool.
var piTools = map[string][]string{
	"read": {"read", "grep", "find", "ls"}, "edit": {"edit"}, "write": {"write"}, "bash": {"bash"},
}

func (pi) Launch(s Spec) (Launch, error) {
	program := s.Cmd
	if program == "" {
		program = "pi"
	}
	ext := filepath.Join(filepath.Dir(s.SettingsFile), s.Agent+".pi-status.ts")
	var args []string
	if s.Model != "" {
		args = append(args, "--model", s.Model)
	}
	// --approve: without it pi stops at a project-trust prompt inside tmux.
	args = append(args, "--append-system-prompt", s.PromptFile, "--name", s.Agent, "--approve", "-e", ext)
	if s.SessionDir != "" {
		args = append(args, "--session-dir", s.SessionDir) // D69
	}
	allowed, denied, err := toolFlags("pi", piTools, s.Allow, EffectiveDeny(s.Readonly, s.Deny))
	if err != nil {
		return Launch{}, err
	}
	if allowed != "" {
		args = append(args, "--tools", allowed)
	}
	if denied != "" {
		args = append(args, "--exclude-tools", denied)
	}
	src, err := piStatusExtension(s.AwBin)
	if err != nil {
		return Launch{}, err
	}
	l := Launch{Files: map[string][]byte{ext: src}}
	switch {
	case s.MCP == nil:
	case len(*s.MCP) == 0:
		args = append(args, "--no-mcp")
	default:
		// D2/D33: pi has no per-run MCP config, so the agent gets its own agent dir holding only
		// its servers, plus a link (not a copy: it holds API keys) to the user's models.json.
		dir := filepath.Join(filepath.Dir(s.SettingsFile), s.Agent+".pi")
		if l.Files[filepath.Join(dir, "mcp.json")], err = mcpConfig(*s.MCP); err != nil {
			return Launch{}, err
		}
		l.Links = map[string]string{filepath.Join(dir, "models.json"): filepath.Join(s.PiHome, "models.json")}
		args = append(args, "--agent-dir", dir)
	}
	if s.Skill != nil {
		parent, dir := skillDir(s)
		addSkill(l.Files, dir, s.Skill)
		l.Clean = []string{parent}
		args = append(args, "--skill", dir)
	}
	l.Command = command(program, args...)
	return l, nil
}

// piStatusExtension is a pi extension that reports status to the watcher, like the
// Claude Code hooks. agent_settled, not agent_end: pi may retry or continue after agent_end.
func piStatusExtension(awBin string) ([]byte, error) {
	if awBin == "" {
		awBin = "aw"
	}
	// A JSON string is a valid JS string literal, so the path can never become code.
	var lit bytes.Buffer
	enc := json.NewEncoder(&lit)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(awBin); err != nil {
		return nil, err
	}
	var b strings.Builder
	b.WriteString("// Generated by aw: reports this agent's status to the watcher. Do not edit.\n")
	b.WriteString("import { execFile } from \"node:child_process\";\n\n")
	fmt.Fprintf(&b, "const AW = %s;\n", strings.TrimSpace(lit.String()))
	b.WriteString("const report = (state: string) => { execFile(AW, [\"status\", state], () => {}); };\n\n")
	b.WriteString("export default function (pi: any) {\n")
	for _, e := range [][2]string{{"session_start", "idle"}, {"agent_start", "busy"}, {"agent_settled", "idle"},
		{"ui_prompt_start", "waiting"}, {"ui_prompt_end", "busy"}} {
		fmt.Fprintf(&b, "\tpi.on(%q, () => report(%q));\n", e[0], e[1])
	}
	// D206: a compaction that failed (not one cancelled) is reported, so the watcher can hand the
	// session off before pi retries it after every turn.
	b.WriteString("\tpi.on(\"session_compact_failed\", (e: any) => { if (!e?.aborted) report(\"compact-failed\"); });\n")
	b.WriteString("}\n")
	return []byte(b.String()), nil
}

type shell struct{}

func (shell) Launch(s Spec) (Launch, error) {
	if s.MCP != nil && len(*s.MCP) > 0 {
		return Launch{}, fmt.Errorf("runtime shell can't run mcp servers (%d listed)", len(*s.MCP))
	}
	if len(s.Allow) > 0 {
		return Launch{}, fmt.Errorf("runtime shell has no tools to allow (%s)", strings.Join(s.Allow, ", "))
	}
	program := s.Cmd
	if program == "" {
		program = "bash"
	}
	l := Launch{Command: program, Env: map[string]string{"AW_PERSONA_PROMPT": s.PromptFile}}
	if s.Skill != nil {
		parent, dir := skillDir(s)
		l.Files = map[string][]byte{}
		addSkill(l.Files, dir, s.Skill)
		l.Clean = []string{parent}
		l.Env["AW_SKILL_DIR"] = dir
	}
	return l, nil
}

func (claudeCode) Program() string { return "claude" }
func (pi) Program() string         { return "pi" }
func (shell) Program() string      { return "bash" }
