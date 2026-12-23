// Package machinelabel tells a person which machine something runs on: the name of
// its operating system, and the default label of a sign-in, which the Connected
// apps list and the approval page display.
package machinelabel

import "runtime"

// InstallationName is the label that a sign-in records when the user chooses no
// other one: the operating system of this machine.
//
// It leaves out the account and the host name. The Hub stores the label, and the
// operator of a Hub must not learn the name of the user's computer from it.
func InstallationName() string { return OSName(runtime.GOOS) }

// OSName is the name of an operating system for a person. It returns the GOOS
// value itself for a system that it does not know.
func OSName(goos string) string {
	switch goos {
	case "darwin":
		return "macOS"
	case "windows":
		return "Windows"
	case "linux":
		return "Linux"
	default:
		return goos
	}
}
