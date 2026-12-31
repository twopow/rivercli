package ops_test

import (
	"testing"

	"github.com/riverqueue/river/rivertype"
	"github.com/stretchr/testify/require"

	"github.com/twopow/rivercli/internal/pgtest"
	"github.com/twopow/rivercli/ops"
)

func TestRetryEveryState(t *testing.T) {
	db, o := setup(t)
	for _, state := range rivertype.JobStates() {
		id := db.Insert(t, pgtest.Job{State: state, Attempt: 3, MaxAttempts: 3})
		results, err := o.Retry(t.Context(), []ops.JobRef{{ID: id}})
		require.NoError(t, err)
		require.Equal(t, []ops.JobResult{{ID: id, State: state, Outcome: ops.RetryOutcome(state)}}, results)

		job, err := o.Get(t.Context(), id)
		require.NoError(t, err)
		if state == rivertype.JobStateRunning || state == rivertype.JobStateAvailable {
			require.Equal(t, ops.OutcomeSkipped, results[0].Outcome)
			require.Equal(t, state, job.State)
			require.Equal(t, 3, job.MaxAttempts)
			continue
		}
		require.Equal(t, ops.OutcomeRetried, results[0].Outcome)
		require.Equal(t, rivertype.JobStateAvailable, job.State)
		require.Equal(t, 4, job.MaxAttempts)
	}
}

func TestCancelEveryState(t *testing.T) {
	db, o := setup(t)
	for state, want := range map[rivertype.JobState]struct {
		outcome ops.Outcome
		state   rivertype.JobState
	}{
		rivertype.JobStateAvailable: {ops.OutcomeCancelled, rivertype.JobStateCancelled},
		rivertype.JobStatePending:   {ops.OutcomeCancelled, rivertype.JobStateCancelled},
		rivertype.JobStateRetryable: {ops.OutcomeCancelled, rivertype.JobStateCancelled},
		rivertype.JobStateScheduled: {ops.OutcomeCancelled, rivertype.JobStateCancelled},
		rivertype.JobStateRunning:   {ops.OutcomeCancelRequested, rivertype.JobStateRunning},
		rivertype.JobStateCancelled: {ops.OutcomeSkipped, rivertype.JobStateCancelled},
		rivertype.JobStateCompleted: {ops.OutcomeSkipped, rivertype.JobStateCompleted},
		rivertype.JobStateDiscarded: {ops.OutcomeSkipped, rivertype.JobStateDiscarded},
	} {
		id := db.Insert(t, pgtest.Job{State: state})
		results, err := o.Cancel(t.Context(), []ops.JobRef{{ID: id, State: state}})
		require.NoError(t, err)
		require.Equal(t, want.outcome, results[0].Outcome, state)
		job, err := o.Get(t.Context(), id)
		require.NoError(t, err)
		require.Equal(t, want.state, job.State, state)
	}
}

func TestRetryLeavesDriftedAndMissingJobs(t *testing.T) {
	db, o := setup(t)
	id := db.Insert(t, pgtest.Job{State: rivertype.JobStateCompleted})
	results, err := o.Retry(t.Context(), []ops.JobRef{
		{ID: id, State: rivertype.JobStateRetryable},
		{ID: id, State: rivertype.JobStateRetryable},
		{ID: id + 1},
	})
	require.NoError(t, err)
	require.Equal(t, []ops.JobResult{
		{ID: id, State: rivertype.JobStateCompleted, Outcome: ops.OutcomeStateChanged},
		{ID: id + 1, Outcome: ops.OutcomeNotFound},
	}, results)
	job, err := o.Get(t.Context(), id)
	require.NoError(t, err)
	require.Equal(t, rivertype.JobStateCompleted, job.State)
}

func TestRetryWaitsForAJobThatIsFinishing(t *testing.T) {
	db, o := setup(t)
	id := db.Insert(t, pgtest.Job{State: rivertype.JobStateRetryable})
	awaited := db.CompleteWhenAwaited(t, id)
	results, err := o.Retry(t.Context(), []ops.JobRef{{ID: id, State: rivertype.JobStateRetryable}})
	require.True(t, awaited())
	require.NoError(t, err)
	require.Equal(t, []ops.JobResult{{ID: id, State: rivertype.JobStateCompleted, Outcome: ops.OutcomeStateChanged}}, results)
}

func TestRetryIsolatesUniqueConflicts(t *testing.T) {
	db, o := setup(t)
	before := db.Insert(t, pgtest.Job{State: rivertype.JobStateDiscarded})
	conflict := db.Insert(t, pgtest.Job{State: rivertype.JobStateDiscarded, UniqueKey: "k"})
	db.Insert(t, pgtest.Job{UniqueKey: "k"})
	after := db.Insert(t, pgtest.Job{State: rivertype.JobStateDiscarded})

	refs, err := o.Match(t.Context(), ops.Filter{States: ops.FailedStates()})
	require.NoError(t, err)
	results, err := o.Retry(t.Context(), refs)
	require.NoError(t, err)
	require.Len(t, results, 3)
	outcomes := map[int64]ops.Outcome{}
	for _, result := range results {
		outcomes[result.ID] = result.Outcome
	}
	require.Equal(t, map[int64]ops.Outcome{
		before: ops.OutcomeRetried, conflict: ops.OutcomeFailed, after: ops.OutcomeRetried,
	}, outcomes)
	require.ErrorContains(t, results[1].Err, "river_job_unique_idx")

	remaining, err := o.Match(t.Context(), ops.Filter{States: ops.FailedStates()})
	require.NoError(t, err)
	require.Equal(t, []int64{conflict}, refIDs(remaining))
}

func TestRetryCrossesChunks(t *testing.T) {
	db, o := setup(t)
	_, err := db.Pool.Exec(t.Context(), "insert into "+db.Table("river_job")+
		" (state, kind, args, max_attempts, finalized_at) select 'discarded', 'bulk', '{}', 25, now() from generate_series(1, 250)")
	require.NoError(t, err)
	filter := ops.Filter{States: ops.FailedStates()}
	refs, err := o.Match(t.Context(), filter)
	require.NoError(t, err)
	require.Len(t, refs, 250)

	results, err := o.Retry(t.Context(), refs)
	require.NoError(t, err)
	require.Len(t, results, 250)
	refs, err = o.Match(t.Context(), filter)
	require.NoError(t, err)
	require.Empty(t, refs)
}

func TestRetryKeepsCommittedResultsWhenTheConnectionDies(t *testing.T) {
	db, o := setup(t)
	_, err := db.Pool.Exec(t.Context(), "insert into "+db.Table("river_job")+
		" (state, kind, args, max_attempts, finalized_at) select 'discarded', 'bulk', '{}', 25, now() from generate_series(1, 250)")
	require.NoError(t, err)
	_, err = db.Pool.Exec(t.Context(), "create function "+db.Table("die")+`() returns trigger language plpgsql as $$
		begin
			if new.id = 150 then perform pg_terminate_backend(pg_backend_pid()); end if;
			return new;
		end $$`)
	require.NoError(t, err)
	_, err = db.Pool.Exec(t.Context(), "create trigger die before update on "+db.Table("river_job")+
		" for each row execute function "+db.Table("die")+"()")
	require.NoError(t, err)

	filter := ops.Filter{States: ops.FailedStates()}
	refs, err := o.Match(t.Context(), filter)
	require.NoError(t, err)
	results, err := o.Retry(t.Context(), refs)
	require.ErrorContains(t, err, "job 150: ")
	require.ErrorContains(t, err, "57P01")
	require.Len(t, results, 100)

	refs, err = o.Match(t.Context(), filter)
	require.NoError(t, err)
	require.Len(t, refs, 150)
}
