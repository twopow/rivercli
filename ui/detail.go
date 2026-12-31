package ui

import (
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/riverqueue/river/rivertype"

	"github.com/twopow/rivercli/internal/jobtext"
	"github.com/twopow/rivercli/internal/text"
)

type jobDetail struct {
	id     int64
	job    *rivertype.JobRow
	gone   bool
	at     time.Time
	lines  []string
	offset int
}

func (d *jobDetail) show(job *rivertype.JobRow, gone bool) {
	d.gone = gone
	if job != nil {
		d.job = job
	}
}

func (d *jobDetail) layout(m *model) {
	const indent = "  "
	if d.job == nil {
		d.lines = []string{"", m.theme.dim.Render(indent + "Loading…")}
		if d.gone {
			d.lines[1] = indent + "This job no longer exists."
		}
		return
	}
	var lines []string
	block := func(prefix, body string) {
		body = strings.ReplaceAll(plain(text.Block(body)), "\t", "    ")
		for line := range strings.Lines(strings.Trim(body, "\n") + "\n") {
			wrapped := ansi.Hardwrap(strings.TrimSuffix(line, "\n"), m.width-len(prefix), true)
			for part := range strings.SplitSeq(wrapped, "\n") {
				lines = append(lines, prefix+part)
			}
		}
	}
	section := func(title string) { lines = append(lines, "", m.theme.header.Render(title)) }

	for _, field := range jobtext.Fields(d.job) {
		value := ansi.Truncate(plain(field.Value), m.width-16, "…")
		if field.Name == jobtext.StateField {
			value = m.theme.states[d.job.State].Render(value)
		}
		lines = append(lines, m.theme.header.Render(pad(field.Name, 14))+indent+value)
	}
	section("Arguments")
	block(indent, jobtext.JSON(d.job.EncodedArgs))
	for _, attempt := range slices.Backward(d.job.Errors) {
		section(jobtext.ErrorTitle(attempt))
		block(indent, attempt.Error)
		if attempt.Trace != "" {
			lines = append(lines, indent+m.theme.dim.Render("Trace"))
			block(indent+indent, attempt.Trace)
		}
	}
	section("Metadata")
	block(indent, jobtext.JSON(d.job.Metadata))
	d.lines = lines
	d.scroll(0, m.bodyHeight())
}

func (d *jobDetail) scroll(by, height int) {
	d.offset = max(min(d.offset+by, len(d.lines)-height), 0)
}

func (m *model) pressDetail(key string) tea.Cmd {
	d, height := m.detail, m.bodyHeight()
	switch key {
	case "esc", "backspace", "left", "h", "enter":
		m.detail = nil
		return m.arrive()
	case "up", "k":
		d.scroll(-1, height)
	case "down", "j":
		d.scroll(1, height)
	case "pgup", "ctrl+b":
		d.scroll(-height, height)
	case "pgdown", "ctrl+f", "space":
		d.scroll(height, height)
	case "home", "g":
		d.offset = 0
	case "end", "G":
		d.scroll(len(d.lines), height)
	}
	return nil
}

func (m *model) viewDetail() []string {
	d := m.detail
	return d.lines[d.offset:min(d.offset+m.bodyHeight(), len(d.lines))]
}
