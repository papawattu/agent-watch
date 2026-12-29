package mail

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"agent-watch/internal/names"
)

// ErrNotFound is returned when no message matches an ID.
var ErrNotFound = errors.New("message not found")

// ErrRateLimited is returned when a sender exceeds RateLimit messages per minute.
var ErrRateLimited = errors.New("rate limited")

var errNoRecipients = errors.New("no recipients")

// Watcher is the mailbox the watcher sends alerts from.
const Watcher = "watcher"

// Store is a set of Maildir-style mailboxes under Root:
//
//	<Root>/<mailbox>/{tmp,new,cur,sent}/<unixnano>.<id>[:2,<flags>]
type Store struct {
	Root      string
	Now       func() time.Time // defaults to time.Now
	MaxHops   int              // 0 = unlimited; replies past it go to human
	Directory Directory
	// Policy, if set, says whether recipient `to` accepts mail from `from` (nil error = yes).
	Policy func(from, to string) error
	// Route, if set, decides who gets mail that moves a task (D232). With routed true, m.To and
	// m.Cc are its answer, which may be nobody, and Policy isn't asked: allow_from is about whom a
	// sender may pick. It gets the resolved recipients; a message may come to it with none.
	Route func(m *Message) (routed bool, err error)
	// RateLimit is the most messages one sender may send per minute (0 = unlimited; human exempt).
	RateLimit int
	// Guard, if set, is called with the final message (ID and Date assigned) and must call
	// deliver to deliver it. Returning an error without calling deliver refuses the send.
	Guard func(m *Message, deliver func() error) error
}

// Entry is a stored message plus its Maildir state.
type Entry struct {
	Message *Message
	Seen    bool
	Replied bool
	Flagged bool
	path    string
	sentAt  time.Time // nanosecond send time from the file name (Date has second precision)
}

// Path is the message's file.
func (e Entry) Path() string { return e.path }

// Sent is when the message was delivered, to the nanosecond (the Date header keeps seconds).
func (e Entry) Sent() time.Time {
	if e.sentAt.IsZero() {
		return e.Message.Date
	}
	return e.sentAt
}

func (s *Store) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

func newID() (string, error) {
	b := make([]byte, 5)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

func validBox(box string) error {
	if box == Human || box == Watcher {
		return nil
	}
	return names.Valid(box)
}

// Send resolves recipients, checks policy and rate limit, assigns ID and Date, and delivers.
// The returned message is what was delivered.
func (s *Store) Send(in *Message) (*Message, error) {
	return s.send(in, false)
}

func (s *Store) send(in *Message, isReply bool) (*Message, error) {
	if in.ID != "" {
		return nil, fmt.Errorf("message ID is assigned by the store")
	}
	if err := validBox(in.From); err != nil {
		return nil, fmt.Errorf("from: %w", err)
	}
	if err := ValidKind(in.Kind); err != nil {
		return nil, err
	}
	m := *in
	var err error
	unaddressed := len(m.To) == 0 && len(m.Cc) == 0
	if !unaddressed {
		if m.To, err = s.Directory.Resolve(m.From, m.To); err != nil {
			return nil, err
		}
	}
	if len(m.Cc) > 0 {
		if m.Cc, err = s.Directory.Resolve(m.From, m.Cc); err != nil {
			return nil, err
		}
	}
	routed := false
	if s.Route != nil {
		if routed, err = s.Route(&m); err != nil {
			return nil, err
		}
	}
	if !routed {
		if unaddressed {
			return nil, errNoRecipients
		}
		if err := s.checkPolicy(&m, isReply, in.To); err != nil {
			return nil, err
		}
	}
	if err := s.checkRate(m.From); err != nil {
		return nil, err
	}
	if s.MaxHops > 0 && m.Hops > s.MaxHops && len(m.To)+len(m.Cc) > 0 {
		m.Body = fmt.Sprintf("[aw] rerouted to human: max hops (%d) exceeded. Original recipients: %s\n\n%s",
			s.MaxHops, strings.Join(append(m.To, m.Cc...), ", "), m.Body)
		m.To, m.Cc = []string{Human}, nil
	}
	if m.ID, err = newID(); err != nil {
		return nil, err
	}
	m.Date = s.now()
	raw, err := m.Format()
	if err != nil {
		return nil, err
	}
	name := fmt.Sprintf("%d.%s", m.Date.UnixNano(), m.ID)
	deliver := func() error {
		for _, box := range append(append([]string{}, m.To...), m.Cc...) {
			if err := s.deliver(box, "new", name, raw); err != nil {
				return err
			}
		}
		return s.deliver(m.From, "sent", name, raw)
	}
	if s.Guard != nil {
		err = s.Guard(&m, deliver)
	} else {
		err = deliver()
	}
	if err != nil {
		return nil, err
	}
	if m.Topic != "" {
		for _, box := range slices.Concat(m.To, m.Cc) {
			s.replace(box, &m)
		}
	}
	return &m, nil
}

// replace retires the unread messages in box that m, just delivered, replaces (D235). m is there
// first, so the box never lacks both. m has been sent whatever happens here: one that can't be
// retired stays, and the next of its topic tries again.
func (s *Store) replace(box string, m *Message) {
	es, err := s.List(box, true)
	if err != nil {
		return
	}
	for _, e := range es {
		o := e.Message
		if shareTopic(o, m) && o.From == m.From && o.ID != m.ID && !e.Flagged && !e.Replied {
			_ = s.retire(box, e)
		}
	}
}

func shareTopic(a, b *Message) bool {
	bs := strings.Fields(b.Topic)
	return slices.ContainsFunc(strings.Fields(a.Topic), func(t string) bool { return slices.Contains(bs, t) })
}

// retire moves an unread message to trash/, unless it has been read since e was listed. Reading,
// flagging and retiring are each one rename of the file from the name it was listed under, so
// exactly one of them wins: when the reader was first, that name is gone and the message stays.
func (s *Store) retire(box string, e Entry) error {
	trash := filepath.Join(s.Root, box, "trash")
	if err := os.MkdirAll(trash, 0o755); err != nil {
		return err
	}
	err := os.Rename(e.path, filepath.Join(trash, filepath.Base(e.path)))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

// replacement is the newest message in box that replaced the one ref names: what a reader gets
// who was told of it before (a 📬 names the ID). ErrNotFound when there is none.
func (s *Store) replacement(box, ref string) (Entry, error) {
	fs, err := s.files(box, "trash")
	if err != nil {
		return Entry{}, err
	}
	old, err := s.entries(box, slices.DeleteFunc(fs, func(f file) bool {
		_, id, _ := strings.Cut(f.name, ".")
		return ref == "" || !strings.HasPrefix(id, ref)
	}))
	if err != nil {
		return Entry{}, err
	}
	o, err := pick(old, ref)
	if err != nil || o.Message.Topic == "" {
		return Entry{}, ErrNotFound
	}
	es, err := s.List(box, false)
	if err != nil {
		return Entry{}, err
	}
	for _, e := range slices.Backward(es) {
		if shareTopic(e.Message, o.Message) && e.Message.From == o.Message.From && e.sentAt.After(o.sentAt) {
			return e, nil
		}
	}
	return Entry{}, ErrNotFound
}

// moves is how often a message may be moved by somebody else between listing and using it before
// that is an error.
const moves = 10

// unmoved runs f again while a file it had listed is gone: read, flagged or replaced meanwhile.
func unmoved[T any](f func() (T, error)) (v T, err error) {
	for range moves {
		if v, err = f(); !errors.Is(err, os.ErrNotExist) {
			break
		}
	}
	return v, err
}

// checkPolicy refuses the whole message if any recipient doesn't accept mail from the sender.
// A reply to the original sender is always allowed.
func (s *Store) checkPolicy(m *Message, isReply bool, original []string) error {
	if s.Policy == nil {
		return nil
	}
	var refused []string
	for _, to := range append(append([]string{}, m.To...), m.Cc...) {
		if isReply && len(original) == 1 && to == original[0] {
			continue
		}
		if err := s.Policy(m.From, to); err != nil {
			refused = append(refused, err.Error())
		}
	}
	if len(refused) > 0 {
		return fmt.Errorf("not sent: %s", strings.Join(refused, "; "))
	}
	return nil
}

const rateWindow = time.Minute

// checkRate refuses a send when the sender already sent RateLimit messages in the last minute,
// alerting the human once per window.
func (s *Store) checkRate(from string) error {
	if s.RateLimit <= 0 || from == Human || from == Watcher {
		return nil
	}
	now := s.now()
	ents, err := os.ReadDir(filepath.Join(s.Root, from, "sent"))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	recent := 0
	for _, e := range ents {
		if t, ok := fileTime(e.Name()); ok && now.Sub(t) < rateWindow {
			recent++
		}
	}
	if recent < s.RateLimit {
		return nil
	}
	marker := filepath.Join(s.Root, from, "ratelimited")
	if fi, err := os.Stat(marker); err != nil || now.Sub(fi.ModTime()) >= rateWindow {
		if err := os.WriteFile(marker, nil, 0o644); err != nil {
			return err
		}
		os.Chtimes(marker, now, now)
		if _, err := s.Send(&Message{From: Watcher, To: []string{Human}, Kind: "status",
			Subject: fmt.Sprintf("%s is rate limited", from),
			Body: fmt.Sprintf("%s sent %d messages in the last minute (limit %d). Further messages are refused until the rate drops.\n",
				from, recent, s.RateLimit)}); err != nil {
			return err
		}
	}
	return fmt.Errorf("%s: %w (%d messages in the last minute, limit %d)", from, ErrRateLimited, recent, s.RateLimit)
}

// fileTime reads the send time from a maildir file name "<unixnano>.<id>[:2,flags]".
func fileTime(name string) (time.Time, bool) {
	n, _, ok := strings.Cut(name, ".")
	if !ok {
		return time.Time{}, false
	}
	ns, err := strconv.ParseInt(n, 10, 64)
	if err != nil {
		return time.Time{}, false
	}
	return time.Unix(0, ns), true
}

// deliver writes to tmp/, fsyncs, then renames into dir/ so readers never see partial files.
func (s *Store) deliver(box, dir, name string, raw []byte) error {
	if err := validBox(box); err != nil {
		return err
	}
	for _, d := range []string{"tmp", "new", "cur", "sent"} {
		if err := os.MkdirAll(filepath.Join(s.Root, box, d), 0o755); err != nil {
			return err
		}
	}
	tmp := filepath.Join(s.Root, box, "tmp", name+"."+dir)
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	if _, err = f.Write(raw); err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		os.Remove(tmp)
		return err
	}
	return os.Rename(tmp, filepath.Join(s.Root, box, dir, name))
}

// List returns the inbox (new + cur) of box, oldest first. Which are unread is in the file names,
// so unreadOnly reads only those (D218).
func (s *Store) List(box string, unreadOnly bool) ([]Entry, error) {
	return unmoved(func() ([]Entry, error) {
		fs, err := s.files(box, "new", "cur")
		if err != nil {
			return nil, err
		}
		if unreadOnly {
			fs = slices.DeleteFunc(fs, func(f file) bool { return f.has('S') })
		}
		return s.entries(box, fs)
	})
}

// Older is the part of an inbox that Recent left out.
type Older struct{ N, Unread int }

// Recent is List for the newest limit messages, and how many older ones there are: those aren't
// read, only counted from their file names (D218). limit 0 is all of them.
func (s *Store) Recent(box string, limit int) ([]Entry, Older, error) {
	var older Older
	es, err := unmoved(func() (es []Entry, err error) {
		es, older, err = s.recent(box, limit)
		return es, err
	})
	return es, older, err
}

func (s *Store) recent(box string, limit int) ([]Entry, Older, error) {
	fs, err := s.files(box, "new", "cur")
	if err != nil {
		return nil, Older{}, err
	}
	var older Older
	if limit > 0 && len(fs) > limit {
		slices.SortStableFunc(fs, func(a, b file) int { return a.sentAt.Compare(b.sentAt) })
		older.N = len(fs) - limit
		for _, f := range fs[:older.N] {
			if !f.has('S') {
				older.Unread++
			}
		}
		fs = fs[older.N:]
	}
	es, err := s.entries(box, fs)
	return es, older, err
}

// parsedCache holds every message parsed so far, by mailbox and file name without its flags.
// A delivered message's content never changes: reading, flagging and moving it from new/ to
// cur/ only rename it. A scan reads each message from disk once, not on every List.
var parsedCache sync.Map

// parsed is the message in file p (name in box), from parsedCache when it has been read before.
// The caller gets its own copy.
func (s *Store) parsed(box, name, p string) (*Message, error) {
	base, _, _ := strings.Cut(name, ":2,")
	key := filepath.Join(s.Root, box, base)
	if v, ok := parsedCache.Load(key); ok {
		c := *v.(*Message)
		return &c, nil
	}
	raw, err := os.ReadFile(p)
	if err != nil {
		return nil, err
	}
	m, err := Parse(raw)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", p, err)
	}
	c := *m
	parsedCache.Store(key, &c)
	return m, nil
}

// file is a message's file: what a directory listing tells of it without reading it.
type file struct {
	dir, name string
	flags     string
	sentAt    time.Time // from the name; zero when it has none
}

func (f file) path() string       { return filepath.Join(f.dir, f.name) }
func (f file) has(flag byte) bool { return strings.IndexByte(f.flags, flag) >= 0 }

// files lists the message files in box's dirs.
func (s *Store) files(box string, dirs ...string) ([]file, error) {
	if err := validBox(box); err != nil {
		return nil, err
	}
	var out []file
	for _, d := range dirs {
		dir := filepath.Join(s.Root, box, d)
		ents, err := os.ReadDir(dir)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		out = slices.Grow(out, len(ents))
		for _, e := range ents {
			_, flags, _ := strings.Cut(e.Name(), ":2,")
			sentAt, _ := fileTime(e.Name())
			out = append(out, file{dir: dir, name: e.Name(), flags: flags, sentAt: sentAt})
		}
	}
	return out, nil
}

// parseAll is parsed for each file, in order. The files are read several at a time: the first
// scan of a big mailbox reads thousands, and the TUI's first view waits for it (T-4).
func (s *Store) parseAll(box string, fs []file) ([]*Message, []error) {
	ms, errs := make([]*Message, len(fs)), make([]error, len(fs))
	var next atomic.Int64
	var wg sync.WaitGroup
	for range min(len(fs), 16) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := int(next.Add(1)) - 1; i < len(fs); i = int(next.Add(1)) - 1 {
				ms[i], errs[i] = s.parsed(box, fs[i].name, fs[i].path())
			}
		}()
	}
	wg.Wait()
	return ms, errs
}

// entries reads the messages in fs, oldest first.
func (s *Store) entries(box string, fs []file) ([]Entry, error) {
	var out []Entry
	ms, errs := s.parseAll(box, fs)
	for i, f := range fs {
		if errs[i] != nil {
			return nil, errs[i]
		}
		out = append(out, Entry{Message: ms[i], path: f.path(), sentAt: f.sentAt,
			Seen: f.has('S'), Replied: f.has('R'), Flagged: f.has('F')})
	}
	sort.SliceStable(out, func(i, j int) bool {
		if !out[i].sentAt.Equal(out[j].sentAt) {
			return out[i].sentAt.Before(out[j].sentAt)
		}
		return out[i].Message.ID < out[j].Message.ID
	})
	return out, nil
}

func (s *Store) scan(box string, dirs ...string) ([]Entry, error) {
	return unmoved(func() ([]Entry, error) {
		fs, err := s.files(box, dirs...)
		if err != nil {
			return nil, err
		}
		return s.entries(box, fs)
	})
}

// Sent returns what box sent, oldest first. Every message is in its sender's sent folder once,
// so the sent folders of every mailbox are all the mail (the lessons digest, D203).
func (s *Store) Sent(box string) ([]Entry, error) { return s.scan(box, "sent") }

// Get finds an inbox message by unique ID prefix, or "latest".
func (s *Store) Get(box, ref string) (Entry, error) {
	es, err := s.List(box, false)
	if err != nil {
		return Entry{}, err
	}
	return pick(es, ref)
}

func pick(es []Entry, ref string) (Entry, error) {
	if ref == "latest" {
		if len(es) == 0 {
			return Entry{}, ErrNotFound
		}
		return es[len(es)-1], nil
	}
	if ref == "" {
		return Entry{}, fmt.Errorf("empty message id")
	}
	var found []Entry
	for _, e := range es {
		// The same message can appear twice (inbox + sent when mailing yourself).
		if strings.HasPrefix(e.Message.ID, ref) && (len(found) == 0 || found[0].Message.ID != e.Message.ID) {
			found = append(found, e)
		}
	}
	switch len(found) {
	case 0:
		return Entry{}, ErrNotFound
	case 1:
		return found[0], nil
	default:
		return Entry{}, fmt.Errorf("id %q is ambiguous (%d matches)", ref, len(found))
	}
}

// Read returns the message and marks it seen (moving it to cur/). For one that has been replaced
// (D235) it is the message that replaced it.
func (s *Store) Read(box, ref string) (Entry, error) {
	return unmoved(func() (Entry, error) {
		e, err := s.Get(box, ref)
		if errors.Is(err, ErrNotFound) {
			e, err = s.replacement(box, ref)
		}
		if err != nil {
			return e, err
		}
		return s.addFlag(e, 'S')
	})
}

func (s *Store) addFlag(e Entry, flag byte) (Entry, error) {
	dir, name := filepath.Split(e.path)
	base, flags, _ := strings.Cut(name, ":2,")
	if !strings.ContainsRune(flags, rune(flag)) {
		b := []byte(flags + string(flag))
		sort.Slice(b, func(i, j int) bool { return b[i] < b[j] })
		flags = string(b)
	}
	newPath := filepath.Join(filepath.Dir(filepath.Clean(dir)), "cur", base+":2,"+flags)
	if newPath != e.path {
		if err := os.Rename(e.path, newPath); err != nil {
			return e, err
		}
		e.path = newPath
	}
	e.Seen = e.Seen || flag == 'S'
	e.Replied = e.Replied || flag == 'R'
	e.Flagged = e.Flagged || flag == 'F'
	return e, nil
}

// Reply answers an inbox message of box, sending it back to the original sender.
// From r it uses Body, Kind and Priority; threading fields are filled in by the store.
func (s *Store) Reply(box, ref string, r Message) (*Message, error) {
	e, err := s.Get(box, ref)
	if err != nil {
		return nil, err
	}
	orig := e.Message
	sent, err := s.send(&Message{
		From:       box,
		To:         []string{orig.From},
		Subject:    "Re: " + strings.TrimPrefix(orig.Subject, "Re: "),
		InReplyTo:  orig.ID,
		References: append(append([]string{}, orig.References...), orig.ID),
		Hops:       orig.Hops + 1,
		Task:       orig.Task,
		Kind:       r.Kind,
		Priority:   r.Priority,
		Body:       r.Body,
	}, true)
	if err != nil {
		return nil, err
	}
	if _, err := s.addFlag(e, 'R'); err != nil {
		return nil, err
	}
	return sent, nil
}

// Thread returns every message in box (inbox and sent) in the same conversation as ref.
func (s *Store) Thread(box, ref string) ([]Entry, error) {
	return s.Conversation([]string{box}, ref)
}

// Conversation is Thread across several mailboxes: every message of ref's thread found in any
// of them (inbox and sent), once each, oldest first (D42).
func (s *Store) Conversation(boxes []string, ref string) ([]Entry, error) {
	var all []Entry
	for _, box := range boxes {
		es, err := s.scan(box, "new", "cur", "sent")
		if err != nil {
			return nil, err
		}
		all = append(all, es...)
	}
	sort.SliceStable(all, func(i, j int) bool {
		if !all[i].sentAt.Equal(all[j].sentAt) {
			return all[i].sentAt.Before(all[j].sentAt)
		}
		return all[i].Message.ID < all[j].Message.ID
	})
	e, err := pick(all, ref)
	if err != nil {
		return nil, err
	}
	root := e.Message.ID
	if len(e.Message.References) > 0 {
		root = e.Message.References[0]
	}
	seen := map[string]bool{}
	var out []Entry
	for _, x := range all {
		m := x.Message
		inThread := m.ID == root || (len(m.References) > 0 && m.References[0] == root)
		if inThread && !seen[m.ID] {
			seen[m.ID] = true
			out = append(out, x)
		}
	}
	return out, nil
}

// SetFlag turns a Maildir flag (S seen, F flagged, R replied) on or off for an inbox message (D41).
func (s *Store) SetFlag(box, ref string, flag byte, on bool) (Entry, error) {
	e, err := s.Get(box, ref)
	if err != nil {
		return e, err
	}
	if on {
		return s.addFlag(e, flag)
	}
	dir, name := filepath.Split(e.path)
	base, flags, _ := strings.Cut(name, ":2,")
	flags = strings.ReplaceAll(flags, string(flag), "")
	newPath := filepath.Join(filepath.Dir(filepath.Clean(dir)), "cur", base+":2,"+flags)
	if newPath != e.path {
		if err := os.Rename(e.path, newPath); err != nil {
			return e, err
		}
		e.path = newPath
	}
	switch flag {
	case 'S':
		e.Seen = false
	case 'F':
		e.Flagged = false
	case 'R':
		e.Replied = false
	}
	return e, nil
}

// Delete moves an inbox message to <box>/trash/ (D41). Nothing is removed, and List and Thread
// don't look there.
func (s *Store) Delete(box, ref string) error {
	e, err := s.Get(box, ref)
	if err != nil {
		return err
	}
	trash := filepath.Join(s.Root, box, "trash")
	if err := os.MkdirAll(trash, 0o755); err != nil {
		return err
	}
	return os.Rename(e.path, filepath.Join(trash, filepath.Base(e.path)))
}
