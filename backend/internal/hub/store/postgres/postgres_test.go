package postgres

import (
	"context"
	"fmt"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/hub/config"
	"github.com/leapmux/leapmux/internal/hub/oauthapp"
	"github.com/leapmux/leapmux/internal/hub/store"
	"github.com/leapmux/leapmux/internal/hub/store/storetest"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/internal/util/userid"
)

var (
	sharedPostgres = &storetest.SharedSQLContainer{
		Container: storetest.SQLContainer{
			Image:  "postgres:17-alpine",
			Port:   5432,
			Driver: "pgx",
			Env: map[string]string{
				"POSTGRES_USER":     "test",
				"POSTGRES_PASSWORD": "test",
				"POSTGRES_DB":       "leapmux_test",
			},
			ReadyDSN: func(host, port string) string {
				return fmt.Sprintf("postgres://test:test@%s:%s/leapmux_test?sslmode=disable", host, port)
			},
		},
	}
	postgresDBSeq atomic.Int64
)

func TestMain(m *testing.M) {
	code := m.Run()
	sharedPostgres.Close()
	os.Exit(code)
}

// startPostgresContainer returns a fresh isolated database DSN on the
// package's shared PostgreSQL 17 container so the package boots PostgreSQL
// once instead of three times.
func startPostgresContainer(t *testing.T) string {
	t.Helper()

	host, port := sharedPostgres.Address(t)
	dbName := fmt.Sprintf("leapmux_test_%d", postgresDBSeq.Add(1))
	ctx := context.Background()
	adminPool, err := pgxpool.New(ctx, fmt.Sprintf("postgres://test:test@%s:%s/leapmux_test?sslmode=disable", host, port))
	require.NoError(t, err)
	defer adminPool.Close()

	_, err = adminPool.Exec(ctx, "CREATE DATABASE "+dbName)
	require.NoError(t, err)
	t.Cleanup(func() {
		cleanupPool, err := pgxpool.New(context.Background(), fmt.Sprintf("postgres://test:test@%s:%s/leapmux_test?sslmode=disable", host, port))
		if err != nil {
			return
		}
		defer cleanupPool.Close()
		_, _ = cleanupPool.Exec(context.Background(), "DROP DATABASE IF EXISTS "+dbName+" WITH (FORCE)")
	})

	return fmt.Sprintf("postgres://test:test@%s:%s/%s?sslmode=disable", host, port, dbName)
}

func TestOpenRejectsNilKeystore(t *testing.T) {
	ctx := context.Background()
	cfg := config.PostgresConfig{DSN: "postgres://test:test@127.0.0.1:5432/leapmux_test?sslmode=disable"}

	st, err := Open(ctx, cfg, nil)
	require.Error(t, err)
	assert.Nil(t, st)
	assert.Contains(t, err.Error(), "keystore")

	st, err = OpenWithoutMigrate(ctx, cfg, nil)
	require.Error(t, err)
	assert.Nil(t, st)
	assert.Contains(t, err.Error(), "keystore")
}

func TestPostgresStore(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test in short mode")
	}

	ctx := context.Background()
	connStr := startPostgresContainer(t)

	// Create ONE pool and store, run migrations once.
	pool, err := pgxpool.New(ctx, connStr)
	require.NoError(t, err)
	t.Cleanup(pool.Close)

	sqlDB := stdlib.OpenDBFromPool(pool)
	st, err := NewTestableFromPool(pool, sqlDB)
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

// TestPostgresBinaryCollationLive pins the byte-wise-collation invariant
// against the ACTUAL migrated schema: every TEXT column that serves as a
// keyset id tiebreaker or an FK to one -- named "id", "*_id", or in the
// FK-author set (registered_by, created_by) -- must carry an explicit
// COLLATE "C", so `id < $cursor_id` compares byte-wise on every deployment
// instead of inheriting the database's locale collation. Unlike MySQL's
// table-level suffix, Postgres applies the clause per column, so a new table's
// id column can silently omit it; information_schema reports collation_name
// only when it differs from the database default, so asserting the literal
// 'C' catches an omitted clause even in a C-locale test database.
// Point-lookup TEXT identifiers that never tiebreak a cursor (state, token,
// auth_token) also carry COLLATE "C" for byte-wise equality, but fall outside
// the name shape and are not enumerated here; hashed bearer codes
// (device_code_hash, user_code_hash, code_hash) are BYTEA columns and carry no
// collation.
// Live twin of mysql's TestMySQLBinaryCollationLive; sqlite needs no
// counterpart because its TEXT comparison is BINARY unless a collation is
// declared. YugabyteDB inherits this pin via the shared migration.
func TestPostgresBinaryCollationLive(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test in short mode")
	}

	ctx := context.Background()
	connStr := startPostgresContainer(t)

	pool, err := pgxpool.New(ctx, connStr)
	require.NoError(t, err)
	t.Cleanup(pool.Close)
	sqlDB := stdlib.OpenDBFromPool(pool)
	st, err := NewTestableFromPool(pool, sqlDB)
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	require.NoError(t, st.Migrator().Migrate(ctx))

	// Beyond the id name shape, enumerate the columns whose byte-wise ORDERING
	// is behaviorally load-bearing despite falling outside it: the four
	// lexorank position columns must order exactly like the Go/TS comparators
	// for ANY future alphabet -- a dropped COLLATE "C" on these regresses
	// silently under a linguistic database locale.
	rows, err := pool.Query(ctx, `
		SELECT table_name, column_name, COALESCE(collation_name, '<database default>')
		FROM information_schema.columns
		WHERE table_schema = 'public'
		  AND data_type = 'text'
		  AND table_name NOT IN ('goose_db_version', 'goose_lock')
		  AND (column_name = 'id' OR column_name LIKE '%\_id' OR column_name IN ('registered_by', 'created_by')
		       OR (table_name, column_name) IN (
		           ('workspace_sections', 'position'),
		           ('workspace_section_items', 'position'),
		           ('layout_nodes', 'position'),
		           ('layout_tabs', 'position')))
		ORDER BY table_name, column_name`)
	require.NoError(t, err)
	defer rows.Close()
	checked := 0
	for rows.Next() {
		var table, column, collation string
		require.NoError(t, rows.Scan(&table, &column, &collation))
		checked++
		assert.Equalf(t, "C", collation,
			"%s.%s must carry an explicit COLLATE \"C\" so the cursor id tiebreak and FK joins compare byte-wise on every deployment", table, column)
	}
	require.NoError(t, rows.Err())
	// The migration declares >80 COLLATE "C" columns; a collapse of this count
	// means the name heuristic (or the schema) broke, not that fewer pins are
	// needed.
	assert.Greater(t, checked, 40, "expected many id/FK TEXT columns; the name heuristic may have broken (got %d)", checked)
}

// TestPostgresTimestamptzColumnsLive asserts, against information_schema of
// the actual migrated database, that every `_at` column resolves to
// timestamptz at the default microsecond precision (6) and that no column of
// any name resolves to a timezone-naive timestamp (banned outright: it
// silently reinterprets instants across session timezones). This is the live
// twin of the static source scan in schema_internal_test.go
// (TestEveryTimestampColumnDeclaresTimestamptz): the static scan covers every
// embedded migration file without Docker (with a line-shape-sensitive text
// parse), while this one reads the server's resolved column types. Precision
// below 6 matters because Postgres ROUNDS a fractional second exceeding the
// column precision, so a TIMESTAMPTZ(p<6) column could store an instant after
// the microsecond-floored bound the pgtime valuers guarantee. YugabyteDB
// inherits this pin via the shared migration.
func TestPostgresTimestamptzColumnsLive(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test in short mode")
	}

	ctx := context.Background()
	connStr := startPostgresContainer(t)

	pool, err := pgxpool.New(ctx, connStr)
	require.NoError(t, err)
	t.Cleanup(pool.Close)
	sqlDB := stdlib.OpenDBFromPool(pool)
	st, err := NewTestableFromPool(pool, sqlDB)
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	require.NoError(t, st.Migrator().Migrate(ctx))

	rows, err := pool.Query(ctx, `
		SELECT table_name, column_name, data_type, COALESCE(datetime_precision, 0)
		FROM information_schema.columns
		WHERE table_schema = 'public'
		  AND table_name NOT IN ('goose_db_version', 'goose_lock')
		  AND (column_name LIKE '%\_at'
		       OR data_type IN ('timestamp with time zone', 'timestamp without time zone'))
		ORDER BY table_name, ordinal_position`)
	require.NoError(t, err)
	defer rows.Close()

	atColumns := 0
	for rows.Next() {
		var table, column, dataType string
		var precision int
		require.NoError(t, rows.Scan(&table, &column, &dataType, &precision))
		if strings.HasSuffix(column, "_at") {
			atColumns++
			assert.Equalf(t, "timestamp with time zone", dataType,
				"%s.%s resolved to %s; `_at` columns must be timestamptz so the sqlc db_type override retypes them to the flooring valuer", table, column, dataType)
			assert.Equalf(t, 6, precision,
				"%s.%s resolved to timestamptz(%d); precision must be the default 6 so the column can hold the microsecond-floored instant (below 6, Postgres ROUNDS past the floor)", table, column, precision)
		} else {
			assert.Failf(t, "misnamed time column",
				"%s.%s resolved to %s; time columns must be named *_at (and timezone-naive timestamp is banned outright)", table, column, dataType)
		}
	}
	require.NoError(t, rows.Err())
	assert.Greater(t, atColumns, 20, "expected many _at columns in the migrated schema; got %d", atColumns)
}

// TestPostgresCleanupCTEsRespectConcurrentRenewal pins TRAPS-3 and SWEEP-1:
// under PostgreSQL READ COMMITTED EvalPlanQual, batched CTE DELETE queries must
// re-check mutable expiry and revocation predicates on the outer DELETE so a
// concurrently renewed session, delegation token, or API token is never
// deleted.
func TestPostgresCleanupCTEsRespectConcurrentRenewal(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test in short mode")
	}

	ctx := context.Background()
	connStr := startPostgresContainer(t)

	pool, err := pgxpool.New(ctx, connStr)
	require.NoError(t, err)
	t.Cleanup(pool.Close)
	sqlDB := stdlib.OpenDBFromPool(pool)
	st, err := NewTestableFromPool(pool, sqlDB)
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	require.NoError(t, st.Migrator().Migrate(ctx))

	user := storetest.SeedUser(t, st, "epq-user")
	uid := userid.MustNew(user.ID)
	worker := storetest.SeedWorker(t, st, user.ID)

	now := time.Now().UTC().Truncate(time.Microsecond)
	past := now.Add(-time.Hour)
	future := now.Add(24 * time.Hour)

	futureTS := pgtype.Timestamptz{Time: future, Valid: true}

	// 1. User session renewed while DeleteExpiredUserSessions waits on the row lock.
	sessID := id.Generate()
	require.NoError(t, st.Sessions().Create(ctx, store.CreateSessionParams{
		ID:           sessID,
		UserID:       uid,
		SecretHash:   storetest.FixtureSecretHash(sessID),
		LastActiveAt: past,
		ExpiresAt:    past,
	}))
	tx, err := pool.Begin(ctx)
	require.NoError(t, err)
	_, err = tx.Exec(ctx, `UPDATE user_sessions SET expires_at = $1 WHERE id = $2`, futureTS, sessID)
	require.NoError(t, err)

	delDone := make(chan int64, 1)
	delErr := make(chan error, 1)
	go func() {
		n, err := st.Cleanup().HardDeleteExpiredSessions(ctx, now)
		delErr <- err
		delDone <- n
	}()
	time.Sleep(150 * time.Millisecond)
	require.NoError(t, tx.Commit(ctx))
	require.NoError(t, <-delErr)
	assert.Zero(t, <-delDone, "renewed user session must not be deleted by EvalPlanQual")
	_, err = st.Sessions().GetByID(ctx, sessID, now)
	require.NoError(t, err, "renewed user session must still exist")

	// 2. Delegation token renewed while DeleteExpiredDelegationTokensBefore waits.
	delID := id.Generate()
	require.NoError(t, st.DelegationTokens().Create(ctx, store.CreateDelegationTokenParams{
		ID:            delID,
		UserID:        uid,
		WorkerID:      worker.ID,
		GrantedScopes: "workspace:read",
		SecretHash:    storetest.FixtureSecretHash(delID),
		ExpiresAt:     past,
	}))
	tx, err = pool.Begin(ctx)
	require.NoError(t, err)
	_, err = tx.Exec(ctx, `UPDATE delegation_tokens SET expires_at = $1 WHERE id = $2`, futureTS, delID)
	require.NoError(t, err)

	go func() {
		n, err := st.Cleanup().DeleteExpiredDelegationTokensBefore(ctx, now)
		delErr <- err
		delDone <- n
	}()
	time.Sleep(150 * time.Millisecond)
	require.NoError(t, tx.Commit(ctx))
	require.NoError(t, <-delErr)
	assert.Zero(t, <-delDone, "renewed delegation token must not be deleted by EvalPlanQual")
	_, err = st.DelegationTokens().GetByID(ctx, delID)
	require.NoError(t, err, "renewed delegation token must still exist")

	// 3. API token rotated while DeleteExpiredAPITokensBefore waits.
	apiID := id.Generate()
	require.NoError(t, st.APITokens().Create(ctx, store.CreateAPITokenParams{
		Issuance:         store.APITokenIssuanceAuthorizationCode,
		ID:               apiID,
		UserID:           uid,
		ClientID:         oauthapp.ControlCLIClientID,
		InstallationName: "epq",
		GrantedScopes:    "workspace:read",
		SecretHash:       storetest.FixtureSecretHash(apiID),
		ExpiresAt:        &past,
	}))
	tx, err = pool.Begin(ctx)
	require.NoError(t, err)
	_, err = tx.Exec(ctx, `UPDATE api_tokens SET expires_at = $1 WHERE id = $2`, futureTS, apiID)
	require.NoError(t, err)

	go func() {
		n, err := st.Cleanup().DeleteExpiredAPITokensBefore(ctx, now)
		delErr <- err
		delDone <- n
	}()
	time.Sleep(150 * time.Millisecond)
	require.NoError(t, tx.Commit(ctx))
	require.NoError(t, <-delErr)
	assert.Zero(t, <-delDone, "rotated API token must not be deleted by EvalPlanQual")
	_, err = st.APITokens().GetByID(ctx, apiID)
	require.NoError(t, err, "rotated API token must still exist")
}
