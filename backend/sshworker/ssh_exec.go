package sshworker

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/coder/quartz"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/locallisten"
	"github.com/leapmux/leapmux/util/atomicfile"
)

const (
	bridgeCloseSessWaitTimerTag = "sshworker.bridge_close_sess_wait"
	bridgeCloseProcWaitTimerTag = "sshworker.bridge_close_proc_wait"
)

// RunMode selects which OpenSSH command flags BuildSSHArgs generates.
type RunMode int

const (
	// ModeExec runs short-lived commands (probe, upload, control) with
	// ControlMaster=auto for fast reuse.
	ModeExec RunMode = iota
	// ModeBridge runs a long-lived stdio bridge with ControlMaster=no.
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

// Runner executes system OpenSSH (`ssh`) commands with strict option hygiene,
// short hashed ControlPath sockets, and deterministic stderr classification.
type Runner struct {
	SSHBinary      string
	SSHConfigPath  string
	KnownHostsPath string
	ControlDir     string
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

func (r *Runner) sshBin() string {
	if r != nil && r.SSHBinary != "" {
		return r.SSHBinary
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
	var base []string
	if r != nil && len(r.Env) > 0 {
		base = r.Env
	} else {
		base = os.Environ()
	}

	out := make([]string, 0, len(base)+3)
	var origLCAll string
	hasLCCType := false
	for _, entry := range base {
		k, v, ok := strings.Cut(entry, "=")
		if !ok {
			out = append(out, entry)
			continue
		}
		switch strings.ToUpper(k) {
		case "LC_ALL":
			origLCAll = v
			continue
		case "LC_MESSAGES", "LANGUAGE":
			continue
		case "LC_CTYPE":
			if v != "" {
				hasLCCType = true
			}
		}
		out = append(out, entry)
	}
	if !hasLCCType && origLCAll != "" {
		out = append(out, "LC_CTYPE="+origLCAll)
	}
	out = append(out, "LC_MESSAGES=C", "LANGUAGE=C")
	return out
}

func (r *Runner) newSSHCommand(ctx context.Context, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, r.sshBin(), args...)
	cmd.Env = r.cmdEnv()
	configureSSHCommand(cmd)
	return cmd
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

// ControlPath computes a short (< 104 bytes on macOS) hashed OpenSSH
// ControlPath keyed on all connection-affecting fields so changing any option
// (including ForwardAgent or ExtraSshOptions) never reuses a stale master.
func (r *Runner) ControlPath(cfg *leapmuxv1.SshHostConfig) (string, error) {
	if err := ValidateConfig(cfg); err != nil {
		return "", err
	}
	h := sha256.New()
	writeField := func(k, v string) {
		h.Write([]byte(k))
		h.Write([]byte{0})
		h.Write([]byte(v))
		h.Write([]byte{0})
	}
	writeField("target", cfg.GetTarget())
	writeField("user", cfg.GetUser())
	writeField("port", strconv.Itoa(int(cfg.GetPort())))
	writeField("identity", cfg.GetIdentityFile())
	writeField("proxy_jump", cfg.GetProxyJump())
	writeField("forward_agent", strconv.FormatBool(cfg.GetForwardAgent()))
	writeField("config", r.effectiveConfigPath())
	writeField("known_hosts", r.effectiveKnownHostsPath())
	for _, opt := range cfg.GetExtraSshOptions() {
		writeField("extra", opt)
	}
	name := "c-" + hex.EncodeToString(h.Sum(nil)[:8])

	// OpenSSH appends a random ~17-byte temp suffix when binding ControlPath,
	// and Unix sun_path is capped at MaxUnixSocketPathBytes() (103 on macOS,
	// 107 on Linux). Keep ControlPath well under 104 bytes (<= 84 bytes when
	// possible, always < 104).
	maxControlPath := locallisten.MaxUnixSocketPathBytes()
	if maxControlPath > 103 {
		maxControlPath = 103
	}
	// Reserve 18 bytes for OpenSSH's own control-socket bind suffix.
	preferredMax := maxControlPath - 18

	var candidates []string
	if r != nil && r.ControlDir != "" {
		candidates = append(candidates, r.ControlDir)
	}
	uid := strconv.Itoa(os.Getuid())
	if tmp := os.TempDir(); tmp != "" {
		candidates = append(candidates, filepath.Join(tmp, "lmx-c-"+uid))
	}
	candidates = append(candidates, filepath.Join("/tmp", "lmx-c-"+uid))

	for _, dir := range candidates {
		p := filepath.Join(dir, name)
		if len(p) <= preferredMax {
			if err := atomicfile.MkdirAllPrivate(dir); err == nil {
				return p, nil
			}
		}
	}
	// Last resort: check strict < 104 limit.
	for _, dir := range candidates {
		p := filepath.Join(dir, name)
		if len(p) < 104 {
			if err := atomicfile.MkdirAllPrivate(dir); err == nil {
				return p, nil
			}
		}
	}
	return "", fmt.Errorf("cannot build ControlPath under %d bytes", maxControlPath)
}

// BuildSSHArgs builds the complete OpenSSH argument vector for cfg and mode.
// tempKnownHostsPath is required only when mode == ModeProbeHostKey.
func (r *Runner) BuildSSHArgs(cfg *leapmuxv1.SshHostConfig, mode RunMode, tempKnownHostsPath string) ([]string, error) {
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
	case ModeExec:
		// Omit StrictHostKeyChecking so ~/.ssh/config controls host-key policy
		// per host (including ProxyJump hops): under BatchMode=yes, OpenSSH
		// rejects unknown keys when StrictHostKeyChecking is unset (ask) or
		// yes, while honoring accept-new, no, and off from local SSH config.
		// ExtraSshOptions still forbids StrictHostKeyChecking and
		// UserKnownHostsFile so RPC callers cannot weaken verification.
		args = append(args,
			"-o", "BatchMode=yes",
		)
		// Win32-OpenSSH does not support ControlMaster/ControlPersist multiplexing.
		if runtime.GOOS != "windows" {
			ctlPath, ctlErr := r.ControlPath(cfg)
			if ctlErr != nil {
				return nil, ctlErr
			}
			escapedCtl, escErr := EscapeOpenSSHOptionPath(ctlPath)
			if escErr != nil {
				return nil, fmt.Errorf("invalid ControlPath: %w", escErr)
			}
			args = append(args,
				"-o", "ControlMaster=auto",
				"-o", "ControlPersist=60",
				"-o", "ControlPath="+escapedCtl,
			)
		}
		args = append(args,
			"-o", "ForwardAgent="+boolYesNo(cfg.GetForwardAgent()),
		)
	case ModeBridge:
		args = append(args,
			"-o", "BatchMode=yes",
			"-o", "ControlMaster=no",
			"-o", "ControlPath=none",
			"-o", "ForwardAgent="+boolYesNo(cfg.GetForwardAgent()),
		)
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

// ResolveSSHConfig invokes `ssh -G` for cfg and returns the evaluated key-value
// pairs (first occurrence per lowercase key, matching OpenSSH precedence).
func (r *Runner) ResolveSSHConfig(ctx context.Context, cfg *leapmuxv1.SshHostConfig) (map[string]string, error) {
	args, err := r.BuildSSHArgs(cfg, ModeResolveConfig, "")
	if err != nil {
		return nil, err
	}
	cmd := r.newSSHCommand(ctx, args...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return nil, classifyCommandError(ctx, stderr.String(), err, false)
	}

	out := make(map[string]string)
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
		if _, exists := out[lk]; !exists {
			out[lk] = strings.TrimSpace(v)
		}
	}
	return out, nil
}

// Exec runs remoteCmd over SSH in ModeExec and returns stdout, stderr, and any
// classified SSH/exit error.
func (r *Runner) Exec(ctx context.Context, cfg *leapmuxv1.SshHostConfig, remoteCmd string, stdin io.Reader) (stdout, stderr []byte, err error) {
	args, err := r.BuildSSHArgs(cfg, ModeExec, "")
	if err != nil {
		return nil, nil, err
	}
	args = append(args, remoteCmd)

	cmd := r.newSSHCommand(ctx, args...)
	cmd.Stdin = stdin
	var outBuf, errBuf bytes.Buffer
	cmd.Stdout = &outBuf
	cmd.Stderr = &errBuf

	runErr := cmd.Run()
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

	waitOnce sync.Once
	waitErr  error
	stderr   cappedBuffer
}

// Stderr returns all captured stderr bytes from the SSH process.
func (p *BridgeProcess) Stderr() string {
	return p.stderr.String()
}

// Wait reaps the SSH child process. Safe to call multiple times or concurrently.
func (p *BridgeProcess) Wait() error {
	p.waitOnce.Do(func() {
		p.waitErr = p.Cmd.Wait()
	})
	return p.waitErr
}

// Close closes stdin and kills the SSH process group if still running.
func (p *BridgeProcess) Close() error {
	if p.Stdin != nil {
		_ = p.Stdin.Close()
	}
	if p.Cmd != nil && p.Cmd.Process != nil {
		_ = killSSHProcessGroup(p.Cmd)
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
// remoteCmd and returns handles to its stdin, stdout, and captured stderr.
func (r *Runner) StartBridge(ctx context.Context, cfg *leapmuxv1.SshHostConfig, remoteCmd string) (*BridgeProcess, error) {
	args, err := r.BuildSSHArgs(cfg, ModeBridge, "")
	if err != nil {
		return nil, err
	}
	args = append(args, remoteCmd)

	cmd := r.newSSHCommand(ctx, args...)
	stdinPipe, err := cmd.StdinPipe()
	if err != nil {
		return nil, fmt.Errorf("ssh bridge stdin pipe: %w", err)
	}
	stdoutPipe, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdinPipe.Close()
		return nil, fmt.Errorf("ssh bridge stdout pipe: %w", err)
	}

	bp := &BridgeProcess{
		Cmd:    cmd,
		Stdin:  stdinPipe,
		Stdout: stdoutPipe,
		stderr: cappedBuffer{max: 64 * 1024},
	}
	cmd.Stderr = &bp.stderr

	if err := cmd.Start(); err != nil {
		_ = stdinPipe.Close()
		_ = stdoutPipe.Close()
		return nil, classifyCommandError(ctx, "", err, false)
	}
	return bp, nil
}

// CloseMaster cleanly asks any active OpenSSH ControlMaster for cfg to exit.
func (r *Runner) CloseMaster(ctx context.Context, cfg *leapmuxv1.SshHostConfig) {
	if runtime.GOOS == "windows" {
		return
	}
	ctlPath, err := r.ControlPath(cfg)
	if err != nil {
		return
	}
	if _, statErr := os.Stat(ctlPath); statErr != nil {
		return
	}
	escapedCtl, err := EscapeOpenSSHOptionPath(ctlPath)
	if err != nil {
		return
	}
	parsed, err := ParseTarget(cfg.GetTarget())
	if err != nil {
		return
	}
	args := []string{"-O", "exit", "-o", "ControlPath=" + escapedCtl}
	if cfgPath := r.effectiveConfigPath(); cfgPath != "" {
		args = append(args, "-F", cfgPath)
	}
	args = append(args, "--", parsed.Host)
	cmd := r.newSSHCommand(ctx, args...)
	_ = cmd.Run()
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
			if errors.Is(ctxErr, context.DeadlineExceeded) {
				return ClassifyStderr(stderr, ctxErr)
			}
			return ctxErr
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

func isHostKeyChangedStderr(lower string) bool {
	return strings.Contains(lower, "remote host identification has changed") ||
		strings.Contains(lower, "possible dns spoofing") ||
		(strings.Contains(lower, "offending ") && strings.Contains(lower, "key in "))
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
	trimmed := strings.TrimSpace(stderr)

	authFailed := strings.Contains(lower, "permission denied") ||
		strings.Contains(lower, "authentication failed") ||
		strings.Contains(lower, "no more authentication methods to try") ||
		strings.Contains(lower, "too many authentication failures")

	// Under StrictHostKeyChecking no/off with a stale known_hosts entry,
	// OpenSSH prints the REMOTE HOST IDENTIFICATION HAS CHANGED banner and
	// "disabled to avoid man-in-the-middle attacks" / "updatehostkeys is
	// disabled" notices, then proceeds past host-key checking. Treat that
	// warning as non-fatal when OpenSSH did not abort host-key verification.
	hostKeyWarningOnly := !strings.Contains(lower, "host key verification failed") &&
		!strings.Contains(lower, "requested strict checking") &&
		(authFailed ||
			strings.Contains(lower, "disabled to avoid man-in-the-middle attacks") ||
			strings.Contains(lower, "updatehostkeys is disabled"))

	// Host key changed must take priority over generic host key verification failure.
	if isHostKeyChangedStderr(lower) && !hostKeyWarningOnly {
		return &SshError{
			Code:    leapmuxv1.SshErrorCode_SSH_ERROR_CODE_HOST_KEY_CHANGED,
			Message: cmp.Or(trimmed, "Remote SSH host key has changed"),
			Cause:   cause,
		}
	}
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
