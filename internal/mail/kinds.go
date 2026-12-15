package mail

import (
	"fmt"
	"strings"
)

// Kinds are the message kinds (PLAN §5.7). Some of them move tasks.
var Kinds = []string{"request", "spec", "design", "task", "question", "answer", "review-request",
	"changes-requested", "approved", "merged", "qa-passed", "qa-failed", "bug", "done", "accepted",
	"rejected", "blocked", "status", "groom", "lessons", "lesson"}

// ValidKind accepts "" (no kind) or one of Kinds.
func ValidKind(kind string) error {
	if kind == "" {
		return nil
	}
	for _, k := range Kinds {
		if k == kind {
			return nil
		}
	}
	return fmt.Errorf("unknown kind %q (kinds: %s)", kind, strings.Join(Kinds, ", "))
}
