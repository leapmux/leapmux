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

func newFileSession(ctx context.Context, cancel context.CancelFunc) fileSession {
	return fileSession{ctx: ctx, cancel: cancel}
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

// chunkSet tracks fixed-size chunks of a transfer by index so requests can
// arrive in any order while each chunk is accepted at most once.
type chunkSet struct {
	total    int
	received int
	limit    int64
	size     int64
	bits     []uint64
}

func newChunkSet(size, limit int64) chunkSet {
	if size <= 0 || limit <= 0 {
		return chunkSet{limit: limit, size: size}
	}
	total := int((size + limit - 1) / limit)
	return chunkSet{
		total: total,
		limit: limit,
		size:  size,
		bits:  make([]uint64, (total+63)/64),
	}
}

func (s *chunkSet) index(offset int64) (idx int, expectedLen int64, ok bool) {
	if s.size <= 0 || s.limit <= 0 || offset < 0 || offset >= s.size || offset%s.limit != 0 {
		return 0, 0, false
	}
	idx = int(offset / s.limit)
	expectedLen = min(s.limit, s.size-offset)
	return idx, expectedLen, true
}

func (s *chunkSet) has(idx int) bool {
	return s.bits[idx/64]&(uint64(1)<<(uint(idx)%64)) != 0
}

func (s *chunkSet) add(idx int) {
	s.bits[idx/64] |= uint64(1) << (uint(idx) % 64)
	s.received++
}

func (s *chunkSet) complete() bool {
	return s.received == s.total
}

type upload struct {
	fileSession
	file          *os.File
	opts          *pb.TransferOptions
	chunks        chunkSet
	receivedBytes int64
	done          bool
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
	limit := chunkLimit(budget, MaxChunk)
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
		u := &upload{
			fileSession: newFileSession(lifetime, cancel),
			file:        f,
			opts:        o,
			chunks:      newChunkSet(o.Size, int64(limit)),
		}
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
	if u.done {
		return nil, errors.New("invalid upload offset")
	}
	if len(r.Chunk) == 0 {
		if !r.Finish || (r.Offset != 0 && r.Offset != u.opts.Size) {
			return nil, errors.New("invalid upload offset")
		}
	} else {
		idx, expectedLen, ok := u.chunks.index(r.Offset)
		if !ok || int64(len(r.Chunk)) != expectedLen {
			return nil, errors.New("invalid upload offset")
		}
		if u.chunks.has(idx) {
			return nil, errors.New("duplicate upload chunk")
		}
		n, err := u.file.WriteAt(r.Chunk, r.Offset)
		if err != nil {
			u.done = true
			return nil, err
		}
		u.chunks.add(idx)
		u.receivedBytes += int64(n)
	}
	res := &pb.UploadFilesResponse{Id: r.Id, Size: u.receivedBytes}
	if r.Finish {
		u.done = true
		if !u.chunks.complete() {
			return nil, io.ErrUnexpectedEOF
		}
		publishCtx, done := u.requestContext(ctx)
		defer done()
		var err error
		res.Files, err = publish(publishCtx, u.opts, io.NewSectionReader(u.file, 0, u.opts.Size))
		return res, err
	}
	return res, nil
}

type download struct {
	fileSession
	source      *transfer.Source
	chunks      chunkSet
	emptyServed bool
	done        bool
}

func (d *download) close() {
	d.cancel()
	d.mu.Lock()
	defer d.mu.Unlock()
	d.done = true
	if d.source != nil {
		_ = d.source.Close()
	}
}

func (m *Manager) openDownload(ctx context.Context, c channel.Caller, o *pb.TransferOptions, limit int32) (*pb.DownloadFilesResponse, error) {
	lifetime, cancel := context.WithCancel(m.ctx)
	d := &download{fileSession: newFileSession(lifetime, cancel)}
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
	d.chunks = newChunkSet(src.Size, int64(limit))
	res := &pb.DownloadFilesResponse{Size: src.Size, Directory: src.Directory, Executable: src.Executable, Files: src.Files, ChunkLimit: limit}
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
	limit := chunkLimit(budget, MaxChunk)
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
		return m.openDownload(ctx, c, o, limit)
	}
	s, d, err := lookup[download](m, c, r.Id)
	if err != nil {
		return nil, err
	}
	if r.Abort {
		m.retire(s, 0)
		return &pb.DownloadFilesResponse{}, nil
	}
	res, complete, err := d.read(r.Offset, limit)
	if err == nil && complete {
		m.retire(s, 0)
	}
	return res, err
}

func (d *download) read(offset int64, budgetLimit int32) (*pb.DownloadFilesResponse, bool, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.ctx.Err(); err != nil {
		return nil, false, err
	}
	if d.done {
		return nil, false, errors.New("invalid download offset")
	}
	if d.source.Size == 0 {
		if offset != 0 || d.emptyServed {
			return nil, false, errors.New("invalid download offset")
		}
		d.emptyServed = true
		d.done = true
		return &pb.DownloadFilesResponse{Eof: true}, true, nil
	}
	idx, want, ok := d.chunks.index(offset)
	if !ok {
		return nil, false, errors.New("invalid download offset")
	}
	if d.chunks.has(idx) {
		return nil, false, errors.New("duplicate download chunk")
	}
	if want > int64(budgetLimit) {
		return nil, false, errors.New("message budget too small")
	}
	buf := make([]byte, want)
	n, err := d.source.File.ReadAt(buf, offset)
	if err != nil && (!errors.Is(err, io.EOF) || int64(n) != want) {
		return nil, false, err
	}
	d.chunks.add(idx)
	eof := offset+want == d.source.Size
	complete := d.chunks.complete()
	if complete {
		d.done = true
	}
	return &pb.DownloadFilesResponse{Chunk: buf, Eof: eof}, complete, nil
}
