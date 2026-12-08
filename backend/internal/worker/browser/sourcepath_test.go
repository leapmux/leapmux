//go:build !windows

package browser

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/util/testutil"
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

func resolve(t *testing.T, root, given, project string, confirm func(sourceFile) bool) (string, bool) {
	t.Helper()
	file, ok := resolveSourcePath(root, newSourceIndex(root), given, project, confirm)
	if ok {
		require.NoError(t, file.file.Close())
	}
	return file.rel, ok
}

func TestResolveSourcePath(t *testing.T) {
	t.Parallel()
	root := sourceTree(t, "web/src/App.jsx", "a/src/App.svelte", "b/src/App.svelte", "lib/node_modules/pkg/Only.tsx", "web/src/Card.tsx")

	rel, ok := resolve(t, root, filepath.Join(root, "web/src/App.jsx"), "", nil)
	require.True(t, ok, "an absolute path is used as it is")
	assert.Equal(t, "web/src/App.jsx", rel)
	rel, ok = resolve(t, root, "/@fs"+filepath.Join(root, "web/src/App.jsx"), "", nil)
	require.True(t, ok, "/@fs/ specifies an absolute path")
	assert.Equal(t, "web/src/App.jsx", rel)

	rel, ok = resolve(t, root, "/src/App.jsx", "", nil)
	require.True(t, ok, "a dev-server path with one suffix match")
	assert.Equal(t, "web/src/App.jsx", rel)

	confirmB := func(file sourceFile) bool { return file.rel == "b/src/App.svelte" }
	rel, ok = resolve(t, root, "src/App.svelte", "", confirmB)
	require.True(t, ok, "two matches, of which one confirms")
	assert.Equal(t, "b/src/App.svelte", rel)
	_, ok = resolve(t, root, "src/App.svelte", "", func(sourceFile) bool { return false })
	assert.False(t, ok, "two matches, of which none confirms")
	_, ok = resolve(t, root, "src/App.svelte", "", func(sourceFile) bool { return true })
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

func TestResolveSourcePathKeepsTheFileThatConfirmedTheLocation(t *testing.T) {
	t.Parallel()
	root := sourceTree(t, "a/src/App.tsx", "b/src/App.tsx")
	first := filepath.Join(root, "a", "src", "App.tsx")
	require.NoError(t, os.WriteFile(first, []byte("<button>Save</button>"), 0o600))
	replacement := filepath.Join(root, "Replacement.tsx")
	require.NoError(t, os.WriteFile(replacement, []byte("<div>Different file</div>"), 0o600))
	element := sourceCheck{tag: "button", text: "Save"}
	resolved, ok := resolveSourcePath(root, newSourceIndex(root), "/src/App.tsx", "", func(file sourceFile) bool {
		if !confirmsSourceLine(file.file, 1, element) {
			return false
		}
		require.NoError(t, os.Rename(first, filepath.Join(root, "Original.tsx")))
		require.NoError(t, os.Rename(replacement, first))
		return true
	})
	require.True(t, ok)
	assert.Equal(t, "a/src/App.tsx", resolved.rel)
	defer func() { require.NoError(t, resolved.file.Close()) }()
	line, approximate := checkSourceLine(resolved.file, 1, element)
	assert.Equal(t, 1, line)
	assert.False(t, approximate, "the source check uses the same file as confirmation")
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

func TestSourceIndexRebuildsAfterCooldownForNewFiles(t *testing.T) {
	t.Parallel()
	clock := testutil.NewQuartzMock(t)
	root := sourceTree(t, "src/Old.tsx")
	index := newSourceIndexWithClock(root, clock)
	require.Len(t, index.lookup("src/Old.tsx"), 1)
	require.NoError(t, os.WriteFile(filepath.Join(root, "src", "New.tsx"), []byte("x"), 0o600))
	assert.Len(t, index.lookup("src/New.tsx"), 1, "a lookup that finds nothing indexes again")
	require.NoError(t, os.WriteFile(filepath.Join(root, "src", "Newer.tsx"), []byte("x"), 0o600))
	assert.Empty(t, index.lookup("src/Newer.tsx"), "a miss inside the cooldown does not re-walk immediately")
	clock.Advance(sourceIndexRebuildCooldown).MustWait(testutil.DeadlineContext(t))
	assert.Len(t, index.lookup("src/Newer.tsx"), 1, "a miss after the cooldown discovers newly created files")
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
	confirmOther := func(file sourceFile) bool { return file.rel == "web/other/src/Card.tsx" }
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

func TestSourceIndexSkipsImmediateSecondWalkAndFullRebuild(t *testing.T) {
	t.Parallel()
	root := sourceTree(t, "src/App.jsx")
	idx := newSourceIndex(root)

	// First lookup of a missing file walks the tree once (not twice).
	assert.Empty(t, idx.lookup("src/Missing.jsx"))
	assert.Equal(t, 1, idx.builds, "initial lookup miss must not walk twice immediately")

	// A file created afterwards is discovered by one rebuild on a subsequent lookup.
	late := filepath.Join(root, "src", "Late.jsx")
	require.NoError(t, os.WriteFile(late, []byte("export default 1\n"), 0o600))
	assert.Equal(t, []string{filepath.Join("src", "Late.jsx")}, idx.lookup("src/Late.jsx"))
	assert.Equal(t, 2, idx.builds)

	// Another missing lookup does not rebuild again.
	assert.Empty(t, idx.lookup("src/StillMissing.jsx"))
	assert.Equal(t, 2, idx.builds)

	// A full index never triggers a wasted rebuild.
	fullIdx := newSourceIndex(root)
	fullIdx.built = true
	fullIdx.full = true
	fullIdx.builds = 1
	assert.Empty(t, fullIdx.lookup("src/App.jsx"))
	assert.Equal(t, 1, fullIdx.builds, "full index must not rebuild")
}

func TestResolveSourcePathCleansDotSegments(t *testing.T) {
	t.Parallel()
	root := sourceTree(t, "src/App.tsx")
	for _, given := range []string{"/./src/App.tsx", "././src/App.tsx", "src/./App.tsx"} {
		rel, ok := resolve(t, root, given, "", nil)
		require.True(t, ok, "path %q should resolve", given)
		assert.Equal(t, "src/App.tsx", rel, "path %q", given)
	}
	for _, given := range []string{"/../src/App.tsx", "src/../App.tsx"} {
		_, ok := resolve(t, root, given, "", nil)
		assert.False(t, ok, "path %q with parent traversal must be refused", given)
	}
}

func TestSourceIndexWalksSymlinkedRoot(t *testing.T) {
	t.Parallel()
	realRoot := sourceTree(t, "web/src/App.tsx")
	linkParent := t.TempDir()
	linkRoot := filepath.Join(linkParent, "workspace-link")
	require.NoError(t, os.Symlink(realRoot, linkRoot))

	idx := newSourceIndex(linkRoot)
	assert.Equal(t, []string{filepath.Join("web", "src", "App.tsx")}, idx.lookup("src/App.tsx"))

	rel, ok := resolve(t, linkRoot, "/src/App.tsx", "", nil)
	require.True(t, ok, "symlinked working directory must index and resolve suffix paths")
	assert.Equal(t, "web/src/App.tsx", rel)
}
