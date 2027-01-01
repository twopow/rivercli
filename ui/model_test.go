package ui

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/riverqueue/river/rivertype"
	"github.com/stretchr/testify/require"

	"github.com/twopow/rivercli/ops"
)

const (
	available  = rivertype.JobStateAvailable
	cancelled  = rivertype.JobStateCancelled
	completed  = rivertype.JobStateCompleted
	discarded  = rivertype.JobStateDiscarded
	retryable  = rivertype.JobStateRetryable
	inProgress = rivertype.JobStateRunning
)

type fakeSource struct {
	overview  *ops.Overview
	overviews int
	switched  []string
	jobs      []*rivertype.JobRow
	err       error
	fail      map[int64]error
	stopAt    int
	changed   []ops.JobRef
	lists     []ops.ListParams
}

func (s *fakeSource) add(n int, state rivertype.JobState, message string) {
	for range n {
		job := &rivertype.JobRow{
			ID: int64(len(s.jobs) + 1), State: state, Kind: "sync", Queue: "default", Attempt: 1, MaxAttempts: 25,
			EncodedArgs: []byte(`{"account":"a"}`), Metadata: []byte(`{}`), CreatedAt: time.Now(),
		}
		if message != "" {
			job.Errors = []rivertype.AttemptError{{Attempt: 1, Error: message, Trace: "main.go:1"}}
		}
		s.jobs = append(s.jobs, job)
	}
}

func (s *fakeSource) matching(f ops.Filter) []*rivertype.JobRow {
	var jobs []*rivertype.JobRow
	for _, job := range slices.Backward(s.jobs) {
		message := ""
		if len(job.Errors) > 0 {
			message = strings.ToLower(job.Errors[len(job.Errors)-1].Error)
		}
		if (len(f.States) == 0 || slices.Contains(f.States, job.State)) &&
			(len(f.Kinds) == 0 || slices.Contains(f.Kinds, job.Kind)) &&
			strings.Contains(message, strings.ToLower(f.Error)) {
			copied := *job
			jobs = append(jobs, &copied)
		}
	}
	return jobs
}

func (s *fakeSource) List(ctx context.Context, params ops.ListParams) (*ops.Page, error) {
	s.lists = append(s.lists, params)
	if err := cmpErr(ctx.Err(), s.err); err != nil {
		return nil, err
	}
	page := &ops.Page{}
	for _, job := range s.matching(params.Filter) {
		if (params.Before == 0 || job.ID < params.Before) && len(page.Jobs) < params.Limit {
			page.Jobs = append(page.Jobs, job)
		}
	}
	return page, nil
}

func cmpErr(errs ...error) error {
	for _, err := range errs {
		if err != nil {
			return err
		}
	}
	return nil
}

func (s *fakeSource) find(id int64) *rivertype.JobRow {
	i := slices.IndexFunc(s.jobs, func(job *rivertype.JobRow) bool { return job.ID == id })
	if i < 0 {
		return nil
	}
	return s.jobs[i]
}

func (s *fakeSource) Get(_ context.Context, id int64) (*rivertype.JobRow, error) {
	job := s.find(id)
	if job == nil {
		return nil, fmt.Errorf("get job: %w", ops.ErrNotFound)
	}
	copied := *job
	return &copied, s.err
}

func (s *fakeSource) Match(_ context.Context, filter ops.Filter) ([]ops.JobRef, error) {
	var refs []ops.JobRef
	for _, job := range s.matching(filter) {
		refs = append(refs, ops.JobRef{ID: job.ID, State: job.State})
	}
	return refs, s.err
}

func (s *fakeSource) Lookup(_ context.Context, ids []int64) ([]ops.JobRef, error) {
	var refs []ops.JobRef
	for _, id := range ids {
		if job := s.find(id); job != nil {
			refs = append(refs, ops.JobRef{ID: id, State: job.State})
		}
	}
	return refs, s.err
}

func (s *fakeSource) change(refs []ops.JobRef, outcome func(rivertype.JobState) ops.Outcome, to rivertype.JobState) ([]ops.JobResult, error) {
	var results []ops.JobResult
	for _, ref := range refs {
		if s.stopAt > 0 && len(s.changed) == s.stopAt {
			return results, errors.New("connection \x1b[2Jlost")
		}
		s.changed = append(s.changed, ref)
		job := s.find(ref.ID)
		result := ops.JobResult{ID: ref.ID, State: job.State, Outcome: outcome(job.State)}
		switch {
		case s.fail[ref.ID] != nil:
			result.Outcome, result.Err = ops.OutcomeFailed, s.fail[ref.ID]
		case job.State != ref.State:
			result.Outcome = ops.OutcomeStateChanged
		default:
			job.State = to
		}
		results = append(results, result)
	}
	return results, nil
}

func (s *fakeSource) Retry(_ context.Context, refs []ops.JobRef) ([]ops.JobResult, error) {
	return s.change(refs, ops.RetryOutcome, available)
}

func (s *fakeSource) Cancel(_ context.Context, refs []ops.JobRef) ([]ops.JobResult, error) {
	return s.change(refs, ops.CancelOutcome, rivertype.JobStateCancelled)
}

func (s *fakeSource) Overview(ctx context.Context, _ ops.OverviewParams) (*ops.Overview, error) {
	s.overviews++
	if err := cmpErr(ctx.Err(), s.err); err != nil {
		return nil, err
	}
	if s.overview == nil {
		return &ops.Overview{}, nil
	}
	return s.overview, nil
}

func (s *fakeSource) PauseQueue(_ context.Context, name string) error {
	s.switched = append(s.switched, "pause "+name)
	return s.err
}

func (s *fakeSource) ResumeQueue(_ context.Context, name string) error {
	s.switched = append(s.switched, "resume "+name)
	return s.err
}

type harness struct {
	*testing.T
	m    *model
	quit bool
}

func start(t *testing.T, src source, width, height int, filter ops.Filter) *harness {
	t.Helper()
	m := newModel(t.Context(), src, Options{Filter: filter})
	m.home = false
	return open(t, m, width, height)
}

func open(t *testing.T, m *model, width, height int) *harness {
	t.Helper()
	m.after = func(time.Duration, tea.Msg) tea.Cmd { return nil }
	h := &harness{T: t, m: m}
	h.send(tea.WindowSizeMsg{Width: width, Height: height})
	return h
}

func (h *harness) send(msg tea.Msg) {
	h.Helper()
	cmd := h.m.update(msg)
	h.check()
	if cmd == nil {
		return
	}
	switch next := cmd().(type) {
	case nil:
	case tea.QuitMsg:
		h.quit = true
	default:
		h.send(next)
	}
}

func (h *harness) check() {
	h.Helper()
	screen := h.screen()
	lines := strings.Split(screen, "\n")
	require.LessOrEqual(h, len(lines), max(h.m.height, 1))
	for _, line := range lines {
		require.LessOrEqual(h, ansi.StringWidth(line), h.m.width, line)
		requireAgreement(h.T, line, line)
	}
	require.NotContains(h, screen, "\x1b")
}

func (h *harness) screen() string { return ansi.Strip(h.m.render()) }

var namedKeys = map[string]tea.Key{
	"space": {Code: tea.KeySpace, Text: " "}, "enter": {Code: tea.KeyEnter}, "esc": {Code: tea.KeyEscape},
	"tab": {Code: tea.KeyTab}, "backspace": {Code: tea.KeyBackspace}, "delete": {Code: tea.KeyDelete},
	"up": {Code: tea.KeyUp}, "down": {Code: tea.KeyDown}, "left": {Code: tea.KeyLeft}, "right": {Code: tea.KeyRight},
	"home": {Code: tea.KeyHome}, "end": {Code: tea.KeyEnd}, "pgdown": {Code: tea.KeyPgDown},
	"ctrl+c": {Code: 'c', Mod: tea.ModCtrl}, "ctrl+r": {Code: 'r', Mod: tea.ModCtrl}, "ctrl+u": {Code: 'u', Mod: tea.ModCtrl}, "ctrl+k": {Code: 'k', Mod: tea.ModCtrl}, "ctrl+w": {Code: 'w', Mod: tea.ModCtrl},
}

func keyPress(name string) tea.KeyPressMsg {
	if key, ok := namedKeys[name]; ok {
		return tea.KeyPressMsg(key)
	}
	return tea.KeyPressMsg{Code: []rune(name)[0], Text: name}
}

func (h *harness) press(keys ...string) {
	h.Helper()
	for _, key := range keys {
		h.send(keyPress(key))
	}
}

func (h *harness) write(s string) {
	h.Helper()
	for _, r := range s {
		if r == ' ' {
			h.press("space")
		} else {
			h.press(string(r))
		}
	}
}

func (h *harness) tick() {
	h.Helper()
	h.send(tickMsg{h.m.load.seq})
}

func (h *harness) selected() []int64 {
	var ids []int64
	for id := range h.m.selected {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	return ids
}

func TestExpiredToken(t *testing.T) {
	src := &fakeSource{}
	src.add(3, completed, "401 Unauthorized")
	src.add(150, discarded, "fetch: 401 Unauthorized")
	src.add(100, retryable, "fetch: 401 Unauthorized")
	src.add(5, discarded, "timeout")
	h := start(t, src, 100, 20, ops.Filter{})

	h.press("/")
	h.write("401 unauthorized")
	h.press("enter")
	require.Contains(t, h.screen(), "error contains “401 unauthorized”, failed")
	h.press("A")
	require.Len(t, h.m.selected, 250)
	h.press("r")
	require.Contains(t, h.screen(), "Requeue 250 jobs?")
	require.Regexp(t, `discarded +150 +will run`, h.screen())
	require.Regexp(t, `retryable +100 +will run`, h.screen())
	require.Empty(t, src.changed)
	h.press("y")

	require.Len(t, src.changed, 250)
	require.Empty(t, h.m.selected)
	require.Contains(t, h.screen(), "Requeued 250 jobs.")
	require.Contains(t, h.screen(), "No jobs match.")
	h.tick()
	h.tick()
	require.Contains(t, h.screen(), "Requeued 250 jobs.")
	for _, job := range src.jobs[:3] {
		require.Equal(t, completed, job.State)
	}
}

func TestSelectionFollowsIDs(t *testing.T) {
	src := &fakeSource{}
	src.add(30, discarded, "x")
	h := start(t, src, 100, 15, ops.Filter{})
	h.press("space", "down", "space")
	require.Equal(t, []int64{28, 30}, h.selected())
	require.Equal(t, int64(27), h.m.list.current().ID)

	src.add(3, discarded, "new")
	h.tick()
	require.Equal(t, []int64{28, 30}, h.selected())
	require.Equal(t, int64(27), h.m.list.current().ID)
	require.Regexp(t, `(?m)^  \* 30 `, h.screen())
	require.Regexp(t, `(?m)^    31 `, h.screen())

	src.add(50, discarded, "new")
	h.tick()
	require.Equal(t, []int64{28, 30}, h.selected())
	h.press("r", "y")
	require.Equal(t, []ops.JobRef{{ID: 28, State: discarded}, {ID: 30, State: discarded}}, src.changed)
}

func TestPages(t *testing.T) {
	src := &fakeSource{}
	src.add(25, discarded, "x")
	h := start(t, src, 100, 15, ops.Filter{})
	require.Equal(t, 10, h.m.list.rows)
	require.Contains(t, h.screen(), "page 1, more after it")

	h.press("a")
	require.Len(t, h.m.selected, 10)
	h.press("right")
	require.Equal(t, int64(15), h.m.list.current().ID)
	h.press("a")
	require.Len(t, h.m.selected, 20)
	h.press("a")
	require.Len(t, h.m.selected, 10)

	h.press("right")
	require.Contains(t, h.screen(), "page 3")
	require.NotContains(t, h.screen(), "more after it")
	require.Len(t, h.m.list.jobs, 5)
	h.press("right")
	require.Contains(t, h.screen(), "page 3")
	h.press("up")
	require.Equal(t, int64(6), h.m.list.current().ID)
	h.press("down")
	require.Equal(t, int64(5), h.m.list.current().ID)

	src.jobs = src.jobs[5:]
	h.tick()
	require.Contains(t, h.screen(), "page 2")
	require.Equal(t, int64(6), h.m.list.current().ID)

	h.send(tea.WindowSizeMsg{Width: 100, Height: 9})
	require.Len(t, h.m.list.jobs, 4)
	h.press("a", "u", "a")
	require.Len(t, h.m.selected, 4)
	h.send(tea.WindowSizeMsg{Width: 100, Height: 20})
	require.Len(t, h.m.list.jobs, 10)
}

func TestStaleResponsesAreDropped(t *testing.T) {
	src := &fakeSource{}
	src.add(5, discarded, "one")
	src.add(5, discarded, "two")
	h := start(t, src, 100, 20, ops.Filter{})

	slow := h.m.update(tickMsg{h.m.load.seq})
	require.NotNil(t, slow)
	require.Nil(t, h.m.update(tickMsg{h.m.load.seq}), "refreshes don't overlap")
	stale := pageMsg{h.m.load.seq, &ops.Page{Jobs: src.matching(ops.Filter{})}, nil}

	match := h.m.update(keyPress("A"))
	h.press("/")
	h.write("two")
	h.press("enter")
	require.Len(t, h.m.list.jobs, 5)
	h.send(stale)
	h.send(slow())
	require.Len(t, h.m.list.jobs, 5)
	h.send(match())
	require.Empty(t, h.m.selected)
}

func TestSearchClearsSelection(t *testing.T) {
	src := &fakeSource{}
	src.add(5, discarded, "one")
	h := start(t, src, 100, 20, ops.Filter{})
	h.press("a", "/", "enter")
	require.Empty(t, h.m.selected)
	require.Contains(t, h.screen(), "Unselected 5 jobs, since the search changed.")
}

func TestRequeueWhileStillMatching(t *testing.T) {
	src := &fakeSource{}
	src.add(40, discarded, "one")
	h := start(t, src, 100, 20, ops.Filter{})
	match := h.m.update(keyPress("A"))
	h.press("r", "y")
	require.Nil(t, h.m.popup)
	require.Empty(t, src.changed)
	h.send(match())
	require.Contains(t, h.screen(), "Requeue 40 jobs?")
}

func TestConfirmation(t *testing.T) {
	src := &fakeSource{}
	src.add(2, completed, "")
	src.add(3, inProgress, "")
	src.add(4, discarded, "x")
	src.add(1, discarded, "x")
	h := start(t, src, 100, 20, ops.Filter{})
	h.press("a")
	src.jobs = src.jobs[:9]
	before := h.m.update(keyPress("r"))
	h.press("y")
	require.Empty(t, src.changed, "not before the breakdown is shown")
	h.send(before())
	require.Contains(t, h.screen(), "Requeue 6 of 10 jobs?")
	require.Regexp(t, `completed +2 +will run again`, h.screen())
	require.Regexp(t, `running +3 +left alone`, h.screen())
	require.Regexp(t, `not found +1 +deleted`, h.screen())
	h.press("enter", "space")
	require.Empty(t, src.changed, "only y confirms")
	h.press("n")
	require.Nil(t, h.m.popup)
	require.Len(t, h.m.selected, 10)

	h.tick()
	h.press("u", "r")
	require.Contains(t, h.screen(), "Requeue job 9?")
	h.press("esc", "end", "r")
	require.Contains(t, h.screen(), "Requeue job 1?")
	h.press("esc", "up", "up", "c")
	require.Contains(t, h.screen(), "Cancel job 3?")
	require.Contains(t, h.screen(), "will be asked to stop")
	h.press("esc", "r")
	require.Contains(t, h.screen(), "Nothing to requeue")
	h.press("y")
	require.Empty(t, src.changed)

	h.press("esc")
	src.err = errors.New("no \x1b[31mdatabase")
	h.press("r")
	require.Contains(t, h.screen(), "nothing changed")
	require.Contains(t, h.screen(), "no [31mdatabase")
	h.press("y")
	require.Empty(t, src.changed)
}

func TestJobsDoneSinceSelectedAreLeftAlone(t *testing.T) {
	for _, pick := range [][]string{{"A"}, {"a"}, {"space", "space", "space", "space"}} {
		src := &fakeSource{}
		src.add(2, retryable, "401 Unauthorized")
		src.add(2, discarded, "401 Unauthorized")
		h := start(t, src, 100, 24, ops.Filter{})
		h.press(pick...)
		require.Len(t, h.m.selected, 4)
		src.jobs[0].State, src.jobs[2].State = completed, cancelled
		h.tick()
		h.press("r")
		require.Contains(t, h.screen(), "Requeue 2 of 4 jobs?")
		require.Regexp(t, `discarded +1 +will run `, h.screen())
		require.Regexp(t, `retryable +1 +will run `, h.screen())
		require.Regexp(t, `completed +1 +since selected, left alone`, h.screen())
		require.Regexp(t, `cancelled +1 +since selected, left alone`, h.screen())
		h.press("y")
		require.Equal(t, []ops.JobRef{{ID: 2, State: retryable}, {ID: 4, State: discarded}}, src.changed)
		require.Empty(t, h.m.selected, "or the next r would ask about them again")
	}
}

func TestCompletedJobsCanStillBeRerun(t *testing.T) {
	src := &fakeSource{}
	src.add(3, completed, "")
	src.add(2, discarded, "x")
	h := start(t, src, 100, 24, ops.Filter{})
	h.press("A", "r")
	require.Contains(t, h.screen(), "Requeue 5 jobs?")
	require.Regexp(t, `completed +3 +will run again`, h.screen())
	h.press("y")
	require.Len(t, src.changed, 5)

	src.jobs[4].State = completed
	h.press("r")
	require.Contains(t, h.screen(), "Nothing to requeue", "it was available when the list loaded")
	require.Regexp(t, `completed +1 +since selected, left alone`, h.screen())
	h.press("y", "esc")
	require.Len(t, src.changed, 5)
	h.tick()
	h.press("r", "y")
	require.Equal(t, ops.JobRef{ID: 5, State: completed}, src.changed[5])

	src.jobs[4].State = completed
	h.tick()
	h.press("enter", "r", "y")
	require.Equal(t, ops.JobRef{ID: 5, State: completed}, src.changed[6])

	for i, keys := range [][]string{{"space"}, {"a"}} {
		src.jobs[4].State = completed
		h.press("esc", "home")
		h.tick()
		h.press("u")
		h.press(keys...)
		h.press("r", "y")
		require.Contains(t, src.changed[7+i:], ops.JobRef{ID: 5, State: completed}, keys)
	}
}

func TestJobNotSeenYetIsLeftAloneIfDone(t *testing.T) {
	src := &fakeSource{overview: exampleOverview()}
	src.add(3, completed, "")
	h := startHome(t, src, 100, 40)
	h.moveTo("waiting")
	h.m.update(keyPress("enter"))
	h.press("r")
	require.Contains(t, h.screen(), "Nothing to requeue")
	h.press("y")
	require.Empty(t, src.changed)
}

func TestLateMatchDoesntRunJobsAgain(t *testing.T) {
	src := &fakeSource{}
	src.add(20, discarded, "x")
	h := start(t, src, 100, 24, ops.Filter{States: ops.FailedStates()})
	h.press("A", "r")
	batch := h.m.update(keyPress("y"))
	late := h.m.update(keyPress("A"))()
	h.send(batch())
	for _, job := range src.jobs {
		job.State = completed
	}
	src.changed = nil
	h.send(late)
	h.press("r", "y")
	require.Empty(t, src.changed)
}

func TestConfirmingTakesTheWholeBreakdown(t *testing.T) {
	src := &fakeSource{}
	for _, state := range rivertype.JobStates() {
		src.add(1, state, "x")
	}
	h := start(t, src, 40, 9, ops.Filter{})
	h.press("A", "r")
	require.NotContains(t, h.screen(), "y requeue")
	h.press("y")
	require.Empty(t, src.changed, "part of it is still out of sight")
	h.press("pgdown")
	require.Contains(t, h.screen(), "y requeue")
	h.press("up", "y")
	require.Len(t, src.changed, 6)
}

func breakdownOfTwelveLines(t *testing.T) (*fakeSource, *harness) {
	src := &fakeSource{}
	for _, state := range rivertype.JobStates() {
		src.add(2, state, "x")
	}
	src.add(2, discarded, "x")
	h := start(t, src, 40, 9, ops.Filter{})
	h.press("A")
	src.find(17).State, src.find(18).State = cancelled, completed
	h.press("r")
	return src, h
}

func TestPagingShowsEveryLineOfTheBreakdown(t *testing.T) {
	for _, key := range []string{"pgdown", "space", "down"} {
		src, h := breakdownOfTwelveLines(t)
		seen := h.screen()
		for presses := 0; !strings.Contains(h.screen(), "y requeue"); presses++ {
			require.Less(t, presses, 12, key)
			h.press("y")
			require.Empty(t, src.changed)
			h.press(key)
			seen += h.screen()
		}
		for _, state := range rivertype.JobStates() {
			require.Regexp(t, string(state)+" +2 ", seen, key)
		}
		require.Regexp(t, "cancelled +1 +since selected", seen, key)
		require.Regexp(t, "completed +1 +since selected", seen, key)
		h.press("y")
		require.Len(t, src.changed, 12)
	}
}

func TestLinesOfTheBreakdownThatWereSkippedArentSeen(t *testing.T) {
	src, h := breakdownOfTwelveLines(t)
	h.m.popup.scrolled().offset = 8
	h.send(tea.WindowSizeMsg{Width: 40, Height: 9})
	require.Contains(t, h.screen(), "since selected")
	require.NotContains(t, h.screen(), "y requeue")
	h.press("y")
	require.Empty(t, src.changed)
	h.send(tea.WindowSizeMsg{Width: 60, Height: 24})
	require.Contains(t, h.screen(), "y requeue")
	h.send(tea.WindowSizeMsg{Width: 40, Height: 9})
	h.press("y")
	require.Len(t, src.changed, 12, "all of it was on screen before the window shrank")
}

func TestPartialResults(t *testing.T) {
	src := &fakeSource{fail: map[int64]error{7: errors.New("unique \x1b[2Jconflict")}}
	src.add(250, discarded, "x")
	h := start(t, src, 100, 20, ops.Filter{})
	h.press("A", "r")
	src.find(9).State = completed
	h.press("y")
	require.Contains(t, h.screen(), "Requeued 248 of 250 jobs. 1 failed. 1 changed state meanwhile, left alone.")
	require.Contains(t, h.screen(), "Job 7: unique [2Jconflict")
	require.Equal(t, completed, src.find(9).State)
	require.Equal(t, []int64{7}, h.selected())
	h.press("esc", "m")
	require.Contains(t, h.screen(), "Last requeue")

	src = &fakeSource{stopAt: 130}
	src.add(250, discarded, "x")
	h = start(t, src, 100, 20, ops.Filter{})
	h.press("A", "r", "y")
	require.Contains(t, h.screen(), "Requeued 130 of 250 jobs. connection [2Jlost")
	require.Regexp(t, `discarded +130 +requeued`, h.screen())
	require.Len(t, h.m.selected, 120)
}

func TestQuitDuringChange(t *testing.T) {
	src := &fakeSource{}
	src.add(250, discarded, "x")
	h := start(t, src, 100, 20, ops.Filter{})
	h.press("A", "r")
	batch := h.m.update(keyPress("y"))
	h.press("q", "r", "c")
	require.False(t, h.quit)
	require.Contains(t, h.screen(), "Requeueing 0 of 250 jobs…")
	h.press("ctrl+c")
	require.False(t, h.quit)
	h.send(batch())
	require.True(t, h.quit)
	require.Len(t, src.changed, 100)
	require.EqualError(t, h.m.unfinished(), "stopped early. Requeued 100 of 250 jobs.")

	h = start(t, src, 100, 20, ops.Filter{})
	h.press("A", "r")
	h.m.update(keyPress("y"))
	h.press("ctrl+c", "ctrl+c")
	require.True(t, h.quit)
	require.EqualError(t, h.m.unfinished(), "stopped early, with a batch still running. Before it: Requeued 0 of 150 jobs.")
}

func TestRefreshErrors(t *testing.T) {
	src := &fakeSource{}
	src.add(3, discarded, "x")
	h := start(t, src, 100, 20, ops.Filter{})
	h.press("space", "r", "y")
	src.err = errors.New("no\ndatabase")
	h.tick()
	require.Contains(t, h.screen(), "Can't refresh, still trying: no database")
	require.Contains(t, h.screen(), "Requeued job 3.")
	require.Len(t, h.m.list.jobs, 3)
	src.err = nil
	h.tick()
	require.NotContains(t, h.screen(), "Can't refresh")
	require.Contains(t, h.screen(), "Requeued job 3.")
}

func TestClosedPopupLeavesNothing(t *testing.T) {
	src := &fakeSource{}
	src.add(40, discarded, "⚠️ 일본어 일본어 일본어 일본어 일본어 일본어 🧑‍💻🏷️ [red] end")
	for _, size := range [][2]int{{100, 24}, {61, 15}, {40, 9}} {
		h := start(t, src, size[0], size[1], ops.Filter{})
		for _, open := range []string{"/", "f", "?", "e", "r", "c"} {
			before := h.m.render()
			h.press(open)
			require.NotEqual(t, before, h.m.render())
			require.Len(t, strings.Split(h.screen(), "\n"), size[1])
			h.press("down", "down", "esc")
			require.Equal(t, before, h.m.render(), open)
		}
	}
}

func TestLongErrorsDontSlowTheKeys(t *testing.T) {
	src := &fakeSource{}
	src.add(50, discarded, "fetch:\n"+strings.Repeat("01234é789 ", 100_000))
	h := start(t, src, 120, 50, ops.Filter{})
	require.Regexp(t, `fetch: (01234é789 )+0?1?2?3?4?é?7?8?9?…`, h.screen())
	began := time.Now()
	h.press("down", "r", "esc")
	require.Less(t, time.Since(began), time.Second, "cleaning all of them takes many")
}

func TestDetail(t *testing.T) {
	src := &fakeSource{}
	src.add(3, discarded, "boom \x1b[31m[red]\n"+strings.Repeat("long ", 40))
	h := start(t, src, 60, 40, ops.Filter{})
	h.press("down", "enter")
	screen := h.screen()
	require.Contains(t, screen, "job 2")
	require.Contains(t, screen, `"account": "a"`)
	require.Contains(t, screen, "boom [31m[red]")
	require.Contains(t, screen, "main.go:1")

	h.send(tea.WindowSizeMsg{Width: 60, Height: 12})
	require.Contains(t, h.screen(), "more lines below")
	h.press("end")
	require.Contains(t, h.screen(), "Metadata")
	h.press("r", "y")
	require.Equal(t, []ops.JobRef{{ID: 2, State: discarded}}, src.changed)
	require.Contains(t, h.screen(), "Requeued job 2.")
	h.press("home")
	require.Regexp(t, `State +available`, h.screen())

	src.jobs = src.jobs[:1]
	h.tick()
	require.Contains(t, h.screen(), "deleted")
	h.press("esc")
	require.Nil(t, h.m.detail)
	require.Len(t, h.m.list.jobs, 1)
}

func TestTooSmall(t *testing.T) {
	src := &fakeSource{}
	src.add(3, discarded, "x")
	h := start(t, src, 100, 20, ops.Filter{})
	h.press("r")
	for _, size := range [][2]int{{10, 3}, {1, 1}, {200, 5}, {39, 30}, {0, 0}} {
		h.send(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
		h.press("y")
		require.Empty(t, src.changed, "nothing unseen can be confirmed")
	}
	h.send(tea.WindowSizeMsg{Width: 100, Height: 20})
	require.Contains(t, h.screen(), "Requeue job 3?")
}

func TestFailuresDontReselect(t *testing.T) {
	for _, during := range [][]string{{"u"}, {"/", "t", "w", "o", "enter"}} {
		src := &fakeSource{fail: map[int64]error{3: errors.New("conflict")}}
		src.add(5, discarded, "one")
		src.add(2, discarded, "two")
		h := start(t, src, 100, 20, ops.Filter{Error: "one"})
		h.press("A", "r")
		batch := h.m.update(keyPress("y"))
		h.press(during...)
		require.Empty(t, h.m.selected)
		h.send(batch())
		require.Contains(t, h.screen(), "1 failed.")
		require.Empty(t, h.m.selected)
	}
}

func TestSingleFailureStaysSelected(t *testing.T) {
	src := &fakeSource{fail: map[int64]error{1: errors.New("conflict")}}
	src.add(1, discarded, "x")
	h := start(t, src, 100, 20, ops.Filter{})
	h.press("r", "y", "esc")
	require.Empty(t, h.m.selected)
	h.press("space", "r", "y")
	require.Equal(t, []int64{1}, h.selected())
}

func TestQuitSaysWhatWentWrong(t *testing.T) {
	quit := func(src *fakeSource, jobs int) error {
		src.add(jobs, discarded, "x")
		h := start(t, src, 100, 20, ops.Filter{})
		h.press("A", "r")
		batch := h.m.update(keyPress("y"))
		h.press("ctrl+c")
		h.send(batch())
		require.True(t, h.quit)
		return h.m.unfinished()
	}
	conflict := map[int64]error{7: errors.New("conflict")}
	require.EqualError(t, quit(&fakeSource{stopAt: 50}, 250),
		"stopped early. Requeued 50 of 250 jobs. connection [2Jlost")
	require.EqualError(t, quit(&fakeSource{fail: conflict}, 250),
		"stopped early. Requeued 99 of 250 jobs. 1 failed. Job 7: conflict")
	require.EqualError(t, quit(&fakeSource{fail: conflict}, 50),
		"Requeued 49 of 50 jobs. 1 failed. Job 7: conflict")
	require.NoError(t, quit(&fakeSource{}, 50))
}

func TestConfirmingOneJobShowsWhichItIs(t *testing.T) {
	src := &fakeSource{}
	src.add(2, discarded, "boom")
	h := start(t, src, 100, 20, ops.Filter{})
	for _, open := range [][]string{{"r"}, {"space", "r"}, {"enter", "r"}} {
		h.press(open...)
		require.Regexp(t, `│ sync +│`, h.screen())
		require.Regexp(t, `│ boom +│`, h.screen())
		h.press("esc")
	}
}
