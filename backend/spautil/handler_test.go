package spautil

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"testing/fstest"

	"github.com/andybalholm/brotli"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func compressBrotli(t *testing.T, data []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	w := brotli.NewWriter(&buf)
	_, err := w.Write(data)
	require.NoError(t, err)
	require.NoError(t, w.Close())
	return buf.Bytes()
}

func TestHandlerBrotliOnlyAsset(t *testing.T) {
	t.Parallel()

	rawMap := []byte(`{"version":3,"sources":["app.ts"],"mappings":"AAAA"}`)
	brMap := compressBrotli(t, rawMap)

	h := NewHandler(fstest.MapFS{
		"index.html":                  {Data: []byte("<html>spa</html>")},
		"_build/assets/app.js.map.br": {Data: brMap},
	})

	t.Run("serves precompressed brotli directly when client accepts br", func(t *testing.T) {
		t.Parallel()
		req := httptest.NewRequest(http.MethodGet, "/_build/assets/app.js.map", nil)
		req.Header.Set("Accept-Encoding", "gzip, deflate, br")
		rec := httptest.NewRecorder()

		h.ServeHTTP(rec, req)

		require.Equal(t, http.StatusOK, rec.Code)
		assert.Equal(t, "br", rec.Header().Get("Content-Encoding"))
		assert.Equal(t, "Accept-Encoding", rec.Header().Get("Vary"))
		assert.Equal(t, "application/json", rec.Header().Get("Content-Type"))
		assert.Equal(t, "public, max-age=31536000, immutable", rec.Header().Get("Cache-Control"))
		assert.Equal(t, brMap, rec.Body.Bytes())
	})

	t.Run("decompresses brotli fallback for gzip-only clients", func(t *testing.T) {
		t.Parallel()
		req := httptest.NewRequest(http.MethodGet, "/_build/assets/app.js.map", nil)
		req.Header.Set("Accept-Encoding", "gzip, deflate")
		rec := httptest.NewRecorder()

		h.ServeHTTP(rec, req)

		require.Equal(t, http.StatusOK, rec.Code)
		assert.Empty(t, rec.Header().Get("Content-Encoding"))
		assert.Equal(t, "Accept-Encoding", rec.Header().Get("Vary"))
		assert.Equal(t, "application/json", rec.Header().Get("Content-Type"))
		assert.Equal(t, "public, max-age=31536000, immutable", rec.Header().Get("Cache-Control"))
		assert.Equal(t, rawMap, rec.Body.Bytes())
	})

	t.Run("decompresses brotli fallback when Accept-Encoding is empty", func(t *testing.T) {
		t.Parallel()
		req := httptest.NewRequest(http.MethodGet, "/_build/assets/app.js.map", nil)
		rec := httptest.NewRecorder()

		h.ServeHTTP(rec, req)

		require.Equal(t, http.StatusOK, rec.Code)
		assert.Empty(t, rec.Header().Get("Content-Encoding"))
		assert.Equal(t, rawMap, rec.Body.Bytes())
	})

	t.Run("handles HEAD without body on brotli fallback", func(t *testing.T) {
		t.Parallel()
		req := httptest.NewRequest(http.MethodHead, "/_build/assets/app.js.map", nil)
		rec := httptest.NewRecorder()

		h.ServeHTTP(rec, req)

		require.Equal(t, http.StatusOK, rec.Code)
		assert.Equal(t, "application/json", rec.Header().Get("Content-Type"))
		assert.Equal(t, "Accept-Encoding", rec.Header().Get("Vary"))
		assert.Empty(t, rec.Body.Bytes())
	})

	t.Run("returns 404 for missing static asset instead of SPA fallback", func(t *testing.T) {
		t.Parallel()
		req := httptest.NewRequest(http.MethodGet, "/_build/assets/missing.js.map", nil)
		rec := httptest.NewRecorder()

		h.ServeHTTP(rec, req)

		assert.Equal(t, http.StatusNotFound, rec.Code)
	})

	t.Run("falls back to index.html for extensionless SPA routes", func(t *testing.T) {
		t.Parallel()
		req := httptest.NewRequest(http.MethodGet, "/workspace/123", nil)
		rec := httptest.NewRecorder()

		h.ServeHTTP(rec, req)

		require.Equal(t, http.StatusOK, rec.Code)
		body, err := io.ReadAll(rec.Body)
		require.NoError(t, err)
		assert.Equal(t, "<html>spa</html>", string(body))
	})

	t.Run("decompresses empty brotli-only file to empty 200 body", func(t *testing.T) {
		t.Parallel()
		emptyH := NewHandler(fstest.MapFS{
			"index.html":                    {Data: []byte("<html>spa</html>")},
			"_build/assets/empty.js.map.br": {Data: compressBrotli(t, nil)},
		})
		req := httptest.NewRequest(http.MethodGet, "/_build/assets/empty.js.map", nil)
		rec := httptest.NewRecorder()

		emptyH.ServeHTTP(rec, req)

		require.Equal(t, http.StatusOK, rec.Code)
		assert.Equal(t, "application/json", rec.Header().Get("Content-Type"))
		assert.Empty(t, rec.Body.Bytes())
	})

	t.Run("returns 404 when .br path is a directory", func(t *testing.T) {
		t.Parallel()
		dirH := NewHandler(fstest.MapFS{
			"index.html":                 {Data: []byte("<html>spa</html>")},
			"_build/assets/dir.map.br/x": {Data: []byte("nested")},
		})
		req := httptest.NewRequest(http.MethodGet, "/_build/assets/dir.map", nil)
		rec := httptest.NewRecorder()

		dirH.ServeHTTP(rec, req)

		assert.Equal(t, http.StatusNotFound, rec.Code)
	})

	t.Run("preserves br, gzip, and raw precedence when all siblings exist", func(t *testing.T) {
		t.Parallel()
		multiH := NewHandler(fstest.MapFS{
			"_build/assets/app.js":    {Data: []byte("raw-js")},
			"_build/assets/app.js.gz": {Data: []byte("gz-js")},
			"_build/assets/app.js.br": {Data: []byte("br-js")},
		})

		reqBr := httptest.NewRequest(http.MethodGet, "/_build/assets/app.js", nil)
		reqBr.Header.Set("Accept-Encoding", "gzip, br")
		recBr := httptest.NewRecorder()
		multiH.ServeHTTP(recBr, reqBr)
		assert.Equal(t, "br", recBr.Header().Get("Content-Encoding"))
		assert.Equal(t, "br-js", recBr.Body.String())

		reqGz := httptest.NewRequest(http.MethodGet, "/_build/assets/app.js", nil)
		reqGz.Header.Set("Accept-Encoding", "gzip")
		recGz := httptest.NewRecorder()
		multiH.ServeHTTP(recGz, reqGz)
		assert.Equal(t, "gzip", recGz.Header().Get("Content-Encoding"))
		assert.Equal(t, "gz-js", recGz.Body.String())

		reqRaw := httptest.NewRequest(http.MethodGet, "/_build/assets/app.js", nil)
		recRaw := httptest.NewRecorder()
		multiH.ServeHTTP(recRaw, reqRaw)
		assert.Empty(t, recRaw.Header().Get("Content-Encoding"))
		assert.Equal(t, "raw-js", recRaw.Body.String())
	})
}
