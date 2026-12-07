package service

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/authscope"
	"github.com/leapmux/leapmux/internal/util/sqltime"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/channel"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
)

func TestArtifactHistoryUsesExclusiveCursorAndEncodedBudget(t *testing.T) {
	t.Parallel()
	svc, dispatcher, publisher, _ := artifactPublicationFixture(t)
	reader := artifactTestCaller(t, svc)
	reader.Scopes = authscope.MustNew(leapmuxv1.Scope_SCOPE_ARTIFACT_READ)
	publish := func(index int, base *leapmuxv1.ArtifactAddress) *leapmuxv1.ArtifactRevisionView {
		t.Helper()
		var result leapmuxv1.ArtifactRevisionView
		callArtifactRPC(t, dispatcher, publisher, leapmuxv1connect.WorkerArtifactServicePublishArtifactProcedure,
			&leapmuxv1.PublishArtifactRequest{
				RequestId: fmt.Sprintf("history-%d", index), Kind: leapmuxv1.ArtifactKind_ARTIFACT_KIND_BINARY,
				Base: base, Source: []byte{byte(index)}, Title: strings.Repeat("🦉", contracts.MaxArtifactTitleChars),
				Summary: strings.Repeat("📜", contracts.MaxArtifactSummaryChars),
			}, &result)
		return &result
	}
	const count = 130
	versions := make([]*leapmuxv1.ArtifactRevisionView, count)
	var base *leapmuxv1.ArtifactAddress
	for i := range versions {
		versions[i] = publish(i, base)
		base = testArtifactAddress(versions[i])
		require.EqualValues(t, i+1, versions[i].GetRevision().GetOrdinal())
	}
	source := testArtifactAddress(versions[0])
	list := func(before uint64, limit uint32, budget int) *leapmuxv1.ListArtifactRevisionsResponse {
		t.Helper()
		payload, err := proto.Marshal(&leapmuxv1.ListArtifactRevisionsRequest{
			Address: source, Limit: limit, BeforeOrdinal: before,
		})
		require.NoError(t, err)
		writer := newTestWriter()
		dispatcher.DispatchWith(t.Context(), reader, &leapmuxv1.InnerRpcRequest{
			Method: leapmuxv1connect.WorkerArtifactServiceListArtifactRevisionsProcedure, Payload: payload,
		}, &budgetWriter{ResponseWriter: writer, budget: budget})
		require.Empty(t, writer.rejections())
		require.Len(t, writer.responses, 1)
		encoded := writer.responses[0].GetPayload()
		if budget > 0 {
			assert.LessOrEqual(t, len(encoded), budget)
		}
		var page leapmuxv1.ListArtifactRevisionsResponse
		require.NoError(t, proto.Unmarshal(encoded, &page))
		return &page
	}
	first := list(0, 0, 0)
	require.Len(t, first.GetRevisions(), 25)
	assert.EqualValues(t, count, first.GetRevisions()[0].GetRevision().GetOrdinal())
	assert.EqualValues(t, count-24, first.GetNextBeforeOrdinal())
	capped := list(0, 250, 0)
	require.Len(t, capped.GetRevisions(), 100)
	assert.EqualValues(t, count-99, capped.GetNextBeforeOrdinal())
	assert.EqualValues(t, count-100, list(capped.GetNextBeforeOrdinal(), 1, 0).GetRevisions()[0].GetRevision().GetOrdinal())
	ended := list(1, 1, 0)
	assert.Empty(t, ended.GetRevisions())
	assert.Zero(t, ended.GetNextBeforeOrdinal())
	var cursor uint64
	next := count
	for {
		page := list(cursor, 100, contracts.MaxPlaintextPerChunk)
		require.NotEmpty(t, page.GetRevisions())
		assert.Less(t, len(page.GetRevisions()), 100)
		for _, revision := range page.GetRevisions() {
			require.Greater(t, next, 0)
			assert.EqualValues(t, next, revision.GetRevision().GetOrdinal())
			assert.True(t, proto.Equal(versions[next-1].GetRevision().GetRef(), revision.GetRevision().GetRef()))
			next--
		}
		cursor = page.GetNextBeforeOrdinal()
		if next == 0 {
			assert.Zero(t, cursor)
			break
		}
		require.EqualValues(t, next+1, cursor)
	}
}

func TestArtifactHistoryUsesOnlyTheAuthorizedReference(t *testing.T) {
	t.Parallel()
	svc, dispatcher, publisher, _ := artifactPublicationFixture(t)
	reader := artifactTestCaller(t, svc)
	publish := func(requestID string, base *leapmuxv1.ArtifactAddress) *leapmuxv1.ArtifactRevisionView {
		t.Helper()
		var result leapmuxv1.ArtifactRevisionView
		callArtifactRPC(t, dispatcher, publisher, leapmuxv1connect.WorkerArtifactServicePublishArtifactProcedure,
			&leapmuxv1.PublishArtifactRequest{RequestId: requestID, Kind: leapmuxv1.ArtifactKind_ARTIFACT_KIND_BINARY,
				Title: "Report", Source: []byte(requestID), Base: base}, &result)
		return &result
	}
	first := publish("initial", nil)
	second := publish("update", testArtifactAddress(first))
	other := publish("unrelated", nil)
	pin := pinArtifactForTest(t, svc, dispatcher, reader, "history-viewer", testArtifactAddress(first))
	seedArtifactAgent(t, svc, "fork")
	tx, err := svc.DB.BeginTx(t.Context(), nil)
	require.NoError(t, err)
	defer func() { _ = tx.Rollback() }()
	require.NoError(t, cloneAgentTranscript(t.Context(), svc.Queries.WithTx(tx), publisher.SourceTabID, "fork"))
	require.NoError(t, tx.Commit())
	forkFirst, err := svc.Queries.GetMessageByAgentIDAndSeq(t.Context(), db.GetMessageByAgentIDAndSeqParams{AgentID: "fork", Seq: first.GetOrigin().GetMessageSeq()})
	require.NoError(t, err)
	_, err = svc.DB.ExecContext(t.Context(), "UPDATE messages SET created_at = ? WHERE id = ?",
		sqltime.NewSQLiteTime(time.Date(2024, time.January, 1, 0, 0, 0, 0, time.UTC)), forkFirst.ID)
	require.NoError(t, err)

	list := func(caller channel.Caller, address *leapmuxv1.ArtifactAddress) *leapmuxv1.ListArtifactRevisionsResponse {
		t.Helper()
		var result leapmuxv1.ListArtifactRevisionsResponse
		callArtifactRPC(t, dispatcher, caller, leapmuxv1connect.WorkerArtifactServiceListArtifactRevisionsProcedure,
			&leapmuxv1.ListArtifactRevisionsRequest{Address: address}, &result)
		return &result
	}
	assert.Len(t, list(reader, testArtifactAddress(first)).GetRevisions(), 2)
	// Worker-wide non-archived local-control callers see full family history
	// with per-revision origins accurately resolved.
	local := list(publisher, testArtifactAddress(first)).GetRevisions()
	require.Len(t, local, 2)
	assert.EqualValues(t, 2, local[0].GetRevision().GetOrdinal())
	assert.EqualValues(t, 1, local[1].GetRevision().GetOrdinal())
	assert.Equal(t, second.GetOrigin().GetMessageId(), local[0].GetOrigin().GetMessageId())
	assert.Equal(t, first.GetOrigin().GetMessageId(), local[1].GetOrigin().GetMessageId())

	localTab := list(publisher, pin).GetRevisions()
	require.Len(t, localTab, 2)
	source := readArtifactTestSource(t, dispatcher, publisher, pin)
	assert.True(t, proto.Equal(pin, testArtifactAddress(source.GetView())))
	forkAddress := &leapmuxv1.ArtifactAddress{Ref: first.GetRevision().GetRef(), Source: artifactMessageSource(forkFirst.ID)}
	fromClone := list(reader, forkAddress).GetRevisions()
	require.Len(t, fromClone, 2)
	assert.Equal(t, "fork", fromClone[1].GetOrigin().GetAgentId())
	assert.Equal(t, forkFirst.ID, fromClone[1].GetOrigin().GetMessageId())
	assert.Equal(t, forkFirst.Seq, fromClone[1].GetOrigin().GetMessageSeq())
	// Local-control caller also reads the non-archived sibling fork occurrence.
	assert.Len(t, list(publisher, forkAddress).GetRevisions(), 2)

	wrongFamily := &leapmuxv1.ArtifactAddress{Ref: other.GetRevision().GetRef(), Source: first.GetSource()}
	otherPinnedVersion := &leapmuxv1.ArtifactAddress{Ref: second.GetRevision().GetRef(), Source: pin.GetSource()}
	assert.Equal(t, []byte("update"), readArtifactTestSource(t, dispatcher, reader, otherPinnedVersion).GetChunk())
	assert.Equal(t, []byte("update"), readArtifactTestSource(t, dispatcher, publisher, otherPinnedVersion).GetChunk())

	foreign := reader
	foreign.UserID = userid.MustNew("other-owner")
	noRead := reader
	noRead.Scopes = authscope.MustNew(leapmuxv1.Scope_SCOPE_FILE_READ)
	agentOnlyRead := reader
	agentOnlyRead.Scopes = authscope.MustNew(leapmuxv1.Scope_SCOPE_AGENT_READ)
	revokedLocal := publisher
	revokedLocal.ControlLaunchID = "revoked-launch"

	for _, tc := range []struct {
		caller  channel.Caller
		address *leapmuxv1.ArtifactAddress
		code    codes.Code
	}{
		{reader, wrongFamily, codes.NotFound},
		{foreign, testArtifactAddress(first), codes.PermissionDenied},
		{noRead, testArtifactAddress(first), codes.PermissionDenied},
		{agentOnlyRead, testArtifactAddress(first), codes.PermissionDenied},
		{revokedLocal, testArtifactAddress(first), codes.PermissionDenied},
	} {
		for _, rpc := range []struct {
			procedure string
			req       proto.Message
		}{
			{leapmuxv1connect.WorkerArtifactServiceListArtifactRevisionsProcedure, &leapmuxv1.ListArtifactRevisionsRequest{Address: tc.address}},
			{leapmuxv1connect.WorkerArtifactServiceGetArtifactProcedure, &leapmuxv1.GetArtifactRequest{
				Address: tc.address, Representation: leapmuxv1.ArtifactRepresentation_ARTIFACT_REPRESENTATION_SOURCE,
			}},
		} {
			result := callArtifactRPC(t, dispatcher, tc.caller, rpc.procedure, rpc.req, nil)
			require.Len(t, result.errors, 1)
			assert.EqualValues(t, tc.code, result.errors[0].code, rpc.procedure)
		}
	}
	noPin := callArtifactRPC(t, dispatcher, reader, leapmuxv1connect.WorkerPrivateServiceRegisterTabPayloadProcedure,
		artifactViewerTestRequest("wrong-family-tab", wrongFamily), nil)
	require.Len(t, noPin.errors, 1)
	assert.EqualValues(t, codes.NotFound, noPin.errors[0].code)

	_, err = svc.DB.ExecContext(t.Context(), "DELETE FROM messages WHERE agent_id = ?", publisher.SourceTabID)
	require.NoError(t, err)
	assert.Len(t, list(reader, forkAddress).GetRevisions(), 2)
	_, err = svc.DB.ExecContext(t.Context(), "DELETE FROM messages WHERE agent_id = ?", "fork")
	require.NoError(t, err)
	tabOnly := list(reader, pin).GetRevisions()
	require.Len(t, tabOnly, 2)
	for _, revision := range tabOnly {
		assert.Nil(t, revision.GetOrigin())
	}
	assert.Equal(t, []byte("initial"), readArtifactTestSource(t, dispatcher, reader, pin).GetChunk())
}

func TestFindArtifactOriginPrefersOriginalOverSameTimestampClone(t *testing.T) {
	t.Parallel()
	svc, dispatcher, publisher, _ := artifactPublicationFixture(t)
	reader := artifactTestCaller(t, svc)

	var first, second leapmuxv1.ArtifactRevisionView
	callArtifactRPC(t, dispatcher, publisher, leapmuxv1connect.WorkerArtifactServicePublishArtifactProcedure,
		&leapmuxv1.PublishArtifactRequest{
			RequestId: "orig-1", Kind: leapmuxv1.ArtifactKind_ARTIFACT_KIND_BINARY,
			Title: "Report", Source: []byte("v1"),
		}, &first)
	callArtifactRPC(t, dispatcher, publisher, leapmuxv1connect.WorkerArtifactServicePublishArtifactProcedure,
		&leapmuxv1.PublishArtifactRequest{
			RequestId: "orig-2", Kind: leapmuxv1.ArtifactKind_ARTIFACT_KIND_BINARY,
			Title: "Report", Source: []byte("v2"), Base: testArtifactAddress(&first),
		}, &second)

	// Prefix "000-" sorts strictly before every base58 message ID ('1'..'z').
	seedArtifactAgent(t, svc, "000-clone")
	tx, err := svc.DB.BeginTx(t.Context(), nil)
	require.NoError(t, err)
	defer func() { _ = tx.Rollback() }()
	require.NoError(t, cloneAgentTranscript(t.Context(), svc.Queries.WithTx(tx), publisher.SourceTabID, "000-clone"))
	require.NoError(t, tx.Commit())

	var resp leapmuxv1.ListArtifactRevisionsResponse
	callArtifactRPC(t, dispatcher, reader, leapmuxv1connect.WorkerArtifactServiceListArtifactRevisionsProcedure,
		&leapmuxv1.ListArtifactRevisionsRequest{Address: testArtifactAddress(&first)}, &resp)
	require.Len(t, resp.GetRevisions(), 2)
	assert.Equal(t, second.GetOrigin().GetMessageId(), resp.GetRevisions()[0].GetOrigin().GetMessageId())
	assert.Equal(t, publisher.SourceTabID, resp.GetRevisions()[0].GetOrigin().GetAgentId())
	assert.Equal(t, first.GetOrigin().GetMessageId(), resp.GetRevisions()[1].GetOrigin().GetMessageId())
}
