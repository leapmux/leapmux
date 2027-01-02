package service

import (
	"context"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/rpcaccess"
	"github.com/leapmux/leapmux/internal/util/sqltime"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/claude/claudetest"
	"github.com/leapmux/leapmux/internal/worker/channel"
	"github.com/leapmux/leapmux/internal/worker/computer"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/leapmux/leapmux/internal/worker/inputqueue"
	"github.com/leapmux/leapmux/internal/worker/mediarecord"
	"github.com/leapmux/leapmux/internal/worker/terminal"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"
)

// testTabOwner owns every tab that a test hands to ApplyTabArchiveState, the
// way one hub response's owner_user_id owns every tab it lists.
var testTabOwner = userid.MustNew("user-1")

// applyArchive drives the lifecycle operation the way its one production
// caller does -- the orphan reconciler, through the ApplyArchiveState hook.
// There is no RPC for it: the Hub nudges, and the reconcile pass applies.
func applyArchive(t *testing.T, svc *Service, state leapmuxv1.WorkspaceArchiveState, tabs ...*leapmuxv1.TabIdent) []string {
	t.Helper()
	resumeAgentIDs, err := svc.ApplyTabArchiveState(context.Background(), state, testTabOwner, tabs)
	require.NoError(t, err)
	return resumeAgentIDs
}

// agentStateLevelsAfter collects live AgentStateLevel updates for one agent
// recorded after startIdx on a private-event subscription.
func agentStateLevelsAfter(rec *privateEventRecorder, startIdx int, agentID string) []*leapmuxv1.AgentStateLevel {
	var out []*leapmuxv1.AgentStateLevel
	for _, evt := range rec.snapshot()[startIdx:] {
		if st := evt.GetStateUpdate().GetAgentState(); st != nil && st.GetAgentId() == agentID {
			out = append(out, st)
		}
	}
	return out
}

func TestWorkspaceArchive_StopsProcessesAndPreservesTabData(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, _, _ := setupTestService(t)
	const agentID = "archive-agent"
	const terminalID = "archive-terminal"
	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
		ID: agentID, WorkingDir: t.TempDir(),
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		Resumed:       1,
	}))
	require.NoError(t, svc.Queries.UpdateAgentSessionID(ctx, db.UpdateAgentSessionIDParams{
		AgentSessionID: "session-archive", ID: agentID,
	}))
	_, err := svc.Queries.CreateMessage(ctx, db.CreateMessageParams{
		ID: "message-1", AgentID: agentID, Source: leapmuxv1.MessageSource_MESSAGE_SOURCE_USER,
		Content: []byte("preserved transcript"), ContentCompression: leapmuxv1.ContentCompression_CONTENT_COMPRESSION_NONE,
		SupplementalContentCompression: leapmuxv1.ContentCompression_CONTENT_COMPRESSION_NONE,
		SpanLines:                      "[]",
		CreatedAt:                      sqltime.NewSQLiteTime(time.Now()),
	})
	require.NoError(t, err)
	_, err = svc.Agents.StartAgentWith(ctx, agent.Options{
		AgentID: agentID, WorkingDir: t.TempDir(),
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
	}, newTestRootOutputSink(t, svc.Output, agentID, leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE), claudetest.StartEcho)
	require.NoError(t, err)

	terminalDir := t.TempDir()
	require.NoError(t, svc.Queries.UpsertTerminal(ctx, db.UpsertTerminalParams{
		ID: terminalID, WorkingDir: terminalDir,
		Shell: testutil.TestShell(), Cols: 80, Rows: 24, Screen: []byte{},
	}))
	require.NoError(t, svc.Terminals.StartTerminal(ctx, terminal.Options{
		ID: terminalID, Shell: testutil.TestShell(), WorkingDir: terminalDir, Cols: 80, Rows: 24,
	}, svc.makeTerminalOutputFn(terminalID), svc.makeTerminalExitFn()))
	testutil.RegisterTerminalCleanup(t, svc.Terminals, terminalID)
	require.True(t, svc.Terminals.AppendOutput(terminalID, []byte("preserved terminal output")))

	worktreePath := t.TempDir()
	_, err = svc.Queries.CreateWorktree(ctx, db.CreateWorktreeParams{
		ID: "worktree-1", WorktreePath: worktreePath, RepoRoot: t.TempDir(), RepoGitDir: regularRepositoryGitDirForTest(t, t.TempDir()), BranchName: "archive-test",
	})
	require.NoError(t, err)
	for _, tab := range []*leapmuxv1.TabIdent{
		{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: agentID},
		{TabType: leapmuxv1.TabType_TAB_TYPE_TERMINAL, TabId: terminalID},
	} {
		require.NoError(t, svc.Queries.AddWorktreeTab(ctx, db.AddWorktreeTabParams{
			WorktreeID: "worktree-1", TabType: tab.GetTabType(), TabID: tab.GetTabId(),
		}))
	}
	filePath := testutil.NativeAbsPath("/tmp/archive-preserved.txt")
	require.NoError(t, svc.TabPayloads.Register(ctx, RegisterTabPayloadParams{
		UserID: "user-1", TabID: "archive-file", Payload: &leapmuxv1.TabPayload{
			Kind: &leapmuxv1.TabPayload_File{File: &leapmuxv1.FileTabPayload{FilePath: filePath}},
		},
	}))
	createTestControlRequest(t, ctx, svc.Output, testControlRequestParams{
		AgentID: agentID, RequestID: "control-1", Payload: []byte("pending"), ClaimToken: "claim-1",
	})
	require.NoError(t, svc.InputQueue.ScheduleAutoRetry(ctx, agentID, agent.AutoRetrySchedule{
		Kind:          leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_AUTO_RETRY_SERVER_ERROR,
		SourcePayload: []byte(`{"error":"overloaded"}`),
	}))
	var agentCleanup, terminalCleanup atomic.Bool
	svc.agentCleanups.register(agentID, func() { agentCleanup.Store(true) })
	svc.terminalCleanups.register(terminalID, func() { terminalCleanup.Store(true) })

	applyArchive(t, svc,
		leapmuxv1.WorkspaceArchiveState_WORKSPACE_ARCHIVE_STATE_ARCHIVED,
		&leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: agentID},
		&leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_TERMINAL, TabId: terminalID},
		&leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_FILE, TabId: "archive-file"})

	assert.False(t, svc.Agents.HasAgent(agentID))
	assert.False(t, svc.Terminals.IsRunning(terminalID))
	agentRow, err := svc.Queries.GetAgentByID(ctx, agentID)
	require.NoError(t, err)
	assert.True(t, agentRow.WorkspaceArchived)
	assert.False(t, agentRow.ClosedAt.Valid)
	terminalRow, err := svc.Queries.GetTerminal(ctx, terminalID)
	require.NoError(t, err)
	assert.True(t, terminalRow.WorkspaceArchived)
	assert.False(t, terminalRow.ClosedAt.Valid)
	assert.Contains(t, string(terminalRow.Screen), "preserved terminal output")
	messages, err := svc.Queries.ListAllMessagesByAgentID(ctx, db.ListAllMessagesByAgentIDParams{AgentID: agentID})
	require.NoError(t, err)
	require.Len(t, messages, 1)
	assert.Equal(t, []byte("preserved transcript"), messages[0].Content)
	links, err := svc.Queries.CountWorktreeTabs(ctx, "worktree-1")
	require.NoError(t, err)
	assert.Equal(t, int64(2), links)
	payload, err := svc.TabPayloads.Get(ctx, "user-1", "archive-file")
	require.NoError(t, err)
	assert.Equal(t, filePath, payload.GetFile().GetFilePath())
	controls, err := svc.Output.ListControlRequests(ctx, agentID)
	require.NoError(t, err)
	assert.Empty(t, controls)
	// The archive removes the agent's scheduled retry, and unarchiving cannot
	// bring one back: the scheduler refuses an archived agent, so a provider
	// report that arrives late, while the workspace is archived, stores
	// nothing that the unarchive could resume.
	queueSnapshot, err := svc.InputQueue.Snapshot(ctx, agentID)
	require.NoError(t, err)
	assert.Empty(t, queueSnapshot.Items)
	err = svc.InputQueue.ScheduleAutoRetry(ctx, agentID, agent.AutoRetrySchedule{
		Kind:          leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_AUTO_RETRY_SERVER_ERROR,
		SourcePayload: []byte(`{"error":"overloaded"}`),
	})
	require.ErrorIs(t, err, inputqueue.ErrConflict, "an archived agent refuses a new retry")
	applyArchive(t, svc, leapmuxv1.WorkspaceArchiveState_WORKSPACE_ARCHIVE_STATE_ACTIVE,
		&leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: agentID})
	queueSnapshot, err = svc.InputQueue.Snapshot(ctx, agentID)
	require.NoError(t, err)
	assert.Empty(t, queueSnapshot.Items, "the unarchived agent has no retry to resume")
	assert.True(t, agentCleanup.Load())
	assert.True(t, terminalCleanup.Load())
}

// TestWorkspaceArchive_StopsAnAgentThatOwnsNoProcess covers the tab that is
// already INACTIVE when the archive lands -- a worker restart, or a tab the
// user opened and never talked to. There is nothing to stop, so the DB write
// and the broadcast are the whole operation, and a client watching that tab
// still has to be told which state it settled in.
func TestWorkspaceArchive_StopsAnAgentThatOwnsNoProcess(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, _, _ := setupTestService(t)
	const agentID = "archive-inactive"
	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
		ID: agentID, WorkingDir: t.TempDir(),
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
	}))
	require.False(t, svc.Agents.HasAgent(agentID))
	rec := startPrivateEventRecorder(t, svc, leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_AGENTS)
	before := len(rec.snapshot())

	applyArchive(t, svc,
		leapmuxv1.WorkspaceArchiveState_WORKSPACE_ARCHIVE_STATE_ARCHIVED,
		&leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: agentID})

	row, err := svc.Queries.GetAgentByID(ctx, agentID)
	require.NoError(t, err)
	assert.True(t, row.WorkspaceArchived)
	assert.False(t, row.ClosedAt.Valid, "archival preserves the open row")
	// The state update reaches a private-event subscriber asynchronously, so this
	// waits for it rather than reading once: the DB write above is what the handler
	// completes synchronously, and the delivery trails it.
	var states []*leapmuxv1.AgentStateLevel
	testutil.AssertEventually(t, func() bool {
		states = agentStateLevelsAfter(rec, before, agentID)
		return len(states) == 1
	}, "archival broadcasts the agent's settled state")
	assert.Equal(t, leapmuxv1.AgentStatus_AGENT_STATUS_INACTIVE, states[0].GetStatus())
	assert.True(t, states[0].GetWorkspaceArchived())
}

// TestWorkspaceArchive_StopsEveryTabInTheRequest covers the LIST, which the
// single-tab cases cannot: a workspace normally holds several agents and
// terminals, and a loop that stopped the first and returned -- or that stopped
// the agents and skipped the terminals -- passes every other test in this file.
func TestWorkspaceArchive_StopsEveryTabInTheRequest(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, _, _ := setupTestService(t)
	agentIDs := []string{"multi-agent-1", "multi-agent-2", "multi-agent-3"}
	terminalIDs := []string{"multi-terminal-1", "multi-terminal-2"}
	tabs := make([]*leapmuxv1.TabIdent, 0, len(agentIDs)+len(terminalIDs))
	for _, agentID := range agentIDs {
		require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
			ID: agentID, WorkingDir: t.TempDir(),
			AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		}))
		_, err := svc.Agents.StartAgentWith(ctx, agent.Options{
			AgentID: agentID, WorkingDir: t.TempDir(),
			AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		}, newTestRootOutputSink(t, svc.Output, agentID, leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE), claudetest.StartEcho)
		require.NoError(t, err)
		require.True(t, svc.Agents.HasAgent(agentID))
		tabs = append(tabs, &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: agentID})
	}
	for _, terminalID := range terminalIDs {
		terminalDir := t.TempDir()
		require.NoError(t, svc.Queries.UpsertTerminal(ctx, db.UpsertTerminalParams{
			ID: terminalID, WorkingDir: terminalDir,
			Shell: testutil.TestShell(), Cols: 80, Rows: 24, Screen: []byte{},
		}))
		require.NoError(t, svc.Terminals.StartTerminal(ctx, terminal.Options{
			ID: terminalID, Shell: testutil.TestShell(), WorkingDir: terminalDir, Cols: 80, Rows: 24,
		}, svc.makeTerminalOutputFn(terminalID), svc.makeTerminalExitFn()))
		testutil.RegisterTerminalCleanup(t, svc.Terminals, terminalID)
		require.True(t, svc.Terminals.IsRunning(terminalID))
		tabs = append(tabs, &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_TERMINAL, TabId: terminalID})
	}

	applyArchive(t, svc, leapmuxv1.WorkspaceArchiveState_WORKSPACE_ARCHIVE_STATE_ARCHIVED, tabs...)

	for _, agentID := range agentIDs {
		assert.False(t, svc.Agents.HasAgent(agentID), "agent %s must stop", agentID)
		row, err := svc.Queries.GetAgentByID(ctx, agentID)
		require.NoError(t, err)
		assert.True(t, row.WorkspaceArchived, "agent %s must record the archive", agentID)
	}
	for _, terminalID := range terminalIDs {
		assert.False(t, svc.Terminals.IsRunning(terminalID), "terminal %s must stop", terminalID)
		row, err := svc.Queries.GetTerminal(ctx, terminalID)
		require.NoError(t, err)
		assert.True(t, row.WorkspaceArchived, "terminal %s must record the archive", terminalID)
	}
}

// TestWorkspaceArchive_DuplicateArchiveIsANoOp pins the idempotency the Hub
// relies on: the reconciler re-sends the authoritative state on EVERY pass, so
// a second ARCHIVED for a tab already archived must run no teardown at all.
// Re-running it would retire a control socket that a legitimate later spawn had
// registered, and re-broadcast a settled state on every hourly pass.
func TestWorkspaceArchive_DuplicateArchiveIsANoOp(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, _, _ := setupTestService(t)
	const agentID = "archive-twice"
	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
		ID: agentID, WorkingDir: t.TempDir(),
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
	}))
	var firstCleanup atomic.Bool
	svc.agentCleanups.register(agentID, func() { firstCleanup.Store(true) })

	tab := &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: agentID}
	applyArchive(t, svc, leapmuxv1.WorkspaceArchiveState_WORKSPACE_ARCHIVE_STATE_ARCHIVED, tab)
	require.True(t, firstCleanup.Load(), "the first archive runs the teardown")
	firstQueue, err := svc.InputQueue.Snapshot(ctx, agentID)
	require.NoError(t, err)

	// A fresh cleanup under the same id: the second request must leave it
	// registered, which no assertion on the FIRST one could tell apart from a
	// teardown that simply found an empty registry.
	var secondCleanup atomic.Bool
	svc.agentCleanups.register(agentID, func() { secondCleanup.Store(true) })

	applyArchive(t, svc, leapmuxv1.WorkspaceArchiveState_WORKSPACE_ARCHIVE_STATE_ARCHIVED, tab)

	assert.False(t, secondCleanup.Load(), "an archive that changes no row runs no teardown")
	secondQueue, err := svc.InputQueue.Snapshot(ctx, agentID)
	require.NoError(t, err)
	assert.Equal(t, firstQueue.Revision, secondQueue.Revision, "an unchanged archive must not mutate the queue")
	row, err := svc.Queries.GetAgentByID(ctx, agentID)
	require.NoError(t, err)
	assert.True(t, row.WorkspaceArchived)
}

func TestWorkspaceArchive_PausesAndRestoresAnUnpausedInputQueue(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, _, _ := setupTestService(t)
	const agentID = "queued-agent"
	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
		ID: agentID, WorkingDir: t.TempDir(),
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
	}))
	_, err := svc.InputQueue.TurnStarted(ctx, agentID, false)
	require.NoError(t, err)
	_, err = svc.InputQueue.Enqueue(ctx, inputqueue.NewItem{
		ID: "queued", AgentID: agentID, Text: "after unarchive",
		Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE,
	})
	require.NoError(t, err)
	_, _, _, err = svc.InputQueue.BeginEdit(ctx, agentID, "queued", "client-1", false)
	require.NoError(t, err)
	tab := &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: agentID}

	_, err = svc.ApplyTabArchiveState(ctx, leapmuxv1.WorkspaceArchiveState_WORKSPACE_ARCHIVE_STATE_ARCHIVED, testTabOwner, []*leapmuxv1.TabIdent{tab})
	require.NoError(t, err)
	archived, err := svc.InputQueue.Snapshot(ctx, agentID)
	require.NoError(t, err)
	assert.True(t, archived.Paused)
	assert.False(t, archived.ActiveTurn)
	assert.Equal(t, leapmuxv1.AgentInputQueuePauseReason_AGENT_INPUT_QUEUE_PAUSE_REASON_AGENT_STOPPED, archived.PauseReason)

	_, err = svc.ApplyTabArchiveState(ctx, leapmuxv1.WorkspaceArchiveState_WORKSPACE_ARCHIVE_STATE_ACTIVE, testTabOwner, []*leapmuxv1.TabIdent{tab})
	require.NoError(t, err)
	active, err := svc.InputQueue.Snapshot(ctx, agentID)
	require.NoError(t, err)
	assert.False(t, active.Paused)
	assert.False(t, active.ActiveTurn)
	require.Len(t, active.Items, 1)
}

func TestWorkspaceArchive_PreservesAManualQueuePause(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, _, _ := setupTestService(t)
	const agentID = "manually-paused-agent"
	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
		ID: agentID, WorkingDir: t.TempDir(),
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
	}))
	_, err := svc.InputQueue.TurnStarted(ctx, agentID, false)
	require.NoError(t, err)
	_, err = svc.InputQueue.SetPaused(ctx, agentID, true)
	require.NoError(t, err)
	tab := &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: agentID}

	_, err = svc.ApplyTabArchiveState(ctx, leapmuxv1.WorkspaceArchiveState_WORKSPACE_ARCHIVE_STATE_ARCHIVED, testTabOwner, []*leapmuxv1.TabIdent{tab})
	require.NoError(t, err)
	_, err = svc.ApplyTabArchiveState(ctx, leapmuxv1.WorkspaceArchiveState_WORKSPACE_ARCHIVE_STATE_ACTIVE, testTabOwner, []*leapmuxv1.TabIdent{tab})
	require.NoError(t, err)
	snapshot, err := svc.InputQueue.Snapshot(ctx, agentID)
	require.NoError(t, err)
	assert.True(t, snapshot.Paused)
	assert.False(t, snapshot.ActiveTurn)
	assert.Equal(t, leapmuxv1.AgentInputQueuePauseReason_AGENT_INPUT_QUEUE_PAUSE_REASON_MANUAL, snapshot.PauseReason)
}

func TestWorkspaceArchive_PreservesAnExistingAgentStoppedPause(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, _, _ := setupTestService(t)
	const agentID = "crashed-agent"
	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
		ID: agentID, WorkingDir: t.TempDir(),
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
	}))
	_, err := svc.InputQueue.Pause(ctx, agentID, leapmuxv1.AgentInputQueuePauseReason_AGENT_INPUT_QUEUE_PAUSE_REASON_AGENT_STOPPED)
	require.NoError(t, err)
	tab := &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: agentID}

	_, err = svc.ApplyTabArchiveState(ctx, leapmuxv1.WorkspaceArchiveState_WORKSPACE_ARCHIVE_STATE_ARCHIVED, testTabOwner, []*leapmuxv1.TabIdent{tab})
	require.NoError(t, err)
	_, err = svc.ApplyTabArchiveState(ctx, leapmuxv1.WorkspaceArchiveState_WORKSPACE_ARCHIVE_STATE_ACTIVE, testTabOwner, []*leapmuxv1.TabIdent{tab})
	require.NoError(t, err)
	snapshot, err := svc.InputQueue.Snapshot(ctx, agentID)
	require.NoError(t, err)
	assert.True(t, snapshot.Paused)
	assert.Equal(t, leapmuxv1.AgentInputQueuePauseReason_AGENT_INPUT_QUEUE_PAUSE_REASON_AGENT_STOPPED, snapshot.PauseReason)
}

// TestWorkspaceArchive_CancelsAnInFlightStartup covers the startup race.
//
// Archival cancels the startup context and then WAITS for that goroutine's own
// trailing work before it clears the tab's runtime state -- otherwise the
// startup registers a control socket after the teardown ran and nothing ever
// retires it. It must also record the stop as an ARCHIVE rather than as a close
// or a failure: the tab stays open, keeps its worktree decision unmade, and
// starts again on unarchive.
func TestWorkspaceArchive_CancelsAnInFlightStartup(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, _, _ := setupTestService(t)
	const agentID = "archive-starting"
	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
		ID: agentID, WorkingDir: t.TempDir(),
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
	}))
	startupCtx, cancel := context.WithCancel(ctx)
	t.Cleanup(cancel)
	handle := svc.AgentStartup.begin(agentID, cancel)
	require.NotNil(t, handle)

	// Stands in for runAgentStartup: it returns only once the archive cancelled
	// its context, so `settled` is closed strictly before finishEntry.
	settled := make(chan struct{})
	go func() {
		<-startupCtx.Done()
		close(settled)
		svc.AgentStartup.finishEntry(handle)
	}()

	applyArchive(t, svc, leapmuxv1.WorkspaceArchiveState_WORKSPACE_ARCHIVE_STATE_ARCHIVED,
		&leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: agentID})

	select {
	case <-settled:
	default:
		require.FailNow(t, "the archive answered while the startup it cancelled was still running")
	}
	assert.True(t, svc.AgentStartup.archiveStopped(handle),
		"the startup must read the stop as an archive")
	_, closeRaced := svc.AgentStartup.dispositionOf(handle)
	assert.False(t, closeRaced, "archival is not a tab close, so no worktree decision is recorded")
	row, err := svc.Queries.GetAgentByID(ctx, agentID)
	require.NoError(t, err)
	assert.True(t, row.WorkspaceArchived)
	assert.False(t, row.ClosedAt.Valid)
	assert.Empty(t, row.StartupError, "archival is not a startup failure, so the tab stays retryable")
}

func TestWorkspaceArchive_UnarchiveResumesOnlyEligibleAgents(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, _, _ := setupTestService(t)
	recorder := newStartRecorder()
	recorder.install(svc)
	resumer := svc.AgentResumer()
	t.Cleanup(func() { resumer.Stop(nil) })

	for _, testAgent := range []struct {
		id           string
		sessionID    string
		resumed      int64
		startupError string
		closed       bool
	}{
		{id: "eligible", sessionID: "session-eligible", resumed: 1},
		{id: "startup-failed", sessionID: "session-failed", resumed: 1, startupError: "failed"},
		{id: "never-started"},
		{id: "closed", sessionID: "session-closed", resumed: 1, closed: true},
	} {
		require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
			ID: testAgent.id, WorkingDir: t.TempDir(),
			AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
			Resumed:       testAgent.resumed,
		}))
		if testAgent.sessionID != "" {
			require.NoError(t, svc.Queries.UpdateAgentSessionID(ctx, db.UpdateAgentSessionIDParams{
				AgentSessionID: testAgent.sessionID, ID: testAgent.id,
			}))
		}
		if testAgent.startupError != "" {
			require.NoError(t, svc.Queries.SetAgentStartupError(ctx, db.SetAgentStartupErrorParams{
				StartupError: testAgent.startupError, ID: testAgent.id,
			}))
		}
		if testAgent.closed {
			_, err := svc.Queries.CloseAgent(ctx, testAgent.id)
			require.NoError(t, err)
		}
		_, err := svc.Queries.SetAgentWorkspaceArchived(ctx, db.SetAgentWorkspaceArchivedParams{
			WorkspaceArchived: true, ID: testAgent.id,
		})
		require.NoError(t, err)
	}
	require.NoError(t, svc.Queries.UpsertTerminal(ctx, db.UpsertTerminalParams{
		ID: "terminal-exited", Screen: []byte("screen"),
	}))
	_, err := svc.Queries.SetTerminalWorkspaceArchived(ctx, db.SetTerminalWorkspaceArchivedParams{
		WorkspaceArchived: true, ID: "terminal-exited",
	})
	require.NoError(t, err)

	tabs := []*leapmuxv1.TabIdent{
		{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: "eligible"},
		{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: "startup-failed"},
		{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: "never-started"},
		{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: "closed"},
		{TabType: leapmuxv1.TabType_TAB_TYPE_TERMINAL, TabId: "terminal-exited"},
	}
	resumeAgentIDs, err := svc.ApplyTabArchiveState(ctx,
		leapmuxv1.WorkspaceArchiveState_WORKSPACE_ARCHIVE_STATE_ACTIVE, testTabOwner, tabs)
	require.NoError(t, err)
	resumer.Schedule(ctx, resumeAgentIDs)
	testutil.AssertEventually(t, func() bool { return len(recorder.ids()) == 1 }, "eligible unarchive resume")
	assert.Equal(t, []string{"eligible"}, recorder.ids())
	assert.False(t, svc.Terminals.HasTerminal("terminal-exited"), "unarchive never restarts a terminal shell")

	resumeAgentIDs, err = svc.ApplyTabArchiveState(ctx,
		leapmuxv1.WorkspaceArchiveState_WORKSPACE_ARCHIVE_STATE_ACTIVE, testTabOwner, tabs)
	require.NoError(t, err)
	resumer.Schedule(ctx, resumeAgentIDs)
	assert.EventuallyWithT(t, func(collect *assert.CollectT) {
		assert.Equal(collect, []string{"eligible"}, recorder.ids())
	}, 100*time.Millisecond, 10*time.Millisecond)
}

func TestWorkspaceArchive_DatabaseFailureStopsNoProcess(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, _, _ := setupTestService(t)
	const agentID = "archive-db-failure"
	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
		ID: agentID, WorkingDir: t.TempDir(),
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
	}))
	_, err := svc.Agents.StartAgentWith(ctx, agent.Options{
		AgentID: agentID, WorkingDir: t.TempDir(),
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
	}, newTestRootOutputSink(t, svc.Output, agentID, leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE), claudetest.StartEcho)
	require.NoError(t, err)
	t.Cleanup(func() { svc.Agents.StopAndWaitAgent(agentID) })
	_, err = svc.DB.ExecContext(ctx, `
CREATE TRIGGER fail_archive_update
BEFORE UPDATE OF workspace_archived ON agents
BEGIN
  SELECT RAISE(FAIL, 'forced archive failure');
END`)
	require.NoError(t, err)

	_, err = svc.ApplyTabArchiveState(ctx, leapmuxv1.WorkspaceArchiveState_WORKSPACE_ARCHIVE_STATE_ARCHIVED,
		testTabOwner,
		[]*leapmuxv1.TabIdent{{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: agentID}})

	require.Error(t, err)
	assert.True(t, svc.Agents.HasAgent(agentID),
		"a failed flag write must stop no process: the teardown runs only after the commit")
	row, err := svc.Queries.GetAgentByID(ctx, agentID)
	require.NoError(t, err)
	assert.False(t, row.WorkspaceArchived)
}

func TestWorkspaceArchive_InvalidRequestChangesNothing(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, _, _ := setupTestService(t)
	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
		ID: "agent-1", AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
	}))

	// The reconciler drops an unclassifiable row through archivableTabType
	// BEFORE it calls, so these refusals are a backstop for a future caller
	// that forgets that filter. Each must refuse before it writes anything.
	_, err := svc.ApplyTabArchiveState(ctx, leapmuxv1.WorkspaceArchiveState_WORKSPACE_ARCHIVE_STATE_UNSPECIFIED,
		testTabOwner,
		[]*leapmuxv1.TabIdent{{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: "agent-1"}})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "archive_state must be ACTIVE or ARCHIVED")

	_, err = svc.ApplyTabArchiveState(ctx, leapmuxv1.WorkspaceArchiveState_WORKSPACE_ARCHIVE_STATE_ARCHIVED,
		testTabOwner,
		[]*leapmuxv1.TabIdent{{TabType: leapmuxv1.TabType_TAB_TYPE_UNSPECIFIED, TabId: "agent-1"}})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "unspecified type")

	row, err := svc.Queries.GetAgentByID(ctx, "agent-1")
	require.NoError(t, err)
	assert.False(t, row.WorkspaceArchived, "a refused request writes nothing")
}

// archiveTabIDs sorts each tab by the table that stores it. It skips an entry
// that addresses no tab, collapses a repeated tab, and keys a payload-backed
// tab by the owner and its id, because a client-minted id is unique only within
// one account.
func TestArchiveTabIDs(t *testing.T) {
	t.Parallel()

	tab := func(tabType leapmuxv1.TabType, tabID string) *leapmuxv1.TabIdent {
		return &leapmuxv1.TabIdent{TabType: tabType, TabId: tabID}
	}
	owner := userid.MustNew("user-a")

	t.Run("sorts each tab by the table that stores it", func(t *testing.T) {
		set, err := archiveTabIDs(owner, []*leapmuxv1.TabIdent{
			nil,
			{},
			tab(leapmuxv1.TabType_TAB_TYPE_AGENT, ""),
			tab(leapmuxv1.TabType_TAB_TYPE_AGENT, "agent-1"),
			tab(leapmuxv1.TabType_TAB_TYPE_AGENT, "agent-1"),
			tab(leapmuxv1.TabType_TAB_TYPE_TERMINAL, "term-1"),
			tab(leapmuxv1.TabType_TAB_TYPE_FILE, "tab-1"),
			tab(leapmuxv1.TabType_TAB_TYPE_IMAGE, "tab-1"),
		})
		require.NoError(t, err)
		assert.Equal(t, []string{"agent-1"}, set.agents, "a repeated agent is listed once")
		assert.Equal(t, []string{"term-1"}, set.terminals)
		assert.Equal(t, []payloadTabRef{
			{owner: owner, tabID: "tab-1"},
		}, set.payloads, "one owner's id is one row, whatever its payload kind")
	})

	t.Run("an empty request selects nothing", func(t *testing.T) {
		set, err := archiveTabIDs(owner, nil)
		require.NoError(t, err)
		assert.Empty(t, set.agents)
		assert.Empty(t, set.terminals)
		assert.Empty(t, set.payloads)
	})

	t.Run("refuses a payload-backed tab without an owner", func(t *testing.T) {
		for _, tabType := range []leapmuxv1.TabType{leapmuxv1.TabType_TAB_TYPE_FILE, leapmuxv1.TabType_TAB_TYPE_IMAGE, leapmuxv1.TabType_TAB_TYPE_BROWSER} {
			_, err := archiveTabIDs(userid.UserID{}, []*leapmuxv1.TabIdent{
				tab(leapmuxv1.TabType_TAB_TYPE_AGENT, "agent-1"),
				tab(tabType, "tab-1"),
			})
			require.Error(t, err, tabType.String())
			assert.Contains(t, err.Error(), "needs an owner", tabType.String())
		}
	})

	t.Run("needs no owner for tabs whose ids are globally unique", func(t *testing.T) {
		set, err := archiveTabIDs(userid.UserID{}, []*leapmuxv1.TabIdent{
			tab(leapmuxv1.TabType_TAB_TYPE_AGENT, "agent-1"),
			tab(leapmuxv1.TabType_TAB_TYPE_TERMINAL, "term-1"),
		})
		require.NoError(t, err)
		assert.Equal(t, []string{"agent-1"}, set.agents)
		assert.Equal(t, []string{"term-1"}, set.terminals)
	})

	t.Run("refuses a type it cannot classify", func(t *testing.T) {
		_, err := archiveTabIDs(owner, []*leapmuxv1.TabIdent{tab(leapmuxv1.TabType(99), "tab-1")})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "unsupported type")
	})
}

// TestWorkspaceArchive_RefusesEveryWriteRPCOnAnArchivedTab pins the rule that
// moved from four hand-written per-handler guards into the registrars.
//
// The four handlers that carried a guard were the four the browser happened to
// call. Every OTHER write RPC ran, and some wrote state that outlives the
// archive, such as RenameAgent and RenameTerminal. A second client, the
// CLI, or any holder of the write scope reached all of them.
//
// It also asserts the other half of the rule: a READ stays reachable, which is
// what makes an archived workspace browsable rather than merely frozen.
func TestWorkspaceArchive_RefusesEveryWriteRPCOnAnArchivedTab(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, dispatcher, _ := setupTestService(t)
	configureFailoverAccessTest(t, svc)
	const agentID = "archived-agent"
	const terminalID = "archived-terminal"
	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
		ID: agentID, WorkingDir: t.TempDir(), Title: "before",
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
	}))
	seedSideChatAgentCreation(t, svc, agentID, testTabOwner.String(), svc.WorkerID, leapmuxv1.TabType_TAB_TYPE_AGENT)
	require.NoError(t, svc.Queries.UpsertTerminal(ctx, db.UpsertTerminalParams{
		ID: terminalID, WorkingDir: t.TempDir(), Title: "before",
		Shell: testutil.TestShell(), Cols: 80, Rows: 24, Screen: []byte{},
	}))
	const browserTabID = "archived-browser"
	const computerTabID = "archived-computer"
	require.NoError(t, svc.TabPayloads.Register(ctx, RegisterTabPayloadParams{UserID: testTabOwner.String(), TabID: browserTabID, Payload: browserTabPayload("http://localhost:5173/", agentID, "agent-original")}))
	require.NoError(t, svc.TabPayloads.Register(ctx, RegisterTabPayloadParams{UserID: testTabOwner.String(), TabID: computerTabID, Payload: &leapmuxv1.TabPayload{Kind: &leapmuxv1.TabPayload_Computer{Computer: &leapmuxv1.ComputerTabPayload{Mode: leapmuxv1.ComputerSessionMode_COMPUTER_SESSION_MODE_PHYSICAL}}}}))
	_, err := svc.ApplyTabArchiveState(ctx, leapmuxv1.WorkspaceArchiveState_WORKSPACE_ARCHIVE_STATE_ARCHIVED,
		testTabOwner,
		[]*leapmuxv1.TabIdent{
			{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: agentID},
			{TabType: leapmuxv1.TabType_TAB_TYPE_TERMINAL, TabId: terminalID},
			{TabType: leapmuxv1.TabType_TAB_TYPE_BROWSER, TabId: browserTabID},
			{TabType: leapmuxv1.TabType_TAB_TYPE_COMPUTER, TabId: computerTabID},
		})
	require.NoError(t, err)
	// The archive check runs before the availability check: a Worker with no
	// browser refuses an archived tab's write with the archive message too.
	svc.BrowserEnabled = false
	browserBeforeDisabled, err := svc.TabPayloads.Get(ctx, testTabOwner.String(), browserTabID)
	require.NoError(t, err)

	liveDirectOwner := directOwnerCaller(t, "agent:write file:read")
	refused := []struct {
		method string
		req    proto.Message
	}{
		{leapmuxv1connect.WorkerAgentServiceFailoverAgentProcedure, &leapmuxv1.FailoverAgentRequest{AgentId: agentID, RequestId: "failover-archived", TargetProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX}},
		{leapmuxv1connect.WorkerAgentServiceAskSideChatProcedure, &leapmuxv1.AskSideChatRequest{
			ChatId: "chat-1", TurnId: "turn-1", AgentId: agentID, Question: "what changed?",
			Create: &leapmuxv1.SideChatCreation{WorkspaceId: "ws-1", Source: btwSource()},
		}},
		{leapmuxv1connect.WorkerAgentServiceRenameAgentProcedure, &leapmuxv1.RenameAgentRequest{AgentId: agentID, Title: "after"}},
		{leapmuxv1connect.WorkerTabServiceCloseTabProcedure, &leapmuxv1.CloseTabRequest{Tab: agentTabIdent(agentID)}},
		{leapmuxv1connect.WorkerAgentServiceRestartAgentProcedure, &leapmuxv1.RestartAgentRequest{AgentId: agentID}},
		{leapmuxv1connect.WorkerAgentServiceInspectAgentRestartProcedure, &leapmuxv1.InspectAgentRestartRequest{AgentId: agentID}},
		{leapmuxv1connect.WorkerAgentServiceInterruptAgentProcedure, &leapmuxv1.InterruptAgentRequest{AgentId: agentID}},
		{leapmuxv1connect.WorkerAgentInputServiceEnqueueAgentInputProcedure, &leapmuxv1.EnqueueAgentInputRequest{
			AgentId: agentID, InputId: "input-1", Text: "hi",
			Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE,
		}},
		{leapmuxv1connect.WorkerAgentInputServiceBeginQueuedAgentInputEditProcedure, &leapmuxv1.BeginQueuedAgentInputEditRequest{AgentId: agentID, InputId: "input-1", ClientId: "client-1"}},
		{leapmuxv1connect.WorkerAgentInputServiceUpdateQueuedAgentInputProcedure, &leapmuxv1.UpdateQueuedAgentInputRequest{AgentId: agentID, InputId: "input-1", ClientId: "client-1", ExpectedVersion: 1, Text: "changed"}},
		{leapmuxv1connect.WorkerAgentInputServiceCancelQueuedAgentInputEditProcedure, &leapmuxv1.CancelQueuedAgentInputEditRequest{AgentId: agentID, InputId: "input-1", ClientId: "client-1"}},
		{leapmuxv1connect.WorkerAgentInputServiceDeleteQueuedAgentInputProcedure, &leapmuxv1.DeleteQueuedAgentInputRequest{AgentId: agentID, InputId: "input-1"}},
		{leapmuxv1connect.WorkerAgentInputServiceMoveQueuedAgentInputProcedure, &leapmuxv1.MoveQueuedAgentInputRequest{AgentId: agentID, InputId: "input-1"}},
		{leapmuxv1connect.WorkerAgentInputServiceSetAgentInputQueuePausedProcedure, &leapmuxv1.SetAgentInputQueuePausedRequest{AgentId: agentID, Paused: true}},
		{leapmuxv1connect.WorkerAgentInputServiceSteerQueuedAgentInputProcedure, &leapmuxv1.SteerQueuedAgentInputRequest{AgentId: agentID, InputId: "input-1"}},
		{leapmuxv1connect.WorkerAgentInputServicePreemptQueuedAgentInputProcedure, &leapmuxv1.PreemptQueuedAgentInputRequest{AgentId: agentID, InputId: "input-1"}},
		{leapmuxv1connect.WorkerAgentInputServiceAdvanceAgentInputQueueProcedure, &leapmuxv1.AdvanceAgentInputQueueRequest{AgentId: agentID}},
		{leapmuxv1connect.WorkerAgentInputServiceRetryQueuedAgentInputProcedure, &leapmuxv1.RetryQueuedAgentInputRequest{AgentId: agentID, InputId: "input-1"}},
		{leapmuxv1connect.WorkerAgentInputServiceRecoverAgentInputProcessProcedure, &leapmuxv1.RecoverAgentInputProcessRequest{AgentId: agentID,
			Recovery: &leapmuxv1.AgentInputProcessRecovery{OutputGeneration: 1, AgentSessionId: "saved-session", AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX, ProcessInstanceId: "process-instance"},
		}},
		{leapmuxv1connect.WorkerAgentServiceSendAgentRawMessageProcedure, &leapmuxv1.SendAgentRawMessageRequest{AgentId: agentID, Content: "{}"}},
		{leapmuxv1connect.WorkerAgentServiceRecordControlResponseProcedure, &leapmuxv1.RecordControlResponseRequest{AgentId: agentID, RequestId: "req-1", ClaimToken: "claim-1"}},
		{leapmuxv1connect.WorkerAgentServiceAnswerControlProcedure, &leapmuxv1.AnswerControlRequest{AgentId: agentID, RequestId: "req-1", ClaimToken: "claim-1"}},
		{leapmuxv1connect.WorkerAgentServiceAnswerControlGroupProcedure, &leapmuxv1.AnswerControlGroupRequest{AgentId: agentID, Items: []*leapmuxv1.AnswerControlGroupItem{{RequestId: "req-1", ClaimToken: "claim-1"}}}},
		{leapmuxv1connect.WorkerAgentServiceUpdateAgentGoalProcedure, &leapmuxv1.UpdateAgentGoalRequest{AgentId: agentID, Action: leapmuxv1.AgentGoalAction_AGENT_GOAL_ACTION_SET, Objective: "after"}},
		{leapmuxv1connect.WorkerAgentServiceApproveAutoReviewDenialProcedure, &leapmuxv1.ApproveAutoReviewDenialRequest{AgentId: agentID, MessageId: "message-1", ReviewId: "review-1"}},
		{leapmuxv1connect.WorkerAgentServiceRetryAgentTurnProcedure, &leapmuxv1.RetryAgentTurnRequest{AgentId: agentID, TurnId: "turn-1", Model: "gpt-6-luna"}},
		{leapmuxv1connect.WorkerAgentServiceRespondAgentStartupPromptProcedure, &leapmuxv1.RespondAgentStartupPromptRequest{AgentId: agentID, PromptId: "prompt-1", Proceed: true}},
		{leapmuxv1connect.WorkerAgentServiceUpdateAgentSettingsProcedure, &leapmuxv1.UpdateAgentSettingsRequest{AgentId: agentID}},
		{leapmuxv1connect.WorkerAgentServiceAdvanceAgentReadPositionProcedure, &leapmuxv1.AdvanceAgentReadPositionRequest{AgentId: agentID, Seq: 1}},
		{leapmuxv1connect.WorkerTerminalServiceRenameTerminalProcedure, &leapmuxv1.RenameTerminalRequest{TerminalId: terminalID, Title: "after"}},
		{leapmuxv1connect.WorkerTabServiceCloseTabProcedure, &leapmuxv1.CloseTabRequest{Tab: terminalTabIdent(terminalID)}},
		{leapmuxv1connect.WorkerTerminalServiceSendInputProcedure, &leapmuxv1.SendInputRequest{TerminalId: terminalID, Data: []byte("x")}},
		{leapmuxv1connect.WorkerTerminalServiceResizeTerminalProcedure, &leapmuxv1.ResizeTerminalRequest{TerminalId: terminalID, Cols: 10, Rows: 10}},
		{leapmuxv1connect.WorkerTerminalServiceRestartTerminalProcedure, &leapmuxv1.RestartTerminalRequest{TerminalId: terminalID}},
		{leapmuxv1connect.WorkerBrowserServiceActOnBrowserProcedure, &leapmuxv1.ActOnBrowserRequest{Target: &leapmuxv1.BrowserTarget{TabId: browserTabID}, Action: &leapmuxv1.ActOnBrowserRequest_NavigateUrl{NavigateUrl: "about:blank"}}},
		{leapmuxv1connect.WorkerBrowserServiceSendBrowserInputProcedure, &leapmuxv1.SendBrowserInputRequest{TabId: browserTabID, ViewerId: "viewer-1", Seq: 1}},
		{leapmuxv1connect.WorkerBrowserServiceSetBrowserControlProcedure, &leapmuxv1.SetBrowserControlRequest{TabId: browserTabID, Controller: leapmuxv1.BrowserController_BROWSER_CONTROLLER_AGENT}},
		{leapmuxv1connect.WorkerBrowserServiceBindBrowserTabProcedure, &leapmuxv1.BindBrowserTabRequest{TabId: browserTabID, AgentId: "agent-proposed"}},
		{leapmuxv1connect.WorkerBrowserServiceSetBrowserPickerProcedure, &leapmuxv1.SetBrowserPickerRequest{TabId: browserTabID, Active: true, ActivationId: "activation-1"}},
		{leapmuxv1connect.WorkerBrowserServiceProvideBrowserFilesProcedure, &leapmuxv1.ProvideBrowserFilesRequest{TabId: browserTabID, ChooserId: "chooser1", Files: []*leapmuxv1.BrowserProvidedFile{{FileName: "a.txt", Data: []byte("x")}}}},
		{leapmuxv1connect.WorkerBrowserServiceOpenBrowserCdpEndpointProcedure, &leapmuxv1.OpenBrowserCdpEndpointRequest{TabId: browserTabID}},
		{leapmuxv1connect.WorkerBrowserServiceCheckBrowserCloseProcedure, &leapmuxv1.CheckBrowserCloseRequest{TabIds: []string{browserTabID}}},
		{leapmuxv1connect.WorkerBrowserServiceCaptureBrowserViewportMatrixProcedure, &leapmuxv1.CaptureBrowserViewportMatrixRequest{Target: &leapmuxv1.BrowserTarget{TabId: browserTabID}}},
		{leapmuxv1connect.WorkerComputerServiceActOnComputerProcedure, &leapmuxv1.ActOnComputerRequest{TabId: computerTabID, SessionGeneration: 1}},
		{leapmuxv1connect.WorkerComputerServiceHandOffComputerProcedure, &leapmuxv1.HandOffComputerRequest{TabId: computerTabID, SessionGeneration: 1, Reason: "Sign in"}},
		{leapmuxv1connect.WorkerComputerServiceSetComputerRecordingProcedure, &leapmuxv1.SetComputerRecordingRequest{TabId: computerTabID, SessionGeneration: 1, Active: true}},
		{leapmuxv1connect.WorkerComputerServiceSendComputerInputProcedure, &leapmuxv1.SendComputerInputRequest{TabId: computerTabID, ViewerId: "viewer-1", SessionGeneration: 1}},
		{leapmuxv1connect.WorkerComputerServiceSetComputerControlProcedure, &leapmuxv1.SetComputerControlRequest{TabId: computerTabID, Controller: leapmuxv1.ComputerController_COMPUTER_CONTROLLER_AGENT, SessionGeneration: 1}},
		{leapmuxv1connect.WorkerComputerServiceBindComputerTabProcedure, &leapmuxv1.BindComputerTabRequest{TabId: computerTabID, BoundAgentId: "agent-proposed"}},
		{leapmuxv1connect.WorkerComputerServiceSetComputerPickerProcedure, &leapmuxv1.SetComputerPickerRequest{TabId: computerTabID, Active: true}},
		{leapmuxv1connect.WorkerComputerServiceCheckComputerCloseProcedure, &leapmuxv1.CheckComputerCloseRequest{TabIds: []string{computerTabID}}},
	}
	for _, tc := range refused {
		t.Run(tc.method, func(t *testing.T) {
			w := newTestWriter()
			if tc.method == leapmuxv1connect.WorkerAgentServiceAskSideChatProcedure {
				dispatchWithCaller(dispatcher, liveDirectOwner, tc.method, tc.req, w)
			} else {
				dispatch(dispatcher, tc.method, tc.req, w)
			}
			rejections := w.rejections()
			require.Len(t, rejections, 1, "%s must answer an error while archived", tc.method)
			assert.Equal(t, int32(codes.FailedPrecondition), rejections[0].code,
				"%s must name the archive as the reason, not fail for some other cause", tc.method)
			assert.Contains(t, rejections[0].message, "archived workspace", "%s must state the archive as the reason", tc.method)
		})
	}

	fake := newFakeBrowserManager(svc)
	svc.Browsers = fake
	svc.BrowserEnabled = true
	browserRead := leapmuxv1connect.WorkerBrowserServiceInspectBrowserProcedure
	browserBefore, err := svc.TabPayloads.Get(ctx, testTabOwner.String(), browserTabID)
	require.NoError(t, err)
	assert.True(t, proto.Equal(browserBeforeDisabled, browserBefore))
	readBefore := newTestWriter()
	dispatch(dispatcher, browserRead, browserRequest(browserRead, browserTabID), readBefore)
	requireNoRejection(t, readBefore)
	session := fake.session(browserTabID)
	require.NotNil(t, session)
	require.Equal(t, leapmuxv1.BrowserController_BROWSER_CONTROLLER_AGENT, session.Controller())

	for _, tc := range refused {
		if !strings.Contains(tc.method, "WorkerBrowserService/") {
			continue
		}
		t.Run("enabled "+tc.method, func(t *testing.T) {
			w := newTestWriter()
			dispatch(dispatcher, tc.method, tc.req, w)
			requireBrowserCode(t, w, codes.FailedPrecondition, "archived workspace")
		})
	}
	browserAfter, err := svc.TabPayloads.Get(ctx, testTabOwner.String(), browserTabID)
	require.NoError(t, err)
	assert.True(t, proto.Equal(browserBefore, browserAfter))
	assert.Empty(t, session.actions())
	readAfter := newTestWriter()
	dispatch(dispatcher, browserRead, browserRequest(browserRead, browserTabID), readAfter)
	requireNoRejection(t, readAfter)

	// The table above is hand-written, so it covers the methods somebody already
	// listed rather than the RULE. This derives the write surface from the
	// registrar itself and refuses a write method the table omits.
	//
	// Exactly that drift already happened once: PreemptQueuedAgentInput, the first
	// RPC added after this test was written, reached its sibling table in
	// access_control_test.go and not this one. `Dispatcher.Methods` exists for this
	// -- its own doc says it is there "so a test can assert a property of EVERY
	// handler a registrar installed without hand-maintaining a list of them".
	listed := make(map[string]struct{}, len(refused))
	for _, tc := range refused {
		listed[tc.method] = struct{}{}
	}
	// A method that OPENS a tab, addresses the workspace rather than one tab, or
	// configures Worker-wide state carries no existing tab id -- so no archive
	// state reaches its handler and there is nothing here to assert. These
	// methods register through registerOwnerGuarded for that reason, not through
	// the agent/terminal guards.
	unguarded := map[string]string{
		leapmuxv1connect.WorkerAgentServiceOpenAgentProcedure:                            "creates a tab, so it addresses no archived one",
		leapmuxv1connect.WorkerAgentServiceStopSideChatProcedure:                         "only ends the answer of a side chat, which is no part of the workspace",
		leapmuxv1connect.WorkerAgentServiceDeleteSideChatProcedure:                       "only removes a side chat, which is no part of the workspace",
		leapmuxv1connect.WorkerAgentServiceRefreshProviderOptionCatalogProcedure:         "refreshes Worker-wide provider option catalogs, not a tab or workspace",
		leapmuxv1connect.WorkerAgentServiceDiagnoseAgentProviderProcedure:                "diagnoses Worker-wide agent installation and startup, not a tab or workspace",
		leapmuxv1connect.WorkerTerminalServiceOpenTerminalProcedure:                      "creates a tab, so it addresses no archived one",
		leapmuxv1connect.WorkerPrivateServiceSetQuakePanelProcedure:                      "addresses the workspace, not one tab",
		leapmuxv1connect.WorkerSystemServiceUpdateWorkerSkillsProcedure:                  "configures Worker-wide agent skills, not a tab or workspace",
		leapmuxv1connect.WorkerSystemServiceReviewHermesGatewayRestartProcedure:          "the owner controls the shared gateway on this Worker",
		leapmuxv1connect.WorkerSystemServiceRestartHermesGatewayProcedure:                "the owner controls the shared gateway on this Worker",
		leapmuxv1connect.WorkerSystemServiceRenameWorkerProcedure:                        "renames the Worker itself, not a tab or workspace",
		leapmuxv1connect.WorkerSystemServiceUpdateWorkerAppearanceProcedure:              "configures the Worker's icon and color, not a tab or workspace",
		leapmuxv1connect.WorkerArtifactServicePublishArtifactProcedure:                   "TestArtifactPublicationRefusesAnArchivedTurn checks the scoped IPC caller at commit",
		leapmuxv1connect.WorkerArtifactServicePublishArtifactGroupProcedure:              "TestArtifactGroupArchiveBoundariesOfEachRPC checks the caller and the contributors in the write transaction",
		leapmuxv1connect.WorkerArtifactServiceUpdateArtifactGroupProcedure:               "TestArtifactGroupArchiveBoundariesOfEachRPC checks the caller and the contributors in the write transaction",
		leapmuxv1connect.WorkerArtifactServiceHideArtifactGroupProcedure:                 "TestArtifactGroupArchiveBoundariesOfEachRPC checks the caller and the contributors in the write transaction",
		leapmuxv1connect.WorkerArtifactServiceUnhideArtifactGroupProcedure:               "TestArtifactGroupArchiveBoundariesOfEachRPC checks the caller and the contributors in the write transaction",
		leapmuxv1connect.WorkerArtifactServiceStageArtifactGroupUploadProcedure:          "TestArtifactGroupArchiveBoundariesOfEachRPC checks the scoped IPC caller before start, append, or cancel",
		leapmuxv1connect.WorkerArtifactServiceDiscoverArtifactsProcedure:                 "derives snapshots from saved history while leaving the archived transcript intact",
		leapmuxv1connect.WorkerArtifactServiceStageArtifactDiscoveryProcedure:            "buffers a discovery request in memory",
		leapmuxv1connect.WorkerArtifactServiceLinkArtifactRevisionProcedure:              "TestArtifactLinkRefusesArchivedCandidate checks the source occurrence in the write transaction",
		leapmuxv1connect.WorkerArtifactServiceHideArtifactProcedure:                      "TestArtifactLibraryHideAndUnhideRespectsArchiveBoundaries checks caller and author archive state in the write transaction",
		leapmuxv1connect.WorkerArtifactServiceUnhideArtifactProcedure:                    "TestArtifactLibraryHideAndUnhideRespectsArchiveBoundaries checks caller and author archive state in the write transaction",
		leapmuxv1connect.WorkerArtifactServiceUpdateArtifactTabRevisionProcedure:         "TestUpdateArtifactTabRevisionValidationAndAuthorizationGuards checks the tab and source archive state in the write transaction",
		leapmuxv1connect.WorkerPrivateServiceUpdateUsageConfigProcedure:                  "configures Worker-wide usage retention and local history scan consent, not a tab or workspace",
		leapmuxv1connect.WorkerPrivateServiceSetUsagePriceOverrideProcedure:              "configures Worker-wide model pricing overrides, not a tab or workspace",
		leapmuxv1connect.WorkerPrivateServiceRefreshUsageQuotasProcedure:                 "refreshes Worker-wide provider quota snapshots, not a tab or workspace",
		leapmuxv1connect.WorkerPrivateServiceRefreshModelCatalogProcedure:                "refreshes the Worker-wide model catalog, not a tab or workspace",
		leapmuxv1connect.WorkerPrivateServiceSetLaunchDefaultsProcedure:                  "configures account-wide launch defaults, not a tab or workspace",
		leapmuxv1connect.WorkerBrowserServiceCreateBrowserProfileProcedure:               "configures Worker-wide browser profiles, not a tab or workspace",
		leapmuxv1connect.WorkerBrowserServiceUpdateBrowserProfileProcedure:               "configures Worker-wide browser profiles, not a tab or workspace",
		leapmuxv1connect.WorkerBrowserServiceDeleteBrowserProfileProcedure:               "configures Worker-wide browser profiles, not a tab or workspace",
		leapmuxv1connect.WorkerNotificationChannelServiceResolveMessagingActionProcedure: "TestNotificationChannel_ResolveMessagingActionRefusesArchivedWorkspace checks the target agent archive state after authenticating the listener relay and action token",
		leapmuxv1connect.WorkerComputerServiceSetComputerPolicyProcedure:                 "configures Worker-wide Computer Use policy, not a tab or workspace",
	}
	gates := registerAllWithGuards(channel.NewDispatcher(), svc)
	for method := range gates {
		declared, ok := rpcaccess.Lookup(method)
		require.Truef(t, ok, "%s is wired but not declared", method)
		scope := declared.Access.GetScope()
		if scope == leapmuxv1.Scope_SCOPE_WORKER_SETUP {
			assert.Equal(t, guardOwnerOnly, gates[method], "%s must authorize the Worker owner independently of the workspace", method)
			continue
		}
		switch scope {
		case leapmuxv1.Scope_SCOPE_AGENT_WRITE, leapmuxv1.Scope_SCOPE_TERMINAL_WRITE,
			leapmuxv1.Scope_SCOPE_ARTIFACT_WRITE, leapmuxv1.Scope_SCOPE_BROWSER_WRITE,
			leapmuxv1.Scope_SCOPE_COMPUTER_WRITE, leapmuxv1.Scope_SCOPE_COMPUTER_ADMIN:
		default:
			continue
		}
		if _, ok := listed[method]; ok {
			continue
		}
		if _, ok := unguarded[method]; ok {
			continue
		}
		t.Errorf("%s is a WRITE or browser CONTROL method with no case above: "+
			"an archived workspace must refuse it, and nothing here proves it does", method)
	}

	// Nothing above stored anything.
	agentRow, err := svc.Queries.GetAgentByID(ctx, agentID)
	require.NoError(t, err)
	assert.Equal(t, "before", agentRow.Title, "a refused rename must not store a title")
	assert.False(t, agentRow.ClosedAt.Valid, "a refused close must not stamp closed_at")
	terminalRow, err := svc.Queries.GetTerminal(ctx, terminalID)
	require.NoError(t, err)
	assert.Equal(t, "before", terminalRow.Title, "a refused rename must not store a title")
	assert.False(t, terminalRow.ClosedAt.Valid, "a refused close must not stamp closed_at")

	// A READ stays reachable: the archive freezes mutation, not visibility.
	w := newTestWriter()
	dispatch(dispatcher, leapmuxv1connect.WorkerAgentServiceListAgentMessagesProcedure, &leapmuxv1.ListAgentMessagesRequest{AgentId: agentID}, w)
	assert.Empty(t, w.errors, "an archived workspace must stay readable")
}

// A payload-backed tab takes no archive flag, so a FILE close stays allowed
// where an AGENT or TERMINAL close is refused: the rule CloseTab applies per tab
// type is the rule the three close RPCs it replaced each applied.
func TestWorkspaceArchive_CloseTabOfAFileTabStaysAllowed(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, dispatcher, _ := setupTestService(t)
	defer drainAllInFlight(svc)
	const agentID = "archived-agent"
	dir := t.TempDir()
	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
		ID: agentID, WorkingDir: dir,
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
	}))
	_, err := svc.ApplyTabArchiveState(ctx, leapmuxv1.WorkspaceArchiveState_WORKSPACE_ARCHIVE_STATE_ARCHIVED,
		testTabOwner,
		[]*leapmuxv1.TabIdent{{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: agentID}})
	require.NoError(t, err)
	require.NoError(t, svc.TabPayloads.Register(ctx, RegisterTabPayloadParams{
		UserID: "user-1", TabID: "file-1", Payload: fileTabPayload(filepath.Join(dir, "file"), dir),
	}))

	refused := newTestWriter()
	dispatch(dispatcher, leapmuxv1connect.WorkerTabServiceCloseTabProcedure, &leapmuxv1.CloseTabRequest{Tab: agentTabIdent(agentID)}, refused)
	require.Len(t, refused.errors, 1)
	assert.Equal(t, int32(codes.FailedPrecondition), refused.errors[0].code, "the archived agent's close is refused")

	closeTabAndWait(t, svc, dispatcher, &leapmuxv1.CloseTabRequest{Tab: fileTabIdent("file-1")})
	_, err = svc.TabPayloads.TabTypeOf(ctx, "user-1", "file-1")
	require.ErrorIs(t, err, ErrTabPayloadNotFound)
}

// TestWorkspaceArchive_SkipsAClosedRow pins the closed_at predicate on both
// archive UPDATEs.
//
// A closed row stays in these tables for the whole 7-day cleanup retention, and
// the caller treats every row the UPDATE changed as a tab to stop and broadcast
// for. Without the predicate an archive that races a close re-ran the full
// teardown for a tab the worker already tore down -- the same reason the orphan
// reconciler reads ListAllOpenRootAgentIDs -- and the matching unarchive spent
// a resume permit on it.
func TestWorkspaceArchive_SkipsAClosedRow(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, _, _ := setupTestService(t)
	const closedAgent = "closed-agent"
	const openAgent = "open-agent"
	for _, id := range []string{closedAgent, openAgent} {
		require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
			ID: id, WorkingDir: t.TempDir(),
			AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		}))
	}
	_, err := svc.Queries.CloseAgent(ctx, closedAgent)
	require.NoError(t, err)

	tabs := []*leapmuxv1.TabIdent{
		{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: closedAgent},
		{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: openAgent},
	}
	_, err = svc.ApplyTabArchiveState(ctx, leapmuxv1.WorkspaceArchiveState_WORKSPACE_ARCHIVE_STATE_ARCHIVED, testTabOwner, tabs)
	require.NoError(t, err)

	closedRow, err := svc.Queries.GetAgentByID(ctx, closedAgent)
	require.NoError(t, err)
	assert.False(t, closedRow.WorkspaceArchived, "a closed row takes no archive flag and no teardown")
	openRow, err := svc.Queries.GetAgentByID(ctx, openAgent)
	require.NoError(t, err)
	assert.True(t, openRow.WorkspaceArchived)

	// The unarchive must not offer the closed row as a resume candidate.
	resumeAgentIDs, err := svc.ApplyTabArchiveState(ctx, leapmuxv1.WorkspaceArchiveState_WORKSPACE_ARCHIVE_STATE_ACTIVE, testTabOwner, tabs)
	require.NoError(t, err)
	assert.Equal(t, []string{openAgent}, resumeAgentIDs,
		"a closed row must not spend a resume permit only to be skipped")
}

// TestWorkspaceArchive_HoldsTabLockThroughArchiveDrain pins the atomicity of
// one tab's lifecycle: the flag write and the teardown that follows it are ONE
// operation, not two.
//
// The failure it excludes: archive A commits workspace_archived=1 and starts
// draining. Unarchive B commits 0 and hands its agent id back for a resume. A's
// drain -- which re-reads nothing after its own commit -- then stops the
// process the resume just started, clears its runtime state, and broadcasts
// INACTIVE for a row that says active. The user watches an agent they just
// unarchived go inactive again, with no error anywhere.
//
// The archive must retain the shared per-tab lock while its process drain waits
// for the agent lifecycle lock. Both archive states acquire that same lock before
// writing flags, so its ownership keeps unarchive behind the complete drain.
func TestWorkspaceArchive_HoldsTabLockThroughArchiveDrain(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	svc, _, _ := setupTestService(t)
	const agentID = "archive-drain-race"
	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{ID: agentID, WorkingDir: t.TempDir(), AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE, Resumed: 1}))
	_, err := svc.Agents.StartAgentWith(ctx, agent.Options{AgentID: agentID, WorkingDir: t.TempDir(), AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE}, newTestRootOutputSink(t, svc.Output, agentID, leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE), claudetest.StartEcho)
	require.NoError(t, err)
	tabs := []*leapmuxv1.TabIdent{{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: agentID}}
	withHeldArchiveAgent(svc.Agents, agentID, func(releaseAgent func()) {
		archiveDone := make(chan struct{})
		go func() {
			defer close(archiveDone)
			_, archiveErr := svc.ApplyTabArchiveState(ctx, leapmuxv1.WorkspaceArchiveState_WORKSPACE_ARCHIVE_STATE_ARCHIVED, testTabOwner, tabs)
			assert.NoError(t, archiveErr)
		}()
		defer func() { releaseAgent(); <-archiveDone }()
		testutil.AssertEventually(t, func() bool { return svc.Agents.LifecycleLockCallersForTest(agentID) == 2 }, "the archive must reach its process drain")
		value, ok := svc.archiveTabLocks.Load("agent:" + agentID)
		require.True(t, ok)
		mutex := value.(*sync.Mutex)
		acquired := mutex.TryLock()
		if acquired {
			mutex.Unlock()
		}
		require.False(t, acquired, "the archive must retain the shared tab lock throughout its drain")
		row, rowErr := svc.Queries.GetAgentByID(ctx, agentID)
		require.NoError(t, rowErr)
		assert.True(t, row.WorkspaceArchived)
		releaseAgent()
		<-archiveDone
		resumeIDs, resumeErr := svc.ApplyTabArchiveState(ctx, leapmuxv1.WorkspaceArchiveState_WORKSPACE_ARCHIVE_STATE_ACTIVE, testTabOwner, tabs)
		require.NoError(t, resumeErr)
		assert.Equal(t, []string{agentID}, resumeIDs)
		settled, settledErr := svc.Queries.GetAgentByID(ctx, agentID)
		require.NoError(t, settledErr)
		assert.False(t, settled.WorkspaceArchived)
		assert.False(t, settled.ClosedAt.Valid, "neither operation may close the tab")
		assert.Empty(t, settled.StartupError, "neither operation may mark the tab failed")
	})
}

// TestWorkspaceArchive_PausesAndResumesTheWholeAgentSubtree pins that both
// halves of the archive reach a SUBAGENT.
//
// The Hub lists root tabs only, and a subagent owns no tab of its own, so a
// walk over the requested tabs stops at the root. The archive then stopped the
// owner process while the child queue stayed live, and the child's next
// dispatch found no process and failed the item permanently -- a message the
// user had to retry by hand after the workspace came back.
func TestWorkspaceArchive_PausesAndResumesTheWholeAgentSubtree(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, _, childID, rootID := setupChildAgentTest(t)
	rootTab := &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: rootID}

	// The child is inside a turn, so its queue HOLDS the input below instead of
	// dispatching it. Without the turn the enqueue dispatches at once, fails on
	// an owner that runs no process, and pauses the queue for that reason --
	// which is the state this test must not start from.
	_, err := svc.InputQueue.TurnStarted(ctx, childID, false)
	require.NoError(t, err)
	inputID := newTestAgentInputID()
	_, err = svc.InputQueue.Enqueue(ctx, inputqueue.NewItem{
		ID: inputID, AgentID: childID, Text: "hello child",
		Kind: leapmuxv1.AgentInputKind_AGENT_INPUT_KIND_USER_MESSAGE,
	})
	require.NoError(t, err)
	live, err := svc.InputQueue.Snapshot(ctx, childID)
	require.NoError(t, err)
	require.False(t, live.Paused, "fixture check: the child queue must start live")
	require.Len(t, live.Items, 1)

	applyArchive(t, svc, leapmuxv1.WorkspaceArchiveState_WORKSPACE_ARCHIVE_STATE_ARCHIVED, rootTab)

	archived, err := svc.InputQueue.Snapshot(ctx, childID)
	require.NoError(t, err)
	assert.True(t, archived.Paused,
		"the archive stopped the owner process and left the child queue dispatching")
	assert.Equal(t, leapmuxv1.AgentInputQueuePauseReason_AGENT_INPUT_QUEUE_PAUSE_REASON_AGENT_STOPPED,
		archived.PauseReason)
	assert.False(t, archived.ActiveTurn, "the archive must end the child's turn")
	require.Len(t, archived.Items, 1)
	assert.Equal(t, leapmuxv1.AgentInputState_AGENT_INPUT_STATE_QUEUED, archived.Items[0].State,
		"an archive holds the input; it never fails it")

	// The user deletes the message before the workspace comes back. A queue
	// that still held one would dispatch it the moment the resume lifts the
	// pause, find no owner process, and pause again -- which hides the resume
	// that the assertion below measures.
	_, err = svc.InputQueue.Delete(ctx, childID, inputID)
	require.NoError(t, err)

	applyArchive(t, svc, leapmuxv1.WorkspaceArchiveState_WORKSPACE_ARCHIVE_STATE_ACTIVE, rootTab)

	resumed, err := svc.InputQueue.Snapshot(ctx, childID)
	require.NoError(t, err)
	assert.False(t, resumed.Paused,
		"the unarchive left the child queue paused, so no later message reaches the child")
}

func withHeldArchiveAgent(manager *agent.Manager, id string, body func(release func())) {
	release := sync.OnceFunc(manager.LockAgent(id))
	defer release()
	body(release)
}

func TestArchiveAgentLeaseReleasesAfterAFatalAssertion(t *testing.T) {
	t.Parallel()
	manager := agent.NewManager(testRegistry, nil)
	recorder := &fatalAssertionRecorder{}
	var release func()
	done := make(chan struct{})
	go func() {
		defer close(done)
		withHeldArchiveAgent(manager, "fatal-archive", func(held func()) {
			release = held
			require.FailNow(recorder, "forced assertion failure") //nolint:testifylint // The fatal failure of this goroutine is the test.
		})
	}()
	<-done
	callers := manager.LifecycleLockCallersForTest("fatal-archive")
	release()
	assert.Zero(t, callers, "a fatal assertion must release the lifecycle lease before fixture cleanup")
	require.NotEmpty(t, recorder.messages)
}

func TestArchiveWatchUsesPrivateStateWithoutFullWatch(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	const id = "archive-notify-interest"
	createAgentForPath(t, svc, id, t.TempDir())
	rec := startPrivateEventRecorder(t, svc, leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_AGENTS)
	before := len(rec.snapshot())

	applyArchive(t, svc,
		leapmuxv1.WorkspaceArchiveState_WORKSPACE_ARCHIVE_STATE_ARCHIVED,
		&leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: id})

	var states []*leapmuxv1.AgentStateLevel
	testutil.AssertEventually(t, func() bool {
		states = agentStateLevelsAfter(rec, before, id)
		return len(states) > 0
	}, "archival must reach private-state subscribers without a WatchEvents FULL watcher")
	assert.True(t, states[len(states)-1].GetWorkspaceArchived())
	assert.False(t, svc.Watchers.agents.hasEntity(id))
}

func TestWorkspaceArchive_TerminalClosedBroadcastUsesLiveExitCode(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	svc, dispatcher, _ := setupTestService(t)
	const terminalID = "archive-exited-terminal"
	terminalDir := t.TempDir()
	require.NoError(t, svc.Queries.UpsertTerminal(ctx, db.UpsertTerminalParams{
		ID: terminalID, WorkingDir: terminalDir,
		Shell: testutil.TestShell(), Cols: 200, Rows: 24, Screen: []byte{},
	}))
	require.NoError(t, svc.Terminals.StartTerminal(ctx, terminal.Options{
		ID: terminalID, Shell: testutil.TestShell(), WorkingDir: terminalDir, Cols: 200, Rows: 24,
	}, svc.makeTerminalOutputFn(terminalID), svc.makeTerminalExitFn()))
	testutil.RegisterTerminalCleanup(t, svc.Terminals, terminalID)

	exitTerminalAndWait(t, svc, dispatcher, terminalID, " 23")
	wantCode, ok := svc.Terminals.ExitCode(terminalID)
	require.True(t, ok)

	wWatch := newTestWriter()
	dispatch(dispatcher, leapmuxv1connect.WorkerWatchServiceWatchEventsProcedure, &leapmuxv1.WatchEventsRequest{
		UpdateId:  1,
		Terminals: []*leapmuxv1.WatchTerminalEntry{{TerminalId: terminalID}},
	}, wWatch)
	waitWatchUpdateAck(t, wWatch)

	applyArchive(t, svc, leapmuxv1.WorkspaceArchiveState_WORKSPACE_ARCHIVE_STATE_ARCHIVED,
		&leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_TERMINAL, TabId: terminalID})

	var closed *leapmuxv1.TerminalClosed
	require.Eventually(t, func() bool {
		for _, s := range wWatch.streamsSnapshot() {
			var resp leapmuxv1.WatchEventsResponse
			if err := proto.Unmarshal(s.GetPayload(), &resp); err != nil {
				continue
			}
			if ev := resp.GetTerminalEvent(); ev != nil && ev.GetTerminalId() == terminalID && ev.GetClosed() != nil {
				closed = ev.GetClosed()
				return true
			}
		}
		return false
	}, 30*time.Second, 10*time.Millisecond, "archiving an exited terminal must broadcast TerminalClosed")
	assert.Equal(t, int32(wantCode), closed.GetExitCode())
}

func TestWorkspaceArchive_PreservesComputerRecording(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	svc, _, fake := setupComputerServiceTest(t, true)
	const tabID = "archived-computer-recording"
	require.NoError(t, svc.TabPayloads.Register(ctx, RegisterTabPayloadParams{
		UserID: testTabOwner.String(), TabID: tabID,
		Payload: &leapmuxv1.TabPayload{Kind: &leapmuxv1.TabPayload_Computer{Computer: &leapmuxv1.ComputerTabPayload{
			Mode: leapmuxv1.ComputerSessionMode_COMPUTER_SESSION_MODE_PHYSICAL,
		}}},
	}))
	st, err := svc.Computer.OpenSession(ctx, computer.SessionOptions{TabID: tabID, Mode: leapmuxv1.ComputerSessionMode_COMPUTER_SESSION_MODE_PHYSICAL})
	require.NoError(t, err)
	_, err = svc.Computer.SetRecording(ctx, computer.Actor{Kind: leapmuxv1.ComputerAuditActorKind_COMPUTER_AUDIT_ACTOR_KIND_VIEWER, ID: testTabOwner.String()},
		&leapmuxv1.SetComputerRecordingRequest{TabId: tabID, SessionGeneration: st.GetSessionGeneration(), Active: true})
	require.NoError(t, err)
	require.True(t, svc.Computer.SessionState(tabID).GetRecording())

	applyArchive(t, svc, leapmuxv1.WorkspaceArchiveState_WORKSPACE_ARCHIVE_STATE_ARCHIVED,
		&leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_COMPUTER, TabId: tabID})
	require.Nil(t, svc.Computer.SessionState(tabID))
	fake.mu.Lock()
	stopped := append([]uint64(nil), fake.stoppedGenerations...)
	fake.mu.Unlock()
	require.Contains(t, stopped, st.GetSessionGeneration())
	require.Len(t, fake.recorder.List(mediarecord.ComputerKind, tabID), 1)
}
