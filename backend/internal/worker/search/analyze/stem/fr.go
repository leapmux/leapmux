package stem

import "strings"

const frVowels = "aeiouy"

// French applies a pure-Go Snowball French stemmer on an ASCII-folded
// lowercase word.
func French(word string) string {
	if len(word) <= 3 {
		return word
	}
	r1 := regionR1(word, frVowels)
	r2 := regionR2(word, frVowels)
	rv := frenchRV(word)

	// Step 1: standard derivational suffixes
	r2Suffixes := []string{
		"issements", "issement", "atrices", "ateurs", "ations", "logies", "usions",
		"utions", "ences", "ements", "atrice", "ateur", "ation", "logie", "usion",
		"ution", "ence", "ement", "ances", "iqUes", "ismes", "ables", "istes",
		"ance", "ique", "isme", "able", "iste", "euses", "euse", "ites", "ite",
		"ives", "ifs", "ive", "if", "eux",
	}
	for _, suf := range r2Suffixes {
		suf = strings.ToLower(suf)
		if strings.HasSuffix(word, suf) && len(word)-len(suf) >= r2 {
			word = word[:len(word)-len(suf)]
			return frCleanup(word, rv)
		}
	}

	// Step 2: verb suffixes in RV
	verbSuffixes := []string{
		"issaient", "issantes", "iraient", "eraient", "assions", "issions",
		"issant", "issais", "issait", "issons", "issez", "irent", "eront", "erons",
		"aient", "asses", "erais", "erait", "irais", "irait", "ions", "erez", "irez",
		"ant", "ais", "ait", "ons", "ent", "ees", "ee", "er", "ir", "es", "ez",
	}
	for _, suf := range verbSuffixes {
		if strings.HasSuffix(word, suf) && len(word)-len(suf) >= rv {
			word = word[:len(word)-len(suf)]
			return frCleanup(word, rv)
		}
	}

	// Residual plural/feminine
	if strings.HasSuffix(word, "s") && len(word)-1 >= r1 && len(word) > 3 {
		prev := word[len(word)-2]
		if prev != 'a' && prev != 'i' && prev != 'o' && prev != 'u' && prev != 's' {
			word = word[:len(word)-1]
		}
	}
	return frCleanup(word, rv)
}

func frenchRV(word string) int {
	if len(word) < 3 {
		return len(word)
	}
	for _, p := range []string{"par", "col", "tap"} {
		if strings.HasPrefix(word, p) {
			return 3
		}
	}
	if strings.IndexByte(frVowels, word[0]) >= 0 && strings.IndexByte(frVowels, word[1]) >= 0 {
		return 3
	}
	for i := 1; i < len(word); i++ {
		if strings.IndexByte(frVowels, word[i]) >= 0 {
			return i + 1
		}
	}
	return len(word)
}

func frCleanup(word string, rv int) string {
	if strings.HasSuffix(word, "e") && len(word)-1 >= rv && len(word) > 3 {
		word = word[:len(word)-1]
	}
	if len(word) >= 3 {
		last := word[len(word)-1]
		if last == word[len(word)-2] && strings.IndexByte("nlmst", last) >= 0 {
			word = word[:len(word)-1]
		}
	}
	return word
}
