package tunnel

import (
	"context"
	"encoding/hex"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	noiseutil "github.com/leapmux/leapmux/internal/noise"
	"github.com/leapmux/leapmux/internal/workerkeys"
)

// compositeHexOf assembles the generated P-521, ML-KEM, and SLH-DSA public
// keys in bundle order, then encodes the bytes in hexadecimal.
func compositeHexOf(t *testing.T) (string, *noiseutil.CompositeKeypair) {
	t.Helper()
	ck, err := noiseutil.GenerateCompositeKeypair()
	require.NoError(t, err)
	keys, err := workerkeys.Of(ck)
	require.NoError(t, err)
	composite := append(append(append([]byte{}, keys.GetP521()...), keys.GetMlkem()...), keys.GetSlhdsa()...)
	return hex.EncodeToString(composite), ck
}

func TestNewExpectedWorkerKeyPinDecodesTheExactComposite(t *testing.T) {
	compositeHex, ck := compositeHexOf(t)

	pin, err := NewExpectedWorkerKeyPin(compositeHex)
	require.NoError(t, err)

	expected, err := workerkeys.Of(ck)
	require.NoError(t, err)
	assert.True(t, workerkeys.Equal(pin.keys, expected))
}

func TestNewExpectedWorkerKeyPinRefusesMalformedExpectations(t *testing.T) {
	validHex, _ := compositeHexOf(t)
	validBytes, err := hex.DecodeString(validHex)
	require.NoError(t, err)

	// An all-zero P-521 point has the correct width and an invalid prefix.
	invalidPoint := append([]byte{}, validBytes...)
	for i := 0; i < contracts.P521PublicKeySize; i++ {
		invalidPoint[i] = 0
	}

	tests := []struct {
		name  string
		hex   string
		errIs string
	}{
		{"empty", "", "want"},
		{"not hex", "zz" + validHex[2:], "lowercase hexadecimal"},
		{"truncated set", validHex[:len(validHex)-2], "want"},
		{"invalid P-521 point", hex.EncodeToString(invalidPoint), "unusable"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			pin, err := NewExpectedWorkerKeyPin(tt.hex)
			require.Error(t, err)
			assert.Nil(t, pin)
			assert.Contains(t, err.Error(), tt.errIs)
		})
	}
}

func TestExpectedWorkerKeyPinResolvesOnlyTheExpectedSet(t *testing.T) {
	compositeHex, ck := compositeHexOf(t)
	pin, err := NewExpectedWorkerKeyPin(compositeHex)
	require.NoError(t, err)

	expected, err := workerkeys.Of(ck)
	require.NoError(t, err)
	commit, err := pin.Resolve(context.Background(), "worker-a", expected)
	require.NoError(t, err)
	assert.Nil(t, commit, "an immutable expectation records nothing")
}

func TestExpectedWorkerKeyPinRefusesADifferentSet(t *testing.T) {
	compositeHex, ck := compositeHexOf(t)
	pin, err := NewExpectedWorkerKeyPin(compositeHex)
	require.NoError(t, err)

	otherHex, other := compositeHexOf(t)
	require.NotEqual(t, compositeHex, otherHex)
	presented, err := workerkeys.Of(other)
	require.NoError(t, err)

	commit, err := pin.Resolve(context.Background(), "worker-a", presented)
	require.Error(t, err)
	assert.Nil(t, commit)

	var mismatch *WorkerKeyMismatchError
	require.ErrorAs(t, err, &mismatch)
	assert.Equal(t, compositeHex, mismatch.ExpectedPublicKeyHex())
	assert.Equal(t, otherHex, mismatch.PresentedPublicKeyHex())
	expected, err := workerkeys.Of(ck)
	require.NoError(t, err)
	assert.Equal(t, workerkeys.Fingerprint(expected), mismatch.ExpectedFingerprint())
	assert.Equal(t, workerkeys.Fingerprint(presented), mismatch.PresentedFingerprint())
	presented.P521[0] ^= 0xff
	assert.Equal(t, otherHex, mismatch.PresentedPublicKeyHex(), "the mismatch owns its evidence")
}

func TestExpectedWorkerKeyPinMismatchSurvivesWrapping(t *testing.T) {
	compositeHex, _ := compositeHexOf(t)
	pin, err := NewExpectedWorkerKeyPin(compositeHex)
	require.NoError(t, err)

	otherHex, _ := compositeHexOf(t)
	presented, err := hex.DecodeString(otherHex)
	require.NoError(t, err)
	x, m, s := splitComposite(t, presented)

	// OpenChannel wraps the pin error; the typed mismatch must survive it so
	// the desktop layer can claim a mismatch transition.
	wrapped := fmt.Errorf("worker key pin: %w",
		fmt.Errorf("open channel: %w", mustResolveErr(t, pin, x, m, s)))

	var mismatch *WorkerKeyMismatchError
	require.ErrorAs(t, wrapped, &mismatch)
	assert.Equal(t, compositeHex, mismatch.ExpectedPublicKeyHex())
	assert.Equal(t, otherHex, mismatch.PresentedPublicKeyHex())
	assert.NotEmpty(t, mismatch.ExpectedFingerprint())
	assert.NotEmpty(t, mismatch.PresentedFingerprint())
	assert.NotEqual(t, mismatch.ExpectedFingerprint(), mismatch.PresentedFingerprint())
}

// splitComposite splits the composite encoding at the generated key sizes.
func splitComposite(t *testing.T, raw []byte) (x, m, s []byte) {
	t.Helper()
	require.Len(t, raw, contracts.P521PublicKeySize+contracts.MlkemPublicKeySize+contracts.SlhdsaPublicKeySize)
	return raw[:contracts.P521PublicKeySize],
		raw[contracts.P521PublicKeySize : contracts.P521PublicKeySize+contracts.MlkemPublicKeySize],
		raw[contracts.P521PublicKeySize+contracts.MlkemPublicKeySize:]
}

func mustResolveErr(t *testing.T, pin *ExpectedWorkerKeyPin, x, m, s []byte) error {
	t.Helper()
	commit, err := pin.Resolve(context.Background(), "worker-a", &leapmuxv1.WorkerPublicKeys{P521: x, Mlkem: m, Slhdsa: s})
	require.Error(t, err)
	assert.Nil(t, commit)
	return err
}
