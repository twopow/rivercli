package commands

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"

	"github.com/riverqueue/river/rivertype"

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
		return func(jobs []*rivertype.JobRow) error { return writeIDs(env.Stdout, jobs) }
	default:
		table := &table{
			out:    newOutput(env),
			header: []string{"ID", "STATE", "KIND", "QUEUE", "ATTEMPT", "CREATED", "ERROR"},
		}
		return func(jobs []*rivertype.JobRow) error {
			rows := make([][]cell, len(jobs))
			for i, job := range jobs {
				rows[i] = jobRow(job)
			}
			return table.write(rows)
		}
	}
}

// posix's minimum PIPE_BUF; larger pipe writes can be cut mid-id, leaving another job's id
const atomicWrite = 512

func writeIDs(w io.Writer, jobs []*rivertype.JobRow) error {
	var pending []byte
	for _, job := range jobs {
		line := strconv.AppendInt(nil, job.ID, 10)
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

func jobRow(job *rivertype.JobRow) []cell {
	latest := ""
	if n := len(job.Errors); n > 0 {
		latest = job.Errors[n-1].Error
	}
	return []cell{
		plain(strconv.FormatInt(job.ID, 10)), stateCell(job.State), plain(job.Kind), plain(job.Queue),
		plain(attempts(job)), plain(formatTime(job.CreatedAt)), plain(latest),
	}
}

func attempts(job *rivertype.JobRow) string {
	return fmt.Sprintf("%d/%d", job.Attempt, job.MaxAttempts)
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
		return fmt.Errorf("job %d not found", c.ID)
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
	uniqueStates := make([]string, len(job.UniqueStates))
	for i, state := range job.UniqueStates {
		uniqueStates[i] = string(state)
	}
	var b bytes.Buffer
	for _, field := range []struct {
		name  string
		value cell
	}{
		{"ID", plain(strconv.FormatInt(job.ID, 10))},
		{"State", stateCell(job.State)},
		{"Kind", plain(job.Kind)},
		{"Queue", plain(job.Queue)},
		{"Priority", plain(strconv.Itoa(job.Priority))},
		{"Attempt", plain(attempts(job))},
		{"Created", plain(formatTime(job.CreatedAt))},
		{"Scheduled", plain(formatTime(job.ScheduledAt))},
		{"Attempted", plain(formatOptionalTime(job.AttemptedAt))},
		{"Finalized", plain(formatOptionalTime(job.FinalizedAt))},
		{"Attempted by", plain(strings.Join(job.AttemptedBy, ", "))},
		{"Tags", plain(strings.Join(job.Tags, ", "))},
		{"Unique key", plain(hex.EncodeToString(job.UniqueKey))},
		{"Unique states", plain(strings.Join(uniqueStates, ", "))},
	} {
		value := text.Line(field.value.text)
		if value == "" {
			value = "-"
		}
		_, _ = fmt.Fprintf(&b, "%s%s\n", out.paint(fmt.Sprintf("%-15s", field.name+":"), bold), out.paint(value, field.value.color))
	}
	section := func(title, body string) {
		_, _ = fmt.Fprintf(&b, "\n%s\n%s", out.paint(title+":", bold), indent(body, "  "))
	}
	section("Arguments", prettyJSON(job.EncodedArgs))
	section("Metadata", prettyJSON(job.Metadata))
	for _, attempt := range job.Errors {
		section(fmt.Sprintf("Error on attempt %d, %s", attempt.Attempt, formatTime(attempt.At)), attempt.Error)
		if attempt.Trace != "" {
			b.WriteString("  Trace:\n" + indent(attempt.Trace, "    "))
		}
	}
	_, err := out.w.Write(b.Bytes())
	return err
}

func prettyJSON(encoded []byte) string {
	var b bytes.Buffer
	if err := json.Indent(&b, encoded, "", "  "); err != nil {
		return string(encoded)
	}
	return string(escapeUnsafe(b.Bytes()))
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
