package ui

import (
	"math/rand/v2"
	"strings"
	"testing"
	"unicode"
	"unicode/utf8"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/require"

	"github.com/twopow/rivercli/internal/text"
	"github.com/twopow/rivercli/ops"
)

var scripts = []string{
	"กำลังโหลดข้อมูล", "ກຳລັງໂຫຼດຂໍ້ມູນ", "नमस्ते दुनिया क्षत्रिय", "ভাষা বাংলা ক্ষ", "தமிழ் மொழி கொ", "తెలుగు భాష", "ಕನ್ನಡ ಭಾಷೆ",
	"മലയാളം ൎക", "ગુજરાતી", "ਪੰਜਾਬੀ", "සිංහල ශ්\u200dරී", "ភាសាខ្មែរ", "မြန်မာဘာသာ", "བོད་སྐད་", "العَرَبِيَّة", "עִבְרִית", "فارسی می\u200cخواهم",
	"한국어", "\u1112\u1161\u11ab", "\u1100\u1100\u1100", "\u115f\u1160", "ｶﾞｷﾞﾊﾟ", "日本語テキスト", "か\u3099", "e\u0301 Z\u0351\u036b\u0343",
	"⚠️ 🏷️ 👍🏽 🇺🇸 🧑\u200d💻 1️⃣ ❤️\u200d🔥", "\u0301start", "a\u0600b", "\u302eq\u302f", "\U00016ff0", "ꦧꦱꦗꦮ", "ᬪᬵᬱᬩᬮᬶ", "𑀩𑁆𑀭𑀸𑀳𑁆𑀫𑀻", "ᠮᠣᠩᠭᠣᠯ",
}

func requireAgreement(t *testing.T, s, from string) {
	t.Helper()
	sum := 0
	for _, r := range s {
		sum += text.Width(string(r))
	}
	if sum != ansi.StringWidth(s) || sum != ansi.StringWidthWc(s) {
		t.Fatalf("%q from %q: runes %d, clusters %d and %d", s, from, sum, ansi.StringWidth(s), ansi.StringWidthWc(s))
	}
}

func TestPlainWidths(t *testing.T) {
	for _, s := range scripts {
		requireAgreement(t, plain(s), s)
		requireAgreement(t, "x"+plain(s)+" │"+plain(s)+"…", s)
		require.Equal(t, plain(s), plain(plain(s)))
	}
	var runes []rune
	for r := rune(0x20); r < 0x20000; r++ {
		if utf8.ValidRune(r) && !text.Unsafe(r) {
			requireAgreement(t, "a"+plain(string(r))+" ", string(r))
			if unicode.IsGraphic(r) {
				runes = append(runes, r)
			}
		}
	}
	random := rand.New(rand.NewPCG(1, 2)) //nolint:gosec // repeatable
	corpus := []rune(strings.Join(scripts, ""))
	for i := range 10_000 {
		mixed := make([]rune, 6)
		for j := range mixed {
			from := corpus
			if (i+j)%3 == 0 {
				from = runes
			}
			mixed[j] = from[random.IntN(len(from))]
		}
		requireAgreement(t, "a"+plain(string(mixed))+" ", string(mixed))
	}
}

func TestPlainKeepsWhatItCan(t *testing.T) {
	for from, want := range map[string]string{
		"plain [red]": "plain [red]",
		"⚠️ 🧑\u200d💻 👍🏽 🇺🇸 é": "⚠ 🧑💻 👍 US é",
		"กำ":                 "กํา",
		"\u1112\u1161\u11ab": "한",
		"ｶﾞ":                 "ｶ\u3099",
		"العَرَبِيَّة":       "العَرَبِيَّة",
		"✌ \u3164":           "? ?",
		"日本語\n\tnext":        "日本語\n\tnext",
	} {
		require.Equal(t, want, plain(from))
	}
}

func TestScriptsOnScreen(t *testing.T) {
	src := &fakeSource{}
	for _, s := range scripts {
		src.add(1, discarded, strings.Repeat(s+" ", 9))
		job := src.jobs[len(src.jobs)-1]
		job.Kind, job.Queue = s+s, s
	}
	for _, width := range []int{40, 133} {
		h := start(t, src, width, 45, ops.Filter{})
		h.press("r", "esc")
		for range src.jobs {
			h.press("enter", "end", "esc", "down")
		}
	}

	h := start(t, &fakeSource{}, 60, 12, ops.Filter{})
	h.press("/")
	for _, s := range scripts {
		h.press("ctrl+u")
		h.send(tea.PasteMsg{Content: s})
		for range []rune(s) {
			h.press("left")
		}
	}
	h.press("ctrl+k", "enter")

	for _, s := range scripts {
		h = start(t, &fakeSource{}, 60, 40, ops.Filter{Error: strings.Repeat(s+" ", 5), Kinds: []string{s}, Queues: []string{s}})
		h.press("e", "esc")
	}
}
