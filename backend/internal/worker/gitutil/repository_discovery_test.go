package gitutil

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"testing/synctest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestProbeRepository(t *testing.T) {
	repo := t.TempDir()
	nested := filepath.Join(repo, "one", "two")
	require.NoError(t, os.MkdirAll(nested, 0o700))
	probe, err := ProbeRepository(t.Context(), nested)
	require.NoError(t, err)
	assert.True(t, probe.Absent)

	for _, marker := range []string{".git", "HEAD"} {
		t.Run(marker, func(t *testing.T) {
			path := filepath.Join(repo, marker)
			require.NoError(t, os.WriteFile(path, nil, 0o600))
			t.Cleanup(func() { require.NoError(t, os.Remove(path)) })

			probe, err := ProbeRepository(t.Context(), nested)
			require.NoError(t, err)
			assert.Equal(t, marker == "HEAD", probe.Absent)
		})
	}
}

func TestRepositoryDiscoveryHonorsCeiling(t *testing.T) {
	repo := initRepo(t)
	nested := filepath.Join(repo, "nested")
	require.NoError(t, os.Mkdir(nested, 0o700))
	t.Setenv("GIT_CEILING_DIRECTORIES", repo)
	probe, err := ProbeRepository(t.Context(), nested)
	require.NoError(t, err)
	assert.True(t, probe.Absent)
	probe, err = ProbeRepository(t.Context(), repo)
	require.NoError(t, err)
	assert.False(t, probe.Absent, "the ceiling does not exclude the working directory itself")

	physical, err := filepath.EvalSymlinks(nested)
	require.NoError(t, err)
	t.Setenv("GIT_CEILING_DIRECTORIES", string(os.PathListSeparator)+physical+string(filepath.Separator)+"..")
	_, err = QueryToplevel(t.Context(), nested)
	require.NoError(t, err, "Git leaves the entry after the empty component unresolved")
	probe, err = ProbeRepository(t.Context(), nested)
	require.NoError(t, err)
	assert.False(t, probe.Absent)
}

func TestRepositoryDiscoveryWithWorktreeConfiguration(t *testing.T) {
	for _, key := range []string{"GIT_WORK_TREE", "GIT_COMMON_DIR"} {
		t.Run(key, func(t *testing.T) {
			dir := t.TempDir()
			t.Setenv(key, t.TempDir())
			probe, err := ProbeRepository(t.Context(), dir)
			require.NoError(t, err)
			assert.True(t, probe.Absent)
		})
	}
}

func TestGitStatusFallsBackWhenRepositoryScansAreBusy(t *testing.T) {
	repo := initRepo(t)
	for range cap(repositoryScanSlots) {
		repositoryScanSlots <- struct{}{}
	}
	t.Cleanup(func() {
		for range cap(repositoryScanSlots) {
			<-repositoryScanSlots
		}
	})
	status := GetGitStatus(t.Context(), repo)
	require.NotNil(t, status)
	assert.Equal(t, "main", status.GetBranch())
}

func TestRepositoryScanTimeoutRetainsItsOwnError(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		release := make(chan struct{})
		defer close(release)
		_, err := inspectRepositoryFilesystem(t.Context(), func(context.Context) (bool, error) {
			<-release
			return true, nil
		})
		assert.ErrorIs(t, err, errRepositoryScanTimedOut)
		assert.NotErrorIs(t, err, context.DeadlineExceeded)
		assert.NoError(t, t.Context().Err())
	})
}

func TestProbeRepositoryPreservesFailedDiscovery(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "file")
	require.NoError(t, os.WriteFile(file, nil, 0o600))

	probe, err := ProbeRepository(t.Context(), filepath.Join(dir, "missing"))
	assert.ErrorIs(t, err, os.ErrNotExist)
	assert.False(t, probe.Absent)

	probe, err = ProbeRepository(t.Context(), file)
	assert.ErrorContains(t, err, "is not a directory")
	assert.False(t, probe.Absent)

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	probe, err = ProbeRepository(ctx, dir)
	assert.ErrorIs(t, err, context.Canceled)
	assert.False(t, probe.Absent)

	probe, err = ProbeRepository(t.Context(), "")
	assert.NoError(t, err)
	assert.False(t, probe.Absent)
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
