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
	"time"
	"unicode"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/channel"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/leapmux/leapmux/internal/worker/gitutil"
	"github.com/leapmux/leapmux/util/pathutil"
)

const (
	// reviewedRemovalTeardownMargin covers the steps of one close that no
	// budget limits: closeDB, the KEEP continuation, and the wait for the
	// creation lock.
	reviewedRemovalTeardownMargin = 10 * time.Second
	// reviewedRemovalTeardownPoll is the interval at which a reviewed removal
	// checks the tabs that it waits for.
	reviewedRemovalTeardownPoll = 250 * time.Millisecond
	reviewedRemovalPollTag      = "reviewed-removal-poll"
)

// reviewedRemovalTeardownWait is the longest time that a reviewed removal
// waits for the tabs that its caller closes: the budget of one close, its two
// attempts, and a margin. It derives from the values that limit one close, so
// it cannot drift below them.
func (svc *Service) reviewedRemovalTeardownWait() time.Duration {
	return contracts.TabCloseBudget + 2*svc.creationAttemptTimeout() + reviewedRemovalTeardownMargin
}

type worktreeRemovalSelection struct {
	owner    userid.UserID
	identity selectedWorktreeIdentity
	commonID worktreeDirectoryID
	branch   string
	head     string
}

type worktreeRemovalSelections struct {
	reviewedGitSelections[worktreeRemovalSelection]
}

func (s *worktreeRemovalSelections) read(selectionID string, owner userid.UserID, path string, now time.Time, consume bool) (worktreeRemovalSelection, error) {
	selection, ok := s.reviewedGitSelections.read(selectionID, owner, path, now, consume)
	if !ok {
		return worktreeRemovalSelection{}, errors.New("review the worktree again before deleting it")
	}
	return selection, nil
}

// renew extends the lifetime of a selection to until. The removal renews its
// selection for its wait, because the lifetime runs from the inspection, which
// can precede the confirmation by minutes.
func (s *worktreeRemovalSelections) renew(selectionID string, owner userid.UserID, path string, now, until time.Time) error {
	if !s.reviewedGitSelections.renew(selectionID, owner, path, now, until) {
		return errors.New("review the worktree again before deleting it")
	}
	return nil
}

func (selection worktreeRemovalSelection) reviewOwner() userid.UserID { return selection.owner }

// matchesReviewPath accepts the recorded checkout top-level under the host's
// path rules, so an equivalent spelling of the same directory still matches.
func (selection worktreeRemovalSelection) matchesReviewPath(path string) bool {
	return pathutil.SamePath(path, selection.identity.Path)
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
	return svc.worktreeRemovalSelections.put(selection, svc.Clock.Now())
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
	// One full-index scan with `--stage -v -z` returns both the leading tag
	// (`S`/lowercase for skip-worktree or assume-unchanged) and the mode
	// (`160000 ` for gitlink submodules) per entry.
	index, err := gitutil.Bytes(ctx, top, "ls-files", "--stage", "-v", "-z")
	if err != nil {
		return nil, "", fmt.Errorf("read the worktree index: %w", err)
	}
	for record := range bytes.SplitSeq(index, []byte{0}) {
		if len(record) == 0 {
			continue
		}
		if len(record) > 2 && bytes.HasPrefix(record[2:], []byte("160000 ")) {
			return nil, "", errors.New("this checkout has a submodule")
		}
		tag := record[0]
		if tag == 'S' || (tag >= 'a' && tag <= 'z') {
			return nil, "", errors.New("the checkout has hidden tracked files in its Git index")
		}
	}
	cfg, err := readLocalGitConfigRegexp(ctx, top, `^(filter\..*\.(clean|process)|core\.sparsecheckout|index\.sparse)$`)
	if err != nil {
		return nil, "", errors.New("the Worker could not rule out executable Git filters")
	}
	for key, value := range cfg {
		if strings.HasPrefix(key, "filter.") {
			return nil, "", errors.New("the Worker could not rule out executable Git filters")
		}
		switch strings.ToLower(value) {
		case "false", "no", "off", "0":
		default:
			return nil, "", errors.New("the Worker cannot verify a sparse checkout for deletion")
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
	return observeReviewedCheckoutWithTracked(ctx, top, dirs, tracked, reviewRoots)
}

func observeReviewedCheckoutWithTracked(ctx context.Context, top string, dirs, tracked, reviewRoots []string) (worktreeContainment, error) {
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

func (svc *Service) removeReviewedWorktree(ctx context.Context, caller channel.Caller, request *leapmuxv1.RemoveReviewedWorktreeRequest, path string) *leapmuxv1.RemoveReviewedWorktreeResponse {
	refuse := func(err error) *leapmuxv1.RemoveReviewedWorktreeResponse {
		return &leapmuxv1.RemoveReviewedWorktreeResponse{
			Outcome:   leapmuxv1.ReviewedWorktreeRemovalOutcome_REVIEWED_WORKTREE_REMOVAL_OUTCOME_REFUSED,
			ErrorHint: reviewedGitDiagnostic(err.Error()),
		}
	}
	canonical := pathutil.CanonicalizeAbsent(path)
	now := svc.Clock.Now()
	selection, err := svc.worktreeRemovalSelections.read(request.GetRemovalSelectionId(), caller.UserID, canonical, now, false)
	if err != nil {
		return refuse(err)
	}
	until := now.Add(svc.reviewedRemovalTeardownWait() + branchMutationTimeout)
	if err := svc.worktreeRemovalSelections.renew(request.GetRemovalSelectionId(), caller.UserID, canonical, now, until); err != nil {
		return refuse(err)
	}
	// The wait holds no lock, so a waiting removal never blocks a tab
	// admission. The verification below decides every refusal.
	if err := svc.awaitClosingTabs(ctx, caller.UserID, selection.identity.Path, request.GetClosingTabs()); err != nil {
		return refuse(err)
	}
	ctx, cancel := context.WithTimeout(ctx, branchMutationTimeout)
	defer cancel()
	unlock := svc.worktreeLifecycle.remove(canonical)
	defer unlock()
	var response *leapmuxv1.RemoveReviewedWorktreeResponse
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
			response = &leapmuxv1.RemoveReviewedWorktreeResponse{
				Outcome:   leapmuxv1.ReviewedWorktreeRemovalOutcome_REVIEWED_WORKTREE_REMOVAL_OUTCOME_UNCERTAIN,
				ErrorHint: reviewedGitDiagnostic(err.Error()),
			}
			return nil
		}
		response = &leapmuxv1.RemoveReviewedWorktreeResponse{
			Outcome: leapmuxv1.ReviewedWorktreeRemovalOutcome_REVIEWED_WORKTREE_REMOVAL_OUTCOME_CONFIRMED,
			// The branch goes with the worktree, under the same index lock,
			// at the commit that the user reviewed.
			BranchCleanup: deleteRemovedWorktreeBranch(ctx, repository, selection.branch, selection.head),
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

// awaitClosingTabs waits for the tabs that the caller closes for a removal of
// checkout, in two stages:
//  1. While a tab of closing is live, or is in a teardown or a cancellation.
//  2. Then it reaps each open quake shell inside checkout that no live tab
//     uses, as closeQuakeTerminalIfUnused would, and waits while a quake shell
//     inside checkout is retiring.
//
// It polls on svc.Clock, and stops waiting after reviewedRemovalTeardownWait.
// It returns nil when both stages end or when that time passes, because the
// verification after it decides every refusal. It returns an error when the
// Worker shuts down or a read fails.
func (svc *Service) awaitClosingTabs(ctx context.Context, owner userid.UserID, checkout string, closing []*leapmuxv1.TabIdent) error {
	deadline := svc.Clock.Now().Add(svc.reviewedRemovalTeardownWait())
	waitWhile := func(busy func() (bool, error)) error {
		for {
			if svc.shuttingDown.Load() {
				return errors.New("the Worker is shutting down")
			}
			waiting, err := busy()
			if err != nil || !waiting || svc.Clock.Now().After(deadline) {
				return err
			}
			timer := svc.Clock.NewTimer(reviewedRemovalTeardownPoll, reviewedRemovalPollTag)
			select {
			case <-ctx.Done():
				timer.Stop()
				return ctx.Err()
			case <-timer.C:
			}
		}
	}
	if err := waitWhile(func() (bool, error) { return svc.closingTabsRemain(ctx, owner, closing) }); err != nil {
		return err
	}
	if err := svc.reapCheckoutQuakeShells(ctx, checkout); err != nil {
		return err
	}
	return waitWhile(func() (bool, error) { return svc.checkoutQuakeShellRetiring(ctx, checkout) })
}

// closingTabsRemain reports whether a tab of closing is live, or is in a
// teardown or a cancellation. It reads the live tabs first: a close inserts
// its teardown before it retires its row, so a running close appears in at
// least one of the two reads.
func (svc *Service) closingTabsRemain(ctx context.Context, owner userid.UserID, closing []*leapmuxv1.TabIdent) (bool, error) {
	if len(closing) == 0 {
		return false, nil
	}
	live, err := svc.liveWorktreeTabs(ctx)
	if err != nil {
		return false, err
	}
	for _, tab := range live {
		for _, listed := range closing {
			if tab.key.tabType == listed.GetTabType() && tab.key.tabID == listed.GetTabId() {
				return true, nil
			}
		}
	}
	return svc.tabsClosing(owner.String(), closing), nil
}

// reapCheckoutQuakeShells closes each open quake shell whose directory is
// inside checkout and has no live tab. The review ignored such a shell, so the
// user confirmed a deletion that the shell cannot keep.
func (svc *Service) reapCheckoutQuakeShells(ctx context.Context, checkout string) error {
	unused, _, err := unusedQuakeTerminals(ctx, svc.Queries, svc.QuakeTerminals.ListOpen)
	if err != nil || len(unused) == 0 {
		return err
	}
	dirs := make([]string, 0, len(unused))
	for _, shell := range unused {
		dirs = append(dirs, shell.WorkingDir)
	}
	containment, err := svc.observeReviewedCheckout(ctx, checkout, dirs, nil)
	if err != nil {
		return err
	}
	for _, shell := range unused {
		if containment.matched[shell.WorkingDir] {
			svc.closeQuakeTerminal(shell.ID)
		}
	}
	return nil
}

// checkoutQuakeShellRetiring reports whether a retiring quake shell works
// inside checkout. closeQuakeTerminal finishes a retirement on a goroutine, so
// the removal polls for it.
func (svc *Service) checkoutQuakeShellRetiring(ctx context.Context, checkout string) (bool, error) {
	dirs := svc.QuakeTerminals.removalReferenceDirs(false)
	if len(dirs) == 0 {
		return false, nil
	}
	containment, err := svc.observeReviewedCheckout(ctx, checkout, dirs, nil)
	if err != nil {
		return false, err
	}
	for _, dir := range dirs {
		if containment.matched[dir] {
			return true, nil
		}
	}
	return false, nil
}

func reviewedGitDiagnostic(detail string) string {
	firstLine, _, _ := strings.Cut(strings.TrimSpace(detail), "\n")
	firstLine = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, firstLine)
	return truncateGitDiagnostic(firstLine, maxDegradedHintDetail)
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
		// The first discovery is authoritative here. An empty hint keeps the
		// ordinary inspection from starting a snapshot for a stale branch.
		return svc.inspectBranchDeletionWithPathInfo(ctx, path, "", info)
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
