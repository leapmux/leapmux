//go:build unix

package repopaths

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/util/regularfile"
	"github.com/leapmux/leapmux/internal/util/testutil"
)

func TestNoGitFileHoldsTheCaller(t *testing.T) {
	t.Parallel()
	t.Run("commondir", func(t *testing.T) {
		t.Parallel()
		repo := testutil.NewGitRepo(t)
		found := true
		testutil.RequireNoFIFOWait(t, filepath.Join(repo, ".git", "commondir"), func() { _, found = GitInfoExcludePath(repo) })
		assert.False(t, found)
	})
	t.Run("exclude", func(t *testing.T) {
		t.Parallel()
		repo := testutil.NewGitRepo(t)
		exclude, found := GitInfoExcludePath(repo)
		require.True(t, found)
		require.NoError(t, os.RemoveAll(exclude))
		require.NoError(t, os.MkdirAll(filepath.Dir(exclude), 0o700))
		var err error
		testutil.RequireNoFIFOWait(t, exclude, func() { err = EnsureExcludedIfInside(filepath.Join(repo, ".leapmux", "tmp", "file")) })
		require.ErrorIs(t, err, regularfile.ErrNotRegular)
	})
}
