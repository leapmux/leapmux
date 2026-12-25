// Package noise implements a hybrid post-quantum Noise_NK handshake and session
// management for end-to-end encrypted channels between Frontend and Worker.
//
// The protocol combines classical P-521 + ChaCha20-Poly1305 + BLAKE2b with
// post-quantum ML-KEM-1024 (FIPS 203) and SLH-DSA-SHAKE-256f (FIPS 205).
package noise

import (
	"bytes"
	"crypto/ecdh"
	"crypto/hmac"
	"crypto/mlkem"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"hash"
	"io"
	"sync"
	"sync/atomic"
	"time"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"

	"github.com/cloudflare/circl/sign/slhdsa"
	"golang.org/x/crypto/blake2b"
	"golang.org/x/crypto/chacha20poly1305"
)

const (
	hashLen = 64 // BLAKE2b output length.
	dhLen   = contracts.P521PublicKeySize
	keyLen  = 32 // ChaCha20-Poly1305 key length.
	modeLen = contracts.HandshakeModeSize

	postQuantumMessage1Size = modeLen + dhLen + contracts.MlkemPublicKeySize + contracts.MlkemCiphertextSize + 3*chacha20poly1305.Overhead
	postQuantumMessage2Size = modeLen + dhLen + contracts.MlkemCiphertextSize + 2*chacha20poly1305.Overhead + contracts.SlhdsaSignatureSize

	// RekeyGraceWindow is how long a previous receive CipherState stays live
	// for decryption after a successful in-band rekey. This unblocks traffic
	// during the rekey round trip: the initiator keeps encrypting under the old
	// send key until the Ack arrives, and frames it emitted just before the
	// swap can still be in flight on the wire (the Hub relay is FIFO per
	// channel, but the two directions are independent TCP streams). The
	// receiver tries the current key, then the previous one within this window.
	// Each retained key keeps its own nonce counter, so replayed old-key
	// frames are still rejected; after the window the previous key is zeroed
	// and an old-key frame fails closed. 10s accommodates a slow or contended
	// link where straddling frames may queue well beyond the bare RTT. See
	// issue #321.
	RekeyGraceWindow = 10 * time.Second
)

// ---- Composite Keypair ----

// CompositeKeypair holds P521, ML-KEM-1024, and SLH-DSA-SHAKE-256f key material.
type CompositeKeypair struct {
	// P-521 stays opaque and immutable. Accessors return owned encodings.
	p521PrivateKey *ecdh.PrivateKey

	// ML-KEM-1024
	MlkemDecapsulationKey *mlkem.DecapsulationKey1024

	// SLH-DSA-SHAKE-256f
	SlhdsaPublicKey  slhdsa.PublicKey
	SlhdsaPrivateKey slhdsa.PrivateKey
}

// P521PublicKeyBytes returns an owned uncompressed SEC 1 public point.
func (ck *CompositeKeypair) P521PublicKeyBytes() []byte {
	if ck == nil || ck.p521PrivateKey == nil {
		return nil
	}
	return ck.p521PrivateKey.PublicKey().Bytes()
}

// P521PrivateKeyBytes returns an owned fixed-width private scalar.
func (ck *CompositeKeypair) P521PrivateKeyBytes() []byte {
	if ck == nil || ck.p521PrivateKey == nil {
		return nil
	}
	return ck.p521PrivateKey.Bytes()
}

// ECDH returns the raw P-521 x-coordinate that the keypair shares with remote. The
// caller clears it after use. The scalar itself stays inside the keypair.
func (ck *CompositeKeypair) ECDH(remote *ecdh.PublicKey) ([]byte, error) {
	if ck == nil || ck.p521PrivateKey == nil {
		return nil, errors.New("noise: the keypair has no P-521 private key")
	}
	return ck.p521PrivateKey.ECDH(remote)
}

// MlkemPublicKeyBytes returns the ML-KEM-1024 encapsulation key bytes.
func (ck *CompositeKeypair) MlkemPublicKeyBytes() []byte {
	return ck.MlkemDecapsulationKey.EncapsulationKey().Bytes()
}

// SlhdsaPublicKeyBytes returns the SLH-DSA public key bytes.
func (ck *CompositeKeypair) SlhdsaPublicKeyBytes() ([]byte, error) {
	return ck.SlhdsaPublicKey.MarshalBinary()
}

// Fingerprint returns the SHA-256 digest of the complete public key bundle.
func (ck *CompositeKeypair) Fingerprint() string {
	slhdsaPub, _ := ck.SlhdsaPublicKeyBytes()
	return CompositeKeyFingerprint(ck.P521PublicKeyBytes(), ck.MlkemPublicKeyBytes(), slhdsaPub)
}

// GenerateCompositeKeypair generates P521 + ML-KEM-1024 + SLH-DSA-SHAKE-256f key material.
func GenerateCompositeKeypair() (*CompositeKeypair, error) {
	// P-521
	p521Priv, err := ecdh.P521().GenerateKey(rand.Reader)
	if err != nil {
		return nil, fmt.Errorf("generate P-521 key: %w", err)
	}

	// ML-KEM-1024
	mlkemDK, err := mlkem.GenerateKey1024()
	if err != nil {
		return nil, fmt.Errorf("generate ML-KEM-1024 key: %w", err)
	}

	// SLH-DSA-SHAKE-256f
	slhdsaPub, slhdsaPriv, err := slhdsa.GenerateKey(rand.Reader, slhdsa.SHAKE_256f)
	if err != nil {
		return nil, fmt.Errorf("generate SLH-DSA key: %w", err)
	}

	return &CompositeKeypair{
		p521PrivateKey:        p521Priv,
		MlkemDecapsulationKey: mlkemDK,
		SlhdsaPublicKey:       slhdsaPub,
		SlhdsaPrivateKey:      slhdsaPriv,
	}, nil
}

// RestoreCompositeKeypair reconstructs a CompositeKeypair from the PRIVATE
// halves of its key material: the P521 scalar, the ML-KEM-1024 decapsulation
// seed, and the SLH-DSA private key.
//
// Only the private halves are taken because each public half is derivable from
// them: the P521 public point from the scalar, the ML-KEM encapsulation key
// from the seed, and the SLH-DSA public key from the private key, which embeds
// it. A stored public half would be a second copy that can drift from the
// private half it belongs to — and once the Hub pins that copy, the drift is
// permanent.
//
// The SLH-DSA public key is RECOMPUTED, not trusted: circl's
// PrivateKey.PublicKey() returns the copy embedded in the private key without
// checking it, so a corrupt secret seed with an intact embedded public key
// would pin a key the Worker cannot sign for. FIPS 205's slh_keygen (Section
// 10.1, Algorithm 21) reads SK.seed, SK.prf and PK.seed in that order, so
// replaying the private key's first three n-byte fields through GenerateKey
// reproduces the keypair the private key was made from; the recomputed public
// key must match the embedded one. This costs one top-tree computation, about a
// twentieth of a signature. It cannot detect a corrupt SK.prf, which is harmless
// because every signature carries its own randomizer R.
func RestoreCompositeKeypair(p521Priv, mlkemSeed, slhdsaPrivBytes []byte) (*CompositeKeypair, error) {
	p521Key, err := ParseP521PrivateKey(p521Priv)
	if err != nil {
		return nil, fmt.Errorf("restore P-521 private key: %w", err)
	}

	mlkemDK, err := mlkem.NewDecapsulationKey1024(mlkemSeed)
	if err != nil {
		return nil, fmt.Errorf("parse ML-KEM decapsulation key: %w", err)
	}

	slhdsaPriv := slhdsa.PrivateKey{ID: slhdsa.SHAKE_256f}
	if err := slhdsaPriv.UnmarshalBinary(slhdsaPrivBytes); err != nil {
		return nil, fmt.Errorf("parse SLH-DSA private key: %w", err)
	}
	slhdsaPub := slhdsaPriv.PublicKey()

	// n is the byte length of each of the four n-byte fields the private key
	// holds (SK.seed, SK.prf, PK.seed, PK.root), so it is half a public key's
	// PK.seed||PK.root. circl exposes no accessor, and UnmarshalBinary has
	// already refused any length but 4n.
	n := contracts.SlhdsaPublicKeySize / 2
	recomputed, _, err := slhdsa.GenerateKey(bytes.NewReader(slhdsaPrivBytes[:3*n]), slhdsa.SHAKE_256f)
	if err != nil {
		return nil, fmt.Errorf("recompute SLH-DSA public key: %w", err)
	}
	if !recomputed.Equal(slhdsaPub) {
		return nil, errors.New("the SLH-DSA private key does not match its public key")
	}

	return &CompositeKeypair{
		p521PrivateKey:        p521Key,
		MlkemDecapsulationKey: mlkemDK,
		SlhdsaPublicKey:       slhdsaPub,
		SlhdsaPrivateKey:      slhdsaPriv,
	}, nil
}

// ValidateStaticPublicKeys checks the P-521 point and the ML-KEM coefficients.
// The SLH-DSA parser splits the bytes into a seed and a root, so its only
// structural requirement is the correct size.
func ValidateStaticPublicKeys(p521Pub, mlkemPub, slhdsaPub []byte) error {
	if _, err := ParseP521PublicKey(p521Pub); err != nil {
		return fmt.Errorf("worker %w", err)
	}
	if len(mlkemPub) != contracts.MlkemPublicKeySize {
		return fmt.Errorf("worker mlkem public key is %d bytes, want %d", len(mlkemPub), contracts.MlkemPublicKeySize)
	}
	if _, err := mlkem.NewEncapsulationKey1024(mlkemPub); err != nil {
		return fmt.Errorf("worker mlkem public key is not a valid ML-KEM-1024 encapsulation key: %w", err)
	}
	if len(slhdsaPub) != contracts.SlhdsaPublicKeySize {
		return fmt.Errorf("worker slhdsa public key is %d bytes, want %d", len(slhdsaPub), contracts.SlhdsaPublicKeySize)
	}
	return nil
}

// ---- Symmetric State (Noise protocol core) ----

type symmetricState struct {
	h    [hashLen]byte // handshake hash
	ck   [hashLen]byte // chaining key
	hasK bool
	k    [keyLen]byte // cipher key
	n    uint32       // nonce counter
}

func newSymmetricState(protocolName string) *symmetricState {
	ss := &symmetricState{}
	nameBytes := []byte(protocolName)
	if len(nameBytes) <= hashLen {
		copy(ss.h[:], nameBytes)
	} else {
		ss.h = blake2b.Sum512(nameBytes)
	}
	ss.ck = ss.h
	return ss
}

func (ss *symmetricState) mixHash(data []byte) {
	h, _ := blake2b.New512(nil)
	h.Write(ss.h[:])
	h.Write(data)
	copy(ss.h[:], h.Sum(nil))
}

func (ss *symmetricState) mixKey(ikm []byte) {
	ck, tempK := noiseHKDF(ss.ck[:], ikm)
	ss.ck = ck
	copy(ss.k[:], tempK[:keyLen])
	zeroBytes(ck[:])
	zeroBytes(tempK[:])
	ss.n = 0
	ss.hasK = true
}

func (ss *symmetricState) encryptAndHash(plaintext []byte) ([]byte, error) {
	if !ss.hasK {
		ss.mixHash(plaintext)
		out := make([]byte, len(plaintext))
		copy(out, plaintext)
		return out, nil
	}
	ct, err := aeadEncrypt(nil, ss.k[:], ss.n, ss.h[:], plaintext)
	if err != nil {
		return nil, err
	}
	ss.mixHash(ct)
	ss.n++
	return ct, nil
}

func (ss *symmetricState) decryptAndHash(ciphertext []byte) ([]byte, error) {
	if !ss.hasK {
		ss.mixHash(ciphertext)
		out := make([]byte, len(ciphertext))
		copy(out, ciphertext)
		return out, nil
	}
	pt, err := aeadDecrypt(ss.k[:], ss.n, ss.h[:], ciphertext)
	if err != nil {
		return nil, err
	}
	ss.mixHash(ciphertext)
	ss.n++
	return pt, nil
}

func (ss *symmetricState) split() (*CipherState, *CipherState) {
	tempK1, tempK2 := noiseHKDF(ss.ck[:], nil)
	var k1, k2 [keyLen]byte
	copy(k1[:], tempK1[:keyLen])
	copy(k2[:], tempK2[:keyLen])
	zeroBytes(tempK1[:])
	zeroBytes(tempK2[:])
	return &CipherState{k: k1}, &CipherState{k: k2}
}

// ---- CipherState (post-handshake) ----

// ErrCipherDestroyed reports use of a cipher after its session ended.
var ErrCipherDestroyed = errors.New("noise: cipher state destroyed")

// CipherState manages one transport direction. Its lock serializes encryption,
// decryption, rotation and destruction, including the previous key's timer.
// The caller still puts frames on the wire in nonce order.
type CipherState struct {
	mu            sync.Mutex
	k             [keyLen]byte
	n             atomic.Uint64
	destroyed     bool
	prev          *CipherState
	prevExpiresAt time.Time
	prevTimer     *time.Timer
}

// Encrypt encrypts plaintext using the cipher key and associated data, appends
// the ciphertext to dst, and returns the result. The ciphertext is
// contracts.NoiseAEADAuthTagSize bytes longer than plaintext.
//
// As for cipher.AEAD, pass plaintext[:0] as dst to encrypt in place. Otherwise the
// spare capacity of dst must not overlap plaintext.
func (cs *CipherState) Encrypt(dst, ad, plaintext []byte) ([]byte, error) {
	cs.mu.Lock()
	defer cs.mu.Unlock()
	if cs.destroyed {
		return nil, ErrCipherDestroyed
	}
	if len(plaintext) > contracts.MaxFramePlaintext {
		return nil, fmt.Errorf("noise: plaintext too large (%d > %d)", len(plaintext), contracts.MaxFramePlaintext)
	}
	n := cs.n.Load()
	if n > contracts.HardNonceLimit {
		return nil, fmt.Errorf("noise: send nonce exceeded hard limit")
	}
	ct, err := aeadEncrypt(dst, cs.k[:], uint32(n), ad, plaintext)
	if err != nil {
		return nil, err
	}
	cs.n.Add(1)
	return ct, nil
}

// Decrypt decrypts ciphertext using the cipher key, falling back to the
// previous-epoch key if it is still within the grace window. This keeps traffic
// flowing across the rekey round trip: the peer keeps encrypting under the old
// send key until it observes the rotation, so a frame it emitted just before
// the swap may still arrive after we rotated. Each retained key keeps its own
// nonce counter, so a replayed old-key frame is still rejected.
func (cs *CipherState) Decrypt(ad, ciphertext []byte) ([]byte, error) {
	cs.mu.Lock()
	defer cs.mu.Unlock()
	if cs.destroyed {
		return nil, ErrCipherDestroyed
	}
	n := cs.n.Load()
	if n > contracts.HardNonceLimit {
		return nil, fmt.Errorf("noise: receive nonce exceeded hard limit")
	}
	pt, err := aeadDecrypt(cs.k[:], uint32(n), ad, ciphertext)
	if err == nil {
		cs.n.Add(1)
		return pt, nil
	}
	if cs.prev != nil {
		if !time.Now().Before(cs.prevExpiresAt) {
			cs.clearPreviousLocked()
		} else if previousPlaintext, previousErr := cs.prev.tryDecrypt(ad, ciphertext); previousErr == nil {
			return previousPlaintext, nil
		}
	}
	return nil, err
}

// tryDecrypt decrypts without the prev fallback. Used by Decrypt for prev and
// by tests that want to assert the current key alone cannot decrypt a frame.
func (cs *CipherState) tryDecrypt(ad, ciphertext []byte) ([]byte, error) {
	n := cs.n.Load()
	if n > contracts.HardNonceLimit {
		return nil, fmt.Errorf("noise: receive nonce exceeded hard limit")
	}
	pt, err := aeadDecrypt(cs.k[:], uint32(n), ad, ciphertext)
	if err != nil {
		return nil, err
	}
	cs.n.Add(1)
	return pt, nil
}

// Nonce returns the current nonce value.
func (cs *CipherState) Nonce() uint64 {
	return cs.n.Load()
}

// SetNonceForTest sets the cipher nonce. For tests that need contracts.SoftNonceLimit /
// contracts.HardNonceLimit without encrypting billions of times. Do not use in production.
func (cs *CipherState) SetNonceForTest(n uint64) {
	cs.n.Store(n)
}

// NeedsRekey returns true if the nonce has exceeded the soft limit.
func (cs *CipherState) NeedsRekey() bool {
	return cs.n.Load() > contracts.SoftNonceLimit
}

// rekeyWithSecret derives a new cipher key that mixes fresh key-agreement
// entropy into the current key, then swaps it in as the active key.
//
// When retainPrev is true (the receive direction) the previous key is moved
// into cs.prev (zeroing any older retained key first) and marked live for
// RekeyGraceWindow, so in-flight frames encrypted under it can still be
// decrypted. When retainPrev is false (the send direction, which keeps no
// grace window) the previous key is zeroed and dropped instead — structurally,
// not via a follow-up clear step the caller must remember. The nonce resets to 0.
//
// The derivation applies the handshake's two HKDF stages to the transport key:
//
//	ck1 = HKDF(k, dhSecret)      // fresh P-521 ECDH(e_i, e_r)
//	ck2 = HKDF(ck1, pqSecret)    // static || ephemeral ML-KEM secret
//	k'  = ck2[0:32]
//
// Keyed off this CipherState's own k, so the two transport directions stay
// distinct (Send and Receive start from different keys and produce different
// k'). The inputs are the raw P-521 shared x-coordinate and the concatenated
// static and ephemeral ML-KEM secrets. This function clears both inputs.
//
// Fresh entropy prevents passive observation of the rekey and disclosure of
// the current traffic key from sufficing to derive the next key. The old
// traffic key authenticates rekey frames, so active compromise of that key
// also compromises that authentication.
func (cs *CipherState) rekeyWithSecret(dhSecret, pqSecret []byte, retainPrev bool) {
	cs.mu.Lock()
	defer cs.mu.Unlock()
	defer zeroBytes(dhSecret)
	defer zeroBytes(pqSecret)
	if cs.destroyed {
		return
	}

	chainingKey, unused := noiseHKDF(cs.k[:], dhSecret)
	zeroBytes(unused[:])
	newKey, unused := noiseHKDF(chainingKey[:], pqSecret)
	zeroBytes(chainingKey[:])
	zeroBytes(unused[:])

	cs.clearPreviousLocked()
	if retainPrev {
		previous := &CipherState{k: cs.k}
		previous.n.Store(cs.n.Load())
		cs.prev = previous
		cs.prevExpiresAt = time.Now().Add(RekeyGraceWindow)
		cs.prevTimer = time.AfterFunc(RekeyGraceWindow, func() {
			cs.mu.Lock()
			defer cs.mu.Unlock()
			if cs.prev == previous {
				cs.clearPreviousLocked()
			}
		})
	}

	copy(cs.k[:], newKey[:keyLen])
	cs.n.Store(0)
	zeroBytes(newKey[:])
}

// clearPreviousLocked wipes the previous key and stops its timer. The caller
// holds the cipher lock.
func (cs *CipherState) clearPreviousLocked() {
	if cs.prevTimer != nil {
		cs.prevTimer.Stop()
		cs.prevTimer = nil
	}
	if cs.prev != nil {
		zeroBytes(cs.prev.k[:])
		cs.prev = nil
	}
	cs.prevExpiresAt = time.Time{}
}

// ---- Session ----

// Session wraps send/receive CipherState objects for bidirectional
// encrypted communication after a completed handshake.
type Session struct {
	Send    *CipherState
	Receive *CipherState
}

// Encrypt encrypts plaintext using the send cipher and associated data, and
// appends the ciphertext to dst (see CipherState.Encrypt).
func (s *Session) Encrypt(dst, ad, plaintext []byte) ([]byte, error) {
	return s.Send.Encrypt(dst, ad, plaintext)
}

// Decrypt decrypts ciphertext using the receive cipher and associated data.
func (s *Session) Decrypt(ad, ciphertext []byte) ([]byte, error) {
	return s.Receive.Decrypt(ad, ciphertext)
}

// NeedsRekeyEither returns true if either direction's nonce has exceeded the
// soft limit. Used by in-band rekey policy so a one-sided traffic flood can
// still force rotation.
func (s *Session) NeedsRekeyEither() bool {
	return s.Send.NeedsRekey() || s.Receive.NeedsRekey()
}

// RekeySendWithSecret rotates the send CipherState with fresh DH + (optional)
// ML-KEM entropy. Call after the peer has accepted a rekey and the local send
// barrier (rekeyMu / SendGate frame permit) is ready to swap so no concurrent
// Encrypt observes a half-installed key. The send direction does not retain a
// previous key — only the receiver needs the grace window — so rekeyWithSecret
// is called with retainPrev=false, which zeroes the replaced key rather than
// promoting it to prev.
func (s *Session) RekeySendWithSecret(dhSecret, pqSecret []byte) {
	s.Send.rekeyWithSecret(dhSecret, pqSecret, false)
}

// RekeyReceiveWithSecret rotates the receive CipherState with fresh DH +
// (optional) ML-KEM entropy, retaining the previous key for RekeyGraceWindow so
// in-flight frames encrypted under it can still be decrypted. Call after
// decrypting a peer rekey frame that commits the switch, under the same lock
// that serializes Decrypt (the recvLoop is single-threaded on Go).
func (s *Session) RekeyReceiveWithSecret(dhSecret, pqSecret []byte) {
	s.Receive.rekeyWithSecret(dhSecret, pqSecret, true)
}

// zero destroys the cipher and wipes both epochs.
func (cs *CipherState) zero() {
	cs.mu.Lock()
	defer cs.mu.Unlock()
	zeroBytes(cs.k[:])
	cs.destroyed = true
	cs.clearPreviousLocked()
}

// Zero destroys both ciphers and erases their active and previous keys.
func (s *Session) Zero() {
	s.Send.zero()
	s.Receive.zero()
}

// ---- Handshake State (for two-step initiator) ----

// HandshakeState holds intermediate state between handshake messages.
type HandshakeState struct {
	ss         *symmetricState
	p521Scalar []byte
	mlkemSeed  []byte
	slhdsaPub  []byte
	mode       leapmuxv1.EncryptionMode
}

// GenerateEphemeralP521Key returns a key backed by the system CSPRNG.
// The caller can clear a copy from Bytes. crypto/ecdh owns the opaque key's
// internal scalar. Discard the key as soon as the public point and DH results
// have been derived.
func GenerateEphemeralP521Key() (*ecdh.PrivateKey, error) {
	return ecdh.P521().GenerateKey(rand.Reader)
}

// ParseP521PrivateKey decodes a fixed-width, nonzero P-521 scalar below the
// group order. The caller retains ownership of the input bytes.
func ParseP521PrivateKey(scalar []byte) (*ecdh.PrivateKey, error) {
	if len(scalar) != contracts.P521PrivateKeySize {
		return nil, fmt.Errorf("P-521 private key is %d bytes, want %d", len(scalar), contracts.P521PrivateKeySize)
	}
	key, err := ecdh.P521().NewPrivateKey(scalar)
	if err != nil {
		return nil, fmt.Errorf("invalid P-521 private key: %w", err)
	}
	return key, nil
}

// ParseP521PublicKey validates an uncompressed SEC 1 P-521 point.
func ParseP521PublicKey(encoded []byte) (*ecdh.PublicKey, error) {
	if len(encoded) != dhLen {
		return nil, fmt.Errorf("P-521 public key is %d bytes, want %d", len(encoded), dhLen)
	}
	if encoded[0] != 4 {
		return nil, errors.New("P-521 public key must start with the uncompressed SEC 1 prefix")
	}
	key, err := ecdh.P521().NewPublicKey(encoded)
	if err != nil {
		return nil, fmt.Errorf("invalid P-521 public key: %w", err)
	}
	return key, nil
}

// P521PublicFromScalar reconstructs the public point from a fixed-width scalar.
func P521PublicFromScalar(scalar []byte) ([]byte, error) {
	key, err := ParseP521PrivateKey(scalar)
	if err != nil {
		return nil, err
	}
	return key.PublicKey().Bytes(), nil
}

// DH returns the raw shared x-coordinate. The caller clears it after use.
func DH(localScalar, remotePoint []byte) ([]byte, error) {
	remote, err := ParseP521PublicKey(remotePoint)
	if err != nil {
		return nil, err
	}
	local, err := ParseP521PrivateKey(localScalar)
	if err != nil {
		return nil, err
	}
	return local.ECDH(remote)
}

// RekeyMaterial holds the validated fresh P-521 keys and both concatenated
// ML-KEM secrets for one rekey.
type RekeyMaterial struct {
	LocalEphemeralPriv *ecdh.PrivateKey
	PeerEphemeralPub   *ecdh.PublicKey
	PQSharedSecret     []byte
}

// DeriveRekeySecrets returns the raw P-521 x-coordinate and the 64-byte hybrid
// ML-KEM input. The caller clears both after rotating both directions.
func DeriveRekeySecrets(m RekeyMaterial) (dhSecret, pqSecret []byte, err error) {
	if m.LocalEphemeralPriv == nil || m.PeerEphemeralPub == nil ||
		m.LocalEphemeralPriv.Curve() != ecdh.P521() || m.PeerEphemeralPub.Curve() != ecdh.P521() {
		return nil, nil, errors.New("noise: rekey requires validated P-521 keys")
	}
	if len(m.PQSharedSecret) != 2*keyLen {
		return nil, nil, errors.New("noise: rekey requires both ML-KEM secrets")
	}
	dhSecret, err = m.LocalEphemeralPriv.ECDH(m.PeerEphemeralPub)
	if err != nil {
		return nil, nil, fmt.Errorf("noise: rekey P-521 agreement: %w", err)
	}
	return dhSecret, m.PQSharedSecret, nil
}

// RekeyPQOffer is the initiator's post-quantum half of one in-band rekey.
type RekeyPQOffer struct {
	StaticCiphertext   []byte
	EphemeralPublicKey []byte
	staticSharedSecret []byte
	ephemeralSeed      []byte
}

// OfferRekeyPQ creates the static encapsulation and ephemeral key of a
// post-quantum rekey.
func OfferRekeyPQ(workerMlkemPub []byte) (*RekeyPQOffer, error) {
	return offerRekeyPQ(systemEntropy, workerMlkemPub)
}

func offerRekeyPQ(rnd entropy, workerMlkemPub []byte) (*RekeyPQOffer, error) {
	workerKey, err := mlkem.NewEncapsulationKey1024(workerMlkemPub)
	if err != nil {
		return nil, fmt.Errorf("noise: parse worker ML-KEM encapsulation key: %w", err)
	}
	staticSharedSecret, staticCiphertext := rnd.encapsulate(workerKey)
	ephemeralKey, ephemeralSeed, err := rnd.mlkemKey()
	if err != nil {
		zeroBytes(staticSharedSecret)
		zeroBytes(staticCiphertext)
		zeroBytes(ephemeralSeed)
		return nil, fmt.Errorf("noise: generate rekey ML-KEM key: %w", err)
	}
	return &RekeyPQOffer{
		StaticCiphertext:   staticCiphertext,
		EphemeralPublicKey: ephemeralKey.EncapsulationKey().Bytes(),
		staticSharedSecret: staticSharedSecret,
		ephemeralSeed:      ephemeralSeed,
	}, nil
}

// Accept completes an offer with the Worker's ephemeral encapsulation. It
// zeroes the offer on every exit. The caller zeroes the returned secret.
func (o *RekeyPQOffer) Accept(ephemeralCiphertext []byte) (pqSecret []byte, err error) {
	defer o.Zero()
	if o == nil {
		return nil, errors.New("noise: missing rekey offer")
	}
	if len(o.staticSharedSecret) != keyLen {
		return nil, fmt.Errorf("noise: rekey offer has no valid static ML-KEM secret")
	}
	if len(ephemeralCiphertext) != contracts.MlkemCiphertextSize {
		return nil, fmt.Errorf("noise: rekey ephemeral ML-KEM ciphertext is %d bytes, want %d", len(ephemeralCiphertext), contracts.MlkemCiphertextSize)
	}
	ephemeralKey, err := mlkem.NewDecapsulationKey1024(o.ephemeralSeed)
	if err != nil {
		return nil, fmt.Errorf("noise: restore rekey ML-KEM key: %w", err)
	}
	ephemeralSharedSecret, err := ephemeralKey.Decapsulate(ephemeralCiphertext)
	if err != nil {
		return nil, fmt.Errorf("noise: decapsulate rekey ephemeral ML-KEM secret: %w", err)
	}
	defer zeroBytes(ephemeralSharedSecret)
	pqSecret = make([]byte, 0, 2*keyLen)
	pqSecret = append(pqSecret, o.staticSharedSecret...)
	pqSecret = append(pqSecret, ephemeralSharedSecret...)
	return pqSecret, nil
}

// Zero wipes an offer's secret and wire buffers. It is safe on a nil offer and
// safe to call more than once.
func (o *RekeyPQOffer) Zero() {
	if o == nil {
		return
	}
	zeroBytes(o.StaticCiphertext)
	zeroBytes(o.EphemeralPublicKey)
	zeroBytes(o.staticSharedSecret)
	zeroBytes(o.ephemeralSeed)
}

// AnswerRekeyPQ decapsulates the static secret and encapsulates to the
// initiator's ephemeral key.
func AnswerRekeyPQ(dk *mlkem.DecapsulationKey1024, staticCiphertext, ephemeralPublicKey []byte) (pqSecret, ephemeralCiphertext []byte, err error) {
	return answerRekeyPQ(systemEntropy, dk, staticCiphertext, ephemeralPublicKey)
}

func answerRekeyPQ(rnd entropy, dk *mlkem.DecapsulationKey1024, staticCiphertext, ephemeralPublicKey []byte) ([]byte, []byte, error) {
	request, err := ParseRekeyPQRequest(dk, staticCiphertext, ephemeralPublicKey)
	if err != nil {
		return nil, nil, err
	}
	return request.answer(rnd)
}

// RekeyPQRequest holds the validated ML-KEM portion of a rekey request.
type RekeyPQRequest struct {
	workerKey        *mlkem.DecapsulationKey1024
	staticCiphertext []byte
	ephemeralKey     *mlkem.EncapsulationKey1024
}

// ParseRekeyPQRequest validates the request's shape before the caller applies
// rekey rate policy.
func ParseRekeyPQRequest(dk *mlkem.DecapsulationKey1024, staticCiphertext, ephemeralPublicKey []byte) (RekeyPQRequest, error) {
	if dk == nil {
		return RekeyPQRequest{}, errors.New("noise: rekey requires a Worker ML-KEM key")
	}
	if len(staticCiphertext) != contracts.MlkemCiphertextSize {
		return RekeyPQRequest{}, fmt.Errorf("noise: rekey static ML-KEM ciphertext is %d bytes, want %d", len(staticCiphertext), contracts.MlkemCiphertextSize)
	}
	if len(ephemeralPublicKey) != contracts.MlkemPublicKeySize {
		return RekeyPQRequest{}, fmt.Errorf("noise: rekey ephemeral ML-KEM key is %d bytes, want %d", len(ephemeralPublicKey), contracts.MlkemPublicKeySize)
	}
	ephemeralKey, err := mlkem.NewEncapsulationKey1024(ephemeralPublicKey)
	if err != nil {
		return RekeyPQRequest{}, fmt.Errorf("noise: parse rekey ephemeral ML-KEM key: %w", err)
	}
	return RekeyPQRequest{workerKey: dk, staticCiphertext: staticCiphertext, ephemeralKey: ephemeralKey}, nil
}

// Answer completes the validated exchange once rekey policy allows it.
func (r RekeyPQRequest) Answer() (pqSecret, ephemeralCiphertext []byte, err error) {
	return r.answer(systemEntropy)
}

func (r RekeyPQRequest) answer(rnd entropy) (pqSecret, ephemeralCiphertext []byte, err error) {
	if r.workerKey == nil || r.ephemeralKey == nil {
		return nil, nil, errors.New("noise: rekey request has no validated ML-KEM keys")
	}
	staticSharedSecret, err := r.workerKey.Decapsulate(r.staticCiphertext)
	if err != nil {
		return nil, nil, fmt.Errorf("noise: decapsulate rekey static ML-KEM secret: %w", err)
	}
	defer zeroBytes(staticSharedSecret)
	ephemeralSharedSecret, ephemeralCiphertext := rnd.encapsulate(r.ephemeralKey)
	defer zeroBytes(ephemeralSharedSecret)
	pqSecret = make([]byte, 0, 2*keyLen)
	pqSecret = append(pqSecret, staticSharedSecret...)
	pqSecret = append(pqSecret, ephemeralSharedSecret...)
	return pqSecret, ephemeralCiphertext, nil
}

// ---- Channel Handshake ----

type entropy struct {
	p521Key     func() (*ecdh.PrivateKey, error)
	mlkemKey    func() (*mlkem.DecapsulationKey1024, []byte, error)
	encapsulate func(ek *mlkem.EncapsulationKey1024) (sharedKey, ciphertext []byte)
	signRandom  io.Reader
}

var systemEntropy = entropy{
	p521Key: GenerateEphemeralP521Key,
	mlkemKey: func() (*mlkem.DecapsulationKey1024, []byte, error) {
		key, err := mlkem.GenerateKey1024()
		if err != nil {
			return nil, nil, err
		}
		return key, key.Bytes(), nil
	},
	encapsulate: func(ek *mlkem.EncapsulationKey1024) (sharedKey, ciphertext []byte) {
		return ek.Encapsulate()
	},
	signRandom: rand.Reader,
}

// ProtocolNameForMode returns the suite label of a supported wire mode.
func ProtocolNameForMode(mode leapmuxv1.EncryptionMode) (string, error) {
	switch mode {
	case leapmuxv1.EncryptionMode_ENCRYPTION_MODE_POST_QUANTUM:
		return contracts.NoisePostQuantumProtocolName, nil
	default:
		return "", fmt.Errorf("noise: unsupported encryption mode %d", mode)
	}
}

func modePrefix(mode leapmuxv1.EncryptionMode) []byte {
	return binary.BigEndian.AppendUint32(nil, uint32(mode))
}

func checkHandshakeMode(message []byte, expected leapmuxv1.EncryptionMode) error {
	if len(message) < modeLen {
		return errors.New("noise: missing handshake encryption mode")
	}
	value := binary.BigEndian.Uint32(message[:modeLen])
	if value > uint32(1<<31-1) {
		return fmt.Errorf("noise: invalid handshake encryption mode %d", value)
	}
	mode := leapmuxv1.EncryptionMode(value)
	if _, err := ProtocolNameForMode(mode); err != nil {
		return err
	}
	if mode != expected {
		return fmt.Errorf("noise: handshake encryption mode %d does not match %d", mode, expected)
	}
	return nil
}

func handshakePrologue(workerID string, mode leapmuxv1.EncryptionMode) ([]byte, error) {
	if workerID == "" {
		return nil, errors.New("noise: Worker id is required for the channel handshake")
	}
	prologue := []byte(contracts.NoiseHandshakeContextLabel + "\x00")
	prologue = append(prologue, modePrefix(mode)...)
	return append(prologue, workerID...), nil
}

func mixStaticKeys(ss *symmetricState, p521Pub, mlkemPub, slhdsaPub []byte) {
	ss.mixHash(p521Pub)
	ss.mixHash(mlkemPub)
	ss.mixHash(slhdsaPub)
}

func handshakeSignatureInput(handshakeHash []byte) []byte {
	return append([]byte(contracts.NoiseHandshakeSignatureLabel+"\x00"), handshakeHash...)
}

// ResponderHandshake completes the exchange in the Worker's configured mode.
func ResponderHandshake(compositeKey *CompositeKeypair, workerID string, mode leapmuxv1.EncryptionMode, message1 []byte) (response []byte, session *Session, err error) {
	return responderHandshake(systemEntropy, compositeKey, workerID, mode, message1)
}

func responderHandshake(rnd entropy, compositeKey *CompositeKeypair, workerID string, mode leapmuxv1.EncryptionMode, message1 []byte) (response []byte, session *Session, err error) {
	protocolName, err := ProtocolNameForMode(mode)
	if err != nil {
		return nil, nil, err
	}
	if err := checkHandshakeMode(message1, mode); err != nil {
		return nil, nil, err
	}
	if len(message1) != postQuantumMessage1Size {
		return nil, nil, fmt.Errorf("noise: message1 wrong size: got %d, want %d", len(message1), postQuantumMessage1Size)
	}
	prologue, err := handshakePrologue(workerID, mode)
	if err != nil {
		return nil, nil, err
	}
	initiatorEphemeral := message1[modeLen : modeLen+dhLen]
	initiatorKey, err := ParseP521PublicKey(initiatorEphemeral)
	if err != nil {
		return nil, nil, fmt.Errorf("noise: parse message1 ephemeral: %w", err)
	}
	slhdsaPub, err := compositeKey.SlhdsaPublicKeyBytes()
	if err != nil {
		return nil, nil, fmt.Errorf("noise: marshal Worker SLH-DSA public key: %w", err)
	}
	ss := newSymmetricState(protocolName)
	defer ss.clear()
	ss.mixHash(prologue)
	mixStaticKeys(ss, compositeKey.P521PublicKeyBytes(), compositeKey.MlkemPublicKeyBytes(), slhdsaPub)

	offset := modeLen + dhLen
	ss.mixHash(initiatorEphemeral)
	dhES, err := compositeKey.ECDH(initiatorKey)
	if err != nil {
		return nil, nil, fmt.Errorf("noise: es DH(responder static, initiator ephemeral): %w", err)
	}
	ss.mixKey(dhES)
	zeroBytes(dhES)

	encryptedKeyLen := contracts.MlkemPublicKeySize + chacha20poly1305.Overhead
	ephemeralKeyBytes, err := ss.decryptAndHash(message1[offset : offset+encryptedKeyLen])
	if err != nil {
		return nil, nil, fmt.Errorf("noise: decrypt message1 ephemeral ML-KEM key: %w", err)
	}
	offset += encryptedKeyLen

	encryptedStaticLen := contracts.MlkemCiphertextSize + chacha20poly1305.Overhead
	staticCiphertext, err := ss.decryptAndHash(message1[offset : offset+encryptedStaticLen])
	if err != nil {
		return nil, nil, fmt.Errorf("noise: decrypt message1 static ML-KEM ciphertext: %w", err)
	}
	offset += encryptedStaticLen
	staticSharedSecret, err := compositeKey.MlkemDecapsulationKey.Decapsulate(staticCiphertext)
	if err != nil {
		return nil, nil, fmt.Errorf("noise: decapsulate message1 static ML-KEM secret: %w", err)
	}
	ss.mixKey(staticSharedSecret)
	zeroBytes(staticSharedSecret)
	if _, err := ss.decryptAndHash(message1[offset:]); err != nil {
		return nil, nil, fmt.Errorf("noise: decrypt message1 payload: %w", err)
	}
	ephemeralMlkemKey, err := mlkem.NewEncapsulationKey1024(ephemeralKeyBytes)
	if err != nil {
		return nil, nil, fmt.Errorf("noise: parse message1 ephemeral ML-KEM key: %w", err)
	}

	responderKey, err := rnd.p521Key()
	if err != nil {
		return nil, nil, fmt.Errorf("noise: generate responder ephemeral: %w", err)
	}
	responderEphemeral := responderKey.PublicKey().Bytes()
	ss.mixHash(responderEphemeral)
	dhEE, err := responderKey.ECDH(initiatorKey)
	if err != nil {
		return nil, nil, fmt.Errorf("noise: ee DH(responder ephemeral, initiator ephemeral): %w", err)
	}
	ss.mixKey(dhEE)
	zeroBytes(dhEE)

	message2 := binary.BigEndian.AppendUint32(make([]byte, 0, postQuantumMessage2Size), uint32(mode))
	message2 = append(message2, responderEphemeral...)
	ephemeralSharedSecret, ephemeralCiphertext := rnd.encapsulate(ephemeralMlkemKey)
	encryptedCiphertext, err := ss.encryptAndHash(ephemeralCiphertext)
	if err != nil {
		zeroBytes(ephemeralSharedSecret)
		return nil, nil, fmt.Errorf("noise: encrypt message2 ephemeral ML-KEM ciphertext: %w", err)
	}
	ss.mixKey(ephemeralSharedSecret)
	zeroBytes(ephemeralSharedSecret)
	message2 = append(message2, encryptedCiphertext...)
	encryptedPayload, err := ss.encryptAndHash(nil)
	if err != nil {
		return nil, nil, fmt.Errorf("noise: encrypt message2 payload: %w", err)
	}
	message2 = append(message2, encryptedPayload...)
	signature, err := compositeKey.SlhdsaPrivateKey.Sign(rnd.signRandom, handshakeSignatureInput(ss.h[:]), nil)
	if err != nil {
		return nil, nil, fmt.Errorf("noise: SLH-DSA sign: %w", err)
	}
	message2 = append(message2, signature...)
	send, receive := ss.split()
	return message2, &Session{Send: send, Receive: receive}, nil
}

// InitiatorHandshake1 creates the first message in the selected mode.
func InitiatorHandshake1(workerID string, mode leapmuxv1.EncryptionMode, remoteP521Pub, remoteMlkemPub, remoteSlhdsaPub []byte) (*HandshakeState, []byte, error) {
	return initiatorHandshake1(systemEntropy, workerID, mode, remoteP521Pub, remoteMlkemPub, remoteSlhdsaPub)
}

func initiatorHandshake1(rnd entropy, workerID string, mode leapmuxv1.EncryptionMode, remoteP521Pub, remoteMlkemPub, remoteSlhdsaPub []byte) (state *HandshakeState, message1 []byte, err error) {
	protocolName, err := ProtocolNameForMode(mode)
	if err != nil {
		return nil, nil, err
	}
	prologue, err := handshakePrologue(workerID, mode)
	if err != nil {
		return nil, nil, err
	}
	workerKey, err := ParseP521PublicKey(remoteP521Pub)
	if err != nil {
		return nil, nil, fmt.Errorf("noise: parse Worker P-521 key: %w", err)
	}
	workerMlkemKey, err := mlkem.NewEncapsulationKey1024(remoteMlkemPub)
	if err != nil {
		return nil, nil, fmt.Errorf("noise: parse Worker ML-KEM encapsulation key: %w", err)
	}
	state = &HandshakeState{
		ss:        newSymmetricState(protocolName),
		mode:      mode,
		slhdsaPub: append([]byte(nil), remoteSlhdsaPub...),
	}
	stateToClear := state
	defer func() {
		if err != nil {
			stateToClear.Clear()
			state = nil
			message1 = nil
		}
	}()
	state.ss.mixHash(prologue)
	mixStaticKeys(state.ss, remoteP521Pub, remoteMlkemPub, remoteSlhdsaPub)

	initiatorKey, err := rnd.p521Key()
	if err != nil {
		return nil, nil, fmt.Errorf("noise: generate initiator ephemeral: %w", err)
	}
	state.p521Scalar = initiatorKey.Bytes()
	initiatorEphemeral := initiatorKey.PublicKey().Bytes()
	state.ss.mixHash(initiatorEphemeral)
	dhES, err := initiatorKey.ECDH(workerKey)
	if err != nil {
		return nil, nil, fmt.Errorf("noise: es DH(initiator ephemeral, responder static): %w", err)
	}
	state.ss.mixKey(dhES)
	zeroBytes(dhES)

	message1 = binary.BigEndian.AppendUint32(make([]byte, 0, postQuantumMessage1Size), uint32(mode))
	message1 = append(message1, initiatorEphemeral...)
	var ephemeralKey *mlkem.DecapsulationKey1024
	ephemeralKey, state.mlkemSeed, err = rnd.mlkemKey()
	if err != nil {
		return nil, nil, fmt.Errorf("noise: generate initiator ephemeral ML-KEM key: %w", err)
	}
	encryptedKey, err := state.ss.encryptAndHash(ephemeralKey.EncapsulationKey().Bytes())
	if err != nil {
		return nil, nil, fmt.Errorf("noise: encrypt message1 ephemeral ML-KEM key: %w", err)
	}
	message1 = append(message1, encryptedKey...)

	staticSharedSecret, staticCiphertext := rnd.encapsulate(workerMlkemKey)
	encryptedCiphertext, err := state.ss.encryptAndHash(staticCiphertext)
	if err != nil {
		zeroBytes(staticSharedSecret)
		return nil, nil, fmt.Errorf("noise: encrypt message1 static ML-KEM ciphertext: %w", err)
	}
	state.ss.mixKey(staticSharedSecret)
	zeroBytes(staticSharedSecret)
	message1 = append(message1, encryptedCiphertext...)
	encryptedPayload, err := state.ss.encryptAndHash(nil)
	if err != nil {
		return nil, nil, fmt.Errorf("noise: encrypt message1 payload: %w", err)
	}
	message1 = append(message1, encryptedPayload...)
	return state, message1, nil
}

// Finish processes message 2 in the mode that created the state and returns the
// initiator's session. It clears the state on every exit.
func (hs *HandshakeState) Finish(message2 []byte) (*Session, error) {
	if hs == nil {
		return nil, fmt.Errorf("noise: handshake state is nil")
	}
	defer hs.Clear()
	if hs.ss == nil {
		return nil, fmt.Errorf("noise: handshake state is already cleared")
	}
	if err := checkHandshakeMode(message2, hs.mode); err != nil {
		return nil, err
	}
	if len(message2) != postQuantumMessage2Size {
		return nil, fmt.Errorf("noise: message2 wrong size: got %d, want %d", len(message2), postQuantumMessage2Size)
	}

	offset := modeLen
	responderEphemeral := message2[offset : offset+dhLen]
	offset += dhLen
	hs.ss.mixHash(responderEphemeral)
	dhEE, err := DH(hs.p521Scalar, responderEphemeral)
	if err != nil {
		return nil, fmt.Errorf("noise: ee DH(initiator ephemeral, responder ephemeral): %w", err)
	}
	hs.ss.mixKey(dhEE)
	zeroBytes(dhEE)
	encryptedCiphertextLen := contracts.MlkemCiphertextSize + chacha20poly1305.Overhead
	ephemeralCiphertext, err := hs.ss.decryptAndHash(message2[offset : offset+encryptedCiphertextLen])
	if err != nil {
		return nil, fmt.Errorf("noise: decrypt message2 ephemeral ML-KEM ciphertext: %w", err)
	}
	offset += encryptedCiphertextLen
	ephemeralKey, err := mlkem.NewDecapsulationKey1024(hs.mlkemSeed)
	if err != nil {
		return nil, fmt.Errorf("noise: restore initiator ephemeral ML-KEM key: %w", err)
	}
	ephemeralSharedSecret, err := ephemeralKey.Decapsulate(ephemeralCiphertext)
	if err != nil {
		return nil, fmt.Errorf("noise: decapsulate message2 ephemeral ML-KEM secret: %w", err)
	}
	hs.ss.mixKey(ephemeralSharedSecret)
	zeroBytes(ephemeralSharedSecret)
	encryptedPayloadLen := chacha20poly1305.Overhead
	if _, err := hs.ss.decryptAndHash(message2[offset : offset+encryptedPayloadLen]); err != nil {
		return nil, fmt.Errorf("noise: decrypt message2 payload: %w", err)
	}
	offset += encryptedPayloadLen
	slhdsaPub := slhdsa.PublicKey{ID: slhdsa.SHAKE_256f}
	if err := slhdsaPub.UnmarshalBinary(hs.slhdsaPub); err != nil {
		return nil, fmt.Errorf("noise: parse SLH-DSA public key: %w", err)
	}
	signature := message2[offset:]
	if !slhdsa.Verify(&slhdsaPub, slhdsa.NewMessage(handshakeSignatureInput(hs.ss.h[:])), signature, nil) {
		return nil, fmt.Errorf("noise: SLH-DSA signature verification failed")
	}
	cs1, cs2 := hs.ss.split()
	return &Session{Send: cs2, Receive: cs1}, nil
}

// ---- Key material zeroing ----

// zeroBytes overwrites a byte slice with zeros to limit key material lifetime in memory.
func zeroBytes(b []byte) {
	for i := range b {
		b[i] = 0
	}
}

// Zero overwrites a byte slice with zeros. It is the exported form of zeroBytes
// for callers outside the package (channel / tunnel rekey orchestrators) that
// must wipe fresh DH / ML-KEM secrets once both directions have rotated.
func Zero(b []byte) {
	zeroBytes(b)
}

// clear zeroes the symmetric state's sensitive fields after the handshake ends.
func (ss *symmetricState) clear() {
	zeroBytes(ss.ck[:])
	zeroBytes(ss.k[:])
	zeroBytes(ss.h[:])
	ss.hasK = false
	ss.n = 0
}

// Clear zeroes all sensitive fields in the HandshakeState. It is idempotent.
func (hs *HandshakeState) Clear() {
	if hs == nil {
		return
	}
	if hs.ss != nil {
		hs.ss.clear()
		hs.ss = nil
	}
	zeroBytes(hs.p521Scalar)
	zeroBytes(hs.mlkemSeed)
}

// ---- Crypto primitives ----

func blake2bHash() hash.Hash {
	h, _ := blake2b.New512(nil)
	return h
}

// noiseHKDF implements the Noise HKDF using HMAC-BLAKE2b.
func noiseHKDF(chainingKey, inputKeyMaterial []byte) (out1 [hashLen]byte, out2 [hashLen]byte) {
	mac := hmac.New(blake2bHash, chainingKey)
	mac.Write(inputKeyMaterial)
	var tempKey [hashLen]byte
	mac.Sum(tempKey[:0])

	mac = hmac.New(blake2bHash, tempKey[:])
	zeroBytes(tempKey[:])
	mac.Write([]byte{1})
	mac.Sum(out1[:0])

	mac.Reset()
	mac.Write(out1[:])
	mac.Write([]byte{2})
	mac.Sum(out2[:0])
	return
}

// aeadEncrypt encrypts with ChaCha20-Poly1305 and appends the ciphertext to dst.
func aeadEncrypt(dst, key []byte, nonce uint32, ad, plaintext []byte) ([]byte, error) {
	aead, err := chacha20poly1305.New(key)
	if err != nil {
		return nil, err
	}
	nonceBytes := make([]byte, chacha20poly1305.NonceSize)
	nonceBytes[4] = byte(nonce)
	nonceBytes[5] = byte(nonce >> 8)
	nonceBytes[6] = byte(nonce >> 16)
	nonceBytes[7] = byte(nonce >> 24)
	return aead.Seal(dst, nonceBytes, plaintext, ad), nil
}

// aeadDecrypt decrypts with ChaCha20-Poly1305.
func aeadDecrypt(key []byte, nonce uint32, ad, ciphertext []byte) ([]byte, error) {
	aead, err := chacha20poly1305.New(key)
	if err != nil {
		return nil, err
	}
	nonceBytes := make([]byte, chacha20poly1305.NonceSize)
	nonceBytes[4] = byte(nonce)
	nonceBytes[5] = byte(nonce >> 8)
	nonceBytes[6] = byte(nonce >> 16)
	nonceBytes[7] = byte(nonce >> 24)
	return aead.Open(nil, nonceBytes, ciphertext, ad)
}
