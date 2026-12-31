package commandcode

import (
	"context"
	"path/filepath"
	"strings"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/skills"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/util/repopaths"
)

func (commandcodeProvider) CommandDiscoveryConfig(_ context.Context, q agent.CommandDiscoveryQuery) agent.CommandDiscoveryConfig {
	cfg := agent.DefaultCommandDiscoveryConfig(q)
	var roots []skills.ScanRoot

	ccHome := ""
	if v, ok := q.LookupEnv("COMMAND_CODE_HOME"); ok && strings.TrimSpace(v) != "" {
		ccHome = strings.TrimSpace(v)
	} else if q.HomeDir != "" {
		ccHome = filepath.Join(q.HomeDir, ".commandcode")
	}
	if ccHome != "" {
		roots = append(roots, skills.ScanRoot{
			Dir:         filepath.Join(ccHome, "skills"),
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
			Dir:         filepath.Join(q.WorkingDir, ".commandcode", "skills"),
			Source:      leapmuxv1.AgentCommandSource_AGENT_COMMAND_SOURCE_PROJECT,
			SourceLabel: "Project",
			Kind:        leapmuxv1.AgentCommandKind_AGENT_COMMAND_KIND_SKILL,
			RepoRoot:    repoRoot,
		})
		if repoRoot != "" && repoRoot != q.WorkingDir {
			roots = append(roots, skills.ScanRoot{
				Dir:         filepath.Join(repoRoot, ".commandcode", "skills"),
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
