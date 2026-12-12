package providerkit

import (
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"

	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/util/repopaths"
)

// An uploadBatch chooses paths before native input preparation. It owns no open handles.
type uploadBatch struct {
	root     string
	rootInfo os.FileInfo
	dir      string
	files    []uploadFile
}

type uploadFile struct {
	leaf string
	data []byte
}

type uploadEntry struct {
	leaf string
	info os.FileInfo
}

type uploadDirectory struct {
	uploadEntry
	handle *os.Root
}

func planUploadBatch(workingDir, category string, files []uploadFile) (uploadBatch, error) {
	if !filepath.IsAbs(workingDir) {
		return uploadBatch{}, errors.New("uploads require an absolute working directory")
	}
	base, ok := repopaths.Dir(workingDir)
	if !ok {
		return uploadBatch{}, fmt.Errorf("the upload working directory %q is unavailable", workingDir)
	}
	root := filepath.Dir(base)
	handle, err := os.OpenRoot(root)
	if err != nil {
		return uploadBatch{}, err
	}
	// On Windows a pathname stat can defer the file ID lookup until after the checkout moves.
	info, err := handle.Stat(".")
	if err = errors.Join(err, handle.Close()); err != nil {
		return uploadBatch{}, err
	}
	return uploadBatch{root: root, rootInfo: info, dir: filepath.Join(base, repopaths.CategoryUploads, category, id.Short()), files: files}, nil
}

func openUploadDirectory(parent *os.Root, leaf string, checked os.FileInfo) (uploadDirectory, error) {
	handle, err := parent.OpenRoot(leaf)
	if err != nil {
		return uploadDirectory{}, err
	}
	info, err := handle.Stat(".")
	if err == nil && (!info.IsDir() || !os.SameFile(info, checked)) {
		err = fmt.Errorf("upload directory identity changed for %q", leaf)
	}
	// OpenRoot can follow a new in-root link back to the same directory. Check the entry too.
	if err == nil {
		var entry os.FileInfo
		entry, err = parent.Lstat(leaf)
		if err == nil {
			err = checkUploadEntry(entry, uploadEntry{leaf, info}, "directory")
		}
	}
	if err != nil {
		return uploadDirectory{}, errors.Join(err, handle.Close())
	}
	return uploadDirectory{uploadEntry: uploadEntry{leaf, info}, handle: handle}, nil
}

func createUploadDirectory(parent *os.Root, leaf string, exclusive bool) (uploadDirectory, error) {
	err := parent.Mkdir(leaf, 0o700)
	if err != nil && (exclusive || !errors.Is(err, os.ErrExist)) {
		return uploadDirectory{}, err
	}
	checked, err := parent.Lstat(leaf)
	if err == nil && (!checked.IsDir() || checked.Mode()&os.ModeSymlink != 0) {
		err = fmt.Errorf("upload directory %q must be a directory without a symbolic link", leaf)
	}
	if err == nil {
		var opened uploadDirectory
		opened, err = openUploadDirectory(parent, leaf, checked)
		if err == nil {
			return opened, nil
		}
	}
	if exclusive {
		return uploadDirectory{}, fmt.Errorf("cannot establish ownership of upload batch %q for cleanup: %w", leaf, err)
	}
	return uploadDirectory{}, err
}

func (batch uploadBatch) writeUploadFiles() (err error) {
	if len(batch.files) == 0 {
		return nil
	}
	relative, err := filepath.Rel(batch.root, batch.dir)
	if err != nil || !filepath.IsLocal(relative) || relative == "." {
		return fmt.Errorf("invalid upload directory %q under %q", batch.dir, batch.root)
	}
	root, err := os.OpenRoot(batch.root)
	if err != nil {
		return err
	}
	var chain []uploadDirectory
	defer func() {
		for i := len(chain) - 1; i >= 0; i-- {
			err = errors.Join(err, chain[i].handle.Close())
		}
		err = errors.Join(err, root.Close())
	}()
	current, err := root.Stat(".")
	if err != nil {
		return err
	}
	if !os.SameFile(batch.rootInfo, current) {
		return fmt.Errorf("upload root identity changed for %q", batch.root)
	}
	parts := strings.Split(relative, string(filepath.Separator))
	parent := root
	for i, part := range parts {
		child, openErr := createUploadDirectory(parent, part, i == len(parts)-1)
		if openErr != nil {
			return fmt.Errorf("open upload directory %q: %w", part, openErr)
		}
		chain = append(chain, child)
		if i < len(parts)-1 {
			parent = child.handle
		}
	}
	dir := chain[len(chain)-1]
	created := make([]uploadEntry, 0, len(batch.files))
	defer func() {
		if err != nil {
			err = errors.Join(err, rollbackUpload(parent, dir, created))
		}
	}()
	for _, file := range batch.files {
		entry, writeErr := writeNewFile(dir.handle, file)
		if entry.info != nil {
			created = append(created, entry)
		}
		if writeErr != nil {
			return fmt.Errorf("write upload %q: %w", file.leaf, writeErr)
		}
	}
	if err := verifyUploadPaths(batch.root, batch.rootInfo, chain, created); err != nil {
		return err
	}
	if err := repopaths.EnsureExcludedIfInside(batch.dir); err != nil {
		slog.Warn("The Worker could not add the .leapmux directories to the Git exclude file.", "dir", batch.dir, "error", err)
	}
	// Waiting for the Git lock can leave time for a checkout move.
	return verifyUploadPaths(batch.root, batch.rootInfo, chain, created)
}

func writeNewFile(dir *os.Root, file uploadFile) (uploadEntry, error) {
	if !filepath.IsLocal(file.leaf) || filepath.Base(file.leaf) != file.leaf || file.leaf == "." {
		return uploadEntry{}, fmt.Errorf("invalid upload filename %q", file.leaf)
	}
	f, err := dir.OpenFile(file.leaf, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return uploadEntry{}, err
	}
	info, err := f.Stat()
	if err != nil {
		return uploadEntry{}, errors.Join(fmt.Errorf("cannot identify %q for cleanup: %w", file.leaf, err), f.Close())
	}
	_, err = f.Write(file.data)
	return uploadEntry{file.leaf, info}, errors.Join(err, f.Close())
}

func checkUploadEntry(info os.FileInfo, entry uploadEntry, kind string) error {
	if info.Mode()&os.ModeSymlink != 0 || !os.SameFile(info, entry.info) {
		return fmt.Errorf("upload %s identity changed for %q", kind, entry.leaf)
	}
	return nil
}

func verifyUploadPaths(root string, expected os.FileInfo, chain []uploadDirectory, files []uploadEntry) error {
	current, err := os.Stat(root)
	if err != nil {
		return err
	}
	if !os.SameFile(current, expected) {
		return fmt.Errorf("upload root identity changed for %q", root)
	}
	dir := root
	for _, opened := range chain {
		dir = filepath.Join(dir, opened.leaf)
		info, err := os.Lstat(dir)
		if err != nil {
			return err
		}
		if err := checkUploadEntry(info, opened.uploadEntry, "directory"); err != nil {
			return err
		}
	}
	for _, file := range files {
		info, err := os.Lstat(filepath.Join(dir, file.leaf))
		if err != nil {
			return err
		}
		if err := checkUploadEntry(info, file, "leaf"); err != nil {
			return err
		}
	}
	return nil
}

// Cooperating writers never change another private batch. Identity checks and unlink are separate operations.
func rollbackUpload(parent *os.Root, dir uploadDirectory, files []uploadEntry) error {
	var err error
	for _, file := range files {
		err = errors.Join(err, removeUploadEntry(dir.handle, file, "leaf"))
	}
	return errors.Join(err, removeUploadEntry(parent, dir.uploadEntry, "batch"))
}

func removeUploadEntry(parent *os.Root, entry uploadEntry, kind string) error {
	info, err := parent.Lstat(entry.leaf)
	if err != nil {
		return err
	}
	if err := checkUploadEntry(info, entry, kind); err != nil {
		return err
	}
	return parent.Remove(entry.leaf)
}
