package service

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sync"
	"time"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/channel"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/leapmux/leapmux/internal/worker/gitutil"
	"github.com/leapmux/leapmux/util/pathutil"
)

const checkoutSelectionLifetime = 5 * time.Minute

type worktreeRemovalSelection struct {
	owner     userid.UserID
	identity  selectedWorktreeIdentity
	commonID  worktreeDirectoryID
	branch    string
	head      string
	expiresAt time.Time
}

type worktreeRemovalSelections struct {
	mu      sync.Mutex
	entries map[string]worktreeRemovalSelection
}

func (s *worktreeRemovalSelections) put(selection worktreeRemovalSelection, now time.Time) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.entries == nil {
		s.entries = make(map[string]worktreeRemovalSelection)
	}
	for key, entry := range s.entries {
		if !now.Before(entry.expiresAt) {
			delete(s.entries, key)
		}
	}
	selectionID := id.Generate()
	s.entries[selectionID] = selection
	return selectionID
}

func (s *worktreeRemovalSelections) read(selectionID string, owner userid.UserID, path string, now time.Time, consume bool) (worktreeRemovalSelection, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	selection, exists := s.entries[selectionID]
	if !exists || !owner.MatchesUser(selection.owner) || !now.Before(selection.expiresAt) ||
		!pathutil.SamePath(path, selection.identity.Path) {
		return worktreeRemovalSelection{}, errors.New("review the worktree again before deleting it")
	}
	if consume {
		delete(s.entries, selectionID)
	}
	return selection, nil
}

func (svc *Service) prepareWorktreeRemoval(ctx context.Context, owner userid.UserID, info *gitPathInfo) (string, error) {
	if owner.IsZero() || info.BranchName == "" || info.HeadSHA == "" {
		return "", errors.New("the worktree must have an attached branch that keeps its current commit")
	}
	identity, err := captureSelectedWorktree(info)
	if err != nil {
		return "", err
	}
	commonID, err := worktreeDirectoryIdentity(info.CommonDir)
	if err != nil {
		return "", err
	}
	if !commonID.known() || !identity.CheckoutID.known() || !identity.GitDirID.known() {
		return "", errSelectedWorktreeUnproved
	}
	now := svc.Clock.Now()
	return svc.worktreeRemovalSelections.put(worktreeRemovalSelection{
		owner: owner, identity: identity, commonID: commonID, branch: info.BranchName, head: info.HeadSHA,
		expiresAt: now.Add(checkoutSelectionLifetime),
	}, now), nil
}

func (selection worktreeRemovalSelection) verify(ctx context.Context) (*gitPathInfo, error) {
	info, err := queryGitPathInfo(ctx, selection.identity.Path)
	if err != nil {
		return nil, errors.New("the selected checkout is unavailable. Review it again")
	}
	if err := selection.identity.verify(info, true); err != nil {
		return nil, err
	}
	commonID, err := worktreeDirectoryIdentity(info.CommonDir)
	if err != nil || !selection.commonID.matches(commonID) ||
		info.BranchName != selection.branch || info.HeadSHA != selection.head {
		return nil, errors.New("the selected checkout changed. Review it again")
	}
	return info, nil
}

// reviewRemovalEligibility checks conditions in read-safe order. The checks
// before status never enter another repository or invoke a clean filter.
func (svc *Service) reviewRemovalEligibility(ctx context.Context, info *gitPathInfo) error {
	if err := svc.checkSafeCheckoutReads(ctx, info.TopLevel); err != nil {
		return err
	}
	return svc.checkReviewedRemoval(ctx, info)
}

func (svc *Service) checkSafeCheckoutReads(ctx context.Context, top string) error {
	if err := svc.checkNestedCheckouts(ctx, top); err != nil {
		return err
	}
	index, err := gitutil.Bytes(ctx, top, "ls-files", "--stage", "-z")
	if err != nil {
		return fmt.Errorf("read the worktree index: %w", err)
	}
	for record := range bytes.SplitSeq(index, []byte{0}) {
		if bytes.HasPrefix(record, []byte("160000 ")) {
			return errors.New("this checkout has a submodule")
		}
	}
	if filters, err := readGitConfigRegexp(ctx, top, `^filter\..*\.(clean|process)$`); err != nil || len(filters) != 0 {
		return errors.New("the Worker could not rule out executable Git filters")
	}
	return nil
}

// checkReviewedRemoval follows checkSafeCheckoutReads in a reviewed observation.
func (svc *Service) checkReviewedRemoval(ctx context.Context, info *gitPathInfo) error {
	if !info.IsWorktree || info.BranchName == "" || info.HeadSHA == "" {
		return errors.New("only an attached linked worktree can be deleted here")
	}
	flags, err := gitutil.Bytes(ctx, info.TopLevel, "ls-files", "-v", "-z")
	if err != nil {
		return fmt.Errorf("read the worktree index flags: %w", err)
	}
	for record := range bytes.SplitSeq(flags, []byte{0}) {
		if len(record) == 0 {
			continue
		}
		tag := record[0]
		if tag == 'S' || (tag >= 'a' && tag <= 'z') {
			return errors.New("the checkout has hidden tracked files in its Git index")
		}
	}
	reason, err := svc.worktreeRemovalBlockedReason(ctx, info.TopLevel, info)
	if err != nil {
		return err
	}
	if reason != "" {
		return errors.New(reason)
	}
	status, err := gitutil.Bytes(ctx, info.TopLevel, "status", "--porcelain=v2", "--untracked-files=all", "--ignore-submodules=none")
	if err != nil {
		return fmt.Errorf("read the worktree status: %w", err)
	}
	if len(status) != 0 {
		return errors.New("the worktree has uncommitted changes")
	}
	return nil
}

// checkNestedCheckouts protects checkouts independent of Worker registration,
// including ignored paths. It does not traverse symlinks.
func (svc *Service) checkNestedCheckouts(ctx context.Context, root string) error {
	root = pathutil.Canonicalize(root)
	tracked, err := svc.Queries.ListTrackedWorktreePaths(ctx)
	if err != nil {
		return err
	}
	rootID, err := worktreeDirectoryIdentity(root)
	if err != nil {
		return err
	}
	for _, candidate := range tracked {
		path := pathutil.CanonicalizeAbsent(candidate)
		if !pathutil.SamePath(root, path) && pathutil.HasPathPrefix(path, root) {
			return fmt.Errorf("this worktree contains another worktree at %s", path)
		}
	}
	seen := map[worktreeDirectoryID]bool{rootID: true}
	return filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if path == root {
			return nil
		}
		switch {
		case entry.Name() == ".git" && filepath.Dir(path) == root:
			if entry.IsDir() {
				return filepath.SkipDir
			}
			return nil
		case entry.Name() == ".git":
			return fmt.Errorf("this worktree contains another Git checkout at %s", filepath.Dir(path))
		case entry.IsDir():
			info, err := worktreeDirectoryIdentity(path)
			if err != nil {
				return err
			}
			if !info.known() || seen[info] ||
				(rootID.hasFileID() && info.hasFileID() && rootID.Volume != info.Volume) {
				return fmt.Errorf("the Worker cannot verify the nested directory at %s", path)
			}
			seen[info] = true
			if bareRepositoryAt(path) {
				return fmt.Errorf("this worktree contains a bare repository at %s", path)
			}
		}
		return nil
	})
}

func bareRepositoryAt(path string) bool {
	head, err := os.Lstat(filepath.Join(path, "HEAD"))
	if err != nil || !head.Mode().IsRegular() {
		return false
	}
	objects, err := os.Lstat(filepath.Join(path, "objects"))
	return err == nil && objects.IsDir()
}

func (svc *Service) removeReviewedWorktree(ctx context.Context, caller channel.Caller, request *leapmuxv1.RemoveGitWorktreeRequest, path string) *leapmuxv1.RemoveGitWorktreeResponse {
	refuse := func(err error) *leapmuxv1.RemoveGitWorktreeResponse {
		return &leapmuxv1.RemoveGitWorktreeResponse{
			ReviewedOutcome:   leapmuxv1.ReviewedWorktreeRemovalOutcome_REVIEWED_WORKTREE_REMOVAL_OUTCOME_REFUSED,
			ReviewedErrorHint: err.Error(),
		}
	}
	if request.GetForce() || request.GetDeleteBranch() {
		return refuse(errors.New("this action only deletes a reviewed worktree and keeps its branch"))
	}
	canonical := pathutil.CanonicalizeAbsent(path)
	selection, err := svc.worktreeRemovalSelections.read(request.GetRemovalSelectionId(), caller.UserID, canonical, svc.Clock.Now(), false)
	if err != nil {
		return refuse(err)
	}
	releaseAdmission := svc.worktreeLifecycle.beginReviewedRemoval()
	defer releaseAdmission()
	unlock := svc.worktreeLifecycle.remove(canonical)
	defer unlock()
	var response *leapmuxv1.RemoveGitWorktreeResponse
	err = svc.withGitIndexLock(selection.identity.CommonDir, func() error {
		info, err := selection.verify(ctx)
		if err != nil {
			return err
		}
		if err := svc.reviewRemovalEligibility(ctx, info); err != nil {
			return err
		}
		count, err := svc.countLiveTabsInWorktree(ctx, canonical)
		if err != nil {
			return err
		}
		if count != 0 {
			return errors.New("open tabs still use this checkout")
		}
		if err := svc.checkRetiringWorktreeTabs(ctx, canonical); err != nil {
			return err
		}
		if err := svc.checkWorktreeQuakeReferences(ctx, canonical); err != nil {
			return err
		}
		if _, err := selection.verify(ctx); err != nil {
			return err
		}
		if _, err := svc.worktreeRemovalSelections.read(request.GetRemovalSelectionId(), caller.UserID, canonical, svc.Clock.Now(), true); err != nil {
			return err
		}
		if err := (gitutil.Repository{GitDir: info.CommonDir}).Run(ctx, "worktree", "remove", info.TopLevel); err != nil {
			response = &leapmuxv1.RemoveGitWorktreeResponse{
				ReviewedOutcome:   leapmuxv1.ReviewedWorktreeRemovalOutcome_REVIEWED_WORKTREE_REMOVAL_OUTCOME_UNCERTAIN,
				ReviewedErrorHint: truncateGitHint(err.Error(), maxDegradedHintDetail),
			}
			return nil
		}
		response = &leapmuxv1.RemoveGitWorktreeResponse{
			ReviewedOutcome: leapmuxv1.ReviewedWorktreeRemovalOutcome_REVIEWED_WORKTREE_REMOVAL_OUTCOME_CONFIRMED,
		}
		if err := svc.retireRemovedCheckoutTracking(ctx, info); err != nil {
			response.CleanupWarning = err.Error()
		}
		return nil
	})
	if err != nil {
		return refuse(err)
	}
	return response
}

func (svc *Service) checkRetiringWorktreeTabs(ctx context.Context, checkout string) error {
	dirs, err := svc.Queries.ListRetiringTabWorkingDirs(ctx, db.ListRetiringTabWorkingDirsParams{
		AgentTabType:         int64(leapmuxv1.TabType_TAB_TYPE_AGENT),
		TerminalTabType:      int64(leapmuxv1.TabType_TAB_TYPE_TERMINAL),
		CancelRequestedState: creationCancelRequested,
	})
	if err != nil {
		return fmt.Errorf("read tabs still stopping: %w", err)
	}
	matches, err := matchPhysicalWorktreeReferences(ctx, checkout, dirs)
	if err != nil {
		return err
	}
	for _, contained := range matches {
		if contained {
			return errors.New("a tab that uses this checkout is still stopping")
		}
	}
	return nil
}

func (svc *Service) retireRemovedCheckoutTracking(ctx context.Context, info *gitPathInfo) error {
	tracked, err := svc.Queries.GetWorktreeByPath(ctx, info.TopLevel)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("check the removed worktree's tracking row: %w", err)
	}
	if _, err := os.Lstat(info.TopLevel); !errors.Is(err, os.ErrNotExist) {
		return errors.New("the worktree path changed before tracking cleanup")
	}
	if tracked.BranchName != info.BranchName || !pathutil.SamePath(tracked.RepoGitDir, info.CommonDir) {
		return errors.New("the tracking row refers to a different worktree")
	}
	return svc.Queries.DeleteWorktree(ctx, tracked.ID)
}

func (svc *Service) inspectReviewedBranchDeletion(ctx context.Context, caller channel.Caller, path string) (*leapmuxv1.InspectBranchDeletionResponse, error) {
	info, err := queryGitPathInfo(ctx, path)
	if err != nil {
		return nil, err
	}
	if !info.IsWorktree {
		return svc.inspectBranchDeletion(ctx, path, "")
	}
	response := &leapmuxv1.InspectBranchDeletionResponse{
		IsWorktree: true, WorktreePath: info.TopLevel, BranchName: branchOrShortSHA(info),
	}
	tracked, err := svc.Queries.GetWorktreeByPath(ctx, pathutil.Canonicalize(info.TopLevel))
	if err == nil {
		response.WorktreeId = tracked.ID
	} else if !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	if err := svc.checkSafeCheckoutReads(ctx, info.TopLevel); err != nil {
		response.WorktreeRemovalBlockedReason = err.Error()
		return response, nil
	}
	if err := svc.checkReviewedRemoval(ctx, info); err != nil {
		response.WorktreeRemovalBlockedReason = err.Error()
	}
	if info.BranchName == "" || info.HeadSHA == "" {
		return response, nil
	}
	snapshot, err := gatherBranchSnapshot(ctx, info.TopLevel, info.BranchName)
	if err != nil {
		return nil, err
	}
	response.GitState = snapshot.toProto(info.BranchName)
	if response.WorktreeRemovalBlockedReason != "" {
		return response, nil
	}
	if err := svc.checkRetiringWorktreeTabs(ctx, info.TopLevel); err != nil {
		response.WorktreeRemovalBlockedReason = err.Error()
		return response, nil
	}
	if !caller.Allows(leapmuxv1.Scope_SCOPE_GIT_WRITE) {
		response.WorktreeRemovalBlockedReason = "Deleting a worktree requires Git write access"
		return response, nil
	}
	selection, err := svc.prepareWorktreeRemoval(ctx, caller.UserID, info)
	if err != nil {
		response.WorktreeRemovalBlockedReason = err.Error()
		return response, nil
	}
	response.RemovalSelectionId = selection
	return response, nil
}
