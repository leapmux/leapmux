package browser

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/tabcreation"
)

// refusedTabIDs are the ids that no per-tab path may take; the lifecycle
// tests of the service reuse the list.
var refusedTabIDs = []string{"..", "../..", "a/../b", "/abs", "", strings.Repeat("x", tabcreation.MaxTabIDBytes+1), `a\b`, "a b", "."}

func TestTabDir(t *testing.T) {
	t.Parallel()
	dataDir := filepath.Join("data", "dir")
	for _, kind := range TabDirKinds {
		got, err := TabDir(dataDir, kind, "tab-1_A")
		require.NoError(t, err)
		assert.Equal(t, filepath.Join(dataDir, "browser", string(kind), "tab-1_A"), got)
	}
	longest, err := TabDir(dataDir, TabDirUploads, strings.Repeat("x", tabcreation.MaxTabIDBytes))
	require.NoError(t, err, "an id of the maximum length is valid")
	assert.Equal(t, filepath.Join(dataDir, "browser", "uploads", strings.Repeat("x", tabcreation.MaxTabIDBytes)), longest)
	for _, id := range refusedTabIDs {
		_, err := TabDir(dataDir, TabDirUploads, id)
		assert.Error(t, err, "tab id %q", id)
	}
	_, err = TabDir(dataDir, TabDirKind("profiles"), "tab-1")
	assert.Error(t, err, "an unknown kind")
}

func TestChildDir(t *testing.T) {
	t.Parallel()
	got, err := ChildDir(filepath.Join("p", "q"), "rec-1")
	require.NoError(t, err)
	assert.Equal(t, filepath.Join("p", "q", "rec-1"), got)
	for _, id := range refusedTabIDs {
		_, err := ChildDir("parent", id)
		assert.Error(t, err, "id %q", id)
	}
}
