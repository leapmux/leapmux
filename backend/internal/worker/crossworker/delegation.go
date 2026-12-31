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
// When the cached access token is within `RenewGracePeriod` of its expiry, the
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
	WorkerAuthToken  string
	HTTPClient       *http.Client
	RenewGracePeriod time.Duration
	WorkerID         string
	// Clock is the store's source of time. A test replaces it with a mock.
	Clock quartz.Clock

	// MintMaxAttempts caps total attempts when the hub returns
	// "tab not owned by calling worker" (403). This races with the
	// tab's creation: the tab is published via LayoutService / PublishTab,
	// and a mint can arrive before the hub-side layout_tabs row is visible.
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
	// AllowMessagingListener, when set, reports whether this Worker currently
	// holds an active Hub messaging listener lease so it can mint/renew a
	// delegation token even while hosting zero open tabs.
	AllowMessagingListener func() bool
	// OnTabRefused, when set, runs each time the hub refuses the tab that a
	// mint or a renewal states (see isTabRefusal). The worker runs its orphan
	// reconciler then. A local tab row that the hub no longer holds is the one
	// cause of that refusal that a retry cannot outwait, and the reconciler
	// closes such a row, so a later attempt states another tab. It runs on the
	// caller's goroutine and must not block. Set it before the store is used.
	OnTabRefused func()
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
// that arrives later waits on it and sends no second request. The leader
// writes err and abandoned before it closes done, and the cache holds the
// result of the flight by then. A joiner reads the fields after done.
type slotFlight struct {
	done chan struct{}
	// err is the error of a mint that failed. It stays nil after a mint that
	// succeeded and after a flight that only renewed, whatever the renewal
	// returned: the result of such a flight is in the cache, and a joiner reads
	// it there.
	err error
	// abandoned says that the context of the leader ended the mint. err then
	// belongs to the leader alone, so a joiner with a live context starts a
	// flight of its own.
	abandoned bool
}

// DelegationRenewInterval is the period of RunRenewer. It is shorter than the
// default RenewGracePeriod, so at least one tick falls inside the grace period
// of each token.
const DelegationRenewInterval = time.Minute

// delegationRenewTickerTag and delegationJanitorTickerTag identify the tickers
// of RunRenewer and RunJanitor for a test that drives a mock clock.
const (
	delegationRenewTickerTag   = "crossworker.delegation.renew"
	delegationJanitorTickerTag = "crossworker.delegation.janitor"
)

// errDelegationNotRenewable reports that the hub refused to renew a token and
// will refuse it again: the token is unknown, revoked or expired, or another
// worker minted it.
var errDelegationNotRenewable = errors.New("crossworker: the hub cannot renew this delegation token")

type cachedDelegation struct {
	bearer    string
	tokenID   string
	expiresAt time.Time
}

// renewableAt reports whether c is inside the grace period at now and has not
// expired. The recorded instant itself counts as expired, as it does at the
// hub.
func (c cachedDelegation) renewableAt(now time.Time, grace time.Duration) bool {
	left := c.expiresAt.Sub(now)
	return left <= grace && left > 0
}

// NewDelegationStore returns a ready-to-use store. Mint, renew and revoke are
// short request/response POSTs, so they take the unary lane and its timeout: a
// hub that accepts a connection and never answers must not hold a spawn open.
func NewDelegationStore(endpoint *hubtransport.Endpoint, workerAuthToken, workerID string) *DelegationStore {
	return &DelegationStore{
		WorkerAuthToken:  workerAuthToken,
		HTTPClient:       endpoint.UnaryClient(hubRequestTimeout),
		RenewGracePeriod: 5 * time.Minute,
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

// hubRequestTimeout limits one mint, renew or revoke POST. It is shorter than
// hubtransport.DefaultUnaryTimeout because a mint and a revoke sit in the path
// of an agent spawn, which a person waits on.
const hubRequestTimeout = 10 * time.Second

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
// It returns the cached bearer while more than RenewGracePeriod remains. Inside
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
//
// A call that arrives during a renewal or a mint of the slot waits for it and
// takes its result, also the cached bearer after a renewal that failed for a
// moment. Such a call starts a flight of its own only after a Release removed
// the entry, after the expiry of the token, or when the context of the leader
// ended the mint.
func (s *DelegationStore) GetBearer(ctx context.Context, userID userid.UserID) (string, error) {
	if userID.IsZero() {
		return "", errors.New("crossworker: user_id required")
	}
	key := delegationKey(userID)
	// flightTried says that this call waited for a flight of the slot, and that
	// the flight left its result in the cache. That flight tried the renewal
	// that this call would try, so this call takes a token that the flight left
	// inside the grace period too. A second renewal would only wait for the same
	// hub again, and every later joiner would wait for both.
	flightTried := false
	for {
		s.mu.Lock()
		now := s.Clock.Now()
		c, cached := s.cached[key]
		renewable := cached && c.renewableAt(now, s.RenewGracePeriod)
		if (cached && c.expiresAt.Sub(now) > s.RenewGracePeriod) || (renewable && flightTried) {
			s.mu.Unlock()
			return c.bearer, nil
		}
		fl, joined := s.inflight[key]
		if !joined {
			fl = s.beginFlightLocked(key)
			s.mu.Unlock()
			return s.leadFlight(ctx, userID, key, fl, c, renewable)
		}
		s.mu.Unlock()
		// Join the flight of this slot instead of starting a second request.
		select {
		case <-fl.done:
		case <-ctx.Done():
			// Leaving is safe: the leader owns the flight's cleanup, so abandoning
			// it here cannot strand the slot for the next caller.
			return "", ctx.Err()
		}
		switch {
		case fl.abandoned:
			// The context of the leader ended its mint, so the flight has no result
			// for this call. With a live context, this call starts a flight of its
			// own.
			if err := ctx.Err(); err != nil {
				return "", err
			}
			flightTried = false
		case fl.err != nil:
			return "", fl.err
		default:
			// The flight renewed a token, minted one, or kept a token whose renewal
			// failed for a moment, and its result is in the cache. Read the cache
			// again from the start: after a Release that removed the entry, or after
			// the expiry of the token, this call mints.
			flightTried = true
		}
	}
}

// beginFlightLocked takes the inflight entry of a slot that has none. The
// caller holds s.mu, and must end the flight with endFlight or failFlight.
func (s *DelegationStore) beginFlightLocked(key string) *slotFlight {
	fl := &slotFlight{done: make(chan struct{})}
	s.inflight[key] = fl
	return fl
}

// endFlight writes the result of a flight into the cache with apply, removes
// the flight, and wakes its joiners. apply runs under s.mu, and can be nil.
func (s *DelegationStore) endFlight(key string, fl *slotFlight, apply func()) {
	s.mu.Lock()
	if apply != nil {
		apply()
	}
	delete(s.inflight, key)
	s.mu.Unlock()
	// Closed after the map writes, so a joiner that wakes immediately observes a
	// cache that already holds the result rather than racing back into a miss.
	// The close also publishes the fields that failFlight wrote.
	close(fl.done)
}

// failFlight ends a flight whose mint failed with err. ctx is the context of
// the leader. When ctx ended, err belongs to the leader alone, so failFlight
// marks the flight abandoned, and a joiner with a live context starts a
// flight of its own. Otherwise the mint failed for every caller, and each
// joiner returns err. A context error is not enough to tell the two apart: a
// hub that does not answer before the timeout of the request also fails the
// mint with context.DeadlineExceeded, and a joiner that minted again would
// wait for the same hub again.
func (s *DelegationStore) failFlight(ctx context.Context, key string, fl *slotFlight, err error) {
	fl.err = err
	fl.abandoned = ctx.Err() != nil
	s.endFlight(key, fl, nil)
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
			s.endFlight(key, fl, func() { s.moveExpiryLocked(key, c.tokenID, expiresAt) })
			return c.bearer, nil
		}
		if !errors.Is(err, errDelegationNotRenewable) {
			s.endFlight(key, fl, nil)
			return c.bearer, nil
		}
	}
	minted, err := s.mint(ctx, userID)
	if err != nil {
		s.failFlight(ctx, key, fl, err)
		return "", err
	}
	s.endFlight(key, fl, func() { s.cached[key] = minted })
	return minted.bearer, nil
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

// tabPropagationError is returned by mintOnce and renewOnce when the hub
// refuses the tab that the request states (see isTabRefusal). It signals that
// the tab-creation → mint race may resolve on a brief retry. The hub refuses
// the tab, not the token, so a renewal that gets this error leaves the token
// as valid as it was.
type tabPropagationError struct {
	body string
}

func (e *tabPropagationError) Error() string {
	return "crossworker: tab not yet visible to hub: " + e.body
}

// isTabRefusal reports whether an answer of the hub refuses the tab that a
// mint or a renewal states: a 403 with the message "tab not owned by calling
// worker". The hub refuses a token with a 403 too, with another message.
func isTabRefusal(status int, body string) bool {
	return status == http.StatusForbidden && strings.Contains(body, "tab not owned by calling worker")
}

func (s *DelegationStore) mint(ctx context.Context, userID userid.UserID) (cachedDelegation, error) {
	maxAttempts := max(s.MintMaxAttempts, 1)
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

	// MaxTries is the only budget: the 15-minute default cap on the elapsed
	// time is off, so MintMaxAttempts alone limits the retries.
	return backoff.Retry(ctx, func() (cachedDelegation, error) {
		minted, mErr := s.mintOnce(ctx, userID)
		if mErr == nil {
			return minted, nil
		}
		// Only the tab-creation → mint propagation race is worth retrying;
		// every other error (auth, unknown tab) is permanent.
		if _, ok := errors.AsType[*tabPropagationError](mErr); !ok {
			return cachedDelegation{}, backoff.Permanent(mErr)
		}
		return cachedDelegation{}, mErr
	}, backoff.WithBackOff(b), backoff.WithMaxTries(uint(maxAttempts)), backoff.WithMaxElapsedTime(0))
}

func (s *DelegationStore) mintOnce(ctx context.Context, userID userid.UserID) (cachedDelegation, error) {
	tabID, messagingListener, err := s.delegationProof("mint")
	if err != nil {
		return cachedDelegation{}, err
	}
	payload := map[string]any{
		"user_id": userID.String(),
	}
	if tabID != "" {
		payload["issued_for_tab_id"] = tabID
	} else {
		payload["messaging_listener"] = messagingListener
	}
	resp, err := s.postHub(ctx, "/worker/delegation-tokens/mint", payload)
	if err != nil {
		return cachedDelegation{}, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		body := readTrimmedBody(resp)
		// Detect the propagation race so the caller can retry.
		if isTabRefusal(resp.StatusCode, body) {
			s.reportTabRefused()
			return cachedDelegation{}, &tabPropagationError{body: body}
		}
		return cachedDelegation{}, fmt.Errorf("mint failed (%d): %s", resp.StatusCode, body)
	}
	var out struct {
		AccessToken string `json:"access_token"`
		TokenID     string `json:"token_id"`
		ExpiresIn   int64  `json:"expires_in"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return cachedDelegation{}, err
	}
	if out.AccessToken == "" {
		return cachedDelegation{}, errors.New("mint returned empty access_token")
	}
	return cachedDelegation{
		bearer:    out.AccessToken,
		tokenID:   out.TokenID,
		expiresAt: s.Clock.Now().Add(time.Duration(out.ExpiresIn) * time.Second),
	}, nil
}

// DropBearer satisfies DelegationProvider. It forgets the cached token of
// userID when that token is still bearer, and then revokes it at the hub, so
// that no copy of a dropped token stays live there (see inflight). The next
// GetBearer mints a new token. A drop of any other bearer does nothing: a
// concurrent call may already have replaced the token. A renewal that runs for
// the slot finds no entry when it ends, and so moves no expiry.
func (s *DelegationStore) DropBearer(ctx context.Context, userID userid.UserID, bearer string) error {
	key := delegationKey(userID)
	s.mu.Lock()
	c, cached := s.cached[key]
	if !cached || c.bearer != bearer {
		s.mu.Unlock()
		return nil
	}
	delete(s.cached, key)
	s.mu.Unlock()
	return s.revokeTokenID(ctx, c.tokenID)
}

// reportTabRefused runs OnTabRefused, when it is set.
func (s *DelegationStore) reportTabRefused() {
	if s.OnTabRefused != nil {
		s.OnTabRefused()
	}
}

func (s *DelegationStore) delegationProof(op string) (tabID string, messagingListener bool, err error) {
	tabID, err = s.liveTabID(op)
	if err == nil {
		return tabID, false, nil
	}
	if s.AllowMessagingListener != nil && s.AllowMessagingListener() {
		return "", true, nil
	}
	return "", false, err
}

// liveTabID returns the tab that a mint or a renewal states, from LiveTab. op
// is "mint" or "renew", for the error text.
func (s *DelegationStore) liveTabID(op string) (string, error) {
	if s.LiveTab == nil {
		return "", fmt.Errorf("delegation %s: no LiveTabProvider wired", op)
	}
	tabID, ok := s.LiveTab()
	if !ok || tabID == "" {
		return "", fmt.Errorf("delegation %s: this worker hosts no open tab", op)
	}
	return tabID, nil
}

// postHub posts payload as JSON to path on the hub, with the credential of the
// worker. The caller closes the body of the response.
func (s *DelegationStore) postHub(ctx context.Context, path string, payload any) (*http.Response, error) {
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, locallisten.JoinPath(s.requestBaseURL, path), bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+s.WorkerAuthToken)
	req.Header.Set("Content-Type", "application/json")
	return s.HTTPClient.Do(req)
}

// readTrimmedBody reads the body of an answer that refused a request, for the
// error text and for isTabRefusal.
func readTrimmedBody(resp *http.Response) string {
	buf := new(bytes.Buffer)
	_, _ = buf.ReadFrom(resp.Body)
	return strings.TrimSpace(buf.String())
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
	ticker := s.Clock.NewTicker(interval, delegationJanitorTickerTag)
	defer ticker.Stop(delegationJanitorTickerTag)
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
	resp, err := s.postHub(ctx, "/worker/delegation-tokens/revoke", map[string]string{"token_id": tokenID})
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
// A 404, a 409, and a 403 that refuses the token give errDelegationNotRenewable:
// the hub refuses this token again on the next call. A 403 that refuses the
// tab of the request (isTabRefusal) gives a tabPropagationError instead,
// because it says nothing about the token: a mint must pass the same check of
// its tab. That error and every other failure can pass, and leave the token as
// valid as it was.
func (s *DelegationStore) renewOnce(ctx context.Context, tokenID string) (time.Time, error) {
	tabID, messagingListener, err := s.delegationProof("renew")
	if err != nil {
		return time.Time{}, err
	}
	payload := map[string]any{
		"token_id": tokenID,
	}
	if tabID != "" {
		payload["issued_for_tab_id"] = tabID
	} else {
		payload["messaging_listener"] = messagingListener
	}
	resp, err := s.postHub(ctx, "/worker/delegation-tokens/renew", payload)
	if err != nil {
		return time.Time{}, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		body := readTrimmedBody(resp)
		if isTabRefusal(resp.StatusCode, body) {
			s.reportTabRefused()
			return time.Time{}, &tabPropagationError{body: body}
		}
		switch resp.StatusCode {
		case http.StatusForbidden, http.StatusNotFound, http.StatusConflict:
			return time.Time{}, fmt.Errorf("%w (%d): %s", errDelegationNotRenewable, resp.StatusCode, body)
		default:
			return time.Time{}, fmt.Errorf("renew failed (%d): %s", resp.StatusCode, body)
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
	due := cached && s.refcount[key] > 0 && c.renewableAt(now, s.RenewGracePeriod)
	if _, busy := s.inflight[key]; !due || busy {
		s.mu.Unlock()
		return
	}
	fl := s.beginFlightLocked(key)
	s.mu.Unlock()

	expiresAt, err := s.renewOnce(ctx, c.tokenID)
	if err != nil {
		s.endFlight(key, fl, nil)
		if ctx.Err() == nil {
			slog.Warn("delegation token renewal failed; the next tick tries again", "token_id", c.tokenID, "error", err)
		}
		return
	}
	s.endFlight(key, fl, func() { s.moveExpiryLocked(key, c.tokenID, expiresAt) })
}
