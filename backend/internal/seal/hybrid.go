// Package seal implements the two envelope formats that keep the data of an account
// away from the Hub, which stores each envelope until every Worker has its content:
//
//   - LMXC seals one change of the account store, or one page of a full copy, with a
//     key of its own (SealChange, SealCopy).
//   - LMXS seals this key to the public keys of one Worker (WrapChangeKey).
package seal

import (
	"crypto/ecdh"
	"crypto/hmac"
	"crypto/mlkem"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"hash"
	"math"

	"golang.org/x/crypto/blake2b"
	"golang.org/x/crypto/chacha20poly1305"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/noise"
	"github.com/leapmux/leapmux/internal/workerkeys"
)

const (
	hybridMagic    = "LMXS"
	hybridVersion  = 1
	hybridKDFLabel = "leapmux-hybrid-seal-v1"

	magicEnd             = len(hybridMagic)
	versionEnd           = magicEnd + 1
	hybridPointEnd       = versionEnd + contracts.P521PublicKeySize
	hybridHeaderSize     = hybridPointEnd + contracts.MlkemCiphertextSize
	hybridMinEnvelope    = hybridHeaderSize + chacha20poly1305.Overhead
	hybridExpandCounter  = 0x01
	hybridAEADNonceBytes = chacha20poly1305.NonceSize
)

// ErrOpen reports an envelope that does not open: the key, the context, or a byte
// of the envelope differs. It never says which, because the AEAD cannot tell.
var ErrOpen = errors.New("the envelope does not open with this key and context")

// hybridEntropy holds the random inputs of sealHybrid, which the vectors fix.
type hybridEntropy struct {
	p521Key     func() (*ecdh.PrivateKey, error)
	encapsulate func(ek *mlkem.EncapsulationKey1024) (sharedKey, ciphertext []byte)
}

var systemHybridEntropy = hybridEntropy{
	p521Key: noise.GenerateEphemeralP521Key,
	encapsulate: func(ek *mlkem.EncapsulationKey1024) (sharedKey, ciphertext []byte) {
		return ek.Encapsulate()
	},
}

// sealHybrid seals plaintext to keys. The associated data covers each value of context,
// and a reader must give the same ones.
func sealHybrid(rnd hybridEntropy, keys *leapmuxv1.WorkerPublicKeys, plaintext []byte, context ...string) ([]byte, error) {
	recipient, err := recipientFingerprint(keys)
	if err != nil {
		return nil, err
	}
	remote, err := noise.ParseP521PublicKey(keys.GetP521())
	if err != nil {
		return nil, err
	}
	encapsulationKey, err := mlkem.NewEncapsulationKey1024(keys.GetMlkem())
	if err != nil {
		return nil, fmt.Errorf("parse the Worker ML-KEM key: %w", err)
	}
	ephemeral, err := rnd.p521Key()
	if err != nil {
		return nil, fmt.Errorf("generate the ephemeral P-521 key: %w", err)
	}
	dhSecret, err := ephemeral.ECDH(remote)
	if err != nil {
		return nil, fmt.Errorf("agree on the P-521 secret: %w", err)
	}
	defer noise.Zero(dhSecret)
	kemSecret, kemCiphertext := rnd.encapsulate(encapsulationKey)
	defer noise.Zero(kemSecret)

	envelope := make([]byte, 0, hybridMinEnvelope+len(plaintext))
	envelope = append(envelope, hybridMagic...)
	envelope = append(envelope, hybridVersion)
	envelope = append(envelope, ephemeral.PublicKey().Bytes()...)
	envelope = append(envelope, kemCiphertext...)

	aad, err := hybridAAD(envelope, recipient, context...)
	if err != nil {
		return nil, err
	}
	aead, err := hybridAEAD(dhSecret, kemSecret, aad)
	if err != nil {
		return nil, err
	}
	return aead.Seal(envelope, make([]byte, hybridAEADNonceBytes), plaintext, aad), nil
}

// openHybrid opens an envelope that passed validateHybridHeader.
func openHybrid(key *noise.CompositeKeypair, envelope []byte, context ...string) ([]byte, error) {
	keys, err := workerkeys.Of(key)
	if err != nil {
		return nil, err
	}
	recipient, err := recipientFingerprint(keys)
	if err != nil {
		return nil, err
	}
	header := envelope[:hybridHeaderSize]
	remote, err := noise.ParseP521PublicKey(header[versionEnd:hybridPointEnd])
	if err != nil {
		return nil, err
	}
	dhSecret, err := key.ECDH(remote)
	if err != nil {
		return nil, fmt.Errorf("agree on the P-521 secret: %w", err)
	}
	defer noise.Zero(dhSecret)
	// A changed ciphertext gives another secret and no error, so the AEAD reports it.
	kemSecret, err := key.MlkemDecapsulationKey.Decapsulate(header[hybridPointEnd:])
	if err != nil {
		return nil, fmt.Errorf("decapsulate the ML-KEM secret: %w", err)
	}
	defer noise.Zero(kemSecret)
	aad, err := hybridAAD(header, recipient, context...)
	if err != nil {
		return nil, err
	}
	aead, err := hybridAEAD(dhSecret, kemSecret, aad)
	if err != nil {
		return nil, err
	}
	plaintext, err := aead.Open(nil, make([]byte, hybridAEADNonceBytes), envelope[hybridHeaderSize:], aad)
	if err != nil {
		return nil, ErrOpen
	}
	return plaintext, nil
}

// validateHybridHeader checks the magic, the version, and the ephemeral point of an
// envelope with at least hybridMinEnvelope bytes.
func validateHybridHeader(envelope []byte) error {
	if err := checkMagic(envelope, hybridMagic, hybridVersion); err != nil {
		return err
	}
	if _, err := noise.ParseP521PublicKey(envelope[versionEnd:hybridPointEnd]); err != nil {
		return fmt.Errorf("the ephemeral key of the envelope: %w", err)
	}
	return nil
}

func checkMagic(envelope []byte, magic string, version byte) error {
	if string(envelope[:magicEnd]) != magic {
		return fmt.Errorf("the envelope does not start with %s", magic)
	}
	if envelope[magicEnd] != version {
		return fmt.Errorf("the envelope has version %d, want %d", envelope[magicEnd], version)
	}
	return nil
}

func recipientFingerprint(keys *leapmuxv1.WorkerPublicKeys) ([sha256.Size]byte, error) {
	bundle, err := workerkeys.Encode(keys)
	if err != nil {
		return [sha256.Size]byte{}, err
	}
	return sha256.Sum256(bundle), nil
}

// hybridAAD covers the whole header, so a changed ephemeral key or ML-KEM
// ciphertext fails the authentication.
func hybridAAD(header []byte, recipient [sha256.Size]byte, context ...string) ([]byte, error) {
	aad := make([]byte, 0, len(header)+len(recipient)+256)
	aad = append(aad, header...)
	aad = append(aad, recipient[:]...)
	return appendStrings(aad, context...)
}

// appendStrings appends each value after its length, so no two lists of values
// give the same bytes.
func appendStrings(dst []byte, values ...string) ([]byte, error) {
	for _, value := range values {
		if value == "" || len(value) > math.MaxUint16 {
			return nil, fmt.Errorf("a context value is %d bytes, want 1 to %d", len(value), math.MaxUint16)
		}
		dst = binary.BigEndian.AppendUint16(dst, uint16(len(value)))
		dst = append(dst, value...)
	}
	return dst, nil
}

func hybridAEAD(dhSecret, kemSecret, aad []byte) (aeadCipher, error) {
	ikm := make([]byte, 0, len(dhSecret)+len(kemSecret))
	ikm = append(ikm, dhSecret...)
	ikm = append(ikm, kemSecret...)
	defer noise.Zero(ikm)
	prk := hmacBlake2b([]byte(hybridKDFLabel), ikm)
	defer noise.Zero(prk)
	key := hmacBlake2b(prk, aad, []byte{hybridExpandCounter})
	defer noise.Zero(key)
	return chacha20poly1305.New(key[:chacha20poly1305.KeySize])
}

// aeadCipher is the part of cipher.AEAD that this package uses.
type aeadCipher interface {
	Seal(dst, nonce, plaintext, additionalData []byte) []byte
	Open(dst, nonce, ciphertext, additionalData []byte) ([]byte, error)
}

// hmacBlake2b returns HMAC-BLAKE2b-512 over the concatenation of data.
func hmacBlake2b(key []byte, data ...[]byte) []byte {
	mac := hmac.New(func() hash.Hash {
		h, _ := blake2b.New512(nil) // An unkeyed hash never returns an error.
		return h
	}, key)
	for _, part := range data {
		mac.Write(part)
	}
	return mac.Sum(nil)
}
