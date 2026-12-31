package zcode

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/skills"
	"github.com/leapmux/leapmux/internal/util/shellwrap"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/internal/launch"
	"github.com/leapmux/leapmux/internal/worker/terminal"
	"github.com/leapmux/leapmux/util/repopaths"
)

const (
	zcodeMethodSkillsReferenceCatalog = "skills/referenceCatalog"
	zcodeSessionlessProbeTimeout      = 4 * time.Second
)

var _ agent.SessionlessCommandProber = zcodeProvider{}

func (zcodeProvider) CommandDiscoveryConfig(_ context.Context, q agent.CommandDiscoveryQuery) agent.CommandDiscoveryConfig {
	cfg := agent.DefaultCommandDiscoveryConfig(q)
	var roots []skills.ScanRoot

	zcodeHome := ""
	if v, ok := q.LookupEnv("ZCODE_HOME"); ok && strings.TrimSpace(v) != "" {
		zcodeHome = strings.TrimSpace(v)
	} else if q.HomeDir != "" {
		zcodeHome = filepath.Join(q.HomeDir, ".zcode")
	}
	if zcodeHome != "" {
		roots = append(roots,
			skills.ScanRoot{
				Dir:         filepath.Join(zcodeHome, "skills"),
				Source:      leapmuxv1.AgentCommandSource_AGENT_COMMAND_SOURCE_USER,
				SourceLabel: "User",
				Kind:        leapmuxv1.AgentCommandKind_AGENT_COMMAND_KIND_SKILL,
			},
			skills.ScanRoot{
				Dir:          filepath.Join(zcodeHome, "commands"),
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
				Dir:         filepath.Join(q.WorkingDir, ".zcode", "skills"),
				Source:      leapmuxv1.AgentCommandSource_AGENT_COMMAND_SOURCE_PROJECT,
				SourceLabel: "Project",
				Kind:        leapmuxv1.AgentCommandKind_AGENT_COMMAND_KIND_SKILL,
				RepoRoot:    repoRoot,
			},
			skills.ScanRoot{
				Dir:          filepath.Join(q.WorkingDir, ".zcode", "commands"),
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
					Dir:         filepath.Join(repoRoot, ".zcode", "skills"),
					Source:      leapmuxv1.AgentCommandSource_AGENT_COMMAND_SOURCE_PROJECT,
					SourceLabel: "Project",
					Kind:        leapmuxv1.AgentCommandKind_AGENT_COMMAND_KIND_SKILL,
					RepoRoot:    repoRoot,
				},
				skills.ScanRoot{
					Dir:          filepath.Join(repoRoot, ".zcode", "commands"),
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

// ProbeSessionlessCommands queries ZCode's `skills/referenceCatalog` when a ZCode
// binary is installed, returning (nil, false, nil) on missing binary or unsupported server.
func (zcodeProvider) ProbeSessionlessCommands(ctx context.Context, q agent.CommandDiscoveryQuery) ([]agent.CommandEntry, bool, error) {
	if strings.TrimSpace(q.WorkingDir) == "" {
		return nil, false, nil
	}
	probeCtx, cancel := context.WithTimeout(ctx, zcodeSessionlessProbeTimeout)
	defer cancel()

	// ZCode starts its app-server per session; when unavailable, fall back cleanly to disk roots.
	raw, ok := probeZCodeReferenceCatalog(probeCtx, q)
	if !ok {
		return nil, false, nil
	}
	entries := parseZCodeReferenceCatalog(raw)
	if len(entries) == 0 {
		return nil, false, nil
	}
	return entries, true, nil
}

func probeZCodeReferenceCatalog(ctx context.Context, q agent.CommandDiscoveryQuery) (json.RawMessage, bool) {
	shell := q.ShellPath
	if shell == "" {
		shell = terminal.ResolveDefaultShell()
	}
	opts := agent.Options{
		AgentID:        "zcode-skills-probe",
		WorkingDir:     q.WorkingDir,
		AdditionalDirs: slices.Clone(q.AdditionalDirs),
		HomeDir:        q.HomeDir,
		Shell:          shell,
		LoginShell:     q.UseLoginShell,
		Options:        q.Options,
		StartupTimeout: zcodeSessionlessProbeTimeout,
		APITimeout:     zcodeSessionlessProbeTimeout,
	}
	if len(q.Env) > 0 {
		keys := make([]string, 0, len(q.Env))
		for k := range q.Env {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			opts.ExtraEnv = append(opts.ExtraEnv, k+"="+q.Env[k])
		}
	}
	p, err := prepareZCodeAgent(ctx, opts, agent.NewProviderServices(agent.NopServiceFacets{}))
	if err != nil {
		if !errors.Is(err, shellwrap.ErrNoCandidate) && !errors.Is(err, launch.ErrProviderMissing) {
			slog.Debug("zcode skills/referenceCatalog prepare unavailable", "error", err)
		}
		return nil, false
	}
	cleanup, err := connectZCodeSession(ctx, p.agent, p.stdout, p.stderr, opts)
	if err != nil {
		slog.Debug("zcode skills/referenceCatalog connect unavailable", "error", err)
		return nil, false
	}
	defer cleanup()

	return p.agent.queryReferenceCatalog(ctx, opts.EffectiveAPITimeout())
}

func (a *Agent) queryReferenceCatalog(ctx context.Context, timeout time.Duration) (json.RawMessage, bool) {
	params := map[string]any{
		"workspace": a.workspace,
	}
	a.Mu.Lock()
	sessionID := a.sessionID
	a.Mu.Unlock()
	if sessionID != "" {
		params["sessionId"] = sessionID
	}
	raw, err := a.sendZCodeRequestContext(ctx, zcodeMethodSkillsReferenceCatalog, params, timeout)
	if err != nil {
		slog.Debug("zcode skills/referenceCatalog unavailable", "error", err)
		return nil, false
	}
	return raw, true
}

func parseZCodeReferenceCatalog(raw json.RawMessage) []agent.CommandEntry {
	var resp struct {
		Skills []struct {
			Name        string `json:"name"`
			Description string `json:"description"`
			Path        string `json:"path"`
			Scope       string `json:"scope"`
		} `json:"skills"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil {
		return nil
	}
	entries := make([]agent.CommandEntry, 0, len(resp.Skills))
	for _, sk := range resp.Skills {
		name := strings.TrimPrefix(strings.TrimSpace(sk.Name), "/")
		if name == "" {
			continue
		}
		src := leapmuxv1.AgentCommandSource_AGENT_COMMAND_SOURCE_USER
		srcLabel := "User"
		if strings.EqualFold(sk.Scope, "project") {
			src = leapmuxv1.AgentCommandSource_AGENT_COMMAND_SOURCE_PROJECT
			srcLabel = "Project"
		}
		entries = append(entries, agent.CommandEntry{
			Name:          name,
			Description:   strings.TrimSpace(sk.Description),
			Kind:          leapmuxv1.AgentCommandKind_AGENT_COMMAND_KIND_SKILL,
			Source:        src,
			SourceLabel:   srcLabel,
			SourcePath:    sk.Path,
			LeadingText:   "/" + name + " ",
			Availability:  leapmuxv1.AgentCommandAvailability_AGENT_COMMAND_AVAILABILITY_AVAILABLE,
			UserInvocable: true,
		})
	}
	return entries
}
