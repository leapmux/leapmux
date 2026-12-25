package service

import (
	"context"
	"testing"

	"connectrpc.com/connect/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/hub/auth"
	"github.com/leapmux/leapmux/internal/hub/layout"
	"github.com/leapmux/leapmux/internal/hub/store"
	"github.com/leapmux/leapmux/internal/hub/store/storetest"
	hubtestutil "github.com/leapmux/leapmux/internal/hub/testutil"
	"github.com/leapmux/leapmux/internal/seal/sealtest"
	"github.com/leapmux/leapmux/internal/util/userid"
)

func TestReadLayoutEventsBindsAccountAndScopeAndRedactsTheOtherPlacement(t *testing.T) {
	t.Parallel()
	st := hubtestutil.OpenTestStore(t)
	owner := userid.MustNew(storetest.SeedUser(t, st, "layout-owner").ID)
	other := userid.MustNew(storetest.SeedUser(t, st, "layout-stranger").ID)
	ctx := auth.WithUser(t.Context(), &auth.UserInfo{ID: owner})
	workspace := storetest.SeedWorkspace(t, st, owner.String(), "First")
	second := storetest.SeedWorkspace(t, st, owner.String(), "Second")
	svc := NewWorkspaceService(st, nil)
	start, err := svc.ReadLayoutEvents(ctx, &leapmuxv1.ReadLayoutEventsRequest{WorkspaceId: workspace})
	require.NoError(t, err)
	require.Zero(t, start.GetAfterSequence())
	tab := &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_TERMINAL, TabId: "script-tab"}
	before := &leapmuxv1.LayoutTabPlacement{WorkspaceId: workspace, TileId: "first-tile", WorkerId: "first-worker"}
	after := &leapmuxv1.LayoutTabPlacement{WorkspaceId: second, TileId: "second-tile", WorkerId: "second-worker"}
	payloads, err := layout.MarshalLayoutFacts([]*leapmuxv1.LayoutEventFact{
		{Event: &leapmuxv1.LayoutEventFact_Tab{Tab: &leapmuxv1.LayoutTabChange{
			Tab: tab, Kind: leapmuxv1.LayoutTabChangeKind_LAYOUT_TAB_CHANGE_KIND_MOVED, Before: before, After: after,
		}}},
		{Event: &leapmuxv1.LayoutEventFact_Tab{Tab: &leapmuxv1.LayoutTabChange{
			Tab: tab, Kind: leapmuxv1.LayoutTabChangeKind_LAYOUT_TAB_CHANGE_KIND_CLOSED, Before: after,
		}}},
	})
	require.NoError(t, err)
	require.NoError(t, st.RunInTransaction(ctx, func(tx store.Store) error {
		return layout.AppendLayoutEvents(ctx, tx.LayoutEvents(), owner, 100, payloads, "")
	}))

	page, err := svc.ReadLayoutEvents(ctx, &leapmuxv1.ReadLayoutEventsRequest{
		WorkspaceId: workspace, AfterCursor: start.GetCursor(),
	})
	require.NoError(t, err)
	require.Len(t, page.GetRecords(), 1)
	move := page.GetRecords()[0].GetFact().GetTab()
	assert.Equal(t, leapmuxv1.LayoutTabChangeKind_LAYOUT_TAB_CHANGE_KIND_MOVED, move.GetKind())
	assert.Equal(t, before.GetWorkspaceId(), move.GetBefore().GetWorkspaceId())
	assert.Nil(t, move.GetAfter(), "the other placement is outside the signed scope")
	assert.Equal(t, int64(2), page.GetScannedSequence(), "skipping the unrelated close still advances")

	for _, tc := range []struct {
		ctx       context.Context
		workspace string
	}{
		{ctx, ""},
		{ctx, second},
		{auth.WithUser(t.Context(), &auth.UserInfo{ID: other}), workspace},
	} {
		_, err := svc.ReadLayoutEvents(tc.ctx, &leapmuxv1.ReadLayoutEventsRequest{
			WorkspaceId: tc.workspace, AfterCursor: start.GetCursor(),
		})
		require.Error(t, err)
		assert.Equal(t, connect.CodeFailedPrecondition, connect.CodeOf(err))
	}
	require.NoError(t, st.RunInTransaction(ctx, func(tx store.Store) error {
		return tx.LayoutEvents().PruneThrough(ctx, owner, 1)
	}))
	gap, err := svc.ReadLayoutEvents(ctx, &leapmuxv1.ReadLayoutEventsRequest{
		WorkspaceId: workspace, AfterCursor: start.GetCursor(),
	})
	require.NoError(t, err)
	require.NotNil(t, gap.GetGap())
	assert.Equal(t, int64(1), gap.GetGap().GetResumeAfterSequence())
	assert.Empty(t, gap.GetRecords())
	skipped, err := svc.ReadLayoutEvents(ctx, &leapmuxv1.ReadLayoutEventsRequest{
		WorkspaceId: workspace, AfterCursor: gap.GetGap().GetCursor(),
	})
	require.NoError(t, err)
	assert.Empty(t, skipped.GetRecords())
	assert.Equal(t, int64(2), skipped.GetScannedSequence())
}

func TestReadLayoutEventsReadsAtomicCreateRenameAndDelete(t *testing.T) {
	t.Parallel()
	st := hubtestutil.OpenTestStore(t)
	owner := userid.MustNew(storetest.SeedUser(t, st, "layout-lifecycle-owner").ID)
	ctx := auth.WithUser(t.Context(), &auth.UserInfo{ID: owner})

	svc := NewWorkspaceService(st, nil)
	created, err := svc.CreateWorkspace(ctx, sealtest.CreateWorkspaceRequest(t, owner.String(), "Before"))
	require.NoError(t, err)
	workspaceID := created.GetWorkspace().GetId()
	start, err := svc.ReadLayoutEvents(ctx, &leapmuxv1.ReadLayoutEventsRequest{WorkspaceId: workspaceID})
	require.NoError(t, err)
	require.Equal(t, int64(1), start.GetAfterSequence())

	_, err = svc.UpdateWorkspaceMeta(ctx, sealtest.NewTitleRequest(t, owner.String(), workspaceID, "After", 1))
	require.NoError(t, err)
	_, err = svc.DeleteWorkspace(ctx, &leapmuxv1.DeleteWorkspaceRequest{WorkspaceId: workspaceID})
	require.NoError(t, err)

	page, err := svc.ReadLayoutEvents(ctx, &leapmuxv1.ReadLayoutEventsRequest{
		WorkspaceId: workspaceID, AfterCursor: start.GetCursor(),
	})
	require.NoError(t, err)
	require.Len(t, page.GetRecords(), 2)
	rename, deleted := page.GetRecords()[0].GetFact().GetWorkspace(), page.GetRecords()[1].GetFact().GetWorkspace()
	assert.Equal(t, leapmuxv1.WorkspaceLifecycleOp_WORKSPACE_LIFECYCLE_OP_RENAME, rename.GetOperation())
	assert.Equal(t, workspaceID, rename.GetWorkspaceId())
	assert.Equal(t, leapmuxv1.WorkspaceLifecycleOp_WORKSPACE_LIFECYCLE_OP_DELETE, deleted.GetOperation())
	assert.Equal(t, workspaceID, deleted.GetWorkspaceId())

	next, err := svc.ReadLayoutEvents(ctx, &leapmuxv1.ReadLayoutEventsRequest{
		WorkspaceId: workspaceID, AfterCursor: page.GetScannedCursor(),
	})
	require.NoError(t, err)
	assert.Empty(t, next.GetRecords())
	require.NotNil(t, next.GetEnd())
	assert.Equal(t, int64(3), next.GetEnd().GetFinalSequence())

	_, err = svc.CreateWorkspace(ctx, sealtest.CreateWorkspaceRequest(t, owner.String(), "Unrelated"))
	require.NoError(t, err)
	require.NoError(t, st.RunInTransaction(ctx, func(tx store.Store) error {
		return tx.LayoutEvents().PruneThrough(ctx, owner, 4)
	}))
	gap, err := svc.ReadLayoutEvents(ctx, &leapmuxv1.ReadLayoutEventsRequest{
		WorkspaceId: workspaceID, AfterCursor: start.GetCursor(),
	})
	require.NoError(t, err)
	require.NotNil(t, gap.GetGap())
	assert.Equal(t, int64(3), gap.GetGap().GetResumeAfterSequence())
	end, err := svc.ReadLayoutEvents(ctx, &leapmuxv1.ReadLayoutEventsRequest{
		WorkspaceId: workspaceID, AfterCursor: gap.GetGap().GetCursor(),
	})
	require.NoError(t, err)
	require.NotNil(t, end.GetEnd())
	assert.Equal(t, int64(3), end.GetEnd().GetFinalSequence())
	_, err = svc.ReadLayoutEvents(ctx, &leapmuxv1.ReadLayoutEventsRequest{WorkspaceId: workspaceID})
	require.Error(t, err)
	assert.Equal(t, connect.CodeNotFound, connect.CodeOf(err))
}

func TestRequireScopesFailsClosedOnEmptyScopes(t *testing.T) {
	t.Parallel()
	unscopedUser := &auth.UserInfo{ID: userid.MustNew("user-unscoped")}
	err := requireScopes(unscopedUser)
	require.Error(t, err)
	assert.ErrorIs(t, err, auth.ErrHTTPForbidden)
	assert.ErrorContains(t, err, "no required scopes declared")
}

func TestLayoutEventPageResultCaughtUp(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name        string
		result      layoutEventPageResult
		workspaceID string
		want        bool
	}{
		{
			name:        "nil response",
			result:      layoutEventPageResult{workspaceLive: true},
			workspaceID: "",
			want:        false,
		},
		{
			name: "non-nil gap",
			result: layoutEventPageResult{
				response: &leapmuxv1.ReadLayoutEventsResponse{
					ScannedSequence:   5,
					HighWaterSequence: 5,
					Gap:               &leapmuxv1.LayoutEventGap{ResumeAfterSequence: 5},
				},
				workspaceLive: true,
			},
			workspaceID: "ws-1",
			want:        false,
		},
		{
			name: "non-nil end",
			result: layoutEventPageResult{
				response: &leapmuxv1.ReadLayoutEventsResponse{
					ScannedSequence:   5,
					HighWaterSequence: 5,
					End:               &leapmuxv1.LayoutEventEnd{FinalSequence: 5},
				},
				workspaceLive: true,
			},
			workspaceID: "ws-1",
			want:        false,
		},
		{
			name: "scanned sequence below high water",
			result: layoutEventPageResult{
				response: &leapmuxv1.ReadLayoutEventsResponse{
					ScannedSequence:   4,
					HighWaterSequence: 5,
				},
				workspaceLive: true,
			},
			workspaceID: "ws-1",
			want:        false,
		},
		{
			name: "account scope does not require workspaceLive",
			result: layoutEventPageResult{
				response: &leapmuxv1.ReadLayoutEventsResponse{
					ScannedSequence:   5,
					HighWaterSequence: 5,
				},
				workspaceLive: false,
			},
			workspaceID: "",
			want:        true,
		},
		{
			name: "workspace scope requires workspaceLive",
			result: layoutEventPageResult{
				response: &leapmuxv1.ReadLayoutEventsResponse{
					ScannedSequence:   5,
					HighWaterSequence: 5,
				},
				workspaceLive: false,
			},
			workspaceID: "ws-1",
			want:        false,
		},
		{
			name: "caught-up live workspace page",
			result: layoutEventPageResult{
				response: &leapmuxv1.ReadLayoutEventsResponse{
					ScannedSequence:   5,
					HighWaterSequence: 5,
				},
				workspaceLive: true,
			},
			workspaceID: "ws-1",
			want:        true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tc.want, tc.result.caughtUp(tc.workspaceID))
		})
	}
}
