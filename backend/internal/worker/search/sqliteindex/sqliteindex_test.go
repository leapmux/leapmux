package sqliteindex_test

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/leapmux/leapmux/internal/worker/search/sqliteindex"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestOpenWriteReadAndRemoveWithURISpecialChars(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	// Verify URI escaping for '#', '?', and '%' on every platform, including Windows
	// where '?' is not permitted in filesystem directory names.
	escapedURI := sqliteindex.FileURI("/tmp/dir#with?special%20chars/search.db", "_pragma=busy_timeout(5000)")
	assert.Contains(t, escapedURI, "dir%23with%3Fspecial%2520chars/search.db?_pragma=busy_timeout(5000)")

	dirName := "dir#with?special%20chars"
	if runtime.GOOS == "windows" {
		dirName = "dir#with%20special%chars"
	}
	dir := filepath.Join(t.TempDir(), dirName)
	require.NoError(t, os.MkdirAll(dir, 0o700))
	dbPath := filepath.Join(dir, "search.db")

	w, r, err := sqliteindex.OpenWriterReader(ctx, dbPath, "search.db")
	require.NoError(t, err)
	defer func() {
		_ = r.Close()
		_ = w.Close()
	}()

	require.NoError(t, sqliteindex.QuickCheck(ctx, w))

	_, err = w.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS index_meta (key TEXT PRIMARY KEY, value TEXT NOT NULL)`)
	require.NoError(t, err)
	require.NoError(t, sqliteindex.WriteMeta(ctx, w, sqliteindex.MetaTableDocIndex, "owner", "user-1"))
	assert.Equal(t, "user-1", sqliteindex.ReadMeta(ctx, r, sqliteindex.MetaTableDocIndex, "owner"))
	assert.Empty(t, sqliteindex.ReadMeta(ctx, r, sqliteindex.MetaTableDocIndex, "missing"))
	assert.Error(t, sqliteindex.WriteMeta(ctx, w, sqliteindex.MetaTable("invalid"), "k", "v"))

	assert.Positive(t, sqliteindex.DiskBytes(dbPath))
	if runtime.GOOS != "windows" {
		info, statErr := os.Stat(dbPath)
		require.NoError(t, statErr)
		assert.Equal(t, os.FileMode(0o600), info.Mode().Perm())
	}

	require.NoError(t, r.Close())
	require.NoError(t, w.Close())
	require.NoError(t, sqliteindex.RemoveFiles(dbPath))
	assert.Equal(t, uint64(0), sqliteindex.DiskBytes(dbPath))
}
