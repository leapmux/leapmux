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

func formatIdentity(stat unix.Statx_t) string {
	return fmt.Sprintf("%d/%d/%d/%d/%d", stat.Dev_major, stat.Dev_minor, stat.Ino, stat.Btime.Sec, stat.Btime.Nsec)
}
