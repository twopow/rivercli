package ops_test

import (
	"context"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/riverdriver/riverpgxv5"
	"github.com/riverqueue/river/rivertype"
	"github.com/stretchr/testify/require"

	"github.com/twopow/rivercli/internal/pgtest"
	"github.com/twopow/rivercli/ops"
)

func setup(t *testing.T) (*pgtest.DB, *ops.Ops) {
	t.Helper()
	t.Parallel()
	db := pgtest.New(t)
	return db, ops.New(db.Pool, db.Client)
}

func jobIDs(jobs []*rivertype.JobRow) []int64 {
	ids := []int64{}
	for _, job := range jobs {
		ids = append(ids, job.ID)
	}
	return ids
}

func refIDs(refs []ops.JobRef) []int64 {
	ids := []int64{}
	for _, ref := range refs {
		ids = append(ids, ref.ID)
	}
	return ids
}

func TestFilterIsTheSameForListAndMatch(t *testing.T) {
	db, o := setup(t)
	unauthorized := "GET /things: 401 Unauthorized"
	retryable := db.Insert(t, pgtest.Job{State: rivertype.JobStateRetryable, Kind: "sync", Errors: []string{unauthorized}})
	discarded := db.Insert(t, pgtest.Job{State: rivertype.JobStateDiscarded, Kind: "email", Queue: "mail", Errors: []string{"timeout", unauthorized}})
	recovered := db.Insert(t, pgtest.Job{State: rivertype.JobStateRetryable, Kind: "sync", Errors: []string{unauthorized, "timeout"}})
	completed := db.Insert(t, pgtest.Job{State: rivertype.JobStateCompleted, Errors: []string{unauthorized}})
	pending := db.Insert(t, pgtest.Job{State: rivertype.JobStatePending})
	percent := db.Insert(t, pgtest.Job{State: rivertype.JobStateDiscarded, Kind: "disk", Errors: []string{`100% of C:\tmp_dir used`}})
	decoy := db.Insert(t, pgtest.Job{State: rivertype.JobStateDiscarded, Kind: "disk", Errors: []string{`100 parts of C:/tmpXdir used`}})

	for name, tc := range map[string]struct {
		filter ops.Filter
		want   []int64
	}{
		"everything":        {ops.Filter{}, []int64{decoy, percent, pending, completed, recovered, discarded, retryable}},
		"failed":            {ops.Filter{States: ops.FailedStates()}, []int64{decoy, percent, recovered, discarded, retryable}},
		"pending":           {ops.Filter{States: []rivertype.JobState{rivertype.JobStatePending}}, []int64{pending}},
		"kinds":             {ops.Filter{Kinds: []string{"sync", "email"}}, []int64{recovered, discarded, retryable}},
		"queue":             {ops.Filter{Queues: []string{"mail"}}, []int64{discarded}},
		"latest error only": {ops.Filter{States: ops.FailedStates(), Error: "401 unauthorized"}, []int64{discarded, retryable}},
		"error any state":   {ops.Filter{Error: "401 Unauthorized"}, []int64{completed, discarded, retryable}},
		"all combined":      {ops.Filter{States: ops.FailedStates(), Kinds: []string{"sync"}, Queues: []string{"default"}, Error: "401"}, []int64{retryable}},
		"percent escaped":   {ops.Filter{Error: "0% of"}, []int64{percent}},
		"under escaped":     {ops.Filter{Error: "tmp_dir"}, []int64{percent}},
		"backslash escaped": {ops.Filter{Error: `C:\tmp`}, []int64{percent}},
		"quote is literal":  {ops.Filter{Error: `' or true --`}, []int64{}},
	} {
		t.Run(name, func(t *testing.T) {
			page, err := o.List(t.Context(), ops.ListParams{Filter: tc.filter})
			require.NoError(t, err)
			require.Equal(t, tc.want, jobIDs(page.Jobs))

			refs, err := o.Match(t.Context(), tc.filter)
			require.NoError(t, err)
			require.Equal(t, tc.want, refIDs(refs))
			for i, ref := range refs {
				require.Equal(t, page.Jobs[i].State, ref.State)
			}
		})
	}

	t.Run("empty list", func(t *testing.T) {
		for name, filter := range map[string]ops.Filter{
			"states": {States: []rivertype.JobState{}}, "kinds": {Kinds: []string{}}, "queues": {Queues: []string{}},
		} {
			_, err := o.List(t.Context(), ops.ListParams{Filter: filter})
			require.ErrorContains(t, err, "empty list of "+name)
			_, err = o.Match(t.Context(), filter)
			require.ErrorContains(t, err, "empty list of "+name)
		}
	})

	t.Run("unknown state", func(t *testing.T) {
		filter := ops.Filter{States: []rivertype.JobState{"broken"}}
		_, err := o.List(t.Context(), ops.ListParams{Filter: filter})
		require.ErrorContains(t, err, `unknown job state "broken"`)
		_, err = o.Match(t.Context(), filter)
		require.ErrorContains(t, err, `unknown job state "broken"`)
	})
}

type recorder struct {
	sql  string
	args []any
}

func (r *recorder) TraceQueryStart(ctx context.Context, _ *pgx.Conn, data pgx.TraceQueryStartData) context.Context {
	r.sql, r.args = data.SQL, data.Args
	return ctx
}

func (r *recorder) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

func TestMatchFindsFewFailedJobsThroughAnIndex(t *testing.T) {
	db, _ := setup(t)
	for _, sql := range []string{
		"insert into " + db.Table("river_job") + " (state, kind, args, max_attempts, finalized_at)" +
			" select 'completed', 'bulk', '{}', 25, now() from generate_series(1, 3000)",
		"insert into " + db.Table("river_job") + " (state, kind, args, max_attempts, finalized_at)" +
			" select 'discarded', 'bulk', '{}', 25, now() from generate_series(1, 5)",
		"analyze " + db.Table("river_job"),
	} {
		_, err := db.Pool.Exec(t.Context(), sql)
		require.NoError(t, err)
	}
	for _, mode := range []pgx.QueryExecMode{
		pgx.QueryExecModeCacheStatement, pgx.QueryExecModeExec, pgx.QueryExecModeSimpleProtocol,
	} {
		t.Run(mode.String(), func(t *testing.T) {
			config, err := pgxpool.ParseConfig(db.URL)
			require.NoError(t, err)
			config.ConnConfig.DefaultQueryExecMode = mode
			seen := &recorder{}
			config.ConnConfig.Tracer = seen
			pool, err := pgxpool.NewWithConfig(t.Context(), config)
			require.NoError(t, err)
			defer pool.Close()
			refs, err := ops.New(pool, db.Client).Match(t.Context(), ops.Filter{States: ops.FailedStates()})
			require.NoError(t, err)
			require.Len(t, refs, 5)

			rows, err := pool.Query(t.Context(), "explain "+seen.sql, seen.args...)
			require.NoError(t, err)
			lines, err := pgx.CollectRows(rows, pgx.RowTo[string])
			require.NoError(t, err)
			require.Contains(t, strings.Join(lines, "\n"), "Index Cond: (state = ANY")
		})
	}
}

func TestListPages(t *testing.T) {
	db, o := setup(t)
	want := make([]int64, 5)
	for i := range want {
		want[len(want)-1-i] = db.Insert(t, pgtest.Job{})
	}

	var got []int64
	params := ops.ListParams{Limit: 2}
	for {
		page, err := o.List(t.Context(), params)
		require.NoError(t, err)
		got = append(got, jobIDs(page.Jobs)...)
		if page.Next == 0 {
			break
		}
		params.Before = page.Next
		db.Insert(t, pgtest.Job{})
	}
	require.Equal(t, want, got)

	for _, limit := range []int{-1, ops.MaxPageSize + 1} {
		_, err := o.List(t.Context(), ops.ListParams{Limit: limit})
		require.ErrorContains(t, err, "limit must be between")
	}
}

func TestGetAndLookup(t *testing.T) {
	db, o := setup(t)
	id := db.Insert(t, pgtest.Job{State: rivertype.JobStateDiscarded, Args: `{"n": 1}`, Errors: []string{"first", "second"}})

	job, err := o.Get(t.Context(), id)
	require.NoError(t, err)
	require.JSONEq(t, `{"n": 1}`, string(job.EncodedArgs))
	require.Len(t, job.Errors, 2)

	_, err = o.Get(t.Context(), id+1)
	require.ErrorIs(t, err, ops.ErrNotFound)

	refs, err := o.Lookup(t.Context(), []int64{id, id + 1})
	require.NoError(t, err)
	require.Equal(t, []ops.JobRef{{ID: id, State: rivertype.JobStateDiscarded}}, refs)

	refs, err = o.Lookup(t.Context(), nil)
	require.NoError(t, err)
	require.Empty(t, refs)
}

func TestSchemaFromSearchPath(t *testing.T) {
	db, _ := setup(t)
	id := db.Insert(t, pgtest.Job{State: rivertype.JobStateRetryable, Errors: []string{"401"}})

	config, err := pgxpool.ParseConfig(db.URL)
	require.NoError(t, err)
	config.ConnConfig.RuntimeParams["search_path"] = db.Schema
	pool, err := pgxpool.NewWithConfig(t.Context(), config)
	require.NoError(t, err)
	defer pool.Close()
	client, err := river.NewClient(riverpgxv5.New(pool), &river.Config{Logger: slog.New(slog.DiscardHandler)})
	require.NoError(t, err)
	o := ops.New(pool, client)

	refs, err := o.Match(t.Context(), ops.Filter{States: ops.FailedStates(), Error: "401"})
	require.NoError(t, err)
	require.Equal(t, []int64{id}, refIDs(refs))
	results, err := o.Retry(t.Context(), refs)
	require.NoError(t, err)
	require.Equal(t, ops.OutcomeRetried, results[0].Outcome)
	overview, err := o.Overview(t.Context(), ops.OverviewParams{})
	require.NoError(t, err)
	require.EqualValues(t, 1, overview.States.Total())
}

func TestQueues(t *testing.T) {
	db, o := setup(t)
	db.InsertQueue(t, "default")
	db.InsertQueue(t, "mail")
	paused := func() map[string]bool {
		queues, err := o.Queues(t.Context())
		require.NoError(t, err)
		got := map[string]bool{}
		for _, queue := range queues {
			got[queue.Name] = queue.PausedAt != nil
		}
		return got
	}
	require.Equal(t, map[string]bool{"default": false, "mail": false}, paused())
	require.NoError(t, o.PauseQueue(t.Context(), "mail"))
	require.Equal(t, map[string]bool{"default": false, "mail": true}, paused())
	require.NoError(t, o.ResumeQueue(t.Context(), "mail"))
	require.Equal(t, map[string]bool{"default": false, "mail": false}, paused())
	require.NoError(t, o.PauseQueue(t.Context(), ops.AllQueues))
	require.Equal(t, map[string]bool{"default": true, "mail": true}, paused())
	require.NoError(t, o.ResumeQueue(t.Context(), ops.AllQueues))
	require.Equal(t, map[string]bool{"default": false, "mail": false}, paused())

	require.ErrorIs(t, o.PauseQueue(t.Context(), "nope"), ops.ErrNotFound)
	require.ErrorIs(t, o.ResumeQueue(t.Context(), "nope"), ops.ErrNotFound)
}

func TestOverview(t *testing.T) {
	db, o := setup(t)

	empty, err := o.Overview(t.Context(), ops.OverviewParams{})
	require.NoError(t, err)
	require.Nil(t, empty.OldestWaiting)
	require.Empty(t, empty.TopErrors)

	db.Insert(t, pgtest.Job{State: rivertype.JobStateScheduled, ScheduledAt: time.Now().Add(time.Hour)})
	db.Insert(t, pgtest.Job{State: rivertype.JobStateRetryable, ScheduledAt: time.Now().Add(time.Hour)})
	for _, state := range []rivertype.JobState{rivertype.JobStatePending, rivertype.JobStateRunning, rivertype.JobStateCompleted, rivertype.JobStateCancelled, rivertype.JobStateDiscarded} {
		db.Insert(t, pgtest.Job{State: state, ScheduledAt: time.Now().Add(-time.Hour)})
	}
	future, err := o.Overview(t.Context(), ops.OverviewParams{})
	require.NoError(t, err)
	require.Nil(t, future.OldestWaiting, "none of them is due")
	for i, state := range []rivertype.JobState{rivertype.JobStateAvailable, rivertype.JobStateRetryable, rivertype.JobStateScheduled} {
		id := db.Insert(t, pgtest.Job{State: state, ScheduledAt: time.Now().Add(-time.Duration(i+1) * time.Minute)})
		overdue, err := o.Overview(t.Context(), ops.OverviewParams{})
		require.NoError(t, err)
		require.Equal(t, id, overdue.OldestWaiting.ID, state)
	}
	_, err = db.Pool.Exec(t.Context(), "truncate "+db.Table("river_job"))
	require.NoError(t, err)

	db.InsertQueue(t, "idle")
	db.InsertQueue(t, "mail")
	require.NoError(t, o.PauseQueue(t.Context(), "mail"))
	hourAgo := time.Now().Add(-time.Hour)
	db.Insert(t, pgtest.Job{Kind: "sync"})
	overdue := db.Insert(t, pgtest.Job{Kind: "email", Queue: "mail", State: rivertype.JobStateRetryable, ScheduledAt: hourAgo, Errors: []string{"401 Unauthorized\ntrace a"}})
	db.Insert(t, pgtest.Job{Kind: "email", Queue: "mail", State: rivertype.JobStateDiscarded, ScheduledAt: hourAgo.Add(-time.Hour), Errors: []string{"401 Unauthorized\r\ntrace b"}})
	db.Insert(t, pgtest.Job{Kind: "email", Queue: "mail", State: rivertype.JobStateDiscarded, Errors: []string{"timeout"}})
	db.Insert(t, pgtest.Job{State: rivertype.JobStateDiscarded, AttemptedAt: time.Now().Add(-25 * time.Hour), Errors: []string{"ancient"}})
	db.Insert(t, pgtest.Job{State: rivertype.JobStateCompleted, Errors: []string{"recovered"}})
	db.Insert(t, pgtest.Job{State: rivertype.JobStateScheduled, ScheduledAt: time.Now().Add(time.Hour)})

	overview, err := o.Overview(t.Context(), ops.OverviewParams{})
	require.NoError(t, err)
	require.Equal(t, ops.StateCounts{"available": 1, "retryable": 1, "discarded": 3, "completed": 1, "scheduled": 1}, overview.States)

	require.Len(t, overview.Queues, 3)
	require.Equal(t, "default", overview.Queues[0].Name)
	require.EqualValues(t, 4, overview.Queues[0].States.Total())
	require.Equal(t, "idle", overview.Queues[1].Name)
	require.Zero(t, overview.Queues[1].States.Total())
	require.Equal(t, "mail", overview.Queues[2].Name)
	require.NotNil(t, overview.Queues[2].PausedAt)
	require.Equal(t, ops.StateCounts{"retryable": 1, "discarded": 2}, overview.Queues[2].States)

	require.Len(t, overview.Kinds, 3)
	require.Equal(t, "email", overview.Kinds[0].Kind)
	require.EqualValues(t, 3, overview.Kinds[0].States.Total())

	require.Len(t, overview.TopErrors, 2)
	require.Equal(t, "401 Unauthorized", overview.TopErrors[0].Error)
	require.EqualValues(t, 2, overview.TopErrors[0].Count)
	require.Equal(t, "timeout", overview.TopErrors[1].Error)

	require.NotNil(t, overview.OldestWaiting)
	require.Equal(t, overdue, overview.OldestWaiting.ID)
	require.InDelta(t, time.Hour.Seconds(), overview.At.Sub(overview.OldestWaiting.Since).Seconds(), 30)

	wide, err := o.Overview(t.Context(), ops.OverviewParams{ErrorWindow: 72 * time.Hour, TopErrors: 1})
	require.NoError(t, err)
	require.Len(t, wide.TopErrors, 1)
}
