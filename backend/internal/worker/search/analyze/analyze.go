package analyze

import (
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/cases"
	"golang.org/x/text/unicode/norm"

	"github.com/leapmux/leapmux/internal/worker/search/analyze/stem"
)

// AnalyzerVersion is stored in search.db index_meta. Bump whenever tokenization
// changes in a way that requires rebuilding the disposable index.
const AnalyzerVersion = "1"

var (
	caseFolder           = cases.Fold()
	germanUmlautReplacer = strings.NewReplacer(
		"ä", "ae",
		"ö", "oe",
		"ü", "ue",
		"ß", "ss",
	)
)

// LangStem re-exports stem.LangStem for callers of package analyze.
type LangStem = stem.LangStem

// StemAll returns 5-language stems for an indexable alphabetic vocabulary word.
func StemAll(word string) []LangStem {
	return stem.StemAll(word)
}

// AnalyzeText converts arbitrary multilingual and code text into a
// space-separated string of normalized UTF-8 tokens suitable for direct
// insertion into SQLite FTS5 (`tokenize='ascii'`) and `search_vocab`.
// Every emitted token contains only ASCII `[a-z0-9]` or UTF-8 bytes >= 0x80.
func AnalyzeText(text string) string {
	tokens := Tokenize(text)
	if len(tokens) == 0 {
		return ""
	}
	return strings.Join(tokens, " ")
}

// Tokenize extracts normalized index tokens from text in order.
// It performs pre-fold identifier splitting, NFKC + Unicode case folding,
// Latin diacritic folding, German ß/umlaut dual forms, French elision and
// Portuguese clitic stripping, script-run segmentation, and CJK/Hangul
// overlapping bigrams + unigrams.
func Tokenize(text string) []string {
	if text == "" {
		return nil
	}
	if !utf8.ValidString(text) {
		text = strings.ToValidUTF8(text, " ")
	}
	// NFKC normalizes fullwidth ASCII/Katakana, compatibility forms, and ligatures
	// before identifier splitting so fullwidth "ＨＴＴＰＳｅｒｖｅｒ" splits cleanly too.
	nfkc := norm.NFKC.String(text)
	runs := splitScriptAndIdentifierRuns(nfkc)
	out := make([]string, 0, len(runs)*2)
	for _, run := range runs {
		switch run.kind {
		case scriptLatin:
			out = append(out, emitLatinTokens(run.text)...)
		case scriptDigit:
			if tok := cleanASCIIToken(run.text); tok != "" {
				out = append(out, tok)
			}
		case scriptHan, scriptHiragana, scriptKatakana:
			out = append(out, emitCJKTokens(run.text, false)...)
		case scriptHangul:
			out = append(out, emitCJKTokens(run.text, true)...)
		case scriptOther:
		}
	}
	return out
}

// TokenizeQuery produces ordered normalized query terms (without adding German
// dual forms inline as extra required AND tokens; per-term alternatives are
// provided by QueryTermAlternatives and TokenizeQueryWithAlternatives).
func TokenizeQuery(text string) []string {
	groups := TokenizeQueryWithAlternatives(text)
	if len(groups) == 0 {
		return nil
	}
	out := make([]string, len(groups))
	for i, g := range groups {
		out[i] = g[0]
	}
	return out
}

// QueryTermAlternatives returns query-time normalized alternative forms for a
// single raw token (currently German umlaut dual expansions such as prüfen ->
// pruefen after NFKC, French elision stripping, and Portuguese clitic
// stripping). The primary folded token is not repeated.
func QueryTermAlternatives(raw string) []string {
	if raw == "" {
		return nil
	}
	if !utf8.ValidString(raw) {
		raw = strings.ToValidUTF8(raw, " ")
	}
	nfkc := norm.NFKC.String(raw)
	base := stripFrenchElision(nfkc)
	base = stripPortugueseClitic(base)
	primary := foldLatinPrimary(base)
	if primary == "" {
		return nil
	}
	if expanded := expandGermanUmlauts(base); expanded != "" && expanded != primary {
		return []string{expanded}
	}
	return nil
}

// TokenizeQueryWithAlternatives produces ordered normalized query token groups.
// For each query token position, group[0] is the primary token (identical to
// TokenizeQuery) and group[1:] holds any query-time alternatives (such as
// German umlaut dual forms).
func TokenizeQueryWithAlternatives(text string) [][]string {
	if text == "" {
		return nil
	}
	if !utf8.ValidString(text) {
		text = strings.ToValidUTF8(text, " ")
	}
	nfkc := norm.NFKC.String(text)
	runs := splitScriptAndIdentifierRuns(nfkc)
	out := make([][]string, 0, len(runs)*2)
	for _, run := range runs {
		switch run.kind {
		case scriptLatin:
			base := stripFrenchElision(run.text)
			base = stripPortugueseClitic(base)
			primary := foldLatinPrimary(base)
			if primary != "" {
				group := []string{primary}
				if expanded := expandGermanUmlauts(base); expanded != "" && expanded != primary {
					group = append(group, expanded)
				}
				out = append(out, group)
			}
		case scriptDigit:
			if tok := cleanASCIIToken(run.text); tok != "" {
				out = append(out, []string{tok})
			}
		case scriptHan, scriptHiragana, scriptKatakana:
			for _, tok := range emitCJKQueryTokens(run.text) {
				out = append(out, []string{tok})
			}
		case scriptHangul:
			// Preserve the full Hangul word at Tier 1/2; KoreanParticleAlternatives
			// provides stripped roots at Tier 3 without ever dropping real nouns.
			cleaned := cleanNonASCIIToken(run.text)
			if cleaned != "" {
				out = append(out, []string{cleaned})
			}
		case scriptOther:
		}
	}
	return out
}

// DistinctVocabTerms returns sorted deduplicated vocabulary terms from text
// eligible for search_vocab (skipping single-rune CJK bigrams noise only where
// needed while keeping every searchable token).
func DistinctVocabTerms(text string) []string {
	tokens := Tokenize(text)
	if len(tokens) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(tokens))
	out := make([]string, 0, len(tokens))
	for _, tok := range tokens {
		if len(tok) == 0 || len(tok) > 128 {
			continue
		}
		if _, ok := seen[tok]; ok {
			continue
		}
		seen[tok] = struct{}{}
		out = append(out, tok)
	}
	slices.Sort(out)
	return out
}

// IsCJKOrHangul reports whether s contains any Han, Hiragana, Katakana, or Hangul rune.
func IsCJKOrHangul(s string) bool {
	for _, r := range s {
		if classifyScript(r) >= scriptHan {
			return true
		}
	}
	return false
}

// FoldLatinPrimary folds a Latin word (NFKC, case-fold, strip diacritics, ß->ss).
func FoldLatinPrimary(raw string) string {
	return foldLatinPrimary(norm.NFKC.String(raw))
}

func emitLatinTokens(raw string) []string {
	// Handle French elisions (l'erreur -> erreur) and Portuguese clitics (conectar-se -> conectar).
	base := stripFrenchElision(raw)
	base = stripPortugueseClitic(base)

	var out []string
	// Emit identifier sub-parts (pre-fold camelCase/PascalCase) as well as the
	// folded full identifier when split into multiple parts.
	parts := SplitIdentifierParts(base)
	if len(parts) > 1 {
		for _, part := range parts {
			out = append(out, foldLatinWithGermanDual(part)...)
		}
		out = append(out, foldLatinWithGermanDual(base)...)
		return out
	}
	return foldLatinWithGermanDual(base)
}

func foldLatinWithGermanDual(word string) []string {
	primary := foldLatinPrimary(word)
	if primary == "" {
		return nil
	}
	out := []string{primary}
	if expanded := expandGermanUmlauts(word); expanded != "" && expanded != primary {
		out = append(out, expanded)
	}
	return out
}

func foldLatinPrimary(word string) string {
	if isASCII(word) {
		return cleanASCIIToken(word)
	}
	folded := caseFolder.String(word)
	// German ß folds to "ss" under cases.Fold, handle explicitly too for safety.
	folded = strings.ReplaceAll(folded, "ß", "ss")
	decomposed := norm.NFD.String(folded)
	var b strings.Builder
	b.Grow(len(decomposed))
	for _, r := range decomposed {
		if unicode.Is(unicode.Mn, r) {
			continue
		}
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func expandGermanUmlauts(word string) string {
	if isASCII(word) {
		return ""
	}
	lower := strings.ToLower(word)
	if !strings.ContainsAny(lower, "äöü") {
		return ""
	}
	return foldLatinPrimary(germanUmlautReplacer.Replace(lower))
}

func stripFrenchElision(word string) string {
	lower := strings.ToLower(word)
	for _, sep := range []string{"'", "\u2019"} {
		if idx := strings.Index(lower, sep); idx > 0 && idx <= 2 {
			prefix := lower[:idx]
			switch prefix {
			case "l", "d", "c", "j", "m", "n", "s", "t", "qu":
				rest := word[idx+len(sep):]
				if len(rest) >= 2 {
					return rest
				}
			}
		}
	}
	return word
}

var portugueseClitics = []string{
	"-me", "-te", "-se", "-nos", "-vos", "-lhe", "-lhes",
	"-lo", "-la", "-los", "-las", "-no", "-na", "-nos", "-nas",
	"-o", "-a", "-os", "-as",
}

func stripPortugueseClitic(word string) string {
	lower := strings.ToLower(word)
	for _, clitic := range portugueseClitics {
		if strings.HasSuffix(lower, clitic) && len(word)-len(clitic) >= 3 {
			return word[:len(word)-len(clitic)]
		}
	}
	return word
}

func cleanASCIIToken(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		} else if r >= 'A' && r <= 'Z' {
			b.WriteRune(r + ('a' - 'A'))
		}
	}
	return b.String()
}

func cleanNonASCIIToken(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		if r >= 0x80 && !unicode.IsSpace(r) && !unicode.IsPunct(r) && !unicode.IsSymbol(r) && !unicode.IsControl(r) {
			b.WriteRune(r)
		}
	}
	return b.String()
}
