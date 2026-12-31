package commands

import (
	"context"
	"io"
	"strconv"

	"github.com/riverqueue/river/rivertype"

	"github.com/twopow/rivercli/internal/jobtext"
	"github.com/twopow/rivercli/ops"
)

type CountsCmd struct {
	JSON bool `name:"json" help:"Print one JSON object."`
}

func (c *CountsCmd) Run(ctx context.Context, env *Env) error {
	overview, err := env.Ops.Overview(ctx, ops.OverviewParams{})
	if err != nil {
		return err
	}
	if c.JSON {
		return writeJSON(env.Stdout, newCountsJSON(overview))
	}
	out := newOutput(env)
	if out.terminal {
		return showCounts(out, overview)
	}
	return writeCounts(out, overview)
}

func writeCounts(out output, overview *ops.Overview) error {
	var rows [][]cell
	add := func(values ...string) {
		row := make([]cell, len(values))
		for i, value := range values {
			row[i] = plain(value)
		}
		rows = append(rows, row)
	}
	for _, state := range rivertype.JobStates() {
		add("state", string(state), formatCount(overview.States[state]))
	}
	add("state", "total", formatCount(overview.States.Total()))
	breakdown := func(section, name string, states ops.StateCounts) {
		for _, state := range rivertype.JobStates() {
			if states[state] > 0 {
				add(section, name, string(state), formatCount(states[state]))
			}
		}
		add(section, name, "total", formatCount(states.Total()))
	}
	for _, queue := range overview.Queues {
		breakdown("queue", queue.Name, queue.States)
	}
	for _, kind := range overview.Kinds {
		breakdown("kind", kind.Kind, kind.States)
	}
	for _, top := range overview.TopErrors {
		add("error", formatCount(top.Count), jobtext.Time(top.LatestAt), top.Error)
	}
	if job := overview.OldestWaiting; job != nil {
		add("oldest_waiting", strconv.FormatInt(job.ID, 10), jobtext.Time(job.Since), job.Kind, job.Queue)
	}
	return (&table{out: out}).write(rows)
}

func showCounts(out output, overview *ops.Overview) error {
	var states []rivertype.JobState
	for _, state := range rivertype.JobStates() {
		if overview.States[state] > 0 {
			states = append(states, state)
		}
	}
	breakdown := func(name cell, counts ops.StateCounts) []cell {
		row := []cell{name, plain(formatCount(counts.Total()))}
		for _, state := range states {
			row = append(row, plain(formatCount(counts[state])))
		}
		return row
	}
	header := func(name string) []string {
		names := []string{name, "total"}
		for _, state := range states {
			names = append(names, string(state))
		}
		return names
	}

	queues := [][]cell{breakdown(cell{"every queue", bold}, overview.States)}
	for _, queue := range overview.Queues {
		name := plain(queue.Name)
		if queue.PausedAt != nil {
			name = cell{queue.Name + " (paused)", "33"}
		}
		queues = append(queues, breakdown(name, queue.States))
	}
	var kinds, topErrors, oldest [][]cell
	for _, kind := range overview.Kinds {
		kinds = append(kinds, breakdown(plain(kind.Kind), kind.States))
	}
	for _, top := range overview.TopErrors {
		topErrors = append(topErrors, []cell{plain(formatCount(top.Count)), plain(jobtext.Time(top.LatestAt)), plain(top.Error)})
	}
	if job := overview.OldestWaiting; job != nil {
		age := overview.At.Sub(job.Since).Truncate(1e9).String()
		oldest = [][]cell{{plain(strconv.FormatInt(job.ID, 10)), plain(age), plain(job.Kind), plain(job.Queue)}}
	}

	first := true
	for _, section := range []struct {
		header []string
		rows   [][]cell
	}{
		{header("QUEUE"), queues},
		{header("KIND"), kinds},
		{[]string{"FAILED", "LATEST", "ERROR, LAST 24 HOURS"}, topErrors},
		{[]string{"OLDEST WAITING", "OVERDUE", "KIND", "QUEUE"}, oldest},
	} {
		if len(section.rows) == 0 {
			continue
		}
		if !first {
			if _, err := io.WriteString(out.w, "\n"); err != nil {
				return err
			}
		}
		first = false
		if err := (&table{out: out, header: section.header}).write(section.rows); err != nil {
			return err
		}
	}
	return nil
}

func formatCount(n int64) string { return strconv.FormatInt(n, 10) }
