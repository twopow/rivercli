package ui

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/riverqueue/river/rivertype"

	"github.com/twopow/rivercli/ops"
)

const (
	loadTimeout = time.Minute
	minWidth    = 40
	minHeight   = 9
)

type source interface {
	List(ctx context.Context, params ops.ListParams) (*ops.Page, error)
	Get(ctx context.Context, id int64) (*rivertype.JobRow, error)
	Match(ctx context.Context, filter ops.Filter) ([]ops.JobRef, error)
	Lookup(ctx context.Context, ids []int64) ([]ops.JobRef, error)
	Retry(ctx context.Context, refs []ops.JobRef) ([]ops.JobResult, error)
	Cancel(ctx context.Context, refs []ops.JobRef) ([]ops.JobResult, error)
	Overview(ctx context.Context, params ops.OverviewParams) (*ops.Overview, error)
	PauseQueue(ctx context.Context, name string) error
	ResumeQueue(ctx context.Context, name string) error
}

type model struct {
	ctx     context.Context
	src     source
	name    string
	command []string
	now     func() time.Time
	after   func(time.Duration, tea.Msg) tea.Cmd

	theme     theme
	themeName string
	colorless bool
	refresh   time.Duration
	store     SettingsStore
	saved     Settings
	// what went wrong with the settings, until a save works
	trouble string

	width, height int

	// the dashboard is under any open job, instead of the list
	home   bool
	dash   dashboard
	filter ops.Filter
	list   jobList
	detail *jobDetail
	popup  popup

	// the state each job had when it was selected
	selected map[int64]rivertype.JobState
	match    *matching

	load    loading
	status  status
	running *running
	// the queue being paused or resumed
	switching *switching
	last      *report
	// quit once the running change stops
	quitting bool
}

type loading struct {
	seq    int
	busy   bool
	again  bool
	cancel context.CancelFunc
	err    error
	began  time.Time
	took   time.Duration
}

type status struct {
	text string
	tone tone
}

type tone int

const (
	toneInfo tone = iota
	toneGood
	toneBad
)

func newModel(ctx context.Context, src source, options Options) *model {
	if len(options.Command) == 0 {
		options.Command = []string{"rivercli"}
	}
	m := &model{
		ctx:     ctx,
		src:     src,
		name:    clean(filepath.Base(options.Command[0])),
		command: shellQuoted(options.Command),
		now:     time.Now,
		after: func(d time.Duration, msg tea.Msg) tea.Cmd {
			return tea.Tick(d, func(time.Time) tea.Msg { return msg })
		},
		colorless: options.NoColor,
		refresh:   options.Refresh,
		store:     options.Settings,
		home:      isEmpty(options.Filter),
		filter:    options.Filter,
		selected:  map[int64]rivertype.JobState{},
	}
	m.setTheme("")
	m.loadSettings()
	m.refresh = cmp.Or(m.refresh, DefaultRefresh)
	return m
}

type (
	tickMsg struct{ seq int }
	pageMsg struct {
		seq  int
		page *ops.Page
		err  error
	}
	overviewMsg struct {
		seq      int
		overview *ops.Overview
		err      error
	}
	jobMsg struct {
		seq int
		job *rivertype.JobRow
		err error
	}
)

func (m *model) Init() tea.Cmd { return nil }

func (m *model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	return m, m.update(msg)
}

func (m *model) update(msg tea.Msg) tea.Cmd {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		return m.resize(msg.Width, msg.Height)
	case tea.KeyPressMsg:
		return m.press(msg)
	case tea.PasteMsg:
		if form, ok := m.popup.(*searchForm); ok && !m.tooSmall() {
			form.paste(msg.Content)
		}
	case tickMsg:
		if msg.seq == m.load.seq && !m.load.busy {
			return m.reload()
		}
	case pageMsg:
		if msg.seq != m.load.seq {
			return nil
		}
		next := m.loaded(msg.err)
		if msg.err == nil {
			m.list.at = m.now()
			if m.list.show(msg.page) {
				return m.reload()
			}
		}
		return next
	case overviewMsg:
		if msg.seq != m.load.seq {
			return nil
		}
		m.dash.stale = msg.err != nil
		if msg.err == nil {
			m.dash.overview, m.dash.at = msg.overview, m.now()
			m.dash.took = m.dash.at.Sub(m.load.began)
			m.dash.rows = m.dashboardRows()
		}
		return m.loaded(msg.err)
	case queueMsg:
		return m.queueSwitched(msg)
	case jobMsg:
		if msg.seq != m.load.seq {
			return nil
		}
		gone := errors.Is(msg.err, ops.ErrNotFound)
		if gone {
			msg.err = nil
		}
		next := m.loaded(msg.err)
		if msg.err == nil {
			m.detail.show(msg.job, gone)
			m.detail.at = m.now()
			if !m.tooSmall() {
				m.detail.layout(m)
			}
		}
		return next
	case matchMsg:
		return m.matched(msg)
	case lookupMsg:
		msg.confirm.found(msg)
	case changeMsg:
		return m.changed(msg)
	}
	return nil
}

func (m *model) press(msg tea.KeyPressMsg) tea.Cmd {
	key := msg.String()
	if key == "ctrl+c" {
		if m.running == nil || m.quitting {
			return tea.Quit
		}
		m.quitting = true
		return nil
	}
	switch {
	case m.quitting:
		return nil
	case m.tooSmall():
		if key == "q" {
			return m.quit()
		}
		return nil
	case m.popup != nil:
		return m.popup.press(m, msg)
	}
	if cmd, ok := m.pressAnywhere(key); ok {
		return cmd
	}
	if m.detail != nil {
		return m.pressDetail(key)
	}
	if m.home {
		return m.pressDashboard(key)
	}
	return m.pressList(key)
}

func (m *model) pressAnywhere(key string) (tea.Cmd, bool) {
	switch key {
	case "q":
		return m.quit(), true
	case "?":
		m.popup = &textPopup{title: "Keys", lines: helpLines(m.theme)}
	case "e":
		m.popup = newCommandPopup(m)
	case "m":
		if m.last == nil {
			m.say(toneInfo, "No requeue or cancel to show yet.")
		} else {
			m.popup = m.last.popup(m.theme)
		}
	case "s":
		m.popup = &settingsPopup{}
	case "ctrl+r":
		return m.reload(), true
	case "r":
		return m.confirm(requeue), true
	case "c":
		return m.confirm(cancellation), true
	default:
		return nil, false
	}
	return nil, true
}

func (m *model) quit() tea.Cmd {
	if m.running != nil || m.switching != nil {
		return nil
	}
	return tea.Quit
}

func (m *model) say(tone tone, format string, args ...any) {
	m.status = status{clean(fmt.Sprintf(format, args...)), tone}
}

func (m *model) tooSmall() bool { return m.width < minWidth || m.height < minHeight }

func (m *model) resize(width, height int) tea.Cmd {
	m.width, m.height = width, height
	if m.tooSmall() {
		return nil
	}
	m.dash.rows = m.dashboardRows()
	if m.detail != nil {
		m.detail.layout(m)
	}
	grew := m.list.resize(m.bodyHeight() - 1)
	if m.load.seq > 0 && (!grew || m.onDashboard()) {
		return nil
	}
	return m.reloadSoon()
}

// there's one load at a time, and only the newest one's answer counts
func (m *model) drop() {
	if m.load.cancel != nil {
		m.load.cancel()
	}
	m.load.seq++
	m.load.busy, m.load.again = false, false
}

func (m *model) reload() tea.Cmd {
	m.drop()
	ctx, cancel := context.WithTimeout(m.ctx, loadTimeout)
	m.load.busy, m.load.cancel = true, cancel
	m.load.began = m.now()
	seq := m.load.seq
	if m.detail != nil {
		id := m.detail.id
		return func() tea.Msg {
			defer cancel()
			job, err := m.src.Get(ctx, id)
			return jobMsg{seq, job, err}
		}
	}
	if m.home {
		return func() tea.Msg {
			defer cancel()
			overview, err := m.src.Overview(ctx, ops.OverviewParams{})
			return overviewMsg{seq, overview, err}
		}
	}
	params := ops.ListParams{Filter: m.filter, Before: m.list.before(), Limit: min(m.list.rows+1, ops.MaxPageSize)}
	return func() tea.Msg {
		defer cancel()
		page, err := m.src.List(ctx, params)
		return pageMsg{seq, page, err}
	}
}

func (m *model) reloadSoon() tea.Cmd {
	if m.load.busy {
		m.load.again = true
		return nil
	}
	return m.reload()
}

func (m *model) loaded(err error) tea.Cmd {
	m.load.busy = false
	m.load.took = m.now().Sub(m.load.began)
	m.load.err = err
	if errors.Is(err, context.DeadlineExceeded) {
		m.load.err = fmt.Errorf("no answer within %s", loadTimeout)
	}
	if m.load.again {
		return m.reload()
	}
	return m.after(m.wait(), tickMsg{m.load.seq})
}

// a load in flight picks up the new wait when it's done
func (m *model) reschedule() tea.Cmd {
	if m.load.busy {
		return nil
	}
	m.load.seq++
	return m.after(m.wait(), tickMsg{m.load.seq})
}

func (m *model) search(filter ops.Filter) tea.Cmd {
	m.stopMatching()
	if n := len(m.selected); n > 0 {
		clear(m.selected)
		m.say(toneInfo, "Unselected %s, since the search changed.", count(n, "job"))
	} else {
		m.status = status{}
	}
	m.filter = filter
	m.list.reset()
	m.detail, m.home = nil, false
	return m.reload()
}
