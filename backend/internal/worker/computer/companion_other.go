//go:build !darwin && !linux && !windows

package computer

import (
	"context"
	"runtime"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
)

func hostAvailabilityBase() *leapmuxv1.ComputerAvailability {
	return &leapmuxv1.ComputerAvailability{
		Os:                   runtime.GOOS,
		CompanionInstalled:   false,
		CompanionConnected:   false,
		VirtualModeAvailable: false,
		Diagnostics:          []string{"Computer Use companion is unsupported on " + runtime.GOOS},
	}
}

func defaultPlatformCompanionLauncher(_ context.Context, _ CompanionLaunchSpec) (CompanionProcess, error) {
	return nil, &launchImpossibleError{"computer companion is unsupported on " + runtime.GOOS}
}
