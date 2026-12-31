package jobtext

import (
	"slices"

	"github.com/riverqueue/river/rivertype"

	"github.com/twopow/rivercli/ops"
)

// States has the failed ones first, since they're what an operator looks for.
var States = []rivertype.JobState{
	rivertype.JobStateRetryable, rivertype.JobStateDiscarded,
	rivertype.JobStateAvailable, rivertype.JobStateScheduled,
	rivertype.JobStatePending, rivertype.JobStateRunning,
	rivertype.JobStateCompleted, rivertype.JobStateCancelled,
}

const PausedMark = " (paused)"

type CountColumn struct {
	Name   string
	Width  int
	States []rivertype.JobState
}

func (c CountColumn) Sum(counts ops.StateCounts) int64 {
	var sum int64
	for _, state := range c.States {
		sum += counts[state]
	}
	return sum
}

// CountColumns lays out a table of names, up to widest, and their counts by state. The
// states that don't fit in width are summed, so a row still adds up to its total.
func CountColumns(all ops.StateCounts, widest, width int, format func(int64) string) (int, []CountColumn) {
	const gap = 2
	column := func(name string, states ...rivertype.JobState) CountColumn {
		c := CountColumn{Name: name, States: states}
		c.Width = max(len(name), len(format(c.Sum(all))))
		return c
	}
	used := slices.DeleteFunc(slices.Clone(States), func(state rivertype.JobState) bool { return all[state] == 0 })
	nameWidth := min(widest, max(width/3, 12))
	for shown := len(used); ; shown-- {
		columns := []CountColumn{column("total", States...)}
		for _, state := range used[:shown] {
			columns = append(columns, column(string(state), state))
		}
		if shown > 0 && shown < len(used) {
			columns = append(columns, column("other", used[shown:]...))
		}
		room := width - nameWidth
		for _, c := range columns {
			room -= c.Width + gap
		}
		if room >= 0 || shown == 0 {
			return min(widest, nameWidth+max(room, 0)), columns
		}
	}
}
