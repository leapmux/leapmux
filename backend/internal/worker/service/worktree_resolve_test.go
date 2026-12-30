package service

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"testing"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/authscope"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/channel"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/leapmux/leapmux/internal/worker/terminal"
	"github.com/leapmux/leapmux/util/pathutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"
)

func branchWorktreeSelector(branch string) *leapmuxv1.GitWorktreeSelector {
	return &leapmuxv1.GitWorktreeSelector{Selector: &leapmuxv1.GitWorktreeSelector_Branch{Branch: branch}}
}

func TestReadTabWorktreeSelectionRefusesAZeroOwner(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	selection, err := svc.readTabWorktreeSelection(t.Context(), leapmuxv1.TabType_TAB_TYPE_TERMINAL, "terminal", userid.UserID{})
	require.ErrorIs(t, err, errCreationOwnerMissing)
	assert.Nil(t, selection)
}

func TestOpenGitWorkingDirWhitespaceAndErrorField(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	resolved, err := svc.openGitWorkingDir("   ", nil, channel.Caller{})
	require.NoError(t, err)
	assert.Equal(t, svc.HomeDir, resolved)
	_, err = svc.openGitWorkingDir("relative/path", nil, channel.Caller{})
	require.ErrorContains(t, err, "working_dir")
}

func TestResolveGitWorktreeMatchesAnExactAttachedBranchInOneRepo(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	repo, otherRepo := initRepo(t), initRepo(t)
	parent := t.TempDir()
	const branch = "origin/Feature"
	path, otherPath := filepath.Join(parent, "checkout"), filepath.Join(parent, "other")
	run(t, repo, "git", "worktree", "add", "-b", branch, path)
	run(t, otherRepo, "git", "worktree", "add", "-b", branch, otherPath)
	run(t, repo, "git", "branch", "unplaced")
	run(t, repo, "git", "worktree", "lock", "--reason", "reserve the checkout", path)
	info, entry, err := svc.resolveGitWorktree(t.Context(), repo, branchWorktreeSelector(branch))
	require.NoError(t, err)
	assert.Equal(t, pathutil.Canonicalize(repo), info.RepoRoot)
	assert.Equal(t, pathutil.Canonicalize(path), entry.Path)
	assert.Equal(t, branch, entry.Branch)
	assert.False(t, entry.IsMain)
	assert.True(t, entry.Locked)
	assert.Equal(t, "reserve the checkout", entry.LockReason)
	_, qualified, err := svc.resolveGitWorktree(t.Context(), repo, branchWorktreeSelector("refs/heads/"+branch))
	require.NoError(t, err)
	assert.Equal(t, entry, qualified)
	for _, branch := range []string{"origin/feature", "missing", "unplaced"} {
		_, _, err := svc.resolveGitWorktree(t.Context(), repo, branchWorktreeSelector(branch))
		assert.ErrorIs(t, err, errGitWorktreeNotFound)
	}
	_, _, err = svc.resolveGitWorktree(t.Context(), otherRepo, useWorktreePathSetup(path).GetUseWorktree())
	assert.ErrorIs(t, err, errGitWorktreeNotFound)
}

func TestResolveGitWorktreeRefusesMultipleCheckoutsOfABranch(t *testing.T) {
	t.Parallel()
	svc, dispatcher, writer := setupTestService(t)
	repo := initRepo(t)
	parent := t.TempDir()
	pathA, pathZ := filepath.Join(parent, "a"), filepath.Join(parent, "z")
	run(t, repo, "git", "worktree", "add", "-b", "duplicate", pathZ)
	run(t, repo, "git", "worktree", "add", "--force", pathA, "duplicate")
	_, _, err := svc.resolveGitWorktree(t.Context(), repo, branchWorktreeSelector("duplicate"))
	require.ErrorIs(t, err, errGitWorktreeAmbiguous)
	assert.Contains(t, err.Error(), strconv.Quote("path:"+pathutil.Canonicalize(pathA))+", "+strconv.Quote("path:"+pathutil.Canonicalize(pathZ)))
	dispatch(dispatcher, leapmuxv1connect.WorkerGitServiceGetGitWorktreeProcedure, &leapmuxv1.GetGitWorktreeRequest{
		RepoDir: repo, Target: &leapmuxv1.GetGitWorktreeRequest_Selector{Selector: branchWorktreeSelector("duplicate")},
	}, writer)
	requireOK(t, writer)
	var response leapmuxv1.GetGitWorktreeResponse
	require.NoError(t, proto.Unmarshal(writer.responses[0].GetPayload(), &response))
	assert.Nil(t, response.GetWorktree())
	assert.Equal(t, []string{pathutil.Canonicalize(pathA), pathutil.Canonicalize(pathZ)}, response.GetAmbiguousPaths())
}

func TestResolveGitWorktreeReusesTheReportedBareRepository(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	bare, checkout := newBareCheckout(t, "bare-worktrees.git")
	info, entry, err := svc.resolveGitWorktree(t.Context(), "", useWorktreePathSetup(checkout).GetUseWorktree())
	require.NoError(t, err)
	require.Equal(t, bare, info.RepoRoot)
	assert.Equal(t, checkout, entry.Path)
	_, byBranch, err := svc.resolveGitWorktree(t.Context(), info.RepoRoot, branchWorktreeSelector("refs/heads/main"))
	require.NoError(t, err)
	assert.Equal(t, entry, byBranch)
}

func TestWorktreeBranchSetupPreservesTheCheckoutAndItsAttachedRef(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	repo := initRepo(t)
	path := filepath.Join(t.TempDir(), "checkout")
	run(t, repo, "git", "worktree", "add", "-b", "selected", path)
	selector := branchWorktreeSelector("refs/heads/selected")
	setup := &leapmuxv1.GitSetup{Mode: &leapmuxv1.GitSetup_UseWorktree{UseWorktree: selector}}
	_, err := svc.openGitWorkingDir(repo, setup, channel.Caller{})
	require.ErrorIs(t, err, errGitWorktreeReadScope)
	plan, err := svc.validateGitMode(t.Context(), repo, setup)
	require.NoError(t, err)
	require.Equal(t, "selected", plan.SelectedWorktree.RequiredBranch)
	unchanged, err := svc.executeGitMode(t.Context(), plan)
	require.NoError(t, err)
	require.Equal(t, pathutil.Canonicalize(path), unchanged.WorkingDir)

	run(t, path, "git", "switch", "-c", "replacement")
	_, err = svc.executeGitMode(t.Context(), plan)
	require.ErrorIs(t, err, errSelectedWorktreeChanged)
	byPath, err := svc.validateGitMode(t.Context(), repo, useWorktreePathSetup(path))
	require.NoError(t, err)
	assert.Empty(t, byPath.SelectedWorktree.RequiredBranch)
	require.Equal(t, plan.SelectedWorktree.paths(), byPath.SelectedWorktree.paths())
	require.Equal(t, plan.SelectedWorktree.RegistrationToken, byPath.SelectedWorktree.RegistrationToken)
}

func TestGetGitWorktreeSelfUsesTheAuthenticatedTabDirectory(t *testing.T) {
	t.Parallel()
	svc, dispatcher, writer := setupTestService(t)
	repo := initRepo(t)
	path := filepath.Join(t.TempDir(), "detached")
	run(t, repo, "git", "worktree", "add", "--detach", path)
	child := filepath.Join(path, "project", "subdir")
	require.NoError(t, os.MkdirAll(child, 0o755))
	require.NoError(t, svc.Queries.UpsertTerminal(t.Context(), db.UpsertTerminalParams{
		ID: "worktree-self", WorkingDir: child, Cols: 80, Rows: 24, Screen: []byte{},
	}))
	request := &leapmuxv1.GetGitWorktreeRequest{Target: &leapmuxv1.GetGitWorktreeRequest_Self{Self: true}}
	dispatchFromTab(dispatcher, "worktree-self", leapmuxv1connect.WorkerGitServiceGetGitWorktreeProcedure, request, writer)
	requireOK(t, writer)
	var response leapmuxv1.GetGitWorktreeResponse
	require.NoError(t, proto.Unmarshal(writer.responses[0].GetPayload(), &response))
	assert.Equal(t, pathutil.Canonicalize(path), response.GetWorktree().GetPath())
	assert.Empty(t, response.GetWorktree().GetBranch())
	assert.False(t, response.GetWorktree().GetIsMain())
	assert.Equal(t, pathutil.Canonicalize(repo), response.GetRepoRoot())
	request.RepoDir = repo
	conflict := newTestWriter()
	dispatchFromTab(dispatcher, "worktree-self", leapmuxv1connect.WorkerGitServiceGetGitWorktreeProcedure, request, conflict)
	assert.Contains(t, requireInvalidArgument(t, conflict), "calling tab")
	request.RepoDir = ""
	noTab := newTestWriter()
	dispatch(dispatcher, leapmuxv1connect.WorkerGitServiceGetGitWorktreeProcedure, request, noTab)
	assert.Contains(t, requireInvalidArgument(t, noTab), "calling tab")
	relayed := channel.LocalAgentCaller(userid.MustNew("user-1"))
	relayed.SourceTabID = "worktree-self"
	relayed.RelayWorkerID = "other-worker"
	payload, err := proto.Marshal(request)
	require.NoError(t, err)
	remote := newTestWriter()
	dispatchTestRequest(dispatcher, t.Context(), relayed, &leapmuxv1.InnerRpcRequest{
		Method: leapmuxv1connect.WorkerGitServiceGetGitWorktreeProcedure, Payload: payload,
	}, remote)
	assert.Contains(t, requireInvalidArgument(t, remote), "calling tab")
}

func TestGetGitWorktreeSelfReportsNoCheckoutOutsideGit(t *testing.T) {
	t.Parallel()
	svc, dispatcher, writer := setupTestService(t)
	require.NoError(t, svc.Queries.UpsertTerminal(t.Context(), db.UpsertTerminalParams{
		ID: "outside-git", WorkingDir: t.TempDir(), Cols: 80, Rows: 24, Screen: []byte{},
	}))
	dispatchFromTab(dispatcher, "outside-git", leapmuxv1connect.WorkerGitServiceGetGitWorktreeProcedure,
		&leapmuxv1.GetGitWorktreeRequest{Target: &leapmuxv1.GetGitWorktreeRequest_Self{Self: true}}, writer)
	require.Empty(t, writer.responses)
	require.Len(t, writer.errors, 1)
	assert.Equal(t, int32(codes.NotFound), writer.errors[0].code)
}

func TestOpenTerminalByWorktreeBranchRequiresGitRead(t *testing.T) {
	t.Parallel()
	svc, dispatcher, writer := setupTestService(t)
	scopes := authscope.MustNew(leapmuxv1.Scope_SCOPE_TERMINAL_WRITE, leapmuxv1.Scope_SCOPE_WORKSPACE_WRITE, leapmuxv1.Scope_SCOPE_WORKER_READ)
	dispatchScoped(dispatcher, scopes, leapmuxv1connect.WorkerTerminalServiceOpenTerminalProcedure, &leapmuxv1.OpenTerminalRequest{
		Target:     &leapmuxv1.OpenTerminalRequest_Creation{Creation: creationIntent("worktree-no-git-read")},
		WorkingDir: initRepo(t),
		GitSetup:   &leapmuxv1.GitSetup{Mode: &leapmuxv1.GitSetup_UseWorktree{UseWorktree: branchWorktreeSelector("selected")}},
	}, writer)
	require.Empty(t, writer.responses)
	require.Len(t, writer.errors, 1)
	assert.Equal(t, int32(codes.PermissionDenied), writer.errors[0].code)
	assert.Contains(t, writer.errors[0].message, "branch selection requires git:read")
	assert.Zero(t, countTerminalRows(t, svc))
}

func TestOpenAgentByWorktreeBranchRequiresGitRead(t *testing.T) {
	t.Parallel()
	svc, dispatcher, writer := setupTestService(t)
	scopes := authscope.MustNew(leapmuxv1.Scope_SCOPE_AGENT_WRITE, leapmuxv1.Scope_SCOPE_WORKSPACE_WRITE, leapmuxv1.Scope_SCOPE_WORKER_READ)
	dispatchScoped(dispatcher, scopes, leapmuxv1connect.WorkerAgentServiceOpenAgentProcedure, &leapmuxv1.OpenAgentRequest{
		Creation: creationIntent("agent-no-git-read"),
		Launch: &leapmuxv1.AgentLaunch{
			AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
			WorkingDir:    initRepo(t),
			GitSetup:      &leapmuxv1.GitSetup{Mode: &leapmuxv1.GitSetup_UseWorktree{UseWorktree: branchWorktreeSelector("selected")}},
		},
	}, writer)
	require.Empty(t, writer.responses)
	require.Len(t, writer.errors, 1)
	assert.Equal(t, int32(codes.PermissionDenied), writer.errors[0].code)
	assert.Contains(t, writer.errors[0].message, "branch selection requires git:read")
	assert.Zero(t, countAgentRows(t, svc))
}

func TestTerminalLaunchRechecksTheSelectedWorktreeBranch(t *testing.T) {
	t.Parallel()
	for _, beforeFirstLaunch := range []bool{true, false} {
		name := "restart"
		if beforeFirstLaunch {
			name = "first launch"
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ctx := testutil.WallClockContext(t)
			clock := testutil.NewQuartzMock(t)
			resizeStart, resizeStop := testutil.NewTimerTraps(t, clock, startupPendingResizeTimerTag)
			svc, dispatcher, writer := setupTestService(t, withClock(clock))
			spawned := make(chan string, 1)
			svc.startTerminalFn = func(_ context.Context, opts terminal.Options, _ terminal.OutputHandler, _ terminal.ExitHandler) error {
				spawned <- opts.WorkingDir
				return nil
			}
			repo := initRepo(t)
			path := filepath.Join(t.TempDir(), "checkout")
			run(t, repo, "git", "worktree", "add", "-b", "wanted", path)
			dispatch(dispatcher, leapmuxv1connect.WorkerTerminalServiceOpenTerminalProcedure, &leapmuxv1.OpenTerminalRequest{
				WorkingDir: repo, Shell: testutil.TestShell(), Cols: 80, Rows: 24,
				GitSetup: &leapmuxv1.GitSetup{Mode: &leapmuxv1.GitSetup_UseWorktree{UseWorktree: branchWorktreeSelector("refs/heads/wanted")}},
			}, writer)
			requireOK(t, writer)
			var opened leapmuxv1.OpenTerminalResponse
			require.NoError(t, proto.Unmarshal(writer.responses[0].GetPayload(), &opened))
			id := opened.GetTerminalId()
			testutil.RegisterTerminalCleanup(t, svc.Terminals, id)
			delay := testutil.WaitForTimer(t, ctx, resizeStart)
			if beforeFirstLaunch {
				run(t, path, "git", "switch", "-c", "replacement")
			}
			testutil.AdvanceAndAwaitStop(t, ctx, clock, delay, resizeStop)
			svc.TerminalStartup.WaitForInFlight()
			if !beforeFirstLaunch {
				require.Len(t, spawned, 1)
				assert.Equal(t, pathutil.Canonicalize(path), <-spawned)
				remountTab(t, svc.DB, id, "volume")
				restarted := newTestWriter()
				dispatchRestart(dispatcher, id, restarted)
				requireOK(t, restarted)
				svc.TerminalStartup.WaitForInFlight()
				row, err := svc.Queries.GetTerminal(ctx, id)
				require.NoError(t, err)
				require.True(t, svc.Terminals.IsRunning(id), row.StartupError)
				require.Equal(t, pathutil.Canonicalize(path), row.WorkingDir)
				svc.Terminals.StopTerminal(id)
				require.NoError(t, svc.Terminals.WaitForExitContext(ctx, id))
				run(t, path, "git", "switch", "-c", "replacement")
				changed := newTestWriter()
				dispatchRestart(dispatcher, id, changed)
				requireOK(t, changed)
				svc.TerminalStartup.WaitForInFlight()
			}
			require.Empty(t, spawned)
			assert.False(t, svc.Terminals.IsRunning(id))
			row, err := svc.Queries.GetTerminal(ctx, id)
			require.NoError(t, err)
			assert.Contains(t, row.StartupError, `branch "wanted" is no longer checked out there`)
		})
	}
}

func TestOpenTabPreservesAnExplicitWorkingDirectory(t *testing.T) {
	t.Parallel()
	for _, kind := range []leapmuxv1.TabType{leapmuxv1.TabType_TAB_TYPE_AGENT, leapmuxv1.TabType_TAB_TYPE_TERMINAL} {
		for _, pathKind := range []string{"trailing space", "omitted"} {
			t.Run(kind.String()+"/"+pathKind, func(t *testing.T) {
				t.Parallel()
				svc, dispatcher, writer := setupTestService(t)
				defer drainAllInFlight(svc)
				svc.HomeDir = pathutil.Canonicalize(t.TempDir())
				workingDir, want := "", svc.HomeDir
				if pathKind == "trailing space" {
					if runtime.GOOS == "windows" {
						t.Skip("Win32 path components cannot end in a space")
					}
					sibling := filepath.Join(svc.HomeDir, "docs")
					workingDir = sibling + " "
					require.NoError(t, os.Mkdir(sibling, 0o700))
					require.NoError(t, os.Mkdir(workingDir, 0o700))
					want = workingDir
				}
				started := make(chan string, 2)
				svc.startAgentFn = func(_ context.Context, opts agent.Options, _ agent.ProviderServices) (map[string]string, error) {
					started <- opts.WorkingDir
					return nil, errors.New("the test captures the agent startup directory")
				}
				svc.startTerminalFn = func(_ context.Context, opts terminal.Options, _ terminal.OutputHandler, _ terminal.ExitHandler) error {
					started <- opts.WorkingDir
					return errors.New("the test captures the terminal startup directory")
				}
				const tabID = "literal-working-directory"
				method, request := creationRequestForTest(t, kind, tabID, workingDir)
				dispatch(dispatcher, method, request, writer)
				requireNoRejection(t, writer)
				var stored string
				if kind == leapmuxv1.TabType_TAB_TYPE_AGENT {
					svc.AgentStartup.WaitForInFlight()
					row, err := svc.Queries.GetAgentByID(t.Context(), tabID)
					require.NoError(t, err)
					stored = row.WorkingDir
				} else {
					svc.TerminalStartup.WaitForInFlight()
					row, err := svc.Queries.GetTerminal(t.Context(), tabID)
					require.NoError(t, err)
					stored = row.WorkingDir
				}
				require.Len(t, started, 1)
				assert.Equal(t, want, stored)
				assert.Equal(t, want, <-started)
			})
		}
	}
}

func TestOpenAgentInNewWorktreeKeepsAdditionalDirectory(t *testing.T) {
	t.Parallel()
	for _, scenario := range []string{"unchanged", "retargeted", "removed", "replaced at the same path"} {
		t.Run(scenario, func(t *testing.T) {
			t.Parallel()
			if runtime.GOOS == "windows" {
				t.Skip("the test requires permission to create directory symlinks")
			}
			svc, dispatcher, writer := setupTestService(t)
			defer drainAllInFlight(svc)
			repository := initRepo(t)
			root := pathutil.Canonicalize(t.TempDir())
			extra := filepath.Join(root, "extra ")
			alias := filepath.Join(root, "extra-alias")
			require.NoError(t, os.Mkdir(extra, 0o700))
			require.NoError(t, os.Symlink(extra, alias))
			replacement := t.TempDir()
			if scenario != "unchanged" {
				svc.PublishTab = func(ctx context.Context, publication *leapmuxv1.TabPublication) (*leapmuxv1.PublishTabResponse, error) {
					if err := os.Rename(extra, extra+"-old"); err != nil {
						return nil, err
					}
					switch scenario {
					case "retargeted":
						if err := os.Symlink(replacement, extra); err != nil {
							return nil, err
						}
					case "replaced at the same path":
						if err := os.Mkdir(extra, 0o700); err != nil {
							return nil, err
						}
					}
					return fixturePublishTab(ctx, publication)
				}
			}
			started := make(chan agent.Options, 2)
			svc.startAgentFn = func(ctx context.Context, opts agent.Options, sink agent.ProviderServices) (map[string]string, error) {
				started <- opts
				return svc.Agents.StartAgentWith(ctx, opts, sink, func(context.Context, agent.Options, agent.ProviderServices) (agent.Agent, error) {
					return newNativeRestartProbeAgent(opts.AgentID), nil
				})
			}
			const tabID = "new-worktree-with-extra"
			const branch = "with-extra"
			setup := createWorktreeSetup(branch, "")
			plan, err := svc.validateGitMode(t.Context(), repository, setup)
			require.NoError(t, err)
			dispatch(dispatcher, leapmuxv1connect.WorkerAgentServiceOpenAgentProcedure, &leapmuxv1.OpenAgentRequest{
				Creation: creationIntent(tabID),
				Launch:   &leapmuxv1.AgentLaunch{WorkingDir: repository, GitSetup: setup, AdditionalDirs: []string{alias}},
			}, writer)
			requireNoRejection(t, writer)
			svc.AgentStartup.WaitForInFlight()
			row, err := svc.Queries.GetAgentByID(t.Context(), tabID)
			require.NoError(t, err)
			switch scenario {
			case "retargeted":
				require.Contains(t, row.StartupError, "an additional agent directory changed")
			case "removed":
				require.Contains(t, row.StartupError, extra)
			case "replaced at the same path":
				require.Contains(t, row.StartupError, "the selected launch directory changed")
			}
			if scenario != "unchanged" {
				require.Empty(t, started)
				return
			}
			require.Len(t, started, 1)
			options := <-started
			require.Equal(t, plan.PlannedWorkingDir, options.WorkingDir)
			require.Equal(t, branch, currentBranchName(t, options.WorkingDir))
			require.Equal(t, []string{extra}, options.AdditionalDirs)
			require.Equal(t, options.WorkingDir, row.WorkingDir)
			dirs, err := decodeAdditionalDirs(row.AdditionalDirs)
			require.NoError(t, err)
			require.Equal(t, options.AdditionalDirs, dirs)
		})
	}
}

func TestTabCreationRefusesChangedWorktreeSelection(t *testing.T) {
	t.Parallel()
	svc, dispatcher, _ := setupTestService(t)
	repo := initRepo(t)
	path := filepath.Join(t.TempDir(), "checkout")
	run(t, repo, "git", "worktree", "add", "-b", "selected", path)
	// Keep the original repository's registration pointing at the selected
	// path while a different, valid checkout now occupies it.
	require.NoError(t, os.Rename(path, path+"-old"))
	replacement := initRepo(t)
	require.NoError(t, os.Rename(replacement, path))
	setup := &leapmuxv1.GitSetup{Mode: &leapmuxv1.GitSetup_UseWorktree{UseWorktree: &leapmuxv1.GitWorktreeSelector{Selector: &leapmuxv1.GitWorktreeSelector_Path{Path: path}}}}
	for _, kind := range []leapmuxv1.TabType{leapmuxv1.TabType_TAB_TYPE_AGENT, leapmuxv1.TabType_TAB_TYPE_TERMINAL} {
		t.Run(kind.String(), func(t *testing.T) {
			method, request := creationRequestForTest(t, kind, "changed-selection", repo)
			switch request := request.(type) {
			case *leapmuxv1.OpenAgentRequest:
				request.Launch.GitSetup = setup
			case *leapmuxv1.OpenTerminalRequest:
				request.GitSetup = setup
			}
			writer := newTestWriter()
			dispatch(dispatcher, method, request, writer)
			rejection := requireRejection(t, writer, codes.FailedPrecondition)
			require.Contains(t, rejection.message, "selected Git worktree changed")
			require.Equal(t, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_TAB_CREATION_REFUSED, rejection.reason)
		})
	}
	require.Zero(t, countAgentRows(t, svc))
	require.Zero(t, countTerminalRows(t, svc))
}

func TestResolveGitWorktreeCase(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	repo := initRepo(t)
	parent := t.TempDir()
	path, other := filepath.Join(parent, "topic"), filepath.Join(parent, "Topic")
	run(t, repo, "git", "worktree", "add", "-b", "topic", path)
	if _, err := os.Stat(other); err == nil {
		t.Skip("the volume folds case")
	}
	run(t, repo, "git", "worktree", "add", "--force", other, "topic")
	_, _, err := svc.resolveGitWorktree(t.Context(), repo, branchWorktreeSelector("topic"))
	require.ErrorIs(t, err, errGitWorktreeAmbiguous)
}
