package service

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	rpc "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/agent"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/leapmux/leapmux/internal/worker/terminal"
	"github.com/stretchr/testify/require"
)

// Run the substitution within the saved worktree lookup after startup
// transfers ownership to its asynchronous launcher.
type launchSelectionLookup struct {
	db.DBTX
	beforeRead func()
	once       sync.Once
}

func (lookup *launchSelectionLookup) QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row {
	if strings.HasPrefix(query, "-- name: GetTabCreationSelectedWorktree :one") {
		lookup.once.Do(lookup.beforeRead)
	}
	return lookup.DBTX.QueryRowContext(ctx, query, args...)
}

func replaceLaunchDirectory(path, original string) error {
	if err := os.Rename(path, original); err != nil {
		return err
	}
	return os.CopyFS(path, os.DirFS(original))
}

func TestTerminalLaunchRejectsCheckoutCopiedDuringSavedLookup(t *testing.T) {
	t.Parallel()
	for _, scenario := range []struct {
		name   string
		create bool
		stub   bool
	}{
		{name: "selected", stub: true},
		{name: "created", create: true, stub: true},
		{name: "created with real launcher", create: true},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			t.Parallel()
			ctx := testutil.WallClockContext(t)
			clock := testutil.NewQuartzMock(t)
			timerStart, timerStop := testutil.NewTimerTraps(t, clock, startupPendingResizeTimerTag)
			svc, d, w := setupTestService(t, withClock(clock))
			svc.GitRepos.Stop()
			repo := canonicalRepoDir(t)
			const branch = "topic"
			path := expectedWorktreePath(t, repo, branch)
			gitSetup := createWorktreeSetup(branch, "")
			if !scenario.create {
				path = addLinkedWorktree(t, repo, branch)
				gitSetup = useWorktreePathSetup(path)
			}
			original := filepath.Join(t.TempDir(), "original")
			replaced := make(chan error, 1)
			svc.Queries = db.New(&launchSelectionLookup{DBTX: svc.DB, beforeRead: func() {
				replaced <- replaceLaunchDirectory(path, original)
			}})
			started := make(chan string, 1)
			if scenario.stub {
				svc.startTerminalFn = func(_ context.Context, opts terminal.Options, _ terminal.OutputHandler, _ terminal.ExitHandler) error {
					started <- opts.WorkingDir
					return errors.New("unexpected terminal launch")
				}
			}
			dispatch(d, rpc.WorkerTerminalServiceOpenTerminalProcedure, &pb.OpenTerminalRequest{
				WorkingDir: repo, Shell: testutil.TestShell(), GitSetup: gitSetup,
			}, w)
			requireNoRejection(t, w)
			terminalID := collectTerminalIDs(w)[0]
			testutil.RegisterTerminalCleanup(t, svc.Terminals, terminalID)
			delay := testutil.WaitForTimer(t, ctx, timerStart)
			testutil.AdvanceAndAwaitStop(t, ctx, clock, delay, timerStop)
			svc.TerminalStartup.WaitForInFlight()
			require.NoError(t, testutil.Receive(t, replaced, "checkout substitution"))
			require.Empty(t, started)
			require.False(t, svc.Terminals.IsRunning(terminalID))
			row, err := svc.Queries.GetTerminal(ctx, terminalID)
			require.NoError(t, err)
			require.Contains(t, row.StartupError, "the selected Git worktree changed")
			require.FileExists(t, filepath.Join(original, ".git"))
			require.FileExists(t, filepath.Join(path, ".git"))
			require.True(t, localBranchExists(t, repo, branch))
		})
	}
}

func TestScratchLaunchRejectsCopyDuringSavedLookup(t *testing.T) {
	t.Parallel()
	for _, scenario := range []string{"new child", "reopened metadata", "recovered metadata"} {
		t.Run(scenario, func(t *testing.T) {
			t.Parallel()
			ctx := creationOutcomeContext(t)
			const tab = "scratch-copy"
			request := &pb.OpenAgentRequest{Creation: creationIntent(tab)}
			var svc *Service
			var open func()
			writer := newTestWriter()
			if scenario == "recovered metadata" {
				hub := newRecoveryPublicationHub(t)
				dir := t.TempDir()
				databasePath := filepath.Join(dir, "worker.db")
				database := openRecoveryDatabase(t, databasePath)
				old, dispatcher := newRecoveryService(t, hub.config(database, dir))
				request.Creation = hub.intent(tab)
				request.Scratch = true
				old.commitCreationFn = func(tx *sql.Tx) error {
					if err := tx.Commit(); err != nil {
						return err
					}
					return errors.New("lost Scratch commit reply")
				}
				lost := newTestWriter()
				dispatchRecoveryRequest(ctx, old, dispatcher, rpc.WorkerAgentServiceOpenAgentProcedure, request, lost)
				require.Len(t, lost.rejections(), 1)
				old.Shutdown()
				require.NoError(t, database.Close())
				fresh, freshDispatcher := newRecoveryService(t, hub.config(openRecoveryDatabase(t, databasePath), dir))
				svc = fresh
				open = func() {
					dispatchRecoveryRequest(ctx, fresh, freshDispatcher, rpc.WorkerAgentServiceOpenAgentProcedure, request, writer)
				}
			} else {
				fixture, d, _ := setupTestService(t)
				svc = fixture
				if scenario == "new child" {
					request.Scratch = true
				} else {
					allocation := retainedScratch(t, svc)
					replaceGitDirectory(t, allocation.path)
					request.WorkingDir = allocation.path
				}
				open = func() { dispatch(d, rpc.WorkerAgentServiceOpenAgentProcedure, request, writer) }
			}

			started := make(chan agent.Options, 1)
			svc.startAgentFn = func(_ context.Context, opts agent.Options, _ agent.ProviderServices) (map[string]string, error) {
				started <- opts
				return nil, errors.New("unexpected Scratch launch")
			}
			original := filepath.Join(t.TempDir(), "original")
			replaced := make(chan error, 1)
			svc.Queries = db.New(&launchSelectionLookup{DBTX: svc.DB, beforeRead: func() {
				row, err := db.New(svc.DB).GetAgentByID(ctx, tab)
				if err == nil {
					path := row.WorkingDir
					if scenario != "new child" {
						path = filepath.Join(path, scratchMetadataDir)
					}
					err = replaceLaunchDirectory(path, original)
				}
				replaced <- err
			}})
			open()
			requireNoRejection(t, writer)
			svc.AgentStartup.WaitForInFlight()
			require.NoError(t, testutil.Receive(t, replaced, "Scratch substitution"))
			require.Empty(t, started)
			row := requireAgentRow(t, svc, tab)
			require.Contains(t, row.StartupError, "changed")
			require.NoError(t, svc.verifyScratchFolder(ctx, svc.RegisteredBy(), row.ScratchID, row.WorkingDir))
			if scenario == "new child" {
				original = filepath.Join(original, scratchMetadataDir)
			}
			require.FileExists(t, filepath.Join(original, scratchFolderMarker))
			require.FileExists(t, filepath.Join(row.WorkingDir, scratchMetadataDir, scratchFolderMarker))
		})
	}
}

type guardedAgentMint struct {
	fakeRemoteIPC
	replace func(string)
}

func (ipc *guardedAgentMint) AgentSpawning(info AgentSpawnInfo) ([]string, func(), error) {
	if ipc.replace != nil {
		ipc.replace(info.WorkingDir)
	}
	return ipc.fakeRemoteIPC.AgentSpawning(info)
}

func TestRestartAgentScratchRejectsMetadataCopyDuringMint(t *testing.T) {
	t.Parallel()
	ipc := &guardedAgentMint{}
	svc, d, starts := manualRestartFixture(t, withRemoteIPC(ipc))
	const tab = "restart-scratch-copy"
	w := newTestWriter()
	dispatch(d, rpc.WorkerAgentServiceOpenAgentProcedure, &pb.OpenAgentRequest{
		Creation: creationIntent(tab), Scratch: true, AgentProvider: pb.AgentProvider_AGENT_PROVIDER_CODEX,
	}, w)
	requireNoRejection(t, w)
	svc.AgentStartup.WaitForInFlight()
	row := requireAgentRow(t, svc, tab)
	require.NotEmpty(t, row.ScratchID)

	// An earlier restore is valid when a new restart admits it.
	replaceGitDirectory(t, row.WorkingDir)
	require.NotNil(t, restartRPC(t, d, tab, nil).GetRestarted().GetActiveStatus())
	require.Equal(t, 2, starts.count())

	original := filepath.Join(t.TempDir(), "original")
	replaced := make(chan error, 1)
	ipc.replace = func(path string) {
		replaced <- replaceLaunchDirectory(filepath.Join(path, scratchMetadataDir), original)
	}
	_, err := svc.restartAgent(t.Context(), &pb.RestartAgentRequest{AgentId: tab})
	require.NoError(t, testutil.Receive(t, replaced, "Scratch metadata substitution"))
	require.ErrorContains(t, err, "changed")
	require.Equal(t, 2, starts.count())
	require.NoError(t, svc.verifyScratchFolder(t.Context(), svc.RegisteredBy(), row.ScratchID, row.WorkingDir))
	require.FileExists(t, filepath.Join(original, scratchFolderMarker))
}

func TestEnqueueAgentInputRejectsDirectoryCopyDuringColdMint(t *testing.T) {
	t.Parallel()
	for _, kind := range []string{"Scratch", "selected worktree"} {
		t.Run(kind, func(t *testing.T) {
			t.Parallel()
			ipc := &guardedAgentMint{}
			svc, d, starts := manualRestartFixture(t, withRemoteIPC(ipc))
			const tab = "cold-mint"
			w := newTestWriter()
			request := &pb.OpenAgentRequest{Creation: creationIntent(tab), AgentProvider: pb.AgentProvider_AGENT_PROVIDER_CODEX}
			if kind == "Scratch" {
				request.Scratch = true
			} else {
				repository := canonicalRepoDir(t)
				request.WorkingDir = repository
				request.GitSetup = useWorktreePathSetup(addLinkedWorktree(t, repository, "cold-start"))
			}
			dispatch(d, rpc.WorkerAgentServiceOpenAgentProcedure, request, w)
			requireNoRejection(t, w)
			svc.AgentStartup.WaitForInFlight()
			require.Equal(t, 1, starts.count())
			require.True(t, svc.Agents.StopAndWaitAgent(tab))

			original := filepath.Join(t.TempDir(), "original")
			replaced := make(chan error, 1)
			ipc.replace = func(path string) {
				if kind == "Scratch" {
					path = filepath.Join(path, scratchMetadataDir)
				}
				replaced <- replaceLaunchDirectory(path, original)
			}
			mintErr := enqueueAndSettle(t, svc, tab, pb.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE, "continue")
			require.NoError(t, testutil.Receive(t, replaced, "cold mint substitution"))
			require.Contains(t, mintErr, "changed")
			require.Equal(t, 1, starts.count())
			require.False(t, svc.Agents.HasAgent(tab))
		})
	}
}
