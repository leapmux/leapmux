package computer

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"

	"github.com/leapmux/leapmux/internal/util/testutil"
)

func TestMacOSWorkerCopy(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	source := filepath.Join(root, "Desktop.app", "Contents", "Helpers")
	binary := filepath.Join(root, "input")
	testutil.WriteExecutable(t, binary, "#!/bin/sh\nexit 0\n")
	packaged, err := StageMacOSCompanionAppBundle(source, binary)
	require.NoError(t, err)
	bundle, ok := ResolveMacOSCompanionAppBundle(packaged)
	require.True(t, ok)
	resources := filepath.Join(bundle, "Contents", "Resources")
	require.NoError(t, os.Mkdir(resources, 0o755))
	icon := filepath.Join(resources, "icon.icns")
	require.NoError(t, os.WriteFile(icon, []byte("orange"), 0o644))
	require.NoError(t, unix.Setxattr(bundle, "com.apple.quarantine", []byte("test"), 0))
	_, err = StageMacOSCompanion("", packaged)
	require.Error(t, err)
	data := t.TempDir()
	stage := func(dir string) string {
		p, err := StageMacOSCompanion(dir, packaged)
		require.NoError(t, err)
		return p
	}
	path := stage(data)
	assert.Equal(t, MacOSCompanionPath(data, packaged), path)
	other := stage(t.TempDir())
	assert.NotEqual(t, path, other)
	app := filepath.Join(data, MacOSCompanionBundleName)
	assert.Equal(t, filepath.Join(app, "Contents", "MacOS", "leapmux-computer-use"), path)
	cmd, args, ok := PrepareMacOSLaunchSpec(CompanionLaunchSpec{BinaryPath: path, SocketEndpoint: "sock"})
	require.True(t, ok)
	assert.Equal(t, "/usr/bin/open", cmd)
	assert.Equal(t, []string{"-W", "-n", "-g", "-a", app, "--args", "--socket", "sock"}, args)
	_, err = unix.Getxattr(app, "com.apple.quarantine", nil)
	assert.ErrorIs(t, err, unix.ENOATTR)
	read := func(p string) string {
		t.Helper()
		b, err := os.ReadFile(p)
		require.NoError(t, err)
		return string(b)
	}
	stat := func() os.FileInfo {
		t.Helper()
		i, err := os.Stat(path)
		require.NoError(t, err)
		return i
	}
	original := stat()
	assert.Equal(t, path, stage(data))
	assert.True(t, os.SameFile(original, stat()))
	assert.Equal(t, read(packaged), read(path))
	external, err := StageMacOSCompanion(root, path)
	require.NoError(t, err)
	assert.Equal(t, path, external)
	require.NoError(t, os.WriteFile(icon, []byte("purple"), 0o644))
	stage(data)
	assert.Equal(t, "purple", read(filepath.Join(app, "Contents", "Resources", "icon.icns")))
	assert.False(t, os.SameFile(original, stat()))
	testutil.WriteExecutable(t, packaged, "#!/bin/sh\nexit 1\n")
	stage(data)
	assert.Equal(t, read(packaged), read(path))
	assert.NotEqual(t, read(other), read(path))
	// A special file makes the copy fail after it has started writing the new bundle.
	require.NoError(t, unix.Mkfifo(filepath.Join(bundle, "incomplete"), 0o600))
	_, err = StageMacOSCompanion(data, packaged)
	require.Error(t, err)
	assert.Equal(t, read(packaged), read(path))
	entries, err := os.ReadDir(data)
	require.NoError(t, err)
	assert.Len(t, entries, 1)
}
