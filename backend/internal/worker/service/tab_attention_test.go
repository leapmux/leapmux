package service

import (
	"context"
	"math"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/authscope"
	"github.com/leapmux/leapmux/internal/util/ptrconv"
	"github.com/leapmux/leapmux/internal/util/userid"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
)

func TestTabAttention_RecordUpgradeQuakeAndClear(t *testing.T) {
	t.Parallel()

	svc, _, _ := setupTestService(t)
	ctx := context.Background()
	seedAgent(t, svc, "agent-1")
	seedTerminal(t, svc, "term-1")

	// Register a Quake terminal and ensure attention is never recorded for it.
	svc.QuakeTerminals.RegisterOrAdopt(QuakeTerminal{ID: "quake-1", WorkingDir: "/tmp/quake", Shell: "shell-1"})
	svc.RecordTabAttention(ctx, leapmuxv1.TabType_TAB_TYPE_TERMINAL, "quake-1", leapmuxv1.TabAttentionKind_TAB_ATTENTION_KIND_EXIT, ptrconv.Ptr(int32(1)))
	items, err := svc.SnapshotTabAttention(ctx, []string{"agent-1"}, []string{"term-1", "quake-1"})
	require.NoError(t, err)
	assert.Empty(t, items, "quake terminals must never persist tab_attention rows")

	// Record COMPLETED, then upgrade to ERROR, then verify later COMPLETED does not downgrade unacked ERROR.
	svc.RecordTabAttention(ctx, leapmuxv1.TabType_TAB_TYPE_AGENT, "agent-1", leapmuxv1.TabAttentionKind_TAB_ATTENTION_KIND_COMPLETED, nil)
	svc.RecordTabAttention(ctx, leapmuxv1.TabType_TAB_TYPE_AGENT, "agent-1", leapmuxv1.TabAttentionKind_TAB_ATTENTION_KIND_ERROR, nil)
	svc.RecordTabAttention(ctx, leapmuxv1.TabType_TAB_TYPE_AGENT, "agent-1", leapmuxv1.TabAttentionKind_TAB_ATTENTION_KIND_COMPLETED, nil)

	items, err = svc.SnapshotTabAttention(ctx, []string{"agent-1"}, []string{"term-1"})
	require.NoError(t, err)
	require.Len(t, items, 1)
	assert.Equal(t, uint64(3), items[0].GetAttentionSeq())
	assert.Equal(t, uint64(0), items[0].GetAckSeq())
	assert.Equal(t, leapmuxv1.TabAttentionKind_TAB_ATTENTION_KIND_ERROR, items[0].GetKind())

	// Terminal EXIT preserves exit code.
	svc.RecordTabAttention(ctx, leapmuxv1.TabType_TAB_TYPE_TERMINAL, "term-1", leapmuxv1.TabAttentionKind_TAB_ATTENTION_KIND_EXIT, ptrconv.Ptr(int32(137)))
	items, err = svc.SnapshotTabAttention(ctx, []string{"agent-1"}, []string{"term-1"})
	require.NoError(t, err)
	require.Len(t, items, 2)
	var termState *leapmuxv1.TabAttentionState
	for _, item := range items {
		if item.GetTab().GetTabId() == "term-1" {
			termState = item
		}
	}
	require.NotNil(t, termState)
	assert.Equal(t, leapmuxv1.TabAttentionKind_TAB_ATTENTION_KIND_EXIT, termState.GetKind())
	require.NotNil(t, termState.ExitCode)
	assert.Equal(t, int32(137), termState.GetExitCode())

	// Clear deletes row and broadcasts cleared attention_seq == ack_seq.
	subCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	events := make(chan *leapmuxv1.WorkerPrivateEvent, 8)
	done := make(chan error, 1)
	go func() {
		done <- svc.PrivateEvents.SnapshotAndSubscribe(subCtx, svc.RegisteredBy(), PrivateSubscribeOptions{
			Domains: map[leapmuxv1.WorkerStateDomain]bool{
				leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_ATTENTION: true,
			},
		}, func(context.Context, userid.UserID) PrivateSnapshotResult {
			return PrivateSnapshotResult{}
		}, func(_ context.Context, ev *leapmuxv1.WorkerPrivateEvent) error {
			events <- ev
			return nil
		})
	}()
	// Drain BootstrapComplete.
	bootEv := <-events
	require.NotNil(t, bootEv.GetStateUpdate().GetBootstrapComplete())

	svc.ClearTabAttention(ctx, leapmuxv1.TabType_TAB_TYPE_AGENT, "agent-1")
	clearedEv := <-events
	cleared := clearedEv.GetStateUpdate().GetTabAttention()
	require.NotNil(t, cleared)
	assert.Equal(t, "agent-1", cleared.GetTab().GetTabId())
	assert.Equal(t, uint64(3), cleared.GetAttentionSeq())
	assert.Equal(t, uint64(3), cleared.GetAckSeq())

	cancel()
	require.NoError(t, <-done)

	remaining, err := svc.SnapshotTabAttention(ctx, []string{"agent-1"}, []string{"term-1"})
	require.NoError(t, err)
	require.Len(t, remaining, 1)
	assert.Equal(t, "term-1", remaining[0].GetTab().GetTabId())
}

func TestTabAttention_AckValidationScopesArchivedAndClamping(t *testing.T) {
	t.Parallel()

	svc, d, _ := setupTestService(t)
	ctx := context.Background()
	seedAgent(t, svc, "agent-1")
	seedAgent(t, svc, "agent-archived")
	seedAgent(t, svc, "agent-closed")
	seedTerminal(t, svc, "term-1")

	_, err := svc.Queries.SetAgentWorkspaceArchived(ctx, db.SetAgentWorkspaceArchivedParams{
		WorkspaceArchived: true,
		ID:                "agent-archived",
	})
	require.NoError(t, err)
	require.NoError(t, closeErr(svc.Queries.CloseAgent(ctx, "agent-closed")))

	svc.RecordTabAttention(ctx, leapmuxv1.TabType_TAB_TYPE_AGENT, "agent-1", leapmuxv1.TabAttentionKind_TAB_ATTENTION_KIND_COMPLETED, nil)
	svc.RecordTabAttention(ctx, leapmuxv1.TabType_TAB_TYPE_AGENT, "agent-1", leapmuxv1.TabAttentionKind_TAB_ATTENTION_KIND_COMPLETED, nil)
	svc.RecordTabAttention(ctx, leapmuxv1.TabType_TAB_TYPE_TERMINAL, "term-1", leapmuxv1.TabAttentionKind_TAB_ATTENTION_KIND_ACTIVITY, nil)

	// through_seq == 0 and > math.MaxInt64 fail with InvalidArgument.
	for _, badSeq := range []uint64{0, uint64(math.MaxInt64) + 1} {
		w := &testResponseWriter{}
		dispatch(d, leapmuxv1connect.WorkerPrivateServiceAckTabAttentionProcedure, &leapmuxv1.AckTabAttentionRequest{
			Tab:        agentTabIdent("agent-1"),
			ThroughSeq: badSeq,
		}, w)
		require.Len(t, w.errors, 1)
		assert.Equal(t, codeInvalidArgument, w.errors[0].code)
	}

	// Missing agent:write fails with PermissionDenied.
	w := &testResponseWriter{}
	dispatchScoped(d, authscope.MustNew(leapmuxv1.Scope_SCOPE_WORKER_READ, leapmuxv1.Scope_SCOPE_AGENT_READ), leapmuxv1connect.WorkerPrivateServiceAckTabAttentionProcedure, &leapmuxv1.AckTabAttentionRequest{
		Tab:        agentTabIdent("agent-1"),
		ThroughSeq: 2,
	}, w)
	require.Len(t, w.errors, 1)
	assert.Equal(t, codePermissionDenied, w.errors[0].code)

	// Missing terminal:write fails with PermissionDenied.
	w = &testResponseWriter{}
	dispatchScoped(d, authscope.MustNew(leapmuxv1.Scope_SCOPE_WORKER_READ, leapmuxv1.Scope_SCOPE_AGENT_WRITE), leapmuxv1connect.WorkerPrivateServiceAckTabAttentionProcedure, &leapmuxv1.AckTabAttentionRequest{
		Tab:        terminalTabIdent("term-1"),
		ThroughSeq: 1,
	}, w)
	require.Len(t, w.errors, 1)
	assert.Equal(t, codePermissionDenied, w.errors[0].code)

	// Archived workspace refuses with FailedPrecondition.
	w = &testResponseWriter{}
	dispatch(d, leapmuxv1connect.WorkerPrivateServiceAckTabAttentionProcedure, &leapmuxv1.AckTabAttentionRequest{
		Tab:        agentTabIdent("agent-archived"),
		ThroughSeq: 1,
	}, w)
	require.Len(t, w.errors, 1)
	assert.Equal(t, codeFailedPrecondition, w.errors[0].code)

	// Closed or unknown tab returns NotFound.
	for _, missing := range []string{"agent-closed", "agent-missing"} {
		w := &testResponseWriter{}
		dispatch(d, leapmuxv1connect.WorkerPrivateServiceAckTabAttentionProcedure, &leapmuxv1.AckTabAttentionRequest{
			Tab:        agentTabIdent(missing),
			ThroughSeq: 1,
		}, w)
		require.Len(t, w.errors, 1)
		assert.Equal(t, codeNotFound, w.errors[0].code)
	}

	// Over-large through_seq clamps to current attention_seq (2), never muting seq 3.
	w = &testResponseWriter{}
	dispatch(d, leapmuxv1connect.WorkerPrivateServiceAckTabAttentionProcedure, &leapmuxv1.AckTabAttentionRequest{
		Tab:        agentTabIdent("agent-1"),
		ThroughSeq: 999,
	}, w)
	require.Empty(t, w.errors)
	require.Len(t, w.responses, 1)
	var ackResp leapmuxv1.AckTabAttentionResponse
	require.NoError(t, proto.Unmarshal(w.responses[0].GetPayload(), &ackResp))
	assert.Equal(t, uint64(2), ackResp.GetState().GetAttentionSeq())
	assert.Equal(t, uint64(2), ackResp.GetState().GetAckSeq())

	// Subsequent event advances to seq 3 and is unacked (ack_seq stays 2).
	svc.RecordTabAttention(ctx, leapmuxv1.TabType_TAB_TYPE_AGENT, "agent-1", leapmuxv1.TabAttentionKind_TAB_ATTENTION_KIND_COMPLETED, nil)
	items, err := svc.SnapshotTabAttention(ctx, []string{"agent-1"}, nil)
	require.NoError(t, err)
	require.Len(t, items, 1)
	assert.Equal(t, uint64(3), items[0].GetAttentionSeq())
	assert.Equal(t, uint64(2), items[0].GetAckSeq())

	// Stale lower through_seq never regresses ack_seq.
	w = &testResponseWriter{}
	dispatch(d, leapmuxv1connect.WorkerPrivateServiceAckTabAttentionProcedure, &leapmuxv1.AckTabAttentionRequest{
		Tab:        agentTabIdent("agent-1"),
		ThroughSeq: 1,
	}, w)
	require.Empty(t, w.errors)
	var staleResp leapmuxv1.AckTabAttentionResponse
	require.NoError(t, proto.Unmarshal(w.responses[0].GetPayload(), &staleResp))
	assert.Equal(t, uint64(2), staleResp.GetState().GetAckSeq())
}

func TestTabAttention_ListScopesAndSnapshotIncludesAcked(t *testing.T) {
	t.Parallel()

	svc, d, _ := setupTestService(t)
	ctx := context.Background()
	seedAgent(t, svc, "agent-1")
	seedTerminal(t, svc, "term-1")

	svc.RecordTabAttention(ctx, leapmuxv1.TabType_TAB_TYPE_AGENT, "agent-1", leapmuxv1.TabAttentionKind_TAB_ATTENTION_KIND_COMPLETED, nil)
	svc.RecordTabAttention(ctx, leapmuxv1.TabType_TAB_TYPE_TERMINAL, "term-1", leapmuxv1.TabAttentionKind_TAB_ATTENTION_KIND_ACTIVITY, nil)

	// Ack agent-1 so ack_seq == attention_seq.
	w := &testResponseWriter{}
	dispatch(d, leapmuxv1connect.WorkerPrivateServiceAckTabAttentionProcedure, &leapmuxv1.AckTabAttentionRequest{
		Tab:        agentTabIdent("agent-1"),
		ThroughSeq: 1,
	}, w)
	require.Empty(t, w.errors)

	// agent:read alone returns only agent-1 (including already-acked row).
	w = &testResponseWriter{}
	dispatchScoped(d, authscope.MustNew(leapmuxv1.Scope_SCOPE_WORKER_READ, leapmuxv1.Scope_SCOPE_AGENT_READ), leapmuxv1connect.WorkerPrivateServiceListTabAttentionProcedure, &leapmuxv1.ListTabAttentionRequest{}, w)
	require.Empty(t, w.errors)
	var agentOnly leapmuxv1.ListTabAttentionResponse
	require.NoError(t, proto.Unmarshal(w.responses[0].GetPayload(), &agentOnly))
	require.Len(t, agentOnly.GetItems(), 1)
	assert.Equal(t, "agent-1", agentOnly.GetItems()[0].GetTab().GetTabId())
	assert.Equal(t, uint64(1), agentOnly.GetItems()[0].GetAckSeq())

	// terminal:read alone returns only term-1.
	w = &testResponseWriter{}
	dispatchScoped(d, authscope.MustNew(leapmuxv1.Scope_SCOPE_WORKER_READ, leapmuxv1.Scope_SCOPE_TERMINAL_READ), leapmuxv1connect.WorkerPrivateServiceListTabAttentionProcedure, &leapmuxv1.ListTabAttentionRequest{}, w)
	require.Empty(t, w.errors)
	var termOnly leapmuxv1.ListTabAttentionResponse
	require.NoError(t, proto.Unmarshal(w.responses[0].GetPayload(), &termOnly))
	require.Len(t, termOnly.GetItems(), 1)
	assert.Equal(t, "term-1", termOnly.GetItems()[0].GetTab().GetTabId())
}
