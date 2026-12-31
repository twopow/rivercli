package ui

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/riverqueue/river/rivertype"
	"github.com/stretchr/testify/require"

	"github.com/twopow/rivercli/ops"
)

const scheduled = rivertype.JobStateScheduled

func exampleOverview() *ops.Overview {
	now := time.Now()
	hourAgo := now.Add(-time.Hour)
	mail := ops.StateCounts{discarded: 200, retryable: 50, completed: 12_000, inProgress: 3, scheduled: 7}
	sync := ops.StateCounts{discarded: 4, available: 6}
	all := ops.StateCounts{discarded: 204, retryable: 50, completed: 12_000, inProgress: 3, scheduled: 7, available: 6}
	return &ops.Overview{
		At: now, States: all,
		Queues: []ops.QueueCounts{{Name: "default", States: sync}, {Name: "mail", PausedAt: &hourAgo, States: mail}},
		Kinds:  []ops.KindCounts{{Kind: "send_mail", States: mail}, {Kind: "sync", States: sync}},
		TopErrors: []ops.ErrorCount{
			{Error: "fetch: 401 Unauthorized", Count: 250, LatestAt: now.Add(-2 * time.Minute)},
			{Error: "timeout", Count: 4, LatestAt: hourAgo},
		},
		OldestWaiting: &ops.WaitingJob{ID: 2, Kind: "sync", Queue: "default", Since: hourAgo},
	}
}

func startHome(t *testing.T, src *fakeSource, width, height int) *harness {
	t.Helper()
	if src.overview == nil {
		src.overview = exampleOverview()
	}
	return open(t, newModel(t.Context(), src, Options{}), width, height)
}

func (h *harness) moveTo(key string) {
	h.Helper()
	h.press("home")
	for h.m.dash.key != key {
		before := h.m.dash.key
		h.press("down")
		require.NotEqual(h, before, h.m.dash.key, "%s isn't on the dashboard", key)
	}
}

func TestDashboard(t *testing.T) {
	h := startHome(t, &fakeSource{}, 110, 30)
	screen := h.screen()
	require.Contains(t, screen, "dashboard")
	require.Contains(t, screen, "2 queues, 1 paused")
	require.Regexp(t, `> total +12,270 `, screen)
	require.Regexp(t, `discarded +204 `, screen)
	require.Regexp(t, `pending +0 `, screen)
	require.Contains(t, screen, "Oldest waiting 1h, job 2, sync in default")
	require.Regexp(t, `(?m)^ +250  2m +fetch: 401 Unauthorized`, screen)
	require.Regexp(t, `(?m)^  QUEUE +total  retryable  discarded  available  scheduled  running  completed *$`, screen)
	require.Regexp(t, `(?m)^  mail \(paused\) +12,260 +50 +200 +0 +7 +3 +12,000 *$`, screen)
	require.Regexp(t, `(?m)^  send_mail +12,260 +50 +200 +0 +7 +3 +12,000 *$`, screen)

	for _, width := range []int{47, 60, 80} {
		h = startHome(t, &fakeSource{}, width, 40)
		require.Regexp(t, `(?m)^  QUEUE +total .*other *$`, h.screen(), width)
		for _, line := range strings.Split(h.screen(), "\n") {
			if fields := strings.Fields(line); len(fields) > 2 && fields[0] == "default" {
				sum := 0
				for _, field := range fields[2:] {
					var n int
					_, err := fmt.Sscan(field, &n)
					require.NoError(t, err)
					sum += n
				}
				require.Equal(t, "10", fields[1])
				require.Equal(t, 10, sum, line)
			}
		}
	}

	h = open(t, newModel(t.Context(), &fakeSource{overview: &ops.Overview{}}, Options{}), 80, 24)
	require.Contains(t, h.screen(), "No job is waiting past its time")
	require.Contains(t, h.screen(), "No errors among failed jobs")
	require.NotContains(t, h.screen(), "KIND")
	h.press("down", "down", "down", "up", "end", "home", "enter")
	require.Contains(t, h.screen(), "There are no jobs.")
}

func TestDashboardCursorStaysInSight(t *testing.T) {
	healthy := &ops.Overview{Queues: []ops.QueueCounts{{Name: "default"}}}
	h := startHome(t, &fakeSource{overview: healthy}, 40, 9)
	h.moveTo("queue default")
	require.Contains(t, h.screen(), "> default")

	for _, size := range [][2]int{{40, 9}, {80, 24}, {200, 60}} {
		src := &fakeSource{overview: exampleOverview()}
		for i := range 60 {
			src.overview.Kinds = append(src.overview.Kinds, ops.KindCounts{
				Kind: fmt.Sprintf("kind_%02d", i), States: ops.StateCounts{completed: int64(i)},
			})
		}
		h := startHome(t, src, size[0], size[1])
		visited := map[string]bool{}
		for _, key := range []string{"down", "up", "pgdown", "pgup"} {
			for range 80 {
				require.Equal(t, 1, strings.Count(h.screen(), "> "), h.screen())
				visited[h.m.dash.key] = true
				h.press(key)
			}
		}
		require.Contains(t, visited, "kind kind_59")
		require.Contains(t, visited, "error timeout")
		require.Contains(t, visited, "waiting")
		require.Contains(t, h.screen(), "total")
		h.press("end")
		require.Contains(t, h.screen(), "kind_59")
		require.NotContains(t, h.screen(), "below")
	}
}

func TestDashboardCursorFollowsWhatItIsOn(t *testing.T) {
	src := &fakeSource{}
	h := startHome(t, src, 100, 40)
	h.moveTo("queue mail")
	src.overview = exampleOverview()
	src.overview.TopErrors = src.overview.TopErrors[:1]
	src.overview.Queues = append([]ops.QueueCounts{{Name: "another"}}, src.overview.Queues...)
	h.tick()
	require.Equal(t, "queue mail", h.m.dash.key)
	require.Regexp(t, `(?m)^> mail`, h.screen())
	src.overview.Queues = src.overview.Queues[:2]
	h.tick()
	require.NotEqual(t, "queue mail", h.m.dash.key)
	require.Contains(t, h.screen(), "> ")
}

func TestOpenFromDashboard(t *testing.T) {
	for key, want := range map[string]ops.Filter{
		"state total":                   {},
		"error fetch: 401 Unauthorized": {States: ops.FailedStates(), Error: "fetch: 401 Unauthorized"},
		"queue mail":                    {Queues: []string{"mail"}},
		"kind send_mail":                {Kinds: []string{"send_mail"}},
	} {
		h := startHome(t, &fakeSource{}, 100, 40)
		h.m.selected[1] = discarded
		h.moveTo(key)
		h.press("enter")
		require.Equal(t, want, h.m.filter)
		require.False(t, h.m.home)
		require.Empty(t, h.m.selected)
	}

	src := &fakeSource{}
	src.add(3, available, "")
	h := startHome(t, src, 100, 40)
	h.press("right", "right", "enter")
	require.Equal(t, ops.Filter{States: []rivertype.JobState{discarded}}, h.m.filter)
	h.press("x", "tab", "tab", "esc")
	require.True(t, h.m.home)

	h.moveTo("waiting")
	loading := h.m.update(keyPress("enter"))
	require.Contains(t, h.screen(), "Loading…")
	h.press("down", "e", "esc", "s", "right", "esc")
	h.send(loading())
	require.Regexp(t, `State +available`, h.screen())
	h.press("esc")
	require.True(t, h.m.onDashboard())
	src.jobs = nil
	h.press("enter")
	require.Contains(t, h.screen(), "no longer exists")
}

func TestExpiredTokenFromDashboard(t *testing.T) {
	for _, keys := range [][]string{
		{"/", "4", "0", "1", "enter", "A", "r", "y"},
		{"down", "down", "down", "enter", "A", "r", "y"},
	} {
		src := &fakeSource{}
		src.add(3, completed, "fetch: 401 Unauthorized")
		src.add(150, discarded, "fetch: 401 Unauthorized")
		src.add(5, discarded, "timeout")
		h := startHome(t, src, 120, 24)
		h.press(keys...)
		require.Len(t, src.changed, 150)
		require.Contains(t, h.screen(), "Requeued 150 jobs.")
	}
}

func TestDashboardNeverChangesJobs(t *testing.T) {
	src := &fakeSource{}
	src.add(5, discarded, "x")
	h := startHome(t, src, 100, 30)
	h.press("tab", "a", "tab")
	require.Contains(t, h.screen(), "5 selected")
	h.press("r", "y", "c", "y")
	require.Nil(t, h.m.popup)
	require.Empty(t, src.changed)
	require.Contains(t, h.screen(), "Cancel works on jobs.")

	h.press("tab", "u")
	match := h.m.update(keyPress("A"))
	h.press("r", "tab")
	h.send(match())
	require.Nil(t, h.m.popup, "it was asked for on another screen")
	h.press("tab", "r")
	require.Contains(t, h.screen(), "Requeue 5 jobs?")
}

func TestPauseFromDashboard(t *testing.T) {
	src := &fakeSource{}
	h := startHome(t, src, 100, 40)
	h.press("p")
	require.Nil(t, h.m.popup)
	require.Contains(t, h.screen(), "Move to a queue")

	h.moveTo("queue mail")
	h.press("p")
	require.Contains(t, h.screen(), "Resume this queue?")
	h.press("enter", "n")
	require.Empty(t, src.switched)
	h.press("p", "y", "up", "p", "y")
	require.Equal(t, []string{"resume mail", "pause default"}, src.switched)
	require.Contains(t, h.screen(), "Paused queue “default”.")

	h.press("p")
	src.err = fmt.Errorf("pause: %w", ops.ErrNotFound)
	h.press("y")
	require.Contains(t, h.screen(), "River has no record of that queue")
	src.err = errors.New("no \x1b[2Jdatabase")
	h.press("p", "y")
	require.Contains(t, h.screen(), "Can't pause the queue: no [2Jdatabase")
}

func TestEveryQueueIsNeverPausedByName(t *testing.T) {
	src := &fakeSource{overview: exampleOverview()}
	src.overview.Queues = append(src.overview.Queues, ops.QueueCounts{Name: ops.AllQueues})
	h := startHome(t, src, 100, 40)
	h.moveTo("queue *")
	h.press("p", "y")
	require.Nil(t, h.m.popup)
	require.Empty(t, src.switched)
	require.Contains(t, h.screen(), "River takes “*” for every queue.")
}

func TestPauseInProgress(t *testing.T) {
	src := &fakeSource{}
	src.add(150, discarded, "x")
	h := startHome(t, src, 100, 40)
	h.moveTo("queue default")
	h.press("p")
	pause := h.m.update(keyPress("y"))
	require.Contains(t, h.screen(), "Pausing “default”…")
	h.press("q", "p", "y")
	require.False(t, h.quit)
	require.Nil(t, h.m.popup)
	h.send(pause())
	require.Contains(t, h.screen(), "Paused queue “default”.")
	require.NoError(t, h.m.unfinished())

	h.press("p")
	h.m.update(keyPress("y"))
	h.press("tab", "A", "r")
	batch := h.m.update(keyPress("y"))
	h.press("ctrl+c")
	h.send(batch())
	require.True(t, h.quit)
	require.EqualError(t, h.m.unfinished(), "stopped early. Requeued 100 of 150 jobs. "+
		"Also quit before the database answered, so queue “default” may not be paused")

	h = startHome(t, src, 100, 40)
	h.moveTo("queue mail")
	h.press("p")
	h.m.update(keyPress("y"))
	h.press("ctrl+c")
	require.True(t, h.quit)
	require.EqualError(t, h.m.unfinished(), "quit before the database answered, so queue “mail” may not be resumed")
}

func TestSearchFromDashboardStartsEmpty(t *testing.T) {
	src := &fakeSource{}
	src.add(40, completed, "401")
	src.add(20, discarded, "401")
	h := startHome(t, src, 100, 40)
	h.m.filter = ops.Filter{States: []rivertype.JobState{completed}, Kinds: []string{"other"}, Queues: []string{"mail"}}
	h.press("/", "4", "0", "1", "enter")
	require.True(t, isFailed(h.m.filter.States))
	require.Empty(t, h.m.filter.Kinds)
	require.Empty(t, h.m.filter.Queues)
	h.press("A", "r", "y")
	require.Len(t, src.changed, 20)
	h.press("esc", "esc")
	require.True(t, h.m.home)
	h.press("f", "enter")
	require.Equal(t, ops.Filter{}, h.m.filter)
}

func TestOddNamesSurviveTheForm(t *testing.T) {
	src := &fakeSource{overview: exampleOverview()}
	src.overview.Kinds = append(src.overview.Kinds, ops.KindCounts{Kind: " "})
	h := startHome(t, src, 100, 40)
	h.moveTo("kind  ")
	h.press("enter", "f", "enter")
	require.Equal(t, []string{" "}, h.m.filter.Kinds)
}

func TestClockBelongsToWhatIsShown(t *testing.T) {
	src := &fakeSource{overview: exampleOverview()}
	src.add(3, discarded, "x")
	m := newModel(t.Context(), src, Options{})
	clock := time.Date(2026, 1, 1, 10, 0, 0, 0, time.Local)
	m.now = func() time.Time { return clock }
	h := open(t, m, 100, 30)
	h.press("tab")
	clock = clock.Add(30 * time.Minute)
	h.tick()
	require.Contains(t, h.screen(), "10:30:00")
	clock = clock.Add(time.Minute)
	opening := m.update(keyPress("enter"))
	require.Contains(t, h.screen(), "10:30:00")
	h.send(opening())
	require.Contains(t, h.screen(), "10:31:00")
	listing := m.update(keyPress("esc"))
	require.Contains(t, h.screen(), "10:30:00")
	h.send(listing())
	counting := m.update(keyPress("tab"))
	require.Contains(t, h.screen(), "10:00:00")
	src.err = errors.New("no database")
	h.send(counting())
	require.Contains(t, h.screen(), "10:00:00")
	src.err = nil
	h.tick()
	require.Contains(t, h.screen(), "10:31:00")
}

func TestDashboardLoads(t *testing.T) {
	src := &fakeSource{overview: exampleOverview()}
	m := newModel(t.Context(), src, Options{Refresh: time.Second})
	clock := time.Now()
	m.now = func() time.Time { return clock }
	h := open(t, m, 100, 30)
	var waits []time.Duration
	m.after = func(d time.Duration, _ tea.Msg) tea.Cmd {
		waits = append(waits, d)
		return nil
	}
	h.tick()
	require.Equal(t, 2, src.overviews)
	h.send(tea.WindowSizeMsg{Width: 120, Height: 50})
	require.Equal(t, 2, src.overviews, "resizing doesn't count again")

	slow := m.update(tickMsg{m.load.seq})
	require.Nil(t, m.update(tickMsg{m.load.seq}), "refreshes don't overlap")
	clock = clock.Add(20 * time.Second)
	h.send(slow())
	stale := m.update(tickMsg{m.load.seq})
	h.press("tab")
	src.overview = &ops.Overview{}
	h.send(stale())
	require.EqualValues(t, 12_270, m.dash.overview.States.Total())
	require.Equal(t, []time.Duration{dashboardRefresh, 80 * time.Second, time.Second}, waits)

	h.press("tab")
	src.err = errors.New("no database")
	h.tick()
	require.Contains(t, h.screen(), "Can't refresh, still trying: no database")
	require.Contains(t, h.screen(), "total")

	h = open(t, newModel(t.Context(), src, Options{}), 100, 30)
	require.Contains(t, h.screen(), "Can't load the dashboard.")
	h.press("down", "enter", "p", "r")
	require.Contains(t, h.screen(), "Can't load the dashboard.")
}

func TestSlowListBacksOff(t *testing.T) {
	src := &fakeSource{}
	src.add(3, discarded, "x")
	m := newModel(t.Context(), src, Options{Filter: ops.Filter{Error: "x"}})
	clock := time.Now()
	m.now = func() time.Time { return clock }
	h := open(t, m, 100, 30)
	var waits []time.Duration
	m.after = func(d time.Duration, _ tea.Msg) tea.Cmd {
		waits = append(waits, d)
		return nil
	}
	for _, took := range []time.Duration{40 * time.Second, 100 * time.Millisecond} {
		slow := m.update(tickMsg{m.load.seq})
		clock = clock.Add(took)
		h.send(slow())
	}
	require.Equal(t, []time.Duration{160 * time.Second, DefaultRefresh}, waits)

	src.err = errors.New("no route to host")
	failing := m.update(tickMsg{m.load.seq})
	clock = clock.Add(loadTimeout)
	h.send(failing())
	require.Equal(t, maxErrorWait, waits[2], "it could be back any moment")
}

func TestVisitingTheDashboardDoesntCountAgain(t *testing.T) {
	src := &fakeSource{overview: exampleOverview()}
	src.add(3, discarded, "x")
	m := newModel(t.Context(), src, Options{})
	clock := time.Now()
	m.now = func() time.Time { return clock }
	h := open(t, m, 100, 40)
	var wait time.Duration
	m.after = func(d time.Duration, _ tea.Msg) tea.Cmd {
		wait = d
		return nil
	}
	visit := func(want int, keys ...string) {
		t.Helper()
		before := src.overviews
		h.press(keys...)
		require.True(t, m.onDashboard())
		require.Equal(t, want, src.overviews-before, keys)
		require.Contains(t, h.screen(), "12,270")
	}
	h.moveTo("waiting")
	clock = clock.Add(3 * time.Second)
	visit(0, "tab", "tab")
	require.Equal(t, 7*time.Second, wait)
	visit(0, "enter", "esc")
	visit(0, "tab", "enter", "esc", "tab")

	listing := m.update(keyPress("tab"))
	visit(0, "tab")
	src.err = errors.New("too late")
	h.send(listing())
	require.NotContains(t, h.screen(), "too late")
	h.press("tab", "ctrl+r")
	require.Contains(t, h.screen(), "Can't refresh, still trying: too late")
	src.err = nil
	visit(0, "tab")
	require.NotContains(t, h.screen(), "too late", "that was the list's trouble")
	h.tick()
	require.Equal(t, 2, src.overviews, "the timer still counts")

	visit(1, "ctrl+r")
	clock = clock.Add(dashboardRefresh)
	visit(1, "tab", "tab")

	visit(1, "tab", "space", "r", "y", "tab")
	visit(0, "tab", "tab")

	h.moveTo("queue default")
	h.press("p")
	pause := m.update(keyPress("y"))
	h.press("tab")
	h.send(pause())
	visit(1, "tab")

	src.err = errors.New("no database")
	h.press("ctrl+r")
	src.err = nil
	visit(1, "tab", "tab")

	slow := m.update(keyPress("ctrl+r"))
	clock = clock.Add(20 * time.Second)
	h.send(slow())
	clock = clock.Add(70 * time.Second)
	visit(0, "tab", "tab")
	require.Equal(t, 10*time.Second, wait, "four times what counting took")
}

func TestScriptsOnDashboard(t *testing.T) {
	overview := exampleOverview()
	paused := time.Now()
	for i, s := range scripts {
		states := ops.StateCounts{discarded: int64(i)}
		queue := ops.QueueCounts{Name: s + s, States: states}
		if i%2 == 0 {
			queue.PausedAt = &paused
		}
		overview.Queues = append(overview.Queues, queue)
		overview.Kinds = append(overview.Kinds, ops.KindCounts{Kind: s + "\x1b[2J" + s, States: states})
		overview.TopErrors = append(overview.TopErrors, ops.ErrorCount{Error: strings.Repeat(s, 9), LatestAt: paused})
		overview.OldestWaiting = &ops.WaitingJob{ID: 1, Kind: s, Queue: s}
	}
	for _, width := range []int{40, 77, 133} {
		h := startHome(t, &fakeSource{overview: overview}, width, 12)
		for range 3 * len(scripts) {
			h.press("p", "y", "down")
		}
	}
}

func TestDashboardLoadsWhileTooSmall(t *testing.T) {
	src := &fakeSource{}
	h := startHome(t, src, 100, 30)
	want := h.screen()
	for _, size := range [][2]int{{10, 3}, {1, 1}, {0, 0}} {
		h.send(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
		h.tick()
	}
	h.send(tea.WindowSizeMsg{Width: 100, Height: 30})
	require.Equal(t, strings.SplitN(want, "\n", 2)[1], strings.SplitN(h.screen(), "\n", 2)[1])
}
