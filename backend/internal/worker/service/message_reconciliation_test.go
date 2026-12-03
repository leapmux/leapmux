package service

import (
	"bytes"
	"database/sql"
	"fmt"
	"math"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"
	"modernc.org/sqlite"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/tabcreation"
	"github.com/leapmux/leapmux/internal/util/sqlitedb"
	"github.com/leapmux/leapmux/internal/util/sqltime"
	"github.com/leapmux/leapmux/internal/worker/agent"
	workerdb "github.com/leapmux/leapmux/internal/worker/db"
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
	return decodeResponse(t, w, &leapmuxv1.ReconcileAgentMessagesResponse{})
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
	privateSupplement, err := agent.AppendNotificationJournal(nil, agent.MessageContent{}, agent.NotificationEntry{IdempotencyKey: "private-notification"})
	require.NoError(t, err)
	journal := db.UpdateNotificationJournalParams{
		ID: "revised", AgentID: "agent-1", SupplementalContent: privateSupplement,
		SupplementalContentCompression: leapmuxv1.ContentCompression_CONTENT_COMPRESSION_NONE,
	}
	changedRows, err := svc.Queries.UpdateNotificationJournal(t.Context(), journal)
	require.NoError(t, err)
	require.Equal(t, int64(1), changedRows)
	stored, err := svc.Queries.GetMessageByAgentIDAndSeq(t.Context(), db.GetMessageByAgentIDAndSeqParams{AgentID: "agent-1", Seq: revised})
	require.NoError(t, err)
	assert.EqualValues(t, 1, stored.NotificationEntryCount)
	privateOnly := readMessageReconciliation(t, reconcileMessageRevisions(d, &leapmuxv1.RetainedMessageRevision{Seq: revised}))
	assert.Equal(t, int32(1), privateOnly.GetCheckedMessages())
	assert.Empty(t, privateOnly.GetRevisedMessages())
	assert.Empty(t, privateOnly.GetRetractedSeqs())
	assert.Empty(t, privateOnly.GetUnavailableSeqs())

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
	assert.Empty(t, resp.GetRevisedMessages()[0].GetSupplementalContent())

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

	svc.MaxMessageSize = proto.Size(&leapmuxv1.ReconcileAgentMessagesResponse{
		CheckedMessages: 1, UnavailableSeqs: []int64{retained[0].GetSeq()},
	}) - 1
	w := reconcileMessageRevisions(d, retained...)
	require.Len(t, w.errors, 1)
	assert.Equal(t, int32(codes.ResourceExhausted), w.errors[0].code)
}

func TestReconcileAgentMessages_UsesThePackedRetractionSize(t *testing.T) {
	t.Parallel()
	svc, d := reconcileMessageFixture(t)
	var retained []*leapmuxv1.RetainedMessageRevision
	var removed []int64
	for seq := int64(2); seq <= 128; seq++ {
		retained = append(retained, &leapmuxv1.RetainedMessageRevision{Seq: seq})
		removed = append(removed, seq)
	}
	want := &leapmuxv1.ReconcileAgentMessagesResponse{CheckedMessages: int32(len(removed)), RetractedSeqs: removed}
	svc.MaxMessageSize = proto.Size(want)
	resp := readMessageReconciliation(t, reconcileMessageRevisions(d, retained...))
	assert.True(t, proto.Equal(want, resp))

	svc.MaxMessageSize--
	resp = readMessageReconciliation(t, reconcileMessageRevisions(d, retained...))
	assert.Equal(t, int32(len(removed)-1), resp.GetCheckedMessages())
	assert.Equal(t, removed[:len(removed)-1], resp.GetRetractedSeqs())
}

func TestReconcileAgentMessages_ContinuesPastAnUnavailableRevision(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		name       string
		content    []byte
		supplement []byte
	}{
		{name: "oversized", content: bytes.Repeat([]byte("x"), contracts.MaxPlaintextPerChunk)},
		{name: "corrupt", content: []byte(`{}`), supplement: []byte(`{"provider":`)},
	} {
		t.Run(test.name, func(t *testing.T) {
			svc, d := reconcileMessageFixture(t)
			svc.MaxMessageSize = contracts.MaxPlaintextPerChunk
			unavailable := seedReconciliationRow(t, svc, "unavailable", test.content)
			deleted := seedReconciliationRow(t, svc, "deleted", []byte(`{}`))
			updated := seedReconciliationRow(t, svc, "updated", []byte(`{"healthy":true}`))
			_, err := svc.Queries.DeleteMessageByAgentAndID(t.Context(), db.DeleteMessageByAgentAndIDParams{ID: "deleted", AgentID: "agent-1"})
			require.NoError(t, err)
			journal := db.UpdateNotificationJournalParams{
				AgentID: "agent-1", ID: "unavailable", TranscriptOnly: true,
				SupplementalContent:            test.supplement,
				SupplementalContentCompression: leapmuxv1.ContentCompression_CONTENT_COMPRESSION_NONE,
			}
			_, err = svc.Queries.UpdateNotificationJournal(t.Context(), journal)
			require.NoError(t, err)
			journal.ID, journal.SupplementalContent = "updated", nil
			_, err = svc.Queries.UpdateNotificationJournal(t.Context(), journal)
			require.NoError(t, err)

			resp := readMessageReconciliation(t, reconcileMessageRevisions(d,
				&leapmuxv1.RetainedMessageRevision{Seq: unavailable},
				&leapmuxv1.RetainedMessageRevision{Seq: deleted},
				&leapmuxv1.RetainedMessageRevision{Seq: updated},
			))
			assert.Equal(t, int32(3), resp.GetCheckedMessages())
			assert.Equal(t, []int64{deleted}, resp.GetRetractedSeqs())
			assert.Equal(t, []int64{unavailable}, resp.GetUnavailableSeqs())
			require.Len(t, resp.GetRevisedMessages(), 1)
			assert.Equal(t, updated, resp.GetRevisedMessages()[0].GetSeq())
			assert.Equal(t, int64(1), resp.GetRevisedMessages()[0].GetSupplementalRevision())
		})
	}
}

func TestReconcileAgentMessages_KeepsOneSnapshotAcrossConcurrentDeletion(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "worker.db")
	reader, err := workerdb.Open(path, sqlitedb.Config{})
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, reader.Close()) })
	require.NoError(t, workerdb.Migrate(ctx, reader))
	reader.SetMaxOpenConns(2)
	reader.SetMaxIdleConns(2)
	writer, err := workerdb.Open(path, sqlitedb.Config{})
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, writer.Close()) })
	writeQueries := db.New(writer)
	svc := &Service{DB: reader, Queries: db.New(reader)}
	require.NoError(t, writeQueries.CreateAgent(ctx, db.CreateAgentParams{
		ID: "agent-1", WorkingDir: t.TempDir(), AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
	}))
	content := []byte(`{"snapshot":true}`)
	seq := seedReconciliationRow(t, svc, "revised", content)
	_, err = writeQueries.UpdateNotificationJournal(ctx, db.UpdateNotificationJournalParams{
		ID: "revised", AgentID: "agent-1", TranscriptOnly: true,
		SupplementalContentCompression: leapmuxv1.ContentCompression_CONTENT_COMPRESSION_NONE,
	})
	require.NoError(t, err)

	// The metadata SELECT does not read content. Delete the row just before SQLite
	// executes the body SELECT. Two reader connections expose a body query that
	// escapes the transaction without making it wait for the transaction to end.
	var deleteOnce sync.Once
	var deletedSeq int64
	var deleteErr error
	deleteBeforeBody := func(action sqlite.AuthorizerActionCode, table, column, _, _ string) sqlite.AuthorizerReturnCode {
		if action == sqlite.AuthRead && table == "messages" && column == "content" {
			deleteOnce.Do(func() {
				deletedSeq, deleteErr = writeQueries.DeleteMessageByAgentAndID(ctx, db.DeleteMessageByAgentAndIDParams{ID: "revised", AgentID: "agent-1"})
			})
		}
		return sqlite.AuthorizerOK
	}
	var connections []*sql.Conn
	for range 2 {
		connection, err := reader.Conn(ctx)
		require.NoError(t, err)
		t.Cleanup(func() { _ = connection.Close() })
		require.NoError(t, connection.Raw(func(raw any) error {
			return raw.(sqlite.AuthorizerRegisterer).RegisterAuthorizer(deleteBeforeBody)
		}))
		connections = append(connections, connection)
	}
	for _, connection := range connections {
		require.NoError(t, connection.Close())
	}

	owner := db.Agent{ID: "agent-1", AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE}
	retained := []*leapmuxv1.RetainedMessageRevision{{Seq: seq}}
	resp, err := svc.compareRetainedAgentMessages(ctx, owner, retained, contracts.MaxPlaintextPerChunk)
	require.NoError(t, err)
	require.NoError(t, deleteErr)
	assert.Equal(t, seq, deletedSeq)
	require.Len(t, resp.GetRevisedMessages(), 1)
	assert.Equal(t, content, resp.GetRevisedMessages()[0].GetContent())
	assert.Empty(t, resp.GetRetractedSeqs())

	resp, err = svc.compareRetainedAgentMessages(ctx, owner, retained, contracts.MaxPlaintextPerChunk)
	require.NoError(t, err)
	assert.Equal(t, []int64{seq}, resp.GetRetractedSeqs())
	assert.Empty(t, resp.GetRevisedMessages())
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

func TestReconcileAgentMessagesMaximumRequestFitsMinimumChannel(t *testing.T) {
	t.Parallel()
	retained := make([]*leapmuxv1.RetainedMessageRevision, contracts.RetainedMessageLimit)
	for i := range retained {
		retained[i] = &leapmuxv1.RetainedMessageRevision{
			Seq:                  math.MaxInt64 - int64(len(retained)-1-i),
			SupplementalRevision: math.MaxInt64,
		}
	}
	payload, err := proto.Marshal(&leapmuxv1.ReconcileAgentMessagesRequest{
		AgentId: strings.Repeat("a", tabcreation.MaxTabIDBytes), Retained: retained,
	})
	require.NoError(t, err)
	frame := &leapmuxv1.InnerMessage{Kind: &leapmuxv1.InnerMessage_Request{Request: &leapmuxv1.InnerRpcRequest{
		Method: leapmuxv1connect.WorkerAgentServiceReconcileAgentMessagesProcedure, Payload: payload,
	}}}
	assert.LessOrEqual(t, proto.Size(frame), contracts.MaxPlaintextPerChunk)
}
