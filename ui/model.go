package ui

import (
	"cmp"
	"context"
	"errors"
	"fmt"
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
}

type model struct {
	ctx     context.Context
	src     source
	command string
	now     func() time.Time
	after   func(time.Duration, tea.Msg) tea.Cmd

	theme         theme
	refresh       time.Duration
	width, height int

	filter ops.Filter
	list   jobList
	detail *jobDetail
	popup  popup

	selected map[int64]struct{}
	match    *matching

	load    loading
	status  status
	running *running
	last    *report
	// quit once the running change stops
	quitting bool
}

type loading struct {
	seq    int
	busy   bool
	again  bool
	cancel context.CancelFunc
	err    error
	at     time.Time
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
	return &model{
		ctx:     ctx,
		src:     src,
		command: cmp.Or(options.Command, "rivercli"),
		now:     time.Now,
		after: func(d time.Duration, msg tea.Msg) tea.Cmd {
			return tea.Tick(d, func(time.Time) tea.Msg { return msg })
		},
		theme:    defaultTheme(),
		refresh:  cmp.Or(options.Refresh, DefaultRefresh),
		filter:   options.Filter,
		selected: map[int64]struct{}{},
	}
}

type (
	tickMsg struct{ seq int }
	pageMsg struct {
		seq  int
		page *ops.Page
		err  error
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
		if msg.err == nil && m.list.show(msg.page) {
			return m.reload()
		}
		return next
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
	if m.running != nil {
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
	if m.detail != nil {
		m.detail.layout(m)
	}
	grew := m.list.resize(m.bodyHeight() - 1)
	if m.load.seq > 0 && !grew {
		return nil
	}
	return m.reloadSoon()
}

// drops any load still in flight, so there's one at a time and the newest wins
func (m *model) reload() tea.Cmd {
	if m.load.cancel != nil {
		m.load.cancel()
	}
	ctx, cancel := context.WithTimeout(m.ctx, loadTimeout)
	m.load.seq++
	m.load.busy, m.load.again, m.load.cancel = true, false, cancel
	seq := m.load.seq
	if m.detail != nil {
		id := m.detail.id
		return func() tea.Msg {
			defer cancel()
			job, err := m.src.Get(ctx, id)
			return jobMsg{seq, job, err}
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
	m.load.err = err
	if errors.Is(err, context.DeadlineExceeded) {
		m.load.err = fmt.Errorf("no answer within %s", loadTimeout)
	}
	if err == nil {
		m.load.at = m.now()
	}
	if m.load.again {
		return m.reload()
	}
	return m.after(m.refresh, tickMsg{m.load.seq})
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
	m.detail = nil
	return m.reload()
}
