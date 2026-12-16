package service

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/msgcodec"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/bgtask"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/leapmux/leapmux/internal/worker/todoevents"
)

func TestKeyedTodoReplaySurvivesRemovalOfItsCanonicalTask(t *testing.T) {
	t.Parallel()
	svc, sink, ownerID, _ := setupBgTaskTestWithService(t)
	sink.UpdateSessionID("native-session")
	createUse := []byte(`{"type":"assistant","message":{"content":[{"type":"tool_use","name":"TaskCreate","input":{"subject":"Read the source"}}]}}`)
	createResult := []byte(`{"type":"user","message":{"content":[]},"tool_use_result":{"task":{"id":"1","subject":"Read the source"}}}`)
	updateUse := []byte(`{"type":"assistant","message":{"content":[{"type":"tool_use","name":"TaskUpdate","input":{"taskId":"1","status":"in_progress"}}]}}`)
	updateResult := []byte(`{"type":"user","message":{"content":[]},"tool_use_result":{"success":true,"taskId":"1","updatedFields":["status"],"statusChange":{"from":"pending","to":"in_progress"}}}`)
	for _, row := range []struct {
		source          leapmuxv1.MessageSource
		content         []byte
		span, tool, key string
	}{
		{leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT, createUse, "create", "TaskCreate", ""},
		{leapmuxv1.MessageSource_MESSAGE_SOURCE_USER, createResult, "create", "TaskCreate", ""},
		{leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT, updateUse, "update", "TaskUpdate", ""},
		{leapmuxv1.MessageSource_MESSAGE_SOURCE_USER, updateResult, "update", "TaskUpdate", "native-update"},
	} {
		require.NoError(t, sink.PersistMessage(row.source, agent.MessageContent{Original: row.content, IdempotencyKey: row.key}, agent.SpanInfo{SpanID: row.span, SpanType: row.tool}))
	}
	_, changed, err := svc.Output.applyTodoEvent(ownerID, todoevents.Event{Kind: todoevents.KindSnapshot})
	require.NoError(t, err)
	require.True(t, changed)
	span := agent.SpanInfo{SpanID: "update", SpanType: "TaskUpdate"}
	replay := agent.MessageContent{Original: updateResult, AgentSessionID: "native-session", IdempotencyKey: "native-update"}
	require.NoError(t, sink.PersistMessage(leapmuxv1.MessageSource_MESSAGE_SOURCE_USER, replay, span), "an immutable replay cannot require a removed task")
	rows, err := svc.Queries.ListAllMessagesByAgentID(context.Background(), db.ListAllMessagesByAgentIDParams{AgentID: ownerID})
	require.NoError(t, err)
	assert.Len(t, rows, 4)
	for _, content := range []agent.MessageContent{
		{Original: updateResult, AgentSessionID: "native-session"},
		{Original: updateResult, AgentSessionID: "native-session", IdempotencyKey: "another-record"},
	} {
		require.ErrorContains(t, sink.PersistMessage(leapmuxv1.MessageSource_MESSAGE_SOURCE_USER, content, span), "unknown task")
	}
	writer := &testResponseWriter{channelID: "historical-keyed-todo"}
	registerAgentWatch(svc, writer.channelID, ownerID, writer)
	var turnEnds atomic.Int32
	prevTurnEnd := svc.Output.onAgentTurnEnd
	svc.Output.onAgentTurnEnd = func(agentID string) {
		if agentID == ownerID {
			turnEnds.Add(1)
		}
		if prevTurnEnd != nil {
			prevTurnEnd(agentID)
		}
	}
	sink.ReportProgress(agent.NativeTokenProgress("current-model", 17))
	sink.ReportProgress(agent.OutputDeltaProgress("current-tool", 8))
	before := requireRootOutputSink(t, svc.Output, ownerID).progress.snapshotInfo()
	historical := agent.MessageContent{Original: updateResult, AgentSessionID: "another-session", IdempotencyKey: "native-update"}
	require.NoError(t, agent.NewModelProgressResetSink(sink).PersistMessage(leapmuxv1.MessageSource_MESSAGE_SOURCE_USER, historical, span))
	rows, err = svc.Queries.ListAllMessagesByAgentID(t.Context(), db.ListAllMessagesByAgentIDParams{AgentID: ownerID})
	require.NoError(t, err)
	require.Len(t, rows, 5)
	stored := rows[4]
	assert.Equal(t, historical.AgentSessionID, stored.AgentSessionID)
	assert.Equal(t, historical.IdempotencyKey, stored.IdempotencyKey)
	assert.True(t, stored.TranscriptOnly)
	content, err := msgcodec.Decompress(stored.Content, stored.ContentCompression)
	require.NoError(t, err)
	assert.Equal(t, historical.Original, content)
	todos, err := svc.Output.LoadTodos(t.Context(), ownerID)
	require.NoError(t, err)
	assert.Empty(t, todos)
	after := requireRootOutputSink(t, svc.Output, ownerID).progress.snapshotInfo()
	assert.Equal(t, before[contracts.SessionInfoKeyThinkingTokens], after[contracts.SessionInfoKeyThinkingTokens])
	assert.Equal(t, before[contracts.SessionInfoKeyOutputBytes], after[contracts.SessionInfoKeyOutputBytes])
	assert.Zero(t, turnEnds.Load())
	for _, stream := range writer.streamsSnapshot() {
		event := decodeWatchAgentEvent(t, stream)
		assert.Nil(t, event.GetTodosChanged())
		if message := event.GetAgentMessage(); message != nil {
			assert.Equal(t, stored.ID, message.Id)
			assert.True(t, message.TranscriptOnly)
		}
	}
}

func TestProviderMessageKeyPreservesOneImmutableRecordAcrossReplay(t *testing.T) {
	t.Parallel()
	svc, sink, ownerID, _ := setupBgTaskTestWithService(t)
	writer := &agentMessageCapturingWriter{channelID: "native-replay-watch"}
	registerAgentWatch(svc, writer.channelID, ownerID, writer)
	sink.UpdateSessionID("native-session")
	content := agent.MessageContent{Original: []byte(`{"type":"assistant","message":{"content":[{"type":"text","text":"Complete native bytes"}]}}`), IdempotencyKey: "native-message:content"}
	for range 2 {
		require.NoError(t, sink.PersistMessage(leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT, content, agent.SpanInfo{}))
	}
	rows, err := svc.Queries.ListMessagesByAgentID(context.Background(), db.ListMessagesByAgentIDParams{AgentID: ownerID, Limit: 10})
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, "native-message:content", rows[0].IdempotencyKey)
	assert.Equal(t, "native-session", rows[0].AgentSessionID)
	assert.Equal(t, int64(1), rows[0].Seq)
	require.Len(t, writer.snapshot(), 1)
	assert.Equal(t, rows[0].ID, writer.snapshot()[0].GetId())
}

func TestKeyedNativeTurnEndReplayBroadcastsOnce(t *testing.T) {
	t.Parallel()
	svc, sink, ownerID, _ := setupBgTaskTestWithService(t)
	rec := startPrivateEventRecorder(t, svc, leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_AGENTS)
	var turns atomic.Int32
	prevTurnEnd := svc.Output.onAgentTurnEnd
	svc.Output.onAgentTurnEnd = func(agentID string) {
		if agentID == ownerID {
			turns.Add(1)
		}
		if prevTurnEnd != nil {
			prevTurnEnd(agentID)
		}
	}
	writer := &testResponseWriter{channelID: "native-turn-replay"}
	registerAgentWatch(svc, writer.channelID, ownerID, writer)
	sink.UpdateSessionID("native-session")
	content := agent.MessageContent{Original: []byte(`{"type":"result","subtype":"success","num_turns":1}`), IdempotencyKey: "native-turn:17"}
	for range 2 {
		require.NoError(t, sink.PersistTurnEnd(content, agent.SpanInfo{}))
	}
	assert.Equal(t, int32(1), turns.Load())
	testutil.AssertEventually(t, func() bool {
		return countLiveTurnEnds(rec, ownerID) == 1
	}, "expected exactly one AgentTurnEnd live command")
	rows, err := svc.Queries.ListAllMessagesByAgentID(context.Background(), db.ListAllMessagesByAgentIDParams{AgentID: ownerID})
	require.NoError(t, err)
	assert.Len(t, rows, 1)
}

func TestConcurrentKeyedNativeTurnEndReplayPublishesAfterOneMessage(t *testing.T) {
	t.Parallel()
	svc, sink, ownerID, _ := setupBgTaskTestWithService(t)
	rec := startPrivateEventRecorder(t, svc, leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_AGENTS)
	writer := &testResponseWriter{channelID: "native-concurrent-turn-replay"}
	registerAgentWatch(svc, writer.channelID, ownerID, writer)
	var turnCount atomic.Int32
	prevTurnEnd := svc.Output.onAgentTurnEnd
	svc.Output.onAgentTurnEnd = func(agentID string) {
		if agentID == ownerID {
			var messagesSeen int
			for _, stream := range writer.streamsSnapshot() {
				if decodeWatchAgentEvent(t, stream).GetAgentMessage() != nil {
					messagesSeen++
				}
			}
			assert.Equal(t, 1, messagesSeen, "the completion event must follow the persisted message")
			turnCount.Add(1)
		}
		if prevTurnEnd != nil {
			prevTurnEnd(agentID)
		}
	}
	sink.UpdateSessionID("native-session")
	content := agent.MessageContent{Original: []byte(`{"type":"result","subtype":"success","num_turns":1}`), IdempotencyKey: "native-turn:0"}
	var group sync.WaitGroup
	for range 16 {
		group.Go(func() { assert.NoError(t, sink.PersistTurnEnd(content, agent.SpanInfo{})) })
	}
	group.Wait()
	var messageCount int
	for _, stream := range writer.streamsSnapshot() {
		if decodeWatchAgentEvent(t, stream).GetAgentMessage() != nil {
			messageCount++
		}
	}
	assert.Equal(t, 1, messageCount)
	assert.Equal(t, int32(1), turnCount.Load())
	testutil.AssertEventually(t, func() bool {
		return countLiveTurnEnds(rec, ownerID) == 1
	}, "expected exactly one AgentTurnEnd live command")
}

func TestKeyedChildTurnEndReplayKeepsTheNativeResultAndOneCompletion(t *testing.T) {
	t.Parallel()
	svc, root := setupRootSink(t, "root-1")
	childID, err := root.EnsureChildAgent(agent.ChildAgentSpec{
		RegistryRole:     bgtask.RoleChildTask,
		ProviderChildKey: "native-child", SpawnSpanID: "spawn", Title: "Read the source"})
	require.NoError(t, err)
	child := root.ChildSink(childID)
	child.UpdateSessionID("native-child-session")
	rec := startPrivateEventRecorder(t, svc, leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_AGENTS)
	var turns atomic.Int32
	prevTurnEnd := svc.Output.onAgentTurnEnd
	svc.Output.onAgentTurnEnd = func(agentID string) {
		if agentID == childID {
			turns.Add(1)
		}
		if prevTurnEnd != nil {
			prevTurnEnd(agentID)
		}
	}
	writer := &testResponseWriter{channelID: "native-child-turn-replay"}
	registerAgentWatch(svc, writer.channelID, childID, writer)
	require.NoError(t, root.CloseBackgroundTask("native-child", bgtask.StatusSucceeded))
	content := agent.MessageContent{Original: []byte(`{"type":"result","duration_ms":12}`), IdempotencyKey: "native-turn:1"}
	for range 2 {
		require.NoError(t, child.PersistTurnEnd(content, agent.SpanInfo{}))
	}
	messages := transcriptMessages(t, svc, childID)
	require.Len(t, messages, 1)
	assert.Equal(t, "result", messages[0]["type"])
	assert.Equal(t, float64(12), messages[0]["duration_ms"])
	assert.Equal(t, int32(1), turns.Load())
	testutil.AssertEventually(t, func() bool {
		return countLiveTurnEnds(rec, childID) == 1
	}, "expected exactly one AgentTurnEnd live command for child")
	stored, err := svc.Queries.HasAgentTurnEnd(t.Context(), db.HasAgentTurnEndParams{AgentID: childID, AgentSessionID: "native-child-session", IdempotencyKey: content.IdempotencyKey})
	require.NoError(t, err)
	assert.True(t, stored, "the native completion retains its independent replay receipt")
}

func TestKeyedNativeTurnEndReplaySurvivesSinkReplacementAndKeepsSessionsSeparate(t *testing.T) {
	t.Parallel()
	svc, sink, ownerID, _ := setupBgTaskTestWithService(t)
	ctx, cancel := context.WithCancel(testutil.WallClockContext(t))
	defer cancel()
	sink.UpdateSessionID("native-session-a")
	rec := startPrivateEventRecorder(t, svc, leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_AGENTS)
	gitRefreshEntered, releaseGitRefresh := make(chan struct{}), make(chan struct{})
	var held atomic.Bool
	var completions atomic.Int32
	finish := sync.OnceFunc(func() { close(releaseGitRefresh) })
	defer func() { finish(); svc.Output.WaitActivityRefreshes() }()
	prevTurnEnd := svc.Output.onAgentTurnEnd
	svc.Output.onAgentTurnEnd = func(agentID string) {
		if agentID == ownerID {
			completions.Add(1)
		}
		if prevTurnEnd != nil {
			prevTurnEnd(agentID)
		}
	}
	prevGitRefresh := svc.Output.onGitRefresh
	svc.Output.onGitRefresh = func(workingDir string) {
		if held.CompareAndSwap(false, true) {
			close(gitRefreshEntered)
			<-releaseGitRefresh
		}
		if prevGitRefresh != nil {
			prevGitRefresh(workingDir)
		}
	}
	writer := &testResponseWriter{channelID: "native-durable-turn-replay"}
	registerAgentWatch(svc, writer.channelID, ownerID, writer)
	content := agent.MessageContent{Original: []byte(`{"type":"result"}`), AgentSessionID: "native-session-a", IdempotencyKey: "native-turn:0"}
	require.NoError(t, sink.PersistTurnEnd(content, agent.SpanInfo{}))
	select {
	case <-gitRefreshEntered:
	case <-ctx.Done():
		t.Fatal("the background Git refresh did not start")
	}
	replacement := newTestRootOutputSink(t, svc.Output, ownerID, leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE)
	require.NoError(t, replacement.PersistTurnEnd(content, agent.SpanInfo{}))
	content.AgentSessionID = "native-session-b"
	replacement.UpdateSessionID(content.AgentSessionID)
	require.NoError(t, replacement.PersistTurnEnd(content, agent.SpanInfo{}))
	rows, err := svc.Queries.ListAllMessagesByAgentID(t.Context(), db.ListAllMessagesByAgentIDParams{AgentID: ownerID})
	require.NoError(t, err)
	require.Len(t, rows, 2, "both sessions persist while the background Git refresh remains held")
	finish()
	svc.Output.WaitActivityRefreshes()
	assert.Equal(t, int32(2), completions.Load())
	testutil.AssertEventually(t, func() bool {
		return countLiveTurnEnds(rec, ownerID) == 2
	}, "expected two AgentTurnEnd live commands across both sessions")
}

func TestFailedNativeTurnEndClaimPublishesNoCompletionAndAcceptsTheNextValidAttempt(t *testing.T) {
	t.Parallel()
	svc, sink, ownerID, _ := setupBgTaskTestWithService(t)
	rec := startPrivateEventRecorder(t, svc, leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_AGENTS)
	var turns atomic.Int32
	prevTurnEnd := svc.Output.onAgentTurnEnd
	svc.Output.onAgentTurnEnd = func(agentID string) {
		if agentID == ownerID {
			turns.Add(1)
		}
		if prevTurnEnd != nil {
			prevTurnEnd(agentID)
		}
	}
	writer := &testResponseWriter{channelID: "native-failed-turn-claim"}
	registerAgentWatch(svc, writer.channelID, ownerID, writer)
	sink.UpdateSessionID("native")
	_, err := svc.Output.db.ExecContext(t.Context(), `CREATE TRIGGER refuse_native_turn_end BEFORE INSERT ON agent_turn_ends BEGIN SELECT RAISE(FAIL, 'the store refused the native completion'); END`)
	require.NoError(t, err)
	content := agent.MessageContent{Original: []byte(`{"type":"result"}`), AgentSessionID: "native", IdempotencyKey: "native-turn:0"}
	require.ErrorContains(t, sink.PersistTurnEnd(content, agent.SpanInfo{}), "claim native turn completion")
	assert.Zero(t, turns.Load())
	_, err = svc.Output.db.ExecContext(t.Context(), "DROP TRIGGER refuse_native_turn_end")
	require.NoError(t, err)
	require.NoError(t, sink.PersistTurnEnd(content, agent.SpanInfo{}))
	assert.Equal(t, int32(1), turns.Load())
	testutil.AssertEventually(t, func() bool {
		return countLiveTurnEnds(rec, ownerID) == 1
	}, "expected one AgentTurnEnd live command after retry")
	rows, err := svc.Queries.ListAllMessagesByAgentID(t.Context(), db.ListAllMessagesByAgentIDParams{AgentID: ownerID})
	require.NoError(t, err)
	assert.Len(t, rows, 1)
}

func countLiveTurnEnds(rec *privateEventRecorder, agentID string) int {
	var count int
	for _, evt := range rec.snapshot() {
		if te := evt.GetCommand().GetAgentTurnEnd(); te != nil && te.GetAgentId() == agentID {
			count++
		}
	}
	return count
}

func TestProviderMessageReplayDoesNotSplitAnAdjacentNotificationThread(t *testing.T) {
	t.Parallel()
	svc, sink, ownerID, _ := setupBgTaskTestWithService(t)
	sink.UpdateSessionID("native-session")
	content := agent.MessageContent{Original: []byte(`{"type":"assistant"}`), IdempotencyKey: "native-record"}
	require.NoError(t, sink.PersistMessage(leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT, content, agent.SpanInfo{}))
	_, err := sink.PersistNotification(leapmuxv1.MessageSource_MESSAGE_SOURCE_LEAPMUX, agent.MessageContent{Original: []byte(`{"type":"context_cleared"}`)})
	require.NoError(t, err)
	require.NoError(t, sink.PersistMessage(leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT, content, agent.SpanInfo{}))
	_, err = sink.PersistNotification(leapmuxv1.MessageSource_MESSAGE_SOURCE_LEAPMUX, agent.MessageContent{Original: []byte(`{"type":"interrupted"}`)})
	require.NoError(t, err)
	rows, err := svc.Queries.ListAllMessagesByAgentID(context.Background(), db.ListAllMessagesByAgentIDParams{AgentID: ownerID})
	require.NoError(t, err)
	assert.Len(t, rows, 2, "a replay cannot end the current notification thread")
}

func TestProviderMessageKeyKeepsNativePartsAndSessionsSeparate(t *testing.T) {
	t.Parallel()
	svc, sink, ownerID, _ := setupBgTaskTestWithService(t)
	for _, session := range []string{"native-session-a", "native-session-b"} {
		sink.UpdateSessionID(session)
		for _, key := range []string{"native-message:content", "native-message:thought:0"} {
			require.NoError(t, sink.PersistMessage(leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT, agent.MessageContent{Original: []byte(`{"type":"assistant"}`), IdempotencyKey: key}, agent.SpanInfo{}))
		}
	}
	rows, err := svc.Queries.ListMessagesByAgentID(context.Background(), db.ListMessagesByAgentIDParams{AgentID: ownerID, Limit: 10})
	require.NoError(t, err)
	assert.Len(t, rows, 4)
}

func TestEmptyProviderMessageKeyPreservesRepeatedConversationRows(t *testing.T) {
	t.Parallel()
	svc, sink, ownerID, _ := setupBgTaskTestWithService(t)
	for range 2 {
		require.NoError(t, sink.PersistMessage(leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT, agent.MessageContent{Original: []byte(`{"type":"assistant"}`)}, agent.SpanInfo{}))
	}
	rows, err := svc.Queries.ListMessagesByAgentID(context.Background(), db.ListMessagesByAgentIDParams{AgentID: ownerID, Limit: 10})
	require.NoError(t, err)
	assert.Len(t, rows, 2)
}

func TestConcurrentProviderMessageReplayPersistsOneRecord(t *testing.T) {
	t.Parallel()
	svc, sink, ownerID, _ := setupBgTaskTestWithService(t)
	sink.UpdateSessionID("native-session")
	var group sync.WaitGroup
	failures := make(chan error, 8)
	for range 8 {
		group.Go(func() {
			failures <- sink.PersistMessage(leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT, agent.MessageContent{Original: []byte(`{"type":"assistant"}`), IdempotencyKey: "native-record"}, agent.SpanInfo{})
		})
	}
	group.Wait()
	close(failures)
	for err := range failures {
		require.NoError(t, err)
	}
	rows, err := svc.Queries.ListMessagesByAgentID(context.Background(), db.ListMessagesByAgentIDParams{AgentID: ownerID, Limit: 10})
	require.NoError(t, err)
	assert.Len(t, rows, 1)
}
