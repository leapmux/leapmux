//go:build windows

package procutil

// raiseHangUp does nothing: no SIGHUP arrives on Windows, so a hold never has
// one to raise again.
func raiseHangUp() {}
