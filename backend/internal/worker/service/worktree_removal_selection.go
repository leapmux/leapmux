package service

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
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
	"golang.org/x/sync/errgroup"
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
	owner        userid.UserID
	identity     checkoutPaths
	guards       *directoryGuards
	branch       string
	head         string
	forceReasons []worktreeForceReason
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

func (selection worktreeRemovalSelection) matchesReviewPath(path string) bool {
	return filepath.Clean(path) == filepath.Clean(selection.identity.Path)
}

func (selection worktreeRemovalSelection) releaseReview() { selection.guards.close() }

func (selection worktreeRemovalSelection) consumeReview() error {
	return selection.guards.verifyAndClose()
}

func captureRemovalSelection(owner userid.UserID, info *gitPathInfo) (worktreeRemovalSelection, error) {
	if owner.IsZero() || info == nil || !info.IsWorktree || info.BranchName == "" || info.HeadSHA == "" {
		return worktreeRemovalSelection{}, errors.New("the worktree must have an attached branch that keeps its current commit")
	}
	guards, err := guardDirectories(info.TopLevel, info.GitDir, info.CommonDir)
	if err != nil {
		return worktreeRemovalSelection{}, err
	}
	identity, err := verifiedWorktreePaths(info)
	if err != nil {
		guards.close()
		return worktreeRemovalSelection{}, err
	}
	return worktreeRemovalSelection{owner: owner, identity: identity, guards: guards, branch: info.BranchName, head: info.HeadSHA}, nil
}

func (svc *Service) storeRemovalSelection(selection worktreeRemovalSelection) string {
	return svc.worktreeRemovalSelections.put(selection, svc.Clock.Now())
}

func (selection worktreeRemovalSelection) verify(ctx context.Context) (*gitPathInfo, error) {
	if selection.owner.IsZero() || selection.guards == nil || selection.guards.verify() != nil {
		return nil, errSelectedWorktreeChanged
	}
	info, err := queryGitPathInfo(ctx, selection.identity.Path)
	if err != nil {
		return nil, errors.New("the selected checkout is unavailable. Review it again")
	}
	current, err := verifiedWorktreePaths(info)
	if err != nil || current != selection.identity || selection.guards.verify() != nil {
		return nil, errSelectedWorktreeChanged
	}
	if info.BranchName != selection.branch || info.HeadSHA != selection.head {
		return nil, errors.New("the selected checkout changed. Review it again")
	}
	return info, nil
}

type worktreeForceReasonKind uint8

const (
	worktreeForceReasonUncommittedChanges worktreeForceReasonKind = iota + 1
	worktreeForceReasonCommitLoss
	worktreeForceReasonInitializedSubmodule
	worktreeForceReasonNestedCheckout
	worktreeForceReasonFilterConfigUnreadable
	worktreeForceReasonLocalGitFilters
	worktreeForceReasonSparseCheckout
	worktreeForceReasonHiddenIndexFlags
)

type worktreeForceReason struct {
	kind worktreeForceReasonKind
	path string
	// loss is set for worktreeForceReasonCommitLoss. A reviewed reason covers a
	// current one only when both report the same loss.
	loss commitLoss
}

func (r worktreeForceReason) String() string {
	switch r.kind {
	case worktreeForceReasonUncommittedChanges:
		return "The worktree has uncommitted or untracked changes"
	case worktreeForceReasonCommitLoss:
		return r.loss.String()
	case worktreeForceReasonInitializedSubmodule:
		return fmt.Sprintf("Initialized submodule %q (its contents were not inspected)", r.path)
	case worktreeForceReasonNestedCheckout:
		return fmt.Sprintf("Nested Git checkout %q (its contents were not inspected)", r.path)
	case worktreeForceReasonFilterConfigUnreadable:
		return "The Worker could not rule out executable Git filters; working files were not inspected"
	case worktreeForceReasonLocalGitFilters:
		return "The checkout defines local Git filters; working files were not inspected"
	case worktreeForceReasonSparseCheckout:
		return "The checkout uses sparse-checkout; LeapMux cannot verify all working files"
	case worktreeForceReasonHiddenIndexFlags:
		return "The Git index hides tracked files (skip-worktree or assume-unchanged)"
	default:
		return "working files were not inspected"
	}
}

func formatWorktreeForceReasons(reasons []worktreeForceReason) []string {
	if len(reasons) == 0 {
		return nil
	}
	formatted := make([]string, len(reasons))
	for i, reason := range reasons {
		formatted[i] = reason.String()
	}
	return formatted
}

// worktreeRemovalPolicy classifies a checkout into a never-overridable hard
// block or a set of forceable warnings, while collecting working-tree status
// safely without executing untrusted local or submodule Git filters.
type worktreeRemovalPolicy struct {
	hardBlock             string
	containmentBlocked    bool
	forceReasons          []worktreeForceReason
	status                []byte
	statusSkipped         bool
	uninspectedReasons    []worktreeForceReason
	initializedSubmodules []string
	hasStagedGitlinks     bool
	hasMissingGitlinkDir  bool
}

type policyEvalOptions struct {
	requireAttachedBranch bool
	hardBlocksOnly        bool
	needStatusDetails     bool
	skipWorktreeLockCheck bool
	// skipCommitLoss leaves out the commits that the removal loses. It is for a
	// removal that keeps the branch, and for a review that offers no removal.
	skipCommitLoss bool
	// dropIgnoredCheckouts leaves out each checkout in a folder that Git ignores (see checkoutsWithOwnWork). It is for a
	// removal that nobody can ask about.
	dropIgnoredCheckouts bool
}

func (p worktreeRemovalPolicy) firstUninspectedReason() string {
	if len(p.uninspectedReasons) > 0 {
		return p.uninspectedReasons[0].String()
	}
	return "working files were not inspected"
}

func isPathAtOrInside(rel string, roots []string) bool {
	fold := runtime.GOOS == "windows" || runtime.GOOS == "darwin"
	for _, root := range roots {
		if len(rel) == len(root) {
			if (fold && strings.EqualFold(rel, root)) || (!fold && rel == root) {
				return true
			}
			continue
		}
		if len(rel) > len(root) && rel[len(root)] == '/' {
			prefix := rel[:len(root)]
			if (fold && strings.EqualFold(prefix, root)) || (!fold && prefix == root) {
				return true
			}
		}
	}
	return false
}

func isDirEmpty(path string) (bool, error) {
	f, err := os.Open(path) //nolint:forbidigo // A directory of a worktree.
	if err != nil {
		return false, err
	}
	defer func() { _ = f.Close() }()
	_, err = f.Readdirnames(1)
	if errors.Is(err, io.EOF) {
		return true, nil
	}
	return false, err
}

func worktreeRemovalBlockedVerdict(reason string) *leapmuxv1.WorktreeRemovalVerdict {
	if reason == "" {
		return nil
	}
	return &leapmuxv1.WorktreeRemovalVerdict{
		State: &leapmuxv1.WorktreeRemovalVerdict_BlockedReason{BlockedReason: reason},
	}
}

func worktreeRemovalForceVerdict(reasons []worktreeForceReason) *leapmuxv1.WorktreeRemovalVerdict {
	if len(reasons) == 0 {
		return nil
	}
	return &leapmuxv1.WorktreeRemovalVerdict{
		State: &leapmuxv1.WorktreeRemovalVerdict_ForceRequired{
			ForceRequired: &leapmuxv1.WorktreeRemovalForceReasons{
				Reasons:    formatWorktreeForceReasons(reasons),
				CommitLoss: commitLossIn(reasons).toProto(),
			},
		},
	}
}

// commitLossIn returns the loss that reasons report, or nil.
func commitLossIn(reasons []worktreeForceReason) *commitLoss {
	for _, reason := range reasons {
		if reason.kind == worktreeForceReasonCommitLoss {
			return &reason.loss
		}
	}
	return nil
}

func forceReasonsCoveredBy(current, reviewed []worktreeForceReason) bool {
	for _, reason := range current {
		if !slices.Contains(reviewed, reason) {
			return false
		}
	}
	return true
}

func forceReasonStringsCoveredBy(current []worktreeForceReason, reviewed []string) bool {
	for _, reason := range current {
		if !slices.Contains(reviewed, reason.String()) {
			return false
		}
	}
	return true
}

func formatForceRemovalRequired(reasons []worktreeForceReason) string {
	if len(reasons) == 0 {
		return "force deletion is required"
	}
	return "force deletion is required: " + strings.Join(formatWorktreeForceReasons(reasons), "; ")
}

func (svc *Service) evaluateLiveWorktreeRemovalPolicy(ctx context.Context, info *gitPathInfo, opts policyEvalOptions) (worktreeRemovalPolicy, error) {
	containment, err := svc.observeReviewedCheckout(ctx, info.TopLevel, nil, nil)
	if err != nil {
		return worktreeRemovalPolicy{}, err
	}
	return svc.evaluateWorktreeRemovalPolicyWithOptions(ctx, info, containment, opts)
}

// evaluateWorktreeRemovalPolicy checks containment, Gitlinks, local Git
// filters, sparse-checkout settings, and hidden index flags before running
// commands that read working files. Uninitialized submodules (empty stub
// directories) do not block or require force deletion.
func (svc *Service) evaluateWorktreeRemovalPolicy(ctx context.Context, info *gitPathInfo, containment worktreeContainment, requireAttachedBranch bool) (worktreeRemovalPolicy, error) {
	return svc.evaluateWorktreeRemovalPolicyWithOptions(ctx, info, containment, policyEvalOptions{
		requireAttachedBranch: requireAttachedBranch,
		needStatusDetails:     true,
	})
}

func (svc *Service) evaluateWorktreeRemovalPolicyWithOptions(ctx context.Context, info *gitPathInfo, containment worktreeContainment, opts policyEvalOptions) (worktreeRemovalPolicy, error) {
	if containment.blocked != nil {
		return worktreeRemovalPolicy{hardBlock: containment.blocked.Error(), containmentBlocked: true, statusSkipped: true}, nil
	}
	top := info.TopLevel
	policy := worktreeRemovalPolicy{}
	if info.IsWorktree && !opts.skipWorktreeLockCheck {
		if opts.requireAttachedBranch && (info.BranchName == "" || info.HeadSHA == "") {
			policy.hardBlock = "only an attached linked worktree can be deleted here"
		} else {
			reason, err := svc.worktreeRemovalBlockedReason(ctx, top, info)
			if err != nil {
				return worktreeRemovalPolicy{}, err
			}
			policy.hardBlock = reason
		}
	}
	if opts.hardBlocksOnly || (!opts.needStatusDetails && policy.hardBlock != "") {
		policy.statusSkipped = true
		return policy, nil
	}

	// One full-index scan with `--stage -v -z` returns both the leading tag
	// (`S`/lowercase for skip-worktree or assume-unchanged) and the mode
	// (`160000 ` for gitlink submodules) per entry.
	index, err := gitutil.Bytes(ctx, top, "ls-files", "--stage", "-v", "-z")
	if err != nil {
		return worktreeRemovalPolicy{}, fmt.Errorf("read the worktree index: %w", err)
	}
	var gitlinkPaths []string
	hasHiddenIndexFlags := false
	for record := range bytes.SplitSeq(index, []byte{0}) {
		if len(record) == 0 {
			continue
		}
		if len(record) > 2 && bytes.HasPrefix(record[2:], []byte("160000 ")) {
			if _, pathBytes, ok := bytes.Cut(record, []byte{'\t'}); ok && len(pathBytes) > 0 {
				gitlinkPaths = append(gitlinkPaths, filepath.ToSlash(string(pathBytes)))
			}
		}
		tag := record[0]
		if tag == 'S' || (tag >= 'a' && tag <= 'z') {
			hasHiddenIndexFlags = true
		}
	}
	if len(gitlinkPaths) > 1 {
		slices.Sort(gitlinkPaths)
		gitlinkPaths = slices.Compact(gitlinkPaths)
	}

	// Inspect gitlink paths with plain filesystem calls only; never invoke git
	// inside a submodule so submodule filters and configs cannot execute.
	for _, rel := range gitlinkPaths {
		fullPath := filepath.Join(top, filepath.FromSlash(rel))
		st, statErr := os.Lstat(fullPath)
		switch {
		case errors.Is(statErr, os.ErrNotExist):
			// A deleted submodule stub directory makes `git worktree remove`
			// without `--force` fail with modified/untracked files.
			policy.hasMissingGitlinkDir = true
		case statErr == nil && st.IsDir():
			empty, readErr := isDirEmpty(fullPath)
			if readErr == nil && empty {
				// Uninitialized submodule: empty stub directory on disk.
			} else {
				policy.initializedSubmodules = append(policy.initializedSubmodules, rel)
			}
		default:
			policy.initializedSubmodules = append(policy.initializedSubmodules, rel)
		}
	}

	var nestedCheckouts []string
	if info.IsWorktree {
		for _, nestedRel := range containment.nestedGitPaths {
			if isPathAtOrInside(nestedRel, policy.initializedSubmodules) {
				continue
			}
			nestedCheckouts = append(nestedCheckouts, nestedRel)
		}
	}
	if opts.dropIgnoredCheckouts {
		if nestedCheckouts, err = checkoutsWithOwnWork(ctx, top, nestedCheckouts); err != nil {
			return worktreeRemovalPolicy{}, err
		}
	}

	cfg, cfgErr := readLocalGitConfigRegexp(ctx, top, `^(filter\..*\.(clean|process)|core\.sparsecheckout|index\.sparse)$`)
	if cfgErr != nil {
		policy.uninspectedReasons = append(policy.uninspectedReasons, worktreeForceReason{kind: worktreeForceReasonFilterConfigUnreadable})
	} else {
		hasLocalFilter := false
		isSparse := false
		for key, value := range cfg {
			if strings.HasPrefix(key, "filter.") {
				hasLocalFilter = true
				continue
			}
			switch strings.ToLower(value) {
			case "false", "no", "off", "0":
			default:
				isSparse = true
			}
		}
		if hasLocalFilter {
			policy.uninspectedReasons = append(policy.uninspectedReasons, worktreeForceReason{kind: worktreeForceReasonLocalGitFilters})
		}
		if isSparse {
			policy.uninspectedReasons = append(policy.uninspectedReasons, worktreeForceReason{kind: worktreeForceReasonSparseCheckout})
		}
	}
	if hasHiddenIndexFlags {
		policy.uninspectedReasons = append(policy.uninspectedReasons, worktreeForceReason{kind: worktreeForceReasonHiddenIndexFlags})
	}
	policy.statusSkipped = len(policy.uninspectedReasons) > 0

	hasUncommittedChanges := false
	if !policy.statusSkipped {
		untrackedFlag := "--untracked-files=normal"
		if opts.needStatusDetails {
			untrackedFlag = "--untracked-files=all"
		}
		status, err := gitutil.Bytes(ctx, top, "status", "--porcelain=v2", "-z", untrackedFlag, "--ignore-submodules=all")
		if err != nil {
			return worktreeRemovalPolicy{}, fmt.Errorf("read the worktree status: %w", err)
		}
		policy.status = status
		// `--ignore-submodules=all` hides staged gitlink additions, updates, and
		// deletions. Check the index against HEAD whenever status is empty so
		// staged removal of the sole submodule is also caught without spawning
		// an extra subprocess on already-dirty worktrees.
		if len(status) == 0 {
			if info.HeadSHA == "" {
				if len(index) > 0 {
					policy.hasStagedGitlinks = true
				}
			} else if diffErr := gitutil.Run(ctx, top, "diff-index", "--cached", "--quiet", "HEAD"); diffErr != nil {
				if native := nativeGitExit(diffErr); native != nil && native.ExitCode() == 1 {
					policy.hasStagedGitlinks = true
				} else {
					return worktreeRemovalPolicy{}, fmt.Errorf("read the worktree staged index: %w", diffErr)
				}
			}
		}
		hasUncommittedChanges = len(status) != 0 || policy.hasStagedGitlinks || policy.hasMissingGitlinkDir
	}

	if info.IsWorktree && policy.hardBlock == "" {
		if hasUncommittedChanges {
			policy.forceReasons = append(policy.forceReasons, worktreeForceReason{kind: worktreeForceReasonUncommittedChanges})
		}
		if !opts.skipCommitLoss {
			loss, err := readCommitLoss(ctx, gitutil.Repository{GitDir: info.CommonDir}, info.BranchName, info.HeadSHA)
			if err != nil {
				return worktreeRemovalPolicy{}, err
			}
			if loss != nil {
				policy.forceReasons = append(policy.forceReasons, worktreeForceReason{kind: worktreeForceReasonCommitLoss, loss: *loss})
			}
		}
		for _, rel := range policy.initializedSubmodules {
			policy.forceReasons = append(policy.forceReasons, worktreeForceReason{kind: worktreeForceReasonInitializedSubmodule, path: rel})
		}
		for _, rel := range nestedCheckouts {
			policy.forceReasons = append(policy.forceReasons, worktreeForceReason{kind: worktreeForceReasonNestedCheckout, path: rel})
		}
		policy.forceReasons = append(policy.forceReasons, policy.uninspectedReasons...)
	}
	return policy, nil
}

// checkoutsWithOwnWork leaves out each checkout in a folder that Git ignores, because it is only one more ignored file. A
// build clones its libraries into such a folder.
//
// Two of them stay in the result, because the removal would take work that belongs to something outside of top: a checkout
// whose repository is outside, and a repository with a worktree outside. nested has paths below top.
func checkoutsWithOwnWork(ctx context.Context, top string, nested []string) ([]string, error) {
	var own []string
	for _, rel := range nested {
		err := gitutil.Run(ctx, top, "check-ignore", "--quiet", "--", rel)
		if native := nativeGitExit(err); err != nil && (native == nil || native.ExitCode() != 1) {
			return nil, fmt.Errorf("ask Git whether it ignores %s: %w", rel, err)
		}
		if err != nil || reachesOutside(ctx, top, filepath.Join(top, filepath.FromSlash(rel))) {
			own = append(own, rel)
		}
	}
	return own, nil
}

// reachesOutside reports whether the repository of a checkout is outside of top, or has a worktree there. It says yes when
// it cannot tell.
func reachesOutside(ctx context.Context, top, checkout string) bool {
	repository, err := gitutil.QueryCommonGitDir(ctx, checkout)
	if err != nil {
		return true
	}
	// The first one of the list is the place of the repository itself.
	worktrees, err := listRepositoryWorktrees(ctx, gitutil.Repository{GitDir: repository})
	return err != nil || slices.ContainsFunc(worktrees, func(worktree *leapmuxv1.GitWorktreeEntry) bool {
		return !pathutil.HasPathPrefix(pathutil.CanonicalizeAbsent(worktree.GetPath()), top)
	})
}

func (svc *Service) observeReviewedCheckout(ctx context.Context, top string, dirs, reviewRoots []string) (worktreeContainment, error) {
	var tracked []string
	if svc.Queries != nil {
		var err error
		tracked, err = svc.Queries.ListTrackedWorktreePaths(ctx)
		if err != nil {
			return worktreeContainment{}, err
		}
	}
	return svc.observeReviewedCheckoutWithTracked(ctx, top, dirs, tracked, reviewRoots, true)
}

func listGitWorktreePaths(ctx context.Context, top string) ([]string, error) {
	info, err := queryGitPathInfo(ctx, top)
	if err != nil {
		return nil, err
	}
	if info.CommonDir == "" {
		return nil, errSelectedWorktreeUnproved
	}
	entries, err := listRepositoryWorktrees(ctx, gitutil.Repository{GitDir: info.CommonDir})
	if err != nil {
		return nil, err
	}
	paths := make([]string, 0, len(entries))
	for _, entry := range entries {
		p, err := gitWorktreeInventoryPath(entry)
		if err != nil {
			return nil, err
		}
		paths = append(paths, p)
	}
	return paths, nil
}

// observeReviewedCheckoutWithTracked walks the files of top only when walkTree
// is set. Without the walk, the result holds no nested checkout, and no mount
// that only the walk finds.
func (svc *Service) observeReviewedCheckoutWithTracked(ctx context.Context, top string, dirs, tracked, reviewRoots []string, walkTree bool) (worktreeContainment, error) {
	native, err := listGitWorktreePaths(ctx, top)
	if err != nil {
		return worktreeContainment{}, err
	}
	protected := make([]string, 0, len(native)+len(tracked)+len(reviewRoots))
	protected = append(protected, native...)
	protected = append(protected, tracked...)
	protected = append(protected, reviewRoots...)
	if !walkTree {
		return observeReferences(ctx, top, dirs, protected, svc.worktreeLifecycle.readMounts)
	}
	return observeWithMounts(ctx, top, dirs, protected, svc.worktreeLifecycle.readMounts)
}

func reviewedCheckoutSnapshot(ctx context.Context, info *gitPathInfo, policy worktreeRemovalPolicy) (branchSnapshot, error, error) {
	snapshot := branchSnapshot{}
	hasTrackedChanges := false
	if !policy.statusSkipped {
		snapshot.hasChanges = len(policy.status) != 0 || policy.hasStagedGitlinks || policy.hasMissingGitlinkDir
		for _, entry := range parseStatusV2(policy.status) {
			if entry.GetUnstagedStatus() == leapmuxv1.GitFileStatusCode_GIT_FILE_STATUS_CODE_UNTRACKED {
				snapshot.diffUntracked++
			} else {
				hasTrackedChanges = true
			}
		}
	}
	var (
		diffErr error
		pushErr error
	)
	g, gctx := errgroup.WithContext(ctx)
	if !policy.statusSkipped && hasTrackedChanges {
		g.Go(func() error {
			if info.HeadSHA != "" {
				diff, err := gitutil.DiffBytes(gctx, info.TopLevel, "--shortstat", "--ignore-submodules=all", "HEAD")
				if err != nil {
					diffErr = fmt.Errorf("read the worktree change counts: %w", err)
					return nil
				}
				snapshot.diffAdded, snapshot.diffDeleted = parseDiffShortstat(string(diff))
				return nil
			}
			staged, err := gitutil.DiffBytes(gctx, info.TopLevel, "--shortstat", "--ignore-submodules=all", "--cached")
			if err != nil {
				diffErr = fmt.Errorf("read the worktree change counts: %w", err)
				return nil
			}
			unstaged, err := gitutil.DiffBytes(gctx, info.TopLevel, "--shortstat", "--ignore-submodules=all")
			if err != nil {
				diffErr = fmt.Errorf("read the worktree change counts: %w", err)
				return nil
			}
			sa, sd := parseDiffShortstat(string(staged))
			ua, ud := parseDiffShortstat(string(unstaged))
			snapshot.diffAdded = sa + ua
			snapshot.diffDeleted = sd + ud
			return nil
		})
	}
	g.Go(func() error {
		snapshot.push, pushErr = pushStatusForPath(gctx, info.TopLevel, info.BranchName)
		return nil
	})
	_ = g.Wait()
	if diffErr != nil {
		return snapshot, nil, diffErr
	}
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
	canonical, err := nativeDirectory(path)
	if err != nil {
		return refuse(errSelectedWorktreeChanged)
	}
	now := svc.Clock.Now()
	selection, err := svc.worktreeRemovalSelections.read(request.GetRemovalSelectionId(), caller.UserID, canonical, now, false)
	if err != nil {
		return refuse(err)
	}
	until := now.Add(svc.reviewedRemovalTeardownWait() + branchMutationTimeout)
	if err := svc.worktreeRemovalSelections.renew(request.GetRemovalSelectionId(), caller.UserID, canonical, now, until); err != nil {
		return refuse(err)
	}
	// Poll without a lock. Only the decision to close unused shells
	// needs to exclude a concurrent admission.
	if err := svc.awaitClosingTabs(ctx, caller.UserID, selection, request.GetClosingTabs()); err != nil {
		return refuse(err)
	}
	if len(caller.Agents) == 0 {
		svc.automations.forgetKeptWorktree(ctx, selection.identity.Path)
	}
	ctx, cancel := context.WithTimeout(ctx, branchMutationTimeout)
	defer cancel()
	unlock := svc.worktreeLifecycle.remove(canonical)
	defer unlock()
	var response *leapmuxv1.RemoveReviewedWorktreeResponse
	var repoRoot string
	err = svc.withGitIndexLock(selection.identity.CommonDir, func() error {
		info, err := selection.verify(ctx)
		if err != nil {
			return err
		}
		repoRoot = info.RepoRoot
		if err := svc.verifyReviewedRemovalEligibility(ctx, info, true, request.GetForce(), selection.forceReasons); err != nil {
			return err
		}
		common, err := openRemovalCommon(info.CommonDir)
		if err != nil {
			return err
		}
		defer func() { _ = common.Close() }()
		lastCheck := func() error {
			_, err := selection.verify(ctx)
			return err
		}
		if err := svc.stopSideChatsIn(ctx, canonical, lastCheck); err != nil {
			return err
		}
		if _, err := svc.worktreeRemovalSelections.read(request.GetRemovalSelectionId(), caller.UserID, canonical, svc.Clock.Now(), true); err != nil {
			return err
		}
		repository := gitutil.Repository{GitDir: info.CommonDir}
		run := svc.reviewedWorktreeRemoveRun
		if run == nil {
			run = func(ctx context.Context, repository gitutil.Repository, path string, force bool) error {
				return repository.Run(ctx, worktreeRemoveArgs(path, force)...)
			}
		}
		if err := run(ctx, repository, info.TopLevel, request.GetForce()); err != nil {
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
			BranchCleanup: deleteRemovedWorktreeBranch(ctx, common, selection.branch, selection.head, func(loss commitLoss) bool {
				return request.GetForce() && slices.Contains(selection.forceReasons, worktreeForceReason{kind: worktreeForceReasonCommitLoss, loss: loss})
			}),
		}
		if err := svc.retireRemovedCheckoutTracking(ctx, info); err != nil {
			response.CleanupWarning = err.Error()
		}
		return nil
	})
	if err != nil {
		return refuse(err)
	}
	if response.GetOutcome() == leapmuxv1.ReviewedWorktreeRemovalOutcome_REVIEWED_WORKTREE_REMOVAL_OUTCOME_CONFIRMED {
		if svc.Search != nil {
			svc.Search.ForgetCodeRoot(context.WithoutCancel(ctx), canonical)
		}
		if svc.GitRepos != nil {
			svc.GitRepos.TriggerDirs([]string{canonical, repoRoot})
		}
	}
	return response
}

// awaitClosingTabs waits for the listed tabs to close, including teardown and
// cancellation. It then closes unused quake shells in the verified checkout
// and waits for retiring shells. Even an archived tab protects its shell here.
//
// It polls on svc.Clock, and stops waiting after reviewedRemovalTeardownWait.
// It returns nil when both stages end or when that time passes, because the
// verification after it decides every refusal. It returns an error when the
// Worker shuts down or a read fails.
func (svc *Service) awaitClosingTabs(ctx context.Context, owner userid.UserID, selection worktreeRemovalSelection, closing []*leapmuxv1.TabIdent) error {
	deadline := svc.Clock.Now().Add(svc.reviewedRemovalTeardownWait())
	if err := svc.waitWhile(ctx, deadline, func() (bool, error) { return svc.closingTabsRemain(ctx, owner, closing) }); err != nil {
		return err
	}
	if err := svc.reapCheckoutQuakeShells(ctx, selection); err != nil {
		return err
	}
	return svc.waitWhile(ctx, deadline, func() (bool, error) { return svc.checkoutQuakeShellRetiring(ctx, selection.identity.Path) })
}

// waitWhile polls busy until it reports false or until deadline passes. It returns nil in
// both cases, and an error when the Worker shuts down, ctx ends, or a read fails.
func (svc *Service) waitWhile(ctx context.Context, deadline time.Time, busy func() (bool, error)) error {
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
// inside the verified checkout and has no open tab, including archived tabs.
func (svc *Service) reapCheckoutQuakeShells(ctx context.Context, selection worktreeRemovalSelection) error {
	if len(svc.QuakeTerminals.ListOpen()) == 0 {
		return nil
	}
	checkout := selection.identity.Path
	defer svc.worktreeLifecycle.remove(checkout)()
	unused, byDir, err := unusedQuakeTerminals(ctx, svc.Queries, svc.QuakeTerminals.ListOpen)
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
	if containment.blocked != nil {
		return containment.blocked
	}
	for _, shell := range unused {
		if len(byDir[shell.WorkingDir]) == 0 && containment.confirms(shell.WorkingDir) {
			if _, err := selection.verify(ctx); err != nil {
				return err
			}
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
	if containment.blocked != nil {
		return false, containment.blocked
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

const retiringCheckoutBlock = "a tab that uses this checkout is still stopping"

func (svc *Service) verifyReviewedRemovalEligibility(ctx context.Context, info *gitPathInfo, final, force bool, reviewedForceReasons []worktreeForceReason) error {
	// Retirement records its pending reference before it removes the live row.
	// Read live first so that a concurrent close appears in at least one set.
	live, err := svc.liveWorktreeTabs(ctx)
	if err != nil {
		return err
	}
	liveDirs, err := worktreeReferenceDirs(live)
	if err != nil {
		return err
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
	dirs := slices.Concat(liveDirs, retiringDirs, quakeDirs)
	containment, err := svc.observeReviewedCheckout(ctx, info.TopLevel, dirs, nil)
	if err != nil {
		return err
	}
	for _, tab := range live {
		if tab.secondaryOnly(containment.matched) {
			return errors.New(secondaryCheckoutBlock)
		}
	}
	if !final {
		liveDirs = nil
	}
	for _, references := range []struct {
		dirs   []string
		reason string
	}{
		{retiringDirs, retiringCheckoutBlock},
		{quakeDirs, "a quake terminal still uses the checkout or is stopping"},
		{liveDirs, "open tabs still use this checkout"},
	} {
		for _, dir := range references.dirs {
			if containment.matched[dir] {
				return errors.New(references.reason)
			}
		}
	}
	policy, err := svc.evaluateWorktreeRemovalPolicyWithOptions(ctx, info, containment, policyEvalOptions{
		requireAttachedBranch: true,
		needStatusDetails:     false,
	})
	if err != nil {
		return err
	}
	if policy.hardBlock != "" {
		return errors.New(policy.hardBlock)
	}
	if !force && len(policy.forceReasons) > 0 {
		return errors.New(formatForceRemovalRequired(policy.forceReasons))
	}
	if force && !forceReasonsCoveredBy(policy.forceReasons, reviewedForceReasons) {
		return errors.New("the checkout state changed after review. Review it again before deleting it")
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
	if tracked.BranchName != info.BranchName || tracked.RepoGitDir != info.CommonDir {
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

var errDetachedBranchDeletion = errors.New("detached HEAD")

func (svc *Service) inspectReviewedBranchDeletion(ctx context.Context, caller channel.Caller, path string, pin *pinnedLocation) (*leapmuxv1.InspectBranchDeletionResponse, error) {
	info, err := queryGitPathInfo(ctx, path)
	if err != nil {
		return nil, err
	}
	if !info.IsWorktree {
		// A detached display SHA can also be the name of an unrelated local branch.
		if info.BranchName == "" {
			return nil, errDetachedBranchDeletion
		}
		// The first discovery is authoritative here; pass it directly to avoid
		// probing the checkout path a second time.
		response, err := svc.inspectBranchDeletionWithPathInfo(ctx, path, info)
		if err == nil {
			err = pin.verify(ctx)
		}
		return response, err
	}
	response := &leapmuxv1.InspectBranchDeletionResponse{
		IsWorktree: true, WorktreePath: info.TopLevel, BranchName: branchOrShortSHA(info),
	}
	tracked, err := svc.Queries.GetWorktreeByPath(ctx, info.TopLevel)
	if err == nil {
		if tracked.RepoGitDir == info.CommonDir && tracked.BranchName == info.BranchName {
			response.WorktreeId = tracked.ID
		}
	} else if !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	selection, selectionErr := captureRemovalSelection(caller.UserID, info)
	defer func() { selection.releaseReview() }()
	live, err := svc.liveWorktreeTabs(ctx)
	if err != nil {
		return nil, err
	}
	liveDirs, err := worktreeReferenceDirs(live)
	if err != nil {
		response.WorktreeRemovalVerdict = worktreeRemovalBlockedVerdict(err.Error())
		return response, nil
	}
	retiring, err := svc.retiringWorktreeTabs(ctx)
	if err != nil {
		return nil, err
	}
	dirs, err := worktreeReferenceDirs(retiring)
	if err != nil {
		response.WorktreeRemovalVerdict = worktreeRemovalBlockedVerdict(err.Error())
		return response, nil
	}
	dirs = append(dirs, svc.QuakeTerminals.removalReferenceDirs(false)...)
	containment, err := svc.observeReviewedCheckout(ctx, info.TopLevel, append(liveDirs, dirs...), nil)
	if err != nil {
		response.WorktreeRemovalVerdict = worktreeRemovalBlockedVerdict(err.Error())
		return response, nil
	}
	for _, tab := range live {
		if tab.secondaryOnly(containment.matched) {
			response.WorktreeRemovalVerdict = worktreeRemovalBlockedVerdict(secondaryCheckoutBlock)
			return response, nil
		}
	}
	if containment.blocked != nil {
		response.WorktreeRemovalVerdict = worktreeRemovalBlockedVerdict(containment.blocked.Error())
		return response, nil
	}
	for _, dir := range dirs {
		if containment.matched[dir] {
			response.WorktreeRemovalVerdict = worktreeRemovalBlockedVerdict(retiringCheckoutBlock)
			return response, nil
		}
	}
	policy, err := svc.evaluateWorktreeRemovalPolicy(ctx, info, containment, true)
	if err != nil {
		response.WorktreeRemovalVerdict = worktreeRemovalBlockedVerdict(err.Error())
		return response, nil
	}
	blockedReason := policy.hardBlock
	if selectionErr != nil && blockedReason == "" {
		blockedReason = selectionErr.Error()
	}
	if !policy.statusSkipped || policy.hardBlock == "" {
		snapshot, _, err := reviewedCheckoutSnapshot(ctx, info, policy)
		if err != nil {
			return nil, err
		}
		response.GitState = snapshot.toProto(info.BranchName)
	}
	if selectionErr == nil {
		if _, err := selection.verify(ctx); err != nil {
			blockedReason = err.Error()
			response.GitState = nil
		}
	}
	if blockedReason != "" {
		response.WorktreeRemovalVerdict = worktreeRemovalBlockedVerdict(blockedReason)
		return response, nil
	}
	if !caller.Allows(leapmuxv1.Scope_SCOPE_GIT_WRITE) {
		response.WorktreeRemovalVerdict = worktreeRemovalBlockedVerdict("Deleting a worktree requires Git write access")
		return response, nil
	}
	response.WorktreeRemovalVerdict = worktreeRemovalForceVerdict(policy.forceReasons)
	response.CommitLoss = commitLossIn(policy.forceReasons).toProto()
	selection.forceReasons = slices.Clone(policy.forceReasons)
	if pin != nil {
		captured := &pinnedLocation{Path: selection.identity.Path, Identity: locationIdentity{Git: &pinGitPaths{
			GitDir: selection.identity.GitDir, CommonDir: selection.identity.CommonDir,
		}}}
		if pin.compare(captured) != nil {
			return nil, errPinChanged
		}
		if err := pin.verify(ctx); err != nil {
			return nil, err
		}
	}
	response.RemovalSelectionId = svc.storeRemovalSelection(selection)
	selection.guards = nil
	if response.RemovalSelectionId == "" {
		response.WorktreeRemovalVerdict = worktreeRemovalBlockedVerdict("review the worktree again before deleting it")
	}
	return response, nil
}

// The caller holds the lifecycle and index locks. Read live tabs before
// retiring tabs so a close cannot fall between both observations.
func (svc *Service) verifyFinalWorktreeContainment(ctx context.Context, top string, excluded ownedTabKey) (worktreeContainment, error) {
	live, err := svc.liveWorktreeTabs(ctx)
	if err != nil {
		return worktreeContainment{}, err
	}
	retiring, err := svc.retiringWorktreeTabs(ctx)
	if err != nil {
		return worktreeContainment{}, err
	}
	tabs := slices.DeleteFunc(append(live, retiring...), func(tab liveWorktreeTab) bool { return tab.key == excluded })
	dirs, err := worktreeReferenceDirs(tabs)
	if err != nil {
		return worktreeContainment{}, err
	}
	dirs = append(dirs, svc.QuakeTerminals.removalReferenceDirs(true)...)
	observation, err := svc.observeReviewedCheckout(ctx, top, dirs, nil)
	if err = errors.Join(err, observation.blocked); err != nil {
		return observation, err
	}
	for _, dir := range dirs {
		if observation.matched[dir] {
			return observation, errors.New("a tab or a shell still uses this checkout")
		}
	}
	return observation, nil
}
