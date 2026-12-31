package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"

	"github.com/alecthomas/kong"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/riverdriver/riverpgxv5"
	"github.com/twopow/rivercli/commands"
	"github.com/twopow/rivercli/ops"
	"github.com/twopow/rivercli/ui"
	"github.com/twopow/rivercli/ui/uicmd"
)

type cli struct {
	Config string `help:"The app's config file." default:"config.json" placeholder:"PATH"`

	commands.Commands
	UI uicmd.UI `cmd:"" help:"Find and manage jobs in a terminal UI."`
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	context.AfterFunc(ctx, stop)
	err := run(ctx, os.Args[1:], os.Stdin, os.Stdout, os.Stderr)
	if err != nil {
		_, _ = fmt.Fprintf(os.Stderr, "acme-jobs: %v\n", err)
	}
	os.Exit(commands.ExitCode(err))
}

func run(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) error {
	var app cli
	parser, err := kong.New(&app,
		kong.Name("acme-jobs"),
		kong.Description("Find and manage Acme's background jobs."),
		kong.Writers(stdout, stderr),
	)
	if err != nil {
		return err
	}
	parsed, err := parser.Parse(args)
	if err != nil {
		return err
	}

	config, err := loadConfig(app.Config)
	if err != nil {
		return err
	}
	pool, err := pgxpool.New(ctx, config.Database.DSN)
	if err != nil {
		// pgx quotes the connection string in its error
		return errors.New("invalid database.dsn")
	}
	defer pool.Close()
	logs := stderr
	if parsed.Command() == "ui" {
		// it would draw over the UI
		logs = io.Discard
	}
	client, err := river.NewClient(riverpgxv5.New(pool), &river.Config{
		Schema: config.Jobs.Schema,
		Logger: slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelWarn})),
	})
	if err != nil {
		return err
	}
	if dir, err := os.UserConfigDir(); err == nil {
		app.UI.Settings = ui.FileSettings(filepath.Join(dir, "acme-jobs", "settings.json"))
	}
	// the commands e shows need the same database
	app.UI.Command = []string{"acme-jobs", "--config=" + app.Config}
	return commands.Run(ctx, parsed, &commands.Env{
		Ops:     ops.New(pool, client),
		Stdin:   stdin,
		Stdout:  stdout,
		Stderr:  stderr,
		Environ: os.Environ(),
	})
}
