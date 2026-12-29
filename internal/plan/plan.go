// Package plan finds and reads plan and backlog documents (PLAN*.md and anything that looks like
// one): their status, slices or phases, and backlog items (D62-D67).
package plan

import (
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"agent-watch/internal/fsutil"
	"agent-watch/internal/task"
)

// Plan is one plan or backlog document.
type Plan struct {
	Path    string    `json:"path"` // relative to the project root, with /
	Name    string    `json:"name"`
	Title   string    `json:"title"`
	Status  string    `json:"status"`
	Kind    string    `json:"kind"` // plan | backlog
	Slices  []Slice   `json:"slices"`
	Backlog []Item    `json:"backlog"`
	Updated time.Time `json:"updated"`
}

// Slice is one slice (### B1. Title) or phase (## Phase 0: Title).
type Slice struct {
	ID      string   `json:"id"`
	Title   string   `json:"title"`
	Markers []string `json:"markers,omitempty"`
	Text    string   `json:"text"`
	Line    int      `json:"line"`
}

// Item is one entry of a backlog-like section.
type Item struct {
	Kind    string `json:"kind"` // deferred | decision | risk | limitation
	Section string `json:"section"`
	Text    string `json:"text"` // the first line, without markdown emphasis
	Full    string `json:"full"`
	Ref     string `json:"ref,omitempty"`
	Open    bool   `json:"open"` // decisions: not marked decided
	Line    int    `json:"line"`
}

var (
	headingRE = regexp.MustCompile(`^(#{1,6})\s+(.*?)\s*#*\s*$`)
	statusRE  = regexp.MustCompile(`^(?:>\s*)?\*\*Status[^*]*:\*\*\s*(.+)$`)
	sliceRE   = regexp.MustCompile(`^([A-Z]{1,3}\d+[a-z]?(?:\.\d+)?(?:-[A-Za-z]+)?)\.\s+(.+)$`)
	phaseRE   = regexp.MustCompile(`^Phase\s+(\d+[a-z]?)\s*[:.]\s*(.*)$`)
	needsRE   = regexp.MustCompile(`[.,;]?\s*Needs \*\*([^*]+)\*\*`)
	droppedRE = regexp.MustCompile(`\s*(?:—|-)?\s*DROPPED\b.*$`)
	onlyIfRE  = regexp.MustCompile(`\s*\(only if [^)]*\)`)
	docsRE    = regexp.MustCompile(`\s*\(docs only[^)]*\)`)
	bulletRE  = regexp.MustCompile(`^(?:[-*]|\d+\.)\s+(.*)$`)
	tableSep  = regexp.MustCompile(`^\|[\s|:-]+\|?$`)
	refRE     = regexp.MustCompile(`\b(?:D|R|I|Q|AC)\d+\b`)
)

type heading struct {
	level, line int
	text        string
}

// Parse reads one document. It never fails: what it doesn't recognise is left out (D62).
func Parse(path string, raw []byte) *Plan {
	lines := strings.Split(strings.ReplaceAll(string(raw), "\r\n", "\n"), "\n")
	p := &Plan{Path: path}
	var hs []heading
	fence := false
	for i, l := range lines {
		if strings.HasPrefix(strings.TrimSpace(l), "```") {
			fence = !fence
			continue
		}
		if fence {
			continue
		}
		if m := headingRE.FindStringSubmatch(l); m != nil {
			hs = append(hs, heading{len(m[1]), i, m[2]})
			if len(m[1]) == 1 && p.Title == "" {
				p.Title = m[2]
			}
		}
		if i < 15 && p.Status == "" {
			if m := statusRE.FindStringSubmatch(l); m != nil {
				p.Status = statusPhrase(m[1])
			}
		}
	}
	// end returns the line index where heading k's section ends.
	end := func(k int) int {
		for j := k + 1; j < len(hs); j++ {
			if hs[j].level <= hs[k].level {
				return hs[j].line
			}
		}
		return len(lines)
	}
	parent := "" // the current ## heading, lower case
	for k, h := range hs {
		if h.level <= 2 {
			parent, _, _ = strings.Cut(strings.ToLower(h.text), "(") // "P1 (before Phase 1 slice B2)" isn't a slices section
		}
		inSlices := strings.Contains(parent, "slice") || strings.Contains(parent, "phase")
		if h.level == 2 && inSlices {
			p.Slices = append(p.Slices, tableSlices(lines, h.line+1, end(k))...)
		}
		var s *Slice
		if m := sliceRE.FindStringSubmatch(h.text); m != nil && h.level == 3 && inSlices {
			s = &Slice{ID: m[1]}
			s.Title, s.Markers = markers(m[2])
		} else if m := phaseRE.FindStringSubmatch(h.text); m != nil && h.level == 2 {
			s = &Slice{ID: "Phase " + m[1], Title: strings.TrimSpace(m[2])}
		}
		if s != nil {
			s.Line = h.line + 1
			s.Text = strings.TrimRight(strings.Join(lines[h.line:end(k)], "\n"), "\n ")
			p.Slices = append(p.Slices, *s)
			continue
		}
		if kind := sectionKind(h.text); kind != "" && h.level >= 2 {
			p.Backlog = append(p.Backlog, sectionItems(kind, h.text, lines, h.line+1, end(k))...)
		}
	}
	classify(p)
	return p
}

var cellIDRE = regexp.MustCompile(`^([A-Z]{1,3}\d+[a-z]?(?:\.\d+)?(?:-[A-Za-z]+)?)\b\s*(.*)$`)

// tableSlices are the rows of tables in a slices section whose first ID-like cell names a
// slice: | S1 | What | or | 1 core | **SA1** runtime core | What | (D68).
func tableSlices(lines []string, from, to int) []Slice {
	var out []Slice
	for i := from; i < to; i++ {
		l := strings.TrimSpace(lines[i])
		if !strings.HasPrefix(l, "|") || tableSep.MatchString(l) {
			continue
		}
		cells := strings.Split(strings.Trim(l, "|"), "|")
		for j, c := range cells {
			m := cellIDRE.FindStringSubmatch(plain(c))
			if m == nil {
				continue
			}
			title := strings.TrimSpace(m[2])
			if title == "" && j+1 < len(cells) {
				title = firstSentence(plain(cells[j+1]))
			}
			out = append(out, Slice{ID: m[1], Title: title, Text: lines[i], Line: i + 1})
			break
		}
	}
	return out
}

// firstSentence is s up to its first ". " or ":", at most 80 runes.
func firstSentence(s string) string {
	for _, sep := range []string{". ", ": "} {
		if i := strings.Index(s, sep); i >= 0 {
			s = s[:i]
		}
	}
	s = strings.TrimSuffix(s, ".")
	if r := []rune(s); len(r) > 80 {
		s = string(r[:79]) + "…"
	}
	return s
}

// statusPhrase is the state at the start of a status line: "accepted (PR #144). D58…" -> "accepted".
func statusPhrase(s string) string {
	cut := len(s)
	for _, sep := range []string{". ", " (", ",", ";"} {
		if i := strings.Index(s, sep); i >= 0 && i < cut {
			cut = i
		}
	}
	s = strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(s[:cut]), "."))
	s = strings.ReplaceAll(s, "**", "")
	if r := []rune(s); len(r) > 40 {
		s = string(r[:40]) + "…"
	}
	return s
}

// markers takes the markers out of a slice heading's title, in a fixed order.
func markers(title string) (string, []string) {
	var ms []string
	if m := needsRE.FindStringSubmatch(title); m != nil {
		ms = append(ms, "needs "+m[1])
		title = needsRE.ReplaceAllString(title, "")
	}
	dropped := droppedRE.MatchString(title)
	title = droppedRE.ReplaceAllString(title, "")
	if onlyIfRE.MatchString(title) {
		ms = append(ms, "conditional")
		title = onlyIfRE.ReplaceAllString(title, "")
	}
	if docsRE.MatchString(title) {
		ms = append(ms, "docs only")
		title = docsRE.ReplaceAllString(title, "")
	}
	if dropped {
		ms = append(ms, "dropped")
	}
	return strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(title), ".")), ms
}

// sectionKind classifies a heading as a backlog-like section (D63), or "".
func sectionKind(h string) string {
	h, _, _ = strings.Cut(strings.ToLower(h), "(") // "Review docs (… owner decisions)" isn't one (D68)
	switch {
	case strings.Contains(h, "deferred"):
		return "deferred"
	case strings.Contains(h, "known limitations"), strings.Contains(h, "backlog"):
		return "limitation"
	case strings.Contains(h, "risk"):
		return "risk"
	case strings.Contains(h, "owner decisions"), strings.Contains(h, "decisions needed"), strings.Contains(h, "open decisions"),
		strings.Contains(h, "questions"), strings.Contains(h, "assumptions to confirm"):
		return "decision"
	}
	return ""
}

// sectionItems are a section's top-level bullets, numbered lines and table body rows. Other
// non-empty lines belong to the item before them.
func sectionItems(kind, section string, lines []string, from, to int) []Item {
	var out []Item
	var cur *Item
	fence := false
	for i := from; i < to; i++ {
		l := lines[i]
		if strings.HasPrefix(strings.TrimSpace(l), "```") {
			fence = !fence
		}
		if strings.TrimSpace(l) == "" {
			continue
		}
		first := ""
		switch {
		case fence:
		case tableSep.MatchString(strings.TrimSpace(l)):
			continue
		case strings.HasPrefix(l, "|"):
			if i+1 < to && tableSep.MatchString(strings.TrimSpace(lines[i+1])) {
				continue // the header row
			}
			var cells []string
			for _, c := range strings.Split(strings.Trim(strings.TrimSpace(l), "|"), "|") {
				if c = strings.TrimSpace(c); c != "" {
					cells = append(cells, c)
				}
			}
			first = strings.Join(cells, ": ")
		default:
			if m := bulletRE.FindStringSubmatch(l); m != nil {
				first = m[1]
			}
		}
		if first != "" {
			out = append(out, Item{Kind: kind, Section: section, Text: plain(first), Full: l, Line: i + 1})
			cur = &out[len(out)-1]
			continue
		}
		if cur != nil {
			cur.Full += "\n" + l
		}
	}
	for i := range out {
		out[i].Ref = refRE.FindString(out[i].Full)
		out[i].Open = kind == "decision" && !strings.Contains(strings.ToLower(out[i].Full), "decided")
	}
	return out
}

func plain(s string) string {
	return strings.TrimSpace(strings.ReplaceAll(strings.ReplaceAll(s, "**", ""), "__", ""))
}

// OpenDecisions counts decision items not marked decided.
func (p *Plan) OpenDecisions() int {
	n := 0
	for _, it := range p.Backlog {
		if it.Open {
			n++
		}
	}
	return n
}

// SpecFor is the task spec that links a task to a slice (D65).
func SpecFor(path, id string) string { return path + "#" + strings.ToLower(id) }

// Linked is the task linked to slice id: an open one if there is one, else the last.
func (p *Plan) Linked(tasks []*task.Task, id string) *task.Task {
	spec := SpecFor(p.Path, id)
	var last *task.Task
	for _, t := range tasks {
		if !strings.EqualFold(t.Spec, spec) {
			continue
		}
		if t.Open() {
			return t
		}
		last = t
	}
	return last
}

// Progress is done (accepted or closed) linked slices out of all slices.
func (p *Plan) Progress(tasks []*task.Task) (done, total int) {
	for _, s := range p.Slices {
		if t := p.Linked(tasks, s.ID); t != nil && (t.State == task.Accepted || t.State == task.Closed) {
			done++
		}
	}
	return done, len(p.Slices)
}

// Scanner finds plans under Root, caching parsed files by mtime (D64).
type Scanner struct {
	Root    string
	Exclude []string // globs relative to Root; ** matches any depth
	Now     func() time.Time

	last  time.Time
	plans []*Plan
	cache map[string]cached
	dirs  fsutil.Cache[[]entry]
}

// entry is what matters in a directory: a directory below it to look in, or a .md file.
type entry struct {
	name string
	dir  bool
}

// walk calls f for each .md file under the directory rel of Root ("" = Root), in WalkDir's order. A
// directory is listed again only when it has changed (T-44); one that can't be read is skipped.
func (s *Scanner) walk(rel string, f func(rel string)) {
	dir := filepath.Join(s.Root, filepath.FromSlash(rel))
	es, _ := s.dirs.Get(dir, func() ([]entry, error) {
		ds, err := os.ReadDir(dir)
		var out []entry
		for _, d := range ds {
			n := d.Name()
			if d.IsDir() {
				if !strings.HasPrefix(n, ".") && n != "node_modules" && n != "vendor" {
					out = append(out, entry{n, true})
				}
			} else if strings.EqualFold(path.Ext(n), ".md") {
				out = append(out, entry{n, false})
			}
		}
		return out, err
	})
	for _, e := range es {
		if p := path.Join(rel, e.name); e.dir {
			s.walk(p, f)
		} else {
			f(p)
		}
	}
}

type cached struct {
	mod  time.Time
	size int64
	plan *Plan
}

const rescanEvery = 2 * time.Second

// Scan returns the plans under Root, sorted by path. It walks the tree at most every 2s.
func (s *Scanner) Scan() ([]*Plan, error) {
	now := time.Now()
	if s.Now != nil {
		now = s.Now()
	}
	if !s.last.IsZero() && now.Sub(s.last) < rescanEvery && now.After(s.last.Add(-time.Second)) {
		return s.plans, nil
	}
	if s.cache == nil {
		s.cache = map[string]cached{}
	}
	var excl []*regexp.Regexp
	for _, g := range s.Exclude {
		excl = append(excl, globRE(g))
	}
	seen := map[string]bool{}
	var out []*Plan
	s.walk("", func(rel string) {
		for _, re := range excl {
			if re.MatchString(rel) {
				return
			}
		}
		p := filepath.Join(s.Root, filepath.FromSlash(rel))
		info, err := os.Lstat(p)
		if err != nil {
			return
		}
		seen[rel] = true
		c, ok := s.cache[rel]
		if !ok || !c.mod.Equal(info.ModTime()) || c.size != info.Size() {
			raw, err := os.ReadFile(p)
			if err != nil {
				return
			}
			pl := Parse(rel, raw)
			pl.Updated = info.ModTime()
			c = cached{mod: info.ModTime(), size: info.Size(), plan: pl}
			s.cache[rel] = c
		}
		if listed(c.plan) {
			out = append(out, c.plan)
		}
	})
	for k := range s.cache {
		if !seen[k] {
			delete(s.cache, k)
		}
	}
	name(out)
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	s.last, s.plans = now, out
	return out, nil
}

// listed reports whether a document is a plan or a backlog source.
func listed(p *Plan) bool { return p.Kind != "" }

// classify fills Kind ("" = neither) and a fallback title from the file name (D64).
func classify(p *Plan) {
	base := strings.TrimSuffix(path.Base(p.Path), path.Ext(p.Path))
	lower := strings.ToLower(base)
	if p.Title == "" {
		p.Title = base
	}
	switch {
	case len(p.Slices) > 0 || strings.Contains(lower, "plan"):
		p.Kind = "plan"
	case len(p.Backlog) > 0 || strings.Contains(lower, "backlog"):
		p.Kind = "backlog"
	}
}

// name gives each plan its base name, or its path when the base name is shared.
func name(ps []*Plan) {
	count := map[string]int{}
	base := func(p *Plan) string { return strings.TrimSuffix(path.Base(p.Path), path.Ext(p.Path)) }
	for _, p := range ps {
		count[base(p)]++
	}
	for _, p := range ps {
		p.Name = base(p)
		if count[p.Name] > 1 {
			p.Name = strings.TrimSuffix(p.Path, path.Ext(p.Path))
		}
	}
}

// globRE turns a glob with ** into a regexp over slash paths.
func globRE(g string) *regexp.Regexp {
	var b strings.Builder
	b.WriteString("^")
	for i := 0; i < len(g); i++ {
		switch c := g[i]; {
		case c == '*' && i+1 < len(g) && g[i+1] == '*':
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
