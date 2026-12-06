package service

import (
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/quartz"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/channel"
)

type artifactCommitClock struct {
	quartz.Clock
	hold    atomic.Bool
	entered chan struct{}
	release chan struct{}
}

func newArtifactCommitClock(t *testing.T) (*artifactCommitClock, func()) {
	t.Helper()
	clock := &artifactCommitClock{Clock: testutil.NewQuartzMock(t), entered: make(chan struct{}), release: make(chan struct{})}
	release := sync.OnceFunc(func() { close(clock.release) })
	t.Cleanup(release)
	return clock, release
}

func (clock *artifactCommitClock) Now(tags ...string) time.Time {
	if clock.hold.Swap(false) {
		close(clock.entered)
		<-clock.release
	}
	return clock.Clock.Now(tags...)
}

func TestArtifactPublicationSerializesPreparedSuccessorsAndPublishesAfterCommit(t *testing.T) {
	t.Parallel()
	clock, release := newArtifactCommitClock(t)
	defer release()
	svc, dispatcher, publisher, _ := artifactPublicationFixture(t, withClock(clock))
	var initial leapmuxv1.ArtifactRevisionView
	callArtifactRPC(t, dispatcher, publisher, leapmuxv1connect.WorkerArtifactServicePublishArtifactProcedure,
		&leapmuxv1.PublishArtifactRequest{RequestId: "base", Kind: leapmuxv1.ArtifactKind_ARTIFACT_KIND_BINARY,
			Title: "Base", Source: []byte("initial")}, &initial)
	watch := newTestWriter()
	registerAgentWatch(svc, watch.ChannelID(), publisher.SourceTabID, leapmuxv1.WatchMode_WATCH_MODE_FULL, watch)

	prepare := func(id string) (preparedArtifactPublication, *providerTurnAdmission) {
		t.Helper()
		request := &leapmuxv1.PublishArtifactRequest{RequestId: id, Base: testArtifactAddress(&initial), Title: id, Source: []byte(id)}
		digest, err := artifactPublicationDigest(request, request.GetKind(), request.GetFileName(), "", "", request.GetSource())
		require.NoError(t, err)
		turn := svc.Output.captureArtifactTurn(publisher.SourceTabID)
		require.NotNil(t, turn)
		prepared, err := svc.prepareAgentArtifactPublication(t.Context(), publisher, request, "", "", "agent:"+publisher.SourceTabID, digest, turn)
		require.NoError(t, err)
		return prepared, turn
	}
	first, firstTurn := prepare("first")
	second, secondTurn := prepare("second")
	require.EqualValues(t, 2, first.envelope.Ordinal)
	require.EqualValues(t, 2, second.envelope.Ordinal)
	type outcome struct {
		receipt   *leapmuxv1.ArtifactRevisionView
		committed bool
		err       error
	}
	admission := testutil.DeadlineContext(t)
	commit := func(prepared preparedArtifactPublication, turn *providerTurnAdmission) <-chan outcome {
		t.Helper()
		result := make(chan outcome, 1)
		go func() {
			receipt, committed, err := svc.commitAgentArtifactPublication(admission, publisher, turn, prepared)
			result <- outcome{receipt: receipt, committed: committed, err: err}
		}()
		return result
	}
	clock.hold.Store(true)
	winner := commit(first, firstTurn)
	testutil.Receive(t, clock.entered, "the first transaction before its writes")
	loser := commit(second, secondTurn)
	assert.Empty(t, decodeAgentEvents(watch))
	release()

	accepted := testutil.Receive(t, winner, "the revision that commits first")
	require.NoError(t, accepted.err)
	require.True(t, accepted.committed)
	require.EqualValues(t, 2, accepted.receipt.GetRevision().GetOrdinal())
	refused := testutil.Receive(t, loser, "the stale successor")
	var requestError *artifactRequestError
	require.ErrorAs(t, refused.err, &requestError)
	assert.Equal(t, codes.Aborted, requestError.code)
	assert.False(t, refused.committed)
	assert.Nil(t, refused.receipt)
	svc.Watchers.DrainAgentEvents(publisher.SourceTabID)
	events := decodeAgentEvents(watch)
	require.Len(t, events, 1)
	assert.Equal(t, accepted.receipt.GetOrigin().GetMessageId(), events[0].GetAgentMessage().GetId())
	assertArtifactTableCounts(t, svc, map[string]int{"artifact_revisions": 2, "messages": 2, "artifact_publication_receipts": 2})
}

func TestArtifactLinkSerializesConflictingSuccessors(t *testing.T) {
	t.Parallel()
	clock, release := newArtifactCommitClock(t)
	defer release()
	svc, dispatcher, _ := setupTestService(t, withClock(clock))
	caller := artifactTestCaller(t, svc)
	seedArtifactAgent(t, svc, "agent")
	base := observeCSV(t, svc, caller, "agent", "base", "Timing\n0")
	first := observeCSV(t, svc, caller, "agent", "candidate-a", "Timing\n1")
	second := observeCSV(t, svc, caller, "agent", "candidate-b", "Timing\n2")
	ctx := testutil.DeadlineContext(t)
	submit := func(candidate *leapmuxv1.ArtifactRevisionView) <-chan *testResponseWriter {
		t.Helper()
		req := &leapmuxv1.LinkArtifactRevisionRequest{
			Base: testArtifactAddress(base), Candidate: candidate.GetRevision().GetRef(), CandidateMessageId: candidate.GetOrigin().GetMessageId(),
		}
		encoded, err := proto.Marshal(req)
		require.NoError(t, err)
		outcome := make(chan *testResponseWriter, 1)
		go func() {
			writer := newTestWriter()
			dispatcher.DispatchWith(ctx, caller, &leapmuxv1.InnerRpcRequest{
				Method: leapmuxv1connect.WorkerArtifactServiceLinkArtifactRevisionProcedure, Payload: encoded,
			}, writer)
			outcome <- writer
		}()
		return outcome
	}
	clock.hold.Store(true)
	winner := submit(first)
	testutil.Receive(t, clock.entered, "the first link transaction before its writes")
	loser := submit(second)
	release()
	accepted := testutil.Receive(t, winner, "the first link response")
	require.Empty(t, accepted.rejections())
	require.Len(t, accepted.responses, 1)
	var linked leapmuxv1.ArtifactRevisionView
	require.NoError(t, proto.Unmarshal(accepted.responses[0].GetPayload(), &linked))
	assert.Equal(t, first.GetOrigin().GetMessageId(), linked.GetOrigin().GetMessageId())
	assert.EqualValues(t, 2, linked.GetRevision().GetOrdinal())

	refused := testutil.Receive(t, loser, "the refusal of the conflicting link")
	require.Len(t, refused.errors, 1)
	assert.EqualValues(t, codes.Aborted, refused.errors[0].code)
	assertArtifactTableCounts(t, svc, map[string]int{"artifact_revision_links": 1, "artifact_revisions": 4})
}

func TestArtifactLinkSeparatelyRefusesWrongKindAndStaleHead(t *testing.T) {
	t.Parallel()
	svc, dispatcher, publisher, _ := artifactPublicationFixture(t)
	caller := artifactTestCaller(t, svc)
	base := observeCSV(t, svc, caller, publisher.SourceTabID, "base", "Timing\n1")
	candidate := observeCSV(t, svc, caller, publisher.SourceTabID, "candidate", "Timing\n2")
	row := seedArtifactMessage(t, svc, publisher.SourceTabID, "diagram")
	var discovery leapmuxv1.DiscoverArtifactsResponse
	callArtifactRPC(t, dispatcher, caller, leapmuxv1connect.WorkerArtifactServiceDiscoverArtifactsProcedure,
		discoverArtifactRequest(row, &leapmuxv1.DiscoveredArtifact{
			BlockLocator: "md:v1:0:0:30", Kind: leapmuxv1.ArtifactKind_ARTIFACT_KIND_MERMAID,
			Title: "Diagram", Source: []byte("graph LR; A --> B"),
		}), &discovery)
	require.Len(t, discovery.Blocks, 1)
	diagram := discovery.Blocks[0].GetView()
	require.NotNil(t, diagram)
	refuse := func(caller channel.Caller, candidate *leapmuxv1.ArtifactRevisionView, code codes.Code) {
		t.Helper()
		result := callArtifactRPC(t, dispatcher, caller, leapmuxv1connect.WorkerArtifactServiceLinkArtifactRevisionProcedure,
			&leapmuxv1.LinkArtifactRevisionRequest{
				Base: testArtifactAddress(base), Candidate: candidate.GetRevision().GetRef(), CandidateMessageId: candidate.GetOrigin().GetMessageId(),
			}, nil)
		require.Len(t, result.errors, 1)
		assert.EqualValues(t, code, result.errors[0].code)
	}
	refuse(caller, diagram, codes.InvalidArgument)
	var published leapmuxv1.ArtifactRevisionView
	callArtifactRPC(t, dispatcher, publisher, leapmuxv1connect.WorkerArtifactServicePublishArtifactProcedure,
		&leapmuxv1.PublishArtifactRequest{RequestId: "revision", Base: testArtifactAddress(base), Title: "Timing", Source: []byte("Timing\n3")}, &published)
	assert.EqualValues(t, 2, published.GetRevision().GetOrdinal())
	refuse(caller, candidate, codes.Aborted)
	assertArtifactTableCounts(t, svc, map[string]int{"artifact_revision_links": 0, "artifact_revisions": 4})
}

func TestArtifactPublicationDoesNotBlockUnrelatedTabsAcrossCleanups(t *testing.T) {
	t.Parallel()

	// 1. Agent publication paused inside commitAgentArtifactPublication must not block
	// unrelated agent cleanup transitions on svc.agentCleanups.
	agentClock, releaseAgent := newArtifactCommitClock(t)
	defer releaseAgent()
	svc, dispatcher, publisher, _ := artifactPublicationFixture(t, withClock(agentClock))
	var otherAgentClosed atomic.Bool
	require.True(t, svc.agentCleanups.register("unrelated-agent", func() { otherAgentClosed.Store(true) }))

	agentClock.hold.Store(true)
	agentDone := make(chan struct{})
	go func() {
		defer close(agentDone)
		var out leapmuxv1.ArtifactRevisionView
		callArtifactRPC(t, dispatcher, publisher, leapmuxv1connect.WorkerArtifactServicePublishArtifactProcedure,
			&leapmuxv1.PublishArtifactRequest{
				RequestId: "hold-agent", Kind: leapmuxv1.ArtifactKind_ARTIFACT_KIND_BINARY,
				Title: "Hold Agent", Source: []byte("payload"),
			}, &out)
		assert.EqualValues(t, 1, out.GetRevision().GetOrdinal())
	}()
	testutil.Receive(t, agentClock.entered, "agent publication paused inside commit transaction")

	unrelatedAgentDone := make(chan struct{})
	go func() {
		defer close(unrelatedAgentDone)
		svc.agentCleanups.closeTab("unrelated-agent")
		require.True(t, svc.agentCleanups.register("unrelated-agent-2", func() {}))
	}()
	testutil.Receive(t, unrelatedAgentDone, "unrelated agent cleanup completes while another agent commits")
	assert.True(t, otherAgentClosed.Load())

	releaseAgent()
	testutil.Receive(t, agentDone, "held agent publication finishes after release")

	// 2. Terminal publication paused inside its commit TX must not block unrelated
	// terminal cleanup transitions on svc.terminalCleanups.
	termClock, releaseTerm := newArtifactCommitClock(t)
	defer releaseTerm()
	svc2, dispatcher2, _ := setupTestService(t, withClock(termClock))
	seedArtifactTerminal(t, svc2, "term-a", t.TempDir())
	termCaller := terminalArtifactCaller(t, svc2, "term-a", "launch-term-a")
	var otherTermClosed atomic.Bool
	require.True(t, svc2.terminalCleanups.register("unrelated-term", func() { otherTermClosed.Store(true) }))

	termClock.hold.Store(true)
	termDone := make(chan struct{})
	go func() {
		defer close(termDone)
		var out leapmuxv1.ArtifactRevisionView
		callArtifactRPC(t, dispatcher2, termCaller, leapmuxv1connect.WorkerArtifactServicePublishArtifactProcedure,
			&leapmuxv1.PublishArtifactRequest{
				RequestId: "hold-term", Kind: leapmuxv1.ArtifactKind_ARTIFACT_KIND_BINARY,
				Title: "Hold Terminal", Source: []byte("payload"),
			}, &out)
		assert.EqualValues(t, 1, out.GetRevision().GetOrdinal())
	}()
	testutil.Receive(t, termClock.entered, "terminal publication paused inside commit transaction")

	unrelatedTermDone := make(chan struct{})
	go func() {
		defer close(unrelatedTermDone)
		svc2.terminalCleanups.closeTab("unrelated-term")
		require.True(t, svc2.terminalCleanups.register("unrelated-term-2", func() {}))
	}()
	testutil.Receive(t, unrelatedTermDone, "unrelated terminal cleanup completes while another terminal commits")
	assert.True(t, otherTermClosed.Load())

	releaseTerm()
	testutil.Receive(t, termDone, "held terminal publication finishes after release")
}
