package computer

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/shirou/gopsutil/v4/process"

	"github.com/leapmux/leapmux/generated/contracts"
	"github.com/leapmux/leapmux/util/procutil"
)

// CompanionLaunchSpec describes one per-user authorized companion launch.
// The companion always runs under the current user's desktop session identity;
// LeapMux never elevates, creates privileged services, or switches users/sessions.
type CompanionLaunchSpec struct {
	DataDir        string
	BinaryPath     string
	SocketEndpoint string
	OpenH264Path   string
}

// args returns the command line of the companion, which is the same on each system.
func (s CompanionLaunchSpec) args() []string {
	args := []string{"--socket", s.SocketEndpoint}
	if strings.TrimSpace(s.OpenH264Path) != "" {
		args = append(args, "--openh264", s.OpenH264Path)
	}
	return args
}

// CompanionProcess represents one supervised per-user companion process.
type CompanionProcess interface {
	// Wait returns when the process ended. Each caller gets the same result.
	Wait() error
	// Attach gives the process ID of the companion that connected to the Worker. On
	// macOS the launched process is not the companion, and Stop must end both.
	Attach(pid int)
	// Stop waits for graceful exit (following IPC EOF) within ctx's deadline,
	// sends a graceful termination signal if still alive, and kills only as
	// a last resort if ctx expires.
	Stop(ctx context.Context) error
}

// CompanionLauncher starts the per-user companion process for spec.
type CompanionLauncher func(ctx context.Context, spec CompanionLaunchSpec) (CompanionProcess, error)

// LocateCompanionBinary resolves the per-user companion binary using shared
// lookup order: LEAPMUX_COMPUTER_BIN, the candidates of this system (extraDirs,
// the layouts around the executable, and DefaultCompanionInstallDir), and PATH.
// Non-executable files on Unix are rejected.
//
// It returns the first companion that this system can start. When there is none, it
// returns the first executable that it skipped, so the caller can tell the user about
// it. CanStartCompanion tells the two apart.
func LocateCompanionBinary(extraDirs ...string) string {
	return firstStartable(companionExecutables(extraDirs), CanStartCompanion)
}

func firstStartable(paths []string, canStart func(string) bool) string {
	if i := slices.IndexFunc(paths, canStart); i >= 0 {
		return paths[i]
	}
	if len(paths) == 0 {
		return ""
	}
	return paths[0]
}

// CanStartCompanion reports whether the Worker can start the companion at path on this
// system. macOS gives the permissions to an application, so a program outside
// LeapMux Computer Use.app cannot get them.
func CanStartCompanion(path string) bool {
	if runtime.GOOS == "darwin" {
		_, inBundle := ResolveMacOSCompanionAppBundle(path)
		return inBundle
	}
	return isExecutableFile(path)
}

// companionExecutables returns each executable of the lookup, the first choice first.
func companionExecutables(extraDirs []string) []string {
	var found []string
	if env := strings.TrimSpace(os.Getenv("LEAPMUX_COMPUTER_BIN")); env != "" && isExecutableFile(env) {
		found = append(found, env)
	}
	exe, err := os.Executable()
	if err != nil {
		exe = ""
	} else if resolved, err := filepath.EvalSymlinks(exe); err == nil {
		exe = resolved
	}
	development := os.Getenv(contracts.EnvDevEndpoint) != "" || os.Getenv(contracts.EnvDevFrontend) != ""
	candidates := companionCandidates(runtime.GOOS, exe, extraDirs, DefaultCompanionInstallDir(), development)
	if candidates == nil {
		return found // The system has no companion.
	}
	for _, candidate := range candidates {
		if isExecutableFile(candidate) {
			found = append(found, candidate)
		}
	}
	if path, err := exec.LookPath(DefaultCompanionBinaryName()); err == nil && isExecutableFile(path) {
		found = append(found, path)
	}
	return found
}

// companionCandidates returns where a companion for goos can be, the first choice
// first: extraDirs, the layouts around the executable exe of the Worker, and
// installDir, unless it is empty. The result is nil for a system without a companion.
//
// In a development run, the Worker of the desktop app runs from desktop/go/bin of the
// repository, and the build puts the companion into its root. A production run never
// looks there, because an unrelated directory can be four levels up.
func companionCandidates(goos, exe string, extraDirs []string, installDir string, development bool) []string {
	var nearExe []string
	inBundle := ""
	binary := "leapmux-computer-use"
	dir := filepath.Dir(exe)
	switch goos {
	case "darwin":
		// Only the bundle has the identity that the permissions of macOS belong to. The
		// program beside the desktop app would run as the desktop app.
		inBundle = filepath.Join("Contents", "MacOS")
		development = false
		if contents := ancestor(dir, 1); contents != "" {
			nearExe = append(nearExe,
				filepath.Join(contents, "Helpers", MacOSCompanionBundleName),
				filepath.Join(contents, "Helpers", "LeapMux Service.app", "Contents", "Helpers", MacOSCompanionBundleName),
				filepath.Join(contents, "Helpers", "LeapMuxComputerUse.app"))
		}
		nearExe = append(nearExe, filepath.Join(dir, MacOSCompanionBundleName))
	case "linux":
		nearExe = append(nearExe, dir)
		// The .deb package has the desktop app in /usr/lib/leapmux-desktop.
		if prefix := ancestor(dir, 2); prefix != "" {
			nearExe = append(nearExe, filepath.Join(prefix, "bin"))
		}
	case "windows":
		binary = "leapmux-computer-use.exe"
		nearExe = append(nearExe, dir, filepath.Join(dir, "cli"))
		// The installer puts leapmux.exe into the directory cli beside the companion.
		if strings.EqualFold(filepath.Base(dir), "cli") {
			nearExe = append(nearExe, filepath.Dir(dir))
		}
	default:
		return nil
	}
	if development {
		if root := ancestor(exe, 4); root != "" {
			nearExe = append(nearExe, root)
		}
	}
	if exe == "" {
		nearExe = nil
	}
	ownDir := func(dir string) string {
		if goos == "darwin" {
			return filepath.Join(dir, MacOSCompanionBundleName)
		}
		return dir
	}
	var dirs []string
	for _, extra := range extraDirs {
		if strings.TrimSpace(extra) != "" {
			dirs = append(dirs, ownDir(extra))
		}
	}
	dirs = append(dirs, nearExe...)
	if installDir != "" {
		dirs = append(dirs, ownDir(installDir))
	}
	candidates := make([]string, 0, len(dirs))
	for _, dir := range dirs {
		candidates = append(candidates, filepath.Join(dir, inBundle, binary))
	}
	return candidates
}

// MissingCompanionHelp tells a user of a goos machine how to get the companion.
func MissingCompanionHelp(goos string) string {
	if goos == "darwin" {
		return "Install the complete macOS download of leapmux or LeapMux Desktop. Both contain LeapMux Computer Use."
	}
	return "Install LeapMux again from https://leapmux.dev/download/. The download for this system also contains LeapMux Computer Use."
}

// ancestor returns the directory that is levels above path, or "" above the root.
func ancestor(path string, levels int) string {
	for range levels {
		parent := filepath.Dir(path)
		if parent == path {
			return ""
		}
		path = parent
	}
	if filepath.Dir(path) == path {
		return ""
	}
	return path
}

// LinuxVirtualBackend returns the program that gives a virtual desktop to a Linux
// Worker: "sway", "xvfb", or "" when PATH has neither.
func LinuxVirtualBackend() string {
	if _, err := exec.LookPath("sway"); err == nil {
		return "sway"
	}
	if _, err := exec.LookPath("Xvfb"); err == nil {
		return "xvfb"
	}
	return ""
}

// ResolveMacOSCompanionAppBundle checks whether binaryPath resides inside the
// packaged or standalone `LeapMux Computer Use.app` bundle
// (`.../LeapMux Computer Use.app/Contents/MacOS/leapmux-computer-use`) and returns that
// `.app` bundle path. It NEVER matches the outer Desktop app bundle (such as
// `LeapMux Desktop.app`), so PrepareMacOSLaunchSpec never invokes the Desktop
// app as the companion.
func ResolveMacOSCompanionAppBundle(binaryPath string) (string, bool) {
	cleaned := filepath.Clean(strings.TrimSpace(binaryPath))
	if cleaned == "" {
		return "", false
	}
	if filepath.Base(cleaned) != "leapmux-computer-use" {
		return "", false
	}
	macOSDir := filepath.Dir(cleaned)
	if filepath.Base(macOSDir) != "MacOS" {
		return "", false
	}
	contentsDir := filepath.Dir(macOSDir)
	if filepath.Base(contentsDir) != "Contents" {
		return "", false
	}
	bundleDir := filepath.Dir(contentsDir)
	base := filepath.Base(bundleDir)
	if base != MacOSCompanionBundleName && base != "LeapMuxComputerUse.app" {
		return "", false
	}
	raw, err := os.ReadFile(filepath.Join(contentsDir, "Info.plist"))
	if err != nil {
		return "", false
	}
	text := string(raw)
	if !strings.Contains(text, "<string>"+MacOSCompanionBundleID+"</string>") || !strings.Contains(text, "<string>leapmux-computer-use</string>") {
		return "", false
	}
	return bundleDir, true
}

// macOS attributes screen capture by a nested helper to its outer application.
func nestedMacOSBundle(bundle string) bool {
	for dir := filepath.Dir(bundle); dir != filepath.Dir(dir); dir = filepath.Dir(dir) {
		if strings.EqualFold(filepath.Ext(dir), ".app") {
			return true
		}
	}
	return false
}

// MacOSCompanionPath returns the executable the Worker runs. Leave a separately
// installed app in its own directory.
func MacOSCompanionPath(dataDir, binary string) string {
	_, target := macOSCompanionPaths(dataDir, binary)
	return target
}

func macOSCompanionPaths(dataDir, binary string) (sourceBundle, executable string) {
	bundle, ok := ResolveMacOSCompanionAppBundle(binary)
	if !ok || !nestedMacOSBundle(bundle) {
		return "", binary
	}
	return bundle, filepath.Join(dataDir, MacOSCompanionBundleName, "Contents", "MacOS", "leapmux-computer-use")
}

// PrepareMacOSLaunchSpec builds the command and arguments for launching the
// macOS companion. For a standalone bundle outside any other app, it uses
// `/usr/bin/open -W -n -g -a <bundle> --args ...` so macOS LaunchServices
// launches the companion under its own separate per-user app identity instead
// of inheriting the leapmux Worker process's TCC attribution.
func PrepareMacOSLaunchSpec(spec CompanionLaunchSpec) (cmdPath string, args []string, usesAppBundle bool) {
	if bundlePath, ok := ResolveMacOSCompanionAppBundle(spec.BinaryPath); ok && !nestedMacOSBundle(bundlePath) {
		// -g keeps the active app in front. With -j, macOS hides the app and each of its windows, also
		// the control indicator, and each control then pauses after 5 seconds. This was found on a real
		// desktop, because no test without one can see it.
		openArgs := append([]string{"-W", "-n", "-g", "-a", bundlePath, "--args"}, spec.args()...)
		return "/usr/bin/open", openArgs, true
	}
	return "", nil, false
}

type osCompanionProcess struct {
	cmd *exec.Cmd
	// launchedPath is the executable of the companion when cmd only launches it, as
	// `/usr/bin/open -W` does. It is empty when cmd is the companion.
	launchedPath string
	once         sync.Once
	// exited closes after err is set, when cmd ended.
	exited chan struct{}
	err    error

	mu sync.Mutex
	// launched is the companion that cmd launched. It is zero before it connects.
	launched procutil.ProcessIdentity
}

// launcherExitWait is how long Stop waits for the launcher after the companion that
// it launched ended.
const launcherExitWait = time.Second

// lastOutput keeps the end of what a process writes to its standard error. The process
// must write no content of the desktop there.
type lastOutput struct {
	mu   sync.Mutex
	tail []byte
}

const maxLastOutput = 1024

func (o *lastOutput) Write(p []byte) (int, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.tail = append(o.tail, p...)
	if excess := len(o.tail) - maxLastOutput; excess > 0 {
		o.tail = append(o.tail[:0], o.tail[excess:]...)
	}
	return len(p), nil
}

// explain adds the output to the error of a process that failed.
func (o *lastOutput) explain(err error) error {
	if err == nil || errors.Is(err, exec.ErrWaitDelay) {
		return nil
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	lines := strings.FieldsFunc(string(o.tail), func(r rune) bool { return r == '\n' || r == '\r' })
	if len(lines) == 0 {
		return err
	}
	return fmt.Errorf("%w: %s", err, strings.ToValidUTF8(strings.Join(lines, "; "), "?"))
}

// startOSCompanionCommand starts cmdPath with args without binding it to a
// cancellable context (which would send immediate SIGKILL on cancel). Callers
// control orderly teardown via Stop(graceCtx).
func startOSCompanionCommand(cmdPath string, args []string, env []string) (*osCompanionProcess, error) {
	if strings.TrimSpace(cmdPath) == "" {
		return nil, errors.New("computer companion: command path is required")
	}
	cmd := exec.Command(cmdPath, args...)
	// The companion is a console program. The Worker of LeapMux Desktop has no console, so
	// Windows would open a console window on the desktop that the viewers see.
	procutil.HideConsoleWindow(cmd)
	if len(env) > 0 {
		cmd.Env = env
	} else {
		cmd.Env = os.Environ()
	}
	var stderr lastOutput
	cmd.Stderr = &stderr
	// A program that the companion started can keep the pipe open.
	cmd.WaitDelay = launcherExitWait
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("computer companion: start %s: %w", cmdPath, err)
	}
	p := &osCompanionProcess{cmd: cmd, exited: make(chan struct{})}
	go func() {
		p.err = stderr.explain(cmd.Wait())
		close(p.exited)
	}()
	return p, nil
}

func startOSCompanionProcess(spec CompanionLaunchSpec, env []string) (*osCompanionProcess, error) {
	if strings.TrimSpace(spec.BinaryPath) == "" {
		return nil, errors.New("computer companion: binary path is required")
	}
	if strings.TrimSpace(spec.SocketEndpoint) == "" {
		return nil, errors.New("computer companion: socket endpoint is required")
	}
	return startOSCompanionCommand(spec.BinaryPath, spec.args(), env)
}

func (p *osCompanionProcess) Wait() error {
	<-p.exited
	return p.err
}

// Attach keeps the identity of the launched companion. The launcher runs as long as
// the companion does, and ProcessIdentity compares the start time, so Stop cannot
// reach another process that got the same ID later.
func (p *osCompanionProcess) Attach(pid int) {
	if p.launchedPath == "" {
		return
	}
	identity, ok := procutil.IdentifyProcess(pid)
	if !ok || !processRunsFile(pid, p.launchedPath) {
		return // Another companion connected, which this process did not launch.
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.launched = identity
}

// processRunsFile reports whether pid runs the executable at path.
func processRunsFile(pid int, path string) bool {
	running, err := (&process.Process{Pid: int32(pid)}).Exe()
	if err != nil {
		return false
	}
	runningInfo, err := os.Stat(running)
	if err != nil {
		return false
	}
	info, err := os.Stat(path)
	return err == nil && os.SameFile(runningInfo, info)
}

// waitForExit reports whether cmd ended before the limit.
func (p *osCompanionProcess) waitForExit(limit <-chan time.Time, done <-chan struct{}) bool {
	select {
	case <-p.exited:
		return true
	case <-limit:
	case <-done:
	}
	return false
}

// Stop allows the companion to finish its orderly IPC-EOF shutdown first,
// then sends a graceful termination signal if still alive, and falls back to
// Process.Kill only if ctx expires.
func (p *osCompanionProcess) Stop(ctx context.Context) error {
	var stopErr error
	p.once.Do(func() { stopErr = p.stop(ctx) })
	return stopErr
}

func (p *osCompanionProcess) stop(ctx context.Context) error {
	// 1. Give the companion a short window to exit cleanly after IPC EOF
	//    so Rust ShutdownGuard can release held inputs and reap virtual desktops.
	eofWait := 500 * time.Millisecond
	if deadline, ok := ctx.Deadline(); ok {
		if rem := time.Until(deadline); rem > 0 && rem/2 < eofWait {
			eofWait = rem / 2
		}
	}
	eofTimer := time.NewTimer(eofWait)
	defer eofTimer.Stop()
	if p.waitForExit(eofTimer.C, ctx.Done()) {
		return nil
	}

	// 2. Ask the companion to terminate gracefully and wait until ctx expires.
	p.mu.Lock()
	launched := p.launched
	p.mu.Unlock()
	var stopErr error
	if launched.IsZero() {
		_ = signalProcessGracefully(p.cmd.Process)
	} else if _, err := launched.Signal(syscall.SIGTERM); err != nil {
		slog.Warn("computer: ask the companion to end", "pid", launched.PID, "error", err)
	}
	if p.waitForExit(nil, ctx.Done()) {
		return nil
	}

	// 3. Last resort only: force kill after finite shutdown budget expired. The end of
	//    the companion also ends its launcher. The end of the launcher does not end the
	//    companion.
	if !launched.IsZero() {
		if _, err := launched.Kill(); err != nil {
			stopErr = fmt.Errorf("computer companion: kill process %d: %w", launched.PID, err)
		}
		launcherTimer := time.NewTimer(launcherExitWait)
		defer launcherTimer.Stop()
		if p.waitForExit(launcherTimer.C, nil) {
			return stopErr
		}
	} else if p.launchedPath != "" {
		slog.Warn("computer: the companion did not connect, so the Worker cannot end it, and it can still run", "path", p.launchedPath)
	}
	if err := p.cmd.Process.Kill(); err != nil && !errors.Is(err, os.ErrProcessDone) {
		return errors.Join(stopErr, err)
	}
	<-p.exited
	return stopErr
}
