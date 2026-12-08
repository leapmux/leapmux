package cmd

import (
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/hubtransport/hubtransporttest"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/cli/control"
	"github.com/leapmux/leapmux/locallisten"
	"github.com/leapmux/leapmux/locallisten/locallistentest"
)

// tokenHub is a fake hub for `auth login --with-token`. It answers
// /oauth/credential with describe for the token that it accepts, and records
// each request.
type tokenHub struct {
	URL string

	mu       sync.Mutex
	requests []string
	revoked  []string
}

func newTokenHub(t *testing.T, acceptedToken string, status int, describe string) *tokenHub {
	t.Helper()
	h := &tokenHub{}
	srv := hubtransporttest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h.mu.Lock()
		h.requests = append(h.requests, r.Method+" "+r.URL.Path)
		h.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/oauth/credential":
			if r.Header.Get("Authorization") != "Bearer "+acceptedToken {
				w.WriteHeader(http.StatusUnauthorized)
				_, _ = w.Write([]byte(`{"error":"invalid_token","error_description":"an API token is required"}`))
				return
			}
			w.WriteHeader(status)
			_, _ = w.Write([]byte(describe))
		case "/oauth/revoke":
			_ = r.ParseForm()
			h.mu.Lock()
			h.revoked = append(h.revoked, r.FormValue("token"))
			h.mu.Unlock()
			w.WriteHeader(http.StatusOK)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	h.URL = srv.URL
	return h
}

func (h *tokenHub) seen() (requests, revoked []string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]string(nil), h.requests...), append([]string(nil), h.revoked...)
}

const describedToken = `{"token_id":"tok-1","client_id":"leapmux-service-account","user_id":"u-1","username":"alice","scope":"worker:read file:read","expires_in":3600}`

func TestRunAuthLogin_WithTokenSavesTheTokenThatTheHubDescribes(t *testing.T) {
	isolateCLIEnv(t)
	hub := newTokenHub(t, "lmx_a_tok", http.StatusOK, describedToken)

	before := time.Now()
	o := runControlIn(t, "lmx_a_tok\n", "auth", "login", "--hub", hub.URL, "--with-token", "--json")
	require.Equal(t, 0, o.Code, o.Stderr)
	data := o.Data(t)
	assert.Equal(t, "alice", data["username"])
	assert.Equal(t, "u-1", data["user_id"])
	assert.Equal(t, "worker:read file:read", data["scope"])
	assert.NotContains(t, o.Stdout, "lmx_a_tok", "the output never repeats the token")
	assert.NotContains(t, o.Stdout, "tok-1", "the token ID stays out of the output, as for every login")

	saved, err := control.LoadCredentials(hub.URL)
	require.NoError(t, err)
	assert.Equal(t, "lmx_a_tok", saved.AccessToken, "the trailing newline of stdin is not part of the token")
	assert.Empty(t, saved.RefreshToken)
	assert.Equal(t, "tok-1", saved.TokenID)
	assert.Equal(t, "leapmux-service-account", saved.ClientID, "a revoke and a step-up present the app that holds the token")
	assert.Equal(t, "u-1", saved.UserID)
	assert.Equal(t, "alice", saved.Username)
	assert.Equal(t, "worker:read file:read", saved.Scope)
	assert.WithinRange(t, saved.ExpiresAt, before.Add(time.Hour).Add(-time.Second), time.Now().Add(time.Hour).Add(time.Second))

	requests, revoked := hub.seen()
	assert.Equal(t, []string{"GET /oauth/credential"}, requests)
	assert.Empty(t, revoked)
}

// A grant without account:read learns no username, and the CLI saves the
// token with its account ID alone.
func TestRunAuthLogin_WithTokenSavesATokenWithoutAUsername(t *testing.T) {
	isolateCLIEnv(t)
	hub := newTokenHub(t, "lmx_a_narrow", http.StatusOK,
		`{"token_id":"tok-2","client_id":"leapmux-service-account","user_id":"u-1","scope":"worker:read terminal:read","expires_in":60}`)

	o := runControlIn(t, "lmx_a_narrow", "auth", "login", "--hub", hub.URL, "--with-token", "--json")
	require.Equal(t, 0, o.Code, o.Stderr)
	saved, err := control.LoadCredentials(hub.URL)
	require.NoError(t, err)
	assert.Empty(t, saved.Username)
	assert.Equal(t, "u-1", saved.UserID)
	assert.Equal(t, "worker:read terminal:read", saved.Scope)
}

// A description without expires_in leaves the expiry unknown rather than in
// the past, so the CLI keeps using the token.
func TestRunAuthLogin_WithTokenKeepsAnUnknownExpiryUnset(t *testing.T) {
	isolateCLIEnv(t)
	hub := newTokenHub(t, "lmx_a_tok", http.StatusOK,
		`{"token_id":"tok-1","client_id":"leapmux-service-account","user_id":"u-1","scope":"worker:read"}`)

	o := runControlIn(t, "lmx_a_tok", "auth", "login", "--hub", hub.URL, "--with-token", "--json")
	require.Equal(t, 0, o.Code, o.Stderr)
	saved, err := control.LoadCredentials(hub.URL)
	require.NoError(t, err)
	assert.True(t, saved.ExpiresAt.IsZero())
}

// The hub refuses the token, so the CLI saves nothing and keeps the login that
// the file already holds.
func TestRunAuthLogin_WithTokenKeepsTheExistingLoginWhenTheHubRefusesTheToken(t *testing.T) {
	isolateCLIEnv(t)
	hub := newTokenHub(t, "lmx_a_tok", http.StatusOK, describedToken)
	liveCredentialFor(t, hub.URL)

	o := runControlIn(t, "lmx_a_wrong", "auth", "login", "--hub", hub.URL, "--with-token", "--json")
	assert.Equal(t, cli.ExitAuth, o.Code, o.Stdout)
	assert.Contains(t, o.Stdout, `"code":"not_logged_in"`)
	assert.Contains(t, o.Stdout, "the hub refused the token: invalid_token: an API token is required")

	saved, err := control.LoadCredentials(hub.URL)
	require.NoError(t, err)
	assert.Equal(t, "lmx_a_at_status", saved.AccessToken, "a refused token replaces nothing")
	_, revoked := hub.seen()
	assert.Empty(t, revoked, "a refused token revokes nothing")
}

func TestRunAuthLogin_WithTokenRefusesATokenThatTheHubCannotDescribe(t *testing.T) {
	isolateCLIEnv(t)
	hub := newTokenHub(t, "lmx_d_delegation", http.StatusBadRequest,
		`{"error":"unsupported_credential","error_description":"only an API token can be described"}`)

	o := runControlIn(t, "lmx_d_delegation", "auth", "login", "--hub", hub.URL, "--with-token", "--json")
	assert.NotEqual(t, 0, o.Code)
	assert.Contains(t, o.Stdout, `"code":"invalid_argument"`)
	assert.Contains(t, o.Stdout, "unsupported_credential: only an API token can be described")
	_, err := control.LoadCredentials(hub.URL)
	assert.ErrorIs(t, err, control.ErrNotLoggedIn)
}

func TestRunAuthLogin_WithTokenRefusesADescriptionWithoutItsIdentity(t *testing.T) {
	isolateCLIEnv(t)
	hub := newTokenHub(t, "lmx_a_tok", http.StatusOK, `{"client_id":"leapmux-service-account","scope":"worker:read"}`)

	o := runControlIn(t, "lmx_a_tok", "auth", "login", "--hub", hub.URL, "--with-token", "--json")
	assert.NotEqual(t, 0, o.Code)
	assert.Contains(t, o.Stdout, "the hub described the token without its ID or its account")
	_, err := control.LoadCredentials(hub.URL)
	assert.ErrorIs(t, err, control.ErrNotLoggedIn)
}

// A malformed input or a conflicting flag fails before any request.
func TestRunAuthLogin_WithTokenRefusesABadInputBeforeAnyRequest(t *testing.T) {
	for _, tc := range []struct {
		name  string
		stdin string
		flags []string
		want  string
	}{
		{name: "empty input", stdin: "", want: "--with-token read no token from standard input"},
		{name: "blank input", stdin: " \n\t\n", want: "--with-token read no token from standard input"},
		{name: "two tokens", stdin: "lmx_a_one lmx_a_two\n", want: "standard input must hold one token and nothing else"},
		{name: "two lines", stdin: "lmx_a_one\nlmx_a_two\n", want: "standard input must hold one token and nothing else"},
		{name: "an input over the limit", stdin: strings.Repeat("x", maxLoginTokenBytes+1), want: "standard input must hold one token and nothing else"},
		{name: "--device-code", stdin: "lmx_a_tok", flags: []string{"--device-code"}, want: "--with-token cannot take --device-code"},
		{name: "--device-name", stdin: "lmx_a_tok", flags: []string{"--device-name", "laptop"}, want: "--with-token cannot take --device-name"},
		{name: "--scope", stdin: "lmx_a_tok", flags: []string{"--scope", "file:read"}, want: "--with-token cannot take --scope"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			isolateCLIEnv(t)
			hub := newTokenHub(t, "lmx_a_tok", http.StatusOK, describedToken)
			args := append([]string{"auth", "login", "--hub", hub.URL, "--with-token", "--json"}, tc.flags...)
			o := runControlIn(t, tc.stdin, args...)
			assert.Equal(t, cli.ExitUsage, o.Code, o.Stdout)
			assert.Contains(t, o.Stdout, tc.want)
			requests, _ := hub.seen()
			assert.Empty(t, requests)
		})
	}
}

// An input at the limit is still one token, and the hub decides whether it is
// valid.
func TestRunAuthLogin_WithTokenReadsAnInputAtTheLimit(t *testing.T) {
	isolateCLIEnv(t)
	token := "lmx_a_" + strings.Repeat("x", maxLoginTokenBytes-len("lmx_a_"))
	hub := newTokenHub(t, token, http.StatusOK, describedToken)

	o := runControlIn(t, token, "auth", "login", "--hub", hub.URL, "--with-token", "--json")
	require.Equal(t, 0, o.Code, o.Stdout)
	saved, err := control.LoadCredentials(hub.URL)
	require.NoError(t, err)
	assert.Equal(t, token, saved.AccessToken)
}

// The new token replaces the previous login, which the CLI then revokes. The
// same token saved again replaces itself, and the CLI revokes nothing, because
// a revoke of the previous credential would end the new one.
func TestRunAuthLogin_WithTokenRevokesOnlyAnotherPreviousCredential(t *testing.T) {
	isolateCLIEnv(t)
	hub := newTokenHub(t, "lmx_a_tok", http.StatusOK, describedToken)
	liveCredentialFor(t, hub.URL)

	first := runControlIn(t, "lmx_a_tok", "auth", "login", "--hub", hub.URL, "--with-token", "--json")
	require.Equal(t, 0, first.Code, first.Stdout)
	_, revoked := hub.seen()
	assert.Equal(t, []string{"lmx_a_at_status"}, revoked, "the previous login is revoked after the new token is saved")

	again := runControlIn(t, "lmx_a_tok", "auth", "login", "--hub", hub.URL, "--with-token", "--json")
	require.Equal(t, 0, again.Code, again.Stdout)
	_, revoked = hub.seen()
	assert.Equal(t, []string{"lmx_a_at_status"}, revoked, "the token that the file already holds is not revoked")
	saved, err := control.LoadCredentials(hub.URL)
	require.NoError(t, err)
	assert.Equal(t, "lmx_a_tok", saved.AccessToken)
}

// --with-token opens no browser, so a unix: or npipe: hub URL works without
// --device-code, and the request reaches the hub through the socket.
func TestRunAuthLogin_WithTokenDialsASocketHub(t *testing.T) {
	isolateCLIEnv(t)
	sockURL := locallistentest.UniqueListenURL(t, "cli-with-token")
	ln, err := locallisten.Listen(sockURL)
	require.NoError(t, err)
	var hits atomic.Int32
	mux := http.NewServeMux()
	mux.HandleFunc("/oauth/credential", func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		assert.Equal(t, "Bearer lmx_a_sock", r.Header.Get("Authorization"))
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(describedToken))
	})
	srv := &http.Server{Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	t.Cleanup(func() { _ = srv.Close() })
	go func() { _ = srv.Serve(ln) }()
	require.NoError(t, locallisten.WaitReady(t.Context(), sockURL))

	o := runControlIn(t, "lmx_a_sock", "auth", "login", "--hub", sockURL, "--with-token", "--json")
	require.Equal(t, 0, o.Code, o.Stdout)
	assert.Equal(t, int32(1), hits.Load())
	saved, err := control.LoadCredentials(sockURL)
	require.NoError(t, err)
	assert.Equal(t, "lmx_a_sock", saved.AccessToken)
	assert.Equal(t, sockURL, saved.HubURL, "the credential stays keyed by the socket hub URL")
}
