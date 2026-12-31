package stem

import "strings"

const deVowels = "aeiouy"

// German applies a pure-Go Snowball German stemmer on an ASCII-folded
// lowercase word (umlauts/ß already folded by the analyzer).
func German(word string) string {
	if len(word) <= 3 {
		return word
	}
	r1 := regionR1(word, deVowels)
	if r1 < 3 {
		r1 = min(3, len(word))
	}
	r2 := regionR2(word, deVowels)

	// Step 1: noun/adjective inflectional suffixes in R1
	for _, suf := range []string{"ern", "em", "er", "en", "es", "e"} {
		if strings.HasSuffix(word, suf) && len(word)-len(suf) >= r1 {
			word = word[:len(word)-len(suf)]
			if strings.HasSuffix(word, "niss") {
				word = word[:len(word)-1]
			}
			goto step2
		}
	}
	if strings.HasSuffix(word, "s") && len(word)-1 >= r1 && len(word) >= 2 {
		if strings.IndexByte("bdfghklmnrt", word[len(word)-2]) >= 0 {
			word = word[:len(word)-1]
		}
	}

step2:
	for _, suf := range []string{"est", "er", "en"} {
		if strings.HasSuffix(word, suf) && len(word)-len(suf) >= r1 {
			word = word[:len(word)-len(suf)]
			goto step3
		}
	}
	if strings.HasSuffix(word, "st") && len(word)-2 >= r1 && len(word) >= 6 {
		if strings.IndexByte("bdfghklmnt", word[len(word)-3]) >= 0 {
			word = word[:len(word)-2]
		}
	}

step3:
	for _, suf := range []string{"isch", "lich", "heit", "keit", "ung", "end", "ig", "ik"} {
		if strings.HasSuffix(word, suf) && len(word)-len(suf) >= r2 {
			if (suf == "ig" || suf == "ik" || suf == "isch") && len(word)-len(suf) > 0 && word[len(word)-len(suf)-1] == 'e' {
				continue
			}
			word = word[:len(word)-len(suf)]
			if (suf == "ung" || suf == "end") && strings.HasSuffix(word, "ig") && len(word)-2 >= r2 {
				if len(word) < 3 || word[len(word)-3] != 'e' {
					word = word[:len(word)-2]
				}
			}
			break
		}
	}
	return word
}
