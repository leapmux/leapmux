//go:build unix

package commandcode

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
)

func TestNoFileOfCommandCodeHoldsTheWorker(t *testing.T) {
	t.Parallel()
	for file, read := range map[string]func(home string) bool{
		"auth.json":   func(home string) bool { _, ok := readCommandCodeAuth(home); return ok },
		"config.json": func(home string) bool { return resolveLocalOnly(home, agenttest.FixtureEnv(nil)) },
	} {
		t.Run(file, func(t *testing.T) {
			t.Parallel()
			home := t.TempDir()
			path := filepath.Join(home, ".commandcode", file)
			require.NoError(t, os.Mkdir(filepath.Dir(path), 0o700))
			found := true
			testutil.RequireNoFIFOWait(t, path, func() { found = read(home) })
			assert.False(t, found)
		})
	}
}
