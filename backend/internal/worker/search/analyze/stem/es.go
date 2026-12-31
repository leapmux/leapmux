package stem

import "strings"

const esVowels = "aeiou"

// Spanish applies a pure-Go Snowball Spanish stemmer on an ASCII-folded
// lowercase word.
func Spanish(word string) string {
	if len(word) <= 3 {
		return word
	}
	r1 := regionR1(word, esVowels)
	r2 := regionR2(word, esVowels)
	rv := spanishRV(word)

	// Step 1: standard derivational suffixes in R2
	r2Suffixes := []string{
		"amientos", "imientos", "amiento", "imiento",
		"uciones", "aciones", "idades", "adoras", "adores", "ancias",
		"ucion", "acion", "adora", "antes", "ancia", "ismos", "ables", "ibles", "istas",
		"ador", "ante", "idad", "ivas", "ivos", "ismo", "able", "ible", "ista",
		"osas", "osos", "anza", "icas", "icos", "iva", "ivo", "osa", "oso", "ica", "ico",
	}
	for _, suf := range r2Suffixes {
		if strings.HasSuffix(word, suf) && len(word)-len(suf) >= r2 {
			if suf == "ucion" || suf == "uciones" {
				word = word[:len(word)-len(suf)] + "u"
			} else {
				word = word[:len(word)-len(suf)]
			}
			return esResidual(word, rv)
		}
	}
	if strings.HasSuffix(word, "mente") && len(word)-5 >= r2 {
		word = word[:len(word)-5]
		return esResidual(word, rv)
	}

	// Step 2: verb suffixes in RV
	verbSuffixes := []string{
		"ieramos", "iesemos", "ariamos", "eriamos", "iriamos",
		"abamos", "aramos", "asemos", "iremos", "aremos", "eremos",
		"ieron", "iendo", "iendo", "arian", "erian", "irian", "arias", "erias", "irias",
		"ando", "iendo", "aron", "aban", "aran", "asen", "iste", "amos", "emos", "imos",
		"aba", "ada", "ida", "ara", "era", "ira", "ase", "ese",
		"ar", "er", "ir", "as", "es", "is",
	}
	for _, suf := range verbSuffixes {
		if strings.HasSuffix(word, suf) && len(word)-len(suf) >= rv {
			word = word[:len(word)-len(suf)]
			return esResidual(word, rv)
		}
	}
	if strings.HasSuffix(word, "s") && len(word)-1 >= r1 && len(word) > 3 {
		word = word[:len(word)-1]
	}
	return esResidual(word, rv)
}

func spanishRV(word string) int {
	if len(word) < 3 {
		return len(word)
	}
	v1 := strings.IndexByte(esVowels, word[1]) >= 0
	if !v1 {
		for i := 2; i < len(word); i++ {
			if strings.IndexByte(esVowels, word[i]) >= 0 {
				return i + 1
			}
		}
		return len(word)
	}
	v0 := strings.IndexByte(esVowels, word[0]) >= 0
	if v0 && v1 {
		for i := 2; i < len(word); i++ {
			if strings.IndexByte(esVowels, word[i]) < 0 {
				return i + 1
			}
		}
		return len(word)
	}
	return 3
}

func esResidual(word string, rv int) string {
	for _, suf := range []string{"os", "a", "o", "e"} {
		if strings.HasSuffix(word, suf) && len(word)-len(suf) >= rv && len(word)-len(suf) >= 2 {
			return word[:len(word)-len(suf)]
		}
	}
	return word
}
