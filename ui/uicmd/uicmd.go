package uicmd

import (
	"context"
	"fmt"
	"time"

	"github.com/alecthomas/kong"

	"github.com/twopow/rivercli/commands"
	"github.com/twopow/rivercli/ui"
)

type UI struct {
	commands.FilterFlags
	Refresh *time.Duration `help:"Wait this long between refreshes, such as 500ms or 10s. Wins over the saved setting." placeholder:"DURATION"`

	// set before running to remember what's picked inside the UI
	Settings ui.SettingsStore `kong:"-"`
}

func (c *UI) Validate() error {
	if c.Refresh != nil && *c.Refresh < ui.MinRefresh {
		return fmt.Errorf("--refresh can't be under %s", ui.MinRefresh)
	}
	return nil
}

func (c *UI) Run(ctx context.Context, parsed *kong.Context, env *commands.Env) error {
	return ui.Run(ctx, env.Ops, c.options(parsed, env))
}

func (c *UI) options(parsed *kong.Context, env *commands.Env) ui.Options {
	options := ui.Options{
		Input:    env.Stdin,
		Output:   env.Stdout,
		Environ:  env.Environ,
		NoColor:  env.NoColor,
		Filter:   c.Filter(),
		Command:  parent(parsed),
		Settings: c.Settings,
	}
	if c.Refresh != nil {
		options.Refresh = *c.Refresh
	}
	return options
}

// how to call the commands beside this one, which a host may keep under one of its own
func parent(parsed *kong.Context) string {
	name := parsed.Model.Name
	for _, path := range parsed.Path {
		if path.Command != nil && path.Command != parsed.Selected() {
			name += " " + path.Command.Name
		}
	}
	return name
}
