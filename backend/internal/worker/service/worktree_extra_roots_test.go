package service

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/leapmux/leapmux/internal/worker/agent"

	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	rpc "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/authscope"
	"github.com/leapmux/leapmux/internal/hub/layout"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/channel"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/leapmux/leapmux/util/pathutil"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"
)

func TestAdditionalRootBlocksRemoval(t *testing.T) {
	t.Parallel()
	for _, force := range []bool{false, true} {
		t.Run(map[bool]string{true: "forced", false: "ordinary"}[force], func(t *testing.T) {
			t.Parallel()
			svc, d, w := setupTestService(t)
			repo := testutil.NewGitRepo(t)
			wt := filepath.Join(t.TempDir(), "secondary")
			run(t, repo, "git", "worktree", "add", "-b", "extra", wt)
			createAgentForPath(t, svc, "agent", repo)
			data, err := json.Marshal([]string{pathutil.Canonicalize(wt)})
			require.NoError(t, err)
			n, err := svc.Queries.SetAgentDirectories(t.Context(), db.SetAgentDirectoriesParams{ID: "agent", AdditionalDirs: string(data)})
			require.NoError(t, err)
			require.Equal(t, int64(1), n)
			usage, err := svc.liveWorktreeUsage(t.Context(), wt)
			require.NoError(t, err)
			require.Zero(t, usage.primary, "secondary-only additional-directory agents must not count as primary live tabs in the worktree")
			require.Equal(t, 1, usage.secondaryOnly, "secondary-only additional-directory agent must be reported as secondaryOnly")
			dispatch(d, rpc.WorkerGitServiceRemoveGitWorktreeProcedure, &pb.RemoveGitWorktreeRequest{Path: wt, Force: force}, w)
			require.DirExists(t, wt)
			rej := requireRejection(t, w, codes.FailedPrecondition)
			require.Contains(t, rej.message, secondaryCheckoutBlock)
			require.True(t, localBranchExists(t, repo, "extra"))

			// Even when a primary live tab also occupies wt, the secondary-only
			// additional-directory block still takes precedence.
			createTerminalForPath(t, svc, "term-primary", wt)
			wBoth := newTestWriter()
			dispatch(d, rpc.WorkerGitServiceRemoveGitWorktreeProcedure, &pb.RemoveGitWorktreeRequest{Path: wt, Force: force}, wBoth)
			rejBoth := requireRejection(t, wBoth, codes.FailedPrecondition)
			require.Contains(t, rejBoth.message, secondaryCheckoutBlock)

			// Once the secondary agent closes, removal reports the remaining primary live tab.
			_, err = svc.Queries.CloseAgent(t.Context(), "agent")
			require.NoError(t, err)
			wPrimary := newTestWriter()
			dispatch(d, rpc.WorkerGitServiceRemoveGitWorktreeProcedure, &pb.RemoveGitWorktreeRequest{Path: wt, Force: force}, wPrimary)
			rejPrimary := requireRejection(t, wPrimary, codes.FailedPrecondition)
			require.Contains(t, rejPrimary.message, "1 live tab(s)")
		})
	}
}

func TestAdditionalRootBlocksReviewedRemoval(t *testing.T) {
	t.Parallel()
	fx := setupCloseTabFixture(t, pb.TabType_TAB_TYPE_AGENT, "review-extra")
	svc := fx.svc
	ctx := t.Context()
	caller := browserUserCaller()
	review, err := svc.inspectReviewedBranchDeletion(ctx, caller, fx.wtDir, nil)
	require.NoError(t, err)
	require.NotEmpty(t, review.RemovalSelectionId)
	createAgentForPath(t, svc, "extra", t.TempDir())
	data, err := json.Marshal([]string{pathutil.Canonicalize(fx.wtDir)})
	require.NoError(t, err)
	_, err = svc.Queries.SetAgentDirectories(ctx, db.SetAgentDirectoriesParams{ID: "extra", AdditionalDirs: string(data)})
	require.NoError(t, err)
	blocked, err := svc.inspectReviewedBranchDeletion(ctx, caller, fx.wtDir, nil)
	require.NoError(t, err)
	require.Empty(t, blocked.RemovalSelectionId)
	require.Contains(t, blocked.GetWorktreeRemovalVerdict().GetBlockedReason(), "additional directory")
	w := newTestWriter()
	dispatch(fx.d, rpc.WorkerGitServiceInspectWorktreeRemovalProcedure, &pb.InspectWorktreeRemovalRequest{Path: fx.wtDir, IncludeLiveTabs: true}, w)
	requireNoRejection(t, w)
	var reply pb.InspectWorktreeRemovalResponse
	require.NoError(t, proto.Unmarshal(w.responsesSnapshot()[0].GetPayload(), &reply))
	require.Contains(t, reply.BlockedReason, "additional directory")
	require.Len(t, reply.LiveTabs, 1)
	require.Equal(t, fx.tabID, reply.LiveTabs[0].TabId)
	info, err := queryGitPathInfo(ctx, fx.wtDir)
	require.NoError(t, err)
	for _, force := range []bool{true, false} {
		require.ErrorContains(t, svc.verifyReviewedRemovalEligibility(ctx, info, false, force, nil), "additional directory")
	}
	_, err = svc.Queries.CloseAgent(ctx, fx.tabID)
	require.NoError(t, err)
	result := svc.removeReviewedWorktree(context.Background(), caller, &pb.RemoveReviewedWorktreeRequest{Path: fx.wtDir, RemovalSelectionId: review.RemovalSelectionId, Force: true}, fx.wtDir)
	require.Equal(t, pb.ReviewedWorktreeRemovalOutcome_REVIEWED_WORKTREE_REMOVAL_OUTCOME_REFUSED, result.Outcome)
	require.DirExists(t, fx.wtDir)
	row, err := svc.Queries.GetAgentByID(ctx, "extra")
	require.NoError(t, err)
	require.False(t, row.ClosedAt.Valid)
}

func TestAdditionalRootAdmissionAndRemoval(t *testing.T) {
	t.Parallel()
	for _, removeFirst := range []bool{true, false} {
		t.Run(map[bool]string{true: "removal first", false: "agent first"}[removeFirst], func(t *testing.T) {
			t.Parallel()
			fx := setupCloseTabFixture(t, pb.TabType_TAB_TYPE_AGENT, "secondary-admission")
			svc := fx.svc
			defer drainAllInFlight(svc)
			svc.startAgentFn = func(context.Context, agent.Options, agent.ProviderServices) (map[string]string, error) {
				return nil, errors.New("no process for this test")
			}
			primary := t.TempDir()
			req := &pb.OpenAgentRequest{Creation: creationIntent("secondary-agent"), Launch: &pb.AgentLaunch{WorkingDir: primary, AdditionalDirs: []string{fx.wtDir}}}
			ctx := testutil.WallClockContext(t)
			entered, release, admission := make(chan struct{}), make(chan struct{}), make(chan struct{})
			var unblock sync.Once
			defer unblock.Do(func() { close(release) })
			if removeFirst {
				svc.beforeWorktreeRemovalFn = func() {
					close(entered)
					select {
					case <-release:
					case <-ctx.Done():
					}
				}
				svc.worktreeLifecycle.beforeAdmissionFn = func() { close(admission) }
			}
			done := make(chan *pb.TabCloseOutcome, 1)
			remove := func() {
				done <- svc.closeAgentTabCommon("user-1", fx.tabID, worktreeCloseChoice{Action: pb.WorktreeAction_WORKTREE_ACTION_REMOVE}, nil)
			}
			open := func() { dispatch(fx.d, rpc.WorkerAgentServiceOpenAgentProcedure, req, fx.w) }
			if removeFirst {
				go remove()
				select {
				case <-entered:
				case <-ctx.Done():
					t.Fatal(ctx.Err())
				}
				finished := make(chan struct{})
				go func() { defer close(finished); open() }()
				select {
				case <-admission:
				case <-ctx.Done():
					t.Fatal(ctx.Err())
				}
				unblock.Do(func() { close(release) })
				select {
				case <-finished:
				case <-ctx.Done():
					t.Fatal(ctx.Err())
				}
				requireRejection(t, fx.w, codes.FailedPrecondition)
				require.Equal(t, pb.RpcErrorReason_RPC_ERROR_REASON_TAB_CREATION_REFUSED, fx.w.rejections()[0].reason)
			} else {
				open()
				requireNoRejection(t, fx.w)
				remove()
			}
			select {
			case outcome := <-done:
				if removeFirst {
					require.Equal(t, pb.WorktreeRemovalOutcome_WORKTREE_REMOVAL_OUTCOME_REMOVED, outcome.WorktreeRemoval)
					require.NoDirExists(t, fx.wtDir)
				} else {
					require.NotEqual(t, pb.WorktreeRemovalOutcome_WORKTREE_REMOVAL_OUTCOME_REMOVED, outcome.WorktreeRemoval)
					require.DirExists(t, fx.wtDir)
					row, err := svc.Queries.GetAgentByID(ctx, "secondary-agent")
					require.NoError(t, err)
					require.False(t, row.ClosedAt.Valid)
				}
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
		})
	}
}

func TestWorktreeLiveTabsReportsRetiringAdditionalRoot(t *testing.T) {
	t.Parallel()
	fx := setupCloseTabFixture(t, pb.TabType_TAB_TYPE_AGENT, "review-retiring")
	ctx := t.Context()
	primary := t.TempDir()
	plan := gitModePlan{WorkingDir: primary, PlannedWorkingDir: primary}
	saved := savedAgentCreation(t, fx.svc, creationStartupIntent{Plan: plan})
	data, err := json.Marshal([]string{pathutil.Canonicalize(fx.wtDir)})
	require.NoError(t, err)
	_, err = fx.svc.Queries.SetAgentDirectories(ctx, db.SetAgentDirectoriesParams{ID: saved.key().tabID, AdditionalDirs: string(data)})
	require.NoError(t, err)
	_, err = fx.svc.DB.ExecContext(ctx, "UPDATE tab_creations SET teardown_pending = 1 WHERE tab_id = ?", saved.key().tabID)
	require.NoError(t, err)
	_, err = fx.svc.Queries.CloseAgent(ctx, saved.key().tabID)
	require.NoError(t, err)

	w := newTestWriter()
	dispatch(fx.d, rpc.WorkerGitServiceInspectWorktreeRemovalProcedure, &pb.InspectWorktreeRemovalRequest{Path: fx.wtDir, IncludeLiveTabs: true}, w)
	requireNoRejection(t, w)
	var reply pb.InspectWorktreeRemovalResponse
	require.NoError(t, proto.Unmarshal(w.responsesSnapshot()[0].GetPayload(), &reply))
	require.Contains(t, reply.BlockedReason, "still stopping")
	require.Len(t, reply.LiveTabs, 1)
	require.Equal(t, fx.tabID, reply.LiveTabs[0].TabId)

	// Closing the primary tab leaves only the retiring secondary-only agent;
	// RemoveGitWorktree must still refuse with "still stopping" under both force modes.
	_, err = fx.svc.Queries.CloseAgent(ctx, fx.tabID)
	require.NoError(t, err)
	for _, force := range []bool{false, true} {
		wRm := newTestWriter()
		dispatch(fx.d, rpc.WorkerGitServiceRemoveGitWorktreeProcedure, &pb.RemoveGitWorktreeRequest{Path: fx.wtDir, Force: force}, wRm)
		rej := requireRejection(t, wRm, codes.FailedPrecondition)
		require.Contains(t, rej.message, "still stopping")
		require.DirExists(t, fx.wtDir)
	}
}

func TestAdditionalRootAdmittedAfterReviewedProof(t *testing.T) {
	t.Parallel()
	for _, admission := range []string{"before Hub close", "after Hub close"} {
		t.Run(admission, func(t *testing.T) {
			t.Parallel()
			ctx := creationOutcomeContext(t)
			hub := newRecoveryPublicationHub(t)
			data := t.TempDir()
			svc, dispatcher := newRecoveryService(t, hub.config(openRecoveryDatabase(t, filepath.Join(data, "worker.db")), data))
			repo := initRepo(t)
			path := filepath.Join(pathutil.Canonicalize(t.TempDir()), "linked")
			run(t, repo, "git", "worktree", "add", "-b", "reviewed-race", path)
			svc.startAgentFn = func(context.Context, agent.Options, agent.ProviderServices) (map[string]string, error) {
				return nil, errors.New("no provider process")
			}
			open := func(id, primary string, extra ...string) {
				t.Helper()
				w := newTestWriter()
				dispatchRecoveryRequest(ctx, svc, dispatcher, rpc.WorkerAgentServiceOpenAgentProcedure, &pb.OpenAgentRequest{
					Creation: hub.intent(id),
					Launch:   &pb.AgentLaunch{WorkingDir: primary, AdditionalDirs: extra},
				}, w)
				requireNoRejection(t, w)
			}
			const primaryID, secondaryID = "primary-reviewed-close", "secondary-reviewed-close"
			open(primaryID, path)
			svc.AgentStartup.WaitForInFlight()
			caller := channel.NewCaller(hub.owner, authscope.NonAdminGrant())
			review, err := svc.inspectReviewedBranchDeletion(ctx, caller, path, nil)
			require.NoError(t, err)
			require.NotEmpty(t, review.GetRemovalSelectionId())
			proof := newTestWriter()
			dispatchRecoveryRequest(ctx, svc, dispatcher, rpc.WorkerGitServiceInspectWorktreeRemovalProcedure, &pb.InspectWorktreeRemovalRequest{
				Path: path, RemovalSelectionId: review.GetRemovalSelectionId(),
			}, proof)
			requireNoRejection(t, proof)
			var verified pb.InspectWorktreeRemovalResponse
			require.NoError(t, proto.Unmarshal(proof.responsesSnapshot()[0].GetPayload(), &verified))
			require.Empty(t, verified.GetBlockedReason())

			direct := agentTabIdent(primaryID)
			commitClose := func() {
				t.Helper()
				row := hub.tabs(t)[primaryID]
				require.NotNil(t, row)
				resp, err := hub.engine.ExecuteCommands(ctx, layout.ExecuteInput{
					Owner:       hub.owner,
					PrincipalID: hub.owner.String(),
					ClientID:    "reviewed-close",
					Commands: []*pb.LayoutCommandEnvelope{{
						ClientSeq:      1,
						IdempotencyKey: "close-reviewed-primary",
						Command: &pb.LayoutCommand{
							Kind: &pb.LayoutCommand_CloseTabs{
								CloseTabs: &pb.CloseTabsCommand{
									Tabs: []*pb.TabIdent{direct},
									Guards: []*pb.TabCloseGuard{{
										Tab:                 direct,
										ExpectedWorkerId:    hub.workerID,
										ExpectedWorkspaceId: hub.workspaceID,
										ExpectedParentTabId: row.GetParentTabId(),
										ExpectedParentRev:   row.GetParentRev(),
									}},
								},
							},
						},
					}},
				})
				require.NoError(t, err)
				require.Len(t, resp.GetResults(), 1)
				require.NotNil(t, resp.GetResults()[0].GetCommitted(), resp.GetResults()[0])
				require.NotContains(t, hub.tabs(t), primaryID)
			}
			closeWorker := func() {
				t.Helper()
				writer := newTestWriter()
				dispatchRecoveryRequest(ctx, svc, dispatcher, rpc.WorkerTabServiceCleanupWorkspaceProcedure, &pb.CleanupWorkspaceRequest{Tabs: []*pb.TabIdent{direct}}, writer)
				result := readCleanupWorkspace(t, writer)
				require.Empty(t, result.GetFailedTabs())
				require.Empty(t, result.GetPendingTabs())
			}
			remove := &pb.RemoveReviewedWorktreeRequest{Path: path, RemovalSelectionId: review.GetRemovalSelectionId(), ClosingTabs: []*pb.TabIdent{direct}, Force: true}
			var outcome *pb.RemoveReviewedWorktreeResponse
			if admission == "before Hub close" {
				open(secondaryID, repo, path)
				commitClose()
				closeWorker()
				outcome = svc.removeReviewedWorktree(ctx, caller, remove, path)
			} else {
				commitClose()
				closeWorker()
				entered, release := make(chan struct{}), make(chan struct{})
				unblock := sync.OnceFunc(func() { close(release) })
				defer unblock()
				svc.worktreeLifecycle.beforeRemovalAdmissionFn = func() {
					close(entered)
					select {
					case <-release:
					case <-ctx.Done():
					}
				}
				done := make(chan *pb.RemoveReviewedWorktreeResponse, 1)
				go func() { done <- svc.removeReviewedWorktree(ctx, caller, remove, path) }()
				select {
				case <-entered:
				case <-ctx.Done():
					t.Fatal("removal did not reach its filesystem admission")
				}
				open(secondaryID, repo, path)
				unblock()
				select {
				case outcome = <-done:
				case <-ctx.Done():
					t.Fatal("removal did not return")
				}
			}
			svc.AgentStartup.WaitForInFlight()
			require.Equal(t, pb.ReviewedWorktreeRemovalOutcome_REVIEWED_WORKTREE_REMOVAL_OUTCOME_REFUSED, outcome.GetOutcome())
			require.Contains(t, outcome.GetErrorHint(), "additional directory")
			require.DirExists(t, path)
			require.True(t, localBranchExists(t, repo, "reviewed-race"))
			closed, err := svc.Queries.GetAgentByID(ctx, primaryID)
			require.NoError(t, err)
			require.True(t, closed.ClosedAt.Valid)
			secondary, err := svc.Queries.GetAgentByID(ctx, secondaryID)
			require.NoError(t, err)
			require.False(t, secondary.ClosedAt.Valid)
			require.Contains(t, hub.tabs(t), secondaryID)
		})
	}
}

func TestArchivedAdditionalRootBlocksRemoval(t *testing.T) {
	t.Parallel()
	fx := setupCloseTabFixture(t, pb.TabType_TAB_TYPE_AGENT, "archived-extra")
	ctx := t.Context()
	svc := fx.svc
	defer drainAllInFlight(svc)
	svc.startAgentFn = func(context.Context, agent.Options, agent.ProviderServices) (map[string]string, error) {
		return nil, errors.New("no provider process")
	}
	writer := newTestWriter()
	dispatch(fx.d, rpc.WorkerAgentServiceOpenAgentProcedure, &pb.OpenAgentRequest{
		Creation: creationIntent("archived-secondary"),
		Launch:   &pb.AgentLaunch{WorkingDir: t.TempDir(), AdditionalDirs: []string{fx.wtDir}},
	}, writer)
	requireNoRejection(t, writer)
	svc.AgentStartup.WaitForInFlight()
	_, err := svc.ApplyTabArchiveState(ctx, pb.WorkspaceArchiveState_WORKSPACE_ARCHIVE_STATE_ARCHIVED, svc.RegisteredBy(), []*pb.TabIdent{agentTabIdent("archived-secondary")})
	require.NoError(t, err)
	row, err := svc.Queries.GetAgentByID(ctx, "archived-secondary")
	require.NoError(t, err)
	require.True(t, row.WorkspaceArchived)
	review, err := svc.inspectReviewedBranchDeletion(ctx, browserUserCaller(), fx.wtDir, nil)
	require.NoError(t, err)
	require.Empty(t, review.GetRemovalSelectionId())
	require.Contains(t, review.GetWorktreeRemovalVerdict().GetBlockedReason(), "additional directory")
	outcome := svc.closeAgentTabCommon("user-1", fx.tabID, worktreeCloseChoice{Action: pb.WorktreeAction_WORKTREE_ACTION_REMOVE}, nil)
	require.NotEqual(t, pb.WorktreeRemovalOutcome_WORKTREE_REMOVAL_OUTCOME_REMOVED, outcome.GetWorktreeRemoval())
	require.DirExists(t, fx.wtDir)
}

func TestRetiringAdditionalRootReportsStillStopping(t *testing.T) {
	t.Parallel()
	fx := setupCloseTabFixture(t, pb.TabType_TAB_TYPE_AGENT, "retiring-extra-primary")
	ctx := t.Context()
	svc := fx.svc
	createAgentForPath(t, svc, "retiring-secondary", t.TempDir())
	data, err := json.Marshal([]string{pathutil.Canonicalize(fx.wtDir)})
	require.NoError(t, err)
	_, err = svc.Queries.SetAgentDirectories(ctx, db.SetAgentDirectoriesParams{ID: "retiring-secondary", AdditionalDirs: string(data)})
	require.NoError(t, err)
	_, err = svc.DB.ExecContext(ctx,
		`INSERT INTO tab_creations (user_id, worker_id, tab_id, tab_type, request_hash, request_payload, publication_payload, runtime_payload, state, teardown_pending)
		 VALUES (?, ?, ?, ?, zeroblob(32), X'', X'', X'', ?, 1)`,
		"user-1", svc.WorkerID, "retiring-secondary", int64(pb.TabType_TAB_TYPE_AGENT), int64(pb.TabCreationState_TAB_CREATION_STATE_COMMITTED),
	)
	require.NoError(t, err)
	_, err = svc.Queries.CloseAgent(ctx, "retiring-secondary")
	require.NoError(t, err)
	resp, err := svc.inspectCloseCheckouts(ctx, []*pb.TabIdent{agentTabIdent(fx.tabID)}, svc.RegisteredBy(), closeReviewOptions{})
	require.NoError(t, err)
	require.Len(t, resp.GetCheckouts(), 1)
	require.Contains(t, resp.GetCheckouts()[0].GetWorktreeRemovalVerdict().GetBlockedReason(), "still stopping")
}

func TestClassifyWorktreeUsers(t *testing.T) {
	t.Parallel()
	top := pathutil.Canonicalize(t.TempDir())
	inside := filepath.Join(top, "nested")
	require.NoError(t, os.MkdirAll(inside, 0o755))
	outside := pathutil.Canonicalize(t.TempDir())
	sentinelErr := errors.New("broken tab row")

	t.Run("empty", func(t *testing.T) {
		t.Parallel()
		usage, err := classifyWorktreeUsers(nil, top)
		require.NoError(t, err)
		require.Equal(t, worktreeTabUsage{}, usage)
	})

	t.Run("classifies primary, linkDir, secondaryOnly, and deduplicates keys", func(t *testing.T) {
		t.Parallel()
		sharedKey := ownedTabKey{userID: "user-1", tabType: pb.TabType_TAB_TYPE_AGENT, tabID: "shared"}
		tabs := []liveWorktreeTab{
			// Primary via workingDir plus matching additionalDir counts as primary only.
			{
				key:            ownedTabKey{userID: "user-1", tabType: pb.TabType_TAB_TYPE_AGENT, tabID: "primary-and-extra"},
				workingDir:     inside,
				linkDir:        outside,
				additionalDirs: []string{top},
			},
			// Primary via linkDir when workingDir is outside.
			{
				key:        ownedTabKey{userID: "user-1", tabType: pb.TabType_TAB_TYPE_TERMINAL, tabID: "link-only"},
				workingDir: outside,
				linkDir:    inside,
			},
			// Secondary-only via additionalDirs.
			{
				key:            ownedTabKey{userID: "user-1", tabType: pb.TabType_TAB_TYPE_AGENT, tabID: "secondary-only"},
				workingDir:     outside,
				linkDir:        outside,
				additionalDirs: []string{outside, inside},
			},
			// Duplicate key seen once as secondary and once as primary resolves to primary only.
			{
				key:            sharedKey,
				workingDir:     outside,
				additionalDirs: []string{top},
			},
			{
				key:        sharedKey,
				workingDir: top,
			},
			// Unrelated tab is ignored.
			{
				key:            ownedTabKey{userID: "user-1", tabType: pb.TabType_TAB_TYPE_TERMINAL, tabID: "outside"},
				workingDir:     outside,
				linkDir:        outside,
				additionalDirs: []string{outside},
			},
		}
		usage, err := classifyWorktreeUsers(tabs, top)
		require.NoError(t, err)
		require.Equal(t, worktreeTabUsage{primary: 3, secondaryOnly: 1}, usage)
	})

	t.Run("propagates tab error", func(t *testing.T) {
		t.Parallel()
		_, err := classifyWorktreeUsers([]liveWorktreeTab{{err: sentinelErr}}, top)
		require.ErrorIs(t, err, sentinelErr)
	})
}
