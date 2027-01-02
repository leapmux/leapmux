//go:build linux

package browser

import (
	"os"
	"strings"
)

// sandboxProbe reads what explains a sandbox failure on Linux. Its fields
// are paths, so a test can point them at fixtures.
type sandboxProbe struct {
	dockerEnv      string
	cgroup         string
	apparmorSysctl string
	euid           func() int
}

var hostSandboxProbe = sandboxProbe{
	dockerEnv:      "/.dockerenv",
	cgroup:         "/proc/1/cgroup",
	apparmorSysctl: "/proc/sys/kernel/apparmor_restrict_unprivileged_userns",
	euid:           os.Geteuid,
}

// sandboxProblem explains why the browser failed and what this host needs.
func sandboxProblem(exe Executable) *UnavailableError { return hostSandboxProbe.problem(exe) }

func (p sandboxProbe) problem(exe Executable) *UnavailableError {
	switch {
	case p.inContainer():
		return sandboxFailure("The browser's sandbox cannot run in this container.\nUse a `-browser` image of LeapMux.")
	case p.apparmorRestricts():
		reason := "AppArmor blocks the browser sandbox.\nThe browser at `" + exe.Path + "` cannot create a user namespace because `kernel.apparmor_restrict_unprivileged_userns=1`."
		if exe.Managed || managedChromePath(exe.Path) {
			problem := sandboxFailure(reason)
			problem.InstallCommand = SetupCommand
			return problem
		}
		return sandboxFailure(reason + " Use the vendor's AppArmor profile for this executable.")
	case p.euid() == 0:
		return sandboxFailure(rootSandboxMessage)
	default:
		return sandboxFailure("The browser's sandbox failed to start on this system.")
	}
}

func (p sandboxProbe) inContainer() bool {
	if _, err := os.Stat(p.dockerEnv); err == nil {
		return true
	}
	data, err := os.ReadFile(p.cgroup)
	if err != nil {
		return false
	}
	text := string(data)
	for _, marker := range []string{"docker", "kubepods", "containerd", "lxc", "libpod"} {
		if strings.Contains(text, marker) {
			return true
		}
	}
	return false
}

func (p sandboxProbe) apparmorRestricts() bool {
	data, err := os.ReadFile(p.apparmorSysctl)
	return err == nil && strings.TrimSpace(string(data)) == "1"
}
