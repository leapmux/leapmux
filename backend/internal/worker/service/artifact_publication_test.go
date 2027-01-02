package service

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"image"
	"image/jpeg"
	"image/png"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/authscope"
	"github.com/leapmux/leapmux/internal/util/msgcodec"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/browser"
	"github.com/leapmux/leapmux/internal/worker/channel"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/leapmux/leapmux/util/pathutil"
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
	assert.NoError(t, err)
	writer := newTestWriter()
	dispatcher.DispatchWith(t.Context(), caller, &leapmuxv1.InnerRpcRequest{Method: procedure, Payload: data}, writer)
	if response != nil && assert.Empty(t, writer.rejections()) && assert.Len(t, writer.responses, 1) {
		assert.NoError(t, proto.Unmarshal(writer.responses[0].GetPayload(), response))
	}
	return writer
}

func TestArtifactPublicationCommitsOneMessageAndReturnsExactRetry(t *testing.T) {
	t.Parallel()
	svc, dispatcher, caller, sink := artifactPublicationFixture(t)
	viewer := newTestWriter()
	registerAgentWatch(svc, viewer.ChannelID(), caller.SourceTabID, viewer)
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
	in, err := svc.readInlinePublicationInput(t.Context(), caller, request, callerScope)
	require.NoError(t, err)
	turn := svc.Output.captureArtifactTurn(caller.SourceTabID)
	require.NotNil(t, turn)
	prepared, err := svc.prepareAgentArtifactPublication(t.Context(), caller, request, in, turn)
	require.NoError(t, err)
	sink.SetTurnState(agent.TurnState{Active: true, TurnSequence: 2}, 2)
	result, err := svc.commitAgentArtifactPublication(t.Context(), caller, turn, prepared)
	require.ErrorContains(t, err, "same active agent turn")
	assert.Zero(t, result)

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
	callerRow, err := svc.Queries.GetAgentByID(t.Context(), caller.SourceTabID)
	require.NoError(t, err)
	callerDir := pathutil.CanonicalizeAbsent(callerRow.WorkingDir)
	// A tab revises the artifact of another agent in place, and the new revision
	// records the tab that wrote it.
	var crossTab leapmuxv1.ArtifactRevisionView
	callArtifactRPC(t, dispatcher, caller, procedure, &leapmuxv1.PublishArtifactRequest{
		RequestId: "cross-agent-revise", Base: otherTab, Title: "Other timings", Source: []byte("seconds\n06"),
	}, &crossTab)
	assert.Equal(t, otherTab.GetRef().GetArtifactId(), crossTab.GetRevision().GetRef().GetArtifactId())
	assert.EqualValues(t, 2, crossTab.GetRevision().GetOrdinal())
	assert.Empty(t, crossTab.GetRevision().GetDerivedFromRevisionId())
	assert.Equal(t, caller.SourceTabID, crossTab.GetRevision().GetAuthorAgentId())
	assert.Equal(t, callerDir, crossTab.GetRevision().GetWorkingDir())

	// An explicit fork starts a separate artifact at version 1.
	forkBase := &leapmuxv1.ArtifactAddress{Ref: crossTab.GetRevision().GetRef(), Source: artifactLibrarySource()}
	var derived leapmuxv1.ArtifactRevisionView
	callArtifactRPC(t, dispatcher, caller, procedure, &leapmuxv1.PublishArtifactRequest{
		RequestId: "cross-agent-fork", Base: forkBase, Fork: true, Title: "Other timings", Source: []byte("seconds\n07"),
	}, &derived)
	assert.NotEqual(t, otherTab.GetRef().GetArtifactId(), derived.GetRevision().GetRef().GetArtifactId())
	assert.EqualValues(t, 1, derived.GetRevision().GetOrdinal())
	assert.Equal(t, forkBase.GetRef().GetRevisionId(), derived.GetRevision().GetDerivedFromRevisionId())
	content := messageJSONForTest(t, svc, caller.SourceTabID, derived.GetOrigin().GetMessageId())
	assert.Equal(t, derived.GetRevision().GetRef().GetArtifactId(), content.Publication.ArtifactID,
		"the chat card must specify the forked artifact")
	assert.EqualValues(t, 1, content.Publication.Ordinal)

	var revised leapmuxv1.ArtifactRevisionView
	callArtifactRPC(t, dispatcher, caller, procedure, &leapmuxv1.PublishArtifactRequest{
		RequestId: "update", Base: base, Title: "Build times", Source: []byte("seconds\n02"),
	}, &revised)
	assert.EqualValues(t, 2, revised.GetRevision().GetOrdinal())
	assert.Equal(t, base.GetRef().GetArtifactId(), revised.GetRevision().GetRef().GetArtifactId())
	assert.Equal(t, []byte("seconds\n01"), readArtifactTestSource(t, dispatcher, caller, base).GetChunk())
}

func messageJSONForTest(t *testing.T, svc *Service, agentID, messageID string) artifactPublicationEnvelope {
	t.Helper()
	row, err := svc.Queries.GetMessageByAgentAndID(t.Context(), db.GetMessageByAgentAndIDParams{AgentID: agentID, ID: messageID})
	require.NoError(t, err)
	raw, err := msgcodec.Decompress(row.Content, row.ContentCompression)
	require.NoError(t, err)
	var content artifactPublicationEnvelope
	require.NoError(t, json.Unmarshal(raw, &content))
	return content
}

func TestArtifactPublicationForkRejectsUnsetBase(t *testing.T) {
	t.Parallel()
	svc, dispatcher, publisher, _ := artifactPublicationFixture(t)
	direct := artifactTestCaller(t, svc)
	base := &leapmuxv1.ArtifactAddress{
		Ref: &leapmuxv1.ArtifactRef{ArtifactId: "artifact", RevisionId: "revision"}, Source: artifactLibrarySource(),
	}
	for name, request := range map[string]*leapmuxv1.PublishArtifactRequest{
		"a fork without a base":                {Fork: true},
		"a revision in place into a group":     {Base: base, ParentGroupId: "group"},
		"a group path without a group":         {GroupRelativePath: "step-1.md"},
		"a nested path for one artifact":       {ParentGroupId: "group", GroupRelativePath: "desktop/step-1.md"},
		"a path that leaves the group":         {ParentGroupId: "group", GroupRelativePath: ".."},
		"a path that starts with a drive":      {ParentGroupId: "group", GroupRelativePath: "C:notes.md"},
		"a path that uses a Windows divider":   {ParentGroupId: "group", GroupRelativePath: `desktop\step-1.md`},
		"a path that is longer than the limit": {ParentGroupId: "group", GroupRelativePath: strings.Repeat("a", contracts.MaxArtifactGroupPathChars+1)},
	} {
		request.RequestId, request.Kind = "invalid", leapmuxv1.ArtifactKind_ARTIFACT_KIND_MARKDOWN
		request.Title, request.Source = "Notes", []byte("# Notes")
		for _, caller := range []channel.Caller{direct, publisher} {
			writer := callArtifactRPC(t, dispatcher, caller, leapmuxv1connect.WorkerArtifactServicePublishArtifactProcedure, request, nil)
			if assert.Len(t, writer.errors, 1, name) {
				assert.EqualValues(t, codes.InvalidArgument, writer.errors[0].code, name)
			}
		}
	}
	assertArtifactTableCounts(t, svc, map[string]int{"artifact_families": 0, "artifact_revisions": 0, "messages": 0})
}

func TestArtifactPublicationPreservesPerRevisionWorkingDirAndDigestParity(t *testing.T) {
	t.Parallel()
	svc, dispatcher, _, _ := artifactPublicationFixture(t)
	direct := artifactTestCaller(t, svc)
	procedure := leapmuxv1connect.WorkerArtifactServicePublishArtifactProcedure
	dirA, dirB := pathutil.CanonicalizeAbsent(t.TempDir()), pathutil.CanonicalizeAbsent(t.TempDir())
	seedArtifactTerminal(t, svc, "tab-a", dirA)
	seedArtifactTerminal(t, svc, "tab-b", dirB)
	tabA := terminalArtifactCaller(t, svc, "tab-a", "launch-a")
	tabB := terminalArtifactCaller(t, svc, "tab-b", "launch-b")

	var v1, v2 leapmuxv1.ArtifactRevisionView
	callArtifactRPC(t, dispatcher, tabA, procedure, &leapmuxv1.PublishArtifactRequest{
		RequestId: "v1", Kind: leapmuxv1.ArtifactKind_ARTIFACT_KIND_MARKDOWN, Title: "Notes",
		Source: []byte("# v1"), SourcePath: filepath.Join(dirA, "notes.md"),
	}, &v1)
	callArtifactRPC(t, dispatcher, tabB, procedure, &leapmuxv1.PublishArtifactRequest{
		RequestId: "v2", Base: testArtifactAddress(&v1), Title: "Notes",
		Source: []byte("# v2"), SourcePath: filepath.Join(dirB, "notes.md"),
	}, &v2)
	require.Equal(t, v1.GetRevision().GetRef().GetArtifactId(), v2.GetRevision().GetRef().GetArtifactId())
	first := readArtifactTestSource(t, dispatcher, direct, testArtifactAddress(&v1)).GetView().GetRevision()
	second := readArtifactTestSource(t, dispatcher, direct, testArtifactAddress(&v2)).GetView().GetRevision()
	assert.Equal(t, dirA, first.GetWorkingDir(), "a later revision must not change the directory of an earlier one")
	assert.Equal(t, "tab-a", first.GetAuthorTerminalId())
	assert.Equal(t, dirB, second.GetWorkingDir())
	assert.Equal(t, "tab-b", second.GetAuthorTerminalId())

	// A retry states or omits a value that the Worker can resolve. Both forms
	// identify one publication, for an inline caller and for a direct one.
	for name, caller := range map[string]channel.Caller{"inline": tabA, "direct": direct} {
		explicit := &leapmuxv1.PublishArtifactRequest{
			RequestId: "parity-new", Kind: leapmuxv1.ArtifactKind_ARTIFACT_KIND_MARKDOWN, Title: "Parity",
			Source: []byte("# Parity"), SourcePath: filepath.Join(dirA, "parity.md"), FileName: "parity.md",
		}
		omitted := proto.CloneOf(explicit)
		omitted.Kind, omitted.FileName = leapmuxv1.ArtifactKind_ARTIFACT_KIND_UNSPECIFIED, ""
		var published, replayed leapmuxv1.ArtifactRevisionView
		callArtifactRPC(t, dispatcher, caller, procedure, explicit, &published)
		callArtifactRPC(t, dispatcher, caller, procedure, omitted, &replayed)
		assert.True(t, proto.Equal(&published, &replayed), name)
		assert.Equal(t, "parity.md", replayed.GetRevision().GetFileName(), name)

		revise := &leapmuxv1.PublishArtifactRequest{
			RequestId: "parity-revise", Base: testArtifactAddress(&published), Title: "Parity", Source: []byte("# Parity 2"),
		}
		stated := proto.CloneOf(revise)
		stated.Kind = leapmuxv1.ArtifactKind_ARTIFACT_KIND_MARKDOWN
		var revised, revisedReplay leapmuxv1.ArtifactRevisionView
		callArtifactRPC(t, dispatcher, caller, procedure, revise, &revised)
		callArtifactRPC(t, dispatcher, caller, procedure, stated, &revisedReplay)
		assert.True(t, proto.Equal(&revised, &revisedReplay), name)

		// The placement options belong to the identity of the request.
		changed := proto.CloneOf(revise)
		changed.Fork = true
		conflict := callArtifactRPC(t, dispatcher, caller, procedure, changed, nil)
		if assert.Len(t, conflict.errors, 1, name) {
			assert.EqualValues(t, codes.AlreadyExists, conflict.errors[0].code, name)
		}
	}
}

// The Worker compares a repeated request with the stored digest, so the digest of a
// request must not change.
func TestArtifactCaptureDigestKeepsItsValue(t *testing.T) {
	t.Parallel()
	request := &leapmuxv1.PublishArtifactRequest{
		Kind: leapmuxv1.ArtifactKind_ARTIFACT_KIND_IMAGE, MediaType: "image/png", FileName: "shot.png", Title: "Shot", Summary: "A shot",
		Base:            &leapmuxv1.ArtifactAddress{Ref: &leapmuxv1.ArtifactRef{ArtifactId: "artifact"}},
		BrowserCapture:  &leapmuxv1.ArtifactBrowserCapture{Capture: &leapmuxv1.ArtifactBrowserCapture_PickId{PickId: "pick"}},
		ComputerCapture: &leapmuxv1.ArtifactComputerCapture{TabId: "tab", Capture: &leapmuxv1.ArtifactComputerCapture_Screenshot{Screenshot: &leapmuxv1.ComputerScreenshotQuery{}}},
	}
	for tag, tc := range map[string]struct {
		capture proto.Message
		want    string
	}{
		"browser_capture:v1":  {request.GetBrowserCapture(), "f83db334eeeff40d918cf023b7b9f48d3f953a5c5fa5c8664c9045fb56853d8a"},
		"computer_capture:v1": {request.GetComputerCapture(), "48832e8cb2df6a5f5b4494a61175f91b0ba3120debe14be238e05a920e0d1aa1"},
	} {
		digest, err := artifactCaptureDigest(request, "/work", tag, tc.capture)
		require.NoError(t, err)
		assert.Equal(t, tc.want, hex.EncodeToString(digest), tag)
	}
}

func TestArtifactBrowserCaptureDigestCoversPlacement(t *testing.T) {
	t.Parallel()
	request := &leapmuxv1.PublishArtifactRequest{
		RequestId: "capture", BrowserCapture: &leapmuxv1.ArtifactBrowserCapture{
			Capture: &leapmuxv1.ArtifactBrowserCapture_PickId{PickId: "pick"},
		},
	}
	original, err := artifactCaptureDigest(request, "/work", "browser_capture:v1", request.GetBrowserCapture())
	require.NoError(t, err)
	for name, change := range map[string]func(*leapmuxv1.PublishArtifactRequest){
		"fork":  func(r *leapmuxv1.PublishArtifactRequest) { r.Fork = true },
		"group": func(r *leapmuxv1.PublishArtifactRequest) { r.ParentGroupId = "group" },
		"path":  func(r *leapmuxv1.PublishArtifactRequest) { r.GroupRelativePath = "pick.png" },
		"card":  func(r *leapmuxv1.PublishArtifactRequest) { r.SuppressCard = true },
	} {
		changed := proto.CloneOf(request)
		change(changed)
		digest, err := artifactCaptureDigest(changed, "/work", "browser_capture:v1", changed.GetBrowserCapture())
		require.NoError(t, err)
		assert.NotEqual(t, original, digest, name)
	}
}

func TestPublishArtifactRefusesTwoCapturesInOneRequest(t *testing.T) {
	t.Parallel()
	svc, dispatcher, agentCaller, _ := artifactPublicationFixture(t)
	for name, caller := range map[string]channel.Caller{"the user": artifactTestCaller(t, svc), "an agent": agentCaller} {
		refusal := requireRejection(t, callArtifactRPC(t, dispatcher, caller, leapmuxv1connect.WorkerArtifactServicePublishArtifactProcedure, &leapmuxv1.PublishArtifactRequest{
			RequestId: "two-captures", ComputerCapture: screenshotCapture(),
			BrowserCapture: &leapmuxv1.ArtifactBrowserCapture{Capture: &leapmuxv1.ArtifactBrowserCapture_PickId{PickId: "pick"}},
		}, nil), codes.InvalidArgument)
		assert.Contains(t, refusal.message, "mutually exclusive", name)
	}
	assertArtifactTableCounts(t, svc, map[string]int{"artifact_revisions": 0})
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
	in, err := svc.readInlinePublicationInput(t.Context(), caller, request, "agent:"+caller.SourceTabID)
	require.NoError(t, err)
	prepared, err := svc.prepareAgentArtifactPublication(t.Context(), caller, request, in, turn)
	require.NoError(t, err)
	_, err = svc.Queries.SetAgentWorkspaceArchived(t.Context(), db.SetAgentWorkspaceArchivedParams{
		ID: caller.SourceTabID, WorkspaceArchived: true,
	})
	require.NoError(t, err)
	result, err := svc.commitAgentArtifactPublication(t.Context(), caller, turn, prepared)
	require.Error(t, err)
	var status *rpcStatusError
	require.ErrorAs(t, err, &status)
	assert.Equal(t, codes.FailedPrecondition, status.code)
	assert.Zero(t, result)
}

func TestArtifactPublicationLogsMetadataForAnAuthorizedParserRefusal(t *testing.T) {
	logs := testutil.CaptureDefaultLogger(t)
	_, dispatcher, caller, _ := artifactPublicationFixture(t)
	const marker = "privateReportFieldMarker"
	request := &leapmuxv1.PublishArtifactRequest{
		RequestId: "invalid-source", Kind: leapmuxv1.ArtifactKind_ARTIFACT_KIND_CHART,
		Title: "Invalid", Source: []byte(`{"shape":1,"privateReportFieldMarker":true}`),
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
			registerAgentWatch(svc, watch.ChannelID(), publisher.SourceTabID, watch)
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
	in, err := svc.readInlinePublicationInput(t.Context(), old, request, "agent:"+agentID)
	require.NoError(t, err)
	prepared, err := svc.prepareAgentArtifactPublication(t.Context(), old, request, in, turn)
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

	result, err := svc.commitAgentArtifactPublication(t.Context(), old, turn, prepared)
	require.ErrorIs(t, err, errArtifactAccess)
	assert.Zero(t, result)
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

func testPNGBytes(t *testing.T, w, h int) []byte {
	t.Helper()
	var buf bytes.Buffer
	require.NoError(t, png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, w, h))))
	return buf.Bytes()
}

func testJPEGBytes(t *testing.T, w, h int) []byte {
	t.Helper()
	var buf bytes.Buffer
	require.NoError(t, jpeg.Encode(&buf, image.NewRGBA(image.Rect(0, 0, w, h)), nil))
	return buf.Bytes()
}

func seedBrowserTabForArtifactTest(t *testing.T, svc *Service, owner userid.UserID, tabID, ownerTabID, workingDir string, archived bool) {
	t.Helper()
	payload := &leapmuxv1.TabPayload{
		Kind: &leapmuxv1.TabPayload_Browser{
			Browser: &leapmuxv1.BrowserTabPayload{
				Url:        "http://localhost:5173/settings?token=secret#frag",
				OwnerTabId: ownerTabID,
				Title:      "Settings",
			},
		},
	}
	blob, err := proto.Marshal(payload)
	require.NoError(t, err)
	require.NoError(t, svc.Queries.InsertWorkerTabPayload(t.Context(), db.InsertWorkerTabPayloadParams{
		UserID:     owner.String(),
		TabID:      tabID,
		TabType:    int64(leapmuxv1.TabType_TAB_TYPE_BROWSER),
		Payload:    blob,
		WorkingDir: workingDir,
	}))
	if archived {
		_, err = svc.DB.ExecContext(t.Context(),
			"UPDATE worker_tab_payloads SET workspace_archived = 1 WHERE user_id = ? AND tab_id = ?",
			owner.String(), tabID)
		require.NoError(t, err)
	}
}

func TestPublishArtifactBrowserCaptureHappyPathsAndIdempotency(t *testing.T) {
	t.Parallel()
	svc, dispatcher, agentCaller, _ := artifactPublicationFixture(t)
	svc.BrowserEnabled = true
	fake := newFakeBrowserManager(svc)
	svc.Browsers = fake
	browserDir := t.TempDir()
	seedBrowserTabForArtifactTest(t, svc, svc.RegisteredBy(), "b-tab-1", agentCaller.SourceTabID, browserDir, false)

	// Direct caller with ONLY SCOPE_BROWSER_READ + SCOPE_ARTIFACT_WRITE (NO SCOPE_FILE_READ!).
	directCaller := channel.NewCaller(svc.RegisteredBy(), authscope.MustNew(
		leapmuxv1.Scope_SCOPE_BROWSER_READ,
		leapmuxv1.Scope_SCOPE_ARTIFACT_WRITE,
		leapmuxv1.Scope_SCOPE_ARTIFACT_READ,
	))
	directCaller.ChannelLifetime = channel.NewChannelLifetime(t.Context())

	pngBytes := testPNGBytes(t, 40, 20)
	jpegBytes := testJPEGBytes(t, 32, 18)

	// Pre-register the fake session so we can attach downloads, picks, recording frames, and screenshot handler.
	rawSession, err := fake.Session(t.Context(), browser.SessionKey{
		UserID:     svc.RegisteredBy(),
		TabID:      "b-tab-1",
		URL:        "http://localhost:5173/settings?token=secret#frag",
		OwnerTabID: agentCaller.SourceTabID,
		WorkingDir: browserDir,
	})
	require.NoError(t, err)
	fs := rawSession.(*fakeBrowserSession)
	fs.onScreenshot = func(_ context.Context, pageID string, q *leapmuxv1.BrowserScreenshotQuery, _ browser.Actor) (*leapmuxv1.BrowserScreenshotResult, *leapmuxv1.BrowserTargetInfo, error) {
		assert.Equal(t, int32(contracts.MaxArtifactRasterDimension), q.GetMaxHeight())
		assert.Equal(t, int64(contracts.MaxArtifactRasterPixels), q.GetMaxPixels())
		return &leapmuxv1.BrowserScreenshotResult{
			Image: pngBytes, MimeType: "image/png", Width: 40, Height: 20,
		}, &leapmuxv1.BrowserTargetInfo{
			TabId: "b-tab-1", PageId: "p1", Url: "http://localhost:5173/settings?token=secret#frag", Title: "Settings",
		}, nil
	}
	fs.downloads = []*leapmuxv1.BrowserDownload{
		{DownloadId: "dl-csv", FileName: "metrics.csv", Url: "https://user:pw@app.test/metrics.csv?sig=1", Bytes: 12, Complete: true},
		{DownloadId: "dl-bad-csv", FileName: "corrupt.csv", Url: "https://app.test/corrupt.csv", Bytes: 4, Complete: true},
	}
	fs.downloadBodies = map[string][]byte{
		"dl-csv":     []byte("a,b\n1,2\n"),
		"dl-bad-csv": {0xff, 0xfe, 0x00, 0x01}, // invalid UTF-8 CSV -> falls back to BINARY
	}
	fs.picks = []*leapmuxv1.BrowserPick{
		{PickId: "pick-1", PageId: "p1", Url: "http://localhost:5173/settings?x=1", Role: "button", Name: "Save", Ref: "e12", CropPng: pngBytes, TimeUnixMs: 1765110000000},
	}
	fs.recordingFrames = map[string][]*leapmuxv1.MediaRecordedStill{
		"rec-1": {{Index: 0, OffsetMs: 0, TimeUnixMs: 1765110001000, MediaType: "image/jpeg", Image: jpegBytes}},
	}
	fs.recordingClips = map[string][]byte{
		"rec-clip": []byte("ftypisommoov"),
	}

	const pubProc = leapmuxv1connect.WorkerArtifactServicePublishArtifactProcedure

	// 1. Screenshot via direct caller without SCOPE_FILE_READ; inherits browserWorkingDir.
	shotReq := &leapmuxv1.PublishArtifactRequest{
		RequestId: "shot-1",
		BrowserCapture: &leapmuxv1.ArtifactBrowserCapture{
			Target:  &leapmuxv1.BrowserTarget{TabId: "b-tab-1"},
			Capture: &leapmuxv1.ArtifactBrowserCapture_Screenshot{Screenshot: &leapmuxv1.BrowserScreenshotQuery{}},
		},
	}
	var shotView leapmuxv1.ArtifactRevisionView
	callArtifactRPC(t, dispatcher, directCaller, pubProc, shotReq, &shotView)
	assert.Equal(t, leapmuxv1.ArtifactKind_ARTIFACT_KIND_IMAGE, shotView.GetRevision().GetKind())
	assert.Equal(t, "Settings", shotView.GetRevision().GetTitle())
	prov := shotView.GetRevision().GetProvenance().GetBrowser()
	require.NotNil(t, prov)
	assert.Equal(t, leapmuxv1.ArtifactBrowserCaptureKind_ARTIFACT_BROWSER_CAPTURE_KIND_SCREENSHOT, prov.GetCaptureKind())
	assert.Equal(t, "b-tab-1", prov.GetTabId())
	assert.Equal(t, "http://localhost:5173/settings", prov.GetSanitizedUrl())
	assert.Equal(t, 1, fs.screenshots)

	// Idempotent retry replays receipt without calling Screenshot a second time.
	var shotRetry leapmuxv1.ArtifactRevisionView
	callArtifactRPC(t, dispatcher, directCaller, pubProc, shotReq, &shotRetry)
	assert.True(t, proto.Equal(&shotView, &shotRetry))
	assert.Equal(t, 1, fs.screenshots, "idempotent retry must not re-capture the browser")

	// Conflicting query with same request_id returns AlreadyExists.
	conflictReq := proto.CloneOf(shotReq)
	conflictReq.GetBrowserCapture().GetScreenshot().FullPage = true
	conflict := callArtifactRPC(t, dispatcher, directCaller, pubProc, conflictReq, nil)
	require.Len(t, conflict.errors, 1)
	assert.EqualValues(t, codes.AlreadyExists, conflict.errors[0].code)

	// Verify ListArtifacts + GetArtifact + ListArtifactRevisions all surface Provenance & working_dir.
	var listed leapmuxv1.ListArtifactsResponse
	callArtifactRPC(t, dispatcher, directCaller, leapmuxv1connect.WorkerArtifactServiceListArtifactsProcedure, &leapmuxv1.ListArtifactsRequest{}, &listed)
	require.Len(t, listed.GetEntries(), 1)
	assert.Equal(t, "http://localhost:5173/settings", listed.GetEntries()[0].GetArtifact().GetLatest().GetRevision().GetProvenance().GetBrowser().GetSanitizedUrl())
	assert.Equal(t, pathutil.CanonicalizeAbsent(browserDir), listed.GetEntries()[0].GetArtifact().GetWorkingDir(), "direct browser capture inherits browser tab working_dir")
	assert.Empty(t, listed.GetEntries()[0].GetArtifact().GetSourcePath(), "browser captures keep source_path empty")

	var got leapmuxv1.GetArtifactResponse
	callArtifactRPC(t, dispatcher, directCaller, leapmuxv1connect.WorkerArtifactServiceGetArtifactProcedure, &leapmuxv1.GetArtifactRequest{
		Address:        testArtifactAddress(&shotView),
		Representation: leapmuxv1.ArtifactRepresentation_ARTIFACT_REPRESENTATION_SOURCE,
	}, &got)
	gotProv := got.GetView().GetRevision().GetProvenance().GetBrowser()
	require.NotNil(t, gotProv)
	assert.Equal(t, leapmuxv1.ArtifactBrowserCaptureKind_ARTIFACT_BROWSER_CAPTURE_KIND_SCREENSHOT, gotProv.GetCaptureKind())
	assert.Equal(t, "b-tab-1", gotProv.GetTabId())
	assert.Equal(t, "http://localhost:5173/settings", gotProv.GetSanitizedUrl())

	var revs leapmuxv1.ListArtifactRevisionsResponse
	callArtifactRPC(t, dispatcher, directCaller, leapmuxv1connect.WorkerArtifactServiceListArtifactRevisionsProcedure, &leapmuxv1.ListArtifactRevisionsRequest{
		Address: testArtifactAddress(&shotView),
	}, &revs)
	require.Len(t, revs.GetRevisions(), 1)
	revProv := revs.GetRevisions()[0].GetRevision().GetProvenance().GetBrowser()
	require.NotNil(t, revProv)
	assert.Equal(t, leapmuxv1.ArtifactBrowserCaptureKind_ARTIFACT_BROWSER_CAPTURE_KIND_SCREENSHOT, revProv.GetCaptureKind())
	assert.Equal(t, "b-tab-1", revProv.GetTabId())
	assert.Equal(t, "http://localhost:5173/settings", revProv.GetSanitizedUrl())

	// 2. Download, pick crop, and recording frame succeed without calling EnsureOpen.
	fs.ensureOpens = 0
	var dlView leapmuxv1.ArtifactRevisionView
	callArtifactRPC(t, dispatcher, directCaller, pubProc, &leapmuxv1.PublishArtifactRequest{
		RequestId: "dl-1",
		BrowserCapture: &leapmuxv1.ArtifactBrowserCapture{
			Target:  &leapmuxv1.BrowserTarget{TabId: "b-tab-1"},
			Capture: &leapmuxv1.ArtifactBrowserCapture_DownloadId{DownloadId: "dl-csv"},
		},
	}, &dlView)
	assert.Equal(t, leapmuxv1.ArtifactKind_ARTIFACT_KIND_CSV, dlView.GetRevision().GetKind())
	assert.Equal(t, "https://app.test/metrics.csv", dlView.GetRevision().GetProvenance().GetBrowser().GetSanitizedUrl())

	// Corrupt .csv falls back to BINARY when Kind == UNSPECIFIED and Base == nil.
	var fallbackView leapmuxv1.ArtifactRevisionView
	callArtifactRPC(t, dispatcher, directCaller, pubProc, &leapmuxv1.PublishArtifactRequest{
		RequestId: "dl-2",
		BrowserCapture: &leapmuxv1.ArtifactBrowserCapture{
			Target:  &leapmuxv1.BrowserTarget{TabId: "b-tab-1"},
			Capture: &leapmuxv1.ArtifactBrowserCapture_DownloadId{DownloadId: "dl-bad-csv"},
		},
	}, &fallbackView)
	assert.Equal(t, leapmuxv1.ArtifactKind_ARTIFACT_KIND_BINARY, fallbackView.GetRevision().GetKind())

	// Explicit Kind == CSV fails on corrupt .csv instead of falling back.
	explicitFail := callArtifactRPC(t, dispatcher, directCaller, pubProc, &leapmuxv1.PublishArtifactRequest{
		RequestId: "dl-3",
		Kind:      leapmuxv1.ArtifactKind_ARTIFACT_KIND_CSV,
		BrowserCapture: &leapmuxv1.ArtifactBrowserCapture{
			Target:  &leapmuxv1.BrowserTarget{TabId: "b-tab-1"},
			Capture: &leapmuxv1.ArtifactBrowserCapture_DownloadId{DownloadId: "dl-bad-csv"},
		},
	}, nil)
	require.Len(t, explicitFail.errors, 1)
	assert.EqualValues(t, codes.InvalidArgument, explicitFail.errors[0].code)

	// Invalid or mismatched media_type on a valid inferred download must fail
	// with InvalidArgument instead of silently downgrading to BINARY.
	badMediaType := callArtifactRPC(t, dispatcher, directCaller, pubProc, &leapmuxv1.PublishArtifactRequest{
		RequestId: "dl-bad-media",
		MediaType: "image/png",
		BrowserCapture: &leapmuxv1.ArtifactBrowserCapture{
			Target:  &leapmuxv1.BrowserTarget{TabId: "b-tab-1"},
			Capture: &leapmuxv1.ArtifactBrowserCapture_DownloadId{DownloadId: "dl-csv"},
		},
	}, nil)
	require.Len(t, badMediaType.errors, 1)
	assert.EqualValues(t, codes.InvalidArgument, badMediaType.errors[0].code)

	// Revising a CSV base with corrupt .csv inherits CSV and fails instead of silently falling back to BINARY.
	baseFail := callArtifactRPC(t, dispatcher, directCaller, pubProc, &leapmuxv1.PublishArtifactRequest{
		RequestId: "dl-4",
		Base:      testArtifactAddress(&dlView),
		BrowserCapture: &leapmuxv1.ArtifactBrowserCapture{
			Target:  &leapmuxv1.BrowserTarget{TabId: "b-tab-1"},
			Capture: &leapmuxv1.ArtifactBrowserCapture_DownloadId{DownloadId: "dl-bad-csv"},
		},
	}, nil)
	require.Len(t, baseFail.errors, 1)
	assert.EqualValues(t, codes.InvalidArgument, baseFail.errors[0].code)

	// Pick crop + recording frame.
	var pickView leapmuxv1.ArtifactRevisionView
	callArtifactRPC(t, dispatcher, directCaller, pubProc, &leapmuxv1.PublishArtifactRequest{
		RequestId: "pick-1",
		BrowserCapture: &leapmuxv1.ArtifactBrowserCapture{
			Target:  &leapmuxv1.BrowserTarget{TabId: "b-tab-1"},
			Capture: &leapmuxv1.ArtifactBrowserCapture_PickId{PickId: "pick-1"},
		},
	}, &pickView)
	assert.Equal(t, `button "Save"`, pickView.GetRevision().GetProvenance().GetBrowser().GetElementLabel())

	var frameView leapmuxv1.ArtifactRevisionView
	callArtifactRPC(t, dispatcher, directCaller, pubProc, &leapmuxv1.PublishArtifactRequest{
		RequestId: "frame-1",
		BrowserCapture: &leapmuxv1.ArtifactBrowserCapture{
			Target:  &leapmuxv1.BrowserTarget{TabId: "b-tab-1"},
			Capture: &leapmuxv1.ArtifactBrowserCapture_RecordingFrame{RecordingFrame: stillAt("rec-1", 0)},
		},
	}, &frameView)
	assert.Equal(t, "image/jpeg", frameView.GetRevision().GetMediaType())
	assert.Zero(t, fs.ensureOpens, "download, pick, and recording frame captures must not call EnsureOpen")

	// 3. Agent caller publishes screenshot using default tab (empty tab_id); message envelope carries provenance.
	var agentView leapmuxv1.ArtifactRevisionView
	callArtifactRPC(t, dispatcher, agentCaller, pubProc, &leapmuxv1.PublishArtifactRequest{
		RequestId: "agent-shot-1",
		BrowserCapture: &leapmuxv1.ArtifactBrowserCapture{
			Capture: &leapmuxv1.ArtifactBrowserCapture_Screenshot{Screenshot: &leapmuxv1.BrowserScreenshotQuery{}},
		},
	}, &agentView)
	msg, err := svc.Queries.GetMessageByAgentAndID(t.Context(), db.GetMessageByAgentAndIDParams{
		AgentID: agentCaller.SourceTabID, ID: agentView.GetOrigin().GetMessageId(),
	})
	require.NoError(t, err)
	rawMsg, err := msgcodec.Decompress(msg.Content, msg.ContentCompression)
	require.NoError(t, err)
	var env artifactPublicationEnvelope
	require.NoError(t, json.Unmarshal(rawMsg, &env))
	require.NotNil(t, env.Publication.Provenance)
	assert.Equal(t, "browser", env.Publication.Provenance.Kind)
	assert.Equal(t, "screenshot", env.Publication.Provenance.CaptureKind)
	assert.Equal(t, "http://localhost:5173/settings", env.Publication.Provenance.SanitizedURL)

	// Verify ListMessageArtifacts surfaces browser provenance on saved message blocks.
	require.NoError(t, svc.Queries.BindArtifactMessage(t.Context(), db.BindArtifactMessageParams{
		MessageID:    agentView.GetOrigin().GetMessageId(),
		BlockLocator: "image:v1:0@browser-prov",
		RevisionID:   agentView.GetRevision().GetRef().GetRevisionId(),
	}))
	var msgArts leapmuxv1.ListMessageArtifactsResponse
	callArtifactRPC(t, dispatcher, directCaller, leapmuxv1connect.WorkerArtifactServiceListMessageArtifactsProcedure, &leapmuxv1.ListMessageArtifactsRequest{
		MessageIds: []string{agentView.GetOrigin().GetMessageId()},
	}, &msgArts)
	require.Len(t, msgArts.GetEntries(), 1)
	msgProv := msgArts.GetEntries()[0].GetView().GetRevision().GetProvenance().GetBrowser()
	require.NotNil(t, msgProv)
	assert.Equal(t, leapmuxv1.ArtifactBrowserCaptureKind_ARTIFACT_BROWSER_CAPTURE_KIND_SCREENSHOT, msgProv.GetCaptureKind())
	assert.Equal(t, "b-tab-1", msgProv.GetTabId())
	assert.Equal(t, "http://localhost:5173/settings", msgProv.GetSanitizedUrl())

	// 4. Verify working_dir precedence: req.WorkingDir > agent/terminal WorkingDir > browser tab WorkingDir.
	artifactWorkingDir := func(artifactID string) string {
		var resp leapmuxv1.ListArtifactsResponse
		callArtifactRPC(t, dispatcher, directCaller, leapmuxv1connect.WorkerArtifactServiceListArtifactsProcedure, &leapmuxv1.ListArtifactsRequest{
			ArtifactIds: []string{artifactID},
		}, &resp)
		require.Len(t, resp.GetEntries(), 1)
		return resp.GetEntries()[0].GetArtifact().GetWorkingDir()
	}
	explicitDir := t.TempDir()

	// Direct caller with explicit req.WorkingDir overrides browser tab working_dir.
	var directExplicitView leapmuxv1.ArtifactRevisionView
	callArtifactRPC(t, dispatcher, directCaller, pubProc, &leapmuxv1.PublishArtifactRequest{
		RequestId:  "shot-explicit-wd",
		WorkingDir: explicitDir,
		BrowserCapture: &leapmuxv1.ArtifactBrowserCapture{
			Target:  &leapmuxv1.BrowserTarget{TabId: "b-tab-1"},
			Capture: &leapmuxv1.ArtifactBrowserCapture_Screenshot{Screenshot: &leapmuxv1.BrowserScreenshotQuery{}},
		},
	}, &directExplicitView)
	assert.Equal(t, pathutil.CanonicalizeAbsent(explicitDir), artifactWorkingDir(directExplicitView.GetRevision().GetRef().GetArtifactId()))

	// Agent caller without req.WorkingDir inherits agent working_dir over browser tab working_dir.
	agentRow, err := svc.Queries.GetAgentByID(t.Context(), agentCaller.SourceTabID)
	require.NoError(t, err)
	require.NotEqual(t, pathutil.CanonicalizeAbsent(browserDir), pathutil.CanonicalizeAbsent(agentRow.WorkingDir))
	assert.Equal(t, pathutil.CanonicalizeAbsent(agentRow.WorkingDir), artifactWorkingDir(agentView.GetRevision().GetRef().GetArtifactId()))

	// Agent caller with explicit req.WorkingDir overrides agent working_dir.
	var agentExplicitView leapmuxv1.ArtifactRevisionView
	callArtifactRPC(t, dispatcher, agentCaller, pubProc, &leapmuxv1.PublishArtifactRequest{
		RequestId:  "agent-shot-explicit-wd",
		WorkingDir: explicitDir,
		BrowserCapture: &leapmuxv1.ArtifactBrowserCapture{
			Target:  &leapmuxv1.BrowserTarget{TabId: "b-tab-1"},
			Capture: &leapmuxv1.ArtifactBrowserCapture_Screenshot{Screenshot: &leapmuxv1.BrowserScreenshotQuery{}},
		},
	}, &agentExplicitView)
	assert.Equal(t, pathutil.CanonicalizeAbsent(explicitDir), artifactWorkingDir(agentExplicitView.GetRevision().GetRef().GetArtifactId()))

	// Terminal caller with own working_dir inherits terminal working_dir; explicit req.WorkingDir overrides it.
	termDir := t.TempDir()
	seedArtifactTerminal(t, svc, "term-wd-1", termDir)
	termCaller := terminalArtifactCaller(t, svc, "term-wd-1", "term-launch-1")
	var termDefaultView, termExplicitView leapmuxv1.ArtifactRevisionView
	callArtifactRPC(t, dispatcher, termCaller, pubProc, &leapmuxv1.PublishArtifactRequest{
		RequestId: "term-shot-default-wd",
		BrowserCapture: &leapmuxv1.ArtifactBrowserCapture{
			Target:  &leapmuxv1.BrowserTarget{TabId: "b-tab-1"},
			Capture: &leapmuxv1.ArtifactBrowserCapture_Screenshot{Screenshot: &leapmuxv1.BrowserScreenshotQuery{}},
		},
	}, &termDefaultView)
	assert.Equal(t, pathutil.CanonicalizeAbsent(termDir), artifactWorkingDir(termDefaultView.GetRevision().GetRef().GetArtifactId()))

	callArtifactRPC(t, dispatcher, termCaller, pubProc, &leapmuxv1.PublishArtifactRequest{
		RequestId:  "term-shot-explicit-wd",
		WorkingDir: explicitDir,
		BrowserCapture: &leapmuxv1.ArtifactBrowserCapture{
			Target:  &leapmuxv1.BrowserTarget{TabId: "b-tab-1"},
			Capture: &leapmuxv1.ArtifactBrowserCapture_Screenshot{Screenshot: &leapmuxv1.BrowserScreenshotQuery{}},
		},
	}, &termExplicitView)
	assert.Equal(t, pathutil.CanonicalizeAbsent(explicitDir), artifactWorkingDir(termExplicitView.GetRevision().GetRef().GetArtifactId()))

	// Terminal caller with empty working_dir falls back to browser tab working_dir.
	seedArtifactTerminal(t, svc, "term-wd-empty", "")
	emptyTermCaller := terminalArtifactCaller(t, svc, "term-wd-empty", "term-launch-empty")
	var termFallbackView leapmuxv1.ArtifactRevisionView
	callArtifactRPC(t, dispatcher, emptyTermCaller, pubProc, &leapmuxv1.PublishArtifactRequest{
		RequestId: "term-shot-browser-wd",
		BrowserCapture: &leapmuxv1.ArtifactBrowserCapture{
			Target:  &leapmuxv1.BrowserTarget{TabId: "b-tab-1"},
			Capture: &leapmuxv1.ArtifactBrowserCapture_Screenshot{Screenshot: &leapmuxv1.BrowserScreenshotQuery{}},
		},
	}, &termFallbackView)
	assert.Equal(t, pathutil.CanonicalizeAbsent(browserDir), artifactWorkingDir(termFallbackView.GetRevision().GetRef().GetArtifactId()))
}

func TestPublishArtifactBrowserCaptureNegativeSecurityAndErrorMapping(t *testing.T) {
	t.Parallel()
	svc, dispatcher, agentCaller, sink := artifactPublicationFixture(t)
	svc.BrowserEnabled = true
	fake := newFakeBrowserManager(svc)
	svc.Browsers = fake
	const pubProc = leapmuxv1connect.WorkerArtifactServicePublishArtifactProcedure

	// 1. Agent with empty tab_id and no default browser tab -> NotFound (never panic).
	noDef := callArtifactRPC(t, dispatcher, agentCaller, pubProc, &leapmuxv1.PublishArtifactRequest{
		RequestId: "no-default",
		BrowserCapture: &leapmuxv1.ArtifactBrowserCapture{
			Capture: &leapmuxv1.ArtifactBrowserCapture_Screenshot{Screenshot: &leapmuxv1.BrowserScreenshotQuery{}},
		},
	}, nil)
	require.Len(t, noDef.errors, 1)
	assert.EqualValues(t, codes.NotFound, noDef.errors[0].code)

	seedBrowserTabForArtifactTest(t, svc, svc.RegisteredBy(), "b-live", agentCaller.SourceTabID, t.TempDir(), false)
	seedBrowserTabForArtifactTest(t, svc, svc.RegisteredBy(), "b-arch", agentCaller.SourceTabID, t.TempDir(), true)

	// A recording frame needs a selection, because the first picture is rarely the wanted one.
	for message, query := range map[string]*leapmuxv1.MediaRecordingFrameQuery{
		"requires still_index or offset_ms": {RecordingId: "rec-1"},
		"must not be negative":              {RecordingId: "rec-1", Frame: &leapmuxv1.MediaRecordingFrameQuery_OffsetMs{OffsetMs: -1}},
	} {
		refused := callArtifactRPC(t, dispatcher, agentCaller, pubProc, &leapmuxv1.PublishArtifactRequest{
			RequestId: "no-selection",
			BrowserCapture: &leapmuxv1.ArtifactBrowserCapture{
				Target:  &leapmuxv1.BrowserTarget{TabId: "b-live"},
				Capture: &leapmuxv1.ArtifactBrowserCapture_RecordingFrame{RecordingFrame: query},
			},
		}, nil)
		assert.Contains(t, requireRejection(t, refused, codes.InvalidArgument).message, message)
	}

	// 2. Missing SCOPE_BROWSER_READ -> PermissionDenied; missing SCOPE_ARTIFACT_WRITE -> PermissionDenied.
	noReadScope := channel.NewCaller(svc.RegisteredBy(), authscope.MustNew(leapmuxv1.Scope_SCOPE_ARTIFACT_WRITE))
	noReadScope.ChannelLifetime = channel.NewChannelLifetime(t.Context())
	w := callArtifactRPC(t, dispatcher, noReadScope, pubProc, &leapmuxv1.PublishArtifactRequest{
		RequestId: "no-scope",
		BrowserCapture: &leapmuxv1.ArtifactBrowserCapture{
			Target:  &leapmuxv1.BrowserTarget{TabId: "b-live"},
			Capture: &leapmuxv1.ArtifactBrowserCapture_Screenshot{Screenshot: &leapmuxv1.BrowserScreenshotQuery{}},
		},
	}, nil)
	require.Len(t, w.errors, 1)
	assert.EqualValues(t, codes.PermissionDenied, w.errors[0].code)

	noWriteScope := channel.NewCaller(svc.RegisteredBy(), authscope.MustNew(leapmuxv1.Scope_SCOPE_BROWSER_READ))
	noWriteScope.ChannelLifetime = channel.NewChannelLifetime(t.Context())
	w = callArtifactRPC(t, dispatcher, noWriteScope, pubProc, &leapmuxv1.PublishArtifactRequest{
		RequestId: "no-write-scope",
		BrowserCapture: &leapmuxv1.ArtifactBrowserCapture{
			Target:  &leapmuxv1.BrowserTarget{TabId: "b-live"},
			Capture: &leapmuxv1.ArtifactBrowserCapture_Screenshot{Screenshot: &leapmuxv1.BrowserScreenshotQuery{}},
		},
	}, nil)
	require.Len(t, w.errors, 1)
	assert.EqualValues(t, codes.PermissionDenied, w.errors[0].code)

	// 2b. Cross-owner tab_id -> NotFound without registering session.
	direct := artifactTestCaller(t, svc)
	seedBrowserTabForArtifactTest(t, svc, userid.MustNew("other-user"), "b-other-owner", "", t.TempDir(), false)
	w = callArtifactRPC(t, dispatcher, direct, pubProc, &leapmuxv1.PublishArtifactRequest{
		RequestId: "cross-owner-tab",
		BrowserCapture: &leapmuxv1.ArtifactBrowserCapture{
			Target:  &leapmuxv1.BrowserTarget{TabId: "b-other-owner"},
			Capture: &leapmuxv1.ArtifactBrowserCapture_Screenshot{Screenshot: &leapmuxv1.BrowserScreenshotQuery{}},
		},
	}, nil)
	require.Len(t, w.errors, 1)
	assert.EqualValues(t, codes.NotFound, w.errors[0].code)
	assert.Nil(t, fake.session("b-other-owner"), "cross-owner tab must fail before session registration")

	// 3. Mutual exclusion: source + browser_capture and source_path + browser_capture -> InvalidArgument.
	for _, tc := range []struct {
		name string
		req  *leapmuxv1.PublishArtifactRequest
	}{
		{
			name: "source + browser_capture",
			req: &leapmuxv1.PublishArtifactRequest{
				RequestId: "mut-1", Source: []byte("x"),
				BrowserCapture: &leapmuxv1.ArtifactBrowserCapture{
					Target:  &leapmuxv1.BrowserTarget{TabId: "b-live"},
					Capture: &leapmuxv1.ArtifactBrowserCapture_Screenshot{Screenshot: &leapmuxv1.BrowserScreenshotQuery{}},
				},
			},
		},
		{
			name: "source_path + browser_capture",
			req: &leapmuxv1.PublishArtifactRequest{
				RequestId: "mut-2", SourcePath: "/tmp/a.png",
				BrowserCapture: &leapmuxv1.ArtifactBrowserCapture{
					Target:  &leapmuxv1.BrowserTarget{TabId: "b-live"},
					Capture: &leapmuxv1.ArtifactBrowserCapture_Screenshot{Screenshot: &leapmuxv1.BrowserScreenshotQuery{}},
				},
			},
		},
		{
			name: "mismatched explicit kind",
			req: &leapmuxv1.PublishArtifactRequest{
				RequestId: "mut-3", Kind: leapmuxv1.ArtifactKind_ARTIFACT_KIND_PDF,
				BrowserCapture: &leapmuxv1.ArtifactBrowserCapture{
					Target:  &leapmuxv1.BrowserTarget{TabId: "b-live"},
					Capture: &leapmuxv1.ArtifactBrowserCapture_Screenshot{Screenshot: &leapmuxv1.BrowserScreenshotQuery{}},
				},
			},
		},
	} {
		res := callArtifactRPC(t, dispatcher, direct, pubProc, tc.req, nil)
		require.Len(t, res.errors, 1, tc.name)
		assert.EqualValues(t, codes.InvalidArgument, res.errors[0].code, tc.name)
	}

	// 4. Relayed caller -> PermissionDenied.
	relayed := agentCaller
	relayed.RelayWorkerID = "remote-worker"
	w = callArtifactRPC(t, dispatcher, relayed, pubProc, &leapmuxv1.PublishArtifactRequest{
		RequestId: "relayed",
		BrowserCapture: &leapmuxv1.ArtifactBrowserCapture{
			Target:  &leapmuxv1.BrowserTarget{TabId: "b-live"},
			Capture: &leapmuxv1.ArtifactBrowserCapture_Screenshot{Screenshot: &leapmuxv1.BrowserScreenshotQuery{}},
		},
	}, nil)
	require.Len(t, w.errors, 1)
	assert.EqualValues(t, codes.PermissionDenied, w.errors[0].code)

	// 4b. Subagent caller refused: unregistered subagent -> PermissionDenied; registered-launch child agent -> FailedPrecondition.
	require.NoError(t, svc.Queries.CreateChildAgent(t.Context(), db.CreateChildAgentParams{
		ID:            "sub-agent-1",
		ParentAgentID: sql.NullString{String: agentCaller.SourceTabID, Valid: true},
		WorkingDir:    t.TempDir(),
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
	}))
	subCaller := channel.LocalIPCCaller(svc.RegisteredBy())
	subCaller.SourceTabID = "sub-agent-1"
	subCaller.SourceTabType = leapmuxv1.TabType_TAB_TYPE_AGENT
	subCaller.ControlLaunchID = "sub-launch-1"
	w = callArtifactRPC(t, dispatcher, subCaller, pubProc, &leapmuxv1.PublishArtifactRequest{
		RequestId: "subagent-unreg",
		BrowserCapture: &leapmuxv1.ArtifactBrowserCapture{
			Target:  &leapmuxv1.BrowserTarget{TabId: "b-live"},
			Capture: &leapmuxv1.ArtifactBrowserCapture_Screenshot{Screenshot: &leapmuxv1.BrowserScreenshotQuery{}},
		},
	}, nil)
	require.Len(t, w.errors, 1)
	assert.EqualValues(t, codes.PermissionDenied, w.errors[0].code)

	require.True(t, svc.agentCleanups.registerResource("sub-agent-1", controlIPCResource{launchID: "sub-launch-1"}))
	w = callArtifactRPC(t, dispatcher, subCaller, pubProc, &leapmuxv1.PublishArtifactRequest{
		RequestId: "subagent-reg",
		BrowserCapture: &leapmuxv1.ArtifactBrowserCapture{
			Target:  &leapmuxv1.BrowserTarget{TabId: "b-live"},
			Capture: &leapmuxv1.ArtifactBrowserCapture_Screenshot{Screenshot: &leapmuxv1.BrowserScreenshotQuery{}},
		},
	}, nil)
	require.Len(t, w.errors, 1)
	assert.EqualValues(t, codes.FailedPrecondition, w.errors[0].code)

	// 5. Archived workspace browser tab -> FailedPrecondition without registering session.
	w = callArtifactRPC(t, dispatcher, direct, pubProc, &leapmuxv1.PublishArtifactRequest{
		RequestId: "archived-tab",
		BrowserCapture: &leapmuxv1.ArtifactBrowserCapture{
			Target:  &leapmuxv1.BrowserTarget{TabId: "b-arch"},
			Capture: &leapmuxv1.ArtifactBrowserCapture_Screenshot{Screenshot: &leapmuxv1.BrowserScreenshotQuery{}},
		},
	}, nil)
	require.Len(t, w.errors, 1)
	assert.EqualValues(t, codes.FailedPrecondition, w.errors[0].code)
	assert.Nil(t, fake.session("b-arch"), "archived tab must fail before session registration")

	// 6. Browser error mapping:
	//   - stale ref -> NotFound
	//   - wrapped UnavailableError timeout -> Unavailable
	//   - wrapped RouteError timeout -> Unavailable
	//   - RefusedError -> FailedPrecondition
	rawSession, err := fake.Session(t.Context(), browser.SessionKey{UserID: svc.RegisteredBy(), TabID: "b-live"})
	require.NoError(t, err)
	fs := rawSession.(*fakeBrowserSession)

	for _, tc := range []struct {
		name     string
		capErr   error
		wantCode codes.Code
	}{
		{"stale ref", browser.ErrStaleRef, codes.NotFound},
		{"wrapped unavailable timeout", fmt.Errorf("%w: %w", &browser.UnavailableError{Reason: "browser launch timed out"}, context.DeadlineExceeded), codes.Unavailable},
		{"wrapped route timeout", &browser.RouteError{NetworkWorkerID: "w-net", Cause: context.DeadlineExceeded}, codes.Unavailable},
		{"refused error", &browser.RefusedError{Message: "user controls browser"}, codes.FailedPrecondition},
	} {
		fs.onScreenshot = func(context.Context, string, *leapmuxv1.BrowserScreenshotQuery, browser.Actor) (*leapmuxv1.BrowserScreenshotResult, *leapmuxv1.BrowserTargetInfo, error) {
			return nil, nil, tc.capErr
		}
		res := callArtifactRPC(t, dispatcher, direct, pubProc, &leapmuxv1.PublishArtifactRequest{
			RequestId: "err-" + tc.name,
			BrowserCapture: &leapmuxv1.ArtifactBrowserCapture{
				Target:  &leapmuxv1.BrowserTarget{TabId: "b-live"},
				Capture: &leapmuxv1.ArtifactBrowserCapture_Screenshot{Screenshot: &leapmuxv1.BrowserScreenshotQuery{}},
			},
		}, nil)
		require.Len(t, res.errors, 1, tc.name)
		assert.EqualValues(t, tc.wantCode, res.errors[0].code, tc.name)
	}

	// 6a. Pick with empty CropPng -> NotFound; download exceeding MaxArtifactSourceBytes -> FailedPrecondition.
	fs.picks = []*leapmuxv1.BrowserPick{
		{PickId: "pick-empty", PageId: "p1", Url: "http://localhost:5173/settings", Role: "button", Name: "Empty"},
	}
	w = callArtifactRPC(t, dispatcher, direct, pubProc, &leapmuxv1.PublishArtifactRequest{
		RequestId: "pick-empty-crop",
		BrowserCapture: &leapmuxv1.ArtifactBrowserCapture{
			Target:  &leapmuxv1.BrowserTarget{TabId: "b-live"},
			Capture: &leapmuxv1.ArtifactBrowserCapture_PickId{PickId: "pick-empty"},
		},
	}, nil)
	require.Len(t, w.errors, 1)
	assert.EqualValues(t, codes.NotFound, w.errors[0].code)

	fs.downloads = []*leapmuxv1.BrowserDownload{
		{DownloadId: "dl-oversized", FileName: "huge.bin", Url: "https://app.test/huge.bin", Bytes: int64(contracts.MaxArtifactSourceBytes + 1), Complete: true},
	}
	fs.downloadBodies = map[string][]byte{
		"dl-oversized": make([]byte, contracts.MaxArtifactSourceBytes+1),
	}
	w = callArtifactRPC(t, dispatcher, direct, pubProc, &leapmuxv1.PublishArtifactRequest{
		RequestId: "dl-oversized",
		BrowserCapture: &leapmuxv1.ArtifactBrowserCapture{
			Target:  &leapmuxv1.BrowserTarget{TabId: "b-live"},
			Capture: &leapmuxv1.ArtifactBrowserCapture_DownloadId{DownloadId: "dl-oversized"},
		},
	}, nil)
	require.Len(t, w.errors, 1)
	assert.EqualValues(t, codes.FailedPrecondition, w.errors[0].code)

	// 6b. Mid-flight workspace archive cancels in-flight browser capture with FailedPrecondition (not Canceled).
	fs.onScreenshot = func(capCtx context.Context, _ string, _ *leapmuxv1.BrowserScreenshotQuery, _ browser.Actor) (*leapmuxv1.BrowserScreenshotResult, *leapmuxv1.BrowserTargetInfo, error) {
		svc.browserTabs.cancelUses(svc.RegisteredBy(), "b-live", errBrowserArchived, func(use *tabUse) bool {
			return use.cancelOnArchive
		})
		<-capCtx.Done()
		return nil, nil, capCtx.Err()
	}
	w = callArtifactRPC(t, dispatcher, direct, pubProc, &leapmuxv1.PublishArtifactRequest{
		RequestId: "mid-archive",
		BrowserCapture: &leapmuxv1.ArtifactBrowserCapture{
			Target:  &leapmuxv1.BrowserTarget{TabId: "b-live"},
			Capture: &leapmuxv1.ArtifactBrowserCapture_Screenshot{Screenshot: &leapmuxv1.BrowserScreenshotQuery{}},
		},
	}, nil)
	require.Len(t, w.errors, 1)
	assert.EqualValues(t, codes.FailedPrecondition, w.errors[0].code)
	assert.Equal(t, leapmuxv1.RpcErrorDomain_RPC_ERROR_DOMAIN_BROWSER, w.errors[0].domain)

	// 7. Root-agent turn ending mid-capture -> FailedPrecondition with ARTIFACT domain.
	pngBytes := testPNGBytes(t, 16, 16)
	fs.onScreenshot = func(context.Context, string, *leapmuxv1.BrowserScreenshotQuery, browser.Actor) (*leapmuxv1.BrowserScreenshotResult, *leapmuxv1.BrowserTargetInfo, error) {
		sink.SetTurnState(agent.TurnState{}, 2)
		return &leapmuxv1.BrowserScreenshotResult{Image: pngBytes, MimeType: "image/png", Width: 16, Height: 16}, &leapmuxv1.BrowserTargetInfo{TabId: "b-live", PageId: "p1"}, nil
	}
	w = callArtifactRPC(t, dispatcher, agentCaller, pubProc, &leapmuxv1.PublishArtifactRequest{
		RequestId: "turn-ended",
		BrowserCapture: &leapmuxv1.ArtifactBrowserCapture{
			Target:  &leapmuxv1.BrowserTarget{TabId: "b-live"},
			Capture: &leapmuxv1.ArtifactBrowserCapture_Screenshot{Screenshot: &leapmuxv1.BrowserScreenshotQuery{}},
		},
	}, nil)
	require.Len(t, w.errors, 1)
	assert.EqualValues(t, codes.FailedPrecondition, w.errors[0].code)
	assert.Equal(t, leapmuxv1.RpcErrorDomain_RPC_ERROR_DOMAIN_ARTIFACT, w.errors[0].domain)

	// 8. Browsers disabled -> FailedPrecondition with BROWSER domain.
	svc.BrowserEnabled = false
	w = callArtifactRPC(t, dispatcher, direct, pubProc, &leapmuxv1.PublishArtifactRequest{
		RequestId: "disabled",
		BrowserCapture: &leapmuxv1.ArtifactBrowserCapture{
			Target:  &leapmuxv1.BrowserTarget{TabId: "b-live"},
			Capture: &leapmuxv1.ArtifactBrowserCapture_Screenshot{Screenshot: &leapmuxv1.BrowserScreenshotQuery{}},
		},
	}, nil)
	require.Len(t, w.errors, 1)
	assert.EqualValues(t, codes.FailedPrecondition, w.errors[0].code)
	assert.Equal(t, leapmuxv1.RpcErrorDomain_RPC_ERROR_DOMAIN_BROWSER, w.errors[0].domain)
}

func TestPublishArtifactDiagnosticReportAndViewportMatrix(t *testing.T) {
	t.Parallel()
	svc, dispatcher, agentCaller, _ := artifactPublicationFixture(t)
	svc.BrowserEnabled = true
	fake := newFakeBrowserManager(svc)
	svc.Browsers = fake
	pubProc := leapmuxv1connect.WorkerArtifactServicePublishArtifactProcedure

	browserDir := t.TempDir()
	seedBrowserTabForArtifactTest(t, svc, svc.RegisteredBy(), "b-diag", "", browserDir, false)
	// Seed a network-routed browser tab to verify SCOPE_TUNNEL_OPEN enforcement.
	netPayload := &leapmuxv1.TabPayload{
		Kind: &leapmuxv1.TabPayload_Browser{
			Browser: &leapmuxv1.BrowserTabPayload{
				Url:             "http://localhost:5173/settings",
				NetworkWorkerId: "worker-net",
				Title:           "Remote",
			},
		},
	}
	netBlob, err := proto.Marshal(netPayload)
	require.NoError(t, err)
	require.NoError(t, svc.Queries.InsertWorkerTabPayload(t.Context(), db.InsertWorkerTabPayloadParams{
		UserID:     svc.RegisteredBy().String(),
		TabID:      "b-net",
		TabType:    int64(leapmuxv1.TabType_TAB_TYPE_BROWSER),
		Payload:    netBlob,
		WorkingDir: browserDir,
	}))

	rawSession, err := fake.Session(t.Context(), browser.SessionKey{
		UserID:     svc.RegisteredBy(),
		TabID:      "b-diag",
		URL:        "http://localhost:5173/settings?token=secret#frag",
		WorkingDir: browserDir,
	})
	require.NoError(t, err)
	fs := rawSession.(*fakeBrowserSession)
	fs.SetController(leapmuxv1.BrowserController_BROWSER_CONTROLLER_USER)

	directReadOnly := channel.NewCaller(svc.RegisteredBy(), authscope.MustNew(
		leapmuxv1.Scope_SCOPE_ARTIFACT_WRITE,
		leapmuxv1.Scope_SCOPE_ARTIFACT_READ,
		leapmuxv1.Scope_SCOPE_BROWSER_READ,
	))
	directReadOnly.ChannelLifetime = channel.NewChannelLifetime(t.Context())
	directFull := channel.NewCaller(svc.RegisteredBy(), authscope.MustNew(
		leapmuxv1.Scope_SCOPE_ARTIFACT_WRITE,
		leapmuxv1.Scope_SCOPE_ARTIFACT_READ,
		leapmuxv1.Scope_SCOPE_BROWSER_READ,
		leapmuxv1.Scope_SCOPE_BROWSER_WRITE,
	))
	directFull.ChannelLifetime = channel.NewChannelLifetime(t.Context())

	// 1. Diagnostic report succeeds with SCOPE_BROWSER_READ only.
	var diagView leapmuxv1.ArtifactRevisionView
	w := callArtifactRPC(t, dispatcher, directReadOnly, pubProc, &leapmuxv1.PublishArtifactRequest{
		RequestId: "diag-1",
		BrowserCapture: &leapmuxv1.ArtifactBrowserCapture{
			Target:  &leapmuxv1.BrowserTarget{TabId: "b-diag"},
			Capture: &leapmuxv1.ArtifactBrowserCapture_DiagnosticReport{DiagnosticReport: &leapmuxv1.BrowserDiagnosticReportQuery{IncludeScreenshot: true}},
		},
	}, &diagView)
	require.Empty(t, w.errors)
	assert.Equal(t, leapmuxv1.ArtifactKind_ARTIFACT_KIND_MARKDOWN, diagView.GetRevision().GetKind())
	assert.Equal(t, leapmuxv1.ArtifactBrowserCaptureKind_ARTIFACT_BROWSER_CAPTURE_KIND_DIAGNOSTIC_REPORT,
		diagView.GetRevision().GetProvenance().GetBrowser().GetCaptureKind())

	// 2. Viewport matrix requires SCOPE_BROWSER_WRITE.
	w = callArtifactRPC(t, dispatcher, directReadOnly, pubProc, &leapmuxv1.PublishArtifactRequest{
		RequestId: "matrix-no-write",
		BrowserCapture: &leapmuxv1.ArtifactBrowserCapture{
			Target:  &leapmuxv1.BrowserTarget{TabId: "b-diag"},
			Capture: &leapmuxv1.ArtifactBrowserCapture_ViewportMatrix{ViewportMatrix: &leapmuxv1.BrowserViewportMatrixQuery{}},
		},
	}, nil)
	require.Len(t, w.errors, 1)
	assert.EqualValues(t, codes.PermissionDenied, w.errors[0].code)

	// 3. Viewport matrix on network-routed tab requires SCOPE_TUNNEL_OPEN.
	w = callArtifactRPC(t, dispatcher, directFull, pubProc, &leapmuxv1.PublishArtifactRequest{
		RequestId: "matrix-no-tunnel",
		BrowserCapture: &leapmuxv1.ArtifactBrowserCapture{
			Target:  &leapmuxv1.BrowserTarget{TabId: "b-net"},
			Capture: &leapmuxv1.ArtifactBrowserCapture_ViewportMatrix{ViewportMatrix: &leapmuxv1.BrowserViewportMatrixQuery{}},
		},
	}, nil)
	require.Len(t, w.errors, 1)
	assert.EqualValues(t, codes.PermissionDenied, w.errors[0].code)

	// 3b. Agent calling viewport_matrix while user controls the tab -> FailedPrecondition (never Internal).
	w = callArtifactRPC(t, dispatcher, agentCaller, pubProc, &leapmuxv1.PublishArtifactRequest{
		RequestId: "matrix-agent-under-user-control",
		BrowserCapture: &leapmuxv1.ArtifactBrowserCapture{
			Target:  &leapmuxv1.BrowserTarget{TabId: "b-diag"},
			Capture: &leapmuxv1.ArtifactBrowserCapture_ViewportMatrix{ViewportMatrix: &leapmuxv1.BrowserViewportMatrixQuery{}},
		},
	}, nil)
	require.Len(t, w.errors, 1)
	assert.EqualValues(t, codes.FailedPrecondition, w.errors[0].code)
	assert.Contains(t, w.errors[0].message, "user controls")

	// 4. Viewport matrix pre-validates base revision kind BEFORE mutating viewports.
	var htmlView leapmuxv1.ArtifactRevisionView
	w = callArtifactRPC(t, dispatcher, directFull, pubProc, &leapmuxv1.PublishArtifactRequest{
		RequestId: "base-html",
		Kind:      leapmuxv1.ArtifactKind_ARTIFACT_KIND_HTML,
		Title:     "Page",
		Source:    []byte("<h1>hello</h1>"),
	}, &htmlView)
	require.Empty(t, w.errors)
	beforeCalls := fs.viewportMatrices
	w = callArtifactRPC(t, dispatcher, directFull, pubProc, &leapmuxv1.PublishArtifactRequest{
		RequestId: "matrix-bad-base",
		Base: &leapmuxv1.ArtifactAddress{
			Ref:    htmlView.GetRevision().GetRef(),
			Source: htmlView.GetSource(),
		},
		BrowserCapture: &leapmuxv1.ArtifactBrowserCapture{
			Target:  &leapmuxv1.BrowserTarget{TabId: "b-diag"},
			Capture: &leapmuxv1.ArtifactBrowserCapture_ViewportMatrix{ViewportMatrix: &leapmuxv1.BrowserViewportMatrixQuery{}},
		},
	}, nil)
	require.Len(t, w.errors, 1)
	assert.EqualValues(t, codes.InvalidArgument, w.errors[0].code)
	assert.Equal(t, beforeCalls, fs.viewportMatrices, "base revision kind check must run before mutating browser viewports")

	// 5. Viewport matrix succeeds for direct user under USER control.
	var matrixView leapmuxv1.ArtifactRevisionView
	w = callArtifactRPC(t, dispatcher, directFull, pubProc, &leapmuxv1.PublishArtifactRequest{
		RequestId: "matrix-ok",
		BrowserCapture: &leapmuxv1.ArtifactBrowserCapture{
			Target:  &leapmuxv1.BrowserTarget{TabId: "b-diag"},
			Capture: &leapmuxv1.ArtifactBrowserCapture_ViewportMatrix{ViewportMatrix: &leapmuxv1.BrowserViewportMatrixQuery{}},
		},
	}, &matrixView)
	require.Empty(t, w.errors)
	assert.Equal(t, leapmuxv1.ArtifactKind_ARTIFACT_KIND_MARKDOWN, matrixView.GetRevision().GetKind())
	assert.Equal(t, leapmuxv1.ArtifactBrowserCaptureKind_ARTIFACT_BROWSER_CAPTURE_KIND_VIEWPORT_MATRIX,
		matrixView.GetRevision().GetProvenance().GetBrowser().GetCaptureKind())
}

func TestCaptureKindTokenCoversEveryEnumValue(t *testing.T) {
	t.Parallel()
	tokens := func(kind protoreflect.Enum) []string {
		var tokens []string
		values := kind.Descriptor().Values()
		for i := range values.Len() {
			tokens = append(tokens, captureKindToken(kind.Type().New(values.Get(i).Number())))
		}
		return append(tokens, captureKindToken(kind.Type().New(99)))
	}
	assert.Equal(t, []string{"", "screenshot", "download", "pick_crop", "recording_frame", "diagnostic_report", "viewport_matrix", "recording_clip", ""},
		tokens(leapmuxv1.ArtifactBrowserCaptureKind(0)))
	assert.Equal(t, []string{"", "screenshot", "pick_crop", "recording_frame", "recording_clip", ""},
		tokens(leapmuxv1.ArtifactComputerCaptureKind(0)))
}

func TestSendPayloadCreationError_ContextErrorsDoNotSayArtifact(t *testing.T) {
	t.Parallel()
	w := newTestWriter()
	sendPayloadCreationError(w, context.Canceled)
	require.Len(t, w.errors, 1)
	assert.EqualValues(t, codes.Canceled, w.errors[0].code)
	assert.NotContains(t, w.errors[0].message, "artifact")

	w2 := newTestWriter()
	sendPayloadCreationError(w2, context.DeadlineExceeded)
	require.Len(t, w2.errors, 1)
	assert.EqualValues(t, codes.DeadlineExceeded, w2.errors[0].code)
	assert.NotContains(t, w2.errors[0].message, "artifact")
}

func TestPublishBrowserCaptureStripsNULFromUntrustedMetadata(t *testing.T) {
	t.Parallel()
	svc, dispatcher, agentCaller, _ := artifactPublicationFixture(t)
	svc.BrowserEnabled = true
	fake := newFakeBrowserManager(svc)
	svc.Browsers = fake
	browserDir := t.TempDir()
	seedBrowserTabForArtifactTest(t, svc, svc.RegisteredBy(), "b-nul", agentCaller.SourceTabID, browserDir, false)

	directCaller := channel.NewCaller(svc.RegisteredBy(), authscope.MustNew(
		leapmuxv1.Scope_SCOPE_BROWSER_READ,
		leapmuxv1.Scope_SCOPE_ARTIFACT_WRITE,
		leapmuxv1.Scope_SCOPE_ARTIFACT_READ,
	))
	directCaller.ChannelLifetime = channel.NewChannelLifetime(t.Context())

	pngBytes := testPNGBytes(t, 32, 16)
	rawSession, err := fake.Session(t.Context(), browser.SessionKey{
		UserID:     svc.RegisteredBy(),
		TabID:      "b-nul",
		URL:        "http://localhost:5173/checkout",
		OwnerTabID: agentCaller.SourceTabID,
		WorkingDir: browserDir,
	})
	require.NoError(t, err)
	fs := rawSession.(*fakeBrowserSession)

	currentTitle := "Checkout\x00Page"
	fs.onScreenshot = func(_ context.Context, _ string, _ *leapmuxv1.BrowserScreenshotQuery, _ browser.Actor) (*leapmuxv1.BrowserScreenshotResult, *leapmuxv1.BrowserTargetInfo, error) {
		return &leapmuxv1.BrowserScreenshotResult{
			Image: pngBytes, MimeType: "image/png", Width: 32, Height: 16,
		}, &leapmuxv1.BrowserTargetInfo{
			TabId: "b-nul", PageId: "p1", Url: "http://localhost:5173/checkout", Title: currentTitle,
		}, nil
	}
	fs.picks = []*leapmuxv1.BrowserPick{
		{PickId: "pick-nul", PageId: "p1", Url: "http://localhost:5173/checkout", Role: "but\x00ton", Name: "Save\x00Now", Ref: "e1", CropPng: pngBytes, TimeUnixMs: 1765110000000},
	}

	const pubProc = leapmuxv1connect.WorkerArtifactServicePublishArtifactProcedure

	var shotView leapmuxv1.ArtifactRevisionView
	w := callArtifactRPC(t, dispatcher, directCaller, pubProc, &leapmuxv1.PublishArtifactRequest{
		RequestId: "nul-shot-1",
		BrowserCapture: &leapmuxv1.ArtifactBrowserCapture{
			Target:  &leapmuxv1.BrowserTarget{TabId: "b-nul"},
			Capture: &leapmuxv1.ArtifactBrowserCapture_Screenshot{Screenshot: &leapmuxv1.BrowserScreenshotQuery{}},
		},
	}, &shotView)
	require.Empty(t, w.errors)
	assert.Equal(t, "CheckoutPage", shotView.GetRevision().GetTitle())
	assert.Equal(t, "CheckoutPage", shotView.GetRevision().GetProvenance().GetBrowser().GetPageTitle())

	// A title consisting solely of NUL bytes must fall back to the URL host instead of failing validation.
	currentTitle = "\x00\x00"
	var fallbackShotView leapmuxv1.ArtifactRevisionView
	w = callArtifactRPC(t, dispatcher, directCaller, pubProc, &leapmuxv1.PublishArtifactRequest{
		RequestId: "nul-shot-2",
		BrowserCapture: &leapmuxv1.ArtifactBrowserCapture{
			Target:  &leapmuxv1.BrowserTarget{TabId: "b-nul"},
			Capture: &leapmuxv1.ArtifactBrowserCapture_Screenshot{Screenshot: &leapmuxv1.BrowserScreenshotQuery{}},
		},
	}, &fallbackShotView)
	require.Empty(t, w.errors)
	assert.Equal(t, "localhost:5173", fallbackShotView.GetRevision().GetTitle())
	assert.Empty(t, fallbackShotView.GetRevision().GetProvenance().GetBrowser().GetPageTitle())

	var pickView leapmuxv1.ArtifactRevisionView
	w = callArtifactRPC(t, dispatcher, directCaller, pubProc, &leapmuxv1.PublishArtifactRequest{
		RequestId: "nul-pick-1",
		BrowserCapture: &leapmuxv1.ArtifactBrowserCapture{
			Target:  &leapmuxv1.BrowserTarget{TabId: "b-nul"},
			Capture: &leapmuxv1.ArtifactBrowserCapture_PickId{PickId: "pick-nul"},
		},
	}, &pickView)
	require.Empty(t, w.errors)
	assert.Equal(t, `button "SaveNow"`, pickView.GetRevision().GetTitle())
	assert.Equal(t, `button "SaveNow"`, pickView.GetRevision().GetProvenance().GetBrowser().GetElementLabel())
}

func TestPublishArtifactBrowserCapture_PrevalidatesBaseAndPersistsImageDimensions(t *testing.T) {
	t.Parallel()
	svc, dispatcher, agentCaller, _ := artifactPublicationFixture(t)
	svc.BrowserEnabled = true
	fake := newFakeBrowserManager(svc)
	svc.Browsers = fake

	browserDir := t.TempDir()
	seedBrowserTabForArtifactTest(t, svc, svc.RegisteredBy(), "b-preval", agentCaller.SourceTabID, browserDir, false)
	directCaller := channel.NewCaller(svc.RegisteredBy(), mustScopes("artifact:read artifact:write browser:read browser:write"))
	directCaller.ChannelLifetime = channel.NewChannelLifetime(t.Context())

	rawSession, err := fake.Session(t.Context(), browser.SessionKey{
		UserID:     svc.RegisteredBy(),
		TabID:      "b-preval",
		URL:        "http://localhost:5173/dashboard",
		OwnerTabID: agentCaller.SourceTabID,
		WorkingDir: browserDir,
	})
	require.NoError(t, err)
	fs := rawSession.(*fakeBrowserSession)

	pngBytes := testPNGBytes(t, 40, 24)
	jpegBytes := testJPEGBytes(t, 36, 18)
	fs.onScreenshot = func(_ context.Context, _ string, _ *leapmuxv1.BrowserScreenshotQuery, _ browser.Actor) (*leapmuxv1.BrowserScreenshotResult, *leapmuxv1.BrowserTargetInfo, error) {
		return &leapmuxv1.BrowserScreenshotResult{
			Image: pngBytes, MimeType: "image/png", Width: 40, Height: 24,
		}, &leapmuxv1.BrowserTargetInfo{
			TabId: "b-preval", PageId: "p1", Url: "http://localhost:5173/dashboard", Title: "Dashboard",
		}, nil
	}
	fs.picks = []*leapmuxv1.BrowserPick{
		{PickId: "pick-dims", PageId: "p1", Url: "http://localhost:5173/dashboard", Role: "button", Name: "Go", CropPng: pngBytes, TimeUnixMs: 1765110000000},
	}
	fs.recordingFrames = map[string][]*leapmuxv1.MediaRecordedStill{
		"rec-dims": {{Index: 0, OffsetMs: 0, TimeUnixMs: 1765110000000, MediaType: "image/jpeg", Image: jpegBytes}},
	}

	const pubProc = leapmuxv1connect.WorkerArtifactServicePublishArtifactProcedure

	// 1. Publish Screenshot, PickCrop, RecordingFrame and verify persisted image_width/image_height.
	var shotV1 leapmuxv1.ArtifactRevisionView
	w := callArtifactRPC(t, dispatcher, directCaller, pubProc, &leapmuxv1.PublishArtifactRequest{
		RequestId: "dims-shot-1",
		BrowserCapture: &leapmuxv1.ArtifactBrowserCapture{
			Target:  &leapmuxv1.BrowserTarget{TabId: "b-preval"},
			Capture: &leapmuxv1.ArtifactBrowserCapture_Screenshot{Screenshot: &leapmuxv1.BrowserScreenshotQuery{}},
		},
	}, &shotV1)
	require.Empty(t, w.errors)
	assert.Equal(t, int32(40), shotV1.GetRevision().GetProvenance().GetBrowser().GetImageWidth())
	assert.Equal(t, int32(24), shotV1.GetRevision().GetProvenance().GetBrowser().GetImageHeight())

	var pickView leapmuxv1.ArtifactRevisionView
	w = callArtifactRPC(t, dispatcher, directCaller, pubProc, &leapmuxv1.PublishArtifactRequest{
		RequestId: "dims-pick-1",
		BrowserCapture: &leapmuxv1.ArtifactBrowserCapture{
			Target:  &leapmuxv1.BrowserTarget{TabId: "b-preval"},
			Capture: &leapmuxv1.ArtifactBrowserCapture_PickId{PickId: "pick-dims"},
		},
	}, &pickView)
	require.Empty(t, w.errors)
	assert.Equal(t, int32(40), pickView.GetRevision().GetProvenance().GetBrowser().GetImageWidth())
	assert.Equal(t, int32(24), pickView.GetRevision().GetProvenance().GetBrowser().GetImageHeight())

	var frameView leapmuxv1.ArtifactRevisionView
	w = callArtifactRPC(t, dispatcher, directCaller, pubProc, &leapmuxv1.PublishArtifactRequest{
		RequestId: "dims-frame-1",
		BrowserCapture: &leapmuxv1.ArtifactBrowserCapture{
			Target:  &leapmuxv1.BrowserTarget{TabId: "b-preval"},
			Capture: &leapmuxv1.ArtifactBrowserCapture_RecordingFrame{RecordingFrame: stillAt("rec-dims", 0)},
		},
	}, &frameView)
	require.Empty(t, w.errors)
	assert.Equal(t, int32(36), frameView.GetRevision().GetProvenance().GetBrowser().GetImageWidth())
	assert.Equal(t, int32(18), frameView.GetRevision().GetProvenance().GetBrowser().GetImageHeight())

	// 1b. Publish RecordingClip succeeds for FMP4 recordings and returns FailedPrecondition on MJPEG.
	fs.recordingClips = map[string][]byte{"rec-fmp4": []byte("ftypisommoov")}
	var clipView leapmuxv1.ArtifactRevisionView
	w = callArtifactRPC(t, dispatcher, directCaller, pubProc, &leapmuxv1.PublishArtifactRequest{
		RequestId: "clip-fmp4-1",
		BrowserCapture: &leapmuxv1.ArtifactBrowserCapture{
			Target: &leapmuxv1.BrowserTarget{TabId: "b-preval"},
			Capture: &leapmuxv1.ArtifactBrowserCapture_RecordingClip{
				RecordingClip: &leapmuxv1.MediaRecordingClipQuery{
					RecordingId:   "rec-fmp4",
					StartOffsetMs: 300,
					EndOffsetMs:   2000,
				},
			},
		},
	}, &clipView)
	require.Empty(t, w.errors)
	assert.Equal(t, leapmuxv1.ArtifactKind_ARTIFACT_KIND_BINARY, clipView.GetRevision().GetKind())
	assert.Equal(t, "video/mp4", clipView.GetRevision().GetMediaType())
	assert.Equal(t, leapmuxv1.ArtifactBrowserCaptureKind_ARTIFACT_BROWSER_CAPTURE_KIND_RECORDING_CLIP, clipView.GetRevision().GetProvenance().GetBrowser().GetCaptureKind())
	assert.EqualValues(t, fakeRecordingStart+300, clipView.GetRevision().GetProvenance().GetBrowser().GetCapturedAtUnixMs(), "the time of the clip, and not of its publication")

	w = callArtifactRPC(t, dispatcher, directCaller, pubProc, &leapmuxv1.PublishArtifactRequest{
		RequestId: "clip-mjpeg-fail",
		BrowserCapture: &leapmuxv1.ArtifactBrowserCapture{
			Target: &leapmuxv1.BrowserTarget{TabId: "b-preval"},
			Capture: &leapmuxv1.ArtifactBrowserCapture_RecordingClip{
				RecordingClip: &leapmuxv1.MediaRecordingClipQuery{
					RecordingId:   "rec-mjpeg",
					StartOffsetMs: 0,
					EndOffsetMs:   2000,
				},
			},
		},
	}, nil)
	require.Len(t, w.errors, 1)
	assert.EqualValues(t, codes.FailedPrecondition, w.errors[0].code)

	// Advance shotV1 to v2 so shotV1 becomes a stale base.
	var shotV2 leapmuxv1.ArtifactRevisionView
	w = callArtifactRPC(t, dispatcher, directCaller, pubProc, &leapmuxv1.PublishArtifactRequest{
		RequestId: "dims-shot-2",
		Kind:      leapmuxv1.ArtifactKind_ARTIFACT_KIND_IMAGE,
		Title:     "Dashboard v2",
		Source:    pngBytes,
		Base: &leapmuxv1.ArtifactAddress{
			Ref:    shotV1.GetRevision().GetRef(),
			Source: artifactLibrarySource(),
		},
	}, &shotV2)
	require.Empty(t, w.errors)

	fs.mu.Lock()
	shotsBefore := fs.screenshots
	diagsBefore := fs.diagnosticReports
	fs.mu.Unlock()

	// 2. Stale base on Screenshot fails with Aborted BEFORE capturing.
	w = callArtifactRPC(t, dispatcher, directCaller, pubProc, &leapmuxv1.PublishArtifactRequest{
		RequestId: "stale-shot",
		Base: &leapmuxv1.ArtifactAddress{
			Ref:    shotV1.GetRevision().GetRef(),
			Source: artifactLibrarySource(),
		},
		BrowserCapture: &leapmuxv1.ArtifactBrowserCapture{
			Target:  &leapmuxv1.BrowserTarget{TabId: "b-preval"},
			Capture: &leapmuxv1.ArtifactBrowserCapture_Screenshot{Screenshot: &leapmuxv1.BrowserScreenshotQuery{}},
		},
	}, nil)
	require.Len(t, w.errors, 1)
	assert.EqualValues(t, codes.Aborted, w.errors[0].code)

	// 3. Wrong-kind base (IMAGE base for MARKDOWN capture) on DiagnosticReport fails BEFORE capturing.
	w = callArtifactRPC(t, dispatcher, directCaller, pubProc, &leapmuxv1.PublishArtifactRequest{
		RequestId: "wrong-kind-diag",
		Base: &leapmuxv1.ArtifactAddress{
			Ref:    shotV2.GetRevision().GetRef(),
			Source: artifactLibrarySource(),
		},
		BrowserCapture: &leapmuxv1.ArtifactBrowserCapture{
			Target:  &leapmuxv1.BrowserTarget{TabId: "b-preval"},
			Capture: &leapmuxv1.ArtifactBrowserCapture_DiagnosticReport{DiagnosticReport: &leapmuxv1.BrowserDiagnosticReportQuery{}},
		},
	}, nil)
	require.Len(t, w.errors, 1)
	assert.EqualValues(t, codes.InvalidArgument, w.errors[0].code)

	fs.mu.Lock()
	assert.Equal(t, shotsBefore, fs.screenshots, "stale base must fail before capturing screenshot")
	assert.Equal(t, diagsBefore, fs.diagnosticReports, "wrong-kind base must fail before capturing diagnostic report")
	fs.mu.Unlock()

	// 4. Browser-tab error takes precedence over stale base.
	w = callArtifactRPC(t, dispatcher, directCaller, pubProc, &leapmuxv1.PublishArtifactRequest{
		RequestId: "missing-tab-before-stale-base",
		Base: &leapmuxv1.ArtifactAddress{
			Ref:    shotV1.GetRevision().GetRef(),
			Source: artifactLibrarySource(),
		},
		BrowserCapture: &leapmuxv1.ArtifactBrowserCapture{
			Target:  &leapmuxv1.BrowserTarget{TabId: "b-nonexistent"},
			Capture: &leapmuxv1.ArtifactBrowserCapture_Screenshot{Screenshot: &leapmuxv1.BrowserScreenshotQuery{}},
		},
	}, nil)
	require.Len(t, w.errors, 1)
	assert.EqualValues(t, codes.NotFound, w.errors[0].code)
	assert.Equal(t, leapmuxv1.RpcErrorDomain_RPC_ERROR_DOMAIN_BROWSER, w.errors[0].domain)
}

func TestPublishArtifact_OptionalBrowserProvenanceAndCrossWorkerCaptureRPCs(t *testing.T) {
	t.Parallel()
	svc, dispatcher, agentCaller, _ := artifactPublicationFixture(t)
	svc.BrowserEnabled = true
	fake := newFakeBrowserManager(svc)
	svc.Browsers = fake

	seedBrowserTabForArtifactTest(t, svc, svc.RegisteredBy(), "b-cross", agentCaller.SourceTabID, t.TempDir(), false)
	directFull := channel.NewCaller(svc.RegisteredBy(), mustScopes("artifact:read artifact:write browser:read browser:write"))
	directFull.ChannelLifetime = channel.NewChannelLifetime(t.Context())
	directNoBrowser := channel.NewCaller(svc.RegisteredBy(), mustScopes("artifact:read artifact:write"))
	directNoBrowser.ChannelLifetime = channel.NewChannelLifetime(t.Context())

	const pubProc = leapmuxv1connect.WorkerArtifactServicePublishArtifactProcedure

	// 1. CaptureBrowserReport & CaptureBrowserViewportMatrix RPCs return valid report payloads.
	var reportResp leapmuxv1.CaptureBrowserReportResponse
	w := callArtifactRPC(t, dispatcher, agentCaller, leapmuxv1connect.WorkerBrowserServiceCaptureBrowserReportProcedure, &leapmuxv1.CaptureBrowserReportRequest{
		Target: &leapmuxv1.BrowserTarget{TabId: "b-cross"},
	}, &reportResp)
	require.Empty(t, w.errors)
	assert.NotEmpty(t, reportResp.GetReportMarkdown())
	assert.Equal(t, "App", reportResp.GetDefaultTitle())
	assert.NotEmpty(t, reportResp.GetDefaultSummary())

	var matrixResp leapmuxv1.CaptureBrowserViewportMatrixResponse
	w = callArtifactRPC(t, dispatcher, agentCaller, leapmuxv1connect.WorkerBrowserServiceCaptureBrowserViewportMatrixProcedure, &leapmuxv1.CaptureBrowserViewportMatrixRequest{
		Target: &leapmuxv1.BrowserTarget{TabId: "b-cross"},
	}, &matrixResp)
	require.Empty(t, w.errors)
	assert.NotEmpty(t, matrixResp.GetReportMarkdown())
	assert.Equal(t, "App", matrixResp.GetDefaultTitle())
	assert.NotEmpty(t, matrixResp.GetDefaultSummary())

	// 2. PublishArtifact with BrowserProvenance sanitizes URL/strings and clamps negative dims.
	var provView leapmuxv1.ArtifactRevisionView
	w = callArtifactRPC(t, dispatcher, directFull, pubProc, &leapmuxv1.PublishArtifactRequest{
		RequestId: "remote-prov-1",
		Kind:      leapmuxv1.ArtifactKind_ARTIFACT_KIND_MARKDOWN,
		Title:     "Remote Report",
		Source:    reportResp.GetReportMarkdown(),
		BrowserProvenance: &leapmuxv1.ArtifactBrowserProvenance{
			CaptureKind:    leapmuxv1.ArtifactBrowserCaptureKind_ARTIFACT_BROWSER_CAPTURE_KIND_DIAGNOSTIC_REPORT,
			TabId:          "b-cross",
			PageId:         "p1",
			SanitizedUrl:   "https://user:secret@app.example:8443/report?token=xyz#frag",
			PageTitle:      "Report\x00Page",
			ViewportWidth:  -10,
			ViewportHeight: 800,
			ImageWidth:     -5,
			ImageHeight:    600,
		},
	}, &provView)
	require.Empty(t, w.errors)
	gotProv := provView.GetRevision().GetProvenance().GetBrowser()
	require.NotNil(t, gotProv)
	assert.Equal(t, "https://app.example:8443/report", gotProv.GetSanitizedUrl())
	assert.Equal(t, "ReportPage", gotProv.GetPageTitle())
	assert.Equal(t, int32(0), gotProv.GetViewportWidth())
	assert.Equal(t, int32(800), gotProv.GetViewportHeight())
	assert.Equal(t, int32(0), gotProv.GetImageWidth())
	assert.Equal(t, int32(600), gotProv.GetImageHeight())

	// 3. Missing SCOPE_BROWSER_READ is rejected with PermissionDenied (BROWSER domain).
	w = callArtifactRPC(t, dispatcher, directNoBrowser, pubProc, &leapmuxv1.PublishArtifactRequest{
		RequestId: "remote-prov-noscope",
		Kind:      leapmuxv1.ArtifactKind_ARTIFACT_KIND_MARKDOWN,
		Title:     "Remote Report",
		Source:    reportResp.GetReportMarkdown(),
		BrowserProvenance: &leapmuxv1.ArtifactBrowserProvenance{
			CaptureKind: leapmuxv1.ArtifactBrowserCaptureKind_ARTIFACT_BROWSER_CAPTURE_KIND_DIAGNOSTIC_REPORT,
		},
	}, nil)
	require.Len(t, w.errors, 1)
	assert.EqualValues(t, codes.PermissionDenied, w.errors[0].code)
	assert.Equal(t, leapmuxv1.RpcErrorDomain_RPC_ERROR_DOMAIN_BROWSER, w.errors[0].domain)

	// 4. Combining browser_capture and browser_provenance is rejected with InvalidArgument.
	w = callArtifactRPC(t, dispatcher, directFull, pubProc, &leapmuxv1.PublishArtifactRequest{
		RequestId: "remote-prov-both",
		BrowserCapture: &leapmuxv1.ArtifactBrowserCapture{
			Target:  &leapmuxv1.BrowserTarget{TabId: "b-cross"},
			Capture: &leapmuxv1.ArtifactBrowserCapture_DiagnosticReport{DiagnosticReport: &leapmuxv1.BrowserDiagnosticReportQuery{}},
		},
		BrowserProvenance: &leapmuxv1.ArtifactBrowserProvenance{
			CaptureKind: leapmuxv1.ArtifactBrowserCaptureKind_ARTIFACT_BROWSER_CAPTURE_KIND_DIAGNOSTIC_REPORT,
		},
	}, nil)
	require.Len(t, w.errors, 1)
	assert.EqualValues(t, codes.InvalidArgument, w.errors[0].code)
}

func TestPublishArtifactComputerProvenanceAndMutualExclusion(t *testing.T) {
	t.Parallel()
	svc, dispatcher, _, _ := artifactPublicationFixture(t)
	pubProc := leapmuxv1connect.WorkerArtifactServicePublishArtifactProcedure

	directWithComp := channel.NewCaller(svc.RegisteredBy(), authscope.MustNew(
		leapmuxv1.Scope_SCOPE_ARTIFACT_WRITE,
		leapmuxv1.Scope_SCOPE_ARTIFACT_READ,
		leapmuxv1.Scope_SCOPE_BROWSER_READ,
		leapmuxv1.Scope_SCOPE_COMPUTER_READ,
	))
	directWithComp.ChannelLifetime = channel.NewChannelLifetime(t.Context())
	directNoComp := channel.NewCaller(svc.RegisteredBy(), authscope.MustNew(
		leapmuxv1.Scope_SCOPE_ARTIFACT_WRITE,
		leapmuxv1.Scope_SCOPE_ARTIFACT_READ,
	))
	directNoComp.ChannelLifetime = channel.NewChannelLifetime(t.Context())
	registerTestComputerTab(t, svc, "comp-tab-1", "")

	// 1. Computer provenance persists via artifact_snapshot_computer_provenance and roundtrips cleanly.
	var pngBuf bytes.Buffer
	require.NoError(t, png.Encode(&pngBuf, image.NewRGBA(image.Rect(0, 0, 1, 1))))
	var compView leapmuxv1.ArtifactRevisionView
	w := callArtifactRPC(t, dispatcher, directWithComp, pubProc, &leapmuxv1.PublishArtifactRequest{
		RequestId: "comp-prov-1",
		Kind:      leapmuxv1.ArtifactKind_ARTIFACT_KIND_IMAGE,
		MediaType: "image/png",
		Title:     "Desktop Screenshot",
		Source:    pngBuf.Bytes(),
		ComputerProvenance: &leapmuxv1.ArtifactComputerProvenance{
			CaptureKind:      leapmuxv1.ArtifactComputerCaptureKind_ARTIFACT_COMPUTER_CAPTURE_KIND_SCREENSHOT,
			TabId:            "comp-tab-1",
			DisplayId:        "disp-1",
			AppName:          "Terminal",
			WindowTitle:      "zsh — workspace",
			ElementLabel:     "Run Button",
			CapturedAtUnixMs: 1700000000000,
			ImageWidth:       1280,
			ImageHeight:      720,
		},
	}, &compView)
	require.Empty(t, w.errors)
	gotComp := compView.GetRevision().GetProvenance().GetComputer()
	require.NotNil(t, gotComp)
	assert.Equal(t, leapmuxv1.ArtifactComputerCaptureKind_ARTIFACT_COMPUTER_CAPTURE_KIND_SCREENSHOT, gotComp.GetCaptureKind())
	assert.Equal(t, "comp-tab-1", gotComp.GetTabId())
	assert.Equal(t, "disp-1", gotComp.GetDisplayId())
	assert.Equal(t, "Terminal", gotComp.GetAppName())
	assert.Equal(t, "zsh — workspace", gotComp.GetWindowTitle())
	assert.Equal(t, "Run Button", gotComp.GetElementLabel())
	assert.Equal(t, int32(1280), gotComp.GetImageWidth())
	assert.Equal(t, int32(720), gotComp.GetImageHeight())

	// 2. JSON projection emits kind:"computer" with displayId/appName/windowTitle.
	jsonProv := artifactPublicationProvenanceFromProto(compView.GetRevision().GetProvenance())
	require.NotNil(t, jsonProv)
	assert.Equal(t, "computer", jsonProv.Kind)
	assert.Equal(t, "disp-1", jsonProv.DisplayID)
	assert.Equal(t, "Terminal", jsonProv.AppName)
	assert.Equal(t, "zsh — workspace", jsonProv.WindowTitle)

	// 3. Domain-tagged digest separates browser_provenance:v1 from computer_provenance:v1.
	browserReq := &leapmuxv1.PublishArtifactRequest{
		RequestId: "digest-sep",
		Kind:      leapmuxv1.ArtifactKind_ARTIFACT_KIND_IMAGE,
		Title:     "Same",
		Source:    []byte("img"),
		BrowserProvenance: &leapmuxv1.ArtifactBrowserProvenance{
			CaptureKind: leapmuxv1.ArtifactBrowserCaptureKind_ARTIFACT_BROWSER_CAPTURE_KIND_SCREENSHOT,
			TabId:       "t1",
		},
	}
	computerReq := &leapmuxv1.PublishArtifactRequest{
		RequestId: "digest-sep",
		Kind:      leapmuxv1.ArtifactKind_ARTIFACT_KIND_IMAGE,
		Title:     "Same",
		Source:    []byte("img"),
		ComputerProvenance: &leapmuxv1.ArtifactComputerProvenance{
			CaptureKind: leapmuxv1.ArtifactComputerCaptureKind_ARTIFACT_COMPUTER_CAPTURE_KIND_SCREENSHOT,
			TabId:       "t1",
		},
	}
	dBrowser, err := artifactPublicationDigest(browserReq, leapmuxv1.ArtifactKind_ARTIFACT_KIND_IMAGE, "shot.png", "", "", []byte("img"))
	require.NoError(t, err)
	dComputer, err := artifactPublicationDigest(computerReq, leapmuxv1.ArtifactKind_ARTIFACT_KIND_IMAGE, "shot.png", "", "", []byte("img"))
	require.NoError(t, err)
	assert.NotEqual(t, dBrowser, dComputer)

	// 4. Missing SCOPE_COMPUTER_READ is rejected with PermissionDenied (COMPUTER domain).
	w = callArtifactRPC(t, dispatcher, directNoComp, pubProc, &leapmuxv1.PublishArtifactRequest{
		RequestId: "comp-prov-noscope",
		Kind:      leapmuxv1.ArtifactKind_ARTIFACT_KIND_IMAGE,
		Title:     "Denied",
		Source:    []byte("img"),
		ComputerProvenance: &leapmuxv1.ArtifactComputerProvenance{
			CaptureKind: leapmuxv1.ArtifactComputerCaptureKind_ARTIFACT_COMPUTER_CAPTURE_KIND_SCREENSHOT,
		},
	}, nil)
	require.Len(t, w.errors, 1)
	assert.EqualValues(t, codes.PermissionDenied, w.errors[0].code)
	assert.Equal(t, leapmuxv1.RpcErrorDomain_RPC_ERROR_DOMAIN_COMPUTER, w.errors[0].domain)

	// 5. Mutual-exclusion: browser_provenance + computer_provenance is rejected.
	w = callArtifactRPC(t, dispatcher, directWithComp, pubProc, &leapmuxv1.PublishArtifactRequest{
		RequestId: "comp-prov-both",
		Kind:      leapmuxv1.ArtifactKind_ARTIFACT_KIND_IMAGE,
		Title:     "Both",
		Source:    []byte("img"),
		BrowserProvenance: &leapmuxv1.ArtifactBrowserProvenance{
			CaptureKind: leapmuxv1.ArtifactBrowserCaptureKind_ARTIFACT_BROWSER_CAPTURE_KIND_SCREENSHOT,
		},
		ComputerProvenance: &leapmuxv1.ArtifactComputerProvenance{
			CaptureKind: leapmuxv1.ArtifactComputerCaptureKind_ARTIFACT_COMPUTER_CAPTURE_KIND_SCREENSHOT,
		},
	}, nil)
	require.Len(t, w.errors, 1)
	assert.EqualValues(t, codes.InvalidArgument, w.errors[0].code)

	// 6. Mutual-exclusion: computer_capture + source is rejected.
	w = callArtifactRPC(t, dispatcher, directWithComp, pubProc, &leapmuxv1.PublishArtifactRequest{
		RequestId: "comp-cap-and-src",
		Source:    []byte("img"),
		ComputerCapture: &leapmuxv1.ArtifactComputerCapture{
			TabId:   "comp-tab-1",
			Capture: &leapmuxv1.ArtifactComputerCapture_Screenshot{Screenshot: &leapmuxv1.ComputerScreenshotQuery{}},
		},
	}, nil)
	require.Len(t, w.errors, 1)
	assert.EqualValues(t, codes.InvalidArgument, w.errors[0].code)
}
