package cmd

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"sync"

	"google.golang.org/protobuf/proto"

	"github.com/leapmux/leapmux/channelwire"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/cli/control"
	"github.com/leapmux/leapmux/internal/hub/crdt"
	"github.com/leapmux/leapmux/internal/hubrpc"
	"github.com/leapmux/leapmux/internal/util/id"
)

// cliOriginClientID is set once per CLI invocation. The hub overwrites
// origin_client_id on commit, so this is just an HLC-tiebreaker hint
// that keeps locally-generated ops distinguishable in stream echoes.
var (
	cliOriginClientIDOnce sync.Once
	cliOriginClientID     string
)

// originClientID returns the per-process CLI origin id, lazily seeded
// from a fresh nanoid the first time it's read.
func originClientID() string {
	cliOriginClientIDOnce.Do(func() {
		cliOriginClientID = id.Generate()
	})
	return cliOriginClientID
}

// CRDTBootstrap is the snapshot one unary GetMaterialized call
// returns. Holds the canonical state needed to build subsequent op
// batches (epoch + max_hlc seed for the local clock).
type CRDTBootstrap struct {
	State        *leapmuxv1.UserMaterialized
	Epoch        int64
	Clock        *crdt.Clock
	OriginClient string
}

// crdtBootstrap fetches the `UserMaterialized` snapshot with a single
// unary `GetMaterialized` call -- no subscription is opened. Works for
// both hub-bound clients (`--hub <url>` calls the hub directly with
// the bearer token) and worker-spawned local-IPC clients (the
// worker's `ControlIPCService.CallInner` route proxies the same unary
// RPC using the agent's per-user delegation bearer).
// Tenancy is the authenticated session, implied by the bearer -- no
// user_id is sent on the wire.
func crdtBootstrap(ctx context.Context, c control.Peer, workspaceIDs []string) (*CRDTBootstrap, error) {
	initial, err := fetchMaterialized(ctx, c, workspaceIDs)
	if err != nil {
		return nil, err
	}
	if initial == nil {
		return nil, errors.New("crdt bootstrap: the hub returned no materialized state")
	}
	clock := crdt.NewClock(originClientID())
	clock.Observe(initial.GetMaxHlc())
	return &CRDTBootstrap{
		State:        initial,
		Epoch:        initial.GetCurrentEpoch(),
		Clock:        clock,
		OriginClient: originClientID(),
	}, nil
}

// fetchMaterialized reads the snapshot through the unary GetMaterialized RPC,
// which avoids the WebSocket handshake and the wait for a first event that the
// streaming `/ws/userevents` path costs on each CLI invocation.
//
// hubCallUnary selects the transport, so both transports share one error
// rule: a local-IPC failure keeps its code, as a hub-transport failure does.
func fetchMaterialized(ctx context.Context, c control.Peer, workspaceIDs []string) (*leapmuxv1.UserMaterialized, error) {
	req := &leapmuxv1.GetMaterializedRequest{WorkspaceIds: workspaceIDs}
	var resp leapmuxv1.GetMaterializedResponse
	if err := hubCallUnary(ctx, c, leapmuxv1connect.UserCRDTGetMaterializedProcedure, req, &resp); err != nil {
		return nil, err
	}
	return resp.GetState(), nil
}

// streamWatchUserLocal opens a StreamInner of the hub's user-event stream
// (hubrpc.WatchUserStream) against the agent's local-IPC peer and drives
// `onEvent` for every decoded `WatchUserEvent`. `onEvent` returns
// (stop=true, _) to stop the loop after the current event, or (_, err) to
// propagate an error. The stream closes when streamWatchUserLocal returns.
// Callers such as hubUserEvents keep the stream open until ctx cancellation;
// the bootstrap path uses the unary GetMaterialized RPC instead.
func streamWatchUserLocal(
	ctx context.Context,
	c *control.WorkerIPCClient,
	opts channelwire.UserEventsOptions,
	onEvent func(*leapmuxv1.WatchUserEvent) (stop bool, err error),
) error {
	if opts.ResumeCursor != nil || opts.ResumeEpoch != 0 {
		return cli.Newf(cli.CodeInvalidArgument, "local IPC WatchUser does not support CRDT resume cursors")
	}
	req := &leapmuxv1.WatchUserRequest{
		WorkspaceIds:      opts.WorkspaceIDs,
		Topics:            opts.Topics,
		LayoutWorkspaceId: opts.LayoutWorkspaceID,
		LayoutAfterCursor: opts.LayoutAfterCursor,
	}
	payload, err := proto.Marshal(req)
	if err != nil {
		return fmt.Errorf("marshal watchuser: %w", err)
	}
	streamReq := &leapmuxv1.StreamInnerRequest{
		Method:          "hub." + hubrpc.WatchUserStream,
		Payload:         payload,
		ClientRequestId: id.Generate(),
	}
	streamCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	// The STREAM lane: this subscription stays open until the caller cancels,
	// and the unary lane's timeout would cut it off on a clock.
	ipcStream, err := c.ControlIPCStreamService()
	if err != nil {
		return err
	}
	stream, err := ipcStream.StreamInner(streamCtx, streamReq)
	if err != nil {
		return err
	}
	defer func() { _ = stream.Close() }()
	var streamErr error
	for {
		msg, err2 := stream.Receive()
		if err2 != nil {
			streamErr = err2
			break
		}
		env := msg
		if err := channelwire.ErrorOf(env.GetError()); err != nil {
			// Keep the in-band code, as hubCallLocalIPC does for a unary call.
			return inBandError(err)
		}
		if len(env.GetPayload()) == 0 {
			continue
		}
		var evt leapmuxv1.WatchUserEvent
		if err := proto.Unmarshal(env.GetPayload(), &evt); err != nil {
			return fmt.Errorf("decode WatchUser event: %w", err)
		}
		stop, err := onEvent(&evt)
		if err != nil {
			return err
		}
		if stop {
			return nil
		}
	}
	if errors.Is(streamErr, io.EOF) {
		streamErr = nil
	}
	return streamErr
}

// crdtSubmitBatch submits a single OpBatch through the appropriate
// transport (hub-bound ConnectRPC or worker-spawned local IPC) and
// returns the per-batch result. The caller already holds the
// bootstrap-time epoch.
func crdtSubmitBatch(
	ctx context.Context,
	c control.Peer,
	bs *CRDTBootstrap,
	batch *leapmuxv1.OpBatch,
) (*leapmuxv1.BatchResult, error) {
	if bs == nil {
		return nil, errors.New("crdt submit: bootstrap is nil")
	}
	if batch == nil {
		return nil, errors.New("crdt submit: batch is nil")
	}
	if batch.GetEpoch() == 0 {
		batch.Epoch = bs.Epoch
	}
	req := &leapmuxv1.SubmitOpsRequest{
		Batches: []*leapmuxv1.OpBatch{batch},
	}
	var resp leapmuxv1.SubmitOpsResponse
	if err := hubCallUnary(ctx, c, leapmuxv1connect.UserCRDTSubmitOpsProcedure, req, &resp); err != nil {
		return nil, err
	}
	if len(resp.GetResults()) != 1 {
		return nil, fmt.Errorf("submitops: expected 1 result, got %d", len(resp.GetResults()))
	}
	return resp.GetResults()[0], nil
}

// crdtCall bundles every value a CRDT-mutation subcommand needs after
// the standard preamble: the session's context and client, and the
// bootstrap snapshot (epoch + initial state).
type crdtCall struct {
	ctx context.Context
	c   control.Peer
	bs  *CRDTBootstrap
}

// openCRDT bootstraps the CRDT for a mutation. Pass workspace IDs to scope the
// snapshot, or pass none to bootstrap every readable workspace.
//
// This preamble does NOT validate workspaceIDs, and the bootstrap does not
// double as a check. GetMaterialized resolves through
// `auth.WorkspacesReadableByUser`, which silently skips an id with no row
// rather than failing, so an unknown workspace bootstraps "successfully"
// against an empty projection and every subsequent op is emitted into
// nothing. Any command that must REJECT a bogus workspace id has to check
// existence itself, before or after this call.
func (s *session) openCRDT(workspaceIDs ...string) (*crdtCall, error) {
	var deduped []string
	for _, wsID := range workspaceIDs {
		if wsID != "" && !slices.Contains(deduped, wsID) {
			deduped = append(deduped, wsID)
		}
	}
	bs, err := crdtBootstrap(s.ctx, s.c, deduped)
	if err != nil {
		return nil, err
	}
	return &crdtCall{ctx: s.ctx, c: s.c, bs: bs}, nil
}

// submitOps wraps ops in a fresh OpBatch, submits via the appropriate
// transport, and reports a rejected batch as a conflict. Returns nil on
// commit.
func (cc *crdtCall) submitOps(ops []*leapmuxv1.CrdtOp) error {
	_, _, err := cc.trySubmitOps(ops)
	return err
}

// submitCloseBatch retries only the original close and returns after the
// matching Hub result. The caller still owns the Worker cleanup.
func (cc *crdtCall) submitCloseBatch(batch *leapmuxv1.OpBatch) error {
	batch.Epoch = cc.bs.Epoch
	submit := func() (*leapmuxv1.BatchResult, error) {
		result, err := crdtSubmitBatch(cc.ctx, cc.c, cc.bs, batch)
		if err == nil && result.GetBatchId() != batch.GetBatchId() {
			err = errors.New("the Hub did not acknowledge the submitted batch ID")
		}
		return result, err
	}
	result, err := submit()
	if err != nil && cc.ctx.Err() == nil {
		result, err = submit()
	}
	if err != nil {
		return cc.unknownCloseOutcome(batch, err)
	}
	if err := crdtBatchError(result); err != nil {
		if result.GetRejected().GetReason() == leapmuxv1.BatchRejectionReason_BATCH_REJECTION_STALE_EPOCH {
			return cc.unknownCloseOutcome(batch, err)
		}
		return cli.Wrap(cli.CodeConflict, err, "the tabs changed before the close committed; review the tabs again")
	}
	if result.GetCommitted() == nil {
		return cc.unknownCloseOutcome(batch, errors.New("the Hub did not confirm the layout close"))
	}
	return nil
}

func (cc *crdtCall) unknownCloseOutcome(batch *leapmuxv1.OpBatch, cause error) *cli.Error {
	failure := cli.Wrap(cli.CodeConflict, cause, "the layout close outcome is unknown. Check current tab ownership before trying again")
	if cc.ctx.Err() != nil {
		return failure
	}
	current, err := fetchMaterialized(cc.ctx, cc.c, nil)
	if err != nil || current == nil {
		return failure
	}
	for _, op := range batch.GetOps() {
		tab := op.GetTombstoneTab().GetTab()
		if tab == nil {
			continue
		}
		row := current.GetTabs()[tab.GetTabId()]
		if row == nil || row.GetTabType() != tab.GetTabType() || !crdt.HLCIsZero(row.GetTombstoneAt()) {
			failure = failure.WithHint("Tab %s is absent from the current layout.", tab.GetTabId())
			continue
		}
		workspace := nodeWorkspaceFromState(current, row.GetTileId().GetValue())
		if workspace == "" {
			failure = failure.WithHint("Tab %s is still open.", tab.GetTabId())
		} else {
			failure = failure.WithHint("Tab %s is still open in workspace %s.", tab.GetTabId(), workspace)
		}
	}
	return failure
}

// trySubmitOps is the variant of submitOps that reports the rejection reason.
// Returns (committed, rejection-reason, err). When committed=true, reason is
// UNSPECIFIED and err is nil. When committed=false, err is non-nil: batch
// rejections are wrapped as cli.CodeConflict, while transport-level errors are
// returned unwrapped with reason UNSPECIFIED. Callers that want to branch on
// the rejection reason — such as `layout set` retrying TAB_PLACEMENT_INVALID
// after re-bootstrapping the snapshot — use this instead of submitOps.
func (cc *crdtCall) trySubmitOps(ops []*leapmuxv1.CrdtOp) (bool, leapmuxv1.BatchRejectionReason, error) {
	res, err := crdtSubmitBatch(cc.ctx, cc.c, cc.bs, crdtNewBatch(ops))
	if err != nil {
		return false, leapmuxv1.BatchRejectionReason_BATCH_REJECTION_UNSPECIFIED, err
	}
	if batchErr := crdtBatchError(res); batchErr != nil {
		reason := leapmuxv1.BatchRejectionReason_BATCH_REJECTION_UNSPECIFIED
		if rej := res.GetRejected(); rej != nil {
			reason = rej.GetReason()
		}
		return false, reason, cli.Wrap(cli.CodeConflict, batchErr, "")
	}
	return true, leapmuxv1.BatchRejectionReason_BATCH_REJECTION_UNSPECIFIED, nil
}

// crdtBatchError unwraps a BatchResult; returns nil for committed
// batches, an error keyed by rejection reason for rejected ones.
func crdtBatchError(res *leapmuxv1.BatchResult) error {
	if res == nil {
		return errors.New("nil batch result")
	}
	rej := res.GetRejected()
	if rej == nil {
		return nil
	}
	if offending := rej.GetOffendingOpId(); offending != "" {
		return fmt.Errorf("batch rejected: %s (offending op_id=%s)", rej.GetReason().String(), offending)
	}
	return fmt.Errorf("batch rejected: %s", rej.GetReason().String())
}

// crdtNewBatch wraps ops in a fresh OpBatch with a client-minted batch_id.
func crdtNewBatch(ops []*leapmuxv1.CrdtOp) *leapmuxv1.OpBatch {
	return &leapmuxv1.OpBatch{BatchId: id.Generate(), Ops: ops}
}

// op-builder helpers — each returns a single-register-write CrdtOp
// stamped with a fresh advisory client_hlc from `bs.Clock`. The hub
// reassigns canonical HLCs on commit; client_hlc is just a hint.
//
// The Node-side counterparts live in layout_ops.go. The proto generator
// makes the oneof `Field` interface package-private, so per-register
// helpers can't share a single "set field" parameter type. Instead
// they share the envelope-allocation core via newSetTabRegisterOp
// (returns both the wrapper CrdtOp and the inner record), letting each
// helper drop to one line of variant-specific assignment.

func opTombstoneTab(bs *CRDTBootstrap, tabType leapmuxv1.TabType, tabID string) *leapmuxv1.CrdtOp {
	op := envelope(bs)
	op.Body = &leapmuxv1.CrdtOp_TombstoneTab{
		TombstoneTab: &leapmuxv1.TombstoneTabOp{Tab: &leapmuxv1.TabIdent{TabType: tabType, TabId: tabID}},
	}
	return op
}

func opTombstoneNode(bs *CRDTBootstrap, nodeID string) *leapmuxv1.CrdtOp {
	op := envelope(bs)
	op.Body = &leapmuxv1.CrdtOp_TombstoneNode{
		TombstoneNode: &leapmuxv1.TombstoneNodeOp{NodeId: nodeID},
	}
	return op
}

// newSetTabRegisterOp allocates the CrdtOp wrapper + SetTabRegisterOp
// inner record and links them. Callers set inner.Field to the desired
// variant. Used by every opSetTab* helper below.
func newSetTabRegisterOp(bs *CRDTBootstrap, tabType leapmuxv1.TabType, tabID string) (*leapmuxv1.CrdtOp, *leapmuxv1.SetTabRegisterOp) {
	op := envelope(bs)
	inner := &leapmuxv1.SetTabRegisterOp{Tab: &leapmuxv1.TabIdent{TabType: tabType, TabId: tabID}}
	op.Body = &leapmuxv1.CrdtOp_SetTabRegister{SetTabRegister: inner}
	return op, inner
}

func opSetTabTileID(bs *CRDTBootstrap, tabType leapmuxv1.TabType, tabID, tileID string) *leapmuxv1.CrdtOp {
	op, inner := newSetTabRegisterOp(bs, tabType, tabID)
	inner.Field = &leapmuxv1.SetTabRegisterOp_TileId{TileId: tileID}
	return op
}

func opSetTabPosition(bs *CRDTBootstrap, tabType leapmuxv1.TabType, tabID, position string) *leapmuxv1.CrdtOp {
	op, inner := newSetTabRegisterOp(bs, tabType, tabID)
	inner.Field = &leapmuxv1.SetTabRegisterOp_Position{Position: position}
	return op
}

func opSetTabParent(bs *CRDTBootstrap, tabType leapmuxv1.TabType, tabID, parentTabID string) *leapmuxv1.CrdtOp {
	op, inner := newSetTabRegisterOp(bs, tabType, tabID)
	inner.Field = &leapmuxv1.SetTabRegisterOp_ParentTabId{ParentTabId: parentTabID}
	return op
}
