package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"

	"github.com/alecthomas/kong"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/riverdriver/riverpgxv5"
	"github.com/twopow/rivercli/commands"
	"github.com/twopow/rivercli/ops"
)

type cli struct {
	Config string `help:"The app's config file." default:"config.json" placeholder:"PATH"`

	commands.Commands
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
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
	client, err := river.NewClient(riverpgxv5.New(pool), &river.Config{
		Schema: config.Jobs.Schema,
		Logger: slog.New(slog.NewTextHandler(stderr, &slog.HandlerOptions{Level: slog.LevelWarn})),
	})
	if err != nil {
		return err
	}
	return commands.Run(ctx, parsed, &commands.Env{
		Ops:    ops.New(pool, client),
		Stdin:  stdin,
		Stdout: stdout,
		Stderr: stderr,
	})
}
