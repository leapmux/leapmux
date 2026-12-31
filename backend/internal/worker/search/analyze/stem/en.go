package stem

import "strings"

const enVowels = "aeiouy"

// English applies a pure-Go Snowball (Porter2-aligned) English stemmer on an
// ASCII-folded lowercase word.
func English(word string) string {
	if len(word) <= 2 {
		return word
	}
	r1 := regionR1(word, enVowels)
	if strings.HasPrefix(word, "gener") || strings.HasPrefix(word, "commun") || strings.HasPrefix(word, "arsen") {
		for _, p := range []string{"gener", "commun", "arsen"} {
			if strings.HasPrefix(word, p) {
				r1 = len(p)
				break
			}
		}
	}
	r2 := len(word)
	if r1 < len(word) {
		r2 = r1 + regionR1(word[r1:], enVowels)
	}

	// Step 1a: plurals
	switch {
	case strings.HasSuffix(word, "sses"):
		word = word[:len(word)-2]
	case strings.HasSuffix(word, "ied") || strings.HasSuffix(word, "ies"):
		if len(word) > 4 {
			word = word[:len(word)-2]
		} else {
			word = word[:len(word)-1]
		}
	case strings.HasSuffix(word, "us") || strings.HasSuffix(word, "ss"):
	case strings.HasSuffix(word, "s") && len(word) > 2 && hasVowel(word[:len(word)-2], enVowels):
		word = word[:len(word)-1]
	}

	// Step 1b: -ed, -ing
	for _, suf := range []string{"eedly", "eed"} {
		if strings.HasSuffix(word, suf) {
			if len(word)-len(suf) >= r1 {
				word = word[:len(word)-len(suf)] + "ee"
			}
			goto step1c
		}
	}
	for _, suf := range []string{"ingly", "edly", "ing", "ed"} {
		if strings.HasSuffix(word, suf) {
			base := word[:len(word)-len(suf)]
			if hasVowel(base, enVowels) {
				word = base
				if strings.HasSuffix(word, "at") || strings.HasSuffix(word, "bl") || strings.HasSuffix(word, "iz") {
					word += "e"
				} else if endsDoubleConsonant(word) {
					word = word[:len(word)-1]
				} else if len(word) <= r1 && isShortSyllable(word) {
					word += "e"
				}
			}
			break
		}
	}

step1c:
	if len(word) > 2 && word[len(word)-1] == 'y' && strings.IndexByte(enVowels, word[len(word)-2]) < 0 {
		word = word[:len(word)-1] + "i"
	}

	// Step 2: derivational suffixes in R1
	step2 := [][2]string{
		{"ational", "ate"}, {"tional", "tion"}, {"enci", "ence"}, {"anci", "ance"},
		{"abli", "able"}, {"entli", "ent"}, {"izer", "ize"}, {"ization", "ize"},
		{"ation", "ate"}, {"ator", "ate"}, {"alism", "al"}, {"aliti", "al"},
		{"alli", "al"}, {"fulness", "ful"}, {"ousli", "ous"}, {"ousness", "ous"},
		{"iveness", "ive"}, {"iviti", "ive"}, {"biliti", "ble"}, {"bli", "ble"},
		{"fulli", "ful"}, {"lessli", "less"}, {"ogi", "og"},
	}
	for _, pair := range step2 {
		if strings.HasSuffix(word, pair[0]) {
			if len(word)-len(pair[0]) >= r1 {
				word = word[:len(word)-len(pair[0])] + pair[1]
			}
			break
		}
	}

	// Step 3: more derivational suffixes
	step3 := [][2]string{
		{"ational", "ate"}, {"tional", "tion"}, {"alize", "al"},
		{"icate", "ic"}, {"iciti", "ic"}, {"ical", "ic"},
		{"ful", ""}, {"ness", ""},
	}
	for _, pair := range step3 {
		if strings.HasSuffix(word, pair[0]) {
			if len(word)-len(pair[0]) >= r1 {
				word = word[:len(word)-len(pair[0])] + pair[1]
			}
			break
		}
	}
	if strings.HasSuffix(word, "ative") && len(word)-5 >= r2 {
		word = word[:len(word)-5]
	}

	// Step 4: R2 suffixes
	step4 := []string{
		"ement", "ance", "ence", "able", "ible", "ment", "ant", "ent",
		"ism", "ate", "iti", "ous", "ive", "ize", "al", "er", "ic",
	}
	for _, suf := range step4 {
		if strings.HasSuffix(word, suf) {
			if len(word)-len(suf) >= r2 {
				word = word[:len(word)-len(suf)]
			}
			goto step5
		}
	}
	if strings.HasSuffix(word, "ion") && len(word)-3 >= r2 && len(word) >= 4 {
		prev := word[len(word)-4]
		if prev == 's' || prev == 't' {
			word = word[:len(word)-3]
		}
	}

step5:
	if strings.HasSuffix(word, "e") {
		base := word[:len(word)-1]
		if len(base) >= r2 || (len(base) >= r1 && !isShortSyllable(base)) {
			word = base
		}
	} else if strings.HasSuffix(word, "ll") && len(word)-1 >= r2 {
		word = word[:len(word)-1]
	}
	return word
}

func endsDoubleConsonant(word string) bool {
	if len(word) < 2 {
		return false
	}
	a, b := word[len(word)-2], word[len(word)-1]
	if a != b {
		return false
	}
	switch b {
	case 'b', 'd', 'f', 'g', 'm', 'n', 'p', 'r', 't':
		return true
	default:
		return false
	}
}

func isShortSyllable(word string) bool {
	n := len(word)
	if n == 2 {
		return strings.IndexByte(enVowels, word[0]) >= 0 && strings.IndexByte(enVowels, word[1]) < 0
	}
	if n >= 3 {
		c1 := strings.IndexByte(enVowels, word[n-3]) < 0
		v := strings.IndexByte(enVowels, word[n-2]) >= 0
		c2 := strings.IndexByte(enVowels, word[n-1]) < 0 && word[n-1] != 'w' && word[n-1] != 'x' && word[n-1] != 'y'
		return c1 && v && c2
	}
	return false
}
