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

type schemaChoice struct {
	// for River's client; empty means the connection's current schema
	name string
	// workers without a schema of their own use these tables too, but listen under the current one
	unnamed bool
}

// postgres reads the search path, so quoting, "$user", options and role defaults all count
func resolveSchema(ctx context.Context, pool *pgxpool.Pool, parsed *kong.Context, explicit string) (schemaChoice, error) {
	if explicit != "" {
		var exists bool
		err := pool.QueryRow(ctx, "select to_regclass($1) is not null", pgx.Identifier{explicit, "river_job"}.Sanitize()).Scan(&exists)
		if err != nil {
			return schemaChoice{}, fmt.Errorf("find River's tables: %w", err)
		}
		if !exists {
			return schemaChoice{}, missingTables(ctx, pool, fmt.Sprintf("schema %q, set by %s", explicit, schemaSource(parsed)))
		}
		return schemaChoice{name: explicit}, nil
	}

	var schema string
	var current, unqualified bool
	err := pool.QueryRow(ctx, `
		select n.nspname::text, path.position = 1,
			c.oid is not distinct from to_regclass('river_job') and
			to_regclass(quote_ident(n.nspname) || '.river_queue') is not distinct from to_regclass('river_queue')
		from unnest(current_schemas(false)) with ordinality as path (name, position)
		join pg_catalog.pg_namespace n on n.nspname = path.name
		join pg_catalog.pg_class c on c.relnamespace = n.oid
		where c.relname = 'river_job' and c.relkind in ('r', 'p')
		order by path.position limit 1`).Scan(&schema, &current, &unqualified)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		var path, source string
		err := pool.QueryRow(ctx, "select setting, source from pg_catalog.pg_settings where name = 'search_path'").Scan(&path, &source)
		if err != nil {
			return schemaChoice{}, fmt.Errorf("read the search path: %w", err)
		}
		return schemaChoice{}, missingTables(ctx, pool, fmt.Sprintf("a schema on the search_path (%s), %s", path, searchPathSource(source)))
	case err != nil:
		return schemaChoice{}, fmt.Errorf("find River's tables: %w", err)
	case current:
		// river refuses some names it can use as the current schema
		return schemaChoice{}, nil
	default:
		return schemaChoice{schema, unqualified}, nil
	}
}

func schemaSource(parsed *kong.Context) string {
	if schemaOnCommandLine(parsed) {
		return "--schema"
	}
	return "RIVER_SCHEMA"
}

func schemaOnCommandLine(parsed *kong.Context) bool {
	return slices.ContainsFunc(parsed.Path, func(path *kong.Path) bool {
		return path.Flag != nil && path.Flag.Name == "schema" && !path.Resolved
	})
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
	rows, err := pool.Query(ctx, `
		select n.nspname::text, has_schema_privilege(n.oid, 'usage'), count(*) over ()
		from pg_catalog.pg_class c
		join pg_catalog.pg_namespace n on n.oid = c.relnamespace
		where c.relname = 'river_job' and c.relkind in ('r', 'p')
		order by 2 desc, 1 limit $1`, maxSuggestions)
	if err != nil {
		return fmt.Errorf("find River's tables: %w", err)
	}
	var usable, barred []string
	var name string
	var allowed bool
	var total int
	_, err = pgx.ForEachRow(rows, []any{&name, &allowed, &total}, func() error {
		if allowed {
			usable = append(usable, name)
		} else {
			barred = append(barred, name)
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("find River's tables: %w", err)
	}

	var hints []string
	if len(usable) > 0 || len(barred) == 0 {
		hints = append(hints, "name their schema with --schema or RIVER_SCHEMA")
	}
	if len(usable) > 0 {
		hints = append(hints, "this database has a river_job table in: "+strings.Join(usable, ", "))
	}
	if len(barred) > 0 {
		hints = append(hints, "this role isn't allowed to use a schema that has one: "+strings.Join(barred, ", "))
	}
	message := fmt.Sprintf("River's tables aren't in %s; %s", where, strings.Join(hints, "; "))
	if hidden := total - len(usable) - len(barred); hidden > 0 {
		message += fmt.Sprintf(" and %d more", hidden)
	}
	return errors.New(text.Line(message))
}
