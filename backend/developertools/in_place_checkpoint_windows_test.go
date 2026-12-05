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

func TestWindowsCheckpointKeepsTheReviewedWriteOffsets(t *testing.T) {
	const sector = 4096
	original := bytes.Repeat([]byte{'o'}, 4*sector)
	desired := bytes.Repeat([]byte{'n'}, len(original))
	file, err := os.Create(filepath.Join(t.TempDir(), "command"))
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, file.Close()) })
	_, err = file.Write(original)
	require.NoError(t, err)

	current := &pb.SetupWindowsWriteCheckpoint{FileSize: int64(len(original)), DataOffset: sector}
	next := &pb.SetupWindowsWriteCheckpoint{FileSize: current.FileSize, DataOffset: 3*sector + 1, WriteQuantum: sector}
	var writes []int64
	var checks int
	err = writeInPlaceCheckpoint(t.Context(), file, bytes.NewReader(desired), current, next, func(size int64) error {
		checks++
		assert.Equal(t, current.FileSize, size)
		return nil
	}, func(end int64) { writes = append(writes, end) })
	require.NoError(t, err)
	assert.Equal(t, []int64{2 * sector, 3 * sector, 3*sector + 1}, writes)
	assert.Equal(t, 2*len(writes), checks)
	expected := bytes.Clone(original)
	copy(expected[current.DataOffset:next.DataOffset], desired[current.DataOffset:next.DataOffset])
	actual := make([]byte, len(original))
	_, err = file.ReadAt(actual, 0)
	require.NoError(t, err)
	assert.Equal(t, expected, actual)
}
