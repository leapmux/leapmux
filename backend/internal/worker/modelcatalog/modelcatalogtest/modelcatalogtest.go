// Package modelcatalogtest supplies a model catalog with fixed content, so that a change of a real price breaks no test.
package modelcatalogtest

import (
	"bytes"
	"compress/gzip"
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/worker/modelcatalog"
)

// Version is the version of each catalog of this package.
const Version = "test-catalog"

// Source supplies one catalog, as modelcatalog.Service does.
type Source struct{ catalog *modelcatalog.Catalog }

// Catalog returns the catalog.
func (s Source) Catalog() *modelcatalog.Catalog { return s.catalog }

// New returns a source of a catalog with these models and names, which are the JSON objects of the same name in
// scripts/model-catalog.schema.json.
func New(t testing.TB, models, names string) Source {
	t.Helper()
	catalog, err := modelcatalog.Parse(File(t, "2026-12-23T00:00:00Z", models, names))
	require.NoError(t, err)
	return Source{catalog: catalog}
}

// File returns the compressed file of such a catalog, as leapmux.dev publishes it.
func File(t testing.TB, updatedAt, models, names string) []byte {
	t.Helper()
	return Compress(t, fmt.Sprintf(`{"schemaVersion":1,"version":%q,"updatedAt":%q,"models":%s,"names":%s}`, Version, updatedAt, models, names))
}

// Compress returns the compressed file of a whole catalog document.
func Compress(t testing.TB, document string) []byte {
	t.Helper()
	var data bytes.Buffer
	writer := gzip.NewWriter(&data)
	_, err := writer.Write([]byte(document))
	require.NoError(t, err)
	require.NoError(t, writer.Close())
	return data.Bytes()
}
