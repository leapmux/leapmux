package service

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"

	computeripcv1 "github.com/leapmux/leapmux/generated/proto/leapmux/computer_ipc/v1"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/authscope"
	"github.com/leapmux/leapmux/internal/computeraction"
	"github.com/leapmux/leapmux/internal/util/sqltime"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/leapmux/leapmux/internal/worker/channel"
	"github.com/leapmux/leapmux/internal/worker/computer"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/leapmux/leapmux/internal/worker/mediarecord"
	"github.com/leapmux/leapmux/locallisten"
	"github.com/leapmux/leapmux/locallisten/locallistentest"
)

type fakeServiceCompanion struct {
	// recorder is the store that the manager of the test uses.
	recorder           *mediarecord.Recorder
	mu                 sync.Mutex
	writeMu            sync.Mutex
	focusedApp         string
	focusedTitle       string
	switchOnAct        bool
	nextApp            string
	nextTitle          string
	executed           []*leapmuxv1.ComputerAction
	startedGenerations []uint64
	stoppedGenerations []uint64
	refuseStop         bool
	// intercept, when it is set, sees each request before its reply. When it returns
	// true, it owns the reply and must call it later.
	intercept func(request *computeripcv1.IpcEnvelope, reply func()) bool
	// inspections are the replies for a query, by its name. Without an entry, a reply is
	// empty, and the list of windows holds the focused one.
	inspections  map[string]*leapmuxv1.InspectComputerResponse
	inspected    []*leapmuxv1.InspectComputerRequest
	pick         *leapmuxv1.ComputerPick
	availability *leapmuxv1.ComputerAvailability
	conn         net.Conn
	// disconnected closes when the Worker ends the connection.
	disconnected chan struct{}
}

// interceptRequests replaces the hook of the companion.
func (f *fakeServiceCompanion) interceptRequests(hook func(request *computeripcv1.IpcEnvelope, reply func()) bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.intercept = hook
}

// holdReplies holds the reply of each request that matches, and returns a channel that
// gets one value for each of them. release lets all replies through, also later ones.
func (f *fakeServiceCompanion) holdReplies(matches func(request *computeripcv1.IpcEnvelope) bool) (held <-chan struct{}, release func()) {
	arrived, open := make(chan struct{}, 16), make(chan struct{})
	f.interceptRequests(func(request *computeripcv1.IpcEnvelope, reply func()) bool {
		if !matches(request) {
			return false
		}
		arrived <- struct{}{}
		go func() {
			<-open
			reply()
		}()
		return true
	})
	return arrived, sync.OnceFunc(func() { close(open) })
}

func (f *fakeServiceCompanion) setInspection(query string, reply *leapmuxv1.InspectComputerResponse) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.inspections == nil {
		f.inspections = make(map[string]*leapmuxv1.InspectComputerResponse)
	}
	f.inspections[query] = reply
}

// computerQuery is a request with one query of a desktop, without a parameter.
func computerQuery(tabID, query string) *leapmuxv1.InspectComputerRequest {
	req := &leapmuxv1.InspectComputerRequest{TabId: tabID}
	selectComputerField(req, query)
	return req
}

// selectComputerField sets one field of a oneof to an empty value.
func selectComputerField(message proto.Message, name string) {
	reflected := message.ProtoReflect()
	field := reflected.Descriptor().Fields().ByName(protoreflect.Name(name))
	reflected.Set(field, reflected.NewField(field))
}

func computerQueryName(req *leapmuxv1.InspectComputerRequest) string {
	reflected := req.ProtoReflect()
	return string(reflected.WhichOneof(reflected.Descriptor().Oneofs().ByName("query")).Name())
}

func computerClick(x, y float64) *leapmuxv1.ComputerAction {
	return computeraction.Click(computeraction.At(x, y), leapmuxv1.ComputerMouseButton_COMPUTER_MOUSE_BUTTON_LEFT, 1)
}

// recordComputer starts or stops the recording of a tab.
func recordComputer(td *testServiceDispatcher, svc *Service, caller channel.Caller, tabID string, active bool) *testResponseWriter {
	return callComputer(td, caller, leapmuxv1connect.WorkerComputerServiceSetComputerRecordingProcedure, &leapmuxv1.SetComputerRecordingRequest{
		TabId: tabID, SessionGeneration: svc.Computer.SessionState(tabID).GetSessionGeneration(), Active: active,
	})
}

func (f *fakeServiceCompanion) inspectRequests() []*leapmuxv1.InspectComputerRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.inspected)
}

func (f *fakeServiceCompanion) startCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.startedGenerations)
}

func writeCompIPC(w io.Writer, env *computeripcv1.IpcEnvelope) error {
	raw, err := proto.Marshal(env)
	if err != nil {
		return err
	}
	var hdr [4]byte
	binary.BigEndian.PutUint32(hdr[:], uint32(len(raw)))
	if _, err := w.Write(hdr[:]); err != nil {
		return err
	}
	_, err = w.Write(raw)
	return err
}

func readCompIPC(r io.Reader) (*computeripcv1.IpcEnvelope, error) {
	var hdr [4]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return nil, err
	}
	buf := make([]byte, binary.BigEndian.Uint32(hdr[:]))
	if _, err := io.ReadFull(r, buf); err != nil {
		return nil, err
	}
	var env computeripcv1.IpcEnvelope
	if err := proto.Unmarshal(buf, &env); err != nil {
		return nil, err
	}
	return &env, nil
}

func setupComputerServiceTest(t *testing.T, connectCompanion bool) (*Service, *testServiceDispatcher, *fakeServiceCompanion) {
	t.Helper()
	svc, td, _ := setupTestService(t)
	return svc, td, installTestComputerManager(t, svc, connectCompanion)
}

// setTestComputerPolicy stores a policy and makes the manager read it, as the
// `leapmux daemon worker computer enable` and `disable` commands do.
func setTestComputerPolicy(t *testing.T, svc *Service, mode leapmuxv1.ComputerPolicyMode) {
	t.Helper()
	_, err := svc.Queries.UpsertComputerLocalOptIn(t.Context(), db.UpsertComputerLocalOptInParams{
		LocalOptInCeiling: mode, PolicyMode: mode, UpdatedAt: sqltime.NewSQLiteTime(svc.Clock.Now()),
	})
	require.NoError(t, err)
	_, _, err = svc.Computer.ReloadPolicy(t.Context())
	require.NoError(t, err)
}

func installTestComputerManager(t *testing.T, svc *Service, connectCompanion bool) *fakeServiceCompanion {
	t.Helper()
	return installTestComputerManagerWith(t, svc, connectCompanion, &leapmuxv1.ComputerAvailability{
		Os:                     runtime.GOOS,
		CompanionInstalled:     true,
		CompanionConnected:     true,
		ScreenRecordingGranted: true,
		AccessibilityGranted:   true,
		HwEncoders:             []string{"test-h264"},
	})
}

func installTestComputerManagerWith(t *testing.T, svc *Service, connectCompanion bool, availability *leapmuxv1.ComputerAvailability) *fakeServiceCompanion {
	t.Helper()
	sockURL := locallistentest.UniqueListenURL(t, "comp-svc")
	dataDir := t.TempDir()
	recorder := mediarecord.NewRecorder(mediarecord.Config{RootDir: filepath.Join(dataDir, "recordings"), Clock: svc.Clock})
	require.NoError(t, svc.StartComputerManager(computer.ManagerConfig{
		DataDir: dataDir, SocketURL: sockURL, Recorder: recorder,
		OpenH264InstallDir: filepath.Join(dataDir, "openh264"),
		BaseAvailability:   &leapmuxv1.ComputerAvailability{Os: runtime.GOOS},
	}))
	manager := svc.Computer
	t.Cleanup(func() { manager.ShutdownWithin(9 * time.Second) })
	setTestComputerPolicy(t, svc, leapmuxv1.ComputerPolicyMode_COMPUTER_POLICY_MODE_CONTROL)

	var fake *fakeServiceCompanion
	if connectCompanion {
		dial, err := locallisten.Dialer(sockURL)
		require.NoError(t, err)
		conn, err := dial(t.Context())
		require.NoError(t, err)
		t.Cleanup(func() { _ = conn.Close() })

		require.NoError(t, writeCompIPC(conn, &computeripcv1.IpcEnvelope{
			RequestId: 1,
			Body: &computeripcv1.IpcEnvelope_CompanionHello{
				CompanionHello: &computeripcv1.CompanionHello{
					Version:      "test",
					Availability: availability,
				},
			},
		}))
		ack, err := readCompIPC(conn)
		require.NoError(t, err)
		require.NotNil(t, ack.GetWorkerHelloAck())

		fake = &fakeServiceCompanion{
			focusedApp:   "AppA",
			focusedTitle: "DocA",
			availability: availability,
			conn:         conn,
			disconnected: make(chan struct{}),
			recorder:     recorder,
		}
		go fake.serve()
	}
	return fake
}

func (f *fakeServiceCompanion) write(env *computeripcv1.IpcEnvelope) error {
	f.writeMu.Lock()
	defer f.writeMu.Unlock()
	return writeCompIPC(f.conn, env)
}

// serve answers one request at a time, as the companion does.
func (f *fakeServiceCompanion) serve() {
	defer close(f.disconnected)
	for {
		env, err := readCompIPC(f.conn)
		if err != nil {
			return
		}
		if env.GetRequestId() == 0 {
			continue
		}
		answer := f.answer(env)
		if answer == nil {
			continue
		}
		answer.RequestId = env.GetRequestId()
		reply := func() { _ = f.write(answer) }
		f.mu.Lock()
		intercept := f.intercept
		f.mu.Unlock()
		if intercept == nil || !intercept(env, reply) {
			reply()
		}
	}
}

func (f *fakeServiceCompanion) answer(env *computeripcv1.IpcEnvelope) *computeripcv1.IpcEnvelope {
	f.mu.Lock()
	defer f.mu.Unlock()
	switch b := env.GetBody().(type) {
	case *computeripcv1.IpcEnvelope_GetAvailability:
		return &computeripcv1.IpcEnvelope{Body: &computeripcv1.IpcEnvelope_GetAvailabilityResp{
			GetAvailabilityResp: &computeripcv1.GetAvailabilityResponse{Availability: f.availability},
		}}
	case *computeripcv1.IpcEnvelope_StartSession:
		f.startedGenerations = append(f.startedGenerations, b.StartSession.GetSessionGeneration())
		return &computeripcv1.IpcEnvelope{Body: &computeripcv1.IpcEnvelope_StartSessionResp{
			StartSessionResp: &computeripcv1.StartSessionResponse{
				SessionGeneration: b.StartSession.GetSessionGeneration(),
				ActiveDisplayId:   "fake-1",
				Displays: []*leapmuxv1.ComputerDisplay{{
					DisplayId:      "fake-1",
					Name:           "Fake Display",
					Primary:        true,
					PhysicalWidth:  1280,
					PhysicalHeight: 720,
					LogicalWidth:   1280,
					LogicalHeight:  720,
					ScaleFactor:    1,
				}},
			},
		}}
	case *computeripcv1.IpcEnvelope_StopSession:
		f.stoppedGenerations = append(f.stoppedGenerations, b.StopSession.GetSessionGeneration())
		if f.refuseStop {
			return &computeripcv1.IpcEnvelope{Body: &computeripcv1.IpcEnvelope_ErrorResp{ErrorResp: &computeripcv1.IpcErrorResponse{
				Code: int32(codes.FailedPrecondition), Message: "fake companion refused to stop",
			}}}
		}
		return &computeripcv1.IpcEnvelope{Body: &computeripcv1.IpcEnvelope_StopSessionResp{StopSessionResp: &computeripcv1.StopSessionResponse{}}}
	case *computeripcv1.IpcEnvelope_ReleaseHeldInputs:
		return &computeripcv1.IpcEnvelope{Body: &computeripcv1.IpcEnvelope_ReleaseHeldInputsResp{
			ReleaseHeldInputsResp: &computeripcv1.ReleaseHeldInputsResponse{HeldInputsReleased: true},
		}}
	case *computeripcv1.IpcEnvelope_StartRecordingEncoder:
		return &computeripcv1.IpcEnvelope{Body: &computeripcv1.IpcEnvelope_StartRecordingEncoderResp{StartRecordingEncoderResp: &computeripcv1.StartRecordingEncoderResponse{}}}
	case *computeripcv1.IpcEnvelope_StopRecordingEncoder:
		return &computeripcv1.IpcEnvelope{Body: &computeripcv1.IpcEnvelope_StopRecordingEncoderResp{StopRecordingEncoderResp: &computeripcv1.StopRecordingEncoderResponse{}}}
	case *computeripcv1.IpcEnvelope_UpdateStreamConfig:
		return &computeripcv1.IpcEnvelope{Body: &computeripcv1.IpcEnvelope_UpdateStreamConfigResp{UpdateStreamConfigResp: &computeripcv1.UpdateStreamConfigResponse{}}}
	case *computeripcv1.IpcEnvelope_UpdatePolicy:
		return &computeripcv1.IpcEnvelope{Body: &computeripcv1.IpcEnvelope_UpdatePolicyResp{UpdatePolicyResp: &computeripcv1.UpdatePolicyResponse{}}}
	case *computeripcv1.IpcEnvelope_HitTest:
		return &computeripcv1.IpcEnvelope{Body: &computeripcv1.IpcEnvelope_HitTestResp{HitTestResp: &computeripcv1.HitTestResponse{Pick: proto.CloneOf(f.pick)}}}
	case *computeripcv1.IpcEnvelope_Inspect:
		f.inspected = append(f.inspected, proto.CloneOf(b.Inspect.GetReq()))
		query := computerQueryName(b.Inspect.GetReq())
		resp := proto.CloneOf(f.inspections[query])
		if resp == nil {
			resp = &leapmuxv1.InspectComputerResponse{}
			selectComputerField(resp, query)
			if windows := resp.GetWindows(); windows != nil {
				windows.Windows = []*leapmuxv1.ComputerWindow{{AppId: f.focusedApp, AppName: f.focusedApp, Title: f.focusedTitle, Focused: true}}
			}
		}
		resp.SessionGeneration = b.Inspect.GetSessionGeneration()
		return &computeripcv1.IpcEnvelope{Body: &computeripcv1.IpcEnvelope_InspectResp{InspectResp: &computeripcv1.InspectResponse{Resp: resp}}}
	case *computeripcv1.IpcEnvelope_ExecuteAction:
		// The companion compares the focused window directly before it acts.
		contains := func(text, part string) bool { return strings.Contains(strings.ToLower(text), strings.ToLower(part)) }
		if action := b.ExecuteAction.GetAction(); !contains(f.focusedApp, action.GetExpectApp()) || !contains(f.focusedTitle, action.GetExpectWindow()) {
			return &computeripcv1.IpcEnvelope{Body: &computeripcv1.IpcEnvelope_ErrorResp{ErrorResp: &computeripcv1.IpcErrorResponse{
				Code: int32(codes.FailedPrecondition), Reason: leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_COMPUTER_EXPECTATION_MISMATCH,
				Message: "the focused window does not match",
			}}}
		}
		f.executed = append(f.executed, proto.CloneOf(b.ExecuteAction.GetAction()))
		if f.switchOnAct {
			f.focusedApp = f.nextApp
			f.focusedTitle = f.nextTitle
			f.switchOnAct = false
		}
		return &computeripcv1.IpcEnvelope{Body: &computeripcv1.IpcEnvelope_ExecuteActionResp{
			ExecuteActionResp: &computeripcv1.ExecuteActionResponse{
				Effect: &leapmuxv1.ComputerActionEffect{
					Status: leapmuxv1.ComputerActionEffectStatus_COMPUTER_ACTION_EFFECT_STATUS_CONFIRMED,
				},
			},
		}}
	default:
		return nil
	}
}

func seedOwnedComputerAgent(t *testing.T, svc *Service, ownerUserID, agentID string, closed, archived bool) {
	t.Helper()
	ctx := t.Context()
	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
		ID:            agentID,
		WorkingDir:    t.TempDir(),
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
	}))
	if ownerUserID != "" {
		sum := sha256.Sum256([]byte(agentID))
		require.NoError(t, svc.Queries.InsertTabCreation(ctx, db.InsertTabCreationParams{
			UserID:             ownerUserID,
			WorkerID:           svc.WorkerID,
			TabID:              agentID,
			TabType:            int64(leapmuxv1.TabType_TAB_TYPE_AGENT),
			RequestHash:        sum[:],
			RequestPayload:     []byte{},
			PublicationPayload: []byte{},
			RuntimePayload:     []byte{},
			PublicationResult:  []byte{},
			State:              creationCommitted,
		}))
	}
	if closed {
		_, err := svc.Queries.CloseAgent(ctx, agentID)
		require.NoError(t, err)
	}
	if archived {
		_, err := svc.Queries.SetAgentWorkspaceArchived(ctx, db.SetAgentWorkspaceArchivedParams{
			WorkspaceArchived: true,
			ID:                agentID,
		})
		require.NoError(t, err)
	}
}

func registerTestComputerTab(t *testing.T, svc *Service, tabID, boundAgentID string) {
	t.Helper()
	registerComputerTabInMode(t, svc, tabID, physicalMode, boundAgentID)
}

func computerDirectCaller() channel.Caller {
	scopes, err := authscope.New(
		leapmuxv1.Scope_SCOPE_WORKER_READ,
		leapmuxv1.Scope_SCOPE_WORKSPACE_READ,
		leapmuxv1.Scope_SCOPE_WORKSPACE_WRITE,
		leapmuxv1.Scope_SCOPE_COMPUTER_READ,
		leapmuxv1.Scope_SCOPE_COMPUTER_WRITE,
		leapmuxv1.Scope_SCOPE_COMPUTER_ADMIN,
	)
	if err != nil {
		panic(err)
	}
	c := channel.LocalAgentCaller(userid.MustNew("user-1"))
	c.Scopes = scopes
	return c
}

func computerAgentCaller(sourceTabID string) channel.Caller {
	scopes, err := authscope.New(
		leapmuxv1.Scope_SCOPE_WORKER_READ,
		leapmuxv1.Scope_SCOPE_WORKSPACE_READ,
		leapmuxv1.Scope_SCOPE_WORKSPACE_WRITE,
		leapmuxv1.Scope_SCOPE_COMPUTER_READ,
		leapmuxv1.Scope_SCOPE_COMPUTER_WRITE,
	)
	if err != nil {
		panic(err)
	}
	c := channel.LocalIPCCaller(userid.MustNew("user-1"))
	c.SourceTabID = sourceTabID
	c.SourceTabType = leapmuxv1.TabType_TAB_TYPE_AGENT
	if sourceTabID != "" {
		c.Agents = []channel.CallingAgent{{ID: sourceTabID}}
	}
	c.Scopes = scopes
	return c
}

func dispatchComputerCtx(ctx context.Context, d testRPCDispatcher, caller channel.Caller, proc string, req proto.Message, w *testResponseWriter) {
	payload, err := proto.Marshal(req)
	if err != nil {
		panic(err)
	}
	dispatchTestRequest(d, ctx, caller, &leapmuxv1.InnerRpcRequest{Method: proc, Payload: payload}, w)
}

// TestComputer_MutationsRequireNonzeroCurrentGeneration reproduces the defect where
// SetControl, Act, and SendViewerInput accepted session_generation == 0.
func TestComputer_MutationsRequireNonzeroCurrentGeneration(t *testing.T) {
	t.Parallel()
	svc, td, _ := setupComputerServiceTest(t, true)
	seedOwnedComputerAgent(t, svc, "user-1", "agent-1", false, false)
	registerTestComputerTab(t, svc, "comp-gen", "agent-1")

	// Watch with expected_session_generation == 0 MUST work for state synchronization.
	watchW := newTestWriter()
	watchCtx, cancelWatch := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		defer close(done)
		dispatchComputerCtx(watchCtx, td, computerDirectCaller(), leapmuxv1connect.WorkerComputerServiceWatchComputerProcedure, &leapmuxv1.WatchComputerRequest{
			TabId:                     "comp-gen",
			ViewerId:                  "viewer-1",
			ExpectedSessionGeneration: 0,
		}, watchW)
	}()
	defer func() {
		cancelWatch()
		<-done
	}()
	testutil.RequireEventuallyWallClock(t, func() bool { return len(watchW.streamsSnapshot()) >= 1 })
	var firstEv leapmuxv1.ComputerEvent
	require.NoError(t, proto.Unmarshal(watchW.streamsSnapshot()[0].GetPayload(), &firstEv))
	gen := firstEv.GetState().GetSessionGeneration()
	require.NotZero(t, gen)
	cancelWatch()
	<-done

	// SetComputerControl with generation == 0 MUST fail with COMPUTER_GENERATION_STALE.
	w := newTestWriter()
	dispatchWithCaller(td, computerDirectCaller(), leapmuxv1connect.WorkerComputerServiceSetComputerControlProcedure, &leapmuxv1.SetComputerControlRequest{
		TabId:             "comp-gen",
		Controller:        leapmuxv1.ComputerController_COMPUTER_CONTROLLER_VIEWER,
		ViewerId:          "viewer-1",
		SessionGeneration: 0,
	}, w)
	require.Len(t, w.errors, 1, "SetComputerControl with generation 0 must be refused")
	assert.Equal(t, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_COMPUTER_GENERATION_STALE, w.errors[0].reason)

	// Grant VIEWER control at current nonzero generation.
	w = newTestWriter()
	dispatchWithCaller(td, computerDirectCaller(), leapmuxv1connect.WorkerComputerServiceSetComputerControlProcedure, &leapmuxv1.SetComputerControlRequest{
		TabId:             "comp-gen",
		Controller:        leapmuxv1.ComputerController_COMPUTER_CONTROLLER_VIEWER,
		ViewerId:          "viewer-1",
		SessionGeneration: gen,
	}, w)
	require.Empty(t, w.errors)

	// SendComputerInput with generation == 0 MUST fail with COMPUTER_GENERATION_STALE.
	w = newTestWriter()
	dispatchWithCaller(td, computerDirectCaller(), leapmuxv1connect.WorkerComputerServiceSendComputerInputProcedure, &leapmuxv1.SendComputerInputRequest{
		TabId:             "comp-gen",
		ViewerId:          "viewer-1",
		SessionGeneration: 0,
		Events:            []*leapmuxv1.ComputerInput{computeraction.Move(computeraction.At(10, 10))},
	}, w)
	require.Len(t, w.errors, 1, "SendComputerInput with generation 0 must be refused")
	assert.Equal(t, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_COMPUTER_GENERATION_STALE, w.errors[0].reason)

	// Grant AGENT control at current nonzero generation.
	w = newTestWriter()
	dispatchWithCaller(td, computerDirectCaller(), leapmuxv1connect.WorkerComputerServiceSetComputerControlProcedure, &leapmuxv1.SetComputerControlRequest{
		TabId:             "comp-gen",
		Controller:        leapmuxv1.ComputerController_COMPUTER_CONTROLLER_AGENT,
		SessionGeneration: gen,
	}, w)
	require.Empty(t, w.errors)

	// ActOnComputer with generation == 0 MUST fail with COMPUTER_GENERATION_STALE.
	w = newTestWriter()
	dispatchWithCaller(td, computerAgentCaller("agent-1"), leapmuxv1connect.WorkerComputerServiceActOnComputerProcedure, &leapmuxv1.ActOnComputerRequest{
		TabId:             "comp-gen",
		SessionGeneration: 0,
		Actions:           []*leapmuxv1.ComputerAction{computerClick(5, 5)},
	}, w)
	require.Len(t, w.errors, 1, "ActOnComputer with generation 0 must be refused")
	assert.Equal(t, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_COMPUTER_GENERATION_STALE, w.errors[0].reason)
}

// A read of a tab in an archived workspace must not start a session.
func TestComputer_ArchivedWorkspaceReadDoesNotStartSession(t *testing.T) {
	t.Parallel()
	svc, td, _ := setupComputerServiceTest(t, true)
	registerTestComputerTab(t, svc, "comp-arch", "")

	applyArchive(t, svc, leapmuxv1.WorkspaceArchiveState_WORKSPACE_ARCHIVE_STATE_ARCHIVED,
		&leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_COMPUTER, TabId: "comp-arch"})
	require.Nil(t, svc.Computer.SessionState("comp-arch"))

	w := newTestWriter()
	dispatchWithCaller(td, computerDirectCaller(), leapmuxv1connect.WorkerComputerServiceInspectComputerProcedure, computerQuery("comp-arch", "windows"), w)
	require.Len(t, w.errors, 1, "InspectComputer on archived workspace must be refused")
	assert.Equal(t, int32(codes.FailedPrecondition), w.errors[0].code)
	assert.Nil(t, svc.Computer.SessionState("comp-arch"), "archived workspace read must never start a session")
}

// TestComputer_BindingAndDelegatedActorSecurity covers empty/unrelated delegated actors,
// unowned/inactive binding targets, and DB failure rollback safety in RebindComputerTab.
func TestComputer_BindingAndDelegatedActorSecurity(t *testing.T) {
	t.Parallel()
	svc, td, _ := setupComputerServiceTest(t, true)
	seedOwnedComputerAgent(t, svc, "user-1", "agent-1", false, false)
	seedOwnedComputerAgent(t, svc, "user-1", "agent-2", false, false)
	seedOwnedComputerAgent(t, svc, "user-1", "agent-closed", true, false)
	seedOwnedComputerAgent(t, svc, "user-1", "agent-archived", false, true)
	seedOwnedComputerAgent(t, svc, "user-2", "agent-foreign", false, false)
	seedOwnedComputerAgent(t, svc, "", "agent-unowned", false, false)

	registerTestComputerTab(t, svc, "comp-bound", "agent-1")
	state, err := svc.Computer.OpenSession(t.Context(), computer.SessionOptions{TabID: "comp-bound", Mode: leapmuxv1.ComputerSessionMode_COMPUTER_SESSION_MODE_PHYSICAL, DisplayID: "fake-1", BoundAgentID: "agent-1"})
	require.NoError(t, err)
	gen := state.GetSessionGeneration()

	// Grant AGENT control to agent-1.
	w := newTestWriter()
	dispatchWithCaller(td, computerDirectCaller(), leapmuxv1connect.WorkerComputerServiceSetComputerControlProcedure, &leapmuxv1.SetComputerControlRequest{
		TabId:             "comp-bound",
		Controller:        leapmuxv1.ComputerController_COMPUTER_CONTROLLER_AGENT,
		SessionGeneration: gen,
	}, w)
	require.Empty(t, w.errors)

	// Empty SourceTabID delegated caller MUST NOT bypass boundAgentID.
	w = newTestWriter()
	dispatchWithCaller(td, computerAgentCaller(""), leapmuxv1connect.WorkerComputerServiceActOnComputerProcedure, &leapmuxv1.ActOnComputerRequest{
		TabId:             "comp-bound",
		SessionGeneration: gen,
		Actions:           []*leapmuxv1.ComputerAction{computerClick(1, 1)},
	}, w)
	require.Len(t, w.errors, 1, "empty delegated SourceTabID must be refused")
	assert.Equal(t, int32(codes.PermissionDenied), w.errors[0].code)

	// Unrelated delegated caller MUST be refused.
	w = newTestWriter()
	dispatchWithCaller(td, computerAgentCaller("agent-2"), leapmuxv1connect.WorkerComputerServiceActOnComputerProcedure, &leapmuxv1.ActOnComputerRequest{
		TabId:             "comp-bound",
		SessionGeneration: gen,
		Actions:           []*leapmuxv1.ComputerAction{computerClick(1, 1)},
	}, w)
	require.Len(t, w.errors, 1, "unrelated delegated agent must be refused")
	assert.Equal(t, int32(codes.PermissionDenied), w.errors[0].code)

	// Binding cannot target nonexistent, closed, archived, foreign, or unowned agents.
	svc.SetRegisteredBy(userid.MustNew("user-1"))
	require.Error(t, svc.checkComputerBinding(t.Context(), svc.Queries, userid.UserID{}, "agent-1"),
		"checkComputerBinding must refuse a zero owner")
	require.Error(t, svc.checkComputerBinding(t.Context(), svc.Queries, userid.MustNew("user-2"), "agent-1"),
		"checkComputerBinding must refuse a caller who does not own the Worker")
	for _, badTarget := range []string{"agent-missing", "agent-closed", "agent-archived", "agent-foreign", "agent-unowned"} {
		w = newTestWriter()
		dispatchWithCaller(td, computerDirectCaller(), leapmuxv1connect.WorkerComputerServiceBindComputerTabProcedure, &leapmuxv1.BindComputerTabRequest{
			TabId:        "comp-bound",
			BoundAgentId: badTarget,
		}, w)
		require.Len(t, w.errors, 1, "binding to %s must be refused", badTarget)
	}

	// Database failure in RebindComputerTab MUST NEVER leave a new live binding.
	_, err = svc.DB.ExecContext(t.Context(), `
		CREATE TRIGGER fail_computer_rebind_update
		BEFORE UPDATE ON worker_tab_payloads
		WHEN NEW.tab_id = 'comp-bound'
		BEGIN
			SELECT RAISE(ABORT, 'injected db failure');
		END;
	`)
	require.NoError(t, err)
	_, err = svc.RebindComputerTab(t.Context(), computerDirectCaller(), "comp-bound", "agent-2")
	require.Error(t, err, "RebindComputerTab must return DB error when trigger aborts")
	assert.Equal(t, "agent-1", svc.Computer.SessionState("comp-bound").GetBoundAgentId(),
		"DB failure in RebindComputerTab must never leave a new live binding")
}

// TestComputer_ActVerifiesExpectAppWindowPerActionAfterFocusChange reproduces the defect
// where --expect-app/--expect-window was verified only before the batch instead of before each action.
func TestComputer_ActVerifiesExpectAppWindowPerActionAfterFocusChange(t *testing.T) {
	t.Parallel()
	svc, td, fake := setupComputerServiceTest(t, true)
	seedOwnedComputerAgent(t, svc, "user-1", "agent-1", false, false)
	registerTestComputerTab(t, svc, "comp-expect", "agent-1")

	state, err := svc.Computer.OpenSession(t.Context(), computer.SessionOptions{TabID: "comp-expect", Mode: leapmuxv1.ComputerSessionMode_COMPUTER_SESSION_MODE_PHYSICAL, DisplayID: "fake-1", BoundAgentID: "agent-1"})
	require.NoError(t, err)
	gen := state.GetSessionGeneration()

	w := newTestWriter()
	dispatchWithCaller(td, computerDirectCaller(), leapmuxv1connect.WorkerComputerServiceSetComputerControlProcedure, &leapmuxv1.SetComputerControlRequest{
		TabId:             "comp-expect",
		Controller:        leapmuxv1.ComputerController_COMPUTER_CONTROLLER_AGENT,
		SessionGeneration: gen,
	}, w)
	require.Empty(t, w.errors)

	// Action 1 switches focus from AppA/DocA to AppB/OtherWin.
	fake.mu.Lock()
	fake.switchOnAct = true
	fake.nextApp = "AppB"
	fake.nextTitle = "OtherWin"
	fake.mu.Unlock()

	click, secret := computerClick(10, 10), computeraction.Input(computeraction.Type("secret-on-wrong-app"))
	for _, action := range []*leapmuxv1.ComputerAction{click, secret} {
		action.ExpectApp, action.ExpectWindow = "AppA", "DocA"
	}
	w = newTestWriter()
	dispatchWithCaller(td, computerAgentCaller("agent-1"), leapmuxv1connect.WorkerComputerServiceActOnComputerProcedure, &leapmuxv1.ActOnComputerRequest{
		TabId:             "comp-expect",
		SessionGeneration: gen,
		StopOnError:       true,
		Actions:           []*leapmuxv1.ComputerAction{click, secret},
	}, w)
	require.Len(t, w.errors, 1, "action 2 must fail expectation check after action 1 changed focus")
	assert.Equal(t, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_COMPUTER_EXPECTATION_MISMATCH, w.errors[0].reason)

	fake.mu.Lock()
	executedCount := len(fake.executed)
	fake.mu.Unlock()
	assert.Equal(t, 1, executedCount, "action 2 must not run after the focus changed")
}

// The check of the controller comes after the check of the pause, and a recording needs no
// control. So each refusal states its own reason.
func TestComputer_ActRefusedWhileLocalOrPaused(t *testing.T) {
	t.Parallel()
	svc, td, fake := setupComputerServiceTest(t, true)
	seedOwnedComputerAgent(t, svc, "user-1", "agent-1", false, false)
	registerTestComputerTab(t, svc, "comp-local", "agent-1")
	state := ensureComputer(t, svc, "comp-local", physicalMode, "agent-1")
	require.Equal(t, localController, state.GetController())

	click := func(caller channel.Caller) *testResponseWriter {
		return callComputer(td, caller, actOnComputer, &leapmuxv1.ActOnComputerRequest{
			TabId:             "comp-local",
			SessionGeneration: svc.Computer.SessionState("comp-local").GetSessionGeneration(),
			Actions:           []*leapmuxv1.ComputerAction{computerClick(10, 10)},
		})
	}
	requireRefusal := func(w *testResponseWriter, kind string, reason leapmuxv1.RpcErrorReason) {
		t.Helper()
		rejections := w.rejections()
		require.Len(t, rejections, 1, kind)
		assert.Equal(t, reason, rejections[0].reason, "%s: %s", kind, rejections[0].message)
	}
	user, agent := computerDirectCaller(), computerAgentCaller("agent-1")

	// Nobody took control, so the person at the desktop has it.
	requireRefusal(click(user), "click", leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_COMPUTER_LEASE_HELD)
	requireRefusal(click(agent), "click", leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_COMPUTER_LEASE_HELD)

	// The local user pressed the stop shortcut. The session stays paused until a user hands it back.
	loseComputerAuthority(t, svc, fake, "comp-local")
	for _, caller := range []channel.Caller{user, agent} {
		requireRefusal(click(caller), "click", leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_COMPUTER_AWAITING_HANDBACK)
		requireRefusal(recordComputer(td, svc, caller, "comp-local", true), "recording", leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_COMPUTER_AWAITING_HANDBACK)
	}
	assert.Empty(t, fake.recorder.List(mediarecord.ComputerKind, "comp-local"))
	fake.mu.Lock()
	defer fake.mu.Unlock()
	assert.Empty(t, fake.executed)
}

// The choice of another agent is no pause. The view of the user continues, the old agent ends
// at once, and the new one of a physical desktop waits for the user.
func TestAnotherAgentOfAComputerTabContinuesTheSession(t *testing.T) {
	t.Parallel()
	const tabID = "comp-rebind"
	svc, td, fake := setupComputerServiceTest(t, true)
	user, oldAgent, newAgent := computerDirectCaller(), computerAgentCaller("agent-1"), computerAgentCaller("agent-2")
	seedOwnedComputerAgent(t, svc, "user-1", "agent-1", false, false)
	seedOwnedComputerAgent(t, svc, "user-1", "agent-2", false, false)
	registerTestComputerTab(t, svc, tabID, "agent-1")
	generation := ensureComputer(t, svc, tabID, physicalMode, "agent-1").GetSessionGeneration()
	click := func(caller channel.Caller, x ...float64) *testResponseWriter {
		request := &leapmuxv1.ActOnComputerRequest{TabId: tabID, SessionGeneration: generation}
		for _, x := range x {
			request.Actions = append(request.Actions, computerClick(x, x))
		}
		return callComputer(td, caller, actOnComputer, request)
	}
	giveAgentControl := func(caller channel.Caller, generation uint64) *testResponseWriter {
		return callComputer(td, caller, setComputerControl, &leapmuxv1.SetComputerControlRequest{TabId: tabID, Controller: agentController, SessionGeneration: generation})
	}
	decodeComputerResponse(t, giveAgentControl(user, generation), &leapmuxv1.ComputerState{})
	decodeComputerResponse(t, click(oldAgent, 20), &leapmuxv1.ActOnComputerResponse{})
	watcher, err := svc.Computer.Watch(t.Context(), &leapmuxv1.WatchComputerRequest{TabId: tabID, Config: &leapmuxv1.MediaStreamConfig{MaxWidth: 640, MaxHeight: 480}}, true)
	require.NoError(t, err)
	defer watcher.Close()

	// The second click of the batch waits while the first one runs.
	firstAction, release := fake.holdReplies(func(request *computeripcv1.IpcEnvelope) bool { return request.GetExecuteAction() != nil })
	defer release()
	batch := make(chan *testResponseWriter, 1)
	go func() { batch <- click(oldAgent, 21, 22) }()
	testutil.Receive(t, firstAction, "the first action of the old agent")
	bound := make(chan *testResponseWriter, 1)
	go func() {
		bound <- callComputer(td, user, bindComputer, &leapmuxv1.BindComputerTabRequest{TabId: tabID, BoundAgentId: "agent-2"})
	}()
	eventuallyTrue(t, "the end of the control", func() bool { return svc.Computer.SessionState(tabID).GetController() == localController })
	release()
	requireComputerRefusal(t, testutil.Receive(t, batch, "the end of the old batch"), codes.PermissionDenied, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_COMPUTER_LEASE_HELD)
	state := decodeComputerResponse(t, testutil.Receive(t, bound, "the choice"), &leapmuxv1.ComputerState{})
	assert.Equal(t, leapmuxv1.ComputerSessionStatus_COMPUTER_SESSION_STATUS_ACTIVE, state.GetStatus())
	assert.Equal(t, generation, state.GetSessionGeneration())
	assert.Equal(t, localController, state.GetController())
	assert.Equal(t, "agent-2", state.GetBoundAgentId())
	assert.Equal(t, "agent-2", storedComputerPayload(t, svc, tabID).GetBoundAgentId())
	for len(watcher.Events()) != 0 {
		assert.Nil(t, (<-watcher.Events()).GetClearFrame(), "the view keeps its picture")
	}

	// The new agent cannot give control to itself.
	requireComputerRefusal(t, click(newAgent, 25), codes.FailedPrecondition, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_COMPUTER_LEASE_HELD)
	requireRejection(t, giveAgentControl(newAgent, generation), codes.PermissionDenied)
	for _, wrong := range []uint64{0, generation - 1} {
		requireComputerRefusal(t, giveAgentControl(user, wrong), codes.FailedPrecondition, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_COMPUTER_GENERATION_STALE)
	}
	assert.Equal(t, "agent-2", decodeComputerResponse(t, giveAgentControl(user, generation), &leapmuxv1.ComputerState{}).GetLeaseHolderId())
	requireComputerRefusal(t, click(oldAgent, 30), codes.PermissionDenied, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_COMPUTER_LEASE_HELD)
	decodeComputerResponse(t, click(newAgent, 31), &leapmuxv1.ActOnComputerResponse{})

	fake.mu.Lock()
	defer fake.mu.Unlock()
	var clicks []float64
	for _, action := range fake.executed {
		clicks = append(clicks, action.GetClick().GetTarget().GetDesktop().GetX())
	}
	assert.Equal(t, []float64{20, 21, 31}, clicks)
	assert.Equal(t, []uint64{generation}, fake.startedGenerations)
	assert.Empty(t, fake.stoppedGenerations)
}

func TestComputer_FailoverDisconnectsWhenNativeStopIsUnconfirmed(t *testing.T) {
	t.Parallel()
	svc, _, fake := setupComputerServiceTest(t, true)
	const tabID = "comp-failover-refused-stop"
	seedOwnedComputerAgent(t, svc, "user-1", "agent-2", false, false)
	registerTestComputerTab(t, svc, tabID, "")
	st, err := svc.Computer.OpenSession(t.Context(), computer.SessionOptions{TabID: tabID, Mode: leapmuxv1.ComputerSessionMode_COMPUTER_SESSION_MODE_PHYSICAL})
	require.NoError(t, err)
	fake.mu.Lock()
	fake.refuseStop = true
	fake.mu.Unlock()

	svc.Computer.PauseForFailover(t.Context(), tabID)
	svc.Computer.CommitFailoverBinding(tabID, "agent-2")
	state := svc.Computer.SessionState(tabID)
	require.Equal(t, "agent-2", state.GetBoundAgentId())
	assert.Greater(t, state.GetSessionGeneration(), st.GetSessionGeneration())
	assert.Equal(t, leapmuxv1.ComputerSessionStatus_COMPUTER_SESSION_STATUS_AWAITING_HANDBACK, state.GetStatus())
	assert.Equal(t, leapmuxv1.ComputerBlockedReason_COMPUTER_BLOCKED_REASON_COMPANION_DISCONNECTED, state.GetBlockedReason())
	require.Eventually(t, func() bool {
		return !svc.Computer.Availability(t.Context()).GetCompanionConnected()
	}, 2*time.Second, 10*time.Millisecond)
	current := svc.Computer.SessionState(tabID)
	_, err = svc.Computer.SetControl(t.Context(), "user-1", &leapmuxv1.SetComputerControlRequest{
		TabId: tabID, SessionGeneration: current.GetSessionGeneration(), ExplicitHandback: true,
		Controller: leapmuxv1.ComputerController_COMPUTER_CONTROLLER_AGENT,
	})
	require.Error(t, err, "handback must wait for a fresh companion connection")
	fake.mu.Lock()
	defer fake.mu.Unlock()
	assert.Equal(t, []uint64{st.GetSessionGeneration()}, fake.stoppedGenerations)
	assert.Equal(t, []uint64{st.GetSessionGeneration()}, fake.startedGenerations)
}

func TestComputer_RebindKeepsThePauseOfASession(t *testing.T) {
	t.Parallel()
	svc, _, fake := setupComputerServiceTest(t, true)
	const tabID = "comp-rebind-paused"
	seedOwnedComputerAgent(t, svc, "user-1", "agent-2", false, false)
	registerTestComputerTab(t, svc, tabID, "")
	st, err := svc.Computer.OpenSession(t.Context(), computer.SessionOptions{TabID: tabID, Mode: leapmuxv1.ComputerSessionMode_COMPUTER_SESSION_MODE_PHYSICAL})
	require.NoError(t, err)
	const pauseReason = leapmuxv1.ComputerBlockedReason_COMPUTER_BLOCKED_REASON_LOCAL_KILL_SWITCH
	require.NoError(t, fake.write(&computeripcv1.IpcEnvelope{Body: &computeripcv1.IpcEnvelope_SessionAuthorityEvent{
		SessionAuthorityEvent: &computeripcv1.SessionAuthorityEvent{TabId: tabID, SessionGeneration: st.GetSessionGeneration(), Reason: pauseReason},
	}}))
	require.Eventually(t, func() bool {
		return svc.Computer.SessionState(tabID).GetBlockedReason() == pauseReason
	}, 2*time.Second, 10*time.Millisecond)
	state, err := svc.RebindComputerTab(t.Context(), computerDirectCaller(), tabID, "agent-2")
	require.NoError(t, err)
	require.Equal(t, "agent-2", state.GetBoundAgentId())
	assert.Equal(t, pauseReason, state.GetBlockedReason())
	fake.mu.Lock()
	stopped := append([]uint64(nil), fake.stoppedGenerations...)
	fake.mu.Unlock()
	assert.Empty(t, stopped, "the stopped native session must still monitor desktop authority")

	req := &leapmuxv1.SetComputerControlRequest{
		TabId: tabID, SessionGeneration: state.GetSessionGeneration(), ExplicitHandback: true,
		Controller: leapmuxv1.ComputerController_COMPUTER_CONTROLLER_AGENT,
	}
	_, err = svc.Computer.SetControl(t.Context(), "user-1", req)
	require.Error(t, err, "a rebind must keep the pause, which ends only after the desktop returns")

	require.NoError(t, fake.write(&computeripcv1.IpcEnvelope{Body: &computeripcv1.IpcEnvelope_SessionAuthorityEvent{
		SessionAuthorityEvent: &computeripcv1.SessionAuthorityEvent{
			TabId: tabID, SessionGeneration: st.GetSessionGeneration(), AuthorityAvailable: true,
		},
	}}))
	require.Eventually(t, func() bool {
		_, err := svc.Computer.SetControl(t.Context(), "user-1", req)
		return err == nil
	}, 2*time.Second, 10*time.Millisecond)
	assert.Equal(t, "agent-2", svc.Computer.SessionState(tabID).GetBoundAgentId())
}

func TestComputer_UserOnlyRPCsAndCloseArchiveLifecycle(t *testing.T) {
	t.Parallel()
	svc, td, _ := setupComputerServiceTest(t, true)
	seedOwnedComputerAgent(t, svc, "user-1", "agent-1", false, false)
	registerTestComputerTab(t, svc, "comp-life", "agent-1")

	state, err := svc.Computer.OpenSession(t.Context(), computer.SessionOptions{TabID: "comp-life", Mode: leapmuxv1.ComputerSessionMode_COMPUTER_SESSION_MODE_PHYSICAL, DisplayID: "fake-1", BoundAgentID: "agent-1"})
	require.NoError(t, err)
	gen := state.GetSessionGeneration()

	// All 4 user-only RPCs refuse delegated agent callers.
	for _, tc := range []struct {
		proc string
		msg  proto.Message
	}{
		{leapmuxv1connect.WorkerComputerServiceSendComputerInputProcedure, &leapmuxv1.SendComputerInputRequest{TabId: "comp-life", ViewerId: "v", SessionGeneration: gen}},
		{leapmuxv1connect.WorkerComputerServiceSetComputerControlProcedure, &leapmuxv1.SetComputerControlRequest{TabId: "comp-life", Controller: leapmuxv1.ComputerController_COMPUTER_CONTROLLER_AGENT, SessionGeneration: gen}},
		{leapmuxv1connect.WorkerComputerServiceSetComputerPickerProcedure, &leapmuxv1.SetComputerPickerRequest{TabId: "comp-life", Active: true}},
		{leapmuxv1connect.WorkerComputerServiceSetComputerPolicyProcedure, &leapmuxv1.SetComputerPolicyRequest{PolicyMode: leapmuxv1.ComputerPolicyMode_COMPUTER_POLICY_MODE_OBSERVE}},
	} {
		w := newTestWriter()
		dispatchWithCaller(td, computerAgentCaller("agent-1"), tc.proc, tc.msg, w)
		require.Len(t, w.errors, 1, "%s must reject delegated agent", tc.proc)
		assert.Equal(t, int32(codes.PermissionDenied), w.errors[0].code)
	}

	// Grant AGENT control -> CheckComputerClose flags active tab, force=true bypasses.
	w := newTestWriter()
	dispatchWithCaller(td, computerDirectCaller(), leapmuxv1connect.WorkerComputerServiceSetComputerControlProcedure, &leapmuxv1.SetComputerControlRequest{
		TabId:             "comp-life",
		Controller:        leapmuxv1.ComputerController_COMPUTER_CONTROLLER_AGENT,
		SessionGeneration: gen,
	}, w)
	require.Empty(t, w.errors)

	w = newTestWriter()
	dispatchWithCaller(td, computerDirectCaller(), leapmuxv1connect.WorkerComputerServiceCheckComputerCloseProcedure, &leapmuxv1.CheckComputerCloseRequest{
		TabIds: []string{"comp-life"},
	}, w)
	require.Empty(t, w.errors)
	var checkResp leapmuxv1.CheckComputerCloseResponse
	require.NoError(t, proto.Unmarshal(w.responses[0].GetPayload(), &checkResp))
	assert.Equal(t, []string{"comp-life"}, checkResp.GetActiveTabIds())

	// Archive tears down live Computer session.
	applyArchive(t, svc, leapmuxv1.WorkspaceArchiveState_WORKSPACE_ARCHIVE_STATE_ARCHIVED,
		&leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_COMPUTER, TabId: "comp-life"})
	assert.Nil(t, svc.Computer.SessionState("comp-life"))
}

// TestComputer_ReadRecordingIsolatedFromBrowserTabs verifies that even when
// Browser and Computer share one Worker-wide mediarecord.Recorder, ReadComputerRecording
// refuses a Browser tab ID instead of reading across tab types.
func TestComputer_ReadRecordingIsolatedFromBrowserTabs(t *testing.T) {
	t.Parallel()
	svc, td, fake := setupComputerServiceTest(t, true)
	rec := fake.recorder

	// Register a Browser tab and write a recording under its tab ID in the shared recorder.
	require.NoError(t, svc.TabPayloads.Register(t.Context(), RegisterTabPayloadParams{
		UserID: "user-1",
		TabID:  "browser-tab-1",
		Payload: &leapmuxv1.TabPayload{
			Kind: &leapmuxv1.TabPayload_Browser{
				Browser: &leapmuxv1.BrowserTabPayload{Url: "http://localhost:3000/"},
			},
		},
	}))
	bRec, err := rec.Start(mediarecord.StartOptions{
		Kind:   mediarecord.BrowserKind,
		TabID:  "browser-tab-1",
		ByUser: true,
		Format: leapmuxv1.MediaRecordingFormat_MEDIA_RECORDING_FORMAT_MJPEG,
	})
	require.NoError(t, err)
	rec.AppendMJPEGFrame(bRec, []byte{0xff, 0xd8, 0xff, 0xd9}, bRec.StartUnixMs())
	rec.Stop(bRec, "done")

	w := newTestWriter()
	dispatchWithCaller(td, computerDirectCaller(), leapmuxv1connect.WorkerComputerServiceReadComputerRecordingProcedure, &leapmuxv1.ReadComputerRecordingRequest{
		TabId: "browser-tab-1",
		Read: &leapmuxv1.MediaRecordingRead{
			RecordingId: bRec.ID(), Range: &leapmuxv1.MediaRecordingRead_Stills{Stills: &leapmuxv1.MediaRecordingStillRange{}},
		},
	}, w)
	require.Len(t, w.errors, 1, "ReadComputerRecording must refuse a Browser tab ID")
	assert.Equal(t, int32(codes.NotFound), w.errors[0].code)
}

func TestAWaitThatReadsTheScreenRefusesPrivateEntry(t *testing.T) {
	t.Parallel()
	svc, td, _ := setupComputerServiceTest(t, true)
	const tabID = "computer-private-wait"
	registerTestComputerTab(t, svc, tabID, "")
	st, err := svc.Computer.OpenSession(t.Context(), computer.SessionOptions{TabID: tabID, Mode: leapmuxv1.ComputerSessionMode_COMPUTER_SESSION_MODE_PHYSICAL})
	require.NoError(t, err)
	w, err := svc.Computer.Watch(t.Context(), &leapmuxv1.WatchComputerRequest{TabId: tabID, ViewerId: "owner"}, true)
	require.NoError(t, err)
	defer w.Close()
	_, err = svc.Computer.SetControl(t.Context(), "user-1", &leapmuxv1.SetComputerControlRequest{
		TabId: tabID, SessionGeneration: st.GetSessionGeneration(), Controller: leapmuxv1.ComputerController_COMPUTER_CONTROLLER_VIEWER,
		ViewerId: "owner", PrivateEntry: true,
	})
	require.NoError(t, err)

	for condition, req := range map[string]*leapmuxv1.WaitForComputerRequest{
		"text":      waitForText("Saved", 0),
		"text_gone": waitForNoText("Saved", 0),
		"ocr":       {Condition: &leapmuxv1.WaitForComputerRequest_Ocr{Ocr: "Saved"}},
		"app":       {Condition: &leapmuxv1.WaitForComputerRequest_App{App: "Editor"}},
		"window":    {Condition: &leapmuxv1.WaitForComputerRequest_Window{Window: "Notes"}},
	} {
		req.TabId, req.TimeoutMs = tabID, 10
		w := newTestWriter()
		dispatchWithCaller(td, computerDirectCaller(), leapmuxv1connect.WorkerComputerServiceWaitForComputerProcedure,
			req, w)
		assert.Len(t, w.errors, 1, "%s", condition)
		if len(w.errors) != 0 {
			assert.Equal(t, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_COMPUTER_HOST_PAUSED, w.errors[0].reason, "%s", condition)
		}
	}
}

func TestAWaitThatReadsTheScreenStopsWhenPrivateEntryBegins(t *testing.T) {
	t.Parallel()
	svc, td, _ := setupComputerServiceTest(t, true)
	const tabID = "computer-private-wait-running"
	registerTestComputerTab(t, svc, tabID, "")
	st, err := svc.Computer.OpenSession(t.Context(), computer.SessionOptions{TabID: tabID, Mode: leapmuxv1.ComputerSessionMode_COMPUTER_SESSION_MODE_PHYSICAL})
	require.NoError(t, err)
	watcher, err := svc.Computer.Watch(t.Context(), &leapmuxv1.WatchComputerRequest{TabId: tabID, ViewerId: "owner"}, true)
	require.NoError(t, err)
	defer watcher.Close()

	w := newTestWriter()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan struct{})
	go func() {
		defer close(done)
		dispatchComputerCtx(ctx, td, computerDirectCaller(), leapmuxv1connect.WorkerComputerServiceWaitForComputerProcedure,
			&leapmuxv1.WaitForComputerRequest{TabId: tabID, TimeoutMs: 30000, Condition: &leapmuxv1.WaitForComputerRequest_Text{Text: "Saved"}}, w)
	}()
	require.Eventually(t, func() bool {
		svc.computerTabs.mu.Lock()
		defer svc.computerTabs.mu.Unlock()
		return len(svc.computerTabs.uses[tabID]) == 1
	}, 2*time.Second, 10*time.Millisecond)
	_, err = svc.Computer.SetControl(t.Context(), "user-1", &leapmuxv1.SetComputerControlRequest{
		TabId: tabID, SessionGeneration: st.GetSessionGeneration(), Controller: leapmuxv1.ComputerController_COMPUTER_CONTROLLER_VIEWER,
		ViewerId: "owner", PrivateEntry: true,
	})
	require.NoError(t, err)
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("the pending wait continued after Private Entry began")
	}
	require.Len(t, w.errors, 1)
	assert.Equal(t, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_COMPUTER_HOST_PAUSED, w.errors[0].reason)
}

func TestComputerCloseCheckReportsATabInUse(t *testing.T) {
	t.Parallel()
	svc, td, _ := setupComputerServiceTest(t, true)
	const tabID = "computer-close-guard"
	registerTestComputerTab(t, svc, tabID, "")
	ensureComputer(t, svc, tabID, physicalMode, "")
	giveComputerControl(t, svc, tabID, viewerController, "owner", false)
	for force, active := range map[bool][]string{false: {tabID}, true: nil} {
		checked := decodeComputerResponse(t, callComputer(td, computerDirectCaller(), leapmuxv1connect.WorkerComputerServiceCheckComputerCloseProcedure,
			&leapmuxv1.CheckComputerCloseRequest{TabIds: []string{tabID}, Force: force}), &leapmuxv1.CheckComputerCloseResponse{})
		assert.Equal(t, active, checked.GetActiveTabIds())
		assert.Equal(t, !force, checked.GetRefusalReason() != "")
	}
	assert.Equal(t, viewerController, svc.Computer.SessionState(tabID).GetController())
}

// The Hub removes the tab first, so a session that continues after that has no tab, and
// nobody can see it or end it.
func TestAComputerCloseEndsAUseThatStartedAfterTheCheck(t *testing.T) {
	t.Parallel()
	const tabID = "computer-late-use"
	uses := map[string]func(t *testing.T, svc *Service, td *testServiceDispatcher){
		"control": func(t *testing.T, svc *Service, _ *testServiceDispatcher) {
			giveComputerControl(t, svc, tabID, viewerController, "owner", false)
		},
		"Private Entry": func(t *testing.T, svc *Service, _ *testServiceDispatcher) {
			giveComputerControl(t, svc, tabID, viewerController, "owner", true)
		},
		"a recording": func(t *testing.T, svc *Service, td *testServiceDispatcher) {
			decodeComputerResponse(t, recordComputer(td, svc, computerDirectCaller(), tabID, true), &leapmuxv1.ComputerState{})
		},
	}
	for name, use := range uses {
		for closer, caller := range map[string]channel.Caller{"the user": computerDirectCaller(), "an agent": computerAgentCaller("agent-1")} {
			for moment, duringProof := range map[string]bool{"before the request": false, "while the Hub answers": true} {
				t.Run(name+" starts "+moment+" of "+closer, func(t *testing.T) {
					t.Parallel()
					svc, td, fake := setupComputerServiceTest(t, true)
					seedOwnedComputerAgent(t, svc, "user-1", "agent-1", false, false)
					registerTestComputerTab(t, svc, tabID, "agent-1")
					ensureComputer(t, svc, tabID, physicalMode, "agent-1")
					watchComputerAs(t, svc, tabID, "owner")
					checking, answer := make(chan struct{}, 1), make(chan struct{})
					svc.CheckTabRetirement = func(ctx context.Context, tabs []*leapmuxv1.TabIdent) ([]*leapmuxv1.TabIdent, error) {
						if duringProof {
							checking <- struct{}{}
							testutil.Receive(t, answer, "the use to start")
						}
						return tabs, nil
					}
					if !duringProof {
						use(t, svc, td)
					}
					closing := startCloseAs(t, td, t.Context(), caller, &leapmuxv1.CloseTabRequest{
						Tab: &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_COMPUTER, TabId: tabID},
					})
					if duringProof {
						testutil.Receive(t, checking, "the Worker to ask the Hub")
						use(t, svc, td)
						close(answer)
					}

					outcome := closing.wait(t, svc)
					require.Equal(t, teardownConfirmed, outcome.GetTeardownState(), outcome.GetFailureDetail())
					assert.Nil(t, svc.Computer.SessionState(tabID))
					fake.mu.Lock()
					defer fake.mu.Unlock()
					assert.Contains(t, fake.stoppedGenerations, fake.startedGenerations[len(fake.startedGenerations)-1],
						"the companion releases each held input when it stops the session")
				})
			}
		}
	}
}

func TestCleanupDeletesTheOldEntriesOfTheDesktopLog(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	now := svc.Clock.Now()
	entry := func(age time.Duration) int64 {
		t.Helper()
		seq, err := svc.Queries.InsertComputerAuditLog(t.Context(), db.InsertComputerAuditLogParams{
			OccurredUnixMs: now.Add(-age).UnixMilli(), TabID: "comp-log",
			ActorKind: leapmuxv1.ComputerAuditActorKind_COMPUTER_AUDIT_ACTOR_KIND_VIEWER,
			EventKind: leapmuxv1.ComputerAuditEventKind_COMPUTER_AUDIT_EVENT_KIND_ACTION,
		})
		require.NoError(t, err)
		return seq
	}
	entry(computerAuditRetention + time.Hour)
	entry(computerAuditRetention + time.Millisecond)
	kept := []int64{entry(0), entry(computerAuditRetention)}
	runCleanup(t.Context(), svc.DB, svc.InputQueue, now, nil)
	rows, err := svc.Queries.ListComputerAuditLog(t.Context(), db.ListComputerAuditLogParams{PageSize: 10})
	require.NoError(t, err)
	var seqs []int64
	for _, row := range rows {
		seqs = append(seqs, row.Seq)
	}
	assert.ElementsMatch(t, kept, seqs)
}

func TestTheDesktopLogOfATabHasItsOwnList(t *testing.T) {
	t.Parallel()
	svc, td, _ := setupComputerServiceTest(t, true)
	for _, tabID := range []string{"comp-one", "comp-two"} {
		svc.Computer.ChangeAgent(t.Context(), computer.Actor{}, tabID, "agent-1")
	}
	list := func(tabID *string) *testResponseWriter {
		return callComputer(td, computerDirectCaller(), leapmuxv1connect.WorkerComputerServiceListComputerAuditLogProcedure, &leapmuxv1.ListComputerAuditLogRequest{TabId: tabID})
	}
	tabs := func(tabID *string) []string {
		t.Helper()
		var found []string
		for _, entry := range decodeComputerResponse(t, list(tabID), &leapmuxv1.ListComputerAuditLogResponse{}).GetEntries() {
			if entry.GetTabId() != "" {
				found = append(found, entry.GetTabId())
			}
		}
		return found
	}
	one := "comp-one"
	assert.Equal(t, []string{"comp-one"}, tabs(&one))
	assert.Equal(t, []string{"comp-two", "comp-one"}, tabs(nil))
	for _, invalid := range []string{"", "../etc"} {
		requireComputerRefusal(t, list(&invalid), codes.InvalidArgument, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_UNSPECIFIED)
	}
}

// Only the bound agent can give a desktop back or record it. The Worker checks that, because
// every agent of the user may call the methods.
func TestInspectBusyWorkIncludesOnlyARunningRecordingOnAPhysicalDesktop(t *testing.T) {
	t.Parallel()
	svc, td, _ := setupComputerServiceTest(t, true)
	const tabID = "screen"
	seedOwnedComputerAgent(t, svc, "user-1", "agent-1", false, false)
	registerTestComputerTab(t, svc, tabID, "agent-1")
	ensureComputer(t, svc, tabID, physicalMode, "agent-1")
	giveComputerControl(t, svc, tabID, agentController, "", false)
	assert.Empty(t, svc.InspectBusyWork(t.Context()).Computers)
	decodeComputerResponse(t, recordComputer(td, svc, computerAgentCaller("agent-1"), tabID, true), &leapmuxv1.ComputerState{})
	work := svc.InspectBusyWork(t.Context()).Computers
	require.Len(t, work, 1)
	assert.True(t, work[0].Recording)
	assert.False(t, work[0].Applications)
	assert.Equal(t, tabID, work[0].TabID)
	assert.NotEmpty(t, work[0].Title)
	decodeComputerResponse(t, recordComputer(td, svc, computerDirectCaller(), tabID, false), &leapmuxv1.ComputerState{})
	assert.Empty(t, svc.InspectBusyWork(t.Context()).Computers)
}

func TestHandOffAndRecordingBelongToTheBoundAgent(t *testing.T) {
	t.Parallel()
	svc, td, _ := setupComputerServiceTest(t, true)
	const tabID = "comp-owned"
	for _, agent := range []string{"agent-1", "agent-2"} {
		seedOwnedComputerAgent(t, svc, "user-1", agent, false, false)
	}
	registerTestComputerTab(t, svc, tabID, "agent-1")
	generation := ensureComputer(t, svc, tabID, physicalMode, "agent-1").GetSessionGeneration()
	giveComputerControl(t, svc, tabID, agentController, "", false)
	handOff := func(agent string) *testResponseWriter {
		return callComputer(td, computerAgentCaller(agent), leapmuxv1connect.WorkerComputerServiceHandOffComputerProcedure,
			&leapmuxv1.HandOffComputerRequest{TabId: tabID, SessionGeneration: generation, Reason: "Sign in"})
	}
	requireComputerRefusal(t, handOff("agent-2"), codes.PermissionDenied, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_COMPUTER_LEASE_HELD)
	requireComputerRefusal(t, recordComputer(td, svc, computerAgentCaller("agent-2"), tabID, true), codes.PermissionDenied, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_COMPUTER_LEASE_HELD)

	started := decodeComputerResponse(t, recordComputer(td, svc, computerAgentCaller("agent-1"), tabID, true), &leapmuxv1.ComputerState{})
	assert.True(t, started.GetRecording())
	stopped := decodeComputerResponse(t, recordComputer(td, svc, computerDirectCaller(), tabID, false), &leapmuxv1.ComputerState{})
	assert.False(t, stopped.GetRecording())
	state := decodeComputerResponse(t, handOff("agent-1"), &leapmuxv1.ComputerState{})
	assert.Equal(t, localController, state.GetController())
	assert.Equal(t, "Sign in", state.GetHandoffMessage())
}

// processRoot is an agent whose process is the one of this test.
type processRoot struct{ agenttest.IdleAgent }

func (processRoot) RootPID() int { return os.Getpid() }

func TestListOfWindowsShowsTheAgentThatStartedEachOne(t *testing.T) {
	t.Parallel()
	svc, td, fake := setupComputerServiceTest(t, true)
	registerTestComputerTab(t, svc, "comp-windows", "")
	svc.Agents.PutAgentForTest("agent-1", processRoot{})
	fake.setInspection("windows", &leapmuxv1.InspectComputerResponse{Result: &leapmuxv1.InspectComputerResponse_Windows{Windows: &leapmuxv1.ComputerWindowList{
		Windows: []*leapmuxv1.ComputerWindow{{WindowId: "1", Pid: int32(os.Getpid())}, {WindowId: "2", Pid: 1}, {WindowId: "3"}},
	}}})
	listed := decodeComputerResponse(t, callComputer(td, computerDirectCaller(), inspectComputer, computerQuery("comp-windows", "windows")), &leapmuxv1.InspectComputerResponse{})
	owners := make(map[string]string)
	for _, window := range listed.GetWindows().GetWindows() {
		owners[window.GetWindowId()] = window.GetAttributedAgentId()
	}
	assert.Equal(t, map[string]string{"1": "agent-1", "2": "", "3": ""}, owners)
}
