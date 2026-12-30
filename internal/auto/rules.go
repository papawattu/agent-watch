// Package auto holds the rules aw applies when it acts on remote Loops by itself
// (docs/specs/auto-loops.md): judgment stays with the agents, the rules are aw's code.
package auto

import (
	"fmt"
	"regexp"
	"slices"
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

// Spent starts Check's answer when only the day's budget stops a plan: tomorrow it won't.
const Spent = "today's Loop budget is spent"

// Check is the first rule plan breaks, as a reason a person can act on, or "" when it passes.
// A protected path the plan only mentions doesn't stop it, one it says it will change does (D197).
func (r Rules) Check(plan string) string {
	if r.MaxPlanBytes > 0 && len(plan) > r.MaxPlanBytes {
		return fmt.Sprintf("the plan is %d bytes, over max_plan_bytes (%d)", len(plan), r.MaxPlanBytes)
	}
	for _, s := range sentences(plan) {
		words := pathWords(s)
		for i, w := range words {
			g := r.protected(w)
			if g == "" || !changes(words[:i]) {
				continue
			}
			if w == g {
				return fmt.Sprintf("the plan changes protected path %q", w)
			}
			return fmt.Sprintf("the plan changes protected path %q (protected: %s)", w, g)
		}
	}
	if r.TokensPerDay > 0 && r.Spent >= r.TokensPerDay {
		return fmt.Sprintf(Spent+" (%s of %s tokens)", capacity.Tokens(r.Spent), capacity.Tokens(r.TokensPerDay))
	}
	return ""
}

// Mentions names the protected paths plan mentions, for whoever decides on it, or "" with none.
// Plans and backlogs name files such as .github/workflows/ci.yml as context, so a mention doesn't
// stop a plan (D197); a diff that touches one still isn't merged by aw (D174).
func (r Rules) Mentions(plan string) string {
	var found []string
	seen := map[string]bool{}
	for _, w := range pathWords(plan) {
		g := r.protected(w)
		if g == "" || seen[w] {
			continue
		}
		seen[w] = true
		if w == g {
			found = append(found, fmt.Sprintf("%q", w))
		} else {
			found = append(found, fmt.Sprintf("%q (protected: %s)", w, g))
		}
	}
	if len(found) == 0 {
		return ""
	}
	return "The plan mentions protected paths: " + strings.Join(found, ", ") +
		". Mentioning one is fine, but aw won't merge a change to one by itself: if the plan changes one, reject it or leave it to the human."
}

// protected is the protect glob path word w matches, or "".
func (r Rules) protected(w string) string {
	for _, g := range r.Protect {
		// D182: a bare word is prose ("no push credentials here"), not a path, unless it's
		// exactly a protected name such as Makefile.
		if !strings.ContainsAny(w, "/.") && w != g {
			continue
		}
		if re := globRE(g); re.MatchString(w) || re.MatchString(strings.TrimSuffix(w, "/")) { // "secrets/" is the directory
			return g
		}
	}
	return ""
}

// changeWords say a plan will change what follows them in a sentence; negations say it won't.
var (
	changeWords = strings.Fields(`edit edits edited editing update updates updated updating change changes
		changed changing modify modifies modified modifying add adds added adding create creates created
		creating write writes writing rewrite rewrites rewriting replace replaces replaced replacing
		delete deletes deleted deleting remove removes removed removing rename renames renamed renaming
		move moves moved moving bump bumps bumped bumping touch touches touched touching patch patches
		patched patching overwrite overwrites overwriting`)
	negations = strings.Fields(`not no never without don dont doesn won nor avoid leave keep`) // pathWords splits don't at the quote
)

// changes reports whether the words before a path in its sentence say it will be changed (D197):
// a change word, with no negation before the path.
func changes(before []string) bool {
	change := false
	for _, w := range before {
		w = strings.ToLower(strings.Trim(w, "*_:-"))
		if slices.Contains(negations, w) {
			return false
		}
		if slices.Contains(changeWords, w) {
			change = true
		}
	}
	return change
}

// sentences splits plan at line ends, semicolons and a full stop before a space, keeping the
// dots inside paths.
func sentences(plan string) []string {
	return sentenceEnd.Split(plan, -1)
}

var sentenceEnd = regexp.MustCompile(`[\n;]|[.!?](\s|$)`)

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
