package browser

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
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
	} {
		err := URLAllowed(raw)
		require.Error(t, err, raw)
		assert.ErrorIs(t, err, ErrURLNotAllowed, raw)
	}
}
