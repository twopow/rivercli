package ui

import (
	"context"
	"errors"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/stretchr/testify/require"

	"github.com/twopow/rivercli/ops"
)

func TestOnlyTheLatestMatchSelects(t *testing.T) {
	src := &fakeSource{}
	src.add(5, discarded, "one")
	src.add(3, discarded, "two")
	h := start(t, src, 100, 20, ops.Filter{})
	old := h.m.update(keyPress("A"))
	h.press("/", "t", "w", "o", "enter")
	next := h.m.update(keyPress("A"))
	h.send(old())
	require.Empty(t, h.m.selected)
	h.send(next())
	require.Len(t, h.m.selected, 3)
}

func TestSelectingWaitsForTheMatch(t *testing.T) {
	src := &fakeSource{}
	src.add(5, discarded, "one")
	h := start(t, src, 100, 20, ops.Filter{})
	match := h.m.update(keyPress("A"))
	h.press("space", "a", "A")
	require.Empty(t, h.m.selected)
	h.send(match())
	require.Len(t, h.m.selected, 5)

	match = h.m.update(keyPress("A"))
	h.press("u")
	h.send(match())
	require.Empty(t, h.m.selected)
}

func TestConfirmationNeverOpensOverSomethingElse(t *testing.T) {
	for _, open := range []string{"/", "enter"} {
		src := &fakeSource{}
		src.add(5, discarded, "one")
		h := start(t, src, 100, 30, ops.Filter{})
		match := h.m.update(keyPress("A"))
		h.press("r", open)
		popup, detail := h.m.popup, h.m.detail
		h.send(match())
		require.Same(t, detail, h.m.detail)
		require.Equal(t, popup, h.m.popup)
		h.press("y")
		require.Empty(t, src.changed)
	}
}

func TestLateJobDoesntReplaceTheOpenOne(t *testing.T) {
	src := &fakeSource{}
	src.add(5, discarded, "one")
	h := start(t, src, 100, 40, ops.Filter{})
	slow := h.m.update(keyPress("enter"))
	h.press("esc", "down", "enter")
	h.send(slow())
	require.EqualValues(t, 4, h.m.detail.id)
	require.EqualValues(t, 4, h.m.detail.job.ID)
}

func TestOneChangeAtATime(t *testing.T) {
	src := &fakeSource{overview: exampleOverview(), fail: map[int64]error{3: errors.New("conflict")}}
	src.add(5, discarded, "one")
	h := start(t, src, 100, 40, ops.Filter{})
	h.press("a", "r")
	batch := h.m.update(keyPress("y"))
	h.press("r", "c", "y")
	require.Nil(t, h.m.popup)
	h.press("/")
	form := h.m.popup
	h.send(batch())
	require.Len(t, src.changed, 5)
	require.Contains(t, h.m.status.text, "1 failed.")
	require.Same(t, form, h.m.popup, "the failure waits in the status")
	h.press("esc", "tab")

	h.moveTo("queue default")
	h.press("p")
	pause := h.m.update(keyPress("y"))
	h.press("p", "y")
	require.Empty(t, src.switched)
	h.send(pause())
	require.Equal(t, []string{"pause default"}, src.switched)
}

func TestSwitchingAQueueNeedsTheWholePopupSeen(t *testing.T) {
	src := &fakeSource{overview: exampleOverview()}
	src.overview.Queues[0].Name = strings.Repeat("long queue name ", 40)
	h := startHome(t, src, 40, 10)
	h.moveTo("queue " + src.overview.Queues[0].Name)
	h.press("p")
	require.NotNil(t, h.m.popup)
	require.NotContains(t, h.screen(), "y pause")
	h.press("y")
	require.NotNil(t, h.m.popup)
	require.Empty(t, src.switched)
	h.press("pgdown", "pgdown")
	h.send(tea.WindowSizeMsg{Width: 80, Height: 10})
	require.NotContains(t, h.screen(), "y pause", "wider lines hold more than was seen")
	h.press("home")
	for range 100 {
		h.press("pgdown")
	}
	require.Contains(t, h.screen(), "y pause")
	h.press("y")
	require.Len(t, src.switched, 1)
}

type contexts struct {
	*fakeSource
	seen []error
}

func (s *contexts) List(ctx context.Context, params ops.ListParams) (*ops.Page, error) {
	s.seen = append(s.seen, ctx.Err())
	return s.fakeSource.List(ctx, params)
}

func (s *contexts) Lookup(ctx context.Context, ids []int64) ([]ops.JobRef, error) {
	s.seen = append(s.seen, ctx.Err())
	return s.fakeSource.Lookup(ctx, ids)
}

func TestLeavingCancelsTheQuery(t *testing.T) {
	for _, keys := range [][2]string{{"ctrl+r", "ctrl+r"}, {"ctrl+r", "tab"}, {"r", "esc"}} {
		src := &contexts{fakeSource: &fakeSource{}}
		src.add(5, discarded, "one")
		h := start(t, src, 100, 20, ops.Filter{})
		src.seen = nil
		query := h.m.update(keyPress(keys[0]))
		h.m.update(keyPress(keys[1]))
		query()
		require.Equal(t, []error{context.Canceled}, src.seen, keys)
	}
}

func TestPastingNeedsTheFormInSight(t *testing.T) {
	h := start(t, &fakeSource{}, 100, 20, ops.Filter{Kinds: []string{"a"}})
	h.press("/", "ctrl+u")
	h.send(tea.WindowSizeMsg{Width: 20, Height: 5})
	h.send(tea.PasteMsg{Content: "unseen"})
	h.send(tea.WindowSizeMsg{Width: 100, Height: 20})
	h.send(tea.PasteMsg{Content: "seen"})
	h.press("enter")
	require.Equal(t, "seen", h.m.filter.Error)
}
