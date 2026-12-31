package layout_test

import (
	"context"
	"sync"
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
	"github.com/leapmux/leapmux/internal/util/testutil"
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

func TestReplacePublishedTab_PreservesPlacementAndReplaysAfterRetirement(t *testing.T) {
	t.Parallel()

	f := newLayoutFixture(t, nil)
	ctx := t.Context()
	publication := agentPublication(f.ws1, "source")
	publication.Creation.AttentionMode = leapmuxv1.TabAttentionMode_TAB_ATTENTION_MODE_MUTED
	initial, err := f.engine.PublishTab(ctx, f.owner, f.worker1, publication, nil)
	require.NoError(t, err)
	require.Equal(t, leapmuxv1.TabAttentionMode_TAB_ATTENTION_MODE_MUTED, initial.GetPublished().GetAttentionMode())
	f.setPinned(t, "source", true)
	f.seedTab(t, f.ws1, f.ws1Root, f.worker1, leapmuxv1.TabType_TAB_TYPE_AGENT, "child", "x", "source")
	f.placeView(t, f.ws2, "source", "view")

	request := &leapmuxv1.ReplacePublishedTabRequest{
		OldTabId:    "source",
		Publication: agentPublication(f.ws2, "successor"),
	}
	before := f.layoutState(t)
	source, err := f.st.Layout().GetTab(ctx, f.owner, "source")
	require.NoError(t, err)

	response, err := f.engine.ReplacePublishedTab(ctx, f.owner, f.worker1, request)
	require.NoError(t, err)
	require.EqualValues(t, 1, response.GetReparentedChildren())
	assert.Equal(t, source.WorkspaceID, response.GetTab().GetWorkspaceId())
	assert.Equal(t, source.TileID, response.GetTab().GetTileId())
	assert.Equal(t, source.Position, response.GetTab().GetPosition())
	assert.Equal(t, source.AttentionMode, response.GetTab().GetAttentionMode())
	successor, err := f.st.Layout().GetTab(ctx, f.owner, "successor")
	require.NoError(t, err)
	assert.True(t, successor.Pinned)
	assert.Equal(t, leapmuxv1.TabAttentionMode_TAB_ATTENTION_MODE_MUTED, successor.AttentionMode)
	child, err := f.st.Layout().GetTab(ctx, f.owner, "child")
	require.NoError(t, err)
	assert.Equal(t, "successor", child.ParentTabID)
	assert.Equal(t, successor.UpdatedRev, child.UpdatedRev)
	assert.Equal(t, before.rev+1, successor.UpdatedRev)
	for _, retired := range []string{"source", "view"} {
		_, err := f.st.Layout().GetTab(ctx, f.owner, retired)
		assert.ErrorIs(t, err, store.ErrNotFound)
	}

	page, err := f.st.LayoutEvents().ReadPage(ctx, f.owner, "", 0, 100)
	require.NoError(t, err)
	var sourceClose, successorOpen *leapmuxv1.LayoutTabChange
	for _, row := range page.Rows {
		fact := &leapmuxv1.LayoutEventFact{}
		require.NoError(t, proto.Unmarshal(row.Fact, fact))
		change := fact.GetTab()
		if change.GetTab().GetTabId() == "source" && change.GetKind() == leapmuxv1.LayoutTabChangeKind_LAYOUT_TAB_CHANGE_KIND_CLOSED {
			require.Nil(t, sourceClose)
			sourceClose = change
		}
		if change.GetTab().GetTabId() == "successor" && change.GetKind() == leapmuxv1.LayoutTabChangeKind_LAYOUT_TAB_CHANGE_KIND_OPENED {
			require.Nil(t, successorOpen)
			successorOpen = change
		}
	}
	require.NotNil(t, sourceClose)
	assert.True(t, proto.Equal(response.GetTab().GetTab(), sourceClose.GetReplacementTab()))
	require.NotNil(t, successorOpen)
	assert.True(t, proto.Equal(response.GetTab().GetTab(), successorOpen.GetTab()))

	f.archiveWorkspace(t, f.ws1)
	replayed, err := f.engine.ReplacePublishedTab(ctx, f.owner, f.worker1, request)
	require.NoError(t, err)
	assert.True(t, proto.Equal(response, replayed))
	conflict := proto.CloneOf(request)
	conflict.OldTabId = "other-source"
	_, err = f.engine.ReplacePublishedTab(ctx, f.owner, f.worker1, conflict)
	assert.ErrorIs(t, err, layout.ErrTabPublicationConflict)
	f.unarchiveWorkspace(t, f.ws1)

	next := &leapmuxv1.ReplacePublishedTabRequest{
		OldTabId:    "successor",
		Publication: agentPublication(f.ws1, "latest"),
	}
	_, err = f.engine.ReplacePublishedTab(ctx, f.owner, f.worker1, next)
	require.NoError(t, err)
	snapshot, err := f.engine.BeginWorkerTabInventory(ctx, f.owner, f.worker1)
	require.NoError(t, err)
	snapshot.RecordHostedTabs([]*leapmuxv1.TabIdent{
		{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: "latest"},
		{TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, TabId: "child"},
	})
	require.NoError(t, f.engine.FinishWorkerTabInventory(ctx, snapshot))
	retired, err := f.engine.CheckTabRetirement(ctx, f.owner, f.worker1, []*leapmuxv1.TabIdent{response.GetTab().GetTab()})
	require.NoError(t, err)
	require.Len(t, retired, 1)
	require.NoError(t, f.engine.RetireNativeAgentTabs(ctx, f.owner, f.worker1, retired[0]))
	after := f.layoutState(t)
	replayed, err = f.engine.ReplacePublishedTab(ctx, f.owner, f.worker1, request)
	require.NoError(t, err)
	assert.True(t, proto.Equal(response, replayed))
	assert.Equal(t, after, f.layoutState(t))
}

func TestReplacePublishedTab_RefusesPinnedNativeViewInAnotherWorkspace(t *testing.T) {
	t.Parallel()

	f := newLayoutFixture(t, nil)
	ctx := t.Context()
	_, err := f.engine.PublishTab(ctx, f.owner, f.worker1, agentPublication(f.ws1, "source"), nil)
	require.NoError(t, err)
	f.setPinned(t, "source", true)
	f.placeView(t, f.ws2, "source", "view")
	f.setPinned(t, "view", true)

	request := &leapmuxv1.ReplacePublishedTabRequest{
		OldTabId:    "source",
		Publication: agentPublication(f.ws1, "refused"),
	}
	before := f.layoutState(t)
	_, err = f.engine.ReplacePublishedTab(ctx, f.owner, f.worker1, request)
	require.ErrorIs(t, err, layout.ErrTabPinned)
	assert.Equal(t, before, f.layoutState(t))
	assert.False(t, f.receiptExists(t, f.worker1, "refused"))

	f.setPinned(t, "view", false)
	request.Publication.Creation.TabId = "successor"
	_, err = f.engine.ReplacePublishedTab(ctx, f.owner, f.worker1, request)
	require.NoError(t, err)
	successor, err := f.st.Layout().GetTab(ctx, f.owner, "successor")
	require.NoError(t, err)
	assert.True(t, successor.Pinned)
}

func TestReplacePublishedTab_RefusesUnavailableSourceWithoutRecordingReplacement(t *testing.T) {
	t.Parallel()

	f := newLayoutFixture(t, nil)
	ctx := t.Context()
	_, err := f.engine.PublishTab(ctx, f.owner, f.worker1, agentPublication(f.ws1, "source"), nil)
	require.NoError(t, err)
	before := f.layoutState(t)

	for _, testCase := range []struct {
		name, sourceID, workerID string
		wantErr                  error
	}{
		{name: "missing source ID", workerID: f.worker1, wantErr: store.ErrInvalidArgument},
		{name: "unknown source", sourceID: "unknown", workerID: f.worker1, wantErr: layout.ErrTabReplacementUnavailable},
		{name: "wrong Worker", sourceID: "source", workerID: f.worker2, wantErr: layout.ErrTabReplacementUnavailable},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			response, err := f.engine.ReplacePublishedTab(ctx, f.owner, testCase.workerID, &leapmuxv1.ReplacePublishedTabRequest{
				OldTabId:    testCase.sourceID,
				Publication: agentPublication(f.ws1, "successor"),
			})
			require.ErrorIs(t, err, testCase.wantErr)
			assert.Nil(t, response)
			assert.Equal(t, before, f.layoutState(t))
			assert.False(t, f.receiptExists(t, testCase.workerID, "successor"))
			_, err = f.st.Layout().GetTabReplacement(ctx, f.owner, "source")
			assert.ErrorIs(t, err, store.ErrNotFound)
			_, err = f.st.Layout().GetTab(ctx, f.owner, "successor")
			assert.ErrorIs(t, err, store.ErrNotFound)
		})
	}

	response, err := f.engine.ReplacePublishedTab(ctx, f.owner, f.worker1, &leapmuxv1.ReplacePublishedTabRequest{
		OldTabId:    "source",
		Publication: agentPublication(f.ws1, "successor"),
	})
	require.NoError(t, err)
	assert.Equal(t, "successor", response.GetTab().GetTab().GetTabId())
}

func TestReplacePublishedTab_RefusesRemoteIndependentChild(t *testing.T) {
	t.Parallel()

	f := newLayoutFixture(t, nil)
	ctx := t.Context()
	_, err := f.engine.PublishTab(ctx, f.owner, f.worker1, agentPublication(f.ws1, "source"), nil)
	require.NoError(t, err)
	child := agentPublication(f.ws1, "remote")
	child.Creation.Placement.ParentTabId = "source"
	published, err := f.engine.PublishTab(ctx, f.owner, f.worker2, child,
		func(context.Context, store.Store, ...string) (bool, error) { return true, nil })
	require.NoError(t, err)
	require.NotNil(t, published.GetPublished())

	before := f.layoutState(t)
	_, err = f.engine.ReplacePublishedTab(ctx, f.owner, f.worker1, &leapmuxv1.ReplacePublishedTabRequest{
		OldTabId:    "source",
		Publication: agentPublication(f.ws1, "successor"),
	})
	require.Error(t, err)
	assert.Equal(t, before, f.layoutState(t))
	assert.False(t, f.receiptExists(t, f.worker1, "successor"))
}

type delayedLayoutCommit struct {
	store.Store
	once         sync.Once
	beforeCommit chan struct{}
	allowCommit  chan struct{}
}

func (s *delayedLayoutCommit) RunInTransaction(ctx context.Context, fn func(store.Store) error) error {
	pause := false
	s.once.Do(func() { pause = true })
	return s.Store.RunInTransaction(ctx, func(tx store.Store) error {
		err := fn(tx)
		if pause {
			close(s.beforeCommit)
			<-s.allowCommit
		}
		return err
	})
}

// holdLayoutCommit waits for a second operation to contend for the user lock
// while the first transaction still holds it.
func holdLayoutCommit(t *testing.T, f *layoutFixture) (*layout.Engine, func(func(), func())) {
	t.Helper()
	delayed := &delayedLayoutCommit{Store: f.st, beforeCommit: make(chan struct{}), allowCommit: make(chan struct{})}
	contended := make(chan struct{})
	engine := layout.NewEngine(delayed, f.broadcaster, stubAuthChecker{}, layout.WithUserLockContention(func() { close(contended) }))
	t.Cleanup(engine.Close)
	release := sync.OnceFunc(func() { close(delayed.allowCommit) })
	t.Cleanup(release)
	return engine, func(first, second func()) {
		t.Helper()
		ctx := testutil.DeadlineContext(t)
		go first()
		select {
		case <-delayed.beforeCommit:
		case <-ctx.Done():
			t.Fatal("the first operation did not enter its transaction")
		}
		go second()
		select {
		case <-contended:
		case <-ctx.Done():
			t.Fatal("the second operation did not contend for the user layout lock")
		}
		release()
	}
}

func TestReplacePublishedTab_ReplaysConcurrentRequestDuringCommit(t *testing.T) {
	t.Parallel()

	f := newLayoutFixture(t, nil)
	ctx := t.Context()
	_, err := f.engine.PublishTab(ctx, f.owner, f.worker1, agentPublication(f.ws1, "source"), nil)
	require.NoError(t, err)
	before := f.layoutState(t)
	request := &leapmuxv1.ReplacePublishedTabRequest{
		OldTabId:    "source",
		Publication: agentPublication(f.ws1, "successor"),
	}
	engine, contend := holdLayoutCommit(t, f)

	type outcome struct {
		response *leapmuxv1.ReplacePublishedTabResponse
		err      error
	}
	done := make(chan outcome, 2)
	run := func() {
		response, err := engine.ReplacePublishedTab(ctx, f.owner, f.worker1, request)
		done <- outcome{response, err}
	}
	contend(run, run)
	first, second := <-done, <-done
	require.NoError(t, first.err)
	require.NoError(t, second.err)
	assert.True(t, proto.Equal(first.response, second.response))
	assert.Equal(t, before.rev+1, f.layoutState(t).rev)
	assert.Equal(t, before.events+2, f.layoutState(t).events)
}

func TestReplacePublishedTab_SerializesRemoteChildPublication(t *testing.T) {
	t.Parallel()

	for _, first := range []string{"remote child", "replacement"} {
		t.Run(first+" commits first", func(t *testing.T) {
			t.Parallel()
			f := newLayoutFixture(t, nil)
			ctx := t.Context()
			_, err := f.engine.PublishTab(ctx, f.owner, f.worker1, agentPublication(f.ws1, "source"), nil)
			require.NoError(t, err)
			before := f.layoutState(t)
			child := agentPublication(f.ws1, "remote")
			child.Creation.Placement.ParentTabId = "source"
			request := &leapmuxv1.ReplacePublishedTabRequest{
				OldTabId: "source", Publication: agentPublication(f.ws1, "successor"),
			}
			engine, contend := holdLayoutCommit(t, f)
			type childOutcome struct {
				response *leapmuxv1.PublishTabResponse
				err      error
			}
			published := make(chan childOutcome, 1)
			replaced := make(chan error, 1)
			attemptChild := func() {
				response, err := engine.PublishTab(ctx, f.owner, f.worker2, child,
					func(context.Context, store.Store, ...string) (bool, error) { return true, nil })
				published <- childOutcome{response, err}
			}
			attemptReplacement := func() {
				_, err := engine.ReplacePublishedTab(ctx, f.owner, f.worker1, request)
				replaced <- err
			}
			firstRequest, secondRequest := attemptChild, attemptReplacement
			if first == "replacement" {
				firstRequest, secondRequest = secondRequest, firstRequest
			}
			contend(firstRequest, secondRequest)

			childResult, replacementErr := <-published, <-replaced
			require.NoError(t, childResult.err)
			if first == "remote child" {
				require.NotNil(t, childResult.response.GetPublished())
				require.Error(t, replacementErr)
				assert.False(t, f.receiptExists(t, f.worker1, "successor"))
			} else {
				require.NoError(t, replacementErr)
				require.NotNil(t, childResult.response.GetRejected())
				assert.Equal(t, leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_TAB_PARENT_INVALID, childResult.response.GetRejected().GetReason())
			}
			assert.Equal(t, before.rev+1, f.layoutState(t).rev)
		})
	}
}

func TestReplacePublishedTab_SerializesNativeViewPlacement(t *testing.T) {
	t.Parallel()
	for _, replacementFirst := range []bool{false, true} {
		name := "native view commits first"
		if replacementFirst {
			name = "replacement commits first"
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newLayoutFixture(t, nil)
			ctx := t.Context()
			_, err := f.engine.PublishTab(ctx, f.owner, f.worker1, agentPublication(f.ws1, "source"), nil)
			require.NoError(t, err)
			before := f.layoutState(t)

			replacement := &leapmuxv1.ReplacePublishedTabRequest{
				OldTabId: "source", Publication: agentPublication(f.ws1, "successor"),
			}
			placement := &leapmuxv1.PlaceNativeAgentTabRequest{
				Creation: agentPublication(f.ws2, "view").GetCreation(), RootAgentId: "source",
				InitiatingAuthority: &leapmuxv1.PlaceNativeAgentTabRequest_DirectClient{DirectClient: &emptypb.Empty{}},
			}
			engine, contend := holdLayoutCommit(t, f)

			type placementOutcome struct {
				tab *leapmuxv1.PublishedTab
				err error
			}
			viewPlaced := make(chan placementOutcome, 1)
			replaced := make(chan error, 1)
			place := func() {
				tab, err := engine.PlaceNativeAgentTab(ctx, f.owner, f.worker1, placement,
					func(context.Context, store.Store, ...string) (bool, error) { return true, nil })
				viewPlaced <- placementOutcome{tab, err}
			}
			replace := func() {
				_, err := engine.ReplacePublishedTab(ctx, f.owner, f.worker1, replacement)
				replaced <- err
			}
			first, second := place, replace
			if replacementFirst {
				first, second = second, first
			}
			contend(first, second)

			result := <-viewPlaced
			require.NoError(t, <-replaced)
			assert.True(t, f.receiptExists(t, f.worker1, "successor"))
			_, err = f.st.Layout().GetTab(ctx, f.owner, "view")
			require.ErrorIs(t, err, store.ErrNotFound)
			lineage, err := f.st.Layout().GetNativeAgentLineage(ctx, f.owner, "view")
			if replacementFirst {
				require.ErrorContains(t, result.err, "the transcript's root agent is unavailable")
				assert.Nil(t, result.tab)
				assert.ErrorIs(t, err, store.ErrNotFound)
				assert.Equal(t, before.rev+1, f.layoutState(t).rev)
			} else {
				require.NoError(t, result.err)
				require.Equal(t, "view", result.tab.GetTab().GetTabId())
				require.NoError(t, err)
				assert.Equal(t, "source", lineage.RootAgentID)
				assert.Equal(t, before.rev+2, f.layoutState(t).rev)
			}
		})
	}
}
