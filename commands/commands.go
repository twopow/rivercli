package commands

import (
	"context"
	"errors"
	"io"

	"github.com/alecthomas/kong"

	"github.com/twopow/rivercli/ops"
)

const (
	ExitOK      = 0
	ExitFailure = 1
	ExitUsage   = 2
)

type Env struct {
	Ops    *ops.Ops
	Stdin  io.Reader
	Stdout io.Writer
	Stderr io.Writer
}

type Commands struct {
	Jobs JobsCmd `cmd:"" help:"Find and inspect jobs."`
}

func Run(ctx context.Context, parsed *kong.Context, env *Env) error {
	parsed.BindTo(ctx, (*context.Context)(nil))
	return parsed.Run(env)
}

func ExitCode(err error) int {
	var parseErr *kong.ParseError
	switch {
	case err == nil:
		return ExitOK
	case errors.As(err, &parseErr):
		return ExitUsage
	default:
		return ExitFailure
	}
}
