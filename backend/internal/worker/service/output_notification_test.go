package service

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/util/msgcodec"
	"github.com/leapmux/leapmux/internal/util/sqltime"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/agent"
	workerdb "github.com/leapmux/leapmux/internal/worker/db"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/leapmux/leapmux/internal/worker/inputqueue"
)

type storedNotificationEntry struct {
	IdempotencyKey    string `json:"idempotency_key"`
	FingerprintBase64 string `json:"fingerprint_base64"`
}

func TestNotificationAdmissionRejectsAnUnknownWriteModeBeforeEffects(t *testing.T) {
	t.Parallel()
	svc, services := setupRootSink(t, "unknown-notification-mode")
	sink := requireRootOutputSink(t, svc.Output, "unknown-notification-mode")
	services.UpdateSessionID("native-session")
	before, err := svc.Queries.GetAgentByID(t.Context(), sink.agentID)
	require.NoError(t, err)
	for _, mode := range []notificationWriteMode{0, 255} {
		content := services.CaptureMessage(agent.MessageContent{Original: []byte(`{"type":"system","text":"unchanged"}`), IdempotencyKey: "same-key", WriteReceipt: agent.NewTranscriptWriteReceipt()}, agent.SpanInfo{})
		stored, err := svc.Output.writeNotification(sink.agentID, sink.agentProvider, sink.plugin, leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT, content, mode)
		assert.ErrorContains(t, err, "write mode")
		assert.False(t, stored)
		_, committed := content.WriteReceipt.StoredMessageSequence()
		assert.False(t, committed)
	}
	rows, err := svc.Queries.ListAllMessagesByAgentID(t.Context(), db.ListAllMessagesByAgentIDParams{AgentID: sink.agentID})
	require.NoError(t, err)
	assert.Empty(t, rows)
	after, err := svc.Queries.GetAgentByID(t.Context(), sink.agentID)
	require.NoError(t, err)
	assert.Equal(t, before.MessageSeqHwm, after.MessageSeqHwm)
	stored, err := services.PersistNotification(leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT, agent.MessageContent{Original: []byte(`{"type":"system","text":"unchanged"}`), IdempotencyKey: "same-key"})
	require.NoError(t, err)
	assert.True(t, stored)
}

func TestNotificationAdmissionRejectsAnExplicitUnknownCompletionBeforeEffects(t *testing.T) {
	t.Parallel()
	for _, operation := range []string{"message", "divider", "notification"} {
		t.Run(operation, func(t *testing.T) {
			t.Parallel()
			svc, delegate, agentID, _ := setupBgTaskTestWithService(t)
			sink := agent.NewModelProgressResetSink(delegate)
			sink.UpdateSessionID("native-session")
			sink.ReportProgress(agent.NativeTokenProgress("current-model", 17))
			output := requireRootOutputSink(t, svc.Output, agentID)
			stopCapturedProgressTimers(output.progress)
			beforeProgress := output.progress.snapshotInfo()
			beforeRows, err := svc.Queries.ListAllMessagesByAgentID(t.Context(), db.ListAllMessagesByAgentIDParams{AgentID: agentID})
			require.NoError(t, err)
			beforeAgent, err := svc.Queries.GetAgentByID(t.Context(), agentID)
			require.NoError(t, err)
			beforeTodos, err := svc.Output.LoadTodos(t.Context(), agentID)
			require.NoError(t, err)
			writer := &testResponseWriter{channelID: "unknown-completion-admission"}
			registerAgentWatch(svc, writer.channelID, agentID, writer)
			original, err := agent.MarshalAssembledMessage(agent.AssembledMessageKindText, "exact native bytes", agent.MessageCompletionComplete)
			require.NoError(t, err)
			receipt := agent.NewTranscriptWriteReceipt()
			content := agent.MessageContent{Original: original, IdempotencyKey: "native-key", Completion: "unknown-explicit-completion", WriteReceipt: receipt}
			persist := func(content agent.MessageContent) error {
				switch operation {
				case "message":
					return sink.PersistMessage(leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT, content, agent.SpanInfo{})
				case "divider":
					return sink.PersistTurnEnd(content, agent.SpanInfo{})
				default:
					broadcast, err := sink.PersistNotification(leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT, content)
					if content.Completion == "unknown-explicit-completion" {
						assert.False(t, broadcast)
					}
					return err
				}
			}
			err = persist(content)
			assert.ErrorContains(t, err, "unknown completion")
			afterRows, queryErr := svc.Queries.ListAllMessagesByAgentID(t.Context(), db.ListAllMessagesByAgentIDParams{AgentID: agentID})
			require.NoError(t, queryErr)
			assert.Equal(t, beforeRows, afterRows)
			afterAgent, queryErr := svc.Queries.GetAgentByID(t.Context(), agentID)
			require.NoError(t, queryErr)
			assert.Equal(t, beforeAgent.MessageSeqHwm, afterAgent.MessageSeqHwm)
			afterTodos, queryErr := svc.Output.LoadTodos(t.Context(), agentID)
			require.NoError(t, queryErr)
			assert.Equal(t, beforeTodos, afterTodos)
			assert.Equal(t, beforeProgress, output.progress.snapshotInfo())
			assert.Empty(t, writer.streamsSnapshot(), "refused admission produces no stored row, divider or progress frame")
			_, stored := receipt.StoredMessageSequence()
			assert.False(t, stored)
			assert.False(t, receipt.ClaimModelReset())
			assert.False(t, receipt.ClaimSourceObservation())
			assert.False(t, receipt.ClaimContextUsage())
			assert.False(t, receipt.ClaimOutputCompletion())
			if err != nil {
				content.Completion = agent.MessageCompletionComplete
				content.WriteReceipt = agent.NewTranscriptWriteReceipt()
				require.NoError(t, persist(content))
				rows, queryErr := svc.Queries.ListAllMessagesByAgentID(t.Context(), db.ListAllMessagesByAgentIDParams{AgentID: agentID})
				require.NoError(t, queryErr)
				assert.Len(t, rows, len(beforeRows)+1, "refused admission must not claim the native key")
			}
		})
	}
}

func TestNotificationHistoricalObservationWithoutAReferenceKeepsTheEarlierAggregate(t *testing.T) {
	t.Parallel()
	svc, sink, agentID, _ := setupBgTaskTestWithService(t)
	sink.UpdateSessionID("native-session")
	first := agent.MessageContent{Original: []byte(`{"type":"system","text":"first current notice"}`), IdempotencyKey: "first-current"}
	_, err := sink.PersistNotification(leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT, first)
	require.NoError(t, err)
	before, err := svc.Queries.ListAllMessagesByAgentID(t.Context(), db.ListAllMessagesByAgentIDParams{AgentID: agentID})
	require.NoError(t, err)
	require.Len(t, before, 1)
	replacement := newTestRootOutputSink(t, svc.Output, agentID, leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE)
	replacement.UpdateSessionID("native-session")
	replacement.ReportProgress(agent.NativeTokenProgress("current-model", 17))
	current := requireRootOutputSink(t, svc.Output, agentID)
	stopCapturedProgressTimers(current.progress)
	progress := current.progress.snapshotInfo()
	beforeTodos, err := svc.Output.LoadTodos(t.Context(), agentID)
	require.NoError(t, err)
	writer := &testResponseWriter{channelID: "new-historical-notice"}
	registerAgentWatch(svc, writer.channelID, agentID, writer)
	privateRec := startPrivateEventRecorder(t, svc, leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_AGENTS)
	fresh := sink.CaptureMessage(agent.MessageContent{Original: []byte(`{"type":"system","text":"new historical notice"}`), IdempotencyKey: "new-historical"}, agent.SpanInfo{})
	owner := fresh.Publication.Owner().(*transcriptOwner)
	assert.Nil(t, owner.thread.reference)
	assert.False(t, owner.IsCurrent())
	_, err = sink.PersistNotification(leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT, fresh)
	require.NoError(t, err)
	after, err := svc.Queries.ListAllMessagesByAgentID(t.Context(), db.ListAllMessagesByAgentIDParams{AgentID: agentID})
	require.NoError(t, err)
	require.Len(t, after, 2)
	assert.Equal(t, before[0], after[0], "the new historical observation owns no earlier aggregate")
	assert.True(t, after[1].TranscriptOnly)
	assert.Equal(t, "native-session", after[1].AgentSessionID)
	entries := readStoredNotificationEntries(t, after[1])
	require.Len(t, entries, 1)
	assertNotificationEntryIdentity(t, leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE, fresh, after[1], entries[0])
	assert.Equal(t, progress, current.progress.snapshotInfo())
	afterTodos, err := svc.Output.LoadTodos(t.Context(), agentID)
	require.NoError(t, err)
	assert.Equal(t, beforeTodos, afterTodos)
	for _, stream := range writer.streamsSnapshot() {
		event := decodeWatchAgentEvent(t, stream)
		assert.Nil(t, event.GetTodosChanged())
		if message := event.GetAgentMessage(); message != nil {
			assert.Equal(t, after[1].ID, message.Id)
			assert.True(t, message.TranscriptOnly)
		}
	}
	for _, evt := range privateRec.snapshot() {
		assert.Nil(t, evt.GetCommand().GetAgentTurnEnd())
	}
}

func readStoredNotificationEntries(t *testing.T, row db.Message) []storedNotificationEntry {
	t.Helper()
	encoded, err := msgcodec.Decompress(row.SupplementalContent, row.SupplementalContentCompression)
	require.NoError(t, err)
	if len(encoded) == 0 {
		return nil
	}
	var envelope struct {
		Metadata struct {
			Entries []storedNotificationEntry `json:"notification_entries"`
		} `json:"metadata"`
	}
	require.NoError(t, json.Unmarshal(encoded, &envelope))
	return envelope.Metadata.Entries
}

func notificationEntryCount(t *testing.T, svc *Service, agentID string) int {
	t.Helper()
	rows, err := svc.Queries.ListAllMessagesByAgentID(t.Context(), db.ListAllMessagesByAgentIDParams{AgentID: agentID})
	require.NoError(t, err)
	var count int
	for _, row := range rows {
		count += len(readStoredNotificationEntries(t, row))
	}
	return count
}

func notificationFingerprintReference(provider leapmuxv1.AgentProvider, source leapmuxv1.MessageSource, content agent.MessageContent) [sha256.Size]byte {
	_, completion := agent.MessageMetadata(content)
	var framed bytes.Buffer
	for _, ordinal := range []int32{int32(provider), int32(source), int32(completion)} {
		framed.Write(binary.BigEndian.AppendUint64(nil, 4))
		framed.Write(binary.BigEndian.AppendUint32(nil, uint32(ordinal)))
	}
	for _, part := range [][]byte{content.Original, content.Supplemental, content.Metadata} {
		framed.Write(binary.BigEndian.AppendUint64(nil, uint64(len(part))))
		framed.Write(part)
	}
	return sha256.Sum256(framed.Bytes())
}

// provider is the agent's: the fingerprint covers it, and no message row stores it.
func assertNotificationEntryIdentity(t *testing.T, provider leapmuxv1.AgentProvider, expected agent.MessageContent, row db.Message, stored storedNotificationEntry) {
	t.Helper()
	assert.Equal(t, expected.IdempotencyKey, stored.IdempotencyKey)
	decoded, err := base64.StdEncoding.DecodeString(stored.FingerprintBase64)
	require.NoError(t, err)
	require.Len(t, decoded, sha256.Size)
	want := notificationFingerprintReference(provider, row.Source, expected)
	assert.Equal(t, want[:], decoded)
	assert.Equal(t, base64.StdEncoding.EncodeToString(decoded), stored.FingerprintBase64)
}

func TestNotificationEntryRetainsExactIdentityAndRenderingFields(t *testing.T) {
	t.Parallel()
	svc, sink, ownerID, _ := setupBgTaskTestWithService(t)
	sink.UpdateSessionID("native-session")
	entries := []agent.MessageContent{
		{Original: []byte(" {\"type\":\"system\",\"text\":\"한😀\"} \n"), IdempotencyKey: "native:0", Supplemental: []byte(" {\"native\":0} "), Metadata: []byte(" {\"duration_ms\":0} "), Completion: agent.MessageCompletionInterrupted},
		{Original: []byte(`{"type":"system","text":"second"}`), IdempotencyKey: "native:1"},
	}
	for attempt, index := range []int{0, 1, 0, 1} {
		broadcast, err := sink.PersistNotification(leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT, entries[index])
		require.NoError(t, err)
		assert.Equal(t, attempt < 2, broadcast)
	}
	rows, err := svc.Queries.ListAllMessagesByAgentID(t.Context(), db.ListAllMessagesByAgentIDParams{AgentID: ownerID})
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, "native-session", rows[0].AgentSessionID)
	stored := readStoredNotificationEntries(t, rows[0])
	require.Len(t, stored, len(entries))
	for index, entry := range stored {
		assertNotificationEntryIdentity(t, leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE, entries[index], rows[0], entry)
	}
	assert.False(t, rows[0].TranscriptOnly)
	assert.Nil(t, rows[0].Completion, "the latest accepted entry supplies no completion")
}

func TestNotificationEntryFailureRollsBackTheAggregateAndSequence(t *testing.T) {
	t.Parallel()
	for _, existing := range []bool{false, true} {
		t.Run(map[bool]string{false: "standalone", true: "append"}[existing], func(t *testing.T) {
			svc, sink, ownerID, _ := setupBgTaskTestWithService(t)
			sink.UpdateSessionID("native-session")
			if existing {
				_, err := sink.PersistNotification(leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT,
					agent.MessageContent{Original: []byte(`{"type":"system","text":"first"}`), IdempotencyKey: "first"})
				require.NoError(t, err)
			}
			before, err := svc.Queries.ListAllMessagesByAgentID(t.Context(), db.ListAllMessagesByAgentIDParams{AgentID: ownerID})
			require.NoError(t, err)
			agentBefore, err := svc.Queries.GetAgentByID(t.Context(), ownerID)
			require.NoError(t, err)
			entriesBefore := notificationEntryCount(t, svc, ownerID)
			statement := `CREATE TRIGGER refuse_notification_entry BEFORE INSERT ON messages
				BEGIN SELECT RAISE(FAIL, 'The store refused the entry'); END`
			if existing {
				statement = `CREATE TRIGGER refuse_notification_entry BEFORE UPDATE OF supplemental_content ON messages
					BEGIN SELECT RAISE(FAIL, 'The store refused the entry'); END`
			}
			_, err = svc.DB.ExecContext(t.Context(), statement)
			require.NoError(t, err)
			broadcast, err := sink.PersistNotification(leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT,
				agent.MessageContent{Original: []byte(`{"type":"system","text":"second"}`), IdempotencyKey: "second"})
			require.ErrorContains(t, err, "The store refused the entry")
			assert.False(t, broadcast)
			after, err := svc.Queries.ListAllMessagesByAgentID(t.Context(), db.ListAllMessagesByAgentIDParams{AgentID: ownerID})
			require.NoError(t, err)
			assert.Equal(t, before, after)
			assert.Equal(t, entriesBefore, notificationEntryCount(t, svc, ownerID))
			agentAfter, err := svc.Queries.GetAgentByID(t.Context(), ownerID)
			require.NoError(t, err)
			assert.Equal(t, agentBefore.MessageSeqHwm, agentAfter.MessageSeqHwm)
			_, err = svc.DB.ExecContext(t.Context(), "DROP TRIGGER refuse_notification_entry")
			require.NoError(t, err)
			_, err = sink.PersistNotification(leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT,
				agent.MessageContent{Original: []byte(`{"type":"system","text":"second"}`), IdempotencyKey: "second"})
			require.NoError(t, err)
			assert.Equal(t, entriesBefore+1, notificationEntryCount(t, svc, ownerID))
		})
	}
}

func TestNotificationEntryConflictingKeyPreservesTheOriginalRecord(t *testing.T) {
	t.Parallel()
	for _, field := range []string{"original", "supplemental", "metadata", "completion", "source", "provider"} {
		t.Run(field, func(t *testing.T) {
			svc, sink, ownerID, _ := setupBgTaskTestWithService(t)
			sink.UpdateSessionID("native-session")
			content := agent.MessageContent{Original: []byte(`{"type":"system","text":"original"}`), IdempotencyKey: "native-key"}
			_, err := sink.PersistNotification(leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT, content)
			require.NoError(t, err)
			before, err := svc.Queries.ListAllMessagesByAgentID(t.Context(), db.ListAllMessagesByAgentIDParams{AgentID: ownerID})
			require.NoError(t, err)
			source := leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT
			switch field {
			case "original":
				content.Original = []byte(`{"type":"system","text":"replacement"}`)
			case "supplemental":
				content.Supplemental = []byte(`{"value":0}`)
			case "metadata":
				content.Metadata = []byte(`{"duration_ms":0}`)
			case "completion":
				content.Completion = agent.MessageCompletionComplete
			case "source":
				source = leapmuxv1.MessageSource_MESSAGE_SOURCE_LEAPMUX
			case "provider":
				sink = newTestRootOutputSink(t, svc.Output, ownerID, leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX)
			}
			broadcast, err := sink.PersistNotification(source, content)
			require.ErrorContains(t, err, "identity conflict")
			assert.False(t, broadcast)
			after, err := svc.Queries.ListAllMessagesByAgentID(t.Context(), db.ListAllMessagesByAgentIDParams{AgentID: ownerID})
			require.NoError(t, err)
			assert.Equal(t, before, after)
			assert.Equal(t, 1, notificationEntryCount(t, svc, ownerID))
		})
	}
}

func TestNotificationEntryConcurrentDuplicatesProduceOneReceiptAndBroadcast(t *testing.T) {
	t.Parallel()
	svc, sink, ownerID, _ := setupBgTaskTestWithService(t)
	sink.UpdateSessionID("native-session")
	writer := &agentMessageCapturingWriter{channelID: "concurrent-notification-entry"}
	registerAgentWatch(svc, writer.channelID, ownerID, writer)
	var group sync.WaitGroup
	for range 16 {
		group.Go(func() {
			_, err := sink.PersistNotification(leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT,
				agent.MessageContent{Original: []byte(`{"type":"system","text":"one native record"}`), IdempotencyKey: "native:0"})
			assert.NoError(t, err)
		})
	}
	group.Wait()
	assert.Equal(t, 1, notificationEntryCount(t, svc, ownerID))
	assert.Len(t, writer.snapshot(), 1)
}

func TestEmbeddedNotificationJournalRetainsOlderAggregateKeys(t *testing.T) {
	t.Parallel()
	svc, sink, ownerID, _ := setupBgTaskTestWithService(t)
	sink.UpdateSessionID("native")
	first := agent.MessageContent{Original: []byte(`{"type":"system","text":"first"}`), IdempotencyKey: "first"}
	_, err := sink.PersistNotification(leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT, first)
	require.NoError(t, err)
	require.NoError(t, sink.PersistMessage(leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT,
		agent.MessageContent{Original: []byte(`{"type":"assistant","text":"between"}`)}, agent.SpanInfo{}))
	_, err = sink.PersistNotification(leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT,
		agent.MessageContent{Original: []byte(`{"type":"system","text":"second"}`), IdempotencyKey: "second"})
	require.NoError(t, err)
	before, err := svc.Queries.ListAllMessagesByAgentID(t.Context(), db.ListAllMessagesByAgentIDParams{AgentID: ownerID})
	require.NoError(t, err)
	broadcast, err := agent.CaptureTranscript(sink, first, agent.SpanInfo{}).PersistNotification(leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT)
	require.NoError(t, err)
	assert.False(t, broadcast)
	after, err := svc.Queries.ListAllMessagesByAgentID(t.Context(), db.ListAllMessagesByAgentIDParams{AgentID: ownerID})
	require.NoError(t, err)
	assert.Equal(t, before, after)
	assert.Equal(t, 2, notificationEntryCount(t, svc, ownerID))
}

func TestEmbeddedNotificationJournalSourceOnlyAppendKeepsSequenceAndProgress(t *testing.T) {
	t.Parallel()
	svc, _, ownerID, _ := setupBgTaskTestWithService(t)
	sink := agent.NewModelProgressResetSink(newTestRootOutputSink(t, svc.Output, ownerID, leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX))
	sink.UpdateSessionID("native")
	content := agent.MessageContent{Original: raw(t, codexStartupStatus("codex_apps", "ready", nil)), IdempotencyKey: "first"}
	_, err := sink.PersistNotification(leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT, content)
	require.NoError(t, err)
	before, err := svc.Queries.GetLatestMessageByAgentID(t.Context(), ownerID)
	require.NoError(t, err)
	sink.ReportProgress(agent.NativeTokenProgress("current-model", 17))
	sink.ReportProgress(agent.OutputDeltaProgress("current-tool", 8))
	content.IdempotencyKey = "second"
	broadcast, err := sink.PersistNotification(leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT, content)
	require.NoError(t, err)
	assert.False(t, broadcast)
	after, err := svc.Queries.GetLatestMessageByAgentID(t.Context(), ownerID)
	require.NoError(t, err)
	assert.Equal(t, before.Seq, after.Seq)
	assert.Equal(t, before.Content, after.Content)
	assert.Equal(t, before.SupplementalRevision, after.SupplementalRevision)
	stored := readStoredNotificationEntries(t, after)
	require.Len(t, stored, 2)
	assert.Equal(t, "second", stored[1].IdempotencyKey)
	info := requireRootOutputSink(t, svc.Output, ownerID).progress.snapshotInfo()
	assert.Equal(t, int64(17), info[contracts.SessionInfoKeyThinkingTokens])
	assert.Equal(t, int64(8), info[contracts.SessionInfoKeyOutputBytes])
	broadcast, err = agent.CaptureTranscript(sink, content, agent.SpanInfo{}).PersistNotification(leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT)
	require.NoError(t, err)
	assert.False(t, broadcast)
	assert.Equal(t, 2, notificationEntryCount(t, svc, ownerID))
}

func TestEmbeddedNotificationJournalPreservesUnrelatedSupplementData(t *testing.T) {
	t.Parallel()
	svc, sink, ownerID, _ := setupBgTaskTestWithService(t)
	entries := []agent.MessageContent{
		{Original: []byte(`{"type":"system","text":"first"}`), IdempotencyKey: "first", Supplemental: []byte(`{"left":1}`), Metadata: []byte(`{"duration_ms":0,"unknown_worker_field":{"value":1}}`)},
		{Original: []byte(`{"type":"system","text":"second"}`), IdempotencyKey: "second", Supplemental: []byte(`{"right":2}`), Metadata: []byte(`{"num_tool_uses":0}`)},
	}
	for _, content := range entries {
		_, err := sink.PersistNotification(leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT, content)
		require.NoError(t, err)
	}
	row, err := svc.Queries.GetLatestMessageByAgentID(t.Context(), ownerID)
	require.NoError(t, err)
	supplement, err := msgcodec.Decompress(row.SupplementalContent, row.SupplementalContentCompression)
	require.NoError(t, err)
	var fields map[string]map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(supplement, &fields))
	assert.JSONEq(t, `1`, string(fields["provider"]["left"]))
	assert.JSONEq(t, `2`, string(fields["provider"]["right"]))
	assert.JSONEq(t, `0`, string(fields["metadata"]["duration_ms"]))
	assert.JSONEq(t, `0`, string(fields["metadata"]["num_tool_uses"]))
	assert.JSONEq(t, `{"value":1}`, string(fields["metadata"]["unknown_worker_field"]))
	stored := readStoredNotificationEntries(t, row)
	require.Len(t, stored, 2)
	for index, entry := range stored {
		assertNotificationEntryIdentity(t, leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE, entries[index], row, entry)
	}
}

func TestEmbeddedNotificationJournalRejectsReservedWorkerMetadata(t *testing.T) {
	t.Parallel()
	for _, notification := range []bool{false, true} {
		t.Run(map[bool]string{false: "ordinary message", true: "notification"}[notification], func(t *testing.T) {
			t.Parallel()
			svc, sink, ownerID, _ := setupBgTaskTestWithService(t)
			content := agent.MessageContent{Original: []byte(`{"type":"system"}`), Metadata: []byte(`{"notification_entries":[]}`)}
			var err error
			if notification {
				_, err = sink.PersistNotification(leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT, content)
			} else {
				err = sink.PersistMessage(leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT, content, agent.SpanInfo{})
			}
			require.ErrorContains(t, err, "notification_entries")
			rows, readErr := svc.Queries.ListAllMessagesByAgentID(t.Context(), db.ListAllMessagesByAgentIDParams{AgentID: ownerID})
			require.NoError(t, readErr)
			assert.Empty(t, rows)
		})
	}
}

func TestEmbeddedNotificationJournalValidAppendAfterAnInvalidOriginal(t *testing.T) {
	t.Parallel()
	for _, original := range []struct {
		label string
		bytes []byte
	}{
		{"empty", nil}, {"invalid JSON", []byte(`{"invalid":`)},
		{"invalid UTF-8", append(append([]byte(`{"text":"`), 0xff), []byte(`"}`)...)},
	} {
		t.Run(original.label, func(t *testing.T) {
			t.Parallel()
			svc, sink, ownerID, _ := setupBgTaskTestWithService(t)
			first := agent.MessageContent{Original: original.bytes, IdempotencyKey: "first"}
			_, err := sink.PersistNotification(leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT, first)
			require.NoError(t, err)
			second := agent.MessageContent{Original: []byte(`{"type":"system","text":"valid"}`), IdempotencyKey: "second"}
			_, err = sink.PersistNotification(leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT, second)
			require.NoError(t, err)
			rows, err := svc.Queries.ListAllMessagesByAgentID(t.Context(), db.ListAllMessagesByAgentIDParams{AgentID: ownerID})
			require.NoError(t, err)
			require.Len(t, rows, 1)
			wrapper := decodeNotifWrapper(t, rows[0].Content, rows[0].ContentCompression)
			require.Len(t, wrapper.Messages, 1)
			assert.JSONEq(t, string(second.Original), string(wrapper.Messages[0]))
			assert.Equal(t, []int64{1}, wrapper.OldSeqs)
			stored := readStoredNotificationEntries(t, rows[0])
			require.Len(t, stored, 2)
			assertNotificationEntryIdentity(t, leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE, first, rows[0], stored[0])
			assertNotificationEntryIdentity(t, leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE, second, rows[0], stored[1])
		})
	}
}

func TestNotificationReplayDoesNotChangeAggregateProvenance(t *testing.T) {
	t.Parallel()
	svc, sink, ownerID, _ := setupBgTaskTestWithService(t)
	sink.UpdateSessionID("native")
	sink.SetTurnState(agent.TurnState{Active: true}, 1)
	content := agent.MessageContent{Original: []byte(`{"type":"system","text":"original"}`), IdempotencyKey: "native-key"}
	first := agent.CaptureTranscript(sink, content, agent.SpanInfo{})
	_, err := first.PersistNotification(leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT)
	require.NoError(t, err)
	before, err := svc.Queries.GetLatestMessageByAgentID(t.Context(), ownerID)
	require.NoError(t, err)
	sameOwner := sink.CaptureMessage(content, agent.SpanInfo{})
	sink.SetTurnState(agent.TurnState{}, 2)
	sink.SetTurnState(agent.TurnState{Active: true}, 3)
	broadcast, err := agent.CaptureTranscript(sink, sameOwner, agent.SpanInfo{}).PersistNotification(leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT)
	require.NoError(t, err)
	assert.False(t, broadcast)
	row, err := svc.Queries.GetLatestMessageByAgentID(t.Context(), ownerID)
	require.NoError(t, err)
	stored := readStoredNotificationEntries(t, row)
	require.Len(t, stored, 1)
	assertNotificationEntryIdentity(t, leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE, content, row, stored[0])
	assert.False(t, row.TranscriptOnly)
	assert.Equal(t, before, row)
}

func TestEmbeddedNotificationJournalUsesNoSecondaryStorageTable(t *testing.T) {
	t.Parallel()
	svc, sink, ownerID, _ := setupBgTaskTestWithService(t)
	_, err := sink.PersistNotification(leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT,
		agent.MessageContent{Original: []byte(`{"type":"system"}`), IdempotencyKey: "native-key"})
	require.NoError(t, err)
	var count int
	require.NoError(t, svc.DB.QueryRowContext(t.Context(),
		`SELECT count(*) FROM sqlite_master WHERE name IN ('notification_entries', 'idx_messages_notification_owner', 'idx_notification_entries_idempotency_key', 'idx_notification_entries_message_id')`).Scan(&count))
	assert.Zero(t, count)
	assert.Equal(t, 1, notificationEntryCount(t, svc, ownerID))
}

func TestNotificationEntryOriginalOuterSinkRetainsItsThreadAfterReplacement(t *testing.T) {
	t.Parallel()
	svc, originalSink, ownerID, _ := setupBgTaskTestWithService(t)
	originalSink.UpdateSessionID("original-session")
	_, err := originalSink.PersistNotification(leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT,
		agent.MessageContent{Original: []byte(`{"type":"system","text":"original first"}`), IdempotencyKey: "original-first"})
	require.NoError(t, err)
	originalNext := agent.CaptureTranscript(originalSink,
		agent.MessageContent{Original: []byte(`{"type":"system","text":"original second"}`), IdempotencyKey: "original-second"}, agent.SpanInfo{})
	replacement := newTestRootOutputSink(t, svc.Output, ownerID, leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE)
	replacement.UpdateSessionID("replacement-session")
	_, err = replacement.PersistNotification(leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT,
		agent.MessageContent{Original: []byte(`{"type":"system","text":"replacement first"}`), IdempotencyKey: "replacement-first"})
	require.NoError(t, err)
	_, err = originalNext.PersistNotification(leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT)
	require.NoError(t, err, "the original outer writer must retain its exact destination after process replacement")
	_, err = replacement.PersistNotification(leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT,
		agent.MessageContent{Original: []byte(`{"type":"system","text":"replacement second"}`), IdempotencyKey: "replacement-second"})
	require.NoError(t, err)
	rows, err := svc.Queries.ListAllMessagesByAgentID(t.Context(), db.ListAllMessagesByAgentIDParams{AgentID: ownerID})
	require.NoError(t, err)
	require.Len(t, rows, 2)
	for _, row := range rows {
		assert.Len(t, decodeNotifWrapper(t, row.Content, row.ContentCompression).Messages, 2)
		assert.Equal(t, row.AgentSessionID == "original-session", row.TranscriptOnly)
	}
}

func TestZCodeBackgroundOutcomesRetainIndependentCompletionsAfterConsolidation(t *testing.T) {
	t.Parallel()
	svc, _, ownerID, _ := setupBgTaskTestWithService(t)
	sink := newTestRootOutputSink(t, svc.Output, ownerID, leapmuxv1.AgentProvider_AGENT_PROVIDER_ZCODE)
	sink.UpdateSessionID("native")
	failed := " {\"method\":\"state.updated\", \"params\":{\"scope\":\"session\",\"reason\":\"prompt_completed\",\"future\":\"retained\"}} "
	completed := "{\"type\":\"turn.completed\", \"payload\":{\"resultType\":\"success\"}}\n"
	background := func(original string, completion leapmuxv1.MessageCompletion) []byte {
		return raw(t, map[string]any{
			contracts.ZCodeSupplementType:    contracts.ZCodeRecordBackgroundTurnEnd,
			contracts.ZCodeSupplementPayload: contracts.ZCodeBackgroundTurnEnd{Original: original, Completion: int(completion)},
		})
	}
	entries := [][]byte{
		background(failed, leapmuxv1.MessageCompletion_MESSAGE_COMPLETION_ERROR),
		raw(t, map[string]any{"type": contracts.ZCodeEventPermissionResolved, "payload": map[string]any{"decision": "deny", "toolName": "Bash"}}),
		background(completed, leapmuxv1.MessageCompletion_MESSAGE_COMPLETION_COMPLETE),
	}
	for _, entry := range entries {
		_, err := sink.PersistNotification(leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT, agent.MessageContent{Original: entry})
		require.NoError(t, err)
	}
	rows, err := svc.Queries.ListAllMessagesByAgentID(t.Context(), db.ListAllMessagesByAgentIDParams{AgentID: ownerID})
	require.NoError(t, err)
	require.Len(t, rows, 1)
	content, err := msgcodec.Decompress(rows[0].Content, rows[0].ContentCompression)
	require.NoError(t, err)
	var wrapper notifThreadWrapper
	require.NoError(t, json.Unmarshal(content, &wrapper))
	require.Len(t, wrapper.Messages, 3)
	for index, expected := range entries {
		assert.JSONEq(t, string(expected), string(wrapper.Messages[index]))
	}
	for _, outcome := range []struct {
		index      int
		original   string
		completion leapmuxv1.MessageCompletion
	}{
		{0, failed, leapmuxv1.MessageCompletion_MESSAGE_COMPLETION_ERROR},
		{2, completed, leapmuxv1.MessageCompletion_MESSAGE_COMPLETION_COMPLETE},
	} {
		var record struct {
			Payload contracts.ZCodeBackgroundTurnEnd `json:"payload"`
		}
		require.NoError(t, json.Unmarshal(wrapper.Messages[outcome.index], &record))
		assert.Equal(t, outcome.original, record.Payload.Original)
		assert.EqualValues(t, outcome.completion, record.Payload.Completion)
	}
	assert.EqualValues(t, leapmuxv1.MessageCompletion_MESSAGE_COMPLETION_UNSPECIFIED, workerdb.StorageEnumValue(rows[0].Completion))
}

func TestNotificationThreadEndsAtAQueuedUserMessage(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	svc, sink := setupRootSink(t, "notif-thread-user-boundary")
	sink.UpdateSessionID("session-1")
	require.NoError(t, svc.Queries.UpdateAgentSessionID(ctx, db.UpdateAgentSessionIDParams{
		ID: "notif-thread-user-boundary", AgentSessionID: "session-1",
	}))

	sink.PersistLeapMuxNotification(map[string]interface{}{
		contracts.NotificationFieldType:  contracts.NotificationTypeAgentError,
		contracts.NotificationFieldError: "first failure",
	})

	store := inputqueue.NewStore(svc.Output.db, nil)
	_, err := store.Enqueue(ctx, inputqueue.NewItem{
		AgentID: "notif-thread-user-boundary",
		ID:      "queued-user-1",
		Text:    "try again",
		Kind:    leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE,
	})
	require.NoError(t, err)
	prepared, _, err := store.PrepareDispatch(ctx, "notif-thread-user-boundary", false)
	require.NoError(t, err)
	require.NotNil(t, prepared)
	userRow, _, err := store.Accept(ctx, *prepared, inputqueue.DispatchResult{StartsTurn: true})
	require.NoError(t, err)

	sink.PersistLeapMuxNotification(map[string]interface{}{
		contracts.NotificationFieldType:  contracts.NotificationTypeAgentError,
		contracts.NotificationFieldError: "second failure",
	})

	rows, err := svc.Queries.ListAllMessagesByAgentID(ctx, db.ListAllMessagesByAgentIDParams{AgentID: "notif-thread-user-boundary"})
	require.NoError(t, err)
	require.Len(t, rows, 3, "a queued user message must end the notification thread before it")
	assert.Less(t, rows[0].Seq, userRow.Seq, "first agent error must keep its sequence below the user row")
	assert.Equal(t, userRow.Seq, rows[1].Seq)
	assert.Greater(t, rows[2].Seq, userRow.Seq)
	assert.Equal(t, leapmuxv1.LandmarkKind_LANDMARK_KIND_AGENT_ERROR, workerdb.StorageEnumValue(rows[0].LandmarkKind))
	assert.Equal(t, leapmuxv1.LandmarkKind_LANDMARK_KIND_AGENT_ERROR, workerdb.StorageEnumValue(rows[2].LandmarkKind))
}

func TestNotificationThreadJoinsWithNoRowBetween(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	svc, sink := setupRootSink(t, "notif-thread-no-row-between")
	sink.UpdateSessionID("session-1")

	sink.PersistLeapMuxNotification(map[string]interface{}{
		contracts.NotificationFieldType:  contracts.NotificationTypeAgentError,
		contracts.NotificationFieldError: "first failure",
	})
	sink.PersistLeapMuxNotification(map[string]interface{}{
		contracts.NotificationFieldType:  contracts.NotificationTypeAgentError,
		contracts.NotificationFieldError: "second failure",
	})

	rows, err := svc.Queries.ListAllMessagesByAgentID(ctx, db.ListAllMessagesByAgentIDParams{AgentID: "notif-thread-no-row-between"})
	require.NoError(t, err)
	require.Len(t, rows, 1, "adjacent agent errors with no row between them form one row")
	assert.Equal(t, leapmuxv1.LandmarkKind_LANDMARK_KIND_AGENT_ERROR, workerdb.StorageEnumValue(rows[0].LandmarkKind))
}

func TestNotificationThreadColdCacheEndsAtQueuedUserMessageBeforeLateTranscriptOnlyRow(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	svc, sink := setupRootSink(t, "notif-thread-cold-cache-boundary")
	sink.UpdateSessionID("session-1")
	require.NoError(t, svc.Queries.UpdateAgentSessionID(ctx, db.UpdateAgentSessionIDParams{
		ID: "notif-thread-cold-cache-boundary", AgentSessionID: "session-1",
	}))

	sink.PersistLeapMuxNotification(map[string]interface{}{
		contracts.NotificationFieldType:  contracts.NotificationTypeAgentError,
		contracts.NotificationFieldError: "first failure",
	})

	store := inputqueue.NewStore(svc.Output.db, nil)
	_, err := store.Enqueue(ctx, inputqueue.NewItem{
		AgentID: "notif-thread-cold-cache-boundary",
		ID:      "queued-user-1",
		Text:    "try again",
		Kind:    leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE,
	})
	require.NoError(t, err)
	prepared, _, err := store.PrepareDispatch(ctx, "notif-thread-cold-cache-boundary", false)
	require.NoError(t, err)
	require.NotNil(t, prepared)
	userRow, _, err := store.Accept(ctx, *prepared, inputqueue.DispatchResult{StartsTurn: true})
	require.NoError(t, err)

	// A late transcript-only row from a retired session arrives after the queued user message.
	_, err = svc.Queries.CreateMessage(ctx, db.CreateMessageParams{
		ID:                             "late-retired-row",
		AgentID:                        "notif-thread-cold-cache-boundary",
		AgentSessionID:                 "retired-session",
		Source:                         leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT,
		Content:                        []byte(`{"type":"assistant","text":"late"}`),
		ContentCompression:             leapmuxv1.ContentCompression_CONTENT_COMPRESSION_NONE,
		SupplementalContentCompression: leapmuxv1.ContentCompression_CONTENT_COMPRESSION_NONE,
		TranscriptOnly:                 true,
		CreatedAt:                      sqltime.NewSQLiteTime(time.Now()),
	})
	require.NoError(t, err)

	// Simulate a cold cache (Worker restart): fresh root sink with no cached lastNotifThread.
	svc.Output.lastNotifThread.Delete("notif-thread-cold-cache-boundary")
	freshSink := newTestRootOutputSink(t, svc.Output, "notif-thread-cold-cache-boundary", leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE)
	freshSink.UpdateSessionID("session-1")

	freshSink.PersistLeapMuxNotification(map[string]interface{}{
		contracts.NotificationFieldType:  contracts.NotificationTypeAgentError,
		contracts.NotificationFieldError: "second failure",
	})

	rows, err := svc.Queries.ListAllMessagesByAgentID(ctx, db.ListAllMessagesByAgentIDParams{AgentID: "notif-thread-cold-cache-boundary"})
	require.NoError(t, err)
	require.Len(t, rows, 4, "cold-cache notification must not merge across a queued user message behind a late transcript-only row")
	assert.Less(t, rows[0].Seq, userRow.Seq, "first notification must keep its sequence below the user row")
	assert.Equal(t, userRow.Seq, rows[1].Seq)
	assert.True(t, rows[2].TranscriptOnly)
	assert.Greater(t, rows[3].Seq, userRow.Seq)
}

func TestNotificationLiveProofMatchesStoredDiscoverySource(t *testing.T) {
	t.Parallel()
	svc, dispatcher, _ := setupTestService(t)
	const agentID = "notice-source"
	provider := leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE
	require.NoError(t, svc.Queries.CreateAgent(t.Context(), db.CreateAgentParams{ID: agentID, WorkingDir: t.TempDir(), AgentProvider: provider}))
	sink := newTestRootOutputSink(t, svc.Output, agentID, provider)
	sink.UpdateSessionID("native-session")
	writer := &testResponseWriter{channelID: "discovery-proof"}
	registerAgentWatch(svc, writer.channelID, agentID, writer)
	broadcast, err := sink.PersistNotification(leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT, agent.MessageContent{
		Original:     []byte(`{"type":"system","text":"notice"}`),
		Supplemental: []byte(`{"preview":"visible"}`), IdempotencyKey: "native-id",
	})
	require.NoError(t, err)
	require.True(t, broadcast)
	rows, err := svc.Queries.ListAllMessagesByAgentID(t.Context(), db.ListAllMessagesByAgentIDParams{AgentID: agentID})
	require.NoError(t, err)
	require.Len(t, rows, 1)
	row := rows[0]
	var page leapmuxv1.ListAgentMessagesResponse
	callArtifactRPC(t, dispatcher, artifactTestCaller(t, svc), leapmuxv1connect.WorkerAgentServiceListAgentMessagesProcedure,
		&leapmuxv1.ListAgentMessagesRequest{AgentId: agentID}, &page)
	require.Len(t, page.GetMessages(), 1)
	history := page.GetMessages()[0]
	require.Len(t, history.GetArtifactDiscoveryFingerprint(), sha256.Size)
	var live *leapmuxv1.AgentChatMessage
	for _, event := range decodeAgentEvents(writer) {
		if message := event.GetAgentMessage(); message.GetId() == row.ID {
			live = message
		}
	}
	require.NotNil(t, live)
	stored, err := msgcodec.Decompress(row.SupplementalContent, row.SupplementalContentCompression)
	require.NoError(t, err)
	projected, err := msgcodec.Decompress(live.GetSupplementalContent(), live.GetSupplementalContentCompression())
	require.NoError(t, err)
	assert.NotEqual(t, stored, projected)
	storageProof := storedArtifactFingerprint(row)
	assert.Equal(t, storageProof, history.GetArtifactDiscoveryFingerprint())
	assert.Equal(t, storageProof, live.GetArtifactDiscoveryFingerprint())
	projectedProof := artifactMessageFingerprint(row.Content, live.GetSupplementalContent(), row.Source,
		workerdb.StorageEnumValue(row.AssembledKind), workerdb.StorageEnumValue(row.Completion),
		row.ContentCompression, live.GetSupplementalContentCompression())
	assert.NotEqual(t, storageProof, projectedProof)

	agentRow, err := svc.Queries.GetAgentByID(t.Context(), agentID)
	require.NoError(t, err)
	replay := newTestWriter()
	svc.replayAgentCatchUp(newReplaySink(replay, 1, nil, nil), &leapmuxv1.WatchAgentEntry{AgentId: agentID}, agentRow)
	var replayed *leapmuxv1.AgentChatMessage
	for _, event := range decodeAgentEvents(replay) {
		if message := event.GetAgentMessage(); message.GetId() == row.ID {
			replayed = message
		}
	}
	require.NotNil(t, replayed)
	assert.Equal(t, storageProof, replayed.GetArtifactDiscoveryFingerprint())
	assert.Equal(t, live.GetSupplementalContent(), replayed.GetSupplementalContent())

	seedArtifactAgent(t, svc, "notice-clone")
	tx, err := svc.DB.BeginTx(t.Context(), nil)
	require.NoError(t, err)
	defer func() { _ = tx.Rollback() }()
	require.NoError(t, cloneAgentTranscript(t.Context(), svc.Queries.WithTx(tx), agentID, "notice-clone"))
	require.NoError(t, tx.Commit())
	page.Reset()
	callArtifactRPC(t, dispatcher, artifactTestCaller(t, svc), leapmuxv1connect.WorkerAgentServiceListAgentMessagesProcedure,
		&leapmuxv1.ListAgentMessagesRequest{AgentId: "notice-clone"}, &page)
	require.Len(t, page.GetMessages(), 1)
	assert.NotEqual(t, row.ID, page.GetMessages()[0].GetId())
	assert.Equal(t, storageProof, page.GetMessages()[0].GetArtifactDiscoveryFingerprint())
	assert.Equal(t, live.GetSupplementalContent(), page.GetMessages()[0].GetSupplementalContent())
}

type replaceOnMarshal func()

func (f replaceOnMarshal) MarshalJSON() ([]byte, error) { f(); return []byte(`"late"`), nil }

func TestNotificationRestartOrigin(t *testing.T) {
	t.Parallel()
	svc, sink, id, _ := setupBgTaskTestWithService(t)
	sink.UpdateSessionID("old")
	row := requireAgentRow(t, svc, id)
	var rejected agent.ProviderServices
	root := requireRootOutputSink(t, svc.Output, id)
	decision := agent.NewResumeOutput("old", "old", nil, nil)
	_, err := svc.Agents.StartAgentWith(t.Context(), agent.Options{AgentID: id, WorkingDir: row.WorkingDir, ResumeOutput: decision},
		agent.NewProviderServices(root), func(_ context.Context, _ agent.Options, destination agent.ProviderServices) (agent.Agent, error) {
			rejected = destination
			decision.Reject(assert.AnError)
			return nil, assert.AnError
		})
	require.ErrorIs(t, err, assert.AnError)
	rejectedNotice := map[string]any{"type": "system", "text": "candidate"}
	rejected.PersistLeapMuxNotification(rejectedNotice)
	require.Empty(t, readAllNotifications(t, svc.Queries, id))

	marshaling, resume := make(chan struct{}), make(chan struct{})
	release := sync.OnceFunc(func() { close(resume) })
	defer release()
	done := make(chan struct{})
	go func() {
		defer close(done)
		sink.PersistLeapMuxNotification(map[string]any{"type": "system", "text": replaceOnMarshal(func() {
			close(marshaling)
			<-resume
		})})
	}()
	testutil.Receive(t, marshaling, "admitted notice serialization")
	replacement := newTestRootOutputSink(t, svc.Output, id, row.AgentProvider)
	replacement.UpdateSessionID("new")
	watch := &testResponseWriter{channelID: "resume-notification"}
	registerAgentWatch(svc, watch.channelID, id, watch)
	current := svc.Output.AgentActivitySnapshot(id, id)
	rejected.PersistLeapMuxNotification(rejectedNotice)
	release()
	testutil.Receive(t, done, "historical notice")
	rows, err := svc.Queries.ListAllMessagesByAgentID(t.Context(), db.ListAllMessagesByAgentIDParams{AgentID: id})
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.True(t, rows[0].TranscriptOnly)
	assert.Equal(t, "old", rows[0].AgentSessionID)
	assert.Equal(t, current, svc.Output.AgentActivitySnapshot(id, id))
	for _, stream := range watch.streamsSnapshot() {
		if row := decodeWatchAgentEvent(t, stream).GetAgentMessage(); row != nil {
			assert.True(t, row.GetTranscriptOnly())
		}
	}
	todos, err := svc.Output.LoadTodos(t.Context(), id)
	require.NoError(t, err)
	assert.Empty(t, todos)

	svc.Output.CleanupAgent(id)
	rejected.PersistLeapMuxNotification(rejectedNotice)
	svc.Output.PersistLeapMuxNotification(id, row.AgentProvider, map[string]any{"type": "system", "text": "worker"})
	rows, err = svc.Queries.ListAllMessagesByAgentID(t.Context(), db.ListAllMessagesByAgentIDParams{AgentID: id})
	require.NoError(t, err)
	require.Len(t, rows, 2)
	assert.False(t, rows[1].TranscriptOnly)
}
