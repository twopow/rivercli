package pgtest

import (
	"context"
	"crypto/rand"
	"log/slog"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/riverdriver/riverpgxv5"
	"github.com/riverqueue/river/rivermigrate"
	"github.com/riverqueue/river/rivertype"
	"github.com/stretchr/testify/require"
)

const URLVar = "RIVERCLI_TEST_DATABASE_URL"

type DB struct {
	URL    string
	Schema string
	Pool   *pgxpool.Pool
	Client *river.Client[pgx.Tx]
}

func New(t *testing.T) *DB {
	t.Helper()
	url := os.Getenv(URLVar)
	if url == "" {
		t.Skipf("%s is not set; run `just test`", URLVar)
	}
	schema := "rivercli_test_" + strings.ToLower(rand.Text())
	quoted := pgx.Identifier{schema}.Sanitize()

	pool, err := pgxpool.New(t.Context(), url)
	require.NoError(t, err)
	t.Cleanup(pool.Close)
	_, err = pool.Exec(t.Context(), "create schema "+quoted)
	require.NoError(t, err)
	t.Cleanup(func() {
		_, err := pool.Exec(context.Background(), "drop schema "+quoted+" cascade")
		require.NoError(t, err)
	})

	driver := riverpgxv5.New(pool)
	logger := slog.New(slog.DiscardHandler)
	migrator, err := rivermigrate.New(driver, &rivermigrate.Config{Schema: schema, Logger: logger})
	require.NoError(t, err)
	_, err = migrator.Migrate(t.Context(), rivermigrate.DirectionUp, nil)
	require.NoError(t, err)

	client, err := river.NewClient(driver, &river.Config{Schema: schema, Logger: logger})
	require.NoError(t, err)
	return &DB{URL: url, Schema: schema, Pool: pool, Client: client}
}

func (db *DB) Table(name string) string {
	return pgx.Identifier{db.Schema, name}.Sanitize()
}

type Job struct {
	State       rivertype.JobState
	Kind        string
	Queue       string
	Args        string
	Attempt     int
	MaxAttempts int
	Errors      []string
	AttemptedAt time.Time
	ScheduledAt time.Time
	UniqueKey   string
}

func (db *DB) Insert(t *testing.T, job Job) int64 {
	t.Helper()
	now := time.Now()
	orDefault := func(value *string, fallback string) {
		if *value == "" {
			*value = fallback
		}
	}
	orDefault(&job.Kind, "example")
	orDefault(&job.Queue, "default")
	orDefault(&job.Args, "{}")
	if job.State == "" {
		job.State = rivertype.JobStateAvailable
	}
	if job.MaxAttempts == 0 {
		job.MaxAttempts = 25
	}
	if job.Attempt == 0 {
		job.Attempt = len(job.Errors)
	}
	if job.ScheduledAt.IsZero() {
		job.ScheduledAt = now
	}
	if job.AttemptedAt.IsZero() && job.Attempt > 0 {
		job.AttemptedAt = now
	}
	var finalizedAt, attemptedAt *time.Time
	if !job.AttemptedAt.IsZero() {
		attemptedAt = &job.AttemptedAt
	}
	switch job.State {
	case rivertype.JobStateCancelled, rivertype.JobStateCompleted, rivertype.JobStateDiscarded:
		finalizedAt = &now
	}
	var attempts []rivertype.AttemptError
	for i, message := range job.Errors {
		attempts = append(attempts, rivertype.AttemptError{At: now, Attempt: i + 1, Error: message})
	}
	var uniqueKey []byte
	var uniqueStates *string
	if job.UniqueKey != "" {
		uniqueKey = []byte(job.UniqueKey)
		// every state but cancelled and discarded, river's default
		states := "11110101"
		uniqueStates = &states
	}

	var id int64
	err := db.Pool.QueryRow(t.Context(), `
		insert into `+db.Table("river_job")+` (
			state, kind, queue, args, attempt, max_attempts, errors,
			attempted_at, scheduled_at, finalized_at, unique_key, unique_states
		) values (
			$1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12::text::bit(8)
		) returning id`,
		string(job.State), job.Kind, job.Queue, job.Args, job.Attempt, job.MaxAttempts, attempts,
		attemptedAt, job.ScheduledAt, finalizedAt, uniqueKey, uniqueStates,
	).Scan(&id)
	require.NoError(t, err)
	return id
}

// CompleteWhenAwaited completes a job in a transaction that commits once another waits for
// it. The returned func says whether one did.
func (db *DB) CompleteWhenAwaited(t *testing.T, id int64) func() bool {
	t.Helper()
	tx, err := db.Pool.Begin(t.Context())
	require.NoError(t, err)
	_, err = tx.Exec(t.Context(), "update "+db.Table("river_job")+" set state = 'completed', finalized_at = now() where id = $1", id)
	require.NoError(t, err)
	var pid int
	require.NoError(t, tx.QueryRow(t.Context(), "select pg_backend_pid()").Scan(&pid))

	awaited := make(chan bool, 1)
	go func() {
		waiting := false
		for start := time.Now(); !waiting && time.Since(start) < 10*time.Second; time.Sleep(5 * time.Millisecond) {
			_ = db.Pool.QueryRow(t.Context(),
				"select exists (select from pg_locks where not granted and $1 = any(pg_blocking_pids(pid)))", pid).Scan(&waiting)
		}
		awaited <- tx.Commit(t.Context()) == nil && waiting
	}()
	return func() bool { return <-awaited }
}

func (db *DB) InsertQueue(t *testing.T, name string) {
	t.Helper()
	_, err := db.Pool.Exec(t.Context(), "insert into "+db.Table("river_queue")+" (name, updated_at) values ($1, now())", name)
	require.NoError(t, err)
}
