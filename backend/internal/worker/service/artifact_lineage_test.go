package service

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/channel"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
)

func observeCSV(t *testing.T, svc *Service, caller channel.Caller, agent, message, source string) *leapmuxv1.ArtifactRevision {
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
	result := response.Blocks[0].GetRevision()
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
		Base: base.Address, Candidate: candidate.Address.Ref, CandidateMessageId: "other",
	}
	_, err := svc.linkArtifactRevision(t.Context(), caller, request, nil)
	require.ErrorIs(t, err, errArtifactAccess)
	request.CandidateMessageId = "candidate"
	linked, err := svc.linkArtifactRevision(t.Context(), caller, request, nil)
	require.NoError(t, err)
	assert.Equal(t, base.Address.Ref.ArtifactId, linked.Address.Ref.ArtifactId)
	assert.EqualValues(t, 2, linked.Ordinal)
	assert.Equal(t, "candidate", linked.OriginMessageId)
	assert.NotEqual(t, candidate.Address.Ref.RevisionId, linked.Address.Ref.RevisionId)
	assert.Equal(t, candidate.Sha256, linked.Sha256)
	for _, address := range []*leapmuxv1.ArtifactAddress{candidate.Address, linked.Address} {
		loaded, err := svc.getArtifact(t.Context(), caller, &leapmuxv1.GetArtifactRequest{
			Address: address, Representation: leapmuxv1.ArtifactRepresentation_ARTIFACT_REPRESENTATION_SOURCE,
		}, nil)
		require.NoError(t, err)
		assert.Equal(t, "Timing\n02", string(loaded.GetChunk()))
	}
	first, err := loadArtifactRevision(t.Context(), svc.Queries, caller.UserID.String(), candidate.Address.Ref)
	require.NoError(t, err)
	second, err := loadArtifactRevision(t.Context(), svc.Queries, caller.UserID.String(), linked.Address.Ref)
	require.NoError(t, err)
	assert.Equal(t, first.ArtifactRevision.SnapshotID, second.ArtifactRevision.SnapshotID)
	replay, err := svc.linkArtifactRevision(t.Context(), caller, request, nil)
	require.NoError(t, err)
	assert.True(t, proto.Equal(linked, replay))
	request.Candidate, request.CandidateMessageId = other.Address.Ref, other.OriginMessageId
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
	request := &leapmuxv1.LinkArtifactRevisionRequest{Base: base.Address, Candidate: candidate.Address.Ref, CandidateMessageId: "candidate"}
	_, err := svc.Queries.SetAgentWorkspaceArchived(t.Context(), db.SetAgentWorkspaceArchivedParams{ID: "fork", WorkspaceArchived: true})
	require.NoError(t, err)
	_, err = svc.linkArtifactRevision(t.Context(), caller, request, nil)
	require.ErrorIs(t, err, errArtifactAccess)
	_, err = svc.Queries.SetAgentWorkspaceArchived(t.Context(), db.SetAgentWorkspaceArchivedParams{ID: "fork", WorkspaceArchived: false})
	require.NoError(t, err)
	linked, err := svc.linkArtifactRevision(t.Context(), caller, request, nil)
	require.NoError(t, err)
	assert.NotEqual(t, base.Address.Ref.ArtifactId, linked.Address.Ref.ArtifactId)
	assert.Equal(t, base.Address.Ref.RevisionId, linked.DerivedFromRevisionId)
	assert.EqualValues(t, 1, linked.Ordinal)
}
