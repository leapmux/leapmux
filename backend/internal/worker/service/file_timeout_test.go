//go:build unix

package service

import (
	"net"
	"os"
	"path/filepath"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/util/testutil"
)

// TestReadDirNWithTimeout_OpenHang verifies the timeout fires and the call
// returns promptly even when os.Open blocks indefinitely (e.g. a FIFO with
// no writer, approximating a macOS TCC-protected directory that never
// returns).
func TestReadDirNWithTimeout_OpenHang(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	fifo := filepath.Join(dir, "stuck")
	require.NoError(t, syscall.Mkfifo(fifo, 0o644))

	t.Cleanup(func() {
		// Unblock the goroutine still stuck in os.Open so it can exit
		// before the test process tears down.
		go func() {
			f, _ := os.OpenFile(fifo, os.O_WRONLY, 0)
			if f != nil {
				_ = f.Close()
			}
		}()
	})

	// The timeout FIRING is proven by the error, not by elapsed time -- a call
	// that blocked forever on the fifo would never return one. So the remaining
	// risk is a hang, guarded by a completion timeout two orders of magnitude
	// above the 50ms budget under test rather than a 500ms bound sitting one
	// order above it.
	type dirResult struct {
		entries []os.DirEntry
		err     error
	}
	done := make(chan dirResult, 1)
	go func() {
		entries, err := readDirNWithTimeout(fifo, 10, 50*time.Millisecond, openDirFile)
		done <- dirResult{entries, err}
	}()
	select {
	case got := <-done:
		require.Error(t, got.err)
		require.Nil(t, got.entries)
		assert.Contains(t, got.err.Error(), "timed out")
	case <-time.After(30 * time.Second):
		t.Fatal("readDirNWithTimeout blocked past its timeout instead of returning")
	}
}

// The merge of single-child directories is optional, so a directory that the
// merge cannot read stays in the listing under its own name.
func TestListDirectory_KeepsADirectoryThatTheMergeCannotRead(t *testing.T) {
	t.Parallel()
	if os.Geteuid() == 0 {
		t.Skip("root ignores the directory permissions")
	}
	dir := t.TempDir()
	locked := filepath.Join(dir, "locked")
	require.NoError(t, os.MkdirAll(filepath.Join(locked, "only-child"), 0o755))
	require.NoError(t, os.Chmod(locked, 0))
	t.Cleanup(func() { assert.NoError(t, os.Chmod(locked, 0o755)) })

	entries, truncated, total, err := listDirectory(dir, dir, 5, 0, false)
	require.NoError(t, err)
	assert.False(t, truncated)
	assert.Equal(t, 1, total)
	require.Len(t, entries, 1)
	assert.Equal(t, "locked", entries[0].GetName())
	assert.Equal(t, locked, entries[0].GetPath())
	assert.True(t, entries[0].GetIsDir())
}

func TestReadFilePreviewFIFO(t *testing.T) {
	t.Parallel()
	testPreviewSpecialFile(t, func(t *testing.T, path string) func() {
		require.NoError(t, syscall.Mkfifo(path, 0o600))
		return func() { require.NoError(t, os.Remove(path)) }
	})
}

func TestReadFilePreviewSocket(t *testing.T) {
	t.Parallel()
	testPreviewSpecialFile(t, func(t *testing.T, path string) func() {
		socket, err := net.Listen("unix", path)
		require.NoError(t, err)
		return func() { require.NoError(t, socket.Close()) }
	})
}

func testPreviewSpecialFile(t *testing.T, create func(*testing.T, string) func()) {
	t.Helper()
	for _, kind := range []string{"whole", "prefix", "range", "stat"} {
		t.Run(kind, func(t *testing.T) {
			t.Parallel()
			_, d, w := setupTestService(t)
			path := filepath.Join(testutil.ShortTempDir(t, "preview"), "file")
			remove := sync.OnceFunc(create(t, path))
			t.Cleanup(remove)
			run := func(w *testResponseWriter) {
				if kind == "stat" {
					dispatch(d, leapmuxv1connect.WorkerFileServiceStatFileProcedure, &leapmuxv1.StatFileRequest{Path: path, RequireRegularFile: true}, w)
					return
				}
				request := &leapmuxv1.ReadFileRequest{Path: path, IncludePreviewDigest: kind != "range", RequireRegularFile: kind == "range", Limit: 1}
				if kind == "prefix" {
					request.PreviewPrefixBytes = 1
				}
				dispatch(d, leapmuxv1connect.WorkerFileServiceReadFileProcedure, request, w)
			}
			done := make(chan struct{})
			go func() { defer close(done); run(w) }()
			select {
			case <-done:
			case <-testutil.DeadlineContext(t).Done():
				info, err := os.Lstat(path)
				require.NoError(t, err)
				if info.Mode()&os.ModeNamedPipe != 0 {
					// A late open still needs a writer until dispatch finishes.
					f, err := os.OpenFile(path, os.O_RDWR|syscall.O_NONBLOCK, 0)
					require.NoError(t, err)
					defer func() { assert.NoError(t, f.Close()) }()
					select {
					case <-done:
					case <-testutil.DeadlineContext(t).Done():
						t.Fatal("preview did not finish after opening the FIFO writer")
					}
				}
				t.Fatal("preview did not reject the special file in time")
			}
			remove()
			require.Empty(t, w.responses)
			require.Len(t, w.errors, 1)
			assert.Equal(t, codeInvalidArgument, w.errors[0].code)
			require.NoError(t, os.WriteFile(path, []byte("a"), 0o600))
			recovered := newTestWriter()
			run(recovered)
			require.Len(t, recovered.responses, 1)
		})
	}
}
