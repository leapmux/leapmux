package layout_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/emptypb"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/hub/layout"
	"github.com/leapmux/leapmux/internal/hub/store"
	"github.com/leapmux/leapmux/internal/hub/store/storetest"
	"github.com/leapmux/leapmux/internal/util/id"
)

// agentPublication is a request for an agent tab at the end of the first tile of workspaceID.
func agentPublication(workspaceID, tabID string) *leapmuxv1.TabPublication {
	return &leapmuxv1.TabPublication{
		TabType:             leapmuxv1.TabType_TAB_TYPE_AGENT,
		InitiatingAuthority: &leapmuxv1.TabPublication_DirectClient{DirectClient: &emptypb.Empty{}},
		Creation: &leapmuxv1.TabCreation{
			TabId: tabID,
			Placement: &leapmuxv1.TabPlacement{
				WorkspaceId: workspaceID,
				Destination: &leapmuxv1.TabPlacement_FirstLeaf{FirstLeaf: &emptypb.Empty{}},
				Insertion:   leapmuxv1.TabInsertion_TAB_INSERTION_LAST,
			},
		},
	}
}

// unarchiveWorkspace takes wsID out of its archived section.
func (f *layoutFixture) unarchiveWorkspace(t *testing.T, wsID string) {
	t.Helper()
	require.NoError(t, f.st.WorkspaceSectionItems().Set(t.Context(), store.SetWorkspaceSectionItemParams{
		UserID: f.owner, WorkspaceID: wsID, Position: "a",
	}))
}

// The agent of such a tab would start by itself when the workspace returns, perhaps days
// later.
func TestPublishTab_RefusesAnArchivedWorkspace(t *testing.T) {
	t.Parallel()
	nudges := &nudgeRecorder{}
	f := newLayoutFixtureAt(t, ":memory:", nil, layout.WithReconcileNudger(nudges))
	hosted := agentPublication(f.ws1, "before-the-archive")
	first, err := f.engine.PublishTab(t.Context(), f.owner, f.worker1, hosted, nil)
	require.NoError(t, err)
	require.NotNil(t, first.GetPublished(), first)
	f.archiveWorkspace(t, f.ws1)

	beforeRefusal := f.layoutState(t)
	late := agentPublication(f.ws1, "late")
	refused, err := f.engine.PublishTab(t.Context(), f.owner, f.worker1, late, nil)
	require.NoError(t, err)
	require.NotNil(t, refused.GetRejected(), refused)
	assert.Equal(t, leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_WORKSPACE_ARCHIVED, refused.GetRejected().GetReason())
	assert.NotEmpty(t, refused.GetRejected().GetMessage())
	_, err = f.st.Layout().GetTab(t.Context(), f.owner, "late")
	require.ErrorIs(t, err, store.ErrNotFound)
	assert.False(t, f.receiptExists(t, f.worker1, "late"), "the refusal ends with the archive, so the Hub does not store it")
	assert.Equal(t, beforeRefusal, f.layoutState(t))
	assert.Empty(t, nudges.workers)

	replayed, err := f.engine.PublishTab(t.Context(), f.owner, f.worker1, hosted, nil)
	require.NoError(t, err)
	assert.True(t, proto.Equal(first, replayed), "a tab that the Hub published before the archive stays published")

	f.unarchiveWorkspace(t, f.ws1)
	published, err := f.engine.PublishTab(t.Context(), f.owner, f.worker1, late, nil)
	require.NoError(t, err)
	require.NotNil(t, published.GetPublished(), "the same tab ID works after the return of the workspace: %s", published)
	assert.Equal(t, "late", published.GetPublished().GetTab().GetTabId())
	assert.True(t, f.receiptExists(t, f.worker1, "late"))
}

func TestPublishTab_RefusesAWorkspaceThatDoesNotExist(t *testing.T) {
	t.Parallel()
	f := newLayoutFixture(t, nil)
	stranger := storetest.SeedWorkspace(t, f.st, storetest.SeedUser(t, f.st, "stranger").ID)
	_, err := f.st.Workspaces().SoftDelete(t.Context(), store.SoftDeleteWorkspaceParams{ID: f.ws2, OwnerUserID: f.owner})
	require.NoError(t, err)

	var texts []string
	for name, workspaceID := range map[string]string{"deleted": f.ws2, "unknown": id.Generate(), "of-another-user": stranger} {
		refused, err := f.engine.PublishTab(t.Context(), f.owner, f.worker1, agentPublication(workspaceID, name), nil)
		require.NoError(t, err, name)
		require.NotNil(t, refused.GetRejected(), "%s: %s", name, refused)
		assert.Equal(t, leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_UNKNOWN_WORKSPACE, refused.GetRejected().GetReason(), name)
		assert.False(t, f.receiptExists(t, f.worker1, name), name)
		texts = append(texts, refused.GetRejected().GetMessage())

		published, err := f.engine.PublishTab(t.Context(), f.owner, f.worker1, agentPublication(f.ws1, name), nil)
		require.NoError(t, err, name)
		assert.NotNil(t, published.GetPublished(), "the same tab ID works in a workspace that exists: %s", published)
	}
	assert.Equal(t, texts[0], texts[1], "the answer does not tell whether somebody else has the workspace")
	assert.Equal(t, texts[0], texts[2])
}

const (
	closedByWorker = leapmuxv1.TabPublicationCancellationMode_TAB_PUBLICATION_CANCELLATION_MODE_CLOSED_BY_WORKER
	lostResource   = leapmuxv1.TabPublicationCancellationMode_TAB_PUBLICATION_CANCELLATION_MODE_LOST_RESOURCE

	closeAdmitted = leapmuxv1.TabPublicationCancellationOutcome_TAB_PUBLICATION_CANCELLATION_OUTCOME_ADMITTED
	closePinned   = leapmuxv1.TabPublicationCancellationOutcome_TAB_PUBLICATION_CANCELLATION_OUTCOME_PINNED
)

func (f *layoutFixture) cancelPublication(t *testing.T, publication *leapmuxv1.TabPublication, mode leapmuxv1.TabPublicationCancellationMode) leapmuxv1.TabPublicationCancellationOutcome {
	t.Helper()
	outcome, err := f.engine.CancelTabPublication(t.Context(), f.owner, f.worker1, publication, mode)
	require.NoError(t, err)
	return outcome
}

func (f *layoutFixture) setPinned(t *testing.T, tabID string, pinned bool) {
	t.Helper()
	require.NoError(t, f.st.Layout().UpdateTabPinned(t.Context(), store.UpdateTabPinnedParams{
		UserID: f.owner, TabID: tabID, Pinned: pinned, Position: "b", UpdatedRev: 1,
	}))
}

// placeView puts the transcript of a subagent of rootID into wsID.
func (f *layoutFixture) placeView(t *testing.T, wsID, rootID, viewID string) {
	t.Helper()
	_, err := f.engine.PlaceNativeAgentTab(t.Context(), f.owner, f.worker1, &leapmuxv1.PlaceNativeAgentTabRequest{
		Creation: agentPublication(wsID, viewID).GetCreation(), RootAgentId: rootID,
		InitiatingAuthority: &leapmuxv1.PlaceNativeAgentTabRequest_DirectClient{DirectClient: &emptypb.Empty{}},
	}, func(context.Context, store.Store, ...string) (bool, error) { return true, nil })
	require.NoError(t, err)
}

type layoutState struct {
	tabs   []store.LayoutTab
	rev    uint64
	events int64
}

// layoutState is all that a close can change.
func (f *layoutFixture) layoutState(t *testing.T) layoutState {
	t.Helper()
	tabs, err := f.st.Layout().ListTabsByWorkspaces(t.Context(), f.owner, []string{f.ws1, f.ws2})
	require.NoError(t, err)
	rev, err := f.st.UserSync().GetRev(t.Context(), f.owner)
	require.NoError(t, err)
	page, err := f.st.LayoutEvents().ReadPage(t.Context(), f.owner, "", 0, 100)
	require.NoError(t, err)
	return layoutState{tabs: tabs, rev: rev, events: page.Head.HighSequence}
}

// lastFact is the newest fact of the journal.
func (f *layoutFixture) lastFact(t *testing.T) *leapmuxv1.LayoutEventFact {
	t.Helper()
	page, err := f.st.LayoutEvents().ReadPage(t.Context(), f.owner, "", 0, 100)
	require.NoError(t, err)
	require.NotEmpty(t, page.Rows)
	fact := &leapmuxv1.LayoutEventFact{}
	require.NoError(t, proto.Unmarshal(page.Rows[len(page.Rows)-1].Fact, fact))
	return fact
}

func TestCancelTabPublication_ClosedByWorker(t *testing.T) {
	t.Parallel()

	t.Run("the tab goes as a closed one, and its child stays", func(t *testing.T) {
		t.Parallel()
		f := newLayoutFixture(t, nil)
		root := agentPublication(f.ws1, "root")
		_, err := f.engine.PublishTab(t.Context(), f.owner, f.worker1, root, nil)
		require.NoError(t, err)
		f.seedTab(t, f.ws1, f.ws1Root, f.worker2, leapmuxv1.TabType_TAB_TYPE_AGENT, "child", "x", "root")

		assert.Equal(t, closeAdmitted, f.cancelPublication(t, root, closedByWorker))
		_, err = f.st.Layout().GetTab(t.Context(), f.owner, "root")
		require.ErrorIs(t, err, store.ErrNotFound)
		child, err := f.st.Layout().GetTab(t.Context(), f.owner, "child")
		require.NoError(t, err)
		assert.Empty(t, child.ParentTabID)
		change := f.lastFact(t).GetTab()
		assert.Equal(t, "root", change.GetTab().GetTabId())
		assert.Equal(t, leapmuxv1.LayoutTabChangeKind_LAYOUT_TAB_CHANGE_KIND_CLOSED, change.GetKind())

		closed := f.layoutState(t)
		assert.Equal(t, closeAdmitted, f.cancelPublication(t, root, closedByWorker), "the answer of the first call can be lost")
		assert.Equal(t, closed, f.layoutState(t))
	})

	t.Run("a creation that the Hub never published gets the fence", func(t *testing.T) {
		t.Parallel()
		f := newLayoutFixture(t, nil)
		unpublished := agentPublication(f.ws1, "unpublished")
		assert.Equal(t, closeAdmitted, f.cancelPublication(t, unpublished, closedByWorker))
		late, err := f.engine.PublishTab(t.Context(), f.owner, f.worker1, unpublished, nil)
		require.NoError(t, err)
		assert.NotNil(t, late.GetRejected(), late)
	})

	t.Run("a pinned tab stays", func(t *testing.T) {
		t.Parallel()
		for name, pin := range map[string]string{"the tab": "root", "a view of its subagent in another workspace": "view"} {
			f := newLayoutFixture(t, nil)
			root := agentPublication(f.ws1, "root")
			_, err := f.engine.PublishTab(t.Context(), f.owner, f.worker1, root, nil)
			require.NoError(t, err, name)
			f.placeView(t, f.ws2, "root", "view")
			f.placeView(t, f.ws2, "root", "other-view")
			f.setPinned(t, pin, true)

			before := f.layoutState(t)
			assert.Equal(t, closePinned, f.cancelPublication(t, root, closedByWorker), name)
			assert.Equal(t, before, f.layoutState(t), "%s: nothing changed", name)

			f.setPinned(t, pin, false)
			assert.Equal(t, closeAdmitted, f.cancelPublication(t, root, closedByWorker), name)
			assert.Empty(t, f.layoutState(t).tabs, "%s: the views go with the tab", name)
		}
	})

	t.Run("a pinned Automation tab stays until the resource is lost", func(t *testing.T) {
		t.Parallel()
		f := newLayoutFixture(t, nil)
		ws, root := id.Generate(), id.Generate()
		require.NoError(t, f.st.Workspaces().Create(t.Context(), store.CreateWorkspaceParams{
			ID: ws, OwnerUserID: f.owner, RootNodeID: root, ForAutomation: true,
		}))
		require.NoError(t, f.st.Layout().UpsertNode(t.Context(), store.UpsertLayoutNodeParams{
			UserID: f.owner, WorkspaceID: ws, NodeID: root, Kind: leapmuxv1.NodeKind_NODE_KIND_LEAF,
		}))
		publication := agentPublication(ws, "automation-agent")
		placed, err := f.engine.PublishTab(t.Context(), f.owner, f.worker1, publication, nil)
		require.NoError(t, err)
		require.NotNil(t, placed.GetPublished(), placed)
		f.setPinned(t, "automation-agent", true)
		tab, err := f.st.Layout().GetTab(t.Context(), f.owner, "automation-agent")
		require.NoError(t, err)
		require.True(t, tab.Pinned)
		before := f.layoutState(t)
		assert.Equal(t, closePinned, f.cancelPublication(t, publication, closedByWorker))
		current, err := f.st.Layout().GetTab(t.Context(), f.owner, "automation-agent")
		require.NoError(t, err)
		assert.Equal(t, tab, current)
		assert.Equal(t, before, f.layoutState(t))

		assert.Equal(t, closeAdmitted, f.cancelPublication(t, publication, lostResource))
		_, err = f.st.Layout().GetTab(t.Context(), f.owner, "automation-agent")
		require.ErrorIs(t, err, store.ErrNotFound)
	})

	t.Run("a pinned view of another agent refuses nothing", func(t *testing.T) {
		t.Parallel()
		f := newLayoutFixture(t, nil)
		root, other := agentPublication(f.ws1, "root"), agentPublication(f.ws1, "other")
		for _, publication := range []*leapmuxv1.TabPublication{root, other} {
			_, err := f.engine.PublishTab(t.Context(), f.owner, f.worker1, publication, nil)
			require.NoError(t, err)
		}
		f.placeView(t, f.ws1, "other", "view")
		f.setPinned(t, "view", true)
		assert.Equal(t, closeAdmitted, f.cancelPublication(t, root, closedByWorker))
	})

	t.Run("LOST_RESOURCE still retires a pinned tab", func(t *testing.T) {
		t.Parallel()
		f := newLayoutFixture(t, nil)
		root := agentPublication(f.ws1, "root")
		_, err := f.engine.PublishTab(t.Context(), f.owner, f.worker1, root, nil)
		require.NoError(t, err)
		f.placeView(t, f.ws1, "root", "view")
		f.setPinned(t, "root", true)
		f.setPinned(t, "view", true)
		assert.Equal(t, closeAdmitted, f.cancelPublication(t, root, lostResource))
		assert.Empty(t, f.layoutState(t).tabs)
	})

	t.Run("the tab of another Worker and another request are a conflict", func(t *testing.T) {
		t.Parallel()
		f := newLayoutFixture(t, nil)
		root := agentPublication(f.ws1, "root")
		_, err := f.engine.PublishTab(t.Context(), f.owner, f.worker1, root, nil)
		require.NoError(t, err)
		_, err = f.engine.CancelTabPublication(t.Context(), f.owner, f.worker2, root, closedByWorker)
		require.ErrorIs(t, err, layout.ErrTabPublicationConflict)
		_, err = f.engine.CancelTabPublication(t.Context(), f.owner, f.worker1, agentPublication(f.ws2, "root"), closedByWorker)
		require.ErrorIs(t, err, layout.ErrTabPublicationConflict)
		_, err = f.st.Layout().GetTab(t.Context(), f.owner, "root")
		require.NoError(t, err)
	})
}

func TestPlaceNativeAgentTab_RequiresTheCapturedLeafOnFirstPlacement(t *testing.T) {
	t.Parallel()
	f := newLayoutFixture(t, nil)
	_, root := f.publishReceiptTab(t, f.worker1, "root-agent")
	f.seedTab(t, f.ws2, f.ws2Root, f.worker1, leapmuxv1.TabType_TAB_TYPE_AGENT, "anchor", "h", "")
	f.seedTab(t, f.ws2, f.ws2Root, f.worker1, leapmuxv1.TabType_TAB_TYPE_AGENT, "tail", "t", "")
	recreate := func(left, right string) uint64 {
		t.Helper()
		f.submit(t, splitLeaf(f.ws2Root, left, right))
		return f.submit(t, &leapmuxv1.LayoutCommand{Kind: &leapmuxv1.LayoutCommand_CloseTile{CloseTile: &leapmuxv1.CloseTileCommand{
			TileId: right, ExpectedWorkspaceId: &f.ws2, EnforceExpectedPhysicalTabs: true,
		}}}).Rev
	}
	stale := recreate("old-left", "old-right")
	current := recreate("new-left", "new-right")
	require.Greater(t, current, stale)
	allow := func(context.Context, store.Store, ...string) (bool, error) { return true, nil }
	for _, prefer := range []bool{false, true} {
		creation := agentPublication(f.ws2, id.Generate()).Creation
		placement := creation.Placement
		placement.Destination = &leapmuxv1.TabPlacement_TileId{TileId: f.ws2Root}
		placement.Insertion = leapmuxv1.TabInsertion_TAB_INSERTION_AFTER
		placement.RelativeTabId = "anchor"
		placement.PreferRelativeTab = prefer
		placement.ExpectedLeafRev = &stale
		request := &leapmuxv1.PlaceNativeAgentTabRequest{
			RootAgentId: root.TabId, Creation: creation,
			InitiatingAuthority: &leapmuxv1.PlaceNativeAgentTabRequest_DirectClient{DirectClient: &emptypb.Empty{}},
		}

		before := f.graph(t)
		_, err := f.engine.PlaceNativeAgentTab(t.Context(), f.owner, f.worker1, request, allow)
		require.ErrorContains(t, err, "destination tile changed")
		assert.True(t, proto.Equal(before, f.graph(t)))
		_, err = f.st.Layout().GetNativeAgentLineage(t.Context(), f.owner, creation.TabId)
		require.ErrorIs(t, err, store.ErrNotFound)

		placement.ExpectedLeafRev = &current
		accepted, err := f.engine.PlaceNativeAgentTab(t.Context(), f.owner, f.worker1, request, allow)
		require.NoError(t, err)
		require.Equal(t, f.ws2Root, accepted.TileId)
		assert.Greater(t, accepted.Position, "h")
		assert.Less(t, accepted.Position, "t")
		row, err := f.st.Layout().GetTab(t.Context(), f.owner, creation.TabId)
		require.NoError(t, err)
		assert.Equal(t, root.TabId, row.NativeRootAgentID)
		assert.Equal(t, before.Rev+1, row.CreatedRev)
	}
}
