//go:build linux

package oskeyring

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/godbus/dbus/v5"
)

// linuxAccessProbeTimeout limits the D-Bus search of ProbeAccess, which can
// start the Secret Service daemon through D-Bus activation.
const linuxAccessProbeTimeout = 2 * time.Second

func platformGet(ctx context.Context, key Key) ([]byte, bool, error) {
	return linuxGetWithBinary(ctx, "secret-tool", key)
}

func platformSet(ctx context.Context, key Key, secret []byte) error {
	return linuxSetWithBinary(ctx, "secret-tool", key, secret)
}

func platformDelete(ctx context.Context, key Key) error {
	return linuxDeleteWithBinary(ctx, "secret-tool", key)
}

func platformProbeAccess(key Key) AccessState {
	ctx, cancel := context.WithTimeout(context.Background(), linuxAccessProbeTimeout)
	defer cancel()
	return linuxProbeAccessWith(ctx, key, searchSecretService)
}

// searchSecretService searches the Secret Service on the session bus.
func searchSecretService(ctx context.Context, attrs map[string]string) (unlocked, locked []string, err error) {
	addr := linuxSessionBusAddress(os.Getenv, os.Getuid, os.Stat)
	if addr == "" {
		return nil, nil, errors.New("D-Bus session bus is not available")
	}
	return searchSecretServiceAt(ctx, addr, attrs)
}

// searchSecretServiceAt calls org.freedesktop.Secret.Service.SearchItems on the
// bus at addr. The method only reports matches, split into unlocked and locked
// items, and never unlocks a collection.
func searchSecretServiceAt(ctx context.Context, addr string, attrs map[string]string) (unlocked, locked []string, err error) {
	conn, err := dbus.Connect(addr, dbus.WithContext(ctx))
	if err != nil {
		return nil, nil, fmt.Errorf("connect to the D-Bus session bus: %w", err)
	}
	defer func() { _ = conn.Close() }()

	var unlockedPaths, lockedPaths []dbus.ObjectPath
	err = conn.Object("org.freedesktop.secrets", "/org/freedesktop/secrets").
		CallWithContext(ctx, "org.freedesktop.Secret.Service.SearchItems", 0, attrs).
		Store(&unlockedPaths, &lockedPaths)
	if err != nil {
		return nil, nil, fmt.Errorf("search the Secret Service: %w", err)
	}
	return objectPathStrings(unlockedPaths), objectPathStrings(lockedPaths), nil
}

func objectPathStrings(paths []dbus.ObjectPath) []string {
	out := make([]string, len(paths))
	for i, p := range paths {
		out[i] = string(p)
	}
	return out
}

func platformCheckAvailability(ctx context.Context) Status {
	return checkLinuxAvailabilityWith(ctx, linuxAvailabilityDeps{
		lookPath:  exec.LookPath,
		getenv:    os.Getenv,
		stat:      os.Stat,
		getuid:    os.Getuid,
		probeTool: defaultLinuxProbeTool,
	})
}

func defaultLinuxProbeTool(ctx context.Context, binaryPath string) error {
	cmd := exec.CommandContext(ctx, binaryPath, "lookup", "service", "leapmux-availability-probe", "account", "probe")
	cmd.Stdin = nil
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err == nil {
		return nil
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) && exitErr.ExitCode() == 1 && strings.TrimSpace(stderr.String()) == "" {
		return nil
	}
	if msg := strings.TrimSpace(stderr.String()); msg != "" {
		return errors.New(msg)
	}
	return err
}
