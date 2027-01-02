package browser

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/coder/quartz"
	"github.com/shirou/gopsutil/v4/process"

	"github.com/leapmux/leapmux/internal/worker/browser/cdp"
	"github.com/leapmux/leapmux/util/accountpaths"
	"github.com/leapmux/leapmux/util/atomicfile"
	"github.com/leapmux/leapmux/util/procutil"
	"github.com/leapmux/leapmux/util/useronly"
)

// browserEnvNames are the variables that a browser process inherits from the
// Worker. Nothing else reaches it: the Worker's environment holds control
// tokens, sockets, and proxy settings, and the browser's egress goes through
// the session's own proxy, not through HTTPS_PROXY. DISPLAY, WAYLAND_DISPLAY,
// and XAUTHORITY let a windowed browser on Linux reach the session's display
// (window.go); a headless browser ignores them.
var browserEnvNames = map[string]bool{
	"PATH":            true,
	"HOME":            true,
	"TMPDIR":          true,
	"TEMP":            true,
	"TMP":             true,
	"LANG":            true,
	"XDG_RUNTIME_DIR": true,
	"DISPLAY":         true,
	"WAYLAND_DISPLAY": true,
	"XAUTHORITY":      true,
}

// browserEnvPrefixes are the families that a browser process inherits.
var browserEnvPrefixes = []string{"LC_", "FONTCONFIG_"}

// windowsEnvNames are the variables without which Chromium cannot start on
// Windows.
var windowsEnvNames = map[string]bool{
	"SYSTEMROOT":   true,
	"LOCALAPPDATA": true,
	"APPDATA":      true,
}

// browserEnv returns the environment of a browser process: the allowlisted
// variables of this Worker's environment.
func browserEnv() []string { return filterBrowserEnv(os.Environ(), runtime.GOOS == "windows") }

func filterBrowserEnv(environ []string, windows bool) []string {
	// A nil Cmd.Env would inherit the Worker environment.
	out := make([]string, 0, len(environ))
	for _, entry := range environ {
		name, _, ok := strings.Cut(entry, "=")
		if !ok || name == "" {
			continue
		}
		if windows {
			name = strings.ToUpper(name)
		}
		if browserEnvNames[name] || (windows && windowsEnvNames[name]) {
			out = append(out, entry)
			continue
		}
		for _, prefix := range browserEnvPrefixes {
			if strings.HasPrefix(name, prefix) {
				out = append(out, entry)
				break
			}
		}
	}
	return out
}

// RunDir is the ephemeral runtime directory (under XDG_RUNTIME_DIR) that holds
// the user data directories of the shared browser processes that this Worker
// runs. Every start creates a new <random> directory, and the stop, the idle
// stop, and the crash path remove it. The manager's start sweeps the
// directories a killed Worker left.
func RunDir(dataDir string) string {
	if dataDir == "" {
		return ""
	}
	return filepath.Join(accountpaths.RuntimeDirForDataDir(dataDir), "browser")
}

// processConfig is how one browser process starts.
type processConfig struct {
	exe        Executable
	dataDir    string
	profileDir string
	proxyURL   string
	noSandbox  bool
	clock      quartz.Clock
	// startTimeout limits the wait for the first CDP answer.
	startTimeout time.Duration
	// windowed starts the browser without --headless, so each page has a
	// window on the display (window.go). ozonePlatform is the display server
	// of a windowed browser on Linux, "wayland" or "x11"; empty elsewhere.
	windowed      bool
	ozonePlatform string
}

const (
	// defaultStartTimeout is how long a start waits for the browser's first
	// CDP answer. A cold start of Chrome for Testing takes about a second.
	defaultStartTimeout = 30 * time.Second
	// closeGrace is how long a stop waits for Browser.close to end the
	// process before it terminates the tree.
	closeGrace = 5 * time.Second
	// stderrTailBytes is how much of the browser's standard error a start
	// failure reports.
	stderrTailBytes = 16 << 10
)

// browserProcess is one running Chromium and its CDP connection.
type browserProcess struct {
	conn  *cdp.Conn
	owner *procutil.ProcessOwner
	// runDir is the temporary user data directory that the release removes.
	runDir string
	// profileDir is owned by the persistent profile and survives process release.
	profileDir string
	// refuse is the proxy listener that rejects traffic outside tab contexts.
	refuse  net.Listener
	stderr  *tailBuffer
	clock   quartz.Clock
	version string
	// windowed is true for a browser that runs without --headless: each of
	// its pages has a window on the display (window.go).
	windowed bool

	// exited is closed when the root process exited and was reaped.
	exited  chan struct{}
	exitErr error

	closeOnce sync.Once
	closing   bool // set once by closeOnce
	stopOnce  sync.Once
}

// launchArgs are the browser's arguments on goos, apart from the pipe
// arguments that cdp.Pipes adds and the user data directory.
func launchArgs(cfg processConfig, proxyServer, goos string) []string {
	var args []string
	if !cfg.windowed {
		args = append(args, "--headless")
	}
	args = append(args,
		"--no-first-run",
		"--no-default-browser-check",
		"--disable-quic",
		"--force-webrtc-ip-handling-policy=disable_non_proxied_udp",
		"--disable-background-networking",
		"--disable-component-update",
		"--disable-sync",
		"--password-store=basic",
		"--use-mock-keychain",
		// No window of the default profile opens; the sessions open their
		// pages in their own browser contexts.
		"--no-startup-window",
		// Chromium's own requests in every context: the AI Mode eligibility
		// check and the default search engine's preconnects (Probe results →
		// Launch). Chrome for Testing 158.0.8127.107 also preconnects to the
		// search engine through PreconnectToSearch, which the planner's probe
		// of 159 did not see; TestSessionSendsNoStrayTraffic guards the list.
		"--disable-features="+disabledFeatures,
		// The shared browser has a refusing default proxy. A dedicated
		// profile process uses its session's egress proxy in the default context.
		"--proxy-server="+proxyServer,
		// Use the proxy for loopback requests in the default browser context.
		"--proxy-bypass-list=<-loopback>",
	)
	if goos == "linux" {
		// Docker gives a container 64 MB of /dev/shm, which the renderers of
		// a few pages fill, and a renderer that runs out of it crashes. With
		// this flag, the browser keeps that shared memory under its
		// temporary directory instead.
		args = append(args, "--disable-dev-shm-usage")
	}
	if cfg.windowed && cfg.ozonePlatform != "" {
		// The display server of the session: native Wayland minimizes and
		// restores a window on GNOME, KDE, and sway, so XWayland is never
		// needed (Probe results → Window).
		args = append(args, "--ozone-platform="+cfg.ozonePlatform)
	}
	if cfg.noSandbox {
		args = append(args, "--no-sandbox")
	}
	return args
}

// userDataDirFlag gives a Chromium process its user data directory. The browser
// passes it to each of its children.
const userDataDirFlag = "--user-data-dir="

// startBrowser starts one browser process and waits for its first CDP
// answer. A process that exits first is a start failure, which reports the
// sandbox remedy when the browser refused to start for its sandbox.
func startBrowser(ctx context.Context, cfg processConfig) (*browserProcess, error) {
	if cfg.clock == nil {
		cfg.clock = quartz.NewReal()
	}
	if cfg.startTimeout <= 0 {
		cfg.startTimeout = defaultStartTimeout
	}
	userDataDir, refusingProxy, err := prepareBrowserUserData(cfg)
	if err != nil {
		return nil, err
	}
	runDir := userDataDir
	proxyServer := cfg.proxyURL
	if refusingProxy != nil {
		proxyServer = "socks5://" + refusingProxy.Addr().String()
	} else {
		runDir = ""
	}
	undo := func() {
		if refusingProxy != nil {
			_ = refusingProxy.Close()
			_ = os.RemoveAll(runDir)
		}
	}
	pipes, err := cdp.NewPipes()
	if err != nil {
		undo()
		return nil, err
	}
	cmd := exec.Command(cfg.exe.Path) // #nosec G204 -- the Worker's own browser
	pipeArgs, err := pipes.Configure(cmd)
	if err != nil {
		pipes.Close()
		undo()
		return nil, err
	}
	cmd.Args = append(cmd.Args, pipeArgs...)
	cmd.Args = append(cmd.Args, userDataDirFlag+userDataDir)
	cmd.Args = append(cmd.Args, launchArgs(cfg, proxyServer, runtime.GOOS)...)
	cmd.Env = browserEnv()
	tail := newTailBuffer(stderrTailBytes)
	cmd.Stderr = tail
	if err := context.Cause(ctx); err != nil {
		pipes.Close()
		undo()
		return nil, err
	}
	owner := procutil.PrepareProcess(cmd)
	if err := owner.Start(); err != nil {
		pipes.Close()
		undo()
		return nil, fmt.Errorf("start the browser %s: %w", cfg.exe.Path, err)
	}
	pipes.CloseChildEnds()
	p := &browserProcess{
		conn:       pipes.Conn(),
		owner:      owner,
		runDir:     runDir,
		profileDir: cfg.profileDir,
		refuse:     refusingProxy,
		stderr:     tail,
		clock:      cfg.clock,
		windowed:   cfg.windowed,
		exited:     make(chan struct{}),
	}
	go func() {
		p.exitErr = owner.Wait()
		close(p.exited)
	}()

	startCtx, cancel := context.WithTimeout(ctx, cfg.startTimeout)
	defer cancel()
	var version struct {
		Product string `json:"product"`
	}
	callErr := make(chan error, 1)
	go func() { callErr <- p.conn.Call(startCtx, "", "Browser.getVersion", nil, &version) }()
	select {
	case err = <-callErr:
	case <-p.exited:
		err = errExitedBeforeAnswer
	}
	if err != nil {
		if startCtx.Err() == nil && errors.Is(err, cdp.ErrClosed) {
			// Chromium's exit closes the pipe before Wait necessarily returns.
			err = errExitedBeforeAnswer
		}
		p.kill()
		<-p.exited
		return nil, startFailure(cfg, p, err)
	}
	p.version = version.Product
	return p, nil
}

func prepareBrowserUserData(cfg processConfig) (string, net.Listener, error) {
	if cfg.profileDir != "" {
		if cfg.proxyURL == "" {
			return "", nil, errors.New("a browser profile requires an egress proxy")
		}
		if err := atomicfile.MkdirAllPrivate(filepath.Dir(cfg.profileDir)); err != nil {
			return "", nil, fmt.Errorf("create the browser profiles directory: %w", err)
		}
		if err := useronly.Mkdir(cfg.profileDir); err != nil && !errors.Is(err, os.ErrExist) {
			return "", nil, fmt.Errorf("create the browser profile directory: %w", err)
		}
		if err := useronly.VerifyDirectory(cfg.profileDir); err != nil {
			return "", nil, fmt.Errorf("check the browser profile directory: %w", err)
		}
		// Chromium acquires its singleton during startup. Only Chromium removes its lock.
		return cfg.profileDir, nil, nil
	}
	browserDir := RunDir(cfg.dataDir)
	// Publish the worker's runtime directory rather than browserDir itself, so
	// atomicfile's directory-publication receipt lives in the runtime root and
	// RunDir holds only per-process <random> directories that sweep removes.
	if err := atomicfile.MkdirAllPrivate(filepath.Dir(browserDir)); err != nil {
		return "", nil, fmt.Errorf("create the browser's user data directory: %w", err)
	}
	if err := useronly.Mkdir(browserDir); err != nil && !errors.Is(err, os.ErrExist) {
		return "", nil, fmt.Errorf("create the browser's user data directory: %w", err)
	}
	if err := useronly.VerifyDirectory(browserDir); err != nil {
		return "", nil, fmt.Errorf("create the browser's user data directory: %w", err)
	}
	runDir := filepath.Join(browserDir, randomID())
	if err := useronly.Mkdir(runDir); err != nil {
		return "", nil, fmt.Errorf("create the browser's user data directory: %w", err)
	}
	refuse, err := newRefusingListener()
	if err != nil {
		_ = os.RemoveAll(runDir)
		return "", nil, err
	}
	return runDir, refuse, nil
}

// errExitedBeforeAnswer is the cause of a start whose browser exited before
// its first CDP answer. A windowed start that fails with it starts the browser
// again headless (window.go).
var errExitedBeforeAnswer = errors.New("the browser exited before it answered")

// startError is a start that failed: the UnavailableError that a session
// reports, and the cause of the failure. errors.As finds the UnavailableError,
// and errors.Is finds errExitedBeforeAnswer.
type startError struct {
	unavailable *UnavailableError
	cause       error
}

func (e *startError) Error() string   { return e.unavailable.Error() }
func (e *startError) Unwrap() []error { return []error{e.unavailable, e.cause} }

// startFailure explains a browser that never answered.
func startFailure(cfg processConfig, p *browserProcess, cause error) error {
	output := p.stderr.String()
	if isSandboxFailure(output) {
		problem := sandboxProblem(cfg.exe)
		return &startError{unavailable: problem, cause: cause}
	}
	reason := fmt.Sprintf("The browser %s did not start: %v.", cfg.exe.Path, cause)
	if trimmed := strings.TrimSpace(lastLines(output, 8)); trimmed != "" {
		reason += " Its last output: " + trimmed
	}
	return &startError{unavailable: &UnavailableError{Reason: reason}, cause: cause}
}

// disabledFeatures are the Chromium features whose requests to Google a
// session's context would otherwise send by itself.
const disabledFeatures = "SearchEnginePreconnect2,PreconnectToSearch,AimServerRequestOnStartupEnabled"

const (
	rootSandboxMessage = "The browser refuses to run as root with its sandbox.\nRun the Worker as a user other than root."
	sandboxHelpURL     = "https://leapmux.dev/docs/self-hosting/worker-browser/#other-ways-to-run-the-browser"
)

// The CLI can take a flag. Desktop users need the instructions for their mode.
func sandboxFailure(reason string) *UnavailableError {
	return &UnavailableError{
		Reason:    reason + " As a last resort, `--browser-no-sandbox` runs every page without a sandbox.",
		tabReason: reason + "\n" + sandboxHelpURL,
	}
}

// isSandboxFailure reports whether the browser refused to start because of
// its sandbox.
func isSandboxFailure(output string) bool {
	return strings.Contains(output, "Running as root without --no-sandbox is not supported") ||
		strings.Contains(output, "No usable sandbox!")
}

func lastLines(text string, n int) string {
	lines := strings.Split(strings.TrimRight(text, "\n"), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, " | ")
}

// stop asks the browser to close within the caller's grace. A zero or
// negative budget uses the normal grace for a stop outside shutdown.
func (p *browserProcess) stop(budget time.Duration) {
	if budget <= 0 {
		budget = closeGrace
	}
	p.stopAt(p.clock.Now().Add(budget))
}

// stopAt waits for Chromium to exit by deadline, including the time it takes
// to receive Browser.close.
func (p *browserProcess) stopAt(deadline time.Time) {
	grace := min(closeGrace, deadline.Sub(p.clock.Now()))
	if grace > 0 {
		timer := p.clock.NewTimer(grace, "browser", "close")
		defer timer.Stop()
		p.closeOnce.Do(func() {
			if !ended(p.conn.Done()) {
				p.closing = true
				go func() { _ = p.conn.Call(context.Background(), "", "Browser.close", nil, nil) }()
			}
		})
		if p.closing {
			select {
			case <-p.exited:
			case <-timer.C:
				slog.Warn("the browser ignored Browser.close; terminating it")
			}
		}
	}
	p.kill()
}

// kill terminates the process tree at once and removes the run directory.
func (p *browserProcess) kill() {
	p.stopOnce.Do(p.release)
}

func (p *browserProcess) release() {
	if p.owner != nil {
		if err := p.owner.Terminate(); err != nil {
			slog.Warn("terminate the browser's process tree", "error", err)
		}
	}
	_ = p.conn.Close()
	if p.refuse != nil {
		_ = p.refuse.Close()
	}
	if p.runDir != "" {
		p.releaseRunDir()
	}
}

// releaseRunDir ends the processes that still have the run directory, and then
// deletes it.
//
// The process owner stops the tree of the browser. It cannot know a child that
// the browser started just before it died: that child lost its parent, so
// nothing links it to the tree. Each Chromium process creates its user data
// directory when it starts, so the child would create the directory again after
// the delete. The job object of the owner already holds such a child on Windows.
func (p *browserProcess) releaseRunDir() {
	if runtime.GOOS != "windows" {
		endRunDirProcesses(p.runDir)
	}
	removeRunDir(p.runDir)
}

const (
	// runDirProcessTimeout limits the wait for the processes of a run
	// directory, and runDirProcessInterval spaces its looks at them.
	runDirProcessTimeout  = 5 * time.Second
	runDirProcessInterval = 10 * time.Millisecond
)

// endRunDirProcesses kills the processes of the run directory dir until none
// runs. The name of dir is random, so the browser's own flag with that name in
// a command line proves that the process belongs to it.
func endRunDirProcesses(dir string) {
	ctx, cancel := context.WithTimeout(context.Background(), runDirProcessTimeout)
	defer cancel()
	for {
		identities, err := runDirProcesses(ctx, dir)
		if err != nil {
			slog.Warn("list the processes of the browser's run directory", "dir", dir, "error", err)
			return
		}
		if len(identities) == 0 {
			return
		}
		for _, identity := range identities {
			if _, err := identity.Kill(); err != nil {
				slog.Warn("end a process that outlived the browser", "pid", identity.PID, "error", err)
			}
		}
		time.Sleep(runDirProcessInterval)
	}
}

// runDirProcesses lists the running processes with the user data directory dir.
func runDirProcesses(ctx context.Context, dir string) ([]procutil.ProcessIdentity, error) {
	candidates, err := process.ProcessesWithContext(ctx)
	if err != nil {
		return nil, err
	}
	var out []procutil.ProcessIdentity
	for _, candidate := range candidates {
		if !hasUserDataDir(ctx, candidate, dir) {
			continue
		}
		// Read the command line again after the identity: another process can
		// have taken the PID in between.
		if identity, ok := procutil.IdentifyProcess(int(candidate.Pid)); ok && hasUserDataDir(ctx, candidate, dir) {
			out = append(out, identity)
		}
	}
	return out, ctx.Err()
}

// hasUserDataDir reports whether the command line of a process has the flag for
// the user data directory dir. It searches the whole line: a Chromium child on
// Linux writes its arguments again as one string.
func hasUserDataDir(ctx context.Context, candidate *process.Process, dir string) bool {
	line, err := candidate.CmdlineWithContext(ctx)
	if err != nil {
		return false
	}
	_, rest, found := strings.Cut(line, userDataDirFlag+dir)
	return found && (rest == "" || rest[0] == ' ')
}

// removeRunDir deletes the browser's user-data directory. Windows keeps
// Chromium's Collaboration/MessageDB locked for a moment after the process
// tree exits, so one RemoveAll can leave the directory behind and the next
// start then sees a leftover profile.
func removeRunDir(dir string) {
	var err error
	for range 50 {
		if err = os.RemoveAll(dir); err == nil {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	slog.Warn("remove the browser's run directory", "dir", dir, "error", err)
}

// newRefusingListener binds a loopback listener that closes every connection
// at once. It is the browser-wide --proxy-server, so every request outside a
// session's context fails with a proxy error and reaches no network. A
// listener that the Worker holds, not a closed port, because another program
// could later bind a closed port.
func newRefusingListener() (net.Listener, error) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, fmt.Errorf("listen for the browser's default proxy: %w", err)
	}
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			_ = conn.Close()
		}
	}()
	return listener, nil
}

// tailBuffer keeps the last limit bytes written to it.
type tailBuffer struct {
	mu    sync.Mutex
	limit int
	buf   []byte
}

func newTailBuffer(limit int) *tailBuffer { return &tailBuffer{limit: limit} }

func (t *tailBuffer) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.buf = append(t.buf, p...)
	if over := len(t.buf) - t.limit; over > 0 {
		t.buf = append(t.buf[:0], t.buf[over:]...)
	}
	return len(p), nil
}

func (t *tailBuffer) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return string(t.buf)
}
