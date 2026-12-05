// Package artifact validates and encodes immutable Worker artifact snapshots.
package artifact

import (
	"crypto/sha256"
	"fmt"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/msgcodec"
)

// Snapshot holds the stored representation and original source identity.
type Snapshot struct {
	Source           []byte
	Compression      leapmuxv1.ContentCompression
	UncompressedSize int
	SHA256           [sha256.Size]byte
}

// EncodeSnapshot stores compressed bytes only when the frame saves space.
func EncodeSnapshot(source []byte) (Snapshot, error) {
	if err := validateSourceBytes(source); err != nil {
		return Snapshot{}, err
	}
	stored, compression := msgcodec.CompressIfSmaller(source)
	return Snapshot{
		Source:           stored,
		Compression:      compression,
		UncompressedSize: len(source),
		SHA256:           sha256.Sum256(source),
	}, nil
}

// DecodeSnapshot checks the original source identity before serving any bytes.
func DecodeSnapshot(snapshot Snapshot) ([]byte, error) {
	if snapshot.UncompressedSize == 0 || len(snapshot.Source) == 0 || len(snapshot.Source) > contracts.MaxArtifactSourceBytes {
		return nil, fmt.Errorf("artifact snapshot has an invalid stored or decoded length")
	}
	if snapshot.Compression == leapmuxv1.ContentCompression_CONTENT_COMPRESSION_ZSTD && len(snapshot.Source) >= snapshot.UncompressedSize {
		return nil, fmt.Errorf("artifact snapshot has an invalid compressed length")
	}
	source, err := msgcodec.DecompressExact(snapshot.Source, snapshot.Compression, snapshot.UncompressedSize, contracts.MaxArtifactSourceBytes)
	if err != nil {
		return nil, fmt.Errorf("decode artifact snapshot: %w", err)
	}
	if sha256.Sum256(source) != snapshot.SHA256 {
		return nil, fmt.Errorf("artifact snapshot digest does not match")
	}
	return source, nil
}
