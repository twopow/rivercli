package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/riverdriver/riverpgxv5"
	"github.com/riverqueue/river/rivermigrate"
	"github.com/stretchr/testify/require"
	"github.com/twopow/rivercli/commands"
	"github.com/twopow/rivercli/ui"
)

type syncArgs struct {
	Account string `json:"account"`
}

func (syncArgs) Kind() string { return "sync" }

type syncWorker struct {
	river.WorkerDefaults[syncArgs]
	tokenValid atomic.Bool
}

func (w *syncWorker) Work(context.Context, *river.Job[syncArgs]) error {
	if !w.tokenValid.Load() {
		return errors.New("fetch account: 401 Unauthorized")
	}
	return nil
}

func TestRequeueAfterTokenExpired(t *testing.T) {
	config, pool := setup(t)
	worker := &syncWorker{}
	workers := river.NewWorkers()
	river.AddWorker(workers, worker)
	client, err := river.NewClient(riverpgxv5.New(pool), &river.Config{
		Schema:            config.Jobs.Schema,
		Logger:            slog.New(slog.DiscardHandler),
		Queues:            map[string]river.QueueConfig{river.QueueDefault: {MaxWorkers: 5}},
		Workers:           workers,
		FetchPollInterval: 100 * time.Millisecond,
	})
	require.NoError(t, err)
	require.NoError(t, client.Start(t.Context()))
	t.Cleanup(func() { require.NoError(t, client.Stop(context.Background())) })
	for _, account := range []string{"a", "b", "c"} {
		_, err := client.Insert(t.Context(), syncArgs{account}, &river.InsertOpts{MaxAttempts: 1})
		require.NoError(t, err)
	}

	path := filepath.Join(t.TempDir(), "config.json")
	encoded, err := json.Marshal(config)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(path, encoded, 0o600))
	jobs := func(stdin string, args ...string) string {
		t.Helper()
		var stdout, stderr bytes.Buffer
		err := run(t.Context(), append([]string{"--config", path}, args...), strings.NewReader(stdin), &stdout, &stderr)
		require.Equal(t, commands.ExitOK, commands.ExitCode(err), err)
		return stdout.String()
	}
	count := func(want int, filter ...string) {
		t.Helper()
		require.Eventually(t, func() bool {
			return strings.Count(jobs("", append([]string{"jobs", "list"}, filter...)...), "\n") == want
		}, 10*time.Second, 50*time.Millisecond)
	}
	search := []string{"--failed", "--error", "401 Unauthorized"}
	count(3, search...)
	worker.tokenValid.Store(true)

	require.Equal(t, "discarded\t3\twould_retry\n", jobs("", append([]string{"jobs", "retry"}, search...)...))
	count(3, search...)

	ids := jobs("", append([]string{"jobs", "list", "--ids", "--limit", "1"}, search...)...)
	require.Equal(t, "discarded\t1\tretried\n", jobs(ids, "jobs", "retry", "-"))
	require.Equal(t, "discarded\t2\tretried\n", jobs("", append([]string{"jobs", "retry", "--yes"}, search...)...))
	count(3, "--state", "completed")
	count(0, search...)

	err = run(t.Context(), []string{"--config", path, "ui"}, strings.NewReader(""), io.Discard, io.Discard)
	require.ErrorIs(t, err, ui.ErrNotTerminal)
}

func setup(t *testing.T) (*Config, *pgxpool.Pool) {
	t.Helper()
	config := &Config{}
	config.Database.DSN = os.Getenv("RIVERCLI_TEST_DATABASE_URL")
	if config.Database.DSN == "" {
		t.Skip("RIVERCLI_TEST_DATABASE_URL is not set; run `just test`")
	}
	config.Jobs.Schema = "rivercli_test_" + strings.ToLower(rand.Text())
	quoted := pgx.Identifier{config.Jobs.Schema}.Sanitize()

	pool, err := pgxpool.New(t.Context(), config.Database.DSN)
	require.NoError(t, err)
	t.Cleanup(pool.Close)
	_, err = pool.Exec(t.Context(), "create schema "+quoted)
	require.NoError(t, err)
	t.Cleanup(func() {
		_, err := pool.Exec(context.Background(), "drop schema "+quoted+" cascade")
		require.NoError(t, err)
	})
	migrator, err := rivermigrate.New(riverpgxv5.New(pool), &rivermigrate.Config{
		Schema: config.Jobs.Schema, Logger: slog.New(slog.DiscardHandler),
	})
	require.NoError(t, err)
	_, err = migrator.Migrate(t.Context(), rivermigrate.DirectionUp, nil)
	require.NoError(t, err)
	return config, pool
}
