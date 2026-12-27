package service

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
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
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/channel"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/leapmux/leapmux/util/pathutil"
)

func seedArtifactTerminal(t *testing.T, svc *Service, terminalID, workingDir string) {
	t.Helper()
	_, err := svc.DB.ExecContext(t.Context(), `
		INSERT INTO terminals (id, working_dir, workspace_archived) VALUES (?, ?, 0)`,
		terminalID, workingDir)
	require.NoError(t, err)
}

func terminalArtifactCaller(t *testing.T, svc *Service, terminalID, launchID string) channel.Caller {
	t.Helper()
	require.True(t, svc.terminalCleanups.registerResource(terminalID, controlIPCResource{launchID: launchID}))
	caller := channel.LocalIPCCaller(svc.RegisteredBy())
	caller.SourceTabID = terminalID
	caller.SourceTabType = leapmuxv1.TabType_TAB_TYPE_TERMINAL
	caller.ControlLaunchID = launchID
	return caller
}

func TestArtifactLibraryDirectSourcePathAndSecurity(t *testing.T) {
	t.Parallel()
	svc, dispatcher, agentCaller, _ := artifactPublicationFixture(t)
	direct := artifactTestCaller(t, svc)
	dir := t.TempDir()

	// Full > 256 KiB Markdown and binary PDF publish directly from disk.
	largeMD := "# Large Plan\n\n" + strings.Repeat("section line\n", 25000)
	require.Greater(t, len(largeMD), 256*1024)
	mdPath := filepath.Join(dir, "plan.md")
	require.NoError(t, os.WriteFile(mdPath, []byte(largeMD), 0o600))

	pdfBytes := append([]byte("%PDF-1.7\n%bin\x80\xff\n"), bytes.Repeat([]byte("0"), 1024)...)
	pdfPath := filepath.Join(dir, "spec.pdf")
	require.NoError(t, os.WriteFile(pdfPath, pdfBytes, 0o600))

	// Create a symlinked directory pointing to dir to verify canonical matching.
	symParent := t.TempDir()
	symDir := filepath.Join(symParent, "link-dir")
	require.NoError(t, os.Symlink(dir, symDir))
	symMDPath := filepath.Join(symDir, "plan.md")

	var mdView leapmuxv1.ArtifactRevisionView
	callArtifactRPC(t, dispatcher, direct, leapmuxv1connect.WorkerArtifactServicePublishArtifactProcedure,
		&leapmuxv1.PublishArtifactRequest{
			RequestId:  "direct-md-1",
			SourcePath: symMDPath,
			WorkingDir: symDir,
		}, &mdView)
	assert.Equal(t, leapmuxv1.ArtifactKind_ARTIFACT_KIND_MARKDOWN, mdView.GetRevision().GetKind())
	assert.Equal(t, "Large Plan", mdView.GetRevision().GetTitle())
	assert.Equal(t, uint64(len(largeMD)), mdView.GetRevision().GetSourceSize())
	assert.True(t, mdView.GetSource().GetLibrary())
	assert.Nil(t, mdView.GetOrigin())

	// Lookup via real canonical path finds the symlink-published family.
	var byPath leapmuxv1.ListArtifactsResponse
	callArtifactRPC(t, dispatcher, direct, leapmuxv1connect.WorkerArtifactServiceListArtifactsProcedure,
		&leapmuxv1.ListArtifactsRequest{SourcePath: mdPath}, &byPath)
	require.Len(t, byPath.GetEntries(), 1)
	assert.Equal(t, mdView.GetRevision().GetRef().GetArtifactId(), byPath.GetEntries()[0].GetArtifact().GetLatest().GetRevision().GetRef().GetArtifactId())
	assert.Equal(t, pathutil.Canonicalize(mdPath), byPath.GetEntries()[0].GetArtifact().GetSourcePath())

	// Binary PDF from disk infers PDF kind.
	var pdfView leapmuxv1.ArtifactRevisionView
	callArtifactRPC(t, dispatcher, direct, leapmuxv1connect.WorkerArtifactServicePublishArtifactProcedure,
		&leapmuxv1.PublishArtifactRequest{
			RequestId:  "direct-pdf-1",
			SourcePath: pdfPath,
			Title:      "Architecture PDF",
		}, &pdfView)
	assert.Equal(t, leapmuxv1.ArtifactKind_ARTIFACT_KIND_PDF, pdfView.GetRevision().GetKind())
	assert.Equal(t, "application/pdf", pdfView.GetRevision().GetMediaType())

	// Direct-owner caller holding SCOPE_ARTIFACT_WRITE without SCOPE_FILE_READ is denied before disk touch.
	noFileRead := direct
	noFileRead.Scopes = authscope.MustNew(leapmuxv1.Scope_SCOPE_ARTIFACT_WRITE, leapmuxv1.Scope_SCOPE_ARTIFACT_READ)
	deniedScope := callArtifactRPC(t, dispatcher, noFileRead, leapmuxv1connect.WorkerArtifactServicePublishArtifactProcedure,
		&leapmuxv1.PublishArtifactRequest{RequestId: "no-file-read", SourcePath: filepath.Join(dir, "does-not-exist.md")}, nil)
	require.Len(t, deniedScope.errors, 1)
	assert.EqualValues(t, codes.PermissionDenied, deniedScope.errors[0].code)

	// Cross-user calling PublishArtifact with source_path returns PermissionDenied without leaking existence.
	foreign := direct
	foreign.UserID = userid.MustNew("other-user")
	deniedForeign := callArtifactRPC(t, dispatcher, foreign, leapmuxv1connect.WorkerArtifactServicePublishArtifactProcedure,
		&leapmuxv1.PublishArtifactRequest{RequestId: "foreign-read", SourcePath: mdPath}, nil)
	require.Len(t, deniedForeign.errors, 1)
	assert.EqualValues(t, codes.PermissionDenied, deniedForeign.errors[0].code)

	// Local-control agent and terminal sending empty source + source_path are rejected without reading disk.
	deniedLocalDisk := callArtifactRPC(t, dispatcher, agentCaller, leapmuxv1connect.WorkerArtifactServicePublishArtifactProcedure,
		&leapmuxv1.PublishArtifactRequest{RequestId: "local-disk", Kind: leapmuxv1.ArtifactKind_ARTIFACT_KIND_MARKDOWN, SourcePath: mdPath}, nil)
	require.Len(t, deniedLocalDisk.errors, 1)
	assert.EqualValues(t, codes.InvalidArgument, deniedLocalDisk.errors[0].code)

	seedArtifactTerminal(t, svc, "term-disk", dir)
	termDisk := terminalArtifactCaller(t, svc, "term-disk", "term-disk-launch")
	deniedTermDisk := callArtifactRPC(t, dispatcher, termDisk, leapmuxv1connect.WorkerArtifactServicePublishArtifactProcedure,
		&leapmuxv1.PublishArtifactRequest{RequestId: "term-local-disk", Kind: leapmuxv1.ArtifactKind_ARTIFACT_KIND_MARKDOWN, SourcePath: mdPath}, nil)
	require.Len(t, deniedTermDisk.errors, 1)
	assert.EqualValues(t, codes.InvalidArgument, deniedTermDisk.errors[0].code)

	// Direct-user source_path idempotent retry and digest conflict on changed file bytes or path.
	var mdRetry leapmuxv1.ArtifactRevisionView
	callArtifactRPC(t, dispatcher, direct, leapmuxv1connect.WorkerArtifactServicePublishArtifactProcedure,
		&leapmuxv1.PublishArtifactRequest{RequestId: "direct-md-1", SourcePath: mdPath, WorkingDir: dir}, &mdRetry)
	assert.True(t, proto.Equal(&mdView, &mdRetry))

	require.NoError(t, os.WriteFile(mdPath, []byte(largeMD+"\nupdated\n"), 0o600))
	bytesConflict := callArtifactRPC(t, dispatcher, direct, leapmuxv1connect.WorkerArtifactServicePublishArtifactProcedure,
		&leapmuxv1.PublishArtifactRequest{RequestId: "direct-md-1", SourcePath: mdPath, WorkingDir: dir}, nil)
	require.Len(t, bytesConflict.errors, 1)
	assert.EqualValues(t, codes.AlreadyExists, bytesConflict.errors[0].code)

	otherPath := filepath.Join(dir, "other.md")
	require.NoError(t, os.WriteFile(otherPath, []byte(largeMD), 0o600))
	pathConflict := callArtifactRPC(t, dispatcher, direct, leapmuxv1connect.WorkerArtifactServicePublishArtifactProcedure,
		&leapmuxv1.PublishArtifactRequest{RequestId: "direct-md-1", SourcePath: otherPath, WorkingDir: dir}, nil)
	require.Len(t, pathConflict.errors, 1)
	assert.EqualValues(t, codes.AlreadyExists, pathConflict.errors[0].code)

	// Relative path, traversal, directory, missing file, unreadable file, oversize file, empty file, and FIFO fail cleanly.
	oversizePath := filepath.Join(dir, "oversize.bin")
	require.NoError(t, os.WriteFile(oversizePath, make([]byte, contracts.MaxArtifactSourceBytes+1), 0o600))
	emptyPath := filepath.Join(dir, "empty.md")
	require.NoError(t, os.WriteFile(emptyPath, nil, 0o600))

	for _, tc := range []struct {
		name    string
		path    string
		code    codes.Code
		message string
	}{
		{"relative", "relative/plan.md", codes.InvalidArgument, "valid absolute path"},
		{"traversal", dir + "/../plan.md", codes.InvalidArgument, "valid absolute path"},
		{"directory", dir, codes.InvalidArgument, "must be a regular file"},
		{"missing", filepath.Join(dir, "missing.md"), codes.NotFound, ""},
		{"oversize", oversizePath, codes.InvalidArgument, fmt.Sprintf("exceeds the size limit of %d bytes", contracts.MaxArtifactSourceBytes)},
		{"empty", emptyPath, codes.InvalidArgument, "is empty"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			res := callArtifactRPC(t, dispatcher, direct, leapmuxv1connect.WorkerArtifactServicePublishArtifactProcedure,
				&leapmuxv1.PublishArtifactRequest{RequestId: "bad-" + tc.name, SourcePath: tc.path}, nil)
			require.Len(t, res.errors, 1)
			assert.EqualValues(t, tc.code, res.errors[0].code)
			assert.Contains(t, res.errors[0].message, tc.message)
		})
	}

	testArtifactSourcePathPlatformGuards(t, dispatcher, direct, dir)
}

func TestArtifactLibraryDirectAndTerminalIdempotencyAndRevisions(t *testing.T) {
	t.Parallel()
	svc, dispatcher, _, _ := artifactPublicationFixture(t)
	direct := artifactTestCaller(t, svc)
	dir := t.TempDir()
	seedArtifactTerminal(t, svc, "term-1", dir)
	seedArtifactTerminal(t, svc, "term-2", dir)
	term1 := terminalArtifactCaller(t, svc, "term-1", "term-launch-1")
	term2 := terminalArtifactCaller(t, svc, "term-2", "term-launch-2")

	// Terminal publish + idempotent retry + digest conflict.
	req := &leapmuxv1.PublishArtifactRequest{
		RequestId: "term-pub-1",
		Kind:      leapmuxv1.ArtifactKind_ARTIFACT_KIND_SVG,
		Title:     "Topology",
		Source:    []byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 10 10"/>`),
	}
	var first leapmuxv1.ArtifactRevisionView
	callArtifactRPC(t, dispatcher, term1, leapmuxv1connect.WorkerArtifactServicePublishArtifactProcedure, req, &first)
	assert.True(t, first.GetSource().GetLibrary())
	assert.Nil(t, first.GetOrigin())

	var retry leapmuxv1.ArtifactRevisionView
	callArtifactRPC(t, dispatcher, term1, leapmuxv1connect.WorkerArtifactServicePublishArtifactProcedure, req, &retry)
	assert.True(t, proto.Equal(&first, &retry))

	conflictReq := proto.CloneOf(req)
	conflictReq.Title = "Different title"
	conflict := callArtifactRPC(t, dispatcher, term1, leapmuxv1connect.WorkerArtifactServicePublishArtifactProcedure, conflictReq, nil)
	require.Len(t, conflict.errors, 1)
	assert.EqualValues(t, codes.AlreadyExists, conflict.errors[0].code)

	// Same-terminal revise appends ordinal 2.
	var second leapmuxv1.ArtifactRevisionView
	callArtifactRPC(t, dispatcher, term1, leapmuxv1connect.WorkerArtifactServicePublishArtifactProcedure,
		&leapmuxv1.PublishArtifactRequest{
			RequestId: "term-pub-2",
			Base:      testArtifactAddress(&first),
			Title:     "Topology v2",
			Source:    []byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 20 20"/>`),
		}, &second)
	assert.Equal(t, first.GetRevision().GetRef().GetArtifactId(), second.GetRevision().GetRef().GetArtifactId())
	assert.EqualValues(t, 2, second.GetRevision().GetOrdinal())

	// An explicit fork creates a derived family (ordinal 1, derived_from_revision_id = v2).
	var derived leapmuxv1.ArtifactRevisionView
	callArtifactRPC(t, dispatcher, term2, leapmuxv1connect.WorkerArtifactServicePublishArtifactProcedure,
		&leapmuxv1.PublishArtifactRequest{
			RequestId: "term2-derive-1",
			Fork:      true,
			Base:      testArtifactAddress(&second),
			Title:     "Topology fork",
			Source:    []byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 30 30"/>`),
		}, &derived)
	assert.NotEqual(t, second.GetRevision().GetRef().GetArtifactId(), derived.GetRevision().GetRef().GetArtifactId())
	assert.EqualValues(t, 1, derived.GetRevision().GetOrdinal())
	assert.Equal(t, second.GetRevision().GetRef().GetRevisionId(), derived.GetRevision().GetDerivedFromRevisionId())

	// Direct-user revise on hidden terminal family auto-unhides, appends v3, and sets retained_in_library = 1.
	callArtifactRPC(t, dispatcher, direct, leapmuxv1connect.WorkerArtifactServiceHideArtifactProcedure,
		&leapmuxv1.HideArtifactRequest{ArtifactId: second.GetRevision().GetRef().GetArtifactId()}, &leapmuxv1.HideArtifactResponse{})

	// Stale base (v1) -> Aborted; kind mismatch -> InvalidArgument.
	stale := callArtifactRPC(t, dispatcher, direct, leapmuxv1connect.WorkerArtifactServicePublishArtifactProcedure,
		&leapmuxv1.PublishArtifactRequest{
			RequestId: "direct-stale",
			Base:      testArtifactAddress(&first),
			Title:     "Stale",
			Source:    []byte(`<svg xmlns="http://www.w3.org/2000/svg"/>`),
		}, nil)
	require.Len(t, stale.errors, 1)
	assert.EqualValues(t, codes.Aborted, stale.errors[0].code)

	mismatch := callArtifactRPC(t, dispatcher, direct, leapmuxv1connect.WorkerArtifactServicePublishArtifactProcedure,
		&leapmuxv1.PublishArtifactRequest{
			RequestId: "direct-mismatch",
			Kind:      leapmuxv1.ArtifactKind_ARTIFACT_KIND_MARKDOWN,
			Base:      testArtifactAddress(&second),
			Title:     "Wrong kind",
			Source:    []byte("# Wrong"),
		}, nil)
	require.Len(t, mismatch.errors, 1)
	assert.EqualValues(t, codes.InvalidArgument, mismatch.errors[0].code)

	var third leapmuxv1.ArtifactRevisionView
	callArtifactRPC(t, dispatcher, direct, leapmuxv1connect.WorkerArtifactServicePublishArtifactProcedure,
		&leapmuxv1.PublishArtifactRequest{
			RequestId: "direct-v3",
			Base:      testArtifactAddress(&second),
			Title:     "Topology v3",
			Source:    []byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 40 40"/>`),
		}, &third)
	assert.Equal(t, second.GetRevision().GetRef().GetArtifactId(), third.GetRevision().GetRef().GetArtifactId())
	assert.EqualValues(t, 3, third.GetRevision().GetOrdinal())

	fam, err := svc.Queries.GetArtifactFamilyOwner(t.Context(), db.GetArtifactFamilyOwnerParams{
		OwnerUserID: direct.UserID.String(), ID: third.GetRevision().GetRef().GetArtifactId(),
	})
	require.NoError(t, err)
	assert.EqualValues(t, 1, fam.RetainedInLibrary)
	assert.False(t, fam.HiddenFromLibraryAt.Valid, "revising a hidden family must clear hidden_from_library_at")

	// Direct-user idempotent retry replays exact library view.
	var directRetry leapmuxv1.ArtifactRevisionView
	callArtifactRPC(t, dispatcher, direct, leapmuxv1connect.WorkerArtifactServicePublishArtifactProcedure,
		&leapmuxv1.PublishArtifactRequest{
			RequestId: "direct-v3",
			Base:      testArtifactAddress(&second),
			Title:     "Topology v3",
			Source:    []byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 40 40"/>`),
		}, &directRetry)
	assert.True(t, proto.Equal(&third, &directRetry))

	// Without a fork, another terminal continues the same family.
	var fourth leapmuxv1.ArtifactRevisionView
	callArtifactRPC(t, dispatcher, term2, leapmuxv1connect.WorkerArtifactServicePublishArtifactProcedure,
		&leapmuxv1.PublishArtifactRequest{
			RequestId: "term2-v4",
			Base:      testArtifactAddress(&third),
			Title:     "Topology v4",
			Source:    []byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 50 50"/>`),
		}, &fourth)
	assert.Equal(t, third.GetRevision().GetRef().GetArtifactId(), fourth.GetRevision().GetRef().GetArtifactId())
	assert.EqualValues(t, 4, fourth.GetRevision().GetOrdinal())
	assert.Equal(t, "term-2", fourth.GetRevision().GetAuthorTerminalId())
}

func TestArtifactLibraryMultiAgentTerminalScopeAndArchiveBoundaries(t *testing.T) {
	t.Parallel()
	svc, dispatcher, agent1, _ := artifactPublicationFixture(t)
	direct := artifactTestCaller(t, svc)

	// Seed a second active agent and a workspace terminal.
	seedArtifactAgent(t, svc, "agent-2")
	sink2 := newTestRootOutputSink(t, svc.Output, "agent-2", leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX)
	sink2.UpdateSessionID("sess-2")
	sink2.SetTurnState(agent.TurnState{Active: true, TurnSequence: 1}, 1)
	require.True(t, svc.agentCleanups.registerResource("agent-2", controlIPCResource{launchID: "launch-2"}))
	agent2 := channel.LocalIPCCaller(svc.RegisteredBy())
	agent2.SourceTabID = "agent-2"
	agent2.SourceTabType = leapmuxv1.TabType_TAB_TYPE_AGENT
	agent2.ControlLaunchID = "launch-2"

	seedArtifactTerminal(t, svc, "term-1", "/work/t1")
	term1 := terminalArtifactCaller(t, svc, "term-1", "term-launch-1")

	// Publish from agent1 and term1.
	var a1View leapmuxv1.ArtifactRevisionView
	callArtifactRPC(t, dispatcher, agent1, leapmuxv1connect.WorkerArtifactServicePublishArtifactProcedure,
		&leapmuxv1.PublishArtifactRequest{
			RequestId: "a1-doc", Kind: leapmuxv1.ArtifactKind_ARTIFACT_KIND_MARKDOWN,
			Title: "Agent 1 Spec", Source: []byte("# Spec\n\nv1"),
		}, &a1View)

	var t1View leapmuxv1.ArtifactRevisionView
	callArtifactRPC(t, dispatcher, term1, leapmuxv1connect.WorkerArtifactServicePublishArtifactProcedure,
		&leapmuxv1.PublishArtifactRequest{
			RequestId: "t1-doc", Kind: leapmuxv1.ArtifactKind_ARTIFACT_KIND_MARKDOWN,
			Title: "Terminal Spec", Source: []byte("# Term\n\nv1"),
		}, &t1View)

	// Sibling agent2 lists artifacts, reads revisions with empty revision_id + library:true, reads bytes, and cross-agent revises.
	var listed leapmuxv1.ListArtifactsResponse
	callArtifactRPC(t, dispatcher, agent2, leapmuxv1connect.WorkerArtifactServiceListArtifactsProcedure,
		&leapmuxv1.ListArtifactsRequest{}, &listed)
	assert.Len(t, listed.GetEntries(), 2)

	var revs leapmuxv1.ListArtifactRevisionsResponse
	callArtifactRPC(t, dispatcher, agent2, leapmuxv1connect.WorkerArtifactServiceListArtifactRevisionsProcedure,
		&leapmuxv1.ListArtifactRevisionsRequest{
			Address: &leapmuxv1.ArtifactAddress{
				Ref:    &leapmuxv1.ArtifactRef{ArtifactId: a1View.GetRevision().GetRef().GetArtifactId()},
				Source: artifactLibrarySource(),
			},
		}, &revs)
	require.Len(t, revs.GetRevisions(), 1)
	assert.Equal(t, a1View.GetOrigin().GetMessageId(), revs.GetRevisions()[0].GetOrigin().GetMessageId())

	// ArtifactSource_Library{Library: false} must be denied.
	falseLib := callArtifactRPC(t, dispatcher, agent2, leapmuxv1connect.WorkerArtifactServiceGetArtifactProcedure,
		&leapmuxv1.GetArtifactRequest{
			Address: &leapmuxv1.ArtifactAddress{
				Ref:    a1View.GetRevision().GetRef(),
				Source: &leapmuxv1.ArtifactSource{Reference: &leapmuxv1.ArtifactSource_Library{Library: false}},
			},
			Representation: leapmuxv1.ArtifactRepresentation_ARTIFACT_REPRESENTATION_SOURCE,
		}, nil)
	require.Len(t, falseLib.errors, 1)
	assert.EqualValues(t, codes.PermissionDenied, falseLib.errors[0].code)

	// Agent 2 revises the artifact of agent 1 in place.
	var a2Revised leapmuxv1.ArtifactRevisionView
	callArtifactRPC(t, dispatcher, agent2, leapmuxv1connect.WorkerArtifactServicePublishArtifactProcedure,
		&leapmuxv1.PublishArtifactRequest{
			RequestId: "a2-revise",
			Base: &leapmuxv1.ArtifactAddress{
				Ref:    a1View.GetRevision().GetRef(),
				Source: artifactLibrarySource(),
			},
			Title:  "Agent 2 Update",
			Source: []byte("# Spec\n\nv2"),
		}, &a2Revised)
	assert.Equal(t, a1View.GetRevision().GetRef().GetArtifactId(), a2Revised.GetRevision().GetRef().GetArtifactId())
	assert.EqualValues(t, 2, a2Revised.GetRevision().GetOrdinal())

	// Delete the closed terminal row (simulating 7-day closed-tab purge): retained terminal artifact stays readable!
	_, err := svc.DB.ExecContext(t.Context(), "DELETE FROM terminals WHERE id = 'term-1'")
	require.NoError(t, err)
	var afterPurge leapmuxv1.GetArtifactResponse
	callArtifactRPC(t, dispatcher, agent2, leapmuxv1connect.WorkerArtifactServiceGetArtifactProcedure,
		&leapmuxv1.GetArtifactRequest{
			Address:        testArtifactAddress(&t1View),
			Representation: leapmuxv1.ArtifactRepresentation_ARTIFACT_REPRESENTATION_SOURCE,
		}, &afterPurge)
	assert.Equal(t, "# Term\n\nv1", string(afterPurge.GetChunk()))

	// Archiving agent1 denies local-control agent2 the revision that agent1 wrote,
	// although agent2 still contributes to the family. The owner can still read it.
	_, err = svc.DB.ExecContext(t.Context(), "UPDATE agents SET workspace_archived = 1 WHERE id = ?", agent1.SourceTabID)
	require.NoError(t, err)
	a1LibAddr := &leapmuxv1.ArtifactAddress{
		Ref:    a1View.GetRevision().GetRef(),
		Source: artifactLibrarySource(),
	}
	deniedAuthorArchived := callArtifactRPC(t, dispatcher, agent2, leapmuxv1connect.WorkerArtifactServiceGetArtifactProcedure,
		&leapmuxv1.GetArtifactRequest{
			Address:        a1LibAddr,
			Representation: leapmuxv1.ArtifactRepresentation_ARTIFACT_REPRESENTATION_SOURCE,
		}, nil)
	require.Len(t, deniedAuthorArchived.errors, 1)
	assert.EqualValues(t, codes.PermissionDenied, deniedAuthorArchived.errors[0].code)
	assert.Equal(t, []byte("# Spec\n\nv1"), readArtifactTestSource(t, dispatcher, direct, a1LibAddr).GetChunk())

	// Archiving caller agent2 denies local-control calls even before cleanup retirement.
	_, err = svc.DB.ExecContext(t.Context(), "UPDATE agents SET workspace_archived = 1 WHERE id = 'agent-2'")
	require.NoError(t, err)
	deniedCallerArchived := callArtifactRPC(t, dispatcher, agent2, leapmuxv1connect.WorkerArtifactServiceListArtifactsProcedure,
		&leapmuxv1.ListArtifactsRequest{}, nil)
	require.Len(t, deniedCallerArchived.errors, 1)
	assert.EqualValues(t, codes.PermissionDenied, deniedCallerArchived.errors[0].code)

	// Invalid SourceTabType (TAB_TYPE_FILE / TAB_TYPE_ARTIFACTS), closed/archived terminals, and mismatched launch IDs are denied.
	termDir := t.TempDir()
	seedArtifactTerminal(t, svc, "term-closed", termDir)
	termClosed := terminalArtifactCaller(t, svc, "term-closed", "term-closed-launch")
	_, err = svc.DB.ExecContext(t.Context(), "UPDATE terminals SET closed_at = datetime('now') WHERE id = 'term-closed'")
	require.NoError(t, err)
	deniedClosedTerm := callArtifactRPC(t, dispatcher, termClosed, leapmuxv1connect.WorkerArtifactServicePublishArtifactProcedure,
		&leapmuxv1.PublishArtifactRequest{RequestId: "closed-term-pub", Kind: leapmuxv1.ArtifactKind_ARTIFACT_KIND_MARKDOWN, Source: []byte("# Closed")}, nil)
	require.Len(t, deniedClosedTerm.errors, 1)
	assert.EqualValues(t, codes.PermissionDenied, deniedClosedTerm.errors[0].code)

	seedArtifactTerminal(t, svc, "term-archived", termDir)
	termArchived := terminalArtifactCaller(t, svc, "term-archived", "term-archived-launch")
	_, err = svc.DB.ExecContext(t.Context(), "UPDATE terminals SET workspace_archived = 1 WHERE id = 'term-archived'")
	require.NoError(t, err)
	deniedArchivedTerm := callArtifactRPC(t, dispatcher, termArchived, leapmuxv1connect.WorkerArtifactServicePublishArtifactProcedure,
		&leapmuxv1.PublishArtifactRequest{RequestId: "archived-term-pub", Kind: leapmuxv1.ArtifactKind_ARTIFACT_KIND_MARKDOWN, Source: []byte("# Archived")}, nil)
	require.Len(t, deniedArchivedTerm.errors, 1)
	assert.EqualValues(t, codes.PermissionDenied, deniedArchivedTerm.errors[0].code)

	seedArtifactTerminal(t, svc, "term-mismatch", termDir)
	termMismatch := terminalArtifactCaller(t, svc, "term-mismatch", "term-real-launch")
	termMismatch.ControlLaunchID = "term-wrong-launch"
	deniedMismatchTerm := callArtifactRPC(t, dispatcher, termMismatch, leapmuxv1connect.WorkerArtifactServicePublishArtifactProcedure,
		&leapmuxv1.PublishArtifactRequest{RequestId: "mismatch-term-pub", Kind: leapmuxv1.ArtifactKind_ARTIFACT_KIND_MARKDOWN, Source: []byte("# Mismatch")}, nil)
	require.Len(t, deniedMismatchTerm.errors, 1)
	assert.EqualValues(t, codes.PermissionDenied, deniedMismatchTerm.errors[0].code)

	for _, badType := range []leapmuxv1.TabType{leapmuxv1.TabType_TAB_TYPE_FILE, leapmuxv1.TabType_TAB_TYPE_ARTIFACTS} {
		bad := agent1
		bad.SourceTabType = badType
		res := callArtifactRPC(t, dispatcher, bad, leapmuxv1connect.WorkerArtifactServiceListArtifactsProcedure,
			&leapmuxv1.ListArtifactsRequest{}, nil)
		require.Len(t, res.errors, 1)
		assert.EqualValues(t, codes.PermissionDenied, res.errors[0].code)
	}

	// Same-owner missing ID returns NotFound; cross-user returns PermissionDenied.
	missing := callArtifactRPC(t, dispatcher, direct, leapmuxv1connect.WorkerArtifactServiceGetArtifactProcedure,
		&leapmuxv1.GetArtifactRequest{
			Address: &leapmuxv1.ArtifactAddress{
				Ref:    &leapmuxv1.ArtifactRef{ArtifactId: "no-such-art", RevisionId: "no-such-rev"},
				Source: artifactLibrarySource(),
			},
			Representation: leapmuxv1.ArtifactRepresentation_ARTIFACT_REPRESENTATION_SOURCE,
		}, nil)
	require.Len(t, missing.errors, 1)
	assert.EqualValues(t, codes.NotFound, missing.errors[0].code)

	foreign := direct
	foreign.UserID = userid.MustNew("other-owner")
	foreignMissing := callArtifactRPC(t, dispatcher, foreign, leapmuxv1connect.WorkerArtifactServiceGetArtifactProcedure,
		&leapmuxv1.GetArtifactRequest{
			Address: &leapmuxv1.ArtifactAddress{
				Ref:    &leapmuxv1.ArtifactRef{ArtifactId: "no-such-art", RevisionId: "no-such-rev"},
				Source: artifactLibrarySource(),
			},
			Representation: leapmuxv1.ArtifactRepresentation_ARTIFACT_REPRESENTATION_SOURCE,
		}, nil)
	require.Len(t, foreignMissing.errors, 1)
	assert.EqualValues(t, codes.PermissionDenied, foreignMissing.errors[0].code)
}

func TestArtifactLibraryHideUnhideLinkDiscoveryAndBudget(t *testing.T) {
	t.Parallel()
	svc, dispatcher, agentCaller, _ := artifactPublicationFixture(t)
	direct := artifactTestCaller(t, svc)

	// Subscribe to private events to verify ArtifactRevisionsChanged emissions.
	eventCh := make(chan string, 16)
	subReady := make(chan struct{})
	subCtx, cancelSub := context.WithCancel(t.Context())
	subDone := make(chan struct{})
	go func() {
		defer close(subDone)
		_ = svc.PrivateEvents.SnapshotAndSubscribe(subCtx, direct.UserID,
			PrivateSubscribeOptions{
				Visible: func(*leapmuxv1.WorkerPrivateEvent) bool { return true },
			},
			func(context.Context, userid.UserID) (PrivateSnapshotResult, error) {
				close(subReady)
				return PrivateSnapshotResult{}, nil
			},
			func(_ context.Context, evt *leapmuxv1.WorkerPrivateEvent) error {
				if changed := evt.GetCommand().GetArtifactRevisionsChanged(); changed != nil {
					// A command without an ID must fail the next expectation, because a
					// client reads it as a change of every artifact.
					if len(changed.GetArtifactIds()) == 0 {
						eventCh <- ""
					}
					for _, artifactID := range changed.GetArtifactIds() {
						eventCh <- artifactID
					}
				}
				return nil
			})
	}()
	<-subReady
	t.Cleanup(func() {
		cancelSub()
		<-subDone
	})
	expectEventID := func(want string) {
		t.Helper()
		select {
		case got := <-eventCh:
			assert.Equal(t, want, got)
		case <-time.After(5 * time.Second):
			t.Fatalf("timed out waiting for ArtifactRevisionsChanged(%q)", want)
		}
	}

	// Publish a direct-user artifact (AuthorAgentID == "").
	var libView leapmuxv1.ArtifactRevisionView
	callArtifactRPC(t, dispatcher, direct, leapmuxv1connect.WorkerArtifactServicePublishArtifactProcedure,
		&leapmuxv1.PublishArtifactRequest{
			RequestId: "lib-csv-1", Kind: leapmuxv1.ArtifactKind_ARTIFACT_KIND_CSV,
			Title: "Metrics", Source: []byte("a,b\n1,2\n"),
		}, &libView)
	libID := libView.GetRevision().GetRef().GetArtifactId()
	expectEventID(libID)

	// Hide from library via direct owner -> emits ArtifactRevisionsChanged, disappears from default list, stays readable.
	callArtifactRPC(t, dispatcher, direct, leapmuxv1connect.WorkerArtifactServiceHideArtifactProcedure,
		&leapmuxv1.HideArtifactRequest{ArtifactId: libID}, &leapmuxv1.HideArtifactResponse{})
	expectEventID(libID)

	var afterHide leapmuxv1.ListArtifactsResponse
	callArtifactRPC(t, dispatcher, direct, leapmuxv1connect.WorkerArtifactServiceListArtifactsProcedure,
		&leapmuxv1.ListArtifactsRequest{}, &afterHide)
	assert.Empty(t, afterHide.GetEntries())

	// RegisterTabPayload accepts ArtifactSource_Library and maps missing revision to NotFound.
	pin := pinArtifactForTest(t, svc, dispatcher, direct, "lib-viewer-tab", testArtifactAddress(&libView))
	assert.Equal(t, []byte("a,b\n1,2\n"), readArtifactTestSource(t, dispatcher, direct, pin).GetChunk())

	// Message-backed artifact hidden from library remains readable via its original message_id source.
	var msgView leapmuxv1.ArtifactRevisionView
	callArtifactRPC(t, dispatcher, agentCaller, leapmuxv1connect.WorkerArtifactServicePublishArtifactProcedure,
		&leapmuxv1.PublishArtifactRequest{
			RequestId: "msg-hide-1", Kind: leapmuxv1.ArtifactKind_ARTIFACT_KIND_MARKDOWN,
			Title: "Hidden Message Doc", Source: []byte("# Still readable"),
		}, &msgView)
	msgArtID := msgView.GetRevision().GetRef().GetArtifactId()
	expectEventID(msgArtID)
	callArtifactRPC(t, dispatcher, direct, leapmuxv1connect.WorkerArtifactServiceHideArtifactProcedure,
		&leapmuxv1.HideArtifactRequest{ArtifactId: msgArtID}, &leapmuxv1.HideArtifactResponse{})
	expectEventID(msgArtID)
	require.NotEmpty(t, msgView.GetSource().GetMessageId())
	assert.Equal(t, []byte("# Still readable"), readArtifactTestSource(t, dispatcher, direct, testArtifactAddress(&msgView)).GetChunk())

	missingPin := callArtifactRPC(t, dispatcher, direct, leapmuxv1connect.WorkerPrivateServiceRegisterTabPayloadProcedure,
		artifactViewerTestRequest("missing-lib-tab", &leapmuxv1.ArtifactAddress{
			Ref:    &leapmuxv1.ArtifactRef{ArtifactId: "no-such", RevisionId: "no-such"},
			Source: artifactLibrarySource(),
		}), nil)
	require.Len(t, missingPin.errors, 1)
	assert.EqualValues(t, codes.NotFound, missingPin.errors[0].code)

	// Read-only caller and cross-user denied on HideArtifact/UnhideArtifact; same-owner missing ID -> NotFound.
	readOnly := direct
	readOnly.Scopes = authscope.MustNew(leapmuxv1.Scope_SCOPE_ARTIFACT_READ)
	for _, proc := range []string{
		leapmuxv1connect.WorkerArtifactServiceHideArtifactProcedure,
		leapmuxv1connect.WorkerArtifactServiceUnhideArtifactProcedure,
	} {
		var req proto.Message = &leapmuxv1.HideArtifactRequest{ArtifactId: libID}
		if proc == leapmuxv1connect.WorkerArtifactServiceUnhideArtifactProcedure {
			req = &leapmuxv1.UnhideArtifactRequest{ArtifactId: libID}
		}
		deniedRO := callArtifactRPC(t, dispatcher, readOnly, proc, req, nil)
		require.Len(t, deniedRO.errors, 1)
		assert.EqualValues(t, codes.PermissionDenied, deniedRO.errors[0].code)

		foreign := direct
		foreign.UserID = userid.MustNew("other-user")
		deniedForeign := callArtifactRPC(t, dispatcher, foreign, proc, req, nil)
		require.Len(t, deniedForeign.errors, 1)
		assert.EqualValues(t, codes.PermissionDenied, deniedForeign.errors[0].code)
	}

	missingHide := callArtifactRPC(t, dispatcher, direct, leapmuxv1connect.WorkerArtifactServiceHideArtifactProcedure,
		&leapmuxv1.HideArtifactRequest{ArtifactId: "absent"}, nil)
	require.Len(t, missingHide.errors, 1)
	assert.EqualValues(t, codes.NotFound, missingHide.errors[0].code)
	missingUnhide := callArtifactRPC(t, dispatcher, direct, leapmuxv1connect.WorkerArtifactServiceUnhideArtifactProcedure,
		&leapmuxv1.UnhideArtifactRequest{ArtifactId: "absent"}, nil)
	require.Len(t, missingUnhide.errors, 1)
	assert.EqualValues(t, codes.NotFound, missingUnhide.errors[0].code)

	// Active local-control caller can unhide and hide.
	callArtifactRPC(t, dispatcher, agentCaller, leapmuxv1connect.WorkerArtifactServiceUnhideArtifactProcedure,
		&leapmuxv1.UnhideArtifactRequest{ArtifactId: libID}, &leapmuxv1.UnhideArtifactResponse{})
	expectEventID(libID)
	callArtifactRPC(t, dispatcher, agentCaller, leapmuxv1connect.WorkerArtifactServiceHideArtifactProcedure,
		&leapmuxv1.HideArtifactRequest{ArtifactId: libID}, &leapmuxv1.HideArtifactResponse{})
	expectEventID(libID)

	// DiscoverArtifacts emits PublishArtifactRevisionsChanged and records working_dir.
	agentDir := t.TempDir()
	_, err := svc.DB.ExecContext(t.Context(), "UPDATE agents SET working_dir = ? WHERE id = ?", agentDir, agentCaller.SourceTabID)
	require.NoError(t, err)
	msgRow := seedArtifactMessage(t, svc, agentCaller.SourceTabID, "disc-msg")
	var discResp leapmuxv1.DiscoverArtifactsResponse
	callArtifactRPC(t, dispatcher, direct, leapmuxv1connect.WorkerArtifactServiceDiscoverArtifactsProcedure,
		discoverArtifactRequest(msgRow, testDiscoveryCSV("md:v1:0:0:20", "a,b\n3,4\n")), &discResp)
	candView := discResp.GetBlocks()[0].GetView()
	require.NotNil(t, candView)
	candID := candView.GetRevision().GetRef().GetArtifactId()
	expectEventID(candID)
	// The same request creates nothing the second time and emits nothing. The event of
	// the link below is therefore the next one.
	var repeated leapmuxv1.DiscoverArtifactsResponse
	callArtifactRPC(t, dispatcher, direct, leapmuxv1connect.WorkerArtifactServiceDiscoverArtifactsProcedure,
		discoverArtifactRequest(msgRow, testDiscoveryCSV("md:v1:0:0:20", "a,b\n3,4\n")), &repeated)
	assert.Equal(t, candID, repeated.GetBlocks()[0].GetView().GetRevision().GetRef().GetArtifactId())
	candFam, err := svc.Queries.GetArtifactFamilyOwner(t.Context(), db.GetArtifactFamilyOwnerParams{
		OwnerUserID: direct.UserID.String(), ID: candID,
	})
	require.NoError(t, err)
	assert.Equal(t, pathutil.CanonicalizeAbsent(agentDir), candFam.WorkingDir)

	// LinkArtifactRevision onto hidden AuthorAgentID == "" family appends v2 in place (no fork) and auto-unhides!
	var linked leapmuxv1.ArtifactRevisionView
	callArtifactRPC(t, dispatcher, direct, leapmuxv1connect.WorkerArtifactServiceLinkArtifactRevisionProcedure,
		&leapmuxv1.LinkArtifactRevisionRequest{
			Base:               testArtifactAddress(&libView),
			Candidate:          candView.GetRevision().GetRef(),
			CandidateMessageId: msgRow.ID,
		}, &linked)
	assert.Equal(t, libID, linked.GetRevision().GetRef().GetArtifactId(), "linking onto a direct/library family must append in place without forking")
	expectEventID(libID)
	assert.EqualValues(t, 2, linked.GetRevision().GetOrdinal())
	famAfterLink, err := svc.Queries.GetArtifactFamilyOwner(t.Context(), db.GetArtifactFamilyOwnerParams{
		OwnerUserID: direct.UserID.String(), ID: libID,
	})
	require.NoError(t, err)
	assert.False(t, famAfterLink.HiddenFromLibraryAt.Valid)

	// Malformed cursor returns InvalidArgument.
	badCursor := callArtifactRPC(t, dispatcher, direct, leapmuxv1connect.WorkerArtifactServiceListArtifactsProcedure,
		&leapmuxv1.ListArtifactsRequest{Cursor: "!!!not-valid-base64"}, nil)
	require.Len(t, badCursor.errors, 1)
	assert.EqualValues(t, codes.InvalidArgument, badCursor.errors[0].code)

	// Budget-capped pagination emits next_cursor and walks every family cleanly.
	// Size the cap from the first family's actual wire length plus the 256-byte
	// cursor reserve so long t.TempDir() WorkingDir paths still fit one family
	// while excluding the second.
	var fullList leapmuxv1.ListArtifactsResponse
	callArtifactRPC(t, dispatcher, direct, leapmuxv1connect.WorkerArtifactServiceListArtifactsProcedure,
		&leapmuxv1.ListArtifactsRequest{Limit: 10}, &fullList)
	require.Len(t, fullList.GetEntries(), 2)
	singleFamilyBudget := proto.Size(&leapmuxv1.ListArtifactsResponse{
		Entries: fullList.GetEntries()[:1],
	}) + 256
	payload, err := proto.Marshal(&leapmuxv1.ListArtifactsRequest{Limit: 10})
	require.NoError(t, err)
	writer := newTestWriter()
	dispatcher.DispatchWith(t.Context(), direct, &leapmuxv1.InnerRpcRequest{
		Method: leapmuxv1connect.WorkerArtifactServiceListArtifactsProcedure, Payload: payload,
	}, &budgetWriter{ResponseWriter: writer, budget: singleFamilyBudget})
	require.Empty(t, writer.rejections())
	require.Len(t, writer.responses, 1)
	var page1 leapmuxv1.ListArtifactsResponse
	require.NoError(t, proto.Unmarshal(writer.responses[0].GetPayload(), &page1))
	require.Len(t, page1.GetEntries(), 1)
	require.NotEmpty(t, page1.GetNextCursor())

	var page2 leapmuxv1.ListArtifactsResponse
	callArtifactRPC(t, dispatcher, direct, leapmuxv1connect.WorkerArtifactServiceListArtifactsProcedure,
		&leapmuxv1.ListArtifactsRequest{Cursor: page1.GetNextCursor()}, &page2)
	require.Len(t, page2.GetEntries(), 1)
	assert.NotEqual(t, page1.GetEntries()[0].GetArtifact().GetLatest().GetRevision().GetRef().GetArtifactId(),
		page2.GetEntries()[0].GetArtifact().GetLatest().GetRevision().GetRef().GetArtifactId())
}

func TestArtifactLibraryHideAndUnhideRespectsArchiveBoundaries(t *testing.T) {
	t.Parallel()
	svc, dispatcher, agent1, _ := artifactPublicationFixture(t)
	seedArtifactAgent(t, svc, "agent-2")
	require.True(t, svc.agentCleanups.registerResource("agent-2", controlIPCResource{launchID: "launch-2"}))
	agent2 := channel.LocalIPCCaller(svc.RegisteredBy())
	agent2.SourceTabID = "agent-2"
	agent2.SourceTabType = leapmuxv1.TabType_TAB_TYPE_AGENT
	agent2.ControlLaunchID = "launch-2"

	var a1View leapmuxv1.ArtifactRevisionView
	callArtifactRPC(t, dispatcher, agent1, leapmuxv1connect.WorkerArtifactServicePublishArtifactProcedure,
		&leapmuxv1.PublishArtifactRequest{
			RequestId: "arch-a1", Kind: leapmuxv1.ArtifactKind_ARTIFACT_KIND_MARKDOWN,
			Title: "Archived Author Doc", Source: []byte("# Doc"),
		}, &a1View)
	artID := a1View.GetRevision().GetRef().GetArtifactId()

	// Archiving author agent1 denies local-control agent2 from hiding or unhiding agent1's family.
	_, err := svc.DB.ExecContext(t.Context(), "UPDATE agents SET workspace_archived = 1 WHERE id = ?", agent1.SourceTabID)
	require.NoError(t, err)
	deniedHide := callArtifactRPC(t, dispatcher, agent2, leapmuxv1connect.WorkerArtifactServiceHideArtifactProcedure,
		&leapmuxv1.HideArtifactRequest{ArtifactId: artID}, nil)
	require.Len(t, deniedHide.errors, 1)
	assert.EqualValues(t, codes.PermissionDenied, deniedHide.errors[0].code)
	deniedUnhide := callArtifactRPC(t, dispatcher, agent2, leapmuxv1connect.WorkerArtifactServiceUnhideArtifactProcedure,
		&leapmuxv1.UnhideArtifactRequest{ArtifactId: artID}, nil)
	require.Len(t, deniedUnhide.errors, 1)
	assert.EqualValues(t, codes.PermissionDenied, deniedUnhide.errors[0].code)

	// Unarchive author, archive caller agent2 -> caller archive also denies Hide/Unhide.
	_, err = svc.DB.ExecContext(t.Context(), "UPDATE agents SET workspace_archived = 0 WHERE id = ?", agent1.SourceTabID)
	require.NoError(t, err)
	_, err = svc.DB.ExecContext(t.Context(), "UPDATE agents SET workspace_archived = 1 WHERE id = 'agent-2'")
	require.NoError(t, err)
	deniedCallerHide := callArtifactRPC(t, dispatcher, agent2, leapmuxv1connect.WorkerArtifactServiceHideArtifactProcedure,
		&leapmuxv1.HideArtifactRequest{ArtifactId: artID}, nil)
	require.Len(t, deniedCallerHide.errors, 1)
	assert.EqualValues(t, codes.PermissionDenied, deniedCallerHide.errors[0].code)
	deniedCallerUnhide := callArtifactRPC(t, dispatcher, agent2, leapmuxv1connect.WorkerArtifactServiceUnhideArtifactProcedure,
		&leapmuxv1.UnhideArtifactRequest{ArtifactId: artID}, nil)
	require.Len(t, deniedCallerUnhide.errors, 1)
	assert.EqualValues(t, codes.PermissionDenied, deniedCallerUnhide.errors[0].code)
}

func TestArtifactLibraryInlineSourcePathFileNameAndClosedTabReplay(t *testing.T) {
	t.Parallel()
	svc, dispatcher, _, _ := artifactPublicationFixture(t)
	direct := artifactTestCaller(t, svc)
	dir := t.TempDir()
	blobPath := filepath.Join(dir, "architecture.md")

	// Inline source + sourcePath without explicit fileName populates fileName from basename.
	var v1 leapmuxv1.ArtifactRevisionView
	callArtifactRPC(t, dispatcher, direct, leapmuxv1connect.WorkerArtifactServicePublishArtifactProcedure,
		&leapmuxv1.PublishArtifactRequest{
			RequestId:  "blob-v1",
			Kind:       leapmuxv1.ArtifactKind_ARTIFACT_KIND_MARKDOWN,
			Title:      "Architecture",
			Source:     []byte("# Architecture\n\nv1"),
			SourcePath: blobPath,
		}, &v1)
	assert.Equal(t, "architecture.md", v1.GetRevision().GetFileName())

	// Pin v1 in a viewer tab, publish v2 with base.Source = TabId, then close the viewer tab:
	// an idempotent retry with the same request_id still replays v2 instead of failing NotFound.
	pin := pinArtifactForTest(t, svc, dispatcher, direct, "viewer-tab-replay", testArtifactAddress(&v1))
	var v2 leapmuxv1.ArtifactRevisionView
	callArtifactRPC(t, dispatcher, direct, leapmuxv1connect.WorkerArtifactServicePublishArtifactProcedure,
		&leapmuxv1.PublishArtifactRequest{
			RequestId: "blob-v2",
			Base:      pin,
			Source:    []byte("# Architecture\n\nv2"),
		}, &v2)
	require.EqualValues(t, 2, v2.GetRevision().GetOrdinal())

	require.NoError(t, svc.revokeArtifactViewerLocked(t.Context(), direct.UserID, leapmuxv1.TabType_TAB_TYPE_ARTIFACT, "viewer-tab-replay"))

	var v2Retry leapmuxv1.ArtifactRevisionView
	callArtifactRPC(t, dispatcher, direct, leapmuxv1connect.WorkerArtifactServicePublishArtifactProcedure,
		&leapmuxv1.PublishArtifactRequest{
			RequestId: "blob-v2",
			Base:      pin,
			Source:    []byte("# Architecture\n\nv2"),
		}, &v2Retry)
	assert.True(t, proto.Equal(&v2, &v2Retry))
}

func TestArtifactLibraryUnicodeSearchAndRevisionlessSources(t *testing.T) {
	t.Parallel()
	svc, dispatcher, agentCaller, _ := artifactPublicationFixture(t)
	direct := artifactTestCaller(t, svc)

	var unicodeView leapmuxv1.ArtifactRevisionView
	callArtifactRPC(t, dispatcher, agentCaller, leapmuxv1connect.WorkerArtifactServicePublishArtifactProcedure,
		&leapmuxv1.PublishArtifactRequest{
			RequestId: "unicode-1", Kind: leapmuxv1.ArtifactKind_ARTIFACT_KIND_MARKDOWN,
			Title: "Überblick Résumé", Source: []byte("# Überblick"),
		}, &unicodeView)

	// Unicode query folds non-ASCII uppercase titles cleanly.
	var listResp leapmuxv1.ListArtifactsResponse
	callArtifactRPC(t, dispatcher, direct, leapmuxv1connect.WorkerArtifactServiceListArtifactsProcedure,
		&leapmuxv1.ListArtifactsRequest{Query: "überblick"}, &listResp)
	require.Len(t, listResp.GetEntries(), 1)
	assert.Equal(t, "Überblick Résumé", listResp.GetEntries()[0].GetArtifact().GetLatest().GetRevision().GetTitle())

	// Revision-less ListArtifactRevisions works uniformly across MessageId and TabId sources too.
	var msgRevResp leapmuxv1.ListArtifactRevisionsResponse
	callArtifactRPC(t, dispatcher, direct, leapmuxv1connect.WorkerArtifactServiceListArtifactRevisionsProcedure,
		&leapmuxv1.ListArtifactRevisionsRequest{
			Address: &leapmuxv1.ArtifactAddress{
				Ref:    &leapmuxv1.ArtifactRef{ArtifactId: unicodeView.GetRevision().GetRef().GetArtifactId()},
				Source: unicodeView.GetSource(),
			},
			Limit: 1,
		}, &msgRevResp)
	require.Len(t, msgRevResp.GetRevisions(), 1)
	assert.Equal(t, unicodeView.GetRevision().GetRef().GetRevisionId(), msgRevResp.GetRevisions()[0].GetRevision().GetRef().GetRevisionId())

	pin := pinArtifactForTest(t, svc, dispatcher, direct, "tab-revless", testArtifactAddress(&unicodeView))
	var tabRevResp leapmuxv1.ListArtifactRevisionsResponse
	callArtifactRPC(t, dispatcher, direct, leapmuxv1connect.WorkerArtifactServiceListArtifactRevisionsProcedure,
		&leapmuxv1.ListArtifactRevisionsRequest{
			Address: &leapmuxv1.ArtifactAddress{
				Ref:    &leapmuxv1.ArtifactRef{ArtifactId: unicodeView.GetRevision().GetRef().GetArtifactId()},
				Source: pin.GetSource(),
			},
			Limit: 1,
		}, &tabRevResp)
	require.Len(t, tabRevResp.GetRevisions(), 1)
	assert.Equal(t, unicodeView.GetRevision().GetRef().GetRevisionId(), tabRevResp.GetRevisions()[0].GetRevision().GetRef().GetRevisionId())
}

func TestArtifactsTabCloseRequiresArtifactReadScope(t *testing.T) {
	t.Parallel()
	svc, dispatcher, _, _ := artifactPublicationFixture(t)
	artifactReadOnly := artifactTestCaller(t, svc)
	artifactReadOnly.Scopes = authscope.MustNew(leapmuxv1.Scope_SCOPE_WORKER_READ, leapmuxv1.Scope_SCOPE_ARTIFACT_READ)
	agentReadOnly := artifactTestCaller(t, svc)
	agentReadOnly.Scopes = authscope.MustNew(leapmuxv1.Scope_SCOPE_WORKER_READ, leapmuxv1.Scope_SCOPE_AGENT_READ)
	fileReadOnly := artifactTestCaller(t, svc)
	fileReadOnly.Scopes = authscope.MustNew(leapmuxv1.Scope_SCOPE_WORKER_READ, leapmuxv1.Scope_SCOPE_FILE_READ)

	tabID := "artifacts-lib-scope-tab"
	require.NoError(t, svc.TabPayloads.Register(t.Context(), RegisterTabPayloadParams{
		UserID: svc.RegisteredBy().String(),
		TabID:  tabID,
		Payload: &leapmuxv1.TabPayload{
			Kind: &leapmuxv1.TabPayload_ArtifactLibrary{
				ArtifactLibrary: &leapmuxv1.ArtifactLibraryTabPayload{},
			},
		},
	}))

	// file:read-only and agent:read-only callers cannot close an ARTIFACTS tab:
	// exact kind is PermissionDenied, and disguising it as FILE fails
	// precondition on stored kind mismatch while leaving the payload open.
	for _, caller := range []channel.Caller{fileReadOnly, agentReadOnly} {
		deniedExact := callArtifactRPC(t, dispatcher, caller, leapmuxv1connect.WorkerTabServiceCloseTabProcedure,
			&leapmuxv1.CloseTabRequest{
				Tab: &leapmuxv1.TabIdent{TabId: tabID, TabType: leapmuxv1.TabType_TAB_TYPE_ARTIFACTS},
			}, nil)
		require.Len(t, deniedExact.errors, 1)
		assert.EqualValues(t, codes.PermissionDenied, deniedExact.errors[0].code)
	}

	deniedDisguised := callArtifactRPC(t, dispatcher, fileReadOnly, leapmuxv1connect.WorkerTabServiceCloseTabProcedure,
		&leapmuxv1.CloseTabRequest{
			Tab: &leapmuxv1.TabIdent{TabId: tabID, TabType: leapmuxv1.TabType_TAB_TYPE_FILE},
		}, nil)
	require.Len(t, deniedDisguised.errors, 1)
	assert.EqualValues(t, codes.FailedPrecondition, deniedDisguised.errors[0].code)
	storedKind, err := svc.TabPayloads.TabTypeOf(t.Context(), svc.RegisteredBy().String(), tabID)
	require.NoError(t, err)
	assert.Equal(t, leapmuxv1.TabType_TAB_TYPE_ARTIFACTS, storedKind)

	// artifact:read caller can close the ARTIFACTS tab cleanly.
	startCloseAs(t, dispatcher, t.Context(), artifactReadOnly, &leapmuxv1.CloseTabRequest{
		Tab: &leapmuxv1.TabIdent{TabId: tabID, TabType: leapmuxv1.TabType_TAB_TYPE_ARTIFACTS},
	}).wait(t, svc)
}

func TestArtifactsTabRejectsWorktreeRemoveBeforeGitWrite(t *testing.T) {
	t.Parallel()
	svc, dispatcher, _, _ := artifactPublicationFixture(t)
	artifactReadOnly := artifactTestCaller(t, svc)
	artifactReadOnly.Scopes = authscope.MustNew(leapmuxv1.Scope_SCOPE_WORKER_READ, leapmuxv1.Scope_SCOPE_ARTIFACT_READ)
	withGitWrite := artifactTestCaller(t, svc)
	withGitWrite.Scopes = authscope.MustNew(leapmuxv1.Scope_SCOPE_WORKER_READ, leapmuxv1.Scope_SCOPE_ARTIFACT_READ, leapmuxv1.Scope_SCOPE_GIT_WRITE)

	tabID := "artifacts-lib-no-remove-tab"
	require.NoError(t, svc.TabPayloads.Register(t.Context(), RegisterTabPayloadParams{
		UserID: svc.RegisteredBy().String(),
		TabID:  tabID,
		Payload: &leapmuxv1.TabPayload{
			Kind: &leapmuxv1.TabPayload_ArtifactLibrary{
				ArtifactLibrary: &leapmuxv1.ArtifactLibraryTabPayload{},
			},
		},
	}))

	// Both with and without git:write, WORKTREE_ACTION_REMOVE on ARTIFACTS must
	// return InvalidArgument rather than PermissionDenied or silently closing.
	for _, caller := range []channel.Caller{artifactReadOnly, withGitWrite} {
		w := callArtifactRPC(t, dispatcher, caller, leapmuxv1connect.WorkerTabServiceCloseTabProcedure,
			&leapmuxv1.CloseTabRequest{
				Tab:            &leapmuxv1.TabIdent{TabId: tabID, TabType: leapmuxv1.TabType_TAB_TYPE_ARTIFACTS},
				WorktreeAction: leapmuxv1.WorktreeAction_WORKTREE_ACTION_REMOVE,
			}, nil)
		require.Len(t, w.errors, 1)
		assert.EqualValues(t, codes.InvalidArgument, w.errors[0].code)
	}

	// Misdeclaring a stored ARTIFACTS tab as FILE with WORKTREE_ACTION_REMOVE
	// is rejected with FailedPrecondition because the requested kind does not
	// match the stored payload, regardless of caller scopes, leaving the tab open.
	fileAndGit := artifactTestCaller(t, svc)
	fileAndGit.Scopes = authscope.MustNew(leapmuxv1.Scope_SCOPE_WORKER_READ, leapmuxv1.Scope_SCOPE_FILE_READ, leapmuxv1.Scope_SCOPE_GIT_WRITE)
	fileArtifactAndGit := artifactTestCaller(t, svc)
	fileArtifactAndGit.Scopes = authscope.MustNew(
		leapmuxv1.Scope_SCOPE_WORKER_READ, leapmuxv1.Scope_SCOPE_FILE_READ,
		leapmuxv1.Scope_SCOPE_ARTIFACT_READ, leapmuxv1.Scope_SCOPE_GIT_WRITE,
	)
	for _, caller := range []channel.Caller{fileAndGit, fileArtifactAndGit} {
		misdeclared := callArtifactRPC(t, dispatcher, caller, leapmuxv1connect.WorkerTabServiceCloseTabProcedure,
			&leapmuxv1.CloseTabRequest{
				Tab:            &leapmuxv1.TabIdent{TabId: tabID, TabType: leapmuxv1.TabType_TAB_TYPE_FILE},
				WorktreeAction: leapmuxv1.WorktreeAction_WORKTREE_ACTION_REMOVE,
			}, nil)
		require.Len(t, misdeclared.errors, 1)
		assert.EqualValues(t, codes.FailedPrecondition, misdeclared.errors[0].code)
	}
	stillKind, err := svc.TabPayloads.TabTypeOf(t.Context(), svc.RegisteredBy().String(), tabID)
	require.NoError(t, err)
	assert.Equal(t, leapmuxv1.TabType_TAB_TYPE_ARTIFACTS, stillKind)

	// Pending creation cancellation for TAB_TYPE_ARTIFACTS also rejects
	// WORKTREE_ACTION_REMOVE as InvalidArgument before git:write escalation.
	pendingTabID := "artifacts-lib-pending-cancel"
	_, err = svc.DB.ExecContext(t.Context(), `
		INSERT INTO tab_creations(user_id, worker_id, tab_id, tab_type, request_hash, request_payload, publication_payload, runtime_payload, state)
		VALUES (?, ?, ?, ?, zeroblob(32), X'', X'', X'', ?)
	`, svc.RegisteredBy().String(), svc.WorkerID, pendingTabID, int64(leapmuxv1.TabType_TAB_TYPE_ARTIFACTS), creationPending)
	require.NoError(t, err)
	for _, caller := range []channel.Caller{artifactReadOnly, withGitWrite} {
		w := callArtifactRPC(t, dispatcher, caller, leapmuxv1connect.WorkerTabServiceCloseTabProcedure,
			&leapmuxv1.CloseTabRequest{
				Tab:            &leapmuxv1.TabIdent{TabId: pendingTabID, TabType: leapmuxv1.TabType_TAB_TYPE_ARTIFACTS},
				WorktreeAction: leapmuxv1.WorktreeAction_WORKTREE_ACTION_REMOVE,
			}, nil)
		require.Len(t, w.errors, 1)
		assert.EqualValues(t, codes.InvalidArgument, w.errors[0].code)
	}
	pendingRow, err := svc.Queries.GetTabCreation(t.Context(), db.GetTabCreationParams{
		UserID: svc.RegisteredBy().String(), WorkerID: svc.WorkerID, TabID: pendingTabID,
	})
	require.NoError(t, err)
	assert.Equal(t, creationPending, pendingRow.State)

	// The rejected close must leave the payload row intact.
	storedType, err := svc.TabPayloads.TabTypeOf(t.Context(), svc.RegisteredBy().String(), tabID)
	require.NoError(t, err)
	assert.Equal(t, leapmuxv1.TabType_TAB_TYPE_ARTIFACTS, storedType)
}

func TestListArtifactsEnforcesExplicitScope(t *testing.T) {
	t.Parallel()
	svc, dispatcher, _, _ := artifactPublicationFixture(t)
	owner := artifactTestCaller(t, svc)

	workA := t.TempDir()
	workB := t.TempDir()
	var published leapmuxv1.ArtifactRevisionView
	callArtifactRPC(t, dispatcher, owner, leapmuxv1connect.WorkerArtifactServicePublishArtifactProcedure,
		&leapmuxv1.PublishArtifactRequest{
			RequestId:  "scoped-list-1",
			Kind:       leapmuxv1.ArtifactKind_ARTIFACT_KIND_MARKDOWN,
			Title:      "Scoped Doc 日本語",
			WorkingDir: workA,
			Source:     []byte("# Scoped Doc\n"),
		}, &published)
	var other leapmuxv1.ArtifactRevisionView
	callArtifactRPC(t, dispatcher, owner, leapmuxv1connect.WorkerArtifactServicePublishArtifactProcedure,
		&leapmuxv1.PublishArtifactRequest{
			RequestId:  "scoped-list-2",
			Kind:       leapmuxv1.ArtifactKind_ARTIFACT_KIND_MARKDOWN,
			Title:      "Other Doc",
			WorkingDir: workB,
			Source:     []byte("# Other Doc\n"),
		}, &other)

	// ARTIFACT_LIST_SCOPE_SCOPED with empty agent_ids and working_dirs must return 0 artifacts
	// for both ASCII and Unicode query paths.
	for _, q := range []string{"", "日本語"} {
		var emptyScoped leapmuxv1.ListArtifactsResponse
		callArtifactRPC(t, dispatcher, owner, leapmuxv1connect.WorkerArtifactServiceListArtifactsProcedure,
			&leapmuxv1.ListArtifactsRequest{
				Scope: leapmuxv1.ArtifactListScope_ARTIFACT_LIST_SCOPE_SCOPED,
				Query: q,
			}, &emptyScoped)
		assert.Empty(t, emptyScoped.GetEntries(), "query=%q", q)
	}

	// ARTIFACT_LIST_SCOPE_SCOPED with matching working_dir returns only that scope's artifacts.
	var matchedScoped leapmuxv1.ListArtifactsResponse
	callArtifactRPC(t, dispatcher, owner, leapmuxv1connect.WorkerArtifactServiceListArtifactsProcedure,
		&leapmuxv1.ListArtifactsRequest{
			Scope:       leapmuxv1.ArtifactListScope_ARTIFACT_LIST_SCOPE_SCOPED,
			WorkingDirs: []string{workA},
			Query:       "日本語",
		}, &matchedScoped)
	require.Len(t, matchedScoped.GetEntries(), 1)
	assert.Equal(t, published.GetRevision().GetRef().GetArtifactId(), matchedScoped.GetEntries()[0].GetArtifact().GetLatest().GetRevision().GetRef().GetArtifactId())

	// ARTIFACT_LIST_SCOPE_SCOPED with matching artifact_ids keeps open viewer artifacts
	// visible even when no live agent_ids or working_dirs match (both ASCII and Unicode paths),
	// while ignoring empty, duplicate, and unmatched IDs.
	for _, q := range []string{"", "日本語"} {
		var matchedByID leapmuxv1.ListArtifactsResponse
		callArtifactRPC(t, dispatcher, owner, leapmuxv1connect.WorkerArtifactServiceListArtifactsProcedure,
			&leapmuxv1.ListArtifactsRequest{
				Scope:       leapmuxv1.ArtifactListScope_ARTIFACT_LIST_SCOPE_SCOPED,
				ArtifactIds: []string{"", published.GetRevision().GetRef().GetArtifactId(), published.GetRevision().GetRef().GetArtifactId(), "missing-id"},
				Query:       q,
			}, &matchedByID)
		require.Len(t, matchedByID.GetEntries(), 1, "query=%q", q)
		assert.Equal(t, published.GetRevision().GetRef().GetArtifactId(), matchedByID.GetEntries()[0].GetArtifact().GetLatest().GetRevision().GetRef().GetArtifactId())
	}

	// ARTIFACT_LIST_SCOPE_ALL returns all owned artifacts.
	var allResp leapmuxv1.ListArtifactsResponse
	callArtifactRPC(t, dispatcher, owner, leapmuxv1connect.WorkerArtifactServiceListArtifactsProcedure,
		&leapmuxv1.ListArtifactsRequest{
			Scope: leapmuxv1.ArtifactListScope_ARTIFACT_LIST_SCOPE_ALL,
		}, &allResp)
	require.Len(t, allResp.GetEntries(), 2)
	assert.ElementsMatch(t,
		[]string{published.GetRevision().GetRef().GetArtifactId(), other.GetRevision().GetRef().GetArtifactId()},
		[]string{allResp.GetEntries()[0].GetArtifact().GetLatest().GetRevision().GetRef().GetArtifactId(), allResp.GetEntries()[1].GetArtifact().GetLatest().GetRevision().GetRef().GetArtifactId()},
	)

	// Unknown scope and mode enum values are rejected with InvalidArgument.
	bad := callArtifactRPC(t, dispatcher, owner, leapmuxv1connect.WorkerArtifactServiceListArtifactsProcedure,
		&leapmuxv1.ListArtifactsRequest{
			Scope: leapmuxv1.ArtifactListScope(99),
		}, nil)
	require.Len(t, bad.errors, 1)
	assert.EqualValues(t, codes.InvalidArgument, bad.errors[0].code)

	badMode := callArtifactRPC(t, dispatcher, owner, leapmuxv1connect.WorkerArtifactServiceListArtifactsProcedure,
		&leapmuxv1.ListArtifactsRequest{
			Mode: leapmuxv1.ArtifactListMode(99),
		}, nil)
	require.Len(t, badMode.errors, 1)
	assert.EqualValues(t, codes.InvalidArgument, badMode.errors[0].code)
}

func TestArtifactRPCsRequireDedicatedArtifactScopes(t *testing.T) {
	t.Parallel()
	svc, dispatcher, _, _ := artifactPublicationFixture(t)

	agentWriteOnly := artifactTestCaller(t, svc)
	agentWriteOnly.Scopes = authscope.MustNew(leapmuxv1.Scope_SCOPE_AGENT_WRITE).Close()
	artifactReadOnly := artifactTestCaller(t, svc)
	artifactReadOnly.Scopes = authscope.MustNew(leapmuxv1.Scope_SCOPE_ARTIFACT_READ).Close()
	artifactWrite := artifactTestCaller(t, svc)
	artifactWrite.Scopes = authscope.MustNew(leapmuxv1.Scope_SCOPE_ARTIFACT_WRITE).Close()

	pubReq := &leapmuxv1.PublishArtifactRequest{
		RequestId: "dedicated-scope-publish",
		Kind:      leapmuxv1.ArtifactKind_ARTIFACT_KIND_MARKDOWN,
		Title:     "Scope Check",
		Source:    []byte("# Scope Check\n"),
	}

	// Neither agent:write nor artifact:read may publish an artifact.
	for _, caller := range []channel.Caller{agentWriteOnly, artifactReadOnly} {
		denied := callArtifactRPC(t, dispatcher, caller, leapmuxv1connect.WorkerArtifactServicePublishArtifactProcedure, pubReq, nil)
		require.Len(t, denied.errors, 1)
		assert.EqualValues(t, codes.PermissionDenied, denied.errors[0].code)
	}

	// artifact:write publishes cleanly without agent:write or file:read.
	var published leapmuxv1.ArtifactRevisionView
	callArtifactRPC(t, dispatcher, artifactWrite, leapmuxv1connect.WorkerArtifactServicePublishArtifactProcedure, pubReq, &published)
	artifactID := published.GetRevision().GetRef().GetArtifactId()
	require.NotEmpty(t, artifactID)

	// agent:write (which implies agent:read) cannot list or hide/unhide artifacts.
	listReq := &leapmuxv1.ListArtifactsRequest{Scope: leapmuxv1.ArtifactListScope_ARTIFACT_LIST_SCOPE_ALL}
	deniedList := callArtifactRPC(t, dispatcher, agentWriteOnly, leapmuxv1connect.WorkerArtifactServiceListArtifactsProcedure, listReq, nil)
	require.Len(t, deniedList.errors, 1)
	assert.EqualValues(t, codes.PermissionDenied, deniedList.errors[0].code)

	// artifact:read lists cleanly, but cannot hide.
	var listed leapmuxv1.ListArtifactsResponse
	callArtifactRPC(t, dispatcher, artifactReadOnly, leapmuxv1connect.WorkerArtifactServiceListArtifactsProcedure, listReq, &listed)
	require.Len(t, listed.GetEntries(), 1)

	for _, caller := range []channel.Caller{agentWriteOnly, artifactReadOnly} {
		deniedHide := callArtifactRPC(t, dispatcher, caller, leapmuxv1connect.WorkerArtifactServiceHideArtifactProcedure,
			&leapmuxv1.HideArtifactRequest{ArtifactId: artifactID}, nil)
		require.Len(t, deniedHide.errors, 1)
		assert.EqualValues(t, codes.PermissionDenied, deniedHide.errors[0].code)
	}

	// artifact:write hides and unhides cleanly.
	callArtifactRPC(t, dispatcher, artifactWrite, leapmuxv1connect.WorkerArtifactServiceHideArtifactProcedure,
		&leapmuxv1.HideArtifactRequest{ArtifactId: artifactID}, &leapmuxv1.HideArtifactResponse{})
	callArtifactRPC(t, dispatcher, artifactWrite, leapmuxv1connect.WorkerArtifactServiceUnhideArtifactProcedure,
		&leapmuxv1.UnhideArtifactRequest{ArtifactId: artifactID}, &leapmuxv1.UnhideArtifactResponse{})

	// artifact:write + workspace:write without file:read can open, read, and close
	// an artifact viewer tab on the Worker, while still denied FILE payloads.
	artifactViewerCaller := artifactTestCaller(t, svc)
	artifactViewerCaller.Scopes = authscope.MustNew(
		leapmuxv1.Scope_SCOPE_ARTIFACT_WRITE,
		leapmuxv1.Scope_SCOPE_WORKSPACE_WRITE,
	).Close()
	viewerTabID := "artifact-viewer-close-without-file-read"
	var createdViewer leapmuxv1.RegisterTabPayloadResponse
	callArtifactRPC(t, dispatcher, artifactViewerCaller, leapmuxv1connect.WorkerPrivateServiceRegisterTabPayloadProcedure,
		&leapmuxv1.RegisterTabPayloadRequest{
			Creation: &leapmuxv1.TabCreation{
				TabId: viewerTabID,
				Placement: &leapmuxv1.TabPlacement{
					WorkspaceId: "workspace",
					Destination: &leapmuxv1.TabPlacement_TileId{TileId: "tile"},
					Insertion:   leapmuxv1.TabInsertion_TAB_INSERTION_LAST,
				},
			},
			Payload: &leapmuxv1.TabPayload{
				Kind: &leapmuxv1.TabPayload_Artifact{
					Artifact: testArtifactAddress(&published),
				},
			},
		}, &createdViewer)
	require.Equal(t, viewerTabID, createdViewer.GetPublication().GetTab().GetTabId())

	var gotViewer leapmuxv1.GetTabPayloadResponse
	callArtifactRPC(t, dispatcher, artifactViewerCaller, leapmuxv1connect.WorkerPrivateServiceGetTabPayloadProcedure,
		&leapmuxv1.GetTabPayloadRequest{TabId: viewerTabID}, &gotViewer)
	require.Equal(t, artifactID, gotViewer.GetPayload().GetArtifact().GetRef().GetArtifactId())

	startCloseAs(t, dispatcher, t.Context(), artifactWrite, &leapmuxv1.CloseTabRequest{
		Tab: &leapmuxv1.TabIdent{TabId: viewerTabID, TabType: leapmuxv1.TabType_TAB_TYPE_ARTIFACT},
	}).wait(t, svc)
	_, err := svc.TabPayloads.TabTypeOf(t.Context(), svc.RegisteredBy().String(), viewerTabID)
	require.ErrorIs(t, err, ErrTabPayloadNotFound)

	// Each group RPC needs a dedicated artifact scope too.
	var group leapmuxv1.PublishArtifactGroupResponse
	callArtifactRPC(t, dispatcher, artifactWrite, leapmuxv1connect.WorkerArtifactServicePublishArtifactGroupProcedure,
		&leapmuxv1.PublishArtifactGroupRequest{Input: &leapmuxv1.PublishArtifactGroupRequest_Batch{
			Batch: &leapmuxv1.ArtifactGroupBatch{RequestId: "dedicated-scope-group", Title: "Scope group", AllowEmpty: true},
		}}, &group)
	groupID := group.GetGroup().GetGroupId()
	require.NotEmpty(t, groupID)
	groupAddress := &leapmuxv1.ArtifactGroupAddress{Ref: &leapmuxv1.ArtifactGroupRef{GroupId: groupID}, Source: artifactGroupLibrarySource()}
	for _, rpc := range []struct {
		procedure string
		request   proto.Message
		write     bool
	}{
		{leapmuxv1connect.WorkerArtifactServiceStageArtifactGroupUploadProcedure, &leapmuxv1.StageArtifactGroupUploadRequest{
			Action: &leapmuxv1.StageArtifactGroupUploadRequest_Start{Start: &leapmuxv1.StartArtifactGroupUpload{Size: 1, Sha256: make([]byte, 32)}},
		}, true},
		{leapmuxv1connect.WorkerArtifactServicePublishArtifactGroupProcedure, &leapmuxv1.PublishArtifactGroupRequest{
			Input: &leapmuxv1.PublishArtifactGroupRequest_Batch{Batch: &leapmuxv1.ArtifactGroupBatch{RequestId: "scope-check", Title: "Group", AllowEmpty: true}},
		}, true},
		{leapmuxv1connect.WorkerArtifactServiceUpdateArtifactGroupProcedure, &leapmuxv1.UpdateArtifactGroupRequest{GroupId: groupID, Title: new("Renamed")}, true},
		{leapmuxv1connect.WorkerArtifactServiceHideArtifactGroupProcedure, &leapmuxv1.HideArtifactGroupRequest{GroupId: groupID}, true},
		{leapmuxv1connect.WorkerArtifactServiceUnhideArtifactGroupProcedure, &leapmuxv1.UnhideArtifactGroupRequest{GroupId: groupID}, true},
		{leapmuxv1connect.WorkerArtifactServiceGetArtifactGroupTreeProcedure, &leapmuxv1.GetArtifactGroupTreeRequest{Address: groupAddress}, false},
		{leapmuxv1connect.WorkerArtifactServiceGetArtifactGroupArchiveProcedure, &leapmuxv1.GetArtifactGroupArchiveRequest{Address: groupAddress}, false},
	} {
		refused := []channel.Caller{agentWriteOnly}
		allowed := artifactReadOnly
		if rpc.write {
			refused = append(refused, artifactReadOnly)
			allowed = artifactWrite
		}
		for _, caller := range refused {
			denied := callArtifactRPC(t, dispatcher, caller, rpc.procedure, rpc.request, nil)
			if assert.Len(t, denied.errors, 1, rpc.procedure) {
				assert.EqualValues(t, codes.PermissionDenied, denied.errors[0].code, rpc.procedure)
			}
		}
		admitted := callArtifactRPC(t, dispatcher, allowed, rpc.procedure, rpc.request, nil)
		assert.Empty(t, admitted.rejections(), rpc.procedure)
	}

	// Exceeding MaxArtifactBatch artifact_ids in ListArtifacts is rejected cleanly.
	tooMany := make([]string, contracts.MaxArtifactBatch+1)
	for i := range tooMany {
		tooMany[i] = fmt.Sprintf("art-%d", i)
	}
	tooManyResp := callArtifactRPC(t, dispatcher, artifactReadOnly, leapmuxv1connect.WorkerArtifactServiceListArtifactsProcedure,
		&leapmuxv1.ListArtifactsRequest{
			Scope:       leapmuxv1.ArtifactListScope_ARTIFACT_LIST_SCOPE_SCOPED,
			ArtifactIds: tooMany,
		}, nil)
	require.Len(t, tooManyResp.errors, 1)
	assert.EqualValues(t, codes.InvalidArgument, tooManyResp.errors[0].code)
	tooManyGroups := callArtifactRPC(t, dispatcher, artifactReadOnly, leapmuxv1connect.WorkerArtifactServiceListArtifactsProcedure,
		&leapmuxv1.ListArtifactsRequest{Mode: leapmuxv1.ArtifactListMode_ARTIFACT_LIST_MODE_ALL, GroupIds: tooMany}, nil)
	require.Len(t, tooManyGroups.errors, 1)
	assert.EqualValues(t, codes.InvalidArgument, tooManyGroups.errors[0].code)
}
