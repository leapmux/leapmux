package service

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/hub/store"
)

func TestGroupWorkspaceCleanupTabs_GroupsInStableOrderAndSkipsVirtualTranscripts(t *testing.T) {
	t.Parallel()

	// Interleave w1's rows to verify that grouping uses Worker ID.
	grouped := groupWorkspaceCleanupTabs([]store.OwnedTabRef{
		{WorkerID: "w1", TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabID: "a-1"},
		{WorkerID: "w2", TabType: leapmuxv1.TabType_TAB_TYPE_FILE, TabID: "f-2"},
		{WorkerID: "w1", TabType: leapmuxv1.TabType_TAB_TYPE_TERMINAL, TabID: "t-1"},
		{WorkerID: "w1", TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabID: "virtual-1", NativeRootAgentID: "a-1"},
		{WorkerID: "w3", TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabID: "virtual-3", NativeRootAgentID: "root-outside-workspace"},
	})

	require.Len(t, grouped, 2)
	assert.Equal(t, "w1", grouped[0].GetWorkerId(),
		"groups must follow first-appearance order, not map iteration order")
	assert.Equal(t, "w2", grouped[1].GetWorkerId())

	require.Len(t, grouped[0].GetTabs(), 2)
	assert.Equal(t, "a-1", grouped[0].GetTabs()[0].GetTabId())
	assert.Equal(t, leapmuxv1.TabType_TAB_TYPE_AGENT, grouped[0].GetTabs()[0].GetTabType())
	assert.Equal(t, "t-1", grouped[0].GetTabs()[1].GetTabId())
	assert.Equal(t, leapmuxv1.TabType_TAB_TYPE_TERMINAL, grouped[0].GetTabs()[1].GetTabType())

	require.Len(t, grouped[1].GetTabs(), 1)
	assert.Equal(t, "f-2", grouped[1].GetTabs()[0].GetTabId(),
		"w2 must not be handed w1's tab ids")
}

// A row with no worker_id names no machine, so there is nothing to tear down.
// Binding it would emit a group keyed on the empty string and send one caller's
// cleanup to nobody.
func TestGroupWorkspaceCleanupTabs_DropsTabsWithNoWorker(t *testing.T) {
	t.Parallel()

	grouped := groupWorkspaceCleanupTabs([]store.OwnedTabRef{
		{WorkerID: "", TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabID: "a-orphan"},
		{WorkerID: "w1", TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabID: "a-1"},
	})

	require.Len(t, grouped, 1, "the unhosted tab must not become its own group")
	assert.Equal(t, "w1", grouped[0].GetWorkerId())
	require.Len(t, grouped[0].GetTabs(), 1)
	assert.Equal(t, "a-1", grouped[0].GetTabs()[0].GetTabId(),
		"and must not be folded into a real worker's list")
}

func TestGroupWorkspaceCleanupTabs_EmptyInputYieldsNoGroups(t *testing.T) {
	t.Parallel()

	assert.Empty(t, groupWorkspaceCleanupTabs(nil))
	assert.Empty(t, groupWorkspaceCleanupTabs([]store.OwnedTabRef{}))
}
