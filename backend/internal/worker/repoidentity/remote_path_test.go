package repoidentity

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestFindGitDir(t *testing.T) {
	t.Parallel()
	gitDir := func(t *testing.T, path string) string {
		t.Helper()
		for _, name := range []string{"objects", "refs"} {
			require.NoError(t, os.MkdirAll(filepath.Join(path, name), 0o755))
		}
		require.NoError(t, os.WriteFile(filepath.Join(path, "HEAD"), []byte("ref: refs/heads/main\n"), 0o600))
		return path
	}
	file := func(t *testing.T, path, content string) string {
		t.Helper()
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
		require.NoError(t, os.WriteFile(path, []byte(content), 0o600))
		return path
	}
	for name, c := range map[string]struct {
		// build creates the files, and it returns the Git directory that Git opens for root/api, or "".
		build func(t *testing.T, api string) string
	}{
		"a checkout":            {func(t *testing.T, api string) string { return gitDir(t, filepath.Join(api, ".git")) }},
		"a bare repository":     {func(t *testing.T, api string) string { return gitDir(t, api) }},
		"a checkout in api.git": {func(t *testing.T, api string) string { return gitDir(t, filepath.Join(api+".git", ".git")) }},
		"api.git":               {func(t *testing.T, api string) string { return gitDir(t, api+".git") }},
		"a checkout and api.git": {func(t *testing.T, api string) string {
			gitDir(t, api+".git")
			return gitDir(t, filepath.Join(api, ".git"))
		}},
		"an empty folder and api.git": {func(t *testing.T, api string) string {
			require.NoError(t, os.Mkdir(api, 0o755))
			return gitDir(t, api+".git")
		}},
		"a .git file with an absolute path": {func(t *testing.T, api string) string {
			target := gitDir(t, filepath.Join(filepath.Dir(api), "elsewhere"))
			file(t, filepath.Join(api, ".git"), "gitdir: "+target+"\n")
			return target
		}},
		"a .git file with a relative path": {func(t *testing.T, api string) string {
			file(t, filepath.Join(api, ".git"), "gitdir: ../elsewhere\n")
			return gitDir(t, filepath.Join(filepath.Dir(api), "elsewhere"))
		}},
		"a .git file of a linked worktree": {func(t *testing.T, api string) string {
			target := filepath.Join(filepath.Dir(api), "main", ".git", "worktrees", "api")
			file(t, filepath.Join(target, "HEAD"), "ref: refs/heads/main\n")
			file(t, filepath.Join(target, "commondir"), "../..\n")
			file(t, filepath.Join(api, ".git"), "gitdir: "+target+"\n")
			return target
		}},
		"a .git file whose target is gone": {func(t *testing.T, api string) string {
			file(t, filepath.Join(api, ".git"), "gitdir: ../gone\n")
			return ""
		}},
		"nothing":         {func(*testing.T, string) string { return "" }},
		"an empty folder": {func(t *testing.T, api string) string { require.NoError(t, os.Mkdir(api, 0o755)); return "" }},
		"a folder inside of a repository": {func(t *testing.T, api string) string {
			gitDir(t, filepath.Join(filepath.Dir(api), ".git"))
			require.NoError(t, os.Mkdir(api, 0o755))
			return ""
		}},
		// Git opens the bundle, although a repository stands beside it.
		"a bundle file": {func(t *testing.T, api string) string {
			file(t, api, "# v2 git bundle\n")
			gitDir(t, api+".git")
			return ""
		}},
		"a long file":          {func(t *testing.T, api string) string { file(t, api, string(make([]byte, gitFileLimit+1))); return "" }},
		"a folder with a HEAD": {func(t *testing.T, api string) string { file(t, filepath.Join(api, "HEAD"), "x"); return "" }},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			api := filepath.Join(t.TempDir(), "api")
			want := c.build(t, api)
			for _, path := range []string{api, api + string(filepath.Separator)} {
				got, err := FindGitDir(path)
				if want == "" {
					require.ErrorIs(t, err, ErrNoRepository)
				} else {
					require.NoError(t, err)
				}
				assert.Equal(t, want, got)
			}
		})
	}
}

// A user who cannot look into a folder does not know that no repository stands there.
func TestFindGitDir_AFolderThatNobodyCanRead(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("no mode of a folder keeps this user out")
	}
	closed := filepath.Join(t.TempDir(), "closed")
	require.NoError(t, os.Mkdir(closed, 0o000))
	t.Cleanup(func() { _ = os.Chmod(closed, 0o700) })
	_, err := FindGitDir(filepath.Join(closed, "api"))
	require.Error(t, err)
	assert.NotErrorIs(t, err, ErrNoRepository)
}
