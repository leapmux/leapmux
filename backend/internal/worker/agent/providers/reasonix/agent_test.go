//go:build unix

package reasonix

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/leapmux/leapmux/internal/util/optionids"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/bgtask"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/acp"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/acp/acptest"
)

func newReasonixAgentForRPC(t *testing.T) (*Agent, func() []agenttest.RecordedRequest) {
	return acptest.NewAgentForRPC(t,
		func() *Agent { return &Agent{} },
		func(a *Agent) *acp.Base { return &a.Base },
	)
}

const reasonixSessionFixture = `{"sessionId":"reasonix-new","models":{"currentModelId":"deepseek-flash","availableModels":[{"modelId":"deepseek-flash","name":"Flash"},{"modelId":"deepseek-pro","name":"Pro"}]},"modes":{"currentModeId":"normal","availableModes":[{"id":"normal","name":"Normal"},{"id":"plan","name":"Plan"},{"id":"goal","name":"Goal"}]},"configOptions":[{"id":"model","name":"Model","category":"model","type":"select","currentValue":"deepseek-flash","options":[{"value":"deepseek-flash","name":"Flash"},{"value":"deepseek-pro","name":"Pro"}]},{"id":"effort","name":"Effort","category":"thought_level","type":"select","currentValue":"max","options":[{"value":"high","name":"High"},{"value":"max","name":"Max"}]},{"id":"tool_approval","name":"Tool Approval","category":"tool_approval","type":"select","currentValue":"ask","options":[{"value":"ask","name":"Ask"},{"value":"auto","name":"Auto"},{"value":"yolo","name":"Yolo"}]}]}`

// installFakeReasonixCLI puts a fake `reasonix` on PATH. The launcher records the
// argv it was invoked with to ArgsFile so a test can assert the startup `--model`
// flag, then exec's the helper process that speaks ACP.
func installFakeReasonixCLI(t *testing.T, argsFile string) {
	agenttest.InstallFakeCLI(t, agenttest.FakeCLI{
		Binary:    "reasonix",
		HelperRun: "TestHelperProcessReasonixCLI",
		WantEnv:   "GO_WANT_HELPER_PROCESS_REASONIX",
		ArgsFile:  argsFile,
	})
}

// TestHelperProcessReasonixCLI supplies the advertised Reasonix session settings.
func TestHelperProcessReasonixCLI(*testing.T) {
	agenttest.ServeFakeJSONRPC("GO_WANT_HELPER_PROCESS_REASONIX", func(method string) (string, bool, bool) {
		if scenario := os.Getenv("GO_REASONIX_TEST_RESUME_ALIAS"); scenario != "" && method != acp.MethodInitialize {
			canonical := strings.NewReplacer("reasonix-new", "reasonix-resume", "deepseek-flash", "deepseek/deepseek-flash", "deepseek-pro", "deepseek/deepseek-pro").Replace(reasonixSessionFixture)
			saved := strings.NewReplacer(`"currentModelId":"deepseek/deepseek-flash"`, `"currentModelId":"deepseek/deepseek-pro"`, `"currentValue":"deepseek/deepseek-flash"`, `"currentValue":"deepseek/deepseek-pro"`).Replace(canonical)
			switch method {
			case acp.MethodSessionLoad:
				return saved, false, true
			case acp.MethodSessionSetModel:
				if scenario == "refused" {
					return `{"code":-32602,"message":"unknown launch alias"}`, true, true
				}
				if scenario == "queued" {
					var snapshot struct {
						ConfigOptions json.RawMessage `json:"configOptions"`
					}
					if err := json.Unmarshal([]byte(canonical), &snapshot); err != nil {
						panic(err)
					}
					_, _ = fmt.Fprintf(os.Stdout, `{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"reasonix-resume","update":{"sessionUpdate":"config_option_update","configOptions":%s}}}`+"\n", snapshot.ConfigOptions)
				}
				return `{}`, false, true
			case acp.MethodSessionResume:
				if scenario == "invalid snapshot" {
					return `null`, false, true
				}
				if scenario == "queued" {
					return saved, false, true
				}
				return canonical, false, true
			case acp.MethodSessionSetConfigOption:
				return `{"code":-32602,"message":"the model selector requires a canonical model ID"}`, true, true
			default:
				return `{}`, false, true
			}
		}
		switch method {
		case acp.MethodInitialize:
			return `{"protocolVersion":1,"agentCapabilities":{"loadSession":true,"promptCapabilities":{"image":true,"audio":false,"embeddedContext":true},"_meta":{"_reasonix.io/session/goal/pause":{"schemaVersion":1},"_reasonix.io/session/goal/resume":{"schemaVersion":1}}}}`, false, true
		case acp.MethodSessionNew:
			if os.Getenv("GO_REASONIX_TEST_CANONICAL_MODEL_WRITE") != "" {
				return strings.ReplaceAll(reasonixSessionFixture, "deepseek-flash", "deepseek/deepseek-flash"), false, true
			}
			return reasonixSessionFixture, false, true
		case acp.MethodSessionSetModel, acp.MethodSessionSetMode:
			return `{}`, false, true
		case acp.MethodSessionSetConfigOption:
			if path := os.Getenv("GO_REASONIX_TEST_CANONICAL_MODEL_WRITE"); path != "" {
				if err := os.WriteFile(path, []byte("unexpected model write"), 0o600); err != nil {
					panic(err)
				}
				return `{"code":-32602,"message":"the model selector requires a canonical model ID"}`, true, true
			}
			return reasonixSessionFixture, false, true
		case acp.MethodSessionLoad:
			return strings.Replace(reasonixSessionFixture, `"sessionId":"reasonix-new",`, "", 1), false, true
		case acp.MethodSessionPrompt:
			return `{}`, false, true
		default:
			return "", false, false
		}
	})
}

func TestStartReasonix_UsesTheNativeCanonicalModelAfterLaunch(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "model-write")
	t.Setenv("GO_REASONIX_TEST_CANONICAL_MODEL_WRITE", marker)
	installFakeReasonixCLI(t, filepath.Join(t.TempDir(), "args.txt"))
	provider, err := Start(t.Context(), agent.Options{
		AgentID: "reasonix-canonical", WorkingDir: t.TempDir(), Shell: testutil.TestShell(),
		Options:       map[string]string{agent.OptionIDModel: "deepseek-flash"},
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_REASONIX,
	}, agent.NewProviderServices(&agenttest.Sink{}))
	require.NoError(t, err)
	a := provider.(*Agent)
	t.Cleanup(func() { a.Stop(); _ = a.Wait() })
	assert.Equal(t, "deepseek/deepseek-flash", a.ModelForTest())
	_, err = os.Stat(marker)
	assert.ErrorIs(t, err, os.ErrNotExist, "a launch alias must not be written back through the canonical model selector")
}

func TestStartReasonix_NewSessionHandshakePassesModelFlag(t *testing.T) {
	argsFile := filepath.Join(t.TempDir(), "args.txt")
	installFakeReasonixCLI(t, argsFile)

	provider, err := Start(context.Background(), agent.Options{
		AgentID:       "reasonix-new",
		Options:       map[string]string{agent.OptionIDModel: "deepseek-flash"},
		WorkingDir:    t.TempDir(),
		Shell:         testutil.TestShell(),
		LoginShell:    false,
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_REASONIX,
	}, agent.NewProviderServices(&agenttest.Sink{}))
	require.NoError(t, err)

	a := provider.(*Agent)
	t.Cleanup(func() {
		a.Stop()
		_ = a.Wait()
	})

	assert.Equal(t, "reasonix-new", a.SessionIDForTest())
	assert.Equal(t, "deepseek-flash", a.ModelForTest())
	current := agent.CurrentOptions(a.OptionGroups())
	assert.Equal(t, "normal", current[agent.OptionIDPermissionMode])
	// The launch stored no effort, so the agent reports Reasonix's level as observed.
	assert.NotContains(t, current, agent.OptionIDEffort)
	assert.Equal(t, "max", optionids.GroupByID(a.OptionGroups(), agent.OptionIDEffort).GetObservedValue())
	assert.Equal(t, "ask", current["tool_approval"])
	assert.Equal(t, map[string]any{"reasonix.io": map[string]any{"statusUpdates": map[string]any{"supported": true}}}, a.HooksForTest().ClientCapabilityMeta)
	assert.ElementsMatch(t, []agent.GoalAction{agent.GoalActionSet, agent.GoalActionClear, agent.GoalActionPause, agent.GoalActionResume}, a.SupportedGoalActions())

	// The launch flag selects the initial model.
	recorded, err := os.ReadFile(argsFile)
	require.NoError(t, err)
	assert.Contains(t, string(recorded), "acp --model deepseek-flash")
}

func TestReasonixAppliesAdvertisedSettingsWithoutRestart(t *testing.T) {
	values := map[string]string{"model": "deepseek-flash", "effort": "max", "tool_approval": "ask"}
	var fixture struct {
		ConfigOptions []map[string]any `json:"configOptions"`
	}
	require.NoError(t, json.Unmarshal([]byte(reasonixSessionFixture), &fixture))
	a, requests := acptest.NewAgentForRPCWithRequestResponder(t,
		func() *Agent { return &Agent{} },
		func(a *Agent) *acp.Base { return &a.Base },
		func(req agenttest.RecordedRequest) agenttest.RPCReply {
			if req.Method == acp.MethodSessionSetConfigOption {
				id, _ := req.Params["configId"].(string)
				value, _ := req.Params["value"].(string)
				values[id] = value
				for _, option := range fixture.ConfigOptions {
					option["currentValue"] = values[option["id"].(string)]
				}
				data, err := json.Marshal(fixture)
				require.NoError(t, err)
				return agenttest.RPCReply{Result: data}
			}
			return agenttest.RPCReply{Result: json.RawMessage(`{}`)}
		},
	)
	a.SetSinkForTest(agent.NewProviderServices(&agenttest.Sink{}))
	a.HooksForTest().ModeChannel = acp.ModeChannelPermissionMode
	handshake, err := acp.ParseSessionResultForTest(json.RawMessage(reasonixSessionFixture))
	require.NoError(t, err)
	a.ApplyHandshakeModelsForTest(handshake)
	a.ApplyHandshakeModeForTest(handshake, "normal")
	a.HandleConfigOptionUpdateForTest(json.RawMessage(reasonixSessionFixture))
	result := a.UpdateSettings(map[string]string{agent.OptionIDModel: "deepseek-pro", agent.OptionIDEffort: "high", agent.OptionIDPermissionMode: "plan", "tool_approval": "yolo"})
	assert.True(t, result.AppliedLive)
	current := agent.CurrentOptions(a.OptionGroups())
	assert.Equal(t, "deepseek-pro", current[agent.OptionIDModel])
	assert.Equal(t, "high", current[agent.OptionIDEffort])
	assert.Equal(t, "plan", current[agent.OptionIDPermissionMode])
	assert.Equal(t, "yolo", current["tool_approval"])
	assert.NotEmpty(t, requests())
}

func TestReasonixTaskCompletionClosesRegistry(t *testing.T) {
	installFakeReasonixCLI(t, filepath.Join(t.TempDir(), "args.txt"))
	sink := &agenttest.Sink{}
	provider, err := Start(t.Context(), agent.Options{AgentID: "reasonix-new", WorkingDir: t.TempDir(), Shell: testutil.TestShell(), AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_REASONIX}, agent.NewProviderServices(sink))
	require.NoError(t, err)
	a := provider.(*Agent)
	t.Cleanup(func() { a.Stop(); _ = a.Wait() })
	for _, tt := range []struct {
		name, status, output string
		background           bool
		want                 bgtask.Status
	}{
		{name: "completed", status: "completed", output: "Subagent reference: sa_example\nSubagent outcome: status=completed retryable=false\n\nFinal answer:\nReport", want: bgtask.StatusSucceeded},
		{name: "partial", status: "completed", output: "Subagent reference: sa_example\nSubagent outcome: status=partial retryable=true error_code=max_steps", want: bgtask.StatusFailed},
		{name: "native failure", status: "completed", output: "Subagent reference (failed): sa_example\nSubagent outcome: status=failed retryable=false error_code=subagent_error", want: bgtask.StatusFailed},
		{name: "native cancellation", status: "completed", output: "Subagent reference: sa_example\nSubagent outcome: status=cancelled retryable=false", want: bgtask.StatusStopped},
		{name: "transport failure", status: "failed", output: "Unavailable", want: bgtask.StatusFailed},
		{name: "transport cancellation", status: "cancelled", want: bgtask.StatusStopped},
		{name: "background acknowledgement", status: "completed", background: true, output: "Started background task \"job-1\" (Inspect sample).", want: bgtask.StatusEndedWithUnknownOutcome},
		{name: "background failure", status: "failed", background: true, output: "Cannot start", want: bgtask.StatusFailed},
		{name: "progress", status: "in_progress", output: "Working", want: bgtask.StatusRunning},
		{name: "unstructured result", status: "completed", output: "Report\nSubagent outcome: status=failed retryable=false", want: bgtask.StatusSucceeded},
	} {
		t.Run(tt.name, func(t *testing.T) {
			request, err := json.Marshal(map[string]any{
				"sessionUpdate": "tool_call", "toolCallId": tt.name, "title": "use_capability", "kind": "other", "status": "pending",
				"rawInput": map[string]any{"action": "call", "capability_id": "tool:task", "arguments": map[string]any{"description": "Inspect sample", "prompt": "Read sample.py", "run_in_background": tt.background}},
			})
			require.NoError(t, err)
			a.HandleUpdateForTest(request)
			update, err := json.Marshal(map[string]any{
				"sessionUpdate": "tool_call_update", "toolCallId": tt.name, "status": tt.status,
				"content": []any{map[string]any{"type": "content", "content": map[string]any{"type": "text", "text": tt.output}}},
			})
			require.NoError(t, err)
			a.HandleUpdateForTest(update)
			found := false
			for _, task := range sink.BackgroundTasks() {
				if task.RowKey == tt.name {
					found = true
					assert.Equal(t, tt.want, task.Status)
				}
			}
			require.True(t, found)
		})
	}
}

func TestReasonixRecoversTruncatedToolResults(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("REASONIX_HOME", dir)
	installFakeReasonixCLI(t, filepath.Join(t.TempDir(), "args.txt"))
	full := strings.Repeat("reader result line\n", 1000)
	stored, err := json.Marshal(map[string]any{
		"role": "tool", "id": "native-result", "tool_call_id": "read-call", "name": "read_file",
		"tool_run_state": "completed", "content": full,
	})
	require.NoError(t, err)
	agenttest.WriteFixtureFile(t, filepath.Join(dir, "sessions", "reasonix-new.jsonl"), string(stored)+"\n")
	sink := &agenttest.Sink{}
	provider, err := Start(t.Context(), agent.Options{
		AgentID: "reasonix-new", WorkingDir: t.TempDir(), Shell: testutil.TestShell(),
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_REASONIX,
	}, agent.NewProviderServices(sink))
	require.NoError(t, err)
	a := provider.(*Agent)
	t.Cleanup(func() {
		a.Stop()
		_ = a.Wait()
	})
	original, err := json.Marshal(map[string]any{
		"sessionUpdate": "tool_call_update", "toolCallId": "read-call", "status": "completed",
		"content": []any{map[string]any{"type": "content", "content": map[string]any{
			"type": "text", "text": full[:8000] + "\n…(11000 more chars truncated)",
		}}},
	})
	require.NoError(t, err)
	require.NoError(t, a.Sink().PersistMessage(leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT, agent.MessageContent{Original: original}, agent.SpanInfo{SpanID: "read-call", Closing: true}))
	require.NoError(t, a.Sink().PersistTurnEnd(agent.MessageContent{Original: []byte(`{"stopReason":"end_turn"}`), Completion: agent.MessageCompletionComplete}, agent.SpanInfo{}))
	var result *agenttest.Message
	for _, message := range sink.Messages() {
		if message.SpanID == "read-call" {
			result = &message
			break
		}
	}
	require.NotNil(t, result)
	assert.Equal(t, original, result.Content)
	assert.Equal(t, 1000, strings.Count(string(result.SupplementalContent), "reader result line"))
}

func TestStartReasonix_DefaultsModelFlagWhenUnset(t *testing.T) {
	// Clear the env override so the catalog default (deepseek-flash) applies.
	t.Setenv("LEAPMUX_REASONIX_DEFAULT_MODEL", "")
	argsFile := filepath.Join(t.TempDir(), "args.txt")
	installFakeReasonixCLI(t, argsFile)

	provider, err := Start(context.Background(), agent.Options{
		AgentID:       "reasonix-default",
		WorkingDir:    t.TempDir(),
		Shell:         testutil.TestShell(),
		LoginShell:    false,
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_REASONIX,
	}, agent.NewProviderServices(&agenttest.Sink{}))
	require.NoError(t, err)

	agent := provider.(*Agent)
	t.Cleanup(func() {
		agent.Stop()
		_ = agent.Wait()
	})

	// An unset model is pinned to the provider default and always passed as
	// --model, so LeapMux controls the model rather than reasonix.toml's
	// default_model, and the stored model is never empty.
	assert.Equal(t, "deepseek-flash", agent.ModelForTest())
	recorded, err := os.ReadFile(argsFile)
	require.NoError(t, err)
	assert.Equal(t, "acp --model deepseek-flash", strings.TrimSpace(string(recorded)))
}

func TestStartReasonix_LoadSessionUsesResumeID(t *testing.T) {
	argsFile := filepath.Join(t.TempDir(), "args.txt")
	installFakeReasonixCLI(t, argsFile)

	provider, err := Start(context.Background(), agent.Options{
		AgentID:       "reasonix-load",
		Options:       map[string]string{agent.OptionIDModel: "deepseek-pro"},
		WorkingDir:    t.TempDir(),
		Session:       agent.ResumeSession("reasonix-resume"),
		Shell:         testutil.TestShell(),
		LoginShell:    false,
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_REASONIX,
	}, agent.NewProviderServices(&agenttest.Sink{}))
	require.NoError(t, err)

	agent := provider.(*Agent)
	t.Cleanup(func() {
		agent.Stop()
		_ = agent.Wait()
	})

	// session/load returns no sessionId, so the handshake keeps the resume id.
	assert.Equal(t, "reasonix-resume", agent.SessionIDForTest())
	assert.Equal(t, "deepseek-pro", agent.ModelForTest())
}

func TestReasonixCancelSessionSendsACPMethod(t *testing.T) {
	agent, requests := newReasonixAgentForRPC(t)

	require.NoError(t, agent.CancelSessionForTest())
	testutil.AssertEventually(t, func() bool {
		recorded := requests()
		return len(recorded) == 1 && recorded[0].Method == acp.MethodSessionCancel
	}, "expected session/cancel notification to be recorded")
}

func TestReasonixAvailableOptionGroupsIsNil(t *testing.T) {
	agent := &Agent{}
	assert.Nil(t, agent.OptionGroups())
}

func TestReasonixAppliesConfigOptionModelUpdate(t *testing.T) {
	a, _ := newReasonixAgentForRPC(t)
	a.SetSinkForTest(agent.NewProviderServices(&agenttest.Sink{}))
	a.SetModelForTest("deepseek-flash")
	a.HandleConfigOptionUpdateForTest(json.RawMessage(
		`{"configOptions":[{"id":"model","currentValue":"deepseek-pro","options":[{"value":"deepseek-flash"},{"value":"deepseek-pro"}]}]}`,
	))
	assert.Equal(t, "deepseek-pro", a.ModelForTest())
}

func TestReasonixModelCatalog(t *testing.T) {
	// The static catalog mirrors Reasonix's built-in provider entries; the id is
	// the bare provider-entry name its `--model` flag accepts.
	ids := make([]string, 0, len(reasonixAvailableModels))
	defaults := 0
	for _, m := range reasonixAvailableModels {
		ids = append(ids, m.GetId())
		if m.IsDefault {
			defaults++
		}
	}
	assert.Equal(t, []string{"deepseek-flash", "deepseek-pro", "mimo-pro", "mimo-flash"}, ids)
	assert.Equal(t, 1, defaults, "exactly one model is the default")
	assert.True(t, reasonixAvailableModels[0].IsDefault, "deepseek-flash is the default")
}

func TestDefaultModel_ReasonixDefaultsToDeepseekFlash(t *testing.T) {
	t.Setenv("LEAPMUX_REASONIX_DEFAULT_MODEL", "")
	assert.Equal(t, "deepseek-flash", Registration().DefaultModel())
}

func TestDefaultModel_ReasonixUsesEnvOverride(t *testing.T) {
	t.Setenv("LEAPMUX_REASONIX_DEFAULT_MODEL", "deepseek-pro")
	assert.Equal(t, "deepseek-pro", Registration().DefaultModel())
}

func TestStartReasonixCancelsBeforeReleasingPendingPermission(t *testing.T) {
	installFakeReasonixCLI(t, filepath.Join(t.TempDir(), "args.txt"))
	sink := &agenttest.ControlSink{}
	provider, err := Start(t.Context(), agent.Options{
		AgentID: "reasonix-cancel-order", WorkingDir: t.TempDir(), Shell: testutil.TestShell(),
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_REASONIX,
	}, agent.NewProviderServices(sink))
	require.NoError(t, err)
	a := provider.(*Agent)
	t.Cleanup(func() { a.Stop(); _ = a.Wait() })
	original := a.StdinForTest()
	stdin := &agenttest.Stdin{}
	a.SetStdinForTest(stdin)
	defer a.SetStdinForTest(original)
	a.SetPromptActiveForTest(true)
	a.HandleOutput([]byte(`{"jsonrpc":"2.0","id":77,"method":"session/request_permission","params":{"sessionId":"reasonix-new","toolCall":{"toolCallId":"native-call","title":"Run the command","kind":"execute"},"options":[{"optionId":"allow","name":"Allow","kind":"allow_once"},{"optionId":"deny","name":"Deny","kind":"reject_once"}]}}`))
	require.Len(t, sink.PublishedControls(), 1)
	require.NoError(t, a.Interrupt(agent.StopContext{}))
	require.NoError(t, a.SendNotification("test/barrier", nil))
	cancelAt, replyAt := -1, -1
	for index, raw := range strings.Split(strings.TrimSpace(stdin.String()), "\n") {
		var frame struct {
			Method string `json:"method"`
			ID     int    `json:"id"`
		}
		require.NoError(t, json.Unmarshal([]byte(raw), &frame))
		if frame.Method == acp.MethodSessionCancel {
			cancelAt = index
		}
		if frame.Method == "" && frame.ID == 77 {
			replyAt = index
		}
	}
	require.NotEqual(t, -1, cancelAt)
	require.NotEqual(t, -1, replyAt)
	assert.Less(t, cancelAt, replyAt, "the native model must be canceled before its permission wait resumes")
}
