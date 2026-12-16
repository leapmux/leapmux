package service

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/hub/auth"
	"github.com/leapmux/leapmux/internal/hub/config"
	huboauth "github.com/leapmux/leapmux/internal/hub/oauth"
	"github.com/leapmux/leapmux/internal/hub/settings"
	"github.com/leapmux/leapmux/internal/hub/store"
	hubtestutil "github.com/leapmux/leapmux/internal/hub/testutil"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/internal/util/userid"
)

func TestSanitizeRedirectURI(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		uri  string
		want string
	}{
		{"empty", "", ""},
		{"root", "/", "/"},
		{"relative path", "/workspace/123", "/workspace/123"},
		{"deep path", "/a/b/c?q=1", "/a/b/c?q=1"},
		{"absolute URL rejected", "https://evil.com", ""},
		{"http URL rejected", "http://evil.com", ""},
		{"protocol-relative rejected", "//evil.com", ""},
		{"protocol-relative with path rejected", "//evil.com/callback", ""},
		{"bare domain rejected", "evil.com", ""},
		{"javascript scheme rejected", "javascript:alert(1)", ""},
		{"data scheme rejected", "data:text/html,<h1>hi</h1>", ""},
		{"backslash rejected", "\\evil.com", ""},
		// A WHATWG parser reads a backslash as a slash for a special
		// scheme, so "/\host" leaves the origin although Go's own URL
		// parser calls it a path. This is why the guard reads raw bytes
		// instead of parsing and comparing origins.
		{"backslash twin rejected", "/\\evil.com", ""},
		{"backslash twin with path rejected", "/\\evil.com/callback", ""},
		// url.Parse refuses a control byte, so http.Redirect skips its
		// cleaning branch and writes the value verbatim; the browser then
		// strips the tab and reads "//evil.com".
		{"tab-injected authority rejected", "/\t/evil.com", ""},
		{"tab before a backslash twin rejected", "/\t\\evil.com", ""},
		{"carriage return rejected", "/\r/evil.com", ""},
		{"line feed rejected", "/\n/evil.com", ""},
		{"delete byte rejected", "/\x7f/evil.com", ""},
		{"null byte rejected", "/\x00/evil.com", ""},
		// The browser does NOT decode percent-encodings before it picks the
		// authority, so these stay ordinary same-origin paths.
		{"percent-encoded tab kept", "/%09/evil.com", "/%09/evil.com"},
		{"percent-encoded backslash kept", "/%5Cevil.com", "/%5Cevil.com"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, sanitizeRedirectURI(tt.uri))
		})
	}
}

// The OAuth callback logs an already-linked user in through its own
// CreateSession call, which no RPC reaches: the exported route needs a real
// token exchange with an identity provider. Calling the login step directly is
// what keeps that fifth mint path from being the one left on the built-in
// default while every other path follows the operator's setting.

// TestProviderCacheHoldsOneEntryPerProvider pins the cache's size, not only
// its hits.
//
// The key carries the redirect URL as well as the provider id, because a
// built Provider includes both and the redirect URL derives from public_url
// and secure_cookies -- settings an administrator changes live. Nothing
// evicted, so every such edit left the previous instance (with its own OIDC
// client and discovery state) reachable by no lookup and alive for the life
// of the process. Only the CURRENT redirect URL matches a later lookup.
func TestProviderCacheHoldsOneEntryPerProvider(t *testing.T) {
	t.Parallel()

	h := newProviderCacheTestHandler()
	stub := huboauth.NewGitHubProvider("id", "secret", "http://localhost/cb", nil)
	row := &store.OAuthProvider{ID: "gh", ProviderType: huboauth.ProviderTypeGitHub, ClientID: "id", ClientSecret: []byte("secret")}

	for _, redirect := range []string{
		"http://localhost:4327/auth/idp/gh/callback",
		"https://hub.example.com/auth/idp/gh/callback",
		"https://hub2.example.com/auth/idp/gh/callback",
	} {
		tok := h.beginProviderLoad("gh")
		fp := providerFingerprint(row, redirect)
		h.providersMu.Lock()
		h.cacheProvider("gh", cachedProvider{fingerprint: fp, provider: stub, loadSeq: tok.seq}, tok.gen)
		h.providersMu.Unlock()
		require.Len(t, h.providers, 1, "an edit to public_url must replace the entry, not add one")
		got, ok := h.cachedProvider("gh", fp)
		assert.True(t, ok, "the current redirect URL is the one that stays reachable")
		assert.Same(t, stub, got)
	}

	// A DIFFERENT provider keeps its own entry: the eviction is per
	// provider id, not a one-entry cache.
	otherTok := h.beginProviderLoad("okta")
	otherFP := providerFingerprint(&store.OAuthProvider{ID: "okta"}, "https://hub2.example.com/auth/idp/okta/callback")
	h.providersMu.Lock()
	h.cacheProvider("okta", cachedProvider{fingerprint: otherFP, provider: stub, loadSeq: otherTok.seq}, otherTok.gen)
	h.providersMu.Unlock()
	assert.Len(t, h.providers, 2)
}

// newProviderCacheTestHandler builds the cache halves of an IdPHandler,
// which is all the cache tests below touch.
func newProviderCacheTestHandler() *IdPHandler {
	return &IdPHandler{
		sessionHasher:  hubtestutil.TestSecretHasher(),
		states:         NewMemoryOAuthStateStore(),
		pendingSignups: NewPendingOAuthSignupStore(),

		providers:   make(map[string]cachedProvider),
		providerGen: make(map[string]uint64),
	}
}

// TestCacheProviderRefusesAProviderInvalidatedMidBuild pins the leak an
// administrator's REMOVE opened.
//
// RemoveOAuthProvider deletes the row and then calls InvalidateProvider,
// which evicts nothing while a build is still in flight -- a cold OIDC
// build is an outbound discovery and JWKS round trip. The build then
// finished and inserted an entry holding the keystore-decrypted client
// secret. Every later loadEnabledProvider answers 404 on the missing row, so
// dropProviderLocked never runs for that id again and re-adding the
// provider mints a fresh one: the entry stayed for the life of the process.
//
// Disablement needs the same protection. loadEnabledProvider returns
// 403 before rebuilding a disabled provider, so later requests cannot
// evict an entry inserted after invalidation.
func TestCacheProviderRefusesAProviderInvalidatedMidBuild(t *testing.T) {
	t.Parallel()

	stub := huboauth.NewGitHubProvider("id", "secret", "http://localhost/cb", nil)
	fp := providerFingerprint(&store.OAuthProvider{ID: "gh"}, "https://hub.example.com/auth/idp/gh/callback")

	t.Run("an invalidation during the build refuses the insert", func(t *testing.T) {
		h := newProviderCacheTestHandler()

		// The build snapshots the count, then the administrator removes the
		// provider, then the build completes.
		tok := h.beginProviderLoad("gh")
		h.InvalidateProvider("gh")

		h.providersMu.Lock()
		h.cacheProvider("gh", cachedProvider{fingerprint: fp, provider: stub, loadSeq: tok.seq}, tok.gen)
		h.providersMu.Unlock()

		assert.Empty(t, h.providers, "a build that lost its provider must not re-populate the cache")
	})

	t.Run("a build that nothing invalidated still caches", func(t *testing.T) {
		h := newProviderCacheTestHandler()

		tok := h.beginProviderLoad("gh")
		h.providersMu.Lock()
		h.cacheProvider("gh", cachedProvider{fingerprint: fp, provider: stub, loadSeq: tok.seq}, tok.gen)
		h.providersMu.Unlock()

		assert.Len(t, h.providers, 1)
	})

	t.Run("another provider's invalidation does not refuse this insert", func(t *testing.T) {
		// The count is per id, so an unrelated administrator action must
		// not discard a good build.
		h := newProviderCacheTestHandler()

		tok := h.beginProviderLoad("gh")
		h.InvalidateProvider("okta")

		h.providersMu.Lock()
		h.cacheProvider("gh", cachedProvider{fingerprint: fp, provider: stub, loadSeq: tok.seq}, tok.gen)
		h.providersMu.Unlock()

		assert.Len(t, h.providers, 1)
	})

	t.Run("a rebuild after the invalidation caches again", func(t *testing.T) {
		// The refusal must not block the id permanently. An administrator who
		// re-enables a provider gets a working cache on the next build.
		h := newProviderCacheTestHandler()

		h.InvalidateProvider("gh")
		tok := h.beginProviderLoad("gh")
		h.providersMu.Lock()
		h.cacheProvider("gh", cachedProvider{fingerprint: fp, provider: stub, loadSeq: tok.seq}, tok.gen)
		h.providersMu.Unlock()

		assert.Len(t, h.providers, 1)
	})
}

// TestBuildProviderDoesNotCacheADeletedProvider drives the same property
// through the whole build path -- the flight, the lock, the insert -- rather
// than through cacheProvider alone.
//
// The caller reads the invalidation count, then the row, and only then
// builds. An administrator who removes the provider anywhere after that
// count is read must not leave the built client, and its keystore-decrypted
// secret, in the cache.
func TestBuildProviderDoesNotCacheADeletedProvider(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	st := hubtestutil.OpenTestStore(t)
	set := settings.NewManager(st, settings.CoreDescriptors())
	require.NoError(t, set.Load(ctx))

	require.NoError(t, st.OAuthProviders().Create(ctx, store.CreateOAuthProviderParams{
		ID: "gh", ProviderType: huboauth.ProviderTypeGitHub, Name: "GitHub",
		ClientID: "cid", ClientSecret: []byte("client-secret"), Enabled: true,
	}))
	h := NewIdPHandler(IdPHandlerDeps{
		SessionHasher: hubtestutil.TestSecretHasher(),
		Store:         st,
		Config:        &config.Config{},
		Settings:      set,
		Lifecycle:     auth.NewCredentialLifecycleEffects(nil, nil, nil),
	})

	// A build that races nothing caches, so the assertion below fails for
	// the reason it states rather than because nothing ever caches.
	tok := h.beginProviderLoad("gh")
	row, err := st.OAuthProviders().GetByID(ctx, "gh")
	require.NoError(t, err)
	built, err := h.buildProvider(ctx, row, tok)
	require.NoError(t, err)
	require.NotNil(t, built)
	require.Len(t, h.providers, 1)

	// Now the raced remove. The caller reads the count and the row, the
	// administrator deletes the provider and invalidates the cache, and the
	// caller's build completes afterwards.
	tok = h.beginProviderLoad("gh")
	row, err = st.OAuthProviders().GetByID(ctx, "gh")
	require.NoError(t, err)

	require.NoError(t, st.OAuthProviders().Delete(ctx, "gh"))
	h.InvalidateProvider("gh")
	require.Empty(t, h.providers)

	built, err = h.buildProvider(ctx, row, tok)
	require.NoError(t, err, "the caller still receives a client; only the cache refuses")
	require.NotNil(t, built)
	assert.Empty(t, h.providers, "a deleted provider's decrypted client secret must not be retained")
}

func TestLoginOAuthUser_UsesConfiguredSessionDuration(t *testing.T) {
	t.Parallel()

	const configured = 90 * time.Minute
	st := hubtestutil.OpenTestStore(t)
	userID := id.Generate()
	require.NoError(t, st.Users().Create(context.Background(), store.CreateUserParams{
		ID:           userID,
		Username:     "oauthuser",
		PasswordHash: "hash",
		DisplayName:  "OAuth User",
		Email:        "oauth@example.com",
	}))

	const providerID = "duration-provider"
	const providerSubject = "duration-subject"
	require.NoError(t, st.OAuthProviders().Create(context.Background(), store.CreateOAuthProviderParams{
		ID: providerID, ProviderType: huboauth.ProviderTypeGitHub, Name: "Duration Provider",
		ClientID: "client-id", ClientSecret: []byte("client-secret"), Enabled: true,
	}))
	require.NoError(t, st.OAuthUserLinks().Create(context.Background(), store.CreateOAuthUserLinkParams{
		UserID: userid.MustNew(userID), ProviderID: providerID, ProviderSubject: providerSubject,
	}))

	set := settings.NewManager(st, settings.CoreDescriptors())
	require.NoError(t, set.Load(context.Background()))
	require.NoError(t, settings.KeySessionDurationSeconds.Set(context.Background(), set, int64(configured/time.Second)))

	h := NewIdPHandler(IdPHandlerDeps{
		SessionHasher: hubtestutil.TestSecretHasher(),
		Store:         st,
		Config:        &config.Config{},
		Settings:      set,
		Lifecycle:     auth.NewCredentialLifecycleEffects(nil, nil, nil),
	})

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/auth/idp/test/callback", nil)
	before := time.Now()
	h.loginOAuthUser(rec, req, userID, providerID, providerSubject, "", "", OAuthStatePurposeLogin)

	require.Equal(t, http.StatusFound, rec.Code)
	parsed, err := http.ParseSetCookie(rec.Header().Get("Set-Cookie"))
	require.NoError(t, err, "the callback must set a session cookie")
	hubtestutil.AssertSessionLifetime(t, before, configured, parsed.Expires)

	sess, err := st.Sessions().GetByID(context.Background(), hubtestutil.SessionIDFromCookie(t, parsed.Value), time.Now().UTC())
	require.NoError(t, err)
	assert.WithinDuration(t, sess.ExpiresAt, parsed.Expires, time.Second,
		"the cookie and the row must carry the same deadline")
}

// TestInvalidateProviderDropsEveryEntry pins the eviction that a REMOVED or
// DISABLED provider needs.
//
// cacheProvider only sweeps when a caller rebuilds the same provider, and
// loadEnabledProvider refuses a deleted row with 404 and a disabled row with
// 403 BEFORE it would rebuild -- so nothing could ever reach those entries
// again, and each one holds the client secret the keystore decrypted, for
// the life of the process.
func TestInvalidateProviderDropsEveryEntry(t *testing.T) {
	t.Parallel()

	h := newProviderCacheTestHandler()
	stub := huboauth.NewGitHubProvider("id", "secret", "http://localhost/cb", nil)

	h.providers["gh"] = cachedProvider{provider: stub}
	h.providers["okta"] = cachedProvider{provider: stub}

	exp := time.Now().UTC().Add(10 * time.Minute)
	require.NoError(t, h.states.Create(CreateOAuthStateParams{
		State: "state-gh", ProviderID: "gh", Purpose: OAuthStatePurposeLogin, ExpiresAt: exp,
	}))
	require.NoError(t, h.states.Create(CreateOAuthStateParams{
		State: "state-okta", ProviderID: "okta", Purpose: OAuthStatePurposeLogin, ExpiresAt: exp,
	}))
	require.NoError(t, h.pendingSignups.Create(CreatePendingOAuthSignupParams{
		Token: "signup-gh", ProviderID: "gh", ProviderSubject: "sub-gh", ExpiresAt: exp,
	}))
	require.NoError(t, h.pendingSignups.Create(CreatePendingOAuthSignupParams{
		Token: "signup-okta", ProviderID: "okta", ProviderSubject: "sub-okta", ExpiresAt: exp,
	}))

	h.InvalidateProvider("gh")

	require.Len(t, h.providers, 1)
	_, ok := h.providers["okta"]
	assert.True(t, ok, "the eviction is per provider id, not a cache flush")

	_, ok = h.states.Get("state-gh")
	assert.False(t, ok, "invalidated provider states must be evicted")
	_, ok = h.states.Get("state-okta")
	assert.True(t, ok, "other provider states must remain readable")

	_, ok = h.pendingSignups.Get("signup-gh")
	assert.False(t, ok, "invalidated provider pending signups must be evicted")
	_, ok = h.pendingSignups.Get("signup-okta")
	assert.True(t, ok, "other provider pending signups must remain readable")

	// Idempotent: an id with no entries is the state a second delete finds.
	h.InvalidateProvider("gh")
	assert.Len(t, h.providers, 1)
}

func TestEvictProviderCachePreservesFlows(t *testing.T) {
	t.Parallel()

	h := newProviderCacheTestHandler()
	stub := huboauth.NewGitHubProvider("id", "secret", "http://localhost/cb", nil)
	h.providers["apple"] = cachedProvider{provider: stub}

	exp := time.Now().UTC().Add(10 * time.Minute)
	require.NoError(t, h.states.Create(CreateOAuthStateParams{
		State: "state-apple", ProviderID: "apple", Purpose: OAuthStatePurposeLogin, ExpiresAt: exp,
	}))
	require.NoError(t, h.pendingSignups.Create(CreatePendingOAuthSignupParams{
		Token: "signup-apple", ProviderID: "apple", ProviderSubject: "sub-apple", ExpiresAt: exp,
	}))

	beforeGen := h.beginProviderLoad("apple").gen
	h.EvictProviderCache("apple")

	assert.Empty(t, h.providers, "cached provider instances must be evicted")
	assert.Greater(t, h.beginProviderLoad("apple").gen, beforeGen, "generation must advance to block stale in-flight builds")
	_, ok := h.states.Get("state-apple")
	assert.True(t, ok, "in-flight login state must survive a secret rotation")
	_, ok = h.pendingSignups.Get("signup-apple")
	assert.True(t, ok, "pending signup must survive a secret rotation")
}

type stubFormPostProvider struct {
	huboauth.Provider
}

func (stubFormPostProvider) UsesFormPost() bool { return true }

func TestBeginOAuthFlowFormPostUsesSecureCookieForHTTPSPublicURL(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	st := hubtestutil.OpenTestStore(t)
	set := settings.NewManager(st, settings.CoreDescriptors())
	require.NoError(t, set.Load(ctx))
	require.NoError(t, set.SetValue(ctx, settings.KeyPublicURL, "https://hub.example.com"))

	h := NewIdPHandler(IdPHandlerDeps{
		SessionHasher: hubtestutil.TestSecretHasher(),
		Store:         st,
		Config:        &config.Config{},
		Settings:      set,
		Lifecycle:     auth.NewCredentialLifecycleEffects(nil, nil, nil),
	})

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "http://hub.internal/auth/idp/apple/login", nil)
	provider := stubFormPostProvider{Provider: huboauth.NewGitHubProvider("cid", "secret", "https://hub.example.com/auth/idp/apple/callback", nil)}
	h.beginOAuthFlow(rec, req, "apple", provider, OAuthStatePurposeLogin, "")

	require.Equal(t, http.StatusFound, rec.Code)
	cookies := rec.Result().Cookies()
	require.Len(t, cookies, 1)
	assert.Equal(t, http.SameSiteNoneMode, cookies[0].SameSite)
	assert.True(t, cookies[0].Secure)
	assert.True(t, strings.HasPrefix(cookies[0].Name, "__Host-"), "https public_url must emit __Host- SameSite=None; Secure cookie")
}

func TestBuildProviderFlightKeySeparatesGenerations(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	st := hubtestutil.OpenTestStore(t)
	set := settings.NewManager(st, settings.CoreDescriptors())
	require.NoError(t, set.Load(ctx))

	var calls atomic.Int32
	firstEntered := make(chan struct{})
	releaseFirst := make(chan struct{})

	mux := http.NewServeMux()
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	mux.HandleFunc("/.well-known/openid-configuration", func(w http.ResponseWriter, _ *http.Request) {
		n := calls.Add(1)
		if n == 1 {
			close(firstEntered)
			<-releaseFirst
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"issuer":%q,"authorization_endpoint":%q,"token_endpoint":%q,"jwks_uri":%q}`,
			srv.URL, srv.URL+"/auth", srv.URL+"/token", srv.URL+"/jwks")
	})

	require.NoError(t, st.OAuthProviders().Create(ctx, store.CreateOAuthProviderParams{
		ID: "apple", ProviderType: huboauth.ProviderTypeOIDC, Name: "Apple",
		IssuerURL: srv.URL, ClientID: "cid", ClientSecret: []byte("old-secret"), Enabled: true,
	}))
	h := NewIdPHandler(IdPHandlerDeps{
		SessionHasher: hubtestutil.TestSecretHasher(),
		Store:         st,
		Config:        &config.Config{},
		Settings:      set,
		Lifecycle:     auth.NewCredentialLifecycleEffects(nil, nil, nil),
	})

	tok1 := h.beginProviderLoad("apple")
	row1, err := st.OAuthProviders().GetByID(ctx, "apple")
	require.NoError(t, err)

	firstDone := make(chan error, 1)
	go func() {
		_, buildErr := h.buildProvider(ctx, row1, tok1)
		firstDone <- buildErr
	}()
	<-firstEntered

	// Rotate the secret and evict while generation 1 is still in flight.
	require.NoError(t, st.OAuthProviders().UpdateClientSecret(ctx, store.UpdateOAuthProviderClientSecretParams{
		ID:           "apple",
		ClientSecret: []byte("new-secret"),
	}))
	h.EvictProviderCache("apple")

	tok2 := h.beginProviderLoad("apple")
	row2, err := st.OAuthProviders().GetByID(ctx, "apple")
	require.NoError(t, err)

	// Generation 2 must NOT coalesce onto generation 1's blocked singleflight call.
	built2, err := h.buildProvider(ctx, row2, tok2)
	require.NoError(t, err)
	require.NotNil(t, built2)
	assert.Equal(t, int32(2), calls.Load(), "generation 2 must start its own flight rather than coalesce onto generation 1")

	close(releaseFirst)
	require.NoError(t, <-firstDone)

	// The cache must retain generation 2's provider, not generation 1's.
	h.providersMu.RLock()
	require.Len(t, h.providers, 1)
	assert.Same(t, built2, h.providers["apple"].provider)
	h.providersMu.RUnlock()
}

func TestBuildProviderDetectsCrossHubSecretRotationWithoutLocalEviction(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	st := hubtestutil.OpenTestStore(t)
	set := settings.NewManager(st, settings.CoreDescriptors())
	require.NoError(t, set.Load(ctx))

	var discoveryCalls atomic.Int32
	mux := http.NewServeMux()
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	mux.HandleFunc("/.well-known/openid-configuration", func(w http.ResponseWriter, _ *http.Request) {
		discoveryCalls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"issuer":%q,"authorization_endpoint":%q,"token_endpoint":%q,"jwks_uri":%q}`,
			srv.URL, srv.URL+"/auth", srv.URL+"/token", srv.URL+"/jwks")
	})

	require.NoError(t, st.OAuthProviders().Create(ctx, store.CreateOAuthProviderParams{
		ID:           "corp-oidc",
		ProviderType: huboauth.ProviderTypeOIDC,
		Name:         "Corp OIDC",
		IssuerURL:    srv.URL,
		ClientID:     "cid",
		ClientSecret: []byte("secret-v1"),
		Enabled:      true,
	}))

	h := NewIdPHandler(IdPHandlerDeps{
		SessionHasher: hubtestutil.TestSecretHasher(),
		Store:         st,
		Config:        &config.Config{},
		Settings:      set,
		Lifecycle:     auth.NewCredentialLifecycleEffects(nil, nil, nil),
	})

	tok1 := h.beginProviderLoad("corp-oidc")
	row1, err := st.OAuthProviders().GetByID(ctx, "corp-oidc")
	require.NoError(t, err)
	p1, err := h.buildProvider(ctx, row1, tok1)
	require.NoError(t, err)
	assert.Equal(t, int32(1), discoveryCalls.Load())

	// Same secret hits cache without rebuilding.
	p1Again, err := h.buildProvider(ctx, row1, h.beginProviderLoad("corp-oidc"))
	require.NoError(t, err)
	assert.Same(t, p1, p1Again)
	assert.Equal(t, int32(1), discoveryCalls.Load())

	// Simulate a peer Hub rotating client_secret in SQL without calling
	// h.EvictProviderCache on this Hub.
	require.NoError(t, st.OAuthProviders().UpdateClientSecret(ctx, store.UpdateOAuthProviderClientSecretParams{
		ID:           "corp-oidc",
		ClientSecret: []byte("secret-v2"),
	}))

	tok2 := h.beginProviderLoad("corp-oidc")
	row2, err := st.OAuthProviders().GetByID(ctx, "corp-oidc")
	require.NoError(t, err)
	p2, err := h.buildProvider(ctx, row2, tok2)
	require.NoError(t, err)
	assert.NotSame(t, p1, p2, "a rotated client_secret must miss the old cache key and rebuild")
	assert.Equal(t, int32(2), discoveryCalls.Load())

	// Old entry must have been evicted so only the rotated entry stays resident.
	h.providersMu.RLock()
	require.Len(t, h.providers, 1)
	assert.Same(t, p2, h.providers["corp-oidc"].provider)
	h.providersMu.RUnlock()
}

func TestBuildProviderPeerRotationRaceDoesNotEvictNewerProvider(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	st := hubtestutil.OpenTestStore(t)
	set := settings.NewManager(st, settings.CoreDescriptors())
	require.NoError(t, set.Load(ctx))

	var calls atomic.Int32
	v1Entered := make(chan struct{})
	releaseV1 := make(chan struct{})

	mux := http.NewServeMux()
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	mux.HandleFunc("/.well-known/openid-configuration", func(w http.ResponseWriter, _ *http.Request) {
		n := calls.Add(1)
		if n == 1 {
			close(v1Entered)
			<-releaseV1
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"issuer":%q,"authorization_endpoint":%q,"token_endpoint":%q,"jwks_uri":%q}`,
			srv.URL, srv.URL+"/auth", srv.URL+"/token", srv.URL+"/jwks")
	})

	require.NoError(t, st.OAuthProviders().Create(ctx, store.CreateOAuthProviderParams{
		ID:           "peer-oidc",
		ProviderType: huboauth.ProviderTypeOIDC,
		Name:         "Peer OIDC",
		IssuerURL:    srv.URL,
		ClientID:     "cid",
		ClientSecret: []byte("secret-v1"),
		Scopes:       "openid profile",
		Enabled:      true,
	}))

	h := NewIdPHandler(IdPHandlerDeps{
		SessionHasher: hubtestutil.TestSecretHasher(),
		Store:         st,
		Config:        &config.Config{},
		Settings:      set,
		Lifecycle:     auth.NewCredentialLifecycleEffects(nil, nil, nil),
	})

	// Request 1 starts BEFORE peer Hub rotates secret (no local EvictProviderCache).
	tok1 := h.beginProviderLoad("peer-oidc")
	row1, err := st.OAuthProviders().GetByID(ctx, "peer-oidc")
	require.NoError(t, err)

	v1Done := make(chan error, 1)
	go func() {
		_, buildErr := h.buildProvider(ctx, row1, tok1)
		v1Done <- buildErr
	}()
	<-v1Entered

	// Peer Hub rotates client_secret in SQL without calling EvictProviderCache here.
	require.NoError(t, st.OAuthProviders().UpdateClientSecret(ctx, store.UpdateOAuthProviderClientSecretParams{
		ID:           "peer-oidc",
		ClientSecret: []byte("secret-v2"),
	}))

	// Request 2 reads secret-v2 and finishes discovery FIRST.
	tok2 := h.beginProviderLoad("peer-oidc")
	row2, err := st.OAuthProviders().GetByID(ctx, "peer-oidc")
	require.NoError(t, err)
	p2, err := h.buildProvider(ctx, row2, tok2)
	require.NoError(t, err)
	require.NotNil(t, p2)

	// Request 1 (stale secret-v1) finishes SECOND; it must NOT evict p2 or
	// re-cache secret-v1.
	close(releaseV1)
	require.NoError(t, <-v1Done)

	// A follow-up request with row2 must hit cache (returning p2 with no 3rd discovery).
	p2Again, err := h.buildProvider(ctx, row2, h.beginProviderLoad("peer-oidc"))
	require.NoError(t, err)
	assert.Same(t, p2, p2Again, "stale secret-v1 build must not evict newer secret-v2 provider")
	assert.Equal(t, int32(2), calls.Load(), "cache must still hold secret-v2 without triggering a third discovery")

	// Non-secret config change (Scopes) must also miss cache and rebuild.
	row3 := *row2
	row3.Scopes = "openid profile email"
	p3, err := h.buildProvider(ctx, &row3, h.beginProviderLoad("peer-oidc"))
	require.NoError(t, err)
	assert.NotSame(t, p2, p3, "changing provider scopes must miss cache and rebuild")
	assert.Equal(t, int32(3), calls.Load())
}

func TestProviderFingerprintCoversAllInputs(t *testing.T) {
	t.Parallel()

	base := store.OAuthProvider{
		ID:           "idp",
		ProviderType: huboauth.ProviderTypeOIDC,
		IssuerURL:    "https://issuer.example.com",
		ClientID:     "client-a",
		ClientSecret: []byte("secret-a"),
		Scopes:       "openid profile",
		ResponseMode: huboauth.ResponseModeQuery,
	}
	baseFP := providerFingerprint(&base, "https://hub.example.com/auth/idp/idp/callback")

	// Scope whitespace normalization keeps identical fingerprints.
	ws := base
	ws.Scopes = "  openid   profile\t"
	assert.Equal(t, baseFP, providerFingerprint(&ws, "https://hub.example.com/auth/idp/idp/callback"))

	// Every one of the 7 newProvider inputs must change the fingerprint.
	variants := []struct {
		name     string
		mutate   func(*store.OAuthProvider)
		redirect string
	}{
		{"provider_type", func(p *store.OAuthProvider) { p.ProviderType = huboauth.ProviderTypeGitHub }, ""},
		{"issuer_url", func(p *store.OAuthProvider) { p.IssuerURL = "https://other.example.com" }, ""},
		{"client_id", func(p *store.OAuthProvider) { p.ClientID = "client-b" }, ""},
		{"client_secret", func(p *store.OAuthProvider) { p.ClientSecret = []byte("secret-b") }, ""},
		{"redirect_url", nil, "https://hub2.example.com/auth/idp/idp/callback"},
		{"scopes", func(p *store.OAuthProvider) { p.Scopes = "openid email" }, ""},
		{"response_mode", func(p *store.OAuthProvider) { p.ResponseMode = huboauth.ResponseModeFormPost }, ""},
	}
	for _, tc := range variants {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			mod := base
			if tc.mutate != nil {
				tc.mutate(&mod)
			}
			redir := tc.redirect
			if redir == "" {
				redir = "https://hub.example.com/auth/idp/idp/callback"
			}
			assert.NotEqual(t, baseFP, providerFingerprint(&mod, redir), "%s change must change fingerprint", tc.name)
		})
	}

	// Length-prefixed framing prevents boundary collisions between adjacent fields.
	a := store.OAuthProvider{IssuerURL: "ab", ClientID: "c"}
	b := store.OAuthProvider{IssuerURL: "a", ClientID: "bc"}
	assert.NotEqual(t, providerFingerprint(&a, "https://cb"), providerFingerprint(&b, "https://cb"))
}
