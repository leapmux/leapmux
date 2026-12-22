//go:build linux

package wakelock

// newPlatformWakeLock prevents the idle action of systemd-logind.
//
// systemd-inhibit holds the lock while the command after its options runs. That
// command is cat, which waits on the pipe of the helperLock. Without that pipe,
// cat reads from /dev/null, ends at once, and the lock is gone.
//
// The lock covers only `idle`. A `sleep` lock also refuses the sleep that the
// user asks for. GNOME suspends the computer through its own timer and does not
// read the `idle` lock, so the lock has no effect there.
func newPlatformWakeLock(reason string) WakeLock {
	return &helperLock{name: "systemd-inhibit", args: []string{
		"--what=idle",
		"--who=leapmux",
		"--why=" + reason,
		"--mode=block",
		"cat",
	}}
}
