package codex

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/skills"
	"github.com/leapmux/leapmux/internal/util/shellwrap"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/internal/launch"
	"github.com/leapmux/leapmux/internal/worker/terminal"
)

var (
	_ agent.LiveCommandCatalog       = (*Agent)(nil)
	_ agent.SessionlessCommandProber = codexProvider{}
)

const (
	codexMethodSkillsList        = "skills/list"
	codexSkillsWork              = "skills-catalog"
	codexSessionlessProbeTimeout = 4 * time.Second
)

func (codexProvider) CommandDiscoveryConfig(_ context.Context, q agent.CommandDiscoveryQuery) agent.CommandDiscoveryConfig {
	var roots []skills.ScanRoot

	codexHome := ""
	if v, ok := q.LookupEnv("CODEX_HOME"); ok && strings.TrimSpace(v) != "" {
		codexHome = strings.TrimSpace(v)
	} else if q.HomeDir != "" {
		codexHome = filepath.Join(q.HomeDir, ".codex")
	}
	if codexHome != "" {
		roots = append(roots, skills.ScanRoot{
			Dir:         filepath.Join(codexHome, "skills"),
			Source:      leapmuxv1.AgentCommandSource_AGENT_COMMAND_SOURCE_USER,
			SourceLabel: "User",
			Kind:        leapmuxv1.AgentCommandKind_AGENT_COMMAND_KIND_SKILL,
		})
	}
	cfg := agent.DiscoverCommands(q, roots, []skills.ScanRoot{
		{Dir: filepath.Join(".codex", "skills"), Kind: leapmuxv1.AgentCommandKind_AGENT_COMMAND_KIND_SKILL},
	}, false)
	cfg.TriggerPrefixes = []string{"/", "$"}
	cfg.LeadingFormat = func(e skills.DiscoveredEntry) string {
		return "$" + e.Name + " "
	}
	cfg.InlineFormat = func(e skills.DiscoveredEntry) string {
		return "$" + e.Name
	}
	return cfg
}

// IsCommandText classifies leading `/` commands and leading `$skill` invocations
// for Codex while leaving POSIX paths and currency values like `$100` as plain prose.
func (codexProvider) IsCommandText(text string, knownCommands []string) bool {
	if agent.DefaultIsCommandText(text, knownCommands) {
		return true
	}
	trimmed := strings.TrimSpace(text)
	rest, ok := strings.CutPrefix(trimmed, "$")
	if !ok || rest == "" {
		return false
	}
	token := rest
	if end := strings.IndexFunc(rest, unicode.IsSpace); end >= 0 {
		token = rest[:end]
	}
	if token == "" {
		return false
	}
	for _, known := range knownCommands {
		if strings.TrimPrefix(strings.TrimPrefix(strings.TrimSpace(known), "$"), "/") == token {
			return true
		}
	}
	first, _ := utf8.DecodeRuneInString(token)
	if !unicode.IsLetter(first) && first != '_' {
		return false
	}
	// An all-caps environment variable is prose unless the catalog lists it.
	return strings.IndexFunc(token, func(r rune) bool {
		return (r < 'A' || r > 'Z') && r != '_' && (r < '0' || r > '9')
	}) >= 0
}

// CanSteerCommand refuses steering leading slash or `$skill` commands on Codex.
func (p codexProvider) CanSteerCommand(text string, live []agent.CommandEntry) bool {
	return !p.IsCommandText(text, agent.CommandNames(live))
}

// ProbeSessionlessCommands queries `codex app-server`'s `skills/list` without
// opening a thread. Missing binaries or unsupported servers fall back cleanly
// to disk discovery by returning (nil, false, nil).
func (codexProvider) ProbeSessionlessCommands(ctx context.Context, q agent.CommandDiscoveryQuery) ([]agent.CommandEntry, bool, error) {
	if strings.TrimSpace(q.WorkingDir) == "" {
		return nil, false, nil
	}
	probeCtx, cancel := context.WithTimeout(ctx, codexSessionlessProbeTimeout)
	defer cancel()

	shell := q.ShellPath
	if shell == "" {
		shell = terminal.ResolveDefaultShell()
	}
	opts := agent.Options{
		AgentID:        "codex-skills-probe",
		WorkingDir:     q.WorkingDir,
		AdditionalDirs: slices.Clone(q.AdditionalDirs),
		HomeDir:        q.HomeDir,
		Shell:          shell,
		LoginShell:     q.UseLoginShell,
		Options:        q.Options,
	}
	a, cleanup, modelCatalog, _, err := connectCodex(probeCtx, opts, agent.NewProviderServices(agent.NopServiceFacets{}))
	if err != nil {
		if errors.Is(err, shellwrap.ErrNoCandidate) || errors.Is(err, launch.ErrProviderMissing) {
			return nil, false, nil
		}
		return nil, false, nil
	}
	defer func() {
		cleanup()
		<-modelCatalog
	}()

	entries, ok := a.querySkillsList(probeCtx)
	if !ok {
		return nil, false, nil
	}
	return entries, true, nil
}

func (a *Agent) refreshSkillsCatalog() {
	if a.IsStopped() {
		return
	}
	a.skillsWork.Run(codexSkillsWork, a.readSkillsCatalog)
}

func (a *Agent) readSkillsCatalog() {
	if a.IsStopped() {
		return
	}
	entries, ok := a.querySkillsList(a.Context())
	if !ok {
		return
	}
	entries = slices.DeleteFunc(entries, func(e agent.CommandEntry) bool { return !e.UserInvocable })
	a.Mu.Lock()
	changed := !a.liveCommandsReady || !agent.CommandsEqual(a.liveCommands, entries)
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

func (a *Agent) querySkillsList(ctx context.Context) ([]agent.CommandEntry, bool) {
	cwds := make([]string, 0, 1+len(a.additionalDirs))
	if a.workingDir != "" {
		cwds = append(cwds, a.workingDir)
	}
	for _, dir := range a.additionalDirs {
		if dir != "" && !slices.Contains(cwds, dir) {
			cwds = append(cwds, dir)
		}
	}
	paramsMap := map[string]any{}
	if len(cwds) > 0 {
		paramsMap["cwds"] = cwds
	}
	params, err := json.Marshal(paramsMap)
	if err != nil {
		return nil, false
	}
	reply, err := a.SendRequestContext(ctx, codexMethodSkillsList, params, a.APITimeout())
	if err != nil {
		slog.Debug("codex skills/list unavailable", "agent_id", a.AgentID(), "error", err)
		return nil, false
	}
	entries, err := parseCodexSkillsList(reply)
	if err != nil {
		slog.Debug("codex skills/list unreadable", "agent_id", a.AgentID(), "error", err)
		return nil, false
	}
	return entries, true
}

func parseCodexSkillsList(raw json.RawMessage) ([]agent.CommandEntry, error) {
	var resp struct {
		Data []struct {
			Cwd    string `json:"cwd"`
			Skills []struct {
				Name             string `json:"name"`
				Description      string `json:"description"`
				ShortDescription string `json:"shortDescription"`
				Path             string `json:"path"`
				Scope            string `json:"scope"`
				Enabled          *bool  `json:"enabled"`
				Interface        *struct {
					ShortDescription string `json:"shortDescription"`
					DisplayName      string `json:"displayName"`
				} `json:"interface"`
			} `json:"skills"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil {
		return nil, err
	}
	seen := make(map[string]struct{})
	var entries []agent.CommandEntry
	for _, bucket := range resp.Data {
		for _, sk := range bucket.Skills {
			availability := leapmuxv1.AgentCommandAvailability_AGENT_COMMAND_AVAILABILITY_AVAILABLE
			if sk.Enabled != nil && !*sk.Enabled {
				// A draft must suppress the corresponding disk entry too.
				availability = leapmuxv1.AgentCommandAvailability_AGENT_COMMAND_AVAILABILITY_REFERENCE_ONLY
			}
			name := strings.TrimPrefix(strings.TrimPrefix(strings.TrimSpace(sk.Name), "$"), "/")
			if name == "" {
				continue
			}
			if _, dup := seen[name]; dup {
				continue
			}
			seen[name] = struct{}{}
			desc := strings.TrimSpace(sk.ShortDescription)
			if desc == "" && sk.Interface != nil {
				desc = strings.TrimSpace(sk.Interface.ShortDescription)
			}
			if desc == "" {
				desc = strings.TrimSpace(sk.Description)
			}
			source := leapmuxv1.AgentCommandSource_AGENT_COMMAND_SOURCE_USER
			sourceLabel := "User"
			switch strings.ToLower(strings.TrimSpace(sk.Scope)) {
			case "repo", "project":
				source = leapmuxv1.AgentCommandSource_AGENT_COMMAND_SOURCE_PROJECT
				sourceLabel = "Project"
			case "system", "admin", "builtin":
				source = leapmuxv1.AgentCommandSource_AGENT_COMMAND_SOURCE_BUILTIN
				sourceLabel = "Built-in"
			}
			entries = append(entries, agent.CommandEntry{
				Name:          name,
				Description:   desc,
				Kind:          leapmuxv1.AgentCommandKind_AGENT_COMMAND_KIND_SKILL,
				Source:        source,
				SourceLabel:   sourceLabel,
				SourcePath:    sk.Path,
				LeadingText:   "$" + name + " ",
				InlineText:    "$" + name,
				Availability:  availability,
				UserInvocable: sk.Enabled == nil || *sk.Enabled,
			})
		}
	}
	return entries, nil
}

func (a *Agent) LiveCommands(_ context.Context) ([]agent.CommandEntry, bool, uint64) {
	a.Mu.Lock()
	defer a.Mu.Unlock()
	if !a.liveCommandsReady {
		return nil, false, a.liveCommandsRev
	}
	return agent.CloneCommands(a.liveCommands), true, a.liveCommandsRev
}
