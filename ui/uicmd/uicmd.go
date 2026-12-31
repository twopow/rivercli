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
	Refresh *time.Duration `help:"Wait this long between refreshes, such as 500ms or 10s." placeholder:"DURATION"`
}

func (c *UI) Validate() error {
	if c.Refresh != nil && *c.Refresh < ui.MinRefresh {
		return fmt.Errorf("--refresh can't be under %s", ui.MinRefresh)
	}
	return nil
}

func (c *UI) Run(ctx context.Context, parsed *kong.Context, env *commands.Env) error {
	options := ui.Options{
		Input:   env.Stdin,
		Output:  env.Stdout,
		Environ: env.Environ,
		NoColor: env.NoColor,
		Filter:  c.Filter(),
		Command: parsed.Model.Name,
	}
	if c.Refresh != nil {
		options.Refresh = *c.Refresh
	}
	return ui.Run(ctx, env.Ops, options)
}
