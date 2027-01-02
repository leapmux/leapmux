package controlipc_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"

	"github.com/leapmux/leapmux/channelwire"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/hubrpc"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/channel"
	"github.com/leapmux/leapmux/internal/worker/controlipc"
	"github.com/leapmux/leapmux/internal/worker/controlipc/controlipctest"
)

// fakeLocalDispatcher records the last call. respPayload is what the
// dispatcher writes back on a unary call; emitStream frames are pushed
// to the ResponseWriter on streaming calls before the dispatcher
// returns. Streaming tests cancel the context when this fake emits no
// completion response or frame.
type fakeLocalDispatcher struct {
	mu          sync.Mutex
	gotMethod   string
	gotPayload  []byte
	gotUserID   userid.UserID
	gotCaller   channel.Caller
	respPayload []byte
	emitStream  [][]byte
}

func (f *fakeLocalDispatcher) DispatchWith(_ context.Context, caller channel.Caller, req *leapmuxv1.InnerRpcRequest, w channel.ResponseWriter) {
	f.mu.Lock()
	f.gotCaller = caller
	f.gotUserID = caller.UserID
	f.gotMethod = req.GetMethod()
	f.gotPayload = req.GetPayload()
	stream := f.emitStream
	final := f.respPayload
	f.mu.Unlock()

	for _, frame := range stream {
		_ = w.SendStream(context.Background(), &leapmuxv1.InnerStreamMessage{Payload: frame})
	}
	if final != nil {
		_ = w.SendResponse(channelwire.NewPayloadResponse(final))
	}
}

// fakeCrossWorker records cross-worker calls so the test can verify
// the router routes correctly.
type fakeCrossWorker struct {
	mu          sync.Mutex
	callTarget  string
	callMethod  string
	callPayload []byte
	callSource  *leapmuxv1.CallSource
	calls       int
	resp        []byte
	respErr     error
	// bindCtrl, when set, is handed to the router's bindCtrl callback so
	// UpdateStream tests can assert delivery on the cross-worker path.
	bindCtrl channel.StreamController
	// hold blocks StreamInner until closed, so UpdateStream can land while
	// the canceller entry is still live.
	hold <-chan struct{}
}

func (f *fakeCrossWorker) CallInner(_ context.Context, target string, _ userid.UserID, req *leapmuxv1.InnerRpcRequest) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.record(target, req)
	return f.resp, f.respErr
}

// record keeps the request of one call. The caller holds mu.
func (f *fakeCrossWorker) record(target string, req *leapmuxv1.InnerRpcRequest) {
	f.callTarget, f.callMethod, f.callPayload, f.callSource = target, req.GetMethod(), req.GetPayload(), req.GetSource()
	f.calls++
}

func (f *fakeCrossWorker) StreamInner(ctx context.Context, target string, _ userid.UserID, req *leapmuxv1.InnerRpcRequest, onMsg func(*leapmuxv1.InnerStreamMessage) error, bindCtrl func(channel.StreamController)) error {
	f.mu.Lock()
	f.record(target, req)
	hold := f.hold
	ctrl := f.bindCtrl
	resp := f.resp
	respErr := f.respErr
	f.mu.Unlock()
	if respErr != nil {
		return respErr
	}
	if bindCtrl != nil {
		if ctrl != nil {
			bindCtrl(ctrl)
		} else {
			bindCtrl(&recordingStreamController{})
		}
	}
	if hold != nil {
		select {
		case <-hold:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return onMsg(&leapmuxv1.InnerStreamMessage{Payload: resp, End: true})
}

// fakeStreams records the release calls so the test asserts the
// synthetic-stream-id lifecycle. Every id the router mints must be released,
// or the watcher registrations keyed by it leak for the worker's lifetime.
type fakeStreams struct {
	mu       sync.Mutex
	released []string
}

func (f *fakeStreams) ReleaseLocalStream(streamID string) {
	f.mu.Lock()
	f.released = append(f.released, streamID)
	f.mu.Unlock()
}

func TestRouter_CallInner_LocalDispatch(t *testing.T) {
	dispatcher := &fakeLocalDispatcher{respPayload: []byte("hello")}
	streams := &fakeStreams{}
	r := &controlipc.Router{
		WorkerID:        "worker-A",
		UserID:          userid.MustNew("user-1"),
		LocalDispatcher: dispatcher,
		Streams:         streams,
	}
	resp, err := r.CallInner(context.Background(),
		controlipc.TokenInfo{UserID: userid.MustNew("user-1"), WorkerID: "worker-A"},
		"worker."+leapmuxv1connect.WorkerAgentServiceOpenAgentProcedure, []byte("payload"),
		"worker-A")
	require.NoError(t, err)
	require.Nil(t, resp.GetError(), "unexpected error: %s", resp.GetError().GetMessage())
	assert.Equal(t, []byte("hello"), resp.GetPayload())

	// The dispatcher saw the procedure (namespace stripped) and the
	// request user id propagated from the router.
	assert.Equal(t, leapmuxv1connect.WorkerAgentServiceOpenAgentProcedure, dispatcher.gotMethod)
	assert.Equal(t, []byte("payload"), dispatcher.gotPayload)
	assert.Equal(t, "user-1", dispatcher.gotUserID.String())

	// The dispatch minted a synthetic localipc:* stream id and released it
	// when it finished. The release is the load-bearing half: a local-IPC id
	// never reaches the channel manager's close callback, so nothing else would
	// ever sweep the watcher registrations keyed by it.
	require.Len(t, streams.released, 1)
	assert.True(t, strings.HasPrefix(streams.released[0], "localipc:"))
}

// TestRouter_LocalStreamID_IncludesTokenIdentity asserts the synthetic
// stream id format is `localipc:<token-identity>:<request-id>` so log
// correlation can attribute streams to the spawning agent/terminal/user
// without inspecting an external auth map. Plan reference: line 476
// ("localipc:<token_id>:<request_id>" — we use a stable per-bearer
// segment in place of the literal token, since raw token strings are
// secret).
func TestRouter_LocalStreamID_IncludesTokenIdentity(t *testing.T) {
	cases := []struct {
		name        string
		info        controlipc.TokenInfo
		wantSegment string
	}{
		{
			name:        "agent",
			info:        controlipc.TokenInfo{UserID: userid.MustNew("u-1"), TabID: "agent-XYZ", TabType: leapmuxv1.TabType_TAB_TYPE_AGENT},
			wantSegment: "agent-agent-XYZ", // prefix "agent-" + the TabID value.
		},
		{
			name:        "terminal",
			info:        controlipc.TokenInfo{UserID: userid.MustNew("u-1"), TabID: "term-7", TabType: leapmuxv1.TabType_TAB_TYPE_TERMINAL},
			wantSegment: "terminal-term-7",
		},
		{
			name:        "user-only-fallback",
			info:        controlipc.TokenInfo{UserID: userid.MustNew("u-9")},
			wantSegment: "user-u-9",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dispatcher := &fakeLocalDispatcher{respPayload: []byte("ok")}
			streams := &fakeStreams{}
			r := &controlipc.Router{
				WorkerID:        "worker-A",
				UserID:          tc.info.UserID,
				LocalDispatcher: dispatcher,
				Streams:         streams,
			}
			_, err := r.CallInner(context.Background(), tc.info,
				"worker."+leapmuxv1connect.WorkerAgentServiceOpenAgentProcedure, []byte("p"), "worker-A")
			require.NoError(t, err)
			require.Len(t, streams.released, 1)
			got := streams.released[0]
			parts := strings.SplitN(got, ":", 3)
			require.Len(t, parts, 3, "stream id %q must have prefix:token-id:request-id shape", got)
			assert.Equal(t, "localipc", parts[0])
			assert.Equal(t, tc.wantSegment, parts[1])
			assert.NotEmpty(t, parts[2], "request-id segment must be present")
		})
	}
}

// TestRouter_LocalStreamID_PerCallRequestSegmentChanges asserts the
// request-id segment differs across calls from the same bearer so
// every WatchEvents registration has a distinct row in the watcher
// map (otherwise the cleanup keyed by stream-id would deregister
// concurrent siblings).
func TestRouter_LocalStreamID_PerCallRequestSegmentChanges(t *testing.T) {
	dispatcher := &fakeLocalDispatcher{respPayload: []byte("ok")}
	streams := &fakeStreams{}
	r := &controlipc.Router{
		WorkerID:        "worker-A",
		UserID:          userid.MustNew("u-1"),
		LocalDispatcher: dispatcher,
		Streams:         streams,
	}
	info := controlipc.TokenInfo{UserID: userid.MustNew("u-1"), TabID: "agent-X", TabType: leapmuxv1.TabType_TAB_TYPE_AGENT}
	for range 3 {
		_, err := r.CallInner(context.Background(), info,
			"worker."+leapmuxv1connect.WorkerAgentServiceOpenAgentProcedure, []byte("p"), "worker-A")
		require.NoError(t, err)
	}
	require.Len(t, streams.released, 3)
	// Token-identity segment is stable; request-id segment varies.
	for _, sid := range streams.released {
		parts := strings.SplitN(sid, ":", 3)
		require.Len(t, parts, 3)
		assert.Equal(t, "agent-agent-X", parts[1])
	}
	seen := map[string]struct{}{}
	for _, sid := range streams.released {
		seen[sid] = struct{}{}
	}
	assert.Len(t, seen, 3, "each call must produce a unique request-id segment: %v", streams.released)
}

func TestRouter_CallInner_CrossWorker(t *testing.T) {
	cross := &fakeCrossWorker{resp: []byte("from-B")}
	r := &controlipc.Router{
		WorkerID:    "worker-A",
		UserID:      userid.MustNew("user-1"),
		CallSource:  controlipctest.SourceOfToken,
		CrossWorker: cross,
	}
	resp, err := r.CallInner(context.Background(),
		controlipc.TokenInfo{UserID: userid.MustNew("user-1"), WorkerID: "worker-A"},
		"worker."+leapmuxv1connect.WorkerAgentInputServiceEnqueueAgentInputProcedure, []byte("hi"),
		"worker-B")
	require.NoError(t, err)
	assert.Equal(t, []byte("from-B"), resp.GetPayload())
	assert.Equal(t, "worker-B", cross.callTarget)
	assert.Equal(t, leapmuxv1connect.WorkerAgentInputServiceEnqueueAgentInputProcedure, cross.callMethod)
	// The router forwards the payload unchanged. The channel pool separates
	// the target worker and user.
	assert.Equal(t, []byte("hi"), cross.callPayload)
}

// TestRouter_CallInner_FilesystemMethodCrossWorkerDispatchesUnconditionally
// pins the post-Phase-1 model: file/git RPCs to a sibling worker
// dispatch through `crossworker.Client` like any other inner-RPC.
// There is no extra gate — workers aren't shareable, the user owns
// every worker they can target, and the standalone CLI has the same
// access via its own bearer. A regression that re-introduced an
// access check here would silently break cross-worker file/git for
// every worker-spawned agent that didn't think to opt in.
func TestRouter_CallInner_FilesystemMethodCrossWorkerDispatchesUnconditionally(t *testing.T) {
	cross := &fakeCrossWorker{resp: []byte("file-bytes")}
	r := &controlipc.Router{
		WorkerID:    "worker-A",
		UserID:      userid.MustNew("user-1"),
		CallSource:  controlipctest.SourceOfToken,
		CrossWorker: cross,
	}
	for _, procedure := range []string{
		leapmuxv1connect.WorkerFileServiceListDirectoryProcedure,
		leapmuxv1connect.WorkerFileServiceListFilesystemRootsProcedure,
		leapmuxv1connect.WorkerFileServiceReadFileProcedure,
		leapmuxv1connect.WorkerFileServiceStatFileProcedure,
		leapmuxv1connect.WorkerGitServiceGetGitInfoProcedure,
		leapmuxv1connect.WorkerGitServiceGetGitWorkingTreeStateProcedure,
	} {
		cross.callTarget = ""
		cross.callMethod = ""
		resp, err := r.CallInner(context.Background(),
			controlipc.TokenInfo{UserID: userid.MustNew("user-1"), WorkerID: "worker-A"},
			"worker."+procedure, []byte(`{}`), "worker-B")
		require.NoError(t, err, procedure)
		assert.Equal(t, []byte("file-bytes"), resp.GetPayload(), procedure)
		assert.Equal(t, "worker-B", cross.callTarget, procedure)
		assert.Equal(t, procedure, cross.callMethod, "the sibling receives the procedure without the namespace")
	}
}

func TestRouter_CallInner_HubNamespace(t *testing.T) {
	hub := &fakeHubClient{resp: []byte("hub-ok")}
	r := &controlipc.Router{
		UserID: userid.MustNew("user-1"),
		Hub:    hub,
	}
	resp, err := r.CallInner(context.Background(),
		controlipc.TokenInfo{UserID: userid.MustNew("user-1")},
		"hub."+leapmuxv1connect.WorkspaceServiceListWorkspacesProcedure, []byte("{}"),
		"")
	require.NoError(t, err)
	assert.Equal(t, []byte("hub-ok"), resp.GetPayload())
	assert.Equal(t, leapmuxv1connect.WorkspaceServiceListWorkspacesProcedure, hub.lastProcedure,
		"the hub receives the procedure without the namespace")
	assert.Equal(t, "user-1", hub.lastUserID.String())
	// The router adds no workspace scope to the original request.
	assert.Equal(t, []byte("{}"), hub.lastPayload)
}

func TestRouter_CallInner_HubNamespace_ForwardsPayloadUnchanged(t *testing.T) {
	hub := &fakeHubClient{resp: []byte("ok")}
	r := &controlipc.Router{
		UserID: userid.MustNew("user-1"),
		Hub:    hub,
	}
	payload, err := proto.Marshal(&leapmuxv1.LocateTabRequest{
		TabType: leapmuxv1.TabType_TAB_TYPE_AGENT,
		TabId:   "agent-1",
	})
	require.NoError(t, err)
	_, err = r.CallInner(context.Background(),
		controlipc.TokenInfo{UserID: userid.MustNew("user-1")},
		"hub."+leapmuxv1connect.WorkspaceServiceLocateTabProcedure, payload, "")
	require.NoError(t, err)
	assert.Equal(t, payload, hub.lastPayload)
	assert.Equal(t, leapmuxv1connect.WorkspaceServiceLocateTabProcedure, hub.lastProcedure)
	assert.Equal(t, "user-1", hub.lastUserID.String())
}

func TestRouter_CallInner_HubNamespace_PropagatesError(t *testing.T) {
	hub := &fakeHubClient{respErr: errors.New("boom")}
	r := &controlipc.Router{
		UserID: userid.MustNew("user-1"),
		Hub:    hub,
	}
	_, err := r.CallInner(context.Background(),
		controlipc.TokenInfo{UserID: userid.MustNew("user-1")},
		"hub."+leapmuxv1connect.WorkspaceServiceLocateTabProcedure, []byte("{}"), "")
	require.Error(t, err)
	// An uncoded hub failure still surfaces as CodeInternal, so callers can
	// distinguish transport failure from "no hub configured" (Unimplemented)
	// and "workspace out of scope" (PermissionDenied).
	assert.Equal(t, connect.CodeInternal, connect.CodeOf(err))
}

// TestRouter_CallInner_PreservesUpstreamCode pins the property that makes every
// code-sensitive CLI decision work on the local-IPC transport.
//
// Both relay arms used to wrap unconditionally in connect.CodeInternal, which
// left the originating code readable only as text in the message. Downstream
// that made cmd.isWorkerUnreachable and cmd.isNotFoundOrForbidden unable to
// match for a worker-spawned agent, so `tab close` on an offline sibling worker
// reported inspect_failed instead of falling back to a CRDT-only tombstone.
func TestRouter_CallInner_PreservesUpstreamCode(t *testing.T) {
	for _, tc := range []struct {
		name string
		code connect.Code
	}{
		{"offline worker", connect.CodeUnavailable},
		{"missing workspace", connect.CodeNotFound},
		{"denied", connect.CodePermissionDenied},
	} {
		t.Run("hub namespace: "+tc.name, func(t *testing.T) {
			hub := &fakeHubClient{respErr: connect.NewError(tc.code, "upstream")}
			r := &controlipc.Router{
				UserID: userid.MustNew("user-1"),
				Hub:    hub,
			}
			resp, err := r.CallInner(context.Background(),
				controlipc.TokenInfo{UserID: userid.MustNew("user-1")},
				"hub."+leapmuxv1connect.WorkspaceServiceLocateTabProcedure, []byte("{}"), "")
			require.NoError(t, err)
			require.NotNil(t, resp.GetError(), "hub Connect refusals return in-band in InnerRpcResponse.error")
			assert.Equal(t, tc.code, connect.Code(resp.GetError().GetCode()),
				"the originating code must survive the relay, not collapse to Internal")
			assert.Equal(t, "upstream", resp.GetError().GetMessage())
		})

		t.Run("cross-worker namespace: "+tc.name, func(t *testing.T) {
			cw := &fakeCrossWorker{respErr: connect.NewError(tc.code, "upstream")}
			r := &controlipc.Router{
				UserID:      userid.MustNew("user-1"),
				WorkerID:    "wkr-self",
				CallSource:  controlipctest.SourceOfToken,
				CrossWorker: cw,
			}
			_, err := r.CallInner(context.Background(),
				controlipc.TokenInfo{UserID: userid.MustNew("user-1")},
				"worker."+leapmuxv1connect.WorkerAgentServiceListAgentsProcedure, []byte("{}"), "wkr-other")
			require.Error(t, err)
			assert.Equal(t, tc.code, connect.CodeOf(err),
				"the originating code must survive the relay, not collapse to Internal")
		})
	}
}

// A sibling worker's handler answers its failures in-band, as the local
// dispatcher does, and tunnel.Channel.CallRPC returns that answer as a
// channelwire.RPCError. The router keeps it in-band with its code, so the CLI reads a
// sibling's NotFound exactly as it reads a local one. A Connect error would not
// do: the CLI reads a Connect NotFound or Unavailable as a worker it could not
// reach (channel_open_failed), and any other plain error became Internal.
func TestRouter_CallInner_CrossWorkerKeepsTheSiblingsInBandError(t *testing.T) {
	baseErr := &channelwire.RPCError{
		Code:    int32(codes.NotFound),
		Message: "agent not found",
		Domain:  leapmuxv1.RpcErrorDomain_RPC_ERROR_DOMAIN_BROWSER,
		Reason:  leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_NO_DEFAULT_BROWSER,
	}
	for name, siblingErr := range map[string]error{
		"as returned":  baseErr,
		"when wrapped": fmt.Errorf("cross-worker call: %w", baseErr),
	} {
		t.Run(name, func(t *testing.T) {
			cw := &fakeCrossWorker{respErr: siblingErr}
			r := &controlipc.Router{
				UserID:      userid.MustNew("user-1"),
				WorkerID:    "wkr-self",
				CallSource:  controlipctest.SourceOfToken,
				CrossWorker: cw,
			}
			resp, err := r.CallInner(context.Background(),
				controlipc.TokenInfo{UserID: userid.MustNew("user-1")},
				"worker."+leapmuxv1connect.WorkerAgentServiceListAgentsProcedure, []byte("{}"), "wkr-other")
			require.NoError(t, err, "a failure the sibling's handler answered is not a transport failure")
			require.NotNil(t, resp.GetError(), "the sibling's error must stay in-band")
			assert.Equal(t, int32(codes.NotFound), resp.GetError().GetCode())
			assert.Equal(t, "agent not found", resp.GetError().GetMessage())
			assert.Equal(t, leapmuxv1.RpcErrorDomain_RPC_ERROR_DOMAIN_BROWSER, resp.GetError().GetDomain())
			assert.Equal(t, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_NO_DEFAULT_BROWSER, resp.GetError().GetReason())
			assert.Empty(t, resp.GetPayload())
		})
	}
}

func TestRouter_CallInner_HubNamespace_NotConfigured(t *testing.T) {
	r := &controlipc.Router{UserID: userid.MustNew("u-1")}
	_, err := r.CallInner(context.Background(), controlipc.TokenInfo{UserID: userid.MustNew("u-1")},
		"hub."+leapmuxv1connect.WorkspaceServiceLocateTabProcedure, []byte("{}"), "")
	require.Error(t, err)
	assert.Equal(t, connect.CodeUnimplemented, connect.CodeOf(err))
}

func TestRouter_CallInner_UnknownNamespaceRejected(t *testing.T) {
	r := &controlipc.Router{UserID: userid.MustNew("u")}
	_, err := r.CallInner(context.Background(), controlipc.TokenInfo{}, "garbage.method", nil, "")
	require.Error(t, err)
	assert.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err))
}

func TestRouter_CallInner_LocalDispatcher_NilReturnsUnimplemented(t *testing.T) {
	r := &controlipc.Router{WorkerID: "A", UserID: userid.MustNew("u")}
	resp, err := r.CallInner(context.Background(), controlipc.TokenInfo{}, "worker.X", nil, "A")
	require.NoError(t, err)
	assert.NotNil(t, resp.GetError())
	assert.Contains(t, resp.GetError().GetMessage(), "local dispatcher not configured")
}

func TestRouter_StreamInner_LocalDispatch(t *testing.T) {
	// Streaming handlers emit until ctx cancellation (matching the
	// real WatchEvents handler's lifecycle); we cancel after frames
	// arrive at the test sink so the router unblocks.
	dispatcher := &fakeLocalDispatcher{
		emitStream: [][]byte{[]byte("a"), []byte("b")},
	}
	streams := &fakeStreams{}
	r := &controlipc.Router{
		WorkerID:        "A",
		UserID:          userid.MustNew("u"),
		LocalDispatcher: dispatcher,
		Streams:         streams,
	}

	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)

	got := make(chan []byte, 4)
	streamErr := make(chan error, 1)
	go func() {
		streamErr <- r.StreamInner(ctx, controlipc.TokenInfo{}, "worker."+leapmuxv1connect.WorkerWatchServiceWatchEventsProcedure, []byte("{}"), "A", "req-1",
			func(env *leapmuxv1.InnerStreamMessage) error {
				got <- env.GetPayload()
				return nil
			})
	}()

	for i := range 2 {
		select {
		case payload := <-got:
			if i == 0 {
				assert.Equal(t, []byte("a"), payload)
			} else {
				assert.Equal(t, []byte("b"), payload)
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("expected stream frame %d", i)
		}
	}
	cancel()
	select {
	case err := <-streamErr:
		require.NoError(t, err)
	case <-time.After(2 * time.Second):
		t.Fatal("StreamInner didn't return after ctx cancel")
	}
	// The stream minted a synthetic localipc:* id and released it when it ended,
	// exactly as a unary call does.
	require.Len(t, streams.released, 1)
	assert.True(t, strings.HasPrefix(streams.released[0], "localipc:"),
		"the released id is the stream's synthetic local id, got %q", streams.released[0])
}

// TestRouter_StreamInner_TerminalResponsePayloadForwarded pins that a
// streaming handler that signals end-of-stream via SendResponse with a
// non-empty payload has that payload delivered to the IPC consumer as
// a terminal envelope (End=true). The earlier streamCollector
// silently dropped resp.Payload — a streaming-shaped sender that
// emitted a single final frame via SendResponse (a fast-path that
// produced one terminal message, or a unary-shaped result reaching a
// streaming ResponseWriter) ended the stream with the payload lost.
func TestRouter_StreamInner_TerminalResponsePayloadForwarded(t *testing.T) {
	dispatcher := &fakeLocalDispatcher{
		// No intermediate frames; the entire response rides on the
		// terminal SendResponse.
		respPayload: []byte("final-bytes"),
	}
	r := &controlipc.Router{
		WorkerID:        "A",
		UserID:          userid.MustNew("u"),
		LocalDispatcher: dispatcher,
		Streams:         &fakeStreams{},
	}

	got := make(chan *leapmuxv1.InnerStreamMessage, 4)
	streamErr := make(chan error, 1)
	go func() {
		streamErr <- r.StreamInner(context.Background(), controlipc.TokenInfo{}, "worker.OneShotStream", []byte("{}"), "A", "req-1",
			func(env *leapmuxv1.InnerStreamMessage) error {
				got <- env
				return nil
			})
	}()

	select {
	case env := <-got:
		assert.Equal(t, []byte("final-bytes"), env.GetPayload())
		assert.True(t, env.GetEnd())
		assert.Nil(t, env.GetError())
	case <-time.After(2 * time.Second):
		t.Fatal("expected terminal payload envelope")
	}
	select {
	case err := <-streamErr:
		require.NoError(t, err)
	case <-time.After(2 * time.Second):
		t.Fatal("StreamInner didn't return after terminal SendResponse")
	}
}

// TestRouter_StreamInner_TerminalEmptyResponseNoExtraEnvelope pins the
// "done, nothing more" path: an empty SendResponse (the slowStreamDispatcher
// pattern) must NOT push a synthetic empty envelope through onMsg —
// downstream consumers can't tell that apart from a real empty frame
// and would mis-render a trailing blank.
func TestRouter_StreamInner_TerminalEmptyResponseNoExtraEnvelope(t *testing.T) {
	stop := make(chan struct{})
	dispatcher := &slowStreamDispatcher{stop: stop, emitted: &atomic.Int32{}}
	r := &controlipc.Router{
		WorkerID:        "A",
		UserID:          userid.MustNew("u"),
		LocalDispatcher: dispatcher,
		Streams:         &fakeStreams{},
	}

	received := make(chan *leapmuxv1.InnerStreamMessage, 32)
	streamErr := make(chan error, 1)
	go func() {
		streamErr <- r.StreamInner(context.Background(), controlipc.TokenInfo{}, "worker.Slow", []byte("{}"), "A", "req-1",
			func(env *leapmuxv1.InnerStreamMessage) error {
				received <- env
				return nil
			})
	}()

	// Let at least one streamed frame land, then signal the handler to
	// terminate via SendResponse{} (empty payload).
	select {
	case env := <-received:
		assert.Equal(t, []byte("tick"), env.GetPayload())
		assert.False(t, env.GetEnd())
	case <-time.After(2 * time.Second):
		t.Fatal("expected at least one streamed frame")
	}
	close(stop)

	select {
	case err := <-streamErr:
		require.NoError(t, err)
	case <-time.After(2 * time.Second):
		t.Fatal("StreamInner didn't return after terminal SendResponse{}")
	}
	// Drain any in-flight ticks. None of them should be the End-marked
	// envelope: the empty SendResponse path emits nothing.
	close(received)
	for env := range received {
		assert.False(t, env.GetEnd(), "empty SendResponse must not synthesize an End envelope")
	}
}

// A Worker can reach the stream deadline before the CLI does. A clean
// close would then hide the timeout from the caller that must stop the work.
func TestRouter_StreamInner_LocalDeadline(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name     string
		response []byte
	}{
		{name: "still waiting"},
		{name: "handler completed", response: []byte("answer")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			r := &controlipc.Router{WorkerID: "A", UserID: userid.MustNew("u"), LocalDispatcher: &fakeLocalDispatcher{respPayload: tc.response}}
			ctx, cancel := context.WithDeadline(t.Context(), time.Time{})
			defer cancel()
			var got []byte
			err := r.StreamInner(ctx, controlipc.TokenInfo{}, "worker.Watch", nil, "A", "deadline", func(frame *leapmuxv1.InnerStreamMessage) error {
				got = frame.GetPayload()
				return nil
			})
			if tc.response != nil {
				require.NoError(t, err)
				require.Equal(t, tc.response, got)
				return
			}
			require.ErrorIs(t, err, context.DeadlineExceeded)
			require.Equal(t, connect.CodeDeadlineExceeded, connect.CodeOf(err))
			require.Empty(t, got)
		})
	}
}

func TestRouter_StreamInner_Cancellable(t *testing.T) {
	// Slow dispatcher: emits frames forever until ctx cancellation.
	emitted := atomic.Int32{}
	dispatcher := &slowStreamDispatcher{
		stop:    make(chan struct{}),
		emitted: &emitted,
	}
	t.Cleanup(func() { close(dispatcher.stop) })
	r := &controlipc.Router{
		WorkerID: "A", UserID: userid.MustNew("u"),
		LocalDispatcher: dispatcher,
	}

	ctx, cancel := context.WithCancel(context.Background())
	streamErr := make(chan error, 1)
	go func() {
		streamErr <- r.StreamInner(ctx, controlipc.TokenInfo{},
			"worker."+leapmuxv1connect.WorkerWatchServiceWatchEventsProcedure, []byte{}, "A", "req-x",
			func(*leapmuxv1.InnerStreamMessage) error { return nil })
	}()
	// Wait until we've seen at least a few frames so we know the
	// dispatcher loop is live, then cancel.
	deadline := time.After(2 * time.Second)
	for emitted.Load() < 3 {
		select {
		case <-deadline:
			t.Fatal("dispatcher never emitted; cancellation harness broken")
		default:
			time.Sleep(5 * time.Millisecond)
		}
	}
	cancel()
	select {
	case err := <-streamErr:
		require.NoError(t, err)
	case <-time.After(2 * time.Second):
		t.Fatal("StreamInner didn't return after ctx cancellation")
	}
}

func TestRouter_UpdateStreamCancel_RetiresTheStream(t *testing.T) {
	stop := make(chan struct{})
	dispatcher := &slowStreamDispatcher{
		stop:    stop,
		emitted: &atomic.Int32{},
	}
	t.Cleanup(func() {
		select {
		case <-stop:
		default:
			close(stop)
		}
	})
	r := &controlipc.Router{
		WorkerID: "A", UserID: userid.MustNew("u"),
		LocalDispatcher: dispatcher,
	}
	streamErr := make(chan error, 1)
	go func() {
		streamErr <- r.StreamInner(context.Background(), controlipc.TokenInfo{},
			"worker."+leapmuxv1connect.WorkerWatchServiceWatchEventsProcedure, []byte{}, "A", "req-cancel",
			func(*leapmuxv1.InnerStreamMessage) error { return nil })
	}()
	for dispatcher.emitted.Load() < 2 {
		time.Sleep(5 * time.Millisecond)
	}
	require.NoError(t, cancelStream(r, "req-cancel"))
	select {
	case err := <-streamErr:
		require.NoError(t, err)
	case <-time.After(2 * time.Second):
		t.Fatal("UpdateStream with cancel did not unblock the streamer")
	}
}

func TestRouter_UpdateStream_DeliversToController(t *testing.T) {
	ctrl := &recordingStreamController{}
	ready := make(chan struct{})
	dispatcher := &ctrlStreamDispatcher{ctrl: ctrl, ready: ready}
	r := &controlipc.Router{
		WorkerID: "A", UserID: userid.MustNew("u"),
		LocalDispatcher: dispatcher,
	}
	go func() {
		_ = r.StreamInner(context.Background(), controlipc.TokenInfo{},
			"worker."+leapmuxv1connect.WorkerWatchServiceWatchEventsProcedure, []byte("{}"), "A", "req-update",
			func(*leapmuxv1.InnerStreamMessage) error { return nil })
	}()
	<-ready
	require.NoError(t, reviseStream(r, "req-update", []byte("revision")))
	testutil.RequireEventually(t, func() bool {
		ctrl.mu.Lock()
		defer ctrl.mu.Unlock()
		return len(ctrl.payloads) == 1 && string(ctrl.payloads[0]) == "revision"
	})
}

func TestRouter_UpdateStream_CrossWorkerDeliversToBoundController(t *testing.T) {
	ctrl := &recordingStreamController{}
	hold := make(chan struct{})
	cross := &fakeCrossWorker{bindCtrl: ctrl, hold: hold}
	r := &controlipc.Router{
		WorkerID: "A", UserID: userid.MustNew("u"),
		CallSource:  controlipctest.SourceOfToken,
		CrossWorker: cross,
	}
	done := make(chan error, 1)
	go func() {
		done <- r.StreamInner(context.Background(), controlipc.TokenInfo{},
			"worker."+leapmuxv1connect.WorkerWatchServiceWatchEventsProcedure, []byte("{}"), "B", "req-xw-update",
			func(*leapmuxv1.InnerStreamMessage) error { return nil })
	}()
	// Give StreamInner time to bind the controller before UpdateStream.
	testutil.RequireEventually(t, func() bool {
		_, ok := r.StreamCancellers.Load("req-xw-update")
		return ok
	})
	require.NoError(t, reviseStream(r, "req-xw-update", []byte("sibling-revision")))
	testutil.RequireEventually(t, func() bool {
		ctrl.mu.Lock()
		defer ctrl.mu.Unlock()
		return len(ctrl.payloads) == 1 && string(ctrl.payloads[0]) == "sibling-revision"
	})
	close(hold)
	require.NoError(t, <-done)
}

func TestRouter_UpdateStreamCancel_CrossWorkerCallsOnCancel(t *testing.T) {
	ctrl := &recordingStreamController{}
	hold := make(chan struct{})
	cross := &fakeCrossWorker{bindCtrl: ctrl, hold: hold}
	r := &controlipc.Router{
		WorkerID: "A", UserID: userid.MustNew("u"),
		CallSource:  controlipctest.SourceOfToken,
		CrossWorker: cross,
	}
	done := make(chan error, 1)
	go func() {
		done <- r.StreamInner(context.Background(), controlipc.TokenInfo{},
			"worker."+leapmuxv1connect.WorkerWatchServiceWatchEventsProcedure, []byte("{}"), "B", "req-xw-cancel",
			func(*leapmuxv1.InnerStreamMessage) error { return nil })
	}()
	testutil.RequireEventually(t, func() bool {
		_, ok := r.StreamCancellers.Load("req-xw-cancel")
		return ok
	})

	require.NoError(t, cancelStream(r, "req-xw-cancel"))
	testutil.RequireEventually(t, func() bool {
		ctrl.mu.Lock()
		defer ctrl.mu.Unlock()
		return ctrl.cancelled
	})
	// A cancel through UpdateStream cancels the stream ctx, which unblocks hold via ctx.Done.
	require.ErrorIs(t, <-done, context.Canceled)
}

func TestRouter_UpdateStream_UnknownOrEmptyIdIsNoop(t *testing.T) {
	r := &controlipc.Router{WorkerID: "A", UserID: userid.MustNew("u")}
	// Must not panic — empty and unbound ids are quiet no-ops, for a
	// revision and for a cancel alike.
	require.NoError(t, reviseStream(r, "", []byte("x")))
	require.NoError(t, reviseStream(r, "no-such-req", []byte("x")))
	require.NoError(t, cancelStream(r, ""))
	require.NoError(t, cancelStream(r, "no-such-req"))
}

// An update that selects neither a revision nor a cancel states nothing that
// the router could apply. It fails with InvalidArgument and leaves the stream
// that its id identifies untouched.
func TestRouter_UpdateStream_RefusesAnUpdateWithNoAction(t *testing.T) {
	ctrl := &recordingStreamController{}
	ready := make(chan struct{})
	r := &controlipc.Router{
		WorkerID: "A", UserID: userid.MustNew("u"),
		LocalDispatcher: &ctrlStreamDispatcher{ctrl: ctrl, ready: ready},
	}
	done := make(chan error, 1)
	go func() {
		done <- r.StreamInner(context.Background(), controlipc.TokenInfo{},
			"worker."+leapmuxv1connect.WorkerWatchServiceWatchEventsProcedure, []byte("{}"), "A", "req-no-action",
			func(*leapmuxv1.InnerStreamMessage) error { return nil })
	}()
	<-ready

	err := r.UpdateStream(&leapmuxv1.UpdateStreamRequest{ClientRequestId: "req-no-action"})
	require.Error(t, err)
	assert.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err))
	_, registered := r.StreamCancellers.Load("req-no-action")
	assert.True(t, registered, "a refused update leaves the stream live")
	ctrl.mu.Lock()
	assert.False(t, ctrl.cancelled, "a refused update cancels nothing")
	assert.Empty(t, ctrl.payloads, "a refused update revises nothing")
	ctrl.mu.Unlock()

	require.NoError(t, cancelStream(r, "req-no-action"))
	select {
	case err := <-done:
		require.NoError(t, err)
	case <-testutil.DeadlineContext(t).Done():
		t.Fatal("the cancelled stream did not return")
	}
}

// reviseStream sends payload as a revision of the stream that clientReqID
// identifies.
func reviseStream(r *controlipc.Router, clientReqID string, payload []byte) error {
	return r.UpdateStream(&leapmuxv1.UpdateStreamRequest{
		ClientRequestId: clientReqID,
		Action:          &leapmuxv1.UpdateStreamRequest_Payload{Payload: payload},
	})
}

// cancelStream retires the stream that clientReqID identifies.
func cancelStream(r *controlipc.Router, clientReqID string) error {
	return r.UpdateStream(&leapmuxv1.UpdateStreamRequest{
		ClientRequestId: clientReqID,
		Action:          &leapmuxv1.UpdateStreamRequest_Cancel{Cancel: &leapmuxv1.StreamCancel{}},
	})
}

func TestRouter_UpdateStreamCancel_CallsOnCancel(t *testing.T) {
	ctrl := &recordingStreamController{}
	ready := make(chan struct{})
	order := make(chan string, 2)
	dispatcher := &ctrlStreamDispatcher{ctrl: ctrl, ready: ready, onCancelOrder: order}
	r := &controlipc.Router{
		WorkerID: "A", UserID: userid.MustNew("u"),
		LocalDispatcher: dispatcher,
	}
	go func() {
		_ = r.StreamInner(context.Background(), controlipc.TokenInfo{},
			"worker."+leapmuxv1connect.WorkerWatchServiceWatchEventsProcedure, []byte("{}"), "A", "req-oncancel",
			func(*leapmuxv1.InnerStreamMessage) error { return nil })
	}()
	<-ready
	require.NoError(t, cancelStream(r, "req-oncancel"))
	testutil.RequireEventually(t, func() bool {
		ctrl.mu.Lock()
		defer ctrl.mu.Unlock()
		return ctrl.cancelled
	})
	first := <-order
	assert.Equal(t, "cancel", first, "OnCancel must run before the stream ctx is cancelled")
}

// TestRouter_BindStream_RefusesAfterCancel pins the TOCTOU fix: when a
// cancel through UpdateStream retires an entry between the initial
// StreamCancellers.Store (in StreamInner) and the handler's BindStream call,
// BindStream must return
// ok=false so the handler runs its own retirement. Without it, the controller
// was installed on a retired entry, never received OnCancel from the registry,
// and leaked on its bgCtx for the process lifetime.
func TestRouter_BindStream_RefusesAfterCancel(t *testing.T) {
	ctrl := &recordingStreamController{}
	dispatcher := &cancelRaceDispatcher{
		ctrl:       ctrl,
		registered: make(chan struct{}),
		proceed:    make(chan struct{}),
		bindResult: make(chan bool, 1),
	}
	r := &controlipc.Router{
		WorkerID: "A", UserID: userid.MustNew("u"),
		LocalDispatcher: dispatcher,
	}

	done := make(chan error, 1)
	go func() {
		done <- r.StreamInner(context.Background(), controlipc.TokenInfo{},
			"worker."+leapmuxv1connect.WorkerWatchServiceWatchEventsProcedure, []byte("{}"), "A", "req-bind-race",
			func(*leapmuxv1.InnerStreamMessage) error { return nil })
	}()

	// Wait for the handler to register its entry but BEFORE it calls BindStream
	// (the dispatcher parks on ready until we release it), then retire it.
	<-dispatcher.registered
	require.NoError(t, cancelStream(r, "req-bind-race"))
	close(dispatcher.proceed)

	// The bind must observe the retirement and return ok=false. The handler
	// then owns its ctx-based retirement (the <-ctx.Done() in DispatchWith).
	testutil.RequireEventually(t, func() bool {
		select {
		case res := <-dispatcher.bindResult:
			return !res
		default:
			return false
		}
	}, "BindStream must return ok=false when a cancel retired the entry")

	// The late-bound controller must never receive OnCancel from the registry
	// (it was never installed); the handler's ctx cancel is the sole retirement.
	assert.False(t, ctrl.cancelled, "late controller must not receive registry OnCancel")

	// Drain the StreamInner goroutine.
	testutil.RequireEventually(t, func() bool {
		select {
		case err := <-done:
			assert.NoError(t, err)
			return true
		default:
			return false
		}
	})
}

type cancelRaceDispatcher struct {
	ctrl       *recordingStreamController
	registered chan struct{}
	proceed    chan struct{}
	bindResult chan bool
}

func (d *cancelRaceDispatcher) DispatchWith(ctx context.Context, _ channel.Caller, _ *leapmuxv1.InnerRpcRequest, w channel.ResponseWriter) {
	// Simulate the watchSession handler: the entry is already stored by
	// StreamInner, so signal that the cancel race window is open, wait for it
	// to be retired, then attempt the bind.
	close(d.registered)
	<-d.proceed
	release, ok := w.BindStream(d.ctrl)
	d.bindResult <- ok
	if ok {
		defer release()
	}
	<-ctx.Done()
}

type recordingStreamController struct {
	mu           sync.Mutex
	payloads     [][]byte
	cancelled    bool
	onCancelHook func()
}

func (c *recordingStreamController) OnClientFrame(payload []byte) {
	c.mu.Lock()
	c.payloads = append(c.payloads, append([]byte(nil), payload...))
	c.mu.Unlock()
}

func (c *recordingStreamController) OnCancel() {
	if c.onCancelHook != nil {
		c.onCancelHook()
	}
	c.mu.Lock()
	c.cancelled = true
	c.mu.Unlock()
}

type ctrlStreamDispatcher struct {
	ctrl          *recordingStreamController
	ready         chan struct{}
	onCancelOrder chan string
}

func (d *ctrlStreamDispatcher) DispatchWith(ctx context.Context, _ channel.Caller, _ *leapmuxv1.InnerRpcRequest, w channel.ResponseWriter) {
	release, _ := w.BindStream(d.ctrl)
	defer release()
	if d.onCancelOrder != nil {
		orig := d.ctrl.onCancelHook
		d.ctrl.onCancelHook = func() {
			d.onCancelOrder <- "cancel"
			if orig != nil {
				orig()
			}
		}
	}
	close(d.ready)
	<-ctx.Done()
	if d.onCancelOrder != nil {
		d.onCancelOrder <- "ctx"
	}
}

func TestEnvVars_AgentSetsAllExpected(t *testing.T) {
	envs := controlipc.EnvVars("unix:/tmp/sock", "raw-token", controlipc.TokenInfo{
		UserID: userid.MustNew("u-1"),
		// WorkerID identifies the spawning worker in the environment.
		WorkerID:      "worker-A",
		TabID:         "agent-1",
		TabType:       leapmuxv1.TabType_TAB_TYPE_AGENT,
		WorkingDir:    "/work/dir",
		AgentProvider: "claude-code",
	}, "/data/run/cli-1/leapmux")
	want := map[string]string{
		"LEAPMUX_CONTROL_SOCK":           "unix:/tmp/sock",
		"LEAPMUX_CONTROL_TOKEN":          "raw-token",
		"LEAPMUX_CONTROL_USER_ID":        "u-1",
		"LEAPMUX_CONTROL_WORKER_ID":      "worker-A",
		"LEAPMUX_CONTROL_TAB_ID":         "agent-1",
		"LEAPMUX_CONTROL_TAB_TYPE":       "agent",
		"LEAPMUX_CONTROL_WORKING_DIR":    "/work/dir",
		"LEAPMUX_CONTROL_AGENT_PROVIDER": "claude-code",
		"LEAPMUX_CONTROL_CLI":            "/data/run/cli-1/leapmux",
	}
	got := map[string]string{}
	for _, e := range envs {
		k, v, ok := strings.Cut(e, "=")
		if !ok {
			continue
		}
		got[k] = v
	}
	for k, v := range want {
		assert.Equal(t, v, got[k], "agent spawn must set %s=%s", k, v)
	}
	// Workspace id, tile id, and the legacy unsuffixed / _AGENT / _TERMINAL
	// names are intentionally NOT injected — workspace/tile can change
	// after spawn (cross-workspace move, tile drag) and a stale env var
	// would mislead `leapmux control` invocations; the legacy names were
	// replaced by the _ID-suffixed canonical set.
	forbidden := []string{
		"LEAPMUX_CONTROL_WORKSPACE",
		"LEAPMUX_CONTROL_WORKSPACE_ID",
		"LEAPMUX_CONTROL_TILE",
		"LEAPMUX_CONTROL_TILE_ID",
		"LEAPMUX_CONTROL_USER",
		"LEAPMUX_CONTROL_WORKER",
		"LEAPMUX_CONTROL_AGENT",
		"LEAPMUX_CONTROL_TERMINAL",
		"LEAPMUX_CONTROL_ORG",
		"LEAPMUX_CONTROL_ORG_ID",
	}
	for _, k := range forbidden {
		_, present := got[k]
		assert.False(t, present, "%s must NOT be injected", k)
	}
}

func TestEnvVars_TerminalTabTypeIsTerminal(t *testing.T) {
	envs := controlipc.EnvVars("unix:/tmp/sock", "raw-token", controlipc.TokenInfo{
		UserID:   userid.MustNew("u-1"),
		WorkerID: "worker-A",
		TabID:    "term-1",
		TabType:  leapmuxv1.TabType_TAB_TYPE_TERMINAL,
	}, "")
	got := map[string]string{}
	for _, e := range envs {
		k, v, ok := strings.Cut(e, "=")
		if !ok {
			continue
		}
		got[k] = v
	}
	assert.Equal(t, "term-1", got["LEAPMUX_CONTROL_TAB_ID"], "terminal spawn must set LEAPMUX_CONTROL_TAB_ID")
	assert.Equal(t, "terminal", got["LEAPMUX_CONTROL_TAB_TYPE"], "terminal spawn must set LEAPMUX_CONTROL_TAB_TYPE=terminal")
	for _, k := range []string{"LEAPMUX_CONTROL_AGENT", "LEAPMUX_CONTROL_TERMINAL"} {
		_, present := got[k]
		assert.False(t, present, "legacy %s must NOT be injected", k)
	}
	_, present := got["LEAPMUX_CONTROL_CLI"]
	assert.False(t, present, "a Worker with no CLI link advertises none, not an empty value")
}

// --- Test fakes ---

type fakeHubClient struct {
	mu            sync.Mutex
	lastUserID    userid.UserID
	lastProcedure string
	lastPayload   []byte
	resp          []byte
	respErr       error
}

func (f *fakeHubClient) CallInner(_ context.Context, userID userid.UserID, procedure string, payload []byte) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lastUserID = userID
	f.lastProcedure = procedure
	f.lastPayload = append([]byte(nil), payload...)
	return f.resp, f.respErr
}

// slowStreamDispatcher emits frames at ~5ms intervals until either
// stop is closed or the ResponseWriter signals an error (which
// happens when the request context is cancelled).
type slowStreamDispatcher struct {
	stop    chan struct{}
	emitted *atomic.Int32
}

func (d *slowStreamDispatcher) DispatchWith(_ context.Context, _ channel.Caller, _ *leapmuxv1.InnerRpcRequest, w channel.ResponseWriter) {
	for {
		select {
		case <-d.stop:
			_ = w.SendResponse(&leapmuxv1.InnerRpcResponse{})
			return
		case <-time.After(5 * time.Millisecond):
			err := w.SendStream(context.Background(), &leapmuxv1.InnerStreamMessage{Payload: []byte("tick")})
			d.emitted.Add(1)
			if err != nil {
				return
			}
		}
	}
}

// Compile-time interface assertions so a refactor that breaks the
// fakes' contract surfaces at build time, not test time.
var (
	_ controlipc.LocalDispatcher   = (*fakeLocalDispatcher)(nil)
	_ controlipc.LocalDispatcher   = (*slowStreamDispatcher)(nil)
	_ controlipc.CrossWorkerClient = (*fakeCrossWorker)(nil)
	_ controlipc.HubClient         = (*fakeHubClient)(nil)
	_ controlipc.LocalStreams      = (*fakeStreams)(nil)
	_ controlipc.CrossWorkerClient = (*framesCrossWorker)(nil)
	_ controlipc.HubStreamer       = (*fakeHubStreamer)(nil)
)

// asyncErrorDispatcher returns from the handler WITHOUT terminating the stream,
// then delivers the terminal error frame from another goroutine -- exactly the
// shape WatchEvents has (it "returns after registering watchers + completing
// the synchronous replay", and live broadcasts arrive later on WatcherManager
// goroutines), and the shape a streaming denial now has.
type asyncErrorDispatcher struct {
	release chan struct{}
}

func (d *asyncErrorDispatcher) DispatchWith(_ context.Context, _ channel.Caller, _ *leapmuxv1.InnerRpcRequest, w channel.ResponseWriter) {
	go func() {
		<-d.release
		_ = w.SendStream(context.Background(), channelwire.NewStreamError(7, "boom"))
	}()
}

// TestRouter_StreamInner_AsyncTerminalErrorIsReported is the regression for a
// lost stream error.
//
// streamCollector used to close its `done` channel inside finish() and assign
// c.err AFTERWARDS, so wait() was released BEFORE the write landed: streamLocal
// read c.err concurrently with the writer and, on the unlucky scheduling,
// reported a failed stream to the `leapmux control` caller as success. The type's
// own comment claimed close-of-done supplied the happens-before edge; it
// supplied the opposite one.
//
// Run under -race, which catches the unsynchronized access even on an
// interleaving that happens to return the right value. Repeated because the
// window is small.
func TestRouter_StreamInner_AsyncTerminalErrorIsReported(t *testing.T) {
	for i := range 50 {
		release := make(chan struct{})
		r := &controlipc.Router{
			WorkerID:        "A",
			UserID:          userid.MustNew("u"),
			LocalDispatcher: &asyncErrorDispatcher{release: release},
			Streams:         &fakeStreams{},
		}

		streamErr := make(chan error, 1)
		go func() {
			streamErr <- r.StreamInner(context.Background(), controlipc.TokenInfo{}, "worker."+leapmuxv1connect.WorkerWatchServiceWatchEventsProcedure, []byte("{}"), "A", "req-1",
				func(*leapmuxv1.InnerStreamMessage) error { return nil })
		}()
		close(release)

		select {
		case err := <-streamErr:
			require.Error(t, err, "iteration %d: a terminal error frame must reach the caller, never be dropped as success", i)
			assert.Contains(t, err.Error(), "boom")
		case <-time.After(2 * time.Second):
			t.Fatalf("iteration %d: StreamInner never returned", i)
		}
	}
}

// A stream that a worker's handler ends with an in-band error returns it from
// StreamInner as a Connect error with the same code, whichever way the handler
// answered and whichever worker ran it. The Connect handler sends that error to
// the client, which then reads the code that CallInner keeps in-band for a
// unary call. A plain error would reach the client as Unknown.
func TestRouter_StreamInner_InBandErrorKeepsItsCodeAsAConnectError(t *testing.T) {
	local := func(reply func(w channel.ResponseWriter)) *controlipc.Router {
		return &controlipc.Router{
			WorkerID: "A", UserID: userid.MustNew("u"), Streams: &fakeStreams{},
			LocalDispatcher: funcDispatcher(func(_ context.Context, _ channel.Caller, _ *leapmuxv1.InnerRpcRequest, w channel.ResponseWriter) {
				reply(w)
			}),
		}
	}
	cases := map[string]struct {
		router *controlipc.Router
		target string
	}{
		"a local unary error": {
			router: local(func(w channel.ResponseWriter) { _ = w.SendError(int32(codes.NotFound), "no such agent") }),
			target: "A",
		},
		"a local error response": {
			router: local(func(w channel.ResponseWriter) {
				_ = w.SendResponse(channelwire.NewErrorResponse(int32(codes.NotFound), "no such agent"))
			}),
			target: "A",
		},
		"a local error frame": {
			router: local(func(w channel.ResponseWriter) {
				_ = w.SendStream(context.Background(), channelwire.NewStreamError(int32(codes.NotFound), "no such agent"))
			}),
			target: "A",
		},
		"a sibling's error": {
			router: &controlipc.Router{
				WorkerID: "A", UserID: userid.MustNew("u"),
				CallSource: controlipctest.SourceOfToken,
				CrossWorker: &fakeCrossWorker{respErr: fmt.Errorf("cross-worker stream: %w",
					&channelwire.RPCError{Code: int32(codes.NotFound), Message: "no such agent"})},
			},
			target: "B",
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			err := tc.router.StreamInner(context.Background(), controlipc.TokenInfo{},
				"worker."+leapmuxv1connect.WorkerWatchServiceWatchEventsProcedure, []byte("{}"), tc.target, "",
				func(*leapmuxv1.InnerStreamMessage) error { return nil })

			var connectErr *connect.Error
			require.ErrorAs(t, err, &connectErr)
			assert.Equal(t, connect.CodeNotFound, connectErr.Code())
			assert.Equal(t, "no such agent", connectErr.Message())
			var rpcErr *channelwire.RPCError
			assert.ErrorAs(t, err, &rpcErr, "the in-band error stays the cause")
		})
	}
}

// funcDispatcher runs its own function as the local dispatcher.
type funcDispatcher func(ctx context.Context, caller channel.Caller, req *leapmuxv1.InnerRpcRequest, w channel.ResponseWriter)

func (f funcDispatcher) DispatchWith(ctx context.Context, caller channel.Caller, req *leapmuxv1.InnerRpcRequest, w channel.ResponseWriter) {
	f(ctx, caller, req, w)
}

// The router keys a live stream's entry by its client request id. StreamInner
// removes the entry when it returns, so the map holds only live streams.
func TestRouterRemovesTheStreamEntryWhenTheStreamEnds(t *testing.T) {
	r := &controlipc.Router{WorkerID: "A", UserID: userid.MustNew("u")}
	var registeredDuringDispatch bool
	r.LocalDispatcher = funcDispatcher(func(_ context.Context, _ channel.Caller, _ *leapmuxv1.InnerRpcRequest, w channel.ResponseWriter) {
		_, registeredDuringDispatch = r.StreamCancellers.Load("req-ends")
		_ = w.SendResponse(&leapmuxv1.InnerRpcResponse{})
	})

	require.NoError(t, r.StreamInner(context.Background(), controlipc.TokenInfo{},
		"worker."+leapmuxv1connect.WorkerWatchServiceWatchEventsProcedure, nil, "", "req-ends",
		func(*leapmuxv1.InnerStreamMessage) error { return nil }))

	assert.True(t, registeredDuringDispatch, "the stream holds its entry while it runs")
	_, registered := r.StreamCancellers.Load("req-ends")
	assert.False(t, registered, "the ended stream leaves no entry behind")
}

// The cleanup runs in a defer, so a handler that panics leaves no entry
// behind either: no entry can outlive its stream, and none needs a sweep.
func TestRouterRemovesTheStreamEntryWhenTheHandlerPanics(t *testing.T) {
	r := &controlipc.Router{WorkerID: "A", UserID: userid.MustNew("u")}
	var registeredDuringDispatch bool
	r.LocalDispatcher = funcDispatcher(func(context.Context, channel.Caller, *leapmuxv1.InnerRpcRequest, channel.ResponseWriter) {
		_, registeredDuringDispatch = r.StreamCancellers.Load("req-panic")
		panic("handler bug")
	})

	recovered := func() (value any) {
		defer func() { value = recover() }()
		_ = r.StreamInner(context.Background(), controlipc.TokenInfo{},
			"worker."+leapmuxv1connect.WorkerWatchServiceWatchEventsProcedure, nil, "", "req-panic",
			func(*leapmuxv1.InnerStreamMessage) error { return nil })
		return nil
	}()

	require.Equal(t, "handler bug", recovered, "the handler's panic reaches the caller")
	assert.True(t, registeredDuringDispatch, "the stream holds its entry while it runs")
	_, registered := r.StreamCancellers.Load("req-panic")
	assert.False(t, registered, "the deferred cleanup removes the entry of a panicking stream")
}

// A cancel retires the stream. It removes the entry at once, before the stream
// returns, so a revision that arrives later finds no stream and reaches no
// controller.
func TestRouter_UpdateStreamCancel_RemovesTheEntryAtOnce(t *testing.T) {
	ctrl := &recordingStreamController{}
	ready := make(chan struct{})
	r := &controlipc.Router{
		WorkerID: "A", UserID: userid.MustNew("u"),
		LocalDispatcher: &ctrlStreamDispatcher{ctrl: ctrl, ready: ready},
	}
	done := make(chan error, 1)
	go func() {
		done <- r.StreamInner(context.Background(), controlipc.TokenInfo{},
			"worker."+leapmuxv1connect.WorkerWatchServiceWatchEventsProcedure, []byte("{}"), "A", "req-cancel-payload",
			func(*leapmuxv1.InnerStreamMessage) error { return nil })
	}()
	<-ready

	require.NoError(t, cancelStream(r, "req-cancel-payload"))
	_, registered := r.StreamCancellers.Load("req-cancel-payload")
	assert.False(t, registered, "the cancel removes the entry before the stream returns")
	require.NoError(t, reviseStream(r, "req-cancel-payload", []byte("late revision")),
		"a revision for a retired stream is a quiet no-op")

	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(30 * time.Second):
		t.Fatal("the cancelled stream did not return")
	}
	ctrl.mu.Lock()
	defer ctrl.mu.Unlock()
	assert.True(t, ctrl.cancelled, "the cancel reaches the controller")
	assert.Empty(t, ctrl.payloads, "the late revision reaches no controller")
}

// A revision that overflows the inbox of a stream whose controller is not bound
// yet returns an error, so the client learns that its revision was lost. The
// same overflow retires the stream: the controller is never bound, and the
// stream returns.
func TestRouter_UpdateStream_OverflowReportsAnErrorAndRetiresTheStream(t *testing.T) {
	dispatcher := &cancelRaceDispatcher{
		ctrl:       &recordingStreamController{},
		registered: make(chan struct{}),
		proceed:    make(chan struct{}),
		bindResult: make(chan bool, 1),
	}
	r := &controlipc.Router{WorkerID: "A", UserID: userid.MustNew("u"), LocalDispatcher: dispatcher}
	done := make(chan error, 1)
	go func() {
		done <- r.StreamInner(context.Background(), controlipc.TokenInfo{},
			"worker."+leapmuxv1connect.WorkerWatchServiceWatchEventsProcedure, []byte("{}"), "A", "req-overflow",
			func(*leapmuxv1.InnerStreamMessage) error { return nil })
	}()
	<-dispatcher.registered

	// The inbox limit belongs to the channel package, so the loop finds it
	// instead of restating it. The cap only keeps a broken limit from spinning.
	var overflow error
	for range 10_000 {
		if overflow = reviseStream(r, "req-overflow", []byte("revision")); overflow != nil {
			break
		}
	}
	require.ErrorIs(t, overflow, channel.ErrStreamInboxFull)
	assert.Equal(t, connect.CodeResourceExhausted, connect.CodeOf(overflow), "the caller reads the overflow as ResourceExhausted")

	close(dispatcher.proceed)
	assert.False(t, <-dispatcher.bindResult, "an overflowed stream refuses its controller")
	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(30 * time.Second):
		t.Fatal("the overflowed stream did not return")
	}
	_, registered := r.StreamCancellers.Load("req-overflow")
	assert.False(t, registered, "the retired stream leaves no entry behind")
}

// A local unary handler reports its failure in-band: CallInner succeeds at the
// transport level and returns a response whose error field carries the code
// and the message. A handler that answers nothing gives an empty success.
func TestRouter_CallInner_LocalFailureStaysInBand(t *testing.T) {
	for _, tc := range []struct {
		name        string
		reply       func(w channel.ResponseWriter)
		wantError   *leapmuxv1.RpcError
		wantPayload []byte
	}{
		{
			name:      "an error the handler sends",
			reply:     func(w channel.ResponseWriter) { _ = w.SendError(5, "not found") },
			wantError: &leapmuxv1.RpcError{Code: 5, Message: "not found"},
		},
		{
			name:      "a response that carries an error",
			reply:     func(w channel.ResponseWriter) { _ = w.SendResponse(channelwire.NewErrorResponse(9, "refused")) },
			wantError: &leapmuxv1.RpcError{Code: 9, Message: "refused"},
		},
		{
			name: "an error after a response",
			reply: func(w channel.ResponseWriter) {
				_ = w.SendResponse(channelwire.NewPayloadResponse([]byte("partial")))
				_ = w.SendError(13, "failed late")
			},
			wantError: &leapmuxv1.RpcError{Code: 13, Message: "failed late"},
		},
		{
			name:  "no reply",
			reply: func(channel.ResponseWriter) {},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := &controlipc.Router{WorkerID: "A", UserID: userid.MustNew("u")}
			r.LocalDispatcher = funcDispatcher(func(_ context.Context, _ channel.Caller, _ *leapmuxv1.InnerRpcRequest, w channel.ResponseWriter) {
				tc.reply(w)
			})

			resp, err := r.CallInner(context.Background(), controlipc.TokenInfo{},
				"worker."+leapmuxv1connect.WorkerAgentServiceListAgentsProcedure, nil, "")
			require.NoError(t, err, "an in-band failure is not a transport error")
			require.NotNil(t, resp)
			if tc.wantError == nil {
				assert.Nil(t, resp.GetError())
			} else {
				require.NotNil(t, resp.GetError())
				assert.Equal(t, tc.wantError.GetCode(), resp.GetError().GetCode())
				assert.Equal(t, tc.wantError.GetMessage(), resp.GetError().GetMessage())
			}
			assert.Equal(t, tc.wantPayload, resp.GetPayload())
		})
	}
}

// framesCrossWorker plays a sibling worker's stream: it hands each frame to the
// router and then returns err, as crossworker.Client.StreamInner does.
type framesCrossWorker struct {
	frames []*leapmuxv1.InnerStreamMessage
	err    error
}

func (*framesCrossWorker) CallInner(context.Context, string, userid.UserID, *leapmuxv1.InnerRpcRequest) ([]byte, error) {
	return nil, errors.New("framesCrossWorker serves streams only")
}

func (f *framesCrossWorker) StreamInner(_ context.Context, _ string, _ userid.UserID, _ *leapmuxv1.InnerRpcRequest, onMsg func(*leapmuxv1.InnerStreamMessage) error, _ func(channel.StreamController)) error {
	for _, frame := range f.frames {
		if err := onMsg(frame); err != nil {
			if f.err != nil {
				return f.err
			}
			return err
		}
	}
	return f.err
}

// A sibling worker's frames reach the client unchanged, an error frame
// included: its code and message, and its End, are what the client reads to
// stop.
func TestRouter_StreamInner_CrossWorkerForwardsEachFrameUnchanged(t *testing.T) {
	data := &leapmuxv1.InnerStreamMessage{Payload: []byte("event")}
	failure := channelwire.NewStreamError(7, "denied")
	streamErr := errors.New("stream error (code 7): denied")
	r := &controlipc.Router{
		WorkerID: "A", UserID: userid.MustNew("u"),
		CallSource:  controlipctest.SourceOfToken,
		CrossWorker: &framesCrossWorker{frames: []*leapmuxv1.InnerStreamMessage{data, failure}, err: streamErr},
	}

	var got []*leapmuxv1.InnerStreamMessage
	err := r.StreamInner(context.Background(), controlipc.TokenInfo{},
		"worker."+leapmuxv1connect.WorkerWatchServiceWatchEventsProcedure, nil, "B", "",
		func(msg *leapmuxv1.InnerStreamMessage) error {
			got = append(got, msg)
			return nil
		})

	require.ErrorIs(t, err, streamErr, "the sibling's own error is what the stream returns")
	require.Len(t, got, 2)
	assert.Same(t, data, got[0])
	assert.Same(t, failure, got[1], "the error frame is forwarded as it is, not rebuilt")
	require.NotNil(t, got[1].GetError())
	assert.Equal(t, int32(7), got[1].GetError().GetCode())
	assert.Equal(t, "denied", got[1].GetError().GetMessage())
	assert.True(t, got[1].GetEnd())
}

// fakeHubStreamer plays the hub: it records the call and hands each payload to
// the router.
type fakeHubStreamer struct {
	payloads [][]byte
	// err ends the stream after the payloads.
	err          error
	gotUserID    userid.UserID
	gotProcedure string
	gotPayload   []byte
}

func (f *fakeHubStreamer) StreamHub(_ context.Context, userID userid.UserID, procedure string, payload []byte, onPayload func([]byte) error) error {
	f.gotUserID, f.gotProcedure, f.gotPayload = userID, procedure, payload
	for _, p := range f.payloads {
		if err := onPayload(p); err != nil {
			return err
		}
	}
	return f.err
}

// A hub stream carries only payloads. The router wraps each one in a stream
// frame with no End and no error, and a frame that the client cannot take stops
// the stream with the client's error.
func TestRouter_StreamInner_HubNamespaceWrapsEachPayload(t *testing.T) {
	t.Run("each payload becomes one frame", func(t *testing.T) {
		hub := &fakeHubStreamer{payloads: [][]byte{[]byte("a"), []byte("b")}}
		r := &controlipc.Router{UserID: userid.MustNew("user-1"), HubStreams: hub}

		var got []*leapmuxv1.InnerStreamMessage
		require.NoError(t, r.StreamInner(context.Background(), controlipc.TokenInfo{},
			"hub."+hubrpc.WatchUserStream, []byte("request"), "", "",
			func(msg *leapmuxv1.InnerStreamMessage) error {
				got = append(got, msg)
				return nil
			}))

		require.Len(t, got, 2)
		for i, want := range []string{"a", "b"} {
			assert.Equal(t, want, string(got[i].GetPayload()))
			assert.False(t, got[i].GetEnd(), "a hub payload does not end the stream")
			assert.Nil(t, got[i].GetError())
		}
		assert.Equal(t, hubrpc.WatchUserStream, hub.gotProcedure, "the hub receives the stream's address without its namespace")
		assert.Equal(t, []byte("request"), hub.gotPayload)
		assert.Equal(t, "user-1", hub.gotUserID.String(), "the hub call runs as the router's user")
	})

	t.Run("a delivery failure stops the stream", func(t *testing.T) {
		hub := &fakeHubStreamer{payloads: [][]byte{[]byte("a"), []byte("b")}}
		r := &controlipc.Router{UserID: userid.MustNew("user-1"), HubStreams: hub}
		sendErr := errors.New("client went away")

		calls := 0
		err := r.StreamInner(context.Background(), controlipc.TokenInfo{}, "hub."+hubrpc.WatchUserStream, nil, "", "",
			func(*leapmuxv1.InnerStreamMessage) error {
				calls++
				return sendErr
			})

		require.ErrorIs(t, err, sendErr)
		assert.Equal(t, 1, calls, "no payload follows a failed delivery")
	})

	// The hub stream relays a failure as the unary hub path does: a hub code
	// stays, and a plain error becomes internal with its own message, never
	// an unknown code with the message lost.
	t.Run("a plain hub failure keeps its message", func(t *testing.T) {
		failure := errors.New("dial the hub: connection refused")
		hub := &fakeHubStreamer{err: failure}
		r := &controlipc.Router{UserID: userid.MustNew("user-1"), HubStreams: hub}
		err := r.StreamInner(context.Background(), controlipc.TokenInfo{}, "hub."+hubrpc.WatchUserStream, nil, "", "",
			func(*leapmuxv1.InnerStreamMessage) error { return nil })
		require.ErrorIs(t, err, failure)
		assert.Equal(t, connect.CodeInternal, connect.CodeOf(err))
		var connectErr *connect.Error
		require.ErrorAs(t, err, &connectErr)
		assert.Equal(t, "dial the hub: connection refused", connectErr.Message())
	})

	t.Run("a hub code stays", func(t *testing.T) {
		hub := &fakeHubStreamer{err: connect.NewError(connect.CodePermissionDenied, "no workspace access")}
		r := &controlipc.Router{UserID: userid.MustNew("user-1"), HubStreams: hub}
		err := r.StreamInner(context.Background(), controlipc.TokenInfo{}, "hub."+hubrpc.WatchUserStream, nil, "", "",
			func(*leapmuxv1.InnerStreamMessage) error { return nil })
		assert.Equal(t, connect.CodePermissionDenied, connect.CodeOf(err))
		var connectErr *connect.Error
		require.ErrorAs(t, err, &connectErr)
		assert.Equal(t, "no workspace access", connectErr.Message(), "the relay does not repeat the code in the message")
	})

	t.Run("a router with no hub streamer refuses", func(t *testing.T) {
		r := &controlipc.Router{UserID: userid.MustNew("user-1")}
		err := r.StreamInner(context.Background(), controlipc.TokenInfo{}, "hub."+hubrpc.WatchUserStream, nil, "", "",
			func(*leapmuxv1.InnerStreamMessage) error { return nil })
		require.Error(t, err)
		assert.Equal(t, connect.CodeUnimplemented, connect.CodeOf(err))
	})
}

func TestRouter_StreamInner_EmptyClientReqIDAllowsBinding(t *testing.T) {
	t.Run("cross-worker stream does not cancel controller on empty client_request_id", func(t *testing.T) {
		ctrl := &recordingStreamController{}
		hold := make(chan struct{})
		cross := &fakeCrossWorker{bindCtrl: ctrl, hold: hold}
		r := &controlipc.Router{
			WorkerID: "A", UserID: userid.MustNew("u"),
			CallSource:  controlipctest.SourceOfToken,
			CrossWorker: cross,
		}
		done := make(chan error, 1)
		go func() {
			done <- r.StreamInner(context.Background(), controlipc.TokenInfo{},
				"worker."+leapmuxv1connect.WorkerWatchServiceWatchEventsProcedure, []byte("{}"), "B", "",
				func(*leapmuxv1.InnerStreamMessage) error { return nil })
		}()
		testutil.RequireEventually(t, func() bool {
			cross.mu.Lock()
			defer cross.mu.Unlock()
			return cross.calls == 1
		})
		// While the stream is still open (hold not closed), ctrl must not be cancelled.
		ctrl.mu.Lock()
		cancelledWhileOpen := ctrl.cancelled
		ctrl.mu.Unlock()
		assert.False(t, cancelledWhileOpen, "controller must not be cancelled while stream is open with empty client_request_id")
		close(hold)
		require.NoError(t, <-done)
	})

	t.Run("local stream BindStream succeeds with empty client_request_id", func(t *testing.T) {
		bound := make(chan bool, 1)
		local := &funcLocalDispatcher{
			fn: func(_ context.Context, _ channel.Caller, _ *leapmuxv1.InnerRpcRequest, w channel.ResponseWriter) {
				release, ok := w.BindStream(&recordingStreamController{})
				bound <- ok
				if ok {
					release()
				}
				_ = w.SendStream(context.Background(), &leapmuxv1.InnerStreamMessage{End: true})
			},
		}
		r := &controlipc.Router{
			WorkerID: "A", UserID: userid.MustNew("u"),
			LocalDispatcher: local,
		}
		err := r.StreamInner(context.Background(), controlipc.TokenInfo{},
			"worker."+leapmuxv1connect.WorkerWatchServiceWatchEventsProcedure, []byte("{}"), "A", "",
			func(*leapmuxv1.InnerStreamMessage) error { return nil })
		require.NoError(t, err)
		assert.True(t, <-bound, "BindStream must succeed even when client_request_id is empty")
	})
}

type funcLocalDispatcher struct {
	fn func(ctx context.Context, caller channel.Caller, req *leapmuxv1.InnerRpcRequest, w channel.ResponseWriter)
}

func (f *funcLocalDispatcher) DispatchWith(ctx context.Context, caller channel.Caller, req *leapmuxv1.InnerRpcRequest, w channel.ResponseWriter) {
	f.fn(ctx, caller, req, w)
}

func TestRouter_StreamInner_LocalNonEndSendErrorSettlesImmediately(t *testing.T) {
	sendErr := errors.New("client socket broken")
	local := &funcLocalDispatcher{
		fn: func(_ context.Context, _ channel.Caller, _ *leapmuxv1.InnerRpcRequest, w channel.ResponseWriter) {
			_ = w.SendStream(context.Background(), &leapmuxv1.InnerStreamMessage{Payload: []byte("chunk")})
			// Handler returns without sending End when SendStream fails.
		},
	}
	r := &controlipc.Router{
		WorkerID: "A", UserID: userid.MustNew("u"),
		LocalDispatcher: local,
	}
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	err := r.StreamInner(ctx, controlipc.TokenInfo{},
		"worker."+leapmuxv1connect.WorkerWatchServiceWatchEventsProcedure, []byte("{}"), "A", "req-err",
		func(*leapmuxv1.InnerStreamMessage) error { return sendErr })
	require.ErrorIs(t, err, sendErr, "non-End onMsg error must settle streamLocal immediately")
}

func TestRouter_StreamInner_CrossWorkerPlainErrorNormalizedToInternal(t *testing.T) {
	transportErr := errors.New("dial sibling: connection refused")
	r := &controlipc.Router{
		WorkerID: "A", UserID: userid.MustNew("u"),
		CallSource:  controlipctest.SourceOfToken,
		CrossWorker: &fakeCrossWorker{respErr: transportErr},
	}
	err := r.StreamInner(context.Background(), controlipc.TokenInfo{},
		"worker."+leapmuxv1connect.WorkerWatchServiceWatchEventsProcedure, []byte("{}"), "B", "req-xerr",
		func(*leapmuxv1.InnerStreamMessage) error { return nil })
	require.ErrorIs(t, err, transportErr)
	assert.Equal(t, connect.CodeInternal, connect.CodeOf(err))
}

func TestRouter_StreamInner_CrossWorkerPropagatesOnMsgError(t *testing.T) {
	sendErr := errors.New("local stream closed")
	r := &controlipc.Router{
		WorkerID: "A", UserID: userid.MustNew("u"),
		CallSource: controlipctest.SourceOfToken,
		CrossWorker: &framesCrossWorker{
			frames: []*leapmuxv1.InnerStreamMessage{
				{Payload: []byte("one")},
				{Payload: []byte("two"), End: true},
			},
		},
	}
	var seen int
	err := r.StreamInner(context.Background(), controlipc.TokenInfo{},
		"worker."+leapmuxv1connect.WorkerWatchServiceWatchEventsProcedure, nil, "B", "req-xsend",
		func(*leapmuxv1.InnerStreamMessage) error {
			seen++
			return sendErr
		})
	require.ErrorIs(t, err, sendErr)
	assert.Equal(t, 1, seen)
}

func TestRouter_CallInner_LocalCallerCeilingDeniesWorkerAdmin(t *testing.T) {
	cases := []struct {
		name string
		info controlipc.TokenInfo
	}{
		{
			name: "tab token",
			info: controlipc.TokenInfo{
				UserID:   userid.MustNew("user-1"),
				WorkerID: "worker-A",
				TabID:    "agent-1",
				TabType:  leapmuxv1.TabType_TAB_TYPE_AGENT,
			},
		},
		{
			name: "quake terminal token",
			info: controlipc.TokenInfo{
				UserID:   userid.MustNew("user-1"),
				WorkerID: "worker-A",
				TabID:    "",
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dispatcher := &fakeLocalDispatcher{respPayload: []byte("ok")}
			r := &controlipc.Router{
				WorkerID:        "worker-A",
				UserID:          userid.MustNew("user-1"),
				LocalDispatcher: dispatcher,
			}
			_, err := r.CallInner(context.Background(), tc.info,
				"worker."+leapmuxv1connect.SshHostServiceListSshHostsProcedure, nil, "worker-A")
			require.NoError(t, err)
			assert.True(t, dispatcher.gotCaller.Allows(leapmuxv1.Scope_SCOPE_WORKER_READ),
				"local IPC caller must retain SCOPE_WORKER_READ")
			assert.False(t, dispatcher.gotCaller.Allows(leapmuxv1.Scope_SCOPE_WORKER_ADMIN),
				"local IPC caller must not carry SCOPE_WORKER_ADMIN")
			assert.Equal(t, tc.info.TabID, dispatcher.gotCaller.SourceTabID)
		})
	}
}
