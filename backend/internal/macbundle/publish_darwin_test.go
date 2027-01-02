package macbundle

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"
)

func TestCloneOrCopy(t *testing.T) {
	t.Parallel()
	for _, fallback := range []bool{true, false} {
		source := t.TempDir()
		dest := filepath.Join(t.TempDir(), "app")
		file := filepath.Join(source, "Info.plist")
		require.NoError(t, os.WriteFile(file, []byte("data"), 0644))
		require.NoError(t, unix.Setxattr(file, "com.apple.quarantine", []byte("fixture"), 0))
		called := false
		require.NoError(t, copyBundle(source, dest, func(a, b string, flags int) error {
			called = true
			if fallback {
				return unix.EXDEV
			}
			return unix.Clonefile(a, b, flags)
		}))
		require.True(t, called)
		same, err := sameBundle(source, dest)
		require.NoError(t, err)
		require.True(t, same)
		_, err = unix.Getxattr(filepath.Join(dest, "Info.plist"), "com.apple.quarantine", nil)
		require.ErrorIs(t, err, unix.ENOATTR)
	}
}
