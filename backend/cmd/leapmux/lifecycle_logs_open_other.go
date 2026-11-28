//go:build !windows

package main

import "os"

func openLifecycleLog(path string) (*os.File, error) {
	return os.Open(path)
}
