package sshworker

import (
	"bytes"
	"cmp"
	"context"
	"crypto/hmac"
	"crypto/sha1" //nolint:gosec // RFC/OpenSSH known_hosts |1| host hashing mandates HMAC-SHA1.
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"slices"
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
	runErr := runOwnedSSHCommand(cmd)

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
	for lineBytes := range bytes.SplitSeq(trimmed, []byte{'\n'}) {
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

// resolveUserKnownHostsCandidates extracts and expands non-empty, non-"none",
// non-null UserKnownHostsFile paths from resolved, skipping ~/.ssh/config tree
// walks when rawUser matches OpenSSH's default two-file value.
func resolveUserKnownHostsCandidates(runner *Runner, cfg *leapmuxv1.SshHostConfig, resolved map[string]string, homeDir string) (paths []string, rawUser string, disabled bool) {
	rawUser = strings.TrimSpace(resolved["userknownhostsfile"])
	if rawUser == "" {
		if homeDir != "" {
			return []string{
				filepath.Join(homeDir, ".ssh", "known_hosts"),
				filepath.Join(homeDir, ".ssh", "known_hosts2"),
			}, "", false
		}
		return nil, "", false
	}
	if strings.EqualFold(rawUser, "none") || isNullKnownHostsPath(rawUser) {
		return nil, rawUser, true
	}

	var candidates []string
	if strings.Contains(rawUser, " ") && !isDefaultKnownHostsPair(rawUser, homeDir) && cfg != nil {
		if disambiguated, ok := disambiguateKnownHostsFromConfig(runner.effectiveConfigPath(), cfg.GetTarget(), rawUser, homeDir); ok {
			candidates = disambiguated
		}
	}
	if len(candidates) == 0 {
		candidates = splitKnownHostsPaths(rawUser)
	}

	seen := make(map[string]struct{}, len(candidates))
	for _, c := range candidates {
		c = strings.TrimSpace(c)
		if c == "" || strings.EqualFold(c, "none") || isNullKnownHostsPath(c) {
			continue
		}
		expanded := pathutil.ExpandHome(c, homeDir)
		if _, dup := seen[expanded]; dup {
			continue
		}
		seen[expanded] = struct{}{}
		paths = append(paths, expanded)
	}
	return paths, rawUser, false
}

// isDefaultKnownHostsPair returns true when rawUser is OpenSSH's default
// two-path UserKnownHostsFile string ("~/.ssh/known_hosts ~/.ssh/known_hosts2"
// or its home-expanded equivalent), avoiding a full ~/.ssh/config Include tree
// walk on the common path.
func isDefaultKnownHostsPair(rawUser, homeDir string) bool {
	if rawUser == "~/.ssh/known_hosts ~/.ssh/known_hosts2" {
		return true
	}
	if homeDir == "" || strings.Contains(homeDir, " ") {
		return false
	}
	p1 := filepath.Join(homeDir, ".ssh", "known_hosts")
	p2 := filepath.Join(homeDir, ".ssh", "known_hosts2")
	if rawUser == p1+" "+p2 {
		return true
	}
	if slash1, slash2 := filepath.ToSlash(p1), filepath.ToSlash(p2); rawUser == slash1+" "+slash2 {
		return true
	}
	return false
}

// ResolveKnownHostsPathsFromResolved returns all non-null, non-"none" user and
// global known_hosts paths that OpenSSH evaluates for cfg, splitting `ssh -G`'s
// space-joined `userknownhostsfile` and `globalknownhostsfile` values and
// expanding `~/`.
func ResolveKnownHostsPathsFromResolved(runner *Runner, cfg *leapmuxv1.SshHostConfig, resolved map[string]string) []string {
	if runner == nil {
		runner = &Runner{}
	}
	homeDir, _ := os.UserHomeDir()
	var out []string
	seen := make(map[string]struct{})
	addPath := func(p string) {
		p = strings.TrimSpace(p)
		if p == "" || strings.EqualFold(p, "none") || isNullKnownHostsPath(p) {
			return
		}
		expanded := pathutil.ExpandHome(p, homeDir)
		if _, dup := seen[expanded]; dup {
			return
		}
		seen[expanded] = struct{}{}
		out = append(out, expanded)
	}

	if envKH := runner.effectiveKnownHostsPath(); envKH != "" {
		addPath(envKH)
	} else {
		userPaths, _, _ := resolveUserKnownHostsCandidates(runner, cfg, resolved, homeDir)
		for _, p := range userPaths {
			addPath(p)
		}
	}

	if rawGlobal := strings.TrimSpace(resolved["globalknownhostsfile"]); rawGlobal != "" &&
		!strings.EqualFold(rawGlobal, "none") &&
		!isNullKnownHostsPath(rawGlobal) {
		for _, c := range splitKnownHostsPaths(rawGlobal) {
			addPath(c)
		}
	}
	return out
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

	nonNull, raw, disabled := resolveUserKnownHostsCandidates(runner, cfg, resolved, homeDir)
	if raw == "" && len(nonNull) == 0 {
		return "", errors.New("cannot resolve user home directory for ~/.ssh/known_hosts")
	}
	if disabled {
		return "", fmt.Errorf("SSH UserKnownHostsFile is disabled (%s); configure a writable known_hosts file or set %s", raw, EnvSSHKnownHosts)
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

// ScanKnownHostsFingerprints scans all resolved OpenSSH known_hosts files for
// trusted, non-revoked host-key SHA-256 fingerprints matching (hostToken, port).
// For resolved `ssh -G` hops that may set HostKeyAlias on a non-22 port, pass
// KnownHostsEntryFromResolved to ScanKnownHostsFingerprintsForTarget instead.
func ScanKnownHostsFingerprints(paths []string, hostToken string, port int) []string {
	cleanHost := strings.ToLower(strings.TrimSuffix(strings.TrimPrefix(strings.TrimSpace(hostToken), "["), "]"))
	if cleanHost == "" || len(paths) == 0 {
		return nil
	}
	target := cleanHost
	if port > 0 && port != 22 {
		target = fmt.Sprintf("[%s]:%d", cleanHost, port)
	}
	return ScanKnownHostsFingerprintsForTarget(paths, target)
}

// ScanKnownHostsFingerprintsForTarget scans all resolved OpenSSH known_hosts
// files for trusted, non-revoked host-key SHA-256 fingerprints matching an
// already-formatted OpenSSH known_hosts target token (such as "example.com",
// "[example.com]:2222", or a portless HostKeyAlias from
// KnownHostsEntryFromResolved).
func ScanKnownHostsFingerprintsForTarget(paths []string, knownHostsTarget string) []string {
	target := strings.ToLower(strings.TrimSpace(knownHostsTarget))
	if target == "" || len(paths) == 0 {
		return nil
	}
	res := ScanKnownHostsFingerprintsForTargets(paths, []string{target})
	return res[target]
}

// ScanKnownHostsFingerprintsForTargets reads each unique known_hosts file once
// and returns sorted, deduplicated non-revoked SHA-256 fingerprints keyed by
// lowercased target token. It skips missing files, advances past malformed
// lines, ignores @cert-authority lines, excludes @revoked keys globally across
// the scanned files, and matches plaintext, wildcard, negated, and salted |1|
// hashed patterns directly without invoking random-salt knownhosts.HashHostname.
func ScanKnownHostsFingerprintsForTargets(paths []string, targets []string) map[string][]string {
	if len(paths) == 0 || len(targets) == 0 {
		return nil
	}
	normTargets := make([]string, 0, len(targets))
	seenTarget := make(map[string]struct{}, len(targets))
	for _, t := range targets {
		norm := strings.ToLower(strings.TrimSpace(t))
		if norm == "" {
			continue
		}
		if _, dup := seenTarget[norm]; dup {
			continue
		}
		seenTarget[norm] = struct{}{}
		normTargets = append(normTargets, norm)
	}
	if len(normTargets) == 0 {
		return nil
	}

	revokedBlobs := make(map[string]struct{})
	candidatesByTarget := make(map[string][]ssh.PublicKey, len(normTargets))
	seenPath := make(map[string]struct{}, len(paths))

	for _, p := range paths {
		if _, dup := seenPath[p]; dup {
			continue
		}
		seenPath[p] = struct{}{}
		raw, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		rest := raw
		for len(rest) > 0 {
			marker, hosts, pubKey, _, nextRest, parseErr := ssh.ParseKnownHosts(rest)
			if parseErr != nil {
				nl := bytes.IndexByte(rest, '\n')
				if nl < 0 {
					break
				}
				rest = rest[nl+1:]
				continue
			}
			rest = nextRest
			if pubKey == nil {
				continue
			}
			switch strings.ToLower(strings.TrimSpace(marker)) {
			case "cert-authority":
				continue
			case "revoked":
				revokedBlobs[string(pubKey.Marshal())] = struct{}{}
			case "":
				for _, target := range normTargets {
					if knownHostsLineMatches(hosts, target) {
						candidatesByTarget[target] = append(candidatesByTarget[target], pubKey)
					}
				}
			}
		}
	}

	out := make(map[string][]string, len(normTargets))
	for _, target := range normTargets {
		cands := candidatesByTarget[target]
		if len(cands) == 0 {
			continue
		}
		seenFP := make(map[string]struct{}, len(cands))
		var fps []string
		for _, pub := range cands {
			if _, revoked := revokedBlobs[string(pub.Marshal())]; revoked {
				continue
			}
			fp := ssh.FingerprintSHA256(pub)
			if _, dup := seenFP[fp]; dup {
				continue
			}
			seenFP[fp] = struct{}{}
			fps = append(fps, fp)
		}
		slices.Sort(fps)
		if len(fps) > 0 {
			out[target] = fps
		}
	}
	return out
}

func knownHostsLineMatches(patterns []string, target string) bool {
	matched := false
	for _, pat := range patterns {
		pat = strings.TrimSpace(pat)
		if pat == "" {
			continue
		}
		if strings.HasPrefix(pat, "!") {
			if matchKnownHostsHostPattern(pat[1:], target) {
				return false
			}
			continue
		}
		if matchKnownHostsHostPattern(pat, target) {
			matched = true
		}
	}
	return matched
}

func matchKnownHostsHostPattern(pattern, target string) bool {
	if strings.HasPrefix(pattern, "|1|") {
		rest := pattern[3:]
		saltB64, hashB64, ok := strings.Cut(rest, "|")
		if !ok || saltB64 == "" || hashB64 == "" {
			return false
		}
		salt, err1 := base64.StdEncoding.DecodeString(saltB64)
		expected, err2 := base64.StdEncoding.DecodeString(hashB64)
		if err1 != nil || err2 != nil || len(salt) == 0 || len(expected) == 0 {
			return false
		}
		mac := hmac.New(sha1.New, salt)
		_, _ = mac.Write([]byte(target))
		actual := mac.Sum(nil)
		return len(actual) == len(expected) && subtle.ConstantTimeCompare(actual, expected) == 1
	}
	return sshWildcardMatch(strings.ToLower(pattern), target)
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

// KnownHostsEntryFromResolved computes the OpenSSH known_hosts host token from
// `ssh -G` output: HostKeyAlias when set, else "[hostname]:port" for non-22
// ports, else "hostname".
func KnownHostsEntryFromResolved(resolved map[string]string) string {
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
	return KnownHostsEntryFromResolved(resolved)
}

func knownHostsEntryOf(err error) string {
	if se, ok := errors.AsType[*SshError](err); ok {
		return se.HostKeyKnownHostsEntry
	}
	return ""
}

// HostKeyCheckingPolicy classifies OpenSSH's resolved StrictHostKeyChecking setting.
type HostKeyCheckingPolicy uint8

const (
	// HostKeyCheckingStrict requires an existing matching entry in known_hosts.
	HostKeyCheckingStrict HostKeyCheckingPolicy = iota
	// HostKeyCheckingAcceptNew records unknown keys while failing closed on key changes.
	HostKeyCheckingAcceptNew
	// HostKeyCheckingDisabled disables OpenSSH host-key enforcement (no / off / false).
	HostKeyCheckingDisabled
)

// ResolveHostKeyCheckingPolicy parses `ssh -G`'s `stricthostkeychecking` value.
// OpenSSH 9+ prints "false"/"true" while older builds print "no"/"yes";
// "off" is an OpenSSH synonym for "no". Unset, "ask", "yes", and "true" stay
// strict under BatchMode=yes.
func ResolveHostKeyCheckingPolicy(resolved map[string]string) HostKeyCheckingPolicy {
	switch strings.ToLower(strings.TrimSpace(resolved["stricthostkeychecking"])) {
	case "no", "off", "false":
		return HostKeyCheckingDisabled
	case "accept-new":
		return HostKeyCheckingAcceptNew
	default:
		return HostKeyCheckingStrict
	}
}

func buildCheckHostKeyArgs(runner *Runner, cfg *leapmuxv1.SshHostConfig, forceStrict bool) ([]string, error) {
	args, err := runner.BuildSSHArgs(cfg, ModeCheckHostKey, "")
	if err != nil {
		return nil, err
	}
	if !forceStrict {
		return args, nil
	}
	// Insert -o StrictHostKeyChecking=yes right after -v (OpenSSH evaluates
	// all CLI -o flags ahead of -F config files) so explicit fingerprint-pinned
	// TrustHostKey checks known_hosts strictly before writing.
	out := make([]string, 0, len(args)+2)
	if len(args) > 0 && args[0] == "-v" {
		out = append(out, args[0], "-o", "StrictHostKeyChecking=yes")
		out = append(out, args[1:]...)
		return out, nil
	}
	out = append(out, "-o", "StrictHostKeyChecking=yes")
	out = append(out, args...)
	return out, nil
}

// CheckHostKey verifies the remote host key against the user's OpenSSH config
// and known_hosts files using `ssh -v -o BatchMode=yes`.
//
// Honors StrictHostKeyChecking from local SSH config:
//   - unset / ask / yes: requires an existing known_hosts match inside the
//     target handshake section (returns UNKNOWN or CHANGED otherwise).
//   - accept-new: allows OpenSSH to accept and record an unknown host key
//     while still failing closed with CHANGED if an existing key rotated.
//   - no / off: accepts the target handshake once target authentication
//     progresses, without weakening strict ProxyJump hops.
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
	return checkHostKeyWithPolicy(ctx, runner, cfg, resolved, false)
}

func checkHostKeyWithPolicy(ctx context.Context, runner *Runner, cfg *leapmuxv1.SshHostConfig, resolved map[string]string, forceStrict bool) (leapmuxv1.SshHostKeyState, HostKeyProbe, error) {
	targetHostname := strings.ToLower(strings.TrimSpace(resolved["hostname"]))
	targetPort := strings.TrimSpace(resolved["port"])
	if targetPort == "" {
		targetPort = "22"
	}
	hostKeyAlias := strings.ToLower(strings.TrimSpace(resolved["hostkeyalias"]))
	if hostKeyAlias == "none" {
		hostKeyAlias = ""
	}
	expectedTargetHost := KnownHostsEntryFromResolved(resolved)
	policy := ResolveHostKeyCheckingPolicy(resolved)
	if forceStrict {
		policy = HostKeyCheckingStrict
	}

	args, err := buildCheckHostKeyArgs(runner, cfg, forceStrict)
	if err != nil {
		return leapmuxv1.SshHostKeyState_SSH_HOST_KEY_STATE_UNSPECIFIED, HostKeyProbe{}, err
	}
	cmd := runner.newSSHCommand(ctx, args...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	runErr := runOwnedSSHCommand(cmd)
	if runErr != nil && ctx.Err() != nil {
		return leapmuxv1.SshHostKeyState_SSH_HOST_KEY_STATE_UNSPECIFIED, HostKeyProbe{KnownHostsEntry: expectedTargetHost}, classifyCommandError(ctx, stderr.String(), runErr, false)
	}
	stderrStr := stderr.String()
	state, checkErr := classifyCheckHostKeyStderr(stderrStr, runErr, targetHostname, targetPort, hostKeyAlias, expectedTargetHost, policy)
	targetSection, _ := sliceTargetHandshakeSection(stderrStr, targetHostname, targetPort)
	keyType, fp := extractServerHostKeyFromStderr(targetSection)
	probe := HostKeyProbe{
		KeyType:         keyType,
		Fingerprint:     fp,
		KnownHostsEntry: expectedTargetHost,
	}
	return state, probe, checkErr
}

func extractServerHostKeyFromStderr(section string) (keyType, fingerprint string) {
	for line := range strings.SplitSeq(section, "\n") {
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

func classifyCheckHostKeyStderr(stderr string, runErr error, targetHostname, targetPort, hostKeyAlias, expectedTargetHost string, policy HostKeyCheckingPolicy) (leapmuxv1.SshHostKeyState, error) {
	lower := strings.ToLower(stderr)

	// Scope verification to the target handshake section after the target's
	// "debug1: Authenticating to <hostname>:<port> as " line when present so a
	// ProxyJump hop cannot spoof a target host-key match or bypass its own
	// strict checking.
	targetSection, matchedTargetAuth := sliceTargetHandshakeSection(stderr, targetHostname, targetPort)
	targetLower := strings.ToLower(targetSection)

	hasFatalTransport := false
	for _, tok := range sshFatalTransportTokens {
		if tok == "connection closed" {
			continue
		}
		if strings.Contains(targetLower, tok) {
			hasFatalTransport = true
			break
		}
	}
	authProgressed := strings.Contains(targetLower, "no more authentication methods to try.") ||
		strings.Contains(targetLower, "permission denied (")

	// When the user's local SSH config explicitly disables host-key checking
	// (StrictHostKeyChecking no/off), treat the target as trusted once OpenSSH
	// logged "Authenticating to <targetHostname>:<targetPort> as " and reached
	// target authentication with zero transport errors. Requiring
	// matchedTargetAuth prevents a failing ProxyJump or ProxyCommand hop from
	// satisfying this branch before OpenSSH reaches the target.
	if policy == HostKeyCheckingDisabled && matchedTargetAuth && !hasFatalTransport && authProgressed {
		return leapmuxv1.SshHostKeyState_SSH_HOST_KEY_STATE_TRUSTED, nil
	}

	// Host-key changed always fails closed for strict and accept-new policies.
	// Under no or off, OpenSSH only warns about a changed key and continues, so
	// the warning alone reports no changed key here.
	if isHostKeyChangeRefusedStderr(lower) {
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

	// Reject hard transport, KEX, DNS, or forwarding failures before accepting
	// a match, while allowing "connection closed" after target auth rejection
	// (which some servers and jump hosts emit right after refusing "none" auth).
	if hasFatalTransport {
		return leapmuxv1.SshHostKeyState_SSH_HOST_KEY_STATE_UNSPECIFIED, ClassifyStderr(stderr, runErr)
	}

	keyMatched := matchesTargetHostKey(targetLower, expectedTargetHost, targetHostname, targetPort, hostKeyAlias)
	if !keyMatched && policy == HostKeyCheckingAcceptNew {
		keyMatched = matchesTargetPermanentlyAdded(targetLower, expectedTargetHost, targetHostname)
	}
	if keyMatched && authProgressed {
		return leapmuxv1.SshHostKeyState_SSH_HOST_KEY_STATE_TRUSTED, nil
	}

	return leapmuxv1.SshHostKeyState_SSH_HOST_KEY_STATE_UNSPECIFIED, ClassifyStderr(stderr, runErr)
}

func matchesTargetPermanentlyAdded(targetLower, expectedTargetHost, targetHostname string) bool {
	if expectedTargetHost != "" && strings.Contains(targetLower, fmt.Sprintf("permanently added '%s'", strings.ToLower(expectedTargetHost))) {
		return true
	}
	if targetHostname != "" && strings.Contains(targetLower, fmt.Sprintf("permanently added '%s'", strings.ToLower(targetHostname))) {
		return true
	}
	return false
}

func sliceTargetHandshakeSection(stderr, targetHostname, targetPort string) (string, bool) {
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
		return strings.Join(lines[lastIdx:], "\n"), true
	}
	// If OpenSSH logged authentication to another host (such as a ProxyJump hop)
	// and never reached targetHostname:targetPort, do not let the hop's output
	// satisfy the target host-key check.
	if sawAnyAuth {
		return "", false
	}
	return stderr, false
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
	entry := KnownHostsEntryFromResolved(resolved)
	policy := ResolveHostKeyCheckingPolicy(resolved)

	// Pre-check against real known_hosts outside the lock: never bypass
	// HOST_KEY_CHANGED, avoid a second network probe when already trusted (or
	// when StrictHostKeyChecking no/off disables verification), and keep
	// accept-new strict here so mismatched expectedFingerprint never writes.
	state, checkedProbe, checkErr := checkHostKeyWithPolicy(ctx, runner, cfg, resolved, policy != HostKeyCheckingDisabled)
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
		// Proceed to resolve a writable known_hosts path, probe the full line,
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

	khPath, err := resolveKnownHostsPathFromResolved(runner, cfg, resolved)
	if err != nil {
		return HostKeyProbe{}, false, err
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
		if _, ok := errors.AsType[*knownhosts.RevokedError](cbErr); ok {
			return leapmuxv1.SshHostKeyState_SSH_HOST_KEY_STATE_CHANGED
		}
		var keyErr *knownhosts.KeyError
		if errors.As(cbErr, &keyErr) && len(keyErr.Want) > 0 {
			return leapmuxv1.SshHostKeyState_SSH_HOST_KEY_STATE_CHANGED
		}
		return leapmuxv1.SshHostKeyState_SSH_HOST_KEY_STATE_UNKNOWN
	}

	for rawLine := range bytes.SplitSeq(existing, []byte{'\n'}) {
		if strings.TrimSpace(string(rawLine)) == probeLine {
			return leapmuxv1.SshHostKeyState_SSH_HOST_KEY_STATE_TRUSTED
		}
	}
	return leapmuxv1.SshHostKeyState_SSH_HOST_KEY_STATE_UNKNOWN
}
