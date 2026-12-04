package cmd

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect/v2"
	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	"github.com/leapmux/leapmux/channelwire"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/cli/control"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/channel"
	"github.com/leapmux/leapmux/internal/worker/controlenv"
	"github.com/leapmux/leapmux/internal/worker/controlipc"
)

// testBrowserTabID is the browser tab that the fake Worker reports by default.
var testBrowserTabID = fullTestID("browser")

// testBrowserTarget is the target that the fake Worker reports by default.
func testBrowserTarget() *leapmuxv1.BrowserTargetInfo {
	return &leapmuxv1.BrowserTargetInfo{TabId: testBrowserTabID, PageId: "p1", Url: "http://localhost:5173/", Title: "App"}
}

// testCDPURL and testCDPExpiry are the CDP endpoint that the fake Worker
// opens: 2026-12-04T11:00:00Z.
const (
	testCDPURL    = "ws://127.0.0.1:9333/devtools/browser/token-of-the-test"
	testCDPExpiry = int64(1796382000000)
)

// testPNG is the image that the fake Worker returns for a screenshot.
var testPNG = []byte("\x89PNG\r\n\x1a\nfake image")

// fakeBrowserCall is one call that the fake Worker received.
type fakeBrowserCall struct {
	method  string
	payload []byte
	// deadline is how long the call had left when it arrived: the CLI's
	// deadline, which the tab socket hands to the Worker. It is 0 for a call
	// without a deadline.
	deadline time.Duration
}

// fakeBrowserWorker stands in for a Worker's browser service on the tab
// socket. It records every call, and answers each with the function of its
// method in answers, or with defaultBrowserAnswer. When order is set, it
// records the base name of each method there too, so a test can order the
// Worker's calls against the hub's.
type fakeBrowserWorker struct {
	answers map[string]func(payload []byte) (proto.Message, error)
	order   *callOrder

	mu    sync.Mutex
	calls []fakeBrowserCall
}

func (w *fakeBrowserWorker) DispatchWith(ctx context.Context, _ channel.Caller, req *leapmuxv1.InnerRpcRequest, rw channel.ResponseWriter) {
	msg, err := w.serve(ctx, req)
	if err != nil {
		var refusal *connect.Error
		if errors.As(err, &refusal) {
			_ = rw.SendError(int32(refusal.Code()), refusal.Message())
			return
		}
		_ = rw.SendError(int32(codes.Internal), err.Error())
		return
	}
	writeProtoResponse(rw, msg)
}

// serve records req, with the time left before the deadline of ctx, and
// answers it.
func (w *fakeBrowserWorker) serve(ctx context.Context, req *leapmuxv1.InnerRpcRequest) (proto.Message, error) {
	call := fakeBrowserCall{method: req.GetMethod(), payload: req.GetPayload()}
	if deadline, ok := ctx.Deadline(); ok {
		call.deadline = time.Until(deadline)
	}
	w.mu.Lock()
	w.calls = append(w.calls, call)
	answer := w.answers[req.GetMethod()]
	w.mu.Unlock()
	if w.order != nil {
		w.order.add(path.Base(req.GetMethod()))
	}
	if answer == nil {
		answer = func(payload []byte) (proto.Message, error) { return defaultBrowserAnswer(req.GetMethod(), payload) }
	}
	return answer(req.GetPayload())
}

// browserSiblings stands in for the other Workers that the tab socket relays
// a browser call to. It records the source tab that each relayed call states.
type browserSiblings struct {
	workers map[string]*fakeBrowserWorker

	mu      sync.Mutex
	sources []string
}

func (s *browserSiblings) CallInner(ctx context.Context, target string, _ userid.UserID, req *leapmuxv1.InnerRpcRequest) ([]byte, error) {
	s.mu.Lock()
	s.sources = append(s.sources, req.GetSource().GetTabId())
	s.mu.Unlock()
	w := s.workers[target]
	if w == nil {
		// The relay cannot reach the Worker: a Connect error, as crossworker
		// returns for a channel that does not open.
		return nil, connect.NewError(connect.CodeUnavailable, "no Worker "+target)
	}
	msg, err := w.serve(ctx, req)
	if err != nil {
		// The Worker's handler refused the call. crossworker returns that
		// refusal as a *channelwire.RPCError, which the router keeps in-band
		// with its code.
		var refusal *connect.Error
		if errors.As(err, &refusal) {
			return nil, &channelwire.RPCError{Code: int32(refusal.Code()), Message: refusal.Message()}
		}
		return nil, err
	}
	return proto.Marshal(msg)
}

func (*browserSiblings) StreamInner(context.Context, string, userid.UserID, *leapmuxv1.InnerRpcRequest, func(*leapmuxv1.InnerStreamMessage) error, func(channel.StreamController)) error {
	return connect.NewError(connect.CodeUnimplemented, "unexpected stream")
}

func (s *browserSiblings) relayedSources() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.sources...)
}

// startBrowserIPCWithSibling starts the tab socket of agent-1 on worker-A
// with local as worker-A, and remote as worker-B behind the relay.
func startBrowserIPCWithSibling(t *testing.T, hub *recordingHub, local, remote *fakeBrowserWorker) *browserSiblings {
	t.Helper()
	siblings := &browserSiblings{workers: map[string]*fakeBrowserWorker{"worker-B": remote}}
	if hub.workers == nil {
		hub.workers = workerRows("worker-A", "worker-B")
	}
	startBrowserIPC(t, hub, local, func(r *controlipc.Router) { r.CrossWorker = siblings })
	return siblings
}

// setAnswer makes the fake answer every later call of method with answer.
func (w *fakeBrowserWorker) setAnswer(method string, answer func(payload []byte) (proto.Message, error)) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.answers == nil {
		w.answers = map[string]func(payload []byte) (proto.Message, error){}
	}
	w.answers[method] = answer
}

// recorded returns the calls of method, in order.
func (w *fakeBrowserWorker) recorded(method string) []fakeBrowserCall {
	w.mu.Lock()
	defer w.mu.Unlock()
	var out []fakeBrowserCall
	for _, call := range w.calls {
		if call.method == method {
			out = append(out, call)
		}
	}
	return out
}

// methods returns the method of every call, in order.
func (w *fakeBrowserWorker) methods() []string {
	w.mu.Lock()
	defer w.mu.Unlock()
	out := make([]string, 0, len(w.calls))
	for _, call := range w.calls {
		out = append(out, call.method)
	}
	return out
}

// defaultBrowserAnswer answers a call as a Worker with one browser tab,
// testBrowserTabID, does.
func defaultBrowserAnswer(method string, payload []byte) (proto.Message, error) {
	switch method {
	case leapmuxv1connect.WorkerBrowserServiceActOnBrowserProcedure:
		return &leapmuxv1.ActOnBrowserResponse{Target: testBrowserTarget(), Effects: &leapmuxv1.BrowserEffects{}}, nil
	case leapmuxv1connect.WorkerBrowserServiceInspectBrowserProcedure:
		var req leapmuxv1.InspectBrowserRequest
		if err := proto.Unmarshal(payload, &req); err != nil {
			return nil, err
		}
		resp := &leapmuxv1.InspectBrowserResponse{Target: testBrowserTarget()}
		switch req.GetQuery().(type) {
		case *leapmuxv1.InspectBrowserRequest_Screenshot:
			resp.Result = &leapmuxv1.InspectBrowserResponse_Screenshot{Screenshot: &leapmuxv1.BrowserScreenshotResult{Image: testPNG, MimeType: "image/png", Width: 1280, Height: 800}}
		case *leapmuxv1.InspectBrowserRequest_Read:
			resp.Result = &leapmuxv1.InspectBrowserResponse_Read{Read: &leapmuxv1.BrowserReadResult{Value: "Save", Present: true}}
		}
		return resp, nil
	case leapmuxv1connect.WorkerBrowserServiceWaitForBrowserProcedure:
		return &leapmuxv1.WaitForBrowserResponse{Target: testBrowserTarget(), Met: true, ElapsedMs: 12}, nil
	case leapmuxv1connect.WorkerBrowserServiceReadBrowserDownloadProcedure:
		return &leapmuxv1.ReadBrowserDownloadResponse{Data: []byte("downloaded"), End: true}, nil
	case leapmuxv1connect.WorkerBrowserServiceListBrowserDevServersProcedure:
		return &leapmuxv1.ListBrowserDevServersResponse{Servers: []*leapmuxv1.BrowserDevServer{{
			Port: 5173, Address: "127.0.0.1", Url: "http://localhost:5173", AgentId: "agent-1", ProcessName: "node",
		}}}, nil
	case leapmuxv1connect.WorkerBrowserServiceListBrowserTabsProcedure:
		return &leapmuxv1.ListBrowserTabsResponse{Tabs: []*leapmuxv1.BrowserTabSummary{{
			TabId: testBrowserTabID, OwnerTabId: "agent-1", Status: leapmuxv1.BrowserSessionStatus_BROWSER_SESSION_STATUS_READY,
			Controller: leapmuxv1.BrowserController_BROWSER_CONTROLLER_AGENT, Url: "http://localhost:5173/", Title: "App",
			Pages: []*leapmuxv1.BrowserPage{{PageId: "p1", Url: "http://localhost:5173/", Title: "App"}}, ActivePageId: "p1",
		}}}, nil
	case leapmuxv1connect.WorkerPrivateServiceRegisterTabPayloadProcedure:
		var req leapmuxv1.RegisterTabPayloadRequest
		if err := proto.Unmarshal(payload, &req); err != nil {
			return nil, err
		}
		return &leapmuxv1.RegisterTabPayloadResponse{Publication: &leapmuxv1.PublishedTab{
			Tab:         &leapmuxv1.TabIdent{TabId: req.GetCreation().GetTabId(), TabType: leapmuxv1.TabType_TAB_TYPE_BROWSER},
			WorkspaceId: req.GetCreation().GetPlacement().GetWorkspaceId(),
			TileId:      "root-1",
			Position:    "n",
		}}, nil
	case leapmuxv1connect.WorkerBrowserServiceOpenBrowserCdpEndpointProcedure:
		return &leapmuxv1.OpenBrowserCdpEndpointResponse{WsUrl: testCDPURL, ExpiresUnixMs: testCDPExpiry, Target: testBrowserTarget()}, nil
	case leapmuxv1connect.WorkerBrowserServiceListBrowserProfilesProcedure:
		return &leapmuxv1.ListBrowserProfilesResponse{Profiles: []string{"home", "work"}}, nil
	case leapmuxv1connect.WorkerBrowserServiceDeleteBrowserProfileProcedure:
		return &leapmuxv1.DeleteBrowserProfileResponse{}, nil
	case leapmuxv1connect.WorkerPrivateServiceRevealTabProcedure:
		return &leapmuxv1.RevealTabResponse{}, nil
	case leapmuxv1connect.WorkerTabServiceCloseTabProcedure:
		return &leapmuxv1.CloseTabResponse{}, nil
	case leapmuxv1connect.WorkerGitServiceInspectLastTabCloseProcedure:
		return &leapmuxv1.InspectLastTabCloseResponse{}, nil
	}
	return nil, connect.NewError(connect.CodeUnimplemented, "the fake Worker does not serve "+method)
}

// callOrder records the calls that a hub and a Worker received, in one order.
type callOrder struct {
	mu    sync.Mutex
	names []string
}

func (o *callOrder) add(name string) {
	o.mu.Lock()
	o.names = append(o.names, name)
	o.mu.Unlock()
}

func (o *callOrder) snapshot() []string {
	o.mu.Lock()
	defer o.mu.Unlock()
	return append([]string(nil), o.names...)
}

// testAgentTabRow is the hub's row of the agent tab agent-1 that runs the
// commands of these tests.
func testAgentTabRow() *leapmuxv1.WorkspaceTab {
	return &leapmuxv1.WorkspaceTab{
		Tab:    &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: "agent-1"},
		TileId: "root-1", WorkerId: "worker-A", WorkspaceId: "ws-1",
	}
}

// startBrowserIPC starts the tab socket of the agent tab agent-1 on worker-A,
// with w as the Worker, and states the tab and the Worker in the environment
// as the Worker does for a process in the tab.
func startBrowserIPC(t *testing.T, hub *recordingHub, w *fakeBrowserWorker, configure ...func(*controlipc.Router)) {
	t.Helper()
	startSpawnIPC(t, hub, w, configure...)
	t.Setenv(controlenv.WorkerIDVariable, "worker-A")
	t.Setenv(controlenv.TabIDVariable, "agent-1")
}

// decodeCall decodes the payload of call into a new message of want's type.
func decodeCall(t *testing.T, call fakeBrowserCall, want proto.Message) proto.Message {
	t.Helper()
	got := want.ProtoReflect().New().Interface()
	require.NoError(t, proto.Unmarshal(call.payload, got))
	return got
}

// requireProtoEqual fails the test when want and got differ.
func requireProtoEqual(t *testing.T, want, got proto.Message) {
	t.Helper()
	require.True(t, proto.Equal(want, got), "\nwant %s\ngot  %s", protojson.Format(want), protojson.Format(got))
}

func locRef(ref string) *leapmuxv1.BrowserLocator {
	return &leapmuxv1.BrowserLocator{Locator: &leapmuxv1.BrowserLocator_Ref{Ref: ref}}
}

// actOn returns the ActOnBrowser request of an action leaf without
// --approval-timeout: it states the default of 60 s.
func actOn(action func(*leapmuxv1.ActOnBrowserRequest)) *leapmuxv1.ActOnBrowserRequest {
	req := &leapmuxv1.ActOnBrowserRequest{Target: &leapmuxv1.BrowserTarget{}, ApprovalTimeoutMs: 60000}
	action(req)
	return req
}

func inspectWith(query func(*leapmuxv1.InspectBrowserRequest)) *leapmuxv1.InspectBrowserRequest {
	req := &leapmuxv1.InspectBrowserRequest{Target: &leapmuxv1.BrowserTarget{}, ApprovalTimeoutMs: 60000}
	query(req)
	return req
}

func readQuery(field leapmuxv1.BrowserReadField, ref, attribute string) *leapmuxv1.InspectBrowserRequest {
	return inspectWith(func(r *leapmuxv1.InspectBrowserRequest) {
		r.Query = &leapmuxv1.InspectBrowserRequest_Read{Read: &leapmuxv1.BrowserReadQuery{Ref: ref, Field: field, Attribute: attribute}}
	})
}

func waitFor(timeoutMS int32, condition func(*leapmuxv1.WaitForBrowserRequest)) *leapmuxv1.WaitForBrowserRequest {
	req := &leapmuxv1.WaitForBrowserRequest{Target: &leapmuxv1.BrowserTarget{}, TimeoutMs: timeoutMS, ApprovalTimeoutMs: 60000}
	condition(req)
	return req
}

// browserLeafRequest is the command line of a leaf, and the one request that
// the leaf sends for it.
type browserLeafRequest struct {
	name   string
	args   []string
	stdin  string
	method string
	want   proto.Message
}

// browserLeafRequests returns the request of each leaf, built from its
// arguments and flags, with no tab id, so the Worker selects the default
// browser tab of the calling tab.
func browserLeafRequests(t *testing.T) []browserLeafRequest {
	t.Helper()
	outDir := t.TempDir()
	relative, err := filepath.Abs("fixture.png")
	require.NoError(t, err)
	act := leapmuxv1connect.WorkerBrowserServiceActOnBrowserProcedure
	inspect := leapmuxv1connect.WorkerBrowserServiceInspectBrowserProcedure
	wait := leapmuxv1connect.WorkerBrowserServiceWaitForBrowserProcedure
	return []browserLeafRequest{
		{"goto", []string{"goto", "http://localhost:5173/x"}, "", act, actOn(func(r *leapmuxv1.ActOnBrowserRequest) {
			r.Action = &leapmuxv1.ActOnBrowserRequest_NavigateUrl{NavigateUrl: "http://localhost:5173/x"}
		})},
		{"back", []string{"back"}, "", act, actOn(func(r *leapmuxv1.ActOnBrowserRequest) {
			r.Action = &leapmuxv1.ActOnBrowserRequest_History{History: leapmuxv1.BrowserHistoryStep_BROWSER_HISTORY_STEP_BACK}
		})},
		{"forward", []string{"forward"}, "", act, actOn(func(r *leapmuxv1.ActOnBrowserRequest) {
			r.Action = &leapmuxv1.ActOnBrowserRequest_History{History: leapmuxv1.BrowserHistoryStep_BROWSER_HISTORY_STEP_FORWARD}
		})},
		{"reload", []string{"reload"}, "", act, actOn(func(r *leapmuxv1.ActOnBrowserRequest) {
			r.Action = &leapmuxv1.ActOnBrowserRequest_History{History: leapmuxv1.BrowserHistoryStep_BROWSER_HISTORY_STEP_RELOAD}
		})},
		{"click with a button, modifiers, a page, and an expected URL", []string{"click", "e5", "--button", "right", "--modifiers", "ctrl,shift", "--page", "p2", "--expect-url", "http://localhost:5173/"}, "", act, &leapmuxv1.ActOnBrowserRequest{
			Target:            &leapmuxv1.BrowserTarget{PageId: "p2"},
			ExpectUrlPrefix:   "http://localhost:5173/",
			ApprovalTimeoutMs: 60000,
			Action: &leapmuxv1.ActOnBrowserRequest_Click{Click: &leapmuxv1.BrowserPointerAction{
				Locator: locRef("e5"), Button: leapmuxv1.BrowserMouseButton_BROWSER_MOUSE_BUTTON_RIGHT, ClickCount: 1, Modifiers: 10,
			}},
		}},
		{"dblclick", []string{"dblclick", "@e5"}, "", act, actOn(func(r *leapmuxv1.ActOnBrowserRequest) {
			r.Action = &leapmuxv1.ActOnBrowserRequest_Click{Click: &leapmuxv1.BrowserPointerAction{
				Locator: locRef("e5"), Button: leapmuxv1.BrowserMouseButton_BROWSER_MOUSE_BUTTON_LEFT, ClickCount: 2,
			}}
		})},
		{"hover", []string{"hover", "css=nav.menu", "--modifiers", "alt"}, "", act, actOn(func(r *leapmuxv1.ActOnBrowserRequest) {
			r.Action = &leapmuxv1.ActOnBrowserRequest_Hover{Hover: &leapmuxv1.BrowserPointerAction{
				Locator: &leapmuxv1.BrowserLocator{Locator: &leapmuxv1.BrowserLocator_Selector{Selector: "nav.menu"}}, Modifiers: 1,
			}}
		})},
		{"fill", []string{"fill", "e3", "a b"}, "", act, actOn(func(r *leapmuxv1.ActOnBrowserRequest) {
			r.Action = &leapmuxv1.ActOnBrowserRequest_Fill{Fill: &leapmuxv1.BrowserFillAction{Locator: locRef("e3"), Text: "a b"}}
		})},
		{"fill with an empty text clears the field", []string{"fill", "e3", ""}, "", act, actOn(func(r *leapmuxv1.ActOnBrowserRequest) {
			r.Action = &leapmuxv1.ActOnBrowserRequest_Fill{Fill: &leapmuxv1.BrowserFillAction{Locator: locRef("e3")}}
		})},
		{"fill from stdin keeps the text exactly", []string{"fill", "e7", "--stdin"}, "line one\nline two\n", act, actOn(func(r *leapmuxv1.ActOnBrowserRequest) {
			r.Action = &leapmuxv1.ActOnBrowserRequest_Fill{Fill: &leapmuxv1.BrowserFillAction{Locator: locRef("e7"), Text: "line one\nline two\n"}}
		})},
		{"type", []string{"type", "hello", "--into", "e3", "--delay-ms", "20"}, "", act, actOn(func(r *leapmuxv1.ActOnBrowserRequest) {
			r.Action = &leapmuxv1.ActOnBrowserRequest_Type{Type: &leapmuxv1.BrowserTypeAction{Locator: locRef("e3"), Text: "hello", DelayMs: 20}}
		})},
		{"type into the focused element", []string{"type", "hello"}, "", act, actOn(func(r *leapmuxv1.ActOnBrowserRequest) {
			r.Action = &leapmuxv1.ActOnBrowserRequest_Type{Type: &leapmuxv1.BrowserTypeAction{Text: "hello"}}
		})},
		{"press on a point", []string{"press", "Control+A", "--on", "10,20.5"}, "", act, actOn(func(r *leapmuxv1.ActOnBrowserRequest) {
			r.Action = &leapmuxv1.ActOnBrowserRequest_Press{Press: &leapmuxv1.BrowserPressAction{
				Locator: &leapmuxv1.BrowserLocator{Locator: &leapmuxv1.BrowserLocator_Point{Point: &leapmuxv1.BrowserPoint{X: 10, Y: 20.5}}}, Keys: "Control+A",
			}}
		})},
		{"select", []string{"select", "e9", "dark", "Light theme"}, "", act, actOn(func(r *leapmuxv1.ActOnBrowserRequest) {
			r.Action = &leapmuxv1.ActOnBrowserRequest_Select{Select: &leapmuxv1.BrowserSelectAction{Locator: locRef("e9"), Values: []string{"dark", "Light theme"}}}
		})},
		{"check", []string{"check", "e4"}, "", act, actOn(func(r *leapmuxv1.ActOnBrowserRequest) {
			r.Action = &leapmuxv1.ActOnBrowserRequest_Check{Check: &leapmuxv1.BrowserCheckAction{Locator: locRef("e4"), Checked: true}}
		})},
		{"uncheck", []string{"uncheck", "e4"}, "", act, actOn(func(r *leapmuxv1.ActOnBrowserRequest) {
			r.Action = &leapmuxv1.ActOnBrowserRequest_Check{Check: &leapmuxv1.BrowserCheckAction{Locator: locRef("e4")}}
		})},
		{"scroll defaults to 600 pixels down", []string{"scroll"}, "", act, actOn(func(r *leapmuxv1.ActOnBrowserRequest) {
			r.Action = &leapmuxv1.ActOnBrowserRequest_Scroll{Scroll: &leapmuxv1.BrowserScrollAction{DeltaY: 600}}
		})},
		{"scroll with --dx alone scrolls only right", []string{"scroll", "e12", "--dx", "30"}, "", act, actOn(func(r *leapmuxv1.ActOnBrowserRequest) {
			r.Action = &leapmuxv1.ActOnBrowserRequest_Scroll{Scroll: &leapmuxv1.BrowserScrollAction{Locator: locRef("e12"), DeltaX: 30}}
		})},
		{"scroll up", []string{"scroll", "--dy", "-300"}, "", act, actOn(func(r *leapmuxv1.ActOnBrowserRequest) {
			r.Action = &leapmuxv1.ActOnBrowserRequest_Scroll{Scroll: &leapmuxv1.BrowserScrollAction{DeltaY: -300}}
		})},
		{"drag", []string{"drag", "e1", "css=#trash"}, "", act, actOn(func(r *leapmuxv1.ActOnBrowserRequest) {
			r.Action = &leapmuxv1.ActOnBrowserRequest_Drag{Drag: &leapmuxv1.BrowserDragAction{
				From: locRef("e1"), To: &leapmuxv1.BrowserLocator{Locator: &leapmuxv1.BrowserLocator_Selector{Selector: "#trash"}},
			}}
		})},
		{"upload resolves a relative path inside a tab", []string{"upload", "e11", "/srv/a.png", "fixture.png"}, "", act, actOn(func(r *leapmuxv1.ActOnBrowserRequest) {
			r.Action = &leapmuxv1.ActOnBrowserRequest_Upload{Upload: &leapmuxv1.BrowserUploadAction{Locator: locRef("e11"), Paths: []string{"/srv/a.png", relative}}}
		})},
		{"dialog accept", []string{"dialog", "accept", "--text", "Ada"}, "", act, actOn(func(r *leapmuxv1.ActOnBrowserRequest) {
			r.Action = &leapmuxv1.ActOnBrowserRequest_Dialog{Dialog: &leapmuxv1.BrowserDialogAnswer{Accept: true, PromptText: "Ada"}}
		})},
		{"dialog dismiss", []string{"dialog", "dismiss"}, "", act, actOn(func(r *leapmuxv1.ActOnBrowserRequest) {
			r.Action = &leapmuxv1.ActOnBrowserRequest_Dialog{Dialog: &leapmuxv1.BrowserDialogAnswer{}}
		})},
		{"eval on an element", []string{"eval", "el.value", "--on", "e3"}, "", act, actOn(func(r *leapmuxv1.ActOnBrowserRequest) {
			r.Action = &leapmuxv1.ActOnBrowserRequest_Eval{Eval: &leapmuxv1.BrowserEvalAction{Expression: "el.value", Element: locRef("e3")}}
		})},
		{"viewport", []string{"viewport", "390x844", "--scale", "3"}, "", act, actOn(func(r *leapmuxv1.ActOnBrowserRequest) {
			r.Action = &leapmuxv1.ActOnBrowserRequest_Viewport{Viewport: &leapmuxv1.BrowserViewport{Width: 390, Height: 844, DeviceScaleFactor: 3}}
		})},
		{"page new", []string{"page", "new", "http://localhost:5173/b"}, "", act, actOn(func(r *leapmuxv1.ActOnBrowserRequest) {
			r.Action = &leapmuxv1.ActOnBrowserRequest_Page{Page: &leapmuxv1.BrowserPageAction{Operation: leapmuxv1.BrowserPageOperation_BROWSER_PAGE_OPERATION_NEW, Url: "http://localhost:5173/b"}}
		})},
		{"page select", []string{"page", "select", "p2"}, "", act, actOn(func(r *leapmuxv1.ActOnBrowserRequest) {
			r.Action = &leapmuxv1.ActOnBrowserRequest_Page{Page: &leapmuxv1.BrowserPageAction{Operation: leapmuxv1.BrowserPageOperation_BROWSER_PAGE_OPERATION_SELECT, PageId: "p2"}}
		})},
		{"page close", []string{"page", "close", "p2"}, "", act, actOn(func(r *leapmuxv1.ActOnBrowserRequest) {
			r.Action = &leapmuxv1.ActOnBrowserRequest_Page{Page: &leapmuxv1.BrowserPageAction{Operation: leapmuxv1.BrowserPageOperation_BROWSER_PAGE_OPERATION_CLOSE, PageId: "p2"}}
		})},
		{"open navigates the default tab", []string{"open", "http://localhost:5173/"}, "", act, actOn(func(r *leapmuxv1.ActOnBrowserRequest) {
			r.ReportMissingDefault = true
			r.Action = &leapmuxv1.ActOnBrowserRequest_NavigateUrl{NavigateUrl: "http://localhost:5173/"}
		})},
		{"snapshot", []string{"snapshot", "-i", "--ref", "@e12", "--depth", "3", "--max-chars", "500"}, "", inspect, inspectWith(func(r *leapmuxv1.InspectBrowserRequest) {
			r.Query = &leapmuxv1.InspectBrowserRequest_Snapshot{Snapshot: &leapmuxv1.BrowserSnapshotQuery{Ref: "e12", Depth: 3, InteractiveOnly: true, MaxChars: 500}}
		})},
		{"find", []string{"find", "Sign in", "--role", "button", "--limit", "5"}, "", inspect, inspectWith(func(r *leapmuxv1.InspectBrowserRequest) {
			r.Query = &leapmuxv1.InspectBrowserRequest_Find{Find: &leapmuxv1.BrowserFindQuery{Text: "Sign in", Role: "button", Limit: 5}}
		})},
		{"get text", []string{"get", "text", "e5"}, "", inspect, readQuery(leapmuxv1.BrowserReadField_BROWSER_READ_FIELD_TEXT, "e5", "")},
		{"get value", []string{"get", "value", "e3"}, "", inspect, readQuery(leapmuxv1.BrowserReadField_BROWSER_READ_FIELD_VALUE, "e3", "")},
		{"get attr", []string{"get", "attr", "href", "@e7"}, "", inspect, readQuery(leapmuxv1.BrowserReadField_BROWSER_READ_FIELD_ATTRIBUTE, "e7", "href")},
		{"get box", []string{"get", "box", "e5"}, "", inspect, readQuery(leapmuxv1.BrowserReadField_BROWSER_READ_FIELD_BOX, "e5", "")},
		{"get selection", []string{"get", "selection"}, "", inspect, readQuery(leapmuxv1.BrowserReadField_BROWSER_READ_FIELD_SELECTION, "", "")},
		{"is visible", []string{"is", "visible", "e5"}, "", inspect, readQuery(leapmuxv1.BrowserReadField_BROWSER_READ_FIELD_VISIBLE, "e5", "")},
		{"is enabled", []string{"is", "enabled", "e5"}, "", inspect, readQuery(leapmuxv1.BrowserReadField_BROWSER_READ_FIELD_ENABLED, "e5", "")},
		{"is checked", []string{"is", "checked", "e4"}, "", inspect, readQuery(leapmuxv1.BrowserReadField_BROWSER_READ_FIELD_CHECKED, "e4", "")},
		{"screenshot", []string{"screenshot", "e5", "--jpeg", "--quality", "70", "--max-width", "800", "--out", filepath.Join(outDir, "shot.jpg")}, "", inspect, inspectWith(func(r *leapmuxv1.InspectBrowserRequest) {
			r.Query = &leapmuxv1.InspectBrowserRequest_Screenshot{Screenshot: &leapmuxv1.BrowserScreenshotQuery{
				Ref: "e5", Format: leapmuxv1.BrowserImageFormat_BROWSER_IMAGE_FORMAT_JPEG, Quality: 70, MaxWidth: 800,
			}}
		})},
		{"screenshot of the full page", []string{"screenshot", "--full-page", "--out", filepath.Join(outDir, "page.png")}, "", inspect, inspectWith(func(r *leapmuxv1.InspectBrowserRequest) {
			r.Query = &leapmuxv1.InspectBrowserRequest_Screenshot{Screenshot: &leapmuxv1.BrowserScreenshotQuery{
				FullPage: true, Format: leapmuxv1.BrowserImageFormat_BROWSER_IMAGE_FORMAT_PNG,
			}}
		})},
		{"console", []string{"console", "--level", "warning", "--all", "--limit", "7"}, "", inspect, inspectWith(func(r *leapmuxv1.InspectBrowserRequest) {
			r.Query = &leapmuxv1.InspectBrowserRequest_Console{Console: &leapmuxv1.BrowserConsoleQuery{
				MinLevel: leapmuxv1.BrowserConsoleLevel_BROWSER_CONSOLE_LEVEL_WARNING, IncludeRead: true, Limit: 7,
			}}
		})},
		{"network filters", []string{"network", "--url", "/api/", "--failed", "--all", "--limit", "9"}, "", inspect, inspectWith(func(r *leapmuxv1.InspectBrowserRequest) {
			r.Query = &leapmuxv1.InspectBrowserRequest_NetworkList{NetworkList: &leapmuxv1.BrowserNetworkListQuery{UrlContains: "/api/", FailedOnly: true, IncludeRead: true, Limit: 9}}
		})},
		{"network show", []string{"network", "show", "1000.5", "--bodies", "--max-body-bytes", "100", "--out-dir", outDir}, "", inspect, inspectWith(func(r *leapmuxv1.InspectBrowserRequest) {
			r.Query = &leapmuxv1.InspectBrowserRequest_NetworkGet{NetworkGet: &leapmuxv1.BrowserNetworkGetQuery{RequestId: "1000.5", IncludeBodies: true, MaxBodyBytes: 100}}
		})},
		{"wait for text", []string{"wait", "--text", "Saved", "--timeout", "2s"}, "", wait, waitFor(2000, func(r *leapmuxv1.WaitForBrowserRequest) {
			r.Condition = &leapmuxv1.WaitForBrowserRequest_Text{Text: "Saved"}
		})},
		{"wait for text to go", []string{"wait", "--text-gone", "Loading"}, "", wait, waitFor(30000, func(r *leapmuxv1.WaitForBrowserRequest) {
			r.Condition = &leapmuxv1.WaitForBrowserRequest_TextGone{TextGone: "Loading"}
		})},
		{"wait for a URL", []string{"wait", "--url", "/done"}, "", wait, waitFor(30000, func(r *leapmuxv1.WaitForBrowserRequest) {
			r.Condition = &leapmuxv1.WaitForBrowserRequest_UrlContains{UrlContains: "/done"}
		})},
		{"wait for a selector", []string{"wait", "--selector", ".toast"}, "", wait, waitFor(30000, func(r *leapmuxv1.WaitForBrowserRequest) {
			r.Condition = &leapmuxv1.WaitForBrowserRequest_Selector{Selector: ".toast"}
		})},
		{"wait for idle", []string{"wait", "--load", "idle"}, "", wait, waitFor(30000, func(r *leapmuxv1.WaitForBrowserRequest) {
			r.Condition = &leapmuxv1.WaitForBrowserRequest_Load{Load: leapmuxv1.BrowserLoadState_BROWSER_LOAD_STATE_NETWORK_IDLE}
		})},
		{"wait for the DOM", []string{"wait", "--load", "dom"}, "", wait, waitFor(30000, func(r *leapmuxv1.WaitForBrowserRequest) {
			r.Condition = &leapmuxv1.WaitForBrowserRequest_Load{Load: leapmuxv1.BrowserLoadState_BROWSER_LOAD_STATE_DOM_CONTENT_LOADED}
		})},
		{"wait for agent control", []string{"wait", "--agent-control", "--timeout", "2m"}, "", wait, waitFor(120000, func(r *leapmuxv1.WaitForBrowserRequest) {
			r.Condition = &leapmuxv1.WaitForBrowserRequest_AgentControl{AgentControl: true}
		})},
		{"wait for a delay", []string{"wait", "--delay-ms", "0"}, "", wait, waitFor(30000, func(r *leapmuxv1.WaitForBrowserRequest) {
			r.Condition = &leapmuxv1.WaitForBrowserRequest_DelayMs{DelayMs: 0}
		})},
		{"list", []string{"list"}, "", leapmuxv1connect.WorkerBrowserServiceListBrowserTabsProcedure, &leapmuxv1.ListBrowserTabsRequest{}},
		{"picks reads the new picks", []string{"picks"}, "", inspect, inspectWith(func(r *leapmuxv1.InspectBrowserRequest) {
			r.Query = &leapmuxv1.InspectBrowserRequest_Picks{Picks: &leapmuxv1.BrowserPicksQuery{}}
		})},
		{"picks with --all and --limit", []string{"picks", "--all", "--limit", "5"}, "", inspect, inspectWith(func(r *leapmuxv1.InspectBrowserRequest) {
			r.Query = &leapmuxv1.InspectBrowserRequest_Picks{Picks: &leapmuxv1.BrowserPicksQuery{IncludeRead: true, Limit: 5}}
		})},
		{"devservers", []string{"devservers"}, "", leapmuxv1connect.WorkerBrowserServiceListBrowserDevServersProcedure, &leapmuxv1.ListBrowserDevServersRequest{}},
		{"handoff", []string{"handoff", "  Sign in, then hand the tab back  "}, "", act, actOn(func(r *leapmuxv1.ActOnBrowserRequest) {
			r.Action = &leapmuxv1.ActOnBrowserRequest_Handoff{Handoff: &leapmuxv1.BrowserHandoff{Message: "Sign in, then hand the tab back"}}
		})},
		{"record start", []string{"record", "start"}, "", act, actOn(func(r *leapmuxv1.ActOnBrowserRequest) {
			r.Action = &leapmuxv1.ActOnBrowserRequest_Record{Record: &leapmuxv1.BrowserRecordAction{Operation: leapmuxv1.BrowserRecordOperation_BROWSER_RECORD_OPERATION_START}}
		})},
		{"record stop", []string{"record", "stop"}, "", act, actOn(func(r *leapmuxv1.ActOnBrowserRequest) {
			r.Action = &leapmuxv1.ActOnBrowserRequest_Record{Record: &leapmuxv1.BrowserRecordAction{Operation: leapmuxv1.BrowserRecordOperation_BROWSER_RECORD_OPERATION_STOP}}
		})},
		{"window show", []string{"window", "show"}, "", act, actOn(func(r *leapmuxv1.ActOnBrowserRequest) {
			r.Action = &leapmuxv1.ActOnBrowserRequest_Window{Window: &leapmuxv1.BrowserWindowAction{Operation: leapmuxv1.BrowserWindowOperation_BROWSER_WINDOW_OPERATION_SHOW}}
		})},
		{"window hide", []string{"window", "hide"}, "", act, actOn(func(r *leapmuxv1.ActOnBrowserRequest) {
			r.Action = &leapmuxv1.ActOnBrowserRequest_Window{Window: &leapmuxv1.BrowserWindowAction{Operation: leapmuxv1.BrowserWindowOperation_BROWSER_WINDOW_OPERATION_HIDE}}
		})},
		{"record list", []string{"record", "list"}, "", inspect, inspectWith(func(r *leapmuxv1.InspectBrowserRequest) {
			r.Query = &leapmuxv1.InspectBrowserRequest_Recordings{Recordings: &leapmuxv1.BrowserRecordingsQuery{}}
		})},
		{"log", []string{"log"}, "", inspect, inspectWith(func(r *leapmuxv1.InspectBrowserRequest) {
			r.Query = &leapmuxv1.InspectBrowserRequest_Activity{Activity: &leapmuxv1.BrowserActivityQuery{}}
		})},
		{"log with --limit", []string{"log", "--limit", "10"}, "", inspect, inspectWith(func(r *leapmuxv1.InspectBrowserRequest) {
			r.Query = &leapmuxv1.InspectBrowserRequest_Activity{Activity: &leapmuxv1.BrowserActivityQuery{Limit: 10}}
		})},
		{"downloads", []string{"downloads"}, "", inspect, inspectWith(func(r *leapmuxv1.InspectBrowserRequest) {
			r.Query = &leapmuxv1.InspectBrowserRequest_Downloads{Downloads: &leapmuxv1.BrowserDownloadsQuery{}}
		})},
		{"cdp", []string{"cdp"}, "", leapmuxv1connect.WorkerBrowserServiceOpenBrowserCdpEndpointProcedure, &leapmuxv1.OpenBrowserCdpEndpointRequest{ApprovalTimeoutMs: 60000}},
	}
}

func TestBrowserLeaves_BuildTheirRequests(t *testing.T) {
	for _, tc := range browserLeafRequests(t) {
		t.Run(tc.name, func(t *testing.T) {
			w := &fakeBrowserWorker{}
			startBrowserIPC(t, &recordingHub{}, w)
			o := runControlIn(t, tc.stdin, append(append([]string{"browser"}, tc.args...), "--json")...)
			require.Equal(t, cli.ExitOK, o.Code, "stdout: %s\nstderr: %s", o.Stdout, o.Stderr)
			calls := w.recorded(tc.method)
			require.Len(t, calls, 1, "the leaf makes one call of %s; it made %v", tc.method, w.methods())
			requireProtoEqual(t, tc.want, decodeCall(t, calls[0], tc.want))
		})
	}
}

// Every leaf that sends ActOnBrowser takes --approval-timeout and sends it as
// approval_timeout_ms.
func TestBrowserActionLeaves_SendTheApprovalTimeout(t *testing.T) {
	actions := 0
	for _, tc := range browserLeafRequests(t) {
		if tc.method != leapmuxv1connect.WorkerBrowserServiceActOnBrowserProcedure {
			continue
		}
		actions++
		t.Run(tc.name, func(t *testing.T) {
			w := &fakeBrowserWorker{}
			startBrowserIPC(t, &recordingHub{}, w)
			args := append(append([]string{"browser"}, tc.args...), "--approval-timeout", "1m30s", "--json")
			o := runControlIn(t, tc.stdin, args...)
			require.Equal(t, cli.ExitOK, o.Code, "stdout: %s\nstderr: %s", o.Stdout, o.Stderr)
			calls := w.recorded(tc.method)
			require.Len(t, calls, 1)
			want := proto.CloneOf(tc.want.(*leapmuxv1.ActOnBrowserRequest))
			want.ApprovalTimeoutMs = 90000
			requireProtoEqual(t, want, decodeCall(t, calls[0], want))
		})
	}
	require.GreaterOrEqual(t, actions, 30, "the sweep reaches every action leaf")
}

// --approval-timeout takes 1 ms to 10 m. A value outside them is a usage error
// that sends nothing; below 1 ms, approval_timeout_ms would read 0, which
// selects the Worker's default instead.
func TestBrowserApprovalTimeout_TakesOneMillisecondToTenMinutes(t *testing.T) {
	for _, value := range []string{"0s", "-1s", "500us", "10m0.001s", "1h"} {
		t.Run(value, func(t *testing.T) {
			w := &fakeBrowserWorker{}
			startBrowserIPC(t, &recordingHub{}, w)
			f := runControl(t, "browser", "click", "e5", "--approval-timeout", value).requireFailure(t, cli.CodeUsage)
			assert.Contains(t, f.Message, "--approval-timeout must be from 1ms to 10m0s")
			assert.Empty(t, w.methods())
		})
	}
	for value, wantMS := range map[string]int32{"1ms": 1, "10m": 600000} {
		t.Run(value, func(t *testing.T) {
			w := &fakeBrowserWorker{}
			startBrowserIPC(t, &recordingHub{}, w)
			runControl(t, "browser", "click", "e5", "--approval-timeout", value).Data(t)
			actions := recordedActions(t, w)
			require.Len(t, actions, 1)
			assert.Equal(t, wantMS, actions[0].GetApprovalTimeoutMs())
		})
	}
}

// The plan's check: a Worker that answers "no answer within 2 s" after 2 s to
// a call with --approval-timeout 2s. Its answer arrives before the CLI's
// deadline, so the leaf exits with 5 and the Worker's words, not with 7.
func TestBrowserAction_ExitsWithFiveWhenNobodyAnswersTheApproval(t *testing.T) {
	const message = "no answer within 2 s"
	w := &fakeBrowserWorker{answers: map[string]func([]byte) (proto.Message, error){
		leapmuxv1connect.WorkerBrowserServiceActOnBrowserProcedure: func([]byte) (proto.Message, error) {
			// The Worker's approval timer, which runs out after 2 s.
			time.Sleep(2 * time.Second)
			return nil, connect.NewError(connect.CodeFailedPrecondition, message)
		},
	}}
	startBrowserIPC(t, &recordingHub{}, w)

	f := runControl(t, "browser", "click", "e5", "--approval-timeout", "2s").requireFailure(t, cli.CodeBrowserRefused)
	assert.Equal(t, message, f.Message)
	actions := recordedActions(t, w)
	require.Len(t, actions, 1)
	assert.Equal(t, int32(2000), actions[0].GetApprovalTimeoutMs())
}

// The deadline of a call outlasts each approval that the call can wait for:
// its own work, plus each approval at its full timeout, plus 5 s.
func TestBrowserBudget_OutlastsEachApproval(t *testing.T) {
	assert.Equal(t, 30*time.Second+60*time.Second+5*time.Second, browserReadBudget(time.Minute).deadline(),
		"a read can wait for an OPEN approval")
	assert.Equal(t, 30*time.Second+10*time.Minute+5*time.Second, browserReadBudget(10*time.Minute).deadline())
	assert.Equal(t, 60*time.Second+2*2*time.Second+5*time.Second, browserActionBudget(2*time.Second).deadline(),
		"an action can wait for an OPEN approval, then for an ORIGIN_WRITE approval")
	assert.Equal(t, 60*time.Second+2*10*time.Minute+5*time.Second, browserActionBudget(10*time.Minute).deadline())
	assert.Equal(t, 2*time.Minute+5*time.Second+60*time.Second+5*time.Second, browserWaitBudget(2*time.Minute, time.Minute).deadline(),
		"a wait can wait for an OPEN approval before its condition")
	assert.Equal(t, 2*time.Minute+5*time.Second+3*time.Second+5*time.Second, browserWaitBudget(2*time.Minute, 3*time.Second).deadline())

	ctx, cancel := browserLimit(browserActionBudget(2*time.Second), browserWaitBudget(time.Minute, 2*time.Second))(t.Context())
	defer cancel()
	deadline, ok := ctx.Deadline()
	require.True(t, ok)
	assert.WithinDuration(t, time.Now().Add(69*time.Second+(time.Minute+12*time.Second)), deadline, 5*time.Second,
		"the calls of one leaf run in turn, so the session's deadline is the sum of theirs")
}

// Each leaf puts the deadline of its budget on its call, and the tab socket
// hands that deadline to the Worker. A call that cannot wait for an approval
// keeps the default deadline of 30 s.
func TestBrowserLeaves_PutTheirBudgetOnEachCall(t *testing.T) {
	inspect := leapmuxv1connect.WorkerBrowserServiceInspectBrowserProcedure
	act := leapmuxv1connect.WorkerBrowserServiceActOnBrowserProcedure
	wait := leapmuxv1connect.WorkerBrowserServiceWaitForBrowserProcedure
	for _, tc := range []struct {
		name   string
		args   []string
		method string
		want   time.Duration
		slack  time.Duration
	}{
		{"a read", []string{"snapshot"}, inspect, 95 * time.Second, 15 * time.Second},
		{"a read with --approval-timeout", []string{"snapshot", "--approval-timeout", "2s"}, inspect, 37 * time.Second, 15 * time.Second},
		{"an action", []string{"click", "e5", "--approval-timeout", "2s"}, act, 69 * time.Second, 15 * time.Second},
		{"a wait", []string{"wait", "--text", "Saved", "--timeout", "2s"}, wait, 72 * time.Second, 15 * time.Second},
		{"a wait with --approval-timeout", []string{"wait", "--text", "Saved", "--timeout", "2s", "--approval-timeout", "2s"}, wait, 14 * time.Second, time.Second},
		{"a hand-off that waits", []string{"handoff", "Sign in", "--wait", "--timeout", "1m", "--approval-timeout", "2s"}, act, 69*time.Second + 72*time.Second, 15 * time.Second},
		{"a CDP endpoint", []string{"cdp", "--approval-timeout", "5m"}, leapmuxv1connect.WorkerBrowserServiceOpenBrowserCdpEndpointProcedure, 30*time.Second + 5*time.Minute + 5*time.Second, 15 * time.Second},
		{"a page list", []string{"page", "list", "--approval-timeout", "2m"}, leapmuxv1connect.WorkerBrowserServiceListBrowserTabsProcedure, 155 * time.Second, 15 * time.Second},
		{"a list", []string{"list"}, leapmuxv1connect.WorkerBrowserServiceListBrowserTabsProcedure, 30 * time.Second, 15 * time.Second},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := &fakeBrowserWorker{}
			startBrowserIPC(t, &recordingHub{}, w)
			runControl(t, append([]string{"browser"}, tc.args...)...).Data(t)
			calls := w.recorded(tc.method)
			require.NotEmpty(t, calls)
			got := calls[0].deadline
			require.Positive(t, got, "the Worker receives an unexpired deadline")
			assert.LessOrEqual(t, got, tc.want)
			assert.Greater(t, got, tc.want-tc.slack, "the deadline includes each part of the leaf's budget")
		})
	}
}

// Under the agent policy ASK any agent call can wait for the user's
// admission, so each leaf that sends InspectBrowser, WaitForBrowser,
// OpenBrowserCdpEndpoint, or ReadBrowserDownload sends its --approval-timeout,
// or the default of 60 s.
func TestBrowserLeaves_SendTheirApprovalTimeoutWithEveryCallThatCanWait(t *testing.T) {
	inspect := leapmuxv1connect.WorkerBrowserServiceInspectBrowserProcedure
	timeoutOf := func(t *testing.T, call fakeBrowserCall, method string) int32 {
		t.Helper()
		switch method {
		case inspect:
			return decodeCall(t, call, &leapmuxv1.InspectBrowserRequest{}).(*leapmuxv1.InspectBrowserRequest).GetApprovalTimeoutMs()
		case leapmuxv1connect.WorkerBrowserServiceListBrowserTabsProcedure:
			return decodeCall(t, call, &leapmuxv1.ListBrowserTabsRequest{}).(*leapmuxv1.ListBrowserTabsRequest).GetApprovalTimeoutMs()
		case leapmuxv1connect.WorkerBrowserServiceWaitForBrowserProcedure:
			return decodeCall(t, call, &leapmuxv1.WaitForBrowserRequest{}).(*leapmuxv1.WaitForBrowserRequest).GetApprovalTimeoutMs()
		case leapmuxv1connect.WorkerBrowserServiceOpenBrowserCdpEndpointProcedure:
			return decodeCall(t, call, &leapmuxv1.OpenBrowserCdpEndpointRequest{}).(*leapmuxv1.OpenBrowserCdpEndpointRequest).GetApprovalTimeoutMs()
		default:
			t.Fatalf("no approval timeout in %s", method)
			return 0
		}
	}
	for _, tc := range []struct {
		args   []string
		method string
	}{
		{[]string{"snapshot"}, inspect},
		{[]string{"find", "Save"}, inspect},
		{[]string{"get", "text", "e5"}, inspect},
		{[]string{"is", "visible", "e5"}, inspect},
		{[]string{"console"}, inspect},
		{[]string{"network"}, inspect},
		{[]string{"page", "list"}, leapmuxv1connect.WorkerBrowserServiceListBrowserTabsProcedure},
		{[]string{"picks"}, inspect},
		{[]string{"log"}, inspect},
		{[]string{"downloads"}, inspect},
		{[]string{"record", "list"}, inspect},
		{[]string{"wait", "--text", "Saved"}, leapmuxv1connect.WorkerBrowserServiceWaitForBrowserProcedure},
		{[]string{"cdp"}, leapmuxv1connect.WorkerBrowserServiceOpenBrowserCdpEndpointProcedure},
	} {
		name := strings.Join(tc.args, " ")
		t.Run(name, func(t *testing.T) {
			for flag, wantMS := range map[string]int32{"": 60000, "90s": 90000} {
				w := &fakeBrowserWorker{}
				startBrowserIPC(t, &recordingHub{}, w)
				args := append([]string{"browser"}, tc.args...)
				if flag != "" {
					args = append(args, "--approval-timeout", flag)
				}
				runControl(t, args...).Data(t)
				calls := w.recorded(tc.method)
				require.NotEmpty(t, calls, name)
				assert.Equal(t, wantMS, timeoutOf(t, calls[0], tc.method), "%s with --approval-timeout %q", name, flag)
			}
		})
	}
}

// --tab resolves any tab target form through the hub, and the request states
// the full id of the browser tab.
func TestBrowserLeaves_TabFlagResolvesTheBrowserTab(t *testing.T) {
	browserRow := &leapmuxv1.WorkspaceTab{
		Tab:    &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_BROWSER, TabId: testBrowserTabID},
		TileId: "root-1", WorkerId: "worker-A", WorkspaceId: "ws-1",
	}
	w := &fakeBrowserWorker{}
	startBrowserIPC(t, &recordingHub{locateTab: browserRow, tabs: []*leapmuxv1.WorkspaceTab{browserRow}}, w)

	runControl(t, "browser", "click", "e5", "--tab", cli.ShortID(testBrowserTabID)).Data(t)
	calls := w.recorded(leapmuxv1connect.WorkerBrowserServiceActOnBrowserProcedure)
	require.Len(t, calls, 1)
	got := decodeCall(t, calls[0], &leapmuxv1.ActOnBrowserRequest{}).(*leapmuxv1.ActOnBrowserRequest)
	assert.Equal(t, testBrowserTabID, got.GetTarget().GetTabId())
}

// runnableBrowserCommands collects runnable parents as well as commands
// without children. Both the bare network command and network show run.
func runnableBrowserCommands(group *cobra.Command) []*cobra.Command {
	var commands []*cobra.Command
	if group.Runnable() {
		commands = append(commands, group)
	}
	for _, child := range group.Commands() {
		commands = append(commands, runnableBrowserCommands(child)...)
	}
	return commands
}

func requireBrowserNetworkCommands(t *testing.T, group *cobra.Command, commands []*cobra.Command) {
	t.Helper()
	paths := make(map[string]bool, len(commands))
	for _, cmd := range commands {
		paths[cmd.CommandPath()] = true
	}
	require.True(t, paths[group.CommandPath()+" network"], "the sweep checks bare browser network")
	require.True(t, paths[group.CommandPath()+" network show"], "the sweep checks browser network show")
}

// Every runnable command takes --worker in the Target section of its help.
func TestBrowserLeaves_EveryLeafTakesTheWorkerFlag(t *testing.T) {
	group := newBrowserCommand()
	commands := runnableBrowserCommands(group)
	require.Greater(t, len(commands), 30, "the walk reached the runnable commands")
	requireBrowserNetworkCommands(t, group, commands)
	for _, cmd := range commands {
		flag := cmd.Flags().Lookup(workerFlag)
		if assert.NotNil(t, flag, "%s takes --worker", cmd.CommandPath()) {
			assert.Equal(t, browserTargetGroup, cli.FlagGroupOf(flag), "%s groups --worker under Target", cmd.CommandPath())
		}
	}
}

// A leaf with --worker sends its call to that Worker. Inside a tab of another
// Worker the call relays through the tab's socket, which states the calling
// tab, so the Worker that hosts the browser tab resolves the agent's default
// tab from it.
func TestBrowserLeaves_WorkerFlagSendsTheCallToThatWorker(t *testing.T) {
	local, remote := &fakeBrowserWorker{}, &fakeBrowserWorker{}
	siblings := startBrowserIPCWithSibling(t, &recordingHub{}, local, remote)

	runControl(t, "browser", "click", "e5", "--worker", "worker-B").Data(t)
	assert.Empty(t, local.methods(), "nothing reaches the Worker of this tab")
	calls := remote.recorded(leapmuxv1connect.WorkerBrowserServiceActOnBrowserProcedure)
	require.Len(t, calls, 1)
	got := decodeCall(t, calls[0], &leapmuxv1.ActOnBrowserRequest{}).(*leapmuxv1.ActOnBrowserRequest)
	assert.Empty(t, got.GetTarget().GetTabId(), "the remote Worker selects the default tab")
	assert.Equal(t, []string{"agent-1"}, siblings.relayedSources(), "the relay states the calling tab")
}

// `open --new --worker` opens the browser tab on that Worker. A working
// directory of this tab means nothing there, so the payload states none.
func TestBrowserOpen_WorkerFlagOpensTheTabOnThatWorker(t *testing.T) {
	t.Setenv(controlenv.WorkingDirVariable, "/home/user/repo")
	local, remote := &fakeBrowserWorker{}, &fakeBrowserWorker{}
	startBrowserIPCWithSibling(t, &recordingHub{locateTab: testAgentTabRow()}, local, remote)

	runControl(t, "browser", "open", "--new", "--worker", "worker-B", "http://localhost:5173/").Data(t)
	assert.Empty(t, local.methods())
	calls := remote.recorded(leapmuxv1connect.WorkerPrivateServiceRegisterTabPayloadProcedure)
	require.Len(t, calls, 1)
	req := decodeCall(t, calls[0], &leapmuxv1.RegisterTabPayloadRequest{}).(*leapmuxv1.RegisterTabPayloadRequest)
	assert.Equal(t, "http://localhost:5173/", req.GetPayload().GetBrowser().GetUrl())
	assert.Empty(t, req.GetPayload().GetWorkingDir())
	assert.Empty(t, req.GetPayload().GetBrowser().GetNetworkWorkerId())
}

// `open --network` opens a new browser tab, even when a default tab exists,
// whose connections leave from that Worker. The host Worker itself states no
// route.
func TestBrowserOpen_NetworkFlagOpensARoutedTab(t *testing.T) {
	for _, tc := range []struct {
		name, network, want string
	}{
		{"another Worker", "worker-B", "worker-B"},
		{"the host Worker", "self", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := &fakeBrowserWorker{}
			startBrowserIPCWithSibling(t, &recordingHub{locateTab: testAgentTabRow()}, w, &fakeBrowserWorker{})

			data := runControl(t, "browser", "open", "--network", tc.network, "http://localhost:5173/").Data(t)
			assert.Equal(t, true, data["created"])
			assert.Equal(t, []string{leapmuxv1connect.WorkerPrivateServiceRegisterTabPayloadProcedure}, w.methods(),
				"--network opens a new tab; it navigates no default tab")
			req := decodeCall(t, w.recorded(leapmuxv1connect.WorkerPrivateServiceRegisterTabPayloadProcedure)[0], &leapmuxv1.RegisterTabPayloadRequest{}).(*leapmuxv1.RegisterTabPayloadRequest)
			assert.Equal(t, tc.want, req.GetPayload().GetBrowser().GetNetworkWorkerId())
		})
	}
}

// `open --profile` opens a new browser tab in the named profile, even when a
// default tab exists; the Worker refuses an agent's, which exits with 3.
func TestBrowserOpen_ProfileFlagOpensATabInTheProfile(t *testing.T) {
	w := &fakeBrowserWorker{}
	startBrowserIPC(t, &recordingHub{locateTab: testAgentTabRow()}, w)

	data := runControl(t, "browser", "open", "--profile", "work", "http://localhost:5173/").Data(t)
	assert.Equal(t, true, data["created"])
	assert.Equal(t, []string{leapmuxv1connect.WorkerPrivateServiceRegisterTabPayloadProcedure}, w.methods(),
		"--profile opens a new tab; it navigates no default tab")
	req := decodeCall(t, w.recorded(leapmuxv1connect.WorkerPrivateServiceRegisterTabPayloadProcedure)[0], &leapmuxv1.RegisterTabPayloadRequest{}).(*leapmuxv1.RegisterTabPayloadRequest)
	assert.Equal(t, "work", req.GetPayload().GetBrowser().GetProfile())

	refused := &fakeBrowserWorker{answers: map[string]func([]byte) (proto.Message, error){
		leapmuxv1connect.WorkerPrivateServiceRegisterTabPayloadProcedure: func([]byte) (proto.Message, error) {
			return nil, connect.NewError(connect.CodePermissionDenied, "only the user can open a browser profile")
		},
	}}
	startBrowserIPC(t, &recordingHub{locateTab: testAgentTabRow()}, refused)
	f := runControl(t, "browser", "open", "--profile", "work", "http://localhost:5173/").requireFailure(t, cli.CodePermissionDenied)
	assert.Contains(t, f.Message, "only the user can open a browser profile")
}

func TestBrowserProfileList_PrintsTheWorkersProfiles(t *testing.T) {
	w := &fakeBrowserWorker{}
	startBrowserIPC(t, &recordingHub{}, w)

	data := runControl(t, "browser", "profile", "list").Data(t)
	assert.Equal(t, []any{map[string]any{"name": "home"}, map[string]any{"name": "work"}}, data["profiles"])
	assert.Equal(t, []string{leapmuxv1connect.WorkerBrowserServiceListBrowserProfilesProcedure}, w.methods())

	o := runControlText(t, "browser", "profile", "list")
	require.Equal(t, cli.ExitOK, o.Code, o.Stderr)
	assert.Contains(t, o.Stdout, "PROFILE")
	assert.Contains(t, o.Stdout, "work")
}

func TestBrowserProfileDelete_DeletesOnTheWorker(t *testing.T) {
	w := &fakeBrowserWorker{}
	startBrowserIPC(t, &recordingHub{}, w)

	data := runControl(t, "browser", "profile", "delete", "work").Data(t)
	assert.Equal(t, "work", data["profile"])
	assert.Equal(t, true, data["deleted"])
	calls := w.recorded(leapmuxv1connect.WorkerBrowserServiceDeleteBrowserProfileProcedure)
	require.Len(t, calls, 1)
	requireProtoEqual(t, &leapmuxv1.DeleteBrowserProfileRequest{Profile: "work"}, decodeCall(t, calls[0], &leapmuxv1.DeleteBrowserProfileRequest{}))

	o := runControlText(t, "browser", "profile", "delete", "work")
	require.Equal(t, cli.ExitOK, o.Code, o.Stderr)
	assert.Equal(t, "deleted the browser profile work\n", o.Stdout)
}

// The Worker refuses a profile in use with FailedPrecondition, which a
// browser command exits with 5; a name that is no profile name is the
// Worker's InvalidArgument.
func TestBrowserProfileDelete_MapsTheWorkersRefusals(t *testing.T) {
	for _, tc := range []struct {
		code connect.Code
		want cli.Code
	}{
		{connect.CodeFailedPrecondition, cli.CodeBrowserRefused},
		{connect.CodeNotFound, cli.CodeNotFound},
		{connect.CodePermissionDenied, cli.CodePermissionDenied},
	} {
		t.Run(tc.code.String(), func(t *testing.T) {
			w := &fakeBrowserWorker{answers: map[string]func([]byte) (proto.Message, error){
				leapmuxv1connect.WorkerBrowserServiceDeleteBrowserProfileProcedure: func([]byte) (proto.Message, error) {
					return nil, connect.NewError(tc.code, "refused")
				},
			}}
			startBrowserIPC(t, &recordingHub{}, w)
			runControl(t, "browser", "profile", "delete", "work").requireFailure(t, tc.want)
		})
	}
	w := &fakeBrowserWorker{}
	startBrowserIPC(t, &recordingHub{}, w)
	runControl(t, "browser", "profile", "delete", " ").requireFailure(t, cli.CodeUsage)
	assert.Empty(t, w.methods(), "an empty name reaches no Worker")
}

func TestBrowserOpen_NetworkFlagRefusesConflictingArguments(t *testing.T) {
	for _, tc := range []struct {
		args    []string
		message string
	}{
		{[]string{"--network", "worker-B", "--tab", "abcd1234", "http://x/"}, "--network opens a new browser tab, so it excludes --tab and --page"},
		{[]string{"--network", "worker-B", "--page", "p2", "http://x/"}, "--network opens a new browser tab, so it excludes --tab and --page"},
		{[]string{"--network", " ", "http://x/"}, "--network is empty"},
		{[]string{"--profile", "work", "--tab", "abcd1234", "http://x/"}, "--profile opens a new browser tab, so it excludes --tab and --page"},
		{[]string{"--profile", "", "http://x/"}, "--profile is empty"},
	} {
		t.Run(strings.Join(tc.args, " "), func(t *testing.T) {
			w := &fakeBrowserWorker{}
			startBrowserIPCWithSibling(t, &recordingHub{}, w, &fakeBrowserWorker{})
			f := runControl(t, append([]string{"browser", "open"}, tc.args...)...).requireFailure(t, cli.CodeUsage)
			assert.Equal(t, tc.message, f.Message)
			assert.Empty(t, w.methods())
		})
	}
}

// --tab decides the Worker of the call, so an explicit --worker that names
// another Worker fails before any call; one that names the tab's Worker
// passes.
func TestBrowserLeaves_TabFlagRefusesAnotherWorker(t *testing.T) {
	browserRow := &leapmuxv1.WorkspaceTab{
		Tab:    &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_BROWSER, TabId: testBrowserTabID},
		TileId: "root-1", WorkerId: "worker-A", WorkspaceId: "ws-1",
	}
	local, remote := &fakeBrowserWorker{}, &fakeBrowserWorker{}
	startBrowserIPCWithSibling(t, &recordingHub{locateTab: browserRow, tabs: []*leapmuxv1.WorkspaceTab{browserRow}}, local, remote)

	f := runControl(t, "browser", "click", "e5", "--tab", testBrowserTabID, "--worker", "worker-B").requireFailure(t, cli.CodeUsage)
	assert.Contains(t, f.Message, "runs on Worker worker-A, not on Worker worker-B")
	assert.Empty(t, local.methods())
	assert.Empty(t, remote.methods())

	runControl(t, "browser", "click", "e5", "--tab", testBrowserTabID, "--worker", "worker-A").Data(t)
	assert.Len(t, local.recorded(leapmuxv1connect.WorkerBrowserServiceActOnBrowserProcedure), 1)
}

// A --tab that names a tab of another kind fails before any call to the
// Worker, with the kind that it has.
func TestBrowserLeaves_TabFlagRefusesATabOfAnotherKind(t *testing.T) {
	w := &fakeBrowserWorker{}
	startBrowserIPC(t, &recordingHub{locateTab: testAgentTabRow(), tabs: []*leapmuxv1.WorkspaceTab{testAgentTabRow()}}, w)

	f := runControl(t, "browser", "snapshot", "--tab", "agent-1").requireFailure(t, cli.CodeNotFound)
	assert.Equal(t, "tab agent-1 is not a browser tab; its type is agent", f.Message)
	assert.Empty(t, w.methods())
}

func TestParseBrowserLocator(t *testing.T) {
	valid := map[string]*leapmuxv1.BrowserLocator{
		"e5":              locRef("e5"),
		"@e5":             locRef("e5"),
		" e12 ":           locRef("e12"),
		"css=button.save": {Locator: &leapmuxv1.BrowserLocator_Selector{Selector: "button.save"}},
		"css= a > b ":     {Locator: &leapmuxv1.BrowserLocator_Selector{Selector: "a > b"}},
		"10,20":           {Locator: &leapmuxv1.BrowserLocator_Point{Point: &leapmuxv1.BrowserPoint{X: 10, Y: 20}}},
		"0,0.5":           {Locator: &leapmuxv1.BrowserLocator_Point{Point: &leapmuxv1.BrowserPoint{X: 0, Y: 0.5}}},
	}
	for raw, want := range valid {
		got, err := parseBrowserLocator(raw)
		require.NoError(t, err, raw)
		requireProtoEqual(t, want, got)
	}
	for _, raw := range []string{"10,", ",20", "css=", "css=  ", "e", "@", "@e", "e5x", "E5", "", "-1,5", "5,-1", "a,b", "1,2,3", "NaN,1", "Inf,1", "button"} {
		_, err := parseBrowserLocator(raw)
		require.Error(t, err, raw)
		assert.Equal(t, cli.CodeUsage, cli.FromError(err).Code, raw)
	}
}

// A <loc> that does not parse is a usage error that states why, and the
// command sends nothing. A flag's locator names the flag.
func TestBrowserLeaves_RefuseALocatorThatDoesNotParse(t *testing.T) {
	for _, tc := range []struct {
		args    []string
		message string
	}{
		{[]string{"click", "10,"}, `"10," is not a point; give "<x>,<y>" with two numbers of 0 or more`},
		{[]string{"click", "css="}, `"css=" needs a CSS selector after the "="`},
		{[]string{"fill", "e", "x"}, `"e" is not an element; give a ref such as "e5", "css=<selector>", or "<x>,<y>"`},
		{[]string{"type", "x", "--into", "css="}, `--into: "css=" needs a CSS selector after the "="`},
		{[]string{"press", "Enter", "--on", "-1,5"}, `--on: "-1,5" is not a point`},
		{[]string{"drag", "e1", "10,"}, `"10," is not a point`},
		{[]string{"get", "text", "css=a"}, `"css=a" is not a ref; give one from a snapshot`},
		{[]string{"snapshot", "--ref", "10,20"}, `"10,20" is not a ref; give one from a snapshot`},
	} {
		t.Run(strings.Join(tc.args, " "), func(t *testing.T) {
			w := &fakeBrowserWorker{}
			startBrowserIPC(t, &recordingHub{}, w)
			f := runControl(t, append([]string{"browser"}, tc.args...)...).requireFailure(t, cli.CodeUsage)
			assert.Contains(t, f.Message, tc.message)
			assert.Empty(t, w.methods())
		})
	}
}

func TestParseBrowserModifiers(t *testing.T) {
	// A separator with nothing after it adds no key, so "shift+" is shift.
	for raw, want := range map[string]int32{"": 0, "alt": 1, "ctrl": 2, "Control": 2, "meta": 4, "shift": 8, "shift+": 8, "ctrl,shift": 10, "Control+Alt": 3, "alt, meta": 5, "ctrl,ctrl": 2} {
		got, err := parseBrowserModifiers(raw)
		require.NoError(t, err, raw)
		assert.Equal(t, want, got, raw)
	}
	for _, raw := range []string{"hyper", "ctrl,cmd", "ctrl, ,shift"} {
		_, err := parseBrowserModifiers(raw)
		require.Error(t, err, raw)
		assert.Equal(t, cli.CodeUsage, cli.FromError(err).Code, raw)
	}
}

func TestParseBrowserViewportSize(t *testing.T) {
	w, h, err := parseBrowserViewportSize("1280x800")
	require.NoError(t, err)
	assert.Equal(t, []int32{1280, 800}, []int32{w, h})
	for _, raw := range []string{"", "1280", "1280x", "x800", "0x800", "1280x0", "-1x5", "1280X800", "12.5x8", "99999999999x1"} {
		_, _, err := parseBrowserViewportSize(raw)
		require.Error(t, err, raw)
		assert.Equal(t, cli.CodeUsage, cli.FromError(err).Code, raw)
	}
}

// A wait needs exactly one condition, and each refusal is a usage error that
// states why and sends nothing. A text condition refuses a blank value, as
// the Worker would match every page with it.
func TestBrowserWait_RefusesAnInvalidCondition(t *testing.T) {
	for _, tc := range []struct {
		args    []string
		message string
	}{
		{nil, "give the condition to wait for"},
		{[]string{"--text", "a", "--selector", "b"}, "--text and --selector exclude each other; give one condition"},
		{[]string{"--agent-control", "--delay-ms", "5"}, "--agent-control and --delay-ms exclude each other"},
		{[]string{"--text", ""}, "--text is empty"},
		{[]string{"--text-gone", " "}, "--text-gone is empty"},
		{[]string{"--url", "\t"}, "--url is empty"},
		{[]string{"--selector", ""}, "--selector is empty"},
		{[]string{"--text", "a", "--timeout", "0s"}, "--timeout must be from 1ms to 2m0s; got 0s"},
		{[]string{"--text", "a", "--timeout", "-1s"}, "--timeout must be from 1ms to 2m0s; got -1s"},
		{[]string{"--agent-control=false"}, "--agent-control=false states no condition"},
		{[]string{"--load", "never"}, `--load must be one of dom, load, idle; got "never"`},
		{[]string{"--delay-ms", "-1"}, "--delay-ms must be 0 or more"},
		{[]string{"--text", "a", "--page", " "}, "--page is empty"},
	} {
		t.Run(strings.Join(tc.args, " "), func(t *testing.T) {
			w := &fakeBrowserWorker{}
			startBrowserIPC(t, &recordingHub{}, w)
			f := runControl(t, append([]string{"browser", "wait"}, tc.args...)...).requireFailure(t, cli.CodeUsage)
			assert.Contains(t, f.Message, tc.message)
			assert.Empty(t, w.methods())
		})
	}
}

// --timeout of `wait` takes 1 ms to 2 m, the protocol's limit. A value outside
// them is a usage error that sends nothing: below 1 ms, timeout_ms would read
// 0, which selects the Worker's 30 s default, and above 2 m the Worker would
// refuse the call only after it was sent.
func TestBrowserWait_TakesOneMillisecondToTwoMinutes(t *testing.T) {
	for _, value := range []string{"500us", "2m0.001s", "1h"} {
		t.Run(value, func(t *testing.T) {
			w := &fakeBrowserWorker{}
			startBrowserIPC(t, &recordingHub{}, w)
			f := runControl(t, "browser", "wait", "--text", "Saved", "--timeout", value).requireFailure(t, cli.CodeUsage)
			assert.Contains(t, f.Message, "--timeout must be from 1ms to 2m0s")
			assert.Empty(t, w.methods())
		})
	}
	for value, wantMS := range map[string]int32{"1ms": 1, "2m": 120000} {
		t.Run(value, func(t *testing.T) {
			w := &fakeBrowserWorker{answers: map[string]func([]byte) (proto.Message, error){
				leapmuxv1connect.WorkerBrowserServiceWaitForBrowserProcedure: func([]byte) (proto.Message, error) {
					return &leapmuxv1.WaitForBrowserResponse{Target: testBrowserTarget(), Met: true}, nil
				},
			}}
			startBrowserIPC(t, &recordingHub{}, w)
			runControl(t, "browser", "wait", "--text", "Saved", "--timeout", value).Data(t)
			calls := w.recorded(leapmuxv1connect.WorkerBrowserServiceWaitForBrowserProcedure)
			require.Len(t, calls, 1)
			req := decodeCall(t, calls[0], &leapmuxv1.WaitForBrowserRequest{}).(*leapmuxv1.WaitForBrowserRequest)
			assert.Equal(t, wantMS, req.GetTimeoutMs())
		})
	}
}

// Each status of the Worker exits with the code of Design → The CLI, and a
// FailedPrecondition becomes browser_refused, which exits with 5.
func TestBrowserLeaves_MapTheWorkersStatusToTheirExitCodes(t *testing.T) {
	for _, tc := range []struct {
		code connect.Code
		want cli.Code
	}{
		{connect.CodeNotFound, cli.CodeNotFound},
		{connect.CodeFailedPrecondition, cli.CodeBrowserRefused},
		{connect.CodePermissionDenied, cli.CodePermissionDenied},
		{connect.CodeUnavailable, cli.CodeUnavailable},
	} {
		t.Run(tc.code.String(), func(t *testing.T) {
			const message = "the user controls this browser tab; wait with `leapmux browser wait --agent-control`"
			w := &fakeBrowserWorker{answers: map[string]func([]byte) (proto.Message, error){
				leapmuxv1connect.WorkerBrowserServiceActOnBrowserProcedure: func([]byte) (proto.Message, error) {
					return nil, connect.NewError(tc.code, message)
				},
			}}
			startBrowserIPC(t, &recordingHub{}, w)
			f := runControl(t, "browser", "click", "e5").requireFailure(t, tc.want)
			assert.Equal(t, message, f.Message, "the envelope keeps the Worker's words")
		})
	}
	wantExit := map[cli.Code]int{cli.CodeNotFound: 4, cli.CodeBrowserRefused: 5, cli.CodePermissionDenied: 3, cli.CodeUnavailable: 7, cli.CodeTimeout: 6}
	for code, exit := range wantExit {
		assert.Equal(t, exit, cli.ExitCode(code), code)
	}
}

// A wait whose condition did not hold within its timeout exits with 6.
func TestBrowserWait_ExitsWithSixWhenTheConditionDoesNotHold(t *testing.T) {
	w := &fakeBrowserWorker{answers: map[string]func([]byte) (proto.Message, error){
		leapmuxv1connect.WorkerBrowserServiceWaitForBrowserProcedure: func([]byte) (proto.Message, error) {
			return &leapmuxv1.WaitForBrowserResponse{Target: testBrowserTarget(), Met: false, ElapsedMs: 2000}, nil
		},
	}}
	startBrowserIPC(t, &recordingHub{}, w)
	f := runControl(t, "browser", "wait", "--agent-control", "--timeout", "2s").requireFailure(t, cli.CodeTimeout)
	assert.Equal(t, "the condition did not hold within 2s", f.Message)
	assert.Equal(t, []string{"the user still controls the browser tab; wait again, or ask the user to hand it back"}, f.Hints,
		"a wait for control says that the user still controls the tab")

	// Any other condition that did not hold has no such hint: nothing says
	// that the user holds the tab.
	f = runControl(t, "browser", "wait", "--text", "Saved", "--timeout", "2s").requireFailure(t, cli.CodeTimeout)
	assert.Equal(t, "the condition did not hold within 2s", f.Message)
	assert.Empty(t, f.Hints)
}

// `leapmux tab close` keeps the shared conversion of a Worker refusal:
// FailedPrecondition exits with 1, and PermissionDenied with 3. Only the
// browser leaves exit with 5.
func TestTabClose_KeepsItsExitCodesForAWorkerRefusal(t *testing.T) {
	for _, tc := range []struct {
		code connect.Code
		want cli.Code
	}{
		{connect.CodeFailedPrecondition, cli.CodeConflict},
		{connect.CodePermissionDenied, cli.CodePermissionDenied},
	} {
		t.Run(tc.code.String(), func(t *testing.T) {
			env := startBrowserCloseEnv(t, func([]byte) (proto.Message, error) {
				return nil, connect.NewError(tc.code, foreignBrowserMessage)
			})
			f := runControl(t, "tab", "close", testBrowserTabID).requireFailure(t, tc.want)
			assert.Contains(t, f.Message, foreignBrowserMessage)
			assert.Empty(t, env.worker.recorded(leapmuxv1connect.WorkerTabServiceCloseTabProcedure))
		})
	}
}

// browserCloseEnv is a tab socket whose hub holds one browser tab,
// testBrowserTabID, on worker-A, and whose Worker is a fake.
type browserCloseEnv struct {
	worker *fakeBrowserWorker
	order  *callOrder
}

// startBrowserCloseEnv starts a browserCloseEnv whose Worker answers
// InspectLastTabClose with inspect. The order records the inspection, the
// hub's SubmitOps, and the Worker's CloseTab.
func startBrowserCloseEnv(t *testing.T, inspect func([]byte) (proto.Message, error)) browserCloseEnv {
	t.Helper()
	row := &leapmuxv1.WorkspaceTab{
		Tab:    &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_BROWSER, TabId: testBrowserTabID},
		TileId: "root-1", WorkerId: "worker-A", WorkspaceId: "ws-1",
	}
	state := newStateBuilder().
		workspace("ws-1", "root-1").
		leafNode("root-1", "", "m").
		tabOnWorker(testBrowserTabID, "root-1", "worker-A", leapmuxv1.TabType_TAB_TYPE_BROWSER).
		st
	order := &callOrder{}
	w := &fakeBrowserWorker{order: order, answers: map[string]func([]byte) (proto.Message, error){
		leapmuxv1connect.WorkerGitServiceInspectLastTabCloseProcedure: inspect,
	}}
	startBrowserIPC(t, &recordingHub{}, w, func(r *controlipc.Router) {
		r.Hub = &phase3bHub{fn: func(method string, body []byte) (proto.Message, error) {
			switch method {
			case leapmuxv1connect.WorkspaceServiceLocateTabProcedure:
				var req leapmuxv1.LocateTabRequest
				if err := proto.Unmarshal(body, &req); err != nil {
					return nil, err
				}
				if req.GetTabId() != testBrowserTabID {
					return nil, connect.NewError(connect.CodeNotFound, "tab not found")
				}
				return &leapmuxv1.LocateTabResponse{Tab: row}, nil
			case leapmuxv1connect.UserCRDTGetMaterializedProcedure:
				return &leapmuxv1.GetMaterializedResponse{State: state}, nil
			case leapmuxv1connect.UserCRDTSubmitOpsProcedure:
				order.add("SubmitOps")
				return &leapmuxv1.SubmitOpsResponse{Results: []*leapmuxv1.BatchResult{{}}}, nil
			default:
				return &leapmuxv1.ListTabsResponse{Tabs: []*leapmuxv1.WorkspaceTab{row}}, nil
			}
		}}
	})
	return browserCloseEnv{worker: w, order: order}
}

// closeSteps returns the steps of a close in order: the inspection, the hub's
// tombstone, and the Worker's CloseTab.
func (e browserCloseEnv) closeSteps() []string {
	var out []string
	for _, name := range e.order.snapshot() {
		switch name {
		case "InspectLastTabClose", "SubmitOps", "CloseTab":
			out = append(out, name)
		}
	}
	return out
}

// `browser close` runs the close of `tab close`: the Worker's inspection,
// then the hub's tombstone, then the Worker's CloseTab.
func TestBrowserClose_InspectsThenTombstonesThenClosesOnTheWorker(t *testing.T) {
	t.Run("with --tab", func(t *testing.T) {
		env := startBrowserCloseEnv(t, nil)
		data := runControl(t, "browser", "close", "--tab", testBrowserTabID).Data(t)
		assert.Equal(t, testBrowserTabID, data["id"])
		assert.Equal(t, "browser", data["type"])
		assert.Equal(t, []string{"InspectLastTabClose", "SubmitOps", "CloseTab"}, env.closeSteps())
		closes := env.worker.recorded(leapmuxv1connect.WorkerTabServiceCloseTabProcedure)
		require.Len(t, closes, 1)
		got := decodeCall(t, closes[0], &leapmuxv1.CloseTabRequest{}).(*leapmuxv1.CloseTabRequest)
		assert.Equal(t, leapmuxv1.TabType_TAB_TYPE_BROWSER, got.GetTab().GetTabType())
		assert.Equal(t, testBrowserTabID, got.GetTab().GetTabId())
	})
	t.Run("without --tab closes the newest browser tab", func(t *testing.T) {
		env := startBrowserCloseEnv(t, nil)
		env.worker.setAnswer(leapmuxv1connect.WorkerBrowserServiceListBrowserTabsProcedure, func([]byte) (proto.Message, error) {
			return &leapmuxv1.ListBrowserTabsResponse{Tabs: []*leapmuxv1.BrowserTabSummary{
				{TabId: testBrowserTabID}, {TabId: fullTestID("browser-old")},
			}}, nil
		})
		data := runControl(t, "browser", "close").Data(t)
		assert.Equal(t, testBrowserTabID, data["id"])
		assert.Equal(t, []string{"InspectLastTabClose", "SubmitOps", "CloseTab"}, env.closeSteps())
	})
}

// A close that the Worker's inspection refuses exits with 5 and submits no
// tombstone, so the hub keeps the tab.
func TestBrowserClose_StopsBeforeTheTombstoneWhenTheInspectionRefuses(t *testing.T) {
	env := startBrowserCloseEnv(t, func([]byte) (proto.Message, error) {
		return nil, connect.NewError(connect.CodeFailedPrecondition, foreignBrowserMessage)
	})
	env.worker.setAnswer(leapmuxv1connect.WorkerBrowserServiceListBrowserTabsProcedure, func([]byte) (proto.Message, error) {
		return &leapmuxv1.ListBrowserTabsResponse{Tabs: []*leapmuxv1.BrowserTabSummary{
			{TabId: testBrowserTabID, OwnerTabId: "other-agent", BoundAgentId: "agent-1"},
			{TabId: fullTestID("browser-old"), OwnerTabId: "agent-1"},
		}}, nil
	})
	for _, target := range [][]string{nil, {"--tab", testBrowserTabID}} {
		args := append([]string{"browser", "close"}, target...)
		f := runControl(t, args...).requireFailure(t, cli.CodeBrowserRefused)
		assert.Equal(t, foreignBrowserMessage, f.Message)
	}
	assert.Equal(t, []string{"InspectLastTabClose", "InspectLastTabClose"}, env.closeSteps())
}

func TestBrowserPageActions_SendTheURLGuardToTheAddressedPage(t *testing.T) {
	const prefix = "http://localhost:5173/safe"
	for _, tc := range []struct {
		name       string
		args       []string
		op         leapmuxv1.BrowserPageOperation
		targetPage string
		actionPage string
		url        string
	}{
		{"new from the active page", []string{"new"}, leapmuxv1.BrowserPageOperation_BROWSER_PAGE_OPERATION_NEW, "", "", ""},
		{"new from an explicit page", []string{"new", "http://localhost:5173/next", "--page", "p2"}, leapmuxv1.BrowserPageOperation_BROWSER_PAGE_OPERATION_NEW, "p2", "", "http://localhost:5173/next"},
		{"select the positional page", []string{"select", "p2"}, leapmuxv1.BrowserPageOperation_BROWSER_PAGE_OPERATION_SELECT, "p2", "p2", ""},
		{"close the positional page", []string{"close", "p2"}, leapmuxv1.BrowserPageOperation_BROWSER_PAGE_OPERATION_CLOSE, "p2", "p2", ""},
		{"select with a matching alias", []string{"select", "p2", "--page", "p2"}, leapmuxv1.BrowserPageOperation_BROWSER_PAGE_OPERATION_SELECT, "p2", "p2", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := &fakeBrowserWorker{}
			startBrowserIPC(t, &recordingHub{}, w)

			args := append([]string{"browser", "page"}, tc.args...)
			runControl(t, append(args, "--expect-url", prefix)...).Data(t)

			calls := w.recorded(leapmuxv1connect.WorkerBrowserServiceActOnBrowserProcedure)
			require.Len(t, calls, 1)
			req := decodeCall(t, calls[0], &leapmuxv1.ActOnBrowserRequest{}).(*leapmuxv1.ActOnBrowserRequest)
			assert.Equal(t, prefix, req.GetExpectUrlPrefix())
			assert.Equal(t, tc.targetPage, req.GetTarget().GetPageId())
			requireProtoEqual(t, &leapmuxv1.BrowserPageAction{Operation: tc.op, PageId: tc.actionPage, Url: tc.url}, req.GetPage())
		})
	}
}

func TestBrowserPageActions_RefuseConflictingPageIDs(t *testing.T) {
	w := &fakeBrowserWorker{}
	startBrowserIPC(t, &recordingHub{}, w)

	for _, verb := range []string{"select", "close"} {
		for _, guard := range [][]string{nil, {"--expect-url", "http://localhost:5173/safe"}} {
			args := append([]string{"browser", "page", verb, "p2", "--page", "p3"}, guard...)
			f := runControl(t, args...).requireFailure(t, cli.CodeUsage)
			assert.Contains(t, f.Message, "--page must match")
		}
	}
	assert.Empty(t, w.methods())
}

func TestBrowserCloseAndPageListRefuseWhenNoDefaultTabExists(t *testing.T) {
	w := &fakeBrowserWorker{answers: map[string]func([]byte) (proto.Message, error){
		leapmuxv1connect.WorkerBrowserServiceListBrowserTabsProcedure: func(body []byte) (proto.Message, error) {
			var req leapmuxv1.ListBrowserTabsRequest
			if err := proto.Unmarshal(body, &req); err != nil {
				return nil, err
			}
			if req.TabId != nil {
				return nil, connect.NewError(connect.CodeNotFound, "this tab owns no browser tab and is bound to none")
			}
			return &leapmuxv1.ListBrowserTabsResponse{}, nil
		},
	}}
	startBrowserIPC(t, &recordingHub{}, w)
	runControl(t, "browser", "close").requireFailure(t, cli.CodeNotFound)
	runControl(t, "browser", "page", "list").requireFailure(t, cli.CodeNotFound)
	assert.Empty(t, w.recorded(leapmuxv1connect.WorkerTabServiceCloseTabProcedure))
}

// Outside a LeapMux tab no calling tab exists, so a leaf that relies on the
// default browser tab asks for --tab before it calls anything.
func TestBrowserDefaultTab_NeedsTheTabFlagOutsideATab(t *testing.T) {
	hub, err := control.NewClientOrAnonymous("https://hub.example.test")
	require.NoError(t, err)
	s := &session{c: hub}
	assert.False(t, s.hasCallingTab())
	e := cli.FromError(s.requireCallingTab())
	assert.Equal(t, cli.CodeUsage, e.Code)
	assert.Contains(t, e.Message, "--tab")
	_, err = s.browserCallFor("", "")
	assert.Equal(t, cli.CodeUsage, cli.FromError(err).Code)
	_, err = s.defaultBrowserTabID()
	assert.Equal(t, cli.CodeUsage, cli.FromError(err).Code)
}

// `page list` prints the pages of the browser tab and marks the active one.
func TestBrowserPageList_MarksTheActivePage(t *testing.T) {
	w := &fakeBrowserWorker{answers: map[string]func([]byte) (proto.Message, error){
		leapmuxv1connect.WorkerBrowserServiceListBrowserTabsProcedure: func([]byte) (proto.Message, error) {
			return &leapmuxv1.ListBrowserTabsResponse{Tabs: []*leapmuxv1.BrowserTabSummary{{
				TabId: testBrowserTabID, Status: leapmuxv1.BrowserSessionStatus_BROWSER_SESSION_STATUS_READY,
				Pages: []*leapmuxv1.BrowserPage{
					{PageId: "p1", Url: "http://localhost:5173/a"},
					{PageId: "p2", Url: "http://localhost:5173/b", Title: "B", Loading: true},
				},
				ActivePageId: "p2",
			}}}, nil
		},
	}}
	startBrowserIPC(t, &recordingHub{}, w)

	o := runControlText(t, "browser", "page", "list")
	require.Equal(t, cli.ExitOK, o.Code, o.Stderr)
	calls := w.recorded(leapmuxv1connect.WorkerBrowserServiceListBrowserTabsProcedure)
	require.Len(t, calls, 1)
	req := decodeCall(t, calls[0], &leapmuxv1.ListBrowserTabsRequest{}).(*leapmuxv1.ListBrowserTabsRequest)
	require.NotNil(t, req.TabId, "a page list asks for the caller's default tab")
	assert.Empty(t, req.GetTabId())
	assert.Equal(t, strings.Join([]string{
		"[tab browser0 page p2 http://localhost:5173/b]",
		"  p1 http://localhost:5173/a",
		`* p2 http://localhost:5173/b "B" (loading)`,
		"",
	}, "\n"), o.Stdout)

	data := runControl(t, "browser", "page", "list").Data(t)
	pages, ok := data["pages"].([]any)
	require.True(t, ok)
	require.Len(t, pages, 2)
	assert.Equal(t, false, pages[0].(map[string]any)["active"])
	assert.Equal(t, true, pages[1].(map[string]any)["active"])
	assert.Equal(t, "ready", data["status"])
}

// The text form starts with the tab, the page, and the URL, then lists each
// effect of the action; --json prints the same result as one envelope.
func TestBrowserAction_PrintsTheTargetAndEachEffect(t *testing.T) {
	target := &leapmuxv1.BrowserTargetInfo{TabId: testBrowserTabID, PageId: "p1", Url: "http://localhost:5173/next"}
	w := &fakeBrowserWorker{answers: map[string]func([]byte) (proto.Message, error){
		leapmuxv1connect.WorkerBrowserServiceActOnBrowserProcedure: func([]byte) (proto.Message, error) {
			return &leapmuxv1.ActOnBrowserResponse{Target: target, Effects: &leapmuxv1.BrowserEffects{
				Navigated:     true,
				OpenedPageIds: []string{"p2"},
				Dialog:        &leapmuxv1.BrowserDialog{Kind: leapmuxv1.BrowserDialogKind_BROWSER_DIALOG_KIND_CONFIRM, Message: "Sure?"},
				Errors: []*leapmuxv1.BrowserConsoleEntry{{
					Level: leapmuxv1.BrowserConsoleLevel_BROWSER_CONSOLE_LEVEL_ERROR, Text: "boom\x1b[31m", Url: "http://localhost:5173/app.js", Line: 3,
				}},
				FailedRequests: []*leapmuxv1.BrowserNetworkEntry{{Method: "GET", Url: "http://localhost:5173/api", Failure: "net::ERR_FAILED"}},
			}}, nil
		},
	}}
	startBrowserIPC(t, &recordingHub{}, w)

	o := runControlText(t, "browser", "click", "e5")
	require.Equal(t, cli.ExitOK, o.Code, o.Stderr)
	lines := strings.Split(strings.TrimRight(o.Stdout, "\n"), "\n")
	require.Len(t, lines, 6, o.Stdout)
	assert.Equal(t, "[tab browser0 page p1 http://localhost:5173/next]", lines[0])
	assert.Equal(t, "navigated to http://localhost:5173/next", lines[1])
	assert.Equal(t, "opened page p2", lines[2])
	assert.True(t, strings.HasPrefix(lines[3], `dialog: confirm "Sure?"`), lines[3])
	assert.True(t, strings.HasPrefix(lines[4], "console error: boom"), lines[4])
	assert.NotContains(t, lines[4], "\x1b", "text from a page cannot reach the terminal as an escape sequence")
	assert.True(t, strings.HasSuffix(lines[4], "(http://localhost:5173/app.js:3)"), lines[4])
	assert.Equal(t, "request failed: GET http://localhost:5173/api: net::ERR_FAILED", lines[5])

	data := runControl(t, "browser", "click", "e5").Data(t)
	gotTarget, ok := data["target"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, testBrowserTabID, gotTarget["tab_id"])
	effects, ok := data["effects"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, true, effects["navigated"])
	assert.Equal(t, []any{"p2"}, effects["opened_pages"])
}

// `eval` prints the JSON of the result after the header, and embeds it as JSON
// in the envelope.
func TestBrowserEval_PrintsTheJSONOfTheResult(t *testing.T) {
	w := &fakeBrowserWorker{answers: map[string]func([]byte) (proto.Message, error){
		leapmuxv1connect.WorkerBrowserServiceActOnBrowserProcedure: func([]byte) (proto.Message, error) {
			return &leapmuxv1.ActOnBrowserResponse{Target: testBrowserTarget(), Effects: &leapmuxv1.BrowserEffects{}, EvalJson: `{"title":"App","n":2}`}, nil
		},
	}}
	startBrowserIPC(t, &recordingHub{}, w)

	o := runControlText(t, "browser", "eval", "({title: document.title, n: 2})")
	require.Equal(t, cli.ExitOK, o.Code, o.Stderr)
	assert.Equal(t, "[tab browser0 page p1 http://localhost:5173/]\n{\"title\":\"App\",\"n\":2}\n", o.Stdout)

	data := runControl(t, "browser", "eval", "document.title").Data(t)
	assert.Equal(t, map[string]any{"title": "App", "n": float64(2)}, data["eval"])
}

// A screenshot without --out goes to .leapmux/tmp/browser/ under the top
// level of the git repository, and .leapmux/tmp/ joins .git/info/exclude.
func TestBrowserScreenshot_WritesUnderTheRepositoryTmpDirectory(t *testing.T) {
	repo := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(repo, ".git", "info"), 0o755))
	sub := filepath.Join(repo, "web", "src")
	require.NoError(t, os.MkdirAll(sub, 0o755))
	w := &fakeBrowserWorker{}
	startBrowserIPC(t, &recordingHub{}, w)
	t.Chdir(sub)

	first := runControl(t, "browser", "screenshot").Data(t)
	second := runControl(t, "browser", "screenshot").Data(t)

	wantDir, err := filepath.EvalSymlinks(filepath.Join(repo, ".leapmux", "tmp", "browser"))
	require.NoError(t, err)
	for _, data := range []map[string]any{first, second} {
		path, ok := data["path"].(string)
		require.True(t, ok)
		dir, err := filepath.EvalSymlinks(filepath.Dir(path))
		require.NoError(t, err)
		assert.Equal(t, wantDir, dir)
		assert.True(t, strings.HasPrefix(filepath.Base(path), "browser0-"), path)
		assert.Equal(t, ".png", filepath.Ext(path))
		content, err := os.ReadFile(path)
		require.NoError(t, err)
		assert.Equal(t, testPNG, content)
		info, err := os.Stat(path)
		require.NoError(t, err)
		if filepath.Separator == '/' {
			assert.Equal(t, os.FileMode(0o600), info.Mode().Perm(), "a page can show private data, so only the owner reads the file")
		}
	}
	assert.NotEqual(t, first["path"], second["path"], "a second screenshot never replaces the first")
	exclude, err := os.ReadFile(filepath.Join(repo, ".git", "info", "exclude"))
	require.NoError(t, err)
	assert.Contains(t, string(exclude), ".leapmux/tmp/")
}

// Two screenshots in the same millisecond keep both files: the second takes
// the next free name.
func TestPlaceBrowserOutput_NeverReplacesAnExistingFile(t *testing.T) {
	t.Chdir(t.TempDir())
	first, err := placeBrowserOutput("", "browser0-20261203T104512.123Z", ".png", []byte("one"))
	require.NoError(t, err)
	second, err := placeBrowserOutput("", "browser0-20261203T104512.123Z", ".png", []byte("two"))
	require.NoError(t, err)
	assert.Equal(t, "browser0-20261203T104512.123Z.png", filepath.Base(first))
	assert.Equal(t, "browser0-20261203T104512.123Z-2.png", filepath.Base(second))
	content, err := os.ReadFile(first)
	require.NoError(t, err)
	assert.Equal(t, "one", string(content))

	chosen := filepath.Join(t.TempDir(), "new", "dir", "shot.png")
	got, err := placeBrowserOutput(chosen, "unused", ".png", []byte("three"))
	require.NoError(t, err)
	assert.Equal(t, chosen, got)
	got, err = placeBrowserOutput(chosen, "unused", ".png", []byte("four"))
	require.NoError(t, err, "a chosen file is replaced")
	content, err = os.ReadFile(got)
	require.NoError(t, err)
	assert.Equal(t, "four", string(content))
}

func TestBrowserScreenshot_RefusesConflictingFlags(t *testing.T) {
	for _, tc := range []struct {
		args    []string
		message string
	}{
		{[]string{"e5", "--full-page"}, "--full-page captures the whole page, so it excludes a ref"},
		{[]string{"--quality", "70"}, "--quality needs --jpeg"},
		{[]string{"--jpeg", "--quality", "0"}, "--quality must be from 1 to 100"},
		{[]string{"--jpeg", "--quality", "101"}, "--quality must be from 1 to 100"},
		{[]string{"--jpeg", "--quality", "-1"}, "--quality must be 0 or more"},
		{[]string{"--max-width", "-1"}, "--max-width must be 0 or more"},
		{[]string{"--out", " "}, "--out is empty"},
		{[]string{"css=main"}, `"css=main" is not a ref`},
	} {
		t.Run(strings.Join(tc.args, " "), func(t *testing.T) {
			w := &fakeBrowserWorker{}
			startBrowserIPC(t, &recordingHub{}, w)
			f := runControl(t, append([]string{"browser", "screenshot"}, tc.args...)...).requireFailure(t, cli.CodeUsage)
			assert.Contains(t, f.Message, tc.message)
			assert.Empty(t, w.methods())
		})
	}
}

// The Worker's quality limits are 1 and 100, and both pass.
func TestBrowserScreenshot_TakesTheQualityLimits(t *testing.T) {
	for _, quality := range []int32{1, 100} {
		w := &fakeBrowserWorker{}
		startBrowserIPC(t, &recordingHub{}, w)
		out := filepath.Join(t.TempDir(), "shot.jpg")
		runControl(t, "browser", "screenshot", "--jpeg", "--quality", strconv.Itoa(int(quality)), "--out", out).Data(t)
		calls := w.recorded(leapmuxv1connect.WorkerBrowserServiceInspectBrowserProcedure)
		require.Len(t, calls, 1)
		req := decodeCall(t, calls[0], &leapmuxv1.InspectBrowserRequest{}).(*leapmuxv1.InspectBrowserRequest)
		assert.Equal(t, quality, req.GetScreenshot().GetQuality())
	}
}

// A Worker that returns no image fails the command, and no file appears.
func TestBrowserScreenshot_FailsWhenTheWorkerReturnsNoImage(t *testing.T) {
	w := &fakeBrowserWorker{answers: map[string]func([]byte) (proto.Message, error){
		leapmuxv1connect.WorkerBrowserServiceInspectBrowserProcedure: func([]byte) (proto.Message, error) {
			return &leapmuxv1.InspectBrowserResponse{Target: testBrowserTarget(), Result: &leapmuxv1.InspectBrowserResponse_Screenshot{
				Screenshot: &leapmuxv1.BrowserScreenshotResult{MimeType: "image/png"},
			}}, nil
		},
	}}
	startBrowserIPC(t, &recordingHub{}, w)
	dir := t.TempDir()
	t.Chdir(dir)

	f := runControl(t, "browser", "screenshot").requireFailure(t, cli.CodeInternal)
	assert.Equal(t, "the Worker returned no image", f.Message)
	_, err := os.Stat(filepath.Join(dir, ".leapmux"))
	assert.True(t, errors.Is(err, os.ErrNotExist), "no output directory or file: %v", err)
}

// The text form prints the file and the size of the image, and the quiet form
// its path alone. A JPEG that the Worker reports by its MIME type gets ".jpg"
// even when the command asked for a PNG.
func TestBrowserScreenshot_PrintsTheFile(t *testing.T) {
	w := &fakeBrowserWorker{answers: map[string]func([]byte) (proto.Message, error){
		leapmuxv1connect.WorkerBrowserServiceInspectBrowserProcedure: func([]byte) (proto.Message, error) {
			return &leapmuxv1.InspectBrowserResponse{Target: testBrowserTarget(), Result: &leapmuxv1.InspectBrowserResponse_Screenshot{
				Screenshot: &leapmuxv1.BrowserScreenshotResult{Image: []byte("jpeg bytes"), MimeType: "image/jpeg", Width: 640, Height: 400},
			}}, nil
		},
	}}
	startBrowserIPC(t, &recordingHub{}, w)
	t.Chdir(t.TempDir())

	o := runControlText(t, "browser", "screenshot")
	require.Equal(t, cli.ExitOK, o.Code, o.Stderr)
	lines := strings.Split(strings.TrimRight(o.Stdout, "\n"), "\n")
	require.Len(t, lines, 2, o.Stdout)
	assert.Equal(t, "[tab browser0 page p1 http://localhost:5173/]", lines[0])
	const size = " (640x400 image/jpeg, 10 bytes)"
	require.True(t, strings.HasPrefix(lines[1], "saved ") && strings.HasSuffix(lines[1], size), lines[1])
	path := strings.TrimSuffix(strings.TrimPrefix(lines[1], "saved "), size)
	assert.Equal(t, ".jpg", filepath.Ext(path), "the MIME type decides the extension")
	content, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, "jpeg bytes", string(content))

	quiet := runControlText(t, "browser", "screenshot", "-q")
	require.Equal(t, cli.ExitOK, quiet.Code, quiet.Stderr)
	quietPath := strings.TrimSuffix(quiet.Stdout, "\n")
	assert.True(t, filepath.IsAbs(quietPath), quietPath)
	assert.NotEqual(t, path, quietPath, "a second screenshot never replaces the first")
	_, err = os.Stat(quietPath)
	assert.NoError(t, err)
}

func TestBrowserImageExtension(t *testing.T) {
	png, jpeg := leapmuxv1.BrowserImageFormat_BROWSER_IMAGE_FORMAT_PNG, leapmuxv1.BrowserImageFormat_BROWSER_IMAGE_FORMAT_JPEG
	for _, tc := range []struct {
		mimeType string
		format   leapmuxv1.BrowserImageFormat
		want     string
	}{
		{"image/png", jpeg, ".png"},
		{" Image/JPEG ", png, ".jpg"},
		{"", jpeg, ".jpg"},
		{"", png, ".png"},
		{"image/webp", jpeg, ".jpg"},
		{"image/webp", leapmuxv1.BrowserImageFormat_BROWSER_IMAGE_FORMAT_UNSPECIFIED, ".png"},
	} {
		assert.Equal(t, tc.want, browserImageExtension(tc.mimeType, tc.format), "%q %s", tc.mimeType, tc.format)
	}
}

// The name of an output file holds the short tab id and the UTC time to the
// millisecond. A result without a tab id names the file "browser".
func TestBrowserOutputName(t *testing.T) {
	at := time.Date(2026, 12, 4, 19, 45, 12, 123456789, time.FixedZone("UTC+9", 9*60*60))
	assert.Equal(t, "browser0-20261204T104512.123Z", browserOutputName(testBrowserTabID, at))
	assert.Equal(t, "browser-20261204T104512.123Z", browserOutputName("", at))
}

// The output directory takes at most browserOutputAttempts names for one base
// name. When every one exists, the write fails, and no file is replaced.
func TestPlaceBrowserOutput_FailsWhenEveryNameIsTaken(t *testing.T) {
	t.Chdir(t.TempDir())
	const base = "browser0-20261203T104512.123Z"
	dir, err := browserOutputDir()
	require.NoError(t, err)
	require.NoError(t, os.MkdirAll(dir, 0o700))
	// The names that placeBrowserOutput tries, in its order. A plain write
	// takes each one, because a durable write per name is slow.
	for n := 1; n <= browserOutputAttempts; n++ {
		name := base + ".png"
		if n > 1 {
			name = fmt.Sprintf("%s-%d.png", base, n)
		}
		require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte("taken"), 0o600))
	}
	_, err = placeBrowserOutput("", base, ".png", []byte("new"))
	e := cli.FromError(err)
	assert.Equal(t, cli.CodeInternal, e.Code)
	assert.Contains(t, e.Message, "100 files named "+base+"*.png already exist")
	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	assert.Len(t, entries, browserOutputAttempts, "the failed write adds no file")
	content, err := os.ReadFile(filepath.Join(dir, base+".png"))
	require.NoError(t, err)
	assert.Equal(t, "taken", string(content))

	// The last name is still one to try: when it is free, the write takes it.
	last := filepath.Join(dir, fmt.Sprintf("%s-%d.png", base, browserOutputAttempts))
	require.NoError(t, os.Remove(last))
	got, err := placeBrowserOutput("", base, ".png", []byte("new"))
	require.NoError(t, err)
	assert.Equal(t, last, got)
	content, err = os.ReadFile(last)
	require.NoError(t, err)
	assert.Equal(t, "new", string(content))
}

// `network show --bodies` saves each body that is not empty, and prints the
// paths.
func TestBrowserNetworkShow_SavesTheBodies(t *testing.T) {
	outDir := t.TempDir()
	w := &fakeBrowserWorker{answers: map[string]func([]byte) (proto.Message, error){
		leapmuxv1connect.WorkerBrowserServiceInspectBrowserProcedure: func([]byte) (proto.Message, error) {
			return &leapmuxv1.InspectBrowserResponse{Target: testBrowserTarget(), Result: &leapmuxv1.InspectBrowserResponse_NetworkGet{NetworkGet: &leapmuxv1.BrowserNetworkGetResult{
				Entry:           &leapmuxv1.BrowserNetworkEntry{RequestId: "1000.5", Method: "POST", Url: "http://localhost:5173/api", Status: 201},
				RequestHeaders:  []*leapmuxv1.BrowserHeader{{Name: "Cookie", Value: "[redacted]"}},
				ResponseBody:    []byte(`{"ok":true}`),
				ResponseHeaders: []*leapmuxv1.BrowserHeader{{Name: "Content-Type", Value: "application/json"}},
			}}}, nil
		},
	}}
	startBrowserIPC(t, &recordingHub{}, w)

	data := runControl(t, "browser", "network", "show", "1000.5", "--bodies", "--out-dir", outDir).Data(t)
	assert.Nil(t, data["request_body_path"], "an empty request body writes no file")
	path, ok := data["response_body_path"].(string)
	require.True(t, ok)
	assert.Equal(t, outDir, filepath.Dir(path))
	assert.True(t, strings.HasSuffix(path, "-1000.5-response.body"), path)
	content, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, `{"ok":true}`, string(content))

	runControl(t, "browser", "network", "show", "1000.5", "--out-dir", outDir).requireFailure(t, cli.CodeUsage)
}

func TestBrowserFileSafe(t *testing.T) {
	assert.Equal(t, "1000.5", browserFileSafe("1000.5"))
	assert.Equal(t, "a_b_c_d", browserFileSafe("a/b\\c d"))
	assert.Equal(t, "..", browserFileSafe(".."), "a dot stays, and the caller prefixes the name, so no part leaves the directory")
	assert.Equal(t, "__", browserFileSafe("한글"), "each character outside the set becomes one underscore")
}

// A read of an attribute that the element lacks says so, instead of printing
// an empty value.
func TestBrowserGetAttr_SaysWhenTheAttributeIsAbsent(t *testing.T) {
	w := &fakeBrowserWorker{answers: map[string]func([]byte) (proto.Message, error){
		leapmuxv1connect.WorkerBrowserServiceInspectBrowserProcedure: func([]byte) (proto.Message, error) {
			return &leapmuxv1.InspectBrowserResponse{Target: testBrowserTarget(), Result: &leapmuxv1.InspectBrowserResponse_Read{Read: &leapmuxv1.BrowserReadResult{}}}, nil
		},
	}}
	startBrowserIPC(t, &recordingHub{}, w)
	o := runControlText(t, "browser", "get", "attr", "href", "e7")
	require.Equal(t, cli.ExitOK, o.Code, o.Stderr)
	assert.Equal(t, "[tab browser0 page p1 http://localhost:5173/]\n(the element has no attribute \"href\")\n", o.Stdout)
}

// `open` without --new navigates the default browser tab when one exists, and
// opens no tab.
func TestBrowserOpen_NavigatesTheDefaultTabWhenOneExists(t *testing.T) {
	w := &fakeBrowserWorker{}
	startBrowserIPC(t, &recordingHub{}, w)

	data := runControl(t, "browser", "open", "http://localhost:5173/", "--focus").Data(t)
	assert.Equal(t, false, data["created"])
	assert.Equal(t, []string{
		leapmuxv1connect.WorkerBrowserServiceActOnBrowserProcedure,
		leapmuxv1connect.WorkerPrivateServiceRevealTabProcedure,
	}, w.methods(), "--focus reveals the navigated tab, and no tab opens")
	reveal := decodeCall(t, w.recorded(leapmuxv1connect.WorkerPrivateServiceRevealTabProcedure)[0], &leapmuxv1.RevealTabRequest{}).(*leapmuxv1.RevealTabRequest)
	assert.Equal(t, testBrowserTabID, reveal.GetTabId())
}

// `open` without a default browser tab, and `open --new` always, opens a
// browser tab right after the calling tab, with no owner in the request.
func TestBrowserOpen_OpensABrowserTabAfterTheCallingTab(t *testing.T) {
	for _, tc := range []struct {
		name       string
		args       []string
		wantMethod []string
	}{
		{"no default tab", []string{"http://localhost:5173/"}, []string{
			leapmuxv1connect.WorkerBrowserServiceActOnBrowserProcedure,
			leapmuxv1connect.WorkerPrivateServiceRegisterTabPayloadProcedure,
		}},
		{"--new", []string{"--new", "http://localhost:5173/"}, []string{
			leapmuxv1connect.WorkerPrivateServiceRegisterTabPayloadProcedure,
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := &fakeBrowserWorker{answers: map[string]func([]byte) (proto.Message, error){
				leapmuxv1connect.WorkerBrowserServiceActOnBrowserProcedure: func([]byte) (proto.Message, error) {
					return &leapmuxv1.ActOnBrowserResponse{MissingDefault: true}, nil
				},
			}}
			startBrowserIPC(t, &recordingHub{locateTab: testAgentTabRow()}, w)

			data := runControl(t, append([]string{"browser", "open"}, tc.args...)...).Data(t)
			assert.Equal(t, tc.wantMethod, w.methods(), "a new tab is in the background without --focus")
			calls := w.recorded(leapmuxv1connect.WorkerPrivateServiceRegisterTabPayloadProcedure)
			require.Len(t, calls, 1)
			req := decodeCall(t, calls[0], &leapmuxv1.RegisterTabPayloadRequest{}).(*leapmuxv1.RegisterTabPayloadRequest)
			browser := req.GetPayload().GetBrowser()
			require.NotNil(t, browser, "the payload is a browser payload")
			assert.Equal(t, "http://localhost:5173/", browser.GetUrl())
			assert.Empty(t, browser.GetOwnerTabId(), "the Worker sets the owner from the calling tab")
			assert.Empty(t, browser.GetBoundAgentId())
			placement := req.GetCreation().GetPlacement()
			assert.Equal(t, leapmuxv1.TabInsertion_TAB_INSERTION_AFTER, placement.GetInsertion())
			assert.Equal(t, "agent-1", placement.GetRelativeTabId())
			assert.Equal(t, "ws-1", placement.GetWorkspaceId())
			assert.Equal(t, "root-1", placement.GetTileId())

			assert.Equal(t, true, data["created"])
			target, ok := data["target"].(map[string]any)
			require.True(t, ok)
			assert.Equal(t, req.GetCreation().GetTabId(), target["tab_id"])
		})
	}
}

// `open --new` without a URL opens a blank page.
func TestBrowserOpen_NewWithoutAURLOpensABlankPage(t *testing.T) {
	w := &fakeBrowserWorker{}
	startBrowserIPC(t, &recordingHub{locateTab: testAgentTabRow()}, w)

	o := runControlText(t, "browser", "open", "--new")
	require.Equal(t, cli.ExitOK, o.Code, o.Stderr)
	calls := w.recorded(leapmuxv1connect.WorkerPrivateServiceRegisterTabPayloadProcedure)
	require.Len(t, calls, 1)
	req := decodeCall(t, calls[0], &leapmuxv1.RegisterTabPayloadRequest{}).(*leapmuxv1.RegisterTabPayloadRequest)
	assert.Empty(t, req.GetPayload().GetBrowser().GetUrl(), "the Worker opens a tab without a URL at about:blank")
	assert.True(t, strings.HasSuffix(strings.SplitN(o.Stdout, "\n", 2)[0], " about:blank]"), o.Stdout)
	assert.Contains(t, o.Stdout, "opened a new browser tab")
}

func TestBrowserOpen_RefusesConflictingArguments(t *testing.T) {
	for _, tc := range []struct {
		args    []string
		message string
	}{
		{nil, "give the URL to open"},
		{[]string{" "}, "give the URL to open"},
		{[]string{"--new", "--tab", "abcd1234", "http://x/"}, "--new opens a new browser tab, so it excludes --tab and --page"},
		{[]string{"--new", "--page", "p2", "http://x/"}, "--new opens a new browser tab, so it excludes --tab and --page"},
		{[]string{"--after", "agent-1", "--tab", "abcd1234", "http://x/"}, "--after opens a new browser tab, so it excludes --tab and --page"},
		{[]string{"--after", "agent-1", "--page", "p2", "http://x/"}, "--after opens a new browser tab, so it excludes --tab and --page"},
		{[]string{"--tile", "root-1", "--tab", "abcd1234", "http://x/"}, "--tile opens a new browser tab, so it excludes --tab and --page"},
		{[]string{"--tile", " ", "http://x/"}, "--tile is empty"},
		{[]string{"--page", " ", "http://x/"}, "--page is empty"},
		{[]string{"--approval-timeout", "0s", "http://x/"}, "--approval-timeout must be from 1ms to 10m0s"},
	} {
		t.Run(strings.Join(tc.args, " "), func(t *testing.T) {
			w := &fakeBrowserWorker{}
			startBrowserIPC(t, &recordingHub{}, w)
			f := runControl(t, append([]string{"browser", "open"}, tc.args...)...).requireFailure(t, cli.CodeUsage)
			assert.Contains(t, f.Message, tc.message)
			assert.Empty(t, w.methods())
		})
	}
}

// An explicit --tab that the Worker does not find fails with not_found; open
// opens a new tab only when the default tab is missing.
func TestBrowserOpen_DoesNotOpenATabWhenTheGivenTabIsMissing(t *testing.T) {
	browserRow := &leapmuxv1.WorkspaceTab{
		Tab:    &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_BROWSER, TabId: testBrowserTabID},
		TileId: "root-1", WorkerId: "worker-A", WorkspaceId: "ws-1",
	}
	w := &fakeBrowserWorker{answers: map[string]func([]byte) (proto.Message, error){
		leapmuxv1connect.WorkerBrowserServiceActOnBrowserProcedure: func([]byte) (proto.Message, error) {
			return nil, connect.NewError(connect.CodeNotFound, "no such browser tab")
		},
	}}
	startBrowserIPC(t, &recordingHub{locateTab: browserRow}, w)

	runControl(t, "browser", "open", "--tab", testBrowserTabID, "http://localhost:5173/").requireFailure(t, cli.CodeNotFound)
	assert.Empty(t, w.recorded(leapmuxv1connect.WorkerPrivateServiceRegisterTabPayloadProcedure))
}

// `list` prints the browser tabs that the Worker lists, as a table and as an
// envelope.
func TestBrowserList_PrintsTheWorkersBrowserTabs(t *testing.T) {
	w := &fakeBrowserWorker{}
	startBrowserIPC(t, &recordingHub{}, w)

	data := runControl(t, "browser", "list").Data(t)
	tabs, ok := data["tabs"].([]any)
	require.True(t, ok)
	require.Len(t, tabs, 1)
	row := tabs[0].(map[string]any)
	assert.Equal(t, testBrowserTabID, row["tab_id"])
	assert.Equal(t, "ready", row["status"])
	assert.Equal(t, "agent", row["controller"])
	assert.Equal(t, float64(1), row["page_count"])

	o := runControlText(t, "browser", "list")
	require.Equal(t, cli.ExitOK, o.Code, o.Stderr)
	assert.Contains(t, o.Stdout, "browser0")
	assert.Contains(t, o.Stdout, "http://localhost:5173/")

	quiet := runControlText(t, "browser", "list", "-q")
	assert.Equal(t, testBrowserTabID+"\n", quiet.Stdout)
}

// Inside a LeapMux tab, every leaf of the group refuses an explicit --hub
// before it does anything else: the flag would send the call with the user's
// stored credential, as the user.
func TestBrowserLeaves_RefuseHubInsideATab(t *testing.T) {
	clearRemoteEnv(t)
	t.Setenv(controlenv.SocketVariable, "unix:/nonexistent/leapmux-test.sock")
	t.Setenv(controlenv.TokenVariable, "test-token")

	var group *cobra.Command
	for _, c := range NewCommand().Commands() {
		if c.Name() == "browser" {
			group = c
		}
	}
	require.NotNil(t, group)
	commands := runnableBrowserCommands(group)
	require.GreaterOrEqual(t, len(commands), 40, "the sweep reaches every runnable command in the group")
	requireBrowserNetworkCommands(t, group, commands)

	for _, leaf := range commands {
		args := strings.Fields(leaf.CommandPath())[1:]
		for _, spec := range cli.ParseArgSpecs(leaf.Use) {
			if spec.Required {
				args = append(args, "x")
			}
		}
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			f := runControlIn(t, "click e5\n", append(args, "--hub", "https://hub.example.test", "--json")...).requireFailure(t, cli.CodeUsage)
			assert.Contains(t, f.Message, "do not take --hub inside a LeapMux tab")
		})
	}

	// Outside a tab, --hub is the way to a hub, so the leaf goes on to use it.
	t.Setenv(controlenv.SocketVariable, "")
	o := runControl(t, "browser", "list", "--hub", "https://hub.invalid")
	require.NotEqual(t, cli.ExitOK, o.Code)
	assert.NotContains(t, o.Failure(t).Message, "do not take --hub")
}

// A wait goes through the untimed lane of the tab socket, so a wait that
// outlasts the timed lane's http.Client.Timeout still succeeds. The test caps
// the timed lane at 100 ms. A plain call on that lane gives up while the
// Worker holds its answer, and the wait, which started first, is still
// waiting; it succeeds once the Worker answers.
func TestBrowserWait_UsesTheUntimedLaneOfTheTabSocket(t *testing.T) {
	release := make(chan struct{})
	held := func([]byte) (proto.Message, error) {
		<-release
		return &leapmuxv1.WaitForBrowserResponse{Target: testBrowserTarget(), Met: true}, nil
	}
	w := &fakeBrowserWorker{answers: map[string]func([]byte) (proto.Message, error){
		leapmuxv1connect.WorkerBrowserServiceWaitForBrowserProcedure: held,
	}}
	startBrowserIPC(t, &recordingHub{}, w)
	t.Cleanup(func() {
		select {
		case <-release:
		default:
			close(release)
		}
	})
	peer, err := control.NewClientFromEnv("")
	require.NoError(t, err)
	ipc, ok := peer.(*control.WorkerIPCClient)
	require.True(t, ok)
	capped := *ipc.HTTPClient
	capped.Timeout = 100 * time.Millisecond
	ipc.HTTPClient = &capped

	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	b := &browserCall{s: &session{c: ipc, ctx: ctx, cancel: cancel}, workerID: "worker-A", target: &leapmuxv1.BrowserTarget{}}
	waited := make(chan error, 1)
	go func() {
		_, err := b.wait(&leapmuxv1.WaitForBrowserRequest{TimeoutMs: 30000, Condition: &leapmuxv1.WaitForBrowserRequest_AgentControl{AgentControl: true}})
		waited <- err
	}()

	var resp leapmuxv1.WaitForBrowserResponse
	timedErr := callInnerRPC(ctx, ipc, "worker-A", leapmuxv1connect.WorkerBrowserServiceWaitForBrowserProcedure, &leapmuxv1.WaitForBrowserRequest{}, &resp)
	require.Error(t, timedErr, "the timed lane gives up at its 100 ms limit")
	select {
	case err := <-waited:
		t.Fatalf("the wait ended before the Worker answered: %v", err)
	default:
	}
	close(release)
	require.NoError(t, <-waited)
}

// cappedBrowserCall returns a browserCall on the tab socket of the agent tab
// whose timed lane gives up after 100 ms, and that tab socket client. A call
// on the timed lane then fails while the Worker holds its answer.
func cappedBrowserCall(t *testing.T) (*browserCall, *control.WorkerIPCClient) {
	t.Helper()
	peer, err := control.NewClientFromEnv("")
	require.NoError(t, err)
	ipc, ok := peer.(*control.WorkerIPCClient)
	require.True(t, ok)
	capped := *ipc.HTTPClient
	capped.Timeout = 100 * time.Millisecond
	ipc.HTTPClient = &capped
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	t.Cleanup(cancel)
	s := &session{inv: &cli.Invocation{Context: ctx}, c: ipc, ctx: ctx, cancel: cancel}
	return &browserCall{s: s, workerID: "worker-A", target: &leapmuxv1.BrowserTarget{}}, ipc
}

// The plan's check: every call that can wait for an approval goes through the
// untimed lane. On a client whose timed lane gives up after 100 ms, the Worker
// holds the answer of each call until a call on the timed lane has given up;
// each call still succeeds. A hand-off that waits makes two such calls.
func TestBrowserCalls_ThatCanWaitForAnApprovalUseTheUntimedLane(t *testing.T) {
	act := leapmuxv1connect.WorkerBrowserServiceActOnBrowserProcedure
	inspect := leapmuxv1connect.WorkerBrowserServiceInspectBrowserProcedure
	wait := leapmuxv1connect.WorkerBrowserServiceWaitForBrowserProcedure
	readDownload := leapmuxv1connect.WorkerBrowserServiceReadBrowserDownloadProcedure
	for _, tc := range []struct {
		name string
		// held lists the methods that the call makes, in order; the Worker
		// holds the answer of each one.
		held []string
		run  func(b *browserCall) error
	}{
		{"an action under the policy ASK", []string{act}, func(b *browserCall) error {
			_, err := b.act(&leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Click{Click: &leapmuxv1.BrowserPointerAction{Locator: locRef("e5")}}, ApprovalTimeoutMs: 60000})
			return err
		}},
		{"handoff --wait", []string{act, wait}, func(b *browserCall) error {
			_, err := b.handoff("Sign in, then hand the tab back", true, time.Minute)
			return err
		}},
		{"a read under the policy ASK", []string{inspect}, func(b *browserCall) error {
			_, err := b.inspect(&leapmuxv1.InspectBrowserRequest{Query: &leapmuxv1.InspectBrowserRequest_Snapshot{Snapshot: &leapmuxv1.BrowserSnapshotQuery{}}})
			return err
		}},
		{"a read of a download", []string{readDownload}, func(b *browserCall) error {
			_, err := b.readDownload(&leapmuxv1.ReadBrowserDownloadRequest{TabId: testBrowserTabID, DownloadId: "d1"})
			return err
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			arrived := make(chan string, len(tc.held))
			releases := map[string]chan struct{}{}
			w := &fakeBrowserWorker{}
			for _, method := range tc.held {
				release := make(chan struct{})
				releases[method] = release
				w.setAnswer(method, func(payload []byte) (proto.Message, error) {
					arrived <- method
					<-release
					return defaultBrowserAnswer(method, payload)
				})
			}
			// The probe on the timed lane: the Worker holds it until the test
			// ends, so it can only give up at the lane's limit.
			probeRelease := make(chan struct{})
			probe := leapmuxv1connect.WorkerBrowserServiceListBrowserDevServersProcedure
			w.setAnswer(probe, func(payload []byte) (proto.Message, error) {
				<-probeRelease
				return defaultBrowserAnswer(probe, payload)
			})
			startBrowserIPC(t, &recordingHub{}, w)
			t.Cleanup(func() {
				close(probeRelease)
				for _, release := range releases {
					select {
					case <-release:
					default:
						close(release)
					}
				}
			})
			b, ipc := cappedBrowserCall(t)

			done := make(chan error, 1)
			go func() { done <- tc.run(b) }()
			for _, method := range tc.held {
				select {
				case got := <-arrived:
					require.Equal(t, method, got)
				case err := <-done:
					t.Fatalf("the call ended before %s reached the Worker: %v", method, err)
				case <-b.s.ctx.Done():
					t.Fatalf("%s never reached the Worker", method)
				}
				var resp leapmuxv1.ListBrowserDevServersResponse
				err := callInnerRPC(b.s.ctx, ipc, "worker-A", probe, &leapmuxv1.ListBrowserDevServersRequest{}, &resp)
				require.Error(t, err, "the timed lane gives up at its 100 ms limit")
				select {
				case err := <-done:
					t.Fatalf("the call ended while the Worker held %s: %v", method, err)
				default:
				}
				close(releases[method])
			}
			require.NoError(t, <-done)
		})
	}
}

// testPickBlock returns a block as the Worker formats it for a pick of ref,
// with the page text extra inside the fence.
func testPickBlock(ref, extra string) string {
	return "```leapmux-browser-pick\n" +
		"tab: " + testBrowserTabID + " page: p1 url: http://localhost:5173/settings\n" +
		`element: button "Save" ref=` + ref + "\n" +
		"html: <button>Save" + extra + "</button>\n" +
		"```\n" +
		"Act on it with `leapmux browser … " + ref + " --tab " + testBrowserTabID + "`; see `leapmux guide browser`.\n"
}

// answerPicks makes a fake Worker answer the picks query with picks and
// truncated.
func answerPicks(picks []*leapmuxv1.BrowserPick, truncated bool) func([]byte) (proto.Message, error) {
	return func([]byte) (proto.Message, error) {
		return &leapmuxv1.InspectBrowserResponse{Target: testBrowserTarget(), Result: &leapmuxv1.InspectBrowserResponse_Picks{Picks: &leapmuxv1.BrowserPicksResult{
			Picks: picks, Truncated: truncated,
		}}}, nil
	}
}

// `selection` prints the header, then the block of each pick exactly as the
// Worker formats it, with an empty line between two picks. Escape sequences
// from the page never reach the terminal.
func TestBrowserPicks_PrintsTheBlockOfEachPick(t *testing.T) {
	w := &fakeBrowserWorker{answers: map[string]func([]byte) (proto.Message, error){
		leapmuxv1connect.WorkerBrowserServiceInspectBrowserProcedure: answerPicks([]*leapmuxv1.BrowserPick{
			{PickId: "k1", Ref: "e12", Block: testPickBlock("e12", "\x1b[31m")},
			{PickId: "k2", Ref: "e7", Block: testPickBlock("e7", "")},
		}, false),
	}}
	startBrowserIPC(t, &recordingHub{}, w)

	o := runControlText(t, "browser", "picks")
	require.Equal(t, cli.ExitOK, o.Code, o.Stderr)
	assert.Equal(t, "[tab browser0 page p1 http://localhost:5173/]\n"+
		testPickBlock("e12", "")+
		"\n"+
		testPickBlock("e7", ""), o.Stdout)

	quiet := runControlText(t, "browser", "picks", "-q")
	require.Equal(t, cli.ExitOK, quiet.Code, quiet.Stderr)
	assert.Equal(t, "e12\ne7\n", quiet.Stdout, "the quiet form prints the ref of each pick")
}

// The envelope holds each pick's fields beside its block, and no image.
func TestBrowserPicks_PrintsTheFieldsOfEachPickInJSON(t *testing.T) {
	w := &fakeBrowserWorker{answers: map[string]func([]byte) (proto.Message, error){
		leapmuxv1connect.WorkerBrowserServiceInspectBrowserProcedure: answerPicks([]*leapmuxv1.BrowserPick{{
			PickId: "k1", PageId: "p1", Url: "http://localhost:5173/settings", Ref: "e12", Role: "button", Name: "Save",
			Locator: `getByTestId("save")`, ElementPath: "main > form.settings", OuterHtml: "<button>Save</button>",
			Styles: []*leapmuxv1.BrowserStyle{{Property: "display", Value: "flex"}},
			Box:    &leapmuxv1.BrowserRect{X: 10, Y: 20, Width: 80, Height: 32},
			Source: &leapmuxv1.BrowserSourceLocation{Framework: "react", Component: "SaveBar", File: "src/SaveBar.tsx", Line: 42, Column: 7, Approximate: true},
			RecentErrors: []*leapmuxv1.BrowserConsoleEntry{{
				Seq: 3, Level: leapmuxv1.BrowserConsoleLevel_BROWSER_CONSOLE_LEVEL_ERROR, Text: "boom", TimeUnixMs: 1700000000000,
			}},
			CropPng:    testPNG,
			TimeUnixMs: 1700000000500,
			Block:      testPickBlock("e12", ""),
		}}, true),
	}}
	startBrowserIPC(t, &recordingHub{}, w)

	data := runControl(t, "browser", "picks").Data(t)
	assert.Equal(t, true, data["truncated"])
	picks, ok := data["picks"].([]any)
	require.True(t, ok)
	require.Len(t, picks, 1)
	assert.Equal(t, map[string]any{
		"pick_id":      "k1",
		"page_id":      "p1",
		"url":          "http://localhost:5173/settings",
		"ref":          "e12",
		"role":         "button",
		"name":         "Save",
		"locator":      `getByTestId("save")`,
		"element_path": "main > form.settings",
		"outer_html":   "<button>Save</button>",
		"styles":       []any{map[string]any{"property": "display", "value": "flex"}},
		"box":          map[string]any{"x": float64(10), "y": float64(20), "width": float64(80), "height": float64(32)},
		"source": map[string]any{
			"framework": "react", "component": "SaveBar", "file": "src/SaveBar.tsx", "line": float64(42), "column": float64(7), "approximate": true,
		},
		"recent_errors": []any{map[string]any{"seq": float64(3), "level": "error", "text": "boom", "time_unix_ms": float64(1700000000000)}},
		"time_unix_ms":  float64(1700000000500),
		"block":         testPickBlock("e12", ""),
	}, picks[0], "without --save-crops, the envelope holds no crop path, and never the image")
}

// With --save-crops, each image goes to a new file under .leapmux/tmp/browser/
// of the git repository, readable by its owner only, and the text form prints
// its path after the pick's block. A pick without an image writes no file, and
// two picks of one element keep both images.
func TestBrowserPicks_SavesEachCropUnderTheRepositoryTmpDirectory(t *testing.T) {
	repo := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(repo, ".git", "info"), 0o755))
	t.Chdir(repo)
	first, second := []byte("\x89PNG\r\n\x1a\nfirst"), []byte("\x89PNG\r\n\x1a\nsecond")
	w := &fakeBrowserWorker{answers: map[string]func([]byte) (proto.Message, error){
		leapmuxv1connect.WorkerBrowserServiceInspectBrowserProcedure: answerPicks([]*leapmuxv1.BrowserPick{
			{PickId: "k1", Ref: "e12", CropPng: first, Block: testPickBlock("e12", "")},
			{PickId: "k2", Ref: "e7", Block: testPickBlock("e7", "")},
			{PickId: "k3", Ref: "e12", CropPng: second, Block: testPickBlock("e12", "")},
		}, false),
	}}
	startBrowserIPC(t, &recordingHub{}, w)

	data := runControl(t, "browser", "picks", "--save-crops").Data(t)
	picks, ok := data["picks"].([]any)
	require.True(t, ok)
	require.Len(t, picks, 3)
	assert.NotContains(t, picks[1].(map[string]any), "crop_path", "a pick without an image writes no file")

	wantDir, err := filepath.EvalSymlinks(filepath.Join(repo, ".leapmux", "tmp", "browser"))
	require.NoError(t, err)
	var paths []string
	for _, saved := range []struct {
		index int
		want  []byte
	}{{0, first}, {2, second}} {
		path, ok := picks[saved.index].(map[string]any)["crop_path"].(string)
		require.True(t, ok, "pick %d", saved.index)
		paths = append(paths, path)
		dir, err := filepath.EvalSymlinks(filepath.Dir(path))
		require.NoError(t, err)
		assert.Equal(t, wantDir, dir)
		assert.True(t, strings.HasPrefix(filepath.Base(path), "browser0-"), path)
		assert.Contains(t, filepath.Base(path), "-pick-e12", path)
		assert.Equal(t, ".png", filepath.Ext(path))
		content, err := os.ReadFile(path)
		require.NoError(t, err)
		assert.Equal(t, saved.want, content)
		if filepath.Separator == '/' {
			info, err := os.Stat(path)
			require.NoError(t, err)
			assert.Equal(t, os.FileMode(0o600), info.Mode().Perm(), "a page can show private data, so only the owner reads the image")
		}
	}
	assert.NotEqual(t, paths[0], paths[1], "a second pick of one element never replaces the first image")
	exclude, err := os.ReadFile(filepath.Join(repo, ".git", "info", "exclude"))
	require.NoError(t, err)
	assert.Contains(t, string(exclude), ".leapmux/tmp/")

	o := runControlText(t, "browser", "picks", "--save-crops")
	require.Equal(t, cli.ExitOK, o.Code, o.Stderr)
	blocks := strings.Split(strings.TrimRight(o.Stdout, "\n"), "\n\n")
	require.Len(t, blocks, 3, o.Stdout)
	for i, block := range blocks {
		lines := strings.Split(block, "\n")
		last := lines[len(lines)-1]
		if i == 1 {
			assert.True(t, strings.HasPrefix(last, "Act on it with"), "a pick without an image prints no file: %q", last)
			continue
		}
		require.True(t, strings.HasPrefix(last, "crop: "), "the path of the image follows the block: %q", last)
		assert.Equal(t, ".png", filepath.Ext(last))
	}
}

// A crop that cannot be saved fails the command, and the hint says how to
// print the picks again: the Worker already counts them as read.
func TestBrowserPicks_FailsWhenACropCannotBeSaved(t *testing.T) {
	repo := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(repo, ".git", "info"), 0o755))
	// A file where the .leapmux directory belongs makes the output directory
	// impossible to create.
	require.NoError(t, os.WriteFile(filepath.Join(repo, ".leapmux"), nil, 0o600))
	t.Chdir(repo)
	w := &fakeBrowserWorker{answers: map[string]func([]byte) (proto.Message, error){
		leapmuxv1connect.WorkerBrowserServiceInspectBrowserProcedure: answerPicks([]*leapmuxv1.BrowserPick{
			{PickId: "k1", Ref: "e12", CropPng: testPNG, Block: testPickBlock("e12", "")},
		}, false),
	}}
	startBrowserIPC(t, &recordingHub{}, w)

	f := runControl(t, "browser", "picks", "--save-crops").requireFailure(t, cli.CodeInternal)
	assert.Contains(t, f.Hints, "the browser tab keeps its picks; run the command again with --all to print them")
}

// An empty or a truncated result says what to run next, and that differs
// with --all: the picks already read come back only with --all.
func TestBrowserPicks_SaysWhatToRunNext(t *testing.T) {
	onePick := []*leapmuxv1.BrowserPick{{Ref: "e1", Block: testPickBlock("e1", "")}}
	for _, tc := range []struct {
		name      string
		args      []string
		picks     []*leapmuxv1.BrowserPick
		truncated bool
		want      string
	}{
		{"no new picks", nil, nil, false, "no new picks; --all prints the picks already read too"},
		{"no picks at all", []string{"--all"}, nil, false, "no picks in this browser tab"},
		{"more new picks", nil, onePick, true, "more picks remain; run the command again to read them"},
		{"more picks with --all", []string{"--all"}, onePick, true, "more picks remain; raise --limit to print more"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := &fakeBrowserWorker{answers: map[string]func([]byte) (proto.Message, error){
				leapmuxv1connect.WorkerBrowserServiceInspectBrowserProcedure: answerPicks(tc.picks, tc.truncated),
			}}
			startBrowserIPC(t, &recordingHub{}, w)
			o := runControlText(t, append([]string{"browser", "picks"}, tc.args...)...)
			require.Equal(t, cli.ExitOK, o.Code, o.Stderr)
			lines := strings.Split(strings.TrimRight(o.Stdout, "\n"), "\n")
			assert.Equal(t, "[tab browser0 page p1 http://localhost:5173/]", lines[0])
			assert.Equal(t, tc.want, lines[len(lines)-1])

			data := runControl(t, append([]string{"browser", "picks"}, tc.args...)...).Data(t)
			picks, ok := data["picks"].([]any)
			require.True(t, ok, "the envelope holds a list of picks, never null")
			assert.Len(t, picks, len(tc.picks))
		})
	}
}

// A negative --limit is a usage error, and the command sends nothing.
func TestBrowserPicks_RefusesANegativeLimit(t *testing.T) {
	w := &fakeBrowserWorker{}
	startBrowserIPC(t, &recordingHub{}, w)
	runControl(t, "browser", "picks", "--limit", "-1").requireFailure(t, cli.CodeUsage)
	assert.Empty(t, w.methods())
}

// `devservers` lists the Worker's servers with their owners: as a table, as
// an envelope, and as URLs under -q.
func TestBrowserDevServers_ListsTheWorkersServersWithTheirOwners(t *testing.T) {
	agentID, terminalID := fullTestID("agent"), fullTestID("terminal")
	w := &fakeBrowserWorker{answers: map[string]func([]byte) (proto.Message, error){
		leapmuxv1connect.WorkerBrowserServiceListBrowserDevServersProcedure: func([]byte) (proto.Message, error) {
			return &leapmuxv1.ListBrowserDevServersResponse{Servers: []*leapmuxv1.BrowserDevServer{
				{Port: 5173, Address: "127.0.0.1", Url: "http://localhost:5173", AgentId: agentID, ProcessName: "node"},
				{Port: 8080, Address: "::", Url: "http://localhost:8080", TerminalId: terminalID, ProcessName: "python3"},
				{Port: 9000, Address: "0.0.0.0", Url: "http://localhost:9000"},
			}}, nil
		},
	}}
	startBrowserIPC(t, &recordingHub{}, w)

	data := runControl(t, "browser", "devservers").Data(t)
	servers, ok := data["servers"].([]any)
	require.True(t, ok)
	require.Len(t, servers, 3)
	assert.Equal(t, map[string]any{
		"port": float64(5173), "address": "127.0.0.1", "url": "http://localhost:5173", "agent_id": agentID, "process_name": "node",
	}, servers[0])
	assert.Equal(t, map[string]any{
		"port": float64(8080), "address": "::", "url": "http://localhost:8080", "terminal_id": terminalID, "process_name": "python3",
	}, servers[1])
	assert.Equal(t, map[string]any{"port": float64(9000), "address": "0.0.0.0", "url": "http://localhost:9000"}, servers[2],
		"a server that no tab runs has no owner")

	o := runControlText(t, "browser", "devservers")
	require.Equal(t, cli.ExitOK, o.Code, o.Stderr)
	lines := strings.Split(strings.TrimRight(o.Stdout, "\n"), "\n")
	require.Len(t, lines, 4, o.Stdout)
	assert.Equal(t, []string{"PORT", "URL", "AGENT", "TERMINAL", "PROCESS", "ADDRESS"}, strings.Fields(lines[0]))
	assert.Equal(t, []string{"5173", "http://localhost:5173", cli.ShortID(agentID), "-", "node", "127.0.0.1"}, strings.Fields(lines[1]))
	assert.Equal(t, []string{"8080", "http://localhost:8080", "-", cli.ShortID(terminalID), "python3", "::"}, strings.Fields(lines[2]))
	assert.Equal(t, []string{"9000", "http://localhost:9000", "-", "-", "-", "0.0.0.0"}, strings.Fields(lines[3]))

	quiet := runControlText(t, "browser", "devservers", "-q")
	require.Equal(t, cli.ExitOK, quiet.Code, quiet.Stderr)
	assert.Equal(t, "http://localhost:5173\nhttp://localhost:8080\nhttp://localhost:9000\n", quiet.Stdout)
}

// With no server, the envelope holds an empty list, never null, and the quiet
// form prints nothing.
func TestBrowserDevServers_PrintsAnEmptyList(t *testing.T) {
	w := &fakeBrowserWorker{answers: map[string]func([]byte) (proto.Message, error){
		leapmuxv1connect.WorkerBrowserServiceListBrowserDevServersProcedure: func([]byte) (proto.Message, error) {
			return &leapmuxv1.ListBrowserDevServersResponse{}, nil
		},
	}}
	startBrowserIPC(t, &recordingHub{}, w)
	data := runControl(t, "browser", "devservers").Data(t)
	assert.Equal(t, []any{}, data["servers"])
	quiet := runControlText(t, "browser", "devservers", "-q")
	require.Equal(t, cli.ExitOK, quiet.Code, quiet.Stderr)
	assert.Empty(t, quiet.Stdout)
}

// The two leaves of Phase 2 map the Worker's status to the exit codes of the
// group: a missing default tab exits with 4, a refusal with 5, and a grant
// without the scope with 3.
func TestBrowserPicksAndDevServers_MapTheWorkersStatusToTheirExitCodes(t *testing.T) {
	for _, tc := range []struct {
		leaf   string
		method string
		code   connect.Code
		want   cli.Code
	}{
		{"picks", leapmuxv1connect.WorkerBrowserServiceInspectBrowserProcedure, connect.CodeNotFound, cli.CodeNotFound},
		{"picks", leapmuxv1connect.WorkerBrowserServiceInspectBrowserProcedure, connect.CodeFailedPrecondition, cli.CodeBrowserRefused},
		{"devservers", leapmuxv1connect.WorkerBrowserServiceListBrowserDevServersProcedure, connect.CodePermissionDenied, cli.CodePermissionDenied},
		{"devservers", leapmuxv1connect.WorkerBrowserServiceListBrowserDevServersProcedure, connect.CodeFailedPrecondition, cli.CodeBrowserRefused},
	} {
		t.Run(tc.leaf+" "+tc.code.String(), func(t *testing.T) {
			const message = "the Worker refused the call"
			w := &fakeBrowserWorker{answers: map[string]func([]byte) (proto.Message, error){
				tc.method: func([]byte) (proto.Message, error) { return nil, connect.NewError(tc.code, message) },
			}}
			startBrowserIPC(t, &recordingHub{}, w)
			f := runControl(t, "browser", tc.leaf).requireFailure(t, tc.want)
			assert.Equal(t, message, f.Message)
		})
	}
}

// `cdp` prints the endpoint's URL: in the envelope with its tab and expiry,
// alone on a line of the text form, and alone with -q.
func TestBrowserCDP_PrintsTheEndpointURL(t *testing.T) {
	w := &fakeBrowserWorker{}
	startBrowserIPC(t, &recordingHub{}, w)

	data := runControl(t, "browser", "cdp").Data(t)
	assert.Equal(t, testCDPURL, data["ws_url"])
	assert.Equal(t, float64(testCDPExpiry), data["expires_unix_ms"])
	target, ok := data["target"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, testBrowserTabID, target["tab_id"])

	o := runControlText(t, "browser", "cdp")
	require.Equal(t, cli.ExitOK, o.Code, o.Stderr)
	lines := strings.Split(strings.TrimRight(o.Stdout, "\n"), "\n")
	require.Len(t, lines, 3, o.Stdout)
	assert.Equal(t, "[tab "+cli.ShortID(testBrowserTabID)+" page p1 http://localhost:5173/]", lines[0])
	assert.Equal(t, testCDPURL, lines[1], "the URL stands alone, so a script can take the line")
	assert.Equal(t, "The URL admits a new client until 2026-12-04T11:00:00Z. The endpoint closes when the user takes control.", lines[2])

	quiet := runControlText(t, "browser", "cdp", "-q")
	require.Equal(t, cli.ExitOK, quiet.Code, quiet.Stderr)
	assert.Equal(t, testCDPURL+"\n", quiet.Stdout)
}

// --tab addresses a browser tab by any target form, and the request states
// its full id.
func TestBrowserCDP_TabFlagResolvesTheBrowserTab(t *testing.T) {
	browserRow := &leapmuxv1.WorkspaceTab{
		Tab:    &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_BROWSER, TabId: testBrowserTabID},
		TileId: "root-1", WorkerId: "worker-A", WorkspaceId: "ws-1",
	}
	w := &fakeBrowserWorker{}
	startBrowserIPC(t, &recordingHub{locateTab: browserRow, tabs: []*leapmuxv1.WorkspaceTab{browserRow}}, w)
	runControl(t, "browser", "cdp", "--tab", cli.ShortID(testBrowserTabID)).Data(t)
	calls := w.recorded(leapmuxv1connect.WorkerBrowserServiceOpenBrowserCdpEndpointProcedure)
	require.Len(t, calls, 1)
	requireProtoEqual(t, &leapmuxv1.OpenBrowserCdpEndpointRequest{TabId: testBrowserTabID, ApprovalTimeoutMs: 60000}, decodeCall(t, calls[0], &leapmuxv1.OpenBrowserCdpEndpointRequest{}))
}

// A tab whose user has not allowed raw CDP, or that the user controls, is a
// refusal that exits with 5; a missing default tab exits with 4.
func TestBrowserCDP_MapsTheWorkersStatusToItsExitCodes(t *testing.T) {
	for _, tc := range []struct {
		code connect.Code
		want cli.Code
	}{
		{connect.CodeFailedPrecondition, cli.CodeBrowserRefused},
		{connect.CodeNotFound, cli.CodeNotFound},
		{connect.CodePermissionDenied, cli.CodePermissionDenied},
	} {
		t.Run(tc.code.String(), func(t *testing.T) {
			const message = "the user has not allowed raw CDP for this browser tab"
			w := &fakeBrowserWorker{answers: map[string]func([]byte) (proto.Message, error){
				leapmuxv1connect.WorkerBrowserServiceOpenBrowserCdpEndpointProcedure: func([]byte) (proto.Message, error) {
					return nil, connect.NewError(tc.code, message)
				},
			}}
			startBrowserIPC(t, &recordingHub{}, w)
			f := runControl(t, "browser", "cdp").requireFailure(t, tc.want)
			assert.Equal(t, message, f.Message)
		})
	}
}

// browserWorkerError converts only a Worker's in-band FailedPrecondition, and
// keeps that error as its cause. Every other error returns as it is: a
// FailedPrecondition of a stage that the Worker did not answer, any other
// in-band code, and an error of no inner call.
func TestBrowserWorkerError(t *testing.T) {
	assert.NoError(t, browserWorkerError(nil))

	refusal := &codedRPCError{Code: stageRPCError, Cause: connect.NewError(connect.CodeFailedPrecondition, "the user controls this browser tab")}
	got := cli.FromError(browserWorkerError(refusal))
	assert.Equal(t, cli.CodeBrowserRefused, got.Code)
	assert.Equal(t, "the user controls this browser tab", got.Message)
	assert.ErrorIs(t, got, refusal, "the refusal stays the cause")

	wrapped := fmt.Errorf("act on the browser: %w", refusal)
	assert.Equal(t, cli.CodeBrowserRefused, cli.FromError(browserWorkerError(wrapped)).Code, "a wrapped refusal converts too")

	for _, blank := range []string{"", "  \t"} {
		silent := &codedRPCError{Code: stageRPCError, Cause: connect.NewError(connect.CodeFailedPrecondition, blank)}
		got := cli.FromError(browserWorkerError(silent))
		assert.Equal(t, cli.CodeBrowserRefused, got.Code)
		assert.Equal(t, "the Worker refused the browser command", got.Message, "a refusal without words states one %q", blank)
	}

	for name, err := range map[string]error{
		"a plain error":                     errors.New("boom"),
		"a bare Connect refusal":            connect.NewError(connect.CodeFailedPrecondition, "not from an inner call"),
		"a refusal of the channel's open":   &codedRPCError{Code: stageChannelOpenFailed, Cause: connect.NewError(connect.CodeFailedPrecondition, "hub refused")},
		"a call that failed out of band":    &codedRPCError{Code: stageRPCFailed, Cause: connect.NewError(connect.CodeFailedPrecondition, "relay")},
		"another in-band code":              &codedRPCError{Code: stageRPCError, Cause: connect.NewError(connect.CodeNotFound, "no tab")},
		"an in-band error with no cause":    &codedRPCError{Code: stageRPCError},
		"a CLI error with the refusal code": cli.Newf(cli.CodeConflict, "already converted"),
	} {
		assert.Same(t, err, browserWorkerError(err), name)
	}
}

// A call without an approval timeout states the default of 60 s, never 0,
// which would select the Worker's default only by accident.
func TestBrowserCallApprovalTimeoutMs(t *testing.T) {
	assert.Equal(t, int32(60000), (&browserCall{}).approvalTimeoutMs())
	assert.Equal(t, int32(1), (&browserCall{approvalTimeout: time.Millisecond}).approvalTimeoutMs())
	assert.Equal(t, int32(600000), (&browserCall{approvalTimeout: browserMaxApprovalTimeout}).approvalTimeoutMs())
}

// A refusal of a browser tab on another Worker reaches the caller through the
// relay with its code, so it exits with 5 as a local refusal does. A Worker
// that the relay cannot reach is unavailable, not a refusal.
func TestBrowserLeaves_MapARefusalOfAnotherWorkerToTheirExitCodes(t *testing.T) {
	for _, tc := range []struct {
		code connect.Code
		want cli.Code
	}{
		{connect.CodeFailedPrecondition, cli.CodeBrowserRefused},
		{connect.CodeNotFound, cli.CodeNotFound},
		{connect.CodePermissionDenied, cli.CodePermissionDenied},
	} {
		t.Run(tc.code.String(), func(t *testing.T) {
			const message = "the user controls this browser tab"
			remote := &fakeBrowserWorker{answers: map[string]func([]byte) (proto.Message, error){
				leapmuxv1connect.WorkerBrowserServiceActOnBrowserProcedure: func([]byte) (proto.Message, error) {
					return nil, connect.NewError(tc.code, message)
				},
			}}
			local := &fakeBrowserWorker{}
			startBrowserIPCWithSibling(t, &recordingHub{}, local, remote)
			f := runControl(t, "browser", "click", "e5", "--worker", "worker-B").requireFailure(t, tc.want)
			assert.Equal(t, message, f.Message)
			assert.Empty(t, local.methods())
		})
	}

	t.Run("an unreachable Worker", func(t *testing.T) {
		local := &fakeBrowserWorker{}
		startBrowserIPCWithSibling(t, &recordingHub{workers: workerRows("worker-A", "worker-B", "worker-C")}, local, &fakeBrowserWorker{})
		o := runControl(t, "browser", "click", "e5", "--worker", "worker-C")
		f := o.Failure(t)
		assert.NotEqual(t, cli.CodeBrowserRefused, f.Code, "a Worker that cannot be reached refused nothing: %s", f.Message)
		assert.Equal(t, cli.ExitUnavailable, o.Code, "message: %s", f.Message)
		assert.Empty(t, local.methods())
	})
}

// `page list --tab` sends one targeted request to the Worker of the tab.
func TestBrowserPageList_TabFlagReadsThatTab(t *testing.T) {
	browserRow := &leapmuxv1.WorkspaceTab{
		Tab:    &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_BROWSER, TabId: testBrowserTabID},
		TileId: "root-1", WorkerId: "worker-A", WorkspaceId: "ws-1",
	}
	answer := func([]byte) (proto.Message, error) {
		return &leapmuxv1.ListBrowserTabsResponse{Tabs: []*leapmuxv1.BrowserTabSummary{
			{
				TabId: testBrowserTabID, Status: leapmuxv1.BrowserSessionStatus_BROWSER_SESSION_STATUS_READY, ActivePageId: "p2",
				Pages: []*leapmuxv1.BrowserPage{{PageId: "p1", Url: "http://localhost:5173/a"}, {PageId: "p2", Url: "http://localhost:5173/b"}},
			},
		}}, nil
	}
	w := &fakeBrowserWorker{answers: map[string]func([]byte) (proto.Message, error){
		leapmuxv1connect.WorkerBrowserServiceListBrowserTabsProcedure: answer,
	}}
	startBrowserIPC(t, &recordingHub{locateTab: browserRow, tabs: []*leapmuxv1.WorkspaceTab{browserRow}}, w)

	data := runControl(t, "browser", "page", "list", "--tab", testBrowserTabID, "--approval-timeout", "90s").Data(t)
	calls := w.recorded(leapmuxv1connect.WorkerBrowserServiceListBrowserTabsProcedure)
	require.Len(t, calls, 1)
	req := decodeCall(t, calls[0], &leapmuxv1.ListBrowserTabsRequest{}).(*leapmuxv1.ListBrowserTabsRequest)
	require.NotNil(t, req.TabId)
	assert.Equal(t, testBrowserTabID, req.GetTabId())
	assert.EqualValues(t, 90000, req.GetApprovalTimeoutMs())
	target, ok := data["target"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, testBrowserTabID, target["tab_id"])
	assert.Equal(t, "p2", target["page_id"])
	assert.Equal(t, "http://localhost:5173/b", target["url"], "the header shows the URL of the active page")
	quiet := runControlText(t, "browser", "page", "list", "--tab", testBrowserTabID, "-q")
	require.Equal(t, cli.ExitOK, quiet.Code, quiet.Stderr)
	assert.Equal(t, "p1\np2\n", quiet.Stdout)

	w.setAnswer(leapmuxv1connect.WorkerBrowserServiceListBrowserTabsProcedure, func([]byte) (proto.Message, error) {
		return nil, connect.NewError(connect.CodeNotFound, "no browser tab "+testBrowserTabID)
	})
	f := runControl(t, "browser", "page", "list", "--tab", testBrowserTabID).requireFailure(t, cli.CodeNotFound)
	assert.Equal(t, "no browser tab "+testBrowserTabID, f.Message)
}

// A browser tab whose page has not started has no page; the text form says
// what state the tab is in instead of printing nothing.
func TestBrowserPageList_SaysWhenTheTabHasNoPage(t *testing.T) {
	w := &fakeBrowserWorker{answers: map[string]func([]byte) (proto.Message, error){
		leapmuxv1connect.WorkerBrowserServiceListBrowserTabsProcedure: func([]byte) (proto.Message, error) {
			return &leapmuxv1.ListBrowserTabsResponse{Tabs: []*leapmuxv1.BrowserTabSummary{{
				TabId: testBrowserTabID, Status: leapmuxv1.BrowserSessionStatus_BROWSER_SESSION_STATUS_STARTING, Url: "http://localhost:5173/",
			}}}, nil
		},
	}}
	startBrowserIPC(t, &recordingHub{}, w)

	o := runControlText(t, "browser", "page", "list")
	require.Equal(t, cli.ExitOK, o.Code, o.Stderr)
	assert.Equal(t, "[tab browser0 http://localhost:5173/]\nno pages: the browser tab is starting\n", o.Stdout)
	data := runControl(t, "browser", "page", "list").Data(t)
	assert.Equal(t, []any{}, data["pages"], "the envelope holds an empty list, never null")
}

// With no browser tab on the Worker, `list` prints an empty list, never null,
// and the quiet form prints nothing.
func TestBrowserList_PrintsAnEmptyList(t *testing.T) {
	w := &fakeBrowserWorker{answers: map[string]func([]byte) (proto.Message, error){
		leapmuxv1connect.WorkerBrowserServiceListBrowserTabsProcedure: func([]byte) (proto.Message, error) {
			return &leapmuxv1.ListBrowserTabsResponse{}, nil
		},
	}}
	startBrowserIPC(t, &recordingHub{}, w)
	assert.Equal(t, []any{}, runControl(t, "browser", "list").Data(t)["tabs"])
	quiet := runControlText(t, "browser", "list", "-q")
	require.Equal(t, cli.ExitOK, quiet.Code, quiet.Stderr)
	assert.Empty(t, quiet.Stdout)
}

// `browser close --worktree` reaches the Worker's close as `tab close` sends
// it, and a value outside keep, push, and discard fails before any call.
func TestBrowserClose_PassesTheWorktreeChoiceToTheClose(t *testing.T) {
	env := startBrowserCloseEnv(t, nil)
	runControl(t, "browser", "close", "--tab", testBrowserTabID, "--worktree", "keep").Data(t)
	closes := env.worker.recorded(leapmuxv1connect.WorkerTabServiceCloseTabProcedure)
	require.Len(t, closes, 1)
	got := decodeCall(t, closes[0], &leapmuxv1.CloseTabRequest{}).(*leapmuxv1.CloseTabRequest)
	assert.Equal(t, leapmuxv1.WorktreeAction_WORKTREE_ACTION_KEEP, got.GetWorktreeAction())

	refused := startBrowserCloseEnv(t, nil)
	f := runControl(t, "browser", "close", "--tab", testBrowserTabID, "--worktree", "trash").requireFailure(t, cli.CodeUsage)
	assert.Equal(t, `--worktree must be one of "keep", "push", "discard"; got "trash"`, f.Message)
	assert.Empty(t, refused.worker.methods())
	assert.Empty(t, refused.closeSteps())
}
