package sqlitedb

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/util/testutil"
)

// openAsAnotherProcess opens the database at path with a handle of its own, which shares
// no lock with another one. The pool has one connection, as the one of a command can have.
func openAsAnotherProcess(t *testing.T, path string) *sql.DB {
	t.Helper()
	db, err := Open(path, Config{MaxConns: 1})
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func TestSetUpLetsOneProcessAtATimeContinue(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	path, link := filepath.Join(dir, "data.db"), filepath.Join(t.TempDir(), "link.db")
	first := openAsAnotherProcess(t, path)
	others := map[string]*sql.DB{"the same path": openAsAnotherProcess(t, path)}
	if err := os.Symlink(path, link); err == nil {
		others["a link to the file"] = openAsAnotherProcess(t, link)
	}
	for name, second := range others {
		t.Run(name, func(t *testing.T) {
			ran := false
			run := func() error { ran = true; return nil }
			require.NoError(t, SetUp(t.Context(), first, func() error {
				ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
				defer cancel()
				assert.ErrorIs(t, SetUp(ctx, second, run), context.DeadlineExceeded)
				assert.False(t, ran)
				return nil
			}))
			require.NoError(t, SetUp(t.Context(), second, run))
			assert.True(t, ran)
		})
	}
}

func TestSetUpReleasesTheLockAfterAnError(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "data.db")
	failed := errors.New("the migration failed")
	require.ErrorIs(t, SetUp(t.Context(), openAsAnotherProcess(t, path), func() error { return failed }), failed)
	require.NoError(t, SetUp(testutil.DeadlineContext(t), openAsAnotherProcess(t, path), func() error { return nil }))
}

// The migration uses the same pool, which can have one connection.
func TestSetUpLeavesEachConnectionToTheMigration(t *testing.T) {
	t.Parallel()
	db := openAsAnotherProcess(t, filepath.Join(t.TempDir(), "data.db"))
	require.NoError(t, SetUp(t.Context(), db, func() error {
		_, err := db.ExecContext(testutil.DeadlineContext(t), `CREATE TABLE t (id INTEGER)`)
		return err
	}))
}

func TestSetUpNeedsNoFileForADatabaseInMemory(t *testing.T) {
	t.Parallel()
	ran := false
	require.NoError(t, SetUp(t.Context(), openAsAnotherProcess(t, ":memory:"), func() error { ran = true; return nil }))
	assert.True(t, ran)
	assert.NoFileExists(t, ":memory:"+setupLockSuffix)
}

// The change of a new file to the WAL mode fails at once when two connections start it.
func TestOpen_ConcurrentOnOneNewFile(t *testing.T) {
	t.Parallel()
	for round := range 25 {
		path := filepath.Join(t.TempDir(), "data.db")
		require.NoError(t, testutil.RunTogether(t, 8, func(int) error {
			db, err := Open(path, Config{})
			if err != nil {
				return err
			}
			return db.Close()
		}), "round %d", round)
	}
}
