//go:build darwin

package computer

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"sync"
	"syscall"

	"github.com/ebitengine/purego"
	"golang.org/x/sys/unix"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
)

func hostAvailabilityBase() *leapmuxv1.ComputerAvailability {
	installed := CanStartCompanion(LocateCompanionBinary())
	var diags []string
	if problem := macOSVersionProblem(macOSVersion()); problem != "" {
		diags = append(diags, problem)
	}
	if !installed {
		diags = append(diags, "LeapMux Computer Use.app not found in this package or in the install cache")
	}
	canCapture, isTrusted := workerPermissionChecks()
	return &leapmuxv1.ComputerAvailability{
		Os:                       "darwin",
		CompanionInstalled:       installed,
		CompanionConnected:       false,
		VirtualModeAvailable:     false,
		WorkerHasMacosTccWarning: workerMacOSTCCWarning(canCapture, isTrusted),
		Diagnostics:              diags,
	}
}

// defaultPlatformCompanionLauncher launches the macOS companion in the current
// user's Aqua GUI session. When the binary is staged inside `LeapMux Computer Use.app`,
// LaunchServices (`/usr/bin/open -W -n -g -a <bundle> --args ...`) launches it
// under its own separate app identity so macOS TCC permissions belong strictly to
// the companion app, never to the leapmux Worker binary.
func defaultPlatformCompanionLauncher(_ context.Context, spec CompanionLaunchSpec) (CompanionProcess, error) {
	if problem := macOSVersionProblem(macOSVersion()); problem != "" {
		return nil, &launchImpossibleError{problem}
	}
	binary, err := StageMacOSCompanion(spec.DataDir, spec.BinaryPath)
	if err != nil {
		return nil, &launchImpossibleError{err.Error()}
	}
	spec.BinaryPath = binary
	cmdPath, args, usesBundle := PrepareMacOSLaunchSpec(spec)
	if !usesBundle {
		return nil, &launchImpossibleError{"the macOS companion must run from LeapMux Computer Use.app or a per-user LaunchAgent"}
	}
	launcher, err := startOSCompanionCommand(cmdPath, args, os.Environ())
	if err != nil {
		return nil, err
	}
	launcher.launchedPath = spec.BinaryPath
	return launcher, nil
}

// macOSVersion returns the version of the system, such as "14.5", or "".
func macOSVersion() string {
	version, err := unix.Sysctl("kern.osproductversion")
	if err != nil {
		return ""
	}
	return version
}

// peerProcessID returns the ID of the process at the other end of a Unix socket, or 0
// when the system does not state it.
func peerProcessID(conn net.Conn) int {
	socket, ok := conn.(syscall.Conn)
	if !ok {
		return 0
	}
	raw, err := socket.SyscallConn()
	if err != nil {
		return 0
	}
	pid := 0
	if err := raw.Control(func(fd uintptr) {
		if peer, err := unix.GetsockoptInt(int(fd), unix.SOL_LOCAL, unix.LOCAL_PEERPID); err == nil {
			pid = peer
		}
	}); err != nil {
		return 0
	}
	return pid
}

// These preflight functions report the calling process's grants without prompting.
var workerPermissionChecks = sync.OnceValues(func() (func() bool, func() bool) {
	return loadWorkerPermissionCheck("CoreGraphics", "CGPreflightScreenCaptureAccess"),
		loadWorkerPermissionCheck("ApplicationServices", "AXIsProcessTrusted")
})

func loadWorkerPermissionCheck(framework, symbol string) func() bool {
	path := "/System/Library/Frameworks/" + framework + ".framework/" + framework
	handle, err := purego.Dlopen(path, purego.RTLD_LAZY|purego.RTLD_LOCAL)
	if err != nil {
		return nil
	}
	address, err := purego.Dlsym(handle, symbol)
	if err != nil {
		_ = purego.Dlclose(handle)
		return nil
	}
	var preflight func() bool
	purego.RegisterFunc(&preflight, address)
	return preflight
}

func workerMacOSTCCWarning(canCapture, isTrusted func() bool) bool {
	return (canCapture != nil && canCapture()) || (isTrusted != nil && isTrusted())
}

// MacOSCompanionForProgram looks next to the installed service, which can
// differ from the CLI that a user ran to inspect it.
func MacOSCompanionForProgram(program string) string {
	exe, err := filepath.EvalSymlinks(program)
	if err != nil {
		return ""
	}
	for _, path := range companionCandidates("darwin", exe, nil, DefaultCompanionInstallDir(), false) {
		if isExecutableFile(path) && CanStartCompanion(path) {
			return path
		}
	}
	return ""
}
