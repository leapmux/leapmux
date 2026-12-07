package service

import (
	"bytes"
	"database/sql"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/authscope"
	"github.com/leapmux/leapmux/internal/util/msgcodec"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/channel"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
)

func seedArtifactAgent(t *testing.T, svc *Service, agentID string) {
	t.Helper()
	require.NoError(t, svc.Queries.CreateAgent(t.Context(), db.CreateAgentParams{
		ID: agentID, WorkingDir: t.TempDir(), AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
	}))
}

func artifactTestCaller(t *testing.T, svc *Service) channel.Caller {
	t.Helper()
	caller := channel.NewCaller(svc.RegisteredBy(), authscope.EveryGrantableScope())
	caller.ChannelLifetime = channel.NewChannelLifetime(t.Context())
	return caller
}

func artifactPublicationFixture(t *testing.T, opts ...setupOption) (*Service, *testServiceDispatcher, channel.Caller, agent.ProviderServices) {
	t.Helper()
	svc, dispatcher, _ := setupTestService(t, opts...)
	const agentID, launchID = "artifact-publisher", "ipc-launch"
	seedArtifactAgent(t, svc, agentID)
	sink := newTestRootOutputSink(t, svc.Output, agentID, leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX)
	sink.UpdateSessionID("artifact-session")
	sink.SetTurnState(agent.TurnState{Active: true, TurnSequence: 1}, 1)
	require.True(t, svc.agentCleanups.registerResource(agentID, controlIPCResource{launchID: launchID}))
	caller := channel.LocalIPCCaller(svc.RegisteredBy())
	caller.SourceTabID, caller.SourceTabType, caller.ControlLaunchID = agentID, leapmuxv1.TabType_TAB_TYPE_AGENT, launchID
	return svc, dispatcher, caller, sink
}

func callArtifactRPC(t *testing.T, dispatcher testRPCDispatcher, caller channel.Caller, procedure string, req, response proto.Message) *testResponseWriter {
	t.Helper()
	data, err := proto.Marshal(req)
	require.NoError(t, err)
	writer := newTestWriter()
	dispatcher.DispatchWith(t.Context(), caller, &leapmuxv1.InnerRpcRequest{Method: procedure, Payload: data}, writer)
	if response != nil {
		require.Empty(t, writer.rejections())
		require.Len(t, writer.responses, 1)
		require.NoError(t, proto.Unmarshal(writer.responses[0].GetPayload(), response))
	}
	return writer
}

func TestArtifactPublicationCommitsOneMessageAndReturnsExactRetry(t *testing.T) {
	t.Parallel()
	svc, dispatcher, caller, sink := artifactPublicationFixture(t)
	viewer := newTestWriter()
	registerAgentWatch(svc, viewer.ChannelID(), caller.SourceTabID, leapmuxv1.WatchMode_WATCH_MODE_FULL, viewer)
	source := bytes.Repeat([]byte{0, 255}, 8192)
	request := &leapmuxv1.PublishArtifactRequest{
		RequestId: "results-1", Kind: leapmuxv1.ArtifactKind_ARTIFACT_KIND_BINARY, Title: "Raw results", Source: source,
		FileName: "results.bin",
	}
	var receipt leapmuxv1.ArtifactRevisionView
	callArtifactRPC(t, dispatcher, caller, leapmuxv1connect.WorkerArtifactServicePublishArtifactProcedure, request, &receipt)
	assert.Equal(t, uint64(1), receipt.GetRevision().GetOrdinal())
	assert.Equal(t, caller.SourceTabID, receipt.GetOrigin().GetAgentId())
	origin := receipt.GetOrigin().GetMessageId()
	message, err := svc.Queries.GetMessageByAgentAndID(t.Context(), db.GetMessageByAgentAndIDParams{AgentID: caller.SourceTabID, ID: origin})
	require.NoError(t, err)
	content, err := msgcodec.Decompress(message.Content, message.ContentCompression)
	require.NoError(t, err)
	assert.Contains(t, string(content), `"artifactPublication":`)
	assert.Equal(t, receipt.GetOrigin().GetMessageSeq(), message.Seq)
	var liveMessages int
	viewer.mu.Lock()
	for _, stream := range viewer.streams {
		var event leapmuxv1.WatchEventsResponse
		if proto.Unmarshal(stream.GetPayload(), &event) == nil && event.GetAgentEvent().GetAgentMessage().GetId() == origin {
			liveMessages++
		}
	}
	viewer.mu.Unlock()
	assert.Equal(t, 1, liveMessages)

	sink.SetTurnState(agent.TurnState{}, 2)
	var retry leapmuxv1.ArtifactRevisionView
	callArtifactRPC(t, dispatcher, caller, leapmuxv1connect.WorkerArtifactServicePublishArtifactProcedure, request, &retry)
	assert.True(t, proto.Equal(&receipt, &retry))
	var count int
	require.NoError(t, svc.DB.QueryRowContext(t.Context(), "SELECT COUNT(*) FROM artifact_revisions").Scan(&count))
	assert.Equal(t, 1, count)
	require.NoError(t, svc.DB.QueryRowContext(t.Context(), "SELECT COUNT(*) FROM messages WHERE id = ?", origin).Scan(&count))
	assert.Equal(t, 1, count)

	request.Source = []byte{1, 2}
	conflict := callArtifactRPC(t, dispatcher, caller, leapmuxv1connect.WorkerArtifactServicePublishArtifactProcedure, request, nil)
	require.Len(t, conflict.errors, 1)
	assert.EqualValues(t, codes.AlreadyExists, conflict.errors[0].code)

	var fetched leapmuxv1.GetArtifactResponse
	callArtifactRPC(t, dispatcher, caller, leapmuxv1connect.WorkerArtifactServiceGetArtifactProcedure, &leapmuxv1.GetArtifactRequest{
		Address:        testArtifactAddress(&receipt),
		Representation: leapmuxv1.ArtifactRepresentation_ARTIFACT_REPRESENTATION_SOURCE,
	}, &fetched)
	assert.Equal(t, leapmuxv1.ArtifactRepresentation_ARTIFACT_REPRESENTATION_SOURCE, fetched.GetRepresentation())
	assert.Equal(t, source, fetched.GetChunk())
}

func TestArtifactPublicationRejectsTurnChangeAndRollsBackFailedReceipt(t *testing.T) {
	t.Parallel()
	svc, _, caller, sink := artifactPublicationFixture(t)
	request := &leapmuxv1.PublishArtifactRequest{
		RequestId: "report-1", Kind: leapmuxv1.ArtifactKind_ARTIFACT_KIND_HTML,
		Title: "Report", Source: []byte("<h1>Report</h1>"),
	}
	callerScope := "agent:" + caller.SourceTabID
	digest, err := artifactPublicationDigest(request, request.GetKind(), request.GetFileName(), "", "", request.GetSource())
	require.NoError(t, err)
	turn := svc.Output.captureArtifactTurn(caller.SourceTabID)
	require.NotNil(t, turn)
	prepared, err := svc.prepareAgentArtifactPublication(t.Context(), caller, request, "", "", callerScope, digest, turn)
	require.NoError(t, err)
	sink.SetTurnState(agent.TurnState{Active: true, TurnSequence: 2}, 2)
	_, committed, err := svc.commitAgentArtifactPublication(t.Context(), caller, turn, prepared)
	require.ErrorContains(t, err, "same active agent turn")
	assert.False(t, committed)

	_, err = svc.DB.ExecContext(t.Context(), `
		CREATE TRIGGER refuse_artifact_receipt BEFORE INSERT ON artifact_publication_receipts
		BEGIN SELECT RAISE(ABORT, 'refused test receipt'); END`)
	require.NoError(t, err)
	_, err = svc.publishArtifactRevision(t.Context(), caller, request, nil)
	require.ErrorContains(t, err, "refused test receipt")
	for _, table := range []string{"artifact_families", "artifact_snapshots", "artifact_revisions", "artifact_publication_receipts", "artifact_message_refs", "messages"} {
		var count int
		err := svc.DB.QueryRowContext(t.Context(), "SELECT COUNT(*) FROM "+table).Scan(&count)
		require.NoError(t, err, table)
		assert.Zero(t, count, table)
	}
	_, err = svc.DB.ExecContext(t.Context(), "DROP TRIGGER refuse_artifact_receipt")
	require.NoError(t, err)
	svc.agentCleanups.replace(caller.SourceTabID)
	_, err = svc.publishArtifactRevision(t.Context(), caller, request, nil)
	require.ErrorIs(t, err, errArtifactAccess)
	_, err = svc.Queries.GetArtifactPublicationReceipt(t.Context(), db.GetArtifactPublicationReceiptParams{
		CallerScope: callerScope, RequestID: request.GetRequestId(),
	})
	require.ErrorIs(t, err, sql.ErrNoRows)
}

func TestArtifactPublicationRevisionInheritsItsBaseKind(t *testing.T) {
	t.Parallel()
	svc, _, caller, _ := artifactPublicationFixture(t)
	first, err := svc.publishArtifactRevision(t.Context(), caller, &leapmuxv1.PublishArtifactRequest{
		RequestId: "initial", Kind: leapmuxv1.ArtifactKind_ARTIFACT_KIND_CSV, Title: "Build times", Source: []byte("seconds\n01"),
	}, nil)
	require.NoError(t, err)
	base := testArtifactAddress(first)
	request := &leapmuxv1.PublishArtifactRequest{
		RequestId: "revision", Base: base, Title: "Build times", Source: []byte("seconds\n02"),
	}
	second, err := svc.publishArtifactRevision(t.Context(), caller, request, nil)
	require.NoError(t, err)
	assert.Equal(t, leapmuxv1.ArtifactKind_ARTIFACT_KIND_CSV, second.GetRevision().GetKind())
	assert.EqualValues(t, 2, second.GetRevision().GetOrdinal())
	assert.Equal(t, base.GetRef().GetArtifactId(), second.GetRevision().GetRef().GetArtifactId())
	assert.NotEqual(t, base.GetRef().GetRevisionId(), second.GetRevision().GetRef().GetRevisionId())
}

func TestArtifactPublicationRevisesAnOwnOccurrenceThroughItsSavedTab(t *testing.T) {
	t.Parallel()
	svc, dispatcher, caller, _ := artifactPublicationFixture(t)
	reader := artifactTestCaller(t, svc)
	procedure := leapmuxv1connect.WorkerArtifactServicePublishArtifactProcedure
	var initial leapmuxv1.ArtifactRevisionView
	callArtifactRPC(t, dispatcher, caller, procedure, &leapmuxv1.PublishArtifactRequest{
		RequestId: "initial", Kind: leapmuxv1.ArtifactKind_ARTIFACT_KIND_CSV,
		Title: "Build times", Source: []byte("seconds\n01"),
	}, &initial)
	base := pinArtifactForTest(t, svc, dispatcher, reader, "own-viewer", testArtifactAddress(&initial))

	seedArtifactAgent(t, svc, "other-agent")
	other := observeCSV(t, svc, reader, "other-agent", "other-table", "seconds\n05")
	otherTab := pinArtifactForTest(t, svc, dispatcher, reader, "other-viewer", testArtifactAddress(other))
	// Under Worker-wide non-archived same-owner scope, revising another agent's
	// artifact creates a derived family (ordinal 1, derived_from_revision_id = base).
	var derived leapmuxv1.ArtifactRevisionView
	callArtifactRPC(t, dispatcher, caller, procedure, &leapmuxv1.PublishArtifactRequest{
		RequestId: "cross-agent-derive", Base: otherTab, Title: "Other timings", Source: []byte("seconds\n06"),
	}, &derived)
	assert.NotEqual(t, otherTab.GetRef().GetArtifactId(), derived.GetRevision().GetRef().GetArtifactId())
	assert.EqualValues(t, 1, derived.GetRevision().GetOrdinal())
	assert.Equal(t, otherTab.GetRef().GetRevisionId(), derived.GetRevision().GetDerivedFromRevisionId())

	var revised leapmuxv1.ArtifactRevisionView
	callArtifactRPC(t, dispatcher, caller, procedure, &leapmuxv1.PublishArtifactRequest{
		RequestId: "update", Base: base, Title: "Build times", Source: []byte("seconds\n02"),
	}, &revised)
	assert.EqualValues(t, 2, revised.GetRevision().GetOrdinal())
	assert.Equal(t, base.GetRef().GetArtifactId(), revised.GetRevision().GetRef().GetArtifactId())
	assert.Equal(t, []byte("seconds\n01"), readArtifactTestSource(t, dispatcher, caller, base).GetChunk())
}

func TestArtifactPublicationRefusesAnArchivedTurn(t *testing.T) {
	t.Parallel()
	svc, _, caller, _ := artifactPublicationFixture(t)
	turn := svc.Output.captureArtifactTurn(caller.SourceTabID)
	require.NotNil(t, turn)
	request := &leapmuxv1.PublishArtifactRequest{
		RequestId: "archived", Kind: leapmuxv1.ArtifactKind_ARTIFACT_KIND_HTML,
		Title: "Report", Source: []byte("<p>Report</p>"),
	}
	digest, err := artifactPublicationDigest(request, request.GetKind(), request.GetFileName(), "", "", request.GetSource())
	require.NoError(t, err)
	prepared, err := svc.prepareAgentArtifactPublication(t.Context(), caller, request, "", "", "agent:"+caller.SourceTabID, digest, turn)
	require.NoError(t, err)
	_, err = svc.Queries.SetAgentWorkspaceArchived(t.Context(), db.SetAgentWorkspaceArchivedParams{
		ID: caller.SourceTabID, WorkspaceArchived: true,
	})
	require.NoError(t, err)
	result, committed, err := svc.commitAgentArtifactPublication(t.Context(), caller, turn, prepared)
	require.Error(t, err)
	var status *artifactRequestError
	require.ErrorAs(t, err, &status)
	assert.Equal(t, codes.FailedPrecondition, status.code)
	assert.False(t, committed)
	assert.Nil(t, result)
}

func TestArtifactPublicationLogsMetadataForAnAuthorizedParserRefusal(t *testing.T) {
	logs := testutil.CaptureDefaultLogger(t)
	_, dispatcher, caller, _ := artifactPublicationFixture(t)
	const marker = "privateReportFieldMarker"
	request := &leapmuxv1.PublishArtifactRequest{
		RequestId: "invalid-source", Kind: leapmuxv1.ArtifactKind_ARTIFACT_KIND_REPORT,
		Title: "Invalid", Source: []byte(`{"version":1,"privateReportFieldMarker":true}`),
	}
	result := callArtifactRPC(t, dispatcher, caller, leapmuxv1connect.WorkerArtifactServicePublishArtifactProcedure, request, nil)
	require.Len(t, result.errors, 1)
	assert.EqualValues(t, codes.InvalidArgument, result.errors[0].code)
	assert.Contains(t, result.errors[0].message, marker)
	assert.Contains(t, logs.String(), "private request")
	assert.NotContains(t, logs.String(), marker)
}

func TestArtifactPublicationRollsBackEachWriteBoundary(t *testing.T) {
	t.Parallel()
	tables := []string{"artifact_families", "artifact_snapshots", "artifact_revisions", "messages", "artifact_message_refs", "artifact_publication_receipts"}
	for _, table := range tables {
		t.Run(table, func(t *testing.T) {
			t.Parallel()
			svc, dispatcher, publisher, _ := artifactPublicationFixture(t)
			watch := newTestWriter()
			registerAgentWatch(svc, watch.ChannelID(), publisher.SourceTabID, leapmuxv1.WatchMode_WATCH_MODE_FULL, watch)
			request := &leapmuxv1.PublishArtifactRequest{
				RequestId: "commit-boundary", Kind: leapmuxv1.ArtifactKind_ARTIFACT_KIND_HTML,
				Title: "Report", Source: []byte("<p>Committed report</p>"),
			}
			_, err := svc.DB.ExecContext(t.Context(), "CREATE TRIGGER refuse_artifact_write BEFORE INSERT ON "+table+
				" BEGIN SELECT RAISE(ABORT, 'test refuses this write'); END")
			require.NoError(t, err)
			refusal := callArtifactRPC(t, dispatcher, publisher, leapmuxv1connect.WorkerArtifactServicePublishArtifactProcedure, request, nil)
			require.Len(t, refusal.errors, 1)
			assert.EqualValues(t, codes.Internal, refusal.errors[0].code)
			assert.Empty(t, decodeAgentEvents(watch))
			counts := make(map[string]int, len(tables))
			for _, written := range tables {
				counts[written] = 0
			}
			assertArtifactTableCounts(t, svc, counts)
			row, err := svc.Queries.GetAgentByID(t.Context(), publisher.SourceTabID)
			require.NoError(t, err)
			assert.Zero(t, row.MessageSeqHwm)

			_, err = svc.DB.ExecContext(t.Context(), "DROP TRIGGER refuse_artifact_write")
			require.NoError(t, err)
			var success leapmuxv1.ArtifactRevisionView
			callArtifactRPC(t, dispatcher, publisher, leapmuxv1connect.WorkerArtifactServicePublishArtifactProcedure, request, &success)
			assert.EqualValues(t, 1, success.GetOrigin().GetMessageSeq())
			events := decodeAgentEvents(watch)
			require.Len(t, events, 1)
			assert.Equal(t, success.GetOrigin().GetMessageId(), events[0].GetAgentMessage().GetId())
			for _, written := range tables {
				counts[written] = 1
			}
			assertArtifactTableCounts(t, svc, counts)
		})
	}
}

func TestArtifactPublicationRejectsNonAgentOriginsThroughRPC(t *testing.T) {
	t.Parallel()
	svc, dispatcher, publisher, _ := artifactPublicationFixture(t)
	request := &leapmuxv1.PublishArtifactRequest{RequestId: "valid-report", Kind: leapmuxv1.ArtifactKind_ARTIFACT_KIND_HTML,
		Title: "Report", Source: []byte("<p>Valid report</p>")}
	direct := artifactTestCaller(t, svc)
	relay := direct
	relay.RelayWorkerID = "sibling-worker"
	relay.SourceTabID = publisher.SourceTabID
	relayWithoutTab := relay
	relayWithoutTab.SourceTabID = ""
	terminal := channel.LocalIPCCaller(svc.RegisteredBy())
	terminal.SourceTabID = "terminal"
	terminal.SourceTabType = leapmuxv1.TabType_TAB_TYPE_TERMINAL
	quake := channel.LocalIPCCaller(svc.RegisteredBy())
	procedure := leapmuxv1connect.WorkerArtifactServicePublishArtifactProcedure
	for label, caller := range map[string]channel.Caller{
		"relay": relay, "relay without a source tab": relayWithoutTab, "unregistered terminal": terminal, "quake": quake,
	} {
		t.Run(label, func(t *testing.T) {
			require.True(t, caller.Allows(leapmuxv1.Scope_SCOPE_ARTIFACT_WRITE))
			refusal := callArtifactRPC(t, dispatcher, caller, procedure, request, nil)
			require.Len(t, refusal.errors, 1)
			assert.EqualValues(t, codes.PermissionDenied, refusal.errors[0].code)
		})
	}
	assertArtifactTableCounts(t, svc, map[string]int{"artifact_revisions": 0, "messages": 0})
	// Direct owner succeeds and publishes a library-sourced artifact without a transcript message.
	var directResult leapmuxv1.ArtifactRevisionView
	callArtifactRPC(t, dispatcher, direct, procedure, request, &directResult)
	assert.True(t, directResult.GetSource().GetLibrary())
	assert.Nil(t, directResult.GetOrigin())

	var result leapmuxv1.ArtifactRevisionView
	callArtifactRPC(t, dispatcher, publisher, procedure, request, &result)
	assert.Equal(t, publisher.SourceTabID, result.GetOrigin().GetAgentId())
}

func TestArtifactPublicationRetiredByStopAndRemintCannotCommit(t *testing.T) {
	t.Parallel()
	svc, dispatcher, sink, provider := stopOwnershipFixture(t)
	svc.ControlIPC = &agentIPCRecorder{}
	const agentID = "agent-1"
	sink.UpdateSessionID("artifact-session")
	require.True(t, svc.agentCleanups.registerResource(agentID, controlIPCResource{launchID: "old-ipc"}))
	old := channel.LocalIPCCaller(svc.RegisteredBy())
	old.SourceTabID, old.SourceTabType, old.ControlLaunchID = agentID, leapmuxv1.TabType_TAB_TYPE_AGENT, "old-ipc"
	turn := svc.Output.captureArtifactTurn(agentID)
	require.NotNil(t, turn)
	require.Equal(t, old.SourceTabID, svc.artifactLaunch(old).agentID)
	request := &leapmuxv1.PublishArtifactRequest{RequestId: "retired-publication", Kind: leapmuxv1.ArtifactKind_ARTIFACT_KIND_HTML,
		Title: "Report", Source: []byte("<p>Report</p>")}
	digest, err := artifactPublicationDigest(request, request.GetKind(), request.GetFileName(), "", "", request.GetSource())
	require.NoError(t, err)
	prepared, err := svc.prepareAgentArtifactPublication(t.Context(), old, request, "", "", "agent:"+agentID, digest, turn)
	require.NoError(t, err)

	stopWriter, done := dispatchHeldStop(t, dispatcher, false)
	stop := receiveHeldStop(t, provider)
	finishHeldStop(t, stop, done, nil)
	require.Empty(t, stopWriter.rejections())
	row, err := svc.Queries.GetAgentByID(t.Context(), agentID)
	require.NoError(t, err)
	envs, err := svc.remintAgentControlIPC(agent.Options{AgentID: agentID, AgentProvider: row.AgentProvider, WorkingDir: row.WorkingDir}, "test")
	require.NoError(t, err)
	require.NotEmpty(t, envs)
	svc.agentCleanups.mu.Lock()
	replacement := old
	replacement.ControlLaunchID = svc.agentCleanups.m[agentID].launchID
	svc.agentCleanups.mu.Unlock()
	require.NotEqual(t, old.ControlLaunchID, replacement.ControlLaunchID)
	require.Equal(t, replacement.SourceTabID, svc.artifactLaunch(replacement).agentID)
	sink.SetTurnState(agent.TurnState{Active: true, TurnSequence: 2}, 2)

	result, committed, err := svc.commitAgentArtifactPublication(t.Context(), old, turn, prepared)
	require.ErrorIs(t, err, errArtifactAccess)
	assert.False(t, committed)
	assert.Nil(t, result)
	assertArtifactTableCounts(t, svc, map[string]int{"artifact_revisions": 0, "artifact_publication_receipts": 0})
	var success leapmuxv1.ArtifactRevisionView
	callArtifactRPC(t, dispatcher, replacement, leapmuxv1connect.WorkerArtifactServicePublishArtifactProcedure, request, &success)
	assert.Equal(t, agentID, success.GetOrigin().GetAgentId())
}

func TestArtifactPublicationCommitBeforeArchiveRemainsReadable(t *testing.T) {
	t.Parallel()
	svc, dispatcher, publisher, _ := artifactPublicationFixture(t)
	request := &leapmuxv1.PublishArtifactRequest{RequestId: "before-archive", Kind: leapmuxv1.ArtifactKind_ARTIFACT_KIND_HTML,
		Title: "Report", Source: []byte("<p>Report</p>")}
	var before leapmuxv1.ArtifactRevisionView
	procedure := leapmuxv1connect.WorkerArtifactServicePublishArtifactProcedure
	callArtifactRPC(t, dispatcher, publisher, procedure, request, &before)
	row := seedArtifactMessage(t, svc, publisher.SourceTabID, "finished-before-archive")
	_, err := svc.Queries.SetAgentWorkspaceArchived(t.Context(), db.SetAgentWorkspaceArchivedParams{ID: row.AgentID, WorkspaceArchived: true})
	require.NoError(t, err)
	var retry leapmuxv1.ArtifactRevisionView
	callArtifactRPC(t, dispatcher, publisher, procedure, request, &retry)
	assert.True(t, proto.Equal(&before, &retry))
	request.RequestId = "after-archive"
	refusal := callArtifactRPC(t, dispatcher, publisher, procedure, request, nil)
	require.Len(t, refusal.errors, 1)
	assert.EqualValues(t, codes.FailedPrecondition, refusal.errors[0].code)
	owner := artifactTestCaller(t, svc)
	got := readArtifactTestSource(t, dispatcher, owner, testArtifactAddress(&before))
	assert.Equal(t, request.GetSource(), got.GetChunk())
	var discovered leapmuxv1.DiscoverArtifactsResponse
	callArtifactRPC(t, dispatcher, owner, leapmuxv1connect.WorkerArtifactServiceDiscoverArtifactsProcedure,
		discoverArtifactRequest(row, testDiscoveryCSV("md:v1:0:0:20", "Name\nA")), &discovered)
	require.Len(t, discovered.GetBlocks(), 1)
	require.NotNil(t, discovered.GetBlocks()[0].GetView())
	assertArtifactTableCounts(t, svc, map[string]int{"artifact_revisions": 2, "artifact_publication_receipts": 1, "messages": 2})
}
