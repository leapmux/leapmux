package hiddenchars

import (
	"math"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The command line and the app share the cases of testdata/hidden_characters_conformance.json, and the rules of the
// memory have more of them.
func TestReplace(t *testing.T) {
	t.Parallel()
	mark := func(rune) string { return "#" }
	for text, want := range map[string]string{
		"":                       "",
		"a\tb\n":                 "a\tb\n",
		"\u200D":                 "#",
		"a\u202Eb\x00":           "a#b#",
		"👩🏽\u200D💻\uFE0F":        "👩🏽\u200D💻\uFE0F",
		"👩\u200D":                "👩#",
		"\uFE0F❤\uFE0F\uFE0F":    "#❤\uFE0F#",
		"1\uFE0F\u20E3 1\uFE0F":  "1\uFE0F\u20E3 1#",
		"葛\U000E0100\U000E0101":  "葛\U000E0100#",
		"می\u200Cخواهم 한\u200C글": "می\u200Cخواهم 한#글",
	} {
		assert.Equal(t, want, Replace(text, mark), "%q", text)
	}
}

// A character that stays only because of one that goes away would go away the second time. An exported file with such a
// text then differs from the memory, although nobody changed it.
func TestReplace_ASecondTimeChangesNothing(t *testing.T) {
	t.Parallel()
	characters := []rune{
		'a', '1', '\u20E3', '❤', '🏽', '葛', 'م', '\u0650', 'ᠠ', 'ក', // Visible ones, also the marks and the letters of a joiner.
		'\u200C', '\u200D', '\uFE00', '\uFE0F', '\U000E0100', // The ones that can stay.
		'\u034F', '\u070F', '\u180B', '\u180F', '\u17B4', '\u17B5', // Marks and signs of the same scripts without a picture.
	}
	const length = 4
	remove := func(rune) string { return "" }
	text := make([]rune, length)
	for n := range int(math.Pow(float64(len(characters)), length)) {
		for i := range text {
			text[i] = characters[n%len(characters)]
			n /= len(characters)
		}
		once := Replace(string(text), remove)
		require.Equal(t, once, Replace(once, remove), "%q", string(text))
	}
}
