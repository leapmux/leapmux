// Package workerkeystest is the shared WorkerPublicKeys fixture for tests. It
// ends in "test" so TestShippedBinaryLinksNoTestSupport keeps it out of the
// shipped binary, and it lives beside workerkeys so workermgrtest does not have
// to import storetest's dependencies.
package workerkeystest

import (
	"bytes"
	"crypto/mlkem"
	"crypto/sha512"
	"encoding/binary"
	"fmt"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/noise"
	"github.com/leapmux/leapmux/internal/workerkeys"
)

// SeededWorkerFill is the fill byte most fixtures use. It packs the alternating
// ML-KEM coefficients 0x242 and 0x424, both below the 3329 modulus, so the set
// is valid.
const SeededWorkerFill = 0x42

// Keys returns a complete deterministic key set. The fill chooses a nonzero
// P-521 scalar and the bytes of both PQ public keys.
//
// It panics when the set fails workerkeys.Validate: a fill byte with a nibble
// above 0xC packs an ML-KEM coefficient above the modulus 3329, and a clear
// panic at the fixture beats a confusing refusal in some later assertion.
func Keys(fill byte) *leapmuxv1.WorkerPublicKeys {
	scalar := make([]byte, contracts.P521PrivateKeySize)
	binary.BigEndian.PutUint16(scalar[len(scalar)-2:], uint16(fill)+1)
	point, err := noise.P521PublicFromScalar(scalar)
	if err != nil {
		panic(err)
	}
	keys := &leapmuxv1.WorkerPublicKeys{
		P521:   point,
		Mlkem:  bytes.Repeat([]byte{fill}, contracts.MlkemPublicKeySize),
		Slhdsa: bytes.Repeat([]byte{fill}, contracts.SlhdsaPublicKeySize),
	}
	if err := workerkeys.Validate(keys); err != nil {
		panic(fmt.Sprintf("workerkeystest: fill byte %#x does not make a valid key set: %v", fill, err))
	}
	return keys
}

// LabeledKeys provides distinct deterministic structural keys for storage tests.
// Use GenerateCompositeKeypair for a peer that must prove possession.
func LabeledKeys(label string) *leapmuxv1.WorkerPublicKeys {
	seed := sha512.Sum512([]byte(label))
	scalar := make([]byte, contracts.P521PrivateKeySize)
	copy(scalar[1:], seed[:])
	scalar[len(scalar)-1] = 1
	point, err := noise.P521PublicFromScalar(scalar)
	if err != nil {
		panic(err)
	}
	kem, err := mlkem.NewDecapsulationKey1024(seed[:])
	if err != nil {
		panic(err)
	}
	return &leapmuxv1.WorkerPublicKeys{P521: point, Mlkem: kem.EncapsulationKey().Bytes(), Slhdsa: seed[:]}
}

// LabeledKeyParts returns one structurally valid bundle with independently
// labeled keys. Tests use it when only one algorithm changes between opens.
func LabeledKeyParts(p521, mlkem, slhdsa string) *leapmuxv1.WorkerPublicKeys {
	return &leapmuxv1.WorkerPublicKeys{
		P521:   LabeledKeys(p521).GetP521(),
		Mlkem:  LabeledKeys(mlkem).GetMlkem(),
		Slhdsa: LabeledKeys(slhdsa).GetSlhdsa(),
	}
}
