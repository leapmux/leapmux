package stem

import "strings"

const ptVowels = "aeiou"

// Portuguese applies a pure-Go Snowball Portuguese stemmer on an ASCII-folded
// lowercase word, normalizing Portuguese -ao/-oes/-aes nasal plurals cleanly
// (e.g. acao / acoes -> aca, conexao / conexoes -> conexa).
func Portuguese(word string) string {
	if len(word) <= 3 {
		return word
	}
	// Normalize nasal plural endings (-oes / -aes -> -ao) before suffix stripping
	// so singular "acao" and plural "acoes" always converge on the exact same stem.
	switch {
	case strings.HasSuffix(word, "oes") && len(word) > 4:
		word = word[:len(word)-3] + "ao"
	case strings.HasSuffix(word, "aes") && len(word) > 4:
		word = word[:len(word)-3] + "ao"
	}

	r1 := regionR1(word, ptVowels)
	r2 := regionR2(word, ptVowels)
	rv := spanishRV(word)

	// Step 1: standard derivational suffixes in R2
	r2Suffixes := []string{
		"amentos", "imentos", "amento", "imento",
		"acoes", "acao", "ucoes", "ucao",
		"idades", "adoras", "adores", "ancias", "encias",
		"adora", "antes", "ancia", "encia", "ismos", "istas",
		"ador", "ante", "idad", "idade", "ivas", "ivos", "ismo", "ista",
		"osas", "osos", "icas", "icos", "iva", "ivo", "osa", "oso", "ica", "ico",
		"avel", "ivel", "eza", "ezas",
	}
	for _, suf := range r2Suffixes {
		if strings.HasSuffix(word, suf) && len(word)-len(suf) >= r2 {
			if suf == "ucao" || suf == "ucoes" {
				word = word[:len(word)-len(suf)] + "u"
			} else {
				word = word[:len(word)-len(suf)]
			}
			return ptResidual(word, rv)
		}
	}
	if strings.HasSuffix(word, "mente") && len(word)-5 >= r2 {
		word = word[:len(word)-5]
		return ptResidual(word, rv)
	}

	// Step 2: verb suffixes in RV
	verbSuffixes := []string{
		"ariamos", "eriamos", "iriamos", "assemos", "essemos", "issemos",
		"avamos", "aramos", "eramos", "iramos",
		"ariam", "eriam", "iriam", "arias", "erias", "irias",
		"ando", "endo", "indo", "aram", "eram", "iram", "avam",
		"asse", "esse", "isse", "aste", "este", "iste",
		"amos", "emos", "imos", "ara", "era", "ira", "ava",
		"ar", "er", "ir",
	}
	for _, suf := range verbSuffixes {
		if strings.HasSuffix(word, suf) && len(word)-len(suf) >= rv {
			word = word[:len(word)-len(suf)]
			return ptResidual(word, rv)
		}
	}
	if strings.HasSuffix(word, "s") && len(word)-1 >= r1 && len(word) > 3 {
		word = word[:len(word)-1]
	}
	return ptResidual(word, rv)
}

func ptResidual(word string, rv int) string {
	for _, suf := range []string{"os", "as", "ao", "a", "o", "e"} {
		if strings.HasSuffix(word, suf) && len(word)-len(suf) >= rv && len(word)-len(suf) >= 2 {
			return word[:len(word)-len(suf)]
		}
	}
	return word
}
