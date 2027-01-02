//go:build windows

package execfile

import (
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/windows"
)

// A virus scanner or an indexer opens a program for a moment without the right to
// delete it, and Windows then refuses the rename.
func TestReplace_WaitsForAProcessThatHoldsTheOldProgram(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	path := filepath.Join(dir, "program.exe")
	require.NoError(t, os.WriteFile(path, []byte("original"), 0o600))
	name, err := windows.UTF16PtrFromString(path)
	require.NoError(t, err)
	scanner, err := windows.CreateFile(name, windows.GENERIC_READ, windows.FILE_SHARE_READ, nil,
		windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
	require.NoError(t, err)
	closed := make(chan error, 1)

	require.NoError(t, Replace(path, 0o755, func(w io.Writer) error {
		// The scanner closes the file after the first attempt to rename.
		time.AfterFunc(200*time.Millisecond, func() { closed <- windows.CloseHandle(scanner) })
		_, err := io.WriteString(w, "replacement")
		return err
	}))
	require.NoError(t, <-closed)
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, "replacement", string(data))
	onlyFile(t, dir, "program.exe")
}
