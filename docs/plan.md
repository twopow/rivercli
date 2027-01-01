# Plan

rivercli finds and manages River jobs from a script or a terminal UI, and can be
embedded in a host application's own binary. The scenario every phase is judged on,
called "the 401 case" below: bad credentials made many jobs fail, they now work, and
an operator wants to find those jobs by their error and requeue them together.

## Phases

Each phase builds on the one before and ends with `just check` passing, a clean
tree, the README matching what exists, and the binary exercised for real against
a throwaway Postgres.

### 1. Foundation (done)

The `ops` package with its Postgres tests, tooling, and a thin slice through
`commands` and `cmd/rivercli`: `jobs list`.

### 2. Commands and embedding (done)

Scope:

- `jobs list`: add `--json` (one object per line) and `--ids` (bare IDs). Align,
  color and truncate only when stdout is a terminal; otherwise print tab-separated
  columns. Honor `NO_COLOR` in the standalone command.
- `jobs show ID`: every field, arguments, and every attempt's error and trace.
  `--json` too.
- `jobs retry` and `jobs cancel`, by ID arguments, by filter, or by IDs on stdin
  when given `-`.
- `queues list`, `queues pause NAME`, `queues resume NAME`, with `--all` for every
  queue, and `counts`. All but pause and resume take `--json`.
- `examples/embed`: a separate module, with a `replace` to the repo root, playing
  a host application. Its own config source, its own command name, a non-default
  schema, public packages only. `just check` builds it and tests it against
  Postgres.

Rules for changes:

- By filter: a dry run that prints the count broken down by state and what would
  happen to each (`ops.RetryOutcome`, `ops.CancelOutcome`), unless given `--yes`.
  Completed jobs would run again, so the breakdown must make them visible.
- By ID or stdin: runs at once. IDs and filters together are a usage error, and so
  is neither. Empty stdin is success with nothing done, never "match everything".
- No prompts. `--yes` and the filters count only on the command line, never from env or
  config.
- Exit 3 when some jobs failed or weren't found. Skipped jobs and jobs whose state
  moved are reported on stderr but aren't failures.
- `ops.Retry` and `ops.Cancel` can return results together with an error. Report the
  results, which are committed, then the error, and exit 1.

Accept when: `jobs retry --failed --error '401 Unauthorized'` changes nothing,
the same with `--yes` requeues exactly the matches, `jobs list --ids ... | jobs
retry -` works, `--json` output parses, piped output has no escape codes, and the
example passes without importing `internal/`.

### 3. Terminal UI: jobs (done)

Depends on 2 for `FilterFlags` and the embedding shape.

Scope:

- `ui` package on Bubble Tea v2 (`charm.land/bubbletea/v2`) over `ops`, started as
  `ui.Run(ctx, ops, ui.Options{...})`. It takes its input, output, starting filter
  and refresh interval as options.
- The kong command is `ui/uicmd`, which embeds `commands.FilterFlags`, whose `Empty`
  says whether a filter was given. A host that
  only wants `ops` or `commands` never compiles Bubble Tea. The standalone command
  and the example both add it.
- Job list with auto refresh, paging, error search and the other filters, and a job
  detail view.
- Selection keyed by job ID: space toggles, one key selects the page, another
  selects everything that matches, using `ops.Match`.
- Bulk requeue and cancel behind a confirmation showing the total and the breakdown
  by state. Call `ops.Lookup` when it opens so the states are current, compare them with
  the states at selection, then pass the current refs to `ops.Retry`. Slice them to show
  progress.
- Status messages survive a refresh. Refreshes never overlap, and a slow or stale
  response never replaces a newer one.
- Nice to have: a key that shows the equivalent command, shell-quoted.

Start with a small list to prove the stack. Test the model by sending key messages,
without a terminal, plus one end-to-end test on Postgres.

Accept when: the 401 case takes one search, one select and one confirm; a selection
survives new jobs shifting the rows; select-all goes past the loaded page; a closed
popup leaves nothing behind in the rendered view.

### 4. Dashboard, settings and themes (done)

Depends on 3.

Scope:

- Dashboard as the opening screen, from `ops.Overview`; opening an error, queue or
  kind goes to the job list with that filter. Starting with a filter skips it.
- Pause and resume a queue from the dashboard.
- Settings inside the app: theme and refresh rate, applied live and remembered. The
  model reads `theme` and `refresh` on every use, and `setTheme` redoes the styled lines
  that the dashboard and an open job keep. `uicmd.UI.Refresh` is nil unless given, so a flag can win over a
  saved setting.
- The library stores settings only through an interface the host passes in, for
  example `ui.SettingsStore` with `Load` and `Save`; without one they last for the
  session. `ui` offers a file-backed store that takes an explicit path. The
  standalone command picks the path from `os.UserConfigDir`.
- A light, a dark and a no-color theme at least.

Accept when: dashboard numbers equal `rivercli counts`; both settings survive a
restart; a missing settings file means the defaults; a corrupt or unwritable one falls
back to them with a visible message, and the session goes on.

## Deferred

- Embedding in a real host application. It will be a nested module under the host's
  `cmd/`, so UI dependencies stay out of the host's own `go.mod`, and will read the
  host's config. `examples/embed` stands in until then.
- Publishing: remote repository, CI running `just check`, releases, Homebrew.

## Decisions

**Layers.** `ops` has the operations. `commands` and `ui` each sit on top of it, and
`cmd/rivercli` is a thin wrapper. Anything a host needs is public; `internal/` only
holds things no signature mentions.

**Library rules.** No reading env vars, no output except to the writers given, no
changing the process environment, no exiting. Only `cmd/rivercli` does those. So no
`env:` tags on flags in `commands` or `ui/uicmd`. The UI gets the terminal's variables
through `Env.Environ`, and leaves signals to the host's context. The exceptions are in
the UI's dependencies: on a panic, Bubble Tea restores the terminal and prints the trace
to stderr. It also reads `TEA_TRACE` and `TEA_DEBUG`, `x/ansi` reads
`RUNEWIDTH_EASTASIAN`, and Lip Gloss reads the environment when imported.

**Embedding commands.** A host embeds `commands.Commands` in its own kong struct,
parses, opens its database, then calls `commands.Run(ctx, parsed, &commands.Env{...})`
and maps the error with `commands.ExitCode`. Parsing first means `--help` needs no
database.

**Dependency versions.** `go.mod` holds the oldest River supported, v0.42.0, where
`Client.Schema()` arrived, with Go 1.25 and the pgx, `x/sync` and `x/text` versions that
River asks for. Go picks the highest version required, so newer floors would force every
host's binary up to them. `go get` and `go mod tidy` never lower a version once it's in
the file, so check `go.mod` after adding a dependency. `just test-latest-river` covers
the other end.

**Bubble Tea is held at v2.0.9 and Lip Gloss at v2.0.5**, short of the newest. Bubble Tea
v2.0.10 and later ask for Go 1.26, which would raise the floor for every host. v2.0.9
asks for `x/sys` v0.46.0, so that one rose from v0.42.0; staying lower means v2.0.2.
Hosts that import only `ops` or `commands` compile neither. Bubbles isn't used: its text
input runs clipboard programs and looks for them when it's imported.

**Empty filter values are usage errors**, down to one element of a list, so an unset
shell variable can't widen a filter. `commands.FilterFlags` enforces it through its flag
types. Every command and the UI take their filters from it.

**An empty but non-nil list in `ops.Filter` is an error** for the same reason. A host that
builds a list of kinds and ends up with none would otherwise change every job.

**IDs accept any state.** With `jobs list --ids | jobs retry -`, a job that completes in
between runs again. That's accepted, since a bare ID carries no state; the filter form
rechecks it. An invalid ID on stdin is a usage error and nothing is changed.
`--yes=false` with IDs is a usage error too, since IDs change at once.

**`jobs list --ids` reads only IDs** when there's no `--limit`, through `Match`, since a
row can hold megabytes of errors. In a terminal, `jobs list` shows a job's age where a
pipe gets the time it was created: at 80 columns a full timestamp left no room for the
error.

**A cut-off ID is another job's ID**, so `--ids` writes whole lines of at most 512 bytes
at a time, which a local pipe never splits even if `list` is killed. Over a network, such
as `ssh host rivercli jobs list --ids`, a cut is still possible. That's accepted:
requiring a final newline would catch it, but break `printf 5 | rivercli jobs retry -`.

**What picks the jobs or queues to change counts only on the command line**: `--yes`,
`--all` and every filter, for `jobs list` and `ui` too, so a search means the same
everywhere. Kong can fill flags from a host's env vars or config files, and an `APP_QUEUE`
or a `queue` block meant for something else would otherwise pick jobs nobody named. The
flag structs take these flags out of kong's reach in a `BeforeReset` hook, before it reads
either source, so a value that wouldn't even parse is ignored too. A host that calls
`kong.Trace` and the steps after it skips that hook, so `commands.Run` checks again and
refuses a value that isn't from the command line. Help asked for before the command's name,
as in `acme --help jobs retry`, still lists the env vars, since kong prints it before the hook
runs. The host's value is dropped without a word, since most often it was never meant for
rivercli; a change left without a target is a usage error that says "on the command line".
Flags that only shape the output, and `--refresh`, still take a host's values.

**Change output.** Stdout gets one row per state and result: state, count, result. A dry
run says `would_retry` where a real run says `retried`, so the two can't be confused.
Notes about single jobs go to stderr. There is no `--json` for changes.

**Terminal output.** `commands` checks for itself whether `Env.Stdout` is a terminal, and
only then adds headers, color, alignment and truncation. `Env.NoColor` turns color off;
reading `NO_COLOR` is up to the binary. `counts` prints a table in a terminal and one
number per line otherwise. The table has the failed states first and sums what doesn't fit
as `other`, like the dashboard, so nothing goes missing at 80 columns.

**Schema.** Always from `Client.Schema()`, for our own SQL too. Empty means the
connection's search path. The standalone command picks what to give its client:
`--schema`, then `RIVER_SCHEMA`, then the first schema on the search path with a
`river_job` table. It asks Postgres for that one instead of parsing the connection
string, so quoting, `"$user"`, `options` and role defaults all count. When it's the first
on the path, the client's stays empty, since River rejects some names, such as ones with a
dash, that work as the current schema. The lookup runs before every command, so `ui` exits
with an error when it can't connect at the start.

**Who hears a pause or a cancel** depends on names, not tables. River notifies and listens
under its client's `Schema`, or the path's first schema when that's empty. So workers of the
same tables can listen under two names when those tables are later on the path, and nothing
tells rivercli which. For a schema found on the path it signals both, through a second
client given to `Ops.AlsoNotify`: every schema before it has no `river_job` table, so the
extra signal can't belong to a River there. For a schema given by name it signals that name
only, since the path's first schema could then hold another River with a queue of the same
name. Hosts pass the client their workers use, and `ops` doesn't guess for them.

River has no call that only signals, so `AlsoNotify` repeats the change itself, which
does nothing the second time. If the second client's names led to other tables it would
change those too, so each transaction first checks that both clients reach the same
`river_job` and `river_queue`, and refuses the change if not. That covers retries as well,
to bring a mix-up out at the first change of any kind. With a second client, a pause is one
transaction, so it can't be done under one name only.

**Failed** means `retryable` and `discarded`.

**Error search** is a case-insensitive substring of the latest attempt's error, with
`%`, `_` and `\` taken literally. It has no index, so pair it with a state.

**Changes work on `JobRef`s**, an ID and the state it was confirmed in. The row is
locked and rechecked, and a job whose state has moved is reported and left alone, so
one that completed after the confirmation doesn't run twice. An empty state accepts
any, which is how explicit IDs work.

**Bulk changes** run in chunks of 100, each its own transaction, using River's
`JobRetryTx` and `JobCancelTx`. When a job breaks a chunk, such as a unique key
conflict, the chunk is redone with a savepoint per job so only that one fails. Not
all-or-nothing: rerunning finishes the rest.

**Counts** come from `ops.Overview`, read in one snapshot, for both `counts` and the
dashboard: by state, queue and kind, the most common errors among jobs still failed
and attempted in the last 24 hours, grouped by first line, and the job that has been
due the longest. That last one includes overdue `retryable` and `scheduled` jobs,
which pile up when River's scheduler isn't running.

**Listing** is newest first by ID and unlimited by default, so a pipe is never
silently cut short.

**Untrusted text.** Kinds, queues, arguments and errors are printed literally with
control and bidirectional characters removed. `commands.Run` does the same to the text of
the error it returns, since a Postgres message can carry a job's text. `internal/text.Line` does it for one
line and `text.Block` for several, which `jobs show` indents so a job's text can't pass
for a field. JSON output keeps the full value and writes those characters as `\u`
escapes, since Go's encoder leaves DEL, C1 and bidirectional ones raw.

**Connection.** The standalone command takes `DATABASE_URL` or the libpq variables.
There is no flag for it, since arguments show in the process list. The connection
string is never printed, including in pgx's parse errors.

**Exit codes.** 0 success, 1 failure, 2 bad usage, 3 some jobs failed or weren't
found, `jobs show` of a missing one included. An error that stops a change early is 1,
even when part of it was committed.

**The example's module path** is `example.com/acme`, outside this repo's path, so the
compiler stops it from importing `internal/`.

**UI pages are what fits on screen**, so "select this page" never picks a job that isn't
visible. A page after the first is anchored to the ID above it, and new jobs only shift
the first. Resizing changes the page size but not the anchors already passed, so going
back after shrinking the window can skip rows; going forward never does.

**UI loads.** One at a time, each with a number, and only the newest one's answer is used.
The next refresh is timed from the end of the last, so a slow query can't pile up.

**Searching in the UI** with `/` starts with retryable and discarded ticked when the
filter has no error or states yet, because a completed job keeps its old errors and
requeueing it would run it again. It's visible in the form and can be unticked. A new
search clears the selection, so jobs no longer shown can't be requeued by surprise.

**The UI selection keeps the state each job had when it was selected**, and a requeue
leaves out jobs that have completed or been cancelled since. River's own retries succeed
while an operator is still selecting, as soon as the token works, and those jobs mustn't
run twice. The current state alone can't tell them from completed jobs picked on purpose,
which do run again. A job that isn't loaded yet has no state to compare, so if it's
completed it's left out. Other moves, such as `retryable` to `discarded`, don't matter
here: the job still needs what was asked.

**The commands `e` shows start the way this one did**, since they act on whatever that leads
to. The standalone command gives its schema as `--schema`, even one from `RIVER_SCHEMA`, since
the shell a command gets pasted into may not have that. It can't do the same for
`DATABASE_URL`, which may hold a password, so the shell has to lead to the same database. A
host's own commands and arguments are repeated, but never its flags: one could be a connection
string. It sets `UI.Command` when a flag matters. The title only shows the
program's name, without its folder, cut short when there's no room.

**A mouse can copy those commands whole**, since tmux ignores the clipboard keys by default.
They only break between arguments, with a `\` at the end of the line, and nothing else shares
their rows. A command is drawn whole or not at all, because part of one could run as
something else: with an argument wider than the window or more lines than fit, a message
takes its place, and one that scrolling cuts through stays hidden until all of it fits.

**Confirming in the UI** takes `y` and nothing else, and only once all of the breakdown has
been on screen, which takes scrolling in a very small window. Paging moves by what fits, and
lines that were jumped over don't count as seen. Jobs it says will be left
alone aren't sent, and are unselected. Pressing `r` or `c` while everything that matches is
still being selected waits for that, then asks. A job is unselected once it's handled, so
ones that failed or weren't reached stay selected for another try, unless the user has
unselected them meanwhile. A change never selects anything.

**Quitting during a change** is ctrl+c only. It finishes the current batch of 100, then
exits 1 and says how many jobs were done, with the first failure and any error.

**Text in the UI is simplified to a width every terminal agrees on.** Some terminals
measure a whole cluster and others add up its characters, and a difference wraps rows
and leaves stray cells behind. `plain` in `ui/cells.go` keeps only clusters where both
come out the same. It drops joiners, variation selectors, skin tones and spacing vowel
signs, so Indic text loses some vowels, and draws `?` where nothing else fits. That's
the UI only; `jobs show` has the full text.

**What's on the dashboard** is what `counts` prints: jobs by state, queue and kind, the most
common recent errors, and the oldest waiting job. Both come from `ops.Overview` with the same
parameters, so the numbers match. Errors come before queues and kinds since there are at
most ten of them and they're what an operator is looking for. State columns that don't
fit are summed as `other`, or left out when not even one fits; the total always shows.

**A slow query slows its own refresh.** Every screen waits four times as long as its last
load took, if that's longer than the refresh rate. After an error it's a minute at most, since
a database that can't be reached looks the same as a slow one and could be back any moment. An error search without a state reads
the whole jobs table just as counting does.

**The dashboard is counted every 10 seconds at most**, however fast the list refreshes, since
it always reads the whole table. Coming back to it shows the last count until the next is
due. `ctrl+r` doesn't wait, and neither does the first visit after a change made in the UI or
a failed count.

**Opening an error from the dashboard** searches the failed states for its first line, with
no time limit. That can find more jobs than the dashboard counted: older ones, and ones
where the text is only part of the error. The confirmation has the real number.

**The dashboard never changes jobs.** `r` and `c` there only say where to go, even with a
selection made on the list. Pausing a queue asks first, since it stops work, and takes
one queue at a time; `queues pause --all` does every one. A queue named `*` is refused,
since River takes that for all of them. `q` waits for the database's answer; ctrl+c
doesn't, and exits 1 saying the queue may not be paused.

**Searching from the dashboard starts empty**, since the job list's filter isn't on screen there.

**Settings are saved on every change**, from the UI's own loop, so saves can't overtake each
other and quitting can't lose one. A store should therefore be quick. The file is replaced
whole through a temporary one, following a symlink and respecting a read-only file. Two
sessions changing settings at once overwrite each other. A missing file isn't
reported, since that's how everyone starts.

**`--refresh` isn't saved**, even when the theme is changed in the same session.

**Without color, every theme is drawn as `mono`**, since a cursor made only of color would
disappear. The choice is still saved.

## Assumptions

- Postgres only, through pgx v5. River's SQLite support is out of scope.
- Deleting jobs, editing them, and filtering by tag, priority or metadata aren't
  asked for.
- `ops.Overview` scans the whole jobs table and gets a minute in the UI. On a table where
  that isn't enough, the dashboard says so and the job list still works.

## API gaps

River has no bulk retry and no counting methods, so `ops` loops the first and has its
own SQL for the second. Nothing is needed from a host beyond its pool and its client.

## Conventions

- Conventional Commits, straight to `main`. No attribution lines of any kind in commit
  messages (no `Co-Authored-By`, no "Generated with").
- No code comments by default. One that's really needed is a terse lowercase fragment.
- The repo will be public. Keep out private details: other projects' internals, config,
  local paths, issue text. Say "a host application".
- No emoji in the UI that needs a variation selector; terminals disagree on the width.
- Take ideas from [rivertui](https://github.com/almottier/rivertui) but copy no code: it
  ships no license file.
- `just` sets `GOWORK=off`. Do the same when running `go` directly if a parent folder has
  a `go.work`.
- Postgres tests use `internal/pgtest`, which gives each test its own migrated schema.
  Never point them at a database you care about.
