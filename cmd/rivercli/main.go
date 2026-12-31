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
	"runtime/debug"
	"syscall"

	"github.com/alecthomas/kong"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/riverdriver/riverpgxv5"

	"github.com/twopow/rivercli/commands"
	"github.com/twopow/rivercli/ops"
	"github.com/twopow/rivercli/ui"
	"github.com/twopow/rivercli/ui/uicmd"
)

var version string

type cli struct {
	Schema  string           `help:"Postgres schema River's tables are in. Defaults to the first on the connection's search_path that has them." env:"RIVER_SCHEMA" placeholder:"NAME"`
	Version kong.VersionFlag `help:"Print the version and exit."`

	commands.Commands
	UI uicmd.UI `cmd:"" help:"Find, inspect, retry and cancel jobs in a terminal UI."`
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	// a second signal kills it
	context.AfterFunc(ctx, stop)
	code := run(ctx, os.Args[1:], os.Stdin, os.Stdout, os.Stderr)
	stop()
	os.Exit(code)
}

func run(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	if err := execute(ctx, args, stdin, stdout, stderr); err != nil {
		_, _ = fmt.Fprintf(stderr, "rivercli: %v\n", err)
		return commands.ExitCode(err)
	}
	return commands.ExitOK
}

func execute(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) error {
	var app cli
	parser, err := kong.New(&app,
		kong.Name("rivercli"),
		kong.Description("Find, inspect and manage River jobs. Unofficial.\n\n"+
			"Connects with DATABASE_URL, or the libpq PG* variables when it isn't set."),
		kong.Writers(stdout, stderr),
		kong.Vars{"version": buildVersion()},
	)
	if err != nil {
		return err
	}
	parsed, err := parser.Parse(args)
	if err != nil {
		return err
	}

	pool, err := connect(ctx)
	if err != nil {
		return err
	}
	defer pool.Close()
	schema, err := resolveSchema(ctx, pool, parsed, app.Schema)
	if err != nil {
		return err
	}
	o, err := newOps(pool, schema, riverConfig(parsed, stderr))
	if err != nil {
		return err
	}
	env := app.prepare(parsed, o)
	env.Stdin, env.Stdout, env.Stderr = stdin, stdout, stderr
	return commands.Run(ctx, parsed, env)
}

func riverConfig(parsed *kong.Context, stderr io.Writer) river.Config {
	// river logs to stdout by default
	logs := stderr
	if parsed.Command() == "ui" {
		// it would draw over the UI
		logs = io.Discard
	}
	return river.Config{Logger: slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelWarn}))}
}

func newOps(pool *pgxpool.Pool, schema schemaChoice, config river.Config) (*ops.Ops, error) {
	newClient := func(schema string) (*river.Client[pgx.Tx], error) {
		own := config
		own.Schema = schema
		return river.NewClient(riverpgxv5.New(pool), &own)
	}
	client, err := newClient(schema.name)
	if err != nil {
		return nil, err
	}
	o := ops.New(pool, client)
	if schema.unnamed {
		unnamed, err := newClient("")
		if err != nil {
			return nil, err
		}
		o.AlsoNotify(unnamed)
	}
	return o, nil
}

func (app *cli) prepare(parsed *kong.Context, o *ops.Ops) *commands.Env {
	// without a home directory, settings last until the UI closes
	if dir, err := os.UserConfigDir(); err == nil {
		app.UI.Settings = ui.FileSettings(filepath.Join(dir, "rivercli", "settings.json"))
	}
	if schemaOnCommandLine(parsed) {
		app.UI.Command = []string{"rivercli", "--schema=" + app.Schema}
	}
	return &commands.Env{
		Ops:     o,
		NoColor: os.Getenv("NO_COLOR") != "" || os.Getenv("TERM") == "dumb",
		Environ: os.Environ(),
	}
}

func connect(ctx context.Context) (*pgxpool.Pool, error) {
	url := os.Getenv("DATABASE_URL")
	if url == "" && os.Getenv("PGHOST") == "" && os.Getenv("PGDATABASE") == "" && os.Getenv("PGSERVICE") == "" {
		return nil, errors.New("no database configured: set DATABASE_URL, or PGHOST, PGDATABASE or PGSERVICE")
	}
	config, err := pgxpool.ParseConfig(url)
	if err != nil {
		// pgx quotes the connection string in its error
		return nil, errors.New("invalid database configuration in DATABASE_URL or the PG* variables")
	}
	if config.ConnConfig.RuntimeParams["application_name"] == "" {
		config.ConnConfig.RuntimeParams["application_name"] = "rivercli"
	}
	return pgxpool.NewWithConfig(ctx, config)
}

func buildVersion() string {
	if version != "" {
		return version
	}
	if info, ok := debug.ReadBuildInfo(); ok {
		return info.Main.Version
	}
	return "unknown"
}
