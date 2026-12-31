package commands

import (
	"bytes"
	"io"
	"strings"
	"time"

	"github.com/riverqueue/river/rivertype"
	"golang.org/x/term"

	"github.com/twopow/rivercli/internal/text"
)

const maxColumnWidth = 40

type output struct {
	w        io.Writer
	terminal bool
	color    bool
	// zero means unknown, so nothing is cut
	width int
}

func newOutput(env *Env) output {
	out := output{w: env.Stdout}
	file, ok := env.Stdout.(interface{ Fd() uintptr })
	if !ok || !term.IsTerminal(int(file.Fd())) {
		return out
	}
	out.terminal = true
	out.color = !env.NoColor
	if width, _, err := term.GetSize(int(file.Fd())); err == nil {
		out.width = width
	}
	return out
}

func (o output) paint(s, color string) string {
	if !o.color || color == "" || s == "" {
		return s
	}
	return "\x1b[" + color + "m" + s + "\x1b[0m"
}

type cell struct {
	text  string
	color string
}

func plain(s string) cell { return cell{text: s} }

const bold = "1"

func stateCell(state rivertype.JobState) cell {
	return cell{string(state), stateColors[state]}
}

var stateColors = map[rivertype.JobState]string{
	rivertype.JobStateCancelled: "35",
	rivertype.JobStateCompleted: "32",
	rivertype.JobStateDiscarded: "31",
	rivertype.JobStateRetryable: "33",
	rivertype.JobStateRunning:   "36",
}

// tab-separated without a header, unless it's going to a terminal
type table struct {
	out    output
	header []string
	widths []int
}

func (t *table) write(rows [][]cell) error {
	if len(rows) == 0 {
		return nil
	}
	if t.out.terminal && t.widths == nil {
		t.widths = make([]int, len(t.header))
		header := make([]cell, len(t.header))
		for i, name := range t.header {
			header[i] = cell{name, bold}
		}
		rows = append([][]cell{header}, rows...)
	}
	for _, row := range rows {
		for i := range row {
			row[i].text = text.Line(row[i].text)
			if t.out.terminal {
				t.widths[i] = max(t.widths[i], min(text.Width(row[i].text), maxColumnWidth))
			}
		}
	}
	var b bytes.Buffer
	for _, row := range rows {
		if t.out.terminal {
			t.align(&b, row)
		} else {
			for i, cell := range row {
				if i > 0 {
					b.WriteByte('\t')
				}
				b.WriteString(cell.text)
			}
		}
		b.WriteByte('\n')
	}
	_, err := t.out.w.Write(b.Bytes())
	return err
}

func (t *table) align(b *bytes.Buffer, row []cell) {
	const gap = 2
	used, pending := 0, 0
	for i, cell := range row {
		value := cell.text
		last := i == len(row)-1
		if !last {
			value = text.Truncate(value, t.widths[i])
		}
		if t.out.width > 0 {
			value = text.Truncate(value, t.out.width-used-pending)
		}
		if value != "" {
			b.WriteString(strings.Repeat(" ", pending))
			b.WriteString(t.out.paint(value, cell.color))
			used += pending + text.Width(value)
			pending = 0
		}
		pending += t.widths[i] - text.Width(value) + gap
	}
}

func formatTime(t time.Time) string { return t.UTC().Format(time.RFC3339) }

func formatOptionalTime(t *time.Time) string {
	if t == nil {
		return "-"
	}
	return formatTime(*t)
}
