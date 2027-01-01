package ui

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"unicode"

	"github.com/charmbracelet/x/ansi"
	"github.com/riverqueue/river/rivertype"

	"github.com/twopow/rivercli/internal/text"
	"github.com/twopow/rivercli/ops"
)

func isEmpty(f ops.Filter) bool {
	return len(f.States) == 0 && len(f.Kinds) == 0 && len(f.Queues) == 0 && f.Error == ""
}

func uniqueStates(states []rivertype.JobState) []rivertype.JobState {
	states = slices.Clone(states)
	slices.Sort(states)
	return slices.Compact(states)
}

func isFailed(states []rivertype.JobState) bool {
	return slices.Equal(uniqueStates(states), uniqueStates(ops.FailedStates()))
}

func describe(f ops.Filter) string {
	if isEmpty(f) {
		return "all jobs"
	}
	var parts []string
	if f.Error != "" {
		parts = append(parts, "error contains "+quote(exact(f.Error)))
	}
	switch {
	case isFailed(f.States):
		parts = append(parts, "failed")
	case len(f.States) > 0:
		parts = append(parts, "state "+joinStates(f.States, " or "))
	}
	if len(f.Kinds) > 0 {
		parts = append(parts, "kind "+clean(strings.Join(f.Kinds, " or ")))
	}
	if len(f.Queues) > 0 {
		parts = append(parts, "queue "+clean(strings.Join(f.Queues, " or ")))
	}
	return strings.Join(parts, ", ")
}

func quote(s string) string { return "“" + s + "”" }

func joinStates(states []rivertype.JobState, separator string) string {
	var names []string
	for _, state := range uniqueStates(states) {
		names = append(names, string(state))
	}
	return strings.Join(names, separator)
}

// a flag and its value stay together, so that a shell can't take a value for a command
func filterFlags(f ops.Filter) []string {
	var flags []string
	add := func(name, value string) {
		separator := " "
		if strings.HasPrefix(value, "-") {
			separator = "="
		}
		flags = append(flags, "--"+name+separator+shellQuote(value))
	}
	switch {
	case isFailed(f.States):
		flags = append(flags, "--failed")
	case len(f.States) > 0:
		add("state", joinStates(f.States, ","))
	}
	if len(f.Kinds) > 0 {
		add("kind", joinNames(f.Kinds))
	}
	if len(f.Queues) > 0 {
		add("queue", joinNames(f.Queues))
	}
	if f.Error != "" {
		add("error", f.Error)
	}
	return flags
}

const shellSafe = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789-_./:,@%+="

func shellQuoted(args []string) []string {
	quoted := make([]string, len(args))
	for i, arg := range args {
		quoted[i] = shellQuote(arg)
	}
	return quoted
}

const continued = ` \`

// none if a part is too wide, since a shell reads anything less than all of it as something else
func shellLines(parts []string, width int) []string {
	var lines []string
	for _, part := range parts {
		if ansi.StringWidth(part+continued) > width {
			return nil
		}
		last := len(lines) - 1
		if last >= 0 && ansi.StringWidth(lines[last]+" "+part+continued) <= width {
			lines[last] += " " + part
			continue
		}
		if last >= 0 {
			lines[last] += continued
		}
		lines = append(lines, part)
	}
	return lines
}

// lip gloss doesn't draw a mark that follows an ascii character
var lostMark = regexp.MustCompile(`[[:ascii:]]\pM`)

func shellQuote(s string) string {
	if s != "" && strings.Trim(s, shellSafe) == "" && s[0] != '=' {
		return s
	}
	// what's drawn has to be exact, since it gets copied off the screen
	if quoted := escapeAbove(unicode.MaxRune, s); plain(quoted) == quoted && !lostMark.MatchString(quoted) {
		return quoted
	}
	return escapeAbove(unicode.MaxASCII, s)
}

func escapeAbove(last rune, s string) string {
	escaped := func(r rune) bool {
		return text.Unsafe(r) || !unicode.IsPrint(r) || r > last
	}
	if !strings.ContainsFunc(s, escaped) {
		return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
	}
	var b strings.Builder
	b.WriteString("$'")
	for _, r := range s {
		switch {
		case r == '\'' || r == '\\':
			b.WriteString(`\` + string(r))
		case escaped(r):
			for _, octet := range []byte(string(r)) {
				_, _ = fmt.Fprintf(&b, `\%03o`, octet)
			}
		default:
			b.WriteRune(r)
		}
	}
	return b.String() + "'"
}

// the same escaping as the command line's --kind and --queue
func joinNames(names []string) string {
	escaped := make([]string, len(names))
	for i, name := range names {
		escaped[i] = strings.ReplaceAll(name, ",", `\,`)
	}
	return strings.Join(escaped, ",")
}

func splitNames(s string) []string {
	var names []string
	add := func(name string) {
		if name = strings.TrimSpace(name); name != "" && !slices.Contains(names, name) {
			names = append(names, name)
		}
	}
	const comma = "\x00"
	for name := range strings.SplitSeq(strings.ReplaceAll(s, `\,`, comma), ",") {
		add(strings.ReplaceAll(name, comma, ","))
	}
	return names
}
