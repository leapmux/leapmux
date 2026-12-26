package service

import (
	"context"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/util/testutil"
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
	done := subscribeReady(t, subCtx, svc.PrivateEvents, owner.UserID.String(), PrivateSubscribeOptions{}, func(evt *leapmuxv1.WorkerPrivateEvent) error {
		subCh <- evt
		return nil
	})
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
	registered := evt.GetStateUpdate().GetTabPayloadRegistered()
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
		Payload: fileTabPayload(filepath.Join(t.TempDir(), "demo.txt"), ""),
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
			requireRejection(t, w, codes.InvalidArgument)
		})
	}

	// Direct caller without SCOPE_ARTIFACT_WRITE -> PermissionDenied.
	readOnlyOwner := owner
	readOnlyOwner.Scopes = mustScopes("artifact:read")
	w := callArtifactRPC(t, dispatcher, readOnlyOwner, proc, &leapmuxv1.UpdateArtifactTabRevisionRequest{
		TabId:   tabID,
		Address: testArtifactAddress(&famA2),
	}, nil)
	requireRejection(t, w, codes.PermissionDenied)

	// Non-direct IPC caller -> PermissionDenied.
	w = callArtifactRPC(t, dispatcher, publisher, proc, &leapmuxv1.UpdateArtifactTabRevisionRequest{
		TabId:   tabID,
		Address: testArtifactAddress(&famA2),
	}, nil)
	requireRejection(t, w, codes.PermissionDenied)

	// Missing tab -> NotFound.
	w = callArtifactRPC(t, dispatcher, owner, proc, &leapmuxv1.UpdateArtifactTabRevisionRequest{
		TabId:   "missing-tab",
		Address: testArtifactAddress(&famA2),
	}, nil)
	requireRejection(t, w, codes.NotFound)

	// Non-artifact tab -> FailedPrecondition.
	w = callArtifactRPC(t, dispatcher, owner, proc, &leapmuxv1.UpdateArtifactTabRevisionRequest{
		TabId:   fileTabID,
		Address: testArtifactAddress(&famA2),
	}, nil)
	requireRejection(t, w, codes.FailedPrecondition)

	// Different artifact family -> FailedPrecondition.
	w = callArtifactRPC(t, dispatcher, owner, proc, &leapmuxv1.UpdateArtifactTabRevisionRequest{
		TabId:   tabID,
		Address: testArtifactAddress(&famB1),
	}, nil)
	requireRejection(t, w, codes.FailedPrecondition)

	// Nonexistent revision in same family -> NotFound.
	w = callArtifactRPC(t, dispatcher, owner, proc, &leapmuxv1.UpdateArtifactTabRevisionRequest{
		TabId: tabID,
		Address: &leapmuxv1.ArtifactAddress{
			Ref: &leapmuxv1.ArtifactRef{
				ArtifactId: famA1.GetRevision().GetRef().GetArtifactId(),
				RevisionId: "no-such-revision",
			},
			Source: artifactTabSource(tabID),
		},
	}, nil)
	requireRejection(t, w, codes.NotFound)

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
	requireRejection(t, w, codes.PermissionDenied)
}

func TestUpdateArtifactTabRevisionAcquiresTabPayloadPublishLock(t *testing.T) {
	t.Parallel()
	svc, dispatcher, publisher, _ := artifactPublicationFixture(t)
	owner := artifactTestCaller(t, svc)
	publish := func(requestID string, base *leapmuxv1.ArtifactAddress) *leapmuxv1.ArtifactRevisionView {
		var view leapmuxv1.ArtifactRevisionView
		callArtifactRPC(t, dispatcher, publisher, leapmuxv1connect.WorkerArtifactServicePublishArtifactProcedure,
			&leapmuxv1.PublishArtifactRequest{
				RequestId: requestID, Kind: leapmuxv1.ArtifactKind_ARTIFACT_KIND_MARKDOWN,
				Title: requestID, Base: base, Source: []byte(requestID),
			}, &view)
		return &view
	}
	v1 := publish("rev-1", nil)
	v2 := publish("rev-2", testArtifactAddress(v1))
	const tabID = "locked-viewer"
	pinArtifactForTest(t, svc, dispatcher, owner, tabID, testArtifactAddress(v1))

	events := make(chan *leapmuxv1.TabPayloadRegistered, 8)
	subCtx, cancelSub := context.WithCancel(t.Context())
	done := subscribeReady(t, subCtx, svc.PrivateEvents, owner.UserID.String(), PrivateSubscribeOptions{}, func(evt *leapmuxv1.WorkerPrivateEvent) error {
		if registered := evt.GetStateUpdate().GetTabPayloadRegistered(); registered != nil {
			events <- registered
		}
		return nil
	})
	t.Cleanup(func() { cancelSub(); <-done })

	unlock := sync.OnceFunc(svc.PrivateEvents.LockEntityPublish(leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_TAB_PAYLOADS, tabID))
	defer unlock()
	result := make(chan error, 1)
	go func() {
		_, err := svc.updateArtifactTabRevision(t.Context(), owner, &leapmuxv1.UpdateArtifactTabRevisionRequest{
			TabId: tabID, Address: testArtifactAddress(v2),
		}, nil)
		result <- err
	}()
	select {
	case err := <-result:
		t.Fatalf("the update finished while another publisher held the lock: %v", err)
	case <-events:
		t.Fatal("the update published while another publisher held the lock")
	case <-time.After(50 * time.Millisecond):
	}
	stored, err := svc.TabPayloads.Get(t.Context(), owner.UserID.String(), tabID)
	require.NoError(t, err)
	assert.Equal(t, v1.GetRevision().GetRef().GetRevisionId(), stored.GetArtifact().GetRef().GetRevisionId(),
		"the row must not change before the publish lock is free")
	unlock()
	require.NoError(t, testutil.Receive(t, result, "the update after the lock is free"))
	registered := testutil.Receive(t, events, "the event of the update")
	assert.Equal(t, v2.GetRevision().GetRef().GetRevisionId(), registered.GetPayload().GetArtifact().GetRef().GetRevisionId())
}
