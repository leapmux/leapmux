package developertools

import (
	"os"
	"syscall"
)

func systemObjectTrusted(file *os.File, info os.FileInfo) bool {
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || stat.Uid != 0 || info.Mode().Perm()&0o022 != 0 {
		return false
	}
	// Darwin ACLs can grant writes that the POSIX mode does not reflect.
	acl, err := nativeACL(file)
	return err == nil && len(acl) == 0
}
