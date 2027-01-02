package service

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/rpcaccess"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/artifact"
	"github.com/leapmux/leapmux/internal/worker/browser"
	"github.com/leapmux/leapmux/internal/worker/channel"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/leapmux/leapmux/util/drain"
)

const browserServicePrefix = "/leapmux.v1.WorkerBrowserService/"

// usersOnlyBrowserMethods are the methods of Design → The user and the
// agents that only a user may call.
var usersOnlyBrowserMethods = []string{
	leapmuxv1connect.WorkerBrowserServiceSendBrowserInputProcedure,
	leapmuxv1connect.WorkerBrowserServiceSetBrowserControlProcedure,
	leapmuxv1connect.WorkerBrowserServiceBindBrowserTabProcedure,
	leapmuxv1connect.WorkerBrowserServiceSetBrowserPickerProcedure,
	leapmuxv1connect.WorkerBrowserServiceProvideBrowserFilesProcedure,
}

// browserRelayedCaller is a call that a sibling Worker relays for one of its
// tabs: the delegation ceiling, with the source that the sibling states.
func browserRelayedCaller(source string) channel.Caller {
	caller := channel.LocalIPCCaller(userid.MustNew("user-1"))
	caller.RelayWorkerID = "worker-2"
	caller.SourceTabID = source
	return caller
}

func setupBrowserService(t *testing.T, opts ...setupOption) (*Service, *testServiceDispatcher, *fakeBrowserManager) {
	t.Helper()
	svc, d, _ := setupTestService(t, opts...)
	svc.BrowserEnabled = true
	fake := newFakeBrowserManager(svc)
	svc.Browsers = fake
	return svc, d, fake
}

// browserRequest is a minimal valid request of each method for tabID.
func browserRequest(method, tabID string) proto.Message {
	target := &leapmuxv1.BrowserTarget{TabId: tabID}
	switch method {
	case leapmuxv1connect.WorkerBrowserServiceWatchBrowserProcedure:
		return &leapmuxv1.WatchBrowserRequest{TabId: tabID, View: &leapmuxv1.BrowserViewSize{Width: 800, Height: 600, DevicePixelRatio: 1}}
	case leapmuxv1connect.WorkerBrowserServiceSendBrowserInputProcedure:
		return &leapmuxv1.SendBrowserInputRequest{TabId: tabID, ViewerId: "viewer-1", Seq: 1}
	case leapmuxv1connect.WorkerBrowserServiceSetBrowserControlProcedure:
		return &leapmuxv1.SetBrowserControlRequest{TabId: tabID, Controller: leapmuxv1.BrowserController_BROWSER_CONTROLLER_USER}
	case leapmuxv1connect.WorkerBrowserServiceBindBrowserTabProcedure:
		return &leapmuxv1.BindBrowserTabRequest{TabId: tabID}
	case leapmuxv1connect.WorkerBrowserServiceInspectBrowserProcedure:
		return &leapmuxv1.InspectBrowserRequest{Target: target, Query: &leapmuxv1.InspectBrowserRequest_Snapshot{Snapshot: &leapmuxv1.BrowserSnapshotQuery{}}}
	case leapmuxv1connect.WorkerBrowserServiceActOnBrowserProcedure:
		return &leapmuxv1.ActOnBrowserRequest{Target: target, Action: &leapmuxv1.ActOnBrowserRequest_NavigateUrl{NavigateUrl: "about:blank"}}
	case leapmuxv1connect.WorkerBrowserServiceWaitForBrowserProcedure:
		return &leapmuxv1.WaitForBrowserRequest{Target: target, Condition: &leapmuxv1.WaitForBrowserRequest_DelayMs{DelayMs: 1}}
	case leapmuxv1connect.WorkerBrowserServiceListBrowserTabsProcedure:
		return &leapmuxv1.ListBrowserTabsRequest{}
	case leapmuxv1connect.WorkerBrowserServiceListBrowserProfilesProcedure:
		return &leapmuxv1.ListBrowserProfilesRequest{}
	case leapmuxv1connect.WorkerBrowserServiceCreateBrowserProfileProcedure:
		return &leapmuxv1.CreateBrowserProfileRequest{Name: "Profile"}
	case leapmuxv1connect.WorkerBrowserServiceUpdateBrowserProfileProcedure:
		return &leapmuxv1.UpdateBrowserProfileRequest{ProfileId: "profile-1", Name: "Renamed"}
	case leapmuxv1connect.WorkerBrowserServiceDeleteBrowserProfileProcedure:
		return &leapmuxv1.DeleteBrowserProfileRequest{ProfileId: "profile-1"}
	case leapmuxv1connect.WorkerBrowserServiceSetBrowserPickerProcedure:
		return &leapmuxv1.SetBrowserPickerRequest{TabId: tabID, Active: true, ActivationId: "activation-1"}
	case leapmuxv1connect.WorkerBrowserServiceListBrowserDevServersProcedure:
		return &leapmuxv1.ListBrowserDevServersRequest{}
	case leapmuxv1connect.WorkerBrowserServiceReadBrowserRecordingProcedure:
		return &leapmuxv1.ReadBrowserRecordingRequest{TabId: tabID, Read: readStills("recording1")}
	case leapmuxv1connect.WorkerBrowserServiceReadBrowserDownloadProcedure:
		return &leapmuxv1.ReadBrowserDownloadRequest{TabId: tabID, DownloadId: "download1"}
	case leapmuxv1connect.WorkerBrowserServiceProvideBrowserFilesProcedure:
		return &leapmuxv1.ProvideBrowserFilesRequest{TabId: tabID, ChooserId: "chooser1"}
	case leapmuxv1connect.WorkerBrowserServiceOpenBrowserCdpEndpointProcedure:
		return &leapmuxv1.OpenBrowserCdpEndpointRequest{TabId: tabID}
	case leapmuxv1connect.WorkerBrowserServiceCheckBrowserCloseProcedure:
		return &leapmuxv1.CheckBrowserCloseRequest{TabIds: []string{tabID}}
	case leapmuxv1connect.WorkerBrowserServiceCaptureBrowserReportProcedure:
		return &leapmuxv1.CaptureBrowserReportRequest{Target: target}
	case leapmuxv1connect.WorkerBrowserServiceCaptureBrowserViewportMatrixProcedure:
		return &leapmuxv1.CaptureBrowserViewportMatrixRequest{Target: target}
	}
	panic("no request for " + method)
}

// registeredBrowserMethods lists the methods of WorkerBrowserService that
// registerAllWithGuards installs.
func registeredBrowserMethods(t *testing.T, svc *Service) []string {
	t.Helper()
	var methods []string
	for method := range registerAllWithGuards(channel.NewDispatcher(), svc) {
		if strings.HasPrefix(method, browserServicePrefix) {
			methods = append(methods, method)
		}
	}
	require.NotEmpty(t, methods)
	return methods
}

// callBrowser dispatches a method and waits for its answer; a WatchBrowser
// stream is cancelled once it sent its first message.
func callBrowser(t *testing.T, d *testServiceDispatcher, caller channel.Caller, method string, req proto.Message) *testResponseWriter {
	t.Helper()
	w := newTestWriter()
	if method != leapmuxv1connect.WorkerBrowserServiceWatchBrowserProcedure {
		dispatchBrowserCaller(d, caller, method, req, w)
		return w
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		dispatchBrowserCaller(d, caller, method, req, w)
	}()
	eventuallyTrue(t, "the first stream message or an error", func() bool {
		select {
		case <-done:
			return true
		default:
		}
		w.mu.Lock()
		defer w.mu.Unlock()
		return len(w.streams) > 0 || len(w.errors) > 0
	})
	w.deliverStreamRequest(nil, true)
	<-done
	return w
}

func eventuallyTrue(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(5 * time.Millisecond) // Polls a handler goroutine
	}
}

// browserAnswerError is the error that a call answered, in either shape;
// zero for none.
func browserAnswerError(w *testResponseWriter) testError {
	rejections := w.rejections()
	if len(rejections) == 0 {
		return testError{}
	}
	return rejections[0]
}

func requireBrowserCode(t *testing.T, w *testResponseWriter, code codes.Code, contains string) {
	t.Helper()
	got := browserAnswerError(w)
	assert.Equal(t, int32(code), got.code, "message: %q", got.message)
	if contains != "" {
		assert.Contains(t, got.message, contains)
	}
}

func lastResponsePayload(t *testing.T, w *testResponseWriter) []byte {
	t.Helper()
	responses := w.responsesSnapshot()
	require.NotEmpty(t, responses)
	return responses[len(responses)-1].GetPayload()
}

func requireBrowserAllowed(t *testing.T, w *testResponseWriter, method string) {
	t.Helper()
	got := browserAnswerError(w)
	assert.Zerof(t, got.code, "%s answered %q", method, got.message)
}

func TestBrowserUsersOnlyMethodsRefuseEveryAgent(t *testing.T) {
	t.Parallel()
	svc, d, fake := setupBrowserService(t)
	registerStoredBrowserTab(t, svc, "b-1", "agent-tab")

	for _, method := range usersOnlyBrowserMethods {
		declared, ok := rpcaccess.Lookup(method)
		require.True(t, ok)
		assert.Equal(t, leapmuxv1.Scope_SCOPE_BROWSER_WRITE, declared.Access.GetScope(), "%s must declare browser:write", method)
		for name, caller := range map[string]channel.Caller{
			"tab":     browserAgentCaller("agent-tab"),
			"quake":   browserQuakeCaller(),
			"relayed": browserRelayedCaller("agent-tab"),
		} {
			w := callBrowser(t, d, caller, method, browserRequest(method, "b-1"))
			requireBrowserCode(t, w, codes.PermissionDenied, "")
			assert.Empty(t, fake.registrations(), "%s from the %s caller reached the handler", method, name)
		}
	}
}

// tabResolvingMethods are the browser methods that an agent may call and
// that resolve a tab: every method but the users-only ones and the two lists.
func tabResolvingMethods(t *testing.T, svc *Service) []string {
	t.Helper()
	usersOnly := map[string]bool{}
	for _, m := range usersOnlyBrowserMethods {
		usersOnly[m] = true
	}
	var methods []string
	for _, method := range registeredBrowserMethods(t, svc) {
		switch method {
		case leapmuxv1connect.WorkerBrowserServiceListBrowserProfilesProcedure,
			leapmuxv1connect.WorkerBrowserServiceCreateBrowserProfileProcedure,
			leapmuxv1connect.WorkerBrowserServiceUpdateBrowserProfileProcedure,
			leapmuxv1connect.WorkerBrowserServiceDeleteBrowserProfileProcedure:
			continue
		}
		if usersOnly[method] || method == leapmuxv1connect.WorkerBrowserServiceListBrowserTabsProcedure ||
			method == leapmuxv1connect.WorkerBrowserServiceListBrowserDevServersProcedure ||
			method == leapmuxv1connect.WorkerBrowserServiceCheckBrowserCloseProcedure {
			continue
		}
		methods = append(methods, method)
	}
	return methods
}

func TestBrowserOwnershipSweep(t *testing.T) {
	t.Parallel()
	svc, d, fake := setupBrowserService(t)
	require.NoError(t, svc.TabPayloads.Register(t.Context(), RegisterTabPayloadParams{UserID: "user-1", TabID: "b-owned", Payload: browserTabPayload("http://localhost:5173/", "owner-agent", "bound-agent")}))
	// Every caller here has the account's browser scopes.
	_, err := fake.Session(t.Context(), browser.SessionKey{UserID: userid.MustNew("user-1"), TabID: "b-owned", OwnerTabID: "owner-agent"})
	require.NoError(t, err)
	for _, method := range tabResolvingMethods(t, svc) {
		w := callBrowser(t, d, browserAgentCaller("stranger"), method, browserRequest(method, "b-owned"))
		requireBrowserAllowed(t, w, method+" for an explicit same-account tab")
		for _, agent := range []string{"owner-agent", "bound-agent"} {
			w := callBrowser(t, d, browserAgentCaller(agent), method, browserRequest(method, "b-owned"))
			requireBrowserAllowed(t, w, method+" from "+agent)
		}
	}
}

// An agent of another Worker that the user bound to a tab uses it through
// the relay, which states the agent's tab as the source. Its default tab
// resolves here, on the Worker that hosts the tab, from that source.
func TestBrowserRelayedBoundAgentUsesTheTab(t *testing.T) {
	t.Parallel()
	svc, d, fake := setupBrowserService(t)
	require.NoError(t, svc.TabPayloads.Register(t.Context(), RegisterTabPayloadParams{UserID: "user-1", TabID: "b-remote", Payload: browserTabPayload("http://localhost:5173/", "owner-agent", "remote-agent")}))
	_, err := fake.Session(t.Context(), browser.SessionKey{UserID: userid.MustNew("user-1"), TabID: "b-remote", OwnerTabID: "owner-agent"})
	require.NoError(t, err)
	for _, method := range tabResolvingMethods(t, svc) {
		w := callBrowser(t, d, browserRelayedCaller("remote-agent"), method, browserRequest(method, "b-remote"))
		requireBrowserAllowed(t, w, method+" from the bound agent of another Worker")
		w = callBrowser(t, d, browserRelayedCaller("other-remote-agent"), method, browserRequest(method, "b-remote"))
		requireBrowserAllowed(t, w, method+" for an explicit same-account tab")
	}
	got, refusal := actTarget(t, d, browserRelayedCaller("remote-agent"), "")
	require.Zero(t, refusal.code, refusal.message)
	assert.Equal(t, "b-remote", got, "the default tab of the relayed agent")
}

// setCreatedAt sets a payload row's created_at.
func setCreatedAt(t *testing.T, svc *Service, tabID, at string) {
	t.Helper()
	_, err := svc.DB.ExecContext(t.Context(), "UPDATE worker_tab_payloads SET created_at = ? WHERE tab_id = ?", at, tabID)
	require.NoError(t, err)
}

func actTarget(t *testing.T, d *testServiceDispatcher, caller channel.Caller, tabID string) (string, testError) {
	t.Helper()
	w := callBrowser(t, d, caller, leapmuxv1connect.WorkerBrowserServiceActOnBrowserProcedure, browserRequest(leapmuxv1connect.WorkerBrowserServiceActOnBrowserProcedure, tabID))
	if got := browserAnswerError(w); got.code != 0 {
		return "", got
	}
	var resp leapmuxv1.ActOnBrowserResponse
	responses := w.responsesSnapshot()
	require.Len(t, responses, 1)
	require.NoError(t, proto.Unmarshal(responses[0].GetPayload(), &resp))
	return resp.GetTarget().GetTabId(), testError{}
}

func TestBrowserAgentDefaultTab(t *testing.T) {
	t.Parallel()
	svc, d, _ := setupBrowserService(t)
	agent := browserAgentCaller("agent-tab")

	_, refusal := actTarget(t, d, agent, "")
	assert.Equal(t, int32(codes.NotFound), refusal.code)
	assert.Contains(t, refusal.message, "leapmux browser open")

	registerStoredBrowserTab(t, svc, "b-old", "agent-tab")
	registerStoredBrowserTab(t, svc, "b-new", "agent-tab")
	registerStoredBrowserTab(t, svc, "b-foreign", "other-agent")
	setCreatedAt(t, svc, "b-old", "2026-12-01T10:00:00.000Z")
	setCreatedAt(t, svc, "b-new", "2026-12-02T10:00:00.000Z")
	setCreatedAt(t, svc, "b-foreign", "2026-12-03T10:00:00.000Z")
	got, refusal := actTarget(t, d, agent, "")
	require.Zero(t, refusal.code, refusal.message)
	assert.Equal(t, "b-new", got, "the newer tab by created_at")

	setCreatedAt(t, svc, "b-old", "2026-12-02T10:00:00.000Z")
	setCreatedAt(t, svc, "b-new", "2026-12-02T10:00:00.000Z")
	got, refusal = actTarget(t, d, agent, "")
	require.Zero(t, refusal.code, refusal.message)
	assert.Equal(t, "b-new", got, "the higher rowid of two rows of one instant")

	// A user must specify the tab.
	w := callBrowser(t, d, browserUserCaller(), leapmuxv1connect.WorkerBrowserServiceActOnBrowserProcedure, browserRequest(leapmuxv1connect.WorkerBrowserServiceActOnBrowserProcedure, ""))
	requireBrowserCode(t, w, codes.InvalidArgument, "tab_id")
}

func listBrowserTabs(t *testing.T, d *testServiceDispatcher, caller channel.Caller) []*leapmuxv1.BrowserTabSummary {
	t.Helper()
	w := callBrowser(t, d, caller, leapmuxv1connect.WorkerBrowserServiceListBrowserTabsProcedure, &leapmuxv1.ListBrowserTabsRequest{})
	require.Zero(t, browserAnswerError(w).code)
	var resp leapmuxv1.ListBrowserTabsResponse
	responses := w.responsesSnapshot()
	require.Len(t, responses, 1)
	require.NoError(t, proto.Unmarshal(responses[0].GetPayload(), &resp))
	return resp.GetTabs()
}

func summaryIDs(tabs []*leapmuxv1.BrowserTabSummary) []string {
	var ids []string
	for _, tab := range tabs {
		ids = append(ids, tab.GetTabId())
	}
	return ids
}

func TestDirectBrowserReadCannotTakeControl(t *testing.T) {
	t.Parallel()
	svc, d, _ := setupBrowserService(t)
	registerStoredBrowserTab(t, svc, "b-user", "agent-tab")
	caller := channel.NewCaller(userid.MustNew("user-1"), mustScopes("browser:read"))
	require.Equal(t, []string{"b-user"}, summaryIDs(listBrowserTabs(t, d, caller)))
	read := callBrowser(t, d, caller, leapmuxv1connect.WorkerBrowserServiceInspectBrowserProcedure,
		browserRequest(leapmuxv1connect.WorkerBrowserServiceInspectBrowserProcedure, "b-user"))
	requireNoRejection(t, read)
	control := callBrowser(t, d, caller, leapmuxv1connect.WorkerBrowserServiceSetBrowserControlProcedure,
		&leapmuxv1.SetBrowserControlRequest{TabId: "b-user", Controller: leapmuxv1.BrowserController_BROWSER_CONTROLLER_USER})
	requireRejection(t, control, codes.PermissionDenied)
	cdp := callBrowser(t, d, caller, leapmuxv1connect.WorkerBrowserServiceOpenBrowserCdpEndpointProcedure,
		&leapmuxv1.OpenBrowserCdpEndpointRequest{TabId: "b-user"})
	requireRejection(t, cdp, codes.PermissionDenied)
}

func TestDirectBrowserWriteCanTakeControlAndDrive(t *testing.T) {
	t.Parallel()
	svc, d, fake := setupBrowserService(t)
	const tabID = "b-agent"
	registerStoredBrowserTab(t, svc, tabID, "agent-tab")
	caller := channel.NewCaller(userid.MustNew("user-1"), mustScopes("browser:write"))
	method := leapmuxv1connect.WorkerBrowserServiceActOnBrowserProcedure
	requireRejection(t, callBrowser(t, d, caller, method, browserRequest(method, tabID)), codes.FailedPrecondition)
	control := &leapmuxv1.SetBrowserControlRequest{TabId: tabID, Controller: leapmuxv1.BrowserController_BROWSER_CONTROLLER_USER}
	requireNoRejection(t, callBrowser(t, d, caller, leapmuxv1connect.WorkerBrowserServiceSetBrowserControlProcedure, control))
	requireNoRejection(t, callBrowser(t, d, caller, method, browserRequest(method, tabID)))
	requireRejection(t, callBrowser(t, d, browserAgentCaller("agent-tab"), method, browserRequest(method, tabID)), codes.FailedPrecondition)
	assert.Len(t, fake.session(tabID).actions(), 1)
}

func TestBrowserListTabs(t *testing.T) {
	t.Parallel()
	svc, d, _ := setupBrowserService(t)
	require.NoError(t, svc.TabPayloads.Register(t.Context(), RegisterTabPayloadParams{UserID: "user-1", TabID: "b-own", Payload: browserTabPayload("http://localhost:1/", "agent-tab", "")}))
	require.NoError(t, svc.TabPayloads.Register(t.Context(), RegisterTabPayloadParams{UserID: "user-1", TabID: "b-bound", Payload: browserTabPayload("http://localhost:2/", "", "agent-tab")}))
	require.NoError(t, svc.TabPayloads.Register(t.Context(), RegisterTabPayloadParams{UserID: "user-1", TabID: "b-other", Payload: browserTabPayload("http://localhost:3/", "other-agent", "")}))

	assert.ElementsMatch(t, []string{"b-own", "b-bound", "b-other"}, summaryIDs(listBrowserTabs(t, d, browserAgentCaller("agent-tab"))))
	for _, caller := range []channel.Caller{browserQuakeCaller(), browserRelayedCaller("")} {
		assert.ElementsMatch(t, []string{"b-own", "b-bound", "b-other"}, summaryIDs(listBrowserTabs(t, d, caller)))
	}

	// The user's list holds every tab, with the pages of a running session.
	callBrowser(t, d, browserUserCaller(), leapmuxv1connect.WorkerBrowserServiceInspectBrowserProcedure, browserRequest(leapmuxv1connect.WorkerBrowserServiceInspectBrowserProcedure, "b-other"))
	all := listBrowserTabs(t, d, browserUserCaller())
	assert.ElementsMatch(t, []string{"b-own", "b-bound", "b-other"}, summaryIDs(all))
	for _, tab := range all {
		switch tab.GetTabId() {
		case "b-other":
			require.Len(t, tab.GetPages(), 1)
			assert.Equal(t, leapmuxv1.BrowserSessionStatus_BROWSER_SESSION_STATUS_READY, tab.GetStatus())
			assert.Equal(t, "Fake page", tab.GetTitle())
		default:
			assert.Empty(t, tab.GetPages(), "a tab with no session has no pages")
			assert.Equal(t, leapmuxv1.BrowserSessionStatus_BROWSER_SESSION_STATUS_SUSPENDED, tab.GetStatus())
		}
	}
}

func TestBrowserActFollowsTheController(t *testing.T) {
	t.Parallel()
	svc, d, fake := setupBrowserService(t)
	registerStoredBrowserTab(t, svc, "b-1", "agent-tab")
	_, refusal := actTarget(t, d, browserUserCaller(), "b-1")
	assert.Equal(t, int32(codes.FailedPrecondition), refusal.code)
	assert.Contains(t, refusal.message, "take control first")

	fake.session("b-1").SetController(leapmuxv1.BrowserController_BROWSER_CONTROLLER_USER)
	_, refusal = actTarget(t, d, browserAgentCaller("agent-tab"), "b-1")
	assert.Equal(t, int32(codes.FailedPrecondition), refusal.code)
	assert.Contains(t, refusal.message, "wait --agent-control")
}

func TestBrowserCallersWithNoTabNeedAnExplicitTarget(t *testing.T) {
	t.Parallel()
	svc, d, _ := setupBrowserService(t)
	registerStoredBrowserTab(t, svc, "b-agent", "agent-tab")
	for _, caller := range []channel.Caller{browserQuakeCaller(), browserRelayedCaller("")} {
		_, refusal := actTarget(t, d, caller, "")
		assert.Equal(t, int32(codes.NotFound), refusal.code, "no default session")
		target, refusal := actTarget(t, d, caller, "b-agent")
		require.Zero(t, refusal.code, refusal.message)
		assert.Equal(t, "b-agent", target)
	}
}

func TestBrowserDisabledRefusesEveryMethod(t *testing.T) {
	t.Parallel()
	svc, d, fake := setupBrowserService(t)
	registerStoredBrowserTab(t, svc, "b-1", "")
	svc.BrowserEnabled = false
	for _, method := range registeredBrowserMethods(t, svc) {
		for _, tabID := range []string{"b-1", ""} {
			w := callBrowser(t, d, browserUserCaller(), method, browserRequest(method, tabID))
			if method == leapmuxv1connect.WorkerBrowserServiceCheckBrowserCloseProcedure {
				// Close pre-flight inspects stored tab rows without launching a browser
				// so users can still close existing browser tabs when browsers are disabled.
				require.Empty(t, w.rejections(), "CheckBrowserClose must stay reachable while browsers are disabled")
				continue
			}
			requireBrowserCode(t, w, codes.FailedPrecondition, msgBrowsersDisabled)
		}
	}
	assert.Empty(t, fake.registrations())
}

func TestBrowserCallAfterACloseFindsNoTab(t *testing.T) {
	t.Parallel()
	svc, d, fake := setupBrowserService(t)
	registerStoredBrowserTab(t, svc, "b-closing", "")
	unlock := svc.browserTabs.lock("b-closing")
	done := make(chan *testResponseWriter, 1)
	go func() {
		done <- callBrowser(t, d, browserUserCaller(), leapmuxv1connect.WorkerBrowserServiceInspectBrowserProcedure, browserRequest(leapmuxv1connect.WorkerBrowserServiceInspectBrowserProcedure, "b-closing"))
	}()
	// The close removes the row while it holds the tab's lock.
	require.NoError(t, svc.TabPayloads.RevokeRow(t.Context(), "user-1", "b-closing"))
	unlock()
	w := <-done
	requireBrowserCode(t, w, codes.NotFound, "")
	assert.Empty(t, fake.registrations(), "no session registers after the close")
}

func TestBrowserWatchStream(t *testing.T) {
	t.Parallel()
	svc, d, fake := setupBrowserService(t)
	registerStoredBrowserTab(t, svc, "b-watch", "")
	w := newTestWriter()
	done := make(chan struct{})
	go func() {
		defer close(done)
		dispatchBrowserCaller(d, browserUserCaller(), leapmuxv1connect.WorkerBrowserServiceWatchBrowserProcedure, browserRequest(leapmuxv1connect.WorkerBrowserServiceWatchBrowserProcedure, "b-watch"), w)
	}()
	eventuallyTrue(t, "the first message", func() bool {
		w.mu.Lock()
		defer w.mu.Unlock()
		return len(w.streams) > 0
	})
	first := streamEvent(t, w, 0)
	require.NotNil(t, first.GetState(), "the first message is the state")
	assert.Equal(t, "b-watch", first.GetState().GetTabId())

	session := fake.session("b-watch")
	viewer := session.viewer(0)
	require.NotNil(t, viewer)
	view, _, _ := viewer.snapshot()
	assert.Equal(t, browser.ViewSize{Width: 800, Height: 600, DPR: 1}, view)

	returned := make(chan struct{})
	go func() {
		w.deliverStreamRequest([]byte{0xff, 0x01, 0x02}, false)
		close(returned)
	}()
	select {
	case <-returned:
	case <-time.After(30 * time.Second):
		t.Fatal("OnClientFrame blocked on an undecodable frame")
	}

	viewer.frames <- testWatchMediaFrame(1, "p1", []byte{0xff, 0xd8})
	eventuallyTrue(t, "the frame", func() bool {
		w.mu.Lock()
		defer w.mu.Unlock()
		for _, m := range w.streams {
			var event leapmuxv1.BrowserEvent
			if proto.Unmarshal(m.GetPayload(), &event) == nil && event.GetFrame() != nil {
				return true
			}
		}
		return false
	})

	resize, err := proto.Marshal(&leapmuxv1.WatchBrowserRequest{TabId: "b-watch", View: &leapmuxv1.BrowserViewSize{Width: 1024, Height: 700, DevicePixelRatio: 2}, Feedback: &leapmuxv1.MediaFeedback{LastDecodedSeq: 1}})
	require.NoError(t, err)
	w.deliverStreamRequest(resize, false)
	eventuallyTrue(t, "the resize", func() bool {
		view, acks, _ := viewer.snapshot()
		return view == browser.ViewSize{Width: 1024, Height: 700, DPR: 2} && len(acks) > 0
	})

	session.SetController(leapmuxv1.BrowserController_BROWSER_CONTROLLER_AGENT)
	eventuallyTrue(t, "the state change", func() bool {
		w.mu.Lock()
		defer w.mu.Unlock()
		for _, m := range w.streams {
			var event leapmuxv1.BrowserEvent
			if proto.Unmarshal(m.GetPayload(), &event) == nil && event.GetState().GetController() == leapmuxv1.BrowserController_BROWSER_CONTROLLER_AGENT {
				return true
			}
		}
		return false
	})
	// The stream subscribes to the picks before its first message, so this
	// pick reaches it.
	session.pick(&leapmuxv1.BrowserPick{PageId: "p1", Ref: "e7", Role: "button", Name: "Save"})
	eventuallyTrue(t, "the pick", func() bool {
		w.mu.Lock()
		defer w.mu.Unlock()
		for _, m := range w.streams {
			var event leapmuxv1.BrowserEvent
			if proto.Unmarshal(m.GetPayload(), &event) == nil && event.GetPick().GetRef() == "e7" {
				return true
			}
		}
		return false
	})

	w.deliverStreamRequest(nil, true)
	<-done
	_, _, closed := viewer.snapshot()
	assert.True(t, closed, "a cancel closes the viewer")
	fake.mu.Lock()
	assert.Zero(t, fake.holds, "the stream released its hold")
	fake.mu.Unlock()
}

func streamEvent(t *testing.T, w *testResponseWriter, i int) *leapmuxv1.BrowserEvent {
	t.Helper()
	w.mu.Lock()
	defer w.mu.Unlock()
	require.Greater(t, len(w.streams), i)
	var event leapmuxv1.BrowserEvent
	require.NoError(t, proto.Unmarshal(w.streams[i].GetPayload(), &event))
	return &event
}

// ---- Uploads -------------------------------------------------------------

func uploadRequest(tabID string, paths ...string) *leapmuxv1.ActOnBrowserRequest {
	return &leapmuxv1.ActOnBrowserRequest{
		Target: &leapmuxv1.BrowserTarget{TabId: tabID},
		Action: &leapmuxv1.ActOnBrowserRequest_Upload{Upload: &leapmuxv1.BrowserUploadAction{
			Locator: &leapmuxv1.BrowserLocator{Locator: &leapmuxv1.BrowserLocator_Ref{Ref: "e1"}},
			Paths:   paths,
		}},
	}
}

func seedUploadingAgent(t *testing.T, svc *Service, agentID string) string {
	t.Helper()
	dir := t.TempDir()
	require.NoError(t, svc.Queries.CreateAgent(t.Context(), db.CreateAgentParams{ID: agentID, WorkingDir: dir, AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE}))
	return dir
}

func TestBrowserAgentUploads(t *testing.T) {
	t.Parallel()
	svc, d, fake := setupBrowserService(t)
	svc.DataDir = t.TempDir()
	wd := seedUploadingAgent(t, svc, "agent-tab")
	registerStoredBrowserTab(t, svc, "b-up", "agent-tab")
	agent := browserAgentCaller("agent-tab")
	act := func(caller channel.Caller, paths ...string) *testResponseWriter {
		return callBrowser(t, d, caller, leapmuxv1connect.WorkerBrowserServiceActOnBrowserProcedure, uploadRequest("b-up", paths...))
	}

	outside := filepath.Join(t.TempDir(), "secret.txt")
	require.NoError(t, os.WriteFile(outside, []byte("secret"), 0o600))
	link := filepath.Join(wd, "link.txt")
	require.NoError(t, os.Symlink(outside, link))
	big := filepath.Join(wd, "big.bin")
	f, err := os.Create(big)
	require.NoError(t, err)
	require.NoError(t, f.Truncate(65<<20))
	require.NoError(t, f.Close())
	for _, path := range []string{"/etc/passwd", "relative.txt", link, big, filepath.Join(wd, "missing.txt"), wd} {
		requireBrowserCode(t, act(agent, path), codes.FailedPrecondition, "")
	}
	require.Empty(t, fake.session("b-up").actions(), "a refused upload reaches no page")

	image := filepath.Join(wd, "a.png")
	require.NoError(t, os.WriteFile(image, []byte("first"), 0o600))
	requireBrowserAllowed(t, act(agent, image), "upload")
	require.NoError(t, os.WriteFile(image, []byte("second"), 0o600))
	requireBrowserAllowed(t, act(agent, image), "upload")
	actions := fake.session("b-up").actions()
	require.Len(t, actions, 2)
	uploads := filepath.Join(svc.DataDir, "browser", "uploads", "b-up", "agent")
	first, second := actions[0].GetUpload().GetPaths()[0], actions[1].GetUpload().GetPaths()[0]
	assert.NotEqual(t, first, second, "each upload gets its own copy")
	for _, staged := range []string{first, second} {
		assert.Equal(t, uploads, filepath.Dir(filepath.Dir(filepath.Dir(staged))), "Chromium receives a staged copy")
		assert.Equal(t, "a.png", filepath.Base(staged))
	}
	content, err := os.ReadFile(first)
	require.NoError(t, err)
	assert.Equal(t, "first", string(content), "a second upload of one name keeps the first copy")

	requireBrowserCode(t, act(browserRelayedCaller("agent-tab"), image), codes.FailedPrecondition, msgRelayedUpload)

	// A user's paths are not restricted.
	fake.session("b-up").SetController(leapmuxv1.BrowserController_BROWSER_CONTROLLER_USER)
	requireBrowserAllowed(t, act(browserUserCaller(), outside), "the user's upload")
	actions = fake.session("b-up").actions()
	assert.Equal(t, []string{outside}, actions[len(actions)-1].GetUpload().GetPaths())
}

func TestBrowserUploadRequiresFileRead(t *testing.T) {
	t.Parallel()
	svc, d, fake := setupBrowserService(t)
	svc.DataDir = t.TempDir()
	wd := seedUploadingAgent(t, svc, "agent-tab")
	registerStoredBrowserTab(t, svc, "b-up-scope", "agent-tab")
	localFile := writeUploadFile(t, filepath.Join(wd, "a.png"), "png")
	outsideFile := writeUploadFile(t, filepath.Join(t.TempDir(), "secret.txt"), "secret")

	agentNoFileRead := channel.Caller{
		UserID:      userid.MustNew("user-1"),
		Scopes:      mustScopes("browser:write").Close(),
		Origin:      channel.CallerOriginLocalIPC,
		SourceTabID: "agent-tab",
	}
	w := callBrowser(t, d, agentNoFileRead, leapmuxv1connect.WorkerBrowserServiceActOnBrowserProcedure, uploadRequest("b-up-scope", localFile))
	assert.Contains(t, requireRejection(t, w, codes.PermissionDenied).message, "file:read")
	assert.Nil(t, fake.session("b-up-scope"), "refused upload must not open a session")

	directNoFileRead := channel.NewCaller(userid.MustNew("user-1"), mustScopes("browser:write").Close())
	requireNoRejection(t, callBrowser(t, d, directNoFileRead, leapmuxv1connect.WorkerBrowserServiceSetBrowserControlProcedure,
		&leapmuxv1.SetBrowserControlRequest{TabId: "b-up-scope", Controller: leapmuxv1.BrowserController_BROWSER_CONTROLLER_USER}))

	// A direct account app with only browser:write cannot upload a Worker path,
	// even with empty paths or a missing tab ID (the scope gate runs before
	// tab lookup and argument validation).
	for _, req := range []*leapmuxv1.ActOnBrowserRequest{
		uploadRequest("b-up-scope", outsideFile),
		uploadRequest("b-up-scope"),
		uploadRequest("b-missing", outsideFile),
	} {
		w = callBrowser(t, d, directNoFileRead, leapmuxv1connect.WorkerBrowserServiceActOnBrowserProcedure, req)
		assert.Contains(t, requireRejection(t, w, codes.PermissionDenied).message, "file:read")
	}
	assert.Empty(t, fake.session("b-up-scope").actions())

	// Non-upload actions and inline ProvideBrowserFiles still work with browser:write alone.
	requireNoRejection(t, callBrowser(t, d, directNoFileRead, leapmuxv1connect.WorkerBrowserServiceActOnBrowserProcedure,
		browserRequest(leapmuxv1connect.WorkerBrowserServiceActOnBrowserProcedure, "b-up-scope")))
	requireNoRejection(t, callBrowser(t, d, directNoFileRead, leapmuxv1connect.WorkerBrowserServiceProvideBrowserFilesProcedure,
		&leapmuxv1.ProvideBrowserFilesRequest{TabId: "b-up-scope", ChooserId: "c1"}))

	// Adding file:read permits Worker-path upload.
	directWithFileRead := channel.NewCaller(userid.MustNew("user-1"), mustScopes("browser:write file:read").Close())
	requireNoRejection(t, callBrowser(t, d, directWithFileRead, leapmuxv1connect.WorkerBrowserServiceActOnBrowserProcedure, uploadRequest("b-up-scope", outsideFile)))
	actions := fake.session("b-up-scope").actions()
	require.Len(t, actions, 2)
	assert.Equal(t, []string{outsideFile}, actions[1].GetUpload().GetPaths())
}

func TestRoutedBrowserTabRequiresTunnelOpen(t *testing.T) {
	t.Parallel()
	svc, d, fake := setupBrowserService(t)
	const tabID = "b-routed-scope"
	routedOwned := routedBrowserPayload("worker-2")
	routedOwned.GetBrowser().OwnerTabId = "agent-tab"
	require.NoError(t, svc.TabPayloads.Register(t.Context(), RegisterTabPayloadParams{
		UserID:  "user-1",
		TabID:   tabID,
		Payload: routedOwned,
	}))

	directNoTunnel := channel.NewCaller(userid.MustNew("user-1"), mustScopes("browser:write").Close())
	for _, tc := range []struct {
		method string
		req    proto.Message
	}{
		{leapmuxv1connect.WorkerBrowserServiceActOnBrowserProcedure, browserRequest(leapmuxv1connect.WorkerBrowserServiceActOnBrowserProcedure, tabID)},
		{leapmuxv1connect.WorkerBrowserServiceSendBrowserInputProcedure, browserRequest(leapmuxv1connect.WorkerBrowserServiceSendBrowserInputProcedure, tabID)},
		{leapmuxv1connect.WorkerBrowserServiceSetBrowserControlProcedure, &leapmuxv1.SetBrowserControlRequest{TabId: tabID, Controller: leapmuxv1.BrowserController_BROWSER_CONTROLLER_USER}},
		{leapmuxv1connect.WorkerBrowserServiceSetBrowserPickerProcedure, &leapmuxv1.SetBrowserPickerRequest{TabId: tabID, Active: true}},
		{leapmuxv1connect.WorkerBrowserServiceProvideBrowserFilesProcedure, &leapmuxv1.ProvideBrowserFilesRequest{TabId: tabID, ChooserId: "c1"}},
		{leapmuxv1connect.WorkerBrowserServiceOpenBrowserCdpEndpointProcedure, &leapmuxv1.OpenBrowserCdpEndpointRequest{TabId: tabID}},
	} {
		w := callBrowser(t, d, directNoTunnel, tc.method, tc.req)
		assert.Contains(t, requireRejection(t, w, codes.PermissionDenied).message, "tunnel:open", tc.method)
	}
	assert.Nil(t, fake.session(tabID), "refused routed write must not open a session")

	// Agent callers lacking tunnel:open are refused both with an explicit tab ID
	// and when the routed tab is resolved as the agent's default tab.
	agentNoTunnel := channel.Caller{
		UserID:      userid.MustNew("user-1"),
		Scopes:      mustScopes("browser:write").Close(),
		Origin:      channel.CallerOriginLocalIPC,
		SourceTabID: "agent-tab",
	}
	for _, targetID := range []string{tabID, ""} {
		w := callBrowser(t, d, agentNoTunnel, leapmuxv1connect.WorkerBrowserServiceActOnBrowserProcedure,
			browserRequest(leapmuxv1connect.WorkerBrowserServiceActOnBrowserProcedure, targetID))
		assert.Contains(t, requireRejection(t, w, codes.PermissionDenied).message, "tunnel:open")
	}

	// Read-only inspection, waiting, and listing of an existing routed tab do not need tunnel:open.
	readOnly := channel.NewCaller(userid.MustNew("user-1"), mustScopes("browser:read").Close())
	assert.Equal(t, []string{tabID}, summaryIDs(listBrowserTabs(t, d, readOnly)))
	requireNoRejection(t, callBrowser(t, d, readOnly, leapmuxv1connect.WorkerBrowserServiceInspectBrowserProcedure,
		browserRequest(leapmuxv1connect.WorkerBrowserServiceInspectBrowserProcedure, tabID)))
	requireNoRejection(t, callBrowser(t, d, readOnly, leapmuxv1connect.WorkerBrowserServiceWaitForBrowserProcedure,
		browserRequest(leapmuxv1connect.WorkerBrowserServiceWaitForBrowserProcedure, tabID)))

	// Metadata-only binding does not open a network route, so browser:write suffices.
	requireNoRejection(t, callBrowser(t, d, directNoTunnel, leapmuxv1connect.WorkerBrowserServiceBindBrowserTabProcedure,
		&leapmuxv1.BindBrowserTabRequest{TabId: tabID, AgentId: "agent-other"}))

	// Adding tunnel:open allows driving the routed tab.
	directWithTunnel := channel.NewCaller(userid.MustNew("user-1"), mustScopes("browser:write tunnel:open").Close())
	requireNoRejection(t, callBrowser(t, d, directWithTunnel, leapmuxv1connect.WorkerBrowserServiceSetBrowserControlProcedure,
		&leapmuxv1.SetBrowserControlRequest{TabId: tabID, Controller: leapmuxv1.BrowserController_BROWSER_CONTROLLER_USER}))
	requireNoRejection(t, callBrowser(t, d, directWithTunnel, leapmuxv1connect.WorkerBrowserServiceActOnBrowserProcedure,
		browserRequest(leapmuxv1connect.WorkerBrowserServiceActOnBrowserProcedure, tabID)))
	assert.Len(t, fake.session(tabID).actions(), 1)

	// Even when the routed tab is archived, missing tunnel:open returns
	// PermissionDenied ahead of the archived-workspace precondition.
	archivedID := "b-routed-archived"
	require.NoError(t, svc.TabPayloads.Register(t.Context(), RegisterTabPayloadParams{
		UserID:  "user-1",
		TabID:   archivedID,
		Payload: routedBrowserPayload("worker-2"),
	}))
	_, err := svc.ApplyTabArchiveState(t.Context(), leapmuxv1.WorkspaceArchiveState_WORKSPACE_ARCHIVE_STATE_ARCHIVED,
		testTabOwner, []*leapmuxv1.TabIdent{{TabType: leapmuxv1.TabType_TAB_TYPE_BROWSER, TabId: archivedID}})
	require.NoError(t, err)
	w := callBrowser(t, d, directNoTunnel, leapmuxv1connect.WorkerBrowserServiceActOnBrowserProcedure,
		browserRequest(leapmuxv1connect.WorkerBrowserServiceActOnBrowserProcedure, archivedID))
	assert.Contains(t, requireRejection(t, w, codes.PermissionDenied).message, "tunnel:open")

	// Closing a routed tab still requires only browser:write so revoking tunnel:open cannot trap it open.
	closeBrowserTabAndWait(t, svc, d, directNoTunnel, closeBrowserRequest(tabID, leapmuxv1.TabType_TAB_TYPE_BROWSER))
}

func TestBrowserTerminalUploads(t *testing.T) {
	t.Parallel()
	svc, d, fake := setupBrowserService(t)
	svc.DataDir = t.TempDir()
	wd := t.TempDir()
	require.NoError(t, svc.Queries.UpsertTerminal(t.Context(), db.UpsertTerminalParams{ID: "term-tab", WorkingDir: wd, Title: "t", Shell: testutil.TestShell(), Cols: 80, Rows: 24, Screen: []byte{}}))
	registerStoredBrowserTab(t, svc, "b-term", "term-tab")
	file := filepath.Join(wd, "notes.txt")
	require.NoError(t, os.WriteFile(file, []byte("x"), 0o600))
	w := callBrowser(t, d, browserAgentCaller("term-tab"), leapmuxv1connect.WorkerBrowserServiceActOnBrowserProcedure, uploadRequest("b-term", file))
	requireBrowserAllowed(t, w, "a terminal's upload")
	require.Len(t, fake.session("b-term").actions(), 1)
}

func TestBrowserErrorCode(t *testing.T) {
	t.Parallel()
	_, artifactErr := artifact.BuildBrowserViewportMatrixReport(artifact.BrowserViewportMatrixInput{})
	require.Error(t, artifactErr)
	for _, tc := range []struct {
		err  error
		code codes.Code
	}{
		{&browser.ArgumentError{Message: "x"}, codes.InvalidArgument},
		{artifactErr, codes.InvalidArgument},
		{fmt.Errorf("assemble report: %w", artifactErr), codes.InvalidArgument},
		{browser.ErrURLNotAllowed, codes.InvalidArgument},
		{&browser.NotFoundError{Message: "x"}, codes.NotFound},
		{browser.ErrStaleRef, codes.NotFound},
		{browser.ErrUnknownRef, codes.NotFound},
		{&browser.RefusedError{Message: "x"}, codes.FailedPrecondition},
		{&browser.LimitError{Message: "x"}, codes.FailedPrecondition},
		{&browser.UnavailableError{Reason: "x"}, codes.Unavailable},
		{&browser.RouteError{NetworkWorkerID: "worker-2", Cause: os.ErrDeadlineExceeded}, codes.Unavailable},
		{&browser.RouteError{NetworkWorkerID: "worker-2", Cause: connect.NewError(connect.CodePermissionDenied, "refused")}, codes.PermissionDenied},
		{&browser.ForbiddenError{Message: "x"}, codes.PermissionDenied},
		{&browser.ActionError{Message: "x"}, codes.Aborted},
		// A wrapped error keeps its code.
		{fmt.Errorf("open the session: %w", &browser.RefusedError{Message: "x"}), codes.FailedPrecondition},
		{fmt.Errorf("dial: %w", &browser.UnavailableError{Reason: "x"}), codes.Unavailable},
		{context.Canceled, codes.Canceled},
		{context.DeadlineExceeded, codes.DeadlineExceeded},
		{os.ErrClosed, codes.Internal},
	} {
		assert.Equal(t, tc.code, browserErrorCode(tc.err), "error %v", tc.err)
	}
}

// ---- Raw CDP ----------------------------------------------------------------

func openCdpEndpoint(t *testing.T, d *testServiceDispatcher, caller channel.Caller, tabID string) (*leapmuxv1.OpenBrowserCdpEndpointResponse, testError) {
	t.Helper()
	w := callBrowser(t, d, caller, leapmuxv1connect.WorkerBrowserServiceOpenBrowserCdpEndpointProcedure, &leapmuxv1.OpenBrowserCdpEndpointRequest{TabId: tabID})
	if got := browserAnswerError(w); got.code != 0 {
		return nil, got
	}
	var resp leapmuxv1.OpenBrowserCdpEndpointResponse
	require.NoError(t, proto.Unmarshal(lastResponsePayload(t, w), &resp))
	return &resp, testError{}
}

func TestBrowserOpenCdpEndpointFollowsTheController(t *testing.T) {
	t.Parallel()
	svc, d, fake := setupBrowserService(t)
	registerStoredBrowserTab(t, svc, "b-cdp", "agent-tab")
	agent := browserAgentCaller("agent-tab")

	resp, refusal := openCdpEndpoint(t, d, agent, "b-cdp")
	require.Zero(t, refusal.code, refusal.message)
	assert.Equal(t, "ws://127.0.0.1:1/devtools/browser/fake-token", resp.GetWsUrl())
	assert.Equal(t, "b-cdp", resp.GetTarget().GetTabId(), "the answer states the tab that the endpoint exposes")
	assert.Equal(t, "p1", resp.GetTarget().GetPageId())

	// An agent's call with no tab opens its default tab's endpoint.
	resp, refusal = openCdpEndpoint(t, d, agent, "")
	require.Zero(t, refusal.code, refusal.message)
	assert.Equal(t, "b-cdp", resp.GetTarget().GetTabId())
	assert.Equal(t, []browser.Actor{{AgentTabID: "agent-tab"}, {AgentTabID: "agent-tab"}}, fake.session("b-cdp").cdpOpenerList(), "the session receives the agent as the opener")

	// The user may open one too, while an agent controls.
	_, refusal = openCdpEndpoint(t, d, browserUserCaller(), "b-cdp")
	require.Zero(t, refusal.code, refusal.message)

	// No endpoint opens while the user controls.
	fake.session("b-cdp").SetController(leapmuxv1.BrowserController_BROWSER_CONTROLLER_USER)
	_, refusal = openCdpEndpoint(t, d, agent, "b-cdp")
	assert.Equal(t, int32(codes.FailedPrecondition), refusal.code)
	assert.Contains(t, refusal.message, "the user controls")

}

// Only the user shows or hides the browser window. An agent's window action
// is refused before the tab resolves, as a users-only method is, so it never
// runs while an agent controls, and leaves the controller as it is.
func TestBrowserWindowActionIsTheUsers(t *testing.T) {
	t.Parallel()
	svc, d, fake := setupBrowserService(t)
	registerStoredBrowserTab(t, svc, "b-window", "agent-tab")
	window := func(op leapmuxv1.BrowserWindowOperation) *leapmuxv1.ActOnBrowserRequest {
		return &leapmuxv1.ActOnBrowserRequest{
			Target: &leapmuxv1.BrowserTarget{TabId: "b-window"},
			Action: &leapmuxv1.ActOnBrowserRequest_Window{Window: &leapmuxv1.BrowserWindowAction{Operation: op}},
		}
	}
	for _, caller := range []channel.Caller{browserAgentCaller("agent-tab"), browserQuakeCaller(), browserRelayedCaller("agent-tab")} {
		for _, op := range []leapmuxv1.BrowserWindowOperation{leapmuxv1.BrowserWindowOperation_BROWSER_WINDOW_OPERATION_SHOW, leapmuxv1.BrowserWindowOperation_BROWSER_WINDOW_OPERATION_HIDE} {
			w := callBrowser(t, d, caller, leapmuxv1connect.WorkerBrowserServiceActOnBrowserProcedure, window(op))
			requireBrowserCode(t, w, codes.PermissionDenied, "only the user can show the browser window")
		}
	}
	assert.Nil(t, fake.session("b-window"), "no agent's window action reached a session")

	w := callBrowser(t, d, browserUserCaller(), leapmuxv1connect.WorkerBrowserServiceActOnBrowserProcedure, window(leapmuxv1.BrowserWindowOperation_BROWSER_WINDOW_OPERATION_SHOW))
	requireBrowserAllowed(t, w, "a user's window show")
	session := fake.session("b-window")
	require.NotNil(t, session)
	assert.Equal(t, leapmuxv1.BrowserController_BROWSER_CONTROLLER_AGENT, session.Controller(), "the window action changes no controller")
	require.Len(t, session.actions(), 1)
	assert.Equal(t, leapmuxv1.BrowserWindowOperation_BROWSER_WINDOW_OPERATION_SHOW, session.actions()[0].GetWindow().GetOperation())
}

// ---- Tab resolution ------------------------------------------------------------

// Each query of InspectBrowser answers with the result of its own kind, and
// the answer states the tab and the page that it read. The test reads the
// queries from the request's oneof, so a query that the proto gains and the
// handler does not answer fails here. A request with no query is refused.
func TestBrowserInspectAnswersEachQueryWithItsResult(t *testing.T) {
	t.Parallel()
	svc, d, _ := setupBrowserService(t)
	registerStoredBrowserTab(t, svc, "b-inspect", "")
	queries := (&leapmuxv1.InspectBrowserRequest{}).ProtoReflect().Descriptor().Oneofs().ByName("query")
	require.NotNil(t, queries)
	results := (&leapmuxv1.InspectBrowserResponse{}).ProtoReflect().Descriptor().Oneofs().ByName("result")
	require.NotNil(t, results)
	require.Equal(t, queries.Fields().Len(), results.Fields().Len(), "one result for each query")

	for i := range queries.Fields().Len() {
		field := queries.Fields().Get(i)
		t.Run(string(field.Name()), func(t *testing.T) {
			req := &leapmuxv1.InspectBrowserRequest{Target: &leapmuxv1.BrowserTarget{TabId: "b-inspect"}}
			msg := req.ProtoReflect()
			msg.Set(field, msg.NewField(field))
			resp := inspectBrowser(t, d, browserUserCaller(), req)
			answered := resp.ProtoReflect().WhichOneof(results)
			require.NotNil(t, answered, "the answer holds a result")
			assert.Equal(t, field.Name(), answered.Name())
			assert.True(t, proto.Equal(&leapmuxv1.BrowserTargetInfo{
				TabId:  "b-inspect",
				PageId: "p1",
				Url:    "http://localhost:5173/",
				Title:  "Fake page",
			}, resp.GetTarget()), "a query with no page reads the active page: %v", resp.GetTarget())
		})
	}

	w := callBrowser(t, d, browserUserCaller(), leapmuxv1connect.WorkerBrowserServiceInspectBrowserProcedure,
		&leapmuxv1.InspectBrowserRequest{Target: &leapmuxv1.BrowserTarget{TabId: "b-inspect"}})
	requireBrowserCode(t, w, codes.InvalidArgument, "the request has no query")
}

// targetInfo states the page that a call read: the active page when the call
// states none, the stated page otherwise, and only the ids for a page that
// the session does not have.
func TestBrowserTargetInfoStatesThePageThatACallRead(t *testing.T) {
	t.Parallel()
	session := newFakeBrowserSession(browser.SessionKey{TabID: "b-pages", URL: "http://localhost:5173/"})
	session.state.Pages = append(session.state.Pages, &leapmuxv1.BrowserPage{PageId: "p2", Url: "http://localhost:5173/docs", Title: "Docs"})
	session.state.ActivePageId = "p2"

	for _, tc := range []struct {
		pageID string
		want   *leapmuxv1.BrowserTargetInfo
	}{
		{"", &leapmuxv1.BrowserTargetInfo{TabId: "b-pages", PageId: "p2", Url: "http://localhost:5173/docs", Title: "Docs"}},
		{"p1", &leapmuxv1.BrowserTargetInfo{TabId: "b-pages", PageId: "p1", Url: "http://localhost:5173/", Title: "Fake page"}},
		{"p9", &leapmuxv1.BrowserTargetInfo{TabId: "b-pages", PageId: "p9"}},
	} {
		got := targetInfo(session, tc.pageID)
		assert.True(t, proto.Equal(tc.want, got), "page %q: got %v", tc.pageID, got)
	}
}

// The session of a tab is keyed by what its stored row states, and a row
// that is older than the Service is a tab that a restart restored.
func TestBrowserSessionKeyCarriesTheStoredRow(t *testing.T) {
	t.Parallel()
	svc, d, fake := setupBrowserService(t)
	dir := t.TempDir()
	for _, tabID := range []string{"b-restored", "b-fresh"} {
		payload := browserTabPayload("http://localhost:5173/app", "", "bound-agent")
		payload.WorkingDir = dir
		require.NoError(t, svc.TabPayloads.Register(t.Context(), RegisterTabPayloadParams{UserID: "user-1", TabID: tabID, Payload: payload}))
	}
	setCreatedAt(t, svc, "b-restored", "2000-01-01T00:00:00.000Z")
	setCreatedAt(t, svc, "b-fresh", "2999-01-01T00:00:00.000Z")
	row, err := svc.Queries.GetWorkerTabPayload(t.Context(), db.GetWorkerTabPayloadParams{UserID: "user-1", TabID: "b-fresh"})
	require.NoError(t, err)
	require.NotEmpty(t, row.WorkingDir)

	openBrowserSession(t, d, fake, "b-restored")
	openBrowserSession(t, d, fake, "b-fresh")
	want := func(tabID string, restored bool) browser.SessionKey {
		return browser.SessionKey{
			UserID:     userid.MustNew("user-1"),
			TabID:      tabID,
			URL:        "http://localhost:5173/app",
			WorkingDir: row.WorkingDir,
			Restored:   restored,
		}
	}
	assert.Equal(t, []browser.SessionKey{want("b-restored", true), want("b-fresh", false)}, fake.registrations())
}

// A session that cannot open answers with the code of its error.
func TestBrowserSessionFailureAnswersWithItsCode(t *testing.T) {
	t.Parallel()
	svc, d, fake := setupBrowserService(t)
	registerStoredBrowserTab(t, svc, "b-down", "")
	fake.mu.Lock()
	fake.sessionErr = &browser.UnavailableError{Reason: "No Chromium was found on this Worker."}
	fake.mu.Unlock()

	for _, method := range []string{
		leapmuxv1connect.WorkerBrowserServiceInspectBrowserProcedure,
		leapmuxv1connect.WorkerBrowserServiceActOnBrowserProcedure,
		leapmuxv1connect.WorkerBrowserServiceWatchBrowserProcedure,
	} {
		w := callBrowser(t, d, browserUserCaller(), method, browserRequest(method, "b-down"))
		requireBrowserCode(t, w, codes.Unavailable, "No Chromium was found on this Worker.")
	}
	assert.Empty(t, fake.registrations())
	fake.mu.Lock()
	assert.Zero(t, fake.holds, "a call whose session failed holds nothing")
	fake.mu.Unlock()
}

// A browser method finds only a BROWSER row: the id of a FILE tab, and an id
// outside the tab-id alphabet, name no browser tab.
func TestBrowserCallOfAnotherKindOfTabFindsNoTab(t *testing.T) {
	t.Parallel()
	svc, d, fake := setupBrowserService(t)
	dir := t.TempDir()
	require.NoError(t, svc.TabPayloads.Register(t.Context(), RegisterTabPayloadParams{UserID: "user-1", TabID: "f-1", Payload: fileTabPayload(filepath.Join(dir, "a.txt"), dir)}))

	for _, tabID := range []string{"f-1", "../x"} {
		w := callBrowser(t, d, browserUserCaller(), leapmuxv1connect.WorkerBrowserServiceInspectBrowserProcedure, browserRequest(leapmuxv1connect.WorkerBrowserServiceInspectBrowserProcedure, tabID))
		requireBrowserCode(t, w, codes.NotFound, "no browser tab "+tabID)
	}
	assert.Empty(t, fake.registrations())
	assert.Empty(t, listBrowserTabs(t, d, browserUserCaller()), "a FILE tab is no browser tab")
}

// Every browser method releases the hold that it takes on the tab's session,
// so the idle stop of the session is never held off by a finished call.
func TestBrowserEveryMethodReleasesItsHold(t *testing.T) {
	t.Parallel()
	svc, d, fake := setupBrowserService(t)
	registerStoredBrowserTab(t, svc, "b-hold", "")
	for _, method := range registeredBrowserMethods(t, svc) {
		callBrowser(t, d, browserUserCaller(), method, browserRequest(method, "b-hold"))
		fake.mu.Lock()
		holds := fake.holds
		fake.mu.Unlock()
		assert.Zerof(t, holds, "%s kept a hold", method)
	}
	require.NotNil(t, fake.session("b-hold"), "the methods reached the session")
}

// ---- SetBrowserControl, SendBrowserInput, SetBrowserPicker, BindBrowserTab --------

// The user's input follows the controller: it is refused while an agent
// controls, and runs once the user takes control. A controller other than
// USER or AGENT is refused before the tab resolves.
func TestBrowserSetControlAndSendInput(t *testing.T) {
	t.Parallel()
	svc, d, fake := setupBrowserService(t)
	registerStoredBrowserTab(t, svc, "b-ctl", "agent-tab")
	setControl := func(controller leapmuxv1.BrowserController) *testResponseWriter {
		return callBrowser(t, d, browserUserCaller(), leapmuxv1connect.WorkerBrowserServiceSetBrowserControlProcedure, &leapmuxv1.SetBrowserControlRequest{TabId: "b-ctl", Controller: controller})
	}
	input := func() *testResponseWriter {
		return callBrowser(t, d, browserUserCaller(), leapmuxv1connect.WorkerBrowserServiceSendBrowserInputProcedure, browserRequest(leapmuxv1connect.WorkerBrowserServiceSendBrowserInputProcedure, "b-ctl"))
	}
	answeredController := func(w *testResponseWriter) leapmuxv1.BrowserController {
		t.Helper()
		requireBrowserAllowed(t, w, "SetBrowserControl")
		var resp leapmuxv1.SetBrowserControlResponse
		require.NoError(t, proto.Unmarshal(lastResponsePayload(t, w), &resp))
		return resp.GetController()
	}

	for _, controller := range []leapmuxv1.BrowserController{leapmuxv1.BrowserController_BROWSER_CONTROLLER_UNSPECIFIED, leapmuxv1.BrowserController(99)} {
		requireBrowserCode(t, setControl(controller), codes.InvalidArgument, "the controller must be USER or AGENT")
	}
	assert.Empty(t, fake.registrations(), "an unknown controller is refused before the tab resolves")

	requireBrowserCode(t, input(), codes.FailedPrecondition, "take control first")
	assert.Equal(t, leapmuxv1.BrowserController_BROWSER_CONTROLLER_USER, answeredController(setControl(leapmuxv1.BrowserController_BROWSER_CONTROLLER_USER)))
	requireBrowserAllowed(t, input(), "the user's input")
	session := fake.session("b-ctl")
	session.mu.Lock()
	assert.Equal(t, 1, session.inputs)
	session.mu.Unlock()

	assert.Equal(t, leapmuxv1.BrowserController_BROWSER_CONTROLLER_AGENT, answeredController(setControl(leapmuxv1.BrowserController_BROWSER_CONTROLLER_AGENT)))
	requireBrowserCode(t, input(), codes.FailedPrecondition, "take control first")
	session.mu.Lock()
	assert.Equal(t, 1, session.inputs, "an input refused after the hand-back reached no page")
	session.mu.Unlock()
}

func TestBrowserSetPickerReachesTheSession(t *testing.T) {
	t.Parallel()
	svc, d, fake := setupBrowserService(t)
	registerStoredBrowserTab(t, svc, "b-pick", "")
	for _, active := range []bool{true, false} {
		w := callBrowser(t, d, browserUserCaller(), leapmuxv1connect.WorkerBrowserServiceSetBrowserPickerProcedure, &leapmuxv1.SetBrowserPickerRequest{TabId: "b-pick", Active: active, ActivationId: "activation-1"})
		requireBrowserAllowed(t, w, "SetBrowserPicker")
	}
	session := fake.session("b-pick")
	session.mu.Lock()
	defer session.mu.Unlock()
	assert.Equal(t, []pickerCall{
		{active: true, activationID: "activation-1"},
		{active: false, activationID: "activation-1"},
	}, session.pickerCalls)
}

// A binding needs a tab that exists, writes the row even when no session is
// registered, and writes and publishes nothing when it does not change.
func TestBrowserBindEdgeCases(t *testing.T) {
	t.Parallel()
	svc, d, fake := setupBrowserService(t)
	registerStoredBrowserTab(t, svc, "b-bind", "")
	events := recordPayloadEvents(t, svc)
	bind := func(tabID, agentID string) *testResponseWriter {
		return callBrowser(t, d, browserUserCaller(), leapmuxv1connect.WorkerBrowserServiceBindBrowserTabProcedure, &leapmuxv1.BindBrowserTabRequest{TabId: tabID, AgentId: agentID})
	}

	requireBrowserCode(t, bind("", "agent-x"), codes.InvalidArgument, msgBrowserTabNeeded)
	requireBrowserCode(t, bind("b-missing", "agent-x"), codes.NotFound, "no browser tab b-missing")

	requireBrowserAllowed(t, bind("b-bind", "agent-x"), "a binding")
	assert.Equal(t, "agent-x", storedBrowserPayload(t, svc, "b-bind").GetBoundAgentId())
	assert.Empty(t, fake.registrations(), "a binding opens no session")
	events.flush(t)
	require.Len(t, events.forTab("b-bind"), 1)

	requireBrowserAllowed(t, bind("b-bind", "agent-x"), "the same binding again")
	events.flush(t)
	require.Len(t, events.forTab("b-bind"), 1, "the repeated binding publishes nothing")

	requireBrowserAllowed(t, bind("b-bind", "agent-y"), "another binding")
	events.flush(t)
	published := events.forTab("b-bind")
	require.Len(t, published, 2, "the repeated binding publishes nothing")
	assert.Equal(t, "agent-x", published[0].GetPayload().GetBrowser().GetBoundAgentId())
	assert.Equal(t, "agent-y", published[1].GetPayload().GetBrowser().GetBoundAgentId())
}

// ---- ListBrowserTabs --------------------------------------------------------------

// A summary states the row while no session runs, and the live page of a
// session that runs. The list holds the newest tab first.
func TestBrowserListTabsSummarizesTheRowAndTheSession(t *testing.T) {
	t.Parallel()
	svc, d, fake := setupBrowserService(t)
	ownedPayload := browserTabPayload("http://localhost:1/", "agent-tab", "")
	ownedPayload.GetBrowser().Title = "Last saved page"
	require.NoError(t, svc.TabPayloads.Register(t.Context(), RegisterTabPayloadParams{UserID: "user-1", TabID: "b-owned", Payload: ownedPayload}))
	require.NoError(t, svc.TabPayloads.Register(t.Context(), RegisterTabPayloadParams{UserID: "user-1", TabID: "b-bound", Payload: browserTabPayload("http://localhost:2/", "", "agent-tab")}))
	setCreatedAt(t, svc, "b-owned", "2026-12-01T10:00:00.000Z")
	setCreatedAt(t, svc, "b-bound", "2026-12-02T10:00:00.000Z")

	tabs := listBrowserTabs(t, d, browserUserCaller())
	require.Equal(t, []string{"b-bound", "b-owned"}, summaryIDs(tabs), "the newest tab first")
	assert.True(t, proto.Equal(&leapmuxv1.BrowserTabSummary{
		TabId:        "b-bound",
		BoundAgentId: "agent-tab",
		Status:       leapmuxv1.BrowserSessionStatus_BROWSER_SESSION_STATUS_SUSPENDED,
		Controller:   leapmuxv1.BrowserController_BROWSER_CONTROLLER_USER,
		Url:          "http://localhost:2/",
	}, tabs[0]), "a tab that the user opened: %v", tabs[0])
	assert.True(t, proto.Equal(&leapmuxv1.BrowserTabSummary{
		TabId:      "b-owned",
		OwnerTabId: "agent-tab",
		Status:     leapmuxv1.BrowserSessionStatus_BROWSER_SESSION_STATUS_SUSPENDED,
		Controller: leapmuxv1.BrowserController_BROWSER_CONTROLLER_AGENT,
		Url:        "http://localhost:1/",
		Title:      "Last saved page",
	}, tabs[1]), "a tab that an agent opened: %v", tabs[1])

	// The live URL shows before its debounced rewrite reaches the row.
	session := openBrowserSession(t, d, fake, "b-owned")
	session.navigate("http://localhost:1/live", nil)
	owned := listBrowserTabs(t, d, browserUserCaller())[1]
	assert.Equal(t, "http://localhost:1/live", owned.GetUrl())
	assert.Equal(t, leapmuxv1.BrowserSessionStatus_BROWSER_SESSION_STATUS_READY, owned.GetStatus())
	assert.Equal(t, leapmuxv1.BrowserController_BROWSER_CONTROLLER_AGENT, owned.GetController())
	assert.Equal(t, "p1", owned.GetActivePageId())
	assert.Equal(t, "Fake page", owned.GetTitle())
	require.Len(t, owned.GetPages(), 1)
	assert.Equal(t, "http://localhost:1/", storedBrowserPayload(t, svc, "b-owned").GetUrl())
}

// ---- WatchBrowser ---------------------------------------------------------------

// budgetedWatchWriter is a test writer whose channel carries at most budget
// bytes in one payload.
type budgetedWatchWriter struct {
	*testResponseWriter
	budget int
}

func (w *budgetedWatchWriter) MaxPayloadBudget() int { return w.budget }

// unboundWatchWriter is a test writer whose channel cannot bind a stream.
type unboundWatchWriter struct{ *testResponseWriter }

func (unboundWatchWriter) BindStream(channel.StreamController) (func(), bool) { return nil, false }

// startBrowserWatch runs a user's WatchBrowser stream of tabID on writer, and
// returns a channel that closes when the handler returns.
func startBrowserWatch(t *testing.T, d *testServiceDispatcher, writer channel.ResponseWriter, tabID string) <-chan struct{} {
	t.Helper()
	payload, err := proto.Marshal(browserRequest(leapmuxv1connect.WorkerBrowserServiceWatchBrowserProcedure, tabID))
	require.NoError(t, err)
	done := make(chan struct{})
	go func() {
		defer close(done)
		dispatchTestRequest(d, context.Background(), browserUserCaller(), &leapmuxv1.InnerRpcRequest{Method: leapmuxv1connect.WorkerBrowserServiceWatchBrowserProcedure, Payload: payload}, writer)
	}()
	return done
}

// watchViewer waits for the first message of a watch, and returns the viewer
// that the stream opened.
func watchViewer(t *testing.T, w *testResponseWriter, fake *fakeBrowserManager, tabID string) *fakeBrowserViewer {
	t.Helper()
	eventuallyTrue(t, "the first message", func() bool { return len(w.streamsSnapshot()) > 0 })
	session := fake.session(tabID)
	require.NotNil(t, session)
	viewer := session.viewer(0)
	require.NotNil(t, viewer)
	return viewer
}

func testWatchMediaFrame(seq uint64, pageID string, data []byte) *leapmuxv1.BrowserMediaFrame {
	return &leapmuxv1.BrowserMediaFrame{
		PageId: pageID,
		Packet: &leapmuxv1.MediaPacket{
			Packet: &leapmuxv1.MediaPacket_Video{
				Video: &leapmuxv1.MediaVideoFrame{
					Seq:      seq,
					Codec:    leapmuxv1.MediaCodec_MEDIA_CODEC_JPEG,
					Keyframe: true,
					Data:     data,
				},
			},
		},
	}
}

// streamedFrameSeqs lists the sequence numbers of the frames that a watch
// sent, in their order.
func streamedFrameSeqs(t *testing.T, w *testResponseWriter) []uint64 {
	t.Helper()
	var seqs []uint64
	for _, m := range w.streamsSnapshot() {
		var event leapmuxv1.BrowserEvent
		if m.GetPayload() != nil && proto.Unmarshal(m.GetPayload(), &event) == nil && event.GetFrame() != nil {
			seqs = append(seqs, browser.FrameSeq(event.GetFrame()))
		}
	}
	return seqs
}

func awaitWatchEnd(t *testing.T, done <-chan struct{}) {
	t.Helper()
	select {
	case <-done:
	case <-time.After(30 * time.Second):
		t.Fatal("the watch did not end")
	}
}

type refusingInitialBrowserStateWriter struct{ *testResponseWriter }

func (w refusingInitialBrowserStateWriter) SendStream(ctx context.Context, message *leapmuxv1.InnerStreamMessage) error {
	if err := w.testResponseWriter.SendStream(ctx, message); err != nil {
		return err
	}
	return errors.New("the viewer disconnected")
}

func TestBrowserWatchSendsInitialStateBeforeOpeningTheSession(t *testing.T) {
	t.Parallel()
	svc, d, fake := setupBrowserService(t)
	const tabID = "b-startup-order"
	registerStoredBrowserTab(t, svc, tabID, "")
	_, err := fake.Session(t.Context(), browser.SessionKey{UserID: testTabOwner, TabID: tabID, Restored: true})
	require.NoError(t, err)
	session := fake.session(tabID)
	require.NotNil(t, session)
	session.state.Status = leapmuxv1.BrowserSessionStatus_BROWSER_SESSION_STATUS_SUSPENDED
	started := false
	session.onEnsureOpen = func() { started = true }

	writer := refusingInitialBrowserStateWriter{newTestWriter()}
	done := startBrowserWatch(t, d, writer, tabID)
	awaitWatchEnd(t, done)
	messages := writer.streamsSnapshot()
	require.Len(t, messages, 1)
	var event leapmuxv1.BrowserEvent
	require.NoError(t, proto.Unmarshal(messages[0].GetPayload(), &event))
	assert.Equal(t, leapmuxv1.BrowserSessionStatus_BROWSER_SESSION_STATUS_SUSPENDED, event.GetState().GetStatus())
	assert.False(t, started, "the viewer must receive the initial state before the Watch call starts the browser")
}

// A session that closes, because its tab closed, ends the stream with End and
// releases the viewer and the hold.
func TestBrowserWatchEndsWhenTheSessionCloses(t *testing.T) {
	t.Parallel()
	svc, d, fake := setupBrowserService(t)
	registerStoredBrowserTab(t, svc, "b-gone", "")
	w := newTestWriter()
	done := startBrowserWatch(t, d, w, "b-gone")
	viewer := watchViewer(t, w, fake, "b-gone")

	close(viewer.frames)
	awaitWatchEnd(t, done)
	select {
	case <-w.streamEndSignal():
	default:
		t.Fatal("the stream ended without its End message")
	}
	assert.Empty(t, w.rejections())
	_, _, closed := viewer.snapshot()
	assert.True(t, closed)
	fake.mu.Lock()
	assert.Zero(t, fake.holds)
	fake.mu.Unlock()
}

// A frame that the channel cannot carry is dropped and acknowledged, so the
// viewer sends the next frame, which the stream carries.
func TestBrowserWatchDropsAFrameLargerThanTheChannelBudget(t *testing.T) {
	t.Parallel()
	svc, d, fake := setupBrowserService(t)
	registerStoredBrowserTab(t, svc, "b-budget", "")
	w := newTestWriter()
	done := startBrowserWatch(t, d, &budgetedWatchWriter{testResponseWriter: w, budget: 1024}, "b-budget")
	viewer := watchViewer(t, w, fake, "b-budget")

	viewer.frames <- testWatchMediaFrame(1, "p1", make([]byte, 2048))
	viewer.frames <- testWatchMediaFrame(2, "p1", []byte{0xff, 0xd8})
	eventuallyTrue(t, "the frame that fits", func() bool { return len(streamedFrameSeqs(t, w)) > 0 })
	assert.Equal(t, []uint64{2}, streamedFrameSeqs(t, w), "only the frame that fits is sent")
	_, acks, _ := viewer.snapshot()
	assert.Equal(t, []uint64{1}, acks, "the stream acknowledges the dropped frame itself")

	w.deliverStreamRequest(nil, true)
	awaitWatchEnd(t, done)
}

// heldFrameWriter is a test writer that holds the send of its first frame until
// release closes, so the stream goroutine reads no client message meanwhile.
type heldFrameWriter struct {
	*testResponseWriter
	hold    sync.Once
	held    chan struct{}
	release chan struct{}
}

func newHeldFrameWriter() *heldFrameWriter {
	return &heldFrameWriter{testResponseWriter: newTestWriter(), held: make(chan struct{}), release: make(chan struct{})}
}

func (w *heldFrameWriter) SendStream(ctx context.Context, message *leapmuxv1.InnerStreamMessage) error {
	var event leapmuxv1.BrowserEvent
	if proto.Unmarshal(message.GetPayload(), &event) == nil && event.GetFrame() != nil {
		w.hold.Do(func() {
			close(w.held)
			<-w.release
		})
	}
	return w.testResponseWriter.SendStream(ctx, message)
}

// A viewer sends a keyframe request and a changed configuration once. A newer
// report must not remove them while the stream has not read them.
func TestBrowserWatchKeepsAnUnreadKeyframeRequestAndConfiguration(t *testing.T) {
	t.Parallel()
	svc, d, fake := setupBrowserService(t)
	const tabID = "b-unread-report"
	registerStoredBrowserTab(t, svc, tabID, "")
	w := newHeldFrameWriter()
	done := startBrowserWatch(t, d, w, tabID)
	defer func() {
		w.deliverStreamRequest(nil, true)
		awaitWatchEnd(t, done)
	}()
	release := sync.OnceFunc(func() { close(w.release) })
	defer release()
	viewer := watchViewer(t, w.testResponseWriter, fake, tabID)
	viewer.frames <- testWatchMediaFrame(1, "p1", []byte{0xff, 0xd8})
	testutil.Receive(t, w.held, "the stream to send the frame")

	config := &leapmuxv1.MediaStreamConfig{SupportedCodecs: []leapmuxv1.MediaCodec{leapmuxv1.MediaCodec_MEDIA_CODEC_JPEG}}
	for _, update := range []*leapmuxv1.WatchBrowserRequest{
		{Config: config, Feedback: &leapmuxv1.MediaFeedback{RequestKeyframe: true, DecodeQueueDepth: 3}},
		{Feedback: &leapmuxv1.MediaFeedback{LastDecodedSeq: 1, DecodeQueueDepth: 1}},
	} {
		payload, err := proto.Marshal(update)
		require.NoError(t, err)
		w.deliverStreamRequest(payload, false)
	}
	release()

	eventuallyTrue(t, "the acknowledgement", func() bool {
		_, acks, _ := viewer.snapshot()
		return len(acks) > 0
	})
	// The first update belongs to the request that opened the stream.
	updates := viewer.updates()[1:]
	require.Len(t, updates, 1, "a keyframe in the old codec would be of no use, so both parts come in one step")
	assert.True(t, updates[0].feedback.GetRequestKeyframe(), "the request for a keyframe must survive the newer report")
	assert.True(t, proto.Equal(config, updates[0].config), "the configuration must survive the newer report")
	assert.EqualValues(t, 1, updates[0].feedback.GetDecodeQueueDepth(), "the newest measurement applies")
	_, acks, _ := viewer.snapshot()
	assert.Equal(t, []uint64{1}, acks)
}

func TestMergeBrowserUpdateLosesNothingThatAClientStatesOnce(t *testing.T) {
	t.Parallel()
	view := &leapmuxv1.BrowserViewSize{Width: 800, Height: 600}
	config := &leapmuxv1.MediaStreamConfig{MaxFps: 30}
	unread := func() *leapmuxv1.WatchBrowserRequest {
		return &leapmuxv1.WatchBrowserRequest{View: view, Config: config, Feedback: &leapmuxv1.MediaFeedback{LastDecodedSeq: 7, DecodeQueueDepth: 2, RequestKeyframe: true}}
	}
	newest := &leapmuxv1.WatchBrowserRequest{TabId: "b"}
	assert.Same(t, newest, mergeBrowserUpdate(nil, newest))

	merged := mergeBrowserUpdate(unread(), &leapmuxv1.WatchBrowserRequest{})
	assert.Same(t, view, merged.GetView())
	assert.Same(t, config, merged.GetConfig())
	assert.EqualValues(t, 7, merged.GetFeedback().GetLastDecodedSeq())
	assert.EqualValues(t, 2, merged.GetFeedback().GetDecodeQueueDepth(), "an update without a report is no new measurement")

	later := &leapmuxv1.WatchBrowserRequest{View: &leapmuxv1.BrowserViewSize{}, Config: &leapmuxv1.MediaStreamConfig{MaxFps: 5}, Feedback: &leapmuxv1.MediaFeedback{LastDecodedSeq: 6}}
	merged = mergeBrowserUpdate(unread(), later)
	assert.Zero(t, merged.GetView().GetWidth(), "a hidden view is a new view")
	assert.EqualValues(t, 5, merged.GetConfig().GetMaxFps())
	assert.EqualValues(t, 7, merged.GetFeedback().GetLastDecodedSeq(), "an acknowledgement never goes back")
	assert.True(t, merged.GetFeedback().GetRequestKeyframe())
}

// The pictures after a dropped delta picture refer to it, so only a new keyframe
// lets the viewer continue.
func TestBrowserWatchRequestsAKeyframeAfterItDropsADeltaPicture(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name     string
		codec    leapmuxv1.MediaCodec
		keyframe bool
		want     bool
	}{
		{name: "a delta picture", codec: leapmuxv1.MediaCodec_MEDIA_CODEC_H264, want: true},
		// The next keyframe is as large as this one, so a request would repeat without an end.
		{name: "a keyframe", codec: leapmuxv1.MediaCodec_MEDIA_CODEC_H264, keyframe: true},
		{name: "a JPEG picture", codec: leapmuxv1.MediaCodec_MEDIA_CODEC_JPEG, keyframe: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			svc, d, fake := setupBrowserService(t)
			const tabID = "b-drop"
			registerStoredBrowserTab(t, svc, tabID, "")
			w := newTestWriter()
			done := startBrowserWatch(t, d, &budgetedWatchWriter{testResponseWriter: w, budget: 1024}, tabID)
			defer func() {
				w.deliverStreamRequest(nil, true)
				awaitWatchEnd(t, done)
			}()
			viewer := watchViewer(t, w, fake, tabID)
			large := testWatchMediaFrame(1, "p1", make([]byte, 2048))
			large.GetPacket().GetVideo().Codec = tc.codec
			large.GetPacket().GetVideo().Keyframe = tc.keyframe
			viewer.frames <- large
			viewer.frames <- testWatchMediaFrame(2, "p1", []byte{0xff, 0xd8})
			eventuallyTrue(t, "the frame that fits", func() bool { return len(streamedFrameSeqs(t, w)) > 0 })

			requested := slices.ContainsFunc(viewer.updates(), func(update browserViewerUpdate) bool { return update.feedback.GetRequestKeyframe() })
			assert.Equal(t, tc.want, requested)
		})
	}
}

func TestBrowserWatchKeepsAnEarlierDeliveredFrameUntilClientAck(t *testing.T) {
	t.Parallel()
	svc, d, fake := setupBrowserService(t)
	const tabID = "b-budget-after-delivery"
	registerStoredBrowserTab(t, svc, tabID, "")
	w := newTestWriter()
	done := startBrowserWatch(t, d, &budgetedWatchWriter{testResponseWriter: w, budget: 1024}, tabID)
	defer func() {
		w.deliverStreamRequest(nil, true)
		awaitWatchEnd(t, done)
	}()
	viewer := watchViewer(t, w, fake, tabID)
	viewer.frames <- testWatchMediaFrame(1, "", []byte{0xff, 0xd8})
	viewer.frames <- testWatchMediaFrame(2, "", make([]byte, 2048))
	viewer.frames <- testWatchMediaFrame(3, "", []byte{0xff, 0xd8})
	eventuallyTrue(t, "the frame following the discard", func() bool { return len(streamedFrameSeqs(t, w)) == 2 })
	assert.Equal(t, []uint64{1, 3}, streamedFrameSeqs(t, w))
	_, acks, _ := viewer.snapshot()
	require.Empty(t, acks, "the discard must not acknowledge the earlier delivery")

	ack, err := proto.Marshal(&leapmuxv1.WatchBrowserRequest{Feedback: &leapmuxv1.MediaFeedback{LastDecodedSeq: 1}})
	require.NoError(t, err)
	w.deliverStreamRequest(ack, false)
	eventuallyTrue(t, "the client acknowledgement and discard", func() bool {
		_, acks, _ := viewer.snapshot()
		return len(acks) > 0 && acks[len(acks)-1] == 2
	})
}

func TestBrowserShutdownEndsAnOpenWatchBeforeDraining(t *testing.T) {
	t.Parallel()
	clock := testutil.NewQuartzMock(t)
	svc, d, fake := setupBrowserService(t, withClock(clock))
	svc.ShutdownDeadline = drain.NewDeadline(clock, time.Minute)
	const tabID = "b-shutdown-watch"
	registerStoredBrowserTab(t, svc, tabID, "")
	w := newTestWriter()
	watch := startBrowserWatch(t, d, w, tabID)
	watchViewer(t, w, fake, tabID)
	d.CloseAdmission()
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		svc.Shutdown()
	}()
	defer func() {
		w.deliverStreamRequest(nil, true)
		awaitWatchEnd(t, watch)
		<-stopped
	}()
	ctx := testutil.DeadlineContext(t)
	select {
	case <-stopped:
	case <-ctx.Done():
		t.Fatal("shutdown is waiting for the open browser watch")
	}
	awaitWatchEnd(t, watch)
	assert.Equal(t, []time.Duration{10 * time.Second}, fake.shutdownBudgets())
}

// A channel that cannot bind the stream refuses the watch before it opens a
// viewer, and the call holds nothing after it.
func TestBrowserWatchWithoutAStreamBinding(t *testing.T) {
	t.Parallel()
	svc, d, fake := setupBrowserService(t)
	registerStoredBrowserTab(t, svc, "b-unbound", "")
	w := newTestWriter()
	awaitWatchEnd(t, startBrowserWatch(t, d, unboundWatchWriter{w}, "b-unbound"))

	requireBrowserCode(t, w, codes.FailedPrecondition, msgStreamUnavailable)
	session := fake.session("b-unbound")
	require.NotNil(t, session)
	assert.Nil(t, session.viewer(0), "no viewer opens without a stream")
	fake.mu.Lock()
	assert.Zero(t, fake.holds)
	fake.mu.Unlock()
}

func TestBrowserWatchIgnoresAcknowledgementsForUnsentFrames(t *testing.T) {
	t.Parallel()
	svc, d, fake := setupBrowserService(t)
	registerStoredBrowserTab(t, svc, "b-ack", "")
	w := newTestWriter()
	done := startBrowserWatch(t, d, w, "b-ack")
	defer func() {
		w.deliverStreamRequest(nil, true)
		awaitWatchEnd(t, done)
	}()
	viewer := watchViewer(t, w, fake, "b-ack")
	deliver := func(seq uint64, width int32) {
		raw, err := proto.Marshal(&leapmuxv1.WatchBrowserRequest{
			TabId: "b-ack", Feedback: &leapmuxv1.MediaFeedback{LastDecodedSeq: seq},
			View: &leapmuxv1.BrowserViewSize{Width: width, Height: 480, DevicePixelRatio: 1},
		})
		require.NoError(t, err)
		w.deliverStreamRequest(raw, false)
		eventuallyTrue(t, "the client frame's resize", func() bool {
			view, _, _ := viewer.snapshot()
			return view.Width == int(width)
		})
	}

	viewer.frames <- testWatchMediaFrame(5, "p1", []byte{0xff, 0xd8})
	eventuallyTrue(t, "the delivered frame", func() bool { return len(streamedFrameSeqs(t, w)) == 1 })
	deliver(99, 641)
	deliver(5, 642)
	deliver(4, 643)
	// A second valid frame synchronizes with the previous acknowledgement.
	viewer.frames <- testWatchMediaFrame(6, "p1", []byte{0xff, 0xd8})
	eventuallyTrue(t, "the second delivered frame", func() bool { return len(streamedFrameSeqs(t, w)) == 2 })
	_, acks, _ := viewer.snapshot()
	assert.Equal(t, []uint64{5}, acks)
}

// ---- Upload staging ----------------------------------------------------------

// actUpload runs an agent's upload of paths into tabID.
func actUpload(t *testing.T, d *testServiceDispatcher, agentTabID, tabID string, paths ...string) *testResponseWriter {
	t.Helper()
	return callBrowser(t, d, browserAgentCaller(agentTabID), leapmuxv1connect.WorkerBrowserServiceActOnBrowserProcedure, uploadRequest(tabID, paths...))
}

func writeUploadFile(t *testing.T, path, content string) string {
	t.Helper()
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
	require.NoError(t, os.WriteFile(path, []byte(content), 0o600))
	return path
}

// An agent's upload needs the working directory of its own tab: a tab with no
// agent or terminal row, and a working directory that no longer exists,
// upload nothing.
func TestBrowserAgentUploadNeedsTheCallersWorkingDirectory(t *testing.T) {
	t.Parallel()
	svc, d, fake := setupBrowserService(t)
	svc.DataDir = t.TempDir()
	file := writeUploadFile(t, filepath.Join(t.TempDir(), "a.txt"), "a")

	registerStoredBrowserTab(t, svc, "b-ghost", "ghost-agent")
	requireBrowserCode(t, actUpload(t, d, "ghost-agent", "b-ghost", file), codes.FailedPrecondition, "the working directory of the calling tab is unknown")

	gone := filepath.Join(t.TempDir(), "removed")
	require.NoError(t, svc.Queries.CreateAgent(t.Context(), db.CreateAgentParams{ID: "agent-gone", WorkingDir: gone, AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE}))
	registerStoredBrowserTab(t, svc, "b-gone", "agent-gone")
	requireBrowserCode(t, actUpload(t, d, "agent-gone", "b-gone", file), codes.FailedPrecondition, "cannot be read")

	assert.Empty(t, fake.session("b-ghost").actions())
	assert.Empty(t, fake.session("b-gone").actions())
	assert.NoDirExists(t, filepath.Join(svc.DataDir, "browser", "uploads"), "a refused upload stages nothing")
}

// One upload of several files stages each file inside the same batch. A
// refused path prevents the Worker from copying any file in the upload.
func TestBrowserAgentUploadStagesEveryFileOfOneUpload(t *testing.T) {
	t.Parallel()
	svc, d, fake := setupBrowserService(t)
	svc.DataDir = t.TempDir()
	wd := seedUploadingAgent(t, svc, "agent-tab")
	registerStoredBrowserTab(t, svc, "b-many", "agent-tab")
	first := writeUploadFile(t, filepath.Join(wd, "a.txt"), "alpha")
	second := writeUploadFile(t, filepath.Join(wd, "sub", "b.txt"), "beta")
	outside := writeUploadFile(t, filepath.Join(t.TempDir(), "secret.txt"), "secret")

	requireBrowserCode(t, actUpload(t, d, "agent-tab", "b-many", first, outside), codes.FailedPrecondition, "is outside the working directory")
	staging := filepath.Join(svc.DataDir, "browser", "uploads", "b-many", "agent")
	assert.NoDirExists(t, staging, "a refused upload copies none of its files")

	requireBrowserAllowed(t, actUpload(t, d, "agent-tab", "b-many", first, second), "an upload of two files")
	actions := fake.session("b-many").actions()
	require.Len(t, actions, 1)
	staged := actions[0].GetUpload().GetPaths()
	require.Len(t, staged, 2)
	batch := filepath.Dir(filepath.Dir(staged[0]))
	assert.Equal(t, staging, filepath.Dir(batch))
	require.Equal(t, []string{
		filepath.Join(batch, "1", "a.txt"),
		filepath.Join(batch, "2", "b.txt"),
	}, staged)
	for i, want := range []string{"alpha", "beta"} {
		content, err := os.ReadFile(staged[i])
		require.NoError(t, err)
		assert.Equal(t, want, string(content))
	}
}

func TestBrowserAgentUploadWaitsForBrowserReady(t *testing.T) {
	t.Parallel()
	svc, d, fake := setupBrowserService(t)
	svc.DataDir = t.TempDir()
	wd := seedUploadingAgent(t, svc, "agent-tab")
	registerStoredBrowserTab(t, svc, "b-wait", "agent-tab")
	file := writeUploadFile(t, filepath.Join(wd, "a.txt"), "alpha")

	// When WaitReady fails, upload fails with Unavailable and stages nothing.
	fake.mu.Lock()
	fake.waitReadyErr = browser.ErrShutdown
	fake.mu.Unlock()
	requireRejection(t, actUpload(t, d, "agent-tab", "b-wait", file), codes.Unavailable)
	staging := filepath.Join(svc.DataDir, "browser", "uploads", "b-wait")
	assert.NoDirExists(t, staging)

	// While WaitReady blocks (e.g. startup sweep), no upload dir is created yet.
	entered := make(chan struct{})
	release := make(chan struct{})
	fake.mu.Lock()
	fake.waitReadyErr = nil
	fake.onWaitReady = func(ctx context.Context) error {
		close(entered)
		select {
		case <-release:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	fake.mu.Unlock()

	done := make(chan *testResponseWriter, 1)
	go func() {
		done <- actUpload(t, d, "agent-tab", "b-wait", file)
	}()
	testutil.Receive(t, entered, "stageAgentUploads to reach WaitReady")
	assert.NoDirExists(t, staging, "uploads must not be staged before WaitReady returns")
	close(release)
	requireBrowserAllowed(t, testutil.Receive(t, done, "upload to finish after WaitReady"), "upload after ready")
	assert.DirExists(t, staging)
}

// Two files of one name from two directories of the working directory reach
// the page as two files, each with its own content and its own name.
func TestBrowserAgentUploadOfTwoFilesThatShareAName(t *testing.T) {
	t.Parallel()
	svc, d, fake := setupBrowserService(t)
	svc.DataDir = t.TempDir()
	wd := seedUploadingAgent(t, svc, "agent-tab")
	registerStoredBrowserTab(t, svc, "b-names", "agent-tab")
	first := writeUploadFile(t, filepath.Join(wd, "before", "shot.png"), "first")
	second := writeUploadFile(t, filepath.Join(wd, "after", "shot.png"), "second")

	requireBrowserAllowed(t, actUpload(t, d, "agent-tab", "b-names", first, second), "an upload of two files that share a name")
	actions := fake.session("b-names").actions()
	require.Len(t, actions, 1)
	staged := actions[0].GetUpload().GetPaths()
	require.Len(t, staged, 2)
	assert.NotEqual(t, staged[0], staged[1])
	for i, want := range []string{"first", "second"} {
		assert.Equal(t, "shot.png", filepath.Base(staged[i]), "the page sees the file's own name")
		content, err := os.ReadFile(staged[i])
		require.NoError(t, err)
		assert.Equal(t, want, string(content))
	}
}

func TestCopyAgentUploadBatchRemovesItsCopiesOnFailure(t *testing.T) {
	t.Parallel()
	rootDir, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	root, err := os.OpenRoot(rootDir)
	require.NoError(t, err)
	t.Cleanup(func() { _ = root.Close() })
	staging := t.TempDir()
	first := writeUploadFile(t, filepath.Join(rootDir, "first.txt"), "first")
	second := writeUploadFile(t, filepath.Join(rootDir, "second.txt"), "second")
	firstChecked, err := checkUploadPath(root, first)
	require.NoError(t, err)
	secondChecked, err := checkUploadPath(root, second)
	require.NoError(t, err)
	other, err := copyAgentUploadBatch(root, staging, []checkedUpload{firstChecked})
	require.NoError(t, err)
	require.Len(t, other.paths, 1)

	require.NoError(t, os.Remove(second))
	paths, err := copyAgentUploadBatch(root, staging, []checkedUpload{firstChecked, secondChecked})
	require.ErrorContains(t, err, "cannot be read")
	assert.Empty(t, paths.paths)
	batches, err := os.ReadDir(staging)
	require.NoError(t, err)
	assert.Len(t, batches, 1, "the failed batch leaves no partial copies")
	assert.FileExists(t, other.paths[0], "the previous batch keeps its copy")
}

// The limit of one uploaded file is inclusive: a file of exactly
// maxAgentUploadBytes uploads, and one byte more is refused.
func TestBrowserAgentUploadSizeLimit(t *testing.T) {
	t.Parallel()
	svc, d, fake := setupBrowserService(t)
	svc.DataDir = t.TempDir()
	wd := seedUploadingAgent(t, svc, "agent-tab")
	registerStoredBrowserTab(t, svc, "b-size", "agent-tab")
	sparse := func(name string, size int64) string {
		path := filepath.Join(wd, name)
		f, err := os.Create(path)
		require.NoError(t, err)
		require.NoError(t, f.Truncate(size))
		require.NoError(t, f.Close())
		return path
	}
	atLimit := sparse("at-limit.bin", maxAgentUploadBytes)
	overLimit := sparse("over-limit.bin", maxAgentUploadBytes+1)

	requireBrowserCode(t, actUpload(t, d, "agent-tab", "b-size", overLimit), codes.FailedPrecondition, "is larger than 64 MiB")
	requireBrowserAllowed(t, actUpload(t, d, "agent-tab", "b-size", atLimit), "a file of exactly the limit")
	actions := fake.session("b-size").actions()
	require.Len(t, actions, 1)
	info, err := os.Stat(actions[0].GetUpload().GetPaths()[0])
	require.NoError(t, err)
	assert.EqualValues(t, maxAgentUploadBytes, info.Size(), "the copy holds the whole file")
}

func TestCheckUploadPathComparesPathComponents(t *testing.T) {
	t.Parallel()
	parent, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	rootPath := filepath.Join(parent, "repo")
	inside := writeUploadFile(t, filepath.Join(rootPath, "src", "a.go"), "inside")
	hidden := writeUploadFile(t, filepath.Join(rootPath, "..hidden"), "inside")
	sibling := writeUploadFile(t, filepath.Join(parent, "repo-sibling", "a.go"), "outside")
	other := writeUploadFile(t, filepath.Join(parent, "x"), "outside")
	root, err := os.OpenRoot(rootPath)
	require.NoError(t, err)
	t.Cleanup(func() { _ = root.Close() })
	for _, tc := range []struct {
		path string
		want string
	}{
		{inside, filepath.Join("src", "a.go")},
		{hidden, "..hidden"},
		{sibling, ""},
		{other, ""},
		{parent, ""},
	} {
		checked, err := checkUploadPath(root, tc.path)
		if tc.want == "" {
			require.ErrorContains(t, err, "outside the working directory", "%s", tc.path)
			continue
		}
		require.NoError(t, err)
		assert.Equal(t, tc.want, checked.relativePath)
	}
}

func TestBrowserCloseSerializesRowRetirement(t *testing.T) {
	t.Parallel()
	for _, closeKind := range []string{"direct", "reconciliation", "creation cancellation"} {
		t.Run(closeKind, func(t *testing.T) {
			svc, d, fake := setupBrowserService(t)
			const tabID = "b-closing-locked"
			if closeKind == "creation cancellation" {
				seedPendingBrowserCreation(t, svc, tabID, "agent-tab")
			}
			registerStoredBrowserTab(t, svc, tabID, "agent-tab")
			unlock := sync.OnceFunc(svc.browserTabs.lock(tabID))
			t.Cleanup(unlock)
			// A CloseTab replies before its close ends, so the test waits for
			// the outcome of the close.
			var closing *startedClose
			done := make(chan struct{})
			if closeKind == "reconciliation" {
				go func() {
					defer close(done)
					svc.closeRetiredTab(t.Context(), "user-1", &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_BROWSER, TabId: tabID}, keepWorktreeChoice)
				}()
			} else {
				close(done)
				closing = startCloseAs(t, d, t.Context(), browserUserCaller(), closeBrowserRequest(tabID, leapmuxv1.TabType_TAB_TYPE_BROWSER))
			}
			waitForBrowserTabLockReferences(t, svc, tabID, 2)
			_, err := svc.TabPayloads.Get(t.Context(), "user-1", tabID)
			assert.NoError(t, err, "the row remains readable while another call holds the lock")
			unlock()
			<-done
			if closing != nil {
				closing.wait(t, svc)
			}
			closed, rowGone := fake.calls()
			assert.Equal(t, []string{"user-1/" + tabID}, closed)
			assert.Equal(t, []bool{true}, rowGone)
		})
	}
}

func waitForBrowserTabLockReferences(t *testing.T, svc *Service, tabID string, count int) {
	t.Helper()
	eventuallyTrue(t, "the Browser tab callers to reach the lock", func() bool {
		svc.browserTabs.mu.Lock()
		defer svc.browserTabs.mu.Unlock()
		l := svc.browserTabs.locks[tabID]
		return l != nil && l.refs == count
	})
}

func TestBrowserArchivePrecedesAvailabilityOnTheDefaultTab(t *testing.T) {
	t.Parallel()
	svc, d, fake := setupBrowserService(t)
	registerStoredBrowserTab(t, svc, "b-archived", "agent-tab")
	_, err := svc.ApplyTabArchiveState(t.Context(), leapmuxv1.WorkspaceArchiveState_WORKSPACE_ARCHIVE_STATE_ARCHIVED,
		userid.MustNew("user-1"),
		[]*leapmuxv1.TabIdent{{TabType: leapmuxv1.TabType_TAB_TYPE_BROWSER, TabId: "b-archived"}})
	require.NoError(t, err)
	agent := browserAgentCaller("agent-tab")
	for _, enabled := range []bool{false, true} {
		svc.BrowserEnabled = enabled
		for _, tabID := range []string{"", "b-archived"} {
			_, refusal := actTarget(t, d, agent, tabID)
			assert.Equal(t, int32(codes.FailedPrecondition), refusal.code)
			assert.Contains(t, refusal.message, "archived workspace", "tab %q, enabled %t", tabID, enabled)
		}
	}
	assert.Empty(t, fake.registrations())
	svc.BrowserEnabled = false
	_, refusal := actTarget(t, d, browserAgentCaller("no-tab"), "")
	assert.Equal(t, msgBrowsersDisabled, refusal.message)
}

func TestCopyUploadRefusesSourceReplacementBeforeOpen(t *testing.T) {
	t.Parallel()
	rootDir, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	root, err := os.OpenRoot(rootDir)
	require.NoError(t, err)
	t.Cleanup(func() { _ = root.Close() })
	source := writeUploadFile(t, filepath.Join(rootDir, "original.txt"), "original")
	checked, err := checkUploadPath(root, source)
	require.NoError(t, err)
	require.NoError(t, os.Rename(source, filepath.Join(rootDir, "moved.txt")))
	writeUploadFile(t, source, "replacement")

	target := filepath.Join(t.TempDir(), "staged.txt")
	_, err = copyUpload(root, checked, target, maxAgentUploadTotalBytes)
	require.ErrorContains(t, err, "changed while it was uploaded")
	assert.NoFileExists(t, target)
}

func TestBrowserActSeparatesMissingDefaultFromAnExplicitTarget(t *testing.T) {
	t.Parallel()
	_, d, _ := setupBrowserService(t)
	caller := browserAgentCaller("agent-tab")
	method := leapmuxv1connect.WorkerBrowserServiceActOnBrowserProcedure
	req := &leapmuxv1.ActOnBrowserRequest{
		Target: &leapmuxv1.BrowserTarget{},
		Action: &leapmuxv1.ActOnBrowserRequest_NavigateUrl{NavigateUrl: "about:blank"},
	}
	w := callBrowser(t, d, caller, method, req)
	requireBrowserCode(t, w, codes.NotFound, "")
	require.Len(t, w.errors, 1)
	assert.Equal(t, leapmuxv1.RpcErrorDomain_RPC_ERROR_DOMAIN_BROWSER, w.errors[0].domain)
	assert.Equal(t, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_NO_DEFAULT_BROWSER, w.errors[0].reason)

	// Explicit missing tab returns NotFound without NO_DEFAULT_BROWSER reason.
	req.Target = &leapmuxv1.BrowserTarget{TabId: "b-missing"}
	w = callBrowser(t, d, caller, method, req)
	requireBrowserCode(t, w, codes.NotFound, "")
	require.Len(t, w.errors, 1)
	assert.Equal(t, leapmuxv1.RpcErrorDomain_RPC_ERROR_DOMAIN_BROWSER, w.errors[0].domain)
	assert.Equal(t, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_UNSPECIFIED, w.errors[0].reason)
}

func TestBrowserBindRefusesWhenItsPayloadUpdateAffectsNoRow(t *testing.T) {
	t.Parallel()
	svc, d, fake := setupBrowserService(t)
	const tabID = "b-bind-no-update"
	registerStoredBrowserTab(t, svc, tabID, "")
	openBrowserSession(t, d, fake, tabID)
	_, err := svc.DB.ExecContext(t.Context(), `
		CREATE TRIGGER omit_browser_update BEFORE UPDATE OF payload ON worker_tab_payloads
		WHEN OLD.tab_id = 'b-bind-no-update'
		BEGIN
			SELECT RAISE(IGNORE);
		END;
	`)
	require.NoError(t, err)
	w := callBrowser(t, d, browserUserCaller(), leapmuxv1connect.WorkerBrowserServiceBindBrowserTabProcedure,
		&leapmuxv1.BindBrowserTabRequest{TabId: tabID, AgentId: "agent-proposed"})
	requireBrowserCode(t, w, codes.NotFound, tabID)
	assert.Empty(t, storedBrowserPayload(t, svc, tabID).GetBoundAgentId())
}

func TestSendBrowserEvent_MarshalErrorIncludesBrowserDomain(t *testing.T) {
	t.Parallel()
	w := newTestWriter()
	ok := sendBrowserEvent(w, &leapmuxv1.BrowserEvent{
		Event: &leapmuxv1.BrowserEvent_State{
			State: &leapmuxv1.BrowserState{ActivePageId: "\xff"},
		},
	})
	assert.False(t, ok)
	msgs := w.streamsSnapshot()
	require.Len(t, msgs, 1)
	require.NotNil(t, msgs[0].GetError())
	assert.Equal(t, int32(codes.Internal), msgs[0].GetError().GetCode())
	assert.Equal(t, leapmuxv1.RpcErrorDomain_RPC_ERROR_DOMAIN_BROWSER, msgs[0].GetError().GetDomain())
}

func TestStageAgentUploads_CapsFileCountTotalBytesAndChecksControl(t *testing.T) {
	t.Parallel()
	svc, d, fake := setupBrowserService(t)
	svc.DataDir = t.TempDir()
	wd := seedUploadingAgent(t, svc, "agent-tab")
	const tabID = "b-upload-caps"
	registerStoredBrowserTab(t, svc, tabID, "agent-tab")

	// 1. Exceeding the batch file count cap fails before copying anything.
	var many []string
	for i := range 33 {
		many = append(many, writeUploadFile(t, filepath.Join(wd, fmt.Sprintf("f-%d.txt", i)), "x"))
	}
	requireBrowserCode(t, actUpload(t, d, "agent-tab", tabID, many...), codes.FailedPrecondition, "at most")
	assert.NoDirExists(t, filepath.Join(svc.DataDir, "browser", "uploads", tabID))

	// 2. Exceeding total batch bytes across multiple files fails before copying anything.
	sparse := func(name string, size int64) string {
		path := filepath.Join(wd, name)
		f, err := os.Create(path)
		require.NoError(t, err)
		require.NoError(t, f.Truncate(size))
		require.NoError(t, f.Close())
		return path
	}
	f1 := sparse("part1.bin", 50<<20)
	f2 := sparse("part2.bin", 50<<20)
	f3 := sparse("part3.bin", 50<<20)
	requireBrowserCode(t, actUpload(t, d, "agent-tab", tabID, f1, f2, f3), codes.FailedPrecondition, "together")
	assert.NoDirExists(t, filepath.Join(svc.DataDir, "browser", "uploads", tabID))

	// 3. When the user controls the tab, agent upload fails before staging files on disk.
	session := openBrowserSession(t, d, fake, tabID)
	session.SetController(leapmuxv1.BrowserController_BROWSER_CONTROLLER_USER)
	small := writeUploadFile(t, filepath.Join(wd, "small.txt"), "hi")
	requireBrowserCode(t, actUpload(t, d, "agent-tab", tabID, small), codes.FailedPrecondition, "the user controls")
	assert.NoDirExists(t, filepath.Join(svc.DataDir, "browser", "uploads", tabID))
}

type closingOnOpenSession struct {
	browserSession
	onEnsureOpen func()
}

func (s closingOnOpenSession) EnsureOpen(ctx context.Context) error {
	if s.onEnsureOpen != nil {
		s.onEnsureOpen()
	}
	return s.browserSession.EnsureOpen(ctx)
}

func TestBrowserPendingCloseRefusesOpenCDPEndpointAndAgentRecording(t *testing.T) {
	t.Parallel()
	t.Run("OpenCDPEndpoint checks checkBrowserClosing after EnsureOpen", func(t *testing.T) {
		t.Parallel()
		svc, d, fake := setupBrowserService(t)
		const tabID = "b-cdp-closing"
		key := seedPendingBrowserCreation(t, svc, tabID, "agent-tab")
		registerStoredBrowserTab(t, svc, tabID, "agent-tab")
		svc.Browsers = browserLifetimeManager{fakeBrowserManager: fake, wrap: func(session browserSession) browserSession {
			return closingOnOpenSession{browserSession: session, onEnsureOpen: func() {
				row, err := svc.Queries.GetTabCreation(t.Context(), key)
				require.NoError(t, err)
				_, err = setCreationCancel(t.Context(), svc.Queries, row, keepWorktreeChoice, cancelLost, false)
				require.NoError(t, err)
			}}
		}}
		w := callBrowser(t, d, browserAgentCaller("agent-tab"), leapmuxv1connect.WorkerBrowserServiceOpenBrowserCdpEndpointProcedure,
			&leapmuxv1.OpenBrowserCdpEndpointRequest{TabId: tabID})
		requireBrowserCode(t, w, codes.FailedPrecondition, "the browser tab is closing")
	})

	t.Run("agent record start checks checkBrowserClosing", func(t *testing.T) {
		t.Parallel()
		svc, d, fake := setupBrowserService(t)
		const tabID = "b-agent-rec-closing"
		key := seedPendingBrowserCreation(t, svc, tabID, "agent-tab")
		registerStoredBrowserTab(t, svc, tabID, "agent-tab")
		// Transition tab_creations to cancelRequested right after resolve registers the session.
		svc.Browsers = browserLifetimeManager{fakeBrowserManager: fake, wrap: func(session browserSession) browserSession {
			row, err := svc.Queries.GetTabCreation(t.Context(), key)
			require.NoError(t, err)
			_, err = setCreationCancel(t.Context(), svc.Queries, row, keepWorktreeChoice, cancelLost, false)
			require.NoError(t, err)
			return session
		}}
		start := &leapmuxv1.ActOnBrowserRequest{
			Target: &leapmuxv1.BrowserTarget{TabId: tabID},
			Action: &leapmuxv1.ActOnBrowserRequest_Record{Record: &leapmuxv1.BrowserRecordAction{Operation: leapmuxv1.BrowserRecordOperation_BROWSER_RECORD_OPERATION_START}},
		}
		w := callBrowser(t, d, browserAgentCaller("agent-tab"), leapmuxv1connect.WorkerBrowserServiceActOnBrowserProcedure, start)
		requireBrowserCode(t, w, codes.FailedPrecondition, "the browser tab is closing")
	})
}

func TestHandleBindBrowserTab_ErrorsIncludeBrowserDomain(t *testing.T) {
	t.Parallel()
	_, d, _ := setupBrowserService(t)
	w := callBrowser(t, d, browserUserCaller(), leapmuxv1connect.WorkerBrowserServiceBindBrowserTabProcedure,
		&leapmuxv1.BindBrowserTabRequest{TabId: "b-missing", AgentId: "agent-1"})
	requireBrowserCode(t, w, codes.NotFound, "b-missing")
	require.Len(t, w.errors, 1)
	assert.Equal(t, leapmuxv1.RpcErrorDomain_RPC_ERROR_DOMAIN_BROWSER, w.errors[0].domain)

	wEmpty := callBrowser(t, d, browserUserCaller(), leapmuxv1connect.WorkerBrowserServiceBindBrowserTabProcedure,
		&leapmuxv1.BindBrowserTabRequest{TabId: ""})
	requireBrowserCode(t, wEmpty, codes.InvalidArgument, msgBrowserTabNeeded)
	require.Len(t, wEmpty.errors, 1)
	assert.Equal(t, leapmuxv1.RpcErrorDomain_RPC_ERROR_DOMAIN_BROWSER, wEmpty.errors[0].domain)
}
