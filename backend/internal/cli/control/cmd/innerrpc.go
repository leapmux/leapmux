package cmd

import (
	"context"
	"errors"
	"fmt"
	"time"

	"connectrpc.com/connect/v2"
	"golang.org/x/sync/errgroup"
	"google.golang.org/protobuf/proto"

	"github.com/leapmux/leapmux/channelwire"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/cli/control"
	"github.com/leapmux/leapmux/tunnel"
	"github.com/leapmux/leapmux/util/version"
)

// callInnerRPC selects the transport for an inner remote procedure call (RPC).
// Hub clients open a new channel with end-to-end encryption (E2EE) to the resolved worker.
// Clients that use local interprocess communication (IPC) call CallInner on the agent's socket.
//
// Hub clients require workerID. The caller resolves it from the target first.
//
// Each option changes how this one call travels; see untimedIPCLane.
func callInnerRPC(ctx context.Context, c control.Peer, workerID, method string, in proto.Message, out proto.Message, opts ...innerRPCOption) error {
	// Validate serialization once before a malformed request can start a Noise_NK handshake.
	payload, err := proto.Marshal(in)
	if err != nil {
		return &codedRPCError{Code: stageMarshalFailed, Cause: err}
	}
	return withWorkerChannel(ctx, c, workerID, func(w workerCall) error {
		for _, apply := range opts {
			apply(&w)
		}
		return w.callPayloadWithVersion(ctx, method, payload, out)
	})
}

// innerRPCOption changes how callInnerRPC sends one call.
type innerRPCOption func(*workerCall)

// untimedIPCLane sends a call over the tab socket through the socket's
// untimed lane, WorkerIPCClient.StreamHTTPClient. The default lane,
// WorkerIPCClient.HTTPClient, has a fixed http.Client.Timeout of
// hubtransport.DefaultUnaryTimeout (60 s), and that timeout ends a call that
// legitimately lasts longer, such as `browser wait`, before the call's own
// deadline. A call on this lane ends only with its context, so the caller must
// put the deadline on the context. An E2EE channel through the hub has no such
// timeout, so the option changes nothing there.
func untimedIPCLane(w *workerCall) { w.untimedIPC = true }

// rpcStage states which stage of an inner call failed. It is a closed set, so
// a producer cannot misspell a stage and lose its classification.
type rpcStage int

const (
	// stageInvalidRequest: the call lacks what it needs, such as a worker id
	// or a transport.
	stageInvalidRequest rpcStage = iota + 1
	// stageMarshalFailed: the request did not encode.
	stageMarshalFailed
	// stageUnmarshalFailed: the response did not decode.
	stageUnmarshalFailed
	// stageChannelOpenFailed: the call could not reach the worker. The
	// channel or the stream to the worker did not open, or the tab's control
	// socket answered with a code that states so (see classifyConnectCode).
	stageChannelOpenFailed
	// stageRPCError: the worker or the hub refused the call in-band, with its
	// own code.
	stageRPCError
	// stageRPCFailed: the call failed with no in-band refusal, such as on a
	// channel that closed.
	stageRPCFailed
)

// String returns the word of the stage. An error with no cause returns the
// word as its message, and the error envelope of such an error states it.
func (s rpcStage) String() string {
	switch s {
	case stageInvalidRequest:
		return "invalid_request"
	case stageMarshalFailed:
		return "marshal_failed"
	case stageUnmarshalFailed:
		return "unmarshal_failed"
	case stageChannelOpenFailed:
		return "channel_open_failed"
	case stageRPCError:
		return "rpc_error"
	case stageRPCFailed:
		return "rpc_failed"
	}
	return fmt.Sprintf("rpcStage(%d)", int(s))
}

// codedRPCError records which stage of an inner call failed: the channel
// open, the marshaling, or the call itself. isWorkerUnreachable reads the
// stage to decide whether `tab close` may fall back to a CRDT-only close,
// and CLIError maps the stage to the code of the error envelope.
// Error returns the word of the stage when the cause is nil.
type codedRPCError struct {
	Code  rpcStage
	Cause error
}

// CLIError reports the failure in the error envelope. A channel that does
// not open means the Worker is offline, unless the hub refused the caller or
// a local cancellation, timeout, auth, or classified CLI error aborted the
// open. Returning nil lets cli.FromError classify Cause directly and attach
// any HintProvider hints once without duplication.
func (e *codedRPCError) CLIError() *cli.Error {
	switch e.Code {
	case stageChannelOpenFailed:
		if e.Cause != nil {
			if errors.Is(e.Cause, context.Canceled) ||
				errors.Is(e.Cause, context.DeadlineExceeded) ||
				errors.Is(e.Cause, cli.ErrNotLoggedIn) {
				return nil
			}
			if _, ok := errors.AsType[*cli.Error](e.Cause); ok {
				return nil
			}
			var cls cli.Classifier
			if errors.As(e.Cause, &cls) {
				return nil
			}
			if refusal, ok := errors.AsType[*connect.Error](e.Cause); ok {
				switch refusal.Code() {
				case connect.CodeUnavailable, connect.CodeDeadlineExceeded:
					// The channel could not reach the requested Worker.
				default:
					return nil
				}
			}
		}
		return cli.Wrap(cli.CodeWorkerOffline, e, "the Worker cannot be reached").
			WithHint(`run "leapmux worker list" to see which Workers are online`)
	case stageInvalidRequest:
		return cli.Wrap(cli.CodeUsage, e, "")
	case stageMarshalFailed, stageUnmarshalFailed:
		return cli.Wrap(cli.CodeInternal, e, "")
	case stageRPCError, stageRPCFailed:
		// The code after the switch handles these: an internal error when
		// there is no cause, and otherwise the classification of the cause.
	}
	if e.Cause == nil {
		return cli.Newf(cli.CodeInternal, "%s", e.Code.String())
	}
	return nil
}

func (e *codedRPCError) Error() string {
	if e.Cause == nil {
		return e.Code.String()
	}
	return e.Cause.Error()
}

func (e *codedRPCError) Unwrap() error { return e.Cause }

// workerCall binds the client and transport to one worker.
// Callers supply only the method and its messages.
//
// A shared channel already belongs to one worker. A per-call workerID could incorrectly suggest that the channel can switch workers.
// This type prevents callers from supplying a different workerID for a shared channel.
//
// Each call supplies its context, so callers control cancellation independently for separate RPCs.
type workerCall struct {
	ipc      *control.WorkerIPCClient
	workerID string
	// ch holds the shared channel. A nil channel selects local IPC or reports openErr.
	ch *tunnel.Channel
	// openErr records a channel-open failure in best-effort mode so each Call
	// returns it immediately without re-dialing the Hub.
	openErr error
	// untimedIPC sends each call on the tab socket's untimed lane (see
	// untimedIPCLane). It has no effect on an E2EE channel.
	untimedIPC bool
}

// Bulk operations stage or materialize the complete payload before replying.
// Keep the caller's earlier deadline and allow the Worker to finish disk I/O.
func bulkRequest(in proto.Message) bool {
	switch r := in.(type) {
	case *leapmuxv1.DownloadFilesRequest:
		return r.Open != nil
	case *leapmuxv1.UploadFilesRequest:
		return r.Finish
	case *leapmuxv1.VerifyIntegrationRequest:
		return r.Action == "ready" || r.Action == "start"
	}
	return false
}

// Call invokes method and returns errors with their original codes for callers that combine operation results.
func (w workerCall) Call(ctx context.Context, method string, in, out proto.Message) error {
	if w.openErr != nil {
		return w.openErr
	}
	payload, err := proto.Marshal(in)
	if err != nil {
		return &codedRPCError{Code: stageMarshalFailed, Cause: err}
	}
	if bulkRequest(in) {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, 5*time.Minute)
		defer cancel()
		untimedIPCLane(&w)
	}
	return w.callPayloadWithVersion(ctx, method, payload, out)
}

func (w workerCall) callPayloadWithVersion(ctx context.Context, method string, payload []byte, out proto.Message) error {
	if w.openErr != nil {
		return w.openErr
	}
	return w.withVersion(ctx, method, w.callPayload(ctx, method, payload, out))
}

func (w workerCall) withVersion(ctx context.Context, method string, err error) error {
	if !needsVersionDiagnostic(err) {
		return err
	}
	peer := "Worker"
	if w.workerID != "" {
		peer += " " + w.workerID
	}
	var ipcError *codedRPCError
	if w.ipc != nil && errors.As(err, &ipcError) && ipcError.Code == stageRPCFailed {
		// An IPC refusal before dispatch came from the local socket.
		peer = "Worker IPC"
		w.workerID = ""
	}
	if method == leapmuxv1connect.WorkerSystemServiceGetWorkerSystemInfoProcedure {
		return withPeerVersion(ctx, err, peer, nil)
	}
	return withPeerVersion(ctx, err, peer, func(ctx context.Context) string {
		var response leapmuxv1.GetWorkerSystemInfoResponse
		payload, err := proto.Marshal(&leapmuxv1.GetWorkerSystemInfoRequest{})
		if err != nil {
			return ""
		}
		if err := w.callPayload(ctx, leapmuxv1connect.WorkerSystemServiceGetWorkerSystemInfoProcedure, payload, &response); err != nil {
			return ""
		}
		return version.FormatBuild(response.GetBuild())
	})
}

func (w workerCall) callPayload(ctx context.Context, method string, payload []byte, out proto.Message) error {
	if w.openErr != nil {
		return w.openErr
	}
	if w.ipc != nil {
		return localIPCCallInnerBest(ctx, w.ipc, w.untimedIPC, w.workerID, method, payload, out)
	}
	if w.ch == nil {
		return &codedRPCError{Code: stageInvalidRequest, Cause: errors.New("worker_id is required")}
	}
	resp, err := w.ch.CallRPC(ctx, method, payload)
	if err != nil {
		return channelRPCError(err)
	}
	if out != nil && len(resp.GetPayload()) > 0 {
		if err := proto.Unmarshal(resp.GetPayload(), out); err != nil {
			return &codedRPCError{Code: stageUnmarshalFailed, Cause: err}
		}
	}
	return nil
}

// channelRPCError classifies an error of a call over the E2EE channel. A
// *channelwire.RPCError keeps its code and reads as rpc_error, exactly as
// localIPCCallInnerBest reports a refusal, so the operator and every predicate
// that reads the code see one answer whichever transport carried the call. Any
// other error is the call failing.
//
// That type has two sources. One is a refusal that the worker answered in-band.
// The other is a response that the tunnel channel on this side rejected, such
// as one over the negotiated message size, where the worker refused nothing.
// CallRPC returns both as one type, and the worker answers the same size
// conditions with the same ResourceExhausted code, so this function cannot
// separate them. RPCHandlers.StreamRejected marks a local rejection for a stream
// handler only, and CallRPC registers none.
func channelRPCError(err error) *codedRPCError {
	if errors.As(err, new(*channelwire.RPCError)) {
		return &codedRPCError{Code: stageRPCError, Cause: inBandError(err)}
	}
	if _, ok := errors.AsType[*tunnel.TransportClosedError](err); ok {
		err = connect.NewError(connect.CodeUnavailable, err.Error()).WithCause(err)
	}
	return &codedRPCError{Code: stageRPCFailed, Cause: err}
}

// openHubE2EEChannel opens a Noise_NK E2EE channel to workerID over hub,
// classifying empty worker IDs, channel-open failures (including offline
// workers), and CLI/Hub version mismatches uniformly.
func openHubE2EEChannel(openCtx, lifeCtx context.Context, hub *control.HubClient, workerID string) (*tunnel.Channel, error) {
	if workerID == "" {
		return nil, &codedRPCError{Code: stageInvalidRequest, Cause: errors.New("worker_id is required")}
	}
	ch, err := hub.OpenE2EEChannel(openCtx, lifeCtx, workerID)
	if err != nil {
		return nil, withHubVersion(openCtx, hub, &codedRPCError{Code: stageChannelOpenFailed, Cause: err})
	}
	return ch, nil
}

// withWorkerChannel opens one E2EE channel to workerID and gives body a workerCall bound to that channel.
// It closes the channel when body returns. Calls within body share one Noise_NK handshake.
// Local IPC clients use the agent's socket without opening a channel.
//
// The channel lives until body returns, not until ctx ends. Each call in body takes its own context.
// The body can finish related cleanup with a separate context after ctx ends.
func withWorkerChannel(ctx context.Context, p control.Peer, workerID string, body func(w workerCall) error) error {
	return withWorkerChannelMode(ctx, p, workerID, false, body)
}

// withBestEffortWorkerChannel is withWorkerChannel for sequences that must run
// even when the worker is unreachable.
//
// The tab close command must delete a tab even when its worker is unreachable.
// When opening the shared channel fails, withBestEffortWorkerChannel records
// that error on workerCall so every Call returns it immediately without
// re-dialing. This preserves the channel_open_failed code that
// isWorkerUnreachable checks so the CRDT-only fallback can proceed.
//
// The channel closes when body returns, so every call of the sequence must run inside body.
// Unlike withWorkerChannel, the end of ctx also ends the channel, because no caller runs a rollback after ctx ended.
func withBestEffortWorkerChannel(ctx context.Context, p control.Peer, workerID string, body func(w workerCall) error) error {
	return withWorkerChannelMode(ctx, p, workerID, true, body)
}

func withWorkerChannelMode(ctx context.Context, p control.Peer, workerID string, bestEffort bool, body func(w workerCall) error) error {
	switch c := p.(type) {
	case *control.WorkerIPCClient:
		return body(workerCall{ipc: c, workerID: workerID})
	case *control.HubClient:
		if pool := browserRunPoolFromContext(ctx); pool != nil {
			ch, err := pool.channel(ctx, c, workerID)
			if err != nil {
				if bestEffort {
					return body(workerCall{workerID: workerID, openErr: err})
				}
				return err
			}
			callErr := body(workerCall{workerID: workerID, ch: ch})
			var coded *codedRPCError
			if errors.As(callErr, &coded) && coded.Code == stageRPCFailed {
				pool.evictChannel(workerID, ch)
			}
			return callErr
		}
		lifeCtx := context.WithoutCancel(ctx)
		if bestEffort {
			lifeCtx = ctx
		}
		ch, err := openHubE2EEChannel(ctx, lifeCtx, c, workerID)
		if err != nil {
			if bestEffort {
				return body(workerCall{workerID: workerID, openErr: err})
			}
			return err
		}
		defer ch.Close()
		return body(workerCall{workerID: workerID, ch: ch})
	default:
		return fmt.Errorf("unsupported control peer %T", p)
	}
}

// localIPCCallInnerBest routes a call in the worker namespace through the agent's socket.
//
// The request carries no workspace, because controlipc.Router.CallInner selects the handler by method alone.
// Calls to another worker use a DELEGATION bearer token, which that worker validates.
// Local calls require no additional token because the caller already holds the agent's socket.
func localIPCCallInnerBest(ctx context.Context, c *control.WorkerIPCClient, untimed bool, workerID, method string, payload []byte, out proto.Message) error {
	ipcService := c.ControlIPCService
	if untimed {
		ipcService = c.ControlIPCStreamService
	}
	ipc, err := ipcService()
	if err != nil {
		return &codedRPCError{Code: stageInvalidRequest, Cause: err}
	}
	resp, err := ipc.CallInner(ctx, &leapmuxv1.CallInnerRequest{
		Method:         "worker." + method,
		Payload:        payload,
		TargetWorkerId: workerID,
	})
	if err != nil {
		// Match channel_open_failed on both transports so callers can
		// recognize the connection and authorization codes.
		if classifyConnectCode(err) {
			return &codedRPCError{Code: stageChannelOpenFailed, Cause: err}
		}
		return &codedRPCError{Code: stageRPCFailed, Cause: err}
	}
	if rpcErr := inBandRPCError(resp.GetError()); rpcErr != nil {
		return rpcErr
	}
	if out != nil && len(resp.GetPayload()) > 0 {
		if err := proto.Unmarshal(resp.GetPayload(), out); err != nil {
			return &codedRPCError{Code: stageUnmarshalFailed, Cause: err}
		}
	}
	return nil
}

// inBandRPCError classifies an in-band RpcError returned by a Worker or a
// sibling relay. A RELAY_DISCONNECTED reason reports a transport failure
// (stageRPCFailed); every other in-band error keeps its Worker refusal code
// (stageRPCError).
func inBandRPCError(rpcErr *leapmuxv1.RpcError) *codedRPCError {
	err := channelwire.ErrorOf(rpcErr)
	if err == nil {
		return nil
	}
	code := stageRPCError
	if rpcErr.GetReason() == leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_RELAY_DISCONNECTED {
		code = stageRPCFailed
	}
	return &codedRPCError{Code: code, Cause: inBandError(err)}
}

// inBandError returns err as the error that the CLI reports when err holds a
// *channelwire.RPCError, the error that a worker or the hub answered in-band:
// a Connect error with the same code and message (RPCError.ConnectError).
// classifyHubError, isWorkerUnreachable and the other predicates read
// connect.CodeOf, so they then read one code whichever transport carried the
// call. Any other err returns unchanged.
func inBandError(err error) error {
	if refusal, ok := errors.AsType[*channelwire.RPCError](err); ok {
		return refusal.ConnectError()
	}
	return err
}

// defaultInnerRPCTimeout limits one inner RPC through an E2EE channel or local IPC.
// The limit exceeds expected worker latency and remains below the CLI cancellation timeouts.
const defaultInnerRPCTimeout = 30 * time.Second

// rpcDeadline returns a context with the default timeout. Parent cancellation can stop it sooner.
func rpcDeadline(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(ctx, defaultInnerRPCTimeout)
}

const defaultWorkerProbeLimit = 8

type workerProbeOptions struct {
	limit            int
	contextForWorker func(context.Context, string) (context.Context, context.CancelFunc)
}

// workerProbeTimeout applies one timeout to a Worker's connection and probe RPCs.
func workerProbeTimeout(timeout time.Duration) func(context.Context, string) (context.Context, context.CancelFunc) {
	return func(ctx context.Context, _ string) (context.Context, context.CancelFunc) {
		return context.WithTimeout(ctx, timeout)
	}
}

// probeOnlineWorkers probes every online Worker in workers concurrently up to
// opts.limit (default 8), passing each callback an open workerCall (or openErr
// when channel setup failed).
func probeOnlineWorkers(
	ctx context.Context,
	peer control.Peer,
	workers []*leapmuxv1.Worker,
	opts workerProbeOptions,
	fn func(probeCtx context.Context, idx int, w *leapmuxv1.Worker, call workerCall, openErr error),
) {
	limit := opts.limit
	if limit <= 0 {
		limit = defaultWorkerProbeLimit
	}

	var g errgroup.Group
	g.SetLimit(limit)
	for i, wk := range workers {
		if !wk.GetOnline() {
			continue
		}
		idx := i
		w := wk
		g.Go(func() error {
			probeCtx := ctx
			var cancel context.CancelFunc
			if opts.contextForWorker != nil {
				probeCtx, cancel = opts.contextForWorker(ctx, w.GetId())
				defer cancel()
			}
			err := withWorkerChannel(probeCtx, peer, w.GetId(), func(call workerCall) error {
				fn(probeCtx, idx, w, call, nil)
				return nil
			})
			if err != nil {
				fn(probeCtx, idx, w, workerCall{}, err)
			}
			return nil
		})
	}
	_ = g.Wait()
}
