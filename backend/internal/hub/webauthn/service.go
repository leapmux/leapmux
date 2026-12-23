package webauthn

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/go-webauthn/webauthn/protocol"
	gowebauthn "github.com/go-webauthn/webauthn/webauthn"

	"github.com/leapmux/leapmux/internal/hub/store"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/internal/util/userid"
)

const (
	// CeremonyTTL is how long one WebAuthn ceremony stays valid, from the
	// Begin that mints its session to the Finish that consumes it. It is
	// exported because a step-up window outside this package must outlast a
	// whole ceremony: a window shorter than one ceremony expires while a
	// ceremony the hub still accepts is on screen, and the user answers the
	// biometric prompt only to have the mutation refuse.
	CeremonyTTL = 5 * time.Minute
)

// SignupDraft holds pending account fields during a passkey signup ceremony.
// BeginSignUp allocates UserID and reuses it as the WebAuthn user handle and
// the users row primary key, so the user handle of a later sign-in identifies
// the account.
type SignupDraft struct {
	UserID      string
	Username    string
	Email       string
	DisplayName string
}

// Service orchestrates WebAuthn ceremonies with in-memory session storage and
// encrypted durable credential storage.
type Service struct {
	w        *gowebauthn.WebAuthn
	rp       RPConfig
	store    store.Store
	sessions *SessionStore
}

// NewService constructs a WebAuthn service from RP config, a store, and an
// in-memory ceremony session store.
func NewService(rp RPConfig, st store.Store, sessions *SessionStore) (*Service, error) {
	w, err := newGoWebAuthn(rp)
	if err != nil {
		return nil, fmt.Errorf("create webauthn: %w", err)
	}
	if sessions == nil {
		sessions = NewSessionStore()
	}
	return &Service{w: w, rp: rp, store: st, sessions: sessions}, nil
}

// newGoWebAuthn builds the hub's one go-webauthn instance from RPConfig, so
// the relying-party parameters have a single home.
//
// It takes the RP ID from rp.RPID and nowhere else. A separate rpID parameter
// beside a struct that already carries one lets a caller pass two values that
// disagree, and the ceremony would then run under one while the rest of the
// parameters described the other.
//
// Building from a fresh literal is also what keeps the library's own
// validation running. gowebauthn.Config carries an unexported `validated`
// flag that New() sets on success, and a struct copy carries that flag with
// it -- so New() on a COPY short-circuits and never checks the RP ID it
// holds. A fresh literal leaves the flag false, which is what rejects an RP
// ID that is not a valid domain string.
//
// AuthenticatorSelection applies to every registration, so each new passkey is
// discoverable: the authenticator stores it with the user handle, and the browser can
// offer it without a list of credential IDs. A sign-in depends on that, because it
// starts without an account; see BeginLogin. RequireResidentKey states the same for a browser
// that does not know ResidentKey.
func newGoWebAuthn(rp RPConfig) (*gowebauthn.WebAuthn, error) {
	return gowebauthn.New(&gowebauthn.Config{
		RPID:          rp.RPID,
		RPDisplayName: rp.RPDisplayName,
		RPOrigins:     rp.RPOrigins,
		AuthenticatorSelection: protocol.AuthenticatorSelection{
			ResidentKey:        protocol.ResidentKeyRequirementRequired,
			RequireResidentKey: protocol.ResidentKeyRequired(),
			UserVerification:   protocol.VerificationRequired,
		},
	})
}

// BeginSignUp starts a passkey-only signup ceremony. origin is the browser
// origin of the request; it must be one the hub allows.
func (s *Service) BeginSignUp(_ context.Context, draft SignupDraft, origin string) (sessionID string, optionsJSON string, err error) {
	// BeginSignUp allocates the user id HERE, and discards a value the caller
	// put in the draft. It becomes the WebAuthn user handle and then, at Finish,
	// the users row primary key -- so a caller-chosen value chooses a new
	// account's primary key. Overwriting unconditionally makes that mistake
	// impossible instead of merely unmade: today's one caller leaves the
	// field empty, and the next one cannot get it wrong.
	draft.UserID = id.Generate()
	if err = s.CheckOrigin(origin); err != nil {
		return "", "", err
	}
	waUser := &user{
		id:          userIDBytes(draft.UserID),
		name:        draft.Username,
		displayName: draft.DisplayName,
	}
	creation, session, err := s.w.BeginRegistration(waUser)
	if err != nil {
		return "", "", fmt.Errorf("begin registration: %w", err)
	}
	sessionID, optionsJSON, err = s.persistSession(KindSignup, "", 0, draft, "", session, creation)
	return sessionID, optionsJSON, err
}

// BeginLogin starts a passkey sign-in for a caller that the hub does not know yet. It
// reads no account, and it takes no username that it could read one from. So the
// options tell nobody which accounts exist, or which of them have a passkey. They list
// no credential IDs, and the browser offers each passkey that it holds for this
// relying party.
func (s *Service) BeginLogin(origin string) (sessionID string, optionsJSON string, err error) {
	if err = s.CheckOrigin(origin); err != nil {
		return "", "", err
	}
	assertion, session, err := s.w.BeginDiscoverableLogin()
	if err != nil {
		return "", "", fmt.Errorf("begin login: %w", err)
	}
	return s.persistSession(KindLogin, "", 0, SignupDraft{}, "", session, assertion)
}

// FinishLogin validates a passkey assertion and returns the user that it
// authenticates, plus the exact stored credential that proved it.
//
// A caller without an account reaches this, so every passkey that the hub refuses
// returns ErrCeremonyInvalid or ErrAssertionRejected. The text behind the sentinel is
// for the log. It must not reach the caller, because it tells which passkeys the hub
// knows.
func (s *Service) FinishLogin(ctx context.Context, sessionID, credentialJSON string) (*store.User, VerifiedCredentialIdentity, error) {
	_, sessionData, err := s.consumeCeremonySession(sessionID, KindLogin, "")
	if err != nil {
		return nil, VerifiedCredentialIdentity{}, err
	}
	parsed, err := parseAssertion(credentialJSON)
	if err != nil {
		return nil, VerifiedCredentialIdentity{}, err
	}
	var owner *user
	var ownerErr error
	_, cred, err := s.w.ValidatePasskeyLogin(func(credentialID, userHandle []byte) (gowebauthn.User, error) {
		if owner, ownerErr = s.loadLoginUser(ctx, credentialID, userHandle); ownerErr != nil {
			return nil, ownerErr
		}
		return owner, nil
	}, *sessionData, parsed)
	if ownerErr != nil {
		// The library reports this error as a rejected assertion. It can be a failure of
		// the store.
		return nil, VerifiedCredentialIdentity{}, ownerErr
	}
	if err != nil {
		return nil, VerifiedCredentialIdentity{}, fmt.Errorf("%w: %w", ErrAssertionRejected, err)
	}
	identity, err := s.acceptAssertion(ctx, owner, cred)
	if err != nil {
		return nil, VerifiedCredentialIdentity{}, err
	}
	return owner.source, identity, nil
}

// loadLoginUser returns the account of a sign-in with the one passkey that the
// assertion identifies. The user handle selects the account and the credential ID
// selects the passkey, and the two must belong together.
//
// It makes both reads before it decides, so every refusal costs the same store calls,
// and its time does not tell which of the two the hub knows.
func (s *Service) loadLoginUser(ctx context.Context, credentialID, userHandle []byte) (*user, error) {
	userID := string(userHandle)
	if !id.IsGenerated(userID) {
		// PostgreSQL fails a read with text that is not UTF-8, which is no refusal.
		return nil, fmt.Errorf("%w: the user handle is not a user ID", ErrAssertionRejected)
	}
	credential, credentialErr := s.store.PasskeyCredentials().GetByCredentialID(ctx, credentialID)
	account, accountErr := s.store.Users().GetByID(ctx, userID)
	for _, err := range []error{credentialErr, accountErr} {
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			return nil, fmt.Errorf("load the account of a passkey: %w", err)
		}
	}
	switch {
	case credentialErr != nil:
		return nil, fmt.Errorf("%w: unknown credential", ErrAssertionRejected)
	case accountErr != nil:
		return nil, fmt.Errorf("%w: unknown account", ErrAssertionRejected)
	case credential.UserID != account.ID:
		return nil, fmt.Errorf("%w: the credential belongs to another account", ErrAssertionRejected)
	}
	return newUser(account, []store.PasskeyCredential{*credential}), nil
}

// CheckOrigin refuses an origin the hub does not serve, without starting
// a ceremony or touching the store. Every Begin runs it before any
// interactive work, and recovery Begin runs it before it charges the
// attempt budget.
func (s *Service) CheckOrigin(origin string) error {
	if !s.rp.AllowsOrigin(origin) {
		return fmt.Errorf("%w: %q", ErrOriginNotAllowed, origin)
	}
	return nil
}

func parseAssertion(credentialJSON string) (*protocol.ParsedCredentialAssertionData, error) {
	parsed, err := protocol.ParseCredentialRequestResponseBody(strings.NewReader(credentialJSON))
	if err != nil {
		return nil, fmt.Errorf("%w: parse: %w", ErrAssertionRejected, err)
	}
	return parsed, nil
}

// acceptAssertion ends the assertion pipeline that sign-in and elevation share, after
// the library verified the assertion of cred: it rejects a clone warning, stores the
// sign count, and returns the exact stored registration.
//
// The sign-in then mints a session. The elevation checks the registration under its
// grant lock, and stamps the existing session row.
func (s *Service) acceptAssertion(ctx context.Context, owner *user, cred *gowebauthn.Credential) (VerifiedCredentialIdentity, error) {
	if err := RejectIfCloneWarning(cred); err != nil {
		return VerifiedCredentialIdentity{}, err
	}
	if err := s.applySignCountUpdate(ctx, cred.ID, owner.source.ID, int64(cred.Authenticator.SignCount), time.Now().UTC()); err != nil {
		return VerifiedCredentialIdentity{}, err
	}
	rowID := owner.credentialRowIDs[string(cred.ID)]
	if rowID == "" {
		return VerifiedCredentialIdentity{}, errors.New("verified credential has no stored identity")
	}
	return VerifiedCredentialIdentity{RowID: rowID, CredentialID: bytes.Clone(cred.ID)}, nil
}

// FinishedSignUpCredential is the credential material a finish call returns
// for the caller to commit inside its own transaction.
type FinishedSignUpCredential struct {
	CredentialID   []byte
	PublicKey      []byte
	SignCount      int64
	AAGUID         []byte
	BackupEligible bool
	BackupState    bool
	Transports     string
}

// FinishSignUp validates attestation and returns the signup draft plus credential data.
func (s *Service) FinishSignUp(_ context.Context, sessionID, credentialJSON string) (SignupDraft, FinishedSignUpCredential, error) {
	var zero FinishedSignUpCredential
	sess, sessionData, err := s.consumeCeremonySession(sessionID, KindSignup, "")
	if err != nil {
		return SignupDraft{}, zero, err
	}
	draft := sess.SignupDraft
	if draft.UserID == "" {
		return SignupDraft{}, zero, fmt.Errorf("signup draft missing user id")
	}
	waUser := &user{
		id:          sessionData.UserID,
		name:        draft.Username,
		displayName: draft.DisplayName,
	}
	if !bytes.Equal(waUser.id, userIDBytes(draft.UserID)) {
		return SignupDraft{}, zero, fmt.Errorf("signup draft user id mismatch")
	}
	finished, err := verifyAttestation(s.w, waUser, *sessionData, credentialJSON)
	if err != nil {
		return SignupDraft{}, zero, err
	}
	return draft, finished, nil
}

// BeginRegistration starts adding a passkey to an authenticated account.
func (s *Service) BeginRegistration(ctx context.Context, userID, origin string) (sessionID string, optionsJSON string, err error) {
	return s.beginRegistration(ctx, KindRegister, userID, origin, true, "")
}

// VerifyRegistration consumes the ceremony session and validates the
// attestation, WITHOUT writing the credential. It is the half that needs no
// transaction, so a caller that must write inside one can keep this work
// outside it.
//
// That split is not cosmetic on SQLite, which has a single writer lock:
// this runs a keystore decrypt per existing credential plus a JSON, base64,
// and CBOR parse of a caller-supplied body capped only at the 4 MiB request
// limit. Holding the writer lock for all of that queues every other write
// on the hub behind one registration. The ceremony consume runs in memory
// under SessionStore's mutex, so it does not need to share the caller's
// transaction either -- only the credential INSERT does.
//
// FinishSignUp and CompleteAccountRecoveryPassword already order their expensive work
// this way; this is the same shape for the registration path.
func (s *Service) VerifyRegistration(ctx context.Context, userID, sessionID, credentialJSON string) (FinishedSignUpCredential, error) {
	_, cred, err := s.verifyRegistration(ctx, sessionID, KindRegister, userID, "", credentialJSON)
	return cred, err
}

// BeginRecoveryRegistration starts a passkey registration on an existing
// account WITHOUT a signed-in session: the account-recovery token the
// service layer already validated replaces the session as the ceremony's
// authorization. Unlike BeginRegistration it sends no credential
// exclusions -- the existing passkeys are revoked by the completion this
// ceremony feeds, and their descriptors are not the link-bearer's to read.
// It also loads no existing credentials: those rows are about to be
// deleted, and an undecryptable one must not block the flow that replaces
// them. tokenHash is the hash Begin charged; Finish must present it.
func (s *Service) BeginRecoveryRegistration(ctx context.Context, userID, origin, tokenHash string) (sessionID string, optionsJSON string, err error) {
	if tokenHash == "" {
		return "", "", fmt.Errorf("recovery ceremony requires a token hash")
	}
	return s.beginRegistration(ctx, KindRecovery, userID, origin, false, tokenHash)
}

// VerifyRecoveryRegistration is VerifyRegistration's recovery twin: it
// consumes the KindRecovery ceremony session and validates the attestation
// without writing, so the caller can run the recovery completion and the
// credential INSERT in one transaction. It derives the user from the
// session row (the Begin that minted it resolved the account through the
// recovery token), and returns that user id so the caller's completion can
// target the same row. expectedTokenHash must match the hash Begin stored
// in the session; a reminted link cannot spend a ceremony minted under
// the previous token. A mismatch refuses BEFORE the session is consumed.
func (s *Service) VerifyRecoveryRegistration(ctx context.Context, sessionID, credentialJSON, expectedTokenHash string) (string, FinishedSignUpCredential, error) {
	if expectedTokenHash == "" {
		return "", FinishedSignUpCredential{}, fmt.Errorf("%w: recovery token required", ErrCeremonyInvalid)
	}
	return s.verifyRegistration(ctx, sessionID, KindRecovery, "", expectedTokenHash, credentialJSON)
}

// beginRegistration is the shared begin path for KindRegister and
// KindRecovery. excludeExisting loads the credential list and sends
// WebAuthn exclusions; recovery omits both.
func (s *Service) beginRegistration(ctx context.Context, kind Kind, userID, origin string, excludeExisting bool, tokenHash string) (sessionID, optionsJSON string, err error) {
	if err = s.CheckOrigin(origin); err != nil {
		return "", "", err
	}
	var waUser *user
	if excludeExisting {
		waUser, _, err = s.loadUser(ctx, userID)
	} else {
		waUser, err = s.loadUserIdentity(ctx, userID)
	}
	if err != nil {
		return "", "", err
	}
	var beginOpts []gowebauthn.RegistrationOption
	if excludeExisting {
		beginOpts = append(beginOpts, gowebauthn.WithExclusions(gowebauthn.Credentials(waUser.credentials).CredentialDescriptors()))
	}
	creation, session, err := s.w.BeginRegistration(waUser, beginOpts...)
	if err != nil {
		return "", "", fmt.Errorf("begin registration: %w", err)
	}
	sessionID, optionsJSON, err = s.persistSession(kind, userID, waUser.source.AuthGeneration, SignupDraft{}, tokenHash, session, creation)
	return sessionID, optionsJSON, err
}

// verifyRegistration consumes a registration ceremony and validates the
// attestation against an identity-only user (CreateCredential compares
// only WebAuthnID). An empty expectedUserID derives the owner from the
// ceremony session. expectedTokenHash is the recovery bind; empty skips it.
func (s *Service) verifyRegistration(ctx context.Context, sessionID string, wantKind Kind, expectedUserID, expectedTokenHash, credentialJSON string) (string, FinishedSignUpCredential, error) {
	sess, sessionData, err := s.consumeCeremonySession(sessionID, wantKind, expectedTokenHash)
	if err != nil {
		return "", FinishedSignUpCredential{}, err
	}
	sessUserID := sess.UserID.String()
	userID := expectedUserID
	if userID == "" {
		if sessUserID == "" {
			return "", FinishedSignUpCredential{}, fmt.Errorf("%w: missing user", ErrCeremonyInvalid)
		}
		userID = sessUserID
	} else if sessUserID != expectedUserID {
		return "", FinishedSignUpCredential{}, fmt.Errorf("%w: owner mismatch", ErrCeremonyInvalid)
	}
	waUser, err := s.loadUserIdentity(ctx, userID)
	if err != nil {
		return "", FinishedSignUpCredential{}, err
	}
	if waUser.source.AuthGeneration != sess.UserAuthGeneration {
		return "", FinishedSignUpCredential{}, fmt.Errorf("%w: user auth generation changed", ErrCeremonyInvalid)
	}
	cred, err := verifyAttestation(s.w, waUser, *sessionData, credentialJSON)
	if err != nil {
		return "", FinishedSignUpCredential{}, err
	}
	return userID, cred, nil
}

// BeginElevation starts a passkey assertion for step-up authentication. The session
// identifies the account, so the options list the passkeys of that account, and the
// browser offers no other one.
func (s *Service) BeginElevation(ctx context.Context, userID, origin string) (sessionID string, optionsJSON string, err error) {
	if err = s.CheckOrigin(origin); err != nil {
		return "", "", err
	}
	waUser, count, err := s.loadUser(ctx, userID)
	if err != nil {
		return "", "", err
	}
	if count == 0 {
		return "", "", ErrNoPasskeys
	}
	assertion, session, err := s.w.BeginLogin(waUser)
	if err != nil {
		return "", "", fmt.Errorf("begin elevation: %w", err)
	}
	return s.persistSession(KindElevation, userID, waUser.source.AuthGeneration, SignupDraft{}, "", session, assertion)
}

// VerifiedCredentialIdentity identifies the exact stored registration that
// verified an assertion. RowID distinguishes deletion and registration again
// with the same authenticator CredentialID. Both values are request evidence.
type VerifiedCredentialIdentity struct {
	RowID        string
	CredentialID []byte
}

// FinishElevation validates the step-up assertion and returns its exact
// registration identity. The caller checks that identity under its grant lock
// and stamps the existing session. The identity carries no separate lifetime,
// elevation state or consume operation.
func (s *Service) FinishElevation(ctx context.Context, userID, sessionID, credentialJSON string) (VerifiedCredentialIdentity, error) {
	sess, sessionData, err := s.consumeCeremonySession(sessionID, KindElevation, "")
	if err != nil {
		return VerifiedCredentialIdentity{}, err
	}
	if !sess.UserID.Matches(userID) {
		return VerifiedCredentialIdentity{}, fmt.Errorf("%w: session owner mismatch", ErrCeremonyInvalid)
	}
	owner, _, err := s.loadUser(ctx, userID)
	if err != nil {
		return VerifiedCredentialIdentity{}, err
	}
	if owner.source.AuthGeneration != sess.UserAuthGeneration {
		return VerifiedCredentialIdentity{}, fmt.Errorf("%w: user auth generation changed", ErrCeremonyInvalid)
	}
	parsed, err := parseAssertion(credentialJSON)
	if err != nil {
		return VerifiedCredentialIdentity{}, err
	}
	cred, err := s.w.ValidateLogin(owner, *sessionData, parsed)
	if err != nil {
		return VerifiedCredentialIdentity{}, fmt.Errorf("%w: %w", ErrAssertionRejected, err)
	}
	return s.acceptAssertion(ctx, owner, cred)
}

// StoreCredential persists a passkey credential row through the given store,
// so a caller that commits inside a transaction writes the row in that same
// transaction. It returns the persisted row, built from the same values it
// wrote, so the credential-to-row mapping has one home.
func (s *Service) StoreCredential(ctx context.Context, st store.Store, rowID, userID string, cred FinishedSignUpCredential, friendlyName string) (*store.PasskeyCredential, error) {
	// The default lives at the WRITE, not at one caller: every path that
	// stores a credential gets it, and a row with an empty name renders as
	// a blank entry in the settings list.
	if friendlyName == "" {
		friendlyName = "Passkey"
	}
	now := time.Now().UTC()
	if err := st.PasskeyCredentials().Create(ctx, store.CreatePasskeyCredentialParams{
		ID:             rowID,
		UserID:         userID,
		CredentialID:   cred.CredentialID,
		PublicKey:      cred.PublicKey,
		SignCount:      cred.SignCount,
		AAGUID:         cred.AAGUID,
		BackupEligible: cred.BackupEligible,
		BackupState:    cred.BackupState,
		Transports:     cred.Transports,
		FriendlyName:   friendlyName,
		CreatedAt:      now,
	}); err != nil {
		return nil, err
	}
	return &store.PasskeyCredential{
		ID:             rowID,
		UserID:         userID,
		CredentialID:   cred.CredentialID,
		SignCount:      cred.SignCount,
		AAGUID:         cred.AAGUID,
		BackupEligible: cred.BackupEligible,
		BackupState:    cred.BackupState,
		Transports:     cred.Transports,
		FriendlyName:   friendlyName,
		CreatedAt:      now,
	}, nil
}

// verifyAttestation parses an attestation response, validates it against the
// ceremony session, and assembles the finished credential material shared by
// signup and registration finishes.
func verifyAttestation(w *gowebauthn.WebAuthn, waUser *user, sessionData gowebauthn.SessionData, credentialJSON string) (FinishedSignUpCredential, error) {
	parsed, err := protocol.ParseCredentialCreationResponseBody(strings.NewReader(credentialJSON))
	if err != nil {
		return FinishedSignUpCredential{}, fmt.Errorf("%w: parse: %w", ErrAssertionRejected, err)
	}
	cred, err := w.CreateCredential(waUser, sessionData, parsed)
	if err != nil {
		return FinishedSignUpCredential{}, fmt.Errorf("%w: %w", ErrAssertionRejected, err)
	}
	transports, err := json.Marshal(cred.Transport)
	if err != nil {
		return FinishedSignUpCredential{}, fmt.Errorf("marshal transports: %w", err)
	}
	return FinishedSignUpCredential{
		CredentialID:   cred.ID,
		PublicKey:      cred.PublicKey,
		SignCount:      int64(cred.Authenticator.SignCount),
		AAGUID:         cred.Authenticator.AAGUID,
		BackupEligible: cred.Flags.BackupEligible,
		BackupState:    cred.Flags.BackupState,
		Transports:     string(transports),
	}, nil
}

func (s *Service) persistSession(kind Kind, userID string, userAuthGeneration int64, draft SignupDraft, tokenHash string, session *gowebauthn.SessionData, options any) (sessionID, optionsJSON string, err error) {
	// userID is empty for the two kinds that a caller without an account starts:
	// sign-in and sign-up. SessionStore.Create limits both classes, so repeated
	// Begin calls cannot accumulate entries.
	sessionID = id.Generate()
	var uid userid.UserID
	if userID != "" {
		var ok bool
		uid, ok = userid.New(userID)
		if !ok {
			return "", "", fmt.Errorf("store session: invalid user id")
		}
	}
	now := time.Now().UTC()
	if err := s.sessions.Create(CeremonySession{
		ID:                 sessionID,
		Kind:               kind,
		UserID:             uid,
		UserAuthGeneration: userAuthGeneration,
		SessionData:        session,
		SignupDraft:        draft,
		TokenHash:          tokenHash,
		ExpiresAt:          now.Add(CeremonyTTL),
		CreatedAt:          now,
	}); err != nil {
		return "", "", fmt.Errorf("store session: %w", err)
	}
	optionsJSON, err = marshalOptions(options)
	if err != nil {
		return "", "", err
	}
	return sessionID, optionsJSON, nil
}

func marshalOptions(v any) (string, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return "", fmt.Errorf("marshal options: %w", err)
	}
	return string(b), nil
}

// consumeCeremonySession atomically validates and deletes a ceremony session so
// a second Finish call cannot reuse the same assertion or attestation.
func (s *Service) consumeCeremonySession(sessionID string, wantKind Kind, expectedTokenHash string) (*CeremonySession, *gowebauthn.SessionData, error) {
	sess, err := s.sessions.Consume(sessionID, wantKind, expectedTokenHash, time.Now().UTC())
	if err != nil {
		return nil, nil, err
	}
	return sess, sess.SessionData, nil
}

// RPID returns the default relying-party ID for this hub.
func (s *Service) RPID() string {
	return s.rp.RPID
}

// loadUser loads the user row and its passkey credentials, and reports how
// many credentials it found.
func (s *Service) loadUser(ctx context.Context, userID string) (*user, int64, error) {
	u, err := s.store.Users().GetByID(ctx, userID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return nil, 0, fmt.Errorf("user not found")
		}
		return nil, 0, fmt.Errorf("load user: %w", err)
	}
	creds, err := s.store.PasskeyCredentials().ListByUser(ctx, userID)
	if err != nil {
		return nil, 0, fmt.Errorf("list passkeys: %w", err)
	}
	return newUser(u, creds), int64(len(creds)), nil
}

// loadUserIdentity loads the user row with no credential list. Recovery
// registration uses it because the existing passkeys are revoked at
// completion and their ciphertext is not needed to mint or verify an
// attestation (CreateCredential compares WebAuthnID only). Authenticated
// registration still uses loadUser so it can send exclusions.
func (s *Service) loadUserIdentity(ctx context.Context, userID string) (*user, error) {
	u, err := s.store.Users().GetByID(ctx, userID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return nil, fmt.Errorf("user not found")
		}
		return nil, fmt.Errorf("load user: %w", err)
	}
	return newUser(u, nil), nil
}

// ErrCloneDetected reports an authenticator sign count that indicates a
// possible cloned credential (WebAuthn CloneWarning).
var ErrCloneDetected = errors.New("authenticator sign count indicates a possible clone")

// ErrCeremonyInvalid reports a ceremony session that is missing, expired,
// of the wrong kind, or bound to another user.
var ErrCeremonyInvalid = errors.New("invalid or expired ceremony session")

// ErrAssertionRejected reports a ceremony that ran but whose attestation or
// assertion failed validation.
var ErrAssertionRejected = errors.New("passkey assertion rejected")

// ErrNoPasskeys reports an account with no registered passkeys at Begin
// time, so callers classify it with errors.Is instead of matching text.
var ErrNoPasskeys = errors.New("no passkeys registered")

// ErrOriginNotAllowed reports a browser origin the hub does not serve. The
// hub refuses the ceremony at Begin instead of failing at Finish, after the
// user already completed an interactive prompt.
var ErrOriginNotAllowed = errors.New("origin is not allowed for passkey ceremonies")

// RejectIfCloneWarning refuses an assertion when go-webauthn flagged a
// non-monotonic sign count. The library still returns success and only sets
// CloneWarning; the relying party must fail the ceremony.
func RejectIfCloneWarning(cred *gowebauthn.Credential) error {
	if cred != nil && cred.Authenticator.CloneWarning {
		return ErrCloneDetected
	}
	return nil
}

// applySignCountUpdate writes the authenticator sign count with one
// monotonic conditional update keyed by the credential id the assertion
// carried: the store advances the row only when the assertion count is
// strictly greater (a zero assertion pairs with a stored zero — an
// authenticator that never maintained a counter). The caller already
// consumed the ceremony session before this runs, so a valid strictly-greater
// assertion must never fail on a concurrent advance; the monotonic predicate
// cannot lose that race, and this function needs no retry loop.
//
// WebAuthn clone detection: when both the stored count and the assertion
// count are greater than zero, the assertion must be strictly greater.
// An equality or a regression matches no row (0 rows -> ErrNotFound), and
// the re-read below reports it as a clone. RejectIfCloneWarning already
// refuses a drop to zero from a positive stored count before this runs,
// per the WebAuthn clone-detection rule.
func (s *Service) applySignCountUpdate(ctx context.Context, credentialID []byte, userID string, newSignCount int64, lastUsedAt time.Time) error {
	err := s.store.PasskeyCredentials().UpdateSignCount(ctx, store.UpdatePasskeySignCountParams{
		CredentialID: credentialID,
		UserID:       userID,
		SignCount:    newSignCount,
		LastUsedAt:   lastUsedAt,
	})
	if err == nil {
		return nil
	}
	if !errors.Is(err, store.ErrNotFound) {
		return fmt.Errorf("update sign count: %w", err)
	}
	// No row advanced: the stored count already reached or passed the
	// assertion count. Classify against the committed row.
	fresh, freshErr := s.store.PasskeyCredentials().GetByCredentialID(ctx, credentialID)
	if errors.Is(freshErr, store.ErrNotFound) {
		return fmt.Errorf("%w: the passkey was removed during the verification", ErrAssertionRejected)
	}
	if freshErr != nil {
		return fmt.Errorf("re-read credential after sign count update: %w", freshErr)
	}
	if fresh.UserID != userID {
		return fmt.Errorf("credential owner mismatch")
	}
	if newSignCount > 0 && fresh.SignCount > 0 && newSignCount <= fresh.SignCount {
		return ErrCloneDetected
	}
	return fmt.Errorf("update sign count: row did not advance (stored %d, assertion %d)", fresh.SignCount, newSignCount)
}
