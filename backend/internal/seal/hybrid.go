// Package seal implements the two stored envelope formats that keep account
// metadata away from the Hub:
//
//   - LMXS seals a payload to the public keys of one Worker (SealHybrid).
//   - LMXM seals the private metadata of a workspace with an account metadata key
//     (SealWorkspaceMeta).
//
// It also reads and writes the Recovery Key, the text form of a keyring.
//
// frontend/src/lib/metadataCrypto.ts implements the same formats. The files
// testdata/hybrid_seal_vectors.json and testdata/metadata_seal_vectors.json hold
// the vectors that both implementations must reproduce.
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

// PurposeAccountKeyring is the purpose of an LMXS envelope that holds an
// AccountMetadataKeyring. The purpose is part of the associated data, so an
// envelope of another purpose never opens as a keyring.
const PurposeAccountKeyring = "account-keyring"

const (
	magicEnd             = len(contracts.HybridSealMagic)
	versionEnd           = magicEnd + 1
	hybridPointEnd       = versionEnd + contracts.P521PublicKeySize
	hybridHeaderSize     = hybridPointEnd + contracts.MlkemCiphertextSize
	hybridMinEnvelope    = hybridHeaderSize + chacha20poly1305.Overhead
	hybridMaxPlaintext   = contracts.HybridSealMaxEnvelopeBytes - hybridMinEnvelope
	hybridExpandCounter  = 0x01
	hybridAEADNonceBytes = chacha20poly1305.NonceSize
)

// ErrOpen reports an envelope that does not open: the key, the context, or a byte
// of the envelope differs. It never says which, because the AEAD cannot tell.
var ErrOpen = errors.New("the envelope does not open with this key and context")

// hybridEntropy holds the random inputs of SealHybrid, which the vectors fix.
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

// SealHybrid seals plaintext to the Worker that holds the private half of keys.
// The caller must have checked keys against its pin of that Worker.
func SealHybrid(keys *leapmuxv1.WorkerPublicKeys, workerID, purpose string, plaintext []byte) ([]byte, error) {
	return sealHybrid(systemHybridEntropy, keys, workerID, purpose, plaintext)
}

func sealHybrid(rnd hybridEntropy, keys *leapmuxv1.WorkerPublicKeys, workerID, purpose string, plaintext []byte) ([]byte, error) {
	if len(plaintext) > hybridMaxPlaintext {
		return nil, fmt.Errorf("the payload is %d bytes, and an envelope holds at most %d", len(plaintext), hybridMaxPlaintext)
	}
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
	envelope = append(envelope, contracts.HybridSealMagic...)
	envelope = append(envelope, contracts.HybridSealVersion)
	envelope = append(envelope, ephemeral.PublicKey().Bytes()...)
	envelope = append(envelope, kemCiphertext...)

	aad, err := hybridAAD(envelope, recipient, workerID, purpose)
	if err != nil {
		return nil, err
	}
	aead, err := hybridAEAD(dhSecret, kemSecret, aad)
	if err != nil {
		return nil, err
	}
	return aead.Seal(envelope, make([]byte, hybridAEADNonceBytes), plaintext, aad), nil
}

// OpenHybrid opens an envelope that a client sealed to key for workerID and purpose.
func OpenHybrid(key *noise.CompositeKeypair, workerID, purpose string, envelope []byte) ([]byte, error) {
	if err := ValidateHybridHeader(envelope); err != nil {
		return nil, err
	}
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
	aad, err := hybridAAD(header, recipient, workerID, purpose)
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

// ValidateHybridHeader checks what a reader without the key can check: the magic,
// the version, the size, and the ephemeral point. The Hub stores no envelope that
// fails it.
func ValidateHybridHeader(envelope []byte) error {
	if len(envelope) < hybridMinEnvelope || len(envelope) > contracts.HybridSealMaxEnvelopeBytes {
		return fmt.Errorf("the sealed keyring is %d bytes, want %d to %d", len(envelope), hybridMinEnvelope, contracts.HybridSealMaxEnvelopeBytes)
	}
	if err := checkMagic(envelope, contracts.HybridSealMagic, contracts.HybridSealVersion); err != nil {
		return err
	}
	if _, err := noise.ParseP521PublicKey(envelope[versionEnd:hybridPointEnd]); err != nil {
		return fmt.Errorf("the ephemeral key of the sealed keyring: %w", err)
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
func hybridAAD(header []byte, recipient [sha256.Size]byte, workerID, purpose string) ([]byte, error) {
	aad := make([]byte, 0, len(header)+len(recipient)+4+len(workerID)+len(purpose))
	aad = append(aad, header...)
	aad = append(aad, recipient[:]...)
	return appendStrings(aad, workerID, purpose)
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
	prk := hmacBlake2b([]byte(contracts.HybridSealKdfLabel), ikm)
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
