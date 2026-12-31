package ohmypi

import (
	"context"
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/memory"
	"github.com/leapmux/leapmux/internal/skills"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
	"github.com/leapmux/leapmux/util/repopaths"
)

var _ agent.LiveCommandCatalog = (*Agent)(nil)

func (ompProvider) CommandDiscoveryConfig(_ context.Context, q agent.CommandDiscoveryQuery) agent.CommandDiscoveryConfig {
	cfg := agent.DefaultCommandDiscoveryConfig(q)
	var roots []skills.ScanRoot

	ompDir := ""
	if v, ok := q.LookupEnv("OMP_CODING_AGENT_DIR"); ok && strings.TrimSpace(v) != "" {
		ompDir = strings.TrimSpace(v)
	} else if q.HomeDir != "" {
		ompDir = filepath.Join(q.HomeDir, ".omp", "agent")
	}
	if ompDir != "" {
		roots = append(roots,
			skills.ScanRoot{
				Dir:         filepath.Join(ompDir, "skills"),
				Source:      leapmuxv1.AgentCommandSource_AGENT_COMMAND_SOURCE_USER,
				SourceLabel: "User",
				Kind:        leapmuxv1.AgentCommandKind_AGENT_COMMAND_KIND_SKILL,
			},
			skills.ScanRoot{
				Dir:          filepath.Join(ompDir, "commands"),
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
				Dir:         filepath.Join(q.WorkingDir, ".omp", "skills"),
				Source:      leapmuxv1.AgentCommandSource_AGENT_COMMAND_SOURCE_PROJECT,
				SourceLabel: "Project",
				Kind:        leapmuxv1.AgentCommandKind_AGENT_COMMAND_KIND_SKILL,
				RepoRoot:    repoRoot,
			},
			skills.ScanRoot{
				Dir:          filepath.Join(q.WorkingDir, ".omp", "commands"),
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
					Dir:         filepath.Join(repoRoot, ".omp", "skills"),
					Source:      leapmuxv1.AgentCommandSource_AGENT_COMMAND_SOURCE_PROJECT,
					SourceLabel: "Project",
					Kind:        leapmuxv1.AgentCommandKind_AGENT_COMMAND_KIND_SKILL,
					RepoRoot:    repoRoot,
				},
				skills.ScanRoot{
					Dir:          filepath.Join(repoRoot, ".omp", "commands"),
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
	cfg.LeadingFormat = func(e skills.DiscoveredEntry) string {
		if e.Kind == leapmuxv1.AgentCommandKind_AGENT_COMMAND_KIND_SKILL {
			return "/skill:" + e.Name + " "
		}
		return "/" + e.Name + " "
	}
	return cfg
}

func (a *Agent) observeAvailableCommands(raw []byte) {
	var frame struct {
		Commands []struct {
			Name         string `json:"name"`
			Description  string `json:"description"`
			ArgumentHint string `json:"argumentHint"`
			Source       string `json:"source"`
			Path         string `json:"path"`
			Location     string `json:"location"`
		} `json:"commands"`
	}
	if json.Unmarshal(raw, &frame) != nil {
		return
	}
	ready := false
	entries := make([]agent.CommandEntry, 0, len(frame.Commands))
	for _, cmd := range frame.Commands {
		name := strings.TrimPrefix(strings.TrimSpace(cmd.Name), "/")
		if name == "" {
			continue
		}
		if cmd.Source == "extension" && name == a.steerBridge.Capability {
			ready = true
			continue
		}
		kind := leapmuxv1.AgentCommandKind_AGENT_COMMAND_KIND_COMMAND
		source := leapmuxv1.AgentCommandSource_AGENT_COMMAND_SOURCE_BUILTIN
		sourceLabel := "Built-in"
		leading := "/" + name + " "
		var aliases []string
		switch strings.ToLower(strings.TrimSpace(cmd.Source)) {
		case "skill":
			kind = leapmuxv1.AgentCommandKind_AGENT_COMMAND_KIND_SKILL
			skillName := strings.TrimPrefix(name, "skill:")
			name = skillName
			leading = "/skill:" + skillName + " "
			aliases = []string{"skill:" + skillName}
			if strings.EqualFold(cmd.Location, "project") {
				source = leapmuxv1.AgentCommandSource_AGENT_COMMAND_SOURCE_PROJECT
				sourceLabel = "Project"
			} else {
				source = leapmuxv1.AgentCommandSource_AGENT_COMMAND_SOURCE_USER
				sourceLabel = "User"
			}
		case "extension":
			source = leapmuxv1.AgentCommandSource_AGENT_COMMAND_SOURCE_EXTENSION
			sourceLabel = "Extension"
		case "prompt":
			kind = leapmuxv1.AgentCommandKind_AGENT_COMMAND_KIND_PROMPT
			source = leapmuxv1.AgentCommandSource_AGENT_COMMAND_SOURCE_USER
			sourceLabel = "User"
		}
		entries = append(entries, agent.CommandEntry{
			Name:            name,
			Description:     strings.TrimSpace(cmd.Description),
			ArgumentHint:    strings.TrimSpace(cmd.ArgumentHint),
			Kind:            kind,
			Source:          source,
			SourceLabel:     sourceLabel,
			SourcePath:      cmd.Path,
			Aliases:         aliases,
			LeadingText:     leading,
			Availability:    leapmuxv1.AgentCommandAvailability_AGENT_COMMAND_AVAILABILITY_AVAILABLE,
			UserInvocable:   true,
			FastPathBuiltin: name == "clear" || name == "compact",
		})
	}

	a.Mu.Lock()
	a.steerBridgeReady = ready
	changed := !a.liveCommandsReady || !ompCommandsEqual(a.liveCommands, entries)
	a.liveCommands = agent.CloneCommands(entries)
	a.liveCommandsReady = true
	if changed {
		a.liveCommandsRev++
	}
	snapshot := agent.CloneCommands(entries)
	sink := a.sink
	a.Mu.Unlock()

	if changed && sink != nil {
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

func (a *Agent) formatInputContent(input agent.Input) string {
	if input.Memory != "" {
		a.Mu.Lock()
		known := agent.CommandNames(a.liveCommands)
		a.Mu.Unlock()
		if agent.DefaultIsCommandText(input.Text, known) {
			return providerkit.AppendInertMemory(input, memory.AnyReference)
		}
	}
	return providerkit.JoinInertMemory(input, memory.AnyReference)
}

func ompCommandsEqual(a, b []agent.CommandEntry) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].Name != b[i].Name ||
			a[i].Description != b[i].Description ||
			a[i].Kind != b[i].Kind ||
			a[i].Source != b[i].Source ||
			a[i].LeadingText != b[i].LeadingText ||
			!slices.Equal(a[i].Aliases, b[i].Aliases) {
			return false
		}
	}
	return true
}
