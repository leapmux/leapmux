package channelmgr

import (
	"errors"
	"fmt"
	"sync"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
)

const (
	// maxChunkCiphertext is the maximum ciphertext size for a single Noise
	// transport message. It mirrors contracts.MaxCiphertextForChunk (65535 =
	// 65519 plaintext + 16 auth tag) and aliases the shared constant so a
	// transport-limit or AEAD-tag-size change is one edit in channelwire, not a
	// 65535/16 pair this package's tests would not catch diverging.
	maxChunkCiphertext = contracts.MaxCiphertextForChunk
)

// chunkTracker limits the size of the chunked channel messages that the Hub
// relays. The Hub cannot decrypt, but it estimates the size of a chunk from the
// ciphertext, which also holds the auth tag and the correlation id.
//
// The Hub does not see which message a chunk belongs to, because the correlation
// id is inside the ciphertext. So it counts the chunks up to a LAST frame as one
// message, separately for each channel and direction. That is exact for every
// LeapMux sender: it completes one chunked message before it starts the next one
// on the same channel and direction (see channelwire.SendGate).
//
// A peer that mixes chunked messages on purpose can pass this count, because the
// LAST frame of one message also ends the count of another. Only the receiver
// stops such a peer, because it decrypts the chunks and sees their ids. It limits
// the size of each message, and it buffers at most
// contracts.DefaultMaxIncompleteChunked incomplete ones. A Worker can configure
// that number.
type chunkTracker struct {
	mu sync.Mutex
	// defaultReassembledMax is the hub-configured reassembled-message
	// ceiling used until (and unless) SetChannelMax records a per-channel
	// negotiated ceiling.
	defaultReassembledMax int
	// channelMax holds per-channel reassembled ceilings that are stricter
	// than defaultReassembledMax (MaxReassembledMessageSize of the effective
	// payload budget). Equal-to-default negotiations skip the map; Track
	// falls back to defaultReassembledMax when a channel has no entry.
	channelMax map[string]int
	// inProgress maps channelID -> direction ("fe2w" or "w2fe") -> the estimated
	// plaintext size of the chunked message in progress. No entry means that no
	// chunked message is in progress.
	inProgress map[string]map[string]int
}

// newChunkTracker builds the Hub-side tracker with the given default
// reassembled-message ceiling. Per-channel ceilings are applied later via
// SetChannelMax after open negotiation.
//
// There is no cap on the NUMBER of messages in progress, because the tracker
// counts one per channel and direction and cannot see whether there are more. The
// Worker's and tunnel's reassembly caps, which share
// contracts.DefaultMaxIncompleteChunked, protect the ends that decrypt.
func newChunkTracker(defaultReassembledMax int) *chunkTracker {
	return &chunkTracker{
		defaultReassembledMax: defaultReassembledMax,
		channelMax:            make(map[string]int),
		inProgress:            make(map[string]map[string]int),
	}
}

// SetChannelMax records the reassembled-message ceiling for channelID.
// Call with MaxReassembledMessageSize(effectivePayload) after negotiation.
// When the negotiated ceiling matches the tracker default, no per-channel
// entry is stored (maxFor already falls back to the default) — and any
// prior stricter override for that id is cleared.
func (ct *chunkTracker) SetChannelMax(channelID string, reassembledMax int) {
	ct.mu.Lock()
	defer ct.mu.Unlock()
	if reassembledMax == ct.defaultReassembledMax {
		delete(ct.channelMax, channelID)
		return
	}
	ct.channelMax[channelID] = reassembledMax
}

// maxFor returns the reassembled ceiling for channelID. Caller holds ct.mu.
func (ct *chunkTracker) maxFor(channelID string) int {
	if max, ok := ct.channelMax[channelID]; ok {
		return max
	}
	return ct.defaultReassembledMax
}

// Track counts one data frame of the given channel and direction. It returns an
// error if the Hub must not relay the frame. Callers handle the close sentinel
// first, so its flag is out of spec here.
func (ct *chunkTracker) Track(channelID, direction string, flags leapmuxv1.ChannelMessageFlags, ciphertextLen int) error {
	// Reject individual chunks that exceed the Noise transport limit.
	if ciphertextLen > maxChunkCiphertext {
		return fmt.Errorf("chunk ciphertext too large: %d > %d", ciphertextLen, maxChunkCiphertext)
	}

	ct.mu.Lock()
	defer ct.mu.Unlock()

	size, started := ct.inProgress[channelID][direction]
	switch flags {
	case leapmuxv1.ChannelMessageFlags_CHANNEL_MESSAGE_FLAGS_UNSPECIFIED:
		// A complete message. It can overtake a chunked one, which stays in progress.
		return nil
	case leapmuxv1.ChannelMessageFlags_CHANNEL_MESSAGE_FLAGS_MORE:
	case leapmuxv1.ChannelMessageFlags_CHANNEL_MESSAGE_FLAGS_LAST:
		if !started {
			return errors.New("the last chunk of a message that no chunk started")
		}
	default:
		return fmt.Errorf("out-of-spec channel message flags: %d", flags)
	}

	size += max(ciphertextLen-contracts.NoiseAEADAuthTagSize-contracts.CorrelationIDBytes, 0)
	if maxSize := ct.maxFor(channelID); size > maxSize {
		ct.finish(channelID, direction)
		return fmt.Errorf("chunked message exceeds max size: %d > %d", size, maxSize)
	}
	if flags == leapmuxv1.ChannelMessageFlags_CHANNEL_MESSAGE_FLAGS_LAST {
		ct.finish(channelID, direction)
		return nil
	}
	if ct.inProgress[channelID] == nil {
		ct.inProgress[channelID] = make(map[string]int)
	}
	ct.inProgress[channelID][direction] = size
	return nil
}

// finish forgets the message in progress. Caller holds ct.mu.
func (ct *chunkTracker) finish(channelID, direction string) {
	delete(ct.inProgress[channelID], direction)
	if len(ct.inProgress[channelID]) == 0 {
		delete(ct.inProgress, channelID)
	}
}

// RemoveChannel removes all tracking state for a channel, including any
// per-channel reassembled ceiling.
func (ct *chunkTracker) RemoveChannel(channelID string) {
	ct.mu.Lock()
	defer ct.mu.Unlock()
	delete(ct.inProgress, channelID)
	delete(ct.channelMax, channelID)
}
