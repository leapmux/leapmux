//go:build darwin || linux || windows

package procutil

import (
	"io"
	"os"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestDuplicateFileKeepsTheInputOpenAfterTheOriginalCloses(t *testing.T) {
	t.Parallel()
	reader, writer, err := os.Pipe()
	require.NoError(t, err)
	t.Cleanup(func() {
		_ = reader.Close()
		_ = writer.Close()
	})

	duplicate, err := DuplicateFile(reader)
	require.NoError(t, err)
	t.Cleanup(func() { _ = duplicate.Close() })
	require.NoError(t, reader.Close())

	const payload = "duplicate input"
	_, err = writer.WriteString(payload)
	require.NoError(t, err)
	data := make([]byte, len(payload))
	_, err = io.ReadFull(duplicate, data)
	require.NoError(t, err)
	require.Equal(t, payload, string(data))
}

func TestDuplicateFileRejectsAClosedFile(t *testing.T) {
	t.Parallel()
	reader, writer, err := os.Pipe()
	require.NoError(t, err)
	t.Cleanup(func() { _ = writer.Close() })
	require.NoError(t, reader.Close())

	duplicate, err := DuplicateFile(reader)
	require.Error(t, err)
	require.Nil(t, duplicate)
}
