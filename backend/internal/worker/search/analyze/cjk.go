package analyze

// emitCJKTokens emits overlapping bigrams (and the whole token for Hangul
// words, plus single-rune unigrams for 1-char runs) so CJK/Japanese/Korean
// searches match both short 2-char words and longer substrings with zero
// morphological dictionary overhead.
func emitCJKTokens(run string, isHangul bool) []string {
	cleaned := cleanNonASCIIToken(run)
	runes := []rune(cleaned)
	n := len(runes)
	if n == 0 {
		return nil
	}
	if n == 1 {
		return []string{cleaned}
	}
	if isHangul && n == 2 {
		return []string{cleaned}
	}
	out := make([]string, 0, n+1)
	if isHangul {
		// Always emit the full Hangul word intact so exact words like "고양이"
		// and "바나나" remain intact in search_fts and search_vocab.
		out = append(out, cleaned)
	}
	for i := 0; i+1 < n; i++ {
		out = append(out, string(runes[i:i+2]))
	}
	// Also keep full short Han/Kana compounds (<= 6 runes) in vocab for exact boosts.
	if !isHangul && n >= 3 && n <= 6 {
		out = append(out, cleaned)
	}
	return out
}

// emitCJKQueryTokens produces ordered bigrams (or single rune) for a Han/Kana
// query run so FTS5 phrase queries match contiguous substrings in order.
func emitCJKQueryTokens(run string) []string {
	cleaned := cleanNonASCIIToken(run)
	runes := []rune(cleaned)
	n := len(runes)
	if n == 0 {
		return nil
	}
	if n == 1 {
		return []string{cleaned}
	}
	out := make([]string, 0, n-1)
	for i := 0; i+1 < n; i++ {
		out = append(out, string(runes[i:i+2]))
	}
	return out
}

// CJKBigramTokens emits strictly overlapping 2-rune CJK/Hangul bigrams from
// text (used by search-code.db's file_cjk_bigrams companion table).
func CJKBigramTokens(text string) []string {
	var out []string
	var buf []rune
	flush := func() {
		if len(buf) >= 2 {
			for i := 0; i+1 < len(buf); i++ {
				out = append(out, string(buf[i:i+2]))
			}
		}
		buf = buf[:0]
	}
	for _, r := range text {
		if classifyScript(r) >= scriptHan {
			buf = append(buf, r)
		} else {
			flush()
		}
	}
	flush()
	return out
}
