package launch

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/util/testutil"
)

func TestFindExecutablesOrdersMatchesAndSkipsInvalidDirectories(t *testing.T) {
	t.Parallel()

	firstDir := t.TempDir()
	secondDir := t.TempDir()
	absentDir := filepath.Join(t.TempDir(), "absent")

	name := "tool"
	firstFile := filepath.Join(firstDir, name)
	secondFile := filepath.Join(secondDir, name)
	if runtime.GOOS == "windows" {
		firstFile += ".cmd"
		secondFile += ".cmd"
	}
	testutil.WriteExecutable(t, firstFile, "#!/bin/sh\nexit 0\n")
	testutil.WriteExecutable(t, secondFile, "#!/bin/sh\nexit 0\n")

	got := FindExecutables(
		[]string{"", "relative/dir", absentDir, firstDir, firstDir, secondDir, filepath.Join(firstDir, ".")},
		".EXE;.CMD",
		[]string{name},
	)
	assert.Equal(t, []string{firstFile, secondFile}, got)
}

func TestFindExecutablesWindowsPathExtPriorityAndEmptyInputs(t *testing.T) {
	t.Parallel()

	assert.Nil(t, findExecutables(nil, ".EXE;.CMD", []string{"codex"}, true))
	assert.Nil(t, findExecutables([]string{t.TempDir()}, ".EXE;.CMD", nil, true))
	assert.Nil(t, findExecutables([]string{t.TempDir()}, ".EXE;.CMD", []string{"../bad"}, true))

	dir := t.TempDir()
	cmdFile := filepath.Join(dir, "Codex.CMD")
	exeFile := filepath.Join(dir, "codex.exe")
	subDir := filepath.Join(dir, "codex.bat")
	require.NoError(t, os.WriteFile(cmdFile, []byte("@echo off\r\n"), 0o600))
	require.NoError(t, os.WriteFile(exeFile, []byte("exe"), 0o600))
	require.NoError(t, os.Mkdir(subDir, 0o700))

	got := findExecutables([]string{dir}, ".EXE;.CMD;.BAT", []string{"codex"}, true)
	assert.Equal(t, []string{exeFile, cmdFile}, got)

	// Bare "." and illegal Windows filename characters in PATHEXT must be ignored,
	// falling back to default extensions when no valid entry remains.
	dotFile := filepath.Join(dir, "codex.")
	require.NoError(t, os.WriteFile(dotFile, []byte("dot"), 0o600))
	gotInvalid := findExecutables([]string{dir}, `.;.exe/bad;.cmd\x`, []string{"codex"}, true)
	assert.Equal(t, []string{exeFile, cmdFile}, gotInvalid)
}
