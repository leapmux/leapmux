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
	"github.com/leapmux/leapmux/internal/worker/gitutil"
	"golang.org/x/sync/errgroup"
)

const (
	checkoutUnverified = leapmuxv1.TabCloseCheckoutDisposition_TAB_CLOSE_CHECKOUT_DISPOSITION_UNVERIFIED
	checkoutInUse      = leapmuxv1.TabCloseCheckoutDisposition_TAB_CLOSE_CHECKOUT_DISPOSITION_STILL_IN_USE
	checkoutReview     = leapmuxv1.TabCloseCheckoutDisposition_TAB_CLOSE_CHECKOUT_DISPOSITION_LAST_REVIEW_REQUIRED
	checkoutNoAction   = leapmuxv1.TabCloseCheckoutDisposition_TAB_CLOSE_CHECKOUT_DISPOSITION_LAST_NO_ACTION
)

// closeReviewConcurrency limits how many checkouts one close reviews at once.
// Each review walks its files and runs several Git commands in sequence.
const closeReviewConcurrency = 6

type closeCheckoutGroup struct {
	registrationErr error
	info            *gitPathInfo
	row             *leapmuxv1.TabCloseCheckoutReview
	dirs            []string
	seenTabs        map[tabTypeIDKey]struct{}
	seenDirs        map[string]struct{}
}

type closeCheckoutInspection struct {
	owner                                userid.UserID
	live, retiring                       []liveWorktreeTab
	closing                              map[ownedTabKey]*leapmuxv1.TabIdent
	survivorDirs, quakeDirs, reviewRoots []string
	referenceDirs                        []string
	referenceErr                         error
	trackedPaths                         []string
	trackedPathsErr                      error
	probe                                *branchInfoProbe
	prepare, skipTreeWalk, unmatched     bool
}

// closeReviewOptions are the parts of InspectTabsCloseRequest that change what
// a review of the checkouts does.
type closeReviewOptions struct {
	prepare      bool
	skipTreeWalk bool
}

func (svc *Service) inspectCloseCheckouts(ctx context.Context, tabs []*leapmuxv1.TabIdent, owner userid.UserID, options closeReviewOptions) (*leapmuxv1.InspectTabsCloseResponse, error) {
	response := &leapmuxv1.InspectTabsCloseResponse{}
	if len(tabs) == 0 {
		return response, nil
	}
	live, err := svc.liveWorktreeTabs(ctx)
	if err != nil {
		return nil, err
	}
	retiring, err := svc.retiringWorktreeTabs(ctx)
	if err != nil {
		return nil, err
	}
	locations := make(map[ownedTabKey]liveWorktreeTab, len(live)+len(retiring))
	for _, tab := range live {
		locations[tab.key] = tab
	}
	for _, tab := range retiring {
		locations[tab.key] = tab
	}
	closing := make(map[ownedTabKey]*leapmuxv1.TabIdent, len(tabs))
	for _, tab := range tabs {
		closing[newOwnedTabKey(tab.GetTabType(), tab.GetTabId(), owner.String())] = tab
	}
	probe := newBranchInfoProbe(branchProbeConcurrency)
	// Pre-warm distinct tab directories concurrently under the probe's fork budget.
	distinctDirs := make(map[string]struct{}, len(tabs)*2)
	for _, ident := range tabs {
		key := newOwnedTabKey(ident.GetTabType(), ident.GetTabId(), owner.String())
		location, matched := locations[key]
		if !matched || location.err != nil {
			continue
		}
		if location.workingDir != "" {
			distinctDirs[location.workingDir] = struct{}{}
		}
		if location.linkDir != "" {
			distinctDirs[location.linkDir] = struct{}{}
		}
	}
	if len(distinctDirs) > 1 {
		warmG, warmCtx := errgroup.WithContext(ctx)
		warmG.SetLimit(branchProbeConcurrency)
		for dir := range distinctDirs {
			warmG.Go(func() error {
				_, _ = probe.lookup(warmCtx, dir)
				return nil
			})
		}
		_ = warmG.Wait()
	}
	groups := newCloseCheckoutGroups()
	workingGroups := make(map[*leapmuxv1.TabCloseInspection]*closeCheckoutGroup, len(tabs))
	unmatched := false
	added := make(map[ownedTabKey]bool)
	for _, ident := range tabs {
		key := newOwnedTabKey(ident.GetTabType(), ident.GetTabId(), owner.String())
		item := &leapmuxv1.TabCloseInspection{Tab: ident}
		response.Items = append(response.Items, item)
		location, matched := locations[key]
		if !matched || location.err != nil {
			item.ErrorHint = "The Worker could not resolve the tab's checkout references"
			unmatched = true
			continue
		}
		item.WorkingDir = location.workingDir
		dirs := []string{location.workingDir}
		if location.linkDir != location.workingDir {
			dirs = append(dirs, location.linkDir)
		}
		for _, dir := range dirs {
			if dir == "" {
				continue
			}
			info, err := probe.lookup(ctx, dir)
			_, err = svc.verifyGitCheckoutForClose(ctx, key, dir, info, err)
			if errors.Is(err, errNotGitRepo) {
				continue
			}
			if err == nil {
				var group *closeCheckoutGroup
				group, err = groups.add(ctx, info, location, ident, dir)
				if err == nil && dir == location.workingDir {
					workingGroups[item] = group
				}
			}
			if err != nil {
				item.ErrorHint = "The Worker could not read the checkout for this tab" + truncateGitHint(err.Error(), maxDegradedHintDetail)
				unmatched = true
			}
		}
		added[key] = true
	}
	reviewRoots := make([]string, 0, len(groups.byIdentity))
	ordered := make([]*closeCheckoutGroup, 0, len(groups.byIdentity))
	for _, group := range groups.byIdentity {
		reviewRoots = append(reviewRoots, group.info.TopLevel)
		ordered = append(ordered, group)
	}
	slices.SortFunc(ordered, func(a, b *closeCheckoutGroup) int {
		return strings.Compare(a.row.GetCheckoutPath(), b.row.GetCheckoutPath())
	})
	var survivorDirs []string
	for _, tab := range live {
		if added[tab.key] || (tab.key.userID != "" && !owner.Matches(tab.key.userID)) {
			continue
		}
		survivorDirs = append(survivorDirs, tab.additionalDirs...)
		if tab.workingDir != "" {
			survivorDirs = append(survivorDirs, tab.workingDir)
		}
		if tab.linkDir != "" && tab.linkDir != tab.workingDir {
			survivorDirs = append(survivorDirs, tab.linkDir)
		}
	}
	quakeDirs := svc.QuakeTerminals.removalReferenceDirs(false)
	hasWorktree := false
	for _, group := range ordered {
		if group.info.IsWorktree {
			hasWorktree = true
			break
		}
	}
	var (
		referenceDirs   []string
		referenceErr    error
		trackedPaths    []string
		trackedPathsErr error
	)
	if hasWorktree {
		liveDirs, liveErr := worktreeReferenceDirs(live)
		if liveErr != nil {
			referenceErr = liveErr
		} else {
			retiringDirs, retErr := worktreeReferenceDirs(retiring)
			if retErr != nil {
				referenceErr = retErr
			} else {
				referenceDirs = make([]string, 0, len(liveDirs)+len(retiringDirs)+len(quakeDirs))
				referenceDirs = append(referenceDirs, liveDirs...)
				referenceDirs = append(referenceDirs, retiringDirs...)
				referenceDirs = append(referenceDirs, quakeDirs...)
			}
		}
		trackedPaths, trackedPathsErr = svc.Queries.ListTrackedWorktreePaths(ctx)
	}
	inspection := closeCheckoutInspection{
		owner: owner, live: live, retiring: retiring, closing: closing,
		survivorDirs: survivorDirs, quakeDirs: quakeDirs,
		referenceDirs: referenceDirs, referenceErr: referenceErr,
		trackedPaths: trackedPaths, trackedPathsErr: trackedPathsErr,
		reviewRoots: reviewRoots,
		probe:       probe, prepare: options.prepare, skipTreeWalk: options.skipTreeWalk, unmatched: unmatched,
	}
	// Each review writes only to its own group, and reads the shared inspection.
	var reviews errgroup.Group
	reviews.SetLimit(closeReviewConcurrency)
	for _, group := range ordered {
		response.Checkouts = append(response.Checkouts, group.row)
		reviews.Go(func() error {
			svc.reviewCloseCheckout(ctx, group, inspection)
			return nil
		})
	}
	_ = reviews.Wait()
	populateCloseCheckoutItems(response.Items, workingGroups)
	return response, nil
}

// closeCheckoutGroups collects the tabs of each checkout.
type closeCheckoutGroups struct {
	byIdentity map[string]*closeCheckoutGroup
	// registrations holds the lookup of each linked checkout. The probe returns
	// one *gitPathInfo for every tab in a directory, so tabs that share a
	// directory share one lookup.
	registrations map[*gitPathInfo]checkoutRegistration
}

type checkoutRegistration struct {
	info *gitPathInfo
	err  error
}

func newCloseCheckoutGroups() closeCheckoutGroups {
	return closeCheckoutGroups{
		byIdentity:    make(map[string]*closeCheckoutGroup),
		registrations: make(map[*gitPathInfo]checkoutRegistration),
	}
}

func (g closeCheckoutGroups) registration(ctx context.Context, info *gitPathInfo) checkoutRegistration {
	found, ok := g.registrations[info]
	if !ok {
		found.info, found.err = registeredCheckoutPath(ctx, info)
		g.registrations[info] = found
	}
	return found
}

func (g closeCheckoutGroups) add(ctx context.Context, info *gitPathInfo, location liveWorktreeTab, ident *leapmuxv1.TabIdent, dir string) (*closeCheckoutGroup, error) {
	identity, err := nativeDirectory(info.TopLevel)
	if err != nil {
		return nil, errSelectedWorktreeUnproved
	}
	target := leapmuxv1.LastTabCloseTarget_LAST_TAB_CLOSE_TARGET_BRANCH
	if info.IsWorktree {
		target = leapmuxv1.LastTabCloseTarget_LAST_TAB_CLOSE_TARGET_WORKTREE
	}
	var registrationErr error
	if info.IsWorktree {
		registration := g.registration(ctx, info)
		if registration.err != nil {
			registrationErr = registration.err
		} else {
			info = registration.info
		}
	}
	group := g.byIdentity[identity]
	if group != nil {
		previous := group.info
		if previous.IsWorktree != info.IsWorktree || previous.BranchName != info.BranchName || previous.HeadSHA != info.HeadSHA ||
			!sameCheckoutDirectory(previous.CommonDir, info.CommonDir) || !sameCheckoutDirectory(previous.GitDir, info.GitDir) {
			return nil, errSelectedWorktreeChanged
		}
	}
	if group == nil {
		group = &closeCheckoutGroup{
			info: info, seenTabs: make(map[tabTypeIDKey]struct{}), seenDirs: make(map[string]struct{}),
			row: &leapmuxv1.TabCloseCheckoutReview{
				Target: target, CheckoutPath: info.TopLevel, RepoRoot: info.RepoRoot,
				BranchName: branchOrShortSHA(info), HeadSha: info.HeadSHA,
			},
		}
		g.byIdentity[identity] = group
	}
	if registrationErr != nil {
		group.registrationErr = registrationErr
	}
	group.addTab(ident)
	if dir == location.workingDir {
		if _, seen := group.seenDirs[dir]; !seen {
			group.seenDirs[dir] = struct{}{}
			group.dirs = append(group.dirs, dir)
		}
	}
	return group, nil
}

// Use the registered Git path for an alias of a linked checkout. Git accepts
// its own registered path when removing a checkout.
func registeredCheckoutPath(ctx context.Context, info *gitPathInfo) (*gitPathInfo, error) {
	expected, err := verifiedWorktreePaths(info)
	if err != nil {
		return nil, err
	}
	entries, err := listRepositoryWorktrees(ctx, gitutil.Repository{GitDir: info.CommonDir})
	if err != nil {
		return nil, err
	}
	for _, entry := range entries {
		path, err := nativeDirectory(entry.GetPath())
		if err != nil || path != expected.Path {
			continue
		}
		registered, err := queryGitPathInfo(ctx, path)
		if err != nil {
			return nil, err
		}
		actual, err := verifiedWorktreePaths(registered)
		if err != nil || actual != expected || info.HeadSHA != registered.HeadSHA || info.BranchName != registered.BranchName {
			return nil, errSelectedWorktreeChanged
		}
		return registered, nil
	}
	return nil, errSelectedWorktreeChanged
}

func sameCheckoutDirectory(a, b string) bool {
	first, err := nativeDirectory(a)
	if err != nil {
		return false
	}
	second, err := nativeDirectory(b)
	return err == nil && first == second
}

func (svc *Service) reviewCloseCheckout(ctx context.Context, group *closeCheckoutGroup, inspection closeCheckoutInspection) {
	row, info := group.row, group.info
	block := func(err error) {
		row.Disposition = checkoutUnverified
		row.ErrorHint = reviewedGitDiagnostic(err.Error())
		if info.IsWorktree {
			row.WorktreeRemovalVerdict = worktreeRemovalBlockedVerdict(row.ErrorHint)
		}
	}
	if group.registrationErr != nil {
		block(group.registrationErr)
		return
	}
	var selection worktreeRemovalSelection
	defer func() { selection.releaseReview() }()
	var selectionErr error
	var containment worktreeContainment
	if info.IsWorktree {
		selection, selectionErr = captureRemovalSelection(inspection.owner, info)
		if inspection.referenceErr != nil {
			block(inspection.referenceErr)
			return
		}
		if inspection.trackedPathsErr != nil {
			block(inspection.trackedPathsErr)
			return
		}
		row.Disposition = checkoutReview
		var err error
		containment, err = svc.observeReviewedCheckoutWithTracked(ctx, info.TopLevel, inspection.referenceDirs, inspection.trackedPaths, inspection.reviewRoots, !inspection.skipTreeWalk)
		if err != nil {
			block(err)
			return
		}
	} else {
		if hasOtherNonWorktreeTabInDirs(ctx, inspection.survivorDirs, inspection.probe, info.CommonDir, info.BranchName) {
			row.Disposition = checkoutInUse
			return
		}
		row.Disposition = checkoutNoAction
	}
	if info.IsWorktree {
		if containment.blocked != nil {
			block(containment.blocked)
			return
		}
		other, stopping := false, false
		for i, entries := range [][]liveWorktreeTab{inspection.live, inspection.retiring} {
			isLive := i == 0
			for _, tab := range entries {
				if isLive && tab.secondaryOnly(containment.matched) {
					block(errors.New(secondaryCheckoutBlock))
					return
				}
				if !containment.confirms(tab.workingDir) && !containment.confirms(tab.linkDir) {
					continue
				}
				if ident := inspection.closing[tab.key]; ident != nil {
					group.addTab(ident)
				} else {
					other = true
				}
			}
		}
		for _, tab := range inspection.retiring {
			stopping = stopping || tab.touchesCheckout(containment.matched)
		}
		for _, dir := range inspection.quakeDirs {
			stopping = stopping || containment.matched[dir]
		}
		slices.SortFunc(row.Tabs, func(a, b *leapmuxv1.TabIdent) int {
			if a.GetTabType() != b.GetTabType() {
				return int(a.GetTabType()) - int(b.GetTabType())
			}
			return strings.Compare(a.GetTabId(), b.GetTabId())
		})
		if inspection.unmatched || stopping {
			reason := "The Worker could not verify every tab's checkout references"
			if stopping {
				reason = "A tab or quake terminal that uses this checkout is still stopping"
			}
			block(errors.New(reason))
			return
		}
		if other {
			row.Disposition = checkoutInUse
			return
		}
		tracked, err := svc.Queries.GetWorktreeByPath(ctx, info.TopLevel)
		switch {
		case err == nil:
			if tracked.RepoGitDir == info.CommonDir && tracked.BranchName == info.BranchName {
				row.WorktreeId = tracked.ID
			}
		case !errors.Is(err, sql.ErrNoRows):
			block(errors.New("the Worker could not read the checkout's tracking information"))
			return
		}
	}
	policy, err := svc.evaluateWorktreeRemovalPolicy(ctx, info, containment, true)
	if err != nil {
		block(err)
		return
	}
	if policy.containmentBlocked {
		block(errors.New(policy.hardBlock))
		return
	}
	if !info.IsWorktree {
		if policy.statusSkipped {
			block(errors.New(policy.firstUninspectedReason()))
			return
		}
		if len(policy.initializedSubmodules) > 0 {
			block(fmt.Errorf("this checkout has initialized submodule %q (its contents were not inspected)", policy.initializedSubmodules[0]))
			return
		}
	}
	snapshot, pushErr, err := reviewedCheckoutSnapshot(ctx, info, policy)
	if err != nil {
		block(err)
		return
	}
	if info.IsWorktree {
		if policy.hardBlock != "" {
			row.WorktreeRemovalVerdict = worktreeRemovalBlockedVerdict(reviewedGitDiagnostic(policy.hardBlock))
		} else {
			if selectionErr == nil {
				_, selectionErr = selection.verify(ctx)
			}
			if selectionErr != nil {
				block(selectionErr)
				return
			}
			row.WorktreeRemovalVerdict = worktreeRemovalForceVerdict(policy.forceReasons)
		}
	}
	if pushErr != nil {
		row.ErrorHint = commitComparisonAdvisory(pushErr)
	}
	row.GitState = snapshot.toProto(info.BranchName)
	if snapshot.needsCloseWarning() {
		row.Disposition = checkoutReview
	}
	if !inspection.prepare {
		return
	}
	if info.IsWorktree && policy.hardBlock == "" {
		selection.forceReasons = slices.Clone(policy.forceReasons)
		row.RemovalSelectionId = svc.storeRemovalSelection(selection)
		selection.guards = nil
		if row.RemovalSelectionId == "" {
			block(errors.New("review the worktree again before deleting it"))
			return
		}
	}
	if row.GitState.GetCanPush() && row.Disposition == checkoutReview {
		svc.reviewCloseCheckoutPush(ctx, inspection.owner, group)
	}
}

// reviewCloseCheckoutPush reports whether the local checks allow a push. It
// contacts no remote, because the user waits for this review.
// PrepareReviewedPush does the rest when the user asks for the push.
func (svc *Service) reviewCloseCheckoutPush(ctx context.Context, owner userid.UserID, group *closeCheckoutGroup) {
	row := group.row
	row.PushUnavailableReason = "A live tab in this checkout is required to push"
	for _, dir := range group.dirs {
		allowed, err := svc.userOwnsLiveTabInDir(ctx, owner, dir)
		if err != nil || !allowed {
			continue
		}
		if _, err := svc.reviewPushTarget(ctx, owner, dir, group.info); err != nil {
			row.PushUnavailableReason = reviewedGitDiagnostic(err.Error())
			continue
		}
		row.PushWorkingDir, row.PushUnavailableReason = dir, ""
		return
	}
}

func (g *closeCheckoutGroup) addTab(tab *leapmuxv1.TabIdent) {
	key := tabTypeIDKey{tabType: tab.GetTabType(), tabID: tab.GetTabId()}
	if _, seen := g.seenTabs[key]; !seen {
		g.seenTabs[key] = struct{}{}
		g.row.Tabs = append(g.row.Tabs, tab)
	}
}

func populateCloseCheckoutItems(items []*leapmuxv1.TabCloseInspection, workingGroups map[*leapmuxv1.TabCloseInspection]*closeCheckoutGroup) {
	for _, item := range items {
		group := workingGroups[item]
		if group == nil {
			continue
		}
		checkout := group.row
		item.IsWorktree = checkout.GetTarget() == leapmuxv1.LastTabCloseTarget_LAST_TAB_CLOSE_TARGET_WORKTREE
		if item.IsWorktree {
			item.WorktreePath = checkout.GetCheckoutPath()
		}
		item.BranchName = checkout.GetBranchName()
		gitState := checkout.GetGitState()
		item.GitState = gitState
		// A close that keeps the worktree deletes no commit, so the commits that a
		// removal loses do not prompt.
		forceRequired := checkout.GetWorktreeRemovalVerdict().GetForceRequired()
		hasOtherForceReason := slices.ContainsFunc(forceRequired.GetReasons(), func(reason string) bool {
			return reason != forceRequired.GetCommitLoss().GetReason()
		})
		item.ShouldPrompt = checkout.GetDisposition() == checkoutReview &&
			(gitState.GetHasUncommittedChanges() || gitState.GetComparison().GetAheadCount() > 0 || gitState.GetRemoteBranchMissing() || hasOtherForceReason)
		if checkout.GetDisposition() == checkoutUnverified {
			if item.GetErrorHint() == "" {
				item.ErrorHint = checkout.GetErrorHint()
			}
		} else {
			item.AdvisoryHint = checkout.GetErrorHint()
		}
	}
}
