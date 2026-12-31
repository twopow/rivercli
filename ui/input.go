package ui

import (
	"slices"
	"strings"
	"unicode"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/twopow/rivercli/internal/text"
)

type input struct {
	value []rune
	pos   int
}

func newInput(s string) input {
	value := []rune(s)
	return input{value, len(value)}
}

func (in *input) String() string { return string(in.value) }

func (in *input) insert(s string) {
	added := []rune(s)
	in.value = slices.Insert(in.value, in.pos, added...)
	in.pos += len(added)
}

func (in *input) paste(s string) {
	line, _, _ := strings.Cut(strings.TrimLeftFunc(text.Block(s), unicode.IsSpace), "\n")
	in.insert(strings.ReplaceAll(line, "\t", " "))
}

func (in *input) press(key tea.KeyPressMsg) {
	switch key.String() {
	case "left", "ctrl+b":
		in.pos = max(in.pos-1, 0)
	case "right", "ctrl+f":
		in.pos = min(in.pos+1, len(in.value))
	case "home", "ctrl+a":
		in.pos = 0
	case "end", "ctrl+e":
		in.pos = len(in.value)
	case "backspace", "ctrl+h", "shift+backspace":
		in.cut(in.pos - 1)
	case "delete", "ctrl+d":
		if in.pos < len(in.value) {
			in.pos++
			in.cut(in.pos - 1)
		}
	case "ctrl+u":
		in.cut(0)
	case "ctrl+k":
		in.value = in.value[:in.pos]
	case "ctrl+w", "alt+backspace":
		from := in.pos
		for from > 0 && unicode.IsSpace(in.value[from-1]) {
			from--
		}
		for from > 0 && !unicode.IsSpace(in.value[from-1]) {
			from--
		}
		in.cut(from)
	default:
		if key.Mod&^(tea.ModShift|tea.ModCapsLock|tea.ModNumLock) == 0 && !strings.ContainsFunc(key.Text, text.Unsafe) {
			in.insert(key.Text)
		}
	}
}

func (in *input) cut(from int) {
	from = max(from, 0)
	in.value = slices.Delete(in.value, from, in.pos)
	in.pos = from
}

func (in *input) view(t theme, width int, focused bool) string {
	shown := func(from, to int) string {
		return exact(string(in.value[from:to]))
	}
	if !focused {
		return ansi.Truncate(shown(0, len(in.value)), width, "…")
	}
	at, after := " ", ""
	if in.pos < len(in.value) {
		if cell := shown(in.pos, in.pos+1); ansi.StringWidth(cell) > 0 {
			at = cell
		}
		after = shown(in.pos+1, len(in.value))
	}
	room := width - ansi.StringWidth(at)
	from := in.pos
	for from > 0 && ansi.StringWidth(shown(from-1, in.pos)) <= room {
		from--
	}
	before := unjoin(shown(from, in.pos), at)
	at = unjoin(at, after)
	return before + t.cursor.Render(at) + ansi.Truncate(after, room-ansi.StringWidth(before), "")
}

// a stray space or line break decides what matches, so neither is tidied away
func exact(s string) string {
	return plain(strings.Map(func(r rune) rune {
		if text.Unsafe(r) {
			return '·'
		}
		return r
	}, s))
}
