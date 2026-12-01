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

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/locallisten"
	"github.com/leapmux/leapmux/util/atomicfile"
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
	// ModeCheckHostKey runs verbose StrictHostKeyChecking=yes host-key
	// verification against the user's real known_hosts files.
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
	// OpenSSH arguments. Enabled on Hub and Desktop Distributed; CLI leaves
	// this false so --identity accepts arbitrary local paths.
	ConfineIdentityFileToSSHDir bool
}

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
	if r != nil && len(r.Env) > 0 {
		return r.Env
	}
	return nil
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
		args = append(args,
			"-o", "BatchMode=yes",
			"-o", "StrictHostKeyChecking=yes",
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
			"-o", "StrictHostKeyChecking=yes",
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
			"-o", "StrictHostKeyChecking=yes",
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
	cmd := exec.CommandContext(ctx, r.sshBin(), args...)
	if env := r.cmdEnv(); env != nil {
		cmd.Env = env
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return nil, ClassifyStderr(stderr.String(), err)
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

	cmd := exec.CommandContext(ctx, r.sshBin(), args...)
	if env := r.cmdEnv(); env != nil {
		cmd.Env = env
	}
	cmd.Stdin = stdin
	var outBuf, errBuf bytes.Buffer
	cmd.Stdout = &outBuf
	cmd.Stderr = &errBuf

	runErr := cmd.Run()
	if runErr != nil {
		return outBuf.Bytes(), errBuf.Bytes(), classifyExecError(errBuf.String(), runErr)
	}
	return outBuf.Bytes(), errBuf.Bytes(), nil
}

// BridgeProcess represents a running long-lived SSH bridge child process.
type BridgeProcess struct {
	Cmd    *exec.Cmd
	Stdin  io.WriteCloser
	Stdout io.ReadCloser

	waitOnce  sync.Once
	waitErr   error
	stderrMu  sync.Mutex
	stderrBuf bytes.Buffer
	stderrWG  sync.WaitGroup
}

// Stderr returns all captured stderr bytes from the SSH process.
func (p *BridgeProcess) Stderr() string {
	p.stderrMu.Lock()
	defer p.stderrMu.Unlock()
	return p.stderrBuf.String()
}

// Wait waits for the stderr reader to drain and then reaps the SSH child
// process (obeying os/exec's StderrPipe contract that all reads complete
// before Cmd.Wait closes the pipe). Safe to call multiple times or concurrently.
func (p *BridgeProcess) Wait() error {
	p.waitOnce.Do(func() {
		p.stderrWG.Wait()
		p.waitErr = p.Cmd.Wait()
	})
	return p.waitErr
}

// Close closes stdin and kills the SSH process if still running.
func (p *BridgeProcess) Close() error {
	if p.Stdin != nil {
		_ = p.Stdin.Close()
	}
	if p.Cmd != nil && p.Cmd.Process != nil {
		_ = p.Cmd.Process.Kill()
	}
	return nil
}

// GracefulClose closes stdin so the remote `_ssh-bridge` can perform clean
// shutdown (such as stopping an ephemeral Worker and deleting its temp dir),
// waits up to waitTimeout using an independent timer, and escalates to Kill
// only if the child does not exit in time.
func (p *BridgeProcess) GracefulClose(waitTimeout time.Duration) error {
	if p.Stdin != nil {
		_ = p.Stdin.Close()
	}
	if waitTimeout <= 0 {
		_ = p.Close()
		return p.Wait()
	}
	done := make(chan error, 1)
	go func() {
		done <- p.Wait()
	}()
	timer := time.NewTimer(waitTimeout)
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

	cmd := exec.CommandContext(ctx, r.sshBin(), args...)
	if env := r.cmdEnv(); env != nil {
		cmd.Env = env
	}
	stdinPipe, err := cmd.StdinPipe()
	if err != nil {
		return nil, fmt.Errorf("ssh bridge stdin pipe: %w", err)
	}
	stdoutPipe, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdinPipe.Close()
		return nil, fmt.Errorf("ssh bridge stdout pipe: %w", err)
	}
	stderrPipe, err := cmd.StderrPipe()
	if err != nil {
		_ = stdinPipe.Close()
		_ = stdoutPipe.Close()
		return nil, fmt.Errorf("ssh bridge stderr pipe: %w", err)
	}

	if err := cmd.Start(); err != nil {
		_ = stdinPipe.Close()
		_ = stdoutPipe.Close()
		_ = stderrPipe.Close()
		return nil, ClassifyStderr("", err)
	}

	bp := &BridgeProcess{
		Cmd:    cmd,
		Stdin:  stdinPipe,
		Stdout: stdoutPipe,
	}
	bp.stderrWG.Add(1)
	go func() {
		defer bp.stderrWG.Done()
		buf := make([]byte, 4096)
		for {
			n, rErr := stderrPipe.Read(buf)
			if n > 0 {
				bp.stderrMu.Lock()
				// Cap retained stderr buffer at 64 KiB.
				if bp.stderrBuf.Len() < 64*1024 {
					rem := 64*1024 - bp.stderrBuf.Len()
					if n > rem {
						n = rem
					}
					_, _ = bp.stderrBuf.Write(buf[:n])
				}
				bp.stderrMu.Unlock()
			}
			if rErr != nil {
				return
			}
		}
	}()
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
	cmd := exec.CommandContext(ctx, r.sshBin(), args...)
	if env := r.cmdEnv(); env != nil {
		cmd.Env = env
	}
	_ = cmd.Run()
}

// classifyExecError only maps exit code 255 (OpenSSH transport/auth failure)
// or exec/context errors to SshError; non-255 exit codes belong to the remote
// command itself.
func classifyExecError(stderr string, err error) error {
	if err == nil {
		return nil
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

// sshFatalTransportTokens lists OpenSSH diagnostic fragments that indicate a
// transport, KEX, DNS, or forwarding failure rather than host-key verification
// or authentication progress.
var sshFatalTransportTokens = []string{
	"kex_exchange_identification",
	"ssh_dispatch_run_fatal",
	"unable to negotiate",
	"connection closed",
	"connection reset",
	"connection refused",
	"stdio forwarding failed",
	"could not resolve hostname",
	"no route to host",
	"network is unreachable",
	"banner exchange",
}

func isHostKeyChangedStderr(lower string) bool {
	return strings.Contains(lower, "remote host identification has changed") ||
		strings.Contains(lower, "possible dns spoofing") ||
		(strings.Contains(lower, "offending ") && strings.Contains(lower, "key in "))
}

func hasSSHFatalTransportToken(lower string) bool {
	for _, tok := range sshFatalTransportTokens {
		if strings.Contains(lower, tok) {
			return true
		}
	}
	return false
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

	// Host key changed must take priority over generic host key verification failure.
	if isHostKeyChangedStderr(lower) {
		return &SshError{
			Code:    leapmuxv1.SshErrorCode_SSH_ERROR_CODE_HOST_KEY_CHANGED,
			Message: cmp.Or(trimmed, "Remote SSH host key has changed"),
			Cause:   cause,
		}
	}
	if strings.Contains(lower, "host key verification failed") ||
		strings.Contains(lower, "are you sure you want to continue connecting") ||
		(strings.Contains(lower, "no ") && strings.Contains(lower, "host key is known for")) ||
		strings.Contains(lower, "key is not known by any other names") {
		return &SshError{
			Code:    leapmuxv1.SshErrorCode_SSH_ERROR_CODE_HOST_KEY_UNKNOWN,
			Message: cmp.Or(trimmed, "Remote SSH host key is not trusted"),
			Cause:   cause,
		}
	}
	if strings.Contains(lower, "permission denied") ||
		strings.Contains(lower, "authentication failed") ||
		strings.Contains(lower, "no more authentication methods to try") ||
		strings.Contains(lower, "too many authentication failures") {
		return &SshError{
			Code:    leapmuxv1.SshErrorCode_SSH_ERROR_CODE_AUTH_FAILED,
			Message: cmp.Or(trimmed, "SSH authentication failed"),
			Cause:   cause,
		}
	}
	if strings.Contains(lower, "connection timed out") ||
		strings.Contains(lower, "operation timed out") ||
		strings.Contains(lower, "timed out") {
		return &SshError{
			Code:    leapmuxv1.SshErrorCode_SSH_ERROR_CODE_TIMEOUT,
			Message: cmp.Or(trimmed, "SSH connection timed out"),
			Cause:   cause,
		}
	}
	if hasSSHFatalTransportToken(lower) {
		return &SshError{
			Code:    leapmuxv1.SshErrorCode_SSH_ERROR_CODE_UNREACHABLE,
			Message: cmp.Or(trimmed, "SSH host is unreachable"),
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
