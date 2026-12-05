package service

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/rpcaccess"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/util/userid"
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
	leapmuxv1connect.WorkerBrowserServiceAnswerBrowserApprovalProcedure,
	leapmuxv1connect.WorkerBrowserServiceSetBrowserRawCdpProcedure,
	leapmuxv1connect.WorkerBrowserServiceDeleteBrowserProfileProcedure,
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
	case leapmuxv1connect.WorkerBrowserServiceSetBrowserPickerProcedure:
		return &leapmuxv1.SetBrowserPickerRequest{TabId: tabID, Active: true, ActivationId: "activation-1"}
	case leapmuxv1connect.WorkerBrowserServiceListBrowserDevServersProcedure:
		return &leapmuxv1.ListBrowserDevServersRequest{}
	case leapmuxv1connect.WorkerBrowserServiceReadBrowserRecordingProcedure:
		return &leapmuxv1.ReadBrowserRecordingRequest{TabId: tabID, RecordingId: "recording1"}
	case leapmuxv1connect.WorkerBrowserServiceReadBrowserDownloadProcedure:
		return &leapmuxv1.ReadBrowserDownloadRequest{TabId: tabID, DownloadId: "download1"}
	case leapmuxv1connect.WorkerBrowserServiceProvideBrowserFilesProcedure:
		return &leapmuxv1.ProvideBrowserFilesRequest{TabId: tabID, ChooserId: "chooser1"}
	case leapmuxv1connect.WorkerBrowserServiceAnswerBrowserApprovalProcedure:
		return &leapmuxv1.AnswerBrowserApprovalRequest{TabId: tabID, ApprovalId: "approval-1", Decision: leapmuxv1.BrowserApprovalDecision_BROWSER_APPROVAL_DECISION_ALLOW_ONCE}
	case leapmuxv1connect.WorkerBrowserServiceOpenBrowserCdpEndpointProcedure:
		return &leapmuxv1.OpenBrowserCdpEndpointRequest{TabId: tabID}
	case leapmuxv1connect.WorkerBrowserServiceSetBrowserRawCdpProcedure:
		return &leapmuxv1.SetBrowserRawCdpRequest{TabId: tabID, Allowed: true}
	case leapmuxv1connect.WorkerBrowserServiceListBrowserProfilesProcedure:
		return &leapmuxv1.ListBrowserProfilesRequest{}
	case leapmuxv1connect.WorkerBrowserServiceDeleteBrowserProfileProcedure:
		return &leapmuxv1.DeleteBrowserProfileRequest{Profile: "work"}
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
		time.Sleep(5 * time.Millisecond) //nolint:forbidigo // polls a handler goroutine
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

func requireBrowserAllowed(t *testing.T, w *testResponseWriter, method string) {
	t.Helper()
	got := browserAnswerError(w)
	assert.Zerof(t, got.code, "%s answered %q", method, got.message)
}

func TestBrowserUsersOnlyMethodsRefuseEveryAgent(t *testing.T) {
	t.Parallel()
	svc, d, fake := setupBrowserService(t)
	registerStoredBrowserTab(t, svc, "b-1", "agent-tab")

	listed := map[string]bool{}
	for _, method := range usersOnlyBrowserMethods {
		listed[method] = true
		declared, ok := rpcaccess.Lookup(method)
		require.True(t, ok)
		assert.Equal(t, leapmuxv1.Scope_SCOPE_BROWSER_CONTROL, declared.Access.GetScope(), "%s must declare browser:control", method)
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
	for _, method := range registeredBrowserMethods(t, svc) {
		declared, ok := rpcaccess.Lookup(method)
		require.True(t, ok)
		if declared.Access.GetScope() == leapmuxv1.Scope_SCOPE_BROWSER_CONTROL {
			assert.True(t, listed[method], "%s declares browser:control but the users-only list lacks it", method)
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
		if usersOnly[method] || method == leapmuxv1connect.WorkerBrowserServiceListBrowserTabsProcedure ||
			method == leapmuxv1connect.WorkerBrowserServiceListBrowserDevServersProcedure ||
			method == leapmuxv1connect.WorkerBrowserServiceListBrowserProfilesProcedure {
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
	// The user allows raw CDP, so OpenBrowserCdpEndpoint answers the owner and
	// the bound agent; the ownership rule refuses the stranger first.
	session, err := fake.Session(t.Context(), browser.SessionKey{UserID: userid.MustNew("user-1"), TabID: "b-owned", OwnerTabID: "owner-agent", BoundAgentID: "bound-agent"})
	require.NoError(t, err)
	session.SetRawCDP(true)
	for _, method := range tabResolvingMethods(t, svc) {
		w := callBrowser(t, d, browserAgentCaller("stranger"), method, browserRequest(method, "b-owned"))
		requireBrowserCode(t, w, codes.FailedPrecondition, "ask the user to bind it to you")
		for _, agent := range []string{"owner-agent", "bound-agent"} {
			w := callBrowser(t, d, browserAgentCaller(agent), method, browserRequest(method, "b-owned"))
			requireBrowserAllowed(t, w, method+" from "+agent)
		}
	}
}

// An agent of another Worker that the user bound to a tab uses it through
// the relay, which states the agent's tab as the source. Its default tab
// resolves here, on the Worker that hosts the tab, from that source. Another
// relayed tab may not use it.
func TestBrowserRelayedBoundAgentUsesTheTab(t *testing.T) {
	t.Parallel()
	svc, d, fake := setupBrowserService(t)
	require.NoError(t, svc.TabPayloads.Register(t.Context(), RegisterTabPayloadParams{UserID: "user-1", TabID: "b-remote", Payload: browserTabPayload("http://localhost:5173/", "owner-agent", "remote-agent")}))
	// The user allows raw CDP, so OpenBrowserCdpEndpoint answers the bound
	// agent; the ownership rule refuses the other relayed tab first.
	session, err := fake.Session(t.Context(), browser.SessionKey{UserID: userid.MustNew("user-1"), TabID: "b-remote", OwnerTabID: "owner-agent", BoundAgentID: "remote-agent"})
	require.NoError(t, err)
	session.SetRawCDP(true)
	for _, method := range tabResolvingMethods(t, svc) {
		w := callBrowser(t, d, browserRelayedCaller("remote-agent"), method, browserRequest(method, "b-remote"))
		requireBrowserAllowed(t, w, method+" from the bound agent of another Worker")
		w = callBrowser(t, d, browserRelayedCaller("other-remote-agent"), method, browserRequest(method, "b-remote"))
		requireBrowserCode(t, w, codes.FailedPrecondition, "ask the user to bind it to you")
	}
	got, refusal := actTarget(t, d, browserRelayedCaller("remote-agent"), "")
	require.Zero(t, refusal.code, refusal.message)
	assert.Equal(t, "b-remote", got, "the default tab of the relayed agent")
}

func listBrowserProfiles(t *testing.T, d *testServiceDispatcher, caller channel.Caller) []string {
	t.Helper()
	w := callBrowser(t, d, caller, leapmuxv1connect.WorkerBrowserServiceListBrowserProfilesProcedure, &leapmuxv1.ListBrowserProfilesRequest{})
	require.Zero(t, browserAnswerError(w).code, browserAnswerError(w).message)
	var resp leapmuxv1.ListBrowserProfilesResponse
	responses := w.responsesSnapshot()
	require.Len(t, responses, 1)
	require.NoError(t, proto.Unmarshal(responses[0].GetPayload(), &resp))
	return resp.GetProfiles()
}

// The user and an agent list the Worker's profiles; only the user deletes
// one (the users-only sweep covers the agent's refusal).
func TestBrowserProfilesListAndDelete(t *testing.T) {
	t.Parallel()
	svc, d, fake := setupBrowserService(t)
	fake.setProfiles("home", "work", "spare")
	assert.Equal(t, []string{"home", "work", "spare"}, listBrowserProfiles(t, d, browserUserCaller()))
	assert.Equal(t, []string{"home", "work", "spare"}, listBrowserProfiles(t, d, browserAgentCaller("agent-tab")))

	deleteProfile := func(name string) *testResponseWriter {
		return callBrowser(t, d, browserUserCaller(), leapmuxv1connect.WorkerBrowserServiceDeleteBrowserProfileProcedure, &leapmuxv1.DeleteBrowserProfileRequest{Profile: name})
	}
	// A profile is in use while any tab's payload names it, whether or not a
	// session of it is registered: this one never opened.
	require.NoError(t, svc.TabPayloads.Register(t.Context(), RegisterTabPayloadParams{UserID: "user-1", TabID: "b-work", Payload: profileBrowserPayload("work")}))
	requireBrowserCode(t, deleteProfile("work"), codes.FailedPrecondition, "the profile work is in use by a browser tab")
	requireBrowserCode(t, deleteProfile("../work"), codes.InvalidArgument, "is not a profile name")
	requireBrowserCode(t, deleteProfile("missing"), codes.NotFound, "no browser profile missing")
	requireBrowserAllowed(t, deleteProfile("spare"), "a delete of an unused profile")
	assert.Equal(t, []string{"spare"}, fake.deletedProfiles())
	assert.Equal(t, []string{"home", "work"}, listBrowserProfiles(t, d, browserUserCaller()))
}

// A profile's payload of another user still uses the profile, whose directory
// belongs to the Worker.
func TestBrowserProfileInUseByAnyUser(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupBrowserService(t)
	require.NoError(t, svc.TabPayloads.Register(t.Context(), RegisterTabPayloadParams{UserID: "user-2", TabID: "b-theirs", Payload: profileBrowserPayload("work")}))
	require.NoError(t, svc.TabPayloads.Register(t.Context(), RegisterTabPayloadParams{UserID: "user-1", TabID: "b-plain", Payload: browserTabPayload("http://localhost:5173/", "", "")}))
	inUse, err := svc.browserProfileInUse(t.Context(), "work", "", "")
	require.NoError(t, err)
	assert.True(t, inUse)
	inUse, err = svc.browserProfileInUse(t.Context(), "work", "user-2", "b-theirs")
	require.NoError(t, err)
	assert.False(t, inUse, "the tab's own row is no rival")
	inUse, err = svc.browserProfileInUse(t.Context(), "home", "", "")
	require.NoError(t, err)
	assert.False(t, inUse)
}

func TestBrowserProfileDeletionSerializesTheUseCheckAndRemoval(t *testing.T) {
	t.Parallel()
	svc, d, fake := setupBrowserService(t)
	fake.setProfiles("work")
	checked := false
	fake.afterProfileCheck = func() {
		checked = true
		if svc.browserTabs.profileRegistration.TryLock() {
			svc.browserTabs.profileRegistration.Unlock()
			t.Error("a tab can claim the profile after deletion checked whether it is in use")
		}
	}
	w := callBrowser(t, d, browserUserCaller(), leapmuxv1connect.WorkerBrowserServiceDeleteBrowserProfileProcedure,
		&leapmuxv1.DeleteBrowserProfileRequest{Profile: "work"})
	requireBrowserAllowed(t, w, "delete the unused profile")
	assert.True(t, checked)
	assert.Equal(t, []string{"work"}, fake.deletedProfiles())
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

	// A user must name the tab.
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

func TestDirectBrowserReadUsesItsScopeWithoutBrowserControl(t *testing.T) {
	t.Parallel()
	svc, d, _ := setupBrowserService(t)
	registerStoredBrowserTab(t, svc, "b-user", "")
	caller := channel.NewCaller(userid.MustNew("user-1"), mustScopes("browser:read"))
	require.Equal(t, []string{"b-user"}, summaryIDs(listBrowserTabs(t, d, caller)))
	read := callBrowser(t, d, caller, leapmuxv1connect.WorkerBrowserServiceInspectBrowserProcedure,
		browserRequest(leapmuxv1connect.WorkerBrowserServiceInspectBrowserProcedure, "b-user"))
	requireNoRejection(t, read)
	control := callBrowser(t, d, caller, leapmuxv1connect.WorkerBrowserServiceSetBrowserControlProcedure,
		&leapmuxv1.SetBrowserControlRequest{TabId: "b-user"})
	requireRejection(t, control, codes.PermissionDenied)
}

func TestDirectBrowserWriteCanDriveThePageWithoutWindowControl(t *testing.T) {
	t.Parallel()
	svc, d, fake := setupBrowserService(t)
	const tabID = "b-user"
	registerStoredBrowserTab(t, svc, tabID, "")
	caller := channel.NewCaller(userid.MustNew("user-1"), mustScopes("browser:write"))
	method := leapmuxv1connect.WorkerBrowserServiceActOnBrowserProcedure
	w := callBrowser(t, d, caller, method, browserRequest(method, tabID))
	requireNoRejection(t, w)
	w = callBrowser(t, d, caller, method, &leapmuxv1.ActOnBrowserRequest{
		Target: &leapmuxv1.BrowserTarget{TabId: tabID},
		Action: &leapmuxv1.ActOnBrowserRequest_Window{Window: &leapmuxv1.BrowserWindowAction{}},
	})
	requireRejection(t, w, codes.PermissionDenied)
	assert.Len(t, fake.session(tabID).actions(), 1)
}

func TestBrowserListTabs(t *testing.T) {
	t.Parallel()
	svc, d, _ := setupBrowserService(t)
	require.NoError(t, svc.TabPayloads.Register(t.Context(), RegisterTabPayloadParams{UserID: "user-1", TabID: "b-own", Payload: browserTabPayload("http://localhost:1/", "agent-tab", "")}))
	require.NoError(t, svc.TabPayloads.Register(t.Context(), RegisterTabPayloadParams{UserID: "user-1", TabID: "b-bound", Payload: browserTabPayload("http://localhost:2/", "", "agent-tab")}))
	require.NoError(t, svc.TabPayloads.Register(t.Context(), RegisterTabPayloadParams{UserID: "user-1", TabID: "b-other", Payload: browserTabPayload("http://localhost:3/", "other-agent", "")}))

	assert.ElementsMatch(t, []string{"b-own", "b-bound"}, summaryIDs(listBrowserTabs(t, d, browserAgentCaller("agent-tab"))))
	for _, caller := range []channel.Caller{browserQuakeCaller(), browserRelayedCaller("")} {
		assert.Empty(t, listBrowserTabs(t, d, caller), "a caller with no tab owns and is bound to none")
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

func TestBrowserCallersWithNoTab(t *testing.T) {
	t.Parallel()
	svc, d, fake := setupBrowserService(t)
	registerStoredBrowserTab(t, svc, "b-user", "")
	registerStoredBrowserTab(t, svc, "b-agent", "agent-tab")
	for _, caller := range []channel.Caller{browserQuakeCaller(), browserRelayedCaller("")} {
		_, refusal := actTarget(t, d, caller, "")
		assert.Equal(t, int32(codes.NotFound), refusal.code, "no default session")
		for _, tabID := range []string{"b-user", "b-agent"} {
			for _, method := range []string{leapmuxv1connect.WorkerBrowserServiceInspectBrowserProcedure, leapmuxv1connect.WorkerBrowserServiceActOnBrowserProcedure} {
				w := callBrowser(t, d, caller, method, browserRequest(method, tabID))
				requireBrowserCode(t, w, codes.FailedPrecondition, errForeignBrowserTab)
			}
		}
	}
	assert.Empty(t, fake.registrations(), "no session registered for a caller with no tab")
}

func TestBrowserDisabledRefusesEveryMethod(t *testing.T) {
	t.Parallel()
	svc, d, fake := setupBrowserService(t)
	registerStoredBrowserTab(t, svc, "b-1", "")
	svc.BrowserEnabled = false
	for _, method := range registeredBrowserMethods(t, svc) {
		for _, tabID := range []string{"b-1", ""} {
			w := callBrowser(t, d, browserUserCaller(), method, browserRequest(method, tabID))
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

	viewer.frames <- &leapmuxv1.BrowserFrame{Seq: 1, PageId: "p1", Jpeg: []byte{0xff, 0xd8}}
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

	resize, err := proto.Marshal(&leapmuxv1.WatchBrowserRequest{TabId: "b-watch", View: &leapmuxv1.BrowserViewSize{Width: 1024, Height: 700, DevicePixelRatio: 2}, AckFrameSeq: 1})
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
	for _, tc := range []struct {
		err  error
		code codes.Code
	}{
		{&browser.ArgumentError{Message: "x"}, codes.InvalidArgument},
		{browser.ErrURLNotAllowed, codes.InvalidArgument},
		{&browser.NotFoundError{Message: "x"}, codes.NotFound},
		{browser.ErrStaleRef, codes.NotFound},
		{browser.ErrUnknownRef, codes.NotFound},
		{&browser.RefusedError{Message: "x"}, codes.FailedPrecondition},
		{&browser.LimitError{Message: "x"}, codes.FailedPrecondition},
		{&browser.UnavailableError{Reason: "x"}, codes.Unavailable},
		{&browser.RouteError{NetworkWorkerID: "worker-2", Cause: os.ErrDeadlineExceeded}, codes.Unavailable},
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

func setRawCdp(t *testing.T, d *testServiceDispatcher, tabID string, allowed bool) {
	t.Helper()
	w := callBrowser(t, d, browserUserCaller(), leapmuxv1connect.WorkerBrowserServiceSetBrowserRawCdpProcedure, &leapmuxv1.SetBrowserRawCdpRequest{TabId: tabID, Allowed: allowed})
	requireBrowserAllowed(t, w, "SetBrowserRawCdp")
}

func TestBrowserOpenCdpEndpointNeedsTheUsersAllowance(t *testing.T) {
	t.Parallel()
	svc, d, fake := setupBrowserService(t)
	registerStoredBrowserTab(t, svc, "b-cdp", "agent-tab")
	agent := browserAgentCaller("agent-tab")

	_, refusal := openCdpEndpoint(t, d, agent, "b-cdp")
	assert.Equal(t, int32(codes.FailedPrecondition), refusal.code, "refused until the user allows raw CDP: %s", refusal.message)
	assert.Contains(t, refusal.message, "not allowed raw CDP")

	setRawCdp(t, d, "b-cdp", true)
	require.True(t, fake.session("b-cdp").rawCDP())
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

	// Forbidding raw CDP reaches the session.
	setRawCdp(t, d, "b-cdp", false)
	assert.False(t, fake.session("b-cdp").rawCDP())
}

func TestBrowserSetRawCdpIsTheUsers(t *testing.T) {
	t.Parallel()
	svc, d, fake := setupBrowserService(t)
	registerStoredBrowserTab(t, svc, "b-cdp", "agent-tab")
	for _, caller := range []channel.Caller{browserAgentCaller("agent-tab"), browserQuakeCaller(), browserRelayedCaller("agent-tab")} {
		w := callBrowser(t, d, caller, leapmuxv1connect.WorkerBrowserServiceSetBrowserRawCdpProcedure, &leapmuxv1.SetBrowserRawCdpRequest{TabId: "b-cdp", Allowed: true})
		requireBrowserCode(t, w, codes.PermissionDenied, "")
	}
	assert.Nil(t, fake.session("b-cdp"), "no agent's call reached a session")

	// A user must state the tab.
	w := callBrowser(t, d, browserUserCaller(), leapmuxv1connect.WorkerBrowserServiceSetBrowserRawCdpProcedure, &leapmuxv1.SetBrowserRawCdpRequest{Allowed: true})
	requireBrowserCode(t, w, codes.InvalidArgument, "tab_id")
	w = callBrowser(t, d, browserUserCaller(), leapmuxv1connect.WorkerBrowserServiceSetBrowserRawCdpProcedure, &leapmuxv1.SetBrowserRawCdpRequest{TabId: "b-missing", Allowed: true})
	requireBrowserCode(t, w, codes.NotFound, "b-missing")
}

// Only the user shows or hides the browser window. An agent's window action
// is refused before the tab resolves, as a users-only method is, so it never
// waits for the user's admission under ASK and reaches no session. A user's
// runs while an agent controls, and leaves the controller as it is.
func TestBrowserWindowActionIsTheUsers(t *testing.T) {
	t.Parallel()
	svc, d, fake := setupBrowserService(t)
	registerStoredBrowserTab(t, svc, "b-window", "agent-tab")
	setBrowserPolicy(t, d, leapmuxv1.WorkerBrowserAgentPolicy_WORKER_BROWSER_AGENT_POLICY_ASK)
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
	assert.Empty(t, session.agentAdmissions(), "no admission for the user")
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
			UserID:       userid.MustNew("user-1"),
			TabID:        tabID,
			URL:          "http://localhost:5173/app",
			BoundAgentID: "bound-agent",
			WorkingDir:   row.WorkingDir,
			Restored:     restored,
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

// Discovery skips an unreadable row. Deleting a profile requires a complete
// usage check, because the unreadable row could use that profile.
func TestBrowserUnreadableRowBlocksProfileDeletion(t *testing.T) {
	t.Parallel()
	svc, d, fake := setupBrowserService(t)
	registerStoredBrowserTab(t, svc, "b-good", "agent-tab")
	_, err := svc.DB.ExecContext(t.Context(),
		"INSERT INTO worker_tab_payloads (user_id, tab_id, tab_type, payload, working_dir) VALUES ('user-1', 'b-broken', ?, X'FF', '')",
		int64(leapmuxv1.TabType_TAB_TYPE_BROWSER))
	require.NoError(t, err)
	// The broken row is the newer one, so a scan meets it first.
	setCreatedAt(t, svc, "b-good", "2026-12-01T10:00:00.000Z")
	setCreatedAt(t, svc, "b-broken", "2026-12-02T10:00:00.000Z")

	w := callBrowser(t, d, browserUserCaller(), leapmuxv1connect.WorkerBrowserServiceInspectBrowserProcedure, browserRequest(leapmuxv1connect.WorkerBrowserServiceInspectBrowserProcedure, "b-broken"))
	requireBrowserCode(t, w, codes.Internal, "unmarshal tab payload")

	got, refusal := actTarget(t, d, browserAgentCaller("agent-tab"), "")
	require.Zero(t, refusal.code, refusal.message)
	assert.Equal(t, "b-good", got, "the default tab skips the unreadable row")
	assert.Equal(t, []string{"b-good"}, summaryIDs(listBrowserTabs(t, d, browserUserCaller())))
	fake.setProfiles("work")
	w = callBrowser(t, d, browserUserCaller(), leapmuxv1connect.WorkerBrowserServiceDeleteBrowserProfileProcedure,
		&leapmuxv1.DeleteBrowserProfileRequest{Profile: "work"})
	requireBrowserCode(t, w, codes.Internal, "check profile usage in browser tab b-broken")
	assert.Equal(t, []string{"work"}, listBrowserProfiles(t, d, browserUserCaller()))
	for _, key := range fake.registrations() {
		assert.Equal(t, "b-good", key.TabID, "no session registers for the unreadable row")
	}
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

	requireBrowserAllowed(t, bind("b-bind", "agent-x"), "the same binding again")
	requireBrowserAllowed(t, bind("b-bind", "agent-y"), "another binding")
	eventuallyTrue(t, "the events of two bindings", func() bool { return len(events.forTab("b-bind")) >= 2 })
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

// streamedFrameSeqs lists the sequence numbers of the frames that a watch
// sent, in their order.
func streamedFrameSeqs(t *testing.T, w *testResponseWriter) []uint64 {
	t.Helper()
	var seqs []uint64
	for _, m := range w.streamsSnapshot() {
		var event leapmuxv1.BrowserEvent
		if m.GetPayload() != nil && proto.Unmarshal(m.GetPayload(), &event) == nil && event.GetFrame() != nil {
			seqs = append(seqs, event.GetFrame().GetSeq())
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

func (w refusingInitialBrowserStateWriter) SendStream(message *leapmuxv1.InnerStreamMessage) error {
	if err := w.testResponseWriter.SendStream(message); err != nil {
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

	viewer.frames <- &leapmuxv1.BrowserFrame{Seq: 1, PageId: "p1", Jpeg: make([]byte, 2048)}
	viewer.frames <- &leapmuxv1.BrowserFrame{Seq: 2, PageId: "p1", Jpeg: []byte{0xff, 0xd8}}
	eventuallyTrue(t, "the frame that fits", func() bool { return len(streamedFrameSeqs(t, w)) > 0 })
	assert.Equal(t, []uint64{2}, streamedFrameSeqs(t, w), "only the frame that fits is sent")
	_, acks, _ := viewer.snapshot()
	assert.Equal(t, []uint64{1}, acks, "the stream acknowledges the dropped frame itself")

	w.deliverStreamRequest(nil, true)
	awaitWatchEnd(t, done)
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
	viewer.frames <- &leapmuxv1.BrowserFrame{Seq: 1, Jpeg: []byte{0xff, 0xd8}}
	viewer.frames <- &leapmuxv1.BrowserFrame{Seq: 2, Jpeg: make([]byte, 2048)}
	viewer.frames <- &leapmuxv1.BrowserFrame{Seq: 3, Jpeg: []byte{0xff, 0xd8}}
	eventuallyTrue(t, "the frame following the discard", func() bool { return len(streamedFrameSeqs(t, w)) == 2 })
	assert.Equal(t, []uint64{1, 3}, streamedFrameSeqs(t, w))
	_, acks, _ := viewer.snapshot()
	require.Empty(t, acks, "the discard must not acknowledge the earlier delivery")

	ack, err := proto.Marshal(&leapmuxv1.WatchBrowserRequest{AckFrameSeq: 1})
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
			TabId: "b-ack", AckFrameSeq: seq,
			View: &leapmuxv1.BrowserViewSize{Width: width, Height: 480, DevicePixelRatio: 1},
		})
		require.NoError(t, err)
		w.deliverStreamRequest(raw, false)
		eventuallyTrue(t, "the client frame's resize", func() bool {
			view, _, _ := viewer.snapshot()
			return view.Width == int(width)
		})
	}

	viewer.frames <- &leapmuxv1.BrowserFrame{Seq: 5, PageId: "p1", Jpeg: []byte{0xff, 0xd8}}
	eventuallyTrue(t, "the delivered frame", func() bool { return len(streamedFrameSeqs(t, w)) == 1 })
	deliver(99, 641)
	deliver(5, 642)
	deliver(4, 643)
	// A second valid frame synchronizes with the previous acknowledgement.
	viewer.frames <- &leapmuxv1.BrowserFrame{Seq: 6, PageId: "p1", Jpeg: []byte{0xff, 0xd8}}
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
			done := make(chan struct{})
			w := newTestWriter()
			go func() {
				defer close(done)
				if closeKind == "reconciliation" {
					svc.CloseTabForReconcile(leapmuxv1.TabType_TAB_TYPE_BROWSER, "user-1", tabID)
					return
				}
				dispatchBrowserCaller(d, browserUserCaller(), leapmuxv1connect.WorkerTabServiceCloseTabProcedure, closeBrowserRequest(tabID, leapmuxv1.TabType_TAB_TYPE_BROWSER), w)
			}()
			waitForBrowserTabLockReferences(t, svc, tabID, 2)
			_, err := svc.TabPayloads.Get(t.Context(), "user-1", tabID)
			assert.NoError(t, err, "the row remains readable while another call holds the lock")
			unlock()
			<-done
			assert.Empty(t, w.errors)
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

func TestBrowserArchivePrecedesAvailabilityAndPolicyOnTheDefaultTab(t *testing.T) {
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
		for _, policy := range []leapmuxv1.WorkerBrowserAgentPolicy{
			leapmuxv1.WorkerBrowserAgentPolicy_WORKER_BROWSER_AGENT_POLICY_OFF,
			leapmuxv1.WorkerBrowserAgentPolicy_WORKER_BROWSER_AGENT_POLICY_ON,
		} {
			require.NoError(t, svc.browserPolicy.Set(policy))
			for _, tabID := range []string{"", "b-archived"} {
				_, refusal := actTarget(t, d, agent, tabID)
				assert.Equal(t, int32(codes.FailedPrecondition), refusal.code)
				assert.Contains(t, refusal.message, "archived workspace", "tab %q, enabled %t, policy %s", tabID, enabled, policy)
			}
		}
	}
	assert.Empty(t, fake.registrations())
	svc.BrowserEnabled = false
	_, refusal := actTarget(t, d, browserAgentCaller("no-tab"), "")
	assert.Equal(t, msgBrowsersDisabled, refusal.message)
}

func TestBrowserUploadDoesNotStageAfterCloseDuringAdmission(t *testing.T) {
	t.Parallel()
	svc, d, fake := setupBrowserService(t)
	svc.DataDir = t.TempDir()
	wd := seedUploadingAgent(t, svc, "agent-tab")
	file := writeUploadFile(t, filepath.Join(wd, "sample.txt"), "sample")
	const tabID = "b-upload-closing"
	registerStoredBrowserTab(t, svc, tabID, "agent-tab")
	session := openBrowserSession(t, d, fake, tabID)
	require.NoError(t, svc.browserPolicy.Set(leapmuxv1.WorkerBrowserAgentPolicy_WORKER_BROWSER_AGENT_POLICY_ASK))
	admitting := make(chan struct{})
	continueAdmission := make(chan struct{})
	session.mu.Lock()
	session.onAdmit = func() {
		close(admitting)
		<-continueAdmission
	}
	session.mu.Unlock()
	done := make(chan *testResponseWriter, 1)
	go func() { done <- actUpload(t, d, "agent-tab", tabID, file) }()
	<-admitting
	w := newTestWriter()
	dispatchBrowserCaller(d, browserUserCaller(), leapmuxv1connect.WorkerTabServiceCloseTabProcedure, closeBrowserRequest(tabID, leapmuxv1.TabType_TAB_TYPE_BROWSER), w)
	close(continueAdmission)

	requireNoRejection(t, w)
	upload := <-done
	assert.Equal(t, int32(codes.NotFound), browserAnswerError(upload).code)
	dir, err := browser.TabDir(svc.DataDir, browser.TabDirUploads, tabID)
	require.NoError(t, err)
	assert.NoDirExists(t, dir)
	assert.Empty(t, session.actions())
}

func TestBrowserOPENRefusalRecordsAnAgentAction(t *testing.T) {
	t.Parallel()
	svc, d, fake := setupBrowserService(t)
	const tabID = "b-admission-log"
	registerStoredBrowserTab(t, svc, tabID, "agent-tab")
	session := openBrowserSession(t, d, fake, tabID)
	require.NoError(t, svc.browserPolicy.Set(leapmuxv1.WorkerBrowserAgentPolicy_WORKER_BROWSER_AGENT_POLICY_ASK))
	for _, message := range []string{"the user denied this action", "the approval timed out"} {
		session.setAdmitErr(&browser.RefusedError{Message: message})
		_, refusal := actTarget(t, d, browserAgentCaller("agent-tab"), tabID)
		assert.Equal(t, int32(codes.FailedPrecondition), refusal.code)
		assert.Equal(t, message, refusal.message)
	}
	_, refusal := actTarget(t, d, browserAgentCaller("unbound-agent"), tabID)
	assert.Contains(t, refusal.message, errForeignBrowserTab)
	result, err := session.Activity(&leapmuxv1.BrowserActivityQuery{})
	require.NoError(t, err)
	require.Len(t, result.GetEntries(), 2)
	assert.Equal(t, "the user denied this action", result.GetEntries()[0].GetResult())
	assert.Equal(t, "the approval timed out", result.GetEntries()[1].GetResult())
	for _, entry := range result.GetEntries() {
		assert.Equal(t, "agent-tab", entry.GetAgentId())
	}
	assert.Empty(t, session.actions())
}

func TestBrowserTargetlessListWithholdsPageDataUntilAdmission(t *testing.T) {
	t.Parallel()
	svc, d, fake := setupBrowserService(t)
	const tabID = "b-discovery-only"
	registerStoredBrowserTab(t, svc, tabID, "agent-tab")
	session := openBrowserSession(t, d, fake, tabID)
	require.NoError(t, svc.browserPolicy.Set(leapmuxv1.WorkerBrowserAgentPolicy_WORKER_BROWSER_AGENT_POLICY_ASK))
	tabs := listBrowserTabs(t, d, browserAgentCaller("agent-tab"))
	require.Len(t, tabs, 1)
	assert.Equal(t, tabID, tabs[0].GetTabId())
	assert.Equal(t, "agent-tab", tabs[0].GetOwnerTabId())
	assert.Empty(t, tabs[0].GetUrl())
	assert.Empty(t, tabs[0].GetTitle())
	assert.Empty(t, tabs[0].GetPages())
	assert.Empty(t, tabs[0].GetActivePageId())
	assert.Empty(t, session.agentAdmissions(), "discovery asks for no admission")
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
	require.ErrorContains(t, copyUpload(root, checked, target), "changed while it was uploaded")
	assert.NoFileExists(t, target)
}

func TestBrowserPageListTargetsTheDefaultAndWaitsForOPENApproval(t *testing.T) {
	t.Parallel()
	svc, d, fake := setupBrowserService(t)
	registerStoredBrowserTab(t, svc, "b-older", "agent-tab")
	registerStoredBrowserTab(t, svc, "b-newer", "agent-tab")
	registerStoredBrowserTab(t, svc, "b-foreign", "other-agent")
	setCreatedAt(t, svc, "b-older", "2026-12-02T10:00:00.000Z")
	setCreatedAt(t, svc, "b-newer", "2026-12-02T10:00:00.000Z")
	setCreatedAt(t, svc, "b-foreign", "2026-12-03T10:00:00.000Z")
	older := openBrowserSession(t, d, fake, "b-older")
	newer := openBrowserSession(t, d, fake, "b-newer")
	require.NoError(t, svc.browserPolicy.Set(leapmuxv1.WorkerBrowserAgentPolicy_WORKER_BROWSER_AGENT_POLICY_ASK))
	caller := browserAgentCaller("agent-tab")
	method := leapmuxv1connect.WorkerBrowserServiceListBrowserTabsProcedure

	discovered := listBrowserTabs(t, d, caller)
	assert.Equal(t, []string{"b-newer", "b-older"}, summaryIDs(discovered))
	for _, summary := range discovered {
		assert.Empty(t, summary.GetPages())
		assert.Empty(t, summary.GetTitle())
		assert.Empty(t, summary.GetUrl())
	}

	newer.setAdmitErr(&browser.RefusedError{Message: "the user denied this action"})
	req := &leapmuxv1.ListBrowserTabsRequest{TabId: proto.String(""), ApprovalTimeoutMs: 90000}
	w := callBrowser(t, d, caller, method, req)
	requireBrowserCode(t, w, codes.FailedPrecondition, "the user denied")
	assert.Empty(t, w.responsesSnapshot())
	assert.Equal(t, []fakeAdmission{{agentTabID: "agent-tab", summary: "page list", approvalTimeoutMs: 90000}}, newer.agentAdmissions())
	assert.Empty(t, older.agentAdmissions())

	newer.setAdmitErr(nil)
	w = callBrowser(t, d, caller, method, req)
	var resp leapmuxv1.ListBrowserTabsResponse
	requireBrowserAllowed(t, w, "the user allowed the page list")
	require.Len(t, w.responsesSnapshot(), 1)
	require.NoError(t, proto.Unmarshal(w.responsesSnapshot()[0].GetPayload(), &resp))
	require.Equal(t, []string{"b-newer"}, summaryIDs(resp.GetTabs()))
	assert.Equal(t, "p1", resp.GetTabs()[0].GetActivePageId())
	assert.Equal(t, "Fake page", resp.GetTabs()[0].GetTitle())

	discovered = listBrowserTabs(t, d, caller)
	require.Len(t, discovered, 2)
	assert.Equal(t, "Fake page", discovered[0].GetTitle())
	assert.Empty(t, discovered[1].GetPages())
	w = callBrowser(t, d, caller, method, &leapmuxv1.ListBrowserTabsRequest{TabId: proto.String("b-foreign")})
	requireBrowserCode(t, w, codes.FailedPrecondition, errForeignBrowserTab)
}

func TestBrowserActSeparatesMissingDefaultFromAnExplicitTarget(t *testing.T) {
	t.Parallel()
	_, d, _ := setupBrowserService(t)
	caller := browserAgentCaller("agent-tab")
	method := leapmuxv1connect.WorkerBrowserServiceActOnBrowserProcedure
	req := &leapmuxv1.ActOnBrowserRequest{
		Target:               &leapmuxv1.BrowserTarget{},
		Action:               &leapmuxv1.ActOnBrowserRequest_NavigateUrl{NavigateUrl: "about:blank"},
		ReportMissingDefault: true,
	}
	w := callBrowser(t, d, caller, method, req)
	require.Zero(t, browserAnswerError(w).code)
	var resp leapmuxv1.ActOnBrowserResponse
	require.Len(t, w.responsesSnapshot(), 1)
	require.NoError(t, proto.Unmarshal(w.responsesSnapshot()[0].GetPayload(), &resp))
	assert.True(t, resp.GetMissingDefault())
	assert.Nil(t, resp.GetTarget())

	for _, target := range []*leapmuxv1.BrowserTarget{{TabId: "b-missing"}, {PageId: "p9"}} {
		req.Target = target
		w := callBrowser(t, d, caller, method, req)
		requireBrowserCode(t, w, codes.NotFound, "")
	}
	req.Target = &leapmuxv1.BrowserTarget{}
	req.ExpectUrlPrefix = "http://localhost:5173/current"
	w = callBrowser(t, d, caller, method, req)
	requireBrowserCode(t, w, codes.NotFound, "")
}

func TestBrowserBindRefusesWhenItsPayloadUpdateAffectsNoRow(t *testing.T) {
	t.Parallel()
	svc, d, fake := setupBrowserService(t)
	const tabID = "b-bind-no-update"
	registerStoredBrowserTab(t, svc, tabID, "")
	session := openBrowserSession(t, d, fake, tabID)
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
	assert.Empty(t, session.boundAgent())
	assert.Empty(t, storedBrowserPayload(t, svc, tabID).GetBoundAgentId())
}
