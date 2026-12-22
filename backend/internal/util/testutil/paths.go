package testutil

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// NativeAbsPath renders a POSIX-style path literal as a NATIVE absolute path.
//
// A POSIX literal cannot stand in for one. An absolute path on Windows carries
// a volume, so filepath.IsAbs("/repo/a.go") is FALSE there. A guard that asks
// filepath.IsAbs then refuses the fixture, for a reason the test never meant to
// assert.
//
// That failure lands far from the literal and describes the wrong thing. The
// code under test answers "not absolute" correctly, and the assertion that
// fails reports the behavior the test exists to pin.
//
// The paths this builds are fictional and never reach the filesystem. They only
// have to be absolute, and to survive a round trip through storage unchanged.
//
// Use this for a fixture path that production code checks for absoluteness.
// Prefer t.TempDir for a path that a test opens.
func NativeAbsPath(posixPath string) string {
	return filepath.FromSlash(nativePathVolume + posixPath)
}

// nativePathVolume is the volume component of the test binary's working
// directory: "" on POSIX (where the literals are already absolute), "C:"/"D:"/...
// on Windows. Derived rather than hardcoded so NativeAbsPath states a volume
// that exists on whatever host runs the suite.
var nativePathVolume = func() string {
	wd, err := os.Getwd()
	if err != nil {
		// Only reachable if the cwd was unlinked mid-run. Returning "" keeps
		// NativeAbsPath total; on Windows the result is then not absolute, so
		// the guard under test refuses it and the test fails loudly rather
		// than quietly exercising some other path.
		return ""
	}
	return filepath.VolumeName(wd)
}()

// RepoPath returns elem joined under the repository root: the directory that
// holds backend/go.mod.
//
// It walks up from the test's working directory, which is the test's package
// directory, so a test states a repository path the same way at every depth. A
// relative "../../../../testdata" breaks the day its package moves one directory
// deeper, and the failure then reads as a missing fixture.
//
// It also makes Go run the test again after a change of the file, which Go does
// not do by itself outside the module. See TrackRepoInput.
func RepoPath(t testing.TB, elem ...string) string {
	t.Helper()
	if dir, _, _ := strings.Cut(filepath.ToSlash(filepath.Join(elem...)), "/"); dir != "" {
		TrackRepoInput(t, dir)
	}
	dir, err := os.Getwd()
	require.NoError(t, err)
	for {
		if _, err := os.Stat(filepath.Join(dir, "backend", "go.mod")); err == nil {
			return filepath.Join(append([]string{dir}, elem...)...)
		}
		parent := filepath.Dir(dir)
		require.NotEqual(t, dir, parent, "no directory above the test holds backend/go.mod")
		dir = parent
	}
}

// repoInputsTracked is set when scripts/run-go-tool.mjs started the tests.
const repoInputsTracked = "LEAPMUX_TEST_INPUTS_TRACKED"

// TrackRepoInput makes the cached result of the test depend on a top-level
// directory of the repository outside backend/, such as "site".
//
// Go caches the result of a test and repeats it while the inputs stay the same.
// It records each file that the test opens, but it ignores a file outside the
// module. A change of a page would then show an old "ok (cached)". Go also
// records each environment variable that the test reads. The task targets put a
// checksum of each directory into a variable, and this function reads it.
//
// `go test` without a task target sets no checksum. Pass -count=1 there.
func TrackRepoInput(t testing.TB, dir string) {
	t.Helper()
	if dir == "backend" {
		return
	}
	_, tracked := os.LookupEnv(repoInputsTracked)
	_, known := os.LookupEnv("LEAPMUX_TEST_INPUT_" + strings.ToUpper(dir))
	require.True(t, known || !tracked,
		"no checksum of %s/ exists, so Go would repeat an old result of this test after a change there; add the directory to REPOSITORY_TEST_INPUTS in scripts/run-go-tool.mjs", dir)
}
