package service

import (
	"bytes"
	"context"
	"crypto/sha256"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/msgcodec"
	"github.com/leapmux/leapmux/internal/util/sqltime"
	"github.com/leapmux/leapmux/internal/worker/channel"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
)

func seedArtifactMessage(t *testing.T, svc *Service, agentID, messageID string) db.Message {
	t.Helper()
	content, compression := msgcodec.Compress([]byte(`{"content":"stored chart or Markdown"}`))
	seq, err := createMessageRow(t.Context(), svc.Queries, db.CreateMessageParams{
		ID: messageID, AgentID: agentID, Source: leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT,
		Content: content, ContentCompression: compression, CreatedAt: sqltime.NewSQLiteTime(svc.Clock.Now()),
		SpanLines: "[]",
	})
	require.NoError(t, err)
	require.Positive(t, seq)
	row, err := svc.Queries.GetMessageByAgentAndID(t.Context(), db.GetMessageByAgentAndIDParams{AgentID: agentID, ID: messageID})
	require.NoError(t, err)
	return row
}

func TestArtifactDiscoveryKeepsIndependentOccurrencesAndClones(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	caller := artifactTestCaller(t, svc)
	seedArtifactAgent(t, svc, "agent")
	seedArtifactAgent(t, svc, "clone")
	message := seedArtifactMessage(t, svc, "agent", "source-message")
	tx, err := svc.DB.BeginTx(t.Context(), nil)
	require.NoError(t, err)
	defer func() { _ = tx.Rollback() }()
	require.NoError(t, cloneAgentTranscript(t.Context(), svc.Queries.WithTx(tx), "agent", "clone"))
	require.NoError(t, tx.Commit())
	clone, err := svc.Queries.GetMessageByAgentIDAndSeq(t.Context(), db.GetMessageByAgentIDAndSeqParams{AgentID: "clone", Seq: message.Seq})
	require.NoError(t, err)
	assert.Equal(t, message.ID, clone.ArtifactOriginalMessageID)
	assert.Equal(t, storedArtifactFingerprint(message), storedArtifactFingerprint(clone))

	first := &leapmuxv1.DiscoveredArtifact{BlockLocator: "md:v1:0:0:20", Kind: leapmuxv1.ArtifactKind_ARTIFACT_KIND_CSV, Title: "Table", Source: []byte("Name,Time\na,0002")}
	second := proto.CloneOf(first)
	second.BlockLocator = "md:v1:0:21:41"
	bad := proto.CloneOf(first)
	bad.BlockLocator, bad.Source = "md:v1:0:42:50", []byte("a,b\nwrong")
	batch := &leapmuxv1.ArtifactDiscoveryBatch{MessageId: clone.ID, MessageSha256: storedArtifactFingerprint(clone),
		Blocks: []*leapmuxv1.DiscoveredArtifact{first, second, bad}}
	request := &leapmuxv1.DiscoverArtifactsRequest{Input: &leapmuxv1.DiscoverArtifactsRequest_Batch{Batch: batch}}
	res, err := svc.discoverArtifacts(t.Context(), caller, request, nil)
	require.NoError(t, err)
	require.Len(t, res.GetBlocks(), 3)
	a, b := res.Blocks[0].GetRevision(), res.Blocks[1].GetRevision()
	require.NotNil(t, a)
	require.NotNil(t, b)
	assert.Equal(t, clone.ID, a.GetOriginMessageId())
	assert.NotEqual(t, a.GetAddress().GetRef().GetRevisionId(), b.GetAddress().GetRef().GetRevisionId())
	assert.Contains(t, res.Blocks[2].GetDiagnostic(), "record 2")

	batch.MessageId, batch.MessageSha256 = message.ID, storedArtifactFingerprint(message)
	same, err := svc.discoverArtifacts(t.Context(), caller, request, nil)
	require.NoError(t, err)
	assert.True(t, proto.Equal(a.GetAddress().GetRef(), same.Blocks[0].GetRevision().GetAddress().GetRef()))
	batch.MessageSha256 = bytes.Repeat([]byte{42}, 32)
	_, err = svc.discoverArtifacts(t.Context(), caller, request, nil)
	require.ErrorIs(t, err, errArtifactAccess)

	body, err := svc.getArtifact(t.Context(), caller, &leapmuxv1.GetArtifactRequest{
		Address: a.GetAddress(), Representation: leapmuxv1.ArtifactRepresentation_ARTIFACT_REPRESENTATION_DELIMITED_TABLE,
	}, nil)
	require.NoError(t, err)
	var table leapmuxv1.ArtifactReportTable
	require.NoError(t, proto.Unmarshal(body.GetChunk(), &table))
	require.Len(t, table.GetRows(), 1)
	assert.Equal(t, "0002", table.Rows[0].Cells[1].GetText())
}

func TestArtifactDiscoveryTransferUsesExactSessionLifetime(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	seedArtifactAgent(t, svc, "agent")
	row := seedArtifactMessage(t, svc, "agent", "row")
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	oldCaller := artifactTestCaller(t, svc)
	oldCaller.ChannelLifetime = channel.NewChannelLifetime(ctx)
	replacement := artifactTestCaller(t, svc)
	batch := &leapmuxv1.ArtifactDiscoveryBatch{
		MessageId: row.ID, MessageSha256: storedArtifactFingerprint(row),
		Blocks: []*leapmuxv1.DiscoveredArtifact{{
			BlockLocator: "md:v1:0:0:60000", Kind: leapmuxv1.ArtifactKind_ARTIFACT_KIND_CSV,
			Title: "Big", Source: append([]byte("field\n"), bytes.Repeat([]byte("x"), 60000)...),
		}},
	}
	payload, err := proto.MarshalOptions{Deterministic: true}.Marshal(batch)
	require.NoError(t, err)
	sum := sha256.Sum256(payload)
	start := &leapmuxv1.StageArtifactDiscoveryRequest{Action: &leapmuxv1.StageArtifactDiscoveryRequest_Start{
		Start: &leapmuxv1.StartArtifactDiscovery{MessageId: row.ID, Size: uint64(len(payload)), Sha256: sum[:]},
	}}
	progress, err := svc.stageArtifactDiscovery(ctx, oldCaller, start, nil)
	require.NoError(t, err)
	appendChunk := func(caller channel.Caller, transfer string, from, to int, data []byte) (*leapmuxv1.ArtifactDiscoveryProgress, error) {
		return svc.stageArtifactDiscovery(t.Context(), caller, &leapmuxv1.StageArtifactDiscoveryRequest{Action: &leapmuxv1.StageArtifactDiscoveryRequest_Append{
			Append: &leapmuxv1.AppendArtifactDiscovery{TransferId: transfer, Offset: uint64(from), Data: data[from:to]},
		}}, nil)
	}
	_, err = appendChunk(replacement, progress.TransferId, 0, 20, payload)
	require.ErrorIs(t, err, errArtifactAccess)
	cancel()
	_, err = svc.stageArtifactDiscovery(t.Context(), oldCaller, start, nil)
	require.ErrorIs(t, err, errArtifactAccess)
	_, err = appendChunk(oldCaller, progress.TransferId, 0, 20, payload)
	require.ErrorIs(t, err, errArtifactAccess)

	next, err := svc.stageArtifactDiscovery(t.Context(), replacement, start, nil)
	require.NoError(t, err)
	_, err = appendChunk(replacement, next.TransferId, 1, 2, payload)
	require.ErrorContains(t, err, "offset")
	_, err = appendChunk(replacement, next.TransferId, 0, 40000, payload)
	require.NoError(t, err)
	repeated, err := appendChunk(replacement, next.TransferId, 0, 40000, payload)
	require.NoError(t, err)
	assert.EqualValues(t, 40000, repeated.Received)
	_, err = appendChunk(replacement, next.TransferId, 40000, len(payload), payload)
	require.NoError(t, err)
	result, err := svc.discoverArtifacts(t.Context(), replacement, &leapmuxv1.DiscoverArtifactsRequest{Input: &leapmuxv1.DiscoverArtifactsRequest_StagedTransferId{
		StagedTransferId: next.TransferId,
	}}, nil)
	require.NoError(t, err)
	require.Len(t, result.GetBlocks(), 1)
	require.NotNil(t, result.Blocks[0].GetRevision())
}
