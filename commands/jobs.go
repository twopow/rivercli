package commands

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/riverqueue/river/rivertype"

	"github.com/twopow/rivercli/internal/jobtext"
	"github.com/twopow/rivercli/internal/text"
	"github.com/twopow/rivercli/ops"
)

const listPageSize = 1000

type JobsCmd struct {
	List   JobsListCmd   `cmd:"" help:"List jobs, newest first, one per line."`
	Show   JobsShowCmd   `cmd:"" help:"Show one job, with its arguments and every error."`
	Retry  JobsRetryCmd  `cmd:"" help:"Make jobs run again now, by ID or by filter."`
	Cancel JobsCancelCmd `cmd:"" help:"Cancel jobs, by ID or by filter."`
}

type JobsListCmd struct {
	FilterFlags
	Limit int  `help:"Stop after this many jobs. 0 lists them all." default:"0" placeholder:"N"`
	JSON  bool `name:"json" help:"Print one JSON object per line." xor:"format"`
	IDs   bool `name:"ids" help:"Print only IDs, to pipe into retry or cancel." xor:"format"`
}

func (c *JobsListCmd) Validate() error {
	if c.Limit < 0 {
		return errors.New("--limit can't be negative")
	}
	return nil
}

func (c *JobsListCmd) Run(ctx context.Context, env *Env) error {
	if c.IDs && c.Limit == 0 {
		// without the rows, which can hold megabytes of errors each
		refs, err := env.Ops.Match(ctx, c.Filter())
		if err != nil {
			return err
		}
		ids := make([]int64, len(refs))
		for i, ref := range refs {
			ids[i] = ref.ID
		}
		return writeIDs(env.Stdout, ids)
	}
	write := c.writer(env)
	params := ops.ListParams{Filter: c.Filter()}
	for remaining := c.Limit; ; {
		params.Limit = listPageSize
		if c.Limit > 0 {
			params.Limit = min(remaining, listPageSize)
		}
		page, err := env.Ops.List(ctx, params)
		if err != nil {
			return err
		}
		if err := write(page.Jobs); err != nil {
			return err
		}
		remaining -= len(page.Jobs)
		if page.Next == 0 || (c.Limit > 0 && remaining == 0) {
			return nil
		}
		params.Before = page.Next
	}
}

func (c *JobsListCmd) writer(env *Env) func([]*rivertype.JobRow) error {
	switch {
	case c.JSON:
		return func(jobs []*rivertype.JobRow) error {
			values := make([]jobJSON, len(jobs))
			for i, job := range jobs {
				values[i] = newJobJSON(job)
			}
			return writeJSON(env.Stdout, values...)
		}
	case c.IDs:
		return func(jobs []*rivertype.JobRow) error {
			ids := make([]int64, len(jobs))
			for i, job := range jobs {
				ids[i] = job.ID
			}
			return writeIDs(env.Stdout, ids)
		}
	default:
		return jobsTable(newOutput(env))
	}
}

func jobsTable(out output) func([]*rivertype.JobRow) error {
	created := "CREATED"
	if out.terminal {
		created = "AGE"
	}
	table := &table{out: out, header: []string{"ID", "STATE", "KIND", "QUEUE", "ATTEMPT", created, "ERROR"}}
	return func(jobs []*rivertype.JobRow) error {
		rows := make([][]cell, len(jobs))
		for i, job := range jobs {
			created := jobtext.Time(job.CreatedAt)
			if out.terminal {
				created = jobtext.ShortAge(time.Since(job.CreatedAt))
			}
			rows[i] = []cell{
				plain(strconv.FormatInt(job.ID, 10)), stateCell(job.State), plain(job.Kind), plain(job.Queue),
				plain(jobtext.Attempts(job)), plain(created), plain(jobtext.LatestError(job)),
			}
		}
		return table.write(rows)
	}
}

// posix's minimum PIPE_BUF; larger pipe writes can be cut mid-id, leaving another job's id
const atomicWrite = 512

func writeIDs(w io.Writer, ids []int64) error {
	var pending []byte
	for _, id := range ids {
		line := strconv.AppendInt(nil, id, 10)
		line = append(line, '\n')
		if len(pending)+len(line) > atomicWrite {
			if _, err := w.Write(pending); err != nil {
				return err
			}
			pending = pending[:0]
		}
		pending = append(pending, line...)
	}
	if len(pending) == 0 {
		return nil
	}
	_, err := w.Write(pending)
	return err
}

type JobsShowCmd struct {
	ID   int64 `arg:"" help:"Job ID."`
	JSON bool  `name:"json" help:"Print one JSON object, the same as jobs list prints."`
}

func (c *JobsShowCmd) Validate() error {
	if c.ID <= 0 {
		return errors.New("a job ID is a positive number")
	}
	return nil
}

func (c *JobsShowCmd) Run(ctx context.Context, env *Env) error {
	job, err := env.Ops.Get(ctx, c.ID)
	if errors.Is(err, ops.ErrNotFound) {
		return partialError{fmt.Errorf("job %d not found", c.ID)}
	}
	if err != nil {
		return err
	}
	if c.JSON {
		return writeJSON(env.Stdout, newJobJSON(job))
	}
	return showJob(newOutput(env), job)
}

func showJob(out output, job *rivertype.JobRow) error {
	var b bytes.Buffer
	for _, field := range jobtext.Fields(job) {
		color := ""
		if field.Name == jobtext.StateField {
			color = stateColors[job.State]
		}
		_, _ = fmt.Fprintf(&b, "%s%s\n", out.paint(fmt.Sprintf("%-15s", field.Name+":"), bold), out.paint(field.Value, color))
	}
	section := func(title, body string) {
		_, _ = fmt.Fprintf(&b, "\n%s\n%s", out.paint(title+":", bold), indent(body, "  "))
	}
	section("Arguments", jobtext.JSON(job.EncodedArgs))
	section("Metadata", jobtext.JSON(job.Metadata))
	for _, attempt := range job.Errors {
		section(jobtext.ErrorTitle(attempt), attempt.Error)
		if attempt.Trace != "" {
			b.WriteString("  Trace:\n" + indent(attempt.Trace, "    "))
		}
	}
	_, err := out.w.Write(b.Bytes())
	return err
}

// indented so a job's text can't pass for a field
func indent(s, prefix string) string {
	var b strings.Builder
	for line := range strings.Lines(strings.Trim(text.Block(s), "\n") + "\n") {
		if line != "\n" {
			b.WriteString(prefix)
		}
		b.WriteString(line)
	}
	return b.String()
}
