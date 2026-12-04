//go:build !darwin && !linux && !windows

package developertools

import "os"

func systemObjectTrusted(*os.File, os.FileInfo) bool { return false }
