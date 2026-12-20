package cmd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/coder/quartz"
	"github.com/leapmux/leapmux/channelwire"
	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	rpc "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/cli"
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
