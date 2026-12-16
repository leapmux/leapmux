package auth

import (
	"context"
	"testing"
	"time"

	"github.com/leapmux/leapmux/internal/hub/store"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type recordingCredentialCloser struct {
	sessions            []string
	bearers             []BearerRef
	narrowedBearers     []bearerNarrowCall
	users               []userRevocationCall
	rescheduledBearers  []bearerRescheduleCall
	rescheduledSessions []sessionRescheduleCall
	restampedSessions   []sessionRestampCall
}

type bearerNarrowCall struct {
	ref              BearerRef
	policyGeneration int64
}

type userRevocationCall struct {
	userID     string
	generation int64
}

type bearerRescheduleCall struct {
	key       BearerRef
	newExpiry CredentialDeadline
}

type sessionRescheduleCall struct {
	sessionID string
	newExpiry CredentialDeadline
}

type sessionRestampCall struct {
	sessionID  string
	generation int64
}

func (c *recordingCredentialCloser) CloseChannelsBySession(sessionID string) int {
	c.sessions = append(c.sessions, sessionID)
	return 1
}

func (c *recordingCredentialCloser) CloseChannelsByBearer(ref BearerRef) int {
	c.bearers = append(c.bearers, ref)
	return 1
}

func (c *recordingCredentialCloser) CloseChannelsByBearerPolicyGeneration(ref BearerRef, policyGen int64) int {
	c.narrowedBearers = append(c.narrowedBearers, bearerNarrowCall{ref: ref, policyGeneration: policyGen})
	return 1
}

func (c *recordingCredentialCloser) CloseChannelsByUserRevocation(userID string, generation int64) int {
	c.users = append(c.users, userRevocationCall{userID: userID, generation: generation})
	return 1
}

func (c *recordingCredentialCloser) RestampSessionGeneration(sessionID string, generation int64) {
	c.restampedSessions = append(c.restampedSessions, sessionRestampCall{sessionID: sessionID, generation: generation})
}

// recordingCredentialCloser also stands in as the ChannelExpiryRescheduler so
// one fake records both the teardown and the expiry-extension effects.
func (c *recordingCredentialCloser) RescheduleExpiryByBearer(ref BearerRef, newExpiry CredentialDeadline) {
	c.rescheduledBearers = append(c.rescheduledBearers, bearerRescheduleCall{key: ref, newExpiry: newExpiry})
}

func (c *recordingCredentialCloser) RescheduleExpiryBySession(sessionID string, newExpiry CredentialDeadline) {
	c.rescheduledSessions = append(c.rescheduledSessions, sessionRescheduleCall{sessionID: sessionID, newExpiry: newExpiry})
}

func TestCredentialLifecycleEffectsEventMatrix(t *testing.T) {
	registry := &AuthContextRegistry{state: &authState{}}
	closer := &recordingCredentialCloser{}
	effects := NewCredentialLifecycleEffects(registry, closer, closer)

	sessionCtx, sessionCancel := context.WithCancel(context.Background())
	_, outcome := registry.RegisterAuthenticatedLease(context.Background(), &UserInfo{
		ID: userid.MustNew("session-user"), Credential: SessionCredential("session-1"),
	}, sessionCancel)
	require.Equal(t, LeaseGranted, outcome)
	effects.SessionRevoked("session-1")
	assert.ErrorIs(t, sessionCtx.Err(), context.Canceled)
	assert.Equal(t, []string{"session-1"}, closer.sessions)

	bearerCtx, bearerCancel := context.WithCancel(context.Background())
	_, outcome = registry.RegisterAuthenticatedLease(context.Background(), &UserInfo{
		ID: userid.MustNew("bearer-user"), Credential: APICredential("api-1"),
	}, bearerCancel)
	require.Equal(t, LeaseGranted, outcome)
	effects.BearerRevoked(BearerKindAPI, "api-1")
	assert.ErrorIs(t, bearerCtx.Err(), context.Canceled)
	assert.Equal(t, []BearerRef{{kind: BearerKindAPI, tokenID: "api-1"}}, closer.bearers)

	rotationCtx, rotationCancel := context.WithCancel(context.Background())
	rotationExpiry := time.Now().Add(30 * time.Minute)
	rotationRelease, outcome := registry.RegisterAuthenticatedLease(context.Background(), &UserInfo{
		ID: userid.MustNew("rotation-user"), Credential: APICredential("api-rotation"),
	}, rotationCancel)
	require.Equal(t, LeaseGranted, outcome)
	t.Cleanup(rotationRelease)
	effects.BearerRotated(BearerKindAPI, "api-rotation", rotationExpiry, false)
	assert.NoError(t, rotationCtx.Err(), "rotation must preserve authenticated leases")
	assert.Len(t, closer.bearers, 1, "rotation must not close bearer channels")
	assert.Equal(t, []bearerRescheduleCall{{
		key: BearerRef{kind: BearerKindAPI, tokenID: "api-rotation"}, newExpiry: DeadlineAt(rotationExpiry),
	}}, closer.rescheduledBearers, "rotation must extend the bearer's channel expiry")

	policyCtx, policyCancel := context.WithCancel(context.Background())
	policyRelease, outcome := registry.RegisterAuthenticatedLease(context.Background(), &UserInfo{
		ID: userid.MustNew("policy-user"), Credential: APICredential("api-policy"),
	}, policyCancel)
	require.Equal(t, LeaseGranted, outcome)
	t.Cleanup(policyRelease)
	policyCacheKey := bearerCacheKey(BearerKindAPI, "api-policy", []byte("secret-hash"))
	policyCached := cachedSession{
		user:     &UserInfo{ID: userid.MustNew("policy-user"), Credential: APICredential("api-policy")},
		cachedAt: time.Now(),
		gen:      registry.state.revocationGen.Load(),
	}
	registry.state.bearers.Store(policyCacheKey, policyCached)
	registry.state.indexBearerCacheEntry(policyCacheKey, policyCached)
	effects.BearerPolicyInvalidated(BearerKindAPI, "api-policy")
	_, stillCached := registry.state.bearers.Load(policyCacheKey)
	assert.False(t, stillCached, "policy invalidation must evict cached bearer UserInfo")
	assert.NoError(t, policyCtx.Err(), "policy invalidation must preserve authenticated leases")
	assert.Len(t, closer.bearers, 1, "policy invalidation must not close bearer channels")
	assert.Len(t, closer.rescheduledBearers, 1, "policy invalidation must not reschedule bearer expiry")

	// Policy narrowing is policy-generation-selective: evicts pre-narrowing
	// cache/leases and spares post-narrowing holders at ClientPolicyGeneration >= eventGen.
	oldNarrowCtx, oldNarrowCancel := context.WithCancel(context.Background())
	_, outcome = registry.RegisterAuthenticatedLease(context.Background(), &UserInfo{
		ID: userid.MustNew("narrow-user"), Credential: APICredential("api-narrow"), ClientPolicyGeneration: 1,
	}, oldNarrowCancel)
	require.Equal(t, LeaseGranted, outcome)
	newNarrowCtx, newNarrowCancel := context.WithCancel(context.Background())
	newNarrowRel, outcome := registry.RegisterAuthenticatedLease(context.Background(), &UserInfo{
		ID: userid.MustNew("narrow-user"), Credential: APICredential("api-narrow"), ClientPolicyGeneration: 2,
	}, newNarrowCancel)
	require.Equal(t, LeaseGranted, outcome)
	t.Cleanup(newNarrowRel)
	oldNarrowKey := bearerCacheKey(BearerKindAPI, "api-narrow", []byte("old-secret"))
	oldNarrowCached := cachedSession{
		user:     &UserInfo{ID: userid.MustNew("narrow-user"), Credential: APICredential("api-narrow"), ClientPolicyGeneration: 1},
		cachedAt: time.Now(),
		gen:      registry.state.revocationGen.Load(),
	}
	registry.state.bearers.Store(oldNarrowKey, oldNarrowCached)
	registry.state.indexBearerCacheEntry(oldNarrowKey, oldNarrowCached)
	newNarrowKey := bearerCacheKey(BearerKindAPI, "api-narrow", []byte("new-secret"))
	newNarrowCached := cachedSession{
		user:     &UserInfo{ID: userid.MustNew("narrow-user"), Credential: APICredential("api-narrow"), ClientPolicyGeneration: 2},
		cachedAt: time.Now(),
		gen:      registry.state.revocationGen.Load(),
	}
	registry.state.bearers.Store(newNarrowKey, newNarrowCached)
	registry.state.indexBearerCacheEntry(newNarrowKey, newNarrowCached)

	effects.BearerPolicyNarrowed(BearerKindAPI, "api-narrow", 2)
	_, oldStillCached := registry.state.bearers.Load(oldNarrowKey)
	_, newStillCached := registry.state.bearers.Load(newNarrowKey)
	assert.False(t, oldStillCached, "pre-narrowing cache entry must be evicted")
	assert.True(t, newStillCached, "post-narrowing cache entry must survive")
	assert.ErrorIs(t, oldNarrowCtx.Err(), context.Canceled, "pre-narrowing lease must be canceled")
	assert.NoError(t, newNarrowCtx.Err(), "post-narrowing lease must survive")
	assert.Equal(t, []bearerNarrowCall{{ref: NewBearerRef(BearerKindAPI, "api-narrow"), policyGeneration: 2}}, closer.narrowedBearers)

	oldCtx, oldCancel := context.WithCancel(context.Background())
	_, outcome = registry.RegisterAuthenticatedLease(context.Background(), &UserInfo{
		ID: userid.MustNew("user"), Credential: SessionCredential("old"), UserAuthGeneration: 4,
	}, oldCancel)
	require.Equal(t, LeaseGranted, outcome)
	currentCtx, currentCancel := context.WithCancel(context.Background())
	currentRelease, outcome := registry.RegisterAuthenticatedLease(context.Background(), &UserInfo{
		ID: userid.MustNew("user"), Credential: SessionCredential("current"), UserAuthGeneration: 5,
	}, currentCancel)
	require.Equal(t, LeaseGranted, outcome)
	t.Cleanup(currentRelease)
	effects.UserRevoked("user", 5)
	assert.ErrorIs(t, oldCtx.Err(), context.Canceled)
	assert.NoError(t, currentCtx.Err(), "current-generation work must survive")
	assert.Equal(t, []userRevocationCall{{userID: "user", generation: 5}}, closer.users)
}

func TestCredentialLifecycleEffectsRejectsIncompleteEventKeys(t *testing.T) {
	closer := &recordingCredentialCloser{}
	effects := NewCredentialLifecycleEffects(nil, closer, closer)

	effects.SessionRevoked("")
	effects.BearerRevoked(0, "token")
	effects.BearerRevoked(BearerKindAPI, "")
	effects.BearerRotated(0, "token", time.Now().Add(time.Minute), false) // invalid kind: no effect
	effects.BearerRotatedCacheOnly(BearerKindAPI, "token")                // cache-only: never reschedules
	effects.BearerRotatedCacheOnly(0, "token")                            // invalid kind: no effect
	effects.BearerRotatedCacheOnly(BearerKindAPI, "")                     // empty token id: no effect
	effects.BearerPolicyInvalidated(BearerKindAPI, "token")               // cache-only: closes nothing
	effects.BearerPolicyInvalidated(0, "token")                           // invalid kind: no effect
	effects.BearerPolicyInvalidated(BearerKindAPI, "")                    // empty token id: no effect
	effects.BearerPolicyNarrowed(0, "token", 1)                           // invalid kind: no effect
	effects.BearerPolicyNarrowed(BearerKindAPI, "", 1)                    // empty token id: no effect
	effects.UserRevoked("", 1)
	// UserRevoked("user", 0) is intentionally NOT here: a non-positive generation
	// with a real userID is no longer an "incomplete key" -- it fails SAFE and
	// drops every current credential (see TestUserRevokedNonPositiveGenerationFailsSafe).
	effects.preserveSession("", 5)
	effects.preserveSession("session", 0)
	effects.UserInfoInvalidated("")
	// A blank userID must abort the WHOLE preserve-then-revoke sequence.
	// Aborting only the revoke half would leave the restamp ADVANCING the acting
	// session's generation with no revocation below it -- a revoke call whose
	// sole surviving effect is to extend credentials.
	effects.RevokeUserPreservingSession("", "acting", 5)

	assert.Empty(t, closer.sessions)
	assert.Empty(t, closer.bearers)
	assert.Empty(t, closer.narrowedBearers)
	assert.Empty(t, closer.users)
	assert.Empty(t, closer.rescheduledBearers, "zero/invalid rotations must not reschedule channels")
	assert.Empty(t, closer.restampedSessions, "invalid restamps must be ignored")
}

func TestPreserveSessionRestampsChannelGeneration(t *testing.T) {
	closer := &recordingCredentialCloser{}
	effects := NewCredentialLifecycleEffects(&AuthContextRegistry{state: &authState{}}, closer, closer)

	effects.preserveSession("session-1", 7)

	assert.Equal(t, []sessionRestampCall{{sessionID: "session-1", generation: 7}}, closer.restampedSessions)
}

// A password change keeps the acting session alive but bumps the user
// generation. RevokeUserPreservingSession must restamp the acting session's
// authenticated LEASES and its channels to the new generation before the
// user-wide revocation -- which cancels leases and closes channels below the new
// generation -- so it does not tear down the acting user's own live WebSocket
// connections. A lease belonging to a different session of the same user is
// still torn down.
func TestRevokeUserPreservingSessionSparesActingSession(t *testing.T) {
	registry := &AuthContextRegistry{state: &authState{}}
	closer := &recordingCredentialCloser{}
	effects := NewCredentialLifecycleEffects(registry, closer, closer)

	actingCtx, actingCancel := context.WithCancel(context.Background())
	actingRelease, outcome := registry.RegisterAuthenticatedLease(context.Background(), &UserInfo{
		ID: userid.MustNew("user"), Credential: SessionCredential("acting"), UserAuthGeneration: 4,
	}, actingCancel)
	require.Equal(t, LeaseGranted, outcome)
	t.Cleanup(actingRelease)

	otherCtx, otherCancel := context.WithCancel(context.Background())
	_, outcome = registry.RegisterAuthenticatedLease(context.Background(), &UserInfo{
		ID: userid.MustNew("user"), Credential: SessionCredential("other"), UserAuthGeneration: 4,
	}, otherCancel)
	require.Equal(t, LeaseGranted, outcome)

	// One atomic call restamps the acting session, then revokes user-wide.
	effects.RevokeUserPreservingSession("user", "acting", 5)

	assert.NoError(t, actingCtx.Err(), "the acting session's own lease must survive its own password change")
	assert.ErrorIs(t, otherCtx.Err(), context.Canceled, "a different session's lease must still be revoked")
	assert.Equal(t, []sessionRestampCall{{sessionID: "acting", generation: 5}}, closer.restampedSessions,
		"the acting session's channels must be restamped before the user-wide revocation")
	assert.Equal(t, []userRevocationCall{{userID: "user", generation: 5}}, closer.users,
		"the user-wide channel revocation must still run")
}

// A bearer refresh reschedules the lease's expiry and bumps its epoch, so a
// stale timer that already fired must not tear down the now-extended lease.
func TestRenewBearerLeasesSupersedesStaleExpiryTimer(t *testing.T) {
	registry := &AuthContextRegistry{state: &authState{}}
	ctx, cancel := context.WithCancel(context.Background())
	release, outcome := registry.RegisterAuthenticatedLease(context.Background(), &UserInfo{
		ID: userid.MustNew("u"), Credential: APICredential("api-1"), CredentialExpiresAt: DeadlineAt(time.Now().Add(time.Hour)),
	}, cancel)
	require.Equal(t, LeaseGranted, outcome)
	t.Cleanup(release)

	ref := NewBearerRef(BearerKindAPI, "api-1")
	registry.state.revocationMu.Lock()
	var id uint64
	for lid := range registry.state.leasesByBearer[ref] {
		id = lid
	}
	staleEpoch := registry.state.leases[id].expiryEpoch
	registry.state.revocationMu.Unlock()

	newExpiry := time.Now().Add(2 * time.Hour)
	registry.RenewBearerLeases(ref, DeadlineAt(newExpiry))

	registry.state.revocationMu.Lock()
	assert.Equal(t, DeadlineAt(newExpiry), registry.state.leases[id].user.CredentialExpiresAt, "reschedule must record the extended expiry")
	currentEpoch := registry.state.leases[id].expiryEpoch
	registry.state.revocationMu.Unlock()
	assert.Greater(t, currentEpoch, staleEpoch, "reschedule must bump the expiry epoch")

	// A stale-epoch timer firing must NOT cancel the extended lease.
	registry.state.expireLease(id, staleEpoch)
	assert.NoError(t, ctx.Err(), "stale-epoch expiry must not cancel a rescheduled lease")

	// The current-epoch timer still tears it down.
	registry.state.expireLease(id, currentEpoch)
	assert.ErrorIs(t, ctx.Err(), context.Canceled)
}

// A bearer rotation that extends to a zero (never-expires) deadline must clear
// the lease's teardown timer, matching rescheduleLeaseLocked and its channel-side
// twin RescheduleExpiryByBearer. The old newExpiry.IsZero() early-return left the
// finite connect-time timer armed, so the lease was torn down at the stale
// deadline while the channel side treated zero as never-expires -- the two sides
// disagreed on what a zero rotation deadline meant.
func TestRenewBearerLeasesZeroExpiryClearsDeadline(t *testing.T) {
	registry := &AuthContextRegistry{state: &authState{}}
	ctx, cancel := context.WithCancel(context.Background())
	// A finite deadline arms a teardown timer at registration.
	release, outcome := registry.RegisterAuthenticatedLease(context.Background(), &UserInfo{
		ID: userid.MustNew("u"), Credential: APICredential("api-1"), CredentialExpiresAt: DeadlineAt(time.Now().Add(time.Hour)),
	}, cancel)
	require.Equal(t, LeaseGranted, outcome)
	t.Cleanup(release)

	ref := NewBearerRef(BearerKindAPI, "api-1")
	registry.state.revocationMu.Lock()
	var id uint64
	for lid := range registry.state.leasesByBearer[ref] {
		id = lid
	}
	require.NotNil(t, registry.state.leases[id].timer, "a finite deadline must arm a teardown timer")
	registry.state.revocationMu.Unlock()

	// Rotate to a never-expires (zero) deadline.
	registry.RenewBearerLeases(ref, NeverExpires())

	registry.state.revocationMu.Lock()
	lease := registry.state.leases[id]
	zeroed := lease.user.CredentialExpiresAt.IsNever()
	timerNil := lease.timer == nil
	registry.state.revocationMu.Unlock()
	assert.True(t, zeroed, "a zero rotation deadline must clear the recorded lease expiry")
	assert.True(t, timerNil, "a zero rotation deadline must disarm the teardown timer (never-expires)")
	assert.NoError(t, ctx.Err(), "a never-expires lease must not be canceled")
}

// A user-info observer sees every invalidation of a real user, in order, after
// the cache eviction -- and with no auth-context registry too, because the
// observer follows a copy of the profile that lives outside that cache. A blank
// user reaches no observer.
func TestCredentialLifecycleEffectsUserInfoInvalidationTellsEachObserver(t *testing.T) {
	var first, second []string
	registry := &AuthContextRegistry{state: &authState{}}
	key := bearerCacheKey(BearerKindAPI, "token", []byte("secret"))
	cached := cachedSession{user: &UserInfo{ID: userid.MustNew("user"), Credential: APICredential("token")}}
	registry.state.bearers.Store(key, cached)
	registry.state.indexBearerCacheEntry(key, cached)
	effects := NewCredentialLifecycleEffects(registry, nil, nil,
		WithUserInfoObserver(func(userID string) {
			_, stillCached := registry.state.bearers.Load(key)
			assert.False(t, stillCached, "the observer runs after the eviction")
			first = append(first, userID)
		}),
		WithUserInfoObserver(nil),
		WithUserInfoObserver(func(userID string) { second = append(second, userID) }))

	effects.UserInfoInvalidated("user")
	effects.UserInfoInvalidated("")

	assert.Equal(t, []string{"user"}, first)
	assert.Equal(t, []string{"user"}, second, "every observer runs, and a nil one is skipped")

	withoutRegistry := NewCredentialLifecycleEffects(nil, nil, nil,
		WithUserInfoObserver(func(userID string) { first = append(first, userID) }))
	withoutRegistry.UserInfoInvalidated("other")
	assert.Equal(t, []string{"user", "other"}, first, "an observer runs without an auth-context registry")
}

func TestWithUserRevokedObserver(t *testing.T) {
	type call struct {
		observer   int
		userID     string
		generation int64
	}
	var calls []call
	effects := NewCredentialLifecycleEffects(nil, nil, nil,
		WithUserRevokedObserver(func(userID string, generation int64) {
			calls = append(calls, call{observer: 1, userID: userID, generation: generation})
		}),
		WithUserRevokedObserver(nil),
		WithUserRevokedObserver(func(userID string, generation int64) {
			calls = append(calls, call{observer: 2, userID: userID, generation: generation})
		}),
	)

	effects.UserRevoked("", 5)
	assert.Empty(t, calls, "blank userID must invoke no observers")

	effects.UserRevoked("u1", 7)
	assert.Equal(t, []call{
		{observer: 1, userID: "u1", generation: 7},
		{observer: 2, userID: "u1", generation: 7},
	}, calls)
}

func TestCredentialLifecycleEffectsUserInfoInvalidationDoesNotCloseChannels(t *testing.T) {
	registry := &AuthContextRegistry{state: &authState{}}
	closer := &recordingCredentialCloser{}
	effects := NewCredentialLifecycleEffects(registry, closer, closer)
	key := bearerCacheKey(BearerKindAPI, "token", []byte("secret"))
	cached := cachedSession{user: &UserInfo{ID: userid.MustNew("user"), Credential: APICredential("token")}}
	registry.state.bearers.Store(key, cached)
	registry.state.indexBearerCacheEntry(key, cached)

	effects.UserInfoInvalidated("user")

	_, exists := registry.state.bearers.Load(key)
	assert.False(t, exists)
	assert.Empty(t, closer.sessions)
	assert.Empty(t, closer.bearers)
	assert.Empty(t, closer.narrowedBearers)
	assert.Empty(t, closer.users)
}

// A session slide that lands after the request was validated but before the
// lease is indexed advances the cached session deadline in place (under
// revocationMu). A lease registering in that window must be armed at -- and its
// liveness checked against -- the slid deadline, not the stale connect-time one,
// mirroring the channel path's CurrentCredentialExpiry guard. Without it a
// still-valid session's WebSocket is rejected (near-expiry connect-time) or torn
// down early at the stale deadline the renew sweep could not reach.
func TestRegisterAuthenticatedLeaseAdoptsRacedSessionSlide(t *testing.T) {
	registry := &AuthContextRegistry{state: &authState{}}
	now := time.Now()
	// The session cache reflects a slide to now+1h...
	slid := DeadlineAt(now.Add(time.Hour))
	registry.state.sessions.Store("sess-1", cachedSession{
		user:     &UserInfo{ID: userid.MustNew("u"), Credential: SessionCredential("sess-1"), CredentialExpiresAt: slid},
		cachedAt: now,
	})

	// ...but the request captured a now-stale connect-time deadline in the past.
	ctx, cancel := context.WithCancel(context.Background())
	release, outcome := registry.RegisterAuthenticatedLease(context.Background(), &UserInfo{
		ID: userid.MustNew("u"), Credential: SessionCredential("sess-1"), CredentialExpiresAt: DeadlineAt(now.Add(-time.Second)),
	}, cancel)
	require.Equal(t, LeaseGranted, outcome, "a lease whose session was slid forward must not be rejected at the stale connect-time deadline")
	t.Cleanup(release)
	assert.NoError(t, ctx.Err(), "the lease must not be canceled")

	registry.state.revocationMu.Lock()
	var id uint64
	for lid := range registry.state.leasesBySession["sess-1"] {
		id = lid
	}
	got := registry.state.leases[id].user.CredentialExpiresAt
	registry.state.revocationMu.Unlock()
	assert.Equal(t, slid, got, "the lease must carry the slid deadline, not the connect-time one")
}

// The cache-MISS twin of the raced-slide test: when the session's cache row was
// evicted after a slide (e.g. by a concurrent user_info change), the lease guard
// must fall back to the AUTHORITATIVE DB expiry via CurrentCredentialExpiry rather
// than degrade to the stale connect-time deadline -- the WebSocket-side twin of
// the channel guard's DB fallback. Without it the still-valid socket is rejected
// (or torn down) at the connect-time deadline.
func TestRegisterAuthenticatedLeaseFallsBackToDBExpiryOnCacheMiss(t *testing.T) {
	registry := &AuthContextRegistry{state: &authState{}}
	now := time.Now()
	slid := now.Add(time.Hour)
	// No session cache row (evicted), but the DB reports the slid expiry.
	registry.sessionExpiry = func(_ context.Context, sessionID string) (time.Time, bool, error) {
		if sessionID == "sess-1" {
			return slid, true, nil
		}
		return time.Time{}, false, nil
	}

	ctx, cancel := context.WithCancel(context.Background())
	release, outcome := registry.RegisterAuthenticatedLease(context.Background(), &UserInfo{
		ID: userid.MustNew("u"), Credential: SessionCredential("sess-1"), CredentialExpiresAt: DeadlineAt(now.Add(-time.Second)),
	}, cancel)
	require.Equal(t, LeaseGranted, outcome, "a lease whose cache row was evicted after a slide must adopt the DB expiry, not be rejected at the stale connect-time deadline")
	t.Cleanup(release)
	assert.NoError(t, ctx.Err(), "the lease must not be canceled")

	registry.state.revocationMu.Lock()
	var id uint64
	for lid := range registry.state.leasesBySession["sess-1"] {
		id = lid
	}
	got := registry.state.leases[id].user.CredentialExpiresAt
	registry.state.revocationMu.Unlock()
	assert.Equal(t, DeadlineAt(slid), got, "the lease must carry the DB-fallback deadline, not the connect-time one")
}

// The bearer analogue: a rotation records an extended per-bearer deadline
// (RecordBearerExpiry) before a lease racing the rotation is indexed. That lease
// must be armed at the extended deadline via the recorded extension, not the
// stale connect-time value.
func TestRegisterAuthenticatedLeaseAdoptsRacedBearerRotation(t *testing.T) {
	registry := &AuthContextRegistry{state: &authState{}}
	now := time.Now()
	ref := NewBearerRef(BearerKindAPI, "api-1")
	extended := DeadlineAt(now.Add(time.Hour))
	registry.RecordBearerExpiry(ref, extended)

	ctx, cancel := context.WithCancel(context.Background())
	release, outcome := registry.RegisterAuthenticatedLease(context.Background(), &UserInfo{
		ID: userid.MustNew("u"), Credential: APICredential("api-1"), CredentialExpiresAt: DeadlineAt(now.Add(-time.Second)),
	}, cancel)
	require.Equal(t, LeaseGranted, outcome, "a lease whose bearer was rotated-and-extended must not be rejected at the stale deadline")
	t.Cleanup(release)
	assert.NoError(t, ctx.Err(), "the lease must not be canceled")

	registry.state.revocationMu.Lock()
	var id uint64
	for lid := range registry.state.leasesByBearer[ref] {
		id = lid
	}
	got := registry.state.leases[id].user.CredentialExpiresAt
	registry.state.revocationMu.Unlock()
	assert.Equal(t, extended, got, "the lease must carry the extended rotation deadline")
}

// A user_tokens revocation whose committed generation is unknown (non-positive)
// must fail SAFE -- drop every current credential -- rather than fail open and
// silently lose the revocation. UserRevoked previously returned early on
// generation <= 0, leaving the user's leases and channels alive.
func TestUserRevokedNonPositiveGenerationFailsSafe(t *testing.T) {
	registry := &AuthContextRegistry{state: &authState{}}
	closer := &recordingCredentialCloser{}
	effects := NewCredentialLifecycleEffects(registry, closer, closer)

	// A live lease for the user, minted at a positive connect-time generation.
	ctx, cancel := context.WithCancel(context.Background())
	release, outcome := registry.RegisterAuthenticatedLease(context.Background(), &UserInfo{
		ID: userid.MustNew("user"), Credential: SessionCredential("s1"), UserAuthGeneration: 3,
	}, cancel)
	require.Equal(t, LeaseGranted, outcome)
	t.Cleanup(release)

	// Generation 0: the committed generation is unknown.
	effects.UserRevoked("user", 0)

	assert.ErrorIs(t, ctx.Err(), context.Canceled,
		"a non-positive-generation user revocation must still cancel the user's leases (fail safe)")
	assert.Equal(t, []userRevocationCall{{userID: "user", generation: 0}}, closer.users,
		"the channel teardown must be invoked, not skipped, for a non-positive generation")
}

// TestBearerRotatedNarrowingTearsDownRatherThanExtends pins the half of a
// refresh that a split API would let a caller forget.
//
// RFC 6749 section 6 lets a refresh NARROW its grant. An open Noise channel
// carries the scope set announced at its handshake, and the hub cannot
// renegotiate a session it cannot read -- so a narrowing that only evicted the
// cache would leave every channel running at the authority its owner had just
// withdrawn, and nothing would report it.
func TestBearerRotatedNarrowingTearsDownRatherThanExtends(t *testing.T) {
	closer := &recordingCredentialCloser{}
	_, registry := NewInterceptor(InterceptorOptions{SessionHasher: testSecretHasher(), ServingCtx: context.Background()})
	t.Cleanup(registry.Stop)
	effects := NewCredentialLifecycleEffects(registry, closer, closer)

	leaseCtx, leaseCancel := context.WithCancel(context.Background())
	release, outcome := registry.RegisterAuthenticatedLease(context.Background(), &UserInfo{
		ID: userid.MustNew("narrow-user"), Credential: APICredential("api-narrow"),
	}, leaseCancel)
	require.Equal(t, LeaseGranted, outcome)
	t.Cleanup(release)

	effects.BearerRotated(BearerKindAPI, "api-narrow", time.Now().Add(time.Hour), true)

	assert.ErrorIs(t, leaseCtx.Err(), context.Canceled,
		"a narrowing rotation must cancel the leases authorized under the wider grant")
	assert.Equal(t, []BearerRef{{kind: BearerKindAPI, tokenID: "api-narrow"}}, closer.bearers,
		"a narrowing rotation must close the bearer's channels")
	assert.Empty(t, closer.rescheduledBearers,
		"a narrowing rotation must not EXTEND anything; the authority is being withdrawn")
}

// TestApplyBearerEventsDispatchesByKindAndPolicyGeneration pins how
// ApplyBearerEvents partitions committed store events into their in-process
// effects: revocations tear down unconditionally, narrowed events group by
// PolicyGeneration for selective teardown, policy events invalidate cache only,
// and blank subjects or unsupported kinds are ignored safely.
func TestApplyBearerEventsDispatchesByKindAndPolicyGeneration(t *testing.T) {
	t.Parallel()

	closer := &recordingCredentialCloser{}
	_, registry := NewInterceptor(InterceptorOptions{SessionHasher: testSecretHasher(), ServingCtx: context.Background()})
	t.Cleanup(registry.Stop)
	effects := NewCredentialLifecycleEffects(registry, closer, closer)

	// Nil receiver and empty slice are safe no-ops.
	var nilEffects *CredentialLifecycleEffects
	nilEffects.ApplyBearerEvents([]store.CredentialEvent{
		{Kind: store.RevocationEventKindAPIToken, SubjectID: "ignored"},
	})
	effects.ApplyBearerEvents(nil)

	registerLease := func(tokenID string, policyGen int64) context.Context {
		t.Helper()
		leaseCtx, cancel := context.WithCancel(context.Background())
		rel, outcome := registry.RegisterAuthenticatedLease(context.Background(), &UserInfo{
			ID:                     userid.MustNew("u-1"),
			Credential:             APICredential(tokenID),
			ClientPolicyGeneration: policyGen,
		}, cancel)
		require.Equal(t, LeaseGranted, outcome)
		t.Cleanup(rel)
		return leaseCtx
	}

	revokedLease := registerLease("api-revoked", 1)
	narrowOldLease := registerLease("api-narrow-g2", 1)
	narrowNewLease := registerLease("api-narrow-g2", 2)
	policyLease := registerLease("api-policy", 1)

	effects.ApplyBearerEvents([]store.CredentialEvent{
		{Kind: store.RevocationEventKindAPIToken, SubjectID: "api-revoked"},
		{Kind: store.RevocationEventKindDelegationToken, SubjectID: "del-revoked"},
		{Kind: store.RevocationEventKindAPITokenNarrowed, SubjectID: "api-narrow-g2", PolicyGeneration: 2},
		{Kind: store.RevocationEventKindAPITokenNarrowed, SubjectID: "api-narrow-g3", PolicyGeneration: 3},
		{Kind: store.RevocationEventKindAPITokenPolicy, SubjectID: "api-policy"},
		{Kind: store.RevocationEventKindAPIToken, SubjectID: ""},
		{Kind: store.RevocationEventKindUserInfo, SubjectID: "u-1"},
	})

	assert.Equal(t, []BearerRef{
		{kind: BearerKindAPI, tokenID: "api-revoked"},
		{kind: BearerKindDelegation, tokenID: "del-revoked"},
	}, closer.bearers)
	assert.Equal(t, []bearerNarrowCall{
		{ref: BearerRef{kind: BearerKindAPI, tokenID: "api-narrow-g2"}, policyGeneration: 2},
		{ref: BearerRef{kind: BearerKindAPI, tokenID: "api-narrow-g3"}, policyGeneration: 3},
	}, closer.narrowedBearers)

	assert.ErrorIs(t, revokedLease.Err(), context.Canceled, "revoked API token must cancel leases")
	assert.ErrorIs(t, narrowOldLease.Err(), context.Canceled, "pre-generation lease must cancel on narrowing")
	assert.NoError(t, narrowNewLease.Err(), "lease at or above policyGeneration must survive narrowing")
	assert.NoError(t, policyLease.Err(), "cache-only policy event must preserve live leases")
}
