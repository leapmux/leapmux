//go:build linux

package browser

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSandboxProbeMessage(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	write := func(name, body string) string {
		path := filepath.Join(dir, name)
		require.NoError(t, os.WriteFile(path, []byte(body), 0o644))
		return path
	}
	absent := filepath.Join(dir, "absent")
	plainCgroup := write("cgroup-plain", "0::/user.slice/user-1000.slice/session-1.scope\n")
	dockerCgroup := write("cgroup-docker", "0::/docker/0123456789abcdef\n")
	dockerEnv := write("dockerenv", "")
	restricts := write("apparmor-1", "1\n")
	allows := write("apparmor-0", "0\n")
	user := func() int { return 1000 }
	root := func() int { return 0 }

	cases := []struct {
		name  string
		probe sandboxProbe
		want  string
	}{
		{"a /.dockerenv file is a container", sandboxProbe{dockerEnv: dockerEnv, cgroup: plainCgroup, apparmorSysctl: allows, euid: user}, "cannot run in this container"},
		{"a docker cgroup is a container", sandboxProbe{dockerEnv: absent, cgroup: dockerCgroup, apparmorSysctl: allows, euid: root}, "cannot run in this container"},
		{"the AppArmor restriction identifies the executable", sandboxProbe{dockerEnv: absent, cgroup: plainCgroup, apparmorSysctl: restricts, euid: user}, "apparmor_restrict_unprivileged_userns=1"},
		{"root outside a container", sandboxProbe{dockerEnv: absent, cgroup: plainCgroup, apparmorSysctl: allows, euid: root}, "refuses to run as root"},
		{"nothing explains it", sandboxProbe{dockerEnv: absent, cgroup: absent, apparmorSysctl: absent, euid: user}, "failed to start on this system"},
		{"a kubepods cgroup is a container", sandboxProbe{dockerEnv: absent, cgroup: write("cgroup-kubepods", "0::/kubepods/burstable/pod1\n"), apparmorSysctl: restricts, euid: user}, "cannot run in this container"},
		{"a containerd cgroup is a container", sandboxProbe{dockerEnv: absent, cgroup: write("cgroup-containerd", "0::/system.slice/containerd.service\n"), apparmorSysctl: allows, euid: user}, "cannot run in this container"},
		{"an lxc cgroup is a container", sandboxProbe{dockerEnv: absent, cgroup: write("cgroup-lxc", "0::/lxc.payload.c1\n"), apparmorSysctl: allows, euid: user}, "cannot run in this container"},
		{"a libpod cgroup is a container", sandboxProbe{dockerEnv: absent, cgroup: write("cgroup-libpod", "0::/machine.slice/libpod-abc.scope\n"), apparmorSysctl: allows, euid: user}, "cannot run in this container"},
		{"the AppArmor restriction comes before root", sandboxProbe{dockerEnv: absent, cgroup: plainCgroup, apparmorSysctl: restricts, euid: root}, "apparmor_restrict_unprivileged_userns=1"},
		{"an AppArmor value other than 1 restricts nothing", sandboxProbe{dockerEnv: absent, cgroup: plainCgroup, apparmorSysctl: write("apparmor-2", "2\n"), euid: user}, "failed to start on this system"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			problem := tc.probe.problem(Executable{Path: "/opt/chrome/chrome", Managed: true})
			assert.Contains(t, problem.Error(), tc.want)
			assert.Contains(t, problem.Error(), "`--browser-no-sandbox`")
			assert.Contains(t, problem.tabReason, tc.want)
			assert.Contains(t, problem.tabReason, sandboxHelpURL)
			assert.NotContains(t, problem.tabReason, "--browser-no-sandbox")
		})
	}
	assert.Contains(t, cases[2].probe.problem(Executable{Path: "/opt/chrome/chrome", Managed: true}).Reason, "`/opt/chrome/chrome`")
	assert.Empty(t, cases[2].probe.problem(Executable{Path: "/opt/custom/chrome"}).InstallCommand)
	assert.Equal(t, SetupCommand, cases[2].probe.problem(Executable{Managed: true}).InstallCommand)
	assert.Contains(t, cases[2].probe.problem(Executable{Path: "/opt/chrome/chrome", Managed: true}).Error(), "`leapmux daemon worker browser setup`")
}
