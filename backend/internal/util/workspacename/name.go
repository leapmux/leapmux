// Package workspacename generates human-readable three-word workspace titles
// from the shared cross-language word-slug pools in contracts/word-slugs.json.
package workspacename

import (
	"math/rand/v2"
	"strings"

	"github.com/leapmux/leapmux/generated/contracts"
)

const maxStemRetryAttempts = 16

func isASCIIVowel(b byte) bool {
	return b == 'a' || b == 'e' || b == 'i' || b == 'o' || b == 'u'
}

// wordStem normalizes an ASCII word from the slug pools to a coarse stem so
// generated slugs avoid echoing the same root across slots (for example
// "Calmly Calm", "Happily Happy", "Harmoniously Harmonic", or "Breezy Breeze").
func wordStem(word string) string {
	s := word
	switch {
	case strings.HasSuffix(s, "ically") && len(s) > 7:
		s = s[:len(s)-6]
	case strings.HasSuffix(s, "ily") && len(s) > 4:
		s = s[:len(s)-3]
	case strings.HasSuffix(s, "ly") && len(s) > 4:
		s = s[:len(s)-2]
	}

	switch {
	case strings.HasSuffix(s, "ical") && len(s) > 5:
		s = s[:len(s)-4]
	case strings.HasSuffix(s, "ing") && len(s) > 5:
		s = s[:len(s)-3]
	case strings.HasSuffix(s, "ous") && len(s) > 5:
		s = s[:len(s)-3]
	case strings.HasSuffix(s, "ic") && len(s) > 4:
		s = s[:len(s)-2]
	case strings.HasSuffix(s, "ed") && len(s) > 4:
		s = s[:len(s)-2]
	case strings.HasSuffix(s, "en") && len(s) > 4:
		s = s[:len(s)-2]
	case strings.HasSuffix(s, "le") && len(s) > 4 && !isASCIIVowel(s[len(s)-3]):
		s = s[:len(s)-2]
	case strings.HasSuffix(s, "y") && len(s) > 3:
		s = s[:len(s)-1]
	}

	if strings.HasSuffix(s, "s") && len(s) > 4 {
		s = s[:len(s)-1]
	}
	if strings.HasSuffix(s, "e") && len(s) > 3 {
		s = s[:len(s)-1]
	}
	if strings.HasSuffix(s, "i") && len(s) > 3 {
		s = s[:len(s)-1]
	}
	if len(s) >= 4 && s[len(s)-1] == s[len(s)-2] {
		s = s[:len(s)-1]
	}
	return s
}

func pickWithoutSharedStem(pool []string, usedStems map[string]bool, pickIndex func(int) int) string {
	if len(pool) == 0 {
		return ""
	}
	var lastIdx int
	for range maxStemRetryAttempts {
		lastIdx = pickIndex(len(pool))
		word := pool[lastIdx]
		if !usedStems[wordStem(word)] {
			return word
		}
	}
	for offset := 1; offset < len(pool); offset++ {
		word := pool[(lastIdx+offset)%len(pool)]
		if !usedStems[wordStem(word)] {
			return word
		}
	}
	return pool[lastIdx]
}

func titleCase(word string) string {
	if word == "" {
		return ""
	}
	return strings.ToUpper(word[:1]) + word[1:]
}

func generateWith(adverbs, adjectives, nouns []string, pickIndex func(int) int) string {
	usedStems := make(map[string]bool, 3)

	adv := pickWithoutSharedStem(adverbs, usedStems, pickIndex)
	if adv != "" {
		usedStems[wordStem(adv)] = true
	}
	adj := pickWithoutSharedStem(adjectives, usedStems, pickIndex)
	if adj != "" {
		usedStems[wordStem(adj)] = true
	}
	noun := pickWithoutSharedStem(nouns, usedStems, pickIndex)

	return titleCase(adv) + " " + titleCase(adj) + " " + titleCase(noun)
}

// Generate returns a random three-word Title Case workspace title of the form
// "<Adverb> <Adjective> <Noun>", drawn from contracts.WordSlugAdverbs,
// contracts.WordSlugAdjectives, and contracts.WordSlugNouns without repeating a
// word stem across slots.
func Generate() string {
	return generateWith(contracts.WordSlugAdverbs, contracts.WordSlugAdjectives, contracts.WordSlugNouns, rand.IntN)
}
