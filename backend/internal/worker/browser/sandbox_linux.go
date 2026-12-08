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

// sandboxMessage explains why the browser at exe refused to start for its
// sandbox, and how to fix it on this host.
func sandboxMessage(exe string) string { return hostSandboxProbe.message(exe) }

func (p sandboxProbe) message(exe string) string {
	switch {
	case p.inContainer():
		return "The browser's sandbox cannot run in this container: it needs a user other than root and user namespaces, which a default container lacks. " +
			"Run the Worker with --browser-no-sandbox, which runs every page without the sandbox, or run a -browser image of LeapMux."
	case p.apparmorRestricts():
		return "This system's AppArmor restriction of unprivileged user namespaces (kernel.apparmor_restrict_unprivileged_userns=1, the default of Ubuntu 23.10 and later) keeps the browser at " + exe + " from its sandbox. " +
			"Install an AppArmor profile for the executable, as Chromium's docs/security/apparmor-userns-restrictions.md describes, " +
			"or run the Worker with --browser-no-sandbox, which runs every page without the sandbox."
	case p.euid() == 0:
		return rootSandboxMessage
	default:
		return "The browser's sandbox failed to start on this system. Run the Worker with --browser-no-sandbox, which runs every page without the sandbox."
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
