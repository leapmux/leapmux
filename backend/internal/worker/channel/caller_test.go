package channel

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/leapmux/leapmux/internal/authscope"
	"github.com/leapmux/leapmux/internal/util/userid"
)

func TestCaller_OriginPredicates(t *testing.T) {
	t.Parallel()

	uid := userid.MustNew("user-1")
	liveCtx, cancelLive := context.WithCancel(t.Context())
	defer cancelLive()
	canceledCtx, cancelNow := context.WithCancel(t.Context())
	cancelNow()

	direct := NewCaller(uid, authscope.UnscopedGrant())
	direct.ChannelLifetime = NewChannelLifetime(liveCtx)
	assert.True(t, direct.IsDirectAccount())
	assert.False(t, direct.IsLocalIPC())
	assert.True(t, direct.IsLiveDirectAccount())

	directNoLifetime := NewCaller(uid, authscope.UnscopedGrant())
	assert.True(t, directNoLifetime.IsDirectAccount())
	assert.False(t, directNoLifetime.IsLiveDirectAccount())

	directCanceled := NewCaller(uid, authscope.UnscopedGrant())
	directCanceled.ChannelLifetime = NewChannelLifetime(canceledCtx)
	assert.False(t, directCanceled.IsLiveDirectAccount())

	directWithSource := direct
	directWithSource.SourceTabID = "tab-1"
	assert.False(t, directWithSource.IsLiveDirectAccount())

	directWithRelay := direct
	directWithRelay.RelayWorkerID = "worker-2"
	assert.False(t, directWithRelay.IsLiveDirectAccount())

	localIPC := LocalIPCCaller(uid)
	assert.True(t, localIPC.IsLocalIPC())
	assert.False(t, localIPC.IsDirectAccount())
	assert.False(t, localIPC.IsLiveDirectAccount())

	localWithLifetime := localIPC
	localWithLifetime.ChannelLifetime = NewChannelLifetime(liveCtx)
	assert.False(t, localWithLifetime.IsLiveDirectAccount())

	relayed := NewCaller(uid, authscope.DelegationCeiling())
	relayed.Origin = CallerOriginRelay
	relayed.RelayWorkerID = "worker-2"
	relayed.ChannelLifetime = NewChannelLifetime(liveCtx)
	assert.False(t, relayed.IsDirectAccount())
	assert.False(t, relayed.IsLocalIPC())
	assert.False(t, relayed.IsLiveDirectAccount())

	var zero Caller
	assert.False(t, zero.IsDirectAccount())
	assert.False(t, zero.IsLocalIPC())
	assert.False(t, zero.IsLiveDirectAccount())
}
