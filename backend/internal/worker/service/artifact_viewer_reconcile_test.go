package service

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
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
	require.Error(t, svc.applyArtifactViewerProofs(t.Context(), stale, proof, []string{"artifact-viewer"}))
	_, err = svc.getArtifact(t.Context(), owner, req, nil)
	require.NoError(t, err)

	require.NoError(t, svc.applyArtifactViewerProofs(t.Context(), svc.owner.Load(), proof, []string{"artifact-viewer"}))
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
