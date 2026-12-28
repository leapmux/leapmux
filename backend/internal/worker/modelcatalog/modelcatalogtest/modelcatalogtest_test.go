package modelcatalogtest_test

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"io"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/worker/modelcatalog"
	"github.com/leapmux/leapmux/internal/worker/modelcatalog/modelcatalogtest"
)

func gunzip(t *testing.T, compressed []byte) []byte {
	t.Helper()
	reader, err := gzip.NewReader(bytes.NewReader(compressed))
	require.NoError(t, err)
	defer func() { require.NoError(t, reader.Close()) }()
	plain, err := io.ReadAll(reader)
	require.NoError(t, err)
	return plain
}

func TestFileEncodesValidJSONWithSpecialCharacters(t *testing.T) {
	t.Parallel()

	// Go's %q emits \a and \x1f, which are invalid JSON escape sequences.
	updatedAt := "2026-12-23T00:00:00Z\a\x1f\"\\<>&"
	modelsJSON := `{"z/m1":{"provider":"zeta"},"z/m2":{"provider":"zeta"},"a/m2":{},"a/m3":{},"b/m3":{"provider":"alpha"},"bare":{}}`
	compressed := modelcatalogtest.File(t, updatedAt, modelsJSON, `{"alias":"a/m2"}`)
	plain := gunzip(t, compressed)

	var doc struct {
		SchemaVersion int             `json:"schemaVersion"`
		Version       string          `json:"version"`
		UpdatedAt     string          `json:"updatedAt"`
		Vendors       []string        `json:"vendors"`
		Models        json.RawMessage `json:"models"`
		Names         json.RawMessage `json:"names"`
	}
	require.NoError(t, json.Unmarshal(plain, &doc), "raw JSON: %s", string(plain))
	assert.Equal(t, 1, doc.SchemaVersion)
	assert.Equal(t, modelcatalogtest.Version, doc.Version)
	assert.Equal(t, updatedAt, doc.UpdatedAt)
	assert.Equal(t, []string{"a", "alpha", "zeta"}, doc.Vendors)
	assert.JSONEq(t, modelsJSON, string(doc.Models))
	assert.JSONEq(t, `{"alias":"a/m2"}`, string(doc.Names))
}

func TestFileEmptyModelsEncodesEmptyVendorsArray(t *testing.T) {
	t.Parallel()

	compressed := modelcatalogtest.File(t, "2026-12-23T00:00:00Z", `{}`, `{}`)
	plain := gunzip(t, compressed)

	var raw map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(plain, &raw))
	assert.Equal(t, "[]", string(raw["vendors"]))
}

func TestNewReturnsParseableCatalog(t *testing.T) {
	t.Parallel()

	source := modelcatalogtest.New(t, `{"anthropic/claude-opus-4-6":{}}`, `{"opus":"anthropic/claude-opus-4-6"}`)
	require.NotNil(t, source.Catalog())
	assert.Equal(t, modelcatalogtest.Version, source.Catalog().Version())
	assert.Equal(t, "anthropic", source.Catalog().Vendor("opus"))

	parsed, err := modelcatalog.Parse(modelcatalogtest.File(t, "2026-12-23T00:00:00Z", `{"openai/gpt-5":{}}`, `{"gpt-5":"openai/gpt-5"}`))
	require.NoError(t, err)
	assert.Equal(t, modelcatalogtest.Version, parsed.Version())
	assert.Equal(t, "openai", parsed.Vendor("gpt-5"))
	assert.Equal(t, "openai", parsed.Vendor("openai/gpt-5"))
}
