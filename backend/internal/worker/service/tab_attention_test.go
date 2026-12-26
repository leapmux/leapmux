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
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/claude/claudetest"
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
	svc.RecordTabAttention(ctx, leapmuxv1.TabType_TAB_TYPE_TERMINAL, "quake-1", leapmuxv1.TabAttentionKind_TAB_ATTENTION_KIND_EXIT, new(int32(1)))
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
	svc.RecordTabAttention(ctx, leapmuxv1.TabType_TAB_TYPE_TERMINAL, "term-1", leapmuxv1.TabAttentionKind_TAB_ATTENTION_KIND_EXIT, new(int32(137)))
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

func TestControlClear_AcksInputAttentionWhenClear(t *testing.T) {
	t.Parallel()

	subscribeAttention := func(t *testing.T, svc *Service) (<-chan *leapmuxv1.WorkerPrivateEvent, func()) {
		t.Helper()
		subCtx, cancel := context.WithCancel(t.Context())
		events := make(chan *leapmuxv1.WorkerPrivateEvent, 16)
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
		bootEv := <-events
		require.NotNil(t, bootEv.GetStateUpdate().GetBootstrapComplete())
		return events, func() {
			cancel()
			require.NoError(t, <-done)
		}
	}

	awaitAttention := func(t *testing.T, events <-chan *leapmuxv1.WorkerPrivateEvent) *leapmuxv1.TabAttentionState {
		t.Helper()
		select {
		case ev := <-events:
			state := ev.GetStateUpdate().GetTabAttention()
			require.NotNil(t, state)
			return state
		case <-time.After(2 * time.Second):
			t.Fatal("expected PrivateEvents to publish TabAttentionState")
			return nil
		}
	}

	t.Run("CancelControlRequest acks INPUT attention and publishes update", func(t *testing.T) {
		t.Parallel()
		const agentID = "agent-cancel-ack"
		svc, _, _ := setupTestService(t)
		seedAgent(t, svc, agentID)
		sink, err := svc.Output.NewRootSink(agentID, leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE)
		require.NoError(t, err)

		events, stopSub := subscribeAttention(t, svc)
		defer stopSub()

		require.NoError(t, sink.PublishControlRequest(agent.ControlRequest{
			RequestID: "req-1",
			Payload:   []byte(`{"ask":1}`),
		}))
		reqState := awaitAttention(t, events)
		require.Equal(t, uint64(1), reqState.GetAttentionSeq())
		require.Equal(t, uint64(0), reqState.GetAckSeq())

		sink.CancelControlRequest("req-1")

		items, err := svc.SnapshotTabAttention(t.Context(), []string{agentID}, nil)
		require.NoError(t, err)
		require.Len(t, items, 1)
		assert.Equal(t, uint64(1), items[0].GetAttentionSeq())
		assert.Equal(t, uint64(1), items[0].GetAckSeq(), "canceling the last control request must ack INPUT attention")

		ackState := awaitAttention(t, events)
		assert.Equal(t, agentID, ackState.GetTab().GetTabId())
		assert.Equal(t, uint64(1), ackState.GetAttentionSeq())
		assert.Equal(t, uint64(1), ackState.GetAckSeq())
	})

	t.Run("AnswerControlGroup acks INPUT attention when all requests clear", func(t *testing.T) {
		t.Parallel()
		const agentID = "agent-group-ack"
		svc, d, _ := setupTestService(t)
		ctx := t.Context()
		require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
			ID: agentID, WorkingDir: t.TempDir(), AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
		}))
		require.NoError(t, svc.Queries.UpdateAgentSessionID(ctx, db.UpdateAgentSessionIDParams{ID: agentID, AgentSessionID: "session-1"}))
		_, err := svc.InputQueue.SetPaused(ctx, agentID, true)
		require.NoError(t, err)

		events, stopSub := subscribeAttention(t, svc)
		defer stopSub()

		sink, err := svc.Output.NewRootSink(agentID, leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX)
		require.NoError(t, err)
		q1Payload := codexAsyncQuestionControlPayload("codex-async-question-call_1-0", "call_1", 0, "Which color?", "Blue", "Red")
		q2Payload := codexAsyncQuestionControlPayload("codex-async-question-call_2-0", "call_2", 0, "Which shape?", "Round", "Square")
		require.NoError(t, sink.PublishControlRequest(agent.ControlRequest{
			RequestID: "codex-async-question-call_1-0", Payload: q1Payload, NonBlocking: true,
		}))
		req1State := awaitAttention(t, events)
		require.Equal(t, uint64(1), req1State.GetAttentionSeq())
		require.Equal(t, uint64(0), req1State.GetAckSeq())

		require.NoError(t, sink.PublishControlRequest(agent.ControlRequest{
			RequestID: "codex-async-question-call_2-0", Payload: q2Payload, NonBlocking: true,
		}))
		req2State := awaitAttention(t, events)
		require.Equal(t, uint64(2), req2State.GetAttentionSeq())
		require.Equal(t, uint64(0), req2State.GetAckSeq())

		r1 := requireLookupControlRequest(t, ctx, svc.Output, agentID, "codex-async-question-call_1-0")
		r2 := requireLookupControlRequest(t, ctx, svc.Output, agentID, "codex-async-question-call_2-0")

		resp, errs := answerControlGroup(t, d, &leapmuxv1.AnswerControlGroupRequest{
			AgentId:  agentID,
			ClientId: "tab-1",
			Items: []*leapmuxv1.AnswerControlGroupItem{
				{
					RequestId:  r1.RequestID,
					ClaimToken: r1.ClaimToken,
					Decision: &leapmuxv1.ControlDecision{Kind: &leapmuxv1.ControlDecision_Question{Question: &leapmuxv1.QuestionDecision{
						Answers: []*leapmuxv1.QuestionAnswer{{Selected: []string{"Red"}}},
					}}},
				},
				{
					RequestId:  r2.RequestID,
					ClaimToken: r2.ClaimToken,
					Decision: &leapmuxv1.ControlDecision{Kind: &leapmuxv1.ControlDecision_Question{Question: &leapmuxv1.QuestionDecision{
						Answers: []*leapmuxv1.QuestionAnswer{{CustomText: "Triangle"}},
					}}},
				},
			},
		})
		require.Empty(t, errs)
		require.Equal(t, leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_COMPLETED, resp.GetState())

		items, err := svc.SnapshotTabAttention(ctx, []string{agentID}, nil)
		require.NoError(t, err)
		require.Len(t, items, 1)
		assert.Equal(t, uint64(2), items[0].GetAttentionSeq())
		assert.Equal(t, items[0].GetAttentionSeq(), items[0].GetAckSeq(), "AnswerControlGroup clearing the last requests must ack INPUT attention")

		ackState := awaitAttention(t, events)
		assert.Equal(t, agentID, ackState.GetTab().GetTabId())
		assert.Equal(t, uint64(2), ackState.GetAttentionSeq())
		assert.Equal(t, ackState.GetAttentionSeq(), ackState.GetAckSeq())
	})

	t.Run("AnswerControl acks INPUT attention when request clears", func(t *testing.T) {
		t.Parallel()
		const agentID = "agent-answer-ack"
		svc, _, _ := setupTestService(t)
		ctx := t.Context()
		require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
			ID: agentID, WorkingDir: t.TempDir(), AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
		}))

		events, stopSub := subscribeAttention(t, svc)
		defer stopSub()

		sink := newTestRootOutputSink(t, svc.Output, agentID, leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX)
		require.NoError(t, sink.PublishControlRequest(agent.ControlRequest{
			RequestID: "jsonrpc:7",
			Payload: []byte(`{
				"jsonrpc":"2.0",
				"id":7,
				"method":"item/tool/requestUserInput",
				"params":{"questions":[{"header":"Task","id":"task"}]}
			}`),
		}))
		reqState := awaitAttention(t, events)
		require.Equal(t, uint64(1), reqState.GetAttentionSeq())
		require.Equal(t, uint64(0), reqState.GetAckSeq())

		_, err := svc.Agents.StartAgentWith(ctx, agent.Options{
			AgentID:    agentID,
			Options:    map[string]string{agent.OptionIDModel: "opus"},
			WorkingDir: t.TempDir(),
		}, sink, claudetest.StartEcho)
		require.NoError(t, err)
		defer svc.Agents.StopAgent(agentID)

		pending := requireLookupControlRequest(t, ctx, svc.Output, agentID, "jsonrpc:7")
		state, errText := deliverControlAnswerForTest(t, svc, agentID, "jsonrpc:7", workerAnswer{
			claimToken: pending.ClaimToken,
			content:    []byte(`{"jsonrpc":"2.0","id":"jsonrpc:7","result":{"answers":{"task":{"answers":["Done"]}}}}`),
		})
		require.Empty(t, errText)
		require.Equal(t, leapmuxv1.ControlResponseState_CONTROL_RESPONSE_STATE_COMPLETED, state)

		remaining, err := svc.Output.ListControlRequests(ctx, agentID)
		require.NoError(t, err)
		require.Empty(t, remaining)

		items, err := svc.SnapshotTabAttention(ctx, []string{agentID}, nil)
		require.NoError(t, err)
		require.Len(t, items, 1)
		assert.Equal(t, uint64(1), items[0].GetAttentionSeq())
		assert.Equal(t, items[0].GetAttentionSeq(), items[0].GetAckSeq(), "AnswerControl clearing the last request must ack INPUT attention")

		ackState := awaitAttention(t, events)
		assert.Equal(t, agentID, ackState.GetTab().GetTabId())
		assert.Equal(t, uint64(1), ackState.GetAttentionSeq())
		assert.Equal(t, ackState.GetAttentionSeq(), ackState.GetAckSeq())
	})
}

func TestControlClear_PreservesHigherSeverityAndRemainingRequests(t *testing.T) {
	t.Parallel()

	t.Run("multiple pending requests stay unacked until the last request clears", func(t *testing.T) {
		t.Parallel()
		const agentID = "agent-multi-req"
		svc, _, _ := setupTestService(t)
		seedAgent(t, svc, agentID)
		sink, err := svc.Output.NewRootSink(agentID, leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE)
		require.NoError(t, err)

		require.NoError(t, sink.PublishControlRequest(agent.ControlRequest{RequestID: "req-1", Payload: []byte(`{"ask":1}`)}))
		require.NoError(t, sink.PublishControlRequest(agent.ControlRequest{RequestID: "req-2", Payload: []byte(`{"ask":2}`)}))

		sink.CancelControlRequest("req-1")
		items, err := svc.SnapshotTabAttention(t.Context(), []string{agentID}, nil)
		require.NoError(t, err)
		require.Len(t, items, 1)
		assert.Equal(t, uint64(2), items[0].GetAttentionSeq())
		assert.Equal(t, uint64(0), items[0].GetAckSeq(), "ack_seq must stay 0 while req-2 is still pending")

		sink.CancelControlRequest("req-2")
		items, err = svc.SnapshotTabAttention(t.Context(), []string{agentID}, nil)
		require.NoError(t, err)
		require.Len(t, items, 1)
		assert.Equal(t, uint64(2), items[0].GetAttentionSeq())
		assert.Equal(t, uint64(2), items[0].GetAckSeq(), "ack_seq must advance once the final request clears")
	})

	t.Run("prior unacked ERROR row is preserved when a control request clears", func(t *testing.T) {
		t.Parallel()
		const agentID = "agent-error-preserved"
		svc, _, _ := setupTestService(t)
		seedAgent(t, svc, agentID)
		sink, err := svc.Output.NewRootSink(agentID, leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE)
		require.NoError(t, err)

		svc.RecordTabAttention(t.Context(), leapmuxv1.TabType_TAB_TYPE_AGENT, agentID, leapmuxv1.TabAttentionKind_TAB_ATTENTION_KIND_ERROR, nil)
		require.NoError(t, sink.PublishControlRequest(agent.ControlRequest{RequestID: "req-1", Payload: []byte(`{"ask":1}`)}))
		sink.CancelControlRequest("req-1")

		items, err := svc.SnapshotTabAttention(t.Context(), []string{agentID}, nil)
		require.NoError(t, err)
		require.Len(t, items, 1)
		assert.Equal(t, leapmuxv1.TabAttentionKind_TAB_ATTENTION_KIND_ERROR, items[0].GetKind())
		assert.Equal(t, uint64(2), items[0].GetAttentionSeq())
		assert.Equal(t, uint64(0), items[0].GetAckSeq(), "clearing a control request must never ack an unacked ERROR row")
	})

	t.Run("reconcileInputTabAttention is a quiet no-op with no tab_attention row", func(t *testing.T) {
		t.Parallel()
		const agentID = "agent-no-row"
		svc, _, _ := setupTestService(t)
		seedAgent(t, svc, agentID)

		svc.reconcileInputTabAttention(t.Context(), agentID, false)

		items, err := svc.SnapshotTabAttention(t.Context(), []string{agentID}, nil)
		require.NoError(t, err)
		assert.Empty(t, items)
	})
}

func TestControlRequest_CancelBeforeRecordLeavesNoStaleInput(t *testing.T) {
	t.Parallel()

	const agentID = "agent-cancel-before-record"
	svc, _, _ := setupTestService(t)
	seedAgent(t, svc, agentID)

	// Simulate onControlsChanged(..., true) firing after the request was already canceled:
	// zero pending control requests remain, so reconcileInputTabAttention writes nothing.
	svc.reconcileInputTabAttention(t.Context(), agentID, true)

	items, err := svc.SnapshotTabAttention(t.Context(), []string{agentID}, nil)
	require.NoError(t, err)
	assert.Empty(t, items, "reconcileInputTabAttention must not create a stale INPUT row when no requests are pending")
}

func TestControlPublication_NotifiesControlsChangedOnceWithRequestedFlag(t *testing.T) {
	t.Parallel()

	const agentID = "agent-single-controls-callback"
	svc, _, _ := setupTestService(t)
	seedAgent(t, svc, agentID)

	var events []bool
	prev := svc.Output.onControlsChanged
	svc.Output.onControlsChanged = func(id string, requested bool) {
		if id == agentID {
			events = append(events, requested)
		}
		if prev != nil {
			prev(id, requested)
		}
	}

	sink, err := svc.Output.NewRootSink(agentID, leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE)
	require.NoError(t, err)
	require.NoError(t, sink.PublishControlRequest(agent.ControlRequest{RequestID: "req-1", Payload: []byte(`{"ask":1}`)}))
	sink.CancelControlRequest("req-1")

	assert.Equal(t, []bool{true, false}, events)
	items, err := svc.SnapshotTabAttention(t.Context(), []string{agentID}, nil)
	require.NoError(t, err)
	require.Len(t, items, 1)
	assert.Equal(t, items[0].GetAttentionSeq(), items[0].GetAckSeq())
}
