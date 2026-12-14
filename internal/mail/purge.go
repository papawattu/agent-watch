package mail

import "time"

// PurgeFloor is the youngest a message can be and still be purged, so mail in flight isn't
// eaten (D169).
const PurgeFloor = time.Hour

// Stale is why aw mail purge marks an unread message read, or Keep.
type Stale int

const (
	Keep Stale = iota
	FinishedTask
	OlderThan
)

// PurgeRule says which unread messages are stale (D169).
type PurgeRule struct {
	OlderThan time.Duration          // 0 = off
	Finished  func(task string) bool // nil = off; true when the task is closed, accepted or rejected
}

// Why says why unread message m in box is stale at now, or Keep. Nothing younger than
// PurgeFloor is stale. Mail from the human to an agent is stale only by age.
func (r PurgeRule) Why(m *Message, box string, now time.Time) Stale {
	age := now.Sub(m.Date)
	if age < PurgeFloor {
		return Keep
	}
	fromHuman := m.From == Human && box != Human
	if r.Finished != nil && m.Task != "" && !fromHuman && r.Finished(m.Task) {
		return FinishedTask
	}
	if r.OlderThan > 0 && age > r.OlderThan {
		return OlderThan
	}
	return Keep
}

// MarkSeen marks an inbox entry read, as Read does (new/ to cur/, flag S).
func (s *Store) MarkSeen(e Entry) (Entry, error) { return s.addFlag(e, 'S') }
