package developertools

import (
	"os"
	"strconv"

	"golang.org/x/sys/unix"
)

func publishExclusive(src *os.File, from string, dst *os.File, to string) error {
	return unix.Renameat2(int(src.Fd()), from, int(dst.Fd()), to, unix.RENAME_NOREPLACE)
}

func publicationVolume(dir *os.File) (string, error) {
	if !localSkillVolume(dir) {
		return "", nil
	}
	var stat unix.Statx_t
	if err := unix.Statx(int(dir.Fd()), "", unix.AT_EMPTY_PATH, unix.STATX_MNT_ID, &stat); err != nil {
		return "", err
	}
	// Linux rejects a rename between two mounts of the same filesystem.
	if stat.Mask&unix.STATX_MNT_ID == 0 {
		return "", nil
	}
	return strconv.FormatUint(stat.Mnt_id, 10), nil
}
