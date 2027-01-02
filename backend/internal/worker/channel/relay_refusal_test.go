package channel

import (
	"fmt"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	"github.com/leapmux/leapmux/channelwire"
	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	noiseutil "github.com/leapmux/leapmux/internal/noise"
)

// relayOpenRequest asks for channelID as relayWorkerID; "" is a channel that no Worker
// opened.
func relayOpenRequest(t *testing.T, ck *noiseutil.CompositeKeypair, channelID, relayWorkerID string) *leapmuxv1.ChannelOpenRequest {
	t.Helper()
	_, msg1, err := startTestHandshake(t, ck)
	require.NoError(t, err)
	return &leapmuxv1.ChannelOpenRequest{
		ChannelId: channelID, UserId: "user-1", HandshakePayload: msg1, GrantedScopes: testChannelGrant,
		MaxMessageSize: uint64(contracts.MaxMessageSize), RelayWorkerId: relayWorkerID,
		ChannelClass: leapmuxv1.ChannelClass_CHANNEL_CLASS_CONTROL,
	}
}

func openRelay(t *testing.T, mgr *Manager, ck *noiseutil.CompositeKeypair, channelID, relayWorkerID string) *leapmuxv1.ChannelOpenResponse {
	t.Helper()
	return mgr.HandleOpen(relayOpenRequest(t, ck, channelID, relayWorkerID))
}

func liveChannels(mgr *Manager) []string {
	mgr.mu.RLock()
	defer mgr.mu.RUnlock()
	ids := make([]string, 0, len(mgr.sessions))
	for id := range mgr.sessions {
		ids = append(ids, id)
	}
	return ids
}

// The owner can turn the calls of the other Workers off while a channel of theirs is
// open. The channel must end at once: a stream or a tunnel on it can otherwise stay open
// for as long as the other Worker likes.
func TestSetRefuseRelays_EndsTheOpenRelaysAndNoOtherChannel(t *testing.T) {
	t.Parallel()
	mgr, ck, sender := setupTestManager(t)
	for channelID, relay := range map[string]string{
		"relay-1": "another-worker", "relay-2": "a-third-worker", "user": "", "self": mgr.workerID,
	} {
		require.Empty(t, openRelay(t, mgr, ck, channelID, relay).GetError())
	}
	relayed, ok := mgr.getSession("relay-1")
	require.True(t, ok)
	own, ok := mgr.getSession("user")
	require.True(t, ok)
	before := len(sender.messages())

	mgr.SetRefuseRelays(true)

	assert.ElementsMatch(t, []string{"user", "self"}, liveChannels(mgr))
	assert.Error(t, relayed.ctx.Err(), "the handlers of a refused channel must end")
	assert.NoError(t, own.ctx.Err(), "the channel of the user must stay open")
	closed := map[string]bool{}
	for _, msg := range sender.messages()[before:] {
		frame := msg.GetChannelMessageResp()
		assert.True(t, proto.Equal(channelwire.CloseNotification(frame.GetChannelId()), frame))
		closed[frame.GetChannelId()] = true
	}
	assert.Equal(t, map[string]bool{"relay-1": true, "relay-2": true}, closed, "the Hub must learn which channels ended")

	refused := openRelay(t, mgr, ck, "relay-3", "another-worker")
	assert.Equal(t, leapmuxv1.ChannelOpenErrorCode_CHANNEL_OPEN_ERROR_CODE_RELAY_REFUSED, refused.GetErrorCode())
	assert.Empty(t, openRelay(t, mgr, ck, "user-2", "").GetError())

	// The other direction ends nothing and accepts the next channel.
	mgr.SetRefuseRelays(false)
	assert.Empty(t, openRelay(t, mgr, ck, "relay-4", "another-worker").GetError())
	assert.ElementsMatch(t, []string{"user", "self", "user-2", "relay-4"}, liveChannels(mgr))
}

// The handshake runs without the lock of the manager. A channel that another Worker opens
// while the owner turns the calls off must not enter the map after the change, because
// nothing ends it there.
func TestSetRefuseRelays_RefusesAChannelWhoseHandshakeRuns(t *testing.T) {
	t.Parallel()
	mgr, ck, _ := setupTestManager(t)
	handshake := mgr.responderHandshake
	mgr.responderHandshake = func(key *noiseutil.CompositeKeypair, workerID string, mode leapmuxv1.EncryptionMode, payload []byte) ([]byte, *noiseutil.Session, error) {
		mgr.SetRefuseRelays(true)
		return handshake(key, workerID, mode, payload)
	}
	resp := openRelay(t, mgr, ck, "relay", "another-worker")
	assert.Equal(t, leapmuxv1.ChannelOpenErrorCode_CHANNEL_OPEN_ERROR_CODE_RELAY_REFUSED, resp.GetErrorCode())
	assert.Empty(t, liveChannels(mgr))
	mgr.mu.RLock()
	defer mgr.mu.RUnlock()
	assert.Empty(t, mgr.pendingOpens)
}

func TestSetRefuseRelays_LeavesNoRelayBehindUnderConcurrentOpens(t *testing.T) {
	t.Parallel()
	mgr, ck, _ := setupTestManager(t)
	var opens sync.WaitGroup
	for i := range 16 {
		request := relayOpenRequest(t, ck, fmt.Sprintf("relay-%d", i), "another-worker")
		opens.Go(func() { mgr.HandleOpen(request) })
	}
	for i := range 8 {
		mgr.SetRefuseRelays(i%2 == 0)
	}
	mgr.SetRefuseRelays(true)
	opens.Wait()
	assert.Empty(t, liveChannels(mgr))
}
