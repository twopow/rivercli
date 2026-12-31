package main

import (
	"context"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river/rivertype"
	"github.com/stretchr/testify/require"

	"github.com/twopow/rivercli/commands"
	"github.com/twopow/rivercli/internal/pgtest"
)

func withParam(t *testing.T, dsn, key, value string) string {
	t.Helper()
	parsed, err := url.Parse(dsn)
	require.NoError(t, err)
	query := parsed.Query()
	query.Set(key, value)
	// pgx, like libpq, may not read + as a space
	parsed.RawQuery = strings.ReplaceAll(query.Encode(), "+", "%20")
	return parsed.String()
}

func createSchema(t *testing.T, db *pgtest.DB, name string) {
	t.Helper()
	quoted := pgx.Identifier{name}.Sanitize()
	_, err := db.Pool.Exec(t.Context(), "create schema "+quoted)
	require.NoError(t, err)
	t.Cleanup(func() {
		_, err := db.Pool.Exec(context.Background(), "drop schema "+quoted+" cascade")
		require.NoError(t, err)
	})
}

func TestSchemaFromTheSearchPath(t *testing.T) {
	db := pgtest.New(t)
	t.Setenv("RIVER_SCHEMA", "")
	app := db.Schema + "_app"
	createSchema(t, db, app)
	db.Insert(t, pgtest.Job{State: rivertype.JobStateDiscarded})
	db.InsertQueue(t, "default")

	for name, param := range map[string][2]string{
		"one":            {"search_path", db.Schema},
		"after another":  {"search_path", app + "," + db.Schema},
		"after unusable": {"search_path", `"$user", missing, ` + db.Schema + ", public"},
		"quoted":         {"search_path", `"` + app + `", "` + db.Schema + `"`},
		"options":        {"options", "-c search_path=" + app + "," + db.Schema},
	} {
		t.Run(name, func(t *testing.T) {
			t.Setenv("DATABASE_URL", withParam(t, db.URL, param[0], param[1]))
			for _, args := range [][]string{{"jobs", "list"}, {"counts"}, {"queues", "list"}, {"jobs", "retry", "--failed"}} {
				code, stdout, stderr := runCLI(t, args...)
				require.Equal(t, commands.ExitOK, code, stderr)
				require.NotEmpty(t, stdout, args)
			}

			conn, err := pgx.Connect(t.Context(), db.URL)
			require.NoError(t, err)
			defer func() { _ = conn.Close(context.Background()) }()
			// a worker listens under its own schema's name
			_, err = conn.Exec(t.Context(), "listen "+pgx.Identifier{db.Schema + ".river_control"}.Sanitize())
			require.NoError(t, err)
			code, _, stderr := runCLI(t, "queues", "pause", "default")
			require.Equal(t, commands.ExitOK, code, stderr)
			code, _, stderr = runCLI(t, "queues", "resume", "default")
			require.Equal(t, commands.ExitOK, code, stderr)
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			_, err = conn.WaitForNotification(ctx)
			require.NoError(t, err, "a running worker wouldn't hear about the pause")
		})
	}
}

func TestSchemaRiverWontTakeByName(t *testing.T) {
	db := pgtest.New(t)
	name := db.Schema + "-dashed"
	quoted := pgx.Identifier{name}.Sanitize()
	_, err := db.Pool.Exec(t.Context(), "alter schema "+pgx.Identifier{db.Schema}.Sanitize()+" rename to "+quoted)
	require.NoError(t, err)
	t.Cleanup(func() {
		_, err := db.Pool.Exec(context.Background(), "alter schema "+quoted+" rename to "+pgx.Identifier{db.Schema}.Sanitize())
		require.NoError(t, err)
	})
	t.Setenv("RIVER_SCHEMA", "")
	t.Setenv("DATABASE_URL", withParam(t, db.URL, "search_path", quoted))

	code, _, stderr := runCLI(t, "jobs", "list")
	require.Equal(t, commands.ExitOK, code, stderr)
}

func TestExplicitSchemaWins(t *testing.T) {
	db, other := pgtest.New(t), pgtest.New(t)
	db.Insert(t, pgtest.Job{Kind: "wanted"})
	other.Insert(t, pgtest.Job{Kind: "unwanted"})
	t.Setenv("DATABASE_URL", withParam(t, db.URL, "search_path", other.Schema))

	t.Setenv("RIVER_SCHEMA", db.Schema)
	_, stdout, _ := runCLI(t, "jobs", "list")
	require.Contains(t, stdout, "\twanted\t")

	t.Setenv("RIVER_SCHEMA", other.Schema)
	_, stdout, _ = runCLI(t, "--schema", db.Schema, "jobs", "list")
	require.Contains(t, stdout, "\twanted\t")
}

func TestMissingRiverTablesNameTheSchema(t *testing.T) {
	db := pgtest.New(t)
	app := db.Schema + "_app"
	createSchema(t, db, app)
	appURL := withParam(t, db.URL, "search_path", app)

	for name, test := range map[string]struct {
		url, env string
		args     []string
		want     string
	}{
		"search path": {url: appURL, want: "search_path (" + app + "), set by the connection settings"},
		"default":     {url: db.URL, want: `search_path ("$user", public), Postgres's default`},
		"environment": {url: appURL, env: app, want: `schema "` + app + `", set by RIVER_SCHEMA`},
		"flag":        {url: appURL, env: db.Schema, args: []string{"--schema", app}, want: `schema "` + app + `", set by --schema`},
	} {
		t.Run(name, func(t *testing.T) {
			t.Setenv("DATABASE_URL", test.url)
			t.Setenv("RIVER_SCHEMA", test.env)
			code, stdout, stderr := runCLI(t, append(test.args, "jobs", "list")...)
			require.Equal(t, commands.ExitFailure, code)
			require.Empty(t, stdout)
			require.Contains(t, stderr, test.want)
			require.Contains(t, stderr, "--schema or RIVER_SCHEMA")
			require.Contains(t, stderr, "this database has a river_job table in: ")
			require.Equal(t, 1, strings.Count(stderr, "\n"))
			require.NotContains(t, stderr, "postgres://")
		})
	}
}
