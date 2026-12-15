package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"
	"unicode/utf8"

	"connectrpc.com/connect/v2"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/hub/auth"
	"github.com/leapmux/leapmux/internal/hub/config"
	"github.com/leapmux/leapmux/internal/hub/mail"
	"github.com/leapmux/leapmux/internal/hub/password"
	"github.com/leapmux/leapmux/internal/hub/settings"
	"github.com/leapmux/leapmux/internal/hub/store"
	"github.com/leapmux/leapmux/internal/hub/syncbus"
	"github.com/leapmux/leapmux/internal/hub/usersettings"
	hubwebauthn "github.com/leapmux/leapmux/internal/hub/webauthn"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/util/validate"
)

// validateSyncClientMeta validates optional lane-scoped client_id and
// client_seq fields carried on direct-push Hub mutation RPCs before opening a
// SQL transaction.
func validateSyncClientMeta(clientID string, clientSeq uint64) error {
	if len(clientID) > 255 {
		return connect.NewError(connect.CodeInvalidArgument, "client_id must be at most 255 bytes")
	}
	if strings.ContainsRune(clientID, '\x00') {
		return connect.NewError(connect.CodeInvalidArgument, "client_id must not contain NUL bytes")
	}
	if !utf8.ValidString(clientID) {
		return connect.NewError(connect.CodeInvalidArgument, "client_id must be valid UTF-8")
	}
	if clientSeq > math.MaxInt64 {
		return connect.NewError(connect.CodeInvalidArgument, "client_seq exceeds maximum supported value")
	}
	return nil
}

// upsertSyncClientAck records the caller's lane-scoped client sequence watermark
// inside an active SQL transaction when both client_id and client_seq are set.
func upsertSyncClientAck(ctx context.Context, tx store.Store, userID userid.UserID, clientID string, clientSeq uint64) error {
	if clientID == "" || clientSeq == 0 {
		return nil
	}
	return tx.UserSync().UpsertClientAck(ctx, userID, clientID, clientSeq, time.Now().UTC())
}

func publishSync(b syncbus.SyncBroadcaster, userID userid.UserID, note syncbus.Notification) {
	if b == nil {
		return
	}
	b.Publish(userID, note)
}

// UserService implements the leapmux.v1.UserService ConnectRPC handler.
type UserService struct {
	store            store.Store
	cfg              *config.Config
	set              *settings.Manager
	lifecycle        *auth.CredentialLifecycleEffects
	mail             mail.Sender
	renderer         mail.Renderer
	webauthnSessions *hubwebauthn.SessionStore
	deviceAuths      DeviceAuthorizationStore
	broadcaster      syncbus.SyncBroadcaster
	// The clock every instant on the elevation path comes from: the grant,
	// the predicate, the slide, and the first-credential freshness rule.
	clockSeam
}

// UserServiceDeps carries UserService's collaborators.
type UserServiceDeps struct {
	Store     store.Store
	Config    *config.Config
	Settings  *settings.Manager
	Lifecycle *auth.CredentialLifecycleEffects
	Mail      mail.Sender
	// Renderer carries the hub's public URL used to build absolute deep-links
	// in verification emails sent on email-change and resend.
	Renderer mail.Renderer
	// WebAuthnSessions holds in-flight WebAuthn ceremonies shared with
	// AuthService. Nil defaults to a fresh in-memory store.
	WebAuthnSessions *hubwebauthn.SessionStore
	// DeviceAuthorizations holds short-lived RFC 8628 device grants in memory.
	// Nil defaults to a fresh MemoryDeviceAuthorizationStore.
	DeviceAuthorizations DeviceAuthorizationStore
	// Broadcaster fans out post-commit account state and user-settings
	// notifications to connected /ws/userevents subscribers. Optional.
	Broadcaster syncbus.SyncBroadcaster
}

// NewUserService creates a new UserService.
func NewUserService(deps UserServiceDeps) *UserService {
	if deps.Lifecycle == nil {
		panic("user service requires credential lifecycle effects")
	}
	webauthnSessions := deps.WebAuthnSessions
	if webauthnSessions == nil {
		webauthnSessions = hubwebauthn.NewSessionStore()
	}
	deviceAuths := deps.DeviceAuthorizations
	if deviceAuths == nil {
		deviceAuths = NewMemoryDeviceAuthorizationStore()
	}
	return &UserService{
		store:            deps.Store,
		cfg:              deps.Config,
		set:              deps.Settings,
		lifecycle:        deps.Lifecycle,
		mail:             deps.Mail,
		renderer:         deps.Renderer,
		webauthnSessions: webauthnSessions,
		deviceAuths:      deviceAuths,
		broadcaster:      deps.Broadcaster,
	}
}

func (s *UserService) UpdateProfile(ctx context.Context, req *leapmuxv1.UpdateProfileRequest) (*leapmuxv1.UpdateProfileResponse, error) {
	if err := rejectSolo(s.cfg.SoloMode, "profile changes"); err != nil {
		return nil, err
	}
	userInfo, err := auth.MustGetUser(ctx)
	if err != nil {
		return nil, err
	}

	user, err := s.store.Users().GetByID(ctx, userInfo.ID.String())
	if err != nil {
		return nil, wrappedConnectError(connect.CodeInternal, err)
	}

	newUsername, err := validate.SanitizeSlug("username", req.GetUsername())
	if err != nil {
		return nil, wrappedConnectError(connect.CodeInvalidArgument, err)
	}

	displayName, err := validate.SanitizeDisplayName(req.GetDisplayName(), newUsername)
	if err != nil {
		return nil, wrappedConnectError(connect.CodeInvalidArgument, fmt.Errorf("display name: %w", err))
	}

	usernameChanged := newUsername != user.Username

	// If the username changes, check that the new one is not already taken.
	if usernameChanged {
		existing, err := s.store.Users().GetByUsername(ctx, newUsername)
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			return nil, wrappedConnectError(connect.CodeInternal, err)
		}
		if err == nil && existing.ID != user.ID {
			return nil, connect.Errorf(connect.CodeInvalidArgument, "username %q is already taken", newUsername)
		}
	}

	// Users().UpdateProfile updates username/display name atomically.
	if err := s.store.Users().UpdateProfile(ctx, store.UpdateUserProfileParams{
		Username:    newUsername,
		DisplayName: displayName,
		ID:          user.ID,
	}); err != nil {
		// The pre-check above is only a fast path: two profile updates racing for
		// the same free slug both pass it, then one loses at the unique index
		// (idx_users_username), which the store surfaces as ErrConflict. Map that
		// to the same clear "already taken" error the pre-check returns rather than
		// leaking an opaque 500.
		if errors.Is(err, store.ErrConflict) {
			return nil, connect.Errorf(connect.CodeInvalidArgument, "username %q is already taken", newUsername)
		}
		// The store re-validates the slug it will actually persist
		// (UpdateUserProfileParams.Validate); the sanitize above makes that
		// unreachable from this handler, but a validation the store adds later
		// must surface as bad input, not an opaque 500.
		if errors.Is(err, store.ErrInvalidArgument) {
			return nil, wrappedConnectError(connect.CodeInvalidArgument, err)
		}
		return nil, wrappedConnectError(connect.CodeInternal, err)
	}
	// Drop the local cached UserInfo only when a cached field (username) changed;
	// a display-name-only edit touches nothing UserInfo caches. This mirrors the
	// store's conditional durable event so both invalidation paths agree.
	if usernameChanged {
		s.lifecycle.UserInfoInvalidated(user.ID)
	}
	publishSync(s.broadcaster, userInfo.ID, syncbus.Notification{
		AccountDomains: syncbus.AccountDomainProfile,
	})

	// The STORED account, read back after the write, so the reply reports
	// what the hub holds rather than what this request asked for.
	return &leapmuxv1.UpdateProfileResponse{User: storedUserProto(ctx, s.store, user.ID, "profile update")}, nil
}

func (s *UserService) RequestEmailChange(ctx context.Context, req *leapmuxv1.RequestEmailChangeRequest) (*leapmuxv1.RequestEmailChangeResponse, error) {
	if err := rejectSolo(s.cfg.SoloMode, "email changes"); err != nil {
		return nil, err
	}
	userInfo, err := auth.MustGetUser(ctx)
	if err != nil {
		return nil, err
	}

	newEmail := req.GetNewEmail()
	if newEmail == "" {
		return nil, connect.Errorf(connect.CodeInvalidArgument, "email cannot be empty")
	}
	if err := validate.ValidateEmail(newEmail); err != nil {
		return nil, wrappedConnectError(connect.CodeInvalidArgument, err)
	}

	// The account email is a recovery identity: it receives the account-recovery
	// link. A stolen session that could move it can then confirm the new
	// address itself -- ResendVerificationEmail and VerifyEmail are both
	// allowlisted for an unverified user -- and owns the recovery channel
	// permanently, past the cookie it started from. So this requires a
	// recently proven factor.
	//
	// The gate sits after the syntax checks and before the availability
	// probe. A malformed address is the caller's own typing and reporting it
	// early spares them a prompt they would answer for nothing; the
	// availability probe answers a question about OTHER accounts, so it must
	// not be reachable without the factor.
	if err := auth.RequireElevation(userInfo, s.now()); err != nil {
		return nil, err
	}

	user, err := s.store.Users().GetByID(ctx, userInfo.ID.String())
	if err != nil {
		return nil, wrappedConnectError(connect.CodeInternal, err)
	}
	if newEmail == user.Email {
		return nil, connect.Errorf(connect.CodeInvalidArgument, "email is unchanged")
	}

	// Check that no other user has this email.
	if err := CheckEmailAvailable(ctx, s.store, newEmail, user.ID); err != nil {
		return nil, AvailabilityConnectError(err)
	}

	// Immediate change with no verification round-trip. An administrator
	// takes it under any configuration; everybody else takes it only where
	// the hub cannot verify at all.
	//
	// The new address lands UNVERIFIED either way, and the false below is
	// the whole point. email_verified records whether somebody confirmed
	// THIS address, which nobody did, and raising it for an administrator
	// is the force this change removed from every other site: it made an
	// administrator's unconfirmed address a valid self-service
	// account-recovery target, because RequestAccountRecovery reads the column
	// and cannot take the sign-in exemption. The admin edit of ANOTHER
	// user's address already lowers the flag (see resolveEmailVerified);
	// this is the same rule on the self-service path.
	//
	// The re-read and the write run in ONE user-auth transaction, and only
	// the write is inside it.
	//
	// The gate at the top of this handler answered from a CACHED UserInfo, so
	// "elevated" could be true of a session an administrator already took
	// away -- and the account email receives the recovery link, so a
	// change that lands on revoked authority gives the account away. Under
	// the lock, every path that moves the credential epoch has to wait.
	//
	// The SEND stays outside. An SMTP exchange must never hold SQLite's
	// single writer lock, which is the same trade auth.Login makes for
	// Argon2, so only mintPendingEmailVerification is in the callback and
	// deliverPendingEmailVerification runs after the commit.
	verificationRequired := !userInfo.IsAdmin && settings.EmailVerificationEffective(s.set.Snapshot(ctx))
	// A captured RESULT, which store.Store's contract permits: the callback
	// may run more than once, and a re-run OVERWRITES this rather than adding
	// to it, so the caller reads the attempt that committed.
	var storedCode string
	var mintedUnblockedAt time.Time
	if err := s.store.RunInUserAuthTransaction(ctx, userInfo.ID, func(tx store.Store) error {
		if err := refuseIfActingAuthorityMoved(ctx, tx, userInfo, s.now()); err != nil {
			return err
		}
		if !verificationRequired {
			if err := SetEmailAndClearCompeting(ctx, tx, user.ID, newEmail, false); err != nil {
				return wrappedConnectError(connect.CodeInternal, err)
			}
			return nil
		}
		code, blockedUntil, err := mintPendingEmailVerification(ctx, tx, user.ID, newEmail, s.now())
		if err != nil {
			// The conditional mint refuses inside the cooldown, which is the
			// one thing that stops this RPC from being an open relay: the
			// address is caller-supplied, so an unconditional mint sends a
			// message per request to any address the caller specifies.
			if errors.Is(err, ErrVerificationCooldown) {
				return wrappedConnectError(connect.CodeResourceExhausted, err)
			}
			return wrappedConnectError(connect.CodeUnavailable, err)
		}
		storedCode = code
		mintedUnblockedAt = blockedUntil
		return nil
	}); err != nil {
		return nil, err
	}

	// Both effects run AFTER the commit, because both accumulate and the
	// callback may repeat. UserInfoInvalidated is what makes the new address
	// observable on the very next request rather than after sessionCacheTTL,
	// because UserInfo.Email is cached.
	publishSync(s.broadcaster, userInfo.ID, syncbus.Notification{
		AccountDomains: syncbus.AccountDomainProfile,
	})
	if !verificationRequired {
		s.lifecycle.UserInfoInvalidated(user.ID)
		slideElevation(ctx, s.store, userInfo, s.now())
		return &leapmuxv1.RequestEmailChangeResponse{
			EmailVerification: emailVerificationToProto(verificationOutcome{}),
			User:              storedUserProto(ctx, s.store, user.ID, "email change"),
		}, nil
	}

	// On a send failure the helper drops the undelivered code and keeps the
	// pending address, so Resend retries the same change; the failure
	// window's deadline is what the clear leaves behind.
	sent, nextResend := deliverPendingEmailVerification(ctx, s.store, s.mail, s.renderer, pendingEmailDelivery{
		userID:          user.ID,
		email:           newEmail,
		code:            storedCode,
		mintUnblockedAt: mintedUnblockedAt,
		failureCooldown: mailFailureCooldown(ctx, s.set),
		now:             s.now,
	})
	if !sent {
		return nil, connect.NewError(connect.CodeUnavailable,
			"the hub could not send the verification email")
	}

	slideElevation(ctx, s.store, userInfo, s.now())
	// Required follows the rule GetCurrentUser reports with, as it does in
	// ResendVerificationEmail: a verified account stays fully active while its
	// new address waits. EmailSent is what states that a code went out.
	return &leapmuxv1.RequestEmailChangeResponse{
		EmailVerification: emailVerificationToProto(verificationOutcome{
			Required:              !auth.EmailVerificationFactsFromUser(user).Satisfied(verificationRequired),
			EmailSent:             true,
			NextResendAvailableAt: nextResend,
		}),
		User: storedUserProto(ctx, s.store, user.ID, "email change"),
	}, nil
}

// ResendVerificationEmail re-issues the verification mail for the
// session user's pending email. It is authenticated and restricted to users
// who actually have a pending row — there is nothing to re-send
// otherwise. The hub enforces the cooldown on the server; the frontend
// rate-limit UI is purely cosmetic.
func (s *UserService) ResendVerificationEmail(ctx context.Context, _ *leapmuxv1.ResendVerificationEmailRequest) (*leapmuxv1.ResendVerificationEmailResponse, error) {
	userInfo, err := auth.MustGetUser(ctx)
	if err != nil {
		return nil, err
	}

	full, err := s.store.Users().GetByID(ctx, userInfo.ID.String())
	if err != nil {
		return nil, wrappedConnectError(connect.CodeInternal, err)
	}

	verificationRequired := settings.EmailVerificationEffective(s.set.Snapshot(ctx))
	targetEmail := full.PendingEmail
	if targetEmail == "" && full.Email != "" && !full.EmailVerified && verificationRequired {
		// An administrator enabled SMTP after a signup with no verification: the
		// user has a primary email but never received a pending row. Seed one now.
		targetEmail = full.Email
	}
	if targetEmail == "" {
		return nil, connect.Errorf(connect.CodeFailedPrecondition, "no pending email change")
	}

	// The cooldown lives in the conditional mint inside
	// issuePendingEmailVerification, not in a read-then-check here: two
	// concurrent resends both passed a Go check and both sent.

	sent, nextResend, err := issuePendingEmailVerification(ctx, s.store, s.mail, s.renderer, full.ID, targetEmail, s.now,
		mailFailureCooldown(ctx, s.set))
	if err != nil {
		// A claimed address surfaces as AlreadyExists, not Internal: the
		// user can act on "email already in use", and the transport error
		// chain stays out of the response.
		return nil, AvailabilityConnectError(err)
	}
	// Advertise the deadline the gate enforces whichever way the send went:
	// after a successful send it derives from the mint's own issue instant,
	// and after a refused one from the failure stamp the clear writes -- a
	// response that reports no cooldown would invite the retry the hub then
	// refuses for the failure window.
	//
	// Required follows the rule GetCurrentUser reports with
	// (reportedVerificationStatus), not the pending address: a verified
	// account that changes its address, an administrator, and any account on
	// a hub without SMTP may all use the hub while the pending address waits.
	return &leapmuxv1.ResendVerificationEmailResponse{
		EmailVerification: emailVerificationToProto(verificationOutcome{
			Required:              !auth.EmailVerificationFactsFromUser(full).Satisfied(verificationRequired),
			EmailSent:             sent,
			NextResendAvailableAt: nextResend,
		}),
	}, nil
}

// VerifyEmail handles both signup verification and email-change verification.
// Authenticated; this matches the verification code against the *session
// user's* pending row, so user B cannot redeem user A's code (the code
// simply does not exist for user B). See verifyPendingEmailToken for the
// per-user lookup, expiry/mismatch oracle handling, and rate limit.
func (s *UserService) VerifyEmail(ctx context.Context, req *leapmuxv1.VerifyEmailRequest) (*leapmuxv1.VerifyEmailResponse, error) {
	userInfo, err := auth.MustGetUser(ctx)
	if err != nil {
		return nil, err
	}

	updatedUser, err := verifyPendingEmailToken(ctx, s.store, userInfo.ID.String(), req.GetVerificationToken(), s.now())
	if err != nil {
		return nil, err
	}

	// Flush all sessions so every device the user is signed in on reads the
	// new Email + EmailVerified, not just the one that reached
	// /verify-email.
	s.lifecycle.UserInfoInvalidated(userInfo.ID.String())
	publishSync(s.broadcaster, userInfo.ID, syncbus.Notification{
		AccountDomains: syncbus.AccountDomainProfile,
	})

	// The verification committed, so a failed projection omits user rather
	// than failing the RPC; the client then reads GetCurrentUser.
	return &leapmuxv1.VerifyEmailResponse{
		User: committedUserProto(ctx, s.store, updatedUser, "email verification"),
		EmailVerification: emailVerificationToProto(reportedVerificationStatus(
			updatedUser, settings.EmailVerificationEffective(s.set.Snapshot(ctx)), s.now())),
	}, nil
}

// ChangePassword sets or replaces the caller's password.
//
// It is reachable in solo mode for an authenticated caller. Local IPC receives
// the synthetic solo identity. A TCP caller without a session uses
// AuthService.SetInitialSoloPassword instead.
func (s *UserService) ChangePassword(ctx context.Context, req *leapmuxv1.ChangePasswordRequest) (*leapmuxv1.ChangePasswordResponse, error) {
	userInfo, err := auth.MustGetUser(ctx)
	if err != nil {
		return nil, err
	}

	if err := validate.ValidatePassword(req.GetNewPassword()); err != nil {
		return nil, wrappedConnectError(connect.CodeInvalidArgument, err)
	}

	// runStepUpMutationTx hashes the new password and commits the write: the
	// admission (an elevated session, or the first-credential rule on an
	// account with nothing to elevate with) runs outside the user-auth
	// transaction, and so does the Argon2 hash, which must not hold the
	// database writer lock. An identity-less shell (no
	// password, no passkeys, no verified email, no OAuth link) may not
	// attach a first password with the session alone -- the same rule the
	// first-passkey path enforces.
	var hashed string
	prepare := func(*store.User) error {
		h, err := password.Hash(req.GetNewPassword())
		if err != nil {
			return wrappedConnectError(connect.CodeInternal, fmt.Errorf("hash password: %w", err))
		}
		hashed = h
		return nil
	}
	// The revocation runs AFTER the commit, and runStepUpMutationTx owns
	// that ordering for all three mutations that need it. The acting
	// credential survives at the new generation, which
	// revokeOtherCredentialsPreservingActingCredential restamped inside the
	// transaction, so the teardown of every older-generation lease and
	// channel cannot reach the surviving session's own live connections.
	//
	// Only the in-process path enforces that restamp-before-revoke ordering.
	// The same-process revocation watcher independently replays the
	// durable user_tokens event and also calls UserRevoked; that replay waits
	// for a publish sweep plus several DB round-trips, so it lands long
	// after this synchronous restamp. If it ever won the race it would tear
	// down the acting session's own connections -- but the session survives
	// durably at the new generation, so the client reconnects with its
	// still-valid cookie and rebuilds its context: a spurious transient
	// disconnect, never a lost revocation or a forced logout.
	if err := s.runStepUpMutationTx(ctx, entryStepUp(userInfo), prepare, func(tx store.Store, user *store.User) (stepUpMutationResult, error) {
		if err := tx.Users().UpdatePassword(ctx, store.UpdateUserPasswordParams{
			PasswordHash: hashed,
			ID:           user.ID,
		}); err != nil {
			return stepUpMutationResult{}, fmt.Errorf("update password: %w", err)
		}
		gen, err := s.revokeOtherCredentialsPreservingActingCredential(ctx, tx, user.ID, userInfo.Credential)
		if err != nil {
			return stepUpMutationResult{}, err
		}
		return stepUpMutationResult{revokeOtherCredentials: true, authGeneration: gen}, nil
	}); err != nil {
		return nil, mapPasskeyConnectError(ctx, err)
	}
	publishSync(s.broadcaster, userInfo.ID, syncbus.Notification{
		AccountDomains: syncbus.AccountDomainProfile,
	})

	return &leapmuxv1.ChangePasswordResponse{
		User: storedUserProto(ctx, s.store, userInfo.ID.String(), "password change"),
	}, nil
}

func (s *UserService) UnlinkOAuthProvider(ctx context.Context, req *leapmuxv1.UnlinkOAuthProviderRequest) (*leapmuxv1.UnlinkOAuthProviderResponse, error) {
	if err := rejectSolo(s.cfg.SoloMode, "provider links"); err != nil {
		return nil, err
	}
	userInfo, err := auth.MustGetUser(ctx)
	if err != nil {
		return nil, err
	}

	providerID := req.GetProviderId()
	if providerID == "" {
		return nil, connect.Errorf(connect.CodeInvalidArgument, "provider_id is required")
	}

	// Detaching a provider removes a login method, and for an OAuth-only
	// account it removes the very factor that account elevates WITH. The
	// last-login-method guard below stops the account from becoming
	// unreachable, but it does not make this reversible: the owner cannot
	// re-attach the link without signing in through it. So this requires the
	// factor first, exactly as a password change does.
	if err := auth.RequireElevation(userInfo, s.now()); err != nil {
		return nil, err
	}

	user, err := s.store.Users().GetByID(ctx, userInfo.ID.String())
	if err != nil {
		return nil, wrappedConnectError(connect.CodeInternal, err)
	}

	links, err := s.store.OAuthUserLinks().ListByUser(ctx, userInfo.ID)
	if err != nil {
		return nil, wrappedConnectError(connect.CodeInternal, err)
	}

	// Verify the user actually has a link to this provider.
	found := false
	for _, link := range links {
		if link.ProviderID == providerID {
			found = true
			break
		}
	}
	if !found {
		return nil, connect.Errorf(connect.CodeNotFound, "no linked account for provider %q", providerID)
	}

	// ONE read of the enabled-provider set, for BOTH runs of the rule below.
	//
	// It runs OUTSIDE the transaction on purpose. RunInUserAuthTransaction
	// takes the SQLite writer lock at the start -- LockUserAuthState is a no-op
	// UPDATE for exactly that -- so a ListAll inside it makes every other
	// writer on the hub queue behind one more round trip. The lock protects
	// the account's own credential rows; it does not protect oauth_providers,
	// which only the administrator verbs write and none of them takes this
	// lock. So reading the set before the lock reads the same set.
	//
	// The RULE itself still re-runs under the lock, against the locked row
	// and the locked link list. That is the TOCTOU guard, and it stays.
	//
	// It runs UNCONDITIONALLY, although the rule returns before it reads the
	// map for an account that holds a password. One small read on a rare verb
	// gives one snapshot that both runs share. Reading it only for a
	// passwordless peek would leave the locked run with a nil map whenever
	// the two rows disagree, and a nil map counts every link as disabled --
	// a refusal the account did not earn.
	enabled, err := enabledProviderIDs(ctx, s.store)
	if err != nil {
		return nil, err
	}

	// The same rule the transaction below re-runs under the lock. Here it
	// answers the ordinary caller early, from reads it already holds, rather
	// than opening a transaction to refuse.
	if err := assertRemovingTheLinkLeavesALoginMethod(ctx, s.store, user, links, enabled, providerID); err != nil {
		return nil, err
	}

	rowUID, mintErr := mintRowUserID(user.ID)
	if mintErr != nil {
		return nil, mintErr
	}
	// The rule and the write run in ONE user-auth transaction, and this
	// re-reads the acting authority inside it.
	//
	// Two races close at once. The rule above reads its link list before the
	// lock, so two concurrent requests each detaching one of the account's
	// last two providers both passed it and the account kept no
	// login method at all. And the gate read the elevation that admitted this
	// request from a cached UserInfo, so an administrator's revoke could be
	// seconds old -- detaching a linked provider removes a recovery identity
	// the owner cannot re-attach, which is why the window guards it.
	if err := s.store.RunInUserAuthTransaction(ctx, userInfo.ID, func(tx store.Store) error {
		// ONE read of the locked row, shared by both rules below. The actor
		// and the owner are the same account here -- this RPC only ever
		// detaches the caller's own link -- so a second read would fetch the
		// same row while holding the writer lock.
		lockedUser, err := tx.Users().GetByID(ctx, user.ID)
		if err != nil {
			return wrappedConnectError(connect.CodeInternal, err)
		}
		if err := refuseIfActingAuthorityMovedFrom(ctx, tx, lockedUser, userInfo, s.now()); err != nil {
			return err
		}
		lockedLinks, err := tx.OAuthUserLinks().ListByUser(ctx, userInfo.ID)
		if err != nil {
			return wrappedConnectError(connect.CodeInternal, err)
		}
		if err := assertRemovingTheLinkLeavesALoginMethod(ctx, tx, lockedUser, lockedLinks, enabled, providerID); err != nil {
			return err
		}
		if err := tx.OAuthUserLinks().Delete(ctx, store.DeleteOAuthUserLinkParams{
			UserID:     rowUID,
			ProviderID: providerID,
		}); err != nil {
			return wrappedConnectError(connect.CodeInternal, err)
		}
		return nil
	}); err != nil {
		return nil, err
	}

	slideElevation(ctx, s.store, userInfo, s.now())
	publishSync(s.broadcaster, userInfo.ID, syncbus.Notification{
		AccountDomains: syncbus.AccountDomainProfile,
	})
	return &leapmuxv1.UnlinkOAuthProviderResponse{
		User: storedUserProto(ctx, s.store, user.ID, "provider unlink"),
	}, nil
}

// enabledProviderIDs reports whether each configured OAuth provider is
// currently enabled.
//
// ListAll is acceptable here for the reason GetCurrentUser gives for its own
// use of it: the number of configured providers is typically in the single
// digits, and adding a GetByIDs method to every backend is not worth the
// complexity.
func enabledProviderIDs(ctx context.Context, st store.Store) (map[string]bool, error) {
	rows, err := st.OAuthProviders().ListAll(ctx)
	if err != nil {
		return nil, wrappedConnectError(connect.CodeInternal,
			fmt.Errorf("list the configured OAuth providers: %w", err))
	}
	enabled := make(map[string]bool, len(rows))
	for _, row := range rows {
		enabled[row.ID] = row.Enabled
	}
	return enabled, nil
}

// assertRemovingTheLinkLeavesALoginMethod refuses an unlink that would leave
// the account with no way to sign in.
//
// A passkey is a login method like a password, so either one keeps the unlink
// allowed, and so does a second linked provider.
//
// It counts what would REMAIN rather than how many links exist. The rule is
// about the account AFTER the unlink, and "one link total" only happens to
// mean the same thing while the request specifies a link the account holds --
// which the locked re-run cannot assume, because the pre-lock check that
// established it ran against an older list.
//
// A link whose provider an administrator DISABLED is not a login method, and
// does not count. Nothing behind it works: loadEnabledProvider answers 403
// "provider disabled" at the login leg, the re-authentication leg and the
// callback alike. Counting it let an account with no password, no passkey and
// two links -- one live, one disabled -- remove the live one and become
// permanently unreachable, which is the exact outcome this refuses.
//
// It TAKES the link list rather than reading one, so the caller decides which
// snapshot the rule runs against: the pre-lock peek answers an ordinary
// refusal early, and the re-run inside the transaction is the one that
// decides.
//
// It TAKES the enabled-provider set for a different reason. That set is
// hub-wide state the user-auth lock does not protect, so both runs read one
// map that the caller fetched before the lock. Reading it here ran ListAll a
// second time while the request held the writer lock, for an answer the first
// read already had. The passkey COUNT below stays inside, because the lock DOES
// protect the account's passkeys, and the locked run must see them.
func assertRemovingTheLinkLeavesALoginMethod(
	ctx context.Context,
	st store.Store,
	user *store.User,
	links []store.OAuthUserLink,
	enabled map[string]bool,
	providerID string,
) error {
	if user.FirstCredentialExempt {
		return nil
	}
	remaining := 0
	for _, link := range links {
		if link.ProviderID != providerID && enabled[link.ProviderID] {
			remaining++
		}
	}
	if remaining > 0 {
		return nil
	}
	passkeys, err := st.PasskeyCredentials().CountByUser(ctx, user.ID)
	if err != nil {
		return wrappedConnectError(connect.CodeInternal, err)
	}
	if passkeys > 0 {
		return nil
	}
	return connect.Errorf(connect.CodeFailedPrecondition,
		// "unlink", the word the button, the RPC and the docs all use. One
		// term per concept: a second word for this action would read as a
		// second action.
		"cannot unlink your only login method; set a password first")
}

// userSettingValueToProto assembles one account setting's wire value from
// the raw blob document: value_json is the stored sub-document verbatim,
// effective_json the decoded value (which degrades a bad sub-document to
// the key's default), customized whether a sub-document exists at all.
func userSettingValueToProto(key string, raw json.RawMessage, decoded any, customized bool) *leapmuxv1.SettingValue {
	v := &leapmuxv1.SettingValue{
		Key:           key,
		EffectiveJson: marshalSettingJSON(decoded),
		Customized:    customized,
	}
	if customized {
		v.ValueJson = string(raw)
	}
	return v
}

// userSettingValue reads one key's current state from the blob. A key the
// registry does not know resolves to the zero state, which is what the
// caller's own unknown-key refusal already reported.
func userSettingValue(prefsJSON, key string) *leapmuxv1.SettingValue {
	state, _ := usersettings.Default.State(prefsJSON, key)
	return userSettingValueToProto(key, state.Raw, state.Value, state.Customized)
}

// A browser request can reach the hub with a new session cookie before the
// browser adopts that account locally.
func settingsUser(ctx context.Context, expectedUserID string) (*auth.UserInfo, error) {
	user, err := auth.MustGetUser(ctx)
	if err != nil {
		return nil, err
	}
	if expectedUserID != "" && user.ID.String() != expectedUserID {
		return nil, connect.NewError(connect.CodeFailedPrecondition, "the signed-in account changed")
	}
	return user, nil
}

func (s *UserService) ListUserSettings(ctx context.Context, req *leapmuxv1.ListUserSettingsRequest) (*leapmuxv1.ListUserSettingsResponse, error) {
	userInfo, err := settingsUser(ctx, req.GetExpectedUserId())
	if err != nil {
		return nil, err
	}

	prefs, err := s.store.Users().GetPrefs(ctx, userInfo.ID.String())
	if err != nil {
		// The same classification the write path uses. GetPrefs filters
		// `deleted_at IS NULL`, so a user soft-deleted while a session is
		// still live answers ErrNotFound — an ordinary deleted-account
		// condition, and it must not read as a hub fault on the read path
		// while the write path calls it NotFound.
		return nil, storeConnectError(err, "read preferences")
	}
	// One pass over the blob for every key. Resolving each key on its own
	// re-parsed the whole document once per key.
	states := usersettings.Default.States(prefs)

	descrs := make([]*leapmuxv1.SettingDescriptor, 0)
	vals := make([]*leapmuxv1.SettingValue, 0)
	for _, d := range usersettings.Default.Descriptors() {
		name := d.Name()
		state := states[name]
		descrs = append(descrs, settingDescriptorToProto(d))
		vals = append(vals, userSettingValueToProto(name, state.Raw, state.Value, state.Customized))
	}
	return &leapmuxv1.ListUserSettingsResponse{
		Descriptors: descrs,
		Values:      vals,
	}, nil
}

// mutateUserPrefs runs one key-scoped mutation over the caller's prefs
// blob and answers with the key's new wire value.
//
// ONE transaction, row locked: read the blob, apply the mutation to the
// one key, write the whole blob back. The lock is what makes concurrent
// updates to different keys (two tabs, two devices) both survive. Update
// and Reset share it so a third mutation cannot arrive with a weaker lock
// or a missing error branch.
func (s *UserService) mutateUserPrefs(
	ctx context.Context,
	expectedUserID, key, clientID string,
	clientSeq uint64,
	mutate func(prefs string) (string, error),
) (*leapmuxv1.SettingValue, error) {
	userInfo, err := settingsUser(ctx, expectedUserID)
	if err != nil {
		return nil, err
	}
	if key == "" {
		return nil, connect.NewError(connect.CodeInvalidArgument, "key is required")
	}
	if err := validateSyncClientMeta(clientID, clientSeq); err != nil {
		return nil, err
	}

	var updated string
	var rev uint64
	err = s.store.RunInTransaction(ctx, func(tx store.Store) error {
		nextRev, err := tx.UserSync().EnsureAndBumpRev(ctx, userInfo.ID)
		if err != nil {
			return err
		}
		prefs, err := tx.Users().GetPrefsForUpdate(ctx, userInfo.ID.String())
		if err != nil {
			return err
		}
		next, err := mutate(prefs)
		if err != nil {
			return err
		}
		if err := tx.Users().UpdatePrefs(ctx, store.UpdateUserPrefsParams{
			Prefs: next,
			ID:    userInfo.ID.String(),
		}); err != nil {
			return err
		}
		if err := upsertSyncClientAck(ctx, tx, userInfo.ID, clientID, clientSeq); err != nil {
			return err
		}
		updated = next
		rev = nextRev
		return nil
	})
	if err != nil {
		var invalid *settings.InvalidError
		if errors.As(err, &invalid) {
			return nil, wrappedConnectError(connect.CodeInvalidArgument, invalid)
		}
		// Stored corruption, not caller input: say so rather than blaming
		// the request or answering with a bare 500.
		if errors.Is(err, usersettings.ErrMalformedBlob) {
			return nil, wrappedConnectError(connect.CodeFailedPrecondition, fmt.Errorf("stored preferences are malformed; contact support: %w", err))
		}
		// The store's own sentinels classify the same way here as on the
		// admin surface. A user soft-deleted while a session is still live
		// makes GetPrefsForUpdate answer ErrNotFound, which is an ordinary
		// deleted-account condition and not a hub fault.
		return nil, storeConnectError(err, "update preferences")
	}
	publishSync(s.broadcaster, userInfo.ID, syncbus.Notification{
		Rev:             rev,
		Domains:         syncbus.DomainUserSettings,
		OriginClientID:  clientID,
		OriginClientSeq: clientSeq,
	})
	return userSettingValue(updated, key), nil
}

func (s *UserService) UpdateUserSetting(ctx context.Context, req *leapmuxv1.UpdateUserSettingRequest) (*leapmuxv1.UpdateUserSettingResponse, error) {
	key := req.GetKey()
	value, err := s.mutateUserPrefs(ctx, req.GetExpectedUserId(), key, req.GetClientId(), req.GetClientSeq(), func(prefs string) (string, error) {
		return usersettings.Default.ApplyPartial(prefs, key, json.RawMessage(req.GetPartialJson()))
	})
	if err != nil {
		return nil, err
	}
	return &leapmuxv1.UpdateUserSettingResponse{Value: value}, nil
}

func (s *UserService) ResetUserSetting(ctx context.Context, req *leapmuxv1.ResetUserSettingRequest) (*leapmuxv1.ResetUserSettingResponse, error) {
	key := req.GetKey()
	value, err := s.mutateUserPrefs(ctx, req.GetExpectedUserId(), key, req.GetClientId(), req.GetClientSeq(), func(prefs string) (string, error) {
		return usersettings.Default.Reset(prefs, key)
	})
	if err != nil {
		return nil, err
	}
	return &leapmuxv1.ResetUserSettingResponse{Value: value}, nil
}
