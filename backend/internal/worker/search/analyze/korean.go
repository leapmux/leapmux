package analyze

import "strings"

// Common Korean nouns ending in syllables that coincide with particles/endings.
// Never strip these at query expansion time.
var koreanProtectedNouns = map[string]bool{
	"고양이": true,
	"바나나": true,
	"어머니": true,
	"아버지": true,
	"할머니": true,
	"아저씨": true,
	"데이터": true,
	"컴퓨터": true,
	"서버":  true,
	"토큰":  true,
	"오류":  true,
	"설정":  true,
	"연결":  true,
	"검색":  true,
	"파일":  true,
	"코드":  true,
	"기록":  true,
	"인덱스": true,
}

// Ordered longest-first Korean trailing particles (Josa) and common endings
// (Eomi) used ONLY for non-destructive Tier 3 query expansion.
var koreanTrailingParticles = []string{
	// Multi-syllable Josa / Eomi
	"에서는", "에서도", "에서만", "으로는", "으로도", "으로만",
	"에게는", "에게도", "한테는", "한테도", "로부터", "부터는", "까지는",
	"입니다", "합니다", "됩니다", "습니다", "ㅂ니다", "하세요", "했어요",
	"에서", "으로", "에게", "한테", "부터", "까지", "처럼", "보다", "마저", "조차",
	"하고", "이랑", "이면", "이나", "이며", "이고", "인지", "인가",
	// Single-syllable Josa
	"은", "는", "이", "가", "을", "를", "의", "에", "로", "와", "과", "도", "만", "께",
}

// KoreanParticleAlternatives returns non-destructive stripped root alternatives
// for a Korean Hangul query token (used at Tier 3 query expansion only; the
// full original token is always preserved at Tier 1/2).
//
// Protected nouns (such as "고양이" and "바나나") and short tokens where
// stripping would leave fewer than 2 Hangul syllables return nil.
func KoreanParticleAlternatives(token string) []string {
	cleaned := cleanNonASCIIToken(token)
	if cleaned == "" || koreanProtectedNouns[cleaned] {
		return nil
	}
	runes := []rune(cleaned)
	if len(runes) < 3 {
		return nil
	}
	for _, r := range runes {
		if classifyScript(r) != scriptHangul {
			return nil
		}
	}
	seen := make(map[string]struct{}, 2)
	var out []string
	for _, suf := range koreanTrailingParticles {
		if !strings.HasSuffix(cleaned, suf) {
			continue
		}
		root := strings.TrimSuffix(cleaned, suf)
		if len([]rune(root)) < 2 {
			continue
		}
		if _, dup := seen[root]; dup {
			continue
		}
		seen[root] = struct{}{}
		out = append(out, root)
		// Only emit the longest matching stripping plus at most one shorter root
		// to keep Tier 3 FTS5 expansion tight.
		if len(out) >= 2 {
			break
		}
	}
	return out
}
