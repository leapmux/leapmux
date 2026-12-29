package memory

import (
	"cmp"
	"math"
	"slices"
	"strings"
	"unicode"
)

const (
	tidySimilarMinScore = 0.3
	tidyLatinStemRunes  = 6
	tidyKoreanStemRunes = 2
)

var englishStopWords = map[string]bool{
	"about": true, "after": true, "all": true, "also": true, "and": true, "any": true, "are": true,
	"because": true, "been": true, "before": true, "being": true, "between": true, "both": true, "but": true,
	"can": true, "could": true, "did": true, "does": true, "doing": true, "done": true, "each": true,
	"for": true, "from": true, "had": true, "has": true, "have": true, "here": true, "how": true,
	"into": true, "its": true, "just": true, "like": true, "may": true, "more": true, "most": true,
	"must": true, "not": true, "now": true, "off": true, "one": true, "only": true, "other": true,
	"our": true, "out": true, "over": true, "same": true, "should": true, "some": true, "such": true,
	"than": true, "that": true, "the": true, "their": true, "them": true, "then": true, "there": true,
	"these": true, "they": true, "this": true, "those": true, "through": true, "too": true, "under": true,
	"use": true, "used": true, "uses": true, "using": true, "very": true, "was": true, "were": true,
	"what": true, "when": true, "where": true, "which": true, "while": true, "who": true, "why": true,
	"will": true, "with": true, "without": true, "would": true, "you": true, "your": true,
}

// Similar returns at most TidySimilarPerEntry (3) non-workspace entries that look similar to entry,
// ranked by IDF-weighted token overlap divided by the weight of the shorter entry.
func Similar(m *Model, entry Version) []Version {
	return newSimilarIndex(m).forEntry(entry)
}

// similarIndex precomputes tokens, IDF weights, and entry sums across all non-workspace entries
// once so TidyPage avoids O(k * N) re-tokenization.
type similarIndex struct {
	entries []Version
	tokens  []map[string]struct{}
	weights []float64
	df      map[string]int
	idf     map[string]float64
	byID    map[string]int
}

func newSimilarIndex(m *Model) *similarIndex {
	idx := &similarIndex{
		df:   map[string]int{},
		byID: map[string]int{},
	}
	for _, v := range m.entries {
		level, ok := LevelOf(v.Entry().GetLevel())
		if !ok || level.Kind == LevelWorkspace {
			continue
		}
		toks := tidyTokens(v.Entry().GetTitle() + "\n" + v.Entry().GetText())
		for tok := range toks {
			idx.df[tok]++
		}
		idx.byID[v.ID()] = len(idx.entries)
		idx.entries = append(idx.entries, v)
		idx.tokens = append(idx.tokens, toks)
	}
	totalDocs := len(idx.entries)
	idx.idf = make(map[string]float64, len(idx.df))
	for tok, count := range idx.df {
		idx.idf[tok] = math.Log(float64(totalDocs+1)/float64(count+1)) + 1.0
	}
	idx.weights = make([]float64, totalDocs)
	for i, toks := range idx.tokens {
		sum := 0.0
		for tok := range toks {
			sum += idx.idf[tok]
		}
		idx.weights[i] = sum
	}
	return idx
}

func (idx *similarIndex) weight(tok string) float64 {
	if w, ok := idx.idf[tok]; ok {
		return w
	}
	return math.Log(float64(len(idx.entries)+1)) + 1.0
}

func (idx *similarIndex) forEntry(entry Version) []Version {
	if len(idx.entries) == 0 {
		return nil
	}
	var targetTokens map[string]struct{}
	var targetWeight float64
	if pos, ok := idx.byID[entry.ID()]; ok {
		targetTokens = idx.tokens[pos]
		targetWeight = idx.weights[pos]
	} else {
		targetTokens = tidyTokens(entry.Entry().GetTitle() + "\n" + entry.Entry().GetText())
		for tok := range targetTokens {
			targetWeight += idx.weight(tok)
		}
	}
	if len(targetTokens) == 0 || targetWeight == 0 {
		return nil
	}

	type scored struct {
		v     Version
		score float64
	}
	var matches []scored
	for i, other := range idx.entries {
		if other.ID() == entry.ID() {
			continue
		}
		otherWeight := idx.weights[i]
		if otherWeight == 0 {
			continue
		}
		otherTokens := idx.tokens[i]
		shared := 0.0
		if len(targetTokens) <= len(otherTokens) {
			for tok := range targetTokens {
				if _, ok := otherTokens[tok]; ok {
					shared += idx.weight(tok)
				}
			}
		} else {
			for tok := range otherTokens {
				if _, ok := targetTokens[tok]; ok {
					shared += idx.weight(tok)
				}
			}
		}
		score := shared / min(targetWeight, otherWeight)
		if score >= tidySimilarMinScore {
			matches = append(matches, scored{v: other, score: score})
		}
	}
	slices.SortFunc(matches, func(a, b scored) int {
		if a.score != b.score {
			if a.score > b.score {
				return -1
			}
			return 1
		}
		return cmp.Compare(a.v.ID(), b.v.ID())
	})
	if len(matches) > TidySimilarPerEntry {
		matches = matches[:TidySimilarPerEntry]
	}
	out := make([]Version, len(matches))
	for i, match := range matches {
		out[i] = match.v
	}
	return out
}

func tidyTokens(text string) map[string]struct{} {
	tokens := map[string]struct{}{}
	runes := []rune(text)
	for i := 0; i < len(runes); {
		r := runes[i]
		switch {
		case isHangulSyllable(r):
			j := i + 1
			for j < len(runes) && isHangulSyllable(runes[j]) {
				j++
			}
			word := runes[i:j]
			if len(word) > tidyKoreanStemRunes {
				word = word[:tidyKoreanStemRunes]
			}
			tokens[string(word)] = struct{}{}
			i = j
		case isCJKOrKana(r):
			j := i + 1
			for j < len(runes) && isCJKOrKana(runes[j]) {
				j++
			}
			seq := runes[i:j]
			if len(seq) == 1 {
				tokens[string(seq)] = struct{}{}
			} else {
				for k := 0; k+1 < len(seq); k++ {
					tokens[string(seq[k:k+2])] = struct{}{}
				}
			}
			i = j
		case unicode.IsLetter(r) || unicode.IsDigit(r):
			j := i + 1
			for j < len(runes) && (unicode.IsLetter(runes[j]) || unicode.IsDigit(runes[j])) && !isHangulSyllable(runes[j]) && !isCJKOrKana(runes[j]) {
				j++
			}
			word := strings.ToLower(string(runes[i:j]))
			wRunes := []rune(word)
			if len(wRunes) >= 2 && !englishStopWords[word] {
				if len(wRunes) > tidyLatinStemRunes {
					word = string(wRunes[:tidyLatinStemRunes])
				}
				tokens[word] = struct{}{}
			}
			i = j
		default:
			i++
		}
	}
	return tokens
}

func isHangulSyllable(r rune) bool {
	return r >= 0xAC00 && r <= 0xD7A3
}

func isCJKOrKana(r rune) bool {
	return unicode.Is(unicode.Han, r) || unicode.Is(unicode.Hiragana, r) || unicode.Is(unicode.Katakana, r)
}
