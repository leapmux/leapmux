// Package accountpathstest keeps the files of a test out of the home directory
// of the person who runs it.
package accountpathstest

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/leapmux/leapmux/util/accountpaths"
)

// Run runs the tests of a package whose tests start or inspect instances, with
// the state root at an empty directory, and returns the exit code for os.Exit.
//
// Call it from TestMain, before any test runs: it changes the environment of
// the whole test binary. A child process of a test inherits the directory. When
// a test gives its child another home directory or state root, Run keeps it.
func Run(m *testing.M) int {
	restore, err := usePrivateState()
	if err != nil {
		fmt.Fprintf(os.Stderr, "isolate the state directory for the tests: %v\n", err)
		return 1
	}
	defer restore()
	return m.Run()
}

// usePrivateState points XDG_STATE_HOME at a new empty directory when the
// environment selects the state root of the account. restore undoes that and
// removes the directory.
func usePrivateState() (restore func(), err error) {
	if !accountpaths.UsesAccountState() {
		return func() {}, nil
	}
	dir, err := os.MkdirTemp("", "leapmux-test-state-")
	if err != nil {
		return nil, err
	}
	// The temporary directory of macOS is behind a link, and the one of a
	// Windows account can have a short name. A test that compares a path with
	// the one that LeapMux reports needs the canonical spelling.
	canonical, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return nil, errors.Join(err, os.RemoveAll(dir))
	}
	dir = canonical
	previous, wasSet := os.LookupEnv("XDG_STATE_HOME")
	restore = func() {
		if wasSet {
			_ = os.Setenv("XDG_STATE_HOME", previous)
		} else {
			_ = os.Unsetenv("XDG_STATE_HOME")
		}
		_ = os.RemoveAll(dir)
	}
	if err := os.Setenv("XDG_STATE_HOME", dir); err != nil {
		restore()
		return nil, err
	}
	return restore, nil
}
