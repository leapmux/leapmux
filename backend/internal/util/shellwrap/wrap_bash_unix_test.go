//go:build unix

package shellwrap

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestBashInvocationSourcesExactArgumentsAfterProfile(t *testing.T) {
	shell := requireProfileShell(t, "bash", "bash")
	profile := filepath.Join(t.TempDir(), "bash-env")
	require.NoError(t, os.WriteFile(profile, []byte("function . { printf 'profile dot\\n'; }\nfunction set { printf 'profile set\\n'; }\n"), 0o600))
	t.Setenv("BASH_ENV", profile)
	parent := filepath.Join(t.TempDir(), "directory with 'quotes'")
	require.NoError(t, os.Mkdir(parent, 0o700))
	t.Setenv("TMPDIR", parent)

	const source = `printf '%s\n' "$SHELLOPTS" 'two\\slashes\'`
	prepared := &PreparedLaunch{}
	entry, err := prepared.writeBashInvocation(source)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, prepared.Close()) })
	path, found := extractBashInvocationPath(entry)
	require.True(t, found)
	require.FileExists(t, path)
	assert.NotContains(t, entry, source)
	assert.True(t, strings.HasSuffix(renderedWrapScript(t, &exec.Cmd{Args: []string{entry}}), source))

	// A real shell start on a loaded runner can outlast the ten-second window
	// of testutil.DeadlineContext, which limits mock-clock waits.
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	output, err := exec.CommandContext(ctx, shell, "-c", entry).CombinedOutput()
	require.NoError(t, err, "%s", output)
	lines := strings.Split(strings.TrimSuffix(string(output), "\n"), "\n")
	require.Len(t, lines, 2, "%s", output)
	assert.NotContains(t, strings.Split(lines[0], ":"), "posix")
	assert.Equal(t, `two\\slashes\`, lines[1])

	require.NoError(t, prepared.Close())
	_, err = os.Stat(filepath.Dir(path))
	require.ErrorIs(t, err, os.ErrNotExist)
}
