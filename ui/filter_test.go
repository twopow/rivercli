package ui

import (
	"os/exec"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/riverqueue/river/rivertype"
	"github.com/stretchr/testify/require"

	"github.com/twopow/rivercli/ops"
)

func TestFilterFlags(t *testing.T) {
	joined := func(f ops.Filter) string { return strings.Join(filterFlags(f), " ") }
	require.Empty(t, joined(ops.Filter{}))
	require.Equal(t, `--failed --error '401 Unauthorized'`,
		joined(ops.Filter{States: ops.FailedStates(), Error: "401 Unauthorized"}))
	require.Equal(t, `--state available,running --kind 'a\,b,c' --queue=-q --error 'it'\''s'`,
		joined(ops.Filter{States: []rivertype.JobState{inProgress, available}, Kinds: []string{"a,b", "c"}, Queues: []string{"-q"}, Error: "it's"}))
}

func TestShownCommandStartsLikeTheHosts(t *testing.T) {
	for want, command := range map[string][]string{
		"\nrivercli jobs list --failed\n":                     nil,
		"\nacme '--config=my file.json' jobs list --failed\n": {"acme", "--config=my file.json"},
	} {
		m := newModel(t.Context(), &fakeSource{}, Options{Filter: ops.Filter{States: ops.FailedStates()}, Command: command})
		h := open(t, m, 100, 24)
		h.press("e")
		require.Contains(t, h.screen(), want)
	}
}

func TestLongCommandLeavesRoomInTheTitle(t *testing.T) {
	long := strings.Repeat("long", 18)
	path := "/srv/" + strings.Repeat("long/", 14) + "acme"
	const page, clock = `  page 1, more after it  200 selected`, ` +\d\d:\d\d:\d\d\n`
	for _, test := range []struct {
		command []string
		width   int
		want    string
	}{
		{[]string{"acme", "--config=/" + long, "river"}, 80, `^acme` + page + clock},
		{[]string{path, "--config=/" + long}, 80, `^acme` + page + clock},
		{[]string{long}, 80, `^(long)+l?o?n?…` + page + clock},
		{[]string{"/srv/" + long}, 80, `^(long)+l?o?n?…` + page + clock},
		{[]string{long}, 40, `^lo…` + page + `\n`},
	} {
		src := &fakeSource{}
		src.add(200, discarded, "x")
		m := newModel(t.Context(), src, Options{Filter: ops.Filter{States: ops.FailedStates()}, Command: test.command})
		h := open(t, m, test.width, 24)
		h.press("A")
		require.Regexp(t, test.want, h.screen())
		require.Equal(t, strings.Join(test.command, " ")+" jobs list --failed", newCommandPopup(m).commands[0].String())
	}
}

func TestSearchIsShownAsItIs(t *testing.T) {
	require.Equal(t, "error contains “ 401  Unauthorized ”", describe(ops.Filter{Error: " 401  Unauthorized "}))
	require.Equal(t, "error contains “a··b·”", describe(ops.Filter{Error: "a\r\nb\u202e"}))
}

func TestShellQuote(t *testing.T) {
	for _, value := range append([]string{"", "plain", "~", "a b", "it's", `back\slash`, "$HOME `id` !x", "*", "=x", "é 한", "new\nline\x1b[2J", "é boom\r\nmore", "tab\t'q' \\", "\u202e", "x\u0301", "'\u0301", "\u2028\u0301"}, scripts...) {
		bash := exec.CommandContext(t.Context(), "bash")
		bash.Stdin = strings.NewReader("printf %s " + shellQuote(value))
		require.Equal(t, shellQuote(value), plain(shellQuote(value)))
		canvas := lipgloss.NewCanvas(ansi.StringWidth(shellQuote(value)), 1)
		canvas.Compose(lipgloss.NewLayer(shellQuote(value)))
		require.Equal(t, shellQuote(value), canvas.Render())
		got, err := bash.Output()
		require.NoError(t, err)
		require.Equal(t, value, string(got))
	}
}

func TestSearchForm(t *testing.T) {
	src := &fakeSource{}
	src.add(3, discarded, "x")
	h := start(t, src, 100, 24, ops.Filter{Kinds: []string{"a,b"}})

	h.press("/")
	require.Contains(t, h.screen(), "[x] retryable [x] discarded [ ] available")
	h.write("oops")
	h.press("esc")
	require.Equal(t, ops.Filter{Kinds: []string{"a,b"}}, h.m.filter)

	h.press("f")
	require.Contains(t, h.screen(), "[ ] retryable [ ] discarded")
	h.press("right", "space", "tab")
	h.write(" , c,a\\,b")
	h.press("tab")
	h.write("default")
	h.press("tab")
	h.send(tea.PasteMsg{Content: "\n 50% _done_\x1b\r\nsecond line"})
	h.press("enter")
	require.Equal(t, ops.Filter{
		States: []rivertype.JobState{discarded}, Kinds: []string{"a,b", "c"}, Queues: []string{"default"}, Error: "50% _done_",
	}, h.m.filter)

	h.press("/", "ctrl+u", "tab", "ctrl+u", "enter")
	require.Equal(t, ops.Filter{Kinds: []string{"a,b", "c"}, Queues: []string{"default"}}, h.m.filter)
	h.press("x")
	require.True(t, isEmpty(h.m.filter))
}

func TestInput(t *testing.T) {
	in := newInput("one two")
	for _, key := range []string{"left", "x", "home", "delete", "end", "backspace", "ctrl+w"} {
		in.press(keyPress(key))
	}
	require.Equal(t, "ne ", in.String())
	in.press(tea.KeyPressMsg{Code: 'f', Mod: tea.ModAlt, Text: "f"})
	require.Equal(t, "ne ", in.String())
}
