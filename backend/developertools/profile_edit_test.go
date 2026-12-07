package developertools

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestProfileEdit_AppendAndRemoveIdempotent(t *testing.T) {
	line := `if [ -f '/tmp/init.zsh' ]; then . '/tmp/init.zsh'; fi`

	// Append to existing file without trailing newline.
	updated, changed, err := appendProfileInclude([]byte("export FOO=1"), line)
	require.NoError(t, err)
	assert.True(t, changed)
	assert.Equal(t, "export FOO=1\n"+managedLineComment+"\n"+line+"\n", string(updated))

	// Appending a second time is a no-op.
	again, changed, err := appendProfileInclude(updated, line)
	require.NoError(t, err)
	assert.False(t, changed)
	assert.Equal(t, string(updated), string(again))

	// Removing restores original content and removes the managed comment.
	removed, changed, err := removeProfileInclude(updated, line)
	require.NoError(t, err)
	assert.True(t, changed)
	assert.Equal(t, "export FOO=1\n", string(removed))

	// Edited include line is left untouched on remove.
	edited := []byte("export FOO=1\n" + managedLineComment + "\n" + line + " # custom\n")
	kept, changed, err := removeProfileInclude(edited, line)
	require.NoError(t, err)
	assert.False(t, changed)
	assert.Equal(t, string(edited), string(kept))
}

func TestProfileEdit_PreservesBOMAndCRLF(t *testing.T) {
	line := `if (Test-Path -LiteralPath 'C:\init.ps1') { . 'C:\init.ps1' }`
	orig := append([]byte{0xef, 0xbb, 0xbf}, []byte("$x = 1\r\n")...)

	updated, changed, err := appendProfileInclude(orig, line)
	require.NoError(t, err)
	assert.True(t, changed)
	assert.Equal(t, []byte{0xef, 0xbb, 0xbf}, updated[:3])
	assert.Contains(t, string(updated[3:]), "\r\n"+managedLineComment+"\r\n"+line+"\r\n")

	removed, changed, err := removeProfileInclude(updated, line)
	require.NoError(t, err)
	assert.True(t, changed)
	assert.Equal(t, orig, removed)
}

func TestProfileSafeIO_RefusesSymlinkAndReadOnlyAndPreservesMode(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("tests Unix chmod 0444 and symlinks")
	}
	dir := t.TempDir()

	// Symlink is refused for both read and write.
	target := filepath.Join(dir, "real-rc")
	require.NoError(t, os.WriteFile(target, []byte("# target\n"), 0o644))
	link := filepath.Join(dir, ".zshrc")
	require.NoError(t, os.Symlink(target, link))

	_, _, err := readProfileNoFollow(link)
	require.Error(t, err)
	wrote, err := writeProfileSafe(link, []byte("new"))
	require.NoError(t, err)
	assert.False(t, wrote)

	// Read-only regular file (0444) inside writable directory is refused.
	ro := filepath.Join(dir, ".bashrc")
	require.NoError(t, os.WriteFile(ro, []byte("# ro\n"), 0o444))
	wrote, err = writeProfileSafe(ro, []byte("overwrite"))
	require.NoError(t, err)
	assert.False(t, wrote)
	got, err := os.ReadFile(ro)
	require.NoError(t, err)
	assert.Equal(t, "# ro\n", string(got))

	// Writable file preserves its existing mode bits (0600).
	priv := filepath.Join(dir, ".profile")
	require.NoError(t, os.WriteFile(priv, []byte("# priv\n"), 0o600))
	wrote, err = writeProfileSafe(priv, []byte("# priv\n# appended\n"))
	require.NoError(t, err)
	assert.True(t, wrote)
	info, err := os.Stat(priv)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), info.Mode().Perm())
}
