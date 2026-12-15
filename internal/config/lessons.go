package config

// Lessons is [lessons] in aw.toml (D203, docs/specs/lessons.md).
type Lessons struct {
	// AWBacklog is agent-watch's own plan (its PLAN.md): accepting a lesson with target aw adds
	// an item at the end of its backlog section ("Explicitly deferred"). Unset, the lesson is
	// kept in .aw/lessons only. A relative path is from the project root.
	AWBacklog string `toml:"aw_backlog"`
}
