package cmd

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/quartz"
	"github.com/leapmux/leapmux/channelwire"
	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	rpc "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/channel"
	"github.com/leapmux/leapmux/internal/worker/controlenv"
	"github.com/leapmux/leapmux/internal/worker/controlipc"
	"github.com/leapmux/leapmux/internal/worker/development"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"
)

type fileTransferIPC struct{ manager *development.Manager }

func (d fileTransferIPC) DispatchWith(ctx context.Context, c channel.Caller, req *pb.InnerRpcRequest, w channel.ResponseWriter) {
	var response proto.Message
	var err error
	switch req.Method {
	case rpc.WorkerDevelopmentServiceUploadFilesProcedure:
		var input pb.UploadFilesRequest
		if err = proto.Unmarshal(req.Payload, &input); err == nil {
			response, err = d.manager.UploadFiles(ctx, c, &input, 16384)
		}
	case rpc.WorkerDevelopmentServiceDownloadFilesProcedure:
		var input pb.DownloadFilesRequest
		if err = proto.Unmarshal(req.Payload, &input); err == nil {
			response, err = d.manager.DownloadFiles(ctx, c, &input, 16384)
		}
	default:
		_ = w.SendError(int32(codes.Unimplemented), "unexpected method")
		return
	}
	if err != nil {
		code := codes.InvalidArgument
		if errors.Is(err, fs.ErrExist) {
			code = codes.FailedPrecondition
		}
		_ = w.SendError(int32(code), err.Error())
		return
	}
	data, err := proto.Marshal(response)
	if err != nil {
		_ = w.SendError(int32(codes.Internal), err.Error())
		return
	}
	_ = w.SendResponse(channelwire.NewPayloadResponse(data))
}

func TestFileTransferDryRunConflict(t *testing.T) {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	source, destination := filepath.Join(dir, "source"), filepath.Join(dir, "already exists")
	require.NoError(t, os.WriteFile(source, []byte("data"), 0600))
	require.NoError(t, os.WriteFile(destination, []byte("keep"), 0600))
	m := development.New(dir, dir, quartz.NewReal())
	defer m.Close()
	startSpawnIPC(t, &recordingHub{workers: workerRows("worker-A")}, fileTransferIPC{m})
	t.Setenv(controlenv.WorkerIDVariable, "worker-A")
	t.Run("stdout", func(t *testing.T) {
		result := runControl(t, "file", "get", "--worker", "worker-A", "--dry-run", source, "-")
		require.Equal(t, 0, result.Code, result.Stderr)
		require.Equal(t, float64(4), result.envelope(t).Data["bytes"])
	})
	for _, direction := range []string{"put", "get"} {
		t.Run(direction, func(t *testing.T) {
			out := runControl(t, "file", direction, "--worker", "worker-A", "--dry-run", source, destination)
			require.Equal(t, cli.ExitRefused, out.Code, "%s\n%s", out.Stdout, out.Stderr)
			require.Equal(t, cli.CodeConflict, out.Failure(t).Code)
			results := out.Events(t)
			require.Len(t, results, 1, out.Stdout)
			receipt := results[0]
			require.Equal(t, "worker-A", receipt["worker"])
			require.Equal(t, source, receipt["source"])
			require.Equal(t, destination, receipt["destination"])
			require.Equal(t, float64(4), receipt["bytes"])
			require.Equal(t, float64(1), receipt["files"])
			require.Equal(t, true, receipt["dry_run"])
			require.Contains(t, receipt["conflict"], destination)
			ndjson := runControlText(t, "file", direction, "--worker", "worker-A", "--dry-run", "--format", "ndjson", source, destination)
			require.Equal(t, cli.ExitRefused, ndjson.Code, "%s\n%s", ndjson.Stdout, ndjson.Stderr)
			lines := ndjson.lines()
			require.Len(t, lines, 2, ndjson.Stdout)
			var preflight, failure map[string]any
			require.NoError(t, json.Unmarshal([]byte(lines[0]), &preflight))
			require.Equal(t, receipt, preflight)
			require.NoError(t, json.Unmarshal([]byte(lines[1]), &failure))
			require.Equal(t, "error", failure["kind"], ndjson.Stdout)
			require.Equal(t, string(cli.CodeConflict), failure["code"])
			content, err := os.ReadFile(destination)
			require.NoError(t, err)
			require.Equal(t, "keep", string(content))
		})
	}
}

func TestFileTransferUploadFinishChannelClose(t *testing.T) {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	path := filepath.Join(dir, "upload")
	require.NoError(t, os.WriteFile(path, []byte("data"), 0600))
	var h *hubChannelHarness
	disp := funcDispatcher(func(_ context.Context, _ channel.Caller, req *pb.InnerRpcRequest, w channel.ResponseWriter) {
		var upload pb.UploadFilesRequest
		if err := proto.Unmarshal(req.GetPayload(), &upload); err != nil {
			_ = w.SendError(int32(codes.InvalidArgument), err.Error())
			return
		}
		switch {
		case upload.GetOpen() != nil:
			writeProtoResponse(w, &pb.UploadFilesResponse{Id: "upload", ChunkLimit: 8192})
		case upload.GetFinish():
			if err := h.notifyLatestChannelClosed(); err != nil {
				t.Error(err)
			}
		}
	})
	h = startHubChannelHarness(t, &recordingHub{workers: workerRows("worker-A")}, disp)
	out := runControl(t, "file", "put", "--worker", "worker-A", "--hub", h.url, path, "/destination")
	require.Equal(t, cli.ExitUnavailable, out.Code, out.Stderr)
	failure := out.Failure(t)
	require.Equal(t, cli.CodeUnavailable, failure.Code)
	require.Contains(t, failure.Message, "upload outcome unknown, inspect the destination before retrying")
}

func TestFileTransferLostFinish(t *testing.T) {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	path := filepath.Join(dir, "input")
	require.NoError(t, os.WriteFile(path, []byte("data"), 0600))
	disp := funcDispatcher(func(_ context.Context, _ channel.Caller, req *pb.InnerRpcRequest, w channel.ResponseWriter) {
		var upload pb.UploadFilesRequest
		if err := proto.Unmarshal(req.Payload, &upload); err != nil {
			t.Error(err)
			return
		}
		if upload.Finish {
			_ = w.SendError(int32(codes.DeadlineExceeded), "lost acknowledgement")
			return
		}
		writeProtoResponse(w, &pb.UploadFilesResponse{Id: "upload", ChunkLimit: 1024})
	})
	startSpawnIPC(t, &recordingHub{workers: workerRows("worker-A")}, disp)
	t.Setenv(controlenv.WorkerIDVariable, "worker-A")
	out := runControl(t, "file", "put", "--worker", "worker-A", path, "/destination")
	require.Contains(t, out.Failure(t).Message, "upload outcome unknown")
}

func TestFileTransferOverwriteHelp(t *testing.T) {
	for _, verb := range []string{"put", "get"} {
		out := runControlText(t, "file", verb, "--help")
		require.Contains(t, out.Stdout, "final check")
		require.Contains(t, out.Stdout, "never follows")
	}
}

func TestFileTransferRelayedFinishDeadline(t *testing.T) {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	source, dest := filepath.Join(dir, "source"), filepath.Join(dir, "dest")
	require.NoError(t, os.WriteFile(source, []byte("published"), 0600))
	m := development.New(dir, dir, quartz.NewReal())
	defer m.Close()
	startSpawnIPC(t, &recordingHub{workers: workerRows("worker-A", verifyWorkerB)}, fileTransferIPC{m}, func(r *controlipc.Router) {
		r.CrossWorker = &terminalPSCrossWorker{call: func(ctx context.Context, _ string, _ userid.UserID, req *pb.InnerRpcRequest) ([]byte, error) {
			var upload pb.UploadFilesRequest
			if err := proto.Unmarshal(req.Payload, &upload); err != nil {
				return nil, err
			}
			if upload.Abort {
				return nil, nil
			}
			result, err := m.UploadFiles(ctx, verifyFixtureCaller(), &upload, 16384)
			if err != nil {
				return nil, err
			}
			if upload.Finish {
				return nil, fmt.Errorf("rpc timeout: %w", context.DeadlineExceeded)
			}
			return proto.Marshal(result)
		}}
	})
	t.Setenv(controlenv.WorkerIDVariable, verifyTestSource)
	result := runControl(t, "file", "put", "--worker", "id:"+verifyWorkerB, source, dest)
	data, err := os.ReadFile(dest)
	require.NoError(t, err)
	require.Equal(t, "published", string(data))
	require.Equal(t, cli.CodeUnavailable, result.Failure(t).Code)
	require.Equal(t, cli.ExitUnavailable, result.Code)
	require.Contains(t, result.Failure(t).Message, "upload outcome unknown")
}

func TestFileTransferPipelinedConcurrency(t *testing.T) {
	for _, direction := range []string{"put", "get"} {
		t.Run(direction, func(t *testing.T) {
			dir, err := filepath.EvalSymlinks(t.TempDir())
			require.NoError(t, err)
			// 4 chunks at budget=16384 (chunkLimit=8192) => 3 non-final upload chunks or 4 download chunks.
			payload := make([]byte, 4*8192)
			for i := range payload {
				payload[i] = byte(i%251 + 1)
			}
			srcPath := filepath.Join(dir, "source.bin")
			dstPath := filepath.Join(dir, "dest.bin")
			require.NoError(t, os.WriteFile(srcPath, payload, 0600))

			clock := testutil.NewQuartzMock(t)
			m := development.New(dir, dir, quartz.NewReal())
			defer m.Close()

			var inFlight atomic.Int32
			var peakInFlight atomic.Int32
			var totalChunks atomic.Int32
			chunkEntered := make(chan struct{}, 16)
			base := fileTransferIPC{m}

			// Gate each chunk response behind a simulated 160ms virtual-clock RTT.
			disp := funcDispatcher(func(ctx context.Context, c channel.Caller, req *pb.InnerRpcRequest, w channel.ResponseWriter) {
				isChunk := false
				switch req.Method {
				case rpc.WorkerDevelopmentServiceUploadFilesProcedure:
					var in pb.UploadFilesRequest
					if proto.Unmarshal(req.Payload, &in) == nil && in.Open == nil && !in.Abort {
						isChunk = true
					}
				case rpc.WorkerDevelopmentServiceDownloadFilesProcedure:
					var in pb.DownloadFilesRequest
					if proto.Unmarshal(req.Payload, &in) == nil && in.Open == nil && !in.Abort {
						isChunk = true
					}
				}
				if !isChunk {
					base.DispatchWith(ctx, c, req, w)
					return
				}
				cur := inFlight.Add(1)
				for {
					prev := peakInFlight.Load()
					if cur <= prev || peakInFlight.CompareAndSwap(prev, cur) {
						break
					}
				}
				totalChunks.Add(1)
				timer := clock.NewTimer(160 * time.Millisecond)
				chunkEntered <- struct{}{}
				defer func() {
					timer.Stop()
					inFlight.Add(-1)
				}()
				select {
				case <-timer.C:
				case <-ctx.Done():
					return
				}
				base.DispatchWith(ctx, c, req, w)
			})

			startSpawnIPC(t, &recordingHub{workers: workerRows("worker-A")}, disp)
			t.Setenv(controlenv.WorkerIDVariable, "worker-A")

			run := runControlLive(t, "file", direction, "--worker", "worker-A", "--json", srcPath, dstPath)

			// Wait for the first chunk RPC to enter the Worker, give concurrent
			// senders a brief scheduler window to also enter before advancing
			// the virtual clock, then advance virtual time until the command finishes.
			var exitCode int
			for {
				select {
				case exitCode = <-run.code:
					goto finished
				case <-chunkEntered:
					// Drain any additional chunks that entered concurrently before advancing virtual time.
					deadline := time.After(20 * time.Millisecond)
				drain:
					for {
						select {
						case <-chunkEntered:
						case <-deadline:
							break drain
						}
					}
					clock.Advance(160 * time.Millisecond).MustWait(t.Context())
				}
			}
		finished:
			require.Equal(t, 0, exitCode)
			got, err := os.ReadFile(dstPath)
			require.NoError(t, err)
			require.Equal(t, payload, got)
			require.GreaterOrEqual(t, peakInFlight.Load(), int32(2), "expected multiple chunks in flight concurrently, saw peak=%d over %d chunks", peakInFlight.Load(), totalChunks.Load())
		})
	}
}

func TestFileTransferOutOfOrderAndEdgeSizes(t *testing.T) {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	m := development.New(dir, dir, quartz.NewReal())
	defer m.Close()

	// Reverse chunk delivery order: delay chunk 0 until chunk 1 arrives so
	// both upload and download must reassemble out-of-order responses cleanly.
	base := fileTransferIPC{m}
	var chunk1Seen atomic.Bool
	chunk1Ch := make(chan struct{})
	var chunk1Once sync.Once
	resetOrder := func() {
		chunk1Seen.Store(false)
		chunk1Ch = make(chan struct{})
		chunk1Once = sync.Once{}
	}
	disp := funcDispatcher(func(ctx context.Context, c channel.Caller, req *pb.InnerRpcRequest, w channel.ResponseWriter) {
		var offset int64 = -1
		switch req.Method {
		case rpc.WorkerDevelopmentServiceUploadFilesProcedure:
			var in pb.UploadFilesRequest
			if proto.Unmarshal(req.Payload, &in) == nil && in.Open == nil && !in.Abort && !in.Finish {
				offset = in.Offset
			}
		case rpc.WorkerDevelopmentServiceDownloadFilesProcedure:
			var in pb.DownloadFilesRequest
			if proto.Unmarshal(req.Payload, &in) == nil && in.Open == nil && !in.Abort {
				offset = in.Offset
			}
		}
		if offset == 8192 {
			chunk1Seen.Store(true)
			chunk1Once.Do(func() { close(chunk1Ch) })
		} else if offset == 0 && !chunk1Seen.Load() {
			select {
			case <-chunk1Ch:
			case <-time.After(25 * time.Millisecond):
			case <-ctx.Done():
				return
			}
		}
		base.DispatchWith(ctx, c, req, w)
	})
	startSpawnIPC(t, &recordingHub{workers: workerRows("worker-A")}, disp)
	t.Setenv(controlenv.WorkerIDVariable, "worker-A")

	for _, tc := range []struct {
		name string
		size int
	}{
		{"empty", 0},
		{"exact_one_chunk", 8192},
		{"one_chunk_plus_one", 8193},
		{"multi_chunk", 3*8192 + 17},
	} {
		t.Run(tc.name, func(t *testing.T) {
			data := make([]byte, tc.size)
			for i := range data {
				data[i] = byte((i*17 + 3) % 251)
			}
			src := filepath.Join(dir, tc.name+".src")
			mid := filepath.Join(dir, tc.name+".mid")
			dst := filepath.Join(dir, tc.name+".dst")
			require.NoError(t, os.WriteFile(src, data, 0600))

			resetOrder()
			put := runControl(t, "file", "put", "--worker", "worker-A", src, mid)
			require.Equal(t, 0, put.Code, put.Stderr)
			gotMid, err := os.ReadFile(mid)
			require.NoError(t, err)
			require.Equal(t, data, gotMid)

			resetOrder()
			get := runControl(t, "file", "get", "--worker", "worker-A", mid, dst)
			require.Equal(t, 0, get.Code, get.Stderr)
			gotDst, err := os.ReadFile(dst)
			require.NoError(t, err)
			require.Equal(t, data, gotDst)
		})
	}

	t.Run("directory recursive", func(t *testing.T) {
		srcDir := filepath.Join(dir, "dir-src")
		require.NoError(t, os.MkdirAll(filepath.Join(srcDir, "nested"), 0700))
		blob := bytes.Repeat([]byte("dir-content-"), 2000)
		require.NoError(t, os.WriteFile(filepath.Join(srcDir, "a.bin"), blob, 0600))
		require.NoError(t, os.WriteFile(filepath.Join(srcDir, "nested", "b.bin"), blob[:9000], 0600))
		midDir := filepath.Join(dir, "dir-mid")
		dstDir := filepath.Join(dir, "dir-dst")

		resetOrder()
		put := runControl(t, "file", "put", "--worker", "worker-A", "-r", srcDir, midDir)
		require.Equal(t, 0, put.Code, put.Stderr)
		resetOrder()
		get := runControl(t, "file", "get", "--worker", "worker-A", "-r", midDir, dstDir)
		require.Equal(t, 0, get.Code, get.Stderr)
		gotA, err := os.ReadFile(filepath.Join(dstDir, "a.bin"))
		require.NoError(t, err)
		require.Equal(t, blob, gotA)
		gotB, err := os.ReadFile(filepath.Join(dstDir, "nested", "b.bin"))
		require.NoError(t, err)
		require.Equal(t, blob[:9000], gotB)
	})

	t.Run("pipe in both directions and quiet", func(t *testing.T) {
		data := bytes.Repeat([]byte("pipe-data-"), 2500) // > 3 chunks
		remote := filepath.Join(dir, "piped.bin")

		resetOrder()
		put := runControlIn(t, string(data), "file", "put", "--worker", "worker-A", "-q", "-", remote)
		require.Equal(t, 0, put.Code, put.Stderr)
		require.Equal(t, remote+"\n", put.Stdout)
		require.Empty(t, put.Stderr)
		onDisk, err := os.ReadFile(remote)
		require.NoError(t, err)
		require.Equal(t, data, onDisk)

		resetOrder()
		get := runControlText(t, "file", "get", "--worker", "worker-A", "-q", remote, "-")
		require.Equal(t, 0, get.Code, get.Stderr)
		require.Equal(t, string(data), get.Stdout)
		require.Empty(t, get.Stderr)
	})
}

func TestFileTransferMidErrorAndAbort(t *testing.T) {
	for _, direction := range []string{"put", "get"} {
		t.Run(direction, func(t *testing.T) {
			dir, err := filepath.EvalSymlinks(t.TempDir())
			require.NoError(t, err)
			payload := bytes.Repeat([]byte("x"), 5*8192)
			src := filepath.Join(dir, "src.bin")
			dst := filepath.Join(dir, "dst.bin")
			require.NoError(t, os.WriteFile(src, payload, 0600))

			m := development.New(dir, dir, quartz.NewReal())
			defer m.Close()
			base := fileTransferIPC{m}
			var aborted atomic.Bool
			disp := funcDispatcher(func(ctx context.Context, c channel.Caller, req *pb.InnerRpcRequest, w channel.ResponseWriter) {
				switch req.Method {
				case rpc.WorkerDevelopmentServiceUploadFilesProcedure:
					var in pb.UploadFilesRequest
					if proto.Unmarshal(req.Payload, &in) == nil {
						if in.Abort {
							aborted.Store(true)
						} else if in.Open == nil && in.Offset == 8192 {
							_ = w.SendError(int32(codes.Internal), "boom on chunk 1")
							return
						}
					}
				case rpc.WorkerDevelopmentServiceDownloadFilesProcedure:
					var in pb.DownloadFilesRequest
					if proto.Unmarshal(req.Payload, &in) == nil {
						if in.Abort {
							aborted.Store(true)
						} else if in.Open == nil && in.Offset == 8192 {
							_ = w.SendError(int32(codes.Internal), "boom on chunk 1")
							return
						}
					}
				}
				base.DispatchWith(ctx, c, req, w)
			})
			startSpawnIPC(t, &recordingHub{workers: workerRows("worker-A")}, disp)
			t.Setenv(controlenv.WorkerIDVariable, "worker-A")

			res := runControl(t, "file", direction, "--worker", "worker-A", src, dst)
			require.NotEqual(t, 0, res.Code)
			require.Contains(t, res.Failure(t).Message, "boom on chunk 1")
			require.True(t, aborted.Load(), "failed transfer must abort the Worker session")
			require.NoFileExists(t, dst)
		})
	}
}

func TestFileTransferProgressAndQuiet(t *testing.T) {
	t.Run("fast transfer stays silent", func(t *testing.T) {
		clock := testutil.NewQuartzMock(t)
		var buf bytes.Buffer
		inv := &cli.Invocation{Printer: &cli.Printer{Format: cli.FormatText, Err: &buf}}
		p := startTransferProgress(inv, "Uploading", 10<<20, clock)
		p.Add(10 << 20)
		clock.Advance(2 * time.Second).MustWait(t.Context())
		p.Stop()
		require.Empty(t, buf.String())
	})

	t.Run("slow non-TTY emits periodic lines every 10s", func(t *testing.T) {
		clock := testutil.NewQuartzMock(t)
		prevTTY := fileTransferIsTTYWriter
		fileTransferIsTTYWriter = func(io.Writer) bool { return false }
		t.Cleanup(func() { fileTransferIsTTYWriter = prevTTY })

		var buf bytes.Buffer
		inv := &cli.Invocation{Printer: &cli.Printer{Format: cli.FormatJSON, Err: &buf}}
		p := startTransferProgress(inv, "Uploading", 50<<20, clock)
		nextTimer := clock.Trap().NewTimer(transferProgressTimerTag)
		defer nextTimer.Close()

		p.Add(15 << 20)
		clock.Advance(progressInitialDelay).MustWait(t.Context())
		require.NoError(t, nextTimer.MustWait(t.Context()).Release(t.Context()))

		p.Add(20 << 20)
		clock.Advance(progressNonTTYInterval).MustWait(t.Context())
		require.NoError(t, nextTimer.MustWait(t.Context()).Release(t.Context()))
		p.Stop()

		lines := strings.Split(strings.TrimSpace(buf.String()), "\n")
		require.Len(t, lines, 2, buf.String())
		require.NotContains(t, buf.String(), "\x1b[")
		require.Contains(t, lines[0], "Uploading 15.0 MiB / 50.0 MiB (30%, ")
		require.Contains(t, lines[1], "Uploading 35.0 MiB / 50.0 MiB (70%, ")
	})

	t.Run("slow TTY updates single line and erases on Stop", func(t *testing.T) {
		clock := testutil.NewQuartzMock(t)
		prevTTY := fileTransferIsTTYWriter
		fileTransferIsTTYWriter = func(io.Writer) bool { return true }
		t.Cleanup(func() { fileTransferIsTTYWriter = prevTTY })

		var buf bytes.Buffer
		inv := &cli.Invocation{Printer: &cli.Printer{Format: cli.FormatText, Err: &buf}}
		p := startTransferProgress(inv, "Downloading", 20<<20, clock)
		nextTimer := clock.Trap().NewTimer(transferProgressTimerTag)
		defer nextTimer.Close()

		p.Add(10 << 20)
		clock.Advance(progressInitialDelay).MustWait(t.Context())
		require.NoError(t, nextTimer.MustWait(t.Context()).Release(t.Context()))

		p.Add(5 << 20)
		clock.Advance(progressTTYInterval).MustWait(t.Context())
		require.NoError(t, nextTimer.MustWait(t.Context()).Release(t.Context()))
		p.Stop()

		out := buf.String()
		require.Contains(t, out, "\r\x1b[2KDownloading 10.0 MiB / 20.0 MiB (50%, ")
		require.Contains(t, out, "\r\x1b[2KDownloading 15.0 MiB / 20.0 MiB (75%, ")
		require.True(t, strings.HasSuffix(out, "\r\x1b[2K"), "TTY line must be erased on Stop: %q", out)
	})

	t.Run("quiet prints nothing even on slow transfer", func(t *testing.T) {
		clock := testutil.NewQuartzMock(t)
		var buf bytes.Buffer
		inv := &cli.Invocation{Printer: &cli.Printer{Format: cli.FormatQuiet, Err: &buf}}
		p := startTransferProgress(inv, "Uploading", 50<<20, clock)
		p.Add(10 << 20)
		clock.Advance(30 * time.Second).MustWait(t.Context())
		p.Stop()
		require.Empty(t, buf.String())
	})
}

func TestFileTransferMidCancel(t *testing.T) {
	for _, direction := range []string{"put", "get"} {
		t.Run(direction, func(t *testing.T) {
			dir, err := filepath.EvalSymlinks(t.TempDir())
			require.NoError(t, err)
			payload := bytes.Repeat([]byte("c"), 5*8192)
			src := filepath.Join(dir, "src.bin")
			dst := filepath.Join(dir, "dst.bin")
			require.NoError(t, os.WriteFile(src, payload, 0600))

			m := development.New(dir, dir, quartz.NewReal())
			defer m.Close()
			base := fileTransferIPC{m}

			chunkArrived := make(chan struct{})
			var arrivedOnce sync.Once
			var aborted atomic.Bool
			disp := funcDispatcher(func(ctx context.Context, c channel.Caller, req *pb.InnerRpcRequest, w channel.ResponseWriter) {
				isChunk := false
				switch req.Method {
				case rpc.WorkerDevelopmentServiceUploadFilesProcedure:
					var in pb.UploadFilesRequest
					if proto.Unmarshal(req.Payload, &in) == nil {
						if in.Abort {
							aborted.Store(true)
						} else if in.Open == nil {
							isChunk = true
						}
					}
				case rpc.WorkerDevelopmentServiceDownloadFilesProcedure:
					var in pb.DownloadFilesRequest
					if proto.Unmarshal(req.Payload, &in) == nil {
						if in.Abort {
							aborted.Store(true)
						} else if in.Open == nil {
							isChunk = true
						}
					}
				}
				if isChunk {
					arrivedOnce.Do(func() { close(chunkArrived) })
					<-ctx.Done()
					return
				}
				base.DispatchWith(ctx, c, req, w)
			})
			startSpawnIPC(t, &recordingHub{workers: workerRows("worker-A")}, disp)
			t.Setenv(controlenv.WorkerIDVariable, "worker-A")

			run := runControlLive(t, "file", direction, "--worker", "worker-A", "--json", src, dst)
			<-chunkArrived
			run.cancel()
			code := <-run.code
			require.NotEqual(t, 0, code)
			require.True(t, aborted.Load(), "cancelled transfer must abort the Worker session")
			require.NoFileExists(t, dst)
		})
	}
}

func TestFileTransferSourceSizeChangeDuringTransfer(t *testing.T) {
	// Prepare spools a point-in-time snapshot before Open, so mutating the source
	// path on disk after Open must publish the complete original snapshot intact.
	for _, tc := range []struct {
		name      string
		direction string
		newSize   int64
	}{
		{name: "put shrinks on disk after open", direction: "put", newSize: 4096},
		{name: "put grows on disk after open", direction: "put", newSize: 8 * 8192},
		{name: "get shrinks on disk after open", direction: "get", newSize: 4096},
		{name: "get grows on disk after open", direction: "get", newSize: 8 * 8192},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir, err := filepath.EvalSymlinks(t.TempDir())
			require.NoError(t, err)
			original := bytes.Repeat([]byte("s"), 4*8192)
			src := filepath.Join(dir, "src.bin")
			dst := filepath.Join(dir, "dst.bin")
			require.NoError(t, os.WriteFile(src, original, 0600))

			m := development.New(dir, dir, quartz.NewReal())
			defer m.Close()
			base := fileTransferIPC{m}

			var mutated sync.Once
			disp := funcDispatcher(func(ctx context.Context, c channel.Caller, req *pb.InnerRpcRequest, w channel.ResponseWriter) {
				isOpen := false
				switch req.Method {
				case rpc.WorkerDevelopmentServiceUploadFilesProcedure:
					var in pb.UploadFilesRequest
					if proto.Unmarshal(req.Payload, &in) == nil && in.Open != nil {
						isOpen = true
					}
				case rpc.WorkerDevelopmentServiceDownloadFilesProcedure:
					var in pb.DownloadFilesRequest
					if proto.Unmarshal(req.Payload, &in) == nil && in.Open != nil {
						isOpen = true
					}
				}
				base.DispatchWith(ctx, c, req, w)
				if isOpen {
					mutated.Do(func() {
						_ = os.Truncate(src, tc.newSize)
					})
				}
			})
			startSpawnIPC(t, &recordingHub{workers: workerRows("worker-A")}, disp)
			t.Setenv(controlenv.WorkerIDVariable, "worker-A")

			res := runControl(t, "file", tc.direction, "--worker", "worker-A", src, dst)
			require.Equal(t, 0, res.Code, res.Stderr)
			got, err := os.ReadFile(dst)
			require.NoError(t, err)
			require.Equal(t, original, got)
		})
	}

	// If a peer returns a chunk whose length or EOF disagrees with the opened size,
	// download must reject it, abort the session, and leave no partial destination file.
	t.Run("get rejects inconsistent chunk length", func(t *testing.T) {
		dir, err := filepath.EvalSymlinks(t.TempDir())
		require.NoError(t, err)
		src := filepath.Join(dir, "src.bin")
		dst := filepath.Join(dir, "dst.bin")
		require.NoError(t, os.WriteFile(src, bytes.Repeat([]byte("z"), 4*8192), 0600))

		m := development.New(dir, dir, quartz.NewReal())
		defer m.Close()
		base := fileTransferIPC{m}

		var aborted atomic.Bool
		disp := funcDispatcher(func(ctx context.Context, c channel.Caller, req *pb.InnerRpcRequest, w channel.ResponseWriter) {
			if req.Method == rpc.WorkerDevelopmentServiceDownloadFilesProcedure {
				var in pb.DownloadFilesRequest
				if proto.Unmarshal(req.Payload, &in) == nil {
					if in.Abort {
						aborted.Store(true)
					} else if in.Open == nil && in.Offset == 8192 {
						payload, _ := proto.Marshal(&pb.DownloadFilesResponse{Chunk: []byte("short"), Eof: false})
						_ = w.SendResponse(channelwire.NewPayloadResponse(payload))
						return
					}
				}
			}
			base.DispatchWith(ctx, c, req, w)
		})
		startSpawnIPC(t, &recordingHub{workers: workerRows("worker-A")}, disp)
		t.Setenv(controlenv.WorkerIDVariable, "worker-A")

		res := runControl(t, "file", "get", "--worker", "worker-A", src, dst)
		require.NotEqual(t, 0, res.Code)
		require.Contains(t, res.Failure(t).Message, "inconsistent download length")
		require.True(t, aborted.Load(), "inconsistent download must abort the Worker session")
		require.NoFileExists(t, dst)
	})
}
