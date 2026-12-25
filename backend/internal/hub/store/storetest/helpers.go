package storetest

import (
	"context"
	"crypto/sha256"
	"testing"
	"time"

	"github.com/leapmux/leapmux/internal/util/userid"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/hub/store"
	"github.com/leapmux/leapmux/internal/seal/sealtest"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/internal/workerkeys/workerkeystest"
	"github.com/stretchr/testify/require"
)

// RequireNotFound asserts that err is store.ErrNotFound.
func RequireNotFound(t *testing.T, err error) {
	t.Helper()
	require.ErrorIs(t, err, store.ErrNotFound)
}

// RequireConflict asserts that err is store.ErrConflict.
func RequireConflict(t *testing.T, err error) {
	t.Helper()
	require.ErrorIs(t, err, store.ErrConflict)
}

var ctx = context.Background()

// ListAllSessions returns every live session for userID via the paginated
// ListByUserID, using one oversized page: for tests that assert on the full
// membership rather than paging behavior.
func ListAllSessions(t *testing.T, st store.Store, userID string) []store.UserSession {
	t.Helper()
	page, err := st.Sessions().ListByUserID(ctx, store.ListUserSessionsParams{UserID: userid.MustNew(userID), Limit: 1000}, time.Now().UTC())
	require.NoError(t, err)
	return page.Rows
}

// pageThroughByOne pages through a keyset-paginated listing one row at a
// time using the store-produced next cursor, and returns the row ids in
// visit order. Used by the same-millisecond tie tests: paging with limit=1
// forces every row onto a page boundary, so a broken tiebreaker shows up as
// a skipped or duplicated id. The loop follows HasMore, which the store
// derives from a limit+1 probe row -- so it also asserts the final page
// reports HasMore=false instead of handing out a dead extra cursor.
//
// The cap is a safety net for a paging bug that re-returns rows forever, NOT
// the expected termination path: a correct keyset walk ends via the empty-page
// or !HasMore break. It sits well above any real test's row count (currently
// <=3), and the loop fails loudly if it ever reaches the cap -- otherwise a
// runaway pager would exit silently and only the caller's ElementsMatch (which
// a future author could weaken or omit) would catch the missing rows.
func pageThroughByOne[T store.PageCursorer](t *testing.T, fetch func(cursor string) (store.Page[T], error)) []string {
	t.Helper()
	var seen []string
	cursor := ""
	const safetyCap = 100
	for i := range safetyCap {
		page, err := fetch(cursor)
		require.NoError(t, err)
		if len(page.Rows) == 0 {
			require.False(t, page.HasMore(), "empty page must not report more rows")
			break
		}
		require.Len(t, page.Rows, 1)
		_, id := page.Rows[0].PageCursor()
		seen = append(seen, id)
		if !page.HasMore() {
			require.Empty(t, page.NextCursor, "terminal page must not carry a cursor")
			break
		}
		require.NotEmpty(t, page.NextCursor)
		cursor = page.NextCursor
		if i == safetyCap-1 {
			require.Failf(t, "paging did not terminate", "walked %d pages without reaching a terminal page (cursor re-returning rows forever?)", safetyCap)
		}
	}
	return seen
}

// SeedUser creates a user and returns the fetched user.
func SeedUser(t *testing.T, st store.Store, username string) *store.User {
	t.Helper()
	userID := id.Generate()
	err := st.Users().Create(ctx, store.CreateUserParams{
		ID:                    userID,
		Username:              username,
		PasswordHash:          "hash-" + username,
		DisplayName:           "Display " + username,
		Email:                 username + "@example.com",
		EmailVerified:         true,
		FirstCredentialExempt: true,
		IsAdmin:               false,
	})
	require.NoError(t, err)

	user, err := st.Users().GetByID(ctx, userID)
	require.NoError(t, err)
	return user
}

// SeedPasswordlessUser creates a user with password_set false, the state
// an account reaches when it signed up through an OAuth provider and never
// set a password. Such an account can lose its last login method, which is
// what CountUsersOrphanedByProvider counts.
func SeedPasswordlessUser(t *testing.T, st store.Store, username string) *store.User {
	t.Helper()
	userID := id.Generate()
	err := st.Users().Create(ctx, store.CreateUserParams{
		ID:                    userID,
		Username:              username,
		DisplayName:           "Display " + username,
		Email:                 username + "@example.com",
		EmailVerified:         true,
		FirstCredentialExempt: false,
	})
	require.NoError(t, err)

	user, err := st.Users().GetByID(ctx, userID)
	require.NoError(t, err)
	return user
}

// SeedRegistrationKey creates a worker_registration_keys row owned by
// createdBy with the given expires_at and returns its id.
func SeedRegistrationKey(t *testing.T, st store.Store, createdBy string, expiresAt time.Time) string {
	t.Helper()
	publicID, _ := seedRegistrationKeyWithHash(t, st, createdBy, expiresAt)
	return publicID
}

func seedRegistrationKeyWithHash(t *testing.T, st store.Store, createdBy string, expiresAt time.Time) (string, []byte) {
	t.Helper()
	publicID, digest := id.Generate(), FixtureSecretHash(id.Generate())
	require.NoError(t, st.RegistrationKeys().Create(ctx, store.CreateRegistrationKeyParams{ID: publicID, KeyHash: digest, CreatedBy: userid.MustNew(createdBy), ExpiresAt: expiresAt}))
	return publicID, digest
}

// WorkerKeys returns the pinned public-key set a seeded Worker row carries.
// A test that needs a second, distinct set passes another fill.
func WorkerKeys(fill byte) store.WorkerPublicKeys {
	return store.WorkerPublicKeysFromProto(workerkeystest.Keys(fill))
}

// SeedWorker creates a worker registered by the given user and returns the fetched worker.
func SeedWorker(t *testing.T, st store.Store, registeredBy string) *store.Worker {
	t.Helper()
	worker, _ := seedWorkerWithTokenHash(t, st, registeredBy)
	return worker
}

func seedWorkerWithTokenHash(t *testing.T, st store.Store, registeredBy string) (*store.Worker, []byte) {
	t.Helper()
	workerID := id.Generate()
	tokenHash := FixtureSecretHash(id.Generate())
	err := st.Workers().Create(ctx, store.CreateWorkerParams{
		ID:            workerID,
		AuthTokenHash: tokenHash,
		RegisteredBy:  userid.MustNew(registeredBy),
		PublicKeys:    WorkerKeys(workerkeystest.SeededWorkerFill),
	})
	require.NoError(t, err)

	worker, err := st.Workers().GetByID(ctx, workerID)
	require.NoError(t, err)
	return worker, tokenHash
}

// SeedOAuthProvider creates an OAuth provider and returns the fetched provider.
func SeedOAuthProvider(t *testing.T, st store.Store, name string) *store.OAuthProvider {
	t.Helper()
	provID := id.Generate()
	err := st.OAuthProviders().Create(ctx, store.CreateOAuthProviderParams{
		ID:           provID,
		ProviderType: leapmuxv1.IdentityProviderType_IDENTITY_PROVIDER_TYPE_OIDC,
		Name:         name,
		IssuerURL:    "https://issuer.example.com",
		ClientID:     "client-" + name,
		ClientSecret: []byte("secret-" + name),
		Scopes:       "openid profile email",
		TrustEmail:   true,
		Enabled:      true,
	})
	require.NoError(t, err)

	prov, err := st.OAuthProviders().GetByID(ctx, provID)
	require.NoError(t, err)
	return prov
}

// SeedWorkspace creates a workspace and returns its ID.
func SeedWorkspace(t *testing.T, st store.Store, ownerID, title string) string {
	t.Helper()
	wsID := id.Generate()
	err := st.Workspaces().Create(ctx, store.CreateWorkspaceParams{
		ID:          wsID,
		OwnerUserID: userid.MustNew(ownerID),
		SealedMeta:  sealtest.WorkspaceMeta(t, ownerID, wsID, title),
		RootNodeID:  id.Generate(),
	})
	require.NoError(t, err)
	return wsID
}

// SeedSession creates a session with 24h expiry and returns the fetched session.
func SeedSession(t *testing.T, st store.Store, userID string) *store.UserSession {
	t.Helper()
	sessID := id.Generate()
	now := time.Now().UTC()
	err := st.Sessions().Create(ctx, store.CreateSessionParams{SecretHash: FixtureSecretHash("ssssssssssssssssssssssssssssssssssssssssssssssss"),
		ID:           sessID,
		UserID:       userid.MustNew(userID),
		LastActiveAt: now,
		ExpiresAt:    now.Add(24 * time.Hour),
		UserAgent:    "test-agent",
		IPAddress:    "127.0.0.1",
	})
	require.NoError(t, err)

	sess, err := st.Sessions().GetByID(ctx, sessID, time.Now().UTC())
	require.NoError(t, err)
	return sess
}

// mustSetPendingEmail asserts the conditional mint landed. Most suite cases
// seed a fresh code and want the write, not the cooldown branch; a silent
// false there would leave the row unset and fail the case somewhere else.
func mustSetPendingEmail(t *testing.T, minted bool, err error) {
	t.Helper()
	require.NoError(t, err)
	require.True(t, minted, "the conditional mint must land for a fresh pending code")
}

// FixtureSecretHash supplies deterministic digest bytes to store-only tests.
// Authentication tests use auth.SecretHasher to exercise the peppered scheme.
func FixtureSecretHash(value string) []byte {
	digest := sha256.Sum256([]byte(value))
	return digest[:]
}

// checkSecretDigestLengths verifies the column rejects absent, short and long
// digests, while accepting all 32 bytes even when every byte is zero.
func checkSecretDigestLengths(t *testing.T, insert func([]byte) error) {
	t.Helper()
	for _, digest := range [][]byte{nil, {}, make([]byte, 1), make([]byte, 31), make([]byte, 33), make([]byte, 65536)} {
		require.Error(t, insert(digest), "digest length %d must be refused", len(digest))
	}
	require.NoError(t, insert(make([]byte, 32)), "a 32-byte digest must be accepted")
}
