package developertools

import (
	"os"
	"path/filepath"
	"testing"

	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/skills"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestChangingOnlyStartupRefreshPreservesTheEnrolledFilesAndPinnedRoots(t *testing.T) {
	h, a := boundSkillHost(t)
	applySkillSelection(t, h, selectOneSkill(a, "leapmux-review", skills.TargetAgents))
	saved, err := skills.LoadWorkerState(h.config.PolicyDirectory)
	require.NoError(t, err)
	pin := saved.ResolvedRoots[skills.TargetAgents]
	require.NotEmpty(t, pin.DirectoryID)
	path := filepath.Join(pin.Path, "leapmux-review", "SKILL.md")
	require.NoError(t, os.WriteFile(path, []byte("keep my edited file"), 0600))
	intent := &pb.SetupIntent{DestinationId: a.destinationID(), Mode: pb.SetupMode_SETUP_MODE_CONFIGURE, Changes: []*pb.SetupChoice{{Key: updatesKey(), Selected: true}}}
	req, preview := reviewedRequest(t, h, intent)
	require.Len(t, preview.Changes, 1)
	change := preview.Changes[0]
	assert.Equal(t, pb.SetupAction_SETUP_ACTION_SAVE_SKILL_SELECTION, change.Action)
	assert.Equal(t, []string{filepath.Join(h.config.PolicyDirectory, skills.WorkerStateFileName)}, change.Paths)
	assert.Contains(t, change.FilesJoiningUpdates, path)
	reply, err := h.Apply(t.Context(), req)
	require.NoError(t, err)
	require.Len(t, reply.Receipt.Items, 1)
	assert.Equal(t, pb.SetupOutcome_SETUP_OUTCOME_APPLIED, reply.Receipt.Items[0].Outcome)
	got, err := skills.LoadWorkerState(h.config.PolicyDirectory)
	require.NoError(t, err)
	saved.AutoSync = true
	assert.Equal(t, saved, got)
	raw, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, "keep my edited file", string(raw))
	intent.Changes[0].Selected = false
	preview, err = h.Preview(t.Context(), &pb.PreviewSetupRequest{Intent: intent})
	require.NoError(t, err)
	require.Len(t, preview.Changes, 1)
	assert.Contains(t, preview.Changes[0].RetainedFiles, path)

	// Disabling refresh must work after a directory moves. The policy keeps
	// its old pin so a later refresh cannot adopt the replacement directory.
	moved := pin.Path + "-moved"
	require.NoError(t, os.Rename(pin.Path, moved))
	require.NoError(t, os.Mkdir(pin.Path, 0700))
	intent.Changes[0].Selected = false
	req, preview = reviewedRequest(t, h, intent)
	require.Len(t, preview.Changes, 1)
	assert.Contains(t, preview.Changes[0].FilesLeavingUpdates, path)
	assert.NotContains(t, preview.Changes[0].RetainedFiles, path)
	reply, err = h.Apply(t.Context(), req)
	require.NoError(t, err)
	require.Len(t, reply.Receipt.Items, 1)
	assert.Equal(t, pb.SetupOutcome_SETUP_OUTCOME_APPLIED, reply.Receipt.Items[0].Outcome)
	got, err = skills.LoadWorkerState(h.config.PolicyDirectory)
	require.NoError(t, err)
	saved.AutoSync = false
	assert.Equal(t, saved, got)
	assert.NoFileExists(t, path)
	raw, err = os.ReadFile(filepath.Join(moved, "leapmux-review", "SKILL.md"))
	require.NoError(t, err)
	assert.Equal(t, "keep my edited file", string(raw))
	intent.Changes[0].Selected = true
	_, preview = reviewedRequest(t, h, intent)
	require.Len(t, preview.Changes, 1)
	assert.Empty(t, preview.Changes[0].FilesJoiningUpdates)
	assert.Contains(t, preview.Notes, "Review skill root agents before using it for startup updates.")
	other := *h.principal
	other.AuthorityID += "other"
	_, err = h.ForPrincipal(other).Preview(t.Context(), &pb.PreviewSetupRequest{Intent: intent})
	require.ErrorContains(t, err, "another Worker registration")
}
