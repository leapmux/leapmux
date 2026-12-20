//go:build !windows

package transfer

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"
)

func TestTransferChangedToFIFO(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	root, err := os.OpenRoot(dir)
	require.NoError(t, err)
	defer func() { _ = root.Close() }()
	path := filepath.Join(dir, "input")
	require.NoError(t, os.WriteFile(path, nil, 0600))
	original, err := os.Lstat(path)
	require.NoError(t, err)
	require.NoError(t, os.Remove(path))
	require.NoError(t, unix.Mkfifo(path, 0600))
	result := make(chan error, 1)
	go func() { result <- copyRegular(root, "input", original, io.Discard) }()
	select {
	case err := <-result:
		require.ErrorContains(t, err, "changed")
	case <-time.After(2 * time.Second):
		f, err := os.OpenFile(path, os.O_RDWR, 0)
		require.NoError(t, err)
		_ = f.Close()
		require.Error(t, <-result)
		t.Fatal("capture waited for a FIFO writer")
	}
}

func TestTransferSpool(t *testing.T) {
	t.Parallel()
	s, err := Prepare(t.Context(), &pb.TransferOptions{Path: "-"}, strings.NewReader("private"))
	require.NoError(t, err)
	defer func() { _ = s.Close() }()
	require.NoFileExists(t, s.File.Name())
	data, err := io.ReadAll(s.File)
	require.NoError(t, err)
	require.Equal(t, "private", string(data))
}
