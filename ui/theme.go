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

func defaultTheme() theme {
	plain := lipgloss.NewStyle()
	color := func(c string) lipgloss.Style { return plain.Foreground(lipgloss.Color(c)) }
	return theme{
		title:  plain.Bold(true),
		dim:    plain.Faint(true),
		header: plain.Bold(true),
		cursor: plain.Reverse(true),
		marked: color("6").Bold(true),
		good:   color("2"),
		bad:    color("1").Bold(true),
		warn:   color("3").Bold(true),
		key:    color("6"),
		border: color("6"),
		states: map[rivertype.JobState]lipgloss.Style{
			rivertype.JobStateCancelled: color("5"),
			rivertype.JobStateCompleted: color("2"),
			rivertype.JobStateDiscarded: color("1"),
			rivertype.JobStateRetryable: color("3"),
			rivertype.JobStateRunning:   color("6"),
		},
	}
}
