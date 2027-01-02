package service

import (
	"context"
	"crypto/sha256"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"

	"github.com/leapmux/leapmux/channelwire"
	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	noiseutil "github.com/leapmux/leapmux/internal/noise"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/channel"
)

func TestArtifactDiscoveryOldStartAndCloseCannotTouchReplacementSession(t *testing.T) {
	t.Parallel()
	var holdStart atomic.Bool
	selecting := make(chan struct{})
	releaseStart := make(chan struct{})
	resumeStart := sync.OnceFunc(func() { close(releaseStart) })
	defer resumeStart()
	svc, dispatcher, _ := setupTestService(t, withQueryRewrite(func(query string) string {
		if strings.Contains(query, "-- name: GetArtifactDiscoveryMessage :one") && holdStart.Swap(false) {
			close(selecting)
			<-releaseStart
		}
		return query
	}))
	seedArtifactAgent(t, svc, "agent")
	row := seedArtifactMessage(t, svc, "agent", "message")
	payload, err := proto.Marshal(discoverArtifactRequest(row,
		testDiscoveryCSV("md:v1:0:0:20", "Name\nData")).GetBatch())
	require.NoError(t, err)
	digest := sha256.Sum256(payload)
	start := &leapmuxv1.StageArtifactDiscoveryRequest{Action: &leapmuxv1.StageArtifactDiscoveryRequest_Start{
		Start: &leapmuxv1.StartArtifactDiscovery{MessageId: row.ID, Sha256: digest[:], Size: uint64(len(payload))},
	}}

	const workerID = "worker-test"
	const mode = leapmuxv1.EncryptionMode_ENCRYPTION_MODE_POST_QUANTUM
	keys := serviceTestKeys(t)
	manager := channel.NewManager(workerID, keys, mode,
		func(*leapmuxv1.ConnectRequest) error { return nil }, nil, 0, 0)
	t.Cleanup(manager.CloseAll)
	var holdClose atomic.Bool
	closing := make(chan struct{})
	releaseClose := make(chan struct{})
	finishClose := sync.OnceFunc(func() { close(releaseClose) })
	defer finishClose()
	manager.SetOnChannelClose(func(string) {
		if holdClose.Swap(false) {
			close(closing)
			<-releaseClose
		}
	})
	callers := make(chan channel.Caller, 1)
	capture := channel.NewDispatcher()
	capture.Handle("CaptureArtifactCaller", channel.Registration{}, func(_ context.Context, caller channel.Caller, _ *leapmuxv1.InnerRpcRequest, _ channel.ResponseWriter) {
		callers <- caller
	})
	manager.SetDispatcher(capture)
	open := func() channel.Caller {
		t.Helper()
		signingKey, err := keys.SlhdsaPublicKeyBytes()
		require.NoError(t, err)
		handshake, first, err := noiseutil.InitiatorHandshake1(workerID, mode, keys.P521PublicKeyBytes(), keys.MlkemPublicKeyBytes(), signingKey)
		require.NoError(t, err)
		t.Cleanup(handshake.Clear)
		opened := manager.HandleOpen(&leapmuxv1.ChannelOpenRequest{
			ChannelId: testChannelID, UserId: svc.RegisteredBy().String(), HandshakePayload: first,
			MaxMessageSize: uint64(contracts.MaxMessageSize), GrantedScopes: testChannelGrant,
			ChannelClass: leapmuxv1.ChannelClass_CHANNEL_CLASS_CONTROL,
		})
		require.Empty(t, opened.GetError())
		initiator, err := handshake.Finish(opened.GetHandshakePayload())
		require.NoError(t, err)
		inner, err := proto.Marshal(&leapmuxv1.InnerMessage{Kind: &leapmuxv1.InnerMessage_Request{
			Request: &leapmuxv1.InnerRpcRequest{Method: "CaptureArtifactCaller"},
		}})
		require.NoError(t, err)
		frame, err := channelwire.SealChannelMessage(initiator, testChannelID, 1, leapmuxv1.ChannelMessageFlags_CHANNEL_MESSAGE_FLAGS_UNSPECIFIED, inner)
		require.NoError(t, err)
		manager.HandleMessage(frame)
		return testutil.Receive(t, callers, "the authenticated session caller")
	}
	old := open()
	procedure := leapmuxv1connect.WorkerArtifactServiceStageArtifactDiscoveryProcedure
	var oldProgress leapmuxv1.ArtifactDiscoveryProgress
	callArtifactRPC(t, dispatcher, old, procedure, start, &oldProgress)
	holdStart.Store(true)
	encoded, err := proto.Marshal(start)
	require.NoError(t, err)
	completed := make(chan *testResponseWriter, 1)
	ctx := testutil.DeadlineContext(t)
	go func() {
		writer := newTestWriter()
		dispatcher.DispatchWith(ctx, old, &leapmuxv1.InnerRpcRequest{Method: procedure, Payload: encoded}, writer)
		completed <- writer
	}()
	testutil.Receive(t, selecting, "the old request after its first authority check")
	holdClose.Store(true)
	closed := make(chan struct{})
	go func() {
		manager.HandleClose(testChannelID)
		close(closed)
	}()
	testutil.Receive(t, closing, "the old session close callback")
	require.ErrorIs(t, old.ChannelLifetime.Context().Err(), context.Canceled)

	replacement := open()
	require.NotSame(t, old.ChannelLifetime, replacement.ChannelLifetime)
	var renewed leapmuxv1.ArtifactDiscoveryProgress
	callArtifactRPC(t, dispatcher, replacement, procedure, start, &renewed)
	require.NotEqual(t, oldProgress.GetTransferId(), renewed.GetTransferId())
	resumeStart()
	refused := testutil.Receive(t, completed, "the old in-flight start refusal")
	require.Len(t, refused.errors, 1)
	assert.EqualValues(t, codes.PermissionDenied, refused.errors[0].code)

	finishClose()
	testutil.Receive(t, closed, "the old session close")
	var appended leapmuxv1.ArtifactDiscoveryProgress
	callArtifactRPC(t, dispatcher, replacement, procedure, &leapmuxv1.StageArtifactDiscoveryRequest{
		Action: &leapmuxv1.StageArtifactDiscoveryRequest_Append{Append: &leapmuxv1.AppendArtifactDiscovery{
			TransferId: renewed.GetTransferId(), Data: payload,
		}},
	}, &appended)
	assert.EqualValues(t, len(payload), appended.GetReceived())
	var result leapmuxv1.DiscoverArtifactsResponse
	callArtifactRPC(t, dispatcher, replacement, leapmuxv1connect.WorkerArtifactServiceDiscoverArtifactsProcedure,
		&leapmuxv1.DiscoverArtifactsRequest{Input: &leapmuxv1.DiscoverArtifactsRequest_StagedTransferId{StagedTransferId: renewed.GetTransferId()}}, &result)
	require.Len(t, result.GetBlocks(), 1)
	require.NotNil(t, result.GetBlocks()[0].GetView())
}
