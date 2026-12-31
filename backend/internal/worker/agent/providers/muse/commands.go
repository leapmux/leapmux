package muse

import (
	"context"
	"encoding/json"
	"fmt"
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

const (
	museMethodSkillList = "skill/list"
	museSkillsWorkKey   = "skills"
)

func (museProvider) CommandDiscoveryConfig(_ context.Context, q agent.CommandDiscoveryQuery) agent.CommandDiscoveryConfig {
	cfg := agent.DefaultCommandDiscoveryConfig(q)
	var roots []skills.ScanRoot

	museHome := ""
	if v, ok := q.LookupEnv("MUSE_HOME"); ok && strings.TrimSpace(v) != "" {
		museHome = strings.TrimSpace(v)
	} else if q.HomeDir != "" {
		museHome = filepath.Join(q.HomeDir, ".muse")
	}
	if museHome != "" {
		roots = append(roots, skills.ScanRoot{
			Dir:         filepath.Join(museHome, "skills"),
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
			Dir:         filepath.Join(q.WorkingDir, ".muse", "skills"),
			Source:      leapmuxv1.AgentCommandSource_AGENT_COMMAND_SOURCE_PROJECT,
			SourceLabel: "Project",
			Kind:        leapmuxv1.AgentCommandKind_AGENT_COMMAND_KIND_SKILL,
			RepoRoot:    repoRoot,
		})
		if repoRoot != "" && repoRoot != q.WorkingDir {
			roots = append(roots, skills.ScanRoot{
				Dir:         filepath.Join(repoRoot, ".muse", "skills"),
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

func (a *Agent) refreshSkillsInBackground() {
	if a.connection == nil || a.IsStopped() {
		return
	}
	a.skillsWork.Run(museSkillsWorkKey, a.refreshSkillsCatalog)
}

func (a *Agent) ensureSkillsLoaded() {
	a.stateMu.Lock()
	attempted := a.liveCommandsReady || a.skillsAttempted
	a.stateMu.Unlock()
	if attempted || a.connection == nil || a.IsStopped() {
		return
	}
	a.refreshSkillsCatalog()
}

func (a *Agent) refreshSkillsCatalog() {
	if a.connection == nil || a.IsStopped() {
		return
	}
	params := map[string]any{}
	if a.opts.WorkingDir != "" {
		params["cwd"] = a.opts.WorkingDir
	}
	raw, err := a.request(museMethodSkillList, params, a.APITimeout(), nil)
	if err != nil {
		slog.Debug("muse skill/list unavailable", "agent_id", a.AgentID(), "error", err)
		a.stateMu.Lock()
		a.skillsAttempted = true
		a.stateMu.Unlock()
		return
	}
	entries := parseMuseSkillList(raw)
	a.replaceLiveSkills(entries)
}

func (a *Agent) replaceLiveSkills(entries []agent.CommandEntry) {
	a.stateMu.Lock()
	if a.seenSkills == nil {
		a.seenSkills = make(map[string]struct{})
	}
	for _, entry := range entries {
		a.seenSkills[entry.Name] = struct{}{}
	}
	changed := !a.liveCommandsReady || !museCommandsEqual(a.liveCommands, entries)
	a.liveCommands = agent.CloneCommands(entries)
	a.liveCommandsReady = true
	a.skillsAttempted = true
	if changed {
		a.liveCommandsRev++
	}
	snapshot := agent.CloneCommands(entries)
	sink := a.sink
	a.stateMu.Unlock()

	if changed && sink != nil {
		sink.NotifyCommandsChanged(snapshot)
	}
}

func (a *Agent) LiveCommands(_ context.Context) ([]agent.CommandEntry, bool, uint64) {
	a.stateMu.Lock()
	defer a.stateMu.Unlock()
	if !a.liveCommandsReady {
		return nil, false, a.liveCommandsRev
	}
	return agent.CloneCommands(a.liveCommands), true, a.liveCommandsRev
}

func (a *Agent) tryBuildSkillInputParts(message agent.Input, steer bool) (bool, []inputPart, error) {
	token, args, ok := agent.LeadingSlashCommand(message.Text)
	if !ok {
		return false, nil, nil
	}
	a.stateMu.Lock()
	var matched *agent.CommandEntry
	for i := range a.liveCommands {
		if a.liveCommands[i].Name == token {
			cp := a.liveCommands[i].Clone()
			matched = &cp
			break
		}
	}
	_, wasSeen := a.seenSkills[token]
	a.stateMu.Unlock()

	if matched == nil {
		if wasSeen {
			return true, nil, fmt.Errorf("muse skill /%s is no longer available", token)
		}
		return false, nil, nil
	}
	if steer {
		return true, nil, agent.ErrSteeringUnsupported
	}
	if len(message.Attachments) > 0 {
		return true, nil, fmt.Errorf("muse skill /%s does not accept attachments alongside a skill item", matched.Name)
	}

	parts := []inputPart{{
		Type: "skill",
		Name: matched.Name,
		Path: matched.SourcePath,
	}}
	trailing := providerkit.JoinMemory(agent.Input{Text: args, Memory: message.Memory})
	if trailing != "" {
		parts = append(parts, inputPart{
			Type: "text",
			Text: &trailing,
		})
	}
	return true, parts, nil
}

func parseMuseSkillList(raw json.RawMessage) []agent.CommandEntry {
	var resp struct {
		Skills []struct {
			Name        string `json:"name"`
			Description string `json:"description"`
			Path        string `json:"path"`
			Scope       string `json:"scope"`
			Enabled     *bool  `json:"enabled"`
		} `json:"skills"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil {
		return nil
	}
	entries := make([]agent.CommandEntry, 0, len(resp.Skills))
	for _, sk := range resp.Skills {
		if sk.Enabled != nil && !*sk.Enabled {
			continue
		}
		name := strings.TrimPrefix(strings.TrimSpace(sk.Name), "/")
		if name == "" {
			continue
		}
		src := leapmuxv1.AgentCommandSource_AGENT_COMMAND_SOURCE_USER
		srcLabel := "User"
		if strings.EqualFold(sk.Scope, "project") || strings.EqualFold(sk.Scope, "repo") {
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

func museCommandsEqual(a, b []agent.CommandEntry) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].Name != b[i].Name ||
			a[i].Description != b[i].Description ||
			a[i].Source != b[i].Source ||
			a[i].SourcePath != b[i].SourcePath ||
			!slices.Equal(a[i].Aliases, b[i].Aliases) {
			return false
		}
	}
	return true
}
