package commands

import (
	"cmp"
	"context"
	"io"
	"math"
	"strconv"

	"github.com/riverqueue/river/rivertype"

	"github.com/twopow/rivercli/internal/jobtext"
	"github.com/twopow/rivercli/internal/text"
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

type countRow struct {
	name cell
	// after the name, however little of that fits
	mark   string
	states ops.StateCounts
}

func countSection(out output, name string, counts []countRow, all ops.StateCounts) section {
	widest := len(name)
	for i, row := range counts {
		counts[i].name.text = text.Line(row.name.text)
		widest = max(widest, text.Width(counts[i].name.text+row.mark))
	}
	width := cmp.Or(out.width, math.MaxInt32)
	nameWidth, columns := jobtext.CountColumns(all, min(widest, maxColumnWidth), width, formatCount)

	s := section{header: []string{name}}
	for _, c := range columns {
		s.header = append(s.header, c.Name)
	}
	for _, row := range counts {
		label := text.Truncate(row.name.text, nameWidth-text.Width(row.mark)) + row.mark
		cells := []cell{{label, row.name.color}}
		for _, c := range columns {
			cells = append(cells, plain(formatCount(c.Sum(row.states))))
		}
		s.rows = append(s.rows, cells)
	}
	return s
}

type section struct {
	header []string
	rows   [][]cell
}

func showCounts(out output, overview *ops.Overview) error {
	queues := []countRow{{name: cell{"every queue", bold}, states: overview.States}}
	for _, queue := range overview.Queues {
		row := countRow{name: plain(queue.Name), states: queue.States}
		if queue.PausedAt != nil {
			row.name.color, row.mark = "33", jobtext.PausedMark
		}
		queues = append(queues, row)
	}
	var kinds []countRow
	for _, kind := range overview.Kinds {
		kinds = append(kinds, countRow{name: plain(kind.Kind), states: kind.States})
	}
	var topErrors, oldest [][]cell
	for _, top := range overview.TopErrors {
		topErrors = append(topErrors, []cell{plain(formatCount(top.Count)), plain(jobtext.Time(top.LatestAt)), plain(top.Error)})
	}
	if job := overview.OldestWaiting; job != nil {
		age := overview.At.Sub(job.Since).Truncate(1e9).String()
		oldest = [][]cell{{plain(strconv.FormatInt(job.ID, 10)), plain(age), plain(job.Kind), plain(job.Queue)}}
	}

	first := true
	for _, section := range []section{
		countSection(out, "QUEUE", queues, overview.States),
		countSection(out, "KIND", kinds, overview.States),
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
