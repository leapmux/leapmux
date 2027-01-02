//go:build !linux

package browser

// Outside Linux the one cause is a Worker that runs as root.
func sandboxProblem(Executable) *UnavailableError {
	return sandboxFailure(rootSandboxMessage)
}
