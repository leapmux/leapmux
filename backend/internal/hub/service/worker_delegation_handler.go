package service

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/leapmux/leapmux/internal/hub/auth"
	"github.com/leapmux/leapmux/internal/hub/store"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/internal/util/userid"
)

// WorkerDelegationHandler exposes /worker/delegation-tokens/{mint,renew,revoke}.
// Workers authenticate with their existing auth_token (Bearer) and ask
// the hub to mint a delegation token for the user. The token expires at most
// auth.DelegationTokenTTL after its mint, and one auth.DelegationTokenTTL
// after each renewal. The token records its minting Worker, which controls
// revocation authority and delegation Worker scope. Spawned agents present the bearer when
// calling into the hub or another worker through the cross-worker path.
//
// Revocation is routed through the required credential lifecycle effects so
// cached validation, authenticated leases, and E2EE channels cannot drift.
// A renewal goes through the same effects, which move the expiry of each
// channel that the token opened.
//
// TabPropagationTimeout and TabPropagationStep set the backoff of the tab
// check that a mint and a renewal run. The check waits while the
// (user_id, tab_id, worker_id) row is not yet in layout_tabs: a mint
// at spawn time can race the tab publication that adds the tab. The check
// retries the lookup until the deadline before it answers 403, so a cold race
// does not refuse a legitimate request.
type WorkerDelegationHandler struct {
	store                 store.Store
	validator             *auth.TokenValidator
	lifecycle             *auth.CredentialLifecycleEffects
	TabPropagationTimeout time.Duration
	TabPropagationStep    time.Duration
	// MessagingLeaseChecker reports whether workerID holds an active messaging
	// listener lease for owner, allowing a zero-tab listener Worker to mint or
	// renew a delegation token for cross-Worker prompt resolution.
	MessagingLeaseChecker func(owner, workerID string) bool
}

// DefaultTabPropagationTimeout caps how long handleMint and handleRenew
// will wait for a freshly-added tab to become visible before giving up. Two
// seconds is enough cushion for the tab's publication commit + replication
// on every supported store backend, and short enough that a genuinely
// missing tab still surfaces a 403 quickly.
const DefaultTabPropagationTimeout = 2 * time.Second

// DefaultTabPropagationStep is the polling interval between tab
// lookups. Tight enough that the typical race resolves within a few
// hops, wide enough that hot-loop polling doesn't pummel the store.
const DefaultTabPropagationStep = 50 * time.Millisecond

func NewWorkerDelegationHandler(st store.Store, v *auth.TokenValidator, lifecycle *auth.CredentialLifecycleEffects) *WorkerDelegationHandler {
	if lifecycle == nil {
		panic("worker delegation handler requires credential lifecycle effects")
	}
	return &WorkerDelegationHandler{
		store:                 st,
		validator:             v,
		lifecycle:             lifecycle,
		TabPropagationTimeout: DefaultTabPropagationTimeout,
		TabPropagationStep:    DefaultTabPropagationStep,
	}
}

func (h *WorkerDelegationHandler) RegisterRoutes(mux *http.ServeMux) {
	mux.HandleFunc("/worker/delegation-tokens/mint", h.handleMint)
	mux.HandleFunc("/worker/delegation-tokens/revoke", h.handleRevoke)
	mux.HandleFunc("/worker/delegation-tokens/renew", h.handleRenew)
}

// mintRequest is the body of a mint call. IssuedForTabID is the tab the
// calling worker says it hosts; the mint checks that claim and stores no tab.
type mintRequest struct {
	UserID            string `json:"user_id"`
	IssuedForTabID    string `json:"issued_for_tab_id"`
	MessagingListener bool   `json:"messaging_listener"`
	TTLSeconds        int64  `json:"ttl_seconds"`
}

type mintResponse struct {
	AccessToken string `json:"access_token"`
	ExpiresIn   int64  `json:"expires_in"`
	TokenID     string `json:"token_id"`
}

func (h *WorkerDelegationHandler) handleMint(w http.ResponseWriter, r *http.Request) {
	var req mintRequest
	worker, ok := h.authenticatedPost(w, r, &req)
	if !ok {
		return
	}
	if req.UserID == "" || (req.IssuedForTabID == "" && !req.MessagingListener) {
		http.Error(w, "user_id, issued_for_tab_id are required", http.StatusBadRequest)
		return
	}
	// Validate the user ID before the registrant check and the ownership lookup.
	// layout_tabs keys each tab by its user, so the lookup requires
	// the validated owner as well as the tab ID.
	//
	// Unreachable behind the empty-field validation above, which already 400s a
	// blank user_id. Kept as the mint boundary's own fail-close so a future
	// relaxation of that validation cannot hand a store predicate a zero id: 403
	// (not 400) because by this point the request is well-formed and the answer
	// is "no access", the same shape the registrant check below returns.
	uid, ok := userid.New(req.UserID)
	if !ok {
		http.Error(w, "user is not the worker's registrant", http.StatusForbidden)
		return
	}
	// The token authenticates as req.UserID, so require it to be exactly the
	// calling worker's own registrant. That is the whole tenancy check now that
	// the bearer carries no workspace pin: a worker may only mint a bearer for
	// the one user it belongs to.
	//
	// Compare through the minted id, not the raw request string: Matches refuses
	// an empty id on either side, so a blank-registrant row cannot be matched by
	// a blank req.UserID -- a raw != would fail OPEN on exactly the input this
	// check exists to refuse, minting a bearer that impersonates another user.
	//
	// Runs BEFORE the ownership poll below, and the order is load-bearing rather
	// than tidy. The poll binds the CALLER-supplied user_id and waits up to
	// DefaultTabPropagationTimeout, so a request that states a foreign user_id --
	// which can never match -- used to pin a hub goroutine and a stream of point
	// lookups for the full timeout before this O(1) comparison refused it.
	// Anything holding a worker auth_token could repeat that cheaply. Both
	// checks answer 403 and the poll is read-only, so hoisting it changes no
	// outcome except which message a doubly-invalid request gets.
	if !uid.Matches(worker.RegisteredBy) {
		http.Error(w, "user is not the worker's registrant", http.StatusForbidden)
		return
	}
	// Verify the (user_id, tab_id, worker_id) triple exists in
	// layout_tabs. This is the authorization check: any worker can
	// call mint, but only for tabs it actually hosts.
	//
	// Lazy-mint races the tab's creation: an agent may invoke
	// `leapmux control ...` the moment its process starts, which can be
	// before the tab publication that adds its tab has committed at the
	// hub. Poll with a capped backoff, up to the deadline, instead of
	// failing immediately so the common case ("agent acts before its tab
	// lands") doesn't surface as a hard 403.
	if req.IssuedForTabID != "" {
		tabFound, lookupErr := h.waitForTabOwnership(r.Context(), uid, req.IssuedForTabID, worker.ID)
		if lookupErr != nil {
			http.Error(w, "list tabs failed", http.StatusInternalServerError)
			return
		}
		if !tabFound {
			http.Error(w, "tab not owned by calling worker", http.StatusForbidden)
			return
		}
	} else if h.MessagingLeaseChecker == nil || !h.MessagingLeaseChecker(uid.String(), worker.ID) {
		http.Error(w, "calling worker holds no active messaging listener lease", http.StatusForbidden)
		return
	}

	ttl := time.Duration(req.TTLSeconds) * time.Second
	if ttl <= 0 || ttl > auth.DelegationTokenTTL {
		ttl = auth.DelegationTokenTTL
	}
	tokenID := id.Generate()
	minted, err := h.validator.MintAccessBearer(auth.BearerKindDelegation, tokenID, time.Now(), ttl)
	if err != nil {
		http.Error(w, "mint token failed", http.StatusInternalServerError)
		return
	}
	// The grant is the ceiling itself, stated through CeilingFor rather than a
	// local literal: the set this mint writes and the set loadBearer narrows
	// by at every validation are then one constant, so a scope added to the
	// ceiling can never silently miss the mint.
	delegationGrant, err := auth.CeilingFor(auth.BearerKindDelegation).Close().Storable()
	if err != nil {
		http.Error(w, "delegation grant is not storable", http.StatusInternalServerError)
		return
	}
	if err := h.store.DelegationTokens().Create(r.Context(), store.CreateDelegationTokenParams{
		GrantedScopes: delegationGrant,
		ID:            tokenID,
		UserID:        uid,
		WorkerID:      worker.ID,
		SecretHash:    minted.AccessHash,
		ExpiresAt:     minted.AccessExpiresAt,
	}); err != nil {
		http.Error(w, "create token failed", http.StatusInternalServerError)
		return
	}
	resp := mintResponse{
		AccessToken: minted.AccessBearer,
		ExpiresIn:   int64(ttl / time.Second),
		TokenID:     tokenID,
	}
	writeJSON(w, http.StatusOK, resp)
}

type revokeRequest struct {
	TokenID string `json:"token_id"`
}

func (h *WorkerDelegationHandler) handleRevoke(w http.ResponseWriter, r *http.Request) {
	var req revokeRequest
	worker, ok := h.authenticatedPost(w, r, &req)
	if !ok {
		return
	}
	if req.TokenID == "" {
		http.Error(w, "token_id is required", http.StatusBadRequest)
		return
	}
	if _, ok := h.loadMintedToken(w, r, worker, req.TokenID); !ok {
		return
	}
	if _, err := h.store.DelegationTokens().Revoke(r.Context(), req.TokenID); err != nil {
		http.Error(w, "revoke failed", http.StatusInternalServerError)
		return
	}
	h.lifecycle.BearerRevoked(auth.BearerKindDelegation, req.TokenID)
	w.WriteHeader(http.StatusNoContent)
}

// renewRequest is the body of a renew call. IssuedForTabID is a tab that the
// calling worker says it hosts for the token's user. The renewal checks that
// claim, as the mint does.
type renewRequest struct {
	TokenID           string `json:"token_id"`
	IssuedForTabID    string `json:"issued_for_tab_id"`
	MessagingListener bool   `json:"messaging_listener"`
}

type renewResponse struct {
	ExpiresIn int64 `json:"expires_in"`
}

// handleRenew moves the expiry of one delegation token to
// auth.DelegationTokenTTL after the hub's clock, and keeps its secret. The
// credential lifecycle effects then move the expiry of each channel that the
// token opened, so a channel outlives the first lifetime of its token.
//
// The request cannot choose the expiry. Only the worker that minted a token
// renews it, and only while it hosts a tab of the token's user. A token that
// the bearer validator refuses never becomes valid again: the store refuses to
// renew a revoked or an expired token, a token of a deleted user, and a token
// that a privilege reduction left behind its user's auth generation. The
// handler then answers 409 and leaves the lifecycle effects alone, and the
// worker mints a new token.
func (h *WorkerDelegationHandler) handleRenew(w http.ResponseWriter, r *http.Request) {
	var req renewRequest
	worker, ok := h.authenticatedPost(w, r, &req)
	if !ok {
		return
	}
	if req.TokenID == "" || (req.IssuedForTabID == "" && !req.MessagingListener) {
		http.Error(w, "token_id, issued_for_tab_id are required", http.StatusBadRequest)
		return
	}
	row, ok := h.loadMintedToken(w, r, worker, req.TokenID)
	if !ok {
		return
	}
	// The tab check binds the user of the token's row, never a user that the
	// request states. A row without a valid user owns no tab, so it gets the
	// answer of a tab that the worker does not host.
	owner, ok := userid.New(row.UserID)
	if !ok {
		http.Error(w, "tab not owned by calling worker", http.StatusForbidden)
		return
	}
	if req.IssuedForTabID != "" {
		tabFound, err := h.waitForTabOwnership(r.Context(), owner, req.IssuedForTabID, worker.ID)
		if err != nil {
			slog.Error("worker delegation: tab lookup failed", "token_id", req.TokenID, "error", err)
			http.Error(w, "internal error", http.StatusInternalServerError)
			return
		}
		if !tabFound {
			http.Error(w, "tab not owned by calling worker", http.StatusForbidden)
			return
		}
	} else if h.MessagingLeaseChecker == nil || !h.MessagingLeaseChecker(owner.String(), worker.ID) {
		http.Error(w, "calling worker holds no active messaging listener lease", http.StatusForbidden)
		return
	}
	now := time.Now()
	newExpiresAt := now.Add(auth.DelegationTokenTTL)
	renewed, err := h.store.DelegationTokens().Renew(r.Context(), store.RenewDelegationTokenParams{
		ID:        row.ID,
		ExpiresAt: newExpiresAt,
		Now:       now,
	})
	if err != nil {
		slog.Error("worker delegation: token renewal failed", "token_id", req.TokenID, "error", err)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	if renewed == 0 {
		http.Error(w, "token is revoked or expired", http.StatusConflict)
		return
	}
	h.lifecycle.BearerRotated(auth.BearerKindDelegation, row.ID, newExpiresAt, false)
	writeJSON(w, http.StatusOK, renewResponse{ExpiresIn: int64(auth.DelegationTokenTTL / time.Second)})
}

// waitForTabOwnership polls layout_tabs for the (user, tab,
// worker) triple until either it appears, the request context is
// cancelled, or the configured propagation timeout elapses. Returning
// (false, nil) means the row is genuinely absent; (false, err) means
// the store query itself failed. Step interval and total timeout are
// tunable on the receiver to keep tests fast.
//
// Polling uses exponential backoff (starting at `step`, capped at
// `step*8`) so the typical race resolves in 1-3 queries while a slow
// tab-creation batch still gets a chance to land before the deadline.
//
// `userID` is the owner the mint claims to act for, or the user of the token
// that a renewal extends, and GetOwned binds it:
// layout_tabs is keyed by (user_id, tab_id) precisely because tab ids
// are NOT unique across users, so an owner-blind point lookup can return a
// FOREIGN tenant's row -- and this is the check that decides whether the
// calling worker may mint or renew a bearer for the tab.
func (h *WorkerDelegationHandler) waitForTabOwnership(ctx context.Context, userID userid.UserID, tabID, workerID string) (bool, error) {
	timeout := h.TabPropagationTimeout
	if timeout <= 0 {
		timeout = DefaultTabPropagationTimeout
	}
	step := h.TabPropagationStep
	if step <= 0 {
		step = DefaultTabPropagationStep
	}
	deadline := time.Now().Add(timeout)
	maxSleep := step * 8
	sleep := step
	for {
		row, err := h.store.Layout().GetTab(ctx, userID, tabID)
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			return false, err
		}
		// Match the owner as well as the worker. The query binds user_id, so a
		// foreign row cannot come back here; re-checking it makes this loop's
		// safety independent of the predicate in a SQL file three packages
		// away. Fail-closed either way: a row whose owner does not match leaves
		// the poll waiting and the mint 403s rather than issuing a bearer
		// against a tab the caller does not own.
		//
		// Compared through Matches, not a raw ==. A raw compare on two unwrapped
		// strings fails OPEN for blank-vs-blank, and -- because audit's detector
		// recognises only Matches/MatchesUser/auth.IsOwner -- a .String() unwrap
		// here would also make this site invisible to identityComparisonSites,
		// silently falsifying that net's completeness claim.
		if row != nil && userID.Matches(row.UserID) && row.WorkerID == workerID {
			return true, nil
		}
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return false, nil
		}
		wait := min(sleep, remaining)
		select {
		case <-ctx.Done():
			return false, nil
		case <-time.After(wait):
		}
		sleep *= 2
		if sleep > maxSleep {
			sleep = maxSleep
		}
	}
}

// authenticatedPost runs the steps that every delegation route takes first:
// it refuses a method other than POST, resolves the calling worker through
// authenticateWorker, and decodes the JSON body into dst. It reports whether
// the request passed all three. On failure it has already answered: 405 for
// the method, the answer of authenticateWorker, or 400 for a body that is not
// JSON.
func (h *WorkerDelegationHandler) authenticatedPost(w http.ResponseWriter, r *http.Request, dst any) (*store.Worker, bool) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return nil, false
	}
	worker, ok := h.authenticateWorker(w, r)
	if !ok {
		return nil, false
	}
	if err := json.NewDecoder(r.Body).Decode(dst); err != nil {
		http.Error(w, "bad json", http.StatusBadRequest)
		return nil, false
	}
	return worker, true
}

// loadMintedToken reads the delegation token tokenID, and reports whether the
// calling worker minted it. On failure it has already answered: 404 for an
// unknown token, 500 for a store failure, or 403 for a token that another
// worker minted.
func (h *WorkerDelegationHandler) loadMintedToken(w http.ResponseWriter, r *http.Request, worker *store.Worker, tokenID string) (*store.DelegationToken, bool) {
	row, err := h.store.DelegationTokens().GetByID(r.Context(), tokenID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			http.Error(w, "token not found", http.StatusNotFound)
		} else {
			slog.Error("worker delegation: token lookup failed", "token_id", tokenID, "error", err)
			http.Error(w, "internal error", http.StatusInternalServerError)
		}
		return nil, false
	}
	if row.WorkerID != worker.ID {
		http.Error(w, "token not minted by calling worker", http.StatusForbidden)
		return nil, false
	}
	return row, true
}

// authenticateWorker resolves the Bearer-encoded worker auth_token to a
// Worker row, and reports whether it did. On failure it has already answered:
// 401 for a rejected credential, 500 for a store failure, which says nothing
// about the credential.
func (h *WorkerDelegationHandler) authenticateWorker(w http.ResponseWriter, r *http.Request) (*store.Worker, bool) {
	worker, err := auth.AuthenticateWorkerBearer(r.Context(), h.store, h.validator.Hasher(), r.Header.Get("Authorization"))
	if err == nil {
		return worker, true
	}
	if auth.IsWorkerCredentialError(err) {
		http.Error(w, err.Error(), http.StatusUnauthorized)
		return nil, false
	}
	slog.Error("worker delegation: resolving the worker's auth token failed", "error", err)
	http.Error(w, "internal error", http.StatusInternalServerError)
	return nil, false
}
