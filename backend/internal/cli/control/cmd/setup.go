package cmd

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"

	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/util/termsanitize"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

const maxSetupFanOut = 8

func newSetupCommand() *cobra.Command {
	root := cli.NewLeaf(cli.Leaf{
		Use:              "setup [capability]",
		Short:            "Set up CLI commands, shell completion, and Agent Skills",
		Long:             "Set up LeapMux developer tools (CLI commands, shell completion, and Agent Skills) on this computer or on Workers you own.\n\nOmit the capability argument to configure both Terminal (CLI + shell completion) and Coding agents (Agent Skills), or pass \"terminal\" or \"agents\" to configure one capability.",
		Mutates:          true,
		QuietUnsupported: true,
		Args: map[string]string{
			"capability": `optional capability to configure: "terminal" or "agents" (omit for both)`,
		},
		Examples: []cli.Example{
			{Comment: "Interactively set up CLI commands, shell completion, and Agent Skills on this computer.", Command: "leapmux setup"},
			{Comment: "Install the CLI and shell completion without prompting.", Command: "leapmux setup terminal --yes"},
			{Comment: "Turn off Agent Skills on this computer.", Command: "leapmux setup agents --off --yes"},
			{Comment: "Preview developer tools setup on a remote Worker.", Command: "leapmux setup --worker name:build-box --dry-run"},
		},
		Flags: func(fs *pflag.FlagSet) {
			addSetupDestinationFlags(fs, "target all online Workers owned by this account")
			fs.Bool("off", false, "turn off the selected developer tools and remove LeapMux-managed files")
			fs.Bool("yes", false, "apply changes without prompting")
			fs.Bool("dry-run", false, "preview changes without writing any files or settings")
			fs.Bool("force", false, "back up and replace conflicting CLI links or edited skills, re-add removed shell lines, or force-remove edited skills with --off")
			for _, name := range []string{"off", "yes", "dry-run", "force"} {
				cli.SetFlagGroup(fs, name, "Action")
			}
		},
		Complete: func(_ *cobra.Command, _ cli.ArgSpec, prefix string) ([]string, cobra.ShellCompDirective) {
			var out []string
			for _, capName := range []string{"terminal", "agents"} {
				if strings.HasPrefix(capName, prefix) {
					out = append(out, capName)
				}
			}
			return out, cobra.ShellCompDirectiveNoFileComp
		},
		Run: runSetup,
	})

	status := cli.NewLeaf(cli.Leaf{
		Use:              "status",
		Short:            "Show developer tools status on this computer or Workers",
		QuietUnsupported: true,
		Examples: []cli.Example{
			{Command: "leapmux setup status"},
			{Comment: "Inspect developer tools across all Workers owned by this account.", Command: "leapmux setup status --all-workers"},
		},
		Flags: func(fs *pflag.FlagSet) {
			addSetupDestinationFlags(fs, "inspect all Workers owned by this account")
		},
		Run: runSetupStatus,
	})

	root.AddCommand(status)
	cli.DisallowInheritedFlags(root, "ssh", "via-worker")
	cli.MarkLocalUnlessFlags(root, "worker", "all-workers")
	return root
}

func parseSetupCapability(raw string) (wantTerminal, wantAgents bool, err error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "":
		return true, true, nil
	case "terminal":
		return true, false, nil
	case "agents":
		return false, true, nil
	default:
		return false, false, cli.Usagef("unknown capability %q (use terminal or agents)", raw)
	}
}

func runSetupPass(
	destinations []setupDestination,
	run func(setupDestination) *setupDestinationResult,
) []*setupDestinationResult {
	results := make([]*setupDestinationResult, len(destinations))
	if len(destinations) <= 1 {
		for i, d := range destinations {
			results[i] = run(d)
		}
		return results
	}
	sem := make(chan struct{}, min(maxSetupFanOut, len(destinations)))
	var wg sync.WaitGroup
	for i, d := range destinations {
		wg.Add(1)
		sem <- struct{}{}
		go func(idx int, dest setupDestination) {
			defer wg.Done()
			defer func() { <-sem }()
			results[idx] = run(dest)
		}(i, d)
	}
	wg.Wait()
	return results
}

func runSetupStatus(inv *cli.Invocation) (any, error) {
	routes, err := openSetupRoutes(inv)
	if err != nil {
		return nil, err
	}
	defer routes.close()

	report := setupReport{
		Destinations: runSetupPass(routes.destinations, func(d setupDestination) *setupDestinationResult {
			row := &setupDestinationResult{
				WorkerID: d.workerID,
				Offline:  d.offline,
			}
			if !d.offline {
				status, getErr := setupGet(inv.Context, d)
				if getErr != nil {
					row.Error = getErr.Error()
				} else {
					row.Status = status
				}
			}
			return row
		}),
		showStatus: true,
	}
	return finishSetup(inv, report)
}

func runSetup(inv *cli.Invocation) (any, error) {
	wantTerminal, wantAgents, err := parseSetupCapability(inv.Arg("capability"))
	if err != nil {
		return nil, err
	}
	off := boolFlag(inv, "off")
	yes := boolFlag(inv, "yes")
	dryRun := boolFlag(inv, "dry-run")
	force := boolFlag(inv, "force")
	desired := !off

	routes, err := openSetupRoutes(inv)
	if err != nil {
		return nil, err
	}
	defer routes.close()

	interactive := !yes && !dryRun && cli.SetupInteractive(inv)
	if !yes && !dryRun && !interactive {
		return nil, cli.Usagef("non-interactive terminal requires --yes to apply changes (or pass --dry-run to preview)")
	}

	executeDestination := func(d setupDestination, preview bool, expected string) *setupDestinationResult {
		row := &setupDestinationResult{
			WorkerID: d.workerID,
			Offline:  d.offline,
		}
		if d.offline {
			return row
		}
		req := &pb.SetDevtoolsRequest{DryRun: preview, Force: force, ExpectedDestinationId: expected}
		if wantTerminal {
			v := desired
			req.Terminal = &v
		}
		if wantAgents {
			v := desired
			req.Agents = &v
		}
		res, setErr := setupSet(inv.Context, d, req)
		if setErr != nil {
			row.Error = setErr.Error()
		} else {
			row.Result = res
		}
		return row
	}

	var confirmedRows map[string]*setupDestinationResult
	if interactive {
		previews := runSetupPass(routes.destinations, func(d setupDestination) *setupDestinationResult {
			return executeDestination(d, true, "")
		})
		confirmedRows = make(map[string]*setupDestinationResult)
		hasApplicable := false
		for _, p := range previews {
			confirmedRows[p.WorkerID] = p
			if p.Offline || p.Error != "" || p.Result.GetApplyError() != "" {
				continue
			}
			if p.effectiveStatus().GetDestinationId() == "" {
				p.Error = "Couldn’t verify this machine."
				continue
			}
			hasApplicable = true
		}
		if err := printInteractiveSetupSummary(inv.Printer.Out, previews, wantTerminal, wantAgents, off); err != nil {
			return nil, err
		}
		if !hasApplicable {
			return finishSetup(inv, setupReport{Destinations: previews, DryRun: true})
		}
		confirmed, err := confirmSetupPrompt(inv.Stdin, inv.Printer.Out, wantTerminal, wantAgents, off)
		if err != nil {
			return nil, err
		}
		if !confirmed {
			_, _ = fmt.Fprintln(inv.Printer.Out, "Cancelled.")
			return nil, nil
		}
	}

	report := setupReport{
		Destinations: runSetupPass(routes.destinations, func(d setupDestination) *setupDestinationResult {
			if confirmedRows == nil {
				return executeDestination(d, dryRun, "")
			}
			return applySetupPreview(d, confirmedRows[d.workerID], executeDestination)
		}),
		DryRun: dryRun,
	}
	return finishSetup(inv, report)
}

func applySetupPreview(d setupDestination, row *setupDestinationResult, execute func(setupDestination, bool, string) *setupDestinationResult) *setupDestinationResult {
	if row == nil {
		return &setupDestinationResult{WorkerID: d.workerID, Error: "No preview for this machine."}
	}
	id := row.effectiveStatus().GetDestinationId()
	if !row.Offline && row.Error == "" && row.Result.GetApplyError() == "" && id != "" {
		return execute(d, false, id)
	}
	if row.Result == nil {
		return row
	}

	// A skipped preview has no completed changes.
	reportRow := *row
	reportRow.Result = &pb.SetDevtoolsResponse{
		Status:     row.Result.GetStatus(),
		Warnings:   row.Result.GetWarnings(),
		ApplyError: row.Result.GetApplyError(),
	}
	return &reportRow
}

func printInteractiveSetupSummary(w io.Writer, previews []*setupDestinationResult, wantTerminal, wantAgents, off bool) error {
	for i, d := range previews {
		if i > 0 {
			if _, err := fmt.Fprintln(w); err != nil {
				return err
			}
		}
		if _, err := fmt.Fprintf(w, "LeapMux developer tools for %s\n", termsanitize.SingleLine(d.label())); err != nil {
			return err
		}
		if d.Offline {
			if _, err := fmt.Fprintln(w, "  offline (will be skipped)"); err != nil {
				return err
			}
			continue
		}
		if d.Error != "" {
			if _, err := fmt.Fprintf(w, "  error: %s\n", termsanitize.SingleLine(d.Error)); err != nil {
				return err
			}
			continue
		}
		if message := d.Result.GetApplyError(); message != "" {
			if _, err := fmt.Fprintln(w, "  Error:", termsanitize.SingleLine(message)); err != nil {
				return err
			}
			continue
		}
		st := d.effectiveStatus()
		if wantTerminal && st != nil {
			term := st.GetTerminal()
			var shells, profiles []string
			fish := false
			for _, s := range term.GetShells() {
				shells = append(shells, setupShellName(s))
				if s.Shell == pb.SetupShell_SETUP_SHELL_FISH {
					fish = true
				} else if s.GetProfilePath() != "" {
					profiles = append(profiles, s.GetProfilePath())
				}
			}
			if off {
				offSummary := "remove LeapMux CLI links and shell integration"
				if len(shells) > 0 {
					offSummary = fmt.Sprintf("%s (%s)", offSummary, strings.Join(shells, ", "))
				}
				if _, err := fmt.Fprintf(w, "  Terminal       %s\n", termsanitize.SingleLine(offSummary)); err != nil {
					return err
				}
			} else {
				shellSummary := "CLI commands"
				if len(shells) > 0 {
					shellSummary = fmt.Sprintf("leapmux, lmx, and tab completion (%s)", strings.Join(shells, ", "))
				}
				if _, err := fmt.Fprintf(w, "  Terminal       %s\n", termsanitize.SingleLine(shellSummary)); err != nil {
					return err
				}
				if term.GetCliBinDir() != "" {
					detail := fmt.Sprintf("%s/{leapmux,lmx}", term.GetCliBinDir())
					if fish {
						detail += ", Fish drop-in files"
					}
					if len(profiles) > 0 {
						detail += fmt.Sprintf(", 1 line in %s", strings.Join(profiles, ", "))
					}
					if _, err := fmt.Fprintf(w, "                 %s\n", termsanitize.SingleLine(detail)); err != nil {
						return err
					}
				}
			}
		}
		if wantAgents && st != nil {
			ag := st.GetAgents()
			if off {
				if _, err := fmt.Fprintf(w, "  Coding agents  remove unmodified LeapMux skills from %s\n", termsanitize.SingleLine(strings.Join(ag.GetSkillTargets(), ", "))); err != nil {
					return err
				}
			} else {
				targets := ag.GetSkillTargets()
				targetDesc := strings.Join(targets, ", ")
				if targetDesc == "" {
					targetDesc = "agents"
				}
				if _, err := fmt.Fprintf(w, "  Coding agents  %d skills -> %s\n", ag.GetTotalSkills(), termsanitize.SingleLine(targetDesc)); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

func confirmSetupPrompt(r io.Reader, w io.Writer, wantTerminal, wantAgents, off bool) (bool, error) {
	subject := "both"
	if wantTerminal && !wantAgents {
		subject = "Terminal"
	} else if !wantTerminal && wantAgents {
		subject = "Coding agents"
	}
	var prompt string
	if off {
		prompt = fmt.Sprintf("Turn %s off? [y/N] ", subject)
	} else {
		prompt = fmt.Sprintf("Turn %s on? [Y/n] ", subject)
	}
	if _, err := io.WriteString(w, prompt); err != nil {
		return false, err
	}
	line, err := bufio.NewReader(r).ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return false, err
	}
	if errors.Is(err, io.EOF) && line == "" {
		return false, nil
	}
	ans := strings.ToLower(strings.TrimSpace(line))
	if ans == "" {
		return !off, nil
	}
	return ans == "y" || ans == "yes", nil
}
