package ui

import (
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/riverqueue/river/rivertype"

	"github.com/twopow/rivercli/ops"
)

type field int

const (
	fieldError field = iota
	fieldStates
	fieldKinds
	fieldQueues
	fieldCount
)

var formStates = []rivertype.JobState{
	rivertype.JobStateRetryable, rivertype.JobStateDiscarded,
	rivertype.JobStateAvailable, rivertype.JobStateScheduled,
	rivertype.JobStatePending, rivertype.JobStateRunning,
	rivertype.JobStateCompleted, rivertype.JobStateCancelled,
}

type searchForm struct {
	scroller
	from   ops.Filter
	focus  field
	errors input
	kinds  input
	queues input
	states map[rivertype.JobState]bool
	state  int
}

func newSearchForm(f ops.Filter, focus field) *searchForm {
	states := f.States
	// completed jobs keep their errors, and requeueing those would run them again
	if focus == fieldError && len(states) == 0 && f.Error == "" {
		states = ops.FailedStates()
	}
	form := &searchForm{
		from:   f,
		focus:  focus,
		errors: newInput(f.Error),
		kinds:  newInput(joinNames(f.Kinds)),
		queues: newInput(joinNames(f.Queues)),
		states: map[rivertype.JobState]bool{},
	}
	for _, state := range states {
		form.states[state] = true
	}
	return form
}

// an odd name, such as a blank one, can't be typed but can be opened from the dashboard
func editedNames(from []string, in input) []string {
	if in.String() == joinNames(from) {
		return from
	}
	return splitNames(in.String())
}

func (p *searchForm) filter() ops.Filter {
	f := ops.Filter{Kinds: editedNames(p.from.Kinds, p.kinds), Queues: editedNames(p.from.Queues, p.queues)}
	if value := p.errors.String(); strings.TrimSpace(value) != "" {
		f.Error = value
	}
	for _, state := range formStates {
		if p.states[state] {
			f.States = append(f.States, state)
		}
	}
	return f
}

func (p *searchForm) input() *input {
	switch p.focus {
	case fieldError:
		return &p.errors
	case fieldKinds:
		return &p.kinds
	case fieldQueues:
		return &p.queues
	default:
		return nil
	}
}

func (p *searchForm) paste(s string) {
	if in := p.input(); in != nil {
		in.paste(s)
	}
}

func (p *searchForm) press(m *model, msg tea.KeyPressMsg) tea.Cmd {
	key := msg.String()
	switch key {
	case "esc":
		m.popup = nil
		return nil
	case "enter":
		m.popup = nil
		return m.search(p.filter())
	case "tab", "down":
		p.focus = (p.focus + 1) % fieldCount
		return nil
	case "shift+tab", "up":
		p.focus = (p.focus + fieldCount - 1) % fieldCount
		return nil
	}
	if in := p.input(); in != nil {
		in.press(msg)
		return nil
	}
	switch key {
	case "left", "h":
		p.state = (p.state + len(formStates) - 1) % len(formStates)
	case "right", "l":
		p.state = (p.state + 1) % len(formStates)
	case "space":
		state := formStates[p.state]
		p.states[state] = !p.states[state]
	case "f":
		clear(p.states)
		for _, state := range ops.FailedStates() {
			p.states[state] = true
		}
	case "ctrl+u", "backspace", "delete":
		clear(p.states)
	}
	return nil
}

const labelWidth = 8

func (p *searchForm) view(m *model, width int) popupView {
	t := m.theme
	view := popupView{
		title:  "Search jobs",
		footer: t.key.Render("enter") + " search   " + t.key.Render("tab") + " next   " + t.key.Render("esc") + " close",
		follow: true,
	}
	label := func(field field, name string) string {
		name = pad(name, labelWidth)
		if p.focus == field {
			view.focus = len(view.lines)
			return t.marked.Render(name)
		}
		return name
	}
	room := width - labelWidth
	view.lines = append(view.lines, label(fieldError, "Error")+p.errors.view(t, room, p.focus == fieldError))

	perRow := max(min(room/(stateCell+1), 4), 1)
	for row := range slices.Chunk(formStates, perRow) {
		name := ""
		if len(view.lines) == 1 {
			name = "State"
		}
		line := pad(name, labelWidth)
		if p.focus == fieldStates && name != "" {
			line = t.marked.Render(line)
		}
		for _, state := range row {
			box := "[ ] "
			if p.states[state] {
				box = "[x] "
			}
			cell := pad(box+string(state), stateCell)
			if p.focus == fieldStates && formStates[p.state] == state {
				view.focus = len(view.lines)
				cell = t.cursor.Render(cell)
			}
			line += cell + " "
		}
		view.lines = append(view.lines, line)
	}
	view.lines = append(view.lines, label(fieldKinds, "Kinds")+p.kinds.view(t, room, p.focus == fieldKinds))
	view.lines = append(view.lines, label(fieldQueues, "Queues")+p.queues.view(t, room, p.focus == fieldQueues))

	hint := "Separate names with commas."
	switch p.focus {
	case fieldError:
		hint = "Part of the latest error, in any case."
	case fieldStates:
		hint = "Space picks, f picks the failed ones, ctrl+u clears."
	}
	view.lines = append(view.lines, t.dim.Render(hint))
	return view
}

const stateCell = 13
