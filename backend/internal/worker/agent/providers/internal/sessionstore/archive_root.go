package sessionstore

import (
	"os"

	"github.com/leapmux/leapmux/internal/util/regularfile"
)

// ArchiveRoot keeps a directory open while an archive reader checks its path.
// OpenChild preserves this interface so tests can inject a change at any depth.
type ArchiveRoot interface {
	RegularFileRoot
	Stat(string) (os.FileInfo, error)
	OpenChild(string) (ArchiveRoot, error)
	Close() error
}

type osArchiveRoot struct{ *os.Root }

// Open opens a regular file, and never waits for a writer of a FIFO.
func (r osArchiveRoot) Open(name string) (*os.File, error) {
	file, _, err := regularfile.OpenIn(r.Root, name)
	return file, err
}

func (r osArchiveRoot) OpenChild(name string) (ArchiveRoot, error) {
	child, err := r.OpenRoot(name)
	if err != nil {
		return nil, err
	}
	return osArchiveRoot{Root: child}, nil
}

// OpenArchiveRoot follows the configured root path once, then confines reads
// to the opened directory. Descendant symlinks get separate checks.
func OpenArchiveRoot(path string) (ArchiveRoot, error) {
	root, err := os.OpenRoot(path)
	if err != nil {
		return nil, err
	}
	return osArchiveRoot{Root: root}, nil
}
