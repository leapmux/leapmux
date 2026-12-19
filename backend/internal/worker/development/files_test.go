package development

import (
	"context"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
	"time"

	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/channel"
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
