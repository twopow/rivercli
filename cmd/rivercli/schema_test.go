package main

import (
	"context"
	"encoding/json"
	"fmt"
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

// returns what River tells its workers under each schema's name, in order
func listen(t *testing.T, db *pgtest.DB, schemas ...string) func() []string {
	t.Helper()
	conn, err := pgx.Connect(t.Context(), db.URL)
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close(context.Background()) })
	for _, schema := range schemas {
		_, err = conn.Exec(t.Context(), "listen "+pgx.Identifier{schema + ".river_control"}.Sanitize())
		require.NoError(t, err)
	}
	return func() []string {
		t.Helper()
		_, err := db.Pool.Exec(t.Context(), "select pg_notify($1, '{}')", schemas[0]+".river_control")
		require.NoError(t, err)
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		defer cancel()
		var heard []string
		for {
			notification, err := conn.WaitForNotification(ctx)
			require.NoError(t, err)
			var event struct{ Action string }
			require.NoError(t, json.Unmarshal([]byte(notification.Payload), &event))
			if event.Action == "" {
				return heard
			}
			heard = append(heard, strings.TrimSuffix(notification.Channel, ".river_control")+" "+event.Action)
		}
	}
}

func TestSchemaFromTheSearchPath(t *testing.T) {
	db := pgtest.New(t)
	t.Setenv("RIVER_SCHEMA", "")
	app := db.Schema + "_app"
	createSchema(t, db, app)
	db.Insert(t, pgtest.Job{State: rivertype.JobStateDiscarded})
	db.InsertQueue(t, "default")
	running := fmt.Sprint(db.Insert(t, pgtest.Job{State: rivertype.JobStateRunning}))

	for name, test := range map[string]struct {
		key, value string
		behind     bool
	}{
		"one":            {"search_path", db.Schema, false},
		"after another":  {"search_path", app + "," + db.Schema, true},
		"before another": {"search_path", db.Schema + "," + app, false},
		"after unusable": {"search_path", `"$user", missing, ` + db.Schema + ", public", false},
		"quoted":         {"search_path", `"` + app + `", "` + db.Schema + `"`, true},
		"options":        {"options", "-c search_path=" + app + "," + db.Schema, true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Setenv("DATABASE_URL", withParam(t, db.URL, test.key, test.value))
			for _, args := range [][]string{{"jobs", "list"}, {"counts"}, {"queues", "list"}, {"jobs", "retry", "--failed"}} {
				code, stdout, stderr := runCLI(t, args...)
				require.Equal(t, commands.ExitOK, code, stderr)
				require.NotEmpty(t, stdout, args)
			}

			// workers listen under their client's schema, or without one, the path's first
			heard := listen(t, db, db.Schema, app)
			for _, args := range [][]string{{"queues", "pause", "default"}, {"queues", "resume", "--all"}, {"jobs", "cancel", running}} {
				code, _, stderr := runCLI(t, args...)
				require.Equal(t, commands.ExitOK, code, stderr)
			}
			want := []string{db.Schema + " pause", db.Schema + " resume", db.Schema + " cancel"}
			if test.behind {
				want = append(want, app+" pause", app+" resume", app+" cancel")
			}
			require.ElementsMatch(t, want, heard())
		})
	}

	t.Run("named", func(t *testing.T) {
		t.Setenv("DATABASE_URL", withParam(t, db.URL, "search_path", app+","+db.Schema))
		t.Setenv("RIVER_SCHEMA", db.Schema)
		heard := listen(t, db, db.Schema, app)
		for _, args := range [][]string{{"queues", "pause", "default"}, {"--schema", db.Schema, "jobs", "cancel", running}} {
			code, _, stderr := runCLI(t, args...)
			require.Equal(t, commands.ExitOK, code, stderr)
		}
		require.Equal(t, []string{db.Schema + " pause", db.Schema + " cancel"}, heard(), "the first could be another River's")
	})
}

func TestFirstSchemaOnThePathWins(t *testing.T) {
	first, second := pgtest.New(t), pgtest.New(t)
	t.Setenv("RIVER_SCHEMA", "")
	app := first.Schema + "_app"
	createSchema(t, first, app)
	for _, db := range []*pgtest.DB{first, second} {
		db.InsertQueue(t, "default")
	}
	for _, path := range []string{first.Schema + "," + second.Schema, app + "," + first.Schema + "," + second.Schema} {
		t.Setenv("DATABASE_URL", withParam(t, first.URL, "search_path", path))
		id := first.Insert(t, pgtest.Job{State: rivertype.JobStateDiscarded})
		other := second.Insert(t, pgtest.Job{State: rivertype.JobStateDiscarded})
		code, stdout, stderr := runCLI(t, "jobs", "retry", "--failed", "--yes")
		require.Equal(t, commands.ExitOK, code, stderr)
		require.Equal(t, "discarded\t1\tretried\n", stdout)
		require.Equal(t, "available", states(t, first)[id])
		require.Equal(t, "discarded", states(t, second)[other])

		heard := listen(t, first, first.Schema, second.Schema)
		code, _, stderr = runCLI(t, "queues", "pause", "default")
		require.Equal(t, commands.ExitOK, code, stderr)
		require.Equal(t, []string{first.Schema + " pause"}, heard())
	}
}

func TestSchemaSkipsWhatIsntATable(t *testing.T) {
	db := pgtest.New(t)
	t.Setenv("RIVER_SCHEMA", "")
	db.InsertQueue(t, "default")
	db.Insert(t, pgtest.Job{Kind: "wanted"})
	app := db.Schema + "_app"
	createSchema(t, db, app)
	_, err := db.Pool.Exec(t.Context(), "create view "+pgx.Identifier{app, "river_job"}.Sanitize()+" as select 1 as id")
	require.NoError(t, err)
	t.Setenv("DATABASE_URL", withParam(t, db.URL, "search_path", app+","+db.Schema))

	code, stdout, stderr := runCLI(t, "jobs", "list")
	require.Equal(t, commands.ExitOK, code, stderr)
	require.Contains(t, stdout, "\twanted\t")
	heard := listen(t, db, db.Schema, app)
	code, _, stderr = runCLI(t, "queues", "pause", "default")
	require.Equal(t, commands.ExitOK, code, stderr)
	require.Equal(t, []string{db.Schema + " pause"}, heard(), "a worker without a schema would find the view")
}

func TestSchemaBehindALoneQueueTable(t *testing.T) {
	db := pgtest.New(t)
	t.Setenv("RIVER_SCHEMA", "")
	db.InsertQueue(t, "default")
	app := db.Schema + "_app"
	createSchema(t, db, app)
	_, err := db.Pool.Exec(t.Context(), "create table "+pgx.Identifier{app, "river_queue"}.Sanitize()+" (like "+db.Table("river_queue")+")")
	require.NoError(t, err)
	t.Setenv("DATABASE_URL", withParam(t, db.URL, "search_path", app+","+db.Schema))
	heard := listen(t, db, db.Schema, app)
	code, _, stderr := runCLI(t, "queues", "pause", "default")
	require.Equal(t, commands.ExitOK, code, stderr)
	require.Equal(t, []string{db.Schema + " pause"}, heard())
}

func TestSchemaTheRoleCantUse(t *testing.T) {
	db := pgtest.New(t)
	t.Setenv("RIVER_SCHEMA", "")
	role := db.Schema + "_role"
	_, err := db.Pool.Exec(t.Context(), "create role "+role+" login password 'x'")
	require.NoError(t, err)
	t.Cleanup(func() {
		_, err := db.Pool.Exec(context.Background(), "drop role "+role)
		require.NoError(t, err)
	})
	dsn, err := url.Parse(withParam(t, db.URL, "search_path", db.Schema))
	require.NoError(t, err)
	dsn.User = url.UserPassword(role, "x")
	t.Setenv("DATABASE_URL", dsn.String())

	code, _, stderr := runCLI(t, "jobs", "list")
	require.Equal(t, commands.ExitFailure, code)
	require.Contains(t, stderr, "this role isn't allowed to use a schema that has one: ")
	require.NotContains(t, stderr, "this database has a river_job table in: "+db.Schema)
}

func TestMissingTablesSaysWhenThereAreMore(t *testing.T) {
	db := pgtest.New(t)
	for i := range maxSuggestions + 1 {
		name := fmt.Sprintf("%s_%d", db.Schema, i)
		createSchema(t, db, name)
		_, err := db.Pool.Exec(t.Context(), "create table "+pgx.Identifier{name, "river_job"}.Sanitize()+" (id int)")
		require.NoError(t, err)
	}
	require.Regexp(t, `river_job table in: \S+, \S+, \S+, \S+, \S+ and \d+ more$`, missingTables(t.Context(), db.Pool, "x").Error())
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
