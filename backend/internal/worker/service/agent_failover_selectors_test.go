package service

import (
	"database/sql"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"

	v1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	rpc "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
)

func TestFailoverTranscriptSelectorsUseTheSelectedAttempt(t *testing.T) {
	t.Parallel()

	svc, dispatcher := seedFailoverSelectorChain(t)
	oldSeq := seedLandmark(t, svc, "retired", "old-message", v1.LandmarkKind_LANDMARK_KIND_TURN_END)
	first := seedLandmark(t, svc, "successor", "new-first", v1.LandmarkKind_LANDMARK_KIND_TURN_END)
	last := seedLandmark(t, svc, "successor", "new-last", v1.LandmarkKind_LANDMARK_KIND_TURN_END)
	require.NotEqual(t, oldSeq, last)

	for _, tc := range []struct {
		label   string
		req     *v1.ListAgentMessagesRequest
		message string
		tail    int64
	}{
		{"latest", &v1.ListAgentMessagesRequest{Limit: 1}, "new-last", last},
		{"before", &v1.ListAgentMessagesRequest{Anchor: v1.MessagePageAnchor_MESSAGE_PAGE_ANCHOR_BEFORE, CursorSeq: last}, "new-first", last},
		{"after", &v1.ListAgentMessagesRequest{Anchor: v1.MessagePageAnchor_MESSAGE_PAGE_ANCHOR_AFTER, CursorSeq: first}, "new-last", last},
		{"historical", &v1.ListAgentMessagesRequest{HistoricalAttempt: true}, "old-message", oldSeq},
	} {
		t.Run(tc.label, func(t *testing.T) {
			tc.req.AgentId = "retired"
			w := newTestWriter()
			dispatch(dispatcher, rpc.WorkerAgentServiceListAgentMessagesProcedure, tc.req, w)
			require.Empty(t, w.rejections())
			var reply v1.ListAgentMessagesResponse
			require.NoError(t, proto.Unmarshal(lastResponsePayload(t, w), &reply))
			require.Len(t, reply.GetMessages(), 1)
			assert.Equal(t, tc.message, reply.GetMessages()[0].GetId())
			require.NotNil(t, reply.LatestSeq)
			assert.Equal(t, tc.tail, *reply.LatestSeq)
		})
	}

	t.Run("message lookup", func(t *testing.T) {
		reply, w := getAgentMessages(t, dispatcher, &v1.GetAgentMessagesRequest{
			AgentId: "retired", Lookups: []*v1.AgentMessageLookup{{Seq: last}},
		})
		require.Empty(t, w.rejections())
		require.Len(t, reply.GetMessages(), 1)
		assert.Equal(t, "new-last", reply.GetMessages()[0].GetId())
	})
	t.Run("landmarks", func(t *testing.T) {
		w := newTestWriter()
		dispatch(dispatcher, rpc.WorkerAgentServiceListLandmarksProcedure, &v1.ListLandmarksRequest{AgentId: "retired"}, w)
		require.Empty(t, w.rejections())
		var reply v1.ListLandmarksResponse
		require.NoError(t, proto.Unmarshal(lastResponsePayload(t, w), &reply))
		require.Len(t, reply.GetLandmarks(), 2)
		assert.Equal(t, first, reply.GetMinSeq())
		assert.Equal(t, last, reply.GetMaxSeq())
	})
}

func TestFailoverAgentListAndSnapshotResolveRetiredAttempts(t *testing.T) {
	t.Parallel()

	svc, dispatcher := seedFailoverSelectorChain(t)
	require.NoError(t, svc.Queries.InsertAgentTodo(t.Context(), db.InsertAgentTodoParams{
		TaskID: "todo", Seq: 1, AgentID: "successor", Content: "Review the patch", Status: v1.TodoStatus_TODO_STATUS_IN_PROGRESS,
	}))
	t.Run("list", func(t *testing.T) {
		w := newTestWriter()
		dispatch(dispatcher, rpc.WorkerAgentServiceListAgentsProcedure, &v1.ListAgentsRequest{
			TabIds: []string{"retired", "unknown"}, LineageOnly: true,
		}, w)
		require.Empty(t, w.rejections())
		var reply v1.ListAgentsResponse
		require.NoError(t, proto.Unmarshal(lastResponsePayload(t, w), &reply))
		require.Len(t, reply.GetAgents(), 1)
		assert.Equal(t, "successor", reply.GetAgents()[0].GetId())
		require.Len(t, reply.GetVerdicts(), 2)
		for _, verdict := range reply.GetVerdicts() {
			assert.Equal(t, v1.TabHydrationStatus_TAB_HYDRATION_STATUS_ABSENT, verdict.GetStatus())
		}
	})
	t.Run("without duplicates", func(t *testing.T) {
		w := newTestWriter()
		dispatch(dispatcher, rpc.WorkerAgentServiceListAgentsProcedure, &v1.ListAgentsRequest{
			TabIds: []string{"retired", "transitional", "successor"},
		}, w)
		var reply v1.ListAgentsResponse
		require.NoError(t, proto.Unmarshal(lastResponsePayload(t, w), &reply))
		require.Len(t, reply.GetAgents(), 1)
		assert.Equal(t, "successor", reply.GetAgents()[0].GetId())
		require.Len(t, reply.GetVerdicts(), 3)
		assert.Equal(t, v1.TabHydrationStatus_TAB_HYDRATION_STATUS_ABSENT, reply.GetVerdicts()[0].GetStatus())
		assert.Equal(t, v1.TabHydrationStatus_TAB_HYDRATION_STATUS_ABSENT, reply.GetVerdicts()[1].GetStatus())
		assert.Equal(t, v1.TabHydrationStatus_TAB_HYDRATION_STATUS_FOUND, reply.GetVerdicts()[2].GetStatus())
	})
	t.Run("snapshot", func(t *testing.T) {
		w := newTestWriter()
		dispatch(dispatcher, rpc.WorkerAgentServiceGetAgentSnapshotProcedure, &v1.GetAgentSnapshotRequest{AgentId: "retired"}, w)
		require.Empty(t, w.rejections())
		var reply v1.GetAgentSnapshotResponse
		require.NoError(t, proto.Unmarshal(lastResponsePayload(t, w), &reply))
		require.Len(t, reply.GetTodos().GetTodos(), 1)
		assert.Equal(t, "Review the patch", reply.GetTodos().GetTodos()[0].GetContent())
	})
}

func seedFailoverSelectorChain(t *testing.T) (*Service, *testServiceDispatcher) {
	t.Helper()
	svc, dispatcher, _ := setupTestService(t)
	ctx := t.Context()
	attempts := []string{"retired", "transitional", "successor"}
	for _, id := range attempts {
		require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
			ID: id, WorkingDir: t.TempDir(), AgentProvider: v1.AgentProvider_AGENT_PROVIDER_CODEX,
		}))
		seedSideChatAgentCreation(t, svc, id, svc.RegisteredBy().String(), svc.WorkerID, v1.TabType_TAB_TYPE_AGENT)
	}
	for i, source := range attempts[:len(attempts)-1] {
		_, err := svc.Queries.SetAgentAttemptSuccessor(ctx, db.SetAgentAttemptSuccessorParams{SourceID: source, SuccessorID: attempts[i+1]})
		require.NoError(t, err)
		_, err = svc.Queries.CloseAgent(ctx, source)
		require.NoError(t, err)
	}
	return svc, dispatcher
}

func TestFailoverHistoricalNativeTranscriptUsesTheExactOwnedRoot(t *testing.T) {
	t.Parallel()

	svc, dispatcher := seedFailoverSelectorChain(t)
	ctx := t.Context()
	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
		ID: "foreign-root", WorkingDir: t.TempDir(), AgentProvider: v1.AgentProvider_AGENT_PROVIDER_CODEX,
	}))
	require.NoError(t, svc.Queries.InsertTabCreation(ctx, db.InsertTabCreationParams{
		UserID: "foreign-owner", WorkerID: svc.WorkerID, TabID: "foreign-root", TabType: int64(v1.TabType_TAB_TYPE_AGENT),
		State: creationCommitted, RequestHash: make([]byte, 32), RequestPayload: []byte{}, PublicationPayload: []byte{},
		PublicationResult: []byte{}, RuntimePayload: []byte{},
	}))
	for _, child := range []struct{ id, parent string }{
		{"native-intermediate", "retired"},
		{"native-history", "native-intermediate"},
		{"foreign-history", "foreign-root"},
	} {
		require.NoError(t, svc.Queries.CreateChildAgent(ctx, db.CreateChildAgentParams{
			ID: child.id, ParentAgentID: sql.NullString{String: child.parent, Valid: true}, WorkingDir: t.TempDir(),
			AgentProvider: v1.AgentProvider_AGENT_PROVIDER_CODEX,
		}))
		seedLandmark(t, svc, child.id, child.id+"-message", v1.LandmarkKind_LANDMARK_KIND_TURN_END)
		_, err := svc.Queries.CloseAgent(ctx, child.id)
		require.NoError(t, err)
	}

	history := newTestWriter()
	dispatch(dispatcher, rpc.WorkerAgentServiceListAgentMessagesProcedure, &v1.ListAgentMessagesRequest{
		AgentId: "native-history", HistoricalAttempt: true,
	}, history)
	if assert.Empty(t, history.rejections()) {
		page := decodeQueueResponse(t, history, &v1.ListAgentMessagesResponse{})
		require.Len(t, page.GetMessages(), 1)
		assert.Equal(t, "native-history-message", page.GetMessages()[0].GetId())
	}

	live := newTestWriter()
	dispatch(dispatcher, rpc.WorkerAgentServiceListAgentMessagesProcedure, &v1.ListAgentMessagesRequest{AgentId: "native-history"}, live)
	require.Empty(t, live.rejections())
	assert.Empty(t, decodeQueueResponse(t, live, &v1.ListAgentMessagesResponse{}).GetMessages())

	refused := newTestWriter()
	dispatch(dispatcher, rpc.WorkerAgentServiceListAgentMessagesProcedure, &v1.ListAgentMessagesRequest{
		AgentId: "foreign-history", HistoricalAttempt: true,
	}, refused)
	require.Len(t, refused.rejections(), 1)
	assert.EqualValues(t, codes.NotFound, refused.rejections()[0].code)
}

func TestHistoricalAttemptRefusesOrdinaryClosedAgent(t *testing.T) {
	t.Parallel()

	svc, dispatcher, _ := setupTestService(t)
	ctx := t.Context()
	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
		ID: "closed-ordinary", WorkingDir: t.TempDir(), AgentProvider: v1.AgentProvider_AGENT_PROVIDER_CODEX,
	}))
	seedSideChatAgentCreation(t, svc, "closed-ordinary", svc.RegisteredBy().String(), svc.WorkerID, v1.TabType_TAB_TYPE_AGENT)
	seedLandmark(t, svc, "closed-ordinary", "secret-message", v1.LandmarkKind_LANDMARK_KIND_TURN_END)

	// Before the agent closes, an exact-attempt read (HistoricalAttempt: true)
	// must still read the live attempt so CLI waits can pin pagination to one attempt.
	liveWriter := newTestWriter()
	dispatch(dispatcher, rpc.WorkerAgentServiceListAgentMessagesProcedure, &v1.ListAgentMessagesRequest{
		AgentId: "closed-ordinary", HistoricalAttempt: true,
	}, liveWriter)
	require.Empty(t, liveWriter.rejections())
	livePage := decodeQueueResponse(t, liveWriter, &v1.ListAgentMessagesResponse{})
	require.Len(t, livePage.GetMessages(), 1)
	assert.Equal(t, "secret-message", livePage.GetMessages()[0].GetId())

	_, err := svc.Queries.CloseAgent(ctx, "closed-ordinary")
	require.NoError(t, err)

	w := newTestWriter()
	dispatch(dispatcher, rpc.WorkerAgentServiceListAgentMessagesProcedure, &v1.ListAgentMessagesRequest{
		AgentId: "closed-ordinary", HistoricalAttempt: true,
	}, w)
	require.Len(t, w.rejections(), 1)
	assert.EqualValues(t, codes.NotFound, w.rejections()[0].code)
}

func TestEnqueueAgentInputDoesNotLeakRawDBError(t *testing.T) {
	t.Parallel()

	svc, dispatcher, _ := setupTestService(t)
	ctx := t.Context()
	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
		ID: "agent-1", WorkingDir: t.TempDir(), AgentProvider: v1.AgentProvider_AGENT_PROVIDER_CODEX,
	}))
	_, err := svc.DB.ExecContext(ctx, `DROP TABLE agents`)
	require.NoError(t, err)

	w := newTestWriter()
	dispatch(dispatcher, rpc.WorkerAgentInputServiceEnqueueAgentInputProcedure, &v1.EnqueueAgentInputRequest{
		AgentId: "agent-1", InputId: "in-1", Kind: v1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE, Text: "hello",
	}, w)
	require.Len(t, w.rejections(), 1)
	assert.EqualValues(t, codes.Internal, w.rejections()[0].code)
	assert.NotContains(t, w.rejections()[0].message, "no such table", "must not leak raw SQLite error text")
}
