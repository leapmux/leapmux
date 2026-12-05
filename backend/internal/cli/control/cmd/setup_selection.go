package cmd

import (
	"fmt"
	"slices"
	"strings"

	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/spf13/pflag"
)

const (
	commandsTool   = pb.SetupTool_SETUP_TOOL_COMMANDS
	completionTool = pb.SetupTool_SETUP_TOOL_COMPLETION
	skillsTool     = pb.SetupTool_SETUP_TOOL_SKILLS
)

type setupSelection struct {
	tools                 map[pb.SetupTool]bool
	choices               map[string]bool
	dirs, shells, targets []string
	allShells             bool
	allTools              bool
	keepDefaultTools      bool
	mode                  pb.SetupMode
	repairs               []*pb.SetupRepair
	reviewOperation       string
	reviewUnit            string
}

func pairedFlag(inv *cli.Invocation, name string) (value, changed bool, err error) {
	positive, negative := inv.Changed(name), inv.Changed("no-"+name)
	if positive && negative {
		return false, false, cli.Usagef("--%s and --no-%s exclude each other", name, name)
	}
	if positive {
		return boolFlag(inv, name), true, nil
	}
	if negative {
		return !boolFlag(inv, "no-"+name), true, nil
	}
	return false, false, nil
}
func parseSetupShell(value string) (pb.SetupShell, error) {
	value = strings.ToUpper(strings.TrimSpace(value))
	switch value {
	case "NU":
		value = "NUSHELL"
	case "PWSH":
		value = "POWERSHELL"
	}
	if n := pb.SetupShell_value["SETUP_SHELL_"+value]; n != 0 {
		return pb.SetupShell(n), nil
	}
	return 0, cli.Usagef("unknown completion shell %q", strings.ToLower(value))
}
func shellName(shell pb.SetupShell) string {
	return strings.ToLower(strings.TrimPrefix(shell.String(), "SETUP_SHELL_"))
}
func setupKeyName(k *pb.SetupKey) string {
	switch t := k.GetOption().(type) {
	case *pb.SetupKey_Tool:
		return "tool " + strings.ToLower(strings.TrimPrefix(t.Tool.String(), "SETUP_TOOL_"))
	case *pb.SetupKey_CliDirectory:
		return "cli-dir " + strings.ToLower(strings.TrimPrefix(t.CliDirectory.String(), "SETUP_DIRECTORY_"))
	case *pb.SetupKey_Completion:
		return "shell " + shellName(t.Completion)
	case *pb.SetupKey_StartupProfileId:
		return "profile " + t.StartupProfileId
	case *pb.SetupKey_SkillName:
		return "skill " + t.SkillName
	case *pb.SetupKey_SkillTarget:
		return "target " + t.SkillTarget
	case *pb.SetupKey_StartupUpdates:
		return "auto-sync"
	default:
		return ""
	}
}
func addSetupFlags(f *pflag.FlagSet) {
	addDestinationFlags(f)
	f.Bool("all", false, "select all applicable tool groups")
	f.Bool("path", false, "include installation of leapmux and lmx in the selected CLI directories")
	f.Bool("no-path", false, "skip command installation in this run")
	f.Bool("completion", false, "include completion for the selected shells")
	f.Bool("no-completion", false, "skip shell completion in this run and keep installed scripts")
	f.Bool("skills", false, "include Agent Skills in this run")
	f.Bool("no-skills", false, "skip Agent Skills in this run and keep installed copies")
	f.Bool("auto-sync", false, "refresh selected skills at Worker startup")
	f.Bool("no-auto-sync", false, "stop refreshing skills at Worker startup and keep installed copies")
	f.StringArray("cli-dir", nil, "select a CLI directory (user or system)")
	f.StringArray("shell", nil, "select a shell family")
	f.Bool("all-shells", false, "select every detected shell")
	f.StringArray("target", nil, "select a skill directory by its ID from setup status")
	f.StringArray("startup-file", nil, "enable the startup-file edit for a shell")
	f.StringArray("no-startup-file", nil, "disable the startup-file edit for a shell")
	addApplyFlags(f)
}
func addApplyFlags(f *pflag.FlagSet) {
	f.Bool("yes", false, "confirm the reviewed changes")
	f.Bool("dry-run", false, "preview without writing")
}
func parseSelection(inv *cli.Invocation, completion bool) (setupSelection, error) {
	s := setupSelection{tools: map[pb.SetupTool]bool{}, choices: map[string]bool{}, mode: pb.SetupMode_SETUP_MODE_CONFIGURE}
	if completion {
		s.tools[completionTool] = true
		if inv.Command.Name() == "uninstall" {
			s.mode = pb.SetupMode_SETUP_MODE_UNINSTALL_COMPLETION
		}
	}
	if !completion {
		s.allTools = boolFlag(inv, "all")
		for _, entry := range []struct {
			name string
			tool pb.SetupTool
		}{{"path", commandsTool}, {"completion", completionTool}, {"skills", skillsTool}} {
			v, set, err := pairedFlag(inv, entry.name)
			if err != nil {
				return s, err
			}
			if set {
				s.tools[entry.tool] = v
			}
		}
		sync, set, err := pairedFlag(inv, "auto-sync")
		if err != nil {
			return s, err
		}
		if set {
			s.choices["auto-sync"] = sync
		}
		for _, d := range inv.StringArray("cli-dir") {
			if d != "user" && d != "system" {
				return s, cli.Usagef("unknown CLI directory %q", d)
			}
			s.dirs = append(s.dirs, d)
		}
		for _, t := range inv.StringArray("target") {
			if strings.TrimSpace(t) == "" {
				return s, cli.Usagef("--target is empty")
			}
			s.targets = append(s.targets, t)
		}
		if err = s.requireTool(commandsTool, len(s.dirs) > 0); err != nil {
			return s, err
		}
		if err = s.requireTool(skillsTool, len(s.targets) > 0); err != nil {
			return s, err
		}
	}
	shells := inv.StringArray("shell")
	if completion && inv.HasArg("shell") {
		shells = append(shells, inv.Arg("shell"))
	}
	for _, raw := range shells {
		family, err := parseSetupShell(raw)
		if err != nil {
			return s, err
		}
		s.shells = append(s.shells, shellName(family))
	}
	s.allShells = boolFlag(inv, "all-shells")
	if s.allShells && len(shells) > 0 {
		return s, cli.Usagef("--all-shells excludes explicit shell families")
	}
	for _, flag := range []string{"startup-file", "no-startup-file"} {
		for _, raw := range inv.StringArray(flag) {
			family, err := parseSetupShell(raw)
			if err != nil {
				return s, err
			}
			key := "startup-file " + shellName(family)
			v := flag == "startup-file"
			if old, ok := s.choices[key]; ok && old != v {
				return s, cli.Usagef("opposing startup-file choices for %s", shellName(family))
			}
			s.choices[key] = v
		}
	}
	startup := inv.Changed("startup-file") || inv.Changed("no-startup-file")
	return s, s.requireTool(completionTool, len(shells) > 0 || s.allShells || startup)
}
func (s *setupSelection) requireTool(tool pb.SetupTool, needed bool) error {
	if !needed {
		return nil
	}
	if val, ok := s.tools[tool]; ok && !val {
		return cli.Usagef("disabled tool conflicts with its explicit options")
	}
	s.tools[tool] = true
	return nil
}
func optionValue(o *pb.SetupOption) bool {
	if o.SavedChoice != nil {
		return o.GetSavedChoice()
	}
	return o.SelectedByDefault
}
func (s setupSelection) toolSelected(option *pb.SetupOption) bool {
	selected, explicit := s.tools[option.Key.GetTool()]
	if explicit {
		return selected
	}
	return option.Applicable && (s.allTools || s.keepDefaultTools && optionValue(option))
}

func (s setupSelection) hasApplicableSkillTarget(status *pb.InspectSetupResponse) bool {
	return len(s.targets) == 0 || slices.ContainsFunc(status.Options, func(o *pb.SetupOption) bool {
		return o.Applicable && slices.Contains(s.targets, o.Key.GetSkillTarget())
	})
}

func (s setupSelection) intent(status *pb.InspectSetupResponse) *pb.SetupIntent {
	i := &pb.SetupIntent{DestinationId: status.DestinationId, Mode: s.mode}
	if len(s.repairs) != 0 {
		i.Repairs = slices.Clone(s.repairs)
		return i
	}
	hasSkillTarget := s.hasApplicableSkillTarget(status)
	for _, o := range status.Options {
		k := o.Key
		if !hasSkillTarget && (k.GetTool() == skillsTool || k.GetSkillTarget() != "" || k.GetSkillName() != "" || k.GetStartupUpdates() != nil) {
			continue
		}
		if group := k.GetTool(); group != 0 {
			if s.toolSelected(o) {
				i.Tools = append(i.Tools, group)
			}
			continue
		}
		name := setupKeyName(k)
		v, ok := s.choices[name]
		switch {
		case k.GetCliDirectory() != 0 && len(s.dirs) > 0:
			v, ok = slices.Contains(s.dirs, strings.TrimPrefix(name, "cli-dir ")), true
		case k.GetCompletion() != 0 && (s.allShells || len(s.shells) > 0):
			v, ok = s.allShells || slices.Contains(s.shells, shellName(k.GetCompletion())), true
		case k.GetSkillTarget() != "" && len(s.targets) > 0:
			v, ok = slices.Contains(s.targets, k.GetSkillTarget()), true
		case k.GetStartupProfileId() != "" && !ok:
			for _, p := range status.InstalledShells {
				if p.ProfileId == k.GetStartupProfileId() {
					v, ok = s.choices["startup-file "+shellName(p.Shell)]
					break
				}
			}
		}
		if ok && (o.Applicable || k.GetCliDirectory() != 0 || k.GetSkillTarget() != "" || k.GetStartupProfileId() != "") {
			i.Changes = append(i.Changes, &pb.SetupChoice{Key: k, Selected: v})
		}
	}
	return i
}

// An explicit group can have no eligible default directory. In that case
// Preview returns no file changes, but the requested installation is blocked.
func (s setupSelection) blockedReasons(status *pb.InspectSetupResponse) []string {
	var blocked []string
	for _, o := range status.Options {
		if o.Applicable {
			continue
		}
		switch {
		case o.Key.GetTool() == commandsTool && s.tools[commandsTool]:
			reason := "No CLI directory is available for command installation."
			for _, dir := range status.Options {
				if dir.Key.GetCliDirectory() == pb.SetupDirectory_SETUP_DIRECTORY_USER && dir.Reason != "" {
					reason = dir.Reason
					break
				}
			}
			blocked = append(blocked, reason)
		}
	}
	for _, target := range s.targets {
		i := slices.IndexFunc(status.Options, func(o *pb.SetupOption) bool { return o.Key.GetSkillTarget() == target })
		if i < 0 {
			blocked = append(blocked, "Skill root "+target+" is unavailable on this destination.")
		} else if option := status.Options[i]; !option.Applicable {
			blocked = append(blocked, strings.TrimSpace("Skill root "+target+" is unavailable. "+option.Reason))
		}
	}
	if s.mode == pb.SetupMode_SETUP_MODE_CONFIGURE {
		for _, family := range s.shells {
			if !slices.ContainsFunc(status.Options, func(o *pb.SetupOption) bool {
				return o.Key.GetCompletion() != 0 && shellName(o.Key.GetCompletion()) == family && o.Applicable
			}) {
				blocked = append(blocked, "Shell completion for "+family+" is unavailable on this destination.")
			}
		}
	}
	return blocked
}

func (s setupSelection) validateOptions(rows []*setupDestinationResult) error {
	var keys []string
	inspected := false
	for _, r := range rows {
		if r.Status != nil {
			inspected = true
			for _, o := range r.Status.Options {
				keys = append(keys, setupKeyName(o.Key))
			}
		}
	}
	if !inspected {
		return nil
	}
	if _, explicit := s.choices["auto-sync"]; explicit && !slices.Contains(keys, "auto-sync") {
		return cli.Usagef("startup updates require a destination with a Worker startup policy")
	}
	for _, target := range s.targets {
		if !slices.Contains(keys, "target "+target) {
			return cli.Usagef("unknown skill target %q on the selected destinations", target)
		}
	}
	return nil
}
func toolLabel(tool pb.SetupTool) string {
	switch tool {
	case commandsTool:
		return "Command-line tools"
	case completionTool:
		return "Shell completion"
	case skillsTool:
		return "Agent Skills"
	default:
		return fmt.Sprint(tool)
	}
}
