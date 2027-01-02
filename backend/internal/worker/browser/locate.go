package browser

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"

	"github.com/leapmux/leapmux/util/accountpaths"
)

// SetupCommand prepares the managed browser on the Worker machine.
const SetupCommand = "leapmux daemon worker browser setup"

const installCommand = "leapmux daemon worker browser install"

// Executable is the browser that the Worker runs.
type Executable struct {
	Path string
	// Version is the browser's version, such as "158.0.8127.107"; empty when
	// the explicit executable did not report one.
	Version string
	// Managed is true for the pinned Chrome for Testing that the Worker
	// installed, and false for an explicit --browser-executable.
	Managed bool
}

// LocateConfig says where the Worker finds its browser.
type LocateConfig struct {
	// ExplicitPath is --browser-executable; empty selects the pinned Chrome
	// for Testing.
	ExplicitPath string
	// DataDir is the Worker's data directory (used for per-tab browser data
	// and to key the Worker's runtime browser profile directory).
	DataDir string
	// CacheDir overrides the account cache root for Chrome for Testing. Empty
	// selects accountpaths.CacheRoot (~/.cache/leapmux).
	CacheDir string
	// AllowDownload is --browser-download.
	AllowDownload bool
	// HTTPClient downloads the pinned browser. Nil selects a default.
	HTTPClient *http.Client
	// OnProgress receives the download's percentage.
	OnProgress func(percent int32)

	// pin replaces the embedded pin of this platform; a test seam.
	pin *Pin
}

// Availability is what the Worker reports about its browser: whether it can
// run one, which, and how to fix it when it cannot.
type Availability struct {
	Available  bool
	Executable string
	Version    string
	// Reason says why no browser is available and how to install one; empty
	// when one is.
	Reason string
	// InstallCommand is a shell command that installs what Reason says is
	// missing; empty when no single command applies.
	InstallCommand string
}

// UnavailableError is a Worker that cannot run a browser.
type UnavailableError struct {
	tabReason      string // Replaces Reason when the Browser tab needs different instructions.
	Reason         string
	InstallCommand string
}

// A terminal needs the command in the message. The Browser tab shows it
// separately, between the first line of Reason and the technical details.
func (e *UnavailableError) Error() string {
	if e.InstallCommand == "" {
		return e.Reason
	}
	return e.Reason + " Run `" + e.InstallCommand + "` on the Worker machine."
}

// DefaultChromeDir returns the account-wide cache directory for pinned Chrome
// for Testing installs: <CacheRoot>/browser/chrome (XDG_CACHE_HOME).
func DefaultChromeDir() string {
	if root := accountpaths.CacheRoot(os.Getenv); filepath.IsAbs(root) {
		return filepath.Join(root, "browser", "chrome")
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		return filepath.Join(accountpaths.CacheRootIn(os.Getenv, home), "browser", "chrome")
	}
	return filepath.Join(os.TempDir(), "leapmux-cache", "browser", "chrome")
}

// ChromeDir returns the directory of the pinned browser installs. When
// cacheDir is non-empty (e.g. a test override), installs live under
// <cacheDir>/browser/chrome; otherwise DefaultChromeDir is used.
func ChromeDir(cacheDir string) string {
	if cacheDir != "" {
		return filepath.Join(cacheDir, "browser", "chrome")
	}
	return DefaultChromeDir()
}

// versionTimeout limits `<executable> --version`.
const versionTimeout = 5 * time.Second

// Locate returns the browser that the Worker runs, following this order:
//  1. The explicit executable, whose version comes from `--version`. The
//     version is reported, never checked against the pin.
//  2. The pinned Chrome for Testing, installed under <CacheRoot>/browser/chrome,
//     downloaded when it is absent and AllowDownload allows it.
//
// On Linux it then checks the executable's shared libraries, and reports the
// missing ones with the command that installs them.
func Locate(ctx context.Context, cfg LocateConfig) (Executable, error) {
	if cfg.ExplicitPath != "" {
		return locateExplicitExecutable(ctx, cfg.ExplicitPath)
	}
	pin, err := cfg.hostPin()
	if err != nil {
		return Executable{}, err
	}
	dir := ChromeDir(cfg.CacheDir)
	exe, ok := installedExecutable(dir, pin)
	if !ok {
		if !cfg.AllowDownload {
			return Executable{}, downloadOff(pin)
		}
		exe, err = Install(ctx, InstallOptions{Dir: dir, Pin: &pin, HTTPClient: cfg.HTTPClient, OnProgress: cfg.OnProgress, Prune: PruneUnused})
		if err != nil {
			if install, ok := errors.AsType[*InstallError](err); ok {
				return Executable{}, &UnavailableError{Reason: install.Message}
			}
			return Executable{}, err
		}
	}
	if err := checkLibraries(ctx, exe.Path, true); err != nil {
		return Executable{}, err
	}
	return exe, nil
}

// Probe reports what Locate would use, and never downloads.
func Probe(ctx context.Context, cfg LocateConfig) Availability {
	if err := ctx.Err(); err != nil {
		return unavailable(err)
	}
	if cfg.ExplicitPath != "" {
		exe, err := locateExplicitExecutable(ctx, cfg.ExplicitPath)
		if err != nil {
			return unavailable(err)
		}
		return Availability{Available: true, Executable: exe.Path, Version: exe.Version}
	}
	pin, err := cfg.hostPin()
	if err != nil {
		return unavailable(err)
	}
	exe, ok := installedExecutable(ChromeDir(cfg.CacheDir), pin)
	if !ok {
		if !cfg.AllowDownload {
			return unavailable(downloadOff(pin))
		}
		// The Worker would download it at the first use.
		return Availability{Available: true, Version: pin.Version}
	}
	if err := checkLibraries(ctx, exe.Path, true); err != nil {
		return unavailable(err)
	}
	return Availability{Available: true, Executable: exe.Path, Version: exe.Version}
}

func unavailable(err error) Availability {
	if u, ok := errors.AsType[*UnavailableError](err); ok {
		return Availability{Reason: u.Reason, InstallCommand: u.InstallCommand}
	}
	return Availability{Reason: err.Error()}
}

// Installed returns the pinned Chrome for Testing of this platform when it is
// installed under ChromeDir(cacheDir). Unlike Probe, it does not check the
// executable's libraries, so it finds a browser whose libraries are still
// missing.
func Installed(cacheDir string) (Executable, bool) {
	pin, err := hostPinOrUnavailable()
	if err != nil {
		return Executable{}, false
	}
	return installedExecutable(ChromeDir(cacheDir), pin)
}

func installedExecutable(dir string, pin Pin) (Executable, bool) {
	path, ok := executableIn(filepath.Join(dir, pin.Version+"-"+pin.Platform), pin.Platform)
	if !ok {
		return Executable{}, false
	}
	return Executable{Path: path, Version: pin.Version, Managed: true}, true
}

func (cfg LocateConfig) hostPin() (Pin, error) {
	if cfg.pin != nil {
		return *cfg.pin, nil
	}
	return hostPinOrUnavailable()
}

// hostPinOrUnavailable returns this platform's pin, or the message that says
// how to install a browser where Chrome for Testing has no build.
func hostPinOrUnavailable() (Pin, error) {
	if isMuslLinux() {
		return Pin{}, &UnavailableError{Reason: alpineMessage}
	}
	pin, ok := HostPin()
	if !ok {
		return Pin{}, &UnavailableError{Reason: unsupportedPlatformMessage(runtime.GOOS, runtime.GOARCH)}
	}
	return pin, nil
}

const alpineMessage = "Chrome for Testing has no build for Alpine Linux, whose C library is musl. " +
	"Install Chromium with `apk add chromium`, then run the Worker with `--browser-executable /usr/bin/chromium`, " +
	"or run a `-browser` image of LeapMux."

func unsupportedPlatformMessage(goos, goarch string) string {
	return fmt.Sprintf("Chrome for Testing has no build for %s/%s. Install Chromium or Chrome, then run the Worker with `--browser-executable <path>`.", goos, goarch)
}

func downloadOff(pin Pin) *UnavailableError {
	return &UnavailableError{
		Reason: fmt.Sprintf("No browser is installed.\n`--browser-download=false` blocks the automatic download of Chrome for Testing `%s` for `%s`. "+
			"To use an existing browser, run the Worker with `--browser-executable <path>`.", pin.Version, pin.Platform),
		InstallCommand: installCommand,
	}
}

// isMuslLinux reports whether this Linux uses musl, as Alpine does. Chrome
// for Testing links against glibc and cannot run there.
func isMuslLinux() bool {
	if runtime.GOOS != "linux" {
		return false
	}
	return isMuslLinuxWith(os.Stat, filepath.Glob)
}

var glibcLoaderGlobs = []string{
	"/lib/ld-linux-*.so.*",
	"/lib64/ld-linux-*.so.*",
	"/lib/*-linux-gnu*/ld-linux-*.so.*",
	"/usr/lib/ld-linux-*.so.*",
	"/usr/lib64/ld-linux-*.so.*",
	"/usr/lib/*-linux-gnu*/ld-linux-*.so.*",
}

func isMuslLinuxWith(stat func(string) (os.FileInfo, error), glob func(string) ([]string, error)) bool {
	if _, err := stat("/etc/alpine-release"); err == nil {
		return true
	}
	matches, _ := glob("/lib/ld-musl-*.so.1")
	if len(matches) == 0 {
		return false
	}
	for _, pattern := range glibcLoaderGlobs {
		if glibc, _ := glob(pattern); len(glibc) > 0 {
			return false
		}
	}
	return true
}

var versionPattern = regexp.MustCompile(`\d+\.\d+\.\d+\.\d+`)

func locateExplicitExecutable(ctx context.Context, path string) (Executable, error) {
	exe, err := explicitExecutable(ctx, path)
	if err != nil {
		return Executable{}, err
	}
	if err := checkLibraries(ctx, exe.Path, false); err != nil {
		return Executable{}, err
	}
	return exe, nil
}

// explicitExecutable checks the --browser-executable path and reads its
// version from `<path> --version`.
func explicitExecutable(ctx context.Context, path string) (Executable, error) {
	path, err := filepath.Abs(path)
	if err != nil {
		return Executable{}, fmt.Errorf("resolve the browser executable path: %w", err)
	}
	info, err := os.Stat(path)
	if err != nil {
		return Executable{}, &UnavailableError{Reason: fmt.Sprintf("The browser executable `%s` does not exist: %v", path, err)}
	}
	if info.IsDir() {
		return Executable{}, &UnavailableError{Reason: fmt.Sprintf("The browser executable `%s` is a directory.", path)}
	}
	cmdCtx, cancel := context.WithTimeout(ctx, versionTimeout)
	defer cancel()
	cmd := exec.CommandContext(cmdCtx, path, "--version")
	cmd.Env = browserEnv()
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	if err := cmd.Start(); err != nil {
		if ctx.Err() != nil {
			return Executable{}, ctx.Err()
		}
		if cmdCtx.Err() != nil {
			return Executable{}, cmdCtx.Err()
		}
		return Executable{}, &UnavailableError{Reason: fmt.Sprintf("The browser executable `%s` could not start: %v", path, err)}
	}
	// A browser can start even if its version command exits unsuccessfully.
	_ = cmd.Wait()
	if err := ctx.Err(); err != nil {
		return Executable{}, err
	}
	return Executable{Path: path, Version: versionPattern.FindString(strings.TrimSpace(out.String()))}, nil
}
