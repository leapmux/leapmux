package accountstoretest

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"slices"

	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/seal"
	"github.com/leapmux/leapmux/internal/util/tofupins"
)

// Sealer is a cheap seal for one Worker. It checks what the real one checks: the user, the
// purpose, the ID, the page, the receiver, and the key. It hides nothing.
type Sealer struct {
	Hub      *Hub
	WorkerID string
	// BreakCopy damages the next full copy.
	BreakCopy bool
}

type header struct {
	User, Purpose, ID string
	Page              uint32
	Key               []byte
}

func keyOf(id string) []byte {
	sum := sha256.Sum256([]byte("key of " + id))
	return sum[:]
}

func envelope(h header, message []byte) []byte {
	head, err := json.Marshal(h)
	if err != nil {
		panic(err)
	}
	size := seal.MinChangeEnvelopeSize
	for size < 8+len(head)+len(message) {
		size *= 2
	}
	out := make([]byte, size)
	binary.BigEndian.PutUint32(out, uint32(len(head)))
	binary.BigEndian.PutUint32(out[4:], uint32(len(message)))
	copy(out[8:], head)
	copy(out[8+len(head):], message)
	return out
}

// SealChange remembers the readable objects of the change also.
func (s *Sealer) SealChange(userID, changeID string, message []byte) ([]byte, []byte, error) {
	s.Hub.Remember(changeID, message)
	key := keyOf(changeID)
	return envelope(header{User: userID, Purpose: seal.PurposeAccountChange, ID: changeID, Key: key}, message), key, nil
}

// SealCopy packs each page.
func (s *Sealer) SealCopy(userID, copyID string, pages [][]byte) ([][]byte, []byte, error) {
	key := keyOf(copyID)
	out := make([][]byte, len(pages))
	for i, page := range pages {
		h := header{User: userID, Purpose: seal.PurposeAccountCopy, ID: copyID, Page: uint32(i + 1), Key: key}
		if s.BreakCopy {
			h.ID = "another copy"
			s.Hub.BrokenCopies[copyID] = true
		}
		out[i] = envelope(h, page)
	}
	s.BreakCopy = false
	return out, key, nil
}

// Wrap packs a key for one Worker.
func (s *Sealer) Wrap(_ *leapmuxv1.WorkerPublicKeys, workerID, purpose, id string, key []byte) ([]byte, error) {
	out := make([]byte, seal.WrappedChangeKeySize)
	copy(out, bytes.Join([][]byte{[]byte(workerID), []byte(purpose), []byte(id), key}, []byte{0}))
	return out, nil
}

// Unwrap opens only a key for this Worker.
func (s *Sealer) Unwrap(workerID, purpose, id string, wrapped []byte) ([]byte, error) {
	parts := bytes.SplitN(wrapped, []byte{0}, 4)
	if len(parts) != 4 || string(parts[0]) != workerID || workerID != s.WorkerID || string(parts[1]) != purpose || string(parts[2]) != id {
		return nil, seal.ErrOpen
	}
	return parts[3][:seal.ChangeKeySize], nil
}

// Open opens an envelope of SealChange or of SealCopy.
func (s *Sealer) Open(key []byte, userID, purpose, id string, page uint32, sealed []byte) ([]byte, error) {
	head, size := binary.BigEndian.Uint32(sealed), binary.BigEndian.Uint32(sealed[4:])
	var h header
	if err := json.Unmarshal(sealed[8:8+head], &h); err != nil {
		return nil, err
	}
	if h.User != userID || h.Purpose != purpose || h.ID != id || h.Page != page || !bytes.Equal(h.Key, key) {
		return nil, seal.ErrOpen
	}
	return slices.Clone(sealed[8+head : 8+head+size]), nil
}

// Pins remembers the keys of the Workers like the file of the pins, without a file.
type Pins struct {
	Keys map[string]*leapmuxv1.WorkerPublicKeys
	// Err is the result of each call while it is set.
	Err error
}

// NewPins returns pins that know no Worker.
func NewPins() *Pins { return &Pins{Keys: map[string]*leapmuxv1.WorkerPublicKeys{}} }

// Resolve compares keys with the ones of the first contact.
func (p *Pins) Resolve(_ context.Context, workerID string, keys *leapmuxv1.WorkerPublicKeys) (func(context.Context) error, error) {
	if p.Err != nil {
		return nil, p.Err
	}
	if known := p.Keys[workerID]; known != nil && !proto.Equal(known, keys) {
		return nil, tofupins.ErrKeyMismatch
	}
	return func(context.Context) error { p.Keys[workerID] = keys; return nil }, nil
}
