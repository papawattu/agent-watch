// Package auto holds the rules aw applies when it acts on remote Loops by itself
// (docs/specs/auto-loops.md): judgment stays with the agents, the rules are aw's code.
package auto

import (
	"fmt"
	"regexp"
	"strings"

	"agent-watch/internal/capacity"
)

// Rules are what a plan must pass before the orchestrator may approve it (A3, D170).
type Rules struct {
	Protect      []string // path globs the plan mustn't mention: * within a directory, ** across them
	MaxPlanBytes int      // 0 = no limit
	TokensPerDay int64    // 0 = no budget
	Spent        int64    // today's Loop tokens
}

// Check is the first rule plan breaks, as a reason a person can act on, or "" when it passes.
func (r Rules) Check(plan string) string {
	if r.MaxPlanBytes > 0 && len(plan) > r.MaxPlanBytes {
		return fmt.Sprintf("the plan is %d bytes, over max_plan_bytes (%d)", len(plan), r.MaxPlanBytes)
	}
	words := pathWords(plan)
	for _, g := range r.Protect {
		re := globRE(g)
		for _, w := range words {
			// D182: a bare word is prose ("no push credentials here"), not a path, unless it's
			// exactly a protected name such as Makefile.
			if !strings.ContainsAny(w, "/.") && w != g {
				continue
			}
			if re.MatchString(w) || re.MatchString(strings.TrimSuffix(w, "/")) { // "secrets/" is the directory
				if w == g {
					return fmt.Sprintf("the plan mentions protected path %q", w)
				}
				return fmt.Sprintf("the plan mentions protected path %q (protected: %s)", w, g)
			}
		}
	}
	if r.TokensPerDay > 0 && r.Spent >= r.TokensPerDay {
		return fmt.Sprintf("today's Loop budget is spent (%s of %s tokens)", capacity.Tokens(r.Spent), capacity.Tokens(r.TokensPerDay))
	}
	return ""
}

// pathWords are the plan's words, stripped of quotes, brackets and trailing punctuation, and
// any leading ./ so "./go.mod" is go.mod.
func pathWords(plan string) []string {
	var out []string
	for _, w := range strings.FieldsFunc(plan, func(r rune) bool {
		return strings.ContainsRune(" \t\n\r`'\"()[]{}<>,;|", r)
	}) {
		w = strings.TrimRight(w, ".:!?")
		w = strings.TrimPrefix(w, "./")
		if w != "" {
			out = append(out, w)
		}
	}
	return out
}

// Match reports whether path matches glob as a protect pattern: ** spans directories (D174).
func Match(glob, path string) bool { return globRE(glob).MatchString(path) }

// globRE matches a whole path against a glob: ** spans directories, * and ? don't.
func globRE(g string) *regexp.Regexp {
	var b strings.Builder
	b.WriteString("^")
	for i := 0; i < len(g); i++ {
		switch c := g[i]; {
		case strings.HasPrefix(g[i:], "**/"):
			b.WriteString("(?:.*/)?")
			i += 2
		case strings.HasPrefix(g[i:], "**"):
			b.WriteString(".*")
			i++
		case c == '*':
			b.WriteString("[^/]*")
		case c == '?':
			b.WriteString("[^/]")
		default:
			b.WriteString(regexp.QuoteMeta(string(c)))
		}
	}
	b.WriteString("$")
	return regexp.MustCompile(b.String())
}
