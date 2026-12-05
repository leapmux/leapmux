package cmd

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
)

func TestArtifactCLIPublishPreservesFilesAndStdin(t *testing.T) {
	worker := &rpcDispatcher{answer: &leapmuxv1.ArtifactPublication{
		MessageSeq: 13,
		Revision: &leapmuxv1.ArtifactRevision{
			Address: &leapmuxv1.ArtifactAddress{Ref: &leapmuxv1.ArtifactRef{ArtifactId: "a1", RevisionId: "r1"}},
			Ordinal: 1, OriginMessageId: "m1", Kind: leapmuxv1.ArtifactKind_ARTIFACT_KIND_CSV,
			MediaType: "text/csv", SourceSize: 11,
		},
	}}
	startRPCIPC(t, &rpcHub{}, worker)
	file := filepath.Join(t.TempDir(), "sample.csv")
	source := []byte("label,value\r\na,02\r\n")
	require.NoError(t, os.WriteFile(file, source, 0o600))
	result := runControlIn(t, "", "artifact", "publish", "--kind", "csv", "--input", file, "--request-id", "csv-1", "--format", "json")
	receipt := result.Data(t)
	assert.Equal(t, "csv", receipt["kind"])
	assert.Equal(t, "13", receipt["seq"])
	binary := []byte{0, 255, 0, 10}
	result = runControlIn(t, string(binary), "artifact", "publish", "--kind", "binary", "--input", "-", "--title", "Image data", "--request-id", "raw-1")
	require.Zero(t, result.Code, result.Stderr)
	calls := worker.recorded()
	require.Len(t, calls, 2)
	for index, body := range [][]byte{source, binary} {
		call := calls[index]
		assert.Equal(t, leapmuxv1connect.WorkerArtifactServicePublishArtifactProcedure, call.procedure)
		var request leapmuxv1.PublishArtifactRequest
		require.NoError(t, proto.Unmarshal(call.payload, &request))
		assert.Equal(t, body, request.Source)
		if index == 0 {
			assert.Equal(t, "sample.csv", request.FileName)
			assert.Equal(t, "csv-1", request.RequestId)
		}
	}
}

func TestArtifactCLIInputRefusesOversize(t *testing.T) {
	t.Parallel()
	data := bytes.Repeat([]byte{255}, contracts.MaxArtifactSourceBytes+1)
	_, err := readArtifactInput(bytes.NewReader(data), "-")
	require.ErrorContains(t, err, "artifact input must contain")
}

func TestArtifactCLIGetVerifiesEveryChunkBeforeWriting(t *testing.T) {
	t.Parallel()
	body := []byte{0, 13, 255, 4, 5}
	sum := sha256.Sum256(body)
	address := &leapmuxv1.ArtifactAddress{
		Ref:    &leapmuxv1.ArtifactRef{ArtifactId: "a", RevisionId: "r"},
		Source: &leapmuxv1.ArtifactSource{Reference: &leapmuxv1.ArtifactSource_MessageId{MessageId: "m"}},
	}
	for _, corrupt := range []bool{false, true} {
		var offsets []uint64
		data, err := readArtifactTransfer(address, func(req *leapmuxv1.GetArtifactRequest) (*leapmuxv1.GetArtifactResponse, error) {
			offsets = append(offsets, req.Offset)
			source := bytes.Clone(body[req.Offset:min(req.Offset+2, uint64(len(body)))])
			if corrupt && req.Offset == 2 {
				source[0]++
			}
			return &leapmuxv1.GetArtifactResponse{
				Revision:  &leapmuxv1.ArtifactRevision{Address: address, SourceSize: uint64(len(body)), Sha256: sum[:]},
				TotalSize: uint64(len(body)), RepresentationSha256: sum[:], Chunk: source,
			}, nil
		})
		assert.Equal(t, []uint64{0, 2, 4}, offsets)
		if corrupt {
			require.ErrorContains(t, err, "checksum")
			assert.Nil(t, data)
		} else {
			require.NoError(t, err)
			assert.Equal(t, body, data)
		}
	}
}

func TestArtifactCLIReportSchemaPrintsCanonicalFieldNames(t *testing.T) {
	result := runControlText(t, "artifact", "report-schema")
	require.Zero(t, result.Code, result.Stderr)
	var schema struct {
		Defs map[string]struct{ Properties map[string]json.RawMessage } `json:"$defs"`
	}
	require.NoError(t, json.Unmarshal([]byte(result.Stdout), &schema))
	assert.Contains(t, schema.Defs["leapmux.v1.ArtifactTimelineStep"].Properties, "durationMs")
}

func TestArtifactCLIGetReplacesAFileOnlyAfterVerification(t *testing.T) {
	good := []byte{0, 255, 13, 10}
	sum := sha256.Sum256(good)
	address := &leapmuxv1.ArtifactAddress{
		Ref:    &leapmuxv1.ArtifactRef{ArtifactId: "a1", RevisionId: "r1"},
		Source: &leapmuxv1.ArtifactSource{Reference: &leapmuxv1.ArtifactSource_MessageId{MessageId: "m1"}},
	}
	answer := &leapmuxv1.GetArtifactResponse{
		Revision:  &leapmuxv1.ArtifactRevision{Address: address, SourceSize: uint64(len(good)), Sha256: sum[:]},
		TotalSize: uint64(len(good)), RepresentationSha256: sum[:], Chunk: []byte{0, 0, 13, 10},
	}
	worker := &rpcDispatcher{answer: answer}
	startRPCIPC(t, &rpcHub{}, worker)
	output := filepath.Join(t.TempDir(), "result.bin")
	old := []byte("keep this on error")
	require.NoError(t, os.WriteFile(output, old, 0o600))
	args := []string{"artifact", "get", "a1", "--revision", "r1", "--source-message", "m1", "--output", output}
	failure := runControlText(t, args...)
	require.NotZero(t, failure.Code)
	assert.Contains(t, failure.Stderr, "checksum did not match")
	data, err := os.ReadFile(output)
	require.NoError(t, err)
	assert.Equal(t, old, data)
	answer.Chunk = good
	success := runControlText(t, args...)
	require.Zero(t, success.Code, success.Stderr)
	assert.Empty(t, success.Stdout)
	data, err = os.ReadFile(output)
	require.NoError(t, err)
	assert.Equal(t, good, data)
}
