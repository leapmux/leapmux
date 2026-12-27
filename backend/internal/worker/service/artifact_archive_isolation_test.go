package service

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/worker/channel"
	"github.com/leapmux/leapmux/util/pathutil"
)

// archiveFixture holds one artifact that two tabs of two workspaces wrote: tab A
// wrote v1, and tab B wrote v2. Tab C is a third tab that wrote nothing.
type archiveFixture struct {
	svc                *Service
	dispatcher         *testServiceDispatcher
	direct             channel.Caller
	tabA, tabB, tabC   channel.Caller
	dirA, dirB         string
	v1, v2             leapmuxv1.ArtifactRevisionView
	libraryV1, library *leapmuxv1.ArtifactAddress
}

func newArchiveFixture(t *testing.T) *archiveFixture {
	t.Helper()
	svc, dispatcher, _, _ := artifactPublicationFixture(t)
	f := &archiveFixture{
		svc: svc, dispatcher: dispatcher, direct: artifactTestCaller(t, svc),
		dirA: pathutil.CanonicalizeAbsent(t.TempDir()), dirB: pathutil.CanonicalizeAbsent(t.TempDir()),
	}
	seedArtifactTerminal(t, svc, "tab-a", f.dirA)
	seedArtifactTerminal(t, svc, "tab-b", f.dirB)
	seedArtifactTerminal(t, svc, "tab-c", t.TempDir())
	f.tabA = terminalArtifactCaller(t, svc, "tab-a", "launch-a")
	f.tabB = terminalArtifactCaller(t, svc, "tab-b", "launch-b")
	f.tabC = terminalArtifactCaller(t, svc, "tab-c", "launch-c")
	callArtifactRPC(t, dispatcher, f.tabA, leapmuxv1connect.WorkerArtifactServicePublishArtifactProcedure, &leapmuxv1.PublishArtifactRequest{
		RequestId: "v1", Kind: leapmuxv1.ArtifactKind_ARTIFACT_KIND_MARKDOWN, Title: "Original plan",
		Source: []byte("# v1"), SourcePath: filepath.Join(f.dirA, "original.md"),
	}, &f.v1)
	f.libraryV1 = testArtifactAddress(&f.v1)
	callArtifactRPC(t, dispatcher, f.tabB, leapmuxv1connect.WorkerArtifactServicePublishArtifactProcedure, &leapmuxv1.PublishArtifactRequest{
		RequestId: "v2", Base: f.libraryV1, Title: "Renamed roadmap",
		Source: []byte("# v2"), SourcePath: filepath.Join(f.dirB, "renamed.md"),
	}, &f.v2)
	f.library = testArtifactAddress(&f.v2)
	require.EqualValues(t, 2, f.v2.GetRevision().GetOrdinal())
	return f
}

func (f *archiveFixture) archive(t *testing.T, terminalID string) {
	t.Helper()
	_, err := f.svc.DB.ExecContext(t.Context(), "UPDATE terminals SET workspace_archived = 1 WHERE id = ?", terminalID)
	require.NoError(t, err)
}

func (f *archiveFixture) list(t *testing.T, caller channel.Caller, request *leapmuxv1.ListArtifactsRequest) []*leapmuxv1.ArtifactSummary {
	t.Helper()
	var response leapmuxv1.ListArtifactsResponse
	callArtifactRPC(t, f.dispatcher, caller, leapmuxv1connect.WorkerArtifactServiceListArtifactsProcedure, request, &response)
	artifacts := make([]*leapmuxv1.ArtifactSummary, 0, len(response.GetEntries()))
	for _, entry := range response.GetEntries() {
		if summary := entry.GetArtifact(); summary != nil {
			artifacts = append(artifacts, summary)
		}
	}
	return artifacts
}

func (f *archiveFixture) revisions(t *testing.T, caller channel.Caller) []uint64 {
	t.Helper()
	var response leapmuxv1.ListArtifactRevisionsResponse
	callArtifactRPC(t, f.dispatcher, caller, leapmuxv1connect.WorkerArtifactServiceListArtifactRevisionsProcedure,
		&leapmuxv1.ListArtifactRevisionsRequest{Address: &leapmuxv1.ArtifactAddress{
			Ref:    &leapmuxv1.ArtifactRef{ArtifactId: f.v1.GetRevision().GetRef().GetArtifactId()},
			Source: artifactLibrarySource(),
		}}, &response)
	ordinals := []uint64{}
	for _, view := range response.GetRevisions() {
		ordinals = append(ordinals, view.GetRevision().GetOrdinal())
	}
	return ordinals
}

func (f *archiveFixture) assertDenied(t *testing.T, caller channel.Caller, address *leapmuxv1.ArtifactAddress) {
	t.Helper()
	for procedure, request := range map[string]proto.Message{
		leapmuxv1connect.WorkerArtifactServiceGetArtifactProcedure: &leapmuxv1.GetArtifactRequest{
			Address: address, Representation: leapmuxv1.ArtifactRepresentation_ARTIFACT_REPRESENTATION_SOURCE,
		},
		leapmuxv1connect.WorkerArtifactServiceListArtifactRevisionsProcedure: &leapmuxv1.ListArtifactRevisionsRequest{Address: address},
		leapmuxv1connect.WorkerArtifactServicePublishArtifactProcedure: &leapmuxv1.PublishArtifactRequest{
			RequestId: "denied", Base: address, Title: "Denied", Source: []byte("# denied"),
		},
	} {
		writer := callArtifactRPC(t, f.dispatcher, caller, procedure, request, nil)
		if assert.Len(t, writer.errors, 1, procedure) {
			assert.EqualValues(t, codes.PermissionDenied, writer.errors[0].code, procedure)
		}
	}
	// A fork starts a new artifact, but its base would still tell the caller something
	// about the archived revision.
	writer := callArtifactRPC(t, f.dispatcher, caller, leapmuxv1connect.WorkerArtifactServicePublishArtifactProcedure, &leapmuxv1.PublishArtifactRequest{
		RequestId: "denied-fork", Base: address, Fork: true, Title: "Denied", Source: []byte("# denied"),
	}, nil)
	if assert.Len(t, writer.errors, 1, "fork") {
		assert.EqualValues(t, codes.PermissionDenied, writer.errors[0].code, "fork")
	}
}

func TestArchivedCreatorLeavesTheFamilyToItsActiveContributor(t *testing.T) {
	t.Parallel()
	f := newArchiveFixture(t)
	scoped := &leapmuxv1.ListArtifactsRequest{
		Scope: leapmuxv1.ArtifactListScope_ARTIFACT_LIST_SCOPE_SCOPED, WorkingDirs: []string{f.dirB},
	}
	require.Len(t, f.list(t, f.direct, scoped), 1, "the workspace of a contributor lists the artifact")

	f.archive(t, "tab-a")
	listed := f.list(t, f.tabB, scoped)
	require.Len(t, listed, 1)
	assert.Equal(t, "Renamed roadmap", listed[0].GetLatest().GetRevision().GetTitle())
	assert.Equal(t, []byte("# v2"), readArtifactTestSource(t, f.dispatcher, f.tabB, f.library).GetChunk())
	assert.Equal(t, []uint64{2}, f.revisions(t, f.tabB), "the history must not disclose the archived revision")
	assert.Equal(t, []uint64{2, 1}, f.revisions(t, f.direct))
	f.assertDenied(t, f.tabB, f.libraryV1)

	// The owner reads both revisions, and never hands the archived one to a page.
	_, _, err := f.svc.readDirectUserArtifactBytes(t.Context(), f.direct, f.libraryV1, contracts.MaxArtifactSourceBytes, nil)
	require.ErrorIs(t, err, errArtifactAccess)
	data, _, err := f.svc.readDirectUserArtifactBytes(t.Context(), f.direct, f.library, contracts.MaxArtifactSourceBytes, nil)
	require.NoError(t, err)
	assert.Equal(t, []byte("# v2"), data)
	assert.Equal(t, []byte("# v1"), readArtifactTestSource(t, f.dispatcher, f.direct, f.libraryV1).GetChunk())

	var v3 leapmuxv1.ArtifactRevisionView
	callArtifactRPC(t, f.dispatcher, f.tabB, leapmuxv1connect.WorkerArtifactServicePublishArtifactProcedure, &leapmuxv1.PublishArtifactRequest{
		RequestId: "v3", Base: f.library, Title: "Roadmap", Source: []byte("# v3"),
	}, &v3)
	assert.EqualValues(t, 3, v3.GetRevision().GetOrdinal())
	assert.Equal(t, f.v1.GetRevision().GetRef().GetArtifactId(), v3.GetRevision().GetRef().GetArtifactId())
}

func TestArchivedHeadIsReplacedByTheNewestActiveRevision(t *testing.T) {
	t.Parallel()
	f := newArchiveFixture(t)
	f.archive(t, "tab-b")

	listed := f.list(t, f.tabA, &leapmuxv1.ListArtifactsRequest{Query: "original"})
	require.Len(t, listed, 1)
	summary := listed[0]
	assert.EqualValues(t, 1, summary.GetLatest().GetRevision().GetOrdinal())
	assert.Equal(t, "Original plan", summary.GetLatest().GetRevision().GetTitle())
	assert.Equal(t, "tab-a", summary.GetAuthorTerminalId())
	assert.Equal(t, f.dirA, summary.GetWorkingDir())
	assert.Equal(t, filepath.Join(f.dirA, "original.md"), summary.GetSourcePath())
	for _, query := range []string{"roadmap", "renamed.md"} {
		assert.Empty(t, f.list(t, f.tabA, &leapmuxv1.ListArtifactsRequest{Query: query}), "%q occurs in the archived head only", query)
	}
	assert.Empty(t, f.list(t, f.tabA, &leapmuxv1.ListArtifactsRequest{SourcePath: filepath.Join(f.dirB, "renamed.md")}))
	assert.Empty(t, f.list(t, f.tabA, &leapmuxv1.ListArtifactsRequest{
		Scope: leapmuxv1.ArtifactListScope_ARTIFACT_LIST_SCOPE_SCOPED, WorkingDirs: []string{f.dirB},
	}), "an archived contributor must not place the artifact in its workspace")

	assert.Equal(t, []byte("# v1"), readArtifactTestSource(t, f.dispatcher, f.tabA, f.libraryV1).GetChunk())
	f.assertDenied(t, f.tabA, f.library)
	assert.Equal(t, []byte("# v1"), readArtifactTestSource(t, f.dispatcher, f.direct, f.libraryV1).GetChunk())
	assert.Equal(t, []byte("# v2"), readArtifactTestSource(t, f.dispatcher, f.direct, f.library).GetChunk())
	owner := f.list(t, f.direct, &leapmuxv1.ListArtifactsRequest{Query: "roadmap"})
	require.Len(t, owner, 1, "the owner still sees the real head")
	assert.EqualValues(t, 2, owner[0].GetLatest().GetRevision().GetOrdinal())
}

func TestArtifactWithoutAnActiveContributorIsOwnerOnly(t *testing.T) {
	t.Parallel()
	f := newArchiveFixture(t)
	f.archive(t, "tab-a")
	f.archive(t, "tab-b")
	assert.Empty(t, f.list(t, f.tabC, &leapmuxv1.ListArtifactsRequest{}))
	f.assertDenied(t, f.tabC, f.library)
	assert.Equal(t, []byte("# v2"), readArtifactTestSource(t, f.dispatcher, f.direct, f.library).GetChunk())

	// A revision that the owner writes has no tab that can be archived.
	var v3 leapmuxv1.ArtifactRevisionView
	callArtifactRPC(t, f.dispatcher, f.direct, leapmuxv1connect.WorkerArtifactServicePublishArtifactProcedure, &leapmuxv1.PublishArtifactRequest{
		RequestId: "v3", Base: f.library, Title: "Owner version", Source: []byte("# v3"),
	}, &v3)
	listed := f.list(t, f.tabC, &leapmuxv1.ListArtifactsRequest{})
	require.Len(t, listed, 1)
	assert.Equal(t, "Owner version", listed[0].GetLatest().GetRevision().GetTitle())
	assert.Empty(t, listed[0].GetWorkingDir(), "the directory of the archived creator stays private")
	assert.Empty(t, listed[0].GetLatest().GetRevision().GetWorkingDir())
	assert.Equal(t, []uint64{3}, f.revisions(t, f.tabC))
}

func TestPublicationReplyHidesTheDirectoryOfAnArchivedCreator(t *testing.T) {
	t.Parallel()
	f := newArchiveFixture(t)
	f.archive(t, "tab-a")
	_, err := f.svc.DB.ExecContext(t.Context(), "UPDATE terminals SET working_dir = '' WHERE id = 'tab-c'")
	require.NoError(t, err)
	request := &leapmuxv1.PublishArtifactRequest{RequestId: "v3", Base: f.library, Title: "Third", Source: []byte("# v3")}
	for _, attempt := range []string{"first", "replay"} {
		var v3 leapmuxv1.ArtifactRevisionView
		callArtifactRPC(t, f.dispatcher, f.tabC, leapmuxv1connect.WorkerArtifactServicePublishArtifactProcedure, request, &v3)
		assert.EqualValues(t, 3, v3.GetRevision().GetOrdinal(), attempt)
		assert.Empty(t, v3.GetRevision().GetWorkingDir(), attempt)
	}
}

func TestDiscoveredArtifactOfAnArchivedAgentStaysPrivate(t *testing.T) {
	t.Parallel()
	f := newArchiveFixture(t)
	seedArtifactAgent(t, f.svc, "discovered-agent")
	view := observeCSV(t, f.svc, f.direct, "discovered-agent", "table", "seconds\n01")
	assert.Equal(t, "discovered-agent", view.GetRevision().GetAuthorAgentId())
	assert.NotEmpty(t, view.GetRevision().GetWorkingDir())
	_, err := f.svc.DB.ExecContext(t.Context(), "UPDATE agents SET workspace_archived = 1 WHERE id = 'discovered-agent'")
	require.NoError(t, err)
	assert.Empty(t, f.list(t, f.tabC, &leapmuxv1.ListArtifactsRequest{Query: "timings"}))
	f.assertDenied(t, f.tabC, &leapmuxv1.ArtifactAddress{Ref: view.GetRevision().GetRef(), Source: artifactLibrarySource()})
}
