package cmd

import (
	"testing"

	"connectrpc.com/connect/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"

	"github.com/leapmux/leapmux/channelwire"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/cli"
)

// recordedRegistrations decodes every RegisterTabPayload request that w
// received.
func recordedRegistrations(t *testing.T, w *fakeBrowserWorker) []*leapmuxv1.RegisterTabPayloadRequest {
	t.Helper()
	var out []*leapmuxv1.RegisterTabPayloadRequest
	for _, call := range w.recorded(leapmuxv1connect.WorkerPrivateServiceRegisterTabPayloadProcedure) {
		out = append(out, decodeCall(t, call, &leapmuxv1.RegisterTabPayloadRequest{}).(*leapmuxv1.RegisterTabPayloadRequest))
	}
	return out
}

// Only a missing default browser tab makes `open` create one. Any other
// failure of the navigation, such as a refusal because the user controls the
// tab, ends the command with that failure, and no tab opens.
func TestBrowserOpen_KeepsAnyOtherFailureOfTheDefaultTab(t *testing.T) {
	for _, tc := range []struct {
		code connect.Code
		want cli.Code
	}{
		{connect.CodeFailedPrecondition, cli.CodeBrowserRefused},
		{connect.CodePermissionDenied, cli.CodePermissionDenied},
		{connect.CodeInvalidArgument, cli.CodeInvalidArgument},
		{connect.CodeNotFound, cli.CodeNotFound},
	} {
		t.Run(tc.code.String(), func(t *testing.T) {
			const message = "the user controls this browser tab"
			w := &fakeBrowserWorker{answers: map[string]func([]byte) (proto.Message, error){
				leapmuxv1connect.WorkerBrowserServiceActOnBrowserProcedure: func([]byte) (proto.Message, error) {
					return nil, connect.NewError(tc.code, message)
				},
			}}
			startBrowserIPC(t, &recordingHub{locateTab: testAgentTabRow()}, w)

			f := runControl(t, "browser", "open", "http://localhost:5173/").requireFailure(t, tc.want)
			assert.Equal(t, message, f.Message)
			assert.Equal(t, []string{leapmuxv1connect.WorkerBrowserServiceActOnBrowserProcedure}, w.methods(), "no tab opens")
		})
	}
}

// A reveal is a hint to the open windows: when it fails, the navigation still
// succeeded, and `open` reports it.
func TestBrowserOpen_SucceedsWhenTheRevealFails(t *testing.T) {
	w := &fakeBrowserWorker{answers: map[string]func([]byte) (proto.Message, error){
		leapmuxv1connect.WorkerPrivateServiceRevealTabProcedure: func([]byte) (proto.Message, error) {
			return nil, connect.NewError(connect.CodeUnavailable, "no window is open")
		},
	}}
	startBrowserIPC(t, &recordingHub{}, w)

	data := runControl(t, "browser", "open", "http://localhost:5173/", "--focus").Data(t)
	assert.Equal(t, false, data["created"])
	target, ok := data["target"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, testBrowserTabID, target["tab_id"])
	assert.Len(t, w.recorded(leapmuxv1connect.WorkerPrivateServiceRevealTabProcedure), 1, "the reveal was tried")
}

// `open --new --focus` reveals the new browser tab after the Worker registers
// it; without --focus, nothing reveals it.
func TestBrowserOpen_NewWithFocusRevealsTheNewTab(t *testing.T) {
	w := &fakeBrowserWorker{}
	startBrowserIPC(t, &recordingHub{locateTab: testAgentTabRow()}, w)

	data := runControl(t, "browser", "open", "--new", "--focus", "http://localhost:5173/").Data(t)
	assert.Equal(t, []string{
		leapmuxv1connect.WorkerPrivateServiceRegisterTabPayloadProcedure,
		leapmuxv1connect.WorkerPrivateServiceRevealTabProcedure,
	}, w.methods())
	registrations := recordedRegistrations(t, w)
	require.Len(t, registrations, 1)
	newTabID := registrations[0].GetCreation().GetTabId()
	require.NotEmpty(t, newTabID)
	reveal := decodeCall(t, w.recorded(leapmuxv1connect.WorkerPrivateServiceRevealTabProcedure)[0], &leapmuxv1.RevealTabRequest{}).(*leapmuxv1.RevealTabRequest)
	assert.Equal(t, newTabID, reveal.GetTabId(), "the reveal shows the new tab")
	target, ok := data["target"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, newTabID, target["tab_id"])
}

// --after puts the new browser tab right after that tab, in its workspace and
// tile, and the result states where the Worker placed it. The browser still
// runs on the Worker of this tab.
func TestBrowserOpen_AfterFlagPlacesTheNewTabAfterThatTab(t *testing.T) {
	neighborID := fullTestID("neighbor")
	neighbor := &leapmuxv1.WorkspaceTab{
		Tab:    &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_TERMINAL, TabId: neighborID},
		TileId: "tile-2", WorkerId: "worker-A", WorkspaceId: "ws-2",
	}
	w := &fakeBrowserWorker{}
	startBrowserIPC(t, &recordingHub{locateTab: neighbor}, w)

	data := runControl(t, "browser", "open", "--after", neighborID, "http://localhost:5173/").Data(t)
	registrations := recordedRegistrations(t, w)
	require.Len(t, registrations, 1)
	placement := registrations[0].GetCreation().GetPlacement()
	assert.Equal(t, leapmuxv1.TabInsertion_TAB_INSERTION_AFTER, placement.GetInsertion())
	assert.Equal(t, neighborID, placement.GetRelativeTabId())
	assert.False(t, placement.PreferRelativeTab)
	assert.Equal(t, "ws-2", placement.GetWorkspaceId())
	assert.Equal(t, "tile-2", placement.GetTileId())
	assert.Equal(t, "ws-2", data["workspace_id"])
	assert.Equal(t, "root-1", data["tile_id"], "the result states the tile of the Worker's publication")
	assert.Equal(t, "n", data["position"])
}

func TestBrowserOpen_PlacesTheNewTabAtTheExplicitDestination(t *testing.T) {
	for _, tileID := range []string{"ws-root", "fw-b"} {
		t.Run(tileID, func(t *testing.T) {
			w := &fakeBrowserWorker{}
			startBrowserIPC(t, &recordingHub{locateTab: testAgentTabRow(), layout: floatingWindowFixture()}, w)

			data := runControl(t, "browser", "open", "--tile", tileID, "http://localhost:5173/").Data(t)
			assert.Equal(t, true, data["created"])
			assert.Equal(t, []string{leapmuxv1connect.WorkerPrivateServiceRegisterTabPayloadProcedure}, w.methods())
			registrations := recordedRegistrations(t, w)
			require.Len(t, registrations, 1)
			placement := registrations[0].GetCreation().GetPlacement()
			assert.Equal(t, "ws-1", placement.GetWorkspaceId())
			assert.Equal(t, tileID, placement.GetTileId())
			assert.Equal(t, leapmuxv1.TabInsertion_TAB_INSERTION_LAST, placement.GetInsertion())
			assert.Equal(t, "http://localhost:5173/", registrations[0].GetPayload().GetBrowser().GetUrl())
		})
	}
}

// A --network prefix that matches no Worker fails before the new tab is
// registered.
func TestBrowserOpen_NetworkFlagRefusesAnUnknownWorker(t *testing.T) {
	w := &fakeBrowserWorker{}
	startBrowserIPCWithSibling(t, &recordingHub{locateTab: testAgentTabRow()}, w, &fakeBrowserWorker{})

	runControl(t, "browser", "open", "--network", "worker-Z", "http://localhost:5173/").requireFailure(t, cli.CodeNotFound)
	assert.Empty(t, recordedRegistrations(t, w))
}

// The Worker's refusal of a new browser tab, such as at its limit of tabs,
// exits with 5, as every browser refusal does; a grant without the scope
// exits with 3.
func TestBrowserOpen_MapsTheWorkersRefusalOfANewTab(t *testing.T) {
	for _, tc := range []struct {
		code connect.Code
		want cli.Code
	}{
		{connect.CodeFailedPrecondition, cli.CodeBrowserRefused},
		{connect.CodePermissionDenied, cli.CodePermissionDenied},
	} {
		t.Run(tc.code.String(), func(t *testing.T) {
			const message = "this Worker runs the most browser tabs that it may"
			w := &fakeBrowserWorker{answers: map[string]func([]byte) (proto.Message, error){
				leapmuxv1connect.WorkerPrivateServiceRegisterTabPayloadProcedure: func([]byte) (proto.Message, error) {
					return nil, connect.NewError(tc.code, message)
				},
			}}
			startBrowserIPC(t, &recordingHub{locateTab: testAgentTabRow()}, w)

			f := runControl(t, "browser", "open", "--new", "http://localhost:5173/").requireFailure(t, tc.want)
			assert.Equal(t, message, f.Message)
		})
	}
}

// A Worker that publishes a different tab than the one that the command
// created fails the command; it does not report the other tab as opened.
func TestBrowserOpen_RefusesAPublicationOfAnotherTab(t *testing.T) {
	w := &fakeBrowserWorker{answers: map[string]func([]byte) (proto.Message, error){
		leapmuxv1connect.WorkerPrivateServiceRegisterTabPayloadProcedure: func([]byte) (proto.Message, error) {
			return &leapmuxv1.RegisterTabPayloadResponse{Publication: &leapmuxv1.PublishedTab{
				Tab:         &leapmuxv1.TabIdent{TabId: fullTestID("someone-else"), TabType: leapmuxv1.TabType_TAB_TYPE_BROWSER},
				WorkspaceId: "ws-1", TileId: "root-1", Position: "n",
			}}, nil
		},
	}}
	startBrowserIPC(t, &recordingHub{locateTab: testAgentTabRow()}, w)

	f := runControl(t, "browser", "open", "--new", "http://localhost:5173/").Failure(t)
	assert.Contains(t, f.Message, "the Worker returned a publication for a different tab")
}

// On another Worker, a missing default browser tab also makes `open` create
// one there: the Worker's explicit result reaches the caller through the relay.
func TestBrowserOpen_CreatesATabOnTheWorkerWhoseDefaultTabIsMissing(t *testing.T) {
	local := &fakeBrowserWorker{}
	remote := &fakeBrowserWorker{answers: map[string]func([]byte) (proto.Message, error){
		leapmuxv1connect.WorkerBrowserServiceActOnBrowserProcedure: func([]byte) (proto.Message, error) {
			return nil, &channelwire.RPCError{
				Code:    int32(codes.NotFound),
				Message: "this tab owns no browser tab and is bound to none",
				Domain:  leapmuxv1.RpcErrorDomain_RPC_ERROR_DOMAIN_BROWSER,
				Reason:  leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_NO_DEFAULT_BROWSER,
			}
		},
	}}
	startBrowserIPCWithSibling(t, &recordingHub{locateTab: testAgentTabRow()}, local, remote)

	data := runControl(t, "browser", "open", "--worker", "worker-B", "http://localhost:5173/").Data(t)
	assert.Equal(t, true, data["created"])
	assert.Empty(t, local.methods(), "nothing reaches the Worker of this tab")
	assert.Equal(t, []string{
		leapmuxv1connect.WorkerBrowserServiceActOnBrowserProcedure,
		leapmuxv1connect.WorkerPrivateServiceRegisterTabPayloadProcedure,
	}, remote.methods())
}

func TestBrowserOpen_KeepsAnUnknownPageFailure(t *testing.T) {
	w := &fakeBrowserWorker{answers: map[string]func([]byte) (proto.Message, error){
		leapmuxv1connect.WorkerBrowserServiceActOnBrowserProcedure: func([]byte) (proto.Message, error) {
			return nil, connect.NewError(connect.CodeNotFound, "no page p9")
		},
	}}
	startBrowserIPC(t, &recordingHub{locateTab: testAgentTabRow()}, w)

	f := runControl(t, "browser", "open", "--page", "p9", "http://localhost:5173/").requireFailure(t, cli.CodeNotFound)
	assert.Equal(t, "no page p9", f.Message)
	assert.Empty(t, recordedRegistrations(t, w))
}

func TestBrowserOpen_ForwardsAnExpectedURLAndPreservesARefusal(t *testing.T) {
	w := &fakeBrowserWorker{answers: map[string]func([]byte) (proto.Message, error){
		leapmuxv1connect.WorkerBrowserServiceActOnBrowserProcedure: func([]byte) (proto.Message, error) {
			return nil, connect.NewError(connect.CodeFailedPrecondition, "the page no longer matches the expected URL")
		},
	}}
	startBrowserIPC(t, &recordingHub{locateTab: testAgentTabRow()}, w)

	f := runControl(t, "browser", "open", "http://localhost:5173/next", "--expect-url", "http://localhost:5173/current").requireFailure(t, cli.CodeBrowserRefused)
	assert.Equal(t, "the page no longer matches the expected URL", f.Message)
	calls := w.recorded(leapmuxv1connect.WorkerBrowserServiceActOnBrowserProcedure)
	require.Len(t, calls, 1)
	req := decodeCall(t, calls[0], &leapmuxv1.ActOnBrowserRequest{}).(*leapmuxv1.ActOnBrowserRequest)
	assert.Equal(t, "http://localhost:5173/current", req.GetExpectUrlPrefix())
	assert.Empty(t, recordedRegistrations(t, w))
}

func TestBrowserOpen_RejectsGuardWithNewTabFlags(t *testing.T) {
	w := &fakeBrowserWorker{}
	startBrowserIPC(t, &recordingHub{}, w)
	for _, flags := range [][]string{{"--new"}, {"--network", "other"}, {"--after", "self"}, {"--tile", "tile-2"}} {
		args := append([]string{"browser", "open", "http://localhost:5173/next", "--expect-url", "http://localhost:5173/current"}, flags...)
		f := runControl(t, args...).requireFailure(t, cli.CodeUsage)
		assert.Contains(t, f.Message, "excludes --expect-url")
	}
	assert.Empty(t, w.methods())
}
