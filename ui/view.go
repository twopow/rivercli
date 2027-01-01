package ui

import (
	"strconv"
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/twopow/rivercli/internal/text"
)

// title, filter, status and hints
const chromeHeight = 4

func (m *model) bodyHeight() int { return m.height - chromeHeight }

func (m *model) View() tea.View {
	view := tea.NewView(m.render())
	view.AltScreen = true
	return view
}

func (m *model) render() string {
	if m.width == 0 || m.height == 0 {
		return ""
	}
	if m.tooSmall() {
		lines := strings.Split(ansi.Hardwrap("Too small. Needs "+strconv.Itoa(minWidth)+"x"+strconv.Itoa(minHeight)+".", m.width, false), "\n")
		return strings.Join(lines[:min(len(lines), m.height)], "\n")
	}

	var body []string
	switch {
	case m.detail != nil:
		body = m.viewDetail()
	case m.home:
		body = m.viewDashboard()
	default:
		body = m.viewList()
	}
	lines := append([]string{m.viewTitle(), m.theme.dim.Render(m.fit(m.viewSubtitle()))}, body...)
	for len(lines) < m.height-2 {
		lines = append(lines, "")
	}
	lines = append(lines, m.viewStatus(), m.viewHints())
	screen := strings.Join(lines, "\n")
	if m.popup == nil {
		return screen
	}

	box := drawPopup(m, m.popup)
	x := max((m.width-lipgloss.Width(box))/2, 0)
	y := max((m.height-lipgloss.Height(box))/2, 0)
	layers := lipgloss.NewCompositor(lipgloss.NewLayer(screen), lipgloss.NewLayer(box).X(x).Y(y).Z(1))
	return lipgloss.NewCanvas(m.width, m.height).Compose(layers).Render()
}

func (m *model) fit(s string) string { return ansi.Truncate(s, m.width, "…") }

func (m *model) viewTitle() string {
	left := "  "
	switch {
	case m.detail != nil:
		left += "job " + number64(m.detail.id)
		if m.detail.gone && m.detail.job != nil {
			left += "  " + m.theme.bad.Render("deleted, this is the last known state")
		}
	case m.home:
		left += "dashboard"
	default:
		left += "page " + number(len(m.list.anchors)+1)
		if m.list.more {
			left += ", more after it"
		}
	}
	if n := len(m.selected); n > 0 {
		left += "  " + m.theme.marked.Render(number(n)+" selected")
	}
	at := m.list.at
	switch {
	case m.detail != nil:
		at = m.detail.at
	case m.home:
		at = m.dash.at
	}
	right := ""
	if !at.IsZero() {
		right = m.theme.dim.Render(at.Local().Format("15:04:05"))
	}
	room := m.width - ansi.StringWidth(left)
	if fits := room - ansi.StringWidth(right) - 2; fits > 0 {
		room = fits
	} else {
		right = ""
	}
	left = m.theme.title.Render(ansi.Truncate(m.name, max(room, 1), "…")) + left
	if right == "" {
		return m.fit(left)
	}
	return left + strings.Repeat(" ", m.width-ansi.StringWidth(left)-ansi.StringWidth(right)) + right
}

func (m *model) viewSubtitle() string {
	if d := m.detail; d != nil {
		if hidden := len(d.lines) - d.offset - m.bodyHeight(); hidden > 0 {
			return count(hidden, "more line") + " below"
		}
		return "end"
	}
	if m.home {
		return m.describeDashboard()
	}
	return describe(m.filter)
}

func (m *model) viewStatus() string {
	switch {
	case m.running != nil && m.quitting:
		return m.theme.warn.Render(m.fit("Finishing the current batch, then quitting. ctrl+c quits now"))
	case m.switching != nil:
		return m.theme.warn.Render(m.fit(m.switching.progress()))
	case m.running != nil:
		return m.theme.warn.Render(m.fit(m.running.progress()))
	case m.match != nil:
		if m.home || m.detail != nil {
			return m.fit("Selecting everything that matches…")
		}
		return m.fit("Selecting everything that matches… u stops")
	}
	line := m.fit(m.status.text)
	switch m.status.tone {
	case toneGood:
		return m.theme.good.Render(line)
	case toneBad:
		return m.theme.bad.Render(line)
	default:
		return line
	}
}

func (m *model) viewHints() string {
	if m.load.err != nil {
		return m.theme.bad.Render(m.fit("Can't refresh, still trying: " + clean(m.load.err.Error())))
	}
	hints := [][2]string{
		{"?", "help"}, {"q", "quit"}, {"/", "search"}, {"space", "select"}, {"A", "all"}, {"r", "requeue"}, {"c", "cancel"},
		{"a", "page"}, {"f", "filter"}, {"enter", "open"}, {"tab", "dashboard"}, {"s", "settings"}, {"e", "command"},
	}
	switch {
	case m.detail != nil:
		hints = [][2]string{{"?", "help"}, {"q", "quit"}, {"esc", "back"}, {"r", "requeue"}, {"c", "cancel"}, {"e", "command"}}
	case m.home:
		hints = [][2]string{
			{"?", "help"}, {"q", "quit"}, {"enter", "open"}, {"/", "search"}, {"tab", "jobs"},
			{"p", "pause or resume"}, {"s", "settings"}, {"f", "filter"}, {"e", "command"},
		}
	}
	line := ""
	for _, hint := range hints {
		next := m.theme.key.Render(hint[0]) + " " + hint[1]
		if line != "" {
			next = "  " + next
		}
		if ansi.StringWidth(line+next) > m.width {
			break
		}
		line += next
	}
	return line
}

func clean(s string) string { return plain(text.Line(s)) }

// enough of a job's error to fill width, zero width marks included
func cleanStart(s string, width int) string { return plain(text.LineStart(s, 4*width)) }

func pad(s string, width int) string {
	s = ansi.Truncate(s, width, "…")
	return s + strings.Repeat(" ", max(width-ansi.StringWidth(s), 0))
}

func number64(n int64) string { return strconv.FormatInt(n, 10) }

func number[T int | int64](n T) string {
	s := strconv.FormatInt(int64(n), 10)
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	return s
}

func count(n int, noun string) string {
	if n != 1 {
		noun += "s"
	}
	return number(n) + " " + noun
}
