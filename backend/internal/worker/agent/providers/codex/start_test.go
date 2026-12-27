//go:build unix

package codex

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/optionids"
	"github.com/leapmux/leapmux/internal/util/optionmap"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCodexStartupOverlapsModelDiscovery(t *testing.T) {
	for _, refused := range []bool{false, true} {
		t.Run(fmt.Sprintf("thread refusal %t", refused), func(t *testing.T) {
			// The fake CLI changes PATH, so this test cannot run in parallel.
			agenttest.InstallFakeCLI(t, agenttest.FakeCLI{
				Binary: "codex", HelperRun: "TestHelperCodexConcurrentStartup", WantEnv: "LEAPMUX_TEST_CODEX_STARTUP",
				Env: []string{fmt.Sprintf("LEAPMUX_TEST_CODEX_THREAD_REFUSED=%t", refused)},
			})
			ctx, cancel := context.WithCancel(testutil.WallClockContext(t))
			defer cancel()
			started, err := Start(ctx, agent.Options{AgentID: "startup", WorkingDir: t.TempDir(), Shell: testutil.TestShell(), StartupTimeout: 30 * time.Second}, agent.NewProviderServices(&agenttest.Sink{}))
			if refused {
				require.ErrorContains(t, err, "thread refused")
				assert.Nil(t, started)
				return
			}
			require.NoError(t, err)
			t.Cleanup(func() { started.Stop(); _ = started.Wait() })
			a := started.(*Agent)
			assert.NotNil(t, agent.FindAvailableModel(a.availableModels, "account-model"))
			assert.Equal(t, "account-model", a.model)
		})
	}
}

func TestCodexStartupRequiresTheExplicitPermissionPreset(t *testing.T) {
	for _, test := range []struct {
		name         string
		allowNever   bool
		threadStarts bool
	}{
		{name: "requirements refuse the policy", allowNever: false},
		{name: "the thread confirms a different policy", allowNever: true, threadStarts: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			marker := filepath.Join(t.TempDir(), "thread-started")
			agenttest.InstallFakeCLI(t, agenttest.FakeCLI{
				Binary: "codex", HelperRun: "TestHelperCodexConcurrentStartup", WantEnv: "LEAPMUX_TEST_CODEX_STARTUP",
				Env: []string{"LEAPMUX_TEST_CODEX_THREAD_MARKER=" + marker,
					fmt.Sprintf("LEAPMUX_TEST_CODEX_ALLOW_NEVER=%t", test.allowNever)},
			})
			options := codexPermissionPresets()[agent.PermissionPresetBypass]
			started, err := Start(t.Context(), agent.Options{
				AgentID: "preset-startup", WorkingDir: t.TempDir(), Shell: testutil.TestShell(), StartupTimeout: 30 * time.Second,
				Options:                  optionmap.Map(options),
				RequiredPermissionPreset: &leapmuxv1.PermissionPreset{Kind: agent.PermissionPresetBypass, Options: options},
			}, agent.NewProviderServices(&agenttest.Sink{}))
			if started != nil {
				t.Cleanup(func() { started.Stop(); _ = started.Wait() })
			}
			require.ErrorIs(t, err, agent.ErrPermissionPresetUnavailable)
			assert.Nil(t, started)
			var refusedSession *agent.PermissionPresetSessionError
			if test.threadStarts {
				assert.FileExists(t, marker)
				require.ErrorAs(t, err, &refusedSession)
				assert.Equal(t, "thread-1", refusedSession.ResumeHandle)
			} else {
				assert.NoFileExists(t, marker)
				assert.NotErrorAs(t, err, &refusedSession)
			}
		})
	}
}

// TestCodexStartReadsBackTheEffort runs the startup handshake against a fake app
// server. thread/start never states an effort, so its response reports the level that
// the config TOML selects, or null when no configuration sets one. That level is the
// configured level, never the selection, so nothing stores it.
//   - An agent that holds no effort reports no current effort. It reports the level
//     that runs as the observed value: the configured level, else the model's default
//     from the live catalog, else none.
//   - A held Auto or a held level stays the current value, with no observed value.
func TestCodexStartReadsBackTheEffort(t *testing.T) {
	for _, test := range []struct {
		name         string
		held         string
		reported     string
		emptyCatalog bool
		wantCurrent  string
		wantObserved string
	}{
		{name: "no effort observes the config level", reported: "low", wantObserved: "low"},
		{name: "no effort and no config level observe the model default", reported: "null", wantObserved: "high"},
		{name: "no effort, no config level and no catalog observe nothing", reported: "null", emptyCatalog: true},
		{name: "a held auto ignores the config level", held: agent.EffortAuto, reported: "low", wantCurrent: agent.EffortAuto},
		{name: "a held auto ignores a null report", held: agent.EffortAuto, reported: "null", wantCurrent: agent.EffortAuto},
		{name: "a held level ignores the config level", held: "medium", reported: "low", wantCurrent: "medium"},
	} {
		t.Run(test.name, func(t *testing.T) {
			// The fake CLI changes PATH, so this test cannot run in parallel.
			agenttest.InstallFakeCLI(t, agenttest.FakeCLI{
				Binary: "codex", HelperRun: "TestHelperCodexConcurrentStartup", WantEnv: "LEAPMUX_TEST_CODEX_STARTUP",
				Env: []string{
					"LEAPMUX_TEST_CODEX_THREAD_EFFORT=" + test.reported,
					fmt.Sprintf("LEAPMUX_TEST_CODEX_EMPTY_CATALOG=%t", test.emptyCatalog),
				},
			})
			options := optionmap.Map{}
			if test.held != "" {
				options[agent.OptionIDEffort] = test.held
			}
			sink := &agenttest.Sink{}
			started, err := Start(t.Context(), agent.Options{
				AgentID: "effort-startup", WorkingDir: t.TempDir(), Shell: testutil.TestShell(), StartupTimeout: 30 * time.Second,
				Options: options,
			}, agent.NewProviderServices(sink))
			require.NoError(t, err)
			t.Cleanup(func() { started.Stop(); _ = started.Wait() })

			a := started.(*Agent)
			snapshot := a.SettingsSnapshot()
			effort, surfaced := snapshot.SurfacedOptions[agent.OptionIDEffort]
			assert.Equal(t, test.wantCurrent, effort)
			assert.Equal(t, test.wantCurrent != "", surfaced, "an effort that nobody chose is never reported for storage")
			assert.Equal(t, test.wantObserved, optionids.GroupByID(a.OptionGroups(), agent.OptionIDEffort).GetObservedValue())
			require.Positive(t, sink.SettingsRefreshCount())
			assert.Equal(t, test.wantCurrent, sink.LastSettingsRefresh().Effort, "the startup refresh carries the selection only")
		})
	}
}

func TestHelperCodexConcurrentStartup(t *testing.T) {
	if os.Getenv("LEAPMUX_TEST_CODEX_STARTUP") != "1" {
		return
	}
	send := func(id json.RawMessage, field, body string) {
		_, err := fmt.Fprintf(os.Stdout, "{\"jsonrpc\":\"2.0\",\"id\":%s,\"%s\":%s}\n", id, field, body)
		require.NoError(t, err)
	}
	// The effort that thread/start reports: absent when the variable is unset, else
	// the JSON null or the given level.
	threadEffort := ""
	switch reported := os.Getenv("LEAPMUX_TEST_CODEX_THREAD_EFFORT"); reported {
	case "":
	case "null":
		threadEffort = `,"reasoningEffort":null`
	default:
		threadEffort = fmt.Sprintf(`,"reasoningEffort":%q`, reported)
	}
	catalog := `{"data":[{"id":"account-model","model":"account-model","defaultReasoningEffort":"high"}],"nextCursor":null}`
	if os.Getenv("LEAPMUX_TEST_CODEX_EMPTY_CATALOG") == "true" {
		catalog = `{"data":[],"nextCursor":null}`
	}
	var modelID, profileID json.RawMessage
	marker := os.Getenv("LEAPMUX_TEST_CODEX_THREAD_MARKER")
	scanner := bufio.NewScanner(os.Stdin)
	for scanner.Scan() {
		var request struct {
			ID     json.RawMessage            `json:"id"`
			Method string                     `json:"method"`
			Params map[string]json.RawMessage `json:"params"`
		}
		require.NoError(t, json.Unmarshal(scanner.Bytes(), &request))
		switch request.Method {
		case "initialize":
			send(request.ID, "result", `{}`)
		case "initialized":
		case "model/list":
			modelID = request.ID
			if os.Getenv("LEAPMUX_TEST_CODEX_PROBE_ACCOUNT") != "" {
				send(modelID, "result", catalog)
			}
		case "account/read":
			switch os.Getenv("LEAPMUX_TEST_CODEX_PROBE_ACCOUNT") {
			case "signed-in":
				send(request.ID, "result", `{"account":{"type":"apiKey"},"requiresOpenaiAuth":true}`)
			case "no-auth-required":
				send(request.ID, "result", `{"account":null,"requiresOpenaiAuth":false}`)
			case "signed-out":
				send(request.ID, "result", `{"account":null,"requiresOpenaiAuth":true}`)
			case "auth-rejection":
				send(request.ID, "error", `{"code":-32000,"message":"workspace routing discovery unauthorized (401)"}`)
			case "other-error":
				send(request.ID, "error", `{"code":-32603,"message":"temporary backend error"}`)
			case "malformed":
				send(request.ID, "result", `{"account":123}`)
			default:
				send(request.ID, "result", `{}`)
			}
		case "permissionProfile/list":
			profileID = request.ID
		case "configRequirements/read":
			if marker != "" && os.Getenv("LEAPMUX_TEST_CODEX_ALLOW_NEVER") == "false" {
				send(request.ID, "result", `{"requirements":{"allowedApprovalPolicies":["on-request"]}}`)
			} else {
				send(request.ID, "result", `{"requirements":null}`)
			}
		case "config/read":
			send(request.ID, "result", `{"config":{}}`)
		case "thread/start", "thread/resume":
			cwd, err := os.Getwd()
			require.NoError(t, err)
			rootJSON, err := json.Marshal(cwd)
			require.NoError(t, err)
			prefix := fmt.Sprintf(`{"cwd":%s,"runtimeWorkspaceRoots":[%s],`, rootJSON, rootJSON)
			if marker != "" {
				require.NoError(t, os.WriteFile(marker, nil, 0o600))
				send(request.ID, "result", prefix+`"thread":{"id":"thread-1"},"model":"account-model","approvalPolicy":"on-request","activePermissionProfile":{"id":":danger-full-access"}}`)
				send(modelID, "result", `{"data":[],"nextCursor":null}`)
			} else if os.Getenv("LEAPMUX_TEST_CODEX_THREAD_REFUSED") == "true" {
				send(request.ID, "error", `{"code":-32000,"message":"thread refused"}`)
			} else if _, stated := request.Params["effort"]; stated {
				// thread/start has no effort field. A launch states the effort in its
				// first turn/start.
				send(request.ID, "error", `{"code":-32602,"message":"thread/start stated an effort"}`)
			} else {
				withGoals := request.Method == "thread/resume" && os.Getenv("LEAPMUX_TEST_CODEX_RESUME_GOALS") == "true"
				if withGoals {
					_, err := fmt.Fprintln(os.Stdout, goalFrame("thread-1", "null", "requested goal", "active", 0, 0, 1))
					require.NoError(t, err)
				}
				send(request.ID, "result", prefix+`"thread":{"id":"thread-1"},"model":"account-model"`+threadEffort+`}`)
				if withGoals {
					_, err := fmt.Fprintln(os.Stdout, goalFrame("foreign", "null", "foreign goal", "active", 0, 0, 1))
					require.NoError(t, err)
				}
				send(modelID, "result", catalog)
			}
		default:
			send(request.ID, "result", `{}`)
		}
		// Discovery must overlap: neither request can finish before the other arrives.
		if modelID != nil && profileID != nil {
			send(profileID, "result", `{"data":[{"id":":workspace","allowed":true},{"id":":danger-full-access","allowed":true}],"nextCursor":null}`)
			profileID = nil
		}
	}
	os.Exit(0)
}

func TestRestartThreadIdentity(t *testing.T) {
	for _, id := range []string{"thread-1", "other"} {
		t.Run(id, func(t *testing.T) {
			// The fake CLI changes PATH.
			agenttest.InstallFakeCLI(t, agenttest.FakeCLI{Binary: "codex", HelperRun: "TestHelperCodexConcurrentStartup", WantEnv: "LEAPMUX_TEST_CODEX_STARTUP"})
			t.Setenv("LEAPMUX_TEST_CODEX_RESUME_GOALS", "true")
			ctx, cancel := context.WithCancel(testutil.WallClockContext(t))
			defer cancel()
			var proof *agent.ResumeOutput
			proof = agent.NewResumeOutput(id, id, func(agent.ResumeProof) error { return proof.CommitIfPending(func() error { return nil }) }, cancel)
			sink := &agenttest.Sink{}
			started, err := Start(ctx, agent.Options{AgentID: "restart", WorkingDir: t.TempDir(), Shell: testutil.TestShell(), Session: agent.ResumeSession(id), ResumeOutput: proof}, agent.NewProviderServices(sink))
			if started != nil {
				defer func() { started.Stop(); _ = started.Wait() }()
			}
			if id == "other" {
				require.Error(t, err)
				assert.Zero(t, sink.SettingsRefreshCount())
				assert.Empty(t, sink.Goals())
				return
			}
			require.NoError(t, err)
			assert.True(t, proof.OutputAdmitted())
			goals := sink.Goals()
			require.Len(t, goals, 1)
			assert.Equal(t, "requested goal", goals[0].Objective)
			assert.True(t, goals[0].Snapshot)
		})
	}
}

func TestRestartThreadIdentityRequiresReply(t *testing.T) {
	t.Parallel()
	decision := agent.NewResumeOutput("expected", "expected", nil, nil)
	a := &Agent{resumeOutput: decision, resumeFrames: providerkit.NewResumeFrames(decision)}
	handleCodexOutput(a, providerkit.ParseLine([]byte(`{"id":4,"method":"item/commandExecution/requestApproval","params":{"threadId":"expected"}}`)))
	_, _, err := decision.Decision()
	require.ErrorIs(t, err, agent.ErrResumeUnverified)
}

func TestProbeCatalogSignIn(t *testing.T) {
	for _, tc := range []struct {
		scenario string
		want     leapmuxv1.AgentSignInState
	}{
		{scenario: "signed-in", want: leapmuxv1.AgentSignInState_AGENT_SIGN_IN_STATE_SIGNED_IN},
		{scenario: "no-auth-required", want: leapmuxv1.AgentSignInState_AGENT_SIGN_IN_STATE_SIGNED_IN},
		{scenario: "signed-out", want: leapmuxv1.AgentSignInState_AGENT_SIGN_IN_STATE_SIGNED_OUT},
		{scenario: "auth-rejection", want: leapmuxv1.AgentSignInState_AGENT_SIGN_IN_STATE_SIGNED_OUT},
		{scenario: "other-error", want: leapmuxv1.AgentSignInState_AGENT_SIGN_IN_STATE_UNSPECIFIED},
		{scenario: "malformed", want: leapmuxv1.AgentSignInState_AGENT_SIGN_IN_STATE_UNSPECIFIED},
	} {
		t.Run(tc.scenario, func(t *testing.T) {
			agenttest.InstallFakeCLI(t, agenttest.FakeCLI{
				Binary:    "codex",
				HelperRun: "TestHelperCodexConcurrentStartup",
				WantEnv:   "LEAPMUX_TEST_CODEX_STARTUP",
				Env:       []string{"LEAPMUX_TEST_CODEX_PROBE_ACCOUNT=" + tc.scenario},
			})
			sink := &agenttest.Sink{}
			probe, err := ProbeCatalog(testutil.WallClockContext(t), agent.Options{
				AgentID:        "codex-probe-" + tc.scenario,
				WorkingDir:     t.TempDir(),
				Shell:          testutil.TestShell(),
				StartupTimeout: 30 * time.Second,
				APITimeout:     10 * time.Second,
			}, agent.NewProviderServices(sink))
			require.NoError(t, err)
			assert.Equal(t, tc.want, probe.SignIn)
			assert.NotEmpty(t, probe.OptionGroups)
			assert.Empty(t, sink.UsageAccounts(), "catalog probe must not store account metadata")
		})
	}

	t.Run("empty model list still probes account sign-in", func(t *testing.T) {
		agenttest.InstallFakeCLI(t, agenttest.FakeCLI{
			Binary:    "codex",
			HelperRun: "TestHelperCodexConcurrentStartup",
			WantEnv:   "LEAPMUX_TEST_CODEX_STARTUP",
			Env: []string{
				"LEAPMUX_TEST_CODEX_PROBE_ACCOUNT=signed-out",
				"LEAPMUX_TEST_CODEX_EMPTY_CATALOG=true",
			},
		})
		sink := &agenttest.Sink{}
		probe, err := ProbeCatalog(testutil.WallClockContext(t), agent.Options{
			AgentID:        "codex-probe-empty-signed-out",
			WorkingDir:     t.TempDir(),
			Shell:          testutil.TestShell(),
			StartupTimeout: 30 * time.Second,
			APITimeout:     10 * time.Second,
		}, agent.NewProviderServices(sink))
		require.Error(t, err)
		assert.Equal(t, leapmuxv1.AgentSignInState_AGENT_SIGN_IN_STATE_SIGNED_OUT, probe.SignIn)
	})
}

func TestProbeAccountSignInDoesNotMarkRecoveryRequired(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		reply agenttest.RPCReply
		want  leapmuxv1.AgentSignInState
	}{
		{
			name:  "authentication rejection",
			reply: agenttest.RPCReply{Error: json.RawMessage(`{"code":-32000,"message":"workspace routing discovery unauthorized (401)"}`)},
			want:  leapmuxv1.AgentSignInState_AGENT_SIGN_IN_STATE_SIGNED_OUT,
		},
		{
			name:  "other error",
			reply: agenttest.RPCReply{Error: json.RawMessage(`{"code":-32603,"message":"internal error"}`)},
			want:  leapmuxv1.AgentSignInState_AGENT_SIGN_IN_STATE_UNSPECIFIED,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			a, _, _ := newCodexAgentForRPCRequests(t, func(request codexRecordedRequest) agenttest.RPCReply {
				require.Equal(t, codexMethodAccountRead, request.Method)
				return tc.reply
			})
			assert.Equal(t, tc.want, a.probeAccountSignIn())
			assert.False(t, a.InputProcessRecoveryRequired())
		})
	}
}
