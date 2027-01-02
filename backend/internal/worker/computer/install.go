package computer

import (
	"compress/bzip2"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/leapmux/leapmux/internal/util/execfile"
	"github.com/leapmux/leapmux/internal/util/filelock"
	"github.com/leapmux/leapmux/util/accountpaths"
	"github.com/leapmux/leapmux/util/atomicfile"
	"github.com/leapmux/leapmux/util/verifieddownload"
)

// BinaryPin identifies a pinned, SHA-256-verified companion or codec binary download.
type BinaryPin struct {
	Name    string
	Version string
	URL     string
	// Size is the size of the download in bytes. 0 means unknown, and the server then
	// states it. SHA256 decides in both cases whether the download is the right one.
	Size   int64
	SHA256 string
	Bzip2  bool
}

// dirName is the name of a directory that holds only this download. A file that is there
// is thus the right one, because InstallBinary verifies the download before it writes the
// file.
func (p BinaryPin) dirName() string {
	return fmt.Sprintf("%s-%.12s", p.Version, strings.ToLower(p.SHA256))
}

// InstallOptions configures verified installation of leapmux-computer-use or Cisco OpenH264.
type InstallOptions struct {
	Dir        string
	Pin        BinaryPin
	HTTPClient *http.Client
	OnProgress func(percent int32)
}

const (
	installLockFileName = "install.lock"
	stagingDirPrefix    = "leapmux-computer-staging-"
	maxExtractedBytes   = 256 << 20

	// MacOSCompanionBundleName is the separate per-user app bundle identity
	// used on macOS so Screen Recording & Accessibility TCC grants belong
	// strictly to the companion, never to the leapmux Worker binary.
	MacOSCompanionBundleName = "LeapMux Computer Use.app"
	MacOSCompanionBundleID   = "dev.leapmux.computer"

	// minimumMacOSVersion is the version that the companion is built for, so an older
	// system cannot start it.
	minimumMacOSVersion = "14.0"
)

// DefaultCompanionInstallDir returns the directory in the LeapMux cache where
// `leapmux daemon worker computer install` stores the companion binary and
// macOS companion bundle. It is empty for an account without a home directory. No
// shared directory replaces it, because the Worker starts the program that it finds
// there.
func DefaultCompanionInstallDir() string {
	root := accountpaths.CacheRoot(os.Getenv)
	if !filepath.IsAbs(root) {
		home, err := os.UserHomeDir()
		if err != nil || !filepath.IsAbs(home) {
			return ""
		}
		root = accountpaths.CacheRootIn(os.Getenv, home)
	}
	return filepath.Join(root, "computer")
}

// DefaultOpenH264InstallDir returns the per-user cache directory for Cisco's
// on-demand verified OpenH264 shared library on Linux. It is empty for an account
// without a home directory.
func DefaultOpenH264InstallDir() string {
	dir := DefaultCompanionInstallDir()
	if dir == "" {
		return ""
	}
	return filepath.Join(dir, "codecs")
}

// LinuxOpenH264Pin returns Cisco's pinned official OpenH264 v2.6.0 Linux binary
// pin for goarch ("amd64" or "arm64"). Used only when allow_openh264_download
// is explicitly enabled and no usable hardware H.264 encoder is present.
//
// The companion supports only version 2.6 (SUPPORTED_VERSION in
// computer/rust/src/platform/linux/encode/openh264.rs), because a minor version can
// change the size of its structures.
func LinuxOpenH264Pin(goarch string) (BinaryPin, bool) {
	switch goarch {
	case "amd64":
		return BinaryPin{
			Name:    "libopenh264.so",
			Version: "2.6.0",
			URL:     "https://ciscobinary.openh264.org/libopenh264-2.6.0-linux64.8.so.bz2",
			Size:    634264,
			SHA256:  "27ab53323c110b76214c1c72222f459d17febbcd1e252136cadc292b0308d75b",
			Bzip2:   true,
		}, true
	case "arm64":
		return BinaryPin{
			Name:    "libopenh264.so",
			Version: "2.6.0",
			URL:     "https://ciscobinary.openh264.org/libopenh264-2.6.0-linux-arm64.8.so.bz2",
			Size:    619371,
			SHA256:  "a78aea7970150f46bcd3bb7994c9e6dd90bd7a9ea785920f5a73f6964e3fcda7",
			Bzip2:   true,
		}, true
	default:
		return BinaryPin{}, false
	}
}

// InstallBinary downloads, verifies (SHA-256), optionally decompresses (bzip2),
// and atomically installs a pinned executable or shared library into opts.Dir. It
// replaces a present file.
func InstallBinary(ctx context.Context, opts InstallOptions) (string, error) {
	if strings.TrimSpace(opts.Dir) == "" {
		return "", errors.New("computer install: target directory is required")
	}
	if opts.Pin.Name == "" || opts.Pin.URL == "" || opts.Pin.SHA256 == "" {
		return "", errors.New("computer install: pin requires name, url, and sha256")
	}
	if err := os.MkdirAll(opts.Dir, 0o755); err != nil {
		return "", fmt.Errorf("computer install: create dir %s: %w", opts.Dir, err)
	}
	lockFile, err := filelock.Open(filepath.Join(opts.Dir, installLockFileName), false)
	if err != nil {
		return "", fmt.Errorf("computer install: open lock: %w", err)
	}
	defer func() { _ = lockFile.Close() }()
	if err := filelock.Lock(ctx, lockFile); err != nil {
		return "", fmt.Errorf("computer install: acquire lock: %w", err)
	}
	defer func() { _ = filelock.Unlock(lockFile) }()

	if err := removeInterruptedInstalls(opts.Dir); err != nil {
		return "", err
	}
	staging, err := os.MkdirTemp(opts.Dir, stagingDirPrefix+"*")
	if err != nil {
		return "", fmt.Errorf("computer install: create staging dir: %w", err)
	}
	defer func() { _ = os.RemoveAll(staging) }()

	client := opts.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: 15 * time.Minute}
	}
	size := opts.Pin.Size
	if size == 0 {
		if size, err = downloadSize(ctx, client, opts.Pin.URL); err != nil {
			return "", fmt.Errorf("computer install: download %s: %w", opts.Pin.Name, err)
		}
	}
	archive, err := verifieddownload.Fetch(ctx, client, verifieddownload.Spec{
		URL:    opts.Pin.URL,
		Size:   size,
		SHA256: opts.Pin.SHA256,
	}, staging, opts.OnProgress)
	if err != nil {
		return "", fmt.Errorf("computer install: download %s: %w", opts.Pin.Name, err)
	}
	defer func() { _ = archive.Close() }()

	target := filepath.Join(opts.Dir, opts.Pin.Name)
	if err := execfile.Replace(target, 0o755, func(program io.Writer) error {
		var src io.Reader = archive
		if opts.Pin.Bzip2 {
			src = bzip2.NewReader(archive)
		}
		written, err := io.Copy(program, io.LimitReader(src, maxExtractedBytes+1))
		if err != nil {
			return fmt.Errorf("extract: %w", err)
		}
		if written == 0 || written > maxExtractedBytes {
			return fmt.Errorf("invalid extracted size %d", written)
		}
		return nil
	}); err != nil {
		return "", fmt.Errorf("computer install: write %s: %w", target, err)
	}
	return target, nil
}

// removeInterruptedInstalls removes what a killed install left in dir. The caller holds
// the install lock of dir, so no other install uses these directories.
func removeInterruptedInstalls(dir string) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return fmt.Errorf("computer install: read %s: %w", dir, err)
	}
	for _, entry := range entries {
		if !entry.IsDir() || !strings.HasPrefix(entry.Name(), stagingDirPrefix) {
			continue
		}
		if err := os.RemoveAll(filepath.Join(dir, entry.Name())); err != nil {
			return fmt.Errorf("computer install: remove an interrupted install: %w", err)
		}
	}
	return nil
}

// downloadSize returns the size that the server states for rawURL. It sends the request
// of the download itself and reads no body, because some servers refuse HEAD.
func downloadSize(ctx context.Context, client *http.Client, rawURL string) (int64, error) {
	if err := verifieddownload.RequireHTTPS(rawURL); err != nil {
		return 0, err
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return 0, fmt.Errorf("build request: %w", err)
	}
	response, err := verifieddownload.HTTPSOnlyClient(client).Do(request)
	if err != nil {
		return 0, err
	}
	defer func() { _ = response.Body.Close() }()
	switch size := response.ContentLength; {
	case response.StatusCode != http.StatusOK:
		return 0, fmt.Errorf("HTTP %d", response.StatusCode)
	case size < 0:
		return 0, errors.New("the server does not state the size of the file")
	case size == 0 || size > maxExtractedBytes:
		return 0, fmt.Errorf("the file has %d bytes, and the limit is %d", size, maxExtractedBytes)
	default:
		return size, nil
	}
}

// DefaultCompanionBinaryName returns the OS-appropriate leapmux-computer-use filename.
func DefaultCompanionBinaryName() string {
	if runtime.GOOS == "windows" {
		return "leapmux-computer-use.exe"
	}
	return "leapmux-computer-use"
}

// CompanionSocketEndpoint converts a Worker `locallisten` socket URL into the
// raw OS socket path or Windows Named Pipe path required by `leapmux-computer-use --socket`.
func CompanionSocketEndpoint(socketURL string) (string, error) {
	trimmed := strings.TrimSpace(socketURL)
	if trimmed == "" {
		return "", errors.New("computer: socket URL is empty")
	}
	if rest, ok := strings.CutPrefix(trimmed, "unix:"); ok {
		if strings.TrimSpace(rest) == "" {
			return "", errors.New("computer: unix socket path is empty")
		}
		return rest, nil
	}
	if rest, ok := strings.CutPrefix(trimmed, "npipe:"); ok {
		rest = strings.TrimSpace(rest)
		if rest == "" {
			return "", errors.New("computer: named pipe name is empty")
		}
		if strings.HasPrefix(rest, `\\.\pipe\`) {
			return rest, nil
		}
		return `\\.\pipe\` + rest, nil
	}
	if strings.HasPrefix(trimmed, "/") || strings.HasPrefix(trimmed, `\\.\pipe\`) {
		return trimmed, nil
	}
	return "", fmt.Errorf("computer: unsupported local IPC socket URL %q", socketURL)
}

// StageMacOSCompanionAppBundle prepares a standalone per-user `LeapMux Computer Use.app`
// bundle inside targetDir containing its own Info.plist (separate CFBundleIdentifier
// and LSUIElement=true) and companion executable so macOS TCC permissions belong
// exclusively to the companion app, never to the leapmux Worker binary.
func StageMacOSCompanionAppBundle(targetDir, binaryPath string) (string, error) {
	if strings.TrimSpace(targetDir) == "" || strings.TrimSpace(binaryPath) == "" {
		return "", errors.New("computer: targetDir and binaryPath are required to stage macOS companion bundle")
	}
	data, err := os.ReadFile(binaryPath)
	if err != nil {
		return "", fmt.Errorf("computer: read companion binary %s: %w", binaryPath, err)
	}
	if len(data) == 0 {
		return "", fmt.Errorf("computer: companion binary %s is empty", binaryPath)
	}
	contentsDir := filepath.Join(targetDir, MacOSCompanionBundleName, "Contents")
	macOSDir := filepath.Join(contentsDir, "MacOS")
	if err := os.MkdirAll(macOSDir, 0o755); err != nil {
		return "", fmt.Errorf("computer: create macOS bundle dir: %w", err)
	}
	plist := fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>CFBundleDevelopmentRegion</key>
  <string>en</string>
  <key>CFBundleExecutable</key>
  <string>leapmux-computer-use</string>
  <key>CFBundleIdentifier</key>
  <string>%s</string>
  <key>CFBundleName</key>
  <string>LeapMux Computer Use</string>
  <key>CFBundlePackageType</key>
  <string>APPL</string>
  <key>CFBundleShortVersionString</key>
  <string>1.0</string>
  <key>LSMinimumSystemVersion</key>
  <string>%s</string>
  <key>LSUIElement</key>
  <true/>
</dict>
</plist>
`, MacOSCompanionBundleID, minimumMacOSVersion)
	if err := atomicfile.WriteFile(filepath.Join(contentsDir, "Info.plist"), []byte(plist), 0o644); err != nil {
		return "", fmt.Errorf("computer: write companion Info.plist: %w", err)
	}
	execDest := filepath.Join(macOSDir, "leapmux-computer-use")
	if err := execfile.Replace(execDest, 0o755, func(program io.Writer) error {
		_, err := program.Write(data)
		return err
	}); err != nil {
		return "", fmt.Errorf("computer: write companion bundle executable: %w", err)
	}
	return execDest, nil
}

// RenderMacOSLaunchAgentPlist renders a per-user Aqua LaunchAgent plist for
// LeapMux Computer Use. It runs strictly in the user's own GUI session
// (LimitLoadToSessionType=Aqua), never as root or a LaunchDaemon.
func RenderMacOSLaunchAgentPlist(appExecPath, socketEndpoint string) string {
	return fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>Label</key>
  <string>%s</string>
  <key>LimitLoadToSessionType</key>
  <string>Aqua</string>
  <key>ProgramArguments</key>
  <array>
    <string>%s</string>
    <string>--socket</string>
    <string>%s</string>
  </array>
  <key>KeepAlive</key>
  <true/>
</dict>
</plist>
`, MacOSCompanionBundleID, xmlEscapeText(appExecPath), xmlEscapeText(socketEndpoint))
}

// WritePerUserMacOSLaunchAgent writes the per-user Aqua LaunchAgent plist into
// launchAgentsDir (e.g. `~/Library/LaunchAgents` in production, or a temp dir
// in isolated tests). It never modifies system-wide LaunchDaemons.
func WritePerUserMacOSLaunchAgent(launchAgentsDir, appExecPath, socketEndpoint string) (string, error) {
	if strings.TrimSpace(launchAgentsDir) == "" || strings.TrimSpace(appExecPath) == "" || strings.TrimSpace(socketEndpoint) == "" {
		return "", errors.New("computer: launchAgentsDir, appExecPath, and socketEndpoint are required")
	}
	if err := os.MkdirAll(launchAgentsDir, 0o755); err != nil {
		return "", fmt.Errorf("computer: create LaunchAgents dir: %w", err)
	}
	plistPath := filepath.Join(launchAgentsDir, MacOSCompanionBundleID+".plist")
	content := RenderMacOSLaunchAgentPlist(appExecPath, socketEndpoint)
	if err := atomicfile.WriteFile(plistPath, []byte(content), 0o644); err != nil {
		return "", fmt.Errorf("computer: write LaunchAgent plist: %w", err)
	}
	return plistPath, nil
}

func xmlEscapeText(s string) string {
	repl := strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;", "'", "&apos;")
	return repl.Replace(s)
}

// RenderLinuxUserSystemdUnit renders a per-user `systemd --user` unit bound to
// the user's graphical session (`graphical-session.target`), never a system service.
//
// The companion ends without an error when its Worker ends or closes the connection, so
// systemd must start it again after each end. The unit has no start limit, because a
// Worker that is off for a minute would otherwise leave the unit stopped.
func RenderLinuxUserSystemdUnit(execPath, socketEndpoint, openh264Path string) string {
	// systemd expands specifiers and variables even inside quoted arguments.
	escape := strings.NewReplacer("%", "%%", "$", "$$")
	execStart := fmt.Sprintf("%q --socket %q", escape.Replace(execPath), escape.Replace(socketEndpoint))
	if strings.TrimSpace(openh264Path) != "" {
		execStart += fmt.Sprintf(" --openh264 %q", escape.Replace(openh264Path))
	}
	return fmt.Sprintf(`[Unit]
Description=LeapMux Computer Use Companion (Per-User Session)
PartOf=graphical-session.target
StartLimitIntervalSec=0

[Service]
Type=simple
ExecStart=%s
Restart=always
RestartSec=2

[Install]
WantedBy=graphical-session.target
`, execStart)
}

// WriteLinuxUserUnit prepares a unit for the user's graphical session.
// Only the user can enable or start it.
func WriteLinuxUserUnit(configDir, execPath, socketEndpoint string) (string, error) {
	if !filepath.IsAbs(configDir) || !filepath.IsAbs(execPath) || !filepath.IsAbs(socketEndpoint) {
		return "", errors.New("the user unit requires absolute configuration, executable and socket paths")
	}
	dir := filepath.Join(configDir, "systemd", "user")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	path := filepath.Join(dir, "leapmux-computer-use.service")
	unit := RenderLinuxUserSystemdUnit(execPath, socketEndpoint, "")
	if err := atomicfile.WriteFile(path, []byte(unit), 0o600); err != nil {
		return "", err
	}
	return path, nil
}
