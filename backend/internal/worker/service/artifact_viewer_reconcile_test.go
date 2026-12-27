package service

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/util/testutil"
)

func TestArtifactViewerPinRequiresActualKindAndCurrentProof(t *testing.T) {
	t.Parallel()
	svc, dispatcher, publisher, _ := artifactPublicationFixture(t)
	owner := artifactTestCaller(t, svc)
	var publication leapmuxv1.ArtifactRevisionView
	callArtifactRPC(t, dispatcher, publisher, leapmuxv1connect.WorkerArtifactServicePublishArtifactProcedure,
		&leapmuxv1.PublishArtifactRequest{
			RequestId: "publish-for-viewer", Kind: leapmuxv1.ArtifactKind_ARTIFACT_KIND_BINARY,
			Title: "Saved report", Source: []byte{0, 255},
		}, &publication)
	var created leapmuxv1.RegisterTabPayloadResponse
	callArtifactRPC(t, dispatcher, owner, leapmuxv1connect.WorkerPrivateServiceRegisterTabPayloadProcedure,
		&leapmuxv1.RegisterTabPayloadRequest{
			Creation: &leapmuxv1.TabCreation{
				TabId: "artifact-viewer",
				Placement: &leapmuxv1.TabPlacement{
					WorkspaceId: "workspace",
					Destination: &leapmuxv1.TabPlacement_TileId{TileId: "tile"},
					Insertion:   leapmuxv1.TabInsertion_TAB_INSERTION_LAST,
				},
			},
			Payload: &leapmuxv1.TabPayload{Kind: &leapmuxv1.TabPayload_Artifact{
				Artifact: testArtifactAddress(&publication),
			}},
		}, &created)
	require.Equal(t, "artifact-viewer", created.GetPublication().GetTab().GetTabId())

	payload, err := svc.TabPayloads.Get(t.Context(), owner.UserID.String(), "artifact-viewer")
	require.NoError(t, err)
	require.Empty(t, payload.GetWorkingDir())
	address := payload.GetArtifact()
	require.Equal(t, "artifact-viewer", address.GetSource().GetTabId())
	require.Equal(t, publication.GetRevision().GetRef().GetRevisionId(), address.GetRef().GetRevisionId())

	req := &leapmuxv1.GetArtifactRequest{Address: address, Representation: leapmuxv1.ArtifactRepresentation_ARTIFACT_REPRESENTATION_SOURCE}
	refused := callArtifactRPC(t, dispatcher, owner, leapmuxv1connect.WorkerTabServiceCloseTabProcedure,
		&leapmuxv1.CloseTabRequest{Tab: &leapmuxv1.TabIdent{TabId: "artifact-viewer", TabType: leapmuxv1.TabType_TAB_TYPE_FILE}}, nil)
	require.Len(t, refused.errors, 1)
	require.EqualValues(t, codes.PermissionDenied, refused.errors[0].code)
	var cleaned leapmuxv1.CleanupWorkspaceResponse
	callArtifactRPC(t, dispatcher, owner, leapmuxv1connect.WorkerTabServiceCleanupWorkspaceProcedure,
		&leapmuxv1.CleanupWorkspaceRequest{Tabs: []*leapmuxv1.TabIdent{
			{TabId: "artifact-viewer", TabType: leapmuxv1.TabType_TAB_TYPE_ARTIFACT},
		}}, &cleaned)
	body, err := svc.getArtifact(t.Context(), owner, req, nil)
	require.NoError(t, err)
	require.Equal(t, []byte{0, 255}, body.GetChunk())

	proof := &leapmuxv1.CheckArtifactViewerRevocationsResponse{
		WorkerId: svc.WorkerID, OwnerUserId: owner.UserID.String(), ConfirmedTabIds: []string{"artifact-viewer"},
	}
	stale := svc.owner.Load()
	svc.ApplyWorkerIdentity(&leapmuxv1.WorkerIdentity{RegisteredBy: owner.UserID.String(), RegisteredByUsername: "updated"})
	require.Error(t, svc.applyArtifactViewerProofs(t.Context(), stale, proof, map[string]leapmuxv1.TabType{"artifact-viewer": leapmuxv1.TabType_TAB_TYPE_ARTIFACT}))
	_, err = svc.getArtifact(t.Context(), owner, req, nil)
	require.NoError(t, err)

	require.NoError(t, svc.applyArtifactViewerProofs(t.Context(), svc.owner.Load(), proof, map[string]leapmuxv1.TabType{"artifact-viewer": leapmuxv1.TabType_TAB_TYPE_ARTIFACT}))
	_, err = svc.getArtifact(t.Context(), owner, req, nil)
	require.ErrorIs(t, err, errArtifactNotFound)
	// The periodic cleaner owns bytes. Removing the viewer does not collect
	// the revision, and the original message remains an authorized source.
	remaining, err := svc.getArtifact(t.Context(), owner, &leapmuxv1.GetArtifactRequest{
		Address: testArtifactAddress(&publication), Representation: leapmuxv1.ArtifactRepresentation_ARTIFACT_REPRESENTATION_SOURCE,
	}, nil)
	require.NoError(t, err)
	require.Equal(t, []byte{0, 255}, remaining.GetChunk())
}

// The Hub confirms tab IDs only, and the status of a tab uses the tab type as a key.
// The Worker must therefore close each viewer as the type that it stored, or the
// status of a group viewer stays in memory after the tab is gone.
func TestArtifactViewerReconcileClosesEachViewerAsItsStoredType(t *testing.T) {
	t.Parallel()
	f := newGroupFixture(t)
	published := f.publish(t, f.tabA, &leapmuxv1.ArtifactGroupBatch{Title: "Report", Items: []*leapmuxv1.ArtifactGroupItemInput{groupItem("a.md", "# A")}})
	library := libraryGroup(published.GetGroup().GetGroupId())
	for _, tabID := range []string{"group-closed", "group-open"} {
		callArtifactRPC(t, f.dispatcher, f.direct, leapmuxv1connect.WorkerPrivateServiceRegisterTabPayloadProcedure,
			openGroupViewer(tabID, library), &leapmuxv1.RegisterTabPayloadResponse{})
	}
	pinArtifactForTest(t, f.svc, f.dispatcher, f.direct, "leaf-closed", &leapmuxv1.ArtifactAddress{
		Ref: published.GetItems()[0].GetView().GetRevision().GetRef(), Source: artifactLibrarySource(),
	})
	statusKeys := map[string]ownedTabKey{}
	for tabID, kind := range map[string]leapmuxv1.TabType{
		"group-closed": leapmuxv1.TabType_TAB_TYPE_ARTIFACT_GROUP, "group-open": leapmuxv1.TabType_TAB_TYPE_ARTIFACT_GROUP,
		"leaf-closed": leapmuxv1.TabType_TAB_TYPE_ARTIFACT,
	} {
		key := newOwnedTabKey(kind, tabID, f.direct.UserID.String())
		_, err := f.svc.TabStatuses.set(key, f.direct.UserID, defaultTabStatusKey, &leapmuxv1.TabStatus{Text: "Reviewing"}, f.svc.TabStatuses.currentCloseEpoch())
		require.NoError(t, err)
		require.NotNil(t, f.svc.TabStatuses.get(key), tabID)
		statusKeys[tabID] = key
	}
	events := subscribeTestPrivateEvents(t, f.svc.PrivateEvents, f.direct.UserID, leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_TAB_PAYLOADS)

	require.NoError(t, f.svc.reconcileArtifactViewers(t.Context(), func(_ context.Context, asked []string, apply func(*leapmuxv1.CheckArtifactViewerRevocationsResponse) error) error {
		assert.ElementsMatch(t, []string{"group-closed", "group-open", "leaf-closed"}, asked)
		return apply(&leapmuxv1.CheckArtifactViewerRevocationsResponse{
			WorkerId: f.svc.WorkerID, OwnerUserId: f.direct.UserID.String(), ConfirmedTabIds: []string{"group-closed", "leaf-closed"},
		})
	}))

	revoked := map[string]leapmuxv1.TabType{}
	for range 2 {
		event := testutil.Receive(t, events, "the event of a closed viewer").GetStateUpdate().GetTabPayloadRevoked()
		revoked[event.GetTabId()] = event.GetTabType()
	}
	assert.Equal(t, map[string]leapmuxv1.TabType{
		"group-closed": leapmuxv1.TabType_TAB_TYPE_ARTIFACT_GROUP, "leaf-closed": leapmuxv1.TabType_TAB_TYPE_ARTIFACT,
	}, revoked)
	owner := f.direct.UserID.String()
	for _, closed := range []string{"group-closed", "leaf-closed"} {
		_, err := f.svc.TabPayloads.TabTypeOf(t.Context(), owner, closed)
		require.ErrorIs(t, err, ErrTabPayloadNotFound, closed)
		assert.Nil(t, f.svc.TabStatuses.get(statusKeys[closed]), "the status of %s", closed)
	}
	assert.NotNil(t, f.svc.TabStatuses.get(statusKeys["group-open"]))
	kind, err := f.svc.TabPayloads.TabTypeOf(t.Context(), owner, "group-open")
	require.NoError(t, err)
	assert.Equal(t, leapmuxv1.TabType_TAB_TYPE_ARTIFACT_GROUP, kind)
	assertArtifactTableCounts(t, f.svc, map[string]int{"artifact_group_tab_refs": 1, "artifact_tab_refs": 0})
}

// Reconciliation reads the viewers of the Worker owner. Before the Hub
// delivers an owner, or with a blank one, it must read no row and ask the Hub
// nothing.
func TestArtifactViewerReconcileRequiresAnOwner(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		owner   func(svc *Service) *workerOwner
		refuses bool
	}{
		{name: "no owner", owner: func(*Service) *workerOwner { return nil }, refuses: true},
		{name: "blank owner", owner: func(*Service) *workerOwner { return &workerOwner{} }, refuses: true},
		// Control: a delivered owner with no viewers reconciles without error.
		{name: "delivered owner", owner: func(svc *Service) *workerOwner { return svc.owner.Load() }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			svc, _, _ := setupTestService(t)
			svc.owner.Store(tc.owner(svc))
			checked := false
			err := svc.reconcileArtifactViewers(t.Context(), func(context.Context, []string, func(*leapmuxv1.CheckArtifactViewerRevocationsResponse) error) error {
				checked = true
				return nil
			})
			require.False(t, checked, "no viewer is due, so the Hub is never asked")
			if tc.refuses {
				require.ErrorIs(t, err, errArtifactViewerReconcileOwner)
				return
			}
			require.NoError(t, err)
		})
	}
}

func TestOrphanReconcilerSkipsOpenArtifactGroupViewerTab(t *testing.T) {
	t.Parallel()
	f := newGroupFixture(t)
	ctx := t.Context()
	owner := f.direct.UserID.String()

	published := f.publish(t, f.tabA, &leapmuxv1.ArtifactGroupBatch{
		Title: "Report",
		Items: []*leapmuxv1.ArtifactGroupItemInput{groupItem("a.md", "# A")},
	})
	library := libraryGroup(published.GetGroup().GetGroupId())
	callArtifactRPC(t, f.dispatcher, f.direct, leapmuxv1connect.WorkerPrivateServiceRegisterTabPayloadProcedure,
		openGroupViewer("group-open", library), &leapmuxv1.RegisterTabPayloadResponse{})
	require.NoError(t, f.svc.TabPayloads.Register(ctx, RegisterTabPayloadParams{
		UserID:  owner,
		TabID:   "file-orphan",
		Payload: fileTabPayload(testutil.NativeAbsPath("/work/a.txt"), testutil.NativeAbsPath("/work")),
	}))

	var reaped []string
	rec := NewOrphanReconciler(f.svc.Queries, func(context.Context) (*leapmuxv1.ListOwnedTabsForWorkerResponse, error) {
		return &leapmuxv1.ListOwnedTabsForWorkerResponse{OwnerUserId: owner}, nil
	}, OrphanReconcilerOptions{
		TabGrace: -1,
		BeginTabReconciliation: fixedReconciliationPassWithArchive(func(tabType leapmuxv1.TabType, userID, tabID string) {
			reaped = append(reaped, tabID)
			if tabType == leapmuxv1.TabType_TAB_TYPE_FILE {
				_ = f.svc.TabPayloads.RevokeRow(ctx, userID, tabID)
			}
		}, ignoreHarnessArchiveState),
		ResumeAgents:           func([]string) {},
		ListOpenQuakeTerminals: func() []QuakeTerminal { return nil },
	})

	require.True(t, runOnce(ctx, rec), "the orphan pass must converge")
	assert.Contains(t, reaped, "file-orphan", "OrphanReconciler must reap absent non-viewer payload tabs")
	assert.NotContains(t, reaped, "group-open", "OrphanReconciler must skip TAB_TYPE_ARTIFACT_GROUP")

	_, err := f.svc.TabPayloads.TabTypeOf(ctx, owner, "file-orphan")
	require.ErrorIs(t, err, ErrTabPayloadNotFound)
	kind, err := f.svc.TabPayloads.TabTypeOf(ctx, owner, "group-open")
	require.NoError(t, err)
	assert.Equal(t, leapmuxv1.TabType_TAB_TYPE_ARTIFACT_GROUP, kind)
	assertArtifactTableCounts(t, f.svc, map[string]int{"artifact_group_tab_refs": 1})
}
