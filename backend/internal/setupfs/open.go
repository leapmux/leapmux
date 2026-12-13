// Package setupfs provides no-follow file inspection for setup.
package setupfs

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
)

// OpenRegular refuses links in every component, even when they point back
// into the same root. The final handle is nonblocking on Unix so checking a
// concurrently substituted special file cannot wait on a writer.
func OpenRegular(root *os.Root, relative string) (*os.File, error) {
	if !filepath.IsLocal(relative) || filepath.Clean(relative) != relative || relative == "." {
		return nil, errors.New("invalid relative file path")
	}
	current, err := root.Open(".")
	if err != nil {
		return nil, err
	}
	parts := strings.Split(relative, string(os.PathSeparator))
	for i, part := range parts {
		next, err := OpenEntry(current, part, i < len(parts)-1)
		_ = current.Close()
		if err != nil {
			return nil, err
		}
		current = next
	}
	return requireRegular(current)
}

// OpenRegularFile opens a known path without following a link at the file
// itself. On Unix, looking up the file only requires search access to its
// parent directory.
func OpenRegularFile(path string) (*os.File, error) {
	file, err := openFileNoFollow(path)
	if err != nil {
		return nil, err
	}
	return requireRegular(file)
}

func requireRegular(file *os.File) (*os.File, error) {
	info, err := file.Stat()
	if err == nil && !info.Mode().IsRegular() {
		err = errors.New("expected a regular file")
	}
	if err != nil {
		_ = file.Close()
		return nil, err
	}
	return file, nil
}
