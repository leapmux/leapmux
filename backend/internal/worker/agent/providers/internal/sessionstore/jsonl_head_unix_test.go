//go:build unix

package sessionstore

import (
	"path/filepath"
	"testing"

	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"
)

func TestJSONLHeadRefusesFIFOWithoutWaitingForWriter(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "session.jsonl")
	require.NoError(t, unix.Mkfifo(path, 0600))
	ctx := testutil.DeadlineContext(t)
	result := make(chan error, 1)
	go func() {
		_, _, err := JSONLHead(path, JSONLProbeBytes)
		result <- err
	}()
	select {
	case err := <-result:
		require.ErrorContains(t, err, "not a regular file")
	case <-ctx.Done():
		// Release the reader if it used a blocking open.
		fd, err := unix.Open(path, unix.O_RDWR|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
		if err == nil {
			_ = unix.Close(fd)
		}
		t.Fatal("reading a header waited for a FIFO writer")
	}
}
