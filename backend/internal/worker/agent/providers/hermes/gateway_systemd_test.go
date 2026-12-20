//go:build linux || darwin

package hermes

import (
	"context"
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/godbus/dbus/v5"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const systemdTestHome = "/home/user/.hermes"

var systemdTestManager = systemdManagerIdentity{bus: "1234567890abcdef1234567890abcdef", owner: ":1.1", unit: "/org/freedesktop/systemd1/unit/hermes", environment: []string{"PATH=/usr/bin"}}
var systemdTestDeployment = gatewayDeployment{
	cleanupPath: func(_, _, path string) (string, error) {
		if path == "/usr/bin" || path == "/usr/bin:/extra" {
			return "/usr/bin/systemctl", nil
		}
		return "/different/systemctl", nil
	},
	root:              systemdTestHome + "/hermes-agent",
	peerExecutable:    "/opt/python/bin/python3.13",
	resolveExecutable: func(path string) (string, error) { return filepath.Clean(path), nil },
	readLauncher: func(string) ([]byte, error) {
		return renderSystemdLauncherFixture(systemdTestHome+"/hermes-agent", "/opt/python/bin/python3.13")
	},
}

func putSystemdCommand(props map[string]dbus.Variant, key string, commands ...systemdCommand) {
	extended := make([]systemdExtendedCommand, 0, len(commands))
	for _, command := range commands {
		var flags []string
		if command.IgnoreFailure {
			flags = []string{"ignore-failure"}
		}
		extended = append(extended, systemdExtendedCommand{Path: command.Path, Args: command.Args, Flags: flags})
	}
	props[key] = dbus.MakeVariant(commands)
	props[key+"Ex"] = dbus.MakeVariant(extended)
}

func stockSystemdFixture(home string, pid int) map[string]dbus.Variant {
	props := make(map[string]dbus.Variant)
	for k, v := range map[string]any{
		"Id": systemdKey, "KillMode": "mixed", "KillSignal": int32(15), "FinalKillSignal": int32(9), "SendSIGKILL": true, "SendSIGHUP": false, "RestartUSec": uint64(5_000_000), "StartLimitIntervalUSec": uint64(0), "ActiveState": "active", "SubState": "running", "LoadState": "loaded", "MainPID": uint32(pid), "Restart": "always", "WorkingDirectory": home,
		"OnSuccess": []string{}, "OnFailure": []string{}, "SuccessAction": "none", "FailureAction": "none", "StartLimitAction": "none",
		"Type": "simple", "WatchdogUSec": uint64(0), "TimeoutStopUSec": uint64(60_000_000),
		"FragmentPath": filepath.Join(filepath.Dir(home), ".config/systemd/user", systemdKey), "NeedDaemonReload": false, "DynamicUser": false, "User": "", "PAMName": "", "RootDirectory": "", "RootImage": "",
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
		putSystemdCommand(props, key)
	}
	binary := home + "/hermes-agent/.hermes/bin/hermes"
	for key, argv := range map[string][]string{
		"ExecStart": {"gateway", "run"}, "ExecStop": {"--run-module", "gateway.systemd_stop_mark"},
		"ExecStopPost": {"--run-module", "gateway.cgroup_cleanup"},
	} {
		putSystemdCommand(props, key, systemdCommand{Path: binary, IgnoreFailure: key != "ExecStart", Args: append([]string{binary}, argv...)})
	}
	return props
}

func TestGatewaySystemdSupervisor(t *testing.T) {
	t.Parallel()
	const home = systemdTestHome
	peer := controlPeer{pid: 42, uid: 1000}
	props := stockSystemdFixture(home, peer.pid)
	binary := home + "/hermes-agent/.hermes/bin/hermes"
	command := func(args ...string) dbus.Variant {
		return dbus.MakeVariant([]systemdCommand{{Path: binary, IgnoreFailure: args[0] == "--run-module", Args: append([]string{binary}, args...)}})
	}
	binding, err := verifySystemd(props, home, peer, systemdTestManager, systemdTestDeployment)
	require.NoError(t, err)
	assert.True(t, binding.sharedCleanup)
	putSystemdCommand(props, "ExecStopPost")
	clean, err := verifySystemd(props, home, peer, systemdTestManager, systemdTestDeployment)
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
		_, err = verifySystemd(props, home, peer, systemdTestManager, systemdTestDeployment)
		assert.Error(t, err, key)
		props[key] = saved
	}
}

func TestGatewaySystemdRejectsShadowedCleanup(t *testing.T) {
	t.Parallel()
	for _, source := range []string{"manager", "unit", "empty", "relative"} {
		t.Run(source, func(t *testing.T) {
			t.Parallel()
			peer := controlPeer{pid: 42, uid: 1000}
			props := stockSystemdFixture(systemdTestHome, peer.pid)
			manager := systemdTestManager
			path := "/different:/usr/bin"
			switch source {
			case "empty":
				path = ""
			case "relative":
				path = ".:/usr/bin"
			}
			if source == "manager" {
				manager.environment = []string{"PATH=" + path}
			} else {
				props["Environment"] = dbus.MakeVariant([]string{"HERMES_HOME=" + systemdTestHome, "HERMES_SUPERVISED_CHILD=1", "PATH=" + path})
			}
			_, err := verifySystemd(props, systemdTestHome, peer, manager, systemdTestDeployment)
			require.Error(t, err)
			putSystemdCommand(props, "ExecStopPost")
			_, err = verifySystemd(props, systemdTestHome, peer, manager, systemdTestDeployment)
			require.NoError(t, err)
		})
	}
}

func TestGatewayCleanupSearch(t *testing.T) {
	t.Parallel()
	home, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	root := filepath.Join(home, "hermes-agent")
	venv := filepath.Join(home, "env")
	bin := filepath.Join(home, "bin")
	for _, dir := range []string{root, bin, filepath.Join(root, ".hermes/bin"), filepath.Join(venv, "bin")} {
		require.NoError(t, os.MkdirAll(dir, 0700))
	}
	for _, dir := range []string{bin, filepath.Join(venv, "bin"), filepath.Join(root, ".hermes/bin")} {
		if dir == filepath.Join(venv, "bin") {
			key := sha256.Sum256([]byte(root))
			state := filepath.Join(home, "installs", fmt.Sprintf("%x", key[:8]))
			require.NoError(t, os.MkdirAll(state, 0700))
			require.NoError(t, os.WriteFile(filepath.Join(state, "facts.json"), []byte(fmt.Sprintf(`{"packages":{"venv":{"environment":%q}}}`, venv)), 0600))
		}
		path := filepath.Join(dir, "systemctl")
		testutil.WriteExecutable(t, path, "#!/bin/sh\nexit 1\n")
		got, err := resolveCleanupTool(home, root, bin)
		require.NoError(t, err)
		assert.Equal(t, path, got)
	}
	require.NoError(t, os.WriteFile(filepath.Join(root, "manifest.json"), []byte("{}"), 0600))
	_, err = resolveCleanupTool(home, root, bin)
	require.Error(t, err)
}

func TestGatewaySystemdReload(t *testing.T) {
	t.Parallel()
	home := systemdTestHome
	peer := controlPeer{pid: 42, uid: 1000}
	props := stockSystemdFixture(home, peer.pid)
	before, err := verifySystemd(props, home, peer, systemdTestManager, systemdTestDeployment)
	require.NoError(t, err)
	cmd, ok := property[[]systemdCommand](props, "ExecStart")
	require.True(t, ok)
	cmd[0].PID, cmd[0].Started = 350, 12345
	props["ExecStart"] = dbus.MakeVariant(cmd)
	current, err := verifySystemd(props, home, peer, systemdTestManager, systemdTestDeployment)
	require.NoError(t, err)
	assert.Equal(t, before, current)
	delete(props, "ExecStartEx")
	incomplete, err := verifySystemd(props, home, peer, systemdTestManager, systemdTestDeployment)
	require.Error(t, err)
	assert.True(t, incomplete.provesChange(before))
	putSystemdCommand(props, "ExecStart", cmd...)
	props["Environment"] = dbus.MakeVariant([]string{"HERMES_HOME=" + home, "HERMES_SUPERVISED_CHILD=1", "PATH=/usr/bin:/extra"})
	after, err := verifySystemd(props, home, peer, systemdTestManager, systemdTestDeployment)
	require.NoError(t, err)
	assert.NotEqual(t, before, after)
	for key, value := range map[string]any{
		"KillMode": "process", "Type": "forking", "RestartKillSignal": int32(9),
		"ExecStartEx": []systemdExtendedCommand{{
			Path:  home + "/hermes-agent/.hermes/bin/hermes",
			Args:  []string{home + "/hermes-agent/.hermes/bin/hermes", "gateway", "run"},
			Flags: []string{"privileged"},
		}},
	} {
		original := props[key]
		props[key] = dbus.MakeVariant(value)
		_, err = verifySystemd(props, home, peer, systemdTestManager, systemdTestDeployment)
		require.Error(t, err, key)
		props[key] = original
	}
}

func TestGatewaySystemdPythonBootstrap(t *testing.T) {
	t.Parallel()
	home := systemdTestHome
	peer := controlPeer{pid: 42, uid: 1000}
	const python = "/opt/python/bin/python3.13"
	const preamble = "import os, sys, runpy; os.environ.pop('PYTHONHOME', None); os.environ.pop('PYTHONPATH', None); os.environ.pop('VIRTUAL_ENV', None); sys.path.insert(0, '/home/user/.hermes/hermes-agent'); os.environ['HERMES_HOME'] = os.environ.get('HERMES_HOME') or '/home/user/.hermes'; import hermes_bootstrap; "
	props := stockSystemdFixture(home, peer.pid)
	for key, module := range map[string]string{"ExecStart": "hermes_cli.main", "ExecStop": "gateway.systemd_stop_mark", "ExecStopPost": "gateway.cgroup_cleanup"} {
		args := []string{python, "-I", "-c", preamble + "runpy.run_module('" + module + "', run_name='__main__', alter_sys=True)"}
		if key == "ExecStart" {
			args = append(args, "gateway", "run")
		}
		putSystemdCommand(props, key, systemdCommand{Path: python, Args: args, IgnoreFailure: key != "ExecStart"})
	}
	binding, err := verifySystemd(props, home, peer, systemdTestManager, systemdTestDeployment)
	require.NoError(t, err)
	assert.True(t, binding.sharedCleanup)
	foreign := systemdTestDeployment
	foreign.peerExecutable = "/different/python3.13"
	_, err = verifySystemd(props, home, peer, systemdTestManager, foreign)
	require.Error(t, err)
	start, ok := property[[]systemdCommand](props, "ExecStart")
	require.True(t, ok)
	start[0].Args[3] += "; print('unknown')"
	putSystemdCommand(props, "ExecStart", start...)
	_, err = verifySystemd(props, home, peer, systemdTestManager, systemdTestDeployment)
	require.Error(t, err)
}

func TestGatewaySystemdLoadedServiceConsent(t *testing.T) {
	t.Parallel()
	for _, scenario := range []string{"shared", "private", "unknown hook", "reload", "bus replaced", "shadowed", "wrong cgroup", "owner lost"} {
		t.Run(scenario, func(t *testing.T) {
			t.Parallel()
			op, fixture := newOperatorFixture(t)
			fixture.uid = 1000
			home := "/account"
			manager := systemdTestManager
			type scopeState struct {
				gatewayPID     int
				commandRunning bool
			}
			scope := scopeState{gatewayPID: 998, commandRunning: true}
			before := scope
			var calls []string
			var inspectedPID uint32
			cleanup := scenario != "private"
			reader := systemdReader{
				busID: func(context.Context) (string, error) {
					calls = append(calls, "bus")
					return manager.bus, nil
				},
				owner: func(context.Context) (string, error) {
					calls = append(calls, "owner")
					if scenario == "owner lost" && len(calls) == 9 {
						return ":1.2", nil
					}
					return manager.owner, nil
				},
				uid: func(_ context.Context, owner string) (uint32, error) {
					calls = append(calls, "uid")
					assert.Equal(t, manager.owner, owner)
					return fixture.uid, nil
				},
				unit: func(_ context.Context, owner, key string) (dbus.ObjectPath, error) {
					calls = append(calls, "unit")
					assert.Equal(t, manager.owner, owner)
					assert.Equal(t, systemdKey, key)
					return manager.unit, nil
				},
				unitByPID: func(_ context.Context, owner string, pid uint32) (dbus.ObjectPath, error) {
					calls = append(calls, "unit by PID")
					assert.Equal(t, manager.owner, owner)
					inspectedPID = pid
					if scenario == "wrong cgroup" {
						return "/other", nil
					}
					return manager.unit, nil
				},
				properties: func(_ context.Context, owner string, unit dbus.ObjectPath, iface string) (map[string]dbus.Variant, error) {
					calls = append(calls, iface)
					assert.Equal(t, manager.owner, owner)
					assert.Equal(t, manager.unit, unit)
					if strings.HasSuffix(iface, ".Unit") {
						return nil, nil
					}
					props := stockSystemdFixture(fixture.home, int(inspectedPID))
					// Fake the manager's observation after a supervised exit.
					// The Worker never inspects the unrelated scope or runs a hook.
					if inspectedPID == 124 && cleanup {
						scope.commandRunning = false
					}
					if !cleanup {
						putSystemdCommand(props, "ExecStopPost")
					}
					if scenario == "unknown hook" {
						putSystemdCommand(props, "ExecStopPost", systemdCommand{Path: "/unknown", Args: []string{"/unknown"}, IgnoreFailure: true})
					}
					return props, nil
				},
				environment: func(_ context.Context, owner string) ([]string, error) {
					assert.Equal(t, manager.owner, owner)
					calls = append(calls, "environment")
					return manager.environment, nil
				},
				deployment: func(home string, pid int) (gatewayDeployment, error) {
					assert.Equal(t, fixture.home, home)
					assert.Equal(t, int(inspectedPID), pid)
					calls = append(calls, "deployment")
					deployment := systemdTestDeployment
					deployment.root = home + "/hermes-agent"
					deployment.readLauncher = func(string) ([]byte, error) {
						return renderSystemdLauncherFixture(deployment.root, deployment.peerExecutable)
					}
					return deployment, nil
				},
			}
			op.service = reader.binding
			review, submit := newGatewayRPCFixture(t, home, op)
			receipt := review()
			inspectionCalls := func(cleanup bool) []string {
				calls := []string{"bus", "owner", "uid", "unit", "unit by PID", systemdService + ".Unit", systemdService + ".Service"}
				if cleanup {
					calls = append(calls, "environment")
				}
				return append(calls, "owner", "deployment")
			}
			wantCalls := inspectionCalls(cleanup)
			switch scenario {
			case "unknown hook", "wrong cgroup", "owner lost":
				if scenario == "owner lost" {
					require.Equal(t, leapmuxv1.GatewayReviewRefusal_GATEWAY_REVIEW_REFUSAL_STALE, receipt.GetRefusal())
					wantCalls = wantCalls[:9]
				} else {
					require.Equal(t, leapmuxv1.GatewayReviewRefusal_GATEWAY_REVIEW_REFUSAL_UNSUPPORTED, receipt.GetRefusal())
				}
				if scenario == "wrong cgroup" {
					wantCalls = wantCalls[:5]
				}
				assert.Empty(t, receipt.GetReviewed().GetInstanceKey())
				assert.Empty(t, receipt.GetReviewed().GetReviewId())
				assert.Zero(t, fixture.signals)
				assert.Equal(t, wantCalls, calls)
				assert.Equal(t, before, scope)
				return
			}
			require.NotNil(t, receipt.GetReviewed())
			require.NotEmpty(t, receipt.GetReviewed().GetReviewId())
			assert.Equal(t, cleanup, receipt.GetReviewed().GetHasSharedCleanup())
			assert.Zero(t, fixture.signals)
			assert.Equal(t, wantCalls, calls)
			assert.Equal(t, before, scope)
			if scenario == "reload" {
				cleanup = false
			}
			if scenario == "shadowed" {
				manager.environment = []string{"PATH=/different:/usr/bin"}
			}
			if scenario == "bus replaced" {
				manager.bus = "abcdef1234567890abcdef1234567890"
			}
			outcome := submit(receipt.GetReviewed().GetReviewId())
			if scenario == "shadowed" || scenario == "reload" || scenario == "bus replaced" {
				require.Equal(t, leapmuxv1.GatewayRestartOutcome_GATEWAY_RESTART_OUTCOME_STALE, outcome)
				assert.Zero(t, fixture.signals)
				assert.EqualValues(t, 123, inspectedPID)
				assert.Equal(t, append(slices.Clone(wantCalls), inspectionCalls(cleanup)...), calls)
				assert.Equal(t, before, scope)
				return
			}
			require.Equal(t, leapmuxv1.GatewayRestartOutcome_GATEWAY_RESTART_OUTCOME_READY, outcome)
			assert.Equal(t, 1, fixture.signals)
			assert.Equal(t, slices.Repeat(wantCalls, 4), calls)
			assert.Equal(t, scopeState{gatewayPID: before.gatewayPID, commandRunning: !cleanup}, scope)
		})
	}
}

func TestGatewaySystemdCleanupManager(t *testing.T) {
	t.Parallel()
	home := systemdTestHome
	peer := controlPeer{pid: 42, uid: 1000}
	alternateRuntime := t.TempDir()
	require.NoError(t, os.Chmod(alternateRuntime, 0700))
	for _, entry := range []string{
		"XDG_RUNTIME_DIR=" + alternateRuntime,
		"DBUS_SESSION_BUS_ADDRESS=unix:path=" + filepath.Join(alternateRuntime, "bus"),
	} {
		t.Run(entry[:strings.IndexByte(entry, '=')], func(t *testing.T) {
			t.Parallel()
			props := stockSystemdFixture(home, peer.pid)
			props["Environment"] = dbus.MakeVariant([]string{"HERMES_HOME=" + home, "HERMES_SUPERVISED_CHILD=1", entry})
			_, err := verifySystemd(props, home, peer, systemdTestManager, systemdTestDeployment)
			require.Error(t, err)

			props = stockSystemdFixture(home, peer.pid)
			manager := systemdTestManager
			manager.environment = []string{entry, "PATH=/usr/bin"}
			_, err = verifySystemd(props, home, peer, manager, systemdTestDeployment)
			require.Error(t, err)

			props["Environment"] = dbus.MakeVariant([]string{
				"HERMES_HOME=" + home, "HERMES_SUPERVISED_CHILD=1",
				"XDG_RUNTIME_DIR=/run/user/1000", "DBUS_SESSION_BUS_ADDRESS=unix:path=/run/user/1000/bus",
			})
			binding, err := verifySystemd(props, home, peer, manager, systemdTestDeployment)
			require.NoError(t, err)
			assert.True(t, binding.sharedCleanup)
		})
	}
}

func TestGatewaySystemdManagedLauncherChanges(t *testing.T) {
	t.Parallel()
	for _, scenario := range []string{"symlink", "same path"} {
		t.Run(scenario, func(t *testing.T) {
			t.Parallel()
			op, fixture := newOperatorFixture(t)
			opRoot, err := filepath.EvalSymlinks(t.TempDir())
			require.NoError(t, err)
			fixture.home = filepath.Join(opRoot, ".hermes")
			fixture.uid = uint32(os.Geteuid())
			root := filepath.Join(fixture.home, "hermes-agent")
			launcher := filepath.Join(root, ".hermes", "bin", "hermes")
			require.NoError(t, os.MkdirAll(filepath.Dir(launcher), 0700))
			testutil.WriteExecutable(t, launcher, string(stockSystemdLauncherFixture(t, root, systemdTestDeployment.peerExecutable)))
			replacement := filepath.Join(opRoot, "replacement")
			testutil.WriteExecutable(t, replacement, "#!/bin/sh\nexit 1\n")
			op.service = func(_ context.Context, home string, peer controlPeer) (serviceBinding, error) {
				deployment := systemdTestDeployment
				deployment.root = root
				deployment.resolveExecutable = func(path string) (string, error) {
					if path == deployment.peerExecutable {
						return path, nil
					}
					return filepath.EvalSymlinks(path)
				}
				deployment.readLauncher = func(path string) ([]byte, error) {
					return readOwnedGatewayFile(path, 64<<10, 0022, 0100)
				}
				return verifySystemd(stockSystemdFixture(home, peer.pid), home, peer, systemdTestManager, deployment)
			}
			review, submit := newGatewayRPCFixture(t, opRoot, op)
			receipt := review()
			require.NotNil(t, receipt.GetReviewed())
			switch scenario {
			case "symlink":
				require.NoError(t, os.Remove(launcher))
				require.NoError(t, os.Symlink(replacement, launcher))
			case "same path":
				testutil.WriteExecutable(t, launcher, "#!/bin/sh\nexit 1\n")
			}
			require.Equal(t, leapmuxv1.GatewayRestartOutcome_GATEWAY_RESTART_OUTCOME_STALE, submit(receipt.GetReviewed().GetReviewId()))
			assert.Zero(t, fixture.signals)
			require.Equal(t, leapmuxv1.GatewayReviewRefusal_GATEWAY_REVIEW_REFUSAL_UNSUPPORTED, review().GetRefusal())
		})
	}
}

func stockSystemdLauncherFixture(t *testing.T, root, interpreter string) []byte {
	t.Helper()
	raw, err := renderSystemdLauncherFixture(root, interpreter)
	require.NoError(t, err)
	return raw
}

func renderSystemdLauncherFixture(root, interpreter string) ([]byte, error) {
	raw, err := os.ReadFile("testdata/systemd/hermes-launcher.txt")
	if err != nil {
		return nil, err
	}
	return []byte(strings.NewReplacer("/fixture/checkout", root, "/fixture/bin/python3", interpreter).Replace(string(raw))), nil
}

func TestGatewaySystemdQuotedLauncherRoot(t *testing.T) {
	t.Parallel()
	// These literals come from Python repr inside the shell-quoted script.
	const plain = `'"'"'/fixture/checkout'"'"'`
	for _, tc := range []struct{ root, literal string }{
		{`/opt/owner's checkout`, `"/opt/owner'"'"'s checkout"`},
		{`/opt/test\checkout`, `'"'"'/opt/test\\checkout'"'"'`},
		{`/opt/both'and"quotes`, `'"'"'/opt/both\'"'"'and"quotes'"'"'`},
		{`/opt/fixture/checkout`, `'"'"'/opt/fixture/checkout'"'"'`},
	} {
		t.Run(tc.root, func(t *testing.T) {
			t.Parallel()
			deployment := systemdTestDeployment
			deployment.root = tc.root
			template := stockSystemdLauncherFixture(t, "/fixture/checkout", deployment.peerExecutable)
			script := strings.ReplaceAll(string(template), plain, tc.literal)
			deployment.readLauncher = func(string) ([]byte, error) { return []byte(script), nil }
			path := filepath.Join(deployment.root, ".hermes/bin/hermes")
			require.True(t, verifyGatewayLauncher(path, deployment).verified)
			script = strings.Replace(script, tc.literal, plain, 1)
			assert.False(t, verifyGatewayLauncher(path, deployment).verified)
		})
	}
}
