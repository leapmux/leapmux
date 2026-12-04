package service

import (
	"fmt"
	"sync"
	"testing"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/bgtask"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const testGroup = "antigravity-swarm:cascade"

// unstorableGroupKey is a key that bgtask.ValidateGroupKey refuses, so no row
// can hold it: it is not valid UTF-8.
const unstorableGroupKey = "antigravity-swarm:\xff"

// upsertGroupRow writes a subagent row of the group with the label.
func upsertGroupRow(t *testing.T, sink agent.ProviderServices, rowKey, groupKey, label string, status bgtask.Status) {
	t.Helper()
	require.NoError(t, sink.UpsertBackgroundTask(bgtask.Upsert{
		RowKey: rowKey, Kind: bgtask.KindSubagent, Title: rowKey, GroupKey: groupKey, GroupLabel: label, Status: bgtask.StatusRunning,
	}))
	if status.IsFinished() {
		require.NoError(t, sink.CloseBackgroundTask(rowKey, status))
	}
}

// seedGroupIsolationRows writes the three rows that a read or a relabel of
// testGroup on rootID must not reach, and returns the sink of the other root:
//
//   - "other" is a row of another group of the root, labeled "Other title".
//   - "foreign" is a row of testGroup under the root rootID+"-foreign", labeled
//     "Foreign title".
//   - "ungrouped" has the empty group key, so a read of the empty key must not
//     find it.
//
// The registry numbers the rows of each root on its own, so "other" and
// "ungrouped" are newer than every row that the caller wrote before, and
// "foreign" is the first row of its root.
func seedGroupIsolationRows(t *testing.T, svc *Service, sink agent.ProviderServices, rootID string) agent.ProviderServices {
	t.Helper()
	upsertGroupRow(t, sink, "other", "antigravity-swarm:other", "Other title", bgtask.StatusRunning)
	foreign := newRootAgent(t, svc, rootID+"-foreign")
	upsertGroupRow(t, foreign, "foreign", testGroup, "Foreign title", bgtask.StatusRunning)
	upsertGroupRow(t, sink, "ungrouped", "", "", bgtask.StatusRunning)
	return foreign
}

// groupBroadcasts counts the root's background task broadcasts, and keeps
// the last one.
type groupBroadcasts struct {
	mu    sync.Mutex
	count int
	last  []*leapmuxv1.BackgroundTaskItem
}

func watchGroupBroadcasts(svc *Service, rootID string) *groupBroadcasts {
	broadcasts := &groupBroadcasts{}
	writer := &turnAdmissionWatchingWriter{
		testResponseWriter: &testResponseWriter{channelID: "group-watcher-" + rootID},
		onEvent: func(event *leapmuxv1.AgentEvent) {
			changed := event.GetBackgroundTasksChanged()
			if changed == nil {
				return
			}
			broadcasts.mu.Lock()
			defer broadcasts.mu.Unlock()
			broadcasts.count++
			broadcasts.last = changed.GetTasks()
		},
	}
	registerAgentWatch(svc, writer.channelID, rootID, leapmuxv1.WatchMode_WATCH_MODE_FULL, writer)
	return broadcasts
}

func (b *groupBroadcasts) snapshot() (int, []*leapmuxv1.BackgroundTaskItem) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.count, b.last
}

func TestBackgroundTaskGroupLabelReadsTheNewestRowOfTheRoot(t *testing.T) {
	t.Parallel()
	svc, sink := setupRootSink(t, "group-label")
	upsertGroupRow(t, sink, "first", testGroup, "First title", bgtask.StatusSucceeded)
	upsertGroupRow(t, sink, "second", testGroup, "Second title", bgtask.StatusRunning)
	// A newer row that states no label does not know the heading, so it never
	// hides the label of an older row.
	upsertGroupRow(t, sink, "unlabeled", testGroup, "", bgtask.StatusRunning)
	upsertGroupRow(t, sink, "unlabeled-only", "antigravity-swarm:unlabeled", "", bgtask.StatusRunning)
	foreign := seedGroupIsolationRows(t, svc, sink, "group-label")
	// The other root holds the only label of antigravity-swarm:unlabeled, so a
	// read that ignores the root finds it. The foreign row of testGroup cannot
	// show that leak: it is the first row of its root, so it is never newer
	// than "second".
	upsertGroupRow(t, foreign, "foreign-labeled", "antigravity-swarm:unlabeled", "Foreign title", bgtask.StatusRunning)

	label, ok, err := sink.LookupBackgroundTaskGroupLabel(testGroup)
	require.NoError(t, err)
	assert.True(t, ok)
	assert.Equal(t, "Second title", label, "the newest row that states a label wins")
	// The empty key, an unknown key, a key that no row can hold (invalid
	// UTF-8), and a group whose rows state no label miss.
	for _, key := range []string{"", "antigravity-swarm:missing", unstorableGroupKey, "antigravity-swarm:unlabeled"} {
		label, ok, err = sink.LookupBackgroundTaskGroupLabel(key)
		require.NoError(t, err)
		assert.False(t, ok, "%q", key)
		assert.Empty(t, label)
	}
}

func TestBackgroundTaskGroupRowKeysListTheGroupOldestFirst(t *testing.T) {
	t.Parallel()
	svc, sink := setupRootSink(t, "group-keys")
	upsertGroupRow(t, sink, "worker-b", testGroup, "Swarm", bgtask.StatusSucceeded)
	upsertGroupRow(t, sink, "worker-a", testGroup, "Swarm", bgtask.StatusRunning)
	seedGroupIsolationRows(t, svc, sink, "group-keys")

	keys, err := sink.ListBackgroundTaskGroupRowKeys(testGroup)
	require.NoError(t, err)
	assert.Equal(t, []string{"worker-b", "worker-a"}, keys, "the order of the rows, not of their keys")
	// The empty key lists no ungrouped row.
	for _, key := range []string{"", "antigravity-swarm:missing", unstorableGroupKey} {
		keys, err = sink.ListBackgroundTaskGroupRowKeys(key)
		require.NoError(t, err)
		assert.Empty(t, keys, "%q", key)
	}
}

// A swarm worker's row links a child transcript, so the table keeps it after
// the display cap evicts it. The group reads and the relabel reach it there,
// and the relabel does not bring it back into the display.
func TestBackgroundTaskGroupReachesARowPastTheDisplayCap(t *testing.T) {
	t.Parallel()
	svc, sink := setupRootSink(t, "group-cap")
	childID, err := sink.EnsureChildAgent(agent.ChildAgentSpec{
		RegistryRole: bgtask.RoleChildTask, ProviderChildKey: "worker-a", AgentSessionID: "worker-a", Title: "alpha",
	})
	require.NoError(t, err)
	require.NoError(t, sink.UpsertBackgroundTask(bgtask.Upsert{
		Role: bgtask.RoleChildTask, RowKey: "worker-a", ChildAgentID: childID, Kind: bgtask.KindSubagent,
		Title: "alpha", GroupKey: testGroup, GroupLabel: "the parser rewrite", Status: bgtask.StatusRunning,
	}))
	require.NoError(t, sink.CloseBackgroundTask("worker-a", bgtask.StatusSucceeded))
	for index := range bgtask.MaxTasks + 1 {
		upsertGroupRow(t, sink, fmt.Sprintf("newer-%02d", index), "", "", bgtask.StatusSucceeded)
	}
	require.NotContains(t, displayedRowKeys(t, svc, "group-cap"), "worker-a", "the cap evicts the oldest row")

	label, ok, err := sink.LookupBackgroundTaskGroupLabel(testGroup)
	require.NoError(t, err)
	assert.True(t, ok)
	assert.Equal(t, "the parser rewrite", label)
	keys, err := sink.ListBackgroundTaskGroupRowKeys(testGroup)
	require.NoError(t, err)
	assert.Equal(t, []string{"worker-a"}, keys)

	require.NoError(t, sink.RelabelBackgroundTaskGroup(testGroup, "the lexer rewrite"))
	assert.Equal(t, "the lexer rewrite", storedRow(t, svc, "group-cap", "worker-a").GroupLabel)
	assert.NotContains(t, displayedRowKeys(t, svc, "group-cap"), "worker-a", "a label does not earn a place in the sidebar")
}

// A relabel changes the label of each row of the group, in the table and in
// the display, and nothing else: no status, no linkage, no row of another
// group or root.
func TestBackgroundTaskGroupRelabelChangesOnlyTheLabel(t *testing.T) {
	t.Parallel()
	svc, sink := setupRootSink(t, "group-relabel")
	upsertGroupRow(t, sink, "running", testGroup, "Swarm", bgtask.StatusRunning)
	upsertGroupRow(t, sink, "finished", testGroup, "Swarm", bgtask.StatusSucceeded)
	seedGroupIsolationRows(t, svc, sink, "group-relabel")
	before := map[string]db.AgentBackgroundTask{}
	for _, key := range []string{"running", "finished", "other", "ungrouped"} {
		before[key] = storedRow(t, svc, "group-relabel", key)
	}
	broadcasts := watchGroupBroadcasts(svc, "group-relabel")

	require.NoError(t, sink.RelabelBackgroundTaskGroup(testGroup, "  the parser\u200b rewrite \t"))

	want := (bgtask.Upsert{GroupKey: testGroup, GroupLabel: "  the parser\u200b rewrite \t"}).Clean().GroupLabel
	require.Equal(t, "the parser rewrite", want, "the label is cleaned as every group label is")
	for _, key := range []string{"running", "finished"} {
		after := storedRow(t, svc, "group-relabel", key)
		assert.Equal(t, want, after.GroupLabel, key)
		after.GroupLabel, after.UpdatedAt = before[key].GroupLabel, before[key].UpdatedAt
		assert.Equal(t, before[key], after, "%s keeps every other field", key)
	}
	assert.Equal(t, before["other"], storedRow(t, svc, "group-relabel", "other"))
	assert.Equal(t, before["ungrouped"], storedRow(t, svc, "group-relabel", "ungrouped"))
	assert.Equal(t, "Foreign title", storedRow(t, svc, "group-relabel-foreign", "foreign").GroupLabel)
	items, err := svc.Output.LoadBackgroundTasks(t.Context(), "group-relabel")
	require.NoError(t, err)
	for _, item := range items {
		if item.GroupKey == testGroup {
			assert.Equal(t, want, item.GroupLabel, item.RowKey)
		}
	}
	count, last := broadcasts.snapshot()
	require.Equal(t, 1, count, "one write publishes one snapshot")
	for _, task := range last {
		if task.GetGroupKey() == testGroup {
			assert.Equal(t, want, task.GetGroupLabel(), task.GetId())
		}
	}

	require.NoError(t, sink.RelabelBackgroundTaskGroup(testGroup, want))
	// The empty key must not relabel the ungrouped row, whose key is empty.
	for _, ignored := range []struct{ key, label string }{{"", "Label"}, {testGroup, ""}, {testGroup, " \u200b\t"}, {unstorableGroupKey, "Label"}} {
		require.NoError(t, sink.RelabelBackgroundTaskGroup(ignored.key, ignored.label))
	}
	count, _ = broadcasts.snapshot()
	assert.Equal(t, 1, count, "a relabel that changes nothing publishes nothing")
	assert.Equal(t, want, storedRow(t, svc, "group-relabel", "running").GroupLabel)
	assert.Equal(t, before["ungrouped"], storedRow(t, svc, "group-relabel", "ungrouped"))
}

// A refused write leaves the table and the display as they were.
func TestBackgroundTaskGroupRelabelKeepsTheCacheAfterARefusal(t *testing.T) {
	t.Parallel()
	svc, sink := setupRootSink(t, "group-refusal")
	upsertGroupRow(t, sink, "worker", testGroup, "Swarm", bgtask.StatusRunning)
	_, err := svc.DB.ExecContext(t.Context(), `CREATE TRIGGER refuse_group_label BEFORE UPDATE OF group_label ON agent_background_tasks BEGIN SELECT RAISE(ABORT, 'label held'); END`)
	require.NoError(t, err)
	require.ErrorContains(t, sink.RelabelBackgroundTaskGroup(testGroup, "the parser rewrite"), "label held")
	assert.Equal(t, "Swarm", storedRow(t, svc, "group-refusal", "worker").GroupLabel)
	items, err := svc.Output.LoadBackgroundTasks(t.Context(), "group-refusal")
	require.NoError(t, err)
	require.Len(t, items, 1)
	assert.Equal(t, "Swarm", items[0].GroupLabel)
}

// A writer of an older output generation cannot relabel a row that a newer
// one owns, as it cannot write that row in any other way.
func TestBackgroundTaskGroupRelabelRefusesAStaleWriter(t *testing.T) {
	t.Parallel()
	svc, sink := setupRootSink(t, "group-stale")
	upsertGroupRow(t, sink, "worker", testGroup, "Swarm", bgtask.StatusRunning)
	replacement := newTestRootOutputSink(t, svc.Output, "group-stale", leapmuxv1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE)
	require.NoError(t, replacement.UpdateBackgroundTaskStatus("worker", bgtask.StatusRunning, ""))
	require.NoError(t, sink.RelabelBackgroundTaskGroup(testGroup, "Stale title"))
	assert.Equal(t, "Swarm", storedRow(t, svc, "group-stale", "worker").GroupLabel)
	require.NoError(t, replacement.RelabelBackgroundTaskGroup(testGroup, "Current title"))
	assert.Equal(t, "Current title", storedRow(t, svc, "group-stale", "worker").GroupLabel)
}

// A registry that cannot be read is an error, never a miss: a miss would make
// a resume forget a stored swarm.
func TestBackgroundTaskGroupReadsReturnTheReadError(t *testing.T) {
	t.Parallel()
	svc, sink := setupRootSink(t, "group-read-error")
	upsertGroupRow(t, sink, "worker", testGroup, "Swarm", bgtask.StatusRunning)
	_, err := svc.DB.ExecContext(t.Context(), `ALTER TABLE agent_background_tasks RENAME TO agent_background_tasks_hidden`)
	require.NoError(t, err)
	_, ok, err := sink.LookupBackgroundTaskGroupLabel(testGroup)
	require.Error(t, err)
	assert.False(t, ok)
	assert.ErrorContains(t, err, "agent_background_tasks")
	_, err = sink.ListBackgroundTaskGroupRowKeys(testGroup)
	require.Error(t, err)
}
