package analyze

import "unicode"

type scriptKind uint8

const (
	scriptOther scriptKind = iota
	scriptLatin
	scriptDigit
	scriptHan
	scriptHiragana
	scriptKatakana
	scriptHangul
)

type scriptRun struct {
	kind scriptKind
	text string
}

func classifyScript(r rune) scriptKind {
	switch {
	case unicode.Is(unicode.Han, r) || r == '\u3005': // Ideographic iteration mark 々
		return scriptHan
	case unicode.Is(unicode.Hiragana, r):
		return scriptHiragana
	case unicode.Is(unicode.Katakana, r) || r == '\u30FC': // Katakana-Hiragana prolonged sound mark ー
		return scriptKatakana
	case unicode.Is(unicode.Hangul, r):
		return scriptHangul
	case r >= '0' && r <= '9':
		return scriptDigit
	case unicode.Is(unicode.Latin, r):
		return scriptLatin
	default:
		return scriptOther
	}
}

// splitScriptAndIdentifierRuns partitions text on script boundaries and
// punctuation while preserving intra-word French apostrophes (l'erreur) and
// Portuguese clitic hyphens (conectar-se) inside a single Latin run.
func splitScriptAndIdentifierRuns(text string) []scriptRun {
	runes := []rune(text)
	var runs []scriptRun
	n := len(runes)
	i := 0
	for i < n {
		k := classifyScript(runes[i])
		if k == scriptOther {
			i++
			continue
		}
		start := i
		i++
		for i < n {
			next := classifyScript(runes[i])
			if next == k {
				i++
				continue
			}
			// Keep digits attached inside a Latin alphanumeric identifier only when
			// followed by Latin or ending a code token (e.g. sha256, v2), while
			// still allowing SplitIdentifierParts to break letter<->digit boundaries.
			if k == scriptLatin && next == scriptDigit {
				i++
				continue
			}
			// Keep apostrophe inside French elision (l'erreur, qu'il).
			if k == scriptLatin && (runes[i] == '\'' || runes[i] == '\u2019') && i+1 < n && classifyScript(runes[i+1]) == scriptLatin && i-start <= 2 {
				i++
				continue
			}
			// Keep trailing hyphenated Portuguese clitic (conectar-se) when the segment after '-' is a known clitic.
			if k == scriptLatin && runes[i] == '-' && i+1 < n && classifyScript(runes[i+1]) == scriptLatin {
				if isPortugueseCliticAhead(runes, i) {
					i++
					continue
				}
			}
			break
		}
		runs = append(runs, scriptRun{kind: k, text: string(runes[start:i])})
	}
	return runs
}

func isPortugueseCliticAhead(runes []rune, hyphenIdx int) bool {
	end := hyphenIdx + 1
	for end < len(runes) && classifyScript(runes[end]) == scriptLatin {
		end++
	}
	if end < len(runes) && runes[end] == '-' {
		return false
	}
	candidate := "-" + string(runes[hyphenIdx+1:end])
	for _, clitic := range portugueseClitics {
		if len(candidate) == len(clitic) && equalFoldASCII(candidate, clitic) {
			return true
		}
	}
	return false
}

func equalFoldASCII(a, b string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := 0; i < len(a); i++ {
		ca, cb := a[i], b[i]
		if ca >= 'A' && ca <= 'Z' {
			ca += 'a' - 'A'
		}
		if cb >= 'A' && cb <= 'Z' {
			cb += 'a' - 'A'
		}
		if ca != cb {
			return false
		}
	}
	return true
}

// SplitIdentifierParts splits camelCase, PascalCase, acronym transitions
// (HTTPServer -> HTTP, Server; parseURL -> parse, URL), and letter/digit
// boundaries BEFORE case folding.
func SplitIdentifierParts(ident string) []string {
	runes := []rune(ident)
	if len(runes) == 0 {
		return nil
	}
	var parts []string
	start := 0
	for i := 1; i < len(runes); i++ {
		prev := runes[i-1]
		curr := runes[i]
		split := false
		switch {
		case unicode.IsLower(prev) && unicode.IsUpper(curr):
			// camelCase: retryDelay -> retry | Delay
			split = true
		case unicode.IsUpper(prev) && unicode.IsUpper(curr) && i+1 < len(runes) && unicode.IsLower(runes[i+1]):
			// Acronym boundary: HTTPServer -> HTTP | Server
			split = true
		case unicode.IsLetter(prev) && unicode.IsDigit(curr):
			split = true
		case unicode.IsDigit(prev) && unicode.IsLetter(curr):
			split = true
		}
		if split {
			parts = append(parts, string(runes[start:i]))
			start = i
		}
	}
	parts = append(parts, string(runes[start:]))
	return parts
}
