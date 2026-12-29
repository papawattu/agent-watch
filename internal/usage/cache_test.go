package usage

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

// cacheTurn is one Claude Code message, at minutes after nine, with what it read from the prompt
// cache and wrote to it. life is "1h", "5m", "both" (some of each) or "" (the transcript doesn't say).
func cacheTurn(id string, min float64, model, life string, read, write int) string {
	creation := map[string]string{
		"1h":   fmt.Sprintf(`,"cache_creation":{"ephemeral_1h_input_tokens":%d,"ephemeral_5m_input_tokens":0}`, write),
		"5m":   fmt.Sprintf(`,"cache_creation":{"ephemeral_1h_input_tokens":0,"ephemeral_5m_input_tokens":%d}`, write),
		"both": fmt.Sprintf(`,"cache_creation":{"ephemeral_1h_input_tokens":%d,"ephemeral_5m_input_tokens":%d}`, write-1, 1),
	}[life]
	at := time.Date(2026, 12, 5, 9, 0, 0, 0, time.UTC).Add(time.Duration(min * float64(time.Minute)))
	return fmt.Sprintf(`{"type":"assistant","timestamp":%q,"isSidechain":false,"message":{"id":%q,"model":%q,"content":[],"usage":{"input_tokens":2,"output_tokens":10,"cache_read_input_tokens":%d,"cache_creation_input_tokens":%d%s}}}`,
		at.Format(time.RFC3339Nano), id, model, read, write, creation) + "\n"
}

const (
	opus    = "claude-opus-5-5"
	compact = `{"type":"system","subtype":"compact_boundary","timestamp":"2026-12-05T09:00:30.000Z","content":"Conversation compacted","isSidechain":false}` + "\n"
	// Claude Code writes these itself, for a reply that no model gave.
	synthetic = `{"type":"assistant","timestamp":"2026-12-05T10:29:00.000Z","message":{"id":"syn","model":"<synthetic>","content":[],"usage":{"input_tokens":0,"output_tokens":0,"cache_read_input_tokens":0,"cache_creation_input_tokens":0,"cache_creation":{"ephemeral_1h_input_tokens":0,"ephemeral_5m_input_tokens":0}}}}` + "\n"
)

func transcript(t *testing.T, lines ...string) Source {
	t.Helper()
	path := filepath.Join(t.TempDir(), "c.jsonl")
	if err := os.WriteFile(path, []byte(strings.Join(lines, "")), 0o644); err != nil {
		t.Fatal(err)
	}
	return Source{Agent: "a", Runtime: "claude-code", Path: path}
}

// T-39 (D245): a turn that writes the cached context again is a cold start only when the cache's
// lifetime, as the transcript gives it, had passed and nothing else explains it.
func TestColdStarts(t *testing.T) {
	first := func(life string) string { return cacheTurn("m1", 0, opus, life, 20_000, 80_000) }
	cold := func(min float64, life string) string { return cacheTurn("m2", min, opus, life, 11_000, 90_000) }
	side := strings.Replace(cacheTurn("s1", 89, opus, "5m", 0, 5000), `"isSidechain":false`, `"isSidechain":true`, 1)
	for _, c := range []struct {
		name  string
		lines []string
		cause string
		again int64
	}{
		{"1h, expired", []string{first("1h"), cold(61, "1h")}, Expired, 89_000},
		{"5m, expired", []string{first("5m"), cold(6, "5m")}, Expired, 89_000},
		{"1h, warm after 40 minutes", []string{first("1h"), cacheTurn("m2", 40, opus, "1h", 100_000, 1000)}, "", 0},
		{"1h, still warm after 90 minutes", []string{first("1h"), cacheTurn("m2", 90, opus, "1h", 100_000, 1000)}, "", 0},
		{"warm, with much that is new", []string{first("1h"), cacheTurn("m2", 90, opus, "1h", 100_000, 300_000)}, "", 0},
		{"1h, cold too early", []string{first("1h"), cold(59, "1h")}, Unknown, 89_000},
		{"1h, cold at the hour itself", []string{first("1h"), cold(60, "1h")}, Unknown, 89_000},
		{"both lifetimes: the longer one", []string{first("both"), cold(30, "1h")}, Unknown, 89_000},
		{"unknown lifetime", []string{first(""), cold(600, "")}, Unknown, 89_000},
		{"the lifetime is known too late", []string{first(""), cold(600, "1h")}, Unknown, 89_000},
		{"compaction", []string{first("1h"), compact, cacheTurn("m2", 1, opus, "1h", 11_000, 30_000)}, Compaction, 30_000},
		{"compaction after the lifetime", []string{first("1h"), compact, cold(90, "1h")}, Compaction, 89_000},
		{"much smaller, no compaction recorded", []string{first("1h"), cacheTurn("m2", 90, opus, "1h", 11_000, 30_000)}, Unknown, 30_000},
		{"model switched", []string{first("1h"), cacheTurn("m2", 90, "claude-fable-5-2", "1h", 0, 90_000)}, ModelSwitch, 90_000},
		{"back to an earlier prompt that is cached", []string{first("1h"), cacheTurn("m2", 90, opus, "1h", 20_000, 500)}, "", 0},
		{"nothing cached before", []string{cacheTurn("m1", 0, opus, "", 0, 0), cold(90, "1h")}, "", 0},
		{"a new session", []string{cold(90, "1h")}, "", 0},
		{"a synthetic turn between", []string{first("1h"), synthetic, cold(90, "1h")}, Expired, 89_000},
		{"a sub-agent's turn between", []string{first("1h"), side, cold(90, "1h")}, Expired, 89_000},
		{"a turn between that only read", []string{first("1h"), cacheTurn("m1b", 30, opus, "", 100_000, 0), cold(91, "1h")}, Expired, 89_000},
		{"another model's cache, of unknown lifetime", []string{first("1h"), cacheTurn("m1b", 30, "claude-fable-5-2", "", 100_000, 0), cacheTurn("m2", 91, "claude-fable-5-2", "1h", 11_000, 90_000)}, Unknown, 89_000},
		{"a sub-agent's compaction", []string{first("1h"), strings.Replace(compact, `"isSidechain":false`, `"isSidechain":true`, 1), cold(90, "1h")}, Expired, 89_000},
		{"nothing written", []string{first("1h"), cacheTurn("m2", 90, opus, "", 0, 0)}, "", 0},
		{"a turn between kept it warm", []string{first("1h"), cacheTurn("m1b", 30, opus, "1h", 100_000, 10), cold(61, "1h")}, Unknown, 89_010},
	} {
		turns := read(t, &Reader{}, transcript(t, c.lines...))
		last := turns[len(turns)-1]
		if last.Rebuild != c.cause || last.Rewritten != c.again {
			t.Errorf("%s: %q, %d written again; want %q, %d", c.name, last.Rebuild, last.Rewritten, c.cause, c.again)
		}
		for _, x := range turns[:len(turns)-1] {
			if x.Rebuild != "" {
				t.Errorf("%s: an earlier turn is a rebuild: %+v", c.name, x)
			}
		}
	}
}

// T-39: two sessions of an agent are apart, however far.
func TestColdStartsPerSession(t *testing.T) {
	a := transcript(t, cacheTurn("m1", 0, opus, "1h", 0, 100_000))
	b := transcript(t, cacheTurn("m2", 90, opus, "1h", 0, 100_000))
	for _, x := range read(t, &Reader{}, a, b) {
		if x.Rebuild != "" {
			t.Fatalf("a new session is no rebuild: %+v", x)
		}
	}
}

// T-39: pi says only how much it wrote for an hour; any other lifetime stays unknown.
func TestPiCacheLife(t *testing.T) {
	turn := func(min int, usage string) string {
		return fmt.Sprintf(`{"type":"message","timestamp":"2026-12-05T%02d:%02d:00.000Z","message":{"role":"assistant","model":"m","content":[],"usage":{"input":1,"output":1,%s}}}`,
			9+min/60, min%60, usage) + "\n"
	}
	hour, plain := `"cacheRead":0,"cacheWrite":50000,"cacheWrite1h":50000`, `"cacheRead":0,"cacheWrite":50000`
	for _, c := range []struct {
		name  string
		lines []string
		life  time.Duration
		cause string
	}{
		{"1h", []string{turn(0, hour), turn(61, hour)}, time.Hour, Expired},
		{"not said", []string{turn(0, plain), turn(61, plain)}, 0, Unknown},
		{"compaction", []string{turn(0, hour), `{"type":"compaction","timestamp":"2026-12-05T10:00:00.000Z"}` + "\n", turn(61, hour)}, time.Hour, Compaction},
	} {
		src := transcript(t, c.lines...)
		src.Runtime = "pi"
		turns := read(t, &Reader{}, src)
		if x := turns[1]; x.CacheLife != c.life || x.Rebuild != c.cause {
			t.Errorf("%s: life %s, %q; want %s, %q", c.name, x.CacheLife, x.Rebuild, c.life, c.cause)
		}
	}
}

// T-39: a reader that stops anywhere and is restored judges the next turn as one that read it all.
func TestColdStartsAfterRestore(t *testing.T) {
	lines := []string{cacheTurn("m1", 0, opus, "1h", 0, 100_000), synthetic, cacheTurn("m2", 90, opus, "1h", 0, 101_000),
		compact, cacheTurn("m3", 91, opus, "1h", 11_000, 30_000), cacheTurn("m4", 200, opus, "1h", 0, 42_000)}
	want := read(t, &Reader{}, transcript(t, lines...))
	var causes []string
	for _, x := range want {
		causes = append(causes, x.Rebuild)
	}
	if !reflect.DeepEqual(causes, []string{"", "", Expired, Compaction, Expired}) {
		t.Fatalf("causes: %q", causes)
	}
	for n := 1; n < len(lines); n++ {
		src := transcript(t, lines[:n]...)
		state := filepath.Join(t.TempDir(), "s.json")
		r := &Reader{}
		read(t, r, src)
		if err := r.Save(state, 1); err != nil {
			t.Fatal(err)
		}
		appendTo(t, src.Path, strings.Join(lines[n:], ""))
		cold := &Reader{}
		cold.Restore(state)
		if got := read(t, cold, src); !reflect.DeepEqual(got, want) {
			t.Errorf("stopped after %d lines:\n%+v\nwant\n%+v", n, got, want)
		}
	}
}

// T-39: per group, in the period; a group whose lifetime is never known has no number of cold starts.
func TestSumCache(t *testing.T) {
	at := func(m int) time.Time { return time.Date(2026, 12, 5, 12, m, 0, 0, time.UTC) }
	turns := []Turn{
		{Agent: "a", Time: at(0), CacheWrite: 9, CacheLife: time.Hour, Rebuild: Expired, Rewritten: 1000},
		{Agent: "a", Time: at(10), CacheWrite: 9, CacheLife: time.Hour, Rebuild: Expired, Rewritten: 200},
		{Agent: "a", Time: at(11), CacheWrite: 9, CacheLife: 5 * time.Minute, Rebuild: Expired, Rewritten: 30},
		{Agent: "a", Time: at(12), CacheWrite: 9, CacheLife: time.Hour, Rebuild: Compaction, Rewritten: 4},
		{Agent: "a", Time: at(13)}, // moved no tokens, so it has no lifetime to miss
		{Agent: "b", Time: at(12), CacheWrite: 9, Rebuild: Unknown, Rewritten: 5},
		{Agent: "c", Time: at(12), CacheWrite: 9, CacheLife: time.Hour},
		{Agent: "d", Time: at(1), CacheWrite: 9, CacheLife: time.Hour},
		{Agent: "e", Time: at(12), CacheWrite: 9, Rebuild: Expired, Rewritten: 6},                  // the lifetime was the turn before's
		{Agent: "f", Time: at(12), CacheRead: 9, CacheSet: 90 * time.Minute, CacheLife: time.Hour}, // D252: any other, shortest first
		{Agent: "f", Time: at(12), CacheRead: 9, CacheSet: 30 * time.Minute},
		{Agent: "f", Time: at(12), CacheRead: 9},
	}
	n := func(i int) *int { return &i }
	want := map[string]CacheRow{
		"a": {Lifetimes: []string{"5m", "1h"}, ColdStarts: n(2), ColdTokens: 230, Rebuilds: map[string]int{Compaction: 1}},
		"b": {Lifetimes: []string{"unknown"}, Rebuilds: map[string]int{Unknown: 1}},
		"c": {Lifetimes: []string{"1h"}, ColdStarts: n(0), Rebuilds: map[string]int{}},
		"f": {Lifetimes: []string{"30m", "1h30m", "unknown"}, ColdStarts: n(0), Rebuilds: map[string]int{}},
		"e": {Lifetimes: []string{"unknown"}, ColdStarts: n(1), ColdTokens: 6, Rebuilds: map[string]int{}},
	}
	if got := SumCache(turns, at(10), ByAgent); !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v\nwant %+v", got, want)
	}
}

// piTurn is one answer in pi's transcript, at minutes after nine; its request began 10 seconds before.
func piTurn(min int, provider string, in, read, write int) string {
	at := time.Date(2026, 12, 5, 9, min, 0, 0, time.UTC)
	return fmt.Sprintf(`{"type":"message","timestamp":%q,"message":{"role":"assistant","provider":%q,"model":"m","content":[],"timestamp":%d,"usage":{"input":%d,"output":1,"cacheRead":%d,"cacheWrite":%d}}}`,
		at.Format(time.RFC3339Nano), provider, at.Add(-10*time.Second).UnixMilli(), in, read, write) + "\n"
}

func piWarm(min int, provider string) string {
	return fmt.Sprintf(`{"type":"usage","kind":"cache_warm","timestamp":%q,"provider":%q,"model":"m","usage":{"input":1,"output":1,"cacheRead":50000,"cacheWrite":0}}`,
		time.Date(2026, 12, 5, 9, min, 0, 0, time.UTC).Format(time.RFC3339Nano), provider) + "\n"
}

func piTranscript(t *testing.T, lines ...string) Source {
	src := transcript(t, lines...)
	src.Runtime = "pi"
	return src
}

// T-46 (D252): a lifetime from aw.toml wins over the transcript's, the agent's over the endpoint's, and
// the turn still has its own.
func TestSetLives(t *testing.T) {
	ep := func(name string, d time.Duration) Lives {
		return Lives{Endpoints: map[string]time.Duration{name: d}}
	}
	both := ep("anthropic", 2*time.Hour)
	both.Agents = map[string]time.Duration{"a": 20 * time.Minute, "b": time.Minute}
	claude := func(life string, min float64) Source {
		return transcript(t, cacheTurn("m1", 0, opus, life, 0, 100_000), cacheTurn("m2", min, opus, life, 0, 100_000))
	}
	for name, x := range map[string]struct {
		src         Source
		lives       Lives
		set, itself time.Duration
		cause       string
	}{
		"none":               {claude("1h", 30), Lives{}, 0, time.Hour, Unknown},
		"shorter":            {claude("1h", 30), ep("anthropic", 20*time.Minute), 20 * time.Minute, time.Hour, Expired},
		"longer":             {claude("5m", 30), ep("anthropic", time.Hour), time.Hour, 5 * time.Minute, Unknown},
		"another endpoint":   {claude("1h", 30), ep("openai", 20*time.Minute), 0, time.Hour, Unknown},
		"the agent's":        {claude("1h", 30), both, 20 * time.Minute, time.Hour, Expired},
		"pi, not said":       {piTranscript(t, piTurn(0, "p", 1, 0, 50_000), piTurn(30, "p", 1, 0, 50_000)), ep("p", 20*time.Minute), 20 * time.Minute, 0, Expired},
		"pi, other provider": {piTranscript(t, piTurn(0, "p", 1, 0, 50_000), piTurn(30, "p", 1, 0, 50_000)), ep("q", 20*time.Minute), 0, 0, Unknown},
	} {
		got := read(t, &Reader{Lives: x.lives}, x.src)[1]
		if got.CacheSet != x.set || got.CacheLife != x.itself || got.Rebuild != x.cause {
			t.Errorf("%s: set %s, its own %s, %q", name, got.CacheSet, got.CacheLife, got.Rebuild)
		}
	}
}

// A lifetime that changes while aw runs, or while it doesn't, counts for the turns already read.
func TestSetLivesChange(t *testing.T) {
	src := transcript(t, cacheTurn("m1", 0, opus, "1h", 0, 100_000), cacheTurn("m2", 30, opus, "1h", 0, 100_000))
	set := Lives{Endpoints: map[string]time.Duration{"anthropic": 20 * time.Minute}}
	r := &Reader{}
	cause := func(r *Reader) string {
		t.Helper()
		turns, err := r.Attributed([]Source{src}, nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		return turns[1].Rebuild
	}
	if c := cause(r); c != Unknown {
		t.Fatalf("without one: %q", c)
	}
	r.Lives = set
	if c := cause(r); c != Expired {
		t.Fatalf("set: %q", c)
	}
	n := r.BytesRead
	if cause(r); r.BytesRead != n {
		t.Error("read again with nothing changed")
	}
	state := filepath.Join(t.TempDir(), "s.json")
	if err := r.Save(state, 1); err != nil {
		t.Fatal(err)
	}
	same, other := &Reader{Lives: set}, &Reader{}
	same.Restore(state)
	other.Restore(state)
	if c := cause(same); c != Expired || same.BytesRead != 0 {
		t.Errorf("restored: %q, %d bytes read again", c, same.BytesRead)
	}
	if c := cause(other); c != Unknown {
		t.Errorf("restored without one: %q", c)
	}
}

// T-46: many providers report what was read from the cache, but not what was written.
func TestColdStartsWithoutWrites(t *testing.T) {
	warm := []string{piTurn(0, "p", 50_000, 0, 0), piTurn(1, "p", 1000, 50_000, 0)}
	lives := Lives{Endpoints: map[string]time.Duration{"p": 10 * time.Minute, "q": 10 * time.Minute}}
	for name, x := range map[string]struct {
		lines []string
		cause string
		again int64
	}{
		"expired":                  {append(warm[:2:2], piTurn(20, "p", 52_000, 0, 0)), Expired, 51_000},
		"part still there":         {append(warm[:2:2], piTurn(20, "p", 42_000, 10_000, 0)), Expired, 41_000},
		"too early":                {append(warm[:2:2], piTurn(5, "p", 52_000, 0, 0)), Unknown, 51_000},
		"warm":                     {append(warm[:2:2], piTurn(20, "p", 1000, 51_000, 0)), "", 0},
		"never reported a read":    {[]string{piTurn(0, "p", 50_000, 0, 0), piTurn(20, "p", 52_000, 0, 0)}, "", 0},
		"another endpoint's reads": {append(warm[:2:2], piTurn(2, "q", 51_000, 0, 0), piTurn(20, "q", 52_000, 0, 0)), "", 0},
		"it does report writes":    {[]string{piTurn(0, "p", 1, 0, 50_000), piTurn(1, "p", 1, 50_000, 0), piTurn(20, "p", 52_000, 0, 0)}, "", 0},
		"pi kept it warm":          {append(warm[:2:2], piWarm(12, "p"), piTurn(20, "p", 52_000, 0, 0)), Unknown, 51_000},
		"pi warmed another's":      {append(warm[:2:2], piWarm(12, "q"), piTurn(20, "p", 52_000, 0, 0)), Expired, 51_000},
	} {
		turns := read(t, &Reader{Lives: lives}, piTranscript(t, x.lines...))
		last := turns[len(turns)-1]
		if last.Rebuild != x.cause || last.Rewritten != x.again {
			t.Errorf("%s: %q, %d; want %q, %d", name, last.Rebuild, last.Rewritten, x.cause, x.again)
		}
	}
}

// The lifetime counts from the request, or from pi's own last use of the cache.
func TestCacheUsed(t *testing.T) {
	at := func(min, sec int) time.Time { return time.Date(2026, 12, 5, 9, min, sec, 0, time.UTC) }
	src := piTranscript(t, piWarm(0, "p"), piTurn(1, "p", 50_000, 0, 0))
	r := &Reader{}
	used := func() time.Time {
		turns, err := r.Attributed([]Source{src}, nil, nil)
		if err != nil || len(turns) != 1 {
			t.Fatalf("%v, %v", turns, err)
		}
		return turns[0].CacheUsed()
	}
	if got := used(); !got.Equal(at(0, 50)) {
		t.Errorf("used at %s", got)
	}
	appendTo(t, src.Path, piWarm(5, "p"))
	if got := used(); !got.Equal(at(5, 0)) {
		t.Errorf("after pi's own: used at %s", got)
	}
	if got := (Turn{Time: at(3, 0)}).CacheUsed(); !got.Equal(at(3, 0)) {
		t.Errorf("with no request's time: %s", got)
	}
}
