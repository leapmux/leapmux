package service

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/util/sqltime"
	"github.com/leapmux/leapmux/internal/worker/agent"
	workerdb "github.com/leapmux/leapmux/internal/worker/db"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
)

// seedLandmark persists one message with the given landmark kind and returns its seq.
func seedLandmark(t *testing.T, svc *Service, agentID, id string, kind leapmuxv1.LandmarkKind) int64 {
	t.Helper()
	seq, err := createMessageRow(context.Background(), svc.Queries, db.CreateMessageParams{
		ContentCompression: leapmuxv1.ContentCompression_CONTENT_COMPRESSION_NONE,
		ID:                 id,
		AgentID:            agentID,
		Source:             leapmuxv1.MessageSource_MESSAGE_SOURCE_USER,
		Content:            []byte("hi"),
		LandmarkKind:       workerdb.OptionalStorageEnum(kind),
		CreatedAt:          sqltime.NewSQLiteTime(time.Now()),
	})
	require.NoError(t, err)
	return seq
}

func listLandmarks(t *testing.T, d testRPCDispatcher, agentID string) *leapmuxv1.ListLandmarksResponse {
	t.Helper()
	w := newTestWriter()
	dispatch(d, leapmuxv1connect.WorkerAgentServiceListLandmarksProcedure, &leapmuxv1.ListLandmarksRequest{AgentId: agentID}, w)
	require.Len(t, w.responses, 1)
	var resp leapmuxv1.ListLandmarksResponse
	require.NoError(t, proto.Unmarshal(w.responses[0].GetPayload(), &resp))
	return &resp
}

func TestListLandmarks_ReturnsMarkedSeqsAndRange(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, d, _ := setupTestService(t)
	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		ID:            "agent-1", WorkingDir: "/tmp",
	}))

	seq1 := seedLandmark(t, svc, "agent-1", "m1", leapmuxv1.LandmarkKind_LANDMARK_KIND_USER_MESSAGE)
	seedLandmark(t, svc, "agent-1", "m2", leapmuxv1.LandmarkKind_LANDMARK_KIND_UNSPECIFIED)
	seq3 := seedLandmark(t, svc, "agent-1", "m3", leapmuxv1.LandmarkKind_LANDMARK_KIND_CONTROL_RESPONSE)
	seq4 := seedLandmark(t, svc, "agent-1", "m4", leapmuxv1.LandmarkKind_LANDMARK_KIND_UNSPECIFIED)

	resp := listLandmarks(t, d, "agent-1")
	require.Len(t, resp.GetLandmarks(), 2)
	assert.Equal(t, seq1, resp.GetLandmarks()[0].GetSeq())
	assert.Equal(t, leapmuxv1.LandmarkKind_LANDMARK_KIND_USER_MESSAGE, resp.GetLandmarks()[0].GetKind())
	assert.Equal(t, seq3, resp.GetLandmarks()[1].GetSeq())
	assert.Equal(t, leapmuxv1.LandmarkKind_LANDMARK_KIND_CONTROL_RESPONSE, resp.GetLandmarks()[1].GetKind())
	assert.Equal(t, seq1, resp.GetMinSeq(), "min spans the whole history, incl. unmarked rows")
	assert.Equal(t, seq4, resp.GetMaxSeq(), "max spans the whole history, incl. unmarked rows")

	_, err := svc.Queries.DeleteMessageByAgentAndID(ctx, db.DeleteMessageByAgentAndIDParams{AgentID: "agent-1", ID: "m4"})
	require.NoError(t, err)
	resp = listLandmarks(t, d, "agent-1")
	require.Len(t, resp.GetLandmarks(), 2)
	assert.Equal(t, seq3, resp.GetMaxSeq(), "max_seq drops to the new highest live seq after a tail delete")

	_, err = svc.Queries.DeleteMessageByAgentAndID(ctx, db.DeleteMessageByAgentAndIDParams{AgentID: "agent-1", ID: "m3"})
	require.NoError(t, err)
	resp = listLandmarks(t, d, "agent-1")
	require.Len(t, resp.GetLandmarks(), 1)
	assert.Equal(t, seq1, resp.GetLandmarks()[0].GetSeq())
}

func TestListLandmarks_ReturnsStoredKindsAndFailedRows(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, d, _ := setupTestService(t)
	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		ID:            "agent-1", WorkingDir: "/tmp",
	}))

	insert := func(id string, kind leapmuxv1.LandmarkKind, completion leapmuxv1.MessageCompletion) int64 {
		seq, err := createMessageRow(ctx, svc.Queries, db.CreateMessageParams{
			ContentCompression: leapmuxv1.ContentCompression_CONTENT_COMPRESSION_NONE,
			ID:                 id,
			AgentID:            "agent-1",
			Source:             leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT,
			Content:            []byte(`{}`),
			LandmarkKind:       workerdb.OptionalStorageEnum(kind),
			Completion:         workerdb.OptionalStorageEnum(completion),
			CreatedAt:          sqltime.NewSQLiteTime(time.Now()),
		})
		require.NoError(t, err)
		return seq
	}

	seq1 := insert("m1", leapmuxv1.LandmarkKind_LANDMARK_KIND_USER_MESSAGE, leapmuxv1.MessageCompletion_MESSAGE_COMPLETION_UNSPECIFIED)
	seq2 := insert("m2", leapmuxv1.LandmarkKind_LANDMARK_KIND_TURN_END, leapmuxv1.MessageCompletion_MESSAGE_COMPLETION_INTERRUPTED)
	seq3 := insert("m3", leapmuxv1.LandmarkKind_LANDMARK_KIND_SUBAGENT_REPORT, leapmuxv1.MessageCompletion_MESSAGE_COMPLETION_UNSPECIFIED)
	seq4 := insert("m4", leapmuxv1.LandmarkKind_LANDMARK_KIND_UNSPECIFIED, leapmuxv1.MessageCompletion_MESSAGE_COMPLETION_ERROR)
	insert("m5", leapmuxv1.LandmarkKind_LANDMARK_KIND_UNSPECIFIED, leapmuxv1.MessageCompletion_MESSAGE_COMPLETION_COMPLETE)

	resp := listLandmarks(t, d, "agent-1")
	require.Len(t, resp.GetLandmarks(), 4)

	want := []struct {
		seq        int64
		kind       leapmuxv1.LandmarkKind
		completion leapmuxv1.MessageCompletion
	}{
		{seq1, leapmuxv1.LandmarkKind_LANDMARK_KIND_USER_MESSAGE, leapmuxv1.MessageCompletion_MESSAGE_COMPLETION_UNSPECIFIED},
		{seq2, leapmuxv1.LandmarkKind_LANDMARK_KIND_TURN_END, leapmuxv1.MessageCompletion_MESSAGE_COMPLETION_INTERRUPTED},
		{seq3, leapmuxv1.LandmarkKind_LANDMARK_KIND_SUBAGENT_REPORT, leapmuxv1.MessageCompletion_MESSAGE_COMPLETION_UNSPECIFIED},
		{seq4, leapmuxv1.LandmarkKind_LANDMARK_KIND_FAILED_ROW, leapmuxv1.MessageCompletion_MESSAGE_COMPLETION_ERROR},
	}
	for i, w := range want {
		got := resp.GetLandmarks()[i]
		assert.Equal(t, w.seq, got.GetSeq())
		assert.Equal(t, w.kind, got.GetKind())
		assert.Equal(t, w.completion, got.GetCompletion())
		_, err := time.Parse(time.RFC3339Nano, got.GetCreatedAt())
		assert.NoError(t, err)
	}
}

func TestListLandmarks_MinSeqAfterLeadingDelete(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, d, _ := setupTestService(t)
	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		ID:            "agent-1", WorkingDir: "/tmp",
	}))
	seedLandmark(t, svc, "agent-1", "m1", leapmuxv1.LandmarkKind_LANDMARK_KIND_USER_MESSAGE)
	seq2 := seedLandmark(t, svc, "agent-1", "m2", leapmuxv1.LandmarkKind_LANDMARK_KIND_USER_MESSAGE)

	_, err := svc.Queries.DeleteMessageByAgentAndID(ctx, db.DeleteMessageByAgentAndIDParams{AgentID: "agent-1", ID: "m1"})
	require.NoError(t, err)

	resp := listLandmarks(t, d, "agent-1")
	assert.Equal(t, seq2, resp.GetMinSeq(), "min_seq follows the surviving oldest row, not 1")
	require.Len(t, resp.GetLandmarks(), 1)
	assert.Equal(t, seq2, resp.GetLandmarks()[0].GetSeq())
}

func TestListLandmarks_EmptyAgent(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, d, _ := setupTestService(t)
	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		ID:            "agent-1", WorkingDir: "/tmp",
	}))

	resp := listLandmarks(t, d, "agent-1")
	assert.Empty(t, resp.GetLandmarks())
	require.NotNil(t, resp.MinSeq, "an empty (non-error) agent reports a PRESENT 0 range, not unset")
	require.NotNil(t, resp.MaxSeq, "an empty (non-error) agent reports a PRESENT 0 range, not unset")
	assert.Equal(t, int64(0), resp.GetMinSeq())
	assert.Equal(t, int64(0), resp.GetMaxSeq())
}

func TestListLandmarks_ClosedAgent_ReturnsEmptyWithPresentRange(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, d, _ := setupTestService(t)
	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		ID:            "agent-1", WorkingDir: "/tmp",
	}))
	seedLandmark(t, svc, "agent-1", "m1", leapmuxv1.LandmarkKind_LANDMARK_KIND_USER_MESSAGE)
	require.NoError(t, closeErr(svc.Queries.CloseAgent(ctx, "agent-1")))

	resp := listLandmarks(t, d, "agent-1")
	assert.Empty(t, resp.GetLandmarks())
	require.NotNil(t, resp.MinSeq, "closed agent must report a PRESENT range, not the DB-error indeterminate (unset) signal")
	require.NotNil(t, resp.MaxSeq, "closed agent must report a PRESENT range, not the DB-error indeterminate (unset) signal")
	assert.Equal(t, int64(0), resp.GetMinSeq())
	assert.Equal(t, int64(0), resp.GetMaxSeq())
}

func TestListLandmarks_UnknownAgent_Errors(t *testing.T) {
	t.Parallel()

	_, d, _ := setupTestService(t)
	w := newTestWriter()
	dispatch(d, leapmuxv1connect.WorkerAgentServiceListLandmarksProcedure, &leapmuxv1.ListLandmarksRequest{AgentId: "nope"}, w)
	assert.Empty(t, w.responses, "an unknown agent must not produce a success response")
	require.NotEmpty(t, w.errors, "an unknown agent must produce an error")
}

func TestPersistTurnEnd_StoresTheTurnEndLandmark(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, _, w := setupTestService(t)
	sink := setupAgentWithWatcher(t, svc, w, "agent-1", leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE)

	require.NoError(t, sink.PersistTurnEnd(agent.MessageContent{
		Original:   []byte(`{"type":"result"}`),
		Completion: agent.MessageCompletionInterrupted,
	}, agent.SpanInfo{}))

	rows, err := svc.Queries.ListAllMessagesByAgentID(ctx, db.ListAllMessagesByAgentIDParams{AgentID: "agent-1", Seq: 0})
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.NotNil(t, rows[0].LandmarkKind)
	assert.Equal(t, leapmuxv1.LandmarkKind_LANDMARK_KIND_TURN_END, *rows[0].LandmarkKind)
	require.NotNil(t, rows[0].Completion)
	assert.Equal(t, leapmuxv1.MessageCompletion_MESSAGE_COMPLETION_INTERRUPTED, *rows[0].Completion)

	var broadcastKind leapmuxv1.LandmarkKind
	found := false
	for _, s := range w.streamsSnapshot() {
		ev := decodeWatchAgentEvent(t, s)
		if msg := ev.GetAgentMessage(); msg != nil && msg.GetId() == rows[0].ID {
			broadcastKind = msg.GetLandmarkKind()
			found = true
		}
	}
	require.True(t, found)
	assert.Equal(t, leapmuxv1.LandmarkKind_LANDMARK_KIND_TURN_END, broadcastKind)
}

func TestPersistTurnEnd_KeepsTheLandmarkOfACapturedTurnEnd(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, _, w := setupTestService(t)
	sink := setupAgentWithWatcher(t, svc, w, "agent-1", leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE)

	captured := agent.CaptureTranscript(sink, agent.MessageContent{
		Original:   []byte(`{"type":"result"}`),
		Completion: agent.MessageCompletionComplete,
	}, agent.SpanInfo{})
	require.NoError(t, agent.PersistCapturedTranscriptBatch(sink, func() []agent.CapturedTranscriptOperation {
		return []agent.CapturedTranscriptOperation{captured.TurnEndOperation()}
	}))

	rows, err := svc.Queries.ListAllMessagesByAgentID(ctx, db.ListAllMessagesByAgentIDParams{AgentID: "agent-1", Seq: 0})
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.NotNil(t, rows[0].LandmarkKind)
	assert.Equal(t, leapmuxv1.LandmarkKind_LANDMARK_KIND_TURN_END, *rows[0].LandmarkKind)
}

func TestPersistTurnEnd_StoresATurnEndWithNoCompletion(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, _, w := setupTestService(t)
	sink := setupAgentWithWatcher(t, svc, w, "agent-1", leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE)

	require.NoError(t, sink.PersistTurnEnd(agent.MessageContent{
		Original: []byte(`{"type":"result"}`),
	}, agent.SpanInfo{}))

	rows, err := svc.Queries.ListAllMessagesByAgentID(ctx, db.ListAllMessagesByAgentIDParams{AgentID: "agent-1", Seq: 0})
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.NotNil(t, rows[0].LandmarkKind)
	assert.Equal(t, leapmuxv1.LandmarkKind_LANDMARK_KIND_TURN_END, *rows[0].LandmarkKind)
	assert.Nil(t, rows[0].Completion)

	var broadcastKind leapmuxv1.LandmarkKind
	found := false
	for _, s := range w.streamsSnapshot() {
		ev := decodeWatchAgentEvent(t, s)
		if msg := ev.GetAgentMessage(); msg != nil && msg.GetId() == rows[0].ID {
			broadcastKind = msg.GetLandmarkKind()
			found = true
		}
	}
	require.True(t, found)
	assert.Equal(t, leapmuxv1.LandmarkKind_LANDMARK_KIND_TURN_END, broadcastKind)
}

func TestPersistTurnEnd_StoresATurnEndWithoutFrame(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, _, w := setupTestService(t)
	sink := setupAgentWithWatcher(t, svc, w, "agent-1", leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE)

	require.NoError(t, sink.PersistTurnEnd(agent.TurnEndWithoutFrame(agent.MessageCompletionError), agent.SpanInfo{}))

	rows, err := svc.Queries.ListAllMessagesByAgentID(ctx, db.ListAllMessagesByAgentIDParams{AgentID: "agent-1", Seq: 0})
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.NotNil(t, rows[0].LandmarkKind)
	assert.Equal(t, leapmuxv1.LandmarkKind_LANDMARK_KIND_TURN_END, *rows[0].LandmarkKind)
	require.NotNil(t, rows[0].Completion)
	assert.Equal(t, leapmuxv1.MessageCompletion_MESSAGE_COMPLETION_ERROR, *rows[0].Completion)

	var broadcastKind leapmuxv1.LandmarkKind
	found := false
	for _, s := range w.streamsSnapshot() {
		ev := decodeWatchAgentEvent(t, s)
		if msg := ev.GetAgentMessage(); msg != nil && msg.GetId() == rows[0].ID {
			broadcastKind = msg.GetLandmarkKind()
			found = true
		}
	}
	require.True(t, found)
	assert.Equal(t, leapmuxv1.LandmarkKind_LANDMARK_KIND_TURN_END, broadcastKind)
}

func TestPersistTurnEndUnpublished_StoresTurnEndLandmarkWithoutTurnEndEvent(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, _, w := setupTestService(t)
	sink := setupAgentWithWatcher(t, svc, w, "agent-1", leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE)
	rec := startPrivateEventRecorder(t, svc, leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_AGENTS)

	require.NoError(t, sink.PersistTurnEndUnpublished(agent.TurnEndWithoutFrame(agent.MessageCompletionError), agent.SpanInfo{}))

	rows, err := svc.Queries.ListAllMessagesByAgentID(ctx, db.ListAllMessagesByAgentIDParams{AgentID: "agent-1", Seq: 0})
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.NotNil(t, rows[0].LandmarkKind)
	assert.Equal(t, leapmuxv1.LandmarkKind_LANDMARK_KIND_TURN_END, *rows[0].LandmarkKind)
	require.NotNil(t, rows[0].Completion)
	assert.Equal(t, leapmuxv1.MessageCompletion_MESSAGE_COMPLETION_ERROR, *rows[0].Completion)

	var broadcastKind leapmuxv1.LandmarkKind
	found := false
	for _, s := range w.streamsSnapshot() {
		ev := decodeWatchAgentEvent(t, s)
		if msg := ev.GetAgentMessage(); msg != nil && msg.GetId() == rows[0].ID {
			broadcastKind = msg.GetLandmarkKind()
			found = true
		}
	}
	require.True(t, found)
	assert.Equal(t, leapmuxv1.LandmarkKind_LANDMARK_KIND_TURN_END, broadcastKind)

	svc.PrivateEvents.PublishAgentInputReplyChanged(svc.RegisteredBy(), "sync-sentinel")
	sawTurnEndEvent := false
	for evt := range rec.ch {
		if evt.GetCommand().GetAgentInputReplyChanged().GetAgentId() == "sync-sentinel" {
			break
		}
		if evt.GetCommand().GetAgentTurnEnd() != nil {
			sawTurnEndEvent = true
		}
	}
	assert.False(t, sawTurnEndEvent, "PersistTurnEndUnpublished must not emit AgentTurnEndEvent")
}

func TestPersistMessage_BroadcastsAFailedRowAsAFailedRowLandmark(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, _, w := setupTestService(t)
	sink := setupAgentWithWatcher(t, svc, w, "agent-1", leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE)

	require.NoError(t, sink.PersistMessage(
		leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT,
		agent.MessageContent{
			Original:   []byte(`{"type":"assistant"}`),
			Completion: agent.MessageCompletionError,
		},
		agent.SpanInfo{},
	))

	rows, err := svc.Queries.ListAllMessagesByAgentID(ctx, db.ListAllMessagesByAgentIDParams{AgentID: "agent-1", Seq: 0})
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Nil(t, rows[0].LandmarkKind)

	var broadcastKind leapmuxv1.LandmarkKind
	found := false
	for _, s := range w.streamsSnapshot() {
		ev := decodeWatchAgentEvent(t, s)
		if msg := ev.GetAgentMessage(); msg != nil && msg.GetId() == rows[0].ID {
			broadcastKind = msg.GetLandmarkKind()
			found = true
		}
	}
	require.True(t, found)
	assert.Equal(t, leapmuxv1.LandmarkKind_LANDMARK_KIND_FAILED_ROW, broadcastKind)
}

func TestMessageToProto_DerivesTheFailedRowLandmark(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name       string
		stored     leapmuxv1.LandmarkKind
		completion leapmuxv1.MessageCompletion
		want       leapmuxv1.LandmarkKind
	}{
		{
			name:       "error with no stored kind becomes failed row",
			stored:     leapmuxv1.LandmarkKind_LANDMARK_KIND_UNSPECIFIED,
			completion: leapmuxv1.MessageCompletion_MESSAGE_COMPLETION_ERROR,
			want:       leapmuxv1.LandmarkKind_LANDMARK_KIND_FAILED_ROW,
		},
		{
			name:       "turn end with error keeps turn end",
			stored:     leapmuxv1.LandmarkKind_LANDMARK_KIND_TURN_END,
			completion: leapmuxv1.MessageCompletion_MESSAGE_COMPLETION_ERROR,
			want:       leapmuxv1.LandmarkKind_LANDMARK_KIND_TURN_END,
		},
		{
			name:       "complete with no stored kind stays unspecified",
			stored:     leapmuxv1.LandmarkKind_LANDMARK_KIND_UNSPECIFIED,
			completion: leapmuxv1.MessageCompletion_MESSAGE_COMPLETION_COMPLETE,
			want:       leapmuxv1.LandmarkKind_LANDMARK_KIND_UNSPECIFIED,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			row := db.Message{
				ID:                 "msg-1",
				Source:             leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT,
				Content:            []byte(`{}`),
				ContentCompression: leapmuxv1.ContentCompression_CONTENT_COMPRESSION_NONE,
				LandmarkKind:       workerdb.OptionalStorageEnum(tc.stored),
				Completion:         workerdb.OptionalStorageEnum(tc.completion),
				CreatedAt:          sqltime.NewSQLiteTime(time.Now()),
			}
			msg, err := messageToProto(&row, leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE)
			require.NoError(t, err)
			assert.Equal(t, tc.want, msg.GetLandmarkKind())
		})
	}
}

func TestPersistAndBroadcast_ThreadsTheLandmarkKind(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, _, w := setupTestService(t)
	sink := setupAgentWithWatcher(t, svc, w, "agent-1", leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE)

	require.NoError(t, sink.PersistMessage(
		leapmuxv1.MessageSource_MESSAGE_SOURCE_USER,
		agent.MessageContent{
			Original:     []byte(`{"isSynthetic":true,"controlResponse":{"provider":"CLAUDE_CODE","requestId":"r","response":{"behavior":"allow"}}}`),
			LandmarkKind: leapmuxv1.LandmarkKind_LANDMARK_KIND_CONTROL_RESPONSE,
		},
		agent.SpanInfo{},
	))

	rows, err := svc.Queries.ListAllMessagesByAgentID(ctx, db.ListAllMessagesByAgentIDParams{AgentID: "agent-1", Seq: 0})
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, leapmuxv1.LandmarkKind_LANDMARK_KIND_CONTROL_RESPONSE, workerdb.StorageEnumValue(rows[0].LandmarkKind), "persisted row must carry the landmark kind")

	var broadcastKind leapmuxv1.LandmarkKind
	found := false
	for _, s := range w.streamsSnapshot() {
		ev := decodeWatchAgentEvent(t, s)
		if msg := ev.GetAgentMessage(); msg != nil && msg.GetId() == rows[0].ID {
			broadcastKind = msg.GetLandmarkKind()
			found = true
		}
	}
	require.True(t, found, "the persisted row must be broadcast")
	assert.Equal(t, leapmuxv1.LandmarkKind_LANDMARK_KIND_CONTROL_RESPONSE, broadcastKind, "broadcast must carry the landmark kind")
}

// Interrupt notices do not carry the landmark that identifies a control response.
func TestPersistSyntheticUserMessage_LeavesInterruptNoticeUnmarked(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, _, _ := setupTestService(t)
	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
		ID: "agent-1", WorkingDir: t.TempDir(),
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
	}))

	svc.enqueueSyntheticUserMessage("agent-1", leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX, "[Request interrupted by user]")

	rows, err := svc.Queries.ListAllMessagesByAgentID(ctx, db.ListAllMessagesByAgentIDParams{AgentID: "agent-1", Seq: 0})
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, leapmuxv1.MessageSource_MESSAGE_SOURCE_USER, rows[0].Source)
	assert.Equal(t, leapmuxv1.LandmarkKind_LANDMARK_KIND_UNSPECIFIED, workerdb.StorageEnumValue(rows[0].LandmarkKind), "the interrupt notice stays unmarked")
}

func TestPersistControlResponseAnswerRows_SingleStructuredRow(t *testing.T) {
	t.Parallel()

	ctx := context.Background()

	mk := func(t *testing.T, selfDisplayed, clear bool) controlResponsePlan {
		t.Helper()
		var plan controlResponsePlan
		plan.requestMeta.RequestID = "req-1"
		plan.requestMeta.Loaded = true
		plan.hasDecision = true
		plan.decision.Response.Response.Behavior = contracts.ControlAnswerBehaviorAllow
		plan.settings = &leapmuxv1.PlanApprovalSettings{ClearContext: clear}
		plan.resolution.PlanModeControl = agent.PlanModeControlExit
		plan.resolution.SelfDisplayed = selfDisplayed
		plan.resolution.Content = []byte(`{"response":{"request_id":"req-1","response":{"behavior":"allow"}}}`)
		require.NoError(t, plan.encodePlanApprovalSettings())
		return plan
	}

	t.Run("non-self-displayed persists one marked structured row", func(t *testing.T) {
		svc, _, _ := setupTestService(t)
		require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
			ID: "agent-1", WorkingDir: t.TempDir(),
			AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		}))
		persistControlResponseAnswerForTest(t, svc, "agent-1", leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE, mk(t, false, false))
		rows, err := svc.Queries.ListAllMessagesByAgentID(ctx, db.ListAllMessagesByAgentIDParams{AgentID: "agent-1", Seq: 0})
		require.NoError(t, err)
		require.Len(t, rows, 1)
		assert.Equal(t, leapmuxv1.LandmarkKind_LANDMARK_KIND_CONTROL_RESPONSE, workerdb.StorageEnumValue(rows[0].LandmarkKind))
	})

	t.Run("self-displayed clear-context persists exactly one marked structured row", func(t *testing.T) {
		svc, _, _ := setupTestService(t)
		require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
			ID: "agent-1", WorkingDir: t.TempDir(),
			AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		}))
		persistControlResponseAnswerForTest(t, svc, "agent-1", leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE, mk(t, true, true))
		rows, err := svc.Queries.ListAllMessagesByAgentID(ctx, db.ListAllMessagesByAgentIDParams{AgentID: "agent-1", Seq: 0})
		require.NoError(t, err)
		require.Len(t, rows, 1, "the wiped tool_result's landmark moves to the single structured row, never a second echo")
		assert.Equal(t, leapmuxv1.LandmarkKind_LANDMARK_KIND_CONTROL_RESPONSE, workerdb.StorageEnumValue(rows[0].LandmarkKind))
	})

	t.Run("self-displayed without clear-context persists no row", func(t *testing.T) {
		svc, _, _ := setupTestService(t)
		require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
			ID: "agent-1", WorkingDir: t.TempDir(),
			AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		}))
		persistControlResponseAnswerForTest(t, svc, "agent-1", leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE, mk(t, true, false))
		rows, err := svc.Queries.ListAllMessagesByAgentID(ctx, db.ListAllMessagesByAgentIDParams{AgentID: "agent-1", Seq: 0})
		require.NoError(t, err)
		require.Empty(t, rows, "the ingested tool_result owns the landmark; no synthetic row")
	})
}

func TestReplayAgentCatchUp_ReplaysControlRequestAgentProvider(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, _, _ := setupTestService(t)
	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
		ID:            "agent-1",
		WorkingDir:    t.TempDir(),
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_PI,
	}))
	createTestControlRequest(t, ctx, svc.Output, testControlRequestParams{
		AgentID:    "agent-1",
		RequestID:  "request-1",
		Payload:    []byte(`{"type":"permission","id":"request-1"}`),
		ClaimToken: "instance-token-1",
	})

	rec := startPrivateEventRecorder(t, svc, leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_CONTROLS)

	var replayed *leapmuxv1.AgentControlRequest
	for _, evt := range rec.snapshot() {
		ctrl := evt.GetStateUpdate().GetAgentControls()
		if ctrl == nil || ctrl.GetAgentId() != "agent-1" {
			continue
		}
		for _, cr := range ctrl.GetRequests() {
			if cr.GetRequestId() == "request-1" {
				replayed = cr
				break
			}
		}
	}
	require.NotNil(t, replayed, "PrivateEvents bootstrap must include pending control requests")
	assert.Equal(t, leapmuxv1.AgentProvider_AGENT_PROVIDER_PI, replayed.GetAgentProvider(),
		"replayed control requests must preserve the provider-specific UI/response policy")
	// The replay must carry the stored per-instance claim_token so a reconnecting window echoes it back
	// on its answer and the worker's idempotency claim stays instance-scoped across the reconnect.
	assert.Equal(t, "instance-token-1", replayed.GetClaimToken(),
		"replayed control requests must carry the per-instance claim token the frontend echoes back")
}
