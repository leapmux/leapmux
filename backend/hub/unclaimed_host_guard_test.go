package hub

import (
	"io"
	"net/http"
	"strconv"
	"strings"
	"testing"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/hub/config"
	"github.com/leapmux/leapmux/internal/hub/settings"
)

// callAs sends one JSON request to the Hub at base and asks for the authority
// host, as a browser does after the DNS record of host changed to this machine.
func callAs(t *testing.T, base, host, path, body string) (status int, response string) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, "http://"+base+path, strings.NewReader(body))
	require.NoError(t, err)
	req.Host = host
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Connect-Protocol-Version", "1")
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	return resp.StatusCode, string(raw)
}

const setupPassword = "correct-horse-battery-staple"

// A web page must not become the owner of a new Hub through DNS rebinding.
func TestUnclaimedHub_RefusesAnUnknownHostUntilSomebodyOwnsIt(t *testing.T) {
	for name, tc := range map[string]struct {
		solo             bool
		procedure, claim string
	}{
		"solo password": {
			solo: true, procedure: leapmuxv1connect.AuthServiceSetInitialSoloPasswordProcedure,
			claim: `{"password":"` + setupPassword + `"}`,
		},
		"first administrator": {
			procedure: leapmuxv1connect.AuthServiceSignUpProcedure,
			claim:     `{"username":"admin","password":"` + setupPassword + `"}`,
		},
	} {
		t.Run(name, func(t *testing.T) {
			port := strconv.Itoa(freePorts(t, 1)[0])
			base := "127.0.0.1:" + port
			startTestServer(t, &config.Config{Listen: []string{base}, SoloMode: tc.solo})
			requireAnswers(t, base)

			for _, host := range []string{"attacker.example.test:" + port, "attacker.example.test", "localhost.attacker.example.test"} {
				status, body := callAs(t, base, host, tc.procedure, tc.claim)
				assert.Equal(t, http.StatusMisdirectedRequest, status, host)
				assert.Contains(t, body, "has no owner yet")
			}
			status, _ := callAs(t, base, "attacker.example.test", leapmuxv1connect.SystemServiceGetSystemInfoProcedure, `{}`)
			assert.Equal(t, http.StatusMisdirectedRequest, status, "no other route may answer either")

			// The refusals claimed nothing, so the person at the Hub still can.
			status, body := callAs(t, base, "localhost:"+port, tc.procedure, tc.claim)
			require.Equal(t, http.StatusOK, status, body)

			// The Hub has an owner now, and its administrator can open a public
			// name before public_url holds it.
			status, body = callAs(t, base, "hub.example.test", leapmuxv1connect.SystemServiceGetSystemInfoProcedure, `{}`)
			assert.Equal(t, http.StatusOK, status, body)
		})
	}
}

func TestUnclaimedHub_AnswersKnownHosts(t *testing.T) {
	port := strconv.Itoa(freePorts(t, 1)[0])
	base := "127.0.0.1:" + port
	srv := startTestServer(t, &config.Config{Listen: []string{base}})
	requireAnswers(t, base)
	info := func(host string) int {
		status, _ := callAs(t, base, host, leapmuxv1connect.SystemServiceGetSystemInfoProcedure, `{}`)
		return status
	}
	for _, host := range []string{base, "localhost:" + port, "app.localhost", "[::1]:" + port, "192.168.1.5:" + port} {
		assert.Equal(t, http.StatusOK, info(host), host)
	}
	assert.Equal(t, http.StatusMisdirectedRequest, info("hub.example.test"))
	require.NoError(t, settings.KeyPublicURL.Set(t.Context(), srv.settings, "https://hub.example.test"))
	assert.Equal(t, http.StatusOK, info("hub.example.test"), "the operator wrote this name")
}

// An orchestrator can address a probe by a service name, and a probe grants nothing.
func TestUnclaimedHub_AnswersProbesForEveryHost(t *testing.T) {
	base := "127.0.0.1:" + strconv.Itoa(freePorts(t, 1)[0])
	startTestServer(t, &config.Config{Listen: []string{base}})
	requireAnswers(t, base)
	for _, path := range []string{"/livez", "/readyz", "/version"} {
		req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "http://"+base+path, nil)
		require.NoError(t, err)
		req.Host = "leapmux-hub"
		resp, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		require.NoError(t, resp.Body.Close())
		assert.Equal(t, http.StatusOK, resp.StatusCode, path)
	}
}

// The local socket of a new solo Hub answers for every host, because no browser can
// open it.
func TestUnclaimedHub_AnswersTheLocalSocket(t *testing.T) {
	srv := startTestServer(t, &config.Config{SoloMode: true})
	client := leapmuxv1connect.NewAuthServiceClient(connect.NewClient(
		connecthttp.NewTransport(localIPCHTTPClient(t, srv, 0), "http://some-name", connecthttp.WithReadMaxBytes(0))))
	_, err := client.GetCurrentUser(t.Context(), &leapmuxv1.GetCurrentUserRequest{})
	require.NoError(t, err)
}
