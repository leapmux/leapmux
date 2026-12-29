package service

import (
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/authscope"
	"github.com/leapmux/leapmux/internal/util/sqltime"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/leapmux/leapmux/internal/worker/agent/providers"
	"github.com/leapmux/leapmux/internal/worker/bgtask"
	"github.com/leapmux/leapmux/internal/worker/channel"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/leapmux/leapmux/internal/worker/gitutil"
	"github.com/leapmux/leapmux/internal/worker/inputqueue"
	"github.com/leapmux/leapmux/util/repopaths"
)

func registryWithForkSupport(t *testing.T, overrides map[leapmuxv1.AgentProvider]bool) *agent.Registry {
	t.Helper()
	regs := providers.Registrations()
	for i := range regs {
		if supports, ok := overrides[regs[i].Provider]; ok {
			regs[i].Fork.ActiveSource = supports
			regs[i].Fork.StoredSource = supports
		}
	}
	r, err := agent.NewRegistry(regs...)
	require.NoError(t, err)
	return r
}

type forkCapableTestAgent struct {
	agenttest.IdleAgent
	supportsFork bool
}

func (a forkCapableTestAgent) SupportsNativeFork() bool { return a.supportsFork }

func openAgentAs(t *testing.T, d testRPCDispatcher, caller channel.Caller, req *leapmuxv1.OpenAgentRequest) *testResponseWriter {
	t.Helper()
	payload, err := proto.Marshal(req)
	assert.NoError(t, err)
	writer := newTestWriter()
	dispatchTestRequest(d, context.Background(), caller, &leapmuxv1.InnerRpcRequest{
		Method:  leapmuxv1connect.WorkerAgentServiceOpenAgentProcedure,
		Payload: payload,
	}, writer)
	return writer
}

func decodeOpenAgentResponse(t *testing.T, writer *testResponseWriter) *leapmuxv1.OpenAgentResponse {
	t.Helper()
	require.Empty(t, writer.errors, "unexpected RPC errors: %+v", writer.errors)
	require.Len(t, writer.responses, 1)
	var resp leapmuxv1.OpenAgentResponse
	require.NoError(t, proto.Unmarshal(writer.responses[0].GetPayload(), &resp))
	return &resp
}

func listAgentInfo(t *testing.T, d testRPCDispatcher, tabID string) *leapmuxv1.AgentInfo {
	t.Helper()
	writer := newTestWriter()
	dispatch(d, leapmuxv1connect.WorkerAgentServiceListAgentsProcedure, &leapmuxv1.ListAgentsRequest{
		TabIds: []string{tabID},
	}, writer)
	require.Empty(t, writer.errors)
	require.Len(t, writer.responses, 1)
	var resp leapmuxv1.ListAgentsResponse
	require.NoError(t, proto.Unmarshal(writer.responses[0].GetPayload(), &resp))
	require.Len(t, resp.GetAgents(), 1)
	return resp.GetAgents()[0]
}

func TestOpenAgentSpawnedByAgentLineage(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	svc, dispatcher, _ := setupTestService(t)
	t.Cleanup(func() { drainAllInFlight(svc) })
	svc.startAgentFn = func(context.Context, agent.Options, agent.ProviderServices) (map[string]string, error) {
		return nil, nil
	}

	const spawnerID = "spawner-agent"
	workingDir := t.TempDir()
	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
		ID:            spawnerID,
		WorkingDir:    workingDir,
		Title:         "Coordinator",
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
	}))
	require.NoError(t, svc.Queries.CreateTerminal(ctx, db.CreateTerminalParams{
		ID:            "terminal-1",
		WorkingDir:    workingDir,
		ShellStartDir: workingDir,
		Shell:         "/bin/sh",
		Title:         "Shell",
		Cols:          80,
		Rows:          24,
		Screen:        []byte{},
	}))

	// 1. Local agent tab caller without InitialMessage stamps spawned_by_agent_id.
	respNoMsg := decodeOpenAgentResponse(t, openAgentAs(t, dispatcher, agentTabCaller(spawnerID), &leapmuxv1.OpenAgentRequest{
		Launch: &leapmuxv1.AgentLaunch{
			WorkingDir:    workingDir,
			AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_DEVIN,
		},
		Title: "Worker A",
	}))
	workerAID := respNoMsg.GetAgent().GetId()
	assert.Equal(t, spawnerID, respNoMsg.GetAgent().GetSpawnedByAgentId())
	assert.Equal(t, spawnerID, listAgentInfo(t, dispatcher, workerAID).GetSpawnedByAgentId())

	rowA, err := svc.Queries.GetAgentByID(ctx, workerAID)
	require.NoError(t, err)
	assert.Equal(t, spawnerID, rowA.SpawnedByAgentID)

	// 2. Local agent tab caller WITH InitialMessage stamps both spawned_by_agent_id and queue sender.
	respWithMsg := decodeOpenAgentResponse(t, openAgentAs(t, dispatcher, agentTabCaller(spawnerID), &leapmuxv1.OpenAgentRequest{
		Launch: &leapmuxv1.AgentLaunch{
			WorkingDir:    workingDir,
			AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_DEVIN,
		},
		Title:            "Worker B",
		InitialMessage:   new("Investigate failure"),
		InitialMessageId: new("init-msg-1"),
	}))
	workerBID := respWithMsg.GetAgent().GetId()
	assert.Equal(t, spawnerID, respWithMsg.GetAgent().GetSpawnedByAgentId())

	snap, err := svc.InputQueue.Snapshot(ctx, workerBID)
	require.NoError(t, err)
	require.Len(t, snap.Items, 1)
	require.NotNil(t, snap.Items[0].Sender)
	assert.Equal(t, spawnerID, snap.Items[0].Sender.TabID)

	spawnedRows, err := svc.Queries.ListAgentsBySpawnedBy(ctx, spawnerID)
	require.NoError(t, err)
	require.Len(t, spawnedRows, 2)
	assert.ElementsMatch(t, []string{workerAID, workerBID}, []string{spawnedRows[0].ID, spawnedRows[1].ID})

	// 3. Relayed sibling-Worker agent caller stamps spawned_by_agent_id.
	relayedResp := decodeOpenAgentResponse(t, openAgentAs(t, dispatcher,
		relayedCaller("remote-agent-9", codexAgent("remote-agent-9")),
		&leapmuxv1.OpenAgentRequest{
			Launch: &leapmuxv1.AgentLaunch{
				WorkingDir:    workingDir,
				AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_DEVIN,
			},
			Title: "Relayed Worker",
		}))
	assert.Equal(t, "remote-agent-9", relayedResp.GetAgent().GetSpawnedByAgentId())

	// 4. Browser/CLI caller (empty SourceTabID) leaves spawned_by_agent_id empty.
	browserResp := decodeOpenAgentResponse(t, openAgentAs(t, dispatcher,
		channel.NewCaller(svc.RegisteredBy(), authscope.UnscopedGrant()),
		&leapmuxv1.OpenAgentRequest{
			Launch: &leapmuxv1.AgentLaunch{
				WorkingDir:    workingDir,
				AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_DEVIN,
			},
			Title: "Browser Agent",
		}))
	assert.Empty(t, browserResp.GetAgent().GetSpawnedByAgentId())

	// 5. A terminal tab that the user opened leaves spawned_by_agent_id empty.
	termResp := decodeOpenAgentResponse(t, openAgentAs(t, dispatcher,
		tabCaller("terminal-1"),
		&leapmuxv1.OpenAgentRequest{
			Launch: &leapmuxv1.AgentLaunch{
				WorkingDir:    workingDir,
				AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_DEVIN,
			},
			Title: "Terminal Spawned Agent",
		}))
	assert.Empty(t, termResp.GetAgent().GetSpawnedByAgentId())
}

func TestOpenAgentForkSourceClonesTranscriptTodosAndChildren(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	provider := leapmuxv1.AgentProvider_AGENT_PROVIDER_DEVIN
	reg := registryWithForkSupport(t, map[leapmuxv1.AgentProvider]bool{provider: true})
	svc, dispatcher, _ := setupTestService(t, withRegistry(reg))
	t.Cleanup(func() { drainAllInFlight(svc) })

	capturedCh := make(chan agent.Options, 1)
	svc.startAgentFn = func(_ context.Context, opts agent.Options, _ agent.ProviderServices) (map[string]string, error) {
		capturedCh <- opts
		return nil, nil
	}

	sourceDir := t.TempDir()
	targetDir := t.TempDir()
	const sourceID = "fork-source"
	const spawnerID = "spawner-root"
	const sourceSessionID = "native-session-src-1"

	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
		ID:            spawnerID,
		WorkingDir:    sourceDir,
		Title:         "Spawner",
		AgentProvider: provider,
	}))

	// Seed an OPEN source agent (must stay open to verify no unique-index collision).
	seedTranscriptSource(t, svc, sourceID, sourceDir, sourceSessionID, provider, false)
	require.NoError(t, svc.Queries.UpdateAgentPlan(ctx, db.UpdateAgentPlanParams{
		PlanFilePath: "/tmp/plan.md",
		PlanTitle:    "Refactor Plan",
		ID:           sourceID,
	}))
	now := sqltime.NewSQLiteTime(time.Now().UTC().Truncate(time.Millisecond))
	require.NoError(t, svc.Queries.UpdateAgentGoal(ctx, db.UpdateAgentGoalParams{
		GoalNativeID:     "goal-1",
		GoalObjective:    "Keep this goal out of fork",
		GoalStatus:       leapmuxv1.AgentGoalStatus_AGENT_GOAL_STATUS_ACTIVE,
		GoalStatusDetail: "running",
		GoalCreatedAt:    sqltime.SQLiteNullTimeOf(now.Time),
		GoalUpdatedAt:    sqltime.SQLiteNullTimeOf(now.Time),
		ID:               sourceID,
	}))

	// Messages + turn_end + retraction on source root.
	for _, msg := range []struct {
		id      string
		source  leapmuxv1.MessageSource
		content string
		key     string
	}{
		{"src-m1", leapmuxv1.MessageSource_MESSAGE_SOURCE_USER, `{"type":"user","text":"hello"}`, "k-1"},
		{"src-m2", leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT, `{"type":"assistant","text":"world"}`, "k-2"},
	} {
		_, err := svc.Queries.CreateMessage(ctx, db.CreateMessageParams{
			ID: msg.id, AgentID: sourceID, AgentSessionID: sourceSessionID,
			Source: msg.source, Content: []byte(msg.content),
			ContentCompression:             leapmuxv1.ContentCompression_CONTENT_COMPRESSION_NONE,
			SupplementalContentCompression: leapmuxv1.ContentCompression_CONTENT_COMPRESSION_NONE,
			IdempotencyKey:                 msg.key,
			CreatedAt:                      now,
		})
		require.NoError(t, err)
	}
	_, err := svc.Queries.ClaimAgentTurnEnd(ctx, db.ClaimAgentTurnEndParams{
		AgentID: sourceID, AgentSessionID: sourceSessionID, IdempotencyKey: "turn-end-1",
	})
	require.NoError(t, err)
	_, err = svc.Queries.RecordMessageRetraction(ctx, db.RecordMessageRetractionParams{
		AgentID: sourceID, AgentSessionID: sourceSessionID, IdempotencyKey: "retracted-1",
	})
	require.NoError(t, err)

	// Virtual child + child message + background task.
	const childID = "src-child-1"
	seedArchivedChildForResume(t, svc, sourceID, sourceID, childID, "child-1", 1, bgtask.StatusSucceeded)
	_, err = svc.Queries.CreateMessage(ctx, db.CreateMessageParams{
		ID: "child-m1", AgentID: childID, AgentSessionID: "child-sess-1",
		Source: leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT, Content: []byte(`{"text":"child output"}`),
		ContentCompression:             leapmuxv1.ContentCompression_CONTENT_COMPRESSION_NONE,
		SupplementalContentCompression: leapmuxv1.ContentCompression_CONTENT_COMPRESSION_NONE,
		CreatedAt:                      now,
	})
	require.NoError(t, err)

	// Todos on source root.
	require.NoError(t, svc.Queries.InsertAgentTodo(ctx, db.InsertAgentTodoParams{
		AgentID: sourceID, Seq: 1, TaskID: "t-1", Content: "First task",
		Status: leapmuxv1.TodoStatus_TODO_STATUS_COMPLETED,
	}))
	require.NoError(t, svc.Queries.InsertAgentTodo(ctx, db.InsertAgentTodoParams{
		AgentID: sourceID, Seq: 2, TaskID: "t-2", Content: "Second task",
		Status: leapmuxv1.TodoStatus_TODO_STATUS_IN_PROGRESS,
	}))

	// Live control request and queued input on source root (must NOT be cloned).
	_, err = svc.Queries.StoreControlRequest(ctx, db.StoreControlRequestParams{
		AgentID: sourceID, AgentSessionID: sourceSessionID, RequestID: "ctrl-1",
		Payload: []byte(`{"type":"control_request"}`), ClaimToken: "tok-1",
	})
	require.NoError(t, err)
	_, err = svc.InputQueue.SetPaused(ctx, sourceID, true)
	require.NoError(t, err)
	_, err = svc.InputQueue.Enqueue(ctx, inputqueue.NewItem{
		ID:      "queued-src-1",
		AgentID: sourceID,
		Kind:    leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE,
		Text:    "staged on source",
	})
	require.NoError(t, err)

	// Fork source into targetDir from spawnerID.
	resp := decodeOpenAgentResponse(t, openAgentAs(t, dispatcher, agentTabCaller(spawnerID), &leapmuxv1.OpenAgentRequest{
		Launch: &leapmuxv1.AgentLaunch{
			WorkingDir:    targetDir,
			AgentProvider: provider,
		},
		Title: "Forked Tab",
		SessionSource: &leapmuxv1.OpenAgentRequest_ForkSource{
			ForkSource: &leapmuxv1.AgentForkSource{SourceAgentId: sourceID},
		},
	}))
	forkID := resp.GetAgent().GetId()
	require.NotEmpty(t, forkID)
	assert.NotEqual(t, sourceID, forkID)
	assert.Equal(t, sourceID, resp.GetAgent().GetForkedFromAgentId())
	assert.Equal(t, spawnerID, resp.GetAgent().GetSpawnedByAgentId())
	assert.False(t, resp.GetAgent().GetSupportsFork(), "no confirmed native session yet before startup completes")

	// Startup receives fork options without a resume session ID.
	select {
	case opts := <-capturedCh:
		assert.Equal(t, agent.ForkSession(sourceSessionID, sourceDir), opts.Session)
		assert.Equal(t, sourceSessionID, opts.Session.ForkID())
		assert.Equal(t, sourceDir, opts.Session.ForkSourceWorkingDir())
		assert.Empty(t, opts.Session.ResumeID())
		assert.Equal(t, targetDir, opts.WorkingDir)
	case <-time.After(30 * time.Second):
		t.Fatal("startAgentFn was not invoked for forked agent")
	}
	drainAllInFlight(svc)

	// Verify DB row fields.
	forkRow, err := svc.Queries.GetAgentByID(ctx, forkID)
	require.NoError(t, err)
	assert.Equal(t, sourceID, forkRow.ForkedFromAgentID)
	assert.Equal(t, spawnerID, forkRow.SpawnedByAgentID)
	assert.Equal(t, int64(1), forkRow.Resumed)
	assert.Empty(t, forkRow.PendingResumeSessionID, "fork must not claim source session in pending_resume_session_id")
	assert.Equal(t, "/tmp/plan.md", forkRow.PlanFilePath)
	assert.Equal(t, "Refactor Plan", forkRow.PlanTitle)
	assert.Empty(t, forkRow.GoalObjective, "live goal must not be cloned")
	assert.Zero(t, forkRow.GoalStatus, "live goal status must not be cloned")

	// Verify cloned transcript messages and high-water mark.
	forkMsgs, err := svc.Queries.ListAllMessagesByAgentID(ctx, db.ListAllMessagesByAgentIDParams{AgentID: forkID, Seq: 0})
	require.NoError(t, err)
	require.Len(t, forkMsgs, 2)
	assert.Equal(t, []byte(`{"type":"user","text":"hello"}`), forkMsgs[0].Content)
	assert.Equal(t, []byte(`{"type":"assistant","text":"world"}`), forkMsgs[1].Content)
	nextSeq, err := svc.Queries.CreateMessage(ctx, db.CreateMessageParams{
		ID: "fork-m3", AgentID: forkID, AgentSessionID: "forked-session-2",
		Source: leapmuxv1.MessageSource_MESSAGE_SOURCE_USER, Content: []byte(`{"text":"new turn"}`),
		ContentCompression:             leapmuxv1.ContentCompression_CONTENT_COMPRESSION_NONE,
		SupplementalContentCompression: leapmuxv1.ContentCompression_CONTENT_COMPRESSION_NONE,
		CreatedAt:                      now,
	})
	require.NoError(t, err)
	assert.Equal(t, int64(3), nextSeq)

	// Verify cloned turn_ends and retractions.
	hasTurnEnd, err := svc.Queries.HasAgentTurnEnd(ctx, db.HasAgentTurnEndParams{
		AgentID: forkID, AgentSessionID: sourceSessionID, IdempotencyKey: "turn-end-1",
	})
	require.NoError(t, err)
	assert.True(t, hasTurnEnd)
	hasRetraction, err := svc.Queries.HasMessageRetraction(ctx, db.HasMessageRetractionParams{
		AgentID: forkID, AgentSessionID: sourceSessionID, IdempotencyKey: "retracted-1",
	})
	require.NoError(t, err)
	assert.True(t, hasRetraction)

	// Verify cloned virtual child tree + child messages + background tasks.
	descendants, err := svc.Queries.ListAgentDescendantsForResume(ctx, sql.NullString{String: forkID, Valid: true})
	require.NoError(t, err)
	require.Len(t, descendants, 1)
	assert.NotEqual(t, childID, descendants[0].ID)
	childMsgs, err := svc.Queries.ListAllMessagesByAgentID(ctx, db.ListAllMessagesByAgentIDParams{AgentID: descendants[0].ID, Seq: 0})
	require.NoError(t, err)
	require.Len(t, childMsgs, 2, "both the seeded archived child answer and the extra child message are cloned")
	assert.Equal(t, []byte(`{"text":"child output"}`), childMsgs[1].Content)
	forkTasks, err := svc.Queries.ListAllAgentBackgroundTasksForResume(ctx, forkID)
	require.NoError(t, err)
	require.Len(t, forkTasks, 1)
	assert.Equal(t, descendants[0].ID, forkTasks[0].ChildAgentID)

	// Verify cloned todos.
	forkTodos, err := svc.Queries.ListAgentTodosNewestFirst(ctx, db.ListAgentTodosNewestFirstParams{
		AgentID: forkID, Limit: 10,
	})
	require.NoError(t, err)
	require.Len(t, forkTodos, 2)
	assert.Equal(t, "Second task", forkTodos[0].Content)
	assert.Equal(t, "First task", forkTodos[1].Content)

	// Verify live control_requests and input queue were NOT cloned.
	forkControls, err := svc.Queries.ListControlRequestsByAgentID(ctx, forkID)
	require.NoError(t, err)
	assert.Empty(t, forkControls)
	forkQueue, err := svc.InputQueue.Snapshot(ctx, forkID)
	require.NoError(t, err)
	assert.Empty(t, forkQueue.Items)

	// Confirm the newly minted session ID on the forked agent and verify
	// resolveResumeSessionIDForAgent resumes it even without new user messages.
	require.NoError(t, svc.Queries.UpdateAgentSessionID(ctx, db.UpdateAgentSessionIDParams{
		ID: forkID, AgentSessionID: "forked-session-2",
	}))
	forkRow, err = svc.Queries.GetAgentByID(ctx, forkID)
	require.NoError(t, err)
	assert.Equal(t, "forked-session-2", svc.resolveResumeSessionIDForAgent(forkID, forkRow))
	assert.True(t, listAgentInfo(t, dispatcher, forkID).GetSupportsFork())
}

func TestOpenAgentForkSourceRejectsInvalidAndBusyStates(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	forkableProvider := leapmuxv1.AgentProvider_AGENT_PROVIDER_DEVIN
	unsupportedProvider := leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX
	reg := registryWithForkSupport(t, map[leapmuxv1.AgentProvider]bool{
		forkableProvider:    true,
		unsupportedProvider: false,
	})
	svc, dispatcher, _ := setupTestService(t, withRegistry(reg))
	t.Cleanup(func() { drainAllInFlight(svc) })
	svc.startAgentFn = func(context.Context, agent.Options, agent.ProviderServices) (map[string]string, error) {
		return nil, nil
	}

	workingDir := t.TempDir()
	// Idle forkable source.
	seedTranscriptSource(t, svc, "src-ok", workingDir, "sess-ok", forkableProvider, false)
	// Source without session ID.
	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
		ID: "src-no-session", WorkingDir: workingDir, AgentProvider: forkableProvider,
	}))
	// Virtual child source.
	require.NoError(t, svc.Queries.CreateChildAgent(ctx, db.CreateChildAgentParams{
		ID: "src-child", ParentAgentID: sql.NullString{String: "src-ok", Valid: true},
		SpawnSpanID: "sp-1", WorkingDir: workingDir, AgentProvider: forkableProvider,
	}))
	// Unsupported provider source.
	seedTranscriptSource(t, svc, "src-unsupported", workingDir, "sess-unsup", unsupportedProvider, false)

	// Busy WORKING source.
	seedTranscriptSource(t, svc, "src-working", workingDir, "sess-working", forkableProvider, false)
	svc.Agents.PutAgentForTest("src-working", agenttest.IdleAgent{})
	workingSink := newTestRootOutputSink(t, svc.Output, "src-working", forkableProvider)
	workingSink.UpdateSessionID("sess-working")
	workingSink.SetTurnState(agent.TurnState{Active: true}, 1)
	require.Equal(t, leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_WORKING,
		svc.Output.AgentActivitySnapshot("src-working", "src-working").State)

	// Busy WAITING_FOR_USER source (requires an active turn behind the pending prompt).
	seedTranscriptSource(t, svc, "src-waiting", workingDir, "sess-waiting", forkableProvider, false)
	svc.Agents.PutAgentForTest("src-waiting", agenttest.IdleAgent{})
	waitingSink := newTestRootOutputSink(t, svc.Output, "src-waiting", forkableProvider)
	waitingSink.UpdateSessionID("sess-waiting")
	waitingSink.SetTurnState(agent.TurnState{Active: true}, 1)
	publishStopControl(t, waitingSink, "req-wait-1")
	require.Equal(t, leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_WAITING_FOR_USER,
		svc.Output.AgentActivitySnapshot("src-waiting", "src-waiting").State)

	cases := []struct {
		name            string
		req             *leapmuxv1.OpenAgentRequest
		wantCode        codes.Code
		wantMsgContains string
	}{
		{
			name: "empty resume_session_id",
			req: &leapmuxv1.OpenAgentRequest{
				Launch: &leapmuxv1.AgentLaunch{
					WorkingDir:    workingDir,
					AgentProvider: forkableProvider,
				},
				SessionSource: &leapmuxv1.OpenAgentRequest_ResumeSessionId{ResumeSessionId: ""},
			},
			wantCode:        codes.InvalidArgument,
			wantMsgContains: "resume_session_id",
		},
		{
			name: "whitespace resume_session_id",
			req: &leapmuxv1.OpenAgentRequest{
				Launch: &leapmuxv1.AgentLaunch{
					WorkingDir:    workingDir,
					AgentProvider: forkableProvider,
				},
				SessionSource: &leapmuxv1.OpenAgentRequest_ResumeSessionId{ResumeSessionId: "   "},
			},
			wantCode:        codes.InvalidArgument,
			wantMsgContains: "resume_session_id",
		},
		{
			name: "empty source_agent_id",
			req: &leapmuxv1.OpenAgentRequest{
				Launch: &leapmuxv1.AgentLaunch{
					WorkingDir:    workingDir,
					AgentProvider: forkableProvider,
				},
				SessionSource: &leapmuxv1.OpenAgentRequest_ForkSource{
					ForkSource: &leapmuxv1.AgentForkSource{SourceAgentId: "   "},
				},
			},
			wantCode:        codes.InvalidArgument,
			wantMsgContains: "source_agent_id",
		},
		{
			name: "unknown source agent",
			req: &leapmuxv1.OpenAgentRequest{
				Launch: &leapmuxv1.AgentLaunch{
					WorkingDir:    workingDir,
					AgentProvider: forkableProvider,
				},
				SessionSource: &leapmuxv1.OpenAgentRequest_ForkSource{
					ForkSource: &leapmuxv1.AgentForkSource{SourceAgentId: "does-not-exist"},
				},
			},
			wantCode:        codes.NotFound,
			wantMsgContains: "not found",
		},
		{
			name: "virtual child source",
			req: &leapmuxv1.OpenAgentRequest{
				Launch: &leapmuxv1.AgentLaunch{
					WorkingDir:    workingDir,
					AgentProvider: forkableProvider,
				},
				SessionSource: &leapmuxv1.OpenAgentRequest_ForkSource{
					ForkSource: &leapmuxv1.AgentForkSource{SourceAgentId: "src-child"},
				},
			},
			wantCode:        codes.FailedPrecondition,
			wantMsgContains: "virtual child",
		},
		{
			name: "provider mismatch",
			req: &leapmuxv1.OpenAgentRequest{
				Launch: &leapmuxv1.AgentLaunch{
					WorkingDir:    workingDir,
					AgentProvider: unsupportedProvider,
				},
				SessionSource: &leapmuxv1.OpenAgentRequest_ForkSource{
					ForkSource: &leapmuxv1.AgentForkSource{SourceAgentId: "src-ok"},
				},
			},
			wantCode:        codes.InvalidArgument,
			wantMsgContains: "does not match",
		},
		{
			name: "busy working source",
			req: &leapmuxv1.OpenAgentRequest{
				Launch: &leapmuxv1.AgentLaunch{
					WorkingDir:    workingDir,
					AgentProvider: forkableProvider,
				},
				SessionSource: &leapmuxv1.OpenAgentRequest_ForkSource{
					ForkSource: &leapmuxv1.AgentForkSource{SourceAgentId: "src-working"},
				},
			},
			wantCode:        codes.FailedPrecondition,
			wantMsgContains: "is busy",
		},
		{
			name: "busy waiting for user source",
			req: &leapmuxv1.OpenAgentRequest{
				Launch: &leapmuxv1.AgentLaunch{
					WorkingDir:    workingDir,
					AgentProvider: forkableProvider,
				},
				SessionSource: &leapmuxv1.OpenAgentRequest_ForkSource{
					ForkSource: &leapmuxv1.AgentForkSource{SourceAgentId: "src-waiting"},
				},
			},
			wantCode:        codes.FailedPrecondition,
			wantMsgContains: "is busy",
		},
		{
			name: "missing native session id",
			req: &leapmuxv1.OpenAgentRequest{
				Launch: &leapmuxv1.AgentLaunch{
					WorkingDir:    workingDir,
					AgentProvider: forkableProvider,
				},
				SessionSource: &leapmuxv1.OpenAgentRequest_ForkSource{
					ForkSource: &leapmuxv1.AgentForkSource{SourceAgentId: "src-no-session"},
				},
			},
			wantCode:        codes.FailedPrecondition,
			wantMsgContains: "no native session",
		},
		{
			name: "unsupported provider",
			req: &leapmuxv1.OpenAgentRequest{
				Launch: &leapmuxv1.AgentLaunch{
					WorkingDir:    workingDir,
					AgentProvider: unsupportedProvider,
				},
				SessionSource: &leapmuxv1.OpenAgentRequest_ForkSource{
					ForkSource: &leapmuxv1.AgentForkSource{SourceAgentId: "src-unsupported"},
				},
			},
			wantCode:        codes.FailedPrecondition,
			wantMsgContains: "does not support native conversation-history forking",
		},
	}

	caller := channel.NewCaller(svc.RegisteredBy(), authscope.UnscopedGrant())
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			w := openAgentAs(t, dispatcher, caller, tc.req)
			assert.Empty(t, w.responses)
			require.Len(t, w.errors, 1)
			assert.Equal(t, int32(tc.wantCode), w.errors[0].code)
			assert.Contains(t, w.errors[0].message, tc.wantMsgContains)
			if tc.wantCode == codes.FailedPrecondition {
				assert.Equal(t, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_TAB_CREATION_REFUSED, w.errors[0].reason)
			}
			assert.NotContains(t, w.errors[0].message, "--fresh", "worker RPC errors must stay surface-agnostic")
		})
	}
}

func TestAgentSupportsForkStaticAndDynamicCapability(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	staticTrue := leapmuxv1.AgentProvider_AGENT_PROVIDER_DEVIN
	staticFalse := leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX
	reg := registryWithForkSupport(t, map[leapmuxv1.AgentProvider]bool{
		staticTrue:  true,
		staticFalse: false,
	})
	svc, dispatcher, _ := setupTestService(t, withRegistry(reg))
	t.Cleanup(func() { drainAllInFlight(svc) })
	svc.startAgentFn = func(context.Context, agent.Options, agent.ProviderServices) (map[string]string, error) {
		return nil, nil
	}

	workingDir := t.TempDir()
	// Static false provider with live ForkCapable returning true -> supports fork.
	seedTranscriptSource(t, svc, "dyn-true", workingDir, "sess-dyn-true", staticFalse, false)
	assert.False(t, listAgentInfo(t, dispatcher, "dyn-true").GetSupportsFork())
	svc.Agents.PutAgentForTest("dyn-true", forkCapableTestAgent{supportsFork: true})
	assert.True(t, listAgentInfo(t, dispatcher, "dyn-true").GetSupportsFork())

	caller := channel.NewCaller(svc.RegisteredBy(), authscope.UnscopedGrant())
	resp := decodeOpenAgentResponse(t, openAgentAs(t, dispatcher, caller, &leapmuxv1.OpenAgentRequest{
		Launch: &leapmuxv1.AgentLaunch{
			WorkingDir:    workingDir,
			AgentProvider: staticFalse,
		},
		SessionSource: &leapmuxv1.OpenAgentRequest_ForkSource{
			ForkSource: &leapmuxv1.AgentForkSource{SourceAgentId: "dyn-true"},
		},
	}))
	assert.Equal(t, "dyn-true", resp.GetAgent().GetForkedFromAgentId())

	// Static true provider overridden by live ForkCapable returning false -> does not support fork.
	seedTranscriptSource(t, svc, "dyn-false", workingDir, "sess-dyn-false", staticTrue, false)
	assert.True(t, listAgentInfo(t, dispatcher, "dyn-false").GetSupportsFork())
	svc.Agents.PutAgentForTest("dyn-false", forkCapableTestAgent{supportsFork: false})
	assert.False(t, listAgentInfo(t, dispatcher, "dyn-false").GetSupportsFork())

	wRefused := openAgentAs(t, dispatcher, caller, &leapmuxv1.OpenAgentRequest{
		Launch: &leapmuxv1.AgentLaunch{
			WorkingDir:    workingDir,
			AgentProvider: staticTrue,
		},
		SessionSource: &leapmuxv1.OpenAgentRequest_ForkSource{
			ForkSource: &leapmuxv1.AgentForkSource{SourceAgentId: "dyn-false"},
		},
	})
	require.Len(t, wRefused.errors, 1)
	assert.Equal(t, int32(codes.FailedPrecondition), wRefused.errors[0].code)

	// Virtual child on static-true provider -> never supports fork.
	require.NoError(t, svc.Queries.CreateChildAgent(ctx, db.CreateChildAgentParams{
		ID: "child-static-true", ParentAgentID: sql.NullString{String: "dyn-false", Valid: true},
		SpawnSpanID: "sp-child", WorkingDir: workingDir, AgentProvider: staticTrue, AgentSessionID: "sess-child",
	}))
	assert.False(t, listAgentInfo(t, dispatcher, "child-static-true").GetSupportsFork())
}

func TestRestoreAgentCreationForFork(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"before session confirmation preserves fork intent", "after session confirmation switches to resume", "changed source refuses recovery"} {
		confirmed := name == "after session confirmation switches to resume"
		changed := name == "changed source refuses recovery"
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ctx := t.Context()
			svc, _, _ := setupTestService(t)
			t.Cleanup(func() { drainAllInFlight(svc) })

			capturedCh := make(chan agent.Options, 1)
			svc.startAgentFn = func(_ context.Context, opts agent.Options, _ agent.ProviderServices) (map[string]string, error) {
				capturedCh <- opts
				return nil, nil
			}

			targetDir := t.TempDir()
			sourceDir := t.TempDir()
			seedTranscriptSource(t, svc, "orig-agent", sourceDir, "source-session-id", leapmuxv1.AgentProvider_AGENT_PROVIDER_DEVIN, false)
			tabID := "restored-fork-agent"
			require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
				ID:                tabID,
				WorkingDir:        targetDir,
				Title:             "Restored Fork",
				AgentProvider:     leapmuxv1.AgentProvider_AGENT_PROVIDER_DEVIN,
				Resumed:           1,
				ForkedFromAgentID: "orig-agent",
				Options:           marshalOptions(OptionMap{contracts.DevinConfigThoughtLevel: "high"}),
			}))
			if confirmed {
				require.NoError(t, svc.Queries.UpdateAgentSessionID(ctx, db.UpdateAgentSessionIDParams{
					ID: tabID, AgentSessionID: "confirmed-fork-session",
				}))
			}

			savedRuntime := agentCreationRuntime{
				Startup: creationStartupIntent{
					Plan: gitModePlan{Mode: gitModeUseCurrent, WorkingDir: targetDir, PlannedWorkingDir: targetDir},
				},
				Session:      agent.ForkSession("source-session-id", sourceDir),
				Options:      OptionMap{},
				DefaultedIDs: map[string]bool{},
			}
			if changed {
				require.NoError(t, svc.Queries.UpdateAgentSessionID(ctx, db.UpdateAgentSessionIDParams{ID: "orig-agent", AgentSessionID: "replacement"}))
			}
			runtimeBytes, err := json.Marshal(savedRuntime)
			require.NoError(t, err)

			pub := &leapmuxv1.TabPublication{
				Creation: &leapmuxv1.TabCreation{TabId: tabID},
				TabType:  leapmuxv1.TabType_TAB_TYPE_AGENT,
			}
			pubBytes, err := proto.Marshal(pub)
			require.NoError(t, err)
			published := &leapmuxv1.PublishedTab{
				Tab: &leapmuxv1.TabIdent{TabId: tabID, TabType: leapmuxv1.TabType_TAB_TYPE_AGENT},
			}
			publishedBytes, err := proto.Marshal(&leapmuxv1.PublishTabResponse{Outcome: &leapmuxv1.PublishTabResponse_Published{Published: published}})
			require.NoError(t, err)
			reqBytes, err := proto.Marshal(&leapmuxv1.OpenAgentRequest{
				Launch: &leapmuxv1.AgentLaunch{
					WorkingDir: targetDir, PermissionPreset: agent.PermissionPresetBypass,
				},
			})
			require.NoError(t, err)

			caller := channel.NewCaller(svc.RegisteredBy(), authscope.UnscopedGrant())
			require.NoError(t, svc.Queries.InsertTabCreation(ctx, db.InsertTabCreationParams{
				UserID:             caller.UserID.String(),
				WorkerID:           svc.WorkerID,
				TabID:              tabID,
				TabType:            int64(leapmuxv1.TabType_TAB_TYPE_AGENT),
				RequestHash:        make([]byte, 32),
				RequestPayload:     reqBytes,
				PublicationPayload: pubBytes,
				RuntimePayload:     runtimeBytes,
				PublicationResult:  publishedBytes,
				State:              creationPublished,
			}))
			record, err := svc.Queries.GetTabCreation(ctx, db.GetTabCreationParams{
				UserID: caller.UserID.String(), WorkerID: svc.WorkerID, TabID: tabID,
			})
			require.NoError(t, err)

			op := &creationOperation{
				coordinator: svc.creations,
				caller:      caller,
				record:      &record,
				publication: pub,
				persisted:   true,
			}
			writer := newTestWriter()
			svc.restoreAgentCreation(op, writer)
			require.Empty(t, writer.errors, "unexpected restore errors: %+v", writer.errors)

			if changed {
				svc.AgentStartup.WaitForInFlight()
				latest, err := svc.Queries.GetAgentByID(ctx, tabID)
				require.NoError(t, err)
				assert.Contains(t, latest.StartupError, "source conversation changed")
				assert.Empty(t, capturedCh)
				return
			}
			select {
			case opts := <-capturedCh:
				assert.Equal(t, agent.PermissionPresetBypass, opts.RequiredPermissionPreset.GetKind())
				assert.Equal(t, "high", opts.Get(contracts.DevinConfigThoughtLevel))
				if confirmed {
					assert.Equal(t, agent.ResumeSession("confirmed-fork-session"), opts.Session)
				} else {
					assert.Equal(t, agent.ForkSession("source-session-id", sourceDir), opts.Session)
				}
			case <-time.After(30 * time.Second):
				t.Fatal("startAgentFn was not invoked by restoreAgentCreation")
			}
			drainAllInFlight(svc)
		})
	}
}

func TestRelaunchForStartupSettingsChange_ForkSessionHandling(t *testing.T) {
	t.Parallel()
	for _, confirmed := range []bool{true, false} {
		name := "confirmed session switches to resume and clears fork options"
		if !confirmed {
			name = "unconfirmed session preserves fork options"
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ctx := t.Context()
			svc, _, _ := setupTestService(t)
			t.Cleanup(func() { drainAllInFlight(svc) })

			provider := leapmuxv1.AgentProvider_AGENT_PROVIDER_DEVIN
			workingDir := t.TempDir()
			sourceDir := t.TempDir()
			const agentID = "fork-relaunch-agent"

			require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
				ID:                agentID,
				WorkingDir:        workingDir,
				Title:             "Fork Relaunch",
				AgentProvider:     provider,
				Resumed:           1,
				ForkedFromAgentID: "orig-agent",
			}))
			if confirmed {
				require.NoError(t, svc.Queries.UpdateAgentSessionID(ctx, db.UpdateAgentSessionIDParams{
					ID: agentID, AgentSessionID: "confirmed-fork-session",
				}))
			}
			fallback, err := svc.Queries.GetAgentByID(ctx, agentID)
			require.NoError(t, err)

			restartCalls := 0
			var restarted agent.Options
			svc.startAgentFn = mockAgentStarter(t, svc, func(opts agent.Options) {
				restartCalls++
				restarted = opts
			})
			t.Cleanup(func() { svc.Agents.StopAgent(agentID) })

			relaunchOpts := svc.baseAgentOptions(agentID, workingDir, provider)
			relaunchOpts.Session = agent.ForkSession("source-session-id", sourceDir)

			_, running := svc.relaunchForStartupSettingsChange(agentID, provider, relaunchOpts, fallback)
			require.True(t, running)
			require.Equal(t, 1, restartCalls)

			if confirmed {
				assert.Equal(t, agent.ResumeSession("confirmed-fork-session"), restarted.Session)
			} else {
				assert.Equal(t, agent.ForkSession("source-session-id", sourceDir), restarted.Session)
			}
		})
	}

	t.Run("stale fallback without session ID re-reads confirmed session under LockAgent", func(t *testing.T) {
		t.Parallel()
		ctx := t.Context()
		svc, _, _ := setupTestService(t)
		t.Cleanup(func() { drainAllInFlight(svc) })

		provider := leapmuxv1.AgentProvider_AGENT_PROVIDER_DEVIN
		workingDir := t.TempDir()
		sourceDir := t.TempDir()
		const agentID = "fork-relaunch-stale-fallback"

		require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
			ID:                agentID,
			WorkingDir:        workingDir,
			Title:             "Fork Relaunch Stale",
			AgentProvider:     provider,
			Resumed:           1,
			ForkedFromAgentID: "orig-agent",
		}))
		// Capture fallback before session ID confirmation lands.
		staleFallback, err := svc.Queries.GetAgentByID(ctx, agentID)
		require.NoError(t, err)
		require.Empty(t, staleFallback.AgentSessionID)

		// Simulate UpdateSessionID landing after releaseHandoff and before LockAgent.
		require.NoError(t, svc.Queries.UpdateAgentSessionID(ctx, db.UpdateAgentSessionIDParams{
			ID: agentID, AgentSessionID: "confirmed-after-handoff",
		}))

		restartCalls := 0
		var restarted agent.Options
		svc.startAgentFn = mockAgentStarter(t, svc, func(opts agent.Options) {
			restartCalls++
			restarted = opts
		})
		t.Cleanup(func() { svc.Agents.StopAgent(agentID) })

		relaunchOpts := svc.baseAgentOptions(agentID, workingDir, provider)
		relaunchOpts.Session = agent.ForkSession("source-session-id", sourceDir)

		_, running := svc.relaunchForStartupSettingsChange(agentID, provider, relaunchOpts, staleFallback)
		require.True(t, running)
		require.Equal(t, 1, restartCalls)
		assert.Equal(t, agent.ResumeSession("confirmed-after-handoff"), restarted.Session)
	})
}

func TestOpenAgentForkSourceReadsSnapshotUnderTranscriptMutex(t *testing.T) {
	t.Parallel()

	for _, closed := range []bool{false, true} {
		name := "open source"
		if closed {
			name = "closed source"
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ctx := t.Context()
			provider := leapmuxv1.AgentProvider_AGENT_PROVIDER_DEVIN
			reg := registryWithForkSupport(t, map[leapmuxv1.AgentProvider]bool{provider: true})
			svc, dispatcher, _ := setupTestService(t, withRegistry(reg))
			t.Cleanup(func() { drainAllInFlight(svc) })

			capturedCh := make(chan agent.Options, 1)
			svc.startAgentFn = func(_ context.Context, opts agent.Options, _ agent.ProviderServices) (map[string]string, error) {
				capturedCh <- opts
				return nil, nil
			}

			sourceDir := t.TempDir()
			targetDir := t.TempDir()
			const sourceID = "fork-locked-source"
			seedTranscriptSource(t, svc, sourceID, sourceDir, "sess-before-lock", provider, closed)

			// Hold the source's transcript mutation mutex while OpenAgent begins.
			// Update the source's native session ID under the lock before releasing
			// it; fork preparation must acquire the lock unconditionally (even for a
			// closed source) and read the post-lock session ID.
			mutation := svc.Output.transcriptMutationMutex(sourceID)
			mutation.Lock()

			caller := channel.NewCaller(svc.RegisteredBy(), authscope.UnscopedGrant())
			writerCh := make(chan *testResponseWriter, 1)
			go func() {
				writerCh <- openAgentAs(t, dispatcher, caller, &leapmuxv1.OpenAgentRequest{
					Launch: &leapmuxv1.AgentLaunch{
						WorkingDir:    targetDir,
						AgentProvider: provider,
					},
					Title: "Locked Fork",
					SessionSource: &leapmuxv1.OpenAgentRequest_ForkSource{
						ForkSource: &leapmuxv1.AgentForkSource{SourceAgentId: sourceID},
					},
				})
			}()

			// Wait briefly for the OpenAgent goroutine to enter, then update the DB
			// row while still holding the transcript mutation mutex.
			require.NoError(t, svc.Queries.UpdateAgentSessionID(ctx, db.UpdateAgentSessionIDParams{
				ID: sourceID, AgentSessionID: "sess-after-lock",
			}))
			select {
			case <-writerCh:
				mutation.Unlock()
				t.Fatal("OpenAgent completed without waiting for the source transcript mutation mutex")
			default:
			}
			mutation.Unlock()

			var writer *testResponseWriter
			select {
			case writer = <-writerCh:
			case <-time.After(30 * time.Second):
				t.Fatal("OpenAgent did not complete after releasing transcript mutex")
			}
			_ = decodeOpenAgentResponse(t, writer)

			select {
			case opts := <-capturedCh:
				assert.Equal(t, agent.ForkSession("sess-after-lock", sourceDir), opts.Session)
			case <-time.After(30 * time.Second):
				t.Fatal("startAgentFn was not invoked for forked agent")
			}
			drainAllInFlight(svc)
		})
	}
}

func TestWorktreeCreationAutoExcludesLeapMuxTmp(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	// The tracking of a worktree lists each excluded category of the LeapMux
	// directory in the exclude file of its repository.
	excludeEntries := []string{".leapmux/plans/", ".leapmux/ledgers/", ".leapmux/uploads/", ".leapmux/tmp/"}
	assertExcludesEveryCategory := func(t *testing.T, wtDir string) {
		t.Helper()
		excludePath, ok := repopaths.GitInfoExcludePath(wtDir)
		require.True(t, ok)
		raw, err := os.ReadFile(excludePath)
		require.NoError(t, err)
		for _, entry := range excludeEntries {
			assert.Contains(t, string(raw), entry)
		}
	}

	t.Run("CreateGitWorktree RPC", func(t *testing.T) {
		t.Parallel()
		svc, d, _ := setupTestService(t)
		repo := testutil.NewGitRepo(t)
		svc.HomeDir = filepath.Dir(repo)
		wtDir := filepath.Join(t.TempDir(), "wt-rpc")

		w := newTestWriter()
		dispatch(d, leapmuxv1connect.WorkerGitServiceCreateGitWorktreeProcedure, &leapmuxv1.CreateGitWorktreeRequest{
			Path:         repo,
			Branch:       "feat-tmp-exclude-rpc",
			WorktreePath: wtDir,
		}, w)
		require.Empty(t, w.errors, "unexpected CreateGitWorktree errors: %+v", w.errors)

		assertExcludesEveryCategory(t, wtDir)

		// Verify git actually ignores files in each excluded category of
		// <worktree>/.leapmux, and still sees the reserved .leapmux/conf.
		for _, category := range []string{"plans", "ledgers", "uploads", "tmp"} {
			dir := filepath.Join(wtDir, ".leapmux", category)
			require.NoError(t, os.MkdirAll(dir, 0o755))
			require.NoError(t, os.WriteFile(filepath.Join(dir, "scratch.txt"), []byte("scratch\n"), 0o644))
		}
		status, err := gitutil.Output(ctx, wtDir, "status", "--porcelain")
		require.NoError(t, err)
		assert.Empty(t, strings.TrimSpace(status))
		confDir := filepath.Join(wtDir, ".leapmux", "conf")
		require.NoError(t, os.MkdirAll(confDir, 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(confDir, "settings.yaml"), []byte("x: 1\n"), 0o644))
		status, err = gitutil.Output(ctx, wtDir, "status", "--porcelain")
		require.NoError(t, err)
		assert.Contains(t, status, ".leapmux/", "the reserved .leapmux/conf stays visible to Git")
	})

	t.Run("executeGitMode create worktree", func(t *testing.T) {
		t.Parallel()
		svc, _, _ := setupTestService(t)
		repo := testutil.NewGitRepo(t)
		wtDir := filepath.Join(t.TempDir(), "wt-gitmode")

		plan, err := svc.validateCreateWorktree(ctx, createWorktreeValidation{
			workingDir:   repo,
			branch:       "feat-tmp-exclude-mode",
			explicitPath: wtDir,
		})
		require.NoError(t, err)

		res, err := svc.executeGitMode(ctx, plan)
		require.NoError(t, err)
		assert.Equal(t, plan.WorktreePath, res.WorkingDir)

		assertExcludesEveryCategory(t, wtDir)
	})

	t.Run("executeUseWorktree adopts externally created worktree", func(t *testing.T) {
		t.Parallel()
		svc, _, _ := setupTestService(t)
		repo := testutil.NewGitRepo(t)
		wtDir := filepath.Join(t.TempDir(), "wt-adopted")
		require.NoError(t, gitutil.Run(ctx, repo, "worktree", "add", "-b", "feat-adopted-exclude", wtDir))

		excludePath, ok := repopaths.GitInfoExcludePath(wtDir)
		require.True(t, ok)
		if rawBefore, err := os.ReadFile(excludePath); err == nil {
			for _, entry := range excludeEntries {
				require.NotContains(t, string(rawBefore), entry, "the adoption must be the one that adds the entry")
			}
		}

		plan, err := svc.validateGitMode(ctx, repo, useWorktreePathSetup(wtDir))
		require.NoError(t, err)

		res, err := svc.executeGitMode(ctx, plan)
		require.NoError(t, err)
		assert.NotEmpty(t, res.WorktreeID)

		assertExcludesEveryCategory(t, wtDir)
	})

	t.Run("ensureTrackedWorktreeWith crash-recovered existing worktree", func(t *testing.T) {
		t.Parallel()
		svc, _, _ := setupTestService(t)
		repo := testutil.NewGitRepo(t)
		wtDir := filepath.Join(t.TempDir(), "wt-recovered")
		require.NoError(t, gitutil.Run(ctx, repo, "worktree", "add", "-b", "feat-recovered-exclude", wtDir))

		info, err := queryGitPathInfo(ctx, wtDir)
		require.NoError(t, err)
		wtID, err := svc.ensureTrackedWorktreeWith(ctx, wtDir, info.RepoRoot, info.CommonDir, info.BranchName)
		require.NoError(t, err)
		assert.NotEmpty(t, wtID)

		assertExcludesEveryCategory(t, wtDir)
	})

	// The tracking of a worktree that already has its row excludes again, so
	// entries that someone removed from the exclude file come back.
	t.Run("ensureTrackedWorktree already tracked worktree", func(t *testing.T) {
		t.Parallel()
		svc, _, _ := setupTestService(t)
		repo := testutil.NewGitRepo(t)
		wtDir := filepath.Join(t.TempDir(), "wt-tracked")
		require.NoError(t, gitutil.Run(ctx, repo, "worktree", "add", "-b", "feat-tracked-exclude", wtDir))
		first, err := svc.ensureTrackedWorktree(ctx, wtDir)
		require.NoError(t, err)
		excludePath, ok := repopaths.GitInfoExcludePath(wtDir)
		require.True(t, ok)
		require.NoError(t, os.WriteFile(excludePath, nil, 0o644))

		second, err := svc.ensureTrackedWorktree(ctx, wtDir)
		require.NoError(t, err)
		assert.Equal(t, first, second, "the second tracking finds the stored row")
		assertExcludesEveryCategory(t, wtDir)
	})

	// The exclusion is best effort: an exclude file that cannot be written
	// fails neither the tracking that stores the row nor the one that finds it.
	t.Run("an exclude file that cannot be written does not fail the tracking", func(t *testing.T) {
		t.Parallel()
		svc, _, _ := setupTestService(t)
		repo := testutil.NewGitRepo(t)
		wtDir := filepath.Join(t.TempDir(), "wt-unexcludable")
		require.NoError(t, gitutil.Run(ctx, repo, "worktree", "add", "-b", "feat-unexcludable", wtDir))
		// A regular file where the info directory of the shared Git directory
		// belongs. Git reads no exclude file then, and reports no error.
		infoDir := filepath.Join(repo, ".git", "info")
		require.NoError(t, os.RemoveAll(infoDir))
		require.NoError(t, os.WriteFile(infoDir, nil, 0o644))
		require.Error(t, repopaths.EnsureExcluded(wtDir), "the exclusion must fail in this repository")

		first, err := svc.ensureTrackedWorktree(ctx, wtDir)
		require.NoError(t, err)
		assert.NotEmpty(t, first)
		second, err := svc.ensureTrackedWorktree(ctx, wtDir)
		require.NoError(t, err)
		assert.Equal(t, first, second, "the second tracking finds the stored row")
	})
}

func TestListAgents_SpawnedByAgentIds(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	svc, d, _ := setupTestService(t)
	workingDir := t.TempDir()
	provider := leapmuxv1.AgentProvider_AGENT_PROVIDER_DEVIN

	createRoot := func(id, spawnedBy string) {
		t.Helper()
		params := db.CreateAgentParams{ID: id, WorkingDir: workingDir, Title: id, AgentProvider: provider}
		if spawnedBy != "" {
			params.OpenedByAgents = channel.CallingAgents{claudeAgent(spawnedBy)}
		}
		require.NoError(t, svc.Queries.CreateAgent(ctx, params))
	}
	createChild := func(id, parentID string) {
		t.Helper()
		require.NoError(t, svc.Queries.CreateChildAgent(ctx, db.CreateChildAgentParams{
			ID:            id,
			ParentAgentID: sql.NullString{String: parentID, Valid: true},
			SpawnSpanID:   "span-" + id,
			WorkingDir:    workingDir,
			Title:         id,
			AgentProvider: provider,
		}))
	}

	createRoot("spawner-a", "")
	createRoot("spawner-b", "")
	createRoot("unrelated", "")
	createRoot("spawned-a1", "spawner-a")
	createRoot("spawned-a2", "spawner-a")
	createRoot("spawned-a-closed", "spawner-a")
	require.NoError(t, closeErr(svc.Queries.CloseAgent(ctx, "spawned-a-closed")))
	createRoot("spawned-b1", "spawner-b")

	createChild("child-of-a1", "spawned-a1")
	createChild("grandchild-of-a1", "child-of-a1")
	createChild("closed-child-of-a1", "spawned-a1")
	require.NoError(t, closeErr(svc.Queries.CloseAgent(ctx, "closed-child-of-a1")))

	listAgents := func(req *leapmuxv1.ListAgentsRequest) *leapmuxv1.ListAgentsResponse {
		t.Helper()
		w := newTestWriter()
		dispatch(d, leapmuxv1connect.WorkerAgentServiceListAgentsProcedure, req, w)
		require.Empty(t, w.errors, "unexpected ListAgents errors: %+v", w.errors)
		require.Len(t, w.responses, 1)
		var resp leapmuxv1.ListAgentsResponse
		require.NoError(t, proto.Unmarshal(w.responses[0].GetPayload(), &resp))
		return &resp
	}
	agentIDs := func(resp *leapmuxv1.ListAgentsResponse) []string {
		ids := make([]string, 0, len(resp.GetAgents()))
		for _, a := range resp.GetAgents() {
			ids = append(ids, a.GetId())
		}
		return ids
	}

	t.Run("single spawner returns only its open spawned agents with empty verdicts", func(t *testing.T) {
		resp := listAgents(&leapmuxv1.ListAgentsRequest{
			SpawnedByAgentIds: []string{"spawner-a"},
		})
		assert.ElementsMatch(t, []string{"spawned-a1", "spawned-a2"}, agentIDs(resp))
		assert.Empty(t, resp.GetVerdicts())
	})

	t.Run("multiple spawners deduplicates repeated and ignores empty IDs", func(t *testing.T) {
		resp := listAgents(&leapmuxv1.ListAgentsRequest{
			SpawnedByAgentIds: []string{"", "spawner-a", "spawner-b", "spawner-a", ""},
		})
		ids := agentIDs(resp)
		require.Len(t, ids, 3)
		assert.ElementsMatch(t, []string{"spawned-a1", "spawned-a2", "spawned-b1"}, ids)
		assert.Empty(t, resp.GetVerdicts())
	})

	t.Run("include_descendants includes open virtual subagents beneath matched spawned agents", func(t *testing.T) {
		resp := listAgents(&leapmuxv1.ListAgentsRequest{
			SpawnedByAgentIds:  []string{"spawner-a"},
			IncludeDescendants: true,
		})
		assert.ElementsMatch(t, []string{"spawned-a1", "spawned-a2", "child-of-a1", "grandchild-of-a1"}, agentIDs(resp))
		assert.Empty(t, resp.GetVerdicts())
	})

	t.Run("combines tab_ids and spawned_by_agent_ids as deduplicated union with verdicts for tab_ids", func(t *testing.T) {
		resp := listAgents(&leapmuxv1.ListAgentsRequest{
			TabIds:            []string{"unrelated", "spawned-a1", "missing-tab"},
			SpawnedByAgentIds: []string{"spawner-a"},
		})
		ids := agentIDs(resp)
		require.Len(t, ids, 3)
		assert.ElementsMatch(t, []string{"unrelated", "spawned-a1", "spawned-a2"}, ids)

		require.Len(t, resp.GetVerdicts(), 3)
		assert.Equal(t, "unrelated", resp.GetVerdicts()[0].GetTabId())
		assert.Equal(t, leapmuxv1.TabHydrationStatus_TAB_HYDRATION_STATUS_FOUND, resp.GetVerdicts()[0].GetStatus())
		assert.Equal(t, "spawned-a1", resp.GetVerdicts()[1].GetTabId())
		assert.Equal(t, leapmuxv1.TabHydrationStatus_TAB_HYDRATION_STATUS_FOUND, resp.GetVerdicts()[1].GetStatus())
		assert.Equal(t, "missing-tab", resp.GetVerdicts()[2].GetTabId())
		assert.Equal(t, leapmuxv1.TabHydrationStatus_TAB_HYDRATION_STATUS_ABSENT, resp.GetVerdicts()[2].GetStatus())
	})

	t.Run("empty-only spawned_by_agent_ids without tab_ids returns empty", func(t *testing.T) {
		resp := listAgents(&leapmuxv1.ListAgentsRequest{
			SpawnedByAgentIds: []string{"", ""},
		})
		assert.Empty(t, resp.GetAgents())
		assert.Empty(t, resp.GetVerdicts())
	})

	t.Run("unknown spawner with include_descendants returns empty", func(t *testing.T) {
		resp := listAgents(&leapmuxv1.ListAgentsRequest{
			SpawnedByAgentIds:  []string{"no-such-spawner"},
			IncludeDescendants: true,
		})
		assert.Empty(t, resp.GetAgents())
		assert.Empty(t, resp.GetVerdicts())
	})
}

func TestForkDestinationRefusedBeforePublication(t *testing.T) {
	t.Parallel()
	svc, dispatcher, _ := setupTestService(t)
	t.Cleanup(func() { drainAllInFlight(svc) })
	provider := leapmuxv1.AgentProvider_AGENT_PROVIDER_HERMES
	seedTranscriptSource(t, svc, "source", t.TempDir(), "session", provider, false)
	caller := channel.NewCaller(svc.RegisteredBy(), authscope.UnscopedGrant())
	w := openAgentAs(t, dispatcher, caller, &leapmuxv1.OpenAgentRequest{
		Launch: &leapmuxv1.AgentLaunch{
			WorkingDir: t.TempDir(), AgentProvider: provider,
		},
		SessionSource: &leapmuxv1.OpenAgentRequest_ForkSource{ForkSource: &leapmuxv1.AgentForkSource{SourceAgentId: "source"}},
	})
	require.Len(t, w.errors, 1)
	assert.Contains(t, w.errors[0].message, "source directory")
	assert.Equal(t, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_TAB_CREATION_REFUSED, w.errors[0].reason)
}

func TestNativeForkHoldsSourceInputUntilConfirmation(t *testing.T) {
	t.Parallel()
	svc, dispatcher, _ := setupTestService(t)
	t.Cleanup(func() { drainAllInFlight(svc) })
	ctx := t.Context()
	provider := leapmuxv1.AgentProvider_AGENT_PROVIDER_DEVIN
	dir := t.TempDir()
	seedTranscriptSource(t, svc, "source", dir, "session", provider, false)
	svc.Agents.PutAgentForTest("source", agenttest.IdleAgent{})
	started, release := make(chan struct{}), make(chan struct{})
	unblock := sync.OnceFunc(func() { close(release) })
	defer unblock()
	svc.startAgentFn = func(context.Context, agent.Options, agent.ProviderServices) (map[string]string, error) {
		close(started)
		<-release
		return nil, nil
	}
	caller := channel.NewCaller(svc.RegisteredBy(), authscope.UnscopedGrant())
	response := decodeOpenAgentResponse(t, openAgentAs(t, dispatcher, caller, &leapmuxv1.OpenAgentRequest{
		Launch: &leapmuxv1.AgentLaunch{
			WorkingDir: dir, AgentProvider: provider,
		},
		SessionSource: &leapmuxv1.OpenAgentRequest_ForkSource{ForkSource: &leapmuxv1.AgentForkSource{SourceAgentId: "source"}},
	}))
	select {
	case <-started:
	case <-time.After(10 * time.Second):
		t.Fatal("the native fork did not start")
	}
	_, err := svc.InputQueue.Enqueue(ctx, inputqueue.NewItem{AgentID: "source", ID: "after", Text: "after the fork", Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE})
	require.NoError(t, err)
	require.NoError(t, svc.InputQueue.WaitForRetiredDispatch(ctx, "source"))
	snapshot, err := svc.InputQueue.Snapshot(ctx, "source")
	require.NoError(t, err)
	require.Len(t, snapshot.Items, 1)
	require.False(t, snapshot.Paused)
	unblock()
	svc.AgentStartup.WaitForInFlight()
	require.NoError(t, svc.InputQueue.WaitForRetiredDispatch(ctx, "source"))
	snapshot, err = svc.InputQueue.Snapshot(ctx, "source")
	require.NoError(t, err)
	require.Empty(t, snapshot.Items)
	forked, err := svc.Queries.HasUserMessages(ctx, response.Agent.Id)
	require.NoError(t, err)
	assert.False(t, forked)
}

func TestForkRequiresStoredTurnEndForFreshSession(t *testing.T) {
	t.Parallel()
	svc, dispatcher, _ := setupTestService(t)
	t.Cleanup(func() { drainAllInFlight(svc) })
	provider := leapmuxv1.AgentProvider_AGENT_PROVIDER_ZCODE
	seedTranscriptSource(t, svc, "fresh", t.TempDir(), "native", provider, false)
	sink := newTestRootOutputSink(t, svc.Output, "fresh", provider)
	sink.UpdateSessionID("native")
	require.NoError(t, sink.PersistMessage(leapmuxv1.MessageSource_MESSAGE_SOURCE_USER, agent.MessageContent{Original: []byte(`{"content":"start"}`), AgentSessionID: "native"}, agent.SpanInfo{}))
	info := listAgentInfo(t, dispatcher, "fresh")
	require.True(t, info.ForkCapabilities.RequiresCompletedTurn)
	assert.False(t, info.SupportsFork)
	require.NoError(t, sink.PersistTurnEnd(agent.MessageContent{Original: []byte(`{"type":"turn.completed"}`), AgentSessionID: "native", Completion: agent.MessageCompletionComplete}, agent.SpanInfo{}))
	assert.True(t, listAgentInfo(t, dispatcher, "fresh").SupportsFork)
}

func TestForkRefusesSupersededNativeSource(t *testing.T) {
	t.Parallel()
	svc, dispatcher, _ := setupTestService(t)
	t.Cleanup(func() { drainAllInFlight(svc) })
	provider := leapmuxv1.AgentProvider_AGENT_PROVIDER_DEVIN
	dir := t.TempDir()
	seedTranscriptSource(t, svc, "previous", dir, "native", provider, true)
	seedTranscriptSource(t, svc, "current", dir, "native", provider, false)
	svc.startAgentFn = func(context.Context, agent.Options, agent.ProviderServices) (map[string]string, error) {
		return nil, nil
	}
	caller := channel.NewCaller(svc.RegisteredBy(), authscope.UnscopedGrant())
	for range 2 {
		w := openAgentAs(t, dispatcher, caller, &leapmuxv1.OpenAgentRequest{Launch: &leapmuxv1.AgentLaunch{WorkingDir: dir, AgentProvider: provider}, SessionSource: &leapmuxv1.OpenAgentRequest_ForkSource{ForkSource: &leapmuxv1.AgentForkSource{SourceAgentId: "previous"}}})
		if assert.Len(t, w.errors, 1) {
			assert.Contains(t, w.errors[0].message, "newer tab")
		}
		_, err := svc.Queries.CloseAgent(t.Context(), "current")
		require.NoError(t, err)
	}
}

func TestForkColdStartBeforeNativeConfirmation(t *testing.T) {
	t.Parallel()
	svc, dispatcher, _ := setupTestService(t)
	t.Cleanup(func() { drainAllInFlight(svc) })
	provider := leapmuxv1.AgentProvider_AGENT_PROVIDER_DEVIN
	dir := t.TempDir()
	seedTranscriptSource(t, svc, "source", dir, "native", provider, true)
	var launches []agent.SessionInit
	svc.startAgentFn = func(_ context.Context, o agent.Options, _ agent.ProviderServices) (map[string]string, error) {
		launches = append(launches, o.Session)
		return nil, nil
	}
	caller := channel.NewCaller(svc.RegisteredBy(), authscope.UnscopedGrant())
	resp := decodeOpenAgentResponse(t, openAgentAs(t, dispatcher, caller, &leapmuxv1.OpenAgentRequest{Launch: &leapmuxv1.AgentLaunch{WorkingDir: dir, AgentProvider: provider}, SessionSource: &leapmuxv1.OpenAgentRequest_ForkSource{ForkSource: &leapmuxv1.AgentForkSource{SourceAgentId: "source"}}}))
	svc.AgentStartup.WaitForInFlight()
	require.NoError(t, svc.ensureAgentRunning(resp.Agent.Id, resumeStoredSession, interactiveStart))
	require.Len(t, launches, 2)
	assert.Equal(t, agent.ForkSession("native", dir), launches[1])
	svc.clearAgentSessionID(resp.Agent.Id)
	require.NoError(t, svc.ensureAgentRunning(resp.Agent.Id, resumeStoredSession, interactiveStart))
	assert.Equal(t, agent.FreshSession(), launches[2])
}

func TestForkRequiresCurrentSessionTurnAfterClear(t *testing.T) {
	t.Parallel()
	svc, dispatcher, _ := setupTestService(t)
	t.Cleanup(func() { drainAllInFlight(svc) })
	ctx := t.Context()
	provider := leapmuxv1.AgentProvider_AGENT_PROVIDER_ZCODE
	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{ID: "old", WorkingDir: t.TempDir(), AgentProvider: provider, Resumed: 1}))
	require.NoError(t, svc.Queries.UpdateAgentSessionID(ctx, db.UpdateAgentSessionIDParams{ID: "old", AgentSessionID: "native"}))
	assert.True(t, listAgentInfo(t, dispatcher, "old").SupportsFork)
	svc.clearAgentSessionID("old")
	require.NoError(t, svc.Queries.UpdateAgentSessionID(ctx, db.UpdateAgentSessionIDParams{ID: "old", AgentSessionID: "new"}))
	assert.False(t, listAgentInfo(t, dispatcher, "old").SupportsFork)
	seedTranscriptSource(t, svc, "fresh", t.TempDir(), "current", provider, false)
	kind := leapmuxv1.LandmarkKind_LANDMARK_KIND_TURN_END
	for _, record := range []struct {
		id, session string
		retained    bool
	}{{"stale", "previous", false}, {"late", "current", true}} {
		_, err := svc.Queries.CreateMessage(ctx, db.CreateMessageParams{ID: record.id, AgentID: "fresh", AgentSessionID: record.session, LandmarkKind: &kind, ContentCompression: leapmuxv1.ContentCompression_CONTENT_COMPRESSION_NONE, SupplementalContentCompression: leapmuxv1.ContentCompression_CONTENT_COMPRESSION_NONE, Source: leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT, Content: []byte("{}"), CreatedAt: sqltime.NewSQLiteTime(time.Now()), TranscriptOnly: record.retained})
		require.NoError(t, err)
		assert.False(t, listAgentInfo(t, dispatcher, "fresh").SupportsFork)
	}
}

func TestForkReservesClosedSessionUntilLastReader(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	t.Cleanup(func() { drainAllInFlight(svc) })
	ctx := t.Context()
	provider := leapmuxv1.AgentProvider_AGENT_PROVIDER_DEVIN
	dir := t.TempDir()
	seedTranscriptSource(t, svc, "closed", dir, "native", provider, true)
	source, err := svc.getAgentByID(ctx, "closed")
	require.NoError(t, err)
	require.NoError(t, svc.Queries.UpdateAgentSessionHandle(ctx, db.UpdateAgentSessionHandleParams{ID: source.ID, ResumeHandle: "stored-file"}))
	source, err = svc.getAgentByID(ctx, source.ID)
	require.NoError(t, err)
	params := db.CreateAgentParams{ID: "resumed", WorkingDir: dir, AgentProvider: provider, Resumed: 1}
	hold := func() func() {
		release, err := svc.InputQueue.HoldForkSource(ctx, source.ID)
		require.NoError(t, err)
		done, err := svc.holdNativeFork(ctx, source, release)
		require.NoError(t, err)
		t.Cleanup(done)
		return done
	}
	first, second := hold(), hold()
	first()
	first()
	for _, identity := range []string{"native", "stored-file"} {
		require.ErrorIs(t, svc.createAgentRecordWithTranscript(ctx, params, identity), errNativeSessionAlreadyOpen)
	}
	second()
	require.NoError(t, svc.createAgentRecordWithTranscript(ctx, params, "native"))
}

func TestForkRejectsChangedSourceOnRecovery(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	t.Cleanup(func() { drainAllInFlight(svc) })
	ctx := t.Context()
	provider := leapmuxv1.AgentProvider_AGENT_PROVIDER_DEVIN
	seedTranscriptSource(t, svc, "closed", t.TempDir(), "native", provider, true)
	source, err := svc.getAgentByID(ctx, "closed")
	require.NoError(t, err)
	for _, tc := range []struct {
		handle string
		seq    int64
	}{{"other", source.MessageSeqHwm}, {"native", source.MessageSeqHwm + 1}} {
		session, release, err := svc.holdStoredFork(ctx, source.ID, tc.handle, tc.seq)
		require.ErrorContains(t, err, "source conversation changed")
		assert.Nil(t, release)
		assert.False(t, session.IsFork())
	}
}
