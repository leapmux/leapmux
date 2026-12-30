// Package rolefile reads and writes the YAML/JSON files for roles: the agent list of
// `leapmux role get --agents` and `leapmux role edit --agents`, and the repository role file
// `.leapmux/conf/roles.yaml`.
//
// The command line and the Worker both import this package, so it imports neither of them.
package rolefile

import (
	"cmp"
	"maps"
	"slices"
	"strings"
	"unicode"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/launchspec"
	"github.com/leapmux/leapmux/internal/memory"
	"github.com/leapmux/leapmux/internal/util/agentlabels"
	"github.com/leapmux/leapmux/internal/util/optionids"
	"github.com/leapmux/leapmux/internal/util/yamlfile"
)

type text = yamlfile.Value[string]

// File is the document shape of `.leapmux/conf/roles.yaml`.
type File struct {
	Roles []Role `yaml:"roles"`
}

// Role is one role in `.leapmux/conf/roles.yaml`.
type Role struct {
	Name         text    `yaml:"name,omitempty"`
	When         text    `yaml:"when,omitempty"`
	Instructions text    `yaml:"instructions,omitempty"`
	Agents       []Agent `yaml:"agents,omitempty"`

	line int
}

// Agent is one agent in a role's agent list, using the keys of launchspec plus workers and systems.
type Agent struct {
	Provider       text            `json:"provider,omitzero" yaml:"provider,omitempty"`
	Model          text            `json:"model,omitzero" yaml:"model,omitempty"`
	Effort         text            `json:"effort,omitzero" yaml:"effort,omitempty"`
	Permissions    text            `json:"permissions,omitzero" yaml:"permissions,omitempty"`
	PermissionMode text            `json:"permission_mode,omitzero" yaml:"permission_mode,omitempty"`
	Options        map[string]text `json:"options,omitempty" yaml:"options,omitempty"`
	Workers        []text          `json:"workers,omitempty" yaml:"workers,omitempty"`
	Systems        []text          `json:"systems,omitempty" yaml:"systems,omitempty"`

	line        int
	optionsLine int
}

// ReadRoles reads a repository roles file (`.leapmux/conf/roles.yaml`) in YAML or JSON.
// Every validation failure returns a *yamlfile.Error with its line number.
func ReadRoles(data []byte) ([]*leapmuxv1.MemoryRole, error) {
	var (
		rawRoles []Role
		hasRoles bool
		topLine  int
	)
	err := yamlfile.Read(data, func(o *yamlfile.Object) {
		o.Is("a roles file")
		topLine = o.Line
		hasRoles = o.LineOf("roles") > 0
		for _, item := range o.Objects("roles") {
			rawRoles = append(rawRoles, readRole(item))
		}
	})
	if err != nil {
		return nil, err
	}
	if !hasRoles {
		return nil, yamlfile.Errorf(topLine, `a roles file must have a "roles" list`)
	}
	seenNames := map[string]int{}
	roles := make([]*leapmuxv1.MemoryRole, 0, len(rawRoles))
	for _, r := range rawRoles {
		built, err := buildRole(r)
		if err != nil {
			return nil, err
		}
		key := strings.ToLower(built.GetName())
		if firstLine, dup := seenNames[key]; dup {
			return nil, yamlfile.Errorf(r.Name.Line, "another role already has the name %q (line %d)", built.GetName(), firstLine)
		}
		seenNames[key] = r.Name.Line
		roles = append(roles, built)
	}
	return roles, nil
}

// ReadAgents reads an agent list file (YAML or JSON) as printed by `leapmux role get --agents`.
// Every validation failure returns a *yamlfile.Error with its line number.
func ReadAgents(data []byte) ([]*leapmuxv1.RoleAgent, error) {
	var rawAgents []Agent
	err := yamlfile.ReadList(data, func(items []*yamlfile.Object) {
		for _, item := range items {
			rawAgents = append(rawAgents, readAgent(item))
		}
	})
	if err != nil {
		return nil, err
	}
	return buildAgents(rawAgents)
}

// WriteAgents renders a role's agent list as YAML, matching what stands under `agents:` in `.leapmux/conf/roles.yaml`.
func WriteAgents(agents []*leapmuxv1.RoleAgent) ([]byte, error) {
	list := agentsOf(agents)
	if len(list) == 0 {
		return []byte("[]\n"), nil
	}
	return yamlfile.Write(list)
}

// agentsOf converts proto RoleAgents into file Agent entries.
func agentsOf(agents []*leapmuxv1.RoleAgent) []Agent {
	if len(agents) == 0 {
		return nil
	}
	out := make([]Agent, 0, len(agents))
	for _, a := range agents {
		out = append(out, agentOf(a))
	}
	return out
}

// agentOf converts one proto RoleAgent into a file Agent entry.
func agentOf(a *leapmuxv1.RoleAgent) Agent {
	var entry Agent
	if p := a.GetProvider(); p != leapmuxv1.AgentProvider_AGENT_PROVIDER_UNSPECIFIED {
		alias := agentlabels.CLIAlias(p)
		if alias == "" {
			alias = p.String()
		}
		entry.Provider = yamlfile.Of(alias)
	}
	if a.GetModel() != "" {
		entry.Model = yamlfile.Of(a.GetModel())
	}
	if a.GetEffort() != "" {
		entry.Effort = yamlfile.Of(a.GetEffort())
	}
	if preset := a.GetPermissionPreset(); preset != leapmuxv1.PermissionPresetKind_PERMISSION_PRESET_KIND_UNSPECIFIED {
		entry.Permissions = yamlfile.Of(optionids.PermissionPresetName(preset))
	} else if a.GetPermissionMode() != "" {
		entry.PermissionMode = yamlfile.Of(a.GetPermissionMode())
	}
	if len(a.GetOptions()) > 0 {
		entry.Options = make(map[string]text, len(a.GetOptions()))
		for _, k := range slices.Sorted(maps.Keys(a.GetOptions())) {
			if v := a.GetOptions()[k]; v != "" {
				entry.Options[k] = yamlfile.Of(v)
			}
		}
	}
	for _, w := range a.GetWorkers() {
		entry.Workers = append(entry.Workers, yamlfile.Of(w))
	}
	for _, s := range a.GetSystems() {
		entry.Systems = append(entry.Systems, yamlfile.Of(s))
	}
	return entry
}

func readRole(o *yamlfile.Object) Role {
	o.Is("a role")
	r := Role{
		line:         o.Line,
		Name:         yamlfile.Take[string](o, "name"),
		When:         yamlfile.Take[string](o, "when"),
		Instructions: yamlfile.Take[string](o, "instructions"),
	}
	for _, item := range o.Objects("agents") {
		r.Agents = append(r.Agents, readAgent(item))
	}
	return r
}

func readAgent(o *yamlfile.Object) Agent {
	o.Is("an agent")
	optsLine := o.LineOf("options")
	opts := launchspec.ReadOptionSet(o)
	return Agent{
		line:           o.Line,
		optionsLine:    optsLine,
		Provider:       yamlfile.Take[string](o, "provider"),
		Model:          opts.Model,
		Effort:         opts.Effort,
		Permissions:    yamlfile.Take[string](o, "permissions"),
		PermissionMode: opts.PermissionMode,
		Options:        opts.Options,
		Workers:        yamlfile.TakeStrings(o, "workers"),
		Systems:        yamlfile.TakeStrings(o, "systems"),
	}
}

func buildRole(r Role) (*leapmuxv1.MemoryRole, error) {
	name := strings.TrimSpace(r.Name.V)
	nameLine := cmp.Or(r.Name.Line, r.line)
	if name == "" {
		return nil, yamlfile.Errorf(nameLine, "a role needs a name")
	}
	if strings.ContainsFunc(name, unicode.IsControl) {
		return nil, yamlfile.Errorf(nameLine, "the name of a role is one line")
	}
	if err := checkTextField(nameLine, "name", name, contracts.MemoryLimitsRoleNameMaxBytes); err != nil {
		return nil, err
	}
	when := strings.TrimSpace(r.When.V)
	if err := checkTextField(r.When.Line, "when", when, contracts.MemoryLimitsRoleWhenToUseMaxBytes); err != nil {
		return nil, err
	}
	instructions := strings.TrimSpace(r.Instructions.V)
	if err := checkTextField(r.Instructions.Line, "instructions", instructions, contracts.MemoryLimitsInstructionsMaxBytes); err != nil {
		return nil, err
	}
	agents, err := buildAgents(r.Agents)
	if err != nil {
		return nil, err
	}
	role := &leapmuxv1.MemoryRole{
		Name:         name,
		WhenToUse:    when,
		Instructions: instructions,
		Agents:       agents,
	}
	checked, err := memory.CheckRole(role)
	if err != nil {
		return nil, yamlfile.Errorf(r.line, "%s", err.Error())
	}
	return checked, nil
}

func buildAgents(raw []Agent) ([]*leapmuxv1.RoleAgent, error) {
	type parsedAgent struct {
		raw   Agent
		proto *leapmuxv1.RoleAgent
	}
	parsed := make([]parsedAgent, 0, len(raw))
	for _, a := range raw {
		built, err := buildAgent(a)
		if err != nil {
			return nil, err
		}
		if built != nil {
			parsed = append(parsed, parsedAgent{raw: a, proto: built})
		}
	}
	if len(parsed) > contracts.MemoryLimitsRoleAgentsMax {
		over := parsed[contracts.MemoryLimitsRoleAgentsMax]
		return nil, yamlfile.Errorf(over.raw.line, "a role can have at most %d agents", contracts.MemoryLimitsRoleAgentsMax)
	}
	several := len(parsed) > 1
	out := make([]*leapmuxv1.RoleAgent, 0, len(parsed))
	for _, item := range parsed {
		if several && item.proto.GetProvider() == leapmuxv1.AgentProvider_AGENT_PROVIDER_UNSPECIFIED {
			return nil, yamlfile.Errorf(item.raw.line, "choose a provider for each agent when a role has more than one")
		}
		out = append(out, item.proto)
	}
	// Run memory.CheckRole as a safety net so file rules and store rules stay aligned.
	if _, err := memory.CheckRole(&leapmuxv1.MemoryRole{Name: "role", Agents: out}); err != nil {
		line := 0
		if len(parsed) > 0 {
			line = parsed[0].raw.line
		}
		return nil, yamlfile.Errorf(line, "%s", err.Error())
	}
	return out, nil
}

func buildAgent(a Agent) (*leapmuxv1.RoleAgent, error) {
	out := &leapmuxv1.RoleAgent{}
	if a.Provider.Set {
		p, err := launchspec.ParseProvider(a.Provider, nil)
		if err != nil {
			return nil, err
		}
		out.Provider = p
	}
	if a.Model.Set {
		v, err := nonEmptyText(a.Model, "model")
		if err != nil {
			return nil, err
		}
		if err := checkNoSecret(a.Model.Line, v); err != nil {
			return nil, err
		}
		out.Model = v
	}
	if a.Effort.Set {
		v, err := nonEmptyText(a.Effort, "effort")
		if err != nil {
			return nil, err
		}
		if err := checkNoSecret(a.Effort.Line, v); err != nil {
			return nil, err
		}
		out.Effort = v
	}
	if a.Permissions.Set && a.PermissionMode.Set {
		return nil, yamlfile.Errorf(max(a.Permissions.Line, a.PermissionMode.Line), "choose permissions or permission_mode, not both")
	}
	if a.Permissions.Set {
		preset, err := launchspec.PermissionPreset(a.Permissions, nil)
		if err != nil {
			return nil, err
		}
		out.Permissions = &leapmuxv1.RoleAgent_PermissionPreset{PermissionPreset: preset}
	}
	if a.PermissionMode.Set {
		v, err := nonEmptyText(a.PermissionMode, "permission_mode")
		if err != nil {
			return nil, err
		}
		if out.Provider == leapmuxv1.AgentProvider_AGENT_PROVIDER_UNSPECIFIED {
			return nil, yamlfile.Errorf(a.PermissionMode.Line, "permission_mode belongs to a provider; set provider also")
		}
		if err := checkNoSecret(a.PermissionMode.Line, v); err != nil {
			return nil, err
		}
		out.Permissions = &leapmuxv1.RoleAgent_PermissionMode{PermissionMode: v}
	}
	if len(a.Options) > 0 {
		out.Options = make(map[string]string, len(a.Options))
		for _, k := range slices.Sorted(maps.Keys(a.Options)) {
			val := a.Options[k]
			if k == "" || k != strings.TrimSpace(k) {
				return nil, yamlfile.Errorf(val.Line, "%q is not the ID of an option", k)
			}
			switch k {
			case optionids.Model, optionids.Effort, optionids.PermissionMode:
				return nil, yamlfile.Errorf(val.Line, "set %s in its own field, not in options", k)
			}
			v, err := nonEmptyText(val, "options."+k)
			if err != nil {
				return nil, err
			}
			if err := checkNoSecret(val.Line, k); err != nil {
				return nil, err
			}
			if err := checkNoSecret(val.Line, v); err != nil {
				return nil, err
			}
			out.Options[k] = v
		}
		if out.Provider == leapmuxv1.AgentProvider_AGENT_PROVIDER_UNSPECIFIED {
			return nil, yamlfile.Errorf(cmp.Or(a.optionsLine, a.line), "options belong to a provider; set provider also")
		}
	}
	if len(a.Workers) > contracts.MemoryLimitsRoleLimitsMax {
		return nil, yamlfile.Errorf(a.Workers[contracts.MemoryLimitsRoleLimitsMax].Line, "an agent can list at most %d machines", contracts.MemoryLimitsRoleLimitsMax)
	}
	for i, w := range a.Workers {
		v, err := nonEmptyText(w, "workers")
		if err != nil {
			return nil, yamlfile.Errorf(w.Line, "workers[%d] is empty", i)
		}
		if err := checkNoSecret(w.Line, v); err != nil {
			return nil, err
		}
		out.Workers = append(out.Workers, v)
	}
	for _, s := range a.Systems {
		v := strings.TrimSpace(s.V)
		if !slices.Contains(memory.ValidRoleSystems, v) {
			return nil, yamlfile.Errorf(s.Line, "unknown system %q; use macos, linux, or windows", s.V)
		}
		out.Systems = append(out.Systems, v)
	}
	if out.GetProvider() == leapmuxv1.AgentProvider_AGENT_PROVIDER_UNSPECIFIED &&
		out.GetModel() == "" &&
		out.GetEffort() == "" &&
		out.GetPermissions() == nil &&
		len(out.Options) == 0 &&
		len(out.Workers) == 0 &&
		len(out.Systems) == 0 {
		return nil, nil
	}
	return out, nil
}

func nonEmptyText(v text, name string) (string, error) {
	trimmed := strings.TrimSpace(v.V)
	if trimmed == "" {
		return "", yamlfile.Errorf(v.Line, "%s is empty", name)
	}
	return trimmed, nil
}

func checkTextField(line int, name, value string, maxBytes int) error {
	if len(value) > maxBytes {
		return yamlfile.Errorf(line, "%s holds %d bytes; use at most %d bytes", name, len(value), maxBytes)
	}
	return checkNoSecret(line, value)
}

func checkNoSecret(line int, value string) error {
	if secret := memory.FindSecret(value); secret != "" {
		return yamlfile.Errorf(line, "this text contains %s; remove it and save again", memory.SecretPhrase(secret))
	}
	return nil
}
