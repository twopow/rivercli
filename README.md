# rivercli

**Unofficial.** rivercli is not made or endorsed by the authors of
[River](https://github.com/riverqueue/river), the Go job queue for Postgres.

- **`river`**, River's own command line client, runs migrations, validates the
  schema and benchmarks.
- **`rivercli`** finds and manages the jobs themselves. It never migrates.

It is a Go library first. The standalone binary is a thin wrapper over the same
public packages a host application can import.

> Early development. `jobs list` is the only command so far. The library
> already lists, matches, retries and cancels jobs, pauses and resumes queues,
> and counts. See [docs/plan.md](docs/plan.md) for what comes next.

## Run it

```bash
export DATABASE_URL=...      # or the libpq PG* variables
export RIVER_SCHEMA=queue    # only if River isn't on the search path

rivercli jobs list --failed --error '401 Unauthorized'
```

`jobs list` prints one job per line, newest first, with tab-separated columns:
ID, state, kind, queue, attempts, created at, latest error. It lists every match
unless given `--limit`. Data goes to stdout and everything else to stderr.

| Exit code | Meaning |
| --- | --- |
| 0 | Success, including when nothing matched |
| 1 | Failure |
| 2 | Bad usage |

## Use the operations

`ops` takes the pool and the River client the host already has. An insert-only
client is enough. The schema comes from the client.

```go
o := ops.New(pool, client)

refs, err := o.Match(ctx, ops.Filter{
	States: ops.FailedStates(),
	Error:  "401 Unauthorized",
})
results, err := o.Retry(ctx, refs)
```

`Retry` and `Cancel` report an outcome for each job. A job that has changed state
since it was matched is left alone. Work commits in chunks, so an error can
come with the results of the chunks that already went through.

River logs to stdout by default, so give the client a logger that writes
elsewhere if stdout is for data.

## Develop

Needs Go, [just](https://github.com/casey/just) and Docker.

```bash
just check               # everything below
just lint
just build               # ./bin/rivercli
just test                # starts and removes its own Postgres
just test-latest-river
```

Plain `go test ./...` skips the Postgres tests unless
`RIVERCLI_TEST_DATABASE_URL` is set. They create and drop schemas named
`rivercli_test_*`, so point it at a database you can throw away.

## License

[MIT](LICENSE)
