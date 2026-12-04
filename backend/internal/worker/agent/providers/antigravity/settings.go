package antigravity

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"slices"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/optionmap"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
)

var antigravityStaticModes = []agent.OptionDef{
	{Id: contracts.AntigravityModeDefault, Name: "Default", Description: "Ask before every action that Antigravity does not allow inside the workspace.", Default: true},
	{Id: contracts.AntigravityModeAcceptEdits, Name: "Accept edits", Description: "Allow writes inside the workspace and ask before every other action."},
	{Id: contracts.AntigravityModePlan, Name: "Plan", Description: "Ask Antigravity to plan before implementation. Plan mode does not block writes."},
	{Id: contracts.AntigravityModeBypass, Name: "Bypass", Description: "Allow every tool action without asking."},
}

var antigravityAutoMode = agent.OptionDef{
	Id: contracts.AntigravityModeAuto, Name: "Auto",
	Description: "Allow workspace edits and let Antigravity review commands that need to run outside the terminal sandbox.",
}

func antigravityModeGroup(current string, autoAvailable bool) *leapmuxv1.AvailableOptionGroup {
	modes := antigravityStaticModes
	if autoAvailable {
		modes = slices.Insert(slices.Clone(modes), 2, antigravityAutoMode)
	}
	return agent.SelectGroup(agent.OptionIDPermissionMode, "Permissions", agent.OptionOrderPermissionMode, current, modes)
}

func (a *Agent) OptionGroups() []*leapmuxv1.AvailableOptionGroup {
	a.Mu.Lock()
	catalog, model, effort, mode := a.catalog, a.model, a.effort, a.mode
	autoAvailable := a.autoPermissions != nil
	a.Mu.Unlock()
	groups := providerkit.ModelAndEffortGroups(catalog.models, model, effort, agent.EffortGroupLabel, nil)
	return append(groups, antigravityModeGroup(mode, autoAvailable))
}

func (a *Agent) SettingsSnapshot() agent.SettingsApplyResult {
	return agent.ConfirmedSettings(agent.CurrentOptions(a.OptionGroups()))
}

func (a *Agent) UpdateSettings(options optionmap.Map) agent.SettingsApplyResult {
	a.settingsMu.Lock()
	defer a.settingsMu.Unlock()
	requestedMode := options[agent.OptionIDPermissionMode]
	if requestedMode == contracts.AntigravityModeAuto {
		a.refreshAutoPermissionSettings()
	}
	a.Mu.Lock()
	model, effort, mode := a.model, a.effort, a.mode
	catalog := a.catalog
	if requested := options[agent.OptionIDModel]; requested != "" {
		model = requested
	}
	if requested := options[agent.OptionIDEffort]; requested != "" {
		effort = requested
	}
	if validAntigravityMode(requestedMode) && (requestedMode != contracts.AntigravityModeAuto || a.autoPermissions != nil) {
		mode = requestedMode
	}
	model, settledEffort := catalog.settleSelection(model, effort)
	a.model, a.effort, a.mode = model, settledEffort, mode
	a.Mu.Unlock()
	a.sink.PersistSettingsRefresh(optionmap.Map{
		agent.OptionIDModel: model, agent.OptionIDEffort: settledEffort, agent.OptionIDPermissionMode: mode,
	})
	a.queuePermissionApprovals()
	return a.SettingsSnapshot()
}

// The account capability belongs to this process, but the CLI settings file
// may have changed since startup. Read it before confirming a live selection.
func (a *Agent) refreshAutoPermissionSettings() {
	a.Mu.Lock()
	current := a.autoPermissions
	a.Mu.Unlock()
	if current == nil {
		return
	}
	settings, err := readAutoPermissionSettings(current.path)
	a.Mu.Lock()
	a.autoPermissions = settings
	if err != nil && a.mode == contracts.AntigravityModeAuto {
		a.mode = contracts.AntigravityModeDefault
	}
	a.Mu.Unlock()
}

func validAntigravityMode(mode string) bool {
	if mode == contracts.AntigravityModeAuto {
		return true
	}
	for _, definition := range antigravityStaticModes {
		if definition.Id == mode {
			return true
		}
	}
	return false
}

func (a *Agent) cascadeConfigLocked() (map[string]any, error) {
	variant, _, err := a.catalog.resolveModel(a.model, a.effort)
	if err != nil {
		return nil, err
	}
	var auto *autoPermissionSettings
	if a.mode == contracts.AntigravityModeAuto {
		auto = a.autoPermissions
		if auto == nil {
			return nil, errors.New("the Antigravity Auto permission settings are unavailable")
		}
	}
	return cascadeConfigForToken(variant.token, a.workspace, auto), nil
}

func cascadeConfigForToken(token, workspace string, auto *autoPermissionSettings) map[string]any {
	readWorkspace := "read_file(" + workspace + ")"
	defaultGrants := map[string]any{"ask": []string{"write_file(/)"}}
	effectiveGrants := map[string]any{"allow": []string{readWorkspace}}
	enterprise := map[string]any{"enforceWorkspaceValidation": true}
	commandPolicy := "CASCADE_COMMANDS_AUTO_EXECUTION_OFF"
	if auto != nil {
		commandPolicy = "CASCADE_COMMANDS_AUTO_EXECUTION_AUTO"
		// Auto can allow outside-workspace writes before consulting default
		// grants. This native setting preserves review for outside file access.
		enterprise["enforceOutsideWorkspaceFileReview"] = true
		defaultGrants["allow"] = []string{readWorkspace}
		effectiveGrants["allow"] = append([]string{readWorkspace, "write_file(" + workspace + ")"}, auto.Allow...)
		if len(auto.Ask) != 0 {
			effectiveGrants["ask"] = auto.Ask
		}
		if len(auto.Deny) != 0 {
			effectiveGrants["deny"] = auto.Deny
		}
	}
	return map[string]any{
		"plannerConfig": map[string]any{
			"planModel":      token,
			"conversational": map[string]any{"agenticMode": true},
			"toolConfig": map[string]any{
				"runCommand": map[string]any{
					"enableTerminalSandbox": auto != nil,
					"autoCommandConfig":     map[string]any{"autoExecutionPolicy": commandPolicy},
				},
				"permissionConfig": map[string]any{
					"enterpriseConfig": enterprise,
					"effectiveGrants":  effectiveGrants,
					"defaultGrants":    defaultGrants,
				},
				"autoAllowAllInteractions": false,
				"notifyUser":               map[string]any{"artifactReviewMode": "ARTIFACT_REVIEW_MODE_ALWAYS"},
			},
		},
		"conversationHistoryConfig": map[string]any{},
	}
}

// listedSlashCommand is one slash command that GetSlashCommands listed: its
// name, its type, and the whole info object that the language server returned
// for it.
type listedSlashCommand struct {
	Name string
	Type string
	Info json.RawMessage
}

// listedSlashCommandLocked returns the info object of the first listed command
// of the name. A non-empty commandType also requires that type, and an empty
// one takes any type. The caller holds a.Mu.
func (a *Agent) listedSlashCommandLocked(name, commandType string) (json.RawMessage, bool) {
	for _, command := range a.slashCommands {
		if command.Name == name && (commandType == "" || command.Type == commandType) {
			return command.Info, true
		}
	}
	return nil, false
}

// slashCommandItem is the input item that runs the slash command whose info
// object is info.
func slashCommandItem(info json.RawMessage) map[string]any {
	return map[string]any{"item": map[string]any{"slashCommand": map[string]any{"info": info}}}
}

// systemSlashCommandInfoLocked returns the info object of the system command
// name, which LeapMux sends on its own (plan mode, a compaction), as
// GetSlashCommands listed it. A skill that has the same name is never it. A
// system command that the list lacks, as when the call failed at startup, gets
// an info object that states only the name and the system type, which the
// language server resolves by the name. The caller holds a.Mu.
func (a *Agent) systemSlashCommandInfoLocked(name string) json.RawMessage {
	if info, ok := a.listedSlashCommandLocked(name, antigravitySystemSlashCommand); ok {
		return info
	}
	info, err := json.Marshal(map[string]string{"name": name, "type": antigravitySystemSlashCommand})
	if err != nil {
		// A map of two strings always encodes.
		panic(err)
	}
	return info
}

// loadSlashCommands lists the slash commands of the root. A read that fails
// is tried again (retryLanguageServerRead), because one failed read would
// leave every typed skill command, /swarm included, plain text for the life
// of the agent. A read that keeps failing keeps the list that the agent holds,
// and logs a warning. The start never fails for it.
func (a *Agent) loadSlashCommands(ctx context.Context) {
	a.Mu.Lock()
	if a.root == nil {
		a.Mu.Unlock()
		return
	}
	id := a.root.id
	config, err := a.cascadeConfigLocked()
	a.Mu.Unlock()
	if err != nil {
		slog.Warn("antigravity list the slash commands", "agent_id", a.AgentID(), "cascade_id", id, "error", err)
		return
	}
	var commands []listedSlashCommand
	err = a.retryLanguageServerRead(ctx, func(ctx context.Context) error {
		var err error
		commands, err = a.rpc.slashCommands(ctx, id, config)
		return err
	})
	if err != nil {
		slog.Warn("antigravity list the slash commands", "agent_id", a.AgentID(), "cascade_id", id, "error", err)
		return
	}
	a.Mu.Lock()
	a.slashCommands = commands
	a.Mu.Unlock()
}
