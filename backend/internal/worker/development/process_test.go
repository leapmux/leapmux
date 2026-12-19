package development

import (
	"bytes"
	"errors"
	"io"
	"io/fs"
	"os"
	"testing"
	"time"

	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/channel"
	"github.com/stretchr/testify/require"
)

func TestProcessFixture(t *testing.T) {
	if os.Getenv("LM_EXEC_FIXTURE") != "child" {
		return
	}
	if os.Getenv("LEAPMUX_CONTROL_SOCK") != "" {
		os.Exit(12)
	}
	if _, err := io.Copy(os.Stdout, os.Stdin); err != nil {
		os.Exit(13)
	}
	if _, err := os.Stderr.Write(bytes.Repeat([]byte{255, 0}, 90000)); err != nil {
		os.Exit(14)
	}
	os.Exit(7)
}

func TestExecuteProcess(t *testing.T) {
	t.Parallel()
	clock := testutil.NewQuartzMock(t)
	m := New(t.TempDir(), t.TempDir(), clock)
	defer m.Close()
	ctx := testutil.WallClockContext(t)
	c := channel.LocalIPCCaller(userid.MustNew("alice"))
	call := func(req *pb.ExecuteProcessRequest) *pb.ExecuteProcessResponse {
		res, err := m.ExecuteProcess(ctx, c, req, 16384)
		require.NoError(t, err)
		return res
	}
	for _, spec := range []*pb.ProcessSpec{{}, {Argv: []string{"no-such-command-xy"}}, {Argv: []string{"git"}, TimeoutMs: -1}, {Argv: []string{"git"}, Env: []string{"LEAPMUX_CONTROL_SOCK=fixture"}}} {
		_, err := m.ExecuteProcess(ctx, c, &pb.ExecuteProcessRequest{Start: spec}, 16384)
		require.Error(t, err)
	}
	exe, err := os.Executable()
	require.NoError(t, err)
	spec := &pb.ProcessSpec{Argv: []string{exe, "-test.run=^TestProcessFixture$"}, Env: []string{"LM_EXEC_FIXTURE=child"}, Stdin: true}
	id := call(&pb.ExecuteProcessRequest{Start: spec}).Id
	data := []byte{0, 255, 'a'}
	call(&pb.ExecuteProcessRequest{Id: id, Input: data, Eof: true})
	var out, diagnostics []byte
	for {
		res := call(&pb.ExecuteProcessRequest{Id: id})
		require.Empty(t, res.Failure)
		out = append(out, res.Stdout...)
		diagnostics = append(diagnostics, res.Stderr...)
		if res.ExitCode != nil {
			require.EqualValues(t, 7, *res.ExitCode)
			break
		}
	}
	require.Equal(t, data, out)
	require.Equal(t, bytes.Repeat([]byte{255, 0}, 90000), diagnostics)
	spec.TimeoutMs = 1000
	id = call(&pb.ExecuteProcessRequest{Start: spec}).Id
	// The timeout starts before this request returns.
	clock.Advance(time.Second).MustWait(ctx)
	res, err := m.ExecuteProcess(ctx, c, &pb.ExecuteProcessRequest{Id: id}, 16384)
	require.False(t, errors.Is(err, fs.ErrNotExist))
	require.NoError(t, err)
	require.True(t, res.TimedOut)
}

func TestCommandEnvironment(t *testing.T) {
	t.Setenv("LEAPMUX_CONTROL_SOCK", "sensitive")
	t.Setenv("KEEP_THIS", "ordinary")
	cmd, err := command(t.Context(), &pb.ProcessSpec{Argv: []string{"git", "version"}}, t.TempDir())
	require.NoError(t, err)
	require.Contains(t, cmd.Env, "KEEP_THIS=ordinary")
	require.NotContains(t, cmd.Env, "LEAPMUX_CONTROL_SOCK=sensitive")
}

func TestProcessLease(t *testing.T) {
	t.Parallel()
	ctx := testutil.WallClockContext(t)
	exe, err := os.Executable()
	require.NoError(t, err)
	clock := testutil.NewQuartzMock(t)
	m := New(t.TempDir(), t.TempDir(), clock)
	defer m.Close()
	caller := channel.LocalAgentCaller(userid.MustNew("alice"))
	caller.Origin = channel.CallerOriginRelay
	caller.RelayWorkerID = "sibling"
	caller.ChannelLifetime = channel.NewChannelLifetime(ctx)
	r, err := m.ExecuteProcess(ctx, caller, &pb.ExecuteProcessRequest{Start: &pb.ProcessSpec{Argv: []string{exe, "-test.run=^TestProcessFixture$"}, Env: []string{"LM_EXEC_FIXTURE=child"}, Stdin: true}}, 16384)
	require.NoError(t, err)
	other := caller
	other.RelayWorkerID = "unrelated"
	for _, req := range []*pb.ExecuteProcessRequest{{Id: r.Id, Input: []byte("x")}, {Id: r.Id}, {Id: r.Id, Cancel: true}} {
		_, err = m.ExecuteProcess(ctx, other, req, 16384)
		require.ErrorIs(t, err, fs.ErrNotExist)
	}
	clock.Advance(lease).MustWait(ctx)
	m.jobs.Wait()
	_, err = m.ExecuteProcess(ctx, caller, &pb.ExecuteProcessRequest{Id: r.Id}, 16384)
	require.ErrorIs(t, err, fs.ErrNotExist)
	require.NoError(t, ctx.Err())
}
