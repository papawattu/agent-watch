package config

import (
	"fmt"
	"slices"
	"strings"
)

// ReviewSections are the lessons digest's process sections (D215), in the order it lists them.
var ReviewSections = []string{"mail", "wakes", "orchestration", "reviews"}

// Review is [review] in aw.toml (docs/specs/orchestrator-learning.md).
type Review struct {
	// Sections are the process sections the lessons digest has: nil = all, [] = none.
	Sections *[]string `toml:"sections"`
	// Enabled turns the weekly self-review job (D219) on or off: nil = on in auto mode only.
	Enabled *bool `toml:"enabled"`
}

func reviewDefaults(r *Review) error {
	if r.Sections == nil {
		all := slices.Clone(ReviewSections)
		r.Sections = &all
	}
	for _, s := range *r.Sections {
		if !slices.Contains(ReviewSections, s) {
			return fmt.Errorf("review: sections: %q is not one of %s", s, strings.Join(ReviewSections, ", "))
		}
	}
	return nil
}
