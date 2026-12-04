package setupfs

import (
	"errors"
	"fmt"
	"os"

	"golang.org/x/sys/unix"
)

// InspectIdentity reads a durable identity from the open file handle.
func InspectIdentity(f *os.File) (Identity, error) {
	var stat unix.Stat_t
	if err := unix.Fstat(int(f.Fd()), &stat); err != nil {
		return Identity{}, err
	}
	if stat.Gen == 0 && stat.Btim.Sec == 0 && stat.Btim.Nsec == 0 {
		return Identity{}, errors.New("the volume does not provide a durable object identity")
	}
	return Identity{Object: formatIdentity(stat), Links: uint64(stat.Nlink)}, nil
}

// InspectLinkIdentity reads the identity and type without following the entry.
func InspectLinkIdentity(dir *os.File, name string) (Identity, bool, error) {
	var stat unix.Stat_t
	if err := unix.Fstatat(int(dir.Fd()), name, &stat, unix.AT_SYMLINK_NOFOLLOW); err != nil {
		return Identity{}, false, err
	}
	return Identity{Object: formatIdentity(stat), Links: uint64(stat.Nlink)}, stat.Mode&unix.S_IFMT == unix.S_IFLNK, nil
}
func formatIdentity(stat unix.Stat_t) string {
	return fmt.Sprintf("%d/%d/%d/%d/%d", stat.Dev, stat.Ino, stat.Gen, stat.Btim.Sec, stat.Btim.Nsec)
}
