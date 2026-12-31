package controlipc_test

import (
	"context"
	"testing"

	"connectrpc.com/connect/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"

	"github.com/leapmux/leapmux/channelwire"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/channel"
	"github.com/leapmux/leapmux/internal/worker/controlipc"
	"github.com/leapmux/leapmux/internal/worker/controlipc/controlipctest"
)

func TestArtifactRouterRefusesUnverifiedTabOnEveryRelayPath(t *testing.T) {
	t.Parallel()
	sibling := &fakeCrossWorker{}
	router := &controlipc.Router{WorkerID: "local", UserID: userid.MustNew("owner"), CrossWorker: sibling, CallSource: controlipctest.SourceOfToken}
	info := controlipc.TokenInfo{TabID: "tab", TabType: leapmuxv1.TabType_TAB_TYPE_AGENT}
	method := "worker." + leapmuxv1connect.WorkerArtifactServiceListArtifactsProcedure
	reply, err := router.CallInner(t.Context(), info, method, nil, "sibling")
	require.NoError(t, err)
	assert.EqualValues(t, codes.PermissionDenied, reply.GetError().GetCode())
	err = router.StreamInner(t.Context(), info, method, nil, "sibling", "", func(*leapmuxv1.InnerStreamMessage) error { return nil })
	assert.Equal(t, connect.CodePermissionDenied, connect.CodeOf(err))
	assert.Zero(t, sibling.calls)

	router.ArtifactRelayRefusal = func(_ context.Context, caller channel.Caller) *channelwire.RPCError {
		assert.Equal(t, info.TabID, caller.SourceTabID)
		assert.True(t, caller.IsLocalIPC())
		return &channelwire.RPCError{Code: int32(codes.Internal), Message: "storage unavailable"}
	}
	reply, err = router.CallInner(t.Context(), info, method, nil, "sibling")
	require.NoError(t, err)
	assert.EqualValues(t, codes.Internal, reply.GetError().GetCode())
	assert.Zero(t, sibling.calls)
}

func TestArtifactRouterSendsTrustedLaunchOnlyToLocalDispatch(t *testing.T) {
	t.Parallel()
	owner := userid.MustNew("owner")
	local := &fakeLocalDispatcher{respPayload: []byte{1}}
	sibling := &fakeCrossWorker{}
	router := &controlipc.Router{
		WorkerID: "local", UserID: owner, LocalDispatcher: local, CallSource: controlipctest.SourceOfToken, CrossWorker: sibling,
		Streams:              &fakeStreams{},
		ArtifactRelayRefusal: func(context.Context, channel.Caller) *channelwire.RPCError { return nil },
	}
	request := &leapmuxv1.PublishArtifactRequest{
		RequestId: "one", Kind: leapmuxv1.ArtifactKind_ARTIFACT_KIND_BINARY,
		Title: "Binary", Source: []byte{0, 255, 128},
	}
	data, err := proto.Marshal(request)
	require.NoError(t, err)
	token := controlipc.TokenInfo{
		UserID: owner, WorkerID: "local", TabID: "agent", TabType: leapmuxv1.TabType_TAB_TYPE_AGENT,
		ControlLaunchID: "launch-generation",
	}
	method := "worker." + leapmuxv1connect.WorkerArtifactServicePublishArtifactProcedure
	_, err = router.CallInner(t.Context(), token, method, data, "local")
	require.NoError(t, err)
	assert.True(t, local.gotCaller.IsLocalIPC())
	assert.Equal(t, token.TabID, local.gotCaller.SourceTabID)
	assert.Equal(t, leapmuxv1.TabType_TAB_TYPE_AGENT, local.gotCaller.SourceTabType)
	assert.Equal(t, token.ControlLaunchID, local.gotCaller.ControlLaunchID)
	assert.Nil(t, local.gotCaller.ChannelLifetime)
	assert.Equal(t, data, local.gotPayload)

	reply, err := router.CallInner(t.Context(), token, method, data, "sibling")
	require.NoError(t, err)
	assert.EqualValues(t, codes.PermissionDenied, reply.GetError().GetCode())
	assert.Empty(t, sibling.callTarget)

	// Workspace terminal tab receives its ControlLaunchID and TAB_TYPE_TERMINAL.
	token.TabType = leapmuxv1.TabType_TAB_TYPE_TERMINAL
	token.TabID = "term-1"
	token.ControlLaunchID = "term-launch-1"
	_, err = router.CallInner(t.Context(), token, method, data, "local")
	require.NoError(t, err)
	assert.Equal(t, "term-1", local.gotCaller.SourceTabID)
	assert.Equal(t, leapmuxv1.TabType_TAB_TYPE_TERMINAL, local.gotCaller.SourceTabType)
	assert.Equal(t, "term-launch-1", local.gotCaller.ControlLaunchID)

	// Quake terminal (TAB_TYPE_UNSPECIFIED, empty TabID) receives empty ControlLaunchID.
	token.TabType = leapmuxv1.TabType_TAB_TYPE_UNSPECIFIED
	token.TabID = ""
	token.ControlLaunchID = "should-not-propagate"
	_, err = router.CallInner(t.Context(), token, method, data, "local")
	require.NoError(t, err)
	assert.Empty(t, local.gotCaller.SourceTabID)
	assert.Equal(t, leapmuxv1.TabType_TAB_TYPE_UNSPECIFIED, local.gotCaller.SourceTabType)
	assert.Empty(t, local.gotCaller.ControlLaunchID)
}

func TestRouterRefusesCrossWorkerGroupPublicationAndStaging(t *testing.T) {
	t.Parallel()
	owner := userid.MustNew("owner")
	local := &fakeLocalDispatcher{respPayload: []byte{1}}
	sibling := &fakeCrossWorker{}
	router := &controlipc.Router{
		WorkerID: "local", UserID: owner, LocalDispatcher: local, CallSource: controlipctest.SourceOfToken, CrossWorker: sibling, Streams: &fakeStreams{},
		ArtifactRelayRefusal: func(context.Context, channel.Caller) *channelwire.RPCError { return nil },
	}
	token := controlipc.TokenInfo{
		UserID: owner, WorkerID: "local", TabID: "agent", TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, ControlLaunchID: "launch",
	}
	for _, procedure := range []string{
		leapmuxv1connect.WorkerArtifactServiceStageArtifactGroupUploadProcedure,
		leapmuxv1connect.WorkerArtifactServicePublishArtifactGroupProcedure,
	} {
		reply, err := router.CallInner(t.Context(), token, "worker."+procedure, []byte{}, "sibling")
		require.NoError(t, err)
		assert.EqualValues(t, codes.PermissionDenied, reply.GetError().GetCode(), procedure)
		assert.Empty(t, sibling.callTarget, "%s must not leave this Worker", procedure)

		reply, err = router.CallInner(t.Context(), token, "worker."+procedure, []byte{}, "local")
		require.NoError(t, err)
		assert.Nil(t, reply.GetError(), "%s runs on the Worker of the tab", procedure)
	}
}

func TestArtifactRelayRefusalAppliesToSearchArtifacts(t *testing.T) {
	t.Parallel()
	owner := userid.MustNew("owner")
	method := "worker." + leapmuxv1connect.WorkerSearchServiceSearchArtifactsProcedure

	// 1. Missing ArtifactRelayRefusal callback fails closed on both CallInner and StreamInner.
	sibling := &fakeCrossWorker{}
	router := &controlipc.Router{
		WorkerID: "local", UserID: owner, CrossWorker: sibling, CallSource: controlipctest.SourceOfToken,
	}
	info := controlipc.TokenInfo{UserID: owner, TabID: "tab-archived", TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, ControlLaunchID: "launch-old"}
	err := router.StreamInner(t.Context(), info, method, nil, "sibling", "", func(*leapmuxv1.InnerStreamMessage) error { return nil })
	assert.Equal(t, connect.CodePermissionDenied, connect.CodeOf(err))
	assert.Zero(t, sibling.calls)

	// 2. Archived tab, retired launch, and Quake terminal (TAB_TYPE_UNSPECIFIED) refused by ArtifactRelayRefusal.
	refusalCases := []struct {
		name string
		tok  controlipc.TokenInfo
	}{
		{"archived tab", controlipc.TokenInfo{UserID: owner, TabID: "archived-agent", TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, ControlLaunchID: "l1"}},
		{"retired launch", controlipc.TokenInfo{UserID: owner, TabID: "agent-1", TabType: leapmuxv1.TabType_TAB_TYPE_AGENT, ControlLaunchID: "retired"}},
		{"quake terminal", controlipc.TokenInfo{UserID: owner, TabID: "", TabType: leapmuxv1.TabType_TAB_TYPE_UNSPECIFIED}},
	}
	for _, tc := range refusalCases {
		t.Run(tc.name, func(t *testing.T) {
			sib := &fakeCrossWorker{}
			r := &controlipc.Router{
				WorkerID: "local", UserID: owner, CrossWorker: sib, CallSource: controlipctest.SourceOfToken,
				ArtifactRelayRefusal: func(_ context.Context, caller channel.Caller) *channelwire.RPCError {
					assert.True(t, caller.IsLocalIPC())
					return &channelwire.RPCError{
						Code:    int32(codes.PermissionDenied),
						Domain:  leapmuxv1.RpcErrorDomain_RPC_ERROR_DOMAIN_ARTIFACT,
						Message: "artifact source or revision is unavailable",
					}
				},
			}
			err := r.StreamInner(t.Context(), tc.tok, method, nil, "sibling", "", func(*leapmuxv1.InnerStreamMessage) error { return nil })
			assert.Equal(t, connect.CodePermissionDenied, connect.CodeOf(err))
			assert.Zero(t, sib.calls)
		})
	}
}
