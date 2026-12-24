package msgcodec

import (
	"bytes"
	"encoding/hex"
	"fmt"
	"slices"
	"testing"

	"github.com/klauspost/compress/zstd"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
)

func TestCompressDecompressConcurrentRoundTrips(t *testing.T) {
	for _, size := range []int{1, 2, 64, 1 << 20} {
		t.Run(fmt.Sprintf("%d bytes", size), func(t *testing.T) {
			t.Parallel()
			input := bytes.Repeat([]byte{0, 255, 1, 128}, (size+3)/4)[:size]
			for range 8 {
				compressed, compression := Compress(input)
				decoded, err := Decompress(compressed, compression)
				require.NoError(t, err)
				require.Equal(t, input, decoded)
			}
		})
	}
}

func TestDecompressRejectsInvalidFrames(t *testing.T) {
	compressed, compression := Compress(bytes.Repeat([]byte("message content"), 1024))
	for label, input := range map[string][]byte{
		"invalid frame":   {1, 2, 3, 4},
		"truncated frame": compressed[:len(compressed)/2],
	} {
		t.Run(label, func(t *testing.T) {
			_, err := Decompress(input, compression)
			require.Error(t, err)
		})
	}
}

func TestCompressDecompressRoundTrip(t *testing.T) {
	inputs := []string{
		`{"type":"assistant","message":{"content":[{"type":"text","text":"Hello, world!"}]}}`,
		`{"content":"short"}`,
		`{}`,
		// Repetitive content that benefits from compression.
		`{"type":"assistant","message":{"content":[{"type":"text","text":"` +
			"Lorem ipsum dolor sit amet, consectetur adipiscing elit. " +
			"Lorem ipsum dolor sit amet, consectetur adipiscing elit. " +
			"Lorem ipsum dolor sit amet, consectetur adipiscing elit. " +
			`"}]}}`,
	}

	for _, input := range inputs {
		data := []byte(input)
		compressed, compression := Compress(data)
		assert.Equal(t, leapmuxv1.ContentCompression_CONTENT_COMPRESSION_ZSTD, compression)

		decompressed, err := Decompress(compressed, compression)
		require.NoError(t, err)
		assert.Equal(t, data, decompressed)
	}
}

// Empty input is no content: Compress stores no bytes under no compression,
// so a field that carries nothing never holds a frame that decodes back to
// nothing.
func TestCompressEmptyIsNoContent(t *testing.T) {
	compressed, compression := Compress(nil)
	assert.Equal(t, leapmuxv1.ContentCompression_CONTENT_COMPRESSION_NONE, compression)
	assert.Empty(t, compressed)

	decompressed, err := Decompress(compressed, compression)
	require.NoError(t, err)
	assert.Empty(t, decompressed)
}

func TestDecompressNone(t *testing.T) {
	data := []byte(`{"content":"hello"}`)
	result, err := Decompress(data, leapmuxv1.ContentCompression_CONTENT_COMPRESSION_NONE)
	require.NoError(t, err)
	assert.Equal(t, data, result)
}

func TestDecompressUnknownReturnsError(t *testing.T) {
	data := []byte(`{"content":"hello"}`)
	_, err := Decompress(data, leapmuxv1.ContentCompression_CONTENT_COMPRESSION_UNSPECIFIED)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "unsupported compression")
}

func TestDecompressUnsupportedValueReturnsError(t *testing.T) {
	data := []byte(`{"content":"hello"}`)
	_, err := Decompress(data, leapmuxv1.ContentCompression(99))
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "unsupported compression")
}

func TestCompressIfSmallerUsesOnlySmallerFrames(t *testing.T) {
	t.Parallel()
	for _, size := range []int{0, 1, 32, 1024, 4 << 20} {
		t.Run(fmt.Sprintf("%d bytes", size), func(t *testing.T) {
			t.Parallel()
			input := bytes.Repeat([]byte{0, 0xff}, (size+1)/2)[:size]
			candidate, _ := Compress(input)
			stored, encoding := CompressIfSmaller(input)
			if len(candidate) < len(input) {
				assert.Equal(t, leapmuxv1.ContentCompression_CONTENT_COMPRESSION_ZSTD, encoding)
				assert.Less(t, len(stored), len(input))
			} else {
				assert.Equal(t, leapmuxv1.ContentCompression_CONTENT_COMPRESSION_NONE, encoding)
				assert.Equal(t, input, stored)
			}
			decoded, err := DecompressExact(stored, encoding, size, 4<<20)
			require.NoError(t, err)
			assert.Equal(t, input, decoded)
		})
	}
}

func TestDecompressExactRejectsBadLengthAndTrailingData(t *testing.T) {
	t.Parallel()
	input := bytes.Repeat([]byte("content"), 256)
	compressed, zstd := Compress(input)
	for _, tc := range []struct {
		label         string
		data          []byte
		compression   leapmuxv1.ContentCompression
		size, maximum int
	}{
		{"long output", compressed, zstd, len(input) - 1, len(input)},
		{"short output", compressed, zstd, len(input) + 1, len(input) + 1},
		{"negative size", compressed, zstd, -1, len(input)},
		{"exceeds maximum", compressed, zstd, len(input), len(input) - 1},
		{"truncated frame", compressed[:len(compressed)-1], zstd, len(input), len(input)},
		{"corrupt trailer", append(bytes.Clone(compressed), 1, 2, 3), zstd, len(input), len(input)},
		{"raw mismatch", input, leapmuxv1.ContentCompression_CONTENT_COMPRESSION_NONE, len(input) - 1, len(input)},
		{"unknown", input, leapmuxv1.ContentCompression_CONTENT_COMPRESSION_UNSPECIFIED, len(input), len(input)},
	} {
		t.Run(tc.label, func(t *testing.T) {
			decoded, err := DecompressExact(tc.data, tc.compression, tc.size, tc.maximum)
			require.Error(t, err)
			assert.Nil(t, decoded)
		})
	}
}

func TestCompressIfSmallerKeepsRawBytesWhenFrameIsEqual(t *testing.T) {
	t.Parallel()
	prefix, err := hex.DecodeString("22301fb8d82978daf007b05614969f3403d0062673f5594495798d340c0a17e8")
	require.NoError(t, err)
	input := slices.Concat(prefix, bytes.Repeat([]byte{0xff}, 22))
	frame, compression := Compress(input)
	require.Equal(t, leapmuxv1.ContentCompression_CONTENT_COMPRESSION_ZSTD, compression)
	require.Len(t, frame, len(input))
	require.NotEqual(t, input, frame)
	decoded, err := Decompress(frame, compression)
	require.NoError(t, err)
	require.Equal(t, input, decoded)

	stored, encoding := CompressIfSmaller(input)
	assert.Equal(t, leapmuxv1.ContentCompression_CONTENT_COMPRESSION_NONE, encoding)
	assert.Equal(t, input, stored)
}

func TestDecompressExactChecksWindowIndependentlyOfOutputSize(t *testing.T) {
	t.Parallel()
	input := []byte("a\r\n")
	const limit = 4 * 1024
	const encoding = leapmuxv1.ContentCompression_CONTENT_COMPRESSION_ZSTD
	for _, tc := range []struct {
		name       string
		descriptor byte
		window     uint64
	}{
		{"at limit", 0x10, limit},
		{"above limit", 0x11, limit + 512},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// The frame has a separate window descriptor and one raw block.
			frame := append([]byte{0x28, 0xb5, 0x2f, 0xfd, 0, tc.descriptor, 0x19, 0, 0}, input...)
			var header zstd.Header
			require.NoError(t, header.Decode(frame))
			assert.Equal(t, tc.window, header.WindowSize)
			decoded, err := Decompress(frame, encoding)
			require.NoError(t, err)
			require.Equal(t, input, decoded)

			decoded, err = DecompressExact(frame, encoding, len(input), limit)
			if tc.window > limit {
				require.ErrorIs(t, err, zstd.ErrWindowSizeExceeded)
				assert.Nil(t, decoded)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, input, decoded)
		})
	}
}
