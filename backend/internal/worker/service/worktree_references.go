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

// folderInUseError refuses to remove a folder that a tab uses, or that a tab still leaves. It passes with time,
// so a caller can try again.
type folderInUseError struct{ message string }

func (e *folderInUseError) Error() string { return e.message }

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
	projected, _, err := projectDirectory(dir)
	return err == nil && !nativePathContains(target, projected)
}

type worktreeDirectoryMatch struct {
	commonDir string
	matches   bool
	err       error
}

// worktreeDirectoryCandidate returns a physical path that deletion would remove.
// A nested repository has its own Git identity, but deletion of its ancestor still removes its files.
func worktreeDirectoryCandidate(dir, top string) (string, error) {
	if dir == "" {
		return "", nil
	}
	canonical, err := nativeDirectory(dir)
	if err != nil {
		if unrelatedMissingDirectory(dir, top) {
			return "", nil
		}
		return "", err
	}
	if !nativePathContains(top, canonical) {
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
				matched[index].matches = info.TopLevel == top
				matched[index].commonDir = info.CommonDir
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
	addWorktreeLinks(ctx, svc.Queries, wt.ID, svc.worktreeLinkCandidates(ctx, wt))
}

func (svc *Service) worktreeLinkCandidates(ctx context.Context, wt db.Worktree) []ownedTabKey {
	var candidates []ownedTabKey
	tabs, err := svc.liveWorktreeTabs(ctx)
	if err != nil {
		slog.Warn("cannot read live tabs for worktree tracking", "worktree_id", wt.ID, "error", err)
		return nil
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
		if !match.matches || match.commonDir != wt.RepoGitDir {
			continue
		}
		candidates = append(candidates, tab.key)
	}
	return candidates
}

func addWorktreeLinks(ctx context.Context, q *db.Queries, worktreeID string, candidates []ownedTabKey) {
	for _, tab := range candidates {
		if err := q.AddWorktreeTab(ctx, db.AddWorktreeTabParams{
			WorktreeID: worktreeID, TabType: tab.tabType, TabID: tab.tabID, UserID: tab.userID,
		}); err != nil {
			slog.Warn("cannot link a live tab during worktree tracking", "tab_id", tab.tabID, "error", err)
		}
	}
}

// projectDirectory resolves the deepest existing directory and appends
// only genuinely missing components. A dangling symlink is an existing entry.
func projectDirectory(path string) (projected, ancestor string, err error) {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return "", "", errors.New("a worktree directory must be a clean absolute path")
	}
	for candidate := path; ; candidate = filepath.Dir(candidate) {
		canonical, err := nativeDirectory(candidate)
		if err == nil {
			suffix, err := filepath.Rel(candidate, path)
			if err != nil {
				return "", "", err
			}
			return filepath.Join(canonical, suffix), canonical, nil
		}
		if _, statErr := os.Lstat(candidate); !errors.Is(err, os.ErrNotExist) || !errors.Is(statErr, os.ErrNotExist) || filepath.Dir(candidate) == candidate {
			return "", "", err
		}
	}
}

func resolvePlannedDirectory(path string) (string, string, error) {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return "", "", errors.New("invalid worktree path")
	}
	parent, ancestor, err := projectDirectory(filepath.Dir(path))
	if err != nil {
		return "", "", err
	}
	return filepath.Join(parent, filepath.Base(path)), ancestor, nil
}

func (p gitModePlan) verifyWorktreeAncestor() error {
	_, actual, err := projectDirectory(p.WorktreeAncestorPath)
	if err != nil || actual != p.WorktreeAncestorPath {
		return errors.New("an ancestor of the planned worktree changed before creation")
	}
	if err := p.sourceGuards.verify(); err != nil {
		return err
	}
	planned, _, err := resolvePlannedDirectory(p.WorktreePath)
	if err != nil || planned != p.WorktreePath || actual == planned || !nativePathContains(actual, planned) {
		return errors.New("the Worker cannot verify the planned worktree directory")
	}
	return nil
}

func nativePathContains(root, path string) bool {
	return root == path || strings.HasPrefix(path, strings.TrimSuffix(root, string(filepath.Separator))+string(filepath.Separator))
}

// worktreeContainment records aliases, hard-blocking containment failures,
// and forceable nested Git checkouts or bare repositories found inside top.
// Even after a refusal, the caller can retain the known dependencies.
type worktreeContainment struct {
	matched        map[string]bool
	blocked        error
	nestedGitPaths []string
}

// A possible mount alias counts as a dependency. Only an unblocked
// observation can identify a tab or shell for closure.
func (o worktreeContainment) confirms(dir string) bool {
	return o.blocked == nil && o.matched[dir]
}

func observeWorktreeContainment(ctx context.Context, top string, dirs, protected []string) (worktreeContainment, error) {
	return observeWithMounts(ctx, top, dirs, protected, readCheckoutMounts)
}

// observeReferences relates dirs and protected to top, and never reads the
// files of top.
func observeReferences(ctx context.Context, top string, dirs, protected []string, read func(string) (checkoutMounts, error)) (worktreeContainment, error) {
	if err := ctx.Err(); err != nil {
		return worktreeContainment{}, err
	}
	top, err := nativeDirectory(top)
	if err != nil {
		return worktreeContainment{}, err
	}
	mounts, err := read(top)
	if err != nil {
		return worktreeContainment{}, err
	}
	return mounts.observeReferences(ctx, top, dirs, protected)
}

func observeWithMounts(ctx context.Context, top string, dirs, protected []string, read func(string) (checkoutMounts, error)) (worktreeContainment, error) {
	var observation worktreeContainment
	if err := ctx.Err(); err != nil {
		return observation, err
	}
	top, err := nativeDirectory(top)
	if err != nil {
		return observation, err
	}
	mounts, err := read(top)
	if err != nil {
		return observation, err
	}
	observation, err = mounts.observe(ctx, top, dirs, protected)
	if err != nil || observation.blocked != nil || protected == nil || mounts.checkTree == nil {
		return observation, err
	}
	// The walk can outlive the Linux snapshot. Check for mounts added
	// anywhere in the tree, including paths already visited.
	current, err := read(top)
	if err != nil {
		return observation, err
	}
	observation.blocked = current.checkTree(top)
	return observation, nil
}

func (m checkoutMounts) observe(ctx context.Context, top string, dirs, protected []string) (worktreeContainment, error) {
	observation, err := m.observeReferences(ctx, top, dirs, protected)
	if err != nil || protected == nil {
		return observation, err
	}
	err = m.walkTree(ctx, top, &observation)
	return observation, err
}

func (m checkoutMounts) observeReferences(ctx context.Context, top string, dirs, protected []string) (worktreeContainment, error) {
	observation := worktreeContainment{matched: make(map[string]bool, len(dirs)+len(protected))}
	protectedDirs := make(map[string]bool, len(protected))
	for _, dir := range protected {
		protectedDirs[dir] = true
	}
	for _, paths := range [][]string{dirs, protected} {
		for _, dir := range paths {
			if err := ctx.Err(); err != nil {
				return observation, err
			}
			if _, done := observation.matched[dir]; done || dir == "" {
				continue
			}
			candidate, ancestor, err := projectDirectory(dir)
			if err != nil {
				return observation, err
			}
			contained := nativePathContains(top, candidate)
			observation.matched[dir] = contained
			if !contained {
				possible, err := m.mayContainAlias(top, candidate)
				if err != nil {
					return observation, err
				}
				if possible {
					observation.matched[dir] = true
					observation.blocked = fmt.Errorf("%w at %s", errCheckoutBoundary, dir)
				}
			} else if !protectedDirs[dir] && candidate != ancestor {
				observation.blocked = fmt.Errorf("cannot verify a missing directory in this worktree: %s", dir)
			} else if protectedDirs[dir] && candidate != top {
				observation.blocked = fmt.Errorf("this worktree contains another worktree at %s", dir)
			}
		}
	}
	return observation, nil
}

// walkTree adds the nested checkouts and the mounts below top to observation.
func (m checkoutMounts) walkTree(ctx context.Context, top string, observation *worktreeContainment) error {
	err := filepath.WalkDir(top, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := m.checkDirectory(path, entry); err != nil {
			observation.blocked = fmt.Errorf("%w at %s", errCheckoutBoundary, path)
			if entry.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if path == top {
			return nil
		}
		if isGitEntryName(entry.Name()) {
			if filepath.Dir(path) != top {
				observation.nestedGitPaths = append(observation.nestedGitPaths, relativeNestedGitPath(top, filepath.Dir(path)))
			}
		} else if entry.IsDir() && bareRepositoryAt(path) {
			rel := relativeNestedGitPath(top, path)
			if !isPathAtOrInside(rel, observation.nestedGitPaths) {
				observation.nestedGitPaths = append(observation.nestedGitPaths, rel)
			}
		}
		// Keep walking nested repositories to detect deeper mount crossings.
		return nil
	})
	if len(observation.nestedGitPaths) > 1 {
		slices.Sort(observation.nestedGitPaths)
		observation.nestedGitPaths = slices.Compact(observation.nestedGitPaths)
	}
	return err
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
	if _, err := verifiedWorktreePaths(info); err != nil || !sameCheckoutDirectory(path, info.TopLevel) {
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
	observation, err := observeWithMounts(ctx, info.TopLevel, append(dirs, retiringDirs...), nil, svc.worktreeLifecycle.readMounts)
	if err := errors.Join(err, observation.blocked); err != nil {
		return nil, err
	}
	response := &leapmuxv1.InspectWorktreeRemovalResponse{}
	for _, tab := range owned {
		if observation.confirms(tab.workingDir) || observation.confirms(tab.linkDir) {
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
