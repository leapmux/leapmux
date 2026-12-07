package service

import (
	"errors"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

func worktreeDirectoryIdentity(path string) (worktreeDirectoryID, error) {
	var stat unix.Statx_t
	err := unix.Statx(unix.AT_FDCWD, path, unix.AT_SYMLINK_NOFOLLOW, unix.STATX_TYPE|unix.STATX_INO|unix.STATX_BTIME, &stat)
	if errors.Is(err, unix.ENOSYS) || errors.Is(err, unix.EOPNOTSUPP) {
		info, lstatErr := verifyWorktreeDirectory(path)
		if lstatErr != nil {
			return worktreeDirectoryID{}, lstatErr
		}
		if st, ok := info.Sys().(*syscall.Stat_t); ok {
			return worktreeDirectoryID{Volume: uint64(st.Dev), FileIndex: st.Ino}, nil
		}
		return worktreeDirectoryID{}, nil
	}
	if err != nil {
		return worktreeDirectoryID{}, err
	}
	if stat.Mode&unix.S_IFMT != unix.S_IFDIR {
		return worktreeDirectoryID{}, errSelectedWorktreeNotDirectory
	}
	if stat.Mask&unix.STATX_INO == 0 {
		return worktreeDirectoryID{}, nil
	}
	id := worktreeDirectoryID{
		Volume:    uint64(stat.Dev_major)<<32 | uint64(stat.Dev_minor),
		FileIndex: stat.Ino,
	}
	if stat.Mask&unix.STATX_BTIME != 0 && (stat.Btime.Sec > 0 || (stat.Btime.Sec == 0 && stat.Btime.Nsec > 0)) {
		id.CreatedAtUnixNanos = time.Unix(stat.Btime.Sec, int64(stat.Btime.Nsec)).UnixNano()
	}
	return id, nil
}

// Bind mounts can share a device and inode with their original directory.
func worktreeMountID(path string, _ worktreeDirectoryID) (uint64, error) {
	var stat unix.Statx_t
	if err := unix.Statx(unix.AT_FDCWD, path, unix.AT_SYMLINK_NOFOLLOW, unix.STATX_MNT_ID, &stat); err != nil {
		return 0, err
	}
	if stat.Mask&unix.STATX_MNT_ID == 0 {
		return 0, errSelectedWorktreeUnproved
	}
	return stat.Mnt_id, nil
}

// worktreeDirectoryIdentityAndMount reads directory identity and mount ID in a
// single statx syscall during containment walks.
func worktreeDirectoryIdentityAndMount(path string) (worktreeDirectoryID, uint64, error) {
	var stat unix.Statx_t
	err := unix.Statx(unix.AT_FDCWD, path, unix.AT_SYMLINK_NOFOLLOW, unix.STATX_TYPE|unix.STATX_INO|unix.STATX_BTIME|unix.STATX_MNT_ID, &stat)
	if err != nil {
		return worktreeDirectoryID{}, 0, err
	}
	if stat.Mode&unix.S_IFMT != unix.S_IFDIR {
		return worktreeDirectoryID{}, 0, errSelectedWorktreeNotDirectory
	}
	if stat.Mask&unix.STATX_INO == 0 || stat.Mask&unix.STATX_MNT_ID == 0 {
		return worktreeDirectoryID{}, 0, errSelectedWorktreeUnproved
	}
	id := worktreeDirectoryID{
		Volume:    uint64(stat.Dev_major)<<32 | uint64(stat.Dev_minor),
		FileIndex: stat.Ino,
	}
	if stat.Mask&unix.STATX_BTIME != 0 && (stat.Btime.Sec > 0 || (stat.Btime.Sec == 0 && stat.Btime.Nsec > 0)) {
		id.CreatedAtUnixNanos = time.Unix(stat.Btime.Sec, int64(stat.Btime.Nsec)).UnixNano()
	}
	return id, stat.Mnt_id, nil
}
