package antigravity

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/optionmap"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
)

var antigravityStaticModes = []agent.OptionDef{
	{Id: contracts.AntigravityModeDefault, Name: "Default", Description: "Ask before every action that Antigravity does not allow inside the working folder.", Default: true},
	{Id: contracts.AntigravityModeAcceptEdits, Name: "Accept edits", Description: "Allow writes inside the working folder and ask before every other action."},
	{Id: contracts.AntigravityModePlan, Name: "Plan", Description: "Ask Antigravity to plan before implementation. Plan mode does not block writes."},
	{Id: contracts.AntigravityModeBypass, Name: "Bypass", Description: "Allow every tool action without asking."},
}

var antigravityAutoMode = agent.OptionDef{
	Id: contracts.AntigravityModeAuto, Name: "Auto",
	Description: "Allow edits in the working folder and let Antigravity review commands that need to run outside the terminal sandbox.",
}

func antigravityModeGroup(current string, autoAvailable bool) *leapmuxv1.AvailableOptionGroup {
	modes := antigravityStaticModes
	if autoAvailable {
		modes = slices.Insert(slices.Clone(modes), 2, antigravityAutoMode)
		for i := range modes {
			modes[i].Description += " The native policy applies to new inputs."
		}
	}
	return agent.SelectGroup(agent.OptionIDPermissionMode, "Permissions", agent.OptionOrderPermissionMode, current, modes)
}

// OptionGroups reports every axis. The effort's current value is the selection.
// While the selection is empty, the level that runs is the observed value, which
// the Worker never stores.
func (a *Agent) OptionGroups() []*leapmuxv1.AvailableOptionGroup {
	a.Mu.Lock()
	catalog, model, effort, mode := a.catalog, a.model, a.effort, a.mode
	swarm := a.swarm
	_, swarmErr := a.swarmCommandLocked()
	transient := a.slashDiscoveryFailed
	probing := a.root == nil
	autoSettingsPath := a.autoSettingsPath
	a.Mu.Unlock()
	_, autoErr := readAutoPermissionSettings(autoSettingsPath)
	groups := providerkit.ModelAndEffortGroups(catalog.models, model, effort, agent.EffortGroupLabel, nil)
	groups = agent.WithObservedValue(groups, agent.OptionIDEffort, catalog.observedEffort(model, effort))
	groups = append(groups, antigravityModeGroup(mode, autoErr == nil))
	if probing {
		return append(groups, swarmGroup(false))
	}
	if swarmErr != nil && !swarm && !transient {
		return groups
	}
	group := swarmGroup(swarm)
	switch {
	case transient:
		group.Label = "Swarm (discovery failed)"
		if !swarm {
			group.Mutable = false
			group.ReadOnlyReason = "Antigravity could not list its skills. The next input will check again."
		}
	case swarmErr != nil:
		group.Label = "Swarm (unavailable)"
	case mode == contracts.AntigravityModePlan && swarm:
		group.Label = "Swarm (paused in Plan mode)"
	}
	return append(groups, group)
}

func (a *Agent) SettingsSnapshot() agent.SettingsApplyResult {
	return agent.ConfirmedSettings(agent.CurrentOptions(a.OptionGroups()))
}

// UpdateSettings settles the model, effort, permission mode and Swarm setting, and
// applies them to the next request, which names the variant of the model and the
// effort. Every change therefore applies live.
//
// A model switch whose request carries no effort keeps a held effort that the
// new model offers: a plan passes only its own axes, so a missing effort is no
// choice. A held level that the new model lacks is dropped, so the new model
// runs the level that nobody chose (settleAntigravityEffort), as the worker's
// own clear of that level intends.
func (a *Agent) UpdateSettings(options optionmap.Map) agent.SettingsApplyResult {
	a.settingsMu.Lock()
	defer a.settingsMu.Unlock()
	requestedMode := options[agent.OptionIDPermissionMode]
	autoAllowed := false
	if requestedMode == contracts.AntigravityModeAuto {
		a.Mu.Lock()
		path := a.autoSettingsPath
		a.Mu.Unlock()
		_, err := readAutoPermissionSettings(path)
		autoAllowed = err == nil
	}
	a.Mu.Lock()
	model, effort, mode := a.model, a.effort, a.mode
	catalog := a.catalog
	if requested := options[agent.OptionIDModel]; requested != "" {
		model = requested
	}
	if requested := options[agent.OptionIDEffort]; requested != "" {
		effort = requested
	} else if model != a.model && !catalog.offersEffort(model, effort) {
		effort = ""
	}
	if validAntigravityMode(requestedMode) && (requestedMode != contracts.AntigravityModeAuto || autoAllowed) {
		mode = requestedMode
	} else if requestedMode == contracts.AntigravityModeAuto && mode == contracts.AntigravityModeAuto {
		mode = contracts.AntigravityModeDefault
	}
	if value := options[contracts.AntigravityOptionSwarmMode]; value == "true" || value == "false" {
		a.swarm = value == "true"
	}
	swarm := a.swarm
	previousEffort := a.effort
	model, settledEffort := catalog.settleSelection(model, effort)
	a.model, a.effort, a.mode = model, settledEffort, mode
	a.Mu.Unlock()
	a.sink.PersistSettingsRefresh(withEffortSelection(optionmap.Map{
		agent.OptionIDModel:                  model,
		agent.OptionIDPermissionMode:         mode,
		contracts.AntigravityOptionSwarmMode: strconv.FormatBool(swarm),
	}, previousEffort, settledEffort))
	a.queuePermissionApprovals()
	return a.SettingsSnapshot()
}

// withEffortSelection adds the effort selection to a settings delta and returns
// the delta. The delta merges into the stored options, where an empty value
// deletes the key and an absent key keeps the stored value.
//
//   - A held selection is sent as it is.
//   - A selection that this change dropped is sent as "", which deletes the
//     stored effort.
//   - A selection that was empty before and after is left out, so the delta
//     keeps a choice that the Worker stored meanwhile.
func withEffortSelection(delta optionmap.Map, previous, selection string) optionmap.Map {
	if selection != "" || previous != "" {
		delta[agent.OptionIDEffort] = selection
	}
	return delta
}

// lockCascadePolicy reads current Auto rules without holding the agent lock
// across filesystem I/O. The caller receives a.Mu held and constructs the
// request before a settings change can replace the selected mode.
func (a *Agent) lockCascadePolicy() (*autoPermissionSettings, error) {
	a.settingsMu.Lock()
	defer a.settingsMu.Unlock()
	a.Mu.Lock()
	if a.mode != contracts.AntigravityModeAuto {
		return nil, nil
	}
	path := a.autoSettingsPath
	a.Mu.Unlock()
	settings, err := readAutoPermissionSettings(path)
	a.Mu.Lock()
	return settings, err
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

func (a *Agent) cascadeConfigLocked(auto *autoPermissionSettings) (map[string]any, string, error) {
	variant, _, err := a.catalog.resolveModel(a.model, a.effort)
	if err != nil {
		return nil, "", err
	}
	if a.mode == contracts.AntigravityModeAuto && auto == nil {
		return nil, "", errors.New("the Antigravity Auto permission settings are unavailable")
	}
	return withMemoryStartText(cascadeConfigForToken(variant.token, a.workspaces, auto), a.memoryStartText), variant.modelID, nil
}

// antigravityMemorySection is the title of the prompt section with the shared memory.
const antigravityMemorySection = "leapmux-memory"

// withMemoryStartText adds the start text of the shared memory to the system prompt. The language
// server stores no prompt section, so every message states it again. It ignores a field that it does
// not know, so checkMemorySection reads the section back.
func withMemoryStartText(config map[string]any, text string) map[string]any {
	if text != "" {
		config["plannerConfig"].(map[string]any)["promptSectionCustomizationConfig"] = map[string]any{
			"appendPromptSections": []any{map[string]any{"title": antigravityMemorySection, "content": text}},
		}
	}
	return config
}

// checkMemorySection reads one time after the first turn whether the language server took the
// section.
func (a *Agent) checkMemorySection(cascadeID string) {
	a.Mu.Lock()
	text, unchecked := a.memoryStartText, a.memoryUnchecked
	a.memoryUnchecked = false
	a.Mu.Unlock()
	if !unchecked {
		return
	}
	var reply struct {
		GeneratorMetadata []struct {
			ChatModel struct {
				SystemPrompt string `json:"systemPrompt"`
			} `json:"chatModel"`
		} `json:"generatorMetadata"`
	}
	if err := a.rpc.do(a.Context(), "GetCascadeTrajectoryGeneratorMetadata", map[string]any{"cascadeId": cascadeID}, &reply); err != nil {
		slog.Debug("antigravity did not give the system prompt of its session", "agent_id", a.AgentID(), "error", err)
		return
	}
	prompted := false
	for _, metadata := range reply.GeneratorMetadata {
		if strings.Contains(metadata.ChatModel.SystemPrompt, text) {
			return
		}
		prompted = prompted || metadata.ChatModel.SystemPrompt != ""
	}
	if prompted {
		slog.Warn("antigravity did not take the shared memory into its system prompt, so the agent works without it", "agent_id", a.AgentID())
	}
}

func cascadeConfigForToken(token string, workspaces []string, auto *autoPermissionSettings) map[string]any {
	readGrants := make([]string, 0, len(workspaces))
	for _, workspace := range workspaces {
		readGrants = append(readGrants, "read_file("+workspace+")")
	}
	defaultGrants := map[string]any{"ask": []string{"write_file(/)"}}
	effectiveGrants := map[string]any{}
	enterprise := map[string]any{"enforceWorkspaceValidation": true}
	commandPolicy := "CASCADE_COMMANDS_AUTO_EXECUTION_OFF"
	if auto != nil {
		commandPolicy = "CASCADE_COMMANDS_AUTO_EXECUTION_AUTO"
		// Auto can allow outside-workspace writes before consulting default
		// grants. This native setting preserves review for outside file access.
		enterprise["enforceOutsideWorkspaceFileReview"] = true
		defaultGrants["allow"] = readGrants
		allow := make([]string, 0, len(workspaces)*2+len(auto.Allow))
		for i, workspace := range workspaces {
			allow = append(allow, readGrants[i], "write_file("+workspace+")")
		}
		effectiveGrants["allow"] = append(allow, auto.Allow...)
		if len(auto.Ask) != 0 {
			effectiveGrants["ask"] = auto.Ask
		}
		if len(auto.Deny) != 0 {
			effectiveGrants["deny"] = auto.Deny
		}
	} else {
		effectiveGrants["allow"] = readGrants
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
	DefinitionPath string
	Name           string
	Type           string
	Info           json.RawMessage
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

// A project skill can also be called swarm. Only the bundled skill may run automatically.
func (a *Agent) swarmCommandLocked() (json.RawMessage, error) {
	if a.slashDiscoveryFailed {
		return nil, errors.New("the Antigravity command list is unavailable. Try again or turn off Swarm")
	}
	for _, command := range a.slashCommands {
		if command.Name != "swarm" || command.Type != "SLASH_COMMAND_TYPE_SKILL" {
			continue
		}
		if a.swarmPath != "" && filepath.IsAbs(command.DefinitionPath) && filepath.Clean(command.DefinitionPath) == a.swarmPath {
			return command.Info, nil
		}
	}
	return nil, errors.New("the native swarm skill is unavailable in Antigravity. Turn off Swarm to send this prompt")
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
	auto, policyErr := a.lockCascadePolicy()
	if a.root == nil {
		a.Mu.Unlock()
		return
	}
	id := a.root.id
	retryPath := a.slashDiscoveryFailed && a.swarmPath == ""
	config, _, err := a.cascadeConfigLocked(auto)
	a.Mu.Unlock()
	if policyErr != nil {
		err = policyErr
	}
	var path string
	var pathErr error
	if retryPath && err == nil {
		path, _, pathErr = a.serverSettings(ctx)
	}
	var commands []listedSlashCommand
	if err == nil {
		err = a.retryLanguageServerRead(ctx, func(ctx context.Context) error {
			var err error
			commands, err = a.rpc.slashCommands(ctx, id, config)
			return err
		})
	}
	if err != nil {
		slog.Warn("antigravity list the slash commands", "agent_id", a.AgentID(), "cascade_id", id, "error", err)
	}
	a.Mu.Lock()
	changed := false
	commandsChanged := false
	var commandSnapshot []agent.CommandEntry
	if a.root != nil && a.root.id == id && !a.StoppedLocked() {
		failed := err != nil || pathErr != nil
		changed = a.slashDiscoveryFailed != failed
		if path != "" {
			a.swarmPath = nativeSwarmPath(path)
		}
		a.slashDiscoveryFailed = failed
		if err == nil {
			prevEntries := a.slashCommandEntriesLocked()
			a.slashCommands = commands
			a.slashCommandsReady = true
			if a.seenSlashCommands == nil {
				a.seenSlashCommands = make(map[string]struct{}, len(commands))
			}
			for _, cmd := range commands {
				if cmd.Name != "" {
					a.seenSlashCommands[cmd.Name] = struct{}{}
				}
			}
			nextEntries := a.slashCommandEntriesLocked()
			if !antigravityCommandsEqual(prevEntries, nextEntries) || a.slashCommandsRev == 0 {
				a.slashCommandsRev++
				commandsChanged = true
				commandSnapshot = nextEntries
			}
		}
	}
	sink := a.sink
	a.Mu.Unlock()
	if changed && sink != nil {
		sink.PersistSettingsRefresh(nil)
	}
	if commandsChanged && sink != nil {
		sink.NotifyCommandsChanged(commandSnapshot)
	}
}
