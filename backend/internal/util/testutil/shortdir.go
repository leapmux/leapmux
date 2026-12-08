package testutil

import (
	"os"
	"runtime"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/util/useronly"
)

// ShortTempDir creates an account-private directory with a short path, and
// removes it when the test ends. pattern is the prefix of its name, as
// os.MkdirTemp takes it.
//
// A Unix socket path has a limit of about 104 bytes. t.TempDir() holds the
// name of the test, so a socket path under it can pass the limit. On Unix the
// directory lies in /tmp, because macOS puts $TMPDIR in a /var/folders path
// that alone takes about half of the limit. The path keeps the /tmp
// spelling, and a bind measures the path as given, so the path stays short
// although /tmp is a symlink to /private/tmp on macOS. On Windows the
// directory lies in os.TempDir().
func ShortTempDir(t testing.TB, pattern string) string {
	t.Helper()
	parent := "/tmp"
	if runtime.GOOS == "windows" {
		parent = os.TempDir()
	}
	dir, err := useronly.MkdirTemp(parent, pattern)
	require.NoError(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir
}
