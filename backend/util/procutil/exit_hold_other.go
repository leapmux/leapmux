//go:build !darwin && !linux && !windows

package procutil

func raiseHangUpOnCurrentThread() bool { return false }
