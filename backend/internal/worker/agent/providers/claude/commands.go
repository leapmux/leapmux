package claude

import (
	"context"
	"encoding/json"
	"log/slog"
	"path/filepath"
	"slices"
	"strings"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/skills"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
	"github.com/leapmux/leapmux/util/repopaths"
)

var _ agent.LiveCommandCatalog = (*Agent)(nil)

type claudeCommandDescriptor struct {
	Name         string   `json:"name"`
	Description  string   `json:"description"`
	ArgumentHint string   `json:"argumentHint"`
	Aliases      []string `json:"aliases"`
	Builtin      bool     `json:"builtin"`
	Plugin       string   `json:"plugin"`
	Source       string   `json:"source"`
	Kind         string   `json:"kind"`
}

func (claudeProvider) CommandDiscoveryConfig(_ context.Context, q agent.CommandDiscoveryQuery) agent.CommandDiscoveryConfig {
	cfg := agent.DefaultCommandDiscoveryConfig(q)
	var roots []skills.ScanRoot

	configDir := ""
	if v, ok := q.LookupEnv("CLAUDE_CONFIG_DIR"); ok && strings.TrimSpace(v) != "" {
		configDir = strings.TrimSpace(v)
	} else if q.HomeDir != "" {
		configDir = filepath.Join(q.HomeDir, ".claude")
	}
	if configDir != "" {
		roots = append(roots,
			skills.ScanRoot{
				Dir:         filepath.Join(configDir, "skills"),
				Source:      leapmuxv1.AgentCommandSource_AGENT_COMMAND_SOURCE_USER,
				SourceLabel: "User",
				Kind:        leapmuxv1.AgentCommandKind_AGENT_COMMAND_KIND_SKILL,
			},
			skills.ScanRoot{
				Dir:          filepath.Join(configDir, "commands"),
				Source:       leapmuxv1.AgentCommandSource_AGENT_COMMAND_SOURCE_USER,
				SourceLabel:  "User",
				Kind:         leapmuxv1.AgentCommandKind_AGENT_COMMAND_KIND_COMMAND,
				FlatMarkdown: true,
			},
		)
	}
	if q.WorkingDir != "" {
		repoRoot, _ := repopaths.GitToplevel(q.WorkingDir)
		if repoRoot == "" {
			repoRoot = q.WorkingDir
		}
		roots = append(roots,
			skills.ScanRoot{
				Dir:         filepath.Join(q.WorkingDir, ".claude", "skills"),
				Source:      leapmuxv1.AgentCommandSource_AGENT_COMMAND_SOURCE_PROJECT,
				SourceLabel: "Project",
				Kind:        leapmuxv1.AgentCommandKind_AGENT_COMMAND_KIND_SKILL,
				RepoRoot:    repoRoot,
			},
			skills.ScanRoot{
				Dir:          filepath.Join(q.WorkingDir, ".claude", "commands"),
				Source:       leapmuxv1.AgentCommandSource_AGENT_COMMAND_SOURCE_PROJECT,
				SourceLabel:  "Project",
				Kind:         leapmuxv1.AgentCommandKind_AGENT_COMMAND_KIND_COMMAND,
				FlatMarkdown: true,
				RepoRoot:     repoRoot,
			},
		)
		if repoRoot != "" && repoRoot != q.WorkingDir {
			roots = append(roots,
				skills.ScanRoot{
					Dir:         filepath.Join(repoRoot, ".claude", "skills"),
					Source:      leapmuxv1.AgentCommandSource_AGENT_COMMAND_SOURCE_PROJECT,
					SourceLabel: "Project",
					Kind:        leapmuxv1.AgentCommandKind_AGENT_COMMAND_KIND_SKILL,
					RepoRoot:    repoRoot,
				},
				skills.ScanRoot{
					Dir:          filepath.Join(repoRoot, ".claude", "commands"),
					Source:       leapmuxv1.AgentCommandSource_AGENT_COMMAND_SOURCE_PROJECT,
					SourceLabel:  "Project",
					Kind:         leapmuxv1.AgentCommandKind_AGENT_COMMAND_KIND_COMMAND,
					FlatMarkdown: true,
					RepoRoot:     repoRoot,
				},
			)
		}
	}
	for _, dir := range q.AdditionalDirs {
		if dir == "" {
			continue
		}
		roots = append(roots,
			skills.ScanRoot{
				Dir:         filepath.Join(dir, ".claude", "skills"),
				Source:      leapmuxv1.AgentCommandSource_AGENT_COMMAND_SOURCE_PROJECT,
				SourceLabel: "Additional",
				Kind:        leapmuxv1.AgentCommandKind_AGENT_COMMAND_KIND_SKILL,
				RepoRoot:    dir,
			},
			skills.ScanRoot{
				Dir:          filepath.Join(dir, ".claude", "commands"),
				Source:       leapmuxv1.AgentCommandSource_AGENT_COMMAND_SOURCE_PROJECT,
				SourceLabel:  "Additional",
				Kind:         leapmuxv1.AgentCommandKind_AGENT_COMMAND_KIND_COMMAND,
				FlatMarkdown: true,
				RepoRoot:     dir,
			},
		)
	}
	cfg.Roots = append(roots, cfg.Roots...)
	return cfg
}

func parseClaudeCommandDescriptors(raw json.RawMessage) ([]agent.CommandEntry, error) {
	var descriptors []claudeCommandDescriptor
	if err := json.Unmarshal(raw, &descriptors); err != nil {
		return nil, err
	}
	entries := make([]agent.CommandEntry, 0, len(descriptors))
	for _, desc := range descriptors {
		name := strings.TrimPrefix(strings.TrimSpace(desc.Name), "/")
		if name == "" {
			continue
		}
		source := leapmuxv1.AgentCommandSource_AGENT_COMMAND_SOURCE_USER
		sourceLabel := "Session"
		kind := leapmuxv1.AgentCommandKind_AGENT_COMMAND_KIND_COMMAND
		switch {
		case desc.Builtin || strings.EqualFold(desc.Source, "builtin"):
			source = leapmuxv1.AgentCommandSource_AGENT_COMMAND_SOURCE_BUILTIN
			sourceLabel = "Built-in"
		case desc.Plugin != "" || strings.EqualFold(desc.Source, "plugin"):
			source = leapmuxv1.AgentCommandSource_AGENT_COMMAND_SOURCE_PLUGIN
			if desc.Plugin != "" {
				sourceLabel = desc.Plugin
			} else {
				sourceLabel = "Plugin"
			}
		case strings.EqualFold(desc.Source, "project"):
			source = leapmuxv1.AgentCommandSource_AGENT_COMMAND_SOURCE_PROJECT
			sourceLabel = "Project"
		case strings.EqualFold(desc.Source, "mcp"):
			source = leapmuxv1.AgentCommandSource_AGENT_COMMAND_SOURCE_PLUGIN
			sourceLabel = "MCP"
		}
		if strings.EqualFold(desc.Kind, "skill") {
			kind = leapmuxv1.AgentCommandKind_AGENT_COMMAND_KIND_SKILL
		}
		aliases := make([]string, 0, len(desc.Aliases))
		for _, alias := range desc.Aliases {
			trimmed := strings.TrimPrefix(strings.TrimSpace(alias), "/")
			if trimmed != "" {
				aliases = append(aliases, trimmed)
			}
		}
		fastPath := name == "clear" || name == "compact"
		leading := "/" + name + " "
		if name == "clear" {
			leading = "/clear"
		}
		entries = append(entries, agent.CommandEntry{
			Name:            name,
			Description:     strings.TrimSpace(desc.Description),
			ArgumentHint:    strings.TrimSpace(desc.ArgumentHint),
			Kind:            kind,
			Source:          source,
			SourceLabel:     sourceLabel,
			Aliases:         aliases,
			LeadingText:     leading,
			Availability:    leapmuxv1.AgentCommandAvailability_AGENT_COMMAND_AVAILABILITY_AVAILABLE,
			UserInvocable:   true,
			FastPathBuiltin: fastPath,
		})
	}
	return entries, nil
}

func (a *Agent) observeInitializeCommands(rawCommands json.RawMessage, terminalOnly []string) {
	if len(terminalOnly) > 0 {
		hidden := make(map[string]struct{}, len(terminalOnly))
		for _, name := range terminalOnly {
			trimmed := strings.TrimPrefix(strings.TrimSpace(name), "/")
			if trimmed != "" {
				hidden[trimmed] = struct{}{}
			}
		}
		a.Mu.Lock()
		a.terminalSlashCommands = hidden
		a.Mu.Unlock()
	}
	if providerkit.RawKindOf(rawCommands) != providerkit.RawValue {
		return
	}
	entries, err := parseClaudeCommandDescriptors(rawCommands)
	if err != nil {
		slog.Warn("invalid claude initialize commands JSON", "agent_id", a.AgentID(), "error", err)
		return
	}
	a.replaceLiveCommands(entries)
}

func (a *Agent) seedLiveCommandsFromInitNames(names []string) {
	a.Mu.Lock()
	alreadyReady := a.liveCommandsReady
	a.Mu.Unlock()
	if alreadyReady {
		return
	}
	entries := make([]agent.CommandEntry, 0, len(names))
	for _, raw := range names {
		name := strings.TrimPrefix(strings.TrimSpace(raw), "/")
		if name == "" {
			continue
		}
		fastPath := name == "clear" || name == "compact"
		leading := "/" + name + " "
		if name == "clear" {
			leading = "/clear"
		}
		entries = append(entries, agent.CommandEntry{
			Name:            name,
			Kind:            leapmuxv1.AgentCommandKind_AGENT_COMMAND_KIND_COMMAND,
			Source:          leapmuxv1.AgentCommandSource_AGENT_COMMAND_SOURCE_BUILTIN,
			SourceLabel:     "Session",
			LeadingText:     leading,
			Availability:    leapmuxv1.AgentCommandAvailability_AGENT_COMMAND_AVAILABILITY_AVAILABLE,
			UserInvocable:   true,
			FastPathBuiltin: fastPath,
		})
	}
	a.replaceLiveCommands(entries)
}

func (a *Agent) replaceLiveCommands(entries []agent.CommandEntry) {
	a.Mu.Lock()
	filtered := make([]agent.CommandEntry, 0, len(entries))
	hasGoal := false
	for _, entry := range entries {
		if _, hidden := a.terminalSlashCommands[entry.Name]; hidden {
			continue
		}
		if entry.Name == strings.TrimPrefix(claudeGoalCommand, "/") {
			hasGoal = true
		}
		filtered = append(filtered, entry.Clone())
	}
	goalChanged := a.hasGoalCommand != hasGoal || !a.goalCommandKnown
	a.hasGoalCommand = hasGoal
	a.goalCommandKnown = true

	commandsChanged := !a.liveCommandsReady || !claudeCommandsEqual(a.liveCommands, filtered)
	a.liveCommands = filtered
	a.liveCommandsReady = true
	if commandsChanged {
		a.liveCommandsRev++
	}
	snapshot := agent.CloneCommands(filtered)
	sink := a.sink
	a.Mu.Unlock()

	if sink == nil {
		return
	}
	if goalChanged {
		sink.PublishGoalCapabilities()
	}
	if commandsChanged {
		sink.NotifyCommandsChanged(snapshot)
	}
}

func (a *Agent) LiveCommands(_ context.Context) ([]agent.CommandEntry, bool, uint64) {
	a.Mu.Lock()
	defer a.Mu.Unlock()
	if !a.liveCommandsReady {
		return nil, false, a.liveCommandsRev
	}
	return agent.CloneCommands(a.liveCommands), true, a.liveCommandsRev
}

func claudeCommandsEqual(a, b []agent.CommandEntry) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].Name != b[i].Name ||
			a[i].Description != b[i].Description ||
			a[i].ArgumentHint != b[i].ArgumentHint ||
			a[i].Kind != b[i].Kind ||
			a[i].Source != b[i].Source ||
			a[i].SourceLabel != b[i].SourceLabel ||
			a[i].LeadingText != b[i].LeadingText ||
			!slices.Equal(a[i].Aliases, b[i].Aliases) {
			return false
		}
	}
	return true
}
