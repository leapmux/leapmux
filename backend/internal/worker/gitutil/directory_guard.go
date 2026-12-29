package gitutil

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// DirectoryGuard checks a directory during one operation. A fresh lookup
// checks the input route, while the held file detects a rename and copy.
type DirectoryGuard struct {
	handle    *DirectoryHandle
	inputPath string
	path      string
}

var errNativePathUnavailable = errors.New("cannot obtain the native directory path")

func OpenDirectoryGuard(path string) (*DirectoryGuard, error) {
	if !filepath.IsAbs(path) {
		return nil, errors.New("directory path must be absolute")
	}
	f, err := openDirectoryFile(path)
	if err != nil {
		return nil, err
	}
	handle, err := TrackDirectory(f)
	if err != nil {
		return nil, err
	}
	native, err := handle.CurrentPath()
	if err != nil {
		_ = handle.Close()
		return nil, err
	}
	return &DirectoryGuard{handle: handle, inputPath: path, path: native}, nil
}

// DirectoryHandle follows an open directory across a planned rename.
// A DirectoryGuard also requires its original path to stay unchanged.
type DirectoryHandle struct {
	file    *os.File
	removal directoryRemovalWatch
}

// TrackDirectory takes ownership of an open directory, including on failure.
func TrackDirectory(file *os.File) (*DirectoryHandle, error) {
	h := &DirectoryHandle{file: file}
	if err := h.removal.start(file); err != nil {
		return nil, errors.Join(err, file.Close())
	}
	return h, nil
}

// File borrows the open directory for handle-relative operations.
func (h *DirectoryHandle) File() *os.File { return h.file }

func (h *DirectoryHandle) Close() error { return errors.Join(h.removal.close(), h.file.Close()) }

// CurrentPath rejects a removed directory even if the OS still reports its old path.
func (h *DirectoryHandle) CurrentPath() (string, error) {
	path, err := DirectoryFilePath(h.file)
	if err != nil {
		return "", err
	}
	if err := h.removal.verify(); err != nil {
		return "", err
	}
	return path, nil
}

// DirectoryFilePath reads the current native path of an open file or directory.
// Control keeps a concurrent close from recycling the descriptor during lookup.
func DirectoryFilePath(file *os.File) (string, error) {
	conn, err := file.SyscallConn()
	if err != nil {
		return "", err
	}
	var path string
	var lookupErr error
	if err := conn.Control(func(fd uintptr) { path, lookupErr = directoryFilePath(fd) }); err != nil {
		return "", err
	}
	return checkedDirectoryFilePath(path, lookupErr)
}

func checkedDirectoryFilePath(path string, lookupErr error) (string, error) {
	if lookupErr != nil {
		return "", lookupErr
	}
	if !filepath.IsAbs(path) {
		return "", fmt.Errorf("native path is not absolute: %q", path)
	}
	return path, nil
}

func (g *DirectoryGuard) Path() string { return g.path }
func (g *DirectoryGuard) Close() error { return g.handle.Close() }

func (g *DirectoryGuard) Verify() error {
	fresh, err := openDirectoryFile(g.inputPath)
	if err != nil {
		return err
	}
	defer func() { _ = fresh.Close() }()
	current, err := DirectoryFilePath(fresh)
	if err != nil {
		return err
	}
	held, err := g.handle.CurrentPath()
	if err != nil {
		return err
	}
	if held != g.path || current != g.path {
		return fmt.Errorf("directory changed: %s", g.inputPath)
	}
	return nil
}
