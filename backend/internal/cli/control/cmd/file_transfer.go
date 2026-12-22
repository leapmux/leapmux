package cmd

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"time"

	"github.com/leapmux/leapmux/channelwire"
	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	rpc "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/transfer"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

func newFileTransferCommand(put bool) *cobra.Command {
	use, short, example := "get <remote> <local>", "Download a file or directory to an exact local path", "leapmux file get --worker name:build /srv/result ./result"
	long := "Copy a file or a directory from a Worker to this machine."
	if put {
		use, short, example = "put <local> <remote>", "Upload a file or directory to an exact Worker path", "leapmux file put --worker name:build ./input /srv/input"
		long = "Copy a file or a directory from this machine to a Worker."
	}
	return withSshPolicy(cli.NewLeaf(cli.Leaf{Use: use, Short: short, Mutates: true, QuietUnsupported: true,
		Long: long + `

Select the Worker with --worker or --ssh. The remote path is an absolute path,
and it is the exact destination or source: a trailing slash adds no directory.
Use "-" as the local path to read from or write to a pipe.

A directory needs --recursive and a destination that does not exist. The
command refuses links and special files.

--overwrite replaces an existing file. The command makes a final check of the
destination and then replaces it. An entry that another program puts there
after the final check is lost. The command never follows a symbolic link.

One transfer holds at most 2 GiB and 100,000 entries.`,
		Examples: []cli.Example{{Command: example}},
		Flags: func(f *pflag.FlagSet) {
			f.String(workerFlag, "", "the Worker to transfer with, required without --ssh: "+workerSelectorForms)
			f.BoolP("recursive", "r", false, "copy a directory including nested files")
			f.Bool("overwrite", false, "allow replacement at the destination if the final check finds a regular file")
			f.Bool("mkdir", false, "create missing parent directories")
			f.Bool("dry-run", false, "check both paths without publishing files")
		}, Run: func(inv *cli.Invocation) (any, error) { return runTransfer(inv, put) }}), commandSshPolicy{ambientWorker: true, temporary: temporarySshAllow})
}

type transferResult struct {
	Worker      string `json:"worker"`
	Source      string `json:"source"`
	Destination string `json:"destination"`
	Bytes       *int64 `json:"bytes,omitempty"`
	Files       *int64 `json:"files,omitempty"`
	Conflict    string `json:"conflict,omitempty"`
	Failure     string `json:"failure,omitempty"`
	DryRun      bool   `json:"dry_run"`
}

func runTransfer(inv *cli.Invocation, put bool) (any, error) {
	if !inv.Changed("worker") && !inv.Changed("ssh") {
		return nil, cli.Usagef("provide --worker or --ssh")
	}
	local, remote := inv.Arg("local"), inv.Arg("remote")
	o := &pb.TransferOptions{Path: remote, Recursive: boolFlag(inv, "recursive"), DryRun: boolFlag(inv, "dry-run"), Mkdir: boolFlag(inv, "mkdir"), Overwrite: boolFlag(inv, "overwrite")}
	if local == "" || remote == "" || remote == "-" || local == "-" && (o.Recursive || !put && !o.DryRun && inv.Printer.Format != cli.FormatText) {
		return nil, cli.Usagef("provide a local path or - and an absolute Worker path")
	}
	s, err := openStreamSession(inv)
	if err != nil {
		return nil, err
	}
	defer s.Close()
	worker, err := s.workerScope()
	if err != nil {
		return nil, err
	}
	result := &transferResult{Worker: worker, Source: inv.Args[0], Destination: inv.Args[1], DryRun: o.DryRun}
	err = withWorkerChannel(s.ctx, s.c, worker, func(w workerCall) error {
		if put {
			return uploadSource(s.ctx, inv, w, local, o, result)
		}
		return downloadSource(s.ctx, inv, w, local, o, result)
	})
	if err != nil {
		cause := cli.FromError(err)
		if errors.Is(err, fs.ErrExist) || cause.Code == cli.CodeConflict {
			result.Conflict = cause.Message
			err = cli.Wrap(cli.CodeConflict, err, "transfer refused").WithExitCode(cli.ExitRefused)
		} else {
			result.Failure = cause.Message
		}
		if o.DryRun {
			return nil, inv.Printer.PartialResult(result, err)
		}
		return nil, err
	}
	if !put && local == "-" && !o.DryRun {
		return nil, nil
	}
	return result, nil
}

func uploadSource(ctx context.Context, inv *cli.Invocation, w workerCall, local string, o *pb.TransferOptions, result *transferResult) error {
	const method = rpc.WorkerDevelopmentServiceUploadFilesProcedure
	var input io.Reader
	if local == "-" {
		var release func()
		input, release = commandInput(ctx, inv.Stdin)
		defer release()
	}
	src, err := transfer.Prepare(ctx, &pb.TransferOptions{Path: local, Recursive: o.Recursive}, input)
	if err != nil {
		return err
	}
	defer func() { _ = src.Close() }()
	result.Bytes, result.Files = &src.Size, &src.Files
	o.Directory, o.Executable, o.Size = src.Directory, src.Executable, src.Size
	var open pb.UploadFilesResponse
	if err = w.Call(ctx, method, &pb.UploadFilesRequest{Open: o}, &open); err != nil || o.DryRun {
		return err
	}
	if open.Id == "" || open.ChunkLimit <= 0 || open.ChunkLimit > channelwire.MaxDevelopmentChunk {
		return errors.New("invalid upload session")
	}
	done := false
	defer func() {
		if !done {
			end, stop := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
			defer stop()
			_ = w.Call(end, method, &pb.UploadFilesRequest{Id: open.Id, Abort: true}, &pb.UploadFilesResponse{})
		}
	}()
	buf := make([]byte, open.ChunkLimit)
	for pos := int64(0); ; {
		n, err := io.ReadFull(src.File, buf[:min(int64(len(buf)), src.Size-pos)])
		if err != nil {
			return err
		}
		finish := pos+int64(n) == src.Size
		req := &pb.UploadFilesRequest{Id: open.Id, Offset: pos, Chunk: buf[:n], Finish: finish}
		if err = w.Call(ctx, method, req, &pb.UploadFilesResponse{}); err != nil {
			if finish {
				problem := cli.FromError(err)
				if problem.Retryable() && ctx.Err() == nil {
					return cli.Wrap(problem.Code, err, "upload outcome unknown, inspect the destination before retrying")
				}
			}
			return err
		}
		pos += int64(n)
		if finish {
			done = true
			return nil
		}
	}
}

type remoteDownload struct {
	ctx          context.Context
	w            workerCall
	id           string
	offset, size int64
	pending      []byte
	done         bool
}

func (d *remoteDownload) Read(p []byte) (int, error) {
	if len(d.pending) == 0 {
		if d.done {
			return 0, io.EOF
		}
		var part pb.DownloadFilesResponse
		err := d.w.Call(d.ctx, rpc.WorkerDevelopmentServiceDownloadFilesProcedure, &pb.DownloadFilesRequest{Id: d.id, Offset: d.offset}, &part)
		if err != nil {
			return 0, err
		}
		d.offset += int64(len(part.Chunk))
		if d.offset > d.size || part.Eof != (d.offset == d.size) || len(part.Chunk) == 0 && !part.Eof {
			return 0, errors.New("inconsistent download length")
		}
		d.pending = part.Chunk
		d.done = part.Eof
	}
	n := copy(p, d.pending)
	d.pending = d.pending[n:]
	return n, nil
}

func downloadSource(ctx context.Context, inv *cli.Invocation, w workerCall, local string, o *pb.TransferOptions, result *transferResult) error {
	const method = rpc.WorkerDevelopmentServiceDownloadFilesProcedure
	var open pb.DownloadFilesResponse
	if err := w.Call(ctx, method, &pb.DownloadFilesRequest{Open: o}, &open); err != nil {
		return err
	}
	result.Bytes, result.Files = &open.Size, &open.Files
	d := &remoteDownload{ctx: ctx, w: w, id: open.Id, size: open.Size}
	defer func() {
		if !d.done && open.Id != "" {
			end, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
			defer cancel()
			_ = w.Call(end, method, &pb.DownloadFilesRequest{Id: open.Id, Abort: true}, &pb.DownloadFilesResponse{})
		}
	}()
	if local == "-" {
		if o.DryRun {
			return nil
		}
		_, err := io.Copy(invocationOutWriter(inv), d)
		return err
	}
	o.Path = local
	o.Size = open.Size
	o.Directory = open.Directory
	o.Executable = open.Executable
	_, err := transfer.Publish(ctx, o, d)
	return err
}
