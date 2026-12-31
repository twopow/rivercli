package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"
	"testing/iotest"
	"time"

	"github.com/riverqueue/river/rivertype"
	"github.com/stretchr/testify/require"

	"github.com/twopow/rivercli/commands"
	"github.com/twopow/rivercli/internal/pgtest"
)

func setup(t *testing.T) *pgtest.DB {
	t.Helper()
	db := pgtest.New(t)
	t.Setenv("DATABASE_URL", db.URL)
	t.Setenv("RIVER_SCHEMA", db.Schema)
	return db
}

func states(t *testing.T, db *pgtest.DB) map[int64]string {
	t.Helper()
	rows, err := db.Pool.Query(t.Context(), "select id, state::text from "+db.Table("river_job"))
	require.NoError(t, err)
	defer rows.Close()
	got := map[int64]string{}
	for rows.Next() {
		var id int64
		var state string
		require.NoError(t, rows.Scan(&id, &state))
		got[id] = state
	}
	require.NoError(t, rows.Err())
	return got
}

func TestRetryByFilter(t *testing.T) {
	db := setup(t)
	retryable := db.Insert(t, pgtest.Job{State: rivertype.JobStateRetryable, Errors: []string{"401 Unauthorized"}})
	discarded := db.Insert(t, pgtest.Job{State: rivertype.JobStateDiscarded, Errors: []string{"401 Unauthorized"}})
	db.Insert(t, pgtest.Job{State: rivertype.JobStateDiscarded, Errors: []string{"401 Unauthorized", "timeout"}})
	db.Insert(t, pgtest.Job{State: rivertype.JobStateCompleted, Errors: []string{"401 Unauthorized"}})
	db.Insert(t, pgtest.Job{State: rivertype.JobStateRunning, Errors: []string{"401 Unauthorized"}})
	before := states(t, db)
	search := []string{"jobs", "retry", "--failed", "--error", "401 Unauthorized"}

	code, stdout, stderr := runCLI(t, search...)
	require.Equal(t, commands.ExitOK, code)
	require.Equal(t, "discarded\t1\twould_retry\nretryable\t1\twould_retry\n", stdout)
	require.Equal(t, "Dry run, nothing changed: would retry 2 of 2 jobs. Add --yes to go ahead.\n", stderr)
	require.Equal(t, before, states(t, db))

	code, _, _ = runCLI(t, append(search, "--yes=false")...)
	require.Equal(t, commands.ExitOK, code)
	require.Equal(t, before, states(t, db))

	_, stdout, stderr = runCLI(t, "jobs", "retry", "--error", "401")
	require.Contains(t, stdout, "completed\t1\twould_retry\n")
	require.Contains(t, stdout, "running\t1\twould_skip\n")
	require.Contains(t, stderr, "would retry 3 of 4 jobs. That would run 1 completed job again.")
	require.Equal(t, before, states(t, db))

	code, stdout, stderr = runCLI(t, append(search, "--yes")...)
	require.Equal(t, commands.ExitOK, code)
	require.Equal(t, "discarded\t1\tretried\nretryable\t1\tretried\n", stdout)
	require.Equal(t, "Retried 2 of 2 jobs.\n", stderr)
	before[retryable], before[discarded] = "available", "available"
	require.Equal(t, before, states(t, db))

	code, stdout, stderr = runCLI(t, append(search, "--yes")...)
	require.Equal(t, commands.ExitOK, code)
	require.Empty(t, stdout)
	require.Equal(t, "No jobs match.\n", stderr)
}

func TestRetryByFilterLeavesAJobThatCompletedSince(t *testing.T) {
	db := setup(t)
	id := db.Insert(t, pgtest.Job{State: rivertype.JobStateRetryable})
	awaited := db.CompleteWhenAwaited(t, id)
	code, stdout, stderr := runCLI(t, "jobs", "retry", "--failed", "--yes")
	require.True(t, awaited())
	require.Equal(t, commands.ExitOK, code)
	require.Equal(t, "completed\t1\tstate_changed\n", stdout)
	require.Equal(t, fmt.Sprintf("Job %d left alone: it's now completed.\nRetried 0 of 1 job.\n", id), stderr)
	require.Equal(t, "completed", states(t, db)[id])
}

func TestRetryByID(t *testing.T) {
	db := setup(t)
	completed := db.Insert(t, pgtest.Job{State: rivertype.JobStateCompleted})
	running := db.Insert(t, pgtest.Job{State: rivertype.JobStateRunning})
	other := db.Insert(t, pgtest.Job{State: rivertype.JobStateDiscarded})

	code, stdout, stderr := runCLI(t, "jobs", "retry", fmt.Sprint(completed), fmt.Sprint(running), fmt.Sprint(completed))
	require.Equal(t, commands.ExitOK, code)
	require.Equal(t, "completed\t1\tretried\nrunning\t1\tskipped\n", stdout)
	require.Equal(t, fmt.Sprintf("Job %d skipped: already running.\nRetried 1 of 2 jobs.\n", running), stderr)

	code, stdout, stderr = runCLI(t, "jobs", "retry", fmt.Sprint(other), "999999")
	require.Equal(t, commands.ExitPartial, code)
	require.Equal(t, "-\t1\tnot_found\ndiscarded\t1\tretried\n", stdout)
	require.Contains(t, stderr, "Job 999999 not found.\nRetried 1 of 2 jobs.\n")
	require.Equal(t, "available", states(t, db)[other])
}

func TestRetryReportsFailedJobs(t *testing.T) {
	db := setup(t)
	conflict := db.Insert(t, pgtest.Job{State: rivertype.JobStateDiscarded, UniqueKey: "k"})
	db.Insert(t, pgtest.Job{UniqueKey: "k"})
	fine := db.Insert(t, pgtest.Job{State: rivertype.JobStateDiscarded})

	code, stdout, stderr := runCLI(t, "jobs", "retry", "--failed", "--yes")
	require.Equal(t, commands.ExitPartial, code)
	require.Equal(t, "discarded\t1\tfailed\ndiscarded\t1\tretried\n", stdout)
	require.Contains(t, stderr, fmt.Sprintf("Job %d failed: ", conflict))
	require.Contains(t, stderr, "rivercli: 1 job failed, 0 not found\n")
	require.Equal(t, "available", states(t, db)[fine])
}

func TestRetryReportsCommittedChunksBeforeTheError(t *testing.T) {
	db := setup(t)
	for _, sql := range []string{
		"insert into " + db.Table("river_job") +
			" (state, kind, args, max_attempts, finalized_at) select 'discarded', 'bulk', '{}', 25, now() from generate_series(1, 250)",
		"create function " + db.Table("die") + `() returns trigger language plpgsql as $$
			begin
				if new.id = 150 then perform pg_terminate_backend(pg_backend_pid()); end if;
				return new;
			end $$`,
		"create trigger die before update on " + db.Table("river_job") +
			" for each row execute function " + db.Table("die") + "()",
	} {
		_, err := db.Pool.Exec(t.Context(), sql)
		require.NoError(t, err)
	}
	code, stdout, stderr := runCLI(t, "jobs", "retry", "--failed", "--yes")
	require.Equal(t, commands.ExitFailure, code)
	require.Equal(t, "discarded\t100\tretried\n", stdout)
	require.Contains(t, stderr, "Retried 100 of 250 jobs.\nrivercli: stopped early")
}

func TestIDPipe(t *testing.T) {
	db := setup(t)
	match := db.Insert(t, pgtest.Job{State: rivertype.JobStateDiscarded, Errors: []string{"401"}})
	db.Insert(t, pgtest.Job{State: rivertype.JobStateDiscarded, Errors: []string{"timeout"}})
	before := states(t, db)

	for _, verb := range []string{"retry", "cancel"} {
		for _, input := range []string{"", " \n\n"} {
			for _, args := range [][]string{{"-"}, {"-", "--yes"}} {
				code, stdout, stderr := runCLIWithInput(t, input, append([]string{"jobs", verb}, args...)...)
				require.Equal(t, commands.ExitOK, code)
				require.Empty(t, stdout)
				require.Equal(t, "No job IDs on stdin.\n", stderr)
				require.Equal(t, before, states(t, db))
			}
		}
		code, stdout, stderr := runCLIWithInput(t, fmt.Sprintf("%d\n\x1b[2Joops\n", match), "jobs", verb, "-")
		require.Equal(t, commands.ExitUsage, code)
		require.Empty(t, stdout)
		require.NotContains(t, stderr, "\x1b")
		require.Equal(t, before, states(t, db))
	}

	var stdout, stderr bytes.Buffer
	broken := io.MultiReader(strings.NewReader(fmt.Sprintf("%d\n", match)), iotest.ErrReader(errors.New("pipe broke")))
	require.Equal(t, commands.ExitFailure, run(t.Context(), []string{"jobs", "retry", "-"}, broken, &stdout, &stderr))
	require.Contains(t, stderr.String(), "pipe broke")
	require.Equal(t, before, states(t, db), "the list could be missing some")

	_, ids, _ := runCLI(t, "jobs", "list", "--ids", "--failed", "--error", "401")
	require.Equal(t, fmt.Sprintf("%d\n", match), ids)
	code, output, _ := runCLIWithInput(t, ids, "jobs", "retry", "-")
	require.Equal(t, commands.ExitOK, code)
	require.Equal(t, "discarded\t1\tretried\n", output)
	before[match] = "available"
	require.Equal(t, before, states(t, db))
}

func TestInterruptWhileReadingIDs(t *testing.T) {
	setup(t)
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	stdin, writer := io.Pipe()
	defer func() { _ = writer.Close() }()
	var stdout, stderr bytes.Buffer
	require.Equal(t, commands.ExitFailure, run(ctx, []string{"jobs", "retry", "-"}, stdin, &stdout, &stderr))
	require.Empty(t, stdout.String())
}

func TestCancel(t *testing.T) {
	db := setup(t)
	available := db.Insert(t, pgtest.Job{})
	running := db.Insert(t, pgtest.Job{State: rivertype.JobStateRunning})
	db.Insert(t, pgtest.Job{State: rivertype.JobStateCompleted})
	before := states(t, db)

	_, stdout, stderr := runCLI(t, "jobs", "cancel", "--kind", "example")
	require.Equal(t, "available\t1\twould_cancel\ncompleted\t1\twould_skip\nrunning\t1\twould_request_cancel\n", stdout)
	require.Contains(t, stderr, "would cancel 2 of 3 jobs")
	require.Equal(t, before, states(t, db))

	code, stdout, stderr := runCLI(t, "jobs", "cancel", "--kind", "example", "--yes")
	require.Equal(t, commands.ExitOK, code)
	require.Equal(t, "available\t1\tcancelled\ncompleted\t1\tskipped\nrunning\t1\tcancel_requested\n", stdout)
	require.Equal(t, "Cancelled 1 of 3 jobs. Asked 1 running job to stop.\n", stderr)
	before[available] = "cancelled"
	require.Equal(t, before, states(t, db))

	code, _, _ = runCLI(t, "jobs", "cancel", fmt.Sprint(running))
	require.Equal(t, commands.ExitOK, code)
}

func TestShowAndJSON(t *testing.T) {
	db := setup(t)
	message := "401 <Unauthorized>\nID: 7\x1b[2J\u202e\u009b"
	id := db.Insert(t, pgtest.Job{
		State: rivertype.JobStateRetryable, Args: `{"big": 12345678901234567890, "text": "a\u001b\u009b\u202eb"}`,
		Errors: []string{"first", message},
	})

	code, shown, _ := runCLI(t, "jobs", "show", fmt.Sprint(id))
	require.Equal(t, commands.ExitOK, code)
	require.Contains(t, shown, "State:         retryable\n")
	require.Contains(t, shown, `"big": 12345678901234567890`)
	require.Contains(t, shown, `"text": "a\u001b\u009b\u202eb"`)
	require.Contains(t, shown, "\nError on attempt 1, ")
	require.Contains(t, shown, "\n  401 <Unauthorized>\n  ID: 7[2J\n")
	require.NotContains(t, shown, "\x1b")

	_, listed, _ := runCLI(t, "jobs", "list", "--json")
	_, single, _ := runCLI(t, "jobs", "show", "--json", fmt.Sprint(id))
	require.Equal(t, listed, single)
	require.Equal(t, 1, strings.Count(listed, "\n"))
	for _, r := range "\x1b\u009b\u202e" {
		require.NotContains(t, listed, string(r))
	}
	var job struct {
		ID     int64                    `json:"id"`
		State  string                   `json:"state"`
		Args   map[string]any           `json:"args"`
		Tags   []string                 `json:"tags"`
		Errors []rivertype.AttemptError `json:"errors"`
	}
	require.NoError(t, json.Unmarshal([]byte(listed), &job))
	require.Equal(t, id, job.ID)
	require.Equal(t, "a\x1b\u009b\u202eb", job.Args["text"])
	require.NotNil(t, job.Tags)
	require.Len(t, job.Errors, 2)
	require.Equal(t, message, job.Errors[1].Error)

	code, stdout, stderr := runCLI(t, "jobs", "show", "999999")
	require.Equal(t, commands.ExitPartial, code)
	require.Empty(t, stdout)
	require.Equal(t, "rivercli: job 999999 not found\n", stderr)
}

func TestQueues(t *testing.T) {
	db := setup(t)
	db.InsertQueue(t, "default")
	db.InsertQueue(t, "mail")
	paused := func() string {
		_, stdout, _ := runCLI(t, "queues", "list")
		var names []string
		for line := range strings.Lines(stdout) {
			fields := strings.Split(line, "\t")
			require.Len(t, fields, 4)
			if fields[1] == "paused" {
				names = append(names, fields[0])
			}
		}
		return strings.Join(names, " ")
	}
	require.Empty(t, paused())
	code, stdout, stderr := runCLI(t, "queues", "pause", "mail")
	require.Equal(t, commands.ExitOK, code)
	require.Empty(t, stdout)
	require.Equal(t, "Paused queue \"mail\".\n", stderr)
	require.Equal(t, "mail", paused())
	_, _, _ = runCLI(t, "queues", "pause", "--all")
	require.Equal(t, "default mail", paused())
	_, _, _ = runCLI(t, "queues", "resume", "mail")
	require.Equal(t, "default", paused())
	_, _, _ = runCLI(t, "queues", "resume", "--all")
	require.Empty(t, paused())

	code, _, stderr = runCLI(t, "queues", "pause", "nope")
	require.Equal(t, commands.ExitFailure, code)
	require.Equal(t, "rivercli: queue \"nope\" not found\n", stderr)

	_, stdout, _ = runCLI(t, "queues", "list", "--json")
	lines := strings.Split(strings.TrimSpace(stdout), "\n")
	require.Len(t, lines, 2)
	for _, line := range lines {
		require.True(t, json.Valid([]byte(line)))
	}
}

func TestCounts(t *testing.T) {
	db := setup(t)
	db.InsertQueue(t, "idle")
	db.Insert(t, pgtest.Job{State: rivertype.JobStateDiscarded, Kind: "mail", Errors: []string{"401 Unauthorized"}})
	oldest := db.Insert(t, pgtest.Job{ScheduledAt: time.Now().Add(-time.Hour)})

	code, stdout, stderr := runCLI(t, "counts")
	require.Equal(t, commands.ExitOK, code)
	require.Empty(t, stderr)
	for _, line := range []string{
		"state\tdiscarded\t1\n", "state\trunning\t0\n", "state\ttotal\t2\n",
		"queue\tidle\ttotal\t0\n", "queue\tdefault\tavailable\t1\n", "queue\tdefault\ttotal\t2\n",
		"kind\tmail\tdiscarded\t1\n", "\t401 Unauthorized\n", fmt.Sprintf("oldest_waiting\t%d\t", oldest),
	} {
		require.Contains(t, stdout, line)
	}

	_, stdout, _ = runCLI(t, "counts", "--json")
	var counts struct {
		States    map[string]int  `json:"states"`
		Queues    []any           `json:"queues"`
		TopErrors []any           `json:"top_errors"`
		Oldest    json.RawMessage `json:"oldest_waiting"`
	}
	require.NoError(t, json.Unmarshal([]byte(stdout), &counts))
	require.Len(t, counts.States, len(rivertype.JobStates()))
	require.Equal(t, 1, counts.States["discarded"])
	require.Len(t, counts.Queues, 2)
	require.Len(t, counts.TopErrors, 1)
	require.NotEqual(t, "null", string(counts.Oldest))
}
