// Package tmuxtest provides an in-memory tmux for tests.
package tmuxtest

import (
	"errors"
	"sort"
	"sync"
	"time"

	"agent-watch/internal/tmux"
)

// Created records one NewSession call.
type Created struct {
	Name, Dir, Cmd string
	Env            map[string]string
}

// Fake is an in-memory tmux server.
type Fake struct {
	mu       sync.Mutex
	Sessions map[string]*tmux.Session
	Created  []Created
	Killed   []string
	Sent     map[string][]string // session -> texts sent
	Screens  map[string]string   // session -> what Capture returns
	Captures map[string]int      // session -> number of Capture calls
	Panes    map[string][]int    // session -> PanePIDs' answer; none = the session's PID
	Server   int                 // ServerPID's answer (D132)
}

// ServerPID is f.Server.
func (f *Fake) ServerPID() (int, error) { return f.Server, nil }

func New() *Fake {
	return &Fake{Sessions: map[string]*tmux.Session{}, Sent: map[string][]string{}, Screens: map[string]string{}, Captures: map[string]int{}}
}

func (f *Fake) NewSession(name, dir string, env map[string]string, cmd string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.Sessions[name]; ok {
		return errors.New("duplicate session")
	}
	f.Sessions[name] = &tmux.Session{Name: name, PID: 100, Activity: time.Unix(1764800000, 0)}
	f.Created = append(f.Created, Created{name, dir, cmd, env})
	return nil
}

func (f *Fake) HasSession(name string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	_, ok := f.Sessions[name]
	return ok
}

func (f *Fake) Kill(name string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.Sessions[name]; !ok {
		return errors.New("no session")
	}
	delete(f.Sessions, name)
	f.Killed = append(f.Killed, name)
	return nil
}

func (f *Fake) PanePIDs(name string) ([]int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	s, ok := f.Sessions[name]
	if !ok {
		return nil, errors.New("no session")
	}
	if ps := f.Panes[name]; len(ps) > 0 {
		return ps, nil
	}
	return []int{s.PID}, nil
}

func (f *Fake) ListSessions() ([]tmux.Session, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []tmux.Session
	for _, s := range f.Sessions {
		out = append(out, *s)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

func (f *Fake) SendText(name, text string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.Sessions[name]; !ok {
		return errors.New("no session")
	}
	f.Sent[name] = append(f.Sent[name], text)
	return nil
}

func (f *Fake) Capture(name string, lines int, ansi bool) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.Sessions[name]; !ok {
		return "", errors.New("no session")
	}
	f.Captures[name]++
	return f.Screens[name], nil
}
