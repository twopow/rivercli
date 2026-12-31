package ui

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/colorprofile"
	"golang.org/x/term"

	"github.com/twopow/rivercli/ops"
)

const (
	DefaultRefresh = 2 * time.Second
	MinRefresh     = 250 * time.Millisecond
)

var ErrNotTerminal = errors.New("the UI needs a terminal for its input and output")

type Options struct {
	// both must be terminals
	Input  io.Reader
	Output io.Writer
	// the terminal's variables, such as TERM and COLORTERM; empty assumes a 256 color xterm
	Environ []string
	NoColor bool
	// an empty one opens the dashboard, any other the matching jobs
	Filter ops.Filter
	// wait between refreshes; zero means the saved one, or DefaultRefresh
	Refresh time.Duration
	// remembers what's picked inside the UI; nil forgets it at the end
	Settings SettingsStore
	// what the commands the UI shows start with, one argument each; empty means rivercli
	Command []string
}

// the client behind o mustn't log to the terminal while this runs
func Run(ctx context.Context, o *ops.Ops, options Options) error {
	if !isTerminal(options.Input) || !isTerminal(options.Output) {
		return ErrNotTerminal
	}
	if options.Refresh != 0 && options.Refresh < MinRefresh {
		return fmt.Errorf("the refresh interval can't be under %s", MinRefresh)
	}
	environ := options.Environ
	if len(environ) == 0 {
		environ = []string{"TERM=xterm-256color"}
	}
	profile := colorprofile.Env(environ)
	if options.NoColor {
		profile = min(profile, colorprofile.ASCII)
	}
	options.NoColor = profile <= colorprofile.ASCII

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	m := newModel(ctx, o, options)
	_, err := tea.NewProgram(m,
		tea.WithContext(ctx),
		tea.WithInput(options.Input),
		tea.WithOutput(options.Output),
		tea.WithEnvironment(environ),
		tea.WithColorProfile(profile),
		// signals are the host's, through ctx
		tea.WithoutSignalHandler(),
	).Run()
	if ctx.Err() != nil {
		err = ctx.Err()
	}
	unfinished := m.unfinished()
	if unfinished != nil && err != nil {
		return fmt.Errorf("%w: %w", unfinished, err)
	}
	return cmp.Or(unfinished, err)
}

func isTerminal(stream any) bool {
	// bubble tea treats anything less as a plain stream
	file, ok := stream.(interface {
		io.ReadWriteCloser
		Fd() uintptr
	})
	return ok && term.IsTerminal(int(file.Fd()))
}
