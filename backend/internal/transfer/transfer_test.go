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
	"time"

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

		outside := filepath.Join(dir, "outside")
		require.NoError(t, os.Mkdir(outside, 0700))
		tree := filepath.Join(dir, "tree")
		escape := filepath.Join(tree, "escape")
		require.NoError(t, os.Symlink(outside, escape))
		_, err = Prepare(ctx, &pb.TransferOptions{Path: tree, Recursive: true}, nil)
		require.ErrorContains(t, err, "escape")
		_, err = Publish(ctx, &pb.TransferOptions{Path: filepath.Join(escape, "child")}, strings.NewReader(""))
		require.Error(t, err)
		require.NoFileExists(t, filepath.Join(outside, "child"))
	}
}

func TestTransferConcurrentPublication(t *testing.T) {
	t.Parallel()
	parentDir, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	dest := filepath.Join(parentDir, "out")
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	ready := make(chan struct{}, 2)
	start := make(chan struct{})
	type result struct {
		content string
		err     error
	}
	results := make(chan result, 2)
	for _, content := range []string{"first publisher", "second publisher"} {
		go func() {
			_, err := publish(ctx, &pb.TransferOptions{Path: dest, Size: int64(len(content))}, strings.NewReader(content),
				func(root *os.Root, stage, name string, replace bool) error {
					ready <- struct{}{}
					select {
					case <-start:
						return renameStaged(root, stage, name, replace)
					case <-ctx.Done():
						return ctx.Err()
					}
				})
			results <- result{content, err}
		}()
	}
	for range 2 {
		select {
		case <-ready:
		case early := <-results:
			t.Fatalf("publisher returned before the rename: %v", early.err)
		case <-ctx.Done():
			t.Fatal("publishers did not reach the rename")
		}
	}
	close(start)
	winner, loser := <-results, <-results
	if winner.err != nil {
		winner, loser = loser, winner
	}
	require.NoError(t, winner.err)
	require.ErrorIs(t, loser.err, fs.ErrExist)
	data, err := os.ReadFile(dest)
	require.NoError(t, err)
	require.Equal(t, winner.content, string(data))
}

type beforeRead func()

func (f beforeRead) Read([]byte) (int, error) { f(); return 0, io.EOF }
func TestTransferMissingParents(t *testing.T) {
	t.Parallel()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	t.Run("truncated file", func(t *testing.T) {
		missing := filepath.Join(dir, "truncated")
		opts := &pb.TransferOptions{Path: filepath.Join(missing, "nested", "out"), Mkdir: true, Size: 1}
		_, err := Publish(t.Context(), opts, strings.NewReader(""))
		require.ErrorIs(t, err, io.ErrUnexpectedEOF)
		require.NoDirExists(t, missing)
	})
	t.Run("cancelled file", func(t *testing.T) {
		missing := filepath.Join(dir, "cancelled")
		opts := &pb.TransferOptions{Path: filepath.Join(missing, "nested", "out"), Mkdir: true, Size: 1}
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		_, err := Publish(ctx, opts, io.MultiReader(beforeRead(cancel), strings.NewReader("x")))
		require.ErrorIs(t, err, context.Canceled)
		require.NoDirExists(t, missing)
	})
	for _, tc := range []struct {
		name    string
		content string
		err     error
	}{
		{"truncated with concurrent writer", "", io.ErrUnexpectedEOF},
		{"complete with concurrent writer", "x", fs.ErrExist},
	} {
		t.Run(tc.name, func(t *testing.T) {
			missing := filepath.Join(dir, tc.name)
			parent := filepath.Join(missing, "nested")
			opts := &pb.TransferOptions{Path: filepath.Join(parent, "out"), Mkdir: true, Size: 1}
			concurrentFile := filepath.Join(parent, "other")
			_, err := Publish(t.Context(), opts, io.MultiReader(beforeRead(func() {
				require.NoDirExists(t, missing)
				require.NoError(t, os.MkdirAll(parent, 0700))
				require.NoError(t, os.WriteFile(concurrentFile, []byte("other"), 0600))
			}), strings.NewReader(tc.content)))
			require.ErrorIs(t, err, tc.err)
			require.NoFileExists(t, opts.Path)
			data, err := os.ReadFile(concurrentFile)
			require.NoError(t, err)
			require.Equal(t, "other", string(data))
		})
	}
	for _, tc := range []struct {
		name      string
		directory bool
	}{
		{"complete file", false},
		{"complete directory", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dest := filepath.Join(dir, tc.name, "nested", "out")
			content := []byte("x")
			if tc.directory {
				var archive bytes.Buffer
				tw := tar.NewWriter(&archive)
				require.NoError(t, tw.WriteHeader(&tar.Header{Name: "entry", Size: 1}))
				_, err := tw.Write(content)
				require.NoError(t, err)
				require.NoError(t, tw.Close())
				content = archive.Bytes()
			}
			opts := &pb.TransferOptions{Path: dest, Mkdir: true, Size: int64(len(content)), Directory: tc.directory, Recursive: tc.directory}
			count, err := Publish(t.Context(), opts, bytes.NewReader(content))
			require.NoError(t, err)
			require.EqualValues(t, 1, count)
			if tc.directory {
				dest = filepath.Join(dest, "entry")
			}
			data, err := os.ReadFile(dest)
			require.NoError(t, err)
			require.Equal(t, "x", string(data))
		})
	}
	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	require.Len(t, entries, 4, "leftover staging data")
}

func TestTransferParent(t *testing.T) {
	t.Parallel()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	parentDir := filepath.Join(dir, "parent")
	require.NoError(t, os.Mkdir(parentDir, 0700))
	dest := filepath.Join(parentDir, "out")
	moved := false
	_, err = Publish(t.Context(), &pb.TransferOptions{Path: dest, Size: 1}, io.MultiReader(beforeRead(func() {
		err := os.Rename(parentDir, parentDir+".old")
		if runtime.GOOS == "windows" && err != nil {
			return
		}
		require.NoError(t, err)
		moved = true
		require.NoError(t, os.Mkdir(parentDir, 0700))
	}), strings.NewReader("x")))
	if !moved {
		require.NoError(t, err)
		require.NoError(t, os.Rename(parentDir, parentDir+".unlocked"))
		return
	}
	require.ErrorContains(t, err, "destination directory changed")
	require.NoFileExists(t, dest)
	require.NoFileExists(t, filepath.Join(parentDir+".old", "out"))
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

type captureWriter func([]byte) (int, error)

func (f captureWriter) Write(p []byte) (int, error) { return f(p) }

func TestTransferCaptureRechecksEarlierFile(t *testing.T) {
	t.Parallel()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	first := filepath.Join(dir, "a")
	require.NoError(t, os.WriteFile(first, []byte("first content"), 0600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "b"), []byte("second content"), 0600))
	changed := false
	writer := captureWriter(func(p []byte) (int, error) {
		if bytes.Equal(p, []byte("second content")) {
			require.NoError(t, os.WriteFile(first, []byte("different size"), 0600))
			changed = true
		}
		return len(p), nil
	})
	err = (&Source{}).capture(&pb.TransferOptions{Path: dir, Recursive: true}, writer)
	require.True(t, changed)
	require.ErrorContains(t, err, "a")
}

func TestTransferCaptureRechecksSourcePath(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		change func(*testing.T, string, string) error
	}{
		{"replace source", func(t *testing.T, _, source string) error {
			if err := os.Rename(source, source+".moved"); err != nil {
				return err
			}
			require.NoError(t, os.Mkdir(source, 0700))
			return nil
		}},
		{"replace ancestor", func(t *testing.T, ancestor, source string) error {
			if err := os.Rename(ancestor, ancestor+".moved"); err != nil {
				return err
			}
			require.NoError(t, os.MkdirAll(filepath.Dir(source), 0700))
			// The selected name still identifies the same tree, but its parent changed.
			require.NoError(t, os.Rename(filepath.Join(ancestor+".moved", "parent", "source"), source))
			return nil
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir, err := filepath.EvalSymlinks(t.TempDir())
			require.NoError(t, err)
			ancestor := filepath.Join(dir, "ancestor")
			source := filepath.Join(ancestor, "parent", "source")
			require.NoError(t, os.MkdirAll(source, 0700))
			content := []byte("source file body")
			require.NoError(t, os.WriteFile(filepath.Join(source, "entry"), content, 0600))
			var changed bool
			var moveErr error
			writer := captureWriter(func(p []byte) (int, error) {
				if bytes.Equal(p, content) {
					moveErr = tc.change(t, ancestor, source)
					changed = true
				}
				return len(p), nil
			})
			err = (&Source{}).capture(&pb.TransferOptions{Path: source, Recursive: true}, writer)
			require.True(t, changed)
			if runtime.GOOS == "windows" && moveErr != nil {
				require.NoError(t, err)
				require.NoError(t, tc.change(t, ancestor, source))
				return
			}
			require.NoError(t, moveErr)
			require.ErrorContains(t, err, "changed during capture")
		})
	}
}

func TestTransferArchiveNameCollisions(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		first  string
		second string
	}{
		{"ASCII case", "Readme", "README"},
		{"Unicode case fold", "Σ", "ς"},
		{"Unicode normalization", "é", "e\u0301"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Run("extract", func(t *testing.T) {
				dir, err := filepath.EvalSymlinks(t.TempDir())
				require.NoError(t, err)
				var archive bytes.Buffer
				w := tar.NewWriter(&archive)
				require.NoError(t, w.WriteHeader(&tar.Header{Name: tc.first}))
				require.NoError(t, w.WriteHeader(&tar.Header{Name: tc.second}))
				require.NoError(t, w.Close())
				out := filepath.Join(dir, "out")
				_, err = Publish(t.Context(), &pb.TransferOptions{
					Path: out, Directory: true, Recursive: true, Size: int64(archive.Len()),
				}, &archive)
				require.ErrorContains(t, err, "collid")
				require.NoDirExists(t, out)
			})
			t.Run("capture", func(t *testing.T) {
				dir, err := filepath.EvalSymlinks(t.TempDir())
				require.NoError(t, err)
				require.NoError(t, os.WriteFile(filepath.Join(dir, tc.first), nil, 0600))
				require.NoError(t, os.WriteFile(filepath.Join(dir, tc.second), nil, 0600))
				entries, err := os.ReadDir(dir)
				require.NoError(t, err)
				if len(entries) != 2 {
					t.Skip("filesystem treats both names as the same entry")
				}
				for _, dry := range []bool{true, false} {
					src, err := Prepare(t.Context(), &pb.TransferOptions{Path: dir, Recursive: true, DryRun: dry}, nil)
					if src != nil {
						t.Cleanup(func() { require.NoError(t, src.Close()) })
					}
					require.ErrorContains(t, err, "collid")
				}
			})
		})
	}
}

func TestTransferTruncatedTar(t *testing.T) {
	t.Parallel()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	var buf bytes.Buffer
	w := tar.NewWriter(&buf)
	require.NoError(t, w.WriteHeader(&tar.Header{Name: "entry", Size: 1}))
	_, err = w.Write([]byte("x"))
	require.NoError(t, err)
	require.NoError(t, w.Close())
	for _, tc := range []struct {
		name string
		size int
	}{
		{"empty stream", 0},
		{"no end blocks", buf.Len() - 1024},
		{"one end block", buf.Len() - 512},
		{"partial last block", buf.Len() - 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out := filepath.Join(dir, tc.name)
			_, err := Publish(t.Context(), &pb.TransferOptions{
				Path: out, Directory: true, Recursive: true, Size: int64(tc.size),
			}, bytes.NewReader(buf.Bytes()[:tc.size]))
			require.ErrorIs(t, err, io.ErrUnexpectedEOF)
			require.NoDirExists(t, out)
		})
	}
}

func TestTransferRejectsOversizedHeaderBeforeStagingEntry(t *testing.T) {
	t.Parallel()
	var archive bytes.Buffer
	w := tar.NewWriter(&archive)
	require.NoError(t, w.WriteHeader(&tar.Header{Name: "huge", Size: MaxBytes + 1}))
	path := t.TempDir()
	oldTime := time.Unix(123456, 0)
	require.NoError(t, os.Chtimes(path, oldTime, oldTime))
	dir, err := os.OpenRoot(path)
	require.NoError(t, err)
	defer func() { require.NoError(t, dir.Close()) }()
	before, err := dir.Stat(".")
	require.NoError(t, err)
	body := beforeRead(func() { t.Error("read the body of an oversized entry") })
	_, err = extract(t.Context(), dir, io.MultiReader(&archive, body))
	require.ErrorContains(t, err, "oversized archive entry")
	_, err = dir.Lstat("huge")
	require.ErrorIs(t, err, fs.ErrNotExist)
	after, err := dir.Stat(".")
	require.NoError(t, err)
	require.True(t, before.ModTime().Equal(after.ModTime()), "created a staged entry for an oversized file")
}

func TestTransferRejectsNonportableArchivePaths(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"sub/aux.txt", "file:stream", "sub./file", "dir/\\root", "sub/trailing "} {
		_, err := (archiveNames{}).add(name)
		require.ErrorContains(t, err, "invalid archive entry")
	}
}

func TestTransferParentMovesAfterCheck(t *testing.T) {
	t.Parallel()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	for _, directory := range []bool{false, true} {
		var content []byte
		if directory {
			var archive bytes.Buffer
			w := tar.NewWriter(&archive)
			require.NoError(t, w.WriteHeader(&tar.Header{Name: "entry", Size: 1}))
			_, err := w.Write([]byte("x"))
			require.NoError(t, err)
			require.NoError(t, w.Close())
			content = archive.Bytes()
		} else {
			content = []byte("x")
		}
		parentDir, err := os.MkdirTemp(dir, "parent-")
		require.NoError(t, err)
		dest := filepath.Join(parentDir, "out")
		moved := parentDir + ".old"
		moveSucceeded := false
		_, err = publish(t.Context(), &pb.TransferOptions{
			Path: dest, Size: int64(len(content)), Directory: directory, Recursive: directory,
		}, bytes.NewReader(content), func(root *os.Root, stage, name string, replace bool) error {
			err := os.Rename(parentDir, moved)
			if runtime.GOOS == "windows" && err != nil {
				return renameStaged(root, stage, name, replace)
			}
			require.NoError(t, err)
			moveSucceeded = true
			require.NoError(t, os.Mkdir(parentDir, 0700))
			return renameStaged(root, stage, name, replace)
		})
		if moveSucceeded {
			require.ErrorContains(t, err, "published")
			_, err = os.Lstat(dest)
			require.ErrorIs(t, err, fs.ErrNotExist)
		} else {
			require.NoError(t, err)
			require.NoError(t, os.Rename(parentDir, moved))
		}
		published := filepath.Join(moved, "out")
		if directory {
			published = filepath.Join(published, "entry")
		}
		data, err := os.ReadFile(published)
		require.NoError(t, err)
		require.Equal(t, "x", string(data))
	}
}

func TestTransferOverwritesSubstitutedLinkWithoutFollowingIt(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("requires symlink creation without Windows privileges")
	}
	dir, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	outside := filepath.Join(dir, "outside")
	dest := filepath.Join(dir, "out")
	require.NoError(t, os.WriteFile(outside, []byte("keep"), 0600))
	require.NoError(t, os.WriteFile(dest, []byte("original"), 0600))
	_, err = publish(t.Context(), &pb.TransferOptions{Path: dest, Overwrite: true, Size: 1}, strings.NewReader("x"),
		func(root *os.Root, stage, name string, replace bool) error {
			require.True(t, replace)
			require.NoError(t, root.Remove(name))
			require.NoError(t, root.Symlink(outside, name))
			return renameStaged(root, stage, name, replace)
		})
	require.NoError(t, err)
	info, err := os.Lstat(dest)
	require.NoError(t, err)
	require.True(t, info.Mode().IsRegular())
	data, err := os.ReadFile(dest)
	require.NoError(t, err)
	require.Equal(t, "x", string(data))
	data, err = os.ReadFile(outside)
	require.NoError(t, err)
	require.Equal(t, "keep", string(data))
}

// staleDirEntryFS wraps an fs.FS and returns stale ModTime values from
// DirEntry.Info(), matching Windows NTFS where FindFirstFile directory listings
// can lag behind a subdirectory's MFT record right after files are written.
type staleDirEntryFS struct {
	base fs.FS
}

func (f staleDirEntryFS) Open(name string) (fs.File, error) {
	return f.base.Open(name)
}

func (f staleDirEntryFS) ReadDir(name string) ([]fs.DirEntry, error) {
	entries, err := fs.ReadDir(f.base, name)
	if err != nil {
		return nil, err
	}
	out := make([]fs.DirEntry, len(entries))
	for i, entry := range entries {
		out[i] = staleDirEntry{DirEntry: entry}
	}
	return out, nil
}

type staleDirEntry struct {
	fs.DirEntry
}

func (e staleDirEntry) Info() (fs.FileInfo, error) {
	info, err := e.DirEntry.Info()
	if err != nil {
		return nil, err
	}
	return staleFileInfo{FileInfo: info}, nil
}

type staleFileInfo struct {
	fs.FileInfo
}

func (i staleFileInfo) ModTime() time.Time {
	return i.FileInfo.ModTime().Add(-5 * time.Second)
}

func TestTransferCaptureUsesLstatInsteadOfStaleDirEntryInfo(t *testing.T) {
	t.Parallel()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	src := filepath.Join(dir, "fresh")
	require.NoError(t, os.MkdirAll(filepath.Join(src, "sub1"), 0700))
	require.NoError(t, os.MkdirAll(filepath.Join(src, "sub2"), 0700))
	require.NoError(t, os.WriteFile(filepath.Join(src, "sub1", "a.txt"), []byte("alpha"), 0600))
	require.NoError(t, os.WriteFile(filepath.Join(src, "sub2", "b.txt"), []byte("beta"), 0600))

	root, err := os.OpenRoot(src)
	require.NoError(t, err)
	defer func() { _ = root.Close() }()
	rootInfo, err := root.Lstat(".")
	require.NoError(t, err)

	var archive bytes.Buffer
	files, err := captureDirectory(root, rootInfo, staleDirEntryFS{base: root.FS()}, &archive)
	require.NoError(t, err, "stale DirEntry.Info() ModTime must not cause a false change error when Lstat is unchanged")
	require.Equal(t, int64(4), files)

	// Confirm the archive round-trips cleanly.
	dst := filepath.Join(dir, "restored")
	count, err := Publish(t.Context(), &pb.TransferOptions{
		Path: dst, Directory: true, Recursive: true, Size: int64(archive.Len()),
	}, &archive)
	require.NoError(t, err)
	require.Equal(t, int64(4), count)
	gotA, err := os.ReadFile(filepath.Join(dst, "sub1", "a.txt"))
	require.NoError(t, err)
	require.Equal(t, "alpha", string(gotA))
	gotB, err := os.ReadFile(filepath.Join(dst, "sub2", "b.txt"))
	require.NoError(t, err)
	require.Equal(t, "beta", string(gotB))
}

func TestTransferCaptureRefusesLiveMutationOrLinkReplacement(t *testing.T) {
	t.Parallel()
	t.Run("subdirectory modified during capture", func(t *testing.T) {
		t.Parallel()
		dir, err := filepath.EvalSymlinks(t.TempDir())
		require.NoError(t, err)
		src := filepath.Join(dir, "fresh")
		sub1 := filepath.Join(src, "sub1")
		require.NoError(t, os.MkdirAll(sub1, 0700))
		body := []byte("capture-trigger-body")
		require.NoError(t, os.WriteFile(filepath.Join(sub1, "a.txt"), body, 0600))

		var mutated bool
		writer := captureWriter(func(p []byte) (int, error) {
			if !mutated && bytes.Equal(p, body) {
				mutated = true
				future := time.Now().Add(10 * time.Second)
				require.NoError(t, os.Chtimes(sub1, future, future))
			}
			return len(p), nil
		})
		err = (&Source{}).capture(&pb.TransferOptions{Path: src, Recursive: true}, writer)
		require.True(t, mutated)
		require.ErrorContains(t, err, `entry "sub1" changed during capture`)
	})

	t.Run("file replaced with symlink during capture", func(t *testing.T) {
		t.Parallel()
		if runtime.GOOS == "windows" {
			t.Skip("requires symlink creation without Windows privileges")
		}
		dir, err := filepath.EvalSymlinks(t.TempDir())
		require.NoError(t, err)
		src := filepath.Join(dir, "fresh")
		sub1 := filepath.Join(src, "sub1")
		require.NoError(t, os.MkdirAll(sub1, 0700))
		outside := filepath.Join(dir, "outside.txt")
		require.NoError(t, os.WriteFile(outside, []byte("secret"), 0600))
		target := filepath.Join(sub1, "a.txt")
		body := []byte("replace-with-symlink")
		require.NoError(t, os.WriteFile(target, body, 0600))

		var replaced bool
		writer := captureWriter(func(p []byte) (int, error) {
			if !replaced && bytes.Equal(p, body) {
				replaced = true
				require.NoError(t, os.Remove(target))
				require.NoError(t, os.Symlink(outside, target))
			}
			return len(p), nil
		})
		err = (&Source{}).capture(&pb.TransferOptions{Path: src, Recursive: true}, writer)
		require.True(t, replaced)
		require.ErrorContains(t, err, "changed during capture")
	})

	t.Run("subdirectory replaced with symlink during capture", func(t *testing.T) {
		t.Parallel()
		if runtime.GOOS == "windows" {
			t.Skip("requires symlink creation without Windows privileges")
		}
		dir, err := filepath.EvalSymlinks(t.TempDir())
		require.NoError(t, err)
		src := filepath.Join(dir, "fresh")
		sub1 := filepath.Join(src, "sub1")
		require.NoError(t, os.MkdirAll(sub1, 0700))
		outside := filepath.Join(dir, "outside-dir")
		require.NoError(t, os.MkdirAll(outside, 0700))
		body := []byte("replace-dir-with-symlink")
		require.NoError(t, os.WriteFile(filepath.Join(sub1, "a.txt"), body, 0600))

		var replaced bool
		writer := captureWriter(func(p []byte) (int, error) {
			if !replaced && bytes.Equal(p, body) {
				replaced = true
				require.NoError(t, os.RemoveAll(sub1))
				require.NoError(t, os.Symlink(outside, sub1))
			}
			return len(p), nil
		})
		err = (&Source{}).capture(&pb.TransferOptions{Path: src, Recursive: true}, writer)
		require.True(t, replaced)
		require.ErrorContains(t, err, "changed during capture")
	})
}
