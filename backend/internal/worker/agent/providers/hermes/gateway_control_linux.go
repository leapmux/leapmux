package hermes

import (
	"context"
	"fmt"
	"os/user"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/godbus/dbus/v5"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"golang.org/x/sys/unix"
)

const systemdKey = "hermes-gateway.service"

func gatewayPeer(fd int) (controlPeer, error) {
	cred, err := unix.GetsockoptUcred(fd, unix.SOL_SOCKET, unix.SO_PEERCRED)
	if err != nil {
		return controlPeer{}, err
	}
	return controlPeer{pid: int(cred.Pid), uid: cred.Uid}, nil
}

type pidTarget int

func openGatewayTarget(peer controlPeer) (signalTarget, error) {
	fd, err := unix.PidfdOpen(peer.pid, 0)
	if err != nil {
		return nil, agent.ErrGatewayUnsupported
	}
	return pidTarget(fd), nil
}
func (p pidTarget) signalRestart() error { return unix.PidfdSendSignal(int(p), unix.SIGUSR1, nil, 0) }
func (p pidTarget) close()               { _ = unix.Close(int(p)) }
func (p pidTarget) exited() (bool, error) {
	fds := []unix.PollFd{{Fd: int32(p), Events: unix.POLLIN}}
	_, err := unix.Poll(fds, 0)
	return fds[0].Revents&unix.POLLIN != 0, err
}

type systemdCommand struct {
	Path                                                   string
	Args                                                   []string
	IgnoreFailure                                          bool
	Started, StartedMonotonic, Finished, FinishedMonotonic uint64
	PID                                                    uint32
	Code, Status                                           int32
}
type exitPolicy struct{ Codes, Signals []int32 }

var emptyUnitLists = []string{"OnSuccess", "OnFailure", "DropInPaths", "PropagatesStopTo", "BoundBy", "ConsistsOf", "UnsetEnvironment", "PassEnvironment"}

func property[T any](props map[string]dbus.Variant, key string) (T, bool) {
	var value T
	v, ok := props[key]
	if !ok || v.Signature() != dbus.SignatureOf(value) || v.Store(&value) != nil {
		return value, false
	}
	return value, true
}

func verifySystemd(props map[string]dbus.Variant, home string, peer controlPeer, owner string) (serviceBinding, error) {
	invalid := agent.ErrGatewayUnsupported
	fragment := filepath.Join(filepath.Dir(home), ".config/systemd/user", systemdKey)
	for key, want := range map[string]any{
		"Id": systemdKey, "MainPID": uint32(peer.pid), "ActiveState": "active",
		"LoadState": "loaded", "SubState": "running", "FragmentPath": fragment,
		"NeedDaemonReload": false, "DynamicUser": false, "PAMName": "",
		"RootDirectory": "", "RootImage": "", "Restart": "always",
		"WorkingDirectory": home, "SuccessAction": "none", "FailureAction": "none",
	} {
		if props[key].Value() != want {
			return serviceBinding{}, invalid
		}
	}
	username, ok := property[string](props, "User")
	if !ok {
		return serviceBinding{}, invalid
	}
	if username != "" && username != strconv.Itoa(int(peer.uid)) {
		account, err := user.Lookup(username)
		if err != nil || account.Uid != strconv.Itoa(int(peer.uid)) {
			return serviceBinding{}, invalid
		}
	}
	for _, key := range emptyUnitLists {
		if entries, ok := property[[]string](props, key); !ok || len(entries) != 0 {
			return serviceBinding{}, invalid
		}
	}
	files, ok := property[[]struct {
		File   string
		Ignore bool
	}](props, "EnvironmentFiles")
	if !ok || len(files) != 0 {
		return serviceBinding{}, invalid
	}
	env, ok := property[[]string](props, "Environment")
	if !ok || !slices.Contains(env, "HERMES_HOME="+home) || !slices.Contains(env, "HERMES_SUPERVISED_CHILD=1") {
		return serviceBinding{}, invalid
	}
	for _, value := range env {
		if strings.HasPrefix(value, "HERMES_HOME=") && value != "HERMES_HOME="+home ||
			strings.HasPrefix(value, "HERMES_SUPERVISED_CHILD=") && value != "HERMES_SUPERVISED_CHILD=1" {
			return serviceBinding{}, invalid
		}
	}
	for key, code := range map[string]int32{"SuccessExitStatus": 75, "RestartForceExitStatus": 75, "RestartPreventExitStatus": 78} {
		policy, ok := property[exitPolicy](props, key)
		if !ok || len(policy.Signals) != 0 || !slices.Equal(policy.Codes, []int32{code}) {
			return serviceBinding{}, invalid
		}
	}
	for _, key := range []string{"ExecCondition", "ExecStartPre", "ExecStartPost"} {
		if commands, ok := property[[]systemdCommand](props, key); !ok || len(commands) != 0 {
			return serviceBinding{}, invalid
		}
	}
	var command []string
	shared := false
	for _, key := range []string{"ExecStart", "ExecStop", "ExecStopPost"} {
		commands, ok := property[[]systemdCommand](props, key)
		if !ok || len(commands) > 1 {
			return serviceBinding{}, invalid
		}
		if len(commands) == 0 && key != "ExecStart" {
			continue
		}
		if len(commands) != 1 {
			return serviceBinding{}, invalid
		}
		cmd := commands[0]
		root := filepath.Join(home, "hermes-agent")
		// The installed unit ignores failures only for its two cleanup commands.
		if cmd.IgnoreFailure != (key != "ExecStart") || !filepath.IsAbs(cmd.Path) || len(cmd.Args) == 0 || cmd.Args[0] != cmd.Path {
			return serviceBinding{}, invalid
		}
		var args []string
		module := "hermes_cli.main"
		switch key {
		case "ExecStart":
			args = []string{"gateway", "run"}
		case "ExecStop":
			module = "gateway.systemd_stop_mark"
		case "ExecStopPost":
			module = "gateway.cgroup_cleanup"
			shared = true
		}
		expected := []string{cmd.Path}
		if cmd.Path == filepath.Join(root, ".hermes/bin/hermes") {
			if module != "hermes_cli.main" {
				expected = append(expected, "--run-module", module)
			}
		} else if cmd.Path == filepath.Join(root, "venv/bin/python") && !strings.ContainsAny(home, "'\\$") {
			boot := "import os, sys, runpy; os.environ.pop('PYTHONHOME', None); os.environ.pop('PYTHONPATH', None); os.environ.pop('VIRTUAL_ENV', None); sys.path.insert(0, '" + root + "'); os.environ['HERMES_HOME'] = os.environ.get('HERMES_HOME') or '" + home + "'; import hermes_bootstrap; runpy.run_module('" + module + "', run_name='__main__', alter_sys=True)"
			expected = append(expected, "-I", "-c", boot)
		} else {
			return serviceBinding{}, invalid
		}
		if !slices.Equal(cmd.Args, append(expected, args...)) || len(command) > 0 && command[0] != cmd.Path {
			return serviceBinding{}, invalid
		}
		command = append(command, cmd.Args...)
	}
	return serviceBinding{service: systemdUser, uid: peer.uid, home: home, domain: owner, key: systemdKey, definition: fragment, command: strings.Join(command, "\x00"), policy: "always/75/78", sharedCleanup: shared}, nil
}

func readServiceBinding(ctx context.Context, home string, peer controlPeer) (serviceBinding, error) {
	invalid := agent.ErrGatewayUnsupported
	conn, err := dbus.Connect(fmt.Sprintf("unix:path=/run/user/%d/bus", peer.uid), dbus.WithContext(ctx))
	if err != nil {
		return serviceBinding{}, invalid
	}
	defer func() { _ = conn.Close() }()
	const service = "org.freedesktop.systemd1"
	bus := conn.BusObject()
	getOwner := func() string {
		var id string
		if bus.CallWithContext(ctx, "org.freedesktop.DBus.GetNameOwner", 0, service).Store(&id) != nil {
			return ""
		}
		return id
	}
	owner := getOwner()
	var uid uint32
	if !strings.HasPrefix(owner, ":") || bus.CallWithContext(ctx, "org.freedesktop.DBus.GetConnectionUnixUser", 0, owner).Store(&uid) != nil || uid != peer.uid {
		return serviceBinding{}, invalid
	}
	manager := conn.Object(owner, "/org/freedesktop/systemd1")
	var unit, byPID dbus.ObjectPath
	if manager.CallWithContext(ctx, service+".Manager.GetUnit", 0, systemdKey).Store(&unit) != nil || manager.CallWithContext(ctx, service+".Manager.GetUnitByPID", 0, uint32(peer.pid)).Store(&byPID) != nil || unit != byPID {
		return serviceBinding{}, invalid
	}
	props := map[string]dbus.Variant{}
	for _, iface := range []string{".Unit", ".Service"} {
		var values map[string]dbus.Variant
		if conn.Object(owner, unit).CallWithContext(ctx, "org.freedesktop.DBus.Properties.GetAll", 0, service+iface).Store(&values) != nil {
			return serviceBinding{}, invalid
		}
		for k, v := range values {
			props[k] = v
		}
	}
	if owner != getOwner() {
		return serviceBinding{}, agent.ErrGatewayStale
	}
	return verifySystemd(props, home, peer, owner)
}
