//go:build unix

package ohmypi

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"
)

func TestPictureDoesNotWaitForAPipeWriter(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	path := filepath.Join(dir, "pipe")
	require.NoError(t, unix.Mkfifo(path, 0o600))
	result := make(chan error, 1)
	go func() { _, err := newAskPictureLoader(dir).read("pipe"); result <- err }()
	select {
	case err := <-result:
		require.ErrorContains(t, err, "regular file")
	case <-time.After(time.Second):
		f, err := os.OpenFile(path, os.O_RDWR|unix.O_NONBLOCK, 0)
		require.NoError(t, err)
		defer func() { _ = f.Close() }()
		require.ErrorContains(t, <-result, "regular file")
		t.Fatal("the reader waited for a pipe writer")
	}
}
