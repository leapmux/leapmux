package cmd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode"

	"github.com/leapmux/leapmux/hubtransport"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/cli/control"
	"github.com/leapmux/leapmux/locallisten"
	"github.com/leapmux/leapmux/loopbackauth"
)

// --- auth login -------------------------------------------------------

// runAuthLogin implements `leapmux auth login`. Tries the
// local-redirect (PKCE) flow by default; falls back to (or honors
// --device-code) when the local listener can't be reached from a
// browser. --with-token runs no ceremony: it saves an API token that it reads
// from standard input.
//
// A solo hub needs no login over local IPC. Its TCP addresses use ordinary
// sessions after first-password setup. Solo still authorizes apps: the solo
// rung yields to a presented lmx_ bearer, so a credential minted here binds
// its scope there.
func runAuthLogin(inv *cli.Invocation) (any, error) {
	hub := explicitHub(inv.Command)
	var err error
	if hub == "" {
		// Do not auto-discover a local solo/dev IPC socket: a solo Hub needs no
		// browser login, and discovering its unix:/npipe: socket would report a
		// confusing local-origin error instead of asking for --hub <url>.
		hub, err = control.ConfiguredDefaultHub()
	}
	if noHub := (*control.NoHubError)(nil); errors.As(err, &noHub) {
		// The no-hub hint suggests a login, which is this command.
		return nil, cli.Usagef("no hub selected").WithHint("pass --hub <url> to choose the hub to sign in to")
	}
	if err != nil {
		return nil, err
	}
	ctx := inv.Context
	login, err := selectLogin(inv, hub)
	if err != nil {
		return nil, err
	}

	ep, err := hubtransport.New(hub)
	if err != nil {
		return nil, cli.Wrap(cli.CodeUsage, err, "")
	}
	defer ep.CloseIdleConnections()

	// Read any existing credential BEFORE starting the new flow, but do NOT
	// revoke or delete it until the new login succeeds and is atomically saved.
	// That way a canceled browser prompt, Ctrl-C, or hub outage never leaves the
	// user logged out or breaks running scripts.
	var prevCreds *control.CredentialFile
	prevCorrupt := false
	var prevCorruptErr error
	switch creds, loadErr := control.LoadCredentials(hub); {
	case loadErr == nil:
		prevCreds = creds
	case errors.Is(loadErr, control.ErrNotLoggedIn):
		// No existing credential.
	default:
		prevCorrupt = true
		prevCorruptErr = loadErr
	}

	result, loginErr := login(ctx, ep)
	if loginErr != nil {
		return nil, loginErr
	}

	// Best-effort cleanup of the previous grant AFTER the new credential is
	// safely persisted on disk.
	switch {
	case prevCreds != nil && prevCreds.TokenID != "" && prevCreds.TokenID == result.tokenID:
		// The login saved the credential that the file already held, as
		// --with-token does for a token that it saved before. A revoke of the
		// previous credential would end the new one.
	case prevCreds != nil:
		if revokeErr := revokeBearer(ctx, ep, hub, prevCreds.AccessToken, prevCreds.ClientIDOrBuiltIn()); revokeErr != nil {
			msg := fmt.Sprintf("could not revoke previous login (%s on %s): %v; %s", prevCreds.Username, prevCreds.HubURL, revokeErr, disconnectInPreferences)
			_ = inv.Printer.Notice("warning: %s", msg)
			result.Warning = joinWarnings(result.Warning, msg)
		}
	case prevCorrupt:
		msg := fmt.Sprintf("the previous credential file did not parse (%v); replaced it, and cannot revoke its old grant so %s if the hub still lists it", prevCorruptErr, disconnectInPreferences)
		_ = inv.Printer.Notice("warning: %s", msg)
		result.Warning = joinWarnings(result.Warning, msg)
	}
	cli.SuggestSetup(inv)
	return result, nil
}

// loginFlow runs one way of signing in, and saves the credential that it gets.
type loginFlow func(context.Context, *hubtransport.Endpoint) (*loginResult, error)

// selectLogin validates the flags of `auth login` and returns the flow that
// they select. It reads standard input for --with-token, and it opens no
// connection, so an invalid input fails before a browser opens or a request
// leaves.
func selectLogin(inv *cli.Invocation, hub string) (loginFlow, error) {
	if boolFlag(inv, "with-token") {
		// The token already holds its grant and its label, and no ceremony
		// runs to ask for either.
		for _, name := range []string{"device-code", "device-name", "scope"} {
			if inv.Changed(name) {
				return nil, cli.Usagef("--with-token cannot take --%s, because the token already holds its grant", name)
			}
		}
		token, err := readLoginToken(inv.Stdin)
		if err != nil {
			return nil, err
		}
		return func(ctx context.Context, ep *hubtransport.Endpoint) (*loginResult, error) {
			return runTokenLogin(ctx, ep, hub, token)
		}, nil
	}

	deviceName := strings.TrimSpace(stringFlag(inv, "device-name"))
	if deviceName == "" {
		deviceName = control.DefaultDeviceName()
	}
	scope, err := requestedScope(stringFlag(inv, "scope"))
	if err != nil {
		return nil, err
	}
	if boolFlag(inv, "device-code") {
		return func(ctx context.Context, ep *hubtransport.Endpoint) (*loginResult, error) {
			return runDeviceCodeLogin(ctx, inv.Printer, ep, hub, deviceName, scope)
		}, nil
	}
	if locallisten.IsLocal(hub) {
		// The local-redirect flow needs a browser to reach BOTH the hub (to
		// load the consent page) and this CLI (the loopback callback). A
		// socket hub URL gives the browser no hub origin to visit — solo
		// deployments need no login at all, and a socket-reached multi-user
		// hub has an http(s) origin derived from its settings. State the
		// working alternative instead of failing mysteriously.
		return nil, cli.Usagef("a unix: or npipe: hub URL gives the browser no hub origin to visit").
			WithHint("pass --device-code to sign in through the hub's public origin")
	}
	return func(ctx context.Context, ep *hubtransport.Endpoint) (*loginResult, error) {
		return runLocalRedirectLogin(ctx, inv.Printer, ep, hub, deviceName, scope)
	}, nil
}

func joinWarnings(a, b string) string {
	switch {
	case a == "":
		return b
	case b == "":
		return a
	default:
		return a + "; " + b
	}
}

// The login prompts are prose for a person, so they go to stderr. stdout
// holds only the result, and `auth login --json | jq` parses it.

func runLocalRedirectLogin(ctx context.Context, p *cli.Printer, ep *hubtransport.Endpoint, hubURL, deviceName, scope string) (*loginResult, error) {
	// runAuthLogin already rejected unix:/npipe: hub URLs before calling here.
	flow, err := loopbackauth.Start(loopbackauth.Request{
		HubBaseURL:       hubURL,
		App:              control.CLIApp(control.ControlCLIClientID),
		Scope:            scope,
		InstallationName: deviceName,
	})
	if err != nil {
		return nil, err
	}
	defer flow.Close()

	startURL := flow.AuthorizeURL()
	_ = p.Notice("Open this URL in your browser to authorize the CLI:")
	_ = p.Notice("  %s", startURL)
	_ = control.OpenBrowser(startURL)

	spin := cli.StartSpinner(p, "waiting for browser authorization...")
	code, err := flow.Wait(ctx)
	spin.Stop()
	switch {
	case err == nil:
	case errors.Is(err, loopbackauth.ErrTimeout):
		return nil, cli.Newf(cli.CodeTimeout, "the browser did not authorize the CLI within 10 minutes")
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return nil, err
	default:
		return nil, cli.Wrap(cli.CodeInternal, err, "the browser authorization callback failed")
	}
	return exchangeAuthorizationCode(ctx, ep, hubURL, flow.TokenForm(code), scope)
}

func runDeviceCodeLogin(ctx context.Context, p *cli.Printer, ep *hubtransport.Endpoint, hubURL, deviceName, scope string) (*loginResult, error) {
	hc := ep.UnaryClient(hubtransport.DefaultUnaryTimeout)
	baseURL := ep.BaseURL()
	// Only an ASK. The activation page decides, and the token response below
	// reports what was actually granted -- which is not always what was asked
	// for, because the person at the browser may hold an account that cannot
	// grant part of it.
	form := url.Values{
		"client_id":         {control.ControlCLIClientID},
		"installation_name": {deviceName},
		"scope":             {scope},
	}
	resp, err := loopbackauth.PostForm(ctx, hc,
		locallisten.JoinPath(baseURL, "/oauth/device-authorization"), form)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, cli.Newf(cli.CodeInternal, "the hub refused the device authorization: %s", resp.Status)
	}
	var auth control.DeviceGrant
	if err := json.NewDecoder(resp.Body).Decode(&auth); err != nil {
		return nil, err
	}
	_ = p.Notice("To authorize this CLI, on any device with a browser:")
	_ = p.Notice("  1. Visit %s", auth.VerificationURI)
	_ = p.Notice("  2. Enter the code: %s", auth.UserCode)
	if auth.VerificationURIComplete != "" {
		_ = p.Notice("Or open: %s", auth.VerificationURIComplete)
	}
	spin := cli.StartSpinner(p, "waiting for device authorization...")
	var result *loginResult
	err = runDeviceGrantPoll(ctx, auth, func(ctx context.Context) error {
		var err error
		result, err = tryExchangeDeviceCode(ctx, hc, baseURL, hubURL, auth.DeviceCode, scope)
		return err
	})
	spin.Stop()
	switch {
	case err == nil:
		return result, nil
	case errors.Is(err, control.ErrDeviceGrantExpired):
		return nil, cli.Newf(cli.CodeTimeout, "the device code expired before anybody entered it")
	default:
		return nil, err
	}
}

// tryExchangeDeviceCode performs one /oauth/token poll. nil on
// success (creds saved); control.ErrAuthorizationPending /
// control.ErrSlowDown when the user did not complete the flow yet.
//
// The caller SUPPLIES the client and its base URL, and hubURL stays a
// separate parameter because the saved credential is keyed by the
// user-visible address, not by the placeholder a socket transport dials.
// Building the client here instead allocated a fresh http.Transport on
// every poll for a `unix:`/`npipe:` hub: nothing closes it and its
// IdleConnTimeout is zero, so each poll left one idle socket connection
// and its read goroutine alive for the life of the process.
func tryExchangeDeviceCode(ctx context.Context, hc *http.Client, baseURL, hubURL, deviceCode, requestedScope string) (*loginResult, error) {
	form := url.Values{
		"grant_type":  {control.GrantTypeDeviceCode},
		"client_id":   {control.ControlCLIClientID},
		"device_code": {deviceCode},
	}
	resp, err := loopbackauth.PostForm(ctx, hc, locallisten.JoinPath(baseURL, "/oauth/token"), form)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode == http.StatusOK {
		return persistTokenResponse(hubURL, resp.Body, control.ControlCLIClientID, requestedScope)
	}
	return nil, control.DeviceFlowError(resp)
}

// exchangeAuthorizationCode redeems the local-redirect login's code. The form
// is flow.TokenForm: the verifier and the redirect URI are the ceremony's own
// (RFC 6749 section 4.1.3 makes redirect_uri REQUIRED and identical to the one
// the authorization used), so the hub can refuse a code intercepted at one
// registered address and redeemed as though it came from another.
func exchangeAuthorizationCode(ctx context.Context, ep *hubtransport.Endpoint, hubURL string, form url.Values, requestedScope string) (*loginResult, error) {
	hc := ep.UnaryClient(hubtransport.DefaultUnaryTimeout)
	baseURL := ep.BaseURL()
	resp, err := loopbackauth.PostForm(ctx, hc, locallisten.JoinPath(baseURL, "/oauth/token"), form)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, cli.Newf(cli.CodeInternal, "the hub refused the authorization code: %s", resp.Status)
	}
	return persistTokenResponse(hubURL, resp.Body, form.Get("client_id"), requestedScope)
}

// deviceGrantPollWait controls how loginDeviceCode sleeps between RFC 8628 polls.
// Tests replace it to avoid real multi-second sleeps.
var deviceGrantPollWait func(context.Context, time.Duration) error

func runDeviceGrantPoll(ctx context.Context, auth control.DeviceGrant, poll func(context.Context) error) error {
	if deviceGrantPollWait != nil {
		return auth.PollWithWait(ctx, deviceGrantPollWait, poll)
	}
	return auth.Poll(ctx, poll)
}

// loginResult is the result of `auth login`.
type loginResult struct {
	HubURL   string `json:"hub_url"`
	Username string `json:"username"`
	UserID   string `json:"user_id"`
	Scope    string `json:"scope"`
	// Warning lists the permissions that the login asked for and the hub
	// did not grant.
	Warning string `json:"warning,omitempty"`
	// tokenID identifies the saved credential, so that runAuthLogin does not
	// revoke it as the previous one. The output does not carry it.
	tokenID string
}

// persistTokenResponse writes the freshly minted credential and returns the
// result of the login. runAuthLogin revokes any previous credential after
// this write succeeds.
func persistTokenResponse(hubURL string, body io.Reader, clientID, requestedScope string) (*loginResult, error) {
	var out struct {
		control.TokenResponseBody
		UserID   string `json:"user_id"`
		Username string `json:"username"`
	}
	if err := json.NewDecoder(body).Decode(&out); err != nil {
		return nil, err
	}

	now := time.Now()
	creds := control.CredentialFile{
		HubURL:       hubURL,
		ClientID:     clientID,
		AccessToken:  out.AccessToken,
		RefreshToken: out.RefreshToken,
		ExpiresAt:    now.Add(time.Duration(out.ExpiresIn) * time.Second),
		UserID:       out.UserID,
		Username:     out.Username,
		TokenID:      out.TokenID,
		Scope:        out.Scope,
	}
	if out.RefreshExpiresIn > 0 {
		creds.RefreshExpiresAt = now.Add(time.Duration(out.RefreshExpiresIn) * time.Second)
	}
	if err := control.SaveCredentials(hubURL, creds); err != nil {
		return nil, err
	}

	result := &loginResult{HubURL: hubURL, Username: out.Username, UserID: out.UserID, Scope: out.Scope, tokenID: out.TokenID}
	if missing := control.MissingScopes(requestedScope, out.Scope); len(missing) > 0 {
		// Say so HERE rather than letting the first call that needs one fail
		// with a permission error that specifies nothing the user did.
		result.Warning = "these permissions were requested but not granted: " + strings.Join(missing, ", ")
	}
	return result, nil
}

// maxLoginTokenBytes limits what --with-token reads. A LeapMux bearer is far
// shorter, so a larger input is the wrong file, and the limit keeps the CLI
// from reading all of it.
const maxLoginTokenBytes = 4096

// readLoginToken reads the token of --with-token from stdin, which must hold
// one token and nothing else. It refuses a terminal, so that the token never
// echoes on the screen and the command never waits for input that nobody
// pipes in.
func readLoginToken(stdin io.Reader) (string, error) {
	const pipeHint = "pipe the token into the command, such as: leapmux auth login --hub <url> --with-token < token.txt"
	if isTerminalIO(stdin) {
		return "", cli.Usagef("--with-token reads the token from standard input, which is a terminal").WithHint(pipeHint)
	}
	data, err := io.ReadAll(io.LimitReader(stdin, maxLoginTokenBytes+1))
	if err != nil {
		return "", cli.Wrap(cli.CodeInternal, err, "read the token from standard input")
	}
	token := strings.TrimSpace(string(data))
	switch {
	case token == "":
		return "", cli.Usagef("--with-token read no token from standard input").WithHint(pipeHint)
	case len(data) > maxLoginTokenBytes, strings.ContainsFunc(token, unicode.IsSpace):
		return "", cli.Usagef("standard input must hold one token and nothing else")
	}
	return token, nil
}

// credentialDescription is the answer of the hub's GET /oauth/credential.
type credentialDescription struct {
	TokenID  string `json:"token_id"`
	ClientID string `json:"client_id"`
	UserID   string `json:"user_id"`
	// Username is empty when the token does not grant account:read.
	Username  string `json:"username"`
	Scope     string `json:"scope"`
	ExpiresIn *int   `json:"expires_in"`
}

// runTokenLogin saves token, an API token that --with-token read, as the
// credential of hubURL. The hub describes the token first, so the file
// records the account, the grant and the expiry that the hub states, and the
// CLI never saves a token that the hub refuses. The file holds no refresh
// secret, so the CLI uses the token until it expires.
func runTokenLogin(ctx context.Context, ep *hubtransport.Endpoint, hubURL, token string) (*loginResult, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, locallisten.JoinPath(ep.BaseURL(), "/oauth/credential"), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := ep.UnaryClient(hubtransport.DefaultUnaryTimeout).Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusUnauthorized:
		return nil, cli.Newf(cli.CodeNotLoggedIn, "the hub refused the token: %s", loopbackauth.ReadOAuthError(resp).Message()).
			WithHint("check that the token is complete, and that it has not expired and was not revoked")
	case http.StatusBadRequest:
		return nil, cli.Newf(cli.CodeInvalidArgument, "the hub cannot describe the token: %s", loopbackauth.ReadOAuthError(resp).Message()).
			WithHint("pass an API token, such as one that an administrator issued")
	default:
		return nil, cli.Newf(cli.CodeInternal, "the hub did not describe the token: %s", resp.Status)
	}
	var described credentialDescription
	if err := json.NewDecoder(resp.Body).Decode(&described); err != nil {
		return nil, cli.Wrap(cli.CodeInternal, err, "read the description of the token")
	}
	if described.TokenID == "" || described.UserID == "" {
		return nil, cli.Newf(cli.CodeInternal, "the hub described the token without its ID or its account")
	}

	creds := control.CredentialFile{
		HubURL:      hubURL,
		AccessToken: token,
		ClientID:    described.ClientID,
		UserID:      described.UserID,
		Username:    described.Username,
		TokenID:     described.TokenID,
		Scope:       described.Scope,
	}
	if described.ExpiresIn != nil {
		creds.ExpiresAt = time.Now().Add(time.Duration(*described.ExpiresIn) * time.Second)
	}
	if err := control.SaveCredentials(hubURL, creds); err != nil {
		return nil, err
	}
	return &loginResult{
		HubURL:   hubURL,
		Username: described.Username,
		UserID:   described.UserID,
		Scope:    described.Scope,
		tokenID:  described.TokenID,
	}, nil
}
