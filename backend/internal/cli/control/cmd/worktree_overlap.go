package cmd

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"
	"time"

	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	rpc "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/util/termsanitize"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	"google.golang.org/protobuf/proto"
)

func newWorktreeCommands() []*cobra.Command {
	base := func(f *pflag.FlagSet) {
		addWorkingDirFlag(f, "repository directory on the source Worker")
		addWorkerFlag(f)
		f.String("base", "", "base commit or ref for the comparison")
	}
	capture := func(f *pflag.FlagSet) {
		base(f)
		f.Bool("working", false, "include final tracked edits and staged additions")
		f.Bool("committed", false, "use committed tips and exclude local edits")
		f.StringArray("include-untracked", nil, "include one literal new path with --working, repeatable")
	}
	complete := func(cmd *cobra.Command, _ cli.ArgSpec, word string) ([]string, cobra.ShellCompDirective) {
		return completeGitWorktrees(cmd, word)
	}
	refs := map[string]cobra.CompletionFunc{"base": completeGitBranchFlag}
	commands := []*cobra.Command{
		cli.NewLeaf(cli.Leaf{Use: "overlap [selector...]", Short: "Find shared edits or check proposed paths across Git worktrees",
			Long: "Use branch:<name>, path:<absolute path> or self. Omitting selectors inspects every checkout of one repository. The default base is origin/HEAD. With --follow, Ctrl-C ends observation. After a gap, inspect the reconciled view.",
			Flags: func(f *pflag.FlagSet) {
				base(f)
				f.StringArray("path", nil, "check a proposed repository-relative path or glob, repeatable")
				f.Bool("check-merge", false, "simulate pairwise merges of tracked changes")
				f.BoolP("follow", "f", false, "report meaningful changes until interrupted")
				f.String("fail-on", "", "exit 1 on a finding")
				cli.SetEnum(f, "fail-on", "overlap", "conflict")
			}, Examples: []cli.Example{{Command: "leapmux worktree overlap --base main --path 'src/**'"}, {Command: "leapmux worktree overlap branch:api branch:cli --check-merge --follow"}},
			FlagComplete: refs, Complete: complete, QuietUnsupported: true, Run: runOverlap}),
		cli.NewLeaf(cli.Leaf{Use: "preview <selector>...", Mutates: true, Short: "Save an ordered integration snapshot without moving any source branch", Flags: capture, FlagComplete: refs, Complete: complete,
			Examples: []cli.Example{{Command: "leapmux worktree preview --base main branch:api branch:cli"}},
			Next:     []string{"leapmux worktree status <snapshot> --files", "leapmux worktree verify --snapshot <snapshot> -- task lint-backend"}, Run: runPreview}),
		cli.NewLeaf(cli.Leaf{Use: "verify [selector...] -- <program> [arg...]", Mutates: true, Short: "Check a snapshot in a disposable checkout on one or more Workers",
			Long: "Specify --base and ordered inputs for a source-only run, or --snapshot for a saved candidate. Each --on replaces the default source target. Only run trusted programs. The temporary checkout does not sandbox the command. Ctrl-C detaches the viewer.",
			Flags: func(f *pflag.FlagSet) {
				capture(f)
				addRequestIDFlag(f)
				f.String("snapshot", "", "saved snapshot ID")
				f.StringArray("on", nil, "execution Worker, repeatable")
				f.Bool("allow-transfer", false, "authorize sending the full candidate to the selected Workers")
				f.Bool("require-current", false, "require unchanged sources before and after the run")
				f.Bool("detach", false, "return the run ID after submission")
				f.Bool("dry-run", false, "check target access and show what would transfer without running the command")
				f.Duration("timeout", 0, "execution time per Worker (default and maximum 24h)")
			}, FlagComplete: refs, Complete: complete, Examples: []cli.Example{{Command: "leapmux worktree verify --base main branch:api branch:cli -- task lint-backend"}}, Run: runVerify}),
		cli.NewLeaf(cli.Leaf{Use: "status <id>", Short: "Inspect a snapshot or verification run", QuietUnsupported: true, Flags: func(f *pflag.FlagSet) {
			addWorkerFlag(f)
			f.Bool("files", false, "show the full snapshot manifest")
			f.Bool("logs", false, "include retained command output")
			f.String("on", "", "show output for this execution Worker")
			f.BoolP("follow", "f", false, "wait for completion and return the run verdict")
			f.Duration("timeout", 0, "limit the wait without cancelling execution")
		}, Run: runIntegrationStatus}),
	}
	for _, name := range []string{"cancel", "forget"} {
		short := "Stop a verification run on all its Workers"
		if name == "forget" {
			short = "Remove an inactive snapshot or run and its retained data"
		}
		commands = append(commands, cli.NewLeaf(cli.Leaf{Use: name + " <id>", Short: short, Flags: addWorkerFlag, Destructive: true, Mutates: true, QuietUnsupported: true, Run: runIntegrationStatus}))
	}
	return commands
}

type overlapReport struct {
	Worker     string                `json:"worker"`
	Base       string                `json:"base"`
	BaseRef    string                `json:"base_ref"`
	Observed   string                `json:"observed_base"`
	Coverage   string                `json:"coverage"`
	Inspected  int                   `json:"inspected"`
	Paths      map[string][]string   `json:"paths"`
	Checkouts  []*pb.CheckoutChanges `json:"checkouts"`
	Merges     []*pb.MergeCheck      `json:"merges,omitempty"`
	Cleared    []string              `json:"cleared,omitempty"`
	Reconciled bool                  `json:"reconciled,omitempty"`
}

func (o overlapReport) RenderText(w io.Writer) error {
	var b strings.Builder
	fmt.Fprintf(&b, "%s · %s@%s · %d inspected · %s coverage\n", cli.ShortID(o.Worker), o.BaseRef, cli.ShortID(o.Base), o.Inspected, o.Coverage)
	if o.Base != o.Observed {
		fmt.Fprintf(&b, "Base moved or disappeared. Restart to use its latest value. Current commit %q\n", o.Observed)
	}
	for _, r := range o.Checkouts {
		if r.Error != "" {
			fmt.Fprintf(&b, "Unknown  %s  %s\n", r.Path, r.Error)
		}
		if len(r.Untracked) > 0 && len(o.Merges) > 0 {
			fmt.Fprintf(&b, "Excluded from merges  %s  %d untracked\n", r.Path, len(r.Untracked))
		}
	}
	if len(o.Paths) == 0 {
		b.WriteString("No matching changes found.\n")
	}
	for _, p := range slices.Sorted(maps.Keys(o.Paths)) {
		fmt.Fprintf(&b, "%s  %s\n", p, strings.Join(o.Paths[p], " · "))
	}
	for _, p := range o.Cleared {
		fmt.Fprintf(&b, "Cleared  %s\n", p)
	}
	for _, r := range o.Merges {
		fmt.Fprintf(&b, "%s  %s  %s\n", r.State, strings.Join(r.Sources, " + "), strings.Join(r.Paths, ", "))
	}
	if len(o.Merges) == 0 {
		b.WriteString("Merge not checked.\n")
	}
	_, err := io.WriteString(w, termsanitize.Text(b.String()))
	return err
}

func overlapOf(worker string, res *pb.CompareWorktreesResponse, proposed bool) overlapReport {
	o := overlapReport{Worker: worker, Base: res.Base, BaseRef: res.BaseRef, Observed: res.ObservedBase, Paths: map[string][]string{}, Coverage: "complete", Checkouts: res.Checkouts, Merges: res.Merges}
	for _, r := range res.Checkouts {
		if r.Error != "" {
			o.Coverage = "partial"
			continue
		}
		o.Inspected++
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
		}
		for _, id := range r.Agents {
			name += " " + cli.ShortID(id)
		}
		for path, changes := range states {
			o.Paths[path] = append(o.Paths[path], name+" ("+strings.Join(changes, ", ")+")")
		}
	}
	if !proposed {
		maps.DeleteFunc(o.Paths, func(_ string, v []string) bool { return len(v) < 2 })
	}
	return o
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
		for _, r := range o.Checkouts {
			if len(r.Untracked) > 0 {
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
		return a.State == b.State && slices.Equal(a.Sources, b.Sources) && slices.Equal(a.Paths, b.Paths)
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
				return nil, err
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
		if req.Previous == res.Revision && follow {
			continue
		}
		req.PinnedBase = res.Base
		req.Previous = res.Revision
		report := overlapOf(worker, &res, len(req.Paths) > 0)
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
		if code := report.exit(fail); code != 0 {
			return nil, &cli.ExitStatus{Code: code}
		}
		if !follow {
			return nil, nil
		}
		previous = report
	}
}
