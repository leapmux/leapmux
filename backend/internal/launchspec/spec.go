// Package launchspec holds what a person writes to start an agent, and turns it into an AgentLaunch. The flags of
// `leapmux agent open` and `leapmux agent fork`, an agent tab in the file of `leapmux workspace apply`, and the block
// `agent:` in the file of an Automation all use it, so one choice has one rule in every place.
//
// The command line and the Worker both import this package. So it imports neither of them.
package launchspec

import (
	"maps"
	"slices"
	"strings"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/agentlabels"
	"github.com/leapmux/leapmux/internal/util/optionids"
	"github.com/leapmux/leapmux/internal/util/yamlfile"
)

// NoRole is what a person writes for an agent without a role.
const NoRole = "none"

// Text is a text that somebody wrote.
type Text = yamlfile.Value[string]

// The keys of a file that a message also needs without a value of them.
const (
	keyWorkingDir     = "working_dir"
	keyAdditionalDirs = "additional_dirs"
	keyScratch        = "scratch"
	keyWorktree       = "worktree"
	keyUseWorktree    = "use_worktree"
	keyCheckout       = "checkout"
	keyNewBranch      = "new_branch"
	keyBaseBranch     = "base_branch"
	keyModel          = "model"
	keyEffort         = "effort"
	keyPermissionMode = "permission_mode"
	keyOptions        = "options"
	keyPermissions    = "permissions"
)

// DefaultPermissions is what a person writes for the program's own default permissions.
const DefaultPermissions = "default"

// Names spells a key for a message. An option of `options` arrives as "options.<id>". Nil spells it as in a file.
type Names func(key string) string

func (n Names) of(key string) string {
	if n == nil {
		return key
	}
	return n(key)
}

// OptionSet holds the options of an agent: three with a key of their own, and the others by their ID.
type OptionSet struct {
	Model          Text            `json:"model,omitzero" yaml:"model,omitempty"`
	Effort         Text            `json:"effort,omitzero" yaml:"effort,omitempty"`
	PermissionMode Text            `json:"permission_mode,omitzero" yaml:"permission_mode,omitempty"`
	Options        map[string]Text `json:"options,omitempty" yaml:"options,omitempty"`
}

// ownKeys has the options with a key of their own, in the order of the file.
func (o *OptionSet) ownKeys() []struct {
	key, id string
	value   *Text
} {
	return []struct {
		key, id string
		value   *Text
	}{
		{keyModel, optionids.Model, &o.Model},
		{keyEffort, optionids.Effort, &o.Effort},
		{keyPermissionMode, optionids.PermissionMode, &o.PermissionMode},
	}
}

// Map returns the options by their ID. It refuses an option that stands in two places, because one of them would replace
// the other one.
func (o *OptionSet) Map(names Names) (map[string]string, error) {
	options := map[string]string{}
	for _, own := range o.ownKeys() {
		if !own.value.Set {
			continue
		}
		value, err := nonEmpty(*own.value, names.of(own.key))
		if err != nil {
			return nil, err
		}
		if other, twice := o.Options[own.id]; twice {
			return nil, yamlfile.Errorf(max(own.value.Line, other.Line), "option %q is set more than once, by %s and %s; set it exactly once",
				own.id, names.of(own.key), names.of(keyOptions+"."+own.id))
		}
		options[own.id] = value
	}
	for _, id := range slices.Sorted(maps.Keys(o.Options)) {
		text := o.Options[id]
		if id == "" || id != strings.TrimSpace(id) {
			return nil, yamlfile.Errorf(text.Line, "%q is not the ID of an option", id)
		}
		value, err := nonEmpty(text, names.of(keyOptions+"."+id))
		if err != nil {
			return nil, err
		}
		options[id] = value
	}
	return options, nil
}

func nonEmpty(text Text, name string) (string, error) {
	value := strings.TrimSpace(text.V)
	if value == "" {
		return "", yamlfile.Errorf(text.Line, "%s is empty", name)
	}
	return value, nil
}

// PermissionPreset returns the standard permission preset that text states, or UNSPECIFIED when nobody wrote one.
func PermissionPreset(text Text, names Names) (leapmuxv1.PermissionPresetKind, error) {
	const none = leapmuxv1.PermissionPresetKind_PERMISSION_PRESET_KIND_UNSPECIFIED
	if !text.Set {
		return none, nil
	}
	word, err := nonEmpty(text, names.of(keyPermissions))
	if err != nil {
		return none, err
	}
	kind, ok := optionids.ParsePermissionPreset(word)
	if !ok {
		return none, yamlfile.Errorf(text.Line, "%s is %q; use %s", names.of(keyPermissions), word, strings.Join(optionids.PermissionPresetNames(), " or "))
	}
	return kind, nil
}

// Spec holds what somebody wrote for a new agent, with the line of each value. The tags are the keys of a file, and their
// order is the one of the file.
type Spec struct {
	// Role is the name of a role, its ID, a unique prefix of its ID, or NoRole.
	Role            Text `json:"role,omitzero" yaml:"role,omitempty"`
	Provider        Text `json:"provider,omitzero" yaml:"provider,omitempty"`
	OptionSet       `yaml:",inline"`
	Permissions     Text                 `json:"permissions,omitzero" yaml:"permissions,omitempty"`
	WorkingDir      Text                 `json:"working_dir,omitzero" yaml:"working_dir,omitempty"`
	Scratch         yamlfile.Value[bool] `json:"scratch,omitzero" yaml:"scratch,omitempty"`
	AdditionalDirs  []Text               `json:"additional_dirs,omitempty" yaml:"additional_dirs,omitempty"`
	Git             `yaml:",inline"`
	WorkspaceMemory yamlfile.Value[bool] `json:"workspace_memory,omitzero" yaml:"workspace_memory,omitempty"`
	// InheritsFolder is true for a fork. Its additional folders then need no working folder, because the agent that it
	// copies gives one.
	InheritsFolder bool `json:"-" yaml:"-"`
}

// ReadOptionSet takes the option keys of an agent from an object of a file.
func ReadOptionSet(o *yamlfile.Object) OptionSet {
	return OptionSet{
		Model:          yamlfile.Take[string](o, keyModel),
		Effort:         yamlfile.Take[string](o, keyEffort),
		PermissionMode: yamlfile.Take[string](o, keyPermissionMode),
		Options:        yamlfile.TakeTexts(o, keyOptions),
	}
}

// Read takes the keys of a launch from an object of a file.
func Read(o *yamlfile.Object) Spec {
	return Spec{
		Role:            yamlfile.Take[string](o, "role"),
		Provider:        yamlfile.Take[string](o, "provider"),
		OptionSet:       ReadOptionSet(o),
		Permissions:     yamlfile.Take[string](o, keyPermissions),
		WorkingDir:      yamlfile.TakePath(o, keyWorkingDir),
		Scratch:         yamlfile.Take[bool](o, keyScratch),
		AdditionalDirs:  yamlfile.TakePaths(o, keyAdditionalDirs),
		Git:             ReadGit(o),
		WorkspaceMemory: yamlfile.Take[bool](o, "workspace_memory"),
	}
}

// RoleResolver returns the ID of the role that a person wrote as its name, its ID, or a unique prefix of its ID. It never
// gets NoRole, and it returns an error for a role that does not exist.
type RoleResolver func(handle string) (id string, err error)

// Build returns the launch that a spec describes. Its error is an *yamlfile.Error, also for an error of roles.
//
// The launch has no provider when the spec states none. The caller then chooses one: the program of the role, or its own
// default.
func (s *Spec) Build(names Names, roles RoleResolver) (*leapmuxv1.AgentLaunch, error) {
	launch, err := s.BuildWithoutRole(names)
	if err != nil || !s.Role.Set {
		return launch, err
	}
	if handle := strings.TrimSpace(s.Role.V); handle == NoRole {
		launch.RoleId = new("")
	} else {
		id, err := roles(handle)
		if err != nil {
			return nil, &yamlfile.Error{Line: s.Role.Line, Err: err}
		}
		launch.RoleId = &id
	}
	return launch, nil
}

// BuildWithoutRole is Build for a caller that cannot search for a role yet. The command line finds every fault with it
// before it connects to a Worker.
func (s *Spec) BuildWithoutRole(names Names) (*leapmuxv1.AgentLaunch, error) {
	if err := s.checkFolders(names); err != nil {
		return nil, err
	}
	launch := &leapmuxv1.AgentLaunch{WorkingDir: s.WorkingDir.V, Scratch: s.Scratch.V}
	for _, dir := range s.AdditionalDirs {
		launch.AdditionalDirs = append(launch.AdditionalDirs, dir.V)
	}
	var err error
	if launch.Options, err = s.Map(names); err != nil {
		return nil, err
	}
	if s.Permissions.Set {
		word, err := nonEmpty(s.Permissions, names.of(keyPermissions))
		if err != nil {
			return nil, err
		}
		if word == DefaultPermissions {
			launch.DefaultPermissions = true
		} else {
			kind, ok := optionids.ParsePermissionPreset(word)
			if !ok {
				choices := append(optionids.PermissionPresetNames(), DefaultPermissions)
				return nil, yamlfile.Errorf(s.Permissions.Line, "%s is %q; use %s, or %s",
					names.of(keyPermissions), word, strings.Join(choices[:len(choices)-1], ", "), choices[len(choices)-1])
			}
			launch.PermissionPreset = kind
		}
	}
	if s.Provider.Set {
		if launch.AgentProvider, err = ParseProvider(s.Provider, names); err != nil {
			return nil, err
		}
	}
	if launch.DefaultPermissions &&
		launch.AgentProvider != leapmuxv1.AgentProvider_AGENT_PROVIDER_DEEPSEEK_HARNESS &&
		launch.Options[optionids.PermissionMode] != "" {
		return nil, yamlfile.Errorf(s.Permissions.Line, "%s cannot be combined with %s", names.of(keyPermissions)+" "+DefaultPermissions, names.of(keyPermissionMode))
	}
	if s.Role.Set {
		if _, err := nonEmpty(s.Role, names.of("role")); err != nil {
			return nil, err
		}
	}
	if launch.GitSetup, err = s.Setup(names); err != nil {
		return nil, err
	}
	if s.WorkspaceMemory.Set {
		launch.WithoutWorkspaceMemory = new(!s.WorkspaceMemory.V)
	}
	return launch, nil
}

// ParseProvider parses the provider name in text, returning an *yamlfile.Error with a hint listing accepted aliases.
func ParseProvider(text Text, names Names) (leapmuxv1.AgentProvider, error) {
	word, err := nonEmpty(text, names.of("provider"))
	if err != nil {
		return 0, err
	}
	kind, ok := agentlabels.ParseProvider(word)
	if !ok {
		fault := yamlfile.Errorf(text.Line, "unknown %s %q", names.of("provider"), word)
		fault.Hint = "accepted values: " + strings.Join(agentlabels.AllAliases(), ", ")
		return 0, fault
	}
	return kind, nil
}

func (s *Spec) checkFolders(names Names) error {
	if s.WorkingDir.Set && strings.TrimSpace(s.WorkingDir.V) == "" {
		return yamlfile.Errorf(s.WorkingDir.Line, "%s is empty", names.of(keyWorkingDir))
	}
	if s.Scratch.V {
		others := []keyed{{keyWorkingDir, s.WorkingDir}}
		if len(s.AdditionalDirs) > 0 {
			others = append(others, keyed{keyAdditionalDirs, s.AdditionalDirs[0]})
		}
		others = append(append(others, s.modes()...), keyed{keyBaseBranch, s.BaseBranch})
		if other := written(others); len(other) > 0 {
			return yamlfile.Errorf(max(s.Scratch.Line, other[0].value.Line), "%s cannot be combined with %s", names.of(keyScratch), names.of(other[0].key))
		}
	}
	chosen := []string{s.WorkingDir.V}
	for _, dir := range s.AdditionalDirs {
		if strings.TrimSpace(dir.V) == "" {
			return yamlfile.Errorf(dir.Line, "an additional directory is empty")
		}
		if slices.Contains(chosen, dir.V) {
			return yamlfile.Errorf(dir.Line, "choose each directory only once")
		}
		chosen = append(chosen, dir.V)
	}
	if len(s.AdditionalDirs) > 0 && !s.WorkingDir.Set && !s.InheritsFolder {
		return yamlfile.Errorf(s.AdditionalDirs[0].Line, "%s requires %s", names.of(keyAdditionalDirs), names.of(keyWorkingDir))
	}
	return nil
}

// FromLaunch returns the spec that Build turns into launch, for a file. roleName returns the name of a role, or "" when it
// does not know the role. Nil knows none.
//
// It leaves out what no file states: checkout_pin_id.
func FromLaunch(launch *leapmuxv1.AgentLaunch, roleName func(id string) string) Spec {
	s := Spec{Git: gitOf(launch.GetGitSetup())}
	if launch != nil && launch.RoleId != nil {
		s.Role = yamlfile.Of(roleHandle(launch.GetRoleId(), roleName))
	}
	if kind := launch.GetAgentProvider(); kind != leapmuxv1.AgentProvider_AGENT_PROVIDER_UNSPECIFIED {
		alias := agentlabels.CLIAlias(kind)
		if alias == "" {
			alias = kind.String() // A newer Worker has it. The reader then says that it does not know this program.
		}
		s.Provider = yamlfile.Of(alias)
	}
	own := map[string]*Text{}
	for _, option := range s.ownKeys() {
		own[option.id] = option.value
	}
	for id, value := range launch.GetOptions() {
		switch target := own[id]; {
		case value == "": // The Worker takes it for a choice that nobody made.
		case target != nil:
			*target = yamlfile.Of(value)
		default:
			if s.Options == nil {
				s.Options = map[string]Text{}
			}
			s.Options[id] = yamlfile.Of(value)
		}
	}
	if kind := launch.GetPermissionPreset(); kind != leapmuxv1.PermissionPresetKind_PERMISSION_PRESET_KIND_UNSPECIFIED {
		s.Permissions = yamlfile.Of(optionids.PermissionPresetName(kind))
	} else if launch.GetDefaultPermissions() {
		s.Permissions = yamlfile.Of(DefaultPermissions)
	}
	if launch.GetWorkingDir() != "" {
		s.WorkingDir = yamlfile.Of(launch.GetWorkingDir())
	}
	if launch.GetScratch() {
		s.Scratch = yamlfile.Of(true)
	}
	for _, dir := range launch.GetAdditionalDirs() {
		s.AdditionalDirs = append(s.AdditionalDirs, yamlfile.Of(dir))
	}
	if launch != nil && launch.WithoutWorkspaceMemory != nil {
		s.WorkspaceMemory = yamlfile.Of(!launch.GetWithoutWorkspaceMemory())
	}
	return s
}

// roleHandle returns what a person writes for a role. A role can have the name "none", and only its ID then finds it.
func roleHandle(id string, roleName func(id string) string) string {
	if id == "" {
		return NoRole
	}
	if roleName != nil {
		if name := roleName(id); name != "" && name != NoRole {
			return name
		}
	}
	return "id:" + id
}
