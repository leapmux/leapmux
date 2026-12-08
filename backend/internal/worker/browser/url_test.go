package browser

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/generated/contracts"
)

func TestURLAllowed(t *testing.T) {
	t.Parallel()
	for _, raw := range []string{"http://localhost:5173/x", "https://example.com", "HTTPS://Example.com/a?b#c", "about:blank", "http://[::1]:8080/"} {
		assert.NoError(t, URLAllowed(raw), raw)
	}
	for _, raw := range []string{
		"about:config", "about:blank#x", "file:///etc/passwd", "javascript:alert(1)", "data:text/html,x",
		"chrome://settings", "http://", "https:///path", "http:example.com", "ftp://example.com",
		"://bad", "http://exa mple.com/%zz", "", "localhost:5173",
		"https://abc.doc.leapmux.invalid/index.html", "https://abc.doc.leapmux.internal/index.html",
		"https://doc.leapmux.invalid/", "http://abc.doc.leapmux.invalid/index.html",
	} {
		err := URLAllowed(raw)
		require.Error(t, err, raw)
		assert.ErrorIs(t, err, ErrURLNotAllowed, raw)
	}
}

func TestURLAllowedForModeOfflineDocuments(t *testing.T) {
	t.Parallel()
	docURL := DocumentURL("abc123")
	assert.ErrorIs(t, URLAllowedForMode(docURL, false), ErrURLNotAllowed)
	assert.NoError(t, URLAllowedForMode(docURL, true))
	assert.NoError(t, URLAllowedForMode("https://abc123.doc.leapmux.internal/index.html", true))
	assert.ErrorIs(t, URLAllowedForMode("file:///etc/passwd", true), ErrURLNotAllowed)
}

func TestSanitizeProvenanceURL(t *testing.T) {
	t.Parallel()
	overMax := "https://app.example/" + strings.Repeat("a", contracts.MaxArtifactProvenanceUrlChars)
	for _, tc := range []struct {
		raw  string
		want string
	}{
		{"https://user:pass@app.example:8443/path?token=s#frag", "https://app.example:8443/path"},
		{"HTTP://LocalHost:5173/settings/?a=1#top", "http://LocalHost:5173/settings/"},
		{"about:blank", "about:blank"},
		{"", ""},
		{"   ", ""},
		{"://bad", ""},
		{"javascript:alert(1)", ""},
		{"file:///etc/passwd", ""},
		{"data:text/html,hi", ""},
		{"http://", ""},
		{"https://abc.doc.leapmux.invalid/index.html", ""},
		{"https://abc.doc.leapmux.internal/index.html", ""},
		{overMax, ""},
	} {
		assert.Equal(t, tc.want, SanitizeProvenanceURL(tc.raw), tc.raw)
	}
}
