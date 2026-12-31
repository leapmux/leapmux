package codeindex

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestClearWorktreeDirtyIfUnchanged_PreservesConcurrentDirtyEvent(t *testing.T) {
	t.Parallel()

	s := NewStore(t.TempDir())
	root := "/repo/wt1"

	// Initial dirty event schedules promotion at gen 1.
	s.markWorktreeDirty(root)
	startGen := s.worktreeDirtyGen(root)
	assert.True(t, s.isWorktreeDirty(root))

	// A second Git metadata event arrives while PromoteRoot is still running (gen 2).
	s.markWorktreeDirty(root)
	assert.Equal(t, startGen+1, s.worktreeDirtyGen(root))

	// The stale PromoteRoot finishing with startGen must NOT clear the newer dirty state.
	s.clearWorktreeDirtyIfUnchanged(root, startGen)
	assert.True(t, s.isWorktreeDirty(root), "concurrent dirty event during PromoteRoot must survive stale clear")

	// A subsequent PromoteRoot that captures gen 2 and sees no newer events clears dirty state.
	nextGen := s.worktreeDirtyGen(root)
	s.clearWorktreeDirtyIfUnchanged(root, nextGen)
	assert.False(t, s.isWorktreeDirty(root))
}
