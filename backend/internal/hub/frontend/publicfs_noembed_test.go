//go:build no_embed_frontend

package frontend

import (
	"io/fs"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNoEmbedFrontendServesEmptyFSWithoutPanicking(t *testing.T) {
	t.Parallel()

	publicFS, err := embeddedPublicFS()
	require.NoError(t, err)

	_, openErr := publicFS.Open("index.html")
	require.ErrorIs(t, openErr, fs.ErrNotExist)

	rec := httptest.NewRecorder()
	Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	assert.Equal(t, http.StatusNotFound, rec.Code)
}
