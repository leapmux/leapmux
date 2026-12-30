//go:build unix

package ohmypi

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/optionmap"
	"github.com/leapmux/leapmux/internal/util/shellquote"
	"github.com/leapmux/leapmux/internal/util/shellwrap"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/leapmux/leapmux/internal/worker/agent/internal/agentdir"
	"github.com/leapmux/leapmux/internal/worker/agent/internal/agentdir/agentdirtest"
	"github.com/leapmux/leapmux/internal/worker/agent/internal/launch"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestStopAfterProcessExitKeepsTheToolFailure(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	script := "printf '%s\\n' '{\"type\":\"agent_start\"}' " + shellquote.POSIX.Quote(frameBashStart) + "; exit 37"
	prepared, err := launch.Wrap(ctx, shellwrap.WrapSpec{Shell: "/bin/sh",
		Launch: shellwrap.Spec{Program: "/bin/sh", PrefixArgs: []string{"-c", script}},
	})
	require.NoError(t, err)
	pipes, err := providerkit.SetupLaunchPipes(prepared, cancel)
	require.NoError(t, err)
	t.Cleanup(func() { _ = pipes.Close() })
	sink := &agenttest.ControlSink{}
	a := &Agent{
		Process: providerkit.NewProcess(agent.Options{}, providerkit.ProcessLaunch{
			ProviderName: "omp", PreambleDelimiter: prepared.Delimiter,
		}, pipes, ctx, cancel),
		sink:      agent.NewModelProgressResetSink(agent.NewProviderServices(sink)),
		sessionID: "01a0cf77-9ae4-72d8-9a42-665c431d3beb",
	}
	require.NoError(t, a.StartCmd())
	a.DrainStderr(pipes.Stderr())
	go a.ReadOutput(a.NewOutputScanner(pipes.Stdout()), a.interceptFrame, a.handleFrame)
	select {
	case <-a.ProcessDone():
	case <-testutil.WallClockContext(t).Done():
		t.Fatal("the process did not exit")
	}
	var native *exec.ExitError
	require.ErrorAs(t, a.Process.Wait(), &native)
	require.Equal(t, 37, native.ExitCode())
	a.Stop()
	for _, message := range sink.Messages() {
		if message.Closing && message.SpanID == "call_1" {
			assert.Equal(t, agent.MessageCompletionError, message.Completion)
			return
		}
	}
	t.Fatal("the stopped agent did not close the unfinished tool")
}

// The start tests run a fake `omp` on PATH. It re-runs this test binary as
// TestHelperProcessOmp, which speaks omp's RPC mode on stdin and stdout.
//
// InstallFakeCLI sets PATH with t.Setenv, which the testing package refuses in
// a parallel test, so these tests run serially.
const (
	ompHelperWantEnv     = "GO_WANT_HELPER_PROCESS_OMP"
	ompHelperScenarioEnv = "LEAPMUX_OMP_TEST_SCENARIO"
	ompHelperRecordEnv   = "LEAPMUX_OMP_TEST_RECORD"
)

// Helper scenarios.
const (
	// ompScenarioServe answers every command, and a prompt with a short run.
	ompScenarioServe = "serve"
	// ompScenarioExitBeforeReady exits before the ready frame, as omp does for a
	// model it cannot find.
	ompScenarioExitBeforeReady = "exit-before-ready"
	// ompScenarioGoal reports the resumed session's goal before it answers
	// get_state, and a goal change during the run of a prompt.
	ompScenarioGoal           = "goal"
	ompScenarioResumeMismatch = "resume-mismatch"
	// ompScenarioConfigAuto runs omp's own auto when the launch states no level, as
	// omp does for a user whose configuration sets `defaultThinkingLevel: auto`.
	ompScenarioConfigAuto      = "config-auto"
	ompScenarioEmptyModels     = "empty-models"
	ompScenarioNoDefaultModel  = "no-default-model"
	ompScenarioMalformedModels = "malformed-models"
)

// ompTerminalPaneEnv is one of the terminal identity variables that the worker
// strips; see terminalIdentityEnvKeys.
const ompTerminalPaneEnv = "TMUX_PANE"

// The fake's session, as its get_state states it.
const (
	fakeOmpSessionID   = "01a0cf77-9ae4-72d8-9a42-665c431d3beb"
	fakeOmpSessionFile = "/sessions/2026-09-23T18-11-57-284Z_01a0cf77-9ae4-72d8-9a42-665c431d3beb.jsonl"
)

// ompHelperRecord is what the fake states about how it was started.
type ompHelperRecord struct {
	Args            []string `json:"args"`
	Dir             string   `json:"dir"`
	HasTerminalPane bool     `json:"hasTerminalPane"`
}

// TestHelperProcessOmp is the fake `omp`. It returns at once in a normal test
// run.
func TestHelperProcessOmp(*testing.T) {
	if os.Getenv(ompHelperWantEnv) != "1" {
		return
	}
	args := os.Args
	if index := slices.Index(args, "--"); index >= 0 {
		args = args[index+1:]
	}
	os.Exit(runFakeOmp(os.Getenv(ompHelperScenarioEnv), os.Getenv(ompHelperRecordEnv), args))
}

func runFakeOmp(scenario, recordDir string, args []string) int {
	if len(args) >= 2 && args[0] == "models" && args[1] == "--json" {
		switch scenario {
		case ompScenarioNoDefaultModel, ompScenarioEmptyModels:
			_, _ = fmt.Fprintln(os.Stdout, `{"models":[]}`)
			return 0
		case ompScenarioExitBeforeReady, ompScenarioServe:
			_, _ = fmt.Fprintln(os.Stdout, `{"models":[{"provider":"openai","id":"gpt-5.5"}]}`)
			return 0
		default:
			_, _ = fmt.Fprintln(os.Stderr, "models unavailable")
			return 1
		}
	}
	dir, _ := os.Getwd()
	_, hasPane := os.LookupEnv(ompTerminalPaneEnv)
	raw, _ := json.Marshal(ompHelperRecord{Args: args, Dir: dir, HasTerminalPane: hasPane})
	_ = os.WriteFile(filepath.Join(recordDir, "record.json"), raw, 0o600)
	if scenario == ompScenarioExitBeforeReady {
		_, _ = fmt.Fprintln(os.Stderr, "Error: Model not found: mock/missing")
		return 1
	}
	if scenario == ompScenarioNoDefaultModel {
		_, _ = fmt.Fprintln(os.Stderr, "No default model selected")
		return 1
	}

	out := bufio.NewWriter(os.Stdout)
	write := func(frame string) {
		_, _ = out.WriteString(frame + "\n")
		_ = out.Flush()
	}
	if i := slices.Index(args, "--extension"); i >= 0 && scenario != "no-directory-confirmation" {
		if err := os.WriteFile(filepath.Join(filepath.Dir(args[i+1]), "grants.ready"), nil, 0600); err != nil {
			return 1
		}
	}
	thinking := fakeOmpLaunchThinking(scenario, args)
	planEnabled := false
	write(frameReady)
	scanner := bufio.NewScanner(os.Stdin)
	scanner.Buffer(make([]byte, 0, 64*1024), 4<<20)
	for scanner.Scan() {
		var command struct {
			ID      string `json:"id"`
			Type    string `json:"type"`
			Enabled bool   `json:"enabled"`
			Message string `json:"message"`
		}
		if json.Unmarshal(scanner.Bytes(), &command) != nil || command.ID == "" {
			continue
		}
		if scenario == ompScenarioResumeMismatch && (command.Type == CommandGetSessionStats || command.Type == CommandSetFastMode) {
			_ = os.WriteFile(filepath.Join(recordDir, "unexpected-refresh"), []byte(command.Type), 0o600)
		}
		if command.Type == CommandPrompt && (command.Message == planCommandOn || command.Message == planCommandOff) {
			planEnabled = command.Message == planCommandOn
			outText := planCommandOutOff
			if planEnabled {
				outText = planCommandOutOn
			}
			write(fmt.Sprintf(`{"type":"command_output","text":%q}`, outText))
			resp, _ := json.Marshal(map[string]any{
				"type": "response", "id": command.ID, "command": command.Type, "success": true,
				"data": map[string]any{"agentInvoked": false},
			})
			write(string(resp))
			continue
		}
		for _, frame := range fakeOmpReply(scenario, thinking, planEnabled, command.ID, command.Type, command.Enabled) {
			if i := slices.Index(args, "--resume"); (scenario == ompScenarioGoal || scenario == ompScenarioResumeMismatch) && i >= 0 && i+1 < len(args) {
				frame = strings.ReplaceAll(frame, fakeOmpSessionFile, args[i+1])
			}
			write(frame)
		}
	}
	// omp exits when stdin closes.
	return 0
}

// fakeOmpThinking is the thinking level that the fake omp runs, and the level
// that it is configured to: a level, or omp's own auto.
type fakeOmpThinking struct {
	level, configured string
}

// fakeOmpLaunchThinking resolves the fake's thinking level as omp does at
// startup: `--thinking` wins, and without it the configuration decides. The
// fake's configuration states medium, or omp's own auto in
// ompScenarioConfigAuto. In its auto, omp runs the model's default level, high
// for the fake's model, until a prompt resolves another one.
func fakeOmpLaunchThinking(scenario string, args []string) fakeOmpThinking {
	configured := "medium"
	if scenario == ompScenarioConfigAuto {
		configured = agent.EffortAuto
	}
	if index := slices.Index(args, "--thinking"); index >= 0 && index+1 < len(args) {
		configured = args[index+1]
	}
	if configured == agent.EffortAuto {
		return fakeOmpThinking{level: "high", configured: configured}
	}
	return fakeOmpThinking{level: configured, configured: configured}
}

// fakeOmpReply returns the frames that the fake writes for one command, in
// order.
func fakeOmpReply(scenario string, thinking fakeOmpThinking, planEnabled bool, id, command string, enabled bool) []string {
	response := func(data string) string {
		frame := map[string]any{"type": "response", "id": id, "command": command, "success": true}
		if data != "" {
			frame["data"] = json.RawMessage(data)
		}
		encoded, _ := json.Marshal(frame)
		return string(encoded)
	}
	switch command {
	case CommandSetFastMode:
		return []string{response(fmt.Sprintf(`{"enabled":%t,"active":%t}`, enabled, enabled))}
	case CommandGetState:
		state := response(fmt.Sprintf(`{"model":{"id":"mock-model","provider":"mock"},`+
			`"thinkingLevel":%q,"configuredThinkingLevel":%q,`+
			`"planModeEnabled":%t,`+
			`"sessionId":%q,"sessionFile":%q}`,
			thinking.level, thinking.configured, planEnabled, fakeOmpSessionID, fakeOmpSessionFile))
		if scenario == ompScenarioResumeMismatch {
			state = strings.Replace(state, `"sessionId":"`+fakeOmpSessionID+`"`, `"sessionId":"foreign"`, 1)
		}
		if scenario == ompScenarioGoal || scenario == ompScenarioResumeMismatch {
			return []string{`{"type":"goal_updated","goal":{"id":"g1","objective":"Ship the release","status":"active","createdAt":1790187118735}}`, state}
		}
		return []string{state}
	case CommandGetAvailableModels:
		switch scenario {
		case ompScenarioEmptyModels:
			return []string{response(`{"models":[]}`)}
		case ompScenarioMalformedModels:
			return []string{response(`{"models":7}`)}
		default:
			return []string{response(availableModels)}
		}
	case CommandPrompt:
		frames := []string{response(""), `{"type":"agent_start"}`,
			`{"type":"message_end","message":{"role":"assistant","content":[{"type":"text","text":"Hello from the fake."}],"stopReason":"stop"}}`}
		if scenario == ompScenarioGoal {
			frames = append(frames, `{"type":"goal_updated","goal":{"id":"g1","objective":"Ship the release","status":"complete","createdAt":1790187118735}}`)
		}
		return append(frames, `{"type":"agent_end","isTerminal":true,"messages":[{"role":"assistant","stopReason":"stop"}]}`)
	default:
		return []string{response("")}
	}
}

// installFakeOmp puts the fake `omp` on PATH and returns the directory the fake
// writes its record to.
func installFakeOmp(t *testing.T, scenario string) string {
	t.Helper()
	recordDir := t.TempDir()
	agenttest.InstallFakeCLI(t, agenttest.FakeCLI{
		Binary:      "omp",
		HelperRun:   "TestHelperProcessOmp",
		WantEnv:     ompHelperWantEnv,
		Env:         []string{ompHelperScenarioEnv + "=" + scenario, ompHelperRecordEnv + "=" + recordDir},
		ForwardArgs: true,
	})
	return recordDir
}

func readOmpRecord(t *testing.T, recordDir string) ompHelperRecord {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(recordDir, "record.json"))
	require.NoError(t, err)
	var record ompHelperRecord
	require.NoError(t, json.Unmarshal(raw, &record))
	return record
}

func ompStartOptions(t *testing.T) agent.Options {
	t.Helper()
	return agent.Options{
		AgentDirs:      agentdirtest.NewDirs(t, []agentdir.Spec{{Prefix: "ohmypi"}}, t.TempDir()),
		AgentID:        "omp-start",
		WorkingDir:     t.TempDir(),
		HomeDir:        t.TempDir(),
		Shell:          testutil.TestShell(),
		AgentProvider:  leapmuxv1.AgentProvider_AGENT_PROVIDER_OH_MY_PI,
		APITimeout:     30 * time.Second,
		StartupTimeout: 60 * time.Second,
	}
}

func startFakeOmp(t *testing.T, opts agent.Options) (*Agent, *agenttest.Sink) {
	t.Helper()
	sink := &agenttest.Sink{}
	started, err := Start(t.Context(), opts, agent.NewProviderServices(sink))
	require.NoError(t, err)
	a, ok := started.(*Agent)
	require.True(t, ok)
	t.Cleanup(func() {
		a.Stop()
		_ = a.Wait()
	})
	return a, sink
}

func TestStartRunsTheHandshake(t *testing.T) {
	recordDir := installFakeOmp(t, ompScenarioServe)
	// A worker that runs in a terminal carries its terminal's identity. omp would
	// record the LeapMux session as that terminal's last session.
	t.Setenv(ompTerminalPaneEnv, "%7")
	opts := ompStartOptions(t)

	a, sink := startFakeOmp(t, opts)

	record := readOmpRecord(t, recordDir)
	configIndex := slices.Index(record.Args, "--config")
	require.GreaterOrEqual(t, configIndex, 0, "goal continuation requires the RPC configuration overlay")
	require.Greater(t, len(record.Args), configIndex+1)
	configPath := record.Args[configIndex+1]
	config, err := os.ReadFile(configPath)
	require.NoError(t, err)
	assert.JSONEq(t, `{"goal":{"enabled":true,"continuationModes":["rpc"]}}`, string(config))
	extensionPath := filepath.Join(filepath.Dir(configPath), "leapmux-steer-identity.mjs")
	assert.Equal(t, []string{"--mode", "rpc-ui", "--cwd", opts.WorkingDir, "--approval-mode", "write",
		"--config", configPath, "--extension", extensionPath}, record.Args)
	module, err := os.ReadFile(extensionPath)
	require.NoError(t, err)
	assert.Contains(t, string(module), a.steerBridge.Capability)
	assert.Contains(t, string(module), "export default function")
	assert.False(t, a.steerBridgeReady, "a runtime without the extension's capability receives ordinary steers")
	assert.False(t, record.HasTerminalPane, "omp never sees the terminal identity of the worker")
	expectedDir, err := filepath.EvalSymlinks(opts.WorkingDir)
	require.NoError(t, err)
	actualDir, err := filepath.EvalSymlinks(record.Dir)
	require.NoError(t, err)
	assert.Equal(t, expectedDir, actualDir)

	assert.Equal(t, fakeOmpSessionID, sink.LastSessionID(), "the session ID is immutable")
	assert.Equal(t, fakeOmpSessionFile, sink.LastResumeHandle(), "the resume handle is the session file")
	assert.Equal(t, []string{fakeOmpSessionID}, sink.StatusActives())
	assert.False(t, a.startupSnapshot.Load(), "a goal reported after the start is news")
	groups := a.OptionGroups()
	assert.Equal(t, "mock/mock-model", groupByID(groups, agent.OptionIDModel).GetCurrentValue())
	assert.Equal(t, []string{"mock/mock-model-2", "mock/mock-model"}, optionIDs(groupByID(groups, agent.OptionIDModel)), "the catalog loaded")
	assert.Empty(t, groupByID(groups, agent.OptionIDEffort).GetCurrentValue(), "nobody chose a level")
	assert.Equal(t, "medium", groupByID(groups, agent.OptionIDEffort).GetObservedValue(),
		"the agent shows the level that omp runs, without making it a value")

	require.NoError(t, agenttest.SendInput(a, "hello", nil))
	waitFor(t, func() bool {
		active, published := sink.LastTurnActive()
		return len(turnEndRows(sink.Messages())) == 1 && published && !active
	})
	assert.Equal(t, []string{"message_end", "agent_end"}, persistedTypes(sink.Messages()), "the reply, then the turn's end")
	active, _ := sink.LastTurnActive()
	assert.False(t, active)

	a.Stop()
	select {
	case <-a.ProcessDone():
	case <-time.After(30 * time.Second):
		t.Fatal("omp did not exit when its stdin closed")
	}
	require.NoError(t, a.Wait())
	assert.NoDirExists(t, filepath.Dir(configPath), "the process no longer needs the private overlay")
}

// The launch states the stored effort, omp's own auto included, and the agent reports it. A new
// agent states none, so omp decides: the agent observes the level that omp is configured to,
// omp's own auto included when its configuration selects it, and confirms no effort, so the
// startup handoff stores none.
func TestStartStatesTheStoredEffort(t *testing.T) {
	for _, tc := range []struct {
		name, scenario, stored string
		// flag is the `--thinking` value of the launch, or "" for none.
		flag string
		// selected is the current value of the effort group, and observed its observed value.
		selected, observed string
	}{
		{name: "a new agent observes the level that omp runs", scenario: ompScenarioServe, observed: "medium"},
		{name: "a stored Auto states omp's own auto", scenario: ompScenarioServe, stored: agent.EffortAuto, flag: agent.EffortAuto, selected: agent.EffortAuto},
		{name: "omp's own auto from its configuration is observed", scenario: ompScenarioConfigAuto, observed: agent.EffortAuto},
		{name: "a stored level is stated", scenario: ompScenarioConfigAuto, stored: "low", flag: "low", selected: "low"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			recordDir := installFakeOmp(t, tc.scenario)
			opts := ompStartOptions(t)
			opts.Options = optionmap.Map{agent.OptionIDEffort: tc.stored}

			a, _ := startFakeOmp(t, opts)

			args := readOmpRecord(t, recordDir).Args
			index := slices.Index(args, "--thinking")
			if tc.flag == "" {
				assert.Equal(t, -1, index, "the launch states no level")
			} else {
				require.GreaterOrEqual(t, index, 0)
				require.Greater(t, len(args), index+1)
				assert.Equal(t, tc.flag, args[index+1])
			}
			assert.Equal(t, tc.selected, a.SettingsSnapshot().ConfirmedOptions()[agent.OptionIDEffort])
			effort := groupByID(a.OptionGroups(), agent.OptionIDEffort)
			assert.Equal(t, tc.selected, effort.GetCurrentValue())
			assert.Equal(t, tc.observed, effort.GetObservedValue())
		})
	}
}

func TestOutputStyleNativeConfiguration(t *testing.T) {
	for _, style := range []string{"", "auto", "default", "friendly", "pragmatic", "none", "invalid"} {
		t.Run(style, func(t *testing.T) {
			recordDir := installFakeOmp(t, ompScenarioServe)
			opts := ompStartOptions(t)
			opts.Options = optionmap.Map{"outputStyle": style}
			if style == "invalid" {
				started, err := Start(t.Context(), opts, agent.NewProviderServices(&agenttest.Sink{}))
				if started != nil {
					started.Stop()
					_ = started.Wait()
				}
				require.ErrorContains(t, err, "output style")
				assert.NoFileExists(t, filepath.Join(recordDir, "record.json"))
				return
			}
			a, _ := startFakeOmp(t, opts)
			args := readOmpRecord(t, recordDir).Args
			index := slices.Index(args, "--config")
			require.GreaterOrEqual(t, index, 0)
			require.Greater(t, len(args), index+1)
			raw, err := os.ReadFile(args[index+1])
			require.NoError(t, err)
			var config map[string]any
			require.NoError(t, json.Unmarshal(raw, &config))
			assert.Equal(t, map[string]any{"enabled": true, "continuationModes": []any{"rpc"}}, config["goal"])
			if style == "" || style == "auto" {
				assert.NotContains(t, config, "personality")
				style = "auto"
			} else {
				assert.Equal(t, style, config["personality"])
			}
			assert.Equal(t, style, a.SettingsSnapshot().ConfirmedOptions()["outputStyle"])
		})
	}
}

func TestFastModeStartsWithStoredChoice(t *testing.T) {
	for _, value := range []string{"true", "false"} {
		t.Run(value, func(t *testing.T) {
			installFakeOmp(t, ompScenarioServe)
			opts := ompStartOptions(t)
			opts.Options = optionmap.Map{"fastMode": value}
			a, _ := startFakeOmp(t, opts)
			assert.Equal(t, value, a.SettingsSnapshot().ConfirmedOptions()["fastMode"])
		})
	}
}

func TestStartLaunchesWithTheOptionsAndTheResumeHandle(t *testing.T) {
	recordDir := installFakeOmp(t, ompScenarioServe)
	opts := ompStartOptions(t)
	opts.Options = optionmap.Map{
		agent.OptionIDModel:          "mock/mock-model",
		agent.OptionIDEffort:         "high",
		agent.OptionIDPermissionMode: "always-ask",
	}
	file := filepath.Join(opts.HomeDir, ".omp", "agent", "sessions", "-p", "2026-09-23T18-11-57-284Z_01a0cf77.jsonl")
	opts.Session = agent.ResumeSession(file)

	a, _ := startFakeOmp(t, opts)

	args := readOmpRecord(t, recordDir).Args
	configIndex := slices.Index(args, "--config")
	require.GreaterOrEqual(t, configIndex, 0)
	require.Greater(t, len(args), configIndex+1)
	extensionPath := filepath.Join(filepath.Dir(args[configIndex+1]), "leapmux-steer-identity.mjs")
	assert.Equal(t, []string{"--mode", "rpc-ui", "--cwd", opts.WorkingDir, "--model", "mock/mock-model", "--thinking", "high",
		"--approval-mode", "always-ask", "--resume", file, "--config", args[configIndex+1], "--extension", extensionPath}, args)
	groups := a.OptionGroups()
	assert.Equal(t, "high", groupByID(groups, agent.OptionIDEffort).GetCurrentValue(), "omp runs the level that the launch states")
	assert.Equal(t, "always-ask", groupByID(groups, agent.OptionIDPermissionMode).GetCurrentValue())
	assert.Equal(t, contracts.OhMyPiModeDefault, groupByID(groups, contracts.OhMyPiOptionMode).GetCurrentValue())
}

func TestStartAppliesInitialPlanModeWithoutDuplicateOutput(t *testing.T) {
	installFakeOmp(t, ompScenarioServe)
	opts := ompStartOptions(t)
	opts.Options = optionmap.Map{
		contracts.OhMyPiOptionMode: contracts.OhMyPiModePlan,
	}

	a, sink := startFakeOmp(t, opts)
	assert.Equal(t, contracts.OhMyPiModePlan, groupByID(a.OptionGroups(), contracts.OhMyPiOptionMode).GetCurrentValue())
	assert.Equal(t, contracts.OhMyPiModePlan, a.SettingsSnapshot().ConfirmedOptions()[contracts.OhMyPiOptionMode])
	assert.Empty(t, sink.PersistedNotifications(), "startup plan-mode entry suppresses redundant command_output")
}

func TestStartRejectsInvalidPlanMode(t *testing.T) {
	opts := ompStartOptions(t)
	opts.Options = optionmap.Map{contracts.OhMyPiOptionMode: "invalid"}
	_, err := Start(t.Context(), opts, agent.NewProviderServices(&agenttest.Sink{}))
	require.ErrorContains(t, err, "unsupported Oh My Pi mode")
}

func TestStartRefusesAnInvalidResumeHandle(t *testing.T) {
	recordDir := installFakeOmp(t, ompScenarioServe)
	opts := ompStartOptions(t)
	opts.Session = agent.ResumeSession("relative/a.jsonl")

	_, err := Start(t.Context(), opts, agent.NewProviderServices(&agenttest.Sink{}))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "send /clear", "the failure states how to recover")
	_, statErr := os.Stat(filepath.Join(recordDir, "record.json"))
	assert.ErrorIs(t, statErr, os.ErrNotExist, "omp never starts")
}

func TestStartReportsAnOmpThatExitsBeforeItIsReady(t *testing.T) {
	recordDir := installFakeOmp(t, ompScenarioExitBeforeReady)
	_, err := Start(t.Context(), ompStartOptions(t), agent.NewProviderServices(&agenttest.Sink{}))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "ready")
	assert.Contains(t, err.Error(), "Model not found: mock/missing", "the reader learns why omp exited")
	args := readOmpRecord(t, recordDir).Args
	configIndex := slices.Index(args, "--config")
	require.GreaterOrEqual(t, configIndex, 0)
	require.Greater(t, len(args), configIndex+1)
	assert.NoDirExists(t, filepath.Dir(args[configIndex+1]), "startup failure removes its private overlay")
}

// A goal that omp reports while the session opens is the resumed session's own
// goal, so it is a snapshot. A goal change during a run is news.
func TestRestartFileIdentityReleasesNotifications(t *testing.T) {
	installFakeOmp(t, ompScenarioGoal)
	opts := ompStartOptions(t)
	path := filepath.Join(opts.WorkingDir, "session.jsonl")
	require.NoError(t, os.WriteFile(path, []byte(`{"type":"session","version":3,"id":"`+fakeOmpSessionID+`"}`), 0600))
	opts.Session = agent.ResumeSession(path)
	opts.ResumeOutput = agent.NewResumeOutput(path, fakeOmpSessionID, func(proof agent.ResumeProof) error {
		assert.Equal(t, path, proof.VerifiedHandle)
		return opts.ResumeOutput.CommitIfPending(func() error { return nil })
	}, nil)
	a, sink := startFakeOmp(t, opts)
	require.True(t, opts.ResumeOutput.OutputAdmitted())
	require.Len(t, sink.Goals(), 1)
	assert.True(t, sink.Goals()[0].Snapshot)
	require.NoError(t, agenttest.SendInput(a, "finish", nil))
	waitFor(t, func() bool { return len(sink.Goals()) == 2 })
	assert.False(t, sink.Goals()[1].Snapshot)
	assert.Equal(t, agent.GoalStatusDone, sink.Goals()[1].Status)
}

func TestRestartFileIdentityAtOmpGetState(t *testing.T) {
	record := installFakeOmp(t, ompScenarioResumeMismatch)
	opts := ompStartOptions(t)
	file := filepath.Join(opts.WorkingDir, "session.jsonl")
	require.NoError(t, os.WriteFile(file, []byte(`{"type":"session","version":3,"id":"`+fakeOmpSessionID+`"}`), 0600))
	opts.Session = agent.ResumeSession(file)
	opts.ResumeOutput = agent.NewResumeOutput(file, fakeOmpSessionID, func(agent.ResumeProof) error {
		return opts.ResumeOutput.CommitIfPending(func() error { return nil })
	}, nil)
	sink := &agenttest.Sink{}
	started, err := Start(t.Context(), opts, agent.NewProviderServices(sink))
	if started != nil {
		defer func() { started.Stop(); _ = started.Wait() }()
	}
	require.ErrorIs(t, err, agent.ErrResumeUnverified)
	assert.Empty(t, sink.Goals())
	assert.Empty(t, sink.SessionIDs())
	assert.Zero(t, sink.SettingsRefreshCount())
	_, err = os.Stat(filepath.Join(record, "unexpected-refresh"))
	assert.ErrorIs(t, err, os.ErrNotExist)
}

func TestStartReportsTheResumedGoalAsASnapshot(t *testing.T) {
	installFakeOmp(t, ompScenarioGoal)
	a, sink := startFakeOmp(t, ompStartOptions(t))

	goals := sink.Goals()
	require.Len(t, goals, 1)
	assert.True(t, goals[0].Snapshot)
	assert.Equal(t, agent.GoalStatusActive, goals[0].Status)

	require.NoError(t, agenttest.SendInput(a, "finish it", nil))
	waitFor(t, func() bool { return len(sink.Goals()) == 2 })
	assert.False(t, sink.Goals()[1].Snapshot)
	assert.Equal(t, agent.GoalStatusDone, sink.Goals()[1].Status)
}

func TestOmpStartupExhaustionPeer(*testing.T) { agenttest.RunInheritedWriterPeer() }

func TestOmpStartupKeepsCandidateExhaustionAfterReadinessFails(t *testing.T) {
	profile := agenttest.InstallStartupExhaustionProfile(t, "TestOmpStartupExhaustionPeer", false)
	opts := ompStartOptions(t)
	opts.Shell = profile.Shell
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	deadline := testutil.WallClockContext(t)
	clock := testutil.NewQuartzMock(t)
	ready := clock.Trap().NewTimer(ompReadyTimerTag)
	t.Cleanup(ready.Close)
	drain := clock.Trap().NewTimer(providerkit.WrappedProcessDrainTimerTag)
	t.Cleanup(drain.Close)
	stop := clock.Trap().NewTimer(providerkit.ProcessStopGraceTimerTag)
	t.Cleanup(stop.Close)
	outcome := make(chan error, 1)
	go func() {
		started, err := start(ctx, opts, agent.NewProviderServices(&agenttest.Sink{}), clock)
		if started != nil {
			started.Stop()
			_ = started.Wait()
		}
		outcome <- err
	}()
	writer := profile.FinishSelection(t)
	testutil.WaitForTimer(t, deadline, ready)
	testutil.WaitForTimer(t, deadline, drain)
	cancel()
	testutil.WaitForTimer(t, deadline, stop)
	require.NoError(t, writer.CloseWrite())
	err := agenttest.AwaitStartupOutcome(t, deadline, outcome)
	require.ErrorIs(t, err, shellwrap.ErrNoCandidate)
	assert.ErrorContains(t, err, "(omp)")
	assert.ErrorContains(t, err, "provider absent diagnostic")
	var status *exec.ExitError
	require.ErrorAs(t, err, &status)
	assert.Equal(t, 127, status.ExitCode())
}

func TestStartForkCleansUpAndRespectsExtraEnv(t *testing.T) {
	t.Run("does not write forked session file when AgentDirs is nil", func(t *testing.T) {
		_ = installFakeOmp(t, ompScenarioServe)
		opts := ompStartOptions(t)
		opts.AgentDirs = nil
		srcDir := existingDir(t, filepath.Join(opts.HomeDir, "src"))
		targetDir := existingDir(t, filepath.Join(opts.HomeDir, "dst"))
		opts.WorkingDir = targetDir
		q := sessionQuery(targetDir, opts.HomeDir, nil)
		srcPath := writeSession(t, sessionDir(q, srcDir), "omp-src-nil-dirs", time.Now(),
			`{"type":"title","v":1,"title":"Test","pad":""}`,
			sessionHeader("omp-src-nil-dirs", srcDir),
			userMessage("hello"),
		)
		opts.Session = agent.ForkSession(srcPath, srcDir)

		_, err := Start(t.Context(), opts, agent.NewProviderServices(&agenttest.Sink{}))
		require.Error(t, err)
		assert.Contains(t, err.Error(), "private agent directories")

		entries, readErr := os.ReadDir(sessionDir(q, targetDir))
		if !os.IsNotExist(readErr) {
			require.NoError(t, readErr)
			assert.Empty(t, entries, "nil AgentDirs must fail before writing any forked session file")
		}
	})

	t.Run("removes forked session file when startup fails", func(t *testing.T) {
		_ = installFakeOmp(t, ompScenarioExitBeforeReady)
		opts := ompStartOptions(t)
		srcDir := existingDir(t, filepath.Join(opts.HomeDir, "src"))
		targetDir := existingDir(t, filepath.Join(opts.HomeDir, "dst"))
		opts.WorkingDir = targetDir
		q := sessionQuery(targetDir, opts.HomeDir, nil)
		srcPath := writeSession(t, sessionDir(q, srcDir), "omp-src-fail", time.Now(),
			`{"type":"title","v":1,"title":"Test","pad":""}`,
			sessionHeader("omp-src-fail", srcDir),
			userMessage("hello"),
		)
		opts.Session = agent.ForkSession(srcPath, srcDir)

		_, err := Start(t.Context(), opts, agent.NewProviderServices(&agenttest.Sink{}))
		require.Error(t, err)

		entries, readErr := os.ReadDir(sessionDir(q, targetDir))
		if !os.IsNotExist(readErr) {
			require.NoError(t, readErr)
			assert.Empty(t, entries, "failed startup must remove the orphaned forked .jsonl file")
		}
	})

	t.Run("respects ExtraEnv session store override when forking by bare session ID", func(t *testing.T) {
		recordDir := installFakeOmp(t, ompScenarioServe)
		opts := ompStartOptions(t)
		customSessionDir := filepath.Join(t.TempDir(), "custom-omp-sessions")
		srcDir := existingDir(t, filepath.Join(opts.HomeDir, "src"))
		targetDir := existingDir(t, filepath.Join(opts.HomeDir, "dst"))
		opts.WorkingDir = targetDir
		opts.ExtraEnv = []string{envSessionDir + "=" + customSessionDir}
		opts.Session = agent.ForkSession("omp-extra-env-id", srcDir)

		writeSession(t, customSessionDir, "omp-extra-env-id", time.Now(),
			`{"type":"title","v":1,"title":"Custom","pad":""}`,
			sessionHeader("omp-extra-env-id", srcDir),
			userMessage("from extra env"),
		)

		_, _ = startFakeOmp(t, opts)
		args := readOmpRecord(t, recordDir).Args
		resumeIdx := slices.Index(args, "--resume")
		require.GreaterOrEqual(t, resumeIdx, 0)
		require.Greater(t, len(args), resumeIdx+1)
		assert.Equal(t, customSessionDir, filepath.Dir(args[resumeIdx+1]))
	})
}

func TestStartRefusesUnconfirmedDirectoryGrants(t *testing.T) {
	installFakeOmp(t, "no-directory-confirmation")
	opts := ompStartOptions(t)
	opts.AdditionalDirs = []string{t.TempDir()}
	started, err := Start(t.Context(), opts, agent.NewProviderServices(&agenttest.Sink{}))
	if started != nil {
		started.Stop()
		_ = started.Wait()
	}
	require.ErrorContains(t, err, "directory grants")
}

func TestProbeCatalogSignInAndMalformedModels(t *testing.T) {
	for _, tc := range []struct {
		name       string
		scenario   string
		wantSignIn leapmuxv1.AgentSignInState
		wantErr    bool
	}{
		{
			name:       "signed in with models",
			scenario:   ompScenarioServe,
			wantSignIn: leapmuxv1.AgentSignInState_AGENT_SIGN_IN_STATE_SIGNED_IN,
		},
		{
			name:       "signed out on empty model list",
			scenario:   ompScenarioEmptyModels,
			wantSignIn: leapmuxv1.AgentSignInState_AGENT_SIGN_IN_STATE_SIGNED_OUT,
			wantErr:    true,
		},
		{
			name:       "signed out when startup fails and omp models --json is empty",
			scenario:   ompScenarioNoDefaultModel,
			wantSignIn: leapmuxv1.AgentSignInState_AGENT_SIGN_IN_STATE_SIGNED_OUT,
			wantErr:    true,
		},
		{
			name:       "unspecified sign-in when startup fails but omp models --json has models",
			scenario:   ompScenarioExitBeforeReady,
			wantSignIn: leapmuxv1.AgentSignInState_AGENT_SIGN_IN_STATE_UNSPECIFIED,
			wantErr:    true,
		},
		{
			name:       "malformed model list returns error and unspecified sign-in",
			scenario:   ompScenarioMalformedModels,
			wantSignIn: leapmuxv1.AgentSignInState_AGENT_SIGN_IN_STATE_UNSPECIFIED,
			wantErr:    true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			installFakeOmp(t, tc.scenario)
			opts := ompStartOptions(t)
			probe, err := ProbeCatalog(testutil.WallClockContext(t), opts, agent.NewProbeProviderServices())
			if tc.wantErr {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
				assert.NotEmpty(t, probe.OptionGroups)
			}
			assert.Equal(t, tc.wantSignIn, probe.SignIn)
		})
	}
}

func TestStartSucceedsWithMalformedModelList(t *testing.T) {
	installFakeOmp(t, ompScenarioMalformedModels)
	opts := ompStartOptions(t)
	started, err := Start(testutil.WallClockContext(t), opts, agent.NewProviderServices(&agenttest.Sink{}))
	require.NoError(t, err)
	started.Stop()
	_ = started.Wait()
}
