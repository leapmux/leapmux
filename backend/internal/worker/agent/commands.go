package agent

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/skills"
	"github.com/leapmux/leapmux/internal/util/optionmap"
	"github.com/leapmux/leapmux/util/repopaths"
)

// CommandEntry is the neutral representation of one command, skill, or prompt
// discovered on disk or reported by a live provider session.
type CommandEntry struct {
	Name            string
	Description     string
	ArgumentHint    string
	Kind            leapmuxv1.AgentCommandKind
	Source          leapmuxv1.AgentCommandSource
	SourceLabel     string
	SourcePath      string
	Aliases         []string
	LeadingText     string
	InlineText      string
	Availability    leapmuxv1.AgentCommandAvailability
	UserInvocable   bool
	Steerable       bool
	FastPathBuiltin bool
}

// Clone returns a deep copy of the command entry.
func (c CommandEntry) Clone() CommandEntry {
	c.Aliases = slices.Clone(c.Aliases)
	return c
}

// Proto converts the command entry to its wire protobuf representation.
func (c CommandEntry) Proto() *leapmuxv1.AgentCommand {
	availability := c.Availability
	if availability == leapmuxv1.AgentCommandAvailability_AGENT_COMMAND_AVAILABILITY_UNSPECIFIED {
		availability = leapmuxv1.AgentCommandAvailability_AGENT_COMMAND_AVAILABILITY_AVAILABLE
	}
	kind := c.Kind
	if kind == leapmuxv1.AgentCommandKind_AGENT_COMMAND_KIND_UNSPECIFIED {
		kind = leapmuxv1.AgentCommandKind_AGENT_COMMAND_KIND_COMMAND
	}
	leadingText := c.LeadingText
	if leadingText == "" && c.Name != "" {
		leadingText = "/" + c.Name + " "
	}
	out := &leapmuxv1.AgentCommand{
		Name:            c.Name,
		Description:     c.Description,
		Kind:            kind,
		Source:          c.Source,
		SourceLabel:     c.SourceLabel,
		SourcePath:      c.SourcePath,
		Aliases:         slices.Clone(c.Aliases),
		LeadingText:     leadingText,
		InlineText:      c.InlineText,
		Availability:    availability,
		UserInvocable:   c.UserInvocable,
		Steerable:       c.Steerable,
		FastPathBuiltin: c.FastPathBuiltin,
	}
	if c.ArgumentHint != "" {
		out.ArgumentHint = new(c.ArgumentHint)
	}
	return out
}

// CloneCommands returns a deep copy of commands.
func CloneCommands(commands []CommandEntry) []CommandEntry {
	if len(commands) == 0 {
		return nil
	}
	out := make([]CommandEntry, len(commands))
	for i, c := range commands {
		out[i] = c.Clone()
	}
	return out
}

// CommandNames returns the canonical names and aliases of entries without leading triggers.
func CommandNames(entries []CommandEntry) []string {
	if len(entries) == 0 {
		return nil
	}
	out := make([]string, 0, len(entries))
	for _, e := range entries {
		if e.Name != "" {
			out = append(out, e.Name)
		}
		if token, _, ok := LeadingSlashCommand(e.LeadingText); ok && token != e.Name {
			out = append(out, token)
		}
		for _, alias := range e.Aliases {
			if alias != "" {
				out = append(out, alias)
			}
		}
	}
	return out
}

// CommandDiscoveryQuery supplies the context a provider needs to compute its
// on-disk skill/command roots and built-in command catalog.
type CommandDiscoveryQuery struct {
	WorkingDir     string
	AdditionalDirs []string
	HomeDir        string
	// Env overrides process environment lookups in tests. When nil, os.LookupEnv is used.
	Env           map[string]string
	Options       optionmap.Map
	ShellPath     string
	UseLoginShell bool
}

// LookupEnv resolves key from q.Env when provided, otherwise from os.LookupEnv.
func (q CommandDiscoveryQuery) LookupEnv(key string) (string, bool) {
	if q.Env != nil {
		v, ok := q.Env[key]
		return v, ok
	}
	return os.LookupEnv(key)
}

// CommandDiscoveryConfig describes how the Worker discovers and formats
// commands and skills for one provider without knowing provider-specific paths.
type CommandDiscoveryConfig struct {
	Roots           []skills.ScanRoot
	Builtins        []CommandEntry
	TriggerPrefixes []string
	// LeadingFormat formats a discovered entry's LeadingText. Defaults to "/" + entry.Name + " ".
	LeadingFormat func(entry skills.DiscoveredEntry) string
	// InlineFormat formats a discovered entry's InlineText. Defaults to "" (leading-only).
	InlineFormat func(entry skills.DiscoveredEntry) string
	// AvailabilityFor overrides default Availability for a discovered entry.
	AvailabilityFor func(entry skills.DiscoveredEntry) leapmuxv1.AgentCommandAvailability
}

// LiveCommandCatalog is an optional interface implemented by a running Agent
// whose protocol exposes an authoritative live command/skill catalog.
type LiveCommandCatalog interface {
	LiveCommands(ctx context.Context) (commands []CommandEntry, ready bool, revision uint64)
}

// SessionlessCommandProber is an optional interface implemented by a Provider
// that can query a CLI's own catalog without a live session (for example,
// Codex `skills/list` or ZCode `skills/referenceCatalog`).
type SessionlessCommandProber interface {
	ProbeSessionlessCommands(ctx context.Context, q CommandDiscoveryQuery) (commands []CommandEntry, ok bool, err error)
}

// DefaultFastPathBuiltins returns LeapMux's built-in /clear and /compact commands.
func DefaultFastPathBuiltins() []CommandEntry {
	return []CommandEntry{
		{
			Name:            "clear",
			Description:     "Clear conversation context and start fresh",
			Kind:            leapmuxv1.AgentCommandKind_AGENT_COMMAND_KIND_COMMAND,
			Source:          leapmuxv1.AgentCommandSource_AGENT_COMMAND_SOURCE_BUILTIN,
			SourceLabel:     "Built-in",
			LeadingText:     "/clear",
			Availability:    leapmuxv1.AgentCommandAvailability_AGENT_COMMAND_AVAILABILITY_AVAILABLE,
			UserInvocable:   true,
			Steerable:       false,
			FastPathBuiltin: true,
		},
		{
			Name:            "compact",
			Description:     "Compact conversation context",
			ArgumentHint:    "[instructions]",
			Kind:            leapmuxv1.AgentCommandKind_AGENT_COMMAND_KIND_COMMAND,
			Source:          leapmuxv1.AgentCommandSource_AGENT_COMMAND_SOURCE_BUILTIN,
			SourceLabel:     "Built-in",
			LeadingText:     "/compact ",
			Availability:    leapmuxv1.AgentCommandAvailability_AGENT_COMMAND_AVAILABILITY_AVAILABLE,
			UserInvocable:   true,
			Steerable:       false,
			FastPathBuiltin: true,
		},
	}
}

// DefaultCommandDiscoveryConfig scans the shared .agents/skills roots for user,
// project, and additional directories with standard `/` trigger semantics.
func DefaultCommandDiscoveryConfig(q CommandDiscoveryQuery) CommandDiscoveryConfig {
	return DiscoverCommands(q, nil, nil, false)
}

// DiscoverCommands puts provider-specific locations before the shared
// .agents/skills directories. Only providers that search their own layout
// in additional folders opt into that expansion.
func DiscoverCommands(q CommandDiscoveryQuery, roots, project []skills.ScanRoot, includeAdditional bool) CommandDiscoveryConfig {
	var repo string
	if q.WorkingDir != "" {
		repo, _ = repopaths.GitToplevel(q.WorkingDir)
		if repo == "" {
			repo = q.WorkingDir
		}
	}
	appendProject := func(specs []skills.ScanRoot, additional bool) {
		add := func(base, repoRoot, label string) {
			if base == "" {
				return
			}
			for _, spec := range specs {
				spec.Dir = filepath.Join(base, spec.Dir)
				spec.Source = leapmuxv1.AgentCommandSource_AGENT_COMMAND_SOURCE_PROJECT
				spec.SourceLabel = label
				spec.RepoRoot = repoRoot
				roots = append(roots, spec)
			}
		}
		add(q.WorkingDir, repo, "Project")
		if repo != q.WorkingDir {
			add(repo, repo, "Project")
		}
		if additional {
			for _, dir := range q.AdditionalDirs {
				add(dir, dir, "Additional")
			}
		}
	}
	appendProject(project, includeAdditional)
	shared := skills.ScanRoot{Dir: filepath.Join(".agents", "skills"), Kind: leapmuxv1.AgentCommandKind_AGENT_COMMAND_KIND_SKILL}
	if q.HomeDir != "" {
		user := shared
		user.Dir = filepath.Join(q.HomeDir, shared.Dir)
		user.Source = leapmuxv1.AgentCommandSource_AGENT_COMMAND_SOURCE_USER
		user.SourceLabel = "User"
		roots = append(roots, user)
	}
	appendProject([]skills.ScanRoot{shared}, true)
	return CommandDiscoveryConfig{
		Roots:           roots,
		Builtins:        DefaultFastPathBuiltins(),
		TriggerPrefixes: []string{"/"},
	}
}

// LeadingSlashCommand extracts the leading slash-command token and trailing
// arguments when text begins with `/`. It returns ok=false for empty tokens.
func LeadingSlashCommand(text string) (token, args string, ok bool) {
	trimmed := strings.TrimSpace(text)
	rest, slash := strings.CutPrefix(trimmed, "/")
	if !slash || rest == "" {
		return "", "", false
	}
	if end := strings.IndexFunc(rest, unicode.IsSpace); end >= 0 {
		token = rest[:end]
		args = strings.TrimSpace(rest[end:])
	} else {
		token = rest
	}
	if token == "" {
		return "", "", false
	}
	return token, args, true
}

// hasColonCommandNamespace reports whether token has a colon-qualified command
// suffix such as `apps/web:deploy` (as opposed to a POSIX path like `/etc/hosts`).
func hasColonCommandNamespace(token string) bool {
	idx := strings.LastIndex(token, ":")
	return idx > 0 && idx < len(token)-1 && !strings.Contains(token[idx+1:], "/")
}

// DefaultIsCommandText classifies leading slash commands for standard providers.
// Single-segment `/cmd`, colon-qualified `/apps/web:deploy`, and multi-segment
// commands listed in knownCommands return true; POSIX paths such as `/etc/hosts`
// return false.
func DefaultIsCommandText(text string, knownCommands []string) bool {
	token, _, ok := LeadingSlashCommand(text)
	if !ok {
		return false
	}
	if !strings.Contains(token, "/") || hasColonCommandNamespace(token) {
		return true
	}
	for _, known := range knownCommands {
		if strings.TrimPrefix(strings.TrimSpace(known), "/") == token {
			return true
		}
	}
	return false
}

// MatchLeadingCommand returns the first CommandEntry matching text's leading
// slash command (by Name, Aliases, or LeadingText token) and its trimmed arguments.
func MatchLeadingCommand(text string, entries []CommandEntry) (CommandEntry, string, bool) {
	token, args, ok := LeadingSlashCommand(text)
	if !ok {
		return CommandEntry{}, "", false
	}
	for _, entry := range entries {
		if commandMatchesToken(entry, token) {
			return entry, args, true
		}
	}
	return CommandEntry{}, "", false
}

func commandMatchesToken(entry CommandEntry, token string) bool {
	if strings.TrimPrefix(entry.Name, "/") == token {
		return true
	}
	for _, alias := range entry.Aliases {
		if strings.TrimPrefix(alias, "/") == token {
			return true
		}
	}
	if entry.LeadingText != "" {
		if leadingTok, _, ok := LeadingSlashCommand(entry.LeadingText); ok && leadingTok == token {
			return true
		}
	}
	return false
}

// DefaultCanSteerCommand allows ordinary non-command text to be steered and
// blocks leading commands unless an active live catalog entry explicitly marks
// the matched command Steerable.
func DefaultCanSteerCommand(text string, live []CommandEntry) bool {
	if entry, _, matched := MatchLeadingCommand(text, live); matched {
		return entry.Steerable
	}
	return !DefaultIsCommandText(text, nil)
}

// MayStartCommand identifies the trigger characters of the command catalog.
func MayStartCommand(trimmed string) bool {
	return strings.HasPrefix(trimmed, "/") || strings.HasPrefix(trimmed, "$")
}

// CommandsEqual compares every field that affects the displayed catalog or invocation.
func CommandsEqual(a, b []CommandEntry) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].Name != b[i].Name ||
			a[i].Description != b[i].Description ||
			a[i].ArgumentHint != b[i].ArgumentHint ||
			a[i].Kind != b[i].Kind ||
			a[i].Source != b[i].Source ||
			a[i].SourceLabel != b[i].SourceLabel ||
			a[i].SourcePath != b[i].SourcePath ||
			a[i].LeadingText != b[i].LeadingText ||
			a[i].InlineText != b[i].InlineText ||
			a[i].Availability != b[i].Availability ||
			a[i].UserInvocable != b[i].UserInvocable ||
			a[i].Steerable != b[i].Steerable ||
			a[i].FastPathBuiltin != b[i].FastPathBuiltin ||
			!slices.Equal(a[i].Aliases, b[i].Aliases) {
			return false
		}
	}
	return true
}
