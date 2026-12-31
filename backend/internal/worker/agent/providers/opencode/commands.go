package opencode

import (
	"context"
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
	"github.com/leapmux/leapmux/util/repopaths"
)

func (opencodeProvider) CommandDiscoveryConfig(_ context.Context, q agent.CommandDiscoveryQuery) agent.CommandDiscoveryConfig {
	cfg := agent.DefaultCommandDiscoveryConfig(q)
	var roots []skills.ScanRoot

	configDir := ""
	if v, ok := q.LookupEnv("OPENCODE_CONFIG_DIR"); ok && strings.TrimSpace(v) != "" {
		configDir = strings.TrimSpace(v)
	} else if q.HomeDir != "" {
		configDir = filepath.Join(q.HomeDir, ".config", "opencode")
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
				Dir:         filepath.Join(q.WorkingDir, ".opencode", "skills"),
				Source:      leapmuxv1.AgentCommandSource_AGENT_COMMAND_SOURCE_PROJECT,
				SourceLabel: "Project",
				Kind:        leapmuxv1.AgentCommandKind_AGENT_COMMAND_KIND_SKILL,
				RepoRoot:    repoRoot,
			},
			skills.ScanRoot{
				Dir:          filepath.Join(q.WorkingDir, ".opencode", "commands"),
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
					Dir:         filepath.Join(repoRoot, ".opencode", "skills"),
					Source:      leapmuxv1.AgentCommandSource_AGENT_COMMAND_SOURCE_PROJECT,
					SourceLabel: "Project",
					Kind:        leapmuxv1.AgentCommandKind_AGENT_COMMAND_KIND_SKILL,
					RepoRoot:    repoRoot,
				},
				skills.ScanRoot{
					Dir:          filepath.Join(repoRoot, ".opencode", "commands"),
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

func (a *Agent) LiveCommands(_ context.Context) ([]agent.CommandEntry, bool, uint64) {
	a.Mu.Lock()
	defer a.Mu.Unlock()
	if !a.liveCommandsReady {
		return nil, false, a.liveCommandsRev
	}
	return agent.CloneCommands(a.liveCommands), true, a.liveCommandsRev
}

func (a *Agent) applyLiveCommands(entries []agent.CommandEntry, loaded bool) ([]agent.CommandEntry, bool) {
	a.Mu.Lock()
	defer a.Mu.Unlock()
	return a.applyLiveCommandsLocked(entries, loaded)
}

func (a *Agent) applyLiveCommandsLocked(entries []agent.CommandEntry, loaded bool) ([]agent.CommandEntry, bool) {
	if !loaded {
		return nil, false
	}
	if a.seenCommands == nil {
		a.seenCommands = make(map[string]struct{}, len(entries))
	}
	for _, entry := range entries {
		a.seenCommands[entry.Name] = struct{}{}
	}
	if a.liveCommandsReady && openCodeCommandsEqual(a.liveCommands, entries) {
		return nil, false
	}
	a.liveCommands = agent.CloneCommands(entries)
	a.liveCommandsReady = true
	a.liveCommandsRev++
	return agent.CloneCommands(entries), true
}

func (a *Agent) syncLiveCommandsFromSession(entries []agent.CommandEntry, loaded bool) {
	snapshot, changed := a.applyLiveCommands(entries, loaded)
	if changed && a.sink != nil {
		a.sink.NotifyCommandsChanged(snapshot)
	}
}

func loadOpenCodeLiveCommands(ctx context.Context, rpc openCodeRPC) ([]agent.CommandEntry, bool) {
	if rpc.endpoint == nil {
		return nil, false
	}
	var (
		entries   []agent.CommandEntry
		seen      = make(map[string]struct{})
		loadedAny bool
	)
	if cmds, ok, err := rpc.listCommands(ctx); err == nil && ok {
		loadedAny = true
		for _, c := range cmds {
			entry, valid := openCodeDescriptorToEntry(c, leapmuxv1.AgentCommandKind_AGENT_COMMAND_KIND_COMMAND)
			if !valid {
				continue
			}
			seen[entry.Name] = struct{}{}
			entries = append(entries, entry)
		}
	} else if err != nil {
		slog.Debug("opencode /api/command unavailable", "error", err)
	}
	if sks, ok, err := rpc.listSkills(ctx); err == nil && ok {
		loadedAny = true
		for _, s := range sks {
			entry, valid := openCodeDescriptorToEntry(s, leapmuxv1.AgentCommandKind_AGENT_COMMAND_KIND_SKILL)
			if !valid {
				continue
			}
			if _, dup := seen[entry.Name]; dup {
				continue
			}
			seen[entry.Name] = struct{}{}
			entries = append(entries, entry)
		}
	} else if err != nil {
		slog.Debug("opencode /api/skill unavailable", "error", err)
	}
	return entries, loadedAny
}

func openCodeDescriptorToEntry(desc openCodeCommandDescriptor, kind leapmuxv1.AgentCommandKind) (agent.CommandEntry, bool) {
	name := strings.TrimPrefix(strings.TrimSpace(desc.Name), "/")
	if name == "" {
		return agent.CommandEntry{}, false
	}
	source := leapmuxv1.AgentCommandSource_AGENT_COMMAND_SOURCE_USER
	sourceLabel := "User"
	switch strings.ToLower(strings.TrimSpace(desc.Source)) {
	case "builtin":
		source = leapmuxv1.AgentCommandSource_AGENT_COMMAND_SOURCE_BUILTIN
		sourceLabel = "Built-in"
	case "project", "repo":
		source = leapmuxv1.AgentCommandSource_AGENT_COMMAND_SOURCE_PROJECT
		sourceLabel = "Project"
	case "plugin":
		source = leapmuxv1.AgentCommandSource_AGENT_COMMAND_SOURCE_PLUGIN
		sourceLabel = "Plugin"
	}
	return agent.CommandEntry{
		Name:            name,
		Description:     strings.TrimSpace(desc.Description),
		ArgumentHint:    strings.TrimSpace(desc.Hint),
		Kind:            kind,
		Source:          source,
		SourceLabel:     sourceLabel,
		SourcePath:      desc.Path,
		LeadingText:     "/" + name + " ",
		Availability:    leapmuxv1.AgentCommandAvailability_AGENT_COMMAND_AVAILABILITY_AVAILABLE,
		UserInvocable:   true,
		FastPathBuiltin: name == "clear" || name == "compact",
	}, true
}

func (s *openCodeSessionRuntime) setLiveCommandsLocked(entries []agent.CommandEntry) {
	if s.seenCommands == nil {
		s.seenCommands = make(map[string]struct{}, len(entries))
	}
	live := make(map[string]agent.CommandEntry, len(entries))
	for _, entry := range entries {
		live[entry.Name] = entry.Clone()
		s.seenCommands[entry.Name] = struct{}{}
	}
	s.liveCommands = live
	s.commandsLoaded = true
}

// trySubmitCommand checks whether input.Text leads with a recognized OpenCode
// slash command (before JoinMemory) and routes it through POST /api/session/<id>/command.
func (s *openCodeSessionRuntime) trySubmitCommand(input agent.Input, options openCodeInputOptions) (handled bool, receipt agent.NativeInputReceipt, err error, recoverAfter bool) {
	token, args, ok := agent.LeadingSlashCommand(input.Text)
	if !ok {
		return false, agent.NativeInputReceipt{}, nil, false
	}

	s.mu.Lock()
	loaded := s.commandsLoaded
	s.mu.Unlock()
	if !loaded {
		entries, ok := loadOpenCodeLiveCommands(s.ctx, s.rpc)
		s.mu.Lock()
		if ok {
			s.setLiveCommandsLocked(entries)
		} else {
			s.commandsLoaded = true
		}
		s.mu.Unlock()
		if s.onCommandsLoaded != nil {
			s.onCommandsLoaded(entries, ok)
		}
	}

	s.mu.Lock()
	if err := providerkit.CheckInputSession(options.expected, s.id); err != nil {
		s.mu.Unlock()
		return true, agent.NativeInputReceipt{}, err, false
	}
	entry, isLive := s.liveCommands[token]
	_, wasSeen := s.seenCommands[token]
	s.mu.Unlock()

	if !isLive {
		if wasSeen {
			return true, agent.NativeInputReceipt{}, fmt.Errorf("opencode command /%s is no longer available", token), false
		}
		return false, agent.NativeInputReceipt{}, nil, false
	}

	// Rule 1: reject steering on /command.
	if options.queueSteer != nil {
		return true, agent.NativeInputReceipt{}, agent.ErrSteeringUnsupported, false
	}
	// Rule 2: explicitly reject non-empty attachments.
	if len(input.Attachments) > 0 {
		return true, agent.NativeInputReceipt{}, fmt.Errorf("opencode command /%s does not accept attachments", entry.Name), false
	}

	s.mu.Lock()
	if err := s.checkInputActivityLocked(false); err != nil {
		s.mu.Unlock()
		return true, agent.NativeInputReceipt{}, err, false
	}
	previous := s.turnStateLocked()
	seq := s.claimTurnSequence()
	if seq == 0 {
		s.mu.Unlock()
		return true, agent.NativeInputReceipt{}, agent.ErrInputSessionChanged, false
	}
	sessionID := s.id
	s.active = true
	s.activityVersion++
	version := s.activityVersion
	state := s.turnStateLocked()
	s.mu.Unlock()

	// Rule 3: do not register s.admissions, s.replyInputs, or s.steers for /command.
	s.publishState(state, seq)

	cmdText := args
	if input.Memory != "" {
		cmdText = providerkit.AppendMemory(agent.Input{Text: args, Memory: input.Memory})
	}
	err = s.rpc.command(s.ctx, sessionID, openCodeCommandRequest{
		Name: entry.Name,
		Text: cmdText,
	})
	if err != nil {
		if !openCodeDeliveryUncertain(err) {
			s.mu.Lock()
			if s.activityVersion == version {
				s.active, s.compacting = previous.Active, !previous.Steerable && previous.Active
				s.activityVersion++
			}
			rollbackState, rollbackSeq := s.turnStateLocked(), s.claimTurnSequence()
			s.mu.Unlock()
			s.publishState(rollbackState, rollbackSeq)
			return true, agent.NativeInputReceipt{}, err, false
		}
		// Rule 4: on HTTP delivery uncertainty, reconcile optimistic s.active via activeSessions
		// (without inputAdmitted) before returning ErrDeliveryUncertain.
		active, activityErr := s.rpc.activeSessions(s.ctx)
		if activityErr == nil {
			s.mu.Lock()
			if s.activityVersion == version {
				s.active, s.compacting = active[s.id], false
				s.activityVersion++
			}
			reconciledState, reconciledSeq := s.turnStateLocked(), s.claimTurnSequence()
			s.mu.Unlock()
			s.publishState(reconciledState, reconciledSeq)
		}
		return true, agent.NativeInputReceipt{}, fmt.Errorf("%w: OpenCode did not confirm command delivery: %w", agent.ErrDeliveryUncertain, errors.Join(err, activityErr)), true
	}

	// Rule 5: check activeSessions; if idle, re-check s.activityVersion == version
	// under s.mu.Lock() before clearing s.active, publishing idle, and returning CompletedWithoutTurn.
	active, activityErr := s.rpc.activeSessions(s.ctx)
	if activityErr == nil && !active[sessionID] {
		s.mu.Lock()
		var (
			cleared   bool
			idleState agent.TurnState
			idleSeq   uint64
		)
		if s.activityVersion == version {
			s.active = false
			s.compacting = false
			s.activityVersion++
			cleared = true
			idleState, idleSeq = s.turnStateLocked(), s.claimTurnSequence()
		}
		s.mu.Unlock()
		if cleared {
			s.publishState(idleState, idleSeq)
			return true, agent.NativeInputReceipt{
				SessionID:            sessionID,
				InputID:              id.Generate(),
				CompletedWithoutTurn: true,
			}, nil, false
		}
	}

	return true, agent.NativeInputReceipt{
		SessionID: sessionID,
		InputID:   id.Generate(),
	}, nil, false
}

func openCodeCommandsEqual(a, b []agent.CommandEntry) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].Name != b[i].Name ||
			a[i].Description != b[i].Description ||
			a[i].ArgumentHint != b[i].ArgumentHint ||
			a[i].Kind != b[i].Kind ||
			a[i].Source != b[i].Source ||
			a[i].SourcePath != b[i].SourcePath ||
			!slices.Equal(a[i].Aliases, b[i].Aliases) {
			return false
		}
	}
	return true
}
