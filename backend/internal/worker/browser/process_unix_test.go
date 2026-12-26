//go:build !windows

package browser

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/util/testutil"
)

// startWithRunDir starts a process that creates dir again after a moment, as a
// Chromium child does that the browser started just before it died. argument is
// the last argument of its command line. The returned channel gets the result
// of its end.
func startWithRunDir(t *testing.T, dir, argument string) <-chan error {
	t.Helper()
	// Block in the shell builtin `read` instead of `exec sleep`, so the process
	// keeps `argument` in its command line even if `sleep 0.3` finishes before
	// releaseRunDir scans the process table.
	cmd := exec.Command("/bin/sh", "-c", `sleep 0.3; mkdir -p "$1"; read line`, "sh", dir, argument)
	stdin, err := cmd.StdinPipe()
	require.NoError(t, err)
	require.NoError(t, cmd.Start())
	ended := make(chan error, 1)
	go func() { ended <- cmd.Wait() }()
	t.Cleanup(func() {
		_ = stdin.Close()
		_ = cmd.Process.Kill()
	})
	return ended
}

// A browser that dies can leave a child behind that it just started. The child
// has no parent any more, and it creates the user data directory again when it
// starts. So the release ends each process of the directory before it removes
// the directory.
func TestRemoveRunDirEndsAChildThatOutlivedTheBrowser(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(t.TempDir(), "run")
	require.NoError(t, os.Mkdir(dir, 0o700))
	ended := startWithRunDir(t, dir, "--user-data-dir="+dir)

	(&browserProcess{runDir: dir}).releaseRunDir()
	require.Error(t, testutil.Receive(t, ended, "the child to end"), "the child ends by a signal")
	<-time.After(500 * time.Millisecond)
	assert.NoDirExists(t, dir, "nothing creates the directory again")
}

// Only the browser's own flag proves that a process belongs to the directory.
// A person can read the directory with another program at that time.
func TestRemoveRunDirLeavesOtherProcessesAlone(t *testing.T) {
	t.Parallel()
	parent := t.TempDir()
	dir := filepath.Join(parent, "run")
	require.NoError(t, os.Mkdir(dir, 0o700))
	for name, argument := range map[string]string{
		"a path as an argument":       dir,
		"the directory of another id": "--user-data-dir=" + dir + "2",
	} {
		ended := startWithRunDir(t, filepath.Join(parent, "other"), argument)
		(&browserProcess{runDir: dir}).releaseRunDir()
		select {
		case err := <-ended:
			t.Errorf("%s: the process ended: %v", name, err)
		case <-time.After(100 * time.Millisecond):
		}
	}
}
