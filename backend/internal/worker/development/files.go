package development

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sync"

	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/transfer"
	"github.com/leapmux/leapmux/internal/worker/channel"
	"google.golang.org/protobuf/proto"
)

type fileSession struct {
	ctx    context.Context
	cancel context.CancelFunc
	mu     sync.Mutex
}

func (s *fileSession) requestContext(request context.Context) (context.Context, func()) {
	ctx, cancel := context.WithCancel(s.ctx)
	stop := context.AfterFunc(request, cancel)
	if request.Err() != nil {
		cancel()
	}
	return ctx, func() {
		stop()
		cancel()
	}
}

type upload struct {
	fileSession
	file   *os.File
	opts   *pb.TransferOptions
	offset int64
	done   bool
}

func (u *upload) close() {
	u.cancel()
	u.mu.Lock()
	defer u.mu.Unlock()
	u.done = true
	_ = u.file.Close()
}

func (m *Manager) UploadFiles(ctx context.Context, c channel.Caller, r *pb.UploadFilesRequest, budget int64) (*pb.UploadFilesResponse, error) {
	return m.uploadFiles(ctx, c, r, budget, transfer.Publish)
}

func (m *Manager) uploadFiles(ctx context.Context, c channel.Caller, r *pb.UploadFilesRequest, budget int64, publish func(context.Context, *pb.TransferOptions, io.Reader) (int64, error)) (*pb.UploadFilesResponse, error) {
	limit := chunkLimit(budget)
	if limit == 0 || len(r.Chunk) > int(limit) {
		return nil, errors.New("invalid upload chunk size")
	}
	if int64(proto.Size(r)) > budget {
		return nil, errors.New("upload metadata exceeds the message budget")
	}
	if o := r.Open; o != nil {
		if !filepath.IsAbs(o.Path) || o.Size < 0 || o.Size > transfer.MaxBytes || o.Directory && !o.Recursive || r.Id != "" || r.Offset != 0 || len(r.Chunk) != 0 || r.Abort || r.Finish {
			return nil, errors.New("invalid upload parameters")
		}
		if o.DryRun {
			_, err := transfer.Publish(ctx, o, nil)
			return &pb.UploadFilesResponse{Size: o.Size}, err
		}
		f, err := transfer.NewSpool()
		if err != nil {
			return nil, err
		}
		lifetime, cancel := context.WithCancel(m.ctx)
		u := &upload{fileSession: fileSession{ctx: lifetime, cancel: cancel}, file: f, opts: o}
		s, err := m.admit(c, u, u.close)
		if err != nil {
			u.close()
			return nil, err
		}
		return &pb.UploadFilesResponse{Id: s.id, ChunkLimit: limit}, nil
	}
	s, u, err := lookup[upload](m, c, r.Id)
	if err != nil {
		return nil, err
	}
	if r.Abort {
		m.retire(s, 0)
		return &pb.UploadFilesResponse{}, nil
	}
	if r.Finish {
		defer m.retire(s, 0)
	}
	return u.appendChunk(ctx, r, publish)
}

func (u *upload) appendChunk(ctx context.Context, r *pb.UploadFilesRequest, publish func(context.Context, *pb.TransferOptions, io.Reader) (int64, error)) (*pb.UploadFilesResponse, error) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if err := u.ctx.Err(); err != nil {
		return nil, err
	}
	if u.done || r.Offset != u.offset || int64(len(r.Chunk)) > u.opts.Size-u.offset {
		return nil, errors.New("invalid upload offset")
	}
	n, err := u.file.WriteAt(r.Chunk, u.offset)
	if err != nil {
		u.done = true
		return nil, err
	}
	u.offset += int64(n)
	res := &pb.UploadFilesResponse{Id: r.Id, Size: u.offset}
	if r.Finish {
		u.done = true
		if u.offset != u.opts.Size {
			return nil, io.ErrUnexpectedEOF
		}
		publishCtx, done := u.requestContext(ctx)
		defer done()
		res.Files, err = publish(publishCtx, u.opts, io.NewSectionReader(u.file, 0, u.offset))
	}
	return res, err
}

type download struct {
	fileSession
	source *transfer.Source
	offset int64
}

func (d *download) close() {
	d.cancel()
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.source != nil {
		_ = d.source.Close()
	}
}

func (m *Manager) openDownload(ctx context.Context, c channel.Caller, o *pb.TransferOptions) (*pb.DownloadFilesResponse, error) {
	lifetime, cancel := context.WithCancel(m.ctx)
	d := &download{fileSession: fileSession{ctx: lifetime, cancel: cancel}}
	d.mu.Lock()
	s, err := m.admitSession(c, d, d.close, false)
	if err != nil {
		d.mu.Unlock()
		cancel()
		return nil, err
	}
	keep := false
	defer func() {
		d.mu.Unlock()
		if !keep {
			m.retire(s, 0)
		}
	}()
	captureCtx, done := d.requestContext(ctx)
	defer done()
	d.source, err = transfer.Prepare(captureCtx, o, nil)
	if err != nil {
		return nil, err
	}
	if err := captureCtx.Err(); err != nil {
		return nil, err
	}
	src := d.source
	res := &pb.DownloadFilesResponse{Size: src.Size, Directory: src.Directory, Executable: src.Executable, Files: src.Files}
	if o.DryRun {
		err := src.Close()
		d.source = nil
		return res, err
	}
	if _, _, err := lookup[download](m, c, s.id); err != nil {
		return nil, context.Canceled
	}
	keep = true
	res.Id = s.id
	return res, nil
}

func (m *Manager) DownloadFiles(ctx context.Context, c channel.Caller, r *pb.DownloadFilesRequest, budget int64) (*pb.DownloadFilesResponse, error) {
	limit := chunkLimit(budget)
	if limit == 0 {
		return nil, errors.New("message budget too small")
	}
	if int64(proto.Size(r)) > budget {
		return nil, errors.New("download metadata exceeds the message budget")
	}
	if o := r.Open; o != nil {
		if !filepath.IsAbs(o.Path) || r.Id != "" || r.Abort || r.Offset != 0 {
			return nil, errors.New("invalid download parameters")
		}
		return m.openDownload(ctx, c, o)
	}
	s, d, err := lookup[download](m, c, r.Id)
	if err != nil {
		return nil, err
	}
	if r.Abort {
		m.retire(s, 0)
		return &pb.DownloadFilesResponse{}, nil
	}
	res, err := d.read(r.Offset, limit)
	if err == nil && res.Eof {
		m.retire(s, 0)
	}
	return res, err
}

func (d *download) read(offset int64, limit int32) (*pb.DownloadFilesResponse, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.ctx.Err(); err != nil {
		return nil, err
	}
	if d.offset != offset {
		return nil, errors.New("invalid download offset")
	}
	buf := make([]byte, min(int64(limit), d.source.Size-d.offset))
	if _, err := io.ReadFull(d.source.File, buf); err != nil {
		return nil, err
	}
	d.offset += int64(len(buf))
	return &pb.DownloadFilesResponse{Chunk: buf, Eof: d.offset == d.source.Size}, nil
}
