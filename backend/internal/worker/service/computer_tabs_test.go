package service

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/emptypb"

	computeripcv1 "github.com/leapmux/leapmux/generated/proto/leapmux/computer_ipc/v1"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/computeraction"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/channel"
	"github.com/leapmux/leapmux/internal/worker/computer"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/leapmux/leapmux/internal/worker/mediarecord"
)

const (
	registerPayloadMethod = leapmuxv1connect.WorkerPrivateServiceRegisterTabPayloadProcedure
	inspectComputer       = leapmuxv1connect.WorkerComputerServiceInspectComputerProcedure
	setComputerControl    = leapmuxv1connect.WorkerComputerServiceSetComputerControlProcedure
	actOnComputer         = leapmuxv1connect.WorkerComputerServiceActOnComputerProcedure
	bindComputer          = leapmuxv1connect.WorkerComputerServiceBindComputerTabProcedure
	listComputers         = leapmuxv1connect.WorkerComputerServiceListComputerSessionsProcedure
	waitForComputer       = leapmuxv1connect.WorkerComputerServiceWaitForComputerProcedure

	physicalMode = leapmuxv1.ComputerSessionMode_COMPUTER_SESSION_MODE_PHYSICAL
	virtualMode  = leapmuxv1.ComputerSessionMode_COMPUTER_SESSION_MODE_VIRTUAL

	nobodyController = leapmuxv1.ComputerController_COMPUTER_CONTROLLER_NOBODY
	localController  = leapmuxv1.ComputerController_COMPUTER_CONTROLLER_LOCAL
	viewerController = leapmuxv1.ComputerController_COMPUTER_CONTROLLER_VIEWER
	agentController  = leapmuxv1.ComputerController_COMPUTER_CONTROLLER_AGENT
)

func registerComputerRequest(tabID string, payload *leapmuxv1.ComputerTabPayload) *leapmuxv1.RegisterTabPayloadRequest {
	return &leapmuxv1.RegisterTabPayloadRequest{
		Creation: creationIntent(tabID),
		Payload:  &leapmuxv1.TabPayload{Kind: &leapmuxv1.TabPayload_Computer{Computer: payload}},
	}
}

func callComputer(td *testServiceDispatcher, caller channel.Caller, method string, req proto.Message) *testResponseWriter {
	w := newTestWriter()
	dispatchWithCaller(td, caller, method, req, w)
	return w
}

// startComputerCall runs a call in the background.
func startComputerCall(td *testServiceDispatcher, caller channel.Caller, method string, req proto.Message) <-chan *testResponseWriter {
	done := make(chan *testResponseWriter, 1)
	go func() { done <- callComputer(td, caller, method, req) }()
	return done
}

func requireComputerRefusal(t *testing.T, w *testResponseWriter, code codes.Code, reason leapmuxv1.RpcErrorReason) testError {
	t.Helper()
	refusal := requireRejection(t, w, code)
	assert.Equal(t, reason, refusal.reason, refusal.message)
	return refusal
}

func decodeComputerResponse[M proto.Message](t *testing.T, w *testResponseWriter, into M) M {
	t.Helper()
	require.Empty(t, w.rejections())
	require.NoError(t, proto.Unmarshal(lastResponsePayload(t, w), into))
	return into
}

func storedComputerPayload(t *testing.T, svc *Service, tabID string) *leapmuxv1.ComputerTabPayload {
	t.Helper()
	payload, err := svc.TabPayloads.Get(t.Context(), "user-1", tabID)
	require.NoError(t, err)
	require.NotNil(t, payload.GetComputer())
	return payload.GetComputer()
}

func registerComputerTabInMode(t *testing.T, svc *Service, tabID string, mode leapmuxv1.ComputerSessionMode, boundAgentID string) {
	t.Helper()
	require.NoError(t, svc.TabPayloads.Register(t.Context(), RegisterTabPayloadParams{
		UserID: "user-1", TabID: tabID,
		Payload: &leapmuxv1.TabPayload{Kind: &leapmuxv1.TabPayload_Computer{Computer: &leapmuxv1.ComputerTabPayload{
			WorkerId: svc.WorkerID, Mode: mode, DisplayId: "fake-1", BoundAgentId: boundAgentID,
		}}},
	}))
}

// setupTwoDesktops gives a Worker whose companion also offers a virtual desktop, so two
// tabs can have a session at the same time.
func setupTwoDesktops(t *testing.T) (*Service, *testServiceDispatcher, *fakeServiceCompanion) {
	t.Helper()
	svc, td, _ := setupTestService(t)
	fake := installTestComputerManagerWith(t, svc, true, &leapmuxv1.ComputerAvailability{
		CompanionInstalled: true, CompanionConnected: true, ScreenRecordingGranted: true, AccessibilityGranted: true,
		HwEncoders:           []string{"test-h264"},
		VirtualModeAvailable: true, VirtualBackend: "fake",
	})
	return svc, td, fake
}

func ensureComputer(t *testing.T, svc *Service, tabID string, mode leapmuxv1.ComputerSessionMode, boundAgentID string) *leapmuxv1.ComputerState {
	t.Helper()
	state, err := svc.Computer.OpenSession(t.Context(), computer.SessionOptions{TabID: tabID, Mode: mode, DisplayID: "fake-1", BoundAgentID: boundAgentID})
	require.NoError(t, err)
	return state
}

func giveComputerControl(t *testing.T, svc *Service, tabID string, controller leapmuxv1.ComputerController, viewerID string, private bool) {
	t.Helper()
	_, err := svc.Computer.SetControl(t.Context(), "user-1", &leapmuxv1.SetComputerControlRequest{
		TabId: tabID, SessionGeneration: svc.Computer.SessionState(tabID).GetSessionGeneration(),
		Controller: controller, ViewerId: viewerID, PrivateEntry: private,
	})
	require.NoError(t, err)
}

func watchComputerAs(t *testing.T, svc *Service, tabID, viewerID string) {
	t.Helper()
	watcher, err := svc.Computer.Watch(t.Context(), &leapmuxv1.WatchComputerRequest{TabId: tabID, ViewerId: viewerID}, true)
	require.NoError(t, err)
	t.Cleanup(watcher.Close)
}

// The user reads in the audit log which agent looked at the desktop, also when the tab
// is bound to another one.
func TestAuditLogTellsWhichCallerOpenedAndClosedTheSession(t *testing.T) {
	t.Parallel()
	const viewer, agent = leapmuxv1.ComputerAuditActorKind_COMPUTER_AUDIT_ACTOR_KIND_VIEWER, leapmuxv1.ComputerAuditActorKind_COMPUTER_AUDIT_ACTOR_KIND_AGENT
	for name, tc := range map[string]struct {
		opener, closer         channel.Caller
		openerKind, closerKind leapmuxv1.ComputerAuditActorKind
		openerID, closerID     string
	}{
		"an agent that is not bound opens it, and the user closes it": {computerAgentCaller("agent-2"), computerDirectCaller(), agent, viewer, "agent-2", "user-1"},
		"the user opens it, and an agent closes it":                   {computerDirectCaller(), computerAgentCaller("agent-2"), viewer, agent, "user-1", "agent-2"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			svc, td, _ := setupComputerServiceTest(t, true)
			seedOwnedComputerAgent(t, svc, "user-1", "agent-1", false, false)
			registerTestComputerTab(t, svc, "comp-audit", "agent-1")
			decodeComputerResponse(t, callComputer(td, tc.opener, inspectComputer, computerQuery("comp-audit", "windows")), &leapmuxv1.InspectComputerResponse{})
			outcome := startCloseAs(t, td, t.Context(), tc.closer, &leapmuxv1.CloseTabRequest{
				Tab: &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_COMPUTER, TabId: "comp-audit"},
			}).wait(t, svc)
			require.Equal(t, teardownConfirmed, outcome.GetTeardownState(), outcome.GetFailureDetail())

			entries, err := svc.Computer.ListAuditLog(t.Context(), 20, 0, nil)
			require.NoError(t, err)
			actors := make(map[leapmuxv1.ComputerAuditEventKind]string)
			for _, entry := range entries {
				actors[entry.GetEventKind()] = entry.GetActorKind().String() + " " + entry.GetActorId()
			}
			assert.Equal(t, tc.openerKind.String()+" "+tc.openerID, actors[leapmuxv1.ComputerAuditEventKind_COMPUTER_AUDIT_EVENT_KIND_SESSION_OPEN])
			assert.Equal(t, tc.closerKind.String()+" "+tc.closerID, actors[leapmuxv1.ComputerAuditEventKind_COMPUTER_AUDIT_EVENT_KIND_SESSION_CLOSE])
		})
	}
}

// A call of the desktop and a publication that captures it use the same managers, so one
// failure must give one status in both answers.
func TestComputerErrorHasOneStatusInACallAndInAPublication(t *testing.T) {
	t.Parallel()
	const unspecified, unavailable = leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_UNSPECIFIED, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_COMPUTER_UNAVAILABLE
	for name, tc := range map[string]struct {
		err     error
		code    codes.Code
		reason  leapmuxv1.RpcErrorReason
		message string
	}{
		"a refusal of the manager": {
			&computer.DomainError{Code: codes.FailedPrecondition, Reason: leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_COMPUTER_LEASE_HELD, Message: "held"},
			codes.FailedPrecondition, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_COMPUTER_LEASE_HELD, "held",
		},
		"an argument of the recorder":       {&mediarecord.ArgumentError{Message: "bad"}, codes.InvalidArgument, unspecified, "bad"},
		"an absent recording":               {&mediarecord.NotFoundError{Message: "none"}, codes.NotFound, unspecified, "none"},
		"a recorder that cannot answer":     {&mediarecord.UnavailableError{Message: "gone"}, codes.Unavailable, unavailable, "gone"},
		"a recording in the wrong state":    {&mediarecord.FailedPreconditionError{Message: "no video"}, codes.FailedPrecondition, unspecified, "no video"},
		"a wrapped error":                   {fmt.Errorf("read: %w", &mediarecord.NotFoundError{Message: "none"}), codes.NotFound, unspecified, "read: none"},
		"a status that another layer chose": {errComputerArchived, codes.FailedPrecondition, unspecified, "this computer tab belongs to an archived workspace"},
		"the end of the request":            {fmt.Errorf("read: %w", context.Canceled), codes.Canceled, unspecified, "computer request cancelled"},
		"the end of the time":               {context.DeadlineExceeded, codes.DeadlineExceeded, unspecified, "computer request timed out"},
		"a defect":                          {errors.New("secret path"), codes.Internal, unspecified, "computer request failed"},
	} {
		called, published := newTestWriter(), newTestWriter()
		sendComputerError(called, tc.err)
		sendArtifactError(published, computerRPCError(tc.err))
		refusal := requireComputerRefusal(t, called, tc.code, tc.reason)
		assert.Equal(t, tc.message, refusal.message, name)
		assert.Equal(t, leapmuxv1.RpcErrorDomain_RPC_ERROR_DOMAIN_COMPUTER, refusal.domain, name)
		assert.Equal(t, called.rejections(), published.rejections(), name)
	}
}

func TestComputerTabRefusesAModeThatTheProtocolDoesNotDefine(t *testing.T) {
	t.Parallel()
	svc, td, _ := setupComputerServiceTest(t, true)
	w := callComputer(td, computerDirectCaller(), registerPayloadMethod, registerComputerRequest("comp-mode", &leapmuxv1.ComputerTabPayload{Mode: 99}))
	requireComputerRefusal(t, w, codes.InvalidArgument, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_UNSPECIFIED)
	_, err := svc.TabPayloads.Get(t.Context(), "user-1", "comp-mode")
	assert.ErrorIs(t, err, ErrTabPayloadNotFound)
}

// Private Entry belongs to one session. A second session on the physical desktop would
// show that desktop to an agent, so no mode may open one.
func TestComputerTabInAnotherModeNeverOpensTheDesktopOfPrivateEntry(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		mode   leapmuxv1.ComputerSessionMode
		code   codes.Code
		reason leapmuxv1.RpcErrorReason
	}{
		"a virtual desktop that this host does not have": {virtualMode, codes.FailedPrecondition, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_COMPUTER_UNAVAILABLE},
		"an unknown mode": {99, codes.InvalidArgument, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_UNSPECIFIED},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			svc, td, fake := setupComputerServiceTest(t, true)
			registerComputerTabInMode(t, svc, "comp-physical", physicalMode, "")
			ensureComputer(t, svc, "comp-physical", physicalMode, "")
			watchComputerAs(t, svc, "comp-physical", "owner")
			giveComputerControl(t, svc, "comp-physical", viewerController, "owner", true)
			starts := fake.startCount()

			registerComputerTabInMode(t, svc, "comp-other", tc.mode, "")
			w := callComputer(td, computerAgentCaller("agent-1"), inspectComputer, computerQuery("comp-other", "screenshot"))
			requireComputerRefusal(t, w, tc.code, tc.reason)
			assert.Nil(t, svc.Computer.SessionState("comp-other"))
			assert.Equal(t, starts, fake.startCount(), "the companion must not start a second session")
			assert.Empty(t, fake.inspectRequests())
		})
	}
}

func TestComputerTabInTheVirtualModeNeedsAVirtualDesktop(t *testing.T) {
	t.Parallel()
	request := registerComputerRequest("comp-virtual", &leapmuxv1.ComputerTabPayload{Mode: virtualMode})
	t.Run("refused without one", func(t *testing.T) {
		t.Parallel()
		svc, td, _ := setupComputerServiceTest(t, true)
		w := callComputer(td, computerDirectCaller(), registerPayloadMethod, request)
		requireComputerRefusal(t, w, codes.FailedPrecondition, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_COMPUTER_UNAVAILABLE)
		_, err := svc.TabPayloads.Get(t.Context(), "user-1", "comp-virtual")
		assert.ErrorIs(t, err, ErrTabPayloadNotFound)
	})
	t.Run("open with one", func(t *testing.T) {
		t.Parallel()
		svc, td, _ := setupTwoDesktops(t)
		require.Empty(t, callComputer(td, computerDirectCaller(), registerPayloadMethod, request).rejections())
		require.Empty(t, callComputer(td, computerDirectCaller(), inspectComputer, computerQuery("comp-virtual", "windows")).rejections())
		assert.Equal(t, virtualMode, svc.Computer.SessionState("comp-virtual").GetMode())
	})
}

func TestComputerTabStampsItsOwnerAndItsWorker(t *testing.T) {
	t.Parallel()
	terminal := computerAgentCaller("term-1")
	terminal.SourceTabType = leapmuxv1.TabType_TAB_TYPE_TERMINAL
	relayed := computerAgentCaller("sibling-agent")
	relayed.RelayWorkerID = "worker-2"
	for name, tc := range map[string]struct {
		caller       channel.Caller
		owner, bound string
	}{
		"the user":                   {computerDirectCaller(), "", ""},
		"an agent":                   {computerAgentCaller("agent-1"), "agent-1", "agent-1"},
		"a terminal":                 {terminal, "term-1", ""},
		"an agent of another Worker": {relayed, "sibling-agent", ""},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			svc, td, _ := setupComputerServiceTest(t, true)
			seedOwnedComputerAgent(t, svc, "user-1", "agent-1", false, false)
			w := callComputer(td, tc.caller, registerPayloadMethod, registerComputerRequest("comp-owner", &leapmuxv1.ComputerTabPayload{WorkerId: "forged-worker"}))
			require.Empty(t, w.rejections())
			stored := storedComputerPayload(t, svc, "comp-owner")
			assert.Equal(t, tc.owner, stored.GetOwnerTabId())
			assert.Equal(t, tc.bound, stored.GetBoundAgentId())
			assert.Equal(t, svc.WorkerID, stored.GetWorkerId())
			assert.Equal(t, physicalMode, stored.GetMode())
		})
	}

	t.Run("a stated owner", func(t *testing.T) {
		t.Parallel()
		_, td, _ := setupComputerServiceTest(t, true)
		w := callComputer(td, computerDirectCaller(), registerPayloadMethod, registerComputerRequest("comp-forged", &leapmuxv1.ComputerTabPayload{OwnerTabId: "forged-owner"}))
		requireComputerRefusal(t, w, codes.InvalidArgument, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_UNSPECIFIED)
	})
	t.Run("a call without a tab that is not the user", func(t *testing.T) {
		t.Parallel()
		_, td, _ := setupComputerServiceTest(t, true)
		w := callComputer(td, computerAgentCaller(""), registerPayloadMethod, registerComputerRequest("comp-anonymous", &leapmuxv1.ComputerTabPayload{}))
		requireComputerRefusal(t, w, codes.FailedPrecondition, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_UNSPECIFIED)
	})
}

// Nobody sits in front of a virtual desktop, so its agent needs no click of a user.
func TestAnAgentWorksOnItsVirtualDesktopAtOnce(t *testing.T) {
	t.Parallel()
	const tabID, physicalTabID = "comp-virtual", "comp-physical"
	svc, td, _ := setupTwoDesktops(t)
	owner, other := computerAgentCaller("agent-1"), computerAgentCaller("agent-2")
	seedOwnedComputerAgent(t, svc, "user-1", "agent-1", false, false)
	seedOwnedComputerAgent(t, svc, "user-1", "agent-2", false, false)
	registerComputerTabInMode(t, svc, tabID, virtualMode, "agent-1")
	registerComputerTabInMode(t, svc, physicalTabID, physicalMode, "agent-1")
	controller := func(tabID string) leapmuxv1.ComputerController {
		listed := decodeComputerResponse(t, callComputer(td, owner, listComputers, &leapmuxv1.ListComputerSessionsRequest{TabId: &tabID}), &leapmuxv1.ListComputerSessionsResponse{})
		require.Len(t, listed.GetSessions(), 1)
		return listed.GetSessions()[0].GetController()
	}
	waits := func(caller channel.Caller, tabID string) bool {
		return !decodeComputerResponse(t, callComputer(td, caller, waitForComputer, &leapmuxv1.WaitForComputerRequest{
			TabId: tabID, TimeoutMs: 50, Condition: &leapmuxv1.WaitForComputerRequest_AgentControl{AgentControl: &emptypb.Empty{}},
		}), &leapmuxv1.WaitForComputerResponse{}).GetMatched()
	}
	click := func(caller channel.Caller, tabID string) *testResponseWriter {
		return callComputer(td, caller, actOnComputer, &leapmuxv1.ActOnComputerRequest{
			TabId: tabID, SessionGeneration: svc.Computer.SessionState(tabID).GetSessionGeneration(), Actions: []*leapmuxv1.ComputerAction{computerClick(1, 1)},
		})
	}
	requireRefused := func(answer *testResponseWriter) {
		t.Helper()
		requireComputerRefusal(t, answer, codes.FailedPrecondition, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_COMPUTER_LEASE_HELD)
	}
	// closeRefusal returns why the close of the tab needs force.
	closeRefusal := func(caller channel.Caller) string {
		return decodeComputerResponse(t, callComputer(td, caller, leapmuxv1connect.WorkerComputerServiceCheckComputerCloseProcedure,
			&leapmuxv1.CheckComputerCloseRequest{TabIds: []string{tabID}}), &leapmuxv1.CheckComputerCloseResponse{}).GetRefusalReason()
	}

	assert.Equal(t, nobodyController, controller(tabID), "before the session starts")
	assert.Equal(t, localController, controller(physicalTabID))
	assert.False(t, waits(owner, tabID), "the agent can act at once")
	assert.True(t, waits(other, tabID))
	assert.True(t, waits(owner, physicalTabID))
	requireRefused(click(owner, physicalTabID))
	assert.Equal(t, localController, controller(physicalTabID))
	for _, caller := range []channel.Caller{owner, other, computerDirectCaller()} {
		assert.Empty(t, closeRefusal(caller), "nobody has control")
	}

	decodeComputerResponse(t, click(owner, tabID), &leapmuxv1.ActOnComputerResponse{})
	assert.Equal(t, agentController, controller(tabID))
	assert.Empty(t, closeRefusal(owner))
	assert.Equal(t, "Another agent controls this Computer tab. Tab: "+tabID, closeRefusal(other))

	handedOff := callComputer(td, owner, leapmuxv1connect.WorkerComputerServiceHandOffComputerProcedure, &leapmuxv1.HandOffComputerRequest{
		TabId: tabID, SessionGeneration: svc.Computer.SessionState(tabID).GetSessionGeneration(), Reason: "Sign in",
	})
	assert.Equal(t, nobodyController, decodeComputerResponse(t, handedOff, &leapmuxv1.ComputerState{}).GetController())
	assert.True(t, waits(owner, tabID), "the request of the agent waits for the user")
	requireRefused(click(owner, tabID))
	giveComputerControl(t, svc, tabID, agentController, "", false)
	assert.False(t, waits(owner, tabID))
	decodeComputerResponse(t, click(owner, tabID), &leapmuxv1.ActOnComputerResponse{})

	closeTab := &leapmuxv1.CloseTabRequest{Tab: &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_COMPUTER, TabId: tabID}}
	require.Equal(t, teardownConfirmed, startCloseAs(t, td, t.Context(), owner, closeTab).wait(t, svc).GetTeardownState(), "the agent closes its own tab without force")
}

func TestAgentCannotEndWhatTheUserDoesInAComputerTab(t *testing.T) {
	t.Parallel()
	const tabID = "comp-used"
	record := func(t *testing.T, svc *Service, td *testServiceDispatcher, caller channel.Caller) {
		decodeComputerResponse(t, recordComputer(td, svc, caller, tabID, true), &leapmuxv1.ComputerState{})
	}
	for name, tc := range map[string]struct {
		use func(t *testing.T, svc *Service, td *testServiceDispatcher)
		// refusal is what the user does. It is empty when nothing refuses an agent.
		refusal string
	}{
		"the user has control": {func(t *testing.T, svc *Service, _ *testServiceDispatcher) {
			giveComputerControl(t, svc, tabID, viewerController, "viewer", false)
		}, "The user controls this Computer tab."},
		"the user is in Private Entry": {func(t *testing.T, svc *Service, _ *testServiceDispatcher) {
			giveComputerControl(t, svc, tabID, viewerController, "viewer", true)
		}, "The user is in Private Entry in this Computer tab."},
		"the user records": {func(t *testing.T, svc *Service, td *testServiceDispatcher) {
			record(t, svc, td, computerDirectCaller())
		}, "The user records this Computer tab."},
		"an agent has control and records": {func(t *testing.T, svc *Service, td *testServiceDispatcher) {
			giveComputerControl(t, svc, tabID, agentController, "", false)
			record(t, svc, td, computerAgentCaller("agent-1"))
		}, ""},
		"nobody uses the tab": {func(*testing.T, *Service, *testServiceDispatcher) {}, ""},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			svc, td, _ := setupComputerServiceTest(t, true)
			seedOwnedComputerAgent(t, svc, "user-1", "agent-1", false, false)
			seedOwnedComputerAgent(t, svc, "user-1", "agent-2", false, false)
			registerTestComputerTab(t, svc, tabID, "agent-1")
			ensureComputer(t, svc, tabID, physicalMode, "agent-1")
			watchComputerAs(t, svc, tabID, "viewer")
			tc.use(t, svc, td)
			before := svc.Computer.SessionState(tabID)
			closeTab := &leapmuxv1.CloseTabRequest{Tab: &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_COMPUTER, TabId: tabID}}

			checked := callComputer(td, computerAgentCaller("agent-2"), leapmuxv1connect.WorkerComputerServiceCheckComputerCloseProcedure,
				&leapmuxv1.CheckComputerCloseRequest{TabIds: []string{tabID}, Force: true})
			if tc.refusal == "" {
				assert.Empty(t, decodeComputerResponse(t, checked, &leapmuxv1.CheckComputerCloseResponse{}).GetActiveTabIds())
				require.Empty(t, callComputer(td, computerAgentCaller("agent-2"), bindComputer, &leapmuxv1.BindComputerTabRequest{TabId: tabID, BoundAgentId: "agent-2"}).rejections())
				assert.Equal(t, "agent-2", storedComputerPayload(t, svc, tabID).GetBoundAgentId())
				require.Equal(t, teardownConfirmed, startCloseAs(t, td, t.Context(), computerAgentCaller("agent-2"), closeTab).wait(t, svc).GetTeardownState())
				return
			}
			svc.CheckTabRetirement = func(context.Context, []*leapmuxv1.TabIdent) ([]*leapmuxv1.TabIdent, error) { return nil, nil }
			for call, answer := range map[string]*testResponseWriter{
				"close check": checked,
				"bind":        callComputer(td, computerAgentCaller("agent-2"), bindComputer, &leapmuxv1.BindComputerTabRequest{TabId: tabID, BoundAgentId: "agent-2"}),
				"unbind":      callComputer(td, computerAgentCaller("agent-2"), bindComputer, &leapmuxv1.BindComputerTabRequest{TabId: tabID}),
				"close":       callComputer(td, computerAgentCaller("agent-2"), leapmuxv1connect.WorkerTabServiceCloseTabProcedure, closeTab),
			} {
				refusal := requireComputerRefusal(t, answer, codes.FailedPrecondition, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_COMPUTER_LEASE_HELD)
				want := tc.refusal + " Only the user can close the tab or change its agent now."
				if call == "close check" {
					want += " Tab: " + tabID
				}
				assert.Equal(t, want, refusal.message, call)
			}
			after := svc.Computer.SessionState(tabID)
			assert.Equal(t, before.GetSessionGeneration(), after.GetSessionGeneration())
			assert.Equal(t, before.GetController(), after.GetController())
			assert.Equal(t, before.GetPrivateEntry(), after.GetPrivateEntry())
			assert.Equal(t, before.GetRecording(), after.GetRecording())
			assert.Equal(t, "agent-1", storedComputerPayload(t, svc, tabID).GetBoundAgentId())

			svc.CheckTabRetirement = fixtureRetiredTabs
			require.Equal(t, teardownConfirmed, startCloseAs(t, td, t.Context(), computerDirectCaller(), closeTab).wait(t, svc).GetTeardownState(), "the user can still close it")
		})
	}
}

func TestComputerCloseCheckGivesTheOneRealReason(t *testing.T) {
	t.Parallel()
	const (
		tabID   = "comp-close-reason"
		records = "This Computer tab records, and the close deletes the recording. To keep it, run `leapmux computer record stop`. " +
			`A user can then save it as an artifact under "Activity & Recordings" of the tab.`
	)
	terminal := computerAgentCaller("terminal-of-the-user")
	terminal.SourceTabType, terminal.Agents = leapmuxv1.TabType_TAB_TYPE_TERMINAL, nil
	terminalOfAgent := terminal
	terminalOfAgent.Agents = []channel.CallingAgent{{ID: "agent-1"}}
	childOfAgent := computerAgentCaller("agent-child")
	childOfAgent.Agents = append(childOfAgent.Agents, channel.CallingAgent{ID: "agent-1"})
	callers := map[string]channel.Caller{
		"the agent": computerAgentCaller("agent-1"), "its terminal": terminalOfAgent, "its child": childOfAgent,
		"another agent": computerAgentCaller("agent-2"), "a terminal of the user": terminal, "the user": computerDirectCaller(),
	}
	agentControls := func(t *testing.T, svc *Service, _ *testServiceDispatcher) {
		giveComputerControl(t, svc, tabID, agentController, "", false)
	}
	for name, tc := range map[string]struct {
		use     func(t *testing.T, svc *Service, td *testServiceDispatcher)
		reasons map[string]string
	}{
		"nobody uses the tab": {func(*testing.T, *Service, *testServiceDispatcher) {}, nil},
		"an agent has control": {agentControls, map[string]string{
			"its child":              "Another agent controls this Computer tab.",
			"another agent":          "Another agent controls this Computer tab.",
			"a terminal of the user": "An agent controls this Computer tab.",
			"the user":               "An agent controls this Computer tab.",
		}},
		"an agent has control and records": {func(t *testing.T, svc *Service, td *testServiceDispatcher) {
			agentControls(t, svc, td)
			decodeComputerResponse(t, recordComputer(td, svc, callers["the agent"], tabID, true), &leapmuxv1.ComputerState{})
		}, map[string]string{
			"the agent": records, "its terminal": records,
			"its child":              "Another agent controls this Computer tab.",
			"another agent":          "Another agent controls this Computer tab.",
			"a terminal of the user": "An agent controls this Computer tab.",
			"the user":               records,
		}},
		"the user has control": {func(t *testing.T, svc *Service, _ *testServiceDispatcher) {
			giveComputerControl(t, svc, tabID, viewerController, "viewer", false)
		}, map[string]string{"the user": "The user controls this Computer tab."}},
		"the user is in Private Entry": {func(t *testing.T, svc *Service, _ *testServiceDispatcher) {
			giveComputerControl(t, svc, tabID, viewerController, "viewer", true)
		}, map[string]string{"the user": "The user is in Private Entry in this Computer tab."}},
		"the user has control and records": {func(t *testing.T, svc *Service, td *testServiceDispatcher) {
			giveComputerControl(t, svc, tabID, viewerController, "viewer", false)
			decodeComputerResponse(t, recordComputer(td, svc, callers["the user"], tabID, true), &leapmuxv1.ComputerState{})
		}, map[string]string{"the user": records}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			svc, td, _ := setupComputerServiceTest(t, true)
			seedOwnedComputerAgent(t, svc, "user-1", "agent-1", false, false)
			registerTestComputerTab(t, svc, tabID, "agent-1")
			ensureComputer(t, svc, tabID, physicalMode, "agent-1")
			watchComputerAs(t, svc, tabID, "viewer")
			tc.use(t, svc, td)
			for who, caller := range callers {
				if strings.HasPrefix(name, "the user") && !caller.IsDirectAccount() {
					continue // TestAgentCannotEndWhatTheUserDoesInAComputerTab
				}
				check := func(force bool) *leapmuxv1.CheckComputerCloseResponse {
					return decodeComputerResponse(t, callComputer(td, caller, leapmuxv1connect.WorkerComputerServiceCheckComputerCloseProcedure,
						&leapmuxv1.CheckComputerCloseRequest{TabIds: []string{tabID}, Force: force}), &leapmuxv1.CheckComputerCloseResponse{})
				}
				answer := check(false)
				if reason := tc.reasons[who]; reason == "" {
					assert.Empty(t, answer.GetActiveTabIds(), who)
					assert.Empty(t, answer.GetRefusalReason(), who)
				} else {
					assert.Equal(t, []string{tabID}, answer.GetActiveTabIds(), who)
					assert.Equal(t, reason+" Tab: "+tabID, answer.GetRefusalReason(), who)
				}
				assert.Empty(t, check(true).GetActiveTabIds(), who)
			}
		})
	}
}

func TestComputerCloseCheckGivesTheReasonOfEachTab(t *testing.T) {
	t.Parallel()
	svc, td, _ := setupTwoDesktops(t)
	for agent, tab := range map[string]struct {
		id   string
		mode leapmuxv1.ComputerSessionMode
	}{"agent-1": {"comp-a", physicalMode}, "agent-2": {"comp-b", virtualMode}} {
		seedOwnedComputerAgent(t, svc, "user-1", agent, false, false)
		registerComputerTabInMode(t, svc, tab.id, tab.mode, "")
		ensureComputer(t, svc, tab.id, tab.mode, agent)
		giveComputerControl(t, svc, tab.id, agentController, "", false)
	}
	decodeComputerResponse(t, recordComputer(td, svc, computerAgentCaller("agent-1"), "comp-a", true), &leapmuxv1.ComputerState{})
	checked := decodeComputerResponse(t, callComputer(td, computerAgentCaller("agent-1"), leapmuxv1connect.WorkerComputerServiceCheckComputerCloseProcedure,
		&leapmuxv1.CheckComputerCloseRequest{TabIds: []string{"comp-b", "comp-a"}}), &leapmuxv1.CheckComputerCloseResponse{})
	assert.Equal(t, []string{"comp-a", "comp-b"}, checked.GetActiveTabIds())
	assert.Equal(t, computerRecords+" Tab: comp-a; Another agent controls this Computer tab. Tab: comp-b", checked.GetRefusalReason())
}

func TestAnAgentReadsTheScreenAgainAfterAHandbackOfTheUser(t *testing.T) {
	t.Parallel()
	const tabID = "comp-old-read"
	svc, td, fake := setupComputerServiceTest(t, true)
	fake.setInspection("find", foundElements(false, "Save"))
	for _, agent := range []string{"agent-1", "agent-2"} {
		seedOwnedComputerAgent(t, svc, "user-1", agent, false, false)
	}
	registerTestComputerTab(t, svc, tabID, "agent-1")
	read := func(caller channel.Caller) {
		t.Helper()
		decodeComputerResponse(t, callComputer(td, caller, inspectComputer, computerQuery(tabID, "snapshot")), &leapmuxv1.InspectComputerResponse{})
	}
	click := func() *testResponseWriter {
		return callComputer(td, computerAgentCaller("agent-1"), actOnComputer, &leapmuxv1.ActOnComputerRequest{
			TabId: tabID, SessionGeneration: svc.Computer.SessionState(tabID).GetSessionGeneration(), Actions: []*leapmuxv1.ComputerAction{computerClick(0, 0)},
		})
	}
	read(computerAgentCaller("agent-1"))
	giveComputerControl(t, svc, tabID, viewerController, "viewer", false)
	giveComputerControl(t, svc, tabID, agentController, "", false)

	// None of these gives the screen to the agent.
	read(computerDirectCaller())
	read(computerAgentCaller("agent-2"))
	forText := waitForText("Save", 0)
	forText.TabId = tabID
	waited := decodeComputerResponse(t, callComputer(td, computerAgentCaller("agent-1"), waitForComputer, forText), &leapmuxv1.WaitForComputerResponse{})
	require.True(t, waited.GetMatched())
	requireComputerRefusal(t, click(), codes.FailedPrecondition, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_COMPUTER_GENERATION_STALE)

	read(computerAgentCaller("agent-1"))
	decodeComputerResponse(t, click(), &leapmuxv1.ActOnComputerResponse{})
}

// A failover lists the tabs of an agent once. A binding to an agent that is already
// replaced would stay there for ever.
func TestComputerTabRefusesAnAgentThatAnotherOneReplaced(t *testing.T) {
	t.Parallel()
	svc, td, _ := setupComputerServiceTest(t, true)
	seedOwnedComputerAgent(t, svc, "user-1", "agent-old", false, false)
	seedOwnedComputerAgent(t, svc, "user-1", "agent-new", false, false)
	registerTestComputerTab(t, svc, "comp-bind", "agent-new")
	_, err := svc.DB.ExecContext(t.Context(), "UPDATE agents SET replaced_by_agent_id = 'agent-new' WHERE id = 'agent-old'")
	require.NoError(t, err)

	w := callComputer(td, computerDirectCaller(), bindComputer, &leapmuxv1.BindComputerTabRequest{TabId: "comp-bind", BoundAgentId: "agent-old"})
	requireComputerRefusal(t, w, codes.FailedPrecondition, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_UNSPECIFIED)
	assert.Equal(t, "agent-new", storedComputerPayload(t, svc, "comp-bind").GetBoundAgentId())

	w = callComputer(td, computerDirectCaller(), registerPayloadMethod, registerComputerRequest("comp-bound-old", &leapmuxv1.ComputerTabPayload{BoundAgentId: "agent-old"}))
	requireComputerRefusal(t, w, codes.FailedPrecondition, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_UNSPECIFIED)
	w = callComputer(td, computerAgentCaller("agent-old"), registerPayloadMethod, registerComputerRequest("comp-owned-old", &leapmuxv1.ComputerTabPayload{BoundAgentId: "agent-new"}))
	requireComputerRefusal(t, w, codes.FailedPrecondition, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_UNSPECIFIED)
	for _, tabID := range []string{"comp-bound-old", "comp-owned-old"} {
		_, err := svc.TabPayloads.Get(t.Context(), "user-1", tabID)
		assert.ErrorIs(t, err, ErrTabPayloadNotFound, tabID)
	}
}

func TestComputerTabIDThatIsInUseIsRefused(t *testing.T) {
	t.Parallel()
	_, td, _ := setupComputerServiceTest(t, true)
	require.Empty(t, callComputer(td, computerDirectCaller(), registerPayloadMethod, registerComputerRequest("CompTab", &leapmuxv1.ComputerTabPayload{})).rejections())
	w := callComputer(td, computerDirectCaller(), registerPayloadMethod, registerComputerRequest("comptab", &leapmuxv1.ComputerTabPayload{}))
	refusal := requireComputerRefusal(t, w, codes.FailedPrecondition, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_UNSPECIFIED)
	assert.Contains(t, refusal.message, "already in use")
}

func TestComputerRebindToTheSameAgentKeepsTheStream(t *testing.T) {
	t.Parallel()
	svc, td, _ := setupComputerServiceTest(t, true)
	const tabID = "comp-same-agent"
	seedOwnedComputerAgent(t, svc, "user-1", "agent-1", false, false)
	registerTestComputerTab(t, svc, tabID, "agent-1")
	ctx, cancel := context.WithCancel(t.Context())
	stream, done := newTestWriter(), make(chan struct{})
	go func() {
		defer close(done)
		dispatchComputerCtx(ctx, td, computerDirectCaller(), leapmuxv1connect.WorkerComputerServiceWatchComputerProcedure, &leapmuxv1.WatchComputerRequest{TabId: tabID, ViewerId: "owner"}, stream)
	}()
	defer func() {
		cancel()
		<-done
	}()
	testutil.RequireEventuallyWallClock(t, func() bool { return len(stream.streamsSnapshot()) != 0 })
	giveComputerControl(t, svc, tabID, agentController, "", false)
	before := svc.Computer.SessionState(tabID)
	testutil.RequireEventuallyWallClock(t, func() bool { return storedComputerPayload(t, svc, tabID).GetPlace() != "" }, "the start publishes the display")
	events := recordPayloadEvents(t, svc)

	state := decodeComputerResponse(t, callComputer(td, computerDirectCaller(), bindComputer, &leapmuxv1.BindComputerTabRequest{TabId: tabID, BoundAgentId: "agent-1"}), &leapmuxv1.ComputerState{})
	assert.Equal(t, before.GetSessionGeneration(), state.GetSessionGeneration())
	assert.Equal(t, agentController, state.GetController())
	// The stream still delivers a change that comes after the binding.
	giveComputerControl(t, svc, tabID, localController, "", false)
	testutil.RequireEventuallyWallClock(t, func() bool {
		return slices.ContainsFunc(stream.streamsSnapshot(), func(message *leapmuxv1.InnerStreamMessage) bool {
			var event leapmuxv1.ComputerEvent
			return !message.GetEnd() && proto.Unmarshal(message.GetPayload(), &event) == nil && len(message.GetPayload()) != 0 &&
				event.GetState().GetController() == localController && event.GetState().GetSessionGeneration() == before.GetSessionGeneration() &&
				slices.Index(stream.streamsSnapshot(), message) > 1
		})
	}, "the binding to the present agent ended the stream")
	events.flush(t)
	assert.Empty(t, events.forTab(tabID), "nothing changed, so nothing is published")
}

func TestListComputerSessionsHoldsEachOpenTab(t *testing.T) {
	t.Parallel()
	svc, td, _ := setupTwoDesktops(t)
	seedOwnedComputerAgent(t, svc, "user-1", "agent-1", false, false)
	register := func(tabID string, payload *leapmuxv1.ComputerTabPayload) {
		payload.WorkerId, payload.DisplayId = svc.WorkerID, "fake-1"
		require.NoError(t, svc.TabPayloads.Register(t.Context(), RegisterTabPayloadParams{
			UserID: "user-1", TabID: tabID, Payload: &leapmuxv1.TabPayload{Kind: &leapmuxv1.TabPayload_Computer{Computer: payload}},
		}))
	}
	register("comp-owned", &leapmuxv1.ComputerTabPayload{Mode: virtualMode, OwnerTabId: "agent-1"})
	register("comp-bound", &leapmuxv1.ComputerTabPayload{Mode: physicalMode, BoundAgentId: "agent-1"})
	register("comp-user", &leapmuxv1.ComputerTabPayload{Mode: physicalMode})
	register("comp-archived", &leapmuxv1.ComputerTabPayload{Mode: physicalMode, OwnerTabId: "agent-1"})
	setCreatedAt(t, svc, "comp-owned", "2026-12-01T10:00:00.000Z")
	setCreatedAt(t, svc, "comp-bound", "2026-12-02T10:00:00.000Z")
	setCreatedAt(t, svc, "comp-user", "2026-12-03T10:00:00.000Z")
	setCreatedAt(t, svc, "comp-archived", "2026-12-04T10:00:00.000Z")
	applyArchive(t, svc, leapmuxv1.WorkspaceArchiveState_WORKSPACE_ARCHIVE_STATE_ARCHIVED, &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_COMPUTER, TabId: "comp-archived"})
	live := ensureComputer(t, svc, "comp-owned", virtualMode, "")

	list := func(caller channel.Caller, tabID *string) *testResponseWriter {
		return callComputer(td, caller, listComputers, &leapmuxv1.ListComputerSessionsRequest{TabId: tabID})
	}
	ids := func(w *testResponseWriter) []string {
		var ids []string
		for _, state := range decodeComputerResponse(t, w, &leapmuxv1.ListComputerSessionsResponse{}).GetSessions() {
			ids = append(ids, state.GetTabId())
		}
		return ids
	}
	all := decodeComputerResponse(t, list(computerAgentCaller("agent-1"), nil), &leapmuxv1.ListComputerSessionsResponse{}).GetSessions()
	require.Len(t, all, 3)
	assert.Equal(t, []string{"comp-user", "comp-bound", "comp-owned"}, ids(list(computerDirectCaller(), nil)), "the newest tab first, without the archived one")
	assert.True(t, proto.Equal(&leapmuxv1.ComputerState{
		TabId: "comp-bound", Mode: physicalMode, Status: leapmuxv1.ComputerSessionStatus_COMPUTER_SESSION_STATUS_OFFLINE,
		Controller: localController, ActiveDisplayId: "fake-1", BoundAgentId: "agent-1",
		EffectivePolicy:   leapmuxv1.ComputerPolicyMode_COMPUTER_POLICY_MODE_CONTROL,
		LocalOptInCeiling: leapmuxv1.ComputerPolicyMode_COMPUTER_POLICY_MODE_CONTROL,
	}, all[1]), "a tab without a session: %v", all[1])
	assert.Equal(t, live.GetSessionGeneration(), all[2].GetSessionGeneration())
	assert.Nil(t, svc.Computer.SessionState("comp-bound"), "a list starts no session")

	assert.Equal(t, []string{"comp-user"}, ids(list(computerAgentCaller("agent-1"), new("comp-user"))))
	assert.Equal(t, []string{"comp-bound"}, ids(list(computerAgentCaller("agent-1"), new(""))), "the newest tab that the agent opened or that is bound to it")
	requireComputerRefusal(t, list(computerAgentCaller("agent-2"), new("")), codes.NotFound, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_UNSPECIFIED)
	requireComputerRefusal(t, list(computerDirectCaller(), new("")), codes.InvalidArgument, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_UNSPECIFIED)
	requireComputerRefusal(t, list(computerDirectCaller(), new("comp-missing")), codes.NotFound, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_UNSPECIFIED)
	requireComputerRefusal(t, list(computerDirectCaller(), new("comp-archived")), codes.FailedPrecondition, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_UNSPECIFIED)
}

// A client asks the user before the close deletes a recording, also while Computer Use is off
// and nobody can read one.
func TestTheSessionListHoldsTheTabsWithARecording(t *testing.T) {
	t.Parallel()
	svc, td, _ := setupTwoDesktops(t)
	registerComputerTabInMode(t, svc, "comp-recorded", physicalMode, "")
	registerComputerTabInMode(t, svc, "comp-plain", virtualMode, "")
	recorded := func() []string {
		list := callComputer(td, computerDirectCaller(), listComputers, &leapmuxv1.ListComputerSessionsRequest{})
		return decodeComputerResponse(t, list, &leapmuxv1.ListComputerSessionsResponse{}).GetRecordedTabIds()
	}
	ensureComputer(t, svc, "comp-recorded", physicalMode, "")
	assert.Empty(t, recorded())
	decodeComputerResponse(t, recordComputer(td, svc, computerDirectCaller(), "comp-recorded", true), &leapmuxv1.ComputerState{})
	assert.Equal(t, []string{"comp-recorded"}, recorded())

	setTestComputerPolicy(t, svc, leapmuxv1.ComputerPolicyMode_COMPUTER_POLICY_MODE_OFF)
	_, err := svc.Computer.Recordings("comp-recorded")
	require.Error(t, err)
	assert.Equal(t, []string{"comp-recorded"}, recorded())
	require.NoError(t, svc.Computer.CloseSession(t.Context(), "comp-recorded", computer.Actor{}))
	assert.Empty(t, recorded())
}

func TestComputerTabWithACanceledCreationStartsNoSession(t *testing.T) {
	t.Parallel()
	svc, td, _ := setupComputerServiceTest(t, true)
	const tabID = "comp-canceled"
	require.Empty(t, callComputer(td, computerDirectCaller(), registerPayloadMethod, registerComputerRequest(tabID, &leapmuxv1.ComputerTabPayload{})).rejections())
	_, err := svc.DB.ExecContext(t.Context(), "UPDATE tab_creations SET state = ? WHERE tab_id = ?", creationCancelRequested, tabID)
	require.NoError(t, err)

	w := callComputer(td, computerDirectCaller(), inspectComputer, computerQuery(tabID, "windows"))
	refusal := requireComputerRefusal(t, w, codes.FailedPrecondition, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_UNSPECIFIED)
	assert.Contains(t, refusal.message, "closing")
	assert.Nil(t, svc.Computer.SessionState(tabID))
}

func TestUserTakesControlWhileAnAgentBatchRuns(t *testing.T) {
	t.Parallel()
	svc, td, fake := setupComputerServiceTest(t, true)
	const tabID = "comp-batch"
	seedOwnedComputerAgent(t, svc, "user-1", "agent-1", false, false)
	registerTestComputerTab(t, svc, tabID, "agent-1")
	state := ensureComputer(t, svc, tabID, physicalMode, "agent-1")
	giveComputerControl(t, svc, tabID, agentController, "", false)
	held, release := fake.holdReplies(func(request *computeripcv1.IpcEnvelope) bool { return request.GetExecuteAction() != nil })
	defer release()

	decodeComputerResponse(t, recordComputer(td, svc, computerAgentCaller("agent-1"), tabID, true), &leapmuxv1.ComputerState{})
	batch := startComputerCall(td, computerAgentCaller("agent-1"), actOnComputer, &leapmuxv1.ActOnComputerRequest{
		TabId: tabID, SessionGeneration: state.GetSessionGeneration(), StopOnError: true,
		Actions: []*leapmuxv1.ComputerAction{computerClick(1, 1), computerClick(2, 2)},
	})
	testutil.Receive(t, held, "the first click to reach the companion")
	require.True(t, svc.Computer.SessionState(tabID).GetRecording())

	control := startComputerCall(td, computerDirectCaller(), setComputerControl, &leapmuxv1.SetComputerControlRequest{
		TabId: tabID, SessionGeneration: state.GetSessionGeneration(), Controller: viewerController, ViewerId: "owner",
	})
	select {
	case w := <-control:
		require.Empty(t, w.rejections())
	case <-time.After(5 * time.Second):
		t.Fatal("the user could not take control before the batch ended")
	}
	release()
	requireComputerRefusal(t, testutil.Receive(t, batch, "the batch to end"), codes.FailedPrecondition, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_COMPUTER_LEASE_HELD)
	fake.mu.Lock()
	defer fake.mu.Unlock()
	assert.Len(t, fake.executed, 1, "the second click must not run after the takeover")
}

// The start of a session waits for the companion. The input of a person in another tab
// must not wait for it.
func TestViewerInputDoesNotWaitForTheStartOfAnotherTab(t *testing.T) {
	t.Parallel()
	svc, td, fake := setupTwoDesktops(t)
	registerComputerTabInMode(t, svc, "comp-a", physicalMode, "")
	registerComputerTabInMode(t, svc, "comp-b", virtualMode, "")
	require.Empty(t, callComputer(td, computerDirectCaller(), inspectComputer, computerQuery("comp-a", "windows")).rejections())
	watchComputerAs(t, svc, "comp-a", "owner")
	giveComputerControl(t, svc, "comp-a", viewerController, "owner", false)
	held, release := fake.holdReplies(func(request *computeripcv1.IpcEnvelope) bool { return request.GetStartSession() != nil })
	defer release()
	opening := startComputerCall(td, computerDirectCaller(), inspectComputer, computerQuery("comp-b", "windows"))
	testutil.Receive(t, held, "the start of the other tab")

	input := startComputerCall(td, computerDirectCaller(), leapmuxv1connect.WorkerComputerServiceSendComputerInputProcedure, &leapmuxv1.SendComputerInputRequest{
		TabId: "comp-a", ViewerId: "owner", SessionGeneration: svc.Computer.SessionState("comp-a").GetSessionGeneration(),
		Events: []*leapmuxv1.ComputerInput{computeraction.Move(computeraction.At(3, 4))},
	})
	select {
	case w := <-input:
		require.Empty(t, w.rejections())
	case <-time.After(5 * time.Second):
		t.Fatal("the input waited for the start of another tab")
	}
	release()
	require.Empty(t, testutil.Receive(t, opening, "the other tab to open").rejections())
}

func TestViewerInputAfterAnArchiveIsRefused(t *testing.T) {
	t.Parallel()
	svc, td, _ := setupComputerServiceTest(t, true)
	const tabID = "comp-input-archive"
	registerTestComputerTab(t, svc, tabID, "")
	require.Empty(t, callComputer(td, computerDirectCaller(), inspectComputer, computerQuery(tabID, "windows")).rejections())
	generation := svc.Computer.SessionState(tabID).GetSessionGeneration()
	applyArchive(t, svc, leapmuxv1.WorkspaceArchiveState_WORKSPACE_ARCHIVE_STATE_ARCHIVED, &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_COMPUTER, TabId: tabID})
	w := callComputer(td, computerDirectCaller(), leapmuxv1connect.WorkerComputerServiceSendComputerInputProcedure, &leapmuxv1.SendComputerInputRequest{
		TabId: tabID, ViewerId: "owner", SessionGeneration: generation, Events: []*leapmuxv1.ComputerInput{computeraction.Move(computeraction.At(0, 0))},
	})
	refusal := requireRejection(t, w, codes.FailedPrecondition)
	assert.Contains(t, refusal.message, "archived workspace")
	assert.Nil(t, svc.Computer.SessionState(tabID))
}

func TestInterruptedComputerCallReportsItsReason(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		interrupt func(t *testing.T, svc *Service, td *testServiceDispatcher, tabID string)
		code      codes.Code
		message   string
	}{
		"an archive": {
			func(t *testing.T, svc *Service, _ *testServiceDispatcher, tabID string) {
				applyArchive(t, svc, leapmuxv1.WorkspaceArchiveState_WORKSPACE_ARCHIVE_STATE_ARCHIVED, &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_COMPUTER, TabId: tabID})
			}, codes.FailedPrecondition, "archived workspace",
		},
		"a close": {
			func(t *testing.T, svc *Service, td *testServiceDispatcher, tabID string) {
				outcome := startCloseAs(t, td, t.Context(), computerDirectCaller(), &leapmuxv1.CloseTabRequest{Tab: &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_COMPUTER, TabId: tabID}}).wait(t, svc)
				require.Equal(t, teardownConfirmed, outcome.GetTeardownState())
			}, codes.NotFound, "closed",
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			svc, td, fake := setupComputerServiceTest(t, true)
			const tabID = "comp-interrupted"
			registerTestComputerTab(t, svc, tabID, "")
			ensureComputer(t, svc, tabID, physicalMode, "")
			held, release := fake.holdReplies(func(request *computeripcv1.IpcEnvelope) bool { return request.GetInspect() != nil })
			defer release()
			inspection := startComputerCall(td, computerDirectCaller(), inspectComputer, computerQuery(tabID, "windows"))
			testutil.Receive(t, held, "the inspection to reach the companion")
			tc.interrupt(t, svc, td, tabID)
			refusal := requireRejection(t, testutil.Receive(t, inspection, "the inspection to end"), tc.code)
			assert.Contains(t, refusal.message, tc.message)
		})
	}
}

func TestAnotherAgentInterruptsNoReadAndNoView(t *testing.T) {
	t.Parallel()
	const tabID = "comp-read"
	svc, td, fake := setupComputerServiceTest(t, true)
	seedOwnedComputerAgent(t, svc, "user-1", "agent-1", false, false)
	seedOwnedComputerAgent(t, svc, "user-1", "agent-2", false, false)
	registerTestComputerTab(t, svc, tabID, "agent-1")
	generation := ensureComputer(t, svc, tabID, physicalMode, "agent-1").GetSessionGeneration()
	view := newTestWriter()
	viewEnded := startComputerWatch(t, td, tabID, view, view)
	held, release := fake.holdReplies(func(request *computeripcv1.IpcEnvelope) bool { return request.GetInspect() != nil })
	defer release()
	var reads []<-chan *testResponseWriter
	for _, caller := range []channel.Caller{computerDirectCaller(), computerAgentCaller("agent-1")} {
		reads = append(reads, startComputerCall(td, caller, inspectComputer, computerQuery(tabID, "windows")))
	}
	testutil.Receive(t, held, "an inspection to reach the companion")
	require.Empty(t, callComputer(td, computerDirectCaller(), bindComputer, &leapmuxv1.BindComputerTabRequest{TabId: tabID, BoundAgentId: "agent-2"}).rejections())
	release()
	for _, read := range reads {
		require.Empty(t, testutil.Receive(t, read, "the end of an inspection").rejections())
	}
	pictures := len(view.streamsSnapshot())
	sendDesktopPacket(t, fake, tabID, generation, desktopPicture(1, leapmuxv1.MediaCodec_MEDIA_CODEC_H264, true, 100))
	eventuallyTrue(t, "a picture after the choice", func() bool { return len(view.streamsSnapshot()) > pictures })
	select {
	case <-viewEnded:
		t.Error("the choice of another agent ended the view")
	default:
	}
}

// ---- Creation and recovery ----------------------------------------------------------

// pendingComputerCreation leaves the creation of a Computer tab without its publication,
// as a Hub that is away does. PublishTab stays failing until the returned restore function
// runs, so the background 1s recovery timer cannot commit the creation while a test asserts
// pending-creation behavior.
func pendingComputerCreation(t *testing.T, svc *Service, td *testServiceDispatcher, tabID string) (db.GetTabCreationParams, func()) {
	t.Helper()
	publish := svc.PublishTab
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	cancelOnce := sync.OnceFunc(cancel)
	var mu sync.Mutex
	restored := false
	svc.PublishTab = func(callCtx context.Context, pub *leapmuxv1.TabPublication) (*leapmuxv1.PublishTabResponse, error) {
		mu.Lock()
		isRestored := restored
		mu.Unlock()
		if isRestored {
			return publish(callCtx, pub)
		}
		cancelOnce()
		return nil, errors.New("the Hub is unreachable")
	}
	w := newTestWriter()
	dispatchComputerCtx(ctx, td, computerDirectCaller(), registerPayloadMethod, registerComputerRequest(tabID, &leapmuxv1.ComputerTabPayload{}), w)
	require.NotEmpty(t, w.rejections())
	key := db.GetTabCreationParams{UserID: "user-1", WorkerID: svc.WorkerID, TabID: tabID}
	row, err := svc.Queries.GetTabCreation(t.Context(), key)
	require.NoError(t, err)
	require.Equal(t, creationPending, row.State)
	restore := func() {
		mu.Lock()
		restored = true
		mu.Unlock()
	}
	return key, restore
}

func TestPendingComputerCreationIsPublishedWhilePolicyIsOff(t *testing.T) {
	t.Parallel()
	for name, change := range map[string]func(t *testing.T, svc *Service){
		"the policy is off": func(t *testing.T, svc *Service) {
			setTestComputerPolicy(t, svc, leapmuxv1.ComputerPolicyMode_COMPUTER_POLICY_MODE_OFF)
		},
		"no manager runs": func(_ *testing.T, svc *Service) { svc.Computer = nil },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			svc, td, _ := setupComputerServiceTest(t, true)
			key, restorePublish := pendingComputerCreation(t, svc, td, "comp-pending")
			change(t, svc)
			restorePublish()
			require.NoError(t, svc.PrepareTabInventory(t.Context()))
			row, err := svc.Queries.GetTabCreation(t.Context(), key)
			require.NoError(t, err)
			assert.Equal(t, creationCommitted, row.State)
		})
	}
}

func TestRepeatedComputerCreationReturnsTheSavedResultWhilePolicyIsOff(t *testing.T) {
	t.Parallel()
	svc, td, _ := setupComputerServiceTest(t, true)
	request := registerComputerRequest("comp-retry", &leapmuxv1.ComputerTabPayload{})
	first := decodeComputerResponse(t, callComputer(td, computerDirectCaller(), registerPayloadMethod, request), &leapmuxv1.RegisterTabPayloadResponse{})
	setTestComputerPolicy(t, svc, leapmuxv1.ComputerPolicyMode_COMPUTER_POLICY_MODE_OFF)
	again := decodeComputerResponse(t, callComputer(td, computerDirectCaller(), registerPayloadMethod, request), &leapmuxv1.RegisterTabPayloadResponse{})
	assert.True(t, proto.Equal(first, again))

	w := callComputer(td, computerDirectCaller(), registerPayloadMethod, registerComputerRequest("comp-new", &leapmuxv1.ComputerTabPayload{}))
	requireComputerRefusal(t, w, codes.FailedPrecondition, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_COMPUTER_POLICY_DISABLED)
}

func TestOneFailedCreationKeepsTheInventoryOfTheOtherTabs(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	broken := seedPendingCreation(t, svc, "user-1", "a-broken")
	_, err := svc.DB.ExecContext(t.Context(), "UPDATE tab_creations SET runtime_payload = ? WHERE tab_id = ?", []byte("{"), broken.TabID)
	require.NoError(t, err)
	healthy := seedPendingPayloadTab(t, svc, "z-healthy")

	require.NoError(t, svc.PrepareTabInventory(t.Context()), "one broken creation must not stop the report of every tab")
	row, err := svc.Queries.GetTabCreation(t.Context(), healthy)
	require.NoError(t, err)
	assert.Equal(t, creationCommitted, row.State)
	require.ErrorContains(t, svc.ResolvePendingTabCreations(t.Context()), broken.TabID, "the background recovery still tries it again")
	row, err = svc.Queries.GetTabCreation(t.Context(), broken)
	require.NoError(t, err)
	assert.Equal(t, creationPending, row.State)
}

func TestEndedContextStopsTheResolutionOfPendingCreations(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	seedPendingPayloadTab(t, svc, "a-pending")
	ctx, cancel := context.WithCancel(t.Context())
	svc.PublishTab = func(context.Context, *leapmuxv1.TabPublication) (*leapmuxv1.PublishTabResponse, error) {
		cancel()
		return nil, ctx.Err()
	}
	require.ErrorIs(t, svc.PrepareTabInventory(ctx), context.Canceled, "an unfinished inventory must not be sent")
}

func TestComputerRequestWithoutAGivenTabIsAnInvalidArgument(t *testing.T) {
	t.Parallel()
	_, td, _ := setupComputerServiceTest(t, true)
	for _, method := range []string{inspectComputer, setComputerControl, bindComputer, actOnComputer} {
		var request proto.Message
		switch method {
		case inspectComputer:
			request = &leapmuxv1.InspectComputerRequest{TabId: "not/a tab"}
		case setComputerControl:
			request = &leapmuxv1.SetComputerControlRequest{TabId: "not/a tab"}
		case bindComputer:
			request = &leapmuxv1.BindComputerTabRequest{TabId: "not/a tab"}
		default:
			request = &leapmuxv1.ActOnComputerRequest{TabId: "not/a tab"}
		}
		requireRejection(t, callComputer(td, computerDirectCaller(), method, request), codes.InvalidArgument)
	}
}

func TestComputerCallOfAnotherUserFindsNoTab(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupComputerServiceTest(t, true)
	registerTestComputerTab(t, svc, "comp-foreign", "")
	foreign := computerDirectCaller()
	foreign.UserID = userid.MustNew("user-2")
	for _, id := range []userid.UserID{foreign.UserID, {}} {
		foreign.UserID = id
		w := newTestWriter()
		svc.handleInspectComputer(t.Context(), foreign, computerQuery("comp-foreign", "windows"), w)
		requireRejection(t, w, codes.NotFound)
	}
	assert.Nil(t, svc.Computer.SessionState("comp-foreign"))
	assert.False(t, slices.ContainsFunc(svc.Computer.ListSessions(), func(state *leapmuxv1.ComputerState) bool { return state.GetTabId() == "comp-foreign" }))
}

// Without a bound agent, nobody could use the control or give it back.
func TestAgentControlOfATabWithoutABoundAgentIsRefusedWithAReason(t *testing.T) {
	t.Parallel()
	svc, td, _ := setupComputerServiceTest(t, true)
	const tabID = "comp-unbound"
	registerTestComputerTab(t, svc, tabID, "")
	state := ensureComputer(t, svc, tabID, physicalMode, "")
	w := callComputer(td, computerDirectCaller(), setComputerControl, &leapmuxv1.SetComputerControlRequest{
		TabId: tabID, SessionGeneration: state.GetSessionGeneration(), Controller: agentController,
	})
	refusal := requireRejection(t, w, codes.FailedPrecondition)
	assert.Equal(t, leapmuxv1.RpcErrorDomain_RPC_ERROR_DOMAIN_COMPUTER, refusal.domain)
	assert.Contains(t, refusal.message, "agent")
	assert.Equal(t, localController, svc.Computer.SessionState(tabID).GetController())
}

func TestComputerTabRefusesAnAgentInAFailover(t *testing.T) {
	t.Parallel()
	svc, td, _ := setupComputerServiceTest(t, true)
	svc.HubAuthorityID = "fixture-hub"
	for _, agentID := range []string{"agent-old", "agent-new", "agent-other"} {
		seedOwnedComputerAgent(t, svc, "user-1", agentID, false, false)
	}
	registerTestComputerTab(t, svc, "comp-bind", "")
	require.NoError(t, svc.Queries.CreateAgentFailover(t.Context(), db.CreateAgentFailoverParams{
		ID: "failover", RequestID: "request", OwnerUserID: "user-1", WorkerID: svc.WorkerID, HubAuthorityID: svc.HubAuthorityID,
		OldAgentID: "agent-old", NewAgentID: "agent-new", TargetProvider: int64(leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX),
		State: failoverReplaced, RequestPayload: []byte{},
	}))
	for _, agentID := range []string{"agent-old", "agent-new"} {
		refusal := requireRejection(t, callComputer(td, computerDirectCaller(), bindComputer, &leapmuxv1.BindComputerTabRequest{TabId: "comp-bind", BoundAgentId: agentID}), codes.FailedPrecondition)
		assert.Contains(t, refusal.message, "failover")
		requireRejection(t, callComputer(td, computerDirectCaller(), registerPayloadMethod, registerComputerRequest("comp-bound-"+agentID, &leapmuxv1.ComputerTabPayload{BoundAgentId: agentID})), codes.FailedPrecondition)
	}
	refusal := requireRejection(t, callComputer(td, computerAgentCaller("agent-old"), registerPayloadMethod, registerComputerRequest("comp-owned", &leapmuxv1.ComputerTabPayload{BoundAgentId: "agent-other"})), codes.FailedPrecondition)
	assert.Contains(t, refusal.message, "another agent replaces it")
	assert.Empty(t, storedComputerPayload(t, svc, "comp-bind").GetBoundAgentId())
}

func TestRecordingStartIsRefusedAfterItsTabOrItsCallEnded(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupComputerServiceTest(t, true)
	const tabID = "comp-recorded"
	registerTestComputerTab(t, svc, tabID, "")
	ensureComputer(t, svc, tabID, physicalMode, "")
	start := func(ctx context.Context) error {
		_, err := svc.Computer.SetRecording(ctx, computer.Actor{Kind: leapmuxv1.ComputerAuditActorKind_COMPUTER_AUDIT_ACTOR_KIND_VIEWER, ID: "user-1"},
			&leapmuxv1.SetComputerRecordingRequest{TabId: tabID, SessionGeneration: svc.Computer.SessionState(tabID).GetSessionGeneration(), Active: true})
		return err
	}
	ctx, cancel := context.WithCancelCause(t.Context())
	cancel(errComputerArchived)
	require.ErrorIs(t, start(ctx), errComputerArchived)
	closed := svc.computerTabs.beginClosing(tabID)
	require.ErrorIs(t, start(t.Context()), errComputerClosing)
	assert.False(t, svc.Computer.SessionState(tabID).GetRecording())
	closed()
	require.NoError(t, start(t.Context()))
}

func TestEveryStateOfATabWithoutASessionIsComplete(t *testing.T) {
	t.Parallel()
	svc, td, _ := setupComputerServiceTest(t, true)
	seedOwnedComputerAgent(t, svc, "user-1", "agent-1", false, false)
	registerTestComputerTab(t, svc, "comp-idle", "")
	bound := decodeComputerResponse(t, callComputer(td, computerDirectCaller(), bindComputer, &leapmuxv1.BindComputerTabRequest{TabId: "comp-idle", BoundAgentId: "agent-1"}), &leapmuxv1.ComputerState{})
	listed := decodeComputerResponse(t, callComputer(td, computerDirectCaller(), listComputers, &leapmuxv1.ListComputerSessionsRequest{TabId: new("comp-idle")}), &leapmuxv1.ListComputerSessionsResponse{}).GetSessions()[0]
	assert.Equal(t, leapmuxv1.ComputerPolicyMode_COMPUTER_POLICY_MODE_CONTROL, listed.GetLocalOptInCeiling())
	assert.True(t, proto.Equal(listed, bound), "the binding and the list describe one tab: %v / %v", bound, listed)
}

// The cancellation of a creation ends the session before it asks the Hub.
func TestAnAgentCannotCancelTheCreationOfAComputerTabThatTheUserUses(t *testing.T) {
	t.Parallel()
	svc, td, _ := setupComputerServiceTest(t, true)
	_, _ = pendingComputerCreation(t, svc, td, "comp")
	call, err := svc.resolveComputerCall(t.Context(), computerDirectCaller(), "comp")
	require.NoError(t, err)
	call.release()
	giveComputerControl(t, svc, "comp", viewerController, "owner", false)
	cancel := &leapmuxv1.CloseTabRequest{Tab: &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_COMPUTER, TabId: "comp"}}

	w := callComputer(td, computerAgentCaller("agent-1"), leapmuxv1connect.WorkerTabServiceCloseTabProcedure, cancel)
	requireComputerRefusal(t, w, codes.FailedPrecondition, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_COMPUTER_LEASE_HELD)
	assert.Equal(t, viewerController, svc.Computer.SessionState("comp").GetController())

	require.Equal(t, teardownConfirmed, startCloseAs(t, td, t.Context(), computerDirectCaller(), cancel).wait(t, svc).GetTeardownState())
	assert.Nil(t, svc.Computer.SessionState("comp"))
}

// A cancellation deletes the tab of a creation that is not published, so its input must
// read the row each time.
func TestInputOfATabWithAPendingCreationReadsItsRow(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		create func(t *testing.T, svc *Service, td *testServiceDispatcher)
		fast   bool
	}{
		"pending": {func(t *testing.T, svc *Service, td *testServiceDispatcher) {
			_, _ = pendingComputerCreation(t, svc, td, "comp")
		}, false},
		"published": {func(t *testing.T, svc *Service, _ *testServiceDispatcher) {
			registerTestComputerTab(t, svc, "comp", "")
		}, true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			svc, td, _ := setupComputerServiceTest(t, true)
			tc.create(t, svc, td)
			call, err := svc.resolveComputerCall(t.Context(), computerDirectCaller(), "comp")
			require.NoError(t, err)
			call.release()
			_, _, release, ok := svc.computerTabs.beginFastInputUse(t.Context(), userid.MustNew("user-1"), "comp")
			assert.Equal(t, tc.fast, ok)
			if ok {
				release()
			}
		})
	}
}
