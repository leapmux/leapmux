// Package workerkeys is the one definition of a Worker's wire public keys: the
// set a Worker registers with, repeats in every WorkerHello, and the Hub pins.
//
// A leaf package on purpose. It imports only the generated protobuf types and
// internal/noise, so the store, the Hub service, the solo launcher and the
// Worker client can all share one definition of the set without pulling one
// another's dependencies in.
package workerkeys

import (
	"bytes"
	"errors"
	"fmt"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/noise"
)

// BundleSize is the size of the canonical concatenation of public keys.
const BundleSize = contracts.P521PublicKeySize + contracts.MlkemPublicKeySize + contracts.SlhdsaPublicKeySize

// Encode validates and serializes the keys in canonical bundle order.
func Encode(keys *leapmuxv1.WorkerPublicKeys) ([]byte, error) {
	if err := Validate(keys); err != nil {
		return nil, err
	}
	encoded := make([]byte, 0, BundleSize)
	encoded = append(encoded, keys.GetP521()...)
	encoded = append(encoded, keys.GetMlkem()...)
	return append(encoded, keys.GetSlhdsa()...), nil
}

// ParseBundle validates the canonical representation and owns the returned bytes.
func ParseBundle(encoded []byte) (*leapmuxv1.WorkerPublicKeys, error) {
	if len(encoded) != BundleSize {
		return nil, fmt.Errorf("the Worker key bundle is %d bytes, want %d", len(encoded), BundleSize)
	}
	const pointEnd = contracts.P521PublicKeySize
	const mlkemEnd = pointEnd + contracts.MlkemPublicKeySize
	keys := &leapmuxv1.WorkerPublicKeys{
		P521:   bytes.Clone(encoded[:pointEnd]),
		Mlkem:  bytes.Clone(encoded[pointEnd:mlkemEnd]),
		Slhdsa: bytes.Clone(encoded[mlkemEnd:]),
	}
	if err := Validate(keys); err != nil {
		return nil, err
	}
	return keys, nil
}

// Validate reports whether keys is a complete set of static public keys.
//
// A set is complete or it is nothing: all three keys are the Worker's identity,
// whatever handshake the connection later negotiates, so a partial set is
// always refused. A correctly sized key can still be one that every handshake
// refuses, and a pin can never change afterwards.
// noise.ValidateStaticPublicKeys states what the handshake requires of each key.
func Validate(keys *leapmuxv1.WorkerPublicKeys) error {
	if keys == nil {
		return errors.New("the worker public keys are missing")
	}
	return noise.ValidateStaticPublicKeys(keys.GetP521(), keys.GetMlkem(), keys.GetSlhdsa())
}

// Of returns the wire public keys of a composite keypair.
//
// It validates its own result, so its error is real: circl's PublicKey.MarshalBinary
// never fails, and a zero-value key marshals to empty bytes with no error at all.
func Of(ck *noise.CompositeKeypair) (*leapmuxv1.WorkerPublicKeys, error) {
	if ck == nil {
		return nil, errors.New("the worker's composite keypair is missing")
	}
	if ck.MlkemDecapsulationKey == nil {
		return nil, errors.New("the worker's composite keypair has no ML-KEM key")
	}
	slhdsa, err := ck.SlhdsaPublicKeyBytes()
	if err != nil {
		return nil, fmt.Errorf("marshal the worker's slhdsa public key: %w", err)
	}
	keys := &leapmuxv1.WorkerPublicKeys{
		P521:   ck.P521Public,
		Mlkem:  ck.MlkemPublicKeyBytes(),
		Slhdsa: slhdsa,
	}
	if err := Validate(keys); err != nil {
		return nil, err
	}
	return keys, nil
}

// Equal reports whether two sets hold the same three keys.
//
// The key set is the three keys, and an unknown field is not part of it, so
// Equal compares the three fields, not the messages: proto.Equal also compares
// unknown fields.
func Equal(a, b *leapmuxv1.WorkerPublicKeys) bool {
	return bytes.Equal(a.GetP521(), b.GetP521()) &&
		bytes.Equal(a.GetMlkem(), b.GetMlkem()) &&
		bytes.Equal(a.GetSlhdsa(), b.GetSlhdsa())
}

// Fingerprint returns the lowercase hexadecimal SHA-256 digest of the bundle.
func Fingerprint(keys *leapmuxv1.WorkerPublicKeys) string {
	return noise.CompositeKeyFingerprint(keys.GetP521(), keys.GetMlkem(), keys.GetSlhdsa())
}
