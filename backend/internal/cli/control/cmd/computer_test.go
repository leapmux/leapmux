package cmd

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/emptypb"

	"github.com/leapmux/leapmux/channelwire"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/computeraction"
	"github.com/leapmux/leapmux/internal/worker/channel"
	"github.com/leapmux/leapmux/internal/worker/controlenv"
	"github.com/leapmux/leapmux/internal/worker/controlipc"
)

var testComputerTabID = fullTestID("computer")

// testRunButton is one element in the form that the macOS companion sends.
func testRunButton() *leapmuxv1.ComputerElement {
	return &leapmuxv1.ComputerElement{
		RefId: "e1", AppId: "com.example.app", AppName: "Example", Role: "AXButton", Name: "Run Tests", Value: "idle",
		Bounds: &leapmuxv1.ComputerRect{X: 100, Y: 80, Width: 120, Height: 36},
	}
}

type fakeComputerWorker struct {
	mu                     sync.Mutex
	generation             uint64
	answers                map[string]func(payload []byte) (proto.Message, error)
	calls                  []fakeBrowserCall
	inspectGitTabsReceived []*leapmuxv1.TabIdent
	checkComputerCloseReqs []*leapmuxv1.CheckComputerCloseRequest
	feed                   closeOutcomeFeed
}

var errMissingComputerGeneration = &channelwire.RPCError{
	Code:    int32(codes.FailedPrecondition),
	Domain:  leapmuxv1.RpcErrorDomain_RPC_ERROR_DOMAIN_COMPUTER,
	Reason:  leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_COMPUTER_GENERATION_STALE,
	Message: "stale or missing session_generation 0",
}

func newFakeComputerWorker() *fakeComputerWorker {
	return &fakeComputerWorker{
		generation: 7,
		answers:    map[string]func(payload []byte) (proto.Message, error){},
	}
}

func (w *fakeComputerWorker) DispatchWith(ctx context.Context, _ channel.Caller, req *leapmuxv1.InnerRpcRequest, rw channel.ResponseWriter) {
	if req.GetMethod() == leapmuxv1connect.WorkerPrivateServiceWatchWorkerPrivateEventsProcedure {
		w.feed.serve(ctx, rw)
		return
	}
	w.mu.Lock()
	w.calls = append(w.calls, fakeBrowserCall{method: req.GetMethod(), payload: append([]byte(nil), req.GetPayload()...)})
	ans := w.answers[req.GetMethod()]
	gen := w.generation
	w.mu.Unlock()

	var (
		msg proto.Message
		err error
	)
	if ans != nil {
		msg, err = ans(req.GetPayload())
	} else {
		msg, err = w.defaultAnswer(req.GetMethod(), req.GetPayload(), gen)
	}
	if err != nil {
		if rpcErr, ok := errors.AsType[*channelwire.RPCError](err); ok {
			_ = rw.SendErrorWithDetails(rpcErr.Code, rpcErr.Message, rpcErr.Domain, rpcErr.Reason)
			return
		}
		if ce, ok := errors.AsType[*connect.Error](err); ok {
			_ = rw.SendErrorWithDetails(int32(ce.Code()), ce.Message(), leapmuxv1.RpcErrorDomain_RPC_ERROR_DOMAIN_COMPUTER, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_UNSPECIFIED)
			return
		}
		_ = rw.SendError(int32(codes.Internal), err.Error())
		return
	}
	if req.GetMethod() == leapmuxv1connect.WorkerTabServiceCloseTabProcedure {
		w.feed.answer(rw, req.GetPayload(), &leapmuxv1.TabCloseOutcome{TeardownState: leapmuxv1.TabTeardownState_TAB_TEARDOWN_STATE_CONFIRMED})
		return
	}
	writeProtoResponse(rw, msg)
}

func (w *fakeComputerWorker) defaultAnswer(method string, payload []byte, gen uint64) (proto.Message, error) {
	switch method {
	case leapmuxv1connect.WorkerComputerServiceGetComputerAvailabilityProcedure:
		return &leapmuxv1.ComputerAvailability{
			Os:                     "darwin",
			CompanionInstalled:     true,
			CompanionConnected:     true,
			ScreenRecordingGranted: true,
			AccessibilityGranted:   true,
			HwEncoders:             []string{"videotoolbox-h264"},
			EffectivePolicy:        leapmuxv1.ComputerPolicyMode_COMPUTER_POLICY_MODE_CONTROL,
			LocalOptInCeiling:      leapmuxv1.ComputerPolicyMode_COMPUTER_POLICY_MODE_CONTROL,
		}, nil
	case leapmuxv1connect.WorkerComputerServiceListComputerSessionsProcedure:
		// The one tab is bound to the calling tab, so each form of the request selects it.
		return &leapmuxv1.ListComputerSessionsResponse{
			Sessions: []*leapmuxv1.ComputerState{{
				TabId:             testComputerTabID,
				Mode:              leapmuxv1.ComputerSessionMode_COMPUTER_SESSION_MODE_PHYSICAL,
				Status:            leapmuxv1.ComputerSessionStatus_COMPUTER_SESSION_STATUS_ACTIVE,
				Controller:        leapmuxv1.ComputerController_COMPUTER_CONTROLLER_AGENT,
				SessionGeneration: gen,
				BoundAgentId:      "agent-1",
				ActiveDisplayId:   "main",
				EffectivePolicy:   leapmuxv1.ComputerPolicyMode_COMPUTER_POLICY_MODE_CONTROL,
				LocalOptInCeiling: leapmuxv1.ComputerPolicyMode_COMPUTER_POLICY_MODE_CONTROL,
			}},
		}, nil
	case leapmuxv1connect.WorkerComputerServiceInspectComputerProcedure:
		var req leapmuxv1.InspectComputerRequest
		_ = proto.Unmarshal(payload, &req)
		reply := &leapmuxv1.InspectComputerResponse{SessionGeneration: gen}
		switch query := req.GetQuery().(type) {
		case *leapmuxv1.InspectComputerRequest_Displays:
			reply.Result = &leapmuxv1.InspectComputerResponse_Displays{Displays: &leapmuxv1.ComputerDisplayList{Displays: []*leapmuxv1.ComputerDisplay{{
				DisplayId: "main", Name: "Built-in", Primary: true, PhysicalWidth: 2560, PhysicalHeight: 1600, LogicalWidth: 1280, LogicalHeight: 800, ScaleFactor: 2,
			}}}}
		case *leapmuxv1.InspectComputerRequest_Snapshot:
			reply.Result = &leapmuxv1.InspectComputerResponse_Snapshot{Snapshot: &leapmuxv1.ComputerSnapshot{
				Elements: []*leapmuxv1.ComputerElement{testRunButton(), {
					RefId: "e2", AppId: "com.example.app", AppName: "Example", Role: "AXTextField", Name: "Search",
					Bounds: &leapmuxv1.ComputerRect{X: 100, Y: 130, Width: 220, Height: 28},
				}},
				Text: "- [e1] AXButton \"Run Tests\"\n- [e2] AXTextField \"Search\"",
			}}
		case *leapmuxv1.InspectComputerRequest_Find:
			found := &leapmuxv1.ComputerSnapshot{}
			if button := testRunButton(); strings.Contains(button.GetName(), query.Find.GetText()) {
				found.Elements = append(found.Elements, button)
			}
			reply.Result = &leapmuxv1.InspectComputerResponse_Find{Find: found}
		case *leapmuxv1.InspectComputerRequest_Element:
			if query.Element != "e1" {
				return nil, &channelwire.RPCError{
					Code: int32(codes.NotFound), Domain: leapmuxv1.RpcErrorDomain_RPC_ERROR_DOMAIN_COMPUTER, Message: "the element ref is unknown",
				}
			}
			reply.Result = &leapmuxv1.InspectComputerResponse_Element{Element: testRunButton()}
		case *leapmuxv1.InspectComputerRequest_Screenshot:
			reply.Result = &leapmuxv1.InspectComputerResponse_Screenshot{Screenshot: &leapmuxv1.ComputerScreenshot{
				ShotId: "s42", DisplayId: "main", Width: 1280, Height: 800, Image: testPNG,
			}}
		case *leapmuxv1.InspectComputerRequest_Ocr:
			reply.Result = &leapmuxv1.InspectComputerResponse_Ocr{Ocr: &leapmuxv1.ComputerRecognizedText{
				Blocks: []*leapmuxv1.ComputerTextBlock{{
					RefId: "e7", Text: "Run Tests", Confidence: new(float32(0.5)), Bounds: &leapmuxv1.ComputerRect{X: 100, Y: 80, Width: 120, Height: 36},
				}},
				Text: "Run Tests",
			}}
		case *leapmuxv1.InspectComputerRequest_Apps:
			reply.Result = &leapmuxv1.InspectComputerResponse_Apps{Apps: &leapmuxv1.ComputerAppList{Apps: []*leapmuxv1.ComputerApp{{
				AppId: "com.example.app", Name: "Example", Pid: 4242, Frontmost: true,
			}}}}
		case *leapmuxv1.InspectComputerRequest_Windows:
			reply.Result = &leapmuxv1.InspectComputerResponse_Windows{Windows: &leapmuxv1.ComputerWindowList{Windows: []*leapmuxv1.ComputerWindow{{
				WindowId: "w1", AppId: "com.example.app", AppName: "Example", Pid: 4242, Title: "Main Window", Focused: true,
			}}}}
		case *leapmuxv1.InspectComputerRequest_Clipboard:
			reply.Result = &leapmuxv1.InspectComputerResponse_Clipboard{Clipboard: "copied text"}
		default:
			return nil, connect.NewError(connect.CodeInvalidArgument, "the request has no query")
		}
		return reply, nil
	case leapmuxv1connect.WorkerComputerServiceHitTestComputerElementProcedure:
		return &leapmuxv1.HitTestComputerElementResponse{
			Pick: &leapmuxv1.ComputerPick{
				PickId:            "pick-1",
				DisplayId:         "main",
				AppName:           "Example",
				Role:              "button",
				Name:              "Run Tests",
				RefId:             "e1",
				SessionGeneration: gen,
			},
		}, nil
	case leapmuxv1connect.WorkerComputerServiceActOnComputerProcedure:
		var req leapmuxv1.ActOnComputerRequest
		_ = proto.Unmarshal(payload, &req)
		if req.GetSessionGeneration() == 0 {
			return nil, errMissingComputerGeneration
		}
		effects := make([]*leapmuxv1.ComputerActionEffect, len(req.GetActions()))
		for i := range effects {
			effects[i] = &leapmuxv1.ComputerActionEffect{
				Status:         leapmuxv1.ComputerActionEffectStatus_COMPUTER_ACTION_EFFECT_STATUS_CONFIRMED,
				ChangedPercent: 2.5,
			}
		}
		return &leapmuxv1.ActOnComputerResponse{
			Effects:           effects,
			SessionGeneration: req.GetSessionGeneration(),
		}, nil
	case leapmuxv1connect.WorkerComputerServiceHandOffComputerProcedure:
		var req leapmuxv1.HandOffComputerRequest
		_ = proto.Unmarshal(payload, &req)
		if req.GetSessionGeneration() == 0 {
			return nil, errMissingComputerGeneration
		}
		return &leapmuxv1.ComputerState{TabId: req.GetTabId(), SessionGeneration: req.GetSessionGeneration(), HandoffMessage: req.GetReason()}, nil
	case leapmuxv1connect.WorkerComputerServiceSetComputerRecordingProcedure:
		var req leapmuxv1.SetComputerRecordingRequest
		_ = proto.Unmarshal(payload, &req)
		if req.GetSessionGeneration() == 0 {
			return nil, errMissingComputerGeneration
		}
		return &leapmuxv1.ComputerState{TabId: req.GetTabId(), SessionGeneration: req.GetSessionGeneration(), Recording: req.GetActive()}, nil
	case leapmuxv1connect.WorkerComputerServiceWaitForComputerProcedure:
		return &leapmuxv1.WaitForComputerResponse{
			Matched:           true,
			SessionGeneration: gen,
		}, nil
	case leapmuxv1connect.WorkerComputerServiceBindComputerTabProcedure:
		var req leapmuxv1.BindComputerTabRequest
		_ = proto.Unmarshal(payload, &req)
		return &leapmuxv1.ComputerState{
			TabId:             req.GetTabId(),
			BoundAgentId:      req.GetBoundAgentId(),
			Status:            leapmuxv1.ComputerSessionStatus_COMPUTER_SESSION_STATUS_AWAITING_HANDBACK,
			Controller:        leapmuxv1.ComputerController_COMPUTER_CONTROLLER_LOCAL,
			SessionGeneration: gen + 1,
		}, nil
	case leapmuxv1connect.WorkerComputerServiceListComputerAuditLogProcedure:
		return &leapmuxv1.ListComputerAuditLogResponse{
			Entries: []*leapmuxv1.ComputerAuditEntry{{
				Seq:               1,
				OccurredUnixMs:    1700000000000,
				ActorKind:         leapmuxv1.ComputerAuditActorKind_COMPUTER_AUDIT_ACTOR_KIND_AGENT,
				ActorId:           "agent-1",
				EventKind:         leapmuxv1.ComputerAuditEventKind_COMPUTER_AUDIT_EVENT_KIND_ACTION,
				Detail:            "click e1",
				SessionGeneration: gen,
				TabId:             testComputerTabID,
			}},
		}, nil
	case leapmuxv1connect.WorkerComputerServiceCheckComputerCloseProcedure:
		var req leapmuxv1.CheckComputerCloseRequest
		_ = proto.Unmarshal(payload, &req)
		w.mu.Lock()
		w.checkComputerCloseReqs = append(w.checkComputerCloseReqs, &req)
		w.mu.Unlock()
		return &leapmuxv1.CheckComputerCloseResponse{}, nil
	case leapmuxv1connect.WorkerGitServiceInspectTabsCloseProcedure:
		var req leapmuxv1.InspectTabsCloseRequest
		_ = proto.Unmarshal(payload, &req)
		w.mu.Lock()
		w.inspectGitTabsReceived = append(w.inspectGitTabsReceived, req.GetTabs()...)
		w.mu.Unlock()
		return &leapmuxv1.InspectTabsCloseResponse{}, nil
	case leapmuxv1connect.WorkerAgentServiceListAgentsProcedure:
		return &leapmuxv1.ListAgentsResponse{}, nil
	case leapmuxv1connect.WorkerTerminalServiceInspectTerminalProcessesProcedure:
		return &leapmuxv1.InspectTerminalProcessesResponse{}, nil
	case leapmuxv1connect.WorkerTabServiceCloseTabProcedure:
		return &leapmuxv1.TabCloseOutcome{}, nil
	case leapmuxv1connect.WorkerPrivateServiceRegisterTabPayloadProcedure:
		var req leapmuxv1.RegisterTabPayloadRequest
		if err := proto.Unmarshal(payload, &req); err != nil {
			return nil, err
		}
		return &leapmuxv1.RegisterTabPayloadResponse{Publication: &leapmuxv1.PublishedTab{
			Tab:         &leapmuxv1.TabIdent{TabId: req.GetCreation().GetTabId(), TabType: leapmuxv1.TabType_TAB_TYPE_COMPUTER},
			WorkspaceId: req.GetCreation().GetPlacement().GetWorkspaceId(),
			TileId:      "root-1",
			Position:    "n",
		}}, nil

	}
	return nil, connect.NewError(connect.CodeUnimplemented, "unexpected method: "+method)
}

func (w *fakeComputerWorker) recorded(method string) []fakeBrowserCall {
	w.mu.Lock()
	defer w.mu.Unlock()
	var out []fakeBrowserCall
	for _, c := range w.calls {
		if c.method == method {
			out = append(out, c)
		}
	}
	return out
}

func startComputerIPC(t *testing.T, w *fakeComputerWorker) *recordingHub {
	t.Helper()
	hub := &recordingHub{
		canonicalPlacement: true,
		workers:            []*leapmuxv1.Worker{{Id: "worker-A", Online: true}},
		tabs: []*leapmuxv1.WorkspaceTab{
			testAgentTabRow(),
			{
				Tab:         &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_COMPUTER, TabId: testComputerTabID},
				TileId:      "root-1",
				WorkerId:    "worker-A",
				WorkspaceId: "ws-1",
			},
		},
		layout: newStateBuilder().
			workspace("ws-1", "root-1").
			leafNode("root-1", "", "m").
			tabOnWorker("agent-1", "root-1", "worker-A", leapmuxv1.TabType_TAB_TYPE_AGENT).
			tabOnWorker(testComputerTabID, "root-1", "worker-A", leapmuxv1.TabType_TAB_TYPE_COMPUTER).
			st,
	}
	startSpawnIPC(t, hub, w)
	t.Setenv(controlenv.WorkerIDVariable, "worker-A")
	t.Setenv(controlenv.TabIDVariable, "agent-1")
	return hub
}

// setAnswer makes the fake answer every later call of method with answer.
func (w *fakeComputerWorker) setAnswer(method string, answer func(payload []byte) (proto.Message, error)) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.answers[method] = answer
}

// answerInspect makes the fake answer every later Inspect call with this reply.
func (w *fakeComputerWorker) answerInspect(reply *leapmuxv1.InspectComputerResponse) {
	reply.SessionGeneration = 7
	w.setAnswer(leapmuxv1connect.WorkerComputerServiceInspectComputerProcedure, func([]byte) (proto.Message, error) { return reply, nil })
}

// answerSessions makes the fake answer every later list call with these tabs.
func (w *fakeComputerWorker) answerSessions(sessions ...*leapmuxv1.ComputerState) {
	w.setAnswer(leapmuxv1connect.WorkerComputerServiceListComputerSessionsProcedure, func([]byte) (proto.Message, error) {
		return &leapmuxv1.ListComputerSessionsResponse{Sessions: sessions}, nil
	})
}

// inspections returns the Inspect requests that the fake received, in order.
func (w *fakeComputerWorker) inspections(t *testing.T) []*leapmuxv1.InspectComputerRequest {
	t.Helper()
	var out []*leapmuxv1.InspectComputerRequest
	for _, call := range w.recorded(leapmuxv1connect.WorkerComputerServiceInspectComputerProcedure) {
		out = append(out, decodeCall(t, call, &leapmuxv1.InspectComputerRequest{}).(*leapmuxv1.InspectComputerRequest))
	}
	return out
}

// actions returns the actions that the fake received, in order.
func (w *fakeComputerWorker) actions(t *testing.T) []*leapmuxv1.ComputerAction {
	t.Helper()
	var out []*leapmuxv1.ComputerAction
	for _, call := range w.recorded(leapmuxv1connect.WorkerComputerServiceActOnComputerProcedure) {
		out = append(out, decodeCall(t, call, &leapmuxv1.ActOnComputerRequest{}).(*leapmuxv1.ActOnComputerRequest).GetActions()...)
	}
	return out
}

func TestComputerCLI_ReadCommandsAndAlias(t *testing.T) {
	w := newFakeComputerWorker()
	startComputerIPC(t, w)

	// Alias `cu` works identically to `computer`.
	listData := runControl(t, "cu", "list").Data(t)
	sessions := listData["sessions"].([]any)
	require.Len(t, sessions, 1)

	statusData := runControl(t, "computer", "status").Data(t)
	assert.Equal(t, testComputerTabID, statusData["tab_id"])
	assert.Equal(t, float64(7), statusData["session_generation"])

	dispData := runControl(t, "computer", "displays").Data(t)
	require.Len(t, dispData["displays"].([]any), 1)

	snapData := runControl(t, "computer", "snapshot").Data(t)
	assert.Contains(t, snapData["text"], "Run Tests")

	findData := runControl(t, "computer", "find", "Run", "--role", "button").Data(t)
	require.Len(t, findData["matches"].([]any), 1)

	emptyFind := runControl(t, "computer", "find", "NoSuchControlAnywhere").Data(t)
	require.Empty(t, emptyFind["matches"].([]any))
	emptyFindText := runControlText(t, "computer", "find", "NoSuchControlAnywhere")
	require.Equal(t, cli.ExitOK, emptyFindText.Code, emptyFindText.Stderr)
	assert.Contains(t, emptyFindText.Stdout, "No matching elements. An element that is scrolled out of view can be missing here. Scroll to its place, and search again.\n")
	emptyFindQuiet := runControlText(t, "computer", "find", "NoSuchControlAnywhere", "--quiet")
	require.Equal(t, cli.ExitOK, emptyFindQuiet.Code, emptyFindQuiet.Stderr)
	assert.Empty(t, emptyFindQuiet.Stdout)

	ref := findData["matches"].([]any)[0].(map[string]any)["ref_id"].(string)
	readData := runControl(t, "computer", "read", "@"+ref).Data(t)
	elem := readData["element"].(map[string]any)
	assert.Equal(t, "Run Tests", elem["name"])
	runControl(t, "computer", "click", ref).Data(t)
	clicks := w.recorded(leapmuxv1connect.WorkerComputerServiceActOnComputerProcedure)
	require.Len(t, clicks, 1)
	var action leapmuxv1.ActOnComputerRequest
	require.NoError(t, proto.Unmarshal(clicks[0].payload, &action))
	require.Len(t, action.GetActions(), 1)
	assert.Equal(t, ref, action.GetActions()[0].GetClick().GetTarget().GetRefId())

	assert.Equal(t, "idle", elem["value"])

	shotPath := filepath.Join(t.TempDir(), "out.png")
	shotData := runControl(t, "computer", "screenshot", "--out", shotPath).Data(t)
	assert.Equal(t, "s42", shotData["shot_id"])
	saved, err := os.ReadFile(shotPath)
	require.NoError(t, err)
	assert.Equal(t, testPNG, saved)

	ocrData := runControl(t, "computer", "ocr").Data(t)
	assert.Equal(t, "Run Tests", ocrData["text"])
	block := ocrData["blocks"].([]any)[0].(map[string]any)
	assert.Equal(t, "e7", block["ref_id"])
	assert.Equal(t, 0.5, block["confidence"])

	appsData := runControl(t, "computer", "apps").Data(t)
	require.Len(t, appsData["apps"].([]any), 1)

	winData := runControl(t, "computer", "windows").Data(t)
	require.Len(t, winData["windows"].([]any), 1)

	clipData := runControl(t, "computer", "clipboard", "read").Data(t)
	assert.Equal(t, "copied text", clipData["text"])

	pickData := runControl(t, "computer", "pick", "120,90").Data(t)
	pick := pickData["pick"].(map[string]any)
	assert.Equal(t, "pick-1", pick["pick_id"])
	// The quiet output is what the next command takes, as "click" does.
	pickQuiet := runControlText(t, "computer", "pick", "120,90", "--quiet")
	require.Equal(t, cli.ExitOK, pickQuiet.Code, pickQuiet.Stderr)
	assert.Equal(t, pick["ref_id"].(string)+"\n", pickQuiet.Stdout)

	auditData := runControl(t, "computer", "audit").Data(t)
	require.Len(t, auditData["entries"].([]any), 1)
}

func TestComputerCLI_ActionsFetchNonzeroGenerationAndNeverEchoSecrets(t *testing.T) {
	w := newFakeComputerWorker()
	startComputerIPC(t, w)

	// Click with shot-indexed coordinates and --expect-app/--expect-window.
	clickData := runControl(t, "computer", "click", "420,180", "--shot", "s42", "--expect-app", "Example", "--expect-window", "Main").Data(t)
	assert.Equal(t, "click", clickData["action"])
	assert.Equal(t, float64(7), clickData["session_generation"])

	actCalls := w.recorded(leapmuxv1connect.WorkerComputerServiceActOnComputerProcedure)
	require.Len(t, actCalls, 1)
	var gotAct leapmuxv1.ActOnComputerRequest
	require.NoError(t, proto.Unmarshal(actCalls[0].payload, &gotAct))
	assert.Equal(t, uint64(7), gotAct.GetSessionGeneration(), "CLI must fetch current nonzero generation before ActOnComputer")
	require.Len(t, gotAct.GetActions(), 1)
	a := gotAct.GetActions()[0]
	assert.Equal(t, "s42", a.GetClick().GetTarget().GetShot().GetShotId())
	assert.Equal(t, "Example", a.GetExpectApp())
	assert.Equal(t, "Main", a.GetExpectWindow())

	// Secret hygiene: type, fill, and clipboard write must NEVER print the secret in stdout or stderr.
	const secret = "s3cr3t-t0k3n-value-never-log"
	for _, argv := range [][]string{
		{"computer", "type", secret},
		{"computer", "fill", "e2", secret},
		{"computer", "clipboard", "write", secret},
	} {
		res := runControl(t, argv...)
		assert.Equal(t, cli.ExitOK, res.Code, "command %v failed: %s", argv, res.Stderr)
		assert.NotContains(t, res.Stdout, secret, "stdout leaked secret for %v", argv)
		assert.NotContains(t, res.Stderr, secret, "stderr leaked secret for %v", argv)
		// Also verify JSON envelope never contains the secret.
		var env map[string]any
		require.NoError(t, json.Unmarshal([]byte(res.Stdout), &env))
		raw, _ := json.Marshal(env)
		assert.NotContains(t, string(raw), secret)
	}

	// Remaining action subcommands parse and dispatch cleanly.
	runControl(t, "computer", "dblclick", "e1").Data(t)
	runControl(t, "computer", "hover", "e1").Data(t)
	runControl(t, "computer", "move", "10,20").Data(t)
	runControl(t, "computer", "drag", "10,20", "100,200").Data(t)
	runControl(t, "computer", "scroll", "0,-120", "--at", "e1").Data(t)
	runControl(t, "computer", "press", "s", "--modifiers", "meta,shift").Data(t)
	runControl(t, "computer", "menu", "File>Save").Data(t)
	runControl(t, "computer", "app", "open", "Example").Data(t)
	runControl(t, "computer", "app", "focus", "Example").Data(t)
	runControl(t, "computer", "app", "quit", "Example").Data(t)
	runControl(t, "computer", "window", "focus", "w1").Data(t)
	runControl(t, "computer", "window", "move", "w1", "50,60").Data(t)
	runControl(t, "computer", "window", "resize", "w1", "1280x800").Data(t)
	runControl(t, "computer", "window", "close", "w1").Data(t)
	runControl(t, "computer", "record", "start").Data(t)
	runControl(t, "computer", "record", "stop").Data(t)
	runControl(t, "computer", "handoff", "Complete login", "--wait", "--timeout", "10s").Data(t)
	runControl(t, "computer", "bind", "self", "--tab", testComputerTabID).Data(t)
	runControl(t, "computer", "unbind", "--tab", testComputerTabID).Data(t)
	bindCalls := w.recorded(leapmuxv1connect.WorkerComputerServiceBindComputerTabProcedure)
	require.Len(t, bindCalls, 2)
	var bindReq, unbindReq leapmuxv1.BindComputerTabRequest
	require.NoError(t, proto.Unmarshal(bindCalls[0].payload, &bindReq))
	require.NoError(t, proto.Unmarshal(bindCalls[1].payload, &unbindReq))
	assert.Equal(t, "agent-1", bindReq.GetBoundAgentId())
	assert.Empty(t, unbindReq.GetBoundAgentId())

	// bind requires an agent target and refuses non-agent tabs.
	missingArg := runControl(t, "computer", "bind", "--tab", testComputerTabID).requireFailure(t, cli.CodeUsage)
	assert.Equal(t, cli.ExitUsage, cli.ExitCode(missingArg.Code))
	nonAgent := runControl(t, "computer", "bind", testComputerTabID, "--tab", testComputerTabID).requireFailure(t, cli.CodeUsage)
	assert.Equal(t, cli.ExitUsage, cli.ExitCode(nonAgent.Code))
}

func TestComputerCLI_ExitCodes4To7AndBatchRunAbort(t *testing.T) {
	w := newFakeComputerWorker()
	startComputerIPC(t, w)

	// Exit 4 (NotFound): missing ref in read.
	f4 := runControl(t, "computer", "read", "e999").requireFailure(t, cli.CodeNotFound)
	assert.Equal(t, 4, cli.ExitCode(f4.Code))
	hints := strings.Join(f4.Hints, "\n")
	assert.Contains(t, hints, "until the next snapshot or find", "a find replaces the refs of a snapshot")
	assert.Contains(t, hints, "until the next ocr")

	// Exit 5 (ComputerRefused): Worker returns computer-domain FailedPrecondition.
	w.answers[leapmuxv1connect.WorkerComputerServiceActOnComputerProcedure] = func([]byte) (proto.Message, error) {
		return nil, &channelwire.RPCError{
			Code:    int32(codes.FailedPrecondition),
			Domain:  leapmuxv1.RpcErrorDomain_RPC_ERROR_DOMAIN_COMPUTER,
			Reason:  leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_COMPUTER_AWAITING_HANDBACK,
			Message: "session is paused awaiting explicit handback",
		}
	}
	f5 := runControl(t, "computer", "click", "e1").requireFailure(t, cli.CodeComputerRefused)
	assert.Equal(t, 5, cli.ExitCode(f5.Code))

	// Exit 6 (Timeout): WaitForComputer returns matched=false.
	w.answers[leapmuxv1connect.WorkerComputerServiceWaitForComputerProcedure] = func([]byte) (proto.Message, error) {
		return &leapmuxv1.WaitForComputerResponse{Matched: false, SessionGeneration: 7}, nil
	}
	f6 := runControl(t, "computer", "wait", "--text", "NeverAppears", "--timeout", "1s").requireFailure(t, cli.CodeTimeout)
	assert.Equal(t, 6, cli.ExitCode(f6.Code))

	// Exit 7 (Unavailable): companion disconnected.
	w.answers[leapmuxv1connect.WorkerComputerServiceInspectComputerProcedure] = func([]byte) (proto.Message, error) {
		return nil, &channelwire.RPCError{
			Code:    int32(codes.Unavailable),
			Domain:  leapmuxv1.RpcErrorDomain_RPC_ERROR_DOMAIN_COMPUTER,
			Reason:  leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_COMPUTER_UNAVAILABLE,
			Message: "companion disconnected",
		}
	}
	f7 := runControl(t, "computer", "snapshot").requireFailure(t, cli.CodeUnavailable)
	assert.Equal(t, 7, cli.ExitCode(f7.Code))

	// Batch `run`: aborts at first failing line (line 2) with its exact exit code (5) and never executes line 3.
	delete(w.answers, leapmuxv1connect.WorkerComputerServiceInspectComputerProcedure)
	var calledMethods []string
	w.answers[leapmuxv1connect.WorkerComputerServiceActOnComputerProcedure] = func(payload []byte) (proto.Message, error) {
		var req leapmuxv1.ActOnComputerRequest
		_ = proto.Unmarshal(payload, &req)
		kind := computeraction.Verb(req.GetActions()[0])
		calledMethods = append(calledMethods, kind)
		if kind == "move" {
			return nil, &channelwire.RPCError{
				Code:    int32(codes.FailedPrecondition),
				Domain:  leapmuxv1.RpcErrorDomain_RPC_ERROR_DOMAIN_COMPUTER,
				Reason:  leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_COMPUTER_HOST_PAUSED,
				Message: "paused",
			}
		}
		return &leapmuxv1.ActOnComputerResponse{SessionGeneration: 7}, nil
	}
	script := "click e1\nhover e1\npress Enter\n"
	res := runControlIn(t, script, "computer", "run")
	assert.Equal(t, 5, res.Code)
	assert.Equal(t, []string{"click", "move"}, calledMethods, "batch run must abort before line 3")
}

func TestBulkCloseGuard_ComputerTabUsesCheckComputerCloseAndSkipsGitInspect(t *testing.T) {
	w := newFakeComputerWorker()
	state := newStateBuilder().
		workspace("ws-1", "root-1").
		leafNode("root-1", "", "m").
		tabOnWorker("agent-1", "root-1", "worker-A", leapmuxv1.TabType_TAB_TYPE_AGENT).
		tabOnWorker(testComputerTabID, "root-1", "worker-A", leapmuxv1.TabType_TAB_TYPE_COMPUTER).
		st
	rows := []*leapmuxv1.WorkspaceTab{
		testAgentTabRow(),
		{
			Tab:         &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_COMPUTER, TabId: testComputerTabID},
			TileId:      "root-1",
			WorkerId:    "worker-A",
			WorkspaceId: "ws-1",
		},
	}
	startSpawnIPC(t, &recordingHub{}, w, func(r *controlipc.Router) {
		r.Hub = &phase3bHub{fn: func(method string, body []byte) (proto.Message, error) {
			switch method {
			case leapmuxv1connect.WorkspaceServiceLocateTabProcedure:
				var req leapmuxv1.LocateTabRequest
				_ = proto.Unmarshal(body, &req)
				for _, row := range rows {
					if row.GetTab().GetTabId() == req.GetTabId() {
						return &leapmuxv1.LocateTabResponse{Tab: row}, nil
					}
				}
				return nil, connect.NewError(connect.CodeNotFound, "tab not found")
			case leapmuxv1connect.WorkspaceServiceGetWorkspaceProcedure:
				return &leapmuxv1.GetWorkspaceResponse{Workspace: &leapmuxv1.Workspace{Id: "ws-1"}}, nil
			case leapmuxv1connect.LayoutServiceGetLayoutSnapshotProcedure:
				return &leapmuxv1.GetLayoutSnapshotResponse{Snapshot: state}, nil
			case leapmuxv1connect.LayoutServiceExecuteLayoutCommandsProcedure:
				w.mu.Lock()
				checks := len(w.checkComputerCloseReqs)
				w.mu.Unlock()
				if checks == 0 {
					return nil, errors.New("the close reached the Hub before the Worker checked the Computer tab")
				}
				return committedLayoutCommandsResponse(body, 1)
			default:
				return &leapmuxv1.ListTabsResponse{Tabs: rows}, nil
			}
		}}
	})
	t.Setenv(controlenv.WorkerIDVariable, "worker-A")
	t.Setenv(controlenv.TabIDVariable, "agent-1")

	// 1. Active Computer session refuses close with exit 5 even when --allow-busy is set,
	//    and TAB_TYPE_COMPUTER is never sent to WorkerGitService.InspectTabsClose.
	w.answers[leapmuxv1connect.WorkerComputerServiceCheckComputerCloseProcedure] = func(payload []byte) (proto.Message, error) {
		var req leapmuxv1.CheckComputerCloseRequest
		_ = proto.Unmarshal(payload, &req)
		w.mu.Lock()
		w.checkComputerCloseReqs = append(w.checkComputerCloseReqs, &req)
		w.mu.Unlock()
		if !req.GetForce() {
			return &leapmuxv1.CheckComputerCloseResponse{
				ActiveTabIds:  req.GetTabIds(),
				RefusalReason: "Computer tab has active control; pass --force to close",
			}, nil
		}
		return &leapmuxv1.CheckComputerCloseResponse{}, nil
	}

	f := runControl(t, "tab", "close", testComputerTabID, "--allow-busy").requireFailure(t, cli.CodeComputerRefused)
	assert.Equal(t, 5, cli.ExitCode(f.Code))
	assert.Contains(t, f.Message, "active control")

	w.mu.Lock()
	assert.NotEmpty(t, w.checkComputerCloseReqs, "CheckComputerClose must be called for TAB_TYPE_COMPUTER")
	for _, gitTab := range w.inspectGitTabsReceived {
		assert.NotEqual(t, leapmuxv1.TabType_TAB_TYPE_COMPUTER, gitTab.GetTabType(), "TAB_TYPE_COMPUTER must be excluded from Git InspectTabsClose")
	}
	w.mu.Unlock()

	// 2. With --force, one check receives Force=true and succeeds.
	w.mu.Lock()
	w.checkComputerCloseReqs = nil
	w.mu.Unlock()
	res := runControl(t, "computer", "close", "--tab", testComputerTabID, "--force")
	require.Equal(t, cli.ExitOK, res.Code, "forced computer close failed: %s", res.Stderr)
	require.Len(t, w.recorded(leapmuxv1connect.WorkerTabServiceCloseTabProcedure), 1)
	w.mu.Lock()
	defer w.mu.Unlock()
	require.Len(t, w.checkComputerCloseReqs, 1)
	assert.True(t, w.checkComputerCloseReqs[0].GetForce())
}

func TestComputerOpenDefaultsToIsolatedDesktopOnLinux(t *testing.T) {
	w := newFakeComputerWorker()
	startComputerIPC(t, w)
	w.answers[leapmuxv1connect.WorkerComputerServiceGetComputerAvailabilityProcedure] = func([]byte) (proto.Message, error) {
		return &leapmuxv1.ComputerAvailability{Os: "linux", VirtualModeAvailable: true}, nil
	}
	assert.Equal(t, "virtual", runControl(t, "computer", "open").Data(t)["mode"])
	assert.Equal(t, "physical", runControl(t, "computer", "open", "--mode", "physical").Data(t)["mode"])
}

func TestComputerScrollDistinguishesOriginFromCurrentPointer(t *testing.T) {
	w := newFakeComputerWorker()
	startComputerIPC(t, w)
	runControl(t, "computer", "scroll", "0,120").Data(t)
	runControl(t, "computer", "scroll", "0,120", "--at", "0,0").Data(t)
	actions := w.actions(t)
	require.Len(t, actions, 2)
	assert.Nil(t, actions[0].GetInput().GetScroll().GetTarget(), "the wheel turns at the pointer")
	requireProtoEqual(t, computeraction.At(0, 0), actions[1].GetInput().GetScroll().GetTarget())
}

// Each snapshot gives new refs, so a read through a new snapshot would never find the ref.
func TestComputerReadAsksForTheKeptElement(t *testing.T) {
	w := newFakeComputerWorker()
	startComputerIPC(t, w)
	element := runControl(t, "computer", "read", "@e1").Data(t)["element"].(map[string]any)
	assert.Equal(t, "Run Tests", element["name"])

	unknown := runControl(t, "computer", "read", "e999")
	unknown.requireFailure(t, cli.CodeNotFound)
	assert.Contains(t, unknown.Stdout, "leapmux computer snapshot")
	for i, ref := range []string{"e1", "e999"} {
		assert.Equal(t, ref, w.inspections(t)[i].GetElement())
	}
}

// The companion searches, because a snapshot has no room for each element of a web page.
func TestComputerFindAsksTheCompanionToSearch(t *testing.T) {
	w := newFakeComputerWorker()
	startComputerIPC(t, w)
	for _, tc := range []struct {
		args []string
		want *leapmuxv1.ComputerFindQuery
	}{
		{[]string{" Run Tests "}, &leapmuxv1.ComputerFindQuery{Text: "Run Tests", Limit: 20}},
		{[]string{"save", "--role", "push button"}, &leapmuxv1.ComputerFindQuery{Text: "save", Role: "push button", Limit: 20}},
		{[]string{"--role", "link"}, &leapmuxv1.ComputerFindQuery{Role: "link", Limit: 20}},
		{[]string{" ", "--role", "link"}, &leapmuxv1.ComputerFindQuery{Role: "link", Limit: 20}},
		{[]string{"save", "--limit", "0"}, &leapmuxv1.ComputerFindQuery{Text: "save"}},
		{[]string{"save", "--limit", "500", "--display", "d2"}, &leapmuxv1.ComputerFindQuery{Text: "save", Limit: 200, DisplayId: "d2"}},
	} {
		runControl(t, append([]string{"computer", "find"}, tc.args...)...).Data(t)
		requests := w.inspections(t)
		requireProtoEqual(t, tc.want, requests[len(requests)-1].GetFind())
	}
	count := len(w.inspections(t))
	for _, args := range [][]string{nil, {" "}, {"", "--role", " "}, {"save", "--limit", "-1"}, {"two", "texts"}} {
		runControl(t, append([]string{"computer", "find"}, args...)...).requireFailure(t, cli.CodeUsage)
	}
	assert.Len(t, w.inspections(t), count)
}

func TestComputerClickAcceptsAnOCRRef(t *testing.T) {
	w := newFakeComputerWorker()
	startComputerIPC(t, w)
	block := runControl(t, "computer", "ocr").Data(t)["blocks"].([]any)[0].(map[string]any)
	ref, _ := block["ref_id"].(string)
	require.NotEmpty(t, ref)
	runControl(t, "computer", "click", ref).Data(t)
	assert.Equal(t, "e7", w.actions(t)[0].GetClick().GetTarget().GetRefId())
}

func TestComputerActsOnAPartOfARecognizedLine(t *testing.T) {
	w := newFakeComputerWorker()
	startComputerIPC(t, w)
	for target, want := range map[string]*leapmuxv1.ComputerLinePart{
		"e12:Save As": {RefId: "e12", Text: "Save As"},
		"@e3: 保存 ":    {RefId: "e3", Text: "保存"},
		// Only the first colon ends the ref.
		"e4:14:30": {RefId: "e4", Text: "14:30"},
	} {
		for _, args := range [][]string{{"click", target}, {"dblclick", target}, {"hover", target}, {"scroll", "0,120", "--at", target}} {
			runControl(t, append([]string{"computer"}, args...)...).Data(t)
			actions := w.actions(t)
			action := actions[len(actions)-1]
			sent := cmp.Or(action.GetClick().GetTarget(), action.GetInput().GetMove(), action.GetInput().GetScroll().GetTarget())
			requireProtoEqual(t, want, sent.GetLinePart())
		}
	}
	count := len(w.actions(t))
	for _, args := range [][]string{
		{"click", "e12:"}, {"click", "e12: "}, {"click", ":Save"}, {"click", "x12:Save"},
		// A part has its own place, so a screenshot or a coordinate space says nothing about it.
		{"click", "e12:Save", "--shot", "s1"}, {"fill", "e12:Name", "text"},
	} {
		runControl(t, append([]string{"computer"}, args...)...).requireFailure(t, cli.CodeUsage)
	}
	assert.Len(t, w.actions(t), count)
}

// An absent result must never look like an empty screen.
func TestComputerReadCommandsRefuseAReplyWithoutTheirResult(t *testing.T) {
	w := newFakeComputerWorker()
	startComputerIPC(t, w)
	shot := filepath.Join(t.TempDir(), "shot.png")
	for _, args := range [][]string{
		{"displays"}, {"apps"}, {"windows"}, {"snapshot"}, {"find", "Start"}, {"read", "e1"}, {"ocr"}, {"clipboard", "read"}, {"screenshot", "--out", shot},
	} {
		for name, reply := range map[string]*leapmuxv1.InspectComputerResponse{
			"no result": {},
			// No command reads the result of this one.
			"another result": {Result: &leapmuxv1.InspectComputerResponse_Screenshot{Screenshot: &leapmuxv1.ComputerScreenshot{ShotId: "s1"}}},
		} {
			w.answerInspect(reply)
			out := runControl(t, append([]string{"computer"}, args...)...)
			failure := out.requireFailure(t, cli.CodeInternal)
			assert.Contains(t, failure.Message, "the companion did not return", "%v with %s", args, name)
		}
	}
	assert.NoFileExists(t, shot)
}

func TestAnEmptyComputerResultIsAnEmptyList(t *testing.T) {
	w := newFakeComputerWorker()
	startComputerIPC(t, w)
	for _, tc := range []struct {
		args  []string
		reply *leapmuxv1.InspectComputerResponse
		want  string
	}{
		{[]string{"displays"}, &leapmuxv1.InspectComputerResponse{Result: &leapmuxv1.InspectComputerResponse_Displays{Displays: &leapmuxv1.ComputerDisplayList{}}}, `"displays":[]`},
		{[]string{"apps"}, &leapmuxv1.InspectComputerResponse{Result: &leapmuxv1.InspectComputerResponse_Apps{Apps: &leapmuxv1.ComputerAppList{}}}, `"apps":[]`},
		{[]string{"windows"}, &leapmuxv1.InspectComputerResponse{Result: &leapmuxv1.InspectComputerResponse_Windows{Windows: &leapmuxv1.ComputerWindowList{}}}, `"windows":[]`},
		{[]string{"snapshot"}, &leapmuxv1.InspectComputerResponse{Result: &leapmuxv1.InspectComputerResponse_Snapshot{Snapshot: &leapmuxv1.ComputerSnapshot{}}}, `"text":"","elements":[]`},
		{[]string{"find", "Start"}, &leapmuxv1.InspectComputerResponse{Result: &leapmuxv1.InspectComputerResponse_Find{Find: &leapmuxv1.ComputerSnapshot{}}}, `"query":"Start","matches":[],"truncated":false`},
		{[]string{"ocr"}, &leapmuxv1.InspectComputerResponse{Result: &leapmuxv1.InspectComputerResponse_Ocr{Ocr: &leapmuxv1.ComputerRecognizedText{}}}, `"text":"","blocks":[],"truncated":false`},
		{[]string{"clipboard", "read"}, &leapmuxv1.InspectComputerResponse{Result: &leapmuxv1.InspectComputerResponse_Clipboard{}}, `"text":""`},
	} {
		w.answerInspect(tc.reply)
		out := runControl(t, append([]string{"computer"}, tc.args...)...)
		require.Equal(t, cli.ExitOK, out.Code, out.Stderr)
		assert.Equal(t, `{"data":{"tab_id":"`+testComputerTabID+`","session_generation":7,`+tc.want+`}}`+"\n", out.Stdout, "%v", tc.args)
	}
	w.setAnswer(leapmuxv1connect.WorkerComputerServiceListComputerAuditLogProcedure, func([]byte) (proto.Message, error) {
		return &leapmuxv1.ListComputerAuditLogResponse{}, nil
	})
	assert.Equal(t, `{"data":{"entries":[]}}`+"\n", runControl(t, "computer", "audit").Stdout)
}

func TestComputerScreenshotNeverReplacesAnEarlierDefaultFile(t *testing.T) {
	w := newFakeComputerWorker()
	startComputerIPC(t, w)
	dir, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	t.Chdir(dir)
	paths := map[string]bool{}
	for range 3 {
		path := runControl(t, "computer", "screenshot").Data(t)["path"].(string)
		assert.True(t, filepath.IsAbs(path), path)
		assert.Equal(t, filepath.Join(dir, ".leapmux", "tmp", "computer"), filepath.Dir(path))
		data, err := os.ReadFile(path)
		require.NoError(t, err)
		assert.Equal(t, testPNG, data)
		paths[path] = true
	}
	assert.Len(t, paths, 3)

	chosen := runControl(t, "computer", "screenshot", "--out", filepath.Join("rel", "shot.png")).Data(t)["path"]
	assert.Equal(t, filepath.Join(dir, "rel", "shot.png"), chosen)
}

func TestComputerOpenTellsWhoControlsTheNewTab(t *testing.T) {
	const nobody, local = leapmuxv1.ComputerController_COMPUTER_CONTROLLER_NOBODY, leapmuxv1.ComputerController_COMPUTER_CONTROLLER_LOCAL
	for _, tc := range []struct {
		name, mode string
		controller leapmuxv1.ComputerController
		listFails  bool
		want       any
		text       string
	}{
		{name: "a virtual desktop", mode: "virtual", controller: nobody, want: "nobody", text: "(mode=virtual controller=nobody)"},
		{name: "a physical desktop", mode: "physical", controller: local, want: "local", text: "(mode=physical controller=local)"},
		{name: "the Worker does not tell it", mode: "virtual", listFails: true, text: "(mode=virtual)"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := newFakeComputerWorker()
			startComputerIPC(t, w).locateTab = testAgentTabRow()
			var opened string
			w.setAnswer(leapmuxv1connect.WorkerPrivateServiceRegisterTabPayloadProcedure, func(payload []byte) (proto.Message, error) {
				var req leapmuxv1.RegisterTabPayloadRequest
				if err := proto.Unmarshal(payload, &req); err != nil {
					return nil, err
				}
				opened = req.GetCreation().GetTabId()
				return &leapmuxv1.RegisterTabPayloadResponse{Publication: &leapmuxv1.PublishedTab{
					Tab: &leapmuxv1.TabIdent{TabId: opened, TabType: leapmuxv1.TabType_TAB_TYPE_COMPUTER}, TileId: "root-1",
					WorkspaceId: req.GetCreation().GetPlacement().GetWorkspaceId(), Position: "n",
				}}, nil
			})
			w.setAnswer(leapmuxv1connect.WorkerComputerServiceListComputerSessionsProcedure, func([]byte) (proto.Message, error) {
				if tc.listFails {
					return nil, &channelwire.RPCError{Code: int32(codes.Internal), Message: "the list failed"}
				}
				return &leapmuxv1.ListComputerSessionsResponse{Sessions: []*leapmuxv1.ComputerState{{TabId: opened, Controller: tc.controller}}}, nil
			})
			data := runControl(t, "computer", "open", "--mode", tc.mode).Data(t)
			assert.Equal(t, opened, data["tab_id"])
			assert.Equal(t, tc.want, data["controller"])
			text := runControlText(t, "computer", "open", "--mode", tc.mode)
			assert.Contains(t, text.Stdout, tc.text)
		})
	}
}

func TestComputerStatusShowsADesktopThatNobodyControls(t *testing.T) {
	w := newFakeComputerWorker()
	startComputerIPC(t, w)
	w.answerSessions(&leapmuxv1.ComputerState{
		TabId: testComputerTabID, Mode: leapmuxv1.ComputerSessionMode_COMPUTER_SESSION_MODE_VIRTUAL,
		Status: leapmuxv1.ComputerSessionStatus_COMPUTER_SESSION_STATUS_ACTIVE, Controller: leapmuxv1.ComputerController_COMPUTER_CONTROLLER_NOBODY,
	})
	for _, command := range []string{"status", "list"} {
		assert.Contains(t, runControlText(t, "computer", command).Stdout, "controller=nobody")
	}
	assert.Equal(t, "nobody", runControl(t, "computer", "status").Data(t)["controller"])
}

func TestComputerWaitForARecognizedTextTellsThatTheScreenIsNotComplete(t *testing.T) {
	const incomplete = "The computer could not read the complete display in time. Make the window smaller, or wait for an element with `--text`."
	for truncated, hints := range map[bool][]string{true: {incomplete}, false: nil} {
		w := newFakeComputerWorker()
		startComputerIPC(t, w)
		w.setAnswer(leapmuxv1connect.WorkerComputerServiceWaitForComputerProcedure, func([]byte) (proto.Message, error) {
			return &leapmuxv1.WaitForComputerResponse{SessionGeneration: 7, Truncated: truncated}, nil
		})
		failure := runControl(t, "computer", "wait", "--ocr", "Build succeeded", "--timeout", "1s").requireFailure(t, cli.CodeTimeout)
		assert.Equal(t, hints, failure.Hints)
		assert.Equal(t, 6, cli.ExitCode(failure.Code))
	}
}

func TestComputerOCRTellsWhatItCouldNotRead(t *testing.T) {
	for name, tc := range map[string]struct {
		recognized *leapmuxv1.ComputerRecognizedText
		want       string
	}{
		"no line was ready": {&leapmuxv1.ComputerRecognizedText{Truncated: true},
			"The computer could not read a line in time, so this says nothing about the text of the screen. Try again, or make the window smaller.\n"},
		"only the first lines": {&leapmuxv1.ComputerRecognizedText{Text: "First line", Blocks: []*leapmuxv1.ComputerTextBlock{{Text: "First line"}}, Truncated: true},
			"First line\n"},
		"each line": {&leapmuxv1.ComputerRecognizedText{Text: "First line", Blocks: []*leapmuxv1.ComputerTextBlock{{Text: "First line"}}}, "First line\n"},
	} {
		t.Run(name, func(t *testing.T) {
			w := newFakeComputerWorker()
			startComputerIPC(t, w)
			w.setAnswer(leapmuxv1connect.WorkerComputerServiceInspectComputerProcedure, func([]byte) (proto.Message, error) {
				return &leapmuxv1.InspectComputerResponse{SessionGeneration: 7, Result: &leapmuxv1.InspectComputerResponse_Ocr{Ocr: tc.recognized}}, nil
			})
			output := runControlText(t, "computer", "ocr").Stdout
			if tc.recognized.Truncated && len(tc.recognized.Blocks) > 0 {
				assert.True(t, strings.HasPrefix(output, "note: The computer could not read the complete display in time"))
				_, output, _ = strings.Cut(output, "\n")
			}
			_, text, found := strings.Cut(output, "\n")
			require.True(t, found)
			assert.Equal(t, tc.want, text)
		})
	}
}

func TestComputerWaitForControlThatEndsTellsWhatIsMissing(t *testing.T) {
	w := newFakeComputerWorker()
	startComputerIPC(t, w)
	w.setAnswer(leapmuxv1connect.WorkerComputerServiceWaitForComputerProcedure, func([]byte) (proto.Message, error) {
		return &leapmuxv1.WaitForComputerResponse{SessionGeneration: 7}, nil
	})
	failure := runControl(t, "computer", "wait", "--agent-control", "--timeout", "1s").requireFailure(t, cli.CodeTimeout)
	assert.Equal(t, []string{"a user must give control to the agent in the Computer tab first; then wait again"}, failure.Hints)
}

func TestComputerDefaultTabIsTheOneThatTheWorkerSelects(t *testing.T) {
	list := func(t *testing.T, call fakeBrowserCall) *leapmuxv1.ListComputerSessionsRequest {
		return decodeCall(t, call, &leapmuxv1.ListComputerSessionsRequest{}).(*leapmuxv1.ListComputerSessionsRequest)
	}

	t.Run("reads and closes no tab when the Worker selects none", func(t *testing.T) {
		w := newFakeComputerWorker()
		startComputerIPC(t, w)
		w.setAnswer(leapmuxv1connect.WorkerComputerServiceListComputerSessionsProcedure, func([]byte) (proto.Message, error) {
			return nil, &channelwire.RPCError{Code: int32(codes.NotFound), Domain: leapmuxv1.RpcErrorDomain_RPC_ERROR_DOMAIN_COMPUTER, Message: "this tab has no Computer tab"}
		})
		for _, args := range [][]string{{"snapshot"}, {"click", "e1"}, {"status"}, {"close", "--force"}} {
			failure := runControl(t, append([]string{"computer"}, args...)...)
			failure.requireFailure(t, cli.CodeNotFound)
			assert.Contains(t, failure.Stdout, "leapmux computer open")
		}
		assert.Empty(t, w.inspections(t))
		assert.Empty(t, w.actions(t))
		assert.Empty(t, w.recorded(leapmuxv1connect.WorkerTabServiceCloseTabProcedure))
		for _, call := range w.recorded(leapmuxv1connect.WorkerComputerServiceListComputerSessionsProcedure) {
			request := list(t, call)
			require.NotNil(t, request.TabId, "an absent tab ID would select the tabs of every agent")
			assert.Empty(t, request.GetTabId())
		}
	})

	t.Run("refuses an answer with more than one tab", func(t *testing.T) {
		w := newFakeComputerWorker()
		startComputerIPC(t, w)
		w.answerSessions(&leapmuxv1.ComputerState{TabId: testComputerTabID}, &leapmuxv1.ComputerState{TabId: fullTestID("other")})
		runControl(t, "computer", "snapshot").requireFailure(t, cli.CodeInternal)
		assert.Empty(t, w.inspections(t))
	})

	t.Run("uses a new tab that has no session yet", func(t *testing.T) {
		w := newFakeComputerWorker()
		startComputerIPC(t, w)
		w.answerSessions(&leapmuxv1.ComputerState{TabId: testComputerTabID, Status: leapmuxv1.ComputerSessionStatus_COMPUTER_SESSION_STATUS_OFFLINE})
		runControl(t, "computer", "snapshot").Data(t)
		assert.Equal(t, testComputerTabID, w.inspections(t)[0].GetTabId())
		assert.Equal(t, "offline", runControl(t, "computer", "status").Data(t)["status"])
		// The first action starts the session to learn its generation.
		runControl(t, "computer", "click", "e1").Data(t)
		require.Len(t, w.actions(t), 1)
	})

	t.Run("reads the session once for one action", func(t *testing.T) {
		w := newFakeComputerWorker()
		startComputerIPC(t, w)
		runControl(t, "computer", "click", "e1").Data(t)
		assert.Len(t, w.recorded(leapmuxv1connect.WorkerComputerServiceListComputerSessionsProcedure), 1)
		runControl(t, "computer", "click", "e1", "--tab", testComputerTabID).Data(t)
		calls := w.recorded(leapmuxv1connect.WorkerComputerServiceListComputerSessionsProcedure)
		require.Len(t, calls, 2)
		assert.Equal(t, testComputerTabID, list(t, calls[1]).GetTabId())
	})

	t.Run("reports the failure of the list call", func(t *testing.T) {
		w := newFakeComputerWorker()
		startComputerIPC(t, w)
		w.setAnswer(leapmuxv1connect.WorkerComputerServiceListComputerSessionsProcedure, func([]byte) (proto.Message, error) {
			return nil, &channelwire.RPCError{Code: int32(codes.Internal), Message: "the list failed"}
		})
		failure := runControl(t, "computer", "click", "e1", "--tab", testComputerTabID).requireFailure(t, cli.CodeInternal)
		assert.Contains(t, failure.Message, "the list failed")
		assert.Empty(t, w.inspections(t))
	})
}

func TestComputerRefusalForAnotherBoundAgentIsNotAMissingScope(t *testing.T) {
	w := newFakeComputerWorker()
	startComputerIPC(t, w)
	refuse := func(reason leapmuxv1.RpcErrorReason) {
		w.setAnswer(leapmuxv1connect.WorkerComputerServiceActOnComputerProcedure, func([]byte) (proto.Message, error) {
			return nil, &channelwire.RPCError{
				Code: int32(codes.PermissionDenied), Domain: leapmuxv1.RpcErrorDomain_RPC_ERROR_DOMAIN_COMPUTER, Reason: reason, Message: "refused",
			}
		})
	}
	refuse(leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_COMPUTER_LEASE_HELD)
	held := runControl(t, "computer", "click", "e1")
	failure := held.requireFailure(t, cli.CodeComputerRefused)
	assert.Equal(t, cli.ExitRefused, held.Code)
	// An agent follows a hint, so the hint must not ask it to undo the choice of the user.
	assert.Equal(t, []string{`The user can have chosen another agent for this tab. Open your own with "leapmux computer open". ` +
		`Take this one with "leapmux computer bind self --tab <tab>" only when the user asks for it.`}, failure.Hints)

	refuse(leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_UNSPECIFIED)
	runControl(t, "computer", "click", "e1").requireFailure(t, cli.CodePermissionDenied)
}

// An agent must not ask the user for a handback, because the session continues by itself.
func TestAnInterruptionIsAFailureThatTheAgentCanRepeatLater(t *testing.T) {
	const message = "The display of this Mac sleeps."
	w := newFakeComputerWorker()
	startComputerIPC(t, w)
	interrupted := func([]byte) (proto.Message, error) {
		return nil, &channelwire.RPCError{
			Code: int32(codes.FailedPrecondition), Domain: leapmuxv1.RpcErrorDomain_RPC_ERROR_DOMAIN_COMPUTER,
			Reason: leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_COMPUTER_INTERRUPTED, Message: message,
		}
	}
	w.setAnswer(leapmuxv1connect.WorkerComputerServiceActOnComputerProcedure, interrupted)
	w.setAnswer(leapmuxv1connect.WorkerComputerServiceInspectComputerProcedure, interrupted)
	for _, tc := range []struct {
		args      []string
		retryable bool
	}{
		{[]string{"click", "e1"}, true},
		{[]string{"snapshot"}, true},
		// A part of the text can have arrived.
		{[]string{"type", "hello"}, false},
	} {
		out := runControl(t, append([]string{"computer"}, tc.args...)...)
		failure := out.requireFailure(t, cli.CodeUnavailable)
		assert.Equal(t, cli.ExitUnavailable, out.Code, "%v", tc.args)
		assert.Equal(t, message, failure.Message)
		assert.Equal(t, tc.retryable, strings.Contains(out.Stdout, `"retryable":true`), "%v: %s", tc.args, out.Stdout)
		assert.Contains(t, out.Stdout, "leapmux computer status")
	}

	state := &leapmuxv1.ComputerState{TabId: testComputerTabID, Status: leapmuxv1.ComputerSessionStatus_COMPUTER_SESSION_STATUS_ACTIVE, Interruption: message}
	w.answerSessions(state)
	assert.Contains(t, runControl(t, "computer", "status").Stdout, `"interruption":"`+message+`"`)
	var text strings.Builder
	require.NoError(t, computerStateViewOf(state).RenderText(&text))
	assert.Contains(t, text.String(), "interrupted: "+message)
}

// A user can type secret text at the wrong place, so no usage error repeats the command line.
func TestComputerUsageErrorsNeverRepeatTheCommandLine(t *testing.T) {
	const secret = "hunter2-secret"
	w := newFakeComputerWorker()
	startComputerIPC(t, w)
	for _, args := range [][]string{
		{"type", "my", secret},
		{"type", "-" + secret},
		{"type", "--" + secret},
		{"fill", secret, "e2"},
		{"fill", "e2", "my", secret},
		{"clipboard", "write", "my", secret},
		{"clipboard", secret},
		{"clipboard", "read", secret},
		{secret},
		{"click", secret},
		{"click", secret + ",1"},
		{"click", "e1", "--button", secret},
		{"click", "e1", "--modifiers", secret},
		{"click", "e1", "--coord-space", secret},
		{"click", "e1", "--generation", secret},
		{"move", secret},
		{"drag", secret, "1,1"},
		{"scroll", "1," + secret},
		{"window", "move", "w1", secret},
		{"window", "resize", "w1", secret},
		{"window", "resize", "w1", secret + "x1"},
		{"pick", secret},
		{"press", secret + "+s"},
		{"press", "s", "--modifiers", secret},
		{"read", secret},
		{"open", "--mode", secret},
		{"press", "s", secret},
		{"handoff", "Sign in", secret},
	} {
		out := runControl(t, append([]string{"computer"}, args...)...)
		assert.Equal(t, cli.ExitUsage, out.Code, "%v: %s", args, out.Stderr)
		assert.NotContains(t, out.Stdout+out.Stderr, secret, "%v", args)
		assert.NotContains(t, out.Stdout+out.Stderr, "hunter2", "%v", args)
	}
	for _, line := range []string{
		`tpye "` + secret + `"`,
		secret,
		"type my " + secret,
		"type -" + secret,
		"fill " + secret + " e2",
		"clipboard " + secret,
		"clipboard write my " + secret,
	} {
		out := runControlIn(t, "click e1\n"+line+"\n", "computer", "run")
		assert.Equal(t, cli.ExitUsage, out.Code, "%s: %s", line, out.Stderr)
		assert.NotContains(t, out.Stdout+out.Stderr, "hunter2", line)
		assert.Contains(t, out.Stderr, "line 2")
	}
}

func TestComputerPointsAndDeltasCanStartWithAMinusSign(t *testing.T) {
	w := newFakeComputerWorker()
	startComputerIPC(t, w)
	for _, args := range [][]string{
		{"scroll", "-120,0"},
		{"scroll", "-.5,-3", "--at", "-10,20"},
		{"move", "--expect-app", "Example", "-100,20"},
		{"click", "-100,-20", "--button", "right"},
		{"drag", "-1,2", "-3,4", "--modifiers", "shift"},
		{"window", "move", "w1", "-50,60"},
	} {
		runControl(t, append([]string{"computer"}, args...)...).Data(t)
	}
	expected := []*leapmuxv1.ComputerAction{
		computeraction.Input(computeraction.Scroll(nil, -120, 0)),
		computeraction.Input(computeraction.Scroll(computeraction.At(-10, 20), -0.5, -3)),
		computeraction.Input(computeraction.Move(computeraction.At(-100, 20))),
		computeraction.Click(computeraction.At(-100, -20), leapmuxv1.ComputerMouseButton_COMPUTER_MOUSE_BUTTON_RIGHT, 1),
		computeraction.Drag(computeraction.At(-1, 2), computeraction.At(-3, 4), leapmuxv1.ComputerMouseButton_COMPUTER_MOUSE_BUTTON_LEFT, computerShift),
		computeraction.WindowMove("w1", -50, 60),
	}
	expected[2].ExpectApp = "Example"
	actions := w.actions(t)
	require.Len(t, actions, len(expected))
	for i, want := range expected {
		requireProtoEqual(t, want, actions[i])
	}

	out := runControlIn(t, "scroll -120,0\nmove -100,20 --expect-app Example\n", "computer", "run", "--tab", testComputerTabID)
	require.Equal(t, cli.ExitOK, out.Code, out.Stderr)
	require.Len(t, w.actions(t), 8)
	requireProtoEqual(t, expected[2], w.actions(t)[7])

	runControl(t, "computer", "pick", "-5,-6").Data(t)
	picks := w.recorded(leapmuxv1connect.WorkerComputerServiceHitTestComputerElementProcedure)
	require.Len(t, picks, 1)
	requireProtoEqual(t, &leapmuxv1.HitTestComputerElementRequest{TabId: testComputerTabID, X: -5, Y: -6}, decodeCall(t, picks[0], &leapmuxv1.HitTestComputerElementRequest{}))
}

func TestComputerActionsRefuseCoordinateFlagsThatHaveNoEffect(t *testing.T) {
	w := newFakeComputerWorker()
	startComputerIPC(t, w)
	for _, args := range [][]string{
		{"click", "e1", "--shot", "s1"},
		{"click", "e1", "--coord-space", "logical"},
		{"click", "1,2", "--shot", "s1", "--coord-space", "logical"},
		{"click", "1,2", "--coord-space", "shot"},
		{"move", "1,2", "--shot", "s1", "--coord-space", "normalized"},
		{"drag", "1,2", "3,4", "--coord-space", "shot"},
		{"scroll", "0,1", "--shot", "s1"},
		{"scroll", "0,1", "--at", "e1", "--shot", "s1"},
		{"window", "move", "w1", "1,2", "--coord-space", "normalized"},
		{"press", "Enter", "--shot", "s1"},
		{"record", "start", "--shot", "s1"},
	} {
		runControl(t, append([]string{"computer"}, args...)...).requireFailure(t, cli.CodeUsage)
	}
	assert.Empty(t, w.actions(t))

	runControl(t, "computer", "move", "1,2", "--shot", "s1").Data(t)
	runControl(t, "computer", "drag", "1,2", "3,4", "--shot", "s1", "--coord-space", "shot").Data(t)
	runControl(t, "computer", "scroll", "0,1", "--at", "1,2", "--coord-space", "normalized").Data(t)
	actions := w.actions(t)
	require.Len(t, actions, 3)
	requireProtoEqual(t, computeraction.InShot("s1", 1, 2), actions[0].GetInput().GetMove())
	requireProtoEqual(t, computeraction.InShot("s1", 1, 2), actions[1].GetDrag().GetFrom())
	requireProtoEqual(t, computeraction.InShot("s1", 3, 4), actions[1].GetDrag().GetTo())
	requireProtoEqual(t, computeraction.Normalized(1, 2), actions[2].GetInput().GetScroll().GetTarget())
}

func TestComputerWaitSendsOneCondition(t *testing.T) {
	w := newFakeComputerWorker()
	startComputerIPC(t, w)
	for _, tc := range []struct {
		args []string
		word string
		want *leapmuxv1.WaitForComputerRequest
	}{
		{[]string{"--text", "Saved"}, "text", &leapmuxv1.WaitForComputerRequest{Condition: &leapmuxv1.WaitForComputerRequest_Text{Text: "Saved"}}},
		{[]string{"--text-gone", "Saving"}, "text_gone", &leapmuxv1.WaitForComputerRequest{Condition: &leapmuxv1.WaitForComputerRequest_TextGone{TextGone: "Saving"}}},
		{[]string{"--ocr", "Saved"}, "ocr", &leapmuxv1.WaitForComputerRequest{Condition: &leapmuxv1.WaitForComputerRequest_Ocr{Ocr: "Saved"}}},
		{[]string{"--app", "Example"}, "app", &leapmuxv1.WaitForComputerRequest{Condition: &leapmuxv1.WaitForComputerRequest_App{App: "Example"}}},
		{[]string{"--window", "Main"}, "window", &leapmuxv1.WaitForComputerRequest{Condition: &leapmuxv1.WaitForComputerRequest_Window{Window: "Main"}}},
		{[]string{"--agent-control"}, "agent_control", &leapmuxv1.WaitForComputerRequest{Condition: &leapmuxv1.WaitForComputerRequest_AgentControl{AgentControl: &emptypb.Empty{}}}},
		{[]string{"--delay-ms", "30000"}, "delay_ms", &leapmuxv1.WaitForComputerRequest{Condition: &leapmuxv1.WaitForComputerRequest_DelayMs{DelayMs: 30_000}}},
		{[]string{"--delay-ms", "0"}, "delay_ms", &leapmuxv1.WaitForComputerRequest{Condition: &leapmuxv1.WaitForComputerRequest_DelayMs{}}},
	} {
		result := runControl(t, append([]string{"computer", "wait"}, tc.args...)...).Data(t)
		assert.Equal(t, tc.word, result["condition"])
		tc.want.TabId, tc.want.TimeoutMs = testComputerTabID, 30_000
		calls := w.recorded(leapmuxv1connect.WorkerComputerServiceWaitForComputerProcedure)
		requireProtoEqual(t, tc.want, decodeCall(t, calls[len(calls)-1], &leapmuxv1.WaitForComputerRequest{}))
	}
	for _, flag := range []string{"--text", "--text-gone", "--ocr", "--app", "--window"} {
		runControl(t, "computer", "wait", flag, " ").requireFailure(t, cli.CodeUsage)
	}
}

func TestComputerWaitRefusesADelayThatTheTimeoutCutsShort(t *testing.T) {
	w := newFakeComputerWorker()
	startComputerIPC(t, w)
	for _, args := range [][]string{{"--delay-ms", "60000"}, {"--delay-ms", "1001", "--timeout", "1s"}} {
		failure := runControl(t, append([]string{"computer", "wait"}, args...)...).requireFailure(t, cli.CodeUsage)
		assert.Contains(t, failure.Message, "--timeout")
	}
	assert.Empty(t, w.recorded(leapmuxv1connect.WorkerComputerServiceWaitForComputerProcedure))
}

func TestComputerTextOutputStartsWithTheTabAndItsGeneration(t *testing.T) {
	w := newFakeComputerWorker()
	startComputerIPC(t, w)
	header := "[computer " + cli.ShortID(testComputerTabID) + " gen=7]"
	for _, args := range [][]string{{"apps"}, {"windows"}, {"displays"}, {"snapshot"}, {"find", "Run"}, {"read", "e1"}, {"ocr"}, {"click", "e1"}, {"handoff", "Sign in"}, {"wait", "--text", "Run"}, {"pick", "1,2"}} {
		out := runControlText(t, append([]string{"computer"}, args...)...)
		assert.True(t, strings.HasPrefix(out.Stdout, header), "%v: %s", args, out.Stdout)
	}
}

func TestComputerCloseRefusalGivesTheReasonAndTheNextStep(t *testing.T) {
	w := newFakeComputerWorker()
	hub := startComputerIPC(t, w)
	reason := "An agent controls this Computer tab. Tab: " + testComputerTabID
	w.setAnswer(leapmuxv1connect.WorkerComputerServiceCheckComputerCloseProcedure, func([]byte) (proto.Message, error) {
		return &leapmuxv1.CheckComputerCloseResponse{ActiveTabIds: []string{testComputerTabID}, RefusalReason: reason}, nil
	})
	for _, args := range [][]string{
		{"computer", "close", "--tab", testComputerTabID},
		{"tab", "close", testComputerTabID, "--allow-busy"},
		{"workspace", "delete", "ws-1", "--allow-self", "--allow-busy"},
	} {
		failure := runControl(t, args...).requireFailure(t, cli.CodeComputerRefused)
		assert.Equal(t, reason, failure.Message, "%v", args)
		assert.Equal(t, []string{"close it anyway with: leapmux computer close --tab " + testComputerTabID + " --force"}, failure.Hints, "%v", args)
	}
	assert.NotContains(t, hub.called(), leapmuxv1connect.WorkspaceServiceDeleteWorkspaceProcedure)
}

// An archived workspace holds no Computer session, and its Worker refuses each check of a close.
func TestWorkspaceDelete_AllowsAComputerTabInAnArchivedWorkspace(t *testing.T) {
	w := newFakeComputerWorker()
	hub := startComputerIPC(t, w)
	w.setAnswer(leapmuxv1connect.WorkerComputerServiceCheckComputerCloseProcedure, func([]byte) (proto.Message, error) {
		return nil, connect.NewError(connect.CodeFailedPrecondition, "computer tab belongs to an archived workspace")
	})
	remove := func(code cli.Code) {
		t.Helper()
		runControl(t, "workspace", "delete", "ws-1", "--allow-self", "--allow-busy").requireFailure(t, code)
	}
	hub.sections = &leapmuxv1.ListSectionsResponse{}
	remove(cli.CodeComputerRefused)
	assert.NotContains(t, hub.called(), leapmuxv1connect.WorkspaceServiceDeleteWorkspaceProcedure)

	hub.sections = &leapmuxv1.ListSectionsResponse{
		Sections: []*leapmuxv1.Section{{Id: "archived", SectionType: leapmuxv1.SectionType_SECTION_TYPE_WORKSPACES_ARCHIVED}},
		Items:    []*leapmuxv1.SectionItem{{SectionId: "archived", WorkspaceId: "ws-1"}},
	}
	// recordingHub refuses DeleteWorkspace with PermissionDenied, which proves that the guard let the delete proceed.
	remove(cli.CodePermissionDenied)
	assert.Contains(t, hub.called(), leapmuxv1connect.WorkspaceServiceDeleteWorkspaceProcedure)
}

func TestBulkCloseGuard_ReportsTheBrowserRefusalFirst(t *testing.T) {
	browserTabID := fullTestID("browser-refused")
	w := newFakeComputerWorker()
	hub := startComputerIPC(t, w)
	hub.layout = newStateBuilder().
		workspace("ws-1", "root-1").
		leafNode("root-1", "", "m").
		tabOnWorker(testComputerTabID, "root-1", "worker-A", leapmuxv1.TabType_TAB_TYPE_COMPUTER).
		tabOnWorker(browserTabID, "root-1", "worker-A", leapmuxv1.TabType_TAB_TYPE_BROWSER).
		st
	hub.sections = &leapmuxv1.ListSectionsResponse{}
	w.setAnswer(leapmuxv1connect.WorkerBrowserServiceCheckBrowserCloseProcedure, func([]byte) (proto.Message, error) {
		return nil, connect.NewError(connect.CodeFailedPrecondition, userControlsBrowserMessage)
	})
	w.setAnswer(leapmuxv1connect.WorkerComputerServiceCheckComputerCloseProcedure, func([]byte) (proto.Message, error) {
		return &leapmuxv1.CheckComputerCloseResponse{ActiveTabIds: []string{testComputerTabID}, RefusalReason: "active control"}, nil
	})
	failure := runControl(t, "workspace", "delete", "ws-1", "--allow-self", "--allow-busy").Failure(t)
	assert.Contains(t, failure.Message, userControlsBrowserMessage)
}

func TestComputerHandoffWaitsAlthoughTheSessionIsPaused(t *testing.T) {
	w := newFakeComputerWorker()
	startComputerIPC(t, w)
	refuse := func(reason leapmuxv1.RpcErrorReason) {
		w.setAnswer(leapmuxv1connect.WorkerComputerServiceHandOffComputerProcedure, func([]byte) (proto.Message, error) {
			return nil, &channelwire.RPCError{
				Code: int32(codes.FailedPrecondition), Domain: leapmuxv1.RpcErrorDomain_RPC_ERROR_DOMAIN_COMPUTER, Reason: reason, Message: "refused by the test",
			}
		})
	}
	refuse(leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_COMPUTER_AWAITING_HANDBACK)
	w.setAnswer(leapmuxv1connect.WorkerComputerServiceWaitForComputerProcedure, func([]byte) (proto.Message, error) {
		return &leapmuxv1.WaitForComputerResponse{Matched: true, SessionGeneration: 9}, nil
	})

	result := runControl(t, "computer", "handoff", "Unlock the screen", "--wait").Data(t)
	assert.EqualValues(t, 9, result["session_generation"])
	assert.Equal(t, true, result["waited"])
	waits := w.recorded(leapmuxv1connect.WorkerComputerServiceWaitForComputerProcedure)
	require.Len(t, waits, 1)
	assert.NotNil(t, decodeCall(t, waits[0], &leapmuxv1.WaitForComputerRequest{}).(*leapmuxv1.WaitForComputerRequest).GetAgentControl())

	// Without --wait, nobody waits, so the refusal is the result.
	runControl(t, "computer", "handoff", "Unlock the screen").requireFailure(t, cli.CodeComputerRefused)
	refuse(leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_COMPUTER_LEASE_HELD)
	// Only a paused session ends with a handback.
	runControl(t, "computer", "handoff", "Unlock the screen", "--wait").requireFailure(t, cli.CodeComputerRefused)
	assert.Len(t, w.recorded(leapmuxv1connect.WorkerComputerServiceWaitForComputerProcedure), 1)
}

func TestComputerWaitCoversTheStartOfTheSession(t *testing.T) {
	if testing.Short() {
		t.Skip("the test waits for 6 s")
	}
	w := newFakeComputerWorker()
	startComputerIPC(t, w)
	w.setAnswer(leapmuxv1connect.WorkerComputerServiceWaitForComputerProcedure, func([]byte) (proto.Message, error) {
		time.Sleep(6 * time.Second) // The Worker starts the session before the timeout of the wait begins.
		return &leapmuxv1.WaitForComputerResponse{Matched: true, SessionGeneration: 7}, nil
	})
	runControl(t, "computer", "wait", "--text", "Saved", "--timeout", "100ms").Data(t)
}

func TestComputerFindStatesThatTheSearchIsIncomplete(t *testing.T) {
	w := newFakeComputerWorker()
	startComputerIPC(t, w)
	answer := func(truncated bool, elements ...*leapmuxv1.ComputerElement) {
		w.answerInspect(&leapmuxv1.InspectComputerResponse{Result: &leapmuxv1.InspectComputerResponse_Find{Find: &leapmuxv1.ComputerSnapshot{Elements: elements, Truncated: truncated}}})
	}
	answer(true)
	missing := runControlText(t, "computer", "find", "Save")
	assert.Contains(t, missing.Stdout, "The search is incomplete")
	assert.NotContains(t, missing.Stdout, "No matching elements.")
	assert.Equal(t, true, runControl(t, "computer", "find", "Save").Data(t)["truncated"])
	answer(true, testRunButton())
	assert.NotContains(t, runControlText(t, "computer", "find", "Run").Stdout, "incomplete")

	answer(false)
	assert.Contains(t, runControlText(t, "computer", "find", "Save").Stdout, "No matching elements.")
	assert.Equal(t, false, runControl(t, "computer", "find", "Save").Data(t)["truncated"])
}
