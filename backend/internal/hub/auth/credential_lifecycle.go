package auth

import (
	"log/slog"
	"time"

	"github.com/leapmux/leapmux/internal/hub/store"
)

// warnBlankRevocationTarget records that an eviction-lane call was skipped for
// want of a user id.
//
// It exists because a blank target here is a SWALLOWED revocation rather than a
// no-op. This lane's polarity is inverted from an authorization check: on a
// grant path "no id" means deny, which is safe, but on an eviction path it means
// "revoke nothing" while every caller is told the operation succeeded. These
// methods return nothing, so the log is the only trace an operator whose
// containment action quietly did nothing would ever have.
func warnBlankRevocationTarget(op string, attrs ...any) {
	slog.Warn("revocation skipped: no user id", append([]any{"op", op}, attrs...)...)
}

func warnInvalidBearerTarget(op string, kind BearerKind, tokenID string, attrs ...any) {
	base := []any{"op", op, "kind_valid", kind.IsValid(), "token_id_empty", tokenID == ""}
	slog.Warn("bearer lifecycle effect skipped: invalid bearer target", append(base, attrs...)...)
}

// CredentialChannelCloser is the channel teardown surface required by
// credential lifecycle effects. Implementations must preserve generation
// selectivity for user-wide revocation and bearer policy narrowing.
type CredentialChannelCloser interface {
	CloseChannelsBySession(sessionID string) int
	CloseChannelsByBearer(ref BearerRef) int
	CloseChannelsByBearerPolicyGeneration(ref BearerRef, policyGeneration int64) int
	CloseChannelsByUserRevocation(userID string, userAuthGeneration int64) int
	// RestampSessionGeneration advances the recorded generation of a session's
	// channels so a following user-wide revocation spares the surviving session.
	RestampSessionGeneration(sessionID string, generation int64)
}

// CredentialLifecycleEffects applies the in-process consequences of a durable
// credential lifecycle event. Store mutation remains with the caller; this
// type centralizes cache invalidation, authenticated-lease cancellation, and
// channel teardown after that mutation commits or the watcher replays it.
type CredentialLifecycleEffects struct {
	contexts *AuthContextRegistry
	channels CredentialChannelCloser
	// reschedule extends (rather than tears down) channel expiry on a bearer
	// rotation, the same interface a session slide uses. Kept separate from
	// channels because rescheduling is a pure channel-manager op with no worker
	// close-notification, unlike the teardown methods on CredentialChannelCloser.
	reschedule ChannelExpiryRescheduler
	// userInfoObservers run on every UserInfoInvalidated, after the cache
	// eviction. Set at construction only (see WithUserInfoObserver), so the
	// slice needs no lock.
	userInfoObservers []func(userID string)
	// userRevokedObservers run on every UserRevoked, after the cache and
	// channel teardown. Set at construction only (see WithUserRevokedObserver),
	// so the slice needs no lock.
	userRevokedObservers []func(userID string, userAuthGeneration int64)
}

// LifecycleOption configures CredentialLifecycleEffects at construction.
type LifecycleOption func(*CredentialLifecycleEffects)

// WithUserInfoObserver adds observe to the functions UserInfoInvalidated
// calls. A copy of a user's profile that lives outside this process's auth
// cache -- such as the username a connected worker reports -- follows a
// change through it. UserInfoInvalidated runs for a change made in this
// process and, through the revocation watcher, for one made in another Hub
// process, so an observer sees both.
func WithUserInfoObserver(observe func(userID string)) LifecycleOption {
	return func(e *CredentialLifecycleEffects) {
		if observe != nil {
			e.userInfoObservers = append(e.userInfoObservers, observe)
		}
	}
}

// WithUserRevokedObserver adds observe to the functions UserRevoked calls.
// In-memory per-user ceremony state -- such as open WebAuthn ceremonies and
// approved device grants -- follows user-wide revocations (including replays
// from the revocation watcher) through it.
func WithUserRevokedObserver(observe func(userID string, userAuthGeneration int64)) LifecycleOption {
	return func(e *CredentialLifecycleEffects) {
		if observe != nil {
			e.userRevokedObservers = append(e.userRevokedObservers, observe)
		}
	}
}

func NewCredentialLifecycleEffects(
	contexts *AuthContextRegistry,
	channels CredentialChannelCloser,
	reschedule ChannelExpiryRescheduler,
	opts ...LifecycleOption,
) *CredentialLifecycleEffects {
	e := &CredentialLifecycleEffects{contexts: contexts, channels: channels, reschedule: reschedule}
	for _, opt := range opts {
		opt(e)
	}
	return e
}

// SessionRevoked invalidates the session and terminates work authenticated by
// that exact session.
func (e *CredentialLifecycleEffects) SessionRevoked(sessionID string) {
	if e == nil || sessionID == "" {
		return
	}
	if e.contexts != nil {
		e.contexts.Evict(sessionID)
	}
	if e.channels != nil {
		e.channels.CloseChannelsBySession(sessionID)
	}
}

// BearerRevoked invalidates the bearer and terminates work authenticated by
// that exact table-qualified bearer row. A batch of one through
// BearerRevokedBatch, so the single and the batch share one implementation.
func (e *CredentialLifecycleEffects) BearerRevoked(kind BearerKind, tokenID string) {
	e.BearerRevokedBatch(kind, []string{tokenID})
}

// BearerRevokedBatch is BearerRevoked for a SET of rows: the registry
// eviction runs as ONE lock acquisition and ONE revocation-generation bump
// for the whole set, instead of one lock cycle per credential a revoking
// admin edit touched. The channel sweep stays per row -- the channel manager
// has no set-shaped close, and a revoked app's channels must each receive
// their own teardown and worker close-notification.
func (e *CredentialLifecycleEffects) BearerRevokedBatch(kind BearerKind, tokenIDs []string) {
	if e == nil || !kind.IsValid() || len(tokenIDs) == 0 {
		return
	}
	refs := make([]BearerRef, 0, len(tokenIDs))
	for _, tokenID := range tokenIDs {
		if tokenID == "" {
			continue
		}
		refs = append(refs, NewBearerRef(kind, tokenID))
	}
	if len(refs) == 0 {
		return
	}
	if e.contexts != nil {
		e.contexts.EvictBearers(refs)
	}
	if e.channels != nil {
		for _, ref := range refs {
			e.channels.CloseChannelsByBearer(ref)
		}
	}
}

// BearerRotated applies the whole effect of one refresh rotation: the cache, the
// leases, the channel expiries, and -- when the grant NARROWED -- the teardown
// a withdrawal of authority requires.
//
// ONE method taking `narrowed`, rather than a rotation call plus a separate
// rescope call. Split, a narrowing refresh whose caller made only the first
// call would leave every open channel running at the authority its owner had
// just withdrawn, and nothing would report it. Here the caller cannot express
// the rotation without also answering the question.
//
// A NARROWING closes the bearer's channels. An open Noise channel carries the
// scope set announced at its handshake, and the hub cannot renegotiate a session
// it cannot read, so closing it is the only way to take the authority back. The
// client reconnects immediately with the new grant, which costs a round trip;
// the alternative costs the guarantee.
//
// A WIDENING or an unchanged grant extends instead: the durable row remains
// valid under a new secret, so its leases and channels are preserved and
// re-armed at the prolonged deadline rather than the old one.
//
// Split from the watcher's cache-only path (BearerRotatedCacheOnly) so the
// "extend" versus "invalidate only" intent is explicit at each call site rather
// than selected by a zero-time sentinel -- the same zero value means
// "never-expires" in the lease/channel layer, so overloading it here conflated
// two orthogonal meanings.
func (e *CredentialLifecycleEffects) BearerRotated(kind BearerKind, tokenID string, newExpiresAt time.Time, narrowed bool) {
	if e == nil || !kind.IsValid() || tokenID == "" {
		return
	}
	if narrowed {
		// The full teardown, which is BearerRevoked's effect: the row is still
		// live, but every holder authorized under the wider grant must go.
		// Evicting the cache alone would leave an open channel serving the old
		// scope set for the rest of its life.
		e.BearerRevoked(kind, tokenID)
		return
	}
	ref := NewBearerRef(kind, tokenID)
	// The rotated access expiry is a finite store value; carry it as a typed
	// deadline to the lease, channel, and cache arms so they cannot disagree.
	deadline := DeadlineAt(newExpiresAt)
	if e.contexts != nil {
		// Record the extended deadline before evicting the cache, so a channel
		// opening in the validate->index window reads it via CurrentCredentialExpiry
		// and is armed at newExpiresAt rather than the stale connect-time deadline.
		e.contexts.RecordBearerExpiry(ref, deadline)
		e.contexts.InvalidateBearer(ref)
		e.contexts.RenewBearerLeases(ref, deadline)
	}
	if e.reschedule != nil {
		e.reschedule.RescheduleExpiryByBearer(ref, deadline)
	}
}

// BearerRotatedCacheOnly invalidates only the cached secret for a rotated
// bearer, leaving its leases and open channels untouched. Used by the
// watcher's idempotent replay of a rotation: the rotation already ran the
// full in-process effect (via BearerRotated) in the process that committed
// it, so a replay -- whether the same process catching a commit whose effect
// never landed, or the successor hub draining the stream -- only needs to
// drop its own stale cache entry for the bearer id.
//
// A NARROWING rotation replays through here exactly as a plain one does: the
// rotation event carries no widened/narrowed distinction, so the replay drops
// the cache and nothing else. That is sufficient under the singleton runtime
// lease, because only one hub serves at a time and a hub that loses the lease
// tears down with its channels. The residual gap is a rotation written to the
// store OUT OF BAND (a tool, or a predecessor): the serving hub's cache
// refreshes on the replay while its already-open channels ride to their close,
// limited by the channel's own lifetime. Making that immediate needs an event
// kind the watcher replays as a teardown, which this change does not add.
func (e *CredentialLifecycleEffects) BearerRotatedCacheOnly(kind BearerKind, tokenID string) {
	if e == nil || !kind.IsValid() || tokenID == "" {
		return
	}
	if e.contexts != nil {
		e.contexts.InvalidateBearer(NewBearerRef(kind, tokenID))
	}
}

// preserveSession advances the recorded generation of both holders tied to a
// session that is being kept alive across a user-wide generation bump (e.g. the
// acting session during a password change): its authenticated leases (the
// long-lived WebSocket connections) and its open channels. Restamping both is
// required so the subsequent UserRevoked -- which cancels leases and closes
// channels below the new generation -- does not tear down that session's own
// live connections. It must run before UserRevoked; RevokeUserPreservingSession
// pairs the two so that ordering is mechanical rather than caller-enforced.
func (e *CredentialLifecycleEffects) preserveSession(sessionID string, generation int64) {
	if e == nil || sessionID == "" || generation <= 0 {
		return
	}
	if e.contexts != nil {
		e.contexts.RestampSessionLeaseGeneration(sessionID, generation)
	}
	if e.channels != nil {
		e.channels.RestampSessionGeneration(sessionID, generation)
	}
}

// UserRevoked invalidates and closes credentials older than the committed user
// authentication generation. A non-positive generation means the committed
// generation is unknown (a malformed or legacy user_tokens event): rather than
// fail OPEN and silently lose the revocation, it is passed through to fail SAFE
// -- the registry and channel manager both treat a non-positive generation as
// "drop every current credential" via auth.ShouldEvictForUserGeneration. Only a
// genuinely absent target (nil effects or empty userID) is a no-op.
//
// The empty-userID guard below is POLARITY, not redundancy with userid.UserID:
// Matches is tuned for grant semantics, where false means "not authorized", but
// on this path false would mean "do not revoke" -- so a blank id must be
// refused up front rather than allowed to reach a comparison that silently
// evicts nothing while the caller reports a revocation. Same rule as
// interceptor.go's RevokeUserAuthContextAtGeneration and channelmgr's
// CloseByUserRevocation.
func (e *CredentialLifecycleEffects) UserRevoked(userID string, userAuthGeneration int64) {
	if e == nil {
		return
	}
	if userID == "" {
		warnBlankRevocationTarget("UserRevoked", "generation", userAuthGeneration)
		return
	}
	if e.contexts != nil {
		e.contexts.RevokeUserAuthContextAtGeneration(userID, userAuthGeneration)
	}
	if e.channels != nil {
		e.channels.CloseChannelsByUserRevocation(userID, userAuthGeneration)
	}
	for _, observe := range e.userRevokedObservers {
		observe(userID, userAuthGeneration)
	}
}

// RevokeUserPreservingSession runs the "preserve before revoke" sequence as a
// single atomic effect: it restamps the surviving session's leases and channels
// to the new generation (preserveSession) before revoking every credential of
// userID below that generation (UserRevoked). Folding the two into one method
// makes the required ordering mechanical -- a caller can no longer revoke before
// preserving, nor drop the preserve step. The sub-methods keep their own
// nil/empty guards, so an empty sessionID (a non-cookie caller) simply skips the
// preserve step while the user-wide revocation still runs.
//
// A blank userID is refused HERE rather than delegated to UserRevoked's own
// guard. Delegating would run preserveSession and skip the revocation --
// ADVANCING the acting session's lease and channel generation with no
// revocation below it to justify the restamp, so ShouldEvictForUserGeneration
// would then spare those holders from a later legitimate revocation at that
// generation. A revoke-path call whose only surviving effect is to extend
// credentials is the eviction polarity inverted: on this path "no target" must
// mean "do nothing at all", never "do the half that needs no target".
func (e *CredentialLifecycleEffects) RevokeUserPreservingSession(userID, sessionID string, generation int64) {
	if e == nil {
		return
	}
	if userID == "" {
		warnBlankRevocationTarget("RevokeUserPreservingSession", "generation", generation)
		return
	}
	e.preserveSession(sessionID, generation)
	e.UserRevoked(userID, generation)
}

// ApplyBearerEvents applies the in-process lifecycle effects for committed
// bearer events returned by a store mutation. It groups events by kind (and by
// PolicyGeneration for scope-narrowing events) so each effect class pays one
// registry lock acquisition rather than one per credential. The bearer table is
// derived from each event's kind so callers cannot mismatch kind and event.
func (e *CredentialLifecycleEffects) ApplyBearerEvents(events []store.CredentialEvent) {
	if e == nil || len(events) == 0 {
		return
	}
	var (
		apiRevokedIDs        []string
		delegationRevokedIDs []string
		apiPolicyIDs         []string
		narrowedGens         []int64
	)
	narrowedByGen := make(map[int64][]string)
	for _, ev := range events {
		if ev.SubjectID == "" {
			continue
		}
		switch ev.Kind {
		case store.RevocationEventKindAPIToken:
			apiRevokedIDs = append(apiRevokedIDs, ev.SubjectID)
		case store.RevocationEventKindDelegationToken:
			delegationRevokedIDs = append(delegationRevokedIDs, ev.SubjectID)
		case store.RevocationEventKindAPITokenPolicy:
			apiPolicyIDs = append(apiPolicyIDs, ev.SubjectID)
		case store.RevocationEventKindAPITokenNarrowed:
			if _, seen := narrowedByGen[ev.PolicyGeneration]; !seen {
				narrowedGens = append(narrowedGens, ev.PolicyGeneration)
			}
			narrowedByGen[ev.PolicyGeneration] = append(narrowedByGen[ev.PolicyGeneration], ev.SubjectID)
		default:
			slog.Warn("ApplyBearerEvents skipped unsupported event kind",
				"kind", ev.Kind, "subject_id", ev.SubjectID)
		}
	}
	if len(apiRevokedIDs) > 0 {
		e.BearerRevokedBatch(BearerKindAPI, apiRevokedIDs)
	}
	if len(delegationRevokedIDs) > 0 {
		e.BearerRevokedBatch(BearerKindDelegation, delegationRevokedIDs)
	}
	for _, gen := range narrowedGens {
		e.BearerPolicyNarrowedBatch(BearerKindAPI, narrowedByGen[gen], gen)
	}
	if len(apiPolicyIDs) > 0 {
		e.BearerPolicyInvalidatedBatch(BearerKindAPI, apiPolicyIDs)
	}
}

// BearerPolicyInvalidated drops the cached UserInfo for one bearer after an
// app-level policy change (elevation_allowed toggled, or effective scope
// ceiling widened) without canceling leases or closing open channels.
//
// Validation re-reads app policy on cache miss (loadBearer zeroes the
// credential's elevation window when the app lacks elevation_allowed, and
// intersects granted_scopes with the app ceiling), while validateTokenCached
// caches UserInfo for 30 seconds. Dropping the cache makes the change take
// effect on the next request rather than up to one cache TTL later.
//
// CACHE-ONLY in both cases: an elevation window controls Hub-side writes and
// is never announced into a Noise channel, and a widened ceiling withdraws no
// authority from already-open channels. Kept separate from
// BearerRotatedCacheOnly because the two answer different domain events
// (app policy change vs. refresh-rotation replay).
func (e *CredentialLifecycleEffects) BearerPolicyInvalidated(kind BearerKind, tokenID string) {
	if e == nil {
		return
	}
	if !kind.IsValid() || tokenID == "" {
		warnInvalidBearerTarget("BearerPolicyInvalidated", kind, tokenID)
		return
	}
	e.BearerPolicyInvalidatedBatch(kind, []string{tokenID})
}

// BearerPolicyInvalidatedBatch drops the cached UserInfo for a batch of bearers
// under one lock acquisition and one revocation-generation bump without
// canceling leases or closing open channels.
func (e *CredentialLifecycleEffects) BearerPolicyInvalidatedBatch(kind BearerKind, tokenIDs []string) {
	if e == nil || !kind.IsValid() || len(tokenIDs) == 0 {
		return
	}
	refs := make([]BearerRef, 0, len(tokenIDs))
	for _, tokenID := range tokenIDs {
		if tokenID == "" {
			continue
		}
		refs = append(refs, NewBearerRef(kind, tokenID))
	}
	if len(refs) > 0 && e.contexts != nil {
		e.contexts.InvalidateBearers(refs)
	}
}

// BearerPolicyNarrowed applies a policy-generation-selective scope narrowing
// replay for one bearer, sparing holders that already observe policyGeneration.
func (e *CredentialLifecycleEffects) BearerPolicyNarrowed(kind BearerKind, tokenID string, policyGeneration int64) {
	if e == nil {
		return
	}
	if !kind.IsValid() || tokenID == "" {
		warnInvalidBearerTarget("BearerPolicyNarrowed", kind, tokenID, "policy_generation", policyGeneration)
		return
	}
	e.BearerPolicyNarrowedBatch(kind, []string{tokenID}, policyGeneration)
}

// BearerPolicyNarrowedBatch applies a policy-generation-selective scope
// narrowing replay to a batch of bearers at the same policyGeneration.
func (e *CredentialLifecycleEffects) BearerPolicyNarrowedBatch(kind BearerKind, tokenIDs []string, policyGeneration int64) {
	if e == nil || !kind.IsValid() || len(tokenIDs) == 0 {
		return
	}
	refs := make([]BearerRef, 0, len(tokenIDs))
	for _, tokenID := range tokenIDs {
		if tokenID == "" {
			continue
		}
		refs = append(refs, NewBearerRef(kind, tokenID))
	}
	if len(refs) == 0 {
		return
	}
	if e.contexts != nil {
		e.contexts.EvictBearersAtPolicyGeneration(refs, policyGeneration)
	}
	if e.channels != nil {
		for _, ref := range refs {
			e.channels.CloseChannelsByBearerPolicyGeneration(ref, policyGeneration)
		}
	}
}

// UserInfoInvalidated drops cached profile data without revoking credentials,
// canceling leases, or closing channels, then tells each user-info observer.
func (e *CredentialLifecycleEffects) UserInfoInvalidated(userID string) {
	if e == nil {
		return
	}
	if userID == "" {
		warnBlankRevocationTarget("UserInfoInvalidated")
		return
	}
	if e.contexts != nil {
		e.contexts.EvictByUserID(userID)
	}
	for _, observe := range e.userInfoObservers {
		observe(userID)
	}
}
