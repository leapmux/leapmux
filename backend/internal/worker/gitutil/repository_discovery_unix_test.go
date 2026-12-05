//go:build unix

package gitutil

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRepositoryDiscoveryUsesPhysicalAncestors(t *testing.T) {
	repo := initRepo(t)
	nested := filepath.Join(repo, "nested")
	require.NoError(t, os.Mkdir(nested, 0o700))
	plainDir := t.TempDir()
	insideAlias := filepath.Join(plainDir, "repo-alias")
	outsideAlias := filepath.Join(repo, "plain-alias")
	require.NoError(t, os.Symlink(nested, insideAlias))
	require.NoError(t, os.Symlink(plainDir, outsideAlias))

	absent, err := RepositoryDefinitelyAbsent(t.Context(), insideAlias)
	require.NoError(t, err)
	assert.False(t, absent)
	require.NotNil(t, GetGitStatus(t.Context(), insideAlias))

	absent, err = RepositoryDefinitelyAbsent(t.Context(), outsideAlias)
	require.NoError(t, err)
	assert.True(t, absent)
}

func TestRepositoryDiscoveryReportsPermissionFailure(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root can traverse a directory without search permission")
	}
	dir := t.TempDir()
	require.NoError(t, os.Chmod(dir, 0o000))
	t.Cleanup(func() { require.NoError(t, os.Chmod(dir, 0o700)) })

	absent, err := RepositoryDefinitelyAbsent(t.Context(), dir)
	assert.ErrorIs(t, err, os.ErrPermission)
	assert.False(t, absent)
}
