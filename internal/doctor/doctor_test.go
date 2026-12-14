package doctor

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"agent-watch/internal/procs"
)

const sock = "aw-proj-abc123"

func base(t *testing.T) Input {
	root := t.TempDir()
	return Input{Socket: sock, LiveServer: 300, Root: root, Home: filepath.Join(root, ".aw"), Self: 999}
}

func server(pid int, start time.Time) procs.Proc {
	return procs.Proc{PID: pid, PPID: 1, Args: []string{"tmux", "-L", sock, "start-server", ";", "new-session"}, Start: start}
}

// agentIn is an agent process inside server srv.
func agentIn(pid, srv int, name, home string) procs.Proc {
	return procs.Proc{PID: pid, PPID: srv, Args: []string{"pi", "--name", name},
		Env: map[string]string{"AW_AGENT": name, "AW_HOME": home, "TMUX": "/tmp/tmux-1000/" + sock + "," + strconv.Itoa(srv) + ",0"}}
}

func watcherIn(pid, srv int, home string) procs.Proc {
	return procs.Proc{PID: pid, PPID: srv, Args: []string{"/home/u/.local/bin/aw", "watch"},
		Env: map[string]string{"AW_HOME": home, "TMUX": "/tmp/tmux-1000/" + sock + "," + strconv.Itoa(srv) + ",8"}}
}

func kinds(fs []Finding) string {
	var k []string
	for _, f := range fs {
		k = append(k, f.Kind)
	}
	return strings.Join(k, ",")
}

// D1: servers on this socket other than the live one, with sessions inside, are orphans.
func TestDoctorOrphans(t *testing.T) {
	in := base(t)
	dec5 := time.Date(2026, 12, 5, 21, 11, 0, 0, time.Local)
	in.Procs = []procs.Proc{
		server(100, dec5), agentIn(101, 100, "builder-1", in.Home), agentIn(102, 100, "architect", in.Home),
		server(300, dec5.Add(time.Hour)), agentIn(301, 300, "architect", in.Home), // live
		{PID: 400, PPID: 1, Args: []string{"tmux", "-L", "aw-other-ffffff", "new-session"}},                                                   // another project
		{PID: 401, PPID: 400, Args: []string{"pi"}, Env: map[string]string{"AW_AGENT": "qa", "TMUX": "/tmp/tmux-1000/aw-other-ffffff,100,0"}}, // names pid 100, on another socket
		{PID: 500, PPID: 77, Args: []string{"tmux", "-L", sock, "attach-session", "-t", "=aw-qa"}},                                            // a client
		{PID: 600, PPID: 1, Args: []string{"tmux", "-L", sock, "list-sessions"}},                                                              // transient, nothing inside
		{PID: 700, PPID: 1, Args: []string{"postgres"}}, agentIn(701, 700, "qa", in.Home),                                                     // pid reuse: $TMUX names a non-tmux pid
	}
	fs := Check(in)
	if kinds(fs) != OrphanServer {
		t.Fatalf("kinds = %q, want one %s: %+v", kinds(fs), OrphanServer, fs)
	}
	f := fs[0]
	if len(f.PIDs) != 1 || f.PIDs[0] != 100 {
		t.Errorf("PIDs = %v, want [100]", f.PIDs)
	}
	for _, s := range []string{"100", "architect, builder-1", "2026-12-05 21:11", sock} {
		if !strings.Contains(f.Text, s) {
			t.Errorf("text %q lacks %q", f.Text, s)
		}
	}
	if strings.Contains(f.Text, "qa") {
		t.Errorf("text %q counts another socket's qa in server 100", f.Text)
	}

	in.LiveServer = 0 // the socket is gone: every server with a team is an orphan
	if fs := Check(in); len(fs) != 1 || len(fs[0].PIDs) != 2 {
		t.Errorf("no live server: findings = %+v, want one naming 100 and 300", fs)
	}
}

// D2: more than one aw watch for this AW_HOME is one finding naming each and its server.
func TestDoctorWatchers(t *testing.T) {
	in := base(t)
	in.Procs = []procs.Proc{server(300, time.Time{}), watcherIn(310, 300, in.Home), watcherIn(410, 400, "/other/.aw")}
	if fs := Check(in); len(fs) != 0 {
		t.Fatalf("one watcher: findings = %+v", fs)
	}
	in.Procs = append(in.Procs, server(100, time.Time{}), watcherIn(110, 100, in.Home))
	fs := Check(in)
	if kinds(fs) != OrphanServer+","+Watchers {
		t.Fatalf("kinds = %q", kinds(fs))
	}
	w := fs[1].Text
	for _, s := range []string{"2 aw watch", "110 (server 100, orphaned)", "310 (server 300, live)"} {
		if !strings.Contains(w, s) {
			t.Errorf("text %q lacks %q", w, s)
		}
	}
	if strings.Contains(w, "410") {
		t.Errorf("text %q names another project's watcher", w)
	}
	// Ours, but run by hand inside another project's server whose pid matches our orphan's.
	in.Procs = append(in.Procs, procs.Proc{PID: 510, Args: []string{"aw", "watch"},
		Env: map[string]string{"AW_HOME": in.Home, "TMUX": "/tmp/tmux-1000/aw-other-ffffff,100,0"}})
	if w := Check(in)[1].Text; !strings.Contains(w, "510 (outside this project's tmux)") {
		t.Errorf("text %q: 510 should be outside this project's tmux", w)
	}
}

// D3: this project's aw processes with a deleted binary, by AW_HOME or cwd; not another project's.
func TestDoctorStale(t *testing.T) {
	in := base(t)
	in.Procs = []procs.Proc{
		{PID: 700, Args: []string{"aw", "tui"}, Cwd: in.Root, ExeGone: true},
		{PID: 701, Args: []string{"/home/u/.local/bin/aw", "watch"}, Cwd: "/", ExeGone: true, Env: map[string]string{"AW_HOME": in.Home}},
		{PID: 702, Args: []string{"aw", "tui"}, Cwd: in.Root}, // current binary
		{PID: 703, Args: []string{"aw", "tui"}, Cwd: "/elsewhere", ExeGone: true},
		{PID: 704, Args: []string{"pi"}, Cwd: in.Root, ExeGone: true}, // not aw
		{PID: 999, Args: []string{"aw", "tui"}, Cwd: filepath.Join(in.Root, "sub"), ExeGone: true},
		{PID: 705, Args: []string{"aw", "run", "--", "go", "test"}, Cwd: in.Root, ExeGone: true}, // D184: ends by itself
		{PID: 706, Args: []string{"aw"}, Cwd: in.Root, ExeGone: true},                            // the TUI
	}
	fs := Check(in)
	if kinds(fs) != StaleBinary {
		t.Fatalf("kinds = %q: %+v", kinds(fs), fs)
	}
	txt := fs[0].Text
	for _, s := range []string{"700 (aw tui)", "701 (aw watch)", "999 (aw tui, this process)", "706 (aw)"} {
		if !strings.Contains(txt, s) {
			t.Errorf("text %q lacks %q", txt, s)
		}
	}
	for _, s := range []string{"702", "703", "704", "705"} {
		if strings.Contains(txt, s) {
			t.Errorf("text %q names %s", txt, s)
		}
	}
}

// D4: Fix sends SIGTERM to orphans only, and repairs the state file.
func TestDoctorFix(t *testing.T) {
	in := base(t)
	in.StateFile = filepath.Join(in.Home, "state", "watcher.json")
	if err := os.MkdirAll(filepath.Dir(in.StateFile), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(in.StateFile, []byte("{\"agents\":{}}\n}"), 0o644); err != nil {
		t.Fatal(err)
	}
	in.Procs = []procs.Proc{server(100, time.Time{}), agentIn(101, 100, "qa", in.Home),
		server(300, time.Time{}), agentIn(301, 300, "qa", in.Home)}
	fs := Check(in)
	if kinds(fs) != OrphanServer+","+State {
		t.Fatalf("kinds = %q: %+v", kinds(fs), fs)
	}
	var sent []int
	lines, err := Fix(in, fs, func(pid int, sig syscall.Signal) error {
		if sig != syscall.SIGTERM {
			t.Errorf("signal %v, want SIGTERM", sig)
		}
		sent = append(sent, pid)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(sent) != 1 || sent[0] != 100 {
		t.Errorf("signalled %v, want [100]", sent)
	}
	if j := strings.Join(lines, "\n"); !strings.Contains(j, "stopped orphaned tmux server 100") || !strings.Contains(j, "repaired") {
		t.Errorf("lines = %q", j)
	}
	// Belt and braces: a finding that names the live server still never signals it.
	sent = nil
	if _, err := Fix(in, []Finding{{Kind: OrphanServer, PIDs: []int{in.LiveServer}}}, func(pid int, _ syscall.Signal) error {
		sent = append(sent, pid)
		return nil
	}); err != nil || len(sent) != 0 {
		t.Errorf("Fix on the live server signalled %v (%v)", sent, err)
	}
	in.Procs = in.Procs[2:]
	if fs := Check(in); len(fs) != 0 {
		t.Errorf("after fix: findings = %+v", fs)
	}
}
