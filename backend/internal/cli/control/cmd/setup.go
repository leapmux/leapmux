package cmd

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/leapmux/leapmux/developertools"
	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/util/termsanitize"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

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
			fs.Bool("force", false, "back up and overwrite locally edited skills or re-add removed shell lines")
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

func runSetupStatus(inv *cli.Invocation) (any, error) {
	routes, err := openSetupRoutes(inv)
	if err != nil {
		return nil, err
	}
	defer routes.close()

	report := setupReport{
		Destinations: make([]*setupDestinationResult, 0, len(routes.destinations)),
		showStatus:   true,
	}
	for _, d := range routes.destinations {
		row := &setupDestinationResult{
			WorkerID:   d.workerID,
			WorkerName: d.workerName,
			Offline:    d.offline,
		}
		if !d.offline {
			status, err := setupGet(inv.Context, d)
			if err != nil {
				row.Error = err.Error()
			} else {
				row.Status = status
			}
		}
		report.Destinations = append(report.Destinations, row)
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

	buildReq := func(ctx context.Context, d setupDestination, preview bool) (*pb.SetDeveloperToolsRequest, *pb.GetDeveloperToolsResponse, error) {
		req := &pb.SetDeveloperToolsRequest{DryRun: preview, Force: force}
		if wantTerminal {
			v := desired
			req.Terminal = &v
		}
		if wantAgents {
			v := desired
			req.Agents = &v
		}
		var current *pb.GetDeveloperToolsResponse
		if (force && desired) || interactive {
			st, getErr := setupGet(ctx, d)
			if getErr != nil {
				return nil, nil, getErr
			}
			current = st
			if force && desired {
				status := st.GetStatus()
				if wantTerminal {
					for _, n := range status.GetTerminal().GetNotes() {
						if n.GetCanResolve() && n.GetId() != "" {
							req.ResolveNoteIds = append(req.ResolveNoteIds, n.GetId())
						}
					}
				}
				if wantAgents {
					for _, n := range status.GetAgents().GetNotes() {
						if n.GetCanResolve() && n.GetId() != "" {
							req.ResolveNoteIds = append(req.ResolveNoteIds, n.GetId())
						}
					}
				}
			}
		}
		return req, current, nil
	}

	if interactive {
		previews := make([]*setupDestinationResult, 0, len(routes.destinations))
		for _, d := range routes.destinations {
			row := &setupDestinationResult{
				WorkerID:   d.workerID,
				WorkerName: d.workerName,
				Offline:    d.offline,
			}
			if !d.offline {
				req, current, reqErr := buildReq(inv.Context, d, true)
				if reqErr != nil {
					row.Error = reqErr.Error()
				} else {
					row.Status = current
					res, setErr := setupSet(inv.Context, d, req)
					if setErr != nil {
						if errors.Is(setErr, developertools.ErrEphemeral) {
							row.Error = setErr.Error()
						} else {
							row.Error = setErr.Error()
						}
					} else {
						row.Result = res
					}
				}
			}
			previews = append(previews, row)
		}
		if err := printInteractiveSetupSummary(inv.Printer.Out, previews, wantTerminal, wantAgents, off); err != nil {
			return nil, err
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
		Destinations: make([]*setupDestinationResult, 0, len(routes.destinations)),
		DryRun:       dryRun,
		turningOff:   off,
	}
	for _, d := range routes.destinations {
		row := &setupDestinationResult{
			WorkerID:   d.workerID,
			WorkerName: d.workerName,
			Offline:    d.offline,
		}
		if !d.offline {
			req, current, reqErr := buildReq(inv.Context, d, dryRun)
			if reqErr != nil {
				row.Error = reqErr.Error()
			} else {
				row.Status = current
				res, setErr := setupSet(inv.Context, d, req)
				if setErr != nil {
					row.Error = setErr.Error()
				} else {
					row.Result = res
				}
			}
		}
		report.Destinations = append(report.Destinations, row)
	}
	return finishSetup(inv, report)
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
		st := d.effectiveStatus()
		if wantTerminal && st != nil {
			term := st.GetTerminal()
			var shells, profiles []string
			for _, s := range term.GetShells() {
				shells = append(shells, setupShellName(s))
				if s.GetProfilePath() != "" {
					profiles = append(profiles, s.GetProfilePath())
				}
			}
			if off {
				if _, err := fmt.Fprintf(w, "  Terminal       remove LeapMux CLI links and shell integration (%s)\n", strings.Join(shells, ", ")); err != nil {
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
	ans := strings.ToLower(strings.TrimSpace(line))
	if ans == "" {
		return !off, nil
	}
	return ans == "y" || ans == "yes", nil
}
