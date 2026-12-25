package authintegration_test

import (
	"context"
	"math"
	"testing"
	"time"

	"connectrpc.com/connect/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/authscope"
	"github.com/leapmux/leapmux/internal/hub/auth"
	"github.com/leapmux/leapmux/internal/hub/oauthapp"
	"github.com/leapmux/leapmux/internal/hub/password"
	"github.com/leapmux/leapmux/internal/hub/peer"
	"github.com/leapmux/leapmux/internal/hub/store"
	"github.com/leapmux/leapmux/internal/hub/store/storetest"
	hubtestutil "github.com/leapmux/leapmux/internal/hub/testutil"
	"github.com/leapmux/leapmux/internal/seal/sealtest"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/workerkeys/workerkeystest"
)

func TestCreateSessionMaximumDuration(t *testing.T) {
	st := newTestStore(t)
	userID := userid.MustNew(seedUser(t, st))
	before := time.Now()
	session, err := auth.CreateSession(t.Context(), st, hubtestutil.TestSecretHasher(), userID, auth.SessionCreationOptions{Lifetime: math.MaxInt64, Proof: auth.SignInProvedNoFactor})
	require.NoError(t, err)
	assert.True(t, session.ExpiresAt.After(before.Add(time.Duration(math.MaxInt64))))
	stored, err := st.Sessions().GetByID(t.Context(), session.ID, before)
	require.NoError(t, err)
	assert.True(t, stored.ExpiresAt.After(before))
	info, err := auth.ValidateToken(t.Context(), st, hubtestutil.TestSecretHasher(), session.Token)
	require.NoError(t, err)
	assert.True(t, info.ID.MatchesUser(userID))
}

func setupStore(t *testing.T) store.Store {
	return hubtestutil.OpenTestStore(t)
}

func createTestUser(t *testing.T, st store.Store) string {
	t.Helper()
	ctx := context.Background()

	hash := hubtestutil.FixturePasswordHash(t, "password123")

	userID := id.Generate()
	require.NoError(t, st.Users().Create(ctx, store.CreateUserParams{
		ID:                    userID,
		Username:              "testuser",
		PasswordHash:          hash,
		DisplayName:           "Test User",
		FirstCredentialExempt: true,
		IsAdmin:               true,
	}))

	return userID
}

func TestLogin_Success(t *testing.T) {
	st := setupStore(t)
	userID := createTestUser(t, st)

	session, user := hubtestutil.LoginWithoutWindow(t, st, hubtestutil.TestSecretHasher(), "testuser", "password123", auth.DefaultSessionDuration)
	assert.NotEmpty(t, session.Token)
	assert.Equal(t, userID, user.ID)
}

// Login must preserve the supplied lifetime across the transaction boundary.
// Otherwise every session uses the default lifetime without reporting the lost option.
func TestLogin_StampsTheGivenLifetime(t *testing.T) {
	st := setupStore(t)
	createTestUser(t, st)
	ctx := context.Background()

	const lifetime = 90 * time.Minute
	before := time.Now()
	session, _ := hubtestutil.LoginWithoutWindow(t, st, hubtestutil.TestSecretHasher(), "testuser", "password123", lifetime)
	hubtestutil.AssertSessionLifetime(t, before, lifetime, session.ExpiresAt)

	sess, err := st.Sessions().GetByID(ctx, hubtestutil.SessionIDFromCookie(t, session.Token), time.Now().UTC())
	require.NoError(t, err)
	assert.WithinDuration(t, session.ExpiresAt, sess.ExpiresAt, time.Second,
		"the returned expiry and the stored row must be the same deadline")
}

// CreateSession uses the default lifetime when the supplied lifetime is zero or negative.
// This prevents callers without a configured lifetime from creating an already expired session.
func TestCreateSession_NonPositiveLifetimeFallsBackToDefault(t *testing.T) {
	st := setupStore(t)
	userID := userid.MustNew(createTestUser(t, st))
	ctx := context.Background()

	for name, lifetime := range map[string]time.Duration{
		"zero":     0,
		"negative": -time.Hour,
	} {
		t.Run(name, func(t *testing.T) {
			before := time.Now()
			createdSession, err := auth.CreateSession(ctx, st, hubtestutil.TestSecretHasher(), userID, auth.SessionCreationOptions{Lifetime: lifetime, Proof: auth.SignInProvedNoFactor})
			require.NoError(t, err)
			hubtestutil.AssertSessionLifetime(t, before, auth.DefaultSessionDuration, createdSession.ExpiresAt)
		})
	}

	// A positive lifetime must also reach the session. This detects an implementation that always uses the default.
	t.Run("positive is honoured", func(t *testing.T) {
		before := time.Now()
		createdSession, err := auth.CreateSession(ctx, st, hubtestutil.TestSecretHasher(), userID, auth.SessionCreationOptions{Lifetime: time.Hour, Proof: auth.SignInProvedNoFactor})
		require.NoError(t, err)
		hubtestutil.AssertSessionLifetime(t, before, time.Hour, createdSession.ExpiresAt)
	})
}

func TestCreateSession_RecordsVerifiedClientIP(t *testing.T) {
	t.Parallel()
	ctx := peer.WithClientIP(context.Background(), "2001:0db8::7")
	st := hubtestutil.OpenTestStore(t)
	hubtestutil.CreateTestAdmin(t, st)
	user, err := st.Users().GetByUsername(ctx, hubtestutil.TestAdminUsername)
	require.NoError(t, err)

	createdSession, err := auth.CreateSession(ctx, st, hubtestutil.TestSecretHasher(), userid.MustNew(user.ID), auth.SessionCreationOptions{Lifetime: time.Hour, Proof: auth.SignInProvedNoFactor})
	require.NoError(t, err)
	session, err := st.Sessions().GetByID(ctx, createdSession.ID, time.Now().UTC())
	require.NoError(t, err)
	assert.Equal(t, "2001:db8::7", session.IPAddress)
}

// TestCreateSession_SignInProvedFactorStampsTheSignInWindow pins the pair a
// factor sign-in writes: the anchor is the sign-in instant, and the window
// ends five minutes after elevation_proven_at.
func TestCreateSession_SignInProvedFactorStampsTheSignInWindow(t *testing.T) {
	st := setupStore(t)
	userID := userid.MustNew(createTestUser(t, st))
	ctx := context.Background()

	before := time.Now()
	createdSession, err := auth.CreateSession(ctx, st, hubtestutil.TestSecretHasher(), userID, auth.SessionCreationOptions{Lifetime: time.Hour, Proof: auth.SignInProvedFactor})
	require.NoError(t, err)

	row, err := st.Sessions().GetByID(ctx, createdSession.ID, time.Now().UTC())
	require.NoError(t, err)
	require.NotNil(t, row.ElevationProvenAt, "a factor sign-in stamps the pair")
	require.NotNil(t, row.ElevationExpiresAt)
	provenAt := *row.ElevationProvenAt
	assert.WithinDuration(t, before, provenAt, time.Second,
		"the anchor is the sign-in instant")
	assert.WithinDuration(t, provenAt.Add(5*time.Minute), *row.ElevationExpiresAt, time.Second,
		"the window ends five minutes after elevation_proven_at")
}

func TestCreateSessionAt_FullWindowUsesTheSuppliedInstant(t *testing.T) {
	st := setupStore(t)
	userID := userid.MustNew(createTestUser(t, st))
	ctx := context.Background()
	now := time.Date(2026, time.November, 20, 12, 0, 0, 0, time.UTC)

	created, err := auth.CreateSessionAt(ctx, st, hubtestutil.TestSecretHasher(), userID, now, auth.SessionCreationOptions{Lifetime: time.Hour, Proof: auth.SignInProvedFactorWithFullWindow})

	require.NoError(t, err)
	row, err := st.Sessions().GetByID(ctx, created.ID, now)
	require.NoError(t, err)
	require.NotNil(t, row.ElevationProvenAt)
	require.NotNil(t, row.ElevationExpiresAt)
	assert.Equal(t, now, *row.ElevationProvenAt)
	assert.Equal(t, now.Add(auth.ElevationWindow), *row.ElevationExpiresAt)
	assert.Equal(t, now.Add(auth.ElevationWindow), created.Elevation.ExpiresAt)
	assert.Equal(t, now, row.LastActiveAt)
}

// TestCreateSession_SignInProvedNoFactorStampsNoWindow pins the other side:
// a sign-in that proved no factor writes no elevation pair at all.
func TestCreateSession_SignInProvedNoFactorStampsNoWindow(t *testing.T) {
	st := setupStore(t)
	userID := userid.MustNew(createTestUser(t, st))
	ctx := context.Background()

	createdSession, err := auth.CreateSession(ctx, st, hubtestutil.TestSecretHasher(), userID, auth.SessionCreationOptions{Lifetime: time.Hour, Proof: auth.SignInProvedNoFactor})
	require.NoError(t, err)

	row, err := st.Sessions().GetByID(ctx, createdSession.ID, time.Now().UTC())
	require.NoError(t, err)
	assert.Nil(t, row.ElevationProvenAt, "a sign-in that proved no factor writes no pair")
	assert.Nil(t, row.ElevationExpiresAt)
}

// TestCreateSession_ZeroSignInProofRefused pins the guard that makes a
// forgotten proof write fail instead of silently granting no window: the zero
// value is an error, and it leaves no row behind.
func TestCreateSession_ZeroSignInProofRefused(t *testing.T) {
	st := setupStore(t)
	userID := createTestUser(t, st)
	ctx := context.Background()

	_, err := auth.CreateSession(ctx, st, hubtestutil.TestSecretHasher(), userid.MustNew(userID), auth.SessionCreationOptions{Lifetime: time.Hour, Proof: auth.SignInProof(0)})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "sign-in proof",
		"the zero proof must be the reported cause")
	assert.Empty(t, storetest.ListAllSessions(t, st, userID), "a refused creation writes no row")
}

// Workspace access is owner-only: no other user may read someone else's workspace.
func TestWorkspaceCanAccessIsOwnerOnly(t *testing.T) {
	st := setupStore(t)
	ctx := context.Background()
	ownerID := id.Generate()
	otherID := id.Generate()
	for _, user := range []store.CreateUserParams{
		{ID: ownerID, Username: "owner", PasswordHash: "hash", DisplayName: "Owner", FirstCredentialExempt: true},
		{ID: otherID, Username: "other", PasswordHash: "hash", DisplayName: "Other", FirstCredentialExempt: true},
	} {
		require.NoError(t, st.Users().Create(ctx, user))
	}
	workspaceID := id.Generate()
	require.NoError(t, st.Workspaces().Create(ctx, store.CreateWorkspaceParams{
		ID: workspaceID, OwnerUserID: userid.MustNew(ownerID), SealedMeta: sealtest.WorkspaceMeta(t, ownerID, workspaceID, "mine"), RootNodeID: id.Generate(),
	}))

	allowed, err := auth.WorkspaceCanAccess(ctx, st, workspaceID, userid.MustNew(ownerID))
	require.NoError(t, err)
	assert.True(t, allowed, "the owner reads their own workspace")

	allowed, err = auth.WorkspaceCanAccess(ctx, st, workspaceID, userid.MustNew(otherID))
	require.NoError(t, err)
	assert.False(t, allowed, "a non-owner is denied")

	allowed, err = auth.WorkspaceCanAccess(ctx, st, "missing-workspace", userid.MustNew(ownerID))
	require.NoError(t, err)
	assert.False(t, allowed, "a missing workspace is a deny, not an error")

}

// WorkspaceReadableByUsers checks access for a batch of CRDT subscribers.
// Its result must match WorkspaceCanAccess for every user. Unknown workspaces deny every user.
func TestWorkspaceReadableByUsers(t *testing.T) {
	st := setupStore(t)
	ctx := context.Background()
	ownerID := id.Generate()
	strangerID := id.Generate()
	for _, user := range []store.CreateUserParams{
		{ID: ownerID, Username: "owner", PasswordHash: "hash", DisplayName: "Owner", FirstCredentialExempt: true},
		{ID: strangerID, Username: "stranger", PasswordHash: "hash", DisplayName: "Stranger", FirstCredentialExempt: true},
	} {
		require.NoError(t, st.Users().Create(ctx, user))
	}
	workspaceID := id.Generate()
	require.NoError(t, st.Workspaces().Create(ctx, store.CreateWorkspaceParams{
		ID: workspaceID, OwnerUserID: userid.MustNew(ownerID), SealedMeta: sealtest.WorkspaceMeta(t, ownerID, workspaceID, "ws"), RootNodeID: id.Generate(),
	}))

	// A zero user ID must never grant access. Its map key is the empty string.
	users := []userid.UserID{userid.MustNew(ownerID), userid.MustNew(strangerID), {}}
	readable, err := auth.WorkspaceReadableByUsers(ctx, st, workspaceID, users)
	require.NoError(t, err)
	assert.True(t, readable[ownerID], "owner reads")
	assert.False(t, readable[strangerID], "a non-owner is denied")
	assert.False(t, readable[""], "a zero user id is never readable")

	// The batch verdict must match the per-user check for every user.
	for _, uid := range users {
		single, err := auth.WorkspaceCanAccess(ctx, st, workspaceID, uid)
		require.NoError(t, err)
		assert.Equal(t, single, readable[uid.String()], "batch must agree with per-user check for %s", uid)
	}

	missing, err := auth.WorkspaceReadableByUsers(ctx, st, id.Generate(), users)
	require.NoError(t, err)
	assert.Empty(t, missing, "an unknown workspace denies every user")

	// Empty input returns an empty map, which must not be nil.
	empty, err := auth.WorkspaceReadableByUsers(ctx, st, workspaceID, nil)
	require.NoError(t, err)
	require.NotNil(t, empty)
	assert.Empty(t, empty)
}

// WorkspacesReadableByUser filters requested workspaces for one user.
// It must retain only owned workspaces in input order.
// It must remove unknown IDs and duplicate IDs.
func TestWorkspacesReadableByUser(t *testing.T) {
	st := setupStore(t)
	ctx := context.Background()
	ownerID := id.Generate()
	outsiderID := id.Generate()
	for _, u := range []store.CreateUserParams{
		{ID: ownerID, Username: "owner", PasswordHash: "h", DisplayName: "O", FirstCredentialExempt: true},
		{ID: outsiderID, Username: "outsider", PasswordHash: "h", DisplayName: "X", FirstCredentialExempt: true},
	} {
		require.NoError(t, st.Users().Create(ctx, u))
	}
	wsOwn1 := id.Generate()
	wsOwn2 := id.Generate()
	wsOwn3 := id.Generate()
	require.NoError(t, st.Workspaces().Create(ctx, store.CreateWorkspaceParams{ID: wsOwn1, OwnerUserID: userid.MustNew(ownerID), SealedMeta: sealtest.WorkspaceMeta(t, ownerID, wsOwn1, "own-1"), RootNodeID: id.Generate()}))
	require.NoError(t, st.Workspaces().Create(ctx, store.CreateWorkspaceParams{ID: wsOwn2, OwnerUserID: userid.MustNew(ownerID), SealedMeta: sealtest.WorkspaceMeta(t, ownerID, wsOwn2, "own-2"), RootNodeID: id.Generate()}))
	require.NoError(t, st.Workspaces().Create(ctx, store.CreateWorkspaceParams{ID: wsOwn3, OwnerUserID: userid.MustNew(ownerID), SealedMeta: sealtest.WorkspaceMeta(t, ownerID, wsOwn3, "own-3"), RootNodeID: id.Generate()}))

	unknown := id.Generate()
	requested := []string{wsOwn2, wsOwn3, wsOwn1, unknown}
	owner := userid.MustNew(ownerID)
	outsider := userid.MustNew(outsiderID)

	got, err := auth.WorkspacesReadableByUser(ctx, st, owner, requested)
	require.NoError(t, err)
	assert.Equal(t, []string{wsOwn2, wsOwn3, wsOwn1}, got, "return owned workspaces in request order and omit unknown IDs")

	outsiderGot, err := auth.WorkspacesReadableByUser(ctx, st, outsider, requested)
	require.NoError(t, err)
	assert.Empty(t, outsiderGot, "no ownership means no read access")

	zeroUser, err := auth.WorkspacesReadableByUser(ctx, st, userid.UserID{}, requested)
	require.NoError(t, err)
	assert.Empty(t, zeroUser, "zero UserID fails closed")

	dedup, err := auth.WorkspacesReadableByUser(ctx, st, owner, []string{wsOwn1, wsOwn1, wsOwn1})
	require.NoError(t, err)
	assert.Equal(t, []string{wsOwn1}, dedup, "duplicate requested IDs collapse")

	none, err := auth.WorkspacesReadableByUser(ctx, st, owner, nil)
	require.NoError(t, err)
	assert.Empty(t, none)
}

func TestLogin_InvalidPassword(t *testing.T) {
	st := setupStore(t)
	createTestUser(t, st)
	ctx := context.Background()

	_, _, err := auth.Login(ctx, st, hubtestutil.TestSecretHasher(), "testuser", "wrongpassword", auth.DefaultSessionDuration)
	require.Error(t, err)
}

func TestLogin_UnknownUser(t *testing.T) {
	st := setupStore(t)
	ctx := context.Background()

	_, _, err := auth.Login(ctx, st, hubtestutil.TestSecretHasher(), "nonexistent", "password", auth.DefaultSessionDuration)
	require.Error(t, err)
	assert.Equal(t, connect.CodeUnauthenticated, connect.CodeOf(err))
}

func TestLogin_PasswordNotSet_SameAsUnknownUser(t *testing.T) {
	st := setupStore(t)
	ctx := context.Background()
	userID := id.Generate()
	require.NoError(t, st.Users().Create(ctx, store.CreateUserParams{
		ID:                    userID,
		Username:              "pkonly",
		PasswordHash:          password.PlaceholderHash,
		DisplayName:           "PK Only",
		FirstCredentialExempt: false,
		IsAdmin:               false,
	}))

	_, _, err := auth.Login(ctx, st, hubtestutil.TestSecretHasher(), "pkonly", "any-password", auth.DefaultSessionDuration)
	require.Error(t, err)
	assert.Equal(t, connect.CodeUnauthenticated, connect.CodeOf(err))
	assert.Contains(t, err.Error(), "invalid credentials")
}

func TestLogin_HashUnchangedAfterLogin(t *testing.T) {
	st := setupStore(t)
	createTestUser(t, st)
	ctx := context.Background()

	user, err := st.Users().GetByUsername(ctx, "testuser")
	require.NoError(t, err)
	originalHash := user.PasswordHash

	hubtestutil.LoginWithoutWindow(t, st, hubtestutil.TestSecretHasher(), "testuser", "password123", auth.DefaultSessionDuration)

	user, err = st.Users().GetByUsername(ctx, "testuser")
	require.NoError(t, err)
	assert.Equal(t, originalHash, user.PasswordHash, "argon2id hash should not change after login")
}

type beforeTransactionStore struct {
	store.Store
	before func() error
}

func (s *beforeTransactionStore) RunInTransaction(ctx context.Context, fn func(tx store.Store) error) error {
	if err := s.before(); err != nil {
		return err
	}
	return s.Store.RunInTransaction(ctx, fn)
}

func (s *beforeTransactionStore) RunInUserAuthTransaction(ctx context.Context, userID userid.UserID, fn func(tx store.Store) error) error {
	if err := s.before(); err != nil {
		return err
	}
	return s.Store.RunInUserAuthTransaction(ctx, userID, fn)
}

func TestLogin_RejectsOldPasswordRotatedAtTransactionBoundary(t *testing.T) {
	st := setupStore(t)
	userID := createTestUser(t, st)
	ctx := context.Background()
	newHash, err := password.Hash("new-password123")
	require.NoError(t, err)

	hooked := &beforeTransactionStore{
		Store: st,
		before: func() error {
			return st.Users().UpdatePassword(ctx, store.UpdateUserPasswordParams{
				ID:           userID,
				PasswordHash: newHash,
			})
		},
	}

	_, _, err = auth.Login(ctx, hooked, hubtestutil.TestSecretHasher(), "testuser", "password123", auth.DefaultSessionDuration)
	require.Error(t, err)
	assert.Equal(t, connect.CodeUnauthenticated, connect.CodeOf(err))
	sessions := storetest.ListAllSessions(t, st, userID)
	assert.Empty(t, sessions)
}

// beforeSecondReadStore runs before ahead of the second read of an account by its
// username. Login makes that read after the first password check failed.
type beforeSecondReadStore struct {
	store.Store
	before func() error
	reads  int
}

func (s *beforeSecondReadStore) Users() store.UserStore {
	return beforeSecondReadUsers{UserStore: s.Store.Users(), owner: s}
}

type beforeSecondReadUsers struct {
	store.UserStore
	owner *beforeSecondReadStore
}

func (u beforeSecondReadUsers) GetByUsername(ctx context.Context, username string) (*store.User, error) {
	u.owner.reads++
	if u.owner.reads == 2 {
		if err := u.owner.before(); err != nil {
			return nil, err
		}
	}
	return u.UserStore.GetByUsername(ctx, username)
}

// A password change can commit while Login checks the old password. The new password
// must then succeed, although the first check used the old hash.
func TestLogin_AcceptsAPasswordThatChangedDuringTheCheck(t *testing.T) {
	st := setupStore(t)
	userID := createTestUser(t, st)
	newHash, err := password.Hash("new-password123")
	require.NoError(t, err)

	hooked := &beforeSecondReadStore{Store: st, before: func() error {
		return st.Users().UpdatePassword(t.Context(), store.UpdateUserPasswordParams{ID: userID, PasswordHash: newHash})
	}}

	session, user := hubtestutil.LoginWithoutWindow(t, hooked, hubtestutil.TestSecretHasher(), "testuser", "new-password123", auth.DefaultSessionDuration)
	assert.NotEmpty(t, session.Token)
	assert.Equal(t, userID, user.ID)
	assert.Len(t, storetest.ListAllSessions(t, st, userID), 1)
}

func TestCredentialCreationOrdersAgainstUserRevocation(t *testing.T) {
	t.Run("credential created before revocation is invalidated", func(t *testing.T) {
		st := setupStore(t)
		userID := createTestUser(t, st)
		ctx := context.Background()

		createdSession, err := auth.CreateSession(ctx, st, hubtestutil.TestSecretHasher(), userid.MustNew(userID), auth.SessionCreationOptions{Lifetime: auth.DefaultSessionDuration, Proof: auth.SignInProvedNoFactor})
		require.NoError(t, err)
		require.NoError(t, st.RunInTransaction(ctx, func(tx store.Store) error {
			_, _, err := auth.RevokeAllUserCredentials(ctx, tx, userid.MustNew(userID))
			return err
		}))

		_, err = auth.ValidateToken(ctx, st, hubtestutil.TestSecretHasher(), createdSession.Token)
		require.Error(t, err)
		assert.Equal(t, connect.CodeUnauthenticated, connect.CodeOf(err))
	})

	t.Run("credential created after revocation uses new generation", func(t *testing.T) {
		st := setupStore(t)
		userID := createTestUser(t, st)
		ctx := context.Background()

		require.NoError(t, st.RunInTransaction(ctx, func(tx store.Store) error {
			_, _, err := auth.RevokeAllUserCredentials(ctx, tx, userid.MustNew(userID))
			return err
		}))
		createdSession, err := auth.CreateSession(ctx, st, hubtestutil.TestSecretHasher(), userid.MustNew(userID), auth.SessionCreationOptions{Lifetime: auth.DefaultSessionDuration, Proof: auth.SignInProvedNoFactor})
		require.NoError(t, err)

		info, err := auth.ValidateToken(ctx, st, hubtestutil.TestSecretHasher(), createdSession.Token)
		require.NoError(t, err)
		user, err := st.Users().GetByID(ctx, userID)
		require.NoError(t, err)
		assert.Equal(t, user.AuthGeneration, info.UserAuthGeneration)
	})
}

func TestRevokeAllUserCredentialsEmitsOnlyGenerationEvent(t *testing.T) {
	st := setupStore(t)
	userID := createTestUser(t, st)
	ctx := context.Background()

	require.NoError(t, st.APITokens().Create(ctx, store.CreateAPITokenParams{
		Issuance:         store.APITokenIssuanceAuthorizationCode,
		ID:               id.Generate(),
		UserID:           userid.MustNew(userID),
		ClientID:         oauthapp.ControlCLIClientID,
		InstallationName: "test",
		GrantedScopes:    authscope.NonAdminGrant().String(),
		SecretHash:       []byte("hash"),
	}))
	workerID := id.Generate()
	require.NoError(t, st.Workers().Create(ctx, store.CreateWorkerParams{
		ID:            workerID,
		AuthTokenHash: hubtestutil.TestSecretHasher().Hash(id.Generate()),
		RegisteredBy:  userid.MustNew(userID),
		PublicKeys:    storetest.WorkerKeys(workerkeystest.SeededWorkerFill),
	}))
	require.NoError(t, st.DelegationTokens().Create(ctx, store.CreateDelegationTokenParams{
		GrantedScopes: "workspace:read workspace:write worker:read",
		ID:            id.Generate(), UserID: userid.MustNew(userID), WorkerID: workerID,
		SecretHash: []byte("hash"), ExpiresAt: time.Now().Add(time.Hour),
	}))

	require.NoError(t, st.RunInTransaction(ctx, func(tx store.Store) error {
		apiCount, delegationCount, err := auth.RevokeAllUserCredentials(ctx, tx, userid.MustNew(userID))
		require.Equal(t, int64(1), apiCount)
		require.Equal(t, int64(1), delegationCount)
		return err
	}))
	published, err := st.RevocationEvents().PublishPending(ctx, 10)
	require.NoError(t, err)
	require.Equal(t, int64(1), published)
	events, err := st.RevocationEvents().ListPublishedAfter(ctx, 0, 10)
	require.NoError(t, err)
	require.Len(t, events, 1)
	assert.Equal(t, store.RevocationEventKindUserTokens, events[0].Event.Kind)
	assert.Equal(t, int64(1), events[0].Event.UserAuthGeneration)
}

func TestValidateToken_Success(t *testing.T) {
	st := setupStore(t)
	createTestUser(t, st)
	ctx := context.Background()

	session, _ := hubtestutil.LoginWithoutWindow(t, st, hubtestutil.TestSecretHasher(), "testuser", "password123", auth.DefaultSessionDuration)

	info, err := auth.ValidateToken(ctx, st, hubtestutil.TestSecretHasher(), session.Token)
	require.NoError(t, err)
	assert.Equal(t, "testuser", info.Username)
	assert.True(t, info.IsAdmin)

	sess, err := st.Sessions().GetByID(ctx, hubtestutil.SessionIDFromCookie(t, session.Token), time.Now().UTC())
	require.NoError(t, err)
	assert.True(t, info.AuthenticatedAt.Equal(sess.CreatedAt.UTC()),
		"session authentication must use the database session creation timestamp")
}

func TestValidateToken_InvalidToken(t *testing.T) {
	st := setupStore(t)
	ctx := context.Background()

	_, err := auth.ValidateToken(ctx, st, hubtestutil.TestSecretHasher(), "invalid-token")
	require.Error(t, err)
}

func TestContextUserRoundtrip(t *testing.T) {
	info := &auth.UserInfo{
		ID:       userid.MustNew("user-1"),
		Username: "alice",
		IsAdmin:  true,
	}

	ctx := auth.WithUser(context.Background(), info)
	got := auth.GetUser(ctx)
	require.NotNil(t, got)
	assert.Equal(t, info.ID, got.ID)
}

func TestMustGetUser_NoUser(t *testing.T) {
	_, err := auth.MustGetUser(context.Background())
	require.Error(t, err)
}

// WorkspaceCanAccess denies a deleted workspace to its owner.
func TestWorkspaceCanAccessEnforcesDeletion(t *testing.T) {
	st := setupStore(t)
	ctx := context.Background()
	owner := storetest.SeedUser(t, st, "deletion-owner")
	ownerID := userid.MustNew(owner.ID)
	workspaceID := id.Generate()
	require.NoError(t, st.Workspaces().Create(ctx, store.CreateWorkspaceParams{
		ID: workspaceID, OwnerUserID: ownerID, SealedMeta: sealtest.WorkspaceMeta(t, ownerID.String(), workspaceID, "readable"), RootNodeID: id.Generate(),
	}))

	allowed, err := auth.WorkspaceCanAccess(ctx, st, workspaceID, ownerID)
	require.NoError(t, err)
	require.True(t, allowed)

	_, err = st.Workspaces().SoftDelete(ctx, store.SoftDeleteWorkspaceParams{ID: workspaceID, OwnerUserID: ownerID})
	require.NoError(t, err)
	allowed, err = auth.WorkspaceCanAccess(ctx, st, workspaceID, ownerID)
	require.NoError(t, err)
	assert.False(t, allowed, "the owner cannot read a deleted workspace")
}

// Empty identifiers must deny access without reading the store.
// These cases cover the combined guards in WorkspaceCanAccess and its loader.
type noWorkspaceReads struct{ store.Store }

func (noWorkspaceReads) Workspaces() store.WorkspaceStore {
	panic("unexpected workspace store access")
}

func TestWorkspaceCanAccessFailsClosedOnEmptyIDs(t *testing.T) {
	st := noWorkspaceReads{}
	for _, tc := range []struct {
		name        string
		userID      userid.UserID
		workspaceID string
	}{
		{"empty workspace id", userid.MustNew("real-user"), ""},
		{"zero user id", userid.UserID{}, "real-ws"},
		{"both empty/zero", userid.UserID{}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ok, err := auth.WorkspaceCanAccess(context.Background(), st, tc.workspaceID, tc.userID)
			assert.NoError(t, err)
			assert.False(t, ok, "an empty userID or workspaceID must fail closed at the boundary")
		})
	}
}

// Every ownership check uses IsOwner. A nil workspace must deny access without a panic.
// Nil can come from a store that returns (nil, nil) or from a failed batch entry.
// A zero user ID must never match an owner.
func TestIsOwnerFailsClosed(t *testing.T) {
	ws := &store.Workspace{ID: "ws1", OwnerUserID: "owner-1"}
	assert.True(t, auth.IsOwner(ws, userid.MustNew("owner-1")), "the owner matches")
	assert.False(t, auth.IsOwner(ws, userid.MustNew("someone-else")), "a non-owner is denied")
	assert.False(t, auth.IsOwner(ws, userid.UserID{}), "a zero UserID never matches")
	assert.False(t, auth.IsOwner(nil, userid.MustNew("owner-1")), "a nil workspace is a deny, not a panic")
	assert.False(t, auth.IsOwner(nil, userid.UserID{}), "nil workspace + zero UserID is a deny")
}

// blankIDUserStore supplies a user row with an empty ID.
// Store validation rejects that row, but raw SQL can still create invalid data.
// This fixture injects the row without adding an invalid insert path to the store helper.
type blankIDUserStore struct {
	store.Store
	users store.UserStore
}

func (s blankIDUserStore) Users() store.UserStore { return s.users }

type blankIDUsers struct {
	store.UserStore
	row *store.User
}

func (s blankIDUsers) GetByUsername(context.Context, string) (*store.User, error) {
	return s.row, nil
}

// Login must reject an empty user ID without creating a session or causing a panic.
// The correct password ensures that password verification cannot explain the refusal.
// Three checks reject this row: initial ID validation, validation under the transaction lock, and CreateSession.
// Removing initial validation alone leaves this test green because the later checks still reject the ID.
// This test covers their combined result. zeroUserIDDenyFuncs checks CreateSession separately.
func TestLogin_BlankUserIDRowIsRefusedNotPanicked(t *testing.T) {
	st := setupStore(t)
	hash, err := password.Hash("correct-horse-battery")
	require.NoError(t, err)

	wrapped := blankIDUserStore{
		Store: st,
		users: blankIDUsers{UserStore: st.Users(), row: &store.User{
			ID: "", Username: "blank", PasswordHash: hash, FirstCredentialExempt: true,
		}},
	}

	require.NotPanics(t, func() {
		session, user, loginErr := auth.Login(context.Background(), wrapped, hubtestutil.TestSecretHasher(), "blank", "correct-horse-battery", auth.DefaultSessionDuration)
		require.Error(t, loginErr)
		assert.Equal(t, connect.CodeUnauthenticated, connect.CodeOf(loginErr),
			"a blank-id row is refused as bad credentials, not surfaced as an internal error")
		assert.Empty(t, session.Token, "no session token is handed back for a blank-id row")
		assert.Nil(t, user, "no user is handed back for a blank-id row")
	})
}

// blankIDSessionStore supplies a joined session with an empty user ID.
// This tests invalid stored data without bypassing validation in a real store.
type blankIDSessionStore struct {
	store.Store
	sessions store.SessionStore
}

func (s blankIDSessionStore) Sessions() store.SessionStore { return s.sessions }

type blankIDSessions struct {
	store.SessionStore
	row       *store.SessionWithUser
	lookupIDs []string
}

func (s *blankIDSessions) ValidateWithUser(_ context.Context, sessionID string, _ time.Time) (*store.SessionWithUser, error) {
	s.lookupIDs = append(s.lookupIDs, sessionID)
	return s.row, nil
}

// Every RPC that authenticates with a cookie uses ValidateToken.
// This session is unexpired and has a username. Only its empty user ID explains the refusal.
// Replacing validation with MustNew would cause a panic.
func TestValidateToken_BlankUserIDIsUnauthenticatedNotPanic(t *testing.T) {
	st := setupStore(t)
	sessionID, secret := id.Generate(), id.Generate()
	wrapped := blankIDSessionStore{
		Store: st,
		sessions: &blankIDSessions{SessionStore: st.Sessions(), row: &store.SessionWithUser{SecretHash: hubtestutil.TestSecretHasher().Hash(secret),
			UserID:    "",
			Username:  "blank",
			CreatedAt: time.Now().Add(-time.Minute),
			ExpiresAt: time.Now().Add(time.Hour),
		}},
	}

	require.NotPanics(t, func() {
		info, err := auth.ValidateToken(context.Background(), wrapped, hubtestutil.TestSecretHasher(), auth.FormatSessionToken(sessionID, secret))
		require.Error(t, err)
		assert.Equal(t, connect.CodeUnauthenticated, connect.CodeOf(err),
			"a blank joined user_id fails closed the same way an expired session does")
		assert.Nil(t, info)
	})
	assert.Equal(t, []string{sessionID}, wrapped.sessions.(*blankIDSessions).lookupIDs,
		"the credential must reach the blank-user fixture exactly once")
}
