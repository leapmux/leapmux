package noise

import (
	"bytes"
	"crypto/ecdh"
	"crypto/mlkem"
	"crypto/mlkem/mlkemtest"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/cloudflare/circl/sign/slhdsa"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/blake2b"
	"golang.org/x/crypto/chacha20poly1305"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/testutil"
)

const testWorkerID = "worker-test"
const testMode = leapmuxv1.EncryptionMode_ENCRYPTION_MODE_POST_QUANTUM

var updateVectors = flag.Bool("update-vectors", false, "write the Noise conformance vectors")

func slhdsaPublicKey(t *testing.T, key *CompositeKeypair) []byte {
	t.Helper()
	publicKey, err := key.SlhdsaPublicKeyBytes()
	require.NoError(t, err)
	return publicKey
}

// The contract states these sizes for both languages, and the handshake runs on
// these libraries. A size that differed from theirs would refuse every valid
// worker or admit a value that the handshake cannot use.
func TestSizeContractsMatchTheCryptographyLibraries(t *testing.T) {
	key, err := GenerateEphemeralP521Key()
	require.NoError(t, err)
	assert.Len(t, key.PublicKey().Bytes(), contracts.P521PublicKeySize)
	assert.Len(t, key.Bytes(), contracts.P521PrivateKeySize)
	secret, err := key.ECDH(key.PublicKey())
	require.NoError(t, err)
	defer Zero(secret)
	assert.Len(t, secret, contracts.P521SharedSecretSize)
	assert.Equal(t, mlkem.EncapsulationKeySize1024, contracts.MlkemPublicKeySize)
	assert.Equal(t, mlkem.CiphertextSize1024, contracts.MlkemCiphertextSize)
	assert.Equal(t, slhdsa.SHAKE_256f.Scheme().PublicKeySize(), contracts.SlhdsaPublicKeySize)
	assert.Equal(t, slhdsa.SHAKE_256f.Scheme().SignatureSize(), contracts.SlhdsaSignatureSize)
	assert.Equal(t, chacha20poly1305.Overhead, contracts.NoiseAEADAuthTagSize)
}

// The sizes of a real keypair, as the second opinion on each library constant.
func TestGeneratedKeysHaveTheContractSizes(t *testing.T) {
	key, err := GenerateCompositeKeypair()
	require.NoError(t, err)
	slhdsaPub, err := key.SlhdsaPublicKeyBytes()
	require.NoError(t, err)

	assert.Len(t, key.P521PublicKeyBytes(), contracts.P521PublicKeySize)
	assert.Len(t, key.MlkemPublicKeyBytes(), contracts.MlkemPublicKeySize)
	assert.Len(t, slhdsaPub, contracts.SlhdsaPublicKeySize)
}

func TestCompositeKeypairOwnsP521Material(t *testing.T) {
	key, err := GenerateCompositeKeypair()
	require.NoError(t, err)
	originalPublic := key.P521PublicKeyBytes()
	originalPrivate := key.P521PrivateKeyBytes()

	publicView := key.P521PublicKeyBytes()
	privateView := key.P521PrivateKeyBytes()
	publicView[1] ^= 0xff
	privateView[len(privateView)-1] ^= 0xff

	assert.Equal(t, originalPublic, key.P521PublicKeyBytes())
	assert.Equal(t, originalPrivate, key.P521PrivateKeyBytes())

	slhdsaPrivate, err := key.SlhdsaPrivateKey.MarshalBinary()
	require.NoError(t, err)
	restored, err := RestoreCompositeKeypair(originalPrivate, key.MlkemDecapsulationKey.Bytes(), slhdsaPrivate)
	require.NoError(t, err)
	clear(originalPrivate)
	assert.NotEqual(t, originalPrivate, restored.P521PrivateKeyBytes(), "restore must detach from the caller's scalar")
}

func TestHandshakeRoundtrip(t *testing.T) {
	// Worker generates composite keypair.
	workerKey, err := GenerateCompositeKeypair()
	require.NoError(t, err)

	// Initiator (Frontend) starts handshake.
	hs, msg1, err := InitiatorHandshake1(testWorkerID, testMode, workerKey.P521PublicKeyBytes(), workerKey.MlkemPublicKeyBytes(), slhdsaPublicKey(t, workerKey))
	require.NoError(t, err)
	assert.NotEmpty(t, msg1)

	// Worker (Responder) processes msg1 and returns msg2.
	msg2, workerSession, err := ResponderHandshake(workerKey, testWorkerID, testMode, msg1)
	require.NoError(t, err)
	assert.NotEmpty(t, msg2)
	assert.NotNil(t, workerSession)

	// Initiator completes handshake.
	initiatorSession, err := hs.Finish(msg2)
	require.NoError(t, err)
	assert.NotNil(t, initiatorSession)

	// Test bidirectional encryption.
	t.Run("initiator_to_responder", func(t *testing.T) {
		plaintext := []byte("hello from initiator")
		ciphertext, err := initiatorSession.Encrypt(nil, nil, plaintext)
		require.NoError(t, err)
		assert.NotEqual(t, plaintext, ciphertext)

		decrypted, err := workerSession.Decrypt(nil, ciphertext)
		require.NoError(t, err)
		assert.Equal(t, plaintext, decrypted)
	})

	t.Run("responder_to_initiator", func(t *testing.T) {
		plaintext := []byte("hello from responder")
		ciphertext, err := workerSession.Encrypt(nil, nil, plaintext)
		require.NoError(t, err)
		assert.NotEqual(t, plaintext, ciphertext)

		decrypted, err := initiatorSession.Decrypt(nil, ciphertext)
		require.NoError(t, err)
		assert.Equal(t, plaintext, decrypted)
	})
}

func TestMultipleMessages(t *testing.T) {
	workerKey, err := GenerateCompositeKeypair()
	require.NoError(t, err)

	hs, msg1, err := InitiatorHandshake1(testWorkerID, testMode, workerKey.P521PublicKeyBytes(), workerKey.MlkemPublicKeyBytes(), slhdsaPublicKey(t, workerKey))
	require.NoError(t, err)

	msg2, workerSession, err := ResponderHandshake(workerKey, testWorkerID, testMode, msg1)
	require.NoError(t, err)

	initiatorSession, err := hs.Finish(msg2)
	require.NoError(t, err)

	for i := 0; i < 100; i++ {
		msg := []byte(fmt.Sprintf("message %d from initiator", i))
		ct, err := initiatorSession.Encrypt(nil, nil, msg)
		require.NoError(t, err)
		pt, err := workerSession.Decrypt(nil, ct)
		require.NoError(t, err)
		assert.Equal(t, msg, pt)

		msg = []byte(fmt.Sprintf("message %d from responder", i))
		ct, err = workerSession.Encrypt(nil, nil, msg)
		require.NoError(t, err)
		pt, err = initiatorSession.Decrypt(nil, ct)
		require.NoError(t, err)
		assert.Equal(t, msg, pt)
	}
}

func TestWrongMlkemKey(t *testing.T) {
	workerKey, err := GenerateCompositeKeypair()
	require.NoError(t, err)
	wrongKey, err := GenerateCompositeKeypair()
	require.NoError(t, err)
	hs, msg1, err := InitiatorHandshake1(testWorkerID, testMode, workerKey.P521PublicKeyBytes(), wrongKey.MlkemPublicKeyBytes(), slhdsaPublicKey(t, workerKey))
	require.NoError(t, err)
	defer hs.Clear()

	msg2, session, err := ResponderHandshake(workerKey, testWorkerID, testMode, msg1)
	require.Error(t, err, "the pre-message hash must reject a different ML-KEM key")
	assert.Nil(t, msg2)
	assert.Nil(t, session)
}

func TestInvalidSlhdsaSignature(t *testing.T) {
	workerKey, err := GenerateCompositeKeypair()
	require.NoError(t, err)

	t.Run("a wrong public key fails at message 1", func(t *testing.T) {
		wrongKey, err := GenerateCompositeKeypair()
		require.NoError(t, err)
		hs, msg1, err := InitiatorHandshake1(testWorkerID, testMode, workerKey.P521PublicKeyBytes(), workerKey.MlkemPublicKeyBytes(), slhdsaPublicKey(t, wrongKey))
		require.NoError(t, err)
		defer hs.Clear()
		_, _, err = ResponderHandshake(workerKey, testWorkerID, testMode, msg1)
		require.Error(t, err)
	})

	t.Run("a forged signature fails verification", func(t *testing.T) {
		hs, msg1, err := InitiatorHandshake1(testWorkerID, testMode, workerKey.P521PublicKeyBytes(), workerKey.MlkemPublicKeyBytes(), slhdsaPublicKey(t, workerKey))
		require.NoError(t, err)
		msg2, _, err := ResponderHandshake(workerKey, testWorkerID, testMode, msg1)
		require.NoError(t, err)
		msg2[len(msg2)-1] ^= 0xFF
		_, err = hs.Finish(msg2)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "SLH-DSA signature verification failed")
	})
}

func TestEmptyMessage(t *testing.T) {
	workerKey, err := GenerateCompositeKeypair()
	require.NoError(t, err)

	hs, msg1, err := InitiatorHandshake1(testWorkerID, testMode, workerKey.P521PublicKeyBytes(), workerKey.MlkemPublicKeyBytes(), slhdsaPublicKey(t, workerKey))
	require.NoError(t, err)

	msg2, workerSession, err := ResponderHandshake(workerKey, testWorkerID, testMode, msg1)
	require.NoError(t, err)

	initiatorSession, err := hs.Finish(msg2)
	require.NoError(t, err)

	ct, err := initiatorSession.Encrypt(nil, nil, []byte{})
	require.NoError(t, err)
	assert.NotEmpty(t, ct) // Ciphertext includes auth tag.

	pt, err := workerSession.Decrypt(nil, ct)
	require.NoError(t, err)
	assert.Empty(t, pt)
}

func TestPlaintextSizeLimit(t *testing.T) {
	workerKey, err := GenerateCompositeKeypair()
	require.NoError(t, err)

	hs, msg1, err := InitiatorHandshake1(testWorkerID, testMode, workerKey.P521PublicKeyBytes(), workerKey.MlkemPublicKeyBytes(), slhdsaPublicKey(t, workerKey))
	require.NoError(t, err)

	msg2, _, err := ResponderHandshake(workerKey, testWorkerID, testMode, msg1)
	require.NoError(t, err)

	session, err := hs.Finish(msg2)
	require.NoError(t, err)

	// Exactly at limit should succeed.
	atLimit := make([]byte, contracts.MaxFramePlaintext)
	_, err = session.Encrypt(nil, nil, atLimit)
	require.NoError(t, err)

	// One byte over limit should fail.
	overLimit := make([]byte, contracts.MaxFramePlaintext+1)
	_, err = session.Encrypt(nil, nil, overLimit)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "plaintext too large")
}

func TestNeedsRekey(t *testing.T) {
	workerKey, err := GenerateCompositeKeypair()
	require.NoError(t, err)

	hs, msg1, err := InitiatorHandshake1(testWorkerID, testMode, workerKey.P521PublicKeyBytes(), workerKey.MlkemPublicKeyBytes(), slhdsaPublicKey(t, workerKey))
	require.NoError(t, err)

	msg2, _, err := ResponderHandshake(workerKey, testWorkerID, testMode, msg1)
	require.NoError(t, err)

	session, err := hs.Finish(msg2)
	require.NoError(t, err)

	assert.False(t, session.Send.NeedsRekey(), "NeedsRekey should be false at nonce 0")
}

func TestCipherStateRekey(t *testing.T) {
	key := [keyLen]byte{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16, 17, 18, 19, 20, 21, 22, 23, 24, 25, 26, 27, 28, 29, 30, 31, 32}

	// Two paired CipherStates that start from the same key: cs is the receiver
	// (this side) and peer is the sender (the other end). Both ends of one
	// direction track the same nonce counter, so advance them in lockstep.
	cs := &CipherState{k: key}
	peer := &CipherState{k: key}

	// Two frames round-trip to bring both ends to nonce 2.
	for _, p := range [][]byte{[]byte("before-1"), []byte("before-2")} {
		ct, encErr := peer.Encrypt(nil, nil, p)
		require.NoError(t, encErr)
		_, decErr := cs.Decrypt(nil, ct)
		require.NoError(t, decErr)
	}
	assert.Equal(t, uint64(2), cs.Nonce())
	assert.Equal(t, uint64(2), peer.Nonce())

	// A fresh 32-byte DH secret shared by both sides for this rekey. Copy it for
	// each side: rekeyWithSecret zeroes its input, so the second side needs its
	// own untouched bytes.
	dhSecret := [dhLen]byte{0xa0, 0xa1, 0xa2, 0xa3, 0xa4, 0xa5, 0xa6, 0xa7, 0xa8, 0xa9, 0xaa, 0xab, 0xac, 0xad, 0xae, 0xaf, 0xb0, 0xb1, 0xb2, 0xb3, 0xb4, 0xb5, 0xb6, 0xb7, 0xb8, 0xb9, 0xba, 0xbb, 0xbc, 0xbd, 0xbe, 0xbf}
	peerDH := dhSecret

	// peer keeps an "old key" view so we can simulate a straddling frame the
	// peer encrypted under the old key AFTER the rekey request was sent but
	// BEFORE it observed the swap — the exact case the grace window serves.
	oldKey := peer // peer still holds the pre-rekey key at nonce 2

	cs.rekeyWithSecret(dhSecret[:], nil, true)
	assert.Equal(t, uint64(0), cs.Nonce(), "rekey must reset nonce")
	assert.NotEqual(t, key, cs.k, "rekey must change the key")

	// Forward secrecy: HKDF(oldKey, nil) — what an attacker holding the old key
	// could compute — must NOT equal the new key. The fresh DH entropy is what
	// denies that.
	attackerDerived, _ := noiseHKDF(key[:], nil)
	var attackerK [keyLen]byte
	copy(attackerK[:], attackerDerived[:keyLen])
	assert.NotEqual(t, attackerK, cs.k, "new key must not be derivable from the old key alone (#321)")

	// Straddling frame: peer encrypts one more under the OLD key (nonce 2),
	// which cs must still decrypt via the retained previous key.
	ctStraddle, err := oldKey.Encrypt(nil, nil, []byte("straddle"))
	require.NoError(t, err)
	pt, err := cs.Decrypt(nil, ctStraddle)
	require.NoError(t, err, "in-flight old-key frame must decrypt via the grace window")
	assert.Equal(t, []byte("straddle"), pt)

	// New-epoch traffic round-trips across the pair once both have rotated.
	peer.rekeyWithSecret(peerDH[:], nil, true)
	assert.Equal(t, cs.k, peer.k, "both sides must derive the same new key from shared DH entropy")
	ctNew, err := cs.Encrypt(nil, nil, []byte("after"))
	require.NoError(t, err)
	assert.Equal(t, uint64(1), cs.Nonce())
	pt, err = peer.Decrypt(nil, ctNew)
	require.NoError(t, err)
	assert.Equal(t, []byte("after"), pt)
}

func TestCipherStateEncryptAppendsToDst(t *testing.T) {
	t.Parallel()

	key := [keyLen]byte{1}
	ad := []byte("envelope")
	want, err := (&CipherState{k: key}).Encrypt(nil, ad, []byte("payload"))
	require.NoError(t, err)

	appended, err := (&CipherState{k: key}).Encrypt([]byte("prefix"), ad, []byte("payload"))
	require.NoError(t, err)
	assert.Equal(t, append([]byte("prefix"), want...), appended)

	inPlace := make([]byte, 0, len("payload")+contracts.NoiseAEADAuthTagSize)
	inPlace = append(inPlace, "payload"...)
	got, err := (&CipherState{k: key}).Encrypt(inPlace[:0], ad, inPlace)
	require.NoError(t, err)
	assert.Equal(t, want, got)
	assert.Same(t, &inPlace[0], &got[0], "the ciphertext must take the memory of the plaintext")
}

func TestSessionZeroPreventsCipherReuse(t *testing.T) {
	t.Parallel()

	session := &Session{
		Send:    &CipherState{k: [keyLen]byte{1}},
		Receive: &CipherState{k: [keyLen]byte{1}},
	}
	frame, err := session.Encrypt(nil, nil, []byte("before close"))
	require.NoError(t, err)
	session.Zero()
	session.Zero()

	_, err = session.Encrypt(nil, nil, []byte("after close"))
	require.ErrorContains(t, err, "destroyed")
	_, err = session.Decrypt(nil, frame)
	require.ErrorContains(t, err, "destroyed")

	dhSecret := bytes.Repeat([]byte{1}, dhLen)
	pqSecret := bytes.Repeat([]byte{2}, 2*keyLen)
	session.RekeySendWithSecret(dhSecret, pqSecret)
	assert.Equal(t, make([]byte, dhLen), dhSecret)
	assert.Equal(t, make([]byte, 2*keyLen), pqSecret)
	assert.Equal(t, [keyLen]byte{}, session.Send.k)
	_, err = session.Encrypt(nil, nil, []byte("after rekey"))
	require.ErrorContains(t, err, "destroyed")
}

func TestCipherStateRetiresPreviousKeyWhileIdle(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		cipher := &CipherState{k: [keyLen]byte{1}}
		cipher.rekeyWithSecret(bytes.Repeat([]byte{2}, dhLen), nil, true)
		cipher.mu.Lock()
		prev := cipher.prev
		cipher.mu.Unlock()
		require.NotNil(t, prev)

		<-time.After(RekeyGraceWindow)
		synctest.Wait()

		cipher.mu.Lock()
		defer cipher.mu.Unlock()
		assert.Nil(t, cipher.prev)
		assert.Equal(t, [keyLen]byte{}, prev.k)
	})
}

func TestCipherStateRekeyGraceWindowExpiry(t *testing.T) {
	key := [keyLen]byte{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16, 17, 18, 19, 20, 21, 22, 23, 24, 25, 26, 27, 28, 29, 30, 31, 32}
	cs := &CipherState{k: key}
	oldKey := &CipherState{k: key}
	dhSecret := [dhLen]byte{0xa0, 0xa1, 0xa2, 0xa3, 0xa4, 0xa5, 0xa6, 0xa7, 0xa8, 0xa9, 0xaa, 0xab, 0xac, 0xad, 0xae, 0xaf, 0xb0, 0xb1, 0xb2, 0xb3, 0xb4, 0xb5, 0xb6, 0xb7, 0xb8, 0xb9, 0xba, 0xbb, 0xbc, 0xbd, 0xbe, 0xbf}

	// Both at nonce 0; rotate cs, then the straddling frame is at nonce 0.
	cs.rekeyWithSecret(dhSecret[:], nil, true)
	ctStraddle, err := oldKey.Encrypt(nil, nil, []byte("straddle"))
	require.NoError(t, err)

	// Within the window, the old-key frame decrypts via prev.
	pt, err := cs.Decrypt(nil, ctStraddle)
	require.NoError(t, err)
	assert.Equal(t, []byte("straddle"), pt)

	// Force expiry: push prevExpiresAt into the past. A fresh old-key frame
	// (nonce 1, since prev already consumed 0) must now fail closed.
	cs.mu.Lock()
	cs.prevExpiresAt = time.Now().Add(-time.Second)
	cs.mu.Unlock()
	ctStraddle2, err := oldKey.Encrypt(nil, nil, []byte("straddle2"))
	require.NoError(t, err)
	_, err = cs.Decrypt(nil, ctStraddle2)
	require.Error(t, err, "after the grace window an old-key frame must fail closed")

	// SCAN-3: the expired decrypt must RETIRE prev (zero + drop the reference),
	// not merely skip it — otherwise an idle channel leaves the still-valid
	// previous-epoch key in the heap until the next rekey or close, widening
	// the forward-secrecy surface the grace window introduced.
	cs.mu.Lock()
	defer cs.mu.Unlock()
	assert.Nil(t, cs.prev, "expired prev must be zeroed and dropped on the next decrypt")
	assert.True(t, cs.prevExpiresAt.IsZero(), "prevExpiresAt must be cleared when prev is retired")
}

func TestCipherStateRekeySendDirectionKeepsNoPrev(t *testing.T) {
	// SCAN-7: the send direction keeps no grace window. rekeyWithSecret with
	// retainPrev=false must zero the replaced key and NOT retain a prev —
	// structurally, so there is no follow-up clear step for a caller to forget
	// and leave a live previous key on the Send CipherState (which no Decrypt
	// ever reads but which lingers until close).
	key := [keyLen]byte{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16, 17, 18, 19, 20, 21, 22, 23, 24, 25, 26, 27, 28, 29, 30, 31, 32}
	cs := &CipherState{k: key}
	oldKey := &CipherState{k: key}
	dhSecret := [dhLen]byte{0xa0, 0xa1, 0xa2, 0xa3, 0xa4, 0xa5, 0xa6, 0xa7, 0xa8, 0xa9, 0xaa, 0xab, 0xac, 0xad, 0xae, 0xaf, 0xb0, 0xb1, 0xb2, 0xb3, 0xb4, 0xb5, 0xb6, 0xb7, 0xb8, 0xb9, 0xba, 0xbb, 0xbc, 0xbd, 0xbe, 0xbf}

	cs.rekeyWithSecret(dhSecret[:], nil, false)
	assert.Nil(t, cs.prev, "send direction (retainPrev=false) must not retain a previous key")
	assert.True(t, cs.prevExpiresAt.IsZero(), "send direction must not arm a grace window")

	// An old-key straddler must fail immediately (no prev to fall back to).
	ctStraddle, err := oldKey.Encrypt(nil, nil, []byte("straddle"))
	require.NoError(t, err)
	_, err = cs.Decrypt(nil, ctStraddle)
	require.Error(t, err, "send direction must not decrypt old-key frames (no grace window)")
}

func TestSessionNeedsRekeyEither(t *testing.T) {
	send := &CipherState{k: [keyLen]byte{1}}
	recv := &CipherState{k: [keyLen]byte{2}}
	session := &Session{Send: send, Receive: recv}

	assert.False(t, session.NeedsRekeyEither())

	send.SetNonceForTest(contracts.SoftNonceLimit + 1)
	assert.True(t, session.NeedsRekeyEither(), "send soft nonce must trip either")

	send.SetNonceForTest(0)
	recv.SetNonceForTest(contracts.SoftNonceLimit + 1)
	assert.True(t, session.NeedsRekeyEither(), "receive soft nonce must trip either")
}

type rekeyRatchetFixture struct {
	Readme  string `json:"_readme"`
	Vectors []struct {
		Name                  string `json:"name"`
		KeyHex                string `json:"keyHex"`
		DhSecretHex           string `json:"dhSecretHex"`
		InitiatorScalarHex    string `json:"initiator_scalar_hex"`
		InitiatorPointHex     string `json:"initiator_point_hex"`
		ResponderScalarHex    string `json:"responder_scalar_hex"`
		ResponderPointHex     string `json:"responder_point_hex"`
		StaticSecretHex       string `json:"static_secret_hex"`
		EphemeralSecretHex    string `json:"ephemeral_secret_hex"`
		OldFrameHex           string `json:"oldFrameHex"`
		WarmupPlaintext       string `json:"warmupPlaintext"`
		Plaintext             string `json:"plaintext"`
		ExpectedCiphertextHex string `json:"expectedCiphertextHex"`
	} `json:"vectors"`
}

func TestCipherStateRekeyMatchesHKDF(t *testing.T) {
	path := testutil.RepoPath(t, "testdata", "noise_rekey_vectors.json")
	data, err := os.ReadFile(path)
	require.NoError(t, err, "the rekey vectors are shared with frontend/src/lib/noise.test.ts")
	var fixture rekeyRatchetFixture
	require.NoError(t, json.Unmarshal(data, &fixture))
	require.NotEmpty(t, fixture.Vectors)

	for i := range fixture.Vectors {
		v := &fixture.Vectors[i]
		t.Run(v.Name, func(t *testing.T) {
			keyBytes, err := hex.DecodeString(v.KeyHex)
			require.NoError(t, err)
			require.Len(t, keyBytes, keyLen)
			if *updateVectors {
				scalarA, scalarB := vectorScalar(byte(1+i)), vectorScalar(byte(11+i))
				if i == 0 {
					clear(scalarA)
					scalarA[len(scalarA)-1] = 1
					scalarB = slices.Clone(scalarA)
				}
				v.InitiatorScalarHex = hex.EncodeToString(scalarA)
				v.ResponderScalarHex = hex.EncodeToString(scalarB)
				pointA, err := P521PublicFromScalar(scalarA)
				require.NoError(t, err)
				pointB, err := P521PublicFromScalar(scalarB)
				require.NoError(t, err)
				v.InitiatorPointHex = hex.EncodeToString(pointA)
				v.ResponderPointHex = hex.EncodeToString(pointB)
				dh, err := DH(scalarA, pointB)
				require.NoError(t, err)
				v.DhSecretHex = hex.EncodeToString(dh)
				v.StaticSecretHex = hex.EncodeToString(patternedBytes(32, byte(i)))
				v.EphemeralSecretHex = hex.EncodeToString(patternedBytes(32, byte(32+i)))
			}
			dhBytes := decodeVectorHex(t, v.DhSecretHex)
			require.Len(t, dhBytes, contracts.P521SharedSecretSize)
			initScalar, initPoint := decodeVectorHex(t, v.InitiatorScalarHex), decodeVectorHex(t, v.InitiatorPointHex)
			respScalar, respPoint := decodeVectorHex(t, v.ResponderScalarHex), decodeVectorHex(t, v.ResponderPointHex)
			left, err := DH(initScalar, respPoint)
			require.NoError(t, err)
			right, err := DH(respScalar, initPoint)
			require.NoError(t, err)
			require.Equal(t, dhBytes, left)
			require.Equal(t, dhBytes, right)
			staticSecret := decodeVectorHex(t, v.StaticSecretHex)
			ephemeralSecret := decodeVectorHex(t, v.EphemeralSecretHex)
			require.Len(t, staticSecret, keyLen)
			require.Len(t, ephemeralSecret, keyLen)
			pqSecret := slices.Concat(staticSecret, ephemeralSecret)
			var key [keyLen]byte
			copy(key[:], keyBytes)
			var dhSecret [contracts.P521SharedSecretSize]byte
			copy(dhSecret[:], dhBytes)

			ck1, _ := noiseHKDF(key[:], dhSecret[:])
			expectedK, _ := noiseHKDF(ck1[:], pqSecret)
			var want [keyLen]byte
			copy(want[:], expectedK[:keyLen])

			cs := &CipherState{k: key}
			defer cs.zero()
			oldSender := &CipherState{k: key}
			defer oldSender.zero()
			_, err = oldSender.Encrypt(nil, nil, []byte(v.WarmupPlaintext))
			require.NoError(t, err)
			oldFrame, err := oldSender.Encrypt(nil, nil, []byte("in flight during rekey"))
			require.NoError(t, err)
			if *updateVectors {
				v.OldFrameHex = hex.EncodeToString(oldFrame)
			}
			require.Equal(t, v.OldFrameHex, hex.EncodeToString(oldFrame))
			_, err = cs.Encrypt(nil, nil, []byte(v.WarmupPlaintext))
			require.NoError(t, err)
			cs.rekeyWithSecret(dhSecret[:], pqSecret, true)
			assert.Equal(t, want, cs.k)
			oldPlaintext, err := cs.Decrypt(nil, oldFrame)
			require.NoError(t, err)
			assert.Equal(t, "in flight during rekey", string(oldPlaintext))

			ct, err := cs.Encrypt(nil, nil, []byte(v.Plaintext))
			require.NoError(t, err)
			if *updateVectors {
				v.ExpectedCiphertextHex = hex.EncodeToString(ct)
			}
			assert.Equal(t, v.ExpectedCiphertextHex, hex.EncodeToString(ct),
				"post-rekey ciphertext must match the TypeScript interop vector")

			peer := &CipherState{k: want}
			pt, err := peer.Decrypt(nil, ct)
			require.NoError(t, err)
			assert.Equal(t, []byte(v.Plaintext), pt)
		})
	}
	if *updateVectors {
		writeNoiseVectorFile(t, path, fixture)
	}
}

func TestTamperedMlkemCiphertextCausesAEADFailure(t *testing.T) {
	workerKey, err := GenerateCompositeKeypair()
	require.NoError(t, err)
	hs, msg1, err := InitiatorHandshake1(testWorkerID, testMode, workerKey.P521PublicKeyBytes(), workerKey.MlkemPublicKeyBytes(), slhdsaPublicKey(t, workerKey))
	require.NoError(t, err)
	defer hs.Clear()

	const staticCiphertextOffset = modeLen + dhLen + contracts.MlkemPublicKeySize + chacha20poly1305.Overhead
	msg1[staticCiphertextOffset] ^= 0xFF
	msg2, session, err := ResponderHandshake(workerKey, testWorkerID, testMode, msg1)
	require.ErrorContains(t, err, "decrypt message1 static ML-KEM ciphertext",
		"the encrypted static ciphertext must authenticate at message 1")
	assert.Nil(t, msg2)
	assert.Nil(t, session)
}

func TestNonceLimitsConst(t *testing.T) {
	// Pin the literal nonce limits and plaintext size so a regression in the
	// constant expression (e.g. shifting the exponent or misplacing a `-1`)
	// is caught here rather than only by downstream behavior.
	assert.Equal(t, uint64(2147483647), contracts.SoftNonceLimit, "SoftNonceLimit should be 2^31-1")
	assert.Equal(t, uint64(4294967295), contracts.HardNonceLimit, "HardNonceLimit should be 2^32-1")
	// The pin keeps the frozen derivation (65535 ciphertext cap - 16 tag bytes) red if
	// wire.json retunes either primitive without this suite noticing.
	assert.Equal(t, 65519, contracts.MaxFramePlaintext, "MaxFramePlaintext should be 65535-16")
	assert.Equal(t, 65511, contracts.MaxPlaintextPerChunk, "MaxPlaintextPerChunk should be 8 less, for the correlation ID")
}

func TestMessageSizes(t *testing.T) {
	workerKey, err := GenerateCompositeKeypair()
	require.NoError(t, err)

	hs, msg1, err := InitiatorHandshake1(testWorkerID, testMode, workerKey.P521PublicKeyBytes(), workerKey.MlkemPublicKeyBytes(), slhdsaPublicKey(t, workerKey))
	require.NoError(t, err)
	assert.Equal(t, 3321, len(msg1), "post-quantum message1 size")
	msg2, _, err := ResponderHandshake(workerKey, testWorkerID, testMode, msg1)
	require.NoError(t, err)
	assert.Equal(t, 51593, len(msg2), "post-quantum message2 size")
	hs.Clear()

}

func TestHandshakeStateZeroedAfterHybrid(t *testing.T) {
	workerKey, err := GenerateCompositeKeypair()
	require.NoError(t, err)
	hs, msg1, err := InitiatorHandshake1(testWorkerID, testMode, workerKey.P521PublicKeyBytes(), workerKey.MlkemPublicKeyBytes(), slhdsaPublicKey(t, workerKey))
	require.NoError(t, err)
	assert.NotNil(t, hs.ss)
	assert.NotEmpty(t, hs.p521Scalar)
	assert.NotEmpty(t, hs.mlkemSeed)

	msg2, _, err := ResponderHandshake(workerKey, testWorkerID, testMode, msg1)
	require.NoError(t, err)
	_, err = hs.Finish(msg2)
	require.NoError(t, err)

	assert.Nil(t, hs.ss)
	assert.Equal(t, make([]byte, contracts.P521PrivateKeySize), hs.p521Scalar)
	assert.Equal(t, make([]byte, 64), hs.mlkemSeed)
}

func generatedScalar(t *testing.T) []byte {
	t.Helper()
	key, err := GenerateEphemeralP521Key()
	require.NoError(t, err)
	return key.Bytes()
}

func TestP521SharedSecretKeepsItsLeadingZero(t *testing.T) {
	scalar := make([]byte, contracts.P521PrivateKeySize)
	scalar[len(scalar)-1] = 1
	point, err := P521PublicFromScalar(scalar)
	require.NoError(t, err)
	secret, err := DH(scalar, point)
	require.NoError(t, err)
	defer Zero(secret)
	require.Len(t, secret, contracts.P521SharedSecretSize)
	assert.Zero(t, secret[0], "the generator has a leading zero in its fixed-width x-coordinate")
	assert.Equal(t, point[1:1+contracts.P521SharedSecretSize], secret)
}

func TestParseP521PrivateKeyRejectsInvalidScalars(t *testing.T) {
	for _, raw := range [][]byte{
		nil,
		make([]byte, contracts.P521PrivateKeySize-1),
		make([]byte, contracts.P521PrivateKeySize),
		bytes.Repeat([]byte{0xff}, contracts.P521PrivateKeySize),
	} {
		_, err := P521PublicFromScalar(raw)
		require.ErrorContains(t, err, "P-521 private key")
	}
}

// RestoreCompositeKeypair takes only the private halves and derives each public
// one, so a keypair that survived a save/restore round trip is the one that was
// generated. If it were not, the Worker would pin keys it cannot use.
func TestRestoreCompositeKeypairRoundTripsAPrivateOnlyTriple(t *testing.T) {
	generated, err := GenerateCompositeKeypair()
	require.NoError(t, err)
	slhdsaPriv, err := generated.SlhdsaPrivateKey.MarshalBinary()
	require.NoError(t, err)

	restored, err := RestoreCompositeKeypair(
		generated.P521PrivateKeyBytes(),
		generated.MlkemDecapsulationKey.Bytes(),
		slhdsaPriv,
	)
	require.NoError(t, err)

	assert.Equal(t, generated.P521PublicKeyBytes(), restored.P521PublicKeyBytes(), "the public point is derived from the scalar")
	assert.Equal(t, generated.P521PrivateKeyBytes(), restored.P521PrivateKeyBytes())
	assert.Equal(t, generated.MlkemPublicKeyBytes(), restored.MlkemPublicKeyBytes())
	generatedSlhdsa, err := generated.SlhdsaPublicKeyBytes()
	require.NoError(t, err)
	restoredSlhdsa, err := restored.SlhdsaPublicKeyBytes()
	require.NoError(t, err)
	assert.Equal(t, generatedSlhdsa, restoredSlhdsa)
	assert.Equal(t, generated.Fingerprint(), restored.Fingerprint())
}

func TestRestoreCompositeKeypairRefusesBadKeyMaterial(t *testing.T) {
	generated, err := GenerateCompositeKeypair()
	require.NoError(t, err)
	mlkemSeed := generated.MlkemDecapsulationKey.Bytes()
	slhdsaPriv, err := generated.SlhdsaPrivateKey.MarshalBinary()
	require.NoError(t, err)

	// FIPS 205 slh_keygen reads SK.seed, SK.prf and PK.seed, so the private
	// key is four n-byte fields in that order.
	n := contracts.SlhdsaPublicKeySize / 2
	require.Len(t, slhdsaPriv, 4*n)

	alteredSeed := append([]byte(nil), slhdsaPriv...)
	alteredSeed[0] ^= 0xFF
	alteredRoot := append([]byte(nil), slhdsaPriv...)
	alteredRoot[3*n] ^= 0xFF

	for name, tc := range map[string]struct {
		p521Priv   []byte
		mlkemSeed  []byte
		slhdsaPriv []byte
		want       string
	}{
		"a short P521 private key": {
			p521Priv: generated.P521PrivateKeyBytes()[:contracts.P521PrivateKeySize-1], mlkemSeed: mlkemSeed, slhdsaPriv: slhdsaPriv,
			want: "P-521",
		},
		"an ML-KEM seed of 63 bytes": {
			p521Priv: generated.P521PrivateKeyBytes(), mlkemSeed: mlkemSeed[:63], slhdsaPriv: slhdsaPriv,
			want: "ML-KEM",
		},
		"an SLH-DSA private key of 127 bytes": {
			p521Priv: generated.P521PrivateKeyBytes(), mlkemSeed: mlkemSeed, slhdsaPriv: slhdsaPriv[:127],
			want: "SLH-DSA",
		},
		"an SLH-DSA secret seed that does not match its embedded public key": {
			p521Priv: generated.P521PrivateKeyBytes(), mlkemSeed: mlkemSeed, slhdsaPriv: alteredSeed,
			want: "does not match its public key",
		},
		"an SLH-DSA PK.root that does not match the seeds": {
			p521Priv: generated.P521PrivateKeyBytes(), mlkemSeed: mlkemSeed, slhdsaPriv: alteredRoot,
			want: "does not match its public key",
		},
	} {
		t.Run("refuses "+name, func(t *testing.T) {
			ck, err := RestoreCompositeKeypair(tc.p521Priv, tc.mlkemSeed, tc.slhdsaPriv)
			require.Error(t, err)
			assert.Nil(t, ck)
			assert.Contains(t, err.Error(), tc.want)
		})
	}
}

// staticPublicKeys returns the three static public keys of a fresh keypair.
func staticPublicKeys(t *testing.T) (p521Pub, mlkemPub, slhdsaPub []byte) {
	t.Helper()
	ck, err := GenerateCompositeKeypair()
	require.NoError(t, err)
	slhdsaPub, err = ck.SlhdsaPublicKeyBytes()
	require.NoError(t, err)
	return ck.P521PublicKeyBytes(), ck.MlkemPublicKeyBytes(), slhdsaPub
}

// A key of the right size can still be one that every handshake refuses, and a
// pin can never change afterwards. Each of the two checks past the size check
// has its own case, because a size check alone passes both.
func TestValidateStaticPublicKeys(t *testing.T) {
	p521Pub, mlkemPub, slhdsaPub := staticPublicKeys(t)

	t.Run("accepts a generated set", func(t *testing.T) {
		require.NoError(t, ValidateStaticPublicKeys(p521Pub, mlkemPub, slhdsaPub))
	})

	// Every 12-bit coefficient of this key is 0xFFF, above the 3329 modulus.
	outOfRangeMlkem := bytes.Repeat([]byte{0xFF}, contracts.MlkemPublicKeySize)

	for _, tc := range []struct {
		name    string
		p521    []byte
		mlkem   []byte
		slhdsa  []byte
		wantErr string
	}{
		{"an absent p521 key", nil, mlkemPub, slhdsaPub, "worker P-521 public key is 0 bytes"},
		{"a short p521 key", p521Pub[:dhLen-1], mlkemPub, slhdsaPub, "worker P-521 public key is 132 bytes"},
		{"a long p521 key", append(slices.Clone(p521Pub), 0), mlkemPub, slhdsaPub, "worker P-521 public key is 134 bytes"},
		{"an absent mlkem key", p521Pub, nil, slhdsaPub, "worker mlkem public key is 0 bytes"},
		{"a short mlkem key", p521Pub, mlkemPub[:1567], slhdsaPub, "worker mlkem public key is 1567 bytes"},
		{"a long mlkem key", p521Pub, append(slices.Clone(mlkemPub), 0), slhdsaPub, "worker mlkem public key is 1569 bytes"},
		{"an absent slhdsa key", p521Pub, mlkemPub, nil, "worker slhdsa public key is 0 bytes"},
		{"a short slhdsa key", p521Pub, mlkemPub, slhdsaPub[:63], "worker slhdsa public key is 63 bytes"},
		{"a long slhdsa key", p521Pub, mlkemPub, append(slices.Clone(slhdsaPub), 0), "worker slhdsa public key is 65 bytes"},
		{"invalid point prefix", make([]byte, contracts.P521PublicKeySize), mlkemPub, slhdsaPub, "uncompressed SEC 1 prefix"},
		{"off-curve point", append([]byte{4}, make([]byte, contracts.P521PublicKeySize-1)...), mlkemPub, slhdsaPub, "invalid P-521 public key"},
		{"noncanonical x coordinate", append([]byte{4, 2}, p521Pub[2:]...), mlkemPub, slhdsaPub, "invalid P-521 public key"},
		{"mlkem coefficients out of range", p521Pub, outOfRangeMlkem, slhdsaPub, "not a valid ML-KEM-1024 encapsulation key"},
	} {
		t.Run("refuses "+tc.name, func(t *testing.T) {
			err := ValidateStaticPublicKeys(tc.p521, tc.mlkem, tc.slhdsa)
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.wantErr)
		})
	}
}

// ValidateStaticPublicKeys checks only the size of the SLH-DSA key, because the
// parser refuses no value of that size. If a new version of the library starts to
// refuse one, this test fails, and the validation needs the parse.
func TestSlhdsaParserAcceptsEveryKeyOfTheContractSize(t *testing.T) {
	t.Parallel()

	for _, fill := range []byte{0x00, 0xFF} {
		key := slhdsa.PublicKey{ID: slhdsa.SHAKE_256f}
		require.NoError(t, key.UnmarshalBinary(bytes.Repeat([]byte{fill}, contracts.SlhdsaPublicKeySize)))
	}
}

// The keys that the check accepts are the keys that the handshake uses, so an
// accepted set completes a handshake.
func TestValidateStaticPublicKeysAcceptsWhatTheHandshakeParses(t *testing.T) {
	worker, err := GenerateCompositeKeypair()
	require.NoError(t, err)
	slhdsaPub, err := worker.SlhdsaPublicKeyBytes()
	require.NoError(t, err)
	require.NoError(t, ValidateStaticPublicKeys(worker.P521PublicKeyBytes(), worker.MlkemPublicKeyBytes(), slhdsaPub))

	hs, msg1, err := InitiatorHandshake1(testWorkerID, testMode, worker.P521PublicKeyBytes(), worker.MlkemPublicKeyBytes(), slhdsaPublicKey(t, worker))
	require.NoError(t, err)
	msg2, _, err := ResponderHandshake(worker, testWorkerID, testMode, msg1)
	require.NoError(t, err)
	_, err = hs.Finish(msg2)
	require.NoError(t, err)
}

func TestStaticKeyHolderCannotReplayARecordedSession(t *testing.T) {
	worker, err := GenerateCompositeKeypair()
	require.NoError(t, err)
	responderKey, err := GenerateEphemeralP521Key()
	require.NoError(t, err)
	rnd := systemEntropy
	rnd.p521Key = func() (*ecdh.PrivateKey, error) { return responderKey, nil }

	hs, message1, err := InitiatorHandshake1(testWorkerID, testMode, worker.P521PublicKeyBytes(), worker.MlkemPublicKeyBytes(), slhdsaPublicKey(t, worker))
	require.NoError(t, err)
	message2, _, err := responderHandshake(rnd, worker, testWorkerID, testMode, message1)
	require.NoError(t, err)
	recordedSession, err := hs.Finish(message2)
	require.NoError(t, err)
	ciphertext, err := recordedSession.Encrypt(nil, nil, []byte("recorded message"))
	require.NoError(t, err)

	_, replayedSession, err := responderHandshake(rnd, worker, testWorkerID, testMode, message1)
	require.NoError(t, err)
	_, err = replayedSession.Decrypt(nil, ciphertext)
	require.Error(t, err, "fresh post-quantum entropy must make a replayed responder session differ")
}

func TestStaticKeyHolderCannotDeriveARekeySecret(t *testing.T) {
	worker, err := GenerateCompositeKeypair()
	require.NoError(t, err)
	offer, err := OfferRekeyPQ(worker.MlkemPublicKeyBytes())
	require.NoError(t, err)
	staticCiphertext := slices.Clone(offer.StaticCiphertext)
	ephemeralPublicKey := slices.Clone(offer.EphemeralPublicKey)
	responderSecret, ephemeralCiphertext, err := AnswerRekeyPQ(worker.MlkemDecapsulationKey, staticCiphertext, ephemeralPublicKey)
	require.NoError(t, err)
	defer Zero(responderSecret)
	initiatorSecret, err := offer.Accept(ephemeralCiphertext)
	require.NoError(t, err)
	defer Zero(initiatorSecret)
	require.Equal(t, responderSecret, initiatorSecret)
	require.Len(t, initiatorSecret, 2*keyLen)

	staticSecret, err := worker.MlkemDecapsulationKey.Decapsulate(staticCiphertext)
	require.NoError(t, err)
	defer Zero(staticSecret)
	assert.Equal(t, staticSecret, initiatorSecret[:keyLen])
	secondResponderSecret, _, err := AnswerRekeyPQ(worker.MlkemDecapsulationKey, staticCiphertext, ephemeralPublicKey)
	require.NoError(t, err)
	defer Zero(secondResponderSecret)
	assert.NotEqual(t, responderSecret[keyLen:], secondResponderSecret[keyLen:], "the static key alone must not determine the ephemeral half")
}

func startTestHandshake(t testing.TB, key *CompositeKeypair, workerID string) (*HandshakeState, []byte) {
	t.Helper()
	signingKey, err := key.SlhdsaPublicKeyBytes()
	require.NoError(t, err)
	state, message, err := InitiatorHandshake1(workerID, testMode, key.P521PublicKeyBytes(), key.MlkemPublicKeyBytes(), signingKey)
	require.NoError(t, err)
	t.Cleanup(state.Clear)
	return state, message
}

func TestHandshakeBindsTheWorkerID(t *testing.T) {
	worker, err := GenerateCompositeKeypair()
	require.NoError(t, err)
	_, message := startTestHandshake(t, worker, "worker-a")
	_, session, err := ResponderHandshake(worker, "worker-b", testMode, message)
	require.Error(t, err)
	assert.Nil(t, session)
}

func TestHandshakeBindsEveryStaticKey(t *testing.T) {
	worker, err := GenerateCompositeKeypair()
	require.NoError(t, err)
	other, err := GenerateCompositeKeypair()
	require.NoError(t, err)
	original := [][]byte{worker.P521PublicKeyBytes(), worker.MlkemPublicKeyBytes(), slhdsaPublicKey(t, worker)}
	substitutions := [][]byte{other.P521PublicKeyBytes(), other.MlkemPublicKeyBytes(), slhdsaPublicKey(t, other)}
	for index, substituted := range substitutions {
		keys := slices.Clone(original)
		keys[index] = substituted
		state, message, err := InitiatorHandshake1(testWorkerID, testMode, keys[0], keys[1], keys[2])
		require.NoError(t, err)
		defer state.Clear()
		_, session, err := ResponderHandshake(worker, testWorkerID, testMode, message)
		require.Error(t, err, "static key %d must be bound", index)
		assert.Nil(t, session)
	}
}

func TestHandshakeRefusesAnEmptyWorkerID(t *testing.T) {
	worker, err := GenerateCompositeKeypair()
	require.NoError(t, err)
	_, _, err = InitiatorHandshake1("", testMode, worker.P521PublicKeyBytes(), worker.MlkemPublicKeyBytes(), slhdsaPublicKey(t, worker))
	require.ErrorContains(t, err, "Worker id")
	_, message := startTestHandshake(t, worker, testWorkerID)
	_, _, err = ResponderHandshake(worker, "", testMode, message)
	require.ErrorContains(t, err, "Worker id")
}

func TestHandshakeRefusesInvalidModeBeforeCrypto(t *testing.T) {
	worker, err := GenerateCompositeKeypair()
	require.NoError(t, err)
	_, message := startTestHandshake(t, worker, testWorkerID)
	for _, mode := range []leapmuxv1.EncryptionMode{0, -1, 100} {
		t.Run("public wrappers mode "+strconv.FormatInt(int64(mode), 10), func(t *testing.T) {
			_, _, initiatorErr := InitiatorHandshake1(testWorkerID, mode, nil, nil, nil)
			require.EqualError(t, initiatorErr, fmt.Sprintf("noise: unsupported encryption mode %d", mode))
			_, _, responderErr := ResponderHandshake(nil, testWorkerID, mode, nil)
			require.EqualError(t, responderErr, fmt.Sprintf("noise: unsupported encryption mode %d", mode))
		})
	}
	for length := 0; length < modeLen; length++ {
		t.Run(fmt.Sprintf("responder prefix length %d", length), func(t *testing.T) {
			_, session, err := ResponderHandshake(nil, testWorkerID, testMode, message[:length])
			require.ErrorContains(t, err, "handshake encryption mode")
			assert.Nil(t, session)
		})
	}
	for _, mode := range []uint32{0, 2, 100, 0x80000000, 0xffffffff} {
		t.Run("responder mode "+strconv.FormatUint(uint64(mode), 10), func(t *testing.T) {
			altered := slices.Clone(message)
			binary.BigEndian.PutUint32(altered[:modeLen], mode)
			clear(altered[modeLen:])
			altered[modeLen] = 0x04 // An off-curve point cannot mask the mode error.
			_, session, err := ResponderHandshake(nil, testWorkerID, testMode, altered)
			require.ErrorContains(t, err, "encryption mode")
			assert.Nil(t, session)
		})
	}
	finish := func(t *testing.T, alter func([]byte) []byte) {
		t.Helper()
		state, request := startTestHandshake(t, worker, testWorkerID)
		response, workerSession, err := ResponderHandshake(worker, testWorkerID, testMode, request)
		require.NoError(t, err)
		defer workerSession.Zero()
		initiator, err := state.Finish(alter(response))
		require.ErrorContains(t, err, "encryption mode")
		assert.Nil(t, initiator)
		assert.Nil(t, state.ss)
		assert.Equal(t, make([]byte, contracts.P521PrivateKeySize), state.p521Scalar)
		assert.Equal(t, make([]byte, mlkem.SeedSize), state.mlkemSeed)
	}
	for length := 0; length < modeLen; length++ {
		t.Run(fmt.Sprintf("initiator prefix length %d", length), func(t *testing.T) {
			finish(t, func(response []byte) []byte { return response[:length] })
		})
	}
	for _, mode := range []uint32{0, 2, 100, 0x80000000, 0xffffffff} {
		t.Run("initiator mode "+strconv.FormatUint(uint64(mode), 10), func(t *testing.T) {
			finish(t, func(response []byte) []byte {
				binary.BigEndian.PutUint32(response[:modeLen], mode)
				clear(response[modeLen : modeLen+dhLen])
				response[modeLen] = 0x04
				return response
			})
		})
	}
}

func TestProtocolNameStartsTheHandshakeHash(t *testing.T) {
	name64 := strings.Repeat("a", 64)
	name65 := strings.Repeat("b", 65)
	assert.Equal(t, []byte(name64), newSymmetricState(name64).h[:])
	hashed := blake2b.Sum512([]byte(name65))
	assert.Equal(t, hashed[:], newSymmetricState(name65).h[:])
	label, err := ProtocolNameForMode(testMode)
	require.NoError(t, err)
	assert.Equal(t, blake2b.Sum512([]byte(label)), newSymmetricState(label).h)
}

func testOfferWithPrologue(t *testing.T, worker *CompositeKeypair, prologue []byte, ephemeralMlkem []byte) []byte {
	t.Helper()
	ss := newSymmetricState(contracts.NoisePostQuantumProtocolName)
	defer ss.clear()
	ss.mixHash(prologue)
	mixStaticKeys(ss, worker.P521PublicKeyBytes(), worker.MlkemPublicKeyBytes(), slhdsaPublicKey(t, worker))
	seed := generatedScalar(t)
	defer zeroBytes(seed)
	ephemeral, err := P521PublicFromScalar(seed)
	require.NoError(t, err)
	ss.mixHash(ephemeral)
	dhES, err := DH(seed, worker.P521PublicKeyBytes())
	require.NoError(t, err)
	ss.mixKey(dhES)
	zeroBytes(dhES)
	encryptedKey, err := ss.encryptAndHash(ephemeralMlkem)
	require.NoError(t, err)
	workerKey, err := mlkem.NewEncapsulationKey1024(worker.MlkemPublicKeyBytes())
	require.NoError(t, err)
	staticSecret, staticCiphertext := workerKey.Encapsulate()
	encryptedCiphertext, err := ss.encryptAndHash(staticCiphertext)
	require.NoError(t, err)
	ss.mixKey(staticSecret)
	zeroBytes(staticSecret)
	payload, err := ss.encryptAndHash(nil)
	require.NoError(t, err)
	return bytes.Join([][]byte{modePrefix(testMode), ephemeral, encryptedKey, encryptedCiphertext, payload}, nil)

}

func TestHandshakeAuthenticatesTheModeInThePrologue(t *testing.T) {
	worker, err := GenerateCompositeKeypair()
	require.NoError(t, err)
	ephemeral, err := mlkem.GenerateKey1024()
	require.NoError(t, err)
	prologue, err := handshakePrologue(testWorkerID, testMode)
	require.NoError(t, err)
	require.Equal(t, []byte("leapmux.channel.handshake.v2\x00\x00\x00\x00\x01"+testWorkerID), prologue)
	changed := slices.Clone(prologue)
	changed[len("leapmux.channel.handshake.v2\x00")+3] = 2
	offer := testOfferWithPrologue(t, worker, changed, ephemeral.EncapsulationKey().Bytes())
	require.Equal(t, []byte{0, 0, 0, 1}, offer[:4])
	rnd := systemEntropy
	rnd.p521Key = func() (*ecdh.PrivateKey, error) {
		t.Fatal("the responder must refuse before generating its ephemeral key")
		return nil, nil
	}
	reply, session, err := responderHandshake(rnd, worker, testWorkerID, testMode, offer)
	require.ErrorContains(t, err, "decrypt message1")
	assert.Nil(t, reply)
	assert.Nil(t, session)
}

func TestResponderRefusesAnInvalidEphemeralMlkemKey(t *testing.T) {
	worker, err := GenerateCompositeKeypair()
	require.NoError(t, err)
	prologue, err := handshakePrologue(testWorkerID, testMode)
	require.NoError(t, err)
	message1 := testOfferWithPrologue(t, worker, prologue, bytes.Repeat([]byte{0xFF}, contracts.MlkemPublicKeySize))

	for _, tc := range []struct {
		name   string
		offset int
		want   string
	}{
		{name: "key parse follows all authentication", offset: -1, want: "parse message1 ephemeral ML-KEM key"},
		{name: "static ciphertext authentication precedes key parse", offset: modeLen + dhLen + contracts.MlkemPublicKeySize + chacha20poly1305.Overhead, want: "decrypt message1 static ML-KEM ciphertext"},
		{name: "payload authentication precedes key parse", offset: len(message1) - 1, want: "decrypt message1 payload"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			corrupted := slices.Clone(message1)
			if tc.offset >= 0 {
				corrupted[tc.offset] ^= 0xFF
			}
			_, session, err := ResponderHandshake(worker, testWorkerID, testMode, corrupted)
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.want)
			assert.Nil(t, session)
		})
	}
}

func TestFinishClearsTheStateOnEveryExit(t *testing.T) {
	worker, err := GenerateCompositeKeypair()
	require.NoError(t, err)
	for _, tc := range []struct {
		name   string
		offset int
		short  bool
	}{
		{name: "short message", short: true},
		{name: "forged payload tag", offset: postQuantumMessage2Size - contracts.SlhdsaSignatureSize - 1},
		{name: "invalid responder point", offset: modeLen},
		{name: "forged signature", offset: postQuantumMessage2Size - 1},
		{name: "success", offset: -1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			state, message := startTestHandshake(t, worker, testWorkerID)
			reply, workerSession, err := ResponderHandshake(worker, testWorkerID, testMode, message)
			require.NoError(t, err)
			defer workerSession.Zero()
			if tc.short {
				reply = reply[:modeLen-1]
			} else if tc.offset >= 0 {
				reply[tc.offset] ^= 0xff
			}
			session, err := state.Finish(reply)
			if tc.short || tc.offset >= 0 {
				require.Error(t, err)
				assert.Nil(t, session)
			} else {
				require.NoError(t, err)
				session.Zero()
			}
			assert.Nil(t, state.ss)
			assert.Equal(t, make([]byte, contracts.P521PrivateKeySize), state.p521Scalar)
			assert.Equal(t, make([]byte, mlkem.SeedSize), state.mlkemSeed)
			_, err = state.Finish(reply)
			require.Error(t, err)
		})
	}
}

func TestHandshake1ClearsItsSecretsOnAFailure(t *testing.T) {
	worker, err := GenerateCompositeKeypair()
	require.NoError(t, err)
	signingKey := slhdsaPublicKey(t, worker)
	rnd := systemEntropy
	rnd.p521Key = func() (*ecdh.PrivateKey, error) {
		t.Fatal("invalid mode or static keys must fail before ephemeral generation")
		return nil, nil
	}
	_, _, err = initiatorHandshake1(rnd, testWorkerID, 0, worker.P521PublicKeyBytes(), worker.MlkemPublicKeyBytes(), signingKey)
	require.ErrorContains(t, err, "encryption mode")
	_, _, err = initiatorHandshake1(rnd, testWorkerID, testMode, make([]byte, dhLen), worker.MlkemPublicKeyBytes(), signingKey)
	require.ErrorContains(t, err, "P-521")
	_, _, err = initiatorHandshake1(rnd, testWorkerID, testMode, worker.P521PublicKeyBytes(), nil, signingKey)
	require.ErrorContains(t, err, "ML-KEM")

	rnd = systemEntropy
	injected := errors.New("entropy lookup failed")
	seed := bytes.Repeat([]byte{9}, mlkem.SeedSize)
	rnd.mlkemKey = func() (*mlkem.DecapsulationKey1024, []byte, error) {
		return nil, seed, injected
	}
	state, message, err := initiatorHandshake1(rnd, testWorkerID, testMode, worker.P521PublicKeyBytes(), worker.MlkemPublicKeyBytes(), signingKey)
	require.ErrorIs(t, err, injected)
	assert.Nil(t, state)
	assert.Nil(t, message)
	assert.Equal(t, make([]byte, len(seed)), seed)
}

func TestOfferRekeyPQClearsItsSecretsOnAFailure(t *testing.T) {
	worker, err := GenerateCompositeKeypair()
	require.NoError(t, err)
	rnd := systemEntropy
	var sharedSecret []byte
	rnd.encapsulate = func(ek *mlkem.EncapsulationKey1024) ([]byte, []byte) {
		var ciphertext []byte
		sharedSecret, ciphertext = ek.Encapsulate()
		return sharedSecret, ciphertext
	}
	rnd.mlkemKey = func() (*mlkem.DecapsulationKey1024, []byte, error) {
		return nil, nil, errors.New("key generation failed")
	}
	offer, err := offerRekeyPQ(rnd, worker.MlkemPublicKeyBytes())
	require.Error(t, err)
	assert.Nil(t, offer)
	require.NotEmpty(t, sharedSecret)
	assert.Equal(t, make([]byte, keyLen), sharedSecret)
}

func TestCipherStateAuthenticatesItsAssociatedData(t *testing.T) {
	key := [keyLen]byte{1}
	receiver := &CipherState{k: key}
	sender := &CipherState{k: key}
	ad := []byte("channel-envelope")
	ciphertext, err := sender.Encrypt(nil, ad, []byte("payload"))
	require.NoError(t, err)
	_, err = receiver.Decrypt([]byte("other"), ciphertext)
	require.Error(t, err)
	_, err = receiver.Decrypt(nil, ciphertext)
	require.Error(t, err)
	plaintext, err := receiver.Decrypt(ad, ciphertext)
	require.NoError(t, err)
	assert.Equal(t, []byte("payload"), plaintext)

	previousKey := [keyLen]byte{2}
	receiver = &CipherState{k: previousKey}
	oldSender := &CipherState{k: previousKey}
	dhSecret := bytes.Repeat([]byte{3}, dhLen)
	receiver.rekeyWithSecret(dhSecret, nil, true)
	ciphertext, err = oldSender.Encrypt(nil, ad, []byte("old epoch"))
	require.NoError(t, err)
	_, err = receiver.Decrypt([]byte("other"), ciphertext)
	require.Error(t, err)
	_, err = receiver.Decrypt(nil, ciphertext)
	require.Error(t, err)
	plaintext, err = receiver.Decrypt(ad, ciphertext)
	require.NoError(t, err, "a failed attempt must not advance the previous key's nonce")
	assert.Equal(t, []byte("old epoch"), plaintext)
}

func TestRekeyPQRefusesMalformedInput(t *testing.T) {
	worker, err := GenerateCompositeKeypair()
	require.NoError(t, err)
	offer, err := OfferRekeyPQ(worker.MlkemPublicKeyBytes())
	require.NoError(t, err)
	staticCiphertext := slices.Clone(offer.StaticCiphertext)
	ephemeralPublicKey := slices.Clone(offer.EphemeralPublicKey)
	offer.Zero()

	_, _, err = AnswerRekeyPQ(worker.MlkemDecapsulationKey, staticCiphertext[:1567], ephemeralPublicKey)
	require.Error(t, err)
	_, _, err = AnswerRekeyPQ(worker.MlkemDecapsulationKey, staticCiphertext, ephemeralPublicKey[:1567])
	require.Error(t, err)
	_, _, err = AnswerRekeyPQ(worker.MlkemDecapsulationKey, staticCiphertext, bytes.Repeat([]byte{0xFF}, contracts.MlkemPublicKeySize))
	require.Error(t, err)
	_, _, err = AnswerRekeyPQ(nil, staticCiphertext, nil)
	require.Error(t, err)
	_, _, err = AnswerRekeyPQ(nil, nil, ephemeralPublicKey)
	require.Error(t, err)

	realOffer, err := OfferRekeyPQ(worker.MlkemPublicKeyBytes())
	require.NoError(t, err)
	_, err = realOffer.Accept(make([]byte, contracts.MlkemCiphertextSize-1))
	require.Error(t, err)
	var nilOffer *RekeyPQOffer
	_, err = nilOffer.Accept([]byte{1})
	require.Error(t, err)
	_, err = OfferRekeyPQ(nil)
	require.Error(t, err)
	_, _, err = AnswerRekeyPQ(nil, nil, nil)
	require.Error(t, err)
	_, err = nilOffer.Accept(nil)
	require.Error(t, err)
	nilOffer.Zero()
}

type noiseKeyPairVector struct {
	P521Hex   string `json:"p521_hex"`
	MlkemHex  string `json:"mlkemHex"`
	SlhdsaHex string `json:"slhdsaHex"`
}

type noisePrivateVector struct {
	P521Hex      string `json:"p521_scalar_hex"`
	MlkemSeedHex string `json:"mlkemSeedHex"`
	SlhdsaHex    string `json:"slhdsaHex"`
}

type noiseEntropyVector struct {
	P521ScalarHex             string `json:"p521_scalar_hex,omitempty"`
	MlkemKeygenSeedHex        string `json:"mlkemKeygenSeedHex,omitempty"`
	MlkemEncapsulationSeedHex string `json:"mlkemEncapsulationSeedHex,omitempty"`
	SignRandomHex             string `json:"signRandomHex,omitempty"`
}

type noiseFrameVector struct {
	CorrelationID string `json:"correlationId"`
	Flags         uint32 `json:"flags"`
	Plaintext     string `json:"plaintext"`
	CiphertextHex string `json:"ciphertextHex"`
}

type noiseHandshakeVector struct {
	Name             string                   `json:"name"`
	EncryptionMode   leapmuxv1.EncryptionMode `json:"encryptionMode"`
	WorkerID         string                   `json:"workerId"`
	ChannelID        string                   `json:"channelId"`
	ResponderPrivate noisePrivateVector       `json:"responderPrivate"`
	ResponderPublic  noiseKeyPairVector       `json:"responderPublic"`
	InitiatorEntropy noiseEntropyVector       `json:"initiatorEntropy"`
	ResponderEntropy noiseEntropyVector       `json:"responderEntropy"`
	Message1Hex      string                   `json:"message1Hex"`
	Message2Hex      string                   `json:"message2Hex"`
	InitiatorFrames  []noiseFrameVector       `json:"initiatorFrames"`
	ResponderFrames  []noiseFrameVector       `json:"responderFrames"`
}

type noiseHandshakeFixture struct {
	Readme  string                 `json:"_readme"`
	Vectors []noiseHandshakeVector `json:"vectors"`
}

func patternedBytes(size int, offset byte) []byte {
	out := make([]byte, size)
	for i := range out {
		out[i] = byte(i) + offset
	}
	return out
}

func vectorScalar(offset byte) []byte {
	scalar := patternedBytes(contracts.P521PrivateKeySize, offset)
	scalar[0] = 0
	return scalar
}

func deterministicPrivateVector(t *testing.T, offset byte) noisePrivateVector {
	t.Helper()
	_, privateKey, err := slhdsa.GenerateKey(bytes.NewReader(patternedBytes(96, offset+2)), slhdsa.SHAKE_256f)
	require.NoError(t, err)
	privateBytes, err := privateKey.MarshalBinary()
	require.NoError(t, err)
	return noisePrivateVector{
		P521Hex:      hex.EncodeToString(vectorScalar(offset)),
		MlkemSeedHex: hex.EncodeToString(patternedBytes(64, offset+1)),
		SlhdsaHex:    hex.EncodeToString(privateBytes),
	}
}

func sourceHandshakeVectors(t *testing.T) noiseHandshakeFixture {
	t.Helper()
	fixture := noiseHandshakeFixture{Readme: "Cross-language Noise channel handshake and transport-frame vectors. Go owns these files; the TypeScript suite replays the same private keys, entropy, messages, and frame associated data."}
	const modeName = "post-quantum"
	for _, offset := range []byte{1, 31} {
		v := noiseHandshakeVector{
			Name:             fmt.Sprintf("%s-%d", modeName, offset),
			EncryptionMode:   testMode,
			WorkerID:         "worker-é-" + modeName,
			ChannelID:        "channel-" + modeName,
			ResponderPrivate: deterministicPrivateVector(t, offset),
			InitiatorEntropy: noiseEntropyVector{
				P521ScalarHex:             hex.EncodeToString(vectorScalar(offset + 3)),
				MlkemEncapsulationSeedHex: hex.EncodeToString(patternedBytes(32, offset+4)),
			},
			ResponderEntropy: noiseEntropyVector{
				P521ScalarHex: hex.EncodeToString(vectorScalar(offset + 5)),
			},
			InitiatorFrames: []noiseFrameVector{
				{CorrelationID: "9007199254740993", Flags: 1, Plaintext: "from the initiator"},
				{CorrelationID: "9007199254740993", Flags: 2},
			},
			ResponderFrames: []noiseFrameVector{
				{CorrelationID: "5", Plaintext: "from the responder"},
				{CorrelationID: "6"},
				{CorrelationID: "7", Plaintext: "after the empty response"},
			},
		}
		v.InitiatorEntropy.MlkemKeygenSeedHex = hex.EncodeToString(patternedBytes(64, offset+6))
		v.ResponderEntropy.MlkemEncapsulationSeedHex = hex.EncodeToString(patternedBytes(32, offset+7))
		v.ResponderEntropy.SignRandomHex = hex.EncodeToString(patternedBytes(32, offset+8))
		fixture.Vectors = append(fixture.Vectors, v)
	}
	return fixture
}

func decodeVectorHex(t *testing.T, value string) []byte {
	t.Helper()
	decoded, err := hex.DecodeString(value)
	require.NoError(t, err)
	return decoded
}

func vectorEntropy(t *testing.T, v noiseEntropyVector) entropy {
	t.Helper()
	p521Scalar := decodeVectorHex(t, v.P521ScalarHex)
	mlkemSeed := decodeVectorHex(t, v.MlkemKeygenSeedHex)
	encapsulationSeed := decodeVectorHex(t, v.MlkemEncapsulationSeedHex)
	signRandom := decodeVectorHex(t, v.SignRandomHex)
	return entropy{
		p521Key: func() (*ecdh.PrivateKey, error) {
			return ParseP521PrivateKey(p521Scalar)
		},
		mlkemKey: func() (*mlkem.DecapsulationKey1024, []byte, error) {
			seed := slices.Clone(mlkemSeed)
			key, err := mlkem.NewDecapsulationKey1024(seed)
			return key, seed, err
		},
		encapsulate: func(ek *mlkem.EncapsulationKey1024) ([]byte, []byte) {
			sharedSecret, ciphertext, err := mlkemtest.Encapsulate1024(ek, encapsulationSeed)
			require.NoError(t, err)
			return sharedSecret, ciphertext
		},
		signRandom: bytes.NewReader(signRandom),
	}
}

// sealVectorFrame encrypts a frame as channelwire.SealChannelMessage does, which
// this package cannot import.
func sealVectorFrame(t *testing.T, sender *Session, channelID string, frame noiseFrameVector) []byte {
	t.Helper()
	correlationID, err := strconv.ParseUint(frame.CorrelationID, 10, 64)
	require.NoError(t, err)
	ad := append(binary.BigEndian.AppendUint32(nil, frame.Flags), channelID...)
	ciphertext, err := sender.Encrypt(nil, ad, append(binary.BigEndian.AppendUint64(nil, correlationID), frame.Plaintext...))
	require.NoError(t, err)
	return ciphertext
}

func replayHandshakeVector(t *testing.T, v noiseHandshakeVector) noiseHandshakeVector {
	t.Helper()
	worker, err := RestoreCompositeKeypair(
		decodeVectorHex(t, v.ResponderPrivate.P521Hex),
		decodeVectorHex(t, v.ResponderPrivate.MlkemSeedHex),
		decodeVectorHex(t, v.ResponderPrivate.SlhdsaHex),
	)
	require.NoError(t, err)
	v.ResponderPublic = noiseKeyPairVector{
		P521Hex:   hex.EncodeToString(worker.P521PublicKeyBytes()),
		MlkemHex:  hex.EncodeToString(worker.MlkemPublicKeyBytes()),
		SlhdsaHex: hex.EncodeToString(slhdsaPublicKey(t, worker)),
	}
	require.Equal(t, testMode, v.EncryptionMode)
	hs, message1, err := initiatorHandshake1(vectorEntropy(t, v.InitiatorEntropy), v.WorkerID, testMode, worker.P521PublicKeyBytes(), worker.MlkemPublicKeyBytes(), slhdsaPublicKey(t, worker))
	require.NoError(t, err)
	message2, responder, err := responderHandshake(vectorEntropy(t, v.ResponderEntropy), worker, v.WorkerID, testMode, message1)
	require.NoError(t, err)
	defer responder.Zero()
	initiator, err := hs.Finish(message2)
	require.NoError(t, err)
	defer initiator.Zero()

	v.Message1Hex = hex.EncodeToString(message1)
	v.Message2Hex = hex.EncodeToString(message2)
	sealFrames := func(sender *Session, frames []noiseFrameVector) []noiseFrameVector {
		frames = slices.Clone(frames)
		for i := range frames {
			frame := &frames[i]
			frame.CiphertextHex = hex.EncodeToString(sealVectorFrame(t, sender, v.ChannelID, *frame))
		}
		return frames
	}
	v.InitiatorFrames = sealFrames(initiator, v.InitiatorFrames)
	v.ResponderFrames = sealFrames(responder, v.ResponderFrames)
	return v
}

func TestHandshakeVectors(t *testing.T) {
	path := testutil.RepoPath(t, "testdata", "noise_handshake_vectors.json")
	if *updateVectors {
		fixture := sourceHandshakeVectors(t)
		for i, vector := range fixture.Vectors {
			fixture.Vectors[i] = replayHandshakeVector(t, vector)
		}
		writeNoiseVectorFile(t, path, fixture)
	}
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	var fixture noiseHandshakeFixture
	require.NoError(t, json.Unmarshal(data, &fixture))
	require.Len(t, fixture.Vectors, 2)
	for _, v := range fixture.Vectors {
		t.Run(v.Name, func(t *testing.T) {
			want := replayHandshakeVector(t, v)
			assert.Equal(t, v.ResponderPublic, want.ResponderPublic)
			assert.Equal(t, v.Message1Hex, want.Message1Hex)
			assert.Equal(t, v.Message2Hex, want.Message2Hex)
			assert.Equal(t, v.InitiatorFrames, want.InitiatorFrames)
			assert.Equal(t, v.ResponderFrames, want.ResponderFrames)
		})
	}
}

type noiseRekeyPQVector struct {
	Name                   string             `json:"name"`
	WorkerMlkemSeedHex     string             `json:"workerMlkemSeedHex"`
	InitiatorEntropy       noiseEntropyVector `json:"initiatorEntropy"`
	ResponderEntropy       noiseEntropyVector `json:"responderEntropy"`
	StaticCiphertextHex    string             `json:"staticCiphertextHex"`
	EphemeralPublicKeyHex  string             `json:"ephemeralPublicKeyHex"`
	EphemeralCiphertextHex string             `json:"ephemeralCiphertextHex"`
	PQSecretHex            string             `json:"pqSecretHex"`
}

type noiseRekeyPQFixture struct {
	Readme    string               `json:"_readme"`
	Exchanges []noiseRekeyPQVector `json:"exchanges"`
}

func sourceRekeyPQVectors() noiseRekeyPQFixture {
	return noiseRekeyPQFixture{
		Readme: "Cross-language post-quantum rekey exchange vectors. Each 64-byte secret is the static ML-KEM shared secret followed by the ephemeral ML-KEM shared secret.",
		Exchanges: []noiseRekeyPQVector{{
			Name:               "static-and-ephemeral-mlkem",
			WorkerMlkemSeedHex: hex.EncodeToString(patternedBytes(64, 71)),
			InitiatorEntropy: noiseEntropyVector{
				MlkemKeygenSeedHex:        hex.EncodeToString(patternedBytes(64, 72)),
				MlkemEncapsulationSeedHex: hex.EncodeToString(patternedBytes(32, 73)),
			},
			ResponderEntropy: noiseEntropyVector{
				MlkemEncapsulationSeedHex: hex.EncodeToString(patternedBytes(32, 74)),
			},
		}},
	}
}

func replayRekeyPQVector(t *testing.T, v noiseRekeyPQVector) (staticCiphertext, ephemeralPublicKey, ephemeralCiphertext, responderSecret, initiatorSecret []byte) {
	t.Helper()
	workerKey, err := mlkem.NewDecapsulationKey1024(decodeVectorHex(t, v.WorkerMlkemSeedHex))
	require.NoError(t, err)
	offer, err := offerRekeyPQ(vectorEntropy(t, v.InitiatorEntropy), workerKey.EncapsulationKey().Bytes())
	require.NoError(t, err)
	staticCiphertext = slices.Clone(offer.StaticCiphertext)
	ephemeralPublicKey = slices.Clone(offer.EphemeralPublicKey)
	responderSecret, ephemeralCiphertext, err = answerRekeyPQ(vectorEntropy(t, v.ResponderEntropy), workerKey, staticCiphertext, ephemeralPublicKey)
	require.NoError(t, err)
	initiatorSecret, err = offer.Accept(ephemeralCiphertext)
	require.NoError(t, err)
	return staticCiphertext, ephemeralPublicKey, ephemeralCiphertext, responderSecret, initiatorSecret
}

func TestRekeyPQVectors(t *testing.T) {
	path := testutil.RepoPath(t, "testdata", "noise_rekey_pq_vectors.json")
	if *updateVectors {
		fixture := sourceRekeyPQVectors()
		for i := range fixture.Exchanges {
			v := &fixture.Exchanges[i]
			staticCiphertext, ephemeralPublicKey, ephemeralCiphertext, responderSecret, initiatorSecret := replayRekeyPQVector(t, *v)
			require.Equal(t, responderSecret, initiatorSecret)
			v.StaticCiphertextHex = hex.EncodeToString(staticCiphertext)
			v.EphemeralPublicKeyHex = hex.EncodeToString(ephemeralPublicKey)
			v.EphemeralCiphertextHex = hex.EncodeToString(ephemeralCiphertext)
			v.PQSecretHex = hex.EncodeToString(responderSecret)
			Zero(responderSecret)
			Zero(initiatorSecret)
		}
		writeNoiseVectorFile(t, path, fixture)
	}
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	var fixture noiseRekeyPQFixture
	require.NoError(t, json.Unmarshal(data, &fixture))
	require.NotEmpty(t, fixture.Exchanges)
	for _, v := range fixture.Exchanges {
		t.Run(v.Name, func(t *testing.T) {
			staticCiphertext, ephemeralPublicKey, ephemeralCiphertext, responderSecret, initiatorSecret := replayRekeyPQVector(t, v)
			defer Zero(responderSecret)
			defer Zero(initiatorSecret)
			assert.Equal(t, responderSecret, initiatorSecret)
			assert.Equal(t, v.StaticCiphertextHex, hex.EncodeToString(staticCiphertext))
			assert.Equal(t, v.EphemeralPublicKeyHex, hex.EncodeToString(ephemeralPublicKey))
			assert.Equal(t, v.EphemeralCiphertextHex, hex.EncodeToString(ephemeralCiphertext))
			assert.Equal(t, v.PQSecretHex, hex.EncodeToString(responderSecret))
		})
	}
}

func writeNoiseVectorFile(t *testing.T, path string, value any) {
	t.Helper()
	data, err := json.MarshalIndent(value, "", "  ")
	require.NoError(t, err)
	data = append(data, '\n')
	require.NoError(t, os.WriteFile(path, data, 0o644))
}

func BenchmarkSignedHybridHandshake(b *testing.B) {
	worker, err := GenerateCompositeKeypair()
	require.NoError(b, err)
	signingKey, err := worker.SlhdsaPublicKeyBytes()
	require.NoError(b, err)
	b.ReportAllocs()
	for b.Loop() {
		state, offer, err := InitiatorHandshake1(testWorkerID, testMode, worker.P521PublicKeyBytes(), worker.MlkemPublicKeyBytes(), signingKey)
		require.NoError(b, err)
		reply, workerSession, err := ResponderHandshake(worker, testWorkerID, testMode, offer)
		require.NoError(b, err)
		client, err := state.Finish(reply)
		require.NoError(b, err)
		workerSession.Zero()
		client.Zero()
	}
}

func BenchmarkSignedHybridRekeyAgreement(b *testing.B) {
	worker, err := GenerateCompositeKeypair()
	require.NoError(b, err)
	b.ReportAllocs()
	for b.Loop() {
		initiator, err := GenerateEphemeralP521Key()
		require.NoError(b, err)
		responder, err := GenerateEphemeralP521Key()
		require.NoError(b, err)
		offer, err := OfferRekeyPQ(worker.MlkemPublicKeyBytes())
		require.NoError(b, err)
		peerSecret, ct, err := AnswerRekeyPQ(worker.MlkemDecapsulationKey, offer.StaticCiphertext, offer.EphemeralPublicKey)
		require.NoError(b, err)
		secret, err := offer.Accept(ct)
		require.NoError(b, err)
		clientDH, _, err := DeriveRekeySecrets(RekeyMaterial{LocalEphemeralPriv: initiator, PeerEphemeralPub: responder.PublicKey(), PQSharedSecret: secret})
		require.NoError(b, err)
		workerDH, _, err := DeriveRekeySecrets(RekeyMaterial{LocalEphemeralPriv: responder, PeerEphemeralPub: initiator.PublicKey(), PQSharedSecret: peerSecret})
		require.NoError(b, err)
		Zero(clientDH)
		Zero(workerDH)
		Zero(secret)
		Zero(peerSecret)
	}
}
