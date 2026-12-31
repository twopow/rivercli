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
	return o.switchQueue(ctx, "pause", name, (*river.Client[pgx.Tx]).QueuePause)
}

func (o *Ops) ResumeQueue(ctx context.Context, name string) error {
	return o.switchQueue(ctx, "resume", name, (*river.Client[pgx.Tx]).QueueResume)
}

type switchFunc func(*river.Client[pgx.Tx], context.Context, string, *river.QueuePauseOpts) error

func (o *Ops) switchQueue(ctx context.Context, verb, name string, apply switchFunc) error {
	for _, client := range append([]*river.Client[pgx.Tx]{o.client}, o.others...) {
		if err := apply(client, ctx, name, nil); err != nil {
			return fmt.Errorf("%s queue %q: %w", verb, name, err)
		}
	}
	return nil
}
