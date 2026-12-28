package ui

import (
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"agent-watch/internal/coxswain"
	"agent-watch/internal/task"
	"agent-watch/internal/usage"
)

type row struct {
	key   string
	cells []string
	style string
	bold  bool
	data  any
	gauge *gauge     // the row's line in the panel (D224)
	meter *activity  // drawn in the resource's meter column; nil = the cell's text (D222)
	moved *movedNote // nil = the row has none
}

// movedNote is a row's cell in the resource's noteTo column while its noteFrom column is dropped (D229).
type movedNote struct {
	cell  string
	extra bool // the cell has other notes, which win where not all of them fit
}

type hint struct{ key, label string }

// binding is a key a resource handles on its selected row.
type binding struct {
	hint
	run func(a *App, v *tableView, r row) tea.Cmd
}

// sortKey is a shift-letter sort on one column (D44). less compares rows in ascending order.
type sortKey struct {
	key, label string
	col        int
	less       func(x, y row) bool
}

// resource is the declarative part of a table view (PLAN §7.5).
type resource struct {
	name, crumb string
	cols        []string
	wide        int // the column that shrinks first when space runs out
	rows        func(a *App, scope string) []row
	bindings    []binding // enter is bindings[0] when its key is "enter"
	sorts       []sortKey
	tail        bool                      // follow the last row, like kubectl get -w (D43)
	meter       int                       // the column of row.meter, minMeter to maxMeter cells wide; 0 = none (D222)
	optional    []int                     // columns dropped, in this order, before any is cut when space runs out (D74)
	noteFrom    int                       // when this column is dropped, row.moved says in noteTo what it said (D229)
	noteTo      int                       // cut after the other columns, for its notes; 0 = none
	markable    bool                      // space marks rows for bulk actions (D84)
	noRow       map[string]bool           // binding keys that work on an empty table too (the row is zero)
	empty       func(scope string) string // what an empty scoped view says (D115); nil = nothing
	turns       bool                      // made of the turns alone, so empty until they are read (T-4)
	none        string                    // what the unscoped view says when it has no rows (D167); "" = nothing
	noTurns     bool                      // has nothing from the turns, so new ones don't rebuild it (D218)
	// note is a line above the table, whatever its rows (D213); nil or "" = none. It is an error's
	// colour unless noteInfo.
	note     func(a *App, scope string) string
	noteInfo bool
	draw     func(a *App, v *tableView, w, h int) []string // draws the rows instead of a table (D227); nil = a table
	keys     func(a *App, v *tableView, k string) bool     // takes a key before the cursor does; nil = none
	// scope applies number key n (0 all, 1 human, 2-9 favourites) to the view (D87); nil = none.
	scope func(a *App, v *tableView, n int, who string) bool
}

// tableView is the one generic table: filtering, cursor and scrolling for any resource.
type tableView struct {
	res    *resource
	scope  string // e.g. a mailbox for :mail <box>
	filter string
	rows   []row
	cursor int
	key    string // the selected row's key (D25)
	offset int
	page   int // rows the last render showed, for pgup/pgdown
	rowsAt int // the line of the last render the first row shown is on (D224)
	line   int // the line of the last render the selected row is on, -1 if none (D221)
	sortBy *sortKey
	desc   bool
	marked map[string]bool // row keys marked with space (D84)

	// Kept between refreshes and frames (D218): the filter as compiled, for the text it was
	// compiled from, and the widest cell of each column, nil until a frame measures the rows.
	re       *regexp.Regexp
	reErr    error
	reOf     string
	exclude  bool
	measured []int
	// The widest cell of noteTo with every row's moved note, and without those that are extra (D229).
	allNotes, fewNotes int
}

func newTable(res *resource, scope, filter string) *tableView {
	return &tableView{res: res, scope: scope, filter: filter}
}

// compileFilter checks a filter: a case-insensitive regex, or !regex to exclude.
func compileFilter(f string) (re *regexp.Regexp, exclude bool, err error) {
	if strings.HasPrefix(f, "!") {
		f, exclude = f[1:], true
	}
	re, err = regexp.Compile("(?i)" + f)
	return re, exclude, err
}

// compiled is v.filter compiled, once for as long as it stays the same (D218).
func (v *tableView) compiled() (*regexp.Regexp, bool, error) {
	if (v.re == nil && v.reErr == nil) || v.reOf != v.filter {
		v.re, v.exclude, v.reErr = compileFilter(v.filter)
		v.reOf = v.filter
	}
	return v.re, v.exclude, v.reErr
}

// cellWidths is the widest cell of each of the n columns. Measuring takes every cell of every row,
// so it's done once per recompute, not per frame (D218).
func (v *tableView) cellWidths(n int) []int {
	if v.measured == nil {
		v.measured = make([]int, n)
		v.allNotes, v.fewNotes = 0, 0
		for _, r := range v.rows {
			if r.moved != nil {
				x := ansi.StringWidth(r.moved.cell)
				v.allNotes = max(v.allNotes, x)
				if !r.moved.extra {
					v.fewNotes = max(v.fewNotes, x)
				}
			}
			for i, c := range r.cells {
				v.measured[i] = max(v.measured[i], ansi.StringWidth(c))
			}
		}
	}
	return v.measured
}

// recompute rebuilds the rows and puts the cursor back on the same key if it is still there.
func (v *tableView) recompute(a *App) {
	v.measured = nil
	atEnd := len(v.rows) == 0 || v.cursor >= len(v.rows)-1
	all := v.res.rows(a, v.scope)
	for i, r := range all {
		if v.marked[r.key] && len(r.cells) > 0 {
			cells := append([]string{}, r.cells...)
			cells[0] = "✓ " + cells[0]
			all[i].cells = cells
		}
	}
	v.rows = all
	if v.filter != "" {
		if re, exclude, err := v.compiled(); err == nil {
			v.rows = nil
			for _, r := range all {
				if re.MatchString(strings.Join(r.cells, " ")) != exclude {
					v.rows = append(v.rows, r)
				}
			}
		}
	}
	if sk := v.sortBy; sk != nil {
		// Stable, so ties keep the default order in both directions.
		sort.SliceStable(v.rows, func(i, j int) bool {
			if v.desc {
				return sk.less(v.rows[j], v.rows[i])
			}
			return sk.less(v.rows[i], v.rows[j])
		})
	}
	if v.res.tail && atEnd {
		v.move(len(v.rows) - 1)
		return
	}
	for i, r := range v.rows {
		if r.key == v.key {
			v.cursor = i
			return
		}
	}
	v.move(v.cursor)
}

func (v *tableView) move(i int) {
	if i >= len(v.rows) {
		i = len(v.rows) - 1
	}
	if i < 0 {
		i = 0
	}
	v.cursor = i
	v.key = ""
	if i < len(v.rows) {
		v.key = v.rows[i].key
	}
}

func (v *tableView) current() (row, bool) {
	if v.cursor < len(v.rows) {
		return v.rows[v.cursor], true
	}
	return row{}, false
}

func (v *tableView) title() string {
	scope := "all"
	if v.scope != "" {
		scope = v.scope
	}
	if v.filter != "" {
		scope = "/" + v.filter
	}
	return fmt.Sprintf("%s(%s)[%d]", v.res.name, scope, len(v.rows))
}

func (v *tableView) crumb() string { return v.res.crumb }

func (v *tableView) hints() []hint {
	var hs []hint
	for _, b := range v.res.bindings {
		hs = append(hs, b.hint)
	}
	return append(hs, hint{"/", "Filter"}, hint{":", "Command"}, hint{"?", "Help"})
}

// helpHints adds the sort keys, which only the help lists: the header has no room for them.
func (v *tableView) helpHints() []hint {
	hs := v.hints()
	for _, sk := range v.res.sorts {
		hs = append(hs, hint{sk.key, "Sort " + sk.label})
	}
	if v.res == agentsRes {
		hs = append(hs, stripHints...)
	}
	return hs
}

func (v *tableView) handle(a *App, k tea.KeyMsg) (tea.Cmd, bool) {
	if v.res == agentsRes { // D226
		if cmd, ok := a.stripKey(k.String()); ok {
			return cmd, true
		}
	}
	if v.res.keys != nil && v.res.keys(a, v, k.String()) {
		return nil, true
	}
	switch k.String() {
	case "j", "down":
		v.move(v.cursor + 1)
	case "k", "up":
		v.move(v.cursor - 1)
	case "pgdown":
		v.move(v.cursor + max(v.page, 1))
	case "pgup":
		v.move(v.cursor - max(v.page, 1))
	case "g", "home":
		v.move(0)
	case "G", "end":
		v.move(len(v.rows) - 1)
	case " ":
		if !v.res.markable {
			return nil, false
		}
		if r, ok := v.current(); ok {
			if v.marked == nil {
				v.marked = map[string]bool{}
			}
			if v.marked[r.key] {
				delete(v.marked, r.key)
			} else {
				v.marked[r.key] = true
			}
			v.move(v.cursor + 1)
			v.recompute(a)
		}
	default:
		for _, b := range v.res.bindings {
			if b.key == k.String() && b.run != nil {
				r, ok := v.current()
				if !ok && !v.res.noRow[b.key] {
					return nil, true
				}
				return b.run(a, v, r), true
			}
		}
		if ks := k.String(); len(ks) == 1 && ks[0] >= '0' && ks[0] <= '9' && v.res.scope != nil {
			a.numberScope(v, int(ks[0]-'0'))
			return nil, true
		}
		for i := range v.res.sorts {
			if sk := &v.res.sorts[i]; sk.key == k.String() {
				// The first press sorts ascending; the same key again reverses (D44).
				v.desc = v.sortBy == sk && !v.desc
				v.sortBy = sk
				v.recompute(a)
				return nil, true
			}
		}
		return nil, false
	}
	return nil, true
}

func (v *tableView) refresh(a *App) tea.Cmd { return nil }

// numberScope handles 0-9 on a scoped view (D87).
func (a *App) numberScope(v *tableView, n int) {
	who := ""
	switch {
	case n == 1:
		who = "human"
	case n >= 2:
		if n-2 >= len(a.opts.Favorites) {
			a.flashError(fmt.Sprintf("no favourite %d ([ui] favorites in aw.toml)", n))
			return
		}
		who = a.opts.Favorites[n-2]
	}
	if !v.res.scope(a, v, n, who) {
		a.flashError(fmt.Sprintf("%d is the human's mailbox; it scopes :mail only", n))
		return
	}
	v.recompute(a)
}

// filterScope filters a view to rows naming who (0 clears); the human has no rows.
func filterScope(anchored bool) func(a *App, v *tableView, n int, who string) bool {
	return func(a *App, v *tableView, n int, who string) bool {
		switch who {
		case "":
			v.filter = ""
		case "human":
			return false
		default:
			v.filter = `\b` + regexp.QuoteMeta(who) + `\b`
			if anchored {
				v.filter = "^(?:✓ )?" + regexp.QuoteMeta(who) + " "
			}
		}
		return true
	}
}

// targets are the marked rows' keys still shown, sorted, or else the cursor row's (D84).
func (v *tableView) targets(r row) []string {
	var out []string
	for _, x := range v.rows {
		if v.marked[x.key] {
			out = append(out, x.key)
		}
	}
	if len(out) == 0 {
		return []string{r.key}
	}
	return out
}

// askBulk asks once about every target, then runs each, and clears the marks on yes.
func (a *App) askBulk(v *tableView, r row, verb, done string, f func(string) error) {
	ts := v.targets(r)
	q := verb + " " + ts[0] + "?"
	msg := done + " " + ts[0]
	if len(ts) > 1 {
		q = fmt.Sprintf("%s %d agents (%s)?", verb, len(ts), strings.Join(ts, ", "))
		msg = fmt.Sprintf("%s %d agents", done, len(ts))
	}
	a.ask(q, func() error {
		var errs []string
		for _, t := range ts {
			if err := f(t); err != nil {
				errs = append(errs, t+": "+err.Error())
			}
		}
		if len(errs) > 0 {
			return fmt.Errorf("%s", strings.Join(errs, "; "))
		}
		return nil
	}, msg)
	a.onYes = func() { v.marked = nil; v.recompute(a) }
	a.doingNext = ing(verb) + strings.TrimPrefix(q[:len(q)-1], verb) + "…"
}

// scroll moves the offset so that the cursor is among the visible rows.
func (v *tableView) scroll(visible int) {
	v.page = visible
	if v.cursor < v.offset {
		v.offset = v.cursor
	}
	if visible > 0 && v.cursor >= v.offset+visible {
		v.offset = v.cursor - visible + 1
	}
	if v.offset > len(v.rows) {
		v.offset = 0
	}
}

// minBesideNotes is how narrow the other columns get before a column with notes is cut (D229).
const minBesideNotes = 6

// body renders the header and the visible rows into w×h cells.
func (v *tableView) body(a *App, w, h int) []string {
	v.line = -1
	if h <= 0 {
		return nil
	}
	if v.res.draw != nil {
		return v.res.draw(a, v, w, h)
	}
	var top []string
	if v.res.note != nil && h > 1 {
		if n := v.res.note(a, v.scope); n != "" {
			st := flashErr
			if v.res.noteInfo {
				st = labelStyle
			}
			top = []string{st.Render(fit(" "+n, w))}
			h--
		}
	}
	// The header as drawn: the sorted column carries its arrow, and its width counts (D44).
	cols := slices.Clone(v.res.cols)
	meter := v.res.meter
	if meter > 0 {
		cols[meter] += " " + windowName(a.activityWindow())
	}
	if v.sortBy != nil {
		cols[v.sortBy.col] += sortArrow(v.desc)
	}
	n := len(cols)
	widths := slices.Clone(v.cellWidths(n)) // cut below to fit w
	for i, c := range cols {
		widths[i] = max(widths[i], ansi.StringWidth(c))
	}
	buckets := 0 // in the meters, all alike
	for _, r := range v.rows {
		if meter > 0 && r.meter != nil {
			buckets = len(r.meter.rates)
			widths[meter] = max(widths[meter], min(minMeter, buckets))
			break
		}
	}
	const gap = 2
	hidden := meter > 0 && !a.columnOn() // the panel shows it, or nothing does (D224)
	var drop []bool
	total := func() int {
		t := -gap
		for i, x := range widths {
			if !drop[i] {
				t += x + gap
			}
		}
		return t
	}
	// choose drops the optional columns that don't fit, and those in gone whatever the width.
	choose := func(gone ...int) {
		drop = make([]bool, n)
		for _, i := range gone {
			drop[i] = true
		}
		for _, i := range v.res.optional {
			if total() <= w {
				break
			}
			if v.sortBy == nil || v.sortBy.col != i {
				drop[i] = true
			}
		}
		if buckets > 0 && total() > w { // only a sorted meter is left here; it goes rather than be cut (D223)
			drop[meter] = true
		}
		for _, i := range slices.Backward(v.res.optional) { // a narrow one may fit after a wide one went
			if drop[i] && !slices.Contains(gone, i) {
				drop[i] = false
				drop[i] = total() > w
			}
		}
	}
	var gone []int
	if hidden {
		gone = append(gone, meter)
	}
	choose(gone...)
	// What a dropped column said goes to another (D229), and the wider cells may drop more. Where not
	// every note fits uncut, rows that have others already go without.
	from, to := v.res.noteFrom, v.res.noteTo
	moved, all := to > 0 && drop[from] && v.allNotes > 0, true
	if moved {
		gone = append(gone, from) // it stays away, or it would be said twice
		was := widths[to]
		widths[to] = max(was, v.allNotes)
		choose(gone...)
		if all = total() <= w; !all {
			widths[to] = max(was, v.fewNotes)
			choose(gone...)
		}
	}
	if buckets > 0 && !drop[meter] { // the meters take what is left over
		widths[meter] += max(min(w-total(), min(maxMeter, buckets)-widths[meter]), 0)
	}
	for total() > w && widths[v.res.wide] > 12 {
		widths[v.res.wide]--
	}
	for total() > w {
		widest := -1
		for i := range widths {
			if !drop[i] && (to == 0 || i != to) && (widest < 0 || widths[i] > widths[widest]) {
				widest = i
			}
		}
		if to > 0 && (widest < 0 || widths[widest] <= minBesideNotes) && widths[to] > minBesideNotes {
			widest = to
		}
		if widest < 0 || widths[widest] <= 1 {
			break
		}
		widths[widest]--
	}
	// line draws the cells in st, but for a meter, which has colours of its own.
	line := func(cells []string, st lipgloss.Style, m *activity) string {
		var b strings.Builder
		done := "" // what comes before b
		first := true
		for i := range widths {
			if drop[i] {
				continue
			}
			if !first {
				b.WriteString(strings.Repeat(" ", gap))
			}
			first = false
			c := ""
			if i < len(cells) {
				c = cells[i]
			}
			if m != nil && i == meter {
				done = st.Render(b.String()) + m.draw(widths[i])
				b.Reset()
				b.WriteString(strings.Repeat(" ", max(widths[i]-len(m.rates), 0)))
				continue
			}
			b.WriteString(fit(c, widths[i]))
		}
		if done == "" {
			return st.Render(fit(b.String(), w))
		}
		return fit(done+st.Render(b.String()+strings.Repeat(" ", max(w-total(), 0))), w)
	}
	out := []string{line(cols, headerStyle, nil)}
	visible := h - 1
	v.rowsAt = len(top) + 1
	v.scroll(visible)
	for i := v.offset; i < len(v.rows) && len(out) < h; i++ {
		r := v.rows[i]
		st := styles[r.style].Bold(r.bold)
		if i == v.cursor {
			st = st.Reverse(true)
			v.line = len(top) + len(out)
		}
		cells := r.cells
		if moved && r.moved != nil && (all || !r.moved.extra) {
			cells = slices.Clone(cells)
			cells[to] = r.moved.cell
		}
		out = append(out, line(cells, st, r.meter))
	}
	if len(v.rows) == 0 && len(out) < h { // D115: an empty view says why
		if e := v.emptyText(a); e != "" {
			out = append(out, labelStyle.Render(fit(" "+e, w)))
		}
	}
	return append(top, out...)
}

func sortArrow(desc bool) string {
	if desc {
		return "↓"
	}
	return "↑"
}

// emptyText explains an empty table: a filter that matches nothing, or a scope with no rows.
// Before its data has arrived, it says that instead (T-4).
func (v *tableView) emptyText(a *App) string {
	switch {
	case !a.loaded:
		return "loading…"
	case v.res.turns && !a.turnsIn:
		return waitingTurns
	case v.res == loopsRes && a.snap.LoopsLoading:
		return loadingLoops
	case v.filter != "":
		return "nothing matches /" + v.filter + " (esc clears the filter)"
	case v.scope != "" && v.res.empty != nil:
		return v.res.empty(v.scope)
	case v.scope == "":
		return v.res.none
	}
	return ""
}

// The resources (PLAN §7.2).

var agentsRes, tasksRes, mailRes, threadsRes, logRes *resource

// byCell sorts by the text of one column.
func byCell(i int) func(x, y row) bool {
	return func(x, y row) bool { return x.cells[i] < y.cells[i] }
}

// olderMail is how much mail the snapshot leaves out of box, or of every mailbox with "".
func (a *App) olderMail(box string) OlderMail {
	if box != "" {
		return a.snap.MailOlder[box]
	}
	var all OlderMail
	for _, o := range a.snap.MailOlder {
		all.N += o.N
		all.Unread += o.Unread
	}
	return all
}

// olderNote says what a view made of mail doesn't show (D218).
func olderNote(a *App, box string) string {
	o := a.olderMail(box)
	if o.N == 0 {
		return ""
	}
	s := fmt.Sprintf("%d older messages not listed", o.N)
	if o.N == 1 {
		s = "1 older message not listed"
	}
	if o.Unread > 0 {
		s += fmt.Sprintf(" (%d unread)", o.Unread)
	}
	return s + "; o lists more"
}

// olderBinding is o in the views made of mail; it works on an empty table too.
var olderBinding = binding{hint{"o", "Older"}, func(a *App, v *tableView, _ row) tea.Cmd {
	if a.olderMail(v.scope).N == 0 {
		a.setFlash("no older mail", false)
		return nil
	}
	box := v.scope
	return act("listing older mail", func() error { return a.b.OlderMail(box) })
}}

// uniqueMail is every message once (a message delivered to several mailboxes is one message),
// oldest first (D42, D43).
func uniqueMail(all []MailRow) []MailRow {
	seen := map[string]bool{}
	var out []MailRow
	for _, m := range all {
		if !seen[m.ID] {
			seen[m.ID] = true
			out = append(out, m)
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if !out[i].Date.Equal(out[j].Date) {
			return out[i].Date.Before(out[j].Date)
		}
		return out[i].ID < out[j].ID
	})
	return out
}

func rootOf(m MailRow) string {
	if m.Root != "" {
		return m.Root
	}
	return m.ID
}

// threadRows groups mail into conversations by root, newest conversation first (D42).
func threadRows(a *App, _ string) []row {
	type conv struct {
		subject string
		people  map[string]bool
		msgs    []MailRow
	}
	convs := map[string]*conv{}
	var order []string
	for _, m := range uniqueMail(a.snap.Mail) {
		root := rootOf(m)
		c := convs[root]
		if c == nil {
			c = &conv{subject: m.Subject, people: map[string]bool{}}
			convs[root] = c
			order = append(order, root)
		}
		if m.ID == root {
			c.subject = m.Subject
		}
		c.people[m.From] = true
		for _, t := range m.To {
			c.people[t] = true
		}
		c.msgs = append(c.msgs, m)
	}
	var out []row
	for _, root := range order {
		c := convs[root]
		last := c.msgs[len(c.msgs)-1]
		var people []string
		for p := range c.people {
			people = append(people, p)
		}
		sort.Strings(people)
		out = append(out, row{key: root, data: last, cells: []string{
			c.subject, strings.Join(people, ", "), strconv.Itoa(len(c.msgs)), last.From, age(a.now(), last.Date)}})
	}
	sort.SliceStable(out, func(i, j int) bool {
		return out[i].data.(MailRow).Date.After(out[j].data.(MailRow).Date)
	})
	return out
}

// logRows is all mail oldest first (D43).
func logRows(a *App, _ string) []row {
	var out []row
	for _, m := range uniqueMail(a.snap.Mail) {
		out = append(out, row{key: m.ID, bold: mailBold(m), data: m, cells: []string{
			m.Date.Local().Format("15:04:05"), m.From, strings.Join(m.To, ","), m.Subject, dash(m.Kind)}})
	}
	return out
}

func init() {
	agentsRes = &resource{
		name: "Agents", crumb: "agents",
		cols:     []string{"NAME", "PERSONA", "STATE", "STATUS", "TASK", "RUNTIME", "MODEL", "UNREAD", "ACTIVITY", "TOKENS", "COST", "ACTIVE", "RESTARTS", "AGE"},
		wide:     0,
		meter:    8,
		noteFrom: 5, // (fallback) and (switched), to STATUS
		noteTo:   3,
		optional: []int{13, 12, 10, 5, 11, 1, 8, 9}, // AGE, RESTARTS, COST, RUNTIME, ACTIVE, PERSONA, ACTIVITY, TOKENS (D223)
		markable: true,
		scope:    filterScope(true),
		rows: func(a *App, _ string) []row {
			var out []row
			today, rates := a.usageToday(), a.rates()
			burning := a.burning(rates)
			meters, gauges := a.activities(burning), a.gauges(rates, burning)
			approving := map[string]bool{}
			for _, l := range a.awaiting() {
				approving[l.Labels[coxswain.AgentLabel]] = true
			}
			for _, ag := range a.snap.Agents {
				u := today[ag.Name]
				ag.Tokens, ag.Cost, ag.CostKnown = u.Tokens(), u.Cost, u.Turns == 0 || u.CostKnown
				ag.Rate = rates[ag.Name]
				tokens, cost := usage.Human(ag.Tokens), usage.Money(ag.Cost, ag.CostKnown)
				meter := "-"
				if !a.turnsIn {
					tokens, cost, meter = pending, pending, pending
				} else if meters[ag.Name] != nil {
					meter = "" // drawn to fit
				}
				state := ag.State
				if state == "exited" {
					state = fmt.Sprintf("exited(%d)", ag.ExitStatus)
				}
				active := "-"
				if ag.State == "running" || ag.State == "exited" {
					active = age(a.now(), ag.Activity)
				}
				st, bold := agentStyle(ag)
				status := dash(ag.Status)
				var notes []string
				if ag.Alert != "" {
					notes = append(notes, ag.Alert)
				}
				if burning[ag.Name] {
					notes = append(notes, "burning")
				}
				if ag.State == "remote" && approving[ag.Name] { // D140
					notes = append(notes, "approve plan")
					bold = true
				}
				withNotes := func(notes []string) string {
					if len(notes) == 0 {
						return status
					}
					return status + " (" + strings.Join(notes, ", ") + ")"
				}
				var moved *movedNote
				for _, word := range []string{"fallback", "switched"} {
					if strings.HasSuffix(ag.Runtime, " ("+word+")") {
						moved = &movedNote{cell: withNotes(append(slices.Clone(notes), word)), extra: len(notes) > 0}
					}
				}
				status = withNotes(notes)
				out = append(out, row{key: ag.Name, style: st, bold: bold, data: ag, moved: moved, meter: meters[ag.Name], gauge: gauges[ag.Name], cells: []string{
					ag.Name, dash(ag.Persona), state, status, dash(ag.Task), dash(ag.Runtime), dash(ag.Model),
					strconv.Itoa(ag.Unread), meter, tokens, cost, active,
					restarts(ag), startedAge(a, ag)}})
			}
			return out
		},
		bindings: []binding{
			{hint{"enter", "Pane"}, func(a *App, _ *tableView, r row) tea.Cmd { return a.openPane(r.key) }},
			{hint{"a", "Attach"}, func(a *App, _ *tableView, r row) tea.Cmd { return a.attach(r.key) }},
			{hint{"p", "Prompt"}, func(a *App, _ *tableView, r row) tea.Cmd {
				agent := r.key
				a.startPrompt(prompt{label: "prompt " + agent + ">", run: func(text string) tea.Cmd {
					return act("sent to "+agent, func() error { return a.b.Prompt(agent, text) })
				}})
				return nil
			}},
			{hint{"m", "Mail"}, func(a *App, v *tableView, r row) tea.Cmd {
				a.openForm(composeForm(strings.Join(v.targets(r), ","), ""))
				return nil
			}},
			{hint{"r", "Restart"}, func(a *App, v *tableView, r row) tea.Cmd {
				a.askBulk(v, r, "Restart", "restarted", a.b.Restart)
				return nil
			}},
			{hint{"ctrl+d", "Kill"}, func(a *App, v *tableView, r row) tea.Cmd {
				a.askBulk(v, r, "Kill", "killed", a.b.Kill)
				return nil
			}},
			{hint{"s", "Start"}, func(a *App, v *tableView, r row) tea.Cmd { // D148: the other half of Kill; a attaches
				a.askBulk(v, r, "Start", "started", a.b.Start)
				return nil
			}},
			{hint{"space", "Mark"}, nil},
			{hint{"h", "Harness"}, func(a *App, _ *tableView, r row) tea.Cmd { a.harnessPrompt(r.data.(AgentRow)); return nil }},
			{hint{"H", "Save harness"}, func(a *App, _ *tableView, r row) tea.Cmd { // D139
				ag := r.data.(AgentRow)
				if !strings.Contains(ag.Runtime, "(switched)") {
					a.flashError(ag.Name + " isn't switched: its harness is already aw.toml's")
					return nil
				}
				a.ask("Save "+ag.Name+"'s harness ("+strings.TrimSuffix(ag.Runtime, " (switched)")+") to aw.toml as its own?",
					func() error { _, err := a.b.SaveHarness(ag.Name); return err }, "saved "+ag.Name+"'s harness to aw.toml")
				return nil
			}},
			{hint{"e", "Edit aw.toml"}, func(a *App, _ *tableView, _ row) tea.Cmd { return a.edit("config", "", "aw.toml") }},
			{hint{"d", "Describe"}, func(a *App, _ *tableView, r row) tea.Cmd { return a.push(newDescribe("agent", r.key)) }},
			{hint{"t", "Tasks"}, func(a *App, _ *tableView, r row) tea.Cmd {
				return a.push(newTable(tasksRes, r.key, "")) // D115: by name, not a text match
			}},
		},
		sorts: []sortKey{
			{"N", "name", 0, byCell(0)},
			{"S", "status", 3, byCell(3)},
			{"U", "unread", 7, func(x, y row) bool { return x.data.(AgentRow).Unread < y.data.(AgentRow).Unread }},
			{"B", "burn rate", 8, func(x, y row) bool { return x.data.(AgentRow).Rate < y.data.(AgentRow).Rate }},
			{"T", "tokens", 9, func(x, y row) bool { return x.data.(AgentRow).Tokens < y.data.(AgentRow).Tokens }},
			{"A", "last active", 11, func(x, y row) bool { return x.data.(AgentRow).Activity.Before(y.data.(AgentRow).Activity) }},
		},
	}
	tasksRes = &resource{
		name: "Tasks", crumb: "tasks",
		cols:     []string{"ID", "TITLE", "STATE", "OWNER", "REVIEWER", "BRANCH", "AGE", "TOKENS"},
		wide:     1,
		optional: []int{7},
		scope:    filterScope(false),
		empty:    func(agent string) string { return agent + " has no tasks (esc goes back)" },
		rows: func(a *App, agent string) []row {
			var out []row
			tokens := a.taskTokens()
			for _, t := range a.snap.Tasks {
				if agent != "" && t.Owner != agent && t.Reviewer != agent { // D115: the agent's own and its reviews
					continue
				}
				used := pending
				if a.turnsIn {
					used = usage.Human(tokens[t.ID])
				}
				out = append(out, row{key: t.ID, style: taskStyle(t.State), data: t, cells: []string{
					t.ID, t.Title, t.State, dash(t.Owner), dash(t.Reviewer), dash(t.Branch), age(a.now(), t.Created),
					used}})
			}
			return out
		},
		bindings: []binding{
			{hint{"enter", "Open"}, describeTask},
			{hint{"o", "Owner pane"}, func(a *App, _ *tableView, r row) tea.Cmd {
				t := a.taskByID(r.key)
				if t == nil || t.Owner == "" {
					a.flashError(r.key + " has no owner")
					return nil
				}
				return a.push(newPane(t.Owner))
			}},
			{hint{"d", "Describe"}, describeTask},
			{hint{"a", "Assign"}, func(a *App, _ *tableView, r row) tea.Cmd {
				id := r.key
				a.startPrompt(prompt{label: "assign " + id + " to>", run: func(text string) tea.Cmd {
					f := strings.Fields(text)
					if len(f) > 2 {
						a.flashError("usage: <owner> [reviewer]")
						return nil
					}
					owner, reviewer := f[0], ""
					if len(f) == 2 {
						reviewer = f[1]
					}
					return act("assigned "+id+" to "+owner, func() error { return a.b.Assign(id, owner, reviewer) })
				}})
				return nil
			}},
			{hint{"b", "Block/Unblock"}, func(a *App, _ *tableView, r row) tea.Cmd {
				id := r.key
				if t := a.taskByID(id); t != nil && t.State == task.Blocked {
					return act("unblocked "+id, func() error { return a.b.Unblock(id) }) // reversible: no question (D37)
				}
				a.startPrompt(prompt{label: "block " + id + " because>", allowEmpty: true, run: func(text string) tea.Cmd {
					return act("blocked "+id, func() error { return a.b.Block(id, strings.TrimSpace(text)) })
				}})
				return nil
			}},
			{hint{"D", "Diff"}, func(a *App, _ *tableView, r row) tea.Cmd { return a.push(newDiff(r.key)) }},
			{hint{"m", "Mail"}, func(a *App, _ *tableView, r row) tea.Cmd {
				owner := ""
				if t := a.taskByID(r.key); t != nil {
					owner = t.Owner
				}
				a.openForm(composeForm(owner, r.key))
				return nil
			}},
		},
		sorts: []sortKey{
			{"S", "state", 2, byCell(2)},
			{"O", "owner", 3, byCell(3)},
			{"A", "age", 6, func(x, y row) bool { return x.data.(*task.Task).Created.Before(y.data.(*task.Task).Created) }},
		},
	}
	mailRes = &resource{
		name: "Mail", crumb: "mail",
		noTurns: true, note: olderNote, noteInfo: true, noRow: map[string]bool{"o": true},
		cols: []string{"MAILBOX", "FROM", "SUBJECT", "KIND", "TASK", "FLAGS", "AGE"},
		wide: 2,
		scope: func(a *App, v *tableView, _ int, who string) bool {
			v.scope = who // "" = every mailbox
			return true
		},
		rows: func(a *App, scope string) []row {
			ms := make([]MailRow, 0, len(a.snap.Mail))
			for _, m := range a.snap.Mail {
				if scope == "" || m.Box == scope {
					ms = append(ms, m)
				}
			}
			sort.SliceStable(ms, func(i, j int) bool {
				if !ms[i].Date.Equal(ms[j].Date) {
					return ms[i].Date.After(ms[j].Date)
				}
				return ms[i].Box+ms[i].ID < ms[j].Box+ms[j].ID
			})
			var out []row
			for _, m := range ms {
				flags := ""
				if !m.Seen {
					flags += "N"
				}
				if m.Flagged {
					flags += "F"
				}
				out = append(out, row{key: m.Box + "/" + m.ID, bold: mailBold(m), data: m, cells: []string{
					m.Box, m.From, m.Subject, dash(m.Kind), dash(m.Task), dash(flags), age(a.now(), m.Date)}})
			}
			return out
		},
		bindings: []binding{
			{hint{"enter", "Read"}, func(a *App, _ *tableView, r row) tea.Cmd {
				m := r.data.(MailRow)
				return a.push(newMessage(m.Box, m.ID))
			}},
			{hint{"d", "Describe"}, func(a *App, _ *tableView, r row) tea.Cmd {
				return a.push(newDescribe("mail", r.key))
			}},
			{hint{"R", "Reply"}, func(a *App, _ *tableView, r row) tea.Cmd { return a.reply(r.data.(MailRow)) }},
			{hint{"m", "Mail"}, func(a *App, _ *tableView, r row) tea.Cmd { a.openForm(composeForm("", "")); return nil }},
			{hint{"t", "Thread"}, func(a *App, _ *tableView, r row) tea.Cmd {
				m := r.data.(MailRow)
				return a.push(newThread(m.Box, m.ID))
			}},
			{hint{"u", "Read/Unread"}, func(a *App, _ *tableView, r row) tea.Cmd {
				m := r.data.(MailRow)
				done := "marked " + r.key + " read"
				if m.Seen {
					done = "marked " + r.key + " unread"
				}
				return act(done, func() error { return a.b.SetSeen(m.Box, m.ID, !m.Seen) })
			}},
			{hint{"F", "Flag"}, func(a *App, _ *tableView, r row) tea.Cmd {
				m := r.data.(MailRow)
				done := "flagged " + r.key
				if m.Flagged {
					done = "unflagged " + r.key
				}
				return act(done, func() error { return a.b.SetFlagged(m.Box, m.ID, !m.Flagged) })
			}},
			{hint{"ctrl+d", "Delete"}, func(a *App, _ *tableView, r row) tea.Cmd {
				m := r.data.(MailRow)
				// Moves it to trash/ (D41); No is the default, as for kill (D23).
				a.ask("Delete "+r.key+"?", func() error { return a.b.Delete(m.Box, m.ID) }, "deleted "+r.key)
				return nil
			}},
			olderBinding,
		},
		sorts: []sortKey{
			{"M", "mailbox", 0, byCell(0)},
			{"S", "subject", 2, byCell(2)},
			{"A", "age", 6, func(x, y row) bool { return x.data.(MailRow).Date.Before(y.data.(MailRow).Date) }},
		},
	}
	threadsRes = &resource{
		name: "Threads", crumb: "threads",
		noTurns: true, note: olderNote, noteInfo: true, noRow: map[string]bool{"o": true},
		cols: []string{"SUBJECT", "PARTICIPANTS", "MSGS", "LAST", "AGE"},
		wide: 0,
		rows: threadRows,
		bindings: []binding{
			{hint{"enter", "Thread"}, func(a *App, _ *tableView, r row) tea.Cmd { return a.push(newThread("", r.key)) }},
			olderBinding,
		},
	}
	logRes = &resource{
		name: "Log", crumb: "log",
		noTurns: true, note: olderNote, noteInfo: true, noRow: map[string]bool{"o": true},
		cols: []string{"TIME", "FROM", "TO", "SUBJECT", "KIND"},
		wide: 3,
		tail: true,
		rows: logRows,
		bindings: []binding{
			{hint{"enter", "Read"}, func(a *App, _ *tableView, r row) tea.Cmd {
				m := r.data.(MailRow)
				return a.push(newMessage(m.Box, m.ID))
			}},
			{hint{"t", "Thread"}, func(a *App, _ *tableView, r row) tea.Cmd {
				return a.push(newThread("", r.data.(MailRow).ID))
			}},
			olderBinding,
		},
	}
}

func describeTask(a *App, _ *tableView, r row) tea.Cmd {
	return a.push(newDescribe("task", r.key))
}

// ing is a verb's -ing form for the in-progress line: Kill → Killing, Restart → Restarting.
func ing(verb string) string {
	if strings.HasSuffix(verb, "e") {
		return verb[:len(verb)-1] + "ing"
	}
	return verb + "ing"
}
