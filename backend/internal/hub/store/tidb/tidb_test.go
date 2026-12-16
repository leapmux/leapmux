package tidb_test

import (
	"context"
	"database/sql"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	_ "github.com/go-sql-driver/mysql"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/hub/config"
	"github.com/leapmux/leapmux/internal/hub/keystore"
	"github.com/leapmux/leapmux/internal/hub/store"
	mysqlstore "github.com/leapmux/leapmux/internal/hub/store/mysql"
	"github.com/leapmux/leapmux/internal/hub/store/storetest"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/internal/util/userid"
)

func startTiDBDatabase(t *testing.T, dbName string) string {
	t.Helper()
	ctx := context.Background()
	tidbDSN := func(host, port, database string) string {
		return fmt.Sprintf("root@tcp(%s:%s)/%s?parseTime=true", host, port, database)
	}
	host, port := storetest.SQLContainer{
		Image:    "pingcap/tidb:v8.1.0",
		Port:     4000,
		Driver:   "mysql",
		ReadyDSN: func(host, port string) string { return tidbDSN(host, port, "") },
	}.Start(t)

	rootDB, err := sql.Open("mysql", tidbDSN(host, port, ""))
	require.NoError(t, err)
	defer func() { _ = rootDB.Close() }()

	_, err = rootDB.ExecContext(ctx, "CREATE DATABASE IF NOT EXISTS "+dbName)
	require.NoError(t, err)
	_, err = rootDB.ExecContext(ctx, "SET GLOBAL tidb_enable_foreign_key = ON")
	require.NoError(t, err)
	// TiDB defaults this OFF, which makes every CHECK in the shared mysql
	// schema a no-op. Set it before migrating so the suite exercises the same
	// constraints the other five backends enforce.
	_, err = rootDB.ExecContext(ctx, "SET GLOBAL tidb_enable_check_constraint = ON")
	require.NoError(t, err)

	// Assert that it took effect. TiDB silently accepts the variable on
	// versions that do not support it, so without this the storetest suite
	// would pass against a backend that enforces none of the schema's CHECK
	// constraints -- which is exactly the state this whole block exists to
	// leave behind.
	// A blank users.id, a non-positive op_count, and the singleton-row guards
	// all rest on it.
	var checkEnabled string
	require.NoError(t, rootDB.QueryRowContext(ctx, "SELECT @@GLOBAL.tidb_enable_check_constraint").Scan(&checkEnabled))
	require.Contains(t, []string{"ON", "1"}, checkEnabled,
		"CHECK constraints must be enforced on TiDB, or the shared mysql schema's invariants hold only by application discipline here")

	return tidbDSN(host, port, dbName)
}

func TestTiDBStore(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test in short mode")
	}

	ctx := context.Background()
	dsn := startTiDBDatabase(t, "leapmux_test")

	// Create ONE store and run migrations once.
	st, err := mysqlstore.OpenTestable(config.MySQLConfig{DSN: dsn})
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

func TestTiDBMigratorReleasesLockForPeerConnection(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test in short mode")
	}

	ctx := context.Background()
	dsn := startTiDBDatabase(t, "leapmux_lock_test")
	ks, err := keystore.LoadOrGenerate(filepath.Join(t.TempDir(), "encryption.key"))
	require.NoError(t, err)

	// Hub 1 runs initial schema migration and keeps its pooled connection open.
	st1, err := mysqlstore.Open(config.MySQLConfig{DSN: dsn}, ks)
	require.NoError(t, err)
	t.Cleanup(func() { _ = st1.Close() })

	// Hub 2 opens a separate pool and must acquire the migration lock promptly
	// (CurrentVersion acquires goose's SessionLocker).
	st2, err := mysqlstore.OpenWithoutMigrate(config.MySQLConfig{DSN: dsn}, ks)
	require.NoError(t, err)
	t.Cleanup(func() { _ = st2.Close() })

	peerCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	v, err := st2.Migrator().CurrentVersion(peerCtx)
	require.NoError(t, err, "peer Hub must not block on a leaked migration lock from Hub 1")
	require.Equal(t, st1.Migrator().LatestVersion(), v)

	// Regression for TRAPS-1: under TiDB Snapshot Isolation (REPEATABLE READ),
	// a second /setup transaction whose start_ts precedes tx1's commit must
	// still observe tx1's committed admin user after blocking behind
	// LockInitialSetup.
	t.Run("LockInitialSetup sees committed user across TiDB snapshot isolation", func(t *testing.T) {
		tx1Locked := make(chan struct{})
		releaseTx1 := make(chan struct{})
		tx1Done := make(chan error, 1)
		go func() {
			tx1Done <- st1.RunInTransaction(ctx, func(tx store.Store) error {
				present, err := tx.Users().LockInitialSetup(ctx)
				if err != nil {
					return err
				}
				if present {
					return fmt.Errorf("expected empty users table on first setup, got present=true")
				}
				close(tx1Locked)
				<-releaseTx1
				return tx.Users().Create(ctx, store.CreateUserParams{
					ID:                    id.Generate(),
					Username:              "tidb-setup-admin-1",
					PasswordHash:          "hash",
					DisplayName:           "Admin 1",
					FirstCredentialExempt: true,
					IsAdmin:               true,
				})
			})
		}()

		<-tx1Locked
		tx2Started := make(chan struct{})
		tx2SawAny := make(chan bool, 1)
		tx2Done := make(chan error, 1)
		go func() {
			tx2Done <- st2.RunInTransaction(ctx, func(tx store.Store) error {
				// Force TiDB to fix start_ts before tx1 commits.
				if _, err := tx.Users().HasAny(ctx); err != nil {
					return err
				}
				close(tx2Started)
				present, err := tx.Users().LockInitialSetup(ctx)
				if err != nil {
					return err
				}
				tx2SawAny <- present
				return nil
			})
		}()

		<-tx2Started
		// Give tx2 a moment to block on LockInitialSetup before tx1 commits.
		time.Sleep(150 * time.Millisecond)
		close(releaseTx1)

		require.NoError(t, <-tx1Done)
		require.NoError(t, <-tx2Done)
		assert.True(t, <-tx2SawAny, "second /setup transaction must observe the user committed by the first")
	})

	// Regression for TRAPS-2: under TiDB REPEATABLE READ, OAuthClients.Update
	// and SetElevationAllowed must lock api_tokens with FOR UPDATE so a token
	// concurrently minted under LockActive is never missed in revocation_events.
	t.Run("OAuthClient policy updates observe concurrently minted tokens on TiDB", func(t *testing.T) {
		aliceID := id.Generate()
		require.NoError(t, st1.Users().Create(ctx, store.CreateUserParams{
			ID:                    aliceID,
			Username:              "tidb-oauth-alice",
			PasswordHash:          "hash",
			DisplayName:           "Alice",
			FirstCredentialExempt: true,
			IsAdmin:               true,
		}))
		aliceUID := userid.MustNew(aliceID)

		for _, mode := range []string{"update", "elevation"} {
			t.Run(mode, func(t *testing.T) {
				clientID := id.Generate()
				_, err := st1.OAuthClients().Create(ctx, store.CreateOAuthClientParams{
					ClientID:           clientID,
					ClientName:         "tidb-race-" + mode,
					RedirectURIs:       "https://app.example.com/callback",
					Scopes:             "workspace:read workspace:write",
					GrantTypes:         "authorization_code refresh_token",
					ElevationAllowed:   true,
					RegistrationSource: store.OAuthClientSourceAdmin,
				})
				require.NoError(t, err)

				// Drain baseline revocation events.
				_, err = st1.RevocationEvents().PublishPending(ctx, 100)
				require.NoError(t, err)
				cursor, err := st1.RevocationEvents().MaxPublishedSeq(ctx)
				require.NoError(t, err)

				mintLocked := make(chan struct{})
				releaseMint := make(chan struct{})
				mintedTok := id.Generate()
				mintDone := make(chan error, 1)
				go func() {
					mintDone <- st1.RunInTransaction(ctx, func(tx store.Store) error {
						if err := tx.OAuthClients().LockActive(ctx, clientID); err != nil {
							return err
						}
						if err := tx.APITokens().Create(ctx, store.CreateAPITokenParams{
							Issuance:         store.APITokenIssuanceAuthorizationCode,
							ID:               mintedTok,
							UserID:           aliceUID,
							ClientID:         clientID,
							InstallationName: "race",
							GrantedScopes:    "workspace:read workspace:write",
							SecretHash:       storetest.FixtureSecretHash(mintedTok),
						}); err != nil {
							return err
						}
						close(mintLocked)
						<-releaseMint
						return nil
					})
				}()

				<-mintLocked
				policyStarted := make(chan struct{})
				policyDone := make(chan error, 1)
				go func() {
					policyDone <- st2.RunInTransaction(ctx, func(tx store.Store) error {
						// Fix TiDB start_ts before mintDone commits.
						if _, err := tx.Users().HasAny(ctx); err != nil {
							return err
						}
						close(policyStarted)
						if mode == "update" {
							_, _, err := tx.OAuthClients().Update(ctx, store.UpdateOAuthClientParams{
								ClientID:      clientID,
								ClientName:    "tidb-race-" + mode,
								RedirectURIs:  "https://app.example.com/callback",
								Scopes:        "workspace:read",
								GrantTypes:    "authorization_code refresh_token",
								CallerUserID:  aliceUID,
								CallerIsAdmin: true,
							})
							return err
						}
						_, _, err := tx.OAuthClients().SetElevationAllowed(ctx, store.SetOAuthClientElevationAllowedParams{
							ClientID:         clientID,
							ElevationAllowed: false,
							CallerUserID:     aliceUID,
							CallerIsAdmin:    true,
						})
						return err
					})
				}()

				<-policyStarted
				time.Sleep(150 * time.Millisecond)
				close(releaseMint)

				require.NoError(t, <-mintDone)
				require.NoError(t, <-policyDone)

				_, err = st1.RevocationEvents().PublishPending(ctx, 100)
				require.NoError(t, err)
				events, err := st1.RevocationEvents().ListPublishedAfter(ctx, cursor, 100)
				require.NoError(t, err)
				var subjects []string
				for _, ev := range events {
					subjects = append(subjects, ev.Event.SubjectID)
				}
				assert.Contains(t, subjects, mintedTok, "policy change %s must emit a revocation event for the concurrently minted token", mode)
			})
		}
	})
}
