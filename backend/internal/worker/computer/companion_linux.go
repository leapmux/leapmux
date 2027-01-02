//go:build linux

package computer

import (
	"context"
	"os"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/envutil"
	"github.com/leapmux/leapmux/internal/worker/controlenv"
)

func hostAvailabilityBase() *leapmuxv1.ComputerAvailability {
	installed := LocateCompanionBinary() != ""
	virtualBackend := LinuxVirtualBackend()
	var diags []string
	if !installed {
		diags = append(diags, "LeapMux Computer Use is not in the install cache, beside leapmux, or on PATH")
	}
	if virtualBackend == "" {
		diags = append(diags, "PATH has neither sway nor Xvfb, so this Worker has no virtual desktop")
	}
	return &leapmuxv1.ComputerAvailability{
		Os:                   "linux",
		CompanionInstalled:   installed,
		CompanionConnected:   false,
		VirtualModeAvailable: virtualBackend != "",
		VirtualBackend:       virtualBackend,
		Diagnostics:          diags,
	}
}

// defaultPlatformCompanionLauncher launches the Linux companion inside the
// current user's desktop session, preserving session display and D-Bus env vars
// without switching users or sessions.
//
// The companion gives its environment to each program that it starts on the
// desktop, so it gets the environment of a terminal: without the variables of
// the AppImage of LeapMux Desktop, whose libraries and Python belong to LeapMux
// alone, and without the remote-control context of a LeapMux tab that started
// the Worker.
func defaultPlatformCompanionLauncher(_ context.Context, spec CompanionLaunchSpec) (CompanionProcess, error) {
	env := controlenv.Apply(envutil.ScrubAppImageEnvSlice(os.Environ()), nil)
	return startOSCompanionProcess(spec, env)
}
