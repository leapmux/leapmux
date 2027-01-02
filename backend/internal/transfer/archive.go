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
	"github.com/leapmux/leapmux/util/validate"
	"golang.org/x/text/cases"
	"golang.org/x/text/unicode/norm"
)

func (s *Source) capture(opts *pb.TransferOptions, out io.Writer) error {
	root, name, err := openTransferParent(opts.Path, false)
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
		if err := copyRegular(root, name, info, out); err != nil {
			return err
		}
		return checkSourcePath(root, name, info)
	}
	if !opts.Recursive {
		return errors.New("pass --recursive to transfer a directory")
	}
	dir, err := root.OpenRoot(name)
	if err != nil {
		return err
	}
	defer func() { _ = dir.Close() }()
	files, err := captureDirectory(dir, info, dir.FS(), out)
	if err != nil {
		return err
	}
	s.Files = files
	return checkSourcePath(root, name, info)
}

func captureDirectory(dir *os.Root, rootInfo fs.FileInfo, walkFS fs.FS, out io.Writer) (int64, error) {
	tw := tar.NewWriter(out)
	type observation struct {
		path string
		info fs.FileInfo
	}
	observed := []observation{{path: ".", info: rootInfo}}
	seen := archiveNames{}
	err := fs.WalkDir(walkFS, ".", func(path string, _ fs.DirEntry, walkErr error) error {
		if walkErr != nil || path == "." {
			return walkErr
		}
		name, err := seen.add(path)
		if err != nil {
			return err
		}
		// Read the entry directly through dir.Lstat rather than entry.Info(): on
		// Windows NTFS, FindFirstFile directory listings can lag behind a newly
		// written subdirectory's MFT record and disagree with the post-capture Lstat.
		info, err := dir.Lstat(name)
		if err != nil {
			return err
		}
		if !info.IsDir() && !info.Mode().IsRegular() {
			return fmt.Errorf("unsupported entry %q", path)
		}
		h, err := tar.FileInfoHeader(info, "")
		if err != nil {
			return err
		}
		h.Name = path
		if err = tw.WriteHeader(h); err != nil {
			return err
		}
		observed = append(observed, observation{path: name, info: info})
		if info.IsDir() {
			return nil
		}
		return copyRegular(dir, name, info, tw)
	})
	if err != nil {
		return 0, err
	}
	if err := tw.Close(); err != nil {
		return 0, err
	}
	for _, entry := range observed {
		now, err := dir.Lstat(entry.path)
		if err != nil || !unchanged(entry.info, now) {
			return 0, fmt.Errorf("entry %q changed during capture", entry.path)
		}
	}
	return int64(len(seen)), nil
}

func checkSourcePath(root *os.Root, name string, before fs.FileInfo) error {
	current, err := reopenTransferParent(root, name)
	if err != nil {
		return fmt.Errorf("source parent changed during capture: %w", err)
	}
	defer func() { _ = current.Close() }()
	actual, err := current.Lstat(name)
	if err != nil || !unchanged(before, actual) {
		return fmt.Errorf("source %q changed during capture", name)
	}
	return nil
}

func unchanged(old, now fs.FileInfo) bool {
	return os.SameFile(old, now) && old.Size() == now.Size() && old.Mode() == now.Mode() && old.ModTime().Equal(now.ModTime())
}

func copyRegular(root *os.Root, name string, before fs.FileInfo, out io.Writer) error {
	if !before.Mode().IsRegular() || before.Size() > MaxBytes {
		return fmt.Errorf("unsupported file %q", name)
	}
	f, err := root.OpenFile(name, os.O_RDONLY|captureFlags, 0)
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

type archiveNames map[string]string

// Fold is stateless and safe to use concurrently.
var archiveCaseFold = cases.Fold()

func (seen archiveNames) add(path string) (string, error) {
	name, err := filepath.Localize(path)
	if err != nil || name == "." || strings.ContainsAny(path, `\:<>"|?*`) ||
		strings.IndexFunc(path, func(c rune) bool { return c < ' ' }) >= 0 {
		return "", fmt.Errorf("invalid archive entry %q", path)
	}
	for component := range strings.SplitSeq(path, "/") {
		if strings.TrimRight(component, ". ") != component || validate.IsReservedDeviceName(component) {
			return "", fmt.Errorf("invalid archive entry %q", path)
		}
	}
	key := norm.NFD.String(archiveCaseFold.String(norm.NFD.String(path)))
	if previous, exists := seen[key]; exists {
		return "", fmt.Errorf("archive entry %q collides with %q", path, previous)
	}
	if len(seen) >= maxEntries {
		return "", errors.New("too many directory entries")
	}
	seen[key] = path
	return name, nil
}

type completeTarReader struct{ io.Reader }

// Only archive/tar can report a complete archive after reading two zero blocks.
func (r completeTarReader) Read(p []byte) (int, error) {
	n, err := r.Reader.Read(p)
	if err == io.EOF {
		return n, io.ErrUnexpectedEOF
	}
	return n, err
}

func extract(ctx context.Context, root *os.Root, in io.Reader) (int64, error) {
	reader := tar.NewReader(completeTarReader{in})
	remaining := MaxBytes
	seen := archiveNames{}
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
		if h.Size < 0 || h.Size > remaining {
			return 0, fmt.Errorf("oversized archive entry %q", h.Name)
		}
		name, err := seen.add(h.Name)
		if err != nil {
			return 0, err
		}
		for k := range h.PAXRecords {
			if strings.HasPrefix(k, "GNU.sparse") {
				return 0, errors.New("sparse files are unsupported")
			}
		}
		remaining -= h.Size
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
