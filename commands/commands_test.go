package commands

import (
	"bytes"
	"regexp"
	"strings"
	"testing"

	"github.com/alecthomas/kong"
	"github.com/stretchr/testify/require"

	"github.com/twopow/rivercli/internal/text"
)

func TestTerminalTable(t *testing.T) {
	var b bytes.Buffer
	table := &table{out: output{w: &b, terminal: true, width: 30}, header: []string{"ID", "KIND", "ERROR"}}
	require.NoError(t, table.write([][]cell{
		{plain("1"), plain("日本"), plain("a long error that has to be cut")},
		{plain("22"), plain("x"), plain("")},
	}))
	require.NoError(t, table.write([][]cell{{plain("333"), plain("\x1b[2Jlonger"), plain("e\nf")}}))
	require.Equal(t, strings.Join([]string{
		"ID  KIND  ERROR",
		"1   日本  a long error that h…",
		"22  x",
		"333  [2Jlonger  e f",
		"",
	}, "\n"), b.String())
	for line := range strings.Lines(b.String()) {
		require.LessOrEqual(t, text.Width(strings.TrimSuffix(line, "\n")), 30)
	}
}

func TestColor(t *testing.T) {
	render := func(color bool) string {
		var b bytes.Buffer
		table := &table{out: output{w: &b, terminal: true, color: color}, header: []string{"STATE", "KIND"}}
		require.NoError(t, table.write([][]cell{{stateCell("discarded"), plain("x")}}))
		return b.String()
	}
	require.NotContains(t, render(false), "\x1b")
	require.Contains(t, render(true), "\x1b[31mdiscarded\x1b[0m  x")
	require.Equal(t, render(false), regexp.MustCompile("\x1b\\[[0-9]+m").ReplaceAllString(render(true), ""))
}

func TestYesCountsOnlyOnTheCommandLine(t *testing.T) {
	t.Setenv("APP_YES", "true")
	for name, option := range map[string]kong.Option{
		"env": kong.DefaultEnvars("APP"),
		"config": kong.Resolvers(kong.ResolverFunc(func(_ *kong.Context, _ *kong.Path, flag *kong.Flag) (any, error) {
			if flag.Name == "yes" {
				return true, nil
			}
			return nil, nil
		})),
	} {
		t.Run(name, func(t *testing.T) {
			var app struct{ Commands }
			parser, err := kong.New(&app, option)
			require.NoError(t, err)
			parsed, err := parser.Parse([]string{"jobs", "retry", "--failed"})
			require.NoError(t, err)
			require.True(t, app.Jobs.Retry.Yes)
			require.False(t, onCommandLine(parsed, "yes"))
			parsed, err = parser.Parse([]string{"jobs", "retry", "--failed", "--yes"})
			require.NoError(t, err)
			require.True(t, onCommandLine(parsed, "yes"))
		})
	}
}
