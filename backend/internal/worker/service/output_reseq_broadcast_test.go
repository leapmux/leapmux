package service

import (
	"context"
	"encoding/json"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/channel"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
)

// agentMessageCapturingWriter records every broadcast AgentChatMessage (persisted
// rows only, seq >= 0) so a test can inspect the move metadata the worker stamps.
type agentMessageCapturingWriter struct {
	channelID string
	mu        sync.Mutex
	msgs      []*leapmuxv1.AgentChatMessage
}

func (w *agentMessageCapturingWriter) SendResponse(_ *leapmuxv1.InnerRpcResponse) error { return nil }
func (w *agentMessageCapturingWriter) SendError(_ int32, _ string) error                { return nil }
func (w *agentMessageCapturingWriter) SendErrorWithDetails(_ int32, _ string, _ leapmuxv1.RpcErrorDomain, _ leapmuxv1.RpcErrorReason) error {
	return nil
}
func (w *agentMessageCapturingWriter) ChannelID() string   { return w.channelID }
func (*agentMessageCapturingWriter) MaxPayloadBudget() int { return 0 }
func (*agentMessageCapturingWriter) BindStream(channel.StreamController) (func(), bool) {
	return func() {}, false
}
func (w *agentMessageCapturingWriter) SendStream(s *leapmuxv1.InnerStreamMessage) error {
	resp := &leapmuxv1.WatchEventsResponse{}
	if err := proto.Unmarshal(s.GetPayload(), resp); err != nil {
		return nil
	}
	msg := resp.GetAgentEvent().GetAgentMessage()
	if msg == nil || msg.GetSeq() < 0 {
		return nil
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	w.msgs = append(w.msgs, msg)
	return nil
}

func (w *agentMessageCapturingWriter) snapshot() []*leapmuxv1.AgentChatMessage {
	w.mu.Lock()
	defer w.mu.Unlock()
	out := make([]*leapmuxv1.AgentChatMessage, len(w.msgs))
	copy(out, w.msgs)
	return out
}

// TestNotificationReseqBroadcast_CarriesPreviousSeq pins the protocol contract for the
// reseq move: consolidating a second adjacent notification reseqs the thread row to a
// new tail seq, and the broadcast must mark the move with previous_seq = the OLD seq.
// A consumer (the CLI follower, the frontend store) reconciles the row by id off that
// marker instead of treating the re-emission as a brand-new message. The first
// (standalone) broadcast must carry previous_seq 0 -- it is not a move.
func TestNotificationReseqBroadcast_CarriesPreviousSeq(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, _, _ := setupTestService(t)
	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
		ID:            "agent-1",
		WorkingDir:    t.TempDir(),
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
	}))

	mock := &agentMessageCapturingWriter{channelID: "ch-1"}
	registerAgentWatch(svc, "ch-1", "agent-1", leapmuxv1.WatchMode_WATCH_MODE_FULL, mock)

	sink := newTestRootOutputSink(t, svc.Output, "agent-1", leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE)
	first, err := json.Marshal(map[string]any{"type": "context_cleared"})
	require.NoError(t, err)
	second, err := json.Marshal(map[string]any{"type": "interrupted"})
	require.NoError(t, err)

	// First notification opens a standalone thread (a NEW row, no move).
	persistNotif(t, sink, leapmuxv1.MessageSource_MESSAGE_SOURCE_LEAPMUX, first)
	// Second adjacent notification consolidates into the thread, reseq'ing it to the tail.
	persistNotif(t, sink, leapmuxv1.MessageSource_MESSAGE_SOURCE_LEAPMUX, second)

	msgs := mock.snapshot()
	require.Len(t, msgs, 2, "the standalone create and the consolidation reseq each broadcast once")

	assert.Equal(t, int64(0), msgs[0].GetPreviousSeq(), "a brand-new standalone notification is not a move")
	firstSeq := msgs[0].GetSeq()

	// The consolidation re-broadcasts the SAME id at a strictly-higher seq, marked as a
	// move FROM the standalone's seq.
	assert.Equal(t, msgs[0].GetId(), msgs[1].GetId(), "the consolidation moves the same row")
	assert.Greater(t, msgs[1].GetSeq(), firstSeq, "the reseq lands at a new, higher tail seq")
	assert.Equal(t, firstSeq, msgs[1].GetPreviousSeq(), "previous_seq marks the seq the row moved from")
}

func TestNotificationReseqBroadcast_CarriesTheLandmarkKind(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, _, _ := setupTestService(t)
	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
		ID:            "agent-1",
		WorkingDir:    t.TempDir(),
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
	}))

	mock := &agentMessageCapturingWriter{channelID: "ch-1"}
	registerAgentWatch(svc, "ch-1", "agent-1", leapmuxv1.WatchMode_WATCH_MODE_FULL, mock)

	sink := newTestRootOutputSink(t, svc.Output, "agent-1", leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE)
	first, err := json.Marshal(map[string]any{"type": "context_cleared"})
	require.NoError(t, err)
	second, err := json.Marshal(map[string]any{"type": "interrupted"})
	require.NoError(t, err)

	// Threaded notification, then standalone subagent report, then another threaded notification
	// that joins the report row and moves it to a new sequence.
	persistNotif(t, sink, leapmuxv1.MessageSource_MESSAGE_SOURCE_LEAPMUX, first)
	_, err = sink.PersistSubagentReport(agent.SubagentReportWrite{
		ReportID: "rep-1", Report: agent.SubagentReport{Text: "Done"},
	})
	require.NoError(t, err)
	persistNotif(t, sink, leapmuxv1.MessageSource_MESSAGE_SOURCE_LEAPMUX, second)

	rows, err := svc.Queries.ListAllMessagesByAgentID(ctx, db.ListAllMessagesByAgentIDParams{AgentID: "agent-1", Seq: 0})
	require.NoError(t, err)
	require.Len(t, rows, 2)
	require.NotNil(t, rows[1].LandmarkKind)
	assert.Equal(t, leapmuxv1.LandmarkKind_LANDMARK_KIND_SUBAGENT_REPORT, *rows[1].LandmarkKind)

	msgs := mock.snapshot()
	require.Len(t, msgs, 3)
	reportOriginalSeq := msgs[1].GetSeq()
	moved := msgs[2]
	assert.Equal(t, leapmuxv1.LandmarkKind_LANDMARK_KIND_SUBAGENT_REPORT, moved.GetLandmarkKind())
	assert.Equal(t, reportOriginalSeq, moved.GetPreviousSeq())
	assert.Greater(t, moved.GetSeq(), reportOriginalSeq)
}
