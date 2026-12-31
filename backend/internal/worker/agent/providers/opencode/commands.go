package opencode

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/skills"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
)

func (opencodeProvider) CommandDiscoveryConfig(_ context.Context, q agent.CommandDiscoveryQuery) agent.CommandDiscoveryConfig {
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
	return agent.DiscoverCommands(q, roots, []skills.ScanRoot{
		{Dir: filepath.Join(".opencode", "skills"), Kind: leapmuxv1.AgentCommandKind_AGENT_COMMAND_KIND_SKILL},
		{Dir: filepath.Join(".opencode", "commands"), Kind: leapmuxv1.AgentCommandKind_AGENT_COMMAND_KIND_COMMAND, FlatMarkdown: true},
	}, false)
}

// All sessions of the same server use the same command and skill lists.
// Serialize refreshes, but leave readers free to use the last complete data.
type openCodeCommands struct {
	refreshMu        sync.Mutex
	mu               sync.RWMutex
	commands, skills []agent.CommandEntry
	entries          []agent.CommandEntry
	seen             map[string]bool
	ready, complete  bool
	revision         uint64
}

func (a *Agent) LiveCommands(_ context.Context) ([]agent.CommandEntry, bool, uint64) {
	c := &a.commands
	c.mu.RLock()
	defer c.mu.RUnlock()
	return agent.CloneCommands(c.entries), c.ready, c.revision
}

func (a *Agent) scheduleCommandRefresh(ctx context.Context) {
	a.commandWork.Run("catalog", func() { a.commands.load(ctx, a.rpc, a.sink, true) })
}

func (c *openCodeCommands) load(ctx context.Context, rpc openCodeRPC, sink agent.ProviderServices, refresh bool) {
	if rpc.endpoint == nil {
		return
	}
	c.refreshMu.Lock()
	defer c.refreshMu.Unlock()
	if !refresh && c.complete {
		return
	}
	var commands, skills []openCodeCommandDescriptor
	var haveCommands, haveSkills bool
	var commandErr, skillErr error
	var wg sync.WaitGroup
	wg.Go(func() { commands, haveCommands, commandErr = rpc.listCommands(ctx) })
	wg.Go(func() { skills, haveSkills, skillErr = rpc.listSkills(ctx) })
	wg.Wait()
	c.complete = commandErr == nil && skillErr == nil
	if !c.complete {
		slog.Debug("OpenCode catalog read failed", "error", errors.Join(commandErr, skillErr))
	}
	if !haveCommands && !haveSkills {
		return
	}
	parse := func(rows []openCodeCommandDescriptor, kind leapmuxv1.AgentCommandKind) []agent.CommandEntry {
		var entries []agent.CommandEntry
		for _, row := range rows {
			if entry, ok := openCodeDescriptorToEntry(row, kind); ok {
				entries = append(entries, entry)
			}
		}
		return entries
	}
	if commandErr == nil {
		c.commands = parse(commands, leapmuxv1.AgentCommandKind_AGENT_COMMAND_KIND_COMMAND)
	}
	if skillErr == nil {
		c.skills = parse(skills, leapmuxv1.AgentCommandKind_AGENT_COMMAND_KIND_SKILL)
	}
	var merged []agent.CommandEntry
	current := make(map[string]bool)
	for _, list := range [][]agent.CommandEntry{c.commands, c.skills} {
		for _, entry := range list {
			if !current[entry.Name] {
				current[entry.Name] = true
				merged = append(merged, entry)
			}
		}
	}
	c.mu.Lock()
	changed := !c.ready || !agent.CommandsEqual(c.entries, merged)
	if changed {
		if c.seen == nil {
			c.seen = make(map[string]bool)
		}
		for name := range current {
			c.seen[name] = true
		}
		c.entries = merged
		c.ready = true
		c.revision++
	}
	c.mu.Unlock()
	if changed && sink != nil {
		sink.NotifyCommandsChanged(merged)
	}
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

// A nil result leaves the input for ordinary prompt delivery. A refusal
// or an uncertain delivery must never fall through to the prompt route.
type commandResult struct {
	delivery     agent.InputDelivery
	err          error
	recoverAfter bool
}

// trySubmitCommand checks whether input.Text leads with a recognized OpenCode
// slash command (before JoinMemory) and routes it through POST /api/session/<id>/command.
func (s *openCodeSessionRuntime) trySubmitCommand(input agent.Input, options openCodeInputOptions) *commandResult {
	token, args, ok := agent.LeadingSlashCommand(input.Text)
	if !ok {
		return nil
	}

	s.commands.load(s.ctx, s.rpc, s.commandSink, false)
	s.mu.Lock()
	err := providerkit.CheckInputSession(options.expected, s.id)
	s.mu.Unlock()
	if err != nil {
		return &commandResult{err: err}
	}
	s.commands.mu.RLock()
	i := slices.IndexFunc(s.commands.entries, func(entry agent.CommandEntry) bool { return entry.Name == token })
	wasSeen := s.commands.seen[token]
	s.commands.mu.RUnlock()
	if i < 0 {
		if wasSeen {
			return &commandResult{err: fmt.Errorf("opencode command /%s is no longer available", token)}
		}
		return nil
	}

	// reject steering on /command.
	if options.queueSteer != nil {
		return &commandResult{err: agent.ErrSteeringUnsupported}
	}
	// explicitly reject non-empty attachments.
	if len(input.Attachments) > 0 {
		return &commandResult{err: fmt.Errorf("opencode command /%s does not accept attachments", token)}
	}

	s.mu.Lock()
	if err := s.checkInputActivityLocked(false); err != nil {
		s.mu.Unlock()
		return &commandResult{err: err}
	}
	previous := s.turnStateLocked()
	seq := s.claimTurnSequence()
	if seq == 0 {
		s.mu.Unlock()
		return &commandResult{err: agent.ErrInputSessionChanged}
	}
	sessionID := s.id
	s.active = true
	s.activityVersion++
	version := s.activityVersion
	state := s.turnStateLocked()
	s.mu.Unlock()

	// do not register s.admissions, s.replyInputs, or s.steers for /command.
	s.publishState(state, seq)

	cmdText := args
	if input.Memory != "" {
		cmdText = providerkit.AppendMemory(agent.Input{Text: args, Memory: input.Memory})
	}
	err = s.rpc.command(s.ctx, sessionID, openCodeCommandRequest{
		Name: token,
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
			return &commandResult{err: err}
		}
		// on HTTP delivery uncertainty, reconcile optimistic s.active via activeSessions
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
		return &commandResult{err: fmt.Errorf("%w: OpenCode did not confirm command delivery: %w", agent.ErrDeliveryUncertain, errors.Join(err, activityErr)), recoverAfter: true}
	}

	// check activeSessions; if idle, re-check s.activityVersion == version
	// under s.mu.Lock() before clearing s.active, publishing idle, and returning InputCompleted.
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
			return &commandResult{delivery: agent.InputDelivery{
				Disposition: agent.InputCompleted,
				Receipt:     agent.NativeInputReceipt{SessionID: sessionID, InputID: id.Generate()},
			}}
		}
	}

	// The command route returns HTTP 204 without an inbox ID. Let
	// send --wait observe the transcript and the end of the turn.
	return &commandResult{delivery: agent.InputDelivery{Disposition: agent.InputStartedTurn, Receipt: agent.NativeInputReceipt{SessionID: sessionID}}, recoverAfter: activityErr != nil}
}
