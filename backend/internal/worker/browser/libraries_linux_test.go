//go:build linux

package browser

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const lddTwoMissing = `	linux-vdso.so.1 (0x0000ffff9a0f0000)
	libnss3.so => not found
	libdl.so.2 => /lib/aarch64-linux-gnu/libdl.so.2 (0x0000ffff9a060000)
	libgbm.so.1 => not found
	libc.so.6 => /lib/aarch64-linux-gnu/libc.so.6 (0x0000ffff99ea0000)
`

func fakeResolver(ldd string, candidates map[string]bool, hasApt bool) libraryResolver {
	return libraryResolver{
		ldd: func(context.Context, string) ([]byte, error) { return []byte(ldd), nil },
		aptCachePolicy: func(_ context.Context, pkgs ...string) ([]byte, error) {
			var out bytes.Buffer
			for _, pkg := range pkgs {
				if !candidates[pkg] {
					// apt-cache prints nothing for a package that it does not know.
					continue
				}
				out.WriteString(pkg + ":\n  Installed: (none)\n  Candidate: 1.0-1\n  Version table:\n")
			}
			return out.Bytes(), nil
		},
		hasAptCache: func() bool { return hasApt },
	}
}

func browserWithDeps(t *testing.T, deps string) string {
	t.Helper()
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "deb.deps"), []byte(deps), 0o644))
	return filepath.Join(dir, "chrome")
}

func TestMissingLibrariesListsTheNotFoundLines(t *testing.T) {
	t.Parallel()
	assert.Equal(t, []string{"libnss3.so", "libgbm.so.1"}, fakeResolver(lddTwoMissing, nil, true).missing(t.Context(), "chrome"))
	assert.Empty(t, fakeResolver("\tlibc.so.6 => /lib/libc.so.6 (0x1)\n", nil, true).missing(t.Context(), "chrome"))
	failing := libraryResolver{ldd: func(context.Context, string) ([]byte, error) { return nil, errors.New("not a dynamic executable") }}
	assert.Empty(t, failing.missing(t.Context(), "chrome"))
}

func TestDebianPackagesPrefersTheNamesThatHaveACandidate(t *testing.T) {
	t.Parallel()
	exe := browserWithDeps(t, "libasound2 (>= 1.0.17)\nlibgbm1|libgbm1t64\nlibgone0 (>= 1)\n")
	r := fakeResolver("", map[string]bool{"libasound2t64": true, "libgbm1": true}, true)
	packages, unresolved, ok := r.debianPackages(t.Context(), exe)
	require.True(t, ok)
	assert.Equal(t, []string{"libasound2t64", "libgbm1"}, packages)
	assert.Equal(t, []string{"libgone0 (>= 1)"}, unresolved)
}

func TestDebianPackagesWithoutAptCache(t *testing.T) {
	t.Parallel()
	exe := browserWithDeps(t, "libasound2\n")
	_, _, ok := fakeResolver("", nil, false).debianPackages(t.Context(), exe)
	assert.False(t, ok)
}

func TestCheckLibrariesGivesTheInstallCommand(t *testing.T) {
	t.Parallel()
	exe := browserWithDeps(t, "libnss3 (>= 2:3.35)\nlibgbm1|libgbm1t64\nlibgone0\n")
	err := fakeResolver(lddTwoMissing, map[string]bool{"libnss3": true, "libgbm1t64": true}, true).check(t.Context(), exe, true)
	var unavailable *UnavailableError
	require.ErrorAs(t, err, &unavailable)
	assert.Contains(t, unavailable.Reason, "`libnss3.so`, `libgbm.so.1`")
	assert.Equal(t, "leapmux daemon worker browser setup", unavailable.InstallCommand)
	assert.Contains(t, unavailable.Reason, "No package of this system provides `libgone0`")

	// An explicit executable lists only the libraries.
	err = fakeResolver(lddTwoMissing, map[string]bool{"libnss3": true}, true).check(t.Context(), exe, false)
	require.ErrorAs(t, err, &unavailable)
	assert.Empty(t, unavailable.InstallCommand)
	assert.Contains(t, unavailable.Reason, "libnss3.so")

	// Without apt-cache, the advice identifies the distribution's packages.
	err = fakeResolver(lddTwoMissing, nil, false).check(t.Context(), exe, true)
	require.ErrorAs(t, err, &unavailable)
	assert.Empty(t, unavailable.InstallCommand)
	assert.Contains(t, unavailable.Reason, "Chromium package")

	assert.NoError(t, fakeResolver("", nil, true).check(t.Context(), exe, true))
}

func TestMissingLibrariesListsEachLibraryOnce(t *testing.T) {
	t.Parallel()
	ldd := "\tlibnss3.so => not found\n" +
		"\tlibgbm.so.1 => not found\n" +
		"\tlibnss3.so => not found\n" +
		// A line with no library before the arrow gives no name.
		"\t => not found\n" +
		"\tlibdl.so.2 => /lib/libdl.so.2 (0x2)\n"
	got := fakeResolver(ldd, nil, true).missing(t.Context(), "chrome")
	assert.Equal(t, []string{"libnss3.so", "libgbm.so.1"}, got)
}

// The reason lists the first three missing libraries and counts the rest.
func TestCheckLibrariesListsAtMostThreeLibraries(t *testing.T) {
	t.Parallel()
	notFound := func(names ...string) string {
		var out string
		for _, name := range names {
			out += "\t" + name + " => not found\n"
		}
		return out
	}
	exe := browserWithDeps(t, "libnss3\n")
	for _, tc := range []struct {
		ldd  string
		want string
	}{
		{notFound("a.so", "b.so", "c.so"), "needs libraries that this system lacks.\nMissing libraries include `a.so`, `b.so`, `c.so`."},
		{notFound("a.so", "b.so", "c.so", "d.so"), "needs libraries that this system lacks.\nMissing libraries include `a.so`, `b.so`, `c.so`, and 1 more."},
		{notFound("a.so", "b.so", "c.so", "d.so", "e.so"), "needs libraries that this system lacks.\nMissing libraries include `a.so`, `b.so`, `c.so`, and 2 more."},
	} {
		err := fakeResolver(tc.ldd, nil, true).check(t.Context(), exe, false)
		var unavailable *UnavailableError
		require.ErrorAs(t, err, &unavailable)
		assert.Equal(t, "The browser at `"+exe+"` "+tc.want, unavailable.Reason)
	}
}

// An entry of deb.deps resolves to the first alternative that has a candidate,
// under its own name or with the t64 suffix. Comments, blank lines, and empty
// alternatives are skipped, and a package that two entries resolve to is
// listed once.
func TestDebianPackagesReadsEachEntryOfDebDeps(t *testing.T) {
	t.Parallel()
	exe := browserWithDeps(t, "# Chrome for Testing's dependencies\n\n"+
		"libgbm1 (>= 17.1.0~git20170328)\n"+
		"libgbm1 (>= 17.1.0)\n"+
		" | libasound2 (>= 1.0.17)\n"+
		"libmissing1 | libmissing2\n"+
		"libcups2(>= 1.6.0)\n")
	r := fakeResolver("", map[string]bool{"libgbm1": true, "libasound2t64": true, "libcups2": true}, true)
	packages, unresolved, ok := r.debianPackages(t.Context(), exe)
	require.True(t, ok)
	assert.Equal(t, []string{"libgbm1", "libasound2t64", "libcups2"}, packages)
	assert.Equal(t, []string{"libmissing1 | libmissing2"}, unresolved, "an unresolved entry keeps its whole text")
}

func TestDebianPackagesWithoutDebDeps(t *testing.T) {
	t.Parallel()
	_, _, ok := fakeResolver("", nil, true).debianPackages(t.Context(), filepath.Join(t.TempDir(), "chrome"))
	assert.False(t, ok, "a browser with no deb.deps resolves nothing")
}

// A package has a candidate only when apt-cache policy shows a version.
func TestHasCandidateReadsTheCandidateLine(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		out  string
		err  error
		want bool
	}{
		"a version":            {out: "libx:\n  Installed: (none)\n  Candidate: 1.0-1\n", want: true},
		"no version":           {out: "libx:\n  Installed: (none)\n  Candidate: (none)\n"},
		"an empty candidate":   {out: "libx:\n  Candidate:\n"},
		"no candidate line":    {out: "N: Unable to locate package libx\n"},
		"apt-cache that fails": {out: "libx:\n  Candidate: 1.0-1\n", err: errors.New("exit status 100")},
	} {
		r := libraryResolver{aptCachePolicy: func(context.Context, ...string) ([]byte, error) { return []byte(tc.out), tc.err }}
		assert.Equal(t, tc.want, r.hasCandidate(t.Context(), "libx"), name)
	}
}

func TestDebianPackagesBatchesAptCachePolicyIntoOneCall(t *testing.T) {
	t.Parallel()
	exe := browserWithDeps(t, "libasound2 (>= 1.0.17)\nlibgbm1 | libgbm1t64\nlibnss3\n")
	calls := 0
	var queried []string
	r := libraryResolver{
		hasAptCache: func() bool { return true },
		aptCachePolicy: func(_ context.Context, pkgs ...string) ([]byte, error) {
			calls++
			queried = append(queried, pkgs...)
			return []byte("libasound2t64:\n  Candidate: 1.2\nlibgbm1:\n  Candidate: 2.0\nlibnss3:\n  Candidate: 3.0\n"), nil
		},
	}
	packages, unresolved, ok := r.debianPackages(t.Context(), exe)
	require.True(t, ok)
	assert.Equal(t, 1, calls, "apt-cache policy must run once for all candidate packages")
	assert.Equal(t, []string{"libasound2t64", "libgbm1", "libnss3"}, packages)
	assert.Empty(t, unresolved)
	assert.Contains(t, queried, "libasound2")
	assert.Contains(t, queried, "libasound2t64")
}

func TestLibraryCheckStopsPackageResolutionWhenCanceled(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	exe := browserWithDeps(t, "libnss3 | libnss3-alternative\nlibgbm1\n")
	resolver := fakeResolver(lddTwoMissing, nil, true)
	calls := 0
	resolver.aptCachePolicy = func(probeCtx context.Context, pkgs ...string) ([]byte, error) {
		assert.Equal(t, ctx, probeCtx)
		assert.NotEmpty(t, pkgs)
		calls++
		cancel()
		return nil, probeCtx.Err()
	}
	require.ErrorIs(t, resolver.check(ctx, exe, true), context.Canceled)
	assert.Equal(t, 1, calls)
}

// When apt-cache resolves none of the dependencies, the managed browser's
// reason gives the general advice and no install command.
func TestCheckLibrariesWithNoResolvedPackage(t *testing.T) {
	t.Parallel()
	exe := browserWithDeps(t, "libnss3\n")
	err := fakeResolver(lddTwoMissing, nil, true).check(t.Context(), exe, true)
	var unavailable *UnavailableError
	require.ErrorAs(t, err, &unavailable)
	assert.Equal(t, "Chrome for Testing needs libraries that this system lacks.\nMissing libraries include `libnss3.so`, `libgbm.so.1`. "+
		"Install the dependencies of your distribution's Chromium package, or run a `-browser` image of LeapMux.", unavailable.Reason)
	assert.Empty(t, unavailable.InstallCommand)
}
