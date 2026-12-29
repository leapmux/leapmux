package cmd

import (
	"errors"
	"slices"
	"strings"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/launchspec"
	"github.com/leapmux/leapmux/internal/util/yamlfile"
)

// launchFlagName spells a key of launchspec as the flag of `agent open`, `agent fork`, `agent set`, and `terminal open`.
func launchFlagName(key string) string {
	if id, ok := strings.CutPrefix(key, "options."); ok {
		return "--option " + id
	}
	switch key {
	case "working_dir":
		return "--dir"
	case "additional_dirs":
		return "--add-dir"
	case "base_branch":
		return "--base"
	default:
		return "--" + strings.ReplaceAll(key, "_", "-")
	}
}

// writtenFlag returns the value of a flag. It has none when the command line does not state the flag.
func writtenFlag(inv *cli.Invocation, name string) launchspec.Text {
	if !inv.Changed(name) {
		return launchspec.Text{}
	}
	return yamlfile.Of(stringFlag(inv, name))
}

// gitFlags returns what the Git flags state.
func gitFlags(inv *cli.Invocation) launchspec.Git {
	return launchspec.Git{
		Worktree:    writtenFlag(inv, "worktree"),
		UseWorktree: writtenFlag(inv, "use-worktree"),
		Checkout:    writtenFlag(inv, "checkout"),
		NewBranch:   writtenFlag(inv, "new-branch"),
		BaseBranch:  writtenFlag(inv, "base"),
	}
}

// optionFlags returns what --model, --effort, --permission-mode, and each --option key=value state. An empty text for one
// of the first three states nothing.
func optionFlags(model, effort, permissionMode string, options []string) (launchspec.OptionSet, error) {
	stated := func(value string) launchspec.Text {
		if value == "" {
			return launchspec.Text{}
		}
		return yamlfile.Of(value)
	}
	set := launchspec.OptionSet{Model: stated(model), Effort: stated(effort), PermissionMode: stated(permissionMode)}
	for _, option := range options {
		id, value, err := splitKV(option)
		if err != nil {
			return launchspec.OptionSet{}, cli.Wrap(cli.CodeUsage, err, "")
		}
		if _, twice := set.Options[id]; twice {
			return launchspec.OptionSet{}, cli.Usagef("option %q is set more than once, by two --option; set it exactly once", id)
		}
		if set.Options == nil {
			set.Options = map[string]launchspec.Text{}
		}
		set.Options[id] = yamlfile.Of(value)
	}
	return set, nil
}

// launchSpecFlags returns what the flags of `agent open` or `agent fork` state about the new agent.
func launchSpecFlags(inv *cli.Invocation) (launchspec.Spec, error) {
	options, err := optionFlags(stringFlag(inv, "model"), stringFlag(inv, "effort"), stringFlag(inv, "permission-mode"), inv.StringArray("option"))
	if err != nil {
		return launchspec.Spec{}, err
	}
	spec := launchspec.Spec{
		Role:           writtenFlag(inv, roleFlag),
		OptionSet:      options,
		Permissions:    writtenFlag(inv, permissionsFlag),
		WorkingDir:     writtenFlag(inv, "dir"),
		Git:            gitFlags(inv),
		InheritsFolder: inv.Command.Flag("fresh") != nil, // Only `agent fork` has this flag.
	}
	// An empty --provider selects the default one.
	if provider := writtenFlag(inv, "provider"); strings.TrimSpace(provider.V) != "" {
		spec.Provider = provider
	}
	// The command that repeats a launch without a folder states --dir= with the hash of the launch.
	if spec.WorkingDir.V == "" && inv.Changed(launchReplayHashFlag) {
		spec.WorkingDir = launchspec.Text{}
	}
	if boolFlag(inv, "scratch") {
		spec.Scratch = yamlfile.Of(true)
	}
	for _, dir := range inv.StringArray("add-dir") {
		spec.AdditionalDirs = append(spec.AdditionalDirs, yamlfile.Of(dir))
	}
	if inv.Changed(noWorkspaceMemoryFlag) {
		spec.WorkspaceMemory = yamlfile.Of(!boolFlag(inv, noWorkspaceMemoryFlag))
	}
	return spec, nil
}

// specError turns a fault of launchspec or yamlfile into an error of the CLI. A fault is a usage error, except when it
// carries the error of a search, such as of the one for a role.
func specError(err error) error {
	fault, ok := errors.AsType[*yamlfile.Error](err)
	switch {
	case !ok:
		return err
	case fault.Err == nil:
		usage := cli.Usagef("%s", fault.Error())
		if fault.Hint != "" {
			usage = usage.WithHint("%s", fault.Hint)
		}
		return usage
	case fault.Line == 0:
		return fault.Err
	}
	found := *cli.FromError(fault.Err)
	found.Hints = slices.Clone(found.Hints)
	found.Message = yamlfile.Errorf(fault.Line, "%s", found.Message).Error()
	return &found
}

// launchWithRole builds the launch of a spec and returns the resolved role view, if any.
// The provider stays open when the spec states none, so the caller decides whether the role or a default supplies it.
func launchWithRole(spec *launchspec.Spec, names launchspec.Names, findRole func(handle string) (*leapmuxv1.MemoryRoleView, error)) (*leapmuxv1.AgentLaunch, *leapmuxv1.MemoryRoleView, error) {
	var role *leapmuxv1.MemoryRoleView
	launch, err := spec.Build(names, func(handle string) (id string, err error) {
		role, err = findRole(handle)
		return role.GetRoleId(), err
	})
	if err != nil {
		return nil, nil, specError(err)
	}
	return launch, role, nil
}
