package permissions

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/leapmux/leapmux/internal/worker/computer"
	"github.com/leapmux/leapmux/util/accountpaths"
)

// probeGate serializes helper permission probes so concurrent polls never pile
// up overlapping LeapMux Computer Use processes.
var probeGate = make(chan struct{}, 1)

// FullDiskAccess opens a protected file without reading any of its contents.
// The system database exists even before an account has used Safari or Mail.
func FullDiskAccess() bool {
	if accountpaths.InTestBinary() {
		return true
	}
	file, err := os.Open("/Library/Application Support/com.apple.TCC/TCC.db")
	if err != nil {
		return accessAllowed(err)
	}
	_ = file.Close()
	return true
}

func Open(ctx context.Context, pane Pane) error {
	url, err := pane.URL()
	if err != nil {
		return err
	}
	if accountpaths.InTestBinary() {
		return errors.New("opening System Settings is disabled in tests")
	}
	return exec.CommandContext(ctx, "/usr/bin/open", url).Run()
}

// InspectHelper runs a fresh preflight under the helper's own identity. macOS
// can keep returning an old Screen Recording decision in the same process.
// The caller holds the Worker directory lease until the copy is ready.
func InspectHelper(ctx context.Context, dir, binary string, ask bool) (Grants, error) {
	if accountpaths.InTestBinary() {
		return Grants{}, errors.New("native permissions disabled in tests")
	}
	path, err := computer.StageMacOSCompanion(dir, binary)
	if err != nil {
		return Grants{}, err
	}
	bundle, ok := computer.ResolveMacOSCompanionAppBundle(path)
	if !ok {
		return Grants{}, errors.New("install the complete package to use LeapMux Computer Use")
	}
	args := []string{"--permissions"}
	if ask {
		args = append(args, "--request-screen-recording")
	}
	return inspectGrantsWith(ctx, bundle, 12*time.Second, runOpenBundle, args...)
}

func inspectGrantsWith(
	ctx context.Context,
	bundle string,
	timeout time.Duration,
	launch func(ctx context.Context, bundle, output, pidFile string, arguments []string) error,
	arguments ...string,
) (Grants, error) {
	data, err := appReportWith(ctx, bundle, timeout, launch, arguments...)
	if err != nil {
		return Grants{}, err
	}
	var grants Grants
	if err := json.Unmarshal(data, &grants); err != nil {
		return Grants{}, fmt.Errorf("incomplete permission report from %s: %w", filepath.Base(bundle), err)
	}
	return grants, nil
}

func DesktopHelper(ctx context.Context, dir string, ask bool) (Grants, error) {
	return InspectHelper(ctx, dir, computer.LocateCompanionBinary(), ask)
}

func appReport(ctx context.Context, bundle string, arguments ...string) ([]byte, error) {
	if accountpaths.InTestBinary() {
		return nil, errors.New("native permissions disabled in tests")
	}
	return appReportWith(ctx, bundle, 12*time.Second, runOpenBundle, arguments...)
}

func runOpenBundle(ctx context.Context, bundle, output, pidFile string, arguments []string) error {
	args := append([]string{"-n", "-g", "-W", "--stdout", output, "-a", bundle, "--args", "--pid-file", pidFile}, arguments...)
	return exec.CommandContext(ctx, "/usr/bin/open", args...).Run()
}

func appReportWith(
	ctx context.Context,
	bundle string,
	timeout time.Duration,
	launch func(ctx context.Context, bundle, output, pidFile string, arguments []string) error,
	arguments ...string,
) ([]byte, error) {
	select {
	case probeGate <- struct{}{}:
		defer func() { <-probeGate }()
	case <-ctx.Done():
		return nil, fmt.Errorf("check %s: %w", filepath.Base(bundle), ctx.Err())
	}
	tmp, err := os.MkdirTemp("", "leapmux-access-*")
	if err != nil {
		return nil, err
	}
	defer func() { _ = os.RemoveAll(tmp) }()
	output := filepath.Join(tmp, "permissions")
	pidFile := filepath.Join(tmp, "pid")
	probe, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	// LaunchServices can lose the PID of a short-lived app before open -W
	// attaches. A complete report is still authoritative, but an empty file
	// after a failed or timed-out launch must surface runErr and terminate any
	// orphaned helper process.
	runErr := launch(probe, bundle, output, pidFile, arguments)
	if probe.Err() != nil {
		terminateHelperPID(pidFile)
	}
	data, err := os.ReadFile(output)
	if err != nil {
		return nil, fmt.Errorf("check %s: %w", filepath.Base(bundle), errors.Join(runErr, err))
	}
	if len(bytes.TrimSpace(data)) == 0 {
		if runErr != nil {
			return nil, fmt.Errorf("check %s: %w", filepath.Base(bundle), runErr)
		}
		if probe.Err() != nil {
			return nil, fmt.Errorf("check %s: %w", filepath.Base(bundle), probe.Err())
		}
		return nil, fmt.Errorf("check %s: empty permission report", filepath.Base(bundle))
	}
	return data, nil
}

// terminateHelperPID stops a helper launched through LaunchServices (`open -W`)
// that outlived its timeout. Checking that the process command line carries the
// unique temporary pidFile path prevents signaling an unrelated reused PID.
func terminateHelperPID(pidFile string) {
	raw, err := os.ReadFile(pidFile)
	if err != nil {
		return
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	if err != nil || pid <= 0 {
		return
	}
	if !pidMatchesMarker(pid, pidFile) {
		return
	}
	_ = syscall.Kill(pid, syscall.SIGTERM)
	deadline := time.Now().Add(250 * time.Millisecond)
	for time.Now().Before(deadline) {
		if errors.Is(syscall.Kill(pid, 0), syscall.ESRCH) {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	if pidMatchesMarker(pid, pidFile) {
		_ = syscall.Kill(pid, syscall.SIGKILL)
	}
}

func pidMatchesMarker(pid int, marker string) bool {
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	out, err := exec.CommandContext(ctx, "/bin/ps", "-p", strconv.Itoa(pid), "-o", "command=").Output()
	if err != nil {
		return false
	}
	return strings.Contains(string(out), marker)
}

// VerifyDirectAccess is a one-shot local action. Passive checks, status, and
// the Worker never request a picture to report a permission.
func VerifyDirectAccess(ctx context.Context, dir, binary string) error {
	path := computer.MacOSCompanionPath(dir, binary)
	bundle, ok := computer.ResolveMacOSCompanionAppBundle(path)
	if !ok {
		return errors.New("cannot locate the installed helper")
	}
	data, err := appReport(ctx, bundle, "--permissions", "--check-direct-access")
	if err != nil {
		return err
	}
	var result struct {
		Direct bool `json:"direct_access"`
	}
	if err := json.Unmarshal(data, &result); err != nil {
		return fmt.Errorf("incomplete permission report from %s: %w", filepath.Base(bundle), err)
	}
	if !result.Direct {
		return errors.New("macOS did not allow direct screen access")
	}
	return nil
}

func VerifyDesktop(ctx context.Context, dir string) error {
	return VerifyDirectAccess(ctx, dir, computer.LocateCompanionBinary())
}

// Only a refusal establishes that access is missing. A moved or unavailable
// probe file must never prevent Solo from launching.
func accessAllowed(err error) bool {
	return !errors.Is(err, syscall.EPERM) && !errors.Is(err, syscall.EACCES)
}
