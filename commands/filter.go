package commands

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/alecthomas/kong"
	"github.com/riverqueue/river/rivertype"

	"github.com/twopow/rivercli/ops"
)

type FilterFlags struct {
	State  States `cli-only:"" help:"Only jobs in these states (available, cancelled, completed, discarded, pending, retryable, running, scheduled)." placeholder:"STATE,..."`
	Failed bool   `cli-only:"" help:"Only failed jobs: retryable and discarded. Adds to --state."`
	Kind   Names  `cli-only:"" help:"Only jobs of these kinds." placeholder:"KIND,..."`
	Queue  Names  `cli-only:"" help:"Only jobs in these queues." placeholder:"QUEUE,..."`
	Error  Search `cli-only:"" help:"Only jobs whose latest error contains this text, ignoring case." placeholder:"TEXT"`
}

func (f FilterFlags) Filter() ops.Filter {
	states := slices.Clone([]rivertype.JobState(f.State))
	if f.Failed {
		states = append(states, ops.FailedStates()...)
	}
	return ops.Filter{States: states, Kinds: f.Kind, Queues: f.Queue, Error: string(f.Error)}
}

func (f FilterFlags) Empty() bool {
	return !f.Failed && len(f.State) == 0 && len(f.Kind) == 0 && len(f.Queue) == 0 && f.Error == ""
}

// before a host's env vars and config files can fill the flags, and so pick jobs nobody named
func (f *FilterFlags) BeforeReset(path *kong.Path) error {
	commandLineOnly(path)
	return nil
}

const cliOnly = "cli-only"

func commandLineOnly(path *kong.Path) {
	// cloned, since the slice belongs to kong's model
	path.Flags = slices.DeleteFunc(slices.Clone(path.Flags), func(flag *kong.Flag) bool {
		if !flag.Tag.Has(cliOnly) {
			return false
		}
		flag.Envs, flag.Tag.Envs = nil, nil
		return true
	})
}

// for a host that takes kong's steps itself, which skips BeforeReset
func checkCommandLineOnly(parsed *kong.Context) error {
	for _, flag := range parsed.Flags() {
		if flag.Tag.Has(cliOnly) && !flag.Target.IsZero() && !onCommandLine(parsed, flag.Target.Addr().Interface()) {
			return usageError{fmt.Errorf("--%s counts only on the command line, but something else set it", flag.Name)}
		}
	}
	return nil
}

func onCommandLine(parsed *kong.Context, target any) bool {
	return slices.ContainsFunc(parsed.Path, func(path *kong.Path) bool {
		return path.Flag != nil && !path.Resolved && path.Flag.Target.Addr().Interface() == target
	})
}

// these reject empty values, so an unset shell variable can't widen a filter
type (
	States []rivertype.JobState
	Names  []string
	Search string
)

var errEmpty = errors.New("value can't be empty")

func (s *States) Decode(ctx *kong.DecodeContext) error {
	names, err := decodeNames(ctx)
	if err != nil {
		return err
	}
	for _, name := range names {
		state := rivertype.JobState(name)
		if !slices.Contains(rivertype.JobStates(), state) {
			return fmt.Errorf("unknown state %q", name)
		}
		*s = append(*s, state)
	}
	return nil
}

func (n *Names) Decode(ctx *kong.DecodeContext) error {
	names, err := decodeNames(ctx)
	*n = append(*n, names...)
	return err
}

func (s *Search) Decode(ctx *kong.DecodeContext) error {
	var value string
	if err := ctx.Scan.PopValueInto("string", &value); err != nil {
		return err
	}
	if strings.TrimSpace(value) == "" {
		return errEmpty
	}
	*s = Search(value)
	return nil
}

func decodeNames(ctx *kong.DecodeContext) ([]string, error) {
	var value string
	if err := ctx.Scan.PopValueInto("string", &value); err != nil {
		return nil, err
	}
	names := kong.SplitEscaped(value, ',')
	// SplitEscaped drops a trailing empty element
	trailing := strings.HasSuffix(value, ",") && !strings.HasSuffix(value, `\,`)
	if len(names) == 0 || trailing {
		return nil, errEmpty
	}
	for _, name := range names {
		if strings.TrimSpace(name) == "" {
			return nil, errEmpty
		}
	}
	return names, nil
}
