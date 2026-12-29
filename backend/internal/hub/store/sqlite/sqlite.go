// Package sqlite implements the Hub store backed by SQLite.
// It wraps the sqlc-generated Queries, converting between
// backend-agnostic store types and sqlc-generated types.
package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/leapmux/leapmux/internal/hub/keystore"
	"github.com/leapmux/leapmux/internal/hub/store"
	gendb "github.com/leapmux/leapmux/internal/hub/store/sqlite/generated/db"
	"github.com/leapmux/leapmux/internal/hub/store/sqlutil"
	"github.com/leapmux/leapmux/internal/util/sqlitedb"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/util/ctxutil"
)

// sqliteStore implements store.Store backed by SQLite.
//
// Sub-stores are constructed on demand by each getter rather than
// cached on the struct: a transaction-scoped store would otherwise
// allocate every sub-store up front (most unused per tx), and
// a fresh `&{conn}` per call is cheaper than the prior eager allocation
// for any tx that touches fewer than ~26 tables.
type sqliteStore struct {
	conn *sqliteConn
}

var _ store.Store = (*sqliteStore)(nil)

type sqliteShared struct {
	adminMembership ctxutil.Mutex
	db              *sql.DB
	migrator        store.Migrator
}

type sqliteConn struct {
	adminMembershipLocked bool
	transactionContext    context.Context
	shared                *sqliteShared
	ks                    *keystore.Keystore
	exec                  gendb.DBTX // *sql.DB outside tx, *sql.Tx inside tx
	q                     *gendb.Queries
}

// Open opens a SQLite database, runs migrations, seeds built-ins, and returns a Store.
func Open(path string, cfg sqlitedb.Config, ks *keystore.Keystore) (store.Store, error) {
	st, err := OpenWithoutMigrate(path, cfg, ks)
	if err != nil {
		return nil, err
	}
	// One call is the whole boot: migrate, then seed and reconcile the
	// built-in registrations. Migrator() wraps the raw migrator so every
	// caller that migrates this store later completes the same sequence.
	if err := st.Migrator().Migrate(context.Background()); err != nil {
		_ = st.Close()
		return nil, fmt.Errorf("migrate sqlite: %w", err)
	}
	return st, nil
}

// OpenWithoutMigrate opens a SQLite database and initializes its migrator
// without running migrations or seeding built-in rows.
func OpenWithoutMigrate(path string, cfg sqlitedb.Config, ks *keystore.Keystore) (store.Store, error) {
	if ks == nil {
		return nil, errors.New("open sqlite: keystore is required")
	}
	sqlDB, err := OpenDB(path, cfg)
	if err != nil {
		return nil, fmt.Errorf("open sqlite: %w", err)
	}

	mig, err := newMigrator(sqlDB)
	if err != nil {
		_ = sqlDB.Close()
		return nil, fmt.Errorf("init sqlite migrator: %w", err)
	}

	return &sqliteStore{
		conn: &sqliteConn{
			shared: &sqliteShared{
				db:       sqlDB,
				migrator: mig,
			},
			ks:   ks,
			exec: sqlDB,
			q:    gendb.New(sqlDB),
		},
	}, nil
}

func (s *sqliteStore) Users() store.UserStore       { return &userStore{conn: s.conn} }
func (s *sqliteStore) Sessions() store.SessionStore { return &sessionStore{conn: s.conn} }
func (s *sqliteStore) Workers() store.WorkerStore   { return &workerStore{conn: s.conn} }
func (s *sqliteStore) RegistrationKeys() store.RegistrationKeyStore {
	return &registrationKeyStore{conn: s.conn}
}
func (s *sqliteStore) Workspaces() store.WorkspaceStore { return &workspaceStore{conn: s.conn} }
func (s *sqliteStore) UserSync() store.UserSyncStore    { return &userSyncStore{conn: s.conn} }
func (s *sqliteStore) Layout() store.LayoutStore        { return &layoutStore{conn: s.conn} }
func (s *sqliteStore) CommandReceipts() store.CommandReceiptStore {
	return &commandReceiptStore{conn: s.conn}
}
func (s *sqliteStore) WorkerTabPublications() store.WorkerTabPublicationStore {
	return &workerTabPublicationStore{conn: s.conn}
}
func (s *sqliteStore) WorkspaceSections() store.WorkspaceSectionStore {
	return &workspaceSectionStore{conn: s.conn}
}
func (s *sqliteStore) WorkspaceSectionItems() store.WorkspaceSectionItemStore {
	return &workspaceSectionItemStore{conn: s.conn}
}
func (s *sqliteStore) AccountStore() store.AccountStoreRows {
	return &accountStoreRows{conn: s.conn}
}
func (s *sqliteStore) OAuthProviders() store.OAuthProviderStore {
	return &oauthProviderStore{conn: s.conn}
}
func (s *sqliteStore) OAuthUserLinks() store.OAuthUserLinkStore {
	return &oauthUserLinkStore{conn: s.conn}
}
func (s *sqliteStore) PasskeyCredentials() store.PasskeyCredentialStore {
	return &passkeyCredentialStore{conn: s.conn}
}
func (s *sqliteStore) Settings() store.SettingsStore {
	return &settingsStore{conn: s.conn}
}
func (s *sqliteStore) AltchaSalts() store.AltchaSaltsStore {
	return &altchaSaltsStore{conn: s.conn}
}
func (s *sqliteStore) APITokens() store.APITokenStore { return &apiTokenStore{conn: s.conn} }
func (s *sqliteStore) DelegationTokens() store.DelegationTokenStore {
	return &delegationTokenStore{conn: s.conn}
}
func (s *sqliteStore) RevocationEvents() store.RevocationEventStore {
	return newRevocationEventStore(s.conn)
}
func (s *sqliteStore) OAuthAuthorizationCodes() store.OAuthAuthorizationCodeStore {
	return &oauthAuthorizationCodeStore{conn: s.conn}
}

func (s *sqliteStore) OAuthClients() store.OAuthClientStore {
	return &oauthClientStore{conn: s.conn}
}
func (s *sqliteStore) Cleanup() store.CleanupStore { return &cleanupStore{conn: s.conn} }
func (s *sqliteStore) KeyMaintenance() store.KeyMaintenanceStore {
	return &keyMaintenanceStore{conn: s.conn}
}

// Migrator wraps the raw goose migrator so a completed migration also seeds
// and reconciles the built-in registrations -- the boot sequence, wherever it
// runs. See store.MigratorWithBuiltIns.
func (s *sqliteStore) Migrator() store.Migrator {
	return store.MigratorWithBuiltIns(s.conn.shared.migrator, s)
}

func (s *sqliteStore) Ping(ctx context.Context) error {
	if s.conn.inTx() {
		var one int
		return s.conn.queryError(s.conn.exec.QueryRowContext(ctx, "SELECT 1").Scan(&one))
	}
	return s.conn.queryError(s.conn.shared.db.PingContext(ctx))
}

func (s *sqliteStore) RunInTransaction(ctx context.Context, fn func(tx store.Store) error) error {
	if s.conn.inTx() {
		return fn(s)
	}
	return s.conn.withTransaction(ctx, func(conn *sqliteConn) error {
		return fn(&sqliteStore{conn: conn})
	})
}

// A zero userID is deliberately NOT refused here. This selects the row to
// LOCK; it is not an ownership predicate, and LockUserAuthState is a `:one`
// query filtered on `deleted_at IS NULL`, so an id matching nothing already
// aborts the transaction with ErrNotFound. Refusing earlier would additionally
// make a blank-user session row unconstructible, which is the fixture the
// corrupt-data fail-close tests need in order to prove ValidateToken denies it.
func (s *sqliteStore) RunInUserAuthTransaction(ctx context.Context, userID userid.UserID, fn func(tx store.Store) error) error {
	return s.conn.withTransaction(ctx, func(conn *sqliteConn) error {
		if _, err := conn.q.LockUserAuthState(ctx, userID.String()); err != nil {
			return conn.queryError(err)
		}
		return fn(&sqliteStore{conn: conn})
	})
}

func (c *sqliteConn) inTx() bool {
	_, ok := c.exec.(*sql.Tx)
	return ok
}

// withTransaction runs fn inside the current transaction or starts a complete
// transaction. Administrator removal can restart it with the administrator mutex
// acquired first. Nested calls leave that restart to the outer owner.
//
// The transaction takes the write lock at its BEGIN (`sqlitedb.Open` sets
// `_txlock=immediate`), and BEGIN waits for another writer's lock without a
// practical limit. So contention only delays `fn`: no other writer can commit
// between its reads and its writes, and SQLite cannot refuse its first write.
// TestRunInTransaction_HoldsWriteIntentBeforeItsReads pins this. A deferred
// transaction lost that race and failed a workspace delete with
// `delete workspace: database is locked`, a 500, which no restart repaired.
func (c *sqliteConn) withTransaction(ctx context.Context, fn func(tx *sqliteConn) error) error {
	if c.inTx() {
		return fn(c)
	}
	return store.RunAdminMembershipTransaction(ctx, &c.shared.adminMembership, func(held bool) error {
		return c.runTransaction(ctx, held, fn)
	})
}

func (c *sqliteConn) runTransaction(ctx context.Context, adminMembershipLocked bool, fn func(*sqliteConn) error) error {
	tx, err := c.shared.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin transaction: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	txConn := &sqliteConn{
		adminMembershipLocked: adminMembershipLocked,
		transactionContext:    ctx,
		shared:                c.shared,
		ks:                    c.ks,
		exec:                  tx,
		q:                     c.q.WithTx(tx),
	}
	if err := fn(txConn); err != nil {
		return err
	}
	commitErr := tx.Commit()
	if commitErr == nil {
		return nil
	}
	result := sqlutil.WithTransactionCancellation(ctx, commitErr)
	if errors.Is(commitErr, sql.ErrTxDone) && ctx.Err() != nil {
		return result
	}
	return store.TransactionCommitResult(result)
}

// closeCheckpointTimeout limits the WAL checkpoint that Close runs before it
// closes the database.
//
// The checkpoint needs the write lock, and the busy timeout of this database
// has no practical limit (see sqlitedb.Open). Without its own limit, a
// straggler that still holds the lock at shutdown would hold the close for
// about 24.8 days, and launchd or systemd would send SIGKILL long before. The
// close runs after lifecycle.ShutdownDrainTimeout at the latest, inside the
// one-minute reserve before that SIGKILL, and shares the reserve with the
// release of the runtime lease (up to 10s) before it. 20s leaves the rest of
// the reserve to the steps after it.
//
// The limit costs nothing that a later open does not recover. The modernc
// driver ends the busy wait and interrupts the copy when the context ends, and
// SQLite then leaves the WAL intact, so the next open replays it.
const closeCheckpointTimeout = 20 * time.Second

func (s *sqliteStore) Close() error {
	return s.close(closeCheckpointTimeout)
}

// close checkpoints the WAL, giving up after checkpointLimit, and then closes
// the database whatever the checkpoint did.
func (s *sqliteStore) close(checkpointLimit time.Duration) error {
	ctx, cancel := context.WithTimeout(context.Background(), checkpointLimit)
	defer cancel()
	// Flush the WAL before close to avoid a large WAL file on the next open.
	if _, err := s.conn.shared.db.ExecContext(ctx, "PRAGMA wal_checkpoint(TRUNCATE)"); err != nil {
		// Log but don't fail — the close itself is more important.
		slog.Warn("WAL checkpoint failed; closing the database anyway, and the next open recovers the WAL", "error", err)
	}
	return s.conn.shared.db.Close()
}

func (s *sqliteStore) ArtifactViewerLifetimes() store.ArtifactViewerLifetimeStore {
	return &artifactViewerLifetimeStore{conn: s.conn}
}
