package tunnel

import (
	"context"
	"encoding/hex"
	"fmt"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/workerkeys"
)

// WorkerKeyMismatchError carries both canonical public key bundles and their
// SHA-256 digests. The client compares the complete bundles to detect a change.
type WorkerKeyMismatchError struct {
	ExpectedPublicKeyHex  string
	PresentedPublicKeyHex string
	ExpectedFingerprint   string
	PresentedFingerprint  string
}

func (e *WorkerKeyMismatchError) Error() string {
	return fmt.Sprintf(
		"worker key mismatch: expected SHA-256 %s, the Hub announced SHA-256 %s",
		e.ExpectedFingerprint, e.PresentedFingerprint)
}

// ExpectedWorkerKeyPin is a KeyPinStore for one fixed expected Worker key set.
// It is the trust a tunnel request carries in: the caller has already decided
// which keys the Worker must present, so a matching announcement is accepted
// and a different one is refused.
//
// It is a stateless immutable pin policy -- it holds only the expected keys and
// records nothing -- so a matching Resolve returns a nil commit. There is no
// first contact to persist: the expectation came with the request.
type ExpectedWorkerKeyPin struct {
	keys *leapmuxv1.WorkerPublicKeys
}

// KeyPinStore is implemented by *ExpectedWorkerKeyPin.
var _ KeyPinStore = (*ExpectedWorkerKeyPin)(nil)

// NewExpectedWorkerKeyPin decodes and validates one canonical Worker key bundle.
func NewExpectedWorkerKeyPin(compositeHex string) (*ExpectedWorkerKeyPin, error) {
	if len(compositeHex) != hex.EncodedLen(workerkeys.BundleSize) {
		return nil, fmt.Errorf("the expected worker keys are %d hexadecimal characters, want %d", len(compositeHex), hex.EncodedLen(workerkeys.BundleSize))
	}
	for _, digit := range compositeHex {
		if (digit < '0' || digit > '9') && (digit < 'a' || digit > 'f') {
			return nil, fmt.Errorf("the expected worker keys must use lowercase hexadecimal")
		}
	}
	raw, err := hex.DecodeString(compositeHex)
	if err != nil {
		return nil, fmt.Errorf("decode the expected worker keys: %w", err)
	}
	keys, err := workerkeys.ParseBundle(raw)
	if err != nil {
		return nil, fmt.Errorf("the expected worker keys are unusable: %w", err)
	}
	return &ExpectedWorkerKeyPin{keys: keys}, nil
}

// Resolve reports whether the announced keys are the expected set.
//
// OpenChannel validates the announcement before it reaches Resolve, so this
// compares the full sets -- all three keys, never the fingerprints -- and
// returns a WorkerKeyMismatchError with both public key bundles when they differ.
// A match returns a nil commit: this pin writes nothing.
func (p *ExpectedWorkerKeyPin) Resolve(ctx context.Context, workerID string, publicKey, mlkemPublicKey, slhdsaPublicKey []byte) (func(context.Context) error, error) {
	presented := &leapmuxv1.WorkerPublicKeys{
		P521:   publicKey,
		Mlkem:  mlkemPublicKey,
		Slhdsa: slhdsaPublicKey,
	}
	if workerkeys.Equal(p.keys, presented) {
		return nil, nil
	}
	expectedBytes, err := workerkeys.Encode(p.keys)
	if err != nil {
		return nil, fmt.Errorf("encode expected Worker key bundle: %w", err)
	}
	presentedBytes, err := workerkeys.Encode(presented)
	if err != nil {
		return nil, fmt.Errorf("encode announced Worker key bundle: %w", err)
	}
	return nil, &WorkerKeyMismatchError{
		ExpectedPublicKeyHex:  hex.EncodeToString(expectedBytes),
		PresentedPublicKeyHex: hex.EncodeToString(presentedBytes),
		ExpectedFingerprint:   workerkeys.Fingerprint(p.keys),
		PresentedFingerprint:  workerkeys.Fingerprint(presented),
	}
}
