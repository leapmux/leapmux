package service

import (
	"context"
	"fmt"
	"math"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/authscope"
	"github.com/leapmux/leapmux/internal/util/ptrconv"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/bgtask"
	"github.com/leapmux/leapmux/internal/worker/channel"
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
		}, func(context.Context, userid.UserID) (PrivateSnapshotResult, error) {
			return PrivateSnapshotResult{}, nil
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

	// nil tab, empty tab_id, and non-agent/non-terminal TabType fail with InvalidArgument.
	for _, tc := range []struct {
		name string
		tab  *leapmuxv1.TabIdent
	}{
		{"nil tab", nil},
		{"empty tab_id", &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: ""}},
		{"unspecified tab_type", &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_UNSPECIFIED, TabId: "agent-1"}},
		{"file tab_type", &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_FILE, TabId: "file-1"}},
		{"artifact tab_type", &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_ARTIFACT, TabId: "art-1"}},
		{"browser tab_type", &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_BROWSER, TabId: "browser-1"}},
	} {
		w := &testResponseWriter{}
		dispatch(d, leapmuxv1connect.WorkerPrivateServiceAckTabAttentionProcedure, &leapmuxv1.AckTabAttentionRequest{
			Tab:        tc.tab,
			ThroughSeq: 1,
		}, w)
		require.Lenf(t, w.errors, 1, "case %s", tc.name)
		assert.Equalf(t, codeInvalidArgument, w.errors[0].code, "case %s", tc.name)
	}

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

func TestTabAttention_SubagentTurnEndSuppressedAndProcessExitRecorded(t *testing.T) {
	t.Parallel()

	t.Run("subagent TURN_ENDED suppressed while root TURN_ENDED records COMPLETED", func(t *testing.T) {
		t.Parallel()

		const rootID = "root-attn-1"
		svc, sink, childID := setupRunningSubagent(t, rootID, bgtask.StatusRunning)
		alive := true
		svc.Output.processRunning = func(string) bool { return alive }
		settles := holdSettles(t, svc.Output)
		rec := attachActivityRecorder(svc.Output, rootID, childID)

		// Drive both root and child to WORKING, then finish their turns.
		svc.Output.setTurnActive(rootID, rootID, true)
		svc.Output.setTurnActive(childID, rootID, true)
		svc.Output.noteTurnEnded(childID, rootID, 2, true)
		svc.Output.setTurnActive(childID, rootID, false)
		require.NoError(t, sink.UpsertBackgroundTask(bgtask.Upsert{
			Role: bgtask.RoleChildTask, RowKey: "task-1", Kind: bgtask.KindSubagent,
			ChildAgentID: childID, Title: "SCAN", Status: bgtask.StatusSucceeded,
		}))
		require.Equal(t, 1, settles.close())

		svc.Output.noteTurnEnded(rootID, rootID, 3, true)
		svc.Output.setTurnActive(rootID, rootID, false)
		require.Equal(t, 1, settles.close())

		// Verify both settled with TURN_ENDED.
		var sawRootTurnEnd, sawChildTurnEnd bool
		rec.mu.Lock()
		for i, ev := range rec.events {
			if ev.GetSettleCause() == leapmuxv1.AgentSettleCause_AGENT_SETTLE_CAUSE_TURN_ENDED {
				switch rec.agents[i] {
				case rootID:
					sawRootTurnEnd = true
				case childID:
					sawChildTurnEnd = true
				}
			}
		}
		rec.mu.Unlock()
		require.True(t, sawRootTurnEnd, "root must settle with TURN_ENDED")
		require.True(t, sawChildTurnEnd, "subagent must settle with TURN_ENDED")

		items, err := svc.SnapshotTabAttention(context.Background(), []string{rootID, childID}, nil)
		require.NoError(t, err)
		require.Len(t, items, 1, "only root agent must record COMPLETED attention")
		assert.Equal(t, rootID, items[0].GetTab().GetTabId())
		assert.Equal(t, leapmuxv1.TabAttentionKind_TAB_ATTENTION_KIND_COMPLETED, items[0].GetKind())
	})

	t.Run("subagent PROCESS_EXIT records EXIT attention", func(t *testing.T) {
		t.Parallel()

		const rootID = "root-attn-2"
		svc, _, childID := setupRunningSubagent(t, rootID, bgtask.StatusRunning)
		alive := true
		svc.Output.processRunning = func(string) bool { return alive }
		holdSettles(t, svc.Output)

		svc.Output.setTurnActive(rootID, rootID, true)
		svc.Output.setTurnActive(childID, rootID, true)
		require.True(t, svc.Output.AgentActivitySnapshot(childID, rootID).Working())

		alive = false
		svc.Output.MarkAgentBackgroundTasksExited(rootID, true)

		items, err := svc.SnapshotTabAttention(context.Background(), []string{rootID, childID}, nil)
		require.NoError(t, err)
		byID := make(map[string]*leapmuxv1.TabAttentionState, len(items))
		for _, item := range items {
			byID[item.GetTab().GetTabId()] = item
		}
		require.Contains(t, byID, childID, "subagent PROCESS_EXIT must record EXIT attention")
		assert.Equal(t, leapmuxv1.TabAttentionKind_TAB_ATTENTION_KIND_EXIT, byID[childID].GetKind())
	})
}

func TestTabAttention_WatchWorkerPrivateEventsBootstrapsAckedRows(t *testing.T) {
	t.Parallel()

	svc, d, _ := setupTestService(t)
	ctx := context.Background()
	seedAgent(t, svc, "agent-acked")

	svc.RecordTabAttention(ctx, leapmuxv1.TabType_TAB_TYPE_AGENT, "agent-acked", leapmuxv1.TabAttentionKind_TAB_ATTENTION_KIND_COMPLETED, nil)
	w := &testResponseWriter{}
	dispatch(d, leapmuxv1connect.WorkerPrivateServiceAckTabAttentionProcedure, &leapmuxv1.AckTabAttentionRequest{
		Tab:        agentTabIdent("agent-acked"),
		ThroughSeq: 1,
	}, w)
	require.Empty(t, w.errors)

	streamCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	reqBytes, err := proto.Marshal(&leapmuxv1.WatchWorkerPrivateEventsRequest{
		Domains: []leapmuxv1.WorkerStateDomain{leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_ATTENTION},
	})
	require.NoError(t, err)

	var (
		mu              sync.Mutex
		beforeBootstrap []*leapmuxv1.TabAttentionState
		bootstrapped    bool
		done            = make(chan struct{})
	)
	writer := &syncBroadcastInspectWriter{
		testResponseWriter: newTestWriter(),
		onStream: func(frame *leapmuxv1.InnerStreamMessage) {
			if frame.GetEnd() {
				return
			}
			var evt leapmuxv1.WorkerPrivateEvent
			if proto.Unmarshal(frame.GetPayload(), &evt) != nil {
				return
			}
			mu.Lock()
			defer mu.Unlock()
			if evt.GetStateUpdate().GetBootstrapComplete() != nil {
				bootstrapped = true
				cancel()
				return
			}
			if !bootstrapped {
				if attn := evt.GetStateUpdate().GetTabAttention(); attn != nil {
					beforeBootstrap = append(beforeBootstrap, attn)
				}
			}
		},
	}
	go func() {
		defer close(done)
		d.DispatchWith(streamCtx, channel.LocalAgentCaller(svc.RegisteredBy()), &leapmuxv1.InnerRpcRequest{
			Method:  leapmuxv1connect.WorkerPrivateServiceWatchWorkerPrivateEventsProcedure,
			Payload: reqBytes,
		}, writer)
	}()

	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("WatchWorkerPrivateEvents stream did not finish bootstrap")
	}

	mu.Lock()
	defer mu.Unlock()
	require.True(t, bootstrapped)
	require.Len(t, beforeBootstrap, 1, "bootstrap must replay already-acknowledged tab_attention row for open tab")
	assert.Equal(t, "agent-acked", beforeBootstrap[0].GetTab().GetTabId())
	assert.Equal(t, uint64(1), beforeBootstrap[0].GetAttentionSeq())
	assert.Equal(t, uint64(1), beforeBootstrap[0].GetAckSeq())
}

// A control request draws the reader to the tab that waits. The request itself ranks above every
// attention kind while it is pending, so a later event of the tab replaces INPUT.
func TestTabAttention_ControlRequestRecordsInput(t *testing.T) {
	t.Parallel()

	const agentID = "agent-input"
	newSink := func(t *testing.T) (*Service, agent.ProviderServices) {
		t.Helper()
		svc, _, _ := setupTestService(t)
		seedAgent(t, svc, agentID)
		sink, err := svc.Output.NewRootSink(agentID, leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE)
		require.NoError(t, err)
		return svc, sink
	}
	snapshot := func(t *testing.T, svc *Service) *leapmuxv1.TabAttentionState {
		t.Helper()
		items, err := svc.SnapshotTabAttention(t.Context(), []string{agentID}, nil)
		require.NoError(t, err)
		if len(items) == 0 {
			return nil
		}
		return items[0]
	}

	for _, nonBlocking := range []bool{false, true} {
		t.Run(fmt.Sprintf("nonBlocking=%v", nonBlocking), func(t *testing.T) {
			t.Parallel()
			svc, sink := newSink(t)
			request := agent.ControlRequest{RequestID: "question", Payload: []byte(`{"ask":1}`), NonBlocking: nonBlocking}
			require.NoError(t, sink.PublishControlRequest(request))
			state := snapshot(t, svc)
			require.NotNil(t, state)
			assert.Equal(t, leapmuxv1.TabAttentionKind_TAB_ATTENTION_KIND_INPUT, state.GetKind())
			assert.Equal(t, uint64(1), state.GetAttentionSeq())
			assert.Zero(t, state.GetAckSeq())

			require.NoError(t, sink.PublishControlRequest(request))
			assert.Equal(t, uint64(1), snapshot(t, svc).GetAttentionSeq(), "a repeat of the same request is no new event")

			sink.CancelControlRequest("question")
			assert.Equal(t, uint64(1), snapshot(t, svc).GetAttentionSeq(), "a withdrawn request is no new event")
		})
	}

	t.Run("a later event replaces INPUT and INPUT replaces none", func(t *testing.T) {
		t.Parallel()
		svc, sink := newSink(t)
		require.NoError(t, sink.PublishControlRequest(agent.ControlRequest{RequestID: "first", Payload: []byte(`{"ask":1}`)}))
		svc.RecordTabAttention(t.Context(), leapmuxv1.TabType_TAB_TYPE_AGENT, agentID, leapmuxv1.TabAttentionKind_TAB_ATTENTION_KIND_COMPLETED, nil)
		assert.Equal(t, leapmuxv1.TabAttentionKind_TAB_ATTENTION_KIND_COMPLETED, snapshot(t, svc).GetKind())
		require.NoError(t, sink.PublishControlRequest(agent.ControlRequest{RequestID: "second", Payload: []byte(`{"ask":2}`)}))
		state := snapshot(t, svc)
		assert.Equal(t, leapmuxv1.TabAttentionKind_TAB_ATTENTION_KIND_COMPLETED, state.GetKind())
		assert.Equal(t, uint64(3), state.GetAttentionSeq(), "the second request still badges a tab that the reader viewed in between")
	})
}
