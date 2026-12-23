// Package channelwiretest builds ChannelMessage frames for the tests of the queues
// and the relays that carry them. Its name ends in "test" so that
// TestShippedBinaryLinksNoTestSupport keeps it out of the shipped binary.
package channelwiretest

import (
	"encoding/binary"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
)

// markBytes is the length of the mark at the start of a marked ciphertext.
const markBytes = 8

// MarkedFrame returns a data frame of channelID that MarkOf can identify. Its
// ciphertext is ciphertextLen bytes long, or the 8 bytes of the mark when
// ciphertextLen is smaller.
//
// Nobody can read the correlation id of a frame without its key, so a test tells
// the frames apart with this mark.
func MarkedFrame(channelID string, mark uint64, ciphertextLen int) *leapmuxv1.ChannelMessage {
	ciphertext := make([]byte, max(ciphertextLen, markBytes))
	binary.BigEndian.PutUint64(ciphertext, mark)
	return &leapmuxv1.ChannelMessage{ChannelId: channelID, Ciphertext: ciphertext}
}

// MarkOf returns the mark of a frame that MarkedFrame built.
func MarkOf(msg *leapmuxv1.ChannelMessage) uint64 {
	return binary.BigEndian.Uint64(msg.GetCiphertext())
}
