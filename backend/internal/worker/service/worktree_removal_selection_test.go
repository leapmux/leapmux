package service

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/coder/quartz"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/authscope"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/channel"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/leapmux/leapmux/internal/worker/gitutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"
)

func TestReviewedWorktreeRemovalKeepsObservedNewFilesAndDeletesTheBranch(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	repo := initRepo(t)
	worktree := createWorktreeForTest(t, svc, repo, "reviewed-removal")
	ctx := t.Context()
	info, err := queryGitPathInfo(ctx, worktree.WorkingDir)
	require.NoError(t, err)
	require.NoError(t, svc.verifyReviewedRemovalEligibility(ctx, info, true, false, nil))
	owner := svc.RegisteredBy()
	caller := channel.LocalAgentCaller(owner)
	selection := storeWorktreeRemovalTestSelection(t, svc, owner, info)

	sentinel := filepath.Join(worktree.WorkingDir, "my-untracked-file")
	require.NoError(t, os.WriteFile(sentinel, []byte("keep me"), 0o600))
	request := &leapmuxv1.RemoveReviewedWorktreeRequest{Path: worktree.WorkingDir, RemovalSelectionId: selection}
	result := svc.removeReviewedWorktree(ctx, caller, request, worktree.WorkingDir)
	require.Equal(t, leapmuxv1.ReviewedWorktreeRemovalOutcome_REVIEWED_WORKTREE_REMOVAL_OUTCOME_REFUSED, result.GetOutcome())
	contents, err := os.ReadFile(sentinel)
	require.NoError(t, err)
	require.Equal(t, "keep me", string(contents))
	require.NoError(t, os.Remove(sentinel))

	selection = storeWorktreeRemovalTestSelection(t, svc, owner, info)
	request.RemovalSelectionId = selection
	result = svc.removeReviewedWorktree(ctx, caller, request, worktree.WorkingDir)
	require.Equal(t, leapmuxv1.ReviewedWorktreeRemovalOutcome_REVIEWED_WORKTREE_REMOVAL_OUTCOME_CONFIRMED, result.GetOutcome(), result)
	require.NoDirExists(t, worktree.WorkingDir)
	assert.False(t, localBranchExists(t, repo, "reviewed-removal"), "the reviewed removal deletes the branch")
	assert.True(t, proto.Equal(&leapmuxv1.WorktreeBranchCleanup{BranchName: "reviewed-removal", DeletedCommit: info.HeadSHA}, result.GetBranchCleanup()), "branch cleanup %v", result.GetBranchCleanup())
	result = svc.removeReviewedWorktree(ctx, caller, request, worktree.WorkingDir)
	require.Equal(t, leapmuxv1.ReviewedWorktreeRemovalOutcome_REVIEWED_WORKTREE_REMOVAL_OUTCOME_REFUSED, result.GetOutcome())
}

func TestReviewedWorktreeRemovalWaitsForRetiringTerminal(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	ctx := t.Context()
	repo := initRepo(t)
	worktree := createWorktreeForTest(t, svc, repo, "retiring-terminal")
	info, err := queryGitPathInfo(ctx, worktree.WorkingDir)
	require.NoError(t, err)
	owner := svc.RegisteredBy()
	selection := storeWorktreeRemovalTestSelection(t, svc, owner, info)
	const terminalID = "retiring-terminal"
	createTerminalForPath(t, svc, terminalID, worktree.WorkingDir)
	params := db.SetTabTeardownPendingParams{
		UserID: owner.String(), WorkerID: svc.WorkerID, TabID: terminalID,
		TabType: int64(leapmuxv1.TabType_TAB_TYPE_TERMINAL),
	}
	require.NoError(t, svc.Queries.InsertTabCreation(ctx, db.InsertTabCreationParams{
		UserID: params.UserID, WorkerID: params.WorkerID, TabID: params.TabID, TabType: params.TabType,
		RequestHash: make([]byte, 32), RequestPayload: []byte{}, PublicationPayload: []byte{},
		RuntimePayload: []byte{}, PublicationResult: []byte{}, State: creationCommitted,
	}))
	_, err = svc.Queries.SetTabTeardownPending(ctx, params)
	require.NoError(t, err)
	_, err = svc.Queries.CloseTerminal(ctx, terminalID)
	require.NoError(t, err)
	usage, err := svc.liveWorktreeUsage(ctx, worktree.WorkingDir)
	require.NoError(t, err)
	require.Zero(t, usage.primary+usage.secondaryOnly, "the terminal remains a reference after it leaves the live directory view")

	request := &leapmuxv1.RemoveReviewedWorktreeRequest{Path: worktree.WorkingDir, RemovalSelectionId: selection}
	caller := channel.LocalAgentCaller(owner)
	result := svc.removeReviewedWorktree(ctx, caller, request, worktree.WorkingDir)
	require.Equal(t, leapmuxv1.ReviewedWorktreeRemovalOutcome_REVIEWED_WORKTREE_REMOVAL_OUTCOME_REFUSED, result.GetOutcome())
	require.Contains(t, result.GetErrorHint(), "still stopping")
	require.DirExists(t, worktree.WorkingDir)

	_, err = svc.Queries.FinishTabTeardown(ctx, db.FinishTabTeardownParams(params))
	require.NoError(t, err)
	selection = storeWorktreeRemovalTestSelection(t, svc, owner, info)
	request.RemovalSelectionId = selection
	result = svc.removeReviewedWorktree(ctx, caller, request, worktree.WorkingDir)
	require.Equal(t, leapmuxv1.ReviewedWorktreeRemovalOutcome_REVIEWED_WORKTREE_REMOVAL_OUTCOME_CONFIRMED, result.GetOutcome(), result)
	require.NoDirExists(t, worktree.WorkingDir)
}

func TestReviewedWorktreeDeletionReportsDirtyCheckoutAsForceable(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	ctx := t.Context()
	repo := initRepo(t)
	worktree := createWorktreeForTest(t, svc, repo, "dirty-for-review")
	file := filepath.Join(worktree.WorkingDir, "untracked.txt")
	require.NoError(t, os.WriteFile(file, []byte("keep me\n"), 0o600))
	require.NoError(t, gitutil.Run(ctx, worktree.WorkingDir, "config", "status.showUntrackedFiles", "no"))
	caller := channel.LocalAgentCaller(svc.RegisteredBy())
	response, err := svc.inspectReviewedBranchDeletion(ctx, caller, worktree.WorkingDir, nil)
	require.NoError(t, err)
	require.Equal(t, "dirty-for-review", response.GetBranchName())
	require.True(t, response.GetGitState().GetHasUncommittedChanges())
	require.Equal(t, int32(1), response.GetGitState().GetDiffUntracked())
	require.Empty(t, response.GetWorktreeRemovalVerdict().GetBlockedReason())
	require.NotEmpty(t, response.GetWorktreeRemovalVerdict().GetForceRequired().GetReasons())
	require.Contains(t, strings.Join(response.GetWorktreeRemovalVerdict().GetForceRequired().GetReasons(), "; "), "uncommitted or untracked changes")
	require.NotEmpty(t, response.GetRemovalSelectionId())

	refused := svc.removeReviewedWorktree(ctx, caller, &leapmuxv1.RemoveReviewedWorktreeRequest{
		Path: worktree.WorkingDir, RemovalSelectionId: response.GetRemovalSelectionId(), Force: false,
	}, worktree.WorkingDir)
	require.Equal(t, leapmuxv1.ReviewedWorktreeRemovalOutcome_REVIEWED_WORKTREE_REMOVAL_OUTCOME_REFUSED, refused.GetOutcome())
	require.FileExists(t, file)

	confirmed := svc.removeReviewedWorktree(ctx, caller, &leapmuxv1.RemoveReviewedWorktreeRequest{
		Path: worktree.WorkingDir, RemovalSelectionId: response.GetRemovalSelectionId(), Force: true,
	}, worktree.WorkingDir)
	require.Equal(t, leapmuxv1.ReviewedWorktreeRemovalOutcome_REVIEWED_WORKTREE_REMOVAL_OUTCOME_CONFIRMED, confirmed.GetOutcome(), confirmed)
	require.NoDirExists(t, worktree.WorkingDir)
	assert.False(t, localBranchExists(t, repo, "dirty-for-review"))
}

func TestReviewedRemovalAndInterruptedCreationPreserveTheFirstAdmittedCheckout(t *testing.T) {
	t.Parallel()
	for _, removeFirst := range []bool{true, false} {
		name := "recovery wins"
		if removeFirst {
			name = "removal wins"
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			svc, _, _ := setupTestService(t)
			ctx, cancel := context.WithCancel(testutil.WallClockContext(t))
			defer cancel()
			outerRepo, innerRepo := initRepo(t), initRepo(t)
			outer := createWorktreeForTest(t, svc, outerRepo, "outer")
			destination := filepath.Join(outer.WorkingDir, "nested")
			plan, err := svc.validateCreateWorktree(ctx, createWorktreeValidation{
				workingDir: innerRepo, branch: "recovered", explicitPath: destination,
			})
			require.NoError(t, err)
			intent, err := svc.prepareCreationStartup(ctx, plan)
			require.NoError(t, err)
			intent.Started = true
			require.NoError(t, gitutil.Run(ctx, innerRepo, "branch", plan.BranchName, intent.ExpectedCommit))

			info, err := queryGitPathInfo(ctx, outer.WorkingDir)
			require.NoError(t, err)
			owner := svc.RegisteredBy()
			token := storeWorktreeRemovalTestSelection(t, svc, owner, info)
			caller := channel.LocalAgentCaller(owner)
			removed := make(chan *leapmuxv1.RemoveReviewedWorktreeResponse, 1)
			remove := func() {
				request := &leapmuxv1.RemoveReviewedWorktreeRequest{Path: outer.WorkingDir, RemovalSelectionId: token}
				removed <- svc.removeReviewedWorktree(ctx, caller, request, outer.WorkingDir)
			}
			type recoveryResult struct {
				recovered bool
				err       error
			}
			recovered := make(chan recoveryResult, 1)
			recoverCheckout := func() {
				op := &creationOperation{coordinator: svc.creations}
				_, ok, err := op.recoverCreationGit(ctx, &intent)
				recovered <- recoveryResult{ok, err}
			}
			entered := make(chan struct{})
			contender := make(chan struct{})
			release := make(chan struct{})
			allow := sync.OnceFunc(func() { close(release) })
			defer allow()
			hold := func() {
				close(entered)
				select {
				case <-release:
				case <-ctx.Done():
				}
			}

			if removeFirst {
				svc.reviewedWorktreeRemoveRun = func(ctx context.Context, repo gitutil.Repository, path string, force bool) error {
					hold()
					return repo.Run(ctx, worktreeRemoveArgs(path, force)...)
				}
				svc.worktreeLifecycle.beforeCreationAdmissionFn = func() { close(contender) }
				go remove()
				receiveWorktreeTestResult(t, ctx, entered)
				go recoverCheckout()
				receiveWorktreeTestResult(t, ctx, contender)
				if svc.worktreeLifecycle.tryReadLock(outer.WorkingDir) {
					t.Fatal("reviewed removal must hold exclusive directory lock before native Git")
				}
				allow()
				result := receiveWorktreeTestResult(t, ctx, removed)
				require.Equal(t, leapmuxv1.ReviewedWorktreeRemovalOutcome_REVIEWED_WORKTREE_REMOVAL_OUTCOME_CONFIRMED, result.GetOutcome(), result)
				recovery := receiveWorktreeTestResult(t, ctx, recovered)
				require.ErrorContains(t, recovery.err, "ancestor of the planned worktree changed")
				require.False(t, recovery.recovered)
				require.NoDirExists(t, outer.WorkingDir)
				require.NoDirExists(t, destination)
				require.Error(t, gitutil.Run(ctx, outerRepo, "show-ref", "--verify", "refs/heads/outer"), "the confirmed removal deletes its branch")
			} else {
				svc.worktreeLifecycle.afterCreationAdmissionFn = hold
				svc.worktreeLifecycle.beforeRemovalAdmissionFn = func() { close(contender) }
				go recoverCheckout()
				receiveWorktreeTestResult(t, ctx, entered)
				go remove()
				receiveWorktreeTestResult(t, ctx, contender)
				if svc.worktreeLifecycle.tryRemoveLock(outer.WorkingDir) {
					t.Fatal("interrupted creation must hold shared ancestor lock during native Git")
				}
				allow()
				recovery := receiveWorktreeTestResult(t, ctx, recovered)
				require.NoError(t, recovery.err)
				require.True(t, recovery.recovered)
				result := receiveWorktreeTestResult(t, ctx, removed)
				require.Equal(t, leapmuxv1.ReviewedWorktreeRemovalOutcome_REVIEWED_WORKTREE_REMOVAL_OUTCOME_REFUSED, result.GetOutcome(), result)
				require.FileExists(t, filepath.Join(destination, ".git"))
				require.NoError(t, gitutil.Run(ctx, outerRepo, "show-ref", "--verify", "refs/heads/outer"), "a refused removal keeps its branch")
			}
			require.NoError(t, gitutil.Run(ctx, innerRepo, "show-ref", "--verify", "refs/heads/recovered"))
		})
	}
}

func TestReviewedRemovalHoldsAdmissionThroughTrackingRetirement(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	ctx, cancel := context.WithCancel(testutil.WallClockContext(t))
	defer cancel()
	repo, replacementRepo := initRepo(t), initRepo(t)
	original := createWorktreeForTest(t, svc, repo, "original")
	info, err := queryGitPathInfo(ctx, original.WorkingDir)
	require.NoError(t, err)
	owner := svc.RegisteredBy()
	selection := storeWorktreeRemovalTestSelection(t, svc, owner, info)
	request := &leapmuxv1.RemoveReviewedWorktreeRequest{Path: original.WorkingDir, RemovalSelectionId: selection}
	entered := make(chan struct{})
	contender := make(chan struct{})
	release := make(chan struct{})
	allow := sync.OnceFunc(func() { close(release) })
	defer allow()
	svc.beforeReviewedTrackingRetirementFn = func() {
		close(entered)
		select {
		case <-release:
		case <-ctx.Done():
		}
	}
	svc.worktreeLifecycle.beforeCreationAdmissionFn = func() { close(contender) }
	removed := make(chan *leapmuxv1.RemoveReviewedWorktreeResponse, 1)
	go func() {
		removed <- svc.removeReviewedWorktree(ctx, channel.LocalAgentCaller(owner), request, original.WorkingDir)
	}()
	receiveWorktreeTestResult(t, ctx, entered)
	require.NoDirExists(t, original.WorkingDir)
	plan, err := svc.validateCreateWorktree(ctx, createWorktreeValidation{
		workingDir: replacementRepo, branch: "replacement", explicitPath: original.WorkingDir,
	})
	require.NoError(t, err)
	oldTracking, err := svc.Queries.GetWorktreeByPath(ctx, original.WorkingDir)
	require.NoError(t, err)
	type creationResult struct {
		state gitModeResult
		err   error
	}
	created := make(chan creationResult, 1)
	go func() {
		state, err := svc.executeCreateWorktree(ctx, plan)
		created <- creationResult{state, err}
	}()
	receiveWorktreeTestResult(t, ctx, contender)
	if svc.worktreeLifecycle.tryReadLock(original.WorkingDir) {
		t.Fatal("reviewed removal must hold exclusive directory lock until tracking retirement completes")
	}
	allow()
	result := receiveWorktreeTestResult(t, ctx, removed)
	require.Equal(t, leapmuxv1.ReviewedWorktreeRemovalOutcome_REVIEWED_WORKTREE_REMOVAL_OUTCOME_CONFIRMED, result.GetOutcome(), result)
	require.Empty(t, result.GetCleanupWarning())
	recreated := receiveWorktreeTestResult(t, ctx, created)
	require.NoError(t, recreated.err)
	require.NotEqual(t, oldTracking.ID, recreated.state.WorktreeID)
	tracking, err := svc.Queries.GetWorktreeByPath(ctx, original.WorkingDir)
	require.NoError(t, err)
	require.Equal(t, recreated.state.WorktreeID, tracking.ID)
	require.Equal(t, "replacement", tracking.BranchName)
	require.Error(t, gitutil.Run(ctx, repo, "show-ref", "--verify", "refs/heads/original"), "the confirmed removal deletes its branch")
	require.FileExists(t, filepath.Join(original.WorkingDir, ".git"))
}

func TestReviewedRemovalDoesNotBlockUnrelatedWorkspaceCreation(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	ctx, cancel := context.WithCancel(testutil.WallClockContext(t))
	defer cancel()
	repoA, repoB := initRepo(t), initRepo(t)
	wtA := createWorktreeForTest(t, svc, repoA, "branch-a")
	infoA, err := queryGitPathInfo(ctx, wtA.WorkingDir)
	require.NoError(t, err)
	owner := svc.RegisteredBy()
	token := storeWorktreeRemovalTestSelection(t, svc, owner, infoA)

	entered := make(chan struct{})
	release := make(chan struct{})
	allow := sync.OnceFunc(func() { close(release) })
	defer allow()
	svc.reviewedWorktreeRemoveRun = func(ctx context.Context, repo gitutil.Repository, path string, force bool) error {
		close(entered)
		select {
		case <-release:
		case <-ctx.Done():
			return ctx.Err()
		}
		return repo.Run(ctx, worktreeRemoveArgs(path, force)...)
	}
	removed := make(chan *leapmuxv1.RemoveReviewedWorktreeResponse, 1)
	go func() {
		removed <- svc.removeReviewedWorktree(ctx, channel.LocalAgentCaller(owner), &leapmuxv1.RemoveReviewedWorktreeRequest{
			Path:               wtA.WorkingDir,
			RemovalSelectionId: token,
		}, wtA.WorkingDir)
	}()
	receiveWorktreeTestResult(t, ctx, entered)

	// While wtA is mid-removal, admitting and creating a worktree in an unrelated
	// repository must succeed without waiting on wtA's removal lock.
	unrelatedDir := t.TempDir()
	admitRelease, err := svc.worktreeLifecycle.admit(unrelatedDir)
	require.NoError(t, err)
	admitRelease()

	planB, err := svc.validateCreateWorktree(ctx, createWorktreeValidation{
		workingDir:   repoB,
		branch:       "branch-b",
		explicitPath: filepath.Join(t.TempDir(), "wt-b"),
	})
	require.NoError(t, err)
	createdB, err := svc.executeCreateWorktree(ctx, planB)
	require.NoError(t, err)
	require.DirExists(t, createdB.WorkingDir)

	allow()
	result := receiveWorktreeTestResult(t, ctx, removed)
	require.Equal(t, leapmuxv1.ReviewedWorktreeRemovalOutcome_REVIEWED_WORKTREE_REMOVAL_OUTCOME_CONFIRMED, result.GetOutcome(), result)
}

func receiveWorktreeTestResult[T any](t *testing.T, ctx context.Context, results <-chan T) T {
	t.Helper()
	select {
	case result := <-results:
		return result
	case <-ctx.Done():
		t.Fatal(ctx.Err())
		var zero T
		return zero
	}
}

func TestReviewedRemovalDoesNotRunASubmoduleCleanFilter(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	ctx := t.Context()
	repo, source := initRepo(t), initRepo(t)
	require.NoError(t, os.WriteFile(filepath.Join(source, ".gitattributes"), []byte("tracked.txt filter=marker\n"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(source, "tracked.txt"), []byte("tracked\n"), 0o600))
	require.NoError(t, gitutil.Run(ctx, source, "add", ".gitattributes", "tracked.txt"))
	require.NoError(t, gitutil.Run(ctx, source, "commit", "-m", "Set submodule attributes"))

	checkout := createWorktreeForTest(t, svc, repo, "with-submodule")
	info, err := queryGitPathInfo(ctx, checkout.WorkingDir)
	require.NoError(t, err)
	owner := svc.RegisteredBy()
	token := storeWorktreeRemovalTestSelection(t, svc, owner, info)
	submodule := filepath.Join(checkout.WorkingDir, "submodule")
	require.NoError(t, gitutil.Run(ctx, checkout.WorkingDir, "clone", "--no-local", source, submodule))
	testutil.PinGitTestConfig(t, submodule)
	head, err := gitutil.Output(ctx, submodule, "rev-parse", "HEAD")
	require.NoError(t, err)
	require.NoError(t, gitutil.Run(ctx, checkout.WorkingDir, "update-index", "--add", "--cacheinfo", "160000,"+strings.TrimSpace(head)+",submodule"))
	filter, marker := gitProgramMarker(t, "clean", "cat")
	require.NoError(t, gitutil.Run(ctx, submodule, "config", "filter.marker.clean", filter))
	file := filepath.Join(submodule, "tracked.txt")
	require.NoError(t, os.Chtimes(file, time.Unix(1, 0), time.Unix(1, 0)))

	caller := channel.LocalAgentCaller(owner)
	review, err := svc.inspectReviewedBranchDeletion(ctx, caller, checkout.WorkingDir, nil)
	require.NoError(t, err)
	require.Empty(t, review.GetWorktreeRemovalVerdict().GetBlockedReason())
	require.NotEmpty(t, review.GetRemovalSelectionId())
	require.Contains(t, strings.Join(review.GetWorktreeRemovalVerdict().GetForceRequired().GetReasons(), "; "), `Initialized submodule "submodule"`)
	require.NoFileExists(t, marker)

	// Non-forced removal with a pre-submodule token or the new token must refuse without running the filter.
	refusedOld := svc.removeReviewedWorktree(ctx, caller, &leapmuxv1.RemoveReviewedWorktreeRequest{
		Path: checkout.WorkingDir, RemovalSelectionId: token, Force: false,
	}, checkout.WorkingDir)
	require.Equal(t, leapmuxv1.ReviewedWorktreeRemovalOutcome_REVIEWED_WORKTREE_REMOVAL_OUTCOME_REFUSED, refusedOld.GetOutcome())
	refusedNew := svc.removeReviewedWorktree(ctx, caller, &leapmuxv1.RemoveReviewedWorktreeRequest{
		Path: checkout.WorkingDir, RemovalSelectionId: review.GetRemovalSelectionId(), Force: false,
	}, checkout.WorkingDir)
	require.Equal(t, leapmuxv1.ReviewedWorktreeRemovalOutcome_REVIEWED_WORKTREE_REMOVAL_OUTCOME_REFUSED, refusedNew.GetOutcome())
	require.FileExists(t, file)
	require.NoFileExists(t, marker)

	// Forced removal with the reviewed selection removes the worktree and branch without running the clean filter.
	confirmed := svc.removeReviewedWorktree(ctx, caller, &leapmuxv1.RemoveReviewedWorktreeRequest{
		Path: checkout.WorkingDir, RemovalSelectionId: review.GetRemovalSelectionId(), Force: true,
	}, checkout.WorkingDir)
	require.Equal(t, leapmuxv1.ReviewedWorktreeRemovalOutcome_REVIEWED_WORKTREE_REMOVAL_OUTCOME_CONFIRMED, confirmed.GetOutcome(), confirmed)
	require.NoDirExists(t, checkout.WorkingDir)
	assert.False(t, localBranchExists(t, repo, "with-submodule"))
	require.NoFileExists(t, marker)
}

// addLocalSubmoduleForTest creates a local source repository with one committed
// file, adds it as a submodule at relPath in repo, and commits the gitlink.
func addLocalSubmoduleForTest(t *testing.T, repo, relPath string) string {
	t.Helper()
	source := initRepo(t)
	require.NoError(t, os.WriteFile(filepath.Join(source, "lib.txt"), []byte("lib\n"), 0o600))
	run(t, source, "git", "add", "lib.txt")
	run(t, source, "git", "commit", "-m", "Add library file")
	testutil.StageLocalSubmodule(t, repo, source, relPath)
	run(t, repo, "git", "commit", "-m", "Add submodule")
	return source
}

func TestReviewedRemovalAllowsUninitializedSubmoduleWithoutForce(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	ctx := t.Context()
	repo := initRepo(t)
	addLocalSubmoduleForTest(t, repo, "vendor/lib")

	checkout := createWorktreeForTest(t, svc, repo, "uninit-submodule")
	// Linked worktree created without `submodule update --init` has an empty stub dir on disk.
	entries, err := os.ReadDir(filepath.Join(checkout.WorkingDir, "vendor/lib"))
	require.NoError(t, err)
	require.Empty(t, entries)

	caller := channel.LocalAgentCaller(svc.RegisteredBy())
	review, err := svc.inspectReviewedBranchDeletion(ctx, caller, checkout.WorkingDir, nil)
	require.NoError(t, err)
	require.Empty(t, review.GetWorktreeRemovalVerdict().GetBlockedReason())
	require.Empty(t, review.GetWorktreeRemovalVerdict().GetForceRequired().GetReasons())
	require.NotEmpty(t, review.GetRemovalSelectionId())

	result := svc.removeReviewedWorktree(ctx, caller, &leapmuxv1.RemoveReviewedWorktreeRequest{
		Path: checkout.WorkingDir, RemovalSelectionId: review.GetRemovalSelectionId(), Force: false,
	}, checkout.WorkingDir)
	require.Equal(t, leapmuxv1.ReviewedWorktreeRemovalOutcome_REVIEWED_WORKTREE_REMOVAL_OUTCOME_CONFIRMED, result.GetOutcome(), result)
	require.NoDirExists(t, checkout.WorkingDir)
	assert.False(t, localBranchExists(t, repo, "uninit-submodule"))
}

func TestReviewedWorktreeRemovalRefusesExecutableFiltersBeforeReadingStatus(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	ctx := t.Context()
	repo := initRepo(t)
	require.NoError(t, os.WriteFile(filepath.Join(repo, ".gitattributes"), []byte("tracked.txt filter=reviewed\n"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(repo, "tracked.txt"), []byte("tracked\n"), 0o600))
	require.NoError(t, gitutil.Run(ctx, repo, "add", ".gitattributes", "tracked.txt"))
	require.NoError(t, gitutil.Run(ctx, repo, "commit", "-m", "Set tracked file attributes"))
	worktree := createWorktreeForTest(t, svc, repo, "with-filter")
	owner := svc.RegisteredBy()
	info, err := queryGitPathInfo(ctx, worktree.WorkingDir)
	require.NoError(t, err)
	selection := storeWorktreeRemovalTestSelection(t, svc, owner, info)

	filter, marker := gitProgramMarker(t, "clean", "cat")
	require.NoError(t, gitutil.Run(ctx, repo, "config", "filter.reviewed.clean", filter))
	file := filepath.Join(worktree.WorkingDir, "tracked.txt")
	require.NoError(t, os.Chtimes(file, time.Unix(1, 0), time.Unix(1, 0)))

	caller := channel.LocalAgentCaller(owner)
	review, err := svc.inspectReviewedBranchDeletion(ctx, caller, worktree.WorkingDir, nil)
	require.NoError(t, err)
	require.Empty(t, review.GetWorktreeRemovalVerdict().GetBlockedReason())
	require.NotEmpty(t, review.GetRemovalSelectionId())
	require.Contains(t, strings.Join(review.GetWorktreeRemovalVerdict().GetForceRequired().GetReasons(), "; "), "local Git filters")
	require.NoFileExists(t, marker)

	result := svc.removeReviewedWorktree(ctx, caller, &leapmuxv1.RemoveReviewedWorktreeRequest{
		Path: worktree.WorkingDir, RemovalSelectionId: selection, Force: false,
	}, worktree.WorkingDir)
	require.Equal(t, leapmuxv1.ReviewedWorktreeRemovalOutcome_REVIEWED_WORKTREE_REMOVAL_OUTCOME_REFUSED, result.GetOutcome())
	require.Contains(t, result.GetErrorHint(), "local Git filters")
	require.NoFileExists(t, marker)
	require.FileExists(t, file)

	// Force with the pre-filter token must fail the TOCTOU escalation guard.
	escalated := svc.removeReviewedWorktree(ctx, caller, &leapmuxv1.RemoveReviewedWorktreeRequest{
		Path: worktree.WorkingDir, RemovalSelectionId: selection, Force: true,
	}, worktree.WorkingDir)
	require.Equal(t, leapmuxv1.ReviewedWorktreeRemovalOutcome_REVIEWED_WORKTREE_REMOVAL_OUTCOME_REFUSED, escalated.GetOutcome())
	require.NoFileExists(t, marker)
	require.FileExists(t, file)

	// Force with the reviewed selection removes the worktree and branch without running the filter.
	confirmed := svc.removeReviewedWorktree(ctx, caller, &leapmuxv1.RemoveReviewedWorktreeRequest{
		Path: worktree.WorkingDir, RemovalSelectionId: review.GetRemovalSelectionId(), Force: true,
	}, worktree.WorkingDir)
	require.Equal(t, leapmuxv1.ReviewedWorktreeRemovalOutcome_REVIEWED_WORKTREE_REMOVAL_OUTCOME_CONFIRMED, confirmed.GetOutcome(), confirmed)
	require.NoDirExists(t, worktree.WorkingDir)
	assert.False(t, localBranchExists(t, repo, "with-filter"))
	require.NoFileExists(t, marker)
}

func TestReviewedCheckoutSubdirectoryRefusesStaleTracking(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	ctx := t.Context()
	original := initRepo(t)
	replacement := initRepo(t)
	worktree := createWorktreeForTest(t, svc, original, "same-branch")

	require.NoError(t, gitutil.Run(ctx, original, "worktree", "remove", worktree.WorkingDir))
	require.NoError(t, gitutil.Run(ctx, replacement, "worktree", "add", "-b", "same-branch", worktree.WorkingDir))
	child := filepath.Join(worktree.WorkingDir, "subdir")
	require.NoError(t, os.Mkdir(child, 0o700))
	var result gitModeResult
	require.ErrorIs(t, svc.attachWorktreeIfPresent(ctx, &result, child), errTrackedWorktreeRepository)
	require.Empty(t, result.WorktreeID)
	owner := svc.RegisteredBy().String()
	const fileID = "replacement-file"
	require.NoError(t, svc.TabPayloads.Register(ctx, RegisterTabPayloadParams{
		UserID: owner, TabID: fileID, Payload: fileTabPayload(filepath.Join(child, "file"), child),
	}))
	_, err := svc.Queries.GetWorktreeForTab(ctx, db.GetWorktreeForTabParams{
		TabType: leapmuxv1.TabType_TAB_TYPE_FILE, TabID: fileID, UserID: owner,
	})
	require.ErrorIs(t, err, sql.ErrNoRows)

	require.DirExists(t, child)
}

func storeWorktreeRemovalTestSelection(t *testing.T, svc *Service, owner userid.UserID, info *gitPathInfo) string {
	t.Helper()
	selection, err := captureRemovalSelection(owner, info)
	require.NoError(t, err)
	token := svc.storeRemovalSelection(selection)
	require.NotEmpty(t, token)
	return token
}

func TestReviewedRemovalRPCReportsUncertainWithUTF8DiagnosticAfterNativeInvocation(t *testing.T) {
	t.Parallel()
	for _, nativeRemoves := range []bool{false, true} {
		name := "runner-fails-before-removing"
		if nativeRemoves {
			name = "runner-fails-after-removing"
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			svc, dispatcher, _ := setupTestService(t)
			repo := initRepo(t)
			worktree := filepath.Join(t.TempDir(), "untracked-checkout")
			require.NoError(t, gitutil.Run(t.Context(), repo, "worktree", "add", "-b", "uncertain-checkout", worktree))
			review := newTestWriter()
			dispatch(dispatcher, leapmuxv1connect.WorkerGitServiceInspectBranchDeletionProcedure,
				&leapmuxv1.InspectBranchDeletionRequest{Path: worktree, PrepareWorktreeRemoval: true}, review)
			require.Empty(t, review.errors)
			require.Len(t, review.responses, 1)
			var inspected leapmuxv1.InspectBranchDeletionResponse
			require.NoError(t, proto.Unmarshal(review.responses[0].GetPayload(), &inspected))
			require.Empty(t, inspected.GetWorktreeId())
			require.NotEmpty(t, inspected.GetRemovalSelectionId())
			calls := 0
			svc.reviewedWorktreeRemoveRun = func(ctx context.Context, repository gitutil.Repository, path string, force bool) error {
				calls++
				if nativeRemoves {
					if err := repository.Run(ctx, worktreeRemoveArgs(path, force)...); err != nil {
						return err
					}
				}
				return errors.New(strings.Repeat("a", maxDegradedHintDetail-2) + "é and omitted details")
			}
			remove := func() *leapmuxv1.RemoveReviewedWorktreeResponse {
				w := newTestWriter()
				dispatch(dispatcher, leapmuxv1connect.WorkerGitServiceRemoveReviewedWorktreeProcedure,
					&leapmuxv1.RemoveReviewedWorktreeRequest{
						Path: inspected.GetWorktreePath(), RemovalSelectionId: inspected.GetRemovalSelectionId(),
					}, w)
				require.Empty(t, w.errors)
				require.Len(t, w.responses, 1)
				var response leapmuxv1.RemoveReviewedWorktreeResponse
				require.NoError(t, proto.Unmarshal(w.responses[0].GetPayload(), &response))
				return &response
			}
			result := remove()
			require.Equal(t, leapmuxv1.ReviewedWorktreeRemovalOutcome_REVIEWED_WORKTREE_REMOVAL_OUTCOME_UNCERTAIN, result.GetOutcome())
			require.True(t, utf8.ValidString(result.GetErrorHint()))
			require.True(t, strings.HasSuffix(result.GetErrorHint(), "…"))
			require.LessOrEqual(t, len(result.GetErrorHint()), maxDegradedHintDetail)
			if nativeRemoves {
				require.NoDirExists(t, worktree)
			} else {
				require.DirExists(t, worktree)
			}
			require.NoError(t, gitutil.Run(t.Context(), repo, "show-ref", "--verify", "refs/heads/uncertain-checkout"))
			require.Equal(t, leapmuxv1.ReviewedWorktreeRemovalOutcome_REVIEWED_WORKTREE_REMOVAL_OUTCOME_REFUSED, remove().GetOutcome())
			require.Equal(t, 1, calls)
		})
	}
}

func TestReviewedRemovalRejectsChangedIdentityAuthorityAndLateReferences(t *testing.T) {
	t.Parallel()
	for _, scenario := range []string{"replaced", "advanced", "switched", "expired", "locked", "sparse", "assume unchanged", "skip worktree", "nested ignored checkout", "submodule", "new reference"} {
		t.Run(scenario, func(t *testing.T) {
			t.Parallel()
			svc, dispatcher, _ := setupTestService(t)
			ctx := t.Context()
			repo := initRepo(t)
			require.NoError(t, os.WriteFile(filepath.Join(repo, "tracked.txt"), []byte("tracked\n"), 0o600))
			require.NoError(t, gitutil.Run(ctx, repo, "add", "tracked.txt"))
			require.NoError(t, gitutil.Run(ctx, repo, "commit", "-m", "Add a tracked file"))
			worktree := filepath.Join(t.TempDir(), "reviewed")
			require.NoError(t, gitutil.Run(ctx, repo, "worktree", "add", "-b", "reviewed", worktree))
			inspect := &leapmuxv1.InspectBranchDeletionRequest{Path: worktree, PrepareWorktreeRemoval: true}
			owner := svc.RegisteredBy()
			readOnly := channel.NewCaller(owner, authscope.MustNew(leapmuxv1.Scope_SCOPE_GIT_READ))
			dispatchFor := func(caller channel.Caller, method string, request proto.Message) *testResponseWriter {
				wire, err := proto.Marshal(request)
				require.NoError(t, err)
				w := newTestWriter()
				dispatchTestRequest(dispatcher, ctx, caller, &leapmuxv1.InnerRpcRequest{
					Method: method, Payload: wire,
				}, w)
				return w
			}
			read := dispatchFor(readOnly, leapmuxv1connect.WorkerGitServiceInspectBranchDeletionProcedure, inspect)
			require.Empty(t, read.errors)
			require.Len(t, read.responses, 1)
			var review leapmuxv1.InspectBranchDeletionResponse
			require.NoError(t, proto.Unmarshal(read.responses[0].GetPayload(), &review))
			require.Empty(t, review.GetRemovalSelectionId())
			require.Contains(t, review.GetWorktreeRemovalVerdict().GetBlockedReason(), "Git write access")

			full := channel.LocalAgentCaller(owner)
			read = dispatchFor(full, leapmuxv1connect.WorkerGitServiceInspectBranchDeletionProcedure, inspect)
			require.Empty(t, read.errors)
			require.Len(t, read.responses, 1)
			review.Reset()
			require.NoError(t, proto.Unmarshal(read.responses[0].GetPayload(), &review))
			token, path := review.GetRemovalSelectionId(), review.GetWorktreePath()
			require.NotEmpty(t, token)
			confirm := &leapmuxv1.InspectWorktreeRemovalRequest{Path: path, RemovalSelectionId: token}
			remove := &leapmuxv1.RemoveReviewedWorktreeRequest{Path: path, RemovalSelectionId: token}
			for _, operation := range []struct {
				method  string
				request proto.Message
			}{
				{leapmuxv1connect.WorkerGitServiceInspectWorktreeRemovalProcedure, confirm},
				{leapmuxv1connect.WorkerGitServiceRemoveReviewedWorktreeProcedure, remove},
			} {
				denied := dispatchFor(readOnly, operation.method, operation.request)
				require.Len(t, denied.errors, 1)
				require.Equal(t, int32(codes.PermissionDenied), denied.errors[0].code)
			}

			switch scenario {
			case "replaced":
				require.NoError(t, gitutil.Run(ctx, repo, "worktree", "move", path, filepath.Join(t.TempDir(), "original")))
				require.NoError(t, gitutil.Run(ctx, repo, "worktree", "add", "--force", path, "reviewed"))
			case "advanced":
				require.NoError(t, gitutil.Run(ctx, path, "commit", "--allow-empty", "-m", "Advance the reviewed reference"))
			case "switched":
				require.NoError(t, gitutil.Run(ctx, path, "switch", "-c", "different-branch"))
			case "expired":
				svc.worktreeRemovalSelections.mu.Lock()
				entry := svc.worktreeRemovalSelections.entries[token]
				entry.expiresAt = svc.Clock.Now()
				svc.worktreeRemovalSelections.entries[token] = entry
				svc.worktreeRemovalSelections.mu.Unlock()
			case "locked":
				require.NoError(t, gitutil.Run(ctx, repo, "worktree", "lock", path))
			case "sparse":
				require.NoError(t, gitutil.Run(ctx, path, "config", "core.sparseCheckout", "true"))
			case "assume unchanged", "skip worktree":
				tracked, err := gitutil.Output(ctx, path, "ls-files")
				require.NoError(t, err)
				file, _, _ := strings.Cut(tracked, "\n")
				require.NotEmpty(t, file)
				flag := "--assume-unchanged"
				if scenario == "skip worktree" {
					flag = "--skip-worktree"
				}
				require.NoError(t, gitutil.Run(ctx, path, "update-index", flag, "--", file))
				require.NoError(t, os.WriteFile(filepath.Join(path, file), []byte("hidden change"), 0o600))
			case "nested ignored checkout":
				directory := filepath.Join(path, "nested.git")
				require.NoError(t, os.Mkdir(directory, 0o700))
				initBareRepo(t, directory)
				exclude := filepath.Join(repo, ".git", "info", "exclude")
				require.NoError(t, os.WriteFile(exclude, []byte("nested.git/\n"), 0o600))
				require.NoError(t, gitutil.Run(ctx, path, "check-ignore", "nested.git"))
			case "submodule":
				head, err := gitutil.Output(ctx, path, "rev-parse", "HEAD")
				require.NoError(t, err)
				require.NoError(t, gitutil.Run(ctx, path, "update-index", "--add", "--cacheinfo", "160000,"+strings.TrimSpace(head)+",submodule"))
			case "new reference":
				createTerminalForPath(t, svc, "late-terminal", path)
			}

			checked := dispatchFor(full, leapmuxv1connect.WorkerGitServiceInspectWorktreeRemovalProcedure, confirm)
			require.Empty(t, checked.errors)
			require.Len(t, checked.responses, 1)
			var confirmation leapmuxv1.InspectWorktreeRemovalResponse
			require.NoError(t, proto.Unmarshal(checked.responses[0].GetPayload(), &confirmation))
			if scenario == "new reference" {
				require.Empty(t, confirmation.GetBlockedReason(), "a planned ordinary close can retire a live tab")
			} else {
				require.NotEmpty(t, confirmation.GetBlockedReason())
			}
			result := dispatchFor(full, leapmuxv1connect.WorkerGitServiceRemoveReviewedWorktreeProcedure, remove)
			require.Empty(t, result.errors)
			require.Len(t, result.responses, 1)
			var removed leapmuxv1.RemoveReviewedWorktreeResponse
			require.NoError(t, proto.Unmarshal(result.responses[0].GetPayload(), &removed))
			require.Equal(t, leapmuxv1.ReviewedWorktreeRemovalOutcome_REVIEWED_WORKTREE_REMOVAL_OUTCOME_REFUSED, removed.GetOutcome())
			require.DirExists(t, path)
			require.NoError(t, gitutil.Run(ctx, repo, "show-ref", "--verify", "refs/heads/reviewed"))

			// Force=true with a pre-change token must STILL be refused for BOTH hard blocks AND late forceable conditions (TOCTOU escalation guard).
			forcedRemove := &leapmuxv1.RemoveReviewedWorktreeRequest{Path: path, RemovalSelectionId: token, Force: true}
			forcedResult := dispatchFor(full, leapmuxv1connect.WorkerGitServiceRemoveReviewedWorktreeProcedure, forcedRemove)
			require.Empty(t, forcedResult.errors)
			require.Len(t, forcedResult.responses, 1)
			var forcedRemoved leapmuxv1.RemoveReviewedWorktreeResponse
			require.NoError(t, proto.Unmarshal(forcedResult.responses[0].GetPayload(), &forcedRemoved))
			require.Equal(t, leapmuxv1.ReviewedWorktreeRemovalOutcome_REVIEWED_WORKTREE_REMOVAL_OUTCOME_REFUSED, forcedRemoved.GetOutcome())
			require.DirExists(t, path)
			require.NoError(t, gitutil.Run(ctx, repo, "show-ref", "--verify", "refs/heads/reviewed"))
		})
	}
}

func TestReviewedRemovalForceHonoursReviewedWarningsAndStillBlocksHardBlocks(t *testing.T) {
	t.Parallel()
	for _, scenario := range []string{"dirty", "sparse", "assume unchanged", "skip worktree", "nested ignored checkout", "staged submodule"} {
		t.Run("force-succeeds/"+scenario, func(t *testing.T) {
			t.Parallel()
			svc, _, _ := setupTestService(t)
			ctx := t.Context()
			repo := initRepo(t)
			require.NoError(t, os.WriteFile(filepath.Join(repo, "tracked.txt"), []byte("tracked\n"), 0o600))
			require.NoError(t, gitutil.Run(ctx, repo, "add", "tracked.txt"))
			require.NoError(t, gitutil.Run(ctx, repo, "commit", "-m", "Add a tracked file"))
			worktree := filepath.Join(t.TempDir(), "force-ok")
			require.NoError(t, gitutil.Run(ctx, repo, "worktree", "add", "-b", "force-ok", worktree))

			switch scenario {
			case "dirty":
				require.NoError(t, os.WriteFile(filepath.Join(worktree, "untracked.txt"), []byte("dirty\n"), 0o600))
			case "sparse":
				require.NoError(t, gitutil.Run(ctx, worktree, "config", "core.sparseCheckout", "true"))
			case "assume unchanged":
				require.NoError(t, gitutil.Run(ctx, worktree, "update-index", "--assume-unchanged", "--", "tracked.txt"))
			case "skip worktree":
				require.NoError(t, gitutil.Run(ctx, worktree, "update-index", "--skip-worktree", "--", "tracked.txt"))
			case "nested ignored checkout":
				directory := filepath.Join(worktree, "nested.git")
				require.NoError(t, os.Mkdir(directory, 0o700))
				initBareRepo(t, directory)
				exclude := filepath.Join(repo, ".git", "info", "exclude")
				require.NoError(t, os.WriteFile(exclude, []byte("nested.git/\n"), 0o600))
			case "staged submodule":
				head, err := gitutil.Output(ctx, worktree, "rev-parse", "HEAD")
				require.NoError(t, err)
				require.NoError(t, gitutil.Run(ctx, worktree, "update-index", "--add", "--cacheinfo", "160000,"+strings.TrimSpace(head)+",submodule"))
			}

			caller := channel.LocalAgentCaller(svc.RegisteredBy())
			review, err := svc.inspectReviewedBranchDeletion(ctx, caller, worktree, nil)
			require.NoError(t, err)
			require.Empty(t, review.GetWorktreeRemovalVerdict().GetBlockedReason())
			require.NotEmpty(t, review.GetWorktreeRemovalVerdict().GetForceRequired().GetReasons())
			require.NotEmpty(t, review.GetRemovalSelectionId())

			confirmed := svc.removeReviewedWorktree(ctx, caller, &leapmuxv1.RemoveReviewedWorktreeRequest{
				Path: review.GetWorktreePath(), RemovalSelectionId: review.GetRemovalSelectionId(), Force: true,
			}, review.GetWorktreePath())
			require.Equal(t, leapmuxv1.ReviewedWorktreeRemovalOutcome_REVIEWED_WORKTREE_REMOVAL_OUTCOME_CONFIRMED, confirmed.GetOutcome(), confirmed)
			require.NoDirExists(t, worktree)
			assert.False(t, localBranchExists(t, repo, "force-ok"))
		})
	}

	t.Run("hard-block/nested-tracked-worktree", func(t *testing.T) {
		t.Parallel()
		svc, _, _ := setupTestService(t)
		ctx := t.Context()
		outerRepo, innerRepo := initRepo(t), initRepo(t)
		outer := createWorktreeForTest(t, svc, outerRepo, "outer-hard-block")

		caller := channel.LocalAgentCaller(svc.RegisteredBy())
		beforeNested, err := svc.inspectReviewedBranchDeletion(ctx, caller, outer.WorkingDir, nil)
		require.NoError(t, err)
		require.NotEmpty(t, beforeNested.GetRemovalSelectionId())

		innerPath := filepath.Join(outer.WorkingDir, "nested-tracked")
		plan, err := svc.validateCreateWorktree(ctx, createWorktreeValidation{
			workingDir: innerRepo, branch: "inner-tracked", explicitPath: innerPath,
		})
		require.NoError(t, err)
		_, err = svc.executeCreateWorktree(ctx, plan)
		require.NoError(t, err)

		review, err := svc.inspectReviewedBranchDeletion(ctx, caller, outer.WorkingDir, nil)
		require.NoError(t, err)
		require.Contains(t, review.GetWorktreeRemovalVerdict().GetBlockedReason(), "contains another worktree")
		require.Empty(t, review.GetWorktreeRemovalVerdict().GetForceRequired().GetReasons())
		require.Empty(t, review.GetRemovalSelectionId())

		refused := svc.removeReviewedWorktree(ctx, caller, &leapmuxv1.RemoveReviewedWorktreeRequest{
			Path:               beforeNested.GetWorktreePath(),
			RemovalSelectionId: beforeNested.GetRemovalSelectionId(),
			Force:              true,
		}, beforeNested.GetWorktreePath())
		require.Equal(t, leapmuxv1.ReviewedWorktreeRemovalOutcome_REVIEWED_WORKTREE_REMOVAL_OUTCOME_REFUSED, refused.GetOutcome())
		require.Contains(t, refused.GetErrorHint(), "contains another worktree")
		require.DirExists(t, outer.WorkingDir)
		assert.True(t, localBranchExists(t, outerRepo, "outer-hard-block"))
	})
}

func TestReviewedRemovalUsesOneTokenForOneOwnerAndWorker(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	otherWorker, _, _ := setupTestService(t)
	ctx := testutil.WallClockContext(t)
	repo := initRepo(t)
	checkout := createWorktreeForTest(t, svc, repo, "single-use-removal")
	info, err := queryGitPathInfo(ctx, checkout.WorkingDir)
	require.NoError(t, err)
	owner := svc.RegisteredBy()
	caller := channel.LocalAgentCaller(owner)
	req := &leapmuxv1.RemoveReviewedWorktreeRequest{Path: checkout.WorkingDir,
		RemovalSelectionId: storeWorktreeRemovalTestSelection(t, svc, owner, info)}
	const refused = leapmuxv1.ReviewedWorktreeRemovalOutcome_REVIEWED_WORKTREE_REMOVAL_OUTCOME_REFUSED
	const confirmed = leapmuxv1.ReviewedWorktreeRemovalOutcome_REVIEWED_WORKTREE_REMOVAL_OUTCOME_CONFIRMED
	require.Equal(t, refused, otherWorker.removeReviewedWorktree(ctx, caller, req, req.GetPath()).GetOutcome())
	otherUser := channel.LocalAgentCaller(userid.MustNew("another-owner"))
	require.Equal(t, refused, svc.removeReviewedWorktree(ctx, otherUser, req, req.GetPath()).GetOutcome())
	require.DirExists(t, checkout.WorkingDir)

	entered, release := make(chan struct{}), make(chan struct{})
	allowRemoval := sync.OnceFunc(func() { close(release) })
	defer allowRemoval()
	var runs atomic.Int64
	svc.reviewedWorktreeRemoveRun = func(ctx context.Context, repo gitutil.Repository, path string, force bool) error {
		if runs.Add(1) == 1 {
			close(entered)
		}
		<-release
		return repo.Run(ctx, worktreeRemoveArgs(path, force)...)
	}
	results := make(chan leapmuxv1.ReviewedWorktreeRemovalOutcome, 2)
	execute := func() { results <- svc.removeReviewedWorktree(ctx, caller, req, req.GetPath()).GetOutcome() }
	go execute()
	select {
	case <-entered:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	duplicate := make(chan struct{})
	go func() {
		close(duplicate)
		execute()
	}()
	<-duplicate
	allowRemoval()
	var outcomes []leapmuxv1.ReviewedWorktreeRemovalOutcome
	for range 2 {
		select {
		case outcome := <-results:
			outcomes = append(outcomes, outcome)
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
	require.ElementsMatch(t, []leapmuxv1.ReviewedWorktreeRemovalOutcome{confirmed, refused}, outcomes)
	require.Equal(t, int64(1), runs.Load())
	require.NoDirExists(t, checkout.WorkingDir)
}

func TestReviewedWorktreeRemovalIgnoresGlobalGitFilters(t *testing.T) {
	// Not parallel because t.Setenv mutates GIT_CONFIG_GLOBAL for this process.
	globalConfig := filepath.Join(t.TempDir(), "gitconfig")
	require.NoError(t, os.WriteFile(globalConfig, []byte("[filter \"lfs\"]\n\tclean = git-lfs clean -- %f\n\tprocess = git-lfs filter-process\n"), 0o600))
	t.Setenv("GIT_CONFIG_GLOBAL", globalConfig)

	svc, _, _ := setupTestService(t)
	ctx := t.Context()
	repo := initRepo(t)
	worktree := createWorktreeForTest(t, svc, repo, "global-lfs")

	caller := channel.LocalAgentCaller(svc.RegisteredBy())
	review, err := svc.inspectReviewedBranchDeletion(ctx, caller, worktree.WorkingDir, nil)
	require.NoError(t, err)
	require.Empty(t, review.GetWorktreeRemovalVerdict().GetBlockedReason(), "global git-lfs filters must not block worktree inspection")
	require.NotEmpty(t, review.GetRemovalSelectionId())
}

// reviewedRemovalAfterRemove returns a removal run that runs the real `git
// worktree remove` and then after, to change the branch between the removal
// and the branch step.
func reviewedRemovalAfterRemove(t *testing.T, after func()) func(context.Context, gitutil.Repository, string, bool) error {
	t.Helper()
	return func(ctx context.Context, repository gitutil.Repository, path string, force bool) error {
		if err := repository.Run(ctx, worktreeRemoveArgs(path, force)...); err != nil {
			return err
		}
		after()
		return nil
	}
}

func TestReviewedWorktreeRemovalKeepsABranchThatMoved(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	repo := initRepo(t)
	worktree := createWorktreeForTest(t, svc, repo, "moved-branch")
	ctx := t.Context()
	run(t, worktree.WorkingDir, "git", "commit", "--allow-empty", "-m", "work")
	run(t, worktree.WorkingDir, "git", "tag", "holder")
	previous := strings.TrimSpace(run(t, worktree.WorkingDir, "git", "rev-parse", "HEAD^"))
	info, err := queryGitPathInfo(ctx, worktree.WorkingDir)
	require.NoError(t, err)
	owner := svc.RegisteredBy()
	selection := storeWorktreeRemovalTestSelection(t, svc, owner, info)
	svc.reviewedWorktreeRemoveRun = reviewedRemovalAfterRemove(t, func() {
		run(t, repo, "git", "update-ref", "refs/heads/moved-branch", previous)
	})

	result := svc.removeReviewedWorktree(ctx, channel.LocalAgentCaller(owner), &leapmuxv1.RemoveReviewedWorktreeRequest{
		Path: worktree.WorkingDir, RemovalSelectionId: selection,
	}, worktree.WorkingDir)

	require.Equal(t, leapmuxv1.ReviewedWorktreeRemovalOutcome_REVIEWED_WORKTREE_REMOVAL_OUTCOME_CONFIRMED, result.GetOutcome(), result)
	assert.Equal(t, previous, strings.TrimSpace(run(t, repo, "git", "rev-parse", "refs/heads/moved-branch")), "a branch that moved stays")
	require.NotNil(t, result.GetBranchCleanup())
	assert.Equal(t, "The branch moved to another commit before the Worker could delete it.", result.GetBranchCleanup().GetKeptReason())
}

func TestReviewedWorktreeRemovalKeepsABranchCheckedOutElsewhere(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	repo := initRepo(t)
	worktree := createWorktreeForTest(t, svc, repo, "taken-branch")
	ctx := t.Context()
	info, err := queryGitPathInfo(ctx, worktree.WorkingDir)
	require.NoError(t, err)
	owner := svc.RegisteredBy()
	selection := storeWorktreeRemovalTestSelection(t, svc, owner, info)
	elsewhere := filepath.Join(t.TempDir(), "elsewhere")
	svc.reviewedWorktreeRemoveRun = reviewedRemovalAfterRemove(t, func() {
		run(t, repo, "git", "worktree", "add", elsewhere, "taken-branch")
	})

	result := svc.removeReviewedWorktree(ctx, channel.LocalAgentCaller(owner), &leapmuxv1.RemoveReviewedWorktreeRequest{
		Path: worktree.WorkingDir, RemovalSelectionId: selection,
	}, worktree.WorkingDir)

	require.Equal(t, leapmuxv1.ReviewedWorktreeRemovalOutcome_REVIEWED_WORKTREE_REMOVAL_OUTCOME_CONFIRMED, result.GetOutcome(), result)
	assert.True(t, localBranchExists(t, repo, "taken-branch"))
	require.NotNil(t, result.GetBranchCleanup())
	assert.Equal(t, "Another worktree has this branch checked out.", result.GetBranchCleanup().GetKeptReason())
}

// reviewedRemovalWait is a reviewed worktree on a service whose clock the test
// drives. trap catches each poll timer of a waiting removal.
type reviewedRemovalWait struct {
	svc        *Service
	dispatcher testRPCDispatcher
	ctx        context.Context
	clock      *quartz.Mock
	trap       *quartz.Trap
	repo       string
	checkout   string
	branch     string
	info       *gitPathInfo
}

func setupReviewedRemovalWait(t *testing.T, branch string, opts ...setupOption) reviewedRemovalWait {
	t.Helper()
	clock := testutil.NewQuartzMock(t)
	svc, dispatcher, _ := setupTestService(t, append([]setupOption{withClock(clock)}, opts...)...)
	trap := clock.Trap().NewTimer(reviewedRemovalPollTag)
	t.Cleanup(trap.Close)
	repo := initRepo(t)
	worktree := createWorktreeForTest(t, svc, repo, branch)
	// The mock clock controls the poll timers. The checks before removal
	// and the removal itself run real Git commands.
	ctx := testutil.WallClockContext(t)
	info, err := queryGitPathInfo(ctx, worktree.WorkingDir)
	require.NoError(t, err)
	return reviewedRemovalWait{
		svc: svc, dispatcher: dispatcher, ctx: ctx, clock: clock, trap: trap,
		repo: repo, checkout: worktree.WorkingDir, branch: branch, info: info,
	}
}

// remove stores a selection of the checkout and starts its removal, which
// closes closing.
func (fx reviewedRemovalWait) remove(t *testing.T, closing ...*leapmuxv1.TabIdent) <-chan *leapmuxv1.RemoveReviewedWorktreeResponse {
	t.Helper()
	owner := fx.svc.RegisteredBy()
	return startReviewedRemoval(fx.svc, channel.LocalAgentCaller(owner), &leapmuxv1.RemoveReviewedWorktreeRequest{
		Path: fx.checkout, RemovalSelectionId: storeWorktreeRemovalTestSelection(t, fx.svc, owner, fx.info), ClosingTabs: closing,
	})
}

// assertRemoved asserts that a confirmed removal deleted the checkout and its
// branch.
func (fx reviewedRemovalWait) assertRemoved(t *testing.T, response *leapmuxv1.RemoveReviewedWorktreeResponse) {
	t.Helper()
	require.Equal(t, leapmuxv1.ReviewedWorktreeRemovalOutcome_REVIEWED_WORKTREE_REMOVAL_OUTCOME_CONFIRMED, response.GetOutcome(), response)
	assert.NoDirExists(t, fx.checkout)
	assert.False(t, localBranchExists(t, fx.repo, fx.branch))
}

// assertRefused asserts a refusal that kept the checkout and its branch.
func (fx reviewedRemovalWait) assertRefused(t *testing.T, response *leapmuxv1.RemoveReviewedWorktreeResponse, hint string) {
	t.Helper()
	require.Equal(t, leapmuxv1.ReviewedWorktreeRemovalOutcome_REVIEWED_WORKTREE_REMOVAL_OUTCOME_REFUSED, response.GetOutcome(), response)
	assert.Equal(t, hint, response.GetErrorHint())
	assert.DirExists(t, fx.checkout)
	assert.True(t, localBranchExists(t, fx.repo, fx.branch))
}

// startReviewedRemoval runs removeReviewedWorktree on its own goroutine, as
// the handler does, and returns the channel that receives its answer.
func startReviewedRemoval(svc *Service, caller channel.Caller, request *leapmuxv1.RemoveReviewedWorktreeRequest) <-chan *leapmuxv1.RemoveReviewedWorktreeResponse {
	done := make(chan *leapmuxv1.RemoveReviewedWorktreeResponse, 1)
	go func() { done <- svc.removeReviewedWorktree(bgCtx(), caller, request, request.GetPath()) }()
	return done
}

// decodeRemovalReply reads the one reply of a RemoveReviewedWorktree dispatch.
// Any other reply becomes a response whose error hint describes it, so a
// goroutine can hand it to the test without failing the test itself.
func decodeRemovalReply(w *testResponseWriter) *leapmuxv1.RemoveReviewedWorktreeResponse {
	var response leapmuxv1.RemoveReviewedWorktreeResponse
	if len(w.errors) != 0 || len(w.responses) != 1 || proto.Unmarshal(w.responses[0].GetPayload(), &response) != nil {
		return &leapmuxv1.RemoveReviewedWorktreeResponse{ErrorHint: fmt.Sprintf("unexpected reply: errors %v, responses %d", w.errors, len(w.responses))}
	}
	return &response
}

// pollOrAnswer waits for the next trapped poll timer of a removal, or for its
// answer, and returns the one that comes first. The call is unreleased.
func pollOrAnswer(t *testing.T, ctx context.Context, trap *quartz.Trap, done <-chan *leapmuxv1.RemoveReviewedWorktreeResponse) (*quartz.Call, *leapmuxv1.RemoveReviewedWorktreeResponse) {
	t.Helper()
	waitCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	calls := make(chan *quartz.Call, 1)
	go func() {
		// The removal makes no call after its answer, so a cancelled wait
		// never drops a call.
		if call, err := trap.Wait(waitCtx); err == nil {
			calls <- call
		}
	}()
	select {
	case call := <-calls:
		return call, nil
	case response := <-done:
		return nil, response
	case <-ctx.Done():
		require.FailNow(t, "the removal neither polled nor answered", ctx.Err().Error())
		return nil, nil
	}
}

// nextRemovalPoll returns the next trapped poll call of a removal, unreleased.
// A removal that answers first fails the test with its answer, so a removal
// that does not wait fails with its own refusal.
func nextRemovalPoll(t *testing.T, ctx context.Context, trap *quartz.Trap, done <-chan *leapmuxv1.RemoveReviewedWorktreeResponse) *quartz.Call {
	t.Helper()
	call, response := pollOrAnswer(t, ctx, trap, done)
	if call == nil {
		require.FailNow(t, "the removal answered before its next poll", "%v", response)
	}
	return call
}

// releasePoll releases a trapped poll call and fires the timer that it makes.
func releasePoll(ctx context.Context, clock *quartz.Mock, call *quartz.Call) {
	call.MustRelease(ctx)
	clock.Advance(reviewedRemovalTeardownPoll).MustWait(ctx)
}

// advanceRemovalPolls lets a waiting removal poll n times.
func advanceRemovalPolls(t *testing.T, ctx context.Context, clock *quartz.Mock, trap *quartz.Trap, done <-chan *leapmuxv1.RemoveReviewedWorktreeResponse, n int) {
	t.Helper()
	for range n {
		releasePoll(ctx, clock, nextRemovalPoll(t, ctx, trap, done))
	}
}

// advanceRemovalPollsUntilDone lets a waiting removal poll until it answers,
// and returns the answer.
func advanceRemovalPollsUntilDone(t *testing.T, ctx context.Context, clock *quartz.Mock, trap *quartz.Trap, done <-chan *leapmuxv1.RemoveReviewedWorktreeResponse) *leapmuxv1.RemoveReviewedWorktreeResponse {
	t.Helper()
	for {
		call, response := pollOrAnswer(t, ctx, trap, done)
		if call == nil {
			return response
		}
		releasePoll(ctx, clock, call)
	}
}

// assertNoAnswer asserts that a waiting removal has not answered yet.
func assertNoAnswer(t *testing.T, done <-chan *leapmuxv1.RemoveReviewedWorktreeResponse) {
	t.Helper()
	select {
	case response := <-done:
		require.FailNow(t, "the removal answered while a closing tab held it", "%v", response)
	default:
	}
}

// The first trap precedes timer creation. Move to one poll before
// the deadline without repeating hundreds of real SQLite queries.
func (fx reviewedRemovalWait) crossDeadline(t *testing.T, done <-chan *leapmuxv1.RemoveReviewedWorktreeResponse) {
	t.Helper()
	first := nextRemovalPoll(t, fx.ctx, fx.trap, done)
	require.Equal(t, reviewedRemovalTeardownPoll, first.Duration)
	fx.clock.Advance(fx.svc.reviewedRemovalTeardownWait() - reviewedRemovalTeardownPoll).MustWait(fx.ctx)
	releasePoll(fx.ctx, fx.clock, first)
	// The exact deadline still permits a poll. The next tick ends the wait.
	releasePoll(fx.ctx, fx.clock, nextRemovalPoll(t, fx.ctx, fx.trap, done))
}

func TestReviewedRemovalWaitsForAClosingTab(t *testing.T) {
	t.Parallel()
	fx := setupReviewedRemovalWait(t, "wait-for-close")
	createTerminalForPath(t, fx.svc, "closing-terminal", fx.checkout)
	done := fx.remove(t, terminalTabIdent("closing-terminal"))

	call := nextRemovalPoll(t, fx.ctx, fx.trap, done)
	assertNoAnswer(t, done)
	closeTabAndWait(t, fx.svc, fx.dispatcher, &leapmuxv1.CloseTabRequest{Tab: terminalTabIdent("closing-terminal")})
	releasePoll(fx.ctx, fx.clock, call)

	fx.assertRemoved(t, advanceRemovalPollsUntilDone(t, fx.ctx, fx.clock, fx.trap, done))
}

func TestReviewedRemovalRefusesAfterTheTeardownDeadline(t *testing.T) {
	t.Parallel()
	fx := setupReviewedRemovalWait(t, "wait-deadline")
	createTerminalForPath(t, fx.svc, "open-terminal", fx.checkout)
	done := fx.remove(t, terminalTabIdent("open-terminal"))

	fx.crossDeadline(t, done)

	fx.assertRefused(t, advanceRemovalPollsUntilDone(t, fx.ctx, fx.clock, fx.trap, done), "open tabs still use this checkout")
}

func TestReviewedRemovalStopsWaitingWhenATeardownFails(t *testing.T) {
	t.Parallel()
	fx := setupReviewedRemovalWait(t, "wait-failed-teardown")
	createTerminalForPath(t, fx.svc, "failing-terminal", fx.checkout)
	// The close retires the row, but its teardown_pending clear fails, so the
	// tab stays a retiring reference and the close releases its teardown.
	_, err := fx.svc.DB.ExecContext(fx.ctx, `CREATE TRIGGER fail_teardown_finish BEFORE UPDATE OF teardown_pending ON tab_creations WHEN OLD.tab_id = 'failing-terminal' AND NEW.teardown_pending = 0 BEGIN SELECT RAISE(ABORT, 'teardown finish failed'); END`)
	require.NoError(t, err)
	require.NoError(t, fx.svc.Queries.InsertTabCreation(fx.ctx, db.InsertTabCreationParams{
		UserID: "user-1", WorkerID: fx.svc.WorkerID, TabID: "failing-terminal", TabType: int64(leapmuxv1.TabType_TAB_TYPE_TERMINAL),
		RequestHash: make([]byte, 32), RequestPayload: []byte{}, PublicationPayload: []byte{},
		RuntimePayload: []byte{}, PublicationResult: []byte{}, State: creationCommitted,
	}))
	done := fx.remove(t, terminalTabIdent("failing-terminal"))
	call := nextRemovalPoll(t, fx.ctx, fx.trap, done)

	outcome := closeTabAndWait(t, fx.svc, fx.dispatcher, &leapmuxv1.CloseTabRequest{Tab: terminalTabIdent("failing-terminal")})
	require.NotEqual(t, teardownConfirmed, outcome.GetTeardownState(), "the injected failure keeps the teardown pending")
	releasePoll(fx.ctx, fx.clock, call)

	call, response := pollOrAnswer(t, fx.ctx, fx.trap, done)
	require.Nil(t, call, "the removal stops waiting once the teardown released its entry")
	fx.assertRefused(t, response, "a tab that uses this checkout is still stopping")
}

func TestReviewedRemovalStopsWaitingAtShutdown(t *testing.T) {
	t.Parallel()
	fx := setupReviewedRemovalWait(t, "wait-shutdown")
	createTerminalForPath(t, fx.svc, "open-terminal", fx.checkout)
	done := fx.remove(t, terminalTabIdent("open-terminal"))

	call := nextRemovalPoll(t, fx.ctx, fx.trap, done)
	fx.svc.shuttingDown.Store(true)
	releasePoll(fx.ctx, fx.clock, call)

	call, response := pollOrAnswer(t, fx.ctx, fx.trap, done)
	require.Nil(t, call)
	fx.assertRefused(t, response, "the Worker is shutting down")
}

func TestReviewedRemovalDoesNotWaitForAnUnlistedTab(t *testing.T) {
	t.Parallel()
	fx := setupReviewedRemovalWait(t, "unlisted-tab")
	createTerminalForPath(t, fx.svc, "unlisted-terminal", fx.checkout)
	done := fx.remove(t)

	call, response := pollOrAnswer(t, fx.ctx, fx.trap, done)
	require.Nil(t, call, "the removal waits only for the tabs that it closes")
	fx.assertRefused(t, response, "open tabs still use this checkout")
}

func TestReviewedRemovalWaitsForARunningTeardown(t *testing.T) {
	t.Parallel()
	fx := setupReviewedRemovalWait(t, "wait-running-teardown")
	createTerminalForPath(t, fx.svc, "held-terminal", fx.checkout)
	retired := make(chan struct{})
	gate := make(chan struct{})
	release := sync.OnceFunc(func() { close(gate) })
	t.Cleanup(release)
	fx.svc.afterTabRowRetiredFn = func(tabID string) {
		if tabID == "held-terminal" {
			close(retired)
			<-gate
		}
	}
	closing := startClose(t, fx.dispatcher, fx.ctx, &leapmuxv1.CloseTabRequest{Tab: terminalTabIdent("held-terminal")})
	awaitSignal(t, retired, "the close did not retire the row")

	done := fx.remove(t, terminalTabIdent("held-terminal"))
	call := nextRemovalPoll(t, fx.ctx, fx.trap, done)
	assertNoAnswer(t, done)
	release()
	require.Equal(t, teardownConfirmed, closing.wait(t, fx.svc).GetTeardownState())
	releasePoll(fx.ctx, fx.clock, call)

	fx.assertRemoved(t, advanceRemovalPollsUntilDone(t, fx.ctx, fx.clock, fx.trap, done))
}

func TestReviewedRemovalIgnoresTheCallerCancellation(t *testing.T) {
	t.Parallel()
	fx := setupReviewedRemovalWait(t, "wait-caller-cancel")
	createTerminalForPath(t, fx.svc, "listed-terminal", fx.checkout)
	owner := fx.svc.RegisteredBy()
	payload, err := proto.Marshal(&leapmuxv1.RemoveReviewedWorktreeRequest{
		Path: fx.checkout, RemovalSelectionId: storeWorktreeRemovalTestSelection(t, fx.svc, owner, fx.info),
		ClosingTabs: []*leapmuxv1.TabIdent{terminalTabIdent("listed-terminal")},
	})
	require.NoError(t, err)
	callerCtx, cancelCaller := context.WithCancel(fx.ctx)
	done := make(chan *leapmuxv1.RemoveReviewedWorktreeResponse, 1)
	go func() {
		w := newTestWriter()
		dispatchTestRequest(fx.dispatcher, callerCtx, channel.LocalAgentCaller(owner), &leapmuxv1.InnerRpcRequest{
			Method: leapmuxv1connect.WorkerGitServiceRemoveReviewedWorktreeProcedure, Payload: payload,
		}, w)
		done <- decodeRemovalReply(w)
	}()
	call := nextRemovalPoll(t, fx.ctx, fx.trap, done)
	cancelCaller()
	closeTabAndWait(t, fx.svc, fx.dispatcher, &leapmuxv1.CloseTabRequest{Tab: terminalTabIdent("listed-terminal")})
	releasePoll(fx.ctx, fx.clock, call)

	fx.assertRemoved(t, advanceRemovalPollsUntilDone(t, fx.ctx, fx.clock, fx.trap, done))
}

func TestReviewedRemovalRenewsItsSelection(t *testing.T) {
	t.Parallel()
	fx := setupReviewedRemovalWait(t, "wait-renewal")
	createTerminalForPath(t, fx.svc, "slow-terminal", fx.checkout)
	owner := fx.svc.RegisteredBy()
	selection := storeWorktreeRemovalTestSelection(t, fx.svc, owner, fx.info)
	advanceMockClock(t, fx.clock, checkoutSelectionLifetime-10*time.Second)
	done := startReviewedRemoval(fx.svc, channel.LocalAgentCaller(owner), &leapmuxv1.RemoveReviewedWorktreeRequest{
		Path: fx.checkout, RemovalSelectionId: selection, ClosingTabs: []*leapmuxv1.TabIdent{terminalTabIdent("slow-terminal")},
	})

	advanceRemovalPolls(t, fx.ctx, fx.clock, fx.trap, done, 120)
	closeTabAndWait(t, fx.svc, fx.dispatcher, &leapmuxv1.CloseTabRequest{Tab: terminalTabIdent("slow-terminal")})
	advanceRemovalPolls(t, fx.ctx, fx.clock, fx.trap, done, 1)

	fx.assertRemoved(t, advanceRemovalPollsUntilDone(t, fx.ctx, fx.clock, fx.trap, done))
}

func TestReviewedRemovalWaitsOutACloseThatTheHubRefused(t *testing.T) {
	t.Parallel()
	fx := setupReviewedRemovalWait(t, "wait-hub-refused")
	fx.svc.CheckTabRetirement = func(context.Context, []*leapmuxv1.TabIdent) ([]*leapmuxv1.TabIdent, error) {
		return nil, nil
	}
	createTerminalForPath(t, fx.svc, "kept-terminal", fx.checkout)
	outcome := closeTabAndWait(t, fx.svc, fx.dispatcher, &leapmuxv1.CloseTabRequest{Tab: terminalTabIdent("kept-terminal")})
	require.Equal(t, "The Hub has not retired this tab", outcome.GetFailureMessage())
	done := fx.remove(t, terminalTabIdent("kept-terminal"))

	fx.crossDeadline(t, done)

	fx.assertRefused(t, advanceRemovalPollsUntilDone(t, fx.ctx, fx.clock, fx.trap, done), "open tabs still use this checkout")
}

// registerQuakeShell registers an open quake shell in dir, with no process.
func registerQuakeShell(t *testing.T, svc *Service, id, dir string) {
	t.Helper()
	_, created := svc.QuakeTerminals.RegisterOrAdopt(QuakeTerminal{ID: id, WorkingDir: dir, Cols: 80, Rows: 24})
	require.True(t, created)
}

func TestReviewedRemovalReapsAnUnusedQuakeShell(t *testing.T) {
	t.Parallel()
	fx := setupReviewedRemovalWait(t, "reap-quake")
	createAgentForPath(t, fx.svc, "listed-agent", fx.checkout)
	closeTabAndWait(t, fx.svc, fx.dispatcher, &leapmuxv1.CloseTabRequest{Tab: agentTabIdent("listed-agent")})
	registerQuakeShell(t, fx.svc, "checkout-shell", fx.checkout)
	registerQuakeShell(t, fx.svc, "outside-shell", t.TempDir())
	// A held startup entry keeps the reaped shell retiring.
	registry := &fx.svc.TerminalStartup.startupCore
	entry := registry.begin("checkout-shell", func() {})
	require.NotNil(t, entry)
	finish := sync.OnceFunc(func() { registry.finishEntry(entry) })
	t.Cleanup(finish)

	done := fx.remove(t, agentTabIdent("listed-agent"))
	advanceRemovalPolls(t, fx.ctx, fx.clock, fx.trap, done, 1)
	assertNoAnswer(t, done)
	require.DirExists(t, fx.checkout)
	finish()

	fx.assertRemoved(t, advanceRemovalPollsUntilDone(t, fx.ctx, fx.clock, fx.trap, done))
	assert.False(t, fx.svc.QuakeTerminals.Has("checkout-shell"))
	assert.True(t, fx.svc.QuakeTerminals.Has("outside-shell"), "the removal reaps only the shells inside the checkout")
}

func TestReviewedRemovalKeepsAQuakeShellThatALiveTabUses(t *testing.T) {
	t.Parallel()
	fx := setupReviewedRemovalWait(t, "keep-used-quake")
	registerQuakeShell(t, fx.svc, "used-shell", fx.checkout)
	createTerminalForPath(t, fx.svc, "live-terminal", fx.checkout)
	done := fx.remove(t)

	call, response := pollOrAnswer(t, fx.ctx, fx.trap, done)
	require.Nil(t, call)
	require.Equal(t, leapmuxv1.ReviewedWorktreeRemovalOutcome_REVIEWED_WORKTREE_REMOVAL_OUTCOME_REFUSED, response.GetOutcome())
	assert.True(t, fx.svc.QuakeTerminals.Has("used-shell"))
	assert.DirExists(t, fx.checkout)
}

func TestReviewedRemovalWaitsForARunningCancellation(t *testing.T) {
	t.Parallel()
	fx := setupReviewedRemovalWait(t, "wait-cancellation")
	tab := pendingRetirementFile(t, fx.svc, fx.dispatcher, "pending-file", fx.checkout)
	entered := make(chan struct{})
	enter := sync.OnceFunc(func() { close(entered) })
	gate := make(chan struct{})
	release := sync.OnceFunc(func() { close(gate) })
	t.Cleanup(release)
	fx.svc.CancelTabPublication = func(ctx context.Context, _ *leapmuxv1.TabPublication, _ leapmuxv1.TabPublicationCancellationMode) (leapmuxv1.TabPublicationCancellationOutcome, error) {
		enter()
		select {
		case <-gate:
		case <-ctx.Done():
			return leapmuxv1.TabPublicationCancellationOutcome_TAB_PUBLICATION_CANCELLATION_OUTCOME_UNSPECIFIED, ctx.Err()
		}
		return leapmuxv1.TabPublicationCancellationOutcome_TAB_PUBLICATION_CANCELLATION_OUTCOME_ADMITTED, nil
	}
	closing := startClose(t, fx.dispatcher, fx.ctx, &leapmuxv1.CloseTabRequest{Tab: tab})
	awaitSignal(t, entered, "the cancellation did not reach the Hub")

	done := fx.remove(t, tab)
	call := nextRemovalPoll(t, fx.ctx, fx.trap, done)
	assertNoAnswer(t, done)
	release()
	require.Equal(t, teardownConfirmed, closing.wait(t, fx.svc).GetTeardownState())
	releasePoll(fx.ctx, fx.clock, call)

	fx.assertRemoved(t, advanceRemovalPollsUntilDone(t, fx.ctx, fx.clock, fx.trap, done))
}

func TestReviewedRemovalRefusesWhenItCannotReadTheLiveTabs(t *testing.T) {
	t.Parallel()
	var failLiveTabs atomic.Bool
	fx := setupReviewedRemovalWait(t, "wait-read-error", withQueryRewrite(func(query string) string {
		if failLiveTabs.Load() && strings.Contains(query, "-- name: ListLiveTabWorkingDirs ") {
			return "SELECT * FROM no_such_table"
		}
		return query
	}))
	createTerminalForPath(t, fx.svc, "listed-terminal", fx.checkout)
	failLiveTabs.Store(true)

	response := <-fx.remove(t, terminalTabIdent("listed-terminal"))

	require.Equal(t, leapmuxv1.ReviewedWorktreeRemovalOutcome_REVIEWED_WORKTREE_REMOVAL_OUTCOME_REFUSED, response.GetOutcome(), response)
	assert.Contains(t, response.GetErrorHint(), "no_such_table")
	assert.DirExists(t, fx.checkout)
	assert.True(t, localBranchExists(t, fx.repo, fx.branch))
}

func TestWorktreeRemovalPolicyDeepReviewRegressions(t *testing.T) {
	t.Parallel()

	t.Run("staged removal of sole submodule requires force", func(t *testing.T) {
		t.Parallel()
		svc, _, _ := setupTestService(t)
		ctx := t.Context()
		repo := initRepo(t)
		addLocalSubmoduleForTest(t, repo, "vendor/lib")
		checkout := createWorktreeForTest(t, svc, repo, "rm-cached-sub")
		run(t, checkout.WorkingDir, "git", "rm", "--cached", "vendor/lib")

		caller := channel.LocalAgentCaller(svc.RegisteredBy())
		review, err := svc.inspectReviewedBranchDeletion(ctx, caller, checkout.WorkingDir, nil)
		require.NoError(t, err)
		assert.Empty(t, review.GetWorktreeRemovalVerdict().GetBlockedReason())
		assert.NotEmpty(t, review.GetWorktreeRemovalVerdict().GetForceRequired().GetReasons())
		assert.True(t, review.GetGitState().GetHasUncommittedChanges())

		refused := svc.removeReviewedWorktree(ctx, caller, &leapmuxv1.RemoveReviewedWorktreeRequest{
			Path: review.GetWorktreePath(), RemovalSelectionId: review.GetRemovalSelectionId(), Force: false,
		}, review.GetWorktreePath())
		assert.Equal(t, leapmuxv1.ReviewedWorktreeRemovalOutcome_REVIEWED_WORKTREE_REMOVAL_OUTCOME_REFUSED, refused.GetOutcome())
		assert.DirExists(t, checkout.WorkingDir)

		review2, err := svc.inspectReviewedBranchDeletion(ctx, caller, checkout.WorkingDir, nil)
		require.NoError(t, err)
		confirmed := svc.removeReviewedWorktree(ctx, caller, &leapmuxv1.RemoveReviewedWorktreeRequest{
			Path: review2.GetWorktreePath(), RemovalSelectionId: review2.GetRemovalSelectionId(), Force: true,
		}, review2.GetWorktreePath())
		assert.Equal(t, leapmuxv1.ReviewedWorktreeRemovalOutcome_REVIEWED_WORKTREE_REMOVAL_OUTCOME_CONFIRMED, confirmed.GetOutcome(), confirmed)
		assert.NoDirExists(t, checkout.WorkingDir)
	})

	t.Run("deleted uninitialized submodule stub dir requires force", func(t *testing.T) {
		t.Parallel()
		svc, _, _ := setupTestService(t)
		ctx := t.Context()
		repo := initRepo(t)
		addLocalSubmoduleForTest(t, repo, "vendor/lib")
		checkout := createWorktreeForTest(t, svc, repo, "missing-sub-stub")
		require.NoError(t, os.Remove(filepath.Join(checkout.WorkingDir, "vendor/lib")))

		caller := channel.LocalAgentCaller(svc.RegisteredBy())
		review, err := svc.inspectReviewedBranchDeletion(ctx, caller, checkout.WorkingDir, nil)
		require.NoError(t, err)
		assert.Empty(t, review.GetWorktreeRemovalVerdict().GetBlockedReason())
		assert.NotEmpty(t, review.GetWorktreeRemovalVerdict().GetForceRequired().GetReasons())

		refused := svc.removeReviewedWorktree(ctx, caller, &leapmuxv1.RemoveReviewedWorktreeRequest{
			Path: review.GetWorktreePath(), RemovalSelectionId: review.GetRemovalSelectionId(), Force: false,
		}, review.GetWorktreePath())
		assert.Equal(t, leapmuxv1.ReviewedWorktreeRemovalOutcome_REVIEWED_WORKTREE_REMOVAL_OUTCOME_REFUSED, refused.GetOutcome())

		review2, err := svc.inspectReviewedBranchDeletion(ctx, caller, checkout.WorkingDir, nil)
		require.NoError(t, err)
		confirmed := svc.removeReviewedWorktree(ctx, caller, &leapmuxv1.RemoveReviewedWorktreeRequest{
			Path: review2.GetWorktreePath(), RemovalSelectionId: review2.GetRemovalSelectionId(), Force: true,
		}, review2.GetWorktreePath())
		assert.Equal(t, leapmuxv1.ReviewedWorktreeRemovalOutcome_REVIEWED_WORKTREE_REMOVAL_OUTCOME_CONFIRMED, confirmed.GetOutcome(), confirmed)
		assert.NoDirExists(t, checkout.WorkingDir)
	})

	t.Run("nested bare repo containing a protected tracked worktree stays hard-blocked under force", func(t *testing.T) {
		t.Parallel()
		svc, _, _ := setupTestService(t)
		ctx := t.Context()
		outerRepo, innerRepo := initRepo(t), initRepo(t)
		outer := createWorktreeForTest(t, svc, outerRepo, "outer-bare-nest")

		nestedBare := filepath.Join(outer.WorkingDir, "nested.git")
		require.NoError(t, os.MkdirAll(nestedBare, 0o700))
		initBareRepo(t, nestedBare)
		// Place a LeapMux-tracked linked worktree inside the nested bare repo tree.
		protectedInner := filepath.Join(nestedBare, "sub", "tracked-wt")
		plan, err := svc.validateCreateWorktree(ctx, createWorktreeValidation{
			workingDir: innerRepo, branch: "inner-inside-bare", explicitPath: protectedInner,
		})
		require.NoError(t, err)
		_, err = svc.executeCreateWorktree(ctx, plan)
		require.NoError(t, err)

		caller := channel.LocalAgentCaller(svc.RegisteredBy())
		review, err := svc.inspectReviewedBranchDeletion(ctx, caller, outer.WorkingDir, nil)
		require.NoError(t, err)
		assert.Contains(t, review.GetWorktreeRemovalVerdict().GetBlockedReason(), "contains another worktree")
		assert.Empty(t, review.GetWorktreeRemovalVerdict().GetForceRequired().GetReasons())
		assert.Empty(t, review.GetRemovalSelectionId())
	})

	t.Run("untracked nested linked worktree created outside LeapMux stays hard-blocked under force", func(t *testing.T) {
		t.Parallel()
		svc, _, _ := setupTestService(t)
		ctx := t.Context()
		repo := initRepo(t)
		outer := createWorktreeForTest(t, svc, repo, "outer-untracked-nest")
		innerDir := filepath.Join(outer.WorkingDir, "nested-git-wt")
		run(t, repo, "git", "worktree", "add", "-b", "nested-git-wt", innerDir)
		run(t, repo, "git", "worktree", "lock", innerDir)

		caller := channel.LocalAgentCaller(svc.RegisteredBy())
		review, err := svc.inspectReviewedBranchDeletion(ctx, caller, outer.WorkingDir, nil)
		require.NoError(t, err)
		assert.Contains(t, review.GetWorktreeRemovalVerdict().GetBlockedReason(), "contains another worktree")
		assert.Empty(t, review.GetRemovalSelectionId())
	})

	t.Run("locked dirty worktree preserves real GitState and LAST_REVIEW_REQUIRED across inspect surfaces", func(t *testing.T) {
		t.Parallel()
		svc, d, _ := setupTestService(t)
		ctx := t.Context()
		repo := initRepo(t)
		checkout := createWorktreeForTest(t, svc, repo, "locked-dirty")
		require.NoError(t, os.WriteFile(filepath.Join(checkout.WorkingDir, "dirty.txt"), []byte("uncommitted\n"), 0o600))
		run(t, repo, "git", "worktree", "lock", "--reason", "release freeze", checkout.WorkingDir)
		tabID := "agent-locked-dirty"
		createAgentForPath(t, svc, tabID, checkout.WorkingDir)
		svc.registerTabForWorktree(checkout.WorktreeID, leapmuxv1.TabType_TAB_TYPE_AGENT, tabID)

		caller := channel.LocalAgentCaller(svc.RegisteredBy())
		brResp, err := svc.inspectReviewedBranchDeletion(ctx, caller, checkout.WorkingDir, nil)
		require.NoError(t, err)
		assert.Contains(t, brResp.GetWorktreeRemovalVerdict().GetBlockedReason(), "locked")
		assert.Empty(t, brResp.GetRemovalSelectionId())
		assert.True(t, brResp.GetGitState().GetHasUncommittedChanges())
		assert.Equal(t, int32(1), brResp.GetGitState().GetDiffUntracked())

		lastResp, err := svc.inspectLastTabClose(ctx, leapmuxv1.TabType_TAB_TYPE_AGENT, tabID, "")
		require.NoError(t, err)
		assert.True(t, lastResp.GetShouldPrompt())
		assert.Contains(t, lastResp.GetWorktreeRemovalVerdict().GetBlockedReason(), "locked")
		assert.True(t, lastResp.GetGitState().GetHasUncommittedChanges())

		tabsResp := inspectTabsCloseViaRPC(t, d, []*leapmuxv1.TabIdent{agentTabIdent(tabID)})
		require.Len(t, tabsResp.GetCheckouts(), 1)
		row := tabsResp.GetCheckouts()[0]
		assert.Equal(t, leapmuxv1.TabCloseCheckoutDisposition_TAB_CLOSE_CHECKOUT_DISPOSITION_LAST_REVIEW_REQUIRED, row.GetDisposition())
		assert.Contains(t, row.GetWorktreeRemovalVerdict().GetBlockedReason(), "locked")
		assert.Empty(t, row.GetRemovalSelectionId())
		assert.True(t, row.GetGitState().GetHasUncommittedChanges())
	})

	t.Run("non-worktree checkout with initialized submodule is UNVERIFIED in InspectTabsClose", func(t *testing.T) {
		t.Parallel()
		svc, d, _ := setupTestService(t)
		repo := initRepo(t)
		addLocalSubmoduleForTest(t, repo, "vendor/lib")
		tabID := "agent-main-sub"
		createAgentForPath(t, svc, tabID, repo)

		resp := inspectTabsCloseViaRPC(t, d, []*leapmuxv1.TabIdent{agentTabIdent(tabID)})
		require.Len(t, resp.GetCheckouts(), 1)
		assert.Equal(t, leapmuxv1.TabCloseCheckoutDisposition_TAB_CLOSE_CHECKOUT_DISPOSITION_UNVERIFIED, resp.GetCheckouts()[0].GetDisposition())
		assert.Contains(t, resp.GetCheckouts()[0].GetErrorHint(), `initialized submodule "vendor/lib"`)
	})

	t.Run("InspectTabsClose sets item ShouldPrompt when worktree has force reasons", func(t *testing.T) {
		t.Parallel()
		svc, d, _ := setupTestService(t)
		repo := initRepo(t)
		addLocalSubmoduleForTest(t, repo, "vendor/lib")
		checkout := createWorktreeForTest(t, svc, repo, "prompt-submod")
		testutil.CheckoutLocalSubmodule(t, checkout.WorkingDir, "vendor/lib")
		tabID := "agent-prompt-submod"
		createAgentForPath(t, svc, tabID, checkout.WorkingDir)
		svc.registerTabForWorktree(checkout.WorktreeID, leapmuxv1.TabType_TAB_TYPE_AGENT, tabID)

		resp := inspectTabsCloseViaRPC(t, d, []*leapmuxv1.TabIdent{agentTabIdent(tabID)})
		require.Len(t, resp.GetItems(), 1)
		assert.True(t, resp.GetItems()[0].GetShouldPrompt())
		require.Len(t, resp.GetCheckouts(), 1)
		assert.NotEmpty(t, resp.GetCheckouts()[0].GetWorktreeRemovalVerdict().GetForceRequired().GetReasons())
	})

	t.Run("unborn HEAD worktree sums staged and unstaged diff stats", func(t *testing.T) {
		t.Parallel()
		svc, _, _ := setupTestService(t)
		ctx := t.Context()
		repo := initRepo(t)
		wtDir := filepath.Join(t.TempDir(), "orphan-wt")
		run(t, repo, "git", "worktree", "add", "--orphan", "-b", "orphan-wt", wtDir)
		require.NoError(t, os.WriteFile(filepath.Join(wtDir, "a.txt"), []byte("line1\nline2\n"), 0o600))
		run(t, wtDir, "git", "add", "a.txt")
		// Modify after staging so both cached and working-tree diffs are non-zero.
		require.NoError(t, os.WriteFile(filepath.Join(wtDir, "a.txt"), []byte("line1\nline2\nline3\n"), 0o600))
		require.NoError(t, os.WriteFile(filepath.Join(wtDir, "untracked.txt"), []byte("u\n"), 0o600))

		caller := channel.LocalAgentCaller(svc.RegisteredBy())
		review, err := svc.inspectReviewedBranchDeletion(ctx, caller, wtDir, nil)
		require.NoError(t, err)
		assert.True(t, review.GetGitState().GetHasUncommittedChanges())
		assert.Equal(t, int32(3), review.GetGitState().GetDiffAdded())
		assert.Equal(t, int32(1), review.GetGitState().GetDiffUntracked())
	})

	t.Run("InspectWorktreeRemoval with Force=true accepts reviewed force reasons and rejects escalation", func(t *testing.T) {
		t.Parallel()
		svc, d, _ := setupTestService(t)
		ctx := t.Context()
		repo := initRepo(t)
		checkout := createWorktreeForTest(t, svc, repo, "confirm-force")
		require.NoError(t, os.WriteFile(filepath.Join(checkout.WorkingDir, "dirty.txt"), []byte("dirty\n"), 0o600))

		owner := svc.RegisteredBy()
		caller := channel.LocalAgentCaller(owner)
		review, err := svc.inspectReviewedBranchDeletion(ctx, caller, checkout.WorkingDir, nil)
		require.NoError(t, err)
		token := review.GetRemovalSelectionId()
		require.NotEmpty(t, token)
		require.NotEmpty(t, review.GetWorktreeRemovalVerdict().GetForceRequired().GetReasons())

		check := func(force bool) *leapmuxv1.InspectWorktreeRemovalResponse {
			payload, mErr := proto.Marshal(&leapmuxv1.InspectWorktreeRemovalRequest{
				Path: checkout.WorkingDir, RemovalSelectionId: token, Force: force,
			})
			require.NoError(t, mErr)
			w := newTestWriter()
			dispatchTestRequest(d, ctx, caller, &leapmuxv1.InnerRpcRequest{
				Method: leapmuxv1connect.WorkerGitServiceInspectWorktreeRemovalProcedure, Payload: payload,
			}, w)
			require.Empty(t, w.errors)
			var out leapmuxv1.InspectWorktreeRemovalResponse
			require.NoError(t, proto.Unmarshal(w.responses[0].GetPayload(), &out))
			return &out
		}

		// Without force, confirmation refuses.
		assert.NotEmpty(t, check(false).GetBlockedReason())
		// With force, reviewed force reason is accepted.
		assert.Empty(t, check(true).GetBlockedReason())

		// Adding a new unreviewed force reason (nested bare repo) escalates and refuses even with Force=true.
		nested := filepath.Join(checkout.WorkingDir, "extra.git")
		require.NoError(t, os.MkdirAll(nested, 0o700))
		initBareRepo(t, nested)
		assert.NotEmpty(t, check(true).GetBlockedReason())
	})
}

func TestReviewedRemovalKeepsReplacementShell(t *testing.T) {
	t.Parallel()
	fx := setupReviewedRemovalWait(t, "waiting")
	createTerminalForPath(t, fx.svc, "closing", fx.checkout)
	done := fx.remove(t, terminalTabIdent("closing"))
	poll := nextRemovalPoll(t, fx.ctx, fx.trap, done)
	run(t, fx.repo, "git", "worktree", "move", fx.checkout, filepath.Join(t.TempDir(), "moved"))
	run(t, fx.repo, "git", "worktree", "add", "-b", "replacement", fx.checkout)
	closeTabAndWait(t, fx.svc, fx.dispatcher, &leapmuxv1.CloseTabRequest{Tab: terminalTabIdent("closing")})
	registerQuakeShell(t, fx.svc, "new-shell", fx.checkout)
	releasePoll(fx.ctx, fx.clock, poll)
	response := advanceRemovalPollsUntilDone(t, fx.ctx, fx.clock, fx.trap, done)
	require.Equal(t, leapmuxv1.ReviewedWorktreeRemovalOutcome_REVIEWED_WORKTREE_REMOVAL_OUTCOME_REFUSED, response.GetOutcome())
	require.DirExists(t, fx.checkout)
	require.True(t, fx.svc.QuakeTerminals.Has("new-shell"))
}

type pausedShellInventory struct {
	db.DBTX
	once            sync.Once
	entered, resume chan struct{}
}

func (p *pausedShellInventory) QueryContext(ctx context.Context, q string, args ...any) (*sql.Rows, error) {
	if strings.Contains(q, "ListTrackedWorktreePaths") {
		p.once.Do(func() {
			close(p.entered)
			select {
			case <-p.resume:
			case <-ctx.Done():
			}
		})
	}
	return p.DBTX.QueryContext(ctx, q, args...)
}

func TestReviewedRemovalSerializesShellUse(t *testing.T) {
	t.Parallel()
	for _, phase := range []string{"archived", "activated", "admitted", "concurrent"} {
		t.Run(phase, func(t *testing.T) {
			t.Parallel()
			fx := setupReviewedRemovalWait(t, "usage")
			svc := fx.svc
			archive := func(state leapmuxv1.WorkspaceArchiveState) {
				_, err := svc.ApplyTabArchiveState(fx.ctx, state, svc.RegisteredBy(), []*leapmuxv1.TabIdent{agentTabIdent("user")})
				require.NoError(t, err)
			}
			if phase != "concurrent" {
				createAgentForPath(t, svc, "user", fx.checkout)
				if phase != "admitted" {
					archive(leapmuxv1.WorkspaceArchiveState_WORKSPACE_ARCHIVE_STATE_ARCHIVED)
				}
			}
			registerQuakeShell(t, svc, "shell", fx.checkout)
			registerQuakeShell(t, svc, "other", t.TempDir())
			pause := &pausedShellInventory{DBTX: svc.DB, entered: make(chan struct{}), resume: make(chan struct{})}
			resume := sync.OnceFunc(func() { close(pause.resume) })
			defer resume()
			svc.Queries = db.New(pause)
			done := fx.remove(t)
			testutil.Receive(t, pause.entered, "inventory after the unused shell query")
			if phase == "activated" {
				archive(leapmuxv1.WorkspaceArchiveState_WORKSPACE_ARCHIVE_STATE_ACTIVE)
			}
			if phase == "concurrent" {
				entered := make(chan struct{})
				svc.worktreeLifecycle.beforeAdmissionFn = func() { close(entered) }
				admitted := make(chan error, 1)
				go func() {
					unlock, err := svc.worktreeLifecycle.admit(fx.checkout)
					if err == nil {
						defer unlock()
						err = svc.Queries.CreateAgent(fx.ctx, db.CreateAgentParams{ID: "user", WorkingDir: fx.checkout, AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE})
					}
					admitted <- err
				}()
				testutil.Receive(t, entered, "admission started")
				unlocked := svc.worktreeLifecycle.tryReadLock(fx.checkout)
				assert.False(t, unlocked)
				if !unlocked {
					resume()
				}
				require.NoError(t, testutil.Receive(t, admitted, "admission finished"))
			}
			resume()
			result := advanceRemovalPollsUntilDone(t, fx.ctx, fx.clock, fx.trap, done)
			require.Equal(t, leapmuxv1.ReviewedWorktreeRemovalOutcome_REVIEWED_WORKTREE_REMOVAL_OUTCOME_REFUSED, result.GetOutcome(), result)
			assert.DirExists(t, fx.checkout)
			if phase != "concurrent" {
				assert.True(t, svc.QuakeTerminals.Has("shell"))
			}
		})
	}
}

func TestReviewedRemovalDoesNotEnroll(t *testing.T) {
	t.Parallel()
	svc, dispatcher, _ := setupTestService(t)
	repo := initRepo(t)
	path := addLinkedWorktree(t, repo, "topic")
	info, err := queryGitPathInfo(t.Context(), path)
	require.NoError(t, err)
	wt := db.Worktree{RepoRoot: repo, WorktreePath: info.TopLevel, BranchName: info.BranchName}
	owner := svc.RegisteredBy()
	ctx := t.Context()
	readOnly := channel.NewCaller(owner, authscope.MustNew(leapmuxv1.Scope_SCOPE_GIT_READ))
	denied, err := svc.inspectReviewedBranchDeletion(ctx, readOnly, wt.WorktreePath, nil)
	require.NoError(t, err)
	require.Empty(t, denied.RemovalSelectionId)
	caller := channel.LocalAgentCaller(owner)
	review, err := svc.inspectReviewedBranchDeletion(ctx, caller, wt.WorktreePath, nil)
	require.NoError(t, err)
	require.NotEmpty(t, review.RemovalSelectionId)
	_, err = svc.prepareReviewedPush(ctx, owner, wt.WorktreePath, info)
	require.Error(t, err)
	_, err = svc.reviewPushTarget(ctx, owner, wt.WorktreePath, info)
	require.Error(t, err)
	require.NoDirExists(t, filepath.Join(info.GitDir, "leapmux"))
	run(t, wt.RepoRoot, "git", "worktree", "remove", wt.WorktreePath)
	run(t, wt.RepoRoot, "git", "worktree", "add", wt.WorktreePath, wt.BranchName)
	preflight := newTestWriter()
	dispatch(dispatcher, leapmuxv1connect.WorkerGitServiceInspectWorktreeRemovalProcedure, &leapmuxv1.InspectWorktreeRemovalRequest{Path: path, RemovalSelectionId: review.RemovalSelectionId, Force: true}, preflight)
	requireNoRejection(t, preflight)
	var check leapmuxv1.InspectWorktreeRemovalResponse
	require.NoError(t, proto.Unmarshal(preflight.responsesSnapshot()[0].GetPayload(), &check))
	require.NotEmpty(t, check.BlockedReason)
	result := svc.removeReviewedWorktree(ctx, caller, &leapmuxv1.RemoveReviewedWorktreeRequest{Path: wt.WorktreePath, RemovalSelectionId: review.RemovalSelectionId, Force: true}, wt.WorktreePath)
	require.Equal(t, leapmuxv1.ReviewedWorktreeRemovalOutcome_REVIEWED_WORKTREE_REMOVAL_OUTCOME_REFUSED, result.GetOutcome())
	require.DirExists(t, wt.WorktreePath)
	require.True(t, localBranchExists(t, wt.RepoRoot, wt.BranchName))
	require.NoDirExists(t, filepath.Join(info.GitDir, "leapmux"))
}

func TestReviewedRemovalRefusesReplacementDuringConsumption(t *testing.T) {
	t.Parallel()
	fx := setupReviewedRemovalWait(t, "consuming")
	fx.svc.GitRepos.Stop()
	stop := fx.clock.Trap().TimerStop()
	defer stop.Close()
	done := fx.remove(t)
	call := stop.MustWait(fx.ctx)
	original := filepath.Join(t.TempDir(), "original")
	err := replaceLaunchDirectory(fx.checkout, original)
	call.MustRelease(fx.ctx)
	require.NoError(t, err)
	fx.assertRefused(t, testutil.Receive(t, done, "removal result"), "review the worktree again before deleting it")
	require.FileExists(t, filepath.Join(original, ".git"))
}
