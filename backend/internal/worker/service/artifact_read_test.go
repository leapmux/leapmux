package service

import (
	"bytes"
	"crypto/sha256"
	"math/rand/v2"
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
	sum := sha256.Sum256(source)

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
	require.Equal(t, sum[:], revision.GetSha256())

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
		require.Equal(t, sum[:], response.GetRepresentationSha256())
		require.True(t, proto.Equal(revision, response.GetRevision()))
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
