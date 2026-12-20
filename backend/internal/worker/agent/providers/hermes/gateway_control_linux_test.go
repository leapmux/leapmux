package hermes

import (
	"testing"

	"github.com/godbus/dbus/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestGatewaySupervisor(t *testing.T) {
	t.Parallel()
	const home = "/home/user/.hermes"
	peer := controlPeer{pid: 42, uid: 1000}
	props := make(map[string]dbus.Variant)
	for k, v := range map[string]any{
		"Id": systemdKey, "ActiveState": "active", "SubState": "running", "LoadState": "loaded", "MainPID": uint32(42), "Restart": "always", "WorkingDirectory": home,
		"OnSuccess": []string{}, "OnFailure": []string{}, "SuccessAction": "none", "FailureAction": "none",
		"FragmentPath": "/home/user/.config/systemd/user/" + systemdKey, "NeedDaemonReload": false, "DynamicUser": false, "User": "", "PAMName": "", "RootDirectory": "", "RootImage": "",
		"Environment": []string{"HERMES_HOME=" + home, "HERMES_SUPERVISED_CHILD=1"}, "EnvironmentFiles": []struct {
			File   string
			Ignore bool
		}{},
		"SuccessExitStatus": exitPolicy{Codes: []int32{75}}, "RestartForceExitStatus": exitPolicy{Codes: []int32{75}}, "RestartPreventExitStatus": exitPolicy{Codes: []int32{78}},
	} {
		props[k] = dbus.MakeVariant(v)
	}
	for _, key := range emptyUnitLists {
		props[key] = dbus.MakeVariant([]string{})
	}
	for _, key := range []string{"ExecCondition", "ExecStartPre", "ExecStartPost"} {
		props[key] = dbus.MakeVariant([]systemdCommand{})
	}
	binary := home + "/hermes-agent/.hermes/bin/hermes"
	command := func(args ...string) dbus.Variant {
		return dbus.MakeVariant([]systemdCommand{{Path: binary, IgnoreFailure: args[0] == "--run-module", Args: append([]string{binary}, args...)}})
	}
	props["ExecStart"] = command("gateway", "run")
	props["ExecStop"] = command("--run-module", "gateway.systemd_stop_mark")
	props["ExecStopPost"] = command("--run-module", "gateway.cgroup_cleanup")
	binding, err := verifySystemd(props, home, peer, ":1.1")
	require.NoError(t, err)
	assert.True(t, binding.sharedCleanup)
	props["ExecStopPost"] = dbus.MakeVariant([]systemdCommand{})
	clean, err := verifySystemd(props, home, peer, ":1.1")
	require.NoError(t, err)
	assert.False(t, clean.sharedCleanup)
	assert.NotEqual(t, binding, clean)
	for key, bad := range map[string]dbus.Variant{
		"OnSuccess":     dbus.MakeVariant([]string{"other.service"}),
		"OnFailure":     dbus.MakeVariant([]string{"other.service"}),
		"FailureAction": dbus.MakeVariant("reboot"),
		"SuccessAction": dbus.MakeVariant("exit"),
		"Environment":   dbus.MakeVariant([]string{"HERMES_HOME=" + home, "HERMES_SUPERVISED_CHILD=1", "HERMES_SUPERVISED_CHILD=0"}),
		"ExecStop":      dbus.MakeVariant([]systemdCommand{{Path: binary, Args: []string{binary, "--run-module", "gateway.systemd_stop_mark"}}}),
		"ExecStopPost":  command("--run-module", "other"), "MainPID": dbus.MakeVariant(uint32(99)), "RestartPreventExitStatus": dbus.MakeVariant(exitPolicy{Codes: []int32{75}}), "ExecStart": command("gateway", "run", "--replace"), "NeedDaemonReload": dbus.MakeVariant(true),
	} {
		saved := props[key]
		props[key] = bad
		_, err = verifySystemd(props, home, peer, ":1.1")
		assert.Error(t, err, key)
		props[key] = saved
	}
}
