package ui

import (
	"context"
	"slices"
	"strconv"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/riverqueue/river/rivertype"

	"github.com/twopow/rivercli/internal/jobtext"
	"github.com/twopow/rivercli/ops"
)

type jobList struct {
	// a page is what fits on screen
	rows   int
	jobs   []*rivertype.JobRow
	more   bool
	loaded bool
	at     time.Time
	cursor int
	// ListParams.Before of every page after the first, up to this one
	anchors []int64
	// put the cursor on the last row once the page loads
	fromBelow bool
}

func (l *jobList) reset() { *l = jobList{rows: l.rows} }

func (l *jobList) before() int64 {
	if len(l.anchors) == 0 {
		return 0
	}
	return l.anchors[len(l.anchors)-1]
}

func (l *jobList) current() *rivertype.JobRow {
	if l.cursor >= len(l.jobs) {
		return nil
	}
	return l.jobs[l.cursor]
}

func (l *jobList) resize(rows int) (grew bool) {
	grew = rows > l.rows
	l.rows = rows
	l.fit()
	return grew
}

func (l *jobList) fit() {
	if len(l.jobs) > l.rows {
		l.jobs, l.more = l.jobs[:l.rows], true
	}
	l.cursor = max(min(l.cursor, len(l.jobs)-1), 0)
}

func (l *jobList) show(page *ops.Page) (reload bool) {
	if len(page.Jobs) == 0 && len(l.anchors) > 0 {
		l.anchors = l.anchors[:len(l.anchors)-1]
		l.fromBelow = true
		return true
	}
	old := l.current()
	l.jobs, l.more, l.loaded = page.Jobs, false, true
	if old != nil {
		if i := slices.IndexFunc(l.jobs, func(job *rivertype.JobRow) bool { return job.ID == old.ID }); i >= 0 {
			l.cursor = i
		}
	}
	l.fit()
	if l.fromBelow {
		l.cursor = max(len(l.jobs)-1, 0)
		l.fromBelow = false
	}
	return false
}

func (l *jobList) turn(anchors []int64, fromBelow bool) {
	*l = jobList{rows: l.rows, anchors: anchors, fromBelow: fromBelow}
}

func (m *model) pressList(key string) tea.Cmd {
	l := &m.list
	if m.match != nil && slices.Contains([]string{"space", "a", "A"}, key) {
		return nil
	}
	switch key {
	case "up", "k":
		if l.cursor == 0 {
			return m.previousPage(true)
		}
		l.cursor--
	case "down", "j":
		if l.cursor >= len(l.jobs)-1 {
			return m.nextPage()
		}
		l.cursor++
	case "right", "l", "pgdown", "ctrl+f":
		return m.nextPage()
	case "left", "h", "pgup", "ctrl+b":
		return m.previousPage(false)
	case "home", "g":
		if len(l.anchors) == 0 {
			l.cursor = 0
			return nil
		}
		l.turn(nil, false)
		return m.reload()
	case "end", "G":
		l.cursor = max(len(l.jobs)-1, 0)
	case "space":
		if job := l.current(); job != nil {
			if _, ok := m.selected[job.ID]; ok {
				delete(m.selected, job.ID)
			} else {
				m.selected[job.ID] = job.State
			}
			l.cursor = min(l.cursor+1, len(l.jobs)-1)
		}
	case "a":
		m.togglePage()
	case "A":
		return m.selectMatches()
	case "u":
		if n := len(m.selected); n > 0 {
			m.say(toneInfo, "Unselected %s.", count(n, "job"))
		}
		m.stopMatching()
		clear(m.selected)
	case "enter":
		if job := l.current(); job != nil {
			m.detail = &jobDetail{id: job.ID, at: l.at}
			m.detail.show(job, false)
			m.detail.layout(m)
			return m.reload()
		}
	case "/":
		m.popup = newSearchForm(m.filter, fieldError)
	case "f":
		m.popup = newSearchForm(m.filter, fieldStates)
	case "x":
		if !isEmpty(m.filter) {
			return m.search(ops.Filter{})
		}
	case "tab":
		return m.switchScreen()
	case "esc":
		if m.status.text == "" {
			return m.switchScreen()
		}
		m.status = status{}
	}
	return nil
}

func (m *model) nextPage() tea.Cmd {
	l := &m.list
	if !l.more {
		return nil
	}
	l.turn(append(slices.Clip(l.anchors), l.jobs[len(l.jobs)-1].ID), false)
	return m.reload()
}

func (m *model) previousPage(fromBelow bool) tea.Cmd {
	l := &m.list
	if len(l.anchors) == 0 {
		return nil
	}
	l.turn(l.anchors[:len(l.anchors)-1], fromBelow)
	return m.reload()
}

func (m *model) togglePage() {
	missing := 0
	for _, job := range m.list.jobs {
		if _, ok := m.selected[job.ID]; !ok {
			m.selected[job.ID] = job.State
			missing++
		}
	}
	if missing == 0 {
		for _, job := range m.list.jobs {
			delete(m.selected, job.ID)
		}
	}
}

type matching struct {
	cancel context.CancelFunc
	// asked for before the matches came back
	then *change
}

type matchMsg struct {
	match *matching
	refs  []ops.JobRef
	err   error
}

func (m *model) selectMatches() tea.Cmd {
	ctx, cancel := context.WithCancel(m.ctx)
	match := &matching{cancel: cancel}
	m.match = match
	filter := m.filter
	return func() tea.Msg {
		defer cancel()
		refs, err := m.src.Match(ctx, filter)
		return matchMsg{match, refs, err}
	}
}

func (m *model) stopMatching() {
	if m.match != nil {
		m.match.cancel()
		m.match = nil
	}
}

func (m *model) matched(msg matchMsg) tea.Cmd {
	if msg.match != m.match {
		return nil
	}
	m.match = nil
	if msg.err != nil {
		m.say(toneBad, "Can't select everything that matches: %v", msg.err)
		return nil
	}
	clear(m.selected)
	for _, ref := range msg.refs {
		m.selected[ref.ID] = ref.State
	}
	if len(msg.refs) == 0 {
		m.say(toneInfo, "No jobs match.")
		return nil
	}
	m.say(toneInfo, "Selected everything that matches: %s.", count(len(msg.refs), "job"))
	if msg.match.then != nil && m.popup == nil && m.detail == nil && !m.home {
		return m.confirm(msg.match.then)
	}
	return nil
}

type column struct {
	name  string
	width int
	value func(*rivertype.JobRow) string
}

func (m *model) columns() []column {
	fitted := func(name string, limit int, value func(*rivertype.JobRow) string) column {
		width := len(name)
		for _, job := range m.list.jobs {
			width = max(width, ansi.StringWidth(value(job)))
		}
		return column{name, min(width, limit), value}
	}
	now := m.now()
	stateWidth := 0
	for _, state := range rivertype.JobStates() {
		stateWidth = max(stateWidth, len(state))
	}
	const minError = 20
	id := fitted("ID", 20, func(job *rivertype.JobRow) string { return strconv.FormatInt(job.ID, 10) })
	state := column{"STATE", stateWidth, func(job *rivertype.JobRow) string { return string(job.State) }}
	kind := fitted("KIND", max(m.width/5, 12), func(job *rivertype.JobRow) string { return clean(job.Kind) })
	queue := fitted("QUEUE", max(m.width/8, 10), func(job *rivertype.JobRow) string { return clean(job.Queue) })
	attempt := fitted("ATTEMPT", 11, jobtext.Attempts)
	age := fitted("AGE", 5, func(job *rivertype.JobRow) string { return shortAge(now.Sub(job.CreatedAt)) })

	room := m.width - markWidth - (id.width + 2) - (state.width + 2) - minError
	keep := map[string]bool{}
	for _, optional := range []column{kind, attempt, age, queue} {
		if room < optional.width+2 {
			break
		}
		room -= optional.width + 2
		keep[optional.name] = true
	}
	columns := slices.DeleteFunc([]column{id, state, kind, queue, attempt, age}, func(c column) bool {
		return c.name != "ID" && c.name != "STATE" && !keep[c.name]
	})
	return append(columns, column{"ERROR", minError + room, func(job *rivertype.JobRow) string {
		return cleanStart(jobtext.LatestError(job), minError+room)
	}})
}

const markWidth = 4

func (m *model) viewList() []string {
	columns := m.columns()
	header := strings.Repeat(" ", markWidth)
	for _, c := range columns {
		header += pad(c.name, c.width) + "  "
	}
	lines := []string{m.theme.header.Render(ansi.Truncate(header, m.width, ""))}
	switch {
	case !m.list.loaded && m.load.err != nil:
		return append(lines, "", "  Can't load jobs.")
	case !m.list.loaded:
		return append(lines, "", m.theme.dim.Render("  Loading…"))
	case len(m.list.jobs) == 0 && isEmpty(m.filter):
		return append(lines, "", "  There are no jobs.")
	case len(m.list.jobs) == 0:
		return append(lines, "", "  No jobs match.")
	}
	for i, job := range m.list.jobs {
		_, selected := m.selected[job.ID]
		lines = append(lines, m.viewRow(columns, job, i == m.list.cursor, selected))
	}
	return lines
}

func (m *model) viewRow(columns []column, job *rivertype.JobRow, current, selected bool) string {
	mark := []byte("    ")
	if current {
		mark[0] = '>'
	}
	if selected {
		mark[2] = '*'
	}
	var b strings.Builder
	if selected && !current {
		b.WriteString(m.theme.marked.Render(string(mark)))
	} else {
		b.Write(mark)
	}
	for i, c := range columns {
		if i > 0 {
			b.WriteString("  ")
		}
		value := pad(c.value(job), c.width)
		if c.name == "STATE" && !current {
			value = m.theme.states[job.State].Render(value)
		}
		b.WriteString(value)
	}
	if current {
		return m.theme.cursor.Render(b.String())
	}
	return b.String()
}

func shortAge(age time.Duration) string {
	switch {
	case age < time.Second:
		return "now"
	case age < time.Minute:
		return strconv.Itoa(int(age/time.Second)) + "s"
	case age < time.Hour:
		return strconv.Itoa(int(age/time.Minute)) + "m"
	case age < 100*time.Hour:
		return strconv.Itoa(int(age/time.Hour)) + "h"
	default:
		return strconv.Itoa(int(age/(24*time.Hour))) + "d"
	}
}
