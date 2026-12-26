package service

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/bgtask"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/leapmux/leapmux/internal/worker/inputqueue"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestInputRecoveryRequiresApprovalBeforeStoppingTheProcess(t *testing.T) {
	t.Parallel()
	svc, starts := newInputRecoveryService(t, staleFirstInputPreparation)
	const id = "approval-required-agent"
	seedRecoveryAgent(t, svc, id, "approval-thread")
	require.NoError(t, svc.ensureAgentRunning(id, resumeStoredSession, interactiveStart))
	err := svc.ensureAgentReadyForInput(id)
	require.ErrorIs(t, err, agent.ErrInputProcessRestartRequired)
	assert.ErrorContains(t, err, "Recover login")
	assert.Equal(t, 1, starts.count())
	assert.False(t, starts.fake(0).wasStopped(), "observed idleness does not authorize replacement")
	texts, _ := starts.fake(0).sent()
	assert.Empty(t, texts)
}

type recoveryHeldSendAgent struct {
	*recoveryAgent
	entered chan struct{}
	release <-chan struct{}
}

func (a *recoveryHeldSendAgent) SendInput(input agent.Input) (agent.NativeInputReceipt, error) {
	content, attachments := input.Text, input.Attachments
	close(a.entered)
	<-a.release
	return a.recoveryAgent.SendInput(agent.Input{Text: content, Attachments: attachments})
}

func TestInputRecoveryApprovalRefusesUnsettledInputDelivery(t *testing.T) {
	t.Parallel()
	ctx := testutil.DeadlineContext(t)
	entered := make(chan struct{})
	releaseDelivery := make(chan struct{})
	release := sync.OnceFunc(func() { close(releaseDelivery) })
	defer release()
	svc, starts := newInputRecoveryService(t, nil)
	svc.startAgentFn = func(ctx context.Context, options agent.Options, sink agent.ProviderServices) (map[string]string, error) {
		return svc.Agents.StartAgentWith(ctx, options, sink, func(ctx context.Context, options agent.Options, sink agent.ProviderServices) (agent.Agent, error) {
			running, err := starts.start(ctx, options, sink)
			if err != nil || starts.count() != 1 {
				return running, err
			}
			return &recoveryHeldSendAgent{recoveryAgent: running.(*recoveryAgent), entered: entered, release: releaseDelivery}, nil
		})
	}
	const id = "unsettled-recovery-input"
	seedRecoveryAgent(t, svc, id, "saved-thread")
	enqueueRecoveryInput(t, svc, id, "already-admitted")
	select {
	case <-entered:
	case <-ctx.Done():
		t.Fatal("the input did not reach its admitted delivery")
	}
	stale := starts.fake(0)
	stale.mu.Lock()
	stale.recoveryRequired = true
	stale.mu.Unlock()
	approved := svc.inputProcessRecovery(id)
	require.NotNil(t, approved)
	err := svc.recoverAgentInputProcess(id, approved)
	require.ErrorIs(t, err, inputqueue.ErrConflict)
	assert.ErrorContains(t, err, "still being delivered")
	assert.False(t, stale.wasStopped())
	assert.Equal(t, 1, starts.count())
	release()
	waitForMessageCount(t, svc, id, 1)
	require.NoError(t, svc.recoverAgentInputProcess(id, approved))
	assert.True(t, stale.wasStopped())
	assert.Equal(t, 2, starts.count())
	texts, _ := stale.sent()
	assert.Equal(t, []string{"continue"}, texts, "the already admitted input is not replayed")
	texts, _ = starts.fake(1).sent()
	assert.Empty(t, texts)
}

func TestInputRecoveryPreservesResumedTurnsAndRejectsReusedApproval(t *testing.T) {
	t.Parallel()
	svc, starts := newInputRecoveryService(t, staleFirstInputPreparation)
	svc.startAgentFn = func(ctx context.Context, options agent.Options, sink agent.ProviderServices) (map[string]string, error) {
		return svc.Agents.StartAgentWith(ctx, options, sink, func(ctx context.Context, options agent.Options, sink agent.ProviderServices) (agent.Agent, error) {
			running, err := starts.start(ctx, options, sink)
			if err == nil && starts.count() == 2 {
				fresh := running.(*recoveryAgent)
				fresh.mu.Lock()
				fresh.turnState = agent.TurnState{Active: true, Steerable: true}
				fresh.mu.Unlock()
				fresh.PublishTurnActive()
			}
			return running, err
		})
	}
	const id = "resumed-native-turn"
	seedRecoveryAgent(t, svc, id, "saved-thread")
	require.ErrorIs(t, svc.ensureAgentReadyForInput(id), agent.ErrInputProcessRestartRequired)
	approved := svc.inputProcessRecovery(id)
	require.NotNil(t, approved)
	require.NoError(t, svc.recoverAgentInputProcess(id, approved))
	require.True(t, svc.Output.TurnActive(id))
	snapshot, err := svc.InputQueue.Snapshot(t.Context(), id)
	require.NoError(t, err)
	assert.True(t, snapshot.ActiveTurn, "finishing the old process cannot clear a resumed runtime's turn")
	assert.True(t, snapshot.ActiveTurnSteerable)
	fresh := starts.fake(1)
	fresh.mu.Lock()
	fresh.recoveryRequired = true
	fresh.mu.Unlock()
	require.ErrorIs(t, svc.recoverAgentInputProcess(id, approved), inputqueue.ErrConflict)
	assert.False(t, fresh.wasStopped(), "an earlier approval cannot recover a later process or issue")
	assert.Equal(t, 2, starts.count())
	require.NotNil(t, svc.inputProcessRecovery(id))
	assert.NotEqual(t, approved.OutputGeneration, svc.inputProcessRecovery(id).OutputGeneration)
}

func TestInputRecoveryFailedReplacementKeepsTheRecoveryPause(t *testing.T) {
	t.Parallel()
	svc, starts := newInputRecoveryService(t, func(int) func(int) error {
		return func(int) error { return fmtRestartRequired() }
	})
	svc.startAgentFn = func(ctx context.Context, options agent.Options, sink agent.ProviderServices) (map[string]string, error) {
		return svc.Agents.StartAgentWith(ctx, options, sink, func(ctx context.Context, options agent.Options, sink agent.ProviderServices) (agent.Agent, error) {
			running, err := starts.start(ctx, options, sink)
			if err == nil && starts.count() == 2 {
				fresh := running.(*recoveryAgent)
				fresh.mu.Lock()
				fresh.turnState = agent.TurnState{Active: true, Steerable: true}
				fresh.mu.Unlock()
				fresh.PublishTurnActive()
			}
			return running, err
		})
	}
	const id = "failed-recovery-runtime"
	seedRecoveryAgent(t, svc, id, "saved-thread")
	require.ErrorIs(t, svc.ensureAgentReadyForInput(id), agent.ErrInputProcessRestartRequired)
	approved := svc.inputProcessRecovery(id)
	require.NotNil(t, approved)
	require.ErrorIs(t, svc.recoverAgentInputProcess(id, approved), agent.ErrInputProcessRestartRequired)
	snapshot, err := svc.InputQueue.Snapshot(t.Context(), id)
	require.NoError(t, err)
	assert.Equal(t, leapmuxv1.AgentInputQueuePauseReason_AGENT_INPUT_QUEUE_PAUSE_REASON_PROCESS_RECOVERY, snapshot.PauseReason,
		"existing question answers must retain the recovery-pause dispensation")
	assert.True(t, snapshot.ActiveTurn)
	assert.True(t, snapshot.ActiveTurnSteerable)
	assert.False(t, starts.fake(1).wasStopped())
	assert.Equal(t, 2, starts.count(), "failed preparation cannot consume another approval")
}

func TestInputRecoveryKeepsHiddenWorkUntilApproval(t *testing.T) {
	t.Parallel()
	for _, kind := range []bgtask.Kind{bgtask.KindShell, bgtask.KindSubagent} {
		for _, status := range []bgtask.Status{bgtask.StatusPending, bgtask.StatusRunning} {
			t.Run(fmt.Sprintf("kind %d status %d", kind, status), func(t *testing.T) {
				t.Parallel()
				svc, starts := newInputRecoveryService(t, staleFirstInputPreparation)
				const id = "hidden-work-agent"
				seedRecoveryAgent(t, svc, id, "saved-thread")
				require.NoError(t, svc.ensureAgentRunning(id, resumeStoredSession, interactiveStart))
				sink := starts.sinkOf(1)
				for index := 0; index <= bgtask.MaxTasks; index++ {
					require.NoError(t, sink.UpsertBackgroundTask(bgtask.Upsert{
						RowKey: fmt.Sprintf("task-%d", index), Kind: kind, Status: status,
					}))
				}
				for index := 1; index <= bgtask.MaxTasks; index++ {
					require.NoError(t, sink.CloseBackgroundTask(fmt.Sprintf("task-%d", index), bgtask.StatusSucceeded))
				}
				rows, err := svc.Output.LoadBackgroundTasks(t.Context(), id)
				require.NoError(t, err)
				require.Len(t, rows, bgtask.MaxTasks)
				var sawActiveTask0 bool
				for _, row := range rows {
					if row.RowKey == "task-0" {
						sawActiveTask0 = true
						assert.False(t, row.Status.IsFinished())
					} else {
						assert.True(t, row.Status.IsFinished())
					}
				}
				assert.True(t, sawActiveTask0, "active task-0 must never be evicted")
				err = svc.ensureAgentReadyForInput(id)
				require.ErrorIs(t, err, agent.ErrInputProcessRestartRequired)
				assert.Equal(t, 1, starts.count())
				assert.False(t, starts.fake(0).wasStopped())
				assert.EqualValues(t, 1, svc.Output.AgentActivitySnapshot(id, id).ActiveTasks)
				cache := svc.Output.bgTaskCache(id)
				cache.Mu.Lock()
				cache.seeded = false
				cache.evictedActive = registryWorkingSet[string]{}
				cache.Mu.Unlock()
				_, err = svc.Output.LoadBackgroundTasks(t.Context(), id)
				require.NoError(t, err)
				assert.EqualValues(t, 1, svc.Output.AgentActivitySnapshot(id, id).ActiveTasks, "reseeding restores hidden working rows")
				require.NoError(t, sink.CloseBackgroundTask("task-0", bgtask.StatusSucceeded))
				assert.Zero(t, svc.Output.AgentActivitySnapshot(id, id).ActiveTasks)
				approveRecoveryInput(t, svc, id)
				assert.Equal(t, 2, starts.count())
				assert.True(t, starts.fake(0).wasStopped())
			})
		}
	}
}

type workingBackgroundTaskReadFault struct{ db.DBTX }

func (store workingBackgroundTaskReadFault) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	if strings.Contains(query, "-- name: ListWorkingAgentBackgroundTaskActivity :many") {
		return nil, assert.AnError
	}
	return store.DBTX.QueryContext(ctx, query, args...)
}

func TestInputRecoveryInvalidApprovalStopsNothing(t *testing.T) {
	t.Parallel()
	svc, starts := newInputRecoveryService(t, staleFirstInputPreparation)
	const id = "invalid-approval"
	seedRecoveryAgent(t, svc, id, "saved-thread")
	require.ErrorIs(t, svc.ensureAgentReadyForInput(id), agent.ErrInputProcessRestartRequired)
	for _, invalid := range []*leapmuxv1.AgentInputProcessRecovery{
		nil, {}, {OutputGeneration: -1, AgentSessionId: "saved-thread", AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX, ProcessInstanceId: "process-instance"},
		{OutputGeneration: 1, AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX, ProcessInstanceId: "process-instance"},
		{OutputGeneration: 1, AgentSessionId: "saved-thread", ProcessInstanceId: "process-instance"},
		{OutputGeneration: 1, AgentSessionId: "saved-thread", AgentProvider: -1, ProcessInstanceId: "process-instance"},
		{OutputGeneration: 1, AgentSessionId: "saved-thread", AgentProvider: 999999, ProcessInstanceId: "process-instance"},
		{OutputGeneration: 1, AgentSessionId: "saved-thread", AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX},
	} {
		require.ErrorIs(t, svc.recoverAgentInputProcess(id, invalid), inputqueue.ErrInvalidInput)
	}
	assert.Equal(t, 1, starts.count())
	assert.False(t, starts.fake(0).wasStopped())
}

// recoveryIntentStore runs each hook around the real conditional write. A
// zero-row result therefore comes from the SQL condition, not a fake result.
type recoveryIntentStore struct {
	db.DBTX
	before func(context.Context) error
	after  func(context.Context) error
	writes atomic.Int32
}

func (store *recoveryIntentStore) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	if !strings.Contains(query, "-- name: MarkAgentResumedForInputRecovery :execrows") {
		return store.DBTX.ExecContext(ctx, query, args...)
	}
	store.writes.Add(1)
	if store.before != nil {
		if err := store.before(ctx); err != nil {
			return nil, err
		}
	}
	result, err := store.DBTX.ExecContext(ctx, query, args...)
	if err != nil {
		return result, err
	}
	if store.after != nil {
		if err := store.after(ctx); err != nil {
			return nil, err
		}
	}
	return result, nil
}

func TestInputRecoveryApprovalAuthorizesWorkThatStartsAfterResumeIntent(t *testing.T) {
	for _, work := range []string{"turn", "background task", "root control", "descendant nonblocking control"} {
		t.Run(work, func(t *testing.T) {
			t.Parallel()
			svc, starts := newInputRecoveryService(t, staleFirstInputPreparation)
			const id = "late-work-agent"
			seedRecoveryAgent(t, svc, id, "saved-thread")
			require.ErrorIs(t, svc.ensureAgentReadyForInput(id), agent.ErrInputProcessRestartRequired)
			queries := db.New(svc.DB)
			if work == "descendant nonblocking control" {
				require.NoError(t, queries.CreateChildAgent(t.Context(), db.CreateChildAgentParams{
					ID: "child", ParentAgentID: sql.NullString{String: id, Valid: true}, WorkingDir: t.TempDir(), AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX,
				}))
			}
			hook := &recoveryIntentStore{DBTX: svc.DB, after: func(ctx context.Context) error {
				switch work {
				case "turn":
					starts.sinkOf(1).SetTurnState(agent.TurnState{Active: true}, 1)
					return nil
				case "background task":
					return starts.sinkOf(1).UpsertBackgroundTask(bgtask.Upsert{RowKey: "late-task", Kind: bgtask.KindShell, Status: bgtask.StatusRunning})
				default:
					owner := id
					if work == "descendant nonblocking control" {
						owner = "child"
						_, err := queries.StoreControlRequest(ctx, db.StoreControlRequestParams{AgentID: owner, RequestID: "late-control", Payload: []byte(`{}`)})
						return err
					}
					createTestControlRequest(t, ctx, svc.Output, testControlRequestParams{AgentID: owner, RequestID: "late-control", Payload: []byte(`{}`)})
					return nil
				}
			}}
			svc.Queries = db.New(hook)
			assert.Zero(t, hook.writes.Load(), "no destructive recovery runs before approval")
			assert.False(t, starts.fake(0).wasStopped())
			approveRecoveryInput(t, svc, id)
			assert.EqualValues(t, 1, hook.writes.Load())
			assert.Equal(t, 2, starts.count())
			assert.True(t, starts.fake(0).wasStopped(), "approval covers late native work")
			row, err := queries.GetAgentByID(t.Context(), id)
			require.NoError(t, err)
			assert.EqualValues(t, 1, row.Resumed)
			assert.Equal(t, "saved-thread", row.AgentSessionID)
			if work == "root control" || work == "descendant nonblocking control" {
				owner := id
				if work == "descendant nonblocking control" {
					owner = "child"
				}
				controls, err := svc.Output.ListControlRequests(t.Context(), owner)
				require.NoError(t, err)
				if work == "descendant nonblocking control" {
					assert.Len(t, controls, 1)
				} else {
					assert.Empty(t, controls)
				}
			}
		})
	}
}

func TestInputRecoveryIntentWriteRefusesFaultAndClosedRow(t *testing.T) {
	t.Parallel()
	for _, change := range []string{"write fault", "closed row"} {
		t.Run(change, func(t *testing.T) {
			t.Parallel()
			svc, starts := newInputRecoveryService(t, func(int) func(int) error {
				return func(int) error { return fmtRestartRequired() }
			})
			const id = "intent-agent"
			seedRecoveryAgent(t, svc, id, "saved-thread")
			require.NoError(t, svc.ensureAgentRunning(id, resumeIfConversation, interactiveStart))
			svc.Output.WaitActivityRefreshes()
			require.ErrorIs(t, svc.ensureAgentReadyForInput(id), agent.ErrInputProcessRestartRequired)
			approved := svc.inputProcessRecovery(id)
			require.NotNil(t, approved)
			queries := db.New(svc.DB)
			hook := &recoveryIntentStore{DBTX: svc.DB, before: func(ctx context.Context) error {
				if change == "write fault" {
					return assert.AnError
				}
				_, err := queries.CloseAgent(ctx, id)
				return err
			}}
			svc.Queries = db.New(hook)
			err := svc.recoverAgentInputProcess(id, approved)
			require.Error(t, err)
			if change == "write fault" {
				require.ErrorIs(t, err, assert.AnError)
			} else {
				require.ErrorIs(t, err, inputqueue.ErrConflict)
			}
			assert.Equal(t, int32(1), hook.writes.Load())
			assert.Equal(t, 1, starts.count())
			assert.False(t, starts.fake(0).wasStopped())
			texts, _ := starts.fake(0).sent()
			assert.Empty(t, texts)
			row, err := queries.GetAgentByID(t.Context(), id)
			require.NoError(t, err)
			assert.Zero(t, row.Resumed)
			assert.Equal(t, "saved-thread", row.AgentSessionID)
			assert.Equal(t, change == "closed row", row.ClosedAt.Valid)
		})
	}
}

func TestInputRecoveryRechecksLifecycleAfterHeldPreparation(t *testing.T) {
	t.Parallel()
	for _, change := range []string{"close", "archive", "shutdown", "settings"} {
		t.Run(change, func(t *testing.T) {
			t.Parallel()
			ctx := testutil.DeadlineContext(t)
			entered := make(chan struct{})
			releasePreparation := make(chan struct{})
			release := sync.OnceFunc(func() { close(releasePreparation) })
			defer release()
			svc, starts := newInputRecoveryService(t, func(launch int) func(int) error {
				if launch != 1 {
					return nil
				}
				return func(int) error {
					close(entered)
					<-releasePreparation
					return fmtRestartRequired()
				}
			})
			const id = "preparation-agent"
			seedRecoveryAgent(t, svc, id, "saved-thread")
			require.NoError(t, svc.ensureAgentRunning(id, resumeIfConversation, interactiveStart))
			svc.Output.WaitActivityRefreshes()
			var replacementOptions agent.Options
			workingStart := svc.startAgentFn
			svc.startAgentFn = func(ctx context.Context, opts agent.Options, sink agent.ProviderServices) (map[string]string, error) {
				replacementOptions = opts
				return workingStart(ctx, opts, sink)
			}
			result := make(chan error, 1)
			go func() { result <- svc.ensureAgentReadyForInput(id) }()
			select {
			case <-entered:
			case <-ctx.Done():
				t.Fatal("preparation did not reach the barrier")
			}
			switch change {
			case "close":
				svc.closeAgentTabCommon("", id, worktreeCloseChoice{Action: leapmuxv1.WorktreeAction_WORKTREE_ACTION_UNSPECIFIED}, nil)
			case "archive":
				_, err := svc.Queries.SetAgentWorkspaceArchived(ctx, db.SetAgentWorkspaceArchivedParams{ID: id, WorkspaceArchived: true})
				require.NoError(t, err)
			case "shutdown":
				svc.Shutdown()
			case "settings":
				_, err := svc.DB.ExecContext(ctx, "UPDATE agents SET options = ? WHERE id = ?", marshalOptions(map[string]string{
					agent.OptionIDModel: "gpt-6.1", agent.OptionIDEffort: "high", agent.OptionIDPermissionMode: "default",
				}), id)
				require.NoError(t, err)
			}
			release()
			select {
			case err := <-result:
				if change == "settings" {
					require.ErrorIs(t, err, agent.ErrInputProcessRestartRequired)
				} else {
					require.Error(t, err)
				}
			case <-ctx.Done():
				t.Fatal("recovery did not finish after preparation released")
			}
			if change == "settings" {
				approveRecoveryInput(t, svc, id)
				require.Equal(t, 2, starts.count())
				assert.Equal(t, "saved-thread", replacementOptions.Session.ResumeID())
				assert.Equal(t, "gpt-6.1", replacementOptions.Options[agent.OptionIDModel])
				assert.Equal(t, "high", replacementOptions.Options[agent.OptionIDEffort])
				assert.Equal(t, "default", replacementOptions.PermissionMode())
			} else {
				assert.Equal(t, 1, starts.count(), "the lifecycle change prevents a replacement")
			}
			for index := range starts.count() {
				texts, _ := starts.fake(index).sent()
				assert.Empty(t, texts)
			}
		})
	}
}
