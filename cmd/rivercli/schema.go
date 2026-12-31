package main

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/alecthomas/kong"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/twopow/rivercli/internal/text"
)

// resolveSchema returns the schema to give River's client, empty for the
// connection's current one. Postgres reads the search path, so quoting, "$user",
// options and role defaults all count.
func resolveSchema(ctx context.Context, pool *pgxpool.Pool, parsed *kong.Context, explicit string) (string, error) {
	if explicit != "" {
		var exists bool
		err := pool.QueryRow(ctx, "select to_regclass($1) is not null", pgx.Identifier{explicit, "river_job"}.Sanitize()).Scan(&exists)
		if err != nil {
			return "", fmt.Errorf("find River's tables: %w", err)
		}
		if !exists {
			return "", missingTables(ctx, pool, fmt.Sprintf("schema %q, set by %s", explicit, schemaSource(parsed)))
		}
		return explicit, nil
	}

	var schema string
	var current bool
	err := pool.QueryRow(ctx, `
		select n.nspname::text, n.nspname is not distinct from current_schema()
		from pg_catalog.pg_class c
		join pg_catalog.pg_namespace n on n.oid = c.relnamespace
		where c.oid = to_regclass('river_job')`).Scan(&schema, &current)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		var path, source string
		err := pool.QueryRow(ctx, "select setting, source from pg_catalog.pg_settings where name = 'search_path'").Scan(&path, &source)
		if err != nil {
			return "", fmt.Errorf("read the search path: %w", err)
		}
		return "", missingTables(ctx, pool, fmt.Sprintf("a schema on the search_path (%s), %s", path, searchPathSource(source)))
	case err != nil:
		return "", fmt.Errorf("find River's tables: %w", err)
	case current:
		// river refuses some names it can use as the current schema
		return "", nil
	default:
		// river notifies workers under the current schema unless it's told another
		return schema, nil
	}
}

func schemaSource(parsed *kong.Context) string {
	if slices.ContainsFunc(parsed.Path, func(path *kong.Path) bool {
		return path.Flag != nil && path.Flag.Name == "schema" && !path.Resolved
	}) {
		return "--schema"
	}
	return "RIVER_SCHEMA"
}

func searchPathSource(source string) string {
	switch source {
	case "client":
		return "set by the connection settings"
	case "default":
		return "Postgres's default"
	default:
		return "set by the server"
	}
}

const maxSuggestions = 5

func missingTables(ctx context.Context, pool *pgxpool.Pool, where string) error {
	message := fmt.Sprintf("River's tables aren't in %s. Name their schema with --schema or RIVER_SCHEMA", where)
	rows, err := pool.Query(ctx, `
		select n.nspname::text
		from pg_catalog.pg_class c
		join pg_catalog.pg_namespace n on n.oid = c.relnamespace
		where c.relname = 'river_job' and c.relkind in ('r', 'p')
		order by 1 limit $1`, maxSuggestions)
	if err != nil {
		return fmt.Errorf("find River's tables: %w", err)
	}
	found, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return fmt.Errorf("find River's tables: %w", err)
	}
	if len(found) > 0 {
		message += "; this database has a river_job table in: " + strings.Join(found, ", ")
	}
	return errors.New(text.Line(message))
}
