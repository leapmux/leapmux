package service

import (
	"bytes"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/util/sqltime"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
)

func reconcileMessageFixture(t *testing.T) (*Service, testRPCDispatcher) {
	t.Helper()
	svc, dispatcher, _ := setupTestService(t)
	require.NoError(t, svc.Queries.CreateAgent(t.Context(), db.CreateAgentParams{
		ID: "agent-1", WorkingDir: "/tmp", AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
	}))
	return svc, dispatcher
}

func seedReconciliationRow(t *testing.T, svc *Service, id string, content []byte) int64 {
	t.Helper()
	seq, err := createMessageRow(t.Context(), svc.Queries, db.CreateMessageParams{
		ID: id, AgentID: "agent-1", Source: leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT,
		Content: content, ContentCompression: leapmuxv1.ContentCompression_CONTENT_COMPRESSION_NONE,
		CreatedAt: sqltime.NewSQLiteTime(time.Unix(1700000000, 0).UTC()),
	})
	require.NoError(t, err)
	return seq
}

func reconcileMessageRevisions(d testRPCDispatcher, retained ...*leapmuxv1.RetainedMessageRevision) *testResponseWriter {
	w := newTestWriter()
	dispatch(d, leapmuxv1connect.WorkerAgentServiceReconcileAgentMessagesProcedure,
		&leapmuxv1.ReconcileAgentMessagesRequest{AgentId: "agent-1", Retained: retained}, w)
	return w
}

func readMessageReconciliation(t *testing.T, w *testResponseWriter) *leapmuxv1.ReconcileAgentMessagesResponse {
	t.Helper()
	require.Empty(t, w.errors)
	require.Len(t, w.responses, 1)
	resp := &leapmuxv1.ReconcileAgentMessagesResponse{}
	require.NoError(t, proto.Unmarshal(w.responses[0].GetPayload(), resp))
	return resp
}

func TestReconcileAgentMessages_ReturnsOnlyRetractionsAndRevisions(t *testing.T) {
	t.Parallel()
	svc, d := reconcileMessageFixture(t)
	unchanged := seedReconciliationRow(t, svc, "unchanged", []byte("already retained"))
	_ = seedReconciliationRow(t, svc, "outside", []byte("outside the retained window"))
	deleted := seedReconciliationRow(t, svc, "deleted", []byte("old fallback output"))
	revised := seedReconciliationRow(t, svc, "revised", []byte("same sequence"))
	_, err := svc.Queries.DeleteMessageByAgentAndID(t.Context(), db.DeleteMessageByAgentAndIDParams{ID: "deleted", AgentID: "agent-1"})
	require.NoError(t, err)
	journal := db.UpdateNotificationJournalParams{ID: "revised", AgentID: "agent-1", SupplementalContentCompression: leapmuxv1.ContentCompression_CONTENT_COMPRESSION_NONE}
	_, err = svc.Queries.UpdateNotificationJournal(t.Context(), journal)
	require.NoError(t, err)
	journal.TranscriptOnly = true
	_, err = svc.Queries.UpdateNotificationJournal(t.Context(), journal)
	require.NoError(t, err)

	resp := readMessageReconciliation(t, reconcileMessageRevisions(d,
		&leapmuxv1.RetainedMessageRevision{Seq: unchanged},
		&leapmuxv1.RetainedMessageRevision{Seq: deleted},
		&leapmuxv1.RetainedMessageRevision{Seq: revised},
	))
	assert.Equal(t, int32(3), resp.GetCheckedMessages())
	assert.Equal(t, []int64{deleted}, resp.GetRetractedSeqs())
	require.Len(t, resp.GetRevisedMessages(), 1)
	assert.Equal(t, revised, resp.GetRevisedMessages()[0].GetSeq())
	assert.Equal(t, int64(1), resp.GetRevisedMessages()[0].GetSupplementalRevision())
	assert.True(t, resp.GetRevisedMessages()[0].GetTranscriptOnly())

	resp = readMessageReconciliation(t, reconcileMessageRevisions(d, &leapmuxv1.RetainedMessageRevision{Seq: revised, SupplementalRevision: 1}))
	assert.Equal(t, int32(1), resp.GetCheckedMessages())
	assert.Empty(t, resp.GetRevisedMessages())
}

func TestReconcileAgentMessages_StopsBeforeExceedingPayloadBudget(t *testing.T) {
	t.Parallel()
	svc, d := reconcileMessageFixture(t)
	var retained []*leapmuxv1.RetainedMessageRevision
	for i := range 2 {
		id := fmt.Sprintf("revision-%d", i)
		seq := seedReconciliationRow(t, svc, id, bytes.Repeat([]byte("content"), 128))
		_, err := svc.Queries.UpdateNotificationJournal(t.Context(), db.UpdateNotificationJournalParams{
			ID: id, AgentID: "agent-1", TranscriptOnly: true,
			SupplementalContentCompression: leapmuxv1.ContentCompression_CONTENT_COMPRESSION_NONE,
		})
		require.NoError(t, err)
		retained = append(retained, &leapmuxv1.RetainedMessageRevision{Seq: seq})
	}
	first := readMessageReconciliation(t, reconcileMessageRevisions(d, retained[0]))
	require.Len(t, first.GetRevisedMessages(), 1)
	svc.MaxMessageSize = proto.Size(first)

	partial := readMessageReconciliation(t, reconcileMessageRevisions(d, retained...))
	assert.True(t, proto.Equal(first, partial))
	rest := readMessageReconciliation(t, reconcileMessageRevisions(d, retained[partial.GetCheckedMessages():]...))
	require.Len(t, rest.GetRevisedMessages(), 1)
	assert.Equal(t, retained[1].GetSeq(), rest.GetRevisedMessages()[0].GetSeq())

	for seq := int64(3); seq <= 128; seq++ {
		retained = append(retained, &leapmuxv1.RetainedMessageRevision{Seq: seq})
	}
	// A count of 128 needs two varint bytes, but the one-row reply still fits.
	partial = readMessageReconciliation(t, reconcileMessageRevisions(d, retained...))
	assert.True(t, proto.Equal(first, partial))

	svc.MaxMessageSize--
	w := reconcileMessageRevisions(d, retained...)
	require.Len(t, w.errors, 1)
	assert.Equal(t, int32(codes.ResourceExhausted), w.errors[0].code)
}

func TestReconcileAgentMessages_RejectsInvalidRetainedEntries(t *testing.T) {
	t.Parallel()
	_, d := reconcileMessageFixture(t)
	tests := map[string][]*leapmuxv1.RetainedMessageRevision{
		"zero":              {{Seq: 0}},
		"negative seq":      {{Seq: -1}},
		"negative revision": {{Seq: 1, SupplementalRevision: -1}},
		"duplicate":         {{Seq: 1}, {Seq: 1}},
		"unordered":         {{Seq: 2}, {Seq: 1}},
		"too many":          make([]*leapmuxv1.RetainedMessageRevision, contracts.RetainedMessageLimit+1),
	}
	for name, retained := range tests {
		t.Run(name, func(t *testing.T) {
			w := reconcileMessageRevisions(d, retained...)
			require.Len(t, w.errors, 1)
			assert.Equal(t, int32(codes.InvalidArgument), w.errors[0].code)
		})
	}
	resp := readMessageReconciliation(t, reconcileMessageRevisions(d))
	assert.Zero(t, resp.GetCheckedMessages())
}
