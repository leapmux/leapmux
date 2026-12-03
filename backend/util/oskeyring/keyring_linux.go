//go:build linux

package oskeyring

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"strings"
)

func platformGet(ctx context.Context, key Key) ([]byte, bool, error) {
	return linuxGetWithBinary(ctx, "secret-tool", key)
}

func platformSet(ctx context.Context, key Key, secret []byte) error {
	return linuxSetWithBinary(ctx, "secret-tool", key, secret)
}

func platformDelete(ctx context.Context, key Key) error {
	return linuxDeleteWithBinary(ctx, "secret-tool", key)
}

func platformProbeAccess(Key) AccessState {
	return AccessSilent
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
