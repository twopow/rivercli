# rivercli

**Unofficial.** rivercli is not made or endorsed by the authors of
[River](https://github.com/riverqueue/river), the Go job queue for Postgres.

- **`river`**, River's own command line client, runs migrations, validates the
  schema and benchmarks.
- **`rivercli`** finds and manages the jobs themselves. It never migrates.

It is a Go library first. The standalone binary is a thin wrapper over the same
public packages a host application can import.

> Early development. The commands work; the terminal UI doesn't exist yet. See
> [docs/plan.md](docs/plan.md) for what comes next.

## Run it

```bash
export DATABASE_URL=...      # or the libpq PG* variables
export RIVER_SCHEMA=queue    # only if River isn't on the search path

rivercli jobs list --failed --error '401 Unauthorized'
rivercli jobs retry --failed --error '401 Unauthorized'         # dry run
rivercli jobs retry --failed --error '401 Unauthorized' --yes
```

| Command | |
| --- | --- |
| `jobs list` | List jobs, newest first. `--json` or `--ids` changes the format. |
| `jobs show ID` | One job, with its arguments and every error |
| `jobs retry`, `jobs cancel` | By ID, by filter, or `-` for IDs on stdin |
| `queues list`, `queues pause`, `queues resume` | Pause and resume take a name or `--all` |
| `counts` | Jobs by state, queue and kind, common recent errors, oldest waiting job |

The filters are `--state`, `--failed` (retryable and discarded), `--kind`, `--queue`
and `--error`, which searches the latest error. An empty value is an error, so an
unset variable can't widen a search.

### Retry and cancel

With a filter, nothing changes until you add `--yes`. Without it you get the number
of jobs in each state and what would happen to them. Watch for `completed`: retrying
those runs them again.

With IDs, the change happens at once, whatever state each job is in:

```bash
rivercli jobs list --ids --failed --kind sync | grep -v '^42$' | rivercli jobs retry -
```

A job that completes between the two commands runs again. A filter with `--yes`
doesn't have that gap: it leaves alone any job whose state changed after it matched.
Empty stdin changes nothing and succeeds, so use `set -o pipefail` to notice when
`list` itself fails.

### Output

Data goes to stdout and everything else to stderr. In a terminal, output is aligned,
colored and cut to fit; `NO_COLOR` turns color off. Anywhere else it's tab-separated,
with no header and nothing cut:

| Command | Columns |
| --- | --- |
| `jobs list` | ID, state, kind, queue, attempts, created at, latest error |
| `jobs retry`, `jobs cancel` | state, number of jobs, result |
| `queues list` | name, `active` or `paused`, paused at, updated at |
| `counts` | `state`, state, count |
| | `queue` or `kind`, name, state, count |
| | `error`, count, latest at, first line |
| | `oldest_waiting`, ID, due since, kind, queue |

`counts` also gives a `total` in place of a state. `--json` prints one object per
line, with full values.

| Exit code | Meaning |
| --- | --- |
| 0 | Success, including when nothing matched |
| 1 | Failure. A change that stopped early first reports what it did. |
| 2 | Bad usage |
| 3 | Some jobs failed or weren't found; the rest are done |

## Embed the commands

Add `commands.Commands` to your own [kong](https://github.com/alecthomas/kong)
struct, and pass it your pool and River client:

```go
type cli struct {
	Config string `default:"config.json"`

	commands.Commands
}

err := commands.Run(ctx, parsed, &commands.Env{
	Ops:    ops.New(pool, client),
	Stdin:  os.Stdin,
	Stdout: os.Stdout,
	Stderr: os.Stderr,
})
os.Exit(commands.ExitCode(err))
```

The library never reads env vars, exits, or writes anywhere else.
[examples/embed](examples/embed) is a complete host application in a module of its
own, with its own config file and schema.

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
just build               # ./bin/rivercli and the example
just test                # starts and removes its own Postgres
just test-latest-river
```

Plain `go test ./...` skips the Postgres tests unless
`RIVERCLI_TEST_DATABASE_URL` is set. They create and drop schemas named
`rivercli_test_*`, so point it at a database you can throw away.

## License

[MIT](LICENSE)
