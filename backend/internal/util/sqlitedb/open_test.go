package sqlitedb

import (
	"database/sql"
	"math"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"modernc.org/sqlite"
	sqlitelib "modernc.org/sqlite/lib"
)

func TestOpen_InMemory(t *testing.T) {
	db, err := Open(":memory:", Config{})
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	require.NoError(t, db.Ping())

	var fk int
	require.NoError(t, db.QueryRow("PRAGMA foreign_keys").Scan(&fk))
	assert.Equal(t, 1, fk)
}

func TestOpen_File(t *testing.T) {
	path := t.TempDir() + "/test.db"
	db, err := Open(path, Config{})
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	require.NoError(t, db.Ping())

	var fk int
	require.NoError(t, db.QueryRow("PRAGMA foreign_keys").Scan(&fk))
	assert.Equal(t, 1, fk)

	var journal string
	require.NoError(t, db.QueryRow("PRAGMA journal_mode").Scan(&journal))
	assert.Equal(t, "wal", journal)

	var timeout int
	require.NoError(t, db.QueryRow("PRAGMA busy_timeout").Scan(&timeout))
	assert.Equal(t, math.MaxInt32, timeout,
		"a database this program owns waits for a lock without a practical limit")
}

// A write transaction must hold the write lock from its BEGIN. A deferred
// transaction reads first and must later upgrade its read snapshot to a write.
// SQLite refuses that upgrade at once whenever another connection holds or took
// the write lock (SQLITE_BUSY or SQLITE_BUSY_SNAPSHOT), and it never calls the
// busy handler for it, so no busy timeout can wait the refusal out. The hub
// answered a workspace delete that raced another writer with
// `delete workspace: database is locked`.
func TestOpen_WriteTransactionHoldsTheWriteLockFromBegin(t *testing.T) {
	db, contender := openWithContender(t)
	tx, err := db.BeginTx(t.Context(), nil)
	require.NoError(t, err)
	defer func() { _ = tx.Rollback() }()

	// No statement ran in the transaction yet, so BEGIN alone must hold the lock.
	_, err = contender.ExecContext(t.Context(), `INSERT INTO probe VALUES (1)`)
	var sqliteErr *sqlite.Error
	require.ErrorAs(t, err, &sqliteErr, "a second writer must find the lock taken while a write transaction is open")
	assert.Equal(t, sqlitelib.SQLITE_BUSY, sqliteErr.Code())
}

// A read-only transaction stays deferred. It takes no write lock, so a writer on
// another connection commits while it is open.
func TestOpen_ReadOnlyTransactionLeavesWritersFree(t *testing.T) {
	db, contender := openWithContender(t)
	tx, err := db.BeginTx(t.Context(), &sql.TxOptions{ReadOnly: true})
	require.NoError(t, err)
	defer func() { _ = tx.Rollback() }()
	var rows int
	require.NoError(t, tx.QueryRowContext(t.Context(), `SELECT COUNT(*) FROM probe`).Scan(&rows))

	_, err = contender.ExecContext(t.Context(), `INSERT INTO probe VALUES (1)`)
	require.NoError(t, err, "a read-only transaction must not hold the write lock")
}

// openWithContender opens a database through Open, and a second connection to
// the same file. The second connection refuses a taken lock at once rather than
// waiting for it, so a test reads the lock state instead of waiting it out.
func openWithContender(t *testing.T) (*sql.DB, *sql.Conn) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "test.db")
	db, err := Open(path, Config{})
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	_, err = db.Exec(`CREATE TABLE probe (n INTEGER)`)
	require.NoError(t, err)

	other, err := sql.Open("sqlite", "file:"+path+"?_pragma=busy_timeout(0)")
	require.NoError(t, err)
	t.Cleanup(func() { _ = other.Close() })
	contender, err := other.Conn(t.Context())
	require.NoError(t, err)
	t.Cleanup(func() { _ = contender.Close() })
	return db, contender
}

func TestOpen_FileWithOptions(t *testing.T) {
	path := t.TempDir() + "/test.db"
	db, err := Open(path, Config{CacheSize: -8000, MmapSize: 268435456})
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	var cacheSize int
	require.NoError(t, db.QueryRow("PRAGMA cache_size").Scan(&cacheSize))
	assert.Equal(t, -8000, cacheSize)

	var mmapSize int
	require.NoError(t, db.QueryRow("PRAGMA mmap_size").Scan(&mmapSize))
	assert.Equal(t, 268435456, mmapSize)
}

// seedForeignStore writes a database that stands in for an agent CLI's own
// session store: WAL mode, a permissive file mode its owner chose, and a row
// that is still only in the -wal because nothing checkpointed it.
func seedForeignStore(t *testing.T) string {
	t.Helper()
	path := t.TempDir() + "/foreign.db"
	db, err := sql.Open("sqlite", "file:"+path+"?_pragma=journal_mode(WAL)")
	require.NoError(t, err)
	_, err = db.Exec(`CREATE TABLE session (id TEXT PRIMARY KEY, title TEXT)`)
	require.NoError(t, err)
	_, err = db.Exec(`INSERT INTO session VALUES ('ses_1', 'checkpointed')`)
	require.NoError(t, err)
	require.NoError(t, db.Close())

	// Re-open and insert WITHOUT closing, so the row stays in the -wal. A
	// reader that ignores the WAL (the `immutable=1` mistake) sees only the
	// first row.
	live, err := sql.Open("sqlite", "file:"+path+"?_pragma=journal_mode(WAL)")
	require.NoError(t, err)
	t.Cleanup(func() { _ = live.Close() })
	_, err = live.Exec(`INSERT INTO session VALUES ('ses_2', 'in the wal')`)
	require.NoError(t, err)

	require.NoError(t, os.Chmod(path, 0o644))
	return path
}

func TestOpenReadOnly_ReadsRowsStillInTheWAL(t *testing.T) {
	path := seedForeignStore(t)

	db, err := OpenReadOnly(t.Context(), path)
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	rows, err := db.Query(`SELECT id FROM session ORDER BY id`)
	require.NoError(t, err)
	defer func() { _ = rows.Close() }()
	var ids []string
	for rows.Next() {
		var id string
		require.NoError(t, rows.Scan(&id))
		ids = append(ids, id)
	}
	require.NoError(t, rows.Err())
	assert.Equal(t, []string{"ses_1", "ses_2"}, ids,
		"a row still only in the -wal must be visible; `immutable=1` would drop it")
}

func TestOpenReadOnly_LeavesTheStoreAlone(t *testing.T) {
	path := seedForeignStore(t)
	before, err := os.Stat(path)
	require.NoError(t, err)

	db, err := OpenReadOnly(t.Context(), path)
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	var journal string
	require.NoError(t, db.QueryRow("PRAGMA journal_mode").Scan(&journal))
	assert.Equal(t, "wal", journal, "the owner's journal mode must survive the read")

	after, err := os.Stat(path)
	require.NoError(t, err)
	assert.Equal(t, before.Mode(), after.Mode(),
		"OpenReadOnly must not chmod a database it does not own")
}

func TestOpenReadOnly_RefusesToWrite(t *testing.T) {
	path := seedForeignStore(t)

	db, err := OpenReadOnly(t.Context(), path)
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	_, err = db.Exec(`INSERT INTO session VALUES ('ses_3', 'nope')`)
	assert.Error(t, err, "query_only(1) plus mode=ro must refuse a write")

	var timeout int
	require.NoError(t, db.QueryRow("PRAGMA busy_timeout").Scan(&timeout))
	assert.Equal(t, readOnlyBusyTimeoutMs, timeout,
		"a dialog-path read must give up quickly, not wait out the owner's transaction")
}

func TestOpenReadOnly_MissingFileFails(t *testing.T) {
	_, err := OpenReadOnly(t.Context(), t.TempDir()+"/absent.db")
	assert.Error(t, err, "mode=ro must not create the file the way Open does")
}

// The read of a database that another program writes at this moment creates no file, and it waits
// for no lock.
func TestOpenImmutable_LeavesNoTraceAndTakesNoLock(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "state.db")
	owner, err := Open(path, Config{})
	require.NoError(t, err)
	_, err = owner.Exec("CREATE TABLE t (x INTEGER); INSERT INTO t VALUES (1)")
	require.NoError(t, err)
	require.NoError(t, owner.Close())
	names := func() []string {
		entries, err := os.ReadDir(dir)
		require.NoError(t, err)
		var names []string
		for _, entry := range entries {
			names = append(names, entry.Name())
		}
		return names
	}
	read := func() int {
		db, err := OpenImmutable(t.Context(), path)
		require.NoError(t, err)
		defer func() { _ = db.Close() }()
		var x int
		require.NoError(t, db.QueryRowContext(t.Context(), "SELECT x FROM t").Scan(&x))
		_, err = db.ExecContext(t.Context(), "INSERT INTO t VALUES (2)")
		require.Error(t, err)
		return x
	}
	before := names()
	assert.Equal(t, 1, read())
	assert.Equal(t, before, names())

	owner, err = Open(path, Config{})
	require.NoError(t, err)
	defer func() { _ = owner.Close() }()
	tx, err := owner.BeginTx(t.Context(), nil) // It takes the write lock at once.
	require.NoError(t, err)
	defer func() { _ = tx.Rollback() }()
	_, err = tx.Exec("UPDATE t SET x = 3")
	require.NoError(t, err)
	assert.Equal(t, 1, read())
}

func TestBuildReadOnlyDSN(t *testing.T) {
	dsn := buildReadOnlyDSN("/home/user/state_5.sqlite", "")
	assert.Equal(t,
		"file:/home/user/state_5.sqlite?mode=ro&_pragma=busy_timeout(2000)&_pragma=query_only(1)&_time_format=sqlite",
		dsn)
	// Both are absent on purpose: journal_mode cannot be set on a read-only
	// connection, and foreign_keys only governs writes this DSN forbids.
	assert.NotContains(t, dsn, "journal_mode")
	assert.NotContains(t, dsn, "foreign_keys")
	// The mistake this constructor exists to refuse.
	assert.NotContains(t, dsn, "immutable")
}

func TestBuildReadOnlyDSN_SpecialCharsInPath(t *testing.T) {
	dsn := buildReadOnlyDSN("/home/user/my?data&file.db", "")
	assert.Contains(t, dsn, "file:/home/user/my%3Fdata&file.db")
	assert.Contains(t, dsn, "mode=ro")
}

func TestBuildDSN_Memory(t *testing.T) {
	dsn := buildDSN(":memory:", Config{})
	assert.Equal(t, ":memory:?_pragma=foreign_keys(1)&_txlock=immediate&_time_format=sqlite", dsn)
}

func TestBuildDSN_AbsolutePath(t *testing.T) {
	dsn := buildDSN("/home/user/data.db", Config{})
	assert.Equal(t, "file:/home/user/data.db?_pragma=busy_timeout(2147483647)&_pragma=journal_mode(WAL)&_pragma=foreign_keys(1)&_txlock=immediate&_time_format=sqlite", dsn)
}

// TestBuildDSN_TimeFormatSqliteApplied is a focused regression test
// for the SQLite time-comparison bug: the modernc driver default
// stores time.Time using Go's String() output ("YYYY-MM-DD HH:MM:SS
// +HHMM TZN"), which sorts before strftime('YYYY-MM-DDTHH:MM:SS.SSSZ',
// 'now') for matching dates. `_time_format=sqlite` writes the
// canonical "YYYY-MM-DD HH:MM:SS.SSS+HH:MM" form that SQLite's
// datetime() function parses correctly. If a future refactor drops
// this query parameter, every same-day TTL comparison silently
// breaks — make the breakage loud here.
func TestBuildDSN_TimeFormatSqliteApplied(t *testing.T) {
	for _, path := range []string{":memory:", "/tmp/test.db"} {
		dsn := buildDSN(path, Config{})
		assert.Contains(t, dsn, "_time_format=sqlite", "path=%q must enable canonical time format", path)
	}
}

func TestBuildDSN_WithCacheAndMmap(t *testing.T) {
	dsn := buildDSN("/home/user/data.db", Config{CacheSize: -8000, MmapSize: 268435456})
	assert.Contains(t, dsn, "_pragma=cache_size(-8000)")
	assert.Contains(t, dsn, "_pragma=mmap_size(268435456)")
}

func TestBuildDSN_SpecialCharsInPath(t *testing.T) {
	dsn := buildDSN("/home/user/my?data&file.db", Config{})
	assert.Contains(t, dsn, "file:/home/user/my%3Fdata&file.db")
	assert.Contains(t, dsn, "_pragma=foreign_keys(1)")
}

// OpenReadOnly forbids every write to the database FILE, and this pins the
// limit of that promise: SQLite still creates the `-shm` sidecar beside a WAL
// database, because a WAL reader needs the shared index even when it only
// reads.
//
// The sidecar is the reason `cursorSessionTime` must not read a session
// directory's own mtime. Creating a file updates the mtime of the directory
// that holds it, so a reader that dates a session by its directory dates every
// Cursor session to the moment LeapMux first listed it.
func TestOpenReadOnly_CreatesShmButLeavesTheDatabaseFile(t *testing.T) {
	dir := t.TempDir()
	path := dir + "/store.db"

	seed, err := Open(path, Config{})
	require.NoError(t, err)
	_, err = seed.Exec(`CREATE TABLE meta(key TEXT, value TEXT)`)
	require.NoError(t, err)
	_, err = seed.Exec(`INSERT INTO meta VALUES ('0', 'x')`)
	require.NoError(t, err)
	_, err = seed.Exec(`PRAGMA wal_checkpoint(TRUNCATE)`)
	require.NoError(t, err)
	require.NoError(t, seed.Close())
	// A cold store: the owning CLI exited and left no sidecar behind.
	_ = os.Remove(path + "-wal")
	_ = os.Remove(path + "-shm")

	// Backdate both the file and its directory, so any touch is unmistakable.
	old := time.Now().Add(-72 * time.Hour)
	require.NoError(t, os.Chtimes(path, old, old))
	require.NoError(t, os.Chtimes(dir, old, old))

	db, err := OpenReadOnly(t.Context(), path)
	require.NoError(t, err)
	var value string
	require.NoError(t, db.QueryRow(`SELECT value FROM meta WHERE key = '0'`).Scan(&value))
	assert.Equal(t, "x", value)
	require.NoError(t, db.Close())

	// The database file is untouched, which is what the read-only DSN buys.
	after, err := os.Stat(path)
	require.NoError(t, err)
	assert.True(t, after.ModTime().Equal(old), "OpenReadOnly must not touch the database file")

	// The DIRECTORY is not, because the sidecar landed in it. A reader that
	// wants a store's own last-activity time must take it from a file the
	// owning program writes, never from the enclosing directory.
	dirAfter, err := os.Stat(dir)
	require.NoError(t, err)
	assert.True(t, dirAfter.ModTime().After(old), "the -shm sidecar must be visible as a directory mtime change")
}
