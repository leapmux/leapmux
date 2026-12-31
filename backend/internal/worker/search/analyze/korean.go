package analyze

import (
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"
)

// Common Korean nouns ending in syllables that coincide with particles/endings.
// Never strip these at query expansion time.
var koreanProtectedNouns = map[string]bool{
	"고양이":    true,
	"바나나":    true,
	"어머니":    true,
	"아버지":    true,
	"할머니":    true,
	"아저씨":    true,
	"이야기":    true,
	"카메라":    true,
	"시나리오":   true,
	"히어로":    true,
	"워크플로":   true,
	"마이크로":   true,
	"매크로":    true,
	"데이터":    true,
	"데이터베이스": true,
	"컴퓨터":    true,
	"서버":     true,
	"토큰":     true,
	"오류":     true,
	"설정":     true,
	"연결":     true,
	"검색":     true,
	"파일":     true,
	"코드":     true,
	"기록":     true,
	"인덱스":    true,
	"메모리":    true,
	"터미널":    true,
	"아티팩트":   true,
	"워크스페이스": true,
}

type batchimRule uint8

const (
	batchimAny batchimRule = iota
	batchimRequired
	batchimVowel
	batchimNonRieul
	batchimVowelOrRieul
)

type koreanSuffix struct {
	text string
	rule batchimRule
}

// Ordered longest-first Korean trailing particles (Josa) and common predicate
// endings (Eomi) with final-consonant (batchim / jongseong) phonology rules,
// used ONLY for non-destructive Tier 3 query expansion and snippet matching.
var koreanTrailingSuffixes = []koreanSuffix{
	// 4-syllable particles/endings
	{"이야말로", batchimRequired},
	{"하였습니다", batchimAny},
	// 3-syllable particles/endings
	{"에서는", batchimAny},
	{"에서도", batchimAny},
	{"에서만", batchimAny},
	{"에서의", batchimAny},
	{"에서부터", batchimAny},
	{"으로는", batchimNonRieul},
	{"으로도", batchimNonRieul},
	{"으로만", batchimNonRieul},
	{"으로의", batchimNonRieul},
	{"으로서", batchimNonRieul},
	{"으로써", batchimNonRieul},
	{"으로부터", batchimNonRieul},
	{"에게는", batchimAny},
	{"에게도", batchimAny},
	{"에게서", batchimAny},
	{"에게의", batchimAny},
	{"한테는", batchimAny},
	{"한테도", batchimAny},
	{"한테서", batchimAny},
	{"께서는", batchimAny},
	{"로부터", batchimVowelOrRieul},
	{"부터는", batchimAny},
	{"부터도", batchimAny},
	{"부터의", batchimAny},
	{"까지는", batchimAny},
	{"까지도", batchimAny},
	{"까지의", batchimAny},
	{"은커녕", batchimRequired},
	{"는커녕", batchimVowel},
	{"야말로", batchimVowel},
	{"이든지", batchimRequired},
	{"이라는", batchimRequired},
	{"이라고", batchimRequired},
	{"이라면", batchimRequired},
	{"이라며", batchimRequired},
	{"이라도", batchimRequired},
	{"이나마", batchimRequired},
	{"이었다", batchimRequired},
	{"이에요", batchimRequired},
	{"입니다", batchimAny},
	{"합니다", batchimAny},
	{"됩니다", batchimAny},
	{"했습니다", batchimAny},
	{"됐습니다", batchimAny},
	{"습니다", batchimAny},
	{"ㅂ니다", batchimVowel},
	{"하세요", batchimAny},
	{"했어요", batchimAny},
	{"됐어요", batchimAny},
	// 2-syllable particles/endings
	{"에서", batchimAny},
	{"에선", batchimAny},
	{"으로", batchimNonRieul},
	{"으론", batchimNonRieul},
	{"로는", batchimVowelOrRieul},
	{"로도", batchimVowelOrRieul},
	{"로만", batchimVowelOrRieul},
	{"로의", batchimVowelOrRieul},
	{"로서", batchimVowelOrRieul},
	{"로써", batchimVowelOrRieul},
	{"에게", batchimAny},
	{"에겐", batchimAny},
	{"한테", batchimAny},
	{"한텐", batchimAny},
	{"께서", batchimAny},
	{"부터", batchimAny},
	{"까지", batchimAny},
	{"처럼", batchimAny},
	{"보다", batchimAny},
	{"마저", batchimAny},
	{"조차", batchimAny},
	{"밖에", batchimAny},
	{"만큼", batchimAny},
	{"대로", batchimAny},
	{"마다", batchimAny},
	{"뿐만", batchimAny},
	{"커녕", batchimAny},
	{"과의", batchimRequired},
	{"와의", batchimVowel},
	{"만의", batchimAny},
	{"도의", batchimAny},
	{"하고", batchimAny},
	{"이랑", batchimRequired},
	{"이면", batchimRequired},
	{"이나", batchimRequired},
	{"이며", batchimRequired},
	{"이고", batchimRequired},
	{"이다", batchimRequired},
	{"이란", batchimRequired},
	{"이든", batchimRequired},
	{"이야", batchimRequired},
	{"라는", batchimVowel},
	{"라고", batchimVowel},
	{"라면", batchimVowel},
	{"라며", batchimVowel},
	{"라도", batchimVowel},
	{"나마", batchimVowel},
	{"든지", batchimVowel},
	{"였다", batchimVowel},
	{"예요", batchimVowel},
	{"인지", batchimAny},
	{"인가", batchimAny},
	{"하는", batchimAny},
	{"되는", batchimAny},
	{"했다", batchimAny},
	{"됐다", batchimAny},
	{"한다", batchimAny},
	{"된다", batchimAny},
	{"해요", batchimAny},
	{"돼요", batchimAny},
	// 1-syllable particles
	{"은", batchimRequired},
	{"는", batchimVowel},
	{"이", batchimRequired},
	{"가", batchimVowel},
	{"을", batchimRequired},
	{"를", batchimVowel},
	{"의", batchimAny},
	{"에", batchimAny},
	{"로", batchimVowelOrRieul},
	{"론", batchimVowelOrRieul},
	{"와", batchimVowel},
	{"과", batchimRequired},
	{"도", batchimAny},
	{"만", batchimAny},
	{"께", batchimAny},
	{"랑", batchimVowel},
	{"란", batchimVowel},
	{"든", batchimVowel},
	{"뿐", batchimAny},
	{"서", batchimAny},
}

// Lookup map for exact Korean particles when attached directly to a non-Hangul
// prefix (such as "API를", "PR에서", "JSON으로", "v2로").
var koreanStandaloneParticles map[string]struct{}

func init() {
	koreanStandaloneParticles = make(map[string]struct{}, len(koreanTrailingSuffixes))
	for _, suf := range koreanTrailingSuffixes {
		koreanStandaloneParticles[suf.text] = struct{}{}
	}
}

// IsPureHangul reports whether s is non-empty and consists solely of Hangul runes.
func IsPureHangul(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if classifyScript(r) != scriptHangul {
			return false
		}
	}
	return true
}

// matchBatchimRule checks Korean final-consonant (jongseong) compatibility on
// the last syllable of root. Non-syllable Hangul Jamo default to permissive.
func matchBatchimRule(root string, rule batchimRule) bool {
	if rule == batchimAny {
		return true
	}
	r, _ := utf8.DecodeLastRuneInString(root)
	if r < 0xAC00 || r > 0xD7A3 {
		return true
	}
	jong := (r - 0xAC00) % 28
	switch rule {
	case batchimRequired:
		return jong != 0
	case batchimVowel:
		return jong == 0
	case batchimNonRieul:
		return jong != 0 && jong != 8
	case batchimVowelOrRieul:
		return jong == 0 || jong == 8
	default:
		return true
	}
}

// KoreanParticleAlternatives returns non-destructive stripped root alternatives
// for a Korean Hangul or mixed-script+Hangul query token (used at Tier 3 query
// expansion and snippet matching only; the full original token is always
// preserved at Tier 1/2).
//
// Protected nouns (such as "고양이" and "바나나") and short pure-Hangul tokens
// where stripping would leave fewer than 2 Hangul syllables return nil.
// Mixed tokens like "API를", "PR에서", and "JWT토큰을" yield ["API"], ["PR"],
// and ["JWT토큰"].
func KoreanParticleAlternatives(token string) []string {
	if token == "" {
		return nil
	}
	if !utf8.ValidString(token) {
		token = strings.ToValidUTF8(token, " ")
	}
	nfkc := strings.TrimSpace(norm.NFKC.String(token))
	if nfkc == "" {
		return nil
	}
	// Strip surrounding punctuation only, keeping inner ASCII/Han/Hangul intact.
	trimmed := strings.TrimFunc(nfkc, func(r rune) bool {
		return unicode.IsSpace(r) || unicode.IsPunct(r) || unicode.IsSymbol(r) || unicode.IsControl(r)
	})
	if trimmed == "" {
		return nil
	}
	runes := []rune(trimmed)
	if classifyScript(runes[len(runes)-1]) != scriptHangul {
		return nil
	}

	// Find where the trailing Hangul run begins.
	hangulStart := len(runes) - 1
	for hangulStart > 0 && classifyScript(runes[hangulStart-1]) == scriptHangul {
		hangulStart--
	}

	if hangulStart == 0 {
		// Pure Hangul token.
		return stripPureHangulParticle(trimmed)
	}

	// Mixed non-Hangul prefix + trailing Hangul run (e.g. "API를", "PR에서", "JWT토큰을").
	prefix := string(runes[:hangulStart])
	tail := string(runes[hangulStart:])
	var out []string
	seen := make(map[string]struct{}, 2)
	add := func(s string) {
		if s == "" || s == trimmed {
			return
		}
		if _, ok := seen[s]; ok {
			return
		}
		seen[s] = struct{}{}
		out = append(out, s)
	}
	// Case 1: entire trailing Hangul run is a particle directly attached to an
	// ASCII/digit/Han noun ("API를" -> "API", "PR에서" -> "PR", "v2로" -> "v2").
	if _, isParticle := koreanStandaloneParticles[tail]; isParticle {
		add(prefix)
	}
	// Case 2: trailing Hangul run is an inflected Hangul noun ("JWT토큰을" -> "JWT토큰").
	for _, root := range stripPureHangulParticle(tail) {
		add(prefix + root)
	}
	return out
}

func stripPureHangulParticle(word string) []string {
	if word == "" || koreanProtectedNouns[word] {
		return nil
	}
	runes := []rune(word)
	if len(runes) < 3 {
		return nil
	}
	seen := make(map[string]struct{}, 2)
	var out []string
	for _, suf := range koreanTrailingSuffixes {
		if !strings.HasSuffix(word, suf.text) {
			continue
		}
		root := strings.TrimSuffix(word, suf.text)
		if len([]rune(root)) < 2 {
			continue
		}
		if !matchBatchimRule(root, suf.rule) {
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
