package ops_test

import (
	"context"
	"log/slog"
	"net/url"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/riverdriver/riverpgxv5"
	"github.com/riverqueue/river/rivertype"
	"github.com/stretchr/testify/require"

	"github.com/twopow/rivercli/internal/pgtest"
	"github.com/twopow/rivercli/ops"
)

func alsoNotifying(t *testing.T, searchPath, schema, other string) *ops.Ops {
	t.Helper()
	dsn, err := url.Parse(pgtest.New(t).URL)
	require.NoError(t, err)
	query := dsn.Query()
	query.Set("search_path", searchPath)
	dsn.RawQuery = query.Encode()
	pool, err := pgxpool.New(t.Context(), dsn.String())
	require.NoError(t, err)
	t.Cleanup(pool.Close)
	client := func(schema string) *river.Client[pgx.Tx] {
		client, err := river.NewClient(riverpgxv5.New(pool), &river.Config{Schema: schema, Logger: slog.New(slog.DiscardHandler)})
		require.NoError(t, err)
		return client
	}
	o := ops.New(pool, client(schema))
	o.AlsoNotify(client(other))
	return o
}

func TestAlsoNotifyNeverChangesAnotherRiver(t *testing.T) {
	mine, theirs := pgtest.New(t), pgtest.New(t)
	both := []*pgtest.DB{mine, theirs}
	var id int64
	for _, db := range both {
		db.InsertQueue(t, "default")
		db.InsertQueue(t, "paused")
		require.NoError(t, ops.New(db.Pool, db.Client).PauseQueue(t.Context(), "paused"))
		db.Insert(t, pgtest.Job{})
		id = db.Insert(t, pgtest.Job{State: rivertype.JobStateRunning})
	}
	for name, clients := range map[string][3]string{
		"unnamed leads elsewhere": {theirs.Schema + "," + mine.Schema, mine.Schema, ""},
		"named leads elsewhere":   {mine.Schema, "", theirs.Schema},
		"named leads nowhere":     {mine.Schema, "", "missing"},
	} {
		t.Run(name, func(t *testing.T) {
			o := alsoNotifying(t, clients[0], clients[1], clients[2])
			const refused = "a client given to AlsoNotify leads to other tables"
			require.ErrorContains(t, o.PauseQueue(t.Context(), "default"), refused)
			require.ErrorContains(t, o.PauseQueue(t.Context(), ops.AllQueues), refused)
			require.ErrorContains(t, o.ResumeQueue(t.Context(), "paused"), refused)
			for _, change := range []func() ([]ops.JobResult, error){
				func() ([]ops.JobResult, error) { return o.Cancel(t.Context(), []ops.JobRef{{ID: id - 1}, {ID: id}}) },
				func() ([]ops.JobResult, error) { return o.Retry(t.Context(), []ops.JobRef{{ID: id - 1}, {ID: id}}) },
			} {
				results, err := change()
				require.ErrorContains(t, err, refused)
				require.Empty(t, results)
			}
			for _, db := range both {
				o := ops.New(db.Pool, db.Client)
				queues, err := o.Queues(t.Context())
				require.NoError(t, err)
				require.Nil(t, queues[0].PausedAt)
				require.NotNil(t, queues[1].PausedAt)
				running, err := o.Get(t.Context(), id)
				require.NoError(t, err)
				require.Equal(t, rivertype.JobStateRunning, running.State)
				require.NotContains(t, string(running.Metadata), "cancel_attempted_at")
				waiting, err := o.Get(t.Context(), id-1)
				require.NoError(t, err)
				require.Equal(t, rivertype.JobStateAvailable, waiting.State)
			}
		})
	}
}

func TestAlsoNotifyComparesBothTables(t *testing.T) {
	for _, table := range []string{"river_job", "river_queue"} {
		t.Run(table, func(t *testing.T) {
			db := pgtest.New(t)
			db.InsertQueue(t, "default")
			id := db.Insert(t, pgtest.Job{State: rivertype.JobStateRunning})
			other := db.Schema + "_app"
			quoted := pgx.Identifier{other}.Sanitize()
			_, err := db.Pool.Exec(t.Context(), "create schema "+quoted+" create table "+table+" (like "+db.Table(table)+")")
			require.NoError(t, err)
			t.Cleanup(func() {
				_, err := db.Pool.Exec(context.Background(), "drop schema "+quoted+" cascade")
				require.NoError(t, err)
			})
			o := alsoNotifying(t, other+","+db.Schema, db.Schema, "")
			require.ErrorContains(t, o.PauseQueue(t.Context(), "default"), "leads to other tables")
			_, err = o.Cancel(t.Context(), []ops.JobRef{{ID: id}})
			require.ErrorContains(t, err, "leads to other tables")
		})
	}
}

func TestAlsoNotifyWithTheSameTables(t *testing.T) {
	db := pgtest.New(t)
	db.InsertQueue(t, "default")
	id := db.Insert(t, pgtest.Job{State: rivertype.JobStateRunning})
	o := alsoNotifying(t, db.Schema, db.Schema, "")
	require.NoError(t, o.PauseQueue(t.Context(), "default"))
	queues, err := o.Queues(t.Context())
	require.NoError(t, err)
	require.NotNil(t, queues[0].PausedAt)
	require.NoError(t, o.ResumeQueue(t.Context(), "default"))
	require.ErrorIs(t, o.PauseQueue(t.Context(), "nope"), ops.ErrNotFound)
	results, err := o.Cancel(t.Context(), []ops.JobRef{{ID: id}})
	require.NoError(t, err)
	require.Equal(t, []ops.JobResult{{ID: id, State: rivertype.JobStateRunning, Outcome: ops.OutcomeCancelRequested}}, results)
}
