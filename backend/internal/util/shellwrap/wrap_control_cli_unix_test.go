//go:build unix

package shellwrap

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// An interactive shell with job control on puts each child that it forks into
// a process group of its own, and the child calls setpgid for itself too. bash
// 3.2, which is /bin/sh and /bin/bash on macOS, keeps job control on without a
// terminal, and that call of the child fails there now and then with EPERM.
// bash then prints "child setpgid (...): Operation not permitted" before the
// child applies the redirections of its command, so a redirection of the
// subshell alone does not discard it. The step forks one subshell to test
// whether PATH is readonly, and the step must print nothing, whatever that
// fork prints.
func TestWrapControlCLIStepDiscardsWhatItsForkPrints(t *testing.T) {
	t.Parallel()
	const cliVar = "LEAPMUX_TEST_CONTROL_CLI"
	const shells, stepsPerShell = 100, 50
	for _, name := range []string{"sh", "bash", "ash", "dash", "ksh", "zsh"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			shell := requireProfileShell(t, name, name)
			cliPath := filepath.Join(t.TempDir(), "cli-1", "leapmux")
			require.NoError(t, os.MkdirAll(filepath.Dir(cliPath), 0o700))
			home := t.TempDir()
			env := append(homeEnv(home), "PATH=/usr/bin:/bin")
			ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
			defer cancel()

			mode, _, err := runLoginShell(ctx, shell, "case $- in *m*) printf on;; *) printf off;; esac", home, env)
			require.NoError(t, err)
			if mode != "on" {
				t.Skipf("%s turns job control off without a terminal, so it puts no child into a group of its own", shell)
			}

			script := posixProtocolSetup(name, runtime.GOOS) + fmt.Sprintf("__lm_test_step=0\nwhile [ \"$__lm_test_step\" -lt %d ]; do\n%s__lm_test_step=$((__lm_test_step + 1))\ndone\n",
				stepsPerShell, posixReprependControlCLI(name, cliVar))
			_, baseline, err := runLoginShell(ctx, shell, script, home, env)
			require.NoError(t, err)

			withCLI := append(slices.Clone(env), cliVar+"="+cliPath)
			stderrs := make([]string, shells)
			errs := make([]error, shells)
			slots := make(chan struct{}, runtime.NumCPU())
			var wg sync.WaitGroup
			for index := range shells {
				wg.Go(func() {
					slots <- struct{}{}
					defer func() { <-slots }()
					_, stderrs[index], errs[index] = runLoginShell(ctx, shell, script, home, withCLI)
				})
			}
			wg.Wait()

			require.NoError(t, errors.Join(errs...))
			for index, stderr := range stderrs {
				assert.Equal(t, baseline, stderr, "shell %d of %d", index+1, shells)
			}
		})
	}
}

func runLoginShell(ctx context.Context, shell, script, dir string, env []string) (string, string, error) {
	cmd, err := NewShellCommand(ctx, shell, true, script, dir, env)
	if err != nil {
		return "", "", err
	}
	var stdout, stderr strings.Builder
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		return stdout.String(), stderr.String(), fmt.Errorf("%s exited: %w: stderr %q", shell, err, stderr.String())
	}
	return stdout.String(), stderr.String(), nil
}
