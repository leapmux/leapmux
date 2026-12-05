package developertools

import (
	"path/filepath"
	"testing"

	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/skills"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSkillCreationTargetStaysBelowTheProfile(t *testing.T) {
	parent := t.TempDir()
	home := filepath.Join(parent, "profile")
	assert.True(t, pathBelow(home, filepath.Join(home, ".agents", "skills")))
	assert.False(t, pathBelow(home, home))
	assert.False(t, pathBelow(home, filepath.Join(parent, "profile-other", ".agents")))
	assert.False(t, pathBelow(home, parent))
}

func TestFirstUseSkillStepRetainsTheProfileAncestry(t *testing.T) {
	root := skillRoot{path: "skills", profileCreation: true, pin: skills.PinnedRoot{ParentID: "profile"}}
	step := &pb.SetupJournalStep{ParentIdentity: "different directory", MissingParentComponents: []string{"skills"}}
	require.ErrorIs(t, root.bindProfileCreation(step), ErrReviewChanged)
	assert.Empty(t, step.CreateSkillRoot)

	step.ParentIdentity = "profile"
	step.MissingParentComponents = nil
	require.ErrorIs(t, root.bindProfileCreation(step), ErrReviewChanged)
	assert.Empty(t, step.CreateSkillRoot)

	step.MissingParentComponents = []string{"skills"}
	require.NoError(t, root.bindProfileCreation(step))
	assert.Equal(t, root.path, step.CreateSkillRoot)
}
