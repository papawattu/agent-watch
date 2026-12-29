package doctor

import (
	"testing"
	"time"

	"agent-watch/internal/procs"
	"agent-watch/internal/tmux"
)

// D247: a lost server with only the human's shell in it isn't an orphan to stop; one with agents is,
// and so is another project's team that was started from a terminal.
func TestDoctorTerminal(t *testing.T) {
	in := base(t)
	sh := func(of string) procs.Proc {
		p := agentIn(101, 100, "", "")
		p.Env[tmux.TerminalEnv] = of
		return p
	}
	in.Procs = []procs.Proc{server(100, time.Time{}), sh(sock)}
	if fs := Check(in); len(fs) != 0 {
		t.Fatalf("only a shell: %+v", fs)
	}
	in.Procs = []procs.Proc{server(100, time.Time{}), sh("aw-other-ffffff")}
	if fs := Check(in); kinds(fs) != OrphanServer {
		t.Fatalf("a team started from another project's terminal: %+v", fs)
	}
	in.Procs = []procs.Proc{server(100, time.Time{}), sh(sock), agentIn(102, 100, "qa", in.Home)}
	if fs := Check(in); kinds(fs) != OrphanServer {
		t.Fatalf("a shell beside an agent: %+v", fs)
	}
}
