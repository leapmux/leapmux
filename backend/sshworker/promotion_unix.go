//go:build unix

package sshworker

import (
	"fmt"
	"os"
	"syscall"
)

func promotionIdentity(info os.FileInfo) (string, error) {
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return "", ErrHostChanged
	}
	return fmt.Sprintf("%d:%d", stat.Dev, stat.Ino), nil
}
