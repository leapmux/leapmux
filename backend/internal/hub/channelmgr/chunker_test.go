package channelmgr

import (
	"testing"

	"github.com/leapmux/leapmux/channelwire"
	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	testMaxMessageSize = 1024 * 1024 // 1 MiB
	dirFe2w            = "fe2w"
)

// TestSetChannelMaxMessageSize_DerivesReassembledCeiling pins that the
// manager stores MaxReassembledMessageSize(payload), not the bare payload
// budget, as the ChunkTracker per-channel ceiling when the negotiated
// ceiling is stricter than the hub default.
func TestSetChannelMaxMessageSize_DerivesReassembledCeiling(t *testing.T) {
	m := New(0)
	m.RegisterForWorkerConn("ch1", "w1", 0, "u1", AuthInfo{}, nil)
	const payload = 1 << 20 // 1 MiB — below the 16 MiB hub default
	m.SetChannelMaxMessageSize("ch1", payload)

	want := channelwire.MaxReassembledMessageSize(payload)
	m.ChunkTracker.mu.Lock()
	got := m.ChunkTracker.channelMax["ch1"]
	m.ChunkTracker.mu.Unlock()
	assert.Equal(t, want, got)
}

func TestSetChannelMaxMessageSize_SkipsEntryWhenEqualToDefault(t *testing.T) {
	m := New(0)
	m.RegisterForWorkerConn("ch1", "w1", 0, "u1", AuthInfo{}, nil)
	// Negotiated payload equals the hub configured budget → reassembled
	// ceiling matches the tracker default; no per-channel entry needed.
	m.SetChannelMaxMessageSize("ch1", m.MaxMessageSize())

	m.ChunkTracker.mu.Lock()
	_, ok := m.ChunkTracker.channelMax["ch1"]
	m.ChunkTracker.mu.Unlock()
	assert.False(t, ok, "equal-to-default ceilings must not populate channelMax")
}

func TestSetChannelMax_ClearsPriorOverrideWhenRaisedToDefault(t *testing.T) {
	ct := newChunkTracker(testMaxMessageSize)
	ct.SetChannelMax("ch1", 1000)
	ct.SetChannelMax("ch1", testMaxMessageSize)

	ct.mu.Lock()
	_, ok := ct.channelMax["ch1"]
	ct.mu.Unlock()
	assert.False(t, ok, "raising back to the default must drop the override entry")
}

func TestSetChannelMaxMessageSize_NoopsWhenChannelGone(t *testing.T) {
	m := New(0)
	m.SetChannelMaxMessageSize("missing", 1<<20)
	m.ChunkTracker.mu.Lock()
	_, ok := m.ChunkTracker.channelMax["missing"]
	m.ChunkTracker.mu.Unlock()
	assert.False(t, ok, "must not orphan a channelMax entry for an unregistered channel")
}

// TestNew_ResolvesMaxMessageSize pins that New(0) uses the protocol default
// payload budget and the matching DefaultMaxReassembledMessageSize as the
// ChunkTracker fallback ceiling. Per-channel negotiation may lower the
// tracker via SetChannelMaxMessageSize after a successful open.
func TestNew_ResolvesMaxMessageSize(t *testing.T) {
	m := New(0)
	require.NotNil(t, m.ChunkTracker)
	assert.Equal(t, contracts.MaxMessageSize, m.MaxMessageSize())
	assert.Equal(t, contracts.DefaultMaxReassembledMessageSize, m.ChunkTracker.defaultReassembledMax,
		"ChunkTracker default must be MaxReassembledMessageSize of the hub payload budget")
}

const (
	flagSingle = leapmuxv1.ChannelMessageFlags_CHANNEL_MESSAGE_FLAGS_UNSPECIFIED
	flagMore   = leapmuxv1.ChannelMessageFlags_CHANNEL_MESSAGE_FLAGS_MORE
	flagLast   = leapmuxv1.ChannelMessageFlags_CHANNEL_MESSAGE_FLAGS_LAST
)

// frameOf returns the ciphertext length of a frame that holds a chunk of n bytes.
func frameOf(n int) int {
	return n + contracts.CorrelationIDBytes + contracts.NoiseAEADAuthTagSize
}

// inProgressSize returns the counted size of the chunked message in progress, and
// whether there is one.
func (ct *chunkTracker) inProgressSize(channelID, direction string) (int, bool) {
	ct.mu.Lock()
	defer ct.mu.Unlock()
	size, ok := ct.inProgress[channelID][direction]
	return size, ok
}

// TestChunkTracker_PerChannelMax verifies Track uses a channel-specific
// reassembled ceiling when SetChannelMax has recorded one, falls back to the
// tracker default otherwise, and that RemoveChannel clears the override.
func TestChunkTracker_PerChannelMax(t *testing.T) {
	ct := newChunkTracker(testMaxMessageSize)
	const channelCeiling = 1000
	ct.SetChannelMax("ch1", channelCeiling)

	// Fits the default (1 MiB) but exceeds the per-channel ceiling.
	require.ErrorContains(t, ct.Track("ch1", dirFe2w, flagMore, frameOf(channelCeiling+1)), "exceeds max size")
	// A different channel still uses the tracker default.
	require.NoError(t, ct.Track("ch2", dirFe2w, flagMore, frameOf(channelCeiling+1)))

	ct.RemoveChannel("ch1")
	ct.mu.Lock()
	_, hasMax := ct.channelMax["ch1"]
	ct.mu.Unlock()
	assert.False(t, hasMax, "RemoveChannel must clear the per-channel max")
	// After removal, ch1 uses the default ceiling again.
	require.NoError(t, ct.Track("ch1", dirFe2w, flagMore, frameOf(channelCeiling+1)))
}

func TestTrack_CompleteMessageLeavesNoState(t *testing.T) {
	t.Parallel()
	ct := newChunkTracker(testMaxMessageSize)
	require.NoError(t, ct.Track("ch1", dirFe2w, flagSingle, frameOf(100)))
	assert.Empty(t, ct.inProgress)
}

// The Hub counts the chunk bytes and not the correlation id or the tag of each
// frame, so a message of exactly the limit passes in any number of chunks.
func TestTrack_ChunkedMessageUpToTheLimit(t *testing.T) {
	t.Parallel()
	ct := newChunkTracker(500)
	for i := range 4 {
		require.NoError(t, ct.Track("ch1", dirFe2w, flagMore, frameOf(100)))
		size, ok := ct.inProgressSize("ch1", dirFe2w)
		require.True(t, ok)
		assert.Equal(t, 100*(i+1), size)
	}
	require.NoError(t, ct.Track("ch1", dirFe2w, flagLast, frameOf(100)))
	assert.Empty(t, ct.inProgress)
}

func TestTrack_ChunkedMessageAboveTheLimit(t *testing.T) {
	t.Parallel()
	for _, flags := range []leapmuxv1.ChannelMessageFlags{flagMore, flagLast} {
		t.Run(flags.String(), func(t *testing.T) {
			ct := newChunkTracker(500)
			require.NoError(t, ct.Track("ch1", dirFe2w, flagMore, frameOf(400)))
			require.ErrorContains(t, ct.Track("ch1", dirFe2w, flags, frameOf(101)), "exceeds max size")
			assert.Empty(t, ct.inProgress, "a refused message must leave no state")
			// The next message starts from zero.
			require.NoError(t, ct.Track("ch1", dirFe2w, flagMore, frameOf(400)))
		})
	}
}

// Another message of one frame can overtake a chunked one. The Hub must not take it
// for the last chunk, or an ordinary small message would reset the count of the
// chunked one.
func TestTrack_ACompleteMessageDoesNotEndAChunkedOne(t *testing.T) {
	t.Parallel()
	ct := newChunkTracker(500)
	require.NoError(t, ct.Track("ch1", dirFe2w, flagMore, frameOf(400)))
	require.NoError(t, ct.Track("ch1", dirFe2w, flagSingle, frameOf(400)))
	size, ok := ct.inProgressSize("ch1", dirFe2w)
	require.True(t, ok)
	assert.Equal(t, 400, size)
	require.ErrorContains(t, ct.Track("ch1", dirFe2w, flagMore, frameOf(101)), "exceeds max size")
}

// The Hub cannot tell two chunked messages of one channel and direction apart, so
// they share one count, and the LAST frame of either one ends it. A peer that mixes
// them on purpose passes the limit here. The receiver sees the correlation ids: it
// limits each message, and the number of incomplete ones.
func TestTrack_MixedChunkedMessagesShareOneCount(t *testing.T) {
	t.Parallel()
	ct := newChunkTracker(500)
	require.NoError(t, ct.Track("ch1", dirFe2w, flagMore, frameOf(400)))
	require.ErrorContains(t, ct.Track("ch1", dirFe2w, flagMore, frameOf(101)), "exceeds max size")

	for _, frame := range []struct {
		flags leapmuxv1.ChannelMessageFlags
		size  int
	}{{flagMore, 400}, {flagLast, 50}, {flagMore, 400}} {
		require.NoError(t, ct.Track("ch1", dirFe2w, frame.flags, frameOf(frame.size)))
	}
	size, ok := ct.inProgressSize("ch1", dirFe2w)
	require.True(t, ok)
	assert.Equal(t, 400, size, "the last chunk of one message ends the count of both")
}

func TestTrack_RefusesOutOfSpecFlags(t *testing.T) {
	t.Parallel()
	ct := newChunkTracker(testMaxMessageSize)
	require.ErrorContains(t, ct.Track("ch1", dirFe2w, flagLast, frameOf(1)), "no chunk started")
	for _, flags := range []leapmuxv1.ChannelMessageFlags{leapmuxv1.ChannelMessageFlags_CHANNEL_MESSAGE_FLAGS_CLOSE, 9, -1} {
		require.ErrorContains(t, ct.Track("ch1", dirFe2w, flags, frameOf(1)), "out-of-spec")
	}
	assert.Empty(t, ct.inProgress)
}

func TestTrack_ChunkCiphertextLimit(t *testing.T) {
	t.Parallel()
	ct := newChunkTracker(testMaxMessageSize)
	for _, flags := range []leapmuxv1.ChannelMessageFlags{flagSingle, flagMore, flagLast} {
		require.NoError(t, ct.Track("ch1", dirFe2w, flagMore, maxChunkCiphertext))
		require.NoError(t, ct.Track("ch1", dirFe2w, flags, maxChunkCiphertext))
		require.ErrorContains(t, ct.Track("ch1", dirFe2w, flags, maxChunkCiphertext+1), "chunk ciphertext too large")
	}
	// A frame shorter than its overhead counts as zero, and never as less.
	require.NoError(t, ct.Track("short", dirFe2w, flagMore, 0))
	size, _ := ct.inProgressSize("short", dirFe2w)
	assert.Zero(t, size)
}

// Each channel and each direction counts its own message.
func TestTrack_ChannelsAndDirectionsAreSeparate(t *testing.T) {
	t.Parallel()
	ct := newChunkTracker(500)
	for _, key := range [][2]string{{"ch1", "fe2w"}, {"ch1", "w2fe"}, {"ch2", "fe2w"}} {
		require.NoError(t, ct.Track(key[0], key[1], flagMore, frameOf(400)))
	}
	require.NoError(t, ct.Track("ch1", "fe2w", flagLast, frameOf(100)))
	_, ended := ct.inProgressSize("ch1", "fe2w")
	assert.False(t, ended)
	_, other := ct.inProgressSize("ch1", "w2fe")
	assert.True(t, other)

	ct.RemoveChannel("ch1")
	ct.RemoveChannel("does-not-exist")
	assert.NotContains(t, ct.inProgress, "ch1")
	assert.Contains(t, ct.inProgress, "ch2")
}
