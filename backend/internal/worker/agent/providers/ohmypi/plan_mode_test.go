package ohmypi

import (
	"encoding/json"
	"sync/atomic"
	"testing"

	"github.com/leapmux/leapmux/generated/contracts"
	"github.com/leapmux/leapmux/internal/util/optionmap"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPlanModeGroupAndVendorApprovalNames(t *testing.T) {
	t.Parallel()
	r := withCatalog(newRig(t))
	groups := r.agent.OptionGroups()

	mode := groupByID(groups, contracts.OhMyPiOptionMode)
	require.NotNil(t, mode)
	assert.Equal(t, ModeLabel, mode.GetLabel())
	assert.Equal(t, contracts.OhMyPiModeDefault, mode.GetDefaultValue())
	assert.Equal(t, contracts.OhMyPiModeDefault, mode.GetCurrentValue())
	assert.Equal(t, []string{contracts.OhMyPiModeDefault, contracts.OhMyPiModePlan}, optionIDs(mode))
	assert.True(t, mode.GetMutable())

	// Approval Mode preserves vendor naming unchanged.
	approval := groupByID(groups, agent.OptionIDPermissionMode)
	require.NotNil(t, approval)
	var names []string
	for _, opt := range approval.GetOptions() {
		names = append(names, opt.GetName())
	}
	assert.Equal(t, []string{"Always Ask", "Write", "Yolo"}, names)
}

func TestPlanModeUpdateSettingsLiveToggleAndSuppressesDuplicateCommandOutput(t *testing.T) {
	t.Parallel()
	r := withCatalog(newRig(t))
	var planEnabled atomic.Bool

	r.respond(func(command recordedCommand) *rigReply {
		switch command.Type {
		case CommandPrompt:
			unlocked := r.agent.sessionMu.TryLock()
			if unlocked {
				r.agent.sessionMu.Unlock()
			}
			assert.False(t, unlocked, "plan-mode toggle must serialize under sessionMu")
			switch command.Payload["message"] {
			case "/plan on":
				planEnabled.Store(true)
				return &rigReply{
					Before: []string{`{"type":"command_output","text":"Plan mode on."}`},
					Data:   json.RawMessage(`{"agentInvoked":false}`),
				}
			case "/plan off":
				planEnabled.Store(false)
				return &rigReply{
					Before: []string{`{"type":"command_output","text":"Plan mode off."}`},
					Data:   json.RawMessage(`{"agentInvoked":false}`),
				}
			}
		case CommandGetState:
			if planEnabled.Load() {
				return &rigReply{Data: json.RawMessage(`{"planModeEnabled":true}`)}
			}
			return &rigReply{Data: json.RawMessage(`{"planModeEnabled":false}`)}
		}
		return nil
	})

	enter := r.agent.UpdateSettings(optionmap.Map{contracts.OhMyPiOptionMode: contracts.OhMyPiModePlan})
	assert.True(t, enter.AppliedLive)
	assert.Equal(t, contracts.OhMyPiModePlan, enter.ConfirmedOptions()[contracts.OhMyPiOptionMode])
	assert.Equal(t, contracts.OhMyPiModePlan, r.sink.LastSettingsRefresh().Options[contracts.OhMyPiOptionMode])
	assert.Equal(t, contracts.OhMyPiApprovalModeWrite, enter.ConfirmedOptions()[agent.OptionIDPermissionMode])
	assert.Empty(t, r.sink.PersistedNotifications(), "internal /plan on suppresses redundant command_output")

	// Unchanged mode writes nothing.
	same := r.agent.UpdateSettings(optionmap.Map{contracts.OhMyPiOptionMode: contracts.OhMyPiModePlan})
	assert.True(t, same.AppliedLive)
	assert.Len(t, r.commandsOfType(CommandPrompt), 1)

	leave := r.agent.UpdateSettings(optionmap.Map{contracts.OhMyPiOptionMode: contracts.OhMyPiModeDefault})
	assert.True(t, leave.AppliedLive)
	assert.Equal(t, contracts.OhMyPiModeDefault, leave.ConfirmedOptions()[contracts.OhMyPiOptionMode])
	assert.Equal(t, contracts.OhMyPiModeDefault, r.sink.LastSettingsRefresh().Options[contracts.OhMyPiOptionMode])
	assert.Empty(t, r.sink.PersistedNotifications(), "internal /plan off suppresses redundant command_output")

	prompts := r.commandsOfType(CommandPrompt)
	require.Len(t, prompts, 2)
	assert.Equal(t, "/plan on", prompts[0].Payload["message"])
	assert.Equal(t, "/plan off", prompts[1].Payload["message"])
}

func TestPlanModeUpdateSettingsWorksDuringActiveTurn(t *testing.T) {
	t.Parallel()
	r := withCatalog(newRig(t))
	r.emit(`{"type":"agent_start"}`)
	active, ok := r.sink.LastTurnActive()
	require.True(t, ok)
	require.True(t, active)

	r.respond(func(command recordedCommand) *rigReply {
		switch command.Type {
		case CommandPrompt:
			return &rigReply{
				Before: []string{`{"type":"command_output","text":"Plan mode on."}`},
				Data:   json.RawMessage(`{"agentInvoked":false}`),
			}
		case CommandGetState:
			return &rigReply{Data: json.RawMessage(`{"planModeEnabled":true}`)}
		}
		return nil
	})

	result := r.agent.UpdateSettings(optionmap.Map{contracts.OhMyPiOptionMode: contracts.OhMyPiModePlan})
	assert.True(t, result.AppliedLive)
	assert.Equal(t, contracts.OhMyPiModePlan, result.ConfirmedOptions()[contracts.OhMyPiOptionMode])
	active, ok = r.sink.LastTurnActive()
	assert.True(t, ok && active, "toggling plan mode during a turn keeps the turn active")
}

func TestPlanModeRefusalsAndInvalidValues(t *testing.T) {
	t.Parallel()

	t.Run("native refusal leaves mode unresolved and preserves warning output", func(t *testing.T) {
		t.Parallel()
		r := withCatalog(newRig(t))
		r.respond(func(command recordedCommand) *rigReply {
			switch command.Type {
			case CommandPrompt:
				return &rigReply{
					Before: []string{`{"type":"command_output","text":"Exit goal mode first."}`},
					Data:   json.RawMessage(`{"agentInvoked":false}`),
				}
			case CommandGetState:
				return &rigReply{Data: json.RawMessage(`{"planModeEnabled":false}`)}
			}
			return nil
		})

		result := r.agent.UpdateSettings(optionmap.Map{contracts.OhMyPiOptionMode: contracts.OhMyPiModePlan})
		assert.True(t, result.AppliedLive, "a refusal must not restart omp")
		assert.Equal(t, agent.OptionSettlementUnresolved, result.Settlements[contracts.OhMyPiOptionMode].State)
		assert.Equal(t, contracts.OhMyPiModeDefault, result.SurfacedOptions[contracts.OhMyPiOptionMode])
		notifications := r.sink.PersistedNotifications()
		require.Len(t, notifications, 1, "unexpected warning output is not suppressed")
		assert.Contains(t, string(notifications[0].Content), "Exit goal mode first.")
	})

	t.Run("RPC error leaves mode unresolved", func(t *testing.T) {
		t.Parallel()
		r := withCatalog(newRig(t))
		r.respond(func(command recordedCommand) *rigReply {
			if command.Type == CommandPrompt {
				return &rigReply{Error: "plan mode unavailable"}
			}
			return &rigReply{Data: json.RawMessage(`{"planModeEnabled":false}`)}
		})

		result := r.agent.UpdateSettings(optionmap.Map{contracts.OhMyPiOptionMode: contracts.OhMyPiModePlan})
		assert.True(t, result.AppliedLive)
		assert.Equal(t, agent.OptionSettlementUnresolved, result.Settlements[contracts.OhMyPiOptionMode].State)
		assert.Equal(t, contracts.OhMyPiModeDefault, result.SurfacedOptions[contracts.OhMyPiOptionMode])
	})

	t.Run("invalid values are rejected without writing to omp", func(t *testing.T) {
		t.Parallel()
		for _, bad := range []string{"true", "on", "off", "invalid"} {
			r := withCatalog(newRig(t))
			result := r.agent.UpdateSettings(optionmap.Map{contracts.OhMyPiOptionMode: bad})
			assert.True(t, result.AppliedLive)
			assert.Equal(t, agent.OptionSettlementUnresolved, result.Settlements[contracts.OhMyPiOptionMode].State)
			assert.Empty(t, r.commandsOfType(CommandPrompt))
		}
	})
}

func TestPlanModeSyncsWithSlashCommandsAndCustomContext(t *testing.T) {
	t.Parallel()

	t.Run("user /plan and /plan off keep command_output and refresh mode", func(t *testing.T) {
		t.Parallel()
		r := withCatalog(newRig(t))
		var planEnabled atomic.Bool
		r.respond(func(command recordedCommand) *rigReply {
			switch command.Type {
			case CommandPrompt:
				if command.Payload["message"] == "/plan" {
					planEnabled.Store(true)
					return &rigReply{
						Before: []string{`{"type":"command_output","text":"Plan mode on."}`},
						Data:   json.RawMessage(`{"agentInvoked":false}`),
					}
				}
				if command.Payload["message"] == "/plan off" {
					planEnabled.Store(false)
					return &rigReply{
						Before: []string{`{"type":"command_output","text":"Plan mode off."}`},
						Data:   json.RawMessage(`{"agentInvoked":false}`),
					}
				}
			case CommandGetState:
				if planEnabled.Load() {
					return &rigReply{Data: json.RawMessage(`{"planModeEnabled":true}`)}
				}
				return &rigReply{Data: json.RawMessage(`{"planModeEnabled":false}`)}
			}
			return nil
		})

		_, err := r.agent.SendInput(agent.Input{Text: "/plan"})
		require.NoError(t, err)
		waitFor(t, func() bool {
			return r.agent.SettingsSnapshot().ConfirmedOptions()[contracts.OhMyPiOptionMode] == contracts.OhMyPiModePlan
		})
		assert.Equal(t, contracts.OhMyPiModePlan, r.sink.LastSettingsRefresh().Options[contracts.OhMyPiOptionMode])
		notifications := r.sink.PersistedNotifications()
		require.Len(t, notifications, 1, "user-typed /plan keeps its command_output notice")
		assert.Contains(t, string(notifications[0].Content), "Plan mode on.")

		_, err = r.agent.SendInput(agent.Input{Text: "/plan off"})
		require.NoError(t, err)
		waitFor(t, func() bool {
			return r.agent.SettingsSnapshot().ConfirmedOptions()[contracts.OhMyPiOptionMode] == contracts.OhMyPiModeDefault
		})
		assert.Equal(t, contracts.OhMyPiModeDefault, r.sink.LastSettingsRefresh().Options[contracts.OhMyPiOptionMode])
	})

	t.Run("user /plan <task> invokes agent and still refreshes mode", func(t *testing.T) {
		t.Parallel()
		r := withCatalog(newRig(t))
		r.respond(func(command recordedCommand) *rigReply {
			switch command.Type {
			case CommandPrompt:
				return &rigReply{Data: json.RawMessage(`{"agentInvoked":true}`)}
			case CommandGetState:
				return &rigReply{Data: json.RawMessage(`{"planModeEnabled":true}`)}
			}
			return nil
		})

		_, err := r.agent.SendInput(agent.Input{Text: "/plan design the cache"})
		require.NoError(t, err)
		waitFor(t, func() bool {
			return r.agent.SettingsSnapshot().ConfirmedOptions()[contracts.OhMyPiOptionMode] == contracts.OhMyPiModePlan
		})
		assert.Equal(t, contracts.OhMyPiModePlan, r.sink.LastSettingsRefresh().Options[contracts.OhMyPiOptionMode])
	})

	t.Run("plan-mode-context custom message schedules refresh when mode is not yet plan", func(t *testing.T) {
		t.Parallel()
		r := withCatalog(newRig(t))
		r.respond(func(command recordedCommand) *rigReply {
			if command.Type == CommandGetState {
				return &rigReply{Data: json.RawMessage(`{"planModeEnabled":true}`)}
			}
			return nil
		})
		r.emit(`{"type":"message_end","message":{"role":"custom","customType":"plan-mode-context","content":"plan rules"}}`)
		waitFor(t, func() bool {
			return r.agent.SettingsSnapshot().ConfirmedOptions()[contracts.OhMyPiOptionMode] == contracts.OhMyPiModePlan
		})
	})
}

func TestPlanModeSyncsAfterPlanApprovalExitAndRejection(t *testing.T) {
	t.Parallel()

	t.Run("approval exits plan mode when propose tool completes", func(t *testing.T) {
		t.Parallel()
		r := withCatalog(newRig(t))
		r.agent.applyState(json.RawMessage(`{"planModeEnabled":true}`))
		require.Equal(t, contracts.OhMyPiModePlan, r.agent.SettingsSnapshot().ConfirmedOptions()[contracts.OhMyPiOptionMode])

		r.respond(func(command recordedCommand) *rigReply {
			if command.Type == CommandGetState {
				return &rigReply{Data: json.RawMessage(`{"planModeEnabled":false}`)}
			}
			return nil
		})

		dialog := ompPlanApprovalDialog("Approve plan \"demo\" and start implementation?\n\n# Plan", []string{planDialogApprove, planDialogRefine}, "")
		dialog["id"] = "plan-1"
		r.emit(
			`{"type":"agent_start"}`,
			`{"type":"tool_execution_start","toolCallId":"propose-1","toolName":"bash","args":{"command":"propose demo"}}`,
			mustJSON(t, dialog),
		)
		require.NoError(t, r.agent.SendRawInput(agent.RawInput{
			Data: []byte(`{"type":"extension_ui_response","id":"plan-1","value":"Approve and execute"}`),
		}))
		r.emit(`{"type":"tool_execution_end","toolCallId":"propose-1","toolName":"bash","result":{"content":[{"type":"text","text":"Plan approved."}]},"isError":false}`)

		waitFor(t, func() bool {
			return r.agent.SettingsSnapshot().ConfirmedOptions()[contracts.OhMyPiOptionMode] == contracts.OhMyPiModeDefault
		})
		assert.Equal(t, contracts.OhMyPiModeDefault, r.sink.LastSettingsRefresh().Options[contracts.OhMyPiOptionMode])
	})

	t.Run("rejection keeps plan mode active", func(t *testing.T) {
		t.Parallel()
		r := withCatalog(newRig(t))
		r.agent.applyState(json.RawMessage(`{"planModeEnabled":true}`))

		r.respond(func(command recordedCommand) *rigReply {
			if command.Type == CommandGetState {
				return &rigReply{Data: json.RawMessage(`{"planModeEnabled":true}`)}
			}
			return nil
		})

		dialog := ompPlanApprovalDialog("Approve plan \"demo\" and start implementation?\n\n# Plan", []string{planDialogApprove, planDialogRefine}, "")
		dialog["id"] = "plan-1"
		r.emit(
			`{"type":"agent_start"}`,
			`{"type":"tool_execution_start","toolCallId":"propose-2","toolName":"bash","args":{"command":"propose demo"}}`,
			mustJSON(t, dialog),
		)
		require.NoError(t, r.agent.SendRawInput(agent.RawInput{
			Data: []byte(`{"type":"extension_ui_response","id":"plan-1","value":"Refine plan"}`),
		}))
		r.emit(`{"type":"tool_execution_end","toolCallId":"propose-2","toolName":"bash","result":{"content":[{"type":"text","text":"Not approved."}]},"isError":false}`)

		r.waitForCommand(CommandGetState, 1)
		assert.Equal(t, contracts.OhMyPiModePlan, r.agent.SettingsSnapshot().ConfirmedOptions()[contracts.OhMyPiOptionMode])
	})

	t.Run("withdrawn plan approval dialog refreshes mode", func(t *testing.T) {
		t.Parallel()
		r := withCatalog(newRig(t))
		r.agent.applyState(json.RawMessage(`{"planModeEnabled":true}`))
		r.respond(func(command recordedCommand) *rigReply {
			if command.Type == CommandGetState {
				return &rigReply{Data: json.RawMessage(`{"planModeEnabled":false}`)}
			}
			return nil
		})
		dialog := ompPlanApprovalDialog("Approve plan \"demo\" and start implementation?\n\n# Plan", []string{planDialogApprove, planDialogRefine}, "")
		dialog["id"] = "plan-withdraw"
		r.emit(mustJSON(t, dialog))
		r.emit(`{"type":"extension_ui_request","method":"cancel","targetId":"plan-withdraw"}`)
		waitFor(t, func() bool {
			return r.agent.SettingsSnapshot().ConfirmedOptions()[contracts.OhMyPiOptionMode] == contracts.OhMyPiModeDefault
		})
	})
}

func TestPlanModeClearContextRefreshesSettings(t *testing.T) {
	t.Parallel()
	r := withCatalog(newRig(t))
	r.agent.applyState(json.RawMessage(`{"planModeEnabled":true}`))
	require.Equal(t, contracts.OhMyPiModePlan, r.agent.SettingsSnapshot().ConfirmedOptions()[contracts.OhMyPiOptionMode])

	r.respond(func(command recordedCommand) *rigReply {
		switch command.Type {
		case CommandNewSession:
			return &rigReply{Data: json.RawMessage(`{"cancelled":false}`)}
		case CommandGetState:
			return &rigReply{Data: json.RawMessage(`{"sessionId":"new-id","sessionFile":"/sessions/new.jsonl","planModeEnabled":false}`)}
		}
		return nil
	})

	_, err := r.agent.ClearContext("")
	require.NoError(t, err)
	assert.Equal(t, contracts.OhMyPiModeDefault, r.agent.SettingsSnapshot().ConfirmedOptions()[contracts.OhMyPiOptionMode])
	assert.Equal(t, contracts.OhMyPiModeDefault, r.sink.LastSettingsRefresh().Options[contracts.OhMyPiOptionMode])
}

func TestPlanModeProviderHooks(t *testing.T) {
	t.Parallel()
	p := ompProvider{}
	assert.True(t, p.PlanApprovalOptionsPrecedeExit())
	assert.Equal(t, map[string]string{
		contracts.OhMyPiOptionMode: contracts.OhMyPiModeDefault,
	}, p.PlanExecutionOptions(""))
	assert.Equal(t, map[string]string{
		contracts.OhMyPiOptionMode:   contracts.OhMyPiModeDefault,
		agent.OptionIDPermissionMode: contracts.OhMyPiApprovalModeYolo,
	}, p.PlanExecutionOptions(contracts.OhMyPiApprovalModeYolo))
}
