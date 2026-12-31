package ops

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/riverqueue/river/rivertype"
)

const changeChunk = 100

type Outcome string

const (
	OutcomeRetried         Outcome = "retried"
	OutcomeCancelled       Outcome = "cancelled"
	OutcomeCancelRequested Outcome = "cancel_requested"
	OutcomeSkipped         Outcome = "skipped"
	OutcomeStateChanged    Outcome = "state_changed"
	OutcomeNotFound        Outcome = "not_found"
	OutcomeFailed          Outcome = "failed"
)

func RetryOutcome(state rivertype.JobState) Outcome {
	switch state {
	case rivertype.JobStateAvailable, rivertype.JobStateRunning:
		return OutcomeSkipped
	default:
		return OutcomeRetried
	}
}

func CancelOutcome(state rivertype.JobState) Outcome {
	switch state {
	case rivertype.JobStateCancelled, rivertype.JobStateCompleted, rivertype.JobStateDiscarded:
		return OutcomeSkipped
	case rivertype.JobStateRunning:
		return OutcomeCancelRequested
	default:
		return OutcomeCancelled
	}
}

type JobResult struct {
	ID int64
	// state before the change; empty when not found
	State   rivertype.JobState
	Outcome Outcome
	// set only when Outcome is OutcomeFailed
	Err error
}

// on error, results for chunks already committed are still returned
func (o *Ops) Retry(ctx context.Context, refs []JobRef) ([]JobResult, error) {
	results, err := o.change(ctx, refs, RetryOutcome, o.client.JobRetryTx)
	if err != nil {
		return results, fmt.Errorf("retry jobs: %w", err)
	}
	return results, nil
}

// on error, results for chunks already committed are still returned
func (o *Ops) Cancel(ctx context.Context, refs []JobRef) ([]JobResult, error) {
	results, err := o.change(ctx, refs, CancelOutcome, o.cancelTx)
	if err != nil {
		return results, fmt.Errorf("cancel jobs: %w", err)
	}
	return results, nil
}

func (o *Ops) cancelTx(ctx context.Context, tx pgx.Tx, id int64) (*rivertype.JobRow, error) {
	job, err := o.client.JobCancelTx(ctx, tx, id)
	for _, other := range o.others {
		// only a running one has a worker to tell
		if err != nil || job.State != rivertype.JobStateRunning {
			break
		}
		job, err = other.JobCancelTx(ctx, tx, id)
	}
	return job, err
}

type (
	outcomeFunc func(rivertype.JobState) Outcome
	changeFunc  func(context.Context, pgx.Tx, int64) (*rivertype.JobRow, error)
)

func (o *Ops) change(ctx context.Context, refs []JobRef, outcome outcomeFunc, apply changeFunc) ([]JobResult, error) {
	refs = slices.Clone(refs)
	slices.SortStableFunc(refs, func(a, b JobRef) int { return cmp.Compare(a.ID, b.ID) })
	refs = slices.CompactFunc(refs, func(a, b JobRef) bool { return a.ID == b.ID })

	results := make([]JobResult, 0, len(refs))
	for chunk := range slices.Chunk(refs, changeChunk) {
		done, err := o.changeTx(ctx, chunk, outcome, apply)
		// one bad job aborts the transaction, so redo the chunk with savepoints
		if isPgError(err) {
			done, err = o.changeTx(ctx, chunk, outcome, isolate(apply))
		}
		if err != nil {
			return results, err
		}
		results = append(results, done...)
	}
	return results, nil
}

type jobError struct{ err error }

func (e *jobError) Error() string { return e.err.Error() }
func (e *jobError) Unwrap() error { return e.err }

func isolate(apply changeFunc) changeFunc {
	return func(ctx context.Context, tx pgx.Tx, id int64) (*rivertype.JobRow, error) {
		var job *rivertype.JobRow
		err := pgx.BeginFunc(ctx, tx, func(savepoint pgx.Tx) error {
			var err error
			job, err = apply(ctx, savepoint, id)
			return err
		})
		if isPgError(err) && !tx.Conn().IsClosed() {
			return nil, &jobError{err}
		}
		return job, err
	}
}

func isPgError(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr)
}

func (o *Ops) changeTx(ctx context.Context, refs []JobRef, outcome outcomeFunc, apply changeFunc) ([]JobResult, error) {
	ids := make([]int64, len(refs))
	for i, ref := range refs {
		ids[i] = ref.ID
	}
	results := make([]JobResult, 0, len(refs))
	err := pgx.BeginFunc(ctx, o.pool, func(tx pgx.Tx) error {
		if err := o.checkOthers(ctx, tx); err != nil {
			return err
		}
		locked, err := queryRefs(ctx, tx, "select id, state::text from "+o.qualify("river_job")+
			" where id = any(@ids::bigint[]) order by id for update", pgx.NamedArgs{"ids": ids})
		if err != nil {
			return err
		}
		current := make(map[int64]rivertype.JobState, len(locked))
		for _, ref := range locked {
			current[ref.ID] = ref.State
		}
		for _, ref := range refs {
			result := JobResult{ID: ref.ID}
			state, ok := current[ref.ID]
			result.State = state
			switch {
			case !ok:
				result.Outcome = OutcomeNotFound
			case ref.State != "" && ref.State != state:
				result.Outcome = OutcomeStateChanged
			default:
				result.Outcome = outcome(state)
				if result.Outcome == OutcomeSkipped {
					break
				}
				if _, err := apply(ctx, tx, ref.ID); err != nil {
					var failed *jobError
					if !errors.As(err, &failed) {
						return fmt.Errorf("job %d: %w", ref.ID, err)
					}
					result.Outcome = OutcomeFailed
					result.Err = failed.err
				}
			}
			results = append(results, result)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return results, nil
}
