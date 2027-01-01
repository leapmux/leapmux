package cmd

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"connectrpc.com/connect/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/util/testutil"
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

func TestArtifactCLIPublishSuggestsAGroup(t *testing.T) {
	view := func(others ...string) *leapmuxv1.ArtifactRevisionView {
		return &leapmuxv1.ArtifactRevisionView{UngroupedArtifactIds: others, Revision: &leapmuxv1.ArtifactRevision{
			Ref: &leapmuxv1.ArtifactRef{ArtifactId: "a3", RevisionId: "r1"}, Ordinal: 1, Kind: leapmuxv1.ArtifactKind_ARTIFACT_KIND_MARKDOWN,
		}}
	}
	for name, tc := range map[string]struct {
		others []string
		hint   string
	}{
		"the first artifact": {nil, ""},
		"a third artifact":   {[]string{"a1", "a2"}, `hint: the 3 newest artifacts that this tab published outside a group are still separate. When they belong together, move them into one artifact group: leapmux artifact group publish --title "<title>" --artifact a1 --artifact a2 --artifact a3`},
	} {
		t.Run(name, func(t *testing.T) {
			startRPCIPC(t, &rpcHub{}, &rpcDispatcher{answer: view(tc.others...)})
			for _, format := range []string{"json", "text"} {
				result := runControlIn(t, "# Plan", "artifact", "publish", "--kind", "markdown", "--input", "-", "--format", format)
				require.Zero(t, result.Code, result.Stderr)
				assert.NotContains(t, result.Stdout, "hint:", "stdout holds only the receipt")
				if tc.hint == "" {
					assert.Empty(t, result.Stderr)
				} else {
					assert.Contains(t, result.Stderr, tc.hint)
				}
			}
		})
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
	assert.Contains(t, result.Stderr, "a LeapMux agent or workspace terminal tab's local control socket and token")
	assert.Empty(t, worker.recorded())
}

func TestArtifactCLIGetUsesTheExactSourceTab(t *testing.T) {
	body := []byte("cell")
	var mu sync.Mutex
	var callers []channel.Caller
	var calls []*leapmuxv1.GetArtifactRequest
	startSingleArtifactWorker(t, funcDispatcher(func(_ context.Context, caller channel.Caller, incoming *leapmuxv1.InnerRpcRequest, writer channel.ResponseWriter) {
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
	emptyTab := runControlText(t, append(prefix, "--source-tab", "")...)
	require.NotZero(t, emptyTab.Code)
	assert.Contains(t, emptyTab.Stderr, "--source-tab must not be empty")
	bothSources := runControlText(t, append(prefix, "--source-message", "message", "--source-tab", "tab")...)
	require.NotZero(t, bothSources.Code)
	assert.Contains(t, bothSources.Stderr, "specify at most one")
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
	assert.True(t, callers[0].IsLocalIPC())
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

// An output file under an excluded category of the LeapMux directory adds the
// exclude entries, as every other CLI writer does; any other output changes no
// exclude file.
func TestArtifactCLIGetExcludesTheLeapMuxDirectory(t *testing.T) {
	good := []byte("report")
	address := &leapmuxv1.ArtifactAddress{
		Ref:    &leapmuxv1.ArtifactRef{ArtifactId: "a1", RevisionId: "r1"},
		Source: &leapmuxv1.ArtifactSource{Reference: &leapmuxv1.ArtifactSource_MessageId{MessageId: "m1"}},
	}
	worker := &rpcDispatcher{answer: &leapmuxv1.GetArtifactResponse{
		View:      artifactReadView(address, len(good)),
		TotalSize: uint64(len(good)), Representation: leapmuxv1.ArtifactRepresentation_ARTIFACT_REPRESENTATION_SOURCE, Chunk: good,
	}}
	startSingleArtifactWorker(t, worker)
	repo := testutil.NewGitRepo(t)
	excludePath := filepath.Join(repo, ".git", "info", "exclude")
	require.NoError(t, os.WriteFile(excludePath, nil, 0o644))
	get := func(output string) cliOutcome {
		return runControlText(t, "artifact", "get", "a1", "--revision", "r1", "--source-message", "m1", "--output", output)
	}
	readExclude := func() string {
		raw, err := os.ReadFile(excludePath)
		require.NoError(t, err)
		return string(raw)
	}

	outside := filepath.Join(repo, "out.txt")
	result := get(outside)
	require.Zero(t, result.Code, result.Stderr)
	assert.FileExists(t, outside)
	assert.Empty(t, readExclude(), "an output outside the LeapMux directory changes no exclude file")

	t.Chdir(repo)
	result = get("-")
	require.Zero(t, result.Code, result.Stderr)
	assert.Equal(t, string(good), result.Stdout)
	assert.Empty(t, readExclude(), "stdout changes no exclude file")

	inside := filepath.Join(repo, ".leapmux", "tmp", "out.txt")
	require.NoError(t, os.MkdirAll(filepath.Dir(inside), 0o755))
	result = get(inside)
	require.Zero(t, result.Code, result.Stderr)
	data, err := os.ReadFile(inside)
	require.NoError(t, err)
	assert.Equal(t, good, data)
	assert.Equal(t, ".leapmux/plans/\n.leapmux/ledgers/\n.leapmux/uploads/\n.leapmux/tmp/\n", readExclude())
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
	startSingleArtifactWorker(t, worker)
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

func TestArtifactCLIErgonomicPublishReviseGet(t *testing.T) {
	dir := t.TempDir()
	svgPath := filepath.Join(dir, "diagram.svg")
	pdfPath := filepath.Join(dir, "spec.pdf")
	mdPath := filepath.Join(dir, "notes.md")
	require.NoError(t, os.WriteFile(svgPath, []byte(`<svg xmlns="http://www.w3.org/2000/svg"/>`), 0o600))
	require.NoError(t, os.WriteFile(pdfPath, []byte("%PDF-1.7\n%%EOF\n"), 0o600))
	require.NoError(t, os.WriteFile(mdPath, []byte("# Notes\n"), 0o600))

	var mu sync.Mutex
	var publishReqs []*leapmuxv1.PublishArtifactRequest
	var listRevReqs []*leapmuxv1.ListArtifactRevisionsRequest
	var getReqs []*leapmuxv1.GetArtifactRequest

	startSingleArtifactWorker(t, funcDispatcher(func(_ context.Context, _ channel.Caller, incoming *leapmuxv1.InnerRpcRequest, writer channel.ResponseWriter) {
		switch incoming.GetMethod() {
		case leapmuxv1connect.WorkerArtifactServicePublishArtifactProcedure:
			req := new(leapmuxv1.PublishArtifactRequest)
			require.NoError(t, proto.Unmarshal(incoming.GetPayload(), req))
			mu.Lock()
			publishReqs = append(publishReqs, req)
			mu.Unlock()
			kind := req.GetKind()
			if kind == leapmuxv1.ArtifactKind_ARTIFACT_KIND_UNSPECIFIED {
				kind = leapmuxv1.ArtifactKind_ARTIFACT_KIND_MARKDOWN
			}
			// Terminal-style receipt with no origin message ID.
			writeProtoResponse(writer, &leapmuxv1.ArtifactRevisionView{
				Revision: &leapmuxv1.ArtifactRevision{
					Ref: &leapmuxv1.ArtifactRef{ArtifactId: "art-1", RevisionId: "rev-2"}, Ordinal: 2,
					Kind: kind, MediaType: "application/octet-stream", SourceSize: uint64(len(req.GetSource())),
				},
				Source: &leapmuxv1.ArtifactSource{Reference: &leapmuxv1.ArtifactSource_Library{Library: true}},
			})
		case leapmuxv1connect.WorkerArtifactServiceListArtifactRevisionsProcedure:
			req := new(leapmuxv1.ListArtifactRevisionsRequest)
			require.NoError(t, proto.Unmarshal(incoming.GetPayload(), req))
			mu.Lock()
			listRevReqs = append(listRevReqs, req)
			mu.Unlock()
			writeProtoResponse(writer, &leapmuxv1.ListArtifactRevisionsResponse{
				Revisions: []*leapmuxv1.ArtifactRevisionView{{
					Revision: &leapmuxv1.ArtifactRevision{
						Ref: &leapmuxv1.ArtifactRef{ArtifactId: req.GetAddress().GetRef().GetArtifactId(), RevisionId: "rev-head"}, Ordinal: 1,
					},
					Source: &leapmuxv1.ArtifactSource{Reference: &leapmuxv1.ArtifactSource_Library{Library: true}},
				}},
			})
		case leapmuxv1connect.WorkerArtifactServiceGetArtifactProcedure:
			req := new(leapmuxv1.GetArtifactRequest)
			require.NoError(t, proto.Unmarshal(incoming.GetPayload(), req))
			mu.Lock()
			getReqs = append(getReqs, req)
			mu.Unlock()
			body := []byte("head-body")
			writeProtoResponse(writer, &leapmuxv1.GetArtifactResponse{
				View: artifactReadView(req.GetAddress(), len(body)), TotalSize: uint64(len(body)),
				Representation: leapmuxv1.ArtifactRepresentation_ARTIFACT_REPRESENTATION_SOURCE, Chunk: body,
			})
		}
	}))

	// 1. Positional SVG, PDF, MD with inferred kind and auto-generated request-id.
	for _, tc := range []struct {
		path string
		kind leapmuxv1.ArtifactKind
	}{
		{svgPath, leapmuxv1.ArtifactKind_ARTIFACT_KIND_SVG},
		{pdfPath, leapmuxv1.ArtifactKind_ARTIFACT_KIND_PDF},
		{mdPath, leapmuxv1.ArtifactKind_ARTIFACT_KIND_MARKDOWN},
	} {
		res := runControlText(t, "artifact", "publish", tc.path)
		require.Zero(t, res.Code, res.Stderr)
		assert.Equal(t, "art-1 · revision 2 (rev-2)\n", res.Stdout)
	}

	// 2. publish - without --kind fails usage (exit 2).
	stdinNoKind := runControlIn(t, "hello", "artifact", "publish", "--input", "-")
	assert.Equal(t, int(cli.ExitUsage), stdinNoKind.Code)
	assert.Contains(t, stdinNoKind.Stderr, "specify --kind when reading from stdin")

	// 3. positional + --input rejected.
	bothInputs := runControlText(t, "artifact", "publish", mdPath, "--input", mdPath)
	assert.Equal(t, int(cli.ExitUsage), bothInputs.Code)

	// 4. revise omitting --base-revision, --source-*, --kind, --request-id resolves head via library.
	revRes := runControlIn(t, "", "artifact", "revise", "art-1", mdPath, "--format", "json")
	require.Zero(t, revRes.Code, revRes.Stderr)
	revData := revRes.Data(t)
	assert.Equal(t, "art-1", revData["artifactId"])
	assert.Nil(t, revData["messageId"])

	// 5. get omitting --revision and --source-* resolves head and reads via library.
	getRes := runControlText(t, "artifact", "get", "art-1")
	require.Zero(t, getRes.Code, getRes.Stderr)
	assert.Equal(t, "head-body", getRes.Stdout)

	mu.Lock()
	defer mu.Unlock()
	require.Len(t, publishReqs, 4)
	assert.Equal(t, leapmuxv1.ArtifactKind_ARTIFACT_KIND_SVG, publishReqs[0].GetKind())
	assert.NotEmpty(t, publishReqs[0].GetRequestId())
	assert.Equal(t, svgPath, publishReqs[0].GetSourcePath())
	assert.Equal(t, leapmuxv1.ArtifactKind_ARTIFACT_KIND_PDF, publishReqs[1].GetKind())
	assert.NotEmpty(t, publishReqs[1].GetRequestId())
	assert.Equal(t, pdfPath, publishReqs[1].GetSourcePath())
	assert.Equal(t, leapmuxv1.ArtifactKind_ARTIFACT_KIND_MARKDOWN, publishReqs[2].GetKind())
	assert.NotEmpty(t, publishReqs[2].GetRequestId())
	assert.Equal(t, mdPath, publishReqs[2].GetSourcePath())
	assert.NotEmpty(t, publishReqs[3].GetRequestId())
	assert.Equal(t, mdPath, publishReqs[3].GetSourcePath())
	assert.Equal(t, "rev-head", publishReqs[3].GetBase().GetRef().GetRevisionId())
	assert.True(t, publishReqs[3].GetBase().GetSource().GetLibrary())
	assert.Equal(t, leapmuxv1.ArtifactKind_ARTIFACT_KIND_UNSPECIFIED, publishReqs[3].GetKind())

	require.Len(t, listRevReqs, 2)
	for i, req := range listRevReqs {
		assert.Equal(t, "art-1", req.GetAddress().GetRef().GetArtifactId(), "listRevReqs[%d] artifact_id", i)
		assert.True(t, req.GetAddress().GetSource().GetLibrary(), "listRevReqs[%d] library source", i)
		assert.Equal(t, uint32(1), req.GetLimit(), "listRevReqs[%d] limit", i)
	}

	require.Len(t, getReqs, 1)
	assert.Equal(t, "rev-head", getReqs[0].GetAddress().GetRef().GetRevisionId())
	assert.True(t, getReqs[0].GetAddress().GetSource().GetLibrary())
}

func TestArtifactCLIRevisePreservesSourceFlagOnHeadLookup(t *testing.T) {
	var mu sync.Mutex
	var lastListReq *leapmuxv1.ListArtifactRevisionsRequest
	dir := t.TempDir()
	badPath := filepath.Join(dir, "bad.html")
	require.NoError(t, os.WriteFile(badPath, []byte(`<p>bad</p>`), 0o600))

	startRPCIPC(t, &rpcHub{}, funcDispatcher(func(_ context.Context, _ channel.Caller, incoming *leapmuxv1.InnerRpcRequest, writer channel.ResponseWriter) {
		switch incoming.GetMethod() {
		case leapmuxv1connect.WorkerArtifactServiceListArtifactRevisionsProcedure:
			req := new(leapmuxv1.ListArtifactRevisionsRequest)
			require.NoError(t, proto.Unmarshal(incoming.GetPayload(), req))
			mu.Lock()
			lastListReq = req
			mu.Unlock()
			writeProtoResponse(writer, &leapmuxv1.ListArtifactRevisionsResponse{
				Revisions: []*leapmuxv1.ArtifactRevisionView{{
					Revision: &leapmuxv1.ArtifactRevision{
						Ref:  &leapmuxv1.ArtifactRef{ArtifactId: "rep-1", RevisionId: "rev-9"},
						Kind: leapmuxv1.ArtifactKind_ARTIFACT_KIND_HTML,
					},
					Source: req.GetAddress().GetSource(),
				}},
			})
		case leapmuxv1connect.WorkerArtifactServicePublishArtifactProcedure:
			_ = writer.SendError(int32(connect.CodeInvalidArgument), "invalid html source")
		default:
			t.Fatalf("unexpected method %s", incoming.GetMethod())
		}
	}))

	res := runControlText(t, "artifact", "revise", "rep-1", badPath, "--source-message", "msg-42")
	assert.NotEqual(t, 0, res.Code)
	mu.Lock()
	defer mu.Unlock()
	require.NotNil(t, lastListReq)
	assert.Equal(t, "msg-42", lastListReq.GetAddress().GetSource().GetMessageId())
}

func TestArtifactCLIListAndHide(t *testing.T) {
	var mu sync.Mutex
	var listReqs []*leapmuxv1.ListArtifactsRequest
	var hiddenID, unhiddenID string

	startSingleArtifactWorker(t, funcDispatcher(func(_ context.Context, _ channel.Caller, incoming *leapmuxv1.InnerRpcRequest, writer channel.ResponseWriter) {
		switch incoming.GetMethod() {
		case leapmuxv1connect.WorkerArtifactServiceListArtifactsProcedure:
			req := new(leapmuxv1.ListArtifactsRequest)
			require.NoError(t, proto.Unmarshal(incoming.GetPayload(), req))
			mu.Lock()
			listReqs = append(listReqs, req)
			mu.Unlock()
			writeProtoResponse(writer, &leapmuxv1.ListArtifactsResponse{
				Entries: []*leapmuxv1.ArtifactCatalogEntry{{
					Item: &leapmuxv1.ArtifactCatalogEntry_Artifact{
						Artifact: &leapmuxv1.ArtifactSummary{
							Latest: &leapmuxv1.ArtifactRevisionView{
								Revision: &leapmuxv1.ArtifactRevision{
									Ref: &leapmuxv1.ArtifactRef{ArtifactId: "art-9", RevisionId: "rev-3"}, Ordinal: 3,
									Kind: leapmuxv1.ArtifactKind_ARTIFACT_KIND_MARKDOWN, Title: "Architecture Plan", SourceSize: 128,
									CreatedAt: "2026-01-01T00:00:00Z",
								},
								Source: &leapmuxv1.ArtifactSource{Reference: &leapmuxv1.ArtifactSource_Library{Library: true}},
							},
							RevisionCount: 3, SourcePath: "/repo/plan.md",
						},
					},
				}},
				NextCursor: "cur-2",
			})
		case leapmuxv1connect.WorkerArtifactServiceHideArtifactProcedure:
			req := new(leapmuxv1.HideArtifactRequest)
			require.NoError(t, proto.Unmarshal(incoming.GetPayload(), req))
			mu.Lock()
			hiddenID = req.GetArtifactId()
			mu.Unlock()
			writeProtoResponse(writer, &leapmuxv1.HideArtifactResponse{})
		case leapmuxv1connect.WorkerArtifactServiceUnhideArtifactProcedure:
			req := new(leapmuxv1.UnhideArtifactRequest)
			require.NoError(t, proto.Unmarshal(incoming.GetPayload(), req))
			mu.Lock()
			unhiddenID = req.GetArtifactId()
			mu.Unlock()
			writeProtoResponse(writer, &leapmuxv1.UnhideArtifactResponse{})
		}
	}))

	listJSON := runControlIn(t, "", "artifact", "list", "--worker", "self", "--kind", "markdown,svg", "--query", "arch", "--all", "--format", "json")
	require.Zero(t, listJSON.Code, listJSON.Stderr)
	data := listJSON.Data(t)
	assert.Equal(t, "cur-2", data["nextCursor"])
	items, ok := data["artifacts"].([]any)
	require.True(t, ok)
	require.Len(t, items, 1)

	listText := runControlText(t, "artifact", "list")
	require.Zero(t, listText.Code, listText.Stderr)
	assert.Contains(t, listText.Stdout, "art-9")
	assert.Contains(t, listText.Stdout, "Architecture Plan")

	hideRes := runControlText(t, "artifact", "hide", "art-9")
	require.Zero(t, hideRes.Code, hideRes.Stderr)
	assert.Contains(t, hideRes.Stdout, "Hidden art-9")

	unhideRes := runControlText(t, "artifact", "hide", "art-9", "--undo")
	require.Zero(t, unhideRes.Code, unhideRes.Stderr)
	assert.Contains(t, unhideRes.Stdout, "Restored art-9")

	mu.Lock()
	defer mu.Unlock()
	require.Len(t, listReqs, 2)
	assert.Equal(t, []leapmuxv1.ArtifactKind{
		leapmuxv1.ArtifactKind_ARTIFACT_KIND_MARKDOWN,
		leapmuxv1.ArtifactKind_ARTIFACT_KIND_SVG,
	}, listReqs[0].GetKinds())
	assert.Equal(t, "arch", listReqs[0].GetQuery())
	assert.True(t, listReqs[0].GetIncludeHidden())
	assert.Empty(t, listReqs[1].GetKinds())
	assert.Empty(t, listReqs[1].GetQuery())
	assert.False(t, listReqs[1].GetIncludeHidden())
	assert.Equal(t, "art-9", hiddenID)
	assert.Equal(t, "art-9", unhiddenID)
}

func TestArtifactCLIReviseDefaultInPlaceAndFork(t *testing.T) {
	var published []*leapmuxv1.PublishArtifactRequest
	w := &fakeBrowserWorker{answers: map[string]func([]byte) (proto.Message, error){
		leapmuxv1connect.WorkerArtifactServicePublishArtifactProcedure: answerRPC(func(req *leapmuxv1.PublishArtifactRequest) (proto.Message, error) {
			published = append(published, req)
			return fakeArtifactView("a1", "r2", 2, leapmuxv1.ArtifactKind_ARTIFACT_KIND_MARKDOWN, "text/markdown", "", "", 1, nil), nil
		}),
		leapmuxv1connect.WorkerArtifactServiceListArtifactRevisionsProcedure: func([]byte) (proto.Message, error) {
			return &leapmuxv1.ListArtifactRevisionsResponse{Revisions: []*leapmuxv1.ArtifactRevisionView{
				fakeArtifactView("a1", "r1", 1, leapmuxv1.ArtifactKind_ARTIFACT_KIND_MARKDOWN, "text/markdown", "", "", 1, nil),
			}}, nil
		},
	}}
	startRPCIPC(t, &rpcHub{}, w)
	file := filepath.Join(t.TempDir(), "plan.md")
	require.NoError(t, os.WriteFile(file, []byte("# Plan"), 0o600))

	for _, tc := range []struct {
		name                 string
		args                 []string
		fork, noCard         bool
		groupID, groupedPath string
	}{
		{name: "revise in place", args: []string{"revise", "a1", file}},
		{name: "revise as a fork", args: []string{"revise", "a1", file, "--fork"}, fork: true},
		{name: "publish into a group", args: []string{"publish", file, "--group", "g1"}, groupID: "g1"},
		{name: "publish under a name in a group", args: []string{"publish", file, "--group", "g1", "--group-path", "final.md", "--no-card"}, groupID: "g1", groupedPath: "final.md", noCard: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			published = nil
			result := runControlText(t, append([]string{"artifact"}, tc.args...)...)
			require.Zero(t, result.Code, result.Stderr)
			require.Len(t, published, 1)
			assert.Equal(t, tc.args[0] == "revise", published[0].GetBase() != nil)
			assert.Equal(t, tc.fork, published[0].GetFork())
			assert.Equal(t, tc.noCard, published[0].GetSuppressCard())
			assert.Equal(t, tc.groupID, published[0].GetParentGroupId())
			assert.Equal(t, tc.groupedPath, published[0].GetGroupRelativePath())
		})
	}
	published = nil
	for name, args := range map[string][]string{
		"a group path without a group": {"publish", file, "--group-path", "a.md"},
		"a nested group path":          {"publish", file, "--group", "g1", "--group-path", "a/b.md"},
		"an empty group path":          {"publish", file, "--group", "g1", "--group-path", ""},
		"an empty group":               {"publish", file, "--group", ""},
	} {
		result := runControlText(t, append([]string{"artifact"}, args...)...)
		assert.Equal(t, int(cli.ExitUsage), result.Code, name)
	}
	assert.Empty(t, published)
}

func TestArtifactCLIListShowsGroupsUnlessFlat(t *testing.T) {
	plan := &leapmuxv1.ArtifactSummary{
		Latest:        fakeArtifactView("a1", "r3", 3, leapmuxv1.ArtifactKind_ARTIFACT_KIND_MARKDOWN, "", "Plan", "", 128, nil),
		RevisionCount: 3,
	}
	var requests []*leapmuxv1.ListArtifactsRequest
	w := &fakeBrowserWorker{answers: map[string]func([]byte) (proto.Message, error){
		leapmuxv1connect.WorkerArtifactServiceListArtifactsProcedure: answerRPC(func(req *leapmuxv1.ListArtifactsRequest) (proto.Message, error) {
			requests = append(requests, req)
			if req.GetMode() == leapmuxv1.ArtifactListMode_ARTIFACT_LIST_MODE_ARTIFACTS_ONLY {
				return &leapmuxv1.ListArtifactsResponse{Entries: []*leapmuxv1.ArtifactCatalogEntry{
					{Item: &leapmuxv1.ArtifactCatalogEntry_Artifact{Artifact: plan}},
				}}, nil
			}
			return &leapmuxv1.ListArtifactsResponse{Entries: []*leapmuxv1.ArtifactCatalogEntry{
				{Item: &leapmuxv1.ArtifactCatalogEntry_Group{Group: &leapmuxv1.ArtifactGroupSummary{GroupId: "g1", Title: "Checkout", ItemCount: 6, SubgroupCount: 2, TotalSize: 900, Hidden: true}}},
				{Item: &leapmuxv1.ArtifactCatalogEntry_Artifact{Artifact: plan}},
			}}, nil
		}),
	}}
	startSingleArtifactWorker(t, w)

	grouped := runControlText(t, "artifact", "list")
	require.Zero(t, grouped.Code, grouped.Stderr)
	assert.Equal(t, "ID  WORKER    KIND       VER  SIZE   TITLE\n"+
		"g1  worker-A  group (6)  —    900 B  Checkout [hidden]\n"+
		"a1  worker-A  markdown   v3   128 B  Plan\n", grouped.Stdout)
	assert.Equal(t, "g1\na1\n", runControlText(t, "artifact", "list", "--quiet").Stdout)
	rows := runControl(t, "artifact", "list").Data(t)["artifacts"].([]any)
	require.Len(t, rows, 2)
	group := rows[0].(map[string]any)
	assert.Equal(t, "group", group["kind"])
	assert.Equal(t, "g1", group["groupId"])
	assert.Equal(t, float64(6), group["itemCount"])
	assert.NotContains(t, group, "artifactId")
	assert.NotContains(t, rows[1], "groupId")

	flat := runControlText(t, "artifact", "list", "--flat")
	require.Zero(t, flat.Code, flat.Stderr)
	assert.Equal(t, "ID  WORKER    KIND      VER  SIZE   TITLE\na1  worker-A  markdown  v3   128 B  Plan\n", flat.Stdout)
	require.Len(t, requests, 4)
	assert.Equal(t, leapmuxv1.ArtifactListMode_ARTIFACT_LIST_MODE_ALL, requests[0].GetMode())
	assert.Equal(t, leapmuxv1.ArtifactListMode_ARTIFACT_LIST_MODE_ARTIFACTS_ONLY, requests[3].GetMode())
}

func TestArtifactHintErrorGating(t *testing.T) {
	t.Parallel()
	cmdExplicit := newArtifactPublishCommand()
	require.NoError(t, cmdExplicit.Flags().Set("request-id", "req-1"))
	invExplicit := &cli.Invocation{Command: cmdExplicit}
	invImplicit := &cli.Invocation{Command: newArtifactPublishCommand()}

	// AlreadyExists + explicit --request-id triggers withRequestIDHint.
	errExplicit := artifactHintError(invExplicit, connect.NewError(connect.CodeAlreadyExists, "duplicate request"))
	var hp cli.HintProvider
	require.ErrorAs(t, errExplicit, &hp)
	assert.NotEmpty(t, hp.CLIHints())
	assert.Contains(t, hp.CLIHints()[0], "req-1")

	// AlreadyExists WITHOUT explicit --request-id must NOT attach request-id hint.
	errImplicit := artifactHintError(invImplicit, connect.NewError(connect.CodeAlreadyExists, "duplicate request"))
	assert.NotErrorAs(t, errImplicit, &hp)

	// Aborted attaches artifact list hint (NOT request-id hint even when --request-id was passed).
	errAborted := artifactHintError(invExplicit, connect.NewError(connect.CodeAborted, "stale base"))
	require.ErrorAs(t, errAborted, &hp)
	assert.Contains(t, hp.CLIHints()[0], "leapmux artifact list")

	// FailedPrecondition attaches agent/workspace terminal tab hint (NOT request-id hint).
	errPrecond := artifactHintError(invExplicit, connect.NewError(connect.CodeFailedPrecondition, "no active turn"))
	require.ErrorAs(t, errPrecond, &hp)
	assert.Contains(t, hp.CLIHints()[0], "quake terminals are not supported")

	// InvalidArgument attaches no extra CLI hint.
	errPlain := artifactHintError(invImplicit, connect.NewError(connect.CodeInvalidArgument, "bad markdown"))
	assert.NotErrorAs(t, errPlain, &hp)
}

func TestArtifactSearchCommand_VersionsAll(t *testing.T) {
	var lastReq *leapmuxv1.SearchArtifactsRequest
	disp := &unifiedSearchMockDispatcher{
		onCall: func(method string, payload []byte, w channel.ResponseWriter) {
			if method == leapmuxv1connect.WorkerSearchServiceSearchArtifactsProcedure {
				var req leapmuxv1.SearchArtifactsRequest
				require.NoError(t, proto.Unmarshal(payload, &req))
				lastReq = &req
				sendMockSearchStream(w, []*leapmuxv1.SearchHit{{
					Domain:   leapmuxv1.SearchDomain_SEARCH_DOMAIN_ARTIFACT,
					HitId:    "artifact:a1:r1",
					WorkerId: "worker-A",
					Title:    "Migration Plan",
					Snippet:  []*leapmuxv1.SearchTextSegment{{Text: "old token", Matched: true}},
					Target: &leapmuxv1.SearchHit_Artifact{
						Artifact: &leapmuxv1.ArtifactHitTarget{
							ArtifactId:     "a1",
							RevisionId:     "r1",
							RevisionNumber: 1,
							Kind:           leapmuxv1.ArtifactKind_ARTIFACT_KIND_MARKDOWN,
						},
					},
				}}, &leapmuxv1.SearchStreamEnd{Complete: true})
				return
			}
			_ = w.SendError(int32(codes.Unimplemented), method)
		},
	}
	hub := &recordingHub{
		workers: []*leapmuxv1.Worker{{Id: "worker-A", Online: true}},
	}
	startSpawnIPC(t, hub, disp)

	data := runControl(t, "artifact", "search", "old token", "--versions", "all").Data(t)
	hits, ok := data["hits"].([]any)
	require.True(t, ok)
	require.Len(t, hits, 1)
	require.NotNil(t, lastReq)
	assert.True(t, lastReq.GetAllVersions())
}
