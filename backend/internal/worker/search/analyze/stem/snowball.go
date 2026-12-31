package stem

import "strings"

// Language IDs matching search_vocab_stems.lang in search.db.
const (
	LangEN = 1
	LangDE = 2
	LangES = 3
	LangFR = 4
	LangPT = 5
)

// LangStem pairs a language ID (1..5) with its computed stem.
type LangStem struct {
	Lang int
	Stem string
}

// StemAll computes stems across all 5 supported Latin-script languages
// (English, German, Spanish, French, Portuguese) for an indexable alphabetic
// vocabulary token. Hashes, hex strings, tokens containing digits, non-Latin
// words, or tokens longer than 40 runes return nil.
func StemAll(word string) []LangStem {
	if word == "" || len(word) > 80 {
		return nil
	}
	runes := []rune(word)
	if len(runes) < 3 || len(runes) > 40 {
		return nil
	}
	for _, r := range runes {
		if r < 'a' || r > 'z' {
			return nil
		}
	}
	if looksLikeHexHash(word) {
		return nil
	}
	candidates := []LangStem{
		{Lang: LangEN, Stem: English(word)},
		{Lang: LangDE, Stem: German(word)},
		{Lang: LangES, Stem: Spanish(word)},
		{Lang: LangFR, Stem: French(word)},
		{Lang: LangPT, Stem: Portuguese(word)},
	}
	out := make([]LangStem, 0, len(candidates))
	for _, c := range candidates {
		if len(c.Stem) >= 2 {
			out = append(out, c)
		}
	}
	return out
}

func looksLikeHexHash(word string) bool {
	if len(word) < 16 {
		return false
	}
	for i := 0; i < len(word); i++ {
		c := word[i]
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

// regionR1 returns the byte index of Snowball R1 (first non-vowel following a
// vowel) in an ASCII lowercase string, or len(word) if none exists.
func regionR1(word, vowels string) int {
	seenVowel := false
	for i := 0; i < len(word); i++ {
		isV := strings.IndexByte(vowels, word[i]) >= 0
		if isV {
			seenVowel = true
		} else if seenVowel {
			return i + 1
		}
	}
	return len(word)
}

func regionR2(word, vowels string) int {
	r1 := regionR1(word, vowels)
	if r1 >= len(word) {
		return len(word)
	}
	return r1 + regionR1(word[r1:], vowels)
}

func hasVowel(s, vowels string) bool {
	for i := 0; i < len(s); i++ {
		if strings.IndexByte(vowels, s[i]) >= 0 {
			return true
		}
	}
	return false
}
