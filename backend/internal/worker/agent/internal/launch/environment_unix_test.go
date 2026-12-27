//go:build unix

package launch

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/util/testutil"
)

func TestFindExecutablesSkipsNonExecutableFilesOnUnix(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	nonExec := filepath.Join(dir, "plain-tool")
	require.NoError(t, os.WriteFile(nonExec, []byte("#!/bin/sh\nexit 0\n"), 0o600))

	execFile := filepath.Join(dir, "real-tool")
	testutil.WriteExecutable(t, execFile, "#!/bin/sh\nexit 0\n")

	got := FindExecutables([]string{dir}, "", []string{"plain-tool", "real-tool"})
	assert.Equal(t, []string{execFile}, got)
}
