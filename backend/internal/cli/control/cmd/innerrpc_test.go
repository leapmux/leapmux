package cmd

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"

	"github.com/leapmux/leapmux/channelwire"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/hubtransport/hubtransporttest"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/cli/control"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/channel"
	"github.com/leapmux/leapmux/tunnel"
)

// The error preserves its code and cause for callers that combine operation results.
func TestCodedRPCError_PreservesCodeAndCause(t *testing.T) {
	t.Parallel()
	cause := errors.New("network unreachable")
	e := &codedRPCError{Code: stageChannelOpenFailed, Cause: cause}

	assert.Equal(t, cause.Error(), e.Error())
	assert.Equal(t, stageChannelOpenFailed, e.Code)
	assert.Same(t, cause, e.Unwrap())
}

// errors.As finds the coded error through an additional wrapper.
func TestCodedRPCError_ErrorsAsUnwrapsThroughChain(t *testing.T) {
	t.Parallel()
	inner := &codedRPCError{Code: stageRPCFailed, Cause: errors.New("boom")}
	wrapped := fmt.Errorf("context: %w", inner)

	var found *codedRPCError
	require.True(t, errors.As(wrapped, &found))
	assert.Equal(t, stageRPCFailed, found.Code)
}

// errors.Is finds the original cause through the coded error.
func TestCodedRPCError_ErrorsIsThroughChain(t *testing.T) {
	t.Parallel()
	cause := errors.New("not found")
	e := &codedRPCError{Code: stageRPCError, Cause: cause}

	assert.True(t, errors.Is(e, cause), "errors.Is should descend into Cause")
}

// Formatting an absent cause must preserve the code without a nil dereference.
func TestCodedRPCError_NilCauseUsesCode(t *testing.T) {
	cases := []struct {
		name string
		code rpcStage
		want string
	}{
		{name: "code only", code: stageRPCFailed, want: "rpc_failed"},
		{name: "zero value", code: 0, want: "rpcStage(0)"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e := &codedRPCError{Code: tc.code}
			var message string
			require.NotPanics(t, func() { message = e.Error() })
			assert.Equal(t, tc.want, message)
			assert.Nil(t, e.Unwrap())

			wrapped := fmt.Errorf("context: %w", e)
			assert.Equal(t, "context: "+tc.want, wrapped.Error())
			var found *codedRPCError
			require.True(t, errors.As(wrapped, &found))
			assert.Same(t, e, found)
		})
	}
}

// Each stage keeps its word: an error with no cause prints it as its message,
// and so does its error envelope.
func TestRPCStage_String(t *testing.T) {
	for _, tc := range []struct {
		stage rpcStage
		want  string
	}{
		{stageInvalidRequest, "invalid_request"},
		{stageMarshalFailed, "marshal_failed"},
		{stageUnmarshalFailed, "unmarshal_failed"},
		{stageChannelOpenFailed, "channel_open_failed"},
		{stageRPCError, "rpc_error"},
		{stageRPCFailed, "rpc_failed"},
		{stageRPCFailed + 1, "rpcStage(7)"},
		{-1, "rpcStage(-1)"},
	} {
		assert.Equal(t, tc.want, tc.stage.String())
	}
	assert.Equal(t, "rpc_failed", cli.FromError(&codedRPCError{Code: stageRPCFailed}).Message,
		"the envelope of an error with no cause states the word of its stage")
}

// codedRPCError reports each stage of an inner call with the code of the
// error envelope: a channel that does not open is an offline worker, unless
// the hub refused the caller, and a refusal that the worker answered keeps
// the worker's code.
func TestCodedRPCError_CLIError(t *testing.T) {
	cases := []struct {
		name string
		err  error
		code cli.Code
	}{
		{"channel open failed", &codedRPCError{Code: stageChannelOpenFailed, Cause: errors.New("worker unreachable")}, cli.CodeWorkerOffline},
		{"channel open with no cause", &codedRPCError{Code: stageChannelOpenFailed}, cli.CodeWorkerOffline},
		{"wrapped channel open", fmt.Errorf("context: %w", &codedRPCError{Code: stageChannelOpenFailed}), cli.CodeWorkerOffline},
		{"channel open refused by the hub", &codedRPCError{Code: stageChannelOpenFailed, Cause: connect.NewError(connect.CodePermissionDenied, "not yours")}, cli.CodePermissionDenied},
		{"channel open with a rejected credential", &codedRPCError{Code: stageChannelOpenFailed, Cause: control.BearerRenewalError(control.ErrCredentialRejected)}, cli.CodeNotLoggedIn},
		{"channel open to an unknown worker", &codedRPCError{Code: stageChannelOpenFailed, Cause: connect.NewError(connect.CodeNotFound, "no worker")}, cli.CodeNotFound},
		{"hub does not implement channel open", &codedRPCError{Code: stageChannelOpenFailed, Cause: connect.NewError(connect.CodeUnimplemented, "no channel open method")}, cli.CodeVersionMismatch},
		{"hub rejects channel arguments", &codedRPCError{Code: stageChannelOpenFailed, Cause: connect.NewError(connect.CodeInvalidArgument, "invalid channel request")}, cli.CodeInvalidArgument},
		{"worker refusal", &codedRPCError{Code: stageRPCError, Cause: connect.NewError(connect.CodeNotFound, "no such agent")}, cli.CodeNotFound},
		{"failed call", &codedRPCError{Code: stageRPCFailed, Cause: errors.New("channel closed")}, cli.CodeInternal},
		{"marshal failure", &codedRPCError{Code: stageMarshalFailed, Cause: errors.New("bad")}, cli.CodeInternal},
		{"usage", &codedRPCError{Code: stageInvalidRequest, Cause: errors.New("worker_id is required")}, cli.CodeUsage},
		{"code with no cause", &codedRPCError{Code: stageRPCFailed}, cli.CodeInternal},
		{"uncoded error", errors.New("request failed"), cli.CodeInternal},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var got *cli.Error
			require.NotPanics(t, func() { got = cli.FromError(tc.err) })
			assert.Equal(t, tc.code, got.Code)
			assert.NotEmpty(t, got.Message)
		})
	}
	offline := cli.FromError(&codedRPCError{Code: stageChannelOpenFailed, Cause: errors.New("x")})
	assert.True(t, offline.Retryable(), "an offline worker can come back")
	assert.NotEmpty(t, offline.Hints)
}

type staticHintErr struct {
	cause error
	hints []string
}

func (e *staticHintErr) Error() string      { return e.cause.Error() }
func (e *staticHintErr) Unwrap() error      { return e.cause }
func (e *staticHintErr) CLIHints() []string { return e.hints }

func TestCodedRPCError_CLIError_NonConnectCausesAndNoDuplicateHints(t *testing.T) {
	t.Parallel()
	t.Run("context.Canceled is not misclassified as worker_offline", func(t *testing.T) {
		got := cli.FromError(&codedRPCError{Code: stageChannelOpenFailed, Cause: context.Canceled})
		assert.Equal(t, cli.CodeInternal, got.Code)
		assert.False(t, got.Retryable())
	})

	t.Run("context.DeadlineExceeded is unavailable not worker_offline", func(t *testing.T) {
		got := cli.FromError(&codedRPCError{Code: stageChannelOpenFailed, Cause: context.DeadlineExceeded})
		assert.Equal(t, cli.CodeUnavailable, got.Code)
	})

	t.Run("ErrNotLoggedIn is not misclassified as worker_offline", func(t *testing.T) {
		got := cli.FromError(&codedRPCError{Code: stageChannelOpenFailed, Cause: fmt.Errorf("load creds: %w", cli.ErrNotLoggedIn)})
		assert.Equal(t, cli.CodeNotLoggedIn, got.Code)
		assert.False(t, got.Retryable())
	})

	t.Run("inner HintProvider hints are attached once", func(t *testing.T) {
		cause := &staticHintErr{
			cause: connect.NewError(connect.CodePermissionDenied, "denied"),
			hints: []string{"check workspace access"},
		}
		got := cli.FromError(&codedRPCError{Code: stageChannelOpenFailed, Cause: cause})
		assert.Equal(t, cli.CodePermissionDenied, got.Code)
		assert.Equal(t, []string{"check workspace access"}, got.Hints)
	})
}

type countingRefuseChannelHub struct {
	leapmuxv1connect.UnimplementedChannelServiceHandler
	attempts atomic.Int32
	err      error
}

func (h *countingRefuseChannelHub) GetWorkerHandshakeParams(context.Context, *leapmuxv1.GetWorkerHandshakeParamsRequest) (*leapmuxv1.GetWorkerHandshakeParamsResponse, error) {
	h.attempts.Add(1)
	return nil, h.err
}

func TestWithBestEffortWorkerChannel_OpensOnceOnFailure(t *testing.T) {
	isolateCLIEnv(t)
	chHub := &countingRefuseChannelHub{
		err: connect.NewError(connect.CodeUnavailable, "worker offline"),
	}
	server := connect.NewServer()
	leapmuxv1connect.RegisterChannelServiceHandler(server, chHub)
	mux := http.NewServeMux()
	connecthttp.Mount(mux, server)
	srv := hubtransporttest.NewServer(t, mux)
	c, err := control.NewClientOrAnonymous(srv.URL)
	require.NoError(t, err)

	var firstErr, secondErr error
	err = withBestEffortWorkerChannel(t.Context(), c, "worker-A", func(w workerCall) error {
		firstErr = w.Call(t.Context(), leapmuxv1connect.WorkerTabServiceCloseTabProcedure, &leapmuxv1.CloseTabRequest{}, nil)
		secondErr = w.Call(t.Context(), leapmuxv1connect.WorkerTabServiceCloseTabProcedure, &leapmuxv1.CloseTabRequest{}, nil)
		return nil
	})
	require.NoError(t, err)
	require.Error(t, firstErr)
	require.Error(t, secondErr)
	assert.True(t, isWorkerUnreachable(firstErr))
	assert.True(t, isWorkerUnreachable(secondErr))
	assert.EqualValues(t, 1, chHub.attempts.Load(), "failed channel open must not be retried per Call")
}

// inBandError reports an in-band error as a Connect error with the worker's
// code: cli.FromError, isWorkerUnreachable and the other predicates test
// connect.CodeOf, and the operator reads the code in the printed message. The
// mapping from a google.rpc.Code to a Connect code is RPCError.ConnectError's,
// which the channelwire tests pin value by value.
func TestInBandError_KeepsTheWorkersCode(t *testing.T) {
	for name, err := range map[string]error{
		"as returned":  channelwire.ErrorOf(&leapmuxv1.RpcError{Code: int32(codes.NotFound), Message: "worker said no"}),
		"when wrapped": fmt.Errorf("call: %w", channelwire.ErrorOf(&leapmuxv1.RpcError{Code: int32(codes.NotFound), Message: "worker said no"})),
	} {
		t.Run(name, func(t *testing.T) {
			reported := inBandError(err)
			var connectErr *connect.Error
			require.ErrorAs(t, reported, &connectErr)
			assert.Equal(t, connect.CodeNotFound, connectErr.Code())
			assert.Equal(t, "worker said no", connectErr.Message())
			assert.Equal(t, "not_found: worker said no", reported.Error(), "the operator reads the worker's code")
			var rpcErr *channelwire.RPCError
			assert.ErrorAs(t, reported, &rpcErr, "the in-band error stays the cause")
		})
	}
}

// An error that holds no in-band error is the call failing, not the worker
// answering, so inBandError leaves it as it is.
func TestInBandError_ReturnsAnyOtherErrorUnchanged(t *testing.T) {
	t.Parallel()
	plain := errors.New("channel closed")
	assert.Same(t, plain, inBandError(plain))
	refused := connect.NewError(connect.CodeUnavailable, "hub unavailable")
	assert.Same(t, refused, inBandError(refused))
}

// A worker refusal reaches the operator with one code, whichever transport
// carried it. The E2EE channel returns the worker's in-band error as a
// *channelwire.RPCError; it must classify as rpc_error with the worker's code,
// as the local-IPC path classifies the same refusal.
func TestChannelRPCError_KeepsTheWorkersRefusal(t *testing.T) {
	err := channelRPCError(fmt.Errorf("call: %w", &channelwire.RPCError{Code: int32(codes.NotFound), Message: "no such agent"}))
	assert.Equal(t, stageRPCError, err.Code)
	assert.Equal(t, connect.CodeNotFound, connect.CodeOf(err))
	assert.Equal(t, "not_found: no such agent", err.Cause.Error())
}

// A response that the tunnel channel on this side rejects reaches CallRPC as the
// same type as a worker's refusal, so it reads as rpc_error too, and the
// operator tells the two apart by the code in the message.
func TestChannelRPCError_ReportsAResponseThatTheChannelRejected(t *testing.T) {
	t.Parallel()
	err := channelRPCError(&channelwire.RPCError{Code: int32(codes.ResourceExhausted), Message: "message too large"})
	assert.Equal(t, stageRPCError, err.Code)
	assert.Equal(t, connect.CodeResourceExhausted, connect.CodeOf(err))
	assert.Equal(t, "resource_exhausted: message too large", err.Error())
	assert.False(t, isWorkerUnreachable(err), "a rejected response came from a reachable worker")
}

// Any other failure of the call is the call failing, not the worker refusing.
func TestChannelRPCError_ReportsAFailedCall(t *testing.T) {
	cause := errors.New("channel closed")
	err := channelRPCError(cause)
	assert.Equal(t, stageRPCFailed, err.Code)
	assert.ErrorIs(t, err, cause)
}

// An in-band error whose code states no failure (OK, 0) is still a failure,
// reported as Unknown. No predicate reads Unknown as a specific failure, so it
// can neither read as `not_found` nor allow the CRDT-only fallback.
func TestInBandError_ZeroCodeIsUnknown(t *testing.T) {
	err := inBandError(channelwire.ErrorOf(&leapmuxv1.RpcError{Message: "worker said no"}))
	assert.Equal(t, connect.CodeUnknown, connect.CodeOf(err))
	assert.Equal(t, "unknown: worker said no", err.Error())
	assert.Equal(t, cli.CodeInternal, cli.FromError(err).Code)
	assert.False(t, isWorkerUnreachable(err))
}

// The hub's existence answer must reach the operator with its own code on
// the local-IPC transport too. Flattening the in-band error to its message
// made that code unreachable there.
func TestInBandError_KeepsTheHubsCodeInTheEnvelope(t *testing.T) {
	t.Parallel()
	for code, want := range map[codes.Code]cli.Code{
		codes.NotFound:         cli.CodeNotFound,
		codes.PermissionDenied: cli.CodePermissionDenied,
		codes.Internal:         cli.CodeInternal,
	} {
		err := inBandError(channelwire.ErrorOf(&leapmuxv1.RpcError{Code: int32(code), Message: "no such workspace"}))
		assert.Equalf(t, want, cli.FromError(err).Code, "code %s", code)
	}
}

// inBandErrorDispatcher stands in for a worker handler that refuses every
// call in-band, with one code and one message.
type inBandErrorDispatcher struct {
	code    codes.Code
	message string
}

func (d inBandErrorDispatcher) DispatchWith(_ context.Context, _ channel.Caller, _ *leapmuxv1.InnerRpcRequest, w channel.ResponseWriter) {
	_ = w.SendError(int32(d.code), d.message)
}

// A worker handler that refuses a call in-band reaches the caller over the
// real local-IPC router with its code intact, under the `rpc_error` envelope
// code. A caller that combines results can then still classify the refusal.
func TestLocalIPCCall_KeepsTheCodeOfAnInBandRefusal(t *testing.T) {
	startSpawnIPC(t, &recordingHub{}, inBandErrorDispatcher{code: codes.NotFound, message: "no such terminal"})
	c, err := control.NewClientFromEnv("")
	require.NoError(t, err)
	_, isIPC := c.(*control.WorkerIPCClient)
	require.True(t, isIPC, "the spawn harness must select the local-IPC transport")

	var resp leapmuxv1.ListAvailableShellsResponse
	err = callInnerRPC(t.Context(), c, "worker-A",
		leapmuxv1connect.WorkerTerminalServiceListAvailableShellsProcedure, &leapmuxv1.ListAvailableShellsRequest{}, &resp)
	require.Error(t, err)

	var coded *codedRPCError
	require.True(t, errors.As(err, &coded), "unexpected error type %T", err)
	assert.Equal(t, stageRPCError, coded.Code)
	assert.Equal(t, connect.CodeNotFound, connect.CodeOf(err), "the in-band code must survive the router")
	assert.Contains(t, err.Error(), "no such terminal")
	assert.False(t, isWorkerUnreachable(err), "a refusal from a reachable worker must never allow the CRDT-only fallback")

	e := cli.FromError(err)
	assert.Equal(t, cli.CodeNotFound, e.Code)
	assert.Contains(t, e.Message, "no such terminal")
}

// A worker that refuses a call with NotFound reaches the operator as one
// envelope, whichever transport carried the call: the same code and the same
// message, over the E2EE channel and over local IPC alike.
//
// The local-IPC half runs through the real control-IPC router. The E2EE half
// starts at the error that tunnel.Channel.CallRPC returns for the worker's
// in-band answer, channelwire.ErrorOf of its RpcError: a CLI test cannot stand
// up a Noise session to a worker, and the tunnel tests pin that CallRPC
// returns exactly that error.
func TestWorkerRefusal_EmitsOneEnvelopeOnBothTransports(t *testing.T) {
	const message = "no such terminal"
	emitted := func(t *testing.T, err error) map[string]string {
		t.Helper()
		return failureOf(t, err).Error
	}

	// The same refusal, as CallRPC returns it, and through channelRPCError
	// as workerCall.Call reports it.
	overChannel := emitted(t, channelRPCError(channelwire.ErrorOf(&leapmuxv1.RpcError{Code: int32(codes.NotFound), Message: message})))

	startSpawnIPC(t, &recordingHub{}, inBandErrorDispatcher{code: codes.NotFound, message: message})
	c, err := control.NewClientFromEnv("")
	require.NoError(t, err)
	_, isIPC := c.(*control.WorkerIPCClient)
	require.True(t, isIPC, "the spawn harness must select the local-IPC transport")
	var resp leapmuxv1.ListAvailableShellsResponse
	ipcErr := callInnerRPC(t.Context(), c, "worker-A",
		leapmuxv1connect.WorkerTerminalServiceListAvailableShellsProcedure, &leapmuxv1.ListAvailableShellsRequest{}, &resp)
	require.Error(t, ipcErr)
	overIPC := emitted(t, ipcErr)

	assert.Equal(t, "not_found", overChannel["code"])
	assert.Equal(t, message, overChannel["message"], "the envelope states the code once, not again in the message")
	assert.Equal(t, overChannel, overIPC, "both transports emit one envelope for one refusal")
}

// withWorkerChannel gives its body a channel that lives until the body returns,
// not until ctx ends. A rollback in the body runs after ctx ended, and it needs
// the channel that carried the open. The channel closes when the body returns,
// because nothing else owns it.
func TestWithWorkerChannel_ChannelLivesUntilTheBodyReturns(t *testing.T) {
	disp := &rollbackDispatcher{}
	harness := startHubChannelHarness(t, &recordingHub{}, disp)
	c, err := control.NewClientFromEnv(harness.url)
	require.NoError(t, err)

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var shared *tunnel.Channel
	err = withWorkerChannel(ctx, c, "worker-A", func(w workerCall) error {
		shared = w.ch
		cancel()
		return w.Call(t.Context(), leapmuxv1connect.WorkerTabServiceCloseTabProcedure, &leapmuxv1.CloseTabRequest{
			Tab: &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: "agent-9"},
		}, nil)
	})
	require.NoError(t, err, "the end of ctx must not end the channel")

	_, closes := disp.recorded()
	require.Len(t, closes, 1, "the call reached the worker after ctx ended")
	assert.Equal(t, "agent-9", closes[0].GetTab().GetTabId())
	require.NotNil(t, shared)
	assert.True(t, shared.Closed(), "the channel closes when the body returns")
}

// The default deadline prevents an unresponsive hub from blocking the CLI indefinitely.
func TestRpcDeadline_HasFiniteDeadline(t *testing.T) {
	t.Parallel()
	ctx, cancel := rpcDeadline(context.Background())
	defer cancel()
	deadline, ok := ctx.Deadline()
	require.True(t, ok, "rpcDeadline must attach a deadline")
	assert.WithinDuration(t, time.Now().Add(30*time.Second), deadline, 5*time.Second)
}

// Parent cancellation must stop the child context before the default deadline.
func TestRpcDeadline_HonoursParentCancellation(t *testing.T) {
	t.Parallel()
	parent, cancelParent := context.WithCancel(context.Background())
	ctx, cancel := rpcDeadline(parent)
	defer cancel()

	cancelParent()
	select {
	case <-ctx.Done():
		// expected
	case <-time.After(time.Second):
		t.Fatal("child context did not honour parent cancellation")
	}
}

func TestPeerDispatch_HubClientWorkerIPCAndUnsupportedPeer(t *testing.T) {
	t.Run("hubCallUnary rejects unsupported peer", func(t *testing.T) {
		var out leapmuxv1.ListWorkspacesResponse
		err := hubCallUnary(t.Context(), nil, leapmuxv1connect.WorkspaceServiceListWorkspacesProcedure, &leapmuxv1.ListWorkspacesRequest{}, &out)
		require.ErrorContains(t, err, "unsupported control peer")
	})

	t.Run("withWorkerChannel handles HubClient empty workerID and unsupported peer", func(t *testing.T) {
		hubClient, err := control.NewClientOrAnonymous("https://hub.example.test")
		require.NoError(t, err)

		err = withWorkerChannel(t.Context(), hubClient, "", func(workerCall) error {
			t.Fatal("body must not run without workerID")
			return nil
		})
		require.Error(t, err)
		assert.Equal(t, cli.CodeUsage, cli.FromError(err).Code)

		err = withWorkerChannel(t.Context(), nil, "worker-A", func(workerCall) error {
			t.Fatal("body must not run for unsupported peer")
			return nil
		})
		require.ErrorContains(t, err, "unsupported control peer")
	})

	t.Run("withBestEffortWorkerChannel routes WorkerIPCClient, HubClient fallback, and rejects unsupported peer", func(t *testing.T) {
		startSpawnIPC(t, &recordingHub{}, inBandErrorDispatcher{code: codes.NotFound, message: "missing"})
		ipcPeer, err := control.NewClientFromEnv("")
		require.NoError(t, err)
		_, ok := ipcPeer.(*control.WorkerIPCClient)
		require.True(t, ok)

		var ipcBodyCalled bool
		err = withBestEffortWorkerChannel(t.Context(), ipcPeer, "worker-A", func(w workerCall) error {
			ipcBodyCalled = true
			assert.NotNil(t, w.ipc)
			assert.Nil(t, w.ch)
			return nil
		})
		require.NoError(t, err)
		assert.True(t, ipcBodyCalled)

		hubClient, err := control.NewClientOrAnonymous("https://hub.example.test")
		require.NoError(t, err)
		var hubCallErr error
		err = withBestEffortWorkerChannel(t.Context(), hubClient, "", func(w workerCall) error {
			assert.NotNil(t, w.openErr)
			assert.Nil(t, w.ipc)
			hubCallErr = w.Call(t.Context(), leapmuxv1connect.WorkerTerminalServiceListAvailableShellsProcedure, &leapmuxv1.ListAvailableShellsRequest{}, nil)
			return nil
		})
		require.NoError(t, err)
		require.Error(t, hubCallErr)
		assert.Equal(t, cli.CodeUsage, cli.FromError(hubCallErr).Code)

		err = withBestEffortWorkerChannel(t.Context(), nil, "worker-A", func(workerCall) error {
			t.Fatal("body must not run for unsupported peer")
			return nil
		})
		require.ErrorContains(t, err, "unsupported control peer")
	})

	t.Run("workerCall without channel or ipc fails with invalid_request", func(t *testing.T) {
		err := (workerCall{}).Call(t.Context(), leapmuxv1connect.WorkerTerminalServiceListAvailableShellsProcedure, &leapmuxv1.ListAvailableShellsRequest{}, nil)
		require.Error(t, err)
		assert.Equal(t, cli.CodeUsage, cli.FromError(err).Code)
	})

	t.Run("newWorkerWatchTransport validates HubClient workerID and peer type", func(t *testing.T) {
		hubClient, err := control.NewClientOrAnonymous("https://hub.example.test")
		require.NoError(t, err)
		_, err = newWorkerWatchTransport(t.Context(), hubClient, "")
		require.ErrorContains(t, err, "worker_id is required")
		assert.Equal(t, cli.CodeUsage, cli.FromError(err).Code)

		_, err = newWorkerWatchTransport(t.Context(), nil, "worker-A")
		require.ErrorContains(t, err, "unsupported control peer")

		startSpawnIPC(t, &recordingHub{}, nil)
		ipcPeer, err := control.NewClientFromEnv("")
		require.NoError(t, err)
		wt, err := newWorkerWatchTransport(t.Context(), ipcPeer, "")
		require.NoError(t, err)
		require.NotNil(t, wt)
		wt.close()
	})
}

// heldAnswerDispatcher answers every call only after release closes, so a
// test controls how long the Worker takes without sleeping.
type heldAnswerDispatcher struct {
	release <-chan struct{}
}

func (d heldAnswerDispatcher) DispatchWith(_ context.Context, _ channel.Caller, _ *leapmuxv1.InnerRpcRequest, w channel.ResponseWriter) {
	<-d.release
	writeProtoResponse(w, &leapmuxv1.ListAvailableShellsResponse{})
}

// callInnerRPC with untimedIPCLane sends the call through the tab socket's
// untimed lane, so it outlasts the http.Client.Timeout of the timed lane. The
// test caps the timed lane at 100 ms and holds the Worker's answer: the same
// call without the option fails at the cap, while the call with it, which
// started first, is still waiting, and succeeds once the Worker answers.
func TestCallInnerRPC_UntimedLaneOutlastsTheTimedLane(t *testing.T) {
	release := make(chan struct{})
	startSpawnIPC(t, &recordingHub{}, heldAnswerDispatcher{release: release})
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
	require.True(t, ok, "the spawn harness must select the local-IPC transport")
	capped := *ipc.HTTPClient
	capped.Timeout = 100 * time.Millisecond
	ipc.HTTPClient = &capped

	untimed := make(chan error, 1)
	go func() {
		var resp leapmuxv1.ListAvailableShellsResponse
		untimed <- callInnerRPC(t.Context(), ipc, "worker-A", leapmuxv1connect.WorkerTerminalServiceListAvailableShellsProcedure,
			&leapmuxv1.ListAvailableShellsRequest{}, &resp, untimedIPCLane)
	}()

	var resp leapmuxv1.ListAvailableShellsResponse
	err = callInnerRPC(t.Context(), ipc, "worker-A", leapmuxv1connect.WorkerTerminalServiceListAvailableShellsProcedure,
		&leapmuxv1.ListAvailableShellsRequest{}, &resp)
	require.Error(t, err, "the timed lane gives up at its 100 ms limit")
	assert.Equal(t, cli.CodeUnavailable, cli.FromError(err).Code, "the limit reads as a peer that did not answer in time")
	select {
	case err := <-untimed:
		t.Fatalf("the call on the untimed lane ended before the Worker answered: %v", err)
	default:
	}
	close(release)
	require.NoError(t, <-untimed)
}

func TestCallInnerRPCProcessInputUsesUntimedIPCLane(t *testing.T) {
	release := make(chan struct{})
	inputEntered := make(chan struct{})
	startSpawnIPC(t, &recordingHub{}, funcDispatcher(func(ctx context.Context, _ channel.Caller, req *leapmuxv1.InnerRpcRequest, w channel.ResponseWriter) {
		if channelwire.IsProcessInputWrite(req.GetMethod(), req.GetPayload()) {
			close(inputEntered)
		}
		select {
		case <-ctx.Done():
		case <-release:
			writeProtoResponse(w, &leapmuxv1.ExecuteProcessResponse{})
		}
	}))
	peer, err := control.NewClientFromEnv("")
	require.NoError(t, err)
	ipc, ok := peer.(*control.WorkerIPCClient)
	require.True(t, ok)
	capped := *ipc.HTTPClient
	capped.Timeout = 100 * time.Millisecond
	ipc.HTTPClient = &capped
	const method = leapmuxv1connect.WorkerDevelopmentServiceExecuteProcessProcedure
	inputDone := make(chan error, 1)
	go func() {
		inputDone <- callInnerRPC(t.Context(), ipc, "worker-A", method,
			&leapmuxv1.ExecuteProcessRequest{Id: "session", Input: []byte("data")}, &leapmuxv1.ExecuteProcessResponse{})
	}()
	testutil.Receive(t, inputEntered, "the process input request")
	// A read of the same procedure keeps the ordinary IPC timeout.
	err = callInnerRPC(t.Context(), ipc, "worker-A", method,
		&leapmuxv1.ExecuteProcessRequest{Id: "session"}, &leapmuxv1.ExecuteProcessResponse{})
	close(release)
	require.Error(t, err)
	require.Equal(t, cli.CodeUnavailable, cli.FromError(err).Code)
	require.NoError(t, <-inputDone)
}

func TestCallBulk(t *testing.T) {
	startSpawnIPC(t, &recordingHub{}, funcDispatcher(func(ctx context.Context, _ channel.Caller, _ *leapmuxv1.InnerRpcRequest, w channel.ResponseWriter) {
		select {
		case <-time.After(120 * time.Millisecond):
			writeProtoResponse(w, &leapmuxv1.ExecuteProcessResponse{})
		case <-ctx.Done():
		}
	}))
	peer, err := control.NewClientFromEnv("")
	require.NoError(t, err)
	ipc := peer.(*control.WorkerIPCClient)
	capped := *ipc.HTTPClient
	capped.Timeout = 50 * time.Millisecond
	ipc.HTTPClient = &capped
	call := workerCall{ipc: ipc, workerID: "worker-A"}
	for method, request := range map[string]proto.Message{
		leapmuxv1connect.WorkerDevelopmentServiceDownloadFilesProcedure:     &leapmuxv1.DownloadFilesRequest{Open: &leapmuxv1.TransferOptions{Path: "/source"}},
		leapmuxv1connect.WorkerDevelopmentServiceUploadFilesProcedure:       &leapmuxv1.UploadFilesRequest{Finish: true},
		leapmuxv1connect.WorkerDevelopmentServiceVerifyIntegrationProcedure: &leapmuxv1.VerifyIntegrationRequest{Action: "ready"},
	} {
		t.Run(method, func(t *testing.T) { require.NoError(t, call.Call(t.Context(), method, request, nil)) })
	}
}
