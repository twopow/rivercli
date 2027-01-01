package ui

import (
	"fmt"
	"os/exec"
	"regexp"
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

var commandHeading = regexp.MustCompile(`^\d (jobs \w+|counts)$`)

// what selecting each command's rows with the mouse gives: tmux drops trailing spaces
func selections(screen string) []string {
	var found []string
	inside := false
	for line := range strings.Lines(screen) {
		line = strings.TrimRight(line, " \n")
		switch {
		case commandHeading.MatchString(line):
			found, inside = append(found, ""), true
		case line == "" || strings.HasPrefix(line, "─"):
			inside = false
		case inside:
			found[len(found)-1] += line + "\n"
		}
	}
	return found
}

func requireArgs(t *testing.T, want [][]string, commands []string) {
	t.Helper()
	for _, cmd := range []*exec.Cmd{exec.CommandContext(t.Context(), "bash"), exec.CommandContext(t.Context(), "zsh")} {
		shell := cmd.Args[0]
		if cmd.Err != nil {
			require.NotEqual(t, "bash", shell)
			continue
		}
		cmd.Stdin = strings.NewReader("args() { printf '%s\\0' \"$@\"; printf '\\1\\0'; }\nargs " + strings.Join(commands, "args "))
		out, err := cmd.CombinedOutput()
		require.NoError(t, err)
		got := strings.Split(strings.TrimSuffix(string(out), "\x00\x01\x00"), "\x00\x01\x00")
		require.Len(t, got, len(want))
		for i, args := range got {
			require.Equal(t, want[i], strings.Split(args, "\x00"), "%s\n%s", shell, commands[i])
		}
	}
}

func TestShownCommandsRunAsTheyAre(t *testing.T) {
	var commands []string
	var args [][]string
	prefix := []string{"/opt/some-deploy-dir/bin-v2/acme-jobs", "--config=/srv/my deploys/it's-prod.json"}
	for _, search := range append([]string{
		"401 Unauthorized", "--yes", "- - -", `C:\dir\ `, `ends in \`, "it's  two   spaces", `"quoted" $HOME $(id) !! *`,
		"línea número – 日本語", "a\nb\tc",
	}, scripts...) {
		source := &fakeSource{}
		source.add(40, rivertype.JobStateDiscarded, search+strings.Repeat(" and so on", 15))
		filter := ops.Filter{States: ops.FailedStates(), Kinds: []string{"sync", "a b,c"}, Queues: []string{"-q-1"}, Error: search}
		flags := []string{"--failed", "--kind", `sync,a b\,c`, "--queue=-q-1", "--error", search}
		if strings.HasPrefix(search, "-") {
			flags = append(flags[:4], "--error="+search)
		}
		for _, width := range []int{60, 120} {
			m := newModel(t.Context(), source, Options{Filter: filter, Command: prefix})
			opened := time.Now()
			m.now = func() time.Time { return opened }
			h := open(t, m, width, 40)
			before := h.screen()
			require.Contains(t, before, "sync")
			h.press("e")
			shown := selections(h.screen())
			require.Len(t, shown, 3)
			for i, verb := range []string{"list", "retry", "cancel"} {
				widest := 0
				for _, part := range newCommandPopup(m).commands[i].parts {
					widest = max(widest, ansi.StringWidth(part))
				}
				require.Equal(t, widest > width-2, strings.Contains(shown[i], "Too wide"), search)
				if widest > width-2 {
					continue
				}
				commands = append(commands, shown[i])
				args = append(args, slices.Concat(prefix, []string{"jobs", verb}, flags))
				for line := range strings.Lines(shown[i]) {
					require.Regexp(t, `^(/opt|'?--|jobs (list|retry|cancel))`, line, "a value on its own could run as a command")
				}
			}
			h.press("esc")
			require.Equal(t, before, h.screen())
		}
	}
	require.Greater(t, len(commands), 100)
	requireArgs(t, args, commands)
}

// runs of rows in the popup that aren't its own words, so any that a shell could run
func commandRows(screen string) []string {
	var found []string
	ours := true
	body := strings.Split(screen, "─\n")[1]
	for line := range strings.Lines(strings.TrimPrefix(body, "The same as a command")) {
		line = strings.TrimRight(line, " \n")
		switch {
		case line == "" || line == "…" || strings.HasPrefix(line, "─") || commandHeading.MatchString(line) || notACommand.MatchString(line):
			ours = true
		case ours:
			found, ours = append(found, line+"\n"), false
		default:
			found[len(found)-1] += line + "\n"
		}
	}
	return found
}

var notACommand = regexp.MustCompile(`^(Too (wide|tall) to show .*|.*press \d to copy it\.|window, or press \d to|copy it\.|Retry and cancel only act with --yes\.)$`)

func TestCommandsAreDrawnWholeOrNotAtAll(t *testing.T) {
	prefix := []string{"/opt/some-dir/bin-v2/acme-jobs", "--config=/srv/my deploys/prod.json", "river"}
	filter := ops.Filter{States: ops.FailedStates(), Kinds: []string{"send-mail", "a b"}, Queues: []string{"bulk-mail"}, Error: `it's a \  b`}
	flags := []string{"--failed", "--kind", "send-mail,a b", "--queue", "bulk-mail", "--error", filter.Error}
	var commands []string
	var args [][]string
	tall := 0
	for _, width := range []int{minWidth, 47, 62, 90, 130} {
		whole := map[string]bool{}
		for height := minHeight; height <= 36; height++ {
			m := newModel(t.Context(), &fakeSource{}, Options{Filter: filter, Command: prefix})
			h := open(t, m, width, height)
			h.press("e")
			p := m.popup.(*commandPopup)
			reached := map[string]bool{}
			look := func() {
				for _, rows := range commandRows(h.screen()) {
					if !whole[rows] {
						require.Less(t, len(whole), 3, "part of a command at %dx%d\n%s", width, height, rows)
						verb := []string{"list", "retry", "cancel"}[len(whole)]
						whole[rows] = true
						commands = append(commands, rows)
						args = append(args, slices.Concat(prefix, []string{"jobs", verb}, flags))
					}
					reached[rows] = true
				}
			}
			look()
			for before := -1; before != p.offset; {
				before = p.offset
				h.press("down")
				look()
			}
			for p.offset > 0 {
				h.press("pgup")
				look()
			}
			rows := len(shellLines(p.commands[0].parts, width))
			if rows > height-5 {
				tall++
				require.Empty(t, reached)
				require.Contains(t, h.screen(), "Too tall to show whole.")
				continue
			}
			require.Len(t, reached, 3, "%dx%d", width, height)
		}
		require.Len(t, whole, 3)
	}
	require.Positive(t, tall)
	requireArgs(t, args, commands)
}

func TestOtherPopupsShowPartOfAParagraph(t *testing.T) {
	h := open(t, newModel(t.Context(), &fakeSource{}, Options{}), minWidth, minHeight)
	h.m.popup = &textPopup{title: "Long", lines: []string{strings.Repeat("word ", 100)}}
	require.Equal(t, minHeight-5, strings.Count(h.screen(), "word word"+strings.Repeat(" word", 5)))
}

func TestCommandThatDoesntFitIsntShown(t *testing.T) {
	path := "/opt/" + strings.Repeat("deploy-", 10) + "dir/acme"
	for _, test := range []struct {
		prefix []string
		error  string
	}{
		{[]string{path}, "401"},
		{[]string{"acme"}, strings.Repeat("rm -rf x ", 10)},
	} {
		m := newModel(t.Context(), &fakeSource{}, Options{Filter: ops.Filter{Error: test.error}, Command: test.prefix})
		h := open(t, m, 80, 40)
		h.press("e")
		for i, text := range selections(h.screen()) {
			require.Equal(t, fmt.Sprintf("Too wide to show in one piece. Widen the window, or press %d to copy it.\n", i+1), text)
		}
		require.NotContains(t, strings.Split(h.screen(), "─\n")[1], "rm -rf")

		whole := strings.Join(append(test.prefix, "jobs", "retry", "--error", shellQuote(test.error)), " ")
		require.Equal(t, whole, fmt.Sprint(h.m.update(keyPress("2"))()))
	}
}

func TestCommandThatJustFitsIsShown(t *testing.T) {
	path := "/opt/" + strings.Repeat("deploy-", 10) + "dir/acme"
	m := newModel(t.Context(), &fakeSource{}, Options{Command: []string{path}})
	h := open(t, m, len(path)+len(continued), 40)
	h.press("e")
	require.Equal(t, []string{path + " \\\ncounts\n"}, selections(h.screen()))
	h.send(tea.WindowSizeMsg{Width: m.width - 1, Height: 40})
	require.Contains(t, h.screen(), "Too wide to show in one piece.")
}

func TestLinesOfACommand(t *testing.T) {
	parts := []string{"acme", "jobs", "list", "--error 'a  b'"}
	require.Equal(t, []string{"acme jobs list --error 'a  b'"}, shellLines(parts, 31))
	require.Equal(t, []string{`acme jobs list \`, "--error 'a  b'"}, shellLines(parts, 30))
	require.Equal(t, []string{`acme jobs list \`, "--error 'a  b'"}, shellLines(parts, 16))
	require.Empty(t, shellLines(parts, 15))
}
