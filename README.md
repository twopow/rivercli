# rivercli

**Unofficial.** rivercli is not made or endorsed by the authors of
[River](https://github.com/riverqueue/river), the Go job queue for Postgres.

- **`river`**, River's own command line client, runs migrations, validates the
  schema and benchmarks.
- **`rivercli`** finds and manages the jobs themselves. It never migrates.

Use it as a command, or import it as a Go library and get the same commands and
terminal UI in a binary of your own. It works with River v0.42.0 and later on
Postgres, and building it needs Go 1.25.

> Not published yet, so `go install` and `go get` can't fetch it. Until then, build
> it from a checkout. [docs/plan.md](docs/plan.md) has the decisions behind it and
> what's left.

## Install

From a checkout, with Go alone:

```bash
GOWORK=off go build -o ./bin/rivercli ./cmd/rivercli
```

Once it's published:

```bash
go install github.com/twopow/rivercli/cmd/rivercli@latest
# or pinned in a project's go.mod, then run with `go tool rivercli`
go get -tool github.com/twopow/rivercli/cmd/rivercli@latest
```

## Connect

The connection comes from the environment. There's no flag for it, since arguments
show in the process list.

| Variable | |
| --- | --- |
| `DATABASE_URL` | Postgres connection string |
| `PGHOST`, `PGDATABASE`, `PGSERVICE` and the other `PG*` | Used when `DATABASE_URL` isn't set |
| `RIVER_SCHEMA`, or `--schema` | Schema of River's tables, if the connection's `search_path` doesn't lead to them |
| `NO_COLOR` | Turns color off |

The schema is the first of these that's set:

1. `--schema`
2. `RIVER_SCHEMA`
3. The connection's `search_path`: the first schema on it that has a `river_job`
   table. It can come from the connection string, as in
   `postgres://user:password@localhost:5432/app?search_path=jobs`, from
   `options=-c%20search_path%3Djobs` or `PGOPTIONS`, or from the role's or database's
   default. Postgres reads it, so lists, quotes and `"$user"` work as usual.

If your app and River use different schemas, the app's `search_path` won't lead to
River's tables, so set `RIVER_SCHEMA`. When they aren't found, the error says where
rivercli looked and which schemas have a `river_job` table.

Workers hear about a pause or a cancel under the `Schema` of their own River client. When
rivercli finds the schema on the `search_path`, it tells both the workers that name it and
the ones that leave `Schema` empty. When you name the schema, it only tells the workers that
name it too, since the others could belong to another River. A worker that doesn't hear
carries on: a cancelled job runs to its end, and a paused queue stops there only once the
worker restarts.

River's tables have to exist already. `river migrate-up` creates them.

## Use it

```bash
rivercli jobs list --failed --error '401 Unauthorized'
rivercli jobs retry --failed --error '401 Unauthorized'         # dry run
rivercli jobs retry --failed --error '401 Unauthorized' --yes
rivercli ui                                                     # look around
rivercli ui --failed --error '401 Unauthorized'                 # straight to the matches
```

| Command | |
| --- | --- |
| `jobs list` | List jobs, newest first. `--json` or `--ids` changes the format. |
| `jobs show ID` | One job, with its arguments and every error |
| `jobs retry`, `jobs cancel` | By ID, by filter, or `-` for IDs on stdin |
| `queues list`, `queues pause`, `queues resume` | Pause and resume take a name or `--all` |
| `counts` | Jobs by state, queue and kind, common recent errors, oldest waiting job |
| `ui` | The same in a terminal UI |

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

### Terminal UI

`rivercli ui` opens a dashboard with the same numbers as `counts`: jobs by state, queue
and kind, the most common errors in the last 24 hours, and the job that has been due
the longest. Press enter on any of them to open its jobs. With a filter, the UI starts at
the matching jobs instead.

To requeue everything that failed with an expired token: `/`, type `401 Unauthorized`,
enter, `A`, `r`, `y`. If the error is on the dashboard, press enter on it instead of
searching.

| Key | |
| --- | --- |
| `tab` | Switch between the dashboard and the jobs |
| `/`, `f`, `x` | Search errors, filter by state, kind or queue, clear the filters |
| `space`, `a`, `A`, `u` | Select a job, the page, everything that matches, nothing |
| `r`, `c` | Requeue or cancel the selection, or the current job |
| `p` | Pause or resume the queue under the cursor, on the dashboard |
| `enter`, `esc` | Open what the cursor is on, go back |
| `s` | Settings |
| `e` | Show the search as a command, to copy into a script |
| `?`, `q` | Every key, quit |

`/` ticks the failed states for you, since completed jobs keep their old errors.
Before anything changes, you see how many jobs are in each state and what will happen to
them. The selection follows job IDs, so it stays put as new jobs arrive.

A job that completed or was cancelled after you selected it isn't requeued, and the
confirmation says how many there are. To run a completed job again, select it once the
list shows it as completed.

The number beside an error on the dashboard covers jobs still failed whose last attempt
was in the past 24 hours. Opening it finds every failed job with that text, however
old, so there can be more.

#### Settings

Press `s` to change these. They apply at once and are remembered.

- **Theme**: `terminal` uses the terminal's own colors, `dark` and `light` suit those
  backgrounds, and `mono` has no color.
- **Refresh**: how long to wait between updates. After a slow query it waits longer, four
  times as long as the query took. The dashboard waits at least 10 seconds, since it reads
  the whole jobs table. `--refresh` wins over the saved rate and isn't saved itself.

They're kept in `rivercli/settings.json`, under `~/.config` on Linux (or
`$XDG_CONFIG_HOME`), `~/Library/Application Support` on macOS and `%AppData%` on
Windows. If the file can't be read or written, the UI says so and carries on. Delete it
to go back to the defaults.

### Output

Data goes to stdout and everything else to stderr. In a terminal, output is aligned,
colored and cut to fit; `NO_COLOR` turns color off. `counts` sums the states that don't fit
as `other`. Anywhere else it's tab-separated, with no header and nothing cut:

| Command | Columns |
| --- | --- |
| `jobs list` | ID, state, kind, queue, attempts, created at (its age in a terminal), latest error |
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
| 3 | Some jobs failed or weren't found, and any others are done. `jobs show` uses it for a missing job too. |

## Embed it

| Package | |
| --- | --- |
| `ops` | The operations: list, match, retry, cancel, pause, counts |
| `commands` | The commands, for [kong](https://github.com/alecthomas/kong) |
| `ui` | The terminal UI |
| `ui/uicmd` | The `ui` command |

`commands` and `ui` each sit on `ops` alone, so a host can take all of it or one part. One
that leaves out `ui` and `ui/uicmd` doesn't compile the UI.

### The commands and the UI

Add `commands.Commands` to your own kong struct, and pass it your pool and River client.
Parse before connecting, so `--help` needs no database.

```go
// without this, a signal would kill the UI before it can restore the terminal
ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
defer stop()

type cli struct {
	Config string `default:"config.json"`

	commands.Commands
	UI uicmd.UI `cmd:"" help:"Manage jobs in a terminal UI."` // optional
}

var app cli
parsed := kong.Parse(&app)
// load your config, then open your pool and River client

app.UI.Settings = ui.FileSettings(settingsPath) // optional
err := commands.Run(ctx, parsed, &commands.Env{
	Ops:     ops.New(pool, client),
	Stdin:   os.Stdin,
	Stdout:  os.Stdout,
	Stderr:  os.Stderr,
	Environ: os.Environ(), // only for the UI
})
os.Exit(commands.ExitCode(err))
```

To keep them under a command of your own, put both fields in that command's struct
instead. The UI's `e` key shows commands with whatever leads to it, such as
`acme river jobs list`. It leaves out your own flags, which could hold a secret, so if one
picks the database, set `UI.Command` to what the commands should start with:
`[]string{"acme", "--config=" + app.Config, "river"}`.

rivercli's own code never reads env vars, exits, or writes anywhere but `Env` and the
settings path you give it. So a host decides:

- **Settings.** Without `UI.Settings`, the theme and refresh rate last until the UI
  closes. `ui.FileSettings` keeps them in a file of their own, and any
  `ui.SettingsStore` can keep them elsewhere.
- **Flags from env vars and config files.** If your kong parser fills flags that way,
  with `kong.DefaultEnvars`, `kong.Configuration` or a resolver, it can set `--limit`,
  `--json`, `--ids` and `--refresh`. It can't set what picks the jobs or queues to
  change: `--yes`, `--all` and the filters count only on the command line. Any other
  value for them is ignored, as if it weren't there, so an `APP_QUEUE` or a `queue` block
  of your own is safe, and `jobs retry --yes` without a filter stays a usage error. If you
  take kong's steps yourself instead of calling its `Parse`, such a value is a usage error
  too, from `commands.Run`.
- **Color.** Set `Env.NoColor` yourself if you want to honor `NO_COLOR`.
- **Signals.** Nothing here handles them, the UI included. Pass a context that ends on
  the ones your binary gets, as above, and the UI closes and restores the terminal.
- **Logs.** River logs to stdout by default. Give the client a logger that writes
  elsewhere, and nowhere at all while the UI is open.

[examples/embed](examples/embed) is a complete host application, with its own config
file and schema. To try it, copy its `config.example.json` to `config.json`
in the same folder, edit that, and run:

```bash
GOWORK=off go -C examples/embed run . --config config.json ui
```

It's a module of its own. Do the same with your command to keep the UI's dependencies
out of your application's `go.mod`: give its folder a `go.mod` with a `replace` that points
at your application, and build it with `go -C cmd/yourtool build`.

To start the UI without kong, call `ui.Run`.

### Only the operations

`ops` takes the pool and the River client the host already has. An insert-only
client is enough. The schema comes from the client's `Schema`; if that's empty, unqualified
names follow the pool's `search_path`. Give it the same `Schema` as your workers' clients,
empty if theirs is, or running workers won't hear about a cancel or a pause. If some name
it and some don't, `AlsoNotify` takes a second client for the others. That one has to reach
the same tables. When its `Schema` leads to another River's, every change is refused with an
error, since repeating it there would change that River too.

```go
o := ops.New(pool, client)

refs, err := o.Match(ctx, ops.Filter{
	States: ops.FailedStates(),
	Error:  "401 Unauthorized",
})
results, err := o.Retry(ctx, refs)
```

In a filter, a nil list means any. An empty one is an error, so a list your code built and
got nothing for can't select every job.

`Retry` and `Cancel` report an outcome for each job. A job that has changed state
since it was matched is left alone. Work commits in chunks, so an error can
come with the results of the chunks that already went through.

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
