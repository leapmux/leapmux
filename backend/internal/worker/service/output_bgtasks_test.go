package service

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/sqlitedb"
	"github.com/leapmux/leapmux/internal/util/sqltime"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/bgtask"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
)

// setupBgTaskTest provisions a worker service with one Claude-code agent and
// returns the sink, the agent_id, and a row-listing helper bound to that agent.
// Mirrors setupTodoTest.
func setupBgTaskTest(t *testing.T) (agent.ProviderServices, string, func() []db.AgentBackgroundTask) {
	t.Helper()
	_, sink, ownerID, listRows := setupBgTaskTestWithService(t)
	return sink, ownerID, listRows
}

func TestEnsureChildAgent_UnlinkedChildRequiresNativeIdentity(t *testing.T) {
	t.Parallel()
	_, sink, _, rows := setupBgTaskTestWithService(t)
	_, err := sink.EnsureChildAgent(agent.ChildAgentSpec{
		RegistryRole: bgtask.RoleChildTask,
		SpawnSpanID:  "", ProviderChildKey: "", Title: "Unidentified child"})
	require.Error(t, err)
	assert.Empty(t, rows())
}

func TestEnsureChildAgent_UnlinkedIdentitySurvivesMissingRegistryAndLateSpan(t *testing.T) {
	t.Parallel()
	svc, sink, ownerID, _ := setupBgTaskTestWithService(t)
	ctx := context.Background()
	first, err := sink.EnsureChildAgent(agent.ChildAgentSpec{
		RegistryRole:     bgtask.RoleChildTask,
		ProviderChildKey: "native-child-a", Title: "First", Options: OptionMap{"operationPolicy": "interactive"}})
	require.NoError(t, err)
	second, err := sink.EnsureChildAgent(agent.ChildAgentSpec{
		RegistryRole:     bgtask.RoleChildTask,
		ProviderChildKey: "native-child-b", Title: "Second"})
	require.NoError(t, err)
	require.NotEqual(t, first, second)
	row, err := svc.Queries.GetAgentByID(ctx, first)
	require.NoError(t, err)
	assert.Equal(t, "native-child-a", row.ProviderChildKey)
	assert.Empty(t, row.SpawnSpanID)
	assert.Equal(t, "interactive", parseOptions(row.Options)["operationPolicy"])
	_, err = svc.DB.ExecContext(ctx, "DELETE FROM agent_background_tasks WHERE owner_agent_id = ?", ownerID)
	require.NoError(t, err)
	svc.Output.bgtasks.Delete(ownerID)
	restarted := newTestRootOutputSink(t, svc.Output, ownerID, row.AgentProvider)
	replay, err := restarted.EnsureChildAgent(agent.ChildAgentSpec{
		RegistryRole:     bgtask.RoleChildTask,
		ProviderChildKey: "native-child-a", SpawnSpanID: "exact-native-call", Title: "First"})
	require.NoError(t, err)
	assert.Equal(t, first, replay)
	span, err := restarted.ChildSpawnSpan(first)
	require.NoError(t, err)
	assert.Equal(t, "exact-native-call", span)
	_, err = restarted.EnsureChildAgent(agent.ChildAgentSpec{
		RegistryRole:     bgtask.RoleChildTask,
		ProviderChildKey: "native-child-a", SpawnSpanID: "later-resume-call", Title: "First"})
	require.NoError(t, err)
	span, err = restarted.ChildSpawnSpan(first)
	require.NoError(t, err)
	assert.Equal(t, "exact-native-call", span)
}

// setupBgTaskTestWithService is setupBgTaskTest for a test that also reads the
// DISPLAY list, which only the service can answer. The two lists are no longer
// the same: the cap limits what LoadBackgroundTasks returns, and a row that
// carries a child transcript stays in the table after it leaves that list, so
// listRows (the table) and displayedRowKeys (the list) disagree by design.
func setupBgTaskTestWithService(t *testing.T) (*Service, agent.ProviderServices, string, func() []db.AgentBackgroundTask) {
	t.Helper()
	ctx := context.Background()
	svc, _, _ := setupTestService(t)
	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
		ID:            "agent-1",
		WorkingDir:    t.TempDir(),
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
	}))
	sink := newTestRootOutputSink(t, svc.Output, "agent-1", leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE)
	listRows := func() []db.AgentBackgroundTask {
		t.Helper()
		rows, err := svc.Queries.ListAgentBackgroundTasksNewestFirst(ctx, db.ListAgentBackgroundTasksNewestFirstParams{
			OwnerAgentID: "agent-1", Limit: 1000,
		})
		require.NoError(t, err)
		return rows
	}
	return svc, sink, "agent-1", listRows
}

// A row whose end arrives only with the next user prompt keeps that mark in
// storage, also through an update that leaves it unset, and the input queue
// holds no input behind it. An ordinary working row beside it still holds.
func TestBackgroundTaskEndReportedOnlyWithNextPromptReachesStorageAndTheQueue(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	svc, sink, ownerID, listRows := setupBgTaskTestWithService(t)
	require.NoError(t, sink.UpsertBackgroundTask(bgtask.Upsert{
		RowKey: "teammate", Kind: bgtask.KindShell, Title: "Teammate", Status: bgtask.StatusRunning,
		EndReportedOnlyWithNextPrompt: true,
	}))
	require.NoError(t, sink.UpsertBackgroundTask(bgtask.Upsert{
		RowKey: "teammate", Kind: bgtask.KindShell, Title: "Teammate, renamed", Status: bgtask.StatusRunning,
	}))
	rows := listRows()
	require.Len(t, rows, 1)
	assert.Equal(t, int64(1), rows[0].EndReportedOnlyWithNextPrompt)
	items, err := svc.Output.LoadBackgroundTasks(ctx, ownerID)
	require.NoError(t, err)
	require.Len(t, items, 1)
	assert.True(t, items[0].EndReportedOnlyWithNextPrompt)

	snapshot, err := svc.InputQueue.Snapshot(ctx, ownerID)
	require.NoError(t, err)
	assert.False(t, snapshot.ActiveBackgroundWork, "the next prompt brings the end of the row, so the row must not hold it")

	require.NoError(t, sink.UpsertBackgroundTask(bgtask.Upsert{
		RowKey: "shell", Kind: bgtask.KindShell, Title: "Ordinary shell", Status: bgtask.StatusRunning,
	}))
	snapshot, err = svc.InputQueue.Snapshot(ctx, ownerID)
	require.NoError(t, err)
	assert.True(t, snapshot.ActiveBackgroundWork)
}

// displayedRowKeys returns the row keys of the capped display list -- what the
// sidebar shows and what a client receives -- in cache order.
func displayedRowKeys(t *testing.T, svc *Service, ownerID string) []string {
	t.Helper()
	items, err := svc.Output.LoadBackgroundTasks(context.Background(), ownerID)
	require.NoError(t, err)
	keys := make([]string, len(items))
	for i, item := range items {
		keys[i] = item.RowKey
	}
	return keys
}

// rowKeySet collapses persisted rows to a set of their keys for a Contains /
// NotContains assertion.
func rowKeySet(rows []db.AgentBackgroundTask) map[string]struct{} {
	keys := make(map[string]struct{}, len(rows))
	for _, r := range rows {
		keys[r.RowKey] = struct{}{}
	}
	return keys
}

// findRow returns the row stored under key, failing the test when no row holds
// it. Named lookup rather than an index, because a derived key is not the
// string the test wrote and the row order is newest-first.
func findRow(t *testing.T, rows []db.AgentBackgroundTask, key string) db.AgentBackgroundTask {
	t.Helper()
	i := slices.IndexFunc(rows, func(r db.AgentBackgroundTask) bool { return r.RowKey == key })
	require.GreaterOrEqualf(t, i, 0, "no row is stored under %q", key)
	return rows[i]
}

func TestBgTask_UpsertCreatesRowAndBroadcasts(t *testing.T) {
	t.Parallel()

	sink, _, listRows := setupBgTaskTest(t)
	require.NoError(t, sink.UpsertBackgroundTask(bgtask.Upsert{
		RowKey: "task-1",
		Kind:   bgtask.KindSubagent,
		Title:  "build feature",
		Status: bgtask.StatusRunning,
	}))
	rows := listRows()
	require.Len(t, rows, 1)
	assert.Equal(t, "task-1", rows[0].RowKey)
	assert.Equal(t, leapmuxv1.BackgroundTaskKind(bgtask.KindSubagent), rows[0].Kind)
	assert.Equal(t, "build feature", rows[0].Title)
	assert.Equal(t, leapmuxv1.BackgroundTaskStatus(bgtask.StatusRunning), rows[0].Status)
}

func TestBgTask_UpsertIdenticalReplaySkipsBroadcast(t *testing.T) {
	t.Parallel()

	sink, _, listRows := setupBgTaskTest(t)
	// First upsert.
	require.NoError(t, sink.UpsertBackgroundTask(bgtask.Upsert{
		RowKey: "task-1",
		Kind:   bgtask.KindSubagent,
		Title:  "build feature",
		Status: bgtask.StatusRunning,
	}))
	rowsAfterFirst := listRows()
	require.Len(t, rowsAfterFirst, 1)
	updatedAt := rowsAfterFirst[0].UpdatedAt

	// Byte-identical replay must skip the DB write (updated_at unchanged).
	require.NoError(t, sink.UpsertBackgroundTask(bgtask.Upsert{
		RowKey: "task-1",
		Kind:   bgtask.KindSubagent,
		Title:  "build feature",
		Status: bgtask.StatusRunning,
	}))
	rowsAfterReplay := listRows()
	require.Len(t, rowsAfterReplay, 1)
	assert.Equal(t, updatedAt, rowsAfterReplay[0].UpdatedAt,
		"identical replay must not rewrite the row")
}

func TestBgTask_UpdateStatusTransitions(t *testing.T) {
	t.Parallel()

	svc, sink, ownerID, _ := setupBgTaskTestWithService(t)
	require.NoError(t, sink.UpsertBackgroundTask(bgtask.Upsert{
		RowKey: "task-1", Kind: bgtask.KindSubagent, Title: "x", Status: bgtask.StatusRunning,
	}))
	require.NoError(t, sink.UpdateBackgroundTaskStatus("task-1", bgtask.StatusRunning, "running Bash"))
	items, err := svc.Output.LoadBackgroundTasks(t.Context(), ownerID)
	require.NoError(t, err)
	require.Len(t, items, 1)
	assert.Equal(t, "running Bash", items[0].ActiveForm)
}

// TestBgTask_UpdateStatusFinalStampsEndedAt verifies that a final status
// transition via UpdateBackgroundTaskStatus (the path providers actually call
// before CloseBackgroundTask) stamps ended_at. The old code left ended_at NULL
// forever because CloseBackgroundTask early-returned on IsFinished().
func TestBgTask_UpdateStatusFinalStampsEndedAt(t *testing.T) {
	t.Parallel()

	svc, sink, ownerID, listRows := setupBgTaskTestWithService(t)
	require.NoError(t, sink.UpsertBackgroundTask(bgtask.Upsert{
		RowKey: "task-1", Kind: bgtask.KindSubagent, Title: "x", Status: bgtask.StatusRunning,
	}))
	active := listRows()
	require.Len(t, active, 1)
	assert.False(t, active[0].EndedAt.Valid, "an active task must store SQL NULL rather than a valid zero timestamp")
	require.NoError(t, sink.UpdateBackgroundTaskStatus("task-1", bgtask.StatusSucceeded, ""))
	rows := listRows()
	require.Len(t, rows, 1)
	assert.Equal(t, leapmuxv1.BackgroundTaskStatus(bgtask.StatusSucceeded), rows[0].Status)
	assert.True(t, rows[0].EndedAt.Valid, "final status update stamps ended_at")
	assert.False(t, rows[0].EndedAt.Time.IsZero(), "a valid zero timestamp is not a real completion stamp")
	assert.False(t, rows[0].EndedAt.Time.Before(rows[0].CreatedAt.Time))
	warm, err := svc.Output.LoadBackgroundTasks(t.Context(), ownerID)
	require.NoError(t, err)
	require.Len(t, warm, 1)
	assert.True(t, warm[0].EndedAt.Equal(rows[0].EndedAt.Time), "the live projection must use the real stored completion stamp")
	svc.Output.bgtasks.Delete(ownerID)
	cold, err := svc.Output.LoadBackgroundTasks(t.Context(), ownerID)
	require.NoError(t, err)
	assert.Equal(t, warm, cold, "a cold seed must reproduce the cached final row and end stamp")
}

// TestBgTask_UpdateStatusMonotonicOnFinal verifies that a non-final
// status update on an already-finished row does NOT resurrect it. A late or
// replayed task_progress (carrying Running) arriving after a close must leave
// the row final, or it pins the parent's thinking indicator forever.
func TestBgTask_UpdateStatusMonotonicOnFinal(t *testing.T) {
	t.Parallel()

	sink, _, listRows := setupBgTaskTest(t)
	require.NoError(t, sink.UpsertBackgroundTask(bgtask.Upsert{
		RowKey: "task-1", Kind: bgtask.KindSubagent, Title: "x", Status: bgtask.StatusRunning,
	}))
	require.NoError(t, sink.CloseBackgroundTask("task-1", bgtask.StatusSucceeded))
	// A late Running update must not flip the row back.
	require.NoError(t, sink.UpdateBackgroundTaskStatus("task-1", bgtask.StatusRunning, "late progress"))
	rows := listRows()
	require.Len(t, rows, 1)
	assert.Equal(t, leapmuxv1.BackgroundTaskStatus(bgtask.StatusSucceeded), rows[0].Status, "finished row stays finished")
	assert.True(t, rows[0].EndedAt.Valid, "ended_at stays stamped")
}

// TestBgTask_UpsertMonotonicOnFinal verifies that a non-final UPSERT on
// an already-finished row does NOT resurrect it (the replay-resurrection path
// after a worker restart, where replayed running rows hit the upsert).
func TestBgTask_UpsertMonotonicOnFinal(t *testing.T) {
	t.Parallel()

	sink, _, listRows := setupBgTaskTest(t)
	require.NoError(t, sink.UpsertBackgroundTask(bgtask.Upsert{
		RowKey: "task-1", Kind: bgtask.KindSubagent, Title: "x", Status: bgtask.StatusRunning,
	}))
	require.NoError(t, sink.CloseBackgroundTask("task-1", bgtask.StatusInterrupted))
	// A replayed running upsert must not resurrect the interrupted row.
	require.NoError(t, sink.UpsertBackgroundTask(bgtask.Upsert{
		RowKey: "task-1", Kind: bgtask.KindSubagent, Title: "x", Status: bgtask.StatusRunning,
	}))
	rows := listRows()
	require.Len(t, rows, 1)
	assert.Equal(t, leapmuxv1.BackgroundTaskStatus(bgtask.StatusInterrupted), rows[0].Status, "replayed running upsert does not resurrect a finished row")
	assert.True(t, rows[0].EndedAt.Valid, "ended_at stays stamped")
}

// TestBgTask_PartialUpsertPreservesExistingFields verifies that a partial upsert
// (one that omits fields a previous upsert set) does NOT blank them. The old
// full-row replace wiped titles/groups on a final-status output_file write. Only
// ChildAgentID was guarded; the fix extends the blank-means-keep rule to every
// descriptive field.
func TestBgTask_PartialUpsertPreservesExistingFields(t *testing.T) {
	t.Parallel()

	sink, _, listRows := setupBgTaskTest(t)
	// Full row: title, group, description, kind shell.
	require.NoError(t, sink.UpsertBackgroundTask(bgtask.Upsert{
		RowKey:      "task-1",
		Kind:        bgtask.KindShell,
		Title:       "run tests",
		GroupKey:    "ci",
		GroupLabel:  "CI",
		Description: "npm test",
		Status:      bgtask.StatusRunning,
	}))
	// Partial upsert: only status + description (simulating an output_file write).
	require.NoError(t, sink.UpsertBackgroundTask(bgtask.Upsert{
		RowKey:      "task-1",
		Description: "/tmp/out.log",
		Status:      bgtask.StatusSucceeded,
	}))
	rows := listRows()
	require.Len(t, rows, 1)
	assert.Equal(t, "run tests", rows[0].Title, "title preserved from first upsert")
	assert.Equal(t, leapmuxv1.BackgroundTaskKind(bgtask.KindShell), rows[0].Kind, "kind preserved")
	assert.Equal(t, "ci", rows[0].GroupKey, "group_key preserved")
	assert.Equal(t, "CI", rows[0].GroupLabel, "group_label preserved")
	assert.Equal(t, "/tmp/out.log", rows[0].Description, "description updated")
	assert.Equal(t, leapmuxv1.BackgroundTaskStatus(bgtask.StatusSucceeded), rows[0].Status)
}

// A provider can learn a better description for a running subagent after the
// start, as a provider whose agent labels a task in the background does. It
// rewrites the whole row with the new description. The row keeps its title, its
// child transcript, its activity, and its running status, and the new
// description survives a reload of the registry from the database, which is
// what a worker restart and a fresh browser read.
func TestBgTask_ARunningRowsRefreshedDescriptionSurvivesAColdSeed(t *testing.T) {
	t.Parallel()

	svc, sink, ownerID, _ := setupBgTaskTestWithService(t)
	childID, err := sink.EnsureChildAgent(agent.ChildAgentSpec{
		RegistryRole: bgtask.RoleChildTask,
		SpawnSpanID:  "span-1", ProviderChildKey: "task-1", Title: "count_to_one_hundred"})
	require.NoError(t, err)
	row := bgtask.Upsert{
		Role: bgtask.RoleChildTask,

		RowKey:       "task-1",
		Kind:         bgtask.KindSubagent,
		ChildAgentID: childID,
		Title:        "count_to_one_hundred",
		Description:  "Count slowly to one hundred.",
		Status:       bgtask.StatusRunning,
	}
	require.NoError(t, sink.UpsertBackgroundTask(row))
	require.NoError(t, sink.UpdateBackgroundTaskStatus(row.RowKey, bgtask.StatusRunning, "read notes.txt"))
	row.Description = "Count to one hundred"
	row.ActiveForm = "read notes.txt"
	require.NoError(t, sink.UpsertBackgroundTask(row))

	// Drop the cache, the way a worker restart does, and seed again from the DB.
	svc.Output.bgtasks.Delete(ownerID)
	items, err := svc.Output.LoadBackgroundTasks(context.Background(), ownerID)
	require.NoError(t, err)
	require.Len(t, items, 1)
	assert.Equal(t, "Count to one hundred", items[0].Description)
	assert.Equal(t, "count_to_one_hundred", items[0].Title)
	assert.Equal(t, childID, items[0].ChildAgentID)
	assert.Equal(t, "read notes.txt", items[0].ActiveForm)
	assert.Equal(t, bgtask.StatusRunning, items[0].Status)
	assert.True(t, items[0].EndedAt.IsZero(), "the refresh does not end the row")
}

// TestBgTask_ParentAgentIDAutoPopulated verifies the neutral sink layer fills in
// parent_agent_id from the sink's own agent identity when the provider omits it.
// Without this, the registry's parent_agent_id was always NULL.
func TestBgTask_ParentAgentIDAutoPopulated(t *testing.T) {
	t.Parallel()

	sink, agentID, listRows := setupBgTaskTest(t)
	require.NoError(t, sink.UpsertBackgroundTask(bgtask.Upsert{
		RowKey: "task-1",
		Kind:   bgtask.KindSubagent,
		Title:  "x",
		Status: bgtask.StatusRunning,
	}))
	rows := listRows()
	require.Len(t, rows, 1)
	assert.Equal(t, agentID, rows[0].ParentAgentID, "parent_agent_id auto-populated from the sink's own agent id")
}

func TestBgTask_CloseStampsEndedAt(t *testing.T) {
	t.Parallel()

	sink, _, listRows := setupBgTaskTest(t)
	require.NoError(t, sink.UpsertBackgroundTask(bgtask.Upsert{
		RowKey: "task-1", Kind: bgtask.KindSubagent, Title: "x", Status: bgtask.StatusRunning,
	}))
	require.NoError(t, sink.CloseBackgroundTask("task-1", bgtask.StatusSucceeded))
	rows := listRows()
	require.Len(t, rows, 1)
	assert.Equal(t, leapmuxv1.BackgroundTaskStatus(bgtask.StatusSucceeded), rows[0].Status)
	assert.True(t, rows[0].EndedAt.Valid, "final close stamps ended_at")
}

// TestBgTask_CloseIsIdempotentOnFinishedRow verifies a second close on an
// already-finished row is a no-op (CloseAgentBackgroundTask only closes active
// rows). The ended_at and status must not change.
func TestBgTask_CloseIsIdempotentOnFinishedRow(t *testing.T) {
	t.Parallel()

	sink, _, listRows := setupBgTaskTest(t)
	require.NoError(t, sink.UpsertBackgroundTask(bgtask.Upsert{
		RowKey: "task-1", Kind: bgtask.KindSubagent, Title: "x", Status: bgtask.StatusRunning,
	}))
	require.NoError(t, sink.CloseBackgroundTask("task-1", bgtask.StatusSucceeded))
	rows := listRows()
	require.Len(t, rows, 1)
	endedAt := rows[0].EndedAt

	// Re-close with a different status — must not resurrect/re-close.
	require.NoError(t, sink.CloseBackgroundTask("task-1", bgtask.StatusFailed))
	rows = listRows()
	require.Len(t, rows, 1)
	assert.Equal(t, leapmuxv1.BackgroundTaskStatus(bgtask.StatusSucceeded), rows[0].Status, "first final status wins")
	assert.Equal(t, endedAt, rows[0].EndedAt, "ended_at must not change on re-close")
}

func TestBgTask_CloseRefinesUnknownOutcomeAndPreservesEndedAt(t *testing.T) {
	t.Parallel()

	sink, _, listRows := setupBgTaskTest(t)
	require.NoError(t, sink.UpsertBackgroundTask(bgtask.Upsert{
		RowKey: "task-1", Kind: bgtask.KindShell, Title: "cmd", Status: bgtask.StatusRunning,
	}))
	require.NoError(t, sink.CloseBackgroundTask("task-1", bgtask.StatusEndedWithUnknownOutcome))
	rows := listRows()
	require.Len(t, rows, 1)
	assert.Equal(t, leapmuxv1.BackgroundTaskStatus(bgtask.StatusEndedWithUnknownOutcome), rows[0].Status)
	endedAt := rows[0].EndedAt
	require.True(t, endedAt.Valid)

	// Re-closing with unknown outcome again is a no-op.
	require.NoError(t, sink.CloseBackgroundTask("task-1", bgtask.StatusEndedWithUnknownOutcome))

	// A concrete finished outcome refines StatusEndedWithUnknownOutcome while preserving ended_at.
	require.NoError(t, sink.CloseBackgroundTask("task-1", bgtask.StatusSucceeded))
	rows = listRows()
	require.Len(t, rows, 1)
	assert.Equal(t, leapmuxv1.BackgroundTaskStatus(bgtask.StatusSucceeded), rows[0].Status)
	assert.Equal(t, endedAt, rows[0].EndedAt, "refining unknown outcome keeps original ended_at")

	// Once concrete, a later close cannot relabel it.
	require.NoError(t, sink.CloseBackgroundTask("task-1", bgtask.StatusFailed))
	rows = listRows()
	require.Len(t, rows, 1)
	assert.Equal(t, leapmuxv1.BackgroundTaskStatus(bgtask.StatusSucceeded), rows[0].Status)
	assert.Equal(t, endedAt, rows[0].EndedAt)
}

func TestBgTask_CapEvictsOldestFinished(t *testing.T) {
	t.Parallel()

	sink, _, listRows := setupBgTaskTest(t)
	// Seed MaxTasks rows: the first is completed (oldest finished), the rest running.
	for i := 1; i <= bgtask.MaxTasks; i++ {
		status := bgtask.StatusRunning
		if i == 1 {
			status = bgtask.StatusSucceeded
		}
		require.NoError(t, sink.UpsertBackgroundTask(bgtask.Upsert{
			RowKey: fmt.Sprintf("task-%d", i),
			Kind:   bgtask.KindSubagent,
			Title:  fmt.Sprintf("task %d", i),
			Status: status,
		}))
	}
	require.Len(t, listRows(), bgtask.MaxTasks)

	// Insert one more at the cap: task-1 (completed) should be evicted.
	require.NoError(t, sink.UpsertBackgroundTask(bgtask.Upsert{
		RowKey: "task-new", Kind: bgtask.KindSubagent, Title: "fresh", Status: bgtask.StatusRunning,
	}))
	rows := listRows()
	require.Len(t, rows, bgtask.MaxTasks, "cap maintained")
	keys := make(map[string]struct{}, len(rows))
	for _, r := range rows {
		keys[r.RowKey] = struct{}{}
	}
	assert.NotContains(t, keys, "task-1", "oldest finished row evicted")
	assert.Contains(t, keys, "task-new")
}

func TestBgTask_FinishedWithoutOutcomeClearsActivityAndCanBeEvicted(t *testing.T) {
	t.Parallel()
	svc, sink, ownerID, listRows := setupBgTaskTestWithService(t)
	require.NoError(t, sink.UpsertBackgroundTask(bgtask.Upsert{RowKey: "old-active", Kind: bgtask.KindShell, Status: bgtask.StatusRunning}))
	require.NoError(t, sink.UpsertBackgroundTask(bgtask.Upsert{RowKey: "unknown-outcome", Kind: bgtask.KindShell, Status: bgtask.StatusRunning}))
	require.NoError(t, sink.CloseBackgroundTask("unknown-outcome", bgtask.StatusEndedWithUnknownOutcome))
	finished := registrySnapshotRow(t, svc, ownerID, "unknown-outcome")
	assert.False(t, finished.Status.IsWorking())
	assert.True(t, finished.Status.IsFinished())
	assert.False(t, finished.EndedAt.IsZero())
	for index := 2; index < bgtask.MaxTasks; index++ {
		require.NoError(t, sink.UpsertBackgroundTask(bgtask.Upsert{RowKey: fmt.Sprintf("active-%d", index), Kind: bgtask.KindShell, Status: bgtask.StatusRunning}))
	}
	require.NoError(t, sink.UpsertBackgroundTask(bgtask.Upsert{RowKey: "new-active", Kind: bgtask.KindShell, Status: bgtask.StatusRunning}))
	keys := rowKeySet(listRows())
	assert.Len(t, keys, bgtask.MaxTasks)
	assert.Contains(t, keys, "old-active")
	assert.Contains(t, keys, "new-active")
	assert.NotContains(t, keys, "unknown-outcome")
}

func TestBgTask_CapNoFinishedRowEvictsOldestActive(t *testing.T) {
	t.Parallel()

	svc, sink, ownerID, listRows := setupBgTaskTestWithService(t)
	// Seed MaxTasks running rows — no finished row for eviction to take.
	for i := 1; i <= bgtask.MaxTasks; i++ {
		require.NoError(t, sink.UpsertBackgroundTask(bgtask.Upsert{
			RowKey: fmt.Sprintf("task-%d", i),
			Kind:   bgtask.KindSubagent,
			Title:  fmt.Sprintf("task %d", i),
			Status: bgtask.StatusRunning,
		}))
	}
	require.Len(t, listRows(), bgtask.MaxTasks)

	// Insert one more at the cap with no finished row: active rows are NEVER
	// evicted, so task-1 stays displayed alongside task-new until rows finish.
	require.NoError(t, sink.UpsertBackgroundTask(bgtask.Upsert{
		RowKey: "task-new", Kind: bgtask.KindSubagent, Title: "fresh", Status: bgtask.StatusRunning,
	}))
	rows := listRows()
	require.Len(t, rows, bgtask.MaxTasks+1, "active rows remain in storage")
	keys := displayedRowKeys(t, svc, ownerID)
	require.Len(t, keys, bgtask.MaxTasks+1, "active rows are never evicted at the cap")
	assert.Contains(t, keys, "task-1", "oldest active row stays displayed")
	assert.Contains(t, keys, "task-new", "new row linked")
	assert.Contains(t, rowKeySet(rows), "task-1")
	assert.EqualValues(t, bgtask.MaxTasks+1, svc.Output.AgentActivitySnapshot(ownerID, ownerID).ActiveTasks)

	// Once an active row finishes while the pool is over cap, the oldest
	// finished row is trimmed back down to MaxTasks.
	require.NoError(t, sink.CloseBackgroundTask("task-1", bgtask.StatusSucceeded))
	keysAfterClose := displayedRowKeys(t, svc, ownerID)
	require.Len(t, keysAfterClose, bgtask.MaxTasks, "finishing a row trims the pool back to MaxTasks")
	assert.NotContains(t, keysAfterClose, "task-1", "the finished row is trimmed once the pool exceeds cap")
	assert.Contains(t, keysAfterClose, "task-new")
}

// TestBgTask_CapAllActiveLinkedHoldsTheDisplayCap verifies that a pool full of
// linked ACTIVE rows keeps every active row displayed and linked without
// evicting any active row.
func TestBgTask_CapAllActiveLinkedHoldsTheDisplayCap(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, sink, ownerID, listRows := setupBgTaskTestWithService(t)
	// Seed MaxTasks running rows, each linked to a distinct child transcript.
	for i := 1; i <= bgtask.MaxTasks; i++ {
		require.NoError(t, sink.UpsertBackgroundTask(bgtask.Upsert{
			Role: bgtask.RoleChildTask,

			RowKey:       fmt.Sprintf("task-%d", i),
			Kind:         bgtask.KindSubagent,
			Title:        fmt.Sprintf("task %d", i),
			ChildAgentID: fmt.Sprintf("child-%d", i),
			Status:       bgtask.StatusRunning,
		}))
	}

	require.NoError(t, sink.UpsertBackgroundTask(bgtask.Upsert{
		Role: bgtask.RoleChildTask,

		RowKey:       "task-new",
		Kind:         bgtask.KindSubagent,
		Title:        "fresh",
		ChildAgentID: "child-new",
		Status:       bgtask.StatusRunning,
	}))

	displayed := displayedRowKeys(t, svc, ownerID)
	assert.Len(t, displayed, bgtask.MaxTasks+1, "all active linked rows stay displayed")
	assert.Contains(t, displayed, "task-1", "oldest active row stays displayed")
	assert.Contains(t, displayed, "task-new")

	// The table keeps every row, so no child lost its index.
	assert.Len(t, listRows(), bgtask.MaxTasks+1, "every row stays in the table")
	for i := 1; i <= bgtask.MaxTasks; i++ {
		_, err := svc.Queries.GetAgentBackgroundTaskByChildAgentID(ctx, fmt.Sprintf("child-%d", i))
		assert.NoError(t, err, "child-%d linkage preserved", i)
	}
}

// TestBgTask_CapAllActiveEvictsTheOldestWhateverItCarries verifies that when
// every row in the pool is active, neither linked nor unlinked active rows are
// evicted.
func TestBgTask_CapAllActiveEvictsTheOldestWhateverItCarries(t *testing.T) {
	t.Parallel()

	svc, sink, ownerID, listRows := setupBgTaskTestWithService(t)
	require.NoError(t, sink.UpsertBackgroundTask(bgtask.Upsert{
		Role: bgtask.RoleChildTask,

		RowKey: "task-1", Kind: bgtask.KindSubagent, Title: "linked", ChildAgentID: "child-1", Status: bgtask.StatusRunning,
	}))
	require.NoError(t, sink.UpsertBackgroundTask(bgtask.Upsert{
		RowKey: "task-2", Kind: bgtask.KindSubagent, Title: "unlinked", Status: bgtask.StatusRunning,
	}))
	for i := 3; i <= bgtask.MaxTasks; i++ {
		require.NoError(t, sink.UpsertBackgroundTask(bgtask.Upsert{
			Role: bgtask.RoleChildTask,

			RowKey: fmt.Sprintf("task-%d", i), Kind: bgtask.KindSubagent, Title: fmt.Sprintf("t%d", i),
			ChildAgentID: fmt.Sprintf("child-%d", i), Status: bgtask.StatusRunning,
		}))
	}
	require.Len(t, displayedRowKeys(t, svc, ownerID), bgtask.MaxTasks)

	require.NoError(t, sink.UpsertBackgroundTask(bgtask.Upsert{
		RowKey: "task-new", Kind: bgtask.KindSubagent, Title: "fresh", Status: bgtask.StatusRunning,
	}))

	displayed := displayedRowKeys(t, svc, ownerID)
	require.Len(t, displayed, bgtask.MaxTasks+1, "no active row is evicted")
	assert.Contains(t, displayed, "task-1", "the oldest active linked row stays displayed")
	assert.Contains(t, displayed, "task-2", "the unlinked active row stays displayed")
	assert.Contains(t, displayed, "task-new")

	assert.Contains(t, rowKeySet(listRows()), "task-1", "a linked row stays in the table")
	childID, status, ok, err := sink.LookupBackgroundTask("task-1")
	require.NoError(t, err)
	require.True(t, ok, "the row resolves by key")
	assert.Equal(t, "child-1", childID)
	assert.Equal(t, bgtask.StatusRunning, status)
}

// A finished row without a child transcript has no remaining ownership to
// preserve, so eviction reclaims it.
func TestBgTask_CapDeletesAnEvictedUnlinkedRow(t *testing.T) {
	t.Parallel()

	svc, sink, ownerID, listRows := setupBgTaskTestWithService(t)
	require.NoError(t, sink.UpsertBackgroundTask(bgtask.Upsert{
		RowKey: "shell-1", Kind: bgtask.KindShell, Title: "npm test", Status: bgtask.StatusSucceeded,
	}))
	for i := 2; i <= bgtask.MaxTasks; i++ {
		require.NoError(t, sink.UpsertBackgroundTask(bgtask.Upsert{
			RowKey: fmt.Sprintf("shell-%d", i), Kind: bgtask.KindShell,
			Title: fmt.Sprintf("cmd %d", i), Status: bgtask.StatusRunning,
		}))
	}
	require.Len(t, listRows(), bgtask.MaxTasks)

	require.NoError(t, sink.UpsertBackgroundTask(bgtask.Upsert{
		RowKey: "shell-new", Kind: bgtask.KindShell, Title: "fresh", Status: bgtask.StatusRunning,
	}))

	assert.NotContains(t, displayedRowKeys(t, svc, ownerID), "shell-1")
	assert.NotContains(t, rowKeySet(listRows()), "shell-1", "an unlinked row is deleted, not retained")
	assert.Len(t, listRows(), bgtask.MaxTasks, "the table holds the cap when nothing is retained")

	_, _, ok, err := sink.LookupBackgroundTask("shell-1")
	require.NoError(t, err)
	assert.False(t, ok, "a deleted row resolves nowhere")
}

// The linkage is what eviction must not destroy: past the cap a finished
// subagent still has to resolve its transcript, both by row key (a Claude
// SendMessage revive) and by child agent id (send-to-subagent and interrupt).
func TestBgTask_CapRetainsAnEvictedLinkedRow(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, sink, ownerID, listRows := setupBgTaskTestWithService(t)
	for i := 1; i <= bgtask.MaxTasks; i++ {
		require.NoError(t, sink.UpsertBackgroundTask(bgtask.Upsert{
			Role: bgtask.RoleChildTask,

			RowKey: fmt.Sprintf("task-%d", i), Kind: bgtask.KindSubagent, Title: fmt.Sprintf("t%d", i),
			ChildAgentID: fmt.Sprintf("child-%d", i), Status: bgtask.StatusSucceeded,
		}))
	}
	require.NoError(t, sink.UpsertBackgroundTask(bgtask.Upsert{
		Role: bgtask.RoleChildTask,

		RowKey: "task-new", Kind: bgtask.KindSubagent, Title: "fresh",
		ChildAgentID: "child-new", Status: bgtask.StatusRunning,
	}))

	require.NotContains(t, displayedRowKeys(t, svc, ownerID), "task-1",
		"the oldest finished row left the display list")

	// Route 1: row key -> child. This is what a revive reads.
	childID, status, ok, err := sink.LookupBackgroundTask("task-1")
	require.NoError(t, err)
	require.True(t, ok, "the evicted row still resolves by key")
	assert.Equal(t, "child-1", childID)
	assert.Equal(t, bgtask.StatusSucceeded, status, "the retained row keeps its final status")

	// Route 2: child -> (owner, row key). This is what send and interrupt read.
	row, err := svc.Queries.GetAgentBackgroundTaskByChildAgentID(ctx, "child-1")
	require.NoError(t, err, "the reverse lookup behind send/interrupt still resolves")
	assert.Equal(t, ownerID, row.OwnerAgentID)
	assert.Equal(t, "task-1", row.RowKey)

	assert.Len(t, listRows(), bgtask.MaxTasks+1, "the table keeps the retained row")
}

func TestBgTask_RenameRekeysRowAndPreservesStatus(t *testing.T) {
	t.Parallel()

	sink, _, listRows := setupBgTaskTest(t)
	// Open a Running row under the spawn key.
	require.NoError(t, sink.UpsertBackgroundTask(bgtask.Upsert{
		RowKey: "spawn-key", Kind: bgtask.KindSubagent, Title: "spawn", Status: bgtask.StatusRunning,
	}))
	require.Len(t, listRows(), 1)

	// Rename to the stable child session id, then close it.
	require.NoError(t, sink.RenameBackgroundTask("spawn-key", "sess-stable"))
	require.NoError(t, sink.CloseBackgroundTask("sess-stable", bgtask.StatusSucceeded))

	rows := listRows()
	require.Len(t, rows, 1, "rename collapsed the lifecycle to one row")
	assert.Equal(t, "sess-stable", rows[0].RowKey)
	assert.Equal(t, leapmuxv1.BackgroundTaskStatus(bgtask.StatusSucceeded), rows[0].Status, "status preserved across the rename")
	// The old spawn key is gone.
	for _, r := range rows {
		assert.NotEqual(t, "spawn-key", r.RowKey, "spawn key renamed away")
	}
}

func TestBgTask_RenameIsNoOpForMissingRow(t *testing.T) {
	t.Parallel()

	sink, _, listRows := setupBgTaskTest(t)
	// Renaming a key that was never inserted is a no-op (no row created).
	require.NoError(t, sink.RenameBackgroundTask("absent", "whatever"))
	assert.Empty(t, listRows())
}

// TestBgTask_RenameOntoOccupiedKeyDropsTheDuplicate covers the session-replay
// collision. (owner_agent_id, row_key) is the PRIMARY KEY, so a rename onto an
// occupied key fails the UPDATE. That is reachable: a replay re-creates the
// spawn row under the toolCallId while the pre-restart row already sits, closed,
// under the session id. The failed rename used to leave the re-created row
// Running for the life of the process, which pinned the parent's thinking
// indicator. The row already at newKey wins; the duplicate at oldKey is dropped.
func TestBgTask_RenameOntoOccupiedKeyDropsTheDuplicate(t *testing.T) {
	t.Parallel()

	sink, _, listRows := setupBgTaskTest(t)
	// The completed row from before the restart, already re-keyed to the session id.
	require.NoError(t, sink.UpsertBackgroundTask(bgtask.Upsert{
		RowKey: "sess-stable", Kind: bgtask.KindSubagent, Title: "spawn", Status: bgtask.StatusRunning,
	}))
	require.NoError(t, sink.CloseBackgroundTask("sess-stable", bgtask.StatusSucceeded))
	// The replay re-creates the spawn row under the toolCallId.
	require.NoError(t, sink.UpsertBackgroundTask(bgtask.Upsert{
		RowKey: "spawn-key", Kind: bgtask.KindSubagent, Title: "spawn", Status: bgtask.StatusRunning,
	}))
	require.Len(t, listRows(), 2)

	// The replayed final update renames onto the occupied key.
	require.NoError(t, sink.RenameBackgroundTask("spawn-key", "sess-stable"))

	rows := listRows()
	require.Len(t, rows, 1, "the duplicate is dropped rather than left Running")
	assert.Equal(t, "sess-stable", rows[0].RowKey)
	assert.Equal(t, leapmuxv1.BackgroundTaskStatus(bgtask.StatusSucceeded), rows[0].Status, "the surviving row keeps its final status")
}

// A combined child-task alias transfers its canonical role and link to an
// existing destination. The one surviving row retains the destination lifecycle.
func TestBgTask_RenameOntoOccupiedKeyTransfersCanonicalResponsibility(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, sink, ownerID, listRows := setupBgTaskTestWithService(t)
	require.NoError(t, sink.UpsertBackgroundTask(bgtask.Upsert{
		RowKey: "sess-stable", Kind: bgtask.KindSubagent, Title: "spawn", Status: bgtask.StatusRunning,
	}))
	require.NoError(t, sink.CloseBackgroundTask("sess-stable", bgtask.StatusSucceeded))
	require.NoError(t, sink.UpsertBackgroundTask(bgtask.Upsert{
		Role: bgtask.RoleChildTask,

		RowKey: "spawn-key", Kind: bgtask.KindSubagent, Title: "spawn",
		ChildAgentID: "child-1", Status: bgtask.StatusRunning,
	}))

	require.NoError(t, sink.RenameBackgroundTask("spawn-key", "sess-stable"))

	assert.NotContains(t, displayedRowKeys(t, svc, ownerID), "spawn-key",
		"the duplicate leaves the display list either way")
	assert.NotContains(t, rowKeySet(listRows()), "spawn-key", "the target now retains canonical responsibility")
	row, err := svc.Queries.GetAgentBackgroundTaskByChildAgentID(ctx, "child-1")
	require.NoError(t, err, "the child keeps its index")
	assert.Equal(t, "sess-stable", row.RowKey)
	assert.Equal(t, leapmuxv1.BackgroundTaskRole_BACKGROUND_TASK_ROLE_CHILD_TASK, row.Role)
	assert.Zero(t, svc.Output.AgentActivitySnapshot(ownerID, ownerID).ActiveTasks, "the target lifecycle remains authoritative after canonical transfer")
}

// When the winner carries the SAME child as the loser, the loser is deleted
// outright. Retention exists to preserve the one index from a child agent id
// back to (owner, row_key); the winner already IS that index, so keeping the
// loser stores a permanent duplicate instead of an only copy.
//
// Claude's restart reaches exactly this shape whenever the reorder outlives the
// process that could have resolved it from the child: the pre-start row and the
// task row both carry the subagent's transcript. A retained loser is never
// reclaimed -- it stays Running, and every reclaim pass wants a finished row
// with no child -- so the next cold-start seed reads it back and the sidebar
// lists one subagent twice.
func TestBgTask_RenameOntoOccupiedKeyDropsALoserTheWinnerSupersedes(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, sink, ownerID, listRows := setupBgTaskTestWithService(t)
	require.NoError(t, sink.UpsertBackgroundTask(bgtask.Upsert{
		Role: bgtask.RoleChildTask,

		RowKey: "task-1", Kind: bgtask.KindSubagent, Title: "spawn",
		ChildAgentID: "child-1", Status: bgtask.StatusRunning,
	}))
	require.NoError(t, sink.UpsertBackgroundTask(bgtask.Upsert{
		Role: bgtask.RoleTaskOutcome,

		RowKey: "prestart:tu-spawn", Kind: bgtask.KindSubagent,
		ChildAgentID: "child-1", Status: bgtask.StatusRunning,
	}))

	require.NoError(t, sink.RenameBackgroundTask("prestart:tu-spawn", "task-1"))

	assert.NotContains(t, displayedRowKeys(t, svc, ownerID), "prestart:tu-spawn",
		"the duplicate leaves the display list")
	assert.NotContains(t, rowKeySet(listRows()), "prestart:tu-spawn",
		"and its row goes too, because the winner already indexes that child")
	row, err := svc.Queries.GetAgentBackgroundTaskByChildAgentID(ctx, "child-1")
	require.NoError(t, err, "the child keeps its index")
	assert.Equal(t, "task-1", row.RowKey, "on the row that survived")
}

// TestBgTask_RenameOnColdCacheRekeysDBRow verifies the rename seeds the cache
// BEFORE re-keying it: a rename arriving as the first registry touch for a root
// (after a worker restart emptied the in-memory cache) must still re-key the
// persisted DB row. Before the fix, renameRowKeyLocked ran on an empty cache,
// returned false, and the DB rename was skipped entirely -- leaking the spawn
// row Running under the old key.
func TestBgTask_RenameOnColdCacheRekeysDBRow(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, _, _ := setupTestService(t)
	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
		ID:            "agent-cold",
		WorkingDir:    t.TempDir(),
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
	}))
	sink := newTestRootOutputSink(t, svc.Output, "agent-cold", leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE)
	require.NoError(t, sink.UpsertBackgroundTask(bgtask.Upsert{
		RowKey: "spawn-key", Kind: bgtask.KindSubagent, Title: "spawn", Status: bgtask.StatusRunning,
	}))

	// Simulate a worker restart: the DB row survives, the in-memory cache is gone.
	svc.Output.bgtasks.Delete("agent-cold")

	// A final update that renames spawn-key -> sess-stable is the first
	// registry touch on the fresh cache.
	require.NoError(t, sink.RenameBackgroundTask("spawn-key", "sess-stable"))

	rows, err := svc.Queries.ListAgentBackgroundTasksNewestFirst(ctx, db.ListAgentBackgroundTasksNewestFirstParams{
		OwnerAgentID: "agent-cold", Limit: 1000,
	})
	require.NoError(t, err)
	require.Len(t, rows, 1, "DB row re-keyed on a cold cache")
	assert.Equal(t, "sess-stable", rows[0].RowKey)
	assert.NotEqual(t, "spawn-key", rows[0].RowKey, "old key replaced")
}

// TestBgTask_RenameSanitizesOldKey verifies the rename sanitizes oldKey the same
// way UpsertBackgroundTask sanitizes the row key it opens. A spawn row opened
// under a control-char-carrying toolCallId (one that embeds a newline)
// is stored SANITIZED; the raw toolCallId a provider passes as RenameFrom must
// be sanitized too, or the WHERE row_key = oldKey clause never matches and the
// rename silently no-ops, leaking the spawn row Running.
func TestBgTask_RenameSanitizesOldKey(t *testing.T) {
	t.Parallel()

	sink, _, listRows := setupBgTaskTest(t)
	// Open the spawn row under a key containing a control char. Upsert sanitizes
	// it, so the DB row is keyed by the sanitized form.
	require.NoError(t, sink.UpsertBackgroundTask(bgtask.Upsert{
		RowKey: "call-abc\nfc-def", Kind: bgtask.KindSubagent, Title: "x", Status: bgtask.StatusRunning,
	}))

	// A provider passes the RAW (unsanitized) toolCallId as RenameFrom.
	require.NoError(t, sink.RenameBackgroundTask("call-abc\nfc-def", "sess-stable"))

	rows := listRows()
	require.Len(t, rows, 1, "the spawn row was re-keyed, not duplicated or leaked")
	assert.Equal(t, "sess-stable", rows[0].RowKey)
}

// TestBgTask_ShutdownCtxCancelledAfterCancelBackgroundCtx verifies the bgtask
// write context is cancelled once Service.Shutdown has called
// CancelBackgroundCtx, so an undrained in-flight write fails fast instead of
// racing sqlDB.Close().
func TestBgTask_ShutdownCtxCancelledAfterCancelBackgroundCtx(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, _, _ := setupTestService(t)
	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
		ID:            "agent-shutdown",
		WorkingDir:    t.TempDir(),
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
	}))
	sink := newTestRootOutputSink(t, svc.Output, "agent-shutdown", leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE)

	// Before cancel: a write succeeds.
	require.NoError(t, sink.UpsertBackgroundTask(bgtask.Upsert{
		RowKey: "pre-shutdown", Kind: bgtask.KindSubagent, Status: bgtask.StatusRunning,
	}))

	// Shutdown drains then cancels the bgtask context.
	svc.Output.CancelBackgroundCtx()

	// After cancel: a bgtask write fails with context.Canceled. The sink's write
	// path routes through bgTaskCtx(), which now returns the cancelled context.
	err := sink.UpsertBackgroundTask(bgtask.Upsert{
		RowKey: "post-shutdown", Kind: bgtask.KindSubagent, Status: bgtask.StatusRunning,
	})
	assert.ErrorIs(t, err, context.Canceled, "write after shutdown context cancel fails fast")
}

func TestBgTask_LoadSeedsCacheFromDB(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, _, _ := setupTestService(t)
	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
		ID:            "agent-1",
		WorkingDir:    t.TempDir(),
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
	}))
	// Seed a row directly in the DB (cold-start path).
	writeBackgroundTaskFixture(t, svc.Queries, db.UpsertAgentBackgroundTaskParams{
		Role: leapmuxv1.BackgroundTaskRole_BACKGROUND_TASK_ROLE_TASK_OUTCOME,

		OwnerAgentID: "agent-1", RowKey: "seeded", Seq: 1,
		Kind: leapmuxv1.BackgroundTaskKind(bgtask.KindSubagent), Title: "seeded row", Status: leapmuxv1.BackgroundTaskStatus(bgtask.StatusRunning),
	})
	items, err := svc.Output.LoadBackgroundTasks(ctx, "agent-1")
	require.NoError(t, err)
	require.Len(t, items, 1)
	assert.Equal(t, "seeded", items[0].RowKey)
	assert.Equal(t, "seeded row", items[0].Title)
}

// The registry's final status on a process exit rides on the ExitHandler the
// worker installs (bootstrap's SetOnExit -> Service.HandleAgentProcessExit).
// That handler is where "the process behind this work is gone" becomes a status
// on the rows, and nothing else asserted it -- so a change that stopped calling
// it would leave every open subagent and shell row behind after its process
// dies. A running row would keep the parent tab busy, and a paused row could
// appear resumable when no process owns it.
func TestBgTask_ProcessExitGivesEveryOpenRowAFinalStatus(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, _, _ := setupTestService(t)
	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
		ID:            "agent-1",
		WorkingDir:    t.TempDir(),
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
	}))
	sink := newTestRootOutputSink(t, svc.Output, "agent-1", leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE)
	statusOf := func(rowKey string) bgtask.Status {
		t.Helper()
		rows, err := svc.Queries.ListAgentBackgroundTasksNewestFirst(ctx, db.ListAgentBackgroundTasksNewestFirstParams{
			OwnerAgentID: "agent-1", Limit: 1000,
		})
		require.NoError(t, err)
		for _, r := range rows {
			if r.RowKey == rowKey {
				return bgtask.Status(r.Status)
			}
		}
		t.Fatalf("no row %q", rowKey)
		return bgtask.StatusUnspecified
	}

	// Both kinds, a paused row, and a row that already ended: a crash must close
	// every open row and leave the finished row's outcome alone.
	require.NoError(t, sink.UpsertBackgroundTask(bgtask.Upsert{
		RowKey: "sub", Kind: bgtask.KindSubagent, Title: "review the diff", Status: bgtask.StatusRunning,
	}))
	require.NoError(t, sink.UpsertBackgroundTask(bgtask.Upsert{
		RowKey: "shell", Kind: bgtask.KindShell, Title: "npm test", Status: bgtask.StatusPending,
	}))
	require.NoError(t, sink.UpsertBackgroundTask(bgtask.Upsert{
		RowKey: "paused", Kind: bgtask.KindSubagent, Title: "paused child", Status: bgtask.StatusPaused,
	}))
	require.NoError(t, sink.UpsertBackgroundTask(bgtask.Upsert{
		RowKey: "done", Kind: bgtask.KindSubagent, Title: "already finished", Status: bgtask.StatusRunning,
	}))
	require.NoError(t, sink.CloseBackgroundTask("done", bgtask.StatusSucceeded))

	// A crash: the work did not stop, it was cut off.
	svc.HandleAgentProcessExit(agent.ProcessExit{AgentID: "agent-1", Err: errors.New("boom"), Stopped: false, Output: requireRootOutputSink(t, svc.Output, "agent-1")})
	assert.Equal(t, bgtask.StatusInterrupted, statusOf("sub"), "a running subagent row ends when its process dies")
	assert.Equal(t, bgtask.StatusInterrupted, statusOf("shell"), "a queued shell row ends too -- it will never run")
	assert.Equal(t, bgtask.StatusInterrupted, statusOf("paused"), "a paused child cannot resume after its process dies")
	assert.Equal(t, bgtask.StatusSucceeded, statusOf("done"), "a row that already ended keeps its own outcome")

	// An explicit stop is a deliberate user action, not a failure.
	require.NoError(t, sink.UpsertBackgroundTask(bgtask.Upsert{
		RowKey: "later", Kind: bgtask.KindShell, Title: "sleep 60", Status: bgtask.StatusRunning,
	}))
	svc.HandleAgentProcessExit(agent.ProcessExit{AgentID: "agent-1", Err: nil, Stopped: true, Output: requireRootOutputSink(t, svc.Output, "agent-1")})
	assert.Equal(t, bgtask.StatusStopped, statusOf("later"))
	assert.Equal(t, bgtask.StatusInterrupted, statusOf("sub"), "the earlier exit's verdict is not rewritten")
}

func TestBgTask_MarkExitedStoppedVsInterrupted(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, _, _ := setupTestService(t)
	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
		ID:            "agent-1",
		WorkingDir:    t.TempDir(),
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
	}))
	sink := newTestRootOutputSink(t, svc.Output, "agent-1", leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE)
	listRows := func() []db.AgentBackgroundTask {
		t.Helper()
		rows, err := svc.Queries.ListAgentBackgroundTasksNewestFirst(ctx, db.ListAgentBackgroundTasksNewestFirstParams{
			OwnerAgentID: "agent-1", Limit: 1000,
		})
		require.NoError(t, err)
		return rows
	}
	require.NoError(t, sink.UpsertBackgroundTask(bgtask.Upsert{
		RowKey: "a", Kind: bgtask.KindSubagent, Title: "a", Status: bgtask.StatusRunning,
	}))
	require.NoError(t, sink.UpsertBackgroundTask(bgtask.Upsert{
		RowKey: "b", Kind: bgtask.KindSubagent, Title: "b", Status: bgtask.StatusRunning,
	}))

	// Mark all active rows exited as stopped (a user-initiated close path).
	svc.Output.MarkAgentBackgroundTasksExited("agent-1", true)
	rows := listRows()
	require.Len(t, rows, 2)
	for _, r := range rows {
		assert.Equal(t, leapmuxv1.BackgroundTaskStatus(bgtask.StatusStopped), r.Status, "stopped=true maps to StatusStopped")
		assert.True(t, r.EndedAt.Valid)
	}

	// Reset with fresh rows and mark interrupted (a worker restart).
	require.NoError(t, sink.UpsertBackgroundTask(bgtask.Upsert{
		RowKey: "c", Kind: bgtask.KindSubagent, Title: "c", Status: bgtask.StatusRunning,
	}))
	svc.Output.MarkAgentBackgroundTasksExited("agent-1", false)
	rows = listRows()
	var cRow *db.AgentBackgroundTask
	for i := range rows {
		if rows[i].RowKey == "c" {
			cRow = &rows[i]
			break
		}
	}
	require.NotNil(t, cRow)
	assert.Equal(t, leapmuxv1.BackgroundTaskStatus(bgtask.StatusInterrupted), cRow.Status, "stopped=false maps to StatusInterrupted")
}

func TestBgTask_CleanupDropsCache(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, _, _ := setupTestService(t)
	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
		ID:            "agent-1",
		WorkingDir:    t.TempDir(),
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
	}))
	sink := newTestRootOutputSink(t, svc.Output, "agent-1", leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE)
	require.NoError(t, sink.UpsertBackgroundTask(bgtask.Upsert{
		RowKey: "task-1", Kind: bgtask.KindSubagent, Title: "x", Status: bgtask.StatusRunning,
	}))
	// The cache is seeded now.
	_, loaded := svc.Output.bgtasks.Load("agent-1")
	assert.True(t, loaded, "cache populated after upsert")

	svc.Output.CleanupAgent("agent-1")
	_, loaded = svc.Output.bgtasks.Load("agent-1")
	assert.False(t, loaded, "cache dropped after CleanupAgent")
}

// TestUpsertBackgroundTaskKeepsTheRowKeyVerbatim verifies that the neutral
// layer stores a provider's row key exactly as the provider wrote it, and that
// every later primitive addresses the row by that same string.
//
// The key that carries an embedded newline is a toolCallId shape that a
// provider was observed to send. The layer used to STRIP it, which is what made the rule
// non-injective: see TestUpsertBackgroundTaskRefusesToMergeTwoKeys below.
// Readability is answered at the reader instead (rowTitle in
// BackgroundTaskList.tsx), so the identity can stay verbatim.
func TestUpsertBackgroundTaskKeepsTheRowKeyVerbatim(t *testing.T) {
	t.Parallel()

	svc, sink, ownerID, listRows := setupBgTaskTestWithService(t)
	const key = "call-abc\nfc-def"
	require.NoError(t, sink.UpsertBackgroundTask(bgtask.Upsert{
		RowKey: key,
		Kind:   bgtask.KindSubagent,
		Title:  "x",
		Status: bgtask.StatusRunning,
	}))
	rows := listRows()
	require.Len(t, rows, 1)
	assert.Equal(t, key, rows[0].RowKey, "the key reaches the DB as the provider wrote it")

	// The update and the close address the row by the SAME string the provider
	// sent. A rewrite on one path and not the other is how a status update
	// stops finding its own row.
	require.NoError(t, sink.UpdateBackgroundTaskStatus(key, bgtask.StatusRunning, "working"))
	require.NoError(t, sink.CloseBackgroundTask(key, bgtask.StatusSucceeded))
	rows = listRows()
	require.Len(t, rows, 1)
	assert.Equal(t, leapmuxv1.BackgroundTaskStatus(bgtask.StatusSucceeded), rows[0].Status)
	items, err := svc.Output.LoadBackgroundTasks(t.Context(), ownerID)
	require.NoError(t, err)
	require.Len(t, items, 1)
	assert.Equal(t, "working", items[0].ActiveForm)
}

// The regression this rule exists for, end to end. Two providers' keys that a
// strip or a cap maps onto one string must stay TWO registry rows. When they
// did not, the second task overwrote the first's title and status, and one of
// the two disappeared from the sidebar with no report of why.
func TestUpsertBackgroundTaskRefusesToMergeTwoKeys(t *testing.T) {
	t.Parallel()

	sink, _, listRows := setupBgTaskTest(t)
	pairs := [][2]string{
		{"call-abc", "call-a\u200bbc"},                                         // an invisible character
		{"call-def", "call-def\n"},                                             // a trailing newline
		{"call-ghi", "call-\u202eghi"},                                         // a bidirectional override
		{strings.Repeat("k", 250) + "-one", strings.Repeat("k", 250) + "-two"}, // differ past a 256-byte cap
	}
	for i, pair := range pairs {
		for j, key := range pair {
			require.NoErrorf(t, sink.UpsertBackgroundTask(bgtask.Upsert{
				RowKey: key,
				Kind:   bgtask.KindShell,
				Title:  fmt.Sprintf("task %d-%d", i, j),
				Status: bgtask.StatusRunning,
			}), "pair %d member %d must be storable", i, j)
		}
	}

	rows := listRows()
	assert.Len(t, rows, 2*len(pairs), "each key must own a row: a merge loses one task per pair")

	// Every title survives, which is the user-visible half: a merge would have
	// left the second title on one row and dropped the first.
	titles := make([]string, 0, len(rows))
	for _, r := range rows {
		titles = append(titles, r.Title)
	}
	for i := range pairs {
		for j := range 2 {
			assert.Containsf(t, titles, fmt.Sprintf("task %d-%d", i, j),
				"the title of pair %d member %d must survive", i, j)
		}
	}
}

// An unusable provider key becomes a DERIVED key rather than a dropped row.
//
// Refusing kept the byte bound and the injectivity, and it cost the row: the
// whole background task never reached the sidebar, so a subagent ran with
// nothing on screen to say so. A digest keeps both properties and the row.
func TestUpsertBackgroundTaskDerivesAKeyForAnUnusableOne(t *testing.T) {
	t.Parallel()

	svc, sink, ownerID, listRows := setupBgTaskTestWithService(t)
	require.NoError(t, sink.UpsertBackgroundTask(bgtask.Upsert{
		RowKey: "good-key",
		Kind:   bgtask.KindShell,
		Title:  "kept",
		Status: bgtask.StatusRunning,
	}))

	for _, tc := range []struct{ name, key string }{
		{"past the byte limit", strings.Repeat("a", bgtask.RowKeyByteLimit+1)},
		{"invalid UTF-8", "call-\xffabc"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			require.NoError(t, sink.UpsertBackgroundTask(bgtask.Upsert{
				RowKey: tc.key,
				Kind:   bgtask.KindShell,
				Title:  "derived " + tc.name,
				Status: bgtask.StatusRunning,
			}))

			stored := bgtask.NormalizeRowKey(tc.key)
			require.NotEqual(t, tc.key, stored, "the test case must be one the rule refuses")
			assert.NoError(t, bgtask.ValidateRowKey(stored),
				"the derived key must itself be storable, or the next write refuses it again")

			// The lifecycle addresses the row by the RAW provider key on every
			// call, so each one must derive the same string. Deriving on the
			// upsert alone leaves the row Running for the life of the process.
			require.NoError(t, sink.UpdateBackgroundTaskStatus(tc.key, bgtask.StatusRunning, "working"))
			require.NoError(t, sink.CloseBackgroundTask(tc.key, bgtask.StatusSucceeded))

			row := findRow(t, listRows(), stored)
			assert.Equal(t, leapmuxv1.BackgroundTaskStatus(bgtask.StatusSucceeded), row.Status, "the close must find the row the upsert opened")
			assert.Equal(t, "derived "+tc.name, row.Title)
			items, err := svc.Output.LoadBackgroundTasks(t.Context(), ownerID)
			require.NoError(t, err)
			idx := slices.IndexFunc(items, func(i bgtask.Item) bool { return i.RowKey == stored })
			require.GreaterOrEqual(t, idx, 0)
			assert.Equal(t, "working", items[idx].ActiveForm)
		})
	}

	rows := listRows()
	assert.Len(t, rows, 3, "each unusable key owns a row of its own, beside the one already there")
	good := findRow(t, rows, "good-key")
	assert.Equal(t, "kept", good.Title, "a derived key must not disturb the row already there")
}

// The property that justified the refusal, kept by the rule that replaced it.
// Two over-long keys that share their first RowKeyByteLimit bytes are exactly
// what a cut merges -- and providers build keys by prefixing a fixed namespace,
// so a shared prefix is the ordinary case rather than a contrived one.
func TestUpsertBackgroundTaskDerivedKeysStayDistinct(t *testing.T) {
	t.Parallel()

	sink, _, listRows := setupBgTaskTest(t)
	prefix := strings.Repeat("p", bgtask.RowKeyByteLimit)
	for i, key := range []string{prefix + "-one", prefix + "-two"} {
		require.NoErrorf(t, sink.UpsertBackgroundTask(bgtask.Upsert{
			RowKey: key,
			Kind:   bgtask.KindShell,
			Title:  fmt.Sprintf("task %d", i),
			Status: bgtask.StatusRunning,
		}), "key %d must be storable", i)
	}

	rows := listRows()
	require.Len(t, rows, 2, "a cut would map both keys onto one row and lose a task")
	assert.NotEqual(t, rows[0].RowKey, rows[1].RowKey)
	titles := []string{rows[0].Title, rows[1].Title}
	assert.Contains(t, titles, "task 0")
	assert.Contains(t, titles, "task 1")
}

// Each KIND gets its own cap pool. A run that opens shell after shell must not
// evict the finished subagents -- those are the rows that carry a transcript
// worth reopening.
func TestBgTask_CapIsPerKind(t *testing.T) {
	t.Parallel()

	sink, _, listRows := setupBgTaskTest(t)
	// Fill the SUBAGENT pool with finished rows (the eviction-eligible kind).
	for i := 1; i <= bgtask.MaxTasks; i++ {
		require.NoError(t, sink.UpsertBackgroundTask(bgtask.Upsert{
			RowKey: fmt.Sprintf("agent-%d", i),
			Kind:   bgtask.KindSubagent,
			Title:  fmt.Sprintf("agent %d", i),
			Status: bgtask.StatusSucceeded,
		}))
	}
	require.Len(t, listRows(), bgtask.MaxTasks)

	// A shell row now has its own empty pool, so it is added WITHOUT evicting a
	// subagent -- the registry grows past what a single shared cap allowed.
	require.NoError(t, sink.UpsertBackgroundTask(bgtask.Upsert{
		RowKey: "shell-1", Kind: bgtask.KindShell, Title: "npm test", Status: bgtask.StatusRunning,
	}))
	rows := listRows()
	assert.Len(t, rows, bgtask.MaxTasks+1, "the shell lands in its own pool")
	keys := map[string]struct{}{}
	for _, r := range rows {
		keys[r.RowKey] = struct{}{}
	}
	assert.Contains(t, keys, "agent-1", "no subagent evicted to make room for a shell")
	assert.Contains(t, keys, "shell-1")
}

// The shell pool evicts its own oldest finished row once IT is full, and still
// leaves the subagent pool untouched.
func TestBgTask_ShellPoolEvictsShellsOnly(t *testing.T) {
	t.Parallel()

	sink, _, listRows := setupBgTaskTest(t)
	require.NoError(t, sink.UpsertBackgroundTask(bgtask.Upsert{
		RowKey: "agent-keep", Kind: bgtask.KindSubagent, Title: "keep me", Status: bgtask.StatusSucceeded,
	}))
	for i := 1; i <= bgtask.MaxTasks; i++ {
		require.NoError(t, sink.UpsertBackgroundTask(bgtask.Upsert{
			RowKey: fmt.Sprintf("shell-%d", i),
			Kind:   bgtask.KindShell,
			Title:  fmt.Sprintf("cmd %d", i),
			Status: bgtask.StatusSucceeded,
		}))
	}
	require.Len(t, listRows(), bgtask.MaxTasks+1)

	require.NoError(t, sink.UpsertBackgroundTask(bgtask.Upsert{
		RowKey: "shell-new", Kind: bgtask.KindShell, Title: "fresh", Status: bgtask.StatusRunning,
	}))
	rows := listRows()
	require.Len(t, rows, bgtask.MaxTasks+1, "the shell pool stayed at its cap")
	keys := map[string]struct{}{}
	for _, r := range rows {
		keys[r.RowKey] = struct{}{}
	}
	assert.NotContains(t, keys, "shell-1", "the shell pool evicted its own oldest finished row")
	assert.Contains(t, keys, "agent-keep", "the subagent pool is untouched")
	assert.Contains(t, keys, "shell-new")
}

// The cold-start seed must load every pool. A limit of just one cap would
// return one kind's rows and leave another pool looking empty, so a reboot
// would silently re-admit rows past the cap.
func TestBgTask_SeedLoadsEveryKindPool(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, _, _ := setupTestService(t)
	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
		ID:            "agent-1",
		WorkingDir:    t.TempDir(),
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
	}))
	sink := newTestRootOutputSink(t, svc.Output, "agent-1", leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE)
	for i := 1; i <= bgtask.MaxTasks; i++ {
		require.NoError(t, sink.UpsertBackgroundTask(bgtask.Upsert{
			RowKey: fmt.Sprintf("agent-%d", i), Kind: bgtask.KindSubagent,
			Title: "a", Status: bgtask.StatusSucceeded,
		}))
		require.NoError(t, sink.UpsertBackgroundTask(bgtask.Upsert{
			RowKey: fmt.Sprintf("shell-%d", i), Kind: bgtask.KindShell,
			Title: "s", Status: bgtask.StatusSucceeded,
		}))
		require.NoError(t, sink.UpsertBackgroundTask(bgtask.Upsert{
			RowKey: fmt.Sprintf("workflow-%d", i), Kind: bgtask.KindWorkflow,
			Title: "w", Status: bgtask.StatusSucceeded,
		}))
	}

	// Drop the warm cache so the next read seeds from the DB.
	svc.Output.CleanupAgent("agent-1")
	loaded, err := svc.Output.LoadBackgroundTasks(ctx, "agent-1")
	require.NoError(t, err)
	assert.Len(t, loaded, bgtask.MaxTasks*len(bgtask.Kinds), "the seed covers every pool, each to its own cap")
}

// A pool is seeded to ITS OWN cap, so a burst in one pool cannot starve another.
// Under one global window, an owner whose newest rows are all shells seeded an
// EMPTY subagent pool -- and the subagent rows are the ones carrying a
// transcript worth reopening.
func TestBgTask_SeedFillsEachPoolDespiteSkew(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, _, _ := setupTestService(t)
	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
		ID:            "agent-1",
		WorkingDir:    t.TempDir(),
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
	}))
	sink := newTestRootOutputSink(t, svc.Output, "agent-1", leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE)

	// A few subagents FIRST, then a full pool of newer shells on top of them.
	const subagents = 3
	for i := 1; i <= subagents; i++ {
		require.NoError(t, sink.UpsertBackgroundTask(bgtask.Upsert{
			RowKey: fmt.Sprintf("agent-%03d", i), Kind: bgtask.KindSubagent,
			Title: "a", Status: bgtask.StatusSucceeded,
		}))
	}
	for i := 1; i <= bgtask.MaxTasks; i++ {
		require.NoError(t, sink.UpsertBackgroundTask(bgtask.Upsert{
			RowKey: fmt.Sprintf("shell-%03d", i), Kind: bgtask.KindShell,
			Title: "s", Status: bgtask.StatusSucceeded,
		}))
	}

	// Drop the warm cache so the next read seeds from the DB.
	svc.Output.CleanupAgent("agent-1")
	loaded, err := svc.Output.LoadBackgroundTasks(ctx, "agent-1")
	require.NoError(t, err)

	var gotSubagents int
	for _, r := range loaded {
		if r.Kind == bgtask.KindSubagent {
			gotSubagents++
		}
	}
	assert.Equal(t, subagents, gotSubagents,
		"every subagent row survives, although newer shells fill their own pool")
}

// The seed RECLAIMS the finished rows its window leaves behind. Eviction only
// deletes a row the cache holds, so surplus left outside the window was neither
// shown nor deleted: invisible in the sidebar, and growing without limit.
func TestBgTask_SeedReclaimsFinishedSurplus(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, _, _ := setupTestService(t)
	require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
		ID:            "agent-1",
		WorkingDir:    t.TempDir(),
		AgentProvider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
	}))
	// Push the shell pool past its cap with FINISHED rows, writing straight to
	// the DB so in-memory eviction does not trim them first -- which is exactly
	// the state a soft-cap overflow leaves behind across a restart.
	const overflow = 5
	now := nowMillis()
	for i := 1; i <= bgtask.MaxTasks+overflow; i++ {
		writeBackgroundTaskFixture(t, svc.Queries, db.UpsertAgentBackgroundTaskParams{
			Role: leapmuxv1.BackgroundTaskRole_BACKGROUND_TASK_ROLE_TASK_OUTCOME,

			OwnerAgentID: "agent-1",
			RowKey:       fmt.Sprintf("shell-%03d", i),
			Seq:          int64(i),
			Kind:         leapmuxv1.BackgroundTaskKind(bgtask.KindShell),
			Title:        "s",
			Status:       leapmuxv1.BackgroundTaskStatus(bgtask.StatusSucceeded),
			CreatedAt:    sqltime.NewSQLiteTime(now),
			UpdatedAt:    sqltime.NewSQLiteTime(now),
		})
	}
	before, err := svc.Queries.ListAgentBackgroundTasksNewestFirst(ctx, db.ListAgentBackgroundTasksNewestFirstParams{
		OwnerAgentID: "agent-1", Limit: 1000,
	})
	require.NoError(t, err)
	require.Len(t, before, bgtask.MaxTasks+overflow, "the DB holds the surplus before the seed")

	_, err = svc.Output.LoadBackgroundTasks(ctx, "agent-1")
	require.NoError(t, err)

	after, err := svc.Queries.ListAgentBackgroundTasksNewestFirst(ctx, db.ListAgentBackgroundTasksNewestFirstParams{
		OwnerAgentID: "agent-1", Limit: 1000,
	})
	require.NoError(t, err)
	assert.Len(t, after, bgtask.MaxTasks, "the seed reclaimed the finished surplus")
}

// The reclaim pass and the cap agree on what a linked row is worth. A finished
// subagent row below the seed window is the only index from its child agent id
// back to (owner, row_key), so the pass must step over it -- otherwise a restart
// deletes at boot exactly what eviction was changed to keep.
func TestBgTask_SeedReclaimSparesLinkedRows(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, _, ownerID, listRows := setupBgTaskTestWithService(t)
	// Straight to the DB, so nothing is evicted before the seed runs. Below the
	// window: one finished row that carries a child, one that does not.
	const overflow = 4
	now := nowMillis()
	for i := 1; i <= bgtask.MaxTasks+overflow; i++ {
		childID := ""
		role := leapmuxv1.BackgroundTaskRole_BACKGROUND_TASK_ROLE_TASK_OUTCOME
		if i%2 == 0 {
			childID = fmt.Sprintf("child-%03d", i)
			role = leapmuxv1.BackgroundTaskRole_BACKGROUND_TASK_ROLE_CHILD_TASK
		}
		writeBackgroundTaskFixture(t, svc.Queries, db.UpsertAgentBackgroundTaskParams{
			Role: role,

			OwnerAgentID: ownerID,
			RowKey:       fmt.Sprintf("task-%03d", i),
			Seq:          int64(i),
			Kind:         leapmuxv1.BackgroundTaskKind(bgtask.KindSubagent),
			ChildAgentID: childID,
			Title:        "t",
			Status:       leapmuxv1.BackgroundTaskStatus(bgtask.StatusSucceeded),
			CreatedAt:    sqltime.NewSQLiteTime(now),
			UpdatedAt:    sqltime.NewSQLiteTime(now),
		})
	}
	require.Len(t, listRows(), bgtask.MaxTasks+overflow)

	_, err := svc.Output.LoadBackgroundTasks(ctx, ownerID)
	require.NoError(t, err)

	keys := rowKeySet(listRows())
	// task-001 .. task-004 sit below the window: the even ones are linked.
	assert.Contains(t, keys, "task-002", "a linked row below the window is spared")
	assert.Contains(t, keys, "task-004", "a linked row below the window is spared")
	assert.NotContains(t, keys, "task-001", "an unlinked row below the window is reclaimed")
	assert.NotContains(t, keys, "task-003", "an unlinked row below the window is reclaimed")
	assert.Len(t, keys, bgtask.MaxTasks+overflow/2)

	// The spared rows still answer the reverse lookup that send and interrupt use.
	row, err := svc.Queries.GetAgentBackgroundTaskByChildAgentID(ctx, "child-002")
	require.NoError(t, err)
	assert.Equal(t, "task-002", row.RowKey)
}

// The TABLE outgrows the cap, because a row that carries a child transcript
// survives eviction there. The seed must then keep the NEWEST rows.
//
// An oldest-first LIMIT keeps the finished rows and drops the live subagents,
// so a restart shows a registry of stale completed rows with the running work
// missing -- and derives nextSeq from a truncated maximum, which then collides
// with a surviving seq under UNIQUE (owner_agent_id, seq) and wedges every
// later insert for that owner.
func TestBgTask_SeedKeepsTheNewestRowsPastTheCap(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, sink, ownerID, listRows := setupBgTaskTestWithService(t)

	// Fill the subagent pool with finished linked rows so the table outgrows
	// the cap: finished linked rows are retained in storage after eviction, so
	// the seed's LIMIT genuinely chooses the newest finished rows.
	const overflow = 8
	newest := fmt.Sprintf("agent-%03d", bgtask.MaxTasks+overflow)
	for i := 1; i <= bgtask.MaxTasks+overflow; i++ {
		rowKey := fmt.Sprintf("agent-%03d", i)
		_, err := sink.EnsureChildAgent(agent.ChildAgentSpec{
			RegistryRole: bgtask.RoleChildTask,
			SpawnSpanID:  fmt.Sprintf("span-%03d", i), ProviderChildKey: rowKey, Title: "SCAN"})
		require.NoError(t, err)
		require.NoError(t, sink.CloseBackgroundTask(rowKey, bgtask.StatusSucceeded))
	}
	require.Len(t, listRows(), bgtask.MaxTasks+overflow,
		"the table must actually outgrow the cap, or this test proves nothing")
	require.Len(t, displayedRowKeys(t, svc, ownerID), bgtask.MaxTasks,
		"the display list holds the cap for finished rows")

	// Drop the warm cache so the next read seeds from the DB.
	svc.Output.CleanupAgent("agent-1")
	loaded, err := svc.Output.LoadBackgroundTasks(ctx, "agent-1")
	require.NoError(t, err)
	require.Len(t, loaded, bgtask.MaxTasks)

	keys := make([]string, len(loaded))
	for i, r := range loaded {
		keys[i] = r.RowKey
	}
	assert.Equal(t, newest, keys[len(keys)-1], "the newest row survives the seed")
	assert.NotContains(t, keys, "agent-001", "the oldest row is the one dropped")
	assert.True(t, slices.IsSorted(keys), "the seed restores ascending seq order")

	// nextSeq must clear every surviving seq, including the rows the seed did
	// not load. A collision here fails the UNIQUE (owner_agent_id, seq) index
	// and wedges the registry for this owner permanently.
	require.NoError(t, sink.UpsertBackgroundTask(bgtask.Upsert{
		RowKey: "agent-after-reseed", Kind: bgtask.KindSubagent,
		Title: "post-restart", Status: bgtask.StatusRunning,
	}))
}

// --- Writes against a row that outlived the display cap ---
//
// The cap made the cache a PARTIAL view of the table, so every applier that
// reads `indexOf` and treats a miss as "no such row" now has a second answer to
// give: the row is retained, it is just not displayed. These three lock that
// down, one per applier.

// storedRow reads one persisted row by key, failing the test when it is absent.
// The DISPLAY list cannot answer for a retained row, which is the point of every
// test that uses this.
func storedRow(t *testing.T, svc *Service, ownerID, rowKey string) db.AgentBackgroundTask {
	t.Helper()
	row, err := svc.Queries.GetAgentBackgroundTaskByRowKey(context.Background(),
		db.GetAgentBackgroundTaskByRowKeyParams{OwnerAgentID: ownerID, RowKey: rowKey})
	require.NoError(t, err, "no persisted row %q", rowKey)
	return row
}

// A final status absorbs a non-final one wherever the row lives. A resumed session
// re-announces every task it once ran with a Running upsert, and the guard that
// drops it sits on the cached branch -- so a retained row took the replay as an
// INSERT, and the subagent's finished row came back Running with nothing left to
// close it.
func TestBgTask_ReplayedRunningUpsertCannotResurrectARetainedRow(t *testing.T) {
	t.Parallel()

	svc, sink, ownerID, _ := setupBgTaskTestWithService(t)
	require.NoError(t, sink.UpsertBackgroundTask(bgtask.Upsert{
		Role: bgtask.RoleChildTask,

		RowKey: "task-1", Kind: bgtask.KindSubagent, Title: "SCAN",
		ChildAgentID: "child-1", Status: bgtask.StatusRunning,
	}))
	require.NoError(t, sink.CloseBackgroundTask("task-1", bgtask.StatusSucceeded))
	fillSubagentDisplayCap(t, sink, bgtask.MaxTasks)
	require.NotContains(t, displayedRowKeys(t, svc, ownerID), "task-1",
		"the row leaves the display list")
	endedAt := storedRow(t, svc, ownerID, "task-1").EndedAt

	require.NoError(t, sink.UpsertBackgroundTask(bgtask.Upsert{
		Role: bgtask.RoleChildTask,

		RowKey: "task-1", Kind: bgtask.KindSubagent, Title: "SCAN",
		ChildAgentID: "child-1", Status: bgtask.StatusRunning,
	}))

	row := storedRow(t, svc, ownerID, "task-1")
	assert.Equal(t, leapmuxv1.BackgroundTaskStatus(bgtask.StatusSucceeded), row.Status, "the replay must not resurrect the row")
	assert.Equal(t, endedAt, row.EndedAt, "ended_at survives the replay")
}

// A final status update for a retained finished row lands on it cleanly.
func TestBgTask_StatusUpdateReachesARetainedRow(t *testing.T) {
	t.Parallel()

	svc, sink, ownerID, _ := setupBgTaskTestWithService(t)
	_, err := sink.EnsureChildAgent(agent.ChildAgentSpec{
		RegistryRole: bgtask.RoleChildTask,
		SpawnSpanID:  "span-1", ProviderChildKey: "task-1", Title: "SCAN"})
	require.NoError(t, err)
	require.NoError(t, sink.CloseBackgroundTask("task-1", bgtask.StatusSucceeded))
	fillSubagentDisplayCap(t, sink, bgtask.MaxTasks)
	require.NotContains(t, displayedRowKeys(t, svc, ownerID), "task-1",
		"the finished linked row leaves the display list")

	require.NoError(t, sink.UpdateBackgroundTaskStatus("task-1", bgtask.StatusFailed, "late failure detail"))

	row := storedRow(t, svc, ownerID, "task-1")
	assert.Equal(t, leapmuxv1.BackgroundTaskStatus(bgtask.StatusFailed), row.Status)
	assert.NotContains(t, displayedRowKeys(t, svc, ownerID), "task-1",
		"the finished retained row stays outside the display list when active rows fill the cap")
	assert.Empty(t, svc.Output.bgTaskEphemeral(ownerID).activeFormOf("task-1"),
		"ephemeral active_form is capped by the display window")
}

// Active rows stay displayed past MaxTasks and closing one records its outcome
// without changing its transcript while trimming the pool back to MaxTasks.
func TestBgTask_CloseReachesARetainedRowAndEndsItsTranscript(t *testing.T) {
	t.Parallel()

	svc, sink, ownerID, _ := setupBgTaskTestWithService(t)
	childID, err := sink.EnsureChildAgent(agent.ChildAgentSpec{
		RegistryRole: bgtask.RoleChildTask,
		SpawnSpanID:  "span-1", ProviderChildKey: "task-1", Title: "SCAN"})
	require.NoError(t, err)
	fillSubagentDisplayCap(t, sink, bgtask.MaxTasks)
	require.Contains(t, displayedRowKeys(t, svc, ownerID), "task-1",
		"an active row is never evicted from the display list")

	require.NoError(t, sink.CloseBackgroundTask("task-1", bgtask.StatusSucceeded))

	row := storedRow(t, svc, ownerID, "task-1")
	assert.Equal(t, leapmuxv1.BackgroundTaskStatus(bgtask.StatusSucceeded), row.Status)
	assert.True(t, row.EndedAt.Valid, "the close stamps ended_at")
	assert.Len(t, displayedRowKeys(t, svc, ownerID), bgtask.MaxTasks, "closing trims the over-cap pool back to MaxTasks")

	msgs := transcriptMessages(t, svc, childID)
	require.Empty(t, msgs, "registry completion leaves the child transcript unchanged")
}

// The revive is the applier the whole change exists for: a Claude SendMessage
// restarts a subagent whose row left the display list long ago. Dropping it left
// the row finished while the subagent ran again, so the sidebar and the tab chip
// read "completed" for the whole second run.
func TestBgTask_ReviveReachesARetainedRow(t *testing.T) {
	t.Parallel()

	svc, sink, ownerID, _ := setupBgTaskTestWithService(t)
	_, err := sink.EnsureChildAgent(agent.ChildAgentSpec{
		RegistryRole: bgtask.RoleChildTask,
		SpawnSpanID:  "span-1", ProviderChildKey: "task-1", Title: "SCAN"})
	require.NoError(t, err)
	require.NoError(t, sink.CloseBackgroundTask("task-1", bgtask.StatusSucceeded))
	fillSubagentDisplayCap(t, sink, bgtask.MaxTasks)
	require.NotContains(t, displayedRowKeys(t, svc, ownerID), "task-1",
		"the row leaves the display list")

	require.NoError(t, sink.ReviveBackgroundTask("task-1"))

	row := storedRow(t, svc, ownerID, "task-1")
	assert.Equal(t, leapmuxv1.BackgroundTaskStatus(bgtask.StatusRunning), row.Status, "the subagent runs again")
	assert.False(t, row.EndedAt.Valid, "the revive clears ended_at")
}

// Re-admission is what makes a mutation reach a retained finished row, and when
// the pool holds finished rows it evicts the oldest finished filler so the pool
// stays at its cap. The row comes back at the END, because a row a mutation
// just touched is the newest activity the registry has.
func TestBgTask_ReAdmittingARetainedRowHoldsTheDisplayCap(t *testing.T) {
	t.Parallel()

	svc, sink, ownerID, _ := setupBgTaskTestWithService(t)
	_, err := sink.EnsureChildAgent(agent.ChildAgentSpec{
		RegistryRole: bgtask.RoleChildTask,
		SpawnSpanID:  "span-1", ProviderChildKey: "task-1", Title: "SCAN"})
	require.NoError(t, err)
	require.NoError(t, sink.CloseBackgroundTask("task-1", bgtask.StatusSucceeded))
	for i := 0; i < bgtask.MaxTasks; i++ {
		require.NoError(t, sink.UpsertBackgroundTask(bgtask.Upsert{
			RowKey: fmt.Sprintf("filler-%d", i), Kind: bgtask.KindSubagent,
			Title: fmt.Sprintf("filler %d", i), Status: bgtask.StatusSucceeded,
		}))
	}
	require.NotContains(t, displayedRowKeys(t, svc, ownerID), "task-1")

	require.NoError(t, sink.ReviveBackgroundTask("task-1"))

	displayed := displayedRowKeys(t, svc, ownerID)
	assert.Len(t, displayed, bgtask.MaxTasks, "the cap holds across a re-admission when finished rows exist")
	require.NotEmpty(t, displayed)
	assert.Equal(t, "task-1", displayed[len(displayed)-1],
		"the touched row is the newest entry in the list")
	assert.NotContains(t, displayed, "filler-0", "the oldest finished entry left to make room")
}

// A registry with no retention (agent_todos) must not gain a store fallback:
// its cap IS a storage bound, and a key it does not hold identifies nothing.
// The bgtask registry proves the other half, so this pins the nil branch of
// findRowLocked that every todo mutation takes.
func TestTodos_AnAbsentRowStaysAMissWithNoRetention(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, _, _ := setupTestService(t)
	cache := svc.Output.todoCache("agent-1")
	cache.Mu.Lock()
	defer cache.Mu.Unlock()
	require.Nil(t, cache.ops.retention, "agent_todos retains nothing past its cap")

	_, idx, found, err := cache.on(svc.Output.queries, "agent-1").findRowLocked(ctx, 999)
	require.NoError(t, err)
	assert.False(t, found, "no store fallback runs for a registry without retention")
	assert.Equal(t, -1, idx, "an absent row has no display index")
}

// A mutation that turns out to be a NO-OP must leave the display list exactly
// as it found it. Re-admitting a retained row first, and only then discovering
// the write changes nothing, evicted a displayed row to make space for a write
// that never happened -- and reported changed=false, so no broadcast told the
// client its list had moved. A resumed session replays one of these per past
// subagent, so the whole sidebar rotated behind the client's back.
func TestBgTask_ANoOpMutationOnARetainedRowLeavesTheDisplayListAlone(t *testing.T) {
	t.Parallel()

	svc, sink, ownerID, _ := setupBgTaskTestWithService(t)
	_, err := sink.EnsureChildAgent(agent.ChildAgentSpec{
		RegistryRole: bgtask.RoleChildTask,
		SpawnSpanID:  "span-1", ProviderChildKey: "task-1", Title: "SCAN"})
	require.NoError(t, err)
	require.NoError(t, sink.CloseBackgroundTask("task-1", bgtask.StatusSucceeded))
	fillSubagentDisplayCap(t, sink, bgtask.MaxTasks)
	before := displayedRowKeys(t, svc, ownerID)
	require.NotContains(t, before, "task-1", "the row leaves the display list")

	// Absorbed by the final-status guard: the row is completed, so a running
	// update writes nothing.
	require.NoError(t, sink.UpdateBackgroundTaskStatus("task-1", bgtask.StatusRunning, "running Bash"))
	// Absorbed by the already-final guard.
	require.NoError(t, sink.CloseBackgroundTask("task-1", bgtask.StatusSucceeded))

	assert.Equal(t, before, displayedRowKeys(t, svc, ownerID),
		"a write that never happens evicts nothing and re-admits nothing")
}

// The eviction a no-op mutation used to trigger did not merely hide a row: an
// UNLINKED row that retention does not keep was DELETED from the table, so a
// duplicate progress event on one retained row destroyed an unrelated shell row.
func TestBgTask_ANoOpMutationOnARetainedRowDeletesNothing(t *testing.T) {
	t.Parallel()

	svc, sink, ownerID, listRows := setupBgTaskTestWithService(t)
	// task-1 is the OLDEST finished row, so the fill evicts it first and it ends
	// up retained-but-not-displayed. unlinked-1 is the NEXT finished row and
	// carries no child, so retention does not keep it -- it is what an eviction
	// on the re-admit path would delete from the table.
	_, err := sink.EnsureChildAgent(agent.ChildAgentSpec{
		RegistryRole: bgtask.RoleChildTask,
		SpawnSpanID:  "span-1", ProviderChildKey: "task-1", Title: "SCAN"})
	require.NoError(t, err)
	require.NoError(t, sink.CloseBackgroundTask("task-1", bgtask.StatusSucceeded))
	require.NoError(t, sink.UpsertBackgroundTask(bgtask.Upsert{
		RowKey: "unlinked-1", Kind: bgtask.KindSubagent, Title: "no transcript",
		Status: bgtask.StatusSucceeded,
	}))
	// One row over the cap, so exactly one eviction runs and it takes task-1.
	fillSubagentDisplayCap(t, sink, bgtask.MaxTasks-1)
	require.NotContains(t, displayedRowKeys(t, svc, ownerID), "task-1")
	require.Contains(t, displayedRowKeys(t, svc, ownerID), "unlinked-1",
		"the victim is still displayed, so eviction can reach it")
	before := len(listRows())

	require.NoError(t, sink.UpdateBackgroundTaskStatus("task-1", bgtask.StatusRunning, "running Bash"))

	assert.Len(t, listRows(), before, "no persisted row is deleted for a no-op")
	assert.Equal(t, leapmuxv1.BackgroundTaskStatus(bgtask.StatusSucceeded), storedRow(t, svc, ownerID, "unlinked-1").Status,
		"the unlinked row an eviction would have destroyed is still there")
	assert.Equal(t, leapmuxv1.BackgroundTaskStatus(bgtask.StatusSucceeded), storedRow(t, svc, ownerID, "task-1").Status,
		"the absorbing guard still holds")
}

// A revive whose UPDATE matches nothing re-reads the row rather than guessing.
// The zero count answers "already active" AND "no such row", and the branch that
// assumed the first left a cache row with no table row behind it -- a subagent
// chip spinning for good. It also adopts every field, not the two a hand-written
// repair remembered: active_form and description describe the run that ENDED.
func TestBgTask_AReviveThatMatchesNothingAdoptsTheStoredRow(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, sink, ownerID, _ := setupBgTaskTestWithService(t)
	require.NoError(t, sink.UpsertBackgroundTask(bgtask.Upsert{
		RowKey: "task-1", Kind: bgtask.KindSubagent, Title: "SCAN",
		Status: bgtask.StatusSucceeded, Description: "/tmp/out.md", ActiveForm: "writing the report",
	}))
	// The cache says finished; the ROW is active. Only the DB moves, so the
	// revive's UPDATE (which filters on a final status) matches nothing.
	_, err := svc.Queries.ReviveAgentBackgroundTask(ctx, db.ReviveAgentBackgroundTaskParams{
		Status:         leapmuxv1.BackgroundTaskStatus(bgtask.StatusRunning),
		MinFinalStatus: leapmuxv1.BackgroundTaskStatus(bgtask.MinFinalStatus),
		UpdatedAt:      sqltime.NewSQLiteTime(nowMillis()),
		OwnerAgentID:   ownerID,
		RowKey:         "task-1",
	})
	require.NoError(t, err)

	require.NoError(t, sink.ReviveBackgroundTask("task-1"))

	items, err := svc.Output.LoadBackgroundTasks(ctx, ownerID)
	require.NoError(t, err)
	idx := slices.IndexFunc(items, func(i bgtask.Item) bool { return i.RowKey == "task-1" })
	require.GreaterOrEqual(t, idx, 0)
	assert.Equal(t, bgtask.StatusRunning, items[idx].Status, "the cache adopts the row's status")
	assert.Empty(t, items[idx].Description, "and the row's cleared description, not the finished run's")
	assert.Empty(t, items[idx].ActiveForm, "and the row's cleared activity text")
}

// The same branch for a row that is GONE. Reporting the drop and the snapshot in
// one composite literal built the payload before the drop ran, so the broadcast
// still carried the dead row and no later mutation corrected it.
func TestBgTask_AReviveOfADeletedRowBroadcastsWithoutIt(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, sink, ownerID, _ := setupBgTaskTestWithService(t)
	require.NoError(t, sink.UpsertBackgroundTask(bgtask.Upsert{
		RowKey: "task-1", Kind: bgtask.KindSubagent, Title: "SCAN", Status: bgtask.StatusSucceeded,
	}))
	require.Contains(t, displayedRowKeys(t, svc, ownerID), "task-1")
	// Delete the row under the cache, the way a cascade or a racing delete does.
	_, err := svc.Queries.DeleteAgentBackgroundTaskByRowKey(ctx, db.DeleteAgentBackgroundTaskByRowKeyParams{
		OwnerAgentID: ownerID, RowKey: "task-1",
	})
	require.NoError(t, err)

	require.NoError(t, sink.ReviveBackgroundTask("task-1"))

	assert.NotContains(t, displayedRowKeys(t, svc, ownerID), "task-1",
		"a row the table no longer holds leaves the display list too")
}

// A retained row that is not DISPLAYED has no cached copy to disagree with the
// store, so the zero-count repair has nothing to adopt -- and admitting it would
// evict a displayed row, and delete an unlinked one, for a write that never
// happens.
func TestBgTask_AReviveThatMatchesNothingSparesTheDisplayListForARetainedRow(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, sink, ownerID, listRows := setupBgTaskTestWithService(t)
	_, err := sink.EnsureChildAgent(agent.ChildAgentSpec{
		RegistryRole: bgtask.RoleChildTask,
		SpawnSpanID:  "span-1", ProviderChildKey: "task-1", Title: "SCAN"})
	require.NoError(t, err)
	require.NoError(t, sink.CloseBackgroundTask("task-1", bgtask.StatusSucceeded))
	fillSubagentDisplayCap(t, sink, bgtask.MaxTasks)
	before := displayedRowKeys(t, svc, ownerID)
	require.NotContains(t, before, "task-1", "the finished linked row leaves the display list")
	// Flip the retained row back to Running directly in SQLite so the revive's
	// UPDATE (which filters on a final status) matches nothing.
	_, err = svc.Queries.ReviveAgentBackgroundTask(ctx, db.ReviveAgentBackgroundTaskParams{
		Status:         leapmuxv1.BackgroundTaskStatus(bgtask.StatusRunning),
		MinFinalStatus: leapmuxv1.BackgroundTaskStatus(bgtask.MinFinalStatus),
		UpdatedAt:      sqltime.NewSQLiteTime(nowMillis()),
		OwnerAgentID:   ownerID,
		RowKey:         "task-1",
	})
	require.NoError(t, err)
	beforeRows := len(listRows())

	require.NoError(t, sink.ReviveBackgroundTask("task-1"))

	assert.Equal(t, before, displayedRowKeys(t, svc, ownerID), "the display list is untouched")
	assert.Len(t, listRows(), beforeRows, "and no persisted row is deleted")
}

// EnsureChildAgent asks "does a row for this key already carry a transcript",
// and a row that carries one outlives the display cap. Reading the display list
// alone answered "no" for every linked row past it, so the call fell through to
// the spawn-span lookup, missed there too, and CREATED a second transcript --
// then re-pointed the durable row at the orphan, leaving the first run's whole
// transcript unreachable. Codex reaches this on every re-registration, because a
// collab call that re-opens a closed thread supplies a NEW spawn span.
func TestBgTask_EnsureChildAgentFindsTheTranscriptOfARetainedRow(t *testing.T) {
	t.Parallel()

	svc, sink, ownerID, _ := setupBgTaskTestWithService(t)
	firstChild, err := sink.EnsureChildAgent(agent.ChildAgentSpec{
		RegistryRole: bgtask.RoleChildTask,
		SpawnSpanID:  "span-1", ProviderChildKey: "thread-1", Title: "collab child"})
	require.NoError(t, err)
	require.NoError(t, sink.CloseBackgroundTask("thread-1", bgtask.StatusSucceeded))
	fillSubagentDisplayCap(t, sink, bgtask.MaxTasks)
	require.NotContains(t, displayedRowKeys(t, svc, ownerID), "thread-1",
		"the row leaves the display list")

	// The re-registration: a DIFFERENT spawn span for the same provider key.
	againChild, err := sink.EnsureChildAgent(agent.ChildAgentSpec{
		RegistryRole: bgtask.RoleChildTask,
		SpawnSpanID:  "span-2", ProviderChildKey: "thread-1", Title: "collab child"})
	require.NoError(t, err)

	assert.Equal(t, firstChild, againChild, "the row's transcript is the one that answers")
	assert.Equal(t, firstChild, storedRow(t, svc, ownerID, "thread-1").ChildAgentID,
		"and the durable row still points at it")
}

// A re-admitted row takes a fresh seq, because the display list's slice order
// and the stored seq are ONE ordering key. Moving only the slice left the two
// disagreeing: a subagent a revive had just reopened sat at the end of the
// sidebar for the life of the process, then fell outside the next cold seed's
// window (the newest rows by seq) and vanished on the worker restart -- while
// 64 older finished rows stayed on screen.
func TestBgTask_AReAdmittedRowSurvivesTheNextColdSeed(t *testing.T) {
	t.Parallel()

	svc, sink, ownerID, _ := setupBgTaskTestWithService(t)
	_, err := sink.EnsureChildAgent(agent.ChildAgentSpec{
		RegistryRole: bgtask.RoleChildTask,
		SpawnSpanID:  "span-1", ProviderChildKey: "task-1", Title: "SCAN"})
	require.NoError(t, err)
	require.NoError(t, sink.CloseBackgroundTask("task-1", bgtask.StatusSucceeded))
	fillSubagentDisplayCap(t, sink, bgtask.MaxTasks)
	require.NotContains(t, displayedRowKeys(t, svc, ownerID), "task-1",
		"the row leaves the display list")

	require.NoError(t, sink.ReviveBackgroundTask("task-1"))
	require.Contains(t, displayedRowKeys(t, svc, ownerID), "task-1",
		"the revive re-admits the row to this process's list")

	// Drop the cache, the way a worker restart does, and seed again from the DB.
	svc.Output.bgtasks.Delete(ownerID)

	assert.Contains(t, displayedRowKeys(t, svc, ownerID), "task-1",
		"the re-admitted row is inside the seed window the next process reads")
}

func TestBgTask_ActiveUpsertsKeepTheirEndStampNull(t *testing.T) {
	t.Parallel()
	sink, _, rows := setupBgTaskTest(t)
	for _, status := range []bgtask.Status{bgtask.StatusPending, bgtask.StatusRunning, bgtask.StatusPaused} {
		require.NoError(t, sink.UpsertBackgroundTask(bgtask.Upsert{RowKey: "open-task", Kind: bgtask.KindWorkflow, Title: "Open workflow", Status: status}))
		stored := rows()
		require.Len(t, stored, 1)
		assert.False(t, stored[0].EndedAt.Valid, "every open state leaves its nullable end stamp empty")
	}
}

func TestBgTask_ColdSeedWithCapFullOfActiveRowsReclaimsUnlinkedFinishedRows(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	svc, _, ownerID, listRows := setupBgTaskTestWithService(t)
	now := sqltime.NewSQLiteTime(nowMillis())

	// Seed 3 unlinked finished rows plus MaxTasks+2 active rows directly in SQLite
	// so cold seeding fills the window with active rows alone and reclaims the
	// unlinked finished surplus via cutoff=math.MaxInt64.
	var seq int64 = 1
	for i := range 3 {
		writeBackgroundTaskFixture(t, svc.Queries, db.UpsertAgentBackgroundTaskParams{
			OwnerAgentID: ownerID,
			RowKey:       fmt.Sprintf("finished-%d", i),
			Seq:          seq,
			Role:         leapmuxv1.BackgroundTaskRole(bgtask.RoleTaskOutcome),
			Kind:         leapmuxv1.BackgroundTaskKind(bgtask.KindShell),
			Title:        fmt.Sprintf("finished %d", i),
			Status:       leapmuxv1.BackgroundTaskStatus(bgtask.StatusSucceeded),
			CreatedAt:    now,
			UpdatedAt:    now,
			EndedAt:      sqltime.SQLiteNullTimeOf(now.Time),
		})
		seq++
	}
	for i := range bgtask.MaxTasks + 2 {
		writeBackgroundTaskFixture(t, svc.Queries, db.UpsertAgentBackgroundTaskParams{
			OwnerAgentID: ownerID,
			RowKey:       fmt.Sprintf("active-%02d", i),
			Seq:          seq,
			Role:         leapmuxv1.BackgroundTaskRole(bgtask.RoleTaskOutcome),
			Kind:         leapmuxv1.BackgroundTaskKind(bgtask.KindShell),
			Title:        fmt.Sprintf("active %d", i),
			Status:       leapmuxv1.BackgroundTaskStatus(bgtask.StatusRunning),
			CreatedAt:    now,
			UpdatedAt:    now,
		})
		seq++
	}

	svc.Output.bgtasks.Delete(ownerID)
	loaded, err := svc.Output.LoadBackgroundTasks(ctx, ownerID)
	require.NoError(t, err)
	assert.Len(t, loaded, bgtask.MaxTasks+2, "cold seed preserves every active row past MaxTasks")
	for _, item := range loaded {
		assert.False(t, item.Status.IsFinished(), "finished rows are excluded when active rows fill the cap")
	}

	remaining := rowKeySet(listRows())
	assert.Len(t, remaining, bgtask.MaxTasks+2, "unlinked finished surplus is reclaimed on cold seed")
	for i := range 3 {
		assert.NotContains(t, remaining, fmt.Sprintf("finished-%d", i))
	}
}

func TestBgTask_NotifyBackgroundWorkChangedFiresOnlyOnWorkOrLinkageChanges(t *testing.T) {
	t.Parallel()

	svc, sink, ownerID, _ := setupBgTaskTestWithService(t)
	notifications := 0
	svc.Output.SetBackgroundWorkFunc(func(rootAgentID string) {
		if rootAgentID == ownerID {
			notifications++
		}
	})

	// New Running row notifies.
	require.NoError(t, sink.UpsertBackgroundTask(bgtask.Upsert{
		RowKey: "task-1", Kind: bgtask.KindSubagent, Title: "worker", Status: bgtask.StatusRunning,
	}))
	assert.Equal(t, 1, notifications, "new running row must notify")

	// ActiveForm-only progress ticks must not notify.
	require.NoError(t, sink.UpdateBackgroundTaskStatus("task-1", bgtask.StatusRunning, "reading files"))
	require.NoError(t, sink.UpdateBackgroundTaskStatus("task-1", bgtask.StatusRunning, "running tests"))
	assert.Equal(t, 1, notifications, "ActiveForm-only updates must not notify")

	// Description-only update must not notify.
	require.NoError(t, sink.UpdateBackgroundTaskDescription("task-1", "output path"))
	assert.Equal(t, 1, notifications, "description-only update must not notify")

	// Pure row-key rename must not notify.
	require.NoError(t, sink.RenameBackgroundTask("task-1", "task-1-renamed"))
	assert.Equal(t, 1, notifications, "pure row-key rename must not notify")

	// Closing a running row (Running -> Succeeded) must notify.
	require.NoError(t, sink.CloseBackgroundTask("task-1-renamed", bgtask.StatusSucceeded))
	assert.Equal(t, 2, notifications, "Running -> Succeeded close must notify")

	// Reviving a finished row (Succeeded -> Running) must notify.
	require.NoError(t, sink.ReviveBackgroundTask("task-1-renamed"))
	assert.Equal(t, 3, notifications, "Succeeded -> revived Running must notify")

	// Final status transition via UpdateBackgroundTaskStatus (Running -> Succeeded) must notify.
	require.NoError(t, sink.UpdateBackgroundTaskStatus("task-1-renamed", bgtask.StatusSucceeded, ""))
	assert.Equal(t, 4, notifications, "Running -> Succeeded status update must notify")

	// Linking a new running child agent must notify.
	_, err := sink.EnsureChildAgent(agent.ChildAgentSpec{
		RegistryRole:     bgtask.RoleChildTask,
		ProviderChildKey: "child-link",
		Title:            "child worker",
	})
	require.NoError(t, err)
	assert.Equal(t, 5, notifications, "EnsureChildAgent creating a linked running row must notify")
}

func TestBgTask_ActiveFormOnlyTickSkipsSQLiteWrite(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		tick func(sink agent.ProviderServices) error
	}{
		{
			name: "UpdateBackgroundTaskStatus",
			tick: func(sink agent.ProviderServices) error {
				return sink.UpdateBackgroundTaskStatus("task-1", bgtask.StatusRunning, "running tests")
			},
		},
		{
			name: "UpsertBackgroundTask",
			tick: func(sink agent.ProviderServices) error {
				return sink.UpsertBackgroundTask(bgtask.Upsert{
					RowKey:     "task-1",
					Kind:       bgtask.KindSubagent,
					Title:      "worker",
					Status:     bgtask.StatusRunning,
					ActiveForm: "running tests",
				})
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			svc, sink, ownerID, _ := setupBgTaskTestWithService(t)
			require.NoError(t, sink.UpsertBackgroundTask(bgtask.Upsert{
				RowKey:     "task-1",
				Kind:       bgtask.KindSubagent,
				Title:      "worker",
				Status:     bgtask.StatusRunning,
				ActiveForm: "starting",
			}))
			var sawBroadcast bool
			writer := &turnAdmissionWatchingWriter{
				testResponseWriter: &testResponseWriter{channelID: "active-form-watcher"},
				onEvent: func(event *leapmuxv1.AgentEvent) {
					changed := event.GetBackgroundTasksChanged()
					if changed == nil {
						return
					}
					for _, task := range changed.GetTasks() {
						if task.GetId() == "task-1" && task.GetActiveForm() == "running tests" {
							sawBroadcast = true
						}
					}
				},
			}
			registerAgentWatch(svc, writer.channelID, ownerID, writer)

			_, err := svc.DB.ExecContext(t.Context(), `
				CREATE TRIGGER forbid_bgtask_update
				BEFORE UPDATE ON agent_background_tasks
				BEGIN
					SELECT RAISE(ABORT, 'unexpected update');
				END`)
			require.NoError(t, err)

			require.NoError(t, tc.tick(sink))

			items, err := svc.Output.LoadBackgroundTasks(t.Context(), ownerID)
			require.NoError(t, err)
			require.Len(t, items, 1)
			assert.Equal(t, "running tests", items[0].ActiveForm)
			assert.True(t, sawBroadcast, "ActiveForm-only tick must broadcast BackgroundTasksChanged with new ActiveForm")
		})
	}
}

func TestBgTask_DisplayEvictionDropsActiveFormButPreservesRowGenFencing(t *testing.T) {
	t.Parallel()
	const ownerID = "display-eviction-fencing"
	svc, sink1 := setupRootSink(t, ownerID)
	sink2 := newTestRootOutputSink(t, svc.Output, ownerID, leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE)
	gen2 := requireRootOutputSink(t, svc.Output, ownerID).outputGeneration

	_, err := sink2.EnsureChildAgent(agent.ChildAgentSpec{
		RegistryRole:     bgtask.RoleChildTask,
		SpawnSpanID:      "span-old",
		ProviderChildKey: "old",
		Title:            "Old child",
	})
	require.NoError(t, err)
	require.NoError(t, sink2.UpdateBackgroundTaskStatus("old", bgtask.StatusRunning, "working"))
	require.NoError(t, sink2.CloseBackgroundTask("old", bgtask.StatusSucceeded))
	require.Equal(t, "working", svc.Output.bgTaskEphemeral(ownerID).activeFormOf("old"))

	// Fill the display cap to evict "old" from display while retaining its child-linked row in SQLite.
	fillSubagentDisplayCap(t, sink2, bgtask.MaxTasks)
	require.NotContains(t, displayedRowKeys(t, svc, ownerID), "old")

	meta := svc.Output.bgTaskEphemeral(ownerID)
	assert.Empty(t, meta.activeFormOf("old"), "display eviction must drop activeForm")
	assert.Equal(t, gen2, meta.rowGeneration("old"), "display eviction must preserve rowGen fencing")

	// Stale write from sink1 (G1 < G2) on the evicted retained row must be fenced.
	before := storedRow(t, svc, ownerID, "old")
	require.NoError(t, sink1.UpdateBackgroundTaskStatus("old", bgtask.StatusFailed, "stale failure"))
	assert.Equal(t, before, storedRow(t, svc, ownerID, "old"))
	assert.Empty(t, meta.activeFormOf("old"))
}

func TestBgTask_UpsertActiveFormOnFinishedRowWithNullEndedAtStampsEndedAt(t *testing.T) {
	t.Parallel()
	const ownerID = "finished-null-ended-at"
	svc, sink := setupRootSink(t, ownerID)
	ctx := t.Context()

	// Seed a finished row whose ended_at is NULL in SQLite, then warm the display cache.
	writeBackgroundTaskFixture(t, svc.Queries, db.UpsertAgentBackgroundTaskParams{
		OwnerAgentID:  ownerID,
		ParentAgentID: ownerID,
		RowKey:        "done-null",
		Seq:           1,
		Kind:          leapmuxv1.BackgroundTaskKind(bgtask.KindSubagent),
		Role:          leapmuxv1.BackgroundTaskRole(bgtask.RoleTaskOutcome),
		Title:         "Done task",
		Status:        leapmuxv1.BackgroundTaskStatus(bgtask.StatusSucceeded),
	})
	loaded, err := svc.Output.LoadBackgroundTasks(ctx, ownerID)
	require.NoError(t, err)
	require.Len(t, loaded, 1)
	require.True(t, loaded[0].EndedAt.IsZero())

	// An upsert that supplies only a new ActiveForm on an already-displayed finished row
	// whose ended_at is NULL must still stamp ended_at in SQLite and in the display cache.
	require.NoError(t, sink.UpsertBackgroundTask(bgtask.Upsert{
		RowKey:     "done-null",
		Kind:       bgtask.KindSubagent,
		Status:     bgtask.StatusSucceeded,
		ActiveForm: "finalizing",
	}))

	row := storedRow(t, svc, ownerID, "done-null")
	assert.True(t, row.EndedAt.Valid, "finished row with NULL ended_at must be stamped in SQLite")
	items, err := svc.Output.LoadBackgroundTasks(ctx, ownerID)
	require.NoError(t, err)
	require.Len(t, items, 1)
	assert.False(t, items[0].EndedAt.IsZero(), "display cache must reflect stamped EndedAt")
	assert.Equal(t, "finalizing", items[0].ActiveForm)
}

func TestBgTaskEphemeral_UndoRollbackAndCommit(t *testing.T) {
	t.Parallel()

	newMeta := func() *bgTaskEphemeral {
		return &bgTaskEphemeral{
			rowGen:     make(map[string]int64),
			activeForm: make(map[string]string),
		}
	}

	t.Run("multiple writes, new key, deleteKey, and deleteActiveForm roll back cleanly", func(t *testing.T) {
		t.Parallel()
		meta := newMeta()
		meta.setRowGen("k1", 1)
		meta.setActiveForm("k1", "initial-1")
		meta.setRowGen("k2", 2)
		meta.setActiveForm("k2", "initial-2")
		meta.setRowGen("k3", 3)
		meta.setActiveForm("k3", "initial-3")

		meta.beginUndo()
		meta.setRowGen("k1", 5)
		meta.setActiveForm("k1", "mid-1")
		meta.setRowGen("k1", 9)
		meta.setActiveForm("k1", "final-1")

		meta.setRowGen("new-key", 10)
		meta.setActiveForm("new-key", "brand-new")

		meta.deleteKey("k2")
		meta.deleteActiveForm("k3")

		meta.rollbackUndo()

		assert.Equal(t, int64(1), meta.rowGeneration("k1"))
		assert.Equal(t, "initial-1", meta.activeFormOf("k1"))
		assert.Zero(t, meta.rowGeneration("new-key"))
		assert.Empty(t, meta.activeFormOf("new-key"))
		_, hasNewGen := meta.rowGen["new-key"]
		_, hasNewForm := meta.activeForm["new-key"]
		assert.False(t, hasNewGen)
		assert.False(t, hasNewForm)

		assert.Equal(t, int64(2), meta.rowGeneration("k2"))
		assert.Equal(t, "initial-2", meta.activeFormOf("k2"))
		assert.Equal(t, int64(3), meta.rowGeneration("k3"))
		assert.Equal(t, "initial-3", meta.activeFormOf("k3"))
	})

	t.Run("renameKey restores both oldKey and pre-existing newKey on rollback", func(t *testing.T) {
		t.Parallel()
		meta := newMeta()
		meta.setRowGen("old-key", 4)
		meta.setActiveForm("old-key", "old-form")
		meta.setRowGen("new-key", 5)
		meta.setActiveForm("new-key", "existing-new-form")

		meta.beginUndo()
		meta.renameKey("old-key", "new-key", 9)
		assert.Zero(t, meta.rowGeneration("old-key"))
		assert.Empty(t, meta.activeFormOf("old-key"))
		assert.Equal(t, int64(9), meta.rowGeneration("new-key"))
		assert.Equal(t, "old-form", meta.activeFormOf("new-key"))

		meta.rollbackUndo()
		assert.Equal(t, int64(4), meta.rowGeneration("old-key"))
		assert.Equal(t, "old-form", meta.activeFormOf("old-key"))
		assert.Equal(t, int64(5), meta.rowGeneration("new-key"))
		assert.Equal(t, "existing-new-form", meta.activeFormOf("new-key"))
	})

	t.Run("commitUndo retains values and disables recording for later mutations", func(t *testing.T) {
		t.Parallel()
		meta := newMeta()
		meta.setRowGen("k1", 1)
		meta.setActiveForm("k1", "before")

		meta.beginUndo()
		meta.setRowGen("k1", 7)
		meta.setActiveForm("k1", "committed")
		meta.commitUndo()

		// Mutations after commitUndo are not recorded, so a later rollbackUndo is a no-op.
		meta.setRowGen("k1", 8)
		meta.setActiveForm("k1", "after-commit")
		meta.rollbackUndo()

		assert.Equal(t, int64(8), meta.rowGeneration("k1"))
		assert.Equal(t, "after-commit", meta.activeFormOf("k1"))
		assert.False(t, meta.recordingUndo)
		assert.Nil(t, meta.undo)
	})
}

type countingFaultBgTaskDBTX struct {
	calls atomic.Int64
}

func (c *countingFaultBgTaskDBTX) ExecContext(context.Context, string, ...any) (sql.Result, error) {
	c.calls.Add(1)
	return nil, errors.New("unexpected SQLite ExecContext on fast path")
}

func (c *countingFaultBgTaskDBTX) PrepareContext(context.Context, string) (*sql.Stmt, error) {
	c.calls.Add(1)
	return nil, errors.New("unexpected SQLite PrepareContext on fast path")
}

func (c *countingFaultBgTaskDBTX) QueryContext(context.Context, string, ...any) (*sql.Rows, error) {
	c.calls.Add(1)
	return nil, errors.New("unexpected SQLite QueryContext on fast path")
}

func (c *countingFaultBgTaskDBTX) QueryRowContext(context.Context, string, ...any) *sql.Row {
	c.calls.Add(1)
	return nil
}

func TestBgTask_FastPathsBypassSQLiteAndEnforceInvariants(t *testing.T) {
	t.Parallel()
	const rootID = "fast-path-root"
	svc, rootSink := setupRootSink(t, rootID)

	// Seed a grandchild running row with ReviveCount > 0 and a finished row.
	childID, err := rootSink.EnsureChildAgent(agent.ChildAgentSpec{
		RegistryRole:     bgtask.RoleChildTask,
		SpawnSpanID:      "span-child",
		ProviderChildKey: "child-1",
		Title:            "Child",
	})
	require.NoError(t, err)
	childSink := rootSink.ChildSink(childID)
	grandchildID, err := childSink.EnsureChildAgent(agent.ChildAgentSpec{
		RegistryRole:     bgtask.RoleChildTask,
		SpawnSpanID:      "span-gc",
		ProviderChildKey: "gc-1",
		Title:            "Grandchild",
	})
	require.NoError(t, err)
	require.NoError(t, rootSink.CloseBackgroundTask("gc-1", bgtask.StatusSucceeded))
	require.NoError(t, rootSink.ReviveBackgroundTask("gc-1"))
	require.NoError(t, rootSink.UpdateBackgroundTaskStatus("gc-1", bgtask.StatusRunning, "initial-gc"))

	require.NoError(t, rootSink.UpsertBackgroundTask(bgtask.Upsert{
		RowKey:     "done-1",
		Kind:       bgtask.KindShell,
		Title:      "Done Shell",
		Status:     bgtask.StatusRunning,
		ActiveForm: "finishing",
	}))
	require.NoError(t, rootSink.CloseBackgroundTask("done-1", bgtask.StatusSucceeded))

	// Warm the cache and verify initial expectations.
	warmItems, err := svc.Output.LoadBackgroundTasks(t.Context(), rootID)
	require.NoError(t, err)
	var gcBefore, doneBefore bgtask.Item
	for _, it := range warmItems {
		switch it.RowKey {
		case "gc-1":
			gcBefore = it
		case "done-1":
			doneBefore = it
		}
	}
	require.Equal(t, int64(1), gcBefore.ReviveCount)
	require.Equal(t, childID, gcBefore.ParentAgentID)
	require.Equal(t, bgtask.StatusSucceeded, doneBefore.Status)
	require.False(t, doneBefore.EndedAt.IsZero())

	// Replace Output's DB handle with a closed SQLite handle and a counting faulting DBTX.
	closedDB, err := sqlitedb.Open(":memory:", sqlitedb.Config{})
	require.NoError(t, err)
	require.NoError(t, closedDB.Close())

	liveDB := svc.Output.db
	liveQueries := svc.Output.queries
	faultCounter := &countingFaultBgTaskDBTX{}
	svc.Output.db = closedDB
	svc.Output.queries = db.New(faultCounter)
	t.Cleanup(func() {
		svc.Output.db = liveDB
		svc.Output.queries = liveQueries
	})

	meta := svc.Output.bgTaskEphemeral(rootID)
	gen1 := meta.rowGeneration("gc-1")
	require.Positive(t, gen1)
	gen2 := gen1 + 1
	gen3 := gen2 + 1

	// generation <= 0 returns error on both methods.
	for _, badGen := range []int64{0, -1} {
		_, err = svc.Output.applyBackgroundTaskUpsert(rootID, badGen, rootID, bgtask.Upsert{
			RowKey: "gc-1", Kind: bgtask.KindSubagent, Status: bgtask.StatusRunning,
		})
		require.Error(t, err)
		_, err = svc.Output.applyBackgroundTaskStatus(rootID, "gc-1", badGen, bgtask.StatusRunning, "bad")
		require.Error(t, err)
	}
	assert.Zero(t, faultCounter.calls.Load())

	// 1. ActiveForm-only upsert with blank ParentAgentID preserves grandchild ParentAgentID & ReviveCount, advances rowGen, zero SQL.
	change, err := svc.Output.applyBackgroundTaskUpsert(rootID, gen2, rootID, bgtask.Upsert{
		Role:         bgtask.RoleChildTask,
		RowKey:       "gc-1",
		Kind:         bgtask.KindSubagent,
		ChildAgentID: grandchildID,
		Title:        "Grandchild",
		Status:       bgtask.StatusRunning,
		ActiveForm:   "upsert-tick",
	})
	require.NoError(t, err)
	assert.True(t, change.changed)
	assert.Equal(t, gen2, meta.rowGeneration("gc-1"))
	assert.Equal(t, "upsert-tick", meta.activeFormOf("gc-1"))
	gcAfterUpsert := registrySnapshotRow(t, svc, rootID, "gc-1")
	assert.Equal(t, childID, gcAfterUpsert.ParentAgentID, "blank-parent upsert must preserve grandchild ParentAgentID")
	assert.Equal(t, int64(1), gcAfterUpsert.ReviveCount, "fast-path upsert must preserve ReviveCount")
	assert.Equal(t, "upsert-tick", gcAfterUpsert.ActiveForm)

	// 2. Identical upsert replay executes zero SQL and advances rowGen when G3 > G2.
	change, err = svc.Output.applyBackgroundTaskUpsert(rootID, gen3, rootID, bgtask.Upsert{
		Role:         bgtask.RoleChildTask,
		RowKey:       "gc-1",
		Kind:         bgtask.KindSubagent,
		ChildAgentID: grandchildID,
		Title:        "Grandchild",
		Status:       bgtask.StatusRunning,
		ActiveForm:   "upsert-tick",
	})
	require.NoError(t, err)
	assert.False(t, change.changed)
	assert.Equal(t, gen3, meta.rowGeneration("gc-1"))

	// 3. Stale upsert (G1 < G3) is fenced early with zero SQL and no state change.
	change, err = svc.Output.applyBackgroundTaskUpsert(rootID, gen1, rootID, bgtask.Upsert{
		RowKey: "gc-1", Kind: bgtask.KindSubagent, Title: "Stale", Status: bgtask.StatusFailed, ActiveForm: "stale",
	})
	require.NoError(t, err)
	assert.False(t, change.changed)
	assert.Equal(t, "upsert-tick", meta.activeFormOf("gc-1"))
	assert.Equal(t, gen3, meta.rowGeneration("gc-1"))

	// 4. ActiveForm-only status tick, identical replay, and stale fencing execute zero SQL.
	gen4 := gen3 + 1
	change, err = svc.Output.applyBackgroundTaskStatus(rootID, "gc-1", gen4, bgtask.StatusRunning, "status-tick")
	require.NoError(t, err)
	assert.True(t, change.changed)
	assert.Equal(t, gen4, meta.rowGeneration("gc-1"))
	assert.Equal(t, "status-tick", meta.activeFormOf("gc-1"))

	gen5 := gen4 + 1
	change, err = svc.Output.applyBackgroundTaskStatus(rootID, "gc-1", gen5, bgtask.StatusRunning, "status-tick")
	require.NoError(t, err)
	assert.False(t, change.changed)
	assert.Equal(t, gen5, meta.rowGeneration("gc-1"))

	change, err = svc.Output.applyBackgroundTaskStatus(rootID, "gc-1", gen1, bgtask.StatusFailed, "stale-status")
	require.NoError(t, err)
	assert.False(t, change.changed)
	assert.Equal(t, "status-tick", meta.activeFormOf("gc-1"))
	assert.Equal(t, gen5, meta.rowGeneration("gc-1"))

	// 5. Finished-row absorbing active replay on both upsert and status bypasses SQL and advances rowGen.
	doneGen := meta.rowGeneration("done-1")
	change, err = svc.Output.applyBackgroundTaskUpsert(rootID, doneGen+1, rootID, bgtask.Upsert{
		RowKey:     "done-1",
		Kind:       bgtask.KindShell,
		Title:      "Done Shell",
		Status:     bgtask.StatusRunning,
		ActiveForm: "finishing",
	})
	require.NoError(t, err)
	assert.False(t, change.changed)
	assert.Equal(t, doneGen+1, meta.rowGeneration("done-1"))
	assert.Equal(t, bgtask.StatusSucceeded, registrySnapshotRow(t, svc, rootID, "done-1").Status)

	change, err = svc.Output.applyBackgroundTaskStatus(rootID, "done-1", doneGen+2, bgtask.StatusRunning, "late-running")
	require.NoError(t, err)
	assert.False(t, change.changed)
	assert.Equal(t, doneGen+2, meta.rowGeneration("done-1"))
	doneAfter := registrySnapshotRow(t, svc, rootID, "done-1")
	assert.Equal(t, bgtask.StatusSucceeded, doneAfter.Status)
	assert.Equal(t, doneBefore.EndedAt, doneAfter.EndedAt)

	assert.Zero(t, faultCounter.calls.Load(), "every fast-path case must execute zero SQLite queries")

	// 6. Invalid Role on a warm upsert must not take the fast path and must return a validation error.
	svc.Output.db = liveDB
	svc.Output.queries = liveQueries
	_, err = svc.Output.applyBackgroundTaskUpsert(rootID, gen5+1, rootID, bgtask.Upsert{
		Role:   bgtask.Role(999),
		RowKey: "gc-1",
		Kind:   bgtask.KindSubagent,
		Status: bgtask.StatusRunning,
	})
	require.ErrorContains(t, err, "invalid background task role")
}

func TestBgTaskWorkStateChanged(t *testing.T) {
	t.Parallel()

	runningA := bgtask.Item{RowKey: "a", ParentAgentID: "root", ChildAgentID: "c1", Status: bgtask.StatusRunning}
	runningB := bgtask.Item{RowKey: "b", ParentAgentID: "root", ChildAgentID: "c2", Status: bgtask.StatusRunning}
	finishedUnlinked := bgtask.Item{RowKey: "shell-done", ParentAgentID: "root", Status: bgtask.StatusSucceeded}
	finishedLinked := bgtask.Item{RowKey: "a", ParentAgentID: "root", ChildAgentID: "c1", Status: bgtask.StatusSucceeded}
	runningUnlinked := bgtask.Item{RowKey: "s1", ParentAgentID: "root", Status: bgtask.StatusRunning}
	runningUnlinked2 := bgtask.Item{RowKey: "s2", ParentAgentID: "root", Status: bgtask.StatusRunning}

	cases := []struct {
		name          string
		before        []bgtask.Item
		after         []bgtask.Item
		beforeEvicted int
		afterEvicted  int
		want          bool
	}{
		{
			name:          "evicted active count changed",
			before:        []bgtask.Item{runningA},
			after:         []bgtask.Item{runningA},
			beforeEvicted: 0,
			afterEvicted:  1,
			want:          true,
		},
		{
			name:   "identical order",
			before: []bgtask.Item{runningA, runningB},
			after:  []bgtask.Item{runningA, runningB},
			want:   false,
		},
		{
			name:   "same multiset in different order",
			before: []bgtask.Item{runningA, runningB},
			after:  []bgtask.Item{runningB, runningA},
			want:   false,
		},
		{
			name:   "adding finished unlinked row",
			before: []bgtask.Item{runningA},
			after:  []bgtask.Item{runningA, finishedUnlinked},
			want:   false,
		},
		{
			name:   "removing finished unlinked row",
			before: []bgtask.Item{runningA, finishedUnlinked},
			after:  []bgtask.Item{runningA},
			want:   false,
		},
		{
			name:   "changing ParentAgentID",
			before: []bgtask.Item{runningA},
			after:  []bgtask.Item{{RowKey: "a", ParentAgentID: "other-parent", ChildAgentID: "c1", Status: bgtask.StatusRunning}},
			want:   true,
		},
		{
			name:   "changing ChildAgentID",
			before: []bgtask.Item{runningA},
			after:  []bgtask.Item{{RowKey: "a", ParentAgentID: "root", ChildAgentID: "c-other", Status: bgtask.StatusRunning}},
			want:   true,
		},
		{
			name:   "changing Status working to finished",
			before: []bgtask.Item{runningA},
			after:  []bgtask.Item{finishedLinked},
			want:   true,
		},
		{
			name:   "changing Status finished to working",
			before: []bgtask.Item{finishedLinked},
			after:  []bgtask.Item{runningA},
			want:   true,
		},
		{
			name:   "changing duplicate working counts",
			before: []bgtask.Item{runningUnlinked},
			after:  []bgtask.Item{runningUnlinked, runningUnlinked2},
			want:   true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tc.want, bgTaskWorkStateChanged(tc.before, tc.after, tc.beforeEvicted, tc.afterEvicted))
		})
	}
}
