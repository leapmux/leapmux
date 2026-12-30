package messaging

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	v1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/notify"
)

func TestMessagingCandidateAndActionRouting(t *testing.T) {
	t.Parallel()
	called := 0
	manager := New(Options{
		WorkerID: "listener",
		Resolve: func(_ context.Context, worker string, req *v1.ResolveMessagingActionRequest) (*v1.ResolveMessagingActionResponse, error) {
			called++
			require.Equal(t, "prompt-owner", worker)
			require.Equal(t, "lease", req.GetLeaseId())
			require.EqualValues(t, 7, req.GetConfigRevision())
			return &v1.ResolveMessagingActionResponse{State: v1.ControlResponseState_CONTROL_RESPONSE_STATE_DELIVERED}, nil
		},
	})
	config := &v1.MessagingChannelConfig{Id: "channel", TargetChannelId: "dest", AllowedUserIds: []string{"user"}, PreferredWorkerId: "preferred"}
	membership := &v1.MessagingListenerAssignment{ConnectionId: "connection", ActiveWorkerId: "listener", OnlineWorkerIds: []string{"listener", "preferred", "prompt-owner"}}
	require.False(t, manager.isCandidate(config, membership))
	membership.OnlineWorkerIds = []string{"listener", "prompt-owner"}
	require.True(t, manager.isCandidate(config, membership))
	item := &managedChannel{version: ChannelVersion{Config: config, Revision: 7}}
	click := Callback{Token: "act_" + notify.WorkerTag("prompt-owner") + "_token", UserID: "other", DestinationID: "dest"}
	require.True(t, manager.resolve(t.Context(), item, membership, "lease", click).Final)
	require.Zero(t, called)
	click.UserID = "user"
	result := manager.resolve(t.Context(), item, membership, "lease", click)
	require.True(t, result.Final)
	require.Equal(t, v1.ControlResponseState_CONTROL_RESPONSE_STATE_DELIVERED, result.State)
	require.Equal(t, 1, called)
	membership.OnlineWorkerIds = []string{"listener"}
	require.Contains(t, manager.resolve(t.Context(), item, membership, "lease", click).Message, "offline")
	require.Equal(t, 1, called)
}
