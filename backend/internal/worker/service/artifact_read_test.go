package service

import (
	"bytes"
	"fmt"
	"math/rand/v2"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
)

func TestArtifactReadPagesFullBinaryWithinNegotiatedBudget(t *testing.T) {
	t.Parallel()
	svc, dispatcher, publisher, _ := artifactPublicationFixture(t)
	reader := artifactTestCaller(t, svc)

	source := make([]byte, contracts.MaxArtifactSourceBytes)
	prng := rand.NewChaCha8([32]byte{0x42})
	n, err := prng.Read(source)
	require.NoError(t, err)
	require.Equal(t, len(source), n)

	var receipt leapmuxv1.ArtifactPublication
	callArtifactRPC(t, dispatcher, publisher, leapmuxv1connect.WorkerArtifactServicePublishArtifactProcedure,
		&leapmuxv1.PublishArtifactRequest{
			RequestId: "largest-binary",
			Kind:      leapmuxv1.ArtifactKind_ARTIFACT_KIND_BINARY,
			Title:     "Largest binary",
			FileName:  "bytes.bin",
			Source:    source,
		}, &receipt)
	revision := receipt.GetRevision()
	require.NotNil(t, revision)
	require.Equal(t, uint64(len(source)), revision.GetSourceSize())

	const budget = 64 * 1024
	sendRead := func(offset uint64) *testResponseWriter {
		t.Helper()
		request := &leapmuxv1.GetArtifactRequest{
			Address:        revision.GetAddress(),
			Representation: leapmuxv1.ArtifactRepresentation_ARTIFACT_REPRESENTATION_SOURCE,
			Offset:         offset,
			Limit:          contracts.MaxArtifactSourceBytes,
		}
		payload, err := proto.Marshal(request)
		require.NoError(t, err)
		result := newTestWriter()
		dispatcher.DispatchWith(t.Context(), reader, &leapmuxv1.InnerRpcRequest{
			Method: leapmuxv1connect.WorkerArtifactServiceGetArtifactProcedure, Payload: payload,
		}, &budgetWriter{ResponseWriter: result, budget: budget})
		return result
	}
	readPage := func(offset uint64) *leapmuxv1.GetArtifactResponse {
		t.Helper()
		result := sendRead(offset)
		require.Empty(t, result.rejections())
		require.Len(t, result.responses, 1)
		payload := result.responses[0].GetPayload()
		require.LessOrEqual(t, len(payload), budget)
		var response leapmuxv1.GetArtifactResponse
		require.NoError(t, proto.Unmarshal(payload, &response))
		require.Equal(t, uint64(len(source)), response.GetTotalSize())
		require.Equal(t, leapmuxv1.ArtifactRepresentation_ARTIFACT_REPRESENTATION_SOURCE, response.GetRepresentation())
		assertArtifactReadMetadata(t, revision, &response)
		return &response
	}

	reassembled := make([]byte, 0, len(source))
	pages := 0
	for len(reassembled) < len(source) {
		page := readPage(uint64(len(reassembled)))
		require.NotEmpty(t, page.GetChunk())
		require.LessOrEqual(t, len(reassembled)+len(page.GetChunk()), len(source))
		reassembled = append(reassembled, page.GetChunk()...)
		pages++
	}
	assert.Greater(t, pages, 1)
	assert.True(t, bytes.Equal(source, reassembled), "each page must preserve the published bytes")
	assert.Empty(t, readPage(uint64(len(source))).GetChunk())

	refused := sendRead(uint64(len(source) + 1))
	require.Len(t, refused.errors, 1)
	assert.EqualValues(t, codes.InvalidArgument, refused.errors[0].code)
	assert.Empty(t, refused.responses)
}

func TestArtifactReadSavesNormalizedMarkdownAlongsideExactSource(t *testing.T) {
	t.Parallel()
	svc, dispatcher, publisher, _ := artifactPublicationFixture(t)
	owner := artifactTestCaller(t, svc)
	row := seedArtifactMessage(t, svc, publisher.SourceTabID, "nested-block")
	firstSlide := "Slide one " + strings.Repeat("shows the saved queue measurement. ", 48)
	original := []byte("   ```carousel\n   " + firstSlide + "\n   ---\n   Slide two\n   ```")
	preview := "```carousel\n" + firstSlide + "\n---\nSlide two\n```"
	block := &leapmuxv1.DiscoveredArtifact{
		BlockLocator: fmt.Sprintf("md:v1:0:7:%d", 7+len(original)), Kind: leapmuxv1.ArtifactKind_ARTIFACT_KIND_CAROUSEL,
		Title: "Slides", Source: original, MarkdownPreview: preview,
	}
	invalid := testDiscoveryCSV(fmt.Sprintf("md:v1:0:%d:%d", 8+len(original), 28+len(original)), "Name\nData")
	invalid.MarkdownPreview = "Wrong format"
	var discovery leapmuxv1.DiscoverArtifactsResponse
	callArtifactRPC(t, dispatcher, owner, leapmuxv1connect.WorkerArtifactServiceDiscoverArtifactsProcedure,
		discoverArtifactRequest(row, block, invalid), &discovery)
	require.Len(t, discovery.Blocks, 2)
	revision := discovery.Blocks[0].GetRevision()
	require.NotNil(t, revision)
	var storedPreviewSize int
	require.NoError(t, svc.DB.QueryRowContext(t.Context(), `SELECT length(CAST(markdown_preview AS BLOB))
		FROM artifact_snapshots JOIN artifact_revisions ON artifact_snapshots.id = artifact_revisions.snapshot_id
		WHERE artifact_revisions.id = ?`, revision.GetAddress().GetRef().GetRevisionId()).Scan(&storedPreviewSize))
	assert.Less(t, storedPreviewSize, len(preview))
	require.NotEmpty(t, discovery.Blocks[1].GetDiagnostic())
	assert.Contains(t, discovery.Blocks[1].GetDiagnostic(), "no Markdown preview representation")
	stored := readArtifactTestSource(t, dispatcher, owner, revision.GetAddress())
	assert.Equal(t, original, stored.GetChunk())
	assert.Equal(t, leapmuxv1.ArtifactRepresentation_ARTIFACT_REPRESENTATION_SOURCE, stored.GetRepresentation())

	pinned := pinArtifactForTest(t, svc, dispatcher, owner, "markdown-preview-tab", revision.GetAddress())
	_, err := svc.DB.ExecContext(t.Context(), "DELETE FROM messages WHERE id = ?", row.ID)
	require.NoError(t, err)
	readPreview := func(address *leapmuxv1.ArtifactAddress) *leapmuxv1.GetArtifactResponse {
		t.Helper()
		var response leapmuxv1.GetArtifactResponse
		callArtifactRPC(t, dispatcher, owner, leapmuxv1connect.WorkerArtifactServiceGetArtifactProcedure,
			&leapmuxv1.GetArtifactRequest{Address: address,
				Representation: leapmuxv1.ArtifactRepresentation_ARTIFACT_REPRESENTATION_PREVIEW}, &response)
		return &response
	}
	view := readPreview(pinned)
	assert.Equal(t, preview, string(view.GetChunk()))
	assert.Equal(t, uint64(len(preview)), view.GetTotalSize())
	assert.Equal(t, leapmuxv1.ArtifactRepresentation_ARTIFACT_REPRESENTATION_PREVIEW, view.GetRepresentation())
	assert.Equal(t, uint64(len(original)), view.GetRevision().GetSourceSize())
	assert.Equal(t, original, readArtifactTestSource(t, dispatcher, owner, pinned).GetChunk())

	var published leapmuxv1.ArtifactPublication
	callArtifactRPC(t, dispatcher, publisher, leapmuxv1connect.WorkerArtifactServicePublishArtifactProcedure,
		&leapmuxv1.PublishArtifactRequest{
			RequestId: "standalone-source", Kind: leapmuxv1.ArtifactKind_ARTIFACT_KIND_CAROUSEL,
			Title: "Standalone slides", Source: []byte(preview),
		}, &published)
	fallback := readPreview(published.GetRevision().GetAddress())
	assert.Equal(t, preview, string(fallback.GetChunk()))
	assert.Equal(t, leapmuxv1.ArtifactRepresentation_ARTIFACT_REPRESENTATION_SOURCE, fallback.GetRepresentation())
}

func TestArtifactReadPagesNormalizedDelimitedTable(t *testing.T) {
	t.Parallel()
	svc, dispatcher, publisher, _ := artifactPublicationFixture(t)
	owner := artifactTestCaller(t, svc)
	raw := []byte("\xef\xbb\xbfName,Value\r\n" + strings.Repeat("build,0002\r\n", 80))
	var publication leapmuxv1.ArtifactPublication
	callArtifactRPC(t, dispatcher, publisher, leapmuxv1connect.WorkerArtifactServicePublishArtifactProcedure,
		&leapmuxv1.PublishArtifactRequest{RequestId: "delimited", Kind: leapmuxv1.ArtifactKind_ARTIFACT_KIND_CSV,
			Title: "Measurements", Source: raw}, &publication)
	address := publication.GetRevision().GetAddress()
	const budget = 1024
	var body []byte
	var total uint64
	var pageCount int
	for {
		request := &leapmuxv1.GetArtifactRequest{Address: address, Offset: uint64(len(body)),
			Representation: leapmuxv1.ArtifactRepresentation_ARTIFACT_REPRESENTATION_DELIMITED_TABLE}
		data, err := proto.Marshal(request)
		require.NoError(t, err)
		writer := newTestWriter()
		dispatcher.DispatchWith(t.Context(), owner, &leapmuxv1.InnerRpcRequest{
			Method: leapmuxv1connect.WorkerArtifactServiceGetArtifactProcedure, Payload: data,
		}, &budgetWriter{ResponseWriter: writer, budget: budget})
		require.Empty(t, writer.rejections())
		require.Len(t, writer.responses, 1)
		encoded := writer.responses[0].GetPayload()
		require.LessOrEqual(t, len(encoded), budget)
		var page leapmuxv1.GetArtifactResponse
		require.NoError(t, proto.Unmarshal(encoded, &page))
		assertArtifactReadMetadata(t, publication.GetRevision(), &page)
		if pageCount == 0 {
			total = page.GetTotalSize()
		}
		assert.Equal(t, total, page.GetTotalSize())
		assert.Equal(t, leapmuxv1.ArtifactRepresentation_ARTIFACT_REPRESENTATION_DELIMITED_TABLE, page.GetRepresentation())
		if uint64(len(body)) == total {
			assert.Empty(t, page.GetChunk())
			break
		}
		require.NotEmpty(t, page.GetChunk())
		body = append(body, page.GetChunk()...)
		require.LessOrEqual(t, uint64(len(body)), total)
		pageCount++
	}
	assert.Greater(t, pageCount, 1)
	var table leapmuxv1.ArtifactReportTable
	require.NoError(t, proto.Unmarshal(body, &table))
	require.Len(t, table.GetRows(), 80)
	assert.Equal(t, "row-80", table.GetRows()[79].GetId())
	assert.Equal(t, "0002", table.GetRows()[79].GetCells()[1].GetText())
	assert.Equal(t, raw, readArtifactTestSource(t, dispatcher, owner, address).GetChunk())
	var preview leapmuxv1.GetArtifactResponse
	callArtifactRPC(t, dispatcher, owner, leapmuxv1connect.WorkerArtifactServiceGetArtifactProcedure,
		&leapmuxv1.GetArtifactRequest{Address: address, Representation: leapmuxv1.ArtifactRepresentation_ARTIFACT_REPRESENTATION_PREVIEW}, &preview)
	assert.Equal(t, body, preview.GetChunk())
	assert.Equal(t, leapmuxv1.ArtifactRepresentation_ARTIFACT_REPRESENTATION_DELIMITED_TABLE, preview.GetRepresentation())
}

func TestArtifactReadKeepsPinnedRangeMetadataWhenTranscriptDisappears(t *testing.T) {
	t.Parallel()
	svc, dispatcher, _, _ := artifactPublicationFixture(t)
	owner := artifactTestCaller(t, svc)
	seedArtifactAgent(t, svc, "observer")
	raw := "Time\n05"
	saved := observeCSV(t, svc, owner, "observer", "originating-message", raw)
	pinned := pinArtifactForTest(t, svc, dispatcher, owner, "pinned-measurement", saved.GetAddress())

	readPage := func(address *leapmuxv1.ArtifactAddress, offset uint64, reply proto.Message) *testResponseWriter {
		t.Helper()
		return callArtifactRPC(t, dispatcher, owner, leapmuxv1connect.WorkerArtifactServiceGetArtifactProcedure,
			&leapmuxv1.GetArtifactRequest{
				Address: address, Representation: leapmuxv1.ArtifactRepresentation_ARTIFACT_REPRESENTATION_SOURCE,
				Offset: offset, Limit: 4,
			}, reply)
	}
	first := new(leapmuxv1.GetArtifactResponse)
	readPage(pinned, 0, first)
	assert.True(t, proto.Equal(pinned, first.GetRevision().GetAddress()))
	require.Equal(t, "observer", first.GetOrigin().GetAgentId())
	require.Equal(t, "originating-message", first.GetOrigin().GetMessageId())
	assert.Equal(t, saved.GetOriginMessageSeq(), first.GetOrigin().GetMessageSeq())
	require.Len(t, first.GetChunk(), 4)
	originalRange := new(leapmuxv1.GetArtifactResponse)
	readPage(saved.GetAddress(), 0, originalRange)
	require.Equal(t, first.GetChunk(), originalRange.GetChunk())

	_, err := svc.DB.ExecContext(t.Context(), "DELETE FROM messages WHERE id = ?", saved.GetOriginMessageId())
	require.NoError(t, err)
	refused := readPage(saved.GetAddress(), 4, nil)
	require.Len(t, refused.errors, 1)
	assert.EqualValues(t, codes.PermissionDenied, refused.errors[0].code)

	second := new(leapmuxv1.GetArtifactResponse)
	readPage(pinned, 4, second)
	assert.Nil(t, second.GetOrigin())
	assert.Empty(t, first.GetRevision().GetOriginMessageId())
	assert.True(t, proto.Equal(first.GetRevision(), second.GetRevision()), "the immutable range metadata must stay stable")
	assert.Equal(t, first.GetTotalSize(), second.GetTotalSize())
	assert.Equal(t, leapmuxv1.ArtifactRepresentation_ARTIFACT_REPRESENTATION_SOURCE, second.GetRepresentation())
	assert.Equal(t, raw, string(append(bytes.Clone(first.GetChunk()), second.GetChunk()...)))
}

func assertArtifactReadMetadata(t *testing.T, publication *leapmuxv1.ArtifactRevision, response *leapmuxv1.GetArtifactResponse) {
	t.Helper()
	expected := proto.CloneOf(publication)
	expected.OriginAgentId, expected.OriginMessageId, expected.OriginMessageSeq = "", "", 0
	assert.True(t, proto.Equal(expected, response.GetRevision()))
	assert.Equal(t, publication.GetOriginAgentId(), response.GetOrigin().GetAgentId())
	assert.Equal(t, publication.GetOriginMessageId(), response.GetOrigin().GetMessageId())
	assert.Equal(t, publication.GetOriginMessageSeq(), response.GetOrigin().GetMessageSeq())
}
