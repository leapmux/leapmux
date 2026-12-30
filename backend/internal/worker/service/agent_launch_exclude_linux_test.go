package service

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"

	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	rpc "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/util/filelock"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/claude/claudetest"
)

func TestSelectedWorktreeLaunchGuardsExcludeWait(t *testing.T) {
	t.Parallel()
	for _, queued := range []bool{false, true} {
		name := "initial startup"
		if queued {
			name = "queued startup"
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			const tabID = "exclude-guard"
			const provider = pb.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE
			var starts atomic.Int32
			var rejectStart atomic.Bool
			registrations := providers.Registrations()
			for i := range registrations {
				if registrations[i].Provider == provider {
					registrations[i].Start = func(ctx context.Context, opts agent.Options, sink agent.ProviderServices) (agent.Agent, error) {
						starts.Add(1)
						assert.Nil(t, opts.LaunchVerification, "the manager owns the startup checks")
						if rejectStart.Load() {
							return nil, errors.New("the provider reached the replacement")
						}
						return claudetest.StartEcho(ctx, opts, sink)
					}
				}
			}
			registry, err := agent.NewRegistry(registrations...)
			require.NoError(t, err)
			svc, d, w := setupTestService(t, withRegistry(registry))
			defer drainAllInFlight(svc)
			svc.GitRepos.Stop()
			repo := canonicalRepoDir(t)
			checkout := addLinkedWorktree(t, repo, "topic")
			_, err = svc.ensureTrackedWorktree(t.Context(), checkout)
			require.NoError(t, err)
			req := &pb.OpenAgentRequest{
				Creation: creationIntent(tabID),
				Launch: &pb.AgentLaunch{
					WorkingDir: repo, AgentProvider: provider,
					GitSetup: useWorktreePathSetup(checkout),
				},
			}
			if queued {
				dispatch(d, rpc.WorkerAgentServiceOpenAgentProcedure, req, w)
				requireNoRejection(t, w)
				svc.AgentStartup.WaitForInFlight()
				require.True(t, svc.Agents.HasAgent(tabID))
				svc.Agents.StopAndWaitAgent(tabID)
			}

			commonDir := filepath.Join(repo, ".git")
			target := commonDir
			if queued {
				target = checkout
			}
			exclude := filepath.Join(commonDir, "info", "exclude")
			saved := []byte("# original exclusions\n")
			require.NoError(t, os.WriteFile(exclude, saved, 0o644))
			lockPath := exclude + ".lock"
			lock, err := filelock.Open(lockPath, false)
			require.NoError(t, err)
			defer func() { _ = lock.Close() }()
			require.NoError(t, filelock.Lock(t.Context(), lock))
			waiting := watchExcludeLockOpen(t, lockPath)
			rejectStart.Store(true)
			w = newTestWriter()
			inputID := newTestAgentInputID()
			if queued {
				dispatch(d, rpc.WorkerAgentInputServiceEnqueueAgentInputProcedure, &pb.EnqueueAgentInputRequest{
					InputId: inputID, AgentId: tabID, Text: "hello", Kind: pb.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE,
				}, w)
			} else {
				dispatch(d, rpc.WorkerAgentServiceOpenAgentProcedure, req, w)
			}
			requireNoRejection(t, w)
			// The manager has opened the lock file after the service checks.
			// The held lock prevents it from completing exclusion before the swap.
			var event [unix.SizeofInotifyEvent]byte
			_, err = waiting.Read(event[:])
			require.NoError(t, err)
			original := filepath.Join(t.TempDir(), "original")
			require.NoError(t, os.Rename(target, original))
			require.NoError(t, os.CopyFS(target, os.DirFS(original)))
			require.NoError(t, filelock.Unlock(lock))

			if queued {
				var failure string
				require.Eventually(t, func() bool {
					queue, snapshotErr := svc.InputQueue.Snapshot(t.Context(), tabID)
					if snapshotErr != nil {
						return false
					}
					for _, item := range queue.Items {
						if item.ID == inputID && item.Error != "" {
							failure = item.Error
							return true
						}
					}
					return false
				}, inputQueueWait, 10*time.Millisecond)
				assert.Contains(t, failure, errSelectedWorktreeChanged.Error())
				assert.EqualValues(t, 1, starts.Load())
			} else {
				svc.AgentStartup.WaitForInFlight()
				row, err := svc.Queries.GetAgentByID(t.Context(), tabID)
				require.NoError(t, err)
				assert.Contains(t, row.StartupError, errSelectedWorktreeChanged.Error())
				assert.Zero(t, starts.Load())
			}
			assert.False(t, svc.Agents.HasAgent(tabID))
			current, err := os.ReadFile(exclude)
			require.NoError(t, err)
			assert.Equal(t, saved, current)
		})
	}
}

func watchExcludeLockOpen(t *testing.T, path string) *os.File {
	t.Helper()
	fd, err := unix.InotifyInit1(unix.IN_CLOEXEC | unix.IN_NONBLOCK)
	require.NoError(t, err)
	file := os.NewFile(uintptr(fd), "exclude lock events")
	t.Cleanup(func() { _ = file.Close() })
	_, err = unix.InotifyAddWatch(fd, path, unix.IN_OPEN)
	require.NoError(t, err)
	require.NoError(t, file.SetReadDeadline(time.Now().Add(inputQueueWait)))
	return file
}

func TestTerminalRejectsCopyDuringExclusion(t *testing.T) {
	t.Parallel()
	clock := testutil.NewQuartzMock(t)
	resize, stop := testutil.NewTimerTraps(t, clock, startupPendingResizeTimerTag)
	svc, d, w := setupTestService(t, withClock(clock))
	svc.GitRepos.Stop()
	repo := canonicalRepoDir(t)
	dir := addLinkedWorktree(t, repo, "topic")
	ctx := testutil.WallClockContext(t)
	_, err := svc.ensureTrackedWorktree(ctx, dir)
	require.NoError(t, err)
	file := filepath.Join(repo, ".git", "info", "exclude")
	require.NoError(t, os.WriteFile(file, []byte("# keep\n"), 0600))
	lock, err := filelock.Open(file+".lock", false)
	require.NoError(t, err)
	defer func() { _ = lock.Close() }()
	require.NoError(t, filelock.Lock(ctx, lock))
	waiting := watchExcludeLockOpen(t, file+".lock")
	dispatch(d, rpc.WorkerTerminalServiceOpenTerminalProcedure, &pb.OpenTerminalRequest{WorkingDir: repo, Shell: testutil.TestShell(), GitSetup: useWorktreePathSetup(dir)}, w)
	requireNoRejection(t, w)
	tab := collectTerminalIDs(w)[0]
	testutil.RegisterTerminalCleanup(t, svc.Terminals, tab)
	delay := testutil.WaitForTimer(t, ctx, resize)
	testutil.AdvanceAndAwaitStop(t, ctx, clock, delay, stop)
	var event [unix.SizeofInotifyEvent]byte
	_, err = waiting.Read(event[:])
	require.NoError(t, err)
	replaceGitDirectory(t, dir)
	require.NoError(t, filelock.Unlock(lock))
	svc.TerminalStartup.WaitForInFlight()
	row, err := svc.Queries.GetTerminal(ctx, tab)
	require.NoError(t, err)
	assert.Contains(t, row.StartupError, "changed")
	assert.False(t, svc.Terminals.IsRunning(tab))
	data, err := os.ReadFile(file)
	require.NoError(t, err)
	assert.Equal(t, "# keep\n", string(data))
}
