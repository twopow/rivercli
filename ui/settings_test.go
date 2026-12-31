package ui

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/stretchr/testify/require"

	"github.com/twopow/rivercli/ops"
)

type fakeStore struct {
	saved Settings
	err   error
	saves int
}

func (s *fakeStore) Load(context.Context) (Settings, error) { return s.saved, s.err }

func (s *fakeStore) Save(_ context.Context, settings Settings) error {
	s.saves++
	if s.err == nil {
		s.saved = settings
	}
	return s.err
}

func startWith(t *testing.T, options Options) *harness {
	t.Helper()
	src := &fakeSource{overview: exampleOverview()}
	src.add(5, discarded, "x")
	return open(t, newModel(t.Context(), src, options), 100, 30)
}

func TestSettingsAreAppliedAndRemembered(t *testing.T) {
	store := FileSettings(filepath.Join(t.TempDir(), "new", "settings.json"))
	h := startWith(t, Options{Settings: store})
	require.Empty(t, h.m.status.text, "nothing saved yet is normal")
	var waits []time.Duration
	h.m.after = func(d time.Duration, _ tea.Msg) tea.Cmd {
		waits = append(waits, d)
		return nil
	}
	before := h.m.render()
	h.press("tab", "s", "right", "down", "right")
	require.Contains(t, h.screen(), "< dark >")
	require.Contains(t, h.screen(), "< 5s >")
	require.Contains(t, h.screen(), "Changes are remembered.")
	require.Equal(t, 5*time.Second, waits[len(waits)-1])
	h.press("esc", "tab")
	require.NotEqual(t, before, h.m.render())
	require.NotContains(t, h.screen(), "Settings")

	h = startWith(t, Options{Settings: store})
	require.Equal(t, themeDark, h.m.themeName)
	require.Equal(t, 5*time.Second, h.m.refresh)

	h = startWith(t, Options{Settings: store, Refresh: 750 * time.Millisecond})
	require.Equal(t, 750*time.Millisecond, h.m.refresh)
	h.press("s", "right")
	saved, err := store.Load(t.Context())
	require.NoError(t, err)
	require.Equal(t, Settings{themeLight, 5 * time.Second}, saved, "a flag isn't saved")
	h.press("down", "left")
	saved, err = store.Load(t.Context())
	require.NoError(t, err)
	require.Equal(t, 500*time.Millisecond, saved.Refresh)
}

func TestThemesApplyEverywhere(t *testing.T) {
	h := startWith(t, Options{})
	h.press("tab", "enter")
	seen := map[string]bool{}
	for range themeNames {
		h.press("s", "right", "esc")
		require.False(t, seen[h.m.render()], "%s redraws an open job", h.m.themeName)
		seen[h.m.render()] = true
	}
	h.press("s")
	require.Contains(t, h.screen(), "Changes last until you quit.")
	h.press("left")
	require.Equal(t, themeMono, h.m.themeName)
	require.NotRegexp(t, `\x1b\[[0-9;]*[34]\d[;m]`, h.m.render())
	h.press("esc", "?")
	require.NotRegexp(t, `\x1b\[[0-9;]*[34]\d[;m]`, h.m.render())

	h = startWith(t, Options{NoColor: true})
	before := h.m.render()
	h.press("s", "right")
	require.Contains(t, h.screen(), "Color is off here")
	h.press("esc")
	require.Equal(t, before, h.m.render(), "the cursor stays visible without color")
}

func TestRateChangeReplacesTheTick(t *testing.T) {
	h := startWith(t, Options{Filter: ops.Filter{Error: "x"}})
	old := tickMsg{h.m.load.seq}
	h.press("s", "down", "right")
	require.Nil(t, h.m.update(old))
	require.NotNil(t, h.m.update(tickMsg{h.m.load.seq}))

	h.press("right")
	require.True(t, h.m.load.busy, "a load in flight still counts")
	for range 2 * len(refreshChoices) {
		h.press("right")
	}
	require.Contains(t, h.screen(), "< 5m >")
	for range 2 * len(refreshChoices) {
		h.press("left")
	}
	require.Contains(t, h.screen(), "< 500ms >")
}

func TestSettingsTrouble(t *testing.T) {
	store := &fakeStore{err: errors.New("disk \x1b[2Jfull")}
	h := startWith(t, Options{Settings: store})
	require.Contains(t, h.screen(), "Can't read the settings, using the defaults: disk [2Jfull")
	h.press("s", "right")
	require.Equal(t, themeDark, h.m.themeName)
	require.Contains(t, h.screen(), "Can't save the settings, so they last until you quit")
	h.press("esc")
	require.Contains(t, h.screen(), "Can't save the settings")
	store.err = nil
	h.press("s", "right", "esc")
	require.NotContains(t, h.screen(), "Can't save")
	require.Equal(t, themeLight, store.saved.Theme)

	h = startWith(t, Options{Settings: &fakeStore{saved: Settings{"neon", time.Millisecond}}})
	require.Contains(t, h.screen(), "Using the default instead of the saved theme “neon” and refresh “1ms”.")
	require.Equal(t, DefaultRefresh, h.m.refresh)
}

func TestFileSettings(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "settings.json")
	store := FileSettings(path)
	for _, contents := range []string{"", "{", "[]", `{"refresh": 5}`, `{"refresh": "soon"}`} {
		require.NoError(t, os.WriteFile(path, []byte(contents), 0o600))
		_, err := store.Load(t.Context())
		require.ErrorContains(t, err, path, contents)
	}
	want := Settings{themeDark, time.Minute}
	require.NoError(t, store.Save(t.Context(), want))
	contents, err := os.ReadFile(path) //nolint:gosec
	require.NoError(t, err)
	require.JSONEq(t, `{"theme": "dark", "refresh": "1m"}`, string(contents))

	link := filepath.Join(t.TempDir(), "link.json")
	require.NoError(t, os.Symlink(path, link))
	want.Refresh = time.Second
	require.NoError(t, FileSettings(link).Save(t.Context(), want))
	got, err := store.Load(t.Context())
	require.NoError(t, err)
	require.Equal(t, want, got)

	dangling := filepath.Join(t.TempDir(), "dangling.json")
	require.NoError(t, os.Symlink(filepath.Join("later", "settings.json"), dangling))
	require.NoError(t, FileSettings(dangling).Save(t.Context(), want))
	require.FileExists(t, filepath.Join(filepath.Dir(dangling), "later", "settings.json"))
	resolved, err := os.Readlink(dangling)
	require.NoError(t, err)
	require.NotEmpty(t, resolved)

	require.NoError(t, os.Chmod(path, 0o400))
	if os.Geteuid() != 0 {
		require.Error(t, store.Save(t.Context(), Settings{}))
	}
	require.Error(t, FileSettings(dir).Save(t.Context(), want))
	require.Error(t, FileSettings(filepath.Join(path, "under")).Save(t.Context(), want))
	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	require.Len(t, entries, 1, "nothing left behind")
	for duration, short := range map[time.Duration]string{
		time.Hour: "1h", 90 * time.Second: "1m30s", 10 * time.Minute: "10m", 250 * time.Millisecond: "250ms",
	} {
		require.Equal(t, short, shortDuration(duration))
	}
}
