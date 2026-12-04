package setupfs

import (
	"errors"
	"fmt"
	"os"

	"golang.org/x/sys/unix"
)

// InspectIdentity reads a durable identity from the open file handle.
func InspectIdentity(f *os.File) (Identity, error) {
	var stat unix.Statx_t
	const wanted = unix.STATX_BTIME | unix.STATX_INO | unix.STATX_NLINK
	if err := unix.Statx(int(f.Fd()), "", unix.AT_EMPTY_PATH, wanted, &stat); err != nil {
		return Identity{}, err
	}
	if stat.Mask&wanted != wanted {
		return Identity{}, errors.New("the volume does not provide a durable object identity")
	}
	return Identity{Object: formatIdentity(stat), Links: uint64(stat.Nlink)}, nil
}

// InspectLinkIdentity reads the identity and type without following the entry.
func InspectLinkIdentity(dir *os.File, name string) (Identity, bool, error) {
	var stat unix.Statx_t
	const wanted = unix.STATX_BTIME | unix.STATX_INO | unix.STATX_NLINK | unix.STATX_TYPE
	if err := unix.Statx(int(dir.Fd()), name, unix.AT_SYMLINK_NOFOLLOW, wanted, &stat); err != nil {
		return Identity{}, false, err
	}
	if stat.Mask&wanted != wanted {
		return Identity{}, false, errors.New("the volume does not provide a durable object identity")
	}
	return Identity{Object: formatIdentity(stat), Links: uint64(stat.Nlink)}, stat.Mode&unix.S_IFMT == unix.S_IFLNK, nil
}
func formatIdentity(stat unix.Statx_t) string {
	return fmt.Sprintf("%d/%d/%d/%d/%d", stat.Dev_major, stat.Dev_minor, stat.Ino, stat.Btime.Sec, stat.Btime.Nsec)
}
