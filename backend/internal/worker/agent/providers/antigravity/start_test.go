package antigravity

import (
	"bufio"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/leapmux/leapmux/internal/util/shellquote"
	"github.com/leapmux/leapmux/internal/util/shellwrap"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/leapmux/leapmux/internal/worker/agent/internal/agentdir"
	"github.com/leapmux/leapmux/internal/worker/agent/internal/agentdir/agentdirtest"
	"github.com/leapmux/leapmux/internal/worker/controlenv"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAntigravityResumePreservesTheMissingProviderCause(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses an isolated POSIX PATH")
	}
	t.Setenv("PATH", t.TempDir())
	home := t.TempDir()
	opts := agent.Options{
		AgentID: "missing-antigravity", WorkingDir: home, HomeDir: home, Shell: "/bin/sh",
		Session: agent.ResumeSession("saved-session"), StartupTimeout: 30 * time.Second, APITimeout: 30 * time.Second,
		AgentDirs: agentdirtest.NewDirs(t, []agentdir.Spec{{Prefix: "antigravity"}}),
	}
	started, err := Start(t.Context(), opts, agent.NewProviderServices(&agenttest.Sink{}))
	require.Nil(t, started)
	require.ErrorIs(t, err, shellwrap.ErrNoCandidate)
	assert.ErrorContains(t, err, "(agy)")
}

const resumeAuthenticationPeer = "LEAPMUX_TEST_AGY_RESUME_AUTH"

func TestAntigravityResumeAuthenticationPeer(t *testing.T) {
	scenario := os.Getenv(resumeAuthenticationPeer)
	if scenario == "" {
		return
	}
	var logPath string
	for _, argument := range os.Args {
		if path, found := strings.CutPrefix(argument, "--log-file="); found {
			logPath = path
		}
	}
	require.NotEmpty(t, logPath)
	require.NoError(t, os.WriteFile(logPath, []byte("the runtime recorded both sign-in attempts\n"), 0o600))
	input := bufio.NewScanner(os.Stdin)
	for index, method := range []string{"initialize", "session/list", "authenticate", "authenticate"} {
		require.True(t, input.Scan(), "expected request %s", method)
		var request struct {
			ID     json.RawMessage
			Method string
		}
		require.NoError(t, json.Unmarshal(input.Bytes(), &request))
		require.Equal(t, method, request.Method)
		if index == 1 && scenario == "list-error" {
			_, err := fmt.Fprintf(os.Stdout, "{\"jsonrpc\":\"2.0\",\"id\":%s,\"error\":{\"code\":-32603,\"message\":\"Native catalog unavailable\"}}\n", request.ID)
			require.NoError(t, err)
			// Keep the peer alive until the parent closes stdin or stops it,
			// so process exit cannot race the JSON-RPC error reply and the
			// test runner does not write "PASS" to stdout.
			for input.Scan() {
			}
			os.Exit(0)
		}
		if index == 3 {
			fmt.Fprintln(os.Stderr, "the native authentication process exited")
			os.Exit(37)
		}
		response := fmt.Sprintf("{\"jsonrpc\":\"2.0\",\"id\":%s,\"result\":{}}", request.ID)
		if index != 0 {
			response = fmt.Sprintf("{\"jsonrpc\":\"2.0\",\"id\":%s,\"error\":{\"code\":-32000,\"message\":\"requires sign-in\"}}", request.ID)
		}
		_, err := fmt.Fprintln(os.Stdout, response)
		require.NoError(t, err)
	}
}

func TestAntigravityResumeKeepsSignInDiagnosticsAfterNativeExit(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses an isolated POSIX executable")
	}
	dir := t.TempDir()
	executable, err := os.Executable()
	require.NoError(t, err)
	testutil.WriteExecutable(t, filepath.Join(dir, "agy"), "#!/bin/sh\n"+resumeAuthenticationPeer+
		"=1 exec "+shellquote.POSIX.Quote(executable)+" -test.run=^TestAntigravityResumeAuthenticationPeer$ -- \"$@\"\n")
	t.Setenv("PATH", dir)
	opts := agent.Options{
		AgentID: "resume-authentication", WorkingDir: dir, HomeDir: dir, Shell: "/bin/sh",
		Session: agent.ResumeSession("saved-session"), StartupTimeout: 30 * time.Second, APITimeout: 30 * time.Second,
		AgentDirs: agentdirtest.NewDirs(t, []agentdir.Spec{{Prefix: "antigravity"}}),
	}
	started, err := Start(testutil.WallClockContext(t), opts, agent.NewProviderServices(&agenttest.Sink{}))
	require.Nil(t, started)
	require.ErrorIs(t, err, errAntigravitySignIn)
	var exit *exec.ExitError
	require.ErrorAs(t, err, &exit)
	assert.Equal(t, 37, exit.ExitCode())
	assert.ErrorContains(t, err, "session: antigravity CLI is not signed in")
	assert.ErrorContains(t, err, "the runtime recorded both sign-in attempts")
	assert.ErrorContains(t, err, "the native authentication process exited")
}

func TestAntigravityBootstrapFailureDoesNotSuggestClearingSavedSession(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses an isolated POSIX executable")
	}
	dir := t.TempDir()
	executable, err := os.Executable()
	require.NoError(t, err)
	testutil.WriteExecutable(t, filepath.Join(dir, "agy"), "#!/bin/sh\n"+resumeAuthenticationPeer+
		"=list-error exec "+shellquote.POSIX.Quote(executable)+" -test.run=^TestAntigravityResumeAuthenticationPeer$ -- \"$@\"\n")
	t.Setenv("PATH", dir)
	opts := agent.Options{
		AgentID: "resume-with-list-error", WorkingDir: dir, HomeDir: dir, Shell: "/bin/sh",
		Session: agent.ResumeSession("saved-session"), StartupTimeout: 30 * time.Second, APITimeout: 30 * time.Second,
		AgentDirs: agentdirtest.NewDirs(t, []agentdir.Spec{{Prefix: "antigravity"}}),
	}
	started, err := Start(testutil.WallClockContext(t), opts, agent.NewProviderServices(&agenttest.Sink{}))
	require.Nil(t, started)
	require.ErrorContains(t, err, "Native catalog unavailable")
	assert.NotContains(t, err.Error(), "send /clear")
}

const launchEnvCapturePeer = "LEAPMUX_TEST_AGY_ENV_CAPTURE"

type capturedLaunchEnv struct {
	OwnServerSecret bool
	Values          map[string]string `json:"values"`
	Present         map[string]bool   `json:"present"`
}

func TestAntigravityLaunchEnvPeer(t *testing.T) {
	capturePath := os.Getenv(launchEnvCapturePeer)
	if capturePath == "" {
		return
	}
	keys := []string{
		"LEAPMUX_WORKER",
		"GIT_OPTIONAL_LOCKS",
		"LEAPMUX_CONTROL_SOCK",
		controlenv.CLIVariable,
		"LEAPMUX_CONTROL_STALE",
		"CLAUDE_CODE_SESSION_ID",
		"CLINE_SANDBOX",
		"CLINE_DATA_DIR",
		"PATH",
	}
	secret := os.Getenv("ANTIGRAVITY_SERVER_CSRF_TOKEN")
	record := capturedLaunchEnv{
		OwnServerSecret: secret != "" && secret != "inherited" && !strings.Contains(strings.Join(os.Args, " "), secret),
		Values:          make(map[string]string, len(keys)),
		Present:         make(map[string]bool, len(keys)),
	}
	for _, key := range keys {
		value, ok := os.LookupEnv(key)
		record.Present[key] = ok
		if ok {
			record.Values[key] = value
		}
	}
	data, err := json.Marshal(record)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(capturePath, data, 0o600))
	os.Exit(1)
}

func runAntigravityLaunchEnvCapture(t *testing.T, pathValue string, extraEnv []string) capturedLaunchEnv {
	t.Helper()
	dir := t.TempDir()
	capturePath := filepath.Join(t.TempDir(), "captured-env.json")

	executable, err := os.Executable()
	require.NoError(t, err)
	testutil.WriteExecutable(t, filepath.Join(dir, "agy"), "#!/bin/sh\n"+
		launchEnvCapturePeer+"="+shellquote.POSIX.Quote(capturePath)+
		" exec "+shellquote.POSIX.Quote(executable)+" -test.run=^TestAntigravityLaunchEnvPeer$ -- \"$@\"\n")

	if pathValue == "" {
		pathValue = dir
	} else {
		pathValue = pathValue + string(os.PathListSeparator) + dir
	}
	t.Setenv("PATH", pathValue)
	t.Setenv("ANTIGRAVITY_SERVER_CSRF_TOKEN", "inherited")
	t.Setenv("LEAPMUX_WORKER", "0")
	t.Setenv("LEAPMUX_CONTROL_STALE", "stale-from-parent")
	t.Setenv("CLAUDE_CODE_SESSION_ID", "parent-session")
	t.Setenv("CLINE_SANDBOX", "1")
	t.Setenv("CLINE_DATA_DIR", "/stale/cline-sandbox")

	opts := agent.Options{
		AgentID: "antigravity-env", WorkingDir: dir, HomeDir: dir, Shell: "/bin/sh",
		StartupTimeout: 30 * time.Second, APITimeout: 30 * time.Second,
		AgentDirs: agentdirtest.NewDirs(t, []agentdir.Spec{{Prefix: "antigravity"}}),
		ExtraEnv:  extraEnv,
	}

	started, err := Start(testutil.WallClockContext(t), opts, agent.NewProviderServices(&agenttest.Sink{}))
	require.Nil(t, started)
	require.Error(t, err)

	raw, err := os.ReadFile(capturePath)
	require.NoError(t, err, "fake agy must run and record its environment")
	var captured capturedLaunchEnv
	require.NoError(t, json.Unmarshal(raw, &captured))
	assert.True(t, captured.OwnServerSecret, "agy needs a private server token outside the command line")
	return captured
}

func TestAntigravityStartFinalizesAgentEnvironment(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses an isolated POSIX executable")
	}

	t.Run("applies ExtraEnv, pins markers, and scrubs inherited context", func(t *testing.T) {
		cliDir := filepath.Join(t.TempDir(), "worker-cli")
		require.NoError(t, os.MkdirAll(cliDir, 0o755))
		controlCLI := filepath.Join(cliDir, "leapmux")

		captured := runAntigravityLaunchEnvCapture(t, "", []string{
			"LEAPMUX_CONTROL_SOCK=unix:/fresh/antigravity.sock",
			controlenv.CLIVariable + "=" + controlCLI,
		})

		assert.Equal(t, "1", captured.Values["LEAPMUX_WORKER"], "LEAPMUX_WORKER=1 must be pinned")
		assert.Equal(t, "0", captured.Values["GIT_OPTIONAL_LOCKS"], "GIT_OPTIONAL_LOCKS=0 must be pinned")
		assert.Equal(t, "unix:/fresh/antigravity.sock", captured.Values["LEAPMUX_CONTROL_SOCK"], "fresh ExtraEnv must reach agy")
		assert.Equal(t, controlCLI, captured.Values[controlenv.CLIVariable], "LEAPMUX_CONTROL_CLI must reach agy")
		assert.False(t, captured.Present["LEAPMUX_CONTROL_STALE"], "inherited LEAPMUX_CONTROL_* must be stripped")
		assert.False(t, captured.Present["CLAUDE_CODE_SESSION_ID"], "inherited harness identity must be scrubbed")
		assert.False(t, captured.Present["CLINE_SANDBOX"], "inherited sandbox marker must be scrubbed")
		assert.False(t, captured.Present["CLINE_DATA_DIR"], "inherited sandbox data directory must be scrubbed")
		pathEntries := filepath.SplitList(captured.Values["PATH"])
		require.NotEmpty(t, pathEntries)
		assert.Equal(t, cliDir, pathEntries[0], "the Worker's CLI directory must lead PATH")
	})

	t.Run("strips inherited control context and pins markers when ExtraEnv is empty", func(t *testing.T) {
		parentCLIDir := filepath.Join(t.TempDir(), "parent-cli")
		t.Setenv(controlenv.CLIVariable, filepath.Join(parentCLIDir, "leapmux"))

		captured := runAntigravityLaunchEnvCapture(t, parentCLIDir, nil)

		assert.Equal(t, "1", captured.Values["LEAPMUX_WORKER"], "LEAPMUX_WORKER=1 must be pinned")
		assert.Equal(t, "0", captured.Values["GIT_OPTIONAL_LOCKS"], "GIT_OPTIONAL_LOCKS=0 must be pinned")
		assert.False(t, captured.Present["LEAPMUX_CONTROL_SOCK"], "LEAPMUX_CONTROL_SOCK must stay unset without ExtraEnv")
		assert.False(t, captured.Present[controlenv.CLIVariable], "inherited LEAPMUX_CONTROL_CLI must be stripped")
		assert.False(t, captured.Present["LEAPMUX_CONTROL_STALE"], "inherited LEAPMUX_CONTROL_* must be stripped")
		assert.False(t, captured.Present["CLAUDE_CODE_SESSION_ID"], "inherited harness identity must be scrubbed")
		assert.False(t, captured.Present["CLINE_SANDBOX"], "inherited sandbox marker must be scrubbed")
		assert.False(t, captured.Present["CLINE_DATA_DIR"], "inherited sandbox data directory must be scrubbed")
		assert.NotContains(t, filepath.SplitList(captured.Values["PATH"]), parentCLIDir,
			"the parent Worker's CLI directory must be removed from PATH")
	})
}

// agy sets its default model override, the variant that the Antigravity settings
// select, while it opens the ACP session of the Auto probe. A catalog read before
// that session reports the language server's initial override instead, and a new
// agent would run a level that the settings do not select. The fake states the
// initial override, Carbon Low, until the probe's session/new.
func TestAntigravityStartupReadsTheCatalogAfterTheAutoProbe(t *testing.T) {
	a, _ := testAgent(t)
	a.homeDir = t.TempDir()
	a.model, a.effort = "gemini-4-neon", ""
	var overrideSet, readBeforeOverride atomic.Bool
	a.rpc = testAntigravityRPC(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case languageServerService + "GetServerConfiguration":
			_, _ = w.Write([]byte(`{"config":{"sandboxAvailable":true,"appDataDir":"antigravity-cli"}}`))
		case languageServerService + "GetCascadeModelConfigData":
			override := "CARBON_LOW"
			if overrideSet.Load() {
				override = "NEON_HIGH"
			} else {
				readBeforeOverride.Store(true)
			}
			_, _ = fmt.Fprintf(w, `{"clientModelConfigs":%s,"defaultOverrideModelConfig":{"modelOrAlias":{"model":%q}}}`, neonCarbonConfigs, override)
		case languageServerService + "DeleteCascadeTrajectory":
			_, _ = w.Write([]byte(`{}`))
		default:
			t.Errorf("unexpected native RPC %s", r.URL.Path)
			http.NotFound(w, r)
		}
	})
	a.SetStdinForTest(agenttest.NopStdin(agenttest.WriterFunc(func(data []byte) (int, error) {
		var request struct {
			ID     int64  `json:"id"`
			Method string `json:"method"`
		}
		if err := json.Unmarshal(data, &request); err != nil {
			return 0, err
		}
		response := agenttest.RPCReply{Result: json.RawMessage(`{}`)}
		switch request.Method {
		case "session/new":
			overrideSet.Store(true)
			response.Result = json.RawMessage(`{"sessionId":"capability-session","modes":{"availableModes":[{"id":"default"},{"id":"auto"}]}}`)
		case "session/set_mode", "session/close":
		default:
			return 0, fmt.Errorf("unexpected ACP request %s", request.Method)
		}
		if !a.Deliver(request.ID, agenttest.JSONRPCResponse(request.ID, response)) {
			return 0, fmt.Errorf("no request waits for the ACP reply to %s", request.Method)
		}
		return len(data), nil
	})))

	capability, err := a.probeAutoAndLoadCatalog(t.Context())
	require.NoError(t, err)
	require.NoError(t, capability.err)
	assert.Equal(t, filepath.Join(a.homeDir, ".gemini", "antigravity-cli", "settings.json"), capability.path)
	assert.False(t, readBeforeOverride.Load(), "the catalog was read before agy set its default override")
	assert.Equal(t, "gemini-4-neon", a.catalog.defaultModel)
	assert.Empty(t, a.effort, "nobody chose a level")
	requireEffortReport(t, a, "", "high")
}
