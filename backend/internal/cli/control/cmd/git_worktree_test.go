package cmd

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/worker/channel"
	"github.com/leapmux/leapmux/internal/worker/controlenv"
)

func TestGitWorktreeLookupDisplaysCheckoutFields(t *testing.T) {
	result := gitWorktreeLookup{
		GitWorktreeRow: GitWorktreeRow{Path: "/repo/checkout", Branch: "feature/selected", Locked: true, LockReason: "selected for review"},
		WorkerID:       "worker-a", RepoRoot: "/repo/main",
	}
	for _, format := range []cli.Format{cli.FormatText, cli.FormatJSON} {
		var out bytes.Buffer
		printer := cli.Printer{Out: &out, Format: format}
		require.NoError(t, printer.Result(result))
		for _, field := range []string{"/repo/checkout", "feature/selected", "selected for review", "worker-a", "/repo/main"} {
			assert.Contains(t, out.String(), field)
		}
	}
}

func TestGitWorktreeBranchRequiresTheSelectedWorkersDirectory(t *testing.T) {
	hub := &recordingHub{workers: workerRows("worker-A", "worker-B")}
	dispatcher := &creationPublicationDispatcher{}
	startSpawnIPC(t, hub, dispatcher)
	t.Setenv(controlenv.WorkerIDVariable, "worker-A")
	t.Setenv(controlenv.WorkingDirVariable, "/local/repo")
	outcome := runControl(t, "worktree", "get", "branch:topic", "--worker", "worker-B")
	failure := outcome.requireFailure(t, cli.CodeUsage)
	assert.Contains(t, failure.Message, "requires --dir on the selected Worker")
	assert.Empty(t, dispatcher.recorded())
}

type worktreeTestDispatcher struct {
	mu                 sync.Mutex
	methods            []string
	getResp            *leapmuxv1.GetGitWorktreeResponse
	getReqs            []*leapmuxv1.GetGitWorktreeRequest
	createReqs         []*leapmuxv1.CreateGitWorktreeRequest
	removedPaths       []string
	removeReqs         []*leapmuxv1.RemoveGitWorktreeRequest
	removeResp         *leapmuxv1.RemoveGitWorktreeResponse
	inspectedPaths     []string
	removalArrived     chan struct{}
	branchArrived      chan struct{}
	removalErr         string
	branchErr          string
	inspectionState    *leapmuxv1.BranchGitState
	commitLoss         *leapmuxv1.CommitLoss
	switchBranches     []*leapmuxv1.GitBranchEntry
	removalForceReason []string
	removalBlocked     string
}

func (d *worktreeTestDispatcher) DispatchWith(ctx context.Context, _ channel.Caller, req *leapmuxv1.InnerRpcRequest, w channel.ResponseWriter) {
	d.mu.Lock()
	d.methods = append(d.methods, req.GetMethod())
	d.mu.Unlock()

	switch req.GetMethod() {
	case leapmuxv1connect.WorkerGitServiceGetGitWorktreeProcedure:
		var in leapmuxv1.GetGitWorktreeRequest
		_ = proto.Unmarshal(req.GetPayload(), &in)
		d.mu.Lock()
		d.getReqs = append(d.getReqs, &in)
		d.mu.Unlock()
		resp := d.getResp
		if resp == nil {
			resp = &leapmuxv1.GetGitWorktreeResponse{
				Worktree: &leapmuxv1.GitWorktreeEntry{Path: "/wt/feat", Branch: "feat"},
				RepoRoot: "/repo",
			}
		}
		writeProtoResponse(w, resp)
	case leapmuxv1connect.WorkerGitServiceCreateGitWorktreeProcedure:
		var in leapmuxv1.CreateGitWorktreeRequest
		if err := proto.Unmarshal(req.GetPayload(), &in); err != nil {
			_ = w.SendError(int32(codes.InvalidArgument), err.Error())
			return
		}
		d.mu.Lock()
		d.createReqs = append(d.createReqs, &in)
		d.mu.Unlock()
		writeProtoResponse(w, &leapmuxv1.CreateGitWorktreeResponse{
			WorktreePath: "/wt/" + in.GetBranch(),
			Branch:       in.GetBranch(),
			RepoRoot:     in.GetPath(),
		})
	case leapmuxv1connect.WorkerGitServiceRemoveGitWorktreeProcedure:
		var in leapmuxv1.RemoveGitWorktreeRequest
		if err := proto.Unmarshal(req.GetPayload(), &in); err != nil {
			_ = w.SendError(int32(codes.InvalidArgument), err.Error())
			return
		}
		d.mu.Lock()
		d.removedPaths = append(d.removedPaths, in.GetPath())
		d.removeReqs = append(d.removeReqs, &in)
		resp := d.removeResp
		d.mu.Unlock()
		if resp == nil {
			resp = &leapmuxv1.RemoveGitWorktreeResponse{}
		}
		writeProtoResponse(w, resp)
	case leapmuxv1connect.WorkerGitServiceInspectWorktreeRemovalProcedure:
		var in leapmuxv1.InspectWorktreeRemovalRequest
		if err := proto.Unmarshal(req.GetPayload(), &in); err != nil {
			_ = w.SendError(int32(codes.InvalidArgument), err.Error())
			return
		}
		d.mu.Lock()
		d.inspectedPaths = append(d.inspectedPaths, in.GetPath())
		d.mu.Unlock()
		if d.removalArrived != nil && d.branchArrived != nil {
			close(d.removalArrived)
			select {
			case <-d.branchArrived:
			case <-ctx.Done():
				_ = w.SendError(int32(codes.Canceled), ctx.Err().Error())
				return
			}
		}
		if d.removalErr != "" {
			_ = w.SendError(int32(codes.Internal), d.removalErr)
			return
		}
		blocked := d.removalBlocked
		if blocked == "" && len(d.removalForceReason) == 0 {
			blocked = "worktree is locked"
		}
		writeProtoResponse(w, &leapmuxv1.InspectWorktreeRemovalResponse{BlockedReason: blocked})
	case leapmuxv1connect.WorkerGitServiceInspectBranchDeletionProcedure:
		var in leapmuxv1.InspectBranchDeletionRequest
		if err := proto.Unmarshal(req.GetPayload(), &in); err != nil {
			_ = w.SendError(int32(codes.InvalidArgument), err.Error())
			return
		}
		if d.removalArrived != nil && d.branchArrived != nil {
			close(d.branchArrived)
			select {
			case <-d.removalArrived:
			case <-ctx.Done():
				_ = w.SendError(int32(codes.Canceled), ctx.Err().Error())
				return
			}
		}
		if d.branchErr != "" {
			_ = w.SendError(int32(codes.Internal), d.branchErr)
			return
		}
		state := d.inspectionState
		if state == nil {
			state = &leapmuxv1.BranchGitState{HasUncommittedChanges: true, Comparison: fixtureCommitComparison(upstreamComparison, proto.Int32(1))}
		}
		var verdict *leapmuxv1.WorktreeRemovalVerdict
		if d.removalBlocked != "" {
			verdict = &leapmuxv1.WorktreeRemovalVerdict{
				State: &leapmuxv1.WorktreeRemovalVerdict_BlockedReason{BlockedReason: d.removalBlocked},
			}
		} else if len(d.removalForceReason) > 0 {
			verdict = &leapmuxv1.WorktreeRemovalVerdict{
				State: &leapmuxv1.WorktreeRemovalVerdict_ForceRequired{
					ForceRequired: &leapmuxv1.WorktreeRemovalForceReasons{Reasons: d.removalForceReason},
				},
			}
		}
		writeProtoResponse(w, &leapmuxv1.InspectBranchDeletionResponse{
			IsWorktree:             true,
			WorktreePath:           in.GetPath(),
			BranchName:             "feat",
			GitState:               state,
			Branches:               d.switchBranches,
			WorktreeRemovalVerdict: verdict,
			CommitLoss:             d.commitLoss,
		})
	default:
		_ = w.SendError(int32(codes.Unimplemented), "unexpected method: "+req.GetMethod())
	}
}

func TestGitBranchInspectKeepsSwitchCandidatesInTheInspectionRecord(t *testing.T) {
	startSpawnIPC(t, &recordingHub{}, &worktreeTestDispatcher{
		switchBranches: []*leapmuxv1.GitBranchEntry{{Name: "main"}, {Name: "other"}},
	})
	t.Setenv(controlenv.WorkerIDVariable, "worker-A")
	t.Setenv(controlenv.WorkingDirVariable, "/wt/feat")

	ndjson := runControlText(t, "git", "branch", "inspect", "--format", "ndjson")
	require.Zero(t, ndjson.Code, ndjson.Stderr)
	var record struct {
		BranchName     string      `json:"branch_name"`
		SwitchBranches []gitBranch `json:"switch_branches"`
	}
	require.NoError(t, json.Unmarshal([]byte(ndjson.Stdout), &record), ndjson.Stdout)
	assert.Equal(t, "feat", record.BranchName)
	assert.Equal(t, []gitBranch{{Name: "main"}, {Name: "other"}}, record.SwitchBranches)

	tsv := runControlText(t, "git", "branch", "inspect", "--format", "tsv", "--fields", "branch_name,has_uncommitted_changes")
	require.Zero(t, tsv.Code, tsv.Stderr)
	assert.Equal(t, "branch_name\tfeat\nhas_uncommitted_changes\ttrue\n", tsv.Stdout)

	fullTSV := runControlText(t, "git", "branch", "inspect", "--format", "tsv")
	require.Zero(t, fullTSV.Code, fullTSV.Stderr)
	assert.Contains(t, fullTSV.Stdout, "switch_branches\t")
	assert.Contains(t, fullTSV.Stdout, "main")
	assert.Contains(t, fullTSV.Stdout, "other")
}

const (
	upstreamComparison      = leapmuxv1.GitCommitComparisonBasis_GIT_COMMIT_COMPARISON_BASIS_UPSTREAM
	fetchedOriginComparison = leapmuxv1.GitCommitComparisonBasis_GIT_COMMIT_COMPARISON_BASIS_FETCHED_ORIGIN
)

func fixtureCommitComparison(basis leapmuxv1.GitCommitComparisonBasis, count *int32) *leapmuxv1.GitCommitComparison {
	comparison := &leapmuxv1.GitCommitComparison{Basis: basis}
	if count == nil {
		comparison.Result = &leapmuxv1.GitCommitComparison_Unavailable{
			Unavailable: leapmuxv1.GitCommitComparisonFailure_GIT_COMMIT_COMPARISON_FAILURE_HISTORY,
		}
	} else {
		comparison.Result = &leapmuxv1.GitCommitComparison_AheadCount{AheadCount: *count}
	}
	return comparison
}

func TestGitInspectionPreservesCommitCountPresence(t *testing.T) {
	for _, tc := range []struct {
		name  string
		count *int32
	}{
		{"unavailable", nil},
		{"verified zero", proto.Int32(0)},
		{"positive", proto.Int32(2)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dispatcher := &worktreeTestDispatcher{inspectionState: &leapmuxv1.BranchGitState{
				Comparison: fixtureCommitComparison(upstreamComparison, tc.count),
			}}
			startSpawnIPC(t, &recordingHub{}, dispatcher)
			t.Setenv(controlenv.WorkerIDVariable, "worker-A")
			t.Setenv(controlenv.WorkingDirVariable, "/wt/feat")
			for _, args := range [][]string{{"git", "branch", "inspect"}, {"worktree", "inspect", "/wt/feat"}} {
				data := runControl(t, args...).Data(t)
				assert.Equal(t, "upstream", data["comparison_basis"], args)
				if tc.count == nil {
					assert.NotContains(t, data, "unpushed_commits", args)
					assert.Equal(t, "history", data["comparison_failure"], args)
				} else {
					assert.Equal(t, float64(*tc.count), data["unpushed_commits"], args)
				}
			}
		})
	}
}

func TestCloseGitFactsSeparateMissingUpstreamAndCommitCount(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		count *int32
		text  string
	}{
		{nil, "commit comparison unavailable because Git could not count commits"},
		{proto.Int32(0), "0 commits absent from fetched origin refs"},
		{proto.Int32(1), "1 commit absent from fetched origin refs"},
	} {
		state := &leapmuxv1.BranchGitState{
			UpstreamExists: true, RemoteBranchMissing: true, Comparison: fixtureCommitComparison(fetchedOriginComparison, tc.count),
		}
		msg := lastTabPromptMessage(&leapmuxv1.InspectLastTabCloseResponse{GitState: state})
		assert.Contains(t, msg, "missing upstream ref")
		assert.Contains(t, msg, tc.text)
		assert.Contains(t, dirtyStateParts(state), "missing upstream ref")
		assert.Contains(t, dirtyStateParts(state), tc.text)
	}
}

func (d *worktreeTestDispatcher) calledMethods() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]string(nil), d.methods...)
}

func TestWorktreeCommandsPreserveUnicodeRefs(t *testing.T) {
	disp := &worktreeTestDispatcher{}
	startSpawnIPC(t, &recordingHub{workers: workerRows("worker-A")}, disp)
	t.Setenv(controlenv.WorkerIDVariable, "worker-A")
	t.Setenv(controlenv.WorkingDirVariable, "/repo")
	const branch = "\u2003topic\u00a0"
	runControl(t, "worktree", "create", branch, "--base", "origin/"+branch).Data(t)
	require.Len(t, disp.createReqs, 1)
	assert.Equal(t, branch, disp.createReqs[0].Branch)
	assert.Equal(t, "origin/"+branch, disp.createReqs[0].BaseBranch)
	for i, action := range []string{"get", "inspect", "remove"} {
		runControl(t, "worktree", action, "branch:"+branch).Data(t)
		require.Len(t, disp.getReqs, i+1)
		assert.Equal(t, branch, disp.getReqs[i].GetSelector().GetBranch(), action)
	}
}

func TestWorktreeCommands_ValidateEmptySelectorsBeforeDialing(t *testing.T) {
	cases := []struct {
		name string
		args []string
	}{
		{name: "worktree get blank branch selector", args: []string{"worktree", "get", "branch:   "}},
		{name: "worktree get empty selector", args: []string{"worktree", "get", ""}},
		{name: "worktree get blank selector", args: []string{"worktree", "get", "   "}},
		{name: "worktree inspect empty path", args: []string{"worktree", "inspect", ""}},
		{name: "worktree inspect blank path", args: []string{"worktree", "inspect", "   "}},
		{name: "worktree inspect blank path selector", args: []string{"worktree", "inspect", "path:   "}},
		{name: "worktree inspect blank branch selector", args: []string{"worktree", "inspect", "branch:   "}},
		{name: "worktree remove blank branch selector", args: []string{"worktree", "remove", "branch:   "}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			hub := &recordingHub{workers: workerRows("worker-A")}
			disp := &worktreeTestDispatcher{}
			startSpawnIPC(t, hub, disp)
			t.Setenv(controlenv.WorkerIDVariable, "worker-A")
			t.Setenv(controlenv.WorkingDirVariable, "/repo")

			runControl(t, tc.args...).requireFailure(t, cli.CodeUsage)
			assert.Empty(t, hub.called(), "local validation must fail before dialing the hub")
			assert.Empty(t, disp.calledMethods(), "local validation must fail before dialing the worker")
		})
	}
}

func TestWorktreeGet_AmbiguityOnOmittedSelectorReportsSelf(t *testing.T) {
	disp := &worktreeTestDispatcher{
		getResp: &leapmuxv1.GetGitWorktreeResponse{
			AmbiguousPaths: []string{"/wt/b", "/wt/a"},
		},
	}
	startSpawnIPC(t, &recordingHub{workers: workerRows("worker-A")}, disp)
	t.Setenv(controlenv.WorkerIDVariable, "worker-A")

	failure := runControl(t, "worktree", "get").requireFailure(t, cli.CodeAmbiguousTarget)
	assert.Equal(t, `worktree selector "self" matches 2 checkouts`, failure.Message)
	assert.Equal(t, []string{"give one of the path selectors"}, failure.Hints)
	assert.Equal(t, []cli.Candidate{
		{ID: "path:/wt/a", Kind: "worktree"},
		{ID: "path:/wt/b", Kind: "worktree"},
	}, failure.Candidates)
}

func TestWorktreeCommands_UnifiedAmbiguityFormatting(t *testing.T) {
	cases := []struct {
		name string
		args []string
	}{
		{name: "get", args: []string{"worktree", "get", "branch:feat", "--dir", "/repo"}},
		{name: "remove", args: []string{"worktree", "remove", "branch:feat", "--dir", "/repo"}},
		{name: "inspect", args: []string{"worktree", "inspect", "branch:feat", "--dir", "/repo"}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			disp := &worktreeTestDispatcher{
				getResp: &leapmuxv1.GetGitWorktreeResponse{
					AmbiguousPaths: []string{"/wt/zeta", "/wt/alpha"},
				},
			}
			startSpawnIPC(t, &recordingHub{workers: workerRows("worker-A")}, disp)
			t.Setenv(controlenv.WorkerIDVariable, "worker-A")

			failure := runControl(t, tc.args...).requireFailure(t, cli.CodeAmbiguousTarget)
			assert.Equal(t, `worktree selector "branch:feat" matches 2 checkouts`, failure.Message)
			assert.Equal(t, []string{"give one of the path selectors"}, failure.Hints)
			assert.Equal(t, []cli.Candidate{
				{ID: "path:/wt/alpha", Kind: "worktree"},
				{ID: "path:/wt/zeta", Kind: "worktree"},
			}, failure.Candidates)
			assert.Empty(t, disp.removedPaths)
			assert.Empty(t, disp.inspectedPaths)
		})
	}
}

func TestWorktreeRemoveAndInspect_BranchSelectorSharesOneChannel(t *testing.T) {
	t.Run("remove", func(t *testing.T) {
		disp := &worktreeTestDispatcher{}
		hub := &recordingHub{workers: []*leapmuxv1.Worker{{Id: "worker-A", Online: true}}}
		h := startHubChannelHarness(t, hub, disp)
		h.dispatcher.Handle(leapmuxv1connect.WorkerGitServiceGetGitWorktreeProcedure, channel.Registration{}, disp.DispatchWith)

		data := runControl(t, "worktree", "remove", "branch:feat", "--dir", "/repo", "--hub", h.url, "--worker", "worker-A").Data(t)
		assert.Equal(t, 1, h.channelOpens(), "branch resolution and removal must share one E2EE channel")
		assert.Equal(t, "/wt/feat", data["path"])
		assert.Equal(t, true, data["removed"])
		assert.Equal(t, []string{"/wt/feat"}, disp.removedPaths)
	})

	t.Run("inspect", func(t *testing.T) {
		disp := &worktreeTestDispatcher{}
		hub := &recordingHub{workers: []*leapmuxv1.Worker{{Id: "worker-A", Online: true}}}
		h := startHubChannelHarness(t, hub, disp)
		h.dispatcher.Handle(leapmuxv1connect.WorkerGitServiceGetGitWorktreeProcedure, channel.Registration{}, disp.DispatchWith)
		h.dispatcher.Handle(leapmuxv1connect.WorkerGitServiceInspectWorktreeRemovalProcedure, channel.Registration{}, disp.DispatchWith)
		h.dispatcher.Handle(leapmuxv1connect.WorkerGitServiceInspectBranchDeletionProcedure, channel.Registration{}, disp.DispatchWith)

		data := runControl(t, "worktree", "inspect", "branch:feat", "--dir", "/repo", "--hub", h.url, "--worker", "worker-A").Data(t)
		assert.Equal(t, 1, h.channelOpens(), "branch resolution and inspect RPCs must share one E2EE channel")
		assert.Equal(t, "/wt/feat", data["path"])
		assert.Equal(t, "worktree is locked", data["removal_blocked_reason"])
		assert.Equal(t, float64(1), data["unpushed_commits"])
		assert.Equal(t, []string{"/wt/feat"}, disp.inspectedPaths)
	})
}

func TestWorktreeRemoveAndInspect_NotFoundBranchSelectorStopsBeforeMutationOrInspect(t *testing.T) {
	cases := []struct {
		name string
		args []string
	}{
		{name: "remove", args: []string{"worktree", "remove", "branch:missing", "--dir", "/repo"}},
		{name: "inspect", args: []string{"worktree", "inspect", "branch:missing", "--dir", "/repo"}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			disp := &worktreeTestDispatcher{
				getResp: &leapmuxv1.GetGitWorktreeResponse{},
			}
			startSpawnIPC(t, &recordingHub{workers: workerRows("worker-A")}, disp)
			t.Setenv(controlenv.WorkerIDVariable, "worker-A")

			failure := runControl(t, tc.args...).requireFailure(t, cli.CodeNotFound)
			assert.Equal(t, `no worktree matches "branch:missing"`, failure.Message)
			assert.Empty(t, disp.removedPaths)
			assert.Empty(t, disp.inspectedPaths)
			assert.Equal(t, []string{leapmuxv1connect.WorkerGitServiceGetGitWorktreeProcedure}, disp.calledMethods())
		})
	}
}

func TestRunGitWorktreeInspect_RunsInspectRPCsConcurrentlyAndPropagatesErrors(t *testing.T) {
	t.Run("runs removal and branch inspection concurrently on one channel", func(t *testing.T) {
		disp := &worktreeTestDispatcher{
			removalArrived: make(chan struct{}),
			branchArrived:  make(chan struct{}),
		}
		hub := &recordingHub{workers: []*leapmuxv1.Worker{{Id: "worker-A", Online: true}}}
		h := startHubChannelHarness(t, hub, disp)
		h.dispatcher.Handle(leapmuxv1connect.WorkerGitServiceInspectWorktreeRemovalProcedure, channel.Registration{}, disp.DispatchWith)
		h.dispatcher.Handle(leapmuxv1connect.WorkerGitServiceInspectBranchDeletionProcedure, channel.Registration{}, disp.DispatchWith)

		data := runControl(t, "worktree", "inspect", "/wt/feat", "--hub", h.url, "--worker", "worker-A").Data(t)
		assert.Equal(t, 1, h.channelOpens())
		assert.Equal(t, "/wt/feat", data["path"])
		assert.Equal(t, "worktree is locked", data["removal_blocked_reason"])
		assert.Equal(t, float64(1), data["unpushed_commits"])
		assert.Equal(t, []string{"/wt/feat"}, disp.inspectedPaths)
	})

	t.Run("propagates InspectWorktreeRemoval error", func(t *testing.T) {
		disp := &worktreeTestDispatcher{removalErr: "removal inspection failed"}
		startSpawnIPC(t, &recordingHub{workers: workerRows("worker-A")}, disp)
		t.Setenv(controlenv.WorkerIDVariable, "worker-A")

		failure := runControl(t, "worktree", "inspect", "/wt/feat").requireFailure(t, cli.CodeInternal)
		assert.Contains(t, failure.Message, "removal inspection failed")
	})

	t.Run("propagates InspectBranchDeletion error", func(t *testing.T) {
		disp := &worktreeTestDispatcher{branchErr: "branch inspection failed"}
		startSpawnIPC(t, &recordingHub{workers: workerRows("worker-A")}, disp)
		t.Setenv(controlenv.WorkerIDVariable, "worker-A")

		failure := runControl(t, "worktree", "inspect", "/wt/feat").requireFailure(t, cli.CodeInternal)
		assert.Contains(t, failure.Message, "branch inspection failed")
	})

	t.Run("omits removal_force_reasons when removal_blocked_reason is present and includes force reasons in git branch inspect", func(t *testing.T) {
		disp := &worktreeTestDispatcher{
			removalBlocked:     "worktree is locked",
			removalForceReason: []string{`Initialized submodule "vendor/lib" (its contents were not inspected)`},
		}
		startSpawnIPC(t, &recordingHub{workers: workerRows("worker-A")}, disp)
		t.Setenv(controlenv.WorkerIDVariable, "worker-A")

		wtData := runControl(t, "worktree", "inspect", "/wt/feat").Data(t)
		assert.Equal(t, "worktree is locked", wtData["removal_blocked_reason"])
		_, hasForce := wtData["removal_force_reasons"]
		assert.False(t, hasForce, "worktree inspect must omit removal_force_reasons when a hard block exists")

		dispForce := &worktreeTestDispatcher{
			removalForceReason: []string{`Initialized submodule "vendor/lib" (its contents were not inspected)`},
		}
		startSpawnIPC(t, &recordingHub{workers: workerRows("worker-A")}, dispForce)
		t.Setenv(controlenv.WorkerIDVariable, "worker-A")
		brData := runControl(t, "git", "branch", "inspect", "--dir", "/wt/feat").Data(t)
		assert.Equal(t, []any{`Initialized submodule "vendor/lib" (its contents were not inspected)`}, brData["worktree_removal_force_reasons"])
	})
}

func TestRunGitWorktreeInspect_OmittedPathUsesDirFlag(t *testing.T) {
	disp := &worktreeTestDispatcher{}
	startSpawnIPC(t, &recordingHub{workers: workerRows("worker-A")}, disp)
	t.Setenv(controlenv.WorkerIDVariable, "worker-A")
	t.Setenv(controlenv.WorkingDirVariable, "")

	data := runControl(t, "worktree", "inspect", "--dir", "/wt/feat").Data(t)
	assert.Equal(t, "/wt/feat", data["path"])
	assert.Equal(t, "worktree is locked", data["removal_blocked_reason"])
	assert.Equal(t, float64(1), data["unpushed_commits"])
	assert.Equal(t, []string{"/wt/feat"}, disp.inspectedPaths)
}

func TestWorktreeCreate_OptionalDirUsesTabOrLocalCwdAndRefusesOtherWorker(t *testing.T) {
	cwd, err := os.Getwd()
	require.NoError(t, err)

	t.Run("defaults --dir to tab working dir", func(t *testing.T) {
		disp := &worktreeTestDispatcher{}
		startSpawnIPC(t, &recordingHub{workers: workerRows("worker-A")}, disp)
		t.Setenv(controlenv.WorkerIDVariable, "worker-A")
		t.Setenv(controlenv.WorkingDirVariable, "/tab/repo")

		data := runControl(t, "worktree", "create", "feat/x").Data(t)
		assert.Equal(t, "/wt/feat/x", data["path"])
		require.Len(t, disp.createReqs, 1)
		assert.Equal(t, "/tab/repo", disp.createReqs[0].GetPath())
	})

	t.Run("falls back to local CWD over IPC when tab working dir is unset", func(t *testing.T) {
		disp := &worktreeTestDispatcher{}
		startSpawnIPC(t, &recordingHub{workers: workerRows("worker-A")}, disp)
		t.Setenv(controlenv.WorkerIDVariable, "worker-A")
		t.Setenv(controlenv.WorkingDirVariable, "")
		require.NoError(t, os.Unsetenv(controlenv.WorkingDirVariable))

		data := runControl(t, "worktree", "create", "feat/y").Data(t)
		assert.Equal(t, "/wt/feat/y", data["path"])
		require.Len(t, disp.createReqs, 1)
		assert.Equal(t, cwd, disp.createReqs[0].GetPath())

		getData := runControl(t, "worktree", "get", "branch:feat").Data(t)
		assert.Equal(t, "/wt/feat", getData["path"])
		require.Len(t, disp.getReqs, 1)
		assert.Equal(t, cwd, disp.getReqs[0].GetRepoDir())
	})

	t.Run("refuses omitted --dir when targeting another worker", func(t *testing.T) {
		disp := &worktreeTestDispatcher{}
		startSpawnIPC(t, &recordingHub{workers: workerRows("worker-A", "worker-B")}, disp)
		t.Setenv(controlenv.WorkerIDVariable, "worker-A")
		t.Setenv(controlenv.WorkingDirVariable, "/tab/repo")

		f := runControl(t, "worktree", "create", "feat/z", "--worker", "worker-B").requireFailure(t, cli.CodeUsage)
		assert.Contains(t, f.Message, "--dir is required when targeting another Worker")
		assert.Empty(t, disp.createReqs)
	})
}

func TestGitWorktreeBranch_RemoteHubNeverLeaksTabWorkingDir(t *testing.T) {
	for _, tc := range []struct {
		name string
		args []string
	}{
		{name: "worktree get", args: []string{"worktree", "get", "branch:feat"}},
		{name: "worktree remove", args: []string{"worktree", "remove", "branch:feat"}},
		{name: "worktree inspect", args: []string{"worktree", "inspect", "branch:feat"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			disp := &worktreeTestDispatcher{}
			hub := &recordingHub{workers: []*leapmuxv1.Worker{{Id: "worker-A", Online: true}}}
			h := startHubChannelHarness(t, hub, disp)
			h.dispatcher.Handle(leapmuxv1connect.WorkerGitServiceGetGitWorktreeProcedure, channel.Registration{}, disp.DispatchWith)
			t.Setenv(controlenv.SocketVariable, "unix:/tmp/tab-sock")
			t.Setenv(controlenv.TokenVariable, "tok")
			t.Setenv(controlenv.WorkerIDVariable, "worker-A")
			t.Setenv(controlenv.WorkingDirVariable, "/local/tab")

			args := append(append([]string(nil), tc.args...), "--hub", h.url, "--worker", "worker-A")
			f := runControl(t, args...).requireFailure(t, cli.CodeUsage)
			assert.Contains(t, f.Message, "branch selection requires --dir on the selected Worker")
			assert.Equal(t, 0, h.channelOpens())
			assert.Empty(t, disp.calledMethods())
		})
	}
}

func (d *worktreeTestDispatcher) recordedRemoveReqs() []*leapmuxv1.RemoveGitWorktreeRequest {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]*leapmuxv1.RemoveGitWorktreeRequest(nil), d.removeReqs...)
}

// startWorktreeRemoveWorker serves the worktree commands of worker-A, the
// Worker of the calling tab, from disp.
func startWorktreeRemoveWorker(t *testing.T, disp *worktreeTestDispatcher) {
	t.Helper()
	startSpawnIPC(t, &recordingHub{workers: workerRows("worker-A")}, disp)
	t.Setenv(controlenv.WorkerIDVariable, "worker-A")
}

func TestWorktreeRemoveSendsKeepBranch(t *testing.T) {
	disp := &worktreeTestDispatcher{}
	startWorktreeRemoveWorker(t, disp)

	for _, flags := range [][]string{nil, {"--keep-branch"}, {"--force"}} {
		runControl(t, append([]string{"worktree", "remove", "/wt/x"}, flags...)...).Data(t)
	}

	reqs := disp.recordedRemoveReqs()
	require.Len(t, reqs, 3)
	for i, want := range []struct{ keepBranch, force bool }{{false, false}, {true, false}, {false, true}} {
		assert.Equal(t, "/wt/x", reqs[i].GetPath())
		assert.Equal(t, want.keepBranch, reqs[i].GetKeepBranch(), "request %d", i)
		assert.Equal(t, want.force, reqs[i].GetForce(), "request %d", i)
	}
}

func TestWorktreeRemoveReportsTheBranch(t *testing.T) {
	t.Run("a deleted branch", func(t *testing.T) {
		disp := &worktreeTestDispatcher{removeResp: &leapmuxv1.RemoveGitWorktreeResponse{
			BranchCleanup: &leapmuxv1.WorktreeBranchCleanup{BranchName: "x"},
		}}
		startWorktreeRemoveWorker(t, disp)

		data := runControl(t, "worktree", "remove", "/wt/x").Data(t)

		assert.Equal(t, "x", data["branch"])
		assert.Equal(t, "deleted", data["branch_removal"])
		assert.NotContains(t, data, "branch_kept_reason")
	})
	t.Run("a kept branch", func(t *testing.T) {
		const reason = "The branch moved to another commit before the Worker could delete it."
		disp := &worktreeTestDispatcher{removeResp: &leapmuxv1.RemoveGitWorktreeResponse{
			BranchCleanup: &leapmuxv1.WorktreeBranchCleanup{BranchName: "x", KeptReason: reason},
		}}
		startWorktreeRemoveWorker(t, disp)

		out := runControl(t, "worktree", "remove", "/wt/x")

		assert.Equal(t, cli.ExitFailure, out.Code, "a kept branch fails the command")
		var env struct {
			Data map[string]any `json:"data"`
		}
		require.NoError(t, json.Unmarshal([]byte(out.Stdout), &env), "stdout: %s", out.Stdout)
		assert.Equal(t, true, env.Data["removed"])
		assert.Equal(t, "x", env.Data["branch"])
		assert.Equal(t, "kept", env.Data["branch_removal"])
		assert.Equal(t, reason, env.Data["branch_kept_reason"])
	})
	t.Run("no branch step", func(t *testing.T) {
		disp := &worktreeTestDispatcher{}
		startWorktreeRemoveWorker(t, disp)

		data := runControl(t, "worktree", "remove", "/wt/x", "--keep-branch").Data(t)

		assert.NotContains(t, data, "branch")
		assert.NotContains(t, data, "branch_removal")
	})
}

func TestWorktreeRemoveRefusesDeleteBranch(t *testing.T) {
	disp := &worktreeTestDispatcher{}
	startWorktreeRemoveWorker(t, disp)

	failure := runControl(t, "worktree", "remove", "/wt/x", "--delete-branch").requireFailure(t, cli.CodeUsage)

	assert.Contains(t, failure.Message, "delete-branch")
	assert.Empty(t, disp.recordedRemoveReqs())
}

func TestWorktreeInspectReportsForceReasonsInJSONAndText(t *testing.T) {
	reasons := []string{
		"The worktree has uncommitted or untracked changes",
		`Initialized submodule "vendor/lib" (its contents were not inspected)`,
	}
	disp := &worktreeTestDispatcher{removalForceReason: reasons}
	startWorktreeRemoveWorker(t, disp)

	data := runControl(t, "worktree", "inspect", "/wt/sub").Data(t)
	assert.NotContains(t, data, "removal_blocked_reason")
	assert.Equal(t, []any{reasons[0], reasons[1]}, data["removal_force_reasons"])

	text := runControlText(t, "worktree", "inspect", "/wt/sub")
	require.Equal(t, cli.ExitOK, text.Code, text.Stderr)
	assert.Contains(t, text.Stdout, reasons[0])
	assert.Contains(t, text.Stdout, reasons[1])
}

func TestGitWorktreeInspectVerboseSharesOneChannel(t *testing.T) {
	for _, activityError := range []bool{false, true} {
		t.Run(map[bool]string{false: "activity", true: "warning"}[activityError], func(t *testing.T) {
			const path = "~/checkout with spaces"
			disp := &worktreeTestDispatcher{}
			hub := &recordingHub{workers: workerRows("worker-A")}
			h := startHubChannelHarness(t, hub, disp)
			h.dispatcher.Handle(leapmuxv1connect.WorkerGitServiceInspectWorktreeRemovalProcedure, channel.Registration{}, disp.DispatchWith)
			h.dispatcher.Handle(leapmuxv1connect.WorkerGitServiceInspectBranchDeletionProcedure, channel.Registration{}, disp.DispatchWith)
			h.dispatcher.Handle(leapmuxv1connect.WorkerDevelopmentServiceInspectWorktreeActivityProcedure, channel.Registration{},
				func(_ context.Context, _ channel.Caller, req *leapmuxv1.InnerRpcRequest, w channel.ResponseWriter) {
					var in leapmuxv1.InspectWorktreeActivityRequest
					if err := proto.Unmarshal(req.GetPayload(), &in); err != nil || in.Path != path {
						_ = w.SendError(int32(codes.InvalidArgument), "incorrect activity path")
						return
					}
					if activityError {
						_ = w.SendError(int32(codes.Unavailable), "activity temporarily unavailable")
						return
					}
					writeProtoResponse(w, &leapmuxv1.InspectWorktreeActivityResponse{Processes: []string{"42 worker-process"}})
				})
			data := runControl(t, "worktree", "inspect", "--verbose", "--dir", path, "--hub", h.url, "--worker", "id:worker-A").Data(t)
			require.Equal(t, 1, h.channelOpens())
			require.Equal(t, path, data["path"])
			activity, ok := data["activity"].(map[string]any)
			require.True(t, ok, "%v", data)
			if activityError {
				require.Contains(t, activity["warnings"].([]any)[0], "activity temporarily unavailable")
			} else {
				require.Equal(t, []any{"42 worker-process"}, activity["processes"])
			}
		})
	}
}
