package lessons

import (
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"agent-watch/internal/decisions"
	"agent-watch/internal/mail"
	"agent-watch/internal/task"
	"agent-watch/internal/usage"
)

// The process sections (D215, orchestrator-learning R1): how the team's mail, wakes, assignments
// and reviews went, from the digest's own inputs, with counts and ids as evidence. Mail is counted
// from every message in the senders' sent folders (Inputs.Mail), never from a listed inbox, so a
// cap on listing inboxes (#17) can't skew a count.

// The sections, as [review] sections names them.
const (
	Mail          = "mail"
	Wakes         = "wakes"
	Orchestration = "orchestration"
	Reviews       = "reviews"
)

// Process is the process sections; one that is nil or empty has nothing to say or is off.
type Process struct {
	Mail          *MailFlow    `json:"mail,omitempty"`
	Wakes         []WakeYield  `json:"wakes,omitempty"`
	Ignored       []Ignored    `json:"ignored,omitempty"` // nudges no turn followed within idle_after
	Orchestration *Assignments `json:"orchestration,omitempty"`
	Reviews       *ReviewLoop  `json:"reviews,omitempty"`
	IdleAfter     Span         `json:"idle_after"`
	TaskStale     Span         `json:"task_stale"`
}

// Count is how many of something there were.
type Count struct {
	Key string `json:"key"`
	N   int    `json:"n"`
}

// MailFlow is the period's mail.
type MailFlow struct {
	Messages int     `json:"messages"`
	Kinds    []Count `json:"kinds"`  // most first
	Routes   []Count `json:"routes"` // "from>to", once per To recipient, most first
	Hops     float64 `json:"hops"`   // on average
	NoReply  int     `json:"no_reply"`
	// Status mail that reached the human, and how much did in the same length of time before.
	HumanStatus       int       `json:"human_status"`
	HumanStatusBefore int       `json:"human_status_before"`
	HumanStatusMail   []MailRef `json:"human_status_mail,omitempty"`
	// Questions and requests between agents that got no answer, and threads the human hasn't answered.
	// Only mail whose task_stale to be answered in ended in the period (D216).
	Unanswered      []MailRef `json:"unanswered,omitempty"`
	HumanUnanswered []MailRef `json:"human_unanswered,omitempty"`
}

// WakeYield is what the wakes with one label gave: how many there were, their turns, and how many
// had none before the next wake.
type WakeYield struct {
	Label string `json:"label"`
	Wakes int    `json:"wakes"`
	Turns int    `json:"turns"`
	None  int    `json:"none"`
}

// Ignored is a nudge that no turn followed in time.
type Ignored struct {
	Agent string    `json:"agent"`
	Label string    `json:"label"`
	Task  string    `json:"task,omitempty"`
	At    time.Time `json:"at"`
}

// Span is a duration, written as Go writes it ("1h30m0s").
type Span time.Duration

func (s Span) String() string               { return time.Duration(s).String() }
func (s Span) MarshalText() ([]byte, error) { return []byte(s.String()), nil }
func (s *Span) UnmarshalText(b []byte) error {
	d, err := time.ParseDuration(string(b))
	*s = Span(d)
	return err
}

// Lag is how long something took one agent, on average and at most.
type Lag struct {
	Who     string `json:"who"`
	N       int    `json:"n"`
	Avg     Span   `json:"avg"`
	Longest Span   `json:"longest"`
	Task    string `json:"task"` // the longest one's
}

// Stall is an open task nothing has happened to for over task_stale.
type Stall struct {
	Task  string    `json:"task"`
	State string    `json:"state"`
	On    []string  `json:"on,omitempty"` // whose move it is; none = nobody on the team can make it
	Since time.Time `json:"since"`
}

// Busy is a task assigned to an agent that had others in hand.
type Busy struct {
	Task string   `json:"task"`
	To   string   `json:"to"`
	Had  []string `json:"had"`
}

// Reassign is a task moved from one owner to another.
type Reassign struct {
	Task string `json:"task"`
	From string `json:"from"`
	To   string `json:"to"`
}

// Assignments is how work was handed out.
type Assignments struct {
	Started    []Lag      `json:"started,omitempty"` // assigned to started, by owner
	Stalled    []Stall    `json:"stalled,omitempty"` // longest first
	Busy       []Busy     `json:"busy,omitempty"`
	Reassigned []Reassign `json:"reassigned,omitempty"`
}

// Again is a task whose review was asked for more than once.
type Again struct {
	Task  string `json:"task"`
	Times int    `json:"times"`
}

// ReviewLoop is how reviews went.
type ReviewLoop struct {
	Verdicts []Lag   `json:"verdicts,omitempty"` // review-request to verdict, by who gave it
	Again    []Again `json:"again,omitempty"`
}

// process works out the sections that are on; nil when none has anything.
func process(in_ Inputs) *Process {
	p := &Process{IdleAfter: Span(in_.IdleAfter), TaskStale: Span(in_.TaskStale)}
	on := func(s string) bool { return slices.Contains(in_.Sections, s) }
	if on(Mail) {
		p.Mail = mailFlow(in_)
	}
	if on(Wakes) {
		p.wakes(in_)
	}
	if on(Orchestration) {
		p.Orchestration = assignments(in_)
	}
	if on(Reviews) {
		p.Reviews = reviewLoop(in_)
	}
	if p.Mail == nil && p.Wakes == nil && p.Orchestration == nil && p.Reviews == nil {
		return nil
	}
	return p
}

// Findings reports whether the sections hold anything worth a review by itself. Volume isn't:
// the last digest and the daily summary are mail too, so there would always be a next digest.
// Nor is how long starts and verdicts took: work that went well has those too.
func (p *Process) Findings() bool {
	return p != nil && (p.Mail != nil && len(p.Mail.Unanswered)+len(p.Mail.HumanUnanswered) > 0 ||
		len(p.Ignored) > 0 ||
		p.Orchestration != nil && len(p.Orchestration.Stalled)+len(p.Orchestration.Busy)+len(p.Orchestration.Reassigned) > 0 ||
		p.Reviews != nil && len(p.Reviews.Again) > 0)
}

func counts(m map[string]int) []Count {
	var out []Count
	for k, n := range m {
		out = append(out, Count{k, n})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].N != out[j].N {
			return out[i].N > out[j].N
		}
		return out[i].Key < out[j].Key
	})
	return out
}

func threadRoot(m *mail.Message) string {
	if len(m.References) > 0 {
		return m.References[0]
	}
	return m.ID
}

// fellDue says whether what was sent at sent, with grace to act on it, ran out of time in the
// period: after Since, up to and with Now. So each is judged in one digest, however late in a
// period it was sent (D216).
func (in_ Inputs) fellDue(sent time.Time, grace time.Duration) bool {
	due := sent.Add(grace)
	return due.After(in_.Since) && !due.After(in_.Now)
}

// mailFlow counts the mail sent in the period, and lists what is still unanswered of the mail that
// fell due in it, some of which may be from before.
func mailFlow(in_ Inputs) *MailFlow {
	f := &MailFlow{}
	kinds, routes := map[string]int{}, map[string]int{}
	replied := map[string]bool{}
	threads, about := map[string][]*mail.Message{}, map[string][]*mail.Message{}
	tasks := map[string]*task.Task{}
	for _, t := range in_.Tasks {
		tasks[t.ID] = t
	}
	var period, due []*mail.Message
	for _, m := range in_.Mail {
		if !m.Date.Before(in_.Now) {
			continue
		}
		replied[m.InReplyTo] = true
		threads[threadRoot(m)] = append(threads[threadRoot(m)], m)
		if m.Task != "" {
			about[m.Task] = append(about[m.Task], m)
		}
		if in(m.Date, in_.Since, in_.Now) {
			period = append(period, m)
		}
		if team(m.From) && in_.fellDue(m.Date, in_.TaskStale) { // not the human's own, or aw's, which can't be replied to
			due = append(due, m)
		}
	}
	byDate := func(a, b *mail.Message) int { return a.Date.Compare(b.Date) }
	slices.SortStableFunc(period, byDate)
	slices.SortStableFunc(due, byDate)
	// answered: one of who has since written in m's thread, written to its sender about its task,
	// or acted on its task.
	answered := func(m *mail.Message, who []string) bool {
		later := func(x *mail.Message) bool {
			return x.ID != m.ID && !x.Date.Before(m.Date) && slices.Contains(who, x.From)
		}
		for _, x := range threads[threadRoot(m)] {
			if later(x) {
				return true
			}
		}
		for _, x := range about[m.Task] {
			if later(x) && slices.Contains(slices.Concat(x.To, x.Cc), m.From) {
				return true
			}
		}
		if t := tasks[m.Task]; t != nil {
			for _, e := range t.History {
				if e.At.After(m.Date) && e.At.Before(in_.Now) && slices.Contains(who, e.By) {
					return true
				}
			}
		}
		return false
	}
	ref := func(m *mail.Message) MailRef {
		return MailRef{ID: m.ID, From: m.From, To: strings.Join(m.To, ","), Subject: m.Subject, At: m.Date}
	}
	human := map[string]int{} // a thread's place in HumanUnanswered
	hops := 0
	for _, m := range period {
		kind := m.Kind
		if kind == "" {
			kind = "(none)"
		}
		kinds[kind]++
		for _, to := range m.To {
			routes[m.From+">"+to]++
		}
		hops += m.Hops
		if !replied[m.ID] {
			f.NoReply++
		}
		if toHuman(m) && m.Kind == "status" {
			f.HumanStatusMail = append(f.HumanStatusMail, ref(m))
		}
	}
	for _, m := range due {
		switch asks := m.Kind == "question" || m.Kind == "request"; {
		case slices.Contains(m.To, mail.Human):
			if (asks || m.Kind == "blocked" || m.Kind == "") && !answered(m, []string{mail.Human}) {
				root := threadRoot(m)
				if _, ok := human[root]; !ok {
					r := ref(m)
					r.ID, r.Count = root, len(threads[root])
					human[root] = len(f.HumanUnanswered)
					f.HumanUnanswered = append(f.HumanUnanswered, r)
				}
			}
		case asks && !answered(m, m.To):
			f.Unanswered = append(f.Unanswered, ref(m))
		}
	}
	if len(period)+len(f.Unanswered)+len(f.HumanUnanswered) == 0 {
		return nil
	}
	f.Messages, f.Kinds, f.Routes = len(period), counts(kinds), counts(routes)
	f.Hops = float64(hops) / float64(max(1, len(period)))
	f.HumanStatus = len(f.HumanStatusMail)
	before := in_.Since.Add(-in_.Now.Sub(in_.Since))
	for _, m := range in_.Mail {
		if toHuman(m) && m.Kind == "status" && in(m.Date, before, in_.Since) {
			f.HumanStatusBefore++
		}
	}
	return f
}

func toHuman(m *mail.Message) bool {
	return slices.Contains(m.To, mail.Human) || slices.Contains(m.Cc, mail.Human)
}

// wakes: what each wake gave, of those whose idle_after ended in the period: one too recent for that
// is the next digest's (D216). An agent's whose turns aw has never read (no transcript to go by)
// aren't judged.
func (p *Process) wakes(in_ Inputs) {
	turns := map[string][]time.Time{}
	for _, t := range in_.Turns {
		if t.Wake != usage.Heartbeat { // D249: neither work nor a wake to judge
			turns[t.Agent] = append(turns[t.Agent], t.Time)
		}
	}
	for _, ts := range turns {
		slices.SortFunc(ts, time.Time.Compare)
	}
	// between is how many turns the agent had from from up to to.
	between := func(agent string, from, to time.Time) int {
		ts := turns[agent]
		at := func(x time.Time) int { return sort.Search(len(ts), func(i int) bool { return !ts[i].Before(x) }) }
		return max(0, at(to)-at(from))
	}
	byAgent := map[string][]usage.Wake{}
	for _, w := range in_.Wakes {
		if w.Typed() && w.Kind != usage.Enter && w.Kind != usage.Heartbeat && w.At.Before(in_.Now) { // enter only sends the line typed before it
			byAgent[w.Agent] = append(byAgent[w.Agent], w)
		}
	}
	rows := map[string]*WakeYield{}
	for agent, ws := range byAgent {
		if len(turns[agent]) == 0 {
			continue
		}
		sort.SliceStable(ws, func(i, j int) bool { return ws[i].At.Before(ws[j].At) })
		for i, w := range ws {
			if !in_.fellDue(w.At, in_.IdleAfter) {
				continue
			}
			end := in_.Now
			if i+1 < len(ws) {
				end = ws[i+1].At
			}
			r := rows[w.Label()]
			if r == nil {
				r = &WakeYield{Label: w.Label()}
				rows[w.Label()] = r
			}
			r.Wakes++
			if n := between(agent, w.At, end); n > 0 {
				r.Turns += n
			} else {
				r.None++
			}
			if (w.Kind == "mail" || w.Kind == "work") && between(agent, w.At, w.At.Add(in_.IdleAfter)) == 0 {
				p.Ignored = append(p.Ignored, Ignored{Agent: agent, Label: w.Label(), Task: w.Task, At: w.At})
			}
		}
	}
	for _, r := range rows {
		p.Wakes = append(p.Wakes, *r)
	}
	sort.Slice(p.Wakes, func(i, j int) bool {
		a, b := p.Wakes[i], p.Wakes[j]
		if a.Wakes != b.Wakes {
			return a.Wakes > b.Wakes
		}
		return a.Label < b.Label
	})
	sort.Slice(p.Ignored, func(i, j int) bool {
		a, b := p.Ignored[i], p.Ignored[j]
		if !a.At.Equal(b.At) {
			return a.At.Before(b.At)
		}
		return a.Agent < b.Agent
	})
}

// lags gathers how long things took, by who.
type lags map[string]*Lag

func (ls lags) add(who, id string, d time.Duration) {
	l := ls[who]
	if l == nil {
		l = &Lag{Who: who}
		ls[who] = l
	}
	l.N++
	l.Avg += Span(d) // the sum, until rows
	if l.N == 1 || Span(d) > l.Longest {
		l.Longest, l.Task = Span(d), id
	}
}

func (ls lags) rows() []Lag {
	var out []Lag
	for _, l := range ls {
		l.Avg /= Span(l.N)
		out = append(out, *l)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Who < out[j].Who })
	return out
}

// newOwner is who a history entry assigned the task to (task.Board.Assign's note), or "".
func newOwner(e task.Event) string {
	who, _ := strings.CutPrefix(e.Note, "owner ")
	if who == e.Note {
		return ""
	}
	return who
}

// inHand are the states a builder holds a task in until its next: one at a time, to approval.
var inHand = []string{task.Assigned, task.InProgress, task.InReview, task.ChangesRequested}

// held says whether agent had t in hand just before at.
func held(t *task.Task, agent string, at time.Time) bool {
	owner, state := "", ""
	for _, e := range t.History {
		if !e.At.Before(at) {
			break
		}
		if o := newOwner(e); o != "" {
			owner = o
		}
		state = e.To
	}
	return owner == agent && slices.Contains(inHand, state)
}

// mover is whose move an open task is, as the watcher has it (D51). ok is false for a task that
// waits, is blocked or has no owner: the digest's gated section and groom (D202) have those.
func mover(t *task.Task, holders func(string) []string) (who []string, ok bool) {
	if t.Waiting() != "" {
		return nil, false
	}
	hold := func(capability string) []string {
		if holders == nil {
			return nil
		}
		return holders(capability)
	}
	switch t.State {
	case task.Assigned, task.InProgress, task.ChangesRequested:
		return []string{t.Owner}, t.Owner != ""
	case task.InReview:
		return []string{t.Reviewer}, t.Reviewer != ""
	case task.Approved:
		return hold("merge"), true
	case task.InQA:
		return hold("qa"), true
	case task.QAPassed:
		return hold("accept"), true
	}
	return nil, false
}

func assignments(in_ Inputs) *Assignments {
	a := &Assignments{}
	started := lags{}
	type handed struct {
		at time.Time
		Busy
	}
	var busy []handed
	for _, t := range in_.Tasks {
		owner := ""
		var since time.Time // when the owner was given it, until they start
		for _, e := range t.History {
			if !e.At.Before(in_.Now) {
				break
			}
			now := in(e.At, in_.Since, in_.Now)
			if to := newOwner(e); to != "" && to != owner {
				if now && owner != "" {
					a.Reassigned = append(a.Reassigned, Reassign{Task: t.ID, From: owner, To: to})
				}
				if now && to != mail.Human && slices.Contains(inHand, e.To) {
					var had []string
					for _, u := range in_.Tasks {
						if u.ID != t.ID && held(u, to, e.At) {
							had = append(had, u.ID)
						}
					}
					if len(had) > 0 {
						busy = append(busy, handed{e.At, Busy{Task: t.ID, To: to, Had: had}})
					}
				}
				owner, since = to, time.Time{}
				if e.To == task.Assigned {
					since = e.At
				}
			}
			if e.From == task.Assigned && e.To != task.Assigned {
				if now && !since.IsZero() && (e.To == task.InProgress || e.To == task.InReview) {
					started.add(owner, t.ID, e.At.Sub(since))
				}
				since = time.Time{}
			}
		}
		if n := len(t.History); n > 0 && t.Open() {
			last := t.History[n-1].At
			if on, ok := mover(t, in_.Holders); ok && in_.Now.Sub(last) > in_.TaskStale {
				a.Stalled = append(a.Stalled, Stall{Task: t.ID, State: t.State, On: on, Since: last})
			}
		}
	}
	a.Started = started.rows()
	sort.SliceStable(a.Stalled, func(i, j int) bool { return a.Stalled[i].Since.Before(a.Stalled[j].Since) })
	sort.SliceStable(busy, func(i, j int) bool { return busy[i].at.Before(busy[j].at) })
	for _, b := range busy {
		a.Busy = append(a.Busy, b.Busy)
	}
	if len(a.Started)+len(a.Stalled)+len(a.Busy)+len(a.Reassigned) == 0 {
		return nil
	}
	return a
}

func reviewLoop(in_ Inputs) *ReviewLoop {
	r := &ReviewLoop{}
	verdicts := lags{}
	for _, t := range in_.Tasks {
		var asked time.Time
		times, again := 0, false
		for _, e := range t.History {
			if !e.At.Before(in_.Now) {
				break
			}
			now := in(e.At, in_.Since, in_.Now)
			switch {
			case strings.HasPrefix(e.Note, "review-request"): // not an unblock back into review
				asked = e.At
				times++
				again = again || now && times > 1
			case e.From == task.InReview && (e.To == task.Approved || e.To == task.ChangesRequested):
				if now && !asked.IsZero() {
					verdicts.add(e.By, t.ID, e.At.Sub(asked))
				}
				asked = time.Time{}
			}
		}
		if again {
			r.Again = append(r.Again, Again{Task: t.ID, Times: times})
		}
	}
	r.Verdicts = verdicts.rows()
	if len(r.Verdicts)+len(r.Again) == 0 {
		return nil
	}
	return r
}

// shown is how much evidence the mail lists for one finding; --json has it all.
const shown = 5

// some joins the first few, and says how many more there are.
func some[T any](xs []T, sep string, f func(T) string) string {
	var out []string
	for _, x := range xs[:min(shown, len(xs))] {
		out = append(out, f(x))
	}
	s := strings.Join(out, sep)
	if n := len(xs) - shown; n > 0 {
		s += fmt.Sprintf(" +%d more", n)
	}
	return s
}

func plural(n int, what string) string {
	if n == 1 {
		return "1 " + what
	}
	return fmt.Sprintf("%d %ss", n, what)
}

func took(s Span) string {
	if time.Duration(s) < time.Minute {
		return "under 1m"
	}
	return decisions.Age(time.Duration(s))
}

func count(c Count) string { return fmt.Sprintf("%s %d", c.Key, c.N) }

func lagText(ls []Lag, what string) string {
	return some(ls, ", ", func(l Lag) string {
		return fmt.Sprintf("%s %s (longest %s, %s; %s)", l.Who, took(l.Avg), took(l.Longest), l.Task, plural(l.N, what))
	})
}

// FormatProcess is the process sections alone, as the digest prints them; "" with none (D219).
func FormatProcess(p *Process, now time.Time) string {
	var b strings.Builder
	p.format(&b, now)
	return b.String()
}

func (p *Process) format(b *strings.Builder, now time.Time) {
	if p == nil {
		return
	}
	age := func(t time.Time) string { return decisions.Age(now.Sub(t)) }
	if m := p.Mail; m != nil {
		b.WriteString("\nOrchestrator process, mail flow (every message sent, counted from the store):\n")
		if m.Messages > 0 { // none: only what was left unanswered from just before
			fmt.Fprintf(b, "  %s: %s\n", plural(m.Messages, "message"), some(m.Kinds, ", ", count))
			fmt.Fprintf(b, "  routes: %s\n", some(m.Routes, ", ", count))
			fmt.Fprintf(b, "  average hops %.1f; %d got no reply\n", m.Hops, m.NoReply)
		}
		if m.HumanStatus+m.HumanStatusBefore > 0 {
			fmt.Fprintf(b, "  status mail to the human: %d (%d in the same time before)", m.HumanStatus, m.HumanStatusBefore)
			if m.HumanStatus > 0 {
				b.WriteString(": " + some(m.HumanStatusMail, ", ", func(r MailRef) string { return r.ID }))
			}
			b.WriteString("\n")
		}
		if len(m.Unanswered) > 0 {
			fmt.Fprintf(b, "  questions and requests nobody answered:\n    %s\n", some(m.Unanswered, "\n    ", func(r MailRef) string {
				return fmt.Sprintf("%s %s to %s, %s: %q", r.ID, r.From, r.To, age(r.At), oneLine(r.Subject, 80))
			}))
		}
		if len(m.HumanUnanswered) > 0 {
			fmt.Fprintf(b, "  threads the human never answered:\n    %s\n", some(m.HumanUnanswered, "\n    ", func(r MailRef) string {
				return fmt.Sprintf("%s %s, %s: %q", r.ID, r.From, age(r.At), oneLine(r.Subject, 80))
			}))
		}
	}
	if len(p.Wakes) > 0 {
		b.WriteString("\nOrchestrator process, wakes:\n")
		for _, w := range p.Wakes[:min(Top, len(p.Wakes))] {
			fmt.Fprintf(b, "  %-24s %s, %s, %d with none\n", w.Label, plural(w.Wakes, "wake"), plural(w.Turns, "turn"), w.None)
		}
		if len(p.Ignored) > 0 {
			fmt.Fprintf(b, "  nudges ignored (no turn within %s): %s\n", took(p.IdleAfter), some(p.Ignored, ", ", func(i Ignored) string {
				s := i.Agent + " " + i.Label
				if i.Task != "" {
					s += " (" + i.Task + ")"
				}
				return s + " at " + stamp(i.At)
			}))
		}
	}
	if a := p.Orchestration; a != nil {
		b.WriteString("\nOrchestrator process, orchestration:\n")
		if len(a.Started) > 0 {
			fmt.Fprintf(b, "  assigned to started: %s\n", lagText(a.Started, "task"))
		}
		if len(a.Stalled) > 0 {
			fmt.Fprintf(b, "  stalled over %s: %s\n", took(p.TaskStale), some(a.Stalled, ", ", func(s Stall) string {
				on := strings.Join(s.On, " or ")
				if on == "" {
					on = "nobody"
				}
				return fmt.Sprintf("%s %s on %s for %s", s.Task, s.State, on, age(s.Since))
			}))
		}
		if len(a.Busy) > 0 {
			fmt.Fprintf(b, "  assigned to a busy builder: %s\n", some(a.Busy, ", ", func(x Busy) string {
				return fmt.Sprintf("%s to %s (had %s)", x.Task, x.To, strings.Join(x.Had, ", "))
			}))
		}
		if len(a.Reassigned) > 0 {
			fmt.Fprintf(b, "  reassigned: %s\n", some(a.Reassigned, ", ", func(x Reassign) string { return x.Task + " " + x.From + " to " + x.To }))
		}
	}
	if r := p.Reviews; r != nil {
		b.WriteString("\nOrchestrator process, review loop:\n")
		if len(r.Verdicts) > 0 {
			fmt.Fprintf(b, "  review-request to verdict: %s\n", lagText(r.Verdicts, "review"))
		}
		if len(r.Again) > 0 {
			fmt.Fprintf(b, "  reviewed again: %s\n", some(r.Again, ", ", func(x Again) string { return fmt.Sprintf("%s %d times", x.Task, x.Times) }))
		}
	}
}
