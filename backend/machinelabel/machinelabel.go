// Package machinelabel supplies the default label of a sign-in. The Connected
// apps list and the approval page display this label.
package machinelabel

import "runtime"

// InstallationName is the label that a sign-in records when the user chooses no
// other one: the operating system of this machine.
//
// It leaves out the account and the host name. The Hub stores the label, and the
// operator of a Hub must not learn the name of the user's computer from it.
func InstallationName() string { return labelFor(runtime.GOOS) }

func labelFor(goos string) string {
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
