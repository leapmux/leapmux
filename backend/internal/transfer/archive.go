package transfer

import (
	"archive/tar"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
)

func (s *Source) capture(opts *pb.TransferOptions, out io.Writer) error {
	root, name, err := parent(opts.Path, false, false)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	info, err := root.Lstat(name)
	if err != nil {
		return err
	}
	s.Directory = info.IsDir()
	if !s.Directory {
		s.Executable = info.Mode()&0100 != 0
		return copyRegular(root, name, info, out)
	}
	if !opts.Recursive {
		return errors.New("pass --recursive to transfer a directory")
	}
	dir, err := root.OpenRoot(name)
	if err != nil {
		return err
	}
	defer func() { _ = dir.Close() }()
	tw := tar.NewWriter(out)
	dirs := map[string]fs.FileInfo{".": info}
	s.Files = 0
	err = fs.WalkDir(dir.FS(), ".", func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil || path == "." {
			return walkErr
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		if !info.IsDir() && !info.Mode().IsRegular() {
			return fmt.Errorf("unsupported entry %q", path)
		}
		s.Files++
		if s.Files > maxEntries {
			return errors.New("too many directory entries")
		}
		h, err := tar.FileInfoHeader(info, "")
		if err != nil {
			return err
		}
		h.Name = path
		if err = tw.WriteHeader(h); err != nil {
			return err
		}
		if info.IsDir() {
			dirs[filepath.FromSlash(path)] = info
			return nil
		}
		return copyRegular(dir, filepath.FromSlash(path), info, tw)
	})
	if err != nil {
		return err
	}
	for path, old := range dirs {
		now, err := dir.Lstat(path)
		if err != nil || !unchanged(old, now) {
			return errors.New("directory changed during capture")
		}
	}
	return tw.Close()
}

func unchanged(old, now fs.FileInfo) bool {
	return os.SameFile(old, now) && old.Size() == now.Size() && old.Mode() == now.Mode() && old.ModTime().Equal(now.ModTime())
}

func copyRegular(root *os.Root, name string, before fs.FileInfo, out io.Writer) error {
	if !before.Mode().IsRegular() || before.Size() > MaxBytes {
		return fmt.Errorf("unsupported file %q", name)
	}
	f, err := root.Open(name)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	actual, err := f.Stat()
	if err != nil || !unchanged(before, actual) {
		return errors.New("file changed before capture")
	}
	if _, err = io.CopyN(out, f, before.Size()); err != nil {
		return err
	}
	after, err := root.Lstat(name)
	if err != nil || !unchanged(before, after) {
		return errors.New("file changed during capture")
	}
	return nil
}

func extract(ctx context.Context, root *os.Root, in io.Reader) (int64, error) {
	reader := tar.NewReader(in)
	remaining := MaxBytes
	seen := map[string]bool{}
	for {
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		h, err := reader.Next()
		if errors.Is(err, io.EOF) {
			return int64(len(seen)), nil
		}
		if err != nil {
			return 0, err
		}
		name, err := filepath.Localize(h.Name)
		key := strings.ToLower(h.Name)
		if err != nil || name == "." || seen[key] || len(seen) >= maxEntries || h.Size < 0 || h.Size > remaining {
			return 0, errors.New("invalid or oversized archive entry")
		}
		for k := range h.PAXRecords {
			if strings.HasPrefix(k, "GNU.sparse") {
				return 0, errors.New("sparse files are unsupported")
			}
		}
		remaining -= h.Size
		seen[key] = true
		switch h.Typeflag {
		case tar.TypeDir:
			err = root.Mkdir(name, 0700)
		case tar.TypeReg:
			err = writeFile(ctx, root, name, reader, h.Mode&0100 != 0)
		default:
			return 0, errors.New("unsupported archive entry")
		}
		if err != nil {
			return 0, err
		}
	}
}
