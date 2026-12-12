package workspacename

import (
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/generated/contracts"
	"github.com/leapmux/leapmux/util/validate"
)

var (
	titleWordPattern = regexp.MustCompile(`^[A-Z][a-z]+$`)
	lowerWordPattern = regexp.MustCompile(`^[a-z]+$`)
)

func TestGenerate_ThreeWordTitleCaseValid(t *testing.T) {
	t.Parallel()

	require.GreaterOrEqual(t, len(contracts.WordSlugAdverbs), 32, "adverb pool must stay large enough for varied names")
	require.GreaterOrEqual(t, len(contracts.WordSlugAdjectives), 32, "adjective pool must stay large enough for varied names")
	require.GreaterOrEqual(t, len(contracts.WordSlugNouns), 32, "noun pool must stay large enough for varied names")

	advSet := make(map[string]bool, len(contracts.WordSlugAdverbs))
	for _, word := range contracts.WordSlugAdverbs {
		assert.Regexp(t, lowerWordPattern, word)
		assert.Falsef(t, advSet[word], "duplicate adverb %q", word)
		advSet[word] = true
	}

	adjSet := make(map[string]bool, len(contracts.WordSlugAdjectives))
	for _, word := range contracts.WordSlugAdjectives {
		assert.Regexp(t, lowerWordPattern, word)
		assert.Falsef(t, adjSet[word], "duplicate adjective %q", word)
		adjSet[word] = true
	}

	nounSet := make(map[string]bool, len(contracts.WordSlugNouns))
	for _, word := range contracts.WordSlugNouns {
		assert.Regexp(t, lowerWordPattern, word)
		assert.Falsef(t, nounSet[word], "duplicate noun %q", word)
		nounSet[word] = true
	}

	seenTitles := make(map[string]bool, 200)
	for range 200 {
		title := Generate()
		words := strings.Split(title, " ")
		require.Len(t, words, 3, "title %q must have three words", title)
		for _, w := range words {
			assert.Regexp(t, titleWordPattern, w)
		}
		assert.True(t, advSet[strings.ToLower(words[0])], "first word %q must come from contracts.WordSlugAdverbs", words[0])
		assert.True(t, adjSet[strings.ToLower(words[1])], "second word %q must come from contracts.WordSlugAdjectives", words[1])
		assert.True(t, nounSet[strings.ToLower(words[2])], "third word %q must come from contracts.WordSlugNouns", words[2])
		assert.NotEqual(t, wordStem(strings.ToLower(words[0])), wordStem(strings.ToLower(words[1])), "adverb and adjective must not share a stem in %q", title)
		assert.NotEqual(t, wordStem(strings.ToLower(words[1])), wordStem(strings.ToLower(words[2])), "adjective and noun must not share a stem in %q", title)
		assert.NotEqual(t, wordStem(strings.ToLower(words[0])), wordStem(strings.ToLower(words[2])), "adverb and noun must not share a stem in %q", title)

		sanitized, err := validate.SanitizeName(title)
		require.NoError(t, err, "title %q must pass validate.SanitizeName", title)
		assert.Equal(t, title, sanitized, "title %q must already be canonical", title)
		seenTitles[title] = true
	}
	assert.Greater(t, len(seenTitles), 150, "200 generated titles should have high variety")
}

func TestWordStem_MatchesRelatedDerivations(t *testing.T) {
	t.Parallel()

	relatedPairs := [][2]string{
		{"calmly", "calm"},
		{"happily", "happy"},
		{"gently", "gentle"},
		{"wholly", "whole"},
		{"truly", "true"},
		{"heroically", "heroic"},
		{"musically", "musical"},
		{"harmoniously", "harmonic"},
		{"harmoniously", "harmony"},
		{"melodically", "melody"},
		{"breezy", "breeze"},
		{"misty", "mist"},
		{"oaken", "oak"},
		{"rapid", "rapids"},
		{"sailing", "sail"},
	}
	for _, pair := range relatedPairs {
		assert.Equalf(t, wordStem(pair[0]), wordStem(pair[1]), "expected %q and %q to share a stem", pair[0], pair[1])
	}

	unrelatedPairs := [][2]string{
		{"calmly", "clear"},
		{"brightly", "breeze"},
		{"firm", "fir"},
		{"cleanly", "clear"},
	}
	for _, pair := range unrelatedPairs {
		assert.NotEqualf(t, wordStem(pair[0]), wordStem(pair[1]), "expected %q and %q to have distinct stems", pair[0], pair[1])
	}
}

func TestGenerateWith_RerollsOnSharedStemAndFallsBackSafely(t *testing.T) {
	t.Parallel()

	// Sequence forces "calmly" -> colliding "calm" -> re-rolled "breezy" ->
	// colliding "breeze" -> re-rolled "acorn".
	picks := []int{0, 0, 1, 0, 1}
	cursor := 0
	pick := func(n int) int {
		v := picks[cursor%len(picks)] % n
		cursor++
		return v
	}

	got := generateWith(
		[]string{"calmly", "boldly"},
		[]string{"calm", "breezy"},
		[]string{"breeze", "acorn"},
		pick,
	)
	assert.Equal(t, "Calmly Breezy Acorn", got)

	// When random retries keep colliding, linear scan finds the remaining valid entry.
	alwaysZero := func(int) int { return 0 }
	got = generateWith(
		[]string{"harmoniously"},
		[]string{"harmonic", "bright"},
		[]string{"harmony", "lantern"},
		alwaysZero,
	)
	assert.Equal(t, "Harmoniously Bright Lantern", got)

	// When every entry in a pool shares a stem, selection terminates cleanly.
	got = generateWith(
		[]string{"calmly"},
		[]string{"calm"},
		[]string{"acorn"},
		alwaysZero,
	)
	assert.Equal(t, "Calmly Calm Acorn", got)
}
