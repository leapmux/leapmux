package seal

import (
	"bytes"
	"crypto/ecdh"
	"crypto/hmac"
	"crypto/mlkem"
	"crypto/mlkem/mlkemtest"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"hash"
	"strings"
	"testing"
	"time"

	"github.com/cloudflare/circl/sign/slhdsa"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/blake2b"
	"golang.org/x/crypto/chacha20poly1305"
	"google.golang.org/protobuf/proto"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/noise"
	"github.com/leapmux/leapmux/internal/workerkeys"
)

func patterned(size int, seed byte) []byte {
	out := make([]byte, size)
	for i := range out {
		out[i] = seed + byte(i*7)
	}
	return out
}

// patternedScalar is a P-521 scalar below the group order.
func patternedScalar(seed byte) []byte {
	scalar := patterned(contracts.P521PrivateKeySize, seed)
	scalar[0] = 0
	return scalar
}

func fromBase64(t *testing.T, vector string) []byte {
	t.Helper()
	out, err := base64.StdEncoding.DecodeString(strings.ReplaceAll(vector, "\n", ""))
	require.NoError(t, err)
	return out
}

// patternedReceiver is a Worker with fixed keys.
func patternedReceiver(t *testing.T) (*noise.CompositeKeypair, *leapmuxv1.WorkerPublicKeys) {
	t.Helper()
	const seed = 11
	_, signing, err := slhdsa.GenerateKey(bytes.NewReader(patterned(96, seed)), slhdsa.SHAKE_256f)
	require.NoError(t, err)
	encoded, err := signing.MarshalBinary()
	require.NoError(t, err)
	worker, err := noise.RestoreCompositeKeypair(patternedScalar(seed+1), patterned(64, seed+2), encoded)
	require.NoError(t, err)
	keys, err := workerkeys.Of(worker)
	require.NoError(t, err)
	return worker, keys
}

// patternedEntropy gives the one-time keys of the vectors.
func patternedEntropy(t *testing.T) hybridEntropy {
	t.Helper()
	return hybridEntropy{
		p521Key: func() (*ecdh.PrivateKey, error) { return noise.ParseP521PrivateKey(patternedScalar(21)) },
		encapsulate: func(ek *mlkem.EncapsulationKey1024) ([]byte, []byte) {
			secret, ciphertext, err := mlkemtest.Encapsulate1024(ek, patterned(32, 22))
			require.NoError(t, err)
			return secret, ciphertext
		},
	}
}

func TestChangeVectors(t *testing.T) {
	t.Parallel()
	key := patterned(ChangeKeySize, 3)
	for _, tc := range []struct {
		name    string
		vector  string
		userID  string
		purpose string
		id      string
		page    uint32
		message []byte
	}{
		{"a change", vectorChange, "user-é", PurposeAccountChange, "change-1.2", 0, []byte("one change")},
		{"an empty first page of a copy", vectorCopyPage1, "user-1", PurposeAccountCopy, "copy-1", 1, nil},
		{"the last page of a copy", vectorCopyPage128, "user-1", PurposeAccountCopy, "copy-1", 128, patterned(1000, 9)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			want := fromBase64(t, tc.vector)
			got, err := sealChange(key, tc.userID, tc.purpose, tc.id, tc.page, tc.message)
			require.NoError(t, err)
			assert.Equal(t, want, got)
			require.NoError(t, ValidateChangeEnvelope(want))
			opened, err := OpenChange(key, tc.userID, tc.purpose, tc.id, tc.page, want)
			require.NoError(t, err)
			assert.True(t, bytes.Equal(tc.message, opened))
		})
	}

	worker, keys := patternedReceiver(t)
	for purpose, tc := range map[string]struct{ vector, id string }{
		PurposeAccountChange: {vectorChangeKey, "change-1.2"},
		PurposeAccountCopy:   {vectorCopyKey, "copy-1"},
	} {
		t.Run("the key for "+purpose, func(t *testing.T) {
			t.Parallel()
			want := fromBase64(t, tc.vector)
			assert.Len(t, want, 1754, "the tables of the Hub check this size")
			got, err := wrapChangeKey(patternedEntropy(t), keys, "worker-é", purpose, tc.id, key)
			require.NoError(t, err)
			assert.Equal(t, want, got)
			require.NoError(t, ValidateWrappedChangeKey(want))
			opened, err := OpenChangeKey(worker, "worker-é", purpose, tc.id, want)
			require.NoError(t, err)
			assert.Equal(t, key, opened)
		})
	}
}

// The next two tests calculate one envelope from the primitives alone, in the order in
// which the format is described, so a change of a shared helper cannot change the format
// and its test together.
func TestSealChange_CalculatedFromThePrimitives(t *testing.T) {
	t.Parallel()
	envelope, key, err := SealChange("user-1", "change-1", []byte("text"))
	require.NoError(t, err)

	aad := []byte("LMXC\x01")
	aad = append(aad, "\x00\x06user-1"...)
	aad = append(aad, "\x00\x0eaccount-change"...)
	aad = append(aad, "\x00\x08change-1"...)
	aad = append(aad, 0, 4, 0, 0, 0, 0)
	aead, err := chacha20poly1305.New(key)
	require.NoError(t, err)
	plaintext, err := aead.Open(nil, make([]byte, 12), envelope[5:], aad)
	require.NoError(t, err)
	assert.Equal(t, append([]byte("\x00\x00\x00\x04text"), make([]byte, 1024-5-16-8)...), plaintext)
}

func TestWrapChangeKey_CalculatedFromThePrimitives(t *testing.T) {
	t.Parallel()
	worker, keys := patternedReceiver(t)
	secret := patterned(ChangeKeySize, 3)
	wrapped, err := WrapChangeKey(keys, "worker-1", PurposeAccountChange, "change-1", secret)
	require.NoError(t, err)

	header, sealed := wrapped[:4+1+133+1568], wrapped[4+1+133+1568:]
	require.Equal(t, "LMXS\x01", string(header[:5]))
	ephemeral, err := ecdh.P521().NewPublicKey(header[5 : 5+133])
	require.NoError(t, err)
	dh, err := worker.ECDH(ephemeral)
	require.NoError(t, err)
	kem, err := worker.MlkemDecapsulationKey.Decapsulate(header[5+133:])
	require.NoError(t, err)

	recipient := sha256.Sum256(bytes.Join([][]byte{keys.GetP521(), keys.GetMlkem(), keys.GetSlhdsa()}, nil))
	aad := append(bytes.Clone(header), recipient[:]...)
	aad = append(aad, "\x00\x08worker-1\x00\x0eaccount-change\x00\x08change-1"...)
	mac := func(key []byte, parts ...[]byte) []byte {
		h := hmac.New(func() hash.Hash { h, _ := blake2b.New512(nil); return h }, key)
		h.Write(bytes.Join(parts, nil))
		return h.Sum(nil)
	}
	key := mac(mac([]byte("leapmux-hybrid-seal-v1"), dh, kem), aad, []byte{1})[:32]
	aead, err := chacha20poly1305.New(key)
	require.NoError(t, err)
	opened, err := aead.Open(nil, make([]byte, 12), sealed, aad)
	require.NoError(t, err)
	assert.Equal(t, secret, opened)
}

// Without the length before each value, two different contexts give the same bytes.
func TestChange_TheLengthsSeparateTheContext(t *testing.T) {
	t.Parallel()
	t.Run("LMXC", func(t *testing.T) {
		t.Parallel()
		envelope, key, err := SealChange("u", "account-changex", []byte("text"))
		require.NoError(t, err)
		_, err = OpenChange(key, "uaccount-change", PurposeAccountChange, "x", 0, envelope)
		require.ErrorIs(t, err, ErrOpen)
	})
	t.Run("LMXS", func(t *testing.T) {
		t.Parallel()
		worker, keys := patternedReceiver(t)
		wrapped, err := WrapChangeKey(keys, "w", PurposeAccountChange, "account-changex", patterned(ChangeKeySize, 3))
		require.NoError(t, err)
		_, err = OpenChangeKey(worker, "waccount-change", PurposeAccountChange, "x", wrapped)
		require.ErrorIs(t, err, ErrOpen)
	})
}

func TestSealChange_EachCallHasItsOwnKey(t *testing.T) {
	t.Parallel()
	first, firstKey, err := SealChange("user-1", "change-1", []byte("text"))
	require.NoError(t, err)
	second, secondKey, err := SealChange("user-1", "change-1", []byte("text"))
	require.NoError(t, err)
	assert.NotEqual(t, firstKey, secondKey)
	assert.NotEqual(t, first, second)

	pages := [][]byte{[]byte("same"), []byte("same"), nil}
	envelopes, key, err := SealCopy("user-1", "copy-1", pages)
	require.NoError(t, err)
	require.Len(t, envelopes, 3)
	assert.NotEqual(t, envelopes[0], envelopes[1], "each page has a nonce of its own")
	for i, envelope := range envelopes {
		opened, err := OpenChange(key, "user-1", PurposeAccountCopy, "copy-1", uint32(i+1), envelope)
		require.NoError(t, err)
		assert.True(t, bytes.Equal(pages[i], opened))
	}
	_, otherKey, err := SealCopy("user-1", "copy-1", pages)
	require.NoError(t, err)
	assert.NotEqual(t, key, otherKey, "a second attempt never meets a nonce of the first one")

	none, _, err := SealCopy("user-1", "copy-1", nil)
	require.NoError(t, err)
	assert.Empty(t, none)
}

func TestSealChange_TheSizeIsAPowerOfTwo(t *testing.T) {
	t.Parallel()
	for size, want := range map[int]int{
		0:                          1 << 10,
		1<<10 - changeOverhead:     1 << 10,
		1<<10 - changeOverhead + 1: 2 << 10,
		2<<10 - changeOverhead:     2 << 10,
		2<<10 - changeOverhead + 1: 4 << 10,
		1<<20 - changeOverhead + 1: 2 << 20,
		MaxChangeMessageSize:       2 << 20,
	} {
		message := bytes.Repeat([]byte{7}, size)
		envelope, key, err := SealChange("user-1", "change-1", message)
		require.NoError(t, err)
		assert.Len(t, envelope, want, "a message of %d bytes", size)
		opened, err := OpenChange(key, "user-1", PurposeAccountChange, "change-1", 0, envelope)
		require.NoError(t, err)
		assert.True(t, bytes.Equal(message, opened))
	}
	_, _, err := SealChange("user-1", "change-1", make([]byte, MaxChangeMessageSize+1))
	require.ErrorIs(t, err, ErrMessageTooLarge)
	_, _, err = SealCopy("user-1", "copy-1", [][]byte{nil, make([]byte, MaxChangeMessageSize+1)})
	require.ErrorIs(t, err, ErrMessageTooLarge)
}

func TestOpenChange_RefusesEachChange(t *testing.T) {
	t.Parallel()
	envelopes, key, err := SealCopy("user-1", "copy-1", [][]byte{[]byte("page 1"), []byte("page 2")})
	require.NoError(t, err)
	page := envelopes[0]
	edited := func(at int, value byte) []byte {
		out := bytes.Clone(page)
		out[at] ^= value
		return out
	}
	open := func(key []byte, userID, purpose, id string, number uint32, envelope []byte) error {
		opened, err := OpenChange(key, userID, purpose, id, number, envelope)
		if err != nil {
			assert.Nil(t, opened)
		}
		return err
	}
	require.NoError(t, open(key, "user-1", PurposeAccountCopy, "copy-1", 1, page))
	for name, err := range map[string]error{
		"another user":              open(key, "user-2", PurposeAccountCopy, "copy-1", 1, page),
		"a copy as a change":        open(key, "user-1", PurposeAccountChange, "copy-1", 1, page),
		"another ID":                open(key, "user-1", PurposeAccountCopy, "copy-2", 1, page),
		"page 1 as page 2":          open(key, "user-1", PurposeAccountCopy, "copy-1", 2, page),
		"page 1 as a change":        open(key, "user-1", PurposeAccountCopy, "copy-1", 0, page),
		"another key":               open(patterned(ChangeKeySize, 1), "user-1", PurposeAccountCopy, "copy-1", 1, page),
		"a changed ciphertext":      open(key, "user-1", PurposeAccountCopy, "copy-1", 1, edited(changeHeaderSize, 1)),
		"a changed zero of the end": open(key, "user-1", PurposeAccountCopy, "copy-1", 1, edited(len(page)-chacha20poly1305.Overhead-1, 1)),
		"a changed tag":             open(key, "user-1", PurposeAccountCopy, "copy-1", 1, edited(len(page)-1, 1)),
	} {
		require.ErrorIs(t, err, ErrOpen, name)
	}
	for name, tc := range map[string]struct {
		envelope []byte
		message  string
	}{
		"another magic":                {edited(0, 1), "does not start with LMXC"},
		"version 2":                    {edited(4, 3), "has version 2"},
		"an envelope that is cut off":  {page[:len(page)-1], "want a power of two"},
		"half of an envelope":          {envelopes[0][:512], "want a power of two"},
		"no byte at all":               {nil, "want a power of two"},
		"an envelope that is too long": {make([]byte, 4<<20), "want a power of two"},
	} {
		err := open(key, "user-1", PurposeAccountCopy, "copy-1", 1, tc.envelope)
		require.ErrorContains(t, err, tc.message, name)
		require.Error(t, ValidateChangeEnvelope(tc.envelope), name)
	}
	require.ErrorContains(t, open(key[:31], "user-1", PurposeAccountCopy, "copy-1", 1, page), "the key of a change")
	require.Error(t, open(key, "", PurposeAccountCopy, "copy-1", 1, page), "an empty user is no context")
}

// Only a writer with the key can make such an envelope. The reader must not panic.
func TestOpenChange_RefusesALengthAboveThePlaintext(t *testing.T) {
	t.Parallel()
	key := patterned(ChangeKeySize, 3)
	header := []byte("LMXC\x01")
	for _, length := range []uint32{uint32(MinChangeEnvelopeSize - changeOverhead + 1), 1 << 31, 1<<32 - 1} {
		plaintext := make([]byte, 1024-changeHeaderSize-chacha20poly1305.Overhead)
		binary.BigEndian.PutUint32(plaintext, length)
		aad, err := changeAAD(header, "user-1", PurposeAccountChange, "change-1", 0)
		require.NoError(t, err)
		aead, err := chacha20poly1305.New(key)
		require.NoError(t, err)
		_, err = OpenChange(key, "user-1", PurposeAccountChange, "change-1", 0, aead.Seal(bytes.Clone(header), changeNonce(0), plaintext, aad))
		require.ErrorContains(t, err, "states a message of")
	}
}

func TestOpenChangeKey_RefusesEachChange(t *testing.T) {
	t.Parallel()
	worker, keys := patternedReceiver(t)
	other, err := noise.GenerateCompositeKeypair()
	require.NoError(t, err)
	key := patterned(ChangeKeySize, 3)
	wrapped, err := WrapChangeKey(keys, "worker-1", PurposeAccountChange, "change-1", key)
	require.NoError(t, err)
	edited := func(at int, value byte) []byte {
		out := bytes.Clone(wrapped)
		out[at] ^= value
		return out
	}
	open := func(receiver *noise.CompositeKeypair, workerID, purpose, id string, envelope []byte) error {
		opened, err := OpenChangeKey(receiver, workerID, purpose, id, envelope)
		if err != nil {
			assert.Nil(t, opened)
		}
		return err
	}
	require.NoError(t, open(worker, "worker-1", PurposeAccountChange, "change-1", wrapped), "a Worker opens a key that it wrapped for itself")
	for name, err := range map[string]error{
		"another receiver":            open(other, "worker-1", PurposeAccountChange, "change-1", wrapped),
		"another Worker ID":           open(worker, "worker-2", PurposeAccountChange, "change-1", wrapped),
		"another purpose":             open(worker, "worker-1", PurposeAccountCopy, "change-1", wrapped),
		"another ID":                  open(worker, "worker-1", PurposeAccountChange, "change-2", wrapped),
		"a changed ML-KEM ciphertext": open(worker, "worker-1", PurposeAccountChange, "change-1", edited(hybridPointEnd, 1)),
		"a changed payload":           open(worker, "worker-1", PurposeAccountChange, "change-1", edited(hybridHeaderSize, 1)),
		"a changed tag":               open(worker, "worker-1", PurposeAccountChange, "change-1", edited(len(wrapped)-1, 1)),
	} {
		require.ErrorIs(t, err, ErrOpen, name)
	}
	for name, envelope := range map[string][]byte{
		"another magic":         edited(0, 1),
		"version 2":             edited(4, 3),
		"a point off the curve": edited(versionEnd+1, 0xff),
		"one byte less":         wrapped[:len(wrapped)-1],
		"one byte more":         append(bytes.Clone(wrapped), 0),
		"no byte at all":        nil,
	} {
		require.Error(t, open(worker, "worker-1", PurposeAccountChange, "change-1", envelope), name)
		require.Error(t, ValidateWrappedChangeKey(envelope), name)
	}
	for _, size := range []int{0, 31, 33} {
		_, err := WrapChangeKey(keys, "worker-1", PurposeAccountChange, "change-1", make([]byte, size))
		require.ErrorContains(t, err, "want 32", "a payload of %d bytes", size)
	}
}

// The Hub supplies the public keys of a Worker, so nobody wraps a key for a malformed one.
func TestWrapChangeKey_RefusesAMalformedWorkerKey(t *testing.T) {
	t.Parallel()
	pair, err := noise.GenerateCompositeKeypair()
	require.NoError(t, err)
	for name, change := range map[string]func(*leapmuxv1.WorkerPublicKeys){
		"no P-521 key":                     func(k *leapmuxv1.WorkerPublicKeys) { k.P521 = nil },
		"a P-521 key outside of the curve": func(k *leapmuxv1.WorkerPublicKeys) { k.P521[len(k.P521)-1] ^= 1 },
		"a short ML-KEM key":               func(k *leapmuxv1.WorkerPublicKeys) { k.Mlkem = k.GetMlkem()[1:] },
		"an ML-KEM key of another form":    func(k *leapmuxv1.WorkerPublicKeys) { copy(k.GetMlkem(), bytes.Repeat([]byte{0xff}, 64)) },
	} {
		keys, err := workerkeys.Of(pair)
		require.NoError(t, err)
		keys = proto.CloneOf(keys)
		change(keys)
		wrapped, err := WrapChangeKey(keys, "worker-1", PurposeAccountChange, "change-1", patterned(ChangeKeySize, 3))
		require.Error(t, err, name)
		assert.Empty(t, wrapped, name)
	}
}

func TestNextHistoryHash(t *testing.T) {
	t.Parallel()
	first := NextHistoryHash(HistoryHash{}, "change-1", time.UnixMilli(1766700000123))
	assert.Equal(t, vectorHistoryAfterOne, hex.EncodeToString(first[:]))
	second := NextHistoryHash(first, "change-1.2", time.UnixMilli(1766700000124))
	assert.Equal(t, vectorHistoryAfterTwo, hex.EncodeToString(second[:]))

	for name, other := range map[string]HistoryHash{
		"another time":           NextHistoryHash(first, "change-1.2", time.UnixMilli(1766700000125)),
		"another ID":             NextHistoryHash(first, "change-1.3", time.UnixMilli(1766700000124)),
		"another history before": NextHistoryHash(HistoryHash{1}, "change-1.2", time.UnixMilli(1766700000124)),
		"nothing after it":       first,
	} {
		assert.NotEqual(t, second, other, name)
	}
	assert.Equal(t, second, NextHistoryHash(first, "change-1.2", time.UnixMilli(1766700000124).Add(999*time.Microsecond)),
		"only whole milliseconds count, because the databases store them")

	parsed, err := ParseHistoryHash(second[:])
	require.NoError(t, err)
	assert.Equal(t, second, parsed)
	for _, size := range []int{0, 31, 33} {
		_, err := ParseHistoryHash(make([]byte, size))
		require.Error(t, err, "%d bytes", size)
	}
}

// Two histories can hold the same bytes with another border between the ID and the time.
func TestNextHistoryHash_TheLengthSeparatesTheID(t *testing.T) {
	t.Parallel()
	var eight [8]byte
	copy(eight[:], "xxxxxxxx")
	at := time.UnixMilli(int64(binary.BigEndian.Uint64(eight[:])))
	joined := sha256.Sum256(append(append(make([]byte, 32), "ab"...), eight[:]...))
	assert.NotEqual(t, HistoryHash(joined), NextHistoryHash(HistoryHash{}, "ab", at), "the hash covers the length of the ID also")
}

func TestValidateChangeID(t *testing.T) {
	t.Parallel()
	for _, id := range []string{"a", "0", "change-1.2", strings.Repeat("x", 64), "-", "."} {
		require.NoError(t, ValidateChangeID(id), "%q", id)
	}
	for _, id := range []string{"", strings.Repeat("x", 65), "a/b", "a b", "a_b", "é", "a\x00", "a\n"} {
		require.Error(t, ValidateChangeID(id), "%q", id)
	}
}

func TestValidateObjectID(t *testing.T) {
	t.Parallel()
	for _, id := range []string{"workspace/a", "memory/settings", "memory/read-state", "memory/" + strings.Repeat("x", 64)} {
		require.NoError(t, ValidateObjectID(id), "%q", id)
	}
	for _, id := range []string{"", "workspace", "workspace/", "memory/", "tab/a", "Memory/a", "memory/a/b", "memory/a.b", "memory/" + strings.Repeat("x", 65), "a", "/memory/a"} {
		require.Error(t, ValidateObjectID(id), "%q", id)
	}
}
