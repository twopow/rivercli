package ops

import (
	"context"
	"fmt"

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
	if err := o.client.QueuePause(ctx, name, nil); err != nil {
		return fmt.Errorf("pause queue %q: %w", name, err)
	}
	return nil
}

func (o *Ops) ResumeQueue(ctx context.Context, name string) error {
	if err := o.client.QueueResume(ctx, name, nil); err != nil {
		return fmt.Errorf("resume queue %q: %w", name, err)
	}
	return nil
}
