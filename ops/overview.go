package ops

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"
)

const (
	DefaultErrorWindow = 24 * time.Hour
	DefaultTopErrors   = 10
)

type OverviewParams struct {
	// how far back TopErrors looks; zero means DefaultErrorWindow
	ErrorWindow time.Duration
	// zero means DefaultTopErrors
	TopErrors int
}

type StateCounts map[rivertype.JobState]int64

func (c StateCounts) Total() int64 {
	var total int64
	for _, n := range c {
		total += n
	}
	return total
}

type QueueCounts struct {
	Name     string
	PausedAt *time.Time
	States   StateCounts
}

type KindCounts struct {
	Kind   string
	States StateCounts
}

type ErrorCount struct {
	// first line of the error, usable as Filter.Error
	Error    string
	Count    int64
	LatestAt time.Time
}

type WaitingJob struct {
	ID    int64
	Kind  string
	Queue string
	Since time.Time
}

type Overview struct {
	// database clock, so ages don't depend on the local one
	At     time.Time
	States StateCounts
	Queues []QueueCounts
	Kinds  []KindCounts
	// failed jobs only, most common first
	TopErrors []ErrorCount
	// nil when nothing is due
	OldestWaiting *WaitingJob
}

func (o *Ops) Overview(ctx context.Context, params OverviewParams) (*Overview, error) {
	if params.ErrorWindow == 0 {
		params.ErrorWindow = DefaultErrorWindow
	}
	if params.TopErrors == 0 {
		params.TopErrors = DefaultTopErrors
	}
	if params.ErrorWindow < 0 || params.TopErrors < 0 {
		return nil, errors.New("error window and top errors must be positive")
	}

	overview := &Overview{States: StateCounts{}}
	options := pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}
	err := pgx.BeginTxFunc(ctx, o.pool, options, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, "select now()").Scan(&overview.At); err != nil {
			return err
		}
		if err := o.loadCounts(ctx, tx, overview); err != nil {
			return err
		}
		if err := o.loadTopErrors(ctx, tx, overview, params); err != nil {
			return err
		}
		return o.loadOldestWaiting(ctx, tx, overview)
	})
	if err != nil {
		return nil, fmt.Errorf("load overview: %w", err)
	}
	return overview, nil
}

func (o *Ops) loadCounts(ctx context.Context, tx pgx.Tx, overview *Overview) error {
	registered, err := o.client.QueueListTx(ctx, tx, river.NewQueueListParams().First(maxQueues))
	if err != nil {
		return err
	}
	queues := map[string]*QueueCounts{}
	for _, queue := range registered.Queues {
		queues[queue.Name] = &QueueCounts{Name: queue.Name, PausedAt: queue.PausedAt, States: StateCounts{}}
	}
	kinds := map[string]*KindCounts{}

	rows, err := tx.Query(ctx, "select queue, kind, state::text, count(*) from "+
		o.qualify("river_job")+" group by queue, kind, state")
	if err != nil {
		return err
	}
	var (
		queue, kind string
		state       rivertype.JobState
		count       int64
	)
	_, err = pgx.ForEachRow(rows, []any{&queue, &kind, &state, &count}, func() error {
		if queues[queue] == nil {
			queues[queue] = &QueueCounts{Name: queue, States: StateCounts{}}
		}
		if kinds[kind] == nil {
			kinds[kind] = &KindCounts{Kind: kind, States: StateCounts{}}
		}
		overview.States[state] += count
		queues[queue].States[state] += count
		kinds[kind].States[state] += count
		return nil
	})
	if err != nil {
		return err
	}

	for _, name := range slices.Sorted(maps.Keys(queues)) {
		overview.Queues = append(overview.Queues, *queues[name])
	}
	for _, name := range slices.Sorted(maps.Keys(kinds)) {
		overview.Kinds = append(overview.Kinds, *kinds[name])
	}
	return nil
}

func (o *Ops) loadTopErrors(ctx context.Context, tx pgx.Tx, overview *Overview, params OverviewParams) error {
	rows, err := tx.Query(ctx, strings.NewReplacer(
		"{job}", o.qualify("river_job"),
		"{state}", o.qualify("river_job_state"),
		"{error}", latestError,
	).Replace(`
		select rtrim(split_part(ltrim({error}, E' \t\r\n'), E'\n', 1), E'\r') as line, count(*), max(attempted_at)
		from {job}
		where state = any('{retryable,discarded}'::{state}[])
			and attempted_at > now() - make_interval(secs => @window)
			and ltrim({error}, E' \t\r\n') <> ''
		group by line
		order by count(*) desc, max(attempted_at) desc
		limit @top`),
		pgx.NamedArgs{"window": params.ErrorWindow.Seconds(), "top": params.TopErrors})
	if err != nil {
		return err
	}
	overview.TopErrors, err = pgx.CollectRows(rows, pgx.RowToStructByPos[ErrorCount])
	return err
}

func (o *Ops) loadOldestWaiting(ctx context.Context, tx pgx.Tx, overview *Overview) error {
	rows, err := tx.Query(ctx, "select id, kind, queue, scheduled_at from "+o.qualify("river_job")+
		" where state = any('{available,retryable,scheduled}'::"+o.qualify("river_job_state")+"[])"+
		" and scheduled_at <= now() order by scheduled_at, id limit 1")
	if err != nil {
		return err
	}
	job, err := pgx.CollectExactlyOneRow(rows, pgx.RowToStructByPos[WaitingJob])
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	overview.OldestWaiting = &job
	return nil
}
