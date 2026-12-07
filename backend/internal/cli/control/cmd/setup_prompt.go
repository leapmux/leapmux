package cmd

import (
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"

	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/util/termsanitize"
)

func setupAnswer(inv *cli.Invocation, question string) (string, error) {
	if _, err := fmt.Fprint(inv.Printer.Err, question); err != nil {
		return "", err
	}
	a, err := cli.ReadLine(inv.Context, inv.Stdin)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(a), nil
}
func confirmSetup(inv *cli.Invocation, question string) (bool, error) {
	if inv.Changed("yes") && boolFlag(inv, "yes") {
		return true, nil
	}
	if !cli.SetupInteractive(inv) {
		return false, cli.Usagef("pass --yes to confirm this change outside an interactive terminal")
	}
	a, err := setupAnswer(inv, question+" [y/N] ")
	if err != nil {
		return false, err
	}
	switch strings.ToLower(a) {
	case "yes", "y":
		return true, nil
	case "", "no", "n":
		return false, nil
	default:
		return false, cli.Usagef("enter yes or no")
	}
}
func chooseDestinations(inv *cli.Invocation, r *setupRoutes) error {
	if len(r.destinations) < 2 {
		return nil
	}
	for i, d := range r.destinations {
		label := d.worker
		if label == "" {
			label = "This computer"
		}
		if d.offline {
			label += " (offline)"
		}
		if _, err := fmt.Fprintf(inv.Printer.Err, "  %d. %s\n", i+1, termsanitize.SingleLine(label)); err != nil {
			return err
		}
	}
	raw, err := setupAnswer(inv, "Destination numbers separated by commas, or all [all]: ")
	if err != nil {
		return err
	}
	if raw == "" || raw == "all" {
		return nil
	}
	var selected []setupDestination
	for _, word := range strings.Split(raw, ",") {
		i, e := strconv.Atoi(strings.TrimSpace(word))
		if e != nil || i < 1 || i > len(r.destinations) {
			return cli.Usagef("invalid destination number %q", word)
		}
		d := r.destinations[i-1]
		if !slices.Contains(selected, d) {
			selected = append(selected, d)
		}
	}
	r.destinations = selected
	return nil
}

type promptOption struct {
	key, label   string
	tool, parent pb.SetupTool
	on, eligible int
}

func parentToolOf(k *pb.SetupKey) pb.SetupTool {
	switch k.GetOption().(type) {
	case *pb.SetupKey_CliDirectory:
		return commandsTool
	case *pb.SetupKey_Completion, *pb.SetupKey_StartupProfileId:
		return completionTool
	case *pb.SetupKey_SkillTarget, *pb.SetupKey_SkillName, *pb.SetupKey_StartupUpdates:
		return skillsTool
	default:
		return 0
	}
}

func collectSetupPromptOptions(rows []*setupDestinationResult) []*promptOption {
	var raw []*promptOption
	byKey := map[string]*promptOption{}
	for _, r := range rows {
		if r.Status == nil {
			continue
		}
		for _, o := range r.Status.Options {
			if !o.Applicable {
				continue
			}
			key := setupKeyName(o.Key)
			label := key
			if group := o.Key.GetTool(); group != 0 {
				label = toolLabel(group)
			}
			if id := o.Key.GetStartupProfileId(); id != "" {
				for _, p := range r.Status.InstalledShells {
					if p.ProfileId == id {
						key = "startup-file " + shellName(p.Shell)
						label = key
						break
					}
				}
			}
			entry := byKey[key]
			if entry == nil {
				entry = &promptOption{key: key, label: label, tool: o.Key.GetTool(), parent: parentToolOf(o.Key)}
				byKey[key] = entry
				raw = append(raw, entry)
			}
			entry.eligible++
			if optionValue(o) {
				entry.on++
			}
		}
	}
	ordered := make([]*promptOption, 0, len(raw))
	placed := make(map[*promptOption]bool, len(raw))
	for _, group := range []pb.SetupTool{commandsTool, completionTool, skillsTool} {
		for _, o := range raw {
			if o.tool == group {
				ordered = append(ordered, o)
				placed[o] = true
			}
		}
		for _, o := range raw {
			if o.parent == group {
				ordered = append(ordered, o)
				placed[o] = true
			}
		}
	}
	for _, o := range raw {
		if !placed[o] {
			ordered = append(ordered, o)
		}
	}
	return ordered
}

func setupOptionsPromptText(options []*promptOption) string {
	hintIdx := -1
	for i, o := range options {
		if o.tool == skillsTool && o.on == 0 {
			hintIdx = i
			break
		}
		if o.tool != 0 && o.on == 0 && hintIdx < 0 {
			hintIdx = i
		}
	}
	if hintIdx >= 0 {
		return fmt.Sprintf("Enter +number to enable or -number to disable (e.g. +%d to enable %s), or press Enter to keep these settings: ",
			hintIdx+1, termsanitize.SingleLine(options[hintIdx].label))
	}
	return "Enter +number to enable or -number to disable (e.g. +1 or -1), or press Enter to keep these settings: "
}

func chooseSetupOptions(inv *cli.Invocation, rows []*setupDestinationResult, s *setupSelection) error {
	s.keepDefaultTools = true
	options := collectSetupPromptOptions(rows)
	if len(options) == 0 {
		return nil
	}
	for i, o := range options {
		mark := " "
		if o.on == o.eligible {
			mark = "x"
		} else if o.on > 0 {
			mark = "mixed"
		}
		indent := ""
		if o.parent != 0 {
			indent = "  "
		}
		suffix := ""
		if o.tool != 0 && o.on == 0 {
			suffix = " (off)"
		}
		if _, err := fmt.Fprintf(inv.Printer.Err, "%s%2d. [%s] %s%s\n", indent, i+1, mark, termsanitize.SingleLine(o.label), suffix); err != nil {
			return err
		}
	}
	a, err := setupAnswer(inv, setupOptionsPromptText(options))
	if err != nil {
		return err
	}
	choices := map[int]bool{}
	for _, word := range strings.Fields(strings.ReplaceAll(a, ",", " ")) {
		if len(word) < 2 || word[0] != '+' && word[0] != '-' {
			return cli.Usagef("expected +number or -number, got %q", word)
		}
		i, e := strconv.Atoi(word[1:])
		if e != nil || i < 1 || i > len(options) {
			return cli.Usagef("invalid choice %q", word)
		}
		choices[i-1] = word[0] == '+'
	}
	explicitTools := map[pb.SetupTool]bool{}
	enabledChild := map[pb.SetupTool]bool{}
	disabledChild := map[pb.SetupTool]bool{}
	for i, o := range options {
		v, changed := choices[i]
		if !changed {
			continue
		}
		if o.tool != 0 {
			s.tools[o.tool] = v
			explicitTools[o.tool] = v
		} else {
			s.choices[o.key] = v
			if o.parent != 0 {
				if v {
					enabledChild[o.parent] = true
				} else {
					disabledChild[o.parent] = true
				}
			}
		}
	}
	for _, pt := range []pb.SetupTool{commandsTool, completionTool, skillsTool} {
		if !enabledChild[pt] && !disabledChild[pt] {
			continue
		}
		if v, explicit := explicitTools[pt]; explicit && !v {
			return cli.Usagef("cannot disable %s while changing its options", toolLabel(pt))
		}
		if enabledChild[pt] {
			s.tools[pt] = true
			continue
		}
		// Only disabling a sub-option while the parent tool is off would do
		// nothing; ask the user to enable the parent tool explicitly instead of
		// silently turning it on.
		selectedAnywhere := false
		for _, row := range rows {
			for _, option := range row.Status.GetOptions() {
				if option.Key.GetTool() == pt && s.toolSelected(option) {
					selectedAnywhere = true
					break
				}
			}
		}
		if !selectedAnywhere {
			return cli.Usagef("enable %s in the same answer to change its options", toolLabel(pt))
		}
	}
	return nil
}

func printReview(w io.Writer, p *pb.PreviewSetupResponse) error {
	for _, c := range p.Changes {
		if _, err := fmt.Fprintln(w, "  "+termsanitize.SingleLine(c.Summary)); err != nil {
			return err
		}
		if c.Before != "" || c.After != "" {
			if _, err := fmt.Fprintf(w, "    Before: %s\n    After: %s\n", termsanitize.SingleLine(c.Before), termsanitize.SingleLine(c.After)); err != nil {
				return err
			}
		}
		for _, line := range c.Paths {
			if _, err := fmt.Fprintln(w, "    "+termsanitize.SingleLine(line)); err != nil {
				return err
			}
		}
		if c.BacksUpOriginal {
			if _, err := fmt.Fprintln(w, "    Setup will back up the original file."); err != nil {
				return err
			}
		}
		for _, group := range []struct {
			label  string
			values []string
		}{{"Join startup refresh", c.FilesJoiningUpdates}, {"Leave startup refresh", c.FilesLeavingUpdates}, {"Keep installed", c.RetainedFiles}} {
			for _, v := range group.values {
				if _, err := fmt.Fprintf(w, "    %s: %s\n", group.label, termsanitize.SingleLine(v)); err != nil {
					return err
				}
			}
		}
		if c.Diff != "" {
			if _, err := fmt.Fprintln(w, termsanitize.Text(c.Diff)); err != nil {
				return err
			}
			if c.DiffTruncated {
				if _, err := fmt.Fprintln(w, "    Diff truncated."); err != nil {
					return err
				}
			}
		}
		if c.ManualCommand != "" {
			if _, err := fmt.Fprintln(w, "    Manual command: "+termsanitize.SingleLine(c.ManualCommand)); err != nil {
				return err
			}
		}
	}
	for _, note := range p.Notes {
		if _, err := fmt.Fprintln(w, "  "+termsanitize.SingleLine(note)); err != nil {
			return err
		}
	}
	return nil
}
