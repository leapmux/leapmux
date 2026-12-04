//go:build !windows

package browser

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// sourceTree makes files under a root; each file's content is its own path.
func sourceTree(t *testing.T, files ...string) string {
	t.Helper()
	root := t.TempDir()
	for _, f := range files {
		path := filepath.Join(root, filepath.FromSlash(f))
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
		require.NoError(t, os.WriteFile(path, []byte(f), 0o600))
	}
	real, err := filepath.EvalSymlinks(root)
	require.NoError(t, err)
	return real
}

func resolve(t *testing.T, root, given, project string, confirm func(string) bool) (string, bool) {
	t.Helper()
	file, ok := resolveSourcePath(root, newSourceIndex(root), given, project, confirm)
	return file.rel, ok
}

func TestResolveSourcePath(t *testing.T) {
	t.Parallel()
	root := sourceTree(t, "web/src/App.jsx", "a/src/App.svelte", "b/src/App.svelte", "lib/node_modules/pkg/Only.tsx", "web/src/Card.tsx")

	rel, ok := resolve(t, root, filepath.Join(root, "web/src/App.jsx"), "", nil)
	require.True(t, ok, "an absolute path is used as it is")
	assert.Equal(t, "web/src/App.jsx", rel)
	rel, ok = resolve(t, root, "/@fs"+filepath.Join(root, "web/src/App.jsx"), "", nil)
	require.True(t, ok, "/@fs/ names an absolute path")
	assert.Equal(t, "web/src/App.jsx", rel)

	rel, ok = resolve(t, root, "/src/App.jsx", "", nil)
	require.True(t, ok, "a dev-server path with one suffix match")
	assert.Equal(t, "web/src/App.jsx", rel)

	confirmB := func(abs string) bool { return filepath.Base(filepath.Dir(filepath.Dir(abs))) == "b" }
	rel, ok = resolve(t, root, "src/App.svelte", "", confirmB)
	require.True(t, ok, "two matches, of which one confirms")
	assert.Equal(t, "b/src/App.svelte", rel)
	_, ok = resolve(t, root, "src/App.svelte", "", func(string) bool { return false })
	assert.False(t, ok, "two matches, of which none confirms")
	_, ok = resolve(t, root, "src/App.svelte", "", func(string) bool { return true })
	assert.False(t, ok, "two matches that both confirm")

	_, ok = resolve(t, root, "Only.tsx", "", nil)
	assert.False(t, ok, "a match only inside node_modules")
	_, ok = resolve(t, root, "/etc/passwd", "", nil)
	assert.False(t, ok, "a path outside the working directory")
	_, ok = resolve(t, root, "../outside.svelte", "", nil)
	assert.False(t, ok, "a relative path that climbs out")

	rel, ok = resolve(t, root, "src/Card.tsx", filepath.Join(root, "web"), nil)
	require.True(t, ok, "a relative path under $sdt_projectPath")
	assert.Equal(t, "web/src/Card.tsx", rel)
}

func TestResolveSourcePathRefusesLinksOut(t *testing.T) {
	t.Parallel()
	root := sourceTree(t, "src/Real.tsx")
	outside := filepath.Join(t.TempDir(), "secret.tsx")
	require.NoError(t, os.WriteFile(outside, []byte("secret"), 0o600))
	require.NoError(t, os.Symlink(outside, filepath.Join(root, "src", "Escape.tsx")))
	require.NoError(t, os.Symlink("/dev/zero", filepath.Join(root, "src", "Zero.tsx")))
	require.NoError(t, syscall.Mkfifo(filepath.Join(root, "src", "Pipe.tsx"), 0o600))
	for _, name := range []string{"src/Escape.tsx", "src/Zero.tsx", "src/Pipe.tsx"} {
		_, ok := resolve(t, root, name, "", nil)
		assert.False(t, ok, "%s resolves to no source", name)
		_, ok = resolve(t, root, filepath.Join(root, name), "", nil)
		assert.False(t, ok, "%s as an absolute path resolves to no source", name)
	}
}

func TestSourceIndexRebuildsOnceForANewFile(t *testing.T) {
	t.Parallel()
	root := sourceTree(t, "src/Old.tsx")
	index := newSourceIndex(root)
	require.Len(t, index.lookup("src/Old.tsx"), 1)
	require.NoError(t, os.WriteFile(filepath.Join(root, "src", "New.tsx"), []byte("x"), 0o600))
	assert.Len(t, index.lookup("src/New.tsx"), 1, "a lookup that finds nothing indexes again")
	require.NoError(t, os.WriteFile(filepath.Join(root, "src", "Newer.tsx"), []byte("x"), 0o600))
	assert.Empty(t, index.lookup("src/Newer.tsx"), "it indexes again only once")
}

func TestResolveSourcePathRefusesAnEmptyPathOrRoot(t *testing.T) {
	t.Parallel()
	root := sourceTree(t, "src/App.jsx")
	for _, given := range []string{"", "   ", "/", "./", "/@fs/"} {
		_, ok := resolve(t, root, given, "", nil)
		assert.False(t, ok, "path %q", given)
	}
	_, ok := resolveSourcePath("", newSourceIndex(root), "src/App.jsx", "", nil)
	assert.False(t, ok, "a session with no working directory reads no source")
	rel, ok := resolve(t, root, "  ./src/App.jsx  ", "", nil)
	require.True(t, ok, "a path with ./ and spaces around it")
	assert.Equal(t, "src/App.jsx", rel)
}

// A suffix matches at a path boundary only, and the index leaves out
// node_modules, .git, and a directory that a symbolic link points at.
func TestResolveSourcePathMatchesWholePathElements(t *testing.T) {
	t.Parallel()
	root := sourceTree(t, "xsrc/App.jsx", ".git/src/Git.jsx", "web/node_modules/src/Dep.jsx", "outside/src/Linked.jsx")
	require.NoError(t, os.Symlink(filepath.Join(root, "outside"), filepath.Join(root, "linked")))
	_, ok := resolve(t, root, "src/App.jsx", "", nil)
	assert.False(t, ok, "xsrc/App.jsx does not end with the element src")
	rel, ok := resolve(t, root, "xsrc/App.jsx", "", nil)
	require.True(t, ok)
	assert.Equal(t, "xsrc/App.jsx", rel)
	_, ok = resolve(t, root, "src/Git.jsx", "", nil)
	assert.False(t, ok, "a file under .git")
	_, ok = resolve(t, root, "src/Dep.jsx", "", nil)
	assert.False(t, ok, "a file under node_modules")
	index := newSourceIndex(root)
	assert.Equal(t, []string{filepath.Join("outside", "src", "Linked.jsx")}, index.lookup("src/Linked.jsx"), "the walk does not enter the linked directory")
}

// A path under $sdt_projectPath that is outside the working directory falls
// back to the index; a path with a leading slash never tries the project
// path.
func TestResolveSourcePathProjectPathStaysInsideTheRoot(t *testing.T) {
	t.Parallel()
	root := sourceTree(t, "web/src/Card.tsx", "web/other/src/Card.tsx")
	outside := sourceTree(t, "src/Card.tsx")
	confirmOther := func(abs string) bool { return filepath.Base(filepath.Dir(filepath.Dir(abs))) == "other" }
	rel, ok := resolve(t, root, "src/Card.tsx", outside, confirmOther)
	require.True(t, ok, "the project path's file is outside the root, so the index resolves it")
	assert.Equal(t, "web/other/src/Card.tsx", rel)
	rel, ok = resolve(t, root, "/src/Card.tsx", filepath.Join(root, "web"), confirmOther)
	require.True(t, ok)
	assert.Equal(t, "web/other/src/Card.tsx", rel, "a dev-server path skips the project path")
	rel, ok = resolve(t, root, "src/Card.tsx", filepath.Join(root, "web"), confirmOther)
	require.True(t, ok)
	assert.Equal(t, "web/src/Card.tsx", rel, "a relative path tries the project path first")
}

// An absolute path outside the working directory, or one that is not a
// regular file, is no source. /@fs/ gives an absolute path, so it is refused
// the same way.
func TestResolveSourcePathRefusesAnAbsolutePathOutsideTheRoot(t *testing.T) {
	t.Parallel()
	root := sourceTree(t, "src/App.jsx")
	outside := sourceTree(t, "src/App.jsx")
	for _, given := range []string{filepath.Join(outside, "src", "App.jsx"), "/@fs" + filepath.Join(outside, "src", "App.jsx"), "/@fs/" + filepath.Join(root, "src")} {
		_, ok := resolve(t, root, given, "", nil)
		assert.False(t, ok, "path %q", given)
	}
}
