package service

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"sync"
	"testing"

	"github.com/leapmux/leapmux/internal/worker/agent"

	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	rpc "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/util/testutil"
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
			dispatch(d, rpc.WorkerGitServiceRemoveGitWorktreeProcedure, &pb.RemoveGitWorktreeRequest{Path: wt, Force: force}, w)
			require.DirExists(t, wt)
			requireRejection(t, w, codes.FailedPrecondition)
			require.True(t, localBranchExists(t, repo, "extra"))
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
			req := &pb.OpenAgentRequest{Creation: creationIntent("secondary-agent"), WorkingDir: primary, AdditionalDirs: []string{fx.wtDir}}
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
