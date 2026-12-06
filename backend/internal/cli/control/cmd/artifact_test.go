package cmd

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/worker/artifact"
	"github.com/leapmux/leapmux/internal/worker/channel"
	"github.com/leapmux/leapmux/internal/worker/controlenv"
)

func TestArtifactCLIPublishPreservesFilesAndStdin(t *testing.T) {
	worker := &rpcDispatcher{answer: &leapmuxv1.ArtifactRevisionView{
		Origin: &leapmuxv1.ArtifactOrigin{MessageId: "m1", MessageSeq: 13},
		Revision: &leapmuxv1.ArtifactRevision{
			Ref:     &leapmuxv1.ArtifactRef{ArtifactId: "a1", RevisionId: "r1"},
			Ordinal: 1, Kind: leapmuxv1.ArtifactKind_ARTIFACT_KIND_CSV,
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
	planFile := filepath.Join(t.TempDir(), "plan.md")
	planSource := []byte("# Rollout Plan\n\n1. Build\n2. Verify\n")
	require.NoError(t, os.WriteFile(planFile, planSource, 0o600))
	result = runControlIn(t, "", "artifact", "publish", "--kind", "markdown", "--input", planFile, "--request-id", "plan-1", "--format", "json")
	require.Zero(t, result.Code, result.Stderr)
	calls := worker.recorded()
	require.Len(t, calls, 3)
	for index, input := range []struct {
		kind leapmuxv1.ArtifactKind
		body []byte
	}{
		{kind: leapmuxv1.ArtifactKind_ARTIFACT_KIND_CSV, body: source},
		{kind: leapmuxv1.ArtifactKind_ARTIFACT_KIND_BINARY, body: binary},
		{kind: leapmuxv1.ArtifactKind_ARTIFACT_KIND_MARKDOWN, body: planSource},
	} {
		call := calls[index]
		assert.Equal(t, leapmuxv1connect.WorkerArtifactServicePublishArtifactProcedure, call.procedure)
		var request leapmuxv1.PublishArtifactRequest
		require.NoError(t, proto.Unmarshal(call.payload, &request))
		assert.Equal(t, input.body, request.Source)
		assert.Equal(t, input.kind, request.Kind)
		if index == 0 {
			assert.Equal(t, "sample.csv", request.FileName)
			assert.Equal(t, "csv-1", request.RequestId)
		}
	}
}

func TestArtifactCLIPublishRefusesOversizedStdinBeforeRPC(t *testing.T) {
	worker := &rpcDispatcher{}
	startRPCIPC(t, &rpcHub{}, worker)
	result := runControlIn(t, string(bytes.Repeat([]byte{255}, contracts.MaxArtifactSourceBytes+1)),
		"artifact", "publish", "--kind", "binary", "--input", "-", "--request-id", "oversized")
	require.NotZero(t, result.Code)
	assert.Contains(t, result.Stderr, "artifact input must contain")
	assert.Empty(t, worker.recorded())
}

func TestArtifactCLIPublicationRequiresCurrentTabSocket(t *testing.T) {
	worker := &rpcDispatcher{}
	startRPCIPC(t, &rpcHub{}, worker)
	args := []string{"artifact", "publish", "--kind", "csv", "--input", "-", "--request-id", "attempt"}
	for _, flag := range []string{"--hub=https://example.invalid", "--ssh=other", "--via-worker=sibling"} {
		t.Run(flag, func(t *testing.T) {
			result := runControlIn(t, "column\r\n", append(append([]string{}, args...), flag)...)
			require.NotZero(t, result.Code)
		})
	}
	t.Setenv(controlenv.TokenVariable, "")
	result := runControlIn(t, "column\r\n", args...)
	require.NotZero(t, result.Code)
	assert.Contains(t, result.Stderr, "the current LeapMux agent tab's local control socket and token")
	assert.Empty(t, worker.recorded())
}

func TestArtifactCLIGetUsesTheExactSourceTab(t *testing.T) {
	body := []byte("cell")
	var mu sync.Mutex
	var callers []channel.Caller
	var calls []*leapmuxv1.GetArtifactRequest
	startRPCIPC(t, &rpcHub{}, funcDispatcher(func(_ context.Context, caller channel.Caller, incoming *leapmuxv1.InnerRpcRequest, writer channel.ResponseWriter) {
		request := new(leapmuxv1.GetArtifactRequest)
		if err := proto.Unmarshal(incoming.GetPayload(), request); err != nil {
			_ = writer.SendError(int32(codes.InvalidArgument), err.Error())
			return
		}
		mu.Lock()
		calls, callers = append(calls, request), append(callers, caller)
		mu.Unlock()
		writeProtoResponse(writer, &leapmuxv1.GetArtifactResponse{
			View:      artifactReadView(request.Address, len(body)),
			TotalSize: uint64(len(body)), Representation: leapmuxv1.ArtifactRepresentation_ARTIFACT_REPRESENTATION_SOURCE, Chunk: body,
		})
	}))
	prefix := []string{"artifact", "get", "a1", "--revision", "r1"}
	for _, flags := range [][]string{nil, {"--source-tab", ""}, {"--source-message", "message", "--source-tab", "tab"}} {
		result := runControlText(t, append(prefix, flags...)...)
		require.NotZero(t, result.Code)
		assert.Contains(t, result.Stderr, "specify exactly one")
	}
	result := runControlText(t, append(prefix, "--source-tab", "tab")...)
	require.Zero(t, result.Code, result.Stderr)
	assert.Equal(t, string(body), result.Stdout)
	mu.Lock()
	defer mu.Unlock()
	require.Len(t, calls, 1)
	assert.Equal(t, "a1", calls[0].Address.GetRef().GetArtifactId())
	assert.Equal(t, "r1", calls[0].Address.GetRef().GetRevisionId())
	assert.Equal(t, "tab", calls[0].Address.GetSource().GetTabId())
	assert.Empty(t, calls[0].Address.GetSource().GetMessageId())
	require.Len(t, callers, 1)
	assert.True(t, callers[0].LocalControl)
	assert.Equal(t, "agent-1", callers[0].SourceTabID)
}

func TestArtifactCLIGetRejectsAPreviewPageDuringSourceTransfer(t *testing.T) {
	t.Parallel()
	body := []byte{0, 13, 255, 4, 5}
	address := &leapmuxv1.ArtifactAddress{
		Ref:    &leapmuxv1.ArtifactRef{ArtifactId: "a", RevisionId: "r"},
		Source: &leapmuxv1.ArtifactSource{Reference: &leapmuxv1.ArtifactSource_MessageId{MessageId: "m"}},
	}
	for _, previewPage := range []bool{false, true} {
		var offsets []uint64
		data, err := readArtifactTransfer(address, func(req *leapmuxv1.GetArtifactRequest) (*leapmuxv1.GetArtifactResponse, error) {
			offsets = append(offsets, req.Offset)
			source := body[req.Offset:min(req.Offset+2, uint64(len(body)))]
			representation := leapmuxv1.ArtifactRepresentation_ARTIFACT_REPRESENTATION_SOURCE
			if previewPage && req.Offset == 2 {
				representation = leapmuxv1.ArtifactRepresentation_ARTIFACT_REPRESENTATION_PREVIEW
			}
			return &leapmuxv1.GetArtifactResponse{
				View:      artifactReadView(address, len(body)),
				TotalSize: uint64(len(body)), Representation: representation, Chunk: source,
			}, nil
		})
		if previewPage {
			require.ErrorContains(t, err, "invalid artifact range")
			assert.Equal(t, []uint64{0, 2}, offsets)
			assert.Nil(t, data)
		} else {
			require.NoError(t, err)
			assert.Equal(t, []uint64{0, 2, 4}, offsets)
			assert.Equal(t, body, data)
		}
	}
}

func TestArtifactCLIGetKeepsMetadataChecksWhenTheNavigationOriginDisappears(t *testing.T) {
	t.Parallel()
	body := []byte("data")
	address := &leapmuxv1.ArtifactAddress{
		Ref:    &leapmuxv1.ArtifactRef{ArtifactId: "artifact", RevisionId: "revision"},
		Source: &leapmuxv1.ArtifactSource{Reference: &leapmuxv1.ArtifactSource_TabId{TabId: "saved-tab"}},
	}
	for _, test := range []struct {
		name      string
		change    func(*leapmuxv1.ArtifactRevisionView)
		wantError string
	}{
		{name: "same revision and source"},
		{
			name:      "different title",
			change:    func(view *leapmuxv1.ArtifactRevisionView) { view.Revision.Title = "Changed measurement" },
			wantError: "artifact changed during download",
		},
		{
			name: "different source association",
			change: func(view *leapmuxv1.ArtifactRevisionView) {
				view.Source = &leapmuxv1.ArtifactSource{Reference: &leapmuxv1.ArtifactSource_TabId{TabId: "other-tab"}}
			},
			wantError: "invalid artifact range",
		},
		{
			name: "different revision",
			change: func(view *leapmuxv1.ArtifactRevisionView) {
				view.Revision.Ref = &leapmuxv1.ArtifactRef{ArtifactId: "artifact", RevisionId: "other-revision"}
			},
			wantError: "invalid artifact range",
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			data, err := readArtifactTransfer(address, func(req *leapmuxv1.GetArtifactRequest) (*leapmuxv1.GetArtifactResponse, error) {
				view := artifactReadView(address, len(body))
				view.Revision.Title = "Measurement"
				if req.Offset == 0 {
					view.Origin = &leapmuxv1.ArtifactOrigin{AgentId: "agent", MessageId: "message", MessageSeq: 1}
				} else if test.change != nil {
					test.change(view)
				}
				return &leapmuxv1.GetArtifactResponse{
					View: view, TotalSize: uint64(len(body)), Representation: leapmuxv1.ArtifactRepresentation_ARTIFACT_REPRESENTATION_SOURCE,
					Chunk: body[req.Offset : req.Offset+2],
				}, nil
			})
			if test.wantError != "" {
				require.ErrorContains(t, err, test.wantError)
				assert.Nil(t, data)
			} else {
				require.NoError(t, err)
				assert.Equal(t, body, data)
			}
		})
	}
}

func artifactReadView(address *leapmuxv1.ArtifactAddress, size int) *leapmuxv1.ArtifactRevisionView {
	return &leapmuxv1.ArtifactRevisionView{
		Revision: &leapmuxv1.ArtifactRevision{Ref: address.GetRef(), SourceSize: uint64(size)},
		Source:   address.GetSource(),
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

func TestArtifactCLIReportSchemaMatchesWorkerCellAlternatives(t *testing.T) {
	result := runControlText(t, "artifact", "report-schema")
	require.Zero(t, result.Code, result.Stderr)
	spec, err := compileOutputSchema([]byte(result.Stdout), 0)
	require.NoError(t, err)

	const prefix = `{"version":1,"title":"Queue","tables":[{"id":"jobs","title":"Jobs","columns":[{"id":"wait","label":"Wait"}],"rows":[{"id":"job","cells":[`
	const suffix = `]}]}],"blocks":[{"id":"jobs","title":"Jobs","tableId":"jobs"}]}`
	for _, tc := range []struct {
		name  string
		cell  string
		valid bool
	}{
		{name: "blank", cell: `{}`, valid: true},
		{name: "one value", cell: `{"number":0}`, valid: true},
		{name: "conflicting values", cell: `{"number":0,"text":"queued"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			input := []byte(prefix + tc.cell + suffix)
			var instance any
			require.NoError(t, json.Unmarshal(input, &instance))
			assert.Equal(t, tc.valid, spec.schema.Validate(instance) == nil)
			var report leapmuxv1.ArtifactReport
			err := protojson.Unmarshal(input, &report)
			if err == nil {
				err = artifact.ValidateReport(&report)
			}
			assert.Equal(t, tc.valid, err == nil)
		})
	}
}

func TestArtifactCLIGetUsesOneReplyWhenTheSourceFits(t *testing.T) {
	t.Parallel()
	body := bytes.Repeat([]byte{0xAF}, contracts.MaxArtifactSourceBytes)
	address := &leapmuxv1.ArtifactAddress{
		Ref:    &leapmuxv1.ArtifactRef{ArtifactId: "a", RevisionId: "r"},
		Source: &leapmuxv1.ArtifactSource{Reference: &leapmuxv1.ArtifactSource_MessageId{MessageId: "m"}},
	}
	requests := 0
	got, err := readArtifactTransfer(address, func(req *leapmuxv1.GetArtifactRequest) (*leapmuxv1.GetArtifactResponse, error) {
		requests++
		end := min(req.Offset+uint64(req.Limit), uint64(len(body)))
		return &leapmuxv1.GetArtifactResponse{
			View:      artifactReadView(address, len(body)),
			TotalSize: uint64(len(body)), Representation: leapmuxv1.ArtifactRepresentation_ARTIFACT_REPRESENTATION_SOURCE, Chunk: body[req.Offset:end],
		}, nil
	})
	require.NoError(t, err)
	assert.Equal(t, 1, requests)
	assert.True(t, bytes.Equal(body, got))
}

func TestArtifactCLIGetReplacesAFileOnlyAfterReadingTheSource(t *testing.T) {
	good := []byte{0, 255, 13, 10}
	address := &leapmuxv1.ArtifactAddress{
		Ref:    &leapmuxv1.ArtifactRef{ArtifactId: "a1", RevisionId: "r1"},
		Source: &leapmuxv1.ArtifactSource{Reference: &leapmuxv1.ArtifactSource_MessageId{MessageId: "m1"}},
	}
	answer := &leapmuxv1.GetArtifactResponse{
		View:      artifactReadView(address, len(good)),
		TotalSize: uint64(len(good)), Representation: leapmuxv1.ArtifactRepresentation_ARTIFACT_REPRESENTATION_PREVIEW, Chunk: good,
	}
	worker := &rpcDispatcher{answer: answer}
	startRPCIPC(t, &rpcHub{}, worker)
	output := filepath.Join(t.TempDir(), "result.bin")
	old := []byte("keep this on error")
	require.NoError(t, os.WriteFile(output, old, 0o600))
	args := []string{"artifact", "get", "a1", "--revision", "r1", "--source-message", "m1", "--output", output}
	failure := runControlText(t, args...)
	require.NotZero(t, failure.Code)
	assert.Contains(t, failure.Stderr, "invalid artifact range")
	data, err := os.ReadFile(output)
	require.NoError(t, err)
	assert.Equal(t, old, data)
	answer.Representation = leapmuxv1.ArtifactRepresentation_ARTIFACT_REPRESENTATION_SOURCE
	success := runControlText(t, args...)
	require.Zero(t, success.Code, success.Stderr)
	assert.Empty(t, success.Stdout)
	data, err = os.ReadFile(output)
	require.NoError(t, err)
	assert.Equal(t, good, data)

	directory := filepath.Join(t.TempDir(), "existing")
	require.NoError(t, os.Mkdir(directory, 0o700))
	protected := filepath.Join(directory, "result.bin")
	require.NoError(t, os.WriteFile(protected, old, 0o600))
	args[len(args)-1] = directory
	collision := runControlText(t, args...)
	require.NotZero(t, collision.Code)
	assert.Empty(t, collision.Stdout)
	data, err = os.ReadFile(protected)
	require.NoError(t, err)
	assert.Equal(t, old, data)
}
