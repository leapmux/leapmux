package accountstore

import (
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/noise"
	"github.com/leapmux/leapmux/internal/seal"
)

// Sealer protects the changes from the Hub. The random histories of the tests use a cheap
// one, because one real key costs more than a millisecond.
type Sealer interface {
	SealChange(userID, changeID string, message []byte) (envelope, key []byte, err error)
	SealCopy(userID, copyID string, pages [][]byte) (envelopes [][]byte, key []byte, err error)
	// Wrap seals a key to a Worker. purpose and id are the ones of the text that it opens.
	Wrap(keys *leapmuxv1.WorkerPublicKeys, workerID, purpose, id string, key []byte) ([]byte, error)
	// Unwrap opens a key that another machine sealed to this one.
	Unwrap(workerID, purpose, id string, wrapped []byte) (key []byte, err error)
	Open(key []byte, userID, purpose, id string, page uint32, envelope []byte) ([]byte, error)
}

// NewSealer returns the real Sealer. private belongs to this Worker.
func NewSealer(private *noise.CompositeKeypair) Sealer { return sealer{private: private} }

type sealer struct{ private *noise.CompositeKeypair }

func (sealer) SealChange(userID, changeID string, message []byte) ([]byte, []byte, error) {
	return seal.SealChange(userID, changeID, message)
}

func (sealer) SealCopy(userID, copyID string, pages [][]byte) ([][]byte, []byte, error) {
	return seal.SealCopy(userID, copyID, pages)
}

func (sealer) Wrap(keys *leapmuxv1.WorkerPublicKeys, workerID, purpose, id string, key []byte) ([]byte, error) {
	return seal.WrapChangeKey(keys, workerID, purpose, id, key)
}

func (s sealer) Unwrap(workerID, purpose, id string, wrapped []byte) ([]byte, error) {
	return seal.OpenChangeKey(s.private, workerID, purpose, id, wrapped)
}

func (sealer) Open(key []byte, userID, purpose, id string, page uint32, envelope []byte) ([]byte, error) {
	return seal.OpenChange(key, userID, purpose, id, page, envelope)
}
