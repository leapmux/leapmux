package service

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode"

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

func captureRemovalSelection(owner userid.UserID, info *gitPathInfo) (worktreeRemovalSelection, error) {
	if owner.IsZero() || !info.IsWorktree || info.BranchName == "" || info.HeadSHA == "" {
		return worktreeRemovalSelection{}, errors.New("the worktree must have an attached branch that keeps its current commit")
	}
	identity, err := captureSelectedWorktree(info)
	if err != nil {
		return worktreeRemovalSelection{}, err
	}
	commonID, err := worktreeDirectoryIdentity(info.CommonDir)
	if err != nil {
		return worktreeRemovalSelection{}, err
	}
	if !commonID.known() || !identity.CheckoutID.known() || !identity.GitDirID.known() {
		return worktreeRemovalSelection{}, errSelectedWorktreeUnproved
	}
	return worktreeRemovalSelection{
		owner: owner, identity: identity, commonID: commonID, branch: info.BranchName, head: info.HeadSHA,
	}, nil
}

func (svc *Service) storeRemovalSelection(selection worktreeRemovalSelection) string {
	now := svc.Clock.Now()
	selection.expiresAt = now.Add(checkoutSelectionLifetime)
	return svc.worktreeRemovalSelections.put(selection, now)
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

// readReviewedCheckoutStatus checks containment, Gitlinks, filters and index
// flags before running commands that read working files. The same status
// supplies both removal eligibility and the user's change summary.
func (svc *Service) readReviewedCheckoutStatus(ctx context.Context, info *gitPathInfo, containment worktreeContainment) (status []byte, blocked string, err error) {
	if containment.blocked != nil {
		return nil, "", containment.blocked
	}
	top := info.TopLevel
	index, err := gitutil.Bytes(ctx, top, "ls-files", "--stage", "-z")
	if err != nil {
		return nil, "", fmt.Errorf("read the worktree index: %w", err)
	}
	for record := range bytes.SplitSeq(index, []byte{0}) {
		if bytes.HasPrefix(record, []byte("160000 ")) {
			return nil, "", errors.New("this checkout has a submodule")
		}
	}
	if filters, err := readGitConfigRegexp(ctx, top, `^filter\..*\.(clean|process)$`); err != nil || len(filters) != 0 {
		return nil, "", errors.New("the Worker could not rule out executable Git filters")
	}
	sparse, err := readGitConfigRegexp(ctx, top, `^(core\.sparsecheckout|index\.sparse)$`)
	if err != nil {
		return nil, "", errors.New("the Worker could not verify sparse checkout settings")
	}
	for _, value := range sparse {
		switch strings.ToLower(value) {
		case "false", "no", "off", "0":
		default:
			return nil, "", errors.New("the Worker cannot verify a sparse checkout for deletion")
		}
	}
	flags, err := gitutil.Bytes(ctx, top, "ls-files", "-v", "-z")
	if err != nil {
		return nil, "", fmt.Errorf("read the worktree index flags: %w", err)
	}
	for record := range bytes.SplitSeq(flags, []byte{0}) {
		if len(record) == 0 {
			continue
		}
		tag := record[0]
		if tag == 'S' || (tag >= 'a' && tag <= 'z') {
			return nil, "", errors.New("the checkout has hidden tracked files in its Git index")
		}
	}
	if info.IsWorktree {
		if info.BranchName == "" || info.HeadSHA == "" {
			return nil, "only an attached linked worktree can be deleted here", nil
		}
		reason, err := svc.worktreeRemovalBlockedReason(ctx, top, info)
		if err != nil || reason != "" {
			return nil, reason, err
		}
	}
	status, err = gitutil.Bytes(ctx, top, "status", "--porcelain=v2", "-z", "--untracked-files=all", "--ignore-submodules=none")
	if err != nil {
		return nil, "", fmt.Errorf("read the worktree status: %w", err)
	}
	if info.IsWorktree && len(status) != 0 {
		blocked = "the worktree has uncommitted changes"
	}
	return status, blocked, nil
}

func (svc *Service) observeReviewedCheckout(ctx context.Context, top string, dirs, reviewRoots []string) (worktreeContainment, error) {
	tracked, err := svc.Queries.ListTrackedWorktreePaths(ctx)
	if err != nil {
		return worktreeContainment{}, err
	}
	protected := make([]string, 0, len(tracked)+len(reviewRoots))
	protected = append(protected, tracked...)
	protected = append(protected, reviewRoots...)
	return observeWorktreeContainment(ctx, top, dirs, protected)
}

func reviewedCheckoutSnapshot(ctx context.Context, info *gitPathInfo, status []byte) (branchSnapshot, error, error) {
	snapshot := branchSnapshot{hasChanges: len(status) != 0}
	hasTrackedChanges := false
	for _, entry := range parseStatusV2(status) {
		if entry.GetUnstagedStatus() == leapmuxv1.GitFileStatusCode_GIT_FILE_STATUS_CODE_UNTRACKED {
			snapshot.diffUntracked++
		} else {
			hasTrackedChanges = true
		}
	}
	if hasTrackedChanges {
		diffArgs := []string{"--shortstat", "HEAD"}
		if info.HeadSHA == "" {
			diffArgs[1] = "--cached"
		}
		diff, err := gitutil.DiffBytes(ctx, info.TopLevel, diffArgs...)
		if err != nil {
			return snapshot, nil, fmt.Errorf("read the worktree change counts: %w", err)
		}
		snapshot.diffAdded, snapshot.diffDeleted = parseDiffShortstat(string(diff))
	}
	var pushErr error
	snapshot.push, pushErr = pushStatusForPath(ctx, info.TopLevel, info.BranchName)
	return snapshot, pushErr, nil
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
			ReviewedErrorHint: reviewedGitDiagnostic(err.Error()),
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
		if err := svc.verifyReviewedRemovalEligibility(ctx, info, true); err != nil {
			return err
		}
		if _, err := selection.verify(ctx); err != nil {
			return err
		}
		if _, err := svc.worktreeRemovalSelections.read(request.GetRemovalSelectionId(), caller.UserID, canonical, svc.Clock.Now(), true); err != nil {
			return err
		}
		repository := gitutil.Repository{GitDir: info.CommonDir}
		run := svc.reviewedWorktreeRemoveRun
		if run == nil {
			run = func(ctx context.Context, repository gitutil.Repository, path string) error {
				return repository.Run(ctx, "worktree", "remove", path)
			}
		}
		if err := run(ctx, repository, info.TopLevel); err != nil {
			response = &leapmuxv1.RemoveGitWorktreeResponse{
				ReviewedOutcome:   leapmuxv1.ReviewedWorktreeRemovalOutcome_REVIEWED_WORKTREE_REMOVAL_OUTCOME_UNCERTAIN,
				ReviewedErrorHint: reviewedGitDiagnostic(err.Error()),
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

func reviewedGitDiagnostic(detail string) string {
	firstLine, _, _ := strings.Cut(strings.TrimSpace(detail), "\n")
	firstLine = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, firstLine)
	text, truncated := sanitizeUTF8TruncatedWithinBudget([]byte(firstLine), false, maxDegradedHintDetail)
	if truncated {
		text, _ = sanitizeUTF8TruncatedWithinBudget([]byte(text), false, maxDegradedHintDetail-int64(len("…")))
		text += "…"
	}
	return text
}

func (svc *Service) verifyReviewedRemovalEligibility(ctx context.Context, info *gitPathInfo, final bool) error {
	// Retirement records its pending reference before it removes the live row.
	// Read live first so that a concurrent close appears in at least one set.
	var liveDirs []string
	if final {
		live, err := svc.liveWorktreeTabs(ctx)
		if err != nil {
			return err
		}
		liveDirs, err = worktreeReferenceDirs(live)
		if err != nil {
			return err
		}
	}
	retiring, err := svc.retiringWorktreeTabs(ctx)
	if err != nil {
		return err
	}
	retiringDirs, err := worktreeReferenceDirs(retiring)
	if err != nil {
		return err
	}
	quakeDirs := svc.QuakeTerminals.removalReferenceDirs(final)
	dirs := append(liveDirs, retiringDirs...)
	dirs = append(dirs, quakeDirs...)
	containment, err := svc.observeReviewedCheckout(ctx, info.TopLevel, dirs, nil)
	if err != nil {
		return err
	}
	for _, references := range []struct {
		dirs   []string
		reason string
	}{
		{retiringDirs, "a tab that uses this checkout is still stopping"},
		{quakeDirs, "a quake terminal still uses the checkout or is stopping"},
		{liveDirs, "open tabs still use this checkout"},
	} {
		for _, dir := range references.dirs {
			if containment.matched[dir] {
				return errors.New(references.reason)
			}
		}
	}
	_, blocked, err := svc.readReviewedCheckoutStatus(ctx, info, containment)
	if err != nil {
		return err
	}
	if blocked != "" {
		return errors.New(blocked)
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
	if svc.beforeReviewedTrackingRetirementFn != nil {
		svc.beforeReviewedTrackingRetirementFn()
	}
	retired, err := svc.Queries.RetireReviewedWorktreeTracking(ctx, db.RetireReviewedWorktreeTrackingParams{
		ID: tracked.ID, WorktreePath: tracked.WorktreePath, RepoRoot: tracked.RepoRoot,
		RepoGitDir: tracked.RepoGitDir, BranchName: tracked.BranchName,
	})
	if err != nil {
		return err
	}
	if retired != 1 {
		return errors.New("the worktree's tracking row changed before cleanup")
	}
	return nil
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
		if pathutil.SamePath(tracked.RepoGitDir, info.CommonDir) && tracked.BranchName == info.BranchName {
			response.WorktreeId = tracked.ID
		}
	} else if !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	selection, selectionErr := captureRemovalSelection(caller.UserID, info)
	if selectionErr != nil {
		response.WorktreeRemovalBlockedReason = selectionErr.Error()
		return response, nil
	}
	retiring, err := svc.retiringWorktreeTabs(ctx)
	if err != nil {
		return nil, err
	}
	dirs, err := worktreeReferenceDirs(retiring)
	if err != nil {
		response.WorktreeRemovalBlockedReason = err.Error()
		return response, nil
	}
	dirs = append(dirs, svc.QuakeTerminals.removalReferenceDirs(false)...)
	containment, err := svc.observeReviewedCheckout(ctx, info.TopLevel, dirs, nil)
	if err != nil {
		response.WorktreeRemovalBlockedReason = err.Error()
		return response, nil
	}
	for _, dir := range dirs {
		if containment.matched[dir] {
			response.WorktreeRemovalBlockedReason = "a tab that uses this checkout is still stopping"
			return response, nil
		}
	}
	status, blocked, err := svc.readReviewedCheckoutStatus(ctx, info, containment)
	if err != nil {
		response.WorktreeRemovalBlockedReason = err.Error()
		return response, nil
	}
	response.WorktreeRemovalBlockedReason = blocked
	if status != nil || blocked == "" {
		snapshot, _, err := reviewedCheckoutSnapshot(ctx, info, status)
		if err != nil {
			return nil, err
		}
		response.GitState = snapshot.toProto(info.BranchName)
	}
	if _, err := selection.verify(ctx); err != nil {
		response.WorktreeRemovalBlockedReason = err.Error()
		response.GitState = nil
	}
	if response.WorktreeRemovalBlockedReason != "" {
		return response, nil
	}
	if !caller.Allows(leapmuxv1.Scope_SCOPE_GIT_WRITE) {
		response.WorktreeRemovalBlockedReason = "Deleting a worktree requires Git write access"
		return response, nil
	}
	response.RemovalSelectionId = svc.storeRemovalSelection(selection)
	return response, nil
}
