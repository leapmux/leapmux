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

// Direction is the direction of a frame that the Hub relays.
type Direction uint8

const (
	FrontendToWorker Direction = iota
	WorkerToFrontend
)

// chunkBudget limits the size of the chunked messages of one channel. The Hub cannot
// decrypt, but it estimates the size of a chunk from the ciphertext, which also holds
// the auth tag and the correlation id.
//
// The Hub does not see which message a chunk belongs to, because the correlation
// id is inside the ciphertext. So it counts the chunks up to a LAST frame as one
// message, separately for each direction. That is exact for every LeapMux sender: it
// completes one chunked message before it starts the next one on the same channel and
// direction (see channelwire.SendGate).
//
// A peer that mixes chunked messages on purpose can pass this count, because the
// LAST frame of one message also ends the count of another. Only the receiver
// stops such a peer, because it decrypts the chunks and sees their ids. It limits
// the size of each message, and it buffers at most
// contracts.DefaultMaxIncompleteChunked incomplete ones. A Worker can configure
// that number. For the same reason, the Hub has no limit for the NUMBER of messages in
// progress.
type chunkBudget struct {
	mu sync.Mutex
	// maxSize is the largest reassembled message, envelope included.
	maxSize int
	// inProgress holds the chunked message of each Direction.
	inProgress [2]chunkedMessage
}

// chunkedMessage is what the Hub counted of one chunked message so far. The zero value
// means that no chunked message is in progress.
type chunkedMessage struct {
	started bool
	// size is the estimated plaintext size.
	size int
}

// setMaxSize installs the limit that the two ends of the channel negotiated.
func (b *chunkBudget) setMaxSize(maxSize int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.maxSize = maxSize
}

// admit counts one data frame. It returns an error if the Hub must not relay the frame.
// Callers handle the close sentinel first, so its flag is out of spec here.
func (b *chunkBudget) admit(direction Direction, flags leapmuxv1.ChannelMessageFlags, ciphertextLen int) error {
	// Reject individual chunks that exceed the Noise transport limit.
	if ciphertextLen > maxChunkCiphertext {
		return fmt.Errorf("chunk ciphertext too large: %d > %d", ciphertextLen, maxChunkCiphertext)
	}

	b.mu.Lock()
	defer b.mu.Unlock()
	message := &b.inProgress[direction]
	switch flags {
	case leapmuxv1.ChannelMessageFlags_CHANNEL_MESSAGE_FLAGS_UNSPECIFIED:
		// A complete message. It can overtake a chunked one, which stays in progress.
		return nil
	case leapmuxv1.ChannelMessageFlags_CHANNEL_MESSAGE_FLAGS_MORE:
	case leapmuxv1.ChannelMessageFlags_CHANNEL_MESSAGE_FLAGS_LAST:
		if !message.started {
			return errors.New("the last chunk of a message that no chunk started")
		}
	default:
		return fmt.Errorf("out-of-spec channel message flags: %d", flags)
	}

	size := message.size + max(ciphertextLen-contracts.NoiseAEADAuthTagSize-contracts.CorrelationIDBytes, 0)
	*message = chunkedMessage{}
	if size > b.maxSize {
		return fmt.Errorf("chunked message exceeds max size: %d > %d", size, b.maxSize)
	}
	if flags == leapmuxv1.ChannelMessageFlags_CHANNEL_MESSAGE_FLAGS_MORE {
		*message = chunkedMessage{started: true, size: size}
	}
	return nil
}
