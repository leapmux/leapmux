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
	file      *os.File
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
	native, err := DirectoryFilePath(f)
	if err != nil {
		_ = f.Close()
		return nil, err
	}
	return &DirectoryGuard{file: f, inputPath: path, path: native}, nil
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
func (g *DirectoryGuard) Close() error { return g.file.Close() }

func (g *DirectoryGuard) Verify() error {
	fresh, err := OpenDirectoryGuard(g.inputPath)
	if err != nil {
		return err
	}
	defer func() { _ = fresh.Close() }()
	held, err := DirectoryFilePath(g.file)
	if err != nil {
		return err
	}
	if held != g.path || fresh.path != g.path {
		return fmt.Errorf("directory changed: %s", g.inputPath)
	}
	return nil
}
