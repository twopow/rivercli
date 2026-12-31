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
