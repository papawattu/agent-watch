package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// got is who has mail of kind in their inbox, sorted and joined with commas.
func (e *env) got(kind string) string {
	e.t.Helper()
	fs, err := filepath.Glob(filepath.Join(e.root, ".aw", "mail", "*", "*", "*"))
	if err != nil {
		e.t.Fatal(err)
	}
	var who []string
	for _, f := range fs {
		if d := filepath.Base(filepath.Dir(f)); d != "new" && d != "cur" {
			continue
		}
		raw, err := os.ReadFile(f)
		if err != nil {
			e.t.Fatal(err)
		}
		head, _, _ := strings.Cut(string(raw), "\n\n")
		if strings.Contains(head+"\n", "X-Aw-Kind: "+kind+"\n") {
			who = append(who, filepath.Base(filepath.Dir(filepath.Dir(f))))
		}
	}
	slices.Sort(who)
	return strings.Join(who, ",")
}

func (e *env) team(toml string) {
	e.t.Helper()
	if err := os.WriteFile(filepath.Join(e.root, ".aw", "aw.toml"), []byte(toml), 0o644); err != nil {
		e.t.Fatal(err)
	}
}

// moved is a T-1 of builder's that the kinds before have moved, each sent by the human.
func (e *env) moved(builder string, before ...string) {
	e.t.Helper()
	e.run("", "task", "new", "-s", "Feature")
	e.run("", "task", "assign", "T-1", builder, "--reviewer", "reviewer")
	for _, k := range before {
		e.run("", "mail", "send", "human", "-s", k, "--kind", k, "--task", "T-1", "-m", "x")
	}
	if err := os.RemoveAll(filepath.Join(e.root, ".aw", "mail")); err != nil {
		e.t.Fatal(err)
	}
}

var (
	inReview = []string{"review-request"}
	approved = append(slices.Clone(inReview), "approved")
	inQA     = append(slices.Clone(approved), "merged")
	passed   = append(slices.Clone(inQA), "qa-passed")
)

// D232: each kind that moves a task, sent by whoever sends it in the full team: with no address,
// and with half the team named in to and cc.
func TestRouteFullTeam(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		kind, by, want, state string
		before                []string
	}{
		{"approved", "reviewer", "devops", "approved", inReview},
		{"changes-requested", "reviewer", "builder-1", "changes-requested", inReview},
		{"changes-requested", "devops", "builder-1", "changes-requested", approved},
		{"merged", "devops", "qa", "in-qa", approved},
		{"qa-passed", "qa", "product-owner", "qa-passed", inQA},
		{"qa-failed", "qa", "orchestrator", "qa-failed", inQA},
		{"accepted", "product-owner", "", "accepted", passed},
		{"rejected", "product-owner", "orchestrator", "rejected", passed},
		{"blocked", "builder-1", "orchestrator", "blocked", nil},
	} {
		t.Run(tc.kind+" by "+tc.by, func(t *testing.T) {
			t.Parallel()
			told := tc.want
			if told == "" {
				told = "nobody"
			}
			e := initialised(t)
			e.moved("builder-1", tc.before...)
			out := e.run(tc.by, "mail", "send", "-s", "s", "--kind", tc.kind, "--task", "T-1", "-m", "x")
			if got := e.got(tc.kind); got != tc.want || !strings.Contains(out, " to "+told) || strings.Contains(out, "not to") {
				t.Errorf("no address: went to %q, want %q; output %s", got, tc.want, out)
			}
			if s := taskState(t, e, "T-1"); s != tc.state {
				t.Errorf("state %s", s)
			}

			e = initialised(t)
			e.moved("builder-1", tc.before...)
			out = e.run(tc.by, "mail", "send", "architect,builder-2", "--cc", "@team", "-s", "s", "--kind", tc.kind, "--task", "T-1", "-m", "x")
			if got := e.got(tc.kind); got != tc.want {
				t.Errorf("extra to and cc: went to %q, want %q", got, tc.want)
			}
			if !strings.Contains(out, " to "+told+" (not to architect, builder-2, ") || !strings.Contains(out, "aw mails "+tc.kind+" only to whoever acts next") {
				t.Errorf("the sender isn't told: %s", out)
			}
			if s := taskState(t, e, "T-1"); s != tc.state {
				t.Errorf("state with extras %s", s)
			}
		})
	}
}

// D232: with nobody on the team to act, the human hears; the managers don't in their place.
func TestRouteNoHolder(t *testing.T) {
	t.Parallel()
	const small = "[team]\norchestrator = 1\nbuilder = 1\nreviewer = 1\n"
	for _, tc := range []struct {
		kind, by string
		before   []string
	}{{"approved", "reviewer", inReview}} {
		e := initialised(t)
		e.team(small)
		e.moved("builder", tc.before...)
		e.run(tc.by, "mail", "send", "orchestrator", "-s", "s", "--kind", tc.kind, "--task", "T-1", "-m", "x")
		if got := e.got(tc.kind); got != "human" {
			t.Errorf("%s went to %q", tc.kind, got)
		}
	}
	e := initialised(t)
	e.team("[team]\norchestrator = 1\nbuilder = 1\nreviewer = 1\ndevops = 1\n")
	e.moved("builder", approved...)
	e.run("devops", "mail", "send", "orchestrator", "-s", "s", "--kind", "merged", "--task", "T-1", "-m", "x")
	if got := e.got("merged"); got != "human" {
		t.Errorf("merged with no qa went to %q", got)
	}
	e = initialised(t)
	e.team("[team]\nbuilder = 1\nreviewer = 1\n")
	e.moved("builder")
	e.run("builder", "mail", "send", "-s", "s", "--kind", "blocked", "--task", "T-1", "-m", "x")
	if got := e.got("blocked"); got != "human" {
		t.Errorf("blocked with no manager went to %q", got)
	}
	// An owner that left the team can't act either.
	e = initialised(t)
	e.moved("builder-2", inReview...)
	e.team("[team]\norchestrator = 1\nbuilder = 1\nreviewer = 1\n")
	e.run("reviewer", "mail", "send", "-s", "s", "--kind", "changes-requested", "--task", "T-1", "-m", "x")
	if got := e.got("changes-requested"); got != "human" {
		t.Errorf("changes for an owner that is gone went to %q", got)
	}
}

// D232: nobody is mailed what they sent themselves, and the move is still made.
func TestRouteSenderActsNext(t *testing.T) {
	t.Parallel()
	e := initialised(t)
	e.moved("builder-1")
	out := e.run("orchestrator", "mail", "send", "-s", "s", "--kind", "blocked", "--task", "T-1", "-m", "x")
	if got := e.got("blocked"); got != "" || !strings.Contains(out, "to nobody") || !strings.Contains(out, "blocked is recorded on T-1") {
		t.Errorf("went to %q; output %s", got, out)
	}
	if s := taskState(t, e, "T-1"); s != "blocked" {
		t.Errorf("state %s", s)
	}
}

// D232: copies to the human stay, and the human's own mail reaches everyone they name as well as
// whoever acts next.
func TestRouteHuman(t *testing.T) {
	t.Parallel()
	for _, args := range [][]string{{"human,architect"}, {"architect", "--cc", "human"}, {"--cc", "human"}} {
		e := initialised(t)
		e.moved("builder-1", inReview...)
		e.run("reviewer", append(append([]string{"mail", "send"}, args...), "-s", "s", "--kind", "approved", "--task", "T-1", "-m", "x")...)
		if got := e.got("approved"); got != "devops,human" {
			t.Errorf("%q: went to %q", args, got)
		}
	}
	e := initialised(t)
	e.moved("builder-1", passed...)
	e.run("product-owner", "mail", "send", "human", "-s", "s", "--kind", "accepted", "--task", "T-1", "-m", "x")
	if got := e.got("accepted"); got != "human" {
		t.Errorf("accepted to the human went to %q", got)
	}
	e = initialised(t)
	e.moved("builder-1", inReview...)
	e.run("", "mail", "send", "architect", "--cc", "builder-1", "-s", "s", "--kind", "approved", "--task", "T-1", "-m", "x")
	if got := e.got("approved"); got != "architect,builder-1,devops" {
		t.Errorf("the human's approval went to %q", got)
	}
}

// D232: a reply is routed like a new message, and what doesn't move a task goes where it's sent.
func TestRouteOnlyMoves(t *testing.T) {
	t.Parallel()
	e := initialised(t)
	e.moved("builder-1")
	e.run("builder-1", "mail", "send", "reviewer", "--cc", "orchestrator", "-s", "rr", "--kind", "review-request", "--task", "T-1", "-m", "x")
	if got := e.got("review-request"); got != "orchestrator,reviewer" {
		t.Errorf("review-request went to %q", got)
	}
	out := e.run("reviewer", "mail", "reply", "latest", "--kind", "approved", "-m", "LGTM")
	if got := e.got("approved"); got != "devops" || !strings.Contains(out, "to devops (not to builder-1:") {
		t.Errorf("the reply went to %q; output %s", got, out)
	}
	e.run("reviewer", "mail", "send", "builder-1", "-s", "s", "--kind", "status", "--task", "T-1", "-m", "x")
	if got := e.got("status"); got != "builder-1" {
		t.Errorf("status went to %q", got)
	}
	e.fails("reviewer", "say who to mail", "mail", "send", "-s", "s", "--kind", "status", "--task", "T-1", "-m", "x")
	e.fails("reviewer", "say who to mail", "mail", "send", "-s", "s", "--kind", "approved", "-m", "x")
	e.fails("reviewer", "T-9", "mail", "send", "-s", "s", "--kind", "approved", "--task", "T-9", "-m", "x")
	// Refused by the task's rules: nobody gets it.
	e.fails("builder-1", "merge capability", "mail", "send", "-s", "s", "--kind", "merged", "--task", "T-1", "-m", "x")
	if got := e.got("merged"); got != "" {
		t.Errorf("a refused merged went to %q", got)
	}
}

// D232: a remote builder gets what its next round takes in. Its approved task is merged by aw's
// rules when nobody holds merge, so then nobody is told to merge it.
func TestRouteRemoteBuilder(t *testing.T) {
	t.Parallel()
	team := func(rules, devops bool) string {
		s := "[team]\norchestrator = 1\nreviewer = 1\n"
		if devops {
			s += "devops = 1\n"
		}
		s += "[[agent]]\nname = \"cox-1\"\npersona = \"builder\"\nruntime = \"coxswain\"\n" +
			"[coxswain]\ncontext = \"kc\"\nnamespaces = [\"samples\"]\nrepo = \"http://gitea/x.git\"\ngit_remote = \"cox\"\n"
		if rules {
			s += "[auto]\nmerge = \"rules\"\n"
		}
		return s
	}
	for _, tc := range []struct {
		name, kind, want string
		rules, devops    bool
	}{
		{"changes", "changes-requested", "cox-1", true, false},
		{"merged by rules", "approved", "", true, false},
		{"rules, merge holder", "approved", "devops", true, true},
		{"no rules, no holder", "approved", "human", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := initialised(t)
			e.team(team(tc.rules, tc.devops))
			e.moved("cox-1", inReview...)
			e.run("reviewer", "mail", "send", "cox-1", "-s", "s", "--kind", tc.kind, "--task", "T-1", "-m", "x")
			if got := e.got(tc.kind); got != tc.want {
				t.Errorf("went to %q, want %q", got, tc.want)
			}
			if s := taskState(t, e, "T-1"); s != tc.kind {
				t.Errorf("state %s", s)
			}
		})
	}
}

// D232: aw's rules merge only a remote builder's task, so a local one's needs somebody.
func TestRouteLocalBuilderWithRules(t *testing.T) {
	t.Parallel()
	e := initialised(t)
	e.team("[team]\norchestrator = 1\nbuilder = 1\nreviewer = 1\n[auto]\nmerge = \"rules\"\n")
	e.moved("builder", inReview...)
	e.run("reviewer", "mail", "send", "-s", "s", "--kind", "approved", "--task", "T-1", "-m", "x")
	if got := e.got("approved"); got != "human" {
		t.Errorf("went to %q", got)
	}
}

// D232: aw task list --changed is how a manager follows what it gets no mail about.
func TestTaskListChanged(t *testing.T) {
	t.Parallel()
	e := initialised(t)
	e.moved("builder-1", inReview...)
	e.run("orchestrator", "task", "new", "-s", "Own") // T-2
	changed := func(as string, more ...string) string {
		return e.run(as, append([]string{"task", "list", "--changed"}, more...)...)
	}
	if out := changed("orchestrator"); !strings.Contains(out, "T-1") || !strings.Contains(out, "in-review by human") || strings.Contains(out, "assigned by") ||
		!strings.Contains(out, "T-2") {
		t.Fatalf("the first time, every open task and its last event:\n%s", out)
	}
	if out := changed("orchestrator"); !strings.Contains(out, "nothing changed") {
		t.Fatalf("again:\n%s", out)
	}
	e.run("reviewer", "mail", "send", "-s", "s", "--kind", "approved", "--task", "T-1", "-m", "x")
	e.run("devops", "mail", "send", "-s", "s", "--kind", "merged", "--task", "T-1", "-m", "x")
	e.run("orchestrator", "task", "assign", "T-2", "builder-2") // its own doing
	if out := changed("orchestrator", "--state", "assigned"); !strings.Contains(out, "nothing changed") {
		t.Fatalf("own changes, filtered:\n%s", out)
	}
	if out := changed("orchestrator"); !strings.Contains(out, "approved by reviewer; in-qa by devops") || strings.Contains(out, "T-2") {
		t.Fatalf("what others did since:\n%s", out)
	}
	if out := changed("builder-1"); !strings.Contains(out, "T-1") {
		t.Fatalf("each agent has its own memory:\n%s", out)
	}
	e.run("", "task", "close", "T-1", "-m", "not needed")
	var rows []changedRow
	if err := json.Unmarshal([]byte(changed("orchestrator", "--json")), &rows); err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].ID != "T-1" || rows[0].State != "closed" || len(rows[0].Events) != 1 || rows[0].Events[0].By != "human" {
		t.Fatalf("a task that ended: %+v", rows)
	}
	if out := changed("orchestrator", "--json"); strings.TrimSpace(out) != "[]" {
		t.Fatalf("nothing, as JSON: %s", out)
	}
	if err := os.WriteFile(filepath.Join(e.root, ".aw", "state", "task-seen", "orchestrator.json"), []byte("{"), 0o644); err != nil {
		t.Fatal(err)
	}
	if out := changed("orchestrator"); !strings.Contains(out, "T-2") || strings.Contains(out, "T-1") {
		t.Fatalf("a damaged memory starts over:\n%s", out)
	}
}
