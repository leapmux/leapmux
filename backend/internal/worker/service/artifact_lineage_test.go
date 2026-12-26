package service

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/msgcodec"
	"github.com/leapmux/leapmux/internal/worker/channel"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/leapmux/leapmux/util/pathutil"
)

func observeCSV(t *testing.T, svc *Service, caller channel.Caller, agent, message, source string) *leapmuxv1.ArtifactRevisionView {
	t.Helper()
	row := seedArtifactMessage(t, svc, agent, message)
	response, err := svc.discoverArtifacts(t.Context(), caller, &leapmuxv1.DiscoverArtifactsRequest{
		Input: &leapmuxv1.DiscoverArtifactsRequest_Batch{Batch: &leapmuxv1.ArtifactDiscoveryBatch{
			MessageId: row.ID, MessageSha256: storedArtifactFingerprint(row),
			Blocks: []*leapmuxv1.DiscoveredArtifact{{
				BlockLocator: "md:v1:0:0:20", Kind: leapmuxv1.ArtifactKind_ARTIFACT_KIND_CSV,
				Title: "Timings", Source: []byte(source),
			}},
		}},
	}, nil)
	require.NoError(t, err)
	require.Len(t, response.GetBlocks(), 1)
	result := response.Blocks[0].GetView()
	require.NotNil(t, result)
	return result
}

func TestArtifactLinkKeepsTheCandidateAndReplaysExactOccurrence(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	caller := artifactTestCaller(t, svc)
	seedArtifactAgent(t, svc, "agent")
	base := observeCSV(t, svc, caller, "agent", "base", "Timing\n1")
	candidate := observeCSV(t, svc, caller, "agent", "candidate", "Timing\n02")
	other := observeCSV(t, svc, caller, "agent", "other", "Timing\n02")
	request := &leapmuxv1.LinkArtifactRevisionRequest{
		Base: testArtifactAddress(base), Candidate: candidate.GetRevision().GetRef(), CandidateMessageId: "other",
	}
	_, err := svc.linkArtifactRevision(t.Context(), caller, request, nil)
	require.ErrorIs(t, err, errArtifactAccess)
	request.CandidateMessageId = "candidate"
	linked, err := svc.linkArtifactRevision(t.Context(), caller, request, nil)
	require.NoError(t, err)
	assert.Equal(t, base.GetRevision().GetRef().ArtifactId, linked.GetRevision().GetRef().ArtifactId)
	assert.EqualValues(t, 2, linked.GetRevision().GetOrdinal())
	assert.Equal(t, "candidate", linked.GetOrigin().GetMessageId())
	assert.NotEqual(t, candidate.GetRevision().GetRef().RevisionId, linked.GetRevision().GetRef().RevisionId)
	for _, address := range []*leapmuxv1.ArtifactAddress{testArtifactAddress(candidate), testArtifactAddress(linked)} {
		loaded, err := svc.getArtifact(t.Context(), caller, &leapmuxv1.GetArtifactRequest{
			Address: address, Representation: leapmuxv1.ArtifactRepresentation_ARTIFACT_REPRESENTATION_SOURCE,
		}, nil)
		require.NoError(t, err)
		assert.Equal(t, "Timing\n02", string(loaded.GetChunk()))
	}
	first, err := loadArtifactRevision(t.Context(), svc.Queries, caller.UserID, candidate.GetRevision().GetRef())
	require.NoError(t, err)
	second, err := loadArtifactRevision(t.Context(), svc.Queries, caller.UserID, linked.GetRevision().GetRef())
	require.NoError(t, err)
	assert.Equal(t, first.ArtifactRevision.SnapshotID, second.ArtifactRevision.SnapshotID)
	replay, err := svc.linkArtifactRevision(t.Context(), caller, request, nil)
	require.NoError(t, err)
	assert.True(t, proto.Equal(linked, replay))
	request.Candidate, request.CandidateMessageId = other.GetRevision().GetRef(), other.GetOrigin().GetMessageId()
	_, err = svc.linkArtifactRevision(t.Context(), caller, request, nil)
	require.ErrorContains(t, err, "already has a successor")
}

func TestArtifactLinkRefusesArchivedCandidate(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	caller := artifactTestCaller(t, svc)
	seedArtifactAgent(t, svc, "original")
	seedArtifactAgent(t, svc, "fork")
	base := observeCSV(t, svc, caller, "original", "base", "Timing\n1")
	candidate := observeCSV(t, svc, caller, "fork", "candidate", "Timing\n02")
	request := &leapmuxv1.LinkArtifactRevisionRequest{Base: testArtifactAddress(base), Candidate: candidate.GetRevision().GetRef(), CandidateMessageId: "candidate"}
	_, err := svc.Queries.SetAgentWorkspaceArchived(t.Context(), db.SetAgentWorkspaceArchivedParams{ID: "fork", WorkspaceArchived: true})
	require.NoError(t, err)
	_, err = svc.linkArtifactRevision(t.Context(), caller, request, nil)
	require.ErrorIs(t, err, errArtifactAccess)
	_, err = svc.Queries.SetAgentWorkspaceArchived(t.Context(), db.SetAgentWorkspaceArchivedParams{ID: "fork", WorkspaceArchived: false})
	require.NoError(t, err)
	// The candidate comes from another agent, and it still becomes the next
	// revision of the base, with its own origin.
	linked, err := svc.linkArtifactRevision(t.Context(), caller, request, nil)
	require.NoError(t, err)
	assert.Equal(t, base.GetRevision().GetRef().ArtifactId, linked.GetRevision().GetRef().ArtifactId)
	assert.Empty(t, linked.GetRevision().GetDerivedFromRevisionId())
	assert.EqualValues(t, 2, linked.GetRevision().GetOrdinal())
	assert.Equal(t, "fork", linked.GetRevision().GetAuthorAgentId())
	forkAgent, err := svc.Queries.GetAgentByID(t.Context(), "fork")
	require.NoError(t, err)
	assert.Equal(t, pathutil.CanonicalizeAbsent(forkAgent.WorkingDir), linked.GetRevision().GetWorkingDir())
}

func TestArtifactLinkReplaysTheExactRetainedOccurrenceAfterCorrection(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	owner := artifactTestCaller(t, svc)
	seedArtifactAgent(t, svc, "agent")
	base := observeCSV(t, svc, owner, "agent", "base", "Timing\n1")
	otherBase := observeCSV(t, svc, owner, "agent", "other-base", "Timing\n2")
	candidate := observeCSV(t, svc, owner, "agent", "candidate", "Timing\n03")
	request := &leapmuxv1.LinkArtifactRevisionRequest{
		Base: testArtifactAddress(base), Candidate: candidate.GetRevision().GetRef(), CandidateMessageId: "candidate",
	}
	first, err := svc.linkArtifactRevision(t.Context(), owner, request, nil)
	require.NoError(t, err)

	corrected, compression := msgcodec.Compress([]byte(`{"content":"Corrected measurement"}`))
	_, err = svc.DB.ExecContext(t.Context(), "UPDATE messages SET content = ?, content_compression = ? WHERE id = ?",
		corrected, compression, request.GetCandidateMessageId())
	require.NoError(t, err)

	replay, err := svc.linkArtifactRevision(t.Context(), owner, request, nil)
	require.NoError(t, err)
	assert.True(t, proto.Equal(first, replay))

	newLink := proto.CloneOf(request)
	newLink.Base = testArtifactAddress(otherBase)
	_, err = svc.linkArtifactRevision(t.Context(), owner, newLink, nil)
	assert.ErrorIs(t, err, errArtifactAccess)
	assertArtifactTableCounts(t, svc, map[string]int{"artifact_revision_links": 1, "artifact_revisions": 4})

	_, err = svc.Queries.SetAgentWorkspaceArchived(t.Context(), db.SetAgentWorkspaceArchivedParams{
		ID: "agent", WorkspaceArchived: true,
	})
	require.NoError(t, err)
	archivedReplay, err := svc.linkArtifactRevision(t.Context(), owner, request, nil)
	require.NoError(t, err)
	assert.True(t, proto.Equal(first, archivedReplay))

	_, err = svc.DB.ExecContext(t.Context(), "DELETE FROM messages WHERE id = ?", request.GetCandidateMessageId())
	require.NoError(t, err)
	_, err = svc.linkArtifactRevision(t.Context(), owner, request, nil)
	assert.ErrorIs(t, err, errArtifactAccess)
	assertArtifactTableCounts(t, svc, map[string]int{"artifact_revision_links": 1, "artifact_revisions": 4})
}
