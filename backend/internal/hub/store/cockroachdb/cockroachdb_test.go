package cockroachdb_test

import (
	"context"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/hub/config"
	"github.com/leapmux/leapmux/internal/hub/keystore"
	"github.com/leapmux/leapmux/internal/hub/store"
	"github.com/leapmux/leapmux/internal/hub/store/postgres"
	"github.com/leapmux/leapmux/internal/hub/store/storetest"
)

func TestCockroachDBStore(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test in short mode")
	}

	ctx := context.Background()

	// Start a CockroachDB single-node container. The readiness probe dials
	// defaultdb; leapmux_test does not exist until the block below creates it.
	rootDSN := func(host, port, database string) string {
		return fmt.Sprintf("postgresql://root@%s:%s/%s?sslmode=disable", host, port, database)
	}
	host, port := storetest.SQLContainer{
		Image:    "cockroachdb/cockroach:latest-v24.3",
		Port:     26257,
		Driver:   "pgx",
		Cmd:      []string{"start-single-node", "--insecure"},
		ReadyDSN: func(host, port string) string { return rootDSN(host, port, "defaultdb") },
	}.Start(t)

	// Create the test databases.
	setupPool, err := pgxpool.New(ctx, rootDSN(host, port, "defaultdb"))
	require.NoError(t, err)
	_, err = setupPool.Exec(ctx, "CREATE DATABASE IF NOT EXISTS leapmux_test")
	require.NoError(t, err)
	_, err = setupPool.Exec(ctx, "CREATE DATABASE IF NOT EXISTS leapmux_single_conn_test")
	require.NoError(t, err)
	setupPool.Close()

	// Regression for TRAPS-4: Open with MaxConns=1 must not self-deadlock on
	// CockroachDB's table migration locker (goose holds one *sql.Conn open
	// while acquiring the table lock on a second connection).
	t.Run("Open with MaxConns=1 migrates without self-deadlock", func(t *testing.T) {
		ks, err := keystore.LoadOrGenerate(filepath.Join(t.TempDir(), "single-conn.key"))
		require.NoError(t, err)
		singleCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		singleStore, err := postgres.Open(singleCtx, config.PostgresConfig{
			DSN:      rootDSN(host, port, "leapmux_single_conn_test"),
			MaxConns: 1,
		}, ks)
		require.NoError(t, err, "Open with MaxConns=1 must not deadlock on CockroachDB table migration lock")
		t.Cleanup(func() { _ = singleStore.Close() })
		v, err := singleStore.Migrator().CurrentVersion(singleCtx)
		require.NoError(t, err, "CurrentVersion with MaxConns=1 must not deadlock")
		require.Equal(t, singleStore.Migrator().LatestVersion(), v)
	})

	connStr := rootDSN(host, port, "leapmux_test")

	// Create ONE pool and store, run migrations once.
	pool, err := pgxpool.New(ctx, connStr)
	require.NoError(t, err)
	t.Cleanup(pool.Close)

	sqlDB := stdlib.OpenDBFromPool(pool)
	st, err := postgres.NewTestableFromPool(pool, sqlDB)
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })

	err = st.Migrator().Migrate(ctx)
	require.NoError(t, err)

	suite := &storetest.Suite{
		ConcurrentWriteTransactions: true,
		NewStore: func(t *testing.T) store.TestableStore {
			t.Helper()
			// Re-migrate first in case a migrator test rolled back the schema.
			err := st.Migrator().Migrate(context.Background())
			require.NoError(t, err)
			err = st.TestHelper().TruncateAll(context.Background())
			require.NoError(t, err)
			return st
		},
	}
	suite.Run(t)
}
