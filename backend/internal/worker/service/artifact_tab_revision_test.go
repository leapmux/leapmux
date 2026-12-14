package service

import (
	"context"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/util/userid"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
)

func TestUpdateArtifactTabRevisionSwitchesInPlaceAndPublishesEvent(t *testing.T) {
	t.Parallel()
	svc, dispatcher, publisher, _ := artifactPublicationFixture(t)
	owner := artifactTestCaller(t, svc)

	var v1, v2 leapmuxv1.ArtifactRevisionView
	callArtifactRPC(t, dispatcher, publisher, leapmuxv1connect.WorkerArtifactServicePublishArtifactProcedure,
		&leapmuxv1.PublishArtifactRequest{
			RequestId: "rev-1",
			Kind:      leapmuxv1.ArtifactKind_ARTIFACT_KIND_MARKDOWN,
			Title:     "Spec",
			Source:    []byte("version 1"),
		}, &v1)
	callArtifactRPC(t, dispatcher, publisher, leapmuxv1connect.WorkerArtifactServicePublishArtifactProcedure,
		&leapmuxv1.PublishArtifactRequest{
			RequestId: "rev-2",
			Kind:      leapmuxv1.ArtifactKind_ARTIFACT_KIND_MARKDOWN,
			Title:     "Spec",
			Base:      testArtifactAddress(&v1),
			Source:    []byte("version 2"),
		}, &v2)

	const tabID = "viewer-1"
	callArtifactRPC(t, dispatcher, owner, leapmuxv1connect.WorkerPrivateServiceRegisterTabPayloadProcedure,
		artifactViewerCreation(creationIntent(tabID), testArtifactAddress(&v1)),
		&leapmuxv1.RegisterTabPayloadResponse{})

	subCtx, cancelSub := context.WithCancel(t.Context())
	subCh := make(chan *leapmuxv1.WorkerPrivateEvent, 8)
	ready, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		var once sync.Once
		_ = svc.PrivateEvents.SnapshotAndSubscribe(subCtx, owner.UserID, nil,
			func(context.Context, userid.UserID) []*leapmuxv1.WorkerPrivateEvent {
				once.Do(func() { close(ready) })
				return nil
			},
			func(_ context.Context, evt *leapmuxv1.WorkerPrivateEvent) error {
				subCh <- evt
				return nil
			})
	}()
	<-ready
	t.Cleanup(func() { cancelSub(); <-done })

	// Switch using a library-sourced address; Worker must canonicalize Source to tabId.
	v2LibraryAddr := &leapmuxv1.ArtifactAddress{
		Ref:    v2.GetRevision().GetRef(),
		Source: artifactLibrarySource(),
	}
	var resp leapmuxv1.UpdateArtifactTabRevisionResponse
	callArtifactRPC(t, dispatcher, owner, leapmuxv1connect.WorkerArtifactServiceUpdateArtifactTabRevisionProcedure,
		&leapmuxv1.UpdateArtifactTabRevisionRequest{
			TabId:   tabID,
			Address: v2LibraryAddr,
		}, &resp)

	require.Equal(t, v2.GetRevision().GetRef().GetArtifactId(), resp.GetAddress().GetRef().GetArtifactId())
	require.Equal(t, v2.GetRevision().GetRef().GetRevisionId(), resp.GetAddress().GetRef().GetRevisionId())
	require.Equal(t, tabID, resp.GetAddress().GetSource().GetTabId())

	stored, err := svc.TabPayloads.Get(t.Context(), owner.UserID.String(), tabID)
	require.NoError(t, err)
	require.Equal(t, v2.GetRevision().GetRef().GetRevisionId(), stored.GetArtifact().GetRef().GetRevisionId())
	require.Equal(t, tabID, stored.GetArtifact().GetSource().GetTabId())

	refRow, err := svc.Queries.GetArtifactTabAccess(t.Context(), db.GetArtifactTabAccessParams{
		UserID:     owner.UserID.String(),
		TabID:      tabID,
		ArtifactID: v2.GetRevision().GetRef().GetArtifactId(),
	})
	require.NoError(t, err)
	require.Equal(t, v2.GetRevision().GetRef().GetRevisionId(), refRow.RevisionID)

	evt := <-subCh
	registered := evt.GetTabPayloadRegistered()
	require.NotNil(t, registered)
	assert.Equal(t, tabID, registered.GetTabId())
	assert.Equal(t, v2.GetRevision().GetRef().GetRevisionId(), registered.GetPayload().GetArtifact().GetRef().GetRevisionId())
	assert.Equal(t, tabID, registered.GetPayload().GetArtifact().GetSource().GetTabId())

	// Repeating the same revision is a no-op and emits no duplicate event.
	var sameResp leapmuxv1.UpdateArtifactTabRevisionResponse
	callArtifactRPC(t, dispatcher, owner, leapmuxv1connect.WorkerArtifactServiceUpdateArtifactTabRevisionProcedure,
		&leapmuxv1.UpdateArtifactTabRevisionRequest{
			TabId:   tabID,
			Address: resp.GetAddress(),
		}, &sameResp)
	assert.Equal(t, v2.GetRevision().GetRef().GetRevisionId(), sameResp.GetAddress().GetRef().GetRevisionId())
	select {
	case extra := <-subCh:
		t.Fatalf("unexpected duplicate event for no-op revision switch: %v", extra)
	default:
	}

	// Reading through the updated canonical address serves revision 2 bytes.
	body, err := svc.getArtifact(t.Context(), owner, &leapmuxv1.GetArtifactRequest{
		Address:        resp.GetAddress(),
		Representation: leapmuxv1.ArtifactRepresentation_ARTIFACT_REPRESENTATION_SOURCE,
	}, nil)
	require.NoError(t, err)
	assert.Equal(t, []byte("version 2"), body.GetChunk())
}

func TestUpdateArtifactTabRevisionValidationAndGuards(t *testing.T) {
	t.Parallel()
	svc, dispatcher, publisher, _ := artifactPublicationFixture(t)
	owner := artifactTestCaller(t, svc)

	var famA1, famA2, famB1 leapmuxv1.ArtifactRevisionView
	callArtifactRPC(t, dispatcher, publisher, leapmuxv1connect.WorkerArtifactServicePublishArtifactProcedure,
		&leapmuxv1.PublishArtifactRequest{
			RequestId: "a1",
			Kind:      leapmuxv1.ArtifactKind_ARTIFACT_KIND_MARKDOWN,
			Title:     "Family A",
			Source:    []byte("A1"),
		}, &famA1)
	callArtifactRPC(t, dispatcher, publisher, leapmuxv1connect.WorkerArtifactServicePublishArtifactProcedure,
		&leapmuxv1.PublishArtifactRequest{
			RequestId: "a2",
			Kind:      leapmuxv1.ArtifactKind_ARTIFACT_KIND_MARKDOWN,
			Title:     "Family A",
			Base:      testArtifactAddress(&famA1),
			Source:    []byte("A2"),
		}, &famA2)
	callArtifactRPC(t, dispatcher, publisher, leapmuxv1connect.WorkerArtifactServicePublishArtifactProcedure,
		&leapmuxv1.PublishArtifactRequest{
			RequestId: "b1",
			Kind:      leapmuxv1.ArtifactKind_ARTIFACT_KIND_MARKDOWN,
			Title:     "Family B",
			Source:    []byte("B1"),
		}, &famB1)

	const tabID = "viewer-a"
	callArtifactRPC(t, dispatcher, owner, leapmuxv1connect.WorkerPrivateServiceRegisterTabPayloadProcedure,
		artifactViewerCreation(creationIntent(tabID), testArtifactAddress(&famA1)),
		&leapmuxv1.RegisterTabPayloadResponse{})

	const fileTabID = "file-tab-1"
	require.NoError(t, svc.TabPayloads.Register(t.Context(), RegisterTabPayloadParams{
		UserID:  owner.UserID.String(),
		TabID:   fileTabID,
		Payload: fileTabPayload("/tmp/demo.txt", ""),
	}))

	proc := leapmuxv1connect.WorkerArtifactServiceUpdateArtifactTabRevisionProcedure

	// Empty tab ID or missing artifact/revision ref -> InvalidArgument.
	for _, tc := range []struct {
		name string
		req  *leapmuxv1.UpdateArtifactTabRevisionRequest
	}{
		{
			name: "empty tab id",
			req:  &leapmuxv1.UpdateArtifactTabRevisionRequest{TabId: "", Address: testArtifactAddress(&famA2)},
		},
		{
			name: "missing artifact id",
			req: &leapmuxv1.UpdateArtifactTabRevisionRequest{
				TabId: tabID,
				Address: &leapmuxv1.ArtifactAddress{
					Ref:    &leapmuxv1.ArtifactRef{ArtifactId: "", RevisionId: famA2.GetRevision().GetRef().GetRevisionId()},
					Source: artifactLibrarySource(),
				},
			},
		},
		{
			name: "missing revision id",
			req: &leapmuxv1.UpdateArtifactTabRevisionRequest{
				TabId: tabID,
				Address: &leapmuxv1.ArtifactAddress{
					Ref:    &leapmuxv1.ArtifactRef{ArtifactId: famA1.GetRevision().GetRef().GetArtifactId(), RevisionId: ""},
					Source: artifactLibrarySource(),
				},
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := callArtifactRPC(t, dispatcher, owner, proc, tc.req, nil)
			require.Len(t, w.rejections(), 1)
			assert.EqualValues(t, codes.InvalidArgument, w.rejections()[0].code)
		})
	}

	// Direct caller without SCOPE_ARTIFACT_WRITE -> PermissionDenied.
	readOnlyOwner := owner
	readOnlyOwner.Scopes = mustScopes("artifact:read")
	w := callArtifactRPC(t, dispatcher, readOnlyOwner, proc, &leapmuxv1.UpdateArtifactTabRevisionRequest{
		TabId:   tabID,
		Address: testArtifactAddress(&famA2),
	}, nil)
	require.Len(t, w.rejections(), 1)
	assert.EqualValues(t, codes.PermissionDenied, w.rejections()[0].code)

	// Non-direct IPC caller -> PermissionDenied.
	w = callArtifactRPC(t, dispatcher, publisher, proc, &leapmuxv1.UpdateArtifactTabRevisionRequest{
		TabId:   tabID,
		Address: testArtifactAddress(&famA2),
	}, nil)
	require.Len(t, w.rejections(), 1)
	assert.EqualValues(t, codes.PermissionDenied, w.rejections()[0].code)

	// Missing tab -> NotFound.
	w = callArtifactRPC(t, dispatcher, owner, proc, &leapmuxv1.UpdateArtifactTabRevisionRequest{
		TabId:   "missing-tab",
		Address: testArtifactAddress(&famA2),
	}, nil)
	require.Len(t, w.rejections(), 1)
	assert.EqualValues(t, codes.NotFound, w.rejections()[0].code)

	// Non-artifact tab -> FailedPrecondition.
	w = callArtifactRPC(t, dispatcher, owner, proc, &leapmuxv1.UpdateArtifactTabRevisionRequest{
		TabId:   fileTabID,
		Address: testArtifactAddress(&famA2),
	}, nil)
	require.Len(t, w.rejections(), 1)
	assert.EqualValues(t, codes.FailedPrecondition, w.rejections()[0].code)

	// Different artifact family -> FailedPrecondition.
	w = callArtifactRPC(t, dispatcher, owner, proc, &leapmuxv1.UpdateArtifactTabRevisionRequest{
		TabId:   tabID,
		Address: testArtifactAddress(&famB1),
	}, nil)
	require.Len(t, w.rejections(), 1)
	assert.EqualValues(t, codes.FailedPrecondition, w.rejections()[0].code)

	// Nonexistent revision in same family -> NotFound.
	w = callArtifactRPC(t, dispatcher, owner, proc, &leapmuxv1.UpdateArtifactTabRevisionRequest{
		TabId: tabID,
		Address: &leapmuxv1.ArtifactAddress{
			Ref: &leapmuxv1.ArtifactRef{
				ArtifactId: famA1.GetRevision().GetRef().GetArtifactId(),
				RevisionId: "no-such-revision",
			},
			Source: &leapmuxv1.ArtifactSource{Reference: &leapmuxv1.ArtifactSource_TabId{TabId: tabID}},
		},
	}, nil)
	require.Len(t, w.rejections(), 1)
	assert.EqualValues(t, codes.NotFound, w.rejections()[0].code)

	// Archived workspace tab -> PermissionDenied.
	changed, err := svc.Queries.SetPayloadTabWorkspaceArchived(t.Context(), db.SetPayloadTabWorkspaceArchivedParams{
		WorkspaceArchived: true,
		UserID:            owner.UserID.String(),
		TabID:             tabID,
	})
	require.NoError(t, err)
	require.EqualValues(t, 1, changed)

	w = callArtifactRPC(t, dispatcher, owner, proc, &leapmuxv1.UpdateArtifactTabRevisionRequest{
		TabId:   tabID,
		Address: testArtifactAddress(&famA2),
	}, nil)
	require.Len(t, w.rejections(), 1)
	assert.EqualValues(t, codes.PermissionDenied, w.rejections()[0].code)
}
