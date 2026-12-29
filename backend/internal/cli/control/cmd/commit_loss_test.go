package cmd

import (
	"context"
	"runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/util/shellquote"
	"github.com/leapmux/leapmux/internal/worker/channel"
	"github.com/leapmux/leapmux/internal/worker/controlenv"
)

const (
	branchLossReason    = `Branch "feat" has 2 commits that no other branch, tag, or remote holds`
	uncountedLossReason = `The Worker could not check whether another branch, a tag, or a remote holds the commits of branch "feat"`
	submoduleReason     = `Initialized submodule "vendor/lib" (its contents were not inspected)`
	lostCommit          = "96d77a4e5b1c0f2e3d4a5b6c7d8e9f0a1b2c3d4e"
)

// lossyWorktreeReview is the review of the last tab of a clean worktree in a
// repository without an origin. The removal loses the commits of its branch.
func lossyWorktreeReview(otherReasons ...string) *leapmuxv1.InspectLastTabCloseResponse {
	return &leapmuxv1.InspectLastTabCloseResponse{
		ShouldPrompt: true,
		Target:       leapmuxv1.LastTabCloseTarget_LAST_TAB_CLOSE_TARGET_WORKTREE,
		WorktreePath: "/repo/wt-feat",
		WorkingDir:   "/repo/wt-feat",
		BranchName:   "feat",
		GitState: &leapmuxv1.BranchGitState{Comparison: &leapmuxv1.GitCommitComparison{
			Result: &leapmuxv1.GitCommitComparison_Unavailable{
				Unavailable: leapmuxv1.GitCommitComparisonFailure_GIT_COMMIT_COMPARISON_FAILURE_NO_ORIGIN,
			},
		}},
		WorktreeRemovalVerdict: &leapmuxv1.WorktreeRemovalVerdict{
			State: &leapmuxv1.WorktreeRemovalVerdict_ForceRequired{
				ForceRequired: &leapmuxv1.WorktreeRemovalForceReasons{
					Reasons:    append([]string{branchLossReason}, otherReasons...),
					CommitLoss: &leapmuxv1.CommitLoss{Reason: branchLossReason, CommitCount: 2},
				},
			},
		},
	}
}

// bulkCloseState holds one agent tab in a tile, one in a grid, and one in a
// floating window, all on worker-A.
func bulkCloseState() (*leapmuxv1.LayoutStateSnapshot, []*leapmuxv1.AgentInfo) {
	state := newStateBuilder().
		workspace("ws-1", "root").
		splitNode("root", "", "").
		leafNode("leaf-a", "root", "a").
		gridNode("grid-b", "root", "b").
		leafNode("cell-00", "grid-b", "0,0").
		leafNode("fw-root", "", "").
		tabOnWorker("ag-tile", "leaf-a", "worker-A", leapmuxv1.TabType_TAB_TYPE_AGENT).
		tabOnWorker("ag-grid", "cell-00", "worker-A", leapmuxv1.TabType_TAB_TYPE_AGENT).
		tabOnWorker("ag-window", "fw-root", "worker-A", leapmuxv1.TabType_TAB_TYPE_AGENT).
		floatingWindow("win-1234", "ws-1", "fw-root", 100, 100, 640, 420, 1.0).
		st
	var agents []*leapmuxv1.AgentInfo
	for _, id := range []string{"ag-tile", "ag-grid", "ag-window"} {
		agents = append(agents, &leapmuxv1.AgentInfo{Id: id, ActivityState: leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_IDLE})
	}
	return state, agents
}

// A bulk close keeps every worktree, so it deletes no commit. The commits that
// a removal of the worktree would lose must not stop it.
func TestBulkCloses_IgnoreTheCommitsThatARemovalLoses(t *testing.T) {
	structural := map[string][]string{
		"tile close":       {"tile", "close", "leaf-a", "--with-tabs", "close"},
		"tile remove-grid": {"tile", "remove-grid", "grid-b", "--with-tabs", "close"},
		"window close":     {"window", "close", "win-1234"},
	}
	for name, args := range structural {
		t.Run(name, func(t *testing.T) {
			state, agents := bulkCloseState()
			hub := &cmdCaptureHub{recordingHub: &recordingHub{workers: workerRows("worker-A"), layout: state}}
			worker := &childCloseWorker{agents: agents, inspectResp: lossyWorktreeReview()}
			startCustomSpawnIPC(t, hub, worker)

			data := runControl(t, args...).Data(t)

			assert.Equal(t, float64(1), data["tabs_closed"])
			assert.NotContains(t, data, "busy_override", "the close needed no override")
			assert.Len(t, hub.submitted, 1)
			require.Len(t, worker.recordedCloseReqs(), 1)
			assert.Equal(t, leapmuxv1.WorktreeAction_WORKTREE_ACTION_UNSPECIFIED, worker.recordedCloseReqs()[0].GetWorktreeAction(), "nobody asked the user")
			assert.Empty(t, worker.recordedRemoveReqs())
		})
	}

	t.Run("workspace delete", func(t *testing.T) {
		state, agents := bulkCloseState()
		hub := &recordingHub{workers: workerRows("worker-A"), layout: state}
		startSpawnIPC(t, hub, &childCloseWorker{agents: agents, inspectResp: lossyWorktreeReview()})

		// This fixture denies the final owner-only deletion, after the preflight.
		failure := runControl(t, "workspace", "delete", "ws-1").requireFailure(t, cli.CodePermissionDenied)

		assert.Contains(t, failure.Message, leapmuxv1connect.WorkspaceServiceDeleteWorkspaceProcedure)
	})

	t.Run("a close of several tabs", func(t *testing.T) {
		state, agents := bulkCloseState()
		hub := &cmdCaptureHub{recordingHub: &recordingHub{workers: workerRows("worker-A"), layout: state}}
		worker := &childCloseWorker{agents: agents, inspectResp: lossyWorktreeReview()}
		startCustomSpawnIPC(t, hub, worker)

		// The close of several tabs has no discard, so its request for a decision
		// does not mention the commits.
		failure := runControl(t, "tab", "close", "ag-tile", "ag-grid").requireFailure(t, cli.CodeUsage)
		assert.Contains(t, failure.Message, "last tab for worktree /repo/wt-feat")
		assert.NotContains(t, failure.Message, branchLossReason)
		assert.Equal(t, []string{"pass --worktree keep and use the Git commands for individual checkouts"}, failure.Hints)
		assert.Empty(t, worker.recordedCloseReqs())

		data := runControl(t, "tab", "close", "ag-tile", "ag-grid", "--worktree", "keep").Data(t)

		assert.Len(t, data["closed"], 2)
		assert.NotContains(t, data, "busy_override")
		assert.Len(t, worker.recordedCloseReqs(), 2)
		assert.Empty(t, worker.recordedRemoveReqs())
	})
}

// The other reasons still stop a bulk close, and the message leaves out the
// commits, which the close does not touch.
func TestBulkCloses_KeepTheOtherRefusalsOfALossyWorktree(t *testing.T) {
	uncommitted := lossyWorktreeReview("The worktree has uncommitted or untracked changes")
	uncommitted.GitState.HasUncommittedChanges = true
	unpushed := lossyWorktreeReview()
	unpushed.GitState.Comparison = fixtureCommitComparison(fetchedOriginComparison, proto.Int32(2))
	for _, tc := range []struct {
		name   string
		review *leapmuxv1.InspectLastTabCloseResponse
		want   string
	}{
		{"uncommitted changes", uncommitted, "uncommitted changes"},
		{"unpushed commits", unpushed, "2 commits absent from fetched origin refs"},
		{"a submodule", lossyWorktreeReview(submoduleReason), submoduleReason},
	} {
		t.Run(tc.name, func(t *testing.T) {
			state, agents := bulkCloseState()
			hub := &cmdCaptureHub{recordingHub: &recordingHub{workers: workerRows("worker-A"), layout: state}}
			startCustomSpawnIPC(t, hub, &childCloseWorker{agents: agents, inspectResp: tc.review})

			failure := runControl(t, "window", "close", "win-1234").requireFailure(t, cli.CodeTabBusyRefused)

			assert.Contains(t, failure.Message, tc.want)
			assert.NotContains(t, failure.Message, branchLossReason)
			assert.Empty(t, hub.submitted)
		})
	}
}

// singleTabHub holds one tab of kind, and counts the layout commands.
func singleTabHub(tabID string, kind leapmuxv1.TabType) (hub *recordingHub, submitted *int) {
	submitted = new(int)
	return &recordingHub{
		layout: newStateBuilder().workspace("ws-1", "root-1").leafNode("root-1", "", "m").
			tabOnWorker(tabID, "root-1", "worker-A", kind).st,
		canonicalPlacement: true,
		workers:            workerRows("worker-A"),
		onExecuteCommands: func(ctx context.Context) ([]byte, error) {
			*submitted++
			return tabCloseHub().onExecuteCommands(ctx)
		},
	}, submitted
}

func TestClose_DiscardOfALossyWorktreeNeedsForce(t *testing.T) {
	for _, tc := range []struct {
		group string
		kind  leapmuxv1.TabType
	}{
		{"agent", leapmuxv1.TabType_TAB_TYPE_AGENT},
		{"terminal", leapmuxv1.TabType_TAB_TYPE_TERMINAL},
		{"tab", leapmuxv1.TabType_TAB_TYPE_FILE},
	} {
		t.Run(tc.group, func(t *testing.T) {
			tabID := fullTestID(tc.group + "-lossy")
			hub, submitted := singleTabHub(tabID, tc.kind)
			worker := &childCloseWorker{
				agents:      []*leapmuxv1.AgentInfo{{Id: tabID, ActivityState: leapmuxv1.AgentActivityState_AGENT_ACTIVITY_STATE_IDLE}},
				inspectResp: lossyWorktreeReview(),
				removeResp: &leapmuxv1.RemoveReviewedWorktreeResponse{
					Outcome:       leapmuxv1.ReviewedWorktreeRemovalOutcome_REVIEWED_WORKTREE_REMOVAL_OUTCOME_CONFIRMED,
					BranchCleanup: &leapmuxv1.WorktreeBranchCleanup{BranchName: "feat", DeletedCommit: lostCommit},
				},
			}
			startSpawnIPC(t, hub, worker)

			failure := runControl(t, tc.group, "close", "id:"+tabID, "--worktree", "discard").requireFailure(t, cli.CodeUsage)
			assert.Equal(t, "cannot discard: "+branchLossReason, failure.Message)
			hints := strings.Join(failure.Hints, "\n")
			assert.Contains(t, hints, "--worktree keep")
			assert.Contains(t, hints, "--force")
			assert.Zero(t, *submitted, "the refusal comes before the tab closes")
			assert.Empty(t, worker.recordedCloseReqs())
			assert.Empty(t, worker.recordedRemoveReqs())

			data := runControl(t, tc.group, "close", "id:"+tabID, "--worktree", "discard", "--force").Data(t)
			assert.Equal(t, "removed", data["worktree_removal"])
			assert.Equal(t, "deleted", data["worktree_branch_removal"])
			assert.Equal(t, lostCommit, data["deleted_commit"], "a forced deletion reports the commit also")
			assert.Equal(t, "git branch feat "+lostCommit, data["restore_command"])
			require.Len(t, worker.recordedRemoveReqs(), 1)
			assert.True(t, worker.recordedRemoveReqs()[0].GetForce())
		})
	}
}

func TestBrowserClose_DiscardOfALossyWorktreeNeedsForce(t *testing.T) {
	env := startBrowserCloseEnv(t, nil)
	env.worker.setAnswer(leapmuxv1connect.WorkerGitServiceInspectTabsCloseProcedure, func(payload []byte) (proto.Message, error) {
		var in leapmuxv1.InspectTabsCloseRequest
		if err := proto.Unmarshal(payload, &in); err != nil {
			return nil, err
		}
		return singleCheckoutInspectionFixture(lossyWorktreeReview(), in.GetTabs(), in.GetPrepareCheckoutActions()), nil
	})
	env.worker.setAnswer(leapmuxv1connect.WorkerGitServiceRemoveReviewedWorktreeProcedure, func([]byte) (proto.Message, error) {
		return &leapmuxv1.RemoveReviewedWorktreeResponse{
			Outcome:       leapmuxv1.ReviewedWorktreeRemovalOutcome_REVIEWED_WORKTREE_REMOVAL_OUTCOME_CONFIRMED,
			BranchCleanup: &leapmuxv1.WorktreeBranchCleanup{BranchName: "feat", DeletedCommit: lostCommit},
		}, nil
	})
	env.worker.setAnswer(leapmuxv1connect.WorkerTabServiceCloseTabProcedure, func([]byte) (proto.Message, error) {
		return &leapmuxv1.TabCloseOutcome{TeardownState: leapmuxv1.TabTeardownState_TAB_TEARDOWN_STATE_CONFIRMED}, nil
	})
	args := []string{"browser", "close", "--tab", testBrowserTabID, "--worktree", "discard"}

	failure := runControl(t, args...).requireFailure(t, cli.CodeUsage)
	assert.Equal(t, "cannot discard: "+branchLossReason, failure.Message)
	assert.Equal(t, []string{"CheckBrowserClose", "InspectTabsClose"}, env.closeSteps(), "the refusal comes before the tab closes")

	data := runControl(t, append(args, "--force")...).Data(t)
	assert.Equal(t, "removed", data["worktree_removal"])
	assert.Equal(t, lostCommit, data["deleted_commit"])
}

// The text form of a discard gives the command that restores the branch, and
// so the commit.
func TestClose_DiscardPrintsTheRestoreCommand(t *testing.T) {
	tabID := fullTestID("discard-text")
	hub, _ := singleTabHub(tabID, leapmuxv1.TabType_TAB_TYPE_FILE)
	worker := &childCloseWorker{
		inspectResp: &leapmuxv1.InspectLastTabCloseResponse{
			ShouldPrompt: true,
			Target:       leapmuxv1.LastTabCloseTarget_LAST_TAB_CLOSE_TARGET_WORKTREE,
			WorktreePath: "/repo/wt-feat",
			BranchName:   "feat",
		},
		removeResp: &leapmuxv1.RemoveReviewedWorktreeResponse{
			Outcome:       leapmuxv1.ReviewedWorktreeRemovalOutcome_REVIEWED_WORKTREE_REMOVAL_OUTCOME_CONFIRMED,
			BranchCleanup: &leapmuxv1.WorktreeBranchCleanup{BranchName: "feat", DeletedCommit: lostCommit},
		},
	}
	startSpawnIPC(t, hub, worker)

	out := runControlText(t, "tab", "close", "id:"+tabID, "--worktree", "discard")

	require.Equal(t, cli.ExitOK, out.Code, out.Stderr)
	assert.Contains(t, out.Stdout, "(worktree: removed) (branch feat: deleted)\n")
	assert.Contains(t, out.Stdout, `hint: run "git branch feat `+lostCommit+`" in the repository to restore the branch`+"\n")
}

// A kept branch still holds its commits, so there is nothing to restore.
func TestClose_DiscardThatKeepsTheBranchHasNoRestoreCommand(t *testing.T) {
	tabID := fullTestID("discard-kept")
	hub, _ := singleTabHub(tabID, leapmuxv1.TabType_TAB_TYPE_FILE)
	startSpawnIPC(t, hub, &childCloseWorker{
		inspectResp: &leapmuxv1.InspectLastTabCloseResponse{
			ShouldPrompt: true,
			Target:       leapmuxv1.LastTabCloseTarget_LAST_TAB_CLOSE_TARGET_WORKTREE,
			WorktreePath: "/repo/wt-feat",
			BranchName:   "feat",
		},
		removeResp: &leapmuxv1.RemoveReviewedWorktreeResponse{
			Outcome:       leapmuxv1.ReviewedWorktreeRemovalOutcome_REVIEWED_WORKTREE_REMOVAL_OUTCOME_CONFIRMED,
			BranchCleanup: &leapmuxv1.WorktreeBranchCleanup{BranchName: "feat", KeptReason: "The branch moved."},
		},
	})

	out := runControlText(t, "tab", "close", "id:"+tabID, "--worktree", "discard")

	assert.Equal(t, cli.ExitFailure, out.Code)
	assert.Contains(t, out.Stdout, "warning: kept branch feat: The branch moved.")
	assert.NotContains(t, out.Stdout, "git branch")
}

func TestLastTabPrompt_SaysThatDiscardDeletesTheBranch(t *testing.T) {
	const discardHint = "--worktree discard deletes the worktree and its branch"

	lossy := failureOf(t, lastTabPromptError(lossyWorktreeReview()))
	assert.NotContains(t, lossy.Error["message"], branchLossReason, "only discard loses the commits")
	assert.Equal(t, "pass --worktree=keep|push|discard (add --force with --worktree discard) to say what happens to it\n"+
		discardHint+". "+branchLossReason, lossy.Error["hints"])

	clean := failureOf(t, lastTabPromptError(&leapmuxv1.InspectLastTabCloseResponse{
		Target:       leapmuxv1.LastTabCloseTarget_LAST_TAB_CLOSE_TARGET_WORKTREE,
		WorktreePath: "/repo/wt-clean",
	}))
	assert.Equal(t, "pass --worktree=keep|push|discard to say what happens to it\n"+discardHint, clean.Error["hints"])

	branch := failureOf(t, lastTabPromptError(&leapmuxv1.InspectLastTabCloseResponse{
		Target:     leapmuxv1.LastTabCloseTarget_LAST_TAB_CLOSE_TARGET_BRANCH,
		BranchName: "feat",
	}))
	assert.Equal(t, "pass --worktree=keep|push to say what happens to it", branch.Error["hints"],
		"the main checkout has no worktree to discard")
}

func TestCloseHelp_SaysThatDiscardDeletesTheBranch(t *testing.T) {
	for _, group := range []string{"tab", "agent", "terminal", "browser"} {
		t.Run(group, func(t *testing.T) {
			command, _, err := NewCommand().Find([]string{group, "close"})
			require.NoError(t, err)
			assert.Contains(t, command.Flags().Lookup("worktree").Usage, "discard deletes the worktree and its branch")
			assert.Contains(t, command.Flags().Lookup("force").Usage, "commits that no other ref holds")
			long := strings.Join(strings.Fields(command.Long), " ")
			assert.Regexp(t, "discard:? deletes? the worktree and its branch", long)
			assert.Contains(t, long, "commits that no other local branch, no tag, and no remote-tracking ref holds")
		})
	}
}

// startBranchDeleteWorker answers DeleteBranch as the Worker does for a branch
// with commits that no other ref holds: it refuses without force.
func startBranchDeleteWorker(t *testing.T) *[]*leapmuxv1.DeleteBranchRequest {
	t.Helper()
	requests := new([]*leapmuxv1.DeleteBranchRequest)
	startSpawnIPC(t, &recordingHub{workers: workerRows("worker-A")}, funcDispatcher(
		func(_ context.Context, _ channel.Caller, req *leapmuxv1.InnerRpcRequest, w channel.ResponseWriter) {
			var in leapmuxv1.DeleteBranchRequest
			if err := proto.Unmarshal(req.GetPayload(), &in); err != nil {
				_ = w.SendError(int32(codes.InvalidArgument), err.Error())
				return
			}
			*requests = append(*requests, &in)
			if !in.GetForce() {
				sendForceRequired(w, "force deletion is required: "+branchLossReason)
				return
			}
			writeProtoResponse(w, &leapmuxv1.DeleteBranchResponse{DeletedCommit: lostCommit})
		}))
	t.Setenv(controlenv.WorkerIDVariable, "worker-A")
	t.Setenv(controlenv.WorkingDirVariable, "/repo")
	return requests
}

func sendForceRequired(w channel.ResponseWriter, message string) {
	_ = w.SendErrorWithDetails(int32(codes.FailedPrecondition), message,
		leapmuxv1.RpcErrorDomain_RPC_ERROR_DOMAIN_UNSPECIFIED, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_FORCE_REQUIRED)
}

func TestGitBranchDelete_RefusesToLoseCommitsWithoutForce(t *testing.T) {
	requests := startBranchDeleteWorker(t)

	out := runControl(t, "git", "branch", "delete", "feat")

	assert.Equal(t, cli.ExitRefused, out.Code)
	failure := out.Failure(t)
	assert.Equal(t, cli.CodeConflict, failure.Code)
	assert.Equal(t, "force deletion is required: "+branchLossReason, failure.Message)
	assert.Equal(t, []string{"keep the branch, or check its commits and pass --force to delete it anyway"}, failure.Hints)

	text := runControlText(t, "git", "branch", "delete", "feat")
	assert.Equal(t, cli.ExitRefused, text.Code)
	assert.Contains(t, text.Stderr, branchLossReason)
	assert.Contains(t, text.Stderr, "hint: keep the branch, or check its commits and pass --force to delete it anyway")

	require.Len(t, *requests, 2)
	for _, request := range *requests {
		assert.False(t, request.GetForce())
	}
}

func TestGitBranchDelete_ForceDeletesAndPrintsTheCommit(t *testing.T) {
	requests := startBranchDeleteWorker(t)

	data := runControl(t, "git", "branch", "delete", "feat", "--force").Data(t)
	assert.Equal(t, map[string]any{
		"dir":             "/repo",
		"ok":              true,
		"branch":          "feat",
		"deleted_commit":  lostCommit,
		"restore_command": "git branch feat " + lostCommit,
	}, data)

	text := runControlText(t, "git", "branch", "delete", "feat", "--force")
	require.Equal(t, cli.ExitOK, text.Code, text.Stderr)
	assert.Regexp(t, `(?m)^deleted_commit: +`+lostCommit+`$`, text.Stdout)
	assert.Regexp(t, `(?m)^restore_command: +git branch feat `+lostCommit+`$`, text.Stdout)

	require.Len(t, *requests, 2)
	assert.True(t, (*requests)[0].GetForce())
}

// Another refused precondition is not a call for the force: --force would not
// help, so the command keeps the exit code of a conflict and gives no hint.
func TestGitBranchDelete_DoesNotOfferForceForAnotherRefusal(t *testing.T) {
	startSpawnIPC(t, &recordingHub{workers: workerRows("worker-A")}, funcDispatcher(
		func(_ context.Context, _ channel.Caller, _ *leapmuxv1.InnerRpcRequest, w channel.ResponseWriter) {
			_ = w.SendError(int32(codes.FailedPrecondition), "the checkout changed")
		}))
	t.Setenv(controlenv.WorkerIDVariable, "worker-A")

	out := runControl(t, "git", "branch", "delete", "feat", "--dir", "/repo")

	assert.Equal(t, cli.ExitFailure, out.Code)
	assert.Empty(t, out.requireFailure(t, cli.CodeConflict).Hints)
}

func TestWorktreeRemove_RefusesToLoseWorkWithoutForce(t *testing.T) {
	const message = "force deletion is required: " + branchLossReason + ". Pass --force to remove it anyway, or --keep-branch to keep the branch"
	startSpawnIPC(t, &recordingHub{workers: workerRows("worker-A")}, funcDispatcher(
		func(_ context.Context, _ channel.Caller, _ *leapmuxv1.InnerRpcRequest, w channel.ResponseWriter) {
			sendForceRequired(w, message)
		}))
	t.Setenv(controlenv.WorkerIDVariable, "worker-A")

	out := runControl(t, "worktree", "remove", "/wt/feat")

	assert.Equal(t, cli.ExitRefused, out.Code)
	failure := out.Failure(t)
	assert.Equal(t, cli.CodeConflict, failure.Code)
	assert.Equal(t, message, failure.Message)
	assert.Empty(t, failure.Hints, "the message of the Worker states the flags")
}

func TestWorktreeRemove_PrintsTheDeletedCommit(t *testing.T) {
	for _, tc := range []struct {
		name    string
		resp    *leapmuxv1.RemoveGitWorktreeResponse
		restore string
	}{
		{
			"a deleted branch",
			&leapmuxv1.RemoveGitWorktreeResponse{BranchCleanup: &leapmuxv1.WorktreeBranchCleanup{BranchName: "feat", DeletedCommit: lostCommit}},
			"git branch feat " + lostCommit,
		},
		{
			"a detached HEAD",
			&leapmuxv1.RemoveGitWorktreeResponse{DetachedHeadCommit: lostCommit},
			"git branch <name> " + lostCommit,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			startWorktreeRemoveWorker(t, &worktreeTestDispatcher{removeResp: tc.resp})
			for _, flags := range [][]string{nil, {"--force"}} {
				data := runControl(t, append([]string{"worktree", "remove", "/wt/feat"}, flags...)...).Data(t)
				assert.Equal(t, lostCommit, data["deleted_commit"], flags)
				assert.Equal(t, tc.restore, data["restore_command"], flags)
			}
			text := runControlText(t, "worktree", "remove", "/wt/feat")
			require.Equal(t, cli.ExitOK, text.Code, text.Stderr)
			assert.Contains(t, text.Stdout, tc.restore)
		})
	}

	t.Run("nothing deleted", func(t *testing.T) {
		startWorktreeRemoveWorker(t, &worktreeTestDispatcher{})
		data := runControl(t, "worktree", "remove", "/wt/feat", "--keep-branch").Data(t)
		assert.NotContains(t, data, "deleted_commit")
		assert.NotContains(t, data, "restore_command")
	})

	t.Run("a kept branch", func(t *testing.T) {
		startWorktreeRemoveWorker(t, &worktreeTestDispatcher{removeResp: &leapmuxv1.RemoveGitWorktreeResponse{
			BranchCleanup: &leapmuxv1.WorktreeBranchCleanup{BranchName: "feat", KeptReason: "The branch moved."},
		}})
		out := runControl(t, "worktree", "remove", "/wt/feat")
		assert.Equal(t, cli.ExitFailure, out.Code)
		assert.NotContains(t, out.Stdout, "deleted_commit")
		assert.NotContains(t, out.Stdout, "restore_command")
	})
}

// A branch name can hold characters that a shell reads, so the restore command
// quotes it. A copy of the command must never run a part of the name.
func TestDeletedCommitOf_QuotesTheBranch(t *testing.T) {
	t.Parallel()
	const name = "feat/$(touch${IFS}x);it's"

	got := deletedCommitOf(name, lostCommit)

	assert.Equal(t, lostCommit, got.DeletedCommit)
	assert.Equal(t, "git branch "+shellquote.ForOS(runtime.GOOS).Quote(name)+" "+lostCommit, got.RestoreCommand)
	assert.Equal(t, deletedCommit{}, deletedCommitOf("feat", ""), "no command without a commit")
}

// The two inspections report the lost commits also in a repository without an
// origin, where unpushed_commits has no value.
func TestInspections_ReportTheLostCommits(t *testing.T) {
	for _, tc := range []struct {
		name string
		loss *leapmuxv1.CommitLoss
		want map[string]any
	}{
		{"counted", &leapmuxv1.CommitLoss{Reason: branchLossReason, CommitCount: 2}, map[string]any{"lost_commits": float64(2), "commit_loss_reason": branchLossReason}},
		{"not counted", &leapmuxv1.CommitLoss{Reason: uncountedLossReason}, map[string]any{"commit_loss_reason": uncountedLossReason}},
		{"no loss", nil, map[string]any{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			startWorktreeRemoveWorker(t, &worktreeTestDispatcher{
				inspectionState: lossyWorktreeReview().GetGitState(),
				commitLoss:      tc.loss,
			})
			for _, args := range [][]string{{"git", "branch", "inspect", "--dir", "/repo"}, {"worktree", "inspect", "/repo"}} {
				data := runControl(t, args...).Data(t)
				got := map[string]any{}
				for _, key := range []string{"lost_commits", "commit_loss_reason"} {
					if value, ok := data[key]; ok {
						got[key] = value
					}
				}
				assert.Equal(t, tc.want, got, args)
				assert.NotContains(t, data, "unpushed_commits", args)
				assert.Equal(t, "no_origin", data["comparison_failure"], args)

				text := runControlText(t, args...)
				require.Equal(t, cli.ExitOK, text.Code, text.Stderr)
				if tc.loss != nil {
					assert.Contains(t, text.Stdout, tc.loss.GetReason(), args)
				}
			}
		})
	}
}
