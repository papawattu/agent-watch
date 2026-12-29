package ui

import (
	"cmp"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

// field is one input of a form. A fixed field is shown but can't be focused or edited.
type field struct {
	label        string
	val          []rune
	multi, fixed bool
}

// form is the compose and reply dialog (D35, D36).
type form struct {
	title   string
	fields  []field
	focus   int
	sending bool
	start   string                        // the field to focus first; "" = the first empty one
	send    string                        // what ctrl-s does; "" = Send
	submit  func(a *App, f *form) tea.Cmd // nil cmd: refused before sending (the form stays open)
}

// formMsg reports a finished send. On an error the form stays open with its contents (D35).
type formMsg struct {
	done string
	err  error
}

func (f *form) value(label string) string {
	for _, fl := range f.fields {
		if fl.label == label {
			return string(fl.val)
		}
	}
	return ""
}

// move focuses the next (+1) or previous (-1) editable field, wrapping around.
func (f *form) move(dir int) {
	for i := 0; i < len(f.fields); i++ {
		f.focus = (f.focus + dir + len(f.fields)) % len(f.fields)
		if !f.fields[f.focus].fixed {
			return
		}
	}
}

// focusFirstEmpty puts the cursor on the first empty editable field, else the last one.
func (f *form) focusFirstEmpty() {
	for i, fl := range f.fields {
		if !fl.fixed && len(fl.val) == 0 {
			f.focus = i
			return
		}
	}
	f.focus = len(f.fields) - 1
}

func (a *App) openForm(f *form) {
	f.focusFirstEmpty()
	for i, fl := range f.fields {
		if fl.label == f.start {
			f.focus = i
		}
	}
	a.mode, a.form = composing, f
}

// composeForm is a new message from the human, prefilled with to and task.
func composeForm(to, taskID string) *form {
	f := &form{title: "Mail", fields: []field{
		{label: "To", val: []rune(to)}, {label: "Subject"}, {label: "Kind"},
		{label: "Task", val: []rune(taskID)}, {label: "Body", multi: true},
	}}
	f.submit = func(a *App, f *form) tea.Cmd {
		var to []string
		for _, t := range strings.Split(f.value("To"), ",") {
			if t = strings.TrimSpace(t); t != "" {
				to = append(to, t)
			}
		}
		if len(to) == 0 {
			a.flashError("to: needs a recipient")
			return nil
		}
		m := Outgoing{To: to, Subject: f.value("Subject"), Kind: strings.TrimSpace(f.value("Kind")),
			Task: strings.TrimSpace(f.value("Task")), Body: f.value("Body")}
		return func() tea.Msg { return formMsg{done: "sent to " + strings.Join(to, ","), err: a.b.Send(m)} }
	}
	return f
}

// replyForm answers message id in the human's mailbox (D36).
func replyForm(m MailRow) *form {
	f := &form{title: "Reply", start: "Body", fields: []field{
		{label: "To", val: []rune(m.From), fixed: true},
		{label: "Subject", val: []rune("Re: " + strings.TrimPrefix(m.Subject, "Re: ")), fixed: true},
		{label: "Kind"}, {label: "Body", multi: true},
	}}
	f.submit = func(a *App, f *form) tea.Cmd {
		kind, body := strings.TrimSpace(f.value("Kind")), f.value("Body")
		return func() tea.Msg {
			return formMsg{done: "replied to " + m.From, err: a.b.Reply(m.Box, m.ID, kind, body)}
		}
	}
	return f
}

// reply opens the reply form, refusing outside the human's mailbox (D36).
func (a *App) reply(m MailRow) tea.Cmd {
	if m.Box != "human" {
		a.flashError("reply only from your own mailbox (human)")
		return nil
	}
	a.openForm(replyForm(m))
	return nil
}

func (a *App) formKey(k tea.KeyMsg) tea.Cmd {
	f := a.form
	if f.sending {
		return nil
	}
	fl := &f.fields[f.focus]
	switch k.Type {
	case tea.KeyEsc:
		a.mode, a.form = normal, nil
	case tea.KeyCtrlS:
		cmd := f.submit(a, f)
		if cmd != nil {
			f.sending = true
		}
		return cmd
	case tea.KeyTab:
		f.move(1)
	case tea.KeyShiftTab:
		f.move(-1)
	case tea.KeyEnter:
		if fl.multi {
			fl.val = append(fl.val, '\n')
		} else {
			f.move(1)
		}
	case tea.KeyBackspace:
		if len(fl.val) > 0 {
			fl.val = fl.val[:len(fl.val)-1]
		}
	case tea.KeySpace:
		fl.val = append(fl.val, ' ')
	case tea.KeyRunes:
		fl.val = append(fl.val, k.Runes...)
	}
	return nil
}

// formBox draws the form as a centred box of at most w×h cells.
func (f *form) box(w, h int) []string {
	dw := min(w, 72)
	inner := dw - 4
	var ls []string
	for i, fl := range f.fields {
		cur := ""
		if i == f.focus {
			cur = "█"
		}
		if !fl.multi {
			ls = append(ls, fl.label+": "+string(fl.val)+cur)
			continue
		}
		ls = append(ls, fl.label+":")
		body := strings.Split(string(fl.val)+cur, "\n")
		// Show the end of a long body: that's where the typing happens.
		room := max(h-2-len(ls)-2, 1)
		if len(body) > room {
			body = body[len(body)-room:]
		}
		for _, l := range body {
			ls = append(ls, "  "+l)
		}
	}
	ls = append(ls, "", "<ctrl-s> "+cmp.Or(f.send, "Send")+"   <tab> Next field   <esc> Cancel")
	title := "─ " + f.title + " "
	if f.sending {
		title += "(sending) "
	}
	out := []string{"┌" + clip(title+strings.Repeat("─", max(dw-2-ansi.StringWidth(title), 0)), dw-2) + "┐"}
	for _, l := range ls {
		out = append(out, "│ "+fit(l, inner)+" │")
	}
	out = append(out, "└"+strings.Repeat("─", max(dw-2, 0))+"┘")
	if len(out) > h {
		out = out[:h]
	}
	return out
}
