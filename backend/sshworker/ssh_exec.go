package sshworker

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/quartz"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/util/procutil"
)

const (
	bridgeCloseSessWaitTimerTag = "sshworker.bridge_close_sess_wait"
	bridgeCloseProcWaitTimerTag = "sshworker.bridge_close_proc_wait"
)

// RunMode selects which OpenSSH command flags BuildSSHArgs generates.
type RunMode int

const (
	// ModeExec runs short-lived commands (probe, upload, stop) with
	// ControlMaster=no and ControlPath=none.
	ModeExec RunMode = iota
	// ModeBridge runs a long-lived stdio session or bridge with ControlMaster=no.
	ModeBridge
	// ModeProbeHostKey runs a read-only host-key probe writing into an
	// isolated temp known_hosts file.
	ModeProbeHostKey
	// ModeCheckHostKey runs verbose BatchMode=yes host-key verification against
	// the user's OpenSSH config and known_hosts files.
	ModeCheckHostKey
	// ModeResolveConfig runs `ssh -G` to inspect OpenSSH's evaluated config.
	ModeResolveConfig
)

// Runner executes system OpenSSH (`ssh`) commands with strict option hygiene
// and deterministic stderr classification.
type Runner struct {
	SSHBinary      string
	SSHConfigPath  string
	KnownHostsPath string
	Env            []string
	// ConfineIdentityFileToSSHDir rejects identity_file paths that do not
	// resolve inside ~/.ssh (including post-save symlink swaps) when building
	// OpenSSH arguments. Enabled in Worker service supervision; CLI leaves
	// this false so --identity accepts arbitrary local paths.
	ConfineIdentityFileToSSHDir bool
}

// sshCommandWaitDelay limits how long os/exec waits for inherited stdout/stderr
// pipes to close after an SSH process exits or is killed.
const sshCommandWaitDelay = 5 * time.Second

// ResolveSSHBinary locates the local OpenSSH `ssh` executable. On Windows it
// honors a native Win32 OpenSSH binary on PATH first, skips Unix-emulation
// builds (Git for Windows, MSYS2, Cygwin) in favor of
// `%SystemRoot%\System32\OpenSSH\ssh.exe` when present (because those builds
// cannot speak Windows named-pipe agents), and falls back to the PATH binary
// if System32 OpenSSH is absent. Returns "" when no binary is found.
func ResolveSSHBinary() string {
	return resolveSSHBinaryWith(runtime.GOOS, os.Getenv, os.Stat, exec.LookPath)
}

func isWindowsUnixEmulationSSH(bin string) bool {
	p := strings.ToLower(strings.ReplaceAll(strings.TrimSpace(bin), "/", `\`))
	return strings.Contains(p, `\usr\bin\`) ||
		strings.Contains(p, `\git\`) ||
		strings.Contains(p, `\msys`) ||
		strings.Contains(p, `\cygwin`) ||
		strings.Contains(p, `\mingw`)
}

func resolveSSHBinaryWith(
	goos string,
	getenv func(string) string,
	stat func(string) (os.FileInfo, error),
	lookPath func(string) (string, error),
) string {
	pathBin, pathErr := lookPath("ssh")
	if goos != "windows" {
		if pathErr == nil {
			return pathBin
		}
		return ""
	}
	if pathErr == nil && pathBin != "" && !isWindowsUnixEmulationSSH(pathBin) {
		return pathBin
	}
	sysRoot := strings.TrimSpace(getenv("SystemRoot"))
	if sysRoot == "" {
		sysRoot = strings.TrimSpace(getenv("WINDIR"))
	}
	if sysRoot != "" {
		candidate := strings.TrimRight(sysRoot, `\/`) + `\System32\OpenSSH\ssh.exe`
		if info, err := stat(candidate); err == nil && !info.IsDir() {
			return candidate
		}
	}
	if pathErr == nil {
		return pathBin
	}
	return ""
}

func (r *Runner) sshBin() string {
	if r != nil && r.SSHBinary != "" {
		return r.SSHBinary
	}
	if bin := ResolveSSHBinary(); bin != "" {
		return bin
	}
	return "ssh"
}

func (r *Runner) effectiveConfigPath() string {
	if r != nil && r.SSHConfigPath != "" {
		return r.SSHConfigPath
	}
	return strings.TrimSpace(os.Getenv(EnvSSHConfig))
}

func (r *Runner) effectiveKnownHostsPath() string {
	if r != nil && r.KnownHostsPath != "" {
		return r.KnownHostsPath
	}
	return strings.TrimSpace(os.Getenv(EnvSSHKnownHosts))
}

func (r *Runner) cmdEnv() []string {
	return r.cmdEnvWith(nil, false)
}

func (r *Runner) cmdEnvWith(envOverrides []string, interactive bool) []string {
	var base []string
	if r != nil && len(r.Env) > 0 {
		base = r.Env
	} else {
		base = os.Environ()
	}

	overrideKeys := make(map[string]struct{}, len(envOverrides))
	for _, entry := range envOverrides {
		if k, _, ok := strings.Cut(entry, "="); ok {
			overrideKeys[strings.ToUpper(k)] = struct{}{}
		}
	}

	out := make([]string, 0, len(base)+len(envOverrides)+4)
	var origLCAll string
	hasLCCType := false
	for _, entry := range base {
		k, v, ok := strings.Cut(entry, "=")
		if !ok {
			out = append(out, entry)
			continue
		}
		upper := strings.ToUpper(k)
		if _, replaced := overrideKeys[upper]; replaced {
			continue
		}
		switch {
		case upper == "LC_ALL":
			origLCAll = v
			continue
		case upper == "LC_MESSAGES" || upper == "LANGUAGE":
			continue
		case upper == "LC_CTYPE":
			if v != "" {
				hasLCCType = true
			}
		case upper == "SSH_ASKPASS" ||
			upper == "SSH_ASKPASS_PROMPT" ||
			upper == "SSH_ASKPASS_REQUIRE" ||
			strings.HasPrefix(upper, "LEAPMUX_SSH_ASKPASS_"):
			continue
		case !interactive && upper == "DISPLAY":
			continue
		}
		out = append(out, entry)
	}
	if !hasLCCType && origLCAll != "" {
		out = append(out, "LC_CTYPE="+origLCAll)
	}
	out = append(out, "LC_MESSAGES=C", "LANGUAGE=C")
	if !interactive {
		out = append(out, "SSH_ASKPASS_REQUIRE=never")
	}
	out = append(out, envOverrides...)
	return out
}

func (r *Runner) newSSHCommand(ctx context.Context, args ...string) *exec.Cmd {
	return r.newSSHCommandWithEnv(ctx, nil, false, args...)
}

func configureSSHCommand(cmd *exec.Cmd) {
	// On Unix, DetachFromTerminal starts the child in a new session (Setsid) so
	// ProxyJump child `ssh -W` processes (which do not inherit `-o BatchMode=yes`)
	// detach from /dev/tty and fail immediately instead of blocking on a TTY prompt.
	// On Windows, HideConsoleWindow suppresses console allocation and
	// DetachFromTerminal is a no-op. ProcessOwner owns process-tree teardown.
	procutil.DetachFromTerminal(cmd)
	procutil.HideConsoleWindow(cmd)
	cmd.WaitDelay = sshCommandWaitDelay
}

func (r *Runner) newSSHCommandWithEnv(ctx context.Context, envOverrides []string, interactive bool, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, r.sshBin(), args...)
	cmd.Env = r.cmdEnvWith(envOverrides, interactive)
	configureSSHCommand(cmd)
	return cmd
}

func runOwnedSSHCommand(cmd *exec.Cmd) error {
	owner := procutil.PrepareProcess(cmd)
	if err := owner.Start(); err != nil {
		_ = owner.Close()
		return err
	}
	waitErr := owner.Wait()
	_ = owner.Close()
	return waitErr
}

// EscapeOpenSSHOptionPath validates and escapes a filesystem path for use in
// an OpenSSH `-o Option="<escaped>"` argument. Rejects double quotes and
// control characters/newlines, escapes '%' as '%%', and wraps in double quotes.
func EscapeOpenSSHOptionPath(path string) (string, error) {
	if path == "" {
		return "", errors.New("ssh option path must not be empty")
	}
	if containsControl(path) || strings.Contains(path, "\"") {
		return "", fmt.Errorf("ssh option path %q must not contain quotes or control characters", path)
	}
	escaped := strings.ReplaceAll(path, "%", "%%")
	return `"` + escaped + `"`, nil
}

// BuildSSHArgs builds the complete OpenSSH argument vector for cfg and mode in
// strict non-interactive BatchMode=yes.
// tempKnownHostsPath is required only when mode == ModeProbeHostKey.
func (r *Runner) BuildSSHArgs(cfg *leapmuxv1.SshHostConfig, mode RunMode, tempKnownHostsPath string) ([]string, error) {
	return r.BuildSSHArgsWithConfig(cfg, mode, tempKnownHostsPath, nil)
}

// BuildSSHArgsWithConfig builds the OpenSSH argument vector for cfg and mode,
// applying optional per-attempt interactive/agent settings from execCfg.
func (r *Runner) BuildSSHArgsWithConfig(cfg *leapmuxv1.SshHostConfig, mode RunMode, tempKnownHostsPath string, execCfg *AttemptExecConfig) ([]string, error) {
	if err := ValidateConfig(cfg); err != nil {
		return nil, err
	}
	parsed, err := ParseTarget(cfg.GetTarget())
	if err != nil {
		return nil, err
	}

	var args []string
	if mode == ModeResolveConfig {
		args = append(args, "-G")
	}
	if mode == ModeCheckHostKey {
		args = append(args, "-v")
	}
	if cfgPath := r.effectiveConfigPath(); cfgPath != "" {
		args = append(args, "-F", cfgPath)
	}

	// Place LeapMux safety and mode-enforcing options strictly BEFORE
	// cfg.ExtraSshOptions because OpenSSH uses first-option-wins semantics.
	if mode != ModeProbeHostKey {
		if kh := r.effectiveKnownHostsPath(); kh != "" {
			escaped, escErr := EscapeOpenSSHOptionPath(kh)
			if escErr != nil {
				return nil, fmt.Errorf("invalid %s: %w", EnvSSHKnownHosts, escErr)
			}
			args = append(args, "-o", "UserKnownHostsFile="+escaped)
		}
	}

	switch mode {
	case ModeExec, ModeBridge:
		// Omit StrictHostKeyChecking unless execCfg explicitly requests
		// StrictHostKeyChecking=yes (when interactive auth runs on a host whose
		// ssh -G resolved ask/unset so host-key prompts never enter askpass).
		if execCfg == nil || !execCfg.Interactive {
			args = append(args, "-o", "BatchMode=yes")
		}
		args = append(args,
			"-o", "ControlMaster=no",
			"-o", "ControlPath=none",
		)
		if execCfg != nil {
			if execCfg.StrictHostKeyCheckingYes {
				args = append(args, "-o", "StrictHostKeyChecking=yes")
			}
			if execCfg.AddKeysToAgentNo {
				args = append(args, "-o", "AddKeysToAgent=no")
			}
			if execCfg.UpdateHostKeysNo {
				args = append(args, "-o", "UpdateHostKeys=no")
			}
			if execCfg.IdentityAgentPath != "" {
				escapedAgent, escErr := EscapeOpenSSHOptionPath(execCfg.IdentityAgentPath)
				if escErr != nil {
					return nil, fmt.Errorf("invalid IdentityAgent path: %w", escErr)
				}
				args = append(args, "-o", "IdentityAgent="+escapedAgent)
			}
		}
		fwdVal := boolYesNo(cfg.GetForwardAgent())
		if execCfg != nil && execCfg.ForwardAgentValue != "" {
			fwdVal = execCfg.ForwardAgentValue
		}
		args = append(args, "-o", "ForwardAgent="+fwdVal)
	case ModeProbeHostKey:
		escapedTemp, escErr := EscapeOpenSSHOptionPath(tempKnownHostsPath)
		if escErr != nil {
			return nil, fmt.Errorf("invalid temp known_hosts path: %w", escErr)
		}
		args = append(args,
			"-o", "StrictHostKeyChecking=accept-new",
			"-o", "UserKnownHostsFile="+escapedTemp,
			"-o", "GlobalKnownHostsFile=none",
			"-o", "ControlMaster=no",
			"-o", "ControlPath=none",
			"-o", "PreferredAuthentications=none",
			"-o", "BatchMode=yes",
			"-N",
		)
	case ModeCheckHostKey:
		args = append(args,
			"-o", "ControlMaster=no",
			"-o", "ControlPath=none",
			"-o", "PreferredAuthentications=none",
			"-o", "BatchMode=yes",
			"-N",
		)
	case ModeResolveConfig:
		// UserKnownHostsFile is already added above.
	}

	if idFile := cfg.GetIdentityFile(); idFile != "" {
		if r != nil && r.ConfineIdentityFileToSSHDir {
			if err := ValidateConfinedIdentityFile(idFile); err != nil {
				return nil, err
			}
		}
		args = append(args, "-i", idFile)
	}
	if pj := cfg.GetProxyJump(); pj != "" {
		args = append(args, "-J", pj)
	}
	for _, opt := range cfg.GetExtraSshOptions() {
		args = append(args, "-o", opt)
	}
	// Place default keepalives AFTER ExtraSshOptions so user-specified
	// ServerAliveInterval / ServerAliveCountMax win under OpenSSH's
	// first-option-wins precedence.
	if mode == ModeExec || mode == ModeBridge {
		args = append(args,
			"-o", "ServerAliveInterval=15",
			"-o", "ServerAliveCountMax=3",
		)
	}

	user := parsed.User
	if cfg.GetUser() != "" {
		user = cfg.GetUser()
	}
	if user != "" {
		args = append(args, "-l", user)
	}
	port := parsed.Port
	if cfg.GetPort() > 0 {
		port = cfg.GetPort()
	}
	if port > 0 {
		args = append(args, "-p", strconv.Itoa(int(port)))
	}

	args = append(args, "--", parsed.Host)
	return args, nil
}

func boolYesNo(v bool) string {
	if v {
		return "yes"
	}
	return "no"
}

// ResolvedSSHConfig holds the evaluated output of `ssh -G`, keeping both the
// first-wins value per lowercase key and the ordered list of all occurrences
// for repeated directives such as `identityfile` and `certificatefile`.
type ResolvedSSHConfig struct {
	Values map[string]string
	Multi  map[string][]string
}

// ResolveSSHConfigFull invokes `ssh -G` for cfg and returns both first-wins
// values and all repeated directive occurrences in OpenSSH evaluation order.
func (r *Runner) ResolveSSHConfigFull(ctx context.Context, cfg *leapmuxv1.SshHostConfig) (*ResolvedSSHConfig, error) {
	args, err := r.BuildSSHArgs(cfg, ModeResolveConfig, "")
	if err != nil {
		return nil, err
	}
	cmd := r.newSSHCommand(ctx, args...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := runOwnedSSHCommand(cmd); err != nil {
		return nil, classifyCommandError(ctx, stderr.String(), err, false)
	}

	res := &ResolvedSSHConfig{
		Values: make(map[string]string),
		Multi:  make(map[string][]string),
	}
	for _, line := range strings.Split(stdout.String(), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		k, v, ok := strings.Cut(line, " ")
		if !ok {
			continue
		}
		lk := strings.ToLower(k)
		val := strings.TrimSpace(v)
		if _, exists := res.Values[lk]; !exists {
			res.Values[lk] = val
		}
		res.Multi[lk] = append(res.Multi[lk], val)
	}
	return res, nil
}

// ResolveSSHConfig invokes `ssh -G` for cfg and returns the evaluated key-value
// pairs (first occurrence per lowercase key, matching OpenSSH precedence).
func (r *Runner) ResolveSSHConfig(ctx context.Context, cfg *leapmuxv1.SshHostConfig) (map[string]string, error) {
	full, err := r.ResolveSSHConfigFull(ctx, cfg)
	if err != nil {
		return nil, err
	}
	return full.Values, nil
}

func execEnvOverrides(execCfg *AttemptExecConfig) ([]string, bool) {
	if execCfg == nil {
		return nil, false
	}
	var overrides []string
	if execCfg.SSHAuthSock != "" {
		overrides = append(overrides, "SSH_AUTH_SOCK="+execCfg.SSHAuthSock)
	}
	if len(execCfg.AskpassEnv) > 0 {
		keys := make([]string, 0, len(execCfg.AskpassEnv))
		for k := range execCfg.AskpassEnv {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		for _, k := range keys {
			overrides = append(overrides, k+"="+execCfg.AskpassEnv[k])
		}
	}
	return overrides, execCfg.Interactive
}

// Exec runs remoteCmd over SSH in ModeExec (strict BatchMode=yes) and returns
// stdout, stderr, and any classified SSH/exit error.
func (r *Runner) Exec(ctx context.Context, cfg *leapmuxv1.SshHostConfig, remoteCmd string, stdin io.Reader) (stdout, stderr []byte, err error) {
	return r.ExecWithConfig(ctx, cfg, remoteCmd, stdin, nil)
}

// ExecWithConfig runs remoteCmd over SSH in ModeExec applying optional
// per-attempt agent or interactive settings from execCfg.
func (r *Runner) ExecWithConfig(ctx context.Context, cfg *leapmuxv1.SshHostConfig, remoteCmd string, stdin io.Reader, execCfg *AttemptExecConfig) (stdout, stderr []byte, err error) {
	args, err := r.BuildSSHArgsWithConfig(cfg, ModeExec, "", execCfg)
	if err != nil {
		return nil, nil, err
	}
	args = append(args, remoteCmd)

	envOverrides, interactive := execEnvOverrides(execCfg)
	cmd := r.newSSHCommandWithEnv(ctx, envOverrides, interactive, args...)
	cmd.Stdin = stdin
	var outBuf, errBuf bytes.Buffer
	cmd.Stdout = &outBuf
	if execCfg != nil && execCfg.StderrSink != nil {
		cmd.Stderr = io.MultiWriter(&errBuf, execCfg.StderrSink)
	} else {
		cmd.Stderr = &errBuf
	}

	runErr := runOwnedSSHCommand(cmd)
	if runErr != nil {
		return outBuf.Bytes(), errBuf.Bytes(), classifyCommandError(ctx, errBuf.String(), runErr, true)
	}
	return outBuf.Bytes(), errBuf.Bytes(), nil
}

type cappedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
	max int
}

func (c *cappedBuffer) Write(p []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.buf.Len() < c.max {
		rem := c.max - c.buf.Len()
		chunk := p
		if len(chunk) > rem {
			chunk = chunk[:rem]
		}
		_, _ = c.buf.Write(chunk)
	}
	return len(p), nil
}

func (c *cappedBuffer) String() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.buf.String()
}

// BridgeProcess represents a running long-lived SSH bridge child process.
type BridgeProcess struct {
	Cmd    *exec.Cmd
	Stdin  io.WriteCloser
	Stdout io.ReadCloser

	owner          *procutil.ProcessOwner
	ownerCloseOnce sync.Once
	onOwnerClose   func() // test hook invoked once when owner.Close() runs
	waitOnce       sync.Once
	waitErr        error
	reaped         atomic.Bool
	stderr         cappedBuffer
}

func (p *BridgeProcess) closeOwner() {
	if p.owner == nil {
		return
	}
	p.ownerCloseOnce.Do(func() {
		_ = p.owner.Close()
		if p.onOwnerClose != nil {
			p.onOwnerClose()
		}
	})
}

// Stderr returns all captured stderr bytes from the SSH process.
func (p *BridgeProcess) Stderr() string {
	if p == nil {
		return ""
	}
	return p.stderr.String()
}

// Wait reaps the SSH child process and releases its ProcessOwner immediately
// (closing Windows Job Object handles and terminating any surviving jump or
// askpass children). Safe to call multiple times or concurrently.
func (p *BridgeProcess) Wait() error {
	p.waitOnce.Do(func() {
		if p.owner != nil {
			p.waitErr = p.owner.Wait()
			p.closeOwner()
			p.reaped.Store(true)
			return
		}
		p.waitErr = p.Cmd.Wait()
		p.reaped.Store(true)
	})
	return p.waitErr
}

// Close closes stdin and terminates the verified SSH process tree if still
// running. Calling Close after Wait emits no OS signals.
func (p *BridgeProcess) Close() error {
	if p.Stdin != nil {
		_ = p.Stdin.Close()
	}
	if p.owner != nil {
		p.closeOwner()
		return nil
	}
	if !p.reaped.Load() && p.Cmd != nil && p.Cmd.Process != nil {
		_ = p.Cmd.Process.Kill()
	}
	return nil
}

// GracefulClose closes stdin so the remote `_ssh-bridge` can perform clean
// shutdown (such as stopping an ephemeral Worker and deleting its temp dir),
// waits up to waitTimeout using an independent timer, and escalates to Kill
// only if the child does not exit in time.
func (p *BridgeProcess) GracefulClose(waitTimeout time.Duration) error {
	return p.gracefulCloseWithClock(waitTimeout, nil)
}

func (p *BridgeProcess) gracefulCloseWithClock(waitTimeout time.Duration, clk quartz.Clock) error {
	if p.Stdin != nil {
		_ = p.Stdin.Close()
	}
	if waitTimeout <= 0 {
		_ = p.Close()
		return p.Wait()
	}
	if clk == nil {
		clk = quartz.NewReal()
	}
	done := make(chan error, 1)
	go func() {
		done <- p.Wait()
	}()
	timer := clk.NewTimer(waitTimeout, bridgeCloseProcWaitTimerTag)
	defer timer.Stop()
	select {
	case err := <-done:
		return err
	case <-timer.C:
		_ = p.Close()
		return <-done
	}
}

// StartBridge launches a long-lived SSH process (ControlMaster=no) executing
// remoteCmd in strict BatchMode=yes and returns handles to its stdin, stdout,
// and captured stderr.
func (r *Runner) StartBridge(ctx context.Context, cfg *leapmuxv1.SshHostConfig, remoteCmd string) (*BridgeProcess, error) {
	return r.StartBridgeWithConfig(ctx, cfg, remoteCmd, nil)
}

// StartBridgeWithConfig launches a long-lived SSH process executing remoteCmd
// with optional per-attempt interactive/agent settings from execCfg.
func (r *Runner) StartBridgeWithConfig(ctx context.Context, cfg *leapmuxv1.SshHostConfig, remoteCmd string, execCfg *AttemptExecConfig) (*BridgeProcess, error) {
	args, err := r.BuildSSHArgsWithConfig(cfg, ModeBridge, "", execCfg)
	if err != nil {
		return nil, err
	}
	args = append(args, remoteCmd)

	envOverrides, interactive := execEnvOverrides(execCfg)
	cmd := r.newSSHCommandWithEnv(ctx, envOverrides, interactive, args...)
	stdinPipe, err := cmd.StdinPipe()
	if err != nil {
		return nil, fmt.Errorf("ssh bridge stdin pipe: %w", err)
	}
	stdoutPipe, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdinPipe.Close()
		return nil, fmt.Errorf("ssh bridge stdout pipe: %w", err)
	}

	owner := procutil.PrepareProcess(cmd)
	bp := &BridgeProcess{
		Cmd:    cmd,
		Stdin:  stdinPipe,
		Stdout: stdoutPipe,
		owner:  owner,
		stderr: cappedBuffer{max: 64 * 1024},
	}
	if execCfg != nil && execCfg.StderrSink != nil {
		cmd.Stderr = io.MultiWriter(&bp.stderr, execCfg.StderrSink)
	} else {
		cmd.Stderr = &bp.stderr
	}

	if err := owner.Start(); err != nil {
		_ = owner.Close()
		_ = stdinPipe.Close()
		_ = stdoutPipe.Close()
		return nil, classifyCommandError(ctx, "", err, false)
	}
	return bp, nil
}

// StartSession launches a long-lived SSH process executing POSIX `/bin/sh -s`
// on context.Background() so caller cancellation can be attached and detached
// cleanly without tearing down a parked Test session or promoted live bridge.
func (r *Runner) StartSession(cfg *leapmuxv1.SshHostConfig, execCfg *AttemptExecConfig) (*BridgeProcess, error) {
	return r.StartBridgeWithConfig(context.Background(), cfg, "/bin/sh -s", execCfg)
}

// classifyContextError wraps context.DeadlineExceeded as a TIMEOUT *SshError
// (preserving DeadlineExceeded via Unwrap) and returns context.Canceled as-is.
func classifyContextError(stderr string, ctxErr error) error {
	if errors.Is(ctxErr, context.DeadlineExceeded) {
		return ClassifyStderr(stderr, ctxErr)
	}
	return ctxErr
}

// classifyCommandError checks ctx.Err() first so mid-flight CommandContext
// termination returns TIMEOUT on DeadlineExceeded and propagates Canceled
// cleanly instead of misclassifying the signal-killed *exec.ExitError (-1).
func classifyCommandError(ctx context.Context, stderr string, err error, allowRemoteExit bool) error {
	if err == nil {
		return nil
	}
	if ctx != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return classifyContextError(stderr, ctxErr)
		}
	}
	if allowRemoteExit {
		return classifyExecError(stderr, err)
	}
	return ClassifyStderr(stderr, err)
}

// classifyExecError only maps exit code 255 (OpenSSH transport/auth failure)
// or exec/context errors to SshError; non-255 exit codes belong to the remote
// command itself.
func classifyExecError(stderr string, err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, context.Canceled) {
		return err
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, exec.ErrNotFound) {
		return ClassifyStderr(stderr, err)
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) && exitErr.ExitCode() != 255 {
		return fmt.Errorf("remote command exited with status %d: %s", exitErr.ExitCode(), strings.TrimSpace(stderr))
	}
	return ClassifyStderr(stderr, err)
}

// isHostKeyChangedStderr reports whether OpenSSH warned that the host key
// differs from its known_hosts entry. OpenSSH prints this warning under every
// StrictHostKeyChecking policy, so the warning alone does not mean that
// OpenSSH refused the connection. isHostKeyChangeRefusedStderr decides that.
func isHostKeyChangedStderr(lower string) bool {
	return strings.Contains(lower, "remote host identification has changed") ||
		strings.Contains(lower, "possible dns spoofing") ||
		(strings.Contains(lower, "offending ") && strings.Contains(lower, "key in "))
}

// isHostKeyChangeRefusedStderr reports whether OpenSSH stopped the connection
// because the host key changed. After its changed-key warning, OpenSSH stops
// only when it also prints one of these lines:
//   - "... has changed and you have requested strict checking." under
//     StrictHostKeyChecking yes, ask, or accept-new
//   - "Host key verification failed." after it refuses any host key
//   - "Error: forwarding disabled due to host key check failure" under
//     StrictHostKeyChecking no or off with ExitOnForwardFailure yes
//
// Without one of these lines, OpenSSH continued past the host key check, and
// the warning is only a warning.
func isHostKeyChangeRefusedStderr(lower string) bool {
	return isHostKeyChangedStderr(lower) &&
		(strings.Contains(lower, "requested strict checking") ||
			strings.Contains(lower, "host key verification failed") ||
			strings.Contains(lower, "forwarding disabled due to host key check failure"))
}

// withoutAcceptedHostKeyWarning removes the changed-key warning that OpenSSH
// printed before it continued under StrictHostKeyChecking no or off. It
// removes these lines:
//   - Each warning block. A block starts at a line framed by '@' and ends at
//     the "Offending ... key in <file>:<line>" line. A DNS spoofing block
//     directly before the changed-key block ends the same way.
//   - Each notice about a feature that OpenSSH turned off because it does not
//     trust the host key.
//
// It keeps a block that has no "Offending" line, because then the end of the
// block is unknown and the error that follows it could be lost.
func withoutAcceptedHostKeyWarning(stderr string) string {
	var kept, block []string
	inBlock := false
	for _, line := range strings.Split(stderr, "\n") {
		line = strings.TrimSuffix(line, "\r")
		lower := strings.ToLower(strings.TrimSpace(line))
		if inBlock {
			block = append(block, line)
			if strings.HasPrefix(lower, "offending ") {
				inBlock = false
				block = nil
			}
			continue
		}
		switch {
		case len(lower) > 1 && strings.HasPrefix(lower, "@") && strings.HasSuffix(lower, "@"):
			inBlock = true
			block = []string{line}
		case strings.Contains(lower, "disabled to avoid man-in-the-middle attacks"),
			strings.Contains(lower, "updatehostkeys is disabled because the host key is not trusted"):
			// A notice about a feature that OpenSSH turned off. Drop it.
		default:
			kept = append(kept, line)
		}
	}
	kept = append(kept, block...)
	return strings.Join(kept, "\n")
}

func isHostKeyUnknownStderr(lower string) bool {
	return strings.Contains(lower, "host key verification failed") ||
		strings.Contains(lower, "are you sure you want to continue connecting") ||
		(strings.Contains(lower, "no ") && strings.Contains(lower, "host key is known for")) ||
		strings.Contains(lower, "key is not known by any other names")
}

// ClassifyStderr inspects OpenSSH stderr and process errors and returns a
// structured *SshError with an actionable SshErrorCode.
func ClassifyStderr(stderr string, cause error) *SshError {
	if errors.Is(cause, exec.ErrNotFound) {
		return &SshError{
			Code:    leapmuxv1.SshErrorCode_SSH_ERROR_CODE_SSH_UNAVAILABLE,
			Message: "OpenSSH client ('ssh') was not found on PATH",
			Cause:   cause,
		}
	}
	if errors.Is(cause, context.DeadlineExceeded) {
		return &SshError{
			Code:    leapmuxv1.SshErrorCode_SSH_ERROR_CODE_TIMEOUT,
			Message: "SSH connection timed out",
			Cause:   cause,
		}
	}

	lower := strings.ToLower(stderr)
	// Host key changed must take priority over generic host key verification failure.
	if isHostKeyChangeRefusedStderr(lower) {
		return &SshError{
			Code:    leapmuxv1.SshErrorCode_SSH_ERROR_CODE_HOST_KEY_CHANGED,
			Message: cmp.Or(strings.TrimSpace(stderr), "Remote SSH host key has changed"),
			Cause:   cause,
		}
	}
	// Under StrictHostKeyChecking no or off, OpenSSH warns about a stale
	// known_hosts entry and continues the connection. The user accepted that
	// risk, so classify the failure that follows, without the warning.
	if isHostKeyChangedStderr(lower) {
		stderr = withoutAcceptedHostKeyWarning(stderr)
		lower = strings.ToLower(stderr)
	}
	trimmed := strings.TrimSpace(stderr)

	authFailed := strings.Contains(lower, "permission denied") ||
		strings.Contains(lower, "authentication failed") ||
		strings.Contains(lower, "no more authentication methods to try") ||
		strings.Contains(lower, "too many authentication failures")

	if isHostKeyUnknownStderr(lower) {
		return &SshError{
			Code:    leapmuxv1.SshErrorCode_SSH_ERROR_CODE_HOST_KEY_UNKNOWN,
			Message: cmp.Or(trimmed, "Remote SSH host key is not trusted"),
			Cause:   cause,
		}
	}
	if authFailed {
		return &SshError{
			Code:    leapmuxv1.SshErrorCode_SSH_ERROR_CODE_AUTH_FAILED,
			Message: cmp.Or(trimmed, "SSH authentication failed"),
			Cause:   cause,
		}
	}
	if strings.Contains(lower, "timed out") {
		return &SshError{
			Code:    leapmuxv1.SshErrorCode_SSH_ERROR_CODE_TIMEOUT,
			Message: cmp.Or(trimmed, "SSH connection timed out"),
			Cause:   cause,
		}
	}

	msg := trimmed
	if msg == "" && cause != nil {
		msg = cause.Error()
	}
	return &SshError{
		Code:    leapmuxv1.SshErrorCode_SSH_ERROR_CODE_UNREACHABLE,
		Message: cmp.Or(msg, "SSH command failed"),
		Cause:   cause,
	}
}
