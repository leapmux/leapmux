//go:build !darwin && !linux && !windows

package setupfs

import (
	"errors"
	"os"
)

// InspectIdentity reads a durable identity from the open file handle.
func InspectIdentity(*os.File) (Identity, error) {
	return Identity{}, errors.New("the operating system does not provide setup file identities")
}
