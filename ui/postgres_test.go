package ui

import (
	"bytes"
	"cmp"
	"strings"
	"testing"

	"github.com/riverqueue/river/rivertype"
	"github.com/stretchr/testify/require"

	"github.com/twopow/rivercli/commands"
	"github.com/twopow/rivercli/internal/pgtest"
	"github.com/twopow/rivercli/ops"
)

func TestExpiredTokenOnPostgres(t *testing.T) {
	db := pgtest.New(t)
	var failed []int64
	for range 30 {
		failed = append(failed,
			db.Insert(t, pgtest.Job{State: rivertype.JobStateRetryable, Errors: []string{"fetch: 401 Unauthorized"}}),
			db.Insert(t, pgtest.Job{State: rivertype.JobStateDiscarded, Errors: []string{"timeout", "fetch: 401 Unauthorized"}}))
	}
	done := db.Insert(t, pgtest.Job{State: rivertype.JobStateCompleted, Errors: []string{"fetch: 401 Unauthorized"}})
	other := db.Insert(t, pgtest.Job{State: rivertype.JobStateDiscarded, Errors: []string{"fetch: 401 Unauthorized", "timeout"}})
	o := ops.New(db.Pool, db.Client)

	h := start(t, o, 100, 15, ops.Filter{})
	h.press("/")
	h.write("401 unauthorized")
	h.press("enter", "right", "A", "r")
	require.Regexp(t, `discarded +30 +will run`, h.screen())
	require.Regexp(t, `retryable +30 +will run`, h.screen())
	h.press("y")
	require.Contains(t, h.screen(), "Requeued 60 jobs.")
	require.Contains(t, h.screen(), "No jobs match.")

	refs, err := o.Match(t.Context(), ops.Filter{States: []rivertype.JobState{rivertype.JobStateAvailable}})
	require.NoError(t, err)
	var got []int64
	for _, ref := range refs {
		got = append(got, ref.ID)
	}
	require.ElementsMatch(t, failed, got)

	h.press("x", "down", "enter")
	require.Contains(t, h.screen(), "completed")
	h.press("esc", "up", "enter", "c")
	require.Contains(t, h.screen(), "Nothing to cancel")
	kept, err := o.Lookup(t.Context(), []int64{done, other})
	require.NoError(t, err)
	require.Equal(t, []ops.JobRef{{ID: other, State: rivertype.JobStateDiscarded}, {ID: done, State: rivertype.JobStateCompleted}}, kept)
}

func TestDashboardMatchesCounts(t *testing.T) {
	db := pgtest.New(t)
	db.InsertQueue(t, "mail")
	db.InsertQueue(t, "idle")
	for i, state := range rivertype.JobStates() {
		for j := range i + 2 {
			job := pgtest.Job{State: state, Kind: []string{"sync", "send_mail"}[j%2], Queue: []string{"default", "mail"}[j%2]}
			if state == rivertype.JobStateDiscarded || state == rivertype.JobStateRetryable {
				job.Errors = []string{[]string{"\n fetch: 401 Unauthorized\r\ntrace", "timeout"}[j%2]}
			}
			db.Insert(t, job)
		}
	}
	o := ops.New(db.Pool, db.Client)
	h := open(t, newModel(t.Context(), o, Options{}), 140, 40)
	h.moveTo("queue mail")
	h.press("p", "y")

	var stdout bytes.Buffer
	require.NoError(t, (&commands.CountsCmd{}).Run(t.Context(), &commands.Env{Ops: o, Stdout: &stdout}))
	counts := map[string]map[string]string{}
	checked := 0
	for line := range strings.Lines(stdout.String()) {
		fields := strings.Split(strings.TrimSpace(line), "\t")
		switch fields[0] {
		case "state":
			require.Regexp(t, `(?m)`+fields[1]+` +`+fields[2]+`( |$)`, h.screen())
		case "error":
			require.Regexp(t, `(?m)^  +`+fields[1]+`  now +`+fields[3]+`$`, h.screen())
		case "queue", "kind":
			if counts[fields[1]] == nil {
				counts[fields[1]] = map[string]string{}
			}
			counts[fields[1]][fields[2]] = fields[3]
		case "oldest_waiting":
			require.Contains(t, h.screen(), "job "+fields[1]+", "+fields[3]+" in "+fields[4])
		}
		checked++
	}
	require.Greater(t, checked, 30)
	require.Len(t, counts, 5)
	var header []string
	for line := range strings.Lines(h.screen()) {
		fields := strings.Fields(strings.ReplaceAll(strings.TrimPrefix(line, ">"), " (paused)", ""))
		if len(fields) == 0 {
			continue
		}
		if fields[0] == "QUEUE" || fields[0] == "KIND" {
			header = fields
			require.Len(t, header, 2+len(rivertype.JobStates()))
		} else if want := counts[fields[0]]; want != nil {
			for i, name := range header[1:] {
				require.Equal(t, cmp.Or(want[name], "0"), fields[i+1], line)
			}
			delete(counts, fields[0])
		}
	}
	require.Empty(t, counts)
	require.Contains(t, h.screen(), "mail (paused)")

	h.press("home", "down", "down", "down")
	if h.m.dash.key == "waiting" {
		h.press("down")
	}
	require.Equal(t, "error fetch: 401 Unauthorized", h.m.dash.key)
	h.press("enter", "A")
	refs, err := o.Match(t.Context(), ops.Filter{States: ops.FailedStates(), Error: "401"})
	require.NoError(t, err)
	require.NotEmpty(t, refs)
	require.Len(t, h.m.selected, len(refs))
}
