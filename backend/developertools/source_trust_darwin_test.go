package developertools

import (
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Model root ownership to exercise the ACL check without changing an OS account.
type rootOwnedInfo struct{ os.FileInfo }

func (i rootOwnedInfo) Sys() any {
	stat := *i.FileInfo.Sys().(*syscall.Stat_t)
	stat.Uid = 0
	return &stat
}

func TestSystemSourceChecksDarwinACL(t *testing.T) {
	file := filepath.Join(t.TempDir(), "source")
	require.NoError(t, os.WriteFile(file, []byte("source"), 0o600))
	handle, err := os.Open(file)
	require.NoError(t, err)
	defer func() { _ = handle.Close() }()
	info, err := handle.Stat()
	require.NoError(t, err)
	require.True(t, systemObjectTrusted(handle, rootOwnedInfo{info}))
	cmd := exec.CommandContext(t.Context(), "/bin/chmod", "+a", "everyone allow write", file)
	output, err := cmd.CombinedOutput()
	require.NoError(t, err, "%s", output)
	assert.False(t, systemObjectTrusted(handle, rootOwnedInfo{info}))
}
