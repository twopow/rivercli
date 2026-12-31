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
	"github.com/charmbracelet/x/ansi"
	"github.com/riverqueue/river/rivertype"

	"github.com/twopow/rivercli/internal/jobtext"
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
	// the state each job had when it was picked, empty when it wasn't on screen
	picked map[int64]rivertype.JobState
	// what's known of a job confirmed on its own
	job    *rivertype.JobRow
	cancel context.CancelFunc
	ready  bool
	// the states now
	refs []ops.JobRef
	err  error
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
	var picked map[int64]rivertype.JobState
	switch {
	case m.onDashboard():
		m.say(toneInfo, "%s works on jobs. Press enter to open some, or tab.", change.verb)
		return nil
	case m.detail != nil:
		picked = map[int64]rivertype.JobState{m.detail.id: ""}
		if job := m.detail.job; job != nil {
			picked[job.ID] = job.State
		}
	case m.match != nil:
		m.match.then = change
		return nil
	case len(m.selected) > 0:
		picked = maps.Clone(m.selected)
	case m.list.current() != nil:
		job := m.list.current()
		picked = map[int64]rivertype.JobState{job.ID: job.State}
	default:
		return nil
	}
	ctx, cancel := context.WithTimeout(m.ctx, loadTimeout)
	ids := slices.Collect(maps.Keys(picked))
	popup := &confirmPopup{change: change, picked: picked, cancel: cancel}
	if len(ids) == 1 {
		popup.job = m.known(ids[0])
	}
	m.popup = popup
	return func() tea.Msg {
		defer cancel()
		refs, err := m.src.Lookup(ctx, ids)
		return lookupMsg{popup, refs, err}
	}
}

func (m *model) known(id int64) *rivertype.JobRow {
	if m.detail != nil {
		return m.detail.job
	}
	for _, job := range m.list.jobs {
		if job.ID == id {
			return job
		}
	}
	return nil
}

func (p *confirmPopup) found(msg lookupMsg) {
	p.ready, p.refs, p.err = msg.err == nil, msg.refs, msg.err
	p.scroller = scroller{}
}

func (p *confirmPopup) affected() []ops.JobRef {
	return slices.DeleteFunc(slices.Clone(p.refs), func(ref ops.JobRef) bool {
		return p.change.outcome(ref.State) == ops.OutcomeSkipped || p.settled(ref)
	})
}

// done or cancelled since it was picked, so requeueing it isn't what was asked
func (p *confirmPopup) settled(ref ops.JobRef) bool {
	return p.change == requeue && ref.State != p.picked[ref.ID] &&
		(ref.State == rivertype.JobStateCompleted || ref.State == rivertype.JobStateCancelled)
}

func (p *confirmPopup) press(m *model, msg tea.KeyPressMsg) tea.Cmd {
	switch key := msg.String(); key {
	case "y", "Y":
		if refs := p.affected(); len(refs) > 0 && p.ended {
			m.popup = nil
			return m.start(p.change, p.picked, refs)
		}
	case "n", "N", "q", "esc":
		p.cancel()
		m.popup = nil
	default:
		p.scroll(key)
	}
	return nil
}

func (p *confirmPopup) view(m *model, width int) popupView {
	t := m.theme
	view := popupView{footer: t.key.Render("esc") + " close"}
	if p.job != nil {
		view.lines = append(view.lines, ansi.Truncate(clean(p.job.Kind), width, "…"))
		if message := cleanStart(jobtext.LatestError(p.job), width); message != "" {
			view.lines = append(view.lines, ansi.Truncate(message, width, "…"))
		}
	}
	subject := count(len(p.picked), "job")
	if len(p.picked) == 1 {
		for id := range p.picked {
			subject = fmt.Sprintf("job %d", id)
		}
	}
	switch {
	case p.err != nil:
		view.title = p.change.verb + " " + subject
		view.lines = append(view.lines, t.bad.Render("Can't check the jobs, so nothing changed."), clean(p.err.Error()))
		return view
	case !p.ready:
		view.title = p.change.verb + " " + subject
		view.lines = append(view.lines, "Checking…")
		return view
	}

	affected := len(p.affected())
	if len(p.picked) > 1 && affected < len(p.picked) {
		subject = fmt.Sprintf("%s of %s", number(affected), count(len(p.picked), "job"))
	}
	if affected > 0 {
		view.title = p.change.verb + " " + subject + "?"
		view.answer = t.key.Render("y") + " " + strings.ToLower(p.change.verb)
		view.footer = t.key.Render("n") + " leave alone"
	} else {
		view.title = "Nothing to " + strings.ToLower(p.change.verb)
	}

	states, settled := map[rivertype.JobState]int{}, map[rivertype.JobState]int{}
	for _, ref := range p.refs {
		if p.settled(ref) {
			settled[ref.State]++
		} else {
			states[ref.State]++
		}
	}
	row := func(name string, n int, what string) string {
		return pad(name, 10) + fmt.Sprintf("%7s", number(n)) + "  " + what
	}
	for _, state := range slices.Sorted(maps.Keys(states)) {
		line := row(string(state), states[state], p.change.effect(state))
		if p.change == requeue && state == rivertype.JobStateCompleted {
			line = t.warn.Render(line)
		}
		view.lines = append(view.lines, line)
	}
	for _, state := range slices.Sorted(maps.Keys(settled)) {
		view.lines = append(view.lines, row(string(state), settled[state], "since selected, left alone"))
	}
	if missing := len(p.picked) - len(p.refs); missing > 0 {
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
	change  *change
	refs    []ops.JobRef
	tried   int
	results []ops.JobResult
	// no batch in flight, so results are complete
	stopped bool
	err     error
}

type changeMsg struct {
	running *running
	results []ops.JobResult
	err     error
}

func (m *model) start(change *change, picked map[int64]rivertype.JobState, refs []ops.JobRef) tea.Cmd {
	slices.SortFunc(refs, func(a, b ops.JobRef) int { return cmp.Compare(a.ID, b.ID) })
	m.running = &running{change: change, refs: refs}
	// refs lacks what the confirmation said to leave alone
	affected := map[int64]bool{}
	for _, ref := range refs {
		affected[ref.ID] = true
	}
	for id := range picked {
		if !affected[id] {
			delete(m.selected, id)
		}
	}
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
	m.dash.stale = true
	run.results = append(run.results, msg.results...)
	run.tried = min(run.tried+changeBatch, len(run.refs))
	if msg.err == nil && run.tried < len(run.refs) && !m.quitting {
		return m.nextBatch()
	}
	if m.quitting && (msg.err != nil || run.tried < len(run.refs)) {
		run.stopped, run.err = true, msg.err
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

	for _, result := range run.results {
		if result.Outcome != ops.OutcomeFailed {
			delete(m.selected, result.ID)
		}
	}

	tone := toneGood
	if m.last.trouble {
		tone = toneBad
	}
	m.say(tone, "%s", m.last.summary())
	if m.last.trouble && m.popup == nil {
		m.popup = m.last.popup(m.theme)
	}
}

func (r *running) progress() string {
	return fmt.Sprintf("%s %s of %s… ctrl+c stops and quits", r.change.doing, number(r.tried), count(len(r.refs), "job"))
}

func (m *model) unfinished() error {
	err := m.unfinishedChange()
	switch {
	case m.switching == nil:
		return err
	case err == nil:
		return errors.New(m.switching.unanswered())
	default:
		return fmt.Errorf("%w Also %s", err, m.switching.unanswered())
	}
}

func (m *model) unfinishedChange() error {
	if run := m.running; run != nil {
		r := newReport(run, run.err)
		if !run.stopped {
			return errors.New("stopped early, with a batch still running. Before it: " + r.outcome())
		}
		return errors.New("stopped early. " + r.outcome())
	}
	if m.quitting && m.last != nil && m.last.trouble {
		return errors.New(m.last.outcome())
	}
	return nil
}

type report struct {
	title, counts string
	trouble       bool
	err           error
	groups        []string
	failures      []string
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
		r.counts = fmt.Sprintf("%s job %d.", run.change.done, run.refs[0].ID)
	case changed == len(run.refs):
		r.counts = fmt.Sprintf("%s %s.", run.change.done, total)
	default:
		r.counts = fmt.Sprintf("%s %s of %s.", run.change.done, number(changed), total)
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
			r.counts += fmt.Sprintf(part.format, number(n))
		}
	}
	r.trouble = err != nil || outcomes[ops.OutcomeFailed]+outcomes[ops.OutcomeNotFound] > 0
	return r
}

func (r *report) summary() string {
	if r.err == nil {
		return r.counts
	}
	return "Stopped early. " + r.counts + " " + clean(r.err.Error())
}

// for after the screen is gone, so it has to say why
func (r *report) outcome() string {
	s := r.counts
	if len(r.failures) > 0 {
		s += " " + r.failures[0]
	}
	if r.err != nil {
		s += " " + clean(r.err.Error())
	}
	return s
}

var outcomeNames = map[ops.Outcome]string{
	ops.OutcomeRetried:         "requeued",
	ops.OutcomeCancelled:       "cancelled",
	ops.OutcomeCancelRequested: "asked to stop",
	ops.OutcomeSkipped:         "skipped",
	ops.OutcomeStateChanged:    "changed state meanwhile, left alone",
	ops.OutcomeNotFound:        "not found",
	ops.OutcomeFailed:          "failed",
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
