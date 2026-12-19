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
)

type upload struct {
	mu     sync.Mutex
	file   *os.File
	opts   *pb.TransferOptions
	offset int64
	done   bool
}

func (u *upload) close() {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.done = true
	_ = u.file.Close()
	_ = os.Remove(u.file.Name())
}

func (m *Manager) UploadFiles(ctx context.Context, c channel.Caller, r *pb.UploadFilesRequest, budget int64) (*pb.UploadFilesResponse, error) {
	limit := chunkLimit(budget)
	if limit == 0 || len(r.Chunk) > int(limit) {
		return nil, errors.New("invalid upload chunk size")
	}
	if o := r.Open; o != nil {
		if !filepath.IsAbs(o.Path) || o.Size < 0 || o.Size > transfer.MaxBytes || o.Directory && !o.Recursive || r.Id != "" || r.Offset != 0 || len(r.Chunk) != 0 || r.Abort || r.Finish {
			return nil, errors.New("invalid upload parameters")
		}
		if o.DryRun {
			_, err := transfer.Publish(ctx, o, nil)
			return &pb.UploadFilesResponse{Size: o.Size}, err
		}
		f, err := os.CreateTemp("", "leapmux-upload-*")
		if err != nil {
			return nil, err
		}
		u := &upload{file: f, opts: o}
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
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.done || r.Offset != u.offset || int64(len(r.Chunk)) > u.opts.Size-u.offset {
		return nil, errors.New("invalid upload offset")
	}
	n, err := u.file.Write(r.Chunk)
	if err != nil {
		u.done = true
		return nil, err
	}
	u.offset += int64(n)
	res := &pb.UploadFilesResponse{Id: s.id, Size: u.offset}
	if r.Finish {
		u.done = true
		if u.offset != u.opts.Size {
			return nil, io.ErrUnexpectedEOF
		}
		if _, err = u.file.Seek(0, io.SeekStart); err != nil {
			return nil, err
		}
		res.Files, err = transfer.Publish(ctx, u.opts, u.file)
	}
	return res, err
}

type download struct {
	mu     sync.Mutex
	source *transfer.Source
	offset int64
}

func (m *Manager) DownloadFiles(ctx context.Context, c channel.Caller, r *pb.DownloadFilesRequest, budget int64) (*pb.DownloadFilesResponse, error) {
	limit := chunkLimit(budget)
	if limit == 0 {
		return nil, errors.New("message budget too small")
	}
	if o := r.Open; o != nil {
		if !filepath.IsAbs(o.Path) || r.Id != "" || r.Abort || r.Offset != 0 {
			return nil, errors.New("invalid download parameters")
		}
		src, err := transfer.Prepare(ctx, o, nil)
		if err != nil {
			return nil, err
		}
		res := &pb.DownloadFilesResponse{Size: src.Size, Directory: src.Directory, Executable: src.Executable, Files: src.Files}
		if o.DryRun {
			return res, src.Close()
		}
		s, err := m.admit(c, &download{source: src}, func() { _ = src.Close() })
		if err != nil {
			_ = src.Close()
			return nil, err
		}
		res.Id = s.id
		return res, nil
	}
	s, d, err := lookup[download](m, c, r.Id)
	if err != nil {
		return nil, err
	}
	if r.Abort {
		m.retire(s, 0)
		return &pb.DownloadFilesResponse{}, nil
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.offset != r.Offset {
		return nil, errors.New("invalid download offset")
	}
	buf := make([]byte, min(int64(limit), d.source.Size-d.offset))
	if _, err = io.ReadFull(d.source.File, buf); err != nil {
		return nil, err
	}
	d.offset += int64(len(buf))
	res := &pb.DownloadFilesResponse{Chunk: buf, Eof: d.offset == d.source.Size}
	if res.Eof {
		m.retire(s, 0)
	}
	return res, nil
}
