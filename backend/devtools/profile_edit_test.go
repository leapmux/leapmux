package devtools

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"

	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestProfileEdit_AppendAndRemoveIdempotent(t *testing.T) {
	line := `if [ -f '/tmp/init.zsh' ]; then . '/tmp/init.zsh'; fi`

	// Append to existing file without trailing newline.
	updated, changed, err := syncProfileInclude([]byte("export FOO=1"), pb.SetupShell_SETUP_SHELL_ZSH, line, "", `/tmp/init.zsh`)
	require.NoError(t, err)
	assert.True(t, changed)
	assert.Equal(t, "export FOO=1\n"+managedLineComment+"\n"+line+"\n", string(updated))

	// Appending a second time is a no-op.
	again, changed, err := syncProfileInclude(updated, pb.SetupShell_SETUP_SHELL_ZSH, line, "", `/tmp/init.zsh`)
	require.NoError(t, err)
	assert.False(t, changed)
	assert.Equal(t, string(updated), string(again))

	// Removing restores original content and removes the managed comment.
	removed, changed, err := removeProfileInclude(updated, pb.SetupShell_SETUP_SHELL_ZSH, line, "", `/tmp/init.zsh`, false)
	require.NoError(t, err)
	assert.True(t, changed)
	assert.Equal(t, "export FOO=1\n", string(removed))

	// Edited include line is left untouched on remove.
	edited := []byte("export FOO=1\n" + managedLineComment + "\n" + line + " # custom\n")
	kept, changed, err := removeProfileInclude(edited, pb.SetupShell_SETUP_SHELL_ZSH, line, "", `/tmp/init.zsh`, false)
	require.NoError(t, err)
	assert.False(t, changed)
	assert.Equal(t, string(edited), string(kept))
}

func TestProfileEdit_PreservesBOMAndCRLF(t *testing.T) {
	line := `if (Test-Path -LiteralPath 'C:\init.ps1') { . 'C:\init.ps1' }`
	orig := append([]byte{0xef, 0xbb, 0xbf}, []byte("$x = 1\r\n")...)

	updated, changed, err := syncProfileInclude(orig, pb.SetupShell_SETUP_SHELL_POWERSHELL, line, "", `C:\init.ps1`)
	require.NoError(t, err)
	assert.True(t, changed)
	assert.Equal(t, []byte{0xef, 0xbb, 0xbf}, updated[:3])
	assert.Contains(t, string(updated[3:]), "\r\n"+managedLineComment+"\r\n"+line+"\r\n")

	removed, changed, err := removeProfileInclude(updated, pb.SetupShell_SETUP_SHELL_POWERSHELL, line, "", `C:\init.ps1`, false)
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
	h, a := newTestHost(t)
	original := []byte("original")
	path := filepath.Join(a.Home, ".zshrc")
	require.NoError(t, os.WriteFile(path, original, 0o600))
	calls := 0
	fail := func(string, []byte) (bool, error) { calls++; return false, os.ErrPermission }
	_, err = applyProfileEdit(a, path, original, original, true, false, h.cfg.Now(), fail)
	require.NoError(t, err)
	assert.NoDirExists(t, backupDirectory(a))
	require.NoError(t, os.MkdirAll(a.stateRoot(), 0o700))
	require.NoError(t, os.WriteFile(backupDirectory(a), nil, 0o600))
	_, err = applyProfileEdit(a, path, original, nil, true, false, h.cfg.Now(), fail)
	require.Error(t, err)
	assert.Zero(t, calls)
	require.NoError(t, os.Remove(backupDirectory(a)))
	_, err = applyProfileEdit(a, path, original, nil, true, false, h.cfg.Now(), fail)
	require.ErrorIs(t, err, os.ErrPermission)
	assert.Equal(t, 1, calls)
	backups, err := filepath.Glob(filepath.Join(backupDirectory(a), "*", ".zshrc"))
	require.NoError(t, err)
	require.Len(t, backups, 1)
	for _, file := range []string{path, backups[0]} {
		got, err := os.ReadFile(file)
		require.NoError(t, err)
		assert.Equal(t, original, got)
	}

}

func TestMatchesManagedIncludeLine_ShellFormatsAndRejections(t *testing.T) {
	t.Parallel()

	currentZsh := `if [ -f "$HOME/.local/share/leapmux/shell/init.zsh" ]; then . "$HOME/.local/share/leapmux/shell/init.zsh"; fi`
	currentBash := `if [ -f "$HOME/.local/share/leapmux/shell/init.bash" ]; then . "$HOME/.local/share/leapmux/shell/init.bash"; fi`
	currentPS := `if (Test-Path -LiteralPath (Join-Path $HOME '.local\share\leapmux\shell\init.ps1')) { . (Join-Path $HOME '.local\share\leapmux\shell\init.ps1') }`
	currentNu := `source "/Users/alice/.local/share/leapmux/shell/init.nu"`

	for _, tc := range []struct {
		name    string
		shell   pb.SetupShell
		current string
		line    string
		want    bool
	}{
		{
			name: "zsh exact match", shell: pb.SetupShell_SETUP_SHELL_ZSH, current: currentZsh,
			line: currentZsh, want: true,
		},
		{
			name: "zsh literal home path", shell: pb.SetupShell_SETUP_SHELL_ZSH, current: currentZsh,
			line: `if [ -f '/Users/alice/.local/share/leapmux/shell/init.zsh' ]; then . '/Users/alice/.local/share/leapmux/shell/init.zsh'; fi`, want: true,
		},
		{
			name: "zsh literal path with apostrophe", shell: pb.SetupShell_SETUP_SHELL_ZSH, current: currentZsh,
			line: `if [ -f '/Users/O'\''Brien/.local/share/leapmux/shell/init.zsh' ]; then . '/Users/O'\''Brien/.local/share/leapmux/shell/init.zsh'; fi`, want: true,
		},
		{
			name: "zsh $HOME path with escaped metacharacters", shell: pb.SetupShell_SETUP_SHELL_ZSH, current: currentZsh,
			line: `if [ -f "$HOME/dir \"\$X\" \` + "`id\\` \\\\x/leapmux/shell/init.zsh\" ]; then . \"$HOME/dir \\\"\\$X\\\" \\`id\\` \\\\x/leapmux/shell/init.zsh\"; fi", want: true,
		},
		{
			name: "zsh direct $HOME/leapmux/shell path", shell: pb.SetupShell_SETUP_SHELL_ZSH, current: currentZsh,
			line: `if [ -f "$HOME/leapmux/shell/init.zsh" ]; then . "$HOME/leapmux/shell/init.zsh"; fi`, want: true,
		},
		{
			name: "zsh rejects trailing comment", shell: pb.SetupShell_SETUP_SHELL_ZSH, current: currentZsh,
			line: `if [ -f '/Users/alice/.local/share/leapmux/shell/init.zsh' ]; then . '/Users/alice/.local/share/leapmux/shell/init.zsh'; fi # custom`, want: false,
		},
		{
			name: "zsh rejects mismatched pair", shell: pb.SetupShell_SETUP_SHELL_ZSH, current: currentZsh,
			line: `if [ -f '/a/leapmux/shell/init.zsh' ]; then . '/b/leapmux/shell/init.zsh'; fi`, want: false,
		},
		{
			name: "zsh rejects bash init file", shell: pb.SetupShell_SETUP_SHELL_ZSH, current: currentZsh,
			line: `if [ -f '/Users/alice/.local/share/leapmux/shell/init.bash' ]; then . '/Users/alice/.local/share/leapmux/shell/init.bash'; fi`, want: false,
		},
		{
			name: "zsh rejects unrelated init.zsh path", shell: pb.SetupShell_SETUP_SHELL_ZSH, current: currentZsh,
			line: `if [ -f '/Users/alice/my-scripts/init.zsh' ]; then . '/Users/alice/my-scripts/init.zsh'; fi`, want: false,
		},
		{
			name: "zsh rejects unescaped single quote breakout", shell: pb.SetupShell_SETUP_SHELL_ZSH, current: currentZsh,
			line: `if [ -f '/a' && true '/leapmux/shell/init.zsh' ]; then . '/a' && true '/leapmux/shell/init.zsh'; fi`, want: false,
		},
		{
			name: "zsh rejects unescaped double quote in $HOME expr", shell: pb.SetupShell_SETUP_SHELL_ZSH, current: currentZsh,
			line: `if [ -f "$HOME/a" && true "/leapmux/shell/init.zsh" ]; then . "$HOME/a" && true "/leapmux/shell/init.zsh"; fi`, want: false,
		},
		{
			name: "zsh rejects unescaped dollar in $HOME expr", shell: pb.SetupShell_SETUP_SHELL_ZSH, current: currentZsh,
			line: `if [ -f "$HOME/$OTHER/leapmux/shell/init.zsh" ]; then . "$HOME/$OTHER/leapmux/shell/init.zsh"; fi`, want: false,
		},
		{
			name: "zsh rejects unknown escape in $HOME expr", shell: pb.SetupShell_SETUP_SHELL_ZSH, current: currentZsh,
			line: `if [ -f "$HOME/\n/leapmux/shell/init.zsh" ]; then . "$HOME/\n/leapmux/shell/init.zsh"; fi`, want: false,
		},
		{
			name: "bash literal path matches bash", shell: pb.SetupShell_SETUP_SHELL_BASH, current: currentBash,
			line: `if [ -f '/opt/xdg/leapmux/shell/init.bash' ]; then . '/opt/xdg/leapmux/shell/init.bash'; fi`, want: true,
		},
		{
			name: "powershell literal Windows data path with typographic quote", shell: pb.SetupShell_SETUP_SHELL_POWERSHELL, current: currentPS,
			line: `if (Test-Path -LiteralPath 'C:\Users\O’’Brien\AppData\Local\leapmux\data\shell\init.ps1') { . 'C:\Users\O’’Brien\AppData\Local\leapmux\data\shell\init.ps1' }`, want: true,
		},
		{
			name: "powershell Join-Path alternate spelling", shell: pb.SetupShell_SETUP_SHELL_POWERSHELL, current: currentPS,
			line: `if (Test-Path -LiteralPath (Join-Path $HOME 'AppData\Local\leapmux\data\shell\init.ps1')) { . (Join-Path $HOME 'AppData\Local\leapmux\data\shell\init.ps1') }`, want: true,
		},
		{
			name: "powershell rejects undoubled typographic quote", shell: pb.SetupShell_SETUP_SHELL_POWERSHELL, current: currentPS,
			line: `if (Test-Path -LiteralPath 'C:\Users\O’Brien\leapmux\shell\init.ps1') { . 'C:\Users\O’Brien\leapmux\shell\init.ps1' }`, want: false,
		},
		{
			name: "powershell rejects trailing comment", shell: pb.SetupShell_SETUP_SHELL_POWERSHELL, current: currentPS,
			line: currentPS + " # custom", want: false,
		},
		{
			name: "nushell alternate Windows escaped path", shell: pb.SetupShell_SETUP_SHELL_NUSHELL, current: currentNu,
			line: `source "C:\\Users\\alice\\AppData\\Local\\leapmux\\data\\shell\\init.nu"`, want: true,
		},
		{
			name: "nushell rejects trailing comment", shell: pb.SetupShell_SETUP_SHELL_NUSHELL, current: currentNu,
			line: currentNu + " # custom", want: false,
		},
		{
			name: "nushell rejects unescaped quote", shell: pb.SetupShell_SETUP_SHELL_NUSHELL, current: currentNu,
			line: `source "/a" "/leapmux/shell/init.nu"`, want: false,
		},
		{
			name: "elvish matches exact use leapmux only", shell: pb.SetupShell_SETUP_SHELL_ELVISH, current: "use leapmux",
			line: "use leapmux", want: true,
		},
		{
			name: "elvish rejects customized line", shell: pb.SetupShell_SETUP_SHELL_ELVISH, current: "use leapmux",
			line: "use leapmux # custom", want: false,
		},
		{
			name: "empty line never matches", shell: pb.SetupShell_SETUP_SHELL_ZSH, current: currentZsh,
			line: "   ", want: false,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tc.want, matchesManagedIncludeLine(tc.shell, tc.line, tc.current))
		})
	}
}

func TestProfileEdit_SyncDeduplicatesAndPreservesStructure(t *testing.T) {
	t.Parallel()

	currentZsh := `if [ -f "$HOME/.local/share/leapmux/shell/init.zsh" ]; then . "$HOME/.local/share/leapmux/shell/init.zsh"; fi`
	oldZsh := `if [ -f '/Users/alice/.local/share/leapmux/shell/init.zsh' ]; then . '/Users/alice/.local/share/leapmux/shell/init.zsh'; fi`
	xdgZsh := `if [ -f '/opt/xdg/leapmux/shell/init.zsh' ]; then . '/opt/xdg/leapmux/shell/init.zsh'; fi`

	t.Run("back-to-back duplicate lines under one comment keep the single comment", func(t *testing.T) {
		t.Parallel()
		raw := []byte("export A=1\n" + managedLineComment + "\n" + oldZsh + "\n" + currentZsh + "\n")
		got, changed, err := syncProfileInclude(raw, pb.SetupShell_SETUP_SHELL_ZSH, currentZsh, "/Users/alice", `/Users/alice/.local/share/leapmux/shell/init.zsh`)
		require.NoError(t, err)
		assert.True(t, changed)
		assert.Equal(t, "export A=1\n"+managedLineComment+"\n"+currentZsh+"\n", string(got))
	})

	t.Run("preserves the other XDG root and an edited line on sync and removal", func(t *testing.T) {
		t.Parallel()
		const initPath = "/Users/alice/.local/share/leapmux/shell/init.zsh"
		prefix := "export A=1\n"
		preserved := "export MID=1\r\n" + managedLineComment + "\r\n" + xdgZsh + "\r\n" +
			"export END=1\n" + currentZsh + " # keep my edit\n"
		raw := []byte(prefix + managedLineComment + "\n" + oldZsh + "\n" + preserved +
			managedLineComment + "\n" + currentZsh + "\n")
		got, changed, err := syncProfileInclude(raw, pb.SetupShell_SETUP_SHELL_ZSH, currentZsh, "/Users/alice", initPath)
		require.NoError(t, err)
		assert.True(t, changed)
		assert.Equal(t, prefix+managedLineComment+"\n"+currentZsh+"\n"+preserved, string(got))

		removed, changed, err := removeProfileInclude(got, pb.SetupShell_SETUP_SHELL_ZSH, currentZsh, "/Users/alice", initPath, true)
		require.NoError(t, err)
		assert.True(t, changed)
		assert.Equal(t, prefix+preserved, string(removed))
	})

	t.Run("powershell BOM and CRLF preserved when replacing literal path and removing duplicates", func(t *testing.T) {
		t.Parallel()
		currentPS := `if (Test-Path -LiteralPath (Join-Path $HOME '.local\share\leapmux\shell\init.ps1')) { . (Join-Path $HOME '.local\share\leapmux\shell\init.ps1') }`
		oldPS := `if (Test-Path -LiteralPath 'C:\Users\alice\.local\share\leapmux\shell\init.ps1') { . 'C:\Users\alice\.local\share\leapmux\shell\init.ps1' }`
		body := "$x = 1\r\n" + managedLineComment + "\r\n" + oldPS + "\r\n" + managedLineComment + "\r\n" + currentPS + "\r\n"
		raw := append([]byte{0xef, 0xbb, 0xbf}, []byte(body)...)

		got, changed, err := syncProfileInclude(raw, pb.SetupShell_SETUP_SHELL_POWERSHELL, currentPS, `C:\Users\alice`, `C:\Users\alice\.local\share\leapmux\shell\init.ps1`)
		require.NoError(t, err)
		assert.True(t, changed)
		assert.Equal(t, []byte{0xef, 0xbb, 0xbf}, got[:3])
		assert.Equal(t, "$x = 1\r\n"+managedLineComment+"\r\n"+currentPS+"\r\n", string(got[3:]))
	})

	t.Run("empty and invalid encodings report accurate state and errors", func(t *testing.T) {
		t.Parallel()
		st, err := inspectProfileInclude(nil, pb.SetupShell_SETUP_SHELL_ZSH, currentZsh, "/Users/alice", `/Users/alice/.local/share/leapmux/shell/init.zsh`)
		require.NoError(t, err)
		assert.False(t, st.hasManaged)
		assert.True(t, st.needsSync)

		invalid := []byte{0xff, 0x00, 0xfe}
		_, err = inspectProfileInclude(invalid, pb.SetupShell_SETUP_SHELL_ZSH, currentZsh, "/Users/alice", `/Users/alice/.local/share/leapmux/shell/init.zsh`)
		require.Error(t, err)
		_, _, err = syncProfileInclude(invalid, pb.SetupShell_SETUP_SHELL_ZSH, currentZsh, "/Users/alice", `/Users/alice/.local/share/leapmux/shell/init.zsh`)
		require.Error(t, err)
		_, _, err = removeProfileInclude(invalid, pb.SetupShell_SETUP_SHELL_ZSH, currentZsh, "/Users/alice", `/Users/alice/.local/share/leapmux/shell/init.zsh`, false)
		require.Error(t, err)
	})

	t.Run("matches equivalent path spellings with redundant separators", func(t *testing.T) {
		t.Parallel()
		const initPath = "/Users/alice/.local/share/leapmux/shell/init.zsh"
		redundantLiteral := `if [ -f '/Users/alice//.local/share/leapmux/shell/init.zsh' ]; then . '/Users/alice//.local/share/leapmux/shell/init.zsh'; fi`
		redundantHome := `if [ -f "$HOME/.local//share/leapmux/shell/init.zsh" ]; then . "$HOME/.local//share/leapmux/shell/init.zsh"; fi`
		raw := []byte("export A=1\n" + managedLineComment + "\n" + redundantLiteral + "\n" + managedLineComment + "\n" + redundantHome + "\n")

		got, changed, err := syncProfileInclude(raw, pb.SetupShell_SETUP_SHELL_ZSH, currentZsh, "/Users/alice", initPath)
		require.NoError(t, err)
		assert.True(t, changed)
		assert.Equal(t, "export A=1\n"+managedLineComment+"\n"+currentZsh+"\n", string(got))

		removed, changed, err := removeProfileInclude([]byte("export A=1\n"+managedLineComment+"\n"+redundantLiteral+"\n"), pb.SetupShell_SETUP_SHELL_ZSH, currentZsh, "/Users/alice", initPath, true)
		require.NoError(t, err)
		assert.True(t, changed)
		assert.Equal(t, "export A=1\n", string(removed))
	})
}
