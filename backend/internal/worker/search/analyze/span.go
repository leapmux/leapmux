package analyze

import (
	"cmp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// IsWordRune reports whether r is a Unicode letter, digit, or underscore.
func IsWordRune(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_'
}

// IsWordBoundary reports whether byte span [start, end) in s sits on Unicode
// word boundaries on both sides.
func IsWordBoundary(s string, start, end int) bool {
	if start > 0 {
		r, _ := utf8.DecodeLastRuneInString(s[:start])
		if IsWordRune(r) {
			return false
		}
	}
	if end < len(s) {
		r, _ := utf8.DecodeRuneInString(s[end:])
		if IsWordRune(r) {
			return false
		}
	}
	return true
}

// FindLiteralSpan returns the first exact UTF-8 byte span [start, end) of
// needle in text, or (-1, -1) if not found. When caseSensitive is false, it
// preserves exact original UTF-8 byte offsets even when case folding changes
// byte length (for example Turkish 'İ' U+0130 or Kelvin 'K' U+212A).
func FindLiteralSpan(text, needle string, caseSensitive, wholeWord bool) (int, int) {
	foundStart, foundEnd := -1, -1
	ForEachLiteralSpan(text, needle, caseSensitive, wholeWord, func(start, end int) bool {
		foundStart, foundEnd = start, end
		return false
	})
	return foundStart, foundEnd
}

// ForEachLiteralSpan invokes fn for each non-overlapping occurrence of needle
// in text with exact original UTF-8 byte offsets [start, end). Iteration stops
// early when fn returns false.
func ForEachLiteralSpan(text, needle string, caseSensitive, wholeWord bool, fn func(start, end int) bool) {
	if needle == "" || text == "" {
		return
	}
	if caseSensitive {
		forEachExactSpan(text, text, needle, wholeWord, fn)
		return
	}
	if isASCII(text) && isASCII(needle) {
		forEachExactSpan(text, asciiToLower(text), asciiToLower(needle), wholeWord, fn)
		return
	}

	lowNeedle := strings.ToLower(needle)
	if lowNeedle == "" {
		return
	}

	// Build lowered text while recording exact original byte offsets at every
	// lowered rune boundary so strings.Index matches map cleanly back to text.
	var lowBuf strings.Builder
	lowBuf.Grow(len(text))
	type runeSpan struct {
		lowStart  int
		lowEnd    int
		origStart int
		origEnd   int
	}
	spans := make([]runeSpan, 0, len(text))
	for origStart := 0; origStart < len(text); {
		r, w := utf8.DecodeRuneInString(text[origStart:])
		if w <= 0 {
			w = 1
		}
		lowStart := lowBuf.Len()
		if r < utf8.RuneSelf {
			if r >= 'A' && r <= 'Z' {
				lowBuf.WriteByte(byte(r + ('a' - 'A')))
			} else {
				lowBuf.WriteByte(byte(r))
			}
		} else if r == utf8.RuneError && w == 1 {
			// Preserve an invalid UTF-8 byte as-is so subsequent byte offsets stay aligned.
			lowBuf.WriteByte(text[origStart])
		} else {
			lowBuf.WriteString(strings.ToLower(text[origStart : origStart+w]))
		}
		lowEnd := lowBuf.Len()
		spans = append(spans, runeSpan{
			lowStart:  lowStart,
			lowEnd:    lowEnd,
			origStart: origStart,
			origEnd:   origStart + w,
		})
		origStart += w
	}
	lowText := lowBuf.String()

	pos := 0
	for pos <= len(lowText)-len(lowNeedle) {
		idx := strings.Index(lowText[pos:], lowNeedle)
		if idx < 0 {
			return
		}
		mStart := pos + idx
		mEnd := mStart + len(lowNeedle)
		origStart := -1
		if si, ok := slices.BinarySearchFunc(spans, mStart, func(sp runeSpan, target int) int {
			return cmp.Compare(sp.lowStart, target)
		}); ok {
			origStart = spans[si].origStart
		}
		origEnd := -1
		if ei, ok := slices.BinarySearchFunc(spans, mEnd, func(sp runeSpan, target int) int {
			return cmp.Compare(sp.lowEnd, target)
		}); ok {
			origEnd = spans[ei].origEnd
		}
		if origStart >= 0 && origEnd >= origStart && (!wholeWord || IsWordBoundary(text, origStart, origEnd)) {
			if !fn(origStart, origEnd) {
				return
			}
			pos = mEnd
			continue
		}
		_, w := utf8.DecodeRuneInString(lowText[mStart:])
		if w <= 0 {
			w = 1
		}
		pos = mStart + w
	}
}

func forEachExactSpan(origText, searchText, needle string, wholeWord bool, fn func(start, end int) bool) {
	pos := 0
	for pos <= len(searchText)-len(needle) {
		idx := strings.Index(searchText[pos:], needle)
		if idx < 0 {
			return
		}
		start := pos + idx
		end := start + len(needle)
		if !wholeWord || IsWordBoundary(origText, start, end) {
			if !fn(start, end) {
				return
			}
			pos = end
			continue
		}
		_, w := utf8.DecodeRuneInString(searchText[start:])
		if w <= 0 {
			w = 1
		}
		pos = start + w
	}
}

func isASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= utf8.RuneSelf {
			return false
		}
	}
	return true
}

func asciiToLower(s string) string {
	hasUpper := false
	for i := 0; i < len(s); i++ {
		if s[i] >= 'A' && s[i] <= 'Z' {
			hasUpper = true
			break
		}
	}
	if !hasUpper {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= 'A' && c <= 'Z' {
			c += 'a' - 'A'
		}
		b.WriteByte(c)
	}
	return b.String()
}
