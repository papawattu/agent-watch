package config

import "fmt"

// Health is [health] in aw.toml: the health job's thresholds (D201, scheduled-jobs S5).
type Health struct {
	// DiskMin: free space under this on the project's filesystem or the scratch dir is a warning,
	// and under a fifth of it a failure that blocks the team (5GB).
	DiskMin Size `toml:"disk_min"`
	// Unpushed: the integration branch more than this many commits ahead of its upstream is a
	// warning (10). Any unpushed commit is already the summary's push decision.
	Unpushed int `toml:"unpushed"`
}

func healthDefaults(h *Health) error {
	if h.DiskMin.N == 0 {
		h.DiskMin.N = 5_000_000_000
	}
	if h.Unpushed < 0 {
		return fmt.Errorf("health.unpushed must not be negative, got %d", h.Unpushed)
	}
	if h.Unpushed == 0 {
		h.Unpushed = 10
	}
	return nil
}
