//go:build unix

package devin

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/optionmap"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/acp"
)

const (
	devinFakeCLIEnv     = "GO_WANT_HELPER_PROCESS_DEVIN"
	devinFakeRequestLog = "DEVIN_FAKE_REQUEST_LOG"
	devinFakeEnvLog     = "DEVIN_FAKE_ENV_LOG"
)

const devinInitializeFixture = `{"protocolVersion":1,"agentCapabilities":{"loadSession":true,"promptCapabilities":{"image":true,"audio":false,"embeddedContext":true},"sessionCapabilities":{"list":{},"delete":{},"additionalDirectories":{},"close":{"_meta":{"cognition.ai/force":true}}},"_meta":{"cognition.ai/midTurnPrompts":true,"cognition.ai/revert":true}},"agentInfo":{"name":"affogato","title":"Devin Agent","version":"3000.17.20"}}`

// devinSessionFixture is a reply of session/new or session/load. The placeholder is the session id.
const devinSessionFixture = `{"sessionId":"%s","modes":{"currentModeId":"accept-edits","availableModes":[{"id":"accept-edits","name":"Code"},{"id":"smart","name":"Smart"},{"id":"ask","name":"Ask"},{"id":"plan","name":"Plan"},{"id":"bypass","name":"Bypass Permissions"}]},"configOptions":[{"id":"model","name":"Model","category":"model","type":"select","currentValue":"mock-a","options":[{"value":"mock-a","name":"Mock A"},{"value":"mock-b","name":"Mock B"}]},{"id":"thought_level","name":"Thinking","category":"thought_level","type":"select","currentValue":"medium","options":[{"value":"low","name":"Low"},{"value":"medium","name":"Medium"}]},{"id":"speed","name":"Speed","category":"model_config","type":"select","currentValue":"standard","options":[{"value":"standard","name":"Standard"},{"value":"fast","name":"Fast"}]}]}`

// TestHelperProcessDevinCLI is the fake Devin: it records each request line and answers the handshake.
func TestHelperProcessDevinCLI(*testing.T) {
	if os.Getenv(devinFakeCLIEnv) != "1" {
		return
	}
	value, present := os.LookupEnv(devinScriptedToolsEnv)
	if err := os.WriteFile(os.Getenv(devinFakeEnvLog), fmt.Appendf(nil, "%t %s", present, value), 0o600); err != nil {
		os.Exit(2)
	}
	log, err := os.OpenFile(os.Getenv(devinFakeRequestLog), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		os.Exit(2)
	}
	scanner := bufio.NewScanner(os.Stdin)
	scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	writer := bufio.NewWriter(os.Stdout)
	for scanner.Scan() {
		_, _ = log.Write(append(append([]byte(nil), scanner.Bytes()...), '\n'))
		var req struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params struct {
				SessionID string `json:"sessionId"`
			} `json:"params"`
		}
		if json.Unmarshal(scanner.Bytes(), &req) != nil || len(req.ID) == 0 {
			continue
		}
		result := `{}`
		switch req.Method {
		case acp.MethodInitialize:
			result = devinInitializeFixture
		case acp.MethodSessionNew:
			result = fmt.Sprintf(devinSessionFixture, "suave-muskox")
		case acp.MethodSessionLoad:
			result = fmt.Sprintf(devinSessionFixture, req.Params.SessionID)
		case devinListStepsMethod:
			result = devinTwoSteps
		case devinForkFromStepMethod:
			result = `{"forkedSessionId":"forked-1"}`
		}
		_, _ = fmt.Fprintf(writer, `{"jsonrpc":"2.0","id":%s,"result":%s}`+"\n", req.ID, result)
		_ = writer.Flush()
	}
	_ = log.Close()
	os.Exit(0)
}

// fakeDevin is one agent that Start launched against the fake CLI.
type fakeDevin struct {
	agent *Agent
	sink  *agenttest.Sink
	args  string
	env   string
	log   string
}

// requests returns every request of one method that the fake recorded.
func (f *fakeDevin) requests(t *testing.T, method string) []agenttest.RecordedRequest {
	t.Helper()
	data, err := os.ReadFile(f.log)
	require.NoError(t, err)
	var out []agenttest.RecordedRequest
	for line := range strings.Lines(string(data)) {
		var request struct {
			Method string         `json:"method"`
			Params map[string]any `json:"params"`
		}
		if json.Unmarshal([]byte(line), &request) == nil && request.Method == method {
			out = append(out, agenttest.RecordedRequest{Method: request.Method, Params: request.Params, Raw: line})
		}
	}
	return out
}

func startFakeDevin(t *testing.T, opts agent.Options) *fakeDevin {
	t.Helper()
	dir := t.TempDir()
	f := &fakeDevin{sink: &agenttest.Sink{}, log: filepath.Join(dir, "requests.jsonl")}
	argsFile, envFile := filepath.Join(dir, "args.txt"), filepath.Join(dir, "env.txt")
	agenttest.InstallFakeCLI(t, agenttest.FakeCLI{
		Binary: "devin", HelperRun: "TestHelperProcessDevinCLI", WantEnv: devinFakeCLIEnv, ArgsFile: argsFile,
		Env: []string{devinFakeRequestLog + "=" + f.log, devinFakeEnvLog + "=" + envFile},
	})
	opts.AgentID = "devin-agent"
	opts.WorkingDir = t.TempDir()
	opts.HomeDir = t.TempDir()
	opts.Shell = testutil.TestShell()
	opts.AgentProvider = leapmuxv1.AgentProvider_AGENT_PROVIDER_DEVIN
	started, err := Start(context.Background(), opts, agent.NewProviderServices(f.sink))
	require.NoError(t, err)
	f.agent = started.(*Agent)
	t.Cleanup(func() {
		f.agent.Stop()
		_ = f.agent.Wait()
	})
	for path, target := range map[string]*string{argsFile: &f.args, envFile: &f.env} {
		data, err := os.ReadFile(path)
		require.NoError(t, err)
		*target = strings.TrimSpace(string(data))
	}
	return f
}

func TestStartDevinUsesTheLaunchedCacheDirectory(t *testing.T) {
	cache := t.TempDir()
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	agenttest.WriteFixtureFile(t, filepath.Join(cache, "devin", "cli", "user_status.a.bin"), string(devinUserStatus(t, 1797454541, fullPlan())))
	data := t.TempDir()
	f := startFakeDevin(t, agent.Options{ExtraEnv: []string{"XDG_CACHE_HOME=" + cache, "XDG_DATA_HOME=" + data}})
	assert.Equal(t, filepath.Join(data, "devin", "cli", "sessions.db"), devinStorePath(f.agent.storeQuery()))
	_, found := f.sink.LastSessionInfoValue(contracts.SessionInfoKeyRateLimits)
	require.True(t, found, "the launch, not the Worker, selects the quota cache")
}

func TestStartDevinRunsTheAgentInItsOwnProcess(t *testing.T) {
	unsetenv(t, devinScriptedToolsEnv)
	f := startFakeDevin(t, agent.Options{})
	assert.Equal(t, strings.Join(strings.Fields("acp --process-model in-process"), "\n"), strings.Join(strings.Fields(f.args), "\n"),
		"the daemon of the other process model would outlive the agent")
	assert.Equal(t, "false", f.env, "the hidden tool stays off")
	initialize := f.requests(t, acp.MethodInitialize)
	require.Len(t, initialize, 1)
	capabilities := initialize[0].Params["clientCapabilities"].(map[string]any)
	assert.Equal(t, false, capabilities["terminal"], "Devin runs its commands itself")
	assert.Equal(t, map[string]any{"readTextFile": false, "writeTextFile": false}, capabilities["fs"], "Devin reads and writes the files itself")
	assert.Contains(t, capabilities, "elicitation", "Devin asks its questions only of a client with forms")
	for key, value := range devinClientCapabilities() {
		assert.Equal(t, value, capabilities["_meta"].(map[string]any)[key], key)
	}
	assert.True(t, f.agent.SupportsNativeFork())
	assert.Equal(t, "suave-muskox", f.agent.CurrentSessionID())
}

func TestStartDevinReadsTheSettingsOfTheSession(t *testing.T) {
	f := startFakeDevin(t, agent.Options{})
	current := map[string]string{}
	for _, group := range f.agent.OptionGroups() {
		current[group.GetId()] = group.GetCurrentValue()
	}
	assert.Equal(t, "mock-a", current[agent.OptionIDModel])
	assert.Equal(t, contracts.DevinModeAcceptEdits, current[agent.OptionIDPermissionMode])
	assert.Equal(t, "standard", current[devinConfigSpeed])
	assert.Equal(t, "false", current[OptionScriptedTools])
}

func TestStartDevinWithScriptedTools(t *testing.T) {
	unsetenv(t, devinScriptedToolsEnv)
	f := startFakeDevin(t, agent.Options{Options: optionmap.Map{OptionScriptedTools: "true"}})
	assert.Equal(t, "true alongside", f.env)
	assert.True(t, f.agent.scriptedTools)
}

func TestStartDevinKeepsTheScriptedToolsOfTheUser(t *testing.T) {
	t.Setenv(devinScriptedToolsEnv, "only")
	assert.Equal(t, "true only", startFakeDevin(t, agent.Options{Options: optionmap.Map{OptionScriptedTools: "true"}}).env)
}

func TestStartDevinAppliesThePermissionModeOfTheLaunch(t *testing.T) {
	f := startFakeDevin(t, agent.Options{Options: optionmap.Map{agent.OptionIDPermissionMode: contracts.DevinModePlan}})
	modes := f.requests(t, "session/set_mode")
	require.Len(t, modes, 1)
	assert.Equal(t, contracts.DevinModePlan, modes[0].Params["modeId"])
}

func TestStartDevinResumesASessionAndItsGoal(t *testing.T) {
	f := startFakeDevin(t, agent.Options{Session: agent.ResumeSession("dusty-heron")})
	loads := f.requests(t, acp.MethodSessionLoad)
	require.Len(t, loads, 1)
	assert.Equal(t, "dusty-heron", loads[0].Params["sessionId"])
	assert.Equal(t, "dusty-heron", f.agent.CurrentSessionID())
	assert.Empty(t, f.requests(t, acp.MethodSessionNew))
	// The start does not wait for the goal, so the request can follow it.
	require.Eventually(t, func() bool { return len(f.requests(t, devinGoalGetMethod)) == 1 }, devinTestWait, devinTestPoll)
}

// The fork opens the new session with session/load, after it released the source.
func TestStartDevinForksAStoredSession(t *testing.T) {
	f := startFakeDevin(t, agent.Options{Session: agent.ForkSession("dusty-heron", "/source")})
	loads := f.requests(t, acp.MethodSessionLoad)
	require.Len(t, loads, 2)
	assert.Equal(t, "dusty-heron", loads[0].Params["sessionId"])
	assert.Equal(t, "forked-1", loads[1].Params["sessionId"])
	assert.Equal(t, "forked-1", f.agent.CurrentSessionID())
	closes := f.requests(t, acp.MethodSessionClose)
	require.Len(t, closes, 1)
	assert.Equal(t, "dusty-heron", closes[0].Params["sessionId"])
}

func TestStartDevinReleasesTheSessionThatAContextClearReplaces(t *testing.T) {
	f := startFakeDevin(t, agent.Options{Session: agent.ResumeSession("dusty-heron")})
	sessionID, err := f.agent.ClearContext("")
	require.NoError(t, err)
	assert.Equal(t, "suave-muskox", sessionID)
	assert.Equal(t, "suave-muskox", f.agent.CurrentSessionID())
	require.Eventually(t, func() bool { return len(f.requests(t, acp.MethodSessionClose)) == 1 }, devinTestWait, devinTestPoll)
	closed := f.requests(t, acp.MethodSessionClose)[0]
	assert.Equal(t, "dusty-heron", closed.Params["sessionId"])
	assert.Equal(t, map[string]any{devinMetaForce: true}, closed.Params["_meta"], "a plain close keeps the lock and the background commands")
}

func TestProbeDevinCatalogListsTheModels(t *testing.T) {
	dir := t.TempDir()
	agenttest.InstallFakeCLI(t, agenttest.FakeCLI{
		Binary: "devin", HelperRun: "TestHelperProcessDevinCLI", WantEnv: devinFakeCLIEnv,
		Env: []string{devinFakeRequestLog + "=" + filepath.Join(dir, "requests.jsonl"), devinFakeEnvLog + "=" + filepath.Join(dir, "env.txt")},
	})
	probe, err := ProbeCatalog(context.Background(), agent.Options{
		AgentID: "probe", WorkingDir: t.TempDir(), HomeDir: t.TempDir(), Shell: testutil.TestShell(), AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_DEVIN,
	}, agent.NewProbeProviderServices())
	require.NoError(t, err)
	ids := agenttest.OptionIDs(probe.OptionGroups)
	assert.Contains(t, ids, agent.OptionIDModel)
	assert.Contains(t, ids, OptionScriptedTools)
}
