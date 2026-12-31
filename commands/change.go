package commands

import (
	"bufio"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/alecthomas/kong"
	"github.com/riverqueue/river/rivertype"

	"github.com/twopow/rivercli/internal/text"
	"github.com/twopow/rivercli/ops"
)

type JobsRetryCmd struct {
	ChangeFlags
}

func (c *JobsRetryCmd) Run(ctx context.Context, parsed *kong.Context, env *Env) error {
	return c.run(ctx, parsed, env, change{
		verb: "retry", past: "Retried", outcome: ops.RetryOutcome, apply: env.Ops.Retry,
	})
}

type JobsCancelCmd struct {
	ChangeFlags
}

func (c *JobsCancelCmd) Run(ctx context.Context, parsed *kong.Context, env *Env) error {
	return c.run(ctx, parsed, env, change{
		verb: "cancel", past: "Cancelled", outcome: ops.CancelOutcome, apply: env.Ops.Cancel,
	})
}

type ChangeFlags struct {
	IDs []JobArg `arg:"" optional:"" name:"id" help:"Job IDs, changed at once in whatever state they're in, or - to read them from stdin."`
	FilterFlags
	Yes bool `help:"Change every job that matches the filter. Without it, only show what would happen."`
}

func (c *ChangeFlags) Validate(parsed *kong.Context) error {
	filtered := !c.Empty()
	switch {
	case len(c.IDs) > 0 && !c.Yes && onCommandLine(parsed, "yes"):
		return errors.New("--yes=false has no effect on job IDs, which change at once")
	case len(c.IDs) > 0 && filtered:
		return errors.New("give either job IDs or a filter, not both")
	case len(c.IDs) == 0 && !filtered:
		return errors.New("give job IDs, - to read them from stdin, or a filter")
	case len(c.IDs) > 1 && slices.Contains(c.IDs, JobArg{Stdin: true}):
		return errors.New("- can't be combined with other job IDs")
	}
	return nil
}

type JobArg struct {
	ID    int64
	Stdin bool
}

func (a *JobArg) Decode(ctx *kong.DecodeContext) error {
	var value string
	if err := ctx.Scan.PopValueInto("job ID", &value); err != nil {
		return err
	}
	if value == "-" {
		a.Stdin = true
		return nil
	}
	id, err := parseJobID(value)
	a.ID = id
	return err
}

func parseJobID(value string) (int64, error) {
	id, err := strconv.ParseInt(value, 10, 64)
	if err != nil || id <= 0 {
		return 0, fmt.Errorf("%.40q isn't a job ID", value)
	}
	return id, nil
}

type change struct {
	verb, past string
	outcome    func(rivertype.JobState) ops.Outcome
	apply      func(context.Context, []ops.JobRef) ([]ops.JobResult, error)
}

func (c *ChangeFlags) run(ctx context.Context, parsed *kong.Context, env *Env, change change) error {
	if len(c.IDs) == 0 {
		refs, err := env.Ops.Match(ctx, c.Filter())
		if err != nil {
			return err
		}
		if len(refs) == 0 {
			return note(env, "No jobs match.")
		}
		if !c.Yes || !onCommandLine(parsed, "yes") {
			return change.dryRun(env, refs)
		}
		return change.run(ctx, env, refs, false)
	}

	refs := make([]ops.JobRef, 0, len(c.IDs))
	for _, arg := range c.IDs {
		refs = append(refs, ops.JobRef{ID: arg.ID})
	}
	if c.IDs[0].Stdin {
		var err error
		if refs, err = readRefs(ctx, env.Stdin); err != nil {
			return err
		}
		if len(refs) == 0 {
			return note(env, "No job IDs on stdin.")
		}
	}
	return change.run(ctx, env, refs, true)
}

// kong also fills flags from a host's env vars and config files
func onCommandLine(parsed *kong.Context, name string) bool {
	return slices.ContainsFunc(parsed.Path, func(path *kong.Path) bool {
		return path.Flag != nil && path.Flag.Name == name && !path.Resolved
	})
}

func readRefs(ctx context.Context, stdin io.Reader) ([]ops.JobRef, error) {
	if stdin == nil {
		return nil, errors.New("read job IDs: no stdin")
	}
	type read struct {
		refs []ops.JobRef
		err  error
	}
	// a blocked read can't be cancelled, so don't wait for it
	done := make(chan read, 1)
	go func() {
		refs, err := scanRefs(stdin)
		done <- read{refs, err}
	}()
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case result := <-done:
		return result.refs, result.err
	}
}

func scanRefs(stdin io.Reader) ([]ops.JobRef, error) {
	var refs []ops.JobRef
	scanner := bufio.NewScanner(stdin)
	scanner.Split(bufio.ScanWords)
	for scanner.Scan() {
		id, err := parseJobID(scanner.Text())
		if err != nil {
			return nil, usageError{fmt.Errorf("stdin: %w; nothing changed", err)}
		}
		refs = append(refs, ops.JobRef{ID: id})
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("read job IDs: %w", err)
	}
	return refs, nil
}

func (c change) dryRun(env *Env, refs []ops.JobRef) error {
	groups := map[group]int{}
	changed := 0
	for _, ref := range refs {
		outcome := c.outcome(ref.State)
		groups[group{ref.State, wouldBe[outcome]}]++
		if outcome != ops.OutcomeSkipped {
			changed++
		}
	}
	if err := writeGroups(env, groups); err != nil {
		return err
	}
	message := fmt.Sprintf("Dry run, nothing changed: would %s %d of %s.", c.verb, changed, countJobs(len(refs)))
	completed := group{rivertype.JobStateCompleted, wouldBe[ops.OutcomeRetried]}
	if n := groups[completed]; n > 0 {
		message += fmt.Sprintf(" That would run %s again.", countNoun(n, "completed job"))
	}
	if changed > 0 {
		message += " Add --yes to go ahead."
	}
	return note(env, message)
}

var wouldBe = map[ops.Outcome]string{
	ops.OutcomeRetried:         "would_retry",
	ops.OutcomeCancelled:       "would_cancel",
	ops.OutcomeCancelRequested: "would_request_cancel",
	ops.OutcomeSkipped:         "would_skip",
}

func (c change) run(ctx context.Context, env *Env, refs []ops.JobRef, explicit bool) error {
	asked := map[int64]bool{}
	for _, ref := range refs {
		asked[ref.ID] = true
	}
	results, applyErr := c.apply(ctx, refs)

	groups := map[group]int{}
	outcomes := map[ops.Outcome]int{}
	var notes strings.Builder
	for _, result := range results {
		groups[group{result.State, string(result.Outcome)}]++
		outcomes[result.Outcome]++
		switch result.Outcome {
		case ops.OutcomeSkipped:
			if explicit {
				_, _ = fmt.Fprintf(&notes, "Job %d skipped: already %s.\n", result.ID, result.State)
			}
		case ops.OutcomeStateChanged:
			_, _ = fmt.Fprintf(&notes, "Job %d left alone: it's now %s.\n", result.ID, result.State)
		case ops.OutcomeNotFound:
			_, _ = fmt.Fprintf(&notes, "Job %d not found.\n", result.ID)
		case ops.OutcomeFailed:
			_, _ = fmt.Fprintf(&notes, "Job %d failed: %s\n", result.ID, text.Line(result.Err.Error()))
		}
	}
	_, _ = fmt.Fprintf(&notes, "%s %d of %s.", c.past,
		outcomes[ops.OutcomeRetried]+outcomes[ops.OutcomeCancelled], countJobs(len(asked)))
	if n := outcomes[ops.OutcomeCancelRequested]; n > 0 {
		_, _ = fmt.Fprintf(&notes, " Asked %s to stop.", countNoun(n, "running job"))
	}

	writeErr := writeGroups(env, groups)
	if err := note(env, notes.String()); writeErr == nil {
		writeErr = err
	}
	if applyErr != nil {
		return fmt.Errorf("stopped early, the changes above are kept: %w", applyErr)
	}
	if writeErr != nil {
		return writeErr
	}
	failed, missing := outcomes[ops.OutcomeFailed], outcomes[ops.OutcomeNotFound]
	if failed+missing > 0 {
		return partialError{fmt.Errorf("%s failed, %d not found", countJobs(failed), missing)}
	}
	return nil
}

type group struct {
	state   rivertype.JobState
	outcome string
}

func writeGroups(env *Env, groups map[group]int) error {
	order := slices.SortedFunc(maps.Keys(groups), func(a, b group) int {
		return cmp.Or(cmp.Compare(a.state, b.state), cmp.Compare(a.outcome, b.outcome))
	})
	rows := make([][]cell, len(order))
	for i, group := range order {
		state := stateCell(group.state)
		if group.state == "" {
			state = plain("-")
		}
		rows[i] = []cell{state, plain(strconv.Itoa(groups[group])), plain(group.outcome)}
	}
	table := &table{out: newOutput(env), header: []string{"STATE", "JOBS", "RESULT"}}
	return table.write(rows)
}

func note(env *Env, message string) error {
	_, err := fmt.Fprintln(env.Stderr, message)
	return err
}

func countJobs(n int) string { return countNoun(n, "job") }

func countNoun(n int, noun string) string {
	if n != 1 {
		noun += "s"
	}
	return fmt.Sprintf("%d %s", n, noun)
}
