package commands

import (
	"bytes"
	"fmt"
	"io"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/alecthomas/kong"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/riverqueue/river/rivertype"
	"github.com/stretchr/testify/require"

	"github.com/twopow/rivercli/internal/jobtext"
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

func TestJobsFitATerminal(t *testing.T) {
	jobs := []*rivertype.JobRow{{
		ID: 1234567, State: rivertype.JobStateDiscarded, Kind: "send_weekly_digest", Queue: "default",
		Attempt: 25, MaxAttempts: 25, CreatedAt: time.Now().Add(-3 * time.Hour),
		Errors: []rivertype.AttemptError{{Error: "401 Unauthorized: token expired"}},
	}}
	var b bytes.Buffer
	require.NoError(t, jobsTable(output{w: &b, terminal: true, width: 80})(jobs))
	require.Regexp(t, `^ID +STATE +KIND +QUEUE +ATTEMPT +AGE +ERROR\n.* 25/25 +3h +401 Unauthorized`, b.String())

	b.Reset()
	require.NoError(t, jobsTable(output{w: &b})(jobs))
	require.Contains(t, b.String(), "\t"+jobtext.Time(jobs[0].CreatedAt)+"\t")
}

func TestListStopsWhenWritingFails(t *testing.T) {
	db := pgtest.New(t)
	db.Insert(t, pgtest.Job{})
	for _, args := range [][]string{{"--ids"}, {"--ids", "--limit", "5"}, {"--json"}, {}} {
		var app struct{ Commands }
		parser, err := kong.New(&app)
		require.NoError(t, err)
		parsed, err := parser.Parse(append([]string{"jobs", "list"}, args...))
		require.NoError(t, err)
		reader, writer := io.Pipe()
		require.NoError(t, reader.Close())
		err = Run(t.Context(), parsed, &Env{Ops: ops.New(db.Pool, db.Client), Stdout: writer, Stderr: io.Discard})
		require.ErrorIs(t, err, io.ErrClosedPipe, args)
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

func TestCountsAddUpInANarrowTerminal(t *testing.T) {
	require.ElementsMatch(t, rivertype.JobStates(), jobtext.States)
	all, one := ops.StateCounts{}, ops.StateCounts{}
	for i, state := range jobtext.States {
		all[state], one[state] = int64(1234*(i+1)), int64(i+1)
	}
	paused := time.Now()
	overview := &ops.Overview{
		States: all,
		Queues: []ops.QueueCounts{{Name: "default", States: one}, {Name: strings.Repeat("q", 50), PausedAt: &paused, States: one}},
		Kinds:  []ops.KindCounts{{Kind: "send_weekly_digest", States: one}, {Kind: "a\x1b[2Jb", States: all}},
	}
	for width := range 201 {
		var b bytes.Buffer
		require.NoError(t, showCounts(output{w: &b, terminal: true, width: width}, overview))
		if width > 0 && width < 20 {
			continue
		}
		tables := strings.Split(strings.TrimSpace(b.String()), "\n\n")
		require.Len(t, tables, 2)
		require.Contains(t, tables[0], " (paused) ")
		for _, table := range tables {
			lines := strings.Split(table, "\n")
			columns := strings.Fields(lines[0])[1:]
			all := slices.Contains(columns, string(jobtext.States[len(jobtext.States)-1]))
			require.Equal(t, "total", columns[0])
			require.Equal(t, !all && len(columns) > 1, slices.Contains(columns, "other"), lines[0])
			if width == 0 || width == 200 {
				require.True(t, all, lines[0])
			}
			if width >= 80 {
				require.Equal(t, []string{"retryable", "discarded"}, columns[1:3])
			}
			for _, line := range lines[1:] {
				if width > 0 {
					require.LessOrEqual(t, text.Width(line), width)
				}
				fields := strings.Fields(line)
				var total, sum int
				for i, field := range fields[len(fields)-len(columns):] {
					n, err := strconv.Atoi(field)
					require.NoError(t, err, line)
					if i == 0 {
						total = n
					} else {
						sum += n
					}
				}
				require.True(t, len(columns) == 1 || total == sum, line)
			}
		}
	}
}

type writes []string

func (w *writes) Write(b []byte) (int, error) {
	*w = append(*w, string(b))
	return len(b), nil
}

func TestIDsAreWrittenInWholeLinesThatFitAPipe(t *testing.T) {
	var ids []int64
	var want strings.Builder
	for id := int64(1); id > 0 && id < math.MaxInt64/3; id = id*3 + 1 {
		for range 20 {
			ids = append(ids, id)
			_, _ = fmt.Fprintln(&want, id)
		}
	}
	var got writes
	require.NoError(t, writeIDs(&got, ids))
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
	return runApp(t, db, &app, option, args...)
}

func runApp(t *testing.T, db *pgtest.DB, app any, option kong.Option, args ...string) (string, string, error) {
	t.Helper()
	var options []kong.Option
	if option != nil {
		options = append(options, option)
	}
	parser, err := kong.New(app, options...)
	require.NoError(t, err)
	parsed, err := parser.Parse(args)
	if err != nil {
		return "", "", err
	}
	var stdout, stderr bytes.Buffer
	err = Run(t.Context(), parsed, &Env{Ops: ops.New(db.Pool, db.Client), Stdout: &stdout, Stderr: &stderr})
	return stdout.String(), stderr.String(), err
}

func TestWhatChangesCountsOnlyOnTheCommandLine(t *testing.T) {
	config := func(contents string) kong.Option {
		resolver, err := kong.JSON(strings.NewReader(contents))
		require.NoError(t, err)
		return kong.Resolvers(resolver)
	}
	// such as kong-yaml, which finds a flag by its command's path
	every := func(value any) kong.Option {
		return kong.Resolvers(kong.ResolverFunc(func(_ *kong.Context, _ *kong.Path, flag *kong.Flag) (any, error) {
			if slices.Contains([]string{"json", "ids", "limit"}, flag.Name) {
				return nil, nil
			}
			return value, nil
		}))
	}
	type env map[string]string
	for name, host := range map[string]struct {
		env    env
		option kong.Option
	}{
		"env": {
			env{"APP_QUEUE": "default", "APP_FAILED": "true", "APP_YES": "true", "APP_ALL": "true"},
			kong.DefaultEnvars("APP"),
		},
		"env for something else": {
			env{"APP_STATE": "production", "APP_ERROR": "", "APP_KIND": ",", "APP_YES": "maybe", "APP_ALL": "x"},
			kong.DefaultEnvars("APP"),
		},
		"config":                    {option: config(`{"queue": "default", "failed": true, "yes": true, "all": true}`)},
		"config for something else": {option: config(`{"queue": {"schema": "jobs"}, "failed": [1], "yes": {}, "all": {"a": 1}}`)},
		"true for every flag":       {option: every(true)},
		"false for every flag":      {option: every(false)},
	} {
		t.Run(name, func(t *testing.T) {
			for key, value := range host.env {
				t.Setenv(key, value)
			}
			db := pgtest.New(t)
			db.InsertQueue(t, "default")
			completed := db.Insert(t, pgtest.Job{State: rivertype.JobStateCompleted})
			discarded := db.Insert(t, pgtest.Job{State: rivertype.JobStateDiscarded})
			other := db.Insert(t, pgtest.Job{State: rivertype.JobStateDiscarded, Queue: "other"})
			o := ops.New(db.Pool, db.Client)

			for _, args := range [][]string{
				{"jobs", "retry"}, {"jobs", "retry", "--yes"}, {"jobs", "cancel"}, {"jobs", "cancel", "--yes"},
				{"queues", "pause"}, {"queues", "resume"},
			} {
				_, _, err := runCommand(t, db, host.option, args...)
				require.Equal(t, ExitUsage, ExitCode(err), args)
				require.ErrorContains(t, err, "on the command line")
			}
			for _, verb := range []string{"retry", "cancel"} {
				stdout, stderr, err := runCommand(t, db, host.option, "jobs", verb, "--failed")
				require.NoError(t, err)
				require.Contains(t, stdout, "\t2\twould_")
				require.Contains(t, stderr, "nothing changed")
			}
			for id, want := range map[int64]rivertype.JobState{
				completed: rivertype.JobStateCompleted, discarded: rivertype.JobStateDiscarded, other: rivertype.JobStateDiscarded,
			} {
				job, err := o.Get(t.Context(), id)
				require.NoError(t, err)
				require.Equal(t, want, job.State)
			}
			queues, err := o.Queues(t.Context())
			require.NoError(t, err)
			require.Nil(t, queues[0].PausedAt)

			stdout, _, err := runCommand(t, db, host.option, "jobs", "list")
			require.NoError(t, err)
			require.Equal(t, 3, strings.Count(stdout, "\n"))
			stdout, _, err = runCommand(t, db, host.option, "jobs", "retry", "--queue", "other", "--yes")
			require.NoError(t, err)
			require.Equal(t, "discarded\t1\tretried\n", stdout)
			stdout, _, err = runCommand(t, db, host.option, "jobs", "retry", strconv.FormatInt(discarded, 10))
			require.NoError(t, err)
			require.Equal(t, "discarded\t1\tretried\n", stdout)
			_, stderr, err := runCommand(t, db, host.option, "queues", "pause", "default")
			require.NoError(t, err)
			require.Equal(t, "Paused queue \"default\".\n", stderr)
			_, stderr, err = runCommand(t, db, host.option, "queues", "resume", "--all")
			require.NoError(t, err)
			require.Equal(t, "Resumed every queue.\n", stderr)
		})
	}
}

func TestOtherHostShapesTakeFiltersOnlyFromTheCommandLine(t *testing.T) {
	db := pgtest.New(t)
	db.Insert(t, pgtest.Job{State: rivertype.JobStateDiscarded})
	t.Setenv("APP_FAILED", "true")
	var nested struct {
		River struct{ Commands } `cmd:""`
	}
	var parts struct {
		Jobs JobsCmd `cmd:""`
	}
	var field struct {
		Work Commands `embed:""`
	}
	for name, test := range map[string]struct {
		app  any
		args []string
	}{
		"nested": {&nested, []string{"river", "jobs", "retry", "--yes"}},
		"parts":  {&parts, []string{"jobs", "retry", "--yes"}},
		"field":  {&field, []string{"jobs", "retry", "--yes"}},
	} {
		t.Run(name, func(t *testing.T) {
			_, _, err := runApp(t, db, test.app, kong.DefaultEnvars("APP"), test.args...)
			require.Equal(t, ExitUsage, ExitCode(err))
			require.ErrorContains(t, err, "or a filter, on the command line")
		})
	}
}

func TestHostsThatSkipKongsHooksAreRefused(t *testing.T) {
	db := pgtest.New(t)
	db.InsertQueue(t, "default")
	id := db.Insert(t, pgtest.Job{State: rivertype.JobStateDiscarded})
	o := ops.New(db.Pool, db.Client)
	for flag, args := range map[string][]string{
		"yes":    {"jobs", "retry", "--failed"},
		"failed": {"jobs", "retry", "--yes"},
		"all":    {"queues", "pause"},
	} {
		t.Run(flag, func(t *testing.T) {
			run := func(option kong.Option, args ...string) error {
				var app struct{ Commands }
				parser, err := kong.New(&app, option)
				require.NoError(t, err)
				parsed, err := kong.Trace(parser, args)
				require.NoError(t, err)
				require.NoError(t, parsed.Reset())
				require.NoError(t, parsed.Resolve())
				_, err = parsed.Apply()
				require.NoError(t, err)
				return Run(t.Context(), parsed, &Env{Ops: o, Stdout: io.Discard, Stderr: io.Discard})
			}
			t.Setenv("APP_"+strings.ToUpper(flag), "true")
			config, err := kong.JSON(strings.NewReader(`{"` + flag + `": true}`))
			require.NoError(t, err)
			for _, option := range []kong.Option{kong.DefaultEnvars("APP"), kong.Resolvers(config)} {
				err := run(option, args...)
				require.ErrorContains(t, err, "--"+flag+" counts only on the command line")
				require.Equal(t, ExitUsage, ExitCode(err))
			}
			job, err := o.Get(t.Context(), id)
			require.NoError(t, err)
			require.Equal(t, rivertype.JobStateDiscarded, job.State)
			queues, err := o.Queues(t.Context())
			require.NoError(t, err)
			require.Nil(t, queues[0].PausedAt)

			require.NoError(t, run(kong.Name("acme"), "jobs", "list", "--failed"))
		})
	}
}

func TestEnvStillSetsWhatOnlyChangesTheOutput(t *testing.T) {
	db := pgtest.New(t)
	for range 3 {
		db.Insert(t, pgtest.Job{})
	}
	t.Setenv("APP_LIMIT", "2")
	stdout, _, err := runCommand(t, db, kong.DefaultEnvars("APP"), "jobs", "list")
	require.NoError(t, err)
	require.Equal(t, 2, strings.Count(stdout, "\n"))
}
