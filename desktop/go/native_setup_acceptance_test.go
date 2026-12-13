package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	desktop "github.com/leapmux/leapmux/generated/proto/leapmux/desktop/v1"
	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/loopbackauth"
	"github.com/leapmux/leapmux/solo/solotest"
	"github.com/leapmux/leapmux/util/procutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/encoding/protojson"
)

// TestHostedDevtoolsSetup runs only from the native CLI job, after it
// builds the package. Its fixtures occupy the disposable runner's real account.
func TestHostedDevtoolsSetup(t *testing.T) {
	root := os.Getenv("LEAPMUX_NATIVE_SETUP_CHECKOUT")
	if root == "" {
		t.Skip("task test-native-setup supplies the packaged artifacts")
	}
	requireHostedNativeSetup(t)
	for _, key := range []string{"LEAPMUX_SETUP_TEST_ROOT", "LEAPMUX_SETUP_TEST_ACCOUNT", "LEAPMUX_SETUP_TEST_HOME", "LEAPMUX_CONTROL_CLI"} {
		t.Setenv(key, "")
	}
	cli, sidecar := nativeSetupPackage(t, root)
	account, err := user.Current()
	require.NoError(t, err)
	home, err := filepath.EvalSymlinks(account.HomeDir)
	require.NoError(t, err)
	t.Logf("Production package CLI %s, sidecar %s, OS account %s, home %s", cli, sidecar, account.Username, home)
	if runtime.GOOS == "windows" {
		t.Run("Windows accessibility control", func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
			defer cancel()
			cmd := exec.CommandContext(ctx, "powershell.exe", "-NoProfile", "-NonInteractive", "-MTA", "-File", filepath.Join("testdata", "native_setup_control.ps1"), t.TempDir())
			trace := string(nativeWindowOutput(t, cmd))
			if strings.Contains(trace, "PACKAGED_GUI_UNEXECUTED") {
				t.Skip(strings.TrimSpace(trace))
			}
			require.Contains(t, trace, "CONTROL_WINDOW_APPLIED")
		})
		t.Run("standard account profile", func(t *testing.T) {
			out := nativeOutput(t, "pwsh", "-NoLogo", "-NoProfile", "-NonInteractive", "-File", filepath.Join("testdata", "native_setup_standard_account.ps1"), "-Cli", cli)
			t.Log(strings.TrimSpace(string(out)))
		})
	}
	userDirectory := checkNativeCommands(t, cli, home)
	if runtime.GOOS == "windows" {
		t.Run("redirected Documents", func(t *testing.T) {
			prepareNativeWindowsAccountPath(t, userDirectory)
			checkRedirectedNativeDocuments(t, cli, userDirectory)
		})
	} else {
		t.Run("shell profiles", func(t *testing.T) {
			checkNativeProfiles(t, cli, userDirectory, nativeStatus(t, cli))
		})
	}
	t.Run("static Nushell profile", func(t *testing.T) {
		checkStaticNativeNuProfile(t, cli, nativeStatus(t, cli))
	})
	t.Run("packaged window", func(t *testing.T) {
		applied := false
		initialPassed := t.Run("initial", func(t *testing.T) {
			applied = checkPackagedSkillWindow(t, root, cli, sidecar, home)
			if !applied {
				t.Skip("the hosted session could not exercise the packaged window")
			}
		})
		t.Run("repeat", func(t *testing.T) {
			if !initialPassed || !applied {
				t.Skip("the initial packaged window did not complete Apply")
			}
			require.True(t, checkPackagedSkillWindow(t, root, cli, sidecar, home), "the second packaged window did not reach Apply")
		})
		if initialPassed && !applied {
			t.Skip("the hosted session could not exercise the packaged window")
		}
	})
	t.Run("sidecar restart", func(t *testing.T) {
		checkNativeSidecarRestart(t, sidecar, nativeStatus(t, cli))
	})
}

func requireHostedNativeSetup(t *testing.T) {
	t.Helper()
	require.Equal(t, "true", os.Getenv("GITHUB_ACTIONS"))
	require.Equal(t, "github-hosted", os.Getenv("RUNNER_ENVIRONMENT"))
	require.NotEmpty(t, os.Getenv("GITHUB_RUN_ID"))
}

func packagedWindowUnavailable(trace string, app *procutil.ProcessIdentity) (bool, error) {
	if !strings.Contains(trace, "PACKAGED_GUI_UNEXECUTED") {
		return false, nil
	}
	if app != nil && !app.Runs() {
		return false, errors.New("the packaged application exited before its window could be checked")
	}
	return true, nil
}

func TestPackagedWindowSkipRequiresTheLaunchedProcess(t *testing.T) {
	owner, ok := procutil.IdentifyProcess(os.Getpid())
	require.True(t, ok)
	const trace = "PACKAGED_GUI_UNEXECUTED No on-screen session."
	skip, err := packagedWindowUnavailable(trace, &owner)
	require.NoError(t, err)
	assert.True(t, skip)
	changed := owner
	changed.StartTime++
	skip, err = packagedWindowUnavailable(trace, &changed)
	require.Error(t, err)
	assert.False(t, skip)
}

// TestNativeSetupBrowserSignIn exercises the packaged window driver's browser
// step even on a test machine that cannot grant access to the native window.
func TestNativeSetupBrowserSignIn(t *testing.T) {
	root := os.Getenv("LEAPMUX_NATIVE_SETUP_CHECKOUT")
	if root == "" || runtime.GOOS != "darwin" {
		t.Skip("requires the macOS native setup browser fixture")
	}
	hub := solotest.Start(t)
	flow, err := loopbackauth.Start(loopbackauth.Request{HubBaseURL: hub.HubURL, App: loopbackauth.Desktop})
	require.NoError(t, err)
	t.Cleanup(flow.Close)
	input, err := json.Marshal(struct {
		Link     string `json:"link"`
		Password string `json:"password"`
	}{flow.AuthorizeURL(), solotest.LoginPassword})
	require.NoError(t, err)
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, "node", filepath.Join("testdata", "native_setup_browser.mjs"), root, hub.HubURL)
	cmd.Env = slices.DeleteFunc(os.Environ(), func(value string) bool {
		key, _, _ := strings.Cut(value, "=")
		return slices.Contains([]string{"DEBUG", "NODE_DEBUG", "NODE_OPTIONS", "PWDEBUG"}, key)
	})
	cmd.Stdin = bytes.NewReader(input)
	nativeWindowOutput(t, cmd)
	code, err := flow.Wait(ctx)
	require.NoError(t, err)
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}
	resp, err := loopbackauth.PostForm(ctx, client, hub.HubURL+"/oauth/token", flow.TokenForm(code))
	require.NoError(t, err)
	defer func() { assert.NoError(t, resp.Body.Close()) }()
	require.Equal(t, http.StatusOK, resp.StatusCode, "the Hub accepted the original Desktop verifier")
	require.NotEmpty(t, resp.Cookies(), "the Hub issued a session after browser consent")
}

func checkRedirectedNativeDocuments(t *testing.T, cli, userDirectory string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "redirected Documents")
	require.NoError(t, os.Mkdir(path, 0o700))
	redirect := func(p string) string {
		t.Helper()
		return strings.TrimSpace(string(nativeOutput(t, "pwsh", "-NoLogo", "-NoProfile", "-NonInteractive", "-File", filepath.Join("testdata", "native_setup_documents.ps1"), p)))
	}
	original := redirect(path)
	require.True(t, filepath.IsAbs(original), original)
	defer redirect(original)

	checkNativeProfiles(t, cli, userDirectory, nativeStatus(t, cli))
	var profiles int
	for _, shell := range nativeStatus(t, cli).GetTerminal().GetShells() {
		if shell.GetShell() != pb.SetupShell_SETUP_SHELL_POWERSHELL {
			continue
		}
		profiles++
		relative, err := filepath.Rel(path, shell.GetProfilePath())
		require.NoError(t, err)
		require.True(t, filepath.IsLocal(relative), shell.GetProfilePath())
	}
	require.Positive(t, profiles)
}

func checkNativeSidecarRestart(t *testing.T, sidecar string, cli *pb.DevtoolsStatus) {
	t.Helper()
	setUniqueSoloLocalListen(t)
	var workerID string
	for restart := range 2 {
		inv := inspectPackagedSidecar(t, sidecar)
		require.NotEmpty(t, inv.GetWorkerId(), "Solo must expose its local Worker ID")
		if restart != 0 {
			require.Equal(t, workerID, inv.GetWorkerId())
		}
		workerID = inv.GetWorkerId()
		require.Equal(t, cli.GetDestinationId(), inv.GetDestinationId())
		assertNativePath(t, cli.GetTerminal().GetCliBinDir(), inv.GetTerminal().GetCliBinDir())
		t.Logf("Sidecar process %d selected Worker %s, destination %s", restart+1, inv.GetWorkerId(), inv.GetDestinationId())
	}
}

// The fixture build proves its roots before this local replay can write a file.
func TestDevtoolsSetupWithFixtureBinary(t *testing.T) {
	cli := os.Getenv("LEAPMUX_NATIVE_SETUP_FIXTURE_BINARY")
	if cli == "" {
		t.Skip("an explicit setup_e2e binary is required for a local replay")
	}
	if runtime.GOOS != "darwin" {
		t.Skip("the local replay uses the macOS zsh fixture")
	}
	root, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	home := filepath.Join(root, "fixture home")
	require.NoError(t, os.MkdirAll(home, 0o700))
	for k, v := range map[string]string{"HOME": home, "USERPROFILE": home, "LEAPMUX_SETUP_TEST_ROOT": root, "LEAPMUX_SETUP_TEST_HOME": home, "LEAPMUX_SETUP_TEST_ACCOUNT": "native-fixture", "LEAPMUX_CONTROL_CLI": "", "ZDOTDIR": home, "XDG_CONFIG_HOME": filepath.Join(home, "config"), "XDG_DATA_HOME": filepath.Join(home, "data"), "XDG_STATE_HOME": filepath.Join(home, "state"), "BASH_COMPLETION_USER_DIR": "", "CLAUDE_CONFIG_DIR": "", "LOCALAPPDATA": "", "APPDATA": ""} {
		t.Setenv(k, v)
	}
	// The fixture resolves installed symlinks before removing them. Their
	// target must stay inside this account's private run directory too.
	source := filepath.Join(root, "fixture-cli")
	require.NoError(t, exec.CommandContext(t.Context(), "/bin/cp", cli, source).Run())
	cli = source
	raw := nativeOutput(t, cli, "__setup-fixture-roots")
	var roots []string
	require.NoError(t, json.Unmarshal(raw, &roots))
	require.Contains(t, roots, home)
	for _, r := range roots {
		rel, err := filepath.Rel(root, r)
		require.NoError(t, err)
		require.True(t, filepath.IsLocal(rel), r)
	}
	userDirectory := checkNativeCommands(t, cli, home)
	checkNativeProfiles(t, cli, userDirectory, nativeStatus(t, cli))
	if sidecar := os.Getenv("LEAPMUX_NATIVE_SETUP_FIXTURE_SIDECAR"); sidecar != "" {
		checkNativeSidecarRestart(t, sidecar, nativeStatus(t, cli))
	}
}

func nativeSetupPackage(t *testing.T, root string) (string, string) {
	t.Helper()
	switch runtime.GOOS {
	case "darwin":
		dir := filepath.Join(root, "LeapMux Desktop.app", "Contents", "MacOS")
		paths, err := filepath.Glob(filepath.Join(dir, "leapmux-desktop-service-*"))
		require.NoError(t, err)
		require.Len(t, paths, 1)
		return filepath.Join(dir, "leapmux"), paths[0]
	case "windows":
		archives, err := filepath.Glob(filepath.Join(root, "LeapMuxDesktop*.msi"))
		require.NoError(t, err)
		require.Len(t, archives, 1)
		stageRoot := filepath.Join(root, ".tmp")
		require.NoError(t, os.MkdirAll(stageRoot, 0o700))
		stage, err := os.MkdirTemp(stageRoot, "native MSI ")
		require.NoError(t, err)
		t.Cleanup(func() { assert.NoError(t, removeNativeStage(stage)) })
		ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
		defer cancel()
		nativeProcessOutput(t, exec.CommandContext(ctx, "powershell.exe", "-NoLogo", "-NoProfile", "-NonInteractive", "-File", filepath.Join("testdata", "native_setup_msi.ps1"), archives[0], stage))
		var sidecars []string
		err = filepath.WalkDir(stage, func(p string, d os.DirEntry, walkErr error) error {
			if walkErr == nil && !d.IsDir() && strings.HasPrefix(strings.ToLower(d.Name()), "leapmux-desktop-service-") && filepath.Ext(p) == ".exe" {
				sidecars = append(sidecars, p)
			}
			return walkErr
		})
		require.NoError(t, err)
		require.Len(t, sidecars, 1)
		directory := filepath.Dir(sidecars[0])
		cli := filepath.Join(directory, "cli", "leapmux.exe")
		require.FileExists(t, cli, "the extracted MSI must supply the CLI")
		require.FileExists(t, filepath.Join(directory, "LeapMuxDesktop.exe"), "the extracted MSI must supply the Desktop application")
		return cli, sidecars[0]
	default:
		t.Fatalf("native desktop acceptance requires macOS or Windows, got %s", runtime.GOOS)
		return "", ""
	}
}

func nativeOutput(t *testing.T, file string, args ...string) []byte {
	t.Helper()
	return nativeProcessOutput(t, exec.CommandContext(t.Context(), file, args...))
}

func launchNativeMacWindow(t *testing.T, ctx context.Context, driver, appPath string) procutil.ProcessIdentity {
	t.Helper()
	bundle, err := filepath.EvalSymlinks(appPath)
	require.NoError(t, err)
	ctx, cancel := context.WithTimeout(ctx, 50*time.Second)
	defer cancel()
	launch := exec.CommandContext(ctx, "swift", driver, "launch", bundle)
	var stderr bytes.Buffer
	launch.Stderr = &stderr
	record, err := launch.StdoutPipe()
	require.NoError(t, err)
	stopRead := context.AfterFunc(ctx, func() { _ = record.Close() })
	defer stopRead()
	launcher := procutil.PrepareProcess(launch)
	launchStart := time.Now().UnixMilli()
	require.NoError(t, launcher.Start())
	defer func() { assert.NoError(t, launcher.Close()) }()
	var launched struct {
		procutil.ProcessIdentity
		Bundle string
	}
	require.NoError(t, json.NewDecoder(io.LimitReader(record, 8<<10)).Decode(&launched))
	require.Equal(t, bundle, launched.Bundle)
	require.GreaterOrEqual(t, launched.StartTime, launchStart, "LaunchServices must open a new instance")
	owner, err := procutil.OwnStartedProcess(launched.ProcessIdentity)
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, owner.Close()) })
	require.NoError(t, launcher.Wait(), "LaunchServices driver: %s", stderr.String())
	return launched.ProcessIdentity
}

func nativeWindowOutput(t *testing.T, cmd *exec.Cmd) []byte {
	t.Helper()
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	owner := procutil.PrepareProcess(cmd)
	require.NoError(t, owner.Start())
	defer func() { assert.NoError(t, owner.Close()) }()
	require.NoError(t, owner.Wait(), "packaged window driver: %s", stderr.String())
	return stdout.Bytes()
}

func nativeProcessOutput(t *testing.T, cmd *exec.Cmd) []byte {
	t.Helper()
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	require.NoError(t, err, "%v: %s", cmd.Args, stderr.String())
	return out
}

type nativeSetupRow struct {
	Status json.RawMessage `json:"status"`
	Result json.RawMessage `json:"result"`
	Error  string          `json:"error"`
}

func nativeReport(t *testing.T, cli string, allowConflict bool, args ...string) nativeSetupRow {
	t.Helper()
	args = append(args, "--json")
	cmd := exec.CommandContext(t.Context(), cli, args...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	var result struct {
		Data struct {
			Destinations []nativeSetupRow `json:"destinations"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(out, &result), "%v: %v, %s", args, err, stderr.Bytes())
	require.Len(t, result.Data.Destinations, 1)
	row := result.Data.Destinations[0]
	require.Empty(t, row.Error, "%v", args)
	if !allowConflict && err != nil {
		t.Fatalf("%v returned %v: %s", args, err, stderr.Bytes())
	}
	return row
}

func nativeStatus(t *testing.T, cli string) *pb.DevtoolsStatus {
	t.Helper()
	resp := new(pb.GetDevtoolsResponse)
	require.NoError(t, protojson.Unmarshal(nativeReport(t, cli, false, "setup", "status").Status, resp))
	require.NotNil(t, resp.GetStatus())
	return resp.GetStatus()
}

func nativeSetResult(t *testing.T, row nativeSetupRow) *pb.SetDevtoolsResponse {
	t.Helper()
	res := new(pb.SetDevtoolsResponse)
	require.NoError(t, protojson.Unmarshal(row.Result, res))
	return res
}

type nativeCommandPath struct {
	name string
	path string
}

func nativeCommandPaths(t *testing.T, inv *pb.DevtoolsStatus) []nativeCommandPath {
	t.Helper()
	binDir := inv.GetTerminal().GetCliBinDir()
	require.NotEmpty(t, binDir)
	ext := ""
	if runtime.GOOS == "windows" {
		ext = ".exe"
	}
	return []nativeCommandPath{
		{name: "leapmux", path: filepath.Join(binDir, "leapmux"+ext)},
		{name: "lmx", path: filepath.Join(binDir, "lmx"+ext)},
	}
}

// Preserve any runner-provided profile or executable across the test.
func stageNativeEntry(t *testing.T, path string) {
	t.Helper()
	preserveNativeEntry(t, path, func() error { return os.Remove(path) })
}

func preserveNativeEntry(t *testing.T, path string, remove func() error) {
	t.Helper()
	require.True(t, filepath.IsAbs(path), path)
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
	var previous string
	if _, err := os.Lstat(path); err == nil {
		previous = path + ".native-test-" + uuid.NewString()
		require.NoError(t, os.Rename(path, previous))
	} else {
		require.ErrorIs(t, err, os.ErrNotExist)
	}
	t.Cleanup(func() {
		if err := remove(); err != nil && !os.IsNotExist(err) {
			t.Errorf("remove fixture %s: %v (preserved entry: %s)", path, err, previous)
			return
		}
		if previous != "" {
			assert.NoError(t, os.Rename(previous, path))
		}
	})
}

func sameNativePath(expected, actual string) bool {
	if runtime.GOOS == "windows" {
		return strings.EqualFold(filepath.Clean(expected), filepath.Clean(actual))
	}
	return filepath.Clean(expected) == filepath.Clean(actual)
}

func assertNativePath(t *testing.T, expected, actual string) {
	t.Helper()
	require.True(t, sameNativePath(expected, actual), "%q differs from %q", expected, actual)
}

func nativeDigest(t *testing.T, path string) []byte {
	t.Helper()
	f, err := os.Open(path)
	require.NoError(t, err)
	defer func() { assert.NoError(t, f.Close()) }()
	h := sha256.New()
	_, err = io.Copy(h, f)
	require.NoError(t, err)
	return h.Sum(nil)
}

func exerciseNativeArgv(t *testing.T, exe string) {
	t.Helper()
	require.NotEmpty(t, nativeOutput(t, exe, "--version"))
	for _, argument := range []string{"", "a b", "한글 Ω", `a"b\`, `%PATH% & echo`} {
		cmd := exec.CommandContext(t.Context(), exe, "completion", "--", argument)
		out, err := cmd.CombinedOutput()
		require.Error(t, err)
		require.Contains(t, string(out), "unknown shell "+strconv.Quote(argument), "%s must preserve the entire argument", exe)
	}
}

func checkNativeCommands(t *testing.T, cli, home string) string {
	t.Helper()
	t.Logf("Native CLI version: %s", strings.TrimSpace(string(nativeOutput(t, cli, "--version"))))
	initial := nativeStatus(t, cli)
	require.Empty(t, initial.GetWorkerId())
	commands := nativeCommandPaths(t, initial)
	userDir := filepath.Dir(commands[0].path)
	expectDir := filepath.Join(home, ".local", "bin")
	if runtime.GOOS == "windows" {
		expectDir = filepath.Join(strings.TrimSpace(string(nativeOutput(t, "pwsh", "-NoProfile", "-Command", "[Environment]::GetFolderPath('LocalApplicationData')"))), "leapmux", "data", "bin")
	}
	assertNativePath(t, expectDir, userDir)
	if runtime.GOOS != "windows" {
		t.Setenv("PATH", userDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	}
	for _, r := range commands {
		assertNativePath(t, userDir, filepath.Dir(r.path))
		stageNativeEntry(t, r.path)
	}
	collision := commands[1].path
	require.NoError(t, os.Mkdir(collision, 0o700))
	nativeReport(t, cli, true, "setup", "terminal", "--yes")
	info, err := os.Lstat(collision)
	require.NoError(t, err)
	require.True(t, info.IsDir())
	require.FileExists(t, commands[0].path, "an occupied alias must leave the independent command eligible")
	require.NoError(t, os.Remove(collision))
	checkForeignNativeEntry(t, cli, collision)
	nativeReport(t, cli, false, "setup", "terminal", "--yes")
	digest := nativeDigest(t, cli)
	for _, r := range nativeCommandPaths(t, nativeStatus(t, cli)) {
		require.Equal(t, digest, nativeDigest(t, r.path))
		exerciseNativeArgv(t, r.path)
		t.Logf("Installed native command %s at %s, SHA256 %x, literal argv passed", r.name, r.path, digest)
	}
	return userDir
}

func checkForeignNativeEntry(t *testing.T, cli, collision string) {
	t.Helper()
	other, err := os.MkdirTemp(filepath.Dir(collision), ".native-collision-")
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, os.RemoveAll(other)) })
	marker := filepath.Join(other, "retained")
	require.NoError(t, os.WriteFile(marker, []byte("keep this directory entry"), 0o600))
	if runtime.GOOS == "windows" {
		t.Setenv("LEAPMUX_ACCEPTANCE_LINK", collision)
		t.Setenv("LEAPMUX_ACCEPTANCE_TARGET", other)
		nativeOutput(t, "pwsh", "-NoProfile", "-NonInteractive", "-Command", `$ErrorActionPreference='Stop'; New-Item -ItemType Junction -Path $env:LEAPMUX_ACCEPTANCE_LINK -Target $env:LEAPMUX_ACCEPTANCE_TARGET | Out-Null`)
	} else {
		require.NoError(t, os.Symlink(other, collision))
	}
	nativeReport(t, cli, true, "setup", "terminal", "--yes")
	content, err := os.ReadFile(filepath.Join(collision, "retained"))
	require.NoError(t, err)
	require.Equal(t, "keep this directory entry", string(content))
	require.NoError(t, os.Remove(collision))
	linked := filepath.Join(other, "two names")
	require.NoError(t, os.WriteFile(linked, []byte("keep both links"), 0o600))
	require.NoError(t, os.Link(linked, collision))
	nativeReport(t, cli, true, "setup", "terminal", "--yes")
	first, err := os.Stat(linked)
	require.NoError(t, err)
	second, err := os.Stat(collision)
	require.NoError(t, err)
	require.True(t, os.SameFile(first, second))
	require.NoError(t, os.Remove(collision))
	t.Logf("Preserved occupied directory, redirected directory and hard-linked file at %s", collision)
}

type nativeTestProfile struct {
	shell      *pb.SetupShellStatus
	executable string
	path       string
}

func checkNativeProfiles(t *testing.T, cli, userDirectory string, initial *pb.DevtoolsStatus) {
	t.Helper()
	family := "zsh"
	shellKind := pb.SetupShell_SETUP_SHELL_ZSH
	if runtime.GOOS == "windows" {
		family = "powershell"
		shellKind = pb.SetupShell_SETUP_SHELL_POWERSHELL
	}
	// Reset any shell records from earlier subtests so newly staged profiles are
	// not treated as user opt-outs.
	nativeReport(t, cli, false, "setup", "terminal", "--off", "--yes")
	profiles, originals := stageNativeProfiles(t, initial, shellKind)
	nativeReport(t, cli, false, "setup", "terminal", "--dry-run")
	checkProfileOriginals(t, originals)
	row := nativeReport(t, cli, false, "setup", "terminal", "--yes")
	res := nativeSetResult(t, row)
	checkProfileBackups(t, family, originals, res)
	for _, profile := range profiles {
		t.Run(profile.shell.GetLabel(), func(t *testing.T) {
			for _, name := range []string{"lmx", "leapmux"} {
				t.Run(name, func(t *testing.T) {
					checkFreshNativeCompletion(t, family, profile, name, userDirectory)
				})
			}
		})
	}
}

func stageNativeProfiles(t *testing.T, initial *pb.DevtoolsStatus, shellKind pb.SetupShell) ([]nativeTestProfile, map[string][]byte) {
	t.Helper()
	var profiles []nativeTestProfile
	originals := make(map[string][]byte)
	for _, sh := range initial.GetTerminal().GetShells() {
		if sh.GetShell() != shellKind {
			continue
		}
		profile := sh.GetProfilePath()
		require.True(t, filepath.IsAbs(profile), "profile path must be absolute: %q", profile)
		var original []byte
		var executable string
		if shellKind == pb.SetupShell_SETUP_SHELL_ZSH {
			var err error
			executable, err = exec.LookPath("zsh")
			require.NoError(t, err)
			original = []byte("# native startup fixture\nautoload -Uz compinit\ncompinit\n")
		} else {
			if strings.Contains(sh.GetLabel(), "5.1") {
				executable = "powershell.exe"
			} else {
				executable = "pwsh"
			}
			original = []byte("\xef\xbb\xbf# native startup fixture\r\n")
		}
		if _, exists := originals[profile]; !exists {
			originals[profile] = original
		}
		profiles = append(profiles, nativeTestProfile{shell: sh, executable: executable, path: profile})
	}
	require.NotEmpty(t, profiles)
	for path, content := range originals {
		stageNativeEntry(t, path)
		require.NoError(t, os.WriteFile(path, content, 0o600))
	}
	return profiles, originals
}

func checkProfileOriginals(t *testing.T, originals map[string][]byte) {
	t.Helper()
	for path, original := range originals {
		b, err := os.ReadFile(path)
		require.NoError(t, err)
		require.Equal(t, original, b, path)
	}
}

func checkStaticNativeNuProfile(t *testing.T, cli string, inv *pb.DevtoolsStatus) {
	t.Helper()
	i := slices.IndexFunc(inv.GetTerminal().GetShells(), func(shell *pb.SetupShellStatus) bool {
		return shell.GetShell() == pb.SetupShell_SETUP_SHELL_NUSHELL
	})
	if i < 0 {
		t.Skip("the runner has no Nushell installation")
	}
	nu := inv.GetTerminal().GetShells()[i]
	profile := nu.GetProfilePath()
	require.True(t, filepath.IsAbs(profile), profile)
	// Reset any shell records from earlier subtests so the freshly staged config.nu
	// is not treated as a user opt-out.
	nativeReport(t, cli, false, "setup", "terminal", "--off", "--yes")
	stageNativeEntry(t, profile)
	original := []byte("# Preserve this Nushell profile\n")
	require.NoError(t, os.WriteFile(profile, original, 0o600))
	nativeReport(t, cli, false, "setup", "terminal", "--yes")
	after, err := os.ReadFile(profile)
	require.NoError(t, err)
	require.Contains(t, string(after), "# Preserve this Nushell profile")
	require.Contains(t, string(after), "init.nu")
}

func checkProfileBackups(t *testing.T, family string, originals map[string][]byte, res *pb.SetDevtoolsResponse) {
	t.Helper()
	for path, original := range originals {
		index := slices.IndexFunc(res.GetChanges(), func(ch *pb.SetupPlannedChange) bool {
			return ch.GetBackupPath() != "" && slices.ContainsFunc(ch.GetPaths(), func(p string) bool { return sameNativePath(p, path) })
		})
		require.NotEqual(t, -1, index, "expected backup change for %s", path)
		ch := res.GetChanges()[index]
		require.NoFileExists(t, ch.GetBackupPath()+".metadata")
		back, err := os.ReadFile(ch.GetBackupPath())
		require.NoError(t, err)
		require.Equal(t, original, back)
		after, err := os.ReadFile(path)
		require.NoError(t, err)
		require.NotEqual(t, original, after)
		require.Contains(t, string(after), "# native startup fixture")
		require.Contains(t, string(after), "Added by LeapMux")
		if family == "powershell" {
			require.True(t, bytes.HasPrefix(after, []byte("\xef\xbb\xbf")))
			require.NotContains(t, string(bytes.ReplaceAll(after, []byte("\r\n"), nil)), "\n")
		}
		t.Logf("Updated %s, retained byte-identical backup %s", path, ch.GetBackupPath())
	}
}

func checkFreshNativeCompletion(t *testing.T, family string, profile nativeTestProfile, name, userDirectory string) {
	t.Helper()
	executable := profile.executable
	var output []byte
	if family == "powershell" {
		expected := filepath.Join(userDirectory, name+".exe")
		t.Setenv("LEAPMUX_ACCEPTANCE_SPELLING", name)
		t.Setenv("LEAPMUX_ACCEPTANCE_COMMAND", expected)
		t.Logf("Fresh %s session (%s) expects %s at %s", profile.shell.GetLabel(), executable, name, expected)
		output = nativeOutput(t, executable, "-NoLogo", "-NonInteractive", "-Command", `
$n = $env:LEAPMUX_ACCEPTANCE_SPELLING
$expected = $env:LEAPMUX_ACCEPTANCE_COMMAND
$command = Get-Command -Name $n -ErrorAction Stop
if ($command.CommandType -ne 'Application' -or $command.Path -ne $expected) {
    throw "Expected $n as an application at $expected. Got $($command.CommandType) at $($command.Path)."
}
$line = "$n completi"
$items = [Management.Automation.CommandCompletion]::CompleteInput($line, $line.Length, $null).CompletionMatches.CompletionText
if ($items -cnotcontains 'completion' -and $items -cnotcontains 'completion ') {
    throw "No completion candidate for $n at $($command.Path)."
}
Write-Output "candidate=completion"
`)
	} else {
		output = nativeOutput(t, executable, "-ic", `n=$1; [[ -n ${_comps[$n]} ]] || exit 1; words=("$n" completi); CURRENT=2; _describe() { local c; for c in "${completions[@]}"; do [[ "${c%%:*}" == completion ]] && { print -r -- candidate=completion; return 0; }; done; return 1; }; "${_comps[$n]}"`, "native-fixture", name)
	}
	require.Contains(t, string(output), "candidate=completion")
	t.Logf("Fresh %s session, first spelling %s, candidate completion", executable, name)
}

// Launch the executable from the shipped package and use its release stdio
// protocol. The native adapter must reach the actual Solo Hub and Worker.
func inspectPackagedSidecar(t *testing.T, executable string) *pb.DevtoolsStatus {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, executable)
	in, err := cmd.StdinPipe()
	require.NoError(t, err)
	out, err := cmd.StdoutPipe()
	require.NoError(t, err)
	errlog, err := os.Create(filepath.Join(t.TempDir(), "sidecar.log"))
	require.NoError(t, err)
	defer func() { assert.NoError(t, errlog.Close()) }()
	cmd.Stderr = errlog
	require.NoError(t, cmd.Start())
	waited := false
	defer func() {
		if !waited {
			_ = in.Close()
			cancel()
			_ = cmd.Wait()
		}
	}()
	reader := bufio.NewReader(out)
	var seq uint64
	call := func(req *desktop.Request) *desktop.Response {
		t.Helper()
		seq++
		req.Id = seq
		require.NoError(t, WriteFrame(in, &desktop.Frame{Message: &desktop.Frame_Request{Request: req}}))
		for {
			frame, err := ReadFrame(reader)
			require.NoError(t, err, "packaged sidecar %s", executable)
			if response := frame.GetResponse(); response != nil {
				require.Equal(t, seq, response.Id)
				return response
			}
		}
	}
	connected := call(&desktop.Request{Method: &desktop.Request_ConnectSolo{ConnectSolo: &desktop.ConnectSoloRequest{}}})
	require.Empty(t, connected.Error)
	session := call(&desktop.Request{RequestId: uuid.NewString(), Method: &desktop.Request_ProxyHttp{ProxyHttp: &desktop.ProxyHttpRequest{Method: http.MethodPost, Path: leapmuxv1connect.AuthServiceGetCurrentUserProcedure, Headers: map[string]string{"Content-Type": "application/proto", "Connect-Protocol-Version": "1"}}}})
	require.Empty(t, session.Error)
	require.EqualValues(t, http.StatusOK, session.GetProxyHttp().GetStatus())
	binding := session.GetProxyHttp().GetSessionBinding()
	require.NotEmpty(t, binding)

	r := call(&desktop.Request{RequestId: uuid.NewString(), ExpectedSessionBinding: binding, Method: &desktop.Request_GetDevtools{GetDevtools: &pb.GetDevtoolsRequest{}}})
	require.Empty(t, r.Error)
	inv := r.GetGetDevtools().GetStatus()
	require.NotNil(t, inv)

	unbound := call(&desktop.Request{RequestId: uuid.NewString(), Method: &desktop.Request_GetDevtools{GetDevtools: &pb.GetDevtoolsRequest{}}})
	require.Equal(t, errDesktopSessionChanged.Error(), unbound.Error)
	require.Nil(t, unbound.GetGetDevtools())
	stop := call(&desktop.Request{Method: &desktop.Request_Shutdown{Shutdown: &desktop.ShutdownRequest{}}})
	require.Empty(t, stop.Error)
	require.NoError(t, in.Close())
	err = cmd.Wait()
	waited = true
	require.NoError(t, err)
	return inv
}
