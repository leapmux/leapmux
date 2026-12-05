package service

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/util/pathutil"
)

type closeCheckoutGroup struct {
	info *gitPathInfo
	row  *leapmuxv1.TabCloseCheckoutReview
	dirs []string
}

func (svc *Service) inspectCloseCheckouts(ctx context.Context, tabs []*leapmuxv1.TabIdent, owner userid.UserID, prepare bool) ([]*leapmuxv1.TabCloseCheckoutReview, error) {
	if len(tabs) == 0 {
		return nil, nil
	}
	live, err := svc.liveWorktreeTabs(ctx)
	if err != nil {
		return nil, err
	}
	closing := make(map[ownedTabKey]*leapmuxv1.TabIdent, len(tabs))
	for _, tab := range tabs {
		closing[newOwnedTabKey(tab.GetTabType(), tab.GetTabId(), owner.String())] = tab
	}
	probe := newBranchInfoProbe(branchProbeConcurrency)
	groups := make(map[closeSnapshotKey]*closeCheckoutGroup)
	var survivorDirs []string
	for _, tab := range live {
		if _, selected := closing[tab.key]; !selected && tab.workingDir != "" {
			survivorDirs = append(survivorDirs, tab.workingDir)
		}
		ident, selected := closing[tab.key]
		if !selected || tab.err != nil {
			continue
		}
		dirs := []string{tab.workingDir}
		if tab.linkDir != tab.workingDir {
			dirs = append(dirs, tab.linkDir)
		}
		for _, dir := range dirs {
			if dir == "" {
				continue
			}
			info, err := probe.lookup(ctx, dir)
			if err != nil {
				if errors.Is(err, errNotGitRepo) {
					continue
				}
				key := closeSnapshotKey{commitDir: dir}
				group := groups[key]
				if group == nil {
					group = &closeCheckoutGroup{row: &leapmuxv1.TabCloseCheckoutReview{
						CheckoutPath: dir, Disposition: leapmuxv1.TabCloseCheckoutDisposition_TAB_CLOSE_CHECKOUT_DISPOSITION_UNVERIFIED,
						ErrorHint: fmt.Sprintf("Could not read the checkout for tab %s", tab.key.tabID),
					}}
					groups[key] = group
				}
				group.row.Tabs = append(group.row.Tabs, ident)
				continue
			}
			key := closeSnapshotKey{commitDir: pathutil.Canonicalize(info.TopLevel), branch: info.BranchName}
			group := groups[key]
			if group == nil {
				target := leapmuxv1.LastTabCloseTarget_LAST_TAB_CLOSE_TARGET_BRANCH
				if info.IsWorktree {
					target = leapmuxv1.LastTabCloseTarget_LAST_TAB_CLOSE_TARGET_WORKTREE
				}
				group = &closeCheckoutGroup{
					info: info, row: &leapmuxv1.TabCloseCheckoutReview{
						Target: target, CheckoutPath: info.TopLevel, RepoRoot: info.RepoRoot, BranchName: branchOrShortSHA(info),
					},
				}
				groups[key] = group
			}
			if !slices.Contains(group.row.Tabs, ident) {
				group.row.Tabs = append(group.row.Tabs, ident)
			}
			if dir == tab.workingDir && !slices.Contains(group.dirs, dir) {
				group.dirs = append(group.dirs, dir)
			}
		}
	}
	keys := make([]closeSnapshotKey, 0, len(groups))
	for key := range groups {
		keys = append(keys, key)
	}
	slices.SortFunc(keys, func(a, b closeSnapshotKey) int {
		if cmp := strings.Compare(a.commitDir, b.commitDir); cmp != 0 {
			return cmp
		}
		return strings.Compare(a.branch, b.branch)
	})
	out := make([]*leapmuxv1.TabCloseCheckoutReview, 0, len(groups))
	for _, key := range keys {
		group := groups[key]
		if group.info != nil {
			svc.reviewCloseCheckout(ctx, owner, group, live, closing, survivorDirs, probe, prepare)
		}
		out = append(out, group.row)
	}
	return out, nil
}

func (svc *Service) reviewCloseCheckout(ctx context.Context, owner userid.UserID, group *closeCheckoutGroup, live []liveWorktreeTab, closing map[ownedTabKey]*leapmuxv1.TabIdent, survivorDirs []string, probe *branchInfoProbe, prepare bool) {
	row, info := group.row, group.info
	const (
		unknown  = leapmuxv1.TabCloseCheckoutDisposition_TAB_CLOSE_CHECKOUT_DISPOSITION_UNVERIFIED
		inUse    = leapmuxv1.TabCloseCheckoutDisposition_TAB_CLOSE_CHECKOUT_DISPOSITION_STILL_IN_USE
		review   = leapmuxv1.TabCloseCheckoutDisposition_TAB_CLOSE_CHECKOUT_DISPOSITION_LAST_REVIEW_REQUIRED
		noAction = leapmuxv1.TabCloseCheckoutDisposition_TAB_CLOSE_CHECKOUT_DISPOSITION_LAST_NO_ACTION
	)
	if info.IsWorktree {
		dependencies, other, err := closeCheckoutReferences(ctx, info.TopLevel, live, closing)
		if err != nil {
			row.Disposition, row.ErrorHint = unknown, "The Worker could not verify the checkout's live references"
			return
		}
		row.Tabs = dependencies
		tracked, err := svc.Queries.GetWorktreeByPath(ctx, pathutil.Canonicalize(info.TopLevel))
		if err == nil {
			row.WorktreeId = tracked.ID
		} else if !errors.Is(err, sql.ErrNoRows) {
			row.Disposition, row.ErrorHint = unknown, "The Worker could not read the checkout's tracking information"
			return
		}
		if other {
			row.Disposition = inUse
			return
		}
		if err := svc.checkRetiringWorktreeTabs(ctx, info.TopLevel); err != nil {
			row.Disposition, row.ErrorHint = unknown, err.Error()
			return
		}
		row.Disposition = review
	} else {
		if hasOtherNonWorktreeTabInDirs(ctx, survivorDirs, probe, info.CommonDir, info.BranchName) {
			row.Disposition = inUse
			return
		}
		row.Disposition = noAction
	}
	if err := svc.checkSafeCheckoutReads(ctx, info.TopLevel); err != nil {
		if !info.IsWorktree {
			row.Disposition = unknown
		} else {
			row.WorktreeRemovalBlockedReason = err.Error()
		}
		row.ErrorHint = "The Worker could not safely inspect changes in this checkout"
		return
	}
	if info.IsWorktree {
		if err := svc.checkReviewedRemoval(ctx, info); err != nil {
			row.WorktreeRemovalBlockedReason = err.Error()
		}
	}
	snapshot, pushErr, err := gatherCloseSnapshot(ctx, info.TopLevel, info.BranchName)
	if err != nil {
		row.Disposition, row.ErrorHint = unknown, "The Worker could not inspect changes in this checkout"
		return
	}
	if pushErr != nil {
		row.ErrorHint = commitComparisonAdvisory(pushErr)
	}
	row.GitState = snapshot.toProto(info.BranchName)
	if snapshot.needsCloseWarning() {
		row.Disposition = review
	}
	if !prepare {
		return
	}
	if info.IsWorktree && row.WorktreeRemovalBlockedReason == "" {
		id, err := svc.prepareWorktreeRemoval(ctx, owner, info)
		if err != nil {
			row.WorktreeRemovalBlockedReason = err.Error()
		} else {
			row.RemovalSelectionId = id
		}
	}
	if !row.GitState.GetCanPush() || row.Disposition != review {
		return
	}
	for _, dir := range group.dirs {
		allowed, err := svc.userOwnsLiveTabInDir(ctx, owner, dir)
		if err != nil || !allowed {
			continue
		}
		row.ReviewedPush, _ = svc.prepareReviewedPush(ctx, owner, dir, info)
		if row.ReviewedPush != nil {
			break
		}
	}
}

func closeCheckoutReferences(ctx context.Context, checkout string, live []liveWorktreeTab, closing map[ownedTabKey]*leapmuxv1.TabIdent) ([]*leapmuxv1.TabIdent, bool, error) {
	dirs := make([]string, 0, 2*len(live))
	for _, tab := range live {
		if tab.err != nil {
			return nil, false, tab.err
		}
		dirs = append(dirs, tab.workingDir, tab.linkDir)
	}
	matches, err := matchPhysicalWorktreeReferences(ctx, checkout, dirs)
	if err != nil {
		return nil, false, err
	}
	var dependencies []*leapmuxv1.TabIdent
	stillInUse := false
	for _, tab := range live {
		if !matches[tab.workingDir] && !matches[tab.linkDir] {
			continue
		}
		if ident := closing[tab.key]; ident != nil {
			dependencies = append(dependencies, ident)
		} else {
			stillInUse = true
		}
	}
	slices.SortFunc(dependencies, func(a, b *leapmuxv1.TabIdent) int {
		return strings.Compare(a.GetTabId(), b.GetTabId())
	})
	return dependencies, stillInUse, nil
}

func (svc *Service) closeCheckoutInspections(ctx context.Context, owner string, tabs []*leapmuxv1.TabIdent, checkouts []*leapmuxv1.TabCloseCheckoutReview) *leapmuxv1.InspectTabsCloseResponse {
	index := make(map[tabTypeIDKey][]*leapmuxv1.TabCloseCheckoutReview)
	for _, checkout := range checkouts {
		for _, tab := range checkout.GetTabs() {
			key := tabTypeIDKey{tabType: tab.GetTabType(), tabID: tab.GetTabId()}
			index[key] = append(index[key], checkout)
		}
	}
	items := make([]*leapmuxv1.TabCloseInspection, 0, len(tabs))
	for _, tab := range tabs {
		item := &leapmuxv1.TabCloseInspection{Tab: tab}
		items = append(items, item)
		key := tabTypeIDKey{tabType: tab.GetTabType(), tabID: tab.GetTabId()}
		working, err := svc.getTabWorkingDir(ctx, key.tabType, key.tabID, owner)
		if err != nil && !errors.Is(err, errNoTabWorkingDir) && !errors.Is(err, sql.ErrNoRows) {
			item.ErrorHint = "The Worker could not resolve the tab's working directory"
			continue
		}
		item.WorkingDir = working
		for _, checkout := range index[key] {
			if item.ShouldPrompt {
				break
			}
			item.IsWorktree = checkout.GetTarget() == leapmuxv1.LastTabCloseTarget_LAST_TAB_CLOSE_TARGET_WORKTREE
			if item.IsWorktree {
				item.WorktreePath = checkout.GetCheckoutPath()
			}
			item.BranchName = checkout.GetBranchName()
			item.GitState = checkout.GetGitState()
			gitState := checkout.GetGitState()
			item.ShouldPrompt = checkout.GetDisposition() == leapmuxv1.TabCloseCheckoutDisposition_TAB_CLOSE_CHECKOUT_DISPOSITION_LAST_REVIEW_REQUIRED &&
				(gitState.GetHasUncommittedChanges() || gitState.GetComparison().GetAheadCount() > 0 || gitState.GetRemoteBranchMissing())
			if checkout.GetDisposition() == leapmuxv1.TabCloseCheckoutDisposition_TAB_CLOSE_CHECKOUT_DISPOSITION_UNVERIFIED {
				item.ErrorHint = checkout.GetErrorHint()
			} else {
				item.AdvisoryHint = checkout.GetErrorHint()
			}
		}
	}
	return &leapmuxv1.InspectTabsCloseResponse{Items: items, Checkouts: checkouts}
}
