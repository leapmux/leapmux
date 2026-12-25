// Package store defines the Hub storage abstraction layer.
//
// The Store interface provides all database operations needed by the Hub,
// grouped into domain-specific sub-stores. Implementations exist for
// SQLite (default), PostgreSQL, and MySQL-compatible backends.
package store

import (
	"context"
	"fmt"
	"time"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/hub/keystore"
	"github.com/leapmux/leapmux/internal/util/userid"
)

// Store is the top-level storage abstraction for the Hub.
type Store interface {
	Users() UserStore
	Sessions() SessionStore
	Workers() WorkerStore
	RegistrationKeys() RegistrationKeyStore
	Workspaces() WorkspaceStore
	UserSync() UserSyncStore
	Layout() LayoutStore
	CommandReceipts() CommandReceiptStore
	ArtifactViewerLifetimes() ArtifactViewerLifetimeStore
	LayoutEvents() LayoutEventStore
	WorkerTabPublications() WorkerTabPublicationStore
	WorkspaceSections() WorkspaceSectionStore
	WorkspaceSectionItems() WorkspaceSectionItemStore
	AccountKeys() AccountKeyStore
	OAuthProviders() OAuthProviderStore
	OAuthUserLinks() OAuthUserLinkStore
	PasskeyCredentials() PasskeyCredentialStore
	Settings() SettingsStore
	AltchaSalts() AltchaSaltsStore
	APITokens() APITokenStore
	DelegationTokens() DelegationTokenStore
	RevocationEvents() RevocationEventStore
	OAuthAuthorizationCodes() OAuthAuthorizationCodeStore
	OAuthClients() OAuthClientStore
	Cleanup() CleanupStore
	KeyMaintenance() KeyMaintenanceStore

	// Migrator returns the schema migration manager for this backend.
	Migrator() Migrator

	// Ping verifies connectivity to the underlying database.
	Ping(ctx context.Context) error

	// RunInTransaction executes fn within a transaction. The provided
	// Store is bound to the transaction.
	//
	// FN MAY RUN MORE THAN ONCE. A distributed backend resolves a
	// write-write conflict by aborting one transaction with a retryable
	// SQLSTATE and expects the client to run the whole unit of work again,
	// so an implementation may do exactly that. Two rules follow, and they
	// bind every caller:
	//
	//   - A result reported through a captured variable is FINE. A re-run
	//     overwrites it, so the caller reads the successful attempt's value.
	//   - State that ACCUMULATES is not: an append to a captured slice, a
	//     counter, a send on a channel, a lifecycle effect, a metric. The
	//     aborted attempt's contribution stays and the caller double-counts
	//     it. Do that work AFTER the transaction returns, from the values
	//     the callback assigned -- which is what every caller here does.
	//
	// Administrator removal can also restart the transaction to acquire the
	// administrator mutex before target-user locks. This applies to SQLite too.
	// A re-run repeats every read the callback performs, so a callback must
	// not assume it observes the database only once. Commit failures with an
	// uncertain outcome retain the CommitOutcomeUnknown marker so account
	// admission cannot treat them as confirmed rollbacks.
	RunInTransaction(ctx context.Context, fn func(tx Store) error) error

	// RunInUserAuthTransaction executes fn in a transaction after locking the
	// user's auth-state row. Credential creation, password rotation, and
	// user-wide revocation must use this boundary so their commit order is the
	// credential validity order. Nested calls reuse the current transaction.
	//
	// fn may run more than once, under the same rules RunInTransaction states.
	RunInUserAuthTransaction(ctx context.Context, userID userid.UserID, fn func(tx Store) error) error

	// Close releases any resources (connection pools, etc.).
	Close() error
}

// Migrator handles schema evolution for the storage backend.
type Migrator interface {
	// CurrentVersion returns the currently applied schema version.
	CurrentVersion(ctx context.Context) (int64, error)

	// LatestVersion returns the highest available migration version.
	LatestVersion() int64

	// Migrate applies all pending migrations up to the latest version.
	Migrate(ctx context.Context) error

	// MigrateTo applies or rolls back migrations to reach the target
	// version. Rollback support depends on the backend.
	MigrateTo(ctx context.Context, version int64) error
}

type UserStore interface {
	Create(ctx context.Context, p CreateUserParams) error
	GetByID(ctx context.Context, id string) (*User, error)
	// GetAuthIdentity returns the plaintext identity columns needed by bearer
	// validation and refresh generation checks without decrypting password_hash,
	// prefs, or pending_email_token.
	GetAuthIdentity(ctx context.Context, id string) (*UserAuthIdentity, error)
	GetByIDIncludeDeleted(ctx context.Context, id string) (*User, error)
	GetByUsername(ctx context.Context, username string) (*User, error)
	GetByEmail(ctx context.Context, email string) (*User, error)
	GetFirstAdmin(ctx context.Context) (*User, error)
	ExistsByUsername(ctx context.Context, username string) (bool, error)
	ExistsByEmail(ctx context.Context, email, excludeUserID string) (bool, error)
	// ConsumeVerificationAttempt atomically charges one attempt against
	// the user's pending verification (force-expiring on the 6th try)
	// and returns the post-update row. Returns ErrNotFound when there
	// is no pending verification to charge — callers should map that
	// to FailedPrecondition. The returned row is the source of truth
	// for the constant-time code comparison that follows.
	ConsumeVerificationAttempt(ctx context.Context, id string, now time.Time, maxAttempts int64) (*User, error)
	GetPrefs(ctx context.Context, id string) (string, error)
	// GetPrefsForUpdate reads the prefs blob locked against concurrent
	// writers (SELECT ... FOR UPDATE, or the SQLite self-assign write that
	// takes the writer lock). The lock is what makes the per-key
	// read-modify-write merge safe: two overlapping updates to different
	// keys would otherwise both read the same base blob and the second
	// commit would erase the first's key. Callers must hold a transaction.
	GetPrefsForUpdate(ctx context.Context, id string) (string, error)
	// LockForRemoval requires a transaction. It locks the current user and
	// reports whether the user is a live administrator. Missing and deleted
	// users report false. The lock remains held through account cleanup.
	// Administrator removal requests a complete transaction restart when the
	// administrator mutex was not acquired first. Ordinary users never require it.
	LockForRemoval(ctx context.Context, id string) (isAdmin bool, err error)

	// LockInitialSetup acquires an exclusive row lock on the singleton
	// initial_setup_lock table inside a transaction and reports whether any
	// active user already exists under that lock, so concurrent /setup requests
	// across Hub replicas serialize even while the users table is empty and
	// never read a stale snapshot under MySQL/TiDB REPEATABLE READ. Returns
	// ErrLockingReadOutsideTransaction outside a transaction.
	LockInitialSetup(ctx context.Context) (hasAny bool, err error)

	HasAny(ctx context.Context) (bool, error)
	Count(ctx context.Context) (int64, error)
	ListAll(ctx context.Context, p ListAllUsersParams) (Page[UserListItem], error)
	Search(ctx context.Context, p SearchUsersParams) (Page[UserListItem], error)
	UpdateProfile(ctx context.Context, p UpdateUserProfileParams) error
	UpdatePassword(ctx context.Context, p UpdateUserPasswordParams) error
	UpdateEmail(ctx context.Context, p UpdateUserEmailParams) error
	UpdateEmailVerified(ctx context.Context, p UpdateUserEmailVerifiedParams) error
	UpdateAdmin(ctx context.Context, p UpdateUserAdminParams) error
	UpdatePrefs(ctx context.Context, p UpdateUserPrefsParams) error
	// SetPendingEmail conditionally mints a verification code. It reports
	// false when a previous code is still inside its resend cooldown, so
	// the caller neither sends nor overwrites the live code.
	SetPendingEmail(ctx context.Context, p SetPendingEmailParams) (bool, error)
	PromotePendingEmail(ctx context.Context, id string) error
	ClearPendingEmail(ctx context.Context, id string) error
	// ClearPendingEmailCode drops an undelivered code and keeps the
	// pending address, so a failed send does not lose the only record of
	// what the account verifies. UnblockedAt is the failure-window deadline
	// instant the clear leaves behind: the mint gate and the reported
	// countdown then agree that one more short window (the failure
	// cooldown) must pass before the retry a failed send invites.
	ClearPendingEmailCode(ctx context.Context, p ClearPendingEmailCodeParams) error
	SetPendingRecovery(ctx context.Context, p SetPendingRecoveryParams) (bool, error)
	// ClearPendingRecovery clears an uncompleted recovery link; see
	// ClearPendingEmailCode for the stamp's meaning.
	ClearPendingRecovery(ctx context.Context, p ClearPendingRecoveryParams) error
	ConsumeRecoveryAttemptByToken(ctx context.Context, tokenHash string, now time.Time, maxAttempts int64) (*User, error)
	// GetByLiveRecoveryToken returns the account that still holds this
	// recovery token, with no attempt charge. Finish uses it so a
	// force-expired or reminted token cannot consume a ceremony minted
	// under a previous token.
	GetByLiveRecoveryToken(ctx context.Context, tokenHash string, now time.Time) (*User, error)
	// CompleteRecovery spends a live recovery token, bumps auth_generation, and
	// atomically emits a RevocationEventKindUserTokens event carrying the
	// committed AuthGeneration so peer Hubs evict cached credentials and close
	// active channels for the account.
	CompleteRecovery(ctx context.Context, p CompleteRecoveryParams) (*RecoveryRevocation, error)
	// Delete soft-deletes the user.
	Delete(ctx context.Context, id string) error
	// RevokeUserTokens increments the user's auth_generation epoch and
	// emits a durable user-token revocation event, carrying the new epoch,
	// in the same transaction. Returns the number of
	// rows affected (0 when no user row matches the id). The UPDATE has no
	// deleted_at guard, but the sole production caller
	// (RevokeAllUserCredentials) runs inside RunInUserAuthTransaction, whose
	// LockUserAuthState filters `deleted_at IS NULL` -- so a
	// revoke-after-soft-delete aborts the transaction before this runs rather
	// than firing teardown. Every revoke path revokes BEFORE soft-deleting, so
	// that ordering is not exercised; a delete flow must not be reordered to
	// soft-delete-then-revoke or the cross-process teardown is lost.
	// Idempotent with respect to missing rows, but each successful revoke is
	// a fresh revocation event because channels opened after an earlier
	// revoke still need the newer epoch.
	RevokeUserTokens(ctx context.Context, userID userid.UserID) (int64, error)
}

type SessionStore interface {
	Create(ctx context.Context, p CreateSessionParams) error
	GetByID(ctx context.Context, id string, now time.Time) (*UserSession, error)
	// Touch conditionally slides a session's expiry forward and returns the
	// number of rows updated. The UPDATE is guarded by last_active_at so a
	// recently-touched session matches zero rows; callers must extend an
	// in-memory lifecycle only when rowsAffected > 0, so cached deadlines
	// never advance past the un-updated DB expiry.
	Touch(ctx context.Context, p TouchSessionParams, now time.Time) (int64, error)
	// Delete ends one session because its HOLDER ended it -- Logout, or a
	// sweep that a password rotation drives. It emits
	// RevocationEventKindSession.
	Delete(ctx context.Context, id string) (int64, error)
	// Revoke ends one session because somebody TOOK IT AWAY from whoever
	// holds it: an administrator, or the account's owner from another device.
	// It deletes the same row Delete does and emits
	// RevocationEventKindSessionRevoked instead, which is the only durable
	// record that separates the two -- see that constant.
	Revoke(ctx context.Context, id string) (int64, error)
	// DeleteByUser ends EVERY session of one account. It emits no event, and
	// that is correct rather than an omission: each caller pairs it with
	// auth.RevokeAllUserCredentials in the same transaction, which advances
	// the account's credential epoch. An epoch bump is strictly stronger than
	// a per-session event -- it invalidates every credential the account
	// holds, sessions included -- so a second event would say less and cost
	// another row.
	DeleteByUser(ctx context.Context, userID userid.UserID) error
	// DeleteOthers ends every session of one account EXCEPT KeepID, for a
	// password change that keeps the caller signed in. It emits no event for
	// the same reason DeleteByUser does not: its caller bumps the account's
	// credential epoch, then restamps the kept session onto the new epoch.
	DeleteOthers(ctx context.Context, p DeleteOtherSessionsParams) error
	// RefreshAuthGeneration moves the kept current session onto the
	// user's latest auth_generation after a password change. Other
	// sessions remain deleted or stale.
	RefreshAuthGeneration(ctx context.Context, p RefreshSessionAuthGenerationParams) (int64, error)
	ListByUserID(ctx context.Context, p ListUserSessionsParams, now time.Time) (Page[UserSession], error)
	ListAllActive(ctx context.Context, p ListAllActiveSessionsParams, now time.Time) (Page[ActiveSession], error)
	ValidateWithUser(ctx context.Context, id string, now time.Time) (*SessionWithUser, error)
	// Elevate grants the session a fresh step-up window, replacing whatever
	// window it held. It returns the number of rows updated: zero when the
	// session is gone, expired, or owned by another user. It emits a
	// user_info event so every hub drops the cached UserInfo and re-reads
	// the new deadline without logging the user out.
	//
	// It writes ElevateSessionParams.ClampedExpiresAt, not the requested
	// deadline, so a grant longer than ElevationMaxTotal is unwritable.
	Elevate(ctx context.Context, p ElevateSessionParams, now time.Time) (int64, error)
	// SlideElevation extends a LIVE elevation and returns the rows updated.
	// The statement clamps the new deadline to the stored
	// elevation_proven_at plus ElevationMaxTotal, which the store binds
	// itself, so no caller can extend one past its cap.
	//
	// It deliberately emits no event: a cache still holding the shorter
	// deadline fails closed, and it expires on its own within the cache TTL.
	SlideElevation(ctx context.Context, p SlideSessionElevationParams, now time.Time) (int64, error)
	// DropElevation ends the session's elevation now, and emits the same
	// user_info event Elevate does -- here it must, because a cached longer
	// deadline would fail OPEN.
	DropElevation(ctx context.Context, p DropSessionElevationParams) (int64, error)
}

type WorkerStore interface {
	Create(ctx context.Context, p CreateWorkerParams) error
	GetByID(ctx context.Context, id string) (*Worker, error)
	// GetByIDIncludeDeleted returns the worker whatever its state; the caller
	// decides what a deleted row means.
	GetByIDIncludeDeleted(ctx context.Context, id string) (*Worker, error)
	// GetByAuthTokenHashIncludeDeleted returns the worker with this token digest whatever
	// its state. Ordinary authentication refuses a row with DeletedAt set;
	// self-deregistration confirms deletion of the retained row.
	GetByAuthTokenHashIncludeDeleted(ctx context.Context, hash []byte) (*Worker, error)
	// RotateAuthToken replaces only an active Worker's token digest. Deleted
	// and missing rows return zero without changing the digest.
	RotateAuthToken(ctx context.Context, p RotateWorkerAuthTokenParams) (int64, error)
	// GetByRegistrationAttemptID returns the worker a durable registration
	// attempt created, deleted rows included: recovery must tell a
	// completed-then-deleted attempt from an unknown one.
	GetByRegistrationAttemptID(ctx context.Context, attemptID string) (*Worker, error)
	GetOwned(ctx context.Context, p GetOwnedWorkerParams) (*Worker, error)
	// ListByUserID pages the user's ACTIVE workers only.
	ListByUserID(ctx context.Context, p ListWorkersByUserIDParams) (Page[Worker], error)
	// InventorySnapshot reads the enrollment revision and sorted active worker
	// IDs atomically in one read.
	InventorySnapshot(ctx context.Context, owner userid.UserID) (WorkerInventorySnapshot, error)
	ListAdmin(ctx context.Context, p ListWorkersAdminParams) (Page[WorkerWithOwner], error)
	// GetAdmin is the single-row form of ListAdmin: the worker plus the
	// owner projection, resolved by the SAME join. A caller that reads the
	// worker and then looks the owner up separately re-derives that
	// projection in Go and gets it wrong -- it cannot report OwnerDeleted
	// at all, and it reports a deleted owner's username where the listing
	// reports "". Soft-deleted workers are included, as ListAdmin includes
	// them for status=WORKER_STATUS_DELETED.
	GetAdmin(ctx context.Context, id string) (*WorkerWithOwner, error)
	UpdateLastSeen(ctx context.Context, id string) error
	// Deregister, ForceDeregister and MarkDeleted remove one worker. Each of them
	// also deletes the sealed account keys of that worker, and requires a new account
	// key when the owner has one, in the same transaction: a removed worker can hold
	// the current key.
	//
	// Deregister soft-deletes (sets deleted_at on) an ACTIVE worker the caller
	// registered and reports the rows it changed: 0 for a worker that is
	// already deleted. ForceDeregister is the same without the registrant
	// check, for administrators.
	Deregister(ctx context.Context, p DeregisterWorkerParams) (int64, error)
	ForceDeregister(ctx context.Context, id string) (int64, error)
	// MarkDeleted soft-deletes a live worker; a second call is a no-op.
	MarkDeleted(ctx context.Context, id string) error
	// MarkAllDeletedByUser soft-deletes every worker registered by
	// registeredBy. A zero id is ErrInvalidArgument, never a silent no-op:
	// binding "" would address every blank-registrant row for deletion, and
	// reporting success when it deleted nothing is the worse half of the same
	// mistake.
	MarkAllDeletedByUser(ctx context.Context, registeredBy userid.UserID) error
}

// RegistrationKeySoftDeleteOffset is how far into the past SoftDelete
// pushes a key's expires_at. One second is enough to fail liveness
// checks while staying well within the cleanup loop's retention window.
const RegistrationKeySoftDeleteOffset = -time.Second

// RegistrationKeyStore manages short-lived worker registration keys.
type RegistrationKeyStore interface {
	Create(ctx context.Context, p CreateRegistrationKeyParams) error
	// GetByID returns the row regardless of expiry; callers that want
	// liveness must check ExpiresAt themselves. Returns ErrNotFound when
	// no row exists with the given id.
	GetByID(ctx context.Context, id string) (*WorkerRegistrationKey, error)
	// GetByKeyHash returns the row for a key digest, regardless of expiry.
	GetByKeyHash(ctx context.Context, hash []byte) (*WorkerRegistrationKey, error)

	// GetOwned returns the row only if it exists AND was created by
	// p.CreatedBy. Returns ErrNotFound for both "no such key" and "key is
	// someone else's" — collapsing them avoids leaking an oracle on
	// other users' keys. A zero CreatedBy is ErrNotFound too: it is an
	// ownership gate, so it must never bind a blank owner (see OwnerFilter).
	GetOwned(ctx context.Context, p GetOwnedRegistrationKeyParams) (*WorkerRegistrationKey, error)
	// Extend atomically rewrites ExpiresAt iff the row is owned by
	// CreatedBy and still live (current expires_at > now). Returns
	// rows-affected: 0 means the row is missing, not owned, or was
	// concurrently consumed/expired — closing the resurrection race
	// against a concurrent Consume. The caller still owns the
	// service-level anti-spam buffer check.
	Extend(ctx context.Context, p ExtendRegistrationKeyParams) (int64, error)
	// SoftDelete pushes ExpiresAt into the past for a live row owned by
	// CreatedBy. Returns rows-affected: 0 means missing, not owned, or
	// already dead (expired, consumed or revoked); callers map it to
	// NotFound. A dead row keeps its ExpiresAt, so the purge still finds it
	// by age.
	SoftDelete(ctx context.Context, p SoftDeleteRegistrationKeyParams) (int64, error)
	// AdminSoftDelete is the operator-driven counterpart to SoftDelete:
	// it pushes ExpiresAt into the past for a live row without an
	// ownership check. Returns rows-affected: 0 means missing or already
	// dead. Used by `admin worker reg-key revoke` to defuse a leaked key
	// regardless of its creator.
	AdminSoftDelete(ctx context.Context, id string) (int64, error)
	// Consume atomically marks a *live* row as soft-deleted and returns
	// it. Returns ErrNotFound if the row is missing or already expired
	// (so callers can map the result to Unauthenticated).
	Consume(ctx context.Context, id string) (*WorkerRegistrationKey, error)
	// ListAdmin returns registration keys for `admin worker reg-key list`.
	// IncludeExpired=false is the default and hides revoked/expired rows;
	// IncludeExpired=true surfaces the full table for forensics within the
	// cleanup retention window.
	ListAdmin(ctx context.Context, p ListRegistrationKeysAdminParams) (Page[WorkerRegistrationKeyWithCreator], error)
}

type WorkspaceStore interface {
	Create(ctx context.Context, p CreateWorkspaceParams) error
	ReservePin(ctx context.Context, p PinReservation) error
	// ConsumePin removes the reservation only when its expiration exceeds p.ExpiresMS.
	ConsumePin(ctx context.Context, p PinReservation) (bool, error)
	LivePinReservations(ctx context.Context, owner userid.UserID, workerID string, pinIDs []string, cutoffMS int64) ([]string, error)
	// ExpirePinReservationsByIDs removes expired checkout_pin_reservations rows
	// for the given owner, worker, and pin IDs whose expiration is at or before
	// cutoffMS. Scoped to the caller's batch so CheckPinRetirement never sweeps
	// unrelated users' rows inside a request transaction.
	ExpirePinReservationsByIDs(ctx context.Context, owner userid.UserID, workerID string, pinIDs []string, cutoffMS int64) (int64, error)
	GetByID(ctx context.Context, id string) (*Workspace, error)
	GetByIDIncludeDeleted(ctx context.Context, id string) (*Workspace, error)
	// LockForArtifactViewer requires a transaction and includes deleted rows.
	// Acquire multiple workspace locks in sorted order.
	LockForArtifactViewer(ctx context.Context, id string) (*Workspace, error)
	// ListByIDs returns the non-deleted workspace rows whose id is in
	// `ids`. Missing or deleted ids are silently dropped from the
	// result. Empty `ids` returns nil with no DB call. The CLI's
	// requested-workspace paths (`tab list`, `/ws/userevents`
	// subscribe) use this to verify a batch of refs in a single query.
	ListByIDs(ctx context.Context, ids []string) ([]Workspace, error)
	// ListAccessible returns every non-deleted workspace the user owns, active or
	// archived, newest first.
	ListAccessible(ctx context.Context, p ListAccessibleWorkspacesParams) ([]Workspace, error)
	// ListActive is ListAccessible without the archived workspaces. With an IDPrefix,
	// both of them sort by ID instead.
	ListActive(ctx context.Context, p ListAccessibleWorkspacesParams) ([]Workspace, error)
	// ListArchived pages the archived workspaces in the order of the sidebar.
	ListArchived(ctx context.Context, p ListArchivedWorkspacesParams) (ArchivedWorkspacePage, error)
	// UpdateMeta replaces the sealed metadata of a live workspace, and increases its
	// revision. It reports 0 rows when the stored revision differs from
	// ExpectedRevision.
	UpdateMeta(ctx context.Context, p UpdateWorkspaceMetaParams) (int64, error)
	SetPinned(ctx context.Context, p SetWorkspacePinnedParams) (int64, error)
	SoftDelete(ctx context.Context, p SoftDeleteWorkspaceParams) (int64, error)
	SoftDeleteAllByUser(ctx context.Context, ownerUserID userid.UserID) error
}

// LayoutStore manages the normalized Hub layout tables: layout_nodes,
// layout_floating_windows, layout_tabs, native_agent_tab_lineages, and
// workspace_checkout_pins. Every query binds user_id through userid.OwnerFilter.
type LayoutStore interface {
	// Nodes
	ListNodesByWorkspaces(ctx context.Context, userID userid.UserID, workspaceIDs []string) ([]LayoutNode, error)
	ListNodesByWorkspace(ctx context.Context, userID userid.UserID, workspaceID string) ([]LayoutNode, error)
	ListNodesByIDs(ctx context.Context, userID userid.UserID, nodeIDs []string) ([]LayoutNode, error)
	GetNode(ctx context.Context, userID userid.UserID, nodeID string) (*LayoutNode, error)
	LocateTile(ctx context.Context, userID userid.UserID, tileID string) (*LayoutNode, error)
	UpsertNode(ctx context.Context, p UpsertLayoutNodeParams) error
	UpdateNodesWorkspace(ctx context.Context, userID userid.UserID, nodeIDs []string, workspaceID string) error
	DeleteNodesByIDs(ctx context.Context, userID userid.UserID, nodeIDs []string) error
	DeleteNodesByWorkspace(ctx context.Context, userID userid.UserID, workspaceID string) error

	// Floating windows
	ListFloatingWindowsByWorkspaces(ctx context.Context, userID userid.UserID, workspaceIDs []string) ([]LayoutFloatingWindow, error)
	ListFloatingWindowsByWorkspace(ctx context.Context, userID userid.UserID, workspaceID string) ([]LayoutFloatingWindow, error)
	GetFloatingWindow(ctx context.Context, userID userid.UserID, windowID string) (*LayoutFloatingWindow, error)
	UpsertFloatingWindow(ctx context.Context, p UpsertLayoutFloatingWindowParams) error
	DeleteFloatingWindow(ctx context.Context, userID userid.UserID, windowID string) error
	DeleteFloatingWindowsByWorkspace(ctx context.Context, userID userid.UserID, workspaceID string) error

	// Tabs (all SELECTs LEFT JOIN native_agent_tab_lineages on (user_id, tab_id))
	ListTabsByWorkspaces(ctx context.Context, userID userid.UserID, workspaceIDs []string) ([]LayoutTab, error)
	ListTabsByWorkspace(ctx context.Context, userID userid.UserID, workspaceID string) ([]LayoutTab, error)
	ListTabsByTile(ctx context.Context, userID userid.UserID, tileID string) ([]LayoutTab, error)
	ListTabsByIDs(ctx context.Context, userID userid.UserID, tabIDs []string) ([]LayoutTab, error)
	ListTabsByParentIDs(ctx context.Context, userID userid.UserID, parentTabIDs []string) ([]LayoutTab, error)
	ListTabsByIDPrefix(ctx context.Context, p ListLayoutTabsByIDPrefixParams) ([]LayoutTab, error)
	GetTab(ctx context.Context, userID userid.UserID, tabID string) (*LayoutTab, error)
	LocateTab(ctx context.Context, p LocateLayoutTabParams) (*LayoutTab, error)
	ListOwnedTabsByWorker(ctx context.Context, userID userid.UserID, workerID string) ([]OwnedTab, error)
	GetOwnedTabState(ctx context.Context, userID userid.UserID, workerID, tabID string) (*OwnedTab, error)
	UpsertTab(ctx context.Context, p UpsertLayoutTabParams) error
	RepointTabsTile(ctx context.Context, p RepointTabTileParams) error
	RepointTabsTileBulk(ctx context.Context, p RepointTabsTileBulkParams) error
	UpdateTabParent(ctx context.Context, p UpdateTabParentParams) error
	DetachTabsByParentIDs(ctx context.Context, p DetachTabsByParentIDsParams) (int64, error)
	UpdateTabPresentation(ctx context.Context, p UpdateTabPresentationParams) error
	DeleteTabsByIDs(ctx context.Context, userID userid.UserID, tabIDs []string) error
	DeleteTabsByWorkspace(ctx context.Context, userID userid.UserID, workspaceID string) error

	// Native agent tab lineages (permanent reservations until user deletion)
	GetNativeAgentLineage(ctx context.Context, userID userid.UserID, tabID string) (*NativeAgentTabLineage, error)
	ListNativeAgentLineagesByRoot(ctx context.Context, userID userid.UserID, workerID, rootAgentID string) ([]NativeAgentTabLineage, error)
	UpsertNativeAgentLineage(ctx context.Context, p UpsertNativeAgentLineageParams) error

	// Workspace checkout pins
	ListCheckoutPinsByWorkspaces(ctx context.Context, userID userid.UserID, workspaceIDs []string) ([]WorkspaceCheckoutPin, error)
	ListCheckoutPinsByWorkspace(ctx context.Context, userID userid.UserID, workspaceID string) ([]WorkspaceCheckoutPin, error)
	ListCheckoutPinsByWorkerAndIDs(ctx context.Context, userID userid.UserID, workerID string, pinIDs []string) ([]WorkspaceCheckoutPin, error)
	UpsertCheckoutPin(ctx context.Context, p UpsertCheckoutPinParams) error
	DeleteCheckoutPin(ctx context.Context, userID userid.UserID, workspaceID, pinID string) (int64, error)
	DeleteCheckoutPinsByWorkspace(ctx context.Context, userID userid.UserID, workspaceID string) error
}

// CommandReceiptStore manages idempotency receipts for LayoutService.ExecuteLayoutCommands.
// Response payloads are sealed and opened transparently at the store boundary.
type CommandReceiptStore interface {
	GetCommandReceipt(ctx context.Context, userID userid.UserID, idempotencyKey string) (*CommandReceipt, error)
	ListCommandReceiptsByKeys(ctx context.Context, userID userid.UserID, idempotencyKeys []string) ([]CommandReceipt, error)
	InsertCommandReceipt(ctx context.Context, p InsertCommandReceiptParams) error
}

// UserSyncStore manages monotonic per-user sync revisions and lane-scoped client ack watermarks.
type UserSyncStore interface {
	// EnsureAndLockRev locks the user's sync head row (creating it at rev 0 if
	// absent) inside the active transaction without advancing rev. Callers use
	// this to acquire the per-user serialization lock in strict lock order
	// before checking whether any mutation will commit, then call
	// EnsureAndBumpRev only when state actually changes.
	EnsureAndLockRev(ctx context.Context, userID userid.UserID) (uint64, error)
	// EnsureAndBumpRev locks the user's sync head row (creating it if absent) inside the
	// active transaction, increments rev by 1, and returns the new rev.
	EnsureAndBumpRev(ctx context.Context, userID userid.UserID) (uint64, error)
	// GetRev returns the user's current sync rev (0 when no row exists yet).
	GetRev(ctx context.Context, userID userid.UserID) (uint64, error)
	// UpsertClientAck monotonically advances last_client_seq for (userID, clientID).
	UpsertClientAck(ctx context.Context, userID userid.UserID, clientID string, clientSeq uint64, updatedAt time.Time) error
	// GetClientAck returns the stored last_client_seq for (userID, clientID), or 0 when absent.
	GetClientAck(ctx context.Context, userID userid.UserID, clientID string) (uint64, error)
	// ListClientAcksByPrefix returns all client acks for userID in the half-open range [lower, upper).
	ListClientAcksByPrefix(ctx context.Context, userID userid.UserID, lower, upper string) ([]ClientAck, error)
	// PruneClientAcksBefore deletes stale client ack rows older than before across all users.
	PruneClientAcksBefore(ctx context.Context, before time.Time) (int64, error)
}

// APITokenStore manages durable bearer tokens (CLI / future external).
type APITokenStore interface {
	Create(ctx context.Context, p CreateAPITokenParams) error
	GetByID(ctx context.Context, id string) (*APIToken, error)
	// Elevate grants the credential a fresh step-up window, replacing
	// whatever it held, and emits a user_info event so the watcher's replay
	// re-reads the deadline. Returns the rows updated: 0 means the row is
	// gone, revoked, expired, or owned by somebody else.
	//
	// A command-line credential can elevate AT ALL because the gate that
	// protects hub settings, the user surface and the mint would otherwise
	// admit it unconditionally -- it had no row to stamp, so possession of
	// the credential file was the whole of the check. The factor is proven
	// in a browser (the /oauth/step-up ceremony), which is the only
	// place a person can answer a password or a passkey prompt.
	//
	// A DELEGATION token deliberately has no equivalent. It is minted by a
	// worker for an agent that reads untrusted input, and there is nobody to
	// prompt.
	//
	// It writes ElevateAPITokenParams.ClampedExpiresAt, not the requested
	// deadline, so a grant longer than ElevationMaxTotal is unwritable.
	Elevate(ctx context.Context, p ElevateAPITokenParams, now time.Time) (int64, error)
	// SlideElevation extends a LIVE elevation and returns the rows updated.
	// The statement clamps the new deadline to elevation_proven_at plus
	// ElevationMaxTotal, which the store binds itself, so no caller can
	// extend one past its cap. It emits no event: a stale SHORTER deadline
	// fails closed.
	SlideElevation(ctx context.Context, p SlideAPITokenElevationParams, now time.Time) (int64, error)
	// DropElevation ends the credential's elevation now, and emits the same
	// user_info event Elevate does -- here it must, because a cached longer
	// deadline would otherwise keep granting.
	DropElevation(ctx context.Context, p DropAPITokenElevationParams) (int64, error)
	// ListByUser pages one user's own live tokens, keyset on created_at.
	ListByUser(ctx context.Context, p ListAPITokensByUserParams) (Page[APIToken], error)
	// ListAll pages every live api_token across users with the owner username
	// (LEFT JOIN users), replacing the admin CLI's per-user fanout. Keyset on
	// created_at.
	ListAll(ctx context.Context, p ListAllAPITokensParams) (Page[APITokenWithOwner], error)
	Touch(ctx context.Context, id string) error
	// RotateRefresh atomically replaces the access/refresh secrets and emits a
	// cache-only rotation event when its compare-and-swap succeeds.
	RotateRefresh(ctx context.Context, p RotateAPITokenRefreshParams) (int64, error)
	Revoke(ctx context.Context, id string) (int64, error)
	// RevokeOwned revokes one token only when userID owns it, with the owner
	// equality inside the statement. Returns 0 when the row is missing,
	// already revoked, or owned by somebody else -- the three cases a
	// self-service caller must not be able to tell apart.
	RevokeOwned(ctx context.Context, p RevokeOwnedAPITokenParams) (int64, error)
	// RevokeByUser bulk-revokes every live api_tokens row for userID and
	// returns the count of rows affected. Hooked from admin commands that
	// kill the user's auth basis (delete, password reset,
	// force-logout-all) so api bearers die alongside delegation tokens.
	// It emits no per-token events: the user-wide RevokeUserTokens event
	// (generation-bearing) invalidates every credential atomically, so
	// per-row events would be redundant.
	//
	// It is RevokeOthers with no exclusion, and it stays a method of its own
	// for the reason SessionStore keeps DeleteByUser beside DeleteOthers: a
	// caller that means "every row" says so, rather than binding an empty
	// field that a reader must recognise as the whole-set case.
	RevokeByUser(ctx context.Context, userID userid.UserID) (int64, error)
	// RevokeOthers bulk-revokes every live api_tokens row for p.UserID
	// EXCEPT p.KeepID, and returns the count of rows affected. The twin of
	// SessionStore.DeleteOthers, and the self-service password change is the
	// caller both exist for: it revokes every other credential the account
	// holds and keeps the one that asked, whether that is a browser session
	// or a command-line credential.
	//
	// It emits no per-token events, for the reason RevokeByUser gives.
	// The caller pairs it with RefreshAuthGeneration, because the epoch bump
	// that follows would otherwise refuse the kept row on its next request.
	RevokeOthers(ctx context.Context, p RevokeOtherAPITokensParams) (int64, error)
	// RefreshAuthGeneration moves the kept command-line credential onto the
	// user's latest auth_generation after a password change, and returns the
	// rows affected. Zero means the row is gone or already revoked. The twin
	// of SessionStore.RefreshAuthGeneration.
	RefreshAuthGeneration(ctx context.Context, p RefreshAPITokenAuthGenerationParams) (int64, error)
}

// DelegationTokenStore manages worker-minted ephemeral tokens.
type DelegationTokenStore interface {
	Create(ctx context.Context, p CreateDelegationTokenParams) error
	GetByID(ctx context.Context, id string) (*DelegationToken, error)
	// ListAll pages every delegation token across users with the owner username
	// (LEFT JOIN users), replacing the admin CLI's per-user fanout. Keyset on
	// created_at.
	ListAll(ctx context.Context, p ListAllDelegationTokensParams) (Page[DelegationTokenWithOwner], error)
	ListActiveByUser(ctx context.Context, userID userid.UserID, now time.Time) ([]DelegationToken, error)
	Touch(ctx context.Context, id string) error
	// Renew moves expires_at of a live token and keeps its secret. A token is
	// live when it passes each liveness test that the bearer validator applies
	// to its row:
	//   - It is not revoked.
	//   - It is not expired at p.Now. The comparison is expires_at > p.Now,
	//     because auth.IsExpired treats the recorded instant itself as expired.
	//   - Its user is not deleted.
	//   - It is not behind the auth_generation of its user. A privilege
	//     reduction bumps that generation and revokes no row.
	// It returns the number of rows that it changed: 1, or 0 for an unknown
	// token or a token that is not live.
	Renew(ctx context.Context, p RenewDelegationTokenParams) (int64, error)
	Revoke(ctx context.Context, id string) (int64, error)
	// RevokeByUser bulk-revokes every non-revoked delegation token for
	// the given user (already-expired but not-yet-revoked rows are
	// revoked too -- harmless, since an expired token cannot
	// authenticate). Returns the count of rows affected. Hooked from
	// auth flows (logout, password change,
	// account deactivation) so the plan's "user-session revocation
	// propagated by hub" requirement holds: the spawned-agent
	// bearers tied to that user die at the hub the moment the user's
	// auth basis goes away. Like the api-token counterpart it emits no
	// per-token events; the user-wide RevokeUserTokens event carries the
	// generation-bearing signal.
	RevokeByUser(ctx context.Context, userID userid.UserID) (int64, error)
}

// Credential lifecycle event kinds. revocation_events.kind stores these
// ordinals, and its CHECK refuses the UNSPECIFIED zero, so an event that never
// stated its kind fails the insert rather than reaching a consumer that cannot
// classify it.
const (
	// RevocationEventKindSession is a session that ENDED. The user signed
	// out, or a password rotation swept the account. It closes the
	// session's streams and drops its cached UserInfo.
	RevocationEventKindSession = leapmuxv1.RevocationEventKind_REVOCATION_EVENT_KIND_SESSION
	// RevocationEventKindSessionRevoked is a session that somebody TOOK AWAY:
	// an administrator, or the account's owner from another device. It carries
	// the same subject and the same consumer handling as
	// RevocationEventKindSession -- the two differ only in what they say
	// about WHO ended the session, and one reader needs that.
	//
	// A per-session revoke does not move the account's auth generation,
	// deliberately: it must not sign the user's other sessions out. So the
	// credential epoch cannot separate it from a plain sign-out, and the
	// deleted row cannot either, because both paths delete the row. A
	// step-up mutation that waits on the user-auth lock TOLERATES an absent
	// acting session, or a legitimate sign-out in another tab would roll
	// the change back -- and without this kind that tolerance would cover a
	// revoke as well, so a queued passkey deletion would commit on the
	// authority of a session that was already taken away. This kind is the
	// fact that separates the two. See recheckActingSessionUnderLock.
	RevocationEventKindSessionRevoked   = leapmuxv1.RevocationEventKind_REVOCATION_EVENT_KIND_SESSION_REVOKED
	RevocationEventKindAPIToken         = leapmuxv1.RevocationEventKind_REVOCATION_EVENT_KIND_API_TOKEN
	RevocationEventKindAPITokenRotation = leapmuxv1.RevocationEventKind_REVOCATION_EVENT_KIND_API_TOKEN_ROTATION
	RevocationEventKindDelegationToken  = leapmuxv1.RevocationEventKind_REVOCATION_EVENT_KIND_DELEGATION_TOKEN
	RevocationEventKindUserTokens       = leapmuxv1.RevocationEventKind_REVOCATION_EVENT_KIND_USER_TOKENS
	// RevocationEventKindUserInfo is a cache-invalidation signal rather
	// than a credential revocation: an admin changed a user's cached
	// profile state (e.g. IsAdmin), so consumers must drop their cached
	// UserInfo without logging the user out. It carries
	// SubjectID=UserID=the user id and generation 0 (not generation-bearing).
	RevocationEventKindUserInfo = leapmuxv1.RevocationEventKind_REVOCATION_EVENT_KIND_USER_INFO
	// RevocationEventKindAPITokenPolicy is a cache-only invalidation signal for
	// one API token after an OAuth app policy change (elevation_allowed toggled
	// or effective scope ceiling widened). Consumers drop cached UserInfo for
	// SubjectID (the token ID) without canceling leases or closing channels.
	// Carries SubjectID=token ID, UserID=token owner, UserAuthGeneration=0.
	RevocationEventKindAPITokenPolicy = leapmuxv1.RevocationEventKind_REVOCATION_EVENT_KIND_API_TOKEN_POLICY
	// RevocationEventKindAPITokenNarrowed is a policy-generation-selective
	// teardown signal for one API token whose effective scope ceiling narrowed.
	// Consumers evict cached UserInfo, cancel leases, and close channels
	// authenticated below PolicyGeneration, sparing post-narrowing reconnects.
	RevocationEventKindAPITokenNarrowed = leapmuxv1.RevocationEventKind_REVOCATION_EVENT_KIND_API_TOKEN_NARROWED
)

// RevocationEvent is a durable credential lifecycle fact before publication.
// IDs are generated by application code; watcher cursors never use this id.
type RevocationEvent struct {
	ID                 string
	Kind               leapmuxv1.RevocationEventKind
	SubjectID          string
	UserID             string
	UserAuthGeneration int64
	PolicyGeneration   int64
	CreatedAt          time.Time
}

// PublishedRevocationEvent is the watcher-facing stream record. Seq is
// assigned gaplessly when pending events are published.
type PublishedRevocationEvent struct {
	Seq         int64
	Event       RevocationEvent
	PublishedAt time.Time
}

type AcquireHubRuntimeLeaseParams struct {
	HolderID     string
	PublishLimit int32
	// LeaseDuration is applied relative to the database's current time.
	LeaseDuration time.Duration
}

type RenewHubRuntimeLeaseParams struct {
	HolderID  string
	CursorSeq int64
	// LeaseDuration is applied relative to the database's current time.
	LeaseDuration time.Duration
}

type ReacquireHubRuntimeLeaseParams struct {
	HolderID string
	// CursorSeq is the position the holder already reached. Reacquisition
	// keeps it, where acquisition fences to the current head of the stream.
	CursorSeq int64
	// LeaseDuration is applied relative to the database's current time.
	LeaseDuration time.Duration
}

type CompactRevocationEventsParams struct {
	Cutoff time.Time
}

// RevocationEventStore manages durable pending revocation events and their
// published sequence numbers. PublishPending atomically assigns gapless seq
// values under the singleton sequence row lock.
type RevocationEventStore interface {
	PublishPending(ctx context.Context, limit int32) (int64, error)
	// AcquireHubRuntimeLease publishes at most PublishLimit pending events and
	// records the resulting sequence fence while acquiring the singleton Hub
	// lease. It returns ErrHubAlreadyRunning while another live holder exists.
	AcquireHubRuntimeLease(ctx context.Context, p AcquireHubRuntimeLeaseParams) (int64, error)
	// RenewHubRuntimeLease atomically advances the cursor and renews the live
	// singleton lease. It returns false after expiry, takeover, or removal.
	RenewHubRuntimeLease(ctx context.Context, p RenewHubRuntimeLeaseParams) (bool, error)
	// ReacquireHubRuntimeLease re-takes the singleton lease for a holder whose
	// process could not renew -- a suspended laptop, a paused VM, a long stall,
	// or a local clock that reported a lapse while the database row was still
	// live. It keeps CursorSeq instead of fencing to the head of the stream, so
	// no revocation published during the stall is skipped. It returns
	// ErrHubAlreadyRunning while ANY other holder's row is present, live or
	// expired: that holder possibly consumed and compacted past this cursor.
	// The caller's own row is released first, so a still-live own row becomes a
	// force-renewal rather than a false rival.
	ReacquireHubRuntimeLease(ctx context.Context, p ReacquireHubRuntimeLeaseParams) error
	ReleaseHubRuntimeLease(ctx context.Context, holderID string) (int64, error)
	ListPublishedAfter(ctx context.Context, afterSeq int64, limit int32) ([]PublishedRevocationEvent, error)
	MaxPublishedSeq(ctx context.Context) (int64, error)
	// SessionWasRevoked reports whether an administrator or the account's
	// owner took the given session away, by looking for a
	// RevocationEventKindSessionRevoked row.
	// Pending and published events both count: the fact is the insert, and
	// the sequence number only orders the broadcast.
	//
	// The read is by subject_id, and idx_revocation_events_session_revoked
	// serves it in every dialect. sqlite and postgres declare it PARTIAL on
	// kind = 2 (RevocationEventKindSessionRevoked), so an insert of any OTHER kind -- which is
	// every kind but the rarest -- writes no index entry at all. mysql has no
	// partial index, so it leads with kind instead: the one kind this asks
	// about occupies a contiguous range, and every event pays one entry.
	//
	// TWO callers reach it, and both from a rare path: the
	// absent-acting-session case of recheckActingSessionUnderLock, and the
	// same case in refuseIfActingAuthorityMovedFrom. A request gets there only
	// when its own session row disappeared while it waited on the user-auth
	// lock, and it still HOLDS that lock while this runs -- which is why the
	// read must not degrade to a scan.
	//
	// The cleanup pass compacts published events on a seven-day retention,
	// which is longer than any lock wait by many orders, so the pass can
	// never compact a revoke away while a request waits on it.
	SessionWasRevoked(ctx context.Context, sessionID string) (bool, error)
}

// OAuthAuthorizationCodeStore manages RFC 6749 section 4.1 one-shot codes.
type OAuthAuthorizationCodeStore interface {
	Create(ctx context.Context, p CreateOAuthAuthorizationCodeParams) error
	// Get returns the row WHATEVER its state, consumed and expired included.
	// The REPLAY path needs it: RFC 6749 section 4.1.2 requires the server to
	// revoke the credential a replayed code already produced, and only a
	// consumed row names that credential.
	Get(ctx context.Context, codeHash []byte) (*OAuthAuthorizationCode, error)
	GetActive(ctx context.Context, codeHash []byte, now time.Time) (*OAuthAuthorizationCode, error)
	Consume(ctx context.Context, codeHash []byte, now time.Time) error
	// MarkMinted records which credential the exchange produced -- an app
	// credential or a session, as the reference states -- so a later replay of
	// the same code can revoke it. RFC 6749 section 4.1.2 requires exactly
	// that, and without the stamp there was nothing to name.
	MarkMinted(ctx context.Context, codeHash []byte, minted CredentialRef) error
	// ConsumeActiveForUserClient spends this account's outstanding codes for
	// an app -- the DISCONNECT path, which must not leave a consent granted
	// seconds before it redeemable into a fresh credential.
	ConsumeActiveForUserClient(ctx context.Context, clientID string, user userid.UserID, now time.Time) (int64, error)
}

// OAuthClientStore manages registered apps.
//
// Every write carries the CALLER into the statement rather than trusting a
// check the service ran first: a read-then-write pair leaves a window in which
// the row changes hands between the two. See UpdateOAuthClientParams.
type OAuthClientStore interface {
	// Create inserts the row and returns it AS THE DATABASE WROTE IT -- the
	// DB-defaulted created_at/updated_at and the projected icon presence --
	// so a registration response is the row's truth rather than a Go-side
	// projection of the INSERT parameters. MySQL has no RETURNING; its
	// adapter pays one follow-up read.
	Create(ctx context.Context, p CreateOAuthClientParams) (*OAuthClient, error)
	// Get returns the app WHATEVER its state, revoked included. A revoked app
	// must still be readable: bearer validation joins it to refuse a live
	// credential on a retired app, and the disconnect surface has to identify
	// what it revoked.
	Get(ctx context.Context, clientID string) (*OAuthClient, error)
	// LockForElevation locks the live app registration against policy changes
	// until the caller's transaction ends. It returns ErrNotFound when the
	// app is missing, retired, or cannot elevate.
	LockForElevation(ctx context.Context, clientID string) error
	// LockActive locks an active (unrevoked) app registration in shared mode
	// until the caller's transaction ends so a concurrent Revoke waits before
	// retiring the app and sweeping its credentials. Returns ErrNotFound when
	// the app is missing or already revoked.
	LockActive(ctx context.Context, clientID string) error
	// GetIcon reads the icon bytes, their media type, and the facts that gate
	// serving them, for the /oauth/apps/<id>/icon asset endpoint. It is a
	// separate read because the full-row queries carry only whether an icon
	// exists -- the bytes would put 64 KiB on every token exchange otherwise.
	GetIcon(ctx context.Context, clientID string) (*OAuthClientIcon, error)
	// UpsertBuiltIn inserts one built-in registration on a fresh database and
	// reconciles the build's constants on an existing one. The conflict
	// branch rewrites ONLY the constant columns, so elevation_allowed, the
	// vouch, revocation and the row's own history survive every boot. See
	// SeedBuiltIns, which is the only caller.
	UpsertBuiltIn(ctx context.Context, p UpsertBuiltInClientParams) error
	// List pages apps: the user's own registrations, plus the whole hub-wide
	// catalogue when p.IncludeHubWide says the reader is an administrator --
	// one statement for both questions, so the two listings cannot drift in
	// what they select or how they order.
	List(ctx context.Context, p ListOAuthClientsParams) (Page[OAuthClient], error)
	// Update edits an app registration. When the scope ceiling changes, it
	// atomically emits and returns RevocationEventKindAPITokenNarrowed (at the
	// bumped policy_generation) for live tokens whose effective grant narrowed
	// and RevocationEventKindAPITokenPolicy for live tokens whose effective
	// grant widened.
	Update(ctx context.Context, p UpdateOAuthClientParams) (int64, []CredentialEvent, error)
	// SetElevationAllowed toggles the one field the app list changes inline,
	// and the ONE field a built-in registration may still change: an operator
	// who does not want `leapmux control admin ...` to elevate must be able to
	// say so. When the value actually flips, it atomically emits and returns
	// RevocationEventKindAPITokenPolicy for every live token of the app.
	SetElevationAllowed(ctx context.Context, p SetOAuthClientElevationAllowedParams) (int64, []CredentialEvent, error)
	SetIcon(ctx context.Context, p SetOAuthClientIconParams) (int64, error)
	SetVerified(ctx context.Context, p SetOAuthClientVerifiedParams) (int64, error)
	// Revoke retires the app. It is the verb the surface offers, because a
	// hard delete of an app with live credentials is refused by the RESTRICT
	// foreign key -- and because revocation is what the caller can cascade
	// with each credential's lifecycle effects.
	Revoke(ctx context.Context, p OAuthClientOwnershipParams) (int64, error)
	// Delete hard-deletes an app that never held a credential. The foreign key
	// refuses it otherwise, which is the point: a delete that silently
	// orphaned credentials would be worse than a refusal.
	//
	// It clears the app's AUTHORIZATION CODES first, in the same transaction.
	// Those point at the app under the same RESTRICT foreign key but are
	// one-shot artifacts of a flow, so an app that ran a single abandoned
	// authorization flow would otherwise be undeletable, with a foreign-key
	// error naming a table the operator has no surface for. api_tokens is not
	// cleared: a revoked credential is history, and the delete refuses while
	// one exists.
	Delete(ctx context.Context, p OAuthClientOwnershipParams) (int64, error)
	// RevokeTokens is the cascade of an APP REVOCATION: every user's
	// credentials for the app. Atomically emits and returns
	// RevocationEventKindAPIToken for each revoked credential.
	RevokeTokens(ctx context.Context, clientID string) (int64, []CredentialEvent, error)
	// RevokeUserTokens is the per-user cascade a DISCONNECT runs. Atomically
	// emits and returns RevocationEventKindAPIToken for each revoked credential.
	RevokeUserTokens(ctx context.Context, clientID string, user userid.UserID) (int64, []CredentialEvent, error)
	// CountLiveTokens reports how many LIVE credentials the app holds across
	// every user. It answers "what can this app still do", which is what the
	// app listing shows.
	CountLiveTokens(ctx context.Context, clientID string) (int64, error)
	// CountLiveTokensByClients is CountLiveTokens batched over a page's worth
	// of apps: one GROUP BY round trip instead of one query per row, for the
	// listing surfaces. Ids with no live credential are absent from the map.
	CountLiveTokensByClients(ctx context.Context, clientIDs []string) (map[string]int64, error)
	// CountTokens reports EVERY credential row, revoked ones included, which is
	// what the RESTRICT foreign key counts -- so it is the honest delete
	// precondition. Using the live count there told an operator to revoke and
	// then refused the delete anyway.
	CountTokens(ctx context.Context, clientID string) (int64, error)
}

type WorkspaceSectionStore interface {
	Create(ctx context.Context, p CreateWorkspaceSectionParams) error
	GetByID(ctx context.Context, id string) (*WorkspaceSection, error)
	ListByUserID(ctx context.Context, userID userid.UserID) ([]WorkspaceSection, error)
	// ListByIDPrefix returns userID's sections whose id matches idPrefix
	// (exact lookup for full generated IDs, primary-key range scan for shorter
	// prefixes), ordered by id ASC.
	ListByIDPrefix(ctx context.Context, userID userid.UserID, idPrefix string) ([]WorkspaceSection, error)
	UpdateDefaultName(ctx context.Context, p UpdateDefaultWorkspaceSectionNameParams) error
	UpdatePosition(ctx context.Context, p UpdateWorkspaceSectionPositionParams) error
	UpdateSidebarPosition(ctx context.Context, p UpdateWorkspaceSectionSidebarPositionParams) error
}

type WorkspaceSectionItemStore interface {
	Set(ctx context.Context, p SetWorkspaceSectionItemParams) error
	Get(ctx context.Context, p GetWorkspaceSectionItemParams) (*WorkspaceSectionItem, error)
	ListByUser(ctx context.Context, userID userid.UserID) ([]WorkspaceSectionItem, error)
	Delete(ctx context.Context, p DeleteWorkspaceSectionItemParams) error
	IsInArchivedSection(ctx context.Context, p IsWorkspaceInArchivedSectionParams) (bool, error)
}

// AccountKeyStore holds the head of the account metadata key of each user, and the
// sealed keyrings of their Workers. Write through AdvanceAccountKey and
// PutWorkerAccountKeys, which take the lock of the user and check each Worker.
type AccountKeyStore interface {
	// GetHead returns ErrNotFound until a client creates the first key.
	GetHead(ctx context.Context, userID userid.UserID) (*AccountKeyHead, error)
	CreateHead(ctx context.Context, head AccountKeyHead) error
	// AdvanceHead reports 0 rows when the stored head differs from the expected one.
	AdvanceHead(ctx context.Context, p AdvanceAccountKeyHeadParams) (int64, error)
	// PutEnvelope replaces the envelope of the same Worker and epoch.
	PutEnvelope(ctx context.Context, userID userid.UserID, envelope WorkerSealedAccountKey) error
	// DeleteEnvelopesFrom deletes the envelopes of a Worker from firstEpoch on.
	DeleteEnvelopesFrom(ctx context.Context, userID userid.UserID, workerID string, firstEpoch uint32) error
	// ListEnvelopes returns every envelope of a Worker, the oldest epoch first.
	ListEnvelopes(ctx context.Context, userID userid.UserID, workerID string) ([]WorkerSealedAccountKey, error)
	// ListWorkerIDsWithoutKey returns the active Workers of the user that have no
	// envelope of epoch.
	ListWorkerIDsWithoutKey(ctx context.Context, userID userid.UserID, epoch uint32) ([]string, error)
}

type OAuthProviderStore interface {
	Create(ctx context.Context, p CreateOAuthProviderParams) error
	GetByID(ctx context.Context, id string) (*OAuthProvider, error)
	ListEnabled(ctx context.Context) ([]OAuthProviderSummary, error)
	ListAll(ctx context.Context) ([]OAuthProviderSummary, error)
	// ListByIDPrefix returns OAuth providers whose id matches idPrefix (exact
	// lookup for full generated IDs, primary-key range scan for shorter
	// prefixes), ordered by id ASC.
	ListByIDPrefix(ctx context.Context, idPrefix string) ([]OAuthProviderSummary, error)
	UpdateEnabled(ctx context.Context, p UpdateOAuthProviderEnabledParams) error
	UpdateClientSecret(ctx context.Context, p UpdateOAuthProviderClientSecretParams) error
	Delete(ctx context.Context, id string) error
}

type OAuthUserLinkStore interface {
	Create(ctx context.Context, p CreateOAuthUserLinkParams) error
	Get(ctx context.Context, p GetOAuthUserLinkParams) (*OAuthUserLink, error)
	ListByUser(ctx context.Context, userID userid.UserID) ([]OAuthUserLink, error)
	Delete(ctx context.Context, p DeleteOAuthUserLinkParams) error
	DeleteByProvider(ctx context.Context, providerID string) error
	// CountUsersOrphanedByProvider counts the live accounts whose only
	// login method is a link to this provider: no password set, and no
	// link to any other provider. Removing the provider row cascades every
	// link away, so each of these accounts loses its last way in.
	CountUsersOrphanedByProvider(ctx context.Context, providerID string) (int64, error)
}

type PasskeyCredentialStore interface {
	Create(ctx context.Context, p CreatePasskeyCredentialParams) error
	GetByID(ctx context.Context, id string) (*PasskeyCredential, error)
	GetByCredentialID(ctx context.Context, credentialID []byte) (*PasskeyCredential, error)
	ListByUser(ctx context.Context, userID string) ([]PasskeyCredential, error)
	CountByUser(ctx context.Context, userID string) (int64, error)
	UpdateSignCount(ctx context.Context, p UpdatePasskeySignCountParams) error
	UpdateFriendlyName(ctx context.Context, id, userID, friendlyName string) error
	Delete(ctx context.Context, id, userID string) error
	DeleteAllByUser(ctx context.Context, userID string) error
}

// SettingsStore manages the hub_settings table: one row per setting key,
// carrying a public JSON half and, for secret-bearing keys, a secret JSON half
// (both encrypted at rest by the store). Absent keys mean code defaults. The
// typed interpretation, validation, caching, and policy handling live in
// internal/hub/settings, the sole caller of this store.
type SettingsStore interface {
	// GetAll returns every stored row, ordered by key. Keys without rows
	// are simply absent; the caller applies code defaults for them.
	GetAll(ctx context.Context) ([]SettingRow, error)
	// Get returns one key's row, or ErrNotFound when the key has no row
	// (meaning it sits at its code default).
	Get(ctx context.Context, key string) (*SettingRow, error)
	// Upsert rewrites both halves of one key's row. The caller merges with
	// the existing row inside a transaction, so a nil half is an explicit
	// clear rather than an accident; at least one half must be non-nil to
	// satisfy the table's CHECK.
	Upsert(ctx context.Context, p UpsertSettingParams) error
	// InsertIfAbsent writes the row only when the key has no row, making
	// first-use provisioning a one-winner race that holds across processes
	// under every dialect's isolation. It reports whether this call
	// inserted the row.
	InsertIfAbsent(ctx context.Context, p UpsertSettingParams) (bool, error)
	// GetAllForUpdate is GetAll under the settings table's writer lock. It
	// is the ONLY lock the write path takes, and it serves both halves of
	// that path: the read-modify-write merge of the keys being written, and
	// the cross-key validation over every other key.
	//
	// One lock, not one per key plus this one. A plain GetAll for the
	// cross-key read would see rows a concurrent writer is about to change,
	// so a rule that spans keys ("email verification needs an SMTP host")
	// could pass against a sibling row that no longer holds by the time
	// both transactions commit. A per-key row lock TAKEN FIRST and this one
	// second would let two writers form a cycle, which Postgres and MySQL
	// end by aborting one of them.
	//
	// Callers must hold a transaction. Rows are locked in key order.
	GetAllForUpdate(ctx context.Context) ([]SettingRow, error)
	// Delete removes one key's row, returning the key to its code default.
	Delete(ctx context.Context, key string) error
}

// AltchaSaltsStore is the consumed-salt ledger backing ALTCHA's
// single-use challenge enforcement; rows are operational data (purged by
// the cleanup loop), not configuration.
type AltchaSaltsStore interface {
	// ConsumeAltchaSalt marks a solved ALTCHA challenge's salt as used; it
	// returns 1 when the salt was unused (first use accepted) and 0 when
	// a row already exists (replay denied).
	ConsumeAltchaSalt(ctx context.Context, p ConsumeAltchaSaltParams) (int64, error)
	// HasAltchaSalt reports, read-only, whether a salt row exists. The
	// verifier consults it before the memory-hard solution check so a
	// replay costs one indexed read; ConsumeAltchaSalt stays the
	// single-use authority.
	HasAltchaSalt(ctx context.Context, salt string) (bool, error)
}

// CleanupStore provides methods for hard-deleting soft-deleted records
// and expired ephemeral data. Backends may augment these with native
// mechanisms but must implement all methods for consistent cross-backend
// behavior.
type CleanupStore interface {
	HardDeleteExpiredSessions(ctx context.Context, now time.Time) (int64, error)
	ExpirePinReservations(ctx context.Context, cutoffMS int64) (int64, error)
	HardDeleteWorkspacesBefore(ctx context.Context, cutoff time.Time) (int64, error)
	HardDeleteWorkersBefore(ctx context.Context, cutoff time.Time) (int64, error)
	HardDeleteExpiredRegistrationKeysBefore(ctx context.Context, cutoff time.Time) (int64, error)
	HardDeleteUsersBefore(ctx context.Context, cutoff time.Time) (int64, error)
	// DeleteExpiredCommandReceipts purges user_command_receipts rows whose
	// expires_at is earlier than before across all users.
	DeleteExpiredCommandReceipts(ctx context.Context, before time.Time) (int64, error)
	// ClearStalePendingEmails wipes pending_email columns for users whose
	// pending_email_expires_at is older than cutoff. Frees up index slots
	// and ensures stale codes don't leak into future lookups.
	ClearStalePendingEmails(ctx context.Context, cutoff time.Time) (int64, error)
	DeleteExpiredOAuthAuthorizationCodes(ctx context.Context, now time.Time) (int64, error)
	// DeleteExpiredAPITokensBefore hard-deletes a live api_tokens row only
	// when BOTH of its deadlines closed before cutoff: the access expiry AND
	// the refresh window. The caller sets cutoff behind now by a retention
	// margin, so a user who asks why their CLI stopped working can still be
	// shown the row.
	//
	// BOTH, because bearer validation reads expires_at alone: an
	// administrator issues a token with a year of access and ninety days of
	// refresh, and a sweep on the refresh column alone deleted that
	// credential on day ninety-seven while it still authenticated. A NULL
	// expires_at is a token that never expires and is never swept here; a
	// NULL refresh_expires_at is a row with no refresh deadline, which counts
	// as a closed one.
	DeleteExpiredAPITokensBefore(ctx context.Context, cutoff time.Time) (int64, error)
	DeleteRevokedAPITokensBefore(ctx context.Context, cutoff time.Time) (int64, error)
	DeleteRevokedDelegationTokensBefore(ctx context.Context, cutoff time.Time) (int64, error)
	DeleteExpiredDelegationTokensBefore(ctx context.Context, now time.Time) (int64, error)
	// DeleteExpiredAltchaSalts purges consumed ALTCHA salts whose challenge
	// window passed before now; the salt can no longer verify after expiry, so
	// the row only caps table growth until this sweep drops it. External
	// captcha providers enforce single use at their siteverify endpoint and
	// contribute no rows.
	DeleteExpiredAltchaSalts(ctx context.Context, now time.Time) (int64, error)
	// CompactPublishedRevocationEvents removes an expired Hub runtime lease,
	// then deletes retained events only through the live Hub cursor.
	CompactPublishedRevocationEvents(ctx context.Context, p CompactRevocationEventsParams) (int64, error)
}

// KeyMaintenanceStore performs key-version inventory, startup key-ring
// verification, and full-database re-encryption across all persistent
// encrypted tables.
type KeyMaintenanceStore interface {
	// CountKeyVersionRefs returns each persistent encrypted table that still
	// holds at least one non-NULL ciphertext encrypted with version.
	CountKeyVersionRefs(ctx context.Context, version uint32) ([]KeyVersionRefCount, error)
	// VerifyKeyring verifies that every non-NULL encrypted column across all
	// persistent encrypted tables bears a well-formed ciphertext whose key
	// version is retained in the loaded keystore, and confirms cryptographic
	// decryptability of a sample row for each distinct key version present.
	// Returns nil when no persistent encrypted data exists yet.
	VerifyKeyring(ctx context.Context) error
	// ReencryptAll re-encrypts every outdated encrypted column across all
	// persistent encrypted tables under the keystore's active version.
	ReencryptAll(ctx context.Context) (ReencryptResult, error)
}

// TestEntity identifies a table/collection for test helper operations.
type TestEntity string

const (
	EntityUsers                  TestEntity = "users"
	EntitySessions               TestEntity = "user_sessions"
	EntityWorkers                TestEntity = "workers"
	EntityWorkerRegistrationKeys TestEntity = "worker_registration_keys"
	EntityWorkspaces             TestEntity = "workspaces"
	EntityOAuthProviders         TestEntity = "oauth_providers"
	EntityAPITokens              TestEntity = "api_tokens"
	EntityDelegationTokens       TestEntity = "delegation_tokens"
)

// validEntities is the set of known TestEntity values, used by
// ValidateEntity to prevent SQL injection in test helpers.
var validEntities = map[TestEntity]bool{
	EntityUsers:                  true,
	EntitySessions:               true,
	EntityWorkers:                true,
	EntityWorkerRegistrationKeys: true,
	EntityWorkspaces:             true,
	EntityOAuthProviders:         true,
	EntityAPITokens:              true,
	EntityDelegationTokens:       true,
}

// ValidateEntity returns an error if entity is not a known TestEntity value.
func ValidateEntity(entity TestEntity) error {
	if !validEntities[entity] {
		return fmt.Errorf("unknown entity %q", entity)
	}
	return nil
}

// TestHelper provides test-only operations for backends. It is not
// part of the production Store interface but is used by the conformance
// test suite to perform operations like backdating deleted_at timestamps.
type TestHelper interface {
	// TableHoldsText searches stored text and binary cells in a known application table.
	TableHoldsText(ctx context.Context, table, text string) (bool, error)

	// SetDeletedAt backdates the deleted_at timestamp for a record.
	SetDeletedAt(ctx context.Context, entity TestEntity, id string, deletedAt time.Time) error

	// SetCreatedAt backdates the created_at timestamp for a record.
	SetCreatedAt(ctx context.Context, entity TestEntity, id string, createdAt time.Time) error

	// SetLastActiveAt writes an exact last_active_at timestamp for a session
	// row. Only the user_sessions table carries this column, so the table is
	// pinned in the implementations rather than caller-supplied -- a
	// wrong-entity call is inexpressible.
	SetLastActiveAt(ctx context.Context, id string, lastActiveAt time.Time) error

	// ListAllOwnedTabs returns every layout_tabs row, unfiltered by owner,
	// ordered by (user_id, tab_id).
	//
	// This is test-only on purpose and must never gain a production caller:
	// every production read of layout_tabs binds user_id.
	ListAllOwnedTabs(ctx context.Context) ([]LayoutTab, error)

	// TruncateAll deletes all data from all tables, preserving the schema.
	// Metadata tables (e.g. goose_db_version, schema_version, meta) are
	// not touched so that the migrator remains functional.
	TruncateAll(ctx context.Context) error

	// WithKeystore returns a TestableStore handle sharing the same live
	// database/pool with a swapped keystore. Callers must not close the
	// borrowed handle separately.
	WithKeystore(ks *keystore.Keystore) TestableStore

	// SetSettingSecretRaw overwrites hub_settings.secret with raw ciphertext
	// bytes for one key so tests can simulate partial-column key skew.
	SetSettingSecretRaw(ctx context.Context, key string, raw []byte) error

	// CopySettingSecretCiphertext copies the raw persisted hub_settings.secret
	// bytes from srcKey onto dstKey so tests can verify key-scoped AAD
	// rejection on real persisted ciphertext.
	CopySettingSecretCiphertext(ctx context.Context, srcKey, dstKey string) error
}

// TestableStore is a Store that also provides test helper operations.
// Backend implementations should implement this in test code only.
type TestableStore interface {
	Store
	TestHelper() TestHelper
}
