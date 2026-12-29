//go:build !darwin

package gitutil

import "os"

// Only macOS uses a separate removal watch. Linux and Windows use their
// native path checks. Other platforms return errNativePathUnavailable.
type directoryRemovalWatch struct{}

func (*directoryRemovalWatch) start(*os.File) error { return nil }
func (*directoryRemovalWatch) verify() error        { return nil }
func (*directoryRemovalWatch) close() error         { return nil }
