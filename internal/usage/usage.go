// Package usage reads token use from the harness transcripts of the sessions aw started
// (Claude Code and pi), incrementally, and sums it (D69-D73). It never writes a transcript.
package usage

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"agent-watch/internal/fsutil"
)

// Price is USD per million tokens.
type Price struct {
	Input      float64 `toml:"input"`
	Output     float64 `toml:"output"`
	CacheWrite float64 `toml:"cache_write"`
	CacheRead  float64 `toml:"cache_read"`
}

// Turn is one model response.
type Turn struct {
	Agent      string    `json:"agent"`
	Runtime    string    `json:"runtime"`
	Model      string    `json:"model"`
	Time       time.Time `json:"time"`
	In         int64     `json:"in"`
	Out        int64     `json:"out"`
	CacheWrite int64     `json:"cache_write"`
	CacheRead  int64     `json:"cache_read"`
	Cost       float64   `json:"cost"`
	CostKnown  bool      `json:"cost_known"`
	Tools      []string  `json:"tools,omitempty"`
	ToolErrors int       `json:"tool_errors"`
	Wake       string    `json:"wake,omitempty"` // set by Attribute (D76)
	Task       string    `json:"task,omitempty"`

	Endpoint string        `json:"endpoint,omitempty"`  // the provider asked: pi's name for it, or anthropic
	CacheSet time.Duration `json:"cache_set,omitempty"` // the lifetime set in aw.toml (D252): wins over CacheLife

	// The prompt cache (D245): how long what the turn left in it lives (0 = unknown), and why the
	// turn wrote again what the one before it had there ("" = it didn't), with how many tokens.
	CacheLife time.Duration `json:"cache_life,omitempty"`
	Rebuild   string        `json:"rebuild,omitempty"`
	Rewritten int64         `json:"rewritten,omitempty"`
	// For the cache warmer (D249). Began is when the turn's request went out, as near as the transcript
	// says: the cache's lifetime counts from there. Zero = not known, so go by Time.
	Began     time.Time `json:"began,omitzero"`
	Warmed    time.Time `json:"warmed,omitzero"`     // when the harness itself last used the cache again after it (pi, D252)
	Side      bool      `json:"side,omitempty"`      // a sub-agent's: not the main conversation's cache
	Compacted bool      `json:"compacted,omitempty"` // the context was summarized after it
}

// Life is how long what the turn left in the prompt cache lives: as set in aw.toml, else as the
// transcript says; 0 = unknown.
func (t Turn) Life() time.Duration {
	if t.CacheSet > 0 {
		return t.CacheSet
	}
	return t.CacheLife
}

// CacheUsed is when the cache's lifetime last began, as near as the transcript says.
func (t Turn) CacheUsed() time.Time {
	at := t.Began
	if at.IsZero() {
		at = t.Time
	}
	if t.Warmed.After(at) {
		return t.Warmed
	}
	return at
}

// Lives are the cache lifetimes set in aw.toml (D252). An agent's wins over its endpoint's.
type Lives struct {
	Agents    map[string]time.Duration `json:"agents,omitempty"`
	Endpoints map[string]time.Duration `json:"endpoints,omitempty"`
}

func (l Lives) of(agent, endpoint string) time.Duration {
	if d := l.Agents[agent]; d > 0 {
		return d
	}
	return l.Endpoints[endpoint]
}

func (l Lives) equal(o Lives) bool {
	return maps.Equal(l.Agents, o.Agents) && maps.Equal(l.Endpoints, o.Endpoints)
}

// Tokens is every token the turn moved: in, out, cache write and cache read (D70).
func (t Turn) Tokens() int64 { return t.In + t.Out + t.CacheWrite + t.CacheRead }

// Source is one agent's transcript: a file (claude-code) or a directory of them (pi).
type Source struct{ Agent, Runtime, Path string }

// Session is one start of an agent (from agent.SessionRecord).
type Session struct{ ID, Runtime string }

// Sources are the transcripts of an agent's sessions that exist (D69): for claude-code
// <claudeHome>/projects/*/<id>.jsonl, for pi the agent's sessions dir.
func Sources(claudeHome, agent string, sessions []Session, piDir string) []Source {
	return NewFinder(claudeHome).Sources(agent, sessions, piDir)
}

// Finder is Sources for several agents at one moment: it looks at Claude Code's directories once.
type Finder struct {
	claudeHome string
	projects   func() []projectDir
}

// projectDir is one of Claude Code's project directories, with the names in it.
type projectDir struct {
	path  string
	names map[string]bool
}

func NewFinder(claudeHome string) *Finder {
	return &Finder{claudeHome, sync.OnceValue(func() []projectDir { return listProjects(filepath.Join(claudeHome, "projects")) })}
}

// Sources is Sources of the package, for f's claudeHome.
func (f *Finder) Sources(agent string, sessions []Session, piDir string) []Source {
	var out []Source
	pi := false
	for _, s := range sessions {
		switch s.Runtime {
		case "claude-code":
			if s.ID == "" || strings.ContainsAny(s.ID, `/\*?[`) {
				continue
			}
			for _, m := range f.transcripts(s.ID) {
				out = append(out, Source{Agent: agent, Runtime: s.Runtime, Path: m})
			}
		case "pi":
			pi = true
		}
	}
	if pi {
		if st, err := os.Stat(piDir); err == nil && st.IsDir() {
			out = append(out, Source{Agent: agent, Runtime: "pi", Path: piDir})
		}
	}
	return out
}

// transcriptPaths remembers where each Claude Code session's transcript was found: it never
// moves. Sessions with no transcript yet aren't remembered, so they are looked for again.
var transcriptPaths sync.Map

// listings are the names in Claude Code's directories: many old sessions have no transcript any
// more, and each refresh looks for them all (T-44).
var listings fsutil.Cache[map[string]bool]

// names lists dir, nothing when it can't be read.
func names(dir string) map[string]bool {
	out, _ := listings.Get(dir, func() (map[string]bool, error) {
		ents, err := os.ReadDir(dir)
		out := make(map[string]bool, len(ents))
		for _, e := range ents {
			out[e.Name()] = true
		}
		return out, err
	})
	return out
}

func listProjects(root string) []projectDir {
	var out []projectDir
	for _, n := range slices.Sorted(maps.Keys(names(root))) {
		p := filepath.Join(root, n)
		out = append(out, projectDir{p, names(p)})
	}
	return out
}

func (f *Finder) transcripts(id string) []string {
	key := f.claudeHome + "\x00" + id
	if v, ok := transcriptPaths.Load(key); ok {
		return v.([]string)
	}
	var ms []string
	for _, d := range f.projects() {
		if d.names[id+".jsonl"] {
			ms = append(ms, filepath.Join(d.path, id+".jsonl"))
		}
	}
	if len(ms) > 0 {
		transcriptPaths.Store(key, ms)
	}
	return ms
}

// Reader reads transcripts incrementally (D72). It isn't safe for concurrent use.
type Reader struct {
	Prices    map[string]Price // applied on every Read, to old turns too
	Lives     Lives            // on a change every transcript is read again: which turns were cold starts goes by them
	Since     time.Time        // a transcript last written before this isn't opened (zero = read all)
	BytesRead int64            // bytes read from disk, over the reader's life
	Skipped   int              // lines that didn't parse
	Redone    int              // turns Attributed sorted and attributed, over the reader's life

	files   map[string]*file
	lives   Lives // what files were read with
	unsaved int64 // bytes taken in since the last Save
	merged  merged
	dirs    fsutil.Cache[[]string] // the transcripts in each of pi's directories
}

type file struct {
	offset int64
	turns  []Turn         // with the cost the harness reported, before Prices
	byMsg  map[string]int // claude message id -> turn
	byTool map[string]int // tool call id -> turn
	state  cacheState

	dirty bool      // some turns changed since the last merge, the first of them at from
	from  time.Time // see dirty

	latest time.Time // the last turn's time at the last merge
}

// Read returns every turn of the sources, reading only what was added since the last call. It
// forgets transcripts that are no longer among them.
func (r *Reader) Read(srcs []Source) ([]Turn, error) {
	files, err := r.readAll(srcs)
	if err != nil {
		return nil, err
	}
	out := appendFrom(nil, files, time.Time{})
	for i := range out {
		r.price(&out[i])
	}
	return out, nil
}

// readAll takes in what was added to the sources, and returns the transcript behind each path of
// theirs, nil for one that has none or isn't opened.
func (r *Reader) readAll(srcs []Source) ([]*file, error) {
	if r.files == nil || !r.lives.equal(r.Lives) {
		r.files = map[string]*file{}
		r.lives = Lives{maps.Clone(r.Lives.Agents), maps.Clone(r.Lives.Endpoints)}
	}
	var out []*file
	seen := map[string]bool{}
	for _, s := range srcs {
		paths := []string{s.Path}
		if s.Runtime == "pi" { // a directory of them
			paths, _ = r.dirs.Get(s.Path, func() ([]string, error) {
				if st, err := os.Stat(s.Path); err != nil || !st.IsDir() {
					return []string{s.Path}, nil
				}
				ps, err := filepath.Glob(filepath.Join(s.Path, "*.jsonl"))
				sort.Strings(ps)
				return ps, err
			})
		}
		for _, p := range paths {
			if err := r.read(s, p); err != nil {
				return nil, err
			}
			out = append(out, r.files[p])
			seen[p] = true
		}
	}
	maps.DeleteFunc(r.files, func(p string, _ *file) bool { return !seen[p] })
	return out, nil
}

// read takes in what was added to the transcript at path.
func (r *Reader) read(s Source, path string) error {
	f := r.files[path]
	st, err := os.Stat(path)
	if err != nil {
		if os.IsNotExist(err) {
			delete(r.files, path)
			return nil
		}
		return err
	}
	if f == nil && st.ModTime().Before(r.Since) {
		return nil // a turn is never newer than its file
	}
	if f == nil || st.Size() < f.offset {
		f = &file{byMsg: map[string]int{}, byTool: map[string]int{}}
		r.files[path] = f
	}
	if st.Size() == f.offset {
		return nil
	}
	h, err := os.Open(path)
	if err != nil {
		return err
	}
	defer h.Close()
	if _, err := h.Seek(f.offset, io.SeekStart); err != nil {
		return err
	}
	raw, err := io.ReadAll(h)
	if err != nil {
		return err
	}
	r.BytesRead += int64(len(raw))
	end := bytes.LastIndexByte(raw, '\n')
	if end < 0 {
		return nil // only a partial line so far
	}
	for _, line := range bytes.Split(raw[:end], []byte("\n")) {
		if len(bytes.TrimSpace(line)) == 0 {
			continue
		}
		var ok bool
		if s.Runtime == "pi" {
			ok = r.piLine(f, s, line)
		} else {
			ok = r.claudeLine(f, s, line)
		}
		if !ok {
			r.Skipped++
		}
	}
	f.offset += int64(end + 1)
	r.unsaved += int64(end + 1)
	return nil
}

type claudeLine struct {
	Type      string    `json:"type"`
	Subtype   string    `json:"subtype"`
	Sidechain bool      `json:"isSidechain"` // a sub-agent's, with a context and a cache of its own
	Timestamp time.Time `json:"timestamp"`
	Message   *struct {
		ID      string          `json:"id"`
		Model   string          `json:"model"`
		Content json.RawMessage `json:"content"`
		Usage   *struct {
			In         int64 `json:"input_tokens"`
			Out        int64 `json:"output_tokens"`
			CacheWrite int64 `json:"cache_creation_input_tokens"`
			CacheRead  int64 `json:"cache_read_input_tokens"`
			Creation   struct {
				Hour        int64 `json:"ephemeral_1h_input_tokens"`
				FiveMinutes int64 `json:"ephemeral_5m_input_tokens"`
			} `json:"cache_creation"`
		} `json:"usage"`
	} `json:"message"`
}

type block struct {
	Type      string `json:"type"`
	ID        string `json:"id"`
	Name      string `json:"name"`
	ToolUseID string `json:"tool_use_id"`
	IsError   bool   `json:"is_error"`
}

func blocks(raw json.RawMessage) []block {
	var bs []block
	if len(raw) == 0 || raw[0] != '[' {
		return nil
	}
	json.Unmarshal(raw, &bs)
	return bs
}

// claudeLine adds one transcript line. Claude Code writes a line per content block, each
// repeating the message's usage, so usage is taken once per message id (D70).
func (r *Reader) claudeLine(f *file, s Source, line []byte) bool {
	var l claudeLine
	if err := json.Unmarshal(line, &l); err != nil {
		return false
	}
	if l.Type == "system" && l.Subtype == "compact_boundary" && !l.Sidechain {
		f.compacted()
	}
	if l.Message == nil {
		return true
	}
	before := f.state.Before
	if !l.Sidechain && (l.Type == "user" || l.Type == "assistant") {
		f.state.Before = l.Timestamp
	}
	switch l.Type {
	case "assistant":
		if l.Message.Usage == nil {
			return true
		}
		i, seen := f.byMsg[l.Message.ID]
		if !seen || l.Message.ID == "" {
			u := l.Message.Usage
			t := Turn{Agent: s.Agent, Runtime: s.Runtime, Model: l.Message.Model, Time: l.Timestamp, Endpoint: "anthropic",
				In: u.In, Out: u.Out, CacheWrite: u.CacheWrite, CacheRead: u.CacheRead, Side: l.Sidechain}
			if !l.Sidechain {
				t.Began = before
			}
			f.turns = append(f.turns, t)
			i = len(f.turns) - 1
			f.byMsg[l.Message.ID] = i
			if !l.Sidechain {
				var life time.Duration
				switch { // with some of each, the longer: until then a loss may have another cause
				case u.Creation.Hour > 0:
					life = time.Hour
				case u.Creation.FiveMinutes > 0:
					life = 5 * time.Minute
				}
				f.cache(life, r.lives.of(s.Agent, t.Endpoint))
			}
		}
		for _, b := range blocks(l.Message.Content) {
			if b.Type == "tool_use" {
				f.turns[i].Tools = append(f.turns[i].Tools, b.Name)
				f.byTool[b.ID] = i
			}
		}
		f.touch(i)
	case "user":
		for _, b := range blocks(l.Message.Content) {
			if b.Type == "tool_result" && b.IsError {
				f.toolError(b.ToolUseID)
			}
		}
	}
	return true
}

func (f *file) toolError(id string) {
	i, ok := f.byTool[id]
	if !ok {
		i = len(f.turns) - 1
	}
	if i >= 0 {
		f.turns[i].ToolErrors++
		f.touch(i)
	}
}

type piLine struct {
	Type      string    `json:"type"`
	Kind      string    `json:"kind"`     // of type usage
	Provider  string    `json:"provider"` // of type usage
	Timestamp time.Time `json:"timestamp"`
	Message   *struct {
		Role       string          `json:"role"`
		Provider   string          `json:"provider"`
		Began      int64           `json:"timestamp"` // ms; the line's own is when the answer was done
		Model      string          `json:"model"`
		Content    json.RawMessage `json:"content"`
		ToolCallID string          `json:"toolCallId"`
		IsError    bool            `json:"isError"`
		Usage      *struct {
			In         int64 `json:"input"`
			Out        int64 `json:"output"`
			CacheRead  int64 `json:"cacheRead"`
			CacheWrite int64 `json:"cacheWrite"`
			Hour       int64 `json:"cacheWrite1h"` // of CacheWrite; the rest's lifetime isn't said
			Cost       *struct {
				Total float64 `json:"total"`
			} `json:"cost"`
		} `json:"usage"`
	} `json:"message"`
}

func (r *Reader) piLine(f *file, s Source, line []byte) bool {
	var l piLine
	if err := json.Unmarshal(line, &l); err != nil {
		return false
	}
	if l.Type == "compaction" {
		f.compacted()
	}
	if l.Type == "usage" && l.Kind == "cache_warm" {
		f.warmed(l.Provider, l.Timestamp)
	}
	if l.Type != "message" || l.Message == nil {
		return true
	}
	m := l.Message
	switch m.Role {
	case "assistant":
		if m.Usage == nil {
			return true
		}
		u := m.Usage
		t := Turn{Agent: s.Agent, Runtime: s.Runtime, Model: m.Model, Time: l.Timestamp, Endpoint: m.Provider,
			In: u.In, Out: u.Out, CacheWrite: u.CacheWrite, CacheRead: u.CacheRead}
		if m.Began > 0 {
			t.Began = time.UnixMilli(m.Began).UTC()
		}
		if u.Cost != nil {
			t.Cost, t.CostKnown = u.Cost.Total, true
		}
		f.turns = append(f.turns, t)
		i := len(f.turns) - 1
		var life time.Duration
		if u.Hour > 0 {
			life = time.Hour
		}
		f.cache(life, r.lives.of(s.Agent, t.Endpoint))
		for _, b := range blocks(m.Content) {
			if b.Type == "toolCall" {
				f.turns[i].Tools = append(f.turns[i].Tools, b.Name)
				f.byTool[b.ID] = i
			}
		}
		f.touch(i)
	case "toolResult":
		if m.IsError {
			f.toolError(m.ToolCallID)
		}
	}
	return true
}

// price sets a turn's cost (D71): a [prices] row wins over what the harness reported.
func (r *Reader) price(t *Turn) {
	if p, ok := r.Prices[t.Model]; ok {
		t.Cost = (float64(t.In)*p.Input + float64(t.Out)*p.Output +
			float64(t.CacheWrite)*p.CacheWrite + float64(t.CacheRead)*p.CacheRead) / 1e6
		t.CostKnown = true
	}
}

// Row is a sum of turns.
type Row struct {
	Key        string    `json:"key"`
	Turns      int       `json:"turns"`
	In         int64     `json:"in"`
	Out        int64     `json:"out"`
	CacheWrite int64     `json:"cache_write"`
	CacheRead  int64     `json:"cache_read"`
	Cost       float64   `json:"cost"`
	CostKnown  bool      `json:"cost_known"`
	Tools      int       `json:"tools"`
	ToolErrors int       `json:"tool_errors"`
	Last       time.Time `json:"last"`
}

func (r Row) Tokens() int64 { return r.In + r.Out + r.CacheWrite + r.CacheRead }

// Add counts one turn into the row.
func (r *Row) Add(t Turn) {
	if r.Turns == 0 {
		r.CostKnown = true
	}
	r.Turns++
	r.In += t.In
	r.Out += t.Out
	r.CacheWrite += t.CacheWrite
	r.CacheRead += t.CacheRead
	r.Cost += t.Cost
	r.CostKnown = r.CostKnown && t.CostKnown
	r.Tools += len(t.Tools)
	r.ToolErrors += t.ToolErrors
	if t.Time.After(r.Last) {
		r.Last = t.Time
	}
}

func ByAgent(t Turn) string { return t.Agent }
func ByModel(t Turn) string { return t.Model }

// Sum groups the turns at or after since, sorted by key.
func Sum(turns []Turn, since time.Time, by func(Turn) string) []Row {
	rows := map[string]*Row{}
	for _, t := range turns {
		if t.Time.Before(since) {
			continue
		}
		k := by(t)
		if rows[k] == nil {
			rows[k] = &Row{Key: k}
		}
		rows[k].Add(t)
	}
	out := make([]Row, 0, len(rows))
	for _, r := range rows {
		out = append(out, *r)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Key < out[j].Key })
	return out
}

// RateWindow is how far back Rate looks.
const RateWindow = 10 * time.Minute

// Rate is tokens per minute over the last RateWindow, heartbeats left out.
func Rate(turns []Turn, now time.Time) float64 {
	var n int64
	for _, t := range turns {
		if t.Wake == Heartbeat { // D249: it reads a large cache, but isn't work
			continue
		}
		if !t.Time.Before(now.Add(-RateWindow)) && !t.Time.After(now) {
			n += t.Tokens()
		}
	}
	return float64(n) / RateWindow.Minutes()
}

// ContextPct is how full an agent's context was at its last turn since a time, the start of its
// session, in percent of window tokens; -1 when unknown (D131). The watcher's hand-offs and the TUI's
// panel both go by it.
func ContextPct(turns []Turn, agent string, since time.Time, window int64) int {
	if window <= 0 {
		return -1
	}
	for i := len(turns) - 1; i >= 0; i-- {
		if t := turns[i]; t.Agent == agent {
			if t.Time.Before(since) { // the last session's
				return -1
			}
			return int(t.Tokens() * 100 / window)
		}
	}
	return -1
}

// LastTurn is the agent's last turn since a time, the start of its session, that used its main
// conversation's prompt cache (D249): no sub-agent's, and none for which no request was made.
func LastTurn(turns []Turn, agent string, since time.Time) (Turn, bool) {
	for i := len(turns) - 1; i >= 0; i-- {
		t := turns[i]
		if t.Agent != agent || t.Side || t.In+t.CacheWrite+t.CacheRead == 0 {
			continue
		}
		if t.Time.Before(since) {
			break
		}
		return t, true
	}
	return Turn{}, false
}

// Periods are the named periods, shortest first (D73).
var Periods = []string{"hour", "today", "7d", "all"}

// Since turns a period (hour, today, 7d, all, or a Go duration) into its start.
func Since(period string, now time.Time) (time.Time, error) {
	switch period {
	case "hour":
		return now.Add(-time.Hour), nil
	case "today":
		y, m, d := now.Date()
		return time.Date(y, m, d, 0, 0, 0, 0, now.Location()), nil
	case "7d":
		return now.Add(-7 * 24 * time.Hour), nil
	case "all", "":
		return time.Time{}, nil
	}
	d, err := time.ParseDuration(period)
	if err != nil || d <= 0 {
		return time.Time{}, fmt.Errorf("unknown period %q (hour, today, 7d, all, or a duration such as 24h)", period)
	}
	return now.Add(-d), nil
}

// Human writes a token count short: 999, 12.3k, 1.24M.
func Human(n int64) string {
	switch {
	case n >= 1_000_000:
		return fmt.Sprintf("%.2fM", float64(n)/1e6)
	case n >= 10_000:
		return fmt.Sprintf("%.1fk", float64(n)/1e3)
	case n >= 1000:
		return fmt.Sprintf("%.2fk", float64(n)/1e3)
	}
	return fmt.Sprint(n)
}

// Money writes a cost, or "-" when part of it is unknown (D71).
func Money(cost float64, known bool) string {
	if !known {
		return "-"
	}
	return fmt.Sprintf("$%.2f", cost)
}

// Heartbeat is the Wake.Kind of the cache warmer's line (D249). It is typed, but gives no work: it
// isn't a wake where those are judged.
const Heartbeat = "heartbeat"

// Enter is the Wake.Kind of Enter pressed again for a line that stayed in the input (D141, D251). The
// line has a record of its own, and the turns are that one's.
const Enter = "enter"

// Unsent is the Wake.Kind that takes a prompt back: the one typed for the agent at the same time stayed
// in its input (D259). ReadWakes gives neither.
const Unsent = "unsent"

// Wake is one line aw typed into an agent's pane (D75).
type Wake struct {
	At     time.Time `json:"at"`
	Agent  string    `json:"agent"`
	Kind   string    `json:"kind"` // kickoff | restart | mail | work | prompt | heartbeat (D249) | enter (D251) | unsent (D259); skip | batch (D204, not typed)
	Detail string    `json:"detail,omitempty"`
	Task   string    `json:"task,omitempty"`
}

// Label is how a wake shows in views: kickoff, restart, prompt, "mail: <kinds>", "work: <state>".
func (w Wake) Label() string {
	if w.Detail != "" && (w.Kind == "mail" || w.Kind == "work") {
		return w.Kind + ": " + w.Detail
	}
	return w.Kind
}

// Typed says whether aw typed something for this record. The log also keeps wakes saved (D204):
// "skip" is a message an idle agent wasn't woken for (Detail: its kind, or "cc"), "batch" a 📬
// held by nudge_delay that went out for several messages (Detail: how many).
func (w Wake) Typed() bool { return w.Kind != "skip" && w.Kind != "batch" }

// SavedWakes counts the wakes the watcher saved (D204): messages not woken for, by kind (or cc),
// and the wakes batching saved (a batch of n is n-1).
type SavedWakes struct {
	Skipped map[string]int
	Batched int
}

func (s SavedWakes) Total() int {
	n := s.Batched
	for _, c := range s.Skipped {
		n += c
	}
	return n
}

// String is aw usage's line, "" when nothing was saved.
func (s SavedWakes) String() string {
	if s.Total() == 0 {
		return ""
	}
	var parts []string
	if len(s.Skipped) > 0 {
		var kinds []string
		n := 0
		for _, k := range slices.Sorted(maps.Keys(s.Skipped)) {
			kinds = append(kinds, fmt.Sprintf("%s %d", k, s.Skipped[k]))
			n += s.Skipped[k]
		}
		parts = append(parts, fmt.Sprintf("%d mail not woken for: %s", n, strings.Join(kinds, ", ")))
	}
	if s.Batched > 0 {
		parts = append(parts, fmt.Sprintf("%d by batching", s.Batched))
	}
	return fmt.Sprintf("Wakes saved: %d (%s)", s.Total(), strings.Join(parts, "; "))
}

// Saved counts the wakes saved at or after from (zero = all).
func Saved(wakes []Wake, from time.Time) SavedWakes {
	s := SavedWakes{Skipped: map[string]int{}}
	for _, w := range wakes {
		if w.At.Before(from) {
			continue
		}
		switch w.Kind {
		case "skip":
			s.Skipped[w.Detail]++
		case "batch":
			if n, err := strconv.Atoi(w.Detail); err == nil && n > 1 {
				s.Batched += n - 1
			}
		}
	}
	return s
}

// LogWake appends one wake to the log at path.
func LogWake(path string, w Wake) error {
	b, err := json.Marshal(w)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	if _, err := f.Write(append(b, '\n')); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

// ReadWakes reads the log, oldest first, without the prompts that weren't sent; a missing log is empty
// and junk lines are skipped.
func ReadWakes(path string) ([]Wake, error) {
	raw, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []Wake
	for _, l := range bytes.Split(raw, []byte("\n")) {
		var w Wake
		if len(bytes.TrimSpace(l)) == 0 || json.Unmarshal(l, &w) != nil || w.Agent == "" {
			continue
		}
		if w.Kind == Unsent {
			out = slices.DeleteFunc(out, func(o Wake) bool {
				return o.Kind == "prompt" && o.Agent == w.Agent && o.At.Equal(w.At)
			})
			continue
		}
		out = append(out, w)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].At.Before(out[j].At) })
	return out, nil
}

// Window is when an agent owned a task (D76); a zero To means still open.
type Window struct {
	Task, Agent string
	From, To    time.Time
}

// Attribute sets each turn's Wake (the agent's last wake at or before it, or "-") and Task (the
// wake's task, else the one window of the agent that holds the turn). A heartbeat has only the first
// turn after it, and no task; the turns after that are the wake's before it (D249).
func Attribute(turns []Turn, wakes []Wake, windows []Window) { attribute(turns, 0, wakes, windows) }

// attribute is Attribute for the turns from the index from on. Those before it have theirs, and with
// any the turns are in time order (T-44): they say whether a heartbeat has had its answer.
func attribute(turns []Turn, from int, wakes []Wake, windows []Window) {
	byAgent := map[string][]Wake{}
	for _, w := range wakes {
		if w.Typed() && w.Kind != Enter { // D204: a saved wake isn't one
			byAgent[w.Agent] = append(byAgent[w.Agent], w)
		}
	}
	for _, ws := range byAgent {
		sort.SliceStable(ws, func(i, j int) bool { return ws[i].At.Before(ws[j].At) })
	}
	wakeOf := func(t *Turn) int {
		ws := byAgent[t.Agent]
		return sort.Search(len(ws), func(j int) bool { return ws[j].At.After(t.Time) }) - 1
	}
	type beat struct {
		agent string
		wake  int
	}
	answers := map[beat]int{} // each heartbeat's turn
	before := func(b beat) (int, bool) {
		at := byAgent[b.agent][b.wake].At
		for i := from - 1; i >= 0 && !turns[i].Time.Before(at); i-- {
			if turns[i].Agent == b.agent && !turns[i].Side {
				return i, true // any will do: it isn't one of those from from on
			}
		}
		return 0, false
	}
	for i := from; i < len(turns); i++ {
		t := &turns[i]
		if k := wakeOf(t); k >= 0 && !t.Side && byAgent[t.Agent][k].Kind == Heartbeat {
			b := beat{t.Agent, k}
			j, ok := answers[b]
			if !ok {
				if j, ok = before(b); ok {
					answers[b] = j
				}
			}
			if !ok || t.Time.Before(turns[j].Time) {
				answers[b] = i
			}
		}
	}
	for i := from; i < len(turns); i++ {
		t := &turns[i]
		ws := byAgent[t.Agent]
		k := wakeOf(t)
		t.Wake, t.Task = "-", ""
		if k >= 0 && ws[k].Kind == Heartbeat {
			if j, ok := answers[beat{t.Agent, k}]; ok && j == i {
				t.Wake = ws[k].Label()
				continue
			}
			for k >= 0 && ws[k].Kind == Heartbeat {
				k--
			}
		}
		if k >= 0 {
			t.Wake, t.Task = ws[k].Label(), ws[k].Task
		}
		if t.Task != "" {
			continue
		}
		found := ""
		for _, w := range windows {
			if w.Agent != t.Agent || t.Time.Before(w.From) || (!w.To.IsZero() && t.Time.After(w.To)) {
				continue
			}
			if found != "" {
				found = ""
				break
			}
			found = w.Task
		}
		t.Task = found
	}
}

func ByTask(t Turn) string { return t.Task }
func ByWake(t Turn) string { return t.Wake }
