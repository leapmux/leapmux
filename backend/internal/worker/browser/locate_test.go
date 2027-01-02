package browser

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/util/testutil"
)

// failingTransport fails the test on any request, so a test proves that a
// path never downloads.
type failingTransport struct{ t *testing.T }

func (f failingTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	f.t.Errorf("unexpected request to %s", req.URL)
	return nil, errors.New("no download is allowed here")
}

func fakeVersionedBrowser(t *testing.T) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the fake browser is a shell script")
	}
	path := filepath.Join(t.TempDir(), "chromium")
	testutil.WriteExecutable(t, path, "#!/bin/sh\necho 'Chromium 158.0.8127.36 Alpine Linux'\n")
	return path
}

func TestLocatePrefersTheExplicitExecutable(t *testing.T) {
	t.Parallel()
	explicit := fakeVersionedBrowser(t)
	dataDir := t.TempDir()
	installedVersion(t, ChromeDir(dataDir), "158.0.8127.107")
	pin := &Pin{Platform: testPlatform, Version: "158.0.8127.107", URL: "https://example.invalid/a.zip", Size: 1, SHA256: "a"}

	exe, err := Locate(t.Context(), LocateConfig{ExplicitPath: explicit, DataDir: dataDir, CacheDir: dataDir, pin: pin, HTTPClient: &http.Client{Transport: failingTransport{t}}})
	require.NoError(t, err)
	assert.Equal(t, Executable{Path: explicit, Version: "158.0.8127.36", Managed: false}, exe)
}

func TestLocateRefusesAMissingExplicitExecutable(t *testing.T) {
	t.Parallel()
	_, err := Locate(t.Context(), LocateConfig{ExplicitPath: filepath.Join(t.TempDir(), "absent")})
	var unavailable *UnavailableError
	require.ErrorAs(t, err, &unavailable)
	assert.Contains(t, unavailable.Reason, "does not exist")
}

func TestLocateWithDownloadsOffIsUnavailableWithTheRemedy(t *testing.T) {
	t.Parallel()
	pin := &Pin{Platform: testPlatform, Version: "158.0.8127.107", URL: "https://example.invalid/a.zip", Size: 1, SHA256: "a"}
	cacheDir := t.TempDir()
	_, err := Locate(t.Context(), LocateConfig{DataDir: cacheDir, CacheDir: cacheDir, AllowDownload: false, pin: pin, HTTPClient: &http.Client{Transport: failingTransport{t}}})
	var unavailable *UnavailableError
	require.ErrorAs(t, err, &unavailable)
	assert.Contains(t, unavailable.Reason, "--browser-download=false")
	assert.Contains(t, unavailable.Error(), "`leapmux daemon worker browser install`")
	assert.Contains(t, unavailable.Reason, testPlatform)
}

func TestLocateDownloadsThePinnedArchiveOnce(t *testing.T) {
	t.Parallel()
	archive := chromeArchive(t)
	server := newArchiveServer(t, archive)
	cacheDir := t.TempDir()
	cfg := LocateConfig{DataDir: cacheDir, CacheDir: cacheDir, AllowDownload: true, HTTPClient: server.Client(), pin: pinFor(server, archive, "158.0.8127.107")}
	exe, err := Locate(t.Context(), cfg)
	require.NoError(t, err)
	assert.True(t, exe.Managed)
	assert.Equal(t, filepath.Join(ChromeDir(cacheDir), "158.0.8127.107-linux64", "chrome-linux64", "chrome"), exe.Path)
	again, err := Locate(t.Context(), cfg)
	require.NoError(t, err)
	assert.Equal(t, exe, again)
	assert.Equal(t, int32(1), server.requests.Load())
}

func TestProbeNeverDownloads(t *testing.T) {
	t.Parallel()
	pin := &Pin{Platform: testPlatform, Version: "158.0.8127.107", URL: "https://example.invalid/a.zip", Size: 1, SHA256: "a"}
	never := &http.Client{Transport: failingTransport{t}}

	emptyDir := t.TempDir()
	availability := Probe(t.Context(), LocateConfig{DataDir: emptyDir, CacheDir: emptyDir, AllowDownload: true, pin: pin, HTTPClient: never})
	assert.True(t, availability.Available, "a platform with a pin can download at the first use")
	assert.Empty(t, availability.Executable)
	assert.Equal(t, "158.0.8127.107", availability.Version)

	availability = Probe(t.Context(), LocateConfig{DataDir: emptyDir, CacheDir: emptyDir, AllowDownload: false, pin: pin, HTTPClient: never})
	assert.False(t, availability.Available)
	assert.Contains(t, availability.Reason, "--browser-download=false")
	assert.Contains(t, availability.InstallCommand, "leapmux daemon worker browser install")

	cacheDir := t.TempDir()
	installed := installedVersion(t, ChromeDir(cacheDir), "158.0.8127.107")
	availability = Probe(t.Context(), LocateConfig{DataDir: cacheDir, CacheDir: cacheDir, AllowDownload: false, pin: pin, HTTPClient: never})
	assert.True(t, availability.Available)
	assert.Equal(t, filepath.Join(installed, "chrome-linux64", "chrome"), availability.Executable)
}

func TestUnsupportedPlatformMessageGivesTheRemedy(t *testing.T) {
	t.Parallel()
	msg := unsupportedPlatformMessage("linux", "riscv64")
	assert.Contains(t, msg, "linux/riscv64")
	assert.Contains(t, msg, "--browser-executable")
	assert.Contains(t, alpineMessage, "apk add chromium")
	assert.Contains(t, alpineMessage, "--browser-executable /usr/bin/chromium")
}

func TestLocateRefusesADirectoryAsTheExplicitExecutable(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	_, err := Locate(t.Context(), LocateConfig{ExplicitPath: dir})
	var unavailable *UnavailableError
	require.ErrorAs(t, err, &unavailable)
	assert.Equal(t, "The browser executable `"+dir+"` is a directory.", unavailable.Reason)
}

// The version of an explicit executable is informative only: an executable
// that prints no version, or that fails, still runs as the Worker's browser.
func TestLocateAcceptsAnExplicitExecutableWithoutAVersion(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("the fake browser is a shell script")
	}
	for name, script := range map[string]string{
		"no version in its output": "#!/bin/sh\necho 'Chromium (developer build)'\n",
		"a failed run":             "#!/bin/sh\necho 'cannot open display' >&2\nexit 1\n",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			path := filepath.Join(t.TempDir(), "chromium")
			testutil.WriteExecutable(t, path, script)
			exe, err := Locate(t.Context(), LocateConfig{ExplicitPath: path})
			require.NoError(t, err)
			assert.Equal(t, Executable{Path: path}, exe)
		})
	}
}

// The version is the first four-part version in the output of --version,
// which may go to stderr.
func TestLocateReadsTheFirstFourPartVersion(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("the fake browser is a shell script")
	}
	path := filepath.Join(t.TempDir(), "chromium")
	testutil.WriteExecutable(t, path, "#!/bin/sh\necho 'Chromium 1.2.3 built on Debian 12.4: 158.0.8127.36, then 159.0.1.2' >&2\n")
	exe, err := Locate(t.Context(), LocateConfig{ExplicitPath: path})
	require.NoError(t, err)
	assert.Equal(t, "158.0.8127.36", exe.Version)
}

// A download that fails makes the Worker's browser unavailable, with the
// install's message as the reason. A failure outside the download keeps its
// own error.
func TestLocateReportsAnInstallThatFails(t *testing.T) {
	t.Parallel()
	archive := chromeArchive(t)
	server := newArchiveServer(t, archive)
	pin := pinFor(server, archive, "158.0.8127.107")
	pin.SHA256 = strings.Repeat("0", 64)
	cacheDir := t.TempDir()
	_, err := Locate(t.Context(), LocateConfig{DataDir: cacheDir, CacheDir: cacheDir, AllowDownload: true, HTTPClient: server.Client(), pin: pin})
	var unavailable *UnavailableError
	require.ErrorAs(t, err, &unavailable)
	assert.Contains(t, unavailable.Reason, "download Chrome for Testing 158.0.8127.107 for linux64")
	assert.Contains(t, unavailable.Reason, "SHA-256 mismatch")
	assert.Empty(t, unavailable.InstallCommand)

	file := filepath.Join(t.TempDir(), "file")
	require.NoError(t, os.WriteFile(file, []byte("x"), 0o644))
	_, err = Locate(t.Context(), LocateConfig{DataDir: t.TempDir(), CacheDir: file, AllowDownload: true, HTTPClient: &http.Client{Transport: failingTransport{t}}, pin: pin})
	require.ErrorContains(t, err, "create the browser directory")
	assert.NotErrorAs(t, err, &unavailable, "a local failure is not a reason that the browser is unavailable")
}

func TestProbeOfAnExplicitExecutable(t *testing.T) {
	t.Parallel()
	explicit := fakeVersionedBrowser(t)
	availability := Probe(t.Context(), LocateConfig{ExplicitPath: explicit, AllowDownload: false})
	assert.Equal(t, Availability{Available: true, Executable: explicit, Version: "158.0.8127.36"}, availability)

	availability = Probe(t.Context(), LocateConfig{ExplicitPath: filepath.Dir(explicit)})
	assert.False(t, availability.Available)
	assert.Contains(t, availability.Reason, "is a directory")
	assert.Empty(t, availability.Executable)
}

func TestUnavailableKeepsTheReasonAndTheCommand(t *testing.T) {
	t.Parallel()
	assert.Equal(t, Availability{Reason: "no display", InstallCommand: "sudo apt-get install x"},
		unavailable(fmt.Errorf("start: %w", &UnavailableError{Reason: "no display", InstallCommand: "sudo apt-get install x"})))
	assert.Equal(t, Availability{Reason: "disk full"}, unavailable(errors.New("disk full")))
}

func TestDownloadOffMessage(t *testing.T) {
	t.Parallel()
	pin := Pin{Platform: testPlatform, Version: "158.0.8127.107"}
	msg := downloadOff(pin)
	assert.Equal(t, "No browser is installed.\n`--browser-download=false` blocks the automatic download of Chrome for Testing `158.0.8127.107` for `linux64`. "+
		"To use an existing browser, run the Worker with `--browser-executable <path>`.", msg.Reason)
	assert.Equal(t, installCommand, msg.InstallCommand)
}

// executableIn reads the executable from the layout of each platform, and
// takes only a regular file.
func TestExecutableInReadsTheLayoutOfEachPlatform(t *testing.T) {
	t.Parallel()
	for platform, rel := range map[string]string{
		"linux64":     filepath.Join("chrome-linux64", "chrome"),
		"linux-arm64": filepath.Join("chrome-linux-arm64", "chrome"),
		"mac-arm64":   filepath.Join("chrome-mac-arm64", "Google Chrome for Testing.app", "Contents", "MacOS", "Google Chrome for Testing"),
		"mac-x64":     filepath.Join("chrome-mac-x64", "Google Chrome for Testing.app", "Contents", "MacOS", "Google Chrome for Testing"),
		"win64":       filepath.Join("chrome-win64", "chrome.exe"),
	} {
		t.Run(platform, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			_, ok := executableIn(dir, platform)
			assert.False(t, ok, "an empty tree holds no executable")

			// A directory where the executable belongs is not the executable.
			require.NoError(t, os.MkdirAll(filepath.Join(dir, rel), 0o755))
			_, ok = executableIn(dir, platform)
			assert.False(t, ok)

			other := t.TempDir()
			path := filepath.Join(other, rel)
			require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
			testutil.WriteExecutable(t, path, "browser")
			got, ok := executableIn(other, platform)
			require.True(t, ok)
			assert.Equal(t, path, got)
		})
	}
}

// Installed finds the pinned browser of this host in the data directory, by
// the layout of this host's platform, and never checks its libraries.
func TestInstalledFindsThePinnedBrowserOfThisHost(t *testing.T) {
	t.Parallel()
	pin, ok := HostPin()
	if !ok || isMuslLinux() {
		dataDir := t.TempDir()
		_, found := Installed(dataDir)
		assert.False(t, found, "a host with no pin has no installed browser")
		return
	}
	dataDir := t.TempDir()
	_, found := Installed(dataDir)
	assert.False(t, found, "an empty data directory holds no browser")

	rel := filepath.Join("chrome-"+pin.Platform, "chrome")
	switch {
	case strings.HasPrefix(pin.Platform, "mac-"):
		rel = filepath.Join("chrome-"+pin.Platform, "Google Chrome for Testing.app", "Contents", "MacOS", "Google Chrome for Testing")
	case strings.HasPrefix(pin.Platform, "win"):
		rel = filepath.Join("chrome-"+pin.Platform, "chrome.exe")
	}
	path := filepath.Join(ChromeDir(dataDir), pin.Version+"-"+pin.Platform, rel)
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
	testutil.WriteExecutable(t, path, "browser")
	exe, found := Installed(dataDir)
	require.True(t, found)
	assert.Equal(t, Executable{Path: path, Version: pin.Version, Managed: true}, exe)

	// Another version of the same platform is not the pinned browser.
	otherData := t.TempDir()
	other := filepath.Join(ChromeDir(otherData), "1.2.3.4-"+pin.Platform, rel)
	require.NoError(t, os.MkdirAll(filepath.Dir(other), 0o755))
	testutil.WriteExecutable(t, other, "browser")
	_, found = Installed(otherData)
	assert.False(t, found)
}

func TestLocateUsesTheValidatedRelativeExecutable(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fixture uses shell scripts")
	}
	current := t.TempDir()
	pathDir := t.TempDir()
	localExecutable := filepath.Join(current, "chromium")
	testutil.WriteExecutable(t, localExecutable, "#!/bin/sh\necho 'Chromium 158.0.8127.36'\n")
	testutil.WriteExecutable(t, filepath.Join(pathDir, "chromium"), "#!/bin/sh\necho 'Chromium 159.0.8127.36'\n")
	t.Chdir(current)
	t.Setenv("PATH", pathDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	executable, err := explicitExecutable(t.Context(), "chromium")
	require.NoError(t, err)
	assert.True(t, filepath.IsAbs(executable.Path))
	assert.Equal(t, "158.0.8127.36", executable.Version)
}

func TestLocateReportsAnExecutableThatCannotStart(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fixture uses a shebang")
	}
	t.Parallel()
	path := filepath.Join(t.TempDir(), "chromium")
	testutil.WriteExecutable(t, path, "#!/missing-interpreter\n")
	_, err := explicitExecutable(t.Context(), path)
	var unavailable *UnavailableError
	require.ErrorAs(t, err, &unavailable)
}

// explicitExecutable must return ctx.Err() when the parent context is canceled
// during `--version`, instead of returning (Executable, nil).
func TestExplicitExecutableRespectsParentContextCancellation(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("the fixture is a shell script")
	}
	started := filepath.Join(t.TempDir(), "started")
	path := filepath.Join(t.TempDir(), "slow-chromium")
	testutil.WriteExecutable(t, path, fmt.Sprintf("#!/bin/sh\ntouch %q\nexec sleep 30\n", started))

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := explicitExecutable(ctx, path)
		done <- err
	}()
	eventually(t, "version command to start", func() bool {
		_, err := os.Stat(started)
		return err == nil
	})
	cancel()
	require.ErrorIs(t, <-done, context.Canceled)
}

// A glibc Linux host with musl-tools installed (both ld-musl and ld-linux
// present) must not be classified as musl-only Linux.
func TestIsMuslLinuxDistinguishesGlibcWithMuslTools(t *testing.T) {
	t.Parallel()
	absentStat := func(string) (os.FileInfo, error) { return nil, os.ErrNotExist }
	presentStat := func(string) (os.FileInfo, error) { return nil, nil }

	// Alpine (/etc/alpine-release present) is musl.
	assert.True(t, isMuslLinuxWith(presentStat, func(string) ([]string, error) { return nil, nil }))

	// Pure musl Linux (ld-musl present, no glibc loader) is musl.
	assert.True(t, isMuslLinuxWith(absentStat, func(pattern string) ([]string, error) {
		if pattern == "/lib/ld-musl-*.so.1" {
			return []string{"/lib/ld-musl-x86_64.so.1"}, nil
		}
		return nil, nil
	}))

	// glibc Linux with musl-tools (both ld-musl and ld-linux present) is NOT musl.
	assert.False(t, isMuslLinuxWith(absentStat, func(pattern string) ([]string, error) {
		switch pattern {
		case "/lib/ld-musl-*.so.1":
			return []string{"/lib/ld-musl-x86_64.so.1"}, nil
		case "/lib64/ld-linux-*.so.*":
			return []string{"/lib64/ld-linux-x86-64.so.2"}, nil
		default:
			return nil, nil
		}
	}))

	// Standard glibc Linux without ld-musl is NOT musl.
	assert.False(t, isMuslLinuxWith(absentStat, func(string) ([]string, error) { return nil, nil }))
}
