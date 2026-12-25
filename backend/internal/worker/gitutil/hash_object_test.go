package gitutil

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/util/testutil"
)

func writeHashTestFile(t *testing.T, root, name, content string) {
	t.Helper()
	path := filepath.Join(root, filepath.FromSlash(name))
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
	require.NoError(t, os.WriteFile(path, []byte(content), 0o644))
}

// gitHash returns the ID that Git itself gives to a file that it adds to the index.
func gitHash(t *testing.T, root, name string) string {
	t.Helper()
	require.NoError(t, Run(t.Context(), root, "add", "--", name))
	oid, err := Output(t.Context(), root, "rev-parse", ":0:"+name)
	require.NoError(t, err)
	return TrimRefPadding(oid)
}

func TestHashWorkingFiles_MatchesTheIndexForEachKindOfFile(t *testing.T) {
	t.Parallel()
	root := testutil.NewGitRepo(t)
	names := []string{"a.txt", "dir/with space.txt", "empty"}
	writeHashTestFile(t, root, "a.txt", "one\n")
	writeHashTestFile(t, root, "dir/with space.txt", "two")
	writeHashTestFile(t, root, "empty", "")
	if runtime.GOOS != "windows" {
		writeHashTestFile(t, root, "line\nbreak", "three\n")
		writeHashTestFile(t, root, `"a.txt"`, "four\n")
		writeHashTestFile(t, root, `"b`, "five\n")
		require.NoError(t, os.Symlink("a.txt", filepath.Join(root, "link")))
		require.NoError(t, os.Symlink("missing-target", filepath.Join(root, "dangling")))
		names = append(names, "line\nbreak", `"a.txt"`, `"b`, "link", "dangling")
	}

	hashes, err := HashWorkingFiles(t.Context(), root, append([]string{"absent.txt"}, names...), false)
	require.NoError(t, err)
	assert.Len(t, hashes, len(names), "a file that does not exist has no entry")
	for _, name := range names {
		assert.Equal(t, gitHash(t, root, name), hashes[name], "%q", name)
	}
}

func TestHashWorkingFiles_StoresTheBlobOnlyWhenAsked(t *testing.T) {
	t.Parallel()
	root := testutil.NewGitRepo(t)
	writeHashTestFile(t, root, "a.txt", "content that no commit holds\n")
	exists := func(oid string) bool { return Run(t.Context(), root, "cat-file", "-e", oid) == nil }

	hashes, err := HashWorkingFiles(t.Context(), root, []string{"a.txt"}, false)
	require.NoError(t, err)
	assert.False(t, exists(hashes["a.txt"]))
	written, err := HashWorkingFiles(t.Context(), root, []string{"a.txt"}, true)
	require.NoError(t, err)
	assert.Equal(t, hashes, written)
	assert.True(t, exists(written["a.txt"]))
}

func TestHashWorkingFiles_StepsOverAFileThatItCannotRead(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("the test needs a file that its own user cannot read")
	}
	root := testutil.NewGitRepo(t)
	names := []string{"a.txt", "secret-1", "b.txt", "secret-2", "c.txt"}
	for _, name := range names {
		writeHashTestFile(t, root, name, name+"\n")
	}
	for _, name := range []string{"secret-1", "secret-2"} {
		require.NoError(t, os.Chmod(filepath.Join(root, name), 0o000))
	}
	hashes, err := HashWorkingFiles(t.Context(), root, names, false)
	require.NoError(t, err)
	assert.Len(t, hashes, 3)
	for _, name := range []string{"a.txt", "b.txt", "c.txt"} {
		assert.Equal(t, gitHash(t, root, name), hashes[name], name)
	}
}

func TestHashWorkingFiles_GivesTheCommitOfANestedRepository(t *testing.T) {
	t.Parallel()
	root := testutil.NewGitRepo(t)
	nested := filepath.Join(root, "nested")
	require.NoError(t, os.MkdirAll(filepath.Join(root, "plain"), 0o755))
	require.NoError(t, os.Rename(testutil.NewGitRepo(t), nested))
	writeHashTestFile(t, nested, "file", "content\n")
	require.NoError(t, Run(t.Context(), nested, "add", "."))
	require.NoError(t, Run(t.Context(), nested, "commit", "-m", "first"))
	head, err := Output(t.Context(), nested, "rev-parse", "HEAD")
	require.NoError(t, err)

	hashes, err := HashWorkingFiles(t.Context(), root, []string{"nested", "nested/", "plain"}, true)
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"nested": TrimRefPadding(head), "nested/": TrimRefPadding(head)}, hashes,
		"a folder without a repository of its own must not give the commit of the outer one")
}

func TestHashWorkingFiles_EndsWithItsContext(t *testing.T) {
	t.Parallel()
	root := testutil.NewGitRepo(t)
	writeHashTestFile(t, root, "a.txt", "one\n")
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err := HashWorkingFiles(ctx, root, []string{"a.txt"}, false)
	assert.ErrorIs(t, err, context.Canceled)
}

// A caller takes an empty ID for a deleted file, so every other failure must be an error.
func TestHashWorkingFile_GivesNoIDOnlyForAMissingFile(t *testing.T) {
	t.Parallel()
	root := testutil.NewGitRepo(t)
	writeHashTestFile(t, root, "a.txt", "one\n")
	require.NoError(t, os.MkdirAll(filepath.Join(root, "plain"), 0o755))
	names := []string{"a.txt"}
	if runtime.GOOS != "windows" {
		require.NoError(t, os.Symlink("a.txt", filepath.Join(root, "link")))
		names = append(names, "link")
	}
	for _, name := range names {
		oid, err := HashWorkingFile(t.Context(), root, name, false)
		require.NoError(t, err, name)
		assert.Equal(t, gitHash(t, root, name), oid, name)
	}

	oid, err := HashWorkingFile(t.Context(), root, "absent.txt", false)
	require.NoError(t, err)
	assert.Empty(t, oid)
	oid, err = HashWorkingFile(t.Context(), root, "plain", false)
	require.ErrorContains(t, err, "plain has no content that Git can store")
	assert.Empty(t, oid)
}
