package main

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/alecthomas/kong"
	"github.com/riverqueue/river/rivertype"
	"github.com/stretchr/testify/require"

	"github.com/twopow/rivercli/commands"
	"github.com/twopow/rivercli/internal/pgtest"
	"github.com/twopow/rivercli/ui"
)

func runCLI(t *testing.T, args ...string) (int, string, string) {
	t.Helper()
	return runCLIWithInput(t, "", args...)
}

func runCLIWithInput(t *testing.T, stdin string, args ...string) (int, string, string) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	code := run(t.Context(), args, strings.NewReader(stdin), &stdout, &stderr)
	return code, stdout.String(), stderr.String()
}

func TestJobsList(t *testing.T) {
	db := pgtest.New(t)
	t.Setenv("DATABASE_URL", db.URL)
	t.Setenv("RIVER_SCHEMA", db.Schema)
	retryable := db.Insert(t, pgtest.Job{State: rivertype.JobStateRetryable, Errors: []string{"401 Unauthorized\n\x1b[2J[red]"}})
	discarded := db.Insert(t, pgtest.Job{State: rivertype.JobStateDiscarded, Errors: []string{"401 Unauthorized"}})
	db.Insert(t, pgtest.Job{State: rivertype.JobStateCompleted})

	code, stdout, stderr := runCLI(t, "jobs", "list", "--failed", "--error", "401 unauthorized")
	require.Equal(t, commands.ExitOK, code, stderr)
	require.Empty(t, stderr)
	lines := strings.Split(strings.TrimSuffix(stdout, "\n"), "\n")
	require.Len(t, lines, 2)
	require.True(t, strings.HasPrefix(lines[0], fmt.Sprintf("%d\tdiscarded\texample\tdefault\t1/25\t", discarded)), lines[0])
	require.True(t, strings.HasPrefix(lines[1], fmt.Sprintf("%d\tretryable\t", retryable)), lines[1])
	require.True(t, strings.HasSuffix(lines[1], "\t401 Unauthorized [2J[red]"), lines[1])

	_, stdout, _ = runCLI(t, "jobs", "list", "--limit", "1", "--state", "completed,retryable")
	require.Equal(t, 1, strings.Count(stdout, "\n"))
	require.Contains(t, stdout, "completed")

	_, stdout, _ = runCLI(t, "jobs", "list", "--state", "completed", "--state", "retryable", "--kind", "other", "--kind", "example,more")
	require.Equal(t, 2, strings.Count(stdout, "\n"))

	code, stdout, _ = runCLI(t, "jobs", "list", "--kind", "nothing")
	require.Equal(t, commands.ExitOK, code)
	require.Empty(t, stdout)
}

func TestJobsListReadsEveryPage(t *testing.T) {
	db := pgtest.New(t)
	t.Setenv("DATABASE_URL", db.URL)
	t.Setenv("RIVER_SCHEMA", db.Schema)
	_, err := db.Pool.Exec(t.Context(), "insert into "+db.Table("river_job")+
		" (kind, args, max_attempts) select 'bulk', '{}', 25 from generate_series(1, 2500)")
	require.NoError(t, err)

	_, stdout, _ := runCLI(t, "jobs", "list")
	require.Equal(t, 2500, strings.Count(stdout, "\n"))
	var ids strings.Builder
	for line := range strings.Lines(stdout) {
		id, _, _ := strings.Cut(line, "\t")
		ids.WriteString(id + "\n")
	}
	for _, limit := range []string{"0", "2500", "9999"} {
		_, stdout, _ = runCLI(t, "jobs", "list", "--ids", "--limit", limit)
		require.Equal(t, ids.String(), stdout, limit)
	}
	_, stdout, _ = runCLI(t, "jobs", "list", "--ids", "--limit", "1200")
	require.Equal(t, 1200, strings.Count(stdout, "\n"))
	require.True(t, strings.HasPrefix(ids.String(), stdout), "the newest ones")
	_, stdout, _ = runCLI(t, "jobs", "list", "--limit", "1200")
	require.Equal(t, 1200, strings.Count(stdout, "\n"))
}

func TestUsageErrors(t *testing.T) {
	for _, args := range [][]string{
		{"jobs", "list", "--state", "broken"},
		{"jobs", "list", "--limit", "-1"},
		{"jobs", "list", "--nope"},
		{"jobs", "list", "--error="},
		{"jobs", "list", "--failed", "--error", ""},
		{"jobs", "list", "--error", " \t"},
		{"jobs", "list", "--kind", ""},
		{"jobs", "list", "--kind", "a,,b"},
		{"jobs", "list", "--kind", "a", "--kind="},
		{"jobs", "list", "--queue="},
		{"jobs", "list", "--queue", "a,"},
		{"jobs", "list", "--state="},
		{"jobs", "list", "--state", "retryable,"},
		{"jobs", "list", "--json", "--ids"},
		{"jobs", "show"},
		{"jobs", "show", "0"},
		{"jobs", "show", "abc"},
		{"jobs", "retry"},
		{"jobs", "retry", "--yes"},
		{"jobs", "retry", "--failed=false", "--yes"},
		{"jobs", "retry", "--error=", "--yes"},
		{"jobs", "retry", ""},
		{"jobs", "retry", "0"},
		{"jobs", "retry", "-5"},
		{"jobs", "retry", "5,6"},
		{"jobs", "retry", "5", "--failed"},
		{"jobs", "retry", "-", "--failed", "--yes"},
		{"jobs", "retry", "-", "5"},
		{"jobs", "retry", "5", "--yes=false"},
		{"jobs", "retry", "-", "--yes=false"},
		{"jobs", "cancel", "5", "--yes=false"},
		{"jobs", "cancel"},
		{"jobs", "cancel", "5", "--kind", "a"},
		{"queues", "pause"},
		{"queues", "pause", ""},
		{"queues", "pause", "*"},
		{"queues", "pause", "a", "--all"},
		{"queues", "resume"},
		{"ui", "--error="},
		{"ui", "--state", "broken"},
		{"ui", "--refresh", "0s"},
		{"ui", "--refresh", "10ms"},
	} {
		code, stdout, stderr := runCLI(t, args...)
		require.Equal(t, commands.ExitUsage, code, args)
		require.Empty(t, stdout)
		require.NotEmpty(t, stderr)
	}
}

func TestDatabaseConfiguration(t *testing.T) {
	for _, name := range []string{"DATABASE_URL", "PGHOST", "PGDATABASE", "PGSERVICE"} {
		t.Setenv(name, "")
	}
	code, stdout, stderr := runCLI(t, "jobs", "list")
	require.Equal(t, commands.ExitFailure, code)
	require.Empty(t, stdout)
	require.Contains(t, stderr, "no database configured")

	t.Setenv("DATABASE_URL", "postgres://user:hunter2@host:notaport/db")
	code, _, stderr = runCLI(t, "jobs", "list")
	require.Equal(t, commands.ExitFailure, code)
	require.NotContains(t, stderr, "hunter2")
	require.NotContains(t, stderr, "notaport")
}

func TestUINeedsATerminal(t *testing.T) {
	db := pgtest.New(t)
	t.Setenv("DATABASE_URL", db.URL)
	t.Setenv("RIVER_SCHEMA", db.Schema)
	code, stdout, stderr := runCLI(t, "ui", "--failed", "--error", "401 Unauthorized")
	require.Equal(t, commands.ExitFailure, code)
	require.Empty(t, stdout)
	require.Contains(t, stderr, "needs a terminal")
}

func parseArgs(t *testing.T, args ...string) (*cli, *kong.Context) {
	t.Helper()
	var app cli
	parser, err := kong.New(&app, kong.Vars{"version": ""})
	require.NoError(t, err)
	parsed, err := parser.Parse(args)
	require.NoError(t, err)
	return &app, parsed
}

func TestRiverLogsStayOffTheUI(t *testing.T) {
	for command, wanted := range map[string]bool{"ui": false, "counts": true, "jobs list": true} {
		_, parsed := parseArgs(t, strings.Fields(command)...)
		var stderr bytes.Buffer
		logger := riverConfig(parsed, &stderr).Logger
		logger.Info("quiet")
		logger.Warn("trouble")
		require.NotContains(t, stderr.String(), "quiet")
		require.Equal(t, wanted, strings.Contains(stderr.String(), "trouble"), command)
	}
}

func TestSettingsAreKeptInTheUsersConfigFolder(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", home)
	dir, err := os.UserConfigDir()
	require.NoError(t, err)
	app, _ := parseArgs(t, "ui")
	app.prepare(nil)
	require.NoError(t, app.UI.Settings.Save(t.Context(), ui.Settings{Theme: "dark"}))
	saved, err := ui.FileSettings(filepath.Join(dir, "rivercli", "settings.json")).Load(t.Context())
	require.NoError(t, err)
	require.Equal(t, "dark", saved.Theme)

	t.Setenv("HOME", "")
	t.Setenv("XDG_CONFIG_HOME", "")
	app, _ = parseArgs(t, "ui")
	app.prepare(nil)
	require.Nil(t, app.UI.Settings)
}

func TestNoColor(t *testing.T) {
	for _, test := range []struct {
		noColor, term string
		want          bool
	}{{"", "xterm", false}, {"1", "xterm", true}, {"", "dumb", true}, {"", "", false}} {
		t.Setenv("NO_COLOR", test.noColor)
		t.Setenv("TERM", test.term)
		app, _ := parseArgs(t, "counts")
		env := app.prepare(nil)
		require.Equal(t, test.want, env.NoColor, test)
		require.Contains(t, env.Environ, "TERM="+test.term)
	}
}

func TestShownCommandsKeepTheSchema(t *testing.T) {
	t.Setenv("RIVER_SCHEMA", "")
	for _, args := range [][]string{{"--schema", "q 2", "ui"}, {"ui", "--schema=q 2"}} {
		app, _ := parseArgs(t, args...)
		app.prepare(nil)
		require.Equal(t, []string{"rivercli", "--schema=q 2"}, app.UI.Command)
	}
	app, _ := parseArgs(t, "ui")
	app.prepare(nil)
	require.Empty(t, app.UI.Command)

	t.Setenv("RIVER_SCHEMA", "q2")
	app, _ = parseArgs(t, "ui")
	app.prepare(nil)
	require.Equal(t, []string{"rivercli", "--schema=q2"}, app.UI.Command, "the shell may not have it")
	app, _ = parseArgs(t, "--schema=q3", "ui")
	app.prepare(nil)
	require.Equal(t, []string{"rivercli", "--schema=q3"}, app.UI.Command)
}
