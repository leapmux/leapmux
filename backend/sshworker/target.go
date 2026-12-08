// Package sshworker implements LeapMux's shared SSH-hosted Worker engine:
// target parsing, config validation, ~/.ssh/config discovery, OpenSSH execution,
// TOFU host-key pinning, zero-preinstall binary provisioning, remote bridge,
// Hub bridge proxy filtering, and connection supervision.
package sshworker

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/util/accountpaths"
	"github.com/leapmux/leapmux/util/pathutil"
	"google.golang.org/protobuf/proto"
)

// DefaultRemoteDataDir is the default remote directory storing SSH Worker
// state and cached binaries. It sits in the default data root of the remote
// account: the remote shell expands ~, and the local environment cannot tell
// the remote XDG_DATA_HOME.
const DefaultRemoteDataDir = accountpaths.DefaultDataRoot + "/ssh-worker"

// EnvSSHConfig overrides ~/.ssh/config for SSH discovery and connections.
const EnvSSHConfig = contracts.EnvSshConfig

// EnvSSHKnownHosts overrides OpenSSH UserKnownHostsFile for isolation.
const EnvSSHKnownHosts = "LEAPMUX_SSH_KNOWN_HOSTS"

// EnvSSHWorkerBinary specifies an explicit local binary override uploaded to
// the remote host before cached/PATH lookup.
const EnvSSHWorkerBinary = "LEAPMUX_SSH_WORKER_BINARY"

// SshError is a structured SSH error carrying an actionable SshErrorCode and
// optional host-key details.
type SshError struct {
	Code                   leapmuxv1.SshErrorCode
	Message                string
	HostKeyType            string
	HostKeyFingerprint     string
	HostKeyKnownHostsEntry string
	Cause                  error
}

func (e *SshError) Error() string {
	if e == nil {
		return ""
	}
	if e.Message != "" {
		return e.Message
	}
	if e.Cause != nil {
		return e.Cause.Error()
	}
	return e.Code.String()
}

func (e *SshError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Cause
}

// ErrorCodeOf extracts the SshErrorCode from err, or UNSPECIFIED if absent.
func ErrorCodeOf(err error) leapmuxv1.SshErrorCode {
	var se *SshError
	if errors.As(err, &se) {
		return se.Code
	}
	return leapmuxv1.SshErrorCode_SSH_ERROR_CODE_UNSPECIFIED
}

// ParsedTarget holds the decomposed components of an OpenSSH target string.
type ParsedTarget struct {
	Raw       string
	Host      string
	User      string
	Port      int32
	Canonical string
}

// ParseTarget parses an OpenSSH target in any of these forms:
//   - config alias ("devbox")
//   - "user@host"
//   - "host:2222" or "user@host:2222"
//   - "[ipv6]" or "[ipv6]:2222" or "user@[ipv6]:2222"
//   - "ssh://[user@]host[:port]"
func ParseTarget(raw string) (ParsedTarget, error) {
	if raw == "" {
		return ParsedTarget{}, errors.New("ssh target must not be empty")
	}
	if containsWhitespaceOrControl(raw) {
		return ParsedTarget{}, fmt.Errorf("ssh target %q must not contain whitespace or control characters", raw)
	}

	work := raw
	isURI := false
	if strings.HasPrefix(strings.ToLower(work), "ssh://") {
		isURI = true
		work = work[len("ssh://"):]
		if work == "" {
			return ParsedTarget{}, fmt.Errorf("ssh target %q is missing a hostname", raw)
		}
		if strings.ContainsAny(work, "/?#") {
			return ParsedTarget{}, fmt.Errorf("ssh URI target %q must not contain a path, query, or fragment", raw)
		}
	} else if strings.Contains(work, "://") {
		return ParsedTarget{}, fmt.Errorf("unsupported URI scheme in ssh target %q", raw)
	}

	var user string
	if at := strings.LastIndexByte(work, '@'); at >= 0 {
		user = work[:at]
		work = work[at+1:]
		if user == "" {
			return ParsedTarget{}, fmt.Errorf("ssh target %q has an empty username before '@'", raw)
		}
		if err := validateUser(user); err != nil {
			return ParsedTarget{}, fmt.Errorf("ssh target %q: %w", raw, err)
		}
		if strings.Contains(user, "@") {
			return ParsedTarget{}, fmt.Errorf("ssh target %q has multiple '@' separators", raw)
		}
	}

	if work == "" {
		return ParsedTarget{}, fmt.Errorf("ssh target %q is missing a hostname", raw)
	}

	var (
		host string
		port int32
	)
	if strings.HasPrefix(work, "[") {
		closeIdx := strings.IndexByte(work, ']')
		if closeIdx <= 1 {
			return ParsedTarget{}, fmt.Errorf("ssh target %q has malformed IPv6 brackets", raw)
		}
		host = work[1:closeIdx]
		if ip := net.ParseIP(host); ip == nil {
			return ParsedTarget{}, fmt.Errorf("ssh target %q has invalid bracketed IP literal %q", raw, host)
		}
		rest := work[closeIdx+1:]
		if rest != "" {
			if !strings.HasPrefix(rest, ":") {
				return ParsedTarget{}, fmt.Errorf("ssh target %q has unexpected trailing text %q", raw, rest)
			}
			p, err := parsePort(rest[1:])
			if err != nil {
				return ParsedTarget{}, fmt.Errorf("ssh target %q: %w", raw, err)
			}
			port = p
		}
	} else {
		colonCount := strings.Count(work, ":")
		switch colonCount {
		case 0:
			host = work
		case 1:
			h, portStr, _ := strings.Cut(work, ":")
			p, err := parsePort(portStr)
			if err != nil {
				return ParsedTarget{}, fmt.Errorf("ssh target %q: %w", raw, err)
			}
			host = h
			port = p
		default:
			// Unbracketed IPv6 literal without port.
			if ip := net.ParseIP(work); ip == nil {
				return ParsedTarget{}, fmt.Errorf("ssh target %q has invalid host or port", raw)
			}
			if isURI {
				return ParsedTarget{}, fmt.Errorf("ssh URI target %q must bracket IPv6 addresses", raw)
			}
			host = work
		}
	}

	if err := validateHost(host); err != nil {
		return ParsedTarget{}, fmt.Errorf("ssh target %q: %w", raw, err)
	}

	return ParsedTarget{
		Raw:       raw,
		Host:      host,
		User:      user,
		Port:      port,
		Canonical: formatCanonicalTarget(user, host, port),
	}, nil
}

func formatCanonicalTarget(user, host string, port int32) string {
	var b strings.Builder
	if user != "" {
		b.WriteString(user)
		b.WriteByte('@')
	}
	lowerHost := strings.ToLower(host)
	if strings.Contains(lowerHost, ":") {
		b.WriteByte('[')
		b.WriteString(lowerHost)
		b.WriteByte(']')
	} else {
		b.WriteString(lowerHost)
	}
	if port > 0 {
		b.WriteByte(':')
		b.WriteString(strconv.Itoa(int(port)))
	}
	return b.String()
}

// CanonicalTarget computes the canonical target key for a validated SshHostConfig,
// incorporating explicit User and Port overrides.
func CanonicalTarget(cfg *leapmuxv1.SshHostConfig) (string, error) {
	parsed, err := ParseTarget(cfg.GetTarget())
	if err != nil {
		return "", err
	}
	user := parsed.User
	if cfg.GetUser() != "" {
		user = cfg.GetUser()
	}
	port := parsed.Port
	if cfg.GetPort() > 0 {
		port = cfg.GetPort()
	}
	return formatCanonicalTarget(user, parsed.Host, port), nil
}

// HubKey returns the collision-free 16-hex-char identifier isolating remote
// Worker state and bridge sockets per Hub owner and SSH host record.
func HubKey(ownerUserID, sshHostID string) string {
	h := sha256.New()
	h.Write([]byte("leapmux-ssh-hub-v1\x00"))
	h.Write([]byte(ownerUserID))
	h.Write([]byte{0})
	h.Write([]byte(sshHostID))
	return hex.EncodeToString(h.Sum(nil)[:8])
}

// allowedExtraSSHOptionKeys is the strict closed allowlist of OpenSSH -o keys
// permitted in SshHostConfig.extra_ssh_options (lowercase canonical keys).
var allowedExtraSSHOptionKeys = map[string]struct{}{
	"connecttimeout":            {},
	"serveraliveinterval":       {},
	"serveralivecountmax":       {},
	"compression":               {},
	"ipqos":                     {},
	"addressfamily":             {},
	"identitiesonly":            {},
	"preferredauthentications":  {},
	"pubkeyacceptedalgorithms":  {},
	"hostkeyalgorithms":         {},
	"ciphers":                   {},
	"macs":                      {},
	"kexalgorithms":             {},
	"gssapiauthentication":      {},
	"gssapidelegatecredentials": {},
}

// ValidateConfig validates every field of SshHostConfig against OpenSSH option
// injection, path traversal, and invalid port/enum inputs.
func ValidateConfig(cfg *leapmuxv1.SshHostConfig) error {
	if cfg == nil {
		return errors.New("ssh host config is required")
	}
	if _, err := ParseTarget(cfg.GetTarget()); err != nil {
		return err
	}
	if port := cfg.GetPort(); port < 0 || port > 65535 {
		return fmt.Errorf("ssh port %d must be between 0 and 65535", port)
	}
	switch cfg.GetBinarySource() {
	case leapmuxv1.SshBinarySource_SSH_BINARY_SOURCE_UNSPECIFIED,
		leapmuxv1.SshBinarySource_SSH_BINARY_SOURCE_AUTO,
		leapmuxv1.SshBinarySource_SSH_BINARY_SOURCE_UPLOAD,
		leapmuxv1.SshBinarySource_SSH_BINARY_SOURCE_DOWNLOAD,
		leapmuxv1.SshBinarySource_SSH_BINARY_SOURCE_EXISTING:
	default:
		return fmt.Errorf("invalid ssh binary_source %d", cfg.GetBinarySource())
	}
	switch cfg.GetTransportMode() {
	case leapmuxv1.SshTransportMode_SSH_TRANSPORT_MODE_UNSPECIFIED,
		leapmuxv1.SshTransportMode_SSH_TRANSPORT_MODE_AUTO,
		leapmuxv1.SshTransportMode_SSH_TRANSPORT_MODE_BRIDGE,
		leapmuxv1.SshTransportMode_SSH_TRANSPORT_MODE_DIRECT:
	default:
		return fmt.Errorf("invalid ssh transport_mode %d", cfg.GetTransportMode())
	}
	if user := cfg.GetUser(); user != "" {
		if err := validateUser(user); err != nil {
			return err
		}
	}
	if pj := cfg.GetProxyJump(); pj != "" {
		if err := validateProxyJump(pj); err != nil {
			return err
		}
	}
	if idFile := cfg.GetIdentityFile(); idFile != "" {
		if err := validateIdentityFileSyntax(idFile); err != nil {
			return err
		}
	}
	if dir := cfg.GetRemoteDataDir(); dir != "" {
		if err := validateRemoteDataDir(dir); err != nil {
			return err
		}
	}
	for _, opt := range cfg.GetExtraSshOptions() {
		if err := validateExtraSSHOption(opt); err != nil {
			return err
		}
	}
	return nil
}

// NormalizeAndValidateConfig trims string fields, defaults unspecified
// BinarySource and TransportMode enums to AUTO, validates the config, and
// returns the normalized copy alongside its canonical target key.
func NormalizeAndValidateConfig(in *leapmuxv1.SshHostConfig) (*leapmuxv1.SshHostConfig, string, error) {
	if in == nil {
		return nil, "", errors.New("ssh host config is required")
	}
	cfg := &leapmuxv1.SshHostConfig{
		Target:             strings.TrimSpace(in.GetTarget()),
		DisplayName:        strings.TrimSpace(in.GetDisplayName()),
		User:               strings.TrimSpace(in.GetUser()),
		Port:               in.GetPort(),
		IdentityFile:       strings.TrimSpace(in.GetIdentityFile()),
		ProxyJump:          strings.TrimSpace(in.GetProxyJump()),
		RemoteDataDir:      strings.TrimSpace(in.GetRemoteDataDir()),
		BinarySource:       in.GetBinarySource(),
		TransportMode:      in.GetTransportMode(),
		AutoConnect:        in.GetAutoConnect(),
		ForwardAgent:       in.GetForwardAgent(),
		ExtraSshOptions:    slices.Clone(in.GetExtraSshOptions()),
		NonInteractiveOnly: in.GetNonInteractiveOnly(),
	}
	if cfg.BinarySource == leapmuxv1.SshBinarySource_SSH_BINARY_SOURCE_UNSPECIFIED {
		cfg.BinarySource = leapmuxv1.SshBinarySource_SSH_BINARY_SOURCE_AUTO
	}
	if cfg.TransportMode == leapmuxv1.SshTransportMode_SSH_TRANSPORT_MODE_UNSPECIFIED {
		cfg.TransportMode = leapmuxv1.SshTransportMode_SSH_TRANSPORT_MODE_AUTO
	}
	if err := ValidateConfig(cfg); err != nil {
		return nil, "", err
	}
	canonical, err := CanonicalTarget(cfg)
	if err != nil {
		return nil, "", err
	}
	return cfg, canonical, nil
}

// connectionOnlyConfig returns a cloned SshHostConfig with metadata-only
// fields (DisplayName and AutoConnect) cleared so ConnectionFieldsChanged
// and ParkedTestConfigHash share one canonical definition.
func connectionOnlyConfig(cfg *leapmuxv1.SshHostConfig) *leapmuxv1.SshHostConfig {
	if cfg == nil {
		return &leapmuxv1.SshHostConfig{}
	}
	cp := proto.CloneOf(cfg)
	cp.DisplayName = ""
	cp.AutoConnect = false
	return cp
}

// ConnectionFieldsChanged reports whether any field that affects an active SSH
// connection or remote Worker bootstrap differs between prev and next
// (ignoring display-only metadata such as DisplayName and AutoConnect).
func ConnectionFieldsChanged(prev, next *leapmuxv1.SshHostConfig) bool {
	return !proto.Equal(connectionOnlyConfig(prev), connectionOnlyConfig(next))
}

// ValidateTrustHostKey enforces that trust_host_key=true always supplies a
// non-empty expected_host_key_fingerprint.
func ValidateTrustHostKey(trustHostKey bool, expectedFingerprint string) error {
	if trustHostKey && strings.TrimSpace(expectedFingerprint) == "" {
		return errors.New("expected_host_key_fingerprint is required when trust_host_key is true")
	}
	return nil
}

// ValidateConfinedIdentityFile validates that an identity_file path stays
// inside the OS user's ~/.ssh directory with no ".." traversal or symlink
// escape (including nested absent paths and dangling symlinks).
func ValidateConfinedIdentityFile(path string) error {
	if path == "" {
		return nil
	}
	if err := validateIdentityFileSyntax(path); err != nil {
		return err
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return errors.New("cannot resolve user home directory for identity_file validation")
	}
	sshDir := pathutil.CanonicalizeAbsent(filepath.Join(home, ".ssh"))

	expanded := pathutil.ExpandHome(path, home)
	if !filepath.IsAbs(expanded) {
		return fmt.Errorf("identity_file %q must be an absolute path or start with '~/' inside ~/.ssh", path)
	}

	// Reject any literal ".." segment before cleaning.
	for _, seg := range strings.FieldsFunc(path, func(r rune) bool { return r == '/' || r == '\\' }) {
		if seg == ".." {
			return fmt.Errorf("identity_file %q must not contain '..' path segments", path)
		}
	}

	resolved, err := resolvePathFollowingDanglingSymlinks(expanded)
	if err != nil {
		return fmt.Errorf("validate identity_file %q: %w", path, err)
	}

	if !pathutil.HasPathPrefix(resolved, sshDir) || pathutil.SamePath(resolved, sshDir) {
		return fmt.Errorf("identity_file %q must reside inside %s", path, sshDir)
	}
	return nil
}

func resolvePathFollowingDanglingSymlinks(p string) (string, error) {
	cur := filepath.Clean(p)
	var tail []string
	for range 40 {
		if resolved, err := filepath.EvalSymlinks(cur); err == nil {
			parts := append([]string{resolved}, tail...)
			return filepath.Clean(filepath.Join(parts...)), nil
		} else if !errors.Is(err, os.ErrNotExist) {
			return "", err
		}
		if fi, lErr := os.Lstat(cur); lErr == nil && fi.Mode()&os.ModeSymlink != 0 {
			linkTarget, rErr := os.Readlink(cur)
			if rErr != nil {
				return "", rErr
			}
			if !filepath.IsAbs(linkTarget) {
				linkTarget = filepath.Join(filepath.Dir(cur), linkTarget)
			}
			parts := append([]string{linkTarget}, tail...)
			cur = filepath.Clean(filepath.Join(parts...))
			tail = nil
			continue
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			parts := append([]string{cur}, tail...)
			return filepath.Clean(filepath.Join(parts...)), nil
		}
		tail = append([]string{filepath.Base(cur)}, tail...)
		cur = parent
	}
	return "", errors.New("too many symbolic links while validating identity_file")
}

func parsePort(s string) (int32, error) {
	if s == "" {
		return 0, errors.New("port must not be empty")
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return 0, fmt.Errorf("invalid port %q", s)
		}
	}
	p, err := strconv.Atoi(s)
	if err != nil || p < 1 || p > 65535 {
		return 0, fmt.Errorf("port %q must be between 1 and 65535", s)
	}
	return int32(p), nil
}

func validateHost(host string) error {
	if host == "" {
		return errors.New("hostname must not be empty")
	}
	if strings.HasPrefix(host, "-") {
		return fmt.Errorf("hostname %q must not start with '-'", host)
	}
	if containsWhitespaceOrControl(host) {
		return fmt.Errorf("hostname %q must not contain whitespace or control characters", host)
	}
	if strings.ContainsAny(host, "%/?#@\"'") {
		return fmt.Errorf("hostname %q contains disallowed characters", host)
	}
	return nil
}

func validateUser(user string) error {
	if strings.HasPrefix(user, "-") {
		return fmt.Errorf("ssh user %q must not start with '-'", user)
	}
	if containsWhitespaceOrControl(user) {
		return fmt.Errorf("ssh user %q must not contain whitespace or control characters", user)
	}
	if strings.ContainsAny(user, "%@\"'") {
		return fmt.Errorf("ssh user %q contains disallowed characters", user)
	}
	return nil
}

func validateProxyJump(pj string) error {
	if containsWhitespaceOrControl(pj) {
		return fmt.Errorf("proxy_jump %q must not contain whitespace or control characters", pj)
	}
	if strings.Contains(pj, "%") {
		return fmt.Errorf("proxy_jump %q must not contain '%%'", pj)
	}
	hops := strings.Split(pj, ",")
	for _, hop := range hops {
		if hop == "" {
			return fmt.Errorf("proxy_jump %q contains an empty hop", pj)
		}
		if strings.HasPrefix(hop, "-") {
			return fmt.Errorf("proxy_jump hop %q must not start with '-'", hop)
		}
		if _, err := ParseTarget(hop); err != nil {
			return fmt.Errorf("invalid proxy_jump hop %q: %w", hop, err)
		}
	}
	return nil
}

func validateIdentityFileSyntax(path string) error {
	if strings.HasPrefix(path, "-") {
		return fmt.Errorf("identity_file %q must not start with '-'", path)
	}
	if containsControl(path) {
		return fmt.Errorf("identity_file %q must not contain control characters", path)
	}
	if strings.ContainsAny(path, "%\"") {
		return fmt.Errorf("identity_file %q must not contain '%%' or '\"'", path)
	}
	return nil
}

func validateRemoteDataDir(dir string) error {
	if containsControl(dir) {
		return fmt.Errorf("remote_data_dir %q must not contain control characters", dir)
	}
	if dir == "/" || dir == "~" || dir == "." || dir == ".." {
		return fmt.Errorf("remote_data_dir %q is not a safe directory path", dir)
	}
	if strings.HasPrefix(dir, "-") {
		return fmt.Errorf("remote_data_dir %q must not start with '-'", dir)
	}
	check := dir
	if strings.HasPrefix(check, "~/") {
		check = check[2:]
		if check == "" {
			return fmt.Errorf("remote_data_dir %q must specify a subdirectory under '~/'", dir)
		}
	} else if strings.HasPrefix(check, "~") {
		return fmt.Errorf("remote_data_dir %q must use '~/' rather than '~user'", dir)
	}
	for _, seg := range strings.Split(check, "/") {
		if seg == "." || seg == ".." {
			return fmt.Errorf("remote_data_dir %q must not contain '.' or '..' segments", dir)
		}
	}
	return nil
}

func validateExtraSSHOption(opt string) error {
	if opt == "" {
		return errors.New("extra_ssh_options entry must not be empty")
	}
	if containsWhitespaceOrControl(opt) {
		return fmt.Errorf("extra_ssh_options entry %q must not contain whitespace or control characters", opt)
	}
	key, val, ok := strings.Cut(opt, "=")
	if !ok || key == "" || val == "" {
		return fmt.Errorf("extra_ssh_options entry %q must have Key=Value format", opt)
	}
	for _, r := range key {
		if (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') && (r < '0' || r > '9') {
			return fmt.Errorf("extra_ssh_options key %q must be ASCII alphanumeric", key)
		}
	}
	if _, allowed := allowedExtraSSHOptionKeys[strings.ToLower(key)]; !allowed {
		return fmt.Errorf("ssh option %q is not permitted in extra_ssh_options", key)
	}
	return nil
}

func containsControl(s string) bool {
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return true
		}
	}
	return false
}

func containsWhitespaceOrControl(s string) bool {
	for _, r := range s {
		if r < 0x20 || r == 0x7f || unicode.IsSpace(r) {
			return true
		}
	}
	return false
}
