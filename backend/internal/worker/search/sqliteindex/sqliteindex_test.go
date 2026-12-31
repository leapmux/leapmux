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

	dir := filepath.Join(t.TempDir(), "dir#with?special%20chars")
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
