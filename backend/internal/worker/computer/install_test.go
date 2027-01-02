package computer

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/util/testutil"
)

func TestInstallBinaryVerifiesSHA256(t *testing.T) {
	t.Parallel()

	payload := []byte("#!/bin/sh\necho fake-computer-companion\n")
	sum := sha256.Sum256(payload)
	hexSum := hex.EncodeToString(sum[:])

	var hits int
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		w.Header().Set("Content-Length", strconv.Itoa(len(payload)))
		_, _ = w.Write(payload)
	}))
	defer srv.Close()

	dir := t.TempDir()
	pin := BinaryPin{
		Name:    "leapmux-computer-use",
		Version: "0.0.1",
		URL:     srv.URL + "/leapmux-computer-use",
		Size:    int64(len(payload)),
		SHA256:  hexSum,
	}

	// Bad hash must fail cleanly without leaving target binary.
	badPin := pin
	badPin.SHA256 = hex.EncodeToString(make([]byte, 32))
	_, err := InstallBinary(context.Background(), InstallOptions{
		Dir:        dir,
		Pin:        badPin,
		HTTPClient: srv.Client(),
	})
	require.Error(t, err)
	_, statErr := os.Stat(filepath.Join(dir, "leapmux-computer-use"))
	assert.ErrorIs(t, statErr, os.ErrNotExist)

	// Valid hash installs atomically.
	hits = 0
	outPath, err := InstallBinary(context.Background(), InstallOptions{
		Dir:        dir,
		Pin:        pin,
		HTTPClient: srv.Client(),
	})
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(dir, "leapmux-computer-use"), outPath)
	assert.Equal(t, 1, hits)

	got, err := os.ReadFile(outPath)
	require.NoError(t, err)
	assert.True(t, bytes.Equal(payload, got))

	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	assert.Len(t, entries, 2, "the program and the lock file")
}

func TestInstallBinaryReplacesAPresentFile(t *testing.T) {
	t.Parallel()

	payloadV1 := []byte("#!/bin/sh\necho companion-v1\n")
	sumV1 := sha256.Sum256(payloadV1)
	hexV1 := hex.EncodeToString(sumV1[:])

	payloadV2 := []byte("#!/bin/sh\necho companion-v2-updated\n")
	sumV2 := sha256.Sum256(payloadV2)
	hexV2 := hex.EncodeToString(sumV2[:])

	currentPayload := payloadV1
	var hits int
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		w.Header().Set("Content-Length", strconv.Itoa(len(currentPayload)))
		_, _ = w.Write(currentPayload)
	}))
	defer srv.Close()

	dir := t.TempDir()
	pinV1 := BinaryPin{
		Name:    "leapmux-computer-use",
		Version: "1.0.0",
		URL:     srv.URL + "/v1",
		Size:    int64(len(payloadV1)),
		SHA256:  hexV1,
	}
	out1, err := InstallBinary(context.Background(), InstallOptions{
		Dir:        dir,
		Pin:        pinV1,
		HTTPClient: srv.Client(),
	})
	require.NoError(t, err)
	assert.Equal(t, 1, hits)

	// The file of another pin.
	currentPayload = payloadV2
	pinV2 := BinaryPin{
		Name:    "leapmux-computer-use",
		Version: "2.0.0",
		URL:     srv.URL + "/v2",
		Size:    int64(len(payloadV2)),
		SHA256:  hexV2,
	}
	out2, err := InstallBinary(context.Background(), InstallOptions{
		Dir:        dir,
		Pin:        pinV2,
		HTTPClient: srv.Client(),
	})
	require.NoError(t, err)
	assert.Equal(t, out1, out2)
	assert.Equal(t, 2, hits)
	got, err := os.ReadFile(out2)
	require.NoError(t, err)
	assert.Equal(t, payloadV2, got, "installed binary must contain v2 bytes after pin change")

	// A file that another program changed.
	testutil.WriteExecutable(t, out2, "corrupted")
	out3, err := InstallBinary(context.Background(), InstallOptions{
		Dir:        dir,
		Pin:        pinV2,
		HTTPClient: srv.Client(),
	})
	require.NoError(t, err)
	assert.Equal(t, 3, hits)
	got, err = os.ReadFile(out3)
	require.NoError(t, err)
	assert.Equal(t, payloadV2, got)
}

func TestLocateCompanionBinaryAndPlatformSetupArtifacts_IsolatedFixtures(t *testing.T) {
	t.Parallel()

	// 1. CompanionSocketEndpoint strips locallisten schemes to real OS paths.
	epUnix, err := CompanionSocketEndpoint("unix:/run/user/1000/leapmux/computer.sock")
	require.NoError(t, err)
	assert.Equal(t, "/run/user/1000/leapmux/computer.sock", epUnix)

	epWin, err := CompanionSocketEndpoint("npipe:leapmux-computer-0123456789abcdef")
	require.NoError(t, err)
	assert.Equal(t, `\\.\pipe\leapmux-computer-0123456789abcdef`, epWin)

	_, err = CompanionSocketEndpoint("tcp:127.0.0.1:9999")
	require.Error(t, err)

	// 2. LinuxOpenH264Pin provides verified official Cisco v2.6.0 pins.
	for _, arch := range []string{"amd64", "arm64"} {
		pin, ok := LinuxOpenH264Pin(arch)
		require.True(t, ok, "expected Linux OpenH264 pin for %s", arch)
		assert.Equal(t, "libopenh264.so", pin.Name)
		assert.Equal(t, "2.6.0", pin.Version)
		assert.True(t, pin.Bzip2)
		assert.Greater(t, pin.Size, int64(100_000))
		assert.Len(t, pin.SHA256, 64)
	}

	// 3. macOS separate app bundle identity & per-user Aqua LaunchAgent plist.
	tmpDir := t.TempDir()
	rawBin := filepath.Join(tmpDir, "leapmux-computer-use")
	testutil.WriteExecutable(t, rawBin, "#!/bin/sh\nexit 0\n")

	bundleExec, err := StageMacOSCompanionAppBundle(tmpDir, rawBin)
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(tmpDir, MacOSCompanionBundleName, "Contents", "MacOS", "leapmux-computer-use"), bundleExec)
	plistBytes, err := os.ReadFile(filepath.Join(tmpDir, MacOSCompanionBundleName, "Contents", "Info.plist"))
	require.NoError(t, err)
	assert.Contains(t, string(plistBytes), MacOSCompanionBundleID)
	assert.Contains(t, string(plistBytes), "<key>LSUIElement</key>")
	assert.Contains(t, string(plistBytes), "<key>LSMinimumSystemVersion</key>\n  <string>14.0</string>")

	agentPlist := RenderMacOSLaunchAgentPlist(bundleExec, "/tmp/computer.sock")
	assert.Contains(t, agentPlist, "<string>Aqua</string>")
	assert.Contains(t, agentPlist, "<string>--socket</string>")
	assert.Contains(t, agentPlist, "<string>/tmp/computer.sock</string>")

	// 3b. LaunchServices must open a standalone companion, outside LeapMux Desktop.
	cmdPath, args, usesBundle := PrepareMacOSLaunchSpec(CompanionLaunchSpec{
		BinaryPath:     bundleExec,
		SocketEndpoint: "/tmp/computer.sock",
	})
	assert.True(t, usesBundle)
	assert.Equal(t, "/usr/bin/open", cmdPath)
	assert.Equal(t, []string{"-W", "-n", "-g", "-a", filepath.Join(tmpDir, MacOSCompanionBundleName), "--args", "--socket", "/tmp/computer.sock"}, args)

	// macOS attributes Screen Recording to the outer app for a nested helper.
	desktopRoot := filepath.Join(tmpDir, "LeapMux Desktop.app")
	desktopContents := filepath.Join(desktopRoot, "Contents")
	require.NoError(t, os.MkdirAll(filepath.Join(desktopContents, "MacOS"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(desktopContents, "Info.plist"), []byte("<plist><dict><key>CFBundleIdentifier</key><string>dev.leapmux.desktop</string><key>CFBundleExecutable</key><string>LeapMux Desktop</string></dict></plist>"), 0o644))
	outerBin := filepath.Join(desktopContents, "MacOS", "leapmux-computer-use")
	testutil.WriteExecutable(t, outerBin, "#!/bin/sh\nexit 0\n")
	if resolved, ok := ResolveMacOSCompanionAppBundle(outerBin); ok {
		t.Fatalf("ResolveMacOSCompanionAppBundle must never resolve outer Desktop app, got %q", resolved)
	}
	outerCmd, _, outerUsesBundle := PrepareMacOSLaunchSpec(CompanionLaunchSpec{
		BinaryPath:     outerBin,
		SocketEndpoint: "/tmp/computer.sock",
	})
	assert.False(t, outerUsesBundle, "PrepareMacOSLaunchSpec must never invoke outer LeapMux Desktop.app via /usr/bin/open")
	assert.Empty(t, outerCmd)
	bareCmd, _, bareUsesBundle := PrepareMacOSLaunchSpec(CompanionLaunchSpec{BinaryPath: rawBin})
	assert.False(t, bareUsesBundle)
	assert.Empty(t, bareCmd, "the Worker must refuse to launch a bare macOS companion")

	helperExec, err := StageMacOSCompanionAppBundle(filepath.Join(desktopContents, "Helpers"), rawBin)
	require.NoError(t, err)
	helperCmd, helperArgs, helperUsesBundle := PrepareMacOSLaunchSpec(CompanionLaunchSpec{
		BinaryPath:     helperExec,
		SocketEndpoint: "/tmp/computer.sock",
	})
	assert.False(t, helperUsesBundle)
	assert.Empty(t, helperCmd)
	assert.Empty(t, helperArgs)

	launchAgentsDir := filepath.Join(tmpDir, "LaunchAgents")
	plistPath, err := WritePerUserMacOSLaunchAgent(launchAgentsDir, bundleExec, "/tmp/computer.sock")
	require.NoError(t, err)
	writtenPlist, err := os.ReadFile(plistPath)
	require.NoError(t, err)
	assert.Equal(t, agentPlist, string(writtenPlist))

	// 4. Linux per-user systemd unit.
	unit := RenderLinuxUserSystemdUnit("/opt/leapmux/leapmux-computer-use", "/run/user/1000/computer.sock", "/cache/libopenh264.so")
	assert.Contains(t, unit, "PartOf=graphical-session.target")
	assert.Contains(t, unit, "--socket \"/run/user/1000/computer.sock\"")
	assert.Contains(t, unit, "--openh264 \"/cache/libopenh264.so\"")

	// 5. LocateCompanionBinary resolves extra install cache directories (preferring macOS bundle on darwin).
	if DefaultCompanionBinaryName() != "leapmux-computer-use" {
		testutil.WriteExecutable(t, filepath.Join(tmpDir, DefaultCompanionBinaryName()), "echo ok\r\n")
	}
	found := LocateCompanionBinary(tmpDir)
	assert.NotEmpty(t, found)
	assert.Contains(t, found, "leapmux-computer-use")
}

func TestLocateCompanionBinary_RejectsNonExecutableUnixFile(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("Unix execute-bit check applies on Unix targets")
	}
	dir := t.TempDir()
	nonExec := filepath.Join(dir, "leapmux-computer-use")
	require.NoError(t, os.WriteFile(nonExec, []byte("#!/bin/sh\nexit 0\n"), 0o644))

	// Direct check must reject mode 0644 file without execute bit.
	assert.False(t, isExecutableFile(nonExec), "non-executable Unix file must be rejected")

	// After chmod 0755, it is accepted.
	require.NoError(t, os.Chmod(nonExec, 0o755))
	assert.True(t, isExecutableFile(nonExec), "executable Unix file must be accepted")
}

func TestLinuxCompanionUnitLiteralPaths(t *testing.T) {
	t.Parallel()
	unit := RenderLinuxUserSystemdUnit("/home/test/%h/companion", "/run/user/10/$name.sock", "")
	assert.Contains(t, unit, `"/home/test/%%h/companion" --socket "/run/user/10/$$name.sock"`)
	assert.NotContains(t, unit, "--openh264")
	// The companion ends without an error when its Worker ends.
	assert.Contains(t, unit, "\nRestart=always\n")
	assert.Contains(t, unit, "\nStartLimitIntervalSec=0\n")
}

func TestWriteLinuxUserUnit(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	binary := filepath.Join(dir, "user dir", "leapmux-computer-use")
	socket := filepath.Join(dir, "computer.sock")
	unit, err := WriteLinuxUserUnit(dir, binary, socket)
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(dir, "systemd", "user", "leapmux-computer-use.service"), unit)
	data, err := os.ReadFile(unit)
	require.NoError(t, err)
	assert.Contains(t, string(data), "PartOf=graphical-session.target")
	assert.Contains(t, string(data), "WantedBy=graphical-session.target")
	assert.NotContains(t, string(data), "User=")
	assert.NotContains(t, string(data), "After=graphical-session.target")
	assert.NoDirExists(t, filepath.Join(filepath.Dir(unit), "graphical-session.target.wants"))
	for _, arg := range []string{"", "relative"} {
		_, err = WriteLinuxUserUnit(dir, arg, socket)
		assert.Error(t, err)
		_, err = WriteLinuxUserUnit(dir, binary, arg)
		assert.Error(t, err)
	}
}

func TestInstallBinaryRemovesAProgramWithAnInvalidSize(t *testing.T) {
	t.Parallel()
	options := servePin(t, "BZh9\x17\x72\x45\x38\x50\x90\x00\x00\x00\x00") // An archive of nothing.
	options.Pin.Bzip2 = true
	_, err := InstallBinary(t.Context(), options)
	require.ErrorContains(t, err, "invalid extracted size 0")
	entries, err := os.ReadDir(options.Dir)
	require.NoError(t, err)
	require.Len(t, entries, 1, "only the lock file stays")
	assert.Equal(t, installLockFileName, entries[0].Name())
}

// servePin serves content as a pinned companion.
func servePin(t *testing.T, content string) InstallOptions {
	t.Helper()
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(content))
	}))
	t.Cleanup(server.Close)
	sum := sha256.Sum256([]byte(content))
	return InstallOptions{
		Dir: t.TempDir(), HTTPClient: server.Client(),
		Pin: BinaryPin{Name: DefaultCompanionBinaryName(), URL: server.URL, SHA256: hex.EncodeToString(sum[:])},
	}
}

func TestInstallAsksTheServerForAnUnknownSize(t *testing.T) {
	t.Parallel()
	options := servePin(t, "pinned companion")
	installed, err := InstallBinary(t.Context(), options)
	require.NoError(t, err)
	content, err := os.ReadFile(installed)
	require.NoError(t, err)
	assert.Equal(t, "pinned companion", string(content))

	for name, tc := range map[string]struct {
		respond http.HandlerFunc
		want    string
	}{
		"no size":  {func(w http.ResponseWriter, _ *http.Request) { w.(http.Flusher).Flush() }, "does not state the size"},
		"no file":  {http.NotFound, "HTTP 404"},
		"no bytes": {func(http.ResponseWriter, *http.Request) {}, "the file has 0 bytes"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			options := servePin(t, "")
			server := httptest.NewTLSServer(tc.respond)
			t.Cleanup(server.Close)
			options.HTTPClient, options.Pin.URL = server.Client(), server.URL
			_, err := InstallBinary(t.Context(), options)
			require.ErrorContains(t, err, tc.want)
		})
	}

	options = servePin(t, "pinned companion")
	options.Pin.URL = "http://example.invalid/companion"
	_, err = InstallBinary(t.Context(), options)
	require.ErrorContains(t, err, "must use https://")
}

func TestInstallRemovesTheStagingDirectoryOfAnInterruptedInstall(t *testing.T) {
	t.Parallel()
	options := servePin(t, "pinned companion")
	interrupted := filepath.Join(options.Dir, "leapmux-computer-staging-123")
	require.NoError(t, os.Mkdir(interrupted, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(interrupted, "download"), []byte("partial"), 0o600))
	unrelated := filepath.Join(options.Dir, "codecs")
	require.NoError(t, os.Mkdir(unrelated, 0o700))

	_, err := InstallBinary(t.Context(), options)
	require.NoError(t, err)
	assert.NoDirExists(t, interrupted)
	assert.DirExists(t, unrelated)
}

// Not parallel: the directory comes from the environment of the process.
func TestCompanionIsInTheCacheDirectoryOfLeapMux(t *testing.T) {
	cache := t.TempDir()
	t.Setenv("XDG_CACHE_HOME", cache)
	assert.Equal(t, filepath.Join(cache, "leapmux", "computer"), DefaultCompanionInstallDir())
	assert.Equal(t, filepath.Join(cache, "leapmux", "computer", "codecs"), DefaultOpenH264InstallDir())

	for _, name := range []string{"XDG_CACHE_HOME", "LOCALAPPDATA", "HOME", "USERPROFILE"} {
		t.Setenv(name, "")
	}
	// A relative directory would make the Worker start a program from its working directory.
	assert.Empty(t, DefaultCompanionInstallDir())
	assert.Empty(t, DefaultOpenH264InstallDir())
	for _, goos := range []string{"darwin", "linux", "windows"} {
		for _, candidate := range companionCandidates(goos, "", nil, "", false) {
			assert.True(t, filepath.IsAbs(candidate), "%s: %s", goos, candidate)
		}
	}
}
