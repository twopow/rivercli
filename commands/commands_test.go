package commands

import (
	"bytes"
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/alecthomas/kong"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/riverqueue/river/rivertype"
	"github.com/stretchr/testify/require"

	"github.com/twopow/rivercli/internal/pgtest"
	"github.com/twopow/rivercli/internal/text"
	"github.com/twopow/rivercli/ops"
)

func TestTerminalTable(t *testing.T) {
	var b bytes.Buffer
	table := &table{out: output{w: &b, terminal: true, width: 30}, header: []string{"ID", "KIND", "ERROR"}}
	require.NoError(t, table.write([][]cell{
		{plain("1"), plain("日本"), plain("a long error that has to be cut")},
		{plain("22"), plain("x"), plain("")},
	}))
	require.NoError(t, table.write([][]cell{{plain("333"), plain("\x1b[2Jlonger"), plain("e\nf")}}))
	require.Equal(t, strings.Join([]string{
		"ID  KIND  ERROR",
		"1   日本  a long error that h…",
		"22  x",
		"333  [2Jlonger  e f",
		"",
	}, "\n"), b.String())
	for line := range strings.Lines(b.String()) {
		require.LessOrEqual(t, text.Width(strings.TrimSuffix(line, "\n")), 30)
	}
}

func TestColor(t *testing.T) {
	render := func(color bool) string {
		var b bytes.Buffer
		table := &table{out: output{w: &b, terminal: true, color: color}, header: []string{"STATE", "KIND"}}
		require.NoError(t, table.write([][]cell{{stateCell("discarded"), plain("x")}}))
		return b.String()
	}
	require.NotContains(t, render(false), "\x1b")
	require.Contains(t, render(true), "\x1b[31mdiscarded\x1b[0m  x")
	require.Equal(t, render(false), regexp.MustCompile("\x1b\\[[0-9]+m").ReplaceAllString(render(true), ""))
}

type writes []string

func (w *writes) Write(b []byte) (int, error) {
	*w = append(*w, string(b))
	return len(b), nil
}

func TestIDsAreWrittenInWholeLinesThatFitAPipe(t *testing.T) {
	var jobs []*rivertype.JobRow
	var want strings.Builder
	for id := int64(1); id > 0 && id < math.MaxInt64/3; id = id*3 + 1 {
		for range 20 {
			jobs = append(jobs, &rivertype.JobRow{ID: id})
			_, _ = fmt.Fprintln(&want, id)
		}
	}
	var got writes
	require.NoError(t, writeIDs(&got, jobs))
	require.Greater(t, len(got), 1)
	for _, write := range got {
		require.LessOrEqual(t, len(write), 512)
		require.True(t, strings.HasSuffix(write, "\n"))
	}
	require.Equal(t, want.String(), strings.Join(got, ""))

	got = nil
	require.NoError(t, writeIDs(&got, nil))
	require.Empty(t, got)
}

func TestErrorsAreSafeToPrint(t *testing.T) {
	db := pgtest.New(t)
	for _, sql := range []string{
		"create function " + db.Table("die") + `() returns trigger language plpgsql as $$
			begin raise exception E'a\x1b[2J\nb' using errcode = '57P01'; end $$`,
		"create trigger die before update on " + db.Table("river_queue") +
			" for each row execute function " + db.Table("die") + "()",
	} {
		_, err := db.Pool.Exec(t.Context(), sql)
		require.NoError(t, err)
	}
	db.InsertQueue(t, "mail")
	_, _, err := runCommand(t, db, nil, "queues", "pause", "mail")
	require.ErrorContains(t, err, "a[2J b")
	require.NotContains(t, err.Error(), "\x1b")
	var pgErr *pgconn.PgError
	require.ErrorAs(t, err, &pgErr)
	require.Equal(t, ExitFailure, ExitCode(err))
}

func runCommand(t *testing.T, db *pgtest.DB, option kong.Option, args ...string) (string, string, error) {
	t.Helper()
	var app struct{ Commands }
	var options []kong.Option
	if option != nil {
		options = append(options, option)
	}
	parser, err := kong.New(&app, options...)
	require.NoError(t, err)
	parsed, err := parser.Parse(args)
	require.NoError(t, err)
	var stdout, stderr bytes.Buffer
	err = Run(t.Context(), parsed, &Env{Ops: ops.New(db.Pool, db.Client), Stdout: &stdout, Stderr: &stderr})
	return stdout.String(), stderr.String(), err
}

func TestYesCountsOnlyOnTheCommandLine(t *testing.T) {
	resolve := func(value bool) kong.Option {
		return kong.Resolvers(kong.ResolverFunc(func(_ *kong.Context, _ *kong.Path, flag *kong.Flag) (any, error) {
			if flag.Name == "yes" {
				return value, nil
			}
			return nil, nil
		}))
	}
	t.Setenv("APP_YES", "true")
	for name, option := range map[string]kong.Option{"env": kong.DefaultEnvars("APP"), "config": resolve(true)} {
		t.Run(name, func(t *testing.T) {
			db := pgtest.New(t)
			o := ops.New(db.Pool, db.Client)
			id := db.Insert(t, pgtest.Job{State: rivertype.JobStateDiscarded})
			for _, verb := range []string{"retry", "cancel"} {
				stdout, stderr, err := runCommand(t, db, option, "jobs", verb, "--failed")
				require.NoError(t, err)
				require.Contains(t, stdout, "\twould_")
				require.Contains(t, stderr, "nothing changed")
				job, err := o.Get(t.Context(), id)
				require.NoError(t, err)
				require.Equal(t, rivertype.JobStateDiscarded, job.State)
			}
			stdout, _, err := runCommand(t, db, option, "jobs", "retry", "--failed", "--yes")
			require.NoError(t, err)
			require.Equal(t, "discarded\t1\tretried\n", stdout)
		})
	}
	t.Run("config false allows ids", func(t *testing.T) {
		db := pgtest.New(t)
		id := db.Insert(t, pgtest.Job{State: rivertype.JobStateDiscarded})
		stdout, _, err := runCommand(t, db, resolve(false), "jobs", "retry", strconv.FormatInt(id, 10))
		require.NoError(t, err)
		require.Equal(t, "discarded\t1\tretried\n", stdout)
	})
}
