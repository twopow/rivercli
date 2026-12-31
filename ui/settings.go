package ui

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
)

type Settings struct {
	// terminal, dark, light or mono; empty means terminal
	Theme string
	// zero means DefaultRefresh
	Refresh time.Duration
}

type SettingsStore interface {
	// zero Settings when nothing is saved yet
	Load(ctx context.Context) (Settings, error)
	// the UI waits for it on every change, so it should be quick
	Save(ctx context.Context, settings Settings) error
}

// path is a file of the UI's own; saving replaces all of it
func FileSettings(path string) SettingsStore { return fileSettings(path) }

type fileSettings string

const maxLinks = 40

type settingsJSON struct {
	Theme   string `json:"theme,omitempty"`
	Refresh string `json:"refresh,omitempty"`
}

func (path fileSettings) Load(context.Context) (Settings, error) {
	contents, err := os.ReadFile(string(path))
	if errors.Is(err, fs.ErrNotExist) {
		return Settings{}, nil
	}
	if err != nil {
		return Settings{}, err
	}
	var encoded settingsJSON
	if err := json.Unmarshal(contents, &encoded); err != nil {
		return Settings{}, fmt.Errorf("parse %s: %w", string(path), err)
	}
	settings := Settings{Theme: encoded.Theme}
	if encoded.Refresh != "" {
		if settings.Refresh, err = time.ParseDuration(encoded.Refresh); err != nil {
			return Settings{}, fmt.Errorf("parse %s: %w", string(path), err)
		}
	}
	return settings, nil
}

func (path fileSettings) Save(_ context.Context, settings Settings) (err error) {
	encoded := settingsJSON{Theme: settings.Theme}
	if settings.Refresh != 0 {
		encoded.Refresh = shortDuration(settings.Refresh)
	}
	contents, err := json.MarshalIndent(encoded, "", "  ")
	if err != nil {
		return err
	}

	target := string(path)
	// renaming over a link would replace it
	for range maxLinks {
		link, err := os.Readlink(target)
		if err != nil {
			break
		}
		if !filepath.IsAbs(link) {
			// not Join, which would take .. from the wrong side of a linked folder
			link = filepath.Dir(target) + string(filepath.Separator) + link
		}
		target = link
	}
	// renaming would also get past a read-only file
	if existing, err := os.OpenFile(target, os.O_WRONLY, 0); err == nil { //nolint:gosec // the host's own path
		_ = existing.Close()
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	dir := filepath.Dir(target)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	file, err := os.CreateTemp(dir, ".settings-*")
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			_ = os.Remove(file.Name())
		}
	}()
	_, err = file.Write(append(contents, '\n'))
	if err = errors.Join(err, file.Close()); err != nil {
		return err
	}
	return os.Rename(file.Name(), target)
}

func (m *model) loadSettings() {
	if m.store == nil {
		return
	}
	saved, err := m.store.Load(m.ctx)
	if err != nil {
		m.settingsTrouble("Can't read the settings, using the defaults: %v", err)
		return
	}
	var ignored []string
	if saved.Theme != "" && !slices.Contains(themeNames, saved.Theme) {
		ignored = append(ignored, "theme "+quote(saved.Theme))
		saved.Theme = ""
	}
	if saved.Refresh != 0 && saved.Refresh < MinRefresh {
		ignored = append(ignored, "refresh "+quote(shortDuration(saved.Refresh)))
		saved.Refresh = 0
	}
	if len(ignored) > 0 {
		m.settingsTrouble("Using the default instead of the saved %s.", strings.Join(ignored, " and "))
	}
	m.saved = saved
	m.setTheme(saved.Theme)
	// one that was asked for wins
	if m.refresh == 0 {
		m.refresh = saved.Refresh
	}
}

func (m *model) save() {
	if m.store == nil {
		return
	}
	if err := m.store.Save(m.ctx, m.saved); err != nil {
		m.settingsTrouble("Can't save the settings, so they last until you quit: %v", err)
		return
	}
	if m.status.text == m.trouble {
		m.status = status{}
	}
	m.trouble = ""
}

func (m *model) settingsTrouble(format string, args ...any) {
	m.say(toneBad, format, args...)
	m.trouble = m.status.text
}

func (m *model) setTheme(name string) {
	if name == "" {
		name = themeNames[0]
	}
	m.themeName = name
	if m.colorless {
		name = themeMono
	}
	m.theme = newTheme(name)
	m.dash.rows = m.dashboardRows()
	if m.detail != nil {
		m.detail.layout(m)
	}
}

var refreshChoices = []time.Duration{
	500 * time.Millisecond, time.Second, 2 * time.Second, 5 * time.Second,
	10 * time.Second, 30 * time.Second, time.Minute, 5 * time.Minute,
}

// the current one may come from a flag and not be among the choices
func nextRefresh(current time.Duration, by int) time.Duration {
	if by > 0 {
		for _, choice := range refreshChoices {
			if choice > current {
				return choice
			}
		}
		return current
	}
	for _, choice := range slices.Backward(refreshChoices) {
		if choice < current {
			return choice
		}
	}
	return current
}

type settingsPopup struct {
	scroller
	onRefresh bool
}

func (p *settingsPopup) press(m *model, msg tea.KeyPressMsg) tea.Cmd {
	switch msg.String() {
	case "esc", "q", "enter", "s":
		m.popup = nil
	case "up", "k", "down", "j", "tab", "shift+tab":
		p.onRefresh = !p.onRefresh
	case "left", "h":
		return p.change(m, -1)
	case "right", "l", "space":
		return p.change(m, 1)
	}
	return nil
}

func (p *settingsPopup) change(m *model, by int) tea.Cmd {
	if !p.onRefresh {
		i := slices.Index(themeNames, m.themeName) + by + len(themeNames)
		m.setTheme(themeNames[i%len(themeNames)])
		m.saved.Theme = m.themeName
		m.save()
		return nil
	}
	next := nextRefresh(m.refresh, by)
	if next == m.refresh {
		return nil
	}
	m.refresh, m.saved.Refresh = next, next
	m.save()
	return m.reschedule()
}

func (p *settingsPopup) view(m *model, _ int) popupView {
	t := m.theme
	view := popupView{
		title:  "Settings",
		footer: t.key.Render("↑↓") + " pick   " + t.key.Render("←→") + " change   " + t.key.Render("esc") + " close",
		follow: true,
	}
	row := func(name, value string, focused bool) {
		value = "< " + value + " >"
		mark := "  "
		if focused {
			view.focus = len(view.lines)
			mark, value = "> ", t.cursor.Render(value)
		}
		view.lines = append(view.lines, mark+pad(name, 9)+value)
	}
	row("Theme", m.themeName, !p.onRefresh)
	row("Refresh", shortDuration(m.refresh), p.onRefresh)

	hint := themeHints[m.themeName]
	switch {
	case p.onRefresh:
		hint = "The dashboard waits at least " + shortDuration(dashboardRefresh) + "."
	case m.colorless:
		hint = "Color is off here, so every theme looks the same."
	}
	view.lines = append(view.lines, "", t.dim.Render(hint))
	switch {
	case m.trouble != "":
		view.lines = append(view.lines, t.bad.Render(m.trouble))
	case m.store == nil:
		view.lines = append(view.lines, t.dim.Render("Changes last until you quit."))
	default:
		view.lines = append(view.lines, t.dim.Render("Changes are remembered."))
	}
	return view
}

func shortDuration(d time.Duration) string {
	s := d.String()
	if strings.HasSuffix(s, "m0s") {
		s = strings.TrimSuffix(s, "0s")
	}
	if strings.HasSuffix(s, "h0m") {
		s = strings.TrimSuffix(s, "0m")
	}
	return s
}
