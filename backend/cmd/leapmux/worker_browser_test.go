package main

import (
	"archive/zip"
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/browser"
	"github.com/leapmux/leapmux/internal/worker/browser/browsertest"
)

// fakeBrowserProduct is what the fake browser answers to Browser.getVersion.
const fakeBrowserProduct = "FakeChrome/158.0.0.1"

// The browser forwards LC_* variables to its child process.
const fakeBrowserExtraURL = "LC_LEAPMUX_TEST_EXTRA_BROWSER_URL"

// runAsFakeBrowser lets this test binary stand in for a browser: `browser
// check` starts it as the browser executable, and Chromium's launch arguments
// mark that run. It answers the calls of a start over the CDP pipes, and its
// product states whether the start passed --no-sandbox. ok is false for any
// other run of the binary.
//
// A copy whose name starts with fail-chrome instead prints a loader error and
// exits 127, as a browser without its libraries does. A .cmd file cannot carry
// Chrome's arguments through cmd.exe, so the failing browser is this binary
// under that name rather than a script.
func runAsFakeBrowser(args []string) (code int, ok bool) {
	if strings.HasPrefix(filepath.Base(os.Args[0]), "fail-chrome") {
		fmt.Fprintln(os.Stderr, "chrome: error while loading shared libraries: libnss3.so: cannot open shared object file")
		return 127, true
	}
	if len(args) == 1 && args[0] == "--version" {
		// Locate asks an explicit executable for its version.
		fmt.Println("FakeChrome 158.0.0.1")
		return 0, true
	}
	if !slices.Contains(args, "--remote-debugging-pipe") {
		return 0, false
	}
	in, out, err := fakeBrowserPipes(args)
	if err != nil {
		_, _ = fmt.Fprintln(os.Stderr, err)
		return 2, true
	}
	product := fakeBrowserProduct
	if slices.Contains(args, "--no-sandbox") {
		product += " (no sandbox)"
	}
	reader := bufio.NewReader(in)
	var proxyURL string
	for {
		raw, err := reader.ReadBytes(0)
		if err != nil {
			return 0, true
		}
		var call struct {
			ID     int    `json:"id"`
			Method string `json:"method"`
			Params struct {
				ProxyServer string `json:"proxyServer"`
				URL         string `json:"url"`
			} `json:"params"`
		}
		if json.Unmarshal(raw[:len(raw)-1], &call) != nil {
			continue
		}
		result := map[string]any{}
		switch call.Method {
		case "Browser.getVersion":
			result = map[string]any{"product": product, "protocolVersion": "1.3"}
		case "Target.createBrowserContext":
			proxyURL = call.Params.ProxyServer
			result["browserContextId"] = "fixture-context"
		case "Target.createTarget":
			result["targetId"] = "fixture-target"
		case "Target.attachToTarget":
			result["sessionId"] = "fixture-session"
		case "Target.closeTarget":
			result["success"] = true
		case "Page.navigate":
			result["frameId"] = "fixture-frame"
			if extra := os.Getenv(fakeBrowserExtraURL); extra != "" {
				if err := fakeBrowserNavigate(out, proxyURL, call.Params.URL, extra); err != nil {
					_, _ = fmt.Fprintln(os.Stderr, err)
					return 2, true
				}
			}
		}
		reply, _ := json.Marshal(map[string]any{"id": call.ID, "result": result})
		if _, err := out.Write(append(reply, 0)); err != nil {
			return 0, true
		}
		if call.Method == "Browser.close" {
			return 0, true
		}
	}
}

// fakeBrowserNavigate sends the page request and the test's extra request
// through the browser context's proxy. It then reports the title it read.
func fakeBrowserNavigate(out io.Writer, proxyURL, page, extra string) error {
	proxy, err := url.Parse(proxyURL)
	if err != nil || proxy.Scheme != "socks5" || proxy.Host == "" {
		return fmt.Errorf("invalid proxy for the browser fixture: %q", proxyURL)
	}
	transport := &http.Transport{Proxy: http.ProxyURL(proxy)}
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport}
	load := func(address string) ([]byte, error) {
		resp, err := client.Get(address)
		if err != nil {
			return nil, err
		}
		defer func() { _ = resp.Body.Close() }()
		if resp.StatusCode != http.StatusOK {
			return nil, fmt.Errorf("browser fixture GET %s returned %s", address, resp.Status)
		}
		return io.ReadAll(resp.Body)
	}
	body, err := load(page)
	if err != nil {
		return err
	}
	if _, err := load(extra); err != nil {
		return err
	}
	_, title, _ := strings.Cut(string(body), "<title>")
	title, _, _ = strings.Cut(title, "</title>")
	if title == "" {
		return errors.New("the loopback fixture page has no title")
	}
	event, err := json.Marshal(map[string]any{
		"method": "Target.targetInfoChanged",
		"params": map[string]any{"targetInfo": map[string]any{
			"targetId": "fixture-target", "browserContextId": "fixture-context",
			"type": "page", "title": title, "url": page,
		}},
	})
	if err != nil {
		return err
	}
	_, err = out.Write(append(event, 0))
	return err
}

// fakeBrowserPipes are the fake browser's CDP pipes: descriptors 3 (it reads)
// and 4 (it writes), or on Windows the two inherited handles that
// --remote-debugging-io-pipes=<read>,<write> gives in decimal.
func fakeBrowserPipes(args []string) (io.Reader, io.Writer, error) {
	if runtime.GOOS != "windows" {
		return os.NewFile(3, "cdp-in"), os.NewFile(4, "cdp-out"), nil
	}
	for _, arg := range args {
		value, ok := strings.CutPrefix(arg, "--remote-debugging-io-pipes=")
		if !ok {
			continue
		}
		readText, writeText, ok := strings.Cut(value, ",")
		if !ok {
			return nil, nil, errors.New("malformed --remote-debugging-io-pipes")
		}
		read, err := strconv.ParseUint(readText, 10, 64)
		if err != nil {
			return nil, nil, err
		}
		write, err := strconv.ParseUint(writeText, 10, 64)
		if err != nil {
			return nil, nil, err
		}
		return os.NewFile(uintptr(read), "cdp-in"), os.NewFile(uintptr(write), "cdp-out"), nil
	}
	return nil, nil, errors.New("no --remote-debugging-io-pipes")
}

// runBrowserCLI runs `leapmux daemon worker browser <args...>` for the Worker
// of dataDir, with no configuration file and none of the Worker's browser
// variables of the environment, so the developer's own settings never reach
// the test.
func runBrowserCLI(t *testing.T, dataDir string, args ...string) cliOutcome {
	t.Helper()
	return runBrowserCLIWithRunners(t, testCLIRunners(t), dataDir, args...)
}

func runBrowserCLIWithRunners(t *testing.T, runners cliRunners, dataDir string, args ...string) cliOutcome {
	t.Helper()
	t.Setenv("LEAPMUX_CONTROL_CONFIG_DIR", t.TempDir())
	t.Setenv("LEAPMUX_CONTROL_SOCK", "")
	t.Setenv("LEAPMUX_CONTROL_TOKEN", "")
	t.Setenv("LEAPMUX_HUB", "")
	command := append([]string{"daemon", "worker", "browser"}, args...)
	command = append(command, "--data-dir", dataDir, "--config", filepath.Join(dataDir, "absent-worker.yaml"))
	var stdout, stderr bytes.Buffer
	code := runCLI(t.Context(), command, strings.NewReader(""), &stdout, &stderr, runners)
	return cliOutcome{code: code, stdout: stdout.String(), stderr: stderr.String()}
}

// clearBrowserEnv removes the Worker's browser variables for the test.
func clearBrowserEnv(t *testing.T) {
	t.Helper()
	for _, name := range []string{
		"LEAPMUX_WORKER_BROWSER_EXECUTABLE",
		"LEAPMUX_WORKER_BROWSER_DOWNLOAD",
		"LEAPMUX_WORKER_BROWSER_NO_SANDBOX",
	} {
		t.Setenv(name, "")
		require.NoError(t, os.Unsetenv(name))
	}
}

// The install tests use the platform linux64 on every host: Install reads the
// executable's path from the extracted tree by the platform's layout, and no
// test starts the extracted program.
const fixturePlatform = "linux64"

// fixtureExecutable is where the linux64 layout keeps the executable inside
// the directory of version.
func fixtureExecutable(dir, version string) string {
	return filepath.Join(dir, version+"-"+fixturePlatform, "chrome-linux64", "chrome")
}

// fixtureArchive is a Chrome for Testing archive of the linux64 layout.
func fixtureArchive(t *testing.T) []byte {
	t.Helper()
	var buf bytes.Buffer
	w := zip.NewWriter(&buf)
	for _, entry := range []struct {
		name string
		mode fs.FileMode
		body string
	}{
		{"chrome-linux64/", fs.ModeDir | 0o755, ""},
		{"chrome-linux64/chrome", 0o755, "#!/bin/sh\necho fake chrome\n"},
		{"chrome-linux64/deb.deps", 0o644, "libnss3 (>= 2:3.35)\n"},
	} {
		header := &zip.FileHeader{Name: entry.name, Method: zip.Deflate}
		header.SetMode(entry.mode)
		fw, err := w.CreateHeader(header)
		require.NoError(t, err)
		_, err = io.WriteString(fw, entry.body)
		require.NoError(t, err)
	}
	require.NoError(t, w.Close())
	return buf.Bytes()
}

// serveBrowserArchive serves the fixture archive over HTTPS as the pinned
// browser of version, returns runners wired to that archive, and returns the
// count of the downloads.
func serveBrowserArchive(t *testing.T, version string, mutate func(*browser.Pin)) (cliRunners, *atomic.Int32) {
	t.Helper()
	archive := fixtureArchive(t)
	sum := sha256.Sum256(archive)
	var requests atomic.Int32
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		_, _ = w.Write(archive)
	}))
	t.Cleanup(srv.Close)
	pin := browser.Pin{
		Platform: fixturePlatform,
		Version:  version,
		URL:      srv.URL + "/chrome-linux64.zip",
		Size:     int64(len(archive)),
		SHA256:   hex.EncodeToString(sum[:]),
	}
	if mutate != nil {
		mutate(&pin)
	}
	runners := testCLIRunners(t)
	runners.modes.browserInstallPin = &pin
	runners.modes.browserHTTPClient = srv.Client()
	return runners, &requests
}

// plantVersion makes dir hold an installed version, as an earlier install
// left it.
func plantVersion(t *testing.T, dir, version string) string {
	t.Helper()
	exe := fixtureExecutable(dir, version)
	require.NoError(t, os.MkdirAll(filepath.Dir(exe), 0o755))
	testutil.WriteExecutable(t, exe, "#!/bin/sh\necho older chrome\n")
	return filepath.Dir(filepath.Dir(exe))
}

// installResult reads the JSON result of `install`.
func installResult(t *testing.T, o cliOutcome) browserInstallResult {
	t.Helper()
	require.Equal(t, cli.ExitOK, o.code, o.stderr)
	var envelope struct {
		Data browserInstallResult `json:"data"`
	}
	require.NoError(t, json.Unmarshal([]byte(o.stdout), &envelope), o.stdout)
	return envelope.Data
}

func TestWorkerBrowserInstallIntoADirectoryKeepsItsOtherVersions(t *testing.T) {
	runners, requests := serveBrowserArchive(t, "9.0.0.1", nil)
	dir := t.TempDir()
	older := plantVersion(t, dir, "8.0.0.1")

	got := installResult(t, runBrowserCLIWithRunners(t, runners, t.TempDir(), "install", "--dir", dir, "--json"))
	assert.Equal(t, fixtureExecutable(dir, "9.0.0.1"), got.Executable)
	assert.Equal(t, "9.0.0.1", got.Version)
	assert.Empty(t, got.Link)
	assert.FileExists(t, got.Executable)
	assert.DirExists(t, older, "a directory that the user chose keeps its other versions")
	assert.Equal(t, int32(1), requests.Load())

	o := runBrowserCLIWithRunners(t, runners, t.TempDir(), "install", "--dir", dir, "-q")
	require.Equal(t, cli.ExitOK, o.code, o.stderr)
	assert.Equal(t, got.Executable+"\n", o.stdout, "-q prints the executable alone")
	assert.Equal(t, int32(1), requests.Load(), "an installed version downloads nothing")
}

func TestWorkerBrowserInstallIntoTheCacheDirectoryPrunesOlderVersions(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	runners, requests := serveBrowserArchive(t, "9.0.0.1", nil)
	dataDir := t.TempDir()
	chromeDir := browser.DefaultChromeDir()
	older := plantVersion(t, chromeDir, "8.0.0.1")

	got := installResult(t, runBrowserCLIWithRunners(t, runners, dataDir, "install", "--json"))
	assert.Equal(t, fixtureExecutable(chromeDir, "9.0.0.1"), got.Executable, "the default is the LeapMux cache directory")
	assert.FileExists(t, got.Executable)
	assert.NoDirExists(t, older, "the cache directory drops a version that no process runs")
	assert.Equal(t, int32(1), requests.Load())
}

func TestWorkerBrowserInstallRefusesAnArchiveThatDiffers(t *testing.T) {
	runners, _ := serveBrowserArchive(t, "9.0.0.1", func(pin *browser.Pin) { pin.SHA256 = strings.Repeat("0", 64) })
	dir := t.TempDir()

	o := runBrowserCLIWithRunners(t, runners, t.TempDir(), "install", "--dir", dir)
	assert.NotEqual(t, cli.ExitOK, o.code)
	assert.Contains(t, o.stderr, "download Chrome for Testing 9.0.0.1 for linux64")
	assert.NoFileExists(t, fixtureExecutable(dir, "9.0.0.1"))
	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	for _, entry := range entries {
		assert.False(t, entry.IsDir(), "a refused download leaves no directory: %s", entry.Name())
	}
}

// requireSymlinks skips a test on a Windows host that cannot create a
// symbolic link without a privilege.
func requireSymlinks(t *testing.T) {
	t.Helper()
	probe := filepath.Join(t.TempDir(), "probe")
	if err := os.Symlink(t.TempDir(), probe); err != nil {
		if runtime.GOOS == "windows" {
			t.Skipf("symbolic links need a privilege on this host: %v", err)
		}
		require.NoError(t, err)
	}
}

func TestWorkerBrowserInstallLinksTheExecutable(t *testing.T) {
	requireSymlinks(t)
	dir := t.TempDir()
	link := filepath.Join(t.TempDir(), "bin", "leapmux-browser")

	runnersFirst, _ := serveBrowserArchive(t, "9.0.0.1", nil)
	first := installResult(t, runBrowserCLIWithRunners(t, runnersFirst, t.TempDir(), "install", "--dir", dir, "--link", link, "--json"))
	assert.Equal(t, link, first.Link)
	target, err := os.Readlink(link)
	require.NoError(t, err)
	assert.Equal(t, first.Executable, target, "the link points at the absolute executable")

	runnersSecond, _ := serveBrowserArchive(t, "9.0.0.2", nil)
	second := installResult(t, runBrowserCLIWithRunners(t, runnersSecond, t.TempDir(), "install", "--dir", dir, "--link", link, "--json"))
	target, err = os.Readlink(link)
	require.NoError(t, err)
	assert.Equal(t, second.Executable, target, "a later install moves the link to its version")
	staged, err := filepath.Glob(link + ".leapmux-*")
	require.NoError(t, err)
	assert.Empty(t, staged, "no staged link stays behind")
}

func TestWorkerBrowserInstallRefusesToReplaceAFileWithALink(t *testing.T) {
	runners, _ := serveBrowserArchive(t, "9.0.0.1", nil)
	link := filepath.Join(t.TempDir(), "leapmux-browser")
	require.NoError(t, os.WriteFile(link, []byte("the user's own file"), 0o644))

	o := runBrowserCLIWithRunners(t, runners, t.TempDir(), "install", "--dir", t.TempDir(), "--link", link)
	assert.Equal(t, cli.ExitCode(cli.CodeConflict), o.code)
	assert.Contains(t, o.stderr, link+" exists and is not a symbolic link")
	content, err := os.ReadFile(link)
	require.NoError(t, err)
	assert.Equal(t, "the user's own file", string(content))
}

// fakeAptCache puts an apt-cache first on PATH that knows a candidate for each
// of packages and for nothing else. The real command takes every candidate in
// one `policy` call, so the fake answers for each argument after the verb.
func fakeAptCache(t *testing.T, packages ...string) {
	t.Helper()
	bin := t.TempDir()
	testutil.WriteExecutable(t, filepath.Join(bin, "apt-cache"), `#!/bin/sh
# apt-cache policy <packages...>
[ "$1" = policy ] || exit 0
shift
for pkg in "$@"; do
case " `+strings.Join(packages, " ")+` " in
*" $pkg "*) printf '%s:\n  Installed: (none)\n  Candidate: 1.0-1\n' "$pkg" ;;
esac
done
`)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
}

// plantDebDeps writes a browser executable with deb.deps beside it.
func plantDebDeps(t *testing.T, exe string) {
	t.Helper()
	require.NoError(t, os.MkdirAll(filepath.Dir(exe), 0o755))
	testutil.WriteExecutable(t, exe, "#!/bin/sh\n")
	require.NoError(t, os.WriteFile(filepath.Join(filepath.Dir(exe), "deb.deps"),
		[]byte("libasound2 (>= 1.0.17)\nlibgbm1 | libgbm1t64\nlibgone0 (>= 1)\n"), 0o644))
}

func TestWorkerBrowserDepsSucceedsWithoutAnInstalledBrowserWhenAptCacheIsUnavailable(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	o := runBrowserCLI(t, t.TempDir(), "deps")
	assert.Equal(t, cli.ExitOK, o.code, o.stderr)
	assert.Empty(t, o.stdout)
	assert.Empty(t, o.stderr)
}

func TestWorkerBrowserDepsResolvesTheDebDepsOfTheExecutable(t *testing.T) {
	exe := filepath.Join(t.TempDir(), "chrome-linux64", "chrome")
	plantDebDeps(t, exe)
	if runtime.GOOS == "linux" {
		fakeAptCache(t, "libasound2t64", "libgbm1")
	}
	// The images run the browser through a link; deb.deps lies beside the
	// link's target.
	given := exe
	if runtime.GOOS != "windows" {
		given = filepath.Join(t.TempDir(), "leapmux-browser")
		require.NoError(t, os.Symlink(exe, given))
	}

	o := runBrowserCLI(t, t.TempDir(), "deps", "--exe", given)
	require.Equal(t, cli.ExitOK, o.code, o.stderr)
	if runtime.GOOS != "linux" {
		assert.Empty(t, o.stdout, "outside Linux there is no package to install")
		assert.Empty(t, o.stderr)
		return
	}
	assert.Equal(t, "libasound2t64\nlibgbm1\n", o.stdout, "one package per line, the t64 name where only it has a candidate")
	assert.Contains(t, o.stderr, "warning: no package of this system provides: libgone0 (>= 1)")

	o = runBrowserCLI(t, t.TempDir(), "deps", "--exe", given, "--json")
	require.Equal(t, cli.ExitOK, o.code, o.stderr)
	assert.JSONEq(t, `{"data":{"packages":["libasound2t64","libgbm1"]}}`, o.stdout)
}

func TestWorkerBrowserDepsReadsTheBrowserOfTheCacheDirectory(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("only Linux resolves packages, and its layout is chrome-<platform>/chrome")
	}
	pin, ok := browser.HostPin()
	if !ok {
		t.Skip("only Linux resolves packages, and its layout is chrome-<platform>/chrome")
	}
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	dataDir := t.TempDir()
	plantDebDeps(t, filepath.Join(browser.DefaultChromeDir(), pin.Version+"-"+pin.Platform, "chrome-"+pin.Platform, "chrome"))
	fakeAptCache(t, "libasound2", "libgbm1t64", "libgone0")

	o := runBrowserCLI(t, dataDir, "deps", "-q")
	require.Equal(t, cli.ExitOK, o.code, o.stderr)
	assert.Equal(t, "libasound2\nlibgbm1t64\nlibgone0\n", o.stdout, "the first alternative with a candidate wins")
	assert.Empty(t, o.stderr)
}

func TestWorkerBrowserDepsRefusesAMissingExecutable(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Debian package resolution only applies to Linux")
	}
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	fakeAptCache(t, "libasound2")
	o := runBrowserCLI(t, t.TempDir(), "deps", "--exe", filepath.Join(t.TempDir(), "absent", "chrome"))
	assert.Equal(t, cli.ExitNotFound, o.code)
	assert.Contains(t, o.stderr, "does not exist")

	o = runBrowserCLI(t, t.TempDir(), "deps")
	assert.Equal(t, cli.ExitNotFound, o.code)
	assert.Contains(t, o.stderr, "no Chrome for Testing is installed in")
	assert.Contains(t, o.stderr, "leapmux daemon worker browser install")
}

// checkResult reads the JSON result of `check`.
func checkResult(t *testing.T, o cliOutcome) browserCheckResult {
	t.Helper()
	require.Equal(t, cli.ExitOK, o.code, o.stderr)
	var envelope struct {
		Data browserCheckResult `json:"data"`
	}
	require.NoError(t, json.Unmarshal([]byte(o.stdout), &envelope), o.stdout)
	return envelope.Data
}

func TestWorkerBrowserCheckStartsTheBrowserOverThePipe(t *testing.T) {
	clearBrowserEnv(t)
	exe, err := os.Executable()
	require.NoError(t, err)

	got := checkResult(t, runBrowserCLI(t, t.TempDir(), "check", "--exe", exe, "--json"))
	assert.Equal(t, exe, got.Executable)
	assert.Equal(t, fakeBrowserProduct, got.Version, "the version comes from the running browser")
	assert.Nil(t, got.StrayTraffic)

	// Without --exe, the check starts the Worker's configured browser, with
	// the Worker's sandbox setting.
	t.Setenv("LEAPMUX_WORKER_BROWSER_EXECUTABLE", exe)
	t.Setenv("LEAPMUX_WORKER_BROWSER_NO_SANDBOX", "true")
	o := runBrowserCLI(t, t.TempDir(), "check", "-q")
	require.Equal(t, cli.ExitOK, o.code, o.stderr)
	assert.Equal(t, fakeBrowserProduct+" (no sandbox)\n", o.stdout)
}

// failingBrowser returns this test binary under a name that makes
// runAsFakeBrowser print a loader error and exit, as a browser without its
// libraries does.
func failingBrowser(t *testing.T) string {
	t.Helper()
	exe, err := os.Executable()
	require.NoError(t, err)
	dir := t.TempDir()
	name := "fail-chrome"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	path := filepath.Join(dir, name)
	if err := os.Link(exe, path); err != nil {
		data, readErr := os.ReadFile(exe)
		require.NoError(t, readErr)
		testutil.WriteExecutable(t, path, string(data))
	}
	return path
}

func TestWorkerBrowserCheckReportsABrowserThatCannotStart(t *testing.T) {
	clearBrowserEnv(t)
	exe := failingBrowser(t)

	o := runBrowserCLI(t, t.TempDir(), "check", "--exe", exe)
	assert.Equal(t, cli.ExitUnavailable, o.code)
	assert.Contains(t, o.stderr, "did not start")
	assert.Contains(t, o.stderr, "libnss3.so: cannot open shared object file", "the message quotes the browser's last output")
	assert.Empty(t, o.stdout)

	absent := filepath.Join(t.TempDir(), "absent")
	o = runBrowserCLI(t, t.TempDir(), "check", "--exe", absent)
	assert.Equal(t, cli.ExitUnavailable, o.code)
	assert.Contains(t, o.stderr, "The browser executable `"+absent+"` does not exist")
}

func TestWorkerBrowserCheckDownloadsNothing(t *testing.T) {
	if _, ok := browser.HostPin(); !ok {
		t.Skip("Chrome for Testing has no build for this platform")
	}
	clearBrowserEnv(t)
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	dataDir := t.TempDir()

	o := runBrowserCLI(t, dataDir, "check")
	assert.Equal(t, cli.ExitNotFound, o.code)
	assert.Contains(t, o.stderr, "no browser is installed yet")
	if runtime.GOOS == "linux" {
		assert.Contains(t, o.stderr, browser.SetupCommand)
	} else {
		assert.Contains(t, o.stderr, "leapmux daemon worker browser install")
	}
	assert.NoDirExists(t, browser.DefaultChromeDir(), "the check downloads nothing")

	t.Setenv("LEAPMUX_WORKER_BROWSER_DOWNLOAD", "false")
	o = runBrowserCLI(t, dataDir, "check")
	assert.Equal(t, cli.ExitUnavailable, o.code)
	assert.Contains(t, o.stderr, "`--browser-download=false`")
	assert.Contains(t, o.stderr, "`leapmux daemon worker browser install`")
}

func TestWorkerBrowserCheckFailsWhenTheBrowserMakesAnExtraConnection(t *testing.T) {
	clearBrowserEnv(t)
	exe, err := os.Executable()
	require.NoError(t, err)
	var requests atomic.Int32
	extra := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		_, _ = io.WriteString(w, "fixture")
	}))
	t.Cleanup(extra.Close)
	t.Setenv(fakeBrowserExtraURL, extra.URL)
	dir := t.TempDir()
	runners := testCLIRunners(t)
	runners.modes.strayTrafficWindow = 100 * time.Millisecond
	o := runBrowserCLIWithRunners(t, runners, dir, "check", "--exe", exe, "--stray-traffic")

	assert.Equal(t, int32(1), requests.Load())
	assert.Equal(t, cli.ExitFailure, o.code, o.stderr)
	assert.Empty(t, o.stdout)
	assert.Contains(t, o.stderr, "the browser connected by itself to "+extra.Listener.Addr().String())
}

// The real browser passes the stray-traffic check, which the -browser images
// run at the end of their build.
func TestWorkerBrowserCheckFindsNoStrayTrafficFromTheRealBrowser(t *testing.T) {
	clearBrowserEnv(t)
	exe := browsertest.Executable(t)
	// As in the integration tests of package browser: the sandbox of a CI
	// container or of a runner that runs as root refuses to start.
	t.Setenv("LEAPMUX_WORKER_BROWSER_NO_SANDBOX", "true")

	got := checkResult(t, runBrowserCLI(t, t.TempDir(), "check", "--exe", exe, "--stray-traffic", "--json"))
	assert.Contains(t, got.Version, "Chrome/")
	require.NotNil(t, got.StrayTraffic)
	assert.True(t, strings.HasPrefix(got.StrayTraffic.Page, "localhost:"), got.StrayTraffic.Page)
	assert.Positive(t, got.StrayTraffic.Connections, "the page itself goes through the proxy")
}

// A link that points at a removed version still is a link, so a later install
// replaces it.
func TestLinkExecutableReplacesADanglingLink(t *testing.T) {
	t.Parallel()
	requireSymlinks(t)
	dir := t.TempDir()
	link := filepath.Join(dir, "leapmux-browser")
	require.NoError(t, os.Symlink(filepath.Join(dir, "removed-version", "chrome"), link))
	target := filepath.Join(dir, "new-version", "chrome")

	require.NoError(t, linkExecutable(target, link))
	got, err := os.Readlink(link)
	require.NoError(t, err)
	assert.Equal(t, target, got)
}

// A directory is no symbolic link: the link refuses it, and the directory
// keeps what it holds.
func TestLinkExecutableRefusesADirectory(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "leapmux-browser")
	require.NoError(t, os.MkdirAll(filepath.Join(path, "kept"), 0o755))

	err := linkExecutable(filepath.Join(t.TempDir(), "chrome"), path)
	var cliErr *cli.Error
	require.ErrorAs(t, err, &cliErr)
	assert.Equal(t, cli.CodeConflict, cliErr.Code)
	assert.Contains(t, cliErr.Message, path+" exists and is not a symbolic link")
	assert.DirExists(t, filepath.Join(path, "kept"))
}

// A path under a regular file cannot hold a link. The link fails, and leaves
// the file as it was.
func TestLinkExecutableFailsUnderARegularFile(t *testing.T) {
	t.Parallel()
	file := filepath.Join(t.TempDir(), "not-a-directory")
	require.NoError(t, os.WriteFile(file, []byte("kept"), 0o644))

	err := linkExecutable(filepath.Join(t.TempDir(), "chrome"), filepath.Join(file, "leapmux-browser"))
	require.Error(t, err)
	var cliErr *cli.Error
	assert.NotErrorAs(t, err, &cliErr, "a path that cannot hold a link is no conflict with an existing file: %v", err)
	content, readErr := os.ReadFile(file)
	require.NoError(t, readErr)
	assert.Equal(t, "kept", string(content))
	staged, globErr := filepath.Glob(filepath.Join(filepath.Dir(file), "*.leapmux-*"))
	require.NoError(t, globErr)
	assert.Empty(t, staged)
}

// The path flags take ~ for the home directory, and a relative path resolves
// against the working directory, so no path reaches exec's search of PATH.
func TestAbsolutePathExpandsTheHomeAndResolvesARelativePath(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	resolvedHome, err := os.UserHomeDir()
	require.NoError(t, err)
	cwd, err := os.Getwd()
	require.NoError(t, err)

	got, err := absolutePath("~/browsers")
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(resolvedHome, "browsers"), got)

	got, err = absolutePath(filepath.Join("rel", "chrome"))
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(cwd, "rel", "chrome"), got)

	absolute := filepath.Join(t.TempDir(), "x", "..", "chrome")
	got, err = absolutePath(absolute)
	require.NoError(t, err)
	assert.Equal(t, filepath.Clean(absolute), got)
}

// A browser that cannot run reports the message of a browser tab, as an
// unavailable failure that keeps its cause. Any other error passes through.
func TestBrowserUnavailableStatesTheReasonOfABrowserTab(t *testing.T) {
	t.Parallel()
	unavailable := &browser.UnavailableError{Reason: "Chrome for Testing has no build for this platform."}
	err := browserUnavailable(fmt.Errorf("install: %w", unavailable))
	var cliErr *cli.Error
	require.ErrorAs(t, err, &cliErr)
	assert.Equal(t, cli.CodeUnavailable, cliErr.Code)
	assert.Equal(t, unavailable.Reason, cliErr.Message)
	assert.ErrorIs(t, err, unavailable)

	other := errors.New("disk full")
	assert.Same(t, other, browserUnavailable(other))
	assert.NoError(t, browserUnavailable(nil))
}

// An executable with no deb.deps beside it, such as a distribution's
// Chromium, needs no package that `deps` knows: it prints an empty list, and
// the JSON form holds an empty array, not null.
func TestWorkerBrowserDepsPrintsAnEmptyListWithoutDebDeps(t *testing.T) {
	exe := filepath.Join(t.TempDir(), "chromium")
	testutil.WriteExecutable(t, exe, "#!/bin/sh\n")
	if runtime.GOOS == "linux" {
		// apt-cache is present, so only the missing deb.deps empties the list.
		fakeAptCache(t, "libasound2")
	}

	o := runBrowserCLI(t, t.TempDir(), "deps", "--exe", exe)
	require.Equal(t, cli.ExitOK, o.code, o.stderr)
	assert.Empty(t, o.stdout)
	assert.Empty(t, o.stderr)

	o = runBrowserCLI(t, t.TempDir(), "deps", "--exe", exe, "--json")
	require.Equal(t, cli.ExitOK, o.code, o.stderr)
	assert.JSONEq(t, `{"data":{"packages":[]}}`, o.stdout)
}
