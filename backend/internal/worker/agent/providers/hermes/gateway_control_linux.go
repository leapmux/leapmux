package hermes

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/godbus/dbus/v5"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"golang.org/x/sys/unix"
)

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

func readServiceBinding(ctx context.Context, home string, peer controlPeer) (serviceBinding, error) {
	runtimeDir := systemdRuntimeDir(peer.uid)
	dir, dirErr := os.Lstat(runtimeDir)
	busInfo, busErr := os.Lstat(filepath.Join(runtimeDir, "bus"))
	if dirErr != nil || busErr != nil || !privateGatewayNode(dir, os.ModeDir, 0022) || !privateGatewayNode(busInfo, os.ModeSocket, 0) {
		return serviceBinding{}, agent.ErrGatewayUnsupported
	}
	conn, err := dbus.Connect(systemdBusAddress(runtimeDir), dbus.WithContext(ctx))
	if err != nil {
		return serviceBinding{}, agent.ErrGatewayUnsupported
	}
	defer func() { _ = conn.Close() }()
	bus := conn.BusObject()
	manager := func(owner string) dbus.BusObject {
		return conn.Object(owner, "/org/freedesktop/systemd1")
	}
	reader := systemdReader{
		busID: func(ctx context.Context) (string, error) {
			var id string
			err := bus.CallWithContext(ctx, "org.freedesktop.DBus.GetId", 0).Store(&id)
			return id, err
		},
		owner: func(ctx context.Context) (string, error) {
			var owner string
			err := bus.CallWithContext(ctx, "org.freedesktop.DBus.GetNameOwner", 0, systemdService).Store(&owner)
			return owner, err
		},
		uid: func(ctx context.Context, owner string) (uint32, error) {
			var uid uint32
			err := bus.CallWithContext(ctx, "org.freedesktop.DBus.GetConnectionUnixUser", 0, owner).Store(&uid)
			return uid, err
		},
		unit: func(ctx context.Context, owner, key string) (dbus.ObjectPath, error) {
			var unit dbus.ObjectPath
			err := manager(owner).CallWithContext(ctx, systemdService+".Manager.GetUnit", 0, key).Store(&unit)
			return unit, err
		},
		unitByPID: func(ctx context.Context, owner string, pid uint32) (dbus.ObjectPath, error) {
			var unit dbus.ObjectPath
			err := manager(owner).CallWithContext(ctx, systemdService+".Manager.GetUnitByPID", 0, pid).Store(&unit)
			return unit, err
		},
		properties: func(ctx context.Context, owner string, unit dbus.ObjectPath, iface string) (map[string]dbus.Variant, error) {
			var values map[string]dbus.Variant
			err := conn.Object(owner, unit).CallWithContext(ctx, "org.freedesktop.DBus.Properties.GetAll", 0, iface).Store(&values)
			return values, err
		},
		environment: func(ctx context.Context, owner string) ([]string, error) {
			var value dbus.Variant
			err := manager(owner).CallWithContext(ctx, "org.freedesktop.DBus.Properties.Get", 0, systemdService+".Manager", "Environment").Store(&value)
			if err != nil || value.Signature() != dbus.SignatureOf([]string{}) {
				return nil, agent.ErrGatewayUnsupported
			}
			var entries []string
			err = value.Store(&entries)
			return entries, err
		},
		deployment: readSystemdDeployment,
	}
	return reader.binding(ctx, home, peer)
}

func readSystemdDeployment(home string, pid int) (gatewayDeployment, error) {
	root, err := filepath.EvalSymlinks(filepath.Join(home, "hermes-agent"))
	if err != nil {
		return gatewayDeployment{}, err
	}
	executable, err := os.Readlink(fmt.Sprintf("/proc/%d/exe", pid))
	if err != nil || !filepath.IsAbs(executable) || strings.HasSuffix(executable, " (deleted)") {
		return gatewayDeployment{}, agent.ErrGatewayUnsupported
	}
	return gatewayDeployment{
		root: root, peerExecutable: executable, cleanupPath: resolveCleanupTool, resolveExecutable: filepath.EvalSymlinks,
		readLauncher: func(path string) ([]byte, error) {
			return readOwnedGatewayFile(path, 64<<10, 0022, 0100)
		},
	}, nil
}
