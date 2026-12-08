package service

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	"google.golang.org/grpc/codes"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/util/msgcodec"
	"github.com/leapmux/leapmux/internal/util/sqltime"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/artifact"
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
	a, b := res.Blocks[0].GetView(), res.Blocks[1].GetView()
	require.NotNil(t, a)
	require.NotNil(t, b)
	assert.Equal(t, clone.ID, a.GetOrigin().GetMessageId())
	assert.NotEqual(t, a.GetRevision().GetRef().GetRevisionId(), b.GetRevision().GetRef().GetRevisionId())
	assert.Contains(t, res.Blocks[2].GetDiagnostic(), "record 2")

	batch.MessageId, batch.MessageSha256 = message.ID, storedArtifactFingerprint(message)
	same, err := svc.discoverArtifacts(t.Context(), caller, request, nil)
	require.NoError(t, err)
	assert.True(t, proto.Equal(a.GetRevision().GetRef(), same.Blocks[0].GetView().GetRevision().GetRef()))
	batch.MessageSha256 = bytes.Repeat([]byte{42}, 32)
	_, err = svc.discoverArtifacts(t.Context(), caller, request, nil)
	require.ErrorIs(t, err, errArtifactAccess)

	body, err := svc.getArtifact(t.Context(), caller, &leapmuxv1.GetArtifactRequest{
		Address: testArtifactAddress(a), Representation: leapmuxv1.ArtifactRepresentation_ARTIFACT_REPRESENTATION_DELIMITED_TABLE,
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
	require.NotNil(t, result.Blocks[0].GetView())
}

func TestArtifactDiscoveryKeepsValidSiblingWhenDiagnosticExceedsReplyBudget(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	caller := artifactTestCaller(t, svc)
	seedArtifactAgent(t, svc, "agent")
	row := seedArtifactMessage(t, svc, "agent", "message")
	unknownField := strings.Repeat("欄", 2000)
	request := &leapmuxv1.DiscoverArtifactsRequest{Input: &leapmuxv1.DiscoverArtifactsRequest_Batch{
		Batch: &leapmuxv1.ArtifactDiscoveryBatch{MessageId: row.ID, MessageSha256: storedArtifactFingerprint(row),
			Blocks: []*leapmuxv1.DiscoveredArtifact{
				{BlockLocator: "chart:v1:0", Kind: leapmuxv1.ArtifactKind_ARTIFACT_KIND_CHART, Title: "Bad chart",
					Source: []byte(`{"` + unknownField + `":0}`)},
				{BlockLocator: "md:v1:0:0:20", Kind: leapmuxv1.ArtifactKind_ARTIFACT_KIND_CSV, Title: "Table", Source: []byte("Name,Time\na,2")},
			}},
	}}
	writer := &budgetWriter{budget: 2048}
	result, err := svc.discoverArtifacts(t.Context(), caller, request, writer)
	require.NoError(t, err)
	require.Len(t, result.GetBlocks(), 2)
	assert.LessOrEqual(t, proto.Size(result), writer.budget)
	assert.Contains(t, result.Blocks[0].GetDiagnostic(), "invalid chart")
	assert.True(t, utf8.ValidString(result.Blocks[0].GetDiagnostic()))
	saved := result.Blocks[1].GetView()
	require.NotNil(t, saved)
	body, err := svc.getArtifact(t.Context(), caller, &leapmuxv1.GetArtifactRequest{
		Address: testArtifactAddress(saved), Representation: leapmuxv1.ArtifactRepresentation_ARTIFACT_REPRESENTATION_SOURCE,
	}, nil)
	require.NoError(t, err)
	assert.Equal(t, []byte("Name,Time\na,2"), body.GetChunk())
}

func TestArtifactDiscoveryKeepsStagedSiblingWhenLocatorExceedsReplyBudget(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	caller := artifactTestCaller(t, svc)
	seedArtifactAgent(t, svc, "agent")
	row := seedArtifactMessage(t, svc, "agent", "message")
	const validLocator = "md:v1:0:0:20"
	const budget = 512
	malformed := testDiscoveryCSV(strings.Repeat("measurement-label-", 32), "Name,Time\na,1")
	valid := testDiscoveryCSV(validLocator, "Name,Time\na,2")
	request := stageArtifactBatchForTest(t, svc, caller, discoverArtifactRequest(row, malformed, valid).GetBatch())
	response, err := svc.discoverArtifacts(t.Context(), caller, request, &budgetWriter{budget: budget})
	require.NoError(t, err)
	require.Len(t, response.GetBlocks(), 2)
	assert.LessOrEqual(t, proto.Size(response), budget)
	assert.Empty(t, response.Blocks[0].GetBlockLocator())
	assert.Equal(t, "unsupported artifact block locator", response.Blocks[0].GetDiagnostic())
	assert.Equal(t, validLocator, response.Blocks[1].GetBlockLocator())
	revision := response.Blocks[1].GetView()
	require.NotNil(t, revision)
	body, err := svc.getArtifact(t.Context(), caller, &leapmuxv1.GetArtifactRequest{
		Address: testArtifactAddress(revision), Representation: leapmuxv1.ArtifactRepresentation_ARTIFACT_REPRESENTATION_SOURCE,
	}, nil)
	require.NoError(t, err)
	assert.Equal(t, valid.GetSource(), body.GetChunk())
}
func stageArtifactBatchForTest(t *testing.T, svc *Service, caller channel.Caller, batch *leapmuxv1.ArtifactDiscoveryBatch) *leapmuxv1.DiscoverArtifactsRequest {
	t.Helper()
	payload, err := proto.MarshalOptions{Deterministic: true}.Marshal(batch)
	require.NoError(t, err)
	sum := sha256.Sum256(payload)
	progress, err := svc.stageArtifactDiscovery(t.Context(), caller, &leapmuxv1.StageArtifactDiscoveryRequest{
		Action: &leapmuxv1.StageArtifactDiscoveryRequest_Start{Start: &leapmuxv1.StartArtifactDiscovery{
			MessageId: batch.GetMessageId(), Size: uint64(len(payload)), Sha256: sum[:],
		}},
	}, nil)
	require.NoError(t, err)
	_, err = svc.stageArtifactDiscovery(t.Context(), caller, &leapmuxv1.StageArtifactDiscoveryRequest{
		Action: &leapmuxv1.StageArtifactDiscoveryRequest_Append{Append: &leapmuxv1.AppendArtifactDiscovery{
			TransferId: progress.GetTransferId(), Data: payload,
		}},
	}, nil)
	require.NoError(t, err)
	return &leapmuxv1.DiscoverArtifactsRequest{
		Input: &leapmuxv1.DiscoverArtifactsRequest_StagedTransferId{StagedTransferId: progress.GetTransferId()},
	}
}

func TestArtifactDiscoveryCommitRetainsSlotAfterIdleTimeout(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	clock := testutil.NewQuartzMock(t)
	svc.Clock = clock
	caller := artifactTestCaller(t, svc)
	seedArtifactAgent(t, svc, "agent")
	row := seedArtifactMessage(t, svc, "agent", "message")
	payload, err := proto.Marshal(&leapmuxv1.ArtifactDiscoveryBatch{MessageId: row.ID, MessageSha256: storedArtifactFingerprint(row)})
	require.NoError(t, err)
	sum := sha256.Sum256(payload)
	start := &leapmuxv1.StageArtifactDiscoveryRequest{Action: &leapmuxv1.StageArtifactDiscoveryRequest_Start{
		Start: &leapmuxv1.StartArtifactDiscovery{MessageId: row.ID, Size: uint64(len(payload)), Sha256: sum[:]},
	}}
	stage, err := svc.stageArtifactDiscovery(t.Context(), caller, start, nil)
	require.NoError(t, err)
	_, err = svc.stageArtifactDiscovery(t.Context(), caller, &leapmuxv1.StageArtifactDiscoveryRequest{
		Action: &leapmuxv1.StageArtifactDiscoveryRequest_Append{
			Append: &leapmuxv1.AppendArtifactDiscovery{TransferId: stage.GetTransferId(), Data: payload},
		},
	}, nil)
	require.NoError(t, err)
	_, finish, err := svc.loadDiscoveryBatch(caller, &leapmuxv1.DiscoverArtifactsRequest{
		Input: &leapmuxv1.DiscoverArtifactsRequest_StagedTransferId{StagedTransferId: stage.GetTransferId()},
	})
	require.NoError(t, err)
	t.Cleanup(finish)
	clock.Advance(artifactDiscoveryIdleTimeout).MustWait(t.Context())
	for range maxArtifactDiscoveryTransfers - 1 {
		_, err := svc.stageArtifactDiscovery(t.Context(), caller, start, nil)
		require.NoError(t, err)
	}
	_, err = svc.stageArtifactDiscovery(t.Context(), caller, start, nil)
	assert.ErrorContains(t, err, "too many discovery transfers")
	finish()
	_, err = svc.stageArtifactDiscovery(t.Context(), caller, start, nil)
	require.NoError(t, err)
}

func TestArtifactMessageFingerprintMatchesIndependentDigest(t *testing.T) {
	t.Parallel()
	const source = leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT
	const kind = leapmuxv1.AssembledMessageKind_ASSEMBLED_MESSAGE_KIND_TEXT
	const completion = leapmuxv1.MessageCompletion_MESSAGE_COMPLETION_FINISHED
	const raw = leapmuxv1.ContentCompression_CONTENT_COMPRESSION_NONE
	const compressed = leapmuxv1.ContentCompression_CONTENT_COMPRESSION_ZSTD
	content := []byte("abc")
	supplement := []byte{0, 'x', 'y', 255}
	fingerprint := artifactMessageFingerprint(content, supplement, source, kind, completion, raw, compressed)
	// SHA-256 of 00000003 616263 00000004 007879ff 00000002 00000001 00000004 00000001 00000002.
	assert.Equal(t, "64ee650719ac94b2736fa18ce14240cc99de99f915298f65d70f9a6339b5b9dc", hex.EncodeToString(fingerprint))
	absentEnums := artifactMessageFingerprint(content, supplement, source, 0, 0, compressed, raw)
	assert.Equal(t, "700dbe4eef75ce6133d16f5bd3c7c779bf7c874aafceb4dc22b09592388c1365", hex.EncodeToString(absentEnums))
	for _, alternate := range [][]byte{
		artifactMessageFingerprint([]byte("abd"), supplement, source, kind, completion, raw, compressed),
		artifactMessageFingerprint(content, []byte{0, 'x', 'z', 255}, source, kind, completion, raw, compressed),
		artifactMessageFingerprint(content, supplement, leapmuxv1.MessageSource_MESSAGE_SOURCE_USER, kind, completion, raw, compressed),
		artifactMessageFingerprint(content, supplement, source, 0, completion, raw, compressed),
		artifactMessageFingerprint(content, supplement, source, kind, leapmuxv1.MessageCompletion_MESSAGE_COMPLETION_COMPLETE, raw, compressed),
		artifactMessageFingerprint(content, supplement, source, kind, completion, compressed, compressed),
		artifactMessageFingerprint(content, supplement, source, kind, completion, raw, raw),
	} {
		assert.NotEqual(t, fingerprint, alternate)
	}
}

func discoverArtifactRequest(row db.Message, blocks ...*leapmuxv1.DiscoveredArtifact) *leapmuxv1.DiscoverArtifactsRequest {
	return &leapmuxv1.DiscoverArtifactsRequest{Input: &leapmuxv1.DiscoverArtifactsRequest_Batch{
		Batch: &leapmuxv1.ArtifactDiscoveryBatch{MessageId: row.ID, MessageSha256: storedArtifactFingerprint(row), Blocks: blocks},
	}}
}

func testDiscoveryCSV(locator, data string) *leapmuxv1.DiscoveredArtifact {
	return &leapmuxv1.DiscoveredArtifact{BlockLocator: locator, Kind: leapmuxv1.ArtifactKind_ARTIFACT_KIND_CSV,
		Title: "Timings", Source: []byte(data)}
}

func assertArtifactTableCounts(t *testing.T, svc *Service, want map[string]int) {
	t.Helper()
	for table, expected := range want {
		var count int
		require.NoError(t, svc.DB.QueryRowContext(t.Context(), "SELECT COUNT(*) FROM "+table).Scan(&count), table)
		assert.Equal(t, expected, count, table)
	}
}

func TestArtifactDiscoveryChecksFreshEligibilityAndRollsBackSiblingWrites(t *testing.T) {
	t.Parallel()
	svc, dispatcher, _ := setupTestService(t)
	caller := artifactTestCaller(t, svc)
	seedArtifactAgent(t, svc, "agent")
	row := seedArtifactMessage(t, svc, "agent", "message")
	req := discoverArtifactRequest(row,
		testDiscoveryCSV("md:v1:0:0:10", "Name\nA"), testDiscoveryCSV("md:v1:0:20:30", "Name\nB"))
	procedure := leapmuxv1connect.WorkerArtifactServiceDiscoverArtifactsProcedure

	foreign := caller
	foreign.UserID = userid.MustNew("another-owner")
	refusal := callArtifactRPC(t, dispatcher, foreign, procedure, req, nil)
	require.Len(t, refusal.errors, 1)
	assert.EqualValues(t, codes.PermissionDenied, refusal.errors[0].code)

	// The current stored row changes after the browser captures its proof.
	_, err := svc.DB.ExecContext(t.Context(), "UPDATE messages SET completion = ? WHERE id = ?",
		leapmuxv1.MessageCompletion_MESSAGE_COMPLETION_INTERRUPTED, row.ID)
	require.NoError(t, err)
	refusal = callArtifactRPC(t, dispatcher, caller, procedure, req, nil)
	require.Len(t, refusal.errors, 1)
	assert.EqualValues(t, codes.PermissionDenied, refusal.errors[0].code)
	_, err = svc.DB.ExecContext(t.Context(), "UPDATE messages SET completion = NULL WHERE id = ?", row.ID)
	require.NoError(t, err)

	_, err = svc.DB.ExecContext(t.Context(), `CREATE TRIGGER refuse_second_artifact BEFORE INSERT ON artifact_discovery_identities
		WHEN NEW.block_locator LIKE 'md:v1:0:20:30@%' BEGIN SELECT RAISE(ABORT, 'test refuses the second item'); END`)
	require.NoError(t, err)
	refusal = callArtifactRPC(t, dispatcher, caller, procedure, req, nil)
	require.Len(t, refusal.errors, 1)
	assert.EqualValues(t, codes.Internal, refusal.errors[0].code)
	assertArtifactTableCounts(t, svc, map[string]int{
		"artifact_families": 0, "artifact_revisions": 0, "artifact_snapshots": 0,
		"artifact_discovery_identities": 0, "artifact_message_refs": 0,
	})
	_, err = svc.DB.ExecContext(t.Context(), "DROP TRIGGER refuse_second_artifact")
	require.NoError(t, err)
	var retry leapmuxv1.DiscoverArtifactsResponse
	callArtifactRPC(t, dispatcher, caller, procedure, req, &retry)
	require.Len(t, retry.Blocks, 2)
	for _, block := range retry.Blocks {
		require.NotNil(t, block.GetView())
	}
	assertArtifactTableCounts(t, svc, map[string]int{
		"artifact_families": 2, "artifact_revisions": 2, "artifact_snapshots": 2,
		"artifact_discovery_identities": 2, "artifact_message_refs": 2,
	})
}

func TestArtifactDiscoveryRechecksEligibilityAtWriteAdmission(t *testing.T) {
	t.Parallel()
	ctx := testutil.DeadlineContext(t)
	atAdmission := make(chan struct{})
	continueWrite := make(chan struct{})
	svc, dispatcher, _ := setupTestService(t, func(config *setupConfig) {
		config.beforeArtifactDiscoveryWrite = func() {
			close(atAdmission)
			select {
			case <-continueWrite:
			case <-ctx.Done():
			}
		}
	})
	caller := artifactTestCaller(t, svc)
	seedArtifactAgent(t, svc, "agent")
	message := seedArtifactMessage(t, svc, "agent", "message")
	request := stageArtifactBatchForTest(t, svc, caller, discoverArtifactRequest(message,
		testDiscoveryCSV("md:v1:0:0:10", "Name\nA"), testDiscoveryCSV("md:v1:0:20:30", "Name\nB")).GetBatch())
	payload, err := proto.Marshal(request)
	require.NoError(t, err)
	refusal := newTestWriter()
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		dispatcher.DispatchWith(ctx, caller, &leapmuxv1.InnerRpcRequest{
			Method: leapmuxv1connect.WorkerArtifactServiceDiscoverArtifactsProcedure, Payload: payload,
		}, refusal)
	}()
	select {
	case <-atAdmission:
	case <-ctx.Done():
		t.Fatal("prepared discovery did not reach write admission")
	}
	_, err = svc.DB.ExecContext(ctx, "UPDATE messages SET completion = ? WHERE id = ?",
		leapmuxv1.MessageCompletion_MESSAGE_COMPLETION_INTERRUPTED, message.ID)
	close(continueWrite)
	require.NoError(t, err)
	select {
	case <-finished:
	case <-ctx.Done():
		t.Fatal("discovery did not finish after write admission")
	}
	require.Len(t, refusal.errors, 1)
	assert.EqualValues(t, codes.PermissionDenied, refusal.errors[0].code)
	assert.Empty(t, refusal.responses)
	assertArtifactTableCounts(t, svc, map[string]int{
		"artifact_families": 0, "artifact_revisions": 0, "artifact_snapshots": 0,
		"artifact_discovery_identities": 0, "artifact_message_refs": 0,
	})
}

func TestArtifactDiscoveryArchivesCorrectedRowAndKeepsExactOldRead(t *testing.T) {
	t.Parallel()
	svc, dispatcher, _ := setupTestService(t)
	caller := artifactTestCaller(t, svc)
	seedArtifactAgent(t, svc, "agent")
	row := seedArtifactMessage(t, svc, "agent", "message")
	discover := func(row db.Message, value string) *leapmuxv1.ArtifactRevisionView {
		t.Helper()
		var result leapmuxv1.DiscoverArtifactsResponse
		callArtifactRPC(t, dispatcher, caller, leapmuxv1connect.WorkerArtifactServiceDiscoverArtifactsProcedure,
			discoverArtifactRequest(row, testDiscoveryCSV("md:v1:0:0:20", value)), &result)
		require.Len(t, result.Blocks, 1)
		revision := result.Blocks[0].GetView()
		require.NotNil(t, revision)
		return revision
	}
	oldClone := cloneArtifactTestMessage(t, svc, row, "old-clone")
	old := discover(row, "timing\n1")
	pinned := pinArtifactForTest(t, svc, dispatcher, caller, "old-artifact-tab", testArtifactAddress(old))
	// Replace the bytes with a complete provider row, preserving its identity.
	newContent, compression := msgcodec.Compress([]byte(`{"content":"corrected assistant output"}`))
	_, err := svc.DB.ExecContext(t.Context(), "UPDATE messages SET content = ?, content_compression = ? WHERE id = ?", newContent, compression, row.ID)
	require.NoError(t, err)
	corrected, err := svc.Queries.GetArtifactDiscoveryMessage(t.Context(), row.ID)
	require.NoError(t, err)
	correctedClone := cloneArtifactTestMessage(t, svc, corrected, "corrected-clone")
	base := observeCSV(t, svc, caller, "agent", "base", "timing\n0")
	refused := callArtifactRPC(t, dispatcher, caller, leapmuxv1connect.WorkerArtifactServiceLinkArtifactRevisionProcedure,
		&leapmuxv1.LinkArtifactRevisionRequest{Base: testArtifactAddress(base), Candidate: old.GetRevision().GetRef(), CandidateMessageId: row.ID}, nil)
	require.Len(t, refused.errors, 1)
	assert.EqualValues(t, codes.PermissionDenied, refused.errors[0].code)

	_, err = svc.Queries.SetAgentWorkspaceArchived(t.Context(), db.SetAgentWorkspaceArchivedParams{ID: "agent", WorkspaceArchived: true})
	require.NoError(t, err)
	current := discover(corrected, "timing\n2")
	assert.NotEqual(t, old.GetRevision().GetRef().ArtifactId, current.GetRevision().GetRef().ArtifactId)
	assert.True(t, proto.Equal(current, discover(corrected, "timing\n2")))
	oldCloneAddress := &leapmuxv1.ArtifactAddress{Ref: old.GetRevision().GetRef(), Source: artifactMessageSource(oldClone.ID)}
	correctedCloneAddress := &leapmuxv1.ArtifactAddress{Ref: current.GetRevision().GetRef(), Source: artifactMessageSource(correctedClone.ID)}
	for _, tc := range []struct {
		address *leapmuxv1.ArtifactAddress
		text    string
	}{
		{pinned, "timing\n1"}, {testArtifactAddress(old), "timing\n1"}, {oldCloneAddress, "timing\n1"},
		{testArtifactAddress(current), "timing\n2"}, {correctedCloneAddress, "timing\n2"},
	} {
		got := readArtifactTestSource(t, dispatcher, caller, tc.address)
		assert.Equal(t, tc.text, string(got.GetChunk()))
	}
	wrongOccurrence := &leapmuxv1.ArtifactAddress{Ref: current.GetRevision().GetRef(), Source: artifactMessageSource(oldClone.ID)}
	refused = callArtifactRPC(t, dispatcher, caller, leapmuxv1connect.WorkerArtifactServiceGetArtifactProcedure,
		&leapmuxv1.GetArtifactRequest{Address: wrongOccurrence, Representation: leapmuxv1.ArtifactRepresentation_ARTIFACT_REPRESENTATION_SOURCE}, nil)
	require.Len(t, refused.errors, 1)
	assert.EqualValues(t, codes.NotFound, refused.errors[0].code)
	fresh, err := svc.Queries.GetArtifactDiscoveryMessage(t.Context(), row.ID)
	require.NoError(t, err)
	assert.Equal(t, corrected, fresh)
}

func pinArtifactForTest(t *testing.T, svc *Service, dispatcher testRPCDispatcher, caller channel.Caller, tabID string, address *leapmuxv1.ArtifactAddress) *leapmuxv1.ArtifactAddress {
	t.Helper()
	var created leapmuxv1.RegisterTabPayloadResponse
	callArtifactRPC(t, dispatcher, caller, leapmuxv1connect.WorkerPrivateServiceRegisterTabPayloadProcedure,
		artifactViewerTestRequest(tabID, address), &created)
	assert.Equal(t, tabID, created.GetPublication().GetTab().GetTabId())
	payload, err := svc.TabPayloads.Get(t.Context(), caller.UserID.String(), tabID)
	require.NoError(t, err)
	require.NotNil(t, payload.GetArtifact())
	return payload.GetArtifact()
}

func artifactViewerTestRequest(tabID string, address *leapmuxv1.ArtifactAddress) *leapmuxv1.RegisterTabPayloadRequest {
	return &leapmuxv1.RegisterTabPayloadRequest{
		Creation: &leapmuxv1.TabCreation{TabId: tabID, Placement: &leapmuxv1.TabPlacement{
			WorkspaceId: "workspace", Destination: &leapmuxv1.TabPlacement_TileId{TileId: "tile"},
			Insertion: leapmuxv1.TabInsertion_TAB_INSERTION_LAST,
		}},
		Payload: &leapmuxv1.TabPayload{Kind: &leapmuxv1.TabPayload_Artifact{Artifact: address}},
	}
}

func readArtifactTestSource(t *testing.T, dispatcher testRPCDispatcher, caller channel.Caller, address *leapmuxv1.ArtifactAddress) *leapmuxv1.GetArtifactResponse {
	t.Helper()
	var result leapmuxv1.GetArtifactResponse
	callArtifactRPC(t, dispatcher, caller, leapmuxv1connect.WorkerArtifactServiceGetArtifactProcedure,
		&leapmuxv1.GetArtifactRequest{Address: address, Representation: leapmuxv1.ArtifactRepresentation_ARTIFACT_REPRESENTATION_SOURCE}, &result)
	return &result
}

func TestArtifactDiscoveryStageCancelExpiryDigestAndReplay(t *testing.T) {
	t.Parallel()
	clock := testutil.NewQuartzMock(t)
	svc, dispatcher, _ := setupTestService(t, withClock(clock))
	caller := artifactTestCaller(t, svc)
	seedArtifactAgent(t, svc, "agent")
	row := seedArtifactMessage(t, svc, "agent", "message")
	request := discoverArtifactRequest(row, testDiscoveryCSV("md:v1:0:0:20", "Name\nWork"))
	payload, err := proto.MarshalOptions{Deterministic: true}.Marshal(request.GetBatch())
	require.NoError(t, err)
	digest := sha256.Sum256(payload)
	stageProcedure := leapmuxv1connect.WorkerArtifactServiceStageArtifactDiscoveryProcedure
	start := func(sum []byte) string {
		t.Helper()
		var progress leapmuxv1.ArtifactDiscoveryProgress
		callArtifactRPC(t, dispatcher, caller, stageProcedure, &leapmuxv1.StageArtifactDiscoveryRequest{
			Action: &leapmuxv1.StageArtifactDiscoveryRequest_Start{
				Start: &leapmuxv1.StartArtifactDiscovery{MessageId: row.ID, Sha256: sum, Size: uint64(len(payload))},
			}}, &progress)
		require.NotEmpty(t, progress.GetTransferId())
		return progress.GetTransferId()
	}
	cancel := func(id string) {
		t.Helper()
		var cancelled leapmuxv1.ArtifactDiscoveryProgress
		callArtifactRPC(t, dispatcher, caller, stageProcedure, &leapmuxv1.StageArtifactDiscoveryRequest{
			Action: &leapmuxv1.StageArtifactDiscoveryRequest_CancelTransferId{CancelTransferId: id},
		}, &cancelled)
		assert.Equal(t, id, cancelled.GetTransferId())
	}
	appendRequest := func(id string) *leapmuxv1.StageArtifactDiscoveryRequest {
		return &leapmuxv1.StageArtifactDiscoveryRequest{Action: &leapmuxv1.StageArtifactDiscoveryRequest_Append{
			Append: &leapmuxv1.AppendArtifactDiscovery{TransferId: id, Data: payload},
		}}
	}
	commit := func(id string, result *leapmuxv1.DiscoverArtifactsResponse) *testResponseWriter {
		t.Helper()
		var response proto.Message
		if result != nil {
			response = result
		}
		return callArtifactRPC(t, dispatcher, caller, leapmuxv1connect.WorkerArtifactServiceDiscoverArtifactsProcedure,
			&leapmuxv1.DiscoverArtifactsRequest{Input: &leapmuxv1.DiscoverArtifactsRequest_StagedTransferId{StagedTransferId: id}}, response)
	}
	assertRefused := func(result *testResponseWriter, code codes.Code) {
		t.Helper()
		require.Len(t, result.errors, 1)
		assert.EqualValues(t, code, result.errors[0].code)
	}

	var stages []string
	for range maxArtifactDiscoveryTransfers {
		stages = append(stages, start(digest[:]))
	}
	assertRefused(callArtifactRPC(t, dispatcher, caller, stageProcedure, &leapmuxv1.StageArtifactDiscoveryRequest{
		Action: &leapmuxv1.StageArtifactDiscoveryRequest_Start{
			Start: &leapmuxv1.StartArtifactDiscovery{MessageId: row.ID, Sha256: digest[:], Size: uint64(len(payload))},
		}}, nil), codes.ResourceExhausted)
	cancel(stages[0])
	assertRefused(callArtifactRPC(t, dispatcher, caller, stageProcedure, appendRequest(stages[0]), nil), codes.PermissionDenied)
	assertRefused(commit(stages[1], nil), codes.InvalidArgument)
	clock.Advance(artifactDiscoveryIdleTimeout).MustWait(t.Context())
	assertRefused(commit(stages[1], nil), codes.PermissionDenied)

	forged := start(bytes.Repeat([]byte{9}, sha256.Size))
	var received leapmuxv1.ArtifactDiscoveryProgress
	callArtifactRPC(t, dispatcher, caller, stageProcedure, appendRequest(forged), &received)
	assert.EqualValues(t, len(payload), received.GetReceived())
	assertRefused(commit(forged, nil), codes.InvalidArgument)
	assertRefused(commit(forged, nil), codes.PermissionDenied)
	assertArtifactTableCounts(t, svc, map[string]int{"artifact_revisions": 0, "artifact_message_refs": 0})

	var before *leapmuxv1.DiscoverArtifactsResponse
	for range 2 {
		id := start(digest[:])
		received.Reset()
		callArtifactRPC(t, dispatcher, caller, stageProcedure, appendRequest(id), &received)
		var result leapmuxv1.DiscoverArtifactsResponse
		commit(id, &result)
		require.Len(t, result.GetBlocks(), 1)
		require.NotNil(t, result.GetBlocks()[0].GetView())
		if before == nil {
			before = &result
		} else {
			assert.True(t, proto.Equal(before, &result))
		}
		assertRefused(commit(id, nil), codes.PermissionDenied)
	}
	assertArtifactTableCounts(t, svc, map[string]int{"artifact_revisions": 1, "artifact_message_refs": 1})
}

func cloneArtifactTestMessage(t *testing.T, svc *Service, source db.Message, target string) db.Message {
	t.Helper()
	seedArtifactAgent(t, svc, target)
	tx, err := svc.DB.BeginTx(t.Context(), nil)
	require.NoError(t, err)
	defer func() { _ = tx.Rollback() }()
	require.NoError(t, cloneAgentTranscript(t.Context(), svc.Queries.WithTx(tx), source.AgentID, target))
	require.NoError(t, tx.Commit())
	cloned, err := svc.Queries.GetMessageByAgentIDAndSeq(t.Context(),
		db.GetMessageByAgentIDAndSeqParams{AgentID: target, Seq: source.Seq})
	require.NoError(t, err)
	return cloned
}

func TestArtifactDiscoveryCountsMarkdownPreviewTowardBatchLimit(t *testing.T) {
	t.Parallel()
	const halfBytes = contracts.MaxArtifactSourceBytes / 4
	const itemBytes = 2 * halfBytes
	const itemsAtLimit = contracts.MaxArtifactSourceBytes / itemBytes
	markdown := strings.Repeat("x", halfBytes)
	source := []byte(markdown)
	batch := &leapmuxv1.ArtifactDiscoveryBatch{MessageId: "message", MessageSha256: make([]byte, sha256.Size)}
	for index := range itemsAtLimit + 1 {
		batch.Blocks = append(batch.Blocks, &leapmuxv1.DiscoveredArtifact{
			BlockLocator: fmt.Sprintf("md:v1:0:%d:%d", index*100, index*100+99),
			Kind:         leapmuxv1.ArtifactKind_ARTIFACT_KIND_MERMAID, Title: "Diagram",
			Source: source, MarkdownPreview: markdown,
		})
	}
	_, err := prepareArtifactDiscovery(batch)
	require.ErrorContains(t, err, "exceeds the total size limit")
	batch.Blocks = batch.Blocks[:itemsAtLimit]
	prepared, err := prepareArtifactDiscovery(batch)
	require.NoError(t, err)
	require.Len(t, prepared, itemsAtLimit)
	for _, candidate := range prepared {
		assert.Empty(t, candidate.diagnostic)
		require.NotNil(t, candidate.document.MarkdownPreview)
		preview, err := artifact.DecodeSnapshot(*candidate.document.MarkdownPreview)
		require.NoError(t, err)
		assert.Equal(t, markdown, string(preview))
	}
}

func TestListMessageArtifactsReturnsSavedBlocksOnly(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	seedArtifactAgent(t, svc, "agent-1")
	row := seedArtifactMessage(t, svc, "agent-1", "m-list-1")
	caller := artifactTestCaller(t, svc)

	// Empty request succeeds with no entries.
	emptyRes, err := svc.listMessageArtifacts(t.Context(), caller, &leapmuxv1.ListMessageArtifactsRequest{}, nil)
	require.NoError(t, err)
	assert.Empty(t, emptyRes.GetEntries())

	// Unsaved message returns no entries and writes nothing.
	beforeRes, err := svc.listMessageArtifacts(t.Context(), caller, &leapmuxv1.ListMessageArtifactsRequest{
		MessageIds: []string{row.ID, row.ID, ""},
	}, nil)
	require.NoError(t, err)
	assert.Empty(t, beforeRes.GetEntries())
	assertArtifactTableCounts(t, svc, map[string]int{"artifact_revisions": 0, "artifact_message_refs": 0})

	// Save a single block on demand via discoverArtifacts.
	fingerprint := storedArtifactFingerprint(row)
	saved, err := svc.discoverArtifacts(t.Context(), caller, &leapmuxv1.DiscoverArtifactsRequest{
		Input: &leapmuxv1.DiscoverArtifactsRequest_Batch{
			Batch: &leapmuxv1.ArtifactDiscoveryBatch{
				MessageId:     row.ID,
				MessageSha256: fingerprint,
				Blocks: []*leapmuxv1.DiscoveredArtifact{{
					BlockLocator: "md:v1:0:0:19",
					Kind:         leapmuxv1.ArtifactKind_ARTIFACT_KIND_TABLE,
					Title:        "Table",
					Source:       []byte("| a |\n| --- |\n| 1 |"),
				}},
			},
		},
	}, nil)
	require.NoError(t, err)
	require.Len(t, saved.GetBlocks(), 1)
	savedView := saved.GetBlocks()[0].GetView()
	require.NotNil(t, savedView)

	// Read-only lookup now returns the saved block with its raw locator.
	afterRes, err := svc.listMessageArtifacts(t.Context(), caller, &leapmuxv1.ListMessageArtifactsRequest{
		MessageIds: []string{row.ID},
	}, nil)
	require.NoError(t, err)
	require.Len(t, afterRes.GetEntries(), 1)
	assert.Equal(t, row.ID, afterRes.GetEntries()[0].GetMessageId())
	assert.Equal(t, "md:v1:0:0:19", afterRes.GetEntries()[0].GetBlockLocator())
	assert.Equal(t, savedView.GetRevision().GetRef().GetRevisionId(), afterRes.GetEntries()[0].GetView().GetRevision().GetRef().GetRevisionId())

	// Oversized batch is rejected.
	tooMany := make([]string, maxListMessageArtifactsBatch+1)
	for i := range tooMany {
		tooMany[i] = fmt.Sprintf("msg-%d", i)
	}
	_, err = svc.listMessageArtifacts(t.Context(), caller, &leapmuxv1.ListMessageArtifactsRequest{MessageIds: tooMany}, nil)
	require.Error(t, err)

	// Local control IPC caller is denied.
	scoped := caller
	scoped.Origin = channel.CallerOriginLocalIPC
	_, err = svc.listMessageArtifacts(t.Context(), scoped, &leapmuxv1.ListMessageArtifactsRequest{MessageIds: []string{row.ID}}, nil)
	require.ErrorIs(t, err, errArtifactAccess)
}
