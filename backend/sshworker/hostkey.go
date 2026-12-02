package sshworker

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"unicode"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/filelock"
	"github.com/leapmux/leapmux/util/atomicfile"
	"github.com/leapmux/leapmux/util/pathutil"
)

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

// HostKeyProbe holds the host key captured by OpenSSH through the real
// ProxyJump / ProxyCommand chain.
type HostKeyProbe struct {
	KnownHostsLine  string
	KeyType         string
	Fingerprint     string
	KnownHostsEntry string
}

// fillHostKeyProbeDetails populates probe.KeyType and probe.Fingerprint via
// ProbeHostKey when either is absent, preserving probe.KnownHostsEntry.
func fillHostKeyProbeDetails(ctx context.Context, runner *Runner, cfg *leapmuxv1.SshHostConfig, probe *HostKeyProbe) error {
	if probe.KeyType != "" && probe.Fingerprint != "" {
		return nil
	}
	probed, err := ProbeHostKey(ctx, runner, cfg)
	if err != nil {
		return err
	}
	probe.KeyType = probed.KeyType
	probe.Fingerprint = probed.Fingerprint
	return nil
}

// ProbeHostKey invokes system `ssh` through the real config and
// ProxyJump/ProxyCommand chain with StrictHostKeyChecking=accept-new into an
// isolated temporary known_hosts file, then parses the captured entry with
// golang.org/x/crypto/ssh.
func ProbeHostKey(ctx context.Context, runner *Runner, cfg *leapmuxv1.SshHostConfig) (HostKeyProbe, error) {
	if runner == nil {
		runner = &Runner{}
	}
	tmpDir, err := os.MkdirTemp("", "leapmux-ssh-probe-*")
	if err != nil {
		return HostKeyProbe{}, fmt.Errorf("create host key probe dir: %w", err)
	}
	defer func() { _ = os.RemoveAll(tmpDir) }()

	tempKH := filepath.Join(tmpDir, "known_hosts")
	if err := os.WriteFile(tempKH, nil, 0o600); err != nil {
		return HostKeyProbe{}, fmt.Errorf("create temp known_hosts: %w", err)
	}

	args, err := runner.BuildSSHArgs(cfg, ModeProbeHostKey, tempKH)
	if err != nil {
		return HostKeyProbe{}, err
	}
	cmd := runner.newSSHCommand(ctx, args...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	runErr := cmd.Run()

	raw, readErr := os.ReadFile(tempKH)
	if readErr != nil {
		return HostKeyProbe{}, fmt.Errorf("read probed known_hosts: %w", readErr)
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		if runErr != nil {
			return HostKeyProbe{}, classifyCommandError(ctx, stderr.String(), runErr, false)
		}
		if ctxErr := ctx.Err(); ctxErr != nil {
			return HostKeyProbe{}, classifyCommandError(ctx, stderr.String(), ctxErr, false)
		}
		return HostKeyProbe{}, &SshError{
			Code:    leapmuxv1.SshErrorCode_SSH_ERROR_CODE_UNREACHABLE,
			Message: "SSH probe completed without capturing a remote host key",
		}
	}

	// Parse lines in order and return the first valid known_hosts entry.
	for _, lineBytes := range bytes.Split(trimmed, []byte{'\n'}) {
		line := strings.TrimSpace(string(lineBytes))
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		_, _, pubKey, _, _, parseErr := ssh.ParseKnownHosts([]byte(line + "\n"))
		if parseErr != nil {
			continue
		}
		return HostKeyProbe{
			KnownHostsLine: line,
			KeyType:        pubKey.Type(),
			Fingerprint:    ssh.FingerprintSHA256(pubKey),
		}, nil
	}

	return HostKeyProbe{}, fmt.Errorf("could not parse probed host key from OpenSSH output")
}

// ResolveKnownHostsPath returns the writable known_hosts path that OpenSSH
// evaluates for cfg, honoring LEAPMUX_SSH_KNOWN_HOSTS first and `ssh -G` as
// the primary source of truth.
func ResolveKnownHostsPath(ctx context.Context, runner *Runner, cfg *leapmuxv1.SshHostConfig) (string, error) {
	if runner == nil {
		runner = &Runner{}
	}
	if envKH := runner.effectiveKnownHostsPath(); envKH != "" {
		return resolveKnownHostsPathFromResolved(runner, cfg, nil)
	}
	resolved, err := runner.ResolveSSHConfig(ctx, cfg)
	if err != nil {
		return "", err
	}
	return resolveKnownHostsPathFromResolved(runner, cfg, resolved)
}

func resolveKnownHostsPathFromResolved(runner *Runner, cfg *leapmuxv1.SshHostConfig, resolved map[string]string) (string, error) {
	if runner == nil {
		runner = &Runner{}
	}
	homeDir, _ := os.UserHomeDir()

	if envKH := runner.effectiveKnownHostsPath(); envKH != "" {
		if _, err := EscapeOpenSSHOptionPath(envKH); err != nil {
			return "", fmt.Errorf("invalid %s: %w", EnvSSHKnownHosts, err)
		}
		return pathutil.ExpandHome(envKH, homeDir), nil
	}

	raw := strings.TrimSpace(resolved["userknownhostsfile"])
	if raw == "" {
		if homeDir == "" {
			return "", errors.New("cannot resolve user home directory for ~/.ssh/known_hosts")
		}
		return filepath.Join(homeDir, ".ssh", "known_hosts"), nil
	}
	if strings.EqualFold(raw, "none") || isNullKnownHostsPath(raw) {
		return "", fmt.Errorf("SSH UserKnownHostsFile is disabled (%s); configure a writable known_hosts file or set %s", raw, EnvSSHKnownHosts)
	}

	var candidates []string
	if strings.Contains(raw, " ") {
		if disambiguated, ok := disambiguateKnownHostsFromConfig(runner.effectiveConfigPath(), cfg.GetTarget(), raw, homeDir); ok {
			candidates = disambiguated
		}
	}
	if len(candidates) == 0 {
		candidates = splitKnownHostsPaths(raw)
	}

	var nonNull []string
	for _, c := range candidates {
		c = strings.TrimSpace(c)
		if c == "" || isNullKnownHostsPath(c) {
			continue
		}
		nonNull = append(nonNull, pathutil.ExpandHome(c, homeDir))
	}
	if len(nonNull) == 0 {
		return "", fmt.Errorf("SSH UserKnownHostsFile resolved only to a null device; configure a writable known_hosts file or set %s", EnvSSHKnownHosts)
	}

	for _, path := range nonNull {
		if isKnownHostsPathWritable(path) {
			return path, nil
		}
	}
	return "", fmt.Errorf("no writable UserKnownHostsFile path found among: %s", strings.Join(nonNull, ", "))
}

// disambiguateKnownHostsFromConfig uses quoted UserKnownHostsFile tokens from
// the Include-aware SSH config chain ONLY when they contain no unexpanded % or
// ${...} tokens and join with single spaces to match ssh -G's output verbatim.
func disambiguateKnownHostsFromConfig(cfgPath, target, sshGValue, homeDir string) ([]string, bool) {
	if cfgPath == "" {
		if homeDir == "" {
			return nil, false
		}
		cfgPath = filepath.Join(homeDir, ".ssh", "config")
	}
	parsed, err := ParseTarget(target)
	if err != nil {
		return nil, false
	}
	tokens, ok := extractQuotedUserKnownHostsTokens(cfgPath, parsed.Host, homeDir)
	if !ok || len(tokens) == 0 {
		return nil, false
	}
	expanded := make([]string, len(tokens))
	for i, tok := range tokens {
		if strings.Contains(tok, "%") || strings.Contains(tok, "${") {
			return nil, false
		}
		expanded[i] = pathutil.ExpandHome(tok, homeDir)
	}
	// Compare both unexpanded (for configs where ssh -G preserves or expands ~/)
	// and expanded forms against ssh -G's verbatim string.
	if strings.Join(expanded, " ") == sshGValue {
		return expanded, true
	}
	if strings.Join(tokens, " ") == sshGValue {
		return expanded, true
	}
	return nil, false
}

// splitKnownHostsPaths splits `ssh -G`'s space-joined `userknownhostsfile`
// string on path-start boundaries: leading-space "/", "./", "../", "~/",
// Windows drive/UNC prefixes, or "/dev/null". Never splits on "none".
func splitKnownHostsPaths(raw string) []string {
	var out []string
	start := 0
	for i := 0; i < len(raw); i++ {
		if raw[i] != ' ' {
			continue
		}
		rest := raw[i+1:]
		if isKnownHostsBoundaryStart(rest) {
			if tok := strings.TrimSpace(raw[start:i]); tok != "" {
				out = append(out, tok)
			}
			start = i + 1
		}
	}
	if tok := strings.TrimSpace(raw[start:]); tok != "" {
		out = append(out, tok)
	}
	return out
}

func isKnownHostsBoundaryStart(rest string) bool {
	if strings.HasPrefix(rest, "/") ||
		strings.HasPrefix(rest, "./") ||
		strings.HasPrefix(rest, "../") ||
		strings.HasPrefix(rest, "~/") ||
		strings.HasPrefix(rest, `\\`) {
		return true
	}
	// Windows drive prefix: "C:\" or "C:/".
	if len(rest) >= 3 && unicode.IsLetter(rune(rest[0])) && rest[1] == ':' && (rest[2] == '\\' || rest[2] == '/') {
		return true
	}
	return false
}

func isNullKnownHostsPath(p string) bool {
	return p == "/dev/null" || strings.EqualFold(p, "nul") || strings.EqualFold(p, `\\.\nul`)
}

func isKnownHostsPathWritable(path string) bool {
	info, err := os.Stat(path)
	if err == nil {
		if info.IsDir() {
			return false
		}
		f, openErr := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0)
		if openErr != nil {
			return false
		}
		_ = f.Close()
		return true
	}
	if !errors.Is(err, os.ErrNotExist) {
		return false
	}
	// File does not exist yet: check if parent exists and is writable, or can be created.
	parent := filepath.Dir(path)
	pInfo, pErr := os.Stat(parent)
	if pErr == nil {
		if !pInfo.IsDir() {
			return false
		}
		tmp, tmpErr := os.CreateTemp(parent, ".leapmux-kh-check-*")
		if tmpErr != nil {
			return false
		}
		tmpName := tmp.Name()
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return true
	}
	return errors.Is(pErr, os.ErrNotExist)
}

func knownHostsEntryFromResolved(resolved map[string]string) string {
	targetHostname := strings.ToLower(strings.TrimSpace(resolved["hostname"]))
	targetPort := strings.TrimSpace(resolved["port"])
	if targetPort == "" {
		targetPort = "22"
	}
	hostKeyAlias := strings.ToLower(strings.TrimSpace(resolved["hostkeyalias"]))
	if hostKeyAlias == "none" {
		hostKeyAlias = ""
	}
	if hostKeyAlias != "" {
		return hostKeyAlias
	}
	if targetHostname == "" {
		return ""
	}
	if targetPort != "22" {
		return fmt.Sprintf("[%s]:%s", targetHostname, targetPort)
	}
	return targetHostname
}

// ResolveKnownHostsEntry resolves the exact known_hosts host token that OpenSSH
// checks for cfg (HostKeyAlias when set, else "[hostname]:port" for non-22
// ports, else "hostname"). Returns "" when `ssh -G` cannot resolve cfg.
func ResolveKnownHostsEntry(ctx context.Context, runner *Runner, cfg *leapmuxv1.SshHostConfig) string {
	if runner == nil {
		runner = &Runner{}
	}
	resolved, err := runner.ResolveSSHConfig(ctx, cfg)
	if err != nil {
		return ""
	}
	return knownHostsEntryFromResolved(resolved)
}

func knownHostsEntryOf(err error) string {
	var se *SshError
	if errors.As(err, &se) {
		return se.HostKeyKnownHostsEntry
	}
	return ""
}

// CheckHostKey verifies the remote host key strictly against the user's real
// known_hosts files using `ssh -v -o StrictHostKeyChecking=yes`.
//
// Returns SSH_HOST_KEY_STATE_TRUSTED ONLY when verbose stderr confirms the
// target host key matched inside the target handshake section AND target
// authentication progressed with zero transport, KEX, or proxy fatal errors.
func CheckHostKey(ctx context.Context, runner *Runner, cfg *leapmuxv1.SshHostConfig) (leapmuxv1.SshHostKeyState, error) {
	state, _, err := checkHostKeyDetailed(ctx, runner, cfg)
	return state, err
}

func checkHostKeyDetailed(ctx context.Context, runner *Runner, cfg *leapmuxv1.SshHostConfig) (leapmuxv1.SshHostKeyState, HostKeyProbe, error) {
	if runner == nil {
		runner = &Runner{}
	}
	resolved, err := runner.ResolveSSHConfig(ctx, cfg)
	if err != nil {
		return leapmuxv1.SshHostKeyState_SSH_HOST_KEY_STATE_UNSPECIFIED, HostKeyProbe{}, err
	}
	return checkHostKeyWithResolved(ctx, runner, cfg, resolved)
}

func checkHostKeyWithResolved(ctx context.Context, runner *Runner, cfg *leapmuxv1.SshHostConfig, resolved map[string]string) (leapmuxv1.SshHostKeyState, HostKeyProbe, error) {
	targetHostname := strings.ToLower(strings.TrimSpace(resolved["hostname"]))
	targetPort := strings.TrimSpace(resolved["port"])
	if targetPort == "" {
		targetPort = "22"
	}
	hostKeyAlias := strings.ToLower(strings.TrimSpace(resolved["hostkeyalias"]))
	if hostKeyAlias == "none" {
		hostKeyAlias = ""
	}
	expectedTargetHost := knownHostsEntryFromResolved(resolved)

	args, err := runner.BuildSSHArgs(cfg, ModeCheckHostKey, "")
	if err != nil {
		return leapmuxv1.SshHostKeyState_SSH_HOST_KEY_STATE_UNSPECIFIED, HostKeyProbe{}, err
	}
	cmd := runner.newSSHCommand(ctx, args...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	runErr := cmd.Run()
	if runErr != nil && ctx.Err() != nil {
		return leapmuxv1.SshHostKeyState_SSH_HOST_KEY_STATE_UNSPECIFIED, HostKeyProbe{KnownHostsEntry: expectedTargetHost}, classifyCommandError(ctx, stderr.String(), runErr, false)
	}
	stderrStr := stderr.String()
	state, checkErr := classifyCheckHostKeyStderr(stderrStr, runErr, targetHostname, targetPort, hostKeyAlias, expectedTargetHost)
	targetSection := sliceTargetHandshakeSection(stderrStr, targetHostname, targetPort)
	keyType, fp := extractServerHostKeyFromStderr(targetSection)
	probe := HostKeyProbe{
		KeyType:         keyType,
		Fingerprint:     fp,
		KnownHostsEntry: expectedTargetHost,
	}
	return state, probe, checkErr
}

func extractServerHostKeyFromStderr(section string) (keyType, fingerprint string) {
	for _, line := range strings.Split(section, "\n") {
		lower := strings.ToLower(line)
		idx := strings.Index(lower, "server host key:")
		if idx < 0 {
			continue
		}
		rest := strings.TrimSpace(line[idx+len("server host key:"):])
		fields := strings.Fields(rest)
		if len(fields) >= 2 && strings.HasPrefix(fields[1], "SHA256:") {
			keyType = fields[0]
			fingerprint = fields[1]
		}
	}
	return keyType, fingerprint
}

func classifyCheckHostKeyStderr(stderr string, runErr error, targetHostname, targetPort, hostKeyAlias, expectedTargetHost string) (leapmuxv1.SshHostKeyState, error) {
	lower := strings.ToLower(stderr)

	// Host-key changed always fails closed immediately.
	if isHostKeyChangedStderr(lower) {
		se := ClassifyStderr(stderr, runErr)
		if se != nil && se.HostKeyKnownHostsEntry == "" {
			se.HostKeyKnownHostsEntry = expectedTargetHost
		}
		return leapmuxv1.SshHostKeyState_SSH_HOST_KEY_STATE_CHANGED, se
	}
	if isHostKeyUnknownStderr(lower) {
		return leapmuxv1.SshHostKeyState_SSH_HOST_KEY_STATE_UNKNOWN, &SshError{
			Code:                   leapmuxv1.SshErrorCode_SSH_ERROR_CODE_HOST_KEY_UNKNOWN,
			Message:                cmp.Or(strings.TrimSpace(stderr), "Remote SSH host key is not trusted"),
			HostKeyKnownHostsEntry: expectedTargetHost,
			Cause:                  runErr,
		}
	}

	// Scope verification to the target handshake section after the target's
	// "debug1: Authenticating to <hostname>:<port> as " line when present so a
	// ProxyJump hop cannot spoof a target host-key match.
	targetSection := sliceTargetHandshakeSection(stderr, targetHostname, targetPort)
	targetLower := strings.ToLower(targetSection)

	// Reject hard transport, KEX, DNS, or forwarding failures before accepting
	// a match, while allowing "connection closed" after target auth rejection
	// (which some servers and jump hosts emit right after refusing "none" auth).
	for _, tok := range sshFatalTransportTokens {
		if tok == "connection closed" {
			continue
		}
		if strings.Contains(targetLower, tok) {
			return leapmuxv1.SshHostKeyState_SSH_HOST_KEY_STATE_UNSPECIFIED, ClassifyStderr(stderr, runErr)
		}
	}

	keyMatched := matchesTargetHostKey(targetLower, expectedTargetHost, targetHostname, targetPort, hostKeyAlias)
	authProgressed := strings.Contains(targetLower, "no more authentication methods to try.") ||
		strings.Contains(targetLower, "permission denied (")
	if keyMatched && authProgressed {
		return leapmuxv1.SshHostKeyState_SSH_HOST_KEY_STATE_TRUSTED, nil
	}

	return leapmuxv1.SshHostKeyState_SSH_HOST_KEY_STATE_UNSPECIFIED, ClassifyStderr(stderr, runErr)
}

func sliceTargetHandshakeSection(stderr, targetHostname, targetPort string) string {
	lines := strings.Split(stderr, "\n")
	needle := fmt.Sprintf("authenticating to %s:%s as ", strings.ToLower(targetHostname), targetPort)
	bracketNeedle := fmt.Sprintf("authenticating to [%s]:%s as ", strings.ToLower(targetHostname), targetPort)
	sawAnyAuth := false
	lastIdx := -1
	for i, line := range lines {
		ll := strings.ToLower(line)
		if strings.Contains(ll, "authenticating to ") {
			sawAnyAuth = true
		}
		if strings.Contains(ll, needle) || strings.Contains(ll, bracketNeedle) {
			lastIdx = i
		}
	}
	if lastIdx >= 0 {
		return strings.Join(lines[lastIdx:], "\n")
	}
	// If OpenSSH logged authentication to another host (such as a ProxyJump hop)
	// and never reached targetHostname:targetPort, do not let the hop's output
	// satisfy the target host-key check.
	if sawAnyAuth {
		return ""
	}
	return stderr
}

func matchesTargetHostKey(targetLower, expectedTargetHost, targetHostname, targetPort, hostKeyAlias string) bool {
	exact := fmt.Sprintf("host '%s' is known and matches", strings.ToLower(expectedTargetHost))
	if strings.Contains(targetLower, exact) {
		return true
	}
	// On non-22 ports without HostKeyAlias, OpenSSH checks without port
	// identifier as a fallback: require "checking without port identifier"
	// immediately preceding "Host '<hostname>' is known and matches".
	if hostKeyAlias == "" && targetPort != "22" && targetHostname != "" {
		portless := fmt.Sprintf("host '%s' is known and matches", strings.ToLower(targetHostname))
		lines := strings.Split(targetLower, "\n")
		sawPortlessCheck := false
		for _, line := range lines {
			if strings.Contains(line, "checking without port identifier") {
				sawPortlessCheck = true
				continue
			}
			if sawPortlessCheck {
				if strings.Contains(line, portless) {
					return true
				}
				if strings.Contains(line, "host '") && strings.Contains(line, "is known and matches") {
					sawPortlessCheck = false
				}
			}
		}
	}
	return false
}

// TrustHostKey safely records a previously unknown SSH host key under a sibling
// file lock, verifying:
//  1. CheckHostKey against real known_hosts does NOT report HOST_KEY_CHANGED
//     (preventing blind overwrite of a rotated/MITM key) and no-ops if already
//     trusted.
//  2. A fresh ProbeHostKey fingerprint equals expectedFingerprint exactly
//     (preventing TOCTOU MITM swaps between probe and confirmation).
//  3. Atomic 0600 write to the resolved UserKnownHostsFile.
func TrustHostKey(ctx context.Context, runner *Runner, cfg *leapmuxv1.SshHostConfig, expectedFingerprint string) error {
	_, _, err := trustHostKeyWithResult(ctx, runner, cfg, expectedFingerprint)
	return err
}

func trustHostKeyWithResult(ctx context.Context, runner *Runner, cfg *leapmuxv1.SshHostConfig, expectedFingerprint string) (HostKeyProbe, bool, error) {
	if runner == nil {
		runner = &Runner{}
	}
	expectedFingerprint = strings.TrimSpace(expectedFingerprint)
	if expectedFingerprint == "" {
		return HostKeyProbe{}, false, errors.New("expected_host_key_fingerprint is required to trust an SSH host key")
	}

	// Resolve SSH config once outside the file lock so we never repeat ssh -G
	// or hold known_hosts.leapmux.lock across network SSH handshakes.
	resolved, err := runner.ResolveSSHConfig(ctx, cfg)
	if err != nil {
		return HostKeyProbe{}, false, err
	}
	khPath, err := resolveKnownHostsPathFromResolved(runner, cfg, resolved)
	if err != nil {
		return HostKeyProbe{}, false, err
	}
	entry := knownHostsEntryFromResolved(resolved)

	// Pre-check against real known_hosts outside the lock: never bypass
	// HOST_KEY_CHANGED and avoid a second network probe when already trusted.
	state, checkedProbe, checkErr := checkHostKeyWithResolved(ctx, runner, cfg, resolved)
	switch state {
	case leapmuxv1.SshHostKeyState_SSH_HOST_KEY_STATE_TRUSTED:
		_ = fillHostKeyProbeDetails(ctx, runner, cfg, &checkedProbe)
		checkedProbe.KnownHostsEntry = entry
		return checkedProbe, false, nil
	case leapmuxv1.SshHostKeyState_SSH_HOST_KEY_STATE_CHANGED:
		_ = fillHostKeyProbeDetails(ctx, runner, cfg, &checkedProbe)
		entry = cmp.Or(knownHostsEntryOf(checkErr), entry)
		checkedProbe.KnownHostsEntry = entry
		return checkedProbe, false, &SshError{
			Code:                   leapmuxv1.SshErrorCode_SSH_ERROR_CODE_HOST_KEY_CHANGED,
			Message:                "Remote SSH host key has changed and does not match your known_hosts file; refusing to overwrite automatically",
			HostKeyType:            checkedProbe.KeyType,
			HostKeyFingerprint:     checkedProbe.Fingerprint,
			HostKeyKnownHostsEntry: entry,
			Cause:                  checkErr,
		}
	case leapmuxv1.SshHostKeyState_SSH_HOST_KEY_STATE_UNKNOWN:
		// Proceed to ProbeHostKey below to capture the full known_hosts line
		// and verify expectedFingerprint.
	case leapmuxv1.SshHostKeyState_SSH_HOST_KEY_STATE_UNSPECIFIED:
		if checkErr != nil {
			return HostKeyProbe{}, false, checkErr
		}
		return HostKeyProbe{}, false, &SshError{
			Code:    leapmuxv1.SshErrorCode_SSH_ERROR_CODE_UNREACHABLE,
			Message: "SSH host-key check completed with unspecified state",
		}
	}

	// Capture the full known_hosts line via ProbeHostKey outside the lock and
	// verify the pinned fingerprint before touching the file lock.
	probe, err := ProbeHostKey(ctx, runner, cfg)
	if err != nil {
		return HostKeyProbe{}, false, err
	}
	entry = cmp.Or(knownHostsEntryOf(checkErr), entry)
	probe.KnownHostsEntry = entry
	if probe.Fingerprint != expectedFingerprint {
		return probe, false, &SshError{
			Code:                   leapmuxv1.SshErrorCode_SSH_ERROR_CODE_HOST_KEY_CHANGED,
			Message:                fmt.Sprintf("SSH host key fingerprint mismatch: expected %s, server presented %s", expectedFingerprint, probe.Fingerprint),
			HostKeyType:            probe.KeyType,
			HostKeyFingerprint:     probe.Fingerprint,
			HostKeyKnownHostsEntry: entry,
		}
	}

	_, _, probePubKey, _, _, parseErr := ssh.ParseKnownHosts([]byte(probe.KnownHostsLine + "\n"))
	if parseErr != nil {
		return HostKeyProbe{}, false, fmt.Errorf("parse probed known_hosts entry: %w", parseErr)
	}

	khDir := filepath.Dir(khPath)
	if _, statErr := os.Stat(khDir); errors.Is(statErr, os.ErrNotExist) {
		if err := atomicfile.MkdirAllPrivate(khDir); err != nil {
			return HostKeyProbe{}, false, fmt.Errorf("create known_hosts directory: %w", err)
		}
	} else if statErr != nil {
		return HostKeyProbe{}, false, fmt.Errorf("stat known_hosts directory: %w", statErr)
	}

	// Acquire the sibling lock ONLY for the local read-verify-append-write
	// critical section (zero network SSH I/O while holding the lock).
	lockPath := khPath + ".leapmux.lock"
	lockFile, err := filelock.Open(lockPath, false)
	if err != nil {
		return HostKeyProbe{}, false, fmt.Errorf("open known_hosts lock %s: %w", lockPath, err)
	}
	defer func() { _ = lockFile.Close() }()

	if err := filelock.Lock(ctx, lockFile); err != nil {
		return HostKeyProbe{}, false, fmt.Errorf("acquire known_hosts lock: %w", err)
	}
	defer func() { _ = filelock.Unlock(lockFile) }()

	existing, readErr := os.ReadFile(khPath)
	if readErr != nil && !errors.Is(readErr, os.ErrNotExist) {
		return HostKeyProbe{}, false, fmt.Errorf("read %s: %w", khPath, readErr)
	}

	// Re-check khPath locally under the lock to catch concurrent writers
	// (either deduplicating an identical entry or refusing a conflicting key).
	switch verifyKnownHostsFileUnderLock(khPath, existing, probe.KnownHostsLine, probePubKey, resolved) {
	case leapmuxv1.SshHostKeyState_SSH_HOST_KEY_STATE_TRUSTED:
		return probe, false, nil
	case leapmuxv1.SshHostKeyState_SSH_HOST_KEY_STATE_CHANGED:
		return probe, false, &SshError{
			Code:                   leapmuxv1.SshErrorCode_SSH_ERROR_CODE_HOST_KEY_CHANGED,
			Message:                "Remote SSH host key has changed and does not match your known_hosts file; refusing to overwrite automatically",
			HostKeyType:            probe.KeyType,
			HostKeyFingerprint:     probe.Fingerprint,
			HostKeyKnownHostsEntry: entry,
		}
	case leapmuxv1.SshHostKeyState_SSH_HOST_KEY_STATE_UNKNOWN,
		leapmuxv1.SshHostKeyState_SSH_HOST_KEY_STATE_UNSPECIFIED:
	}

	var next bytes.Buffer
	if len(existing) > 0 {
		next.Write(existing)
		if existing[len(existing)-1] != '\n' {
			next.WriteByte('\n')
		}
	}
	next.WriteString(probe.KnownHostsLine)
	next.WriteByte('\n')

	if err := atomicfile.WriteFile(khPath, next.Bytes(), 0o600); err != nil {
		return HostKeyProbe{}, false, fmt.Errorf("write %s: %w", khPath, err)
	}
	return probe, true, nil
}

func verifyKnownHostsFileUnderLock(khPath string, existing []byte, probeLine string, probePubKey ssh.PublicKey, resolved map[string]string) leapmuxv1.SshHostKeyState {
	if len(bytes.TrimSpace(existing)) == 0 {
		return leapmuxv1.SshHostKeyState_SSH_HOST_KEY_STATE_UNKNOWN
	}
	targetHostname := strings.ToLower(strings.TrimSpace(resolved["hostname"]))
	targetPort := strings.TrimSpace(resolved["port"])
	if targetPort == "" {
		targetPort = "22"
	}
	hostKeyAlias := strings.ToLower(strings.TrimSpace(resolved["hostkeyalias"]))
	if hostKeyAlias == "none" {
		hostKeyAlias = ""
	}

	var addr string
	if hostKeyAlias != "" {
		addr = net.JoinHostPort(hostKeyAlias, "22")
	} else if targetHostname != "" {
		addr = net.JoinHostPort(targetHostname, targetPort)
	}

	if cb, err := knownhosts.New(khPath); err == nil && addr != "" {
		cbErr := cb(addr, &net.TCPAddr{}, probePubKey)
		if cbErr == nil {
			return leapmuxv1.SshHostKeyState_SSH_HOST_KEY_STATE_TRUSTED
		}
		var revErr *knownhosts.RevokedError
		if errors.As(cbErr, &revErr) {
			return leapmuxv1.SshHostKeyState_SSH_HOST_KEY_STATE_CHANGED
		}
		var keyErr *knownhosts.KeyError
		if errors.As(cbErr, &keyErr) && len(keyErr.Want) > 0 {
			return leapmuxv1.SshHostKeyState_SSH_HOST_KEY_STATE_CHANGED
		}
		return leapmuxv1.SshHostKeyState_SSH_HOST_KEY_STATE_UNKNOWN
	}

	for _, rawLine := range bytes.Split(existing, []byte{'\n'}) {
		if strings.TrimSpace(string(rawLine)) == probeLine {
			return leapmuxv1.SshHostKeyState_SSH_HOST_KEY_STATE_TRUSTED
		}
	}
	return leapmuxv1.SshHostKeyState_SSH_HOST_KEY_STATE_UNKNOWN
}
