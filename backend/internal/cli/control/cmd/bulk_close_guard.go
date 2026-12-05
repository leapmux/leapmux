package cmd

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"connectrpc.com/connect/v2"
	"golang.org/x/sync/errgroup"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/hub/crdt"
	"github.com/leapmux/leapmux/util/termsanitize"
)

// guardBulkCloseTabs checks active work and dirty or unpushed git checkouts for
// every tab in a bulk close over ONE concurrent per-Worker E2EE channel pass.
// Busy tabs take priority over dirty checkouts, and dirty checkouts take
// priority over probe failures. Any verification failure fails closed unless
// allowBusy is true.
//
// The Browser close rule runs first and whatever allowBusy says: an agent may
// close only a Browser tab that it owns. The Worker's inspection refuses the
// others with FailedPrecondition, which is a refusal, not a probe failure that
// --allow-busy overrides.
func guardBulkCloseTabs(printer *cli.Printer, cc *crdtCall, tabs []crdt.TabRef, allowBusy bool) error {
	if len(tabs) == 0 {
		return nil
	}
	if err := guardBrowserTabCloses(cc, tabs); err != nil {
		return err
	}
	if allowBusy {
		return nil
	}
	byWorker, order, workerless := groupTabsByWorker(tabs, cc.bs.State)

	var probeErrors []error
	for _, t := range workerless {
		if tabNeedsBusyProbe(t.TabType) {
			probeErrors = append(probeErrors, cli.Newf(cli.CodeUnavailable, "tab %s has no Worker to verify its activity", t.TabID))
		}
	}

	type workerGuardResult struct {
		busy       []tabBusyReason
		dirty      []tabBusyReason
		advisories []string
		probeErr   error
	}
	results := make([]workerGuardResult, len(order))
	var g errgroup.Group
	g.SetLimit(detailFanoutLimit)
	for i, workerID := range order {
		refs := byWorker[workerID]
		g.Go(func() error {
			chanErr := withBestEffortWorkerChannel(cc.ctx, cc.c, workerID, func(w workerCall) error {
				if w.openErr != nil {
					return w.openErr
				}
				var (
					busy          []tabBusyReason
					busyProbeErr  error
					dirty         []tabBusyReason
					advisories    []string
					dirtyProbeErr error
				)
				var wg errgroup.Group
				wg.Go(func() error {
					busy, busyProbeErr = inspectTabsBusyOnChannel(cc.ctx, w, refs)
					return nil
				})
				wg.Go(func() error {
					dirty, advisories, dirtyProbeErr = inspectTabsCloseDirtyOnChannel(cc.ctx, w, refs)
					return nil
				})
				_ = wg.Wait()
				results[i] = workerGuardResult{
					busy:       busy,
					dirty:      dirty,
					advisories: advisories,
					probeErr:   errors.Join(busyProbeErr, dirtyProbeErr),
				}
				return nil
			})
			if chanErr != nil {
				results[i].probeErr = fmt.Errorf("worker %s unreachable; cannot verify active tabs or uncommitted git changes: %w", cli.ShortID(workerID), chanErr)
			}
			return nil
		})
	}
	_ = g.Wait()

	var allBusy []tabBusyReason
	var allDirty []tabBusyReason
	for _, r := range results {
		allBusy = append(allBusy, r.busy...)
		allDirty = append(allDirty, r.dirty...)
		if r.probeErr != nil {
			probeErrors = append(probeErrors, r.probeErr)
		}
	}
	if len(allBusy) > 0 {
		return errTabBusyRefused(allBusy)
	}
	if len(allDirty) > 0 {
		return errTabBusyRefused(allDirty)
	}
	if err := busyCloseRefusal(nil, errors.Join(probeErrors...)); err != nil {
		return err
	}
	for _, result := range results {
		for _, advisory := range result.advisories {
			_ = printer.Notice("warning: %s", termsanitize.SingleLine(advisory))
		}
	}
	return nil
}

// guardBrowserTabCloses asks each Worker that hosts a Browser tab of the set
// whether this caller may close those tabs, and returns the first refusal. A
// Worker that cannot be reached raises no objection, as a single tab close
// treats it; any other failure of the question is left to the busy and dirty
// probes, which --allow-busy may override.
func guardBrowserTabCloses(cc *crdtCall, tabs []crdt.TabRef) error {
	var browserTabs []crdt.TabRef
	for _, t := range tabs {
		if t.TabType == leapmuxv1.TabType_TAB_TYPE_BROWSER {
			browserTabs = append(browserTabs, t)
		}
	}
	if len(browserTabs) == 0 {
		return nil
	}
	byWorker, order, _ := groupTabsByWorker(browserTabs, cc.bs.State)
	refusals := make([]error, len(order))
	var g errgroup.Group
	g.SetLimit(detailFanoutLimit)
	for i, workerID := range order {
		refs := byWorker[workerID]
		g.Go(func() error {
			_ = withBestEffortWorkerChannel(cc.ctx, cc.c, workerID, func(w workerCall) error {
				if w.openErr != nil {
					return w.openErr
				}
				if _, err := inspectTabsCloseOnChannel(cc.ctx, w, refs); connect.CodeOf(err) == connect.CodeFailedPrecondition {
					refusals[i] = err
				}
				return nil
			})
			return nil
		})
	}
	_ = g.Wait()
	for _, refusal := range refusals {
		if refusal != nil {
			return refusal
		}
	}
	return nil
}

// inspectTabsCloseOnChannel calls WorkerGitService.InspectTabsClose over an
// already-open Worker channel for all tabs in refs.
func inspectTabsCloseOnChannel(ctx context.Context, w workerCall, refs []crdt.TabRef) (*leapmuxv1.InspectTabsCloseResponse, error) {
	idents := make([]*leapmuxv1.TabIdent, 0, len(refs))
	for _, ref := range refs {
		idents = append(idents, &leapmuxv1.TabIdent{
			TabType: ref.TabType,
			TabId:   ref.TabID,
		})
	}
	resp := &leapmuxv1.InspectTabsCloseResponse{}
	if err := w.Call(ctx, leapmuxv1connect.WorkerGitServiceInspectTabsCloseProcedure, &leapmuxv1.InspectTabsCloseRequest{
		Tabs: idents,
	}, resp); err != nil {
		return nil, err
	}
	return resp, nil
}

// inspectTabsCloseDirtyOnChannel inspects all closing tabs on one Worker for
// uncommitted changes, unpushed commits, or a missing upstream ref. RPC
// errors and non-empty error_hint values are returned so callers fail closed.
func inspectTabsCloseDirtyOnChannel(ctx context.Context, w workerCall, refs []crdt.TabRef) ([]tabBusyReason, []string, error) {
	if len(refs) == 0 {
		return nil, nil, nil
	}
	resp, err := inspectTabsCloseOnChannel(ctx, w, refs)
	if err != nil {
		return nil, nil, fmt.Errorf("inspect git status for closing tabs: %w", err)
	}
	dirty, err := dirtyCloseReasonsFromInspection(resp.GetItems())
	return dirty, closeComparisonAdvisories(resp.GetItems()), err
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

// dirtyCloseReasonsFromInspection converts InspectTabsClose items from one
// Worker into deduplicated refusal reasons and probe errors. seenPath stays
// local to this Worker so identical paths on distinct Workers are verified
// independently.
func dirtyCloseReasonsFromInspection(items []*leapmuxv1.TabCloseInspection) ([]tabBusyReason, error) {
	var dirty []tabBusyReason
	var probeErrors []error
	seenPath := map[string]bool{}
	for _, item := range items {
		if item == nil {
			continue
		}
		tabID := item.GetTab().GetTabId()
		if hint := strings.TrimSpace(item.GetErrorHint()); hint != "" {
			probeErrors = append(probeErrors, cli.Newf(cli.CodeUnavailable, "cannot verify git status for tab %s: %s", tabID, hint))
			continue
		}
		if !item.GetShouldPrompt() {
			continue
		}
		parts := dirtyStateParts(item.GetGitState())
		if len(parts) == 0 {
			continue
		}
		pathKey := item.GetWorktreePath()
		if pathKey == "" {
			pathKey = item.GetWorkingDir()
		}
		if pathKey != "" {
			if seenPath[pathKey] {
				continue
			}
			seenPath[pathKey] = true
		}
		dirty = append(dirty, tabBusyReason{
			tabID:  tabID,
			detail: formatDirtyCheckoutDetail(item.GetBranchName(), pathKey, parts),
		})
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

func formatDirtyCheckoutDetail(branch, pathKey string, parts []string) string {
	label := "git checkout"
	if branch != "" {
		label = "branch " + branch
	}
	if pathKey != "" {
		label += " at " + pathKey
	}
	return label + " has " + strings.Join(parts, " and ")
}
