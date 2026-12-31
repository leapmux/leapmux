package copilot

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"slices"
	"strings"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/skills"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
)

var _ agent.LiveCommandCatalog = (*Agent)(nil)

func (copilotProvider) CommandDiscoveryConfig(_ context.Context, q agent.CommandDiscoveryQuery) agent.CommandDiscoveryConfig {
	var roots []skills.ScanRoot

	copilotHome := ""
	if v, ok := q.LookupEnv("COPILOT_HOME"); ok && strings.TrimSpace(v) != "" {
		copilotHome = strings.TrimSpace(v)
	} else if q.HomeDir != "" {
		copilotHome = filepath.Join(q.HomeDir, ".copilot")
	}
	if copilotHome != "" {
		roots = append(roots, skills.ScanRoot{
			Dir:         filepath.Join(copilotHome, "skills"),
			Source:      leapmuxv1.AgentCommandSource_AGENT_COMMAND_SOURCE_USER,
			SourceLabel: "User",
			Kind:        leapmuxv1.AgentCommandKind_AGENT_COMMAND_KIND_SKILL,
		})
	}
	return agent.DiscoverCommands(q, roots, []skills.ScanRoot{
		{Dir: filepath.Join(".github", "skills"), Kind: leapmuxv1.AgentCommandKind_AGENT_COMMAND_KIND_SKILL},
		{Dir: filepath.Join(".copilot", "skills"), Kind: leapmuxv1.AgentCommandKind_AGENT_COMMAND_KIND_SKILL},
	}, false)
}

func (a *Agent) refreshNativeCommandsInBackground() {
	a.offReader(copilotReadCommands, a.refreshNativeCommands)
}

func (a *Agent) ensureCommandsLoaded() {
	a.commandsMu.Lock()
	attempted := a.liveCommandsReady || a.liveCommandsAttempted
	a.commandsMu.Unlock()
	if attempted || a.copilotConnection == nil || a.IsStopped() {
		return
	}
	a.refreshNativeCommands()
}

func (a *Agent) refreshNativeCommands() {
	if a.copilotConnection == nil || a.IsStopped() {
		return
	}
	var (
		entries   []agent.CommandEntry
		invocable = make(map[string]agent.CommandEntry)
		loadedAny bool
	)

	if raw, err := a.requestNativeSession("commands.list", nil); err == nil {
		loadedAny = true
		entries = mergeUniqueCopilotEntries(nil, parseCopilotCommandsList(raw))
		for _, entry := range entries {
			invocable[entry.Name] = entry
		}
		for i, entry := range entries {
			var aliases []string
			for _, rawAlias := range entry.Aliases {
				alias := strings.TrimPrefix(strings.TrimSpace(rawAlias), "/")
				if _, taken := invocable[alias]; alias != "" && !taken {
					aliases = append(aliases, alias)
					invocable[alias] = entry
				}
			}
			entries[i].Aliases = aliases
		}
	} else {
		slog.Debug("copilot session.commands.list unavailable", "agent_id", a.AgentID(), "error", err)
	}

	if raw, err := a.requestNativeSession("skills.list", nil); err == nil {
		loadedAny = true
		entries = mergeUniqueCopilotEntries(entries, parseCopilotSkillsList(raw))
	} else {
		slog.Debug("copilot session.skills.list unavailable", "agent_id", a.AgentID(), "error", err)
	}

	if raw, err := a.SendRequest("skills.discover", json.RawMessage(`{}`), a.APITimeout()); err == nil {
		loadedAny = true
		entries = mergeUniqueCopilotEntries(entries, parseCopilotSkillsList(raw))
	} else {
		slog.Debug("copilot skills.discover unavailable", "agent_id", a.AgentID(), "error", err)
	}

	if !loadedAny {
		a.commandsMu.Lock()
		a.liveCommandsAttempted = true
		a.commandsMu.Unlock()
		return
	}

	a.replaceLiveCommands(entries, invocable)
}

func (a *Agent) replaceLiveCommands(entries []agent.CommandEntry, invocable map[string]agent.CommandEntry) {
	a.commandsMu.Lock()
	if a.seenCommands == nil {
		a.seenCommands = make(map[string]struct{})
	}
	for name := range invocable {
		a.seenCommands[name] = struct{}{}
	}
	changed := !a.liveCommandsReady || !agent.CommandsEqual(a.liveCommands, entries)
	a.liveCommands = agent.CloneCommands(entries)
	a.invokeCommands = invocable
	a.liveCommandsReady = true
	a.liveCommandsAttempted = true
	if changed {
		a.liveCommandsRev++
	}
	snapshot := agent.CloneCommands(entries)
	sink := a.sink
	a.commandsMu.Unlock()

	if changed && sink != nil {
		sink.NotifyCommandsChanged(snapshot)
	}
}

func (a *Agent) LiveCommands(_ context.Context) ([]agent.CommandEntry, bool, uint64) {
	a.commandsMu.Lock()
	defer a.commandsMu.Unlock()
	if !a.liveCommandsReady {
		return nil, false, a.liveCommandsRev
	}
	return agent.CloneCommands(a.liveCommands), true, a.liveCommandsRev
}

func (a *Agent) tryInvokeNativeCommand(sessionID string, input agent.Input, steering bool, revision uint64) (bool, agent.NativeInputReceipt, error) {
	token, args, ok := agent.LeadingSlashCommand(input.Text)
	if !ok {
		return false, agent.NativeInputReceipt{}, nil
	}

	a.commandsMu.Lock()
	entry, isInvocable := a.invokeCommands[token]
	_, wasSeen := a.seenCommands[token]
	a.commandsMu.Unlock()

	if !isInvocable {
		if wasSeen {
			if !steering {
				a.rejectNativeInput(revision)
			}
			return true, agent.NativeInputReceipt{}, fmt.Errorf("copilot command /%s is no longer available", token)
		}
		return false, agent.NativeInputReceipt{}, nil
	}

	if steering && !entry.Steerable {
		return true, agent.NativeInputReceipt{}, agent.ErrSteeringUnsupported
	}
	if len(input.Attachments) > 0 {
		if !steering {
			a.rejectNativeInput(revision)
		}
		return true, agent.NativeInputReceipt{}, fmt.Errorf("copilot command /%s does not accept attachments", entry.Name)
	}

	payload := map[string]any{
		"command": entry.Name,
	}
	if args != "" {
		payload["arguments"] = args
	}
	var capture *copilotReplyCapture
	if !steering {
		capture = a.beginNativeReplyCapture(sessionID)
		defer func() {
			if capture != nil {
				a.discardNativeReplyCapture(capture)
			}
		}()
	}
	raw, err := a.requestNativeSession("commands.invoke", payload)
	if err != nil {
		err = providerkit.ClassifyJSONRPCDeliveryError("session.commands.invoke", err)
		if !steering && !errors.Is(err, agent.ErrDeliveryUncertain) {
			a.rejectNativeInput(revision)
		}
		return true, agent.NativeInputReceipt{}, err
	}

	var resp struct {
		StartsTurn *bool  `json:"startsTurn"`
		MessageID  string `json:"messageId"`
	}
	if json.Unmarshal(raw, &resp) != nil || resp.StartsTurn == nil || (*resp.StartsTurn && (resp.MessageID == "" || steering)) {
		return true, agent.NativeInputReceipt{}, fmt.Errorf("%w: Copilot did not confirm the command outcome", agent.ErrDeliveryUncertain)
	}
	if steering {
		// During an active turn, leave a.active and turn state untouched and signal
		// synchronous completion so inputqueue accepts without stranding in AWAITING_ECHO.
		return true, agent.NativeInputReceipt{
			SessionID:            sessionID,
			InputID:              id.Generate(),
			CompletedWithoutTurn: true,
		}, nil
	}

	if !*resp.StartsTurn {
		a.rejectNativeInput(revision)
		return true, agent.NativeInputReceipt{
			SessionID:            sessionID,
			InputID:              id.Generate(),
			CompletedWithoutTurn: true,
		}, nil
	}

	receipt := a.acceptNativeReplyCapture(capture, resp.MessageID)
	capture = nil
	return true, receipt, nil
}

func parseCopilotCommandsList(raw json.RawMessage) []agent.CommandEntry {
	var envelope struct {
		Commands []struct {
			Name                      string   `json:"name"`
			Description               string   `json:"description"`
			ArgumentHint              string   `json:"argumentHint"`
			Aliases                   []string `json:"aliases"`
			AllowDuringAgentExecution bool     `json:"allowDuringAgentExecution"`
			Source                    string   `json:"source"`
		} `json:"commands"`
	}
	if err := json.Unmarshal(raw, &envelope); err != nil {
		return nil
	}
	entries := make([]agent.CommandEntry, 0, len(envelope.Commands))
	for _, cmd := range envelope.Commands {
		name := strings.TrimPrefix(strings.TrimSpace(cmd.Name), "/")
		if name == "" {
			continue
		}
		source := leapmuxv1.AgentCommandSource_AGENT_COMMAND_SOURCE_BUILTIN
		sourceLabel := "Built-in"
		switch strings.ToLower(strings.TrimSpace(cmd.Source)) {
		case "extension":
			source = leapmuxv1.AgentCommandSource_AGENT_COMMAND_SOURCE_EXTENSION
			sourceLabel = "Extension"
		case "plugin":
			source = leapmuxv1.AgentCommandSource_AGENT_COMMAND_SOURCE_PLUGIN
			sourceLabel = "Plugin"
		case "project":
			source = leapmuxv1.AgentCommandSource_AGENT_COMMAND_SOURCE_PROJECT
			sourceLabel = "Project"
		case "user":
			source = leapmuxv1.AgentCommandSource_AGENT_COMMAND_SOURCE_USER
			sourceLabel = "User"
		}
		entries = append(entries, agent.CommandEntry{
			Name:            name,
			Description:     strings.TrimSpace(cmd.Description),
			ArgumentHint:    strings.TrimSpace(cmd.ArgumentHint),
			Kind:            leapmuxv1.AgentCommandKind_AGENT_COMMAND_KIND_COMMAND,
			Source:          source,
			SourceLabel:     sourceLabel,
			Aliases:         slices.Clone(cmd.Aliases),
			LeadingText:     "/" + name + " ",
			Availability:    leapmuxv1.AgentCommandAvailability_AGENT_COMMAND_AVAILABILITY_AVAILABLE,
			UserInvocable:   true,
			Steerable:       cmd.AllowDuringAgentExecution,
			FastPathBuiltin: name == "clear" || name == "compact",
		})
	}
	return entries
}

func parseCopilotSkillsList(raw json.RawMessage) []agent.CommandEntry {
	var envelope struct {
		Skills []struct {
			Name          string `json:"name"`
			Description   string `json:"description"`
			Path          string `json:"path"`
			Source        string `json:"source"`
			UserInvocable *bool  `json:"userInvocable"`
		} `json:"skills"`
	}
	if err := json.Unmarshal(raw, &envelope); err != nil {
		return nil
	}
	entries := make([]agent.CommandEntry, 0, len(envelope.Skills))
	for _, sk := range envelope.Skills {
		name := strings.TrimPrefix(strings.TrimSpace(sk.Name), "/")
		if name == "" {
			continue
		}
		userInvocable := true
		if sk.UserInvocable != nil {
			userInvocable = *sk.UserInvocable
		}
		source := leapmuxv1.AgentCommandSource_AGENT_COMMAND_SOURCE_USER
		sourceLabel := "User"
		if strings.EqualFold(sk.Source, "project") || strings.EqualFold(sk.Source, "repo") {
			source = leapmuxv1.AgentCommandSource_AGENT_COMMAND_SOURCE_PROJECT
			sourceLabel = "Project"
		}
		entries = append(entries, agent.CommandEntry{
			Name:          name,
			Description:   strings.TrimSpace(sk.Description),
			Kind:          leapmuxv1.AgentCommandKind_AGENT_COMMAND_KIND_SKILL,
			Source:        source,
			SourceLabel:   sourceLabel,
			SourcePath:    sk.Path,
			LeadingText:   "/" + name + " ",
			Availability:  leapmuxv1.AgentCommandAvailability_AGENT_COMMAND_AVAILABILITY_AVAILABLE,
			UserInvocable: userInvocable,
		})
	}
	return entries
}

func mergeUniqueCopilotEntries(base, extra []agent.CommandEntry) []agent.CommandEntry {
	seen := make(map[string]struct{}, len(base))
	for _, e := range base {
		seen[e.Name] = struct{}{}
	}
	out := append([]agent.CommandEntry(nil), base...)
	for _, e := range extra {
		if _, exists := seen[e.Name]; exists {
			continue
		}
		seen[e.Name] = struct{}{}
		out = append(out, e)
	}
	return out
}
