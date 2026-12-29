package remote

import (
	"strings"
	"testing"
	"time"

	"agent-watch/internal/coxswain"
	"agent-watch/internal/task"
)

// T-38 (D244): what AfterUnblock says aw does next is what the next passes do.
func TestAfterUnblock(t *testing.T) {
	loop := func(phase string, f func(*coxswain.Loop)) func(string) []coxswain.Loop {
		return func(id string) []coxswain.Loop {
			l := active("cox-builder-1-"+strings.ToLower(id)+"-1", "cox-builder-1", id, phase)
			if f != nil {
				f(&l)
			}
			return []coxswain.Loop{l}
		}
	}
	did := func(r Result) string {
		switch {
		case len(r.Dispatched) > 0:
			return "dispatched"
		case len(r.Resumed) > 0:
			return "resumed"
		case len(r.Redelivered) > 0:
			return "redelivered"
		case len(r.Moved) > 0:
			return "moved " + strings.Fields(r.Moved[0])[1]
		}
		return ""
	}
	none := func(string) []coxswain.Loop { return nil }
	for _, c := range []struct {
		name      string
		loops     func(id string) []coxswain.Loop
		started   bool // aw dispatched its first round, whose manifest it keeps
		want, did string
	}{
		{"assigned", none, false, "aw starts a Loop for it", "dispatched"},
		{"failed", loop("Failed", nil), true, "aw starts a new round", "dispatched"},
		{"gone", none, true, "aw starts a new round", "dispatched"},
		{"paused", loop("Paused", nil), true, "aw resumes its Loop", "resumed"},
		{"delivery failed", loop("Succeeded", func(l *coxswain.Loop) { l.DeliveryFailed = true }), true, "aw runs its delivery again", "redelivered"},
		{"delivered", loop("Succeeded", func(l *coxswain.Loop) { l.Delivered, l.Branch = true, "aw/x" }), true, "aw asks for its review", "moved review-request"},
		{"running", loop("Implementing", nil), true, "", ""},
		{"waits for approval", loop("AwaitingApproval", nil), true, "", ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := setup(t, true)
			k := f.task("Work", "", "cox-builder-1")
			if c.started {
				if r := f.d.Pass(nil); len(r.Dispatched) != 1 {
					t.Fatalf("first round: %+v", r)
				}
			}
			if _, err := f.d.Tasks.Block(task.Human, k.ID, "stuck"); err != nil {
				t.Fatal(err)
			}
			f.push("aw/x") // what a delivered Loop has pushed
			loops := c.loops(k.ID)
			k = f.state(k.ID)
			if got := f.d.AfterUnblock(k, k.BlockedFrom, loops); got != c.want {
				t.Fatalf("AfterUnblock %q, want %q", got, c.want)
			}
			if _, err := f.d.Tasks.Unblock(task.Human, k.ID); err != nil {
				t.Fatal(err)
			}
			r := f.d.Pass(loops)
			if did(r) == "" {
				f.clk = f.clk.Add(time.Minute)
				r = f.d.Pass(loops) // a missing Loop is gone after two passes
			}
			if did(r) != c.did {
				t.Fatalf("aw did %q, want %q: %+v", did(r), c.did, r)
			}
		})
	}
}

// T-38 (D244): changes requested, with rounds left and without, and tasks of nobody's Loops.
func TestAfterUnblockRounds(t *testing.T) {
	f := setup(t, true)
	k := f.task("Work", "", "cox-builder-1")
	done := func(n int) (ls []coxswain.Loop) {
		for i := 1; i <= n; i++ {
			ls = append(ls, active("cox-builder-1-t-1-"+string(rune('0'+i)), "cox-builder-1", k.ID, "Succeeded"))
		}
		return ls
	}
	most := f.d.Config.Coxswain.MaxRounds
	if got := f.d.AfterUnblock(k, task.ChangesRequested, done(most)); got != "aw starts a new round" {
		t.Errorf("rounds left: %q", got)
	}
	if got := f.d.AfterUnblock(k, task.ChangesRequested, done(most+1)); !strings.Contains(got, "blocks it again") {
		t.Errorf("no rounds left: %q", got)
	}
	busy := append(done(1), active("cox-builder-1-t-1-2", "cox-builder-1", k.ID, "Implementing"))
	if got := f.d.AfterUnblock(k, task.ChangesRequested, busy); got != "" {
		t.Errorf("its Loop still runs: %q", got)
	}
	// The newest round counts, wherever it is in the list.
	failed, paused := active("cox-builder-1-t-1-1", "cox-builder-1", k.ID, "Failed"), active("cox-builder-1-t-1-2", "cox-builder-1", k.ID, "Paused")
	for _, ls := range [][]coxswain.Loop{{failed, paused}, {paused, failed}} {
		if got := f.d.AfterUnblock(k, task.InProgress, ls); got != "aw resumes its Loop" {
			t.Errorf("two rounds: %q", got)
		}
	}
	if got := f.d.AfterUnblock(k, task.InQA, nil); got != "" {
		t.Errorf("in QA: %q", got)
	}
	k.Owner = "reviewer" // local
	if got := f.d.AfterUnblock(k, task.Assigned, nil); got != "" {
		t.Errorf("a local owner: %q", got)
	}
	k.Owner = "gone"
	if got := f.d.AfterUnblock(k, task.Assigned, nil); got != "" {
		t.Errorf("no such owner: %q", got)
	}
}

// T-38 (D186, D244): a task whose review Loops failed is reviewed again.
func TestAfterUnblockReview(t *testing.T) {
	f := reviewFx(t, "cox-reviewer")
	k := f.state("T-1")
	if got := f.d.AfterUnblock(k, task.InReview, nil); got != "" {
		t.Errorf("no branch: %q", got)
	}
	k.Branch = "loop/x"
	if got := f.d.AfterUnblock(k, task.InReview, nil); got != "aw reviews it again in a Loop" {
		t.Errorf("%q", got)
	}
	f.d.Config.Coxswain.ReviewLoops = false
	if got := f.d.AfterUnblock(k, task.InReview, nil); got != "" {
		t.Errorf("a person reviews it: %q", got)
	}
	if got := f.d.AfterUnblock(k, task.InProgress, nil); got != "aw starts a Loop from its branch" { // D137
		t.Errorf("carried over: %q", got)
	}
}
