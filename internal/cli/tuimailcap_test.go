package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"agent-watch/internal/ui"
)

// D218: the snapshot has the newest [settings] mail_list_cap of each mailbox and says how many
// are older; counts of unread mail still take all of it, and OlderMail lists more.
func TestTUIBackendMailCap(t *testing.T) {
	t.Parallel()
	e := initialised(t)
	cfg := filepath.Join(e.root, ".aw", "aw.toml")
	raw, err := os.ReadFile(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cfg, []byte(strings.Replace(string(raw), "[settings]\n", "[settings]\nmail_list_cap = 2\n", 1)), 0o644); err != nil {
		t.Fatal(err)
	}
	for i := range 5 {
		e.run("", "mail", "send", "reviewer", "-s", fmt.Sprintf("r%d", i), "-m", "x")
	}
	e.run("", "mail", "send", "qa", "-s", "q0", "-m", "x")
	b := e.backend("")
	check := func(when string, s ui.Snapshot, want string, older ui.OlderMail) {
		t.Helper()
		var got []string
		for _, m := range mailIn(t, s, "reviewer") {
			got = append(got, m.Subject)
		}
		if strings.Join(got, ",") != want || s.MailOlder["reviewer"] != older {
			t.Fatalf("%s: %v, older %+v", when, got, s.MailOlder)
		}
		if n := agentRow(t, s, "reviewer").Unread; n != 5 {
			t.Fatalf("%s: %d unread, want all 5", when, n)
		}
		for _, r := range s.Nudges {
			if r.Agent == "reviewer" && r.Queued+r.Told != 5 {
				t.Fatalf("%s: nudges %+v", when, r)
			}
		}
	}
	s := load(t, b)
	check("first", s, "r3,r4", ui.OlderMail{N: 3, Unread: 3})
	if _, ok := s.MailOlder["qa"]; ok || len(mailIn(t, s, "qa")) != 1 {
		t.Fatalf("a small mailbox: %+v", s.MailOlder)
	}
	if err := b.OlderMail("qa"); err != nil { // another mailbox's
		t.Fatal(err)
	}
	check("qa's", load(t, b), "r3,r4", ui.OlderMail{N: 3, Unread: 3})
	if err := b.OlderMail("reviewer"); err != nil {
		t.Fatal(err)
	}
	check("more", load(t, b), "r1,r2,r3,r4", ui.OlderMail{N: 1, Unread: 1})
	if err := b.OlderMail(""); err != nil { // every mailbox
		t.Fatal(err)
	}
	check("all", load(t, b), "r0,r1,r2,r3,r4", ui.OlderMail{})
	if err := b.Switch(b.p.Home); err != nil {
		t.Fatal(err)
	}
	check("after a switch", load(t, b), "r3,r4", ui.OlderMail{N: 3, Unread: 3})
}
