//go:build darwin || linux || windows

package procutil

import (
	"errors"
	"os"
)

// DuplicateFile returns an independently closable file for the same open
// handle. Outstanding reads on a synchronous Windows pipe can delay this call.
func DuplicateFile(file *os.File) (*os.File, error) {
	descriptor, err := duplicateFileDescriptor(file)
	if err != nil {
		return nil, err
	}
	return os.NewFile(descriptor, file.Name()), nil
}

// DuplicatePipeReader retains a private read end and closes the original.
func DuplicatePipeReader(reader *os.File, closeOriginal func() error) (*os.File, error) {
	descriptor, duplicateErr := duplicateFileDescriptor(reader)
	// On Windows, NewFile can wait for outstanding reads on the original pipe.
	closeErr := closeOriginal()
	if duplicateErr != nil {
		return nil, errors.Join(duplicateErr, closeErr)
	}
	return os.NewFile(descriptor, reader.Name()), closeErr
}
