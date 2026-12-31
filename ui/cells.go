package ui

import (
	"strings"
	"unicode"

	"github.com/charmbracelet/x/ansi"
	"golang.org/x/text/unicode/norm"

	"github.com/twopow/rivercli/internal/text"
)

// terminals measure a cluster whole or rune by rune, so keep only clusters where
// both agree; a mismatch wraps rows and leaves stray cells behind
func plain(s string) string {
	if !strings.ContainsFunc(s, func(r rune) bool { return r >= 0x7f }) {
		return s
	}
	s = strings.Map(simplify, separable.Replace(norm.NFC.String(s)))
	for attempt := 0; ; attempt++ {
		var b strings.Builder
		agreed := true
		// the space stands for whatever gets drawn next, which can join the last cluster
		for rest := s + " "; rest != ""; {
			cluster, _ := ansi.FirstGraphemeCluster(rest, ansi.GraphemeWidth)
			rest = rest[len(cluster):]
			if agrees(cluster) {
				b.WriteString(cluster)
				continue
			}
			agreed = false
			b.WriteString(rewrite(cluster, attempt))
		}
		s = strings.TrimSuffix(b.String(), " ")
		if agreed {
			return s
		}
	}
}

// thai and lao am, and the halfwidth katakana voicing marks
var separable = strings.NewReplacer(
	"\u0e33", "\u0e4d\u0e32", "\u0eb3", "\u0ecd\u0eb2",
	"\uff9e", "\u3099", "\uff9f", "\u309a",
)

// two plain strings can still join, such as a virama and the consonant after it
func unjoin(before, after string) string {
	if ansi.StringWidth(before+after) == ansi.StringWidth(before)+ansi.StringWidth(after) {
		return before
	}
	return strings.TrimRightFunc(before, unicode.IsMark)
}

func simplify(r rune) rune {
	switch {
	case unicode.In(r, unicode.Variation_Selector, unicode.Cf, unicode.Mc):
		return -1
	case r >= 0x1F3FB && r <= 0x1F3FF:
		return -1
	case r >= 0x1F1E6 && r <= 0x1F1FF:
		return 'A' + r - 0x1F1E6
	case r >= 0x1100 && r <= 0x11FF, r >= 0xA960 && r <= 0xA97F, r >= 0xD7B0 && r <= 0xD7FF:
		return '?'
	case strings.ContainsRune(disputed, r):
		return '?'
	}
	return r
}

// single characters tmux draws at another width than the renderer expects
const disputed = "\u261d\u26f9\u270c\u270d\u3164\U0001f3cb\U0001f3cc\U0001f574\U0001f575\U0001f590"

func agrees(cluster string) bool {
	runes := []rune(cluster)
	// on its own, or cr lf
	if unicode.IsControl(runes[0]) {
		return true
	}
	width := text.Width(cluster)
	return !unicode.IsMark(runes[0]) && ansi.StringWidth(cluster) == width && ansi.StringWidthWc(cluster) == width
}

func rewrite(cluster string, attempt int) string {
	// ? always agrees, so this always ends
	if attempt > 1 {
		return "?"
	}
	return strings.Map(func(r rune) rune {
		switch {
		case unicode.IsMark(r):
			return -1
		case attempt > 0 && r > unicode.MaxASCII:
			return '?'
		}
		return r
	}, composed(cluster, attempt))
}

func composed(cluster string, attempt int) string {
	if attempt == 0 {
		return norm.NFKC.String(cluster)
	}
	return cluster
}
