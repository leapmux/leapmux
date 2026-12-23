package service

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/channel"
)

// artifactTabDetailsFixture holds an artifact with two versions that an agent
// published, and an artifact that the user published without an agent.
type artifactTabDetailsFixture struct {
	svc           *Service
	dispatcher    *testServiceDispatcher
	owner         channel.Caller
	agentID       string
	first, second *leapmuxv1.ArtifactAddress
	noOrigin      *leapmuxv1.ArtifactAddress
}

func newArtifactTabDetailsFixture(t *testing.T) *artifactTabDetailsFixture {
	t.Helper()
	svc, dispatcher, publisher, _ := artifactPublicationFixture(t)
	f := &artifactTabDetailsFixture{
		svc: svc, dispatcher: dispatcher, owner: artifactTestCaller(t, svc), agentID: publisher.SourceTabID,
	}
	publish := func(caller channel.Caller, request *leapmuxv1.PublishArtifactRequest) *leapmuxv1.ArtifactAddress {
		request.Kind = leapmuxv1.ArtifactKind_ARTIFACT_KIND_MARKDOWN
		request.Source = []byte(request.GetTitle())
		var view leapmuxv1.ArtifactRevisionView
		callArtifactRPC(t, dispatcher, caller, leapmuxv1connect.WorkerArtifactServicePublishArtifactProcedure, request, &view)
		return testArtifactAddress(&view)
	}
	f.first = publish(publisher, &leapmuxv1.PublishArtifactRequest{RequestId: "v1", Title: "Draft"})
	f.second = publish(publisher, &leapmuxv1.PublishArtifactRequest{RequestId: "v2", Title: "Final", Base: f.first})
	f.noOrigin = publish(f.owner, &leapmuxv1.PublishArtifactRequest{RequestId: "user", Title: "By the user"})
	return f
}

func (f *artifactTabDetailsFixture) openViewer(t *testing.T, tabID string, address *leapmuxv1.ArtifactAddress) {
	t.Helper()
	callArtifactRPC(t, f.dispatcher, f.owner, leapmuxv1connect.WorkerPrivateServiceRegisterTabPayloadProcedure,
		artifactViewerCreation(creationIntent(tabID), address), &leapmuxv1.RegisterTabPayloadResponse{})
}

func assertArtifactTabDetails(t *testing.T, details *leapmuxv1.ArtifactTabDetails, title string, ordinal uint64, agentID string) {
	t.Helper()
	require.NotNil(t, details)
	assert.Equal(t, title, details.GetTitle())
	assert.Equal(t, ordinal, details.GetOrdinal())
	assert.Equal(t, agentID, details.GetOriginAgentId())
}

func TestArtifactTabDetails_AccompanyEachLiveEvent(t *testing.T) {
	t.Parallel()
	f := newArtifactTabDetailsFixture(t)
	events := subscribeTestPrivateEvents(t, f.svc.PrivateEvents, f.owner.UserID,
		leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_TAB_PAYLOADS)

	f.openViewer(t, "viewer", f.first)
	created := testutil.Receive(t, events, "the event of the new viewer").GetStateUpdate().GetTabPayloadRegistered()
	assertArtifactTabDetails(t, created.GetArtifactDetails(), "Draft", 1, f.agentID)

	// A version switch by one client must relabel the tab on every client.
	callArtifactRPC(t, f.dispatcher, f.owner, leapmuxv1connect.WorkerArtifactServiceUpdateArtifactTabRevisionProcedure,
		&leapmuxv1.UpdateArtifactTabRevisionRequest{TabId: "viewer", Address: f.second}, &leapmuxv1.UpdateArtifactTabRevisionResponse{})
	switched := testutil.Receive(t, events, "the event of the version switch").GetStateUpdate().GetTabPayloadRegistered()
	assert.Equal(t, f.second.GetRef().GetRevisionId(), switched.GetPayload().GetArtifact().GetRef().GetRevisionId())
	assertArtifactTabDetails(t, switched.GetArtifactDetails(), "Final", 2, f.agentID)
}

func TestArtifactTabDetails_AccompanyEachPayloadOfTheBootstrap(t *testing.T) {
	t.Parallel()
	f := newArtifactTabDetailsFixture(t)
	f.openViewer(t, "viewer-first", f.first)
	f.openViewer(t, "viewer-second", f.second)
	f.openViewer(t, "viewer-second-again", f.second)
	f.openViewer(t, "viewer-no-origin", f.noOrigin)
	require.NoError(t, f.svc.TabPayloads.Register(t.Context(), RegisterTabPayloadParams{
		UserID: f.owner.UserID.String(), TabID: "file",
		Payload: fileTabPayload(filepath.Join(t.TempDir(), "a.txt"), ""),
	}))

	updates, err := f.svc.TabPayloads.SnapshotForOwner(t.Context(), f.owner.UserID)
	require.NoError(t, err)
	byTab := map[string]*leapmuxv1.TabPayloadRegistered{}
	for _, update := range updates {
		byTab[update.GetTabPayloadRegistered().GetTabId()] = update.GetTabPayloadRegistered()
	}
	require.Len(t, byTab, 5)
	assertArtifactTabDetails(t, byTab["viewer-first"].GetArtifactDetails(), "Draft", 1, f.agentID)
	assertArtifactTabDetails(t, byTab["viewer-second"].GetArtifactDetails(), "Final", 2, f.agentID)
	assertArtifactTabDetails(t, byTab["viewer-second-again"].GetArtifactDetails(), "Final", 2, f.agentID)
	assertArtifactTabDetails(t, byTab["viewer-no-origin"].GetArtifactDetails(), "By the user", 1, "")
	assert.Nil(t, byTab["file"].GetArtifactDetails())
}

func TestArtifactTabDetails_AccompanyGetTabPayload(t *testing.T) {
	t.Parallel()
	f := newArtifactTabDetailsFixture(t)
	f.openViewer(t, "viewer", f.second)
	require.NoError(t, f.svc.TabPayloads.Register(t.Context(), RegisterTabPayloadParams{
		UserID: f.owner.UserID.String(), TabID: "file",
		Payload: fileTabPayload(filepath.Join(t.TempDir(), "a.txt"), ""),
	}))

	var viewer, file leapmuxv1.GetTabPayloadResponse
	for tabID, response := range map[string]*leapmuxv1.GetTabPayloadResponse{"viewer": &viewer, "file": &file} {
		callArtifactRPC(t, f.dispatcher, f.owner, leapmuxv1connect.WorkerPrivateServiceGetTabPayloadProcedure,
			&leapmuxv1.GetTabPayloadRequest{TabId: tabID}, response)
	}
	assertArtifactTabDetails(t, viewer.GetArtifactDetails(), "Final", 2, f.agentID)
	assert.NotNil(t, file.GetPayload().GetFile())
	assert.Nil(t, file.GetArtifactDetails())
}

// The titles of an artifact belong to its owner, so a payload that addresses
// another user's revision must not reveal them.
func TestArtifactTabDetails_BindTheOwner(t *testing.T) {
	t.Parallel()
	f := newArtifactTabDetailsFixture(t)
	payload := &leapmuxv1.TabPayload{Kind: &leapmuxv1.TabPayload_Artifact{Artifact: f.first}}

	mine, err := f.svc.TabPayloads.artifactDetails(t.Context(), f.owner.UserID, payload)
	require.NoError(t, err)
	require.Len(t, mine, 1)

	theirs, err := f.svc.TabPayloads.artifactDetails(t.Context(), userid.MustNew("other-user"), payload)
	require.NoError(t, err)
	assert.Empty(t, theirs)

	_, err = f.svc.TabPayloads.artifactDetails(t.Context(), userid.UserID{}, payload)
	assert.ErrorIs(t, err, errArtifactAccess)
}

// The payload opens the tab, so a failed read of its details must not hold the
// payload back.
func TestArtifactTabDetails_FailureStillPublishesThePayload(t *testing.T) {
	t.Parallel()
	f := newArtifactTabDetailsFixture(t)
	events := subscribeTestPrivateEvents(t, f.svc.PrivateEvents, f.owner.UserID,
		leapmuxv1.WorkerStateDomain_WORKER_STATE_DOMAIN_TAB_PAYLOADS)
	require.NoError(t, f.svc.DB.Close())

	f.svc.TabPayloads.publishRegistered(f.owner.UserID, "viewer",
		&leapmuxv1.TabPayload{Kind: &leapmuxv1.TabPayload_Artifact{Artifact: f.first}})

	registered := testutil.Receive(t, events, "the payload without its details").GetStateUpdate().GetTabPayloadRegistered()
	assert.Equal(t, "viewer", registered.GetTabId())
	assert.Equal(t, f.first.GetRef().GetRevisionId(), registered.GetPayload().GetArtifact().GetRef().GetRevisionId())
	assert.Nil(t, registered.GetArtifactDetails())
}
