package pi

import (
	"context"
	"encoding/json"
	"log/slog"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"time"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/skills"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/util/repopaths"
)

var _ agent.LiveCommandCatalog = (*Agent)(nil)

func (piProvider) CommandDiscoveryConfig(_ context.Context, q agent.CommandDiscoveryQuery) agent.CommandDiscoveryConfig {
	cfg := agent.DefaultCommandDiscoveryConfig(q)
	var roots []skills.ScanRoot

	piDir := ""
	if v, ok := q.LookupEnv("PI_CODING_AGENT_DIR"); ok && strings.TrimSpace(v) != "" {
		piDir = strings.TrimSpace(v)
	} else if q.HomeDir != "" {
		piDir = filepath.Join(q.HomeDir, ".pi", "agent")
	}
	if piDir != "" {
		roots = append(roots,
			skills.ScanRoot{
				Dir:         filepath.Join(piDir, "skills"),
				Source:      leapmuxv1.AgentCommandSource_AGENT_COMMAND_SOURCE_USER,
				SourceLabel: "User",
				Kind:        leapmuxv1.AgentCommandKind_AGENT_COMMAND_KIND_SKILL,
			},
			skills.ScanRoot{
				Dir:          filepath.Join(piDir, "prompts"),
				Source:       leapmuxv1.AgentCommandSource_AGENT_COMMAND_SOURCE_USER,
				SourceLabel:  "User",
				Kind:         leapmuxv1.AgentCommandKind_AGENT_COMMAND_KIND_PROMPT,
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
				Dir:         filepath.Join(q.WorkingDir, ".pi", "skills"),
				Source:      leapmuxv1.AgentCommandSource_AGENT_COMMAND_SOURCE_PROJECT,
				SourceLabel: "Project",
				Kind:        leapmuxv1.AgentCommandKind_AGENT_COMMAND_KIND_SKILL,
				RepoRoot:    repoRoot,
			},
			skills.ScanRoot{
				Dir:          filepath.Join(q.WorkingDir, ".pi", "prompts"),
				Source:       leapmuxv1.AgentCommandSource_AGENT_COMMAND_SOURCE_PROJECT,
				SourceLabel:  "Project",
				Kind:         leapmuxv1.AgentCommandKind_AGENT_COMMAND_KIND_PROMPT,
				FlatMarkdown: true,
				RepoRoot:     repoRoot,
			},
		)
		if repoRoot != "" && repoRoot != q.WorkingDir {
			roots = append(roots,
				skills.ScanRoot{
					Dir:         filepath.Join(repoRoot, ".pi", "skills"),
					Source:      leapmuxv1.AgentCommandSource_AGENT_COMMAND_SOURCE_PROJECT,
					SourceLabel: "Project",
					Kind:        leapmuxv1.AgentCommandKind_AGENT_COMMAND_KIND_SKILL,
					RepoRoot:    repoRoot,
				},
				skills.ScanRoot{
					Dir:          filepath.Join(repoRoot, ".pi", "prompts"),
					Source:       leapmuxv1.AgentCommandSource_AGENT_COMMAND_SOURCE_PROJECT,
					SourceLabel:  "Project",
					Kind:         leapmuxv1.AgentCommandKind_AGENT_COMMAND_KIND_PROMPT,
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

// refreshPiCommands supplies both command dispatch and optional extension capabilities.
//
// It reports whether the agent holds a catalog now. Goal control and the
// extension-command dispatch both read that catalog, so a read that failed leaves
// both switched off until a later read succeeds. The caller decides when to ask
// again, and refreshPiGoalControl is the path that does.
func (a *Agent) refreshPiCommands(timeout time.Duration) bool {
	raw, err := a.sendPiCommand(CommandGetCommands, nil, timeout)
	if err != nil {
		slog.Warn("read Pi extension commands", "agent_id", a.AgentID(), "error", err)
		return false
	}
	return a.applyPiCommandsPayload(raw)
}

func (a *Agent) applyPiCommandsPayload(raw json.RawMessage) bool {
	var catalog struct {
		Commands *[]struct {
			Name        string `json:"name"`
			Description string `json:"description"`
			Source      string `json:"source"`
			Path        string `json:"path"`
			Location    string `json:"location"`
		} `json:"commands"`
	}
	if err := json.Unmarshal(raw, &catalog); err != nil {
		slog.Warn("read Pi command catalog", "agent_id", a.AgentID(), "error", err)
		return false
	}
	if catalog.Commands == nil {
		slog.Warn("Pi command catalog has no command list", "agent_id", a.AgentID())
		return false
	}
	commands := make(map[string]bool)
	live := make([]agent.CommandEntry, 0, len(*catalog.Commands))
	bridgeReady := false
	for _, command := range *catalog.Commands {
		name := strings.TrimPrefix(strings.TrimSpace(command.Name), "/")
		if name == "" {
			continue
		}
		if command.Source == "extension" && a.steerBridge != nil && name == a.steerBridge.Capability {
			bridgeReady = true
			continue
		}
		switch command.Source {
		case "extension":
			commands[name] = true
			live = append(live, agent.CommandEntry{
				Name:          name,
				Description:   strings.TrimSpace(command.Description),
				Kind:          leapmuxv1.AgentCommandKind_AGENT_COMMAND_KIND_COMMAND,
				Source:        leapmuxv1.AgentCommandSource_AGENT_COMMAND_SOURCE_EXTENSION,
				SourceLabel:   "Extension",
				SourcePath:    command.Path,
				LeadingText:   "/" + name + " ",
				Availability:  leapmuxv1.AgentCommandAvailability_AGENT_COMMAND_AVAILABILITY_AVAILABLE,
				UserInvocable: true,
			})
		case "skill":
			skillName := strings.TrimPrefix(name, "skill:")
			src := leapmuxv1.AgentCommandSource_AGENT_COMMAND_SOURCE_USER
			srcLabel := "User"
			if strings.EqualFold(command.Location, "project") {
				src = leapmuxv1.AgentCommandSource_AGENT_COMMAND_SOURCE_PROJECT
				srcLabel = "Project"
			}
			live = append(live, agent.CommandEntry{
				Name:          skillName,
				Description:   strings.TrimSpace(command.Description),
				Kind:          leapmuxv1.AgentCommandKind_AGENT_COMMAND_KIND_SKILL,
				Source:        src,
				SourceLabel:   srcLabel,
				SourcePath:    command.Path,
				Aliases:       []string{"skill:" + skillName},
				LeadingText:   "/skill:" + skillName + " ",
				Availability:  leapmuxv1.AgentCommandAvailability_AGENT_COMMAND_AVAILABILITY_AVAILABLE,
				UserInvocable: true,
			})
		case "prompt":
			src := leapmuxv1.AgentCommandSource_AGENT_COMMAND_SOURCE_USER
			srcLabel := "User"
			if strings.EqualFold(command.Location, "project") {
				src = leapmuxv1.AgentCommandSource_AGENT_COMMAND_SOURCE_PROJECT
				srcLabel = "Project"
			}
			live = append(live, agent.CommandEntry{
				Name:          name,
				Description:   strings.TrimSpace(command.Description),
				Kind:          leapmuxv1.AgentCommandKind_AGENT_COMMAND_KIND_PROMPT,
				Source:        src,
				SourceLabel:   srcLabel,
				SourcePath:    command.Path,
				LeadingText:   "/" + name + " ",
				Availability:  leapmuxv1.AgentCommandAvailability_AGENT_COMMAND_AVAILABILITY_AVAILABLE,
				UserInvocable: true,
			})
		}
	}
	a.Mu.Lock()
	extChanged := !maps.Equal(a.extensionCommands, commands)
	liveChanged := !a.liveCommandsReady || !piCommandsEqual(a.liveCommands, live)
	a.extensionCommands = commands
	a.steerBridgeReady = bridgeReady
	a.liveCommands = agent.CloneCommands(live)
	a.liveCommandsReady = true
	if liveChanged {
		a.liveCommandsRev++
	}
	snapshot := agent.CloneCommands(live)
	sink := a.sink
	a.Mu.Unlock()
	if extChanged && sink != nil {
		sink.PublishGoalCapabilities()
	}
	if liveChanged && sink != nil {
		sink.NotifyCommandsChanged(snapshot)
	}
	return true
}

func (a *Agent) LiveCommands(_ context.Context) ([]agent.CommandEntry, bool, uint64) {
	a.Mu.Lock()
	defer a.Mu.Unlock()
	if !a.liveCommandsReady {
		return nil, false, a.liveCommandsRev
	}
	return agent.CloneCommands(a.liveCommands), true, a.liveCommandsRev
}

func piCommandsEqual(a, b []agent.CommandEntry) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].Name != b[i].Name ||
			a[i].Description != b[i].Description ||
			a[i].Kind != b[i].Kind ||
			a[i].Source != b[i].Source ||
			a[i].SourcePath != b[i].SourcePath ||
			a[i].LeadingText != b[i].LeadingText ||
			!slices.Equal(a[i].Aliases, b[i].Aliases) {
			return false
		}
	}
	return true
}

// refreshPiGoalControl re-reads the extension catalog, then asks for a goal
// snapshot. A replacement session can load a different extension set, and the
// catalog is what decides whether goal control exists at all -- so the two belong
// together at every point where the session identity changes.
//
// It sends an RPC, so every caller runs it on its own goroutine: the Pi read loop
// must stay free to deliver the response.
func (a *Agent) refreshPiGoalControl() {
	a.refreshPiCommands(a.APITimeout())
	a.schedulePiGoalRefresh(true)
}

func (a *Agent) isPiExtensionCommand(message string) bool {
	if !strings.HasPrefix(message, "/") {
		return false
	}
	// Pi splits the command at the first space and passes the remaining text unchanged.
	command, _, _ := strings.Cut(message[1:], " ")
	a.Mu.Lock()
	defer a.Mu.Unlock()
	return a.extensionCommands[command]
}

// piCompactInstruction recognizes Pi's built-in manual compact command. RPC
// mode does not parse slash commands in prompt messages, so the worker sends
// this one through the native compact RPC.
func piCompactInstruction(message string) (string, bool) {
	if message == "/compact" {
		return "", true
	}
	if !strings.HasPrefix(message, "/compact ") {
		return "", false
	}
	return strings.TrimSpace(strings.TrimPrefix(message, "/compact ")), true
}
