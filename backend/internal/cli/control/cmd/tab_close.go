package cmd

import (
	"context"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"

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
	"github.com/leapmux/leapmux/internal/hub/crdt"
	"github.com/leapmux/leapmux/internal/tabcreation"
	"github.com/leapmux/leapmux/util/pathutil"
	"github.com/leapmux/leapmux/util/termsanitize"
)

const layoutOnlyFlag = "layout-only"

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
		Long:        short + ". Closing a parent also closes all of its child tabs. Use --worktree keep to close a subtree. Push and discard apply to a single tab only. Discard deletes the worktree and its branch; pass --force with --worktree discard when the worktree has uncommitted changes, initialized submodules, nested checkouts, or uninspected filters. An owner can use --layout-only to remove a stale tab and detach its direct children after the Hub confirms that its Worker is deregistered.",
		Mutates:     true,
		Destructive: true,
		Examples: []cli.Example{
			{Command: "leapmux " + noun + " close 87a19d5f"},
			{Comment: "Close the last tab of a worktree and keep the worktree.", Command: "leapmux " + noun + " close 87a19d5f --worktree keep"},
		},
		Flags: func(fs *pflag.FlagSet) {
			addTabCloseWorktreeFlags(fs, "choose what to do when the close reaches the last tab on a checkout. Use keep for child tabs")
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

// runTabCloseFor tombstones a tab via UserCRDT.SubmitOps and dispatches
// worker-side teardown (CloseTab). It resolves the targets, and closeTabs
// runs the rest.
// The hub's remove-wins semantics mean the tab id is dead afterward;
// recreating at the UI level mints a fresh id.
//
// --worktree governs what happens to a tab's git worktree when this
// is the last tab on that worktree (mirrors the frontend's last-tab
// close dialog):
//
//   - keep    — close the tab, leave the worktree directory intact.
//   - push    — git push (creating a WIP commit if dirty) first, then
//     close. Worktree directory is kept.
//   - discard — close the tab AND remove the worktree directory.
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
	targets := inv.Variadic(kind.String())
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
	// allowSelf permits a close of the tab that runs the command.
	allowSelf bool
	// allowBusy permits a close of a tab whose work is in progress.
	allowBusy bool
	// layoutOnly removes a stale tab from the layout without contacting its Worker.
	layoutOnly bool
}

// closeTabs closes resolved, the tabs that a close command already resolved
// with their workspaces, tiles, Workers and types. It runs the self-target
// guard of every tab first, then the CRDT bootstrap and its preflight, the
// worktree preflight of a batch, and the close of each tab on its Worker.
// `tab close`, `agent close`, `terminal close` and `browser close` share it.
func closeTabs(inv *cli.Invocation, s *session, resolved []tabTarget, opts tabCloseOptions) (any, error) {
	wt, force, allowSelf, allowBusy, layoutOnly := opts.worktree, opts.force, opts.allowSelf, opts.allowBusy, opts.layoutOnly
	if force && wt != closeWorktreeDiscard {
		return nil, cli.Usagef("--force requires --worktree discard")
	}

	// Evaluate safety guards across every target before opening the CRDT or
	// closing any tab, so a later self-target refusal never destroys earlier
	// targets in the same batch.
	workspaceIDs := make([]string, 0, len(resolved))
	for _, got := range resolved {
		if err := guardTabClose(got.ID, allowSelf); err != nil {
			return nil, err
		}
		if got.Type == leapmuxv1.TabType_TAB_TYPE_UNSPECIFIED {
			return nil, cli.Newf(cli.CodeNotFound, "the hub reports no type for tab %s", got.ID)
		}
		if wt == closeWorktreeDiscard && !tabcreation.TabTypeParticipatesInGit(got.Type) {
			return nil, cli.Usagef("cannot discard: this tab is not eligible to delete a linked worktree")
		}
		workspaceIDs = append(workspaceIDs, got.WorkspaceID)
	}
	cc, err := s.openCRDT(workspaceIDs...)
	if err != nil {
		return nil, err
	}
	for _, got := range resolved {
		if err := preflightTab(cc.bs.State, got.WorkspaceID, got.ID, got.Type); err != nil {
			return nil, err
		}
	}
	if layoutOnly {
		if len(resolved) != 1 {
			return nil, cli.Usagef("--layout-only requires one stale tab")
		}
		return closeLostWorkerTab(s, cc, resolved[0])
	}
	seeds := make([]crdt.TabRef, 0, len(resolved))
	for _, got := range resolved {
		seeds = append(seeds, crdt.TabRef{TabType: got.Type, TabID: got.ID})
	}
	topology := freezeTabClose(cc.bs.State, seeds)
	if len(resolved) > 1 && (wt == closeWorktreePush || wt == closeWorktreeDiscard) {
		return nil, cli.Usagef("--worktree %s applies to a single tab only", wt).
			WithHint("pass --worktree keep and use the Git commands for individual checkouts")
	}
	if topology.cascade() || len(resolved) > 1 {
		nativeHints := addNativeCloseDescendants(s, cc.bs.State, resolved, &topology)
		return closePlannedTabs(s, cc, topology, nativeHints, wt, allowSelf, allowBusy)
	}

	target := resolved[0]
	if len(topology.ordinary) == 0 {
		if wt == closeWorktreePush || wt == closeWorktreeDiscard {
			return nil, cli.Usagef("--worktree %s requires an ordinary tab", wt)
		}
		return closeNativeTranscript(s, cc, target)
	}
	if target.Type == leapmuxv1.TabType_TAB_TYPE_ARTIFACT {
		result, err := closeArtifactTabInLayout(cc, target.ID, topology)
		if err != nil {
			return nil, err
		}
		s.invalidateLocatedTab(target.ID)
		return result, nil
	}
	var result *tabCloseResult
	err = withBestEffortWorkerChannel(s.ctx, s.c, target.WorkerID, func(w workerCall) error {
		var closeErr error
		result, closeErr = closeTabOnWorker(s.ctx, w, cc, target, topology, opts)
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
		if _, err := fmt.Fprintf(w, "warning: worker teardown error: %s\n", termsanitize.SingleLine(r.WorkerCloseError)); err != nil {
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

func closeArtifactTabInLayout(cc *crdtCall, tabID string, topology tabCloseTopology) (*tabCloseResult, error) {
	kind := leapmuxv1.TabType_TAB_TYPE_ARTIFACT
	if err := cc.submitCloseBatch(topology.batch(cc.bs, nil)); err != nil {
		return nil, err
	}
	return &tabCloseResult{ID: tabID, Type: resolve.TabTypeWireName(kind), Status: "closed", Tombstoned: true}, nil
}

// closeTabOnWorker runs the close from the inspect to the result, and it
// makes every worker call on w.
//
// w is valid only inside the body of withBestEffortWorkerChannel, which closes
// the shared channel when it returns. A parameter keeps each use inside that
// body, where a variable outside the body would allow a call after the close.
func closeTabOnWorker(ctx context.Context, w workerCall, cc *crdtCall, got tabTarget, topology tabCloseTopology, opts tabCloseOptions) (*tabCloseResult, error) {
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

	var (
		review    *leapmuxv1.InspectTabsCloseResponse
		reviewErr error
		checkout  *leapmuxv1.TabCloseCheckoutReview
		err       error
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
		if checkout.GetReviewedPush().GetSelectionId() == "" {
			reason := strings.TrimSpace(checkout.GetReviewedPushUnavailableReason())
			if reason == "" {
				reason = "the Worker could not prepare a reviewed push selection"
			}
			return nil, cli.Usagef("cannot push: %s", reason).
				WithHint("the requested Git push did not run")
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
			reviewedPush := checkout.GetReviewedPush()
			pushDir := reviewedPush.GetWorkingDir()
			if pushDir == "" {
				pushDir = checkout.GetCheckoutPath()
			}
			selectionID := reviewedPush.GetSelectionId()
			var pushResp leapmuxv1.PushBranchResponse
			if err := callWorker(leapmuxv1connect.WorkerGitServicePushBranchProcedure, &leapmuxv1.PushBranchRequest{
				WorkingDir:              pushDir,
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

	if err := cc.submitCloseBatch(topology.batch(cc.bs, nil)); err != nil {
		switch push {
		case "confirmed":
			return nil, cli.FromError(err).WithHint("the requested Git push completed before the layout close was checked")
		case "skipped":
			return nil, cli.FromError(err).WithHint("the requested Git push did not run")
		}
		return nil, err
	}

	// Worker-side teardown always passes WORKTREE_ACTION_KEEP. Reviewed worktree
	// deletion runs afterwards through WorkerGitService.RemoveReviewedWorktree
	// using the checkout review's removal_selection_id so tracked and untracked
	// linked worktrees share one verification path.
	closeResp, closeErr := dispatchWorkerClose(ctx, callWorker, newCloseOutcomeWatch(cc.c, w), got.WorkerID, got.ID, tt, leapmuxv1.WorktreeAction_WORKTREE_ACTION_KEEP)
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

var tabCloseWorktreeMap = map[string]tabCloseWorktree{
	"keep":    closeWorktreeKeep,
	"push":    closeWorktreePush,
	"discard": closeWorktreeDiscard,
}

func addTabCloseWorktreeFlags(fs *pflag.FlagSet, worktreeHelp string) {
	fs.String("worktree", "", worktreeHelp)
	cli.SetEnum(fs, "worktree", "keep", "push", "discard")
	cli.SetFlagGroup(fs, "worktree", "Worktree")
	fs.Bool("force", false, "force worktree removal when discarding a dirty worktree or one with initialized submodules, nested checkouts, or uninspected filters")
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
	choices := "keep|push"
	if r.GetTarget() == leapmuxv1.LastTabCloseTarget_LAST_TAB_CLOSE_TARGET_WORKTREE {
		choices += "|discard"
	}
	if r.GetTarget() == leapmuxv1.LastTabCloseTarget_LAST_TAB_CLOSE_TARGET_WORKTREE &&
		r.GetWorktreeRemovalVerdict().GetBlockedReason() == "" &&
		len(r.GetWorktreeRemovalVerdict().GetForceRequired().GetReasons()) > 0 {
		return cli.Usagef("%s", lastTabPromptMessage(r)).
			WithHint("pass --worktree=%s (add --force with --worktree discard) to say what happens to it", choices)
	}
	return cli.Usagef("%s", lastTabPromptMessage(r)).
		WithHint("pass --worktree=%s to say what happens to it", choices)
}

// lastTabPromptMessage describes what the close would lose. Mirrors the
// frontend dialog body: worktree path / branch name / diff stats /
// unpushed commit count / force-removal reasons, in plain text.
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
	details = append(details, extraWorktreeForceReasons(gs, r.GetWorktreeRemovalVerdict().GetForceRequired().GetReasons())...)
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
			WithHint("pass --force with --worktree discard to remove it anyway, or --worktree keep to close the tab")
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

// closeBatchOps builds the ops a `tab close` submits: the subagent tabs that go
// with this one, then the tab itself.
//
// The ORDER is the point, and it is why the inspect reports the subtree at all.
// A client that learned the ids only from the outcome of the close would have to
// tombstone the parent first and the children a round trip later; every peer
// would then promote the orphaned children to top-level rows claiming a lineage
// the user can no longer see, for as long as the worker teardown takes -- which
// for a close that removes a worktree is seconds.
//
// ONE batch, so the two land together on every peer. `subagentTombstoneOps`
// keeps only the ids this account holds a live tab for, which is what makes one
// batch safe: a never-opened subagent would otherwise reject the batch and take
// the parent's own tombstone down with it.
func closeBatchOps(bs *CRDTBootstrap, tt leapmuxv1.TabType, tabID string, descendantIDs []string) []*leapmuxv1.CrdtOp {
	return append(subagentTombstoneOps(bs, descendantIDs), opTombstoneTab(bs, tt, tabID))
}

// subagentTombstoneOps turns the worker's descendant-agent list into one
// TombstoneTab op per subagent tab that this account actually HAS.
//
// The filter is not an optimization. The worker answers from the `agents`
// table, where a row exists for every subagent the provider ever spawned --
// `EnsureChildAgent` creates one on first sight of a spawn span, whether or not
// anyone opened that transcript as a tab. The hub resolves a tombstone's
// workspace through the tab record, so an id it has no record for resolves to
// none and the batch is rejected as UNKNOWN_WORKSPACE -- which is fatal for the
// WHOLE batch, not just that op. Unfiltered, one never-opened subagent would
// therefore leave every REAL subagent tab open and report a close failure. An
// already-tombstoned id fails the same way, so this drops those too.
//
// Every id it keeps is an AGENT tab: a subagent IS an agent, and its agent id
// is its tab id. A different type here would tombstone a terminal or file tab
// that happens to share the id, which is why this does not take the type from
// the tab being closed. Separate from the caller so that stays true under test.
func subagentTombstoneOps(bs *CRDTBootstrap, subagentIDs []string) []*leapmuxv1.CrdtOp {
	if len(subagentIDs) == 0 {
		return nil
	}
	tabs := bs.State.GetTabs()
	ops := make([]*leapmuxv1.CrdtOp, 0, len(subagentIDs))
	for _, id := range subagentIDs {
		rec, ok := tabs[id]
		if !ok || rec == nil || !crdt.HLCIsZero(rec.GetTombstoneAt()) {
			continue
		}
		ops = append(ops, opTombstoneTab(bs, leapmuxv1.TabType_TAB_TYPE_AGENT, id))
	}
	return ops
}

// closeOutcomeWatch reads a Worker's private events for the outcome of a
// background close. CloseTab replies before the close ends, and the Worker
// reports the outcome as TabCloseFinished with the request's close_id.
type closeOutcomeWatch struct {
	source workerPrivateSource
	clock  quartz.Clock
}

// newCloseOutcomeWatch builds the watch of a close that w sends to its Worker
// through peer. It reads the private events as `leapmux events` does: over
// local IPC inside a tab, or over an E2EE channel when it reaches the Worker
// through the Hub. A subscription uses the channel that w already holds while
// that channel lives, so the close pays for one channel handshake. A channel
// ends with its connection, so after it ended, a subscription goes through
// channels of its own that the subscriptions of the watch share, and the
// bootstrap of that subscription replays the outcome that the Worker keeps.
func newCloseOutcomeWatch(peer control.Peer, w workerCall) closeOutcomeWatch {
	fresh := workerPrivateSourceOf(peer, w.workerID, newSharedWorkerChannels(peer))
	source := func(ctx context.Context, onEvent func(*leapmuxv1.WorkerPrivateEvent)) error {
		if w.openErr != nil {
			return w.openErr
		}
		if w.ch == nil || w.ch.Context().Err() != nil {
			return fresh(ctx, onEvent)
		}
		payload, err := proto.Marshal(&leapmuxv1.WatchWorkerPrivateEventsRequest{})
		if err != nil {
			return err
		}
		return readPrivateEventsOnChannel(ctx, w.ch, payload, privateEventDecoder(onEvent))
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
	if workerID == "" || tt == leapmuxv1.TabType_TAB_TYPE_ARTIFACT {
		return nil, nil
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	closeID := uuid.NewString()
	outcomes := make(chan *leapmuxv1.TabCloseOutcome, 1)
	type session struct{ delivered bool }
	ended := make(chan session, 1)
	subscribe := func() {
		go func() {
			delivered := false
			_ = watch.source(ctx, func(evt *leapmuxv1.WorkerPrivateEvent) {
				delivered = true
				if finished := evt.GetTabCloseFinished(); finished.GetCloseId() == closeID && finished.GetOutcome() != nil {
					select {
					case outcomes <- finished.GetOutcome():
					default:
					}
				}
			})
			select {
			case ended <- session{delivered: delivered}:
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
		case previous := <-ended:
			resubscribe = watch.clock.NewTimer(backoff.afterSession(previous.delivered), closeOutcomeResubscribeTimerTag)
			resubscribed = resubscribe.C
		case <-resubscribed:
			resubscribed = nil
			subscribe()
		}
	}
}
