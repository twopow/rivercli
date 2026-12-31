package ops

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"
)

// river's own name for every queue at once
const AllQueues = "*"

const maxQueues = 10_000

func (o *Ops) Queues(ctx context.Context) ([]*rivertype.Queue, error) {
	result, err := o.client.QueueList(ctx, river.NewQueueListParams().First(maxQueues))
	if err != nil {
		return nil, fmt.Errorf("list queues: %w", err)
	}
	return result.Queues, nil
}

func (o *Ops) PauseQueue(ctx context.Context, name string) error {
	return o.switchQueue(ctx, "pause", name, o.client.QueuePause, (*river.Client[pgx.Tx]).QueuePauseTx)
}

func (o *Ops) ResumeQueue(ctx context.Context, name string) error {
	return o.switchQueue(ctx, "resume", name, o.client.QueueResume, (*river.Client[pgx.Tx]).QueueResumeTx)
}

type (
	switchFunc   func(context.Context, string, *river.QueuePauseOpts) error
	switchTxFunc func(*river.Client[pgx.Tx], context.Context, pgx.Tx, string, *river.QueuePauseOpts) error
)

func (o *Ops) switchQueue(ctx context.Context, verb, name string, alone switchFunc, apply switchTxFunc) error {
	var err error
	if len(o.others) == 0 {
		err = alone(ctx, name, nil)
	} else {
		err = pgx.BeginFunc(ctx, o.pool, func(tx pgx.Tx) error {
			if err := o.checkOthers(ctx, tx); err != nil {
				return err
			}
			for _, client := range append([]*river.Client[pgx.Tx]{o.client}, o.others...) {
				if err := apply(client, ctx, tx, name, nil); err != nil {
					return err
				}
			}
			return nil
		})
	}
	if err != nil {
		return fmt.Errorf("%s queue %q: %w", verb, name, err)
	}
	return nil
}
