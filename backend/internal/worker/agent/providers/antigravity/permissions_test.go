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
		configFails   bool
		appDataDir    string
		useAbsDir     bool
		noHomeDir     bool
		offered       bool
		refusesAuto   bool
		refusesDelete bool
		wantError     string
		wantSentinel  error
		methods       []string
	}{
		{name: "server configuration fails", configFails: true, wantError: "read the Antigravity server configuration"},
		{name: "sandbox unavailable", appDataDir: "antigravity-cli", wantError: "no terminal sandbox", wantSentinel: agent.ErrPermissionPresetUnavailable},
		{name: "empty settings directory", sandbox: true, appDataDir: "", wantError: "did not report its settings directory", wantSentinel: agent.ErrPermissionPresetUnavailable},
		{name: "whitespace settings directory", sandbox: true, appDataDir: " ", wantError: "did not report its settings directory", wantSentinel: agent.ErrPermissionPresetUnavailable},
		{name: "invalid relative settings directory", sandbox: true, appDataDir: "../outside", wantError: "invalid settings directory", wantSentinel: agent.ErrPermissionPresetUnavailable},
		{name: "dot settings directory", sandbox: true, appDataDir: ".", wantError: "invalid settings directory", wantSentinel: agent.ErrPermissionPresetUnavailable},
		{name: "relative settings directory without home dir", sandbox: true, appDataDir: "antigravity-cli", noHomeDir: true, wantError: "home directory is unavailable", wantSentinel: agent.ErrPermissionPresetUnavailable},
		{name: "account does not offer Auto", sandbox: true, appDataDir: "antigravity-cli", wantError: "account does not offer Auto", wantSentinel: agent.ErrPermissionPresetUnavailable, methods: []string{"session/new", "session/close", "DeleteCascadeTrajectory"}},
		{name: "account refuses Auto", sandbox: true, appDataDir: "antigravity-cli", offered: true, refusesAuto: true, wantError: "Auto is unavailable", wantSentinel: agent.ErrPermissionPresetUnavailable, methods: []string{"session/new", "session/set_mode", "session/close", "DeleteCascadeTrajectory"}},
		{name: "cleanup fails", sandbox: true, appDataDir: "antigravity-cli", offered: true, refusesDelete: true, wantError: "retire the Antigravity permission capability session", methods: []string{"session/new", "session/set_mode", "session/close", "DeleteCascadeTrajectory"}},
		{name: "confirmed with relative appDataDir", sandbox: true, appDataDir: "antigravity-cli", offered: true, methods: []string{"session/new", "session/set_mode", "session/close", "DeleteCascadeTrajectory"}},
		{name: "confirmed with absolute appDataDir", sandbox: true, useAbsDir: true, offered: true, methods: []string{"session/new", "session/set_mode", "session/close", "DeleteCascadeTrajectory"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, _ := testAgent(t)
			homeDir := t.TempDir()
			if !tc.noHomeDir {
				a.homeDir = homeDir
			}
			appDataDir := tc.appDataDir
			wantPath := filepath.Join(homeDir, ".gemini", appDataDir, "settings.json")
			if tc.useAbsDir {
				appDataDir = t.TempDir()
				wantPath = filepath.Join(appDataDir, "settings.json")
			}
			calls := make(chan string, 10)
			a.rpc = testAntigravityRPC(t, func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case languageServerService + "GetServerConfiguration":
					if tc.configFails {
						http.Error(w, "config failed", http.StatusInternalServerError)
						return
					}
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
			a.SetStdinForTest(agenttest.NopStdin(agenttest.WriterFunc(func(data []byte) (int, error) {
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
			caps := a.discoverCapabilities(t.Context())
			path, err := caps.path, caps.err
			if tc.wantError == "" {
				require.NoError(t, err)
				assert.Equal(t, wantPath, path)
			} else {
				require.ErrorContains(t, err, tc.wantError)
				if tc.wantSentinel != nil {
					assert.ErrorIs(t, err, tc.wantSentinel)
				} else {
					assert.NotErrorIs(t, err, agent.ErrPermissionPresetUnavailable)
				}
				assert.Empty(t, path)
			}
			for _, want := range tc.methods {
				assert.Equal(t, want, receiveTestValue(t, calls))
			}
			assert.Empty(t, calls)
		})
	}
}

func TestResolveAutoSettingsPath(t *testing.T) {
	home := t.TempDir()
	absDir := t.TempDir()

	for _, tc := range []struct {
		name       string
		homeDir    string
		appDataDir string
		wantPath   string
		wantError  string
	}{
		{name: "trims surrounding whitespace around relative dir", homeDir: home, appDataDir: "  antigravity-cli  ", wantPath: filepath.Join(home, ".gemini", "antigravity-cli", "settings.json")},
		{name: "cleans trailing separator on relative dir", homeDir: home, appDataDir: "antigravity-cli/", wantPath: filepath.Join(home, ".gemini", "antigravity-cli", "settings.json")},
		{name: "accepts nested relative dir", homeDir: home, appDataDir: filepath.Join("nested", "antigravity-cli"), wantPath: filepath.Join(home, ".gemini", "nested", "antigravity-cli", "settings.json")},
		{name: "accepts absolute dir even without home dir", homeDir: "", appDataDir: absDir, wantPath: filepath.Join(absDir, "settings.json")},
		{name: "rejects relative home dir for relative appDataDir", homeDir: "relative-home", appDataDir: "antigravity-cli", wantError: "home directory is unavailable"},
		{name: "rejects nested parent traversal", homeDir: home, appDataDir: filepath.Join("nested", "..", "..", "outside"), wantError: "invalid settings directory"},
		{name: "rejects dot with trailing separator", homeDir: home, appDataDir: "./", wantError: "invalid settings directory"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := resolveAutoSettingsPath(tc.homeDir, tc.appDataDir)
			if tc.wantError == "" {
				require.NoError(t, err)
				assert.Equal(t, tc.wantPath, got)
			} else {
				require.ErrorContains(t, err, tc.wantError)
				assert.ErrorIs(t, err, agent.ErrPermissionPresetUnavailable)
				assert.Empty(t, got)
			}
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
	assert.Error(t, registry.ValidateLaunchOptions(registration.Provider, optionmap.Map{agent.OptionIDPermissionMode: "auot"}))
	assert.NoError(t, registry.ValidateLaunchOptions(registration.Provider, optionmap.Map{agent.OptionIDPermissionMode: contracts.AntigravityModeAuto}))
	assert.ErrorIs(t, agent.ValidatePermissionPresetSelection(preset, registry.StaticOptionGroups(registration.Provider)), agent.ErrPermissionPresetUnavailable)
	assert.ErrorIs(t, agent.ValidatePermissionPresetSelection(preset, a.OptionGroups()), agent.ErrPermissionPresetUnavailable)
	assert.Equal(t, contracts.AntigravityModeDefault, a.UpdateSettings(preset.GetOptions()).ConfirmedOptions()[agent.OptionIDPermissionMode])

	settingsPath := filepath.Join(t.TempDir(), "settings.json")
	contents := []byte(`{"permissions":{"allow":["command(git)"],"ask":["command(printf)"],"deny":["write_file(/private)" ]}}`)
	require.NoError(t, os.WriteFile(settingsPath, contents, 0o600))
	a.autoSettingsPath = settingsPath
	require.NoError(t, agent.ValidatePermissionPresetSelection(preset, a.OptionGroups()))
	result := a.UpdateSettings(preset.GetOptions())
	assert.Equal(t, contracts.AntigravityModeAuto, result.ConfirmedOptions()[agent.OptionIDPermissionMode])
	auto, err := readAutoPermissionSettings(settingsPath)
	require.NoError(t, err)
	config, _, err := a.cascadeConfigLocked(auto)
	require.NoError(t, err)
	toolConfig := config["plannerConfig"].(map[string]any)["toolConfig"].(map[string]any)
	assert.Equal(t, map[string]any{
		"enableTerminalSandbox": true,
		"autoCommandConfig":     map[string]any{"autoExecutionPolicy": "CASCADE_COMMANDS_AUTO_EXECUTION_AUTO"},
	}, toolConfig["runCommand"])
	permissionConfig := toolConfig["permissionConfig"].(map[string]any)
	assert.Equal(t, map[string]any{"enforceWorkspaceValidation": true, "enforceOutsideWorkspaceFileReview": true}, permissionConfig["enterpriseConfig"])
	assert.Equal(t, map[string]any{
		"allow": []string{"read_file(" + a.workspaces[0] + ")", "write_file(" + a.workspaces[0] + ")", "command(git)"},
		"ask":   []string{"command(printf)"},
		"deny":  []string{"write_file(/private)"},
	}, permissionConfig["effectiveGrants"])
	assert.False(t, toolConfig["autoAllowAllInteractions"].(bool))

	for _, mode := range []string{contracts.AntigravityModeAcceptEdits, contracts.AntigravityModePlan, contracts.AntigravityModeBypass, contracts.AntigravityModeDefault} {
		assert.Equal(t, mode, a.UpdateSettings(optionmap.Map{agent.OptionIDPermissionMode: mode}).ConfirmedOptions()[agent.OptionIDPermissionMode])
		config, _, err := a.cascadeConfigLocked(nil)
		require.NoError(t, err)
		assert.Equal(t, cascadeConfigForToken("MODEL_TEST", a.workspaces, nil), config)
	}

	require.NoError(t, os.WriteFile(settingsPath, []byte(`{"toolPermission":"strict"}`), 0o600))
	assert.Equal(t, contracts.AntigravityModeDefault, a.UpdateSettings(preset.GetOptions()).ConfirmedOptions()[agent.OptionIDPermissionMode])
	group := optionids.GroupByID(a.OptionGroups(), agent.OptionIDPermissionMode)
	require.NotNil(t, group)
	assert.Equal(t, contracts.AntigravityModeDefault, group.GetCurrentValue())
	assert.ErrorIs(t, agent.ValidatePermissionPresetSelection(preset, a.OptionGroups()), agent.ErrPermissionPresetUnavailable)
	require.NoError(t, os.WriteFile(settingsPath, contents, 0o600))
	require.NoError(t, agent.ValidatePermissionPresetSelection(preset, a.OptionGroups()), "the repaired policy restores Auto on the same process")
	assert.Equal(t, contracts.AntigravityModeAuto, a.UpdateSettings(preset.GetOptions()).ConfirmedOptions().Get(agent.OptionIDPermissionMode))
}

func TestAntigravityEachAutoInputUsesCurrentPermissionRules(t *testing.T) {
	a, _, requests := rpcTestAgent(t)
	path := filepath.Join(t.TempDir(), "settings.json")
	require.NoError(t, os.WriteFile(path, []byte(`{"permissions":{"allow":["command(printf)"]}}`), 0o600))
	a.autoSettingsPath = path
	mode := optionmap.Map{agent.OptionIDPermissionMode: contracts.AntigravityModeAuto}
	require.Equal(t, contracts.AntigravityModeAuto, a.UpdateSettings(mode).ConfirmedOptions().Get(agent.OptionIDPermissionMode))

	readRules := func() map[string]any {
		messages := requests("SendUserCascadeMessage")
		tools := messages[len(messages)-1]["cascadeConfig"].(map[string]any)["plannerConfig"].(map[string]any)["toolConfig"].(map[string]any)
		return tools["permissionConfig"].(map[string]any)["effectiveGrants"].(map[string]any)
	}
	require.NoError(t, agenttest.SendInput(a, "first prompt", nil))
	assert.Contains(t, readRules()["allow"], "command(printf)")
	feedUpdate(t, a, agentStateUpdate{Status: cascadeStatusRunning})
	feedUpdate(t, a, agentStateUpdate{Status: cascadeStatusIdle, FullyIdle: true})
	require.NoError(t, os.WriteFile(path, []byte(`{"permissions":{"deny":["command(printf)"]}}`), 0o600))
	require.NoError(t, agenttest.SendInput(a, "second prompt", nil))
	assert.NotContains(t, readRules()["allow"], "command(printf)")
	assert.Equal(t, []any{"command(printf)"}, readRules()["deny"])

	feedUpdate(t, a, agentStateUpdate{Status: cascadeStatusRunning})
	feedUpdate(t, a, agentStateUpdate{Status: cascadeStatusIdle, FullyIdle: true})
	require.NoError(t, os.WriteFile(path, []byte("{"), 0o600))
	assert.ErrorContains(t, agenttest.SendInput(a, "invalid policy", nil), "permission settings")
	assert.Len(t, requests("SendUserCascadeMessage"), 2, "invalid policy must not send an input under previous grants")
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
