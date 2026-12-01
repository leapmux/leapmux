//go:build !unix

package sshworker

import "syscall"

func detachSysProcAttr() *syscall.SysProcAttr {
	return nil
}
