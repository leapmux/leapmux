package antigravity

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/leapmux/leapmux/generated/contracts"
	"github.com/leapmux/leapmux/internal/util/optionids"
	"github.com/leapmux/leapmux/internal/util/optionmap"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAntigravityDiscoversAutoForAnEligibleAccountAndSandbox(t *testing.T) {
	for _, tc := range []struct {
		name          string
		sandbox       bool
		offered       bool
		refusesAuto   bool
		refusesDelete bool
		wantError     string
		methods       []string
	}{
		{name: "sandbox unavailable", wantError: "no terminal sandbox"},
		{name: "account does not offer Auto", sandbox: true, wantError: "account does not offer Auto", methods: []string{"session/new", "session/close", "DeleteCascadeTrajectory"}},
		{name: "account refuses Auto", sandbox: true, offered: true, refusesAuto: true, wantError: "Auto is unavailable", methods: []string{"session/new", "session/set_mode", "session/close", "DeleteCascadeTrajectory"}},
		{name: "cleanup fails", sandbox: true, offered: true, refusesDelete: true, wantError: "retire the Antigravity permission capability session", methods: []string{"session/new", "session/set_mode", "session/close", "DeleteCascadeTrajectory"}},
		{name: "confirmed", sandbox: true, offered: true, methods: []string{"session/new", "session/set_mode", "session/close", "DeleteCascadeTrajectory"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, _ := testAgent(t)
			appDataDir := t.TempDir()
			calls := make(chan string, 10)
			a.rpc = testAntigravityRPC(t, func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case languageServerService + "GetServerConfiguration":
					_, _ = fmt.Fprintf(w, `{"config":{"sandboxAvailable":%t,"appDataDir":%q}}`, tc.sandbox, appDataDir)
				case languageServerService + "DeleteCascadeTrajectory":
					var request map[string]string
					assert.NoError(t, json.NewDecoder(r.Body).Decode(&request))
					assert.Equal(t, map[string]string{"cascadeId": "capability-session"}, request)
					calls <- "DeleteCascadeTrajectory"
					if tc.refusesDelete {
						http.Error(w, "delete refused", http.StatusInternalServerError)
						return
					}
					_, _ = w.Write([]byte(`{}`))
				default:
					t.Errorf("unexpected native RPC %s", r.URL.Path)
					http.NotFound(w, r)
				}
			})
			a.SetStdinForTest(agenttest.NopStdin(antigravityACPTestWriter(func(data []byte) (int, error) {
				var request struct {
					ID     int64          `json:"id"`
					Method string         `json:"method"`
					Params map[string]any `json:"params"`
				}
				if err := json.Unmarshal(data, &request); err != nil {
					return 0, err
				}
				calls <- request.Method
				response := agenttest.RPCReply{Result: json.RawMessage(`{}`)}
				switch request.Method {
				case "session/new":
					assert.Equal(t, a.workingDir, request.Params["cwd"])
					assert.Equal(t, []any{}, request.Params["mcpServers"])
					modes := `[{"id":"default"}]`
					if tc.offered {
						modes = `[{"id":"default"},{"id":"auto"}]`
					}
					response.Result = fmt.Appendf(nil, `{"sessionId":"capability-session","modes":{"availableModes":%s}}`, modes)
				case "session/set_mode":
					assert.Equal(t, map[string]any{"sessionId": "capability-session", "modeId": "auto"}, request.Params)
					if tc.refusesAuto {
						response.Error = json.RawMessage(`{"code":-32602,"message":"Auto is unavailable"}`)
					}
				case "session/close":
					assert.Equal(t, map[string]any{"sessionId": "capability-session"}, request.Params)
				default:
					return 0, fmt.Errorf("unexpected ACP request %s", request.Method)
				}
				if !a.Deliver(request.ID, agenttest.JSONRPCResponse(request.ID, response)) {
					return 0, fmt.Errorf("no request waits for the ACP reply to %s", request.Method)
				}
				return len(data), nil
			})))
			settings, err := a.discoverAutoPermissions(t.Context())
			if tc.wantError == "" {
				require.NoError(t, err)
				require.NotNil(t, settings)
				assert.Equal(t, filepath.Join(appDataDir, "settings.json"), settings.path)
			} else {
				require.ErrorContains(t, err, tc.wantError)
				assert.Nil(t, settings)
			}
			for _, want := range tc.methods {
				assert.Equal(t, want, receiveTestValue(t, calls))
			}
			assert.Empty(t, calls)
		})
	}
}

func TestAntigravitySmartPresetUsesAutoOnlyAfterLiveConfirmation(t *testing.T) {
	a, _ := testAgent(t)
	registration := Registration()
	registry, err := agent.NewRegistry(registration)
	require.NoError(t, err)
	preset := registry.PreferredPermissionPreset(registration.Provider, agent.PermissionPresetSmart, nil)
	require.NotNil(t, preset)
	assert.Equal(t, map[string]string{agent.OptionIDPermissionMode: contracts.AntigravityModeAuto}, preset.GetOptions())
	assert.ErrorIs(t, agent.ValidatePermissionPresetSelection(preset, registry.StaticOptionGroups(registration.Provider)), agent.ErrPermissionPresetUnavailable)
	assert.ErrorIs(t, agent.ValidatePermissionPresetSelection(preset, a.OptionGroups()), agent.ErrPermissionPresetUnavailable)
	assert.Equal(t, contracts.AntigravityModeDefault, a.UpdateSettings(preset.GetOptions()).ConfirmedOptions()[agent.OptionIDPermissionMode])

	settingsPath := filepath.Join(t.TempDir(), "settings.json")
	contents := []byte(`{"permissions":{"allow":["command(git)"],"ask":["command(printf)"],"deny":["write_file(/private)" ]}}`)
	require.NoError(t, os.WriteFile(settingsPath, contents, 0o600))
	a.autoPermissions, err = readAutoPermissionSettings(settingsPath)
	require.NoError(t, err)
	require.NoError(t, agent.ValidatePermissionPresetSelection(preset, a.OptionGroups()))
	result := a.UpdateSettings(preset.GetOptions())
	assert.Equal(t, contracts.AntigravityModeAuto, result.ConfirmedOptions()[agent.OptionIDPermissionMode])
	config, err := a.cascadeConfigLocked()
	require.NoError(t, err)
	toolConfig := config["plannerConfig"].(map[string]any)["toolConfig"].(map[string]any)
	assert.Equal(t, map[string]any{
		"enableTerminalSandbox": true,
		"autoCommandConfig":     map[string]any{"autoExecutionPolicy": "CASCADE_COMMANDS_AUTO_EXECUTION_AUTO"},
	}, toolConfig["runCommand"])
	permissionConfig := toolConfig["permissionConfig"].(map[string]any)
	assert.Equal(t, map[string]any{"enforceWorkspaceValidation": true, "enforceOutsideWorkspaceFileReview": true}, permissionConfig["enterpriseConfig"])
	assert.Equal(t, map[string]any{
		"allow": []string{"read_file(" + a.workspace + ")", "write_file(" + a.workspace + ")", "command(git)"},
		"ask":   []string{"command(printf)"},
		"deny":  []string{"write_file(/private)"},
	}, permissionConfig["effectiveGrants"])
	assert.False(t, toolConfig["autoAllowAllInteractions"].(bool))

	for _, mode := range []string{contracts.AntigravityModeAcceptEdits, contracts.AntigravityModePlan, contracts.AntigravityModeBypass, contracts.AntigravityModeDefault} {
		assert.Equal(t, mode, a.UpdateSettings(optionmap.Map{agent.OptionIDPermissionMode: mode}).ConfirmedOptions()[agent.OptionIDPermissionMode])
		config, err := a.cascadeConfigLocked()
		require.NoError(t, err)
		assert.Equal(t, cascadeConfigForToken("MODEL_TEST", a.workspace, nil), config)
	}

	require.NoError(t, os.WriteFile(settingsPath, []byte(`{"toolPermission":"strict"}`), 0o600))
	assert.Equal(t, contracts.AntigravityModeDefault, a.UpdateSettings(preset.GetOptions()).ConfirmedOptions()[agent.OptionIDPermissionMode])
	group := optionids.GroupByID(a.OptionGroups(), agent.OptionIDPermissionMode)
	require.NotNil(t, group)
	assert.Equal(t, contracts.AntigravityModeDefault, group.GetCurrentValue())
	assert.ErrorIs(t, agent.ValidatePermissionPresetSelection(preset, a.OptionGroups()), agent.ErrPermissionPresetUnavailable)
}

func TestAntigravityAutoSettingsRefuseInvalidFilesAndGlobalOverrides(t *testing.T) {
	for _, contents := range []string{`null`, `{`, `{"permissions":{"deny":"command(*)"}}`, `{"toolPermission":"strict"}`, `{"toolPermission":"always-proceed"}`} {
		path := filepath.Join(t.TempDir(), "settings.json")
		require.NoError(t, os.WriteFile(path, []byte(contents), 0o600))
		settings, err := readAutoPermissionSettings(path)
		assert.Error(t, err, contents)
		assert.Nil(t, settings, contents)
	}
}
