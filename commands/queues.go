package commands

import (
	"context"
	"errors"
	"fmt"

	"github.com/alecthomas/kong"

	"github.com/twopow/rivercli/internal/jobtext"
	"github.com/twopow/rivercli/ops"
)

type QueuesCmd struct {
	List   QueuesListCmd   `cmd:"" help:"List the queues River knows, one per line."`
	Pause  QueuesPauseCmd  `cmd:"" help:"Stop working jobs from a queue. Running jobs finish."`
	Resume QueuesResumeCmd `cmd:"" help:"Work jobs from a paused queue again."`
}

type QueuesListCmd struct {
	JSON bool `name:"json" help:"Print one JSON object per line."`
}

func (c *QueuesListCmd) Run(ctx context.Context, env *Env) error {
	queues, err := env.Ops.Queues(ctx)
	if err != nil {
		return err
	}
	if c.JSON {
		values := make([]queueJSON, len(queues))
		for i, queue := range queues {
			values[i] = queueJSON{
				Name: queue.Name, PausedAt: utc(queue.PausedAt), Metadata: raw(queue.Metadata),
				CreatedAt: queue.CreatedAt.UTC(), UpdatedAt: queue.UpdatedAt.UTC(),
			}
		}
		return writeJSON(env.Stdout, values...)
	}
	rows := make([][]cell, len(queues))
	for i, queue := range queues {
		status := plain("active")
		if queue.PausedAt != nil {
			status = cell{"paused", "33"}
		}
		rows[i] = []cell{
			plain(queue.Name), status, plain(jobtext.OptionalTime(queue.PausedAt)), plain(jobtext.Time(queue.UpdatedAt)),
		}
	}
	table := &table{out: newOutput(env), header: []string{"QUEUE", "STATUS", "PAUSED", "UPDATED"}}
	return table.write(rows)
}

type QueueTarget struct {
	Name string `arg:"" optional:"" help:"Queue name."`
	All  bool   `cli-only:"" help:"Every queue."`
}

func (t *QueueTarget) BeforeReset(path *kong.Path) error {
	commandLineOnly(path)
	return nil
}

func (t *QueueTarget) Validate() error {
	switch {
	case t.Name == ops.AllQueues:
		return errors.New("use --all for every queue")
	case t.Name != "" && t.All:
		return errors.New("give either a queue name or --all, not both")
	case t.Name == "" && !t.All:
		return errors.New("give a queue name or --all, on the command line")
	}
	return nil
}

func (t *QueueTarget) change(ctx context.Context, env *Env, past string, apply func(context.Context, string) error) error {
	if t.All {
		if err := apply(ctx, ops.AllQueues); err != nil {
			return err
		}
		return note(env, past+" every queue.")
	}
	if err := apply(ctx, t.Name); err != nil {
		if errors.Is(err, ops.ErrNotFound) {
			return fmt.Errorf("queue %q not found", t.Name)
		}
		return err
	}
	return note(env, fmt.Sprintf("%s queue %q.", past, t.Name))
}

type QueuesPauseCmd struct {
	QueueTarget
}

func (c *QueuesPauseCmd) Run(ctx context.Context, env *Env) error {
	return c.change(ctx, env, "Paused", env.Ops.PauseQueue)
}

type QueuesResumeCmd struct {
	QueueTarget
}

func (c *QueuesResumeCmd) Run(ctx context.Context, env *Env) error {
	return c.change(ctx, env, "Resumed", env.Ops.ResumeQueue)
}
