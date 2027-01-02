package sqlite

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
	"time"

	"github.com/leapmux/leapmux/internal/hub/keystore"
	"github.com/leapmux/leapmux/internal/hub/oauthapp"
	"github.com/leapmux/leapmux/internal/hub/store"
	"github.com/leapmux/leapmux/internal/util/sqlitedb"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func testKeystore(t *testing.T) *keystore.Keystore {
	t.Helper()
	ks, err := keystore.NewRandom()
	require.NoError(t, err)
	return ks
}

func TestOpenDB_InMemory(t *testing.T) {
	sqlDB, err := OpenDB(":memory:", sqlitedb.Config{})
	require.NoError(t, err)
	defer func() { _ = sqlDB.Close() }()

	// Verify the connection works.
	err = sqlDB.Ping()
	require.NoError(t, err)

	// Verify foreign keys are enabled.
	var fkEnabled int
	err = sqlDB.QueryRow("PRAGMA foreign_keys").Scan(&fkEnabled)
	require.NoError(t, err)
	assert.Equal(t, 1, fkEnabled)
}

func TestMigrateDB(t *testing.T) {
	sqlDB, err := OpenDB(":memory:", sqlitedb.Config{})
	require.NoError(t, err)
	defer func() { _ = sqlDB.Close() }()

	m, err := newMigrator(sqlDB)
	require.NoError(t, err)
	require.NoError(t, m.Migrate(context.Background()))

	// Verify tables exist by querying each one.
	tables := []string{"users", "user_sessions", "user_sync_heads", "layout_nodes", "layout_tabs", "workers", "worker_registration_keys"}
	for _, table := range tables {
		var count int64
		err := sqlDB.QueryRow("SELECT count(*) FROM " + table).Scan(&count)
		assert.NoError(t, err, "table %q does not exist or is not queryable", table)
	}
}

// The Hub and `leapmux recover create-admin` can both be the first process that opens a
// new database. Each of them must wait for the migration of the other.
func TestOpen_ConcurrentOnOneNewDatabase(t *testing.T) {
	t.Parallel()
	for round := range 10 {
		path := filepath.Join(t.TempDir(), "hub.db")
		ks := testKeystore(t)
		require.NoError(t, testutil.RunTogether(t, 4, func(int) error {
			// A store of its own shares no lock with the others, as in another process.
			st, err := Open(path, sqlitedb.Config{}, ks)
			if err != nil {
				return err
			}
			return st.Close()
		}), "round %d", round)
	}
}

func TestMigrator_ChangesNothingWhileAnotherProcessSetsUpTheDatabase(t *testing.T) {
	t.Parallel()
	for name, migrate := range map[string]func(context.Context, store.Migrator) error{
		"Migrate":   func(ctx context.Context, m store.Migrator) error { return m.Migrate(ctx) },
		"MigrateTo": func(ctx context.Context, m store.Migrator) error { return m.MigrateTo(ctx, m.LatestVersion()) },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			path := filepath.Join(t.TempDir(), "hub.db")
			open := func() *sql.DB {
				sqlDB, err := OpenDB(path, sqlitedb.Config{})
				require.NoError(t, err)
				t.Cleanup(func() { _ = sqlDB.Close() })
				return sqlDB
			}
			other, own := open(), open()
			migrator, err := newMigrator(own)
			require.NoError(t, err)
			require.NoError(t, sqlitedb.SetUp(t.Context(), other, func() error {
				ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
				defer cancel()
				assert.ErrorIs(t, migrate(ctx, migrator), context.DeadlineExceeded)
				var tables int
				assert.NoError(t, other.QueryRowContext(t.Context(), `SELECT count(*) FROM sqlite_master`).Scan(&tables))
				assert.Zero(t, tables)
				return nil
			}))
			require.NoError(t, migrate(t.Context(), migrator))
		})
	}
}

func TestMigrateDB_Idempotent(t *testing.T) {
	sqlDB, err := OpenDB(":memory:", sqlitedb.Config{})
	require.NoError(t, err)
	defer func() { _ = sqlDB.Close() }()

	// Run migrations twice -- second run should be a no-op.
	m, err := newMigrator(sqlDB)
	require.NoError(t, err)
	require.NoError(t, m.Migrate(context.Background()))

	m2, err := newMigrator(sqlDB)
	require.NoError(t, err)
	require.NoError(t, m2.Migrate(context.Background()))
}

// TestOpen_SecondBootReseedsTheBuiltIns pins the difference between a seed
// and a migration INSERT: the second boot on an existing database has nothing
// to migrate -- goose is at the latest version -- and must still reconcile the
// built-in registrations. Without it, rows that vanished between boots (a
// hand edit, a partial restore) stayed gone forever, which is the exact state
// the old migration-seeded rows could never recover from.
func TestOpen_SecondBootReseedsTheBuiltIns(t *testing.T) {
	path := filepath.Join(t.TempDir(), "hub.db")
	ks := testKeystore(t)

	// First boot: migrates and seeds.
	first, err := Open(path, sqlitedb.Config{}, ks)
	require.NoError(t, err)
	require.NoError(t, first.Close())

	// Damage between boots, written the way it actually happens -- raw SQL.
	// No store verb can do it: every editing verb refuses a built-in, which
	// is the point of those refusals.
	raw, err := OpenDB(path, sqlitedb.Config{})
	require.NoError(t, err)
	res, err := raw.Exec("DELETE FROM oauth_clients WHERE registration_source = ?", int64(store.OAuthClientSourceBuiltin))
	require.NoError(t, err)
	deleted, err := res.RowsAffected()
	require.NoError(t, err)
	require.Equal(t, int64(len(oauthapp.BuiltInClientIDs())), deleted, "fixture must actually delete all built-in rows before second boot")
	require.NoError(t, raw.Close())

	// Second boot: migration is a no-op, and the seed must restore the rows.
	second, err := Open(path, sqlitedb.Config{}, ks)
	require.NoError(t, err)
	defer func() { _ = second.Close() }()

	for _, clientID := range oauthapp.BuiltInClientIDs() {
		app, err := second.OAuthClients().Get(context.Background(), clientID)
		require.NoErrorf(t, err, "the second boot must reseed %s", clientID)
		assert.Equal(t, store.OAuthClientSourceBuiltin, app.RegistrationSource)
	}
}

func TestOpenRejectsNilKeystore(t *testing.T) {
	path := filepath.Join(t.TempDir(), "hub.db")

	st, err := Open(path, sqlitedb.Config{}, nil)
	require.Error(t, err)
	assert.Nil(t, st)
	assert.Contains(t, err.Error(), "keystore")

	st, err = OpenWithoutMigrate(path, sqlitedb.Config{}, nil)
	require.Error(t, err)
	assert.Nil(t, st)
	assert.Contains(t, err.Error(), "keystore")
}
