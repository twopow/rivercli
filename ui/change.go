package ui

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/riverqueue/river/rivertype"

	"github.com/twopow/rivercli/ops"
)

// one transaction in ops, so progress shows after each
const changeBatch = 100

type change struct {
	verb, doing, done string
	outcome           func(rivertype.JobState) ops.Outcome
	apply             func(source, context.Context, []ops.JobRef) ([]ops.JobResult, error)
}

var (
	requeue = &change{
		verb: "Requeue", doing: "Requeueing", done: "Requeued",
		outcome: ops.RetryOutcome, apply: source.Retry,
	}
	cancellation = &change{
		verb: "Cancel", doing: "Cancelling", done: "Cancelled",
		outcome: ops.CancelOutcome, apply: source.Cancel,
	}
)

type confirmPopup struct {
	scroller
	change *change
	ids    []int64
	cancel context.CancelFunc
	ready  bool
	refs   []ops.JobRef
	err    error
}

type lookupMsg struct {
	confirm *confirmPopup
	refs    []ops.JobRef
	err     error
}

func (m *model) confirm(change *change) tea.Cmd {
	if m.running != nil {
		return nil
	}
	var ids []int64
	switch {
	case m.detail != nil:
		ids = []int64{m.detail.id}
	case m.match != nil:
		m.match.then = change
		return nil
	case len(m.selected) > 0:
		ids = slices.Collect(maps.Keys(m.selected))
	case m.list.current() != nil:
		ids = []int64{m.list.current().ID}
	default:
		return nil
	}
	ctx, cancel := context.WithTimeout(m.ctx, loadTimeout)
	popup := &confirmPopup{change: change, ids: ids, cancel: cancel}
	m.popup = popup
	return func() tea.Msg {
		defer cancel()
		refs, err := m.src.Lookup(ctx, ids)
		return lookupMsg{popup, refs, err}
	}
}

func (p *confirmPopup) found(msg lookupMsg) {
	p.ready, p.refs, p.err = msg.err == nil, msg.refs, msg.err
}

func (p *confirmPopup) affected() []ops.JobRef {
	return slices.DeleteFunc(slices.Clone(p.refs), func(ref ops.JobRef) bool {
		return p.change.outcome(ref.State) == ops.OutcomeSkipped
	})
}

func (p *confirmPopup) press(m *model, msg tea.KeyPressMsg) tea.Cmd {
	switch key := msg.String(); key {
	case "y", "Y":
		if refs := p.affected(); len(refs) > 0 {
			m.popup = nil
			return m.start(p.change, p.ids, refs)
		}
	case "n", "N", "q", "esc":
		p.cancel()
		m.popup = nil
	default:
		p.scroll(key)
	}
	return nil
}

func (p *confirmPopup) view(t theme, _ int) popupView {
	view := popupView{footer: t.key.Render("esc") + " close"}
	subject := count(len(p.ids), "job")
	if len(p.ids) == 1 {
		subject = fmt.Sprintf("job %d", p.ids[0])
	}
	switch {
	case p.err != nil:
		view.title = p.change.verb + " " + subject
		view.lines = []string{t.bad.Render("Can't check the jobs, so nothing changed."), clean(p.err.Error())}
		return view
	case !p.ready:
		view.title = p.change.verb + " " + subject
		view.lines = []string{"Checking their states…"}
		return view
	}

	affected := len(p.affected())
	if len(p.ids) > 1 && affected < len(p.ids) {
		subject = fmt.Sprintf("%s of %s", number(affected), count(len(p.ids), "job"))
	}
	if affected > 0 {
		view.title = p.change.verb + " " + subject + "?"
		view.footer = t.key.Render("y") + " " + strings.ToLower(p.change.verb) + "   " + t.key.Render("n") + " leave alone"
	} else {
		view.title = "Nothing to " + strings.ToLower(p.change.verb)
	}

	states := map[rivertype.JobState]int{}
	for _, ref := range p.refs {
		states[ref.State]++
	}
	order := slices.Sorted(maps.Keys(states))
	row := func(name string, n int, what string) string {
		return pad(name, 10) + fmt.Sprintf("%7s", number(n)) + "  " + what
	}
	for _, state := range order {
		line := row(string(state), states[state], p.change.effect(state))
		if p.change == requeue && state == rivertype.JobStateCompleted {
			line = t.warn.Render(line)
		}
		view.lines = append(view.lines, line)
	}
	if missing := len(p.ids) - len(p.refs); missing > 0 {
		view.lines = append(view.lines, row("not found", missing, "deleted"))
	}
	return view
}

func (c *change) effect(state rivertype.JobState) string {
	switch c.outcome(state) {
	case ops.OutcomeRetried:
		if state == rivertype.JobStateCompleted {
			return "will run again"
		}
		return "will run"
	case ops.OutcomeCancelled:
		return "will be cancelled"
	case ops.OutcomeCancelRequested:
		return "will be asked to stop"
	default:
		return "left alone"
	}
}

type running struct {
	change *change
	// everything asked for, even what the confirmation said to leave alone
	ids     []int64
	refs    []ops.JobRef
	tried   int
	results []ops.JobResult
	// no batch in flight, so results are complete
	stopped bool
}

type changeMsg struct {
	running *running
	results []ops.JobResult
	err     error
}

func (m *model) start(change *change, ids []int64, refs []ops.JobRef) tea.Cmd {
	slices.SortFunc(refs, func(a, b ops.JobRef) int { return cmp.Compare(a.ID, b.ID) })
	m.running = &running{change: change, ids: ids, refs: refs}
	m.status = status{}
	return m.nextBatch()
}

func (m *model) nextBatch() tea.Cmd {
	run := m.running
	batch := run.refs[run.tried:min(run.tried+changeBatch, len(run.refs))]
	return func() tea.Msg {
		results, err := run.change.apply(m.src, m.ctx, batch)
		return changeMsg{run, results, err}
	}
}

func (m *model) changed(msg changeMsg) tea.Cmd {
	run := msg.running
	run.results = append(run.results, msg.results...)
	run.tried = min(run.tried+changeBatch, len(run.refs))
	if msg.err == nil && run.tried < len(run.refs) && !m.quitting {
		return m.nextBatch()
	}
	if m.quitting && (msg.err != nil || run.tried < len(run.refs)) {
		run.stopped = true
		return tea.Quit
	}
	m.finish(run, msg.err)
	if m.quitting {
		return tea.Quit
	}
	return m.reload()
}

func (m *model) finish(run *running, err error) {
	m.running = nil
	m.last = newReport(run, err)

	for _, id := range run.ids {
		delete(m.selected, id)
	}
	if len(run.ids) > 1 {
		for _, id := range run.unchanged() {
			m.selected[id] = struct{}{}
		}
	}

	tone := toneGood
	if m.last.trouble {
		tone = toneBad
	}
	m.say(tone, "%s", m.last.summary)
	if m.last.trouble && m.popup == nil {
		m.popup = m.last.popup(m.theme)
	}
}

func (r *running) unchanged() []int64 {
	handled := map[int64]bool{}
	for _, result := range r.results {
		handled[result.ID] = result.Outcome != ops.OutcomeFailed
	}
	var ids []int64
	for _, ref := range r.refs {
		if !handled[ref.ID] {
			ids = append(ids, ref.ID)
		}
	}
	return ids
}

func (r *running) changedCount() int {
	n := 0
	for _, result := range r.results {
		switch result.Outcome {
		case ops.OutcomeRetried, ops.OutcomeCancelled, ops.OutcomeCancelRequested:
			n++
		}
	}
	return n
}

func (r *running) progress() string {
	return fmt.Sprintf("%s %s of %s… ctrl+c stops and quits", r.change.doing, number(r.tried), count(len(r.refs), "job"))
}

func (m *model) unfinished() error {
	if run := m.running; run != nil {
		known := "at least "
		if run.stopped {
			known = ""
		}
		return fmt.Errorf("stopped early: %s %s%s of %s", strings.ToLower(run.change.done),
			known, number(run.changedCount()), count(len(run.refs), "job"))
	}
	if m.quitting && m.last != nil && m.last.trouble {
		return errors.New(m.last.summary)
	}
	return nil
}

type report struct {
	title, summary string
	trouble        bool
	err            error
	groups         []string
	failures       []string
}

const maxFailures = 200

func newReport(run *running, err error) *report {
	type group struct {
		state   rivertype.JobState
		outcome ops.Outcome
	}
	groups := map[group]int{}
	outcomes := map[ops.Outcome]int{}
	r := &report{title: "Last " + strings.ToLower(run.change.verb), err: err}
	for _, result := range run.results {
		groups[group{result.State, result.Outcome}]++
		outcomes[result.Outcome]++
		if result.Outcome == ops.OutcomeFailed && len(r.failures) < maxFailures {
			r.failures = append(r.failures, fmt.Sprintf("Job %d: %s", result.ID, clean(result.Err.Error())))
		}
	}
	for _, g := range slices.SortedFunc(maps.Keys(groups), func(a, b group) int {
		return cmp.Or(cmp.Compare(a.state, b.state), cmp.Compare(a.outcome, b.outcome))
	}) {
		r.groups = append(r.groups, fmt.Sprintf("%s%7s  %s", pad(string(g.state), 10), number(groups[g]), outcomeNames[g.outcome]))
	}
	if hidden := outcomes[ops.OutcomeFailed] - len(r.failures); hidden > 0 {
		r.failures = append(r.failures, fmt.Sprintf("and %s more", number(hidden)))
	}

	changed := outcomes[ops.OutcomeRetried] + outcomes[ops.OutcomeCancelled]
	total := count(len(run.refs), "job")
	switch {
	case len(run.refs) == 1 && changed == 1:
		r.summary = fmt.Sprintf("%s job %d.", run.change.done, run.refs[0].ID)
	case changed == len(run.refs):
		r.summary = fmt.Sprintf("%s %s.", run.change.done, total)
	default:
		r.summary = fmt.Sprintf("%s %s of %s.", run.change.done, number(changed), total)
	}
	for _, part := range []struct {
		outcome ops.Outcome
		format  string
	}{
		{ops.OutcomeFailed, " %s failed."},
		{ops.OutcomeNotFound, " %s not found."},
		{ops.OutcomeCancelRequested, " %s running, asked to stop."},
		{ops.OutcomeStateChanged, " %s changed state meanwhile, left alone."},
		{ops.OutcomeSkipped, " %s skipped."},
	} {
		if n := outcomes[part.outcome]; n > 0 {
			r.summary += fmt.Sprintf(part.format, number(n))
		}
	}
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			err = errors.New("no answer in time")
		}
		r.summary = "Stopped early. " + r.summary + " " + clean(err.Error())
	}
	r.trouble = err != nil || outcomes[ops.OutcomeFailed]+outcomes[ops.OutcomeNotFound] > 0
	return r
}

var outcomeNames = map[ops.Outcome]string{
	ops.OutcomeRetried:         "requeued",
	ops.OutcomeCancelled:       "cancelled",
	ops.OutcomeCancelRequested: "asked to stop",
	ops.OutcomeSkipped:         "skipped",
	ops.OutcomeStateChanged:    "changed state meanwhile, left alone",
	ops.OutcomeNotFound:        "not found",
	ops.OutcomeFailed:          "failed, still selected",
}

func (r *report) popup(t theme) popup {
	lines := []string{}
	if r.err != nil {
		lines = append(lines, t.bad.Render("Stopped early. What's listed here is done, the rest isn't."), clean(r.err.Error()), "")
	}
	if len(r.groups) == 0 {
		lines = append(lines, "No jobs changed.")
	}
	lines = append(lines, r.groups...)
	if len(r.failures) > 0 {
		lines = append(append(lines, ""), r.failures...)
	}
	return &textPopup{title: r.title, lines: lines}
}
