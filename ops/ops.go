package ops

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"
)

var ErrNotFound = rivertype.ErrNotFound

const (
	DefaultPageSize = 100
	MaxPageSize     = 10_000
)

type Ops struct {
	pool   *pgxpool.Pool
	client *river.Client[pgx.Tx]
	others []*river.Client[pgx.Tx]
}

func New(pool *pgxpool.Pool, client *river.Client[pgx.Tx]) *Ops {
	return &Ops{pool: pool, client: client}
}

// for workers whose client has another Schema for the same tables, or none; not safe once o is in use
func (o *Ops) AlsoNotify(client *river.Client[pgx.Tx]) { o.others = append(o.others, client) }

// each client makes the whole change, so one with other tables would change another River
func (o *Ops) checkOthers(ctx context.Context, tx pgx.Tx) error {
	var mine, theirs []string
	for _, other := range o.others {
		for _, table := range []string{"river_job", "river_queue"} {
			mine = append(mine, qualify(o.client, table))
			theirs = append(theirs, qualify(other, table))
		}
	}
	if len(theirs) == 0 {
		return nil
	}
	var same bool
	err := tx.QueryRow(ctx, `
		select bool_and(coalesce(to_regclass(mine) = to_regclass(theirs), false))
		from unnest($1::text[], $2::text[]) as names (mine, theirs)`, mine, theirs).Scan(&same)
	if err != nil {
		return fmt.Errorf("compare the clients' tables: %w", err)
	}
	if !same {
		return errors.New("a client given to AlsoNotify leads to other tables than the main one")
	}
	return nil
}

type Filter struct {
	// nil for any; an empty list is an error, so one that came out empty can't match every job
	States []rivertype.JobState
	Kinds  []string
	Queues []string
	// case-insensitive substring of the latest attempt's error
	Error string
}

func FailedStates() []rivertype.JobState {
	return []rivertype.JobState{rivertype.JobStateRetryable, rivertype.JobStateDiscarded}
}

func (f Filter) validate() error {
	for _, list := range []struct {
		name  string
		empty bool
	}{
		{"states", f.States != nil && len(f.States) == 0},
		{"kinds", f.Kinds != nil && len(f.Kinds) == 0},
		{"queues", f.Queues != nil && len(f.Queues) == 0},
	} {
		if list.empty {
			return fmt.Errorf("the filter has an empty list of %s, which would match none; use nil for any", list.name)
		}
	}
	for _, state := range f.States {
		if !slices.Contains(rivertype.JobStates(), state) {
			return fmt.Errorf("unknown job state %q", state)
		}
	}
	return nil
}

type ListParams struct {
	Filter Filter
	// zero means DefaultPageSize
	Limit int
	// only jobs with a lower id; zero starts from the newest
	Before int64
}

type Page struct {
	Jobs []*rivertype.JobRow
	// pass as ListParams.Before for the next page; zero when there isn't one
	Next int64
}

const (
	latestError   = `errors[array_upper(errors, 1)]->>'error'`
	errorContains = latestError + ` ilike @rivercli_error`
)

var likeEscaper = strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)

func likePattern(s string) string {
	return "%" + likeEscaper.Replace(s) + "%"
}

func (o *Ops) List(ctx context.Context, params ListParams) (*Page, error) {
	if err := params.Filter.validate(); err != nil {
		return nil, err
	}
	limit := params.Limit
	if limit == 0 {
		limit = DefaultPageSize
	}
	if limit < 0 || limit > MaxPageSize {
		return nil, fmt.Errorf("limit must be between 1 and %d", MaxPageSize)
	}

	filter := params.Filter
	query := river.NewJobListParams().
		OrderBy(river.JobListOrderByID, river.SortOrderDesc).
		First(limit)
	if len(filter.States) > 0 {
		query = query.States(filter.States...)
	}
	if len(filter.Kinds) > 0 {
		query = query.Kinds(filter.Kinds...)
	}
	if len(filter.Queues) > 0 {
		query = query.Queues(filter.Queues...)
	}
	if filter.Error != "" {
		query = query.Where(errorContains, river.NamedArgs{"rivercli_error": likePattern(filter.Error)})
	}
	if params.Before != 0 {
		query = query.After(river.JobListCursorFromJob(&rivertype.JobRow{ID: params.Before}))
	}

	result, err := o.client.JobList(ctx, query)
	if err != nil {
		return nil, fmt.Errorf("list jobs: %w", err)
	}
	page := &Page{Jobs: result.Jobs}
	if len(result.Jobs) == limit {
		page.Next = result.Jobs[limit-1].ID
	}
	return page, nil
}

func (o *Ops) Get(ctx context.Context, id int64) (*rivertype.JobRow, error) {
	job, err := o.client.JobGet(ctx, id)
	if err != nil {
		return nil, fmt.Errorf("get job %d: %w", id, err)
	}
	return job, nil
}

type JobRef struct {
	ID int64
	// state the change was confirmed against; empty accepts any
	State rivertype.JobState
}

func (o *Ops) Match(ctx context.Context, filter Filter) ([]JobRef, error) {
	if err := filter.validate(); err != nil {
		return nil, err
	}
	where := []string{"true"}
	args := pgx.NamedArgs{}
	if len(filter.States) > 0 {
		states := make([]string, len(filter.States))
		for i, state := range filter.States {
			states[i] = string(state)
		}
		// a cast from text would hide the states from the planner, and so the index
		where = append(where, "state = any(@states)")
		args["states"] = states
	}
	if len(filter.Kinds) > 0 {
		where = append(where, "kind = any(@kinds::text[])")
		args["kinds"] = filter.Kinds
	}
	if len(filter.Queues) > 0 {
		where = append(where, "queue = any(@queues::text[])")
		args["queues"] = filter.Queues
	}
	if filter.Error != "" {
		where = append(where, errorContains)
		args["rivercli_error"] = likePattern(filter.Error)
	}
	refs, err := queryRefs(ctx, o.pool, "select id, state::text from "+o.qualify("river_job")+
		" where "+strings.Join(where, " and ")+" order by id desc", args)
	if err != nil {
		return nil, fmt.Errorf("match jobs: %w", err)
	}
	return refs, nil
}

func (o *Ops) Lookup(ctx context.Context, ids []int64) ([]JobRef, error) {
	refs, err := queryRefs(ctx, o.pool, "select id, state::text from "+o.qualify("river_job")+
		" where id = any(@ids::bigint[]) order by id desc", pgx.NamedArgs{"ids": ids})
	if err != nil {
		return nil, fmt.Errorf("look up jobs: %w", err)
	}
	return refs, nil
}

type querier interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
}

func queryRefs(ctx context.Context, db querier, sql string, args pgx.NamedArgs) ([]JobRef, error) {
	rows, err := db.Query(ctx, sql, args)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (JobRef, error) {
		var ref JobRef
		err := row.Scan(&ref.ID, &ref.State)
		return ref, err
	})
}

func (o *Ops) qualify(name string) string { return qualify(o.client, name) }

func qualify(client *river.Client[pgx.Tx], name string) string {
	if schema := client.Schema(); schema != "" {
		return pgx.Identifier{schema, name}.Sanitize()
	}
	return pgx.Identifier{name}.Sanitize()
}
