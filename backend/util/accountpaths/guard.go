package accountpaths

import (
	"flag"
	"os"
	"os/user"
	"path/filepath"
	"runtime"
)

// InTestBinary reports whether this process is a Go test binary, also when a
// test started that binary again as a child process.
//
// It looks for a flag that the test framework registers before TestMain runs.
// `testing.Testing` states the same, but an import of `testing` links the
// framework into the shipped binary, which TestShippedBinaryLinksNoTestSupport
// forbids.
func InTestBinary() bool {
	return flag.Lookup("test.v") != nil
}

// UsesAccountState reports whether the environment selects the default state
// root in the home directory of the OS account.
func UsesAccountState() bool {
	home, err := os.UserHomeDir()
	if err != nil {
		return false
	}
	account, err := user.Current()
	if err != nil {
		return false
	}
	return StateRootIn(os.Getenv, home) == accountStateRoot(runtime.GOOS, account.HomeDir)
}

// accountStateRoot returns the state root of an account whose environment sets
// no XDG variable.
func accountStateRoot(goos, home string) string {
	if goos == "windows" {
		return joinForOS(goos, home, "AppData", "Local", "leapmux", "state")
	}
	return filepath.Join(home, ".local", "state", "leapmux")
}

// refuseAccountStateInTest stops a test that would keep the state of its
// instance in the home directory of the person who runs it. Each temporary data
// directory has a state directory of its own there, and nothing removes it.
//
// It panics, because the callers answer an error with a fallback path, and the
// test would then pass with a layout that no real instance has.
func refuseAccountStateInTest() {
	if InTestBinary() && UsesAccountState() {
		panic("accountpaths: this test uses the state directory of your own account; call accountpathstest.Run from TestMain, or give the test a home directory of its own")
	}
}
