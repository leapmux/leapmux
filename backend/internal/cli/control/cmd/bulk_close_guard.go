package cmd

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"connectrpc.com/connect/v2"
	"golang.org/x/sync/errgroup"

	"github.com/leapmux/leapmux/channelwire"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/tabcreation"
	"github.com/leapmux/leapmux/util/termsanitize"
)

type bulkTabCloseReview struct {
	Checkouts    []*leapmuxv1.TabCloseCheckoutReview `json:"checkouts,omitempty"`
	BusyOverride bool                                `json:"busy_override,omitempty"`
}

type bulkCloseGuardOptions struct {
	allowBusy            bool
	keep                 bool
	allowArchivedBrowser bool
	skipGitInspect       bool
	// skipComputerClose leaves out the check of the Computer tabs. Set it for an
	// archived workspace: it holds no Computer session, and the Worker refuses each
	// check of its tabs.
	skipComputerClose bool
}

// guardBulkCloseTabs reviews the complete ordinary close set on each Worker.
// A Keep choice preserves dirty checkouts. The busy override allows the
// operation to proceed after reviewing busy, dirty, or unavailable results.
//
// Browser close refusals come from WorkerBrowserService.CheckBrowserClose and
// take precedence whatever allowBusy says: an agent may close only a Browser
// tab that it has permission and control to close. FailedPrecondition or
// PermissionDenied from CheckBrowserClose are refusals, not probe failures
// that --allow-busy overrides.
func guardBulkCloseTabs(printer *cli.Printer, lc *layoutCall, tabs []layoutTabRef, allowBusy, keep bool) (bulkTabCloseReview, error) {
	return guardBulkCloseTabsWithOptions(printer, lc, tabs, bulkCloseGuardOptions{
		allowBusy: allowBusy,
		keep:      keep,
	})
}

func guardBulkCloseTabsWithOptions(printer *cli.Printer, lc *layoutCall, tabs []layoutTabRef, opts bulkCloseGuardOptions) (bulkTabCloseReview, error) {
	if len(tabs) == 0 {
		return bulkTabCloseReview{}, nil
	}
	// Non-Git viewer tabs (image viewers, artifact viewers, and the artifact
	// library) have no process, checkout, or Worker close guard. Keep them in
	// the caller's canonical close batch without contacting their Workers for
	// busy/dirty probes.
	probeTabs := slices.DeleteFunc(slices.Clone(tabs), func(tab layoutTabRef) bool {
		return !tabcreation.TabTypeParticipatesInGit(tab.TabType) && tab.TabType != leapmuxv1.TabType_TAB_TYPE_COMPUTER
	})
	byWorker, order, workerless := groupTabsByWorker(probeTabs, lc.bs.State)

	var probeErrors []error
	for _, t := range workerless {
		probeErrors = append(probeErrors, cli.Newf(cli.CodeUnavailable, "tab %s has no Worker for close inspection", t.TabID))
	}

	type workerGuardResult struct {
		busy         []tabBusyReason
		review       *leapmuxv1.InspectTabsCloseResponse
		probeErr     error
		closeRefusal error
	}
	results := make([]workerGuardResult, len(order))
	var g errgroup.Group
	g.SetLimit(detailFanoutLimit)
	for i, workerID := range order {
		refs := byWorker[workerID]
		var browserTabIDs []string
		var computerTabIDs []string
		for _, ref := range refs {
			switch ref.TabType {
			case leapmuxv1.TabType_TAB_TYPE_BROWSER:
				browserTabIDs = append(browserTabIDs, ref.TabID)
			case leapmuxv1.TabType_TAB_TYPE_COMPUTER:
				computerTabIDs = append(computerTabIDs, ref.TabID)
			default:
			}
		}
		g.Go(func() error {
			chanErr := withBestEffortWorkerChannel(lc.ctx, lc.c, workerID, func(w workerCall) error {
				if w.openErr != nil {
					return w.openErr
				}
				result := &results[i]
				var busyErr, reviewErr, browserCloseErr, computerCloseErr error
				var wg errgroup.Group
				wg.Go(func() error {
					result.busy, busyErr = inspectTabsBusyOnChannel(lc.ctx, w, refs)
					return nil
				})
				if !opts.skipGitInspect {
					wg.Go(func() error {
						result.review, reviewErr = inspectTabsCloseOnChannel(lc.ctx, w, refs)
						return nil
					})
				}
				if len(browserTabIDs) > 0 {
					wg.Go(func() error {
						browserCloseErr = checkBrowserCloseOnChannel(lc.ctx, w, browserTabIDs)
						return nil
					})
				}
				if len(computerTabIDs) > 0 && !opts.skipComputerClose {
					wg.Go(func() error {
						computerCloseErr = checkComputerCloseOnChannel(lc.ctx, w, computerTabIDs, false)
						return nil
					})
				}
				_ = wg.Wait()
				if browserCloseErr != nil {
					if isBrowserCloseRefusal(browserCloseErr, opts.allowArchivedBrowser) {
						result.closeRefusal = browserCloseErr
					} else if opts.allowArchivedBrowser && isBrowserArchivedError(browserCloseErr) {
						browserCloseErr = nil
					}
				}
				if result.closeRefusal == nil && isComputerCloseRefusal(computerCloseErr) {
					result.closeRefusal = computerCloseErr
				}
				result.probeErr = errors.Join(busyErr, reviewErr, browserCloseErr, computerCloseErr)
				return nil
			})
			if chanErr != nil {
				results[i].probeErr = fmt.Errorf("cannot inspect tabs on Worker %s: %w", cli.ShortID(workerID), chanErr)
			}
			return nil
		})
	}
	_ = g.Wait()

	for _, result := range results {
		if result.closeRefusal != nil {
			return bulkTabCloseReview{}, result.closeRefusal
		}
	}

	var review bulkTabCloseReview
	var busy, dirty []tabBusyReason
	for i, result := range results {
		busy = append(busy, result.busy...)
		probeErrors = append(probeErrors, result.probeErr)
		review.Checkouts = append(review.Checkouts, result.review.GetCheckouts()...)
		reasons, inspectionErr := dirtyCloseReasonsFromReview(result.review)
		dirty = append(dirty, reasons...)
		probeErrors = append(probeErrors, inspectionErr)
		for _, checkout := range result.review.GetCheckouts() {
			_ = printer.Notice("Checkout %s on Worker %s (%s)", checkoutLabel(checkout), cli.ShortID(order[i]), enumToken(checkout.GetDisposition()))
			if hint := checkout.GetErrorHint(); hint != "" {
				_ = printer.Notice("warning: %s", termsanitize.SingleLine(hint))
			}
		}
		// Per-tab advisories can also describe a failure unrelated to a checkout.
		for _, advisory := range closeComparisonAdvisories(result.review.GetItems()) {
			_ = printer.Notice("warning: %s", termsanitize.SingleLine(advisory))
		}
	}

	var refusal error
	switch {
	case len(busy) > 0:
		refusal = errTabBusyRefused(busy)
	case !opts.keep && len(dirty) > 0:
		refusal = errTabBusyRefused(dirty)
	default:
		refusal = busyCloseRefusal(nil, errors.Join(probeErrors...))
	}
	if refusal != nil && opts.allowBusy {
		review.BusyOverride = true
		_ = printer.Notice("warning: --allow-busy overrides the close review. %s", termsanitize.SingleLine(refusal.Error()))
		refusal = nil
	}
	return review, refusal
}

func isBrowserArchivedError(err error) bool {
	var rpcErr *channelwire.RPCError
	return errors.As(err, &rpcErr) && rpcErr.Reason == leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_BROWSER_ARCHIVED
}

func isBrowserCloseRefusal(err error, allowArchivedBrowser bool) bool {
	switch connect.CodeOf(err) {
	case connect.CodeFailedPrecondition:
		return !allowArchivedBrowser || !isBrowserArchivedError(err)
	case connect.CodePermissionDenied:
		return true
	default:
		return false
	}
}

// checkBrowserCloseOnChannel calls WorkerBrowserService.CheckBrowserClose over
// an already-open Worker channel for the listed browser tab IDs.
func checkBrowserCloseOnChannel(ctx context.Context, w workerCall, tabIDs []string) error {
	if len(tabIDs) == 0 {
		return nil
	}
	var resp leapmuxv1.CheckBrowserCloseResponse
	return w.Call(ctx, leapmuxv1connect.WorkerBrowserServiceCheckBrowserCloseProcedure, &leapmuxv1.CheckBrowserCloseRequest{
		TabIds: tabIDs,
	}, &resp)
}

func isComputerCloseRefusal(err error) bool {
	if cliErr, ok := errors.AsType[*cli.Error](err); ok && cliErr.Code == cli.CodeComputerRefused {
		return true
	}
	switch connect.CodeOf(err) {
	case connect.CodeFailedPrecondition, connect.CodePermissionDenied:
		return true
	default:
		return false
	}
}

// checkComputerCloseOnChannel calls WorkerComputerService.CheckComputerClose over
// an already-open Worker channel for the listed Computer tab IDs.
func checkComputerCloseOnChannel(ctx context.Context, w workerCall, tabIDs []string, force bool) error {
	if len(tabIDs) == 0 {
		return nil
	}
	var resp leapmuxv1.CheckComputerCloseResponse
	if err := w.Call(ctx, leapmuxv1connect.WorkerComputerServiceCheckComputerCloseProcedure, &leapmuxv1.CheckComputerCloseRequest{
		TabIds: tabIDs, Force: force,
	}, &resp); err != nil {
		return computerWorkerError(err)
	}
	reason, active := strings.TrimSpace(resp.GetRefusalReason()), resp.GetActiveTabIds()
	if reason == "" && len(active) == 0 {
		return nil
	}
	// The reason already says which tab it is about.
	refusal := cli.Newf(cli.CodeComputerRefused, "%s", cmp.Or(reason, "The Computer tab is in use."))
	for _, tabID := range active {
		refusal = refusal.WithHint("close it anyway with: leapmux computer close --%s %s --force", computerTabFlag, tabID)
	}
	return refusal
}

func checkoutLabel(checkout *leapmuxv1.TabCloseCheckoutReview) string {
	path := termsanitize.SingleLine(checkout.GetCheckoutPath())
	branch := termsanitize.SingleLine(checkout.GetBranchName())
	if branch == "" {
		return path
	}
	return path + " (" + branch + ")"
}

// inspectTabsCloseOnChannel calls WorkerGitService.InspectTabsClose over an
// already-open Worker channel for all tabs in refs without preparing reviewed
// checkout actions.
func inspectTabsCloseOnChannel(ctx context.Context, w workerCall, refs []layoutTabRef) (*leapmuxv1.InspectTabsCloseResponse, error) {
	return inspectTabsCloseWithOptions(ctx, w, refs, false)
}

func inspectTabsCloseWithOptions(ctx context.Context, w workerCall, refs []layoutTabRef, prepareCheckoutActions bool) (*leapmuxv1.InspectTabsCloseResponse, error) {
	idents := make([]*leapmuxv1.TabIdent, 0, len(refs))
	for _, ref := range refs {
		if !tabcreation.TabTypeParticipatesInGit(ref.TabType) {
			continue
		}
		idents = append(idents, &leapmuxv1.TabIdent{
			TabType: ref.TabType,
			TabId:   ref.TabID,
		})
	}
	resp := &leapmuxv1.InspectTabsCloseResponse{}
	if len(idents) == 0 {
		return resp, nil
	}
	if err := w.Call(ctx, leapmuxv1connect.WorkerGitServiceInspectTabsCloseProcedure, &leapmuxv1.InspectTabsCloseRequest{
		Tabs:                   idents,
		PrepareCheckoutActions: prepareCheckoutActions,
	}, resp); err != nil {
		return nil, err
	}
	return resp, nil
}

func closeComparisonAdvisories(items []*leapmuxv1.TabCloseInspection) []string {
	var advisories []string
	seen := map[string]bool{}
	for _, item := range items {
		hint := strings.TrimSpace(item.GetAdvisoryHint())
		if hint == "" {
			continue
		}
		label := item.GetWorkingDir()
		if label == "" {
			label = item.GetTab().GetTabId()
		}
		if !seen[label] {
			advisories = append(advisories, fmt.Sprintf("%s (%s)", hint, label))
			seen[label] = true
		}
	}
	return advisories
}

// dirtyCloseReasonsFromReview reads the complete set of checkouts. A tab can
// appear in more than one checkout, so its summary can omit a last reference.
func dirtyCloseReasonsFromReview(review *leapmuxv1.InspectTabsCloseResponse) ([]tabBusyReason, error) {
	var dirty []tabBusyReason
	var probeErrors []error
	for _, item := range review.GetItems() {
		if hint := strings.TrimSpace(item.GetErrorHint()); hint != "" {
			probeErrors = append(probeErrors, cli.Newf(cli.CodeUnavailable, "cannot verify Git status for tab %s: %s", item.GetTab().GetTabId(), hint))
		}
	}
	for _, checkout := range review.GetCheckouts() {
		disposition := checkout.GetDisposition()
		path := checkout.GetCheckoutPath()
		if disposition == leapmuxv1.TabCloseCheckoutDisposition_TAB_CLOSE_CHECKOUT_DISPOSITION_UNVERIFIED {
			probeErrors = append(probeErrors, cli.Newf(cli.CodeUnavailable, "cannot verify Git status for checkout %s: %s", path, checkout.GetErrorHint()))
		}
		if disposition != leapmuxv1.TabCloseCheckoutDisposition_TAB_CLOSE_CHECKOUT_DISPOSITION_LAST_REVIEW_REQUIRED {
			continue
		}
		parts := dirtyStateParts(checkout.GetGitState())
		forceReasons := extraWorktreeForceReasons(checkout.GetGitState(), keptWorktreeForceReasons(checkout.GetWorktreeRemovalVerdict().GetForceRequired()))
		if len(parts) > 0 || len(forceReasons) > 0 {
			var tabID string
			if tabs := checkout.GetTabs(); len(tabs) > 0 {
				tabID = tabs[0].GetTabId()
			}
			dirty = append(dirty, tabBusyReason{tabID: tabID, detail: formatDirtyCheckoutDetail(checkout.GetBranchName(), path, parts, forceReasons)})
		}
	}
	return dirty, errors.Join(probeErrors...)
}

func dirtyStateParts(gs *leapmuxv1.BranchGitState) []string {
	if !gs.GetHasUncommittedChanges() && gs.GetComparison().GetAheadCount() == 0 && !gs.GetRemoteBranchMissing() {
		return nil
	}
	var parts []string
	if gs.GetHasUncommittedChanges() {
		parts = append(parts, "uncommitted changes")
	}
	return append(parts, commitComparisonDetails(gs)...)
}

func commitComparisonDetails(gs *leapmuxv1.BranchGitState) []string {
	if gs == nil {
		return nil
	}
	var details []string
	if gs.GetRemoteBranchMissing() {
		details = append(details, "missing upstream ref")
	}
	comparison := gs.GetComparison()
	countResult, ok := comparison.GetResult().(*leapmuxv1.GitCommitComparison_AheadCount)
	if !ok {
		return append(details, unavailableCommitComparisonDetail(comparison.GetUnavailable()))
	}
	count := int(countResult.AheadCount)
	if comparison.GetBasis() == leapmuxv1.GitCommitComparisonBasis_GIT_COMMIT_COMPARISON_BASIS_FETCHED_ORIGIN {
		if count > 0 || gs.GetRemoteBranchMissing() {
			details = append(details, pluralize(count, "commit")+" absent from fetched origin refs")
		}
	} else if count > 0 {
		details = append(details, pluralize(count, "unpushed commit"))
	}
	return details
}

func unavailableCommitComparisonDetail(failure leapmuxv1.GitCommitComparisonFailure) string {
	switch failure {
	case leapmuxv1.GitCommitComparisonFailure_GIT_COMMIT_COMPARISON_FAILURE_NO_ORIGIN:
		return "commit comparison unavailable because origin is not configured"
	case leapmuxv1.GitCommitComparisonFailure_GIT_COMMIT_COMPARISON_FAILURE_NO_FETCHED_ORIGIN_REFS:
		return "commit comparison unavailable because there are no fetched origin refs"
	case leapmuxv1.GitCommitComparisonFailure_GIT_COMMIT_COMPARISON_FAILURE_CONFIGURATION:
		return "commit comparison unavailable because Git configuration could not be read"
	case leapmuxv1.GitCommitComparisonFailure_GIT_COMMIT_COMPARISON_FAILURE_UPSTREAM:
		return "commit comparison unavailable because the upstream could not be read"
	case leapmuxv1.GitCommitComparisonFailure_GIT_COMMIT_COMPARISON_FAILURE_FETCHED_ORIGIN_REFS:
		return "commit comparison unavailable because fetched origin refs could not be read"
	case leapmuxv1.GitCommitComparisonFailure_GIT_COMMIT_COMPARISON_FAILURE_HISTORY:
		return "commit comparison unavailable because Git could not count commits"
	default:
		return "commit comparison unavailable"
	}
}

// keptWorktreeForceReasons returns the force-removal reasons that also matter
// to a close that keeps the worktree. Such a close deletes no commit, so the
// commits that a removal loses must not stop it.
func keptWorktreeForceReasons(force *leapmuxv1.WorktreeRemovalForceReasons) []string {
	loss := force.GetCommitLoss()
	if loss == nil {
		return force.GetReasons()
	}
	return slices.DeleteFunc(slices.Clone(force.GetReasons()), func(reason string) bool { return reason == loss.GetReason() })
}

// extraWorktreeForceReasons returns non-empty force-removal reasons that are
// not already covered by GitState.HasUncommittedChanges.
func extraWorktreeForceReasons(gs *leapmuxv1.BranchGitState, reasons []string) []string {
	var extra []string
	hasDirty := gs.GetHasUncommittedChanges()
	for _, reason := range reasons {
		reason = strings.TrimSpace(reason)
		if reason == "" {
			continue
		}
		if hasDirty && reason == "The worktree has uncommitted or untracked changes" {
			continue
		}
		extra = append(extra, reason)
	}
	return extra
}

func formatDirtyCheckoutDetail(branch, pathKey string, parts, forceReasons []string) string {
	label := "git checkout"
	if branch != "" {
		label = "branch " + branch
	}
	if pathKey != "" {
		label += " at " + pathKey
	}
	switch {
	case len(parts) > 0 && len(forceReasons) > 0:
		return label + " has " + strings.Join(parts, " and ") + "; " + strings.Join(forceReasons, "; ")
	case len(parts) > 0:
		return label + " has " + strings.Join(parts, " and ")
	default:
		return label + ": " + strings.Join(forceReasons, "; ")
	}
}
