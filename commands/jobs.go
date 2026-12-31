package commands

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/riverqueue/river/rivertype"

	"github.com/twopow/rivercli/internal/text"
	"github.com/twopow/rivercli/ops"
)

const listPageSize = 1000

type JobsCmd struct {
	List JobsListCmd `cmd:"" help:"List jobs, newest first, one per line."`
}

type JobsListCmd struct {
	FilterFlags
	Limit int `help:"Stop after this many jobs. 0 lists them all." default:"0" placeholder:"N"`
}

func (c *JobsListCmd) Validate() error {
	if c.Limit < 0 {
		return errors.New("--limit can't be negative")
	}
	return nil
}

func (c *JobsListCmd) Run(ctx context.Context, env *Env) error {
	out := bufio.NewWriter(env.Stdout)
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
		for _, job := range page.Jobs {
			writeJob(out, job)
		}
		if err := out.Flush(); err != nil {
			return err
		}
		remaining -= len(page.Jobs)
		if page.Next == 0 || (c.Limit > 0 && remaining == 0) {
			return nil
		}
		params.Before = page.Next
	}
}

func writeJob(out *bufio.Writer, job *rivertype.JobRow) {
	latest := ""
	if n := len(job.Errors); n > 0 {
		latest = job.Errors[n-1].Error
	}
	_, _ = fmt.Fprintf(out, "%d\t%s\t%s\t%s\t%d/%d\t%s\t%s\n",
		job.ID, job.State, text.Line(job.Kind), text.Line(job.Queue),
		job.Attempt, job.MaxAttempts, job.CreatedAt.UTC().Format(time.RFC3339), text.Line(latest))
}
