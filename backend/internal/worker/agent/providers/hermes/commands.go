package hermes

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/skills"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
	"github.com/leapmux/leapmux/util/repopaths"
)

func (hermesProvider) CommandDiscoveryConfig(_ context.Context, q agent.CommandDiscoveryQuery) agent.CommandDiscoveryConfig {
	cfg := agent.DefaultCommandDiscoveryConfig(q)
	var roots []skills.ScanRoot

	hermesHome := ""
	if v, ok := q.LookupEnv("HERMES_HOME"); ok && strings.TrimSpace(v) != "" {
		hermesHome = strings.TrimSpace(v)
	} else if q.HomeDir != "" {
		hermesHome = filepath.Join(q.HomeDir, ".hermes")
	}
	if hermesHome != "" {
		roots = append(roots, skills.ScanRoot{
			Dir:         filepath.Join(hermesHome, "skills"),
			Source:      leapmuxv1.AgentCommandSource_AGENT_COMMAND_SOURCE_USER,
			SourceLabel: "User",
			Kind:        leapmuxv1.AgentCommandKind_AGENT_COMMAND_KIND_SKILL,
		})
	}
	var projectRootDir string
	if q.WorkingDir != "" {
		projectRootDir = projectRoot(q.WorkingDir)
		repoRoot, _ := repopaths.GitToplevel(q.WorkingDir)
		if repoRoot == "" {
			repoRoot = q.WorkingDir
		}
		roots = append(roots, skills.ScanRoot{
			Dir:         filepath.Join(q.WorkingDir, ".hermes", "skills"),
			Source:      leapmuxv1.AgentCommandSource_AGENT_COMMAND_SOURCE_PROJECT,
			SourceLabel: "Project",
			Kind:        leapmuxv1.AgentCommandKind_AGENT_COMMAND_KIND_SKILL,
			RepoRoot:    repoRoot,
		})
		if repoRoot != "" && repoRoot != q.WorkingDir {
			roots = append(roots, skills.ScanRoot{
				Dir:         filepath.Join(repoRoot, ".hermes", "skills"),
				Source:      leapmuxv1.AgentCommandSource_AGENT_COMMAND_SOURCE_PROJECT,
				SourceLabel: "Project",
				Kind:        leapmuxv1.AgentCommandKind_AGENT_COMMAND_KIND_SKILL,
				RepoRoot:    repoRoot,
			})
		}
	}
	cfg.Roots = append(roots, cfg.Roots...)
	cfg.AvailabilityFor = func(entry skills.DiscoveredEntry) leapmuxv1.AgentCommandAvailability {
		if entry.Source != leapmuxv1.AgentCommandSource_AGENT_COMMAND_SOURCE_PROJECT || projectRootDir == "" {
			return leapmuxv1.AgentCommandAvailability_AGENT_COMMAND_AVAILABILITY_AVAILABLE
		}
		if hermesHome != "" {
			if profileCfg, err := readProfileConfig(hermesHome); err == nil {
				if profileCfg.Skills.ProjectDiscovery != nil && !*profileCfg.Skills.ProjectDiscovery {
					return leapmuxv1.AgentCommandAvailability_AGENT_COMMAND_AVAILABILITY_TRUST_REQUIRED
				}
				if !profileCfg.Skills.trusts(projectRootDir) {
					return leapmuxv1.AgentCommandAvailability_AGENT_COMMAND_AVAILABILITY_TRUST_REQUIRED
				}
			}
		}
		return leapmuxv1.AgentCommandAvailability_AGENT_COMMAND_AVAILABILITY_AVAILABLE
	}
	return cfg
}

// CanSteerCommand refuses steering leading slash commands on Hermes.
func (p hermesProvider) CanSteerCommand(text string, live []agent.CommandEntry) bool {
	return !p.IsCommandText(text, agent.CommandNames(live))
}

func isHermesSkillsChangedEvent(eventType string) bool {
	return strings.Contains(strings.ToLower(eventType), "skill")
}

func (a *Agent) refreshCommandsCatalog() {
	sessionID := a.session()
	if sessionID == "" || a.gateway == nil {
		return
	}
	var catalog struct {
		Pairs [][]string `json:"pairs"`
	}
	if err := a.gateway.call(a.ctx, methodCommandsCatalog, map[string]any{"session_id": sessionID}, &catalog); err != nil {
		return
	}
	entries := parseHermesCommandPairs(catalog.Pairs)
	a.mu.Lock()
	changed := !a.liveCommandsReady || !hermesCommandsEqual(a.liveCommands, entries)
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

func parseHermesCommandPairs(pairs [][]string) []agent.CommandEntry {
	entries := make([]agent.CommandEntry, 0, len(pairs))
	for _, pair := range pairs {
		if len(pair) == 0 {
			continue
		}
		name := strings.TrimPrefix(strings.TrimSpace(pair[0]), "/")
		if name == "" {
			continue
		}
		desc := ""
		if len(pair) > 1 {
			desc = strings.TrimSpace(pair[1])
		}
		entries = append(entries, agent.CommandEntry{
			Name:            name,
			Description:     desc,
			Kind:            leapmuxv1.AgentCommandKind_AGENT_COMMAND_KIND_COMMAND,
			Source:          leapmuxv1.AgentCommandSource_AGENT_COMMAND_SOURCE_BUILTIN,
			SourceLabel:     "Session",
			LeadingText:     "/" + name + " ",
			Availability:    leapmuxv1.AgentCommandAvailability_AGENT_COMMAND_AVAILABILITY_AVAILABLE,
			UserInvocable:   true,
			FastPathBuiltin: name == "clear" || name == "compact",
		})
	}
	return entries
}

func (a *Agent) LiveCommands(_ context.Context) ([]agent.CommandEntry, bool, uint64) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if !a.liveCommandsReady {
		return nil, false, a.liveCommandsRev
	}
	return agent.CloneCommands(a.liveCommands), true, a.liveCommandsRev
}

func hermesCommandsEqual(a, b []agent.CommandEntry) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].Name != b[i].Name || a[i].Description != b[i].Description || !slices.Equal(a[i].Aliases, b[i].Aliases) {
			return false
		}
	}
	return true
}

// compressCommand is Hermes's own command for a compaction. The gateway leaves it
// to its clients. LeapMux's `/compact` reaches CompactContext instead.
const compressCommand = "/compress"

// compactionTimeout limits a manual compaction. A model call writes the summary.
const compactionTimeout = 15 * time.Minute

// prompt returns the text that the client must submit, or "".
func (r dispatchResult) prompt() string {
	if r.Type == dispatchSend || r.Type == dispatchSkill {
		return r.Message
	}
	return ""
}

// runSlashCommand runs content when it is a command of Hermes. It returns the
// prompt to submit, or done when the command left nothing to submit. Text that
// only looks like a command, such as a path, stays the user's prompt.
func (a *Agent) runSlashCommand(sessionID, content string) (prompt string, done bool, err error) {
	name, argument, ok := slashCommand(content)
	if !ok {
		return content, false, nil
	}
	if name == compressCommand {
		return "", true, a.compact(argument)
	}
	answer, err := a.execSlash(sessionID, strings.TrimSpace(content))
	if err != nil {
		if reason, refused := refusalReason(err); refused && reason == reasonUnsupportedSlash {
			if known := a.hasClientCommand(sessionID, name); known {
				return "", false, fmt.Errorf("%s works only in the terminal UI of Hermes", name)
			}
			return content, false, nil
		}
		return "", false, err
	}
	if prompt := answer.prompt(); prompt != "" {
		return prompt, false, nil
	}
	text := answer.Output
	if text == "" {
		text = answer.Message
	}
	a.persistCommandOutput(text)
	return "", true, nil
}

// slashCommand splits a command into its name and its argument. A command name
// starts with a letter and holds no further slash.
func slashCommand(content string) (name, argument string, ok bool) {
	content = strings.TrimSpace(content)
	name, argument, _ = strings.Cut(content, " ")
	if line, rest, found := strings.Cut(name, "\n"); found {
		name, argument = line, rest+" "+argument
	}
	if len(name) < 2 || name[0] != '/' || strings.Contains(name[1:], "/") || !unicode.IsLetter(rune(name[1])) {
		return "", "", false
	}
	return strings.ToLower(name), strings.TrimSpace(argument), true
}

func (a *Agent) execSlash(sessionID, command string) (dispatchResult, error) {
	var answer dispatchResult
	err := a.gateway.call(a.ctx, methodSlashExec, map[string]any{"session_id": sessionID, "command": command}, &answer)
	return answer, err
}

// hasClientCommand reports whether Hermes lists the command, although its gateway
// does not run it.
func (a *Agent) hasClientCommand(sessionID, name string) bool {
	var catalog struct {
		Pairs [][]string `json:"pairs"`
	}
	if a.gateway.call(a.ctx, methodCommandsCatalog, map[string]any{"session_id": sessionID}, &catalog) != nil {
		return false
	}
	for _, pair := range catalog.Pairs {
		if len(pair) > 0 && strings.EqualFold(pair[0], name) {
			return true
		}
	}
	return false
}

// persistCommandOutput shows the text that a command printed, in the form of
// Hermes's own command result.
func (a *Agent) persistCommandOutput(text string) {
	if strings.TrimSpace(text) == "" {
		return
	}
	raw, err := json.Marshal(map[string]string{"type": contracts.HermesEventCommandOutput, "output": text})
	if err != nil {
		return
	}
	a.dispatchMu.Lock()
	defer a.dispatchMu.Unlock()
	a.persistNotification(agent.MessageContent{Original: raw, AgentSessionID: a.session()})
}

// CompactContext compacts the conversation, and returns when the summary is
// stored. The next turn then uses it.
func (a *Agent) CompactContext() error {
	a.mu.Lock()
	err := a.checkInputLocked(nil)
	a.mu.Unlock()
	if err != nil {
		return err
	}
	a.opMu.Lock()
	defer a.opMu.Unlock()
	return a.compact("")
}

// compact runs a manual compaction. The caller holds opMu. The agent counts as
// busy until the end, so the input queue keeps later prompts.
func (a *Agent) compact(focus string) error {
	a.mu.Lock()
	if a.stopped {
		a.mu.Unlock()
		return errAgentStopped
	}
	if a.turn != nil {
		a.mu.Unlock()
		return agent.ErrAgentBusy
	}
	a.compacting = true
	a.mu.Unlock()
	a.PublishTurnActive()
	providerkit.PublishCompaction(a.sink, "manual")
	defer func() {
		a.mu.Lock()
		a.compacting = false
		a.mu.Unlock()
		providerkit.EndCompaction(a.sink)
		a.PublishTurnActive()
	}()
	payload := map[string]any{}
	if focus != "" {
		payload["focus"] = focus
	}
	ctx, cancel := context.WithTimeout(a.ctx, compactionTimeout)
	defer cancel()
	// The session.updated event of the change writes the transcript row.
	if err := a.mutate(ctx, contracts.HermesSessionOperationCompress, payload, nil); err != nil {
		if errors.Is(err, context.Canceled) {
			return err
		}
		return fmt.Errorf("compact the Hermes conversation: %w", err)
	}
	return nil
}
