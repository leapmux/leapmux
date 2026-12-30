package seal

import (
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"math/bits"

	"golang.org/x/crypto/chacha20poly1305"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/noise"
)

// The purposes of an LMXC envelope and of the LMXS envelope that holds its key. The
// purpose is part of the associated data, so a page of a copy never opens as a change.
const (
	PurposeAccountChange = "account-change"
	PurposeAccountCopy   = "account-copy"
)

// The LMXC format holds one change of the account store, or one page of a full copy:
//
//	"LMXC" | version | ChaCha20-Poly1305(length | message | zeros)
//
// The associated data is the header, and then the user ID, the purpose, the ID of the
// change or of the copy, and the number of the page, each one after its length. The
// nonce has 8 zero bytes and then the number of the page. This is safe only because
// each key seals one change or the pages of one copy, so no function of this package
// takes a key to seal with.
const (
	changeMagic      = "LMXC"
	changeVersion    = 1
	changeHeaderSize = len(changeMagic) + 1
	// changePage is the number in the nonce of a change. The pages of a copy start at 1.
	changePage = 0

	// ChangeKeySize is the size of the key of one change or of one copy.
	ChangeKeySize = chacha20poly1305.KeySize
	// MinChangeEnvelopeSize and MaxChangeEnvelopeSize are the smallest and the largest
	// envelope. Each size is a power of two, so the Hub learns only a size class.
	MinChangeEnvelopeSize = 1 << 10
	MaxChangeEnvelopeSize = 2 << 20

	messageLengthSize = 4
	changeOverhead    = changeHeaderSize + messageLengthSize + chacha20poly1305.Overhead
	// MaxChangeMessageSize is the largest message that one envelope holds.
	MaxChangeMessageSize = MaxChangeEnvelopeSize - changeOverhead
)

// ErrMessageTooLarge refuses a message that no envelope holds.
var ErrMessageTooLarge = errors.New("the message does not fit into one envelope")

// SealChange seals one change of the account store with a key of its own. The caller
// wraps the key for each Worker with WrapChangeKey, and then forgets it.
func SealChange(userID, changeID string, message []byte) (envelope, key []byte, err error) {
	key = newChangeKey()
	envelope, err = sealChange(key, userID, PurposeAccountChange, changeID, changePage, message)
	if err != nil {
		return nil, nil, err
	}
	return envelope, key, nil
}

// SealCopy seals every page of one full copy with one key of its own. The first page
// has the number 1. A second attempt of a copy needs a new copy ID and a new call, so
// that its key never meets a nonce of the first attempt.
func SealCopy(userID, copyID string, pages [][]byte) (envelopes [][]byte, key []byte, err error) {
	key = newChangeKey()
	envelopes = make([][]byte, len(pages))
	for i, page := range pages {
		envelopes[i], err = sealChange(key, userID, PurposeAccountCopy, copyID, uint32(i+1), page)
		if err != nil {
			return nil, nil, fmt.Errorf("page %d: %w", i+1, err)
		}
	}
	return envelopes, key, nil
}

// OpenChange opens an envelope of SealChange (purpose PurposeAccountChange, page 0) or
// one page of SealCopy (purpose PurposeAccountCopy, pages from 1).
func OpenChange(key []byte, userID, purpose, id string, page uint32, envelope []byte) ([]byte, error) {
	if err := ValidateChangeEnvelope(envelope); err != nil {
		return nil, err
	}
	aead, err := chacha20poly1305.New(key)
	if err != nil {
		return nil, fmt.Errorf("the key of a change: %w", err)
	}
	header := envelope[:changeHeaderSize]
	aad, err := changeAAD(header, userID, purpose, id, page)
	if err != nil {
		return nil, err
	}
	plaintext, err := aead.Open(nil, changeNonce(page), envelope[changeHeaderSize:], aad)
	if err != nil {
		return nil, ErrOpen
	}
	// Only a writer with the key can reach this, so a wrong length is a fault of that
	// writer and no attack on the format. The reader still must not panic.
	length := binary.BigEndian.Uint32(plaintext)
	message := plaintext[messageLengthSize:]
	if uint64(length) > uint64(len(message)) {
		return nil, fmt.Errorf("the envelope states a message of %d bytes, and it holds %d", length, len(message))
	}
	return message[:length:length], nil
}

// ValidateChangeEnvelope checks what a reader without the key can check: the magic, the
// version, and the size. The Hub stores no envelope that fails it.
func ValidateChangeEnvelope(envelope []byte) error {
	if size := len(envelope); size < MinChangeEnvelopeSize || size > MaxChangeEnvelopeSize || bits.OnesCount(uint(size)) != 1 {
		return fmt.Errorf("the sealed change is %d bytes, want a power of two from %d to %d", size, MinChangeEnvelopeSize, MaxChangeEnvelopeSize)
	}
	return checkMagic(envelope, changeMagic, changeVersion)
}

func newChangeKey() []byte {
	key := make([]byte, ChangeKeySize)
	_, _ = rand.Read(key) // It never returns an error. The program ends instead.
	return key
}

func sealChange(key []byte, userID, purpose, id string, page uint32, message []byte) ([]byte, error) {
	if len(message) > MaxChangeMessageSize {
		return nil, fmt.Errorf("%w: it is %d bytes, and an envelope holds at most %d", ErrMessageTooLarge, len(message), MaxChangeMessageSize)
	}
	aead, err := chacha20poly1305.New(key)
	if err != nil {
		return nil, fmt.Errorf("the key of a change: %w", err)
	}
	size := changeEnvelopeSize(len(message))
	envelope := make([]byte, size)
	copy(envelope, changeMagic)
	envelope[len(changeMagic)] = changeVersion
	aad, err := changeAAD(envelope[:changeHeaderSize], userID, purpose, id, page)
	if err != nil {
		return nil, err
	}
	plaintext := envelope[changeHeaderSize : size-chacha20poly1305.Overhead]
	binary.BigEndian.PutUint32(plaintext, uint32(len(message)))
	copy(plaintext[messageLengthSize:], message)
	return aead.Seal(envelope[:changeHeaderSize], changeNonce(page), plaintext, aad), nil
}

// changeEnvelopeSize is the smallest size class that holds a message of size bytes.
func changeEnvelopeSize(size int) int {
	total := size + changeOverhead
	if total <= MinChangeEnvelopeSize {
		return MinChangeEnvelopeSize
	}
	return 1 << bits.Len(uint(total-1))
}

func changeNonce(page uint32) []byte {
	return binary.BigEndian.AppendUint32(make([]byte, chacha20poly1305.NonceSize-4, chacha20poly1305.NonceSize), page)
}

func changeAAD(header []byte, userID, purpose, id string, page uint32) ([]byte, error) {
	aad := append(make([]byte, 0, len(header)+4*2+len(userID)+len(purpose)+len(id)+4), header...)
	return appendStrings(aad, userID, purpose, id, string(binary.BigEndian.AppendUint32(nil, page)))
}

// WrappedChangeKeySize is the size of each envelope of WrapChangeKey.
const WrappedChangeKeySize = hybridMinEnvelope + ChangeKeySize

// WrapChangeKey seals the key of a change or of a copy to one Worker, in the LMXS
// format. id is the ID of the change or of the copy, so the Hub cannot present the key
// of one change as the key of another one. The caller must have checked keys against
// its pin of that Worker.
func WrapChangeKey(keys *leapmuxv1.WorkerPublicKeys, workerID, purpose, id string, key []byte) ([]byte, error) {
	return wrapChangeKey(systemHybridEntropy, keys, workerID, purpose, id, key)
}

func wrapChangeKey(rnd hybridEntropy, keys *leapmuxv1.WorkerPublicKeys, workerID, purpose, id string, key []byte) ([]byte, error) {
	if len(key) != ChangeKeySize {
		return nil, fmt.Errorf("the key of a change is %d bytes, want %d", len(key), ChangeKeySize)
	}
	return sealHybrid(rnd, keys, key, workerID, purpose, id)
}

// OpenChangeKey opens an envelope of WrapChangeKey with the private keys of the Worker
// workerID.
func OpenChangeKey(receiver *noise.CompositeKeypair, workerID, purpose, id string, wrapped []byte) ([]byte, error) {
	if err := ValidateWrappedChangeKey(wrapped); err != nil {
		return nil, err
	}
	return openHybrid(receiver, wrapped, workerID, purpose, id)
}

// ValidateWrappedChangeKey checks what a reader without the key can check. The Hub
// stores no envelope that fails it.
func ValidateWrappedChangeKey(wrapped []byte) error {
	if len(wrapped) != WrappedChangeKeySize {
		return fmt.Errorf("the wrapped key is %d bytes, want %d", len(wrapped), WrappedChangeKeySize)
	}
	return validateHybridHeader(wrapped)
}
