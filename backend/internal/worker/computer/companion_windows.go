//go:build windows

package computer

import (
	"context"
	"os"

	"golang.org/x/sys/windows"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
)

// A service cannot reach the desktop even when the user has signed in.
// Check the Worker process before the first attempt to launch the companion.
func windowsSessionProblem() string {
	var sessionID uint32
	if err := windows.ProcessIdToSessionId(windows.GetCurrentProcessId(), &sessionID); err == nil && sessionID == 0 {
		return "This background Worker runs in Windows Session 0 and cannot use the desktop. " +
			"Stop the background Worker. In your signed-in session, open LeapMux Desktop, " +
			"run leapmux up --startup login for Solo or run leapmux daemon worker run for a standalone Worker."
	}
	return ""
}

func hostAvailabilityBase() *leapmuxv1.ComputerAvailability {
	installed := LocateCompanionBinary() != ""
	var diags []string
	if !installed {
		diags = append(diags, "LeapMux Computer Use is not in the install cache, beside leapmux.exe, or on PATH")
	}
	return &leapmuxv1.ComputerAvailability{
		Os:                        "windows",
		CompanionInstalled:        installed,
		CompanionConnected:        false,
		VirtualModeAvailable:      false,
		Diagnostics:               diags,
		PhysicalUnavailableReason: windowsSessionProblem(),
	}
}

// defaultPlatformCompanionLauncher launches leapmux-computer-use.exe strictly inside
// the current interactive Windows user session. Refuses Session 0 (service)
// contexts and never impersonates or switches to another user/session.
func defaultPlatformCompanionLauncher(_ context.Context, spec CompanionLaunchSpec) (CompanionProcess, error) {
	if problem := windowsSessionProblem(); problem != "" {
		return nil, &launchImpossibleError{problem}
	}
	return startOSCompanionProcess(spec, os.Environ())
}
