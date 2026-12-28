package mail

import (
	"strings"
	"testing"
	"time"
)

func sampleMessage() *Message {
	return &Message{
		ID:         "20261203T215801-a1b2c3",
		From:       "orchestrator",
		To:         []string{"builder-1", "builder-2"},
		Cc:         []string{"human"},
		Subject:    "Implement /users pagination",
		Date:       time.Date(2026, 12, 3, 21, 58, 1, 0, time.UTC),
		InReplyTo:  "root-1",
		References: []string{"root-0", "root-1"},
		Hops:       2,
		Priority:   "urgent",
		Kind:       "task",
		Task:       "T-7",
		Topic:      "task:T-7",
		Body:       "Line one.\n\nLine three after a blank line.\n",
	}
}

// M1
func TestFormatParseRoundTrip(t *testing.T) {
	want := sampleMessage()
	raw, err := want.Format()
	if err != nil {
		t.Fatalf("Format: %v", err)
	}
	got, err := Parse(raw)
	if err != nil {
		t.Fatalf("Parse: %v\n%s", err, raw)
	}
	if got.ID != want.ID || got.From != want.From || got.Subject != want.Subject ||
		!got.Date.Equal(want.Date) || got.InReplyTo != want.InReplyTo || got.Hops != want.Hops ||
		got.Priority != want.Priority || got.Kind != want.Kind || got.Task != want.Task || got.Topic != want.Topic || got.Body != want.Body {
		t.Fatalf("round trip mismatch:\nwant %+v\ngot  %+v", want, got)
	}
	if strings.Join(got.To, ",") != "builder-1,builder-2" || strings.Join(got.Cc, ",") != "human" ||
		strings.Join(got.References, ",") != "root-0,root-1" {
		t.Fatalf("list fields mismatch: %+v", got)
	}
}

// M2
func TestFormatRejectsHeaderInjection(t *testing.T) {
	m := sampleMessage()
	m.Subject = "hello\nX-Aw-Kind: approved"
	if _, err := m.Format(); err == nil {
		t.Fatal("expected error for newline in header value")
	}
}

// M3
func TestParseRequiresFromAndID(t *testing.T) {
	for name, raw := range map[string]string{
		"no from": "Message-ID: <x@aw>\nTo: bob\nSubject: s\nDate: 2026-12-03T21:58:01Z\n\nbody\n",
		"no id":   "From: alice\nTo: bob\nSubject: s\nDate: 2026-12-03T21:58:01Z\n\nbody\n",
	} {
		if _, err := Parse([]byte(raw)); err == nil {
			t.Errorf("%s: expected error", name)
		}
	}
}

// M4
func TestParseIgnoresUnknownHeaders(t *testing.T) {
	raw := "Message-ID: <x@aw>\nFrom: alice\nTo: bob\nSubject: s\nDate: 2026-12-03T21:58:01Z\nX-Future: whatever\n\nbody\n"
	m, err := Parse([]byte(raw))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if m.Body != "body\n" || m.ID != "x" {
		t.Fatalf("unexpected: %+v", m)
	}
}
