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
	tool         pb.SetupTool
	on, eligible int
}

func chooseSetupOptions(inv *cli.Invocation, rows []*setupDestinationResult, s *setupSelection) error {
	s.keepDefaultTools = true
	var options []*promptOption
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
				entry = &promptOption{key: key, label: label, tool: o.Key.GetTool()}
				byKey[key] = entry
				options = append(options, entry)
			}
			entry.eligible++
			if optionValue(o) {
				entry.on++
			}
		}
	}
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
		if _, err := fmt.Fprintf(inv.Printer.Err, "%2d. [%s] %s\n", i+1, mark, termsanitize.SingleLine(o.label)); err != nil {
			return err
		}
	}
	a, err := setupAnswer(inv, "Enter +number to enable or -number to disable, separated by spaces. Press Enter to keep these settings: ")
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
	for i, o := range options {
		v, changed := choices[i]
		if o.tool != 0 {
			if changed {
				s.tools[o.tool] = v
			}
		} else if changed {
			s.choices[o.key] = v
		}
	}
	for _, row := range rows {
		var skillsSelected bool
		for _, option := range row.Status.GetOptions() {
			if option.Key.GetTool() == skillsTool {
				skillsSelected = s.toolSelected(option)
				break
			}
		}
		if skillsSelected {
			continue
		}
		for _, option := range row.Status.GetOptions() {
			if option.Key.GetSkillTarget() != "" && option.Applicable {
				if _, changed := s.choices[setupKeyName(option.Key)]; changed {
					return cli.Usagef("enable Agent Skills in the same answer to change a skill root")
				}
			}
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
