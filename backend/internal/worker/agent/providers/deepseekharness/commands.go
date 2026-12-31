package deepseekharness

import (
	"context"
	"path/filepath"
	"strings"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/skills"
	"github.com/leapmux/leapmux/internal/worker/agent"
)

func (deepseekHarnessProvider) CommandDiscoveryConfig(_ context.Context, q agent.CommandDiscoveryQuery) agent.CommandDiscoveryConfig {
	var roots []skills.ScanRoot

	dshHome := ""
	if v, ok := q.LookupEnv("DSH_HOME"); ok && strings.TrimSpace(v) != "" {
		dshHome = strings.TrimSpace(v)
	} else if q.HomeDir != "" {
		dshHome = filepath.Join(q.HomeDir, ".dsh")
	}
	if dshHome != "" {
		roots = append(roots, skills.ScanRoot{
			Dir:         filepath.Join(dshHome, "skills"),
			Source:      leapmuxv1.AgentCommandSource_AGENT_COMMAND_SOURCE_USER,
			SourceLabel: "User",
			Kind:        leapmuxv1.AgentCommandKind_AGENT_COMMAND_KIND_SKILL,
		})
	}
	cfg := agent.DiscoverCommands(q, roots, []skills.ScanRoot{
		{Dir: filepath.Join(".dsh", "skills"), Kind: leapmuxv1.AgentCommandKind_AGENT_COMMAND_KIND_SKILL},
	}, false)
	cfg.Builtins = append(cfg.Builtins,
		agent.CommandEntry{
			Name:          "plan",
			Description:   "Switch to plan mode or manage plan",
			Kind:          leapmuxv1.AgentCommandKind_AGENT_COMMAND_KIND_COMMAND,
			Source:        leapmuxv1.AgentCommandSource_AGENT_COMMAND_SOURCE_BUILTIN,
			SourceLabel:   "Built-in",
			LeadingText:   "/plan ",
			Availability:  leapmuxv1.AgentCommandAvailability_AGENT_COMMAND_AVAILABILITY_AVAILABLE,
			UserInvocable: true,
		},
		agent.CommandEntry{
			Name:          "permission",
			Description:   "Configure session permissions",
			Kind:          leapmuxv1.AgentCommandKind_AGENT_COMMAND_KIND_COMMAND,
			Source:        leapmuxv1.AgentCommandSource_AGENT_COMMAND_SOURCE_BUILTIN,
			SourceLabel:   "Built-in",
			LeadingText:   "/permission ",
			Availability:  leapmuxv1.AgentCommandAvailability_AGENT_COMMAND_AVAILABILITY_AVAILABLE,
			UserInvocable: true,
		},
		agent.CommandEntry{
			Name:          "goal",
			Description:   "Manage session goal",
			Kind:          leapmuxv1.AgentCommandKind_AGENT_COMMAND_KIND_COMMAND,
			Source:        leapmuxv1.AgentCommandSource_AGENT_COMMAND_SOURCE_BUILTIN,
			SourceLabel:   "Built-in",
			LeadingText:   "/goal ",
			Availability:  leapmuxv1.AgentCommandAvailability_AGENT_COMMAND_AVAILABILITY_AVAILABLE,
			UserInvocable: true,
		},
	)
	return cfg
}

func (deepseekHarnessProvider) CanSteerCommand(text string, live []agent.CommandEntry) bool {
	token, _, ok := agent.LeadingSlashCommand(text)
	return (ok && localHarnessCommand(token)) || agent.DefaultCanSteerCommand(text, live)
}

func localHarnessCommand(token string) bool {
	return token == "plan" || token == "permission" || token == "goal"
}
