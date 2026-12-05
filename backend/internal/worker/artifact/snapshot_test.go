package artifact

import (
	"bytes"
	"math/rand/v2"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
)

func TestSnapshotRoundTripAndIntegrity(t *testing.T) {
	t.Parallel()
	random := rand.NewChaCha8([32]byte{})
	raw := make([]byte, contracts.MaxArtifactSourceBytes)
	_, err := random.Read(raw)
	require.NoError(t, err)
	for _, tc := range []struct {
		label       string
		source      []byte
		compression leapmuxv1.ContentCompression
	}{
		{"uncompressed binary", raw, leapmuxv1.ContentCompression_CONTENT_COMPRESSION_NONE},
		{"compressed binary", bytes.Repeat([]byte{0, 0xff}, 65536), leapmuxv1.ContentCompression_CONTENT_COMPRESSION_ZSTD},
	} {
		t.Run(tc.label, func(t *testing.T) {
			snapshot, err := EncodeSnapshot(tc.source)
			require.NoError(t, err)
			assert.Equal(t, tc.compression, snapshot.Compression)
			decoded, err := DecodeSnapshot(snapshot)
			require.NoError(t, err)
			assert.True(t, bytes.Equal(tc.source, decoded))

			snapshot.SHA256[0] ^= 1
			decoded, err = DecodeSnapshot(snapshot)
			require.ErrorContains(t, err, "digest")
			assert.Nil(t, decoded)
		})
	}
	_, err = EncodeSnapshot(nil)
	require.Error(t, err)
	_, err = EncodeSnapshot(make([]byte, contracts.MaxArtifactSourceBytes+1))
	require.Error(t, err)
}
