package launch

import (
	"path/filepath"
	"runtime"
	"testing"

	"github.com/stretchr/testify/assert"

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
