package cmd

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"sync"
	"sync/atomic"
	"time"

	"github.com/leapmux/leapmux/channelwire"
	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	rpc "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/transfer"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

// transferWindowBytes is the target byte budget kept in flight concurrently
// during file transfers so high-RTT links stay saturated without starving
// interactive commands sharing the channel.
var transferWindowBytes int64 = 2 << 20

const maxTransferWorkers = 64

func transferInFlightLimit(chunkLimit int64) int {
	if chunkLimit <= 0 {
		return 1
	}
	n := int(transferWindowBytes / chunkLimit)
	if n < 1 {
		return 1
	}
	return min(n, maxTransferWorkers)
}

func newFileTransferCommand(put bool) *cobra.Command {
	use, short, example := "get <remote> <local>", "Download a file or directory to an exact local path", "leapmux file get --worker name:build /srv/result ./result"
	long := "Copy a file or a directory from a Worker to this machine."
	if put {
		use, short, example = "put <local> <remote>", "Upload a file or directory to an exact Worker path", "leapmux file put --worker name:build ./input /srv/input"
		long = "Copy a file or a directory from this machine to a Worker."
	}
	return withSshPolicy(cli.NewLeaf(cli.Leaf{Use: use, Short: short, Mutates: true,
		Long: long + `

Select the Worker with --worker or --ssh. The remote path is an absolute path,
and it is the exact destination or source: a trailing slash adds no directory.
Use "-" as the local path to read from or write to a pipe.

A directory needs --recursive and a destination that does not exist. The
command refuses links and special files.

--overwrite replaces an existing file. The command makes a final check of the
destination and then replaces it. An entry that another program puts there
after the final check is lost. The command never follows a symbolic link.

One transfer holds at most 2 GiB and 100,000 entries. Transfers that take more
than a few seconds report progress on stderr unless --quiet is set.`,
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

func (r *transferResult) QuietLines() []string {
	if r == nil || r.Destination == "" || r.Destination == "-" {
		return nil
	}
	return []string{r.Destination}
}

func runTransfer(inv *cli.Invocation, put bool) (any, error) {
	if !inv.Changed("worker") && !inv.Changed("ssh") {
		return nil, cli.Usagef("provide --worker or --ssh")
	}
	local, remote := inv.Arg("local"), inv.Arg("remote")
	o := &pb.TransferOptions{Path: remote, Recursive: boolFlag(inv, "recursive"), DryRun: boolFlag(inv, "dry-run"), Mkdir: boolFlag(inv, "mkdir"), Overwrite: boolFlag(inv, "overwrite")}
	if local == "" || remote == "" || remote == "-" || local == "-" && (o.Recursive || !put && !o.DryRun && inv.Printer.Format != cli.FormatText && inv.Printer.Format != cli.FormatQuiet) {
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

	prog := startTransferProgress(inv, "Uploading", src.Size, transferClock())
	defer prog.Stop()

	chunkLimit := int64(open.ChunkLimit)
	sendFinish := func(offset int64, chunk []byte) error {
		req := &pb.UploadFilesRequest{Id: open.Id, Offset: offset, Chunk: chunk, Finish: true}
		if err := w.Call(ctx, method, req, &pb.UploadFilesResponse{}); err != nil {
			problem := cli.FromError(err)
			if problem.Retryable() && ctx.Err() == nil {
				return cli.Wrap(problem.Code, err, "upload outcome unknown, inspect the destination before retrying")
			}
			return err
		}
		prog.Add(int64(len(chunk)))
		done = true
		return nil
	}

	if src.Size <= chunkLimit {
		buf := make([]byte, src.Size)
		if src.Size > 0 {
			if _, err := io.ReadFull(src.File, buf); err != nil {
				return err
			}
		}
		return sendFinish(0, buf)
	}

	totalChunks := int((src.Size + chunkLimit - 1) / chunkLimit)
	bodyChunks := totalChunks - 1
	workers := min(transferInFlightLimit(chunkLimit), bodyChunks)

	upCtx, upCancel := context.WithCancel(ctx)
	defer upCancel()
	var nextIdx atomic.Int64
	var errOnce sync.Once
	var firstErr error
	recordErr := func(err error) {
		errOnce.Do(func() {
			firstErr = err
			upCancel()
		})
	}

	var wg sync.WaitGroup
	wg.Add(workers)
	for range workers {
		go func() {
			defer wg.Done()
			buf := make([]byte, chunkLimit)
			for {
				if upCtx.Err() != nil {
					return
				}
				idx := int(nextIdx.Add(1) - 1)
				if idx >= bodyChunks {
					return
				}
				offset := int64(idx) * chunkLimit
				n, err := src.File.ReadAt(buf, offset)
				if err != nil && (!errors.Is(err, io.EOF) || int64(n) != chunkLimit) {
					recordErr(err)
					return
				}
				req := &pb.UploadFilesRequest{Id: open.Id, Offset: offset, Chunk: buf[:n]}
				if err := w.Call(upCtx, method, req, &pb.UploadFilesResponse{}); err != nil {
					recordErr(err)
					return
				}
				prog.Add(int64(n))
			}
		}()
	}
	wg.Wait()
	if firstErr != nil {
		return firstErr
	}
	if err := ctx.Err(); err != nil {
		return err
	}

	// Send Finish only after every preceding chunk answer has arrived.
	lastOffset := int64(bodyChunks) * chunkLimit
	lastLen := src.Size - lastOffset
	lastBuf := make([]byte, lastLen)
	n, err := src.File.ReadAt(lastBuf, lastOffset)
	if err != nil && (!errors.Is(err, io.EOF) || int64(n) != lastLen) {
		return err
	}
	return sendFinish(lastOffset, lastBuf)
}

type remoteDownload struct {
	ctx        context.Context
	dlCtx      context.Context
	dlCancel   context.CancelFunc
	stopWatch  func() bool
	w          workerCall
	id         string
	size       int64
	chunkLimit int64
	prog       *transferProgress

	totalChunks int
	window      int

	mu           sync.Mutex
	cond         *sync.Cond
	nextDispatch int
	nextConsume  int
	ready        map[int][]byte
	firstErr     error
	wg           sync.WaitGroup

	pending []byte
	done    bool
}

func newRemoteDownload(ctx context.Context, w workerCall, id string, size, chunkLimit int64, prog *transferProgress) *remoteDownload {
	dlCtx, dlCancel := context.WithCancel(ctx)
	d := &remoteDownload{
		ctx:        ctx,
		dlCtx:      dlCtx,
		dlCancel:   dlCancel,
		w:          w,
		id:         id,
		size:       size,
		chunkLimit: chunkLimit,
		prog:       prog,
	}
	if size <= 0 {
		return d
	}
	d.totalChunks = int((size + chunkLimit - 1) / chunkLimit)
	d.window = min(transferInFlightLimit(chunkLimit), d.totalChunks)
	d.ready = make(map[int][]byte, d.window)
	d.cond = sync.NewCond(&d.mu)
	d.stopWatch = context.AfterFunc(dlCtx, func() {
		d.mu.Lock()
		d.cond.Broadcast()
		d.mu.Unlock()
	})
	d.wg.Add(d.window)
	for range d.window {
		go d.fetchLoop()
	}
	return d
}

func (d *remoteDownload) fetchLoop() {
	defer d.wg.Done()
	for {
		d.mu.Lock()
		for d.firstErr == nil && d.dlCtx.Err() == nil && d.nextDispatch < d.totalChunks && d.nextDispatch-d.nextConsume >= d.window {
			d.cond.Wait()
		}
		if d.firstErr != nil || d.dlCtx.Err() != nil || d.nextDispatch >= d.totalChunks {
			d.mu.Unlock()
			return
		}
		idx := d.nextDispatch
		d.nextDispatch++
		d.mu.Unlock()

		offset := int64(idx) * d.chunkLimit
		want := min(d.chunkLimit, d.size-offset)
		wantEOF := offset+want == d.size

		var part pb.DownloadFilesResponse
		err := d.w.Call(d.dlCtx, rpc.WorkerDevelopmentServiceDownloadFilesProcedure, &pb.DownloadFilesRequest{Id: d.id, Offset: offset}, &part)
		if err == nil && (int64(len(part.Chunk)) != want || part.Eof != wantEOF) {
			err = errors.New("inconsistent download length")
		}

		d.mu.Lock()
		if err != nil {
			if d.firstErr == nil {
				d.firstErr = err
			}
			d.dlCancel()
			d.cond.Broadcast()
			d.mu.Unlock()
			return
		}
		d.ready[idx] = part.Chunk
		d.prog.Add(int64(len(part.Chunk)))
		d.cond.Broadcast()
		d.mu.Unlock()
	}
}

func (d *remoteDownload) close() {
	d.dlCancel()
	if d.stopWatch != nil {
		d.stopWatch()
	}
	if d.cond != nil {
		d.mu.Lock()
		d.cond.Broadcast()
		d.mu.Unlock()
	}
	d.wg.Wait()
}

func (d *remoteDownload) Read(p []byte) (int, error) {
	if len(d.pending) == 0 {
		if d.done {
			return 0, io.EOF
		}
		if d.size == 0 {
			var part pb.DownloadFilesResponse
			err := d.w.Call(d.ctx, rpc.WorkerDevelopmentServiceDownloadFilesProcedure, &pb.DownloadFilesRequest{Id: d.id, Offset: 0}, &part)
			if err != nil {
				return 0, err
			}
			if len(part.Chunk) != 0 || !part.Eof {
				return 0, errors.New("inconsistent download length")
			}
			d.done = true
			return 0, io.EOF
		}

		d.mu.Lock()
		for {
			if chunk, ok := d.ready[d.nextConsume]; ok {
				delete(d.ready, d.nextConsume)
				d.nextConsume++
				d.pending = chunk
				if d.nextConsume == d.totalChunks {
					d.done = true
				}
				d.cond.Broadcast()
				d.mu.Unlock()
				break
			}
			if d.firstErr != nil {
				err := d.firstErr
				d.mu.Unlock()
				return 0, err
			}
			if err := d.dlCtx.Err(); err != nil {
				d.mu.Unlock()
				return 0, err
			}
			d.cond.Wait()
		}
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
	if o.DryRun {
		if local == "-" {
			return nil
		}
		o.Path = local
		o.Size = open.Size
		o.Directory = open.Directory
		o.Executable = open.Executable
		_, err := transfer.Publish(ctx, o, nil)
		return err
	}
	if open.Id == "" || open.ChunkLimit <= 0 || open.ChunkLimit > channelwire.MaxDevelopmentChunk {
		return errors.New("invalid download session")
	}
	prog := startTransferProgress(inv, "Downloading", open.Size, transferClock())
	defer prog.Stop()

	d := newRemoteDownload(ctx, w, open.Id, open.Size, int64(open.ChunkLimit), prog)
	defer func() {
		d.close()
		if !d.done && open.Id != "" {
			end, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
			defer cancel()
			_ = w.Call(end, method, &pb.DownloadFilesRequest{Id: open.Id, Abort: true}, &pb.DownloadFilesResponse{})
		}
	}()
	if local == "-" {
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
