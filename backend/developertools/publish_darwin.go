package developertools

import (
	"os"

	"golang.org/x/sys/unix"
)

func publishExclusive(src *os.File, from string, dst *os.File, to string) error {
	return unix.RenameatxNp(int(src.Fd()), from, int(dst.Fd()), to, unix.RENAME_EXCL)
}
