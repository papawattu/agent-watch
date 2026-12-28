package config

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// SetAgentHarness returns aw.toml's text with agent name's own harness set (D139): runtime, and
// for a local runtime its model. It edits the agent's [[agent]] block in place, keeping every
// other line and comment, or appends a block for an agent that has none (a [team] agent). For
// coxswain the block's model line is left alone: the Loop template sets the model.
// A local runtime comments the block's template line out (#28): a template only means something
// for coxswain Loops, and config refuses a template with a local runtime.
func SetAgentHarness(data []byte, name, rt, model string) ([]byte, error) {
	lines := strings.SplitAfter(string(data), "\n")
	start, end := agentBlock(lines, name)
	type edit struct {
		key, value string
		comment    bool // comment the line out instead of setting or removing it
	}
	edits := []edit{{key: "runtime", value: rt}}
	if rt != "coxswain" {
		edits = append(edits,
			edit{key: "template", comment: true}, // before the model, so the model lands above the comment
			edit{key: "model", value: model})
	}
	if start < 0 {
		var b strings.Builder
		b.WriteString(string(data))
		if len(data) > 0 && !strings.HasSuffix(string(data), "\n") {
			b.WriteString("\n")
		}
		fmt.Fprintf(&b, "\n# %s's harness, saved with aw harness --save (D139).\n[[agent]]\nname    = %s\n", name, strconv.Quote(name))
		for _, e := range edits {
			if e.value != "" {
				fmt.Fprintf(&b, "%-7s = %s\n", e.key, strconv.Quote(e.value))
			}
		}
		return []byte(b.String()), nil
	}
	for _, e := range edits {
		i := keyLine(lines[start:end], e.key)
		switch {
		case e.comment:
			if i >= 0 {
				lines[start+i] = "# " + strings.TrimLeft(lines[start+i], " \t")
			}
		case i >= 0 && e.value == "":
			lines = append(lines[:start+i], lines[start+i+1:]...)
			end--
		case i >= 0:
			lines[start+i] = replaceValue(lines[start+i], e.value)
		case e.value != "":
			at := lastKey(lines, start, end) + 1
			line := fmt.Sprintf("%-7s = %s\n", e.key, strconv.Quote(e.value))
			lines = append(lines[:at], append([]string{line}, lines[at:]...)...)
			end++
		}
	}
	return []byte(strings.Join(lines, "")), nil
}

var (
	tableRe = regexp.MustCompile(`^\s*\[`)
	agentRe = regexp.MustCompile(`^\s*\[\[\s*agent\s*\]\]`)
)

// agentBlock finds the [[agent]] block whose name is name: its header line and the line after its
// last one, or -1, -1.
func agentBlock(lines []string, name string) (int, int) {
	for i := 0; i < len(lines); i++ {
		if !agentRe.MatchString(lines[i]) {
			continue
		}
		end := i + 1
		for end < len(lines) && !tableRe.MatchString(lines[end]) {
			end++
		}
		// Comment lines just before the next table belong to it, not to this block.
		for end-1 > i && strings.HasPrefix(strings.TrimSpace(lines[end-1]), "#") {
			end--
		}
		if j := keyLine(lines[i:end], "name"); j >= 0 && value(lines[i+j]) == name {
			return i, end
		}
		i = end - 1
	}
	return -1, -1
}

// lastKey is the index of the block's last key line: new keys go after it, before blank lines.
func lastKey(lines []string, start, end int) int {
	for i := end - 1; i > start; i-- {
		if t := strings.TrimSpace(lines[i]); t != "" && !strings.HasPrefix(t, "#") {
			return i
		}
	}
	return start
}

// keyLine is the index of the line in block that sets key, or -1.
func keyLine(block []string, key string) int {
	re := regexp.MustCompile(`^\s*` + regexp.QuoteMeta(key) + `\s*=`)
	for i, l := range block {
		if re.MatchString(l) {
			return i
		}
	}
	return -1
}

var valueRe = regexp.MustCompile(`^(\s*[A-Za-z_-]+\s*=\s*)("(?:[^"\\]|\\.)*"|'[^']*')(.*)$`)

// value is a key line's string value.
func value(line string) string {
	m := valueRe.FindStringSubmatch(strings.TrimRight(line, "\r\n"))
	if m == nil {
		return ""
	}
	if strings.HasPrefix(m[2], "'") {
		return strings.Trim(m[2], "'")
	}
	v, err := strconv.Unquote(m[2])
	if err != nil {
		return ""
	}
	return v
}

// replaceValue sets a key line's string value, keeping its spacing. A trailing comment is kept
// only if the value is unchanged: it described the old value.
func replaceValue(line, v string) string {
	if value(line) == v {
		return line
	}
	nl := line[len(strings.TrimRight(line, "\r\n")):]
	m := valueRe.FindStringSubmatch(strings.TrimRight(line, "\r\n"))
	if m == nil { // not a plain string value: rewrite the line
		key := strings.TrimSpace(strings.SplitN(line, "=", 2)[0])
		return fmt.Sprintf("%-7s = %s%s", key, strconv.Quote(v), nl)
	}
	return m[1] + strconv.Quote(v) + nl
}
