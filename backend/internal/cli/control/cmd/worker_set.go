package cmd

import (
	"io"
	"strconv"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/cli"
)

// keepEveryRun is what a person writes for a Worker that deletes no old run.
const keepEveryRun = "all"

func newWorkerSetLeaf() *cobra.Command {
	cmd := cli.NewLeaf(cli.Leaf{
		Use:     "set <worker>",
		Short:   "Change the settings of a Worker",
		Mutates: true,
		Long: `Change how many finished runs of each Automation stay on a Worker. LeapMux deletes an older
run with its folder, and files that Git ignores go with their worktree. The line of the run
stays in the list.

A failed and a stopped run stay in any case. A run with a pinned tab, and one to whose agent
you wrote, stay also, and they do not count.

When the new number deletes runs now, the command says how many, and it needs --force. An
agent cannot use this command.`,
		Examples: []cli.Example{
			{Command: "leapmux worker set self --keep-runs 20"},
			{Command: "leapmux worker set name:mac-mini --keep-runs all"},
			{Comment: "Only count the runs that the number deletes.", Command: "leapmux worker set self --keep-runs 5 --dry-run"},
		},
		Flags: func(fs *pflag.FlagSet) {
			fs.String("keep-runs", "", "how many finished runs of each Automation stay: 1 to 1000, or all")
			cli.MarkRequired(fs, "keep-runs")
			fs.Bool("force", false, "change the setting also when it deletes runs now")
			fs.Bool("dry-run", false, "only count the runs that the new number deletes")
		},
		Complete: completeTargets,
		Run:      runWorkerSet,
	})
	// See newMemoryCommand.
	cli.DisallowInheritedFlagsHere(cmd, "hub", "ssh", viaWorkerFlag)
	return cmd
}

// workerSettings is the result of `worker set`.
type workerSettings struct {
	ID string `json:"id"`
	// KeepRuns is 0 for every run.
	KeepRuns uint32 `json:"keep_runs"`
	// DeletedRuns counts the runs that the number deletes now.
	DeletedRuns uint32 `json:"deleted_runs"`
	DryRun      bool   `json:"dry_run,omitempty"`
}

func (s workerSettings) RenderText(w io.Writer) error {
	p := &textPage{}
	keeps := "keeps the last " + pluralize(int(s.KeepRuns), "finished run") + " of each Automation"
	if s.KeepRuns == 0 {
		keeps = "keeps every run of each Automation"
	}
	deleted := pluralize(int(s.DeletedRuns), "old run")
	switch {
	case s.DryRun:
		p.line(0, "This would delete %s. Nothing is changed.", deleted)
	case s.DeletedRuns > 0:
		p.line(0, "The Worker %s, and it deletes %s now.", keeps, deleted)
	default:
		p.line(0, "The Worker %s.", keeps)
	}
	return p.writeTo(w)
}

// readKeepRuns returns the number of --keep-runs, or 0 for "all".
func readKeepRuns(raw string) (uint32, error) {
	raw = strings.TrimSpace(raw)
	if raw == keepEveryRun {
		return 0, nil
	}
	n, err := strconv.ParseUint(raw, 10, 32)
	if err != nil || n < contracts.AutomationKeepRunsMin || n > contracts.AutomationKeepRunsMax {
		return 0, cli.Usagef("--keep-runs must be %d to %d, or %s; got %q", contracts.AutomationKeepRunsMin, contracts.AutomationKeepRunsMax, keepEveryRun, raw)
	}
	return uint32(n), nil
}

func runWorkerSet(inv *cli.Invocation) (any, error) {
	keep, err := readKeepRuns(stringFlag(inv, "keep-runs"))
	if err != nil {
		return nil, err
	}
	dryRun, force := boolFlag(inv, "dry-run"), boolFlag(inv, "force")
	if dryRun && force {
		return nil, cli.Usagef("give --dry-run or --force, not both")
	}
	s, err := openSession(inv)
	if err != nil {
		return nil, err
	}
	defer s.Close()
	workerID, err := s.resolveOptionalWorker(inv.Arg("worker"))
	if err != nil {
		return nil, err
	}
	if err := maybePreflightWorker(s.ctx, s.c, workerID); err != nil {
		return nil, err
	}
	result := workerSettings{ID: workerID, KeepRuns: keep, DryRun: dryRun}
	err = withWorkerChannel(s.ctx, s.c, workerID, func(w workerCall) error {
		set := func(onlyCount bool) (uint32, error) {
			resp := &leapmuxv1.SetAutomationSettingsResponse{}
			err := w.Call(s.ctx, leapmuxv1connect.WorkerAutomationServiceSetAutomationSettingsProcedure,
				&leapmuxv1.SetAutomationSettingsRequest{Settings: &leapmuxv1.AutomationSettings{KeepRuns: keep}, DryRun: onlyCount}, resp)
			return resp.GetDeletedRuns(), err
		}
		if !force {
			count, err := set(true)
			if err != nil || dryRun {
				result.DeletedRuns = count
				return err
			}
			if count > 0 {
				return cli.Newf(cli.CodeConflict, "This would delete %s with their folders, so nothing is changed.", pluralize(int(count), "old run")).
					WithHint("To keep a run, pin its tab with: leapmux tab pin <tab>").
					WithHint("To delete the runs, give the same command with --force")
			}
		}
		result.DeletedRuns, err = set(false)
		return err
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}
