package service

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"connectrpc.com/connect/v2"
	"github.com/leapmux/leapmux/util/drain"

	"github.com/leapmux/leapmux/internal/hub/auth"
	"github.com/leapmux/leapmux/internal/hub/mail"
	"github.com/leapmux/leapmux/internal/hub/store"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/internal/util/userid"
)

// Two surfaces mint an app credential, and they mint the SAME one: the
// /oauth/* consent stages, and AdminUserService.IssueAPIToken for a headless
// service account. This file is the one place that shape is decided.
//
// They were two literals before, and the drift a second copy invites
// already happened twice: the admin path sent no issuance notice, and it
// wrote an access expiry the refresh stage silently rewrote. One builder means
// a change to the lifetime, the scope, or the row shape reaches both
// surfaces or neither.

// mintAuthority answers "what permits this mint". Exactly one of the two
// cases is present, and there are two because the hub genuinely has two
// answers.
//
// A mint an ACTOR performs directly -- the admin verb -- is permitted by that
// actor's own credential, on the rule assertElevatedActor states.
//
// A mint the CONSENT flow performs is not. /oauth/token carries no session
// at all: it authenticates by presenting the authorization code, and the
// browser consent that produced that code is where the elevated session was
// required. The grant row IS the proof, so consuming one is the authority.
//
// A struct rather than two functions, so a mint site must state which it has
// and a site with neither does not compile into anything that runs.
type mintAuthority struct {
	actor   *auth.UserInfo
	grantID []byte
}

// mintedByActor permits a mint that a credential performs directly.
func mintedByActor(actor *auth.UserInfo) mintAuthority {
	return mintAuthority{actor: actor}
}

// mintedByConsentGrant permits a mint that redeems a browser consent. grantID
// is the resolved grant row's digest bytes: a caller that did not load one has
// nothing to pass.
func mintedByConsentGrant(grantID []byte) mintAuthority {
	return mintAuthority{grantID: grantID}
}

// authorityKind classifies what stands behind a mint. ONE classification,
// read by assert and clamp alike: the two used to re-derive sibling
// classifications from the same booleans, and a new actor class could land on
// the wrong side of clamp with nothing noticing.
type authorityKind int

const (
	// consentGrantAuthority: a browser consent the caller redeemed. The
	// consent leg itself demanded the elevated session, so the mint asserts
	// nothing and clamps nothing.
	consentGrantAuthority authorityKind = iota
	// sessionActorAuthority: a signed-in session or a solo actor. A human
	// proved the factor the credential ceiling is measured from, so assert
	// demands it be recent and clamp clamps nothing.
	sessionActorAuthority
	// bearerActorAuthority: an api_tokens credential acting directly. Assert
	// still demands the elevation, and clamp caps the child at the minter's
	// remaining life without rotation.
	bearerActorAuthority
	// missingAuthority: neither an actor nor a grant. Nothing may mint.
	missingAuthority
)

func (m mintAuthority) kind() authorityKind {
	if len(m.grantID) > 0 {
		return consentGrantAuthority
	}
	if m.actor == nil {
		return missingAuthority
	}
	if m.actor.Solo || m.actor.Credential.SessionID() != "" {
		return sessionActorAuthority
	}
	return bearerActorAuthority
}

func (m mintAuthority) assert(now time.Time) error {
	switch m.kind() {
	case consentGrantAuthority:
		return nil
	case sessionActorAuthority, bearerActorAuthority:
		return assertElevatedActor(m.actor, now)
	default:
		return connect.NewError(connect.CodeInternal,
			"refusing to mint a credential that states no authority")
	}
}

// clamp limits what this authority may mint, and it is what contains the one
// path that admits a bearer.
//
// A credential a BEARER mints inherits the minter's remaining life and does
// NOT rotate. Both halves are needed and neither works alone: without the
// inherited ceiling the child restarts the one-year lifetime from its own
// created_at, and without dropping the refresh token the first rotation
// recomputes every window from that same fresh created_at and un-clamps it.
// Together they make each generation strictly shorter than the last, so a
// chain of self-issued credentials terminates at the browser consent that
// started it instead of running for ever.
//
// A bearer's own ceiling is readable without a store round trip:
// UserInfo.AuthenticatedAt carries the row's created_at for an api_tokens
// credential (see auth.validateRow), and auth.AbsoluteTokenLifetime measures
// from exactly that column.
//
// A SESSION actor, a SOLO actor and a consent grant clamp nothing. All three
// stand on a factor a human proved -- in a browser, or by reaching a solo
// hub's port -- which is the event the ceiling is measured from in the first
// place.
func (m mintAuthority) clamp(spec apiTokenMint, now time.Time) (apiTokenMint, error) {
	if m.kind() != bearerActorAuthority {
		return spec, nil
	}
	remaining := auth.AccessTokenTTL
	if !m.actor.AuthenticatedAt.IsZero() {
		remaining = m.actor.AuthenticatedAt.Add(auth.AbsoluteTokenLifetime).Sub(now)
	}
	if remaining <= 0 {
		return apiTokenMint{}, connect.NewError(connect.CodeFailedPrecondition,
			"this credential reached its maximum lifetime; it cannot issue another")
	}
	spec.Rotating = false
	if spec.AccessTTL <= 0 || spec.AccessTTL > remaining {
		spec.AccessTTL = remaining
	}
	return spec, nil
}

// apiTokenMint is everything a caller chooses about one new credential.
// Everything it does NOT carry -- the hashes, the two expiries, the bearer
// strings -- is derived, which is the point.
type apiTokenMint struct {
	UserID userid.UserID
	// ClientID identifies the registered app. Every mint states one; there is no
	// NULL, and oauthapp.ServiceAccountClientID is the answer for a credential
	// an administrator issued out of band.
	ClientID string
	// InstallationName is which copy of that app this credential belongs to.
	InstallationName string
	// GrantedScopes is the canonical scope string, already closed and narrowed
	// by the caller. Build it with authscope.ScopeSet.Storable, which refuses
	// the unscoped grant.
	GrantedScopes string
	// Issuance records which ceremony issued this credential. Every mint
	// states one; the column has no DEFAULT and the CHECK refuses 0.
	Issuance store.APITokenIssuance
	// AccessTTL is how long the access token authenticates. Zero means
	// auth.AccessTokenTTL, the rotating default every consent stage uses.
	AccessTTL time.Duration
	// Rotating says whether the credential carries a refresh stage.
	//
	// A rotating credential holds a short access token and renews itself,
	// and auth.AbsoluteTokenLifetime caps its whole life. A NON-rotating one
	// holds exactly the access token it was minted with and has no second
	// secret, so its life is AccessTTL and nothing can move it.
	//
	// The two must not be combined, and that is what the field exists to
	// make unsayable. An admin-issued credential with a year of access AND a
	// refresh stage looked like a year-long service account, and the first
	// rotation rewrote its expiry to one hour (auth.AccessWindowFor clips
	// every rotation to the ordinary window), so the year the operator
	// configured was unrecoverable -- the row records the expiry, never the
	// TTL it was minted from.
	Rotating bool
}

// mintedAPIToken is one credential's secrets plus the row that stores them.
type mintedAPIToken struct {
	TokenID string
	Pair    auth.MintedBearerPair
	Params  store.CreateAPITokenParams
}

// mintAPIToken derives one credential from a spec. It writes nothing: the
// caller owns the store handle, because the consent stages create inside the
// transaction that consumes their grant and the admin verb does not.
//
// It REFUSES a mint that states no authority, and that is the point of taking
// one. Every surface applied this restriction as the first line of its own
// handler, and nothing made it so: the classification tripwire in
// user_procedures_internal_test.go cannot reach an Admin* procedure, and the
// consent stages are mux routes rather than Connect procedures. So the
// omission the check exists to prevent was possible at exactly the place it
// mattered,
// and it already happened once. Here a new mint site cannot compile without
// stating its authority, and cannot state one that is absent.
func mintAPIToken(v *auth.TokenValidator, by mintAuthority, now time.Time, spec apiTokenMint) (mintedAPIToken, error) {
	if err := by.assert(now); err != nil {
		return mintedAPIToken{}, err
	}
	spec, err := by.clamp(spec, now)
	if err != nil {
		return mintedAPIToken{}, err
	}
	tokenID := id.Generate()
	accessTTL := spec.AccessTTL
	if accessTTL <= 0 {
		accessTTL = auth.AccessTokenTTL
	}
	refreshTTL := time.Duration(0)
	if spec.Rotating {
		// A fresh row's created_at is now, so the absolute lifetime is never
		// the binding term at the mint -- RefreshWindowFor is called anyway
		// so the mint and the rotation read the SAME rule rather than two
		// copies of it.
		refreshTTL = auth.RefreshWindowFor(now, now)
	}
	pair := v.MintBearerPair(auth.BearerKindAPI, tokenID, now, accessTTL, refreshTTL)
	params := store.CreateAPITokenParams{
		ID:               tokenID,
		UserID:           spec.UserID,
		ClientID:         spec.ClientID,
		InstallationName: spec.InstallationName,
		GrantedScopes:    spec.GrantedScopes,
		Issuance:         spec.Issuance,
		SecretHash:       pair.AccessHash,
		ExpiresAt:        &pair.AccessExpiresAt,
	}
	if spec.Rotating {
		params.RefreshHash = pair.RefreshHash
		params.RefreshExpiresAt = &pair.RefreshExpiresAt
	}
	return mintedAPIToken{TokenID: tokenID, Pair: pair, Params: params}, nil
}

// RefreshBearer returns the refresh secret to hand back, or the empty string
// for a credential that does not rotate.
func (m mintedAPIToken) RefreshBearer() string {
	if m.Params.RefreshHash == nil {
		return ""
	}
	return m.Pair.RefreshBearer
}

// RefreshExpiresIn returns the refresh window to report, or zero for a
// credential that does not rotate.
func (m mintedAPIToken) RefreshExpiresIn(now time.Time) int {
	if m.Params.RefreshHash == nil {
		return 0
	}
	return remainingExpiresIn(m.Pair.RefreshExpiresAt, now)
}

// credentialNotice is what the issuance email says about one credential.
//
// A struct rather than four positional arguments, two of which are adjacent
// same-typed strings a call site can transpose in silence -- the notice would
// then identify the installation as the app and the app as the
// installation, which reads as plausible and is exactly backwards.
type credentialNotice struct {
	AppName          string
	InstallationName string
	// Scopes are the granted tokens, sorted, as the message lists them.
	Scopes []string
	// IssuedByAdmin says the OWNER did not perform this. The two mint surfaces
	// differ on exactly that, and the message has to as well: a consent the
	// recipient gave and an administrator acting for them cannot share the
	// sentence "if this was you, nothing more is needed".
	IssuedByAdmin bool
}

// CredentialNotices emails the account owner that an app credential was
// minted. It is how somebody learns that a credential they did not create
// exists -- the one signal that does not depend on them opening Preferences.
//
// BOTH mint surfaces send it. The admin verb sent nothing, which left the one
// surface a stolen administrator cookie reaches as the one surface that
// minted a credential in silence.
//
// Best-effort with a logged warning, NEVER an error. The token is already
// committed by the time this runs, so failing here would leave the hub
// holding a live credential the caller never received, which is the worst of
// the two outcomes.
//
// It runs DETACHED, on its own goroutine and its own deadline, and this is
// the only mail send in the hub that does. Every other one IS the request the
// caller made -- an account-recovery link, a verification code -- so the caller
// waits for it and reads its error. This one is incidental to a token the
// caller is blocked on. An SMTP exchange is capped at CredentialNoticeTimeout,
// so leaving it on the response path added up to that long to an authorization
// a human waits for. context.WithoutCancel for the same reason handleTokenRefresh
// uses it: the notice must not die because the client disconnected.
//
// Silent when the address is unverified: the hub does not know that an
// unverified address belongs to the account, so sending an account notice to
// it is a delivery to a stranger. Silent when the hub has no relay, because
// ErrEmailDisabled is a configuration state and not a failure -- logging it
// would print a warning on every app authorization of every hub without SMTP.
//
// Refresh sends nothing. A rotation is the same credential continuing, and a
// notice per rotation would train the recipient to ignore the one that
// matters.
//
// The owner counts each send, and the Hub joins it up to a limit at
// shutdown: a Hub exit inside CredentialNoticeTimeout would otherwise lose
// the notice email.
type CredentialNotices struct {
	sender   mail.Sender
	renderer mail.Renderer
	inFlight drain.Counter
}

// NewCredentialNotices creates the shared owner for both credential mint surfaces.
// A nil sender disables notices. The renderer's zero value is valid.
func NewCredentialNotices(sender mail.Sender, renderer mail.Renderer) *CredentialNotices {
	return &CredentialNotices{sender: sender, renderer: renderer}
}

// Wait joins admitted sends within the caller's shutdown budget.
func (n *CredentialNotices) Wait(timeout time.Duration, warnMsg string) bool {
	return n.inFlight.Wait(timeout, warnMsg)
}

// Notify sends a best-effort issuance notice independently of request cancellation.
func (n *CredentialNotices) Notify(ctx context.Context, user *store.User, notice credentialNotice) {
	n.send(ctx, user, func(to string) mail.Message {
		return n.renderer.AppCredentialIssuedEmail(to, notice.AppName, notice.InstallationName, notice.Scopes, notice.IssuedByAdmin)
	})
}

// NotifyWorkerRegistered tells the owner that a machine registered as their Worker.
func (n *CredentialNotices) NotifyWorkerRegistered(ctx context.Context, owner *store.User, workerID, ipAddress string) {
	n.send(ctx, owner, func(to string) mail.Message { return n.renderer.WorkerRegisteredEmail(to, workerID, ipAddress) })
}

// send delivers one notice in the background, under the rules that CredentialNotices
// states.
func (n *CredentialNotices) send(ctx context.Context, user *store.User, render func(to string) mail.Message) {
	sender := n.sender
	if sender == nil || user == nil || user.Email == "" || !user.EmailVerified {
		return
	}
	msg, userID := render(user.Email), user.ID
	sendCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), CredentialNoticeTimeout)
	n.inFlight.Add()
	go func() {
		defer cancel()
		defer n.inFlight.Done()
		if err := sender.Send(sendCtx, msg); err != nil {
			if errors.Is(err, mail.ErrEmailDisabled) {
				return
			}
			slog.WarnContext(sendCtx, "could not send an account notice", "user_id", userID, "err", err)
		}
	}()
}
