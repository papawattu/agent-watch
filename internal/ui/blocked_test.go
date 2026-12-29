package ui

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"agent-watch/internal/task"
)

// blockedH has T-2 blocked by builder-2 two hours ago, from in-review, under the cursor of :tasks.
func blockedH(t *testing.T, w, h int, change func(*fake, *task.Task)) *harness {
	t.Helper()
	f := fixture()
	k := f.snap.Tasks[1]
	k.State, k.BlockedFrom = task.Blocked, task.InReview
	k.History = []task.Event{{At: t0.Add(-3 * time.Hour), By: "orchestrator", To: task.InReview},
		{At: t0.Add(-2 * time.Hour), By: "builder-2", From: task.InReview, To: task.Blocked, Note: "blocked: needs the API key"}}
	if change != nil {
		change(f, k)
	}
	hs := newWith(t, f, w, h)
	hs.cmd("t")
	hs.keys("j")
	return hs
}

// boxOf is the dialog as drawn: its lines, trimmed of what is around them.
func (h *harness) boxOf() []string {
	h.t.Helper()
	var out []string
	in := false
	for _, l := range strings.Split(h.view(), "\n") {
		l = strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(l, "│"), "│"))
		if strings.HasPrefix(l, "┌─ Blocked ") {
			in = true
		}
		if in {
			out = append(out, l)
		}
		if in && strings.HasPrefix(l, "└") {
			return out
		}
	}
	h.t.Fatalf("no whole dialog:\n%s", h.view())
	return nil
}

func (h *harness) framed() {
	h.t.Helper()
	ls := strings.Split(h.view(), "\n")
	if len(ls) != h.h {
		h.t.Fatalf("%d lines, want %d:\n%s", len(ls), h.h, h.view())
	}
	for _, l := range ls {
		if ansi.StringWidth(l) > h.w {
			h.t.Fatalf("wider than %d: %q", h.w, l)
		}
	}
}

func TestBlockedDialog(t *testing.T) {
	for _, w := range []int{80, 160} {
		t.Run(fmt.Sprint(w), func(t *testing.T) {
			h := blockedH(t, w, 24, nil)
			h.keys("b")
			h.framed()
			box := strings.Join(h.boxOf(), "\n")
			for _, want := range []string{"T-2  Signup", "Blocked by builder-2, 2h ago", "needs the API key",
				"> 1 Unblock", "goes back to in-review", "  2 Answer and unblock", "adds your text and tells builder-2",
				"  3 Give to someone else", "stays blocked; the new owner is mailed", "  4 Say what it waits for", "stays blocked; no more nudges about it",
				"  5 Close", "ends it for good; asks for a reason first", "<enter> or <1-5> Do it   <esc> Cancel"} {
				if !strings.Contains(box, want) {
					t.Errorf("missing %q:\n%s", want, box)
				}
			}
			for _, bad := range []string{"Waits for", "Reason ", "blocked:"} {
				if strings.Contains(box, bad) {
					t.Errorf("has %q:\n%s", bad, box)
				}
			}
			h.none("from-blocked")
			golden(t, fmt.Sprintf("blocked-%d", w), h.view())
		})
	}
}

func TestBlockedDialogSays(t *testing.T) {
	for _, c := range []struct {
		name   string
		change func(*fake, *task.Task)
		want   []string
		lacks  []string
	}{
		{"what it waits for", func(_ *fake, k *task.Task) {
			k.History = append(k.History, task.Event{At: t0, By: "orchestrator", From: task.Blocked, To: task.Blocked, Note: "waiting: the next\nrelease"})
		}, []string{"Waits for the next release", "Blocked by builder-2, 2h ago", "needs the API key"}, nil},
		{"bugs resolved (D188)", func(f *fake, k *task.Task) {
			k.BlockedFrom, k.Bugs = task.QAFailed, []string{"T-1"}
			f.snap.Tasks[0].State = task.InQA
		}, []string{"its bugs are resolved: goes to in-qa"}, []string{"back to"}},
		{"bug open", func(_ *fake, k *task.Task) { k.BlockedFrom, k.Bugs = task.QAFailed, []string{"T-1"} },
			[]string{"goes back to qa-failed"}, nil},
		{"bug unknown", func(_ *fake, k *task.Task) { k.BlockedFrom, k.Bugs = task.QAFailed, []string{"T-77"} },
			[]string{"goes back to qa-failed"}, nil},
		{"remote, next known", func(f *fake, k *task.Task) {
			f.snap.Agents[1].State = "remote"
			f.snap.AfterUnblock = map[string]string{"T-2": "aw resumes its Loop"}
		}, []string{"goes back to in-review; aw resumes its Loop", "adds your text, for its next Loop"}, []string{"tells"}},
		{"another task's next", func(f *fake, k *task.Task) { f.snap.AfterUnblock = map[string]string{"T-1": "aw resumes its Loop"} },
			nil, []string{"aw resumes"}},
		{"no owner", func(_ *fake, k *task.Task) { k.Owner = "" }, []string{"adds your text"}, []string{"tells"}},
		{"no reason", func(_ *fake, k *task.Task) { k.History[1].Note = "blocked" }, []string{"(no reason given)"}, nil},
		{"no history", func(_ *fake, k *task.Task) { k.History = nil }, []string{"(no reason given)"}, []string{"Blocked by"}},
		{"the mail's text", func(f *fake, k *task.Task) {
			f.texts["reason T-2"] = "Loop 3 failed.\n\n\tUnblocking runs\x1b[2J a new round.\n"
		},
			[]string{"│ Loop 3 failed.", "│ Unblocking runs a new round."}, []string{"needs the API key", "\x1b"}},
		{"the mail can't be read", func(f *fake, k *task.Task) { f.texts["reason T-2"], f.reasonErr = "half", errors.New("no") },
			[]string{"needs the API key"}, []string{"half"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			h := blockedH(t, 100, 30, c.change)
			h.keys("b")
			h.framed()
			box := strings.Join(h.boxOf(), "\n")
			for _, w := range c.want {
				if !strings.Contains(box, w) {
					t.Errorf("missing %q:\n%s", w, box)
				}
			}
			for _, w := range c.lacks {
				if strings.Contains(box, w) {
					t.Errorf("has %q:\n%s", w, box)
				}
			}
		})
	}
}

// Every size keeps the frame, the options and the keys; the reason can be read to its end.
func TestBlockedDialogLongReason(t *testing.T) {
	var words []string
	for i := range 200 {
		words = append(words, fmt.Sprintf("word%03d", i))
	}
	long := strings.Join(words[:100], " ") + "\n\n" + strings.Join(words[100:], "\n") + "\n" + strings.Repeat("x", 300)
	for _, w := range []int{60, 80, 160} {
		for _, ht := range []int{16, 24, 40} {
			t.Run(fmt.Sprintf("%dx%d", w, ht), func(t *testing.T) {
				h := blockedH(t, w, ht, func(f *fake, k *task.Task) {
					k.Title = strings.Repeat("long title ", 10)
					f.texts["reason T-2"] = long
				})
				h.keys("b")
				seen := ""
				for range 300 {
					h.framed()
					box := strings.Join(h.boxOf(), "\n")
					for _, o := range []string{"> 1 Unblock", "2 Answer", "3 Give", "4 Say", "5 Close", "<esc> Cancel"} {
						if !strings.Contains(box, o) {
							t.Fatalf("missing %q:\n%s", o, box)
						}
					}
					if seen += box; strings.Contains(box, strings.Repeat("x", 300%(min(w-4, 100)-4))) && strings.Contains(seen, "word199") {
						break
					}
					h.key(tea.KeyPgDown)
				}
				for _, x := range words {
					if !strings.Contains(seen, x) {
						t.Fatalf("%s can't be read", x)
					}
				}
				for range 3 { // past the end
					h.key(tea.KeyPgDown)
					h.framed()
				}
				if box := strings.Join(h.boxOf(), "\n"); !strings.Contains(box, "xxx") {
					t.Fatalf("scrolled past the end:\n%s", box)
				}
				for range 300 {
					h.key(tea.KeyPgUp)
				}
				if box := strings.Join(h.boxOf(), "\n"); !strings.Contains(box, "word000") {
					t.Fatalf("not back at the start:\n%s", box)
				}
				h.key(tea.KeyEnter)
				h.last("from-blocked unblock T-2")
			})
		}
	}
}

// With a wait as well, 16 lines still have every option and the keys.
func TestBlockedDialogLowWait(t *testing.T) {
	h := blockedH(t, 80, 16, func(_ *fake, k *task.Task) {
		k.History = append(k.History, task.Event{At: t0, By: "human", From: task.Blocked, To: task.Blocked, Note: "waiting: a release"})
	})
	h.keys("b")
	h.framed()
	if box := strings.Join(h.boxOf(), "\n"); !strings.Contains(box, "5 Close") || !strings.Contains(box, "<esc> Cancel") || !strings.Contains(box, "needs the API key") {
		t.Fatalf("cut:\n%s", box)
	}
}

func TestBlockedDialogOptions(t *testing.T) {
	open := func(t *testing.T) *harness { h := blockedH(t, 100, 30, nil); h.keys("b"); return h }
	want := func(h *harness, call string) {
		h.t.Helper()
		if got := h.last("from-blocked"); got != "from-blocked "+call || h.f.count("from-blocked") != 1 || h.a.mode != normal {
			h.t.Fatalf("mode %v, calls %q, want %q once", h.a.mode, h.f.calls, call)
		}
	}
	t.Run("unblock", func(t *testing.T) {
		for _, keys := range []func(*harness){
			func(h *harness) { h.key(tea.KeyEnter) },
			func(h *harness) { h.keys("1") },
			func(h *harness) { h.key(tea.KeyDown); h.key(tea.KeyUp); h.key(tea.KeyEnter) },
			func(h *harness) { h.keys("jjjjj"); h.key(tea.KeyEnter) }, // around
		} {
			h := open(t)
			keys(h)
			want(h, "unblock T-2 events=2")
			h.has("T-2 done: unblock")
			h.none("describe") // enter was the dialog's
		}
	})
	t.Run("answer", func(t *testing.T) {
		h := open(t)
		h.key(tea.KeyDown)
		h.key(tea.KeyEnter)
		h.has("Answer T-2", "<ctrl-s> Add and unblock")
		h.key(tea.KeyCtrlS)
		h.none("from-blocked")
		h.has("the answer is empty")
		h.keys("use key 7")
		h.f.actErr = errors.New("T-2: it changed meanwhile")
		h.key(tea.KeyCtrlS)
		h.has("it changed meanwhile", "use key 7") // the text isn't lost
		h.f.actErr, h.f.calls = nil, nil
		h.key(tea.KeyCtrlS)
		want(h, "answer T-2 events=2 use key 7")
	})
	t.Run("reassign", func(t *testing.T) {
		h := open(t)
		h.keys("3")
		h.has("give T-2 to (owner [reviewer])>")
		h.keys("builder-1 reviewer")
		h.key(tea.KeyEnter)
		want(h, "reassign T-2 events=2  builder-1 reviewer")
	})
	t.Run("wait", func(t *testing.T) {
		h := open(t)
		h.keys("4")
		h.has("T-2 waits for>")
		h.keys("T-1 merged")
		h.key(tea.KeyEnter)
		want(h, "wait T-2 events=2 T-1 merged")
	})
	t.Run("close", func(t *testing.T) {
		h := open(t)
		h.keys("k") // around, to the last
		h.key(tea.KeyEnter)
		h.has("close T-2 because>")
		h.keys("not needed")
		h.key(tea.KeyEnter)
		h.none("from-blocked")
		h.has("Close T-2 for good?")
		h.keys("y")
		want(h, "close T-2 events=2 not needed")
		h.has("closed T-2")

		h = open(t)
		h.keys("5")
		h.keys("x")
		h.key(tea.KeyEnter)
		h.key(tea.KeyEnter) // No is the default
		h.none("from-blocked")
	})
	t.Run("esc", func(t *testing.T) {
		for _, keys := range []string{"", "j", "2", "3", "4", "5"} {
			h := open(t)
			h.keys(keys)
			h.key(tea.KeyEsc)
			h.none("from-blocked")
			h.lacks("Blocked by", "because>", "waits for>", "Add and unblock")
			if h.a.mode != normal {
				t.Fatalf("%q, esc: mode %v", keys, h.a.mode)
			}
		}
	})
	t.Run("other keys", func(t *testing.T) {
		h := open(t)
		h.keys("06b?:q")
		h.none("from-blocked")
		h.has("Blocked by builder-2")
	})
	t.Run("the board refuses", func(t *testing.T) {
		h := open(t)
		h.f.actErr = errors.New("T-2: the task is not blocked (it is in-review)")
		h.key(tea.KeyEnter)
		h.has("the task is not blocked (it is in-review)")
		want(h, "unblock T-2 events=2")
	})
	t.Run("changed while open", func(t *testing.T) { // what the human saw goes along, not what is there now
		h := open(t)
		k := *h.f.snap.Tasks[1]
		k.History = append(k.History[:2:2], task.Event{At: t0, By: "human", From: task.Blocked, To: task.InReview, Note: "unblock"})
		k.State = task.InReview
		h.f.snap.Tasks = []*task.Task{h.f.snap.Tasks[0], &k}
		h.send(tickMsg{})
		h.key(tea.KeyEnter)
		want(h, "unblock T-2 events=2")
	})
}

// b on the task's own page, whose hints and text follow the task.
func TestBlockedDialogOnPage(t *testing.T) {
	for _, key := range []tea.KeyMsg{{Type: tea.KeyEnter}, {Type: tea.KeyRunes, Runes: []rune("d")}} {
		h := blockedH(t, 100, 30, nil)
		h.f.texts["describe task T-2"] = "State: blocked"
		h.send(key)
		h.has("Describe(task/T-2)", "<b>", "Unblock", "State: blocked")
		h.keys("b")
		h.has("Blocked by builder-2, 2h ago", "> 1 Unblock")
		h.key(tea.KeyEsc)
		h.has("Describe(task/T-2)")
		h.none("from-blocked")

		h.f.texts["describe task T-2"] = "State: in-review"
		k := *h.f.snap.Tasks[1]
		k.History = append(k.History[:2:2], task.Event{At: t0, By: "human", From: task.Blocked, To: task.InReview, Note: "unblock"})
		k.State = task.InReview
		h.f.snap.Tasks = []*task.Task{h.f.snap.Tasks[0], &k}
		n := h.f.count("describe")
		h.keys("b")
		h.key(tea.KeyEnter)
		h.last("from-blocked unblock T-2 events=2")
		h.has("Describe(task/T-2)", "State: in-review")
		h.lacks("<b>")
		h.send(tickMsg{})
		if got := h.f.count("describe"); got != n+1 {
			t.Fatalf("read %d times more, want once, when it changed", got-n)
		}
		h.keys("b")
		h.lacks("Blocked by", "because>")
	}
}
