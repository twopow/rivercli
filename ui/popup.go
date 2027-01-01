package ui

import (
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

type popup interface {
	press(m *model, msg tea.KeyPressMsg) tea.Cmd
	view(m *model, width int) popupView
	scrolled() *scroller
}

type popupView struct {
	title string
	lines []string
	// the key that goes ahead, offered once every line has been on screen
	answer string
	footer string
	// whole rows without sides, so that selecting one with the mouse takes only its text;
	// an entry in lines that doesn't fit is left out, since part of a command is another one
	bare bool
	// keep the focus line in sight instead of scrolling freely
	follow bool
	focus  int
}

type scroller struct {
	offset, room int
	// lines from the top that have all been on screen, at this width
	seen, width int
	// every line has been
	ended bool
}

func (s *scroller) scrolled() *scroller { return s }

func (s *scroller) scroll(key string) {
	switch key {
	case "up", "k":
		s.offset--
	case "down", "j":
		s.offset++
	case "pgup":
		s.offset -= s.room
	case "pgdown", "space":
		s.offset += s.room
	case "home", "g":
		s.offset = 0
	}
}

type textPopup struct {
	scroller
	title string
	lines []string
}

func (p *textPopup) press(m *model, msg tea.KeyPressMsg) tea.Cmd {
	switch key := msg.String(); key {
	case "esc", "q", "enter":
		m.popup = nil
	default:
		p.scroll(key)
	}
	return nil
}

func (p *textPopup) view(m *model, _ int) popupView {
	return popupView{title: p.title, lines: p.lines, footer: m.theme.key.Render("esc") + " close"}
}

func helpLines(t theme) []string {
	var lines []string
	for _, item := range [][2]string{
		{"tab", "switch between dashboard and jobs"},
		{"/", "search errors of failed jobs"},
		{"f", "filter by state, kind or queue"},
		{"x", "clear the filters"},
		{"", ""},
		{"space", "select or unselect a job"},
		{"a", "select or unselect this page"},
		{"A", "select everything that matches"},
		{"u", "unselect everything"},
		{"", ""},
		{"r", "requeue the selection or current job"},
		{"c", "cancel the selection or current job"},
		{"m", "show the last result in full"},
		{"", ""},
		{"p", "pause or resume a queue, on the dashboard"},
		{"", ""},
		{"enter", "open what the cursor is on"},
		{"esc", "dismiss a message, or go back"},
		{"up down", "move, or k j"},
		{"left right", "change page, or h l"},
		{"g G", "first page, last row"},
		{"", ""},
		{"s", "settings: theme and refresh rate"},
		{"e", "show this search as a command"},
		{"ctrl+r", "refresh now"},
		{"q", "quit"},
	} {
		lines = append(lines, t.key.Render(pad(item[0], 12))+item[1])
	}
	return lines
}

type commandPopup struct {
	scroller
	commands []shownCommand
}

type shownCommand struct {
	name string
	// quoted for a shell, which can take a line break between any two
	parts []string
}

func (c shownCommand) String() string { return strings.Join(c.parts, " ") }

func newCommandPopup(m *model) *commandPopup {
	p := &commandPopup{}
	add := func(name string, flags ...string) {
		p.commands = append(p.commands, shownCommand{name, slices.Concat(m.command, []string{name}, flags)})
	}
	switch {
	case m.detail != nil:
		add("jobs show", number64(m.detail.id))
	case m.home:
		add("counts")
	default:
		flags := filterFlags(m.filter)
		add("jobs list", flags...)
		if len(flags) > 0 {
			add("jobs retry", flags...)
			add("jobs cancel", flags...)
		}
	}
	return p
}

func (p *commandPopup) press(m *model, msg tea.KeyPressMsg) tea.Cmd {
	switch key := msg.String(); key {
	case "esc", "q", "enter":
		m.popup = nil
	case "1", "2", "3":
		if i := int(key[0] - '1'); i < len(p.commands) {
			m.popup = nil
			m.say(toneInfo, "Sent to the clipboard, if this terminal allows it.")
			return tea.SetClipboard(p.commands[i].String())
		}
	default:
		p.scroll(key)
	}
	return nil
}

func (p *commandPopup) view(m *model, _ int) popupView {
	t := m.theme
	view := popupView{
		title:  "The same as a command",
		bare:   true,
		footer: t.key.Render("1") + " to " + t.key.Render(number(len(p.commands))) + " copy   " + t.key.Render("esc") + " close",
	}
	if len(p.commands) == 1 {
		view.footer = t.key.Render("1") + " copy   " + t.key.Render("esc") + " close"
	}
	for i, command := range p.commands {
		if i > 0 {
			view.lines = append(view.lines, "")
		}
		view.lines = append(view.lines, t.key.Render(number(i+1))+" "+command.name)
		lines := shellLines(command.parts, m.width)
		shown, orCopy := strings.Join(lines, "\n"), ", or press "+number(i+1)+" to copy it."
		if lines == nil {
			shown = t.warn.Render("Too wide to show in one piece. Widen the window" + orCopy)
		} else if len(lines) > popupRoom(m) {
			shown = t.warn.Render("Too tall to show whole. Enlarge the window" + orCopy)
		}
		view.lines = append(view.lines, shown)
	}
	if len(p.commands) > 1 {
		view.lines = append(view.lines, "", "Retry and cancel only act with --yes.")
	}
	return view
}

func popupRoom(m *model) int {
	const edges = 5
	return max(m.height-edges, 1)
}

func drawPopup(m *model, p popup) string {
	t, width := m.theme, m.width
	const sides = 4
	inner := min(width-sides, 76)
	view := p.view(m, inner)
	if view.bare {
		inner = width
	}

	var lines []string
	var entries []int
	focus := 0
	for i, line := range view.lines {
		if i == view.focus {
			focus = len(lines)
		}
		for row := range strings.SplitSeq(ansi.Wrap(line, inner, " "), "\n") {
			lines, entries = append(lines, row), append(entries, i)
		}
	}
	s, room := p.scrolled(), popupRoom(m)
	s.room = room
	if view.follow {
		s.offset = min(max(s.offset, focus-room+1), focus)
	}
	s.offset = max(min(s.offset, len(lines)-room), 0)
	end := min(s.offset+room, len(lines))
	shown := lines[s.offset:end]
	if view.bare {
		for i, entry := range entries[s.offset:end] {
			if s.offset > 0 && entry == entries[s.offset-1] || end < len(lines) && entry == entries[end] {
				shown[i] = t.dim.Render("…")
			}
		}
	}
	if s.width != inner {
		s.seen, s.width = 0, inner
	}
	if s.offset <= s.seen {
		s.seen = max(s.seen, s.offset+room)
	}
	s.ended = s.ended || s.seen >= len(lines)
	footer := view.footer
	if view.answer != "" && s.ended {
		footer = view.answer + "   " + footer
	}
	if len(shown) < len(lines) && !view.follow {
		footer += "   " + t.key.Render("↑↓") + " scroll"
	}

	content := append(append([]string{t.title.Render(view.title)}, shown...), footer)
	box := 0
	for i, line := range content {
		content[i] = ansi.Truncate(line, inner, "…")
		box = max(box, ansi.StringWidth(content[i]))
	}
	if view.bare {
		for i, line := range content {
			content[i] = pad(line, width)
		}
		rule := t.border.Render(strings.Repeat("─", width))
		return rule + "\n" + strings.Join(slices.Insert(content, len(content)-1, rule), "\n") + "\n" + rule
	}
	var b strings.Builder
	side := t.border.Render("│")
	b.WriteString(t.border.Render("╭" + strings.Repeat("─", box+2) + "╮"))
	for i, line := range content {
		if i == len(content)-1 {
			b.WriteString("\n" + t.border.Render("├"+strings.Repeat("─", box+2)+"┤"))
		}
		b.WriteString("\n" + side + " " + pad(line, box) + " " + side)
	}
	b.WriteString("\n" + t.border.Render("╰"+strings.Repeat("─", box+2)+"╯"))
	return b.String()
}
