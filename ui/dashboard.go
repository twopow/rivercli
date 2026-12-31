package ui

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/riverqueue/river/rivertype"

	"github.com/twopow/rivercli/ops"
)

const (
	// counting reads the whole jobs table
	dashboardRefresh = 10 * time.Second
	// a load gets at most a fifth of the time
	idleShare = 4
)

type dashboard struct {
	overview *ops.Overview
	rows     []dashRow
	at       time.Time
	took     time.Duration
	// not worth keeping until it's due, after a change or an error
	stale bool
	// the cursor stays on what it's on, wherever a refresh moves that
	key      string
	row, col int
	offset   int
	hidden   int
}

type dashRow struct {
	// drawn when there's nothing to pick
	text  string
	cells []dashCell
}

type dashCell struct {
	key           string
	plain, styled string
	open          ops.Filter
	job           int64
	queue         *ops.QueueCounts
}

func (m *model) onDashboard() bool { return m.home && m.detail == nil }

func (m *model) wait() time.Duration {
	wait := max(m.refresh, idleShare*m.load.took)
	if m.onDashboard() {
		return max(wait, dashboardRefresh)
	}
	return wait
}

func (m *model) switchScreen() tea.Cmd {
	m.home = !m.home
	return m.arrive()
}

// the dashboard is only counted again when that's due
func (m *model) arrive() tea.Cmd {
	if !m.onDashboard() || m.dash.overview == nil || m.dash.stale {
		return m.reload()
	}
	m.drop()
	m.load.took, m.load.err = m.dash.took, nil
	left := m.dash.at.Add(m.wait()).Sub(m.now())
	if left <= 0 {
		return m.reload()
	}
	return m.after(left, tickMsg{m.load.seq})
}

func (m *model) pressDashboard(key string) tea.Cmd {
	switch key {
	case "tab":
		return m.switchScreen()
	case "/":
		m.popup = newSearchForm(ops.Filter{}, fieldError)
		return nil
	case "f":
		m.popup = newSearchForm(ops.Filter{}, fieldStates)
		return nil
	case "esc":
		m.status = status{}
		return nil
	}

	d := &m.dash
	rows := d.rows
	cell := d.locate(rows)
	if cell == nil {
		return nil
	}
	switch key {
	case "up", "k":
		d.move(rows, -1)
	case "down", "j":
		d.move(rows, 1)
	case "pgup", "ctrl+b":
		d.move(rows, -m.bodyHeight())
	case "pgdown", "ctrl+f":
		d.move(rows, m.bodyHeight())
	case "home", "g":
		d.move(rows, -len(rows))
	case "end", "G":
		d.move(rows, len(rows))
	case "left", "h":
		d.put(rows, d.row, d.col-1)
	case "right", "l":
		d.put(rows, d.row, d.col+1)
	case "enter":
		if cell.job != 0 {
			m.detail = &jobDetail{id: cell.job}
			m.detail.layout(m)
			return m.reload()
		}
		return m.search(cell.open)
	case "p":
		switch {
		case m.switching != nil:
			return nil
		case cell.queue == nil:
			m.say(toneInfo, "Move to a queue to pause or resume it.")
			return nil
		case cell.queue.Name == ops.AllQueues:
			m.say(toneBad, "River takes %s for every queue. Use queues pause --all, or resume.", quote(ops.AllQueues))
			return nil
		}
		m.popup = &queuePopup{name: cell.queue.Name, resume: cell.queue.PausedAt != nil}
	}
	return nil
}

func (d *dashboard) locate(rows []dashRow) *dashCell {
	for i, row := range rows {
		for j, cell := range row.cells {
			if cell.key == d.key {
				d.row, d.col = i, j
				return &row.cells[j]
			}
		}
	}
	// gone, so take what's nearest
	if !slices.ContainsFunc(rows, func(row dashRow) bool { return len(row.cells) > 0 }) {
		return nil
	}
	d.row = max(min(d.row, len(rows)-1), 0)
	for distance := 0; ; distance++ {
		for _, i := range []int{d.row - distance, d.row + distance} {
			if i >= 0 && i < len(rows) && len(rows[i].cells) > 0 {
				d.put(rows, i, d.col)
				return &rows[d.row].cells[d.col]
			}
		}
	}
}

func (d *dashboard) put(rows []dashRow, row, col int) {
	d.row = row
	d.col = max(min(col, len(rows[row].cells)-1), 0)
	d.key = rows[row].cells[d.col].key
}

func (d *dashboard) move(rows []dashRow, by int) {
	step := 1
	if by < 0 {
		step = -1
	}
	target := d.row
	for i := d.row + step; i >= 0 && i < len(rows); i += step {
		if len(rows[i].cells) == 0 {
			continue
		}
		if target != d.row && (i-d.row)*step > by*step {
			break
		}
		target = i
	}
	d.put(rows, target, d.col)
}

func (d *dashboard) scroll(rows []dashRow, height int) {
	top := d.row
	for top > 0 && len(rows[top-1].cells) == 0 {
		top--
	}
	top = max(top, d.row-height+1)
	d.offset = min(max(d.offset, d.row-height+1), top)
	d.offset = max(min(d.offset, len(rows)-height), 0)
}

func (m *model) viewDashboard() []string {
	if m.dash.overview == nil {
		if m.load.err != nil {
			return []string{"", "  Can't load the dashboard."}
		}
		return []string{"", m.theme.dim.Render("  Loading…")}
	}
	d, rows := &m.dash, m.dash.rows
	d.locate(rows)
	height := m.bodyHeight()
	d.scroll(rows, height)
	d.hidden = max(len(rows)-d.offset-height, 0)

	var lines []string
	for i, row := range rows[d.offset:min(d.offset+height, len(rows))] {
		line := row.text
		for j, cell := range row.cells {
			if i+d.offset == d.row && j == d.col {
				line += m.theme.cursor.Render("> " + cell.plain)
			} else {
				line += "  " + cell.styled
			}
		}
		lines = append(lines, line)
	}
	return lines
}

func (m *model) describeDashboard() string {
	overview := m.dash.overview
	if overview == nil {
		return ""
	}
	s := count(len(overview.Queues), "queue")
	paused := 0
	for _, queue := range overview.Queues {
		if queue.PausedAt != nil {
			paused++
		}
	}
	if paused > 0 {
		s += ", " + number(paused) + " paused"
	}
	if m.dash.hidden > 0 {
		s += ", " + count(m.dash.hidden, "more line") + " below"
	}
	return s
}

func (m *model) dashboardRows() []dashRow {
	overview := m.dash.overview
	if overview == nil {
		return nil
	}
	heading := func(s string) dashRow { return dashRow{text: m.theme.header.Render(m.fit(s))} }
	rows := append(m.stateRows(overview.States), m.waitingRow(overview), dashRow{})

	if len(overview.TopErrors) == 0 {
		rows = append(rows, dashRow{text: m.theme.dim.Render(m.fit("  No errors among failed jobs in the last 24 hours"))})
	} else {
		rows = append(rows, heading("  FAILED  LATEST  ERROR, LAST 24 HOURS"))
	}
	for _, top := range overview.TopErrors {
		numbers := padLeft(number(top.Count), 6) + "  " + pad(shortAge(overview.At.Sub(top.LatestAt)), 6) + "  "
		width := m.width - 2 - ansi.StringWidth(numbers)
		message := ansi.Truncate(cleanStart(top.Error, width), width, "…")
		rows = append(rows, dashRow{cells: []dashCell{{
			key: "error " + top.Error, plain: numbers + message, styled: numbers + message,
			open: ops.Filter{States: ops.FailedStates(), Error: top.Error},
		}}})
	}

	var queues, kinds []countRow
	for i, queue := range overview.Queues {
		queues = append(queues, countRow{queue.Name, queue.States, dashCell{
			key: "queue " + queue.Name, open: ops.Filter{Queues: []string{queue.Name}}, queue: &overview.Queues[i],
		}})
	}
	for _, kind := range overview.Kinds {
		kinds = append(kinds, countRow{kind.Kind, kind.States, dashCell{
			key: "kind " + kind.Kind, open: ops.Filter{Kinds: []string{kind.Kind}},
		}})
	}
	for _, table := range []struct {
		name string
		rows []countRow
	}{{"QUEUE", queues}, {"KIND", kinds}} {
		if len(table.rows) > 0 {
			header, body := m.countTable(table.name, table.rows, overview.States)
			rows = append(append(rows, dashRow{}, heading(header)), body...)
		}
	}
	return rows
}

func (m *model) stateRows(states ops.StateCounts) []dashRow {
	total := number(states.Total())
	const nameWidth, most = 9, 5
	width := nameWidth + 1 + max(len(total), 5)
	cell := func(name, value string, style func(...string) string, open ops.Filter) dashCell {
		plain := pad(name, nameWidth) + padLeft(value, width-nameWidth)
		return dashCell{key: "state " + name, plain: plain, styled: style(plain), open: open}
	}
	cells := []dashCell{cell("total", total, m.theme.title.Render, ops.Filter{})}
	for _, state := range formStates {
		style := m.theme.states[state]
		if states[state] == 0 {
			style = m.theme.dim
		}
		cells = append(cells, cell(string(state), number(states[state]), style.Render,
			ops.Filter{States: []rivertype.JobState{state}}))
	}
	var rows []dashRow
	for chunk := range slices.Chunk(cells, max(min(m.width/(width+2), most), 1)) {
		rows = append(rows, dashRow{cells: chunk})
	}
	return rows
}

func (m *model) waitingRow(overview *ops.Overview) dashRow {
	job := overview.OldestWaiting
	if job == nil {
		return dashRow{text: m.theme.dim.Render(m.fit("  No job is waiting past its time"))}
	}
	line := "Oldest waiting " + shortAge(overview.At.Sub(job.Since)) + ", job " + strconv.FormatInt(job.ID, 10) +
		", " + clean(job.Kind) + " in " + clean(job.Queue)
	line = ansi.Truncate(line, m.width-2, "…")
	return dashRow{cells: []dashCell{{key: "waiting", plain: line, styled: line, job: job.ID}}}
}

type countRow struct {
	name   string
	states ops.StateCounts
	cell   dashCell
}

const pausedMark = " (paused)"

func (r countRow) label(width int) string {
	if r.cell.queue == nil || r.cell.queue.PausedAt == nil {
		return pad(clean(r.name), width)
	}
	name := ansi.Truncate(clean(r.name), width-len(pausedMark), "…")
	return pad(name+pausedMark, width)
}

type countColumn struct {
	name  string
	width int
	style func(ops.StateCounts) func(...string) string
	value func(ops.StateCounts) int64
}

func (m *model) countTable(name string, rows []countRow, all ops.StateCounts) (string, []dashRow) {
	column := func(name string, states ...rivertype.JobState) countColumn {
		value := func(counts ops.StateCounts) (sum int64) {
			for _, state := range states {
				sum += counts[state]
			}
			return sum
		}
		return countColumn{name: name, width: max(len(name), len(number(value(all)))), value: value,
			style: func(counts ops.StateCounts) func(...string) string {
				if value(counts) == 0 {
					return m.theme.dim.Render
				}
				if len(states) == 1 {
					return m.theme.states[states[0]].Render
				}
				return m.theme.title.UnsetBold().Render
			}}
	}
	used := slices.DeleteFunc(slices.Clone(formStates), func(state rivertype.JobState) bool { return all[state] == 0 })
	widest := 0
	for _, row := range rows {
		width := ansi.StringWidth(clean(row.name))
		if row.cell.queue != nil && row.cell.queue.PausedAt != nil {
			width += len(pausedMark)
		}
		widest = max(widest, width, len(name))
	}
	nameWidth := min(widest, max(m.width/3, 12))

	// what doesn't fit is summed, so a row still adds up
	var columns []countColumn
	room := 0
	for shown := len(used); ; shown-- {
		columns = []countColumn{column("total", rivertype.JobStates()...)}
		for _, state := range used[:shown] {
			columns = append(columns, column(string(state), state))
		}
		if shown > 0 && shown < len(used) {
			columns = append(columns, column("other", used[shown:]...))
		}
		room = m.width - 2 - nameWidth
		for _, c := range columns {
			room -= c.width + 2
		}
		if room >= 0 || shown == 0 {
			break
		}
	}
	nameWidth = min(widest, nameWidth+max(room, 0))

	header := "  " + pad(name, nameWidth)
	for _, c := range columns {
		header += "  " + padLeft(c.name, c.width)
	}
	var body []dashRow
	for _, row := range rows {
		cell := row.cell
		cell.plain = row.label(nameWidth)
		cell.styled = cell.plain
		if cell.queue != nil && cell.queue.PausedAt != nil {
			cell.styled = m.theme.warn.Render(cell.plain)
		}
		for _, c := range columns {
			value := "  " + padLeft(number(c.value(row.states)), c.width)
			cell.plain += value
			cell.styled += c.style(row.states)(value)
		}
		body = append(body, dashRow{cells: []dashCell{cell}})
	}
	return header, body
}

func padLeft(s string, width int) string {
	return strings.Repeat(" ", max(width-ansi.StringWidth(s), 0)) + s
}

type queuePopup struct {
	scroller
	name   string
	resume bool
}

type switching struct {
	name   string
	resume bool
}

type queueMsg struct {
	switching
	err error
}

func (s switching) progress() string {
	doing := "Pausing"
	if s.resume {
		doing = "Resuming"
	}
	return doing + " " + quote(clean(s.name)) + "… ctrl+c quits without waiting"
}

func (s switching) unanswered() string {
	state := "paused"
	if s.resume {
		state = "resumed"
	}
	return "quit before the database answered, so queue " + quote(clean(s.name)) + " may not be " + state
}

func (p *queuePopup) press(m *model, msg tea.KeyPressMsg) tea.Cmd {
	switch key := msg.String(); key {
	case "y", "Y":
		if p.ended {
			m.popup = nil
			return m.switchQueue(p.name, p.resume)
		}
	case "n", "N", "q", "esc":
		m.popup = nil
	default:
		p.scroll(key)
	}
	return nil
}

func (p *queuePopup) view(m *model, _ int) popupView {
	verb, effect := "Pause", "Jobs already running finish. The rest wait until it's resumed."
	if p.resume {
		verb, effect = "Resume", "Its waiting jobs start running again."
	}
	key := m.theme.key.Render
	return popupView{
		title:  verb + " this queue?",
		lines:  []string{clean(p.name), "", effect},
		answer: key("y") + " " + strings.ToLower(verb),
		footer: key("n") + " leave alone",
	}
}

func (m *model) switchQueue(name string, resume bool) tea.Cmd {
	change := switching{name, resume}
	m.switching = &change
	m.status = status{}
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(m.ctx, loadTimeout)
		defer cancel()
		apply := m.src.PauseQueue
		if resume {
			apply = m.src.ResumeQueue
		}
		return queueMsg{change, apply(ctx, name)}
	}
}

func (m *model) queueSwitched(msg queueMsg) tea.Cmd {
	m.switching = nil
	m.dash.stale = true
	verb, done := "pause", "Paused"
	if msg.resume {
		verb, done = "resume", "Resumed"
	}
	switch {
	case errors.Is(msg.err, ops.ErrNotFound):
		m.say(toneBad, "Can't %s %s: River has no record of that queue, only its jobs.", verb, quote(msg.name))
	case msg.err != nil:
		m.say(toneBad, "Can't %s the queue: %v", verb, msg.err)
	default:
		m.say(toneGood, "%s queue %s.", done, quote(msg.name))
	}
	if m.onDashboard() {
		return m.reload()
	}
	return nil
}
