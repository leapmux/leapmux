//go:build unix

package main

import (
	"os"
	"path/filepath"
	"strconv"
	"syscall"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/util/testutil"
)

// A terminal sends Ctrl+C to the process group of the tool. A program in this group ends at the first one, and the
// next call pays for its session again.
func TestStop_AProgramHasAGroupOfItsOwn(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"claude", "agy"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			release, child := filepath.Join(dir, "release"), filepath.Join(dir, "child")
			b := newBench(t, saying(t, 1, script{Answer: "yes", WaitFor: release, ChildPID: child})...)
			childID := func() int {
				raw, _ := os.ReadFile(child)
				pid, _ := strconv.Atoi(string(raw))
				return pid
			}
			done := make(chan error, 1)
			go func() {
				defer close(done)
				done <- b.run("--program", name, "--yes")
			}()
			// The tool ends the child of a program that it stops, but not the one of a program that ended by itself.
			t.Cleanup(func() {
				close(b.stop)
				close(b.stopNow)
				for range done { // After a failure of this test, the call still runs.
				}
				if pid := childID(); pid > 0 {
					_ = syscall.Kill(pid, syscall.SIGKILL)
				}
			})
			var pid int
			testutil.RequireEventually(t, func() bool { pid = childID(); return pid > 0 }, "the program must start")
			// The child is in the group of the program that started it.
			group, err := syscall.Getpgid(pid)
			require.NoError(t, os.WriteFile(release, nil, 0o600))
			require.NoError(t, testutil.Receive(t, done, "the call must end"))
			require.NoError(t, err)
			assert.NotEqual(t, syscall.Getpgrp(), group)
		})
	}
}
