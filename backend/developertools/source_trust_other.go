//go:build !darwin && !linux && !windows

package developertools

import "os"

func systemObjectTrusted(string, os.FileInfo) bool { return false }
