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
	flagSingle = leapmuxv1.ChannelMessageFlags_CHANNEL_MESSAGE_FLAGS_UNSPECIFIED
	flagMore   = leapmuxv1.ChannelMessageFlags_CHANNEL_MESSAGE_FLAGS_MORE
	flagLast   = leapmuxv1.ChannelMessageFlags_CHANNEL_MESSAGE_FLAGS_LAST
)

// frameOf returns the ciphertext length of a frame that holds a chunk of n bytes.
func frameOf(n int) int {
	return n + contracts.CorrelationIDBytes + contracts.NoiseAEADAuthTagSize
}

// newTestChunkBudget returns a budget for messages of at most maxSize bytes, and a
// function that sends it one frame from the frontend.
func newTestChunkBudget(maxSize int) (*chunkBudget, func(flags leapmuxv1.ChannelMessageFlags, ciphertextLen int) error) {
	budget := &chunkBudget{maxSize: maxSize}
	return budget, func(flags leapmuxv1.ChannelMessageFlags, ciphertextLen int) error {
		return budget.admit(FrontendToWorker, flags, ciphertextLen)
	}
}

// Each channel starts with the reassembled size of the payload budget of the Hub, not
// with the bare payload. The negotiation of one channel changes that channel only.
func TestManager_ChannelMessageSize(t *testing.T) {
	t.Parallel()
	const hubPayload, negotiated = 1000, 500
	m := New(hubPayload)
	require.True(t, m.RegisterForWorkerConn("negotiated", "w1", 0, "u1", AuthInfo{}, nil))
	require.True(t, m.RegisterForWorkerConn("other", "w1", 0, "u1", AuthInfo{}, nil))
	m.SetChannelMaxMessageSize("negotiated", negotiated)
	m.SetChannelMaxMessageSize("missing", negotiated)

	for channelID, payload := range map[string]int{"negotiated": negotiated, "other": hubPayload} {
		limit := channelwire.MaxReassembledMessageSize(payload)
		for remaining := limit; remaining > 0; {
			chunk := min(remaining, contracts.MaxPlaintextPerChunk-contracts.CorrelationIDBytes)
			require.NoError(t, m.AdmitFrame(channelID, FrontendToWorker, flagMore, frameOf(chunk)))
			remaining -= chunk
		}
		require.ErrorContains(t, m.AdmitFrame(channelID, FrontendToWorker, flagLast, frameOf(1)), "exceeds max size", channelID)
	}
}

// The state of a chunked message ends with its channel. A channel that uses the ID again
// starts from zero.
func TestManager_AClosedChannelKeepsNoChunks(t *testing.T) {
	t.Parallel()
	m := New(0)
	require.True(t, m.RegisterForWorkerConn("ch1", "w1", 0, "u1", AuthInfo{}, nil))
	require.NoError(t, m.AdmitFrame("ch1", WorkerToFrontend, flagMore, frameOf(1)))
	require.Len(t, m.CloseByIDIf("ch1", func(ChannelInfo) bool { return true }), 1)
	require.ErrorContains(t, m.AdmitFrame("ch1", WorkerToFrontend, flagMore, frameOf(1)), "not registered")

	require.True(t, m.RegisterForWorkerConn("ch1", "w1", 0, "u1", AuthInfo{}, nil))
	require.ErrorContains(t, m.AdmitFrame("ch1", WorkerToFrontend, flagLast, frameOf(1)), "no chunk started")
}

// TestNew_ResolvesMaxMessageSize pins that New(0) uses the protocol default
// payload budget.
func TestNew_ResolvesMaxMessageSize(t *testing.T) {
	t.Parallel()
	m := New(0)
	assert.Equal(t, contracts.MaxMessageSize, m.MaxMessageSize())
	assert.Equal(t, contracts.DefaultMaxReassembledMessageSize, channelwire.MaxReassembledMessageSize(m.MaxMessageSize()))
}

func TestChunkBudget_CompleteMessageLeavesNoState(t *testing.T) {
	t.Parallel()
	budget, admit := newTestChunkBudget(500)
	require.NoError(t, admit(flagSingle, frameOf(100)))
	assert.Zero(t, budget.inProgress)
}

// The Hub counts the chunk bytes and not the correlation id or the tag of each
// frame, so a message of exactly the limit passes in any number of chunks.
func TestChunkBudget_ChunkedMessageUpToTheLimit(t *testing.T) {
	t.Parallel()
	budget, admit := newTestChunkBudget(500)
	for i := range 4 {
		require.NoError(t, admit(flagMore, frameOf(100)))
		assert.Equal(t, chunkedMessage{started: true, size: 100 * (i + 1)}, budget.inProgress[FrontendToWorker])
	}
	require.NoError(t, admit(flagLast, frameOf(100)))
	assert.Zero(t, budget.inProgress)
}

func TestChunkBudget_ChunkedMessageAboveTheLimit(t *testing.T) {
	t.Parallel()
	for _, flags := range []leapmuxv1.ChannelMessageFlags{flagMore, flagLast} {
		t.Run(flags.String(), func(t *testing.T) {
			t.Parallel()
			budget, admit := newTestChunkBudget(500)
			require.NoError(t, admit(flagMore, frameOf(400)))
			require.ErrorContains(t, admit(flags, frameOf(101)), "exceeds max size")
			assert.Zero(t, budget.inProgress, "a refused message must leave no state")
			// The next message starts from zero.
			require.NoError(t, admit(flagMore, frameOf(400)))
		})
	}
}

// Another message of one frame can overtake a chunked one. The Hub must not take it
// for the last chunk, or an ordinary small message would reset the count of the
// chunked one.
func TestChunkBudget_ACompleteMessageDoesNotEndAChunkedOne(t *testing.T) {
	t.Parallel()
	budget, admit := newTestChunkBudget(500)
	require.NoError(t, admit(flagMore, frameOf(400)))
	require.NoError(t, admit(flagSingle, frameOf(400)))
	assert.Equal(t, 400, budget.inProgress[FrontendToWorker].size)
	require.ErrorContains(t, admit(flagMore, frameOf(101)), "exceeds max size")
}

// The Hub cannot tell two chunked messages of one channel and direction apart, so
// they share one count, and the LAST frame of either one ends it. A peer that mixes
// them on purpose passes the limit here. The receiver sees the correlation ids: it
// limits each message, and the number of incomplete ones.
func TestChunkBudget_MixedChunkedMessagesShareOneCount(t *testing.T) {
	t.Parallel()
	budget, admit := newTestChunkBudget(500)
	require.NoError(t, admit(flagMore, frameOf(400)))
	require.ErrorContains(t, admit(flagMore, frameOf(101)), "exceeds max size")

	require.NoError(t, admit(flagMore, frameOf(400)))
	require.NoError(t, admit(flagLast, frameOf(50)))
	require.NoError(t, admit(flagMore, frameOf(400)))
	assert.Equal(t, 400, budget.inProgress[FrontendToWorker].size, "the last chunk of one message ends the count of both")
}

func TestChunkBudget_RefusesOutOfSpecFlags(t *testing.T) {
	t.Parallel()
	budget, admit := newTestChunkBudget(500)
	require.ErrorContains(t, admit(flagLast, frameOf(1)), "no chunk started")
	for _, flags := range []leapmuxv1.ChannelMessageFlags{leapmuxv1.ChannelMessageFlags_CHANNEL_MESSAGE_FLAGS_CLOSE, 9, -1} {
		require.ErrorContains(t, admit(flags, frameOf(1)), "out-of-spec")
	}
	assert.Zero(t, budget.inProgress)
}

func TestChunkBudget_ChunkCiphertextLimit(t *testing.T) {
	t.Parallel()
	_, admit := newTestChunkBudget(1 << 20)
	for _, flags := range []leapmuxv1.ChannelMessageFlags{flagSingle, flagMore, flagLast} {
		require.NoError(t, admit(flagMore, maxChunkCiphertext))
		require.NoError(t, admit(flags, maxChunkCiphertext))
		require.ErrorContains(t, admit(flags, maxChunkCiphertext+1), "chunk ciphertext too large")
	}
	// A frame shorter than its overhead counts as zero, and never as less.
	short, admitShort := newTestChunkBudget(500)
	require.NoError(t, admitShort(flagMore, 0))
	assert.Equal(t, chunkedMessage{started: true}, short.inProgress[FrontendToWorker])
}

// Each direction counts its own message.
func TestChunkBudget_TheDirectionsAreSeparate(t *testing.T) {
	t.Parallel()
	budget := &chunkBudget{maxSize: 500}
	for _, direction := range []Direction{FrontendToWorker, WorkerToFrontend} {
		require.NoError(t, budget.admit(direction, flagMore, frameOf(400)))
	}
	require.NoError(t, budget.admit(FrontendToWorker, flagLast, frameOf(100)))
	assert.Equal(t, [2]chunkedMessage{WorkerToFrontend: {started: true, size: 400}}, budget.inProgress)
}
