package developertools

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"testing"

	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestWindowsCheckpointReadsTheSourceBeforeWritingLiveBytes(t *testing.T) {
	const copyBuffer = 32 << 10
	original := bytes.Repeat([]byte{'o'}, 2*copyBuffer)
	file, err := os.Create(filepath.Join(t.TempDir(), "profile"))
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, file.Close()) })
	_, err = file.Write(original)
	require.NoError(t, err)
	current := &pb.SetupWindowsWriteCheckpoint{FileSize: int64(len(original))}
	next := &pb.SetupWindowsWriteCheckpoint{DataOffset: int64(len(original)), FileSize: int64(len(original))}
	shortSource := bytes.NewReader(bytes.Repeat([]byte{'n'}, copyBuffer))

	require.ErrorIs(t, writeInPlaceCheckpoint(t.Context(), file, shortSource, current, next, func(int64) error { return nil }, nil), io.ErrUnexpectedEOF)

	live := make([]byte, len(original))
	_, err = file.ReadAt(live, 0)
	require.NoError(t, err)
	require.True(t, bytes.Equal(original, live), "reading only the first half of an intended write must not modify that half of the live file")
}
