package cmd

import (
	"strings"
	"testing"

	"connectrpc.com/connect/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/cli/control"
	"github.com/leapmux/leapmux/internal/worker/channel"
)

// browserWorkerProcedures are the WorkerBrowserService calls that the browser
// leaves make over a Worker channel.
var browserWorkerProcedures = []string{
	leapmuxv1connect.WorkerBrowserServiceActOnBrowserProcedure,
	leapmuxv1connect.WorkerBrowserServiceInspectBrowserProcedure,
	leapmuxv1connect.WorkerBrowserServiceWaitForBrowserProcedure,
	leapmuxv1connect.WorkerBrowserServiceListBrowserTabsProcedure,
	leapmuxv1connect.WorkerBrowserServiceListBrowserDevServersProcedure,
	leapmuxv1connect.WorkerBrowserServiceReadBrowserDownloadProcedure,
	leapmuxv1connect.WorkerBrowserServiceOpenBrowserCdpEndpointProcedure,
	leapmuxv1connect.WorkerBrowserServiceListBrowserProfilesProcedure,
	leapmuxv1connect.WorkerBrowserServiceDeleteBrowserProfileProcedure,
}

// startBrowserHub starts a hub whose Worker worker-A answers the browser calls
// with w over its E2EE channel, and whose LocateTab answers with the browser
// tab testBrowserTabID on worker-A. The command runs outside a LeapMux tab, as
// the user, and reaches the hub with --hub.
func startBrowserHub(t *testing.T, w *fakeBrowserWorker) *hubChannelHarness {
	t.Helper()
	row := &leapmuxv1.WorkspaceTab{
		Tab:    &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_BROWSER, TabId: testBrowserTabID},
		TileId: "root-1", WorkerId: "worker-A", WorkspaceId: "ws-1",
	}
	hub := &recordingHub{
		workers:   []*leapmuxv1.Worker{{Id: "worker-A", Online: true}},
		locateTab: row,
		tabs:      []*leapmuxv1.WorkspaceTab{row},
	}
	h := startHubChannelHarness(t, hub, w)
	for _, procedure := range browserWorkerProcedures {
		h.dispatcher.Handle(procedure, channel.Registration{}, w.DispatchWith)
	}
	return h
}

// Outside a LeapMux tab no calling tab exists, so no browser tab is the
// default and no tab is there for a new one to follow. Each leaf that would
// need one says what to give instead, and calls no Worker.
func TestBrowserLeaves_OutsideATabNeedAnExplicitTab(t *testing.T) {
	for _, tc := range []struct {
		args    []string
		message string
	}{
		{[]string{"click", "e5"}, "give the browser tab with --tab"},
		{[]string{"snapshot"}, "give the browser tab with --tab"},
		{[]string{"wait", "--text", "Saved"}, "give the browser tab with --tab"},
		{[]string{"page", "list"}, "give the browser tab with --tab"},
		{[]string{"close"}, "give the browser tab with --tab"},
		{[]string{"open", "--new", "http://localhost:5173/"}, "give the tab that the new browser tab follows with --after"},
		// Outside a tab, open navigates no default tab: it can only create one.
		{[]string{"open", "http://localhost:5173/"}, "give the tab that the new browser tab follows with --after"},
	} {
		t.Run(strings.Join(tc.args, " "), func(t *testing.T) {
			w := &fakeBrowserWorker{}
			h := startBrowserHub(t, w)
			args := append(append([]string{"browser"}, tc.args...), "--hub", h.url, "--worker", "worker-A")
			f := runControl(t, args...).requireFailure(t, cli.CodeUsage)
			assert.Equal(t, tc.message, f.Message)
			assert.NotEmpty(t, f.Hints, "the failure says where to find a tab")
			assert.Empty(t, w.methods())
		})
	}
}

// Outside a tab, `list` lists every browser tab of the selected Worker over
// its E2EE channel, and a leaf with --tab acts on that tab, with the full id
// of the tab in its request.
func TestBrowserLeaves_OutsideATabActThroughTheWorkerChannel(t *testing.T) {
	w := &fakeBrowserWorker{}
	h := startBrowserHub(t, w)

	data := runControl(t, "browser", "list", "--hub", h.url, "--worker", "worker-A").Data(t)
	tabs, ok := data["tabs"].([]any)
	require.True(t, ok)
	require.Len(t, tabs, 1)
	assert.Equal(t, testBrowserTabID, tabs[0].(map[string]any)["tab_id"])

	runControl(t, "browser", "click", "e5", "--tab", cli.ShortID(testBrowserTabID), "--hub", h.url).Data(t)
	actions := recordedActions(t, w)
	require.Len(t, actions, 1)
	assert.Equal(t, testBrowserTabID, actions[0].GetTarget().GetTabId())

	data = runControl(t, "browser", "wait", "--text", "Saved", "--tab", testBrowserTabID, "--hub", h.url).Data(t)
	assert.Equal(t, true, data["met"], "a wait runs over the E2EE channel, where the untimed lane changes nothing")
	waits := recordedWaits(t, w)
	require.Len(t, waits, 1)
	assert.Equal(t, testBrowserTabID, waits[0].GetTarget().GetTabId())
}

// A Worker's refusal over the E2EE channel exits with 5, as it does over the
// tab socket: both transports report the Worker's in-band code.
func TestBrowserLeaves_OutsideATabMapTheWorkersRefusal(t *testing.T) {
	const message = "the user controls this browser tab"
	w := &fakeBrowserWorker{answers: map[string]func([]byte) (proto.Message, error){
		leapmuxv1connect.WorkerBrowserServiceActOnBrowserProcedure: func([]byte) (proto.Message, error) {
			return nil, connect.NewError(connect.CodeFailedPrecondition, message)
		},
	}}
	h := startBrowserHub(t, w)

	f := runControl(t, "browser", "click", "e5", "--tab", testBrowserTabID, "--hub", h.url).requireFailure(t, cli.CodeBrowserRefused)
	assert.Equal(t, message, f.Message)
}

// Outside a tab the CLI can run on another machine than the Worker, so
// upload refuses a relative path before any call.
func TestBrowserUpload_OutsideATabRefusesARelativePath(t *testing.T) {
	w := &fakeBrowserWorker{}
	h := startBrowserHub(t, w)

	f := runControl(t, "browser", "upload", "e11", "fixture.png", "--tab", testBrowserTabID, "--hub", h.url).requireFailure(t, cli.CodeUsage)
	assert.Equal(t, `"fixture.png" is not an absolute path`, f.Message)
	assert.Empty(t, w.methods())
}

// Outside a tab, run passes the root flags that it gets, such as --hub, to
// each line, so every line reaches the same hub; --tab passes too.
func TestBrowserRun_OutsideATabPassesTheHubToEachLine(t *testing.T) {
	w := &fakeBrowserWorker{}
	h := startBrowserHub(t, w)
	// A second stored credential leaves the CLI with no default hub, so only
	// a line that receives --hub reaches the hub of the harness.
	require.NoError(t, control.SaveCredentials("https://second-hub.example.test", control.CredentialFile{
		HubURL: "https://second-hub.example.test", AccessToken: "lmx_test_other", UserID: hubChannelUser,
	}))
	bare := runControl(t, "browser", "click", "e5", "--tab", testBrowserTabID)
	require.NotEqual(t, cli.ExitOK, bare.Code, "a command without --hub reaches no hub: %s", bare.Stdout)
	require.Empty(t, w.methods())

	o := runControlIn(t, "click e5\nsnapshot\n", "browser", "run", "--hub", h.url, "--tab", testBrowserTabID)
	require.Equal(t, cli.ExitOK, o.Code, "stdout: %s\nstderr: %s", o.Stdout, o.Stderr)
	assert.Equal(t, []string{
		leapmuxv1connect.WorkerBrowserServiceActOnBrowserProcedure,
		leapmuxv1connect.WorkerBrowserServiceInspectBrowserProcedure,
	}, w.methods())
	actions := recordedActions(t, w)
	require.Len(t, actions, 1)
	assert.Equal(t, testBrowserTabID, actions[0].GetTarget().GetTabId())
}
