package computer

import (
	"context"
	"net"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"

	computeripcv1 "github.com/leapmux/leapmux/generated/proto/leapmux/computer_ipc/v1"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/computeraction"
	"github.com/leapmux/leapmux/internal/worker/mediarecord"
)

const (
	policyOff     = leapmuxv1.ComputerPolicyMode_COMPUTER_POLICY_MODE_OFF
	policyObserve = leapmuxv1.ComputerPolicyMode_COMPUTER_POLICY_MODE_OBSERVE
	policyControl = leapmuxv1.ComputerPolicyMode_COMPUTER_POLICY_MODE_CONTROL

	controllerLocal  = leapmuxv1.ComputerController_COMPUTER_CONTROLLER_LOCAL
	controllerViewer = leapmuxv1.ComputerController_COMPUTER_CONTROLLER_VIEWER
	controllerAgent  = leapmuxv1.ComputerController_COMPUTER_CONTROLLER_AGENT
	controllerNobody = leapmuxv1.ComputerController_COMPUTER_CONTROLLER_NOBODY

	modePhysical = leapmuxv1.ComputerSessionMode_COMPUTER_SESSION_MODE_PHYSICAL
	modeVirtual  = leapmuxv1.ComputerSessionMode_COMPUTER_SESSION_MODE_VIRTUAL

	statusActive           = leapmuxv1.ComputerSessionStatus_COMPUTER_SESSION_STATUS_ACTIVE
	statusAwaitingHandback = leapmuxv1.ComputerSessionStatus_COMPUTER_SESSION_STATUS_AWAITING_HANDBACK

	actorAgent  = leapmuxv1.ComputerAuditActorKind_COMPUTER_AUDIT_ACTOR_KIND_AGENT
	actorViewer = leapmuxv1.ComputerAuditActorKind_COMPUTER_AUDIT_ACTOR_KIND_VIEWER
	actorLocal  = leapmuxv1.ComputerAuditActorKind_COMPUTER_AUDIT_ACTOR_KIND_LOCAL
	actorSystem = leapmuxv1.ComputerAuditActorKind_COMPUTER_AUDIT_ACTOR_KIND_SYSTEM

	reasonAwaitingHandback = leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_COMPUTER_AWAITING_HANDBACK
	reasonHostPaused       = leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_COMPUTER_HOST_PAUSED
	reasonLeaseHeld        = leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_COMPUTER_LEASE_HELD
	reasonPolicyDisabled   = leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_COMPUTER_POLICY_DISABLED
	reasonStale            = leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_COMPUTER_GENERATION_STALE

	// testWait is the longest time that a test waits for an expected event.
	testWait = 5 * time.Second
)

// testCompanion follows the rules of the real backends. It serves one request at a
// time, it refuses a start whose generation is not higher than the one of its
// session, and it refuses a request for another generation. While it serves a
// request, it reads nothing, so a write of the Worker blocks.
type testCompanion struct {
	conn    net.Conn
	writeMu sync.Mutex

	mu          sync.Mutex
	requests    []*computeripcv1.IpcEnvelope
	generations map[string]uint64
	displays    []string
	// availability is the answer to a request for the present availability.
	availability *leapmuxv1.ComputerAvailability
	// refusesRelease is true while the system refuses the release of an input of each
	// session, as Windows does while a program with administrator rights has the focus.
	refusesRelease bool
	// intercept can answer a request in place of the default. It can block. A nil
	// reply with true sends no reply.
	intercept func(*computeripcv1.IpcEnvelope) (*computeripcv1.IpcEnvelope, bool)
}

type testHello struct {
	availability *leapmuxv1.ComputerAvailability
}

// shutDown gives each step of the shutdown CompanionShutdownTimeout.
func shutDown(m *Manager) { m.ShutdownWithin(3 * m.cfg.CompanionShutdownTimeout) }

// startManager calls NewManager. Without a recorder in cfg, it adds one for the data
// directory of cfg.
func startManager(cfg ManagerConfig) (*Manager, error) {
	if cfg.Recorder == nil {
		root := ""
		if cfg.DataDir != "" {
			root = filepath.Join(cfg.DataDir, "recordings")
		}
		cfg.Recorder = mediarecord.NewRecorder(mediarecord.Config{RootDir: root, Clock: cfg.Clock})
	}
	if cfg.BaseAvailability == nil {
		cfg.BaseAvailability = &leapmuxv1.ComputerAvailability{Os: "fixture", CompanionInstalled: true}
	}
	return NewManager(cfg)
}

// newTestManager returns a Manager without a listener that permits control.
func newTestManager(t *testing.T, cfg ManagerConfig) *Manager {
	t.Helper()
	cfg.DeferListener = true
	m, err := startManager(cfg)
	require.NoError(t, err)
	t.Cleanup(func() { shutDown(m) })
	err = setLocalPolicy(t, m, policyControl)
	require.NoError(t, err)
	return m
}

// connectTestCompanion returns after the Worker published the companion.
func connectTestCompanion(t *testing.T, m *Manager, hello ...testHello) *testCompanion {
	t.Helper()
	local, peer := net.Pipe()
	t.Cleanup(func() { _ = peer.Close() })
	c := &testCompanion{
		conn:        peer,
		generations: make(map[string]uint64),
		displays:    []string{"disp-1", "disp-2"},
	}
	availability := &leapmuxv1.ComputerAvailability{
		Os: "linux", HwEncoders: []string{"test-h264"}, VirtualModeAvailable: true, VirtualBackend: "fake",
	}
	if len(hello) != 0 {
		availability = hello[0].availability
	}
	c.availability = proto.CloneOf(availability)
	m.wg.Go(func() {
		m.runCompanionStream(local, 1, &computeripcv1.CompanionHello{Availability: availability})
	})
	ack, err := readIPCEnvelope(peer)
	require.NoError(t, err)
	require.NotNil(t, ack.GetWorkerHelloAck())
	go c.serve()
	// acceptCompanion holds policyMu from before the acknowledgement until it
	// publishes the companion. The companion serves already, because the next operation
	// can hold policyMu for a request.
	waitForPolicyOperation(m)
	return c
}

func waitForPolicyOperation(m *Manager) {
	m.policyMu.Lock()
	defer m.policyMu.Unlock()
}

func (c *testCompanion) serve() {
	for {
		request, err := readIPCEnvelope(c.conn)
		if err != nil {
			return
		}
		c.mu.Lock()
		c.requests = append(c.requests, request)
		intercept := c.intercept
		c.mu.Unlock()
		var reply *computeripcv1.IpcEnvelope
		answered := false
		if intercept != nil {
			reply, answered = intercept(request)
		}
		if !answered {
			reply = c.defaultReply(request)
		}
		if reply == nil || request.GetRequestId() == 0 {
			continue
		}
		reply.RequestId = request.GetRequestId()
		c.send(reply)
	}
}

// send writes an envelope to the Worker. A closed connection ends the test
// companion, so it needs no report.
func (c *testCompanion) send(envelope *computeripcv1.IpcEnvelope) {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	_ = writeIPCEnvelope(c.conn, envelope)
}

func (c *testCompanion) onRequest(intercept func(*computeripcv1.IpcEnvelope) (*computeripcv1.IpcEnvelope, bool)) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.intercept = intercept
}

func companionRefusal(code codes.Code, reason leapmuxv1.RpcErrorReason, message string) *computeripcv1.IpcEnvelope {
	return &computeripcv1.IpcEnvelope{Body: &computeripcv1.IpcEnvelope_ErrorResp{
		ErrorResp: &computeripcv1.IpcErrorResponse{Code: int32(code), Reason: reason, Message: message},
	}}
}

func (c *testCompanion) checkGenerationLocked(tabID string, generation uint64) *computeripcv1.IpcEnvelope {
	if current, exists := c.generations[tabID]; exists && current != generation {
		return companionRefusal(codes.FailedPrecondition, reasonStale, "stale session_generation")
	}
	return nil
}

func (c *testCompanion) defaultReply(request *computeripcv1.IpcEnvelope) *computeripcv1.IpcEnvelope {
	c.mu.Lock()
	defer c.mu.Unlock()
	switch body := request.GetBody().(type) {
	case *computeripcv1.IpcEnvelope_StartSession:
		start := body.StartSession
		if current, exists := c.generations[start.GetTabId()]; exists && start.GetSessionGeneration() <= current {
			return companionRefusal(codes.FailedPrecondition, reasonStale, "stale session_generation")
		}
		display := start.GetDisplayId()
		if display == "" {
			display = c.displays[0]
		}
		if !slices.Contains(c.displays, display) {
			return companionRefusal(codes.NotFound, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_UNSPECIFIED, "The selected display is unavailable")
		}
		c.generations[start.GetTabId()] = start.GetSessionGeneration()
		started := &computeripcv1.StartSessionResponse{SessionGeneration: start.GetSessionGeneration(), ActiveDisplayId: display}
		for i, id := range c.displays {
			started.Displays = append(started.Displays, &leapmuxv1.ComputerDisplay{DisplayId: id, Primary: i == 0})
		}
		return &computeripcv1.IpcEnvelope{Body: &computeripcv1.IpcEnvelope_StartSessionResp{StartSessionResp: started}}
	case *computeripcv1.IpcEnvelope_StopSession:
		if refusal := c.checkGenerationLocked(body.StopSession.GetTabId(), body.StopSession.GetSessionGeneration()); refusal != nil {
			return refusal
		}
		delete(c.generations, body.StopSession.GetTabId())
		return &computeripcv1.IpcEnvelope{Body: &computeripcv1.IpcEnvelope_StopSessionResp{StopSessionResp: &computeripcv1.StopSessionResponse{}}}
	case *computeripcv1.IpcEnvelope_ReleaseHeldInputs:
		if refusal := c.checkGenerationLocked(body.ReleaseHeldInputs.GetTabId(), body.ReleaseHeldInputs.GetSessionGeneration()); refusal != nil {
			return refusal
		}
		_, exists := c.generations[body.ReleaseHeldInputs.GetTabId()]
		return &computeripcv1.IpcEnvelope{Body: &computeripcv1.IpcEnvelope_ReleaseHeldInputsResp{ReleaseHeldInputsResp: &computeripcv1.ReleaseHeldInputsResponse{
			HeldInputsReleased: !exists || !c.refusesRelease,
		}}}
	case *computeripcv1.IpcEnvelope_UpdatePolicy:
		return &computeripcv1.IpcEnvelope{Body: &computeripcv1.IpcEnvelope_UpdatePolicyResp{UpdatePolicyResp: &computeripcv1.UpdatePolicyResponse{}}}
	case *computeripcv1.IpcEnvelope_GetAvailability:
		return &computeripcv1.IpcEnvelope{Body: &computeripcv1.IpcEnvelope_GetAvailabilityResp{GetAvailabilityResp: &computeripcv1.GetAvailabilityResponse{
			Availability: proto.CloneOf(c.availability),
		}}}
	case *computeripcv1.IpcEnvelope_UpdateStreamConfig:
		if refusal := c.checkGenerationLocked(body.UpdateStreamConfig.GetTabId(), body.UpdateStreamConfig.GetSessionGeneration()); refusal != nil {
			return refusal
		}
		if display := body.UpdateStreamConfig.GetDisplayId(); display != "" && !slices.Contains(c.displays, display) {
			return companionRefusal(codes.NotFound, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_UNSPECIFIED, "The selected display is unavailable")
		}
		return &computeripcv1.IpcEnvelope{Body: &computeripcv1.IpcEnvelope_UpdateStreamConfigResp{UpdateStreamConfigResp: &computeripcv1.UpdateStreamConfigResponse{}}}
	case *computeripcv1.IpcEnvelope_StartRecordingEncoder:
		return &computeripcv1.IpcEnvelope{Body: &computeripcv1.IpcEnvelope_StartRecordingEncoderResp{StartRecordingEncoderResp: &computeripcv1.StartRecordingEncoderResponse{}}}
	case *computeripcv1.IpcEnvelope_StopRecordingEncoder:
		return &computeripcv1.IpcEnvelope{Body: &computeripcv1.IpcEnvelope_StopRecordingEncoderResp{StopRecordingEncoderResp: &computeripcv1.StopRecordingEncoderResponse{}}}
	case *computeripcv1.IpcEnvelope_Inspect:
		return &computeripcv1.IpcEnvelope{Body: &computeripcv1.IpcEnvelope_InspectResp{InspectResp: &computeripcv1.InspectResponse{
			Resp: inspectResult(body.Inspect),
		}}}
	case *computeripcv1.IpcEnvelope_HitTest:
		return &computeripcv1.IpcEnvelope{Body: &computeripcv1.IpcEnvelope_HitTestResp{HitTestResp: &computeripcv1.HitTestResponse{
			Pick: &leapmuxv1.ComputerPick{DisplayId: "disp-1", AppName: "AppA", Role: "button", Name: "Submit", RefId: "@c1"},
		}}}
	case *computeripcv1.IpcEnvelope_ExecuteAction:
		return &computeripcv1.IpcEnvelope{Body: &computeripcv1.IpcEnvelope_ExecuteActionResp{ExecuteActionResp: &computeripcv1.ExecuteActionResponse{
			Effect: &leapmuxv1.ComputerActionEffect{Status: leapmuxv1.ComputerActionEffectStatus_COMPUTER_ACTION_EFFECT_STATUS_CONFIRMED},
		}}}
	case *computeripcv1.IpcEnvelope_TranscodeFrame:
		return &computeripcv1.IpcEnvelope{Body: &computeripcv1.IpcEnvelope_TranscodeFrameResp{TranscodeFrameResp: &computeripcv1.TranscodeFrameResponse{
			Frame: &leapmuxv1.MediaVideoFrame{Codec: leapmuxv1.MediaCodec_MEDIA_CODEC_H264, Keyframe: true, Data: []byte{0, 0, 0, 1, 0x65}},
		}}}
	default:
		return nil
	}
}

// inspectQuery returns a request with one query of a desktop, without a parameter.
func inspectQuery(tabID, query string) *leapmuxv1.InspectComputerRequest {
	req := &leapmuxv1.InspectComputerRequest{TabId: tabID}
	selectField(req, protoreflect.Name(query))
	return req
}

// inspectResult is an answer with the result that the query asks for.
func inspectResult(request *computeripcv1.InspectRequest) *leapmuxv1.InspectComputerResponse {
	query := request.GetReq().ProtoReflect()
	result := &leapmuxv1.InspectComputerResponse{SessionGeneration: request.GetSessionGeneration()}
	selectField(result, query.WhichOneof(query.Descriptor().Oneofs().ByName("query")).Name())
	if snapshot := result.GetSnapshot(); snapshot != nil {
		snapshot.Text = "SCREEN"
	}
	return result
}

// selectField sets one field of a oneof to an empty value.
func selectField(message proto.Message, name protoreflect.Name) {
	reflected := message.ProtoReflect()
	field := reflected.Descriptor().Fields().ByName(name)
	reflected.Set(field, reflected.NewField(field))
}

// requestsWhere returns copies of the requests that match, in the order of arrival.
func (c *testCompanion) requestsWhere(match func(*computeripcv1.IpcEnvelope) bool) []*computeripcv1.IpcEnvelope {
	c.mu.Lock()
	defer c.mu.Unlock()
	var out []*computeripcv1.IpcEnvelope
	for _, request := range c.requests {
		if match(request) {
			out = append(out, proto.CloneOf(request))
		}
	}
	return out
}

// settle returns after the companion served each message that the Worker sent before,
// also a one-way message. The companion serves them in order.
func settle(t *testing.T, m *Manager) {
	t.Helper()
	m.mu.Lock()
	companion := m.companion
	m.mu.Unlock()
	require.NotNil(t, companion)
	require.NoError(t, companion.releaseHeldInputs(t.Context(), "no-session", 1))
}

// awaitWriteSlot waits until a request holds the write slot, or until none does.
func awaitWriteSlot(t *testing.T, companion *companionConn, taken bool) {
	t.Helper()
	require.Eventually(t, func() bool { return (len(companion.writeSlot) == 1) == taken }, testWait, 100*time.Microsecond)
}

func (c *testCompanion) forgetRequests(t *testing.T, m *Manager) {
	t.Helper()
	settle(t, m)
	c.mu.Lock()
	defer c.mu.Unlock()
	c.requests = nil
}

func (c *testCompanion) sessionGeneration(tabID string) (uint64, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	generation, exists := c.generations[tabID]
	return generation, exists
}

func isStart(e *computeripcv1.IpcEnvelope) bool        { return e.GetStartSession() != nil }
func isStop(e *computeripcv1.IpcEnvelope) bool         { return e.GetStopSession() != nil }
func isRelease(e *computeripcv1.IpcEnvelope) bool      { return e.GetReleaseHeldInputs() != nil }
func isAction(e *computeripcv1.IpcEnvelope) bool       { return e.GetExecuteAction() != nil }
func isInspect(e *computeripcv1.IpcEnvelope) bool      { return e.GetInspect() != nil }
func isHitTest(e *computeripcv1.IpcEnvelope) bool      { return e.GetHitTest() != nil }
func isOverlay(e *computeripcv1.IpcEnvelope) bool      { return e.GetUpdateOverlay() != nil }
func isStreamConfig(e *computeripcv1.IpcEnvelope) bool { return e.GetUpdateStreamConfig() != nil }
func isFeedback(e *computeripcv1.IpcEnvelope) bool     { return e.GetMediaFeedback() != nil }
func isRecordingStart(e *computeripcv1.IpcEnvelope) bool {
	return e.GetStartRecordingEncoder() != nil
}
func isRecordingStop(e *computeripcv1.IpcEnvelope) bool { return e.GetStopRecordingEncoder() != nil }
func isPolicyUpdate(e *computeripcv1.IpcEnvelope) bool  { return e.GetUpdatePolicy() != nil }

// awaitRequest waits until at least one request matches, and returns the last one.
func (c *testCompanion) awaitRequest(t *testing.T, match func(*computeripcv1.IpcEnvelope) bool) *computeripcv1.IpcEnvelope {
	t.Helper()
	var found []*computeripcv1.IpcEnvelope
	require.Eventually(t, func() bool {
		found = c.requestsWhere(match)
		return len(found) != 0
	}, testWait, time.Millisecond)
	return found[len(found)-1]
}

// hold blocks the companion at the first matching request. It returns a channel that
// closes when that request arrives, and a function that lets the companion continue
// with its default reply.
func (c *testCompanion) hold(t *testing.T, match func(*computeripcv1.IpcEnvelope) bool) (arrived <-chan struct{}, release func()) {
	t.Helper()
	arrival, continueServing := make(chan struct{}), make(chan struct{})
	release = sync.OnceFunc(func() { close(continueServing) })
	t.Cleanup(release)
	var once sync.Once
	c.onRequest(func(request *computeripcv1.IpcEnvelope) (*computeripcv1.IpcEnvelope, bool) {
		if match(request) {
			once.Do(func() {
				close(arrival)
				<-continueServing
			})
		}
		return nil, false
	})
	return arrival, release
}

// refuse answers each matching request with an error.
func (c *testCompanion) refuse(match func(*computeripcv1.IpcEnvelope) bool) {
	c.onRequest(func(request *computeripcv1.IpcEnvelope) (*computeripcv1.IpcEnvelope, bool) {
		if !match(request) {
			return nil, false
		}
		return companionRefusal(codes.Internal, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_UNSPECIFIED, "test refusal"), true
	})
}

func (c *testCompanion) refuseRelease(refuses bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.refusesRelease = refuses
}

// pauseDuring performs a start or an action of the session "tab", and then the desktop
// loses its authority before the reply leaves. The real companion sends the event first.
// The reply follows it, because the request had its effect.
func (c *testCompanion) pauseDuring(request *computeripcv1.IpcEnvelope, reason leapmuxv1.ComputerBlockedReason) *computeripcv1.IpcEnvelope {
	reply := c.defaultReply(request)
	generation, _ := c.sessionGeneration("tab")
	c.sendAuthority("tab", generation, false, reason)
	return reply
}

// pauseBeforeReply applies pauseDuring to each matching request.
func (c *testCompanion) pauseBeforeReply(match func(*computeripcv1.IpcEnvelope) bool, reason leapmuxv1.ComputerBlockedReason) {
	c.onRequest(func(request *computeripcv1.IpcEnvelope) (*computeripcv1.IpcEnvelope, bool) {
		if !match(request) {
			return nil, false
		}
		return c.pauseDuring(request, reason), true
	})
}

// returnDesktop reports the return of the desktop, if the companion still has the session.
func (c *testCompanion) returnDesktop(t *testing.T, m *Manager, tabID string) {
	t.Helper()
	if generation, exists := c.sessionGeneration(tabID); exists {
		c.sendAuthority(tabID, generation, true, leapmuxv1.ComputerBlockedReason_COMPUTER_BLOCKED_REASON_UNSPECIFIED)
	}
	settle(t, m)
}

func (c *testCompanion) sendAuthority(tabID string, generation uint64, available bool, reason leapmuxv1.ComputerBlockedReason) {
	c.send(&computeripcv1.IpcEnvelope{Body: &computeripcv1.IpcEnvelope_SessionAuthorityEvent{
		SessionAuthorityEvent: &computeripcv1.SessionAuthorityEvent{
			TabId: tabID, SessionGeneration: generation, AuthorityAvailable: available, Reason: reason, Message: "The local user pressed the stop shortcut.",
		},
	}})
}

// pushTestMedia delivers a packet as the present companion does.
func pushTestMedia(m *Manager, tabID string, generation uint64, packet *leapmuxv1.MediaPacket) {
	m.mu.Lock()
	companion := m.companion
	m.mu.Unlock()
	m.handleCompanionEvent(companion, &computeripcv1.IpcEnvelope{Body: &computeripcv1.IpcEnvelope_MediaPacket{
		MediaPacket: &computeripcv1.MediaPacketEvent{TabId: tabID, SessionGeneration: generation, Packet: packet},
	}})
}

func testVideo(seq uint64) *leapmuxv1.MediaPacket {
	return &leapmuxv1.MediaPacket{Packet: &leapmuxv1.MediaPacket_Video{
		Video: &leapmuxv1.MediaVideoFrame{Seq: seq, Keyframe: true, Codec: leapmuxv1.MediaCodec_MEDIA_CODEC_H264},
	}}
}

func await[T any](t *testing.T, ch <-chan T) T {
	t.Helper()
	select {
	case value := <-ch:
		return value
	case <-time.After(testWait):
		require.FailNow(t, "timed out")
		panic("unreachable")
	}
}

// inBackground runs fn and returns a channel with its result.
func inBackground[T any](fn func() T) <-chan T {
	done := make(chan T, 1)
	go func() { done <- fn() }()
	return done
}

const leftButton = leapmuxv1.ComputerMouseButton_COMPUTER_MOUSE_BUTTON_LEFT

func testClick() *leapmuxv1.ComputerAction {
	return computeraction.Click(computeraction.At(1, 2), leftButton, 1)
}

func testPress(key string, modifiers ...leapmuxv1.ComputerModifier) *leapmuxv1.ComputerAction {
	return computeraction.Input(computeraction.Press(key, modifiers...))
}

func testType(text string) *leapmuxv1.ComputerAction {
	return computeraction.Input(computeraction.Type(text))
}

func testMove() *leapmuxv1.ComputerInput { return computeraction.Move(computeraction.At(1, 2)) }

// verbOf returns the word of an action that the companion got.
func verbOf(request *computeripcv1.IpcEnvelope) string {
	return computeraction.Verb(request.GetExecuteAction().GetAction())
}

// sendInput sends input events of the viewer "viewer" to the tab "tab".
func sendInput(t *testing.T, m *Manager, generation uint64, events ...*leapmuxv1.ComputerInput) error {
	t.Helper()
	_, err := m.SendViewerInput(t.Context(), "user-1", &leapmuxv1.SendComputerInputRequest{
		TabId: "tab", ViewerId: "viewer", SessionGeneration: generation, Events: events,
	})
	return err
}

func handOff(t *testing.T, m *Manager, agentID string, generation uint64, reason string) error {
	t.Helper()
	_, err := m.HandOff(t.Context(), Actor{Kind: actorAgent, ID: agentID}, &leapmuxv1.HandOffComputerRequest{TabId: "tab", SessionGeneration: generation, Reason: reason})
	return err
}

// setRecording starts or stops the recording of the tab "tab".
func setRecording(t *testing.T, m *Manager, kind leapmuxv1.ComputerAuditActorKind, id string, generation uint64, active bool) error {
	t.Helper()
	_, err := m.SetRecording(t.Context(), Actor{Kind: kind, ID: id}, &leapmuxv1.SetComputerRecordingRequest{TabId: "tab", SessionGeneration: generation, Active: active})
	return err
}

// startTestRecording starts a recording without the checks of a sender.
func startTestRecording(m *Manager, tabID string, byUser bool, agentTabID string) (string, error) {
	needs := inspection(tabID, 0)
	needs.requireActive = true
	id, _, err := m.startRecording(context.Background(), tabID, byUser, agentTabID, func() (*computerSession, error) { return m.admitLocked(needs) })
	return id, err
}

func openTestSession(t *testing.T, m *Manager, tabID, agentID string) *leapmuxv1.ComputerState {
	t.Helper()
	state, err := m.OpenSession(t.Context(), SessionOptions{TabID: tabID, Mode: modePhysical, BoundAgentID: agentID})
	require.NoError(t, err)
	require.Equal(t, statusActive, state.GetStatus())
	return state
}

func grantControl(t *testing.T, m *Manager, tabID string, controller leapmuxv1.ComputerController, viewerID string) *leapmuxv1.ComputerState {
	t.Helper()
	state, err := m.SetControl(t.Context(), "user-1", &leapmuxv1.SetComputerControlRequest{
		TabId: tabID, Controller: controller, ViewerId: viewerID, SessionGeneration: m.SessionState(tabID).GetSessionGeneration(),
	})
	require.NoError(t, err)
	require.Equal(t, controller, state.GetController())
	return state
}

func enterPrivateEntry(t *testing.T, m *Manager, tabID, viewerID string) *leapmuxv1.ComputerState {
	t.Helper()
	state, err := m.SetControl(t.Context(), "user-1", &leapmuxv1.SetComputerControlRequest{
		TabId: tabID, ViewerId: viewerID, PrivateEntry: true, SessionGeneration: m.SessionState(tabID).GetSessionGeneration(),
	})
	require.NoError(t, err)
	require.True(t, state.GetPrivateEntry())
	return state
}

func openTestWatch(t *testing.T, m *Manager, tabID, viewerID string, config *leapmuxv1.MediaStreamConfig) *Watcher {
	t.Helper()
	w, err := m.Watch(t.Context(), &leapmuxv1.WatchComputerRequest{TabId: tabID, ViewerId: viewerID, Config: config}, true)
	require.NoError(t, err)
	t.Cleanup(w.Close)
	return w
}

func pauseByStopShortcut(t *testing.T, m *Manager, c *testCompanion, tabID string) *leapmuxv1.ComputerState {
	t.Helper()
	generation, exists := c.sessionGeneration(tabID)
	require.True(t, exists)
	c.sendAuthority(tabID, generation, false, leapmuxv1.ComputerBlockedReason_COMPUTER_BLOCKED_REASON_LOCAL_KILL_SWITCH)
	require.Eventually(t, func() bool { return m.SessionState(tabID).GetStatus() == statusAwaitingHandback }, testWait, time.Millisecond)
	c.sendAuthority(tabID, generation, true, leapmuxv1.ComputerBlockedReason_COMPUTER_BLOCKED_REASON_UNSPECIFIED)
	require.Eventually(t, func() bool {
		m.mu.Lock()
		defer m.mu.Unlock()
		return m.sessions[tabID].authorityAvailable
	}, testWait, time.Millisecond)
	return m.SessionState(tabID)
}

func handBack(t *testing.T, m *Manager, tabID string, controller leapmuxv1.ComputerController, viewerID string) (*leapmuxv1.ComputerState, error) {
	t.Helper()
	return m.SetControl(t.Context(), "user-1", &leapmuxv1.SetComputerControlRequest{
		TabId: tabID, Controller: controller, ViewerId: viewerID, ExplicitHandback: true,
		SessionGeneration: m.SessionState(tabID).GetSessionGeneration(),
	})
}

// presentCompanion returns the connection of the companion that the Worker uses now.
func presentCompanion(m *Manager) *companionConn {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.companion
}

func requireReason(t *testing.T, err error, reason leapmuxv1.RpcErrorReason) {
	t.Helper()
	var domain *DomainError
	require.ErrorAs(t, err, &domain)
	require.Equal(t, reason, domain.Reason, "%s", domain.Message)
}

func auditDetails(t *testing.T, m *Manager) string {
	t.Helper()
	entries, err := m.ListAuditLog(t.Context(), 100, 0, nil)
	require.NoError(t, err)
	var lines []string
	for _, entry := range entries {
		lines = append(lines, entry.GetActorKind().String()+" "+entry.GetActorId()+" "+entry.GetDetail())
	}
	return strings.Join(lines, "\n")
}
