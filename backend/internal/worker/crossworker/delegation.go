package crossworker

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/cenkalti/backoff/v7"
	"github.com/coder/quartz"

	"github.com/leapmux/leapmux/hubtransport"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/locallisten"
)

// DelegationStore is the in-memory cache of user_id -> delegation token
// used by the per-agent IPC server. It also knows how to mint a fresh
// token via the hub's /worker/delegation-tokens/mint endpoint, and how to
// renew one via /worker/delegation-tokens/renew.
//
// When the cached access token is within `MintGracePeriod` of its expiry, the
// store renews it in place: the hub moves the expiry and keeps the secret, so
// the bearer stays the same and every channel that it opened stays open. The
// store mints a new token only when the old one cannot be renewed any more,
// because a new token leaves the channels of the old one without renewals.
// RunRenewer renews a token that a live spawn refers to between two GetBearer
// calls.
//
// requestBaseURL is what mint/renew/revoke actually POST against: the endpoint
// address itself for a remote hub, but a placeholder `http://localhost` for a
// local-IPC hub, because `net/http` rejects any URL whose scheme isn't http(s)
// with "unsupported protocol scheme" — the socket dial is wired into
// HTTPClient's Transport instead.
//
// There is deliberately no field for the user-visible address. It would be a
// second copy that a caller could point somewhere the transport does not dial,
// and for a `unix:`/`npipe:` hub the two ALREADY read differently
// (`unix:/run/leapmux.sock` against `http://localhost`). The endpoint that
// built HTTPClient answers that question, which is the same reason this commit
// removed `bootstrap.Params.HubURL`.
type DelegationStore struct {
	WorkerAuthToken string
	HTTPClient      *http.Client
	MintGracePeriod time.Duration
	WorkerID        string
	// Clock is the store's source of time. A test replaces it with a mock.
	Clock quartz.Clock

	// MintMaxAttempts caps total attempts when the hub returns
	// "tab not owned by calling worker" (403). This races with the
	// tab's creation: the ops that add the tab reach the hub through
	// SubmitOps, and a mint can arrive before the hub-side
	// workspace_tab_owned row is visible.
	// Retries use exponential backoff starting at MintRetryBackoff.
	MintMaxAttempts  int
	MintRetryBackoff time.Duration

	requestBaseURL string

	mu       sync.Mutex
	cached   map[string]cachedDelegation
	refcount map[string]int
	// inflight holds the one mint or renewal that runs for a slot, so that one
	// slot never runs two of them at once. Without it,
	// two callers that miss the cache together each POST the hub's mint endpoint
	// and each get a DISTINCT token_id; the loser's id is overwritten in `cached`
	// and never reaches revokeTokenID, so its credential stays live until its TTL
	// with nothing able to revoke it.
	//
	// The race became reachable when the key collapsed from (user, workspace) to
	// user alone: two spawns in two different workspaces on one worker used to
	// occupy separate slots and mint separately by design, and now share one.
	// crossworker.Client already singleflights channel opens (see channelOpen)
	// for the same reason one layer up.
	inflight map[string]*slotFlight

	// LiveTab supplies the tab that the mint request gives. Required for
	// minting; see LiveTabProvider.
	LiveTab LiveTabProvider
}

// LiveTabProvider answers "which tab does this worker currently host?" for the
// mint's issued_for_tab_id. The hub checks that this worker hosts the tab, and
// stores no tab. Injected rather than read from a local map, and
// injected as a closure so this package keeps no dependency on the worker DB.
//
// It replaces a shadow set that Acquire/Release maintained alongside the real
// inventory. That set was a second source of truth for a fact the worker's own
// agents/terminals tables already hold, and it could drift from them in ways that
// broke every subsequent mint: a Release that never ran (a panic in a cleanup, a
// close path added later that bypasses the registry) left a dead tab id behind,
// and the hub answered 403 "tab not owned by calling worker" for it forever.
// Nothing pruned it, because a 403 is exactly what a not-yet-propagated tab looks
// like. Reading the live tables instead makes a missed Release cost nothing.
type LiveTabProvider func() (tabID string, ok bool)

// slotFlight is the one mint or renewal in progress for a slot. A GetBearer
// that arrives later waits on it and sends no second request. done is closed
// once err is final and the cache holds the result.
type slotFlight struct {
	done chan struct{}
	// err is the error of a mint that failed. It stays nil after a mint that
	// succeeded and after a flight that only renewed, whatever the renewal
	// returned: the result of such a flight is in the cache, and a joiner reads
	// it there.
	err error
}

// DelegationRenewInterval is the period of RunRenewer. It is shorter than the
// default MintGracePeriod, so at least one tick falls inside the grace period
// of each token.
const DelegationRenewInterval = time.Minute

// delegationRenewTickerTag identifies the ticker of RunRenewer for a test that
// drives a mock clock.
const delegationRenewTickerTag = "crossworker.delegation.renew"

// errDelegationNotRenewable reports that the hub refused to renew a token and
// will refuse it again: the token is unknown, revoked or expired, another
// worker minted it, or this worker hosts no tab of its user.
var errDelegationNotRenewable = errors.New("crossworker: the hub cannot renew this delegation token")

type cachedDelegation struct {
	bearer    string
	tokenID   string
	expiresAt time.Time
}

// NewDelegationStore returns a ready-to-use store. Mint, renew and revoke are
// short request/response POSTs, so they take the unary lane and its timeout: a
// hub that accepts a connection and never answers must not hold a spawn open.
func NewDelegationStore(endpoint *hubtransport.Endpoint, workerAuthToken, workerID string) *DelegationStore {
	return &DelegationStore{
		WorkerAuthToken:  workerAuthToken,
		HTTPClient:       endpoint.UnaryClient(mintTimeout),
		MintGracePeriod:  5 * time.Minute,
		WorkerID:         workerID,
		Clock:            quartz.NewReal(),
		MintMaxAttempts:  6,
		MintRetryBackoff: 100 * time.Millisecond,
		requestBaseURL:   endpoint.BaseURL(),
		cached:           make(map[string]cachedDelegation),
		refcount:         make(map[string]int),
		inflight:         make(map[string]*slotFlight),
	}
}

// mintTimeout limits one mint, renew or revoke POST. It is shorter than
// hubtransport.DefaultUnaryTimeout because a mint and a revoke sit in the path
// of an agent spawn, which a person waits on.
const mintTimeout = 10 * time.Second

// delegationKey is the cache/refcount/tab key for one user's delegation slot.
// Every map in this store is keyed by it, so the three maps cannot drift
// apart the way three hand-built projections could: change the shape here and
// every reader follows.
//
// It is the minted id's underlying string -- the maps are string-keyed
// because userid.UserID is deliberately non-comparable.
func delegationKey(userID userid.UserID) string {
	return userID.String()
}

// GetBearer satisfies DelegationProvider.
//
// It returns the cached bearer while more than MintGracePeriod remains. Inside
// the grace period it renews the token first, and the result of the renewal
// decides the next step:
//
//   - The renewal succeeds: GetBearer returns the same bearer.
//   - The hub refuses the token for good (errDelegationNotRenewable):
//     GetBearer mints a new token.
//   - The renewal fails in any other way: GetBearer returns the cached bearer,
//     which is still valid, and mints nothing. A mint would replace the cached
//     token, and the channels that the old token opened would then get no more
//     renewals.
//
// Without a cached token, and after the expiry of one, GetBearer mints.
func (s *DelegationStore) GetBearer(ctx context.Context, userID userid.UserID) (string, error) {
	if userID.IsZero() {
		return "", errors.New("crossworker: user_id required")
	}
	key := delegationKey(userID)
	for {
		s.mu.Lock()
		now := s.Clock.Now()
		c, cached := s.cached[key]
		if cached && c.expiresAt.Sub(now) > s.MintGracePeriod {
			s.mu.Unlock()
			return c.bearer, nil
		}
		fl, joined := s.inflight[key]
		if !joined {
			fl = s.beginFlightLocked(key)
			s.mu.Unlock()
			// The recorded instant itself counts as expired, as it does at the hub.
			return s.leadFlight(ctx, userID, key, fl, c, cached && now.Before(c.expiresAt))
		}
		s.mu.Unlock()
		// Join the flight of this slot instead of starting a second request.
		select {
		case <-fl.done:
			if fl.err != nil {
				return "", fl.err
			}
			// The flight renewed a token or minted one, and its result is in the
			// cache. Read the cache again from the start: after a renewal that
			// failed for a moment, this call starts one renewal of its own, and
			// after a Release that removed the entry, it mints.
		case <-ctx.Done():
			// Leaving is safe: the leader owns the flight's cleanup, so abandoning
			// it here cannot strand the slot for the next caller.
			return "", ctx.Err()
		}
	}
}

// beginFlightLocked takes the inflight entry of a slot that has none. The
// caller holds s.mu, and must call endFlight with the result.
func (s *DelegationStore) beginFlightLocked(key string) *slotFlight {
	fl := &slotFlight{done: make(chan struct{})}
	s.inflight[key] = fl
	return fl
}

// endFlight writes the result of a flight into the cache with apply, removes
// the flight, and wakes its joiners. mintErr is the error of a failed mint, or
// nil. apply runs under s.mu, and can be nil.
func (s *DelegationStore) endFlight(key string, fl *slotFlight, mintErr error, apply func()) {
	s.mu.Lock()
	if apply != nil {
		apply()
	}
	fl.err = mintErr
	delete(s.inflight, key)
	s.mu.Unlock()
	// Closed after the map writes, so a joiner that wakes immediately observes a
	// cache that already holds the result rather than racing back into a miss.
	close(fl.done)
}

// leadFlight does the work of the flight that GetBearer started for a slot,
// and ends it. c is the cached token of the slot, and renewable says that c
// exists, is inside the grace period, and has not expired. One flight covers
// the renewal and the mint that can follow it, so no second request for the
// slot starts between the two.
func (s *DelegationStore) leadFlight(ctx context.Context, userID userid.UserID, key string, fl *slotFlight, c cachedDelegation, renewable bool) (string, error) {
	if renewable {
		expiresAt, err := s.renewOnce(ctx, c.tokenID)
		if err == nil {
			s.endFlight(key, fl, nil, func() { s.moveExpiryLocked(key, c.tokenID, expiresAt) })
			return c.bearer, nil
		}
		if !errors.Is(err, errDelegationNotRenewable) {
			s.endFlight(key, fl, nil, nil)
			return c.bearer, nil
		}
	}
	minted, err := s.mint(ctx, userID)
	if err != nil {
		s.endFlight(key, fl, err, nil)
		return "", err
	}
	s.endFlight(key, fl, nil, func() {
		s.cached[key] = cachedDelegation{bearer: minted.Access, tokenID: minted.TokenID, expiresAt: minted.ExpiresAt}
	})
	return minted.Access, nil
}

// moveExpiryLocked writes the result of a renewal back: it moves the expiry of
// the cached entry of a slot, and only when that entry still holds tokenID. It
// never adds an entry. A Release that ran during the renewal removed the entry
// and revokes the token, and a mint can have replaced the entry with a newer
// token: the renewal must put neither one back. The caller holds s.mu.
func (s *DelegationStore) moveExpiryLocked(key, tokenID string, expiresAt time.Time) {
	c, ok := s.cached[key]
	if !ok || c.tokenID != tokenID {
		return
	}
	c.expiresAt = expiresAt
	s.cached[key] = c
}

// tabPropagationError is returned by mintOnce when the hub responds 403
// with the "tab not owned by calling worker" message. It signals that
// the tab-creation → mint race may resolve on a brief retry.
type tabPropagationError struct {
	body string
}

func (e *tabPropagationError) Error() string {
	return "crossworker: tab not yet visible to hub: " + e.body
}

// mintedToken is the success carrier for one delegation-token mint
// (single attempt or the eventual success out of the backoff loop).
// Consolidating the three components into one struct keeps the
// backoff carrier and the mint return shape aligned and means
// callers stop juggling a four-value tuple at every hop.
type mintedToken struct {
	Access    string
	TokenID   string
	ExpiresAt time.Time
}

func (s *DelegationStore) mint(ctx context.Context, userID userid.UserID) (mintedToken, error) {
	maxAttempts := s.MintMaxAttempts
	if maxAttempts < 1 {
		maxAttempts = 1
	}
	initial := s.MintRetryBackoff
	if initial <= 0 {
		initial = 100 * time.Millisecond
	}
	// 100ms, ~200ms, ~400ms, ~800ms, ~1.6s, capped at initial<<5
	// (~3.2s with defaults). Jitter (RandomizationFactor=0.2) avoids
	// dog-pile when many agents reconnect after a hub flap; the
	// hand-rolled prior version had none.
	b := backoff.NewExponentialBackOff()
	b.InitialInterval = initial
	b.Multiplier = 2.0
	b.MaxInterval = initial << 5
	b.RandomizationFactor = 0.2
	b.Reset()

	// MaxTries is our sole budget — disable the 15-minute default
	// elapsed-time cap so MaxAttempts is the only retry governor and
	// callers' --retry-attempts configurations behave predictably.
	return backoff.Retry(ctx, func() (mintedToken, error) {
		minted, mErr := s.mintOnce(ctx, userID)
		if mErr == nil {
			return minted, nil
		}
		// Only the tab-creation → mint propagation race is worth retrying;
		// every other error (auth, unknown tab) is permanent.
		var propErr *tabPropagationError
		if !errors.As(mErr, &propErr) {
			return mintedToken{}, backoff.Permanent(mErr)
		}
		return mintedToken{}, mErr
	}, backoff.WithBackOff(b), backoff.WithMaxTries(uint(maxAttempts)), backoff.WithMaxElapsedTime(0))
}

func (s *DelegationStore) mintOnce(ctx context.Context, userID userid.UserID) (mintedToken, error) {
	if s.LiveTab == nil {
		return mintedToken{}, errors.New("delegation mint: no LiveTabProvider wired")
	}
	tabID, ok := s.LiveTab()
	if !ok || tabID == "" {
		return mintedToken{}, fmt.Errorf("delegation mint: this worker hosts no open tab for user=%s", userID.String())
	}
	body, _ := json.Marshal(map[string]any{
		"user_id":           userID.String(),
		"issued_for_tab_id": tabID,
	})
	url := locallisten.JoinPath(s.requestBaseURL, "/worker/delegation-tokens/mint")
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return mintedToken{}, err
	}
	req.Header.Set("Authorization", "Bearer "+s.WorkerAuthToken)
	req.Header.Set("Content-Type", "application/json")
	resp, err := s.HTTPClient.Do(req)
	if err != nil {
		return mintedToken{}, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		buf := new(bytes.Buffer)
		_, _ = buf.ReadFrom(resp.Body)
		bodyStr := strings.TrimSpace(buf.String())
		// Detect the propagation race so the caller can retry.
		if resp.StatusCode == http.StatusForbidden && strings.Contains(bodyStr, "tab not owned by calling worker") {
			return mintedToken{}, &tabPropagationError{body: bodyStr}
		}
		return mintedToken{}, fmt.Errorf("mint failed (%d): %s", resp.StatusCode, bodyStr)
	}
	var out struct {
		AccessToken string `json:"access_token"`
		TokenID     string `json:"token_id"`
		ExpiresIn   int64  `json:"expires_in"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return mintedToken{}, err
	}
	if out.AccessToken == "" {
		return mintedToken{}, errors.New("mint returned empty access_token")
	}
	return mintedToken{
		Access:    out.AccessToken,
		TokenID:   out.TokenID,
		ExpiresAt: s.Clock.Now().Add(time.Duration(out.ExpiresIn) * time.Second),
	}, nil
}

// Acquire records that one more spawn (agent / opted-in terminal)
// refers to the user's bearer slot. Pairs with Release at teardown so the
// last referencing spawn triggers a hub-side revoke instead of leaving the
// row to expire on its own.
//
// Acquire does NOT mint a token — minting stays lazy via GetBearer
// so agents that never make hub-bound calls don't create unused
// delegation rows.
//
// Acquire records no tab. A mint asks LiveTab for any tab this worker hosts
// at that moment, because the hub validates "this worker owns that tab",
// which holds for every live tab.
func (s *DelegationStore) Acquire(userID userid.UserID) {
	if userID.IsZero() {
		return
	}
	key := delegationKey(userID)
	s.mu.Lock()
	s.refcount[key]++
	s.mu.Unlock()
}

// Release decrements the refcount for userID. When the refcount reaches zero
// AND a bearer was minted at some point, the cached row is dropped and the hub
// is notified to revoke it. Returns the hub-side revoke error so the caller can
// log it (revocation failures are non-fatal — the row will expire — but worth
// surfacing).
//
// Release takes no tab: a mint reads the live tab from LiveTab, so a closed
// spawn's tab can never become the mint's `issued_for_tab_id`.
//
// The cache delete and the refcount drop happen under one lock so a
// concurrent Acquire+GetBearer for the same user cannot observe a
// half-released state and reuse a soon-to-be-revoked bearer.
func (s *DelegationStore) Release(ctx context.Context, userID userid.UserID) error {
	if userID.IsZero() {
		return nil
	}
	key := delegationKey(userID)
	s.mu.Lock()
	if s.refcount[key] > 0 {
		s.refcount[key]--
	}
	if s.refcount[key] > 0 {
		s.mu.Unlock()
		return nil
	}
	delete(s.refcount, key)
	c, hasCached := s.cached[key]
	if hasCached {
		delete(s.cached, key)
	}
	s.mu.Unlock()
	if !hasCached || c.tokenID == "" {
		return nil
	}
	return s.revokeTokenID(ctx, c.tokenID)
}

// SweepExpired drops cached delegation rows whose access token expired
// before `cutoff` AND whose refcount is zero. Returns the number of
// entries removed.
//
// Why both conditions? An expired-but-refcounted row is still
// associated with at least one live spawn; the next GetBearer call
// will mint a fresh token through the existing slot (the cached entry
// is replaced, not leaked). A row with refcount 0, on the other hand,
// only stays in the map when Release didn't run — a defense-in-depth
// case the sweep catches without touching healthy state.
func (s *DelegationStore) SweepExpired(cutoff time.Time) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	dropped := 0
	for key, entry := range s.cached {
		if !entry.expiresAt.Before(cutoff) {
			continue
		}
		if s.refcount[key] > 0 {
			continue
		}
		delete(s.cached, key)
		dropped++
	}
	return dropped
}

// RunJanitor sweeps expired-and-orphaned cache rows on `interval`
// until ctx is cancelled. Defense-in-depth: under healthy operation,
// Release drops cache rows the moment a spawn's last reference dies,
// so this catches entries that survived an abnormal teardown
// (panicked release path, missed defer, etc.). Callers typically run
// this on a long interval (hours) relative to the token TTL.
func (s *DelegationStore) RunJanitor(ctx context.Context, interval time.Duration) {
	if interval <= 0 {
		return
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.SweepExpired(s.Clock.Now())
		}
	}
}

// revokeTokenID is the hub-call portion of Release, factored out so the
// refcount-driven retirement and any future revoke path post the same payload.
func (s *DelegationStore) revokeTokenID(ctx context.Context, tokenID string) error {
	if tokenID == "" {
		return nil
	}
	body, _ := json.Marshal(map[string]string{"token_id": tokenID})
	url := locallisten.JoinPath(s.requestBaseURL, "/worker/delegation-tokens/revoke")
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+s.WorkerAuthToken)
	req.Header.Set("Content-Type", "application/json")
	resp, err := s.HTTPClient.Do(req)
	if err != nil {
		return err
	}
	_ = resp.Body.Close()
	if resp.StatusCode >= 400 && resp.StatusCode != http.StatusNotFound {
		return fmt.Errorf("revoke failed: %s", resp.Status)
	}
	return nil
}

// renewOnce asks the hub to move the expiry of one token forward, and returns
// the new expiry. The hub keeps the secret, so the bearer stays the same.
//
// A status of 403, 404 or 409 gives errDelegationNotRenewable: the hub refuses
// this token again on the next call. Every other failure can pass, and leaves
// the token as valid as it was.
func (s *DelegationStore) renewOnce(ctx context.Context, tokenID string) (time.Time, error) {
	if s.LiveTab == nil {
		return time.Time{}, errors.New("delegation renew: no LiveTabProvider wired")
	}
	tabID, ok := s.LiveTab()
	if !ok || tabID == "" {
		return time.Time{}, errors.New("delegation renew: this worker hosts no open tab")
	}
	body, _ := json.Marshal(map[string]string{
		"token_id":          tokenID,
		"issued_for_tab_id": tabID,
	})
	url := locallisten.JoinPath(s.requestBaseURL, "/worker/delegation-tokens/renew")
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return time.Time{}, err
	}
	req.Header.Set("Authorization", "Bearer "+s.WorkerAuthToken)
	req.Header.Set("Content-Type", "application/json")
	resp, err := s.HTTPClient.Do(req)
	if err != nil {
		return time.Time{}, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		buf := new(bytes.Buffer)
		_, _ = buf.ReadFrom(resp.Body)
		bodyStr := strings.TrimSpace(buf.String())
		switch resp.StatusCode {
		case http.StatusForbidden, http.StatusNotFound, http.StatusConflict:
			return time.Time{}, fmt.Errorf("%w (%d): %s", errDelegationNotRenewable, resp.StatusCode, bodyStr)
		default:
			return time.Time{}, fmt.Errorf("renew failed (%d): %s", resp.StatusCode, bodyStr)
		}
	}
	var out struct {
		ExpiresIn int64 `json:"expires_in"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return time.Time{}, err
	}
	if out.ExpiresIn <= 0 {
		return time.Time{}, errors.New("renew returned no lifetime")
	}
	return s.Clock.Now().Add(time.Duration(out.ExpiresIn) * time.Second), nil
}

// RunRenewer renews the delegation tokens of this store on `interval` until
// ctx ends. GetBearer renews a token only when a call needs it, and a channel
// that the token opened can stay open with no such call: without this loop the
// hub closes that channel when the token expires.
//
// Each tick renews each cached token that a live spawn refers to, that is
// inside the grace period, and that has not expired. A failed renewal changes
// nothing, and the next tick tries again. A token without a live spawn is not
// renewed: Release revokes it, and after a failed revoke it expires by itself.
func (s *DelegationStore) RunRenewer(ctx context.Context, interval time.Duration) {
	if interval <= 0 {
		return
	}
	ticker := s.Clock.NewTicker(interval, delegationRenewTickerTag)
	defer ticker.Stop(delegationRenewTickerTag)
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.renewDue(ctx)
		}
	}
}

// renewDue renews each token that is due, one after the other.
func (s *DelegationStore) renewDue(ctx context.Context) {
	s.mu.Lock()
	keys := make([]string, 0, len(s.cached))
	for key := range s.cached {
		keys = append(keys, key)
	}
	s.mu.Unlock()
	for _, key := range keys {
		if ctx.Err() != nil {
			return
		}
		s.renewSlot(ctx, key)
	}
}

// renewSlot renews the token of one slot when it is due. It takes the inflight
// entry of the slot, as a mint does, so it never runs beside a renewal or a
// mint of GetBearer. A slot whose flight is in progress is left to that flight.
func (s *DelegationStore) renewSlot(ctx context.Context, key string) {
	s.mu.Lock()
	now := s.Clock.Now()
	c, cached := s.cached[key]
	due := cached && s.refcount[key] > 0 &&
		c.expiresAt.Sub(now) <= s.MintGracePeriod && now.Before(c.expiresAt)
	if _, busy := s.inflight[key]; !due || busy {
		s.mu.Unlock()
		return
	}
	fl := s.beginFlightLocked(key)
	s.mu.Unlock()

	expiresAt, err := s.renewOnce(ctx, c.tokenID)
	if err != nil {
		s.endFlight(key, fl, nil, nil)
		if ctx.Err() == nil {
			slog.Warn("delegation token renewal failed; the next tick tries again", "token_id", c.tokenID, "error", err)
		}
		return
	}
	s.endFlight(key, fl, nil, func() { s.moveExpiryLocked(key, c.tokenID, expiresAt) })
}
