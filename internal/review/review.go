// Package review is the orchestrator's weekly self-review (D219, docs/specs/orchestrator-learning.md
// R2): aw mails the orchestrator the week's process evidence (D215) with a fixed prompt, and it
// answers with a few proposals in a fixed format, one a line:
//
//	FINDING <evidence: counts, ids> | PROPOSAL <one line> | WHERE persona|config|habit|notes | RISK low|med|high
//
// The human rules each one adopt, reject or defer. Nothing is applied by itself: an adopted
// persona or config change goes through a lesson's patch (D203), which may change only files
// under .aw/.
//
// Proposals are kept in .aw/state/reviews/<date>.md, a patch beside them as R-<n>.diff, and when
// the last review was asked for and answered in .aw/state/review.json.
package review

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	"gopkg.in/yaml.v3"

	"agent-watch/internal/decisions"
	"agent-watch/internal/fsutil"
	"agent-watch/internal/groom"
)

// Every is how often the orchestrator is asked.
const Every = 7 * 24 * time.Hour

// Max is the most proposals one submission may have: the human rules each one.
const Max = 5

// Format is the line a proposal is written as.
const Format = "FINDING <evidence: counts, ids> | PROPOSAL <one line> | WHERE persona|config|habit|notes | RISK low|med|high"

// Where a proposal's change goes.
const (
	Persona = "persona" // a persona file, by a lesson's patch
	Config  = "config"  // aw.toml, by a lesson's patch
	Habit   = "habit"   // how the orchestrator works, which it writes in its own notes (D212)
	Notes   = "notes"   // an observation for its notes
)

var (
	wheres = []string{Persona, Config, Habit, Notes}
	risks  = []string{"low", "med", "high"}
)

// Verdicts, as the human rules them. A deferred proposal can be ruled again.
const (
	Adopt  = "adopt"
	Reject = "reject"
	Defer  = "defer"
)

// Verdicts in the order the help names them.
var Verdicts = []string{Adopt, Reject, Defer}

// Proposal is one line of a review, with its ruling.
type Proposal struct {
	ID       string    `yaml:"id" json:"id"` // R-<n>, across all reviews
	Finding  string    `yaml:"finding" json:"finding"`
	Proposal string    `yaml:"proposal" json:"proposal"`
	Where    string    `yaml:"where" json:"where"`
	Risk     string    `yaml:"risk" json:"risk"`
	By       string    `yaml:"by" json:"by"`
	At       time.Time `yaml:"at" json:"at"`
	Patch    string    `yaml:"patch,omitempty" json:"patch,omitempty"`               // the patch beside the review, R-<n>.diff
	PatchSum string    `yaml:"patch_sha256,omitempty" json:"patch_sha256,omitempty"` // of the patch as proposed
	// Verdict is the human's ("" = not ruled), with why and what it did.
	Verdict string    `yaml:"verdict,omitempty" json:"verdict,omitempty"`
	Reason  string    `yaml:"reason,omitempty" json:"reason,omitempty"`
	Outcome string    `yaml:"outcome,omitempty" json:"outcome,omitempty"`
	Decided time.Time `yaml:"decided,omitempty" json:"decided,omitzero"`
	Lesson  string    `yaml:"lesson,omitempty" json:"lesson,omitempty"` // the lesson that carried the patch
}

// Settled reports whether the human adopted or rejected it.
func (p Proposal) Settled() bool { return p.Verdict == Adopt || p.Verdict == Reject }

// Line is the proposal in the fixed format.
func (p Proposal) Line() string {
	return fmt.Sprintf("FINDING %s | PROPOSAL %s | WHERE %s | RISK %s", p.Finding, p.Proposal, p.Where, p.Risk)
}

var evidence = regexp.MustCompile(`[0-9]`)

func parseLine(line string) (Proposal, error) {
	var p Proposal
	parts := strings.Split(line, "|")
	if len(parts) != 4 {
		return p, fmt.Errorf("%d parts between |, want 4", len(parts))
	}
	for i, f := range []struct {
		name string
		to   *string
	}{{"FINDING", &p.Finding}, {"PROPOSAL", &p.Proposal}, {"WHERE", &p.Where}, {"RISK", &p.Risk}} {
		name, rest, _ := strings.Cut(strings.TrimSpace(parts[i]), " ")
		if name != f.name {
			return p, fmt.Errorf("part %d starts with %q, want %s", i+1, name, f.name)
		}
		if *f.to = strings.Join(strings.Fields(rest), " "); *f.to == "" {
			return p, fmt.Errorf("%s is empty", f.name)
		}
	}
	switch {
	case !evidence.MatchString(p.Finding):
		return p, errors.New("FINDING has no evidence: give counts, or task and mail ids")
	case !slices.Contains(wheres, p.Where):
		return p, fmt.Errorf("WHERE %q is not one of %s", p.Where, strings.Join(wheres, ", "))
	case !slices.Contains(risks, p.Risk):
		return p, fmt.Errorf("RISK %q is not one of %s", p.Risk, strings.Join(risks, ", "))
	}
	return p, nil
}

// Parse reads proposals, one a line; blank lines are skipped. Any line that isn't in the format
// is an error, and all of them are named.
func Parse(text string) ([]Proposal, error) {
	var ps []Proposal
	var bad []string
	for i, line := range strings.Split(text, "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		p, err := parseLine(line)
		if err != nil {
			bad = append(bad, fmt.Sprintf("line %d: %v", i+1, err))
			continue
		}
		ps = append(ps, p)
	}
	if len(bad) > 0 {
		return nil, fmt.Errorf("%s\nthe format, one proposal a line: %s", strings.Join(bad, "\n"), Format)
	}
	if len(ps) > Max {
		return nil, fmt.Errorf("%d proposals: send the %d that matter most", len(ps), Max)
	}
	return ps, nil
}

// Dropped is a proposal that repeats something, and what.
type Dropped struct {
	Proposal Proposal
	Why      string
}

var (
	taskID = regexp.MustCompile(`\bT-[0-9]+\b`)
	mailID = regexp.MustCompile(`\b[0-9a-f]{10}\b`)
)

// Dedup drops the proposals that repeat an earlier one not adopted (the same words, whatever
// their order, for the same place), one before it in ps, or groom's findings (D202): one whose
// evidence is only tasks groom has already mailed the orchestrator about, with no mail, is about
// those tasks and not about how the team works.
func Dedup(ps, earlier []Proposal, found []groom.Finding) (kept []Proposal, dropped []Dropped) {
	groomed := map[string]string{}
	for _, f := range found {
		for _, id := range f.Tasks {
			if groomed[id] == "" {
				groomed[id] = f.Key
			}
		}
	}
	key := func(p Proposal) string { return p.Where + " " + groom.Words(p.Proposal) }
	seen := map[string]string{}
	for _, p := range earlier {
		switch p.Verdict {
		case Adopt:
			delete(seen, key(p)) // what was adopted and didn't help may be proposed again
		case Reject:
			seen[key(p)] = fmt.Sprintf("%s says the same, and was rejected: %s", p.ID, p.Reason)
		case Defer:
			seen[key(p)] = p.ID + " says the same, and is deferred"
		default:
			seen[key(p)] = p.ID + " says the same, and waits for the human"
		}
	}
	for _, p := range ps {
		why := seen[key(p)]
		if ids := taskID.FindAllString(p.Finding+" "+p.Proposal, -1); why == "" && len(ids) > 0 && !mailID.MatchString(p.Finding) {
			var keys []string
			for _, id := range ids {
				if k := groomed[id]; k == "" {
					keys = nil
					break
				} else if !slices.Contains(keys, k) {
					keys = append(keys, k)
				}
			}
			if len(keys) > 0 {
				why = "groom already found it (" + strings.Join(keys, ", ") + "): settle it on the board"
			}
		}
		if why != "" {
			dropped = append(dropped, Dropped{p, why})
			continue
		}
		seen[key(p)] = "it is in this review twice"
		kept = append(kept, p)
	}
	return kept, dropped
}

// Store is .aw/state/reviews.
type Store struct{ Dir string }

// file is one <date>.md: YAML front matter, which is what aw reads, and the same as text.
type file struct {
	Date      string     `yaml:"date"`
	Proposals []Proposal `yaml:"proposals"`
}

func num(id string) int {
	n, _ := strconv.Atoi(strings.TrimPrefix(id, "R-"))
	return n
}

func (s *Store) lock() (func(), error) {
	if err := os.MkdirAll(s.Dir, 0o755); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(s.Dir, ".lock"), os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		f.Close()
		return nil, err
	}
	return func() { syscall.Flock(int(f.Fd()), syscall.LOCK_UN); f.Close() }, nil
}

func (s *Store) files() ([]*file, error) {
	names, err := filepath.Glob(filepath.Join(s.Dir, "*.md"))
	if err != nil {
		return nil, err
	}
	sort.Strings(names)
	var out []*file
	for _, name := range names {
		raw, err := os.ReadFile(name)
		if err != nil {
			return nil, err
		}
		rest, ok := bytes.CutPrefix(raw, []byte("---\n"))
		front, _, ok2 := bytes.Cut(rest, []byte("\n---\n"))
		if !ok || !ok2 {
			return nil, fmt.Errorf("%s: no front matter", name)
		}
		var f file
		if err := yaml.Unmarshal(front, &f); err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		f.Date = strings.TrimSuffix(filepath.Base(name), ".md")
		out = append(out, &f)
	}
	return out, nil
}

func (s *Store) save(f *file) error {
	front, err := yaml.Marshal(f)
	if err != nil {
		return err
	}
	var b bytes.Buffer
	fmt.Fprintf(&b, "---\n%s---\n# Self-review %s\n", front, f.Date)
	for _, p := range f.Proposals {
		b.WriteString("\n" + Text(p))
	}
	return fsutil.WriteAtomic(filepath.Join(s.Dir, f.Date+".md"), b.Bytes(), 0o644)
}

// List is every proposal, oldest first.
func (s *Store) List() ([]Proposal, error) {
	fs, err := s.files()
	if err != nil {
		return nil, err
	}
	var out []Proposal
	for _, f := range fs {
		out = append(out, f.Proposals...)
	}
	sort.SliceStable(out, func(i, j int) bool { return num(out[i].ID) < num(out[j].ID) })
	return out, nil
}

// Add files a submission in now's <date>.md, without what Dedup drops. patches are by the
// proposal's place in ps, from 1.
func (s *Store) Add(ps []Proposal, patches map[int][]byte, found []groom.Finding, by string, now time.Time) ([]Proposal, []Dropped, error) {
	unlock, err := s.lock()
	if err != nil {
		return nil, nil, err
	}
	defer unlock()
	fs, err := s.files()
	if err != nil {
		return nil, nil, err
	}
	date := now.Local().Format("2006-01-02")
	day := &file{Date: date}
	last := 0
	var earlier []Proposal
	for _, f := range fs {
		if f.Date == date {
			day = f
		}
		earlier = append(earlier, f.Proposals...)
	}
	sort.SliceStable(earlier, func(i, j int) bool { return num(earlier[i].ID) < num(earlier[j].ID) })
	if n := len(earlier); n > 0 {
		last = num(earlier[n-1].ID)
	}
	ps = slices.Clone(ps)
	for i := range ps { // Patch holds the place until the proposal has its ID
		ps[i].Patch = strconv.Itoa(i + 1)
	}
	kept, dropped := Dedup(ps, earlier, found)
	for i := range kept {
		p := &kept[i]
		place, _ := strconv.Atoi(p.Patch)
		last++
		p.ID, p.By, p.At, p.Patch = "R-"+strconv.Itoa(last), by, now, ""
		if patch := patches[place]; len(patch) > 0 {
			p.Patch, p.PatchSum = p.ID+".diff", sum(patch)
			if err := fsutil.WriteAtomic(filepath.Join(s.Dir, p.Patch), patch, 0o644); err != nil {
				return nil, nil, err
			}
		}
	}
	if len(kept) == 0 {
		return nil, dropped, nil
	}
	day.Proposals = append(day.Proposals, kept...)
	return kept, dropped, s.save(day)
}

// Rule lets rule change one proposal the human hasn't settled, and saves it, even when rule
// fails: what it had done by then is kept.
func (s *Store) Rule(id string, rule func(p *Proposal) error) (Proposal, error) {
	unlock, err := s.lock()
	if err != nil {
		return Proposal{}, err
	}
	defer unlock()
	fs, err := s.files()
	if err != nil {
		return Proposal{}, err
	}
	for _, f := range fs {
		for i := range f.Proposals {
			p := &f.Proposals[i]
			if p.ID != id {
				continue
			}
			if p.Settled() {
				return *p, fmt.Errorf("%s is already ruled: %s", id, p.Verdict)
			}
			rerr := rule(p)
			return *p, errors.Join(rerr, s.save(f))
		}
	}
	return Proposal{}, fmt.Errorf("no proposal %s (aw lessons proposals --all lists them)", id)
}

func sum(patch []byte) string {
	h := sha256.Sum256(patch)
	return hex.EncodeToString(h[:])
}

// Patch is a proposal's patch (nil = it has none), as it was proposed: one that has changed since
// is an error, as the human was shown another.
func (s *Store) Patch(p Proposal) ([]byte, error) {
	if p.Patch == "" {
		return nil, nil
	}
	raw, err := os.ReadFile(filepath.Join(s.Dir, p.Patch))
	if err != nil {
		return nil, err
	}
	if sum(raw) != p.PatchSum {
		return nil, fmt.Errorf("%s has changed since it was proposed", p.Patch)
	}
	return raw, nil
}

// Show is Text with what the patch changes, for the human to read before ruling.
func (s *Store) Show(p Proposal) string {
	raw, err := s.Patch(p)
	if err != nil {
		return text(p, "can't be adopted: "+err.Error())
	}
	return text(p, string(raw))
}

// Text is a proposal for people: its line, where its patch is, and its ruling.
func Text(p Proposal) string { return text(p, "") }

func text(p Proposal, patch string) string {
	s := p.ID + " " + p.Line() + "\n"
	if p.Patch != "" {
		s += "    patch: .aw/state/reviews/" + p.Patch + "\n"
	}
	if patch != "" {
		s += "    " + strings.ReplaceAll(strings.TrimSuffix(patch, "\n"), "\n", "\n    ") + "\n"
	}
	if p.Verdict != "" {
		s += "    " + p.Verdict + " " + p.Decided.Local().Format("2006-01-02")
		if p.Reason != "" {
			s += ": " + p.Reason
		}
		if p.Outcome != "" {
			s += " (" + p.Outcome + ")"
		}
		s += "\n"
	}
	return s
}

// Waiting are the proposals the human hasn't ruled; a deferred one isn't waiting.
func Waiting(ps []Proposal) []Proposal {
	return slices.DeleteFunc(slices.Clone(ps), func(p Proposal) bool { return p.Verdict != "" })
}

func plural(n int, what string) string {
	if n == 1 {
		return "1 " + what
	}
	return fmt.Sprintf("%d %ss", n, what)
}

// Decisions is one decision for all the proposals that wait (D198), so a review is one line in
// the summary.
func Decisions(ps []Proposal) []decisions.Decision {
	w := Waiting(ps)
	if len(w) == 0 {
		return nil
	}
	ids := make([]string, len(w))
	for i, p := range w {
		ids[i] = p.ID
	}
	return []decisions.Decision{{Kind: decisions.Lesson, Key: "review:" + w[0].ID, Since: w[0].At,
		Text:    fmt.Sprintf("self-review: %s to rule (%s)", plural(len(w), "proposal"), strings.Join(ids, ", ")),
		Command: "aw lessons proposals"}}
}

// State is review.json: when the last review was due and handled, whom it was mailed to (nobody:
// there was nothing to review), and when it was answered, with how many proposals.
type State struct {
	Last     time.Time `json:"last,omitzero"`
	To       []string  `json:"to,omitempty"`
	Answered time.Time `json:"answered,omitzero"`
	Proposed int       `json:"proposed,omitempty"`
}

func statePath(dir string) string { return filepath.Join(dir, "review.json") }

// LoadState reads review.json; none is the zero state.
func LoadState(dir string) (State, error) {
	var st State
	b, err := os.ReadFile(statePath(dir))
	if errors.Is(err, os.ErrNotExist) {
		return st, nil
	}
	if err != nil {
		return st, err
	}
	if err := json.Unmarshal(b, &st); err != nil {
		return st, fmt.Errorf("%s: %w", statePath(dir), err)
	}
	return st, nil
}

// SaveState writes review.json.
func SaveState(dir string, st State) error {
	b, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	return fsutil.WriteAtomic(statePath(dir), b, 0o644)
}

// slack is how early a review may go out, as the lessons digest's (the job looks hourly).
const slack = 5 * time.Minute

// Due reports whether a week has passed since the last review, or there has been none.
func (st State) Due(now time.Time) bool { return st.Last.IsZero() || now.Sub(st.Last) >= Every-slack }

// Since is where a review's evidence starts: the last review, but at least a week back, so one
// asked for in between has something to go by.
func (st State) Since(now time.Time) time.Time {
	week := now.Add(-Every)
	if st.Last.IsZero() || st.Last.After(week) {
		return week
	}
	return st.Last
}

// Line is the review's line in the summary (D198) when no proposal waits: those are a decision,
// which is its line then. "" when nothing happened since.
func Line(st State, ps []Proposal, since time.Time) string {
	if len(Waiting(ps)) > 0 {
		return ""
	}
	day := func(t time.Time) string { return t.Local().Format("2006-01-02") }
	switch {
	case !st.Answered.IsZero() && !st.Answered.Before(st.Last):
		if st.Answered.Before(since) {
			return ""
		}
		if st.Proposed == 0 {
			return "Self-review " + day(st.Answered) + ": nothing proposed"
		}
		return fmt.Sprintf("Self-review %s: %s, all ruled", day(st.Answered), plural(st.Proposed, "proposal"))
	case len(st.To) > 0:
		return fmt.Sprintf("Self-review: asked %s on %s, no answer yet", strings.Join(st.To, ", "), day(st.Last))
	case !st.Last.IsZero() && !st.Last.Before(since):
		return "Self-review " + day(st.Last) + ": nothing to review"
	}
	return ""
}

// Ask is the fixed prompt mailed to the orchestrator: the process sections since a time, what it
// proposed before, what groom has found, and how to answer.
func Ask(since, now time.Time, process string, earlier []Proposal, found []groom.Finding) string {
	stamp := func(t time.Time) string { return t.Local().Format("2006-01-02 15:04") }
	var b strings.Builder
	fmt.Fprintf(&b, "Review your own process, %s to %s: how you assign, nudge, track and mail. Propose what would improve it.\n", stamp(since), stamp(now))
	if strings.TrimSpace(process) == "" {
		process = "\nThe process sections have nothing for this time.\n"
	}
	b.WriteString(process)
	b.WriteString(`
Before you propose anything:
1. Read the sections above. The daily digest has the same ones for its own day (aw lessons digest).
2. Sample the mail they name: aw lessons read <id>, or aw lessons read --thread <id>.
3. Read your assignment history: aw task list, and aw task show T-n for the tasks named above.
4. Read your own notes, .aw/notes/<your name>.md.
`)
	var open []Proposal
	for _, p := range earlier {
		if p.Verdict != Adopt {
			open = append(open, p)
		}
	}
	if len(open) > 0 {
		b.WriteString("\nAlready proposed; the same again is dropped:\n")
		for _, p := range open[max(0, len(open)-20):] {
			b.WriteString("  " + strings.ReplaceAll(strings.TrimSuffix(Text(p), "\n"), "\n", "\n  ") + "\n")
		}
	}
	if len(found) > 0 {
		b.WriteString("\nAlready found by groom; settle these on the board instead:\n")
		for _, f := range found[:min(20, len(found))] {
			fmt.Fprintf(&b, "  %s %s\n", f.Kind, f.Text)
		}
		if n := len(found) - 20; n > 0 {
			fmt.Fprintf(&b, "  +%d more (aw groom)\n", n)
		}
	}
	fmt.Fprintf(&b, `
Answer with 0 to %d proposals, one a line, in this format:
  %s
  persona  a change to a persona file        config  a change to .aw/aw.toml
  habit    how you'll work from now on       notes   an observation to keep in your notes
FINDING needs evidence: counts, or task and mail ids. Propose only what the evidence supports.

  aw lessons propose <<'EOF'
  FINDING ... | PROPOSAL ... | WHERE persona | RISK low
  EOF
  aw lessons propose --none        # nothing is worth proposing

For persona and config, add the change as a patch when you can: --patch 1=file.diff for the first
line's. It may change one file, under .aw/. Make it with diff -u against a copy.
The human rules each proposal, and nothing changes before that. A change that needs a new job,
agent or tool isn't a proposal: file a task (aw task new), or aw lesson new --target aw when it's
aw's own.
`, Max, Format)
	return b.String()
}
