package qoder

import (
	"context"
	"encoding/json"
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

// qoderDialogBuiltins lists interactive TUI commands that cause fatal input
// errors when dispatched over Qoder's stream-json mode.
var qoderDialogBuiltins = map[string]struct{}{
	"login":          {},
	"logout":         {},
	"vim":            {},
	"theme":          {},
	"terminal-setup": {},
	"ide":            {},
	"bug":            {},
	"doctor":         {},
	"config":         {},
	"status":         {},
	"cost":           {},
	"resume":         {},
	"exit":           {},
	"quit":           {},
}

func (qoderProvider) CommandDiscoveryConfig(_ context.Context, q agent.CommandDiscoveryQuery) agent.CommandDiscoveryConfig {
	cfg := agent.DefaultCommandDiscoveryConfig(q)
	var roots []skills.ScanRoot

	qoderHome := ""
	if v, ok := q.LookupEnv("QODER_HOME"); ok && strings.TrimSpace(v) != "" {
		qoderHome = strings.TrimSpace(v)
	} else if q.HomeDir != "" {
		qoderHome = filepath.Join(q.HomeDir, ".qoder")
	}
	if qoderHome != "" {
		roots = append(roots,
			skills.ScanRoot{
				Dir:         filepath.Join(qoderHome, "skills"),
				Source:      leapmuxv1.AgentCommandSource_AGENT_COMMAND_SOURCE_USER,
				SourceLabel: "User",
				Kind:        leapmuxv1.AgentCommandKind_AGENT_COMMAND_KIND_SKILL,
			},
			skills.ScanRoot{
				Dir:          filepath.Join(qoderHome, "commands"),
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
				Dir:         filepath.Join(q.WorkingDir, ".qoder", "skills"),
				Source:      leapmuxv1.AgentCommandSource_AGENT_COMMAND_SOURCE_PROJECT,
				SourceLabel: "Project",
				Kind:        leapmuxv1.AgentCommandKind_AGENT_COMMAND_KIND_SKILL,
				RepoRoot:    repoRoot,
			},
			skills.ScanRoot{
				Dir:          filepath.Join(q.WorkingDir, ".qoder", "commands"),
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
					Dir:         filepath.Join(repoRoot, ".qoder", "skills"),
					Source:      leapmuxv1.AgentCommandSource_AGENT_COMMAND_SOURCE_PROJECT,
					SourceLabel: "Project",
					Kind:        leapmuxv1.AgentCommandKind_AGENT_COMMAND_KIND_SKILL,
					RepoRoot:    repoRoot,
				},
				skills.ScanRoot{
					Dir:          filepath.Join(repoRoot, ".qoder", "commands"),
					Source:       leapmuxv1.AgentCommandSource_AGENT_COMMAND_SOURCE_PROJECT,
					SourceLabel:  "Project",
					Kind:         leapmuxv1.AgentCommandKind_AGENT_COMMAND_KIND_COMMAND,
					FlatMarkdown: true,
					RepoRoot:     repoRoot,
				},
			)
		}
	}
	cfg.Roots = append(roots, cfg.Roots...)
	return cfg
}

func (a *Agent) observeInitCommands(rawCommands json.RawMessage, slashNames []string) {
	if providerkit.RawKindOf(rawCommands) == providerkit.RawValue {
		if entries, ok := parseQoderCommands(rawCommands); ok {
			a.replaceLiveCommands(entries)
			return
		}
	}
	if len(slashNames) == 0 {
		return
	}
	entries := make([]agent.CommandEntry, 0, len(slashNames))
	for _, raw := range slashNames {
		name := strings.TrimPrefix(strings.TrimSpace(raw), "/")
		if name == "" {
			continue
		}
		if _, blocked := qoderDialogBuiltins[name]; blocked {
			continue
		}
		entries = append(entries, agent.CommandEntry{
			Name:            name,
			Kind:            leapmuxv1.AgentCommandKind_AGENT_COMMAND_KIND_COMMAND,
			Source:          leapmuxv1.AgentCommandSource_AGENT_COMMAND_SOURCE_BUILTIN,
			SourceLabel:     "Session",
			LeadingText:     "/" + name + " ",
			Availability:    leapmuxv1.AgentCommandAvailability_AGENT_COMMAND_AVAILABILITY_AVAILABLE,
			UserInvocable:   true,
			FastPathBuiltin: name == "clear" || name == "compact",
		})
	}
	a.replaceLiveCommands(entries)
}

func (a *Agent) observeCommandsChanged(raw []byte) {
	var frame struct {
		Commands json.RawMessage `json:"commands"`
	}
	if err := json.Unmarshal(raw, &frame); err != nil {
		return
	}
	if providerkit.RawKindOf(frame.Commands) != providerkit.RawValue {
		return
	}
	entries, ok := parseQoderCommands(frame.Commands)
	if !ok {
		return
	}
	a.replaceLiveCommands(entries)
}

func parseQoderCommands(raw json.RawMessage) ([]agent.CommandEntry, bool) {
	var descriptors []struct {
		Name         string   `json:"name"`
		Description  string   `json:"description"`
		ArgumentHint string   `json:"argumentHint"`
		Aliases      []string `json:"aliases"`
		Source       string   `json:"source"`
		Kind         string   `json:"kind"`
	}
	if err := json.Unmarshal(raw, &descriptors); err != nil {
		return nil, false
	}
	entries := make([]agent.CommandEntry, 0, len(descriptors))
	for _, desc := range descriptors {
		name := strings.TrimPrefix(strings.TrimSpace(desc.Name), "/")
		if name == "" {
			continue
		}
		if _, blocked := qoderDialogBuiltins[name]; blocked {
			continue
		}
		source := leapmuxv1.AgentCommandSource_AGENT_COMMAND_SOURCE_USER
		sourceLabel := "Session"
		switch strings.ToLower(strings.TrimSpace(desc.Source)) {
		case "builtin":
			source = leapmuxv1.AgentCommandSource_AGENT_COMMAND_SOURCE_BUILTIN
			sourceLabel = "Built-in"
		case "project":
			source = leapmuxv1.AgentCommandSource_AGENT_COMMAND_SOURCE_PROJECT
			sourceLabel = "Project"
		case "plugin":
			source = leapmuxv1.AgentCommandSource_AGENT_COMMAND_SOURCE_PLUGIN
			sourceLabel = "Plugin"
		}
		kind := leapmuxv1.AgentCommandKind_AGENT_COMMAND_KIND_COMMAND
		if strings.EqualFold(desc.Kind, "skill") {
			kind = leapmuxv1.AgentCommandKind_AGENT_COMMAND_KIND_SKILL
		}
		entries = append(entries, agent.CommandEntry{
			Name:            name,
			Description:     strings.TrimSpace(desc.Description),
			ArgumentHint:    strings.TrimSpace(desc.ArgumentHint),
			Kind:            kind,
			Source:          source,
			SourceLabel:     sourceLabel,
			Aliases:         slices.Clone(desc.Aliases),
			LeadingText:     "/" + name + " ",
			Availability:    leapmuxv1.AgentCommandAvailability_AGENT_COMMAND_AVAILABILITY_AVAILABLE,
			UserInvocable:   true,
			FastPathBuiltin: name == "clear" || name == "compact",
		})
	}
	return entries, true
}

func (a *Agent) replaceLiveCommands(entries []agent.CommandEntry) {
	a.mu.Lock()
	changed := !a.liveCommandsReady || !qoderCommandsEqual(a.liveCommands, entries)
	a.liveCommands = agent.CloneCommands(entries)
	a.liveCommandsReady = true
	if changed {
		a.liveCommandsRev++
	}
	snapshot := agent.CloneCommands(entries)
	sink := a.sink
	a.mu.Unlock()

	if changed && sink != nil {
		sink.NotifyCommandsChanged(snapshot)
	}
}

func (a *Agent) LiveCommands(_ context.Context) ([]agent.CommandEntry, bool, uint64) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if !a.liveCommandsReady {
		return nil, false, a.liveCommandsRev
	}
	return agent.CloneCommands(a.liveCommands), true, a.liveCommandsRev
}

func qoderCommandsEqual(a, b []agent.CommandEntry) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].Name != b[i].Name ||
			a[i].Description != b[i].Description ||
			a[i].ArgumentHint != b[i].ArgumentHint ||
			a[i].Kind != b[i].Kind ||
			a[i].Source != b[i].Source ||
			!slices.Equal(a[i].Aliases, b[i].Aliases) {
			return false
		}
	}
	return true
}
