package tmux

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"os/exec"
	"strings"
	"testing"
	"time"
)

// recorder is a fake Runner that records calls and returns canned output.
type recorder struct {
	calls [][]string
	out   string
	err   error
}

func (r *recorder) Run(args ...string) (string, error) {
	r.calls = append(r.calls, args)
	return r.out, r.err
}

func fake() (*Client, *recorder) {
	r := &recorder{}
	return &Client{Socket: "aw-test", R: r}, r
}

// T1
func TestNewSessionArgs(t *testing.T) {
	c, r := fake()
	err := c.NewSession("aw-qa", "/work", map[string]string{"B": "2", "A": "1"}, "claude --model x")
	if err != nil {
		t.Fatal(err)
	}
	got := strings.Join(r.calls[0], " ")
	want := "-L aw-test start-server ; set-option -s extended-keys on ; set-option -s extended-keys-format csi-u ; " +
		"new-session -d -s aw-qa -c /work -x 200 -y 50 -e A=1 -e B=2 claude --model x ; set-option -w -t aw-qa remain-on-exit on"
	if got != want {
		t.Fatalf("args:\n got %q\nwant %q", got, want)
	}
}

// T2
func TestSendTextIsLiteral(t *testing.T) {
	c, r := fake()
	if err := c.SendText("aw-qa", "C-c ; -t x"); err != nil {
		t.Fatal(err)
	}
	if len(r.calls) != 2 {
		t.Fatalf("want 2 calls, got %v", r.calls)
	}
	if got := strings.Join(r.calls[0], "|"); got != "-L|aw-test|send-keys|-t|aw-qa|-l|--|C-c ; -t x" {
		t.Fatalf("literal call: %s", got)
	}
	if got := strings.Join(r.calls[1], "|"); got != "-L|aw-test|send-keys|-t|aw-qa|Enter" {
		t.Fatalf("enter call: %s", got)
	}
}

// T3
func TestListSessionsParses(t *testing.T) {
	c, r := fake()
	r.out = "aw-qa\t0\t\t1764800000\t4242\t0\naw-dev\t1\t3\t1764800100\t4243\t2\n"
	ss, err := c.ListSessions()
	if err != nil {
		t.Fatal(err)
	}
	if len(ss) != 2 || ss[0].Name != "aw-qa" || ss[0].Dead || ss[0].PID != 4242 || ss[0].Attached || !ss[1].Attached ||
		!ss[0].Activity.Equal(time.Unix(1764800000, 0)) || !ss[1].Dead || ss[1].ExitStatus != 3 {
		t.Fatalf("parsed: %+v", ss)
	}
}

// T3b
func TestListSessionsNoServer(t *testing.T) {
	for _, msg := range []string{"no server running on /tmp/tmux-1000/aw-test", "error connecting to /tmp/tmux-1000/aw-test (No such file or directory)"} {
		c, r := fake()
		r.err = errors.New(msg)
		ss, err := c.ListSessions()
		if err != nil || len(ss) != 0 {
			t.Fatalf("%q: want empty list, got %v %v", msg, ss, err)
		}
	}
	c, r := fake()
	r.err = errors.New("unknown option -Q")
	if _, err := c.ListSessions(); err == nil || !strings.Contains(err.Error(), "unknown option") {
		t.Fatalf("other errors must propagate, got %v", err)
	}
}

// T7
func TestRejectsBadSessionNames(t *testing.T) {
	c, r := fake()
	for _, bad := range []string{"aw-../x", "foo", "aw-", "aw-a b"} {
		if err := c.NewSession(bad, "/", nil, "bash"); err == nil || !strings.Contains(err.Error(), "session") {
			t.Errorf("NewSession(%q): want session-name error, got %v", bad, err)
		}
		if err := c.SendText(bad, "x"); err == nil {
			t.Errorf("SendText(%q) should fail", bad)
		}
	}
	if len(r.calls) != 0 {
		t.Fatalf("tmux must not be called for bad names: %v", r.calls)
	}
	r.calls = nil
	if SessionName("qa") != "aw-qa" {
		t.Fatal("SessionName")
	}
	// W13: the watcher's session is allowed but is not an agent.
	if err := c.NewSession(WatcherSession, "/", nil, "aw watch"); err != nil {
		t.Fatalf("watcher session: %v", err)
	}
	if AgentName(WatcherSession) != "" {
		t.Fatal("aw-watcher must not be treated as an agent")
	}
}

// --- integration (real tmux) ---

func realClient(t *testing.T) *Client {
	t.Helper()
	if testing.Short() {
		t.Skip("integration test (-short)")
	}
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip("tmux not installed")
	}
	t.Parallel()
	b := make([]byte, 4)
	rand.Read(b)
	c := New("aw-test-" + hex.EncodeToString(b))
	t.Cleanup(func() { exec.Command("tmux", "-L", c.Socket, "kill-server").Run() })
	return c
}

func eventually(t *testing.T, what string, f func() bool) {
	t.Helper()
	for i := 0; i < 50; i++ {
		if f() {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

// T4
func TestIntegrationEnvAndCapture(t *testing.T) {
	c := realClient(t)
	if err := c.NewSession("aw-qa", t.TempDir(), map[string]string{"AW_AGENT": "qa-from-env"}, "bash --norc --noprofile"); err != nil {
		t.Fatal(err)
	}
	if err := c.SendText("aw-qa", "echo agent=$AW_AGENT"); err != nil {
		t.Fatal(err)
	}
	eventually(t, "echo output", func() bool {
		out, _ := c.Capture("aw-qa", 50, false)
		return strings.Contains(out, "agent=qa-from-env")
	})
}

// T4b: pi wants csi-u extended keys. The private server sets them before the agent's program
// starts, whatever ~/.tmux.conf says, so the program sees them from its first line.
func TestIntegrationExtendedKeysCSIu(t *testing.T) {
	c := realClient(t)
	cmd := `sh -c 'echo "keys=$(tmux show -sv extended-keys) fmt=$(tmux show -sv extended-keys-format)"; sleep 30'`
	if err := c.NewSession("aw-pi", t.TempDir(), nil, cmd); err != nil {
		t.Fatal(err)
	}
	eventually(t, "extended-keys report", func() bool {
		out, _ := c.Capture("aw-pi", 50, false)
		return strings.Contains(out, "keys=")
	})
	out, _ := c.Capture("aw-pi", 50, false)
	if !strings.Contains(out, "keys=on fmt=csi-u") {
		t.Fatalf("program saw:\n%s", out)
	}
}

// T5
func TestIntegrationDeadPane(t *testing.T) {
	c := realClient(t)
	if err := c.NewSession("aw-dead", t.TempDir(), nil, "sh -c 'sleep 0.2; exit 3'"); err != nil {
		t.Fatal(err)
	}
	eventually(t, "dead pane", func() bool {
		ss, _ := c.ListSessions()
		return len(ss) == 1 && ss[0].Dead && ss[0].ExitStatus == 3
	})
}

// T6
func TestIntegrationKill(t *testing.T) {
	c := realClient(t)
	if err := c.NewSession("aw-k", t.TempDir(), nil, "sleep 30"); err != nil {
		t.Fatal(err)
	}
	if !c.HasSession("aw-k") {
		t.Fatal("session should exist")
	}
	if err := c.Kill("aw-k"); err != nil {
		t.Fatal(err)
	}
	if c.HasSession("aw-k") {
		t.Fatal("session should be gone")
	}
}

// D124: C-q detaches the agent's client, not the TUI's. The TUI runs in the watcher session on
// the same server and runs the attach nested, as aw attach does (env -u TMUX). An outer client
// on a second server stands in for the user's terminal: typing C-q into it reaches the watcher
// session's client first.
func TestIntegrationDetachKey(t *testing.T) {
	c := realClient(t)
	outer := New(c.Socket + "-outer")
	t.Cleanup(func() { exec.Command("tmux", "-L", outer.Socket, "kill-server").Run() })
	if err := c.NewSession("aw-qa", t.TempDir(), nil, "sleep 60"); err != nil {
		t.Fatal(err)
	}
	if err := c.NewSession(WatcherSession, t.TempDir(), nil, "bash --norc --noprofile"); err != nil {
		t.Fatal(err)
	}
	if err := outer.NewSession("aw-outer", t.TempDir(), nil, "env -u TMUX tmux -L "+c.Socket+" attach -t ="+WatcherSession); err != nil {
		t.Fatal(err)
	}
	clients := func() []string {
		out, _ := exec.Command("tmux", "-L", c.Socket, "list-clients", "-F", "#{client_session}").Output()
		return strings.Fields(string(out))
	}
	eventually(t, "the watcher's client", func() bool { return len(clients()) == 1 })

	var quoted []string
	for _, a := range AttachArgs(c.Socket, "qa") {
		quoted = append(quoted, "'"+a+"'")
	}
	if err := c.SendText(WatcherSession, "env -u TMUX tmux "+strings.Join(quoted, " ")); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the nested attach", func() bool { return len(clients()) == 2 })
	eventually(t, "the status hint", func() bool {
		out, _ := outer.Capture("aw-outer", 50, false)
		return strings.Contains(out, DetachKey+": back to aw")
	})

	if _, err := outer.run("send-keys", "-t", "aw-outer:", DetachKey); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the agent's client to detach", func() bool { return len(clients()) == 1 })
	if got := clients(); got[0] != WatcherSession {
		t.Fatalf("still attached: %v (the TUI's client should stay)", got)
	}
}
