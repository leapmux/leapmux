package service

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"maps"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/leapmux/leapmux/internal/util/testutil"

	"github.com/leapmux/leapmux/generated/contracts"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/util/sqltime"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/bgtask"
	"github.com/leapmux/leapmux/internal/worker/channel"
	"github.com/leapmux/leapmux/internal/worker/inputqueue"
	"github.com/leapmux/leapmux/internal/worker/terminal"

	db "github.com/leapmux/leapmux/internal/worker/generated/db"
)

func lastWatchUpdateAck(t *testing.T, w *testResponseWriter) *leapmuxv1.WatchUpdateAck {
	t.Helper()
	var last *leapmuxv1.WatchUpdateAck
	for _, s := range w.streamsSnapshot() {
		if s.GetError() != nil {
			continue
		}
		var resp leapmuxv1.WatchEventsResponse
		if err := proto.Unmarshal(s.GetPayload(), &resp); err != nil {
			continue
		}
		if ack := resp.GetUpdateAck(); ack != nil {
			last = ack
		}
	}
	return last
}

func TestMessageSupplementProjectionReplayRejectsShadowedPrivateState(t *testing.T) {
	t.Parallel()
	svc, dispatcher, base := setupTestService(t)
	agentID, _, _ := createShadowedPrivateProjectionRow(t, svc)
	type failureObservation struct {
		watches    map[string]watchEntry
		liveFrames int
	}
	observed := make(chan failureObservation, 1)
	writer := &replayIdentityWriter{testResponseWriter: base, onSend: func(message *leapmuxv1.InnerStreamMessage) {
		if message.GetError() == nil {
			return
		}
		watches := svc.Watchers.AgentWatchesForChannel(base.ChannelID())
		before := len(base.streamsSnapshot())
		svc.Watchers.BroadcastAgentEvent(agentID, testAgentEvent(agentID))
		observed <- failureObservation{watches: watches, liveFrames: len(base.streamsSnapshot()) - before}
	}}
	openReplayIdentityWatch(t, dispatcher, replayIdentityRequest(1, 9, agentID, 0), writer)
	require.Eventually(t, func() bool { return streamEndedWithError(base) || countCatchUpCompletes(base) > 0 }, 30*time.Second, time.Millisecond)
	select {
	case observation := <-observed:
		assert.Empty(t, observation.watches, "the error must retire registrations before it becomes observable")
		assert.Zero(t, observation.liveFrames, "a new live broadcast cannot follow the fatal replay error")
	case <-time.After(30 * time.Second):
		t.Fatal("the replay did not report its failure observation")
	}
	assert.True(t, streamEndedWithError(base))
	assert.Zero(t, countCatchUpCompletes(base), "corruption cannot complete a successful replay")
	for _, stream := range base.streamsSnapshot() {
		if stream.GetError() != nil {
			assert.Equal(t, int32(codes.Internal), stream.GetError().GetCode())
			continue
		}
		var response leapmuxv1.WatchEventsResponse
		require.NoError(t, proto.Unmarshal(stream.GetPayload(), &response))
		event := response.GetAgentEvent()
		if event == nil {
			continue
		}
		if message := event.GetAgentMessage(); message != nil {
			assert.NotEqual(t, "shadowed-private-row", message.Id)
			assert.Empty(t, message.SupplementalContent)
		}
	}
	assert.Empty(t, svc.Watchers.AgentWatchesForChannel(base.ChannelID()))
}

func streamEndedWithError(w *testResponseWriter) bool {
	for _, s := range w.streamsSnapshot() {
		if s.GetError() != nil {
			return true
		}
	}
	return false
}

func waitWatchUpdateAck(t *testing.T, w *testResponseWriter) *leapmuxv1.WatchUpdateAck {
	t.Helper()
	var ack *leapmuxv1.WatchUpdateAck
	require.Eventually(t, func() bool {
		ack = lastWatchUpdateAck(t, w)
		return ack != nil
	}, time.Second, 10*time.Millisecond)
	return ack
}

func waitWatchUpdateAckWhere(t *testing.T, w *testResponseWriter, pred func(*leapmuxv1.WatchUpdateAck) bool) *leapmuxv1.WatchUpdateAck {
	t.Helper()
	var ack *leapmuxv1.WatchUpdateAck
	require.Eventually(t, func() bool {
		ack = lastWatchUpdateAck(t, w)
		return ack != nil && pred(ack)
	}, time.Second, 10*time.Millisecond)
	return ack
}

func waitAgentWatchCount(t *testing.T, svc *Service, agentID string, want int) {
	t.Helper()
	require.Eventually(t, func() bool {
		return svc.Watchers.agents.count(agentID) == want
	}, time.Second, 10*time.Millisecond)
}

// waitAgentWatchLive / waitTerminalWatchLive are the waitXWatchCount pair for a
// caller that is NOT the test goroutine: the close-during-startup tests
// subscribe from inside startAgentFn / startTerminalFn. assert rather than
// require, because FailNow off the test goroutine is undefined.
//
// They are load-bearing rather than defensive. handleWatchEvents returns once
// the request is SUBMITTED and the session goroutine registers the watch
// afterwards, so a test that subscribes and then triggers a broadcast can miss
// it entirely -- and a test whose assertion is "this event must NEVER arrive"
// would then pass without having observed anything at all.
func waitAgentWatchLive(t *testing.T, svc *Service, agentID string) {
	t.Helper()
	assert.Eventually(t, func() bool {
		return svc.Watchers.agents.count(agentID) == 1
	}, time.Second, 10*time.Millisecond,
		"agent watch never registered; the broadcast assertions cannot mean anything")
}

func waitTerminalWatchLive(t *testing.T, svc *Service, termID string) {
	t.Helper()
	assert.Eventually(t, func() bool {
		return svc.Watchers.terminals.count(termID) == 1
	}, time.Second, 10*time.Millisecond,
		"terminal watch never registered; the broadcast assertions cannot mean anything")
}

func waitTerminalWatchCount(t *testing.T, svc *Service, termID string, want int) {
	t.Helper()
	require.Eventually(t, func() bool {
		return svc.Watchers.terminals.count(termID) == want
	}, time.Second, 10*time.Millisecond)
}

// waitStreamEnded blocks until the handler sends its End frame.
//
// The generous limit is a backstop against a hung handler, not the mechanism:
// the channel wakes the test the instant the frame lands. A short real-time
// budget here measures the CI runner's load, and a loaded Windows runner needs
// more than a second to schedule the session goroutine.
func waitStreamEnded(t *testing.T, w *testResponseWriter) {
	t.Helper()
	select {
	case <-w.streamEndSignal():
	case <-time.After(30 * time.Second):
		t.Fatal("the session never sent its End frame")
	}
}

func streamEnded(w *testResponseWriter) bool {
	for _, s := range w.streamsSnapshot() {
		if s.GetEnd() {
			return true
		}
	}
	return false
}

func TestWatchEvents_OpeningRequestRegistersAndAcks(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, d, w := setupTestService(t)
	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		ID: "agent-1", WorkingDir: "/tmp",
	}))

	dispatch(d, leapmuxv1connect.WorkerWatchServiceWatchEventsProcedure, &leapmuxv1.WatchEventsRequest{
		Agents: []*leapmuxv1.WatchAgentEntry{{AgentId: "agent-1", ReplayId: 1}},
	}, w)

	assert.False(t, streamEndedWithError(w))
	ack := waitWatchUpdateAck(t, w)
	require.NotNil(t, ack)
	waitAgentWatchCount(t, svc, "agent-1", 1)
}

func TestWatchEvents_PartialRejectionAcksAndKeepsStream(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, d, w := setupTestService(t)
	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		ID: "agent-good", WorkingDir: "/tmp",
	}))

	dispatch(d, leapmuxv1connect.WorkerWatchServiceWatchEventsProcedure, &leapmuxv1.WatchEventsRequest{
		Agents: []*leapmuxv1.WatchAgentEntry{
			{AgentId: "agent-good", ReplayId: 1},
			{AgentId: "agent-bad", ReplayId: 1},
		},
	}, w)

	ack := waitWatchUpdateAck(t, w)
	require.NotNil(t, ack)
	require.Len(t, ack.GetRejectedAgents(), 1)
	assert.Equal(t, "agent-bad", ack.GetRejectedAgents()[0].GetEntityId())
	assert.Equal(t, leapmuxv1.WatchRejectionReason_WATCH_REJECTION_REASON_NOT_FOUND,
		ack.GetRejectedAgents()[0].GetReason())
	waitAgentWatchCount(t, svc, "agent-good", 1)
	assert.Equal(t, 0, svc.Watchers.agents.count("agent-bad"))
	assert.False(t, streamEndedWithError(w), "stream must stay open after partial rejection")
	assert.False(t, streamEnded(w), "stream must stay open after partial rejection")
}

func TestWatchEvents_AgentLookupFailureLeavesRegistrationsUntouched(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, d, w := setupTestService(t)
	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		ID: "agent-1", WorkingDir: "/tmp",
	}))
	require.NoError(t, svc.Queries.UpsertTerminal(ctx, db.UpsertTerminalParams{
		ID: "term-1", WorkingDir: "/tmp", Cols: 80, Rows: 24, Screen: []byte("s"),
	}))

	dispatch(d, leapmuxv1connect.WorkerWatchServiceWatchEventsProcedure, &leapmuxv1.WatchEventsRequest{
		Agents:    []*leapmuxv1.WatchAgentEntry{{AgentId: "agent-1", ReplayId: 1}},
		Terminals: []*leapmuxv1.WatchTerminalEntry{{TerminalId: "term-1"}},
	}, w)
	waitAgentWatchCount(t, svc, "agent-1", 1)
	waitTerminalWatchCount(t, svc, "term-1", 1)
	registered := svc.Watchers.agents.senderFor("agent-1", testChannelID)
	require.NotNil(t, registered)

	_, err := svc.DB.Exec("DROP TABLE agents")
	require.NoError(t, err)

	payload, err := proto.Marshal(&leapmuxv1.WatchEventsRequest{
		Agents:    []*leapmuxv1.WatchAgentEntry{{AgentId: "agent-1", ReplayId: 1}, {AgentId: "agent-2", ReplayId: 1}},
		Terminals: []*leapmuxv1.WatchTerminalEntry{{TerminalId: "term-1"}},
	})
	require.NoError(t, err)
	w.deliverStreamRequest(payload, false)

	ack := waitWatchUpdateAckWhere(t, w, func(a *leapmuxv1.WatchUpdateAck) bool {
		return len(a.GetRejectedAgents()) == 2
	})
	for _, r := range ack.GetRejectedAgents() {
		assert.Equal(t, leapmuxv1.WatchRejectionReason_WATCH_REJECTION_REASON_LOOKUP_FAILED, r.GetReason())
	}
	assert.Equal(t, 1, svc.Watchers.agents.count("agent-1"), "agent registrations unchanged on lookup failure")
	assertSameSender(t, registered, svc.Watchers.agents.senderFor("agent-1", testChannelID),
		"agent registration must stay byte-identical (same sender) on lookup failure")
	assert.Equal(t, 1, svc.Watchers.terminals.count("term-1"), "terminal half still applied")
}

func TestWatchEvents_EmptyRequestClearsAndAcks(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, d, w := setupTestService(t)
	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		ID: "agent-1", WorkingDir: "/tmp",
	}))

	dispatch(d, leapmuxv1connect.WorkerWatchServiceWatchEventsProcedure, &leapmuxv1.WatchEventsRequest{
		Agents: []*leapmuxv1.WatchAgentEntry{{AgentId: "agent-1", ReplayId: 1}},
	}, w)
	waitAgentWatchCount(t, svc, "agent-1", 1)

	payload, err := proto.Marshal(&leapmuxv1.WatchEventsRequest{})
	require.NoError(t, err)
	w.deliverStreamRequest(payload, false)

	require.Eventually(t, func() bool {
		return !svc.Watchers.agents.hasEntity("agent-1")
	}, time.Second, 10*time.Millisecond)
	ack := waitWatchUpdateAck(t, w)
	require.NotNil(t, ack)
	assert.Empty(t, ack.GetRejectedAgents())
	assert.False(t, streamEndedWithError(w))
}

func TestWatchEvents_CoalescedRevisionsApplyNewest(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, d, w := setupTestService(t)
	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		ID: "agent-1", WorkingDir: "/tmp",
	}))
	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		ID: "agent-2", WorkingDir: "/tmp",
	}))

	dispatch(d, leapmuxv1connect.WorkerWatchServiceWatchEventsProcedure, &leapmuxv1.WatchEventsRequest{
		Agents: []*leapmuxv1.WatchAgentEntry{{AgentId: "agent-1", ReplayId: 1}},
	}, w)
	waitAgentWatchCount(t, svc, "agent-1", 1)

	first, err := proto.Marshal(&leapmuxv1.WatchEventsRequest{
		UpdateId: 1,
		Agents:   []*leapmuxv1.WatchAgentEntry{{AgentId: "agent-1", ReplayId: 1}},
	})
	require.NoError(t, err)
	second, err := proto.Marshal(&leapmuxv1.WatchEventsRequest{
		UpdateId: 2,
		Agents:   []*leapmuxv1.WatchAgentEntry{{AgentId: "agent-2", ReplayId: 1}},
	})
	require.NoError(t, err)
	w.deliverStreamRequest(first, false)
	w.deliverStreamRequest(second, false)

	require.Eventually(t, func() bool {
		ack := lastWatchUpdateAck(t, w)
		return ack != nil && ack.GetUpdateId() == 2
	}, time.Second, 10*time.Millisecond)

	assert.Equal(t, 0, svc.Watchers.agents.count("agent-1"))
	assert.Equal(t, 1, svc.Watchers.agents.count("agent-2"))
}

func TestWatchEvents_CancelFrameUnwatchesAndEnds(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, d, w := setupTestService(t)
	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		ID: "agent-1", WorkingDir: "/tmp",
	}))

	dispatch(d, leapmuxv1connect.WorkerWatchServiceWatchEventsProcedure, &leapmuxv1.WatchEventsRequest{
		Agents: []*leapmuxv1.WatchAgentEntry{{AgentId: "agent-1", ReplayId: 1}},
	}, w)
	waitAgentWatchCount(t, svc, "agent-1", 1)

	w.deliverStreamRequest(nil, true)

	// OnCancel unwatches on the caller's goroutine and only the End frame
	// crosses to the session goroutine. So wait for that frame, then read the
	// registry: once the stream ends, the unwatch already happened.
	waitStreamEnded(t, w)
	assert.False(t, svc.Watchers.agents.hasEntity("agent-1"))
}

func TestWorkerPrivateEvents_CancelReleasesSubscriber(t *testing.T) {
	t.Parallel()
	svc, d, first := setupTestService(t)
	second := newTestWriter()
	firstDone, secondDone := make(chan struct{}), make(chan struct{})
	secondStarted := false
	// Stop also covers failure before a controller binds. Cancellation alone
	// could miss that controller and leave the dispatch running.
	defer func() {
		svc.PrivateEvents.Stop()
		first.deliverStreamRequest(nil, true)
		second.deliverStreamRequest(nil, true)
		<-firstDone
		if secondStarted {
			<-secondDone
		}
	}()
	go func() {
		defer close(firstDone)
		dispatch(d, leapmuxv1connect.WorkerPrivateServiceWatchWorkerPrivateEventsProcedure, &leapmuxv1.WatchWorkerPrivateEventsRequest{}, first)
	}()
	countSubscribers := func() int {
		svc.PrivateEvents.mu.Lock()
		defer svc.PrivateEvents.mu.Unlock()
		return len(svc.PrivateEvents.subscribers["user-1"])
	}
	require.Eventually(t, func() bool { return countSubscribers() == 1 }, 30*time.Second, 10*time.Millisecond,
		"the first subscription must register")
	first.deliverStreamRequest(nil, true)
	ctx := testutil.DeadlineContext(t)
	select {
	case <-firstDone:
	case <-ctx.Done():
		t.Fatal("the first subscription did not finish after cancellation")
	}
	assert.Zero(t, countSubscribers())
	secondStarted = true
	go func() {
		defer close(secondDone)
		dispatch(d, leapmuxv1connect.WorkerPrivateServiceWatchWorkerPrivateEventsProcedure, &leapmuxv1.WatchWorkerPrivateEventsRequest{}, second)
	}()
	require.Eventually(t, func() bool { return countSubscribers() == 1 }, 30*time.Second, 10*time.Millisecond,
		"the second subscription must register")
	svc.PrivateEvents.PublishWorkerIdentity(userid.MustNew("user-1"), "renamed", "os:linux", leapmuxv1.WorkerColor_WORKER_COLOR_GREEN, "", 0)
	require.Eventually(t, func() bool {
		for _, frame := range second.streamsSnapshot() {
			if len(frame.GetPayload()) == 0 {
				continue
			}
			var evt leapmuxv1.WorkerPrivateEvent
			if proto.Unmarshal(frame.GetPayload(), &evt) == nil &&
				evt.GetStateUpdate().GetWorkerIdentity().GetName() == "renamed" {
				return true
			}
		}
		return false
	}, 30*time.Second, 10*time.Millisecond, "the second subscription must receive the live worker identity update")
	second.deliverStreamRequest(nil, true)
	select {
	case <-secondDone:
	case <-ctx.Done():
		t.Fatal("the second subscription did not finish after cancellation")
	}
	assert.Zero(t, countSubscribers(), "both canceled dispatches must release their exact subscriptions")
}

func TestWatchEvents_UndecodableRevisionSurvives(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, d, w := setupTestService(t)
	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		ID: "agent-1", WorkingDir: "/tmp",
	}))

	dispatch(d, leapmuxv1connect.WorkerWatchServiceWatchEventsProcedure, &leapmuxv1.WatchEventsRequest{
		Agents: []*leapmuxv1.WatchAgentEntry{{AgentId: "agent-1", ReplayId: 1}},
	}, w)
	waitAgentWatchCount(t, svc, "agent-1", 1)

	w.deliverStreamRequest([]byte{0xff, 0xff}, false)

	assert.Equal(t, 1, svc.Watchers.agents.count("agent-1"), "garbage revision must not kill subscription")
	assert.False(t, streamEndedWithError(w))
}

func countCatchUpCompletes(w *testResponseWriter) int {
	n := 0
	for _, e := range decodeAgentEvents(w) {
		if e.GetCatchUpComplete() != nil {
			n++
		}
	}
	return n
}

func TestWatchEvents_PromoteNotifyToFullReplaysOnce(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, d, w := setupTestService(t)
	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		ID: "agent-1", WorkingDir: "/tmp",
	}))

	dispatch(d, leapmuxv1connect.WorkerWatchServiceWatchEventsProcedure, &leapmuxv1.WatchEventsRequest{}, w)
	waitWatchUpdateAck(t, w)
	assert.Equal(t, 0, countCatchUpCompletes(w), "empty open must not catch-up replay")

	promote, err := proto.Marshal(&leapmuxv1.WatchEventsRequest{
		UpdateId: 1,
		Agents:   []*leapmuxv1.WatchAgentEntry{{AgentId: "agent-1", ReplayId: 1}},
	})
	require.NoError(t, err)
	w.deliverStreamRequest(promote, false)

	require.Eventually(t, func() bool {
		return countCatchUpCompletes(w) == 1
	}, time.Second, 10*time.Millisecond, "adding FULL interest must replay exactly once")

	restatement, err := proto.Marshal(&leapmuxv1.WatchEventsRequest{
		UpdateId: 2,
		Agents:   []*leapmuxv1.WatchAgentEntry{{AgentId: "agent-1", ReplayId: 1}},
	})
	require.NoError(t, err)
	w.deliverStreamRequest(restatement, false)
	waitWatchUpdateAckWhere(t, w, func(a *leapmuxv1.WatchUpdateAck) bool {
		return a.GetUpdateId() == 2
	})
	assert.Equal(t, 1, countCatchUpCompletes(w), "identical FULL restatement must not replay again")
}

func TestWatchEvents_PromoteWithCappedCursorReplay(t *testing.T) {
	tests := []struct {
		name         string
		messageCount int
		// cursorFromEnd picks the resume cursor by offset from the NEWEST seq
		// (0 = oldest message); windowTailIdx (when >= 0) declares
		// window_tail_seq at that message's seq.
		cursorFromEnd    int
		windowTailIdx    int
		wantReplayFrames int
		replayPageLimit  *uint32
		wantPageLimit    uint32
	}{
		{
			name:             "gap over limit skips message replay",
			messageCount:     contracts.CatchUpGapLimit + 2,
			cursorFromEnd:    contracts.CatchUpGapLimit + 1,
			wantReplayFrames: 0,
		},
		{
			name:             "gap inside limit replays messages",
			messageCount:     3,
			cursorFromEnd:    2,
			wantReplayFrames: 2,
		},
		{
			name:             "small pane skips a gap beyond two of its pages",
			messageCount:     10,
			cursorFromEnd:    9,
			replayPageLimit:  proto.Uint32(4),
			wantPageLimit:    4,
			wantReplayFrames: 0,
		},
		{
			name:             "small pane replays one page at the inclusive gap limit",
			messageCount:     9,
			cursorFromEnd:    8,
			replayPageLimit:  proto.Uint32(4),
			wantPageLimit:    4,
			wantReplayFrames: 4,
		},
		{
			name:             "oversized pane limit uses the shared maximum",
			messageCount:     contracts.MessagePageLimit + 2,
			cursorFromEnd:    contracts.MessagePageLimit + 1,
			replayPageLimit:  proto.Uint32(999),
			wantPageLimit:    contracts.MessagePageLimit,
			wantReplayFrames: contracts.MessagePageLimit,
		},
		{
			// The cursor LEADS the declared window tail: the cursor gap fits
			// the limit (so the fallback base would replay), but the
			// window-tail gap exceeds it, so the declared base must skip.
			name:             "declared window tail skips when the cursor leads it past the limit",
			messageCount:     contracts.CatchUpGapLimit + 2,
			cursorFromEnd:    10,
			windowTailIdx:    0,
			wantReplayFrames: 0,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			ctx := context.Background()
			svc, d, w := setupTestService(t)
			require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
				ID: "agent-1", WorkingDir: "/tmp",
			}))

			seqs := make([]int64, 0, tc.messageCount)
			for i := range tc.messageCount {
				seq, err := createMessageRow(ctx, svc.Queries, db.CreateMessageParams{ContentCompression: leapmuxv1.ContentCompression_CONTENT_COMPRESSION_NONE,
					ID:      fmt.Sprintf("msg-%d", i+1),
					AgentID: "agent-1",
					Source:  leapmuxv1.MessageSource_MESSAGE_SOURCE_USER,
					Content: []byte("hi"),
				})
				require.NoError(t, err)
				seqs = append(seqs, seq)
			}
			createTestControlRequest(t, ctx, svc.Output, testControlRequestParams{
				AgentID:    "agent-1",
				RequestID:  "request-1",
				Payload:    []byte(`{"type":"permission","id":"request-1"}`),
				ClaimToken: "instance-token-1",
			})

			rec := startPrivateEventRecorder(t, svc,
				leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_AGENTS,
				leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_CONTROLS,
			)

			dispatch(d, leapmuxv1connect.WorkerWatchServiceWatchEventsProcedure, &leapmuxv1.WatchEventsRequest{}, w)
			waitWatchUpdateAck(t, w)

			var windowTail *int64
			if tc.windowTailIdx >= 0 {
				windowTail = &seqs[tc.windowTailIdx]
			}
			promote, err := proto.Marshal(&leapmuxv1.WatchEventsRequest{
				UpdateId: 1,
				Agents: []*leapmuxv1.WatchAgentEntry{{
					AgentId:         "agent-1",
					ReplayId:        1,
					Replay:          leapmuxv1.WatchReplayMode_WATCH_REPLAY_MODE_AFTER_CURSOR_OR_NONE,
					CursorSeq:       seqs[len(seqs)-1-tc.cursorFromEnd],
					WindowTailSeq:   windowTail,
					ReplayPageLimit: tc.replayPageLimit,
				}},
			})
			require.NoError(t, err)
			w.deliverStreamRequest(promote, false)

			require.Eventually(t, func() bool {
				return countCatchUpCompletes(w) == 1
			}, time.Second, 10*time.Millisecond, "promotion must finish its catch-up stages")

			var start *leapmuxv1.CatchUpStart
			replayed := 0
			sawTodos := false
			sawOptionGroups := false
			sawInputQueue := false
			for _, event := range decodeAgentEvents(w) {
				if event.GetCatchUpStart() != nil {
					start = event.GetCatchUpStart()
				}
				if event.GetAgentMessage() != nil {
					replayed++
				}
				sawTodos = sawTodos || event.GetTodosChanged() != nil
				sawOptionGroups = sawOptionGroups || event.GetOptionGroupsChanged() != nil
				sawInputQueue = sawInputQueue || event.GetInputQueueChanged() != nil
			}
			require.NotNil(t, start)
			require.NotNil(t, start.LatestSeq)
			assert.Equal(t, seqs[len(seqs)-1], start.GetLatestSeq())
			assert.Equal(t, tc.wantReplayFrames, replayed)
			assert.Equal(t, tc.wantReplayFrames == 0, start.GetMessageReplaySkipped())
			assert.Equal(t, tc.wantPageLimit, start.GetReplayPageLimit())
			assert.True(t, sawTodos, "the replay decision must not skip the to-do snapshot")
			assert.True(t, sawOptionGroups, "the replay decision must not skip the option groups snapshot")
			assert.True(t, sawInputQueue, "the replay decision must not skip the input queue snapshot")

			var sawAgentState, sawControl bool
			for _, evt := range rec.snapshot() {
				if st := evt.GetStateUpdate().GetAgentState(); st != nil && st.GetAgentId() == "agent-1" {
					sawAgentState = true
					assert.NotEqual(t, leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_UNSPECIFIED,
						st.GetPublishedActivityState(), "PrivateEvents must carry the activity level")
				}
				if ctrls := evt.GetStateUpdate().GetAgentControls(); ctrls != nil && ctrls.GetAgentId() == "agent-1" {
					for _, req := range ctrls.GetRequests() {
						if req.GetRequestId() == "request-1" {
							sawControl = true
						}
					}
				}
			}
			assert.True(t, sawAgentState, "PrivateEvents bootstrap must carry the agent status level")
			assert.True(t, sawControl, "PrivateEvents bootstrap must carry pending control requests")
		})
	}
}

func TestWatchEvents_DemoteThenRepromoteReplaysAgain(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, d, w := setupTestService(t)
	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		ID: "agent-1", WorkingDir: "/tmp",
	}))

	dispatch(d, leapmuxv1connect.WorkerWatchServiceWatchEventsProcedure, &leapmuxv1.WatchEventsRequest{
		Agents: []*leapmuxv1.WatchAgentEntry{{AgentId: "agent-1", ReplayId: 1}},
	}, w)
	require.Eventually(t, func() bool {
		return countCatchUpCompletes(w) == 1
	}, time.Second, 10*time.Millisecond)

	demote, err := proto.Marshal(&leapmuxv1.WatchEventsRequest{
		UpdateId: 1,
	})
	require.NoError(t, err)
	w.deliverStreamRequest(demote, false)
	waitWatchUpdateAckWhere(t, w, func(a *leapmuxv1.WatchUpdateAck) bool {
		return a.GetUpdateId() == 1
	})
	assert.Equal(t, 1, countCatchUpCompletes(w), "unsubscribing must not replay")

	repromote, err := proto.Marshal(&leapmuxv1.WatchEventsRequest{
		UpdateId: 2,
		Agents:   []*leapmuxv1.WatchAgentEntry{{AgentId: "agent-1", ReplayId: 1}},
	})
	require.NoError(t, err)
	w.deliverStreamRequest(repromote, false)
	require.Eventually(t, func() bool {
		return countCatchUpCompletes(w) == 2
	}, time.Second, 10*time.Millisecond, "demote→re-promote must replay again")
}

// TestWatchEvents_DualPromote_TerminalCatchUpBeforeAgent pins that when an
// agent and a terminal promote together, terminal screen restore is not
// HOL-blocked behind agent message replay.
func TestWatchEvents_DualPromote_TerminalCatchUpBeforeAgent(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, d, w := setupTestService(t)
	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		ID: "agent-dual", WorkingDir: "/tmp",
	}))
	startTestTerminal(t, svc, ctx, "term-dual")
	require.True(t, svc.Terminals.AppendOutput("term-dual", []byte("screen")))

	dispatch(d, leapmuxv1connect.WorkerWatchServiceWatchEventsProcedure, &leapmuxv1.WatchEventsRequest{}, w)
	waitWatchUpdateAck(t, w)

	promote, err := proto.Marshal(&leapmuxv1.WatchEventsRequest{
		UpdateId: 1,
		Agents:   []*leapmuxv1.WatchAgentEntry{{AgentId: "agent-dual", ReplayId: 1}},
		Terminals: []*leapmuxv1.WatchTerminalEntry{{
			TerminalId: "term-dual", AfterOffset: 0,
		}},
	})
	require.NoError(t, err)
	w.deliverStreamRequest(promote, false)

	require.Eventually(t, func() bool {
		return countCatchUpCompletes(w) >= 1
	}, 2*time.Second, 10*time.Millisecond)

	termIdx, agentStartIdx := -1, -1
	for i, s := range w.streamsSnapshot() {
		var resp leapmuxv1.WatchEventsResponse
		if err := proto.Unmarshal(s.GetPayload(), &resp); err != nil {
			continue
		}
		if te := resp.GetTerminalEvent(); te != nil && te.GetTerminalId() == "term-dual" && te.GetData() != nil && termIdx < 0 {
			termIdx = i
		}
		if ae := resp.GetAgentEvent(); ae != nil && ae.GetAgentId() == "agent-dual" && ae.GetCatchUpStart() != nil && agentStartIdx < 0 {
			agentStartIdx = i
		}
	}
	require.GreaterOrEqual(t, termIdx, 0, "expected terminal catch-up data")
	require.GreaterOrEqual(t, agentStartIdx, 0, "expected agent CatchUpStart")
	assert.Less(t, termIdx, agentStartIdx, "terminal catch-up must precede agent catch-up on dual promote")
}

// TestWatchEvents_DualPromote_GitBatchOverlapsTerminalCatchUp pins that
// WatchEvents dual catch-up runs zero git subprocesses under Option 1b (git
// status rides GitRepos + PrivateEvents), so terminal and agent catch-up stream
// immediately without invoking batchGitStatusFn.
func TestWatchEvents_DualPromote_GitBatchOverlapsTerminalCatchUp(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, d, w := setupTestService(t)
	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		ID: "agent-overlap", WorkingDir: "/tmp",
	}))
	startTestTerminal(t, svc, ctx, "term-overlap")
	require.True(t, svc.Terminals.AppendOutput("term-overlap", []byte("screen")))

	var gitCalls atomic.Int32
	svc.batchGitStatusFn = func(_ context.Context, dirs []string) []*leapmuxv1.GitRepoStatus {
		gitCalls.Add(1)
		return make([]*leapmuxv1.GitRepoStatus, len(dirs))
	}

	dispatch(d, leapmuxv1connect.WorkerWatchServiceWatchEventsProcedure, &leapmuxv1.WatchEventsRequest{}, w)
	waitWatchUpdateAck(t, w)

	promote, err := proto.Marshal(&leapmuxv1.WatchEventsRequest{
		UpdateId: 1,
		Agents:   []*leapmuxv1.WatchAgentEntry{{AgentId: "agent-overlap", ReplayId: 1}},
		Terminals: []*leapmuxv1.WatchTerminalEntry{{
			TerminalId: "term-overlap", AfterOffset: 0,
		}},
	})
	require.NoError(t, err)
	w.deliverStreamRequest(promote, false)

	require.Eventually(t, func() bool {
		for _, m := range w.streamsSnapshot() {
			var resp leapmuxv1.WatchEventsResponse
			if err := proto.Unmarshal(m.GetPayload(), &resp); err != nil {
				continue
			}
			if te := resp.GetTerminalEvent(); te != nil && te.GetTerminalId() == "term-overlap" && te.GetData() != nil {
				return true
			}
		}
		return false
	}, 2*time.Second, 10*time.Millisecond, "terminal catch-up must stream immediately")

	require.Eventually(t, func() bool {
		return countCatchUpCompletes(w) >= 1
	}, 2*time.Second, 10*time.Millisecond)
	assert.Zero(t, gitCalls.Load(), "WatchEvents catch-up must run zero git batches under Option 1b")
}

// TestWatchEvents_DualPromote_CancelsGitBatchWhenTransportDies pins that when
// the transport dies during terminal replay, the replay sink retires, agent
// catch-up is skipped, and the session unwatches cleanly without hanging.
func TestWatchEvents_DualPromote_CancelsGitBatchWhenTransportDies(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, d, w := setupTestService(t)
	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		ID: "agent-git-cancel", WorkingDir: "/tmp",
	}))
	startTestTerminal(t, svc, ctx, "term-git-cancel")
	require.True(t, svc.Terminals.AppendOutput("term-git-cancel", []byte("screen")))

	dispatch(d, leapmuxv1connect.WorkerWatchServiceWatchEventsProcedure, &leapmuxv1.WatchEventsRequest{}, w)
	waitWatchUpdateAck(t, w)

	// Every stream send dies from here on: the terminal replay's first frame
	// kills the sink, so the agent replay never runs.
	w.killStreamSends()

	promote, err := proto.Marshal(&leapmuxv1.WatchEventsRequest{
		UpdateId: 1,
		Agents:   []*leapmuxv1.WatchAgentEntry{{AgentId: "agent-git-cancel", ReplayId: 1}},
		Terminals: []*leapmuxv1.WatchTerminalEntry{{
			TerminalId: "term-git-cancel", AfterOffset: 0,
		}},
	})
	require.NoError(t, err)
	w.deliverStreamRequest(promote, false)

	require.Eventually(t, func() bool {
		return !svc.Watchers.agents.hasEntity("agent-git-cancel") &&
			!svc.Watchers.terminals.hasEntity("term-git-cancel")
	}, 2*time.Second, 10*time.Millisecond, "dead transport must retire the watch session cleanly")
	assert.Zero(t, countCatchUpCompletes(w), "agent catch-up must not run after terminal replay kills the sink")
}

func TestWatchEvents_LookupFailedRetryPerformsOwedReplay(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, d, w := setupTestService(t)
	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		ID: "agent-keep", WorkingDir: "/tmp",
	}))
	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		ID: "agent-1", WorkingDir: "/tmp",
	}))

	dispatch(d, leapmuxv1connect.WorkerWatchServiceWatchEventsProcedure, &leapmuxv1.WatchEventsRequest{
		Agents: []*leapmuxv1.WatchAgentEntry{{AgentId: "agent-keep", ReplayId: 1}},
	}, w)
	require.Eventually(t, func() bool {
		return countCatchUpCompletes(w) == 1
	}, time.Second, 10*time.Millisecond)
	registered := svc.Watchers.agents.senderFor("agent-keep", testChannelID)
	require.NotNil(t, registered)

	_, err := svc.DB.Exec("ALTER TABLE agents RENAME TO agents_bak")
	require.NoError(t, err)

	failPromote, err := proto.Marshal(&leapmuxv1.WatchEventsRequest{
		UpdateId: 1,
		Agents: []*leapmuxv1.WatchAgentEntry{
			{AgentId: "agent-keep", ReplayId: 1},
			{AgentId: "agent-1", ReplayId: 1},
		},
	})
	require.NoError(t, err)
	w.deliverStreamRequest(failPromote, false)
	ack := waitWatchUpdateAckWhere(t, w, func(a *leapmuxv1.WatchUpdateAck) bool {
		return a.GetUpdateId() == 1 && len(a.GetRejectedAgents()) == 2
	})
	assert.Equal(t, leapmuxv1.WatchRejectionReason_WATCH_REJECTION_REASON_LOOKUP_FAILED,
		ack.GetRejectedAgents()[0].GetReason())
	assert.Equal(t, 1, countCatchUpCompletes(w), "LOOKUP_FAILED must not replay")
	assertSameSender(t, registered, svc.Watchers.agents.senderFor("agent-keep", testChannelID))

	_, err = svc.DB.Exec("ALTER TABLE agents_bak RENAME TO agents")
	require.NoError(t, err)

	retry, err := proto.Marshal(&leapmuxv1.WatchEventsRequest{
		UpdateId: 2,
		Agents: []*leapmuxv1.WatchAgentEntry{
			{AgentId: "agent-keep", ReplayId: 1},
			{AgentId: "agent-1", ReplayId: 1},
		},
	})
	require.NoError(t, err)
	w.deliverStreamRequest(retry, false)
	require.Eventually(t, func() bool {
		return countCatchUpCompletes(w) == 2
	}, time.Second, 10*time.Millisecond, "successful retry must perform the owed FULL replay for agent-1")
}

func TestWatchEvents_ChannelCloseUnwatches(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, d, w := setupTestService(t)
	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		ID: "agent-1", WorkingDir: "/tmp",
	}))

	dispatch(d, leapmuxv1connect.WorkerWatchServiceWatchEventsProcedure, &leapmuxv1.WatchEventsRequest{
		Agents: []*leapmuxv1.WatchAgentEntry{{AgentId: "agent-1", ReplayId: 1}},
	}, w)
	waitAgentWatchCount(t, svc, "agent-1", 1)

	// Channel close releases stream controllers via OnCancel (same path as
	// releaseAll in HandleClose / CloseAll). The bootstrap UnwatchAll
	// callback is gone; this is the coverage for that teardown.
	w.deliverStreamRequest(nil, true)

	require.Eventually(t, func() bool {
		return !svc.Watchers.agents.hasEntity("agent-1")
	}, time.Second, 10*time.Millisecond)
}

// bindRefusingWriter wraps testResponseWriter but refuses BindStream, modelling
// a transport that has no revise/cancel path for the stream.
type bindRefusingWriter struct{ *testResponseWriter }

func (bindRefusingWriter) BindStream(channel.StreamController) (func(), bool) {
	return func() {}, false
}

// TestWatchEvents_BindStreamRefusalReleasesOwnership pins the fix for the
// BeginSession/bgCtx leak: when BindStream returns !ok the handler must retire
// the ownership newWatchSession just claimed, so a successor can claim the
// channel and no goroutine/ctx is orphaned.
func TestWatchEvents_BindStreamRefusalReleasesOwnership(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, d, w := setupTestService(t)
	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		ID: "agent-1", WorkingDir: "/tmp",
	}))

	refusing := &bindRefusingWriter{testResponseWriter: w}
	payload, err := proto.Marshal(&leapmuxv1.WatchEventsRequest{
		Agents: []*leapmuxv1.WatchAgentEntry{{AgentId: "agent-1", ReplayId: 1}},
	})
	require.NoError(t, err)
	dispatchTestRequest(d, context.Background(), channel.LocalAgentCaller(userid.MustNew("user-1")), &leapmuxv1.InnerRpcRequest{
		Method: leapmuxv1connect.WorkerWatchServiceWatchEventsProcedure, Payload: payload,
	}, refusing)

	// The handler must have surfaced a FailedPrecondition error and NOT left a
	// watch registration behind.
	require.True(t, streamEndedWithError(w), "BindStream refusal must surface a stream error")

	// Ownership must be released: channelOwners must not pin the dead session,
	// so a subsequent genuine subscribe on the same channelID registers cleanly.
	svc.Watchers.ownerMu.Lock()
	_, claimed := svc.Watchers.channelOwners[w.channelID]
	svc.Watchers.ownerMu.Unlock()
	require.False(t, claimed, "channel ownership must be released when BindStream refuses")
	waitAgentWatchCount(t, svc, "agent-1", 0)
}

// cancelOnEventWriter cancels its bound stream, once, right after the session
// sends the first event for which cancelAt holds. The cancel then lands at a
// fixed point of the session's work, whatever the scheduler does.
type cancelOnEventWriter struct {
	*testResponseWriter
	cancelAt  func(*leapmuxv1.WatchEventsResponse) bool
	cancelled atomic.Bool
}

func (w *cancelOnEventWriter) SendStream(ctx context.Context, m *leapmuxv1.InnerStreamMessage) error {
	err := w.testResponseWriter.SendStream(ctx, m)
	var resp leapmuxv1.WatchEventsResponse
	if proto.Unmarshal(m.GetPayload(), &resp) == nil && w.cancelAt(&resp) && w.cancelled.CompareAndSwap(false, true) {
		w.deliverStreamRequest(nil, true)
	}
	return err
}

// openEmptyWatch opens a watch stream with no initial entities through writer.
func openEmptyWatch(t *testing.T, d testRPCDispatcher, writer channel.ResponseWriter, base *testResponseWriter) {
	t.Helper()
	subscribe, err := proto.Marshal(&leapmuxv1.WatchEventsRequest{})
	require.NoError(t, err)
	dispatchTestRequest(d, context.Background(), channel.LocalAgentCaller(userid.MustNew("user-1")), &leapmuxv1.InnerRpcRequest{
		Method: leapmuxv1connect.WorkerWatchServiceWatchEventsProcedure, Payload: subscribe,
	}, writer)
	waitWatchUpdateAck(t, base)
}

// promoteAgentToFull sends revision 1, which subscribes agent-1 and starts its
// catch-up replay.
func promoteAgentToFull(t *testing.T, w *testResponseWriter) {
	t.Helper()
	promote, err := proto.Marshal(&leapmuxv1.WatchEventsRequest{
		UpdateId: 1,
		Agents:   []*leapmuxv1.WatchAgentEntry{{AgentId: "agent-1", ReplayId: 1}},
	})
	require.NoError(t, err)
	w.deliverStreamRequest(promote, false)
}

// TestWatchEvents_PromoteAfterCancelSkipsReplay pins that a cancel that retires
// the session while it applies a promote revision keeps the catch-up replay
// from going out. The ownership re-check before the burst returns early, and
// the replay sink sends nothing for a session that is no longer current.
//
// The cancel must arrive inside apply. A promote that the session applies whole
// before the cancel arrives replays correctly, so a test that sends the cancel
// after the promote and waits would depend on the scheduler.
func TestWatchEvents_PromoteAfterCancelSkipsReplay(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, d, w := setupTestService(t)
	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		ID: "agent-1", WorkingDir: "/tmp",
	}))

	// apply sends the ack of the promote after it registers the promote and
	// before its last ownership check, so the cancel lands between the two.
	cancelling := &cancelOnEventWriter{testResponseWriter: w, cancelAt: func(resp *leapmuxv1.WatchEventsResponse) bool {
		return resp.GetUpdateAck().GetUpdateId() == 1
	}}
	openEmptyWatch(t, d, cancelling, w)
	require.Equal(t, 0, countCatchUpCompletes(w))

	promoteAgentToFull(t, w)

	// The session sends its End frame after apply returns, so every send of the
	// promote comes before it.
	waitStreamEnded(t, w)
	require.True(t, cancelling.cancelled.Load(), "the session must send the ack of the promote")
	assert.Equal(t, 0, countCatchUpCompletes(w),
		"a cancel that retires the session before its catch-up burst must keep the burst from going out")
}

// TestWatchEvents_CancelDuringTheCatchUpBurstStopsIt pins that the catch-up
// replay stops once its session no longer serves the stream. The channel sends
// a frame on a stream that the client cancelled, so the session itself must
// stop: otherwise the rest of the burst, a page of messages and its
// CatchUpComplete, goes out to a client that no longer reads it.
func TestWatchEvents_CancelDuringTheCatchUpBurstStopsIt(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, d, w := setupTestService(t)
	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		ID: "agent-1", WorkingDir: "/tmp",
	}))
	for i := range 3 {
		_, err := createMessageRow(ctx, svc.Queries, db.CreateMessageParams{ContentCompression: leapmuxv1.ContentCompression_CONTENT_COMPRESSION_NONE,
			ID: fmt.Sprintf("msg-%d", i+1), AgentID: "agent-1",
			Source: leapmuxv1.MessageSource_MESSAGE_SOURCE_USER, Content: []byte("hi"),
			CreatedAt: sqltime.NewSQLiteTime(time.Now()),
		})
		require.NoError(t, err)
	}

	// The replay sends CatchUpStart before its first page of messages.
	cancelling := &cancelOnEventWriter{testResponseWriter: w, cancelAt: func(resp *leapmuxv1.WatchEventsResponse) bool {
		return resp.GetAgentEvent().GetCatchUpStart() != nil
	}}
	openEmptyWatch(t, d, cancelling, w)
	promoteAgentToFull(t, w)

	waitStreamEnded(t, w)
	require.True(t, cancelling.cancelled.Load(), "the replay must send its CatchUpStart")
	events := decodeAgentEvents(w)
	require.NotEmpty(t, events)
	assert.NotNil(t, events[len(events)-1].GetCatchUpStart(),
		"no event of the replay may follow the cancel, but the last event is %v", events[len(events)-1])
	assert.Equal(t, 0, countCatchUpCompletes(w))
}

// TestReplayIncludesBackgroundTasksSnapshot pins the background-task step of
// replayAgentCatchUp: a tab that watches an agent in FULL mode must receive a
// background_tasks_changed event carrying the registry snapshot for the
// agent's root owner. The registry is keyed by root owner id (a child tab ships
// its root's registry under the root id), so the replay's AgentId is the root
// even when a child is watched -- but here a root is watched directly, so the
// event's AgentId equals the watched root.
func TestReplayIncludesBackgroundTasksSnapshot(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, d, w := setupTestService(t)
	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
		ID:            "root-1",
		WorkingDir:    t.TempDir(),
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
	}))

	// Seed two background-task rows on the root via the OutputHandler's upsert
	// path -- the same path providers use at runtime.
	sink := newTestRootOutputSink(t, svc.Output, "root-1", leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX)
	require.NoError(t, sink.UpsertBackgroundTask(bgtask.Upsert{
		RowKey: "task-a", Kind: bgtask.KindSubagent, Title: "alpha", Status: bgtask.StatusRunning,
	}))
	require.NoError(t, sink.UpsertBackgroundTask(bgtask.Upsert{
		RowKey: "task-b", Kind: bgtask.KindShell, Title: "beta", Status: bgtask.StatusPending,
	}))

	// Watch the root in FULL mode: this triggers replayAgentCatchUp, which must
	// emit a BackgroundTasksChanged event alongside the message and todo replays.
	dispatch(d, leapmuxv1connect.WorkerWatchServiceWatchEventsProcedure, &leapmuxv1.WatchEventsRequest{
		Agents: []*leapmuxv1.WatchAgentEntry{{AgentId: "root-1", ReplayId: 1}},
	}, w)

	// The replay must converge.
	require.Eventually(t, func() bool {
		return countCatchUpCompletes(w) == 1
	}, time.Second, 10*time.Millisecond, "FULL watch must drive exactly one catch-up replay")
	assert.False(t, streamEndedWithError(w), "watch replay must not surface a stream error")

	// Find the background_tasks_changed event in the replay burst and assert it
	// carries the seeded snapshot under the root's id.
	var bgEvent *leapmuxv1.AgentBackgroundTaskSnapshot
	var bgAgentID string
	for _, e := range decodeAgentEvents(w) {
		if changed := e.GetBackgroundTasksChanged(); changed != nil {
			bgEvent = changed
			bgAgentID = e.GetAgentId()
			break
		}
	}
	require.NotNil(t, bgEvent, "replay must include a background_tasks_changed event")
	assert.Equal(t, "root-1", bgAgentID,
		"snapshot event must be keyed by the watched root's id")

	keys := make(map[string]*leapmuxv1.BackgroundTaskItem, len(bgEvent.GetTasks()))
	for _, tk := range bgEvent.GetTasks() {
		keys[tk.GetId()] = tk
	}
	require.Contains(t, keys, "task-a")
	assert.Equal(t, "alpha", keys["task-a"].GetTitle())
	require.Contains(t, keys, "task-b")
	assert.Equal(t, "beta", keys["task-b"].GetTitle())
}

func TestDelayedBackgroundPublicationPreservesNewerRows(t *testing.T) {
	t.Parallel()
	svc, d, childID, rootID := setupChildAgentTest(t)
	older, err := svc.Output.LoadBackgroundTasks(t.Context(), rootID)
	require.NoError(t, err)
	sink := newTestRootOutputSink(t, svc.Output, rootID, leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX)
	require.NoError(t, sink.UpsertBackgroundTask(bgtask.Upsert{RowKey: "new-task", Kind: bgtask.KindShell, Status: bgtask.StatusRunning, Title: "New"}))
	writer := &testResponseWriter{channelID: "delayed"}
	dispatch(d, leapmuxv1connect.WorkerWatchServiceWatchEventsProcedure, &leapmuxv1.WatchEventsRequest{
		Agents: []*leapmuxv1.WatchAgentEntry{{AgentId: childID, ReplayId: 1}},
	}, writer)
	require.Eventually(t, func() bool { return countCatchUpCompletes(writer) == 1 }, time.Second, 10*time.Millisecond)
	svc.Output.broadcastBackgroundTasks(rootID, older)
	var last *leapmuxv1.AgentBackgroundTaskSnapshot
	for _, e := range decodeAgentEvents(writer) {
		if s := e.GetBackgroundTasksChanged(); s != nil {
			last = s
		}
	}
	require.NotNil(t, last)
	assert.Len(t, last.GetTasks(), len(older)+1)
}

// The sidebar of a subagent tab shows the tasks and the to-dos of its root. The watch of the
// subagent therefore replays both, and it carries each later change of the root.
func TestWatchOfASubagentFollowsTheStateOfItsRoot(t *testing.T) {
	t.Parallel()

	svc, d, childID, rootID := setupChildAgentTest(t)
	writer := &testResponseWriter{channelID: "child-root-state"}
	dispatch(d, leapmuxv1connect.WorkerWatchServiceWatchEventsProcedure, &leapmuxv1.WatchEventsRequest{
		Agents: []*leapmuxv1.WatchAgentEntry{{AgentId: childID, ReplayId: 1}},
	}, writer)
	require.Eventually(t, func() bool { return countCatchUpCompletes(writer) == 1 }, time.Second, 10*time.Millisecond)

	// rootState reports which state of the root arrived, and the last status of the subagent's row.
	rootState := func() (todos int, status leapmuxv1.BackgroundTaskStatus) {
		for _, event := range decodeAgentEvents(writer) {
			if event.GetAgentId() != rootID {
				continue
			}
			if event.GetTodosChanged() != nil {
				todos++
			}
			for _, task := range event.GetBackgroundTasksChanged().GetTasks() {
				if task.GetChildAgentId() == childID {
					status = task.GetStatus()
				}
			}
		}
		return todos, status
	}
	todos, status := rootState()
	assert.Equal(t, 1, todos, "the replay carries the to-dos of the root")
	require.NotEqual(t, leapmuxv1.BackgroundTaskStatus_BACKGROUND_TASK_STATUS_STOPPED, status)

	sink := newTestRootOutputSink(t, svc.Output, rootID, leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX)
	require.NoError(t, sink.CloseBackgroundTask("row-key-1", bgtask.StatusStopped))
	require.Eventually(t, func() bool {
		_, status := rootState()
		return status == leapmuxv1.BackgroundTaskStatus_BACKGROUND_TASK_STATUS_STOPPED
	}, time.Second, 10*time.Millisecond, "the watch must carry the end of the subagent's row")
}

// A live event can overtake a replayed snapshot between its read and its send. The replay then sends
// the newer state after it.
func TestReplayCurrentEndsWithTheStateThatFollowsItsLastSend(t *testing.T) {
	t.Parallel()

	snapshot := func(title string) *leapmuxv1.AgentTodoSnapshot {
		return &leapmuxv1.AgentTodoSnapshot{Todos: []*leapmuxv1.TodoItem{{Id: "todo", Content: title}}}
	}
	for _, test := range []struct {
		name  string
		reads []string
		want  []string
	}{
		{"unchanged state", []string{"a", "a"}, []string{"a"}},
		{"one change during the send", []string{"a", "b", "b"}, []string{"a", "b"}},
		{"a change during each send", []string{"a", "b", "a", "a"}, []string{"a", "b", "a"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			sink := newReplaySink(&testResponseWriter{channelID: "replay-current"}, 0, nil, nil)
			var sent []string
			reads := test.reads
			require.NoError(t, replayCurrentAfter(sink, nil, func() (*leapmuxv1.AgentTodoSnapshot, error) {
				next := snapshot(reads[0])
				reads = reads[1:]
				return next, nil
			}, func(value *leapmuxv1.AgentTodoSnapshot, _ leapmuxv1.ReplayFailureReason) {
				sent = append(sent, value.GetTodos()[0].GetContent())
			}))
			assert.Equal(t, test.want, sent)
			assert.Empty(t, reads)
		})
	}

	t.Run("a failed read", func(t *testing.T) {
		t.Parallel()
		refused := errors.New("refused")
		sink := newReplaySink(&testResponseWriter{channelID: "replay-refused"}, 0, nil, nil)
		err := replayCurrentAfter(sink, nil, func() (*leapmuxv1.AgentTodoSnapshot, error) { return nil, refused },
			func(*leapmuxv1.AgentTodoSnapshot, leapmuxv1.ReplayFailureReason) {
				t.Error("a failed read has no snapshot to send")
			})
		assert.ErrorIs(t, err, refused)
	})
}

// replayAgentCatchUp reads the background tasks of a child tab from the child's
// root, and that read is optional, like the to-do snapshot beside it. A failed
// read skips the background-tasks event, and the replay continues: option
// groups, the queue snapshot and CatchUpComplete still arrive.
func TestReplayOfAChildTabSurvivesAFailedRootGoalRead(t *testing.T) {
	t.Parallel()

	svc, _, childID, rootID := setupChildAgentTest(t)
	row, err := svc.Queries.GetAgentByID(t.Context(), childID)
	require.NoError(t, err)

	// replayStages reports which stages of one replay of the child arrived.
	type replayStages struct {
		rootBgTasks, optionGroups, queue, catchUpComplete bool
	}
	replay := func(t *testing.T) replayStages {
		t.Helper()
		writer := &testResponseWriter{channelID: "child-goal-replay"}
		svc.replayAgentCatchUp(newReplaySink(writer, 0, nil, nil), &leapmuxv1.WatchAgentEntry{AgentId: childID}, row)
		var seen replayStages
		for _, stream := range writer.streamsSnapshot() {
			event := decodeWatchAgentEvent(t, stream)
			switch {
			case event.GetBackgroundTasksChanged() != nil:
				seen.rootBgTasks = event.GetAgentId() == rootID
			case event.GetOptionGroupsChanged() != nil:
				seen.optionGroups = true
			case event.GetInputQueueChanged() != nil:
				seen.queue = true
			case event.GetCatchUpComplete() != nil:
				seen.catchUpComplete = true
			}
		}
		return seen
	}

	require.Equal(t, replayStages{rootBgTasks: true, optionGroups: true, queue: true, catchUpComplete: true}, replay(t),
		"precondition: a replay whose root background-tasks read succeeds carries every stage")

	// Fault the root background-tasks read alone. Clear the in-memory cache so
	// the replay hits SQLite. The sqlc header identifies the one statement.
	svc.Output.WaitActivityRefreshes()
	svc.Output.bgtasks.Delete(rootID)
	svc.Output.queries = db.New(&faultingDBTX{real: svc.DB, failSubstr: "-- name: ListActiveAgentBackgroundTasksByKind :many"})

	assert.Equal(t, replayStages{rootBgTasks: false, optionGroups: true, queue: true, catchUpComplete: true}, replay(t),
		"a failed root background-tasks read must skip only that event")
}

// TestReplayIncludesActivitySnapshot pins that PrivateEvents bootstrap carries
// the agent's published activity level while WatchEvents sends the content
// replay cleanly.
func TestReplayIncludesActivitySnapshot(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, d, w := setupTestService(t)
	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
		ID:            "root-1",
		WorkingDir:    t.TempDir(),
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
	}))
	// A running process is a precondition of every busy answer; the real check
	// reads the agent manager, which holds no subprocess in a test.
	svc.Output.processRunning = func(string) bool { return true }
	sink := newTestRootOutputSink(t, svc.Output, "root-1", leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX)
	require.NoError(t, sink.UpsertBackgroundTask(bgtask.Upsert{
		RowKey: "task-a", Kind: bgtask.KindSubagent, Title: "alpha", Status: bgtask.StatusRunning,
	}))

	rec := startPrivateEventRecorder(t, svc, leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_AGENTS)
	var agentLevel *leapmuxv1.AgentStateLevel
	for _, evt := range rec.snapshot() {
		if st := evt.GetStateUpdate().GetAgentState(); st != nil && st.GetAgentId() == "root-1" {
			agentLevel = st
		}
	}
	require.NotNil(t, agentLevel, "PrivateEvents bootstrap must include AgentStateLevel for root-1")
	assert.Equal(t, leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_WORKING, agentLevel.GetPublishedActivityState(),
		"a running registry row makes the agent working")

	dispatch(d, leapmuxv1connect.WorkerWatchServiceWatchEventsProcedure, &leapmuxv1.WatchEventsRequest{
		Agents: []*leapmuxv1.WatchAgentEntry{{AgentId: "root-1", ReplayId: 1}},
	}, w)

	require.Eventually(t, func() bool {
		return countCatchUpCompletes(w) == 1
	}, time.Second, 10*time.Millisecond, "FULL watch must drive exactly one catch-up replay")
	assert.False(t, streamEndedWithError(w), "watch replay must not surface a stream error")

	var start *leapmuxv1.CatchUpStart
	var startAgentID string
	for _, e := range decodeAgentEvents(w) {
		if s := e.GetCatchUpStart(); s != nil && start == nil {
			start = s
			startAgentID = e.GetAgentId()
		}
	}
	require.NotNil(t, start, "replay must include a CatchUpStart frame")
	assert.Equal(t, "root-1", startAgentID)
}

// TestReplayActivityPrecedesTheMessageBurst pins that CatchUpStart precedes the
// replayed message burst on WatchEvents while PrivateEvents bootstrap supplies
// the working activity state.
func TestReplayActivityPrecedesTheMessageBurst(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, d, w := setupTestService(t)
	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
		ID:            "root-1",
		WorkingDir:    t.TempDir(),
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
	}))
	svc.Output.processRunning = func(string) bool { return true }
	sink := newTestRootOutputSink(t, svc.Output, "root-1", leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX)
	require.NoError(t, sink.UpsertBackgroundTask(bgtask.Upsert{
		RowKey: "task-a", Kind: bgtask.KindSubagent, Title: "alpha", Status: bgtask.StatusRunning,
	}))
	// A burst for CatchUpStart to precede. Without one, any order passes.
	for i := range 3 {
		_, err := createMessageRow(ctx, svc.Queries, db.CreateMessageParams{ContentCompression: leapmuxv1.ContentCompression_CONTENT_COMPRESSION_NONE,
			ID:      fmt.Sprintf("msg-%d", i),
			AgentID: "root-1",
			Source:  leapmuxv1.MessageSource_MESSAGE_SOURCE_USER,
			Content: []byte("hello"),
		})
		require.NoError(t, err)
	}

	rec := startPrivateEventRecorder(t, svc, leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_AGENTS)
	var agentLevel *leapmuxv1.AgentStateLevel
	for _, evt := range rec.snapshot() {
		if st := evt.GetStateUpdate().GetAgentState(); st != nil && st.GetAgentId() == "root-1" {
			agentLevel = st
		}
	}
	require.NotNil(t, agentLevel)
	assert.Equal(t, leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_WORKING, agentLevel.GetPublishedActivityState())

	dispatch(d, leapmuxv1connect.WorkerWatchServiceWatchEventsProcedure, &leapmuxv1.WatchEventsRequest{
		Agents: []*leapmuxv1.WatchAgentEntry{{AgentId: "root-1", ReplayId: 1}},
	}, w)

	require.Eventually(t, func() bool {
		return countCatchUpCompletes(w) == 1
	}, time.Second, 10*time.Millisecond, "FULL watch must drive exactly one catch-up replay")

	startAt, firstMessageAt := -1, -1
	for i, e := range decodeAgentEvents(w) {
		if e.GetCatchUpStart() != nil && startAt < 0 {
			startAt = i
		}
		if e.GetAgentMessage() != nil && firstMessageAt < 0 {
			firstMessageAt = i
		}
	}
	require.GreaterOrEqual(t, startAt, 0, "replay must emit CatchUpStart")
	require.GreaterOrEqual(t, firstMessageAt, 0, "this case needs a message burst to overtake")
	assert.Less(t, startAt, firstMessageAt,
		"CatchUpStart must precede the replayed message burst")
}

// TestReplayActivityIsTheWATCHEDAgentsOwnAnswer pins the id the level derives
// against: a child's AgentStateLevel reports its own registry row (IDLE) while
// its root still rolls up a running sibling (WORKING).
func TestReplayActivityIsTheWATCHEDAgentsOwnAnswer(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, d, w := setupTestService(t)
	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
		ID:            "root-own",
		WorkingDir:    t.TempDir(),
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
	}))
	svc.Output.processRunning = func(string) bool { return true }
	settles := holdSettles(t, svc.Output)
	sink := newTestRootOutputSink(t, svc.Output, "root-own", leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX)
	childID, err := sink.EnsureChildAgent(agent.ChildAgentSpec{
		RegistryRole: bgtask.RoleChildTask,
		SpawnSpanID:  "spawn-own", ProviderChildKey: "row-own", Title: "finished child"})
	require.NoError(t, err)
	// This child is DONE while a sibling keeps running, so the two ids disagree:
	// the child is idle and the root still rolls the sibling up.
	require.NoError(t, sink.CloseBackgroundTask("row-own", bgtask.StatusSucceeded))
	require.NoError(t, sink.UpsertBackgroundTask(bgtask.Upsert{
		RowKey: "row-sibling", Kind: bgtask.KindSubagent, Title: "sibling", Status: bgtask.StatusRunning,
	}))
	// The child's close opened a settle window, and the baseline reports what was
	// PUBLISHED. Let the window close, or the level under test is the WORKING the
	// child still carries on the wire rather than the id question this case asks.
	require.Equal(t, 1, settles.close(), "the child's close opened a settle window")
	require.True(t, svc.Output.AgentActivitySnapshot("root-own", "root-own").Working(),
		"the sibling keeps the root busy, or this case proves nothing")

	rec := startPrivateEventRecorder(t, svc, leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_AGENTS)
	levels := make(map[string]*leapmuxv1.AgentStateLevel)
	for _, evt := range rec.snapshot() {
		if st := evt.GetStateUpdate().GetAgentState(); st != nil {
			levels[st.GetAgentId()] = st
		}
	}
	require.Contains(t, levels, childID)
	require.Contains(t, levels, "root-own")
	assert.Equal(t, leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_IDLE, levels[childID].GetPublishedActivityState(),
		"the finished child is idle, whatever its root rolls up")
	assert.Equal(t, leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_WORKING, levels["root-own"].GetPublishedActivityState(),
		"the root still rolls up the running sibling")

	dispatch(d, leapmuxv1connect.WorkerWatchServiceWatchEventsProcedure, &leapmuxv1.WatchEventsRequest{
		Agents: []*leapmuxv1.WatchAgentEntry{{AgentId: childID, ReplayId: 1}},
	}, w)
	require.Eventually(t, func() bool {
		return countCatchUpCompletes(w) == 1
	}, time.Second, 10*time.Millisecond, "the child's FULL watch must drive one catch-up replay")

	var start *leapmuxv1.CatchUpStart
	for _, e := range decodeAgentEvents(w) {
		if s := e.GetCatchUpStart(); s != nil && e.GetAgentId() == childID {
			start = s
			break
		}
	}
	require.NotNil(t, start, "the child's replay must carry a CatchUpStart")
}

// TestWatchChildAgentReplaysWithoutProcess pins that watching a CHILD agent
// (parent_agent_id set) replays its messages WITHOUT requiring a process.
// Children are tabless virtual transcripts fed by their root's process, so they
// never own one; the catch-up must succeed (no "agent not running" stream error)
// and must not attempt to start/resume a process for the child. The child's
// status is derived from agentProcessRunning, which resolves the root -- here
// the root is NOT running, so the child replays as INACTIVE and that is the
// expected, non-error outcome.
func TestWatchChildAgentReplaysWithoutProcess(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, d, w := setupTestService(t)

	// Root + child, linked via the OutputHandler's EnsureChildAgent (the same
	// path providers use). The child row carries parent_agent_id = root-1.
	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
		ID:            "root-2",
		WorkingDir:    t.TempDir(),
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
	}))
	rootSink := newTestRootOutputSink(t, svc.Output, "root-2", leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX)
	childID, err := rootSink.EnsureChildAgent(agent.ChildAgentSpec{
		RegistryRole: bgtask.RoleChildTask,
		SpawnSpanID:  "spawn-span-watch", ProviderChildKey: "row-key-watch", Title: "child task"})
	require.NoError(t, err)
	require.NotEmpty(t, childID)
	// The root is NOT registered with the agent manager, so agentProcessRunning
	// resolves to false for both root and child. This is the condition under
	// which a non-child watch previously had to guard against "agent not
	// running"; a child must never hit that path.

	// Seed one message into the child transcript so the replay has something to
	// ship and we can confirm the replay actually ran (not just an empty
	// catch-up).
	_, err = createMessageRow(ctx, svc.Queries, db.CreateMessageParams{ContentCompression: leapmuxv1.ContentCompression_CONTENT_COMPRESSION_NONE,
		ID:      "child-msg-1",
		AgentID: childID,
		Source:  leapmuxv1.MessageSource_MESSAGE_SOURCE_USER,
		Content: []byte("hello from child"),
	})
	require.NoError(t, err)

	// Watch the CHILD in FULL mode. The replay must succeed without a process.
	dispatch(d, leapmuxv1connect.WorkerWatchServiceWatchEventsProcedure, &leapmuxv1.WatchEventsRequest{
		Agents: []*leapmuxv1.WatchAgentEntry{{AgentId: childID, ReplayId: 1}},
	}, w)

	// The child's catch-up must converge and must NOT surface a stream error --
	// the invariant: watching a child does not error on "agent not running" and
	// does not attempt to start/resume a process for the child.
	require.Eventually(t, func() bool {
		return countCatchUpCompletes(w) == 1
	}, time.Second, 10*time.Millisecond, "child FULL watch must drive exactly one catch-up replay")
	assert.False(t, streamEndedWithError(w),
		"watching a child must not surface a stream error (children have no process)")

	// The replayed message reached the watcher, proving the replay ran for the
	// child transcript rather than short-circuiting on a missing process.
	var sawChildMessage bool
	for _, e := range decodeAgentEvents(w) {
		if am := e.GetAgentMessage(); am != nil && am.GetId() == "child-msg-1" {
			sawChildMessage = true
			break
		}
	}
	assert.True(t, sawChildMessage, "child replay must ship the child transcript's messages")

	// And no process was registered for the child -- the precondition that
	// "watching a child does not attempt to start/resume a process" holds.
	assert.False(t, svc.Agents.HasAgent(childID),
		"a child watch must not register a process for the child")
	assert.False(t, svc.Agents.HasAgent("root-2"),
		"a child watch must not register a process for the root either")
}

// TestListAgentsCarriesBothActivityAnswers pins the pair of fields, and the one
// case where they differ.
//
// A close guard reads the EXACT derivation, so it never refuses a close for work
// that already finished. A browser seeds its DISPLAY from the published one, so
// its cache matches the live events. One field cannot be both while the Worker
// debounces a settle.
func TestListAgentsCarriesBothActivityAnswers(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, d, w := setupTestService(t)
	settles := holdSettles(t, svc.Output)
	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		ID: "agent-1", WorkingDir: t.TempDir(),
	}))
	svc.Output.processRunning = func(string) bool { return true }

	// A turn runs and then ends, which opens the settle window.
	svc.Output.setTurnActive("agent-1", "agent-1", true)
	svc.Output.setTurnActive("agent-1", "agent-1", false)
	require.Len(t, settles.openWindows(), 1, "this case needs a settle in flight")

	dispatch(d, leapmuxv1connect.WorkerAgentServiceListAgentsProcedure, &leapmuxv1.ListAgentsRequest{TabIds: []string{"agent-1"}}, w)
	require.Len(t, w.responses, 1)
	var resp leapmuxv1.ListAgentsResponse
	require.NoError(t, proto.Unmarshal(w.responses[0].GetPayload(), &resp))
	require.Len(t, resp.GetAgents(), 1)
	info := resp.GetAgents()[0]

	assert.Equal(t, leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_IDLE, info.GetActivityState(),
		"the close guard reads the exact answer, so it never refuses a finished turn")
	assert.Equal(t, leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_WORKING,
		info.GetPublishedActivityState(),
		"the display reads what the client was told, so its cache matches the event stream")
}

// TestReplayFramesAreMarkedAndLiveOnesAreNot pins the flag the client's
// replay/live split now rests on.
//
// A client registers its live watch before the replay burst runs and both write
// the same stream, so arrival order cannot tell them apart. Guessing from it
// dropped a live permission prompt's badge whenever it raced a replay.
func TestReplayFramesAreMarkedAndLiveOnesAreNot(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, d, w := setupTestService(t)
	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		ID: "agent-1", WorkingDir: t.TempDir(),
	}))
	svc.Output.processRunning = func(string) bool { return true }

	dispatch(d, leapmuxv1connect.WorkerWatchServiceWatchEventsProcedure, &leapmuxv1.WatchEventsRequest{
		Agents: []*leapmuxv1.WatchAgentEntry{{AgentId: "agent-1", ReplayId: 1}},
	}, w)
	require.Eventually(t, func() bool {
		return countCatchUpCompletes(w) == 1
	}, time.Second, 10*time.Millisecond, "the FULL watch must drive one catch-up replay")

	replayed := decodeAgentEvents(w)
	require.NotEmpty(t, replayed, "this case needs a replay burst to inspect")
	for _, e := range replayed {
		assert.NotNil(t, e.GetReplay(), "every replayed frame carries the mark: %T", e.GetEvent())
	}

	// A live content frame afterwards must NOT carry Replay, or a client would
	// confuse live messages with replay frames.
	before := len(decodeAgentEvents(w))
	svc.Watchers.BroadcastAgentEvent("agent-1", testAgentEvent("agent-1"))
	require.Eventually(t, func() bool {
		return len(decodeAgentEvents(w)) > before
	}, time.Second, 10*time.Millisecond, "the live frame must reach the stream")

	live := decodeAgentEvents(w)[before:]
	for _, e := range live {
		assert.Nil(t, e.GetReplay(), "a live frame is not a replay: %T", e.GetEvent())
	}
}

func TestReplayFramesKeepTheExactAcceptedUpdateID(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	svc, dispatcher, writer := setupTestService(t)
	const ownerID = "replay-request-owner"
	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		ID: ownerID, WorkingDir: t.TempDir()}))
	svc.Output.processRunning = func(string) bool { return true }
	const firstID = uint64(1<<53 + 17)
	dispatch(dispatcher, leapmuxv1connect.WorkerWatchServiceWatchEventsProcedure, &leapmuxv1.WatchEventsRequest{UpdateId: firstID,
		Agents: []*leapmuxv1.WatchAgentEntry{{AgentId: ownerID, ReplayId: firstID}}}, writer)
	require.Eventually(t, func() bool { return countCatchUpCompletes(writer) == 1 }, 30*time.Second, time.Millisecond)
	first := decodeAgentEvents(writer)
	require.NotEmpty(t, first)
	for _, event := range first {
		assert.NotNil(t, event.GetReplay())
		assert.Equal(t, firstID, event.GetReplay().GetReplayId())
	}
	before := len(first)
	svc.Watchers.BroadcastAgentEvent(ownerID, testAgentEvent(ownerID))
	live := decodeAgentEvents(writer)[before:]
	require.NotEmpty(t, live)
	for _, event := range live {
		assert.Nil(t, event.GetReplay())
	}
	update := func(id uint64, watched bool, replayID uint64) {
		t.Helper()
		var agents []*leapmuxv1.WatchAgentEntry
		if watched {
			agents = []*leapmuxv1.WatchAgentEntry{{AgentId: ownerID, ReplayId: replayID}}
		}
		data, err := proto.Marshal(&leapmuxv1.WatchEventsRequest{UpdateId: id, Agents: agents})
		require.NoError(t, err)
		writer.deliverStreamRequest(data, false)
		waitWatchUpdateAckWhere(t, writer, func(ack *leapmuxv1.WatchUpdateAck) bool { return ack.UpdateId == id })
	}
	update(firstID+1, true, firstID)
	assert.Equal(t, 1, countCatchUpCompletes(writer), "an unchanged FULL watch starts no new replay")
	update(firstID+2, false, 0)
	before = len(decodeAgentEvents(writer))
	update(firstID+3, true, firstID+3)
	require.Eventually(t, func() bool { return countCatchUpCompletes(writer) == 2 }, 30*time.Second, time.Millisecond)
	second := decodeAgentEvents(writer)[before:]
	require.NotEmpty(t, second)
	for _, event := range second {
		assert.NotNil(t, event.GetReplay())
		assert.Equal(t, firstID+3, event.GetReplay().GetReplayId())
	}
}

type replayPageReadFailureDBTX struct {
	db.DBTX
	disabled atomic.Bool
}

func (store *replayPageReadFailureDBTX) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	if !store.disabled.Load() && strings.HasPrefix(query, "-- name: ListLatestMessagesByAgentID ") {
		return nil, errors.New("the replay page read failed")
	}
	return store.DBTX.QueryContext(ctx, query, args...)
}

func TestReplayPageReadFailureFailsTheExactWatch(t *testing.T) {
	t.Parallel()
	svc, dispatcher, writer := setupTestService(t)
	const ownerID = "replay-page-failure-owner"
	require.NoError(t, svc.Queries.CreateAgent(t.Context(), db.CreateAgentParams{
		ID: ownerID, WorkingDir: t.TempDir(),
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
	}))
	svc.Queries = db.New(&replayPageReadFailureDBTX{DBTX: svc.DB})
	dispatch(dispatcher, leapmuxv1connect.WorkerWatchServiceWatchEventsProcedure, &leapmuxv1.WatchEventsRequest{
		UpdateId: 17, Agents: []*leapmuxv1.WatchAgentEntry{{AgentId: ownerID, ReplayId: 1}},
	}, writer)
	defer writer.deliverStreamRequest(nil, true)
	require.Eventually(t, func() bool {
		return countCatchUpCompletes(writer) != 0 || streamEndedWithError(writer)
	}, 30*time.Second, time.Millisecond, "the page read must reach an explicit replay outcome")
	assert.Zero(t, countCatchUpCompletes(writer), "a failed page cannot complete catch-up")
	var failure *leapmuxv1.InnerStreamMessage
	for _, stream := range writer.streamsSnapshot() {
		if stream.GetError() != nil {
			failure = stream
			break
		}
	}
	if assert.NotNil(t, failure, "a failed page must reach the stream's error handler") {
		assert.True(t, failure.GetEnd())
		assert.Equal(t, int32(codes.Internal), failure.GetError().GetCode())
	}
	assert.Eventually(t, func() bool {
		return len(svc.Watchers.AgentWatchesForChannel(writer.ChannelID())) == 0
	}, 30*time.Second, time.Millisecond, "the failed watch must release its exact registrations")
}

type replayErrorReplacementWriter struct {
	*testResponseWriter
	onError func()
	once    sync.Once
}

func (writer *replayErrorReplacementWriter) SendError(code int32, message string) error {
	writer.once.Do(writer.onError)
	return writer.testResponseWriter.SendError(code, message)
}

func TestReplayPreparationFailurePreservesReplacementWatch(t *testing.T) {
	t.Parallel()
	svc, _, oldWriter := setupTestService(t)
	const ownerID = "replay-replacement-owner"
	require.NoError(t, svc.Queries.CreateAgent(t.Context(), db.CreateAgentParams{
		ID: ownerID, WorkingDir: t.TempDir(), AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
	}))
	faultDB := &replayPageReadFailureDBTX{DBTX: svc.DB}
	svc.Queries = db.New(faultDB)
	caller := channel.LocalAgentCaller(userid.MustNew("user-1"))
	replacementWriter := &testResponseWriter{channelID: oldWriter.ChannelID()}
	var replacement *watchSession
	writer := &replayErrorReplacementWriter{testResponseWriter: oldWriter, onError: func() {
		faultDB.disabled.Store(true)
		replacement = newWatchSession(context.Background(), svc, caller, replacementWriter)
		replacement.apply(&leapmuxv1.WatchEventsRequest{
			UpdateId: 18,
			Agents: []*leapmuxv1.WatchAgentEntry{{
				AgentId:  ownerID,
				Replay:   leapmuxv1.WatchReplayMode_WATCH_REPLAY_MODE_AFTER_CURSOR,
				ReplayId: 2,
			}},
		})
	}}
	failed := newWatchSession(context.Background(), svc, caller, writer)
	defer failed.OnCancel()
	failed.submit(&leapmuxv1.WatchEventsRequest{UpdateId: 17, Agents: []*leapmuxv1.WatchAgentEntry{{AgentId: ownerID, ReplayId: 1}}})
	completed := make(chan struct{})
	go failed.run(func() { close(completed) })
	select {
	case <-completed:
	case <-time.After(30 * time.Second):
		failed.OnCancel()
		<-completed
		t.Fatal("the failed replay did not release its watch session")
	}
	require.NotNil(t, replacement)
	defer replacement.OnCancel()
	assert.True(t, svc.Watchers.isOwner(replacement.channelID, replacement.sessionID))
	assert.False(t, svc.Watchers.isOwner(failed.channelID, failed.sessionID))
	watches := svc.Watchers.AgentWatchesForChannel(oldWriter.ChannelID())
	require.Contains(t, watches, ownerID)
	assert.Equal(t, uint64(2), watches[ownerID].replay.replayID)
	assert.Zero(t, countCatchUpCompletes(oldWriter))
	assert.Len(t, oldWriter.rejections(), 1, "the failed replay must report its failure")
	ack := lastWatchUpdateAck(t, replacementWriter)
	require.NotNil(t, ack)
	assert.Equal(t, uint64(18), ack.UpdateId)
	assert.Empty(t, ack.RejectedAgents)
	assert.False(t, streamEndedWithError(replacementWriter))
}

// parkingStreamWriter stands in for a watcher whose transport cannot take the
// session's End frame, so the session goroutine parks inside SendStream on the
// cancel path -- the state whose join WaitHandlers exists to cover.
type parkingStreamWriter struct {
	*testResponseWriter
	release chan struct{}
	parked  chan struct{}
}

func (w *parkingStreamWriter) SendStream(ctx context.Context, msg *leapmuxv1.InnerStreamMessage) error {
	if msg.GetEnd() {
		close(w.parked)
		<-w.release
		return nil
	}
	return w.testResponseWriter.SendStream(ctx, msg)
}

// A watch session applies replay inside its handler and reads the database.
// The dispatcher joins the complete handler, so it must not return
// while the session goroutine is still writing.
func TestDispatcherWaitHandlersJoinsARunningWatchSession(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		ctx := context.Background()
		svc, d, _ := setupTestService(t)
		require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
			AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
			ID:            "agent-1", WorkingDir: "/tmp",
		}))
		release := make(chan struct{})
		var releaseOnce sync.Once
		releaseFn := func() { releaseOnce.Do(func() { close(release) }) }
		t.Cleanup(releaseFn)
		w := &parkingStreamWriter{
			testResponseWriter: newTestWriter(),
			release:            release,
			parked:             make(chan struct{}),
		}

		payload, err := proto.Marshal(&leapmuxv1.WatchEventsRequest{
			Agents: []*leapmuxv1.WatchAgentEntry{{AgentId: "agent-1", ReplayId: 1}},
		})
		require.NoError(t, err)
		d.DispatchAsync(context.Background(), channel.LocalAgentCaller(userid.MustNew("user-1")),
			&leapmuxv1.InnerRpcRequest{
				Method:  leapmuxv1connect.WorkerWatchServiceWatchEventsProcedure,
				Payload: payload,
			}, w)
		waitAgentWatchCount(t, svc, "agent-1", 1)

		// Ending the session context makes run send the End frame, which the
		// writer parks.
		w.deliverStreamRequest(nil, true)
		select {
		case <-w.parked:
		case <-time.After(30 * time.Second):
			t.Fatal("the session never reached its End frame")
		}

		waited := make(chan bool, 1)
		go func() { waited <- d.WaitHandlers(time.Second) }()
		synctest.Wait()
		select {
		case joined := <-waited:
			t.Fatalf("WaitHandlers returned while the session was parked: %v", joined)
		default:
		}

		releaseFn()
		assert.True(t, <-waited, "the released session joins inside the budget")
	})
}

func TestWatchEventsRequestCancellationJoinsItsHandler(t *testing.T) {
	t.Parallel()
	svc, dispatcher, writer := setupTestService(t)
	createClaimTestAgent(t, svc, "request-canceled-watch")
	payload, err := proto.Marshal(&leapmuxv1.WatchEventsRequest{Agents: []*leapmuxv1.WatchAgentEntry{{AgentId: "request-canceled-watch", ReplayId: 1}}})
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	dispatcher.DispatchAsync(ctx, channel.LocalAgentCaller(userid.MustNew("user-1")), &leapmuxv1.InnerRpcRequest{
		Method: leapmuxv1connect.WorkerWatchServiceWatchEventsProcedure, Payload: payload,
	}, writer)
	waitAgentWatchCount(t, svc, "request-canceled-watch", 1)
	cancel()
	require.True(t, dispatcher.WaitHandlers(30*time.Second), "request cancellation must end the watch without a client cancel frame")
	assert.False(t, svc.Watchers.agents.hasEntity("request-canceled-watch"))
	writer.mu.Lock()
	controller := writer.streamCtrl
	writer.mu.Unlock()
	assert.Nil(t, controller, "handler must release its stream binding")
	assert.Empty(t, svc.Watchers.channelOwners)
}

func TestSessionInfoReplayEventsIncludesRunningToolTailsAndOpenPermissionChecks(t *testing.T) {
	t.Parallel()

	svc, sink, _ := newSessionInfoServiceFixture(t)
	sink.UpdateSessionID("sess-1")
	sink.OpenSpan("S1", "")
	sink.OpenSpan("S2", "")
	sink.CloseSpan("S2")

	sink.ReportProgress(agent.OutputTailProgress("S1", "still running tail", true))
	sink.ReportProgress(agent.OutputTailProgress("S2", "closed span tail", false))
	sink.BroadcastSessionInfo(permissionCheckInfo("sess-1", "S1", true))
	sink.BroadcastSessionInfo(permissionCheckInfo("sess-1", "S2", true))

	require.NoError(t, sink.PersistTurnEnd(agent.MessageContent{Original: []byte(`{"type":"agent_end"}`)}, agent.SpanInfo{}))

	// After PersistTurnEnd, S1's tail and permission check replay while S2's permission check was pruned.
	events := svc.Output.SessionInfoReplayEvents("agent-1")
	var replayedTails []map[string]any
	var replayedChecks []map[string]any
	for _, ev := range events {
		info := replayedSessionInfo(t, ev)
		running, ok := info[contracts.SessionInfoKeyRunningTool].(map[string]any)
		if !ok {
			continue
		}
		if _, hasTail := running[contracts.RunningToolFieldOutputTail]; hasTail {
			replayedTails = append(replayedTails, running)
		}
		if _, hasCheck := running[contracts.RunningToolFieldPermissionCheck]; hasCheck {
			replayedChecks = append(replayedChecks, running)
		}
	}
	require.Len(t, replayedTails, 2)
	assert.Equal(t, "S1", replayedTails[0][contracts.RunningToolFieldSpanId])
	assert.Equal(t, "still running tail", replayedTails[0][contracts.RunningToolFieldOutputTail])
	assert.Equal(t, true, replayedTails[0][contracts.RunningToolFieldOutputTruncated])
	require.Len(t, replayedChecks, 1, "PersistTurnEnd must prune closed S2 while retaining open S1")
	assert.Equal(t, "S1", replayedChecks[0][contracts.RunningToolFieldSpanId])
	assert.Equal(t, true, replayedChecks[0][contracts.RunningToolFieldPermissionCheck])

	// CloseSpan(S1) clears S1's tail and permission check.
	sink.CloseSpan("S1")
	for _, ev := range svc.Output.SessionInfoReplayEvents("agent-1") {
		info := replayedSessionInfo(t, ev)
		running, ok := info[contracts.SessionInfoKeyRunningTool].(map[string]any)
		if ok {
			assert.NotEqual(t, "S1", running[contracts.RunningToolFieldSpanId])
		}
	}

	// ResetSpans clears any remaining permission checks.
	sink.OpenSpan("S3", "")
	sink.BroadcastSessionInfo(permissionCheckInfo("sess-1", "S3", true))
	sink.ResetSpans()
	for _, ev := range svc.Output.SessionInfoReplayEvents("agent-1") {
		info := replayedSessionInfo(t, ev)
		running, ok := info[contracts.SessionInfoKeyRunningTool].(map[string]any)
		if ok {
			_, hasCheck := running[contracts.RunningToolFieldPermissionCheck]
			assert.False(t, hasCheck, "ResetSpans must clear cached permission checks")
		}
	}
}

type initialPageWriter struct {
	*testResponseWriter
	budget int
	reject func(*leapmuxv1.AgentEvent) bool
}

func (w *initialPageWriter) MaxPayloadBudget() int { return w.budget }
func (w *initialPageWriter) SendStream(ctx context.Context, m *leapmuxv1.InnerStreamMessage) error {
	var response leapmuxv1.WatchEventsResponse
	if err := proto.Unmarshal(m.Payload, &response); err != nil {
		return err
	}
	if w.reject != nil && w.reject(response.GetAgentEvent()) {
		return channel.ErrMessageRejected
	}
	return w.testResponseWriter.SendStream(ctx, m)
}

func TestWatchEventsInitialPage(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"page", "empty", "options", "oversize", "unknown tail"} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			const id = "agent"
			var unknown atomic.Bool
			svc, _, w := setupTestService(t, withQueryRewrite(func(query string) string {
				if unknown.Load() && strings.Contains(query, "GetMaxSeqByAgentID") {
					return "SELECT broken_tail"
				}
				return query
			}))
			if mode == "empty" {
				seedAgent(t, svc, id)
			} else {
				createReplayIdentityRows(t, svc, id)
			}
			seedAgent(t, svc, "peer")
			seedTerminal(t, svc, "terminal")
			_, err := svc.InputQueue.SetPaused(t.Context(), id, true)
			require.NoError(t, err)
			_, err = svc.InputQueue.Enqueue(t.Context(), inputqueue.NewItem{ID: "queued", AgentID: id, Text: "pending", Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE})
			require.NoError(t, err)
			writer := &initialPageWriter{testResponseWriter: w}
			failed := mode == "options" || mode == "unknown tail"
			if failed {
				writer.reject = func(event *leapmuxv1.AgentEvent) bool {
					if event.GetAgentId() != id || event.GetOptionGroupsChanged() == nil {
						return false
					}
					_, err := svc.DB.ExecContext(t.Context(), "DELETE FROM messages WHERE agent_id=?", id)
					require.NoError(t, err)
					unknown.Store(mode == "unknown tail")
					return true
				}
			}
			if mode == "oversize" {
				writer.budget = 95
			}
			session := newWatchSession(t.Context(), svc, channel.LocalAgentCaller(userid.MustNew("user-1")), writer)
			defer session.OnCancel()
			session.apply(&leapmuxv1.WatchEventsRequest{Agents: []*leapmuxv1.WatchAgentEntry{
				{AgentId: id, ReplayId: 9, Replay: leapmuxv1.WatchReplayMode_WATCH_REPLAY_MODE_INITIAL_PAGE, ReplayPageLimit: new(uint32(2))},
				{AgentId: "peer", ReplayId: 10},
			}, Terminals: []*leapmuxv1.WatchTerminalEntry{{TerminalId: "terminal"}}})
			var page *leapmuxv1.ListAgentMessagesResponse
			var refusal *leapmuxv1.CatchUpComplete
			var completed, other, queue, refusals int
			for _, event := range decodeAgentEvents(w) {
				if event.GetAgentId() == "peer" {
					if event.GetCatchUpComplete() != nil {
						other++
					}
					continue
				}
				assert.Equal(t, uint64(9), event.GetReplay().GetReplayId())
				assert.Equal(t, id, event.GetReplay().GetAgentId())
				assert.Nil(t, event.GetAgentMessage())
				if event.GetInitialPage() != nil {
					assert.Nil(t, page)
					page = event.GetInitialPage()
				}
				if event.GetCatchUpComplete() != nil {
					completed++
				}
				if event.GetInitialReplayFailed() != nil {
					if failed {
						assert.Equal(t, 1, queue, "the queue must precede refusal")
					}
					refusals++
					refusal = event.GetInitialReplayFailed()
				}
				if event.GetInputQueueChanged() != nil {
					if mode != "oversize" {
						assert.NotNil(t, page, "the page must precede the queue")
					}
					queue++
					assert.Len(t, event.GetInputQueueChanged().GetSnapshot().GetItems(), 1)
				}
			}
			assert.Equal(t, 1, other)
			require.True(t, session.current())
			require.Len(t, svc.Watchers.AgentWatchesForChannel(w.ChannelID()), 2)
			require.Len(t, svc.Watchers.TerminalWatchesForChannel(w.ChannelID()), 1)
			if failed || mode == "oversize" {
				require.Equal(t, 1, refusals)
				assert.Zero(t, completed)
				assert.Equal(t, new(int64(3)), refusal.StartTailSeq)
				if mode == "unknown tail" {
					assert.Nil(t, refusal.LatestSeq)
				} else if failed {
					assert.Equal(t, new(int64(0)), refusal.LatestSeq)
				}
			} else {
				assert.Equal(t, 1, completed)
				assert.Zero(t, refusals)
			}
			// A refusal ends just this replay. Test actual deliveries, including
			// the other two registrations that share this transport.
			for _, agentID := range []string{id, "peer"} {
				svc.Watchers.BroadcastAgentEvent(agentID, &leapmuxv1.AgentEvent{
					AgentId: agentID,
					Event: &leapmuxv1.AgentEvent_AgentMessage{
						AgentMessage: &leapmuxv1.AgentChatMessage{Id: "live", Seq: 4},
					},
				})
			}
			svc.Watchers.BroadcastTerminalEvent("terminal", &leapmuxv1.TerminalEvent{
				TerminalId: "terminal",
				Event: &leapmuxv1.TerminalEvent_Data{
					Data: &leapmuxv1.TerminalData{Data: []byte("live")},
				},
			})
			var live []string
			for _, frame := range w.streamsSnapshot() {
				var response leapmuxv1.WatchEventsResponse
				require.NoError(t, proto.Unmarshal(frame.Payload, &response))
				if a := response.GetAgentEvent(); a.GetAgentMessage().GetId() == "live" {
					require.Nil(t, a.Replay)
					live = append(live, a.AgentId)
				}
				if term := response.GetTerminalEvent(); string(term.GetData().GetData()) == "live" {
					live = append(live, term.TerminalId)
				}
			}
			require.ElementsMatch(t, []string{id, "peer", "terminal"}, live)
			if mode == "oversize" {
				assert.Nil(t, page)
				return
			}
			require.NotNil(t, page)
			assert.Equal(t, 1, queue)
			require.NotNil(t, page.Todos)
			require.NotNil(t, page.BackgroundTasks)
			require.NotNil(t, page.Goal)
			if mode == "empty" {
				assert.Empty(t, page.Messages)
				assert.False(t, page.HasMore)
				assert.Equal(t, new(int64(0)), page.LatestSeq)
			} else {
				require.Len(t, page.Messages, 2)
				assert.True(t, page.HasMore)
				assert.Equal(t, int64(2), page.Messages[0].Seq)
				assert.Equal(t, int64(3), page.Messages[1].Seq)
			}
		})
	}
}

func TestWatchEventsInitialPageBudget(t *testing.T) {
	t.Parallel()
	latest := &leapmuxv1.AgentChatMessage{Id: "latest", Seq: 3, Content: make([]byte, 130)}
	page := &leapmuxv1.ListAgentMessagesResponse{Messages: []*leapmuxv1.AgentChatMessage{latest}, HasMore: true}
	frame := &leapmuxv1.WatchEventsResponse{Event: &leapmuxv1.WatchEventsResponse_AgentEvent{AgentEvent: &leapmuxv1.AgentEvent{
		AgentId: "agent", Replay: &leapmuxv1.ReplayOrigin{AgentId: "agent", ReplayId: 12345}, Event: &leapmuxv1.AgentEvent_InitialPage{InitialPage: page},
	}}}
	budget := proto.Size(frame)
	page.HasMore = false
	page.Messages = []*leapmuxv1.AgentChatMessage{{Id: "first", Seq: 1}, {Id: "second", Seq: 2}, latest}
	require.True(t, fitInitialPage(frame, budget))
	require.Len(t, page.Messages, 1)
	assert.Same(t, latest, page.Messages[0])
	assert.True(t, page.HasMore)
	assert.Equal(t, budget, proto.Size(frame))
	assert.False(t, fitInitialPage(frame, budget-1))
}

func TestWatchEventsInitialPageRefusalFailureRetiresStream(t *testing.T) {
	t.Parallel()
	svc, _, w := setupTestService(t)
	seedAgent(t, svc, "agent")
	var refused int
	writer := &initialPageWriter{testResponseWriter: w, reject: func(a *leapmuxv1.AgentEvent) bool {
		if a.GetInitialReplayFailed() != nil {
			refused++
			return true
		}
		return a.GetInitialPage() != nil
	}}
	s := newWatchSession(t.Context(), svc, channel.LocalAgentCaller(userid.MustNew("user-1")), writer)
	defer s.OnCancel()
	s.apply(&leapmuxv1.WatchEventsRequest{Agents: []*leapmuxv1.WatchAgentEntry{{AgentId: "agent", ReplayId: 1, Replay: leapmuxv1.WatchReplayMode_WATCH_REPLAY_MODE_INITIAL_PAGE}}})
	assert.Equal(t, 1, refused)
	assert.False(t, s.current())
	assert.Zero(t, countCatchUpCompletes(w))
}

func TestReplayAfterRejectedRow(t *testing.T) {
	t.Parallel()
	svc, _, w := setupTestService(t)
	rows := createReplayIdentityRows(t, svc, "agent")
	writer := &initialPageWriter{testResponseWriter: w, reject: func(event *leapmuxv1.AgentEvent) bool {
		return event.GetAgentMessage().GetSeq() == rows[1].Seq
	}}
	session := newWatchSession(t.Context(), svc, channel.LocalAgentCaller(userid.MustNew("user-1")), writer)
	defer session.OnCancel()
	session.apply(&leapmuxv1.WatchEventsRequest{Agents: []*leapmuxv1.WatchAgentEntry{{
		AgentId: "agent", ReplayId: 1, Replay: leapmuxv1.WatchReplayMode_WATCH_REPLAY_MODE_AFTER_CURSOR, CursorSeq: rows[0].Seq,
	}}})
	var received []int64
	for _, evt := range decodeAgentEvents(w) {
		if msg := evt.GetAgentMessage(); msg.GetSeq() > 0 {
			received = append(received, msg.Seq)
			assert.Equal(t, rows[1].Seq, evt.GetReplay().GetPreviousSeq())
		}
	}
	assert.Equal(t, []int64{rows[2].Seq}, received)
	assert.Equal(t, 1, countCatchUpCompletes(w))
}

func TestWatchEventsRetainedTerminalResync(t *testing.T) {
	t.Parallel()
	svc, _, w := setupTestService(t)
	seedTerminal(t, svc, "term")
	session := newWatchSession(t.Context(), svc, channel.LocalAgentCaller(userid.MustNew("user-1")), w)
	defer session.OnCancel()
	for i, request := range []struct {
		resync uint64
		want   int
	}{{0, 1}, {7, 2}, {7, 2}, {0, 2}, {8, 3}} {
		session.apply(&leapmuxv1.WatchEventsRequest{
			UpdateId:  uint64(i + 1),
			Terminals: []*leapmuxv1.WatchTerminalEntry{{TerminalId: "term", ResyncId: request.resync}},
		})
		frames := collectTerminalData(t, w, "term")
		require.Len(t, frames, request.want)
		require.True(t, frames[len(frames)-1].ReplayComplete)
	}
}

func TestRetainQuakeScreenDuringAck(t *testing.T) {
	t.Parallel()
	svc, _, w := setupTestService(t)
	const id = "quake"
	dir := t.TempDir()
	_, created := svc.QuakeTerminals.RegisterOrAdopt(QuakeTerminal{ID: id, WorkingDir: dir})
	require.True(t, created)
	require.NoError(t, svc.Terminals.StartTerminal(t.Context(), terminal.Options{
		ID: id, Shell: testutil.TestShell(), WorkingDir: dir, Cols: 80, Rows: 24,
	}, func(terminal.Output) {}, nil))
	testutil.RegisterTerminalCleanup(t, svc.Terminals, id)
	require.True(t, svc.Terminals.AppendOutput(id, []byte("last screen")))
	writer := &replayIdentityWriter{testResponseWriter: w, onSend: func(frame *leapmuxv1.InnerStreamMessage) {
		var response leapmuxv1.WatchEventsResponse
		if proto.Unmarshal(frame.Payload, &response) == nil && response.GetUpdateAck() != nil {
			svc.closeQuakeTerminal(id)
		}
	}}
	s := newWatchSession(t.Context(), svc, channel.LocalAgentCaller(userid.MustNew("user-1")), writer)
	defer s.OnCancel()
	s.apply(&leapmuxv1.WatchEventsRequest{Terminals: []*leapmuxv1.WatchTerminalEntry{{TerminalId: id}}})
	frames := collectTerminalData(t, w, id)
	require.Len(t, frames, 1)
	assert.Contains(t, string(frames[0].Data), "last screen")
}

func TestColdSplitLoadsPeerWhileRootIsBlocked(t *testing.T) {
	t.Parallel()
	svc, _, child, root := setupChildAgentTest(t)
	seedAgent(t, svc, "peer")
	peerPage := make(chan struct{}, 1)
	writer := &replayIdentityWriter{testResponseWriter: newTestWriter(), onSend: func(frame *leapmuxv1.InnerStreamMessage) {
		var response leapmuxv1.WatchEventsResponse
		if proto.Unmarshal(frame.Payload, &response) == nil && response.GetAgentEvent().GetAgentId() == "peer" && response.GetAgentEvent().GetInitialPage() != nil {
			peerPage <- struct{}{}
		}
	}}
	session := newWatchSession(t.Context(), svc, channel.LocalAgentCaller(userid.MustNew("user-1")), writer)
	defer session.OnCancel()
	cache := svc.Output.todoCache(root)
	cache.Mu.Lock()
	done := make(chan struct{})
	go func() {
		defer close(done)
		session.apply(&leapmuxv1.WatchEventsRequest{Agents: []*leapmuxv1.WatchAgentEntry{
			{AgentId: child, ReplayId: 1, Replay: leapmuxv1.WatchReplayMode_WATCH_REPLAY_MODE_INITIAL_PAGE},
			{AgentId: "peer", ReplayId: 1, Replay: leapmuxv1.WatchReplayMode_WATCH_REPLAY_MODE_INITIAL_PAGE},
		}})
	}()
	ctx := testutil.DeadlineContext(t)
	select {
	case <-peerPage:
	case <-ctx.Done():
		t.Error("the peer page waited for another agent's root")
	}
	cache.Mu.Unlock()
	<-done
	assert.Equal(t, 2, countCatchUpCompletes(writer.testResponseWriter))
}

// A transient root read can fail after the child page has already arrived.
func TestInitialReplayRecoversRootRead(t *testing.T) {
	t.Parallel()
	svc, _, childID, rootID := setupChildAgentTest(t)
	child, err := svc.Queries.GetAgentByID(t.Context(), childID)
	require.NoError(t, err)
	svc.Output.WaitActivityRefreshes()
	svc.Output.bgtasks.Delete(rootID)
	fault := &failFirstTaskRead{DBTX: svc.DB}
	svc.Output.queries = db.New(fault)
	writer := &testResponseWriter{channelID: "failed-root"}
	sink := newReplaySink(writer, 9, nil, nil)
	sink.initial = true
	svc.replayAgentCatchUp(sink, &leapmuxv1.WatchAgentEntry{AgentId: childID}, child)
	var pages, lists, completed int
	for _, event := range decodeAgentEvents(writer) {
		if event.GetInitialPage() != nil {
			pages++
		}
		if tasks := event.GetBackgroundTasksChanged(); tasks != nil {
			require.Equal(t, 1, pages)
			require.Equal(t, rootID, event.GetAgentId())
			require.Equal(t, childID, event.GetReplay().GetAgentId())
			require.Equal(t, uint64(9), event.GetReplay().GetReplayId())
			require.Equal(t, replayReadFailed, event.GetReplay().GetRecoveryReason())
			require.NotEmpty(t, tasks.GetTasks())
			lists++
		}
		if event.GetCatchUpComplete() != nil {
			completed++
		}
	}
	require.True(t, fault.failed.Load())
	assert.Equal(t, 1, pages)
	assert.Equal(t, 1, lists)
	assert.Equal(t, 1, completed)
}

type failFirstTaskRead struct {
	db.DBTX
	failed atomic.Bool
}

func (f *failFirstTaskRead) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	if strings.Contains(query, "ListActiveAgentBackgroundTasksByKind") && !f.failed.Swap(true) {
		return nil, errInjectedDBFault
	}
	return f.DBTX.QueryContext(ctx, query, args...)
}

func TestInitialReplayRecoversOnlyRejectedSessionEvent(t *testing.T) {
	t.Parallel()
	svc, output, _ := newSessionInfoServiceFixture(t)
	output.UpdateSessionID("sess")
	for _, span := range []string{"one", "two"} {
		output.OpenSpan(span, "")
		output.BroadcastSessionInfo(permissionCheckInfo("sess", span, true))
	}
	row, err := svc.Queries.GetAgentByID(t.Context(), "agent-1")
	require.NoError(t, err)
	writer := &initialPageWriter{testResponseWriter: &testResponseWriter{channelID: "failed-session"}}
	var rejected bool
	writer.reject = func(event *leapmuxv1.AgentEvent) bool {
		if event.GetAgentMessage() == nil || rejected {
			return false
		}
		tool, _ := replayedSessionInfo(t, event)[contracts.SessionInfoKeyRunningTool].(map[string]any)
		rejected = tool[contracts.RunningToolFieldSpanId] == "one" && tool[contracts.RunningToolFieldPermissionCheck] == true
		return rejected
	}
	sink := newReplaySink(writer, 7, nil, nil)
	sink.initial = true
	svc.replayAgentCatchUp(sink, &leapmuxv1.WatchAgentEntry{AgentId: row.ID}, row)
	require.True(t, rejected)
	var checks []string
	for _, event := range decodeAgentEvents(writer.testResponseWriter) {
		if event.GetAgentMessage() == nil {
			continue
		}
		tool, _ := replayedSessionInfo(t, event)[contracts.SessionInfoKeyRunningTool].(map[string]any)
		if tool[contracts.RunningToolFieldPermissionCheck] == true {
			checks = append(checks, tool[contracts.RunningToolFieldSpanId].(string))
		}
	}
	assert.ElementsMatch(t, []string{"one", "two"}, checks)
}

func TestInitialReplayListBudget(t *testing.T) {
	t.Parallel()
	for _, oversizedRow := range []bool{false, true} {
		t.Run(fmt.Sprintf("oversizedRow=%t", oversizedRow), func(t *testing.T) {
			t.Parallel()
			writer := &initialPageWriter{testResponseWriter: &testResponseWriter{channelID: "list"}, budget: 160}
			sink := newReplaySink(writer, 12, nil, nil)
			sink.initial = true
			todos := []*leapmuxv1.TodoItem{{Id: "a", Content: strings.Repeat("a", 80)}, {Id: "b", Content: strings.Repeat("b", 80)}}
			if oversizedRow {
				todos[1].Content = strings.Repeat("b", 300)
			}
			broadcastReplayAgentEvent(sink, "child", &leapmuxv1.AgentEvent{
				AgentId: "root", Event: &leapmuxv1.AgentEvent_TodosChanged{TodosChanged: &leapmuxv1.AgentTodoSnapshot{Todos: todos}},
			})
			broadcastReplayAgentEvent(sink, "child", &leapmuxv1.AgentEvent{
				AgentId: "child", Event: &leapmuxv1.AgentEvent_CatchUpComplete{CatchUpComplete: &leapmuxv1.CatchUpComplete{}},
			})
			for _, frame := range writer.streamsSnapshot() {
				require.LessOrEqual(t, len(frame.Payload), writer.budget)
			}
			events := decodeAgentEvents(writer.testResponseWriter)
			require.NotEmpty(t, events)
			last := events[len(events)-1]
			if oversizedRow {
				parts := last.GetInitialReplayFailed().GetFailedParts()
				require.Len(t, parts, 1)
				assert.Equal(t, "root", parts[0].OwnerId)
				assert.Equal(t, leapmuxv1.ReplayFailure_PART_TODOS, parts[0].Part)
				assert.Equal(t, leapmuxv1.ReplayFailureReason_REPLAY_FAILURE_REASON_DELIVERY_REJECTED, parts[0].Reason)
				return
			}
			require.Len(t, events, 3)
			for i, event := range events[:2] {
				var part leapmuxv1.AgentTodoSnapshot
				require.NoError(t, proto.Unmarshal(event.GetTodosPart(), &part))
				require.Len(t, part.Todos, 1)
				assert.True(t, proto.Equal(todos[i], part.Todos[0]))
				assert.Equal(t, i == 0, event.Replay.ListContinues)
				assert.Equal(t, leapmuxv1.ReplayFailureReason_REPLAY_FAILURE_REASON_DELIVERY_REJECTED, event.Replay.RecoveryReason)
			}
			assert.NotNil(t, last.GetCatchUpComplete())
		})
	}
}

func TestInitialReplaySessionBudget(t *testing.T) {
	t.Parallel()
	writer := &initialPageWriter{testResponseWriter: &testResponseWriter{channelID: "session"}, budget: 300}
	sink := newReplaySink(writer, 18, nil, nil)
	sink.initial = true
	var tail strings.Builder
	for i := range 300 {
		fmt.Fprintf(&tail, "行%d\n", i)
	}
	broadcastReplayAgentEvent(sink, "child", sessionInfoEvent("child", map[string]any{
		contracts.SessionInfoKeyRunningTool: runningToolTailPayload("tool", "session", tail.String(), false),
		"other":                             "retained",
	}))
	require.Empty(t, sink.failedParts)
	for _, frame := range writer.streamsSnapshot() {
		require.LessOrEqual(t, len(frame.Payload), writer.budget)
	}
	events := decodeAgentEvents(writer.testResponseWriter)
	require.Len(t, events, 2)
	updates := make(map[string]any)
	for _, event := range events {
		require.Equal(t, replayRejected, event.GetReplay().GetRecoveryReason())
		maps.Copy(updates, replayedSessionInfo(t, event))
	}
	assert.Equal(t, "retained", updates["other"])
	tool := updates[contracts.SessionInfoKeyRunningTool].(map[string]any)
	assert.Equal(t, true, tool[contracts.RunningToolFieldOutputTruncated])
	assert.Equal(t, "tool", tool[contracts.RunningToolFieldSpanId])
	text := tool[contracts.RunningToolFieldOutputTail].(string)
	assert.NotEmpty(t, text)
	assert.True(t, strings.HasSuffix(tail.String(), text))
}

func TestInitialReplayPageKeepsTranscriptWhenListDoesNotFit(t *testing.T) {
	t.Parallel()
	writer := &initialPageWriter{testResponseWriter: &testResponseWriter{channelID: "page"}, budget: 150}
	sink := newReplaySink(writer, 4, nil, nil)
	sink.initial = true
	page := &leapmuxv1.ListAgentMessagesResponse{
		Messages: []*leapmuxv1.AgentChatMessage{{Id: "message", Seq: 1}},
		Todos:    &leapmuxv1.AgentTodoSnapshot{Todos: []*leapmuxv1.TodoItem{{Content: strings.Repeat("a", 200)}}},
	}
	broadcastReplayAgentEvent(sink, "root", &leapmuxv1.AgentEvent{AgentId: "root", Event: &leapmuxv1.AgentEvent_InitialPage{InitialPage: page}})
	events := decodeAgentEvents(writer.testResponseWriter)
	require.Len(t, events, 1)
	got := events[0].GetInitialPage()
	require.Len(t, got.GetMessages(), 1)
	assert.Equal(t, "message", got.Messages[0].Id)
	assert.Nil(t, got.GetTodos())
	assert.Nil(t, page.Todos, "the next list read must see that this snapshot did not land")
}

func TestInitialReplayReportsPersistentReadFailure(t *testing.T) {
	t.Parallel()
	svc, _, childID, rootID := setupChildAgentTest(t)
	child, err := svc.Queries.GetAgentByID(t.Context(), childID)
	require.NoError(t, err)
	svc.Output.WaitActivityRefreshes()
	svc.Output.bgtasks.Delete(rootID)
	svc.Output.queries = db.New(&faultingDBTX{real: svc.DB, failSubstr: "ListActiveAgentBackgroundTasksByKind"})
	writer := &testResponseWriter{channelID: "persistent"}
	sink := newReplaySink(writer, 8, nil, nil)
	sink.initial = true
	svc.replayAgentCatchUp(sink, &leapmuxv1.WatchAgentEntry{AgentId: childID}, child)
	events := decodeAgentEvents(writer)
	require.NotEmpty(t, events)
	last := events[len(events)-1]
	require.Equal(t, childID, last.AgentId)
	parts := last.GetInitialReplayFailed().GetFailedParts()
	require.Len(t, parts, 1)
	assert.Equal(t, rootID, parts[0].OwnerId)
	assert.Equal(t, leapmuxv1.ReplayFailure_PART_BACKGROUND_TASKS, parts[0].Part)
	assert.Equal(t, replayReadFailed, parts[0].Reason)
}

func TestInitialReplayListAccounting(t *testing.T) {
	t.Parallel()
	list := &leapmuxv1.AgentTodoSnapshot{Todos: []*leapmuxv1.TodoItem{
		{Id: "a", Content: strings.Repeat("a", 80)},
		{Id: "b", Content: strings.Repeat("b", 80)},
	}}
	whole, err := proto.Marshal(list)
	require.NoError(t, err)
	for _, excess := range []int{0, 1} {
		writer := &initialPageWriter{testResponseWriter: &testResponseWriter{channelID: "limit"}, budget: 160}
		sink := newReplaySink(writer, 9, nil, nil)
		event := &leapmuxv1.AgentEvent{AgentId: "root", Replay: &leapmuxv1.ReplayOrigin{AgentId: "child", ReplayId: 9, RecoveryReason: replayRejected}}
		resp := &leapmuxv1.WatchEventsResponse{Event: &leapmuxv1.WatchEventsResponse_AgentEvent{AgentEvent: event}}
		ok := sink.sendReplayList(resp, list, len(whole)-excess, func(data []byte) {
			event.Event = &leapmuxv1.AgentEvent_TodosPart{TodosPart: data}
		})
		assert.Equal(t, excess == 0, ok)
		frames := decodeAgentEvents(writer.testResponseWriter)
		if excess != 0 {
			require.Empty(t, frames)
			continue
		}
		require.Len(t, frames, 2)
		assert.Equal(t, whole, append(frames[0].GetTodosPart(), frames[1].GetTodosPart()...))
		payloads := writer.streamsSnapshot()
		assert.Greater(t, len(payloads[0].Payload)+len(payloads[1].Payload), len(whole))
	}
}
