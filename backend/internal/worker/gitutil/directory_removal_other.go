//go:build !darwin

package gitutil

import "os"

// The native handle path already distinguishes a removed directory.
type directoryRemovalWatch struct{}

func (*directoryRemovalWatch) start(*os.File) error { return nil }
func (*directoryRemovalWatch) verify() error        { return nil }
func (*directoryRemovalWatch) close() error         { return nil }
