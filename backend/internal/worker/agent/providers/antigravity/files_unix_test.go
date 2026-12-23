//go:build unix

package antigravity

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/util/regularfile"
	"github.com/leapmux/leapmux/internal/util/testutil"
)

// An agent states the path of its plan, and it can replace the other files.
func TestNoFileOfAntigravityHoldsTheWorker(t *testing.T) {
	t.Parallel()
	for name, read := range map[string]func(a *Agent, path string) error{
		"the plan": func(a *Agent, path string) error { _, err := a.readPlanFile("cascade", path); return err },
		"the permission settings": func(_ *Agent, path string) error {
			_, err := readAutoPermissionSettings(path)
			return err
		},
		"the log": func(a *Agent, path string) error {
			a.logPath = path
			assert.Empty(t, lastLogLines(path, 10))
			_, err := a.liveLSEndpoint(t.Context(), "secret")
			return err
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			a, _ := testControlAgent(t)
			a.homeDir = t.TempDir()
			directory := filepath.Join(a.homeDir, ".gemini", "antigravity-cli", "brain", "cascade")
			require.NoError(t, os.MkdirAll(directory, 0o700))
			path := filepath.Join(directory, "file")
			var err error
			testutil.RequireNoFIFOWait(t, path, func() { err = read(a, path) })
			assert.ErrorIs(t, err, regularfile.ErrNotRegular)
		})
	}
}
