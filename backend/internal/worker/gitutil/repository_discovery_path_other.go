//go:build !darwin && !linux && !windows

package gitutil

import "os"

func openDirectoryFile(string) (*os.File, error) { return nil, errNativePathUnavailable }
func directoryFilePath(uintptr) (string, error)  { return "", errNativePathUnavailable }
