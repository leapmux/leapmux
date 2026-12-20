// Package transfer prepares immutable payloads and publishes them at exact destinations.
package transfer

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/util/useronly"
)

const MaxBytes int64 = 2 << 30
const maxEntries = 100000

type Source struct {
	File                  *os.File
	Size, Files           int64
	Directory, Executable bool
}

func (s *Source) Close() error { return s.File.Close() }

// NewSpool removes the directory entry before writing any payload. The OS
// releases the data when the last handle closes, including on process exit.
// useronly.CreateTemp shares deletion on Windows.
func NewSpool() (*os.File, error) {
	file, err := useronly.CreateTemp(os.TempDir(), "leapmux-transfer-*")
	if err != nil {
		return nil, err
	}
	if err := os.Remove(file.Name()); err != nil {
		return nil, errors.Join(err, file.Close(), os.Remove(file.Name()))
	}
	return file, nil
}

type limitedWriter struct {
	ctx       context.Context
	dst       io.Writer
	remaining int64
}

func (w *limitedWriter) Write(p []byte) (int, error) {
	if err := w.ctx.Err(); err != nil {
		return 0, err
	}
	if int64(len(p)) > w.remaining {
		return 0, errors.New("transfer exceeds the size limit")
	}
	n, err := w.dst.Write(p)
	w.remaining -= int64(n)
	return n, err
}

func Prepare(ctx context.Context, opts *pb.TransferOptions, stdin io.Reader) (*Source, error) {
	file, err := NewSpool()
	if err != nil {
		return nil, err
	}
	src := &Source{File: file, Files: 1}
	success := false
	defer func() {
		if !success {
			_ = src.Close()
		}
	}()
	out := &limitedWriter{ctx, file, MaxBytes}
	if opts.Path == "-" && stdin != nil {
		_, err = io.Copy(out, stdin)
	} else {
		err = src.capture(opts, out)
	}
	if err != nil {
		return nil, err
	}
	src.Size = MaxBytes - out.remaining
	if _, err = file.Seek(0, io.SeekStart); err != nil {
		return nil, err
	}
	success = true
	return src, nil
}

// openTransferParent pins the parent of the first missing component or the
// selected entry. It returns the remaining path relative to that directory.
func openTransferParent(path string, allowMissing bool) (*os.Root, string, error) {
	if path == "" || strings.ContainsRune(path, 0) {
		return nil, "", errors.New("invalid file path")
	}
	for _, part := range strings.Split(filepath.ToSlash(path), "/") {
		if part == ".." {
			return nil, "", errors.New("parent traversal is not allowed")
		}
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, "", err
	}
	dir, name := filepath.Split(abs)
	if name == "" || !filepath.IsLocal(name) {
		return nil, "", errors.New("select a file or directory below the filesystem root")
	}
	prefix := filepath.VolumeName(dir) + string(filepath.Separator)
	root, err := os.OpenRoot(prefix)
	if err != nil {
		return nil, "", err
	}
	components := strings.Split(strings.TrimPrefix(abs, prefix), string(filepath.Separator))
	for i, part := range components[:len(components)-1] {
		info, err := root.Lstat(part)
		if errors.Is(err, fs.ErrNotExist) && allowMissing {
			return root, filepath.Join(components[i:]...), nil
		}
		if err == nil && !info.IsDir() {
			err = fmt.Errorf("expected a directory at %q", part)
		}
		if err != nil {
			_ = root.Close()
			return nil, "", err
		}
		next, err := root.OpenRoot(part)
		_ = root.Close()
		if err != nil {
			return nil, "", err
		}
		actual, err := next.Stat(".")
		if err != nil || !os.SameFile(info, actual) {
			_ = next.Close()
			return nil, "", errors.New("directory changed during transfer")
		}
		root = next
	}
	return root, name, nil
}

func reopenTransferParent(root *os.Root, name string) (*os.Root, error) {
	pinned, err := root.Stat(".")
	if err != nil {
		return nil, err
	}
	current, _, err := openTransferParent(filepath.Join(root.Name(), name), false)
	if err != nil {
		return nil, err
	}
	info, err := current.Stat(".")
	if err != nil {
		_ = current.Close()
		return nil, err
	}
	if !os.SameFile(pinned, info) {
		_ = current.Close()
		return nil, errors.New("directory identity changed")
	}
	return current, nil
}

func existing(root *os.Root, name string, o *pb.TransferOptions) (fs.FileInfo, error) {
	info, err := root.Lstat(name)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !o.Overwrite || o.Directory || !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%q: %w", o.Path, fs.ErrExist)
	}
	return info, nil
}

func Publish(ctx context.Context, o *pb.TransferOptions, in io.Reader) (int64, error) {
	return publish(ctx, o, in, renameStaged)
}

func publish(ctx context.Context, o *pb.TransferOptions, in io.Reader, rename func(*os.Root, string, string, bool) error) (int64, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	if o.Size < 0 || o.Size > MaxBytes || o.Directory && !o.Recursive {
		return 0, errors.New("invalid transfer size or directory mode")
	}
	root, relativePath, err := openTransferParent(o.Path, o.Mkdir)
	if err != nil {
		return 0, err
	}
	defer func() { _ = root.Close() }()
	name, suffix, missingParents := strings.Cut(relativePath, string(filepath.Separator))
	var old fs.FileInfo
	if !missingParents {
		old, err = existing(root, name, o)
	}
	if err != nil || o.DryRun {
		return 0, err
	}

	tmp := ".leapmux-" + rand.Text()
	stage := tmp
	if missingParents || o.Directory {
		if err := root.Mkdir(tmp, 0700); err != nil {
			return 0, err
		}
		defer func() { _ = root.RemoveAll(tmp) }()
	}
	if missingParents {
		// Publish all missing parents and the payload in one exclusive rename.
		stage = filepath.Join(tmp, suffix)
		if err := root.MkdirAll(filepath.Dir(stage), 0700); err != nil {
			return 0, err
		}
		if o.Directory {
			if err := root.Mkdir(stage, 0700); err != nil {
				return 0, err
			}
		}
	}

	var count int64
	reader := &io.LimitedReader{R: in, N: o.Size}
	if o.Directory {
		sub, err := root.OpenRoot(stage)
		if err != nil {
			return 0, err
		}
		count, err = extract(ctx, sub, reader)
		_ = sub.Close()
		if err != nil {
			return 0, err
		}
	} else {
		if err := writeFile(ctx, root, stage, reader, o.Executable); err != nil {
			return 0, err
		}
		if !missingParents {
			defer func() { _ = root.Remove(tmp) }()
		}
		count = 1
	}
	if reader.N != 0 {
		return 0, io.ErrUnexpectedEOF
	}
	current, err := reopenTransferParent(root, name)
	if err != nil {
		return 0, fmt.Errorf("destination directory changed: %w", err)
	}
	_ = current.Close()
	if old != nil {
		now, checkErr := existing(root, name, o)
		if checkErr != nil || now == nil || !os.SameFile(old, now) {
			return 0, errors.New("destination changed")
		}
	}
	if err = ctx.Err(); err != nil {
		return 0, err
	}
	if err := rename(root, tmp, name, old != nil); err != nil {
		return 0, err
	}
	// Only the pinned directory can receive the rename. If another
	// process moved it, do not delete the published file or retry.
	current, err = reopenTransferParent(root, name)
	if err != nil {
		return count, fmt.Errorf("published in the original directory, but the destination directory changed: %w", err)
	}
	return count, current.Close()
}

func renameStaged(root *os.Root, stage, name string, replace bool) error {
	if replace {
		return root.Rename(stage, name)
	}
	return publishNew(root, stage, name)
}

func writeFile(ctx context.Context, root *os.Root, name string, in io.Reader, executable bool) error {
	mode := fs.FileMode(0600)
	if executable {
		mode = 0700
	}
	f, err := root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
	if err != nil {
		return err
	}
	_, err = io.Copy(&limitedWriter{ctx, f, MaxBytes}, in)
	err = errors.Join(err, f.Close())
	if err != nil {
		_ = root.Remove(name)
	}
	return err
}
