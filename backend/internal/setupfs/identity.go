package setupfs

import "errors"

// ErrWindowsIdentityUnsupported indicates a filesystem without verified executable ownership.
var ErrWindowsIdentityUnsupported = errors.New("this volume cannot verify executable ownership")

// Identity identifies an open filesystem object and its current link count.
type Identity struct {
	Object string
	Links  uint64
}
