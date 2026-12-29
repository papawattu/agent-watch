package usage

import (
	"testing"
	"time"
)

// Enter pressed again only sends the line typed before it: the turns are that line's (D251).
func TestEnterIsNoWake(t *testing.T) {
	at := func(s int) time.Time { return time.Date(2026, 12, 29, 9, 0, s, 0, time.UTC) }
	turns := []Turn{{Agent: "a", Time: at(15)}, {Agent: "a", Time: at(45)}}
	Attribute(turns, []Wake{
		{At: at(0), Agent: "a", Kind: "mail", Detail: "question", Task: "T-1"},
		{At: at(10), Agent: "a", Kind: Enter, Detail: "1"},
		{At: at(20), Agent: "a", Kind: Heartbeat},
		{At: at(30), Agent: "a", Kind: Enter, Detail: "1"},
	}, nil)
	if turns[0].Wake != "mail: question" || turns[0].Task != "T-1" || turns[1].Wake != Heartbeat {
		t.Errorf("got %q (%s) and %q", turns[0].Wake, turns[0].Task, turns[1].Wake)
	}
}
