//go:build unix

package terminal

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/coder/quartz"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/controlenv"
	"github.com/leapmux/leapmux/util/repopaths"
)

// A terminal that the Worker spawns with remote control runs the Worker's own
// CLI for a bare `leapmux`, ahead of a `leapmux` that the user installed on the
// Worker's PATH.
//
// The shell is a script that reports its environment and exits. A real login
// shell would run the profile of this machine first, which can move the entry
// (macOS path_helper) or drop it (Debian's /etc/profile assigns PATH), so the
// result would depend on the machine. The script receives exactly what the
// PTY spawn gives.
func TestTerminal_ShellRunsTheWorkerCLIByName(t *testing.T) {
	installed := t.TempDir()
	testutil.WriteExecutable(t, filepath.Join(installed, "leapmux"), "#!/bin/sh\necho installed-cli\n")
	t.Setenv("PATH", installed+":"+os.Getenv("PATH"))
	cliDir := filepath.Join(t.TempDir(), "cli-1")
	require.NoError(t, os.Mkdir(cliDir, 0o700))
	cli := filepath.Join(cliDir, "leapmux")
	testutil.WriteExecutable(t, cli, "#!/bin/sh\necho worker-cli\n")
	shell := filepath.Join(t.TempDir(), "report-shell")
	testutil.WriteExecutable(t, shell, "#!/bin/sh\n"+
		"printf '<PATH>%s</PATH>\\n' \"$PATH\"\n"+
		"printf '<CLI>%s</CLI>\\n' \"$LEAPMUX_CONTROL_CLI\"\n"+
		"printf '<RAN>%s</RAN>\\n' \"$(leapmux)\"\n")

	var mu sync.Mutex
	var output strings.Builder
	term, err := Start(context.Background(), Options{
		ID:         "test-control-cli",
		Shell:      shell,
		WorkingDir: t.TempDir(),
		ExtraEnv:   []string{"LEAPMUX_CONTROL_SOCK=unix:/fresh/sock", controlenv.CLIVariable + "=" + cli},
	}, quartz.NewReal(), func(observation Output) {
		if observation.Resize != nil {
			return
		}
		data := observation.Data

		mu.Lock()
		defer mu.Unlock()
		output.Write(data)
	})
	require.NoError(t, err)
	t.Cleanup(func() {
		term.Stop()
		term.Wait()
	})

	assertShellEventually(t, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return strings.Contains(output.String(), "</RAN>")
	}, "the shell reports its environment")

	mu.Lock()
	got := output.String()
	mu.Unlock()
	assert.Contains(t, got, "<PATH>"+cliDir+":"+installed+":", "the Worker's CLI directory comes first, and the inherited PATH follows it")
	assert.Contains(t, got, "<CLI>"+cli+"</CLI>")
	assert.Contains(t, got, "<RAN>worker-cli</RAN>", "a bare `leapmux` runs the Worker's CLI, not the installed one")
}

// A terminal in a subdirectory of a repository gets the LeapMux directory at
// the Git toplevel, never the value that the Worker inherited from a LeapMux
// tab. The exclusion at the start is best effort, so an exclude file that
// cannot be written does not stop the shell. The shell is a script, as in
// TestTerminal_ShellRunsTheWorkerCLIByName. t.Setenv keeps the test serial.
func TestTerminal_ShellGetsTheLeapMuxDirectoryOfTheRepository(t *testing.T) {
	t.Setenv(repopaths.DirVariable, "/parent/.leapmux")
	repo := testutil.NewGitRepo(t)
	sub := filepath.Join(repo, "pkg")
	require.NoError(t, os.Mkdir(sub, 0o755))
	// A regular file where the info directory belongs.
	infoDir := filepath.Join(repo, ".git", "info")
	require.NoError(t, os.RemoveAll(infoDir))
	require.NoError(t, os.WriteFile(infoDir, nil, 0o644))
	require.Error(t, repopaths.EnsureExcluded(sub), "the exclusion must fail in this repository")
	shell := filepath.Join(t.TempDir(), "report-shell")
	testutil.WriteExecutable(t, shell, "#!/bin/sh\nprintf '<DIR>%s</DIR>\\n' \"$LEAPMUX_DIR\"\n")

	var mu sync.Mutex
	var output strings.Builder
	term, err := Start(context.Background(), Options{
		ID:         "test-leapmux-dir",
		Shell:      shell,
		WorkingDir: sub,
	}, quartz.NewReal(), func(observation Output) {
		if observation.Resize != nil {
			return
		}
		mu.Lock()
		defer mu.Unlock()
		output.Write(observation.Data)
	})
	require.NoError(t, err, "the shell starts although the exclusion fails")
	t.Cleanup(func() {
		term.Stop()
		term.Wait()
	})

	assertShellEventually(t, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return strings.Contains(output.String(), "</DIR>")
	}, "the shell reports its LeapMux directory")

	mu.Lock()
	got := output.String()
	mu.Unlock()
	assert.Contains(t, got, "<DIR>"+filepath.Join(repo, ".leapmux")+"</DIR>")
}
