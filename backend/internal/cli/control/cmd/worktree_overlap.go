package cmd

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/leapmux/leapmux/channelwire"
	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	rpc "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/util/shellquote"
	"github.com/leapmux/leapmux/util/termsanitize"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	"google.golang.org/protobuf/proto"
)

func newWorktreeCommands() []*cobra.Command {
	base := func(f *pflag.FlagSet) {
		addAbsoluteDirFlag(f, "absolute path of the repository on the source Worker")
		addWorkerFlag(f)
		f.String("base", "", "base commit or ref for the comparison")
	}
	capture := func(f *pflag.FlagSet) {
		base(f)
		f.Bool("working", false, "include the uncommitted changes of tracked files, and the new files that are staged")
		f.Bool("committed", false, "use the last commit of each checkout, and leave uncommitted changes out")
		f.StringArray("include-untracked", nil, "with --working, also include this new file, which is neither staged nor committed; give its path from the top of the repository")
	}
	complete := func(cmd *cobra.Command, _ cli.ArgSpec, word string) ([]string, cobra.ShellCompDirective) {
		return completeWorktrees(cmd, word, true)
	}
	refs := map[string]cobra.CompletionFunc{"base": completeGitBranchFlag}
	verifyRefs := maps.Clone(refs)
	verifyRefs["on"] = completeViaWorkerFlag
	verifyRefs["snapshot"] = func(cmd *cobra.Command, _ []string, word string) ([]string, cobra.ShellCompDirective) {
		return completeIntegrationIDs(cmd, word, "s_")
	}
	records := func(cmd *cobra.Command, _ cli.ArgSpec, word string) ([]string, cobra.ShellCompDirective) {
		if cmd.Name() == "cancel" {
			return completeIntegrationIDs(cmd, word, "r_")
		}
		return completeIntegrationIDs(cmd, word, "s_", "r_")
	}
	statusRefs := map[string]cobra.CompletionFunc{"on": completeViaWorkerFlag}
	commands := []*cobra.Command{
		cli.NewLeaf(cli.Leaf{Use: "overlap [selector...]", Short: "Find shared edits or check proposed paths across Git worktrees",
			Long: `Find the files that two or more checkouts of one repository change, or check
which checkouts already change a path that you plan to edit.

Select a checkout with branch:<name>, path:<absolute path>, or self. Without a
selector, the command compares every checkout of the repository. The default
base is origin/HEAD.

--follow reports each later change until Ctrl-C. When the connection breaks,
the Worker keeps no history of the changes in between. The command then prints
the present state, marked as reconciled.`,
			Flags: func(f *pflag.FlagSet) {
				base(f)
				f.StringArray("path", nil, "check a planned path or glob, relative to the top of the repository")
				f.Bool("check-merge", false, "simulate pairwise merges of tracked changes")
				f.BoolP("follow", "f", false, "report meaningful changes until interrupted")
				f.String("fail-on", "", "exit 1 on a finding")
				cli.SetEnum(f, "fail-on", "overlap", "conflict")
			}, Examples: []cli.Example{{Command: "leapmux worktree overlap --base main --path 'src/**'"}, {Command: "leapmux worktree overlap branch:api branch:cli --check-merge --follow"}},
			FlagComplete: refs, Complete: complete, QuietUnsupported: true, Run: runOverlap}),
		cli.NewLeaf(cli.Leaf{Use: "preview <selector>...", Mutates: true, Short: "Save a snapshot of the combined changes of several checkouts, in merge order",
			Long: `Merge the selected checkouts in the order of the arguments, and save the result
as a snapshot on the Worker. The command changes no branch, no index, and no
file of the checkouts. When a merge conflicts, it saves no snapshot and shows
the checkout that conflicts.

A checkout with uncommitted changes needs a decision. --committed leaves the
changes out. --working includes the changes of tracked files, and
--include-untracked adds one new file.

Test a snapshot with "leapmux worktree verify --snapshot <snapshot>". The
Worker keeps a snapshot for 24 hours.`, Flags: capture, FlagComplete: refs, Complete: complete,
			Examples: []cli.Example{{Command: "leapmux worktree preview --base main branch:api branch:cli"}},
			Next:     []string{"leapmux worktree status <snapshot> --files", "leapmux worktree verify --snapshot <snapshot> -- npm test"}, Run: runPreview}),
		cli.NewLeaf(cli.Leaf{Use: "verify [selector...] [flags] -- <program> [arg...]", Mutates: true, Short: "Check a snapshot in a disposable checkout on one or more Workers",
			Long: `Run a command in a temporary checkout of a snapshot, which holds the combined
changes of several checkouts.

Give a saved snapshot with --snapshot. Or give --base and the checkouts in
their merge order, and the command saves a snapshot first.

The command runs on the Worker that holds the snapshot. To run it on another
Worker, pass --on once for each Worker, with --allow-transfer, which sends the
snapshot to them. --dry-run checks the access to each Worker and shows what it
would send.

The temporary checkout is no sandbox: run only programs that you trust.

Ctrl-C ends the output, and the run continues. "leapmux worktree status
<run>" shows it again. A second command with the same request ID and the same
inputs prints the first run and starts nothing.

Every Worker must accept the start within 15 minutes, which includes the
transfer and the checkout. The CLI sends the snapshot in requests of at most
64 KiB, one after the other, so a large snapshot needs a fast connection.`,
			Flags: func(f *pflag.FlagSet) {
				capture(f)
				addRequestIDFlag(f)
				f.String("snapshot", "", "saved snapshot ID")
				f.StringArray("on", nil, "run the command on this Worker, in place of the source Worker")
				f.Bool("allow-transfer", false, "allow the command to send the whole snapshot to the Workers of --on")
				f.Bool("require-current", false, "fail when a source checkout changed after the snapshot, before or after the run")
				f.Bool("detach", false, "return the run ID after submission")
				f.Bool("dry-run", false, "check target access and show what would transfer without running the command")
				f.Duration("timeout", 0, "stop the command on each Worker after this long, at most 24h; 0 uses 24h")
				for _, name := range []string{"dir", workerFlag, "base", "working", "committed", "include-untracked", "snapshot", "require-current"} {
					cli.SetFlagGroup(f, name, "Source")
				}
				for _, name := range []string{"on", "allow-transfer", "detach", "dry-run", "timeout", requestIDFlag} {
					cli.SetFlagGroup(f, name, "Execution")
				}
			}, Next: []string{"leapmux worktree status <run> --worker <source> --follow", "leapmux worktree cancel <run> --worker <source>"}, FlagComplete: verifyRefs, Complete: complete, Examples: []cli.Example{{Command: "leapmux worktree verify --base main branch:api branch:cli -- npm test"}}, Run: runVerify}),
		cli.NewLeaf(cli.Leaf{Use: "status <id>", Short: "Inspect a snapshot or verification run", Long: `Show a snapshot, or a verification run with the result of each Worker.

The result also states whether the source checkouts still match the snapshot,
and whether each Worker cleaned up. On Unix, a cleanup covers the temporary
checkout, the command, and its observed descendants. A child process that
detached itself can continue to run. When a cleanup is unconfirmed, inspect the
Worker before you run the command again. "leapmux worktree forget" refuses such
a run.`, QuietUnsupported: true, Flags: func(f *pflag.FlagSet) {
			addWorkerFlag(f)
			f.Bool("files", false, "show the full snapshot manifest")
			f.Bool("logs", false, "include retained command output")
			f.String("on", "", "show output for this execution Worker")
			f.BoolP("follow", "f", false, "wait for completion and return the run verdict")
			f.Duration("timeout", 0, "limit the wait without cancelling execution")
		}, Examples: []cli.Example{{Command: "leapmux worktree status r_ABCDEFGH --follow --logs"}},
			Next: []string{"leapmux worktree status <run> --worker <source> --logs", "leapmux worktree cancel <run> --worker <source>"}, FlagComplete: statusRefs, Complete: records, Run: runIntegrationStatus}),
	}
	for _, name := range []string{"cancel", "forget"} {
		run := runIntegrationCancel
		short := "Stop a verification run on all its Workers"
		if name == "forget" {
			run = runIntegrationForget
			short = "Remove an inactive snapshot or run and its retained data"
		}
		commands = append(commands, cli.NewLeaf(cli.Leaf{
			Use: name + " <id>", Short: short, Flags: addWorkerFlag,
			Examples:    []cli.Example{{Command: "leapmux worktree " + name + " r_ABCDEFGH"}},
			Destructive: true, Mutates: true, QuietUnsupported: true, Complete: records, Run: run,
		}))
	}
	for _, cmd := range commands {
		if cmd.Name() != "overlap" {
			withSshPolicy(cmd, commandSshPolicy{ambientWorker: true, temporaryCheck: func(*cli.Invocation) (bool, bool) { return false, false }})
		}
	}
	return commands
}

type overlapReport struct {
	Worker        string                `json:"worker"`
	Base          string                `json:"base"`
	BaseRef       string                `json:"base_ref"`
	Observed      string                `json:"observed_base"`
	Coverage      string                `json:"coverage"`
	Inspected     int                   `json:"inspected"`
	Skipped       int                   `json:"skipped"`
	Paths         map[string][]string   `json:"paths"`
	Checkouts     []*pb.CheckoutChanges `json:"checkouts"`
	Merges        []*pb.MergeCheck      `json:"merges,omitempty"`
	Cleared       []string              `json:"cleared,omitempty"`
	Reconciled    bool                  `json:"reconciled,omitempty"`
	wide          bool
	contributions map[string][]pathContribution
	restart       string
}

func (o overlapReport) RenderText(w io.Writer) error {
	var b strings.Builder
	displayID := cli.ShortID
	if o.wide {
		displayID = func(id string) string { return id }
	}
	fmt.Fprintf(&b, "%s · %s@%s · %d inspected · %d skipped · %s coverage\n", displayID(o.Worker), o.BaseRef, displayID(o.Base), o.Inspected, o.Skipped, o.Coverage)
	if o.Base != o.Observed {
		if o.Observed == "" {
			fmt.Fprintf(&b, "Base %q disappeared.\n", o.BaseRef)
		} else {
			fmt.Fprintf(&b, "Base moved to %s.\n", displayID(o.Observed))
		}
		fmt.Fprintf(&b, "Restart with %s\n", o.restart)
	}
	for _, r := range o.Checkouts {
		if r.Error != "" {
			fmt.Fprintf(&b, "Unknown  %s  %s\n", r.Path, r.Error)
		}
		if r.ExcludedUntracked > 0 && len(o.Merges) > 0 {
			fmt.Fprintf(&b, "Excluded from merges  %s  %d untracked\n", r.Path, r.ExcludedUntracked)
		}
	}
	if len(o.Paths) == 0 {
		b.WriteString("No matching changes found.\n")
	}
	paths := o.Paths
	if !o.wide {
		paths = displayPaths(o.contributions, cli.ShortID)
	}
	for _, p := range slices.Sorted(maps.Keys(paths)) {
		fmt.Fprintf(&b, "%s  %s\n", p, strings.Join(paths[p], " · "))
	}
	for _, p := range o.Cleared {
		fmt.Fprintf(&b, "Cleared  %s\n", p)
	}
	for _, r := range o.Merges {
		fmt.Fprintln(&b, strings.Join(slices.DeleteFunc([]string{r.State, strings.Join(r.Sources, " + "), strings.Join(r.Paths, ", ")}, func(s string) bool { return s == "" }), "  "))
		if r.Detail != "" {
			fmt.Fprintln(&b, r.Detail)
		}
	}
	if len(o.Merges) == 0 {
		b.WriteString("Merge not checked.\n")
	}
	_, err := io.WriteString(w, termsanitize.Text(b.String()))
	return err
}

func overlapOf(worker string, res *pb.CompareWorktreesResponse, proposed bool) overlapReport {
	o := overlapReport{
		Worker: worker, Base: res.Base, BaseRef: res.BaseRef, Observed: res.ObservedBase,
		Coverage: "complete", Checkouts: res.Checkouts, Merges: res.Merges,
	}
	for _, row := range res.Checkouts {
		if row.Error == "" {
			o.Inspected++
		} else {
			o.Skipped++
		}
	}
	if o.Skipped > 0 {
		o.Coverage = "partial"
	}
	o.contributions = overlapPaths(o.Checkouts, proposed)
	o.Paths = displayPaths(o.contributions, func(id string) string { return id })
	return o
}

type pathContribution struct {
	checkout        string
	agents, changes []string
}

func displayPaths(entries map[string][]pathContribution, displayID func(string) string) map[string][]string {
	paths := make(map[string][]string, len(entries))
	for path, rows := range entries {
		for _, row := range rows {
			var label strings.Builder
			label.WriteString(row.checkout)
			for _, id := range row.agents {
				label.WriteString(" " + displayID(id))
			}
			paths[path] = append(paths[path], label.String()+" ("+strings.Join(row.changes, ", ")+")")
		}
	}
	return paths
}
func overlapPaths(checkouts []*pb.CheckoutChanges, proposed bool) map[string][]pathContribution {
	paths := map[string][]pathContribution{}
	branchCounts := make(map[string]int, len(checkouts))
	for _, r := range checkouts {
		branchCounts[r.Branch]++
	}
	for _, r := range checkouts {
		if r.Error != "" {
			continue
		}
		states := map[string][]string{}
		for _, part := range []struct {
			label string
			paths []string
		}{{"committed", r.Committed}, {"staged", r.Staged}, {"unstaged", r.Unstaged}, {"untracked", r.Untracked}} {
			for _, p := range part.paths {
				states[p] = append(states[p], part.label)
			}
		}
		name := r.Branch
		if name == "" {
			name = r.Path
		} else if branchCounts[r.Branch] > 1 {
			name += " " + r.Path
		}
		for path, changes := range states {
			paths[path] = append(paths[path], pathContribution{name, r.Agents, changes})
		}
	}
	if !proposed {
		maps.DeleteFunc(paths, func(_ string, v []pathContribution) bool { return len(v) < 2 })
	}
	return paths
}

func (o overlapReport) exit(fail string) int {
	if o.Coverage != "complete" {
		return cli.ExitUnavailable
	}
	if fail == "overlap" && len(o.Paths) > 0 {
		return cli.ExitFailure
	}
	if fail == "conflict" {
		for _, v := range o.Merges {
			if v.State == "conflict" {
				return cli.ExitFailure
			}
		}
		for _, v := range o.Merges {
			if v.State == "pending" {
				return 0
			}
			if v.State == "unknown" {
				return cli.ExitRefused
			}
		}
		for _, r := range o.Checkouts {
			if r.ExcludedUntracked > 0 || len(r.Untracked) > 0 {
				return cli.ExitRefused
			}
		}
	}
	return 0
}

// The Worker must detect content changes to recompute merges. Emit a new
// observation only when the changes affect the operator's view.
func (o overlapReport) sameFindings(prev overlapReport) bool {
	if o.Worker != prev.Worker || o.Base != prev.Base || o.Observed != prev.Observed || o.Coverage != prev.Coverage ||
		!maps.EqualFunc(o.Paths, prev.Paths, slices.Equal[[]string]) || !slices.EqualFunc(o.Merges, prev.Merges, func(a, b *pb.MergeCheck) bool {
		return a.State == b.State && a.Detail == b.Detail && slices.Equal(a.Sources, b.Sources) && slices.Equal(a.Paths, b.Paths)
	}) {
		return false
	}
	return slices.EqualFunc(o.Checkouts, prev.Checkouts, func(a, b *pb.CheckoutChanges) bool {
		left, right := proto.CloneOf(a), proto.CloneOf(b)
		left.Tree = ""
		right.Tree = ""
		return proto.Equal(left, right)
	})
}

func selectionFailure(err error) error {
	var refusal *channelwire.RPCError
	if errors.As(err, &refusal) && refusal.Reason == pb.RpcErrorReason_RPC_ERROR_REASON_AMBIGUOUS_WORKTREE {
		return cli.Newf(cli.CodeAmbiguousTarget, "%s", refusal.Message)
	}
	return err
}

func overlapRestartCommand(inv *cli.Invocation, worker, dir, base string) string {
	if base == "" {
		base = "<ref>"
	}
	args := []string{"worktree", "overlap", "--base", base, "--dir", dir}
	for _, flag := range []string{"hub", viaWorkerFlag, "fail-on"} {
		if value := stringFlag(inv, flag); value != "" {
			args = append(args, "--"+flag, value)
		}
	}
	switch {
	case stringFlag(inv, "ssh") != "":
		args = append(args, "--ssh", stringFlag(inv, "ssh"))
	case strings.HasPrefix(stringFlag(inv, "worker"), "ssh:"):
		args = append(args, "--worker", stringFlag(inv, "worker"))
	default:
		args = append(args, "--worker", "id:"+worker)
	}
	for _, flag := range []string{"check-merge", "follow", "wide"} {
		if boolFlag(inv, flag) {
			args = append(args, "--"+flag)
		}
	}
	for _, path := range inv.StringArray("path") {
		args = append(args, "--path", path)
	}
	if len(inv.Args) != 0 {
		args = append(args, "--")
		args = append(args, inv.Args...)
	}
	return shellquote.ForOS(runtime.GOOS).Command("leapmux", args...)
}

func runOverlap(inv *cli.Invocation) (any, error) {
	if err := checkGitDirInput(inv); err != nil {
		return nil, err
	}
	s, err := openStreamSession(inv)
	if err != nil {
		return nil, err
	}
	defer s.Close()
	worker, err := s.workerScope()
	if err != nil {
		return nil, err
	}
	dir, err := s.resolveGitDir(worker)
	if err != nil {
		return nil, err
	}
	fail := stringFlag(inv, "fail-on")
	follow := boolFlag(inv, "follow")
	req := &pb.CompareWorktreesRequest{Inputs: &pb.WorktreeInputs{Dir: dir, Base: stringFlag(inv, "base"), Selectors: inv.Args}, Paths: inv.StringArray("path"), CheckMerge: boolFlag(inv, "check-merge") || fail == "conflict"}
	var previous overlapReport
	gap := false
	for {
		var res pb.CompareWorktreesResponse
		err = callInnerRPC(s.ctx, s.c, worker, rpc.WorkerDevelopmentServiceCompareWorktreesProcedure, req, &res)
		if err != nil {
			if follow && errors.Is(s.ctx.Err(), context.Canceled) {
				return nil, nil
			}
			if !follow || !cli.FromError(err).Retryable() {
				return nil, selectionFailure(err)
			}
			if !gap {
				if err = inv.Printer.Record(map[string]string{"kind": "stream.unavailable", "worker": worker}); err != nil {
					return nil, err
				}
			}
			gap = true
			req.Previous = ""
			select {
			case <-s.ctx.Done():
				return nil, nil
			case <-time.After(2 * time.Second):
				continue
			}
		}

		req.PinnedBase = res.Base
		req.Previous = res.Revision
		report := overlapOf(worker, &res, len(req.Paths) > 0)
		report.wide = inv.Printer.Wide
		if report.Base != report.Observed {
			report.restart = overlapRestartCommand(inv, worker, dir, report.Observed)
		}
		if !gap && report.sameFindings(previous) {
			continue
		}
		for p := range previous.Paths {
			if _, exists := report.Paths[p]; !exists && report.Coverage == "complete" {
				report.Cleared = append(report.Cleared, p)
			}
		}
		slices.Sort(report.Cleared)
		if gap {
			if err = inv.Printer.Record(map[string]string{"kind": "stream.gap", "worker": worker}); err != nil {
				return nil, err
			}
			report.Reconciled = true
			gap = false
		}
		if err = inv.Printer.Record(report); err != nil {
			return nil, err
		}
		if code := report.exit(fail); code != 0 && (!follow || fail != "" || report.Coverage == "complete") {
			return nil, &cli.ExitStatus{Code: code}
		}
		if !follow {
			return nil, nil
		}
		previous = report
	}
}
