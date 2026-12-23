package oauthpage

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/generated/contracts"
	"github.com/leapmux/leapmux/internal/util/testutil"
)

// TestBrandIconMatchesCanonicalSVG pins BrandIconSVG and FaviconDataURI to
// icons/leapmux-icon.svg so brand mark artwork never drifts across surfaces.
func TestBrandIconMatchesCanonicalSVG(t *testing.T) {
	t.Parallel()

	raw, err := os.ReadFile(testutil.RepoPath(t, "icons", "leapmux-icon.svg"))
	require.NoError(t, err, "canonical LeapMux SVG must stay readable from the repository")
	canonical := string(raw)

	faviconSVG, ok := strings.CutPrefix(FaviconDataURI, "data:image/svg+xml,")
	require.True(t, ok, "FaviconDataURI must be an inline SVG data URI")
	decodedFavicon, err := url.PathUnescape(faviconSVG)
	require.NoError(t, err)

	for _, fragment := range []string{
		`viewBox="0 0 64 64"`,
		`rx="14"`,
		`fill="#0D9488"`,
		`M16 20 L30 32 L16 44`,
		`stroke="#FFFFFF"`,
		`M44 17 L48 28 L58 32 L48 36 L44 47 L40 36 L30 32 L40 28 Z`,
		`fill="#F59E0B"`,
	} {
		assert.Contains(t, canonical, fragment, "canonical icon lost expected geometry")
		assert.Contains(t, BrandIconSVG, fragment, "BrandIconSVG drifted from icons/leapmux-icon.svg")
		singleQuoted := strings.ReplaceAll(fragment, `"`, `'`)
		assert.Contains(t, decodedFavicon, singleQuoted, "FaviconDataURI drifted from icons/leapmux-icon.svg")
	}
}

// TestBaseCSSReadsOnlyGeneratedTokens prevents undefined CSS variables on
// standalone OAuth pages.
func TestBaseCSSReadsOnlyGeneratedTokens(t *testing.T) {
	t.Parallel()

	declPattern := regexp.MustCompile(`--([a-z0-9-]+):\s*[^;]+;`)
	refPattern := regexp.MustCompile(`var\(--([a-z0-9-]+)\)`)

	defined := map[string]bool{}
	for _, css := range []string{contracts.OAuthPagePaletteCSS, contracts.OAuthPageDesignTokensCSS} {
		for _, m := range declPattern.FindAllStringSubmatch(css, -1) {
			defined[m[1]] = true
		}
	}
	require.NotEmpty(t, defined)

	used := map[string]bool{}
	for _, css := range []string{BaseCSS, contracts.OAuthPageDesignTokensCSS} {
		for _, m := range refPattern.FindAllStringSubmatch(css, -1) {
			used[m[1]] = true
		}
	}
	require.NotEmpty(t, used)
	for token := range used {
		assert.Truef(t, defined[token],
			"BaseCSS or OAuthPageDesignTokensCSS reads var(--%s), which neither generated half defines", token)
	}
	assert.Contains(t, BaseCSS, contracts.OAuthPagePaletteCSS)
	assert.Contains(t, BaseCSS, contracts.OAuthPageDesignTokensCSS)
}

func TestWrite_SetsSecurityHeadersAndRendersChrome(t *testing.T) {
	t.Parallel()

	tmpl := Parse("sample", "", `{{define "body"}}<h1>Hello</h1>{{end}}`)

	t.Run("strict defaults for form-free pages", func(t *testing.T) {
		w := httptest.NewRecorder()
		Write(w, http.StatusOK, tmpl, nil, PolicyOptions{})

		assert.Equal(t, http.StatusOK, w.Code)
		csp := w.Header().Get("Content-Security-Policy")
		assert.Contains(t, csp, "default-src 'none'")
		assert.Contains(t, csp, "img-src data:")
		assert.Contains(t, csp, "form-action 'none'")
		assert.Contains(t, csp, "frame-ancestors 'none'")
		assert.Contains(t, csp, "base-uri 'none'")
		assert.Equal(t, "DENY", w.Header().Get("X-Frame-Options"))
		assert.Equal(t, "same-origin", w.Header().Get("Referrer-Policy"))
		assert.Equal(t, "no-store", w.Header().Get("Cache-Control"))
		assert.Equal(t, "text/html; charset=utf-8", w.Header().Get("Content-Type"))

		body := w.Body.String()
		assert.True(t, strings.HasPrefix(body, "<!doctype html><html><head>"))
		assert.Contains(t, body, "<title>LeapMux</title>")
		assert.Contains(t, body, FaviconDataURI)
		assert.Contains(t, body, "<h1>Hello</h1>")
		assert.True(t, strings.HasSuffix(strings.TrimSpace(body), "</main>\n</body></html>"))
	})

	t.Run("title and pageClass blocks can be overridden", func(t *testing.T) {
		custom := Parse("custom", "", `{{define "title"}}Done — LeapMux{{end}}{{define "pageClass"}} wide{{end}}{{define "body"}}<h1>Done</h1>{{end}}`)
		w := httptest.NewRecorder()
		Write(w, http.StatusOK, custom, nil, PolicyOptions{})
		body := w.Body.String()
		assert.Contains(t, body, "<title>Done — LeapMux</title>")
		assert.Contains(t, body, `<main class="card wide">`)
	})

	t.Run("self image and form action options", func(t *testing.T) {
		w := httptest.NewRecorder()
		Write(w, http.StatusOK, tmpl, nil, PolicyOptions{
			AllowSelfImg: true,
			FormAction:   "'self' https://app.example.com",
		})

		csp := w.Header().Get("Content-Security-Policy")
		assert.Contains(t, csp, "img-src 'self' data:")
		assert.Contains(t, csp, "form-action 'self' https://app.example.com")
	})
	t.Run("template execution error returns 500 without partial HTML", func(t *testing.T) {
		broken := Parse("broken", "", `{{define "body"}}<h1>{{.MissingField}}</h1>{{end}}`)
		w := httptest.NewRecorder()
		Write(w, http.StatusOK, broken, struct{}{}, PolicyOptions{})

		assert.Equal(t, http.StatusInternalServerError, w.Code)
		assert.Equal(t, "internal error\n", w.Body.String())
		assert.NotContains(t, w.Header().Get("Content-Type"), "text/html")
		assert.Empty(t, w.Header().Get("Content-Security-Policy"))
	})
}

func TestMonogramOf(t *testing.T) {
	t.Parallel()

	assert.Equal(t, "A", MonogramOf("Acme"))
	assert.Equal(t, "A", MonogramOf(`"Acme"`))
	assert.Equal(t, "A", MonogramOf("🚀 Acme"))
	assert.Equal(t, "É", MonogramOf("élan"))
	assert.Equal(t, "?", MonogramOf("🚀🚀"))
	assert.Equal(t, "?", MonogramOf(""))
}
