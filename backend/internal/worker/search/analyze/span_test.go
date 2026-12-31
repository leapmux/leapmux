package analyze_test

import (
	"testing"

	"github.com/leapmux/leapmux/internal/worker/search/analyze"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestFindLiteralSpan_UnicodeCaseFoldingAndBoundaries(t *testing.T) {
	t.Parallel()

	// Empty inputs return (-1, -1) cleanly.
	s, e := analyze.FindLiteralSpan("", "needle", false, false)
	assert.Equal(t, -1, s)
	assert.Equal(t, -1, e)

	s, e = analyze.FindLiteralSpan("haystack", "", false, false)
	assert.Equal(t, -1, s)
	assert.Equal(t, -1, e)

	// Turkish dotted capital 'İ' (2 bytes in UTF-8, lowercases to 1-byte 'i' in Go)
	// shifts subsequent offsets in lowered string; FindLiteralSpan must return exact
	// original UTF-8 byte offsets of "needle" after 'İ'.
	text := "prefix İstanbul needle suffix"
	s, e = analyze.FindLiteralSpan(text, "NEEDLE", false, true)
	require.GreaterOrEqual(t, s, 0)
	assert.Equal(t, "needle", text[s:e])

	// U+023A 'Ⱥ' (2 bytes in UTF-8, lowercases to 3-byte U+2C65 'ⱥ') grows byte length;
	// FindLiteralSpan must return exact original UTF-8 byte offsets after 'Ⱥ'.
	growing := "Ⱥ target"
	s, e = analyze.FindLiteralSpan(growing, "TARGET", false, true)
	require.GreaterOrEqual(t, s, 0)
	assert.Equal(t, "target", growing[s:e])
	assert.Equal(t, len("Ⱥ "), s)

	// Kelvin sign 'K' (3 bytes in UTF-8, lowercases to 1-byte 'k') shrinks byte length.
	kelvin := "Kelvin target"
	s, e = analyze.FindLiteralSpan(kelvin, "TARGET", false, true)
	require.GreaterOrEqual(t, s, 0)
	assert.Equal(t, "target", kelvin[s:e])
	assert.Equal(t, len("Kelvin "), s)

	// Case-sensitive mode respects case and whole-word boundaries.
	s, e = analyze.FindLiteralSpan("fooBar foo bar", "foo", true, true)
	require.GreaterOrEqual(t, s, 0)
	assert.Equal(t, "foo", "fooBar foo bar"[s:e])
	assert.Equal(t, 7, s)

	// Non-ASCII whole-word boundary check with Hangul neighbors.
	korean := "한글foo한글 foo"
	s, e = analyze.FindLiteralSpan(korean, "foo", false, true)
	require.GreaterOrEqual(t, s, 0)
	assert.Equal(t, "foo", korean[s:e])
	assert.Equal(t, len("한글foo한글 "), s)
}

func TestForEachLiteralSpan_InvalidUTF8AndEarlyStop(t *testing.T) {
	t.Parallel()

	// Invalid trailing UTF-8 byte (0xff) must not panic or misalign byte offsets
	// during case-insensitive matching.
	raw := "Alpha needle \xff"
	s, e := analyze.FindLiteralSpan(raw, "NEEDLE", false, true)
	require.GreaterOrEqual(t, s, 0)
	assert.Equal(t, "needle", raw[s:e])

	// Invalid UTF-8 byte before match also preserves exact original offsets.
	rawPrefix := "\xff\xfe Needle tail"
	s, e = analyze.FindLiteralSpan(rawPrefix, "needle", false, true)
	require.GreaterOrEqual(t, s, 0)
	assert.Equal(t, "Needle", rawPrefix[s:e])

	// Non-overlapping matches and early stop when callback returns false.
	var spans [][2]int
	analyze.ForEachLiteralSpan("aaa aAa AAA", "aa", false, false, func(start, end int) bool {
		spans = append(spans, [2]int{start, end})
		return len(spans) < 2
	})
	assert.Equal(t, [][2]int{{0, 2}, {4, 6}}, spans)
}
