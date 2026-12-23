package service_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"connectrpc.com/connect/v2"
	"github.com/descope/virtualwebauthn"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/encoding/protojson"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/hub/config"
	"github.com/leapmux/leapmux/internal/hub/service"
	"github.com/leapmux/leapmux/internal/hub/store"
	hubtestutil "github.com/leapmux/leapmux/internal/hub/testutil"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/internal/util/userid"
)

// signUpPasskeyAccount creates an account that has only a passkey, and returns the
// authenticator that holds the passkey.
func signUpPasskeyAccount(t *testing.T, env passkeyAuthTestEnv, username string) (*passkeyCeremony, *store.User) {
	t.Helper()
	begin := beginPasskeySignUp(t, env.client, username, username+"@example.com")
	ceremony := newPasskeyCeremony()
	credentialJSON, err := ceremony.registrationResponse(begin.GetChallenge().GetOptionsJson())
	require.NoError(t, err)
	_, err = finishPasskeySignUp(t, env.client, begin.GetChallenge().GetSessionId(), credentialJSON)
	require.NoError(t, err)
	account, err := env.store.Users().GetByUsername(t.Context(), username)
	require.NoError(t, err)
	return ceremony, account
}

// withUserHandle returns the authenticator with another user handle in each answer.
func (c *passkeyCeremony) withUserHandle(handle string) *passkeyCeremony {
	changed := *c
	changed.authenticator.Options.UserHandle = []byte(handle)
	return &changed
}

// passkeyLoginAnswer is what the hub answers to the start of a sign-in, without the
// two random values of each ceremony.
func passkeyLoginAnswer(t *testing.T, env passkeyAuthTestEnv) map[string]any {
	t.Helper()
	challenge := beginPasskeyLogin(t, env.client).GetChallenge()
	require.NotEmpty(t, challenge.GetSessionId())
	var options struct {
		PublicKey map[string]any `json:"publicKey"`
	}
	require.NoError(t, json.Unmarshal([]byte(challenge.GetOptionsJson()), &options))
	require.NotEmpty(t, options.PublicKey["challenge"])
	delete(options.PublicKey, "challenge")
	return options.PublicKey
}

// A stranger must not learn from the start of a sign-in which accounts exist, or which
// of them have a passkey.
func TestBeginPasskeyLogin_AnswersTheSameWhateverAccountsExist(t *testing.T) {
	t.Parallel()
	withoutAccounts := setupEmptyPasskeyAuthTestServer(t, nil, nil)
	withAccounts := setupPasskeyAuthTestServer(t, enableSignup, nil)
	before := passkeyLoginAnswer(t, withAccounts)
	signUpPasskeyAccount(t, withAccounts, "alice")

	answer := passkeyLoginAnswer(t, withAccounts)
	assert.Equal(t, before, answer, "a new passkey must not change the answer")
	assert.Equal(t, passkeyLoginAnswer(t, withoutAccounts), answer)
	assert.NotContains(t, answer, "allowCredentials", "the hub must not list the passkeys of anybody")
	assert.Equal(t, "required", answer["userVerification"])
	assert.Equal(t, "localhost", answer["rpId"])
}

// The passkey alone selects the account.
func TestFinishPasskeyLogin_SignsInTheOwnerOfThePasskey(t *testing.T) {
	t.Parallel()
	env := setupPasskeyAuthTestServer(t, enableSignup, nil)
	alice, _ := signUpPasskeyAccount(t, env, "alice")
	bob, _ := signUpPasskeyAccount(t, env, "bob")

	for username, ceremony := range map[string]*passkeyCeremony{"alice": alice, "bob": bob} {
		challenge := beginPasskeyLogin(t, env.client).GetChallenge()
		assertion, err := ceremony.assertionResponse(challenge.GetOptionsJson())
		require.NoError(t, err)
		resp, err := finishPasskeyLogin(t, env.client, challenge.GetSessionId(), assertion)
		require.NoError(t, err)
		assert.Equal(t, username, resp.GetSessionReport().GetUser().GetUsername())
	}
}

// Each refusal has the same answer. A stranger must not learn whether the hub knows a
// passkey, whether its account still exists, or what was wrong with the answer.
func TestFinishPasskeyLogin_RefusesEveryPasskeyWithTheSameAnswer(t *testing.T) {
	t.Parallel()
	env := setupPasskeyAuthTestServer(t, enableSignup, nil)
	alice, aliceAccount := signUpPasskeyAccount(t, env, "alice")
	_, bobAccount := signUpPasskeyAccount(t, env, "bob")
	removed, removedAccount := signUpPasskeyAccount(t, env, "removed")
	require.NoError(t, env.store.PasskeyCredentials().DeleteAllByUser(t.Context(), removedAccount.ID))
	deleted, deletedAccount := signUpPasskeyAccount(t, env, "deleted")
	require.NoError(t, env.store.Users().Delete(t.Context(), deletedAccount.ID))

	// signedBy is the answer of an authenticator to the challenge of a new ceremony.
	signedBy := func(ceremony *passkeyCeremony) func(t *testing.T, optionsJSON string) string {
		return func(t *testing.T, optionsJSON string) string {
			assertion, err := ceremony.assertionResponse(optionsJSON)
			require.NoError(t, err)
			return assertion
		}
	}
	changed := func(change func(*passkeyCeremony)) *passkeyCeremony {
		copied := *alice
		change(&copied)
		return &copied
	}
	refusals := map[string]func(t *testing.T, optionsJSON string) string{
		"a passkey that no account ever had": signedBy(newPasskeyCeremony().withUserHandle(aliceAccount.ID)),
		"the removed passkey of an account":  signedBy(removed),
		"the passkey of a deleted account":   signedBy(deleted),
		"a signature of another key": signedBy(changed(func(c *passkeyCeremony) {
			c.credential.Key = virtualwebauthn.NewCredential(virtualwebauthn.KeyTypeEC2).Key
		})),
		"the user handle of another account": signedBy(alice.withUserHandle(bobAccount.ID)),
		"the user handle of no account":      signedBy(alice.withUserHandle(id.Generate())),
		"a user handle that is no user ID":   signedBy(alice.withUserHandle("\xff\x00 no user ID")),
		"no user handle":                     signedBy(alice.withUserHandle("")),
		"an answer without user verification": signedBy(changed(func(c *passkeyCeremony) {
			c.authenticator.Options.UserNotVerified = true
		})),
		"an answer for another origin": signedBy(changed(func(c *passkeyCeremony) {
			c.rp.Origin = "https://phishing.example"
		})),
		"an answer for another relying party": signedBy(changed(func(c *passkeyCeremony) {
			c.rp.ID = "phishing.example"
		})),
		"an answer to another challenge": func(t *testing.T, _ string) string {
			return signedBy(alice)(t, beginPasskeyLogin(t, env.client).GetChallenge().GetOptionsJson())
		},
		"an answer that is no credential": func(*testing.T, string) string { return "not a credential" },
	}
	refusal := func(t *testing.T, sessionID, assertion string) {
		ctx, info := connect.NewClientContext(t.Context())
		info.RequestHeader().Set("Origin", passkeyTestOrigin)
		_, err := env.client.FinishPasskeyLogin(ctx, &leapmuxv1.FinishPasskeyLoginRequest{
			Credential: &leapmuxv1.WebAuthnCredential{SessionId: sessionID, CredentialJson: assertion},
		})
		require.Error(t, err)
		assert.Equal(t, connect.CodeUnauthenticated, connect.CodeOf(err))
		assert.Equal(t, "unauthenticated: the Hub did not accept this passkey; try again, or sign in another way", err.Error())
		assert.Equal(t, "1", info.ResponseHeader().Get(service.CredentialRejectedHeader))
		assert.Empty(t, info.ResponseHeader().Get("Set-Cookie"), "a refused sign-in must not create a session")
	}
	for name, assertion := range refusals {
		t.Run(name, func(t *testing.T) {
			challenge := beginPasskeyLogin(t, env.client).GetChallenge()
			refusal(t, challenge.GetSessionId(), assertion(t, challenge.GetOptionsJson()))
		})
	}
	t.Run("a ceremony that does not exist", func(t *testing.T) {
		challenge := beginPasskeyLogin(t, env.client).GetChallenge()
		refusal(t, id.Generate(), signedBy(alice)(t, challenge.GetOptionsJson()))
	})
	t.Run("a second use of one answer", func(t *testing.T) {
		challenge := beginPasskeyLogin(t, env.client).GetChallenge()
		assertion := signedBy(alice)(t, challenge.GetOptionsJson())
		_, err := finishPasskeyLogin(t, env.client, challenge.GetSessionId(), assertion)
		require.NoError(t, err)
		refusal(t, challenge.GetSessionId(), assertion)
	})
}

// beforeSessionStore runs one write after the hub verified an assertion, and before it
// creates the session.
type beforeSessionStore struct {
	store.Store
	write func()
}

func (s *beforeSessionStore) RunInUserAuthTransaction(ctx context.Context, userID userid.UserID, fn func(tx store.Store) error) error {
	s.write()
	return s.Store.RunInUserAuthTransaction(ctx, userID, fn)
}

// Somebody can remove the passkey or delete the account while a sign-in runs. The
// passkey must then not sign in, and the answer is that of every other refusal.
func TestFinishPasskeyLogin_RefusesAPasskeyThatEndsBeforeTheSession(t *testing.T) {
	t.Parallel()
	for name, end := range map[string]func(ctx context.Context, st store.Store, userID string) error{
		"removed passkey": func(ctx context.Context, st store.Store, userID string) error {
			return st.PasskeyCredentials().DeleteAllByUser(ctx, userID)
		},
		"deleted account": func(ctx context.Context, st store.Store, userID string) error {
			return st.Users().Delete(ctx, userID)
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			st := &beforeSessionStore{Store: hubtestutil.OpenTestStore(t), write: func() {}}
			hubtestutil.CreateTestAdmin(t, st)
			env := setupEmptyPasskeyAuthTestServerWithStore(t, st, enableSignup, nil)
			alice, account := signUpPasskeyAccount(t, env, "alice")
			challenge := beginPasskeyLogin(t, env.client).GetChallenge()
			assertion, err := alice.assertionResponse(challenge.GetOptionsJson())
			require.NoError(t, err)

			st.write = func() { assert.NoError(t, end(t.Context(), st.Store, account.ID)) }
			_, err = finishPasskeyLogin(t, env.client, challenge.GetSessionId(), assertion)
			assert.EqualError(t, err, "unauthenticated: the Hub did not accept this passkey; try again, or sign in another way")
		})
	}
}

// Only the holder of the registered key reaches the check of the sign counter, so the
// answer can say that somebody may have copied the passkey.
func TestFinishPasskeyLogin_ReportsACopiedPasskeyToItsHolder(t *testing.T) {
	t.Parallel()
	env := setupPasskeyAuthTestServer(t, enableSignup, nil)
	alice, _ := signUpPasskeyAccount(t, env, "alice")
	signIn := func(counter uint32) error {
		alice.credential.Counter = counter
		challenge := beginPasskeyLogin(t, env.client).GetChallenge()
		assertion, err := alice.assertionResponse(challenge.GetOptionsJson())
		require.NoError(t, err)
		_, err = finishPasskeyLogin(t, env.client, challenge.GetSessionId(), assertion)
		return err
	}
	require.NoError(t, signIn(7))
	err := signIn(7)
	assert.Equal(t, connect.CodeUnauthenticated, connect.CodeOf(err))
	assert.ErrorContains(t, err, "possible clone")
	require.NoError(t, signIn(8))
}

// The origin check answers before a ceremony starts, and the answer gives the remedy.
func TestBeginPasskeyLogin_RefusesAnOriginThatTheHubDoesNotServe(t *testing.T) {
	t.Parallel()
	env := setupPasskeyAuthTestServer(t, nil, nil)
	ctx, info := connect.NewClientContext(context.Background())
	info.RequestHeader().Set("Origin", "https://other.example")
	_, err := env.client.BeginPasskeyLogin(ctx, &leapmuxv1.BeginPasskeyLoginRequest{})
	assert.Equal(t, connect.CodeFailedPrecondition, connect.CodeOf(err))
	assert.ErrorContains(t, err, "open the hub through its configured URL")
}

// Another web site must not sign a person in to the account of somebody else, where the
// person would then leave their work. The site can start a ceremony, sign it with a
// passkey of its own, and hold everything that Finish takes. It then needs the browser
// of the person to send that request. A browser sends only these content types for
// another origin without asking the hub first, and the hub accepts none of them.
func TestFinishPasskeyLogin_AcceptsNoRequestThatAnotherSiteCanSend(t *testing.T) {
	t.Parallel()
	env := setupPasskeyAuthTestServer(t, enableSignup, nil)
	attacker, _ := signUpPasskeyAccount(t, env, "attacker")
	challenge := beginPasskeyLogin(t, env.client).GetChallenge()
	assertion, err := attacker.assertionResponse(challenge.GetOptionsJson())
	require.NoError(t, err)
	body, err := protojson.Marshal(&leapmuxv1.FinishPasskeyLoginRequest{
		Credential: &leapmuxv1.WebAuthnCredential{SessionId: challenge.GetSessionId(), CredentialJson: assertion},
	})
	require.NoError(t, err)
	send := func(method, contentType string) *http.Response {
		req, err := http.NewRequestWithContext(t.Context(), method, env.url+leapmuxv1connect.AuthServiceFinishPasskeyLoginProcedure, bytes.NewReader(body))
		require.NoError(t, err)
		req.Header.Set("Origin", "https://attacker.example")
		if contentType != "" {
			req.Header.Set("Content-Type", contentType)
		}
		resp, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		require.NoError(t, resp.Body.Close())
		assert.Empty(t, resp.Header.Get("Access-Control-Allow-Origin"), "%s %q", method, contentType)
		return resp
	}
	for _, contentType := range []string{"", "text/plain", "application/x-www-form-urlencoded", "multipart/form-data"} {
		resp := send(http.MethodPost, contentType)
		assert.NotEqual(t, http.StatusOK, resp.StatusCode, "%q", contentType)
		assert.Empty(t, resp.Header.Get("Set-Cookie"), "%q", contentType)
	}
	send(http.MethodOptions, "")

	// The request itself is good: with the content type of the app, it signs in.
	resp := send(http.MethodPost, "application/json")
	assert.Equal(t, http.StatusOK, resp.StatusCode)
	assert.NotEmpty(t, resp.Header.Get("Set-Cookie"))
}

// No account of a solo hub can hold a passkey, so the browser must not ask for one.
func TestPasskeySignIn_RefusedOnASoloHub(t *testing.T) {
	t.Parallel()
	client, _, _ := setupAuthTestServerBase(t, &config.Config{SoloMode: true, Listen: []string{"127.0.0.1:4327"}}, hubtestutil.OpenTestStore(t), nil)
	_, beginErr := client.BeginPasskeyLogin(t.Context(), &leapmuxv1.BeginPasskeyLoginRequest{})
	_, finishErr := client.FinishPasskeyLogin(t.Context(), &leapmuxv1.FinishPasskeyLoginRequest{
		Credential: &leapmuxv1.WebAuthnCredential{SessionId: "session", CredentialJson: "{}"},
	})
	for _, err := range []error{beginErr, finishErr} {
		assert.EqualError(t, err, "failed_precondition: solo mode does not provide passkey sign-in")
	}
}
