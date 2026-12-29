package cmd

import (
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/util/optionids"
	"github.com/leapmux/leapmux/internal/worker/controlenv"
)

// presetWorker is a fake Worker with one Claude agent, the caller's own tab.
// It publishes Claude's two presets, and it records each OpenAgent and
// UpdateAgentSettings request. mu guards every field.
type presetWorker struct {
	mu    sync.Mutex
	opens []*leapmuxv1.OpenAgentRequest
	sets  []*leapmuxv1.UpdateAgentSettingsRequest
	// settlements answers each UpdateAgentSettings request.
}

const (
	presetAutoMode   = "auto"
	presetBypassMode = "bypassPermissions"
	smartPreset      = leapmuxv1.PermissionPresetKind_PERMISSION_PRESET_KIND_SMART
	bypassPreset     = leapmuxv1.PermissionPresetKind_PERMISSION_PRESET_KIND_BYPASS
	presetWorkerID   = "worker-A"
)

// presetSourceInfo is the caller's own agent: a Claude agent in Default
// mode, whose provider offers Smart and Bypass.
func presetSourceInfo(id string) *leapmuxv1.AgentInfo {
	return &leapmuxv1.AgentInfo{
		Id: id, Title: "Source", WorkerId: presetWorkerID, WorkingDir: "/repo",
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		OptionGroups: []*leapmuxv1.AvailableOptionGroup{
			{Id: optionids.Model, CurrentValue: "opus"},
			{Id: optionids.PermissionMode, CurrentValue: "default"},
		},
		PermissionPresets: []*leapmuxv1.PermissionPreset{
			{Kind: leapmuxv1.PermissionPresetKind_PERMISSION_PRESET_KIND_SMART, Options: map[string]string{optionids.PermissionMode: presetAutoMode}},
			{Kind: leapmuxv1.PermissionPresetKind_PERMISSION_PRESET_KIND_BYPASS, Options: map[string]string{optionids.PermissionMode: presetBypassMode}},
		},
	}
}

// startPresetIPC serves the caller's own agent selfID through a fake Hub and
// the presetWorker, and makes selfID the calling tab.
func startPresetIPC(t *testing.T, selfID string, settingsResponse *leapmuxv1.UpdateAgentSettingsResponse) *presetWorker {
	t.Helper()
	w := &presetWorker{}
	if settingsResponse == nil {
		settingsResponse = &leapmuxv1.UpdateAgentSettingsResponse{}
	}
	tab := &leapmuxv1.WorkspaceTab{
		Tab:         &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: selfID},
		WorkspaceId: "ws-1", TileId: "tile-1", WorkerId: presetWorkerID,
	}
	startPhase3BIPC(t,
		func(method string, _ []byte) (proto.Message, error) {
			switch method {
			case leapmuxv1connect.WorkspaceServiceLocateTabProcedure:
				return &leapmuxv1.LocateTabResponse{Tab: tab}, nil
			case leapmuxv1connect.WorkspaceServiceGetWorkspaceProcedure:
				return &leapmuxv1.GetWorkspaceResponse{Workspace: &leapmuxv1.Workspace{Id: "ws-1"}}, nil
			case leapmuxv1connect.WorkspaceServiceLocateTileProcedure:
				return &leapmuxv1.LocateTileResponse{WorkspaceId: "ws-1"}, nil
			case leapmuxv1connect.WorkerManagementServiceGetWorkerProcedure:
				return &leapmuxv1.GetWorkerResponse{Worker: &leapmuxv1.Worker{Id: presetWorkerID, Online: true}}, nil
			default:
				return &leapmuxv1.ListTabsResponse{Tabs: []*leapmuxv1.WorkspaceTab{tab}}, nil
			}
		},
		func(method string, body []byte) (proto.Message, error) {
			switch method {
			case leapmuxv1connect.WorkerAgentServiceListAvailableProvidersProcedure:
				return &leapmuxv1.ListAvailableProvidersResponse{Providers: []*leapmuxv1.AvailableAgentProvider{
					{Provider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE, PermissionPresets: []*leapmuxv1.PermissionPreset{
						{Kind: smartPreset, Options: map[string]string{optionids.PermissionMode: presetAutoMode}},
						{Kind: bypassPreset, Options: map[string]string{optionids.PermissionMode: presetBypassMode}},
					}},
					{Provider: leapmuxv1.AgentProvider_AGENT_PROVIDER_OPENCODE},
				}}, nil
			case leapmuxv1connect.WorkerAgentServiceListAgentsProcedure:
				return &leapmuxv1.ListAgentsResponse{Agents: []*leapmuxv1.AgentInfo{presetSourceInfo(selfID)}}, nil
			case leapmuxv1connect.WorkerAgentServiceOpenAgentProcedure:
				var req leapmuxv1.OpenAgentRequest
				if err := proto.Unmarshal(body, &req); err != nil {
					return nil, err
				}
				w.mu.Lock()
				w.opens = append(w.opens, &req)
				w.mu.Unlock()
				return &leapmuxv1.OpenAgentResponse{
					Agent: &leapmuxv1.AgentInfo{Id: req.GetCreation().GetTabId(), WorkerId: presetWorkerID, Title: req.GetTitle()},
					Publication: &leapmuxv1.PublishedTab{
						Tab:         &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: req.GetCreation().GetTabId()},
						WorkspaceId: req.GetCreation().GetPlacement().GetWorkspaceId(),
						TileId:      req.GetCreation().GetPlacement().GetTileId(),
						Position:    "hub-rank",
					},
				}, nil
			case leapmuxv1connect.WorkerAgentServiceUpdateAgentSettingsProcedure:
				var req leapmuxv1.UpdateAgentSettingsRequest
				if err := proto.Unmarshal(body, &req); err != nil {
					return nil, err
				}
				w.mu.Lock()
				defer w.mu.Unlock()
				w.sets = append(w.sets, &req)
				return settingsResponse, nil
			default:
				return nil, assert.AnError
			}
		},
	)
	t.Setenv(controlenv.TabIDVariable, selfID)
	t.Setenv(controlenv.TabTypeVariable, "agent")
	t.Setenv(controlenv.WorkerIDVariable, presetWorkerID)
	return w
}

func (w *presetWorker) lastOpen(t *testing.T) *leapmuxv1.OpenAgentRequest {
	t.Helper()
	w.mu.Lock()
	defer w.mu.Unlock()
	require.NotEmpty(t, w.opens, "the command sent no OpenAgent request")
	return w.opens[len(w.opens)-1]
}

func (w *presetWorker) lastSet(t *testing.T) *leapmuxv1.UpdateAgentSettingsRequest {
	t.Helper()
	w.mu.Lock()
	defer w.mu.Unlock()
	require.NotEmpty(t, w.sets, "the command sent no UpdateAgentSettings request")
	return w.sets[len(w.sets)-1]
}

func confirmedSettlement(value string) *leapmuxv1.AgentOptionSettlement {
	return &leapmuxv1.AgentOptionSettlement{State: leapmuxv1.AgentOptionSettlementState_AGENT_OPTION_SETTLEMENT_STATE_CONFIRMED, Value: &value}
}

func TestAgentOpen_PermissionsSendsThePresetToTheWorker(t *testing.T) {
	w := startPresetIPC(t, fullTestID("self-ag"), nil)

	runControl(t, "agent", "open", "--provider", "claude", "--permissions", "bypass", "--no-focus").Data(t)

	req := w.lastOpen(t)
	assert.Equal(t, leapmuxv1.PermissionPresetKind_PERMISSION_PRESET_KIND_BYPASS, req.GetLaunch().GetPermissionPreset())
	assert.NotContains(t, req.GetLaunch().GetOptions(), optionids.PermissionMode, "the Worker, not the CLI, states what the preset sets")
}

func TestAgentOpen_WithoutPermissionsSendsNoPreset(t *testing.T) {
	w := startPresetIPC(t, fullTestID("self-ag"), nil)

	runControl(t, "agent", "open", "--provider", "claude", "--permission-mode", "plan", "--no-focus").Data(t)

	req := w.lastOpen(t)
	assert.Equal(t, leapmuxv1.PermissionPresetKind_PERMISSION_PRESET_KIND_UNSPECIFIED, req.GetLaunch().GetPermissionPreset())
	assert.Equal(t, "plan", req.GetLaunch().GetOptions()[optionids.PermissionMode])
}

func TestAgentOpen_DefaultPermissionsFlag(t *testing.T) {
	w := startPresetIPC(t, fullTestID("self-ag"), nil)

	runControl(t, "agent", "open", "--provider", "claude", "--permissions", "default", "--no-focus").Data(t)

	req := w.lastOpen(t)
	assert.True(t, req.GetLaunch().GetDefaultPermissions())
	assert.Zero(t, req.GetLaunch().GetPermissionPreset())
	assert.NotContains(t, req.GetLaunch().GetOptions(), optionids.PermissionMode)
}

func TestAgentProviders_ListsPresetsBeforeOpeningATab(t *testing.T) {
	startPresetIPC(t, fullTestID("self-ag"), nil)

	t.Setenv(controlenv.TabIDVariable, "")
	t.Setenv(controlenv.TabTypeVariable, "")
	data := runControl(t, "agent", "providers", "--worker", "self").Data(t)
	assert.Equal(t, presetWorkerID, data["worker_id"])
	rows := data["providers"].([]any)
	require.Len(t, rows, 2)
	claude := rows[0].(map[string]any)
	assert.Contains(t, claude["aliases"], "claude")
	assert.Equal(t, []any{"smart", "bypass"}, claude["permission_presets"])
	openCode := rows[1].(map[string]any)
	assert.Contains(t, openCode["aliases"], "opencode")
	assert.Equal(t, []any{}, openCode["permission_presets"])
}

// A fork clones the source's settings. The preset replaces the cloned value of
// each axis that it sets, so the clone does not contradict the preset.
func TestAgentFork_PermissionsReplacesTheClonedValuesOfThePreset(t *testing.T) {
	selfID := fullTestID("self-ag")
	w := startPresetIPC(t, selfID, nil)

	runControl(t, "agent", "fork", selfID, "--permissions", "smart", "--no-focus").Data(t)

	req := w.lastOpen(t)
	assert.Equal(t, leapmuxv1.PermissionPresetKind_PERMISSION_PRESET_KIND_SMART, req.GetLaunch().GetPermissionPreset())
	assert.NotContains(t, req.GetLaunch().GetOptions(), optionids.PermissionMode, "the source's Default mode yields to the preset")
	assert.Equal(t, "opus", req.GetLaunch().GetOptions()[optionids.Model], "an axis that the preset does not set keeps the source's value")
}

// An explicit flag for an axis of the preset stays, so the Worker can refuse
// the contradiction instead of the CLI choosing one of the two.
func TestAgentFork_PermissionsKeepsAnExplicitFlagForTheWorkerToJudge(t *testing.T) {
	selfID := fullTestID("self-ag")
	w := startPresetIPC(t, selfID, nil)

	runControl(t, "agent", "fork", selfID, "--permissions", "bypass", "--permission-mode", "plan", "--no-focus").Data(t)

	req := w.lastOpen(t)
	assert.Equal(t, leapmuxv1.PermissionPresetKind_PERMISSION_PRESET_KIND_BYPASS, req.GetLaunch().GetPermissionPreset())
	assert.Equal(t, "plan", req.GetLaunch().GetOptions()[optionids.PermissionMode])
}

func TestAgentFork_WithoutPermissionsClonesEveryValue(t *testing.T) {
	selfID := fullTestID("self-ag")
	w := startPresetIPC(t, selfID, nil)

	runControl(t, "agent", "fork", selfID, "--no-focus").Data(t)

	req := w.lastOpen(t)
	assert.Equal(t, leapmuxv1.PermissionPresetKind_PERMISSION_PRESET_KIND_UNSPECIFIED, req.GetLaunch().GetPermissionPreset())
	assert.Equal(t, "default", req.GetLaunch().GetOptions()[optionids.PermissionMode])
}

func TestAgentSet_PermissionsAloneReportsThePresetSettlement(t *testing.T) {
	selfID := fullTestID("self-ag")
	w := startPresetIPC(t, selfID, &leapmuxv1.UpdateAgentSettingsResponse{
		OptionSettlements: map[string]*leapmuxv1.AgentOptionSettlement{
			optionids.PermissionMode: confirmedSettlement(presetBypassMode),
		},
		PermissionPresetSettlement: leapmuxv1.PermissionPresetSettlement_PERMISSION_PRESET_SETTLEMENT_APPLIED,
	})

	data := runControl(t, "agent", "set", selfID, "--permissions", "bypass").Data(t)

	req := w.lastSet(t)
	assert.Equal(t, selfID, req.GetAgentId())
	assert.Equal(t, leapmuxv1.PermissionPresetKind_PERMISSION_PRESET_KIND_BYPASS, req.GetSettings().GetPermissionPreset())
	assert.Empty(t, req.GetSettings().GetOptions())
	assert.Equal(t, "applied", data["permission_preset_status"])
	assert.Equal(t, map[string]any{}, data["applied"])
}

func TestAgentSet_ReportsARefusedPresetAndAnAppliedExplicitOption(t *testing.T) {
	selfID := fullTestID("self-ag")
	w := startPresetIPC(t, selfID, &leapmuxv1.UpdateAgentSettingsResponse{
		OptionSettlements: map[string]*leapmuxv1.AgentOptionSettlement{
			optionids.Model:          confirmedSettlement("sonnet"),
			optionids.PermissionMode: confirmedSettlement("default"),
		},
		PermissionPresetSettlement: leapmuxv1.PermissionPresetSettlement_PERMISSION_PRESET_SETTLEMENT_NOT_APPLIED,
	})

	data := runControl(t, "agent", "set", selfID, "--permissions", "smart", "--model", "sonnet").Data(t)

	req := w.lastSet(t)
	assert.Equal(t, leapmuxv1.PermissionPresetKind_PERMISSION_PRESET_KIND_SMART, req.GetSettings().GetPermissionPreset())
	assert.Equal(t, map[string]string{optionids.Model: "sonnet"}, req.GetSettings().GetOptions())
	assert.Equal(t, map[string]any{optionids.Model: "sonnet"}, data["applied"])
	assert.Equal(t, "not_applied", data["permission_preset_status"])
}

func TestAgentSet_WithoutPermissionsReportsOnlyTheRequestedAxes(t *testing.T) {
	selfID := fullTestID("self-ag")
	w := startPresetIPC(t, selfID, &leapmuxv1.UpdateAgentSettingsResponse{
		OptionSettlements: map[string]*leapmuxv1.AgentOptionSettlement{
			optionids.Model:  confirmedSettlement("sonnet"),
			optionids.Effort: confirmedSettlement("high"),
		},
	})

	data := runControl(t, "agent", "set", selfID, "--model", "sonnet").Data(t)

	assert.Equal(t, leapmuxv1.PermissionPresetKind_PERMISSION_PRESET_KIND_UNSPECIFIED, w.lastSet(t).GetSettings().GetPermissionPreset())
	assert.Equal(t, map[string]any{optionids.Model: "sonnet"}, data["applied"])
	assert.NotContains(t, data, "permission_preset_status")
}

func TestPermissionsFlag_RefusesAnInvalidValue(t *testing.T) {
	clearRemoteEnv(t)
	t.Setenv("LEAPMUX_CONTROL_CONFIG_DIR", t.TempDir())
	agID := fullTestID("ag-preset")
	for name, tc := range map[string]struct {
		args    []string
		message string
	}{
		"agent set with an unknown preset":            {[]string{"agent", "set", agID, "--permissions", "yolo"}, `--permissions is "yolo"; use smart or bypass`},
		"agent set with an empty preset":              {[]string{"agent", "set", agID, "--permissions", " "}, "--permissions is empty"},
		"agent set with a capitalized word":           {[]string{"agent", "set", agID, "--permissions", "Bypass"}, `--permissions is "Bypass"`},
		"agent open with an unknown preset":           {[]string{"agent", "open", "--permissions", "unspecified"}, `--permissions is "unspecified"`},
		"agent open with default and permission mode": {[]string{"agent", "open", "--permissions", "default", "--permission-mode", "plan"}, "--permissions default cannot be combined with --permission-mode"},
		"agent fork with default without fresh":       {[]string{"agent", "fork", agID, "--permissions", "default"}, "--permissions default requires --fresh"},
		"agent fork with an unknown preset":           {[]string{"agent", "fork", agID, "--permissions", "ask"}, `--permissions is "ask"`},
		"agent set with nothing else to set":          {[]string{"agent", "set", agID}, "nothing to set"},
	} {
		t.Run(name, func(t *testing.T) {
			f := runControl(t, append(tc.args, "--hub", "https://stub.invalid")...).requireFailure(t, cli.CodeUsage)
			assert.Contains(t, f.Message, tc.message)
		})
	}
}

func TestPermissionsFlag_HelpListsThePresets(t *testing.T) {
	for _, command := range [][]string{{"agent", "open"}, {"agent", "fork"}} {
		cmd, _, err := NewCommand().Find(command)
		require.NoError(t, err)
		assert.Equalf(t, []string{"smart", "bypass", "default"}, cli.EnumOf(cmd.Flags().Lookup(permissionsFlag)), "%v", command)
	}
	cmd, _, err := NewCommand().Find([]string{"agent", "set"})
	require.NoError(t, err)
	assert.Equal(t, []string{"smart", "bypass"}, cli.EnumOf(cmd.Flags().Lookup(permissionsFlag)))
}

func TestAgentGet_ListsThePermissionPresets(t *testing.T) {
	selfID := fullTestID("self-ag")
	startPresetIPC(t, selfID, nil)

	data := runControl(t, "agent", "get", selfID).Data(t)

	assert.Equal(t, []any{"smart", "bypass"}, data["permission_presets"])
}

func TestPresetOptions(t *testing.T) {
	presets := presetSourceInfo("ag-1").GetPermissionPresets()
	assert.Equal(t, map[string]string{optionids.PermissionMode: presetBypassMode},
		presetOptions(presets, leapmuxv1.PermissionPresetKind_PERMISSION_PRESET_KIND_BYPASS))
	assert.Nil(t, presetOptions(presets, leapmuxv1.PermissionPresetKind_PERMISSION_PRESET_KIND_UNSPECIFIED), "no preset sets nothing")
	assert.Nil(t, presetOptions(presets[:1], leapmuxv1.PermissionPresetKind_PERMISSION_PRESET_KIND_BYPASS), "a preset that the source does not offer sets nothing")
	assert.Nil(t, presetOptions(nil, leapmuxv1.PermissionPresetKind_PERMISSION_PRESET_KIND_SMART))
}
