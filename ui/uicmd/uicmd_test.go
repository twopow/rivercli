package uicmd

import (
	"strings"
	"testing"
	"time"

	"github.com/alecthomas/kong"
	"github.com/riverqueue/river/rivertype"
	"github.com/stretchr/testify/require"

	"github.com/twopow/rivercli/commands"
	"github.com/twopow/rivercli/ops"
	"github.com/twopow/rivercli/ui"
)

func parse(t *testing.T, app any, args ...string) *kong.Context {
	t.Helper()
	parser, err := kong.New(app, kong.Name("acme"), kong.DefaultEnvars("APP"))
	require.NoError(t, err)
	parsed, err := parser.Parse(args)
	require.NoError(t, err)
	return parsed
}

func TestOptions(t *testing.T) {
	var app struct {
		commands.Commands
		UI UI `cmd:""`
	}
	stdin, stdout := strings.NewReader(""), &strings.Builder{}
	env := &commands.Env{Stdin: stdin, Stdout: stdout, NoColor: true, Environ: []string{"TERM=dumb"}}
	store := ui.FileSettings("settings.json")

	parsed := parse(t, &app, "ui", "--failed", "--state", "running", "--kind", "a,b", "--queue", "mail", "--error", "401", "--refresh", "7s")
	app.UI.Settings = store
	require.Equal(t, ui.Options{
		Input: stdin, Output: stdout, Environ: []string{"TERM=dumb"}, NoColor: true, Settings: store, Command: []string{"acme"},
		Refresh: 7 * time.Second,
		Filter: ops.Filter{
			States: append([]rivertype.JobState{rivertype.JobStateRunning}, ops.FailedStates()...),
			Kinds:  []string{"a", "b"}, Queues: []string{"mail"}, Error: "401",
		},
	}, app.UI.options(parsed, env))

	parsed = parse(t, &app, "ui")
	require.Equal(t, ui.Options{Command: []string{"acme"}, Settings: store}, app.UI.options(parsed, &commands.Env{}), "no refresh, so a saved one counts")
}

func TestOnlyTheRefreshComesFromTheEnvironment(t *testing.T) {
	for name, value := range map[string]string{"APP_QUEUE": "mail", "APP_FAILED": "true", "APP_STATE": "production", "APP_REFRESH": "9s"} {
		t.Setenv(name, value)
	}
	var app struct {
		UI UI `cmd:""`
	}
	options := app.UI.options(parse(t, &app, "ui"), &commands.Env{})
	require.Equal(t, ui.Options{Command: []string{"acme"}, Refresh: 9 * time.Second}, options)
}

func TestCommandsBesideANestedUI(t *testing.T) {
	var app struct {
		Work struct {
			River struct {
				commands.Commands
				UI UI `cmd:""`
			} `cmd:""`
		} `cmd:""`
	}
	parsed := parse(t, &app, "work", "river", "ui", "--failed")
	require.Equal(t, []string{"acme", "work", "river"}, app.Work.River.UI.options(parsed, &commands.Env{}).Command)
	parse(t, &app, "work", "river", "jobs", "retry", "--failed")

	app.Work.River.UI.Command = []string{"acme", "--config=b.json", "river"}
	require.Equal(t, app.Work.River.UI.Command, app.Work.River.UI.options(parsed, &commands.Env{}).Command)
}

func TestCommandsBesideAUIUnderAnArgument(t *testing.T) {
	var app struct {
		Token string
		Env   struct {
			Name struct {
				Name   string `arg:""`
				Region struct {
					Region *int `arg:""`
					commands.Commands
					UI UI `cmd:""`
				} `arg:""`
			} `arg:""`
		} `cmd:""`
	}
	parsed := parse(t, &app, "--token", "secret", "env", "my prod", "7", "ui", "--failed")
	require.Equal(t, []string{"acme", "env", "my prod", "7"}, app.Env.Name.Region.UI.options(parsed, &commands.Env{}).Command)
}
