package service

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/authscope"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/channel"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/leapmux/leapmux/internal/worker/gitutil"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"
)

func TestReviewedWorktreeRemovalKeepsObservedNewFilesAndKeepsTheBranch(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	repo := initRepo(t)
	worktree := createWorktreeForTest(t, svc, repo, "reviewed-removal")
	ctx := t.Context()
	info, err := queryGitPathInfo(ctx, worktree.WorkingDir)
	require.NoError(t, err)
	require.NoError(t, svc.verifyReviewedRemovalEligibility(ctx, info, true))
	owner := svc.RegisteredBy()
	caller := channel.LocalAgentCaller(owner)
	selection := storeWorktreeRemovalTestSelection(t, svc, owner, info)

	sentinel := filepath.Join(worktree.WorkingDir, "my-untracked-file")
	require.NoError(t, os.WriteFile(sentinel, []byte("keep me"), 0o600))
	request := &leapmuxv1.RemoveGitWorktreeRequest{Path: worktree.WorkingDir, RemovalSelectionId: selection}
	result := svc.removeReviewedWorktree(ctx, caller, request, worktree.WorkingDir)
	require.Equal(t, leapmuxv1.ReviewedWorktreeRemovalOutcome_REVIEWED_WORKTREE_REMOVAL_OUTCOME_REFUSED, result.GetReviewedOutcome())
	contents, err := os.ReadFile(sentinel)
	require.NoError(t, err)
	require.Equal(t, "keep me", string(contents))
	require.NoError(t, os.Remove(sentinel))

	selection = storeWorktreeRemovalTestSelection(t, svc, owner, info)
	request.RemovalSelectionId = selection
	result = svc.removeReviewedWorktree(ctx, caller, request, worktree.WorkingDir)
	require.Equal(t, leapmuxv1.ReviewedWorktreeRemovalOutcome_REVIEWED_WORKTREE_REMOVAL_OUTCOME_CONFIRMED, result.GetReviewedOutcome(), result)
	require.NoDirExists(t, worktree.WorkingDir)
	require.NoError(t, gitutil.Run(ctx, repo, "show-ref", "--verify", "refs/heads/reviewed-removal"))
	result = svc.removeReviewedWorktree(ctx, caller, request, worktree.WorkingDir)
	require.Equal(t, leapmuxv1.ReviewedWorktreeRemovalOutcome_REVIEWED_WORKTREE_REMOVAL_OUTCOME_REFUSED, result.GetReviewedOutcome())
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
	live, err := svc.countLiveTabsInWorktree(ctx, worktree.WorkingDir)
	require.NoError(t, err)
	require.Zero(t, live, "the terminal remains a reference after it leaves the live directory view")

	request := &leapmuxv1.RemoveGitWorktreeRequest{Path: worktree.WorkingDir, RemovalSelectionId: selection}
	caller := channel.LocalAgentCaller(owner)
	result := svc.removeReviewedWorktree(ctx, caller, request, worktree.WorkingDir)
	require.Equal(t, leapmuxv1.ReviewedWorktreeRemovalOutcome_REVIEWED_WORKTREE_REMOVAL_OUTCOME_REFUSED, result.GetReviewedOutcome())
	require.Contains(t, result.GetReviewedErrorHint(), "still stopping")
	require.DirExists(t, worktree.WorkingDir)

	_, err = svc.Queries.FinishTabTeardown(ctx, db.FinishTabTeardownParams(params))
	require.NoError(t, err)
	selection = storeWorktreeRemovalTestSelection(t, svc, owner, info)
	request.RemovalSelectionId = selection
	result = svc.removeReviewedWorktree(ctx, caller, request, worktree.WorkingDir)
	require.Equal(t, leapmuxv1.ReviewedWorktreeRemovalOutcome_REVIEWED_WORKTREE_REMOVAL_OUTCOME_CONFIRMED, result.GetReviewedOutcome(), result)
	require.NoDirExists(t, worktree.WorkingDir)
}

func TestReviewedWorktreeDeletionReportsDirtyCheckoutWithoutPreparingRemoval(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	repo := initRepo(t)
	worktree := createWorktreeForTest(t, svc, repo, "dirty-for-review")
	file := filepath.Join(worktree.WorkingDir, "untracked.txt")
	require.NoError(t, os.WriteFile(file, []byte("keep me\n"), 0o600))
	require.NoError(t, gitutil.Run(t.Context(), worktree.WorkingDir, "config", "status.showUntrackedFiles", "no"))
	caller := channel.LocalAgentCaller(svc.RegisteredBy())
	response, err := svc.inspectReviewedBranchDeletion(t.Context(), caller, worktree.WorkingDir)
	require.NoError(t, err)
	require.Equal(t, "dirty-for-review", response.GetBranchName())
	require.True(t, response.GetGitState().GetHasUncommittedChanges())
	require.Equal(t, int32(1), response.GetGitState().GetDiffUntracked())
	require.Contains(t, response.GetWorktreeRemovalBlockedReason(), "uncommitted changes")
	require.Empty(t, response.GetRemovalSelectionId())
	require.FileExists(t, file)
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
			removed := make(chan *leapmuxv1.RemoveGitWorktreeResponse, 1)
			remove := func() {
				request := &leapmuxv1.RemoveGitWorktreeRequest{Path: outer.WorkingDir, RemovalSelectionId: token}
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
				svc.reviewedWorktreeRemoveRun = func(ctx context.Context, repo gitutil.Repository, path string) error {
					hold()
					return repo.Run(ctx, "worktree", "remove", path)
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
				require.Equal(t, leapmuxv1.ReviewedWorktreeRemovalOutcome_REVIEWED_WORKTREE_REMOVAL_OUTCOME_CONFIRMED, result.GetReviewedOutcome(), result)
				recovery := receiveWorktreeTestResult(t, ctx, recovered)
				require.ErrorContains(t, recovery.err, "ancestor of the planned worktree changed")
				require.False(t, recovery.recovered)
				require.NoDirExists(t, outer.WorkingDir)
				require.NoDirExists(t, destination)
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
				require.Equal(t, leapmuxv1.ReviewedWorktreeRemovalOutcome_REVIEWED_WORKTREE_REMOVAL_OUTCOME_REFUSED, result.GetReviewedOutcome(), result)
				require.FileExists(t, filepath.Join(destination, ".git"))
			}
			require.NoError(t, gitutil.Run(ctx, outerRepo, "show-ref", "--verify", "refs/heads/outer"))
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
	request := &leapmuxv1.RemoveGitWorktreeRequest{Path: original.WorkingDir, RemovalSelectionId: selection}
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
	removed := make(chan *leapmuxv1.RemoveGitWorktreeResponse, 1)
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
	require.Equal(t, leapmuxv1.ReviewedWorktreeRemovalOutcome_REVIEWED_WORKTREE_REMOVAL_OUTCOME_CONFIRMED, result.GetReviewedOutcome(), result)
	require.Empty(t, result.GetCleanupWarning())
	recreated := receiveWorktreeTestResult(t, ctx, created)
	require.NoError(t, recreated.err)
	require.NotEqual(t, oldTracking.ID, recreated.state.WorktreeID)
	tracking, err := svc.Queries.GetWorktreeByPath(ctx, original.WorkingDir)
	require.NoError(t, err)
	require.Equal(t, recreated.state.WorktreeID, tracking.ID)
	require.Equal(t, "replacement", tracking.BranchName)
	require.NoError(t, gitutil.Run(ctx, repo, "show-ref", "--verify", "refs/heads/original"))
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
	svc.reviewedWorktreeRemoveRun = func(ctx context.Context, repo gitutil.Repository, path string) error {
		close(entered)
		select {
		case <-release:
		case <-ctx.Done():
			return ctx.Err()
		}
		return repo.Run(ctx, "worktree", "remove", path)
	}
	removed := make(chan *leapmuxv1.RemoveGitWorktreeResponse, 1)
	go func() {
		removed <- svc.removeReviewedWorktree(ctx, channel.LocalAgentCaller(owner), &leapmuxv1.RemoveGitWorktreeRequest{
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
	require.Equal(t, leapmuxv1.ReviewedWorktreeRemovalOutcome_REVIEWED_WORKTREE_REMOVAL_OUTCOME_CONFIRMED, result.GetReviewedOutcome(), result)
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
	review, err := svc.inspectReviewedBranchDeletion(ctx, caller, checkout.WorkingDir)
	require.NoError(t, err)
	require.Empty(t, review.GetRemovalSelectionId())
	require.NotEmpty(t, review.GetWorktreeRemovalBlockedReason())
	request := &leapmuxv1.RemoveGitWorktreeRequest{Path: checkout.WorkingDir, RemovalSelectionId: token}
	result := svc.removeReviewedWorktree(ctx, caller, request, checkout.WorkingDir)
	require.Equal(t, leapmuxv1.ReviewedWorktreeRemovalOutcome_REVIEWED_WORKTREE_REMOVAL_OUTCOME_REFUSED, result.GetReviewedOutcome())
	require.FileExists(t, file)
	require.NoFileExists(t, marker)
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
	review, err := svc.inspectReviewedBranchDeletion(ctx, caller, worktree.WorkingDir)
	require.NoError(t, err)
	require.Empty(t, review.GetRemovalSelectionId())
	require.Contains(t, review.GetWorktreeRemovalBlockedReason(), "executable Git filters")
	result := svc.removeReviewedWorktree(ctx, caller, &leapmuxv1.RemoveGitWorktreeRequest{
		Path: worktree.WorkingDir, RemovalSelectionId: selection,
	}, worktree.WorkingDir)
	require.Equal(t, leapmuxv1.ReviewedWorktreeRemovalOutcome_REVIEWED_WORKTREE_REMOVAL_OUTCOME_REFUSED, result.GetReviewedOutcome())
	require.Contains(t, result.GetReviewedErrorHint(), "executable Git filters")
	require.NoFileExists(t, marker)
	require.FileExists(t, file)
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
	return svc.storeRemovalSelection(selection)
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
			svc.reviewedWorktreeRemoveRun = func(ctx context.Context, repository gitutil.Repository, path string) error {
				calls++
				if nativeRemoves {
					if err := repository.Run(ctx, "worktree", "remove", path); err != nil {
						return err
					}
				}
				return errors.New(strings.Repeat("a", maxDegradedHintDetail-2) + "é and omitted details")
			}
			remove := func() *leapmuxv1.RemoveGitWorktreeResponse {
				w := newTestWriter()
				dispatch(dispatcher, leapmuxv1connect.WorkerGitServiceRemoveGitWorktreeProcedure,
					&leapmuxv1.RemoveGitWorktreeRequest{
						Path: inspected.GetWorktreePath(), RemovalSelectionId: inspected.GetRemovalSelectionId(),
					}, w)
				require.Empty(t, w.errors)
				require.Len(t, w.responses, 1)
				var response leapmuxv1.RemoveGitWorktreeResponse
				require.NoError(t, proto.Unmarshal(w.responses[0].GetPayload(), &response))
				return &response
			}
			result := remove()
			require.Equal(t, leapmuxv1.ReviewedWorktreeRemovalOutcome_REVIEWED_WORKTREE_REMOVAL_OUTCOME_UNCERTAIN, result.GetReviewedOutcome())
			require.True(t, utf8.ValidString(result.GetReviewedErrorHint()))
			require.True(t, strings.HasSuffix(result.GetReviewedErrorHint(), "…"))
			require.LessOrEqual(t, len(result.GetReviewedErrorHint()), maxDegradedHintDetail)
			if nativeRemoves {
				require.NoDirExists(t, worktree)
			} else {
				require.DirExists(t, worktree)
			}
			require.NoError(t, gitutil.Run(t.Context(), repo, "show-ref", "--verify", "refs/heads/uncertain-checkout"))
			require.Equal(t, leapmuxv1.ReviewedWorktreeRemovalOutcome_REVIEWED_WORKTREE_REMOVAL_OUTCOME_REFUSED, remove().GetReviewedOutcome())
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
			require.Contains(t, review.GetWorktreeRemovalBlockedReason(), "Git write access")

			full := channel.LocalAgentCaller(owner)
			read = dispatchFor(full, leapmuxv1connect.WorkerGitServiceInspectBranchDeletionProcedure, inspect)
			require.Empty(t, read.errors)
			require.Len(t, read.responses, 1)
			review.Reset()
			require.NoError(t, proto.Unmarshal(read.responses[0].GetPayload(), &review))
			token, path := review.GetRemovalSelectionId(), review.GetWorktreePath()
			require.NotEmpty(t, token)
			confirm := &leapmuxv1.InspectWorktreeRemovalRequest{Path: path, RemovalSelectionId: token}
			remove := &leapmuxv1.RemoveGitWorktreeRequest{Path: path, RemovalSelectionId: token}
			for _, operation := range []struct {
				method  string
				request proto.Message
			}{
				{leapmuxv1connect.WorkerGitServiceInspectWorktreeRemovalProcedure, confirm},
				{leapmuxv1connect.WorkerGitServiceRemoveGitWorktreeProcedure, remove},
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
				file := strings.SplitN(tracked, "\n", 2)[0]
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
			result := dispatchFor(full, leapmuxv1connect.WorkerGitServiceRemoveGitWorktreeProcedure, remove)
			require.Empty(t, result.errors)
			require.Len(t, result.responses, 1)
			var removed leapmuxv1.RemoveGitWorktreeResponse
			require.NoError(t, proto.Unmarshal(result.responses[0].GetPayload(), &removed))
			require.Equal(t, leapmuxv1.ReviewedWorktreeRemovalOutcome_REVIEWED_WORKTREE_REMOVAL_OUTCOME_REFUSED, removed.GetReviewedOutcome())
			require.DirExists(t, path)
			require.NoError(t, gitutil.Run(ctx, repo, "show-ref", "--verify", "refs/heads/reviewed"))
		})
	}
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
	req := &leapmuxv1.RemoveGitWorktreeRequest{Path: checkout.WorkingDir,
		RemovalSelectionId: storeWorktreeRemovalTestSelection(t, svc, owner, info)}
	const refused = leapmuxv1.ReviewedWorktreeRemovalOutcome_REVIEWED_WORKTREE_REMOVAL_OUTCOME_REFUSED
	const confirmed = leapmuxv1.ReviewedWorktreeRemovalOutcome_REVIEWED_WORKTREE_REMOVAL_OUTCOME_CONFIRMED
	require.Equal(t, refused, otherWorker.removeReviewedWorktree(ctx, caller, req, req.GetPath()).GetReviewedOutcome())
	otherUser := channel.LocalAgentCaller(userid.MustNew("another-owner"))
	require.Equal(t, refused, svc.removeReviewedWorktree(ctx, otherUser, req, req.GetPath()).GetReviewedOutcome())
	require.DirExists(t, checkout.WorkingDir)

	entered, release := make(chan struct{}), make(chan struct{})
	allowRemoval := sync.OnceFunc(func() { close(release) })
	defer allowRemoval()
	var runs atomic.Int64
	svc.reviewedWorktreeRemoveRun = func(ctx context.Context, repo gitutil.Repository, path string) error {
		if runs.Add(1) == 1 {
			close(entered)
		}
		<-release
		return repo.Run(ctx, "worktree", "remove", path)
	}
	results := make(chan leapmuxv1.ReviewedWorktreeRemovalOutcome, 2)
	execute := func() { results <- svc.removeReviewedWorktree(ctx, caller, req, req.GetPath()).GetReviewedOutcome() }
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
	review, err := svc.inspectReviewedBranchDeletion(ctx, caller, worktree.WorkingDir)
	require.NoError(t, err)
	require.Empty(t, review.GetWorktreeRemovalBlockedReason(), "global git-lfs filters must not block worktree inspection")
	require.NotEmpty(t, review.GetRemovalSelectionId())
}
