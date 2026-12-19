package devin

import (
	"os"
	"strconv"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/optionmap"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
)

// devinConfigSpeed is the config option of the fast serving mode. Only a model with a fast variant has it.
const devinConfigSpeed = "speed"

// devinModeAsk answers questions and gives the model no tool that changes a file.
const devinModeAsk = "ask"

// OptionScriptedTools offers the model one more tool, which runs a script that calls the other tools. Devin
// reads the setting from its environment when it starts, and its own settings do not show it.
const OptionScriptedTools = "scriptedTools"

// devinScriptedToolsEnv selects the script tool. `alongside` offers it beside the other tools.
const (
	devinScriptedToolsEnv       = "DEVIN_SCRIPTED_TOOLS"
	devinScriptedToolsAlongside = "alongside"
)

const devinScriptedToolsRestartNote = "Changing this setting restarts the agent and stops any active turn."

var scriptedToolsGroup = agent.SelectGroup(OptionScriptedTools, "Scripted Tools", agent.OptionOrderProviderFirst, "false", []agent.OptionDef{
	{Id: "false", Name: "Off", Description: devinScriptedToolsRestartNote + " Devin offers no script tool.", Default: true},
	{Id: "true", Name: "On", Description: devinScriptedToolsRestartNote + " An experimental feature of Devin: the model can write a script that calls its other tools, subagents included. Devin runs scripts only with Bypass Permissions."},
})

// devinModes lists the session modes in the order of Devin. The static group and the fallback of a running
// agent read this one list.
func devinModes() []*leapmuxv1.AvailableOption {
	return []*leapmuxv1.AvailableOption{
		{Id: contracts.DevinModeAcceptEdits, Name: "Code", Description: "Write and edit code"},
		{Id: contracts.DevinModeSmart, Name: "Smart", Description: "Auto-approve actions the model judges safe"},
		{Id: devinModeAsk, Name: "Ask", Description: "Answer questions without code changes"},
		{Id: contracts.DevinModePlan, Name: "Plan", Description: "Plan changes before implementing"},
		{Id: contracts.DevinModeBypass, Name: "Bypass Permissions", Description: "Auto-approve all tool calls unless your organization's policy requires approval"},
	}
}

// scriptedToolsRequested reads the launch option. Any value but a true one leaves the tool off.
func scriptedToolsRequested(options optionmap.Map) bool {
	requested, err := options.Bool(OptionScriptedTools)
	return err == nil && requested
}

// devinPinnedEnv returns the environment that the launch option sets. A value that the environment of the Worker
// already holds stays, so a user who chose another form of the tool keeps it.
func devinPinnedEnv(scriptedTools bool) []string {
	if _, present := os.LookupEnv(devinScriptedToolsEnv); !scriptedTools || present {
		return nil
	}
	return []string{devinScriptedToolsEnv + "=" + devinScriptedToolsAlongside}
}

// localOptionGroups reports the launch option of this process (Hooks.LocalOptionGroups).
func (a *Agent) localOptionGroups() []*leapmuxv1.AvailableOptionGroup {
	return []*leapmuxv1.AvailableOptionGroup{providerkit.LiveGroup(scriptedToolsGroup, strconv.FormatBool(a.scriptedTools))}
}

// UpdateSettings restarts the agent for another value of the launch option. Every other setting applies to the
// running session.
func (a *Agent) UpdateSettings(options optionmap.Map) agent.SettingsApplyResult {
	if options.Get(OptionScriptedTools) != "" {
		requested, err := options.Bool(OptionScriptedTools)
		if err != nil {
			return a.SettingsSnapshot()
		}
		if requested != a.scriptedTools {
			return agent.RestartRequiredSettings(options)
		}
	}
	return a.Base.UpdateSettings(options)
}
