package service

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/tabcreation"
	"github.com/leapmux/leapmux/internal/util/userid"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/leapmux/leapmux/util/pathutil"
	"golang.org/x/sync/errgroup"
)

type liveWorktreeTab struct {
	additionalDirs []string
	key            ownedTabKey
	workingDir     string
	linkDir        string
	err            error
}

const secondaryCheckoutBlock = "an agent uses this checkout as an additional directory. Close that agent before removing the checkout"

func (tab liveWorktreeTab) referenceDirs() []string {
	dirs := []string{tab.workingDir}
	if tab.linkDir != tab.workingDir {
		dirs = append(dirs, tab.linkDir)
	}
	return append(dirs, tab.additionalDirs...)
}

func (tab liveWorktreeTab) touchesCheckout(matched map[string]bool) bool {
	if matched[tab.workingDir] || matched[tab.linkDir] {
		return true
	}
	for _, dir := range tab.additionalDirs {
		if matched[dir] {
			return true
		}
	}
	return false
}

func (tab liveWorktreeTab) secondaryOnly(matched map[string]bool) bool {
	return !matched[tab.workingDir] && !matched[tab.linkDir] && tab.touchesCheckout(matched)
}

// liveWorktreeTabs reads one snapshot of all tab types and both payload directories.
func (svc *Service) liveWorktreeTabs(ctx context.Context) ([]liveWorktreeTab, error) {
	rows, err := svc.Queries.ListLiveTabWorkingDirs(ctx, leapmuxv1.TabType_TAB_TYPE_AGENT)
	if err != nil {
		return nil, err
	}
	tabs := make([]liveWorktreeTab, 0, len(rows))
	for _, row := range rows {
		if !tabcreation.TabTypeParticipatesInGit(row.TabType) {
			continue
		}
		tab := liveWorktreeTab{
			key:        newOwnedTabKey(row.TabType, row.TabID, row.UserID),
			workingDir: row.WorkingDir, linkDir: row.WorkingDir,
		}
		if row.TabType == leapmuxv1.TabType_TAB_TYPE_AGENT {
			tab.additionalDirs, tab.err = decodeAdditionalDirs(row.AdditionalDirs)
		}
		if row.TabType == leapmuxv1.TabType_TAB_TYPE_FILE || row.TabType == leapmuxv1.TabType_TAB_TYPE_BROWSER {
			payload, err := decodeTabPayload(row.Payload)
			tab.err = err
			if err == nil {
				tab.linkDir = tabPayloadLinkDir(payload)
			}
		}
		tabs = append(tabs, tab)
	}
	return tabs, nil
}

// unrelatedMissingDirectory proves that an absent directory is outside the target.
// Stop at a symlink or an unreadable component because either can hide the target.
func unrelatedMissingDirectory(dir, target string) bool {
	if !filepath.IsAbs(dir) {
		return false
	}
	for candidate := dir; ; candidate = filepath.Dir(candidate) {
		resolved, err := canonicalGitDirectory(candidate)
		if err == nil {
			suffix, relErr := filepath.Rel(candidate, dir)
			return relErr == nil && !pathutil.HasPathPrefix(filepath.Join(resolved, suffix), target)
		}
		if !os.IsNotExist(err) {
			return false
		}
		if _, statErr := os.Lstat(candidate); !os.IsNotExist(statErr) {
			return false
		}
		if filepath.Dir(candidate) == candidate {
			return false
		}
	}
}

type worktreeDirectoryMatch struct {
	matches bool
	err     error
}

// worktreeDirectoryCandidate returns a physical path that deletion would remove.
// A nested repository has its own Git identity, but deletion of its ancestor still removes its files.
func worktreeDirectoryCandidate(dir, top string) (string, error) {
	if dir == "" {
		return "", nil
	}
	canonical, err := canonicalGitDirectory(dir)
	if err != nil {
		if unrelatedMissingDirectory(dir, top) {
			return "", nil
		}
		return "", err
	}
	if !pathutil.HasPathPrefix(canonical, top) {
		return "", nil
	}
	return canonical, nil
}

// matchWorktreeDirectories probes each distinct candidate once with a fixed concurrency cap.
// Canonical containment excludes unrelated repositories before any Git process starts.
func matchWorktreeDirectories(ctx context.Context, top string, dirs []string, probe *branchInfoProbe) map[string]worktreeDirectoryMatch {
	results := make(map[string]worktreeDirectoryMatch, len(dirs))
	canonicalFor := make(map[string]string, len(dirs))
	indexes := make(map[string]int)
	var candidates []string
	for _, dir := range dirs {
		if _, seen := results[dir]; seen {
			continue
		}
		results[dir] = worktreeDirectoryMatch{}
		canonical, err := worktreeDirectoryCandidate(dir, top)
		if err != nil {
			results[dir] = worktreeDirectoryMatch{err: err}
			continue
		}
		if canonical == "" {
			continue
		}
		canonicalFor[dir] = canonical
		if _, exists := indexes[canonical]; !exists {
			indexes[canonical] = len(candidates)
			candidates = append(candidates, canonical)
		}
	}
	matched := make([]worktreeDirectoryMatch, len(candidates))
	var group errgroup.Group
	group.SetLimit(branchProbeConcurrency)
	for index, dir := range candidates {
		group.Go(func() error {
			info, err := probe.lookup(ctx, dir)
			if err != nil {
				matched[index].err = err
			} else {
				matched[index].matches = pathutil.SamePath(info.TopLevel, top)
			}
			return nil
		})
	}
	_ = group.Wait()
	for dir, canonical := range canonicalFor {
		results[dir] = matched[indexes[canonical]]
	}
	return results
}

// backfillWorktreeLinks associates each live tab with its physical worktree.
// The caller detaches this best-effort operation from startup cancellation after the tracking write.
func (svc *Service) backfillWorktreeLinks(ctx context.Context, wt db.Worktree) {
	tabs, err := svc.liveWorktreeTabs(ctx)
	if err != nil {
		slog.Warn("cannot read live tabs for worktree tracking", "worktree_id", wt.ID, "error", err)
		return
	}
	dirs := make([]string, 0, len(tabs))
	for _, tab := range tabs {
		dirs = append(dirs, tab.linkDir)
	}
	matched := matchWorktreeDirectories(ctx, wt.WorktreePath, dirs, newBranchInfoProbe(branchProbeConcurrency))
	for _, tab := range tabs {
		match := matched[tab.linkDir]
		if err := errors.Join(tab.err, match.err); err != nil {
			slog.Warn("cannot resolve a live tab during worktree tracking", "tab_id", tab.key.tabID, "error", err)
			continue
		}
		if !match.matches {
			continue
		}
		if err := svc.Queries.AddWorktreeTab(ctx, db.AddWorktreeTabParams{
			WorktreeID: wt.ID, TabType: tab.key.tabType, TabID: tab.key.tabID, UserID: tab.key.userID,
		}); err != nil {
			slog.Warn("cannot link a live tab during worktree tracking", "tab_id", tab.key.tabID, "error", err)
		}
	}
}

// nearestWorktreeDirectory captures the closest existing ancestor of path,
// while refusing unresolved symlinks and unreadable components.
func nearestWorktreeDirectory(path string) (string, worktreeDirectoryID, error) {
	if !filepath.IsAbs(path) {
		return "", worktreeDirectoryID{}, errors.New("a worktree directory must be absolute")
	}
	for candidate := path; ; candidate = filepath.Dir(candidate) {
		canonical, err := canonicalGitDirectory(candidate)
		if err == nil {
			identity, err := worktreeDirectoryIdentity(canonical)
			if err != nil {
				return "", worktreeDirectoryID{}, err
			}
			if !identity.known() {
				return "", worktreeDirectoryID{}, errSelectedWorktreeUnproved
			}
			return canonical, identity, nil
		}
		if _, statErr := os.Lstat(candidate); !os.IsNotExist(err) || !os.IsNotExist(statErr) || filepath.Dir(candidate) == candidate {
			return "", worktreeDirectoryID{}, err
		}
	}
}

func (p gitModePlan) verifyWorktreeAncestor() error {
	if !p.WorktreeAncestorID.known() ||
		!pathutil.SamePath(p.WorktreePath, pathutil.CanonicalizeAbsent(p.WorktreePath)) {
		return errors.New("the Worker cannot verify the planned worktree directory")
	}
	actual, err := worktreeDirectoryIdentity(p.WorktreeAncestorPath)
	if err != nil || !p.WorktreeAncestorID.matches(actual) {
		return errors.New("an ancestor of the planned worktree changed before creation")
	}
	return nil
}

// worktreeContainment records aliases, hard-blocking containment failures,
// and forceable nested Git checkouts or bare repositories found inside top.
// Even after a refusal, the caller can retain the known dependencies.
type worktreeContainment struct {
	matched        map[string]bool
	blocked        error
	nestedGitPaths []string
}

func observeWorktreeContainment(ctx context.Context, top string, dirs, protected []string) (worktreeContainment, error) {
	observation := worktreeContainment{matched: make(map[string]bool, len(dirs)+len(protected))}
	top, err := canonicalGitDirectory(top)
	if err != nil {
		return observation, err
	}
	rootID, err := worktreeDirectoryIdentity(top)
	if err != nil || !rootID.known() {
		return observation, errors.Join(errSelectedWorktreeUnproved, err)
	}
	rootMount, err := worktreeMountID(top, rootID)
	if err != nil {
		return observation, err
	}
	candidates := make(map[worktreeDirectoryID][]string)
	protectedDirs := make(map[string]bool, len(protected))
	for _, dir := range protected {
		protectedDirs[dir] = true
	}
	for _, paths := range [][]string{dirs, protected} {
		for _, dir := range paths {
			if _, done := observation.matched[dir]; done || dir == "" {
				continue
			}
			ancestor, identity, err := nearestWorktreeDirectory(dir)
			if err != nil {
				return observation, err
			}
			contained := pathutil.HasPathPrefix(ancestor, top)
			observation.matched[dir] = contained
			if !contained {
				candidates[identity] = append(candidates[identity], dir)
			}
			if protectedDirs[dir] && contained && !pathutil.SamePath(pathutil.CanonicalizeAbsent(dir), top) &&
				(!rootID.matches(identity) || !pathutil.SamePath(pathutil.CanonicalizeAbsent(dir), ancestor)) {
				observation.blocked = fmt.Errorf("this worktree contains another worktree at %s", dir)
			}
		}
	}
	if protected == nil && len(candidates) == 0 {
		return observation, nil
	}
	seen := map[worktreeDirectoryID]bool{}
	err = filepath.WalkDir(top, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		gitEntry := path != top && isGitEntryName(entry.Name())
		if gitEntry {
			if protected != nil && !pathutil.SamePath(filepath.Dir(path), top) {
				observation.nestedGitPaths = append(observation.nestedGitPaths, relativeNestedGitPath(top, filepath.Dir(path)))
			}
			if !entry.IsDir() {
				return nil
			}
			// Continue descending into nested .git directories so mount crossings,
			// cycles, and live/protected directory aliases inside them are still
			// hard-blocked even under forced removal.
		}
		if !entry.IsDir() {
			return nil
		}
		identity, mount, err := worktreeDirectoryIdentityAndMount(path)
		if err != nil {
			if errors.Is(err, errSelectedWorktreeUnproved) || identity.known() {
				observation.blocked = fmt.Errorf("the Worker cannot verify the filesystem boundary at %s", path)
				return filepath.SkipDir
			}
			return fmt.Errorf("cannot verify the checkout directory %s", path)
		}
		if !identity.known() {
			return fmt.Errorf("cannot verify the checkout directory %s", path)
		}
		if mount != rootMount || seen[identity] {
			observation.blocked = fmt.Errorf("the Worker cannot verify the filesystem boundary at %s", path)
			return filepath.SkipDir
		}
		seen[identity] = true
		for _, dir := range candidates[identity] {
			observation.matched[dir] = true
			if protectedDirs[dir] && path != top {
				observation.blocked = fmt.Errorf("this worktree contains another worktree at %s", dir)
			}
		}
		delete(candidates, identity)
		if protected == nil && len(candidates) == 0 {
			return filepath.SkipAll
		}
		if protected != nil && path != top && !gitEntry && bareRepositoryAt(path) {
			rel := relativeNestedGitPath(top, path)
			if !isPathAtOrInside(rel, observation.nestedGitPaths) {
				observation.nestedGitPaths = append(observation.nestedGitPaths, rel)
			}
			// Continue descending into bare-repository-shaped directories so mount
			// crossings, cycles, and protected/live aliases remain hard-blocked.
		}
		return nil
	})
	if len(observation.nestedGitPaths) > 1 {
		slices.Sort(observation.nestedGitPaths)
		observation.nestedGitPaths = slices.Compact(observation.nestedGitPaths)
	}
	return observation, err
}

func isGitEntryName(name string) bool {
	if runtime.GOOS == "windows" || runtime.GOOS == "darwin" {
		return strings.EqualFold(name, ".git")
	}
	return name == ".git"
}

func relativeNestedGitPath(top, nested string) string {
	rel, err := filepath.Rel(top, nested)
	if err != nil {
		return filepath.ToSlash(nested)
	}
	return filepath.ToSlash(rel)
}

func (svc *Service) inspectWorktreeLiveTabs(ctx context.Context, owner userid.UserID, path string) (*leapmuxv1.InspectWorktreeRemovalResponse, error) {
	info, err := queryGitPathInfo(ctx, path)
	if err != nil {
		return nil, err
	}
	if !info.IsWorktree || !sameCheckoutDirectory(path, info.TopLevel) {
		return nil, errSelectedWorktreeChanged
	}
	live, err := svc.liveWorktreeTabs(ctx)
	if err != nil {
		return nil, err
	}
	owned := make([]liveWorktreeTab, 0, len(live))
	for _, tab := range live {
		if tab.key.userID == worktreeTabUserID(tab.key.tabType, owner.String()) {
			owned = append(owned, tab)
		}
	}
	dirs, err := worktreeReferenceDirs(owned)
	if err != nil {
		return nil, err
	}
	retiringTabs, err := svc.retiringWorktreeTabs(ctx)
	if err != nil {
		return nil, err
	}
	retiringDirs, err := worktreeReferenceDirs(retiringTabs)
	if err != nil {
		return nil, err
	}
	observation, err := observeWorktreeContainment(ctx, info.TopLevel, append(dirs, retiringDirs...), nil)
	if err := errors.Join(err, observation.blocked); err != nil {
		return nil, err
	}
	response := &leapmuxv1.InspectWorktreeRemovalResponse{}
	for _, tab := range owned {
		if observation.matched[tab.workingDir] || observation.matched[tab.linkDir] {
			response.LiveTabs = append(response.LiveTabs, &leapmuxv1.TabIdent{TabId: tab.key.tabID, TabType: tab.key.tabType})
		} else if tab.secondaryOnly(observation.matched) {
			response.BlockedReason = secondaryCheckoutBlock
		}
	}
	for _, dir := range retiringDirs {
		if observation.matched[dir] {
			response.BlockedReason = retiringCheckoutBlock
			break
		}
	}
	return response, nil
}

func (svc *Service) retiringWorktreeTabs(ctx context.Context) ([]liveWorktreeTab, error) {
	rows, err := svc.Queries.ListRetiringTabWorkingDirs(ctx, db.ListRetiringTabWorkingDirsParams{
		WorkerID:             svc.WorkerID,
		AgentTabType:         int64(leapmuxv1.TabType_TAB_TYPE_AGENT),
		TerminalTabType:      int64(leapmuxv1.TabType_TAB_TYPE_TERMINAL),
		CancelRequestedState: creationCancelRequested,
	})
	if err != nil {
		return nil, fmt.Errorf("read tabs still stopping: %w", err)
	}
	tabs := make([]liveWorktreeTab, 0, len(rows))
	for _, row := range rows {
		kind := leapmuxv1.TabType(row.TabType)
		tab := liveWorktreeTab{
			key:        newOwnedTabKey(kind, row.TabID, row.UserID),
			workingDir: row.WorkingDir, linkDir: row.WorkingDir,
		}
		if kind == leapmuxv1.TabType_TAB_TYPE_AGENT {
			tab.additionalDirs, tab.err = decodeAdditionalDirs(row.AdditionalDirs)
		}
		if kind == leapmuxv1.TabType_TAB_TYPE_FILE || kind == leapmuxv1.TabType_TAB_TYPE_BROWSER {
			payload, err := decodeTabPayload(row.Payload)
			if err == nil {
				var payloadKind leapmuxv1.TabType
				payloadKind, err = tabPayloadType(payload)
				if err == nil && payloadKind != kind {
					err = errors.New("the retiring tab payload has a different type")
				}
			}
			tab.err = err
			if err == nil {
				tab.workingDir, tab.linkDir = payload.GetWorkingDir(), tabPayloadLinkDir(payload)
			}
		}
		tabs = append(tabs, tab)
	}
	return tabs, nil
}

func worktreeReferenceDirs(tabs []liveWorktreeTab) ([]string, error) {
	dirs := make([]string, 0, 2*len(tabs))
	for _, tab := range tabs {
		if tab.err != nil {
			return nil, tab.err
		}
		dirs = append(dirs, tab.referenceDirs()...)
	}
	return dirs, nil
}
