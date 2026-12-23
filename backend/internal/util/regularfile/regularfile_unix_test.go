//go:build unix

package regularfile_test

import (
	"net"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"

	"github.com/leapmux/leapmux/internal/util/regularfile"
	"github.com/leapmux/leapmux/internal/util/testutil"
)

// refusals are the calls that open path, by the name of their function. None of them may
// open a special file.
func refusals(t *testing.T, path string) map[string]func() error {
	calls := map[string]func() error{
		"Read":  func() error { _, err := regularfile.Read(path, 10); return err },
		"Write": func() error { return regularfile.Write(path, []byte("x"), 0o600) },
	}
	for name, open := range openers {
		calls[name] = func() error { _, _, err := open(t, path); return err }
	}
	return calls
}

func TestAFIFOIsRefusedWithoutAWait(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	for name := range refusals(t, "") {
		path := filepath.Join(dir, name)
		var err error
		testutil.RequireNoFIFOWait(t, path, func() { err = refusals(t, path)[name]() })
		require.ErrorIs(t, err, regularfile.ErrNotRegular, name)
		assert.NotErrorIs(t, err, regularfile.ErrDirectory)
		assert.ErrorContains(t, err, name, "the refusal states the path, and OpenIn the name below its root")
	}
}

// With a process at the other end, the open of a FIFO succeeds. The check of the descriptor
// still refuses it, and no byte enters the FIFO or leaves it.
func TestAFIFOWithAnOpenOtherEndIsRefused(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "fifo")
	require.NoError(t, unix.Mkfifo(path, 0o600))
	other, err := os.OpenFile(path, os.O_RDWR|unix.O_NONBLOCK, 0)
	require.NoError(t, err)
	defer func() { _ = other.Close() }()
	_, err = other.WriteString("queued")
	require.NoError(t, err)
	for name, call := range refusals(t, path) {
		assert.ErrorIs(t, call(), regularfile.ErrNotRegular, name)
	}
	got := make([]byte, 32)
	n, err := other.Read(got)
	require.NoError(t, err)
	assert.Equal(t, "queued", string(got[:n]))
}

func TestASocketAndADeviceAreRefused(t *testing.T) {
	t.Parallel()
	dir := testutil.ShortTempDir(t, "regularfile")
	socket := filepath.Join(dir, "socket")
	listener, err := net.Listen("unix", socket)
	require.NoError(t, err)
	defer func() { _ = listener.Close() }()
	for name, call := range refusals(t, socket) {
		assert.ErrorIs(t, call(), regularfile.ErrNotRegular, "%s of a socket", name)
	}

	// A clone can hold a link to a device. OpenIn refuses it already for its target
	// outside the root.
	device := filepath.Join(dir, "device")
	require.NoError(t, os.Symlink("/dev/null", device))
	for name, call := range refusals(t, device) {
		if name == "OpenIn" {
			assert.Error(t, call())
			continue
		}
		assert.ErrorIs(t, call(), regularfile.ErrNotRegular, "%s of a device", name)
	}
}

// A sparse file of 1 TiB takes no space, and a read of all of it would end the test. Windows
// allocates the whole length, so this case runs on Unix alone.
func TestReadStopsBehindTheLimit(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "sparse")
	require.NoError(t, os.WriteFile(path, []byte("head"), 0o600))
	require.NoError(t, os.Truncate(path, 1<<40))
	data, err := regularfile.Read(path, 1<<10)
	require.ErrorIs(t, err, regularfile.ErrTooLarge)
	assert.Empty(t, data)
}
