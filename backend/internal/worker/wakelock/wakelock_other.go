//go:build !darwin && !linux && !windows

package wakelock

type noopWakeLock struct{}

func newPlatformWakeLock(string) WakeLock { return noopWakeLock{} }

func (noopWakeLock) Acquire() error { return nil }
func (noopWakeLock) Release() error { return nil }
