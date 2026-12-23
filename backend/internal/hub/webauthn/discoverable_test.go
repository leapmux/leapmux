package webauthn

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/descope/virtualwebauthn"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/hub/store"
	hubtestutil "github.com/leapmux/leapmux/internal/hub/testutil"
	"github.com/leapmux/leapmux/internal/util/id"
)

var testRP = virtualwebauthn.RelyingParty{Name: "LeapMux", ID: "localhost", Origin: "http://localhost"}

// passkey is one discoverable passkey of an authenticator, and its stored row.
type passkey struct {
	authenticator virtualwebauthn.Authenticator
	credential    virtualwebauthn.Credential
	row           *store.PasskeyCredential
}

// registerPasskey adds a passkey to the account of userID.
func registerPasskey(t *testing.T, svc *Service, st store.Store, userID string) passkey {
	t.Helper()
	sessionID, options, err := svc.BeginRegistration(t.Context(), userID, testRP.Origin)
	require.NoError(t, err)
	parsed, err := virtualwebauthn.ParseAttestationOptions(options)
	require.NoError(t, err)
	p := passkey{
		authenticator: virtualwebauthn.NewAuthenticatorWithOptions(virtualwebauthn.AuthenticatorOptions{UserHandle: []byte(parsed.UserID)}),
		credential:    virtualwebauthn.NewCredential(virtualwebauthn.KeyTypeEC2),
	}
	finished, err := svc.VerifyRegistration(t.Context(), userID, sessionID,
		virtualwebauthn.CreateAttestationResponse(testRP, p.authenticator, p.credential, *parsed))
	require.NoError(t, err)
	p.row, err = svc.StoreCredential(t.Context(), st, id.Generate(), userID, finished, "Key")
	require.NoError(t, err)
	return p
}

// answer signs the challenge of options.
func (p passkey) answer(t *testing.T, options string) string {
	t.Helper()
	parsed, err := virtualwebauthn.ParseAssertionOptions(options)
	require.NoError(t, err)
	return virtualwebauthn.CreateAssertionResponse(testRP, p.authenticator, p.credential, *parsed)
}

// registrationOptions is the part of the registration options that decides whether
// the new passkey can sign in without a username.
type registrationOptions struct {
	PublicKey struct {
		User struct {
			ID string `json:"id"`
		} `json:"user"`
		AuthenticatorSelection struct {
			ResidentKey        string `json:"residentKey"`
			RequireResidentKey bool   `json:"requireResidentKey"`
			UserVerification   string `json:"userVerification"`
		} `json:"authenticatorSelection"`
	} `json:"publicKey"`
}

// The browser finds a passkey without a username only when the passkey is
// discoverable, and the hub then learns the account from the user handle. So every
// ceremony that creates a passkey must ask for both.
func TestEveryRegistrationCreatesADiscoverablePasskey(t *testing.T) {
	t.Parallel()
	svc, st, _ := newMigratedWebAuthnService(t)
	userID := seedUser(t, st)

	begin := map[string]func() (string, error){
		"sign-up": func() (string, error) {
			_, options, err := svc.BeginSignUp(t.Context(), SignupDraft{
				Username: "newcomer", Email: "newcomer@example.com", DisplayName: "Newcomer",
			}, testRP.Origin)
			return options, err
		},
		"Preferences": func() (string, error) {
			_, options, err := svc.BeginRegistration(t.Context(), userID, testRP.Origin)
			return options, err
		},
		"account recovery": func() (string, error) {
			_, options, err := svc.BeginRecoveryRegistration(t.Context(), userID, testRP.Origin, "token-hash")
			return options, err
		},
	}
	for name, beginCeremony := range begin {
		t.Run(name, func(t *testing.T) {
			optionsJSON, err := beginCeremony()
			require.NoError(t, err)
			var options registrationOptions
			require.NoError(t, json.Unmarshal([]byte(optionsJSON), &options))

			selection := options.PublicKey.AuthenticatorSelection
			assert.Equal(t, "required", selection.ResidentKey)
			assert.True(t, selection.RequireResidentKey, "a browser that knows only WebAuthn Level 1 reads this member")
			assert.Equal(t, "required", selection.UserVerification)

			handle, err := base64.RawURLEncoding.DecodeString(options.PublicKey.User.ID)
			require.NoError(t, err)
			assert.True(t, id.IsGenerated(string(handle)), "the user handle must be a random ID, and got %q", handle)
			if name != "sign-up" {
				assert.Equal(t, userID, string(handle), "the user handle must identify the account")
			}
		})
	}
}

func TestFinishLogin_ReturnsTheExactVerifiedRegistration(t *testing.T) {
	t.Parallel()
	svc, st, _ := newMigratedWebAuthnService(t)
	userID := seedUser(t, st)
	registerPasskey(t, svc, st, userID)
	used := registerPasskey(t, svc, st, userID)
	// The account also has a passkey that the hub cannot decrypt any more. It must not
	// stop a sign-in with another one.
	unreadable := st.TestHelper().WithKeystore(hubtestutil.TestKeystore(t))
	require.NoError(t, unreadable.PasskeyCredentials().Create(t.Context(), store.CreatePasskeyCredentialParams{
		ID: id.Generate(), UserID: userID, CredentialID: []byte("unreadable"), PublicKey: []byte("key"),
		Transports: "[]", FriendlyName: "Unreadable", CreatedAt: time.Now().UTC(),
	}))

	sessionID, options, err := svc.BeginLogin(testRP.Origin)
	require.NoError(t, err)
	account, identity, err := svc.FinishLogin(t.Context(), sessionID, used.answer(t, options))
	require.NoError(t, err)
	assert.Equal(t, userID, account.ID)
	assert.Equal(t, VerifiedCredentialIdentity{RowID: used.row.ID, CredentialID: used.row.CredentialID}, identity)
	row, err := st.PasskeyCredentials().GetByID(t.Context(), used.row.ID)
	require.NoError(t, err)
	assert.NotNil(t, row.LastUsedAt)
}

func TestFinishLogin_RefusesAnExpiredCeremony(t *testing.T) {
	t.Parallel()
	svc, st, sessions := newMigratedWebAuthnService(t)
	key := registerPasskey(t, svc, st, seedUser(t, st))
	sessionID, options, err := svc.BeginLogin(testRP.Origin)
	require.NoError(t, err)
	sess, ok := sessions.Get(sessionID)
	require.True(t, ok)
	assert.WithinDuration(t, time.Now().Add(CeremonyTTL), sess.ExpiresAt, time.Minute)

	sess.ID, sess.ExpiresAt = id.Generate(), time.Now().Add(-time.Second)
	require.NoError(t, sessions.Create(*sess))
	_, _, err = svc.FinishLogin(t.Context(), sess.ID, key.answer(t, options))
	require.ErrorIs(t, err, ErrCeremonyInvalid)
	// The same answer signs in with the ceremony that did not expire.
	_, _, err = svc.FinishLogin(t.Context(), sessionID, key.answer(t, options))
	require.NoError(t, err)
}

// An answer to one ceremony must not end the other kind. Otherwise a page that gets a
// person to sign in could confirm their identity for a sensitive action.
func TestLoginAndElevationCeremoniesAreNotInterchangeable(t *testing.T) {
	t.Parallel()
	svc, st, _ := newMigratedWebAuthnService(t)
	userID := seedUser(t, st)
	key := registerPasskey(t, svc, st, userID)

	loginID, loginOptions, err := svc.BeginLogin(testRP.Origin)
	require.NoError(t, err)
	elevationID, elevationOptions, err := svc.BeginElevation(t.Context(), userID, testRP.Origin)
	require.NoError(t, err)

	_, err = svc.FinishElevation(t.Context(), userID, loginID, key.answer(t, loginOptions))
	require.ErrorIs(t, err, ErrCeremonyInvalid)
	_, _, err = svc.FinishLogin(t.Context(), elevationID, key.answer(t, elevationOptions))
	require.ErrorIs(t, err, ErrCeremonyInvalid)

	// Neither attempt ended the ceremony of the other kind, but an answer to one
	// challenge does not match the other one.
	_, err = svc.FinishElevation(t.Context(), userID, elevationID, key.answer(t, loginOptions))
	require.ErrorIs(t, err, ErrAssertionRejected)
	_, _, err = svc.FinishLogin(t.Context(), loginID, key.answer(t, elevationOptions))
	require.ErrorIs(t, err, ErrAssertionRejected)
}

// Somebody who is signed in cannot confirm with the passkey of another account.
func TestFinishElevation_RefusesThePasskeyOfAnotherAccount(t *testing.T) {
	t.Parallel()
	svc, st, _ := newMigratedWebAuthnService(t)
	alice, mallory := seedUser(t, st), seedUser(t, st)
	registerPasskey(t, svc, st, alice)
	other := registerPasskey(t, svc, st, mallory)
	sessionID, options, err := svc.BeginElevation(t.Context(), alice, testRP.Origin)
	require.NoError(t, err)
	_, err = svc.FinishElevation(t.Context(), alice, sessionID, other.answer(t, options))
	require.ErrorIs(t, err, ErrAssertionRejected)
}

// Only the account that started a step-up can end it, also with an answer that is valid
// for that account. A caller without an ID must not count as the owner either.
func TestFinishElevation_RefusesAnotherCallerAndABlankOne(t *testing.T) {
	t.Parallel()
	svc, st, _ := newMigratedWebAuthnService(t)
	alice, mallory := seedUser(t, st), seedUser(t, st)
	key := registerPasskey(t, svc, st, alice)
	registerPasskey(t, svc, st, mallory)
	for name, caller := range map[string]string{"another account": mallory, "no account": ""} {
		sessionID, options, err := svc.BeginElevation(t.Context(), alice, testRP.Origin)
		require.NoError(t, err)
		_, err = svc.FinishElevation(t.Context(), caller, sessionID, key.answer(t, options))
		require.ErrorIs(t, err, ErrCeremonyInvalid, name)
	}

	sessionID, options, err := svc.BeginElevation(t.Context(), alice, testRP.Origin)
	require.NoError(t, err)
	_, err = svc.FinishElevation(t.Context(), alice, sessionID, key.answer(t, options))
	require.NoError(t, err, "the owner of the ceremony ends it")
}

// loginReadStore records the reads of a sign-in, and fails them with err when it is set.
type loginReadStore struct {
	store.Store
	reads *[]string
	err   error
}

func (s loginReadStore) Users() store.UserStore {
	return loginReadUsers{UserStore: s.Store.Users(), store: s}
}

func (s loginReadStore) PasskeyCredentials() store.PasskeyCredentialStore {
	return loginReadPasskeys{PasskeyCredentialStore: s.Store.PasskeyCredentials(), store: s}
}

type loginReadUsers struct {
	store.UserStore
	store loginReadStore
}

func (u loginReadUsers) GetByID(ctx context.Context, userID string) (*store.User, error) {
	*u.store.reads = append(*u.store.reads, "user")
	if u.store.err != nil {
		return nil, u.store.err
	}
	return u.UserStore.GetByID(ctx, userID)
}

type loginReadPasskeys struct {
	store.PasskeyCredentialStore
	store loginReadStore
}

func (p loginReadPasskeys) GetByCredentialID(ctx context.Context, credentialID []byte) (*store.PasskeyCredential, error) {
	*p.store.reads = append(*p.store.reads, "passkey")
	if p.store.err != nil {
		return nil, p.store.err
	}
	return p.PasskeyCredentialStore.GetByCredentialID(ctx, credentialID)
}

// Each read takes a round trip to a remote database. So a refusal must make the same
// reads whether the hub knows the passkey, the account, both, or neither.
func TestFinishLogin_EveryRefusalMakesTheSameReads(t *testing.T) {
	t.Parallel()
	svc, st, sessions := newMigratedWebAuthnService(t)
	owner, other := seedUser(t, st), seedUser(t, st)
	registered := registerPasskey(t, svc, st, owner)

	for name, tc := range map[string]struct{ knownPasskey, knownAccount bool }{
		"another account": {knownPasskey: true, knownAccount: true},
		"only a passkey":  {knownPasskey: true},
		"only an account": {knownAccount: true},
		"neither":         {},
	} {
		t.Run(name, func(t *testing.T) {
			var reads []string
			recording, err := NewService(svc.rp, loginReadStore{Store: st, reads: &reads}, sessions)
			require.NoError(t, err)
			presented := registered
			if !tc.knownPasskey {
				presented.credential = virtualwebauthn.NewCredential(virtualwebauthn.KeyTypeEC2)
			}
			handle := id.Generate()
			if tc.knownAccount {
				handle = other
			}
			presented.authenticator.Options.UserHandle = []byte(handle)
			sessionID, options, err := recording.BeginLogin(testRP.Origin)
			require.NoError(t, err)
			require.Empty(t, reads, "the start of a sign-in must read no account")
			_, _, err = recording.FinishLogin(t.Context(), sessionID, presented.answer(t, options))
			require.ErrorIs(t, err, ErrAssertionRejected)
			assert.Equal(t, []string{"passkey", "user"}, reads)
		})
	}
}

// A database that does not answer is no refused passkey. The person must not go and
// look for another passkey.
func TestFinishLogin_ReportsAStoreFailureAsItself(t *testing.T) {
	t.Parallel()
	svc, st, sessions := newMigratedWebAuthnService(t)
	key := registerPasskey(t, svc, st, seedUser(t, st))
	storeFailure := errors.New("the database does not answer")
	failing, err := NewService(svc.rp, loginReadStore{Store: st, reads: new([]string), err: storeFailure}, sessions)
	require.NoError(t, err)
	sessionID, options, err := failing.BeginLogin(testRP.Origin)
	require.NoError(t, err)
	_, _, err = failing.FinishLogin(t.Context(), sessionID, key.answer(t, options))
	require.ErrorIs(t, err, storeFailure)
	assert.NotErrorIs(t, err, ErrAssertionRejected)
	assert.NotErrorIs(t, err, ErrCeremonyInvalid)
}

// A stranger can start sign-ins without a limit where no captcha protects them. This must
// stop neither the sign-in of somebody else, nor a ceremony of a signed-in person.
func TestAFloodOfSignInsStopsNobody(t *testing.T) {
	t.Parallel()
	svc, st, _ := newMigratedWebAuthnService(t)
	userID := seedUser(t, st)
	key := registerPasskey(t, svc, st, userID)
	elevationID, elevationOptions, err := svc.BeginElevation(t.Context(), userID, testRP.Origin)
	require.NoError(t, err)

	for range maxAnonymousSessions + 1 {
		_, _, _ = svc.BeginLogin(testRP.Origin)
	}

	_, err = svc.FinishElevation(t.Context(), userID, elevationID, key.answer(t, elevationOptions))
	assert.NoError(t, err, "the flood must not end a ceremony of a signed-in person")
	_, _, err = svc.BeginElevation(t.Context(), userID, testRP.Origin)
	assert.NoError(t, err, "the flood must not stop a new ceremony of a signed-in person")
	loginID, loginOptions, err := svc.BeginLogin(testRP.Origin)
	require.NoError(t, err, "the flood must not stop a sign-in")
	_, _, err = svc.FinishLogin(t.Context(), loginID, key.answer(t, loginOptions))
	assert.NoError(t, err)
}
