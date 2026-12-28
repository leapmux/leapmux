//go:build windows

package launch

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestFindExecutablesAppliesPathExtOnWindows(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	cmdFile := filepath.Join(dir, "agent.cmd")
	txtFile := filepath.Join(dir, "agent.txt")
	require.NoError(t, os.WriteFile(cmdFile, []byte("@echo off\r\n"), 0o600))
	require.NoError(t, os.WriteFile(txtFile, []byte("not executable\r\n"), 0o600))

	got := FindExecutables([]string{dir}, ".EXE;.CMD", []string{"agent"})
	assert.Equal(t, []string{cmdFile}, got)
}
