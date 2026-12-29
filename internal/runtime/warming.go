package runtime

import (
	"errors"
	"time"
)

// Warming is how the cache warmer keeps a harness's prompt cache from running out (D249). What the
// cache holds, and for how long, is in the harness's transcript: usage.LastTurn.
type Warming struct {
	Line string // the heartbeat, typed into the agent's pane
	// CompactsAt is the context in tokens from which the harness itself summarizes a conversation left
	// idle, on a cache of this lifetime; 0 = it doesn't. A heartbeat would keep that from happening.
	CompactsAt func(life time.Duration) int64
}

const heartbeatLine = "💓 Heartbeat from the aw watcher, only to keep your prompt cache warm. Reply with just: ok. Use no tools, and don't start or go on with any work."

func (claudeCode) Warming() (Warming, error) {
	return Warming{Line: heartbeatLine, CompactsAt: func(life time.Duration) int64 {
		// "Idle compaction", on by default, on the one-hour lifetime only
		// (code.claude.com/docs/en/settings-reference#idlecompaction, read 2026-12-29).
		if life == time.Hour {
			return 200_000
		}
		return 0
	}}, nil
}

func (pi) Warming() (Warming, error) {
	// pi compacts by the size of the context only, never because time has passed
	// (docs/compaction.md of pi 1.12.0, read 2026-12-29).
	return Warming{Line: heartbeatLine, CompactsAt: func(time.Duration) int64 { return 0 }}, nil
}

func (shell) Warming() (Warming, error) {
	return Warming{}, errors.New("runtime shell has no transcript that says what its cache holds")
}
