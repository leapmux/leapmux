package developertools

import "os"

// Linux exposes the POSIX ACL through the system.posix_acl_access extended attribute.
func nativeACL(*os.File) ([]byte, error)     { return nil, nil }
func copyNativeACL(*os.File, *os.File) error { return nil }

func safeProfileACL([]byte) bool { return true }
