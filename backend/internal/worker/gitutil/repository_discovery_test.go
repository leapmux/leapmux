package gitutil

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRepositoryDefinitelyAbsent(t *testing.T) {
	repo := t.TempDir()
	nested := filepath.Join(repo, "one", "two")
	require.NoError(t, os.MkdirAll(nested, 0o700))
	absent, err := RepositoryDefinitelyAbsent(t.Context(), nested)
	require.NoError(t, err)
	assert.True(t, absent)

	for _, marker := range []string{".git", "HEAD"} {
		t.Run(marker, func(t *testing.T) {
			path := filepath.Join(repo, marker)
			require.NoError(t, os.WriteFile(path, nil, 0o600))
			t.Cleanup(func() { require.NoError(t, os.Remove(path)) })

			absent, err := RepositoryDefinitelyAbsent(t.Context(), nested)
			require.NoError(t, err)
			assert.False(t, absent)
		})
	}
}

func TestRepositoryDefinitelyAbsentPreservesFailedDiscovery(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "file")
	require.NoError(t, os.WriteFile(file, nil, 0o600))

	absent, err := RepositoryDefinitelyAbsent(t.Context(), filepath.Join(dir, "missing"))
	assert.ErrorIs(t, err, os.ErrNotExist)
	assert.False(t, absent)

	absent, err = RepositoryDefinitelyAbsent(t.Context(), file)
	assert.ErrorContains(t, err, "is not a directory")
	assert.False(t, absent)

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	absent, err = RepositoryDefinitelyAbsent(ctx, dir)
	assert.ErrorIs(t, err, context.Canceled)
	assert.False(t, absent)

	absent, err = RepositoryDefinitelyAbsent(t.Context(), "")
	assert.NoError(t, err)
	assert.False(t, absent)
}

func TestGetGitStatusHonorsExplicitGitDirectory(t *testing.T) {
	repo := initRepo(t)
	checkout := t.TempDir()
	t.Setenv("GIT_DIR", filepath.Join(repo, ".git"))
	t.Setenv("GIT_WORK_TREE", checkout)

	status := GetGitStatus(t.Context(), checkout)
	require.NotNil(t, status)
	assert.Equal(t, "main", status.GetBranch())
}
