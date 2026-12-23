package hub

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"strings"
	"testing"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/hubtransport"
	"github.com/leapmux/leapmux/internal/hub/config"
	"github.com/leapmux/leapmux/internal/hub/servicetest"
	"github.com/leapmux/leapmux/internal/hub/settings"
	hubtestutil "github.com/leapmux/leapmux/internal/hub/testutil"
	"github.com/leapmux/leapmux/internal/util/testutil"
	workerhub "github.com/leapmux/leapmux/internal/worker/hub"
)

// pageCall is one JSON request that a web page sends to the Hub.
type pageCall struct {
	host      string // The Host header. A DNS record of this name can point at this machine.
	origin    string // The Origin header, or "" for none.
	procedure string
	body      string
}

// send sends the call to the Hub at base. The response is the message of an RPC
// error, or else the body.
func (c pageCall) send(t *testing.T, base string) (status int, response string) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, "http://"+base+c.procedure, strings.NewReader(c.body))
	require.NoError(t, err)
	req.Host = c.host
	if c.origin != "" {
		req.Header.Set("Origin", c.origin)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Connect-Protocol-Version", "1")
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	var refusal struct {
		Message string `json:"message"`
	}
	if resp.StatusCode != http.StatusOK && json.Unmarshal(raw, &refusal) == nil {
		return resp.StatusCode, refusal.Message
	}
	return resp.StatusCode, string(raw)
}

// systemInfo is a call that grants nothing and needs no account.
func systemInfo(host string) pageCall {
	return pageCall{host: host, procedure: leapmuxv1connect.SystemServiceGetSystemInfoProcedure, body: `{}`}
}

// startUnclaimedHub starts a Hub without an owner on a free TCP port, and returns
// it with its address.
func startUnclaimedHub(t *testing.T, solo bool) (srv *Server, base string) {
	t.Helper()
	srv = startTestServer(t, &config.Config{Listen: []string{"127.0.0.1:0"}, SoloMode: solo})
	return srv, srv.PrimaryListenAddr()
}

const setupPassword = "correct-horse-battery-staple"

// A web page must not become the owner of a new Hub through DNS rebinding.
func TestUnclaimedHub_RefusesAnUnknownHostUntilSomebodyOwnsIt(t *testing.T) {
	t.Parallel()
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
			t.Parallel()
			_, base := startUnclaimedHub(t, tc.solo)
			_, port, err := net.SplitHostPort(base)
			require.NoError(t, err)

			for _, call := range []pageCall{
				{host: "attacker.example.test:" + port},
				{host: "attacker.example.test"},
				{host: "localhost.attacker.example.test"},
				// A reverse proxy can replace Host with the address of the Hub.
				{host: base, origin: "http://attacker.example.test"},
				{host: base, origin: "http://localhost.attacker.example.test:" + port},
				{host: base, origin: "null"},
			} {
				call.procedure, call.body = tc.procedure, tc.claim
				status, body := call.send(t, base)
				assert.Equal(t, http.StatusForbidden, status, "%+v", call)
				assert.Contains(t, body, "has no owner yet")
				assert.Contains(t, body, "http://localhost:"+port+"\n",
					"the message must give the port of the Hub, also when the request carries none")
				// An account that this command creates cannot own a solo Hub.
				assert.Equal(t, !tc.solo, strings.Contains(body, "create-admin"), body)
			}
			status, body := systemInfo("attacker.example.test:9443").send(t, base)
			assert.Equal(t, http.StatusForbidden, status, "no other route may answer either")
			assert.Contains(t, body, "http://localhost:9443\n", "a container can publish the Hub at another port")

			// The refusals claimed nothing, so the person at the Hub still can.
			local := "localhost:" + port
			status, body = pageCall{host: local, origin: "http://" + local, procedure: tc.procedure, body: tc.claim}.send(t, base)
			require.Equal(t, http.StatusOK, status, body)

			// The Hub has an owner now, and its administrator can open a public
			// name before public_url holds it.
			public := systemInfo("hub.example.test")
			public.origin = "https://hub.example.test"
			status, body = public.send(t, base)
			assert.Equal(t, http.StatusOK, status, body)
		})
	}
}

func TestUnclaimedHub_AnswersKnownHosts(t *testing.T) {
	t.Parallel()
	srv, base := startUnclaimedHub(t, false)
	_, port, err := net.SplitHostPort(base)
	require.NoError(t, err)
	info := func(host string) int {
		status, _ := systemInfo(host).send(t, base)
		return status
	}
	for _, host := range []string{base, "localhost:" + port, "app.localhost", "[::1]:" + port, "192.168.1.5:" + port} {
		assert.Equal(t, http.StatusOK, info(host), host)
	}
	assert.Equal(t, http.StatusForbidden, info("hub.example.test"))
	require.NoError(t, settings.KeyPublicURL.Set(t.Context(), srv.settings, "https://hub.example.test"))
	assert.Equal(t, http.StatusOK, info("hub.example.test"), "the operator wrote this name")
}

// A browser shows the refusal as a page. An RPC client shows only the status of a
// page, so it gets an RPC error in place of it.
func TestUnclaimedHub_ShowsTheRefusalInABrowser(t *testing.T) {
	t.Parallel()
	_, base := startUnclaimedHub(t, false)
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "http://"+base+"/", nil)
	require.NoError(t, err)
	req.Host = "hub.example.test"
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	page, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	assert.Equal(t, http.StatusMisdirectedRequest, resp.StatusCode)
	assert.Equal(t, "text/plain; charset=utf-8", resp.Header.Get("Content-Type"))
	assert.Equal(t, "no-store", resp.Header.Get("Cache-Control"))
	assert.Contains(t, string(page), "has no owner yet")
	assert.Contains(t, string(page), "http://"+strings.Replace(base, "127.0.0.1", "localhost", 1)+"\n")
}

// `leapmux daemon worker register` must stop at the refusal and show its reason, and
// not repeat the request until its time limit.
func TestUnclaimedHub_EndsTheRegistrationOfAWorker(t *testing.T) {
	t.Parallel()
	_, base := startUnclaimedHub(t, false)
	proxy := httptest.NewServer(&httputil.ReverseProxy{Rewrite: func(r *httputil.ProxyRequest) {
		r.SetURL(&url.URL{Scheme: "http", Host: base})
		r.Out.Host = "hub.example.test"
	}})
	t.Cleanup(proxy.Close)
	endpoint, err := hubtransport.New(proxy.URL)
	require.NoError(t, err)
	t.Cleanup(endpoint.CloseIdleConnections)

	_, err = workerhub.AwaitRegistrationApproval(testutil.WallClockContext(t), endpoint, workerhub.RegistrationApprovalOptions{
		Prompt: func(workerhub.RegistrationApprovalPrompt) { t.Error("the Hub gave a code") },
	})
	require.Equal(t, connect.CodePermissionDenied, connect.CodeOf(err), "%v", err)
	assert.ErrorContains(t, err, "has no owner yet")
}

// A caller without an account must not fill the log of a Hub that nobody owns.
func TestUnclaimedHub_WarnsOnceAboutRefusedRequests(t *testing.T) {
	_, base := startUnclaimedHub(t, false)
	logs := testutil.CaptureDefaultLogger(t)
	for range 3 {
		status, _ := systemInfo("attacker.example.test").send(t, base)
		require.Equal(t, http.StatusForbidden, status)
	}
	levels := map[string]int{}
	for line := range strings.Lines(logs.String()) {
		if strings.Contains(line, "refused a request for an unknown host name") {
			level, _, _ := strings.Cut(line[strings.Index(line, "level="):], " ")
			levels[level]++
		}
	}
	assert.Equal(t, map[string]int{"level=WARN": 1, "level=DEBUG": 2}, levels)
}

// An orchestrator can address a probe by a service name, and a probe grants nothing.
func TestUnclaimedHub_AnswersProbesForEveryHost(t *testing.T) {
	t.Parallel()
	_, base := startUnclaimedHub(t, false)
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
	t.Parallel()
	srv := startTestServer(t, &config.Config{SoloMode: true})
	client := leapmuxv1connect.NewAuthServiceClient(connect.NewClient(
		connecthttp.NewTransport(localIPCHTTPClient(t, srv, 0), "http://some-name", connecthttp.WithReadMaxBytes(0))))
	_, err := client.GetCurrentUser(t.Context(), &leapmuxv1.GetCurrentUserRequest{})
	require.NoError(t, err)
}

// Each request of a claimed Hub passes the guard, so the guard must not compare
// names for it.
func TestUnclaimedHostGuard_ComparesNoNameOnAClaimedHub(t *testing.T) {
	t.Parallel()
	guard := unclaimedHostGuard(false,
		func(context.Context) (bool, error) { return true, nil },
		func(_ context.Context, host string) bool {
			t.Errorf("the guard compared the name %q", host)
			return false
		},
		http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) }))

	answer := httptest.NewRecorder()
	guard.ServeHTTP(answer, httptest.NewRequest(http.MethodGet, "http://hub.example.test/", nil))
	assert.Equal(t, http.StatusNoContent, answer.Code)
}

// The procedure that claims the Hub reads the owner again, and that read can succeed.
// So a failed read of the guard must not admit a page.
func TestUnclaimedHostGuard_RefusesAnUnknownHostWhileTheOwnerIsUnreadable(t *testing.T) {
	t.Parallel()
	guard := unclaimedHostGuard(false,
		func(context.Context) (bool, error) { return false, errors.New("the database is locked") },
		func(_ context.Context, host string) bool { return host == "localhost" },
		http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) }))
	answer := func(target string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		guard.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, target, nil))
		return rec
	}

	refused := answer("http://attacker.example.test/")
	assert.Equal(t, http.StatusServiceUnavailable, refused.Code)
	assert.Contains(t, refused.Body.String(), "cannot read whether somebody owns it")
	assert.NotContains(t, refused.Body.String(), "the database is locked", "the cause belongs in the log")
	assert.Equal(t, http.StatusNoContent, answer("http://localhost/").Code)
}

func TestKnownHubHosts_ReadsOnlyTheTCPListenAddresses(t *testing.T) {
	t.Parallel()
	known := knownHubHosts(servicetest.NewSettingsManager(t, hubtestutil.OpenTestStore(t)), &config.Config{
		Listen: []string{"hub.internal:4327", "npipe:custom-hub", "unix:hub.sock"},
	})
	for host, want := range map[string]bool{
		"hub.internal":   true,
		"other.internal": false,
		// The scheme of a local listen address is no host name.
		"npipe": false,
		"unix":  false,
		"":      false,
	} {
		assert.Equal(t, want, known(t.Context(), host), host)
	}
}
