package analyze_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/worker/search/analyze"
	"github.com/leapmux/leapmux/internal/worker/search/analyze/stem"
)

func TestAnalyzeText_MultilingualAndMixedCode(t *testing.T) {
	t.Parallel()

	// Mixed script + code identifier splitting before folding.
	got := analyze.Tokenize("JWTトークン検証HTTPServer")
	assert.Contains(t, got, "jwt")
	assert.Contains(t, got, "トー")
	assert.Contains(t, got, "ーク")
	assert.Contains(t, got, "クン")
	assert.Contains(t, got, "トークン")
	assert.Contains(t, got, "検証")
	assert.Contains(t, got, "http")
	assert.Contains(t, got, "server")
	assert.Contains(t, got, "httpserver")

	// Korean + English camelCase code.
	kr := analyze.Tokenize("연결 retryDelay")
	assert.Contains(t, kr, "연결")
	assert.Contains(t, kr, "retry")
	assert.Contains(t, kr, "delay")
	assert.Contains(t, kr, "retrydelay")

	// German ß -> ss and umlaut dual forms (ü -> u and ue).
	de := analyze.Tokenize("Straße prüfen Datenbankverbindung")
	assert.Contains(t, de, "strasse")
	assert.Contains(t, de, "prufen")
	assert.Contains(t, de, "pruefen")
	assert.Contains(t, de, "datenbankverbindung")

	// French apostrophe elision + diacritic folding.
	fr := analyze.Tokenize("l'erreur réseau")
	assert.Contains(t, fr, "erreur")
	assert.Contains(t, fr, "reseau")

	// Portuguese clitic hyphen + diacritic folding + -ão/-ões stemming parity.
	pt := analyze.Tokenize("conectar-se ação ações")
	assert.Contains(t, pt, "conectar")
	assert.Contains(t, pt, "acao")
	assert.Contains(t, pt, "acoes")
	assert.Equal(t, stem.Portuguese("acao"), stem.Portuguese("acoes"))

	// Spanish diacritics + stemming.
	es := analyze.Tokenize("conexión conexiones")
	assert.Contains(t, es, "conexion")
	assert.Contains(t, es, "conexiones")
	assert.Equal(t, stem.Spanish("conexion"), stem.Spanish("conexiones"))

	// Short code keywords are never dropped as stopwords.
	kw := analyze.Tokenize("if go in io id")
	assert.Equal(t, []string{"if", "go", "in", "io", "id"}, kw)

	// Every emitted token is strictly valid FTS5 ascii token bytes ([a-z0-9] or >= 0x80).
	for _, tok := range analyze.Tokenize("Hello, 世界! café/src/foo_bar-baz.go\x00\xff") {
		require.NotEmpty(t, tok)
		for i := 0; i < len(tok); i++ {
			b := tok[i]
			assert.True(t, (b >= 'a' && b <= 'z') || (b >= '0' && b <= '9') || b >= 0x80,
				"unexpected ASCII byte %q in token %q", b, tok)
		}
	}
}

func TestAnalyze_KoreanParticleAlternativesNonDestructive(t *testing.T) {
	t.Parallel()

	// Protected nouns keep exact form and never strip into truncated garbage.
	assert.Empty(t, analyze.KoreanParticleAlternatives("고양이"))
	assert.Empty(t, analyze.KoreanParticleAlternatives("바나나"))
	assert.Contains(t, analyze.Tokenize("고양이 바나나"), "고양이")
	assert.Contains(t, analyze.Tokenize("고양이 바나나"), "바나나")

	// Inflected nouns yield stripped root for Tier 3 expansion.
	assert.Contains(t, analyze.KoreanParticleAlternatives("설정을"), "설정")
	assert.Contains(t, analyze.KoreanParticleAlternatives("연결에서"), "연결")
	assert.Contains(t, analyze.KoreanParticleAlternatives("오류가"), "오류")

	// Batchim / rieul phonology rules (으로 vs 로, 은 vs 는, 과 vs 와).
	assert.Contains(t, analyze.KoreanParticleAlternatives("설정으로"), "설정")
	assert.Contains(t, analyze.KoreanParticleAlternatives("파일로"), "파일")   // ㄹ 받침 takes 로
	assert.Contains(t, analyze.KoreanParticleAlternatives("서버로"), "서버")   // vowel takes 로
	assert.Contains(t, analyze.KoreanParticleAlternatives("데이터와"), "데이터") // vowel takes 와
	assert.Contains(t, analyze.KoreanParticleAlternatives("설정과"), "설정")   // 받침 takes 과
	assert.Contains(t, analyze.KoreanParticleAlternatives("고양이가"), "고양이")
	assert.NotContains(t, analyze.KoreanParticleAlternatives("고양이가"), "고양")
	assert.Contains(t, analyze.KoreanParticleAlternatives("워크스페이스에서의"), "워크스페이스")
	assert.Contains(t, analyze.KoreanParticleAlternatives("데이터베이스까지는"), "데이터베이스")
	assert.Empty(t, analyze.KoreanParticleAlternatives("설정를")) // batchim mismatch: 정(받침)+를
	assert.Empty(t, analyze.KoreanParticleAlternatives("서버을")) // batchim mismatch: 버(vowel)+을

	// Mixed ASCII/digit + Korean particles and mixed Latin+Hangul+particle.
	assert.Equal(t, []string{"API"}, analyze.KoreanParticleAlternatives("API를"))
	assert.Equal(t, []string{"PR"}, analyze.KoreanParticleAlternatives("PR에서"))
	assert.Equal(t, []string{"v2"}, analyze.KoreanParticleAlternatives("v2로"))
	assert.Equal(t, []string{"JWT토큰"}, analyze.KoreanParticleAlternatives("JWT토큰을"))
	assert.Equal(t, []string{"SQLite"}, analyze.KoreanParticleAlternatives("SQLite에서"))

	// Boundary cases: empty, punctuation-only, invalid UTF-8, and short 2-rune Hangul.
	assert.Empty(t, analyze.KoreanParticleAlternatives(""))
	assert.Empty(t, analyze.KoreanParticleAlternatives("!!!"))
	assert.Empty(t, analyze.KoreanParticleAlternatives("\xff"))
	assert.Empty(t, analyze.KoreanParticleAlternatives("연결"))
}

func TestAnalyze_ChineseSCAndTCVariants(t *testing.T) {
	t.Parallel()

	assert.Contains(t, analyze.ChineseScriptVariants("数据库"), "數據庫")
	assert.Contains(t, analyze.ChineseScriptVariants("數據庫"), "数据库")
	assert.Contains(t, analyze.ChineseScriptVariants("错误"), "錯誤")
	// Many-to-one mapping guard: 系统 -> 系統 (not 係統), while 關係 -> 关系.
	assert.Contains(t, analyze.ChineseScriptVariants("系统"), "系統")
	assert.NotContains(t, analyze.ChineseScriptVariants("系统"), "係統")
	assert.Contains(t, analyze.ChineseScriptVariants("關係"), "关系")
	assert.Empty(t, analyze.ChineseScriptVariants("ascii"))
}

func TestAnalyze_StemAllFiltersHashesAndLongTokens(t *testing.T) {
	t.Parallel()

	assert.Empty(t, analyze.StemAll(""))
	assert.Empty(t, analyze.StemAll("ab"))
	assert.Empty(t, analyze.StemAll("deadbeefdeadbeef")) // 16-char hex hash
	assert.Empty(t, analyze.StemAll(strings.Repeat("a", 45)))
	assert.Empty(t, analyze.StemAll("한글"))

	stems := analyze.StemAll("connecting")
	require.NotEmpty(t, stems)
	assert.Equal(t, stem.English("connecting"), stem.English("connected"))
}

func TestAnalyze_EmptyAndEdgeCases(t *testing.T) {
	t.Parallel()

	assert.Empty(t, analyze.AnalyzeText(""))
	assert.Empty(t, analyze.Tokenize(""))
	assert.Empty(t, analyze.TokenizeQuery(""))
	assert.Empty(t, analyze.AnalyzeText("   \t\n  "))
	assert.Empty(t, analyze.Tokenize("!!!---///"))
	assert.Empty(t, analyze.TokenizeQuery("!!!---///"))
	assert.Equal(t, "hello world", analyze.AnalyzeText("Hello\xffWorld"))
}

func TestAnalyze_TokenizeQueryParityAndNoHangulDuplicates(t *testing.T) {
	t.Parallel()

	// VB-1: French elision, Portuguese clitic stripping, and German umlaut alternatives.
	assert.Equal(t, []string{"erreur"}, analyze.TokenizeQuery("l'erreur"))
	assert.Equal(t, []string{"conectar"}, analyze.TokenizeQuery("conectar-se"))
	assert.Equal(t, []string{"prufen"}, analyze.TokenizeQuery("prüfen"))
	assert.Equal(t, []string{"strasse"}, analyze.TokenizeQuery("Straße"))
	assert.Equal(t, []string{"pruefen"}, analyze.QueryTermAlternatives("prüfen"))
	assert.Empty(t, analyze.QueryTermAlternatives("plain"))
	assert.Empty(t, analyze.QueryTermAlternatives(""))
	assert.Equal(t, [][]string{{"prufen", "pruefen"}, {"error"}}, analyze.TokenizeQueryWithAlternatives("prüfen error"))
	assert.Equal(t, [][]string{{"erreur"}, {"reseau"}}, analyze.TokenizeQueryWithAlternatives("l'erreur réseau"))
	assert.Equal(t, [][]string{{"conectar"}, {"servidor"}}, analyze.TokenizeQueryWithAlternatives("conectar-se servidor"))

	// VB-2: 2-rune Hangul words must not be emitted twice.
	assert.Equal(t, []string{"연결"}, analyze.Tokenize("연결"))
	assert.Equal(t, []string{"데이터", "데이", "이터", "오류"}, analyze.Tokenize("데이터 오류"))
}

func TestAnalyze_CamelCaseGermanDualFullToken(t *testing.T) {
	t.Parallel()

	// R1-B-1: Combined full token of split camelCase German identifier gets umlaut dual expansion.
	got := analyze.Tokenize("prüfungsErgebnis")
	assert.Contains(t, got, "prufungs")
	assert.Contains(t, got, "pruefungs")
	assert.Contains(t, got, "ergebnis")
	assert.Contains(t, got, "prufungsergebnis")
	assert.Contains(t, got, "pruefungsergebnis")
}
