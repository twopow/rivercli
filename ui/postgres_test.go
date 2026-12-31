package ui

import (
	"testing"

	"github.com/riverqueue/river/rivertype"
	"github.com/stretchr/testify/require"

	"github.com/twopow/rivercli/internal/pgtest"
	"github.com/twopow/rivercli/ops"
)

func TestExpiredTokenOnPostgres(t *testing.T) {
	db := pgtest.New(t)
	var failed []int64
	for range 30 {
		failed = append(failed,
			db.Insert(t, pgtest.Job{State: rivertype.JobStateRetryable, Errors: []string{"fetch: 401 Unauthorized"}}),
			db.Insert(t, pgtest.Job{State: rivertype.JobStateDiscarded, Errors: []string{"timeout", "fetch: 401 Unauthorized"}}))
	}
	done := db.Insert(t, pgtest.Job{State: rivertype.JobStateCompleted, Errors: []string{"fetch: 401 Unauthorized"}})
	other := db.Insert(t, pgtest.Job{State: rivertype.JobStateDiscarded, Errors: []string{"fetch: 401 Unauthorized", "timeout"}})
	o := ops.New(db.Pool, db.Client)

	h := start(t, o, 100, 15, ops.Filter{})
	h.press("/")
	h.write("401 unauthorized")
	h.press("enter", "right", "A", "r")
	require.Regexp(t, `discarded +30 +will run`, h.screen())
	require.Regexp(t, `retryable +30 +will run`, h.screen())
	h.press("y")
	require.Contains(t, h.screen(), "Requeued 60 jobs.")
	require.Contains(t, h.screen(), "No jobs match.")

	refs, err := o.Match(t.Context(), ops.Filter{States: []rivertype.JobState{rivertype.JobStateAvailable}})
	require.NoError(t, err)
	var got []int64
	for _, ref := range refs {
		got = append(got, ref.ID)
	}
	require.ElementsMatch(t, failed, got)

	h.press("x", "down", "enter")
	require.Contains(t, h.screen(), "completed")
	h.press("esc", "up", "enter", "c")
	require.Contains(t, h.screen(), "Nothing to cancel")
	kept, err := o.Lookup(t.Context(), []int64{done, other})
	require.NoError(t, err)
	require.Equal(t, []ops.JobRef{{ID: other, State: rivertype.JobStateDiscarded}, {ID: done, State: rivertype.JobStateCompleted}}, kept)
}
