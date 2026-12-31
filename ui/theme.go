package ui

import (
	"charm.land/lipgloss/v2"
	"github.com/riverqueue/river/rivertype"
)

type theme struct {
	title, dim, header   lipgloss.Style
	cursor, marked       lipgloss.Style
	good, bad, warn, key lipgloss.Style
	border               lipgloss.Style
	states               map[rivertype.JobState]lipgloss.Style
}

const (
	themeTerminal = "terminal"
	themeDark     = "dark"
	themeLight    = "light"
	themeMono     = "mono"
)

// the first is the default
var themeNames = []string{themeTerminal, themeDark, themeLight, themeMono}

var themeHints = map[string]string{
	themeTerminal: "The terminal's own 16 colors.",
	themeDark:     "For a dark background.",
	themeLight:    "For a light background.",
	themeMono:     "No color.",
}

func newTheme(name string) theme {
	switch name {
	case themeDark:
		return colored(palette{
			red: "#ff7b72", green: "#7ee787", yellow: "#e3b341", purple: "#d2a8ff", cyan: "#56d4dd",
			dim: "#949494", cursor: "#264f78", onCursor: "#ffffff",
		})
	case themeLight:
		return colored(palette{
			red: "#cf222e", green: "#1a7f37", yellow: "#7d4e00", purple: "#8250df", cyan: "#0a6c74",
			dim: "#626262", cursor: "#0550ae", onCursor: "#ffffff",
		})
	case themeMono:
		plain := lipgloss.NewStyle()
		bold := plain.Bold(true)
		return theme{
			title: bold, dim: plain.Faint(true), header: bold, cursor: plain.Reverse(true),
			marked: bold, good: plain, bad: bold, warn: bold, key: bold, border: plain,
		}
	default:
		return colored(palette{red: "1", green: "2", yellow: "3", purple: "5", cyan: "6"})
	}
}

// an empty dim or cursor uses the terminal's own faint or reversed text
type palette struct {
	red, green, yellow, purple, cyan string
	dim, cursor, onCursor            string
}

func colored(p palette) theme {
	base := lipgloss.NewStyle()
	color := func(c string) lipgloss.Style { return base.Foreground(lipgloss.Color(c)) }
	t := theme{
		title:  base.Bold(true),
		dim:    base.Faint(true),
		header: base.Bold(true),
		cursor: base.Reverse(true),
		marked: color(p.cyan).Bold(true),
		good:   color(p.green),
		bad:    color(p.red).Bold(true),
		warn:   color(p.yellow).Bold(true),
		key:    color(p.cyan),
		border: color(p.cyan),
		states: map[rivertype.JobState]lipgloss.Style{
			rivertype.JobStateCancelled: color(p.purple),
			rivertype.JobStateCompleted: color(p.green),
			rivertype.JobStateDiscarded: color(p.red),
			rivertype.JobStateRetryable: color(p.yellow),
			rivertype.JobStateRunning:   color(p.cyan),
		},
	}
	if p.dim != "" {
		t.dim = color(p.dim)
	}
	if p.cursor != "" {
		t.cursor = color(p.onCursor).Background(lipgloss.Color(p.cursor))
	}
	return t
}
