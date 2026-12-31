package text

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestLine(t *testing.T) {
	for name, tc := range map[string]struct{ in, want string }{
		"plain":           {"401 Unauthorized", "401 Unauthorized"},
		"markup kept":     {"[red]x[/red] <b>", "[red]x[/red] <b>"},
		"newlines folded": {"a\r\n\tb\n", "a b"},
		"escape removed":  {"\x1b[31mred\x1b[0m\a", "[31mred[0m"},
		"c1 removed":      {"a\u009b31mb", "a31mb"},
		"bidi removed":    {"a\u202eb\u2066c", "abc"},
		"line separators": {"a\u2028b\u2029c", "a b c"},
		"invalid utf-8":   {"a\xffb", "a\ufffdb"},
	} {
		t.Run(name, func(t *testing.T) {
			require.Equal(t, tc.want, Line(tc.in))
		})
	}
}

func TestLineStart(t *testing.T) {
	require.Equal(t, "ab c", LineStart(" \n\x1ba\u202eb\r\n c d", 4))
	require.Equal(t, "日本", LineStart("日本語", 2))
	require.Equal(t, "abc", LineStart("abc", 9))
	require.Empty(t, LineStart("abc", 0))
}

func TestBlock(t *testing.T) {
	for name, tc := range map[string]struct{ in, want string }{
		"newlines and tabs kept": {"a\n\tb\n", "a\n\tb\n"},
		"line endings":           {"a\r\nb\rc\u0085d\u2028e\u2029f", "a\nb\nc\nd\ne\nf"},
		"escape removed":         {"\x1b[2J[red]\x7f\u009b1m", "[2J[red]1m"},
		"bidi removed":           {"a\u202eb", "ab"},
	} {
		t.Run(name, func(t *testing.T) {
			require.Equal(t, tc.want, Block(tc.in))
		})
	}
}

func TestTruncate(t *testing.T) {
	for _, tc := range []struct {
		in    string
		limit int
		want  string
	}{
		{"hello", 5, "hello"},
		{"hello", 4, "hel…"},
		{"hello", 1, "…"},
		{"hello", 0, ""},
		{"日本語", 6, "日本語"},
		{"日本語", 5, "日本…"},
		{"日本語", 4, "日…"},
		{"e\u0301e\u0301", 2, "e\u0301e\u0301"},
	} {
		got := Truncate(tc.in, tc.limit)
		require.Equal(t, tc.want, got)
		require.LessOrEqual(t, Width(got), tc.limit)
	}
}
