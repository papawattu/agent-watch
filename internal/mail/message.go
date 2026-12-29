// Package mail implements agent-watch's Maildir-style mail between agents.
package mail

import (
	"bufio"
	"bytes"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// Message is one mail message. IDs are bare (no "<...@aw>" wrapping).
type Message struct {
	ID         string
	From       string
	To         []string
	Cc         []string
	Subject    string
	Date       time.Time
	InReplyTo  string
	References []string
	Hops       int
	Priority   string // low | normal | urgent
	Kind       string // e.g. task, review-request, approved (see PLAN §5.7)
	Task       string // e.g. T-7
	Body       string

	// Topic, if set, makes the message rolling (D235): it replaces what its sender sent before with
	// the same topic in each recipient's inbox, while that is unread. The watcher's reminders set it.
	// Several, with spaces between them, replace what has any of them (D253): the sender says again
	// what else that said.
	Topic string

	// Dropped are the recipients the sender named that Store.Route left out (D232). Only Send's
	// result has it: it isn't written to the message.
	Dropped []string
}

const idDomain = "@aw"

func wrapID(id string) string { return "<" + id + idDomain + ">" }

func unwrapID(s string) string {
	s = strings.TrimSpace(s)
	s = strings.TrimPrefix(s, "<")
	s = strings.TrimSuffix(s, ">")
	return strings.TrimSuffix(s, idDomain)
}

// Format renders the message as headers, a blank line, then the body.
func (m *Message) Format() ([]byte, error) {
	var b bytes.Buffer
	var err error
	put := func(k, v string) {
		if err != nil || v == "" {
			return
		}
		if strings.ContainsAny(v, "\r\n") {
			err = fmt.Errorf("header %s: value must not contain a newline", k)
			return
		}
		fmt.Fprintf(&b, "%s: %s\n", k, v)
	}
	refs := make([]string, len(m.References))
	for i, r := range m.References {
		refs[i] = wrapID(r)
	}
	inReplyTo := ""
	if m.InReplyTo != "" {
		inReplyTo = wrapID(m.InReplyTo)
	}
	put("Message-ID", wrapID(m.ID))
	put("From", m.From)
	put("To", strings.Join(m.To, ", "))
	put("Cc", strings.Join(m.Cc, ", "))
	put("Subject", m.Subject)
	put("Date", m.Date.UTC().Format(time.RFC3339))
	put("In-Reply-To", inReplyTo)
	put("References", strings.Join(refs, " "))
	put("X-Aw-Hops", strconv.Itoa(m.Hops))
	put("X-Aw-Priority", m.Priority)
	put("X-Aw-Kind", m.Kind)
	put("X-Aw-Task", m.Task)
	put("X-Aw-Topic", m.Topic)
	if err != nil {
		return nil, err
	}
	b.WriteString("\n")
	b.WriteString(m.Body)
	return b.Bytes(), nil
}

// Parse reads a message written by Format. Unknown headers are ignored.
func Parse(raw []byte) (*Message, error) {
	m := &Message{}
	r := bufio.NewReader(bytes.NewReader(raw))
	for {
		line, err := r.ReadString('\n')
		line = strings.TrimRight(line, "\r\n")
		if line == "" {
			break // end of headers (or of input)
		}
		k, v, ok := strings.Cut(line, ":")
		if !ok {
			return nil, fmt.Errorf("malformed header line %q", line)
		}
		v = strings.TrimSpace(v)
		switch strings.ToLower(k) {
		case "message-id":
			m.ID = unwrapID(v)
		case "from":
			m.From = v
		case "to":
			m.To = splitList(v)
		case "cc":
			m.Cc = splitList(v)
		case "subject":
			m.Subject = v
		case "date":
			t, perr := time.Parse(time.RFC3339, v)
			if perr != nil {
				return nil, fmt.Errorf("bad Date: %w", perr)
			}
			m.Date = t
		case "in-reply-to":
			m.InReplyTo = unwrapID(v)
		case "references":
			for _, f := range strings.Fields(v) {
				m.References = append(m.References, unwrapID(f))
			}
		case "x-aw-hops":
			n, perr := strconv.Atoi(v)
			if perr != nil {
				return nil, fmt.Errorf("bad X-Aw-Hops: %w", perr)
			}
			m.Hops = n
		case "x-aw-priority":
			m.Priority = v
		case "x-aw-kind":
			m.Kind = v
		case "x-aw-task":
			m.Task = v
		case "x-aw-topic":
			m.Topic = v
		}
		if err != nil {
			break
		}
	}
	rest := new(bytes.Buffer)
	if _, err := rest.ReadFrom(r); err != nil {
		return nil, err
	}
	m.Body = rest.String()
	if m.ID == "" {
		return nil, fmt.Errorf("missing Message-ID")
	}
	if m.From == "" {
		return nil, fmt.Errorf("missing From")
	}
	return m, nil
}

func splitList(v string) []string {
	var out []string
	for _, p := range strings.Split(v, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}
