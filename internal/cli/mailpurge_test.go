package cli

import (
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// purgeEnv gives qa seven unread messages and one read one, at 100h, 3h and 30m old, about the
// finished task T-1, the open task T-2, or no task (D169).
func purgeEnv(t *testing.T) *env {
	e := initialised(t)
	e.run("", "task", "new", "-s", "Finished")
	e.run("", "task", "new", "-s", "Still open")
	t0 := e.clk
	send := func(from, task, subject string) {
		args := []string{"mail", "send", "qa", "-s", subject, "-m", "x"}
		if task != "" {
			args = append(args, "--task", task)
		}
		e.run(from, args...)
	}
	send("devops", "T-1", "old merged")    // finished task (and old)
	send("devops", "", "old chatter")      // older than 72h
	send("", "T-1", "old human word")      // human, but older than 72h
	send("devops", "T-1", "already read")  // read below
	e.run("qa", "mail", "read", "latest")  //
	e.clk = t0.Add(97 * time.Hour)         //
	send("", "T-1", "human word")          // human: finished task alone keeps it
	send("devops", "T-1", "recent merged") // finished task
	send("devops", "T-2", "open work")     // kept
	e.clk = t0.Add(99*time.Hour + 30*time.Minute)
	send("devops", "T-1", "in flight") // younger than 1h: kept
	e.run("", "task", "close", "T-1", "-m", "done")
	e.clk = t0.Add(100 * time.Hour)
	return e
}

func unreadIn(e *env, box string) int {
	return countFiles(filepath.Join(e.root, ".aw", "mail", box, "new"))
}

func TestMailPurgeCriteria(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name  string
		flags []string
		want  string
	}{
		{"both, by default", nil, "qa: 4 marked read (2 finished task, 2 older than 72h), 3 left unread\n"},
		{"keep-finished", []string{"--keep-finished"}, "qa: 3 marked read (3 older than 72h), 4 left unread\n"},
		{"older-than 0", []string{"--older-than", "0"}, "qa: 2 marked read (2 finished task), 5 left unread\n"},
		{"neither", []string{"--older-than", "0", "--keep-finished"}, "qa: 0 marked read, 7 left unread\n"},
		{"days", []string{"--older-than", "4d", "--keep-finished"}, "qa: 3 marked read (3 older than 4d), 4 left unread\n"},
		{"more days", []string{"--older-than", "5d", "--keep-finished"}, "qa: 0 marked read, 7 left unread\n"},
		{"the 1h floor", []string{"--older-than", "1m", "--keep-finished"}, "qa: 6 marked read (6 older than 1m), 1 left unread\n"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			e := purgeEnv(t)
			out := e.run("qa", append([]string{"mail", "purge"}, c.flags...)...)
			if out != c.want {
				t.Fatalf("got %q, want %q", out, c.want)
			}
			if n := unreadIn(e, "qa"); !strings.Contains(c.want, ", "+strconv.Itoa(n)+" left unread") {
				t.Fatalf("%d left in new/", n)
			}
		})
	}
}

// Human mail stays under the finished-task rule but goes by age; the in-flight one stays.
func TestMailPurgeKeepsHumanAndInFlight(t *testing.T) {
	t.Parallel()
	e := purgeEnv(t)
	e.run("qa", "mail", "purge")
	inbox := e.run("qa", "mail", "inbox", "--unread")
	for _, s := range []string{"human word", "open work", "in flight"} {
		if !strings.Contains(inbox, s) {
			t.Errorf("%q purged:\n%s", s, inbox)
		}
	}
	for _, s := range []string{"old merged", "old chatter", "old human word", "recent merged"} {
		if strings.Contains(inbox, s) {
			t.Errorf("%q kept:\n%s", s, inbox)
		}
	}
	// Marked read, not deleted.
	if all := e.run("qa", "mail", "inbox"); !strings.Contains(all, "old merged") {
		t.Fatalf("history lost:\n%s", all)
	}
}

func TestMailPurgeDryRun(t *testing.T) {
	t.Parallel()
	e := purgeEnv(t)
	out := e.run("qa", "mail", "purge", "--dry-run")
	if !strings.HasPrefix(out, "qa: 4 would be marked read (2 finished task, 2 older than 72h), 3 left unread\n") {
		t.Fatalf("summary:\n%s", out)
	}
	for _, s := range []string{
		"  devops  4d  old merged      finished task T-1\n",
		"  devops  4d  old chatter     older than 72h\n",
		"  human   4d  old human word  older than 72h\n",
		"  devops  2h  recent merged   finished task T-1\n",
	} {
		if !strings.Contains(out, s) {
			t.Errorf("missing %q:\n%s", s, out)
		}
	}
	if strings.Contains(out, "human word  f") || strings.Contains(out, "in flight") || strings.Contains(out, "open work") {
		t.Errorf("kept message listed:\n%s", out)
	}
	if n := unreadIn(e, "qa"); n != 7 {
		t.Fatalf("dry run changed new/: %d left", n)
	}
}

func TestMailPurgeScopes(t *testing.T) {
	t.Parallel()
	e := purgeEnv(t)
	// Old mail for the human and builder-2.
	e.clk = e.clk.Add(-100 * time.Hour)
	e.run("devops", "mail", "send", "human", "-s", "status", "-m", "x")
	e.run("devops", "mail", "send", "builder-2", "-s", "fyi", "-m", "x")
	e.clk = e.clk.Add(100 * time.Hour)

	// An agent purges only its own.
	e.fails("qa", "own mailbox", "mail", "purge", "builder-2")
	e.fails("qa", "own mailbox", "mail", "purge", "--all")
	if n := unreadIn(e, "builder-2"); n != 1 {
		t.Fatalf("builder-2 touched: %d", n)
	}
	e.fails("", "nobody", "mail", "purge", "nobody")
	e.fails("", "--all", "mail", "purge", "qa", "--all")

	// The human, by default: the human inbox.
	if out := e.run("", "mail", "purge", "--dry-run"); !strings.HasPrefix(out, "human: 1 would be marked read (1 older than 72h), 0 left unread\n") ||
		!strings.Contains(out, "status") || strings.Contains(out, "qa") {
		t.Fatalf("human default:\n%s", out)
	}
	if out := e.run("", "mail", "purge"); out != "human: 1 marked read (1 older than 72h), 0 left unread\n" {
		t.Fatalf("human default: %q", out)
	}

	// Named agents, with a total.
	want := "qa: 4 marked read (2 finished task, 2 older than 72h), 3 left unread\n" +
		"builder-2: 1 marked read (1 older than 72h), 0 left unread\n" +
		"total: 5 marked read (2 finished task, 3 older than 72h), 3 left unread\n"
	if out := e.run("", "mail", "purge", "qa", "builder-2"); out != want {
		t.Fatalf("named:\ngot  %q\nwant %q", out, want)
	}
}

func TestMailPurgeAll(t *testing.T) {
	t.Parallel()
	e := purgeEnv(t)
	e.clk = e.clk.Add(-100 * time.Hour)
	e.run("devops", "mail", "send", "human", "-s", "status", "-m", "x")
	e.clk = e.clk.Add(100 * time.Hour)
	out := e.run("", "mail", "purge", "--all")
	for _, s := range []string{
		"architect: 0 marked read, 0 left unread\n",
		"qa: 4 marked read (2 finished task, 2 older than 72h), 3 left unread\n",
		"human: 1 marked read (1 older than 72h), 0 left unread\n",
		"total: 5 marked read (2 finished task, 3 older than 72h), 3 left unread\n",
	} {
		if !strings.Contains(out, s) {
			t.Errorf("missing %q:\n%s", s, out)
		}
	}
	if !strings.HasSuffix(out, "total: 5 marked read (2 finished task, 3 older than 72h), 3 left unread\n") {
		t.Errorf("total not last:\n%s", out)
	}
	if unreadIn(e, "qa") != 3 || unreadIn(e, "human") != 0 {
		t.Fatalf("--all didn't purge qa and human")
	}
}

func TestMailPurgeBadAge(t *testing.T) {
	t.Parallel()
	e := initialised(t)
	e.fails("", "older-than", "mail", "purge", "--older-than", "banana")
	e.fails("", "older-than", "mail", "purge", "--older-than", "-1h")
	e.fails("", "older-than", "mail", "purge", "--older-than", "xd")
}

func TestParseAge(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]time.Duration{"72h": 72 * time.Hour, "7d": 7 * 24 * time.Hour, "0": 0, "1.5d": 36 * time.Hour, "90m": 90 * time.Minute} {
		if got, err := parseAge(in); err != nil || got != want {
			t.Errorf("%s: got %v, %v; want %v", in, got, err, want)
		}
	}
}
