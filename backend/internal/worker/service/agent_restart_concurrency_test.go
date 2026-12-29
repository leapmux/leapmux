package service

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/agent"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
)

type heldRestartMint struct {
	agentIPCRecorder
	entered chan struct{}
	release chan struct{}
}

func (f *heldRestartMint) AgentSpawning(info AgentSpawnInfo) ([]string, func(), error) {
	close(f.entered)
	<-f.release
	return f.agentIPCRecorder.AgentSpawning(info)
}

func TestRestartAgentOwnerChangesDuringMint(t *testing.T) {
	t.Parallel()
	svc, _, starts := manualRestartFixture(t)
	row := seedRecoveryAgent(t, svc, "changing-owner", "thread")
	owner := svc.RegisteredBy()
	published := watchOtherRestartOwner(t, svc, row.ID)
	ipc := &heldRestartMint{entered: make(chan struct{}), release: make(chan struct{})}
	svc.ControlIPC = ipc
	release := sync.OnceFunc(func() { close(ipc.release) })
	defer release()
	result := make(chan error, 1)
	go func() {
		_, err := svc.restartAgent(t.Context(), &leapmuxv1.RestartAgentRequest{AgentId: row.ID})
		result <- err
	}()
	testutil.Receive(t, ipc.entered, "mint for the admitted Worker owner")
	svc.SetRegisteredBy(userid.MustNew("new-owner"))
	release()
	require.ErrorIs(t, testutil.Receive(t, result, "restart refusal"), errAgentNotHosted)
	assert.Zero(t, starts.count())
	assert.Equal(t, []userid.UserID{owner}, ipc.owners)
	assert.Equal(t, []string{"mint:token-1", "cleanup:token-1"}, ipc.log())
	assert.Zero(t, published.Load())
	assert.False(t, svc.AgentStartup.hasUnfinishedClaim(row.ID))
	_, held := svc.restartOwners.Load(row.ID)
	assert.False(t, held)
	queue, err := svc.InputQueue.Snapshot(t.Context(), row.ID)
	require.NoError(t, err)
	assert.Equal(t, pauseStopped, queue.PauseReason)
}

func TestRestartAgentOwnsColdStartWhileMintIsHeld(t *testing.T) {
	t.Parallel()
	svc, _, starts := manualRestartFixture(t)
	row := seedRecoveryAgent(t, svc, "held-mint", "thread")
	ctx := testutil.DeadlineContext(t)
	clock := testutil.NewQuartzMock(t)
	svc.AgentStartup = newAgentStartupRegistry(clock)
	waiter := clock.Trap().NewTimer(startupAwaitTimerTag)
	defer waiter.Close()
	ipc := &heldRestartMint{entered: make(chan struct{}), release: make(chan struct{})}
	svc.ControlIPC = ipc
	release := sync.OnceFunc(func() { close(ipc.release) })
	defer release()
	restarted := make(chan error, 1)
	go func() {
		_, err := svc.restartAgent(ctx, &leapmuxv1.RestartAgentRequest{AgentId: row.ID})
		restarted <- err
	}()
	select {
	case <-ipc.entered:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	assert.Zero(t, starts.count())
	cold := make(chan error, 1)
	go func() { cold <- svc.ensureAgentRunning(row.ID, resumeStoredSession, interactiveStart) }()
	call := waiter.MustWait(ctx)
	call.MustRelease(ctx)
	release()
	for _, result := range []chan error{restarted, cold} {
		select {
		case err := <-result:
			require.NoError(t, err)
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
	assert.Equal(t, []string{"thread"}, starts.launches())
	assert.Equal(t, []string{"mint:token-1"}, ipc.log())
	assert.False(t, svc.AgentStartup.hasUnfinishedClaim(row.ID))
}

type restartOptimisticSettingsWrite struct {
	db.DBTX
	written    atomic.Bool
	held       atomic.Bool
	beforeLive func()
}

func (s *restartOptimisticSettingsWrite) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	result, err := s.DBTX.ExecContext(ctx, query, args...)
	if err == nil && strings.Contains(query, "-- name: SetAgentOptionsAndPendingPresetIfUnchanged :execrows") {
		s.written.Store(true)
	}
	return result, err
}

func (s *restartOptimisticSettingsWrite) QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row {
	if strings.Contains(query, "-- name: GetAgentByID :one") && s.written.Load() && s.held.CompareAndSwap(false, true) {
		s.beforeLive()
	}
	return s.DBTX.QueryRowContext(ctx, query, args...)
}

func TestRestartAgentRefusesSettingsUpdateBetweenWriteAndLiveApply(t *testing.T) {
	t.Parallel()
	svc, d, starts := manualRestartFixture(t)
	row := seedRecoveryAgent(t, svc, "settings-admission-gap", "thread")
	ctx := testutil.DeadlineContext(t)
	require.NotNil(t, restartRPC(t, d, row.ID, nil).GetRestarted().GetActiveStatus())
	_, err := svc.DB.ExecContext(ctx, "UPDATE agents SET pending_permission_preset = ? WHERE id = ?",
		leapmuxv1.PermissionPresetKind_PERMISSION_PRESET_KIND_SMART, row.ID)
	require.NoError(t, err)
	started, releaseLive := make(chan struct{}), make(chan struct{})
	release := sync.OnceFunc(func() { close(releaseLive) })
	defer release()
	queries := &restartOptimisticSettingsWrite{DBTX: svc.DB, beforeLive: func() {
		close(started)
		<-releaseLive
	}}
	svc.Queries = db.New(queries)
	svc.updateAgentSettingsFn = func(string, OptionMap) agent.SettingsApplyResult {
		return agent.SettingsApplyResult{AppliedLive: true}
	}
	settings := newTestWriter()
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		dispatch(d, leapmuxv1connect.WorkerAgentServiceUpdateAgentSettingsProcedure, &leapmuxv1.UpdateAgentSettingsRequest{
			AgentId: row.ID, Settings: &leapmuxv1.AgentSettings{Options: map[string]string{agent.OptionIDPermissionMode: "never"}},
		}, settings)
	}()
	select {
	case <-started:
	case <-finished:
		t.Fatalf("settings returned before applying the optimistic edit: %+v", settings.errors)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	unlock, available := svc.Agents.TryLockAgent(row.ID)
	require.True(t, available)
	unlock()
	assert.Equal(t, "never", parseOptions(requireAgentRow(t, svc, row.ID).Options)[agent.OptionIDPermissionMode])
	w := newTestWriter()
	dispatch(d, leapmuxv1connect.WorkerAgentServiceRestartAgentProcedure, &leapmuxv1.RestartAgentRequest{AgentId: row.ID}, w)
	require.Len(t, w.errors, 1)
	assert.Equal(t, codeFailedPrecondition, w.errors[0].code)
	assert.Zero(t, starts.fake(0).stopCalls.Load())
	release()
	select {
	case <-finished:
		require.Empty(t, settings.errors)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	assert.Equal(t, 1, starts.count())
}

func TestRestartAgentArchiveAndShutdownUnblockReadiness(t *testing.T) {
	t.Parallel()
	for _, shutdown := range []bool{false, true} {
		t.Run(fmt.Sprint(shutdown), func(t *testing.T) {
			t.Parallel()
			svc, _, starts := manualRestartFixture(t)
			row := seedRecoveryAgent(t, svc, "held-readiness", "thread")
			ctx := testutil.DeadlineContext(t)
			entered := make(chan struct{})
			starts.prepareFor = func(int) func(int) error {
				return func(int) error {
					close(entered)
					<-starts.fake(0).stopped
					return context.Canceled
				}
			}
			restarted := make(chan error, 1)
			go func() {
				_, err := svc.restartAgent(ctx, &leapmuxv1.RestartAgentRequest{AgentId: row.ID})
				restarted <- err
			}()
			select {
			case <-entered:
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			defer starts.fake(0).stopOnce.Do(func() { close(starts.fake(0).stopped) })
			wanted := errAgentArchivedDuringLaunch
			interrupted := make(chan error, 1)
			if shutdown {
				wanted = errWorkerShuttingDown
				go func() { svc.Shutdown(); interrupted <- nil }()
			} else {
				go func() {
					_, err := svc.ApplyTabArchiveState(ctx, leapmuxv1.WorkspaceArchiveState_WORKSPACE_ARCHIVE_STATE_ARCHIVED,
						svc.RegisteredBy(), []*leapmuxv1.TabIdent{{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: row.ID}})
					interrupted <- err
				}()
			}
			select {
			case err := <-restarted:
				require.ErrorIs(t, err, wanted)
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			select {
			case err := <-interrupted:
				require.NoError(t, err)
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			assert.Empty(t, requireAgentRow(t, svc, row.ID).StartupError)
			assert.False(t, svc.AgentStartup.hasUnfinishedClaim(row.ID))
			assert.False(t, svc.Agents.HasAgent(row.ID))
		})
	}
}

type restartEscalationAgent struct {
	*recoveryAgent
}

func (*restartEscalationAgent) InterruptEscalationReady() bool { return true }

func TestRestartAgentRejectsForcedStopDuringReadiness(t *testing.T) {
	t.Parallel()
	svc, d, starts := manualRestartFixture(t)
	row := seedRecoveryAgent(t, svc, "force-stop-during-restart", "thread")
	ctx := testutil.DeadlineContext(t)
	entered, allowReady := make(chan struct{}), make(chan struct{})
	release := sync.OnceFunc(func() { close(allowReady) })
	defer release()
	starts.prepareFor = func(int) func(int) error {
		return func(int) error { close(entered); <-allowReady; return nil }
	}
	svc.startAgentFn = func(ctx context.Context, opts agent.Options, sink agent.ProviderServices) (map[string]string, error) {
		return svc.Agents.StartAgentWith(ctx, opts, sink, func(ctx context.Context, opts agent.Options, services agent.ProviderServices) (agent.Agent, error) {
			id := opts.Session.ResumeID()
			if err := opts.ResumeOutput.Confirm(agent.ResumeProof{ExpectedID: id, ObservedID: id}); err != nil {
				return nil, err
			}
			fake, err := starts.start(ctx, opts, services)
			if err != nil {
				return nil, err
			}
			return &restartEscalationAgent{recoveryAgent: fake.(*recoveryAgent)}, nil
		})
	}
	restarted := make(chan error, 1)
	go func() {
		_, err := svc.restartAgent(ctx, &leapmuxv1.RestartAgentRequest{AgentId: row.ID})
		restarted <- err
	}()
	select {
	case <-entered:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	w := newTestWriter()
	dispatch(d, leapmuxv1connect.WorkerAgentServiceInterruptAgentProcedure, &leapmuxv1.InterruptAgentRequest{AgentId: row.ID}, w)
	require.Len(t, w.errors, 1)
	assert.Equal(t, codeFailedPrecondition, w.errors[0].code)
	assert.Zero(t, starts.fake(0).stopCalls.Load())
	release()
	select {
	case err := <-restarted:
		require.NoError(t, err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	assert.Equal(t, 1, starts.count())
	assert.True(t, svc.Agents.AgentAlive(row.ID))
}

func TestRestartAgentGuardsSelectedWorktree(t *testing.T) {
	t.Parallel()
	for _, role := range []string{"checkout", "admin"} {
		for _, when := range []string{"before", "during"} {
			t.Run(role+"/"+when, func(t *testing.T) {
				t.Parallel()
				svc, _, starts := manualRestartFixture(t)
				svc.GitRepos.Stop()
				dir := addLinkedWorktree(t, initRepo(t), "topic")
				info, err := queryGitPathInfo(t.Context(), dir)
				require.NoError(t, err)
				const tab = "restart-selection"
				seedTranscriptSource(t, svc, tab, info.TopLevel, "thread", leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX, false)
				saveSelectedTab(t, svc, tab, info)
				target := info.TopLevel
				if role == "admin" {
					target = info.GitDir
				}
				req := &leapmuxv1.RestartAgentRequest{AgentId: tab}
				if when == "before" {
					replaceGitDirectory(t, target)
					_, err = svc.restartAgent(t.Context(), req)
					require.NoError(t, err)
					require.Equal(t, 1, starts.count())
					return
				}
				ipc := &heldRestartMint{entered: make(chan struct{}), release: make(chan struct{})}
				svc.ControlIPC = ipc
				release := sync.OnceFunc(func() { close(ipc.release) })
				defer release()
				result := make(chan error, 1)
				go func() { _, err := svc.restartAgent(t.Context(), req); result <- err }()
				testutil.Receive(t, ipc.entered, "restart mint")
				replaceGitDirectory(t, target)
				release()
				require.Error(t, testutil.Receive(t, result, "restart refusal"))
				require.Zero(t, starts.count())
				require.Equal(t, []string{"mint:token-1", "cleanup:token-1"}, ipc.log())
			})
		}
	}
}
