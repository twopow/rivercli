package commands

import (
	"context"
	"errors"
	"io"

	"github.com/alecthomas/kong"

	"github.com/twopow/rivercli/internal/text"
	"github.com/twopow/rivercli/ops"
)

const (
	ExitOK      = 0
	ExitFailure = 1
	ExitUsage   = 2
	// some of the jobs asked for failed or weren't found
	ExitPartial = 3
)

type Env struct {
	Ops *ops.Ops
	// read only by the UI, and when a command is given - for its IDs
	Stdin io.Reader
	// aligned, truncated and colored only when it's a terminal
	Stdout  io.Writer
	Stderr  io.Writer
	NoColor bool
	// the terminal's variables, such as TERM and COLORTERM, for the UI; empty assumes a 256 color xterm
	Environ []string
}

type Commands struct {
	Jobs   JobsCmd   `cmd:"" help:"Find, inspect, retry and cancel jobs."`
	Queues QueuesCmd `cmd:"" help:"List, pause and resume queues."`
	Counts CountsCmd `cmd:"" help:"Count jobs by state, queue and kind, with the most common recent errors."`
}

func Run(ctx context.Context, parsed *kong.Context, env *Env) error {
	if err := checkCommandLineOnly(parsed); err != nil {
		return err
	}
	parsed.BindTo(ctx, (*context.Context)(nil))
	if err := parsed.Run(env); err != nil {
		return safeError{err}
	}
	return nil
}

// postgres errors can carry a job's text, and hosts print them
type safeError struct{ error }

func (e safeError) Error() string { return text.Line(e.error.Error()) }
func (e safeError) Unwrap() error { return e.error }

type usageError struct{ error }

func (e usageError) Unwrap() error { return e.error }

type partialError struct{ error }

func (e partialError) Unwrap() error { return e.error }

func ExitCode(err error) int {
	var (
		parseErr *kong.ParseError
		usage    usageError
		partial  partialError
	)
	switch {
	case err == nil:
		return ExitOK
	case errors.As(err, &parseErr), errors.As(err, &usage):
		return ExitUsage
	case errors.As(err, &partial):
		return ExitPartial
	default:
		return ExitFailure
	}
}
