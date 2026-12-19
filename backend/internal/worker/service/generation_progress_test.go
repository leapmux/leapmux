package service

import (
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestGenerationProgressPublisherCoalescesGrowthAndClearsImmediately(t *testing.T) {
	t.Parallel()

	updates := make(chan map[string]interface{}, 2)
	publisher := newTestProgressPublisher(t, func(info map[string]interface{}) {
		updates <- info
	}, func() string { return "session" })
	t.Cleanup(publisher.close)

	publisher.report(agent.ModelTextProgress("model", "abcdefgh"))
	publisher.report(agent.ModelTextProgress("model", "ijklmnop"))

	select {
	case info := <-updates:
		assert.Equal(t, int64(4), info[contracts.SessionInfoKeyThinkingTokens])
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for the coalesced progress update")
	}

	publisher.report(agent.CompleteModelProgress("model"))
	select {
	case info := <-updates:
		assert.Equal(t, int64(0), info[contracts.SessionInfoKeyThinkingTokens])
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for the immediate progress clear")
	}
}

func TestGenerationProgressPublisherReplaysOnlyActiveValues(t *testing.T) {
	t.Parallel()

	publisher := newTestProgressPublisher(t, func(map[string]interface{}) {}, func() string { return "session" })
	t.Cleanup(publisher.close)
	publisher.report(agent.OutputTotalProgress("tool", 2048, true))

	info := publisher.snapshotInfo()
	require.NotNil(t, info)
	assert.Equal(t, int64(2048), info[contracts.SessionInfoKeyOutputBytes])
	assert.Equal(t, true, info[contracts.SessionInfoKeyOutputBytesMinimum])
}

func TestGenerationProgressPublisherSerializesAResetAfterAPendingSend(t *testing.T) {
	t.Parallel()

	positiveStarted := make(chan struct{})
	releasePositive := make(chan struct{})
	var releasePositiveOnce sync.Once
	finishPositive := func() { releasePositiveOnce.Do(func() { close(releasePositive) }) }
	defer finishPositive()
	zeroStarted := make(chan struct{})
	var positiveOnce sync.Once
	var zeroOnce sync.Once
	updates := make(chan int64, 2)
	publisher := newTestProgressPublisher(t, func(info map[string]interface{}) {
		raw, ok := info[contracts.SessionInfoKeyThinkingTokens]
		if !ok {
			return
		}
		value := raw.(int64)
		if value > 0 {
			positiveOnce.Do(func() { close(positiveStarted) })
			<-releasePositive
		} else {
			zeroOnce.Do(func() { close(zeroStarted) })
		}
		updates <- value
	}, func() string { return "session" })
	t.Cleanup(publisher.close)

	publisher.report(agent.ModelTextProgress("model", "abcdefgh"))
	select {
	case <-positiveStarted:
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for the positive send")
	}

	resetDone := make(chan struct{})
	go func() {
		publisher.report(agent.ResetProgress())
		close(resetDone)
	}()
	select {
	case <-resetDone:
	case <-time.After(30 * time.Second):
		finishPositive()
		t.Fatal("the reset did not enter the publisher queue")
	}
	select {
	case <-zeroStarted:
		t.Fatal("the reset passed a pending positive send")
	default:
	}
	finishPositive()

	select {
	case <-resetDone:
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for the reset")
	}
	assert.Equal(t, int64(2), <-updates)
	assert.Equal(t, int64(0), <-updates)
}

func TestGenerationProgressPublisherKeepsTailQueueSnapshotsSeparateFromLaterReports(t *testing.T) {
	t.Parallel()
	ctx := testutil.DeadlineContext(t)
	const agentID = "tail-queue-owner"
	svc, services := setupRootSink(t, agentID)
	sink := requireRootOutputSink(t, svc.Output, agentID)
	services.UpdateSessionID("session-a")
	publisher := sink.progress
	entered, release := make(chan struct{}), make(chan struct{})
	var releaseOnce sync.Once
	releaseCounter := func() { releaseOnce.Do(func() { close(release) }) }
	delivered := make(chan struct{})
	var enteredOnce, deliveredOnce sync.Once
	writer := &turnAdmissionWatchingWriter{testResponseWriter: &testResponseWriter{channelID: "tail-queue-wire"}}
	writer.onEvent = func(event *leapmuxv1.AgentEvent) {
		info, err := capturedTailSessionInfo(event)
		if !assert.NoError(t, err) {
			return
		}
		if value, present := info[contracts.SessionInfoKeyThinkingTokens]; present {
			var tokens int64
			if !assert.NoError(t, json.Unmarshal(value, &tokens)) {
				return
			}
			switch tokens {
			case 17:
				enteredOnce.Do(func() { close(entered); <-release })
			case 90:
				deliveredOnce.Do(func() { close(delivered) })
			}
		}
	}
	registerAgentWatch(svc, writer.channelID, agentID, writer)
	defer func() { releaseCounter(); publisher.close(); <-publisher.done }()
	services.ReportProgress(agent.NativeTokenProgress("model", 17))
	stopCapturedProgressTimers(publisher)
	publisher.flush()
	select {
	case <-entered:
	case <-ctx.Done():
		t.Fatal("the original counter did not reach its held sender")
	}
	first := services.CaptureMessage(agent.MessageContent{}, agent.SpanInfo{SpanID: "call"})
	first.Publication.ReportProgress(agent.OutputTailProgress("call", "original tail", false))
	stopCapturedProgressTimers(publisher)
	publisher.flushTails()
	publisher.mu.Lock()
	firstQueue := append([]progressEmission(nil), publisher.tailQueue...)
	publisher.mu.Unlock()
	require.Len(t, firstQueue, 1)
	assert.Same(t, first.Publication.Owner(), firstQueue[0].owner)
	firstPayload, err := json.Marshal(firstQueue[0].info)
	require.NoError(t, err)
	services.UpdateSessionID("session-b")
	second := services.CaptureMessage(agent.MessageContent{}, agent.SpanInfo{SpanID: "call"})
	second.Publication.ReportProgress(agent.OutputTailProgress("call", "replacement tail", true))
	stopCapturedProgressTimers(publisher)
	publisher.flushTails()
	publisher.mu.Lock()
	queue := append([]progressEmission(nil), publisher.tailQueue...)
	publisher.mu.Unlock()
	require.Len(t, queue, 2)
	assert.Same(t, first.Publication.Owner(), queue[0].owner)
	assert.Same(t, second.Publication.Owner(), queue[1].owner)
	assert.NotSame(t, queue[0].owner, queue[1].owner)
	for index, expected := range []struct {
		session string
		text    string
		clipped bool
	}{{"session-a", "original tail", false}, {"session-b", "replacement tail", true}} {
		tail := queue[index].info[contracts.SessionInfoKeyRunningTool].(map[string]interface{})
		assert.Equal(t, "call", tail[contracts.RunningToolFieldSpanId])
		assert.Equal(t, expected.session, tail[contracts.RunningToolFieldAgentSessionId])
		assert.Equal(t, expected.text, tail[contracts.RunningToolFieldOutputTail])
		assert.Equal(t, expected.clipped, tail[contracts.RunningToolFieldOutputTruncated])
	}
	laterPayload, err := json.Marshal(queue[0].info)
	require.NoError(t, err)
	assert.Equal(t, firstPayload, laterPayload, "a later report must preserve the original queued payload")
	services.ReportProgress(agent.NativeTokenProgress("model", 90))
	stopCapturedProgressTimers(publisher)
	publisher.flush()
	releaseCounter()
	select {
	case <-delivered:
	case <-ctx.Done():
		t.Fatal("the current counter did not follow the tail queue")
	}
	var tails []map[string]json.RawMessage
	for _, event := range decodeAgentEvents(writer.testResponseWriter) {
		info, err := capturedTailSessionInfo(event)
		require.NoError(t, err)
		if raw, present := info[contracts.SessionInfoKeyRunningTool]; present {
			var tail map[string]json.RawMessage
			require.NoError(t, json.Unmarshal(raw, &tail))
			tails = append(tails, tail)
		}
	}
	require.Len(t, tails, 1, "only the current queued tail may reach the actual watcher")
	assert.JSONEq(t, `"session-b"`, string(tails[0][contracts.RunningToolFieldAgentSessionId]))
	assert.JSONEq(t, `"replacement tail"`, string(tails[0][contracts.RunningToolFieldOutputTail]))
	assert.JSONEq(t, `true`, string(tails[0][contracts.RunningToolFieldOutputTruncated]))
}

func TestGenerationProgressPublisherIgnoresReportsAfterClose(t *testing.T) {
	t.Parallel()

	publisher := newTestProgressPublisher(t, func(map[string]interface{}) {
		t.Fatal("a closed publisher must not send")
	}, func() string { return "session" })
	publisher.close()
	publisher.report(agent.NativeTokenProgress("late-model", 42))

	publisher.mu.Lock()
	snapshot := publisher.counter.Snapshot()
	publisher.mu.Unlock()
	assert.Equal(t, agent.ProgressSnapshot{}, snapshot)
}

// The live output of a RUNNING tool reaches the browser on the span-keyed
// running_tool payload, throttled and capped. It is never a counter: two calls
// print at once, and each tail belongs to the one call that wrote it.
func TestGenerationProgressPublisherBroadcastsOneOutputTailPerSpan(t *testing.T) {
	t.Parallel()

	updates := make(chan map[string]interface{}, 4)
	publisher := newTestProgressPublisher(t, func(info map[string]interface{}) {
		updates <- info
	}, func() string { return "session-1" })
	publisher.tailInterval = time.Millisecond
	t.Cleanup(publisher.close)

	publisher.report(agent.OutputTailProgress("call-a", "first", false))
	publisher.report(agent.OutputTailProgress("call-a", "first\nsecond", false))
	publisher.report(agent.OutputTailProgress("call-b", "other", true))

	tails := map[string]map[string]interface{}{}
	for len(tails) < 2 {
		select {
		case info := <-updates:
			running, ok := info[contracts.SessionInfoKeyRunningTool].(map[string]interface{})
			require.True(t, ok, "the tail rides the running_tool key")
			tails[running[contracts.RunningToolFieldSpanId].(string)] = running
		case <-time.After(time.Second):
			t.Fatalf("timed out waiting for the tails; saw %d", len(tails))
		}
	}

	// The LATEST text for the span, not the first one it reported: the worker
	// coalesces inside the window, and the provider sends what it wants shown.
	assert.Equal(t, "first\nsecond", tails["call-a"][contracts.RunningToolFieldOutputTail])
	assert.Equal(t, false, tails["call-a"][contracts.RunningToolFieldOutputTruncated])
	assert.Equal(t, "session-1", tails["call-a"][contracts.RunningToolFieldAgentSessionId])
	assert.Equal(t, "other", tails["call-b"][contracts.RunningToolFieldOutputTail])
	assert.Equal(t, true, tails["call-b"][contracts.RunningToolFieldOutputTruncated])
}

// A tail must not revive an entry the browser dropped when the result landed.
//
// It asserts the STATE the completion leaves rather than the absence of a
// broadcast: a test that waited for a window to pass would pass for as long as
// the window outlives the assertion, whatever the code did.
func TestGenerationProgressPublisherForgetsATailWhenItsCallEnds(t *testing.T) {
	t.Parallel()

	publisher := newTestProgressPublisher(t, func(map[string]interface{}) {}, func() string { return "session-1" })
	t.Cleanup(publisher.close)

	publisher.report(agent.OutputTailProgress("call-a", "partial", false))
	publisher.report(agent.OutputTailProgress("call-b", "other", false))
	requirePublisherTailCount(t, publisher, 2)

	// The completion of one call leaves the other call's tail alone.
	publisher.report(agent.CompleteOutputProgress("call-a"))
	publisher.mu.Lock()
	_, stillThere := publisher.tails["call-a"]
	remaining := len(publisher.tails)
	publisher.mu.Unlock()
	assert.False(t, stillThere, "a finished call keeps no tail")
	assert.Equal(t, 1, remaining)

	// A whole-agent reset forgets every one of them.
	publisher.report(agent.ResetProgress())
	publisher.mu.Lock()
	empty := len(publisher.tails)
	publisher.mu.Unlock()
	assert.Equal(t, 0, empty)
}

// The operations that do NOT end a tool call keep its tail. A model operation is
// the case worth pinning: the two counters are independent, so a turn that finished
// thinking can still run the command whose output the reader watches.
func TestGenerationProgressPublisherKeepsATailAcrossEveryOperationThatDoesNotEndTheCall(t *testing.T) {
	t.Parallel()

	for _, update := range []agent.ProgressUpdate{
		agent.ModelTextProgress("call-a", "thinking"),
		agent.OutputDeltaProgress("call-a", 12),
		agent.OutputTotalProgress("call-a", 40, false),
		agent.CompleteModelProgress("call-a"),
		agent.ResetModelProgress(),
		// A tail for a DIFFERENT call ends nothing at all.
		agent.OutputTailProgress("call-b", "other", false),
	} {
		publisher := newTestProgressPublisher(t, func(map[string]interface{}) {}, func() string { return "session-1" })
		publisher.report(agent.OutputTailProgress("call-a", "partial", false))
		publisher.report(update)
		publisher.mu.Lock()
		entry, present := publisher.tails["call-a"]
		publisher.mu.Unlock()
		require.True(t, present, "operation %v must keep the tail of a call it did not end", update.Operation)
		assert.Equal(t, "partial", entry.text)
		publisher.close()
	}
}

// The cap keeps the LAST bytes, because that is what a reader watches, and it
// cuts at a rune boundary so no replacement character reaches the browser.
func TestClipOutputTailKeepsTheEndAtARuneBoundary(t *testing.T) {
	t.Parallel()

	short := "already short"
	text, clipped := clipOutputTail(short)
	assert.Equal(t, short, text)
	assert.False(t, clipped)

	long := strings.Repeat("가", runningToolTailBytes) // three bytes each
	text, clipped = clipOutputTail(long)
	assert.True(t, clipped)
	assert.LessOrEqual(t, len(text), runningToolTailBytes)
	assert.True(t, utf8.ValidString(text), "the cut must land on a rune boundary")
	assert.True(t, strings.HasSuffix(long, text), "the cap keeps the end, never the start")
}

func requirePublisherTailCount(t require.TestingT, publisher *generationProgressPublisher, expected int) {
	publisher.mu.Lock()
	count := len(publisher.tails)
	publisher.mu.Unlock()
	require.Equal(t, expected, count)
}

func TestPublisherTailAssertionReleasesItsLockOnFailure(t *testing.T) {
	t.Parallel()
	publisher := newTestProgressPublisher(t, func(map[string]interface{}) {}, func() string { return "session" })
	recorder := &fatalAssertionRecorder{}
	done := make(chan struct{})
	returned := false
	go func() { defer close(done); requirePublisherTailCount(recorder, publisher, 1); returned = true }()
	<-done
	acquired := publisher.mu.TryLock()
	// Reclaim the lock even when the old assertion abandoned it.
	publisher.mu.Unlock()
	assert.True(t, acquired, "a fatal assertion must release the publisher mutex before cleanup")
	assert.False(t, returned)
	require.NotEmpty(t, recorder.messages)
}

func TestGenerationProgressTailSnapshotsSortedAndClosedSafe(t *testing.T) {
	t.Parallel()

	currentSession := "s2"
	publisher := newTestProgressPublisher(t, func(map[string]interface{}) {}, func() string { return currentSession })
	t.Cleanup(publisher.close)

	publisher.report(agent.OutputTailProgress("b", "tail-s2-b", true))
	currentSession = "s1"
	publisher.report(agent.OutputTailProgress("c", "tail-s1-c", false))
	publisher.report(agent.OutputTailProgress("a", "tail-s1-a", false))

	snapshots := publisher.tailSnapshots()
	require.Len(t, snapshots, 3)
	assert.Equal(t, "s1", snapshots[0][contracts.RunningToolFieldAgentSessionId])
	assert.Equal(t, "a", snapshots[0][contracts.RunningToolFieldSpanId])
	assert.Equal(t, "tail-s1-a", snapshots[0][contracts.RunningToolFieldOutputTail])
	assert.Equal(t, false, snapshots[0][contracts.RunningToolFieldOutputTruncated])

	assert.Equal(t, "s1", snapshots[1][contracts.RunningToolFieldAgentSessionId])
	assert.Equal(t, "c", snapshots[1][contracts.RunningToolFieldSpanId])

	assert.Equal(t, "s2", snapshots[2][contracts.RunningToolFieldAgentSessionId])
	assert.Equal(t, "b", snapshots[2][contracts.RunningToolFieldSpanId])
	assert.Equal(t, true, snapshots[2][contracts.RunningToolFieldOutputTruncated])

	publisher.close()
	assert.Nil(t, publisher.tailSnapshots(), "a closed publisher must return nil tail snapshots")
}

func TestGenerationProgressResetEmitsRunningToolNull(t *testing.T) {
	t.Parallel()

	updates := make(chan map[string]interface{}, 8)
	publisher := newTestProgressPublisher(t, func(info map[string]interface{}) {
		updates <- info
	}, func() string { return "session-1" })
	t.Cleanup(publisher.close)

	// Reset with zero aggregate counters still emits {running_tool: nil} and drops tails.
	publisher.report(agent.OutputTailProgress("span-1", "running output", false))
	publisher.report(agent.ResetProgress())

	select {
	case info := <-updates:
		val, present := info[contracts.SessionInfoKeyRunningTool]
		require.True(t, present, "ProgressReset must emit running_tool: null even when counters did not change")
		assert.Nil(t, val)
	case <-time.After(30 * time.Second):
		t.Fatal("timed out waiting for running_tool: null emission")
	}
	assert.Nil(t, publisher.tailSnapshots())
	assert.Nil(t, publisher.snapshotInfo(), "snapshotInfo must not retain running_tool: null")

	// Subsequent model text progress emits after the reset.
	publisher.report(agent.ModelTextProgress("model", "abcdefgh"))
	select {
	case info := <-updates:
		assert.Equal(t, int64(2), info[contracts.SessionInfoKeyThinkingTokens])
	case <-time.After(30 * time.Second):
		t.Fatal("timed out waiting for post-reset model progress")
	}
}

func TestLiveModelPreviewFollowsScopeAndReset(t *testing.T) {
	t.Parallel()
	publisher := newTestProgressPublisher(t, func(map[string]any) {}, func() string { return "session" })
	t.Cleanup(publisher.close)
	const reason = contracts.SessionInfoKeyLiveReasoning
	const answer = contracts.SessionInfoKeyLiveAnswer
	publisher.report(agent.ModelTextProgress("tool", "private argument"))
	assert.NotContains(t, publisher.snapshotInfo(), answer)
	publisher.report(agent.VisibleModelProgress("a", "가", agent.AssembledMessageKindReasoning))
	first := publisher.snapshotInfo()
	require.Equal(t, "가", first[reason])
	publisher.report(agent.VisibleModelProgress("a", "나", agent.AssembledMessageKindReasoning))
	assert.Equal(t, "가나", publisher.snapshotInfo()[reason])
	assert.Equal(t, "가", first[reason])
	publisher.report(agent.VisibleModelProgress("b", "answer", agent.AssembledMessageKindText))
	publisher.report(agent.ResetModelProgressPreservingScopes([]string{"a"}))
	assert.NotContains(t, publisher.snapshotInfo(), answer)
	assert.Equal(t, "가나", publisher.snapshotInfo()[reason])
	publisher.report(agent.VisibleModelProgress("next", "other", agent.AssembledMessageKindReasoning))
	publisher.report(agent.CompleteModelProgress("a"))
	assert.Equal(t, "other", publisher.snapshotInfo()[reason])
	publisher.report(agent.ResetModelScopeProgress("next"))
	assert.NotContains(t, publisher.snapshotInfo(), reason)
	publisher.report(agent.VisibleModelProgress("large", strings.Repeat("안", previewBytes), agent.AssembledMessageKindText))
	tail := publisher.snapshotInfo()[answer].(string)
	assert.True(t, utf8.ValidString(tail))
	assert.True(t, strings.HasPrefix(tail, "…"))
	assert.LessOrEqual(t, len(tail), previewBytes+len("…"))
	publisher.report(agent.ResetProgress())
	assert.NotContains(t, publisher.snapshotInfo(), answer)
}

func TestPlanProgressIsVisibleUntilTheDurableItem(t *testing.T) {
	t.Parallel()
	publisher := newTestProgressPublisher(t, func(map[string]any) {}, func() string { return "session" })
	t.Cleanup(publisher.close)
	publisher.report(agent.VisibleModelProgress("plan", "Plan step", agent.AssembledMessageKindPlan))
	assert.Equal(t, "Plan step", publisher.snapshotInfo()[contracts.SessionInfoKeyLiveAnswer])
	publisher.report(agent.CompleteModelProgress("plan"))
	assert.NotContains(t, publisher.snapshotInfo(), contracts.SessionInfoKeyLiveAnswer)
}
