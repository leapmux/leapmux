package transfer

import (
	"archive/tar"
	"bytes"
	"context"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/stretchr/testify/require"
)

func TestTransfer(t *testing.T) {
	t.Parallel()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	ctx := t.Context()
	data := []byte{0, 255, '\n'}
	name := filepath.Join(dir, "input")
	require.NoError(t, os.WriteFile(name, data, 0600))
	for _, isDir := range []bool{true, false} {
		path := name
		if isDir {
			path = filepath.Join(dir, "tree")
			require.NoError(t, os.MkdirAll(filepath.Join(path, "empty"), 0700))
			require.NoError(t, os.WriteFile(filepath.Join(path, "input"), data, 0600))
		}
		src, err := Prepare(ctx, &pb.TransferOptions{Path: path, Recursive: true}, nil)
		require.NoError(t, err)
		dest := &pb.TransferOptions{Path: path + ".copy", Size: src.Size, Directory: src.Directory, Recursive: true}
		count, err := Publish(ctx, dest, src.File)
		require.NoError(t, err)
		require.Equal(t, src.Files, count)
		_, err = Publish(ctx, dest, src.File)
		require.ErrorIs(t, err, fs.ErrExist)
		require.NoError(t, src.Close())
		output := dest.Path
		if isDir {
			require.DirExists(t, filepath.Join(output, "empty"))
			output = filepath.Join(output, "input")
		}
		b, err := os.ReadFile(output)
		require.NoError(t, err)
		require.Equal(t, data, b)
	}
	o := &pb.TransferOptions{Path: name, Overwrite: true, Size: 5}
	_, err = Publish(ctx, o, bytes.NewReader(data))
	require.ErrorIs(t, err, io.ErrUnexpectedEOF)
	b, err := os.ReadFile(name)
	require.NoError(t, err)
	require.Equal(t, data, b)
	o.Size = 0
	_, err = Publish(ctx, o, strings.NewReader(""))
	require.NoError(t, err)
	b, err = os.ReadFile(name)
	require.NoError(t, err)
	require.Empty(t, b)
	o.Path = filepath.Join(dir, "missing", "child")
	_, err = Publish(ctx, o, strings.NewReader(""))
	require.ErrorIs(t, err, fs.ErrNotExist)
	o.Mkdir = true
	o.DryRun = true
	_, err = Publish(ctx, o, nil)
	require.NoError(t, err)
	require.NoDirExists(t, filepath.Dir(o.Path))
	o.DryRun = false
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	_, err = Publish(cancelled, o, strings.NewReader(""))
	require.ErrorIs(t, err, context.Canceled)
	require.NoFileExists(t, o.Path)
	o.Overwrite = false
	results := make(chan error, 2)
	for range 2 {
		go func() { _, err := Publish(ctx, o, strings.NewReader("")); results <- err }()
	}
	one, two := <-results, <-results
	if one != nil {
		one, two = two, one
	}
	require.NoError(t, one)
	require.ErrorIs(t, two, fs.ErrExist)
	for _, h := range []*tar.Header{{Name: "../outside"}, {Name: "huge", Size: MaxBytes + 1}, {Name: "link", Typeflag: tar.TypeSymlink, Linkname: "outside"}, {Name: "pipe", Typeflag: tar.TypeFifo}} {
		var buf bytes.Buffer
		tw := tar.NewWriter(&buf)
		require.NoError(t, tw.WriteHeader(h))
		out := filepath.Join(dir, "rejected")
		_, err = Publish(ctx, &pb.TransferOptions{Path: out, Directory: true, Recursive: true, Size: int64(buf.Len())}, &buf)
		require.Error(t, err)
		require.NoDirExists(t, out)
	}
	if runtime.GOOS != "windows" {
		link := filepath.Join(dir, "link")
		require.NoError(t, os.Symlink(filepath.Join(dir, "missing"), link))
		_, err = Prepare(ctx, &pb.TransferOptions{Path: link, Recursive: true}, nil)
		require.Error(t, err)
		_, err = Publish(ctx, &pb.TransferOptions{Path: filepath.Join(link, "child"), Overwrite: true}, strings.NewReader(""))
		require.Error(t, err)
	}
}

type beforeRead func()

func (f beforeRead) Read([]byte) (int, error) { f(); return 0, io.EOF }
func TestTransferParent(t *testing.T) {
	t.Parallel()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	parentDir := filepath.Join(dir, "parent")
	require.NoError(t, os.Mkdir(parentDir, 0700))
	dest := filepath.Join(parentDir, "out")
	_, err = Publish(t.Context(), &pb.TransferOptions{Path: dest, Size: 1}, io.MultiReader(beforeRead(func() {
		err := os.Rename(parentDir, parentDir+".old")
		if runtime.GOOS == "windows" {
			require.Error(t, err)
			return
		}
		require.NoError(t, err)
		require.NoError(t, os.Mkdir(parentDir, 0700))
	}), strings.NewReader("x")))
	if runtime.GOOS == "windows" {
		require.NoError(t, err)
		return
	}
	require.Error(t, err)
	require.NoFileExists(t, dest)
}

func TestTransferUnchangedTarget(t *testing.T) {
	t.Parallel()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	file := filepath.Join(dir, "existing")
	require.NoError(t, os.WriteFile(file, []byte("before"), 0600))
	_, err = Publish(t.Context(), &pb.TransferOptions{Path: file, Overwrite: true, Size: 1}, io.MultiReader(beforeRead(func() {
		require.NoError(t, os.Rename(file, file+".original"))
		require.NoError(t, os.WriteFile(file, []byte("concurrent writer"), 0600))
	}), strings.NewReader("x")))
	require.ErrorContains(t, err, "destination changed")
	b, err := os.ReadFile(file)
	require.NoError(t, err)
	require.Equal(t, "concurrent writer", string(b))
	copy := filepath.Join(dir, "copy")
	_, err = Publish(t.Context(), &pb.TransferOptions{Path: copy, Executable: true, Size: 1}, strings.NewReader("x"))
	require.NoError(t, err)
	source, err := Prepare(t.Context(), &pb.TransferOptions{Path: copy, Recursive: true}, nil)
	require.NoError(t, err)
	require.False(t, source.Directory)
	if runtime.GOOS != "windows" {
		require.True(t, source.Executable)
	}
	require.NoError(t, source.Close())
}
