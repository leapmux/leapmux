// Package solotest starts a solo Hub and Worker for the integration tests of
// other packages. Its name ends in "test", so it counts as test support: only
// test files may import it (see testutil.IsTestSupportPackage).
package solotest

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/http/cookiejar"
	"os"
	"path/filepath"
	"testing"
	"time"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/devtools"
	"github.com/leapmux/leapmux/devtools/devtoolstest"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/locallisten/locallistentest"
	"github.com/leapmux/leapmux/solo"
)

// LoginPassword signs in to the temporary loopback Hub that Start creates.
const LoginPassword = "correct-horse-battery-staple"

// soloStopBudget is the ceiling on solo teardown.
//
// A healthy stop measures ~1.1s, and almost none of that is our work: it is
// net/http's fixed 1s HTTP/2 GOAWAY grace (http2goAwayTimeout), which
// Server.Shutdown waits out on the worker's h2c connection. Only ~50ms is
// listener and store close, and that did not move under 4x CPU
// oversubscription. So the discriminating band is [1.1s, 10s] -- the hub's own
// HTTP drain timeout -- and 8s sits far enough above the floor to survive a
// loaded runner while still failing a stop that is waiting out the drain.
//
// This is the only solo bootstrap whose worker is fully CONNECTED by the time
// Stop runs; backend/solo's own tests tear down before the worker's h2c
// connection exists, so the same budget there would assert nothing.
const soloStopBudget = 8 * time.Second

// Instance holds the addresses, the IDs and the authenticated client of the
// solo Hub and Worker that Start runs. A caller reads each field by its name,
// so it cannot swap two of the IDs or URLs by position.
type Instance struct {
	// HubURL is the http:// base URL of the Hub's TCP listener.
	HubURL string
	// LocalListenURL is the URL of the Hub's local listener: unix:<path> on
	// Unix, npipe:<name> on Windows.
	LocalListenURL string
	// UserID identifies the solo account that first-password setup created.
	UserID string
	// WorkerID identifies the solo Worker, which is online when Start returns.
	WorkerID            string
	WorkerDataDirectory string
	// HTTPClient carries the session cookie of the solo account, so a request
	// through it authenticates as UserID.
	HTTPClient *http.Client
}

// Start starts a solo Hub+Worker instance for integration testing.
//
// It calls t.Setenv, so a test that calls it cannot run in parallel.
func Start(t testing.TB) Instance {
	t.Helper()

	// The data directory of the instance. The Hub binds no socket in it,
	// because LEAPMUX_HUB_LISTEN below gives it a short local socket.
	dataDir, err := os.MkdirTemp("", "lm")
	require.NoError(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(dataDir) })

	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)

	// Find a free port.
	ln, listenErr := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, listenErr)
	addr := ln.Addr().String()
	_ = ln.Close()

	// Both entries in the bind set: the TCP address the tests dial over HTTP,
	// and a short-path local socket (the deep default path would exceed
	// macOS's 104-byte sun_path limit). The list is the bind set, so naming
	// only one of them would drop the other.
	t.Setenv("LEAPMUX_HUB_LISTEN", addr+","+locallistentest.UniqueListenURL(t, "leapmux-test"))

	setupHome := t.TempDir()
	inst, err := solo.Start(ctx, solo.Config{
		Listen:     addr,
		ConfigFile: dataDir + "/solo.yaml",
		Args:       []string{"--data-dir", dataDir},
		SetupAccount: func(context.Context) (devtools.Account, error) {
			return devtoolstest.WithDefaultDataRoot(devtools.Account{
				ID:             "solotest",
				Name:           "solotest",
				Home:           setupHome,
				InstallationID: "solotest",
				LocalData:      setupHome,
				RoamingData:    setupHome,
				Documents:      setupHome,
			}), nil
		},
	})
	require.NoError(t, err)
	t.Cleanup(func() {
		// The budget detects a full Hub HTTP drain when an idle worker leaves
		// Connect open. Worker work can also exceed it. Report the delay, then
		// join Stop before later cleanup removes the data directory.
		stopped := make(chan error, 1)
		go func() { stopped <- inst.Stop() }()
		select {
		case err := <-stopped:
			require.NoError(t, err)
		case <-time.After(soloStopBudget):
			t.Errorf("solo shutdown exceeded its %s budget", soloStopBudget)
			require.NoError(t, <-stopped, "the timed-out shutdown must still finish before fixture cleanup returns")
		}
	})

	hubURL := "http://" + addr
	localListenURL := inst.LocalListenURL()

	// Wait for Hub to be ready.
	require.NoError(t, waitForHTTP(hubURL, 30*time.Second))

	jar, err := cookiejar.New(nil)
	require.NoError(t, err)
	apiClient := &http.Client{Timeout: 10 * time.Second, Jar: jar}
	// One Connect client serves every service below, with the session cookie
	// of the jar.
	rpc := connect.NewClient(connecthttp.NewTransport(apiClient, hubURL, connecthttp.WithReadMaxBytes(0)))
	authClient := leapmuxv1connect.NewAuthServiceClient(rpc)
	ctx, info := connect.NewClientContext(ctx)
	_, err = authClient.SetInitialSoloPassword(ctx, &leapmuxv1.SetInitialSoloPasswordRequest{Password: LoginPassword})
	require.NoError(t, err)
	require.NotEmpty(t, info.ResponseHeader().Get("Set-Cookie"))

	meResp, err := authClient.GetCurrentUser(ctx, &leapmuxv1.GetCurrentUserRequest{})
	require.NoError(t, err)
	userID := meResp.GetSessionReport().GetUser().GetId()
	require.NotEmpty(t, userID)

	// Get worker ID by listing workers (poll until online).
	//
	// The 30s budget below is the ceiling for a wedged worker; the tick is
	// what every healthy run actually pays. A locally spawned worker connects
	// in tens of milliseconds, so a 500ms tick spent nearly all of its time
	// asleep after the worker was already up -- twice, once here and once for
	// the handshake params -- on every test that starts this fixture.
	mgmtClient := leapmuxv1connect.NewWorkerManagementServiceClient(rpc)
	var wID string
	require.Eventually(t, func() bool {
		listResp, listErr := mgmtClient.ListWorkers(ctx, &leapmuxv1.ListWorkersRequest{})
		if listErr != nil {
			return false
		}
		for _, w := range listResp.GetWorkers() {
			if w.GetOnline() {
				wID = w.GetId()
				return true
			}
		}
		return false
	}, 30*time.Second, 10*time.Millisecond, "worker did not come online in time")

	// The hub lists a worker online only after its hello, so an online
	// worker's handshake parameters carry its key.
	channelClient := leapmuxv1connect.NewChannelServiceClient(rpc)
	resp, keyErr := channelClient.GetWorkerHandshakeParams(ctx, &leapmuxv1.GetWorkerHandshakeParamsRequest{WorkerId: wID})
	require.NoError(t, keyErr)
	require.NotEmpty(t, resp.GetKeys().GetP521(), "an online worker's handshake parameters carry its key")

	return Instance{
		WorkerDataDirectory: filepath.Join(dataDir, "worker"),
		HubURL:              hubURL,
		LocalListenURL:      localListenURL,
		UserID:              userID,
		WorkerID:            wID,
		HTTPClient:          &http.Client{Jar: jar},
	}
}

func waitForHTTP(url string, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	client := &http.Client{Timeout: 2 * time.Second}
	for time.Now().Before(deadline) {
		resp, err := client.Get(url)
		if err == nil {
			_ = resp.Body.Close()
			return nil
		}
		time.Sleep(10 * time.Millisecond)
	}
	return fmt.Errorf("server at %s not ready after %v", url, timeout)
}
