package service

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/authscope"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/channel"
)

func artifactRelay(t *testing.T, svc *Service) channel.Caller {
	t.Helper()
	return channel.Caller{
		UserID: svc.RegisteredBy(), Scopes: authscope.DelegationCeiling(),
		Origin: channel.CallerOriginRelay, RelayWorkerID: "other-worker",
		ChannelLifetime: channel.NewChannelLifetime(t.Context()), SourceTabID: "remote-tab",
	}
}

func TestArtifactRelayReadsActiveRevisionsAndChangesVisibility(t *testing.T) {
	t.Parallel()
	f := newArchiveFixture(t)
	f.archive(t, "tab-b")
	caller := artifactRelay(t, f.svc)
	caller.Agents = []channel.CallingAgent{{ID: caller.SourceTabID, Provider: leapmuxv1.AgentProvider_AGENT_PROVIDER_CODEX}}
	listed := f.list(t, caller, &leapmuxv1.ListArtifactsRequest{})
	require.Len(t, listed, 1)
	assert.Equal(t, "Original plan", listed[0].GetLatest().GetRevision().GetTitle())
	assert.Equal(t, []uint64{1}, f.revisions(t, caller))
	assert.Equal(t, []byte("# v1"), readArtifactTestSource(t, f.dispatcher, caller, f.libraryV1).GetChunk())
	f.assertDenied(t, caller, f.library)

	id := f.libraryV1.GetRef().GetArtifactId()
	callArtifactRPC(t, f.dispatcher, caller, leapmuxv1connect.WorkerArtifactServiceHideArtifactProcedure,
		&leapmuxv1.HideArtifactRequest{ArtifactId: id}, &leapmuxv1.HideArtifactResponse{})
	assert.Empty(t, f.list(t, f.direct, &leapmuxv1.ListArtifactsRequest{}))
	callArtifactRPC(t, f.dispatcher, caller, leapmuxv1connect.WorkerArtifactServiceUnhideArtifactProcedure,
		&leapmuxv1.UnhideArtifactRequest{ArtifactId: id}, &leapmuxv1.UnhideArtifactResponse{})
	require.Len(t, f.list(t, f.direct, &leapmuxv1.ListArtifactsRequest{}), 1)
}

func TestArtifactRelayAccessesGroups(t *testing.T) {
	t.Parallel()
	f := newGroupFixture(t)
	group := f.publish(t, f.tabA, &leapmuxv1.ArtifactGroupBatch{
		Title: "Plan", Items: []*leapmuxv1.ArtifactGroupItemInput{groupItem("plan.md", "# Plan")},
	}).GetGroup()
	id := group.GetGroupId()
	address := libraryGroup(id)
	caller := artifactRelay(t, f.svc)
	assert.Equal(t, []string{id}, entryIDs(f.catalog(t, caller, &leapmuxv1.ListArtifactsRequest{}).GetEntries()))
	assert.Equal(t, []string{"plan.md"}, nodePaths(f.tree(t, caller, address).GetNodes()))
	_, data := f.download(t, caller, address, 64)
	assert.Equal(t, "# Plan", unzip(t, data)["plan.md"])

	callArtifactRPC(t, f.dispatcher, caller, leapmuxv1connect.WorkerArtifactServiceUpdateArtifactGroupProcedure,
		&leapmuxv1.UpdateArtifactGroupRequest{GroupId: id, Title: new("Reviewed")}, &leapmuxv1.ArtifactGroupSummary{})
	assert.Equal(t, "Reviewed", f.groupRow(t, id).Title)
	callArtifactRPC(t, f.dispatcher, caller, leapmuxv1connect.WorkerArtifactServiceHideArtifactGroupProcedure,
		&leapmuxv1.HideArtifactGroupRequest{GroupId: id}, &leapmuxv1.HideArtifactGroupResponse{})
	assert.True(t, f.groupRow(t, id).HiddenFromLibraryAt.Valid)
	callArtifactRPC(t, f.dispatcher, caller, leapmuxv1connect.WorkerArtifactServiceUnhideArtifactGroupProcedure,
		&leapmuxv1.UnhideArtifactGroupRequest{GroupId: id}, &leapmuxv1.UnhideArtifactGroupResponse{})
	assert.False(t, f.groupRow(t, id).HiddenFromLibraryAt.Valid)

	f.exec(t, "UPDATE terminals SET workspace_archived = 1 WHERE id = 'tab-a'")
	assert.Empty(t, f.catalog(t, caller, &leapmuxv1.ListArtifactsRequest{}).GetEntries())
	f.refuse(t, caller, groupTreeProcedure, &leapmuxv1.GetArtifactGroupTreeRequest{Address: address}, codes.PermissionDenied, "archived group")
	f.refuse(t, caller, groupArchiveProcedure, &leapmuxv1.GetArtifactGroupArchiveRequest{Address: address}, codes.PermissionDenied, "cached archive")
}

func TestArtifactRelayRequiresLiveOwnerTabAndKeepsPublicationLocal(t *testing.T) {
	t.Parallel()
	f := newGroupFixture(t)
	ended, cancel := context.WithCancel(t.Context())
	cancel()
	for label, change := range map[string]func(*channel.Caller){
		"missing channel":        func(c *channel.Caller) { c.ChannelLifetime = nil },
		"closed channel":         func(c *channel.Caller) { c.ChannelLifetime = channel.NewChannelLifetime(ended) },
		"another user":           func(c *channel.Caller) { c.UserID = userid.MustNew("other-user") },
		"missing Worker":         func(c *channel.Caller) { c.RelayWorkerID = "" },
		"missing tab":            func(c *channel.Caller) { c.SourceTabID = "" },
		"missing scope":          func(c *channel.Caller) { c.Scopes = authscope.ScopeSet{} },
		"missing relay identity": func(c *channel.Caller) { c.Origin = channel.CallerOriginDirect },
	} {
		caller := artifactRelay(t, f.svc)
		change(&caller)
		f.refuse(t, caller, leapmuxv1connect.WorkerArtifactServiceListArtifactsProcedure, &leapmuxv1.ListArtifactsRequest{}, codes.PermissionDenied, label)
	}
	caller := artifactRelay(t, f.svc)
	for procedure, req := range map[string]proto.Message{
		leapmuxv1connect.WorkerArtifactServicePublishArtifactProcedure: artifactIdentityPublishRequest(),
		groupStageProcedure: startGroupUpload(1, make([]byte, 32)),
		groupPublishProcedure: groupBatchRequest(&leapmuxv1.ArtifactGroupBatch{
			RequestId: "remote", Title: "Remote", Items: []*leapmuxv1.ArtifactGroupItemInput{groupItem("file.md", "# File")},
		}),
	} {
		f.refuse(t, caller, procedure, req, codes.PermissionDenied, procedure)
	}
}

func TestArtifactRelayVerifiesLaunchAndWorkspaceAtSource(t *testing.T) {
	t.Parallel()
	f := newGroupFixture(t)
	for _, caller := range []channel.Caller{f.agent, f.tabA} {
		require.Nil(t, f.svc.ArtifactRelayRefusal(t.Context(), caller))
		stale := caller
		stale.ControlLaunchID = "retired"
		require.NotNil(t, f.svc.ArtifactRelayRefusal(t.Context(), stale))
	}
	f.exec(t, "UPDATE agents SET workspace_archived = 1 WHERE id = ?", f.agent.SourceTabID)
	f.exec(t, "UPDATE terminals SET workspace_archived = 1 WHERE id = ?", f.tabA.SourceTabID)
	foreign := f.tabB
	foreign.UserID = userid.MustNew("another-owner")
	for _, caller := range []channel.Caller{f.agent, f.tabA, foreign, channel.LocalIPCCaller(f.direct.UserID)} {
		refusal := f.svc.ArtifactRelayRefusal(t.Context(), caller)
		require.NotNil(t, refusal)
		assert.EqualValues(t, codes.PermissionDenied, refusal.Code)
	}
	require.Nil(t, f.svc.ArtifactRelayRefusal(t.Context(), f.tabB))

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	require.EqualValues(t, codes.Canceled, f.svc.ArtifactRelayRefusal(ctx, f.tabB).Code)
}
