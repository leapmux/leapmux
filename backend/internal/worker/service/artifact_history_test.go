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
	reader.Scopes = authscope.MustNew(leapmuxv1.Scope_SCOPE_AGENT_READ)
	publish := func(index int, base *leapmuxv1.ArtifactAddress) *leapmuxv1.ArtifactRevision {
		t.Helper()
		var result leapmuxv1.ArtifactPublication
		callArtifactRPC(t, dispatcher, publisher, leapmuxv1connect.WorkerArtifactServicePublishArtifactProcedure,
			&leapmuxv1.PublishArtifactRequest{
				RequestId: fmt.Sprintf("history-%d", index), Kind: leapmuxv1.ArtifactKind_ARTIFACT_KIND_BINARY,
				Base: base, Source: []byte{byte(index)}, Title: strings.Repeat("🦉", contracts.MaxArtifactTitleChars),
				Summary: strings.Repeat("📜", contracts.MaxArtifactSummaryChars),
			}, &result)
		return result.GetRevision()
	}
	const count = 130
	versions := make([]*leapmuxv1.ArtifactRevision, count)
	var base *leapmuxv1.ArtifactAddress
	for i := range versions {
		versions[i] = publish(i, base)
		base = versions[i].GetAddress()
		require.EqualValues(t, i+1, versions[i].GetOrdinal())
	}
	source := versions[0].GetAddress()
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
	assert.EqualValues(t, count, first.GetRevisions()[0].GetOrdinal())
	assert.EqualValues(t, count-24, first.GetNextBeforeOrdinal())
	capped := list(0, 250, 0)
	require.Len(t, capped.GetRevisions(), 100)
	assert.EqualValues(t, count-99, capped.GetNextBeforeOrdinal())
	assert.EqualValues(t, count-100, list(capped.GetNextBeforeOrdinal(), 1, 0).GetRevisions()[0].GetOrdinal())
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
			assert.EqualValues(t, next, revision.GetOrdinal())
			assert.True(t, proto.Equal(versions[next-1].GetAddress().GetRef(), revision.GetAddress().GetRef()))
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
	publish := func(requestID string, base *leapmuxv1.ArtifactAddress) *leapmuxv1.ArtifactRevision {
		t.Helper()
		var result leapmuxv1.ArtifactPublication
		callArtifactRPC(t, dispatcher, publisher, leapmuxv1connect.WorkerArtifactServicePublishArtifactProcedure,
			&leapmuxv1.PublishArtifactRequest{RequestId: requestID, Kind: leapmuxv1.ArtifactKind_ARTIFACT_KIND_BINARY,
				Title: "Report", Source: []byte(requestID), Base: base}, &result)
		return result.GetRevision()
	}
	first := publish("initial", nil)
	second := publish("update", first.GetAddress())
	other := publish("unrelated", nil)
	pin := pinArtifactForTest(t, svc, dispatcher, reader, "history-viewer", first.GetAddress())
	seedArtifactAgent(t, svc, "fork")
	tx, err := svc.DB.BeginTx(t.Context(), nil)
	require.NoError(t, err)
	defer func() { _ = tx.Rollback() }()
	require.NoError(t, cloneAgentTranscript(t.Context(), svc.Queries.WithTx(tx), publisher.SourceTabID, "fork"))
	require.NoError(t, tx.Commit())
	forkFirst, err := svc.Queries.GetMessageByAgentIDAndSeq(t.Context(), db.GetMessageByAgentIDAndSeqParams{AgentID: "fork", Seq: first.GetOriginMessageSeq()})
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
	assert.Len(t, list(reader, first.GetAddress()).GetRevisions(), 2)
	local := list(publisher, first.GetAddress()).GetRevisions()
	require.Len(t, local, 1)
	assert.EqualValues(t, 1, local[0].GetOrdinal())
	localTab := list(publisher, pin).GetRevisions()
	require.Len(t, localTab, 1)
	assert.Equal(t, first.GetOriginMessageId(), localTab[0].GetOriginMessageId())
	source := readArtifactTestSource(t, dispatcher, publisher, pin)
	assert.True(t, proto.Equal(pin, source.GetRevision().GetAddress()))
	assert.Equal(t, first.GetOriginMessageId(), source.GetOrigin().GetMessageId())
	assert.Equal(t, publisher.SourceTabID, source.GetOrigin().GetAgentId())
	forkAddress := &leapmuxv1.ArtifactAddress{Ref: first.GetAddress().GetRef(), Source: artifactMessageSource(forkFirst.ID)}
	fromClone := list(reader, forkAddress).GetRevisions()
	require.Len(t, fromClone, 2)
	assert.Equal(t, "fork", fromClone[1].GetOriginAgentId())
	assert.Equal(t, forkFirst.ID, fromClone[1].GetOriginMessageId())
	assert.Equal(t, forkFirst.Seq, fromClone[1].GetOriginMessageSeq())

	wrongFamily := &leapmuxv1.ArtifactAddress{Ref: other.GetAddress().GetRef(), Source: first.GetAddress().GetSource()}
	otherVersion := &leapmuxv1.ArtifactAddress{Ref: second.GetAddress().GetRef(), Source: first.GetAddress().GetSource()}
	otherPinnedVersion := &leapmuxv1.ArtifactAddress{Ref: second.GetAddress().GetRef(), Source: pin.GetSource()}
	assert.Equal(t, []byte("update"), readArtifactTestSource(t, dispatcher, reader, otherPinnedVersion).GetChunk())
	foreign := reader
	foreign.UserID = userid.MustNew("other-owner")
	noRead := reader
	noRead.Scopes = authscope.MustNew(leapmuxv1.Scope_SCOPE_FILE_READ)
	for _, tc := range []struct {
		caller  channel.Caller
		address *leapmuxv1.ArtifactAddress
	}{
		{reader, wrongFamily}, {publisher, forkAddress}, {publisher, otherVersion},
		{publisher, otherPinnedVersion}, {foreign, first.GetAddress()}, {noRead, first.GetAddress()},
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
			assert.EqualValues(t, codes.PermissionDenied, result.errors[0].code, rpc.procedure)
		}
	}
	noPin := callArtifactRPC(t, dispatcher, reader, leapmuxv1connect.WorkerPrivateServiceRegisterTabPayloadProcedure,
		artifactViewerTestRequest("wrong-family-tab", wrongFamily), nil)
	require.Len(t, noPin.errors, 1)
	assert.EqualValues(t, codes.PermissionDenied, noPin.errors[0].code)

	_, err = svc.DB.ExecContext(t.Context(), "DELETE FROM messages WHERE agent_id = ?", publisher.SourceTabID)
	require.NoError(t, err)
	assert.Len(t, list(reader, forkAddress).GetRevisions(), 2)
	_, err = svc.DB.ExecContext(t.Context(), "DELETE FROM messages WHERE agent_id = ?", "fork")
	require.NoError(t, err)
	tabOnly := list(reader, pin).GetRevisions()
	require.Len(t, tabOnly, 2)
	for _, revision := range tabOnly {
		assert.Empty(t, revision.GetOriginAgentId())
		assert.Empty(t, revision.GetOriginMessageId())
		assert.Zero(t, revision.GetOriginMessageSeq())
	}
	assert.Equal(t, []byte("initial"), readArtifactTestSource(t, dispatcher, reader, pin).GetChunk())
}
