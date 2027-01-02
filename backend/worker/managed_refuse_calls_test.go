package worker

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/channelwire"
	"github.com/leapmux/leapmux/generated/contracts"
	v1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/hubtransport"
	noiseutil "github.com/leapmux/leapmux/internal/noise"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/hub"
	"github.com/leapmux/leapmux/internal/worker/hub/fakehubtest"
)

// The local Worker of LeapMux Desktop must take the choice of the user at its start, and a
// new choice while it runs. A restart would end every agent on it. The Hub of this test
// relays the channels of another Worker of the same owner.
func TestStartManaged_AppliesTheRefusalOfOtherWorkersAtTheStartAndWhileItRuns(t *testing.T) {
	t.Parallel()
	ctx := testutil.WallClockContext(t)
	opens := make(chan string, 1)
	answers := make(chan *v1.ChannelOpenResponse, 4)
	ended := make(chan string, 4)
	hubURL := fakehubtest.Start(t, func(streamCtx context.Context, stream *fakehubtest.Stream) {
		first, err := stream.Receive(streamCtx)
		if !assert.NoError(t, err) || !assert.NoError(t, stream.Greet(streamCtx, managedTestOwner)) {
			return
		}
		hello := first.GetHello()
		go func() {
			for {
				select {
				case channelID := <-opens:
					assert.NoError(t, openRelayedTestChannel(streamCtx, stream, hello, channelID))
				case <-streamCtx.Done():
					return
				}
			}
		}()
		for {
			msg, err := stream.Receive(streamCtx)
			if err != nil {
				return
			}
			if answer := msg.GetChannelOpenResp(); answer != nil {
				answers <- answer
			}
			if frame := msg.GetChannelMessageResp(); frame != nil && channelwire.IsCloseNotification(frame) {
				ended <- frame.GetChannelId()
			}
		}
	})
	deps := defaultManagedDeps()
	deps.register = func(context.Context, *hubtransport.Endpoint, hub.RegistrationOptions) (*hub.RegistrationResult, error) {
		return &hub.RegistrationResult{WorkerID: managedTestWorkerID, AuthToken: "fixture-token"}, nil
	}
	setupAccount := testWorkerSetupAccount(t)
	deps.run = func(ctx context.Context, cfg RunConfig) error {
		cfg.SetupAccount = setupAccount
		return Run(ctx, cfg)
	}
	instance, err := startManaged(ctx, ManagedConfig{
		DataDir: t.TempDir(), HubEndpoint: testHubEndpoint(t, hubURL), RefuseWorkerCalls: true,
		MintRegistrationKey: func(context.Context) (string, error) { return "fixture-registration-key", nil },
	}, deps)
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, instance.Stop()) })
	open := func(channelID string) *v1.ChannelOpenResponse {
		t.Helper()
		opens <- channelID
		answer := testutil.Receive(t, answers, "the answer of the Worker")
		require.Equal(t, channelID, answer.GetChannelId())
		return answer
	}
	(*ManagedInstance)(nil).SetRefuseWorkerCalls(true)
	const refused = v1.ChannelOpenErrorCode_CHANNEL_OPEN_ERROR_CODE_RELAY_REFUSED

	assert.Equal(t, refused, open("refused-at-start").GetErrorCode())
	instance.SetRefuseWorkerCalls(false)
	assert.Empty(t, open("accepted").GetError())
	instance.SetRefuseWorkerCalls(true)
	assert.Equal(t, "accepted", testutil.Receive(t, ended, "the end of the channel that was open"))
	assert.Equal(t, refused, open("refused-later").GetErrorCode())
}

func openRelayedTestChannel(ctx context.Context, stream *fakehubtest.Stream, hello *v1.WorkerHello, channelID string) error {
	keys := hello.GetKeys()
	_, offer, err := noiseutil.InitiatorHandshake1(managedTestWorkerID, hello.GetEncryptionMode(), keys.GetP521(), keys.GetMlkem(), keys.GetSlhdsa())
	if err != nil {
		return err
	}
	return stream.Send(ctx, &v1.ConnectResponse{RequestId: channelID, Payload: &v1.ConnectResponse_ChannelOpen{ChannelOpen: &v1.ChannelOpenRequest{
		ChannelClass: v1.ChannelClass_CHANNEL_CLASS_CONTROL,
		ChannelId:    channelID, UserId: managedTestOwner, HandshakePayload: offer, RelayWorkerId: "another-worker",
		MaxMessageSize: uint64(contracts.MaxMessageSize), GrantedScopes: []v1.Scope{v1.Scope_SCOPE_ALL},
	}}})
}
