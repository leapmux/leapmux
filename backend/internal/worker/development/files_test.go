package development

import (
	"bytes"
	"context"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"testing"
	"time"

	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/transfer"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/channel"
	"github.com/stretchr/testify/assert"

	"github.com/stretchr/testify/require"
)

func TestTransferSessions(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	clock := testutil.NewQuartzMock(t)
	dir, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	m := New(dir, dir, clock)
	defer m.Close()
	c := channel.LocalIPCCaller(userid.MustNew("alice"))
	dest := filepath.Join(dir, "out")
	start := func(c channel.Caller) string {
		r, err := m.UploadFiles(ctx, c, &pb.UploadFilesRequest{Open: &pb.TransferOptions{Path: dest, Size: 1}}, 16384)
		require.NoError(t, err)
		require.EqualValues(t, 8192, r.ChunkLimit)
		return r.Id
	}
	id := start(c)
	for _, change := range []func(*channel.Caller){
		func(c *channel.Caller) { c.UserID = userid.MustNew("bob") },
		func(c *channel.Caller) { c.SourceTabID = "second" },
		func(c *channel.Caller) { c.ControlLaunchID = "second" },
		func(c *channel.Caller) { c.RelayWorkerID = "second" },
		func(c *channel.Caller) { c.Origin = channel.CallerOriginDirect },
	} {
		other := c
		change(&other)
		_, err = m.UploadFiles(ctx, other, &pb.UploadFilesRequest{Id: id, Abort: true}, 16384)
		require.ErrorIs(t, err, fs.ErrNotExist)
	}
	_, err = m.UploadFiles(ctx, c, &pb.UploadFilesRequest{Id: id, Offset: 1}, 16384)
	require.Error(t, err)
	_, err = m.UploadFiles(ctx, c, &pb.UploadFilesRequest{Id: id, Finish: true}, 16384)
	require.ErrorIs(t, err, io.ErrUnexpectedEOF)
	require.NoFileExists(t, dest)
	id = start(c)
	clock.Advance(time.Minute).MustWait(ctx)
	_, err = m.UploadFiles(ctx, c, &pb.UploadFilesRequest{Id: id, Chunk: []byte("x")}, 16384)
	require.ErrorIs(t, err, fs.ErrNotExist)
	id = start(c)
	results := make(chan error, 2)
	for range 2 {
		go func() {
			_, e := m.UploadFiles(ctx, c, &pb.UploadFilesRequest{Id: id, Chunk: []byte("x"), Finish: true}, 16384)
			results <- e
		}()
	}
	one, two := <-results, <-results
	if one != nil {
		one, two = two, one
	}
	require.NoError(t, one)
	require.Error(t, two)
	data, err := os.ReadFile(dest)
	require.NoError(t, err)
	require.Equal(t, "x", string(data))
	lifetime, cancel := context.WithCancel(ctx)
	direct := channel.LocalAgentCaller(c.UserID)
	direct.ChannelLifetime = channel.NewChannelLifetime(lifetime)
	id = start(direct)
	other := direct
	other.ChannelLifetime = channel.NewChannelLifetime(ctx)
	_, err = m.UploadFiles(ctx, other, &pb.UploadFilesRequest{Id: id, Abort: true}, 16384)
	require.ErrorIs(t, err, fs.ErrNotExist)
	cancel()
	_, err = m.UploadFiles(ctx, direct, &pb.UploadFilesRequest{Id: id, Abort: true}, 16384)
	require.ErrorIs(t, err, fs.ErrNotExist)
}

func TestTransferDownloadCapacityBeforeCapture(t *testing.T) {
	t.Parallel()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	m := New(dir, dir, testutil.NewQuartzMock(t))
	defer m.Close()
	c := channel.LocalIPCCaller(userid.MustNew("alice"))
	for range 64 {
		_, err := m.admit(c, new(upload), func() {})
		require.NoError(t, err)
	}
	for _, dry := range []bool{false, true} {
		_, err := m.DownloadFiles(t.Context(), c, &pb.DownloadFilesRequest{
			Open: &pb.TransferOptions{Path: filepath.Join(dir, "missing"), DryRun: dry},
		}, 16384)
		require.ErrorIs(t, err, ErrRefused)
	}
}

func TestTransferMetadataBudget(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	m := New(dir, dir, testutil.NewQuartzMock(t))
	defer m.Close()
	c := channel.LocalIPCCaller(userid.MustNew("alice"))
	opts := &pb.TransferOptions{Path: filepath.Join(dir, strings.Repeat("x", 16384))}
	_, err := m.UploadFiles(t.Context(), c, &pb.UploadFilesRequest{Open: opts}, 16384)
	require.ErrorContains(t, err, "metadata")
	require.Empty(t, m.sessions)
	_, err = m.DownloadFiles(t.Context(), c, &pb.DownloadFilesRequest{Open: opts}, 16384)
	require.ErrorContains(t, err, "metadata")
	require.Empty(t, m.sessions)
}

func TestTransferRetirementCancelsStaging(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"abort", "expiry", "shutdown"} {
		t.Run(mode, func(t *testing.T) {
			ctx := t.Context()
			clock := testutil.NewQuartzMock(t)
			dir, err := filepath.EvalSymlinks(t.TempDir())
			require.NoError(t, err)
			m := New(dir, dir, clock)
			defer m.Close()
			c := channel.LocalIPCCaller(userid.MustNew("alice"))
			dest := filepath.Join(dir, "out")
			res, err := m.UploadFiles(ctx, c, &pb.UploadFilesRequest{
				Open: &pb.TransferOptions{Path: dest, Size: 1},
			}, 16384)
			require.NoError(t, err)
			s := m.sessions[res.Id]
			retiring := signalTransferCleanup(s)
			u := s.value.(*upload)
			staged := u.file.Name()
			publishing := make(chan context.Context)
			proceed := make(chan struct{})
			publish := func(ctx context.Context, opts *pb.TransferOptions, data io.Reader) (int64, error) {
				wait := transferTestReader(func([]byte) (int, error) {
					publishing <- ctx
					<-proceed
					return 0, io.EOF
				})
				return transfer.Publish(ctx, opts, io.MultiReader(wait, data))
			}
			finished := make(chan error, 1)
			go func() {
				_, err := m.uploadFiles(ctx, c, &pb.UploadFilesRequest{Id: res.Id, Chunk: []byte("x"), Finish: true}, 16384, publish)
				finished <- err
			}()
			publicationContext := <-publishing
			retired := make(chan struct{})
			go func() {
				defer close(retired)
				switch mode {
				case "abort":
					_, err := m.UploadFiles(ctx, c, &pb.UploadFilesRequest{Id: res.Id, Abort: true}, 16384)
					assert.NoError(t, err)
				case "expiry":
					clock.Advance(lease).MustWait(ctx)
				case "shutdown":
					m.Close()
				}
			}()
			<-retiring
			select {
			case <-publicationContext.Done():
			case <-time.After(time.Second):
			}
			close(proceed)
			err = <-finished
			<-retired
			require.ErrorIs(t, err, context.Canceled)
			require.NoFileExists(t, dest)
			require.NoFileExists(t, staged)
			privateSiblings, err := filepath.Glob(filepath.Join(dir, ".leapmux-*"))
			require.NoError(t, err)
			require.Empty(t, privateSiblings)
		})
	}
}

type transferTestReader func([]byte) (int, error)

func (f transferTestReader) Read(p []byte) (int, error) { return f(p) }

func TestTransferDownloadRetirementWaitsForRead(t *testing.T) {
	t.Parallel()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	m := New(dir, dir, testutil.NewQuartzMock(t))
	defer m.Close()
	ctx := testutil.WallClockContext(t)
	lifetime, disconnect := context.WithCancel(ctx)
	defer disconnect()
	c := channel.LocalAgentCaller(userid.MustNew("alice"))
	c.ChannelLifetime = channel.NewChannelLifetime(lifetime)
	path := filepath.Join(dir, "file")
	require.NoError(t, os.WriteFile(path, []byte("data"), 0600))
	for range 63 {
		_, err := m.admit(channel.LocalIPCCaller(c.UserID), new(upload), func() {})
		require.NoError(t, err)
	}
	res, err := m.DownloadFiles(t.Context(), c, &pb.DownloadFilesRequest{Open: &pb.TransferOptions{Path: path}}, 16384)
	require.NoError(t, err)
	s := m.sessions[res.Id]
	retiring := signalTransferCleanup(s)
	d := s.value.(*download)
	staged := d.source.File.Name()
	d.mu.Lock()
	locked := true
	defer func() {
		if locked {
			d.mu.Unlock()
		}
	}()
	disconnect()
	<-retiring
	_, err = m.DownloadFiles(ctx, c, &pb.DownloadFilesRequest{Id: res.Id}, 16384)
	assert.ErrorIs(t, err, fs.ErrNotExist)
	other := channel.LocalIPCCaller(c.UserID)
	_, err = m.DownloadFiles(ctx, other, &pb.DownloadFilesRequest{Open: &pb.TransferOptions{Path: path}}, 16384)
	assert.ErrorIs(t, err, ErrRefused, "retiring transfer must still use a capacity slot")
	closing := make(chan struct{})
	go func() {
		m.Close()
		close(closing)
	}()
	<-m.ctx.Done()
	select {
	case <-closing:
		t.Error("shutdown completed while a retiring transfer still held staging")
	case <-time.After(100 * time.Millisecond):
	}
	_, statErr := d.source.File.Stat()
	assert.NoError(t, statErr, "the active read still owns its open file")
	locked = false
	d.mu.Unlock()
	select {
	case <-closing:
	case <-ctx.Done():
		t.Fatal("shutdown did not finish after the read released staging")
	}
	require.NoFileExists(t, staged)
}

func signalTransferCleanup(s *session) <-chan struct{} {
	retiring := make(chan struct{})
	cleanup := s.cleanup
	s.cleanup = func() {
		close(retiring)
		cleanup()
	}
	return retiring
}

func TestTransferSessionRoundTrip(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		data []byte
	}{
		{"empty", nil},
		{"multiple chunks", bytes.Repeat([]byte{0, 255, 'x'}, 6001)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir, err := filepath.EvalSymlinks(t.TempDir())
			require.NoError(t, err)
			m := New(dir, dir, testutil.NewQuartzMock(t))
			defer m.Close()
			c := channel.LocalIPCCaller(userid.MustNew("alice"))
			path := filepath.Join(dir, "file")
			up, err := m.UploadFiles(t.Context(), c, &pb.UploadFilesRequest{
				Open: &pb.TransferOptions{Path: path, Size: int64(len(tc.data))},
			}, 16384)
			require.NoError(t, err)
			uploadStage := m.sessions[up.Id].value.(*upload).file.Name()
			for offset := 0; ; {
				end := min(len(tc.data), offset+int(up.ChunkLimit))
				finish := end == len(tc.data)
				_, err := m.UploadFiles(t.Context(), c, &pb.UploadFilesRequest{
					Id: up.Id, Offset: int64(offset), Chunk: tc.data[offset:end], Finish: finish,
				}, 16384)
				require.NoError(t, err)
				if finish {
					break
				}
				require.NoFileExists(t, path)
				offset = end
			}
			require.NoFileExists(t, uploadStage)
			onDisk, err := os.ReadFile(path)
			require.NoError(t, err)
			require.True(t, bytes.Equal(tc.data, onDisk))
			down, err := m.DownloadFiles(t.Context(), c, &pb.DownloadFilesRequest{
				Open: &pb.TransferOptions{Path: path},
			}, 16384)
			require.NoError(t, err)
			require.EqualValues(t, len(tc.data), down.Size)
			downloadStage := m.sessions[down.Id].value.(*download).source.File.Name()
			var result []byte
			for {
				res, err := m.DownloadFiles(t.Context(), c, &pb.DownloadFilesRequest{
					Id: down.Id, Offset: int64(len(result)),
				}, 16384)
				require.NoError(t, err)
				require.LessOrEqual(t, len(res.Chunk), 8192)
				result = append(result, res.Chunk...)
				if res.Eof {
					break
				}
				require.NotEmpty(t, res.Chunk)
			}
			require.True(t, bytes.Equal(tc.data, result))
			require.NoFileExists(t, downloadStage)
		})
	}
}

func TestTransferSessionCleanupOnChannelLossAndShutdown(t *testing.T) {
	t.Parallel()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	source := filepath.Join(dir, "source")
	require.NoError(t, os.WriteFile(source, []byte("content"), 0600))
	ctx := testutil.WallClockContext(t)
	m := New(dir, dir, testutil.NewQuartzMock(t))
	defer m.Close()
	for _, action := range []string{"channel loss", "shutdown"} {
		t.Run(action, func(t *testing.T) {
			channelCtx, cancel := context.WithCancel(ctx)
			defer cancel()
			direct := channel.LocalAgentCaller(userid.MustNew("alice"))
			direct.ChannelLifetime = channel.NewChannelLifetime(channelCtx)
			dest := filepath.Join(dir, "dest")
			up, err := m.UploadFiles(ctx, direct, &pb.UploadFilesRequest{
				Open: &pb.TransferOptions{Path: dest, Size: 8193},
			}, 16384)
			require.NoError(t, err)
			_, err = m.UploadFiles(ctx, direct, &pb.UploadFilesRequest{Id: up.Id, Chunk: bytes.Repeat([]byte("p"), int(up.ChunkLimit))}, 16384)
			require.NoError(t, err)
			down, err := m.DownloadFiles(ctx, direct, &pb.DownloadFilesRequest{
				Open: &pb.TransferOptions{Path: source},
			}, 16384)
			require.NoError(t, err)
			upSession, downSession := m.sessions[up.Id], m.sessions[down.Id]
			uploadStage := upSession.value.(*upload).file.Name()
			downloadStage := downSession.value.(*download).source.File.Name()
			upClean := observeTransferCleanup(upSession)
			downClean := observeTransferCleanup(downSession)
			if action == "channel loss" {
				cancel()
			} else {
				m.Close()
			}
			for _, cleaned := range []<-chan struct{}{upClean, downClean} {
				select {
				case <-cleaned:
				case <-ctx.Done():
					t.Fatal("transfer cleanup did not finish")
				}
			}
			require.NoFileExists(t, uploadStage)
			require.NoFileExists(t, downloadStage)
			require.NoFileExists(t, dest)
		})
	}
}

func observeTransferCleanup(s *session) <-chan struct{} {
	cleaned := make(chan struct{})
	cleanup := s.cleanup
	s.cleanup = func() {
		defer close(cleaned)
		cleanup()
	}
	return cleaned
}

func TestTransferOutOfOrderDuplicateGapAndBounds(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	m := New(dir, dir, testutil.NewQuartzMock(t))
	defer m.Close()
	c := channel.LocalIPCCaller(userid.MustNew("alice"))

	const budget = 16384 // chunkLimit = 8192

	t.Run("out of order upload and download", func(t *testing.T) {
		payload := make([]byte, 3*8192+1)
		for i := range payload {
			payload[i] = byte((i*31 + 7) % 251)
		}
		dest := filepath.Join(dir, "ooo.bin")
		up, err := m.UploadFiles(ctx, c, &pb.UploadFilesRequest{
			Open: &pb.TransferOptions{Path: dest, Size: int64(len(payload))},
		}, budget)
		require.NoError(t, err)
		require.EqualValues(t, 8192, up.ChunkLimit)

		// Send chunk 2, then chunk 0, then chunk 1 out of order; verify unaligned/duplicate/wrong-size rejections.
		_, err = m.UploadFiles(ctx, c, &pb.UploadFilesRequest{Id: up.Id, Offset: 1, Chunk: payload[1:8193]}, budget)
		require.Error(t, err, "unaligned offset must be rejected")
		_, err = m.UploadFiles(ctx, c, &pb.UploadFilesRequest{Id: up.Id, Offset: 0, Chunk: payload[:100]}, budget)
		require.Error(t, err, "short non-final chunk must be rejected")
		_, err = m.UploadFiles(ctx, c, &pb.UploadFilesRequest{Id: up.Id, Offset: int64(len(payload)), Chunk: []byte{1}}, budget)
		require.Error(t, err, "offset past end must be rejected")

		for _, idx := range []int{2, 0, 1} {
			off := idx * 8192
			_, err = m.UploadFiles(ctx, c, &pb.UploadFilesRequest{
				Id: up.Id, Offset: int64(off), Chunk: payload[off : off+8192],
			}, budget)
			require.NoError(t, err)
		}
		// Duplicate chunk must be rejected.
		_, err = m.UploadFiles(ctx, c, &pb.UploadFilesRequest{
			Id: up.Id, Offset: 8192, Chunk: payload[8192 : 2*8192],
		}, budget)
		require.ErrorContains(t, err, "duplicate")
		require.NoFileExists(t, dest)

		// Final chunk (1 byte) with Finish publishes atomically.
		_, err = m.UploadFiles(ctx, c, &pb.UploadFilesRequest{
			Id: up.Id, Offset: 3 * 8192, Chunk: payload[3*8192:], Finish: true,
		}, budget)
		require.NoError(t, err)
		got, err := os.ReadFile(dest)
		require.NoError(t, err)
		require.Equal(t, payload, got)

		// Download out of order: request the final chunk (Eof=true) FIRST; session must stay alive until all chunks are served.
		down, err := m.DownloadFiles(ctx, c, &pb.DownloadFilesRequest{
			Open: &pb.TransferOptions{Path: dest},
		}, budget)
		require.NoError(t, err)
		require.EqualValues(t, 8192, down.ChunkLimit)
		require.EqualValues(t, len(payload), down.Size)

		// Unaligned and out-of-bounds offsets must fail without retiring the session.
		_, err = m.DownloadFiles(ctx, c, &pb.DownloadFilesRequest{Id: down.Id, Offset: 13}, budget)
		require.Error(t, err)
		_, err = m.DownloadFiles(ctx, c, &pb.DownloadFilesRequest{Id: down.Id, Offset: int64(len(payload))}, budget)
		require.Error(t, err)

		reassembled := make([]byte, len(payload))
		for _, idx := range []int{3, 1, 2, 0} {
			off := int64(idx * 8192)
			res, err := m.DownloadFiles(ctx, c, &pb.DownloadFilesRequest{Id: down.Id, Offset: off}, budget)
			require.NoError(t, err, "chunk %d", idx)
			require.Equal(t, idx == 3, res.Eof)
			copy(reassembled[off:], res.Chunk)
			if idx == 3 {
				// Duplicate read of an already-served chunk must fail while session is still open.
				_, dupErr := m.DownloadFiles(ctx, c, &pb.DownloadFilesRequest{Id: down.Id, Offset: off}, budget)
				require.ErrorContains(t, dupErr, "duplicate")
			}
		}
		require.Equal(t, payload, reassembled)
		// Session is retired once every chunk has been served.
		_, err = m.DownloadFiles(ctx, c, &pb.DownloadFilesRequest{Id: down.Id, Offset: 0}, budget)
		require.ErrorIs(t, err, fs.ErrNotExist)
	})

	t.Run("gap before finish refuses publication", func(t *testing.T) {
		dest := filepath.Join(dir, "gap.bin")
		up, err := m.UploadFiles(ctx, c, &pb.UploadFilesRequest{
			Open: &pb.TransferOptions{Path: dest, Size: 2*8192 + 5},
		}, budget)
		require.NoError(t, err)
		// Upload chunk 0, skip chunk 1, send chunk 2 with Finish: true.
		_, err = m.UploadFiles(ctx, c, &pb.UploadFilesRequest{
			Id: up.Id, Offset: 0, Chunk: bytes.Repeat([]byte("a"), 8192),
		}, budget)
		require.NoError(t, err)
		_, err = m.UploadFiles(ctx, c, &pb.UploadFilesRequest{
			Id: up.Id, Offset: 2 * 8192, Chunk: []byte("12345"), Finish: true,
		}, budget)
		require.ErrorIs(t, err, io.ErrUnexpectedEOF)
		require.NoFileExists(t, dest)
	})

	t.Run("exact one chunk and one chunk plus one byte", func(t *testing.T) {
		for _, size := range []int{0, 8192, 8193} {
			data := bytes.Repeat([]byte{'k'}, size)
			dest := filepath.Join(dir, filepath.Base(t.Name())+string(rune('a'+size%26)))
			up, err := m.UploadFiles(ctx, c, &pb.UploadFilesRequest{
				Open: &pb.TransferOptions{Path: dest, Size: int64(size)},
			}, budget)
			require.NoError(t, err)
			if size <= 8192 {
				_, err = m.UploadFiles(ctx, c, &pb.UploadFilesRequest{
					Id: up.Id, Offset: 0, Chunk: data, Finish: true,
				}, budget)
				require.NoError(t, err)
			} else {
				_, err = m.UploadFiles(ctx, c, &pb.UploadFilesRequest{
					Id: up.Id, Offset: 0, Chunk: data[:8192],
				}, budget)
				require.NoError(t, err)
				_, err = m.UploadFiles(ctx, c, &pb.UploadFilesRequest{
					Id: up.Id, Offset: 8192, Chunk: data[8192:], Finish: true,
				}, budget)
				require.NoError(t, err)
			}
			got, err := os.ReadFile(dest)
			require.NoError(t, err)
			require.Equal(t, data, got)
		}
	})
}
