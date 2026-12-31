package text

import (
	"strings"
	"unicode"

	"golang.org/x/text/width"
)

func Line(s string) string { return LineStart(s, len(s)) }

// stops once it has limit characters, so a long string costs no more than a short one
func LineStart(s string, limit int) string {
	var b strings.Builder
	space := false
	for _, r := range s {
		if limit <= 0 {
			break
		}
		if unicode.IsSpace(r) {
			space = b.Len() > 0
			continue
		}
		if Unsafe(r) {
			continue
		}
		if space {
			b.WriteByte(' ')
			limit--
			space = false
		}
		b.WriteRune(r)
		limit--
	}
	return b.String()
}

var newlines = strings.NewReplacer("\r\n", "\n", "\r", "\n", "\u0085", "\n", "\u2028", "\n", "\u2029", "\n")

func Block(s string) string {
	return strings.Map(func(r rune) rune {
		if Unsafe(r) && r != '\n' && r != '\t' {
			return -1
		}
		return r
	}, newlines.Replace(s))
}

func Unsafe(r rune) bool {
	return unicode.IsControl(r) || unicode.Is(unicode.Bidi_Control, r)
}

func Width(s string) int {
	total := 0
	for _, r := range s {
		total += runeWidth(r)
	}
	return total
}

func Truncate(s string, limit int) string {
	if Width(s) <= limit {
		return s
	}
	if limit <= 0 {
		return ""
	}
	used := 0
	for i, r := range s {
		used += runeWidth(r)
		if used > limit-1 {
			return s[:i] + "…"
		}
	}
	return s
}

func runeWidth(r rune) int {
	if unicode.In(r, unicode.Mn, unicode.Me, unicode.Cf) {
		return 0
	}
	switch width.LookupRune(r).Kind() {
	case width.EastAsianWide, width.EastAsianFullwidth:
		return 2
	default:
		return 1
	}
}
