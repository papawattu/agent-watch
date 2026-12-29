// Package procs lists processes from /proc, keeping only what aw's doctor needs (D132).
package procs

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

// EnvKeys are the only environment variables List keeps.
var EnvKeys = []string{"AW_HOME", "AW_AGENT", "AW_TERMINAL", "TMUX"}

// Proc is one process.
type Proc struct {
	PID, PPID int
	Args      []string
	Cwd       string
	ExeGone   bool              // its executable was deleted or replaced since it started
	Env       map[string]string // EnvKeys only; empty if unreadable
	Start     time.Time
}

// List returns the processes this user can read. A process that exits mid-scan is skipped.
func List() ([]Proc, error) {
	ents, err := os.ReadDir("/proc")
	if err != nil {
		return nil, err
	}
	boot := bootTime()
	var out []Proc
	for _, e := range ents {
		pid, err := strconv.Atoi(e.Name())
		if err != nil {
			continue
		}
		if p, ok := read(pid, boot); ok {
			out = append(out, p)
		}
	}
	return out, nil
}

func read(pid int, boot time.Time) (Proc, bool) {
	dir := filepath.Join("/proc", strconv.Itoa(pid))
	stat, err := os.ReadFile(filepath.Join(dir, "stat"))
	if err != nil {
		return Proc{}, false
	}
	// pid (comm) state ppid pgrp session tty_nr ... starttime is field 22; comm may hold spaces.
	i := bytes.LastIndexByte(stat, ')')
	if i < 0 {
		return Proc{}, false
	}
	f := strings.Fields(string(stat[i+1:]))
	if len(f) < 20 {
		return Proc{}, false
	}
	p := Proc{PID: pid}
	p.PPID, _ = strconv.Atoi(f[1])
	if ticks, err := strconv.ParseInt(f[19], 10, 64); err == nil && !boot.IsZero() {
		p.Start = boot.Add(time.Duration(ticks) * time.Second / clkTck)
	}
	if cmd, err := os.ReadFile(filepath.Join(dir, "cmdline")); err == nil {
		p.Args = strings.Split(strings.TrimRight(string(cmd), "\x00"), "\x00")
	}
	if exe, err := os.Readlink(filepath.Join(dir, "exe")); err == nil {
		p.ExeGone = strings.HasSuffix(exe, " (deleted)")
	}
	p.Cwd, _ = os.Readlink(filepath.Join(dir, "cwd"))
	p.Env = map[string]string{}
	if env, err := os.ReadFile(filepath.Join(dir, "environ")); err == nil {
		for _, kv := range strings.Split(string(env), "\x00") {
			if k, v, ok := strings.Cut(kv, "="); ok && slices.Contains(EnvKeys, k) {
				p.Env[k] = v
			}
		}
	}
	return p, true
}

// clkTck is USER_HZ, which is 100 on every Linux architecture Go supports.
const clkTck = 100

func bootTime() time.Time {
	b, err := os.ReadFile("/proc/stat")
	if err != nil {
		return time.Time{}
	}
	for _, l := range strings.Split(string(b), "\n") {
		if v, ok := strings.CutPrefix(l, "btime "); ok {
			if s, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64); err == nil {
				return time.Unix(s, 0)
			}
		}
	}
	return time.Time{}
}
