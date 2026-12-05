package browser

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestViteSourcePath(t *testing.T) {
	t.Parallel()
	for input, want := range map[string]string{
		"Users/dev/App.jsx":        "/Users/dev/App.jsx",
		"/Users/dev/App.jsx":       "/Users/dev/App.jsx",
		"C:/dev/App.jsx":           "C:/dev/App.jsx",
		"//host/share/dev/App.jsx": "//host/share/dev/App.jsx",
	} {
		assert.Equal(t, want, viteSourcePath(input), input)
	}
}

func TestResolveViteSourcePathOnTheHost(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	file := filepath.Join(root, "App.jsx")
	require.NoError(t, os.WriteFile(file, []byte("<button />"), 0o600))
	urlPath := "/@fs/" + strings.TrimPrefix(filepath.ToSlash(file), "/")
	resolved, ok := resolveSourcePath(root, newSourceIndex(root), urlPath, "", nil)
	require.True(t, ok)
	defer func() { require.NoError(t, resolved.file.Close()) }()
	assert.Equal(t, "App.jsx", resolved.rel)
	assert.True(t, confirmsSourceLine(resolved.file, 1, sourceCheck{tag: "button"}))
}

func TestOpenSourceCandidateRefusesAFileThatChangedIdentity(t *testing.T) {
	t.Parallel()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	path := filepath.Join(dir, "App.jsx")
	replacement := filepath.Join(dir, "Replacement.jsx")
	require.NoError(t, os.WriteFile(path, []byte("<button />"), 0o600))
	require.NoError(t, os.WriteFile(replacement, []byte("<div />"), 0o600))
	root, err := os.OpenRoot(dir)
	require.NoError(t, err)
	defer func() { require.NoError(t, root.Close()) }()
	candidate, ok := checkSourcePath(root, path)
	require.True(t, ok)
	require.NoError(t, os.Rename(path, filepath.Join(dir, "Original.jsx")))
	require.NoError(t, os.Rename(replacement, path))
	file, ok := candidate.open(root)
	if ok {
		require.NoError(t, file.file.Close())
	}
	assert.False(t, ok)
}
