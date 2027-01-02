package cmd

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"connectrpc.com/connect/v2"
	"github.com/coder/quartz"
	"github.com/google/uuid"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	"google.golang.org/protobuf/proto"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/cli/control"
	"github.com/leapmux/leapmux/internal/cli/control/resolve"
	"github.com/leapmux/leapmux/internal/cli/control/streamevents"
	"github.com/leapmux/leapmux/internal/tabcreation"
	"github.com/leapmux/leapmux/util/pathutil"
	"github.com/leapmux/leapmux/util/termsanitize"
)

const layoutOnlyFlag = "layout-only"

// tabCloseLong follows the short text in the help of each close command.
const tabCloseLong = `. A close of a parent
also closes every tab below it. The command refuses the whole close when one of
the tabs to close is pinned. Unpin that tab first with "leapmux tab unpin".

The last tab of a worktree, or of a branch with work that exists nowhere else,
needs a decision about the checkout. Without --worktree, the command refuses to
close it.
  - keep: leave the files and the branch as they are. The close of a parent
    needs this value, and the close of several tabs takes no other one.
  - push: push the commits of the branch, and leave the files as they are.
    It does not commit your changes. To push them too, commit them first.
  - discard: delete the worktree and its branch. The command refuses a branch
    with commits that no other local branch, no tag, and no remote-tracking ref
    holds. It also refuses a worktree with uncommitted changes, an initialized
    submodule, a nested checkout, or a Git filter that the Worker could not
    inspect. --force deletes both also in these cases, and this work is lost.
    The result gives the commit ID that the branch had, and the command that
    restores the branch.

--layout-only removes a tab whose Worker is deregistered, and detaches its
direct children.`

// newTabCloseLeafFor builds `tab close`, `agent close`, or `terminal close`.
func newTabCloseLeafFor(kind resolve.Kind) *cobra.Command {
	noun := kind.String()
	short := "Close one or more tabs and stop what runs in them"
	switch kind {
	case resolve.KindAgent:
		short = "Close one or more agent tabs and stop their processes"
	case resolve.KindTerminal:
		short = "Close one or more terminal tabs and stop their shells"
	case resolve.KindTab, resolve.KindTile, resolve.KindWorkspace, resolve.KindWorker:
	}
	return cli.NewLeaf(cli.Leaf{
		Use:         "close <" + noun + ">...",
		Aliases:     []string{"rm"},
		Short:       short,
		Long:        short + tabCloseLong,
		Mutates:     true,
		Destructive: true,
		Examples: []cli.Example{
			{Command: "leapmux " + noun + " close 87a19d5f"},
			{Comment: "Close the last tab of a worktree and keep the worktree.", Command: "leapmux " + noun + " close 87a19d5f --worktree keep"},
		},
		Flags: func(fs *pflag.FlagSet) {
			addTabCloseWorktreeFlags(fs, "what happens to the checkout when this is its last tab; a close that also closes child tabs needs keep")
			fs.Bool(layoutOnlyFlag, false, "remove one stale tab from the layout after its Worker is deregistered")
			fs.Bool("allow-busy", false, allowBusyFlagHelp)
			fs.Bool(allowSelfFlag, false, "close the tab even when it is this tab, which ends this command's own process")
			cli.SetFlagGroup(fs, layoutOnlyFlag, "Safety")
			cli.SetFlagGroup(fs, "allow-busy", "Safety")
			cli.SetFlagGroup(fs, allowSelfFlag, "Safety")
			addTargetWorkspaceFlag(fs)
			cli.SetFlagGroup(fs, "workspace", "Target")
		},
		Complete: completeTargets,
		Run: func(inv *cli.Invocation) (any, error) {
			return runTabCloseFor(inv, kind)
		},
	})
}

type tabCloseBatchResult struct {
	Closed       []*tabCloseResult                   `json:"closed"`
	Checkouts    []*leapmuxv1.TabCloseCheckoutReview `json:"checkouts,omitempty"`
	BusyOverride bool                                `json:"busy_override,omitempty"`
}

func (r tabCloseBatchResult) QuietLines() []string {
	out := make([]string, 0, len(r.Closed))
	for _, c := range r.Closed {
		out = append(out, c.ID)
	}
	return out
}

func (r tabCloseBatchResult) RenderText(w io.Writer) error {
	for _, c := range r.Closed {
		if err := c.RenderText(w); err != nil {
			return err
		}
	}
	for _, checkout := range r.Checkouts {
		if _, err := fmt.Fprintf(w, "Checkout %s\n", checkoutLabel(checkout)); err != nil {
			return err
		}
	}
	return nil
}

// runTabCloseFor closes a tab via LayoutService.ExecuteLayoutCommands and
// dispatches worker-side teardown (CloseTab). It resolves the targets, and
// closeTabs runs the rest.
// The hub's remove-wins semantics mean the tab id is dead afterward;
// recreating at the UI level mints a fresh id.
//
// --worktree governs what happens to a tab's git worktree when this
// is the last tab on that worktree (mirrors the frontend's last-tab
// close dialog):
//
//   - keep    — close the tab, leave the worktree directory intact.
//   - push    — push the reviewed HEAD commit first, then close. Worktree
//     directory is kept. Uncommitted changes stay uncommitted, although
//     `leapmux git push` and the app commit them as "WIP" first. This issue
//     decides whether the three must agree:
//     https://github.com/leapmux/leapmux/issues/871
//   - discard — close the tab AND delete the worktree directory with its
//     branch. It needs --force when this loses uncommitted changes, or
//     commits that no other ref holds.
//
// When `tab close` would be a last-tab close for a worktree, OR the
// last tab on a non-worktree branch that still has uncommitted /
// unpushed changes, --worktree is REQUIRED — omitting it fails as a
// usage error. This mirrors the frontend's forced-choice dialog:
// the worker doesn't pick a default, so neither does the CLI. It
// applies to file tabs too: a file tab holds a worktree open and sits
// on a branch exactly like the other two types do.
//
// `discard` is refused up front when the inspect reports that git would
// refuse the removal (a locked worktree, a path git will not remove),
// exactly as the frontend disables the same choice — see the
// worktree_removal_blocked_reason handling below.
//
// Closing the calling tab itself kills its PTY mid-response, so
// `guardTabClose` rejects that case unless --allow-self is supplied.
func runTabCloseFor(inv *cli.Invocation, kind resolve.Kind) (any, error) {
	wt, force, err := parseTabCloseWorktreeFlags(inv)
	if err != nil {
		return nil, err
	}
	s, err := openSession(inv)
	if err != nil {
		return nil, err
	}
	defer s.Close()
	targets := inv.Variadic(kind.ArgName())
	allowSelf := boolFlag(inv, allowSelfFlag)
	allowBusy := boolFlag(inv, "allow-busy")
	layoutOnly := boolFlag(inv, layoutOnlyFlag)
	if layoutOnly && wt != closeWorktreeUnspecified {
		return nil, cli.Usagef("--layout-only cannot be combined with --worktree")
	}

	resolved, err := s.resolveVariadicTabsWithOptions(kind, targets, resolve.Need{
		WorkspaceID: true,
		TileID:      true,
		WorkerID:    true,
		Want:        resolve.Wants{TabType: true},
	}, variadicTabOptions{
		SkipUnopenedChildren: kind == resolve.KindAgent || kind == resolve.KindTab,
	})
	if err != nil {
		return nil, err
	}
	if len(resolved) == 0 {
		return nil, cli.Newf(cli.CodeNotFound, "no open child agent tabs to close")
	}
	return closeTabs(inv, s, resolved, tabCloseOptions{worktree: wt, force: force, allowSelf: allowSelf, allowBusy: allowBusy, layoutOnly: layoutOnly})
}

// tabCloseOptions holds the flags of a close that apply to every tab of the
// batch.
type tabCloseOptions struct {
	// worktree is the parsed --worktree flag.
	worktree tabCloseWorktree
	// force authorizes forced removal when worktree is discard.
	force bool
	// forceComputer closes a Computer tab also while it records, or while somebody else uses it.
	forceComputer bool
	// allowSelf permits a close of the tab that runs the command.
	allowSelf bool
	// allowBusy permits a close of a tab whose work is in progress.
	allowBusy bool
	// layoutOnly removes a stale tab from the layout without contacting its Worker.
	layoutOnly bool
}

// closeTabs closes resolved, the tabs that a close command already resolved
// with their workspaces, tiles, Workers and types. It runs the self-target
// guard of every tab first, then the layout bootstrap and its preflight, the
// worktree preflight of a batch, and the close of each tab on its Worker.
// `tab close`, `agent close`, `terminal close` and `browser close` share it.
func closeTabs(inv *cli.Invocation, s *session, resolved []tabTarget, opts tabCloseOptions) (any, error) {
	wt, force, allowSelf, allowBusy, layoutOnly := opts.worktree, opts.force, opts.allowSelf, opts.allowBusy, opts.layoutOnly
	if force && wt != closeWorktreeDiscard {
		return nil, cli.Usagef("--force requires --worktree discard")
	}

	// Evaluate safety guards across every target before opening the layout or
	// closing any tab, so a later self-target refusal never destroys earlier
	// targets in the same batch.
	workspaceIDs := make([]string, 0, len(resolved))
	for _, got := range resolved {
		if err := guardTabClose(got.ID, allowSelf); err != nil {
			return nil, err
		}
		if wt == closeWorktreeDiscard && !tabcreation.TabTypeParticipatesInGit(got.Type) {
			return nil, cli.Usagef("cannot discard: this tab is not eligible to delete a linked worktree")
		}
		workspaceIDs = append(workspaceIDs, got.WorkspaceID)
	}
	lc, err := s.openLayout(workspaceIDs...)
	if err != nil {
		return nil, err
	}
	for _, got := range resolved {
		if err := preflightTab(lc.bs.State, got.WorkspaceID, got.ID, got.Type); err != nil {
			return nil, err
		}
	}
	if layoutOnly {
		if len(resolved) != 1 {
			return nil, cli.Usagef("--layout-only requires one stale tab")
		}
		return closeLostWorkerTab(s, lc, resolved[0])
	}
	seeds := make([]layoutTabRef, 0, len(resolved))
	for _, got := range resolved {
		seeds = append(seeds, layoutTabRef{TabType: got.Type, TabID: got.ID})
	}
	topology := freezeTabClose(lc.bs.State, seeds)
	if err := checkNoPinnedTabs(lc.bs.State, topology.all()); err != nil {
		return nil, err
	}
	if len(resolved) > 1 && (wt == closeWorktreePush || wt == closeWorktreeDiscard) {
		return nil, cli.Usagef("--worktree %s applies to a single tab only", wt).
			WithHint("pass --worktree keep and use the Git commands for individual checkouts")
	}
	if topology.cascade() || len(resolved) > 1 {
		nativeHints := addNativeCloseDescendants(s, lc.bs.State, resolved, &topology)
		if err := checkNoPinnedTabs(lc.bs.State, topology.all()); err != nil {
			return nil, err
		}
		return closePlannedTabs(s, lc, topology, nativeHints, wt, allowSelf, allowBusy)
	}

	target := resolved[0]
	if len(topology.ordinary) == 0 {
		if wt == closeWorktreePush || wt == closeWorktreeDiscard {
			return nil, cli.Usagef("--worktree %s requires an ordinary tab", wt)
		}
		return closeNativeTranscript(s, lc, target)
	}
	if tabcreation.IsArtifactViewerTabType(target.Type) {
		result, err := closeArtifactTabInLayout(lc, target, topology)
		if err != nil {
			return nil, err
		}
		s.invalidateLocatedTab(target.ID)
		return result, nil
	}
	var result *tabCloseResult
	err = withBestEffortWorkerChannel(s.ctx, s.c, target.WorkerID, func(w workerCall) error {
		var closeErr error
		result, closeErr = closeTabOnWorker(s, w, lc, target, topology, opts)
		return closeErr
	})
	if err != nil {
		return nil, err
	}
	s.invalidateLocatedTab(target.ID)
	if result.worktreeDiscardFailed() {
		if err := inv.Printer.Result(result); err != nil {
			return nil, err
		}
		return nil, &cli.ExitStatus{Code: cli.ExitFailure}
	}
	return result, nil
}

// tabCloseResult is the result of `tab close`.
type tabCloseResult struct {
	ID         string `json:"id"`
	Type       string `json:"type"`
	Status     string `json:"status"`
	Tombstoned bool   `json:"tombstoned"`
	Worktree   string `json:"worktree,omitempty"`
	// BusyOverride is true when --allow-busy suppressed a refusal, so a
	// script can tell "closed an idle tab" from "closed over running
	// work".
	BusyOverride             bool     `json:"busy_override,omitempty"`
	InspectHint              string   `json:"inspect_hint,omitempty"`
	WorkerCloseError         string   `json:"worker_close_error,omitempty"`
	Teardown                 string   `json:"worker_teardown,omitempty"`
	WorktreeRemoval          string   `json:"worktree_removal,omitempty"`
	WorktreePush             string   `json:"worktree_push,omitempty"`
	WorktreePath             string   `json:"worktree_path,omitempty"`
	WorktreeID               string   `json:"worktree_id,omitempty"`
	WorkerCloseFailure       string   `json:"worker_close_failure,omitempty"`
	WorkerCloseFailureDetail string   `json:"worker_close_failure_detail,omitempty"`
	ClosedSubagentIDs        []string `json:"closed_subagent_ids,omitempty"`
	// WorktreeBranch is the branch of a removed worktree, when the Worker tried
	// to delete it. WorktreeBranchRemoval is "deleted" or "kept".
	WorktreeBranch           string `json:"worktree_branch,omitempty"`
	WorktreeBranchRemoval    string `json:"worktree_branch_removal,omitempty"`
	WorktreeBranchKeptReason string `json:"worktree_branch_kept_reason,omitempty"`
	deletedCommit
}

// worktreeDiscardFailed reports whether a discard left anything that it was
// asked to delete: the worktree, or the worktree's branch.
func (r *tabCloseResult) worktreeDiscardFailed() bool {
	return r.Worktree == string(closeWorktreeDiscard) &&
		(r.WorktreeRemoval == "failed" || r.WorkerCloseFailure != "" || r.WorkerCloseError != "" ||
			r.WorktreeBranchRemoval == "kept")
}

// RenderText prints a concise close summary and any partial-failure warning details.
func (r *tabCloseResult) RenderText(w io.Writer) error {
	line := fmt.Sprintf("closed %s %s", r.Type, cli.ShortID(r.ID))
	if r.WorktreeRemoval != "" {
		line += fmt.Sprintf(" (worktree: %s)", r.WorktreeRemoval)
	}
	if r.WorktreeBranchRemoval != "" {
		line += fmt.Sprintf(" (branch %s: %s)", r.WorktreeBranch, r.WorktreeBranchRemoval)
	}
	if r.WorktreePush != "" {
		line += fmt.Sprintf(" (Git push %s)", r.WorktreePush)
	}
	if r.Teardown != "" && r.Teardown != "confirmed" {
		line += fmt.Sprintf(" (Worker cleanup %s)", r.Teardown)
	}
	if r.Status == "partial_failure" {
		line += " [partial_failure]"
	}
	if _, err := fmt.Fprintln(w, termsanitize.SingleLine(line)); err != nil {
		return err
	}
	if r.RestoreCommand != "" {
		if _, err := fmt.Fprintf(w, "hint: run \"%s\" in the repository to restore the branch\n", termsanitize.SingleLine(r.RestoreCommand)); err != nil {
			return err
		}
	}
	if r.WorkerCloseFailure != "" {
		msg := "warning: " + r.WorkerCloseFailure
		if r.WorkerCloseFailureDetail != "" {
			msg += ": " + r.WorkerCloseFailureDetail
		}
		if _, err := fmt.Fprintln(w, termsanitize.SingleLine(msg)); err != nil {
			return err
		}
	}
	if r.WorktreeBranchKeptReason != "" {
		if _, err := fmt.Fprintln(w, termsanitize.SingleLine("warning: kept branch "+r.WorktreeBranch+": "+r.WorktreeBranchKeptReason)); err != nil {
			return err
		}
	}
	if r.WorkerCloseError != "" {
		if _, err := fmt.Fprintf(w, "warning: Worker teardown error: %s\n", termsanitize.SingleLine(r.WorkerCloseError)); err != nil {
			return err
		}
	}
	if r.InspectHint != "" {
		if _, err := fmt.Fprintf(w, "hint: %s\n", termsanitize.SingleLine(r.InspectHint)); err != nil {
			return err
		}
	}
	return nil
}

func closeArtifactTabInLayout(lc *layoutCall, target tabTarget, topology tabCloseTopology) (*tabCloseResult, error) {
	if err := lc.submitCloseCommand(topology.closeTabsCommand(), topology.all()); err != nil {
		return nil, err
	}
	return &tabCloseResult{ID: target.ID, Type: resolve.TabTypeWireName(target.Type), Status: "closed", Tombstoned: true}, nil
}

// checkCloseBeforePush refuses a close that the Hub would reject after the push,
// because a push cannot be undone.
//
// The snapshot of the command holds only the workspace of the tab, and a pinned
// native view of its agent can be in another one. The check reads its own
// complete snapshot, and the close keeps the first one: a close that included an
// off-workspace view would fail when that workspace is archived.
func checkCloseBeforePush(s *session, got tabTarget, topology tabCloseTopology) error {
	complete, err := layoutBootstrap(s.ctx, s.c, nil)
	if err != nil {
		return err
	}
	if err := checkNoPinnedTabs(complete.State, topology.all()); err != nil {
		return err
	}
	sections, err := s.listSections()
	if err != nil {
		// A narrow credential can close a tab without a look at the sections.
		if connect.CodeOf(err) == connect.CodePermissionDenied {
			return nil
		}
		return err
	}
	if indexSections(sections).isArchived(got.WorkspaceID) {
		return cli.Newf(cli.CodeConflict, "workspace %s is archived; unarchive it first", got.WorkspaceID)
	}
	return nil
}

// closeTabOnWorker runs the close from the inspect to the result, and it
// makes every worker call on w.
//
// w is valid only inside the body of withBestEffortWorkerChannel, which closes
// the shared channel when it returns. A parameter keeps each use inside that
// body, where a variable outside the body would allow a call after the close.
func closeTabOnWorker(s *session, w workerCall, lc *layoutCall, got tabTarget, topology tabCloseTopology, opts tabCloseOptions) (*tabCloseResult, error) {
	ctx := s.ctx
	wt, force, allowBusy := opts.worktree, opts.force, opts.allowBusy
	tt := got.Type
	callWorker := func(method string, in, out proto.Message) error {
		return w.Call(ctx, method, in, out)
	}

	if tt == leapmuxv1.TabType_TAB_TYPE_BROWSER {
		if checkErr := checkBrowserCloseOnChannel(ctx, w, []string{got.ID}); checkErr != nil && !isWorkerUnreachable(checkErr) {
			return nil, checkErr
		}
	}
	if tt == leapmuxv1.TabType_TAB_TYPE_COMPUTER {
		if checkErr := checkComputerCloseOnChannel(ctx, w, []string{got.ID}, opts.forceComputer); checkErr != nil && !isWorkerUnreachable(checkErr) {
			return nil, checkErr
		}
	}

	var (
		review    *leapmuxv1.InspectTabsCloseResponse
		reviewErr error
		checkout  *leapmuxv1.TabCloseCheckoutReview
		// reviewedPush is set when the close pushes first.
		reviewedPush *leapmuxv1.TabCloseReviewedPush
		err          error
	)
	incomplete := func(review *leapmuxv1.InspectTabsCloseResponse) bool {
		return slices.ContainsFunc(review.GetItems(), func(item *leapmuxv1.TabCloseInspection) bool {
			return item.GetErrorHint() != ""
		})
	}
	if wt != closeWorktreeKeep && tabcreation.TabTypeParticipatesInGit(tt) {
		prepare := wt == closeWorktreePush || wt == closeWorktreeDiscard
		review, reviewErr = inspectTabsCloseWithOptions(ctx, w, topology.ordinary, prepare)
		if reviewErr != nil && !isWorkerUnreachable(reviewErr) {
			return nil, reviewErr
		}
		checkout, err = singleCloseCheckout(review, wt)
		if err != nil {
			return nil, err
		}
		if reviewErr == nil && (wt == closeWorktreePush || wt == closeWorktreeDiscard) && incomplete(review) {
			return nil, cli.Usagef("cannot %s: the Worker could not verify the checkout references", wt).
				WithHint("pass --worktree keep to close the tab")
		}
	}
	if reviewErr == nil && wt == closeWorktreeDiscard {
		if refusal := discardRefusalError(wt, force, lastTabCheckoutDecision(checkout)); refusal != nil {
			return nil, refusal
		}
		if checkout != nil && checkout.GetRemovalSelectionId() == "" {
			return nil, cli.Usagef("cannot discard: the Worker did not prepare a reviewed worktree removal selection for %s", checkoutLabel(checkout)).
				WithHint("pass --worktree keep to close the tab")
		}
	}
	if reviewErr == nil && wt == closeWorktreePush && checkout != nil {
		decision := lastTabCheckoutDecision(checkout)
		if !checkout.GetGitState().GetCanPush() {
			return nil, cli.Usagef("cannot push: %s", pushBlockedReason(decision)).
				WithHint("the requested Git push did not run")
		}
		reviewedPush, err = prepareReviewedPush(callWorker, checkout)
		if err != nil {
			return nil, err
		}
	}

	// A worktree choice and permission to interrupt work apply to different
	// parts of the close. Check both before pushing or tombstoning the tab.
	busyOverridden := false
	if tabNeedsBusyProbe(tt) {
		var busy []tabBusyReason
		probeErr := reviewErr
		if probeErr == nil {
			busy, probeErr = inspectTabsBusy(callWorker, []tabRef{{tabType: tt, tabID: got.ID}})
		}
		if refusal := busyCloseRefusal(busy, probeErr); refusal != nil {
			if !allowBusy {
				return nil, refusal
			}
			busyOverridden = true
		}
	}

	var push string
	if wt == closeWorktreePush {
		push = "skipped"
		if reviewErr != nil || incomplete(review) {
			push = "unavailable"
		}
		if checkout != nil {
			if err := checkCloseBeforePush(s, got, topology); err != nil {
				return nil, err
			}
			selectionID := reviewedPush.GetSelectionId()
			var pushResp leapmuxv1.PushBranchResponse
			if err := callWorker(leapmuxv1connect.WorkerGitServicePushBranchProcedure, &leapmuxv1.PushBranchRequest{
				WorkingDir:              reviewedPush.GetWorkingDir(),
				ReviewedPushSelectionId: &selectionID,
			}, &pushResp); err != nil {
				return nil, cli.FromError(err).WithHint("the requested Git push could not be confirmed. Check the remote before retrying")
			}
			switch pushResp.GetReviewedOutcome() {
			case leapmuxv1.ReviewedPushOutcome_REVIEWED_PUSH_OUTCOME_CONFIRMED:
				push = "confirmed"
			case leapmuxv1.ReviewedPushOutcome_REVIEWED_PUSH_OUTCOME_REFUSED:
				reason := strings.TrimSpace(pushResp.GetReviewedErrorHint())
				if reason == "" {
					reason = "the Worker refused the reviewed push"
				}
				return nil, cli.Newf(cli.CodeConflict, "cannot push: %s", reason).
					WithHint("the requested Git push did not run")
			default:
				reason := strings.TrimSpace(pushResp.GetReviewedErrorHint())
				if reason == "" {
					reason = "the remote update could not be confirmed"
				}
				return nil, cli.Newf(cli.CodeUnavailable, "cannot push: %s", reason).
					WithHint("the requested Git push could not be confirmed. Check the remote before retrying")
			}
		}
	}
	var inspectHint string
	for _, item := range review.GetItems() {
		if hint := item.GetErrorHint(); hint != "" {
			inspectHint = hint
		}
	}
	if inspectHint == "" {
		for _, reviewCheckout := range review.GetCheckouts() {
			if reviewCheckout.GetDisposition() == leapmuxv1.TabCloseCheckoutDisposition_TAB_CLOSE_CHECKOUT_DISPOSITION_UNVERIFIED {
				if hint := strings.TrimSpace(reviewCheckout.GetErrorHint()); hint != "" {
					inspectHint = hint
					break
				}
			}
		}
	}
	if reviewErr != nil && inspectHint == "" {
		inspectHint = "The Worker could not review the tab's checkout references"
	}

	if err := lc.submitCloseCommand(topology.closeTabsCommand(), topology.all()); err != nil {
		switch push {
		case "confirmed":
			return nil, cli.FromError(err).WithHint("the requested Git push completed before the layout close was checked")
		case "skipped":
			return nil, cli.FromError(err).WithHint("the requested Git push did not run")
		}
		return nil, err
	}

	// Worker-side teardown never passes WORKTREE_ACTION_REMOVE. Reviewed worktree
	// deletion runs afterwards through WorkerGitService.RemoveReviewedWorktree
	// using the checkout review's removal_selection_id so tracked and untracked
	// linked worktrees share one verification path.
	closeResp, closeErr := dispatchWorkerClose(ctx, callWorker, newCloseOutcomeWatch(lc.c, w), got.WorkerID, got.ID, tt, wt.answer())
	// The Worker retires any late native views. Report its result alongside the
	// native views already closed by the acknowledged layout batch.
	subagents := slices.Clone(closeResp.GetDescendantAgentIds())
	seen := make(map[string]bool, len(subagents)+len(topology.native))
	for _, id := range subagents {
		seen[id] = true
	}
	for _, view := range topology.native {
		if !seen[view.TabID] {
			subagents = append(subagents, view.TabID)
		}
	}

	out := &tabCloseResult{
		ID:                       got.ID,
		Type:                     resolve.TabTypeWireName(got.Type),
		Status:                   "ok",
		Tombstoned:               true,
		Worktree:                 string(wt),
		BusyOverride:             busyOverridden,
		InspectHint:              inspectHint,
		WorktreeRemoval:          enumToken(closeResp.GetWorktreeRemoval()),
		WorktreePush:             push,
		WorktreePath:             closeResp.GetWorktreePath(),
		WorktreeID:               closeResp.GetWorktreeId(),
		WorkerCloseFailure:       closeResp.GetFailureMessage(),
		WorkerCloseFailureDetail: closeResp.GetFailureDetail(),
		Teardown:                 enumToken(closeResp.GetTeardownState()),
		ClosedSubagentIDs:        subagents,
	}
	if closeErr != nil {
		out.WorkerCloseError = closeErr.Error()
		out.Teardown = "pending"
	}
	if wt == closeWorktreeDiscard && checkout != nil {
		out.WorktreePath = checkout.GetCheckoutPath()
		out.WorktreeID = checkout.GetWorktreeId()
		if closeErr != nil || out.Teardown != "confirmed" {
			out.WorktreeRemoval = "failed"
			if out.WorkerCloseFailure == "" {
				out.WorkerCloseFailure = "the worktree was kept because Worker tab teardown is not confirmed"
			}
		} else {
			var removeResp leapmuxv1.RemoveReviewedWorktreeResponse
			removeErr := callWorker(leapmuxv1connect.WorkerGitServiceRemoveReviewedWorktreeProcedure, &leapmuxv1.RemoveReviewedWorktreeRequest{
				Path:               checkout.GetCheckoutPath(),
				RemovalSelectionId: checkout.GetRemovalSelectionId(),
				ClosingTabs:        []*leapmuxv1.TabIdent{{TabType: tt, TabId: got.ID}},
				Force:              force,
			}, &removeResp)
			if removeErr != nil {
				out.WorktreeRemoval = "failed"
				out.WorkerCloseFailure = "failed to remove git worktree"
				out.WorkerCloseFailureDetail = removeErr.Error()
			} else {
				switch removeResp.GetOutcome() {
				case leapmuxv1.ReviewedWorktreeRemovalOutcome_REVIEWED_WORKTREE_REMOVAL_OUTCOME_CONFIRMED:
					out.WorktreeRemoval = "removed"
					if cleanup := removeResp.GetBranchCleanup(); cleanup != nil {
						out.WorktreeBranch, out.WorktreeBranchRemoval = cleanup.GetBranchName(), "deleted"
						out.deletedCommit = deletedCommitOf(cleanup.GetBranchName(), cleanup.GetDeletedCommit())
						if reason := cleanup.GetKeptReason(); reason != "" {
							out.WorktreeBranchRemoval, out.WorktreeBranchKeptReason = "kept", reason
						}
					}
					if warning := strings.TrimSpace(removeResp.GetCleanupWarning()); warning != "" && out.InspectHint == "" {
						out.InspectHint = warning
					}
				case leapmuxv1.ReviewedWorktreeRemovalOutcome_REVIEWED_WORKTREE_REMOVAL_OUTCOME_REFUSED:
					out.WorktreeRemoval = "failed"
					out.WorkerCloseFailure = "failed to remove git worktree"
					out.WorkerCloseFailureDetail = strings.TrimSpace(removeResp.GetErrorHint())
				default:
					out.WorktreeRemoval = "failed"
					out.WorkerCloseFailure = "the Worker could not confirm git worktree removal"
					out.WorkerCloseFailureDetail = strings.TrimSpace(removeResp.GetErrorHint())
				}
			}
		}
	}
	if out.Teardown != "confirmed" || out.WorkerCloseFailure != "" || out.WorktreeRemoval == "failed" || out.WorktreeBranchRemoval == "kept" {
		out.Status = "partial_failure"
	}
	return out, nil
}

// prepareReviewedPush asks the Worker to verify the push of a reviewed
// checkout. The Worker contacts the remote, and changes nothing there.
func prepareReviewedPush(callWorker func(method string, in, out proto.Message) error, checkout *leapmuxv1.TabCloseCheckoutReview) (*leapmuxv1.TabCloseReviewedPush, error) {
	refused := func(reason string) error {
		reason = strings.TrimSpace(reason)
		if reason == "" {
			reason = "the Worker could not prepare a reviewed push selection"
		}
		return cli.Usagef("cannot push: %s", reason).WithHint("the requested Git push did not run")
	}
	if checkout.GetPushWorkingDir() == "" {
		return nil, refused(checkout.GetPushUnavailableReason())
	}
	var prepared leapmuxv1.PrepareReviewedPushResponse
	if err := callWorker(leapmuxv1connect.WorkerGitServicePrepareReviewedPushProcedure, &leapmuxv1.PrepareReviewedPushRequest{
		WorkingDir:   checkout.GetPushWorkingDir(),
		CheckoutPath: checkout.GetCheckoutPath(),
		BranchName:   checkout.GetBranchName(),
		HeadSha:      checkout.GetHeadSha(),
	}, &prepared); err != nil {
		return nil, cli.FromError(err).WithHint("the requested Git push did not run")
	}
	if prepared.GetPush().GetSelectionId() == "" {
		return nil, refused(prepared.GetUnavailableReason())
	}
	return prepared.GetPush(), nil
}

// singleCloseCheckout requires an explicit choice for every checkout with a
// last-reference review. Legacy Git actions can apply to only one checkout.
func singleCloseCheckout(review *leapmuxv1.InspectTabsCloseResponse, action tabCloseWorktree) (*leapmuxv1.TabCloseCheckoutReview, error) {
	var required []*leapmuxv1.TabCloseCheckoutReview
	for _, checkout := range review.GetCheckouts() {
		switch checkout.GetDisposition() {
		case leapmuxv1.TabCloseCheckoutDisposition_TAB_CLOSE_CHECKOUT_DISPOSITION_UNVERIFIED:
			if action == closeWorktreePush || action == closeWorktreeDiscard {
				detail := strings.TrimSpace(checkout.GetErrorHint())
				if detail == "" {
					detail = strings.TrimSpace(checkout.GetWorktreeRemovalVerdict().GetBlockedReason())
				}
				if detail != "" {
					return nil, cli.Usagef("cannot %s: %s", action, detail).
						WithHint("pass --worktree keep to close the tab")
				}
				return nil, cli.Usagef("cannot %s: the Worker could not verify checkout %s", action, checkoutLabel(checkout)).
					WithHint("pass --worktree keep to close the tab")
			}
		case leapmuxv1.TabCloseCheckoutDisposition_TAB_CLOSE_CHECKOUT_DISPOSITION_LAST_REVIEW_REQUIRED:
			required = append(required, checkout)
		default:
			// Checkouts with remaining references or no review need no choice.
		}
	}
	if len(required) == 0 || action == closeWorktreeKeep {
		return nil, nil
	}
	checkout := required[0]
	if action == closeWorktreeUnspecified {
		decision := lastTabCheckoutDecision(checkout)
		if len(required) == 1 && slices.ContainsFunc(review.GetItems(), func(item *leapmuxv1.TabCloseInspection) bool {
			return sameCheckoutPath(item.GetWorkingDir(), checkout.GetCheckoutPath())
		}) {
			return nil, lastTabPromptError(decision)
		}
		return nil, cli.Usagef("%s", lastTabPromptMessage(decision)).
			WithHint("pass --worktree keep and use the Git commands for individual checkouts")
	}
	if len(required) != 1 {
		return nil, cli.Usagef("--worktree %s applies to one checkout, but this tab is the last reference to multiple checkouts", action).
			WithHint("pass --worktree keep and use the Git commands for individual checkouts")
	}
	return checkout, nil
}

func sameCheckoutPath(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	if a == b {
		return true
	}
	return pathutil.SamePath(pathutil.Canonicalize(a), pathutil.Canonicalize(b))
}

// tabCloseWorktree is the parsed --worktree flag. Unspecified is
// distinct from KEEP — at the last-tab decision point the CLI rejects
// unspecified so the user makes an explicit choice.
type tabCloseWorktree string

const (
	closeWorktreeUnspecified tabCloseWorktree = ""
	closeWorktreeKeep        tabCloseWorktree = "keep"
	closeWorktreePush        tabCloseWorktree = "push"
	closeWorktreeDiscard     tabCloseWorktree = "discard"
)

// answer is what the close tells the Worker about the worktree. keep and push
// both leave it in place because the user said so. discard deletes it after the
// close, and the Worker can still refuse that, so the close carries no answer.
func (w tabCloseWorktree) answer() leapmuxv1.WorktreeAction {
	if w == closeWorktreeKeep || w == closeWorktreePush {
		return leapmuxv1.WorktreeAction_WORKTREE_ACTION_KEEP
	}
	return leapmuxv1.WorktreeAction_WORKTREE_ACTION_UNSPECIFIED
}

var tabCloseWorktreeMap = map[string]tabCloseWorktree{
	"keep":    closeWorktreeKeep,
	"push":    closeWorktreePush,
	"discard": closeWorktreeDiscard,
}

func addTabCloseWorktreeFlags(fs *pflag.FlagSet, worktreeHelp string) {
	fs.String("worktree", "", worktreeHelp+"; discard deletes the worktree and its branch")
	cli.SetEnum(fs, "worktree", "keep", "push", "discard")
	cli.SetFlagGroup(fs, "worktree", "Worktree")
	fs.Bool("force", false, "with --worktree discard, delete the worktree and its branch also when this loses uncommitted changes, or commits that no other ref holds")
	cli.SetFlagGroup(fs, "force", "Worktree")
}

func parseTabCloseWorktreeFlags(inv *cli.Invocation) (tabCloseWorktree, bool, error) {
	wt, err := parseTabCloseWorktree(stringFlag(inv, "worktree"))
	if err != nil {
		return closeWorktreeUnspecified, false, err
	}
	force := boolFlag(inv, "force")
	if force && wt != closeWorktreeDiscard {
		return closeWorktreeUnspecified, false, cli.Usagef("--force requires --worktree discard")
	}
	return wt, force, nil
}

func parseTabCloseWorktree(s string) (tabCloseWorktree, error) {
	if s == "" {
		return closeWorktreeUnspecified, nil
	}
	v, ok := tabCloseWorktreeMap[s]
	if !ok {
		return closeWorktreeUnspecified, cli.Usagef(`--worktree must be one of "keep", "push", "discard"; got %q`, s)
	}
	return v, nil
}

// workerCaller issues one inner-RPC against a worker already fixed by the
// caller -- either on a hoisted E2EE channel or through the per-call
// transport. Taking it as a parameter is what lets `tab close` share one
// channel across its inspect / push / teardown sequence without every helper
// in the chain having to know which transport it got.
type workerCaller func(method string, in proto.Message, out proto.Message) error

// lastTabPromptError builds the "must pass --worktree" error so the user
// sees exactly what state the close would lose.
func lastTabPromptError(r *leapmuxv1.InspectLastTabCloseResponse) error {
	prompt := cli.Usagef("%s", lastTabPromptMessage(r))
	if r.GetTarget() != leapmuxv1.LastTabCloseTarget_LAST_TAB_CLOSE_TARGET_WORKTREE {
		return prompt.WithHint("pass --worktree=keep|push to say what happens to it")
	}
	forceRequired := r.GetWorktreeRemovalVerdict().GetForceRequired()
	force := ""
	if len(forceRequired.GetReasons()) > 0 {
		force = " (add --force with --worktree discard)"
	}
	discard := "--worktree discard deletes the worktree and its branch"
	if loss := forceRequired.GetCommitLoss(); loss != nil {
		discard += ". " + loss.GetReason()
	}
	return prompt.
		WithHint("pass --worktree=keep|push|discard%s to say what happens to it", force).
		WithHint("%s", discard)
}

// lastTabPromptMessage describes what the close would lose. Mirrors the
// frontend dialog body: worktree path / branch name / diff stats /
// unpushed commit count / force-removal reasons, in plain text. It leaves out
// the commits that a removal loses: a caller that offers no removal shows this
// message also, and lastTabPromptError adds them to what discard does.
func lastTabPromptMessage(r *leapmuxv1.InspectLastTabCloseResponse) string {
	var b strings.Builder
	switch r.GetTarget() {
	case leapmuxv1.LastTabCloseTarget_LAST_TAB_CLOSE_TARGET_WORKTREE:
		b.WriteString("last tab for worktree ")
		b.WriteString(r.GetWorktreePath())
	case leapmuxv1.LastTabCloseTarget_LAST_TAB_CLOSE_TARGET_BRANCH:
		b.WriteString("last tab for branch ")
		b.WriteString(r.GetBranchName())
	default:
		b.WriteString("last tab on tracked branch")
	}
	gs := r.GetGitState()
	var details []string
	if gs.GetHasUncommittedChanges() {
		details = append(details, fmt.Sprintf("%d added / %d deleted / %d untracked", gs.GetDiffAdded(), gs.GetDiffDeleted(), gs.GetDiffUntracked()))
	}
	details = append(details, commitComparisonDetails(gs)...)
	details = append(details, extraWorktreeForceReasons(gs, keptWorktreeForceReasons(r.GetWorktreeRemovalVerdict().GetForceRequired()))...)
	if len(details) > 0 {
		b.WriteString(" (")
		b.WriteString(strings.Join(details, ", "))
		b.WriteString(")")
	}
	return b.String()
}

// discardRefusalError returns the usage error that refuses a
// `--worktree=discard`, or nil when nothing refuses it.
//
// It tests the disposition as well as the hard-block and force reasons,
// because those reasons describe the REMOVAL only: `keep` and `push` leave
// the worktree in place, so a locked or force-required worktree must not stop
// either of them.
func discardRefusalError(wt tabCloseWorktree, force bool, r *leapmuxv1.InspectLastTabCloseResponse) error {
	if msg := discardRefusalMessage(wt, r); msg != "" {
		return cli.Usagef("%s", msg)
	}
	if wt != closeWorktreeDiscard || force {
		return nil
	}
	if reasons := r.GetWorktreeRemovalVerdict().GetForceRequired().GetReasons(); len(reasons) > 0 {
		return cli.Usagef("cannot discard: %s", strings.Join(reasons, "; ")).
			WithHint("pass --worktree keep to close the tab and keep the worktree and its branch, or add --force to delete them anyway")
	}
	return nil
}

// discardRefusalMessage returns the message that refuses a
// `--worktree=discard` unconditionally (hard block or ineligible target), or
// "" when nothing refuses it.
func discardRefusalMessage(wt tabCloseWorktree, r *leapmuxv1.InspectLastTabCloseResponse) string {
	if wt != closeWorktreeDiscard {
		return ""
	}
	if !r.GetShouldPrompt() || r.GetTarget() != leapmuxv1.LastTabCloseTarget_LAST_TAB_CLOSE_TARGET_WORKTREE {
		return "cannot discard: this tab is not eligible to delete a linked worktree"
	}
	reason := r.GetWorktreeRemovalVerdict().GetBlockedReason()
	if reason == "" {
		return ""
	}
	return "cannot discard: " + reason
}

func pushBlockedReason(r *leapmuxv1.InspectLastTabCloseResponse) string {
	if !r.GetGitState().GetOriginExists() {
		return "remote origin does not exist"
	}
	if r.GetTarget() != leapmuxv1.LastTabCloseTarget_LAST_TAB_CLOSE_TARGET_WORKTREE && r.GetTarget() != leapmuxv1.LastTabCloseTarget_LAST_TAB_CLOSE_TARGET_BRANCH {
		return "no pushable branch"
	}
	return "branch is not pushable"
}

// closeOutcomeWatch reads a Worker's private events for the outcome of a
// background close. CloseTab replies before the close ends, and the Worker
// reports the outcome as TabCloseFinished with the request's close_id.
type closeOutcomeWatch struct {
	source func(ctx context.Context, onEvent func(*leapmuxv1.WorkerPrivateEvent)) error
	clock  quartz.Clock
}

// newCloseOutcomeWatch builds the watch of a close that w sends to its Worker
// through peer. It subscribes WatchWorkerPrivateEvents filtered to
// WORKER_STATE_DOMAIN_CLOSE_OUTCOMES over local IPC inside a tab, or over an
// E2EE channel when reaching the Worker through the Hub. A subscription uses
// the channel that w already holds while that channel lives, so the close pays
// for one channel handshake. After that channel ends, subscriptions share a
// fresh channel pool for this watch, and the bootstrap of that subscription
// replays every outcome that the Worker still keeps.
func newCloseOutcomeWatch(peer control.Peer, w workerCall) closeOutcomeWatch {
	channels := newSharedWorkerChannels(peer)
	filter := streamevents.PrivateStreamFilter{
		Domains: []leapmuxv1.WorkerStateDomain{leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_CLOSE_OUTCOMES},
	}
	source := func(ctx context.Context, onEvent func(*leapmuxv1.WorkerPrivateEvent)) error {
		if w.openErr != nil {
			return w.openErr
		}
		var (
			tr      streamevents.PrivateTransport
			release = func() {}
		)
		switch {
		case w.ch != nil && w.ch.Context().Err() == nil:
			tr = streamevents.NewChannelTransport(w.ch, slog.Default())
		case channels != nil:
			ch, rel, err := channels.acquire(ctx, w.workerID)
			if err != nil {
				return err
			}
			tr = streamevents.NewChannelTransport(ch, slog.Default())
			release = rel
		default:
			var err error
			tr, release, err = openFilteredPrivateTransport(ctx, peer, w.workerID)
			if err != nil {
				return err
			}
		}
		defer release()

		stream, err := streamevents.OpenWorkerPrivateStream(ctx, tr, filter, streamevents.PrivateStreamHandlers{
			OnEvent: onEvent,
		})
		if err != nil {
			return err
		}
		defer func() {
			stream.Cancel()
			<-stream.Done()
		}()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-stream.Done():
			return inBandError(stream.EndErr())
		}
	}
	return closeOutcomeWatch{source: source, clock: quartz.NewReal()}
}

const (
	// closeOutcomeWaitTimerTag identifies the wait for the outcome of a close
	// to a test clock.
	closeOutcomeWaitTimerTag = "close-outcome-wait"
	// closeOutcomeResubscribeTimerTag identifies the delay before the watch
	// subscribes again after its stream ended.
	closeOutcomeResubscribeTimerTag = "close-outcome-resubscribe"
)

// errCloseOutcomeMissing reports a close whose outcome did not arrive within
// contracts.TabCloseClientWait. A Worker restart loses the outcome.
var errCloseOutcomeMissing = cli.Newf(cli.CodeUnavailable, "the Worker did not report the outcome of the close")

// dispatchWorkerClose sends the Worker-side CloseTab and returns the outcome of
// the close: the descendant subagents, the worktree removal outcome, and any
// structured partial failure.
//
// It subscribes before it sends the request, and the bootstrap of each
// subscription replays every outcome that the Worker keeps, so the outcome
// cannot pass unseen. When the stream ends, the watch subscribes again after a
// backoff. An outcome of another close_id belongs to another close, such as an
// earlier close of the same tab, and is ignored.
func dispatchWorkerClose(ctx context.Context, call workerCaller, watch closeOutcomeWatch, workerID, tabID string, tt leapmuxv1.TabType, action leapmuxv1.WorktreeAction) (*leapmuxv1.TabCloseOutcome, error) {
	if workerID == "" || tabcreation.IsArtifactViewerTabType(tt) {
		return nil, nil
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	closeID := uuid.NewString()
	outcomes := make(chan *leapmuxv1.TabCloseOutcome, 1)
	ended := make(chan bool, 1)
	subscribe := func() {
		go func() {
			// Stream teardown can return while the channel dispatcher is still
			// delivering an event. The backoff needs only a snapshot at teardown.
			var delivered atomic.Bool
			_ = watch.source(ctx, func(evt *leapmuxv1.WorkerPrivateEvent) {
				delivered.Store(true)
				if finished := evt.GetStateUpdate().GetTabCloseFinished(); finished.GetCloseId() == closeID && finished.GetOutcome() != nil {
					select {
					case outcomes <- finished.GetOutcome():
					default:
					}
				}
			})
			select {
			case ended <- delivered.Load():
			case <-ctx.Done():
			}
		}()
	}
	subscribe()
	// One RPC for every tab type. A FILE or IMAGE tab DOES have a worker-side
	// row: worker_tab_payloads, plus the worktree_tabs link that ref-counts its
	// worktree. Closing it drives the shared closeTabCommon flow, so
	// `--worktree=discard` actually removes the worktree and the link does not
	// linger as a strand for the orphan reconciler to sweep later. UNSPECIFIED
	// never reaches here -- the caller resolved a concrete tab before
	// dispatching -- and the worker refuses it.
	if err := call(leapmuxv1connect.WorkerTabServiceCloseTabProcedure,
		&leapmuxv1.CloseTabRequest{
			Tab:            &leapmuxv1.TabIdent{TabType: tt, TabId: tabID},
			WorktreeAction: action,
			CloseId:        closeID,
		},
		&leapmuxv1.CloseTabResponse{}); err != nil {
		return nil, err
	}
	wait := watch.clock.NewTimer(contracts.TabCloseClientWait, closeOutcomeWaitTimerTag)
	defer wait.Stop(closeOutcomeWaitTimerTag)
	backoff := newReconnectBackoff(activityReconnectInitial, activityReconnectMax)
	var resubscribe *quartz.Timer
	defer func() {
		if resubscribe != nil {
			resubscribe.Stop(closeOutcomeResubscribeTimerTag)
		}
	}()
	var resubscribed <-chan time.Time
	for {
		select {
		case outcome := <-outcomes:
			return outcome, nil
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-wait.C:
			return nil, errCloseOutcomeMissing
		case delivered := <-ended:
			resubscribe = watch.clock.NewTimer(backoff.afterSession(delivered), closeOutcomeResubscribeTimerTag)
			resubscribed = resubscribe.C
		case <-resubscribed:
			resubscribed = nil
			subscribe()
		}
	}
}
