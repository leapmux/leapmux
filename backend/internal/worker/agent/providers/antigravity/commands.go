package antigravity

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/skills"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/util/repopaths"
)

var _ agent.LiveCommandCatalog = (*Agent)(nil)

func (antigravityProvider) CommandDiscoveryConfig(_ context.Context, q agent.CommandDiscoveryQuery) agent.CommandDiscoveryConfig {
	cfg := agent.DefaultCommandDiscoveryConfig(q)
	var roots []skills.ScanRoot

	if q.HomeDir != "" {
		roots = append(roots, skills.ScanRoot{
			Dir:         filepath.Join(q.HomeDir, ".gemini", "antigravity", "skills"),
			Source:      leapmuxv1.AgentCommandSource_AGENT_COMMAND_SOURCE_USER,
			SourceLabel: "User",
			Kind:        leapmuxv1.AgentCommandKind_AGENT_COMMAND_KIND_SKILL,
		})
	}
	if q.WorkingDir != "" {
		repoRoot, _ := repopaths.GitToplevel(q.WorkingDir)
		if repoRoot == "" {
			repoRoot = q.WorkingDir
		}
		roots = append(roots, skills.ScanRoot{
			Dir:         filepath.Join(q.WorkingDir, ".agent", "skills"),
			Source:      leapmuxv1.AgentCommandSource_AGENT_COMMAND_SOURCE_PROJECT,
			SourceLabel: "Project",
			Kind:        leapmuxv1.AgentCommandKind_AGENT_COMMAND_KIND_SKILL,
			RepoRoot:    repoRoot,
		})
		if repoRoot != "" && repoRoot != q.WorkingDir {
			roots = append(roots, skills.ScanRoot{
				Dir:         filepath.Join(repoRoot, ".agent", "skills"),
				Source:      leapmuxv1.AgentCommandSource_AGENT_COMMAND_SOURCE_PROJECT,
				SourceLabel: "Project",
				Kind:        leapmuxv1.AgentCommandKind_AGENT_COMMAND_KIND_SKILL,
				RepoRoot:    repoRoot,
			})
		}
	}
	cfg.Roots = append(roots, cfg.Roots...)
	return cfg
}

func (a *Agent) LiveCommands(_ context.Context) ([]agent.CommandEntry, bool, uint64) {
	a.Mu.Lock()
	defer a.Mu.Unlock()
	if !a.slashCommandsReady {
		return nil, false, a.slashCommandsRev
	}
	return a.slashCommandEntriesLocked(), true, a.slashCommandsRev
}

func (a *Agent) slashCommandEntriesLocked() []agent.CommandEntry {
	entries := make([]agent.CommandEntry, 0, len(a.slashCommands))
	for _, cmd := range a.slashCommands {
		name := strings.TrimPrefix(strings.TrimSpace(cmd.Name), "/")
		if name == "" {
			continue
		}
		var meta struct {
			Description  string `json:"description"`
			ArgumentHint string `json:"argumentHint"`
		}
		_ = json.Unmarshal(cmd.Info, &meta)
		kind := leapmuxv1.AgentCommandKind_AGENT_COMMAND_KIND_COMMAND
		source := leapmuxv1.AgentCommandSource_AGENT_COMMAND_SOURCE_BUILTIN
		sourceLabel := "Built-in"
		if cmd.Type == "SLASH_COMMAND_TYPE_SKILL" {
			kind = leapmuxv1.AgentCommandKind_AGENT_COMMAND_KIND_SKILL
			source = leapmuxv1.AgentCommandSource_AGENT_COMMAND_SOURCE_USER
			sourceLabel = "Skill"
		}
		entries = append(entries, agent.CommandEntry{
			Name:            name,
			Description:     strings.TrimSpace(meta.Description),
			ArgumentHint:    strings.TrimSpace(meta.ArgumentHint),
			Kind:            kind,
			Source:          source,
			SourceLabel:     sourceLabel,
			SourcePath:      cmd.DefinitionPath,
			LeadingText:     "/" + name + " ",
			Availability:    leapmuxv1.AgentCommandAvailability_AGENT_COMMAND_AVAILABILITY_AVAILABLE,
			UserInvocable:   true,
			FastPathBuiltin: name == "clear" || name == "compact",
		})
	}
	return entries
}

func antigravityCommandsEqual(a, b []agent.CommandEntry) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].Name != b[i].Name ||
			a[i].Description != b[i].Description ||
			a[i].Kind != b[i].Kind ||
			a[i].Source != b[i].Source ||
			a[i].SourcePath != b[i].SourcePath {
			return false
		}
	}
	return true
}
