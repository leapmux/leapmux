// Package msgcodec provides message content compression and decompression.
package msgcodec

import (
	"bytes"
	"fmt"
	"io"

	"github.com/klauspost/compress/zstd"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
)

// Package-level encoder/decoder, safe for concurrent use.
var (
	encoder *zstd.Encoder
	decoder *zstd.Decoder
)

func init() {
	var err error
	encoder, err = zstd.NewWriter(nil, zstd.WithEncoderLevel(zstd.SpeedDefault))
	if err != nil {
		panic(fmt.Sprintf("msgcodec: init zstd encoder: %v", err))
	}
	decoder, err = zstd.NewReader(nil)
	if err != nil {
		panic(fmt.Sprintf("msgcodec: init zstd decoder: %v", err))
	}
}

// Compress compresses the given data using zstd and returns the compressed
// bytes along with the corresponding ContentCompression enum value. Empty
// input is no content at all: it stores no bytes under no compression, so a
// field that carries nothing stays empty instead of holding a frame that
// decodes back to nothing.
func Compress(data []byte) ([]byte, leapmuxv1.ContentCompression) {
	if len(data) == 0 {
		return []byte{}, leapmuxv1.ContentCompression_CONTENT_COMPRESSION_NONE
	}
	compressed := encoder.EncodeAll(data, make([]byte, 0, len(data)/2))
	return compressed, leapmuxv1.ContentCompression_CONTENT_COMPRESSION_ZSTD
}

// CompressIfSmaller returns the original bytes if a Zstandard frame would
// take at least as much space as the original.
func CompressIfSmaller(data []byte) ([]byte, leapmuxv1.ContentCompression) {
	compressed, algorithm := Compress(data)
	if len(compressed) >= len(data) {
		return data, leapmuxv1.ContentCompression_CONTENT_COMPRESSION_NONE
	}
	return compressed, algorithm
}

// Decompress decompresses data according to the given compression algorithm.
// Returns an error for UNKNOWN or unsupported compression values.
func Decompress(data []byte, compression leapmuxv1.ContentCompression) ([]byte, error) {
	switch compression {
	case leapmuxv1.ContentCompression_CONTENT_COMPRESSION_ZSTD:
		return decoder.DecodeAll(data, nil)
	case leapmuxv1.ContentCompression_CONTENT_COMPRESSION_NONE:
		return data, nil
	default:
		return nil, fmt.Errorf("msgcodec: unsupported compression: %v", compression)
	}
}

// DecompressExact verifies the declared length and limits both the
// decompression window and the number of bytes produced.
func DecompressExact(data []byte, compression leapmuxv1.ContentCompression, size, maxSize int) ([]byte, error) {
	if size < 0 || maxSize < 0 || size > maxSize {
		return nil, fmt.Errorf("msgcodec: invalid decoded length %d for limit %d", size, maxSize)
	}
	switch compression {
	case leapmuxv1.ContentCompression_CONTENT_COMPRESSION_NONE:
		if len(data) != size {
			return nil, fmt.Errorf("msgcodec: decoded length %d does not match %d", len(data), size)
		}
		return data, nil
	case leapmuxv1.ContentCompression_CONTENT_COMPRESSION_ZSTD:
		window := uint64(max(maxSize, zstd.MinWindowSize))
		reader, err := zstd.NewReader(bytes.NewReader(data),
			zstd.WithDecoderConcurrency(1),
			zstd.WithDecoderMaxMemory(window),
			zstd.WithDecoderMaxWindow(window),
			zstd.WithDecodeBuffersBelow(0))
		if err != nil {
			return nil, fmt.Errorf("msgcodec: initialize zstd decoder: %w", err)
		}
		defer reader.Close()
		// ReadAll allocates from actual output. An additional read checks
		// for surplus bytes and forces the decoder to verify the frame end.
		decoded, err := io.ReadAll(io.LimitReader(reader, int64(size)))
		if err != nil {
			return nil, fmt.Errorf("msgcodec: decode zstd frame: %w", err)
		}
		if len(decoded) != size {
			return nil, fmt.Errorf("msgcodec: decoded length does not match %d", size)
		}
		var extra [1]byte
		switch _, err := io.ReadFull(reader, extra[:]); err {
		case io.EOF:
			return decoded, nil
		case nil:
			return nil, fmt.Errorf("msgcodec: decoded length exceeds %d", size)
		default:
			return nil, fmt.Errorf("msgcodec: verify zstd frame end: %w", err)
		}
	default:
		return nil, fmt.Errorf("msgcodec: unsupported compression: %v", compression)
	}
}
