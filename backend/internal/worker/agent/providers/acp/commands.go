package acp

import (
	"context"
	"encoding/json"
	"strings"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	agentapi "github.com/leapmux/leapmux/internal/worker/agent"
)

var _ agentapi.LiveCommandCatalog = (*Base)(nil)

type acpCommandWire struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	Input       json.RawMessage `json:"input"`
}

// ParseAvailableCommands decodes ACP `availableCommands` wire objects into
// neutral CommandEntry values.
func ParseAvailableCommands(raw json.RawMessage) ([]agentapi.CommandEntry, error) {
	var values []acpCommandWire
	if err := json.Unmarshal(raw, &values); err != nil {
		return nil, err
	}
	entries := make([]agentapi.CommandEntry, 0, len(values))
	for _, value := range values {
		name := strings.TrimPrefix(strings.TrimSpace(value.Name), "/")
		if name == "" {
			continue
		}
		var input struct {
			Hint string `json:"hint"`
		}
		if json.Unmarshal(value.Input, &input) != nil {
			input.Hint = ""
		}
		entries = append(entries, agentapi.CommandEntry{
			Name:          name,
			Description:   strings.TrimSpace(value.Description),
			ArgumentHint:  strings.TrimSpace(input.Hint),
			Kind:          leapmuxv1.AgentCommandKind_AGENT_COMMAND_KIND_COMMAND,
			Source:        leapmuxv1.AgentCommandSource_AGENT_COMMAND_SOURCE_BUILTIN,
			SourceLabel:   "Session",
			LeadingText:   "/" + name + " ",
			Availability:  leapmuxv1.AgentCommandAvailability_AGENT_COMMAND_AVAILABILITY_AVAILABLE,
			UserInvocable: true,
		})
	}
	return entries, nil
}

// ReplaceAvailableCommandEntries replaces the live ACP command catalog and
// notifies subscribers when names or metadata change.
func (b *Base) ReplaceAvailableCommandEntries(entries []agentapi.CommandEntry) {
	normalized := make([]agentapi.CommandEntry, 0, len(entries))
	names := make(map[string]struct{}, len(entries))
	for _, entry := range entries {
		name := strings.TrimPrefix(strings.TrimSpace(entry.Name), "/")
		if name == "" {
			continue
		}
		entry.Name = name
		if entry.LeadingText == "" {
			entry.LeadingText = "/" + name + " "
		}
		if entry.Availability == leapmuxv1.AgentCommandAvailability_AGENT_COMMAND_AVAILABILITY_UNSPECIFIED {
			entry.Availability = leapmuxv1.AgentCommandAvailability_AGENT_COMMAND_AVAILABILITY_AVAILABLE
		}
		if entry.Kind == leapmuxv1.AgentCommandKind_AGENT_COMMAND_KIND_UNSPECIFIED {
			entry.Kind = leapmuxv1.AgentCommandKind_AGENT_COMMAND_KIND_COMMAND
		}
		names[name] = struct{}{}
		normalized = append(normalized, entry.Clone())
	}

	b.Mu.Lock()
	namesChanged := len(b.availableCommands) != len(names)
	if !namesChanged {
		for k := range names {
			if _, ok := b.availableCommands[k]; !ok {
				namesChanged = true
				break
			}
		}
	}
	entriesChanged := b.availableCommands == nil || !agentapi.CommandsEqual(b.liveCommands, normalized)
	b.availableCommands = names
	b.liveCommands = normalized
	if entriesChanged {
		b.liveCommandsRev++
	}
	snapshot := agentapi.CloneCommands(normalized)
	sink := b.sink
	b.Mu.Unlock()

	if sink == nil {
		return
	}
	if namesChanged {
		sink.PublishGoalCapabilities()
	}
	if entriesChanged {
		sink.NotifyCommandsChanged(snapshot)
	}
}

// NotifyCommandsRefreshed bumps the live command revision and alerts the Worker
// so disk-backed and live catalogs are re-queried (for example after a plugin reload).
func (b *Base) NotifyCommandsRefreshed() {
	b.Mu.Lock()
	b.liveCommandsRev++
	snapshot := agentapi.CloneCommands(b.liveCommands)
	sink := b.sink
	b.Mu.Unlock()
	if sink != nil {
		sink.NotifyCommandsChanged(snapshot)
	}
}

// LiveCommands returns the last advertised ACP command catalog.
func (b *Base) LiveCommands(_ context.Context) ([]agentapi.CommandEntry, bool, uint64) {
	b.Mu.Lock()
	defer b.Mu.Unlock()
	if b.availableCommands == nil {
		return nil, false, b.liveCommandsRev
	}
	return agentapi.CloneCommands(b.liveCommands), true, b.liveCommandsRev
}

func (b *Base) isRecognizedSlashCommand(text string) bool {
	token, _, ok := agentapi.LeadingSlashCommand(text)
	if !ok {
		return false
	}
	b.Mu.Lock()
	_, inLive := b.availableCommands[token]
	hasCatalog := b.availableCommands != nil
	b.Mu.Unlock()
	if inLive {
		return true
	}
	if !hasCatalog {
		return agentapi.DefaultIsCommandText(text, nil)
	}
	return false
}
