package agenttest

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"strconv"
	"sync"
	"testing"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/bgtask"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSink_LatestTurnStateUsesThePublicationSequence(t *testing.T) {
	t.Parallel()
	sink := &Sink{}
	state, published := sink.LatestTurnState()
	assert.False(t, published)
	assert.Equal(t, agent.TurnState{}, state)

	steerable := agent.TurnState{Active: true, Steerable: true}
	sink.SetTurnState(steerable, 1)
	sink.SetTurnState(agent.TurnState{}, 3)
	sink.SetTurnState(agent.TurnState{Active: true}, 2)
	sink.SetTurnState(steerable, 3)
	state, published = sink.LatestTurnState()
	require.True(t, published)
	assert.Equal(t, agent.TurnState{}, state, "late or duplicate publishes cannot supersede the accepted turn end")
	assert.Equal(t, []bool{true, false, true, true}, sink.TurnActives(), "the publication history records arrivals in order")

	sink.SetTurnState(steerable, 4)
	state, published = sink.LatestTurnState()
	require.True(t, published)
	assert.Equal(t, steerable, state)
}

func TestSink_MessageKeyReadsKeepExactSessionsAndCommittedPositions(t *testing.T) {
	t.Parallel()
	sink := &Sink{}
	unknown := sink.CaptureMessage(agent.MessageContent{Original: []byte(`{"record":"unknown"}`), IdempotencyKey: "reused", Supplemental: []byte(`{"value":0}`)}, agent.SpanInfo{})
	sink.UpdateSessionID("current")
	require.NoError(t, sink.PersistMessage(leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT, unknown, agent.SpanInfo{}))
	require.NoError(t, sink.PersistMessage(leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT,
		agent.MessageContent{Original: []byte(`{"record":"current"}`), IdempotencyKey: "reused"}, agent.SpanInfo{}))
	row, err := sink.ReadMessageByIdempotencyKey("", "reused")
	require.NoError(t, err)
	require.NotNil(t, row)
	assert.Equal(t, int64(1), row.Seq)
	assert.Empty(t, row.Content.AgentSessionID)
	assert.Equal(t, "reused", row.Content.IdempotencyKey)
	assert.JSONEq(t, `{"record":"unknown"}`, string(row.Content.Original))
	row.Content.Original[0], row.Content.Supplemental[0] = 'x', 'x'
	again, err := sink.ReadMessageByIdempotencyKey("", "reused")
	require.NoError(t, err)
	assert.JSONEq(t, `{"record":"unknown"}`, string(again.Content.Original))
	assert.JSONEq(t, `{"value":0}`, string(again.Content.Supplemental))
	current, err := sink.ReadMessageByIdempotencyKey("current", "reused")
	require.NoError(t, err)
	require.NotNil(t, current)
	assert.Equal(t, int64(2), current.Seq)
	assert.JSONEq(t, `{"record":"current"}`, string(current.Content.Original))
	for _, query := range []struct{ session, key string }{{"current", ""}, {"current", "missing"}, {"missing", "reused"}} {
		missing, err := sink.ReadMessageByIdempotencyKey(query.session, query.key)
		require.NoError(t, err)
		assert.Nil(t, missing)
	}
	sink.PersistErr = errors.New("the store refused the row")
	content := agent.MessageContent{Original: []byte(`{"record":"retried"}`), IdempotencyKey: "retried"}
	require.Error(t, sink.PersistMessage(leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT, content, agent.SpanInfo{}))
	missing, err := sink.ReadMessageByIdempotencyKey("current", "retried")
	require.NoError(t, err)
	assert.Nil(t, missing)
	sink.PersistErr = nil
	require.NoError(t, sink.PersistMessage(leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT, content, agent.SpanInfo{}))
	stored, err := sink.ReadMessageByIdempotencyKey("current", "retried")
	require.NoError(t, err)
	require.NotNil(t, stored)
	assert.Equal(t, int64(4), stored.Seq, "failed attempts do not claim the key or shift its committed position")
	noOp, err := Nop().ReadMessageByIdempotencyKey("current", "reused")
	require.NoError(t, err)
	assert.Nil(t, noOp)
}

func TestSink_MessageKeyReadsRefuseACorruptIndex(t *testing.T) {
	t.Parallel()
	sink := &Sink{messageKeys: map[nativeMessageIdentity]int{{sessionID: "native", key: "record"}: 99}}
	row, err := sink.ReadMessageByIdempotencyKey("native", "record")
	require.ErrorContains(t, err, "index is invalid")
	assert.Nil(t, row)
}

func TestSink_CapturedMessagesRetainTheirHistoricalPublication(t *testing.T) {
	t.Parallel()
	for _, kind := range []string{"message", "turn end"} {
		t.Run(kind, func(t *testing.T) {
			t.Parallel()
			sink := &Sink{}
			sink.UpdateSessionID("original")
			captured := agent.CaptureTranscript(sink, agent.MessageContent{Original: []byte(`{"native":"original"}`), Completion: agent.MessageCompletionComplete}, agent.SpanInfo{})
			sink.UpdateSessionID("replacement")
			if kind == "message" {
				require.NoError(t, captured.PersistMessage(leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT))
			} else {
				require.NoError(t, captured.PersistTurnEnd())
			}
			rows := sink.Messages()
			require.Len(t, rows, 1)
			assert.Equal(t, "original", rows[0].AgentSessionID)
			assert.True(t, rows[0].TranscriptOnly)
			assert.Equal(t, kind == "turn end", rows[0].TurnEnd)
		})
	}
}

func TestSink_FailedAttemptsRemainObservableButCannotBeReadOrEnrichedAsStoredRows(t *testing.T) {
	t.Parallel()
	sink := &Sink{PersistErr: assert.AnError}
	sink.UpdateSessionID("session")
	raw := []byte(`{"native":"failed"}`)
	require.ErrorIs(t, sink.PersistMessage(leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT, agent.MessageContent{Original: raw}, agent.SpanInfo{SpanID: "tool"}), assert.AnError)
	sink.PersistErr = nil
	for _, read := range []func() (*agent.StoredMessage, error){
		func() (*agent.StoredMessage, error) { return sink.ReadToolRequest("tool") },
		func() (*agent.StoredMessage, error) { return sink.ReadToolResult("tool") },
		func() (*agent.StoredMessage, error) { return sink.ReadToolResultForSession("tool", "session") },
		func() (*agent.StoredMessage, error) { return sink.ReadToolResultBySeq(1) },
	} {
		row, err := read()
		require.NoError(t, err)
		assert.Nil(t, row)
	}
	changed, err := sink.EnrichMessage(agent.MessageEnrichment{Seq: 1, SpanID: "tool", OriginalContent: raw, SupplementalContent: []byte(`{"result":"wrong"}`)})
	require.NoError(t, err)
	assert.False(t, changed)
	rows := sink.Messages()
	require.Len(t, rows, 1, "failed attempts stay available for test diagnostics")
	assert.Empty(t, rows[0].SupplementalContent)
}

func TestSink_StoredReadersAndEnrichmentSkipFailedAttemptsOnBothSides(t *testing.T) {
	t.Parallel()
	sink := &Sink{}
	sink.UpdateSessionID("session")
	write := func(raw string, failure error) {
		t.Helper()
		sink.PersistErr = failure
		err := sink.PersistMessage(leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT, agent.MessageContent{Original: []byte(raw)}, agent.SpanInfo{SpanID: "tool"})
		if failure != nil {
			require.ErrorIs(t, err, failure)
		} else {
			require.NoError(t, err)
		}
	}
	write(`{"native":"failed opener"}`, assert.AnError)
	write(`{"native":"committed opener"}`, nil)
	write(`{"native":"committed result"}`, nil)
	write(`{"native":"failed later result"}`, assert.AnError)
	sink.PersistErr = nil
	request, err := sink.ReadToolRequest("tool")
	require.NoError(t, err)
	require.NotNil(t, request)
	assert.Equal(t, int64(2), request.Seq)
	for _, read := range []func() (*agent.StoredMessage, error){
		func() (*agent.StoredMessage, error) { return sink.ReadToolResult("tool") },
		func() (*agent.StoredMessage, error) { return sink.ReadToolResultForSession("tool", "session") },
	} {
		row, err := read()
		require.NoError(t, err)
		require.NotNil(t, row)
		assert.Equal(t, int64(3), row.Seq)
		assert.JSONEq(t, `{"native":"committed result"}`, string(row.Content.Original))
	}
	failed, err := sink.ReadToolResultBySeq(4)
	require.NoError(t, err)
	assert.Nil(t, failed)
	changed, err := sink.EnrichMessage(agent.MessageEnrichment{SpanID: "tool", OriginalContent: []byte(`{"native":"committed result"}`), SupplementalContent: []byte(`{"result":"accepted"}`)})
	require.NoError(t, err)
	assert.True(t, changed)
	rows := sink.Messages()
	require.Len(t, rows, 4)
	assert.JSONEq(t, `{"result":"accepted"}`, string(rows[2].SupplementalContent))
	assert.Empty(t, rows[3].SupplementalContent)
}

func TestSink_InitialPromptUsesCommittedChildEmptiness(t *testing.T) {
	t.Parallel()
	for _, scenario := range []string{"failed message", "native notification", "reduced native notification", "worker notification", "failed worker notification"} {
		t.Run(scenario, func(t *testing.T) {
			t.Parallel()
			root := &Sink{}
			child := root.Child("child")
			switch scenario {
			case "failed message":
				child.PersistErr = assert.AnError
				require.ErrorIs(t, child.PersistMessage(leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT, agent.MessageContent{Original: []byte(`{"native":"failed"}`)}, agent.SpanInfo{}), assert.AnError)
			case "native notification", "reduced native notification":
				child.SuppressNotificationBroadcast = scenario == "reduced native notification"
				_, err := child.PersistNotification(leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT, agent.MessageContent{Original: []byte(`{"native":"notice"}`)})
				require.NoError(t, err)
			case "worker notification", "failed worker notification":
				if scenario == "failed worker notification" {
					child.PersistErr = assert.AnError
				}
				_, err := child.PersistWorkerNotification(agent.MessageContent{Original: []byte(`{"type":"agent_status","text":"notice"}`)})
				if scenario == "failed worker notification" {
					require.ErrorIs(t, err, assert.AnError)
				} else {
					require.NoError(t, err)
				}
			}
			child.PersistErr = nil
			require.NoError(t, root.PersistChildPrompt("child", "The opening assignment."))
			require.NoError(t, root.PersistChildPrompt("child", "A repeated different assignment."))
			var prompts []Message
			for _, row := range child.Messages() {
				if row.Source == leapmuxv1.MessageSource_MESSAGE_SOURCE_USER {
					prompts = append(prompts, row)
				}
			}
			if scenario == "failed message" || scenario == "failed worker notification" {
				require.Len(t, prompts, 1)
				assert.JSONEq(t, `{"content":"The opening assignment."}`, string(prompts[0].Content))
			} else {
				assert.Empty(t, prompts)
			}
		})
	}
}

func TestSink_SteerEchoReportsRecordEachCallInOrder(t *testing.T) {
	t.Parallel()
	sink := &Sink{}
	sink.ReportSteersEchoed(2)
	sink.ReportSteersDropped(1)
	sink.ReportSteersEchoed(3)
	assert.Equal(t, []SteerEchoReport{{Outcome: agent.SteerOutcomeEchoed, Count: 2}, {Outcome: agent.SteerOutcomeDropped, Count: 1}, {Outcome: agent.SteerOutcomeEchoed, Count: 3}}, sink.SteerEchoReports())
	assert.Equal(t, []string{"steer-echoed:2", "steer-dropped:1", "steer-echoed:3"}, sink.TurnLifecycle())
	copy := sink.SteerEchoReports()
	copy[0].Count = 100
	assert.Equal(t, 2, sink.SteerEchoReports()[0].Count)
}

func TestModelProgressResetSinkForwardsSteerReports(t *testing.T) {
	t.Parallel()
	sink := &Sink{}
	wrapped := agent.NewModelProgressResetSink(agent.NewProviderServices(sink))
	wrapped.ReportSteersEchoed(1)
	wrapped.ReportSteersDropped(2)
	wrapped.ReportSteersUncertain(3)
	assert.Equal(t, []SteerEchoReport{{Outcome: agent.SteerOutcomeEchoed, Count: 1}, {Outcome: agent.SteerOutcomeDropped, Count: 2}, {Outcome: agent.SteerOutcomeUncertain, Count: 3}}, sink.SteerEchoReports())
}

func TestCapturedTestSinkRejectsForeignOwnershipBeforeNativeKeyClaims(t *testing.T) {
	t.Parallel()
	for _, operation := range []string{"message", "divider"} {
		t.Run(operation, func(t *testing.T) {
			t.Parallel()
			original, destination := &Sink{}, &Sink{}
			original.UpdateSessionID("same-native-session")
			destination.UpdateSessionID("same-native-session")
			content := agent.MessageContent{Original: []byte(`{"native":"retained"}`), IdempotencyKey: "retained-key", Completion: agent.MessageCompletionComplete}
			foreign := original.CaptureMessage(content, agent.SpanInfo{})
			if operation == "message" {
				require.ErrorContains(t, destination.PersistMessage(leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT, foreign, agent.SpanInfo{}), "owner")
				require.NoError(t, destination.PersistMessage(leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT, destination.CaptureMessage(content, agent.SpanInfo{}), agent.SpanInfo{}))
			} else {
				require.ErrorContains(t, destination.PersistTurnEnd(foreign, agent.SpanInfo{}), "owner")
				require.NoError(t, destination.PersistTurnEnd(destination.CaptureMessage(content, agent.SpanInfo{}), agent.SpanInfo{}))
			}
			require.Len(t, destination.Messages(), 1, "a rejected foreign owner must not consume the destination's native key")
			assert.Equal(t, content.Original, destination.Messages()[0].Content)
		})
	}
}

func TestCapturedTestSinkRejectsAnExplicitUnknownCompletionBeforeAdmission(t *testing.T) {
	t.Parallel()
	for _, operation := range []string{"message", "divider", "notification"} {
		t.Run(operation, func(t *testing.T) {
			t.Parallel()
			sink := &Sink{}
			sink.UpdateSessionID("native-session")
			sink.ReportProgress(agent.NativeTokenProgress("current-model", 17))
			beforeProgress := sink.ProgressUpdates()
			original, err := agent.MarshalAssembledMessage(agent.AssembledMessageKindText, "exact native input", agent.MessageCompletionComplete)
			require.NoError(t, err)
			receipt := agent.NewTranscriptWriteReceipt()
			content := agent.MessageContent{Original: original, IdempotencyKey: "same-native-key", Completion: "unknown-explicit-completion", WriteReceipt: receipt}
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
			assert.Empty(t, sink.Messages())
			assert.Empty(t, sink.PersistedNotifications())
			assert.Empty(t, sink.TurnLifecycle())
			assert.Equal(t, beforeProgress, sink.ProgressUpdates())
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
				if operation == "notification" {
					assert.Len(t, sink.PersistedNotifications(), 1)
				} else {
					assert.Len(t, sink.Messages(), 1)
				}
			}
		})
	}
}

func TestCapturedTestSinkNotificationJournalRetainsExactIdentityAndMetadata(t *testing.T) {
	t.Parallel()
	sink := &Sink{}
	sink.UpdateSessionID("journal-session")
	content := agent.MessageContent{Original: []byte(" {\"type\":\"notice\",\"number\":1.0} "), Supplemental: []byte(" {\"native\":0} "), Metadata: []byte(" {\"duration_ms\":0} "), IdempotencyKey: "journal-key", Completion: agent.MessageCompletionComplete}
	first := agent.CaptureTranscript(sink, content, agent.SpanInfo{})
	broadcast, err := first.PersistNotification(leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT)
	require.NoError(t, err)
	require.True(t, broadcast)
	replay := agent.CaptureTranscript(sink, content, agent.SpanInfo{})
	broadcast, err = replay.PersistNotification(leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT)
	require.NoError(t, err)
	assert.False(t, broadcast)
	rows := sink.PersistedNotifications()
	require.Len(t, rows, 1)
	stored, err := json.Marshal(map[string]json.RawMessage{"provider": rows[0].SupplementalContent, "metadata": rows[0].Metadata})
	require.NoError(t, err)
	entries, err := agent.DecodeNotificationJournal(stored)
	require.NoError(t, err)
	require.Len(t, entries, 1)
	assert.Equal(t, content.Original, rows[0].Content)
	assert.JSONEq(t, string(content.Supplemental), string(rows[0].SupplementalContent))
	assert.Equal(t, "journal-session", rows[0].AgentSessionID)
	assert.Equal(t, "1f63967f5bd9b5a85cfa96701ec0dfb6bbca173cc39b9740ef60194f21deeee2", hex.EncodeToString(entries[0].Fingerprint[:]))
	assert.Equal(t, "journal-key", entries[0].IdempotencyKey)
	assert.Equal(t, agent.MessageCompletionComplete, rows[0].Completion)
	assert.False(t, rows[0].TranscriptOnly)
	var metadata map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(rows[0].Metadata, &metadata))
	assert.Equal(t, "0", string(metadata["duration_ms"]))
	changed := content.Clone()
	changed.Metadata = []byte(`{"duration_ms":1}`)
	_, err = sink.PersistNotification(leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT, sink.CaptureMessage(changed, agent.SpanInfo{}))
	require.ErrorContains(t, err, "identity conflict")
	assert.Len(t, sink.PersistedNotifications(), 1)
}

func TestCapturedTestSinkNotificationKeepsAggregateProvenanceOnReplay(t *testing.T) {
	t.Parallel()
	sink := &Sink{}
	sink.UpdateSessionID("native")
	sink.SetTurnState(agent.TurnState{Active: true}, 1)
	content := agent.MessageContent{Original: []byte(`{"type":"system","text":"retained"}`), IdempotencyKey: "first", Completion: agent.MessageCompletionInterrupted}
	first := sink.CaptureMessage(content, agent.SpanInfo{})
	_, err := sink.PersistNotification(leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT, first)
	require.NoError(t, err)
	before := sink.PersistedNotifications()
	require.Len(t, before, 1)
	assert.False(t, before[0].TranscriptOnly)
	sink.SetTurnState(agent.TurnState{}, 2)
	sink.SetTurnState(agent.TurnState{Active: true}, 3)
	duplicate := agent.CaptureTranscript(sink, first, agent.SpanInfo{})
	broadcast, err := duplicate.PersistNotification(leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT)
	require.NoError(t, err)
	assert.False(t, broadcast)
	assert.Equal(t, before, sink.PersistedNotifications())
	first.IdempotencyKey = "historical-second"
	_, err = agent.CaptureTranscript(sink, first, agent.SpanInfo{}).PersistNotification(leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT)
	require.NoError(t, err)
	rows := sink.PersistedNotifications()
	require.Len(t, rows, 2)
	assert.True(t, rows[1].TranscriptOnly)
	assert.Equal(t, content.Completion, rows[1].Completion)
	assert.Equal(t, content.Original, rows[1].Content)
	assert.Equal(t, "native", rows[1].AgentSessionID)
}

func TestSinkSpanOnlyCreationStaysUnlinked(t *testing.T) {
	t.Parallel()
	parent := &Sink{}
	childID, err := parent.EnsureChildAgent(agent.ChildAgentSpec{
		RegistryRole: bgtask.RoleChildTask,
		SpawnSpanID:  "native-span-only"})
	require.NoError(t, err)
	require.NotEmpty(t, childID)
	child := parent.Child(childID)
	assert.Empty(t, child.nativeChildKey)
	span, err := parent.ChildSpawnSpan(childID)
	require.NoError(t, err)
	assert.Equal(t, "native-span-only", span)
	assert.Empty(t, parent.BackgroundTasks())
}

func TestSinkSpanOnlyChildrenKeepSeparateSpans(t *testing.T) {
	t.Parallel()
	parent := &Sink{}
	first, err := parent.EnsureChildAgent(agent.ChildAgentSpec{
		RegistryRole: bgtask.RoleChildTask,
		SpawnSpanID:  "first-native-span"})
	require.NoError(t, err)
	second, err := parent.EnsureChildAgent(agent.ChildAgentSpec{
		RegistryRole: bgtask.RoleChildTask,
		SpawnSpanID:  "second-native-span"})
	require.NoError(t, err)
	assert.NotEqual(t, first, second)
	replayed, err := parent.EnsureChildAgent(agent.ChildAgentSpec{
		RegistryRole: bgtask.RoleChildTask,
		SpawnSpanID:  "first-native-span"})
	require.NoError(t, err)
	assert.Equal(t, first, replayed)
	assert.ElementsMatch(t, []string{first, second}, parent.ChildAgentIDs())
	assert.Empty(t, parent.BackgroundTasks())
}

func TestSinkAdoptsTheRealKeyAfterSpanOnlyCreation(t *testing.T) {
	t.Parallel()
	parent := &Sink{}
	spec := agent.ChildAgentSpec{
		RegistryRole: bgtask.RoleChildTask,
		SpawnSpanID:  "native-adoption-span"}
	childID, err := parent.EnsureChildAgent(spec)
	require.NoError(t, err)
	require.NoError(t, parent.PersistChildPrompt(childID, "Inspect the native task."))
	child := parent.Child(childID)
	before := child.Messages()
	spec.ProviderChildKey = "ses-real-native-child"
	adopted, err := parent.EnsureChildAgent(spec)
	require.NoError(t, err)
	assert.Equal(t, childID, adopted)
	assert.Equal(t, spec.ProviderChildKey, child.nativeChildKey)
	assert.Equal(t, before, child.Messages())
	span, err := parent.ChildSpawnSpan(childID)
	require.NoError(t, err)
	assert.Equal(t, spec.SpawnSpanID, span)
	rows := parent.BackgroundTasks()
	require.Len(t, rows, 1)
	assert.Equal(t, spec.ProviderChildKey, rows[0].RowKey)
	assert.Equal(t, childID, rows[0].ChildAgentID)
	sibling := spec
	sibling.ProviderChildKey = "ses-different-native-child"
	siblingID, err := parent.EnsureChildAgent(sibling)
	require.NoError(t, err)
	assert.NotEqual(t, childID, siblingID)
	assert.Equal(t, spec.ProviderChildKey, child.nativeChildKey)
	assert.Equal(t, before, child.Messages())
	_, err = parent.EnsureChildAgent(agent.ChildAgentSpec{RegistryRole: bgtask.RoleChildTask, SpawnSpanID: spec.SpawnSpanID})
	assert.ErrorIs(t, err, agent.ErrChildIdentityRefused, "the shared origin cannot select one sibling")
}

func TestSinkChildCreationKeepsItsInitialNativeSession(t *testing.T) {
	t.Parallel()
	for _, scenario := range []struct {
		name      string
		initial   string
		requested string
		refuses   bool
	}{
		{name: "exact session", initial: "native-a", requested: "native-a"},
		{name: "empty request", initial: "native-a"},
		{name: "different session", initial: "native-a", requested: "native-b", refuses: true},
		{name: "empty existing session", requested: "native-b", refuses: true},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			t.Parallel()
			parent := &Sink{}
			spec := agent.ChildAgentSpec{
				RegistryRole: bgtask.RoleChildTask,
				SpawnSpanID:  "child-spawn", ProviderChildKey: "native-child", AgentSessionID: scenario.initial}
			childID, err := parent.EnsureChildAgent(spec)
			require.NoError(t, err)
			require.NoError(t, parent.PersistChildPrompt(childID, "Native child prompt."))
			child := parent.Child(childID)
			messages := child.Messages()
			require.Len(t, messages, 1)
			assert.Equal(t, scenario.initial, messages[0].AgentSessionID)
			spec.AgentSessionID = scenario.requested
			got, err := parent.EnsureChildAgent(spec)
			if scenario.refuses {
				assert.Error(t, err)
				assert.ErrorIs(t, err, agent.ErrChildIdentityRefused)
				assert.Empty(t, got)
			} else {
				require.NoError(t, err)
				assert.Equal(t, childID, got)
			}
			assert.Equal(t, scenario.initial, child.LastSessionID())
			assert.Equal(t, messages, child.Messages())
		})
	}
}

func TestSinkStoredToolRowsKeepTheirNativeSessionAndOwner(t *testing.T) {
	t.Parallel()
	sink := &Sink{}
	sink.UpdateSessionID("first-session")
	require.NoError(t, sink.PersistMessage(leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT, agent.MessageContent{Original: []byte(`{"owner":"first"}`)}, agent.SpanInfo{SpanID: "reused-call"}))
	first, err := sink.ReadToolRequest("reused-call")
	require.NoError(t, err)
	require.NotNil(t, first)
	assert.Equal(t, "first-session", first.Content.AgentSessionID)
	sink.UpdateSessionID("second-session")
	old, err := sink.ReadToolRequest("reused-call")
	require.NoError(t, err)
	assert.Nil(t, old, "a new native session cannot read the earlier session's opener")
	require.NoError(t, sink.PersistMessage(leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT, agent.MessageContent{Original: []byte(`{"owner":"second"}`)}, agent.SpanInfo{SpanID: "reused-call"}))
	current, err := sink.ReadToolRequest("reused-call")
	require.NoError(t, err)
	require.NotNil(t, current)
	assert.Equal(t, []byte(`{"owner":"second"}`), current.Content.Original)
	assert.Equal(t, "second-session", current.Content.AgentSessionID)
	assert.Equal(t, "first-session", first.Content.AgentSessionID, "the earlier read keeps its immutable session")
	last, err := sink.ReadToolResult("reused-call")
	require.NoError(t, err)
	require.NotNil(t, last)
	assert.Equal(t, "second-session", last.Content.AgentSessionID)
	assert.Equal(t, current.Content.Original, last.Content.Original)
}

func TestSinkStoredToolRowsUseTheExplicitSessionAndCopyTheirContent(t *testing.T) {
	t.Parallel()
	sink := &Sink{}
	sink.UpdateSessionID("current-session")
	original := []byte(`{"value":0}`)
	supplement := []byte(`{"output":""}`)
	metadata := []byte(`{"count":0}`)
	require.NoError(t, sink.PersistMessage(leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT,
		agent.MessageContent{Original: original, Supplemental: supplement, Metadata: metadata, AgentSessionID: "explicit-session"},
		agent.SpanInfo{SpanID: "call"}))
	original[0], supplement[0], metadata[0] = 'x', 'x', 'x'
	missing, err := sink.ReadToolRequest("call")
	require.NoError(t, err)
	assert.Nil(t, missing)
	sink.UpdateSessionID("explicit-session")
	stored, err := sink.ReadToolRequest("call")
	require.NoError(t, err)
	require.NotNil(t, stored)
	assert.Equal(t, "explicit-session", stored.Content.AgentSessionID)
	assert.JSONEq(t, `{"value":0}`, string(stored.Content.Original))
	assert.JSONEq(t, `{"output":""}`, string(stored.Content.Supplemental))
	assert.JSONEq(t, `{"count":0}`, string(stored.Content.Metadata))
	stored.Content.Original[0], stored.Content.Supplemental[0], stored.Content.Metadata[0] = 'x', 'x', 'x'
	again, err := sink.ReadToolRequest("call")
	require.NoError(t, err)
	require.NotNil(t, again)
	assert.JSONEq(t, `{"value":0}`, string(again.Content.Original))
	assert.JSONEq(t, `{"output":""}`, string(again.Content.Supplemental))
	assert.JSONEq(t, `{"count":0}`, string(again.Content.Metadata))
	snapshot := sink.Messages()
	snapshot[0].Content[0], snapshot[0].SupplementalContent[0], snapshot[0].Metadata[0] = 'x', 'x', 'x'
	afterSnapshot, err := sink.ReadToolRequest("call")
	require.NoError(t, err)
	require.NotNil(t, afterSnapshot)
	assert.JSONEq(t, `{"value":0}`, string(afterSnapshot.Content.Original))
	assert.JSONEq(t, `{"output":""}`, string(afterSnapshot.Content.Supplemental))
	assert.JSONEq(t, `{"count":0}`, string(afterSnapshot.Content.Metadata))
}

func TestSinkMessageEnrichmentMatchesTheWorkerSessionAndSequenceRules(t *testing.T) {
	t.Parallel()
	sink := &Sink{}
	sink.UpdateSessionID("first-session")
	original := []byte(`{"output":""}`)
	require.NoError(t, sink.PersistMessage(leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT, agent.MessageContent{Original: original}, agent.SpanInfo{SpanID: "call"}))
	sink.UpdateSessionID("second-session")
	change := agent.MessageEnrichment{SpanID: "call", OriginalContent: original, SupplementalContent: []byte(`{"value":0}`)}
	changed, err := sink.EnrichMessage(change)
	require.NoError(t, err)
	assert.False(t, changed, "a span lookup cannot enrich another native session")
	assert.Empty(t, sink.Messages()[0].SupplementalContent)
	// An exact sequence still requires the native session that owns the row.
	change.Seq = 1
	changed, err = sink.EnrichMessage(change)
	require.NoError(t, err)
	assert.False(t, changed)
	change.AgentSessionID = "first-session"
	changed, err = sink.EnrichMessage(change)
	require.NoError(t, err)
	assert.True(t, changed)
	assert.JSONEq(t, `{"value":0}`, string(sink.Messages()[0].SupplementalContent))
	for _, invalid := range []agent.MessageEnrichment{
		{SpanID: "call", Seq: -1, OriginalContent: original, PreviousRevision: 1, SupplementalContent: []byte(`{"value":1}`)},
		{SpanID: "call", Seq: 1, OriginalContent: original, PreviousRevision: -1, SupplementalContent: []byte(`{"value":1}`)},
		{SpanID: "", Seq: 1, OriginalContent: original, PreviousRevision: 1, SupplementalContent: []byte(`{"value":1}`)},
	} {
		changed, err := sink.EnrichMessage(invalid)
		require.NoError(t, err)
		assert.False(t, changed)
	}
}

func TestSinkEnrichmentReadsAndCorrectsStoredCompletion(t *testing.T) {
	t.Parallel()
	for _, completion := range []agent.MessageCompletion{"", agent.MessageCompletionComplete, agent.MessageCompletionInterrupted, agent.MessageCompletionError, agent.MessageCompletionFinished, "invalid"} {
		t.Run(string(completion), func(t *testing.T) {
			sink := &Sink{}
			sink.UpdateSessionID("native")
			original := []byte(`{"native":"prefix"}`)
			require.NoError(t, sink.PersistMessage(leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT, agent.MessageContent{Original: original, IdempotencyKey: "item", Completion: agent.MessageCompletionComplete}, agent.SpanInfo{}))
			changed, err := sink.EnrichMessage(agent.MessageEnrichment{Seq: 1, AgentSessionID: "native", OriginalContent: original, Completion: completion})
			if completion == "invalid" {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
			}
			expected := completion
			if completion == "" || completion == "invalid" {
				expected = agent.MessageCompletionComplete
			}
			assert.Equal(t, expected != agent.MessageCompletionComplete, changed)
			stored, err := sink.ReadMessageByIdempotencyKey("native", "item")
			require.NoError(t, err)
			require.NotNil(t, stored)
			assert.Equal(t, expected, stored.Content.Completion)
			assert.Equal(t, original, stored.Content.Original)
		})
	}
}

func TestSinkEnrichmentRequiresExactNativeSessionWithoutPublication(t *testing.T) {
	t.Parallel()
	for _, requested := range []string{"", "current", "historical", "foreign"} {
		t.Run("session="+requested, func(t *testing.T) {
			sink := &Sink{}
			sink.UpdateSessionID("historical")
			original := []byte(`{"text":"original"}`)
			require.NoError(t, sink.PersistMessage(leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT, agent.MessageContent{Original: original}, agent.SpanInfo{}))
			sink.UpdateSessionID("current")
			changed, err := sink.EnrichMessage(agent.MessageEnrichment{
				AgentSessionID: requested, Seq: 1, OriginalContent: original,
				SupplementalContent: []byte(`{"text":"corrected"}`),
			})
			require.NoError(t, err)
			assert.Equal(t, requested == "historical", changed)
			rows := sink.Messages()
			require.Len(t, rows, 1)
			assert.Equal(t, "historical", rows[0].AgentSessionID)
			if requested == "historical" {
				assert.JSONEq(t, `{"text":"corrected"}`, string(rows[0].SupplementalContent))
			} else {
				assert.Empty(t, rows[0].SupplementalContent)
			}
		})
	}
}

func TestToolResultExactReadsKeepRecordedSequenceAndSession(t *testing.T) {
	t.Parallel()
	sink := &Sink{}
	span := agent.SpanInfo{SpanID: "call", Closing: true}
	original := []byte(`{"same":"bytes"}`)
	require.NoError(t, sink.PersistMessage(leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT,
		agent.MessageContent{Original: original, Supplemental: []byte(`{"native":0}`), Metadata: []byte(`{"duration_ms":0}`)}, span))
	sink.UpdateSessionID("replacement")
	require.NoError(t, sink.PersistMessage(leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT, agent.MessageContent{Original: original}, span))
	require.NoError(t, sink.PersistMessage(leapmuxv1.MessageSource_MESSAGE_SOURCE_USER, agent.MessageContent{Original: original}, span))
	require.NoError(t, sink.PersistMessage(leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT, agent.MessageContent{Original: original}, agent.SpanInfo{}))
	for _, sequence := range []int64{-1, 0, 3, 4, 9223372036854775807} {
		row, err := sink.ReadToolResultBySeq(sequence)
		require.NoError(t, err)
		assert.Nil(t, row)
	}
	row, err := sink.ReadToolResultBySeq(1)
	require.NoError(t, err)
	require.NotNil(t, row)
	assert.Equal(t, int64(1), row.Seq)
	assert.Empty(t, row.Content.AgentSessionID)
	assert.Equal(t, original, row.Content.Original)
	row.Content.Original[0] = 'x'
	row.Content.Supplemental[0] = 'x'
	row.Content.Metadata[0] = 'x'
	again, err := sink.ReadToolResultForSession("call", "")
	require.NoError(t, err)
	require.NotNil(t, again)
	assert.Equal(t, int64(1), again.Seq)
	assert.Equal(t, original, again.Content.Original)
	assert.JSONEq(t, `{"native":0}`, string(again.Content.Supplemental))
	assert.JSONEq(t, `{"duration_ms":0}`, string(again.Content.Metadata))
	missing, err := sink.ReadToolResultForSession("", "replacement")
	require.NoError(t, err)
	assert.Nil(t, missing)
}

func TestSinkChildSpawnLookupRequiresTheDirectParent(t *testing.T) {
	t.Parallel()
	root := &Sink{}
	firstID, err := root.EnsureChildAgent(agent.ChildAgentSpec{
		RegistryRole: bgtask.RoleChildTask,
		SpawnSpanID:  "first-spawn"})
	require.NoError(t, err)
	secondID, err := root.EnsureChildAgent(agent.ChildAgentSpec{
		RegistryRole: bgtask.RoleChildTask,
		SpawnSpanID:  "second-spawn"})
	require.NoError(t, err)
	first := root.Child(firstID)
	for _, id := range []string{firstID, secondID} {
		span, err := first.ChildSpawnSpan(id)
		require.NoError(t, err)
		assert.Empty(t, span, "a child cannot grant ownership of itself or its sibling")
	}
	nestedID, err := first.EnsureChildAgent(agent.ChildAgentSpec{
		RegistryRole: bgtask.RoleChildTask,
		SpawnSpanID:  "nested-spawn"})
	require.NoError(t, err)
	span, err := first.ChildSpawnSpan(nestedID)
	require.NoError(t, err)
	assert.Equal(t, "nested-spawn", span)
	span, err = root.ChildSpawnSpan(nestedID)
	require.NoError(t, err)
	assert.Empty(t, span, "a root cannot claim its child's own spawn")
	span, err = root.ChildSpawnSpan(firstID)
	require.NoError(t, err)
	assert.Equal(t, "first-spawn", span)
}

// This test belongs beside the fake: every caller of ChildAgentIDs asserts
// NotContains against a child id, so a version that returned the map's
// spawn-span keys satisfied all of them and proved nothing. Pinning the return
// shape beside the fake keeps that from coming back.
func TestTestSink_ChildAgentIDsReturnsChildIDsNotSpawnSpans(t *testing.T) {
	t.Parallel()

	s := &Sink{}
	childID, err := s.EnsureChildAgent(agent.ChildAgentSpec{
		RegistryRole: bgtask.RoleChildTask,
		SpawnSpanID:  "tu-spawn", ProviderChildKey: "task-1", Title: "explore"})
	require.NoError(t, err)
	require.Equal(t, "child-of-tu-spawn", childID)

	assert.Equal(t, []string{childID}, s.ChildAgentIDs())
	assert.NotContains(t, s.ChildAgentIDs(), "tu-spawn", "the spawn span is the key, not the id")
}

func TestSink_EnsureChildAgentStartsTheRegistryRowRunning(t *testing.T) {
	t.Parallel()
	sink := &Sink{}
	spec := agent.ChildAgentSpec{
		RegistryRole: bgtask.RoleChildTask,
		SpawnSpanID:  "spawn", ProviderChildKey: "native-child", Title: "Reviewer"}
	childID, err := sink.EnsureChildAgent(spec)
	require.NoError(t, err)
	row, ok := sink.BackgroundTask(spec.ProviderChildKey)
	require.True(t, ok)
	assert.Equal(t, childID, row.ChildAgentID)
	assert.Equal(t, bgtask.StatusRunning, row.Status)
	assert.Equal(t, []bgtask.Status{bgtask.StatusRunning}, sink.BackgroundTaskStatuses(spec.ProviderChildKey))

	require.NoError(t, sink.CloseBackgroundTask(spec.ProviderChildKey, bgtask.StatusFailed))
	replayed, err := sink.EnsureChildAgent(spec)
	require.NoError(t, err)
	assert.Equal(t, childID, replayed)
	row, ok = sink.BackgroundTask(spec.ProviderChildKey)
	require.True(t, ok)
	assert.Equal(t, bgtask.StatusFailed, row.Status, "replaying child creation keeps the finished status")
	assert.Equal(t, []bgtask.Status{bgtask.StatusRunning, bgtask.StatusFailed}, sink.BackgroundTaskStatuses(spec.ProviderChildKey))
}

func TestSink_ReviveBackgroundTaskUsesTheSharedRegistry(t *testing.T) {
	t.Parallel()
	root := &Sink{}
	childID, err := root.EnsureChildAgent(agent.ChildAgentSpec{
		RegistryRole:     bgtask.RoleChildTask,
		ProviderChildKey: "child"})
	require.NoError(t, err)
	child := root.Child(childID)
	_, err = child.EnsureChildAgent(agent.ChildAgentSpec{
		RegistryRole:     bgtask.RoleChildTask,
		ProviderChildKey: "grandchild"})
	require.NoError(t, err)
	require.NoError(t, child.CloseBackgroundTask("grandchild", bgtask.StatusFailed))
	require.NoError(t, child.ReviveBackgroundTask("grandchild"))
	row, ok := root.BackgroundTask("grandchild")
	require.True(t, ok)
	assert.Equal(t, bgtask.StatusRunning, row.Status)
	assert.True(t, row.EndedAt.IsZero())
	assert.Equal(t, []string{"grandchild"}, root.RevivedTasks())
	require.NoError(t, child.ReviveBackgroundTask("grandchild"))
	assert.Equal(t, []string{"grandchild"}, child.RevivedTasks(), "an active row is not revived twice")
}

func TestSink_IndependentUnlinkedChildrenKeepTheirNativeIdentity(t *testing.T) {
	t.Parallel()
	sink := &Sink{}
	first, err := sink.EnsureChildAgent(agent.ChildAgentSpec{
		RegistryRole: bgtask.RoleChildTask,
		SpawnSpanID:  "", ProviderChildKey: "native-child-a", Title: "First child"})
	require.NoError(t, err)
	second, err := sink.EnsureChildAgent(agent.ChildAgentSpec{
		RegistryRole: bgtask.RoleChildTask,
		SpawnSpanID:  "", ProviderChildKey: "native-child-b", Title: "Second child"})
	require.NoError(t, err)
	require.NotEqual(t, first, second)
	assert.ElementsMatch(t, []string{first, second}, sink.ChildAgentIDs())
	replay, err := sink.EnsureChildAgent(agent.ChildAgentSpec{
		RegistryRole: bgtask.RoleChildTask,
		SpawnSpanID:  "", ProviderChildKey: "native-child-a", Title: "First child"})
	require.NoError(t, err)
	assert.Equal(t, first, replay)
	span, err := sink.ChildSpawnSpan(first)
	require.NoError(t, err)
	assert.Empty(t, span)
}

func TestSink_UnlinkedChildRequiresNativeIdentity(t *testing.T) {
	t.Parallel()
	sink := &Sink{}
	_, err := sink.EnsureChildAgent(agent.ChildAgentSpec{
		RegistryRole: bgtask.RoleChildTask,
		SpawnSpanID:  "", ProviderChildKey: "", Title: "Unidentified child"})
	require.Error(t, err)
	assert.NotErrorIs(t, err, agent.ErrChildIdentityRefused)
	assert.Empty(t, sink.ChildAgentIDs())
}

func TestSinkConflictingNativeKeyCannotRelinkAnIdentifiedChild(t *testing.T) {
	t.Parallel()
	sink := &Sink{}
	spec := agent.ChildAgentSpec{RegistryRole: bgtask.RoleChildTask, ProviderChildKey: "native-a", SpawnSpanID: "spawn", Title: "First"}
	first, err := sink.EnsureChildAgent(spec)
	require.NoError(t, err)
	child := sink.Child(first)
	require.NotNil(t, child)
	child.nativeChildKey = "conflicting-native-key"
	before := sink.BackgroundTasks()
	_, err = sink.EnsureChildAgent(spec)
	require.ErrorIs(t, err, agent.ErrChildIdentityRefused)
	assert.Equal(t, []string{first}, sink.ChildAgentIDs())
	assert.Equal(t, before, sink.BackgroundTasks())
	assert.Equal(t, "conflicting-native-key", child.nativeChildKey)
}

func TestSink_ConcurrentUnlinkedNativeChildCreatesOneSink(t *testing.T) {
	t.Parallel()
	sink := &Sink{}
	type outcome struct {
		id  string
		err error
	}
	results := make(chan outcome, 16)
	var group sync.WaitGroup
	for range cap(results) {
		group.Go(func() {
			id, err := sink.EnsureChildAgent(agent.ChildAgentSpec{
				RegistryRole:     bgtask.RoleChildTask,
				ProviderChildKey: "native-child"})
			results <- outcome{id: id, err: err}
		})
	}
	group.Wait()
	close(results)
	var childID string
	for result := range results {
		require.NoError(t, result.err)
		if childID == "" {
			childID = result.id
		}
		assert.Equal(t, childID, result.id)
	}
	assert.Equal(t, []string{childID}, sink.ChildAgentIDs())
}

func TestSink_FirstExactSpanAttachesToAnExistingNativeChild(t *testing.T) {
	t.Parallel()
	sink := &Sink{}
	childID, err := sink.EnsureChildAgent(agent.ChildAgentSpec{
		RegistryRole:     bgtask.RoleChildTask,
		ProviderChildKey: "native-child", Title: "Child"})
	require.NoError(t, err)
	replay, err := sink.EnsureChildAgent(agent.ChildAgentSpec{
		RegistryRole:     bgtask.RoleChildTask,
		ProviderChildKey: "native-child", SpawnSpanID: "native-call", Title: "Child"})
	require.NoError(t, err)
	assert.Equal(t, childID, replay)
	span, err := sink.ChildSpawnSpan(childID)
	require.NoError(t, err)
	assert.Equal(t, "native-call", span)
}

func TestSink_ImmutableNativeMessageReplayKeepsOneRecord(t *testing.T) {
	t.Parallel()
	sink := &Sink{}
	sink.UpdateSessionID("native-session")
	content := agent.MessageContent{Original: []byte(`{"native":"complete"}`), IdempotencyKey: "native-message:content"}
	for range 2 {
		require.NoError(t, sink.PersistMessage(leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT, content, agent.SpanInfo{}))
	}
	assert.Len(t, sink.Messages(), 1)
	sink.UpdateSessionID("another-session")
	require.NoError(t, sink.PersistMessage(leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT, content, agent.SpanInfo{}))
	assert.Len(t, sink.Messages(), 2)
}

func TestSink_NativeMessageIdentityUsesItsExplicitSessionAndPart(t *testing.T) {
	t.Parallel()
	sink := &Sink{}
	sink.UpdateSessionID("current-session")
	for _, session := range []string{"old-session", "current-session"} {
		for _, key := range []string{"message:content", "message:thought:0"} {
			for range 2 {
				require.NoError(t, sink.PersistMessage(leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT, agent.MessageContent{Original: []byte(`{}`), AgentSessionID: session, IdempotencyKey: key}, agent.SpanInfo{}))
			}
		}
	}
	assert.Len(t, sink.Messages(), 4)
	for range 2 {
		require.NoError(t, sink.PersistMessage(leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT, agent.MessageContent{Original: []byte(`{}`)}, agent.SpanInfo{}))
	}
	assert.Len(t, sink.Messages(), 6)
}

func TestSink_ConcurrentNativeReplayStoresOneRecord(t *testing.T) {
	t.Parallel()
	sink := &Sink{}
	sink.UpdateSessionID("session")
	var group sync.WaitGroup
	for range 16 {
		group.Go(func() {
			assert.NoError(t, sink.PersistMessage(leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT, agent.MessageContent{Original: []byte(`{}`), IdempotencyKey: "native-record"}, agent.SpanInfo{}))
		})
	}
	group.Wait()
	assert.Len(t, sink.Messages(), 1)
}

func TestSink_FailedNativeWritesDoNotClaimTheMessageKey(t *testing.T) {
	t.Parallel()
	failure := errors.New("the store refused the row")
	sink := &Sink{PersistErr: failure}
	for range 2 {
		require.ErrorIs(t, sink.PersistMessage(leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT, agent.MessageContent{Original: []byte(`{}`), IdempotencyKey: "native-record"}, agent.SpanInfo{}), failure)
	}
	assert.Empty(t, sink.messageKeys)
	failed := sink.Messages()
	require.Len(t, failed, 2, "the fake records both failed attempts")
	for _, attempt := range failed {
		assert.False(t, attempt.Stored())
	}
	sink.PersistErr = nil
	for range 2 {
		require.NoError(t, sink.PersistMessage(leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT, agent.MessageContent{Original: []byte(`{}`), IdempotencyKey: "native-record"}, agent.SpanInfo{}))
	}
	rows := sink.Messages()
	require.Len(t, rows, 3, "only the first successful retry records another attempt")
	for index, row := range rows {
		assert.Equal(t, index == 2, row.Stored())
		assert.Equal(t, []byte(`{}`), row.Content)
	}
	assert.Len(t, sink.messageKeys, 1)
	for _, attempt := range failed {
		assert.False(t, attempt.Stored(), "a returned failed snapshot cannot become committed after recovery")
	}
}

func TestSink_KeyedTurnEndReplayKeepsOneRecordAndLifecycleEvent(t *testing.T) {
	t.Parallel()
	sink := &Sink{}
	sink.UpdateSessionID("native-session")
	content := agent.MessageContent{Original: []byte(`{"type":"native-turn-end"}`), IdempotencyKey: "native-turn:17", Completion: agent.MessageCompletionComplete}
	for range 2 {
		require.NoError(t, sink.PersistTurnEnd(content, agent.SpanInfo{}))
	}
	assert.Len(t, sink.Messages(), 1)
	assert.Equal(t, []string{"turn_end"}, sink.TurnLifecycle())
	sink.UpdateSessionID("another-session")
	require.NoError(t, sink.PersistTurnEnd(content, agent.SpanInfo{}))
	assert.Len(t, sink.Messages(), 2)
}

func TestSink_FailedTurnEndReturnsTheStoreFailureWithoutClaimingItsKey(t *testing.T) {
	t.Parallel()
	failure := errors.New("the store refused the turn end")
	sink := &Sink{PersistErr: failure}
	content := agent.MessageContent{Original: []byte(`{"type":"native-turn-end"}`), IdempotencyKey: "native-turn:17", Completion: agent.MessageCompletionComplete}
	for range 2 {
		require.ErrorIs(t, sink.PersistTurnEnd(content, agent.SpanInfo{}), failure)
	}
	assert.Empty(t, sink.messageKeys)
	assert.Empty(t, sink.turnEndKeys)
	assert.Empty(t, sink.TurnLifecycle(), "a failed turn end cannot publish a lifecycle event")
	failed := sink.Messages()
	require.Len(t, failed, 2)
	for _, attempt := range failed {
		assert.True(t, attempt.TurnEnd, "the attempted operation remains observable even when refused")
		assert.False(t, attempt.Stored())
	}
	sink.PersistErr = nil
	for range 2 {
		require.NoError(t, sink.PersistTurnEnd(content, agent.SpanInfo{}))
	}
	rows := sink.Messages()
	require.Len(t, rows, 3)
	for index, row := range rows {
		assert.True(t, row.TurnEnd)
		assert.Equal(t, index == 2, row.Stored())
		assert.Equal(t, content.Original, row.Content)
	}
	assert.Len(t, sink.messageKeys, 1)
	assert.Len(t, sink.turnEndKeys, 1)
	assert.Equal(t, []string{"turn_end"}, sink.TurnLifecycle())
	for _, attempt := range failed {
		assert.False(t, attempt.Stored())
	}
}

func TestSink_ConcurrentTurnEndReplayPublishesOneLifecycleEvent(t *testing.T) {
	t.Parallel()
	sink := &Sink{}
	sink.UpdateSessionID("native")
	var group sync.WaitGroup
	for range 16 {
		group.Go(func() {
			assert.NoError(t, sink.PersistTurnEnd(agent.MessageContent{Original: []byte(`{"type":"result"}`), IdempotencyKey: "turn:0", Completion: agent.MessageCompletionComplete}, agent.SpanInfo{}))
		})
	}
	group.Wait()
	assert.Len(t, sink.Messages(), 1)
	assert.Equal(t, []string{"turn_end"}, sink.TurnLifecycle())
}

func TestSink_TurnEndClaimsRemainSeparateFromMessageKeys(t *testing.T) {
	t.Parallel()
	sink := &Sink{}
	content := agent.MessageContent{Original: []byte(`{"type":"result"}`), AgentSessionID: "native", IdempotencyKey: "turn:0", Completion: agent.MessageCompletionComplete}
	require.NoError(t, sink.PersistMessage(leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT, content, agent.SpanInfo{}))
	for range 2 {
		require.NoError(t, sink.PersistTurnEnd(content, agent.SpanInfo{}))
	}
	assert.Len(t, sink.Messages(), 1)
	assert.Equal(t, []string{"turn_end"}, sink.TurnLifecycle())
	for range 2 {
		require.NoError(t, sink.PersistTurnEnd(agent.MessageContent{Original: []byte(`{"type":"result"}`), Completion: agent.MessageCompletionComplete}, agent.SpanInfo{}))
	}
	assert.Len(t, sink.Messages(), 3)
	assert.Equal(t, []string{"turn_end", "turn_end", "turn_end"}, sink.TurnLifecycle())
}

func TestSink_PersistNotificationReportsBroadcastChoice(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name      string
		suppress  bool
		broadcast bool
	}{
		{name: "default broadcasts", broadcast: true},
		{name: "suppression prevents broadcast", suppress: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			sink := &Sink{SuppressNotificationBroadcast: tc.suppress}
			content := []byte(`{"type":"status"}`)

			broadcast, err := sink.PersistNotification(leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT, agent.MessageContent{Original: content})
			require.NoError(t, err)
			assert.Equal(t, tc.broadcast, broadcast)
			content[0] = 'x'
			require.Len(t, sink.PersistedNotifications(), 1)
			assert.JSONEq(t, `{"type":"status"}`, string(sink.PersistedNotifications()[0].Content))
		})
	}
}

// Sink delegates its span bookkeeping to the REAL engine, so the geometry a
// provider test asserts is the geometry production computes. It kept its own
// copy before, and drifted from the engine twice.
func TestTestSink_SpanStateComesFromTheRealEngine(t *testing.T) {
	t.Parallel()

	sink := &Sink{}
	// A reservation the tracker really parks: the color is a palette entry, not
	// a constant, and it is the one the matching open consumes.
	reserved := sink.ReserveSpanColor("tu-a", "")
	require.NotZero(t, reserved, "the real tracker never reserves color 0")
	sink.OpenSpan("tu-a", "")
	sink.OpenSpan("tu-b", "tu-a")

	require.NoError(t, sink.PersistMessage(leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT,
		agent.MessageContent{Original: []byte(`{}`)}, agent.SpanInfo{SpanID: "tu-c"}))
	msgs := sink.Messages()
	require.Len(t, msgs, 1)
	// Column order, and the parentage the engine recorded -- neither of which a
	// hand-kept slice reproduced.
	assert.Equal(t, []SpanOpen{
		{SpanID: "tu-a", ParentSpanID: ""},
		{SpanID: "tu-b", ParentSpanID: "tu-a"},
	}, msgs[0].SpansOpenAtPersist)

	// The engine's type lifetime, not the double's: a close keeps the type and
	// only a reset clears it.
	sink.SetSpanType("tu-a", "Read")
	sink.CloseSpan("tu-a")
	assert.Equal(t, "Read", sink.GetSpanType("tu-a"))
	sink.ResetSpans()
	assert.Empty(t, sink.GetSpanType("tu-a"))
	assert.Empty(t, sink.liveSpansLocked(), "a reset empties the active set")
}

// The fake records each hand-back in order, a repeat included, with the turn
// state that the provider published last. It also places each one in the turn
// lifecycle, so a test can see whether the input reached the queue before the
// turn ended.
func TestSink_RequeueDroppedInputRecordsEachCallInOrder(t *testing.T) {
	t.Parallel()

	s := &Sink{}
	attachments := []*leapmuxv1.Attachment{{Filename: "a.txt"}}
	before := agent.SteerRequest{InputID: "before", Content: "no turn yet"}
	first := agent.SteerRequest{InputID: "input-1", Content: "first", Attachments: attachments}
	second := agent.SteerRequest{InputID: "input-2", Content: "second"}
	require.NoError(t, s.RequeueDroppedInput(before))
	s.SetTurnState(agent.TurnState{Active: true}, 1)
	require.NoError(t, s.RequeueDroppedInput(first))
	require.NoError(t, s.RequeueDroppedInput(first))
	s.SetTurnState(agent.TurnState{Active: false}, 2)
	require.NoError(t, s.RequeueDroppedInput(second))

	got := s.RequeuedInputs()
	require.Len(t, got, 4, "a repeat is recorded, so a test sees a provider that repeats a call")
	assert.Equal(t, RequeuedInput{Request: before}, got[0],
		"TurnActive is false when the provider published no turn state")
	assert.Equal(t, RequeuedInput{Request: first, TurnActive: true}, got[1])
	assert.Equal(t, got[1], got[2])
	assert.Equal(t, RequeuedInput{Request: second}, got[3])
	assert.Equal(t, []string{
		"requeue:before", "turn_active:true", "requeue:input-1", "requeue:input-1", "turn_active:false", "requeue:input-2",
	}, s.TurnLifecycle())

	got[0].Request.InputID = "changed"
	assert.Equal(t, "before", s.RequeuedInputs()[0].Request.InputID, "the caller gets a copy")
}

// RequeueErr stands for a queue that refused the input. The call fails and
// records nothing, so the provider must state the drop to the reader itself.
func TestSink_RequeueDroppedInputReturnsRequeueErrAndRecordsNothing(t *testing.T) {
	t.Parallel()

	refused := errors.New("the queue is full")
	s := &Sink{RequeueErr: refused}
	require.ErrorIs(t, s.RequeueDroppedInput(agent.SteerRequest{InputID: "input-1", Content: "first"}), refused)
	assert.Empty(t, s.RequeuedInputs())
	assert.Empty(t, s.TurnLifecycle())
}

// The count covers every read of a row key, a read that LookupErr fails
// included, so a test can prove that a caller keeps an answer rather than
// reading the registry again.
func TestSink_LookupBackgroundTaskCallsCountsEveryRead(t *testing.T) {
	t.Parallel()

	s := &Sink{}
	require.NoError(t, s.UpsertBackgroundTask(bgtask.Upsert{
		RowKey: "row-1", Kind: bgtask.KindShell, Title: "printf hi", Status: bgtask.StatusRunning,
	}))
	_, status, found, err := s.LookupBackgroundTask("row-1")
	require.NoError(t, err)
	assert.True(t, found)
	assert.Equal(t, bgtask.StatusRunning, status)
	_, _, found, err = s.LookupBackgroundTask("absent")
	require.NoError(t, err)
	assert.False(t, found)
	_, _, _, err = s.LookupBackgroundTask("row-1")
	require.NoError(t, err)

	assert.Equal(t, 2, s.LookupBackgroundTaskCalls("row-1"))
	assert.Equal(t, 1, s.LookupBackgroundTaskCalls("absent"), "a miss is a read too")
	assert.Zero(t, s.LookupBackgroundTaskCalls("never-read"))

	unreadable := errors.New("the registry is unreadable")
	failing := &Sink{LookupErr: unreadable}
	_, _, _, err = failing.LookupBackgroundTask("row-1")
	require.ErrorIs(t, err, unreadable)
	assert.Equal(t, 1, failing.LookupBackgroundTaskCalls("row-1"), "a read that fails is counted")
}

func TestAgentErrorTexts(t *testing.T) {
	t.Parallel()
	errorNote := func(text any) map[string]interface{} {
		return map[string]interface{}{
			contracts.NotificationFieldType:  contracts.NotificationTypeAgentError,
			contracts.NotificationFieldError: text,
		}
	}
	status := map[string]interface{}{
		contracts.NotificationFieldType: contracts.NotificationTypeAgentStatus,
		contracts.NotificationFieldText: "not an error",
	}

	assert.Empty(t, AgentErrorTexts(nil), "no notification gives no text")
	assert.Equal(t, []string{"first", "", "third"},
		AgentErrorTexts([]map[string]interface{}{errorNote("first"), status, errorNote(7), errorNote("third")}),
		"the helper keeps the order, skips other types, and gives an empty string for an error that is not text")
}

func TestDecodeAssembledMessage(t *testing.T) {
	t.Parallel()
	content, err := agent.MarshalAssembledMessage(agent.AssembledMessageKindReasoning, "thought", agent.MessageCompletionInterrupted)
	require.NoError(t, err)

	kind, text, completion, ok := DecodeAssembledMessage(content)

	require.True(t, ok)
	assert.Equal(t, agent.AssembledMessageKindReasoning, kind)
	assert.Equal(t, "thought", text)
	assert.Equal(t, agent.MessageCompletionInterrupted, completion)

	for name, other := range map[string]string{
		"not json":       `{`,
		"another type":   `{"type":"assistant","kind":"text","text":"x"}`,
		"a json array":   `[]`,
		"a non-string":   `{"type":"` + contracts.AssembledMessageType + `","kind":1}`,
		"an empty value": ``,
	} {
		_, _, _, ok := DecodeAssembledMessage([]byte(other))
		assert.False(t, ok, name)
	}
}

func TestSinkRetractedToolRowIsAbsentFromSequenceReadsAndEnrichment(t *testing.T) {
	t.Parallel()
	sink := &Sink{}
	content := agent.MessageContent{Original: []byte(`{"kind":"tool"}`), IdempotencyKey: "removed"}
	span := agent.SpanInfo{SpanID: "tool"}
	require.NoError(t, sink.PersistMessage(leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT, content, span))
	row, err := sink.ReadToolResultBySeq(1)
	require.NoError(t, err)
	require.NotNil(t, row)
	require.NoError(t, sink.RetractMessagesByIdempotencyKey(sink.CaptureMessage(content, span), []string{"removed"}))
	deleted, err := sink.ReadToolResultBySeq(row.Seq)
	require.NoError(t, err)
	assert.Nil(t, deleted)
	amended, err := sink.EnrichMessage(agent.MessageEnrichment{
		Seq: row.Seq, SpanID: span.SpanID, OriginalContent: content.Original,
		SupplementalContent: []byte(`{"more":true}`),
	})
	require.NoError(t, err)
	assert.False(t, amended)
	attempts := sink.Messages()
	require.Len(t, attempts, 1)
	assert.True(t, attempts[0].Retracted)
	assert.Empty(t, attempts[0].SupplementalContent)
}

func TestSink_UpsertBackgroundTaskDefaultsParentAgentIDAfterPreservingBlanks(t *testing.T) {
	t.Parallel()
	root := &Sink{}
	childAID, err := root.EnsureChildAgent(agent.ChildAgentSpec{
		RegistryRole:     bgtask.RoleChildTask,
		SpawnSpanID:      "spawn-a",
		ProviderChildKey: "child-a",
		Title:            "Child A",
	})
	require.NoError(t, err)
	childBID, err := root.EnsureChildAgent(agent.ChildAgentSpec{
		RegistryRole:     bgtask.RoleChildTask,
		SpawnSpanID:      "spawn-b",
		ProviderChildKey: "child-b",
		Title:            "Child B",
	})
	require.NoError(t, err)

	childA := root.Child(childAID)
	childB := root.Child(childBID)

	require.NoError(t, childA.UpsertBackgroundTask(bgtask.Upsert{
		RowKey:     "shared-task",
		Kind:       bgtask.KindShell,
		Title:      "Run build",
		ActiveForm: "Building",
		Status:     bgtask.StatusRunning,
	}))
	row, ok := root.BackgroundTask("shared-task")
	require.True(t, ok)
	assert.Equal(t, childAID, row.ParentAgentID)
	assert.Equal(t, "Building", row.ActiveForm)

	require.NoError(t, childB.UpsertBackgroundTask(bgtask.Upsert{
		RowKey:     "shared-task",
		Kind:       bgtask.KindShell,
		ActiveForm: "Testing",
		Status:     bgtask.StatusRunning,
	}))
	row, ok = root.BackgroundTask("shared-task")
	require.True(t, ok)
	assert.Equal(t, childAID, row.ParentAgentID, "PreservingBlanksFrom keeps the stored parent before blank defaulting")
	assert.Equal(t, "Run build", row.Title)
	assert.Equal(t, "Testing", row.ActiveForm)
}

func TestSink_RecordsNativeControlAndInputTurnBindings(t *testing.T) {
	t.Parallel()
	sink := &Sink{}
	assert.Empty(t, sink.NativeControlInputBindings())
	assert.Empty(t, sink.NativeInputTurnBindings())

	inputIDs := []string{"input-1", "input-2"}
	require.NoError(t, sink.SetNativeControlInputs(agent.NativeControlInputs{
		SessionID:  "sess-1",
		RequestID:  "req-1",
		InstanceID: "inst-1",
		InputIDs:   inputIDs,
	}))
	// Mutating the caller slice must not mutate the recorded binding.
	inputIDs[0] = "mutated"

	gotControls := sink.NativeControlInputBindings()
	require.Len(t, gotControls, 1)
	assert.Equal(t, agent.NativeControlInputs{
		SessionID:  "sess-1",
		RequestID:  "req-1",
		InstanceID: "inst-1",
		InputIDs:   []string{"input-1", "input-2"},
	}, gotControls[0])
	// Mutating the returned slice must not mutate the sink's state.
	gotControls[0].InputIDs[0] = "mutated-again"
	assert.Equal(t, []string{"input-1", "input-2"}, sink.NativeControlInputBindings()[0].InputIDs)

	receipt := agent.NativeInputReceipt{SessionID: "sess-1", InputID: "input-1"}
	require.NoError(t, sink.BindNativeInputTurn(receipt, "turn-1"))
	gotTurns := sink.NativeInputTurnBindings()
	assert.Equal(t, map[agent.NativeInputReceipt]string{receipt: "turn-1"}, gotTurns)
	gotTurns[receipt] = "mutated-turn"
	assert.Equal(t, "turn-1", sink.NativeInputTurnBindings()[receipt])

	child := sink.Child("child-1")
	require.NoError(t, child.SetNativeControlInputs(agent.NativeControlInputs{
		SessionID: "child-sess", RequestID: "child-req", InstanceID: "child-inst", InputIDs: []string{"child-in"},
	}))
	assert.Len(t, sink.NativeControlInputBindings(), 1)
	assert.Len(t, child.NativeControlInputBindings(), 1)
}

type nativeErrorClassifier struct {
	agent.ProviderDefaults
}

func (nativeErrorClassifier) Classify(raw json.RawMessage) agent.NotificationClassification {
	var env struct {
		Type string `json:"type"`
	}
	if json.Unmarshal(raw, &env) == nil && env.Type == "native_error" {
		return agent.AgentErrorNotification()
	}
	return agent.NotificationClassification{}
}

func TestSink_RecordsLandmarkKindsForTurnEndChildMessagesAndNotifications(t *testing.T) {
	t.Parallel()
	sink := &Sink{Plugin: nativeErrorClassifier{}}

	require.NoError(t, sink.PersistTurnEnd(agent.MessageContent{
		Original:   []byte(`{"type":"result"}`),
		Completion: agent.MessageCompletionComplete,
	}, agent.SpanInfo{}))

	_, err := sink.PersistNotification(leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT, agent.MessageContent{
		Original: []byte(`{"type":"agent_error","message":"boom"}`),
	})
	require.NoError(t, err)

	_, err = sink.PersistNotification(leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT, agent.MessageContent{
		Original: []byte(`{"type":"native_error","message":"boom"}`),
	})
	require.NoError(t, err)

	_, err = sink.PersistNotification(leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT, agent.MessageContent{
		Original: []byte(`{"type":"subagent_report","summary":"done"}`),
	})
	require.NoError(t, err)

	_, err = sink.PersistNotification(leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT, agent.MessageContent{
		Original: []byte(`{"type":"agent_status","text":"working"}`),
	})
	require.NoError(t, err)

	rows := sink.Messages()
	require.Len(t, rows, 1)
	assert.Equal(t, leapmuxv1.LandmarkKind_LANDMARK_KIND_TURN_END, rows[0].LandmarkKind)

	notifs := sink.PersistedNotifications()
	require.Len(t, notifs, 4)
	assert.Equal(t, leapmuxv1.LandmarkKind_LANDMARK_KIND_AGENT_ERROR, notifs[0].LandmarkKind)
	assert.Equal(t, leapmuxv1.LandmarkKind_LANDMARK_KIND_AGENT_ERROR, notifs[1].LandmarkKind)
	assert.Equal(t, leapmuxv1.LandmarkKind_LANDMARK_KIND_SUBAGENT_REPORT, notifs[2].LandmarkKind)
	assert.Equal(t, leapmuxv1.LandmarkKind_LANDMARK_KIND_UNSPECIFIED, notifs[3].LandmarkKind)

	require.NoError(t, sink.PersistChildPrompt("child-1", "Opening task"))
	require.NoError(t, sink.PersistChildUserMessage("child-1", "Follow-up message"))
	childRows := sink.Child("child-1").Messages()
	require.Len(t, childRows, 2)
	assert.Equal(t, leapmuxv1.LandmarkKind_LANDMARK_KIND_USER_MESSAGE, childRows[0].LandmarkKind)
	assert.Equal(t, leapmuxv1.LandmarkKind_LANDMARK_KIND_USER_MESSAGE, childRows[1].LandmarkKind)
}

func TestSink_RefusesInvalidLandmarkKindsWithoutRecording(t *testing.T) {
	t.Parallel()
	sink := &Sink{}

	_, err := sink.PersistNotification(leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT, agent.MessageContent{
		Original:     []byte(`{"type":"agent_status","text":"working"}`),
		LandmarkKind: leapmuxv1.LandmarkKind_LANDMARK_KIND_COMPACTION,
	})
	require.Error(t, err)
	assert.Empty(t, sink.PersistedNotifications())
	assert.Empty(t, sink.Messages())

	err = sink.PersistMessage(leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT, agent.MessageContent{
		Original:     []byte(`{"type":"assistant"}`),
		LandmarkKind: leapmuxv1.LandmarkKind_LANDMARK_KIND_FAILED_ROW,
	}, agent.SpanInfo{})
	require.Error(t, err)
	assert.Empty(t, sink.Messages())
}

func TestSink_RefusesTurnEndWithEmptyCompletionAndRecordsFourCompletions(t *testing.T) {
	t.Parallel()
	sink := &Sink{}

	err := sink.PersistTurnEnd(agent.MessageContent{Original: []byte(`{"type":"result"}`)}, agent.SpanInfo{})
	require.Error(t, err)
	assert.Empty(t, sink.Messages())
	assert.Len(t, sink.RefusedTurnEnds(), 1)

	err = sink.PersistChildTurnEnd("child-1", agent.MessageContent{Original: []byte(`{"type":"result"}`)}, agent.SpanInfo{})
	require.Error(t, err)
	assert.Empty(t, sink.Child("child-1").Messages())
	assert.Len(t, sink.RefusedTurnEnds(), 2)

	err = sink.ChildSink("child-2").PersistTurnEnd(agent.MessageContent{Original: []byte(`{"type":"result"}`)}, agent.SpanInfo{})
	require.Error(t, err)
	assert.Empty(t, sink.Child("child-2").Messages())
	assert.Len(t, sink.RefusedTurnEnds(), 3)

	completions := []agent.MessageCompletion{
		agent.MessageCompletionComplete,
		agent.MessageCompletionFinished,
		agent.MessageCompletionError,
		agent.MessageCompletionInterrupted,
	}
	for _, completion := range completions {
		require.NoError(t, sink.PersistTurnEnd(agent.MessageContent{
			Original:   []byte(`{"type":"result"}`),
			Completion: completion,
		}, agent.SpanInfo{}))
	}
	rows := sink.Messages()
	require.Len(t, rows, len(completions))
	for i, completion := range completions {
		assert.Equal(t, completion, rows[i].Completion)
	}
}

func TestSink_PersistTurnEndUnpublished(t *testing.T) {
	t.Parallel()
	sink := &Sink{}

	err := sink.PersistTurnEndUnpublished(agent.MessageContent{Original: []byte(`{"type":"result"}`)}, agent.SpanInfo{})
	require.Error(t, err)
	assert.Empty(t, sink.Messages())
	assert.Len(t, sink.RefusedTurnEnds(), 1)

	require.NoError(t, sink.PersistTurnEndUnpublished(agent.MessageContent{
		Original:   []byte(`{"type":"result"}`),
		Completion: agent.MessageCompletionError,
	}, agent.SpanInfo{}))
	rows := sink.Messages()
	require.Len(t, rows, 1)
	assert.False(t, rows[0].TurnEnd)
	assert.Equal(t, leapmuxv1.LandmarkKind_LANDMARK_KIND_TURN_END, rows[0].LandmarkKind)
	assert.Equal(t, agent.MessageCompletionError, rows[0].Completion)
	assert.Empty(t, sink.TurnLifecycle())
}

func TestSink_RefusedTurnEndsConcurrentChildCreation(t *testing.T) {
	t.Parallel()
	sink := &Sink{}

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for i := range 200 {
			_ = sink.ChildSink("child-" + strconv.Itoa(i))
		}
	}()
	go func() {
		defer wg.Done()
		for range 200 {
			_ = sink.RefusedTurnEnds()
		}
	}()
	wg.Wait()
}

func TestSinkUpdateSessionHandlePreservesLifetimeAndSpans(t *testing.T) {
	t.Parallel()

	sink := &Sink{}
	sink.UpdateSessionID("s1")
	sink.OpenSpan("span-1", "")
	captured := sink.CaptureMessage(agent.MessageContent{Original: []byte(`{"id":"c1"}`)}, agent.SpanInfo{})
	require.NotNil(t, captured.Publication)

	// Same-session resume-handle update keeps immutable session ID, lifetime, and open spans intact.
	sink.UpdateSessionHandle("/moved/s1.jsonl")
	assert.True(t, captured.Publication.Owner().IsCurrent(), "UpdateSessionHandle must preserve the current session lifetime")
	assert.Equal(t, "s1", sink.LastSessionID())
	assert.Equal(t, []string{"/moved/s1.jsonl"}, sink.ResumeHandles())
	assert.Equal(t, "/moved/s1.jsonl", sink.LastResumeHandle())
	require.NoError(t, sink.PersistMessage(leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT, agent.MessageContent{Original: []byte(`{"probe":"after-handle"}`)}, agent.SpanInfo{}))
	msgs := sink.Messages()
	require.Len(t, msgs, 1)
	assert.Equal(t, "s1", msgs[0].AgentSessionID)
	assert.Equal(t, []SpanOpen{{SpanID: "span-1"}}, msgs[0].SpansOpenAtPersist)

	// UpdateSessionID with a replacement ID starts a new lifetime and resets tracker without bumping ResetSpanCount.
	sink.UpdateSessionID("s2")
	assert.False(t, captured.Publication.Owner().IsCurrent())
	assert.Zero(t, sink.ResetSpanCount())
	require.NoError(t, sink.PersistMessage(leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT, agent.MessageContent{Original: []byte(`{"probe":"after-replace"}`)}, agent.SpanInfo{}))
	msgs = sink.Messages()
	require.Len(t, msgs, 2)
	assert.Empty(t, msgs[1].SpansOpenAtPersist)

	// AdoptNativeSession with the same ID starts a new lifetime and resets tracker without bumping ResetSpanCount.
	sink.OpenSpan("span-2", "")
	captured2 := sink.CaptureMessage(agent.MessageContent{Original: []byte(`{"id":"c2"}`)}, agent.SpanInfo{})
	sink.AdoptNativeSession("s2")
	assert.False(t, captured2.Publication.Owner().IsCurrent())
	assert.Zero(t, sink.ResetSpanCount())
	require.NoError(t, sink.PersistMessage(leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT, agent.MessageContent{Original: []byte(`{"probe":"after-adopt"}`)}, agent.SpanInfo{}))
	msgs = sink.Messages()
	require.Len(t, msgs, 3)
	assert.Empty(t, msgs[2].SpansOpenAtPersist)
}
