package service_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect/v2"
	"github.com/leapmux/leapmux/internal/hub/oauthapp"
	"github.com/leapmux/leapmux/internal/util/userid"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/hub/auth"
	"github.com/leapmux/leapmux/internal/hub/service"
	"github.com/leapmux/leapmux/internal/hub/store"
	"github.com/leapmux/leapmux/internal/hub/store/storetest"
	hubtestutil "github.com/leapmux/leapmux/internal/hub/testutil"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/internal/workerkeys/workerkeystest"
)

// ownedTabPollSpy counts the ownership-poll's point lookups.
//
// waitForTabOwnership is a loop over WorkspaceTabIndex().GetOwned, so "did the
// poll run?" -- the property the mint-ordering test actually cares about -- is
// a CALL COUNT, observable directly and deterministically. The test used to
// infer it from wall-clock elapsed time instead, which is a proxy: a request
// that polls zero times still takes however long the machine takes to serve an
// HTTP round trip, so the assertion failed under load with nothing wrong.
//
// Delegates to the wrapped store, never back through the env's store handle --
// routing a wrapper through the thing it wraps is how these re-enter or recurse.
type ownedTabPollSpy struct {
	store.LayoutStore
	calls       atomic.Int64
	afterLookup func(context.Context, userid.UserID, string, int64, *store.LayoutTab, error)
}

func (s *ownedTabPollSpy) GetTab(ctx context.Context, userID userid.UserID, tabID string) (*store.LayoutTab, error) {
	call := s.calls.Add(1)
	row, err := s.LayoutStore.GetTab(ctx, userID, tabID)
	if s.afterLookup != nil {
		s.afterLookup(ctx, userID, tabID, call, row, err)
	}
	return row, err
}

// tabIndexSpyStore swaps one accessor and passes everything else straight
// through, mirroring cleanupSpyStore in cleanup_test.go.
type tabIndexSpyStore struct {
	store.Store
	layout *ownedTabPollSpy
}

func (s tabIndexSpyStore) Layout() store.LayoutStore {
	return s.layout
}

type delegationEnv struct {
	probe  *cachedBearerProbe
	closer *recordingBearerCloser
	store  store.Store
	// ownershipPolls counts GetOwned lookups made through the handler's store.
	ownershipPolls  *ownedTabPollSpy
	validator       *auth.TokenValidator
	cache           *auth.AuthContextRegistry
	server          *httptest.Server
	handler         *service.WorkerDelegationHandler
	userID          string
	workerID        string
	workerAuthToken string
	workspaceID     string
	tabID           string
}

// setupDelegation seeds a complete (worker, workspace, workspace_tab)
// triple owned by the bootstrap admin so the mint authz check has
// something to verify.
func setupDelegation(t *testing.T) *delegationEnv {
	t.Helper()
	st := hubtestutil.OpenTestStore(t)
	hubtestutil.CreateTestAdmin(t, st)

	pepper := []byte("0123456789abcdef0123456789abcdef")
	tv, err := auth.NewTokenValidator(st, pepper)
	require.NoError(t, err)
	interceptor, sc := hubtestutil.NewAuthInterceptor(t, auth.InterceptorOptions{SessionHasher: hubtestutil.TestSecretHasher(), Store: st, TokenValidator: tv})
	t.Cleanup(sc.Stop)

	mux := http.NewServeMux()
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	probe := mountCachedBearerProbe(mux, srv, interceptor)
	closer := &recordingBearerCloser{}

	// The handler sees the spy; the test body keeps using `st` directly for
	// seeding, so setup writes are not counted as polls.
	polls := &ownedTabPollSpy{LayoutStore: st.Layout()}
	// closer is also the rescheduler, so a test reads from it whether a
	// renewal moved the expiry of the token's channels.
	h := service.NewWorkerDelegationHandler(tabIndexSpyStore{Store: st, layout: polls}, tv, auth.NewCredentialLifecycleEffects(sc, closer, closer))
	// Tests don't want production-grade backoff; shrink the
	// tab-creation propagation window so "tab missing" cases fail fast
	// while still exercising the polling loop.
	h.TabPropagationTimeout = testTabPropagationTimeout
	h.TabPropagationStep = 5 * time.Millisecond
	h.RegisterRoutes(mux)

	u, err := st.Users().GetByUsername(context.Background(), "admin")
	require.NoError(t, err)

	workerID := id.Generate()
	workerAuthToken := id.Generate()
	require.NoError(t, st.Workers().Create(context.Background(), store.CreateWorkerParams{
		ID:            workerID,
		AuthTokenHash: hubtestutil.TestSecretHasher().Hash(workerAuthToken),
		RegisteredBy:  userid.MustNew(u.ID),
		PublicKeys:    storetest.WorkerKeys(workerkeystest.SeededWorkerFill),
	}))

	workspaceID, tabID := seedHostedTab(t, st, u.ID, workerID)

	return &delegationEnv{
		probe: probe, closer: closer,
		store:           st,
		ownershipPolls:  polls,
		validator:       tv,
		cache:           sc,
		server:          srv,
		handler:         h,
		userID:          u.ID,
		workerID:        workerID,
		workerAuthToken: workerAuthToken,
		workspaceID:     workspaceID,
		tabID:           tabID,
	}
}

// seedHostedTab seeds a workspace of the user and an agent tab in it that the
// worker hosts, and returns their ids. layout_tabs has a foreign key to
// workspaces, so the workspace comes first.
func seedHostedTab(t *testing.T, st store.Store, userID, workerID string) (workspaceID, tabID string) {
	t.Helper()
	workspaceID = storetest.SeedWorkspace(t, st, userID, "ws")
	tabID = id.Generate()
	uid := userid.MustNew(userID)
	require.NoError(t, st.Layout().UpsertNode(context.Background(), store.UpsertLayoutNodeParams{
		UserID:      uid,
		NodeID:      "tile-1",
		WorkspaceID: workspaceID,
		Kind:        leapmuxv1.NodeKind_NODE_KIND_LEAF,
	}))
	require.NoError(t, st.Layout().UpsertTab(context.Background(), store.UpsertLayoutTabParams{
		UserID:      uid,
		WorkspaceID: workspaceID,
		WorkerID:    workerID,
		TabType:     leapmuxv1.TabType_TAB_TYPE_AGENT,
		TabID:       tabID,
		Position:    "a",
		TileID:      "tile-1",
	}))
	return workspaceID, tabID
}

func mintRequest(t *testing.T, env *delegationEnv, workerAuthToken string, body any) *http.Response {
	t.Helper()
	return postDelegationRoute(t, env.server.URL, "mint", workerAuthToken, body)
}

func revokeRequest(t *testing.T, env *delegationEnv, workerAuthToken string, body any) *http.Response {
	t.Helper()
	return postDelegationRoute(t, env.server.URL, "revoke", workerAuthToken, body)
}

func renewRequest(t *testing.T, env *delegationEnv, workerAuthToken string, body any) *http.Response {
	t.Helper()
	return postDelegationRoute(t, env.server.URL, "renew", workerAuthToken, body)
}

// postDelegationRoute posts body as JSON to one route of the delegation
// handler that serves baseURL. An empty workerAuthToken sends no Authorization
// header.
func postDelegationRoute(t *testing.T, baseURL, route, workerAuthToken string, body any) *http.Response {
	t.Helper()
	buf, err := json.Marshal(body)
	require.NoError(t, err)
	req, err := http.NewRequest(http.MethodPost, baseURL+"/worker/delegation-tokens/"+route, bytes.NewReader(buf))
	require.NoError(t, err)
	if workerAuthToken != "" {
		req.Header.Set("Authorization", "Bearer "+workerAuthToken)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	return resp
}

// mintDelegationToken mints a token for the tab of env through the mint route,
// with the given lifetime, and returns its id and its bearer.
func mintDelegationToken(t *testing.T, env *delegationEnv, ttl time.Duration) (tokenID, access string) {
	t.Helper()
	resp := mintRequest(t, env, env.workerAuthToken, map[string]any{
		"user_id":           env.userID,
		"issued_for_tab_id": env.tabID,
		"ttl_seconds":       int64(ttl / time.Second),
	})
	defer func() { _ = resp.Body.Close() }()
	require.Equal(t, http.StatusOK, resp.StatusCode)
	var body struct {
		TokenID     string `json:"token_id"`
		AccessToken string `json:"access_token"`
	}
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&body))
	require.NotEmpty(t, body.TokenID)
	require.NotEmpty(t, body.AccessToken)
	return body.TokenID, body.AccessToken
}

// delegationTokenExpiry reads the expiry that the store holds for a token.
func delegationTokenExpiry(t *testing.T, env *delegationEnv, tokenID string) time.Time {
	t.Helper()
	row, err := env.store.DelegationTokens().GetByID(context.Background(), tokenID)
	require.NoError(t, err)
	return row.ExpiresAt
}

// seedSecondWorker registers another worker of the same user, which hosts no
// tab, and returns its auth token.
func seedSecondWorker(t *testing.T, env *delegationEnv) (workerAuthToken string) {
	t.Helper()
	workerAuthToken = id.Generate()
	require.NoError(t, env.store.Workers().Create(context.Background(), store.CreateWorkerParams{
		ID:            id.Generate(),
		AuthTokenHash: hubtestutil.TestSecretHasher().Hash(workerAuthToken),
		RegisteredBy:  userid.MustNew(env.userID),
		PublicKeys:    storetest.WorkerKeys(workerkeystest.SeededWorkerFill),
	}))
	return workerAuthToken
}

// assertStatusAndBody asserts the status of resp and that its body holds want.
func assertStatusAndBody(t *testing.T, resp *http.Response, status int, want string) {
	t.Helper()
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	assert.Equal(t, status, resp.StatusCode, "body: %s", body)
	assert.Contains(t, string(body), want)
}

// testTabPropagationTimeout shrinks the tab-creation propagation window so the
// cases that DO exercise the polling loop ("tab missing") finish quickly.
//
// It is no longer what any assertion compares against. "The poll did not run"
// is asserted by counting GetOwned calls (see ownedTabPollSpy), so this value
// only has to be small enough to keep the suite fast -- shrinking it further
// cannot weaken a test, and lengthening it cannot flake one.
const testTabPropagationTimeout = 50 * time.Millisecond

func TestWorkerDelegation_Mint_HappyPath(t *testing.T) {
	t.Parallel()

	env := setupDelegation(t)

	resp := mintRequest(t, env, env.workerAuthToken, map[string]any{
		"user_id":           env.userID,
		"issued_for_tab_id": env.tabID,
		"ttl_seconds":       60,
	})
	defer func() { _ = resp.Body.Close() }()
	require.Equal(t, http.StatusOK, resp.StatusCode)

	var body map[string]any
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&body))
	access, _ := body["access_token"].(string)
	tokenID, _ := body["token_id"].(string)
	require.True(t, strings.HasPrefix(access, "lmx_"))
	require.NotEmpty(t, tokenID)

	// Validator must accept the minted bearer.
	info, err := env.validator.ValidateBearer(context.Background(), access)
	require.NoError(t, err)
	assert.Equal(t, env.userID, info.ID.String())

	// Persisted row carries the worker_id provenance for revocation
	// authz.
	row, err := env.store.DelegationTokens().GetByID(context.Background(), tokenID)
	require.NoError(t, err)
	assert.Equal(t, env.workerID, row.WorkerID)
}

func TestWorkerDelegation_Mint_RejectsMissingBearer(t *testing.T) {
	t.Parallel()

	env := setupDelegation(t)
	resp := mintRequest(t, env, "", map[string]any{
		"user_id":           env.userID,
		"issued_for_tab_id": env.tabID,
	})
	defer func() { _ = resp.Body.Close() }()
	assert.Equal(t, http.StatusUnauthorized, resp.StatusCode)
}

func TestWorkerDelegation_Mint_RejectsUnknownWorkerToken(t *testing.T) {
	t.Parallel()

	env := setupDelegation(t)
	resp := mintRequest(t, env, "not-a-real-worker-token", map[string]any{
		"user_id":           env.userID,
		"issued_for_tab_id": env.tabID,
	})
	defer func() { _ = resp.Body.Close() }()
	assert.Equal(t, http.StatusUnauthorized, resp.StatusCode)
}

func TestWorkerDelegation_Mint_RejectsMissingFields(t *testing.T) {
	t.Parallel()

	env := setupDelegation(t)
	resp := mintRequest(t, env, env.workerAuthToken, map[string]any{
		// user_id missing
		"issued_for_tab_id": env.tabID,
	})
	defer func() { _ = resp.Body.Close() }()
	assert.Equal(t, http.StatusBadRequest, resp.StatusCode)
}

func TestWorkerDelegation_Mint_RejectsTabOwnedByDifferentWorker(t *testing.T) {
	t.Parallel()

	env := setupDelegation(t)

	// Seed a second worker (also owned by the same user) that is NOT
	// the host of env.tabID.
	otherWorkerID := id.Generate()
	otherAuthToken := id.Generate()
	require.NoError(t, env.store.Workers().Create(context.Background(), store.CreateWorkerParams{
		ID:            otherWorkerID,
		AuthTokenHash: hubtestutil.TestSecretHasher().Hash(otherAuthToken),
		RegisteredBy:  userid.MustNew(env.userID),
		PublicKeys:    storetest.WorkerKeys(workerkeystest.SeededWorkerFill),
	}))

	resp := mintRequest(t, env, otherAuthToken, map[string]any{
		"user_id":           env.userID,
		"issued_for_tab_id": env.tabID, // hosted by env.workerID
	})
	defer func() { _ = resp.Body.Close() }()
	assert.Equal(t, http.StatusForbidden, resp.StatusCode)
	body, _ := io.ReadAll(resp.Body)
	assert.Contains(t, string(body), "tab not owned by calling worker")
}

func TestWorkerDelegation_Mint_RejectsBeforeTabPropagation(t *testing.T) {
	t.Parallel()

	env := setupDelegation(t)
	// Mint for a tab_id that has no row yet — emulates the tab-creation race
	// resolving negatively (tab will never appear). With test-tuned
	// retry windows this resolves to 403 in ~50ms instead of waiting
	// the full production backoff.
	resp := mintRequest(t, env, env.workerAuthToken, map[string]any{
		"user_id":           env.userID,
		"issued_for_tab_id": "nonexistent-tab",
	})
	defer func() { _ = resp.Body.Close() }()
	assert.Equal(t, http.StatusForbidden, resp.StatusCode)
}

// TestWorkerDelegation_Mint_RetriesUntilTabPropagates exercises the
// tab-creation race recovery path: a worker that races mint ahead of the
// hub-side layout_tabs commit must succeed once the row appears,
// not fail with a hard 403. This is the "lazy-mint resolves the
// chicken-and-egg" guarantee the plan requires.
func TestWorkerDelegation_Mint_RetriesUntilTabPropagates(t *testing.T) {
	t.Parallel()
	env := setupDelegation(t)
	env.handler.TabPropagationTimeout = 30 * time.Second
	env.handler.TabPropagationStep = time.Millisecond
	lateTabID := id.Generate()
	type lookupObservation struct {
		row                  *store.LayoutTab
		lookupErr, insertErr error
	}
	observed := make(chan lookupObservation, 1)
	env.ownershipPolls.afterLookup = func(ctx context.Context, _ userid.UserID, _ string, call int64, row *store.LayoutTab, lookupErr error) {
		if call != 1 {
			return
		}
		uid := userid.MustNew(env.userID)
		insertErr := env.store.Layout().UpsertNode(ctx, store.UpsertLayoutNodeParams{
			UserID: uid, NodeID: "tile-2", WorkspaceID: env.workspaceID, Kind: leapmuxv1.NodeKind_NODE_KIND_LEAF,
		})
		if insertErr == nil {
			insertErr = env.store.Layout().UpsertTab(ctx, store.UpsertLayoutTabParams{
				UserID: uid, WorkspaceID: env.workspaceID, WorkerID: env.workerID,
				TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabID: lateTabID, Position: "b", TileID: "tile-2",
			})
		}
		observed <- lookupObservation{row, lookupErr, insertErr}
	}
	resp := mintRequest(t, env, env.workerAuthToken, map[string]any{
		"user_id": env.userID, "issued_for_tab_id": lateTabID,
	})
	defer func() { _ = resp.Body.Close() }()
	first := <-observed
	require.Nil(t, first.row)
	require.ErrorIs(t, first.lookupErr, store.ErrNotFound)
	require.NoError(t, first.insertErr)
	require.GreaterOrEqual(t, env.ownershipPolls.calls.Load(), int64(2))
	require.Equal(t, http.StatusOK, resp.StatusCode)
}

func TestWorkerDelegation_Mint_RejectsCrossUserMint(t *testing.T) {
	t.Parallel()

	env := setupDelegation(t)

	// Seed a second user and try to mint for env.workerID.
	otherUserID := hubtestutil.CreateTestUser(t, env.store, "other-user", "p")
	resp := mintRequest(t, env, env.workerAuthToken, map[string]any{
		"user_id":           otherUserID, // owned by admin, not other
		"issued_for_tab_id": env.tabID,
	})
	defer func() { _ = resp.Body.Close() }()
	assert.Equal(t, http.StatusForbidden, resp.StatusCode)
}

// The token authenticates as req.UserID, so the mint requires that user to be
// exactly the calling worker's own registrant -- and with the workspace pin
// gone, that is the WHOLE tenancy check. Owner-only access makes a worker
// hosting a foreign user's tab unreachable through the normal CRDT path, so
// this inserts the tab row directly to stand in for any future path that lets
// that state arise: the tab-ownership check passes (the worker hosts the tab),
// so only the explicit registrant guard catches it.
func TestWorkerDelegation_Mint_RejectsUserWhoIsNotTheWorkersRegistrant(t *testing.T) {
	t.Parallel()

	env := setupDelegation(t)
	ctx := context.Background()

	otherUserID := hubtestutil.CreateTestUser(t, env.store, "foreign-owner", "p")
	other, err := env.store.Users().GetByID(ctx, otherUserID)
	require.NoError(t, err)

	// env.workerID is registered by admin, not by `other`.
	_, otherTab := seedHostedTab(t, env.store, other.ID, env.workerID)

	resp := mintRequest(t, env, env.workerAuthToken, map[string]any{
		"user_id":           other.ID, // owned by `other`, who is NOT the worker's registrant
		"issued_for_tab_id": otherTab,
	})
	defer func() { _ = resp.Body.Close() }()
	assert.Equal(t, http.StatusForbidden, resp.StatusCode)
	body, _ := io.ReadAll(resp.Body)
	assert.Contains(t, string(body), "registrant")
}

// TestWorkerDelegation_Mint_RefusesAForeignUserWithoutPolling pins the ORDER of
// the two 403 checks, not merely that a foreign user_id is refused (which
// TestWorkerDelegation_Mint_RejectsCrossUserMint already covers).
//
// Polling before the registrant check would consume the propagation timeout
// for a foreign user. The test requires zero ownership lookups, so the
// refusal cannot depend on that timeout.
//
// The message distinguishes the two paths -- "user is not the worker's
// registrant" can only come from the check that now runs first.
func TestWorkerDelegation_Mint_RefusesAForeignUserWithoutPolling(t *testing.T) {
	t.Parallel()

	env := setupDelegation(t)
	otherUserID := hubtestutil.CreateTestUser(t, env.store, "other-user-no-poll", "p")

	resp := mintRequest(t, env, env.workerAuthToken, map[string]any{
		"user_id":           otherUserID,
		"issued_for_tab_id": "nonexistent-tab",
	})
	defer func() { _ = resp.Body.Close() }()

	require.Equal(t, http.StatusForbidden, resp.StatusCode)
	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	assert.Contains(t, string(body), "user is not the worker's registrant",
		"the registrant check must be the one that refuses, which means it ran first")
	// The poll ITSELF, counted -- not the wall-clock time it would have taken.
	//
	// This asserted `elapsed < testTabPropagationTimeout` before. That is a
	// proxy for "the poll did not run", and a load-sensitive one: serving the
	// HTTP round trip alone can exceed a 50ms budget on a busy machine, so the
	// test failed with the production ordering perfectly correct. Counting
	// GetOwned measures the property directly, is exact rather than
	// approximate, and cannot be perturbed by machine load at all.
	assert.Zero(t, env.ownershipPolls.calls.Load(),
		"a foreign user_id must be refused before the ownership poll, not after it")
}

func TestWorkerDelegation_Mint_BoundsTTL(t *testing.T) {
	t.Parallel()

	env := setupDelegation(t)
	// Request a TTL longer than DelegationTokenTTL (1h). Handler must
	// clamp to the max.
	huge := int64((10 * time.Hour) / time.Second)
	resp := mintRequest(t, env, env.workerAuthToken, map[string]any{
		"user_id":           env.userID,
		"issued_for_tab_id": env.tabID,
		"ttl_seconds":       huge,
	})
	defer func() { _ = resp.Body.Close() }()
	require.Equal(t, http.StatusOK, resp.StatusCode)
	var body map[string]any
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&body))
	expiresIn, _ := body["expires_in"].(float64)
	require.LessOrEqual(t, int64(expiresIn), int64(auth.DelegationTokenTTL/time.Second))
}

func TestWorkerDelegation_Revoke_HappyPath(t *testing.T) {
	t.Parallel()

	env := setupDelegation(t)

	// Mint then revoke.
	mintResp := mintRequest(t, env, env.workerAuthToken, map[string]any{
		"user_id":           env.userID,
		"issued_for_tab_id": env.tabID,
	})
	require.Equal(t, http.StatusOK, mintResp.StatusCode)
	var mintBody map[string]any
	require.NoError(t, json.NewDecoder(mintResp.Body).Decode(&mintBody))
	_ = mintResp.Body.Close()
	tokenID := mintBody["token_id"].(string)
	access := mintBody["access_token"].(string)

	user, lease := warmCachedBearerLease(t, env.probe, env.cache, access)
	keeperID, keeperSecret := id.Generate(), auth.MintAccessSecret()
	require.NoError(t, env.store.APITokens().Create(context.Background(), store.CreateAPITokenParams{
		Issuance: store.APITokenIssuanceAuthorizationCode,
		ID:       keeperID, UserID: userid.MustNew(env.userID), ClientID: oauthapp.ControlCLIClientID,
		InstallationName: "unrelated", GrantedScopes: "workspace:read", SecretHash: env.validator.HashSecret(keeperSecret),
	}))
	keeper := auth.FormatBearer(auth.BearerKindAPI, keeperID, keeperSecret)
	keeperUser, keeperLease := warmCachedBearerLease(t, env.probe, env.cache, keeper)

	revokeResp := revokeRequest(t, env, env.workerAuthToken, map[string]any{"token_id": tokenID})
	defer func() { _ = revokeResp.Body.Close() }()
	require.Equal(t, http.StatusNoContent, revokeResp.StatusCode)

	// Row is revoked.
	row, err := env.store.DelegationTokens().GetByID(context.Background(), tokenID)
	require.NoError(t, err)
	assert.NotNil(t, row.RevokedAt)

	_, err = env.probe.authenticate(access)
	require.Equal(t, connect.CodeUnauthenticated, connect.CodeOf(err))
	assert.ErrorIs(t, lease.Err(), context.Canceled)
	assert.False(t, env.cache.IsAuthContextCurrent(user))
	assert.Equal(t, []auth.BearerRef{auth.NewBearerRef(auth.BearerKindDelegation, tokenID)}, env.closer.snapshotRefs())
	_, err = env.probe.authenticate(keeper)
	require.NoError(t, err)
	assert.NoError(t, keeperLease.Err())
	assert.True(t, env.cache.IsAuthContextCurrent(keeperUser))
}

func TestWorkerDelegation_Revoke_RejectsUnauthenticatedCall(t *testing.T) {
	t.Parallel()

	env := setupDelegation(t)
	resp := revokeRequest(t, env, "", map[string]any{"token_id": "t-1"})
	defer func() { _ = resp.Body.Close() }()
	assert.Equal(t, http.StatusUnauthorized, resp.StatusCode)
}

func TestWorkerDelegation_Revoke_RejectsCrossWorkerRevocation(t *testing.T) {
	t.Parallel()

	env := setupDelegation(t)

	// Mint via env's worker.
	mintResp := mintRequest(t, env, env.workerAuthToken, map[string]any{
		"user_id":           env.userID,
		"issued_for_tab_id": env.tabID,
	})
	var body map[string]any
	require.NoError(t, json.NewDecoder(mintResp.Body).Decode(&body))
	_ = mintResp.Body.Close()
	tokenID := body["token_id"].(string)

	// Seed a second worker; revocation must fail because the token was
	// minted by env.workerID, not this worker.
	otherWorkerID := id.Generate()
	otherAuthToken := id.Generate()
	require.NoError(t, env.store.Workers().Create(context.Background(), store.CreateWorkerParams{
		ID:            otherWorkerID,
		AuthTokenHash: hubtestutil.TestSecretHasher().Hash(otherAuthToken),
		RegisteredBy:  userid.MustNew(env.userID),
		PublicKeys:    storetest.WorkerKeys(workerkeystest.SeededWorkerFill),
	}))

	resp := revokeRequest(t, env, otherAuthToken, map[string]any{"token_id": tokenID})
	defer func() { _ = resp.Body.Close() }()
	assert.Equal(t, http.StatusForbidden, resp.StatusCode)

	// Token must still be valid (not revoked by the failed call).
	row, err := env.store.DelegationTokens().GetByID(context.Background(), tokenID)
	require.NoError(t, err)
	assert.Nil(t, row.RevokedAt)
}

func TestWorkerDelegation_Revoke_UnknownTokenIs404(t *testing.T) {
	t.Parallel()

	env := setupDelegation(t)
	resp := revokeRequest(t, env, env.workerAuthToken, map[string]any{"token_id": "never-existed"})
	defer func() { _ = resp.Body.Close() }()
	assert.Equal(t, http.StatusNotFound, resp.StatusCode)
}

func TestWorkerDelegation_Renew_HappyPath(t *testing.T) {
	t.Parallel()

	env := setupDelegation(t)
	tokenID, access := mintDelegationToken(t, env, time.Minute)
	before := delegationTokenExpiry(t, env, tokenID)

	resp := renewRequest(t, env, env.workerAuthToken, map[string]any{
		"token_id":          tokenID,
		"issued_for_tab_id": env.tabID,
	})
	defer func() { _ = resp.Body.Close() }()
	require.Equal(t, http.StatusOK, resp.StatusCode)
	var body map[string]any
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&body))
	assert.Equal(t, map[string]any{"expires_in": float64(auth.DelegationTokenTTL / time.Second)}, body,
		"the response states the full lifetime and nothing else")
	assert.EqualValues(t, 3600, body["expires_in"])

	after := delegationTokenExpiry(t, env, tokenID)
	assert.True(t, after.After(before), "the renewal must move the expiry: %s is not after %s", after, before)
	assert.WithinDuration(t, time.Now().Add(auth.DelegationTokenTTL), after, time.Minute,
		"the new expiry is the full lifetime after the hub's clock, whatever lifetime the mint asked for")

	// The renewal keeps the secret, so the bearer of the mint still validates.
	info, err := env.validator.ValidateBearer(context.Background(), access)
	require.NoError(t, err)
	assert.Equal(t, env.userID, info.ID.String())
	assert.Empty(t, env.closer.snapshotRefs(), "a renewal closes no channel")
	assert.True(t, env.closer.rescheduled(tokenID), "a renewal moves the expiry of the token's channels")
}

func TestWorkerDelegation_Renew_RejectsUnauthenticatedCall(t *testing.T) {
	t.Parallel()

	env := setupDelegation(t)
	tokenID, _ := mintDelegationToken(t, env, time.Minute)
	before := delegationTokenExpiry(t, env, tokenID)

	resp := renewRequest(t, env, "", map[string]any{"token_id": tokenID, "issued_for_tab_id": env.tabID})
	defer func() { _ = resp.Body.Close() }()
	assert.Equal(t, http.StatusUnauthorized, resp.StatusCode)
	assert.True(t, before.Equal(delegationTokenExpiry(t, env, tokenID)), "a refused renewal must keep the expiry")
}

func TestWorkerDelegation_Renew_RejectsCrossWorkerRenewal(t *testing.T) {
	t.Parallel()

	env := setupDelegation(t)
	tokenID, _ := mintDelegationToken(t, env, time.Minute)
	before := delegationTokenExpiry(t, env, tokenID)

	// The second worker belongs to the same user, so only the minting worker
	// separates it from the token.
	resp := renewRequest(t, env, seedSecondWorker(t, env), map[string]any{
		"token_id":          tokenID,
		"issued_for_tab_id": env.tabID,
	})
	assertStatusAndBody(t, resp, http.StatusForbidden, "token not minted by calling worker")
	assert.True(t, before.Equal(delegationTokenExpiry(t, env, tokenID)), "a refused renewal must keep the expiry")
}

func TestWorkerDelegation_Renew_UnknownTokenIs404(t *testing.T) {
	t.Parallel()

	env := setupDelegation(t)
	resp := renewRequest(t, env, env.workerAuthToken, map[string]any{
		"token_id":          "never-existed",
		"issued_for_tab_id": env.tabID,
	})
	assertStatusAndBody(t, resp, http.StatusNotFound, "token not found")
}

func TestWorkerDelegation_Renew_RejectsARevokedToken(t *testing.T) {
	t.Parallel()

	env := setupDelegation(t)
	tokenID, access := mintDelegationToken(t, env, time.Minute)
	revoked := revokeRequest(t, env, env.workerAuthToken, map[string]any{"token_id": tokenID})
	require.Equal(t, http.StatusNoContent, revoked.StatusCode)
	require.NoError(t, revoked.Body.Close())
	before := delegationTokenExpiry(t, env, tokenID)

	resp := renewRequest(t, env, env.workerAuthToken, map[string]any{
		"token_id":          tokenID,
		"issued_for_tab_id": env.tabID,
	})
	assertStatusAndBody(t, resp, http.StatusConflict, "token is revoked or expired")

	// A revoked token never becomes valid again.
	_, err := env.validator.ValidateBearer(context.Background(), access)
	require.Error(t, err)
	assert.True(t, before.Equal(delegationTokenExpiry(t, env, tokenID)), "a refused renewal must keep the expiry")
}

func TestWorkerDelegation_Renew_RejectsAnExpiredToken(t *testing.T) {
	t.Parallel()

	env := setupDelegation(t)
	// The mint route refuses a lifetime in the past, so the row comes from the
	// store directly.
	tokenID := id.Generate()
	expired := time.Now().Add(-time.Minute).UTC().Truncate(time.Second)
	require.NoError(t, env.store.DelegationTokens().Create(context.Background(), store.CreateDelegationTokenParams{
		GrantedScopes: "workspace:read",
		ID:            tokenID,
		UserID:        userid.MustNew(env.userID),
		WorkerID:      env.workerID,
		SecretHash:    env.validator.HashSecret(auth.MintAccessSecret()),
		ExpiresAt:     expired,
	}))

	resp := renewRequest(t, env, env.workerAuthToken, map[string]any{
		"token_id":          tokenID,
		"issued_for_tab_id": env.tabID,
	})
	assertStatusAndBody(t, resp, http.StatusConflict, "token is revoked or expired")
	assert.True(t, expired.Equal(delegationTokenExpiry(t, env, tokenID)), "an expired token must stay expired")
}

// A privilege reduction fences the credentials of a user through
// users.auth_generation and revokes no delegation_tokens row. The validator
// refuses a token behind that generation, so the renewal must refuse it too:
// a 409 makes the Worker mint a new token, and a 200 would keep a refused
// bearer alive for the whole life of the spawn.
func TestWorkerDelegation_Renew_RejectsATokenThatAPrivilegeReductionFenced(t *testing.T) {
	t.Parallel()

	env := setupDelegation(t)
	ctx := context.Background()
	// The fixture admin has no verified email, and a grant does not fence, so
	// the token comes after the grant.
	require.NoError(t, env.store.Users().UpdateEmailVerified(ctx, store.UpdateUserEmailVerifiedParams{ID: env.userID, EmailVerified: true}))
	tokenID, access := mintDelegationToken(t, env, time.Minute)
	_, err := env.validator.ValidateBearer(ctx, access)
	require.NoError(t, err, "the token is valid before the reduction")

	require.NoError(t, env.store.Users().UpdateEmailVerified(ctx, store.UpdateUserEmailVerifiedParams{ID: env.userID, EmailVerified: false}))
	_, err = env.validator.ValidateBearer(ctx, access)
	require.ErrorIs(t, err, auth.ErrTokenRevoked, "the reduction fences the token")
	before := delegationTokenExpiry(t, env, tokenID)

	resp := renewRequest(t, env, env.workerAuthToken, map[string]any{
		"token_id":          tokenID,
		"issued_for_tab_id": env.tabID,
	})
	assertStatusAndBody(t, resp, http.StatusConflict, "token is revoked or expired")
	assert.True(t, before.Equal(delegationTokenExpiry(t, env, tokenID)), "a refused renewal must keep the expiry")
	assert.False(t, env.closer.rescheduled(tokenID), "a refused renewal must move no channel expiry")
}

func TestWorkerDelegation_Renew_RejectsATabThatTheWorkerDoesNotHost(t *testing.T) {
	t.Parallel()

	env := setupDelegation(t)
	tokenID, _ := mintDelegationToken(t, env, time.Minute)
	before := delegationTokenExpiry(t, env, tokenID)

	resp := renewRequest(t, env, env.workerAuthToken, map[string]any{
		"token_id":          tokenID,
		"issued_for_tab_id": id.Generate(),
	})
	assertStatusAndBody(t, resp, http.StatusForbidden, "tab not owned by calling worker")
	assert.True(t, before.Equal(delegationTokenExpiry(t, env, tokenID)), "a refused renewal must keep the expiry")
}

func TestWorkerDelegation_Renew_RejectsMissingFields(t *testing.T) {
	t.Parallel()

	env := setupDelegation(t)
	tokenID, _ := mintDelegationToken(t, env, time.Minute)
	before := delegationTokenExpiry(t, env, tokenID)

	for name, body := range map[string]map[string]any{
		"an empty token_id":          {"token_id": "", "issued_for_tab_id": env.tabID},
		"an empty issued_for_tab_id": {"token_id": tokenID, "issued_for_tab_id": ""},
	} {
		resp := renewRequest(t, env, env.workerAuthToken, body)
		assertStatusAndBody(t, resp, http.StatusBadRequest, "token_id, issued_for_tab_id are required")
		assert.True(t, before.Equal(delegationTokenExpiry(t, env, tokenID)), "%s must keep the expiry", name)
	}
}

func TestWorkerDelegation_Renew_GetMethodRejected(t *testing.T) {
	t.Parallel()

	env := setupDelegation(t)
	req, err := http.NewRequest(http.MethodGet, env.server.URL+"/worker/delegation-tokens/renew", nil)
	require.NoError(t, err)
	req.Header.Set("Authorization", "Bearer "+env.workerAuthToken)
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	assert.Equal(t, http.StatusMethodNotAllowed, resp.StatusCode)
}

func TestWorkerDelegation_Renew_RejectsMalformedJSON(t *testing.T) {
	t.Parallel()

	env := setupDelegation(t)
	req, err := http.NewRequest(http.MethodPost, env.server.URL+"/worker/delegation-tokens/renew",
		strings.NewReader("{not json"))
	require.NoError(t, err)
	req.Header.Set("Authorization", "Bearer "+env.workerAuthToken)
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	assertStatusAndBody(t, resp, http.StatusBadRequest, "bad json")
}

// Renew resolves the worker as the two other routes do, so a store fault there
// is the hub's failure too.
func TestWorkerDelegation_Renew_AnswersInternalOnAStoreFault(t *testing.T) {
	t.Parallel()

	env := setupDelegationOverAFaultingWorkerStore(t)
	resp := renewRequest(t, env, env.workerAuthToken, map[string]any{
		"token_id":          "t-1",
		"issued_for_tab_id": env.tabID,
	})
	assertInternalErrorWithoutCause(t, resp)
}

func TestWorkerDelegation_Mint_GetMethodRejected(t *testing.T) {
	t.Parallel()

	env := setupDelegation(t)
	req, _ := http.NewRequest(http.MethodGet, env.server.URL+"/worker/delegation-tokens/mint", nil)
	req.Header.Set("Authorization", "Bearer "+env.workerAuthToken)
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	assert.Equal(t, http.StatusMethodNotAllowed, resp.StatusCode)
}

func TestWorkerDelegation_Mint_RejectsMalformedJSON(t *testing.T) {
	t.Parallel()

	env := setupDelegation(t)
	req, _ := http.NewRequest(http.MethodPost, env.server.URL+"/worker/delegation-tokens/mint",
		strings.NewReader("{not json"))
	req.Header.Set("Authorization", "Bearer "+env.workerAuthToken)
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	assert.Equal(t, http.StatusBadRequest, resp.StatusCode)
}

// A blank user_id must never reach the mint's identity comparison.
//
// handleMint compares `uid.Matches(worker.RegisteredBy)` to refuse minting a
// bearer for a caller who does not own the host worker. That comparison is only
// safe because the id is minted first: a blank one is refused at the boundary,
// so a blank-registrant worker row can never be "owned" by a blank caller. This
// pins the boundary -- the layer the comparison's fail-closed behaviour is
// defence in depth behind.
func TestWorkerDelegation_Mint_RejectsBlankUserID(t *testing.T) {
	t.Parallel()

	env := setupDelegation(t)
	resp := mintRequest(t, env, env.workerAuthToken, map[string]any{
		"user_id":           "",
		"issued_for_tab_id": env.tabID,
	})
	defer func() { _ = resp.Body.Close() }()

	assert.GreaterOrEqual(t, resp.StatusCode, http.StatusBadRequest,
		"a blank user_id must be refused before any identity comparison runs")
	assert.Less(t, resp.StatusCode, http.StatusInternalServerError,
		"and refused as a client error, not surfaced as a server fault")
}

// A tab row owned by a DIFFERENT user must not authorize a mint.
//
// layout_tabs is keyed by (user_id, tab_id) precisely because tab ids
// are not unique across users. The mint's ownership lookup binds the caller's
// user_id, so a foreign row cannot come back at all; waitForTabOwnership also
// compares the returned row's owner, so the refusal survives even if that
// predicate is ever loosened. This test pins the outcome, not which of the two
// produced it.
func TestWorkerDelegation_Mint_RejectsForeignOwnerTabRow(t *testing.T) {
	t.Parallel()

	env := setupDelegation(t)
	ctx := context.Background()

	other, err := env.store.Users().GetByUsername(ctx, "admin")
	require.NoError(t, err)
	otherID := id.Generate()
	require.NoError(t, env.store.Users().Create(ctx, store.CreateUserParams{
		ID:           otherID,
		Username:     "intruder",
		PasswordHash: "hash",
		DisplayName:  "Intruder",
		Email:        "intruder@example.com",
	}))
	require.NotEqual(t, other.ID, otherID)

	// Only the intruder holds this tab id, and it is pinned to the calling
	// worker -- everything the pre-fix predicate checked. It sits in the
	// intruder's own workspace, because the composite workspace key refuses a
	// row whose user does not own its workspace.
	_, foreignTabID := seedHostedTab(t, env.store, otherID, env.workerID)

	resp := mintRequest(t, env, env.workerAuthToken, map[string]any{
		"user_id":           env.userID,
		"issued_for_tab_id": foreignTabID,
	})
	defer func() { _ = resp.Body.Close() }()

	assert.Equal(t, http.StatusForbidden, resp.StatusCode,
		"a tab row owned by another user must not authorize this caller's mint")

	// Control: the caller's own tab still mints, so the refusal above is the
	// owner mismatch and not a broken fixture.
	ok := mintRequest(t, env, env.workerAuthToken, map[string]any{
		"user_id":           env.userID,
		"issued_for_tab_id": env.tabID,
	})
	defer func() { _ = ok.Body.Close() }()
	assert.Equal(t, http.StatusOK, ok.StatusCode)
}

// A store fault while resolving the worker's bearer is the hub's failure, not
// the worker's: it must answer 500, never 401, which the worker would read as a
// revoked auth token.
func TestWorkerDelegation_Mint_AnswersInternalOnAStoreFault(t *testing.T) {
	t.Parallel()

	env := setupDelegationOverAFaultingWorkerStore(t)
	resp := mintRequest(t, env, env.workerAuthToken, map[string]any{
		"user_id":           env.userID,
		"issued_for_tab_id": env.tabID,
	})
	assertInternalErrorWithoutCause(t, resp)
}

// Revoke resolves the worker the same way, so a store fault there is the
// hub's failure too.
func TestWorkerDelegation_Revoke_AnswersInternalOnAStoreFault(t *testing.T) {
	t.Parallel()

	env := setupDelegationOverAFaultingWorkerStore(t)
	resp := revokeRequest(t, env, env.workerAuthToken, map[string]any{"token_id": "t-1"})
	assertInternalErrorWithoutCause(t, resp)
}

// setupDelegationOverAFaultingWorkerStore serves the delegation routes over a
// store whose every auth-token lookup fails with a store fault.
func setupDelegationOverAFaultingWorkerStore(t *testing.T) *delegationEnv {
	t.Helper()
	env := setupDelegation(t)
	serveDelegationRoutesOver(t, env, workerFaultStore{Store: env.store})
	return env
}

// serveDelegationRoutesOver points env.server at a new delegation handler over
// st, so a test can fail one store call and read the answer of a route. The
// handler keeps the propagation window of env and records its lifecycle
// effects in env.closer, as the handler of setupDelegation does.
func serveDelegationRoutesOver(t *testing.T, env *delegationEnv, st store.Store) {
	t.Helper()
	h := service.NewWorkerDelegationHandler(st, env.validator, auth.NewCredentialLifecycleEffects(env.cache, env.closer, env.closer))
	h.TabPropagationTimeout = env.handler.TabPropagationTimeout
	h.TabPropagationStep = env.handler.TabPropagationStep
	mux := http.NewServeMux()
	h.RegisterRoutes(mux)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	env.server = srv
}

// assertInternalErrorWithoutCause asserts a 500 whose body does not repeat the
// store's error text, which belongs in the hub's log and not on the wire.
func assertInternalErrorWithoutCause(t *testing.T, resp *http.Response) {
	t.Helper()
	defer func() { _ = resp.Body.Close() }()
	assert.Equal(t, http.StatusInternalServerError, resp.StatusCode)
	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	assert.NotContains(t, string(body), "database is locked", "the store's error text must not reach the worker")
}

// Deregistering a worker soft-deletes it immediately, so a deregistered worker
// cannot mint or revoke delegation tokens during any grace window.
func TestWorkerDelegation_RejectsDeregisteredWorkerImmediately(t *testing.T) {
	t.Parallel()

	env := setupDelegation(t)
	mintedResp := mintRequest(t, env, env.workerAuthToken, map[string]any{
		"user_id":           env.userID,
		"issued_for_tab_id": env.tabID,
	})
	require.Equal(t, http.StatusOK, mintedResp.StatusCode)
	var minted struct {
		TokenID string `json:"token_id"`
	}
	require.NoError(t, json.NewDecoder(mintedResp.Body).Decode(&minted))
	require.NoError(t, mintedResp.Body.Close())
	require.NotEmpty(t, minted.TokenID)

	n, err := env.store.Workers().ForceDeregister(context.Background(), env.workerID)
	require.NoError(t, err)
	require.EqualValues(t, 1, n)

	resp := mintRequest(t, env, env.workerAuthToken, map[string]any{
		"user_id":           env.userID,
		"issued_for_tab_id": env.tabID,
	})
	defer func() { _ = resp.Body.Close() }()
	assert.Equal(t, http.StatusUnauthorized, resp.StatusCode)

	revResp := revokeRequest(t, env, env.workerAuthToken, map[string]any{
		"token_id": minted.TokenID,
	})
	defer func() { _ = revResp.Body.Close() }()
	assert.Equal(t, http.StatusUnauthorized, revResp.StatusCode)
}
