//go:build !linux

package browser

// sandboxMessage explains why the browser refused to start for its sandbox.
// Outside Linux the one cause is a Worker that runs as root.
func sandboxMessage(string) string { return rootSandboxMessage }
