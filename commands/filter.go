package commands

import (
	"slices"

	"github.com/riverqueue/river/rivertype"

	"github.com/twopow/rivercli/ops"
)

type FilterFlags struct {
	State  []rivertype.JobState `help:"Only jobs in these states (${enum})." enum:"available,cancelled,completed,discarded,pending,retryable,running,scheduled" placeholder:"STATE"`
	Failed bool                 `help:"Only failed jobs: retryable and discarded. Adds to --state."`
	Kind   []string             `help:"Only jobs of these kinds." placeholder:"KIND"`
	Queue  []string             `help:"Only jobs in these queues." placeholder:"QUEUE"`
	Error  string               `help:"Only jobs whose latest error contains this text, ignoring case." placeholder:"TEXT"`
}

func (f FilterFlags) Filter() ops.Filter {
	states := slices.Clone(f.State)
	if f.Failed {
		states = append(states, ops.FailedStates()...)
	}
	return ops.Filter{States: states, Kinds: f.Kind, Queues: f.Queue, Error: f.Error}
}
