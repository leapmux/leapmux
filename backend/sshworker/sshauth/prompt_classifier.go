package sshauth

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/pem"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"golang.org/x/crypto/ssh"

	desktopv1 "github.com/leapmux/leapmux/generated/proto/leapmux/desktop/v1"
	"github.com/leapmux/leapmux/util/pathutil"
	"github.com/leapmux/leapmux/util/termsanitize"
)

const (
	// AuthMethodPassword identifies SSH userauth_passwd authentication.
	AuthMethodPassword = "password"
	// AuthMethodKeyboardInteractive identifies SSH keyboard-interactive (PAM) authentication.
	AuthMethodKeyboardInteractive = "keyboard-interactive"

	maxEligibleKbdIntPromptBytes = 128
	maxSanitizedPromptBytes      = 512
)

// KeyFormatKind classifies a local private key file before prompting for its
// passphrase.
type KeyFormatKind uint8

const (
	// KeyFormatSoftware covers OpenSSH/PEM software keys decryptable and
	// signable in-process by golang.org/x/crypto/ssh (ssh-rsa, ssh-ed25519,
	// ecdsa-sha2-*).
	KeyFormatSoftware KeyFormatKind = iota
	// KeyFormatOpenSSHUnsupported covers BEGIN OPENSSH PRIVATE KEY files whose
	// inner key algorithm is not signable in-process (e.g. FIDO sk-* or PQ
	// algorithms). Passphrases are verified locally via
	// ssh.ParseRawPrivateKeyWithPassphrase, never saved, and passed once to
	// OpenSSH.
	KeyFormatOpenSSHUnsupported
	// KeyFormatEncryptedPKCS8 covers BEGIN ENCRYPTED PRIVATE KEY files that
	// golang.org/x/crypto/ssh cannot decrypt locally. Passphrases are never saved
	// and are passed directly to OpenSSH once.
	KeyFormatEncryptedPKCS8
)

// HopExpectation describes one pre-resolved SSH hop (the target or a ProxyJump
// intermediate hop) built from `ssh -G` and known_hosts before launching ssh.
type HopExpectation struct {
	User                     string
	Hostname                 string
	HostKeyAlias             string
	Port                     int
	HopTupleHash             string
	HopLabel                 string
	TrustedFingerprints      []string
	HostKeyCheckingDisabled  bool
	OpaqueProxyCommand       bool
	PreferredAuthentications []string
}

// HostToken returns the exact hostname token OpenSSH displays in password and
// keyboard-interactive prompts (HostKeyAlias when configured, else unbracketed
// Hostname).
func (h HopExpectation) HostToken() string {
	if alias := strings.TrimSpace(h.HostKeyAlias); alias != "" && !strings.EqualFold(alias, "none") {
		return unbracketHost(alias)
	}
	return unbracketHost(strings.TrimSpace(h.Hostname))
}

// UserHostKey returns a normalized user@host key used to match OpenSSH prompts
// and detect duplicate hop tokens across ProxyJump chains.
func (h HopExpectation) UserHostKey() string {
	return h.User + "@" + strings.ToLower(h.HostToken())
}

// HasPasswordBeforePublicKey reports whether PreferredAuthentications places
// any silent auth method (publickey, hostbased, or gssapi-with-mic) after
// password or keyboard-interactive. In that inverted order, OpenSSH can fail a
// password attempt and succeed via a trailing silent method afterward, so
// pending password saves must never commit.
func (h HopExpectation) HasPasswordBeforePublicKey() bool {
	seenInteractive := false
	for _, raw := range h.PreferredAuthentications {
		switch strings.ToLower(strings.TrimSpace(raw)) {
		case AuthMethodPassword, AuthMethodKeyboardInteractive:
			seenInteractive = true
		case "publickey", "hostbased", "gssapi-with-mic":
			if seenInteractive {
				return true
			}
		}
	}
	return false
}

// PromptClassificationContext supplies all pre-resolved host, hop, and keyring
// metadata needed to classify an incoming OpenSSH askpass prompt safely.
type PromptClassificationContext struct {
	HubScope          string
	OwnerUserID       string
	HostRowID         string
	HostLabel         string
	Hops              []HopExpectation
	CandidateKeyPaths []string
	KeyringAvailable  bool
	KeyringLabel      string
	// IsTest marks a standalone Test attempt so software key passphrase prompts
	// default to Use once while keeping session and keyring options available.
	IsTest bool
}

// ClassifiedPrompt holds the classification verdict and security policy for one
// OpenSSH askpass invocation.
type ClassifiedPrompt struct {
	Rejected                bool
	RejectReason            string
	HoldOpen                bool
	Kind                    desktopv1.SshAuthPromptKind
	Hop                     *HopExpectation
	HopLabel                string
	PromptText              string
	Method                  string
	ExactRawServerPrompt    string
	KeyPath                 string
	CanonicalKeyPath        string
	KeyFingerprint          string
	KeyFormat               KeyFormatKind
	VerifyLocally           bool
	RegisterInProxy         bool
	DefaultPersistence      desktopv1.SshCredentialPersistence
	AllowSessionPersistence bool
	AllowKeyringPersistence bool
	AutoReleaseEligible     bool
	InvertedPreferredAuths  bool
}

// ClassifyPrompt parses an OpenSSH 8.5+ askpass prompt and its
// SSH_ASKPASS_PROMPT environment value against ctx. Unknown or confirm prompts
// fail closed.
func ClassifyPrompt(rawPrompt, askpassPromptEnv string, ctx PromptClassificationContext) ClassifiedPrompt {
	envMode := strings.ToLower(strings.TrimSpace(askpassPromptEnv))

	// 1. Never handle confirm or host-key verification prompts via askpass.
	if envMode == "confirm" || looksLikeHostKeyConfirmPrompt(rawPrompt) {
		return ClassifiedPrompt{
			Rejected:     true,
			RejectReason: "confirm and host-key verification prompts are rejected by askpass",
		}
	}

	// 2. Hardware security-key presence prompt (SSH_ASKPASS_PROMPT=none).
	if envMode == "none" {
		return ClassifiedPrompt{
			HoldOpen:                true,
			Kind:                    desktopv1.SshAuthPromptKind_SSH_AUTH_PROMPT_KIND_SECURITY_KEY_TOUCH,
			HopLabel:                defaultHopLabel(ctx.Hops),
			PromptText:              sanitizeSinglePrompt(rawPrompt),
			DefaultPersistence:      desktopv1.SshCredentialPersistence_SSH_CREDENTIAL_PERSISTENCE_ONCE,
			AllowSessionPersistence: false,
			AllowKeyringPersistence: false,
			AutoReleaseEligible:     false,
		}
	}

	// 3. Local private key passphrase prompt:
	//    Enter passphrase for key '<path>':
	if keyPath, ok := parseKeyPassphrasePrompt(rawPrompt); ok {
		return classifyKeyPassphrasePrompt(keyPath, ctx)
	}

	// 4. Hardware security key or PKCS#11 PIN prompt:
	//    Enter PIN for ...
	if isHardwarePINPrompt(rawPrompt) {
		return ClassifiedPrompt{
			Kind:                    desktopv1.SshAuthPromptKind_SSH_AUTH_PROMPT_KIND_HARDWARE_PIN,
			HopLabel:                defaultHopLabel(ctx.Hops),
			PromptText:              sanitizeSinglePrompt(rawPrompt),
			DefaultPersistence:      desktopv1.SshCredentialPersistence_SSH_CREDENTIAL_PERSISTENCE_ONCE,
			AllowSessionPersistence: false,
			AllowKeyringPersistence: false,
			AutoReleaseEligible:     false,
		}
	}

	// Build duplicate user@host detection map across hops.
	dupCounts := make(map[string]int, len(ctx.Hops))
	for _, h := range ctx.Hops {
		dupCounts[h.UserHostKey()]++
	}

	// 5. Exact userauth_passwd prompt:
	//    <user>@<hostKeyAliasOrHostname>'s password:
	if user, hostToken, ok := parseServerPasswordPrompt(rawPrompt); ok {
		hop, dup := matchHop(ctx.Hops, dupCounts, user, hostToken)
		if hop == nil {
			return ClassifiedPrompt{
				Rejected:     true,
				RejectReason: "server password prompt does not match any resolved SSH hop",
			}
		}
		canPersist := canPersistServerSecret(ctx, hop, dup)
		return ClassifiedPrompt{
			Kind:                    desktopv1.SshAuthPromptKind_SSH_AUTH_PROMPT_KIND_SERVER_PASSWORD,
			Hop:                     hop,
			HopLabel:                hopDisplayLabel(hop),
			PromptText:              "Password:",
			Method:                  AuthMethodPassword,
			ExactRawServerPrompt:    rawPrompt,
			DefaultPersistence:      desktopv1.SshCredentialPersistence_SSH_CREDENTIAL_PERSISTENCE_ONCE,
			AllowSessionPersistence: canPersist,
			AllowKeyringPersistence: canPersist && ctx.KeyringAvailable,
			AutoReleaseEligible:     canPersist,
			InvertedPreferredAuths:  hop.HasPasswordBeforePublicKey(),
		}
	}

	// 6. PAM keyboard-interactive prompt:
	//    (<user>@<hostKeyAliasOrHostname>) <serverPrompt>
	if user, hostToken, serverPrompt, ok := parseKeyboardInteractivePrompt(rawPrompt); ok {
		hop, dup := matchHop(ctx.Hops, dupCounts, user, hostToken)
		if hop == nil {
			return ClassifiedPrompt{
				Rejected:     true,
				RejectReason: "keyboard-interactive prompt does not match any resolved SSH hop",
			}
		}
		saveEligible := isEligibleKeyboardInteractivePasswordPrompt(serverPrompt)
		canPersist := saveEligible && canPersistServerSecret(ctx, hop, dup)
		return ClassifiedPrompt{
			Kind:                    desktopv1.SshAuthPromptKind_SSH_AUTH_PROMPT_KIND_KEYBOARD_INTERACTIVE,
			Hop:                     hop,
			HopLabel:                hopDisplayLabel(hop),
			PromptText:              sanitizeSinglePrompt(serverPrompt),
			Method:                  AuthMethodKeyboardInteractive,
			ExactRawServerPrompt:    serverPrompt,
			DefaultPersistence:      desktopv1.SshCredentialPersistence_SSH_CREDENTIAL_PERSISTENCE_ONCE,
			AllowSessionPersistence: canPersist,
			AllowKeyringPersistence: canPersist && ctx.KeyringAvailable,
			AutoReleaseEligible:     canPersist,
			InvertedPreferredAuths:  hop.HasPasswordBeforePublicKey(),
		}
	}

	// 7. Fail closed on unrecognized prompts.
	return ClassifiedPrompt{
		Rejected:     true,
		RejectReason: "unrecognized SSH askpass prompt",
	}
}

func canPersistServerSecret(ctx PromptClassificationContext, hop *HopExpectation, duplicateHop bool) bool {
	if ctx.HostRowID == "" || hop == nil || duplicateHop {
		return false
	}
	if hop.HostKeyCheckingDisabled || hop.OpaqueProxyCommand || hop.HasPasswordBeforePublicKey() {
		return false
	}
	if len(hop.TrustedFingerprints) == 0 {
		return false
	}
	return true
}

func looksLikeHostKeyConfirmPrompt(raw string) bool {
	lower := strings.ToLower(raw)
	patterns := []string{
		"authenticity of host",
		"are you sure you want to continue connecting",
		"please type 'yes'",
		"host key verification",
		"yes/no/[fingerprint]",
		"(yes/no)",
	}
	for _, p := range patterns {
		if strings.Contains(lower, p) {
			return true
		}
	}
	return false
}

func parseKeyPassphrasePrompt(raw string) (string, bool) {
	const prefix = "Enter passphrase for key '"
	rest, ok := strings.CutPrefix(raw, prefix)
	if !ok {
		return "", false
	}
	if path, ok := strings.CutSuffix(rest, "': "); ok && path != "" {
		return path, true
	}
	if path, ok := strings.CutSuffix(rest, "':"); ok && path != "" {
		return path, true
	}
	return "", false
}

func isHardwarePINPrompt(raw string) bool {
	return strings.HasPrefix(raw, "Enter PIN for ")
}

func parseServerPasswordPrompt(raw string) (user, hostToken string, ok bool) {
	var body string
	switch {
	case strings.HasSuffix(raw, "'s password: "):
		body = strings.TrimSuffix(raw, "'s password: ")
	case strings.HasSuffix(raw, "'s password:"):
		body = strings.TrimSuffix(raw, "'s password:")
	default:
		return "", "", false
	}
	if body == "" || strings.HasPrefix(body, "(") {
		return "", "", false
	}
	at := strings.LastIndexByte(body, '@')
	if at <= 0 || at == len(body)-1 {
		return "", "", false
	}
	user = body[:at]
	hostToken = unbracketHost(body[at+1:])
	if user == "" || hostToken == "" || strings.ContainsAny(user, "\r\n") || strings.ContainsAny(hostToken, "\r\n ") {
		return "", "", false
	}
	return user, hostToken, true
}

func parseKeyboardInteractivePrompt(raw string) (user, hostToken, serverPrompt string, ok bool) {
	if !strings.HasPrefix(raw, "(") {
		return "", "", "", false
	}
	closeIdx := strings.Index(raw, ") ")
	if closeIdx <= 1 {
		return "", "", "", false
	}
	inside := raw[1:closeIdx]
	serverPrompt = raw[closeIdx+2:]
	if serverPrompt == "" {
		return "", "", "", false
	}
	at := strings.LastIndexByte(inside, '@')
	if at <= 0 || at == len(inside)-1 {
		return "", "", "", false
	}
	user = inside[:at]
	hostToken = unbracketHost(inside[at+1:])
	if user == "" || hostToken == "" || strings.ContainsAny(user, "\r\n() ") || strings.ContainsAny(hostToken, "\r\n() ") {
		return "", "", "", false
	}
	return user, hostToken, serverPrompt, true
}

// isEligibleKeyboardInteractivePasswordPrompt implements the narrow Save-hint
// filter for PAM keyboard-interactive prompts: single-line, <= 128 bytes,
// contains "password" case-insensitively, and excludes OTP/2FA/change-password/
// passphrase/key words.
func isEligibleKeyboardInteractivePasswordPrompt(serverPrompt string) bool {
	if serverPrompt == "" || len(serverPrompt) > maxEligibleKbdIntPromptBytes {
		return false
	}
	if strings.ContainsAny(serverPrompt, "\r\n") {
		return false
	}
	lower := strings.ToLower(serverPrompt)
	if !strings.Contains(lower, "password") {
		return false
	}
	excluded := []string{
		"one-time",
		"otp",
		"2fa",
		"mfa",
		"token",
		"code",
		"pin",
		"passphrase",
		"key",
		"new ",
		"retype",
		"confirm",
		"repeat",
		"old ",
		"current ",
	}
	for _, word := range excluded {
		if strings.Contains(lower, word) {
			return false
		}
	}
	return true
}

func matchHop(hops []HopExpectation, dupCounts map[string]int, user, hostToken string) (*HopExpectation, bool) {
	wantKey := user + "@" + strings.ToLower(unbracketHost(hostToken))
	for i := range hops {
		if hops[i].UserHostKey() == wantKey {
			hopCopy := hops[i]
			return &hopCopy, dupCounts[wantKey] > 1
		}
	}
	return nil, false
}

func unbracketHost(host string) string {
	if strings.HasPrefix(host, "[") && strings.HasSuffix(host, "]") && len(host) > 2 {
		return host[1 : len(host)-1]
	}
	return host
}

func defaultHopLabel(hops []HopExpectation) string {
	if len(hops) == 0 {
		return ""
	}
	return hopDisplayLabel(&hops[len(hops)-1])
}

func hopDisplayLabel(h *HopExpectation) string {
	if h == nil {
		return ""
	}
	if h.HopLabel != "" {
		return h.HopLabel
	}
	if h.User != "" && h.HostToken() != "" {
		return h.User + "@" + h.HostToken()
	}
	return h.HostToken()
}

func sanitizeSinglePrompt(raw string) string {
	return strings.TrimSpace(truncateUTF8(termsanitize.SingleLine(raw), maxSanitizedPromptBytes))
}

// maxLocalOpenSSHBcryptRounds matches golang.org/x/crypto/ssh's bcrypt round cap
// (2048). Keys exceeding this cap fall back to Once passthrough so OpenSSH
// decrypts them directly instead of hitting a local parse failure.
const maxLocalOpenSSHBcryptRounds = 1 << 11

// KeyFileInspection describes a local private key file's canonical path,
// public-key fingerprint (if readable without decrypting), key format,
// encryption state, local-verification capability, and raw PEM bytes.
type KeyFileInspection struct {
	CanonicalPath        string
	PublicKeyFingerprint string
	KeyAlgorithm         string
	Format               KeyFormatKind
	PrivateKeyReadable   bool
	Encrypted            bool
	CanVerifyLocally     bool
	PEMBytes             []byte
}

// InspectLocalKeyFile inspects keyPath (and its sibling .pub if needed) without
// requiring the passphrase.
func InspectLocalKeyFile(keyPath string) KeyFileInspection {
	home, _ := os.UserHomeDir()
	expanded := pathutil.ExpandHome(keyPath, home)
	canonical := expanded
	if abs, err := filepath.Abs(expanded); err == nil {
		canonical = abs
	}
	if resolved, err := filepath.EvalSymlinks(canonical); err == nil {
		canonical = resolved
	}

	res := KeyFileInspection{
		CanonicalPath: canonical,
		Format:        KeyFormatSoftware,
	}

	// Try sibling .pub first for fingerprint and algorithm fallback.
	if pubBytes, err := os.ReadFile(canonical + ".pub"); err == nil {
		if pub, _, _, _, parseErr := ssh.ParseAuthorizedKey(pubBytes); parseErr == nil {
			res.PublicKeyFingerprint = ssh.FingerprintSHA256(pub)
			res.KeyAlgorithm = pub.Type()
		}
	}

	raw, err := os.ReadFile(canonical)
	if err != nil {
		// If the key file itself cannot be read, treat it conservatively as
		// software only if .pub showed a software type, otherwise inspect fails
		// closed to Once.
		if res.KeyAlgorithm != "" && !isSupportedSoftwareKeyAlgo(res.KeyAlgorithm) {
			res.Format = KeyFormatOpenSSHUnsupported
		}
		return res
	}
	res.PrivateKeyReadable = true
	res.PEMBytes = raw

	block, _ := pem.Decode(raw)
	if block == nil {
		return res
	}

	switch block.Type {
	case "ENCRYPTED PRIVATE KEY":
		res.Format = KeyFormatEncryptedPKCS8
		res.Encrypted = true
		return res
	case "OPENSSH PRIVATE KEY":
		hdr := parseOpenSSHHeader(block.Bytes)
		if hdr.ok {
			res.KeyAlgorithm = hdr.keyType
			if hdr.fingerprint != "" {
				res.PublicKeyFingerprint = hdr.fingerprint
			}
			res.Encrypted = hdr.cipherName != "none" || hdr.kdfName != "none"
			res.CanVerifyLocally = hdr.canVerifyLocally()
			if !isSupportedSoftwareKeyAlgo(hdr.keyType) {
				res.Format = KeyFormatOpenSSHUnsupported
			}
		} else if res.KeyAlgorithm != "" && !isSupportedSoftwareKeyAlgo(res.KeyAlgorithm) {
			res.Format = KeyFormatOpenSSHUnsupported
		}
		return res
	case "RSA PRIVATE KEY", "EC PRIVATE KEY":
		res.Encrypted = strings.Contains(block.Headers["Proc-Type"], "ENCRYPTED")
		if res.KeyAlgorithm != "" && !isSupportedSoftwareKeyAlgo(res.KeyAlgorithm) {
			res.Format = KeyFormatOpenSSHUnsupported
		}
		res.CanVerifyLocally = res.Encrypted &&
			isSupportedLegacyPEMCipher(block.Headers["DEK-Info"]) &&
			res.Format == KeyFormatSoftware
		return res
	default:
		res.Encrypted = strings.Contains(block.Headers["Proc-Type"], "ENCRYPTED")
		if res.KeyAlgorithm != "" && !isSupportedSoftwareKeyAlgo(res.KeyAlgorithm) {
			res.Format = KeyFormatOpenSSHUnsupported
		}
		return res
	}
}

func isSupportedLegacyPEMCipher(dekInfo string) bool {
	cipherName, _, _ := strings.Cut(strings.TrimSpace(dekInfo), ",")
	switch strings.ToUpper(strings.TrimSpace(cipherName)) {
	case "DES-CBC", "DES-EDE3-CBC", "AES-128-CBC", "AES-192-CBC", "AES-256-CBC":
		return true
	default:
		return false
	}
}

func isSupportedSoftwareKeyAlgo(algo string) bool {
	switch algo {
	case ssh.KeyAlgoRSA,
		ssh.KeyAlgoED25519,
		ssh.KeyAlgoECDSA256,
		ssh.KeyAlgoECDSA384,
		ssh.KeyAlgoECDSA521:
		return true
	default:
		return false
	}
}

type openSSHKeyHeader struct {
	cipherName   string
	kdfName      string
	bcryptValid  bool
	bcryptRounds uint32
	numKeys      uint32
	keyType      string
	fingerprint  string
	ok           bool
}

func (h openSSHKeyHeader) canVerifyLocally() bool {
	if !h.ok || h.numKeys != 1 {
		return false
	}
	if h.cipherName != "aes256-ctr" && h.cipherName != "aes256-cbc" {
		return false
	}
	if h.kdfName != "bcrypt" || !h.bcryptValid {
		return false
	}
	return h.bcryptRounds >= 1 && h.bcryptRounds <= maxLocalOpenSSHBcryptRounds
}

// parseOpenSSHHeader parses the unencrypted header and public key section of an
// `openssh-key-v1` private key blob without decrypting the private key section.
func parseOpenSSHHeader(data []byte) openSSHKeyHeader {
	const magic = "openssh-key-v1\x00"
	if !bytes.HasPrefix(data, []byte(magic)) {
		return openSSHKeyHeader{}
	}
	rest := data[len(magic):]
	cipherBytes, rest, ok := readSSHBytes(rest)
	if !ok {
		return openSSHKeyHeader{}
	}
	kdfBytes, rest, ok := readSSHBytes(rest)
	if !ok {
		return openSSHKeyHeader{}
	}
	kdfOpts, rest, ok := readSSHBytes(rest)
	if !ok {
		return openSSHKeyHeader{}
	}
	if len(rest) < 4 {
		return openSSHKeyHeader{}
	}
	numKeys := binary.BigEndian.Uint32(rest[:4])
	rest = rest[4:]
	if numKeys == 0 {
		return openSSHKeyHeader{}
	}
	pubBlob, _, okRead := readSSHBytes(rest)
	if !okRead || len(pubBlob) == 0 {
		return openSSHKeyHeader{}
	}
	algoBytes, _, okAlgo := readSSHBytes(pubBlob)
	if !okAlgo || len(algoBytes) == 0 {
		return openSSHKeyHeader{}
	}
	sum := sha256.Sum256(pubBlob)
	hdr := openSSHKeyHeader{
		cipherName:  string(cipherBytes),
		kdfName:     string(kdfBytes),
		numKeys:     numKeys,
		keyType:     string(algoBytes),
		fingerprint: "SHA256:" + base64.RawStdEncoding.EncodeToString(sum[:]),
		ok:          true,
	}
	if hdr.kdfName == "bcrypt" {
		salt, rem, okSalt := readSSHBytes(kdfOpts)
		if okSalt && len(salt) > 0 && len(rem) == 4 {
			hdr.bcryptRounds = binary.BigEndian.Uint32(rem)
			hdr.bcryptValid = true
		}
	}
	return hdr
}

func readSSHBytes(b []byte) (val, rest []byte, ok bool) {
	if len(b) < 4 {
		return nil, nil, false
	}
	n := binary.BigEndian.Uint32(b[:4])
	if uint64(n) > uint64(len(b)-4) {
		return nil, nil, false
	}
	return b[4 : 4+n], b[4+n:], true
}

// openSSHPassphrasePromptPathLimit matches OpenSSH sshconnect2.c's `%.100s`
// width limit in `"Enter passphrase for key '%.100s': "`.
const openSSHPassphrasePromptPathLimit = 100

func resolveCandidateKeyPath(keyPath string, candidates []string) string {
	home, _ := os.UserHomeDir()
	expanded := pathutil.ExpandHome(keyPath, home)
	// A directory is no key. It is what remains when the limit cuts the path at a separator.
	if info, err := os.Stat(expanded); err == nil && !info.IsDir() {
		return keyPath
	}
	if len(keyPath) < openSSHPassphrasePromptPathLimit || len(candidates) == 0 {
		return keyPath
	}

	var matchedFull string
	matchedCanon := ""
	for _, rawCand := range candidates {
		candExpanded := pathutil.ExpandHome(rawCand, home)
		candAbs := candExpanded
		if abs, err := filepath.Abs(candExpanded); err == nil {
			candAbs = abs
		}
		candCanon := candAbs
		if resolved, err := filepath.EvalSymlinks(candAbs); err == nil {
			candCanon = resolved
		}
		if _, err := os.Stat(candCanon); err != nil {
			continue
		}
		if !strings.HasPrefix(rawCand, keyPath) &&
			!strings.HasPrefix(candExpanded, keyPath) &&
			!strings.HasPrefix(candAbs, keyPath) &&
			!strings.HasPrefix(candCanon, keyPath) {
			continue
		}
		if matchedCanon != "" && matchedCanon != candCanon {
			// Ambiguous prefix across two distinct key files: fail closed.
			return keyPath
		}
		matchedCanon = candCanon
		matchedFull = candExpanded
	}
	if matchedFull != "" {
		return matchedFull
	}
	return keyPath
}

func classifyKeyPassphrasePrompt(keyPath string, ctx PromptClassificationContext) ClassifiedPrompt {
	resolvedPath := resolveCandidateKeyPath(keyPath, ctx.CandidateKeyPaths)
	info := InspectLocalKeyFile(resolvedPath)
	base := ClassifiedPrompt{
		Kind:             desktopv1.SshAuthPromptKind_SSH_AUTH_PROMPT_KIND_KEY_PASSPHRASE,
		HopLabel:         defaultHopLabel(ctx.Hops),
		PromptText:       resolvedPath,
		KeyPath:          resolvedPath,
		CanonicalKeyPath: info.CanonicalPath,
		KeyFingerprint:   info.PublicKeyFingerprint,
		KeyFormat:        info.Format,
	}

	switch info.Format {
	case KeyFormatSoftware:
		if !info.PrivateKeyReadable || !info.CanVerifyLocally {
			base.VerifyLocally = false
			base.RegisterInProxy = false
			base.DefaultPersistence = desktopv1.SshCredentialPersistence_SSH_CREDENTIAL_PERSISTENCE_ONCE
			base.AllowSessionPersistence = false
			base.AllowKeyringPersistence = false
			return base
		}
		base.VerifyLocally = true
		base.RegisterInProxy = true
		if ctx.IsTest {
			base.DefaultPersistence = desktopv1.SshCredentialPersistence_SSH_CREDENTIAL_PERSISTENCE_ONCE
		} else {
			base.DefaultPersistence = desktopv1.SshCredentialPersistence_SSH_CREDENTIAL_PERSISTENCE_SESSION
		}
		base.AllowSessionPersistence = true
		base.AllowKeyringPersistence = ctx.KeyringAvailable && info.PublicKeyFingerprint != ""
	case KeyFormatOpenSSHUnsupported:
		base.VerifyLocally = info.PrivateKeyReadable && info.CanVerifyLocally
		base.RegisterInProxy = false
		base.DefaultPersistence = desktopv1.SshCredentialPersistence_SSH_CREDENTIAL_PERSISTENCE_ONCE
		base.AllowSessionPersistence = false
		base.AllowKeyringPersistence = false
	case KeyFormatEncryptedPKCS8:
		base.VerifyLocally = false
		base.RegisterInProxy = false
		base.DefaultPersistence = desktopv1.SshCredentialPersistence_SSH_CREDENTIAL_PERSISTENCE_ONCE
		base.AllowSessionPersistence = false
		base.AllowKeyringPersistence = false
	}
	return base
}

// PendingSaveEntry holds one user-approved password or PAM response awaiting
// confirmation that SSH authentication succeeded before persisting.
type PendingSaveEntry struct {
	HopKey                 string
	Method                 string
	Origin                 PasswordOrigin
	HopLabel               string
	Label                  string
	Persistence            desktopv1.SshCredentialPersistence
	Secret                 []byte
	InvertedPreferredAuths bool
}

// PendingSaveTracker enforces the 4-rule acceptance-verified commit protocol
// for server passwords and PAM keyboard-interactive responses:
//  1. A same-prompt retry discards the earlier failed submission.
//  2. Switching authentication methods on a hop discards earlier pending saves
//     for that hop.
//  3. Any `Permission denied` line on pre-auth stderr discards all pending saves.
//  4. Pending saves commit strictly on CommitOnAuthSuccess (skipping any entry
//     whose hop places a silent auth method — publickey, hostbased, or
//     gssapi-with-mic — after password or keyboard-interactive) and are
//     zeroized immediately after commit or discard.
type PendingSaveTracker struct {
	mu      sync.Mutex
	entries []*PendingSaveEntry
}

// NewPendingSaveTracker creates an empty PendingSaveTracker.
func NewPendingSaveTracker() *PendingSaveTracker {
	return &PendingSaveTracker{}
}

// Record stores a copy of entry pending SSH authentication success.
func (t *PendingSaveTracker) Record(entry PendingSaveEntry) {
	if entry.Persistence != desktopv1.SshCredentialPersistence_SSH_CREDENTIAL_PERSISTENCE_SESSION &&
		entry.Persistence != desktopv1.SshCredentialPersistence_SSH_CREDENTIAL_PERSISTENCE_OS_KEYRING {
		return
	}
	cp := entry
	cp.Secret = make([]byte, len(entry.Secret))
	copy(cp.Secret, entry.Secret)

	t.mu.Lock()
	defer t.mu.Unlock()

	// Replace any existing entry for the same hop + method + exact prompt.
	for i, existing := range t.entries {
		if existing.HopKey == cp.HopKey &&
			existing.Method == cp.Method &&
			existing.Origin.ExactRawServerPrompt == cp.Origin.ExactRawServerPrompt {
			clear(existing.Secret)
			t.entries[i] = &cp
			return
		}
	}
	t.entries = append(t.entries, &cp)
}

// OnSamePromptRetry discards any pending save for (hopKey, method,
// exactRawServerPrompt) because OpenSSH re-prompted for the same input.
func (t *PendingSaveTracker) OnSamePromptRetry(hopKey, method, exactRawServerPrompt string) {
	t.mu.Lock()
	defer t.mu.Unlock()

	t.entries = slices.DeleteFunc(t.entries, func(e *PendingSaveEntry) bool {
		if e.HopKey == hopKey && e.Method == method && e.Origin.ExactRawServerPrompt == exactRawServerPrompt {
			clear(e.Secret)
			return true
		}
		return false
	})
}

// OnMethodSwitch discards any pending save for hopKey recorded under a
// different authentication method (for example, keyboard-interactive falling
// back to userauth_passwd).
func (t *PendingSaveTracker) OnMethodSwitch(hopKey, newMethod string) {
	t.mu.Lock()
	defer t.mu.Unlock()

	t.entries = slices.DeleteFunc(t.entries, func(e *PendingSaveEntry) bool {
		if e.HopKey == hopKey && e.Method != newMethod {
			clear(e.Secret)
			return true
		}
		return false
	})
}

// OnStderrPermissionDenied discards and zeroizes all pending saves when ssh
// reports `Permission denied` on pre-auth stderr.
func (t *PendingSaveTracker) OnStderrPermissionDenied() {
	t.DiscardAll()
}

// DiscardAll wipes and drops every pending save entry.
func (t *PendingSaveTracker) DiscardAll() {
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, e := range t.entries {
		clear(e.Secret)
	}
	t.entries = nil
}

// CommitOnAuthSuccess commits all surviving non-inverted pending saves into
// vault (for SESSION) and keyring (for OS_KEYRING), zeroizing every pending
// secret buffer afterward.
func (t *PendingSaveTracker) CommitOnAuthSuccess(ctx context.Context, vault *CredentialVault, keyring *KeyringStore) error {
	t.mu.Lock()
	pending := t.entries
	t.entries = nil
	t.mu.Unlock()

	var errs []error
	for _, e := range pending {
		if e.InvertedPreferredAuths {
			clear(e.Secret)
			continue
		}
		switch e.Persistence {
		case desktopv1.SshCredentialPersistence_SSH_CREDENTIAL_PERSISTENCE_UNSPECIFIED,
			desktopv1.SshCredentialPersistence_SSH_CREDENTIAL_PERSISTENCE_ONCE:
			// Use-once responses are never persisted.
		case desktopv1.SshCredentialPersistence_SSH_CREDENTIAL_PERSISTENCE_SESSION:
			if vault != nil {
				if _, err := vault.StorePassword(e.Origin, e.Secret); err != nil {
					errs = append(errs, err)
				}
			}
		case desktopv1.SshCredentialPersistence_SSH_CREDENTIAL_PERSISTENCE_OS_KEYRING:
			if keyring != nil {
				if _, err := keyring.SaveHostPassword(ctx, e.Origin, e.HopLabel, e.Label, e.Secret); err != nil {
					errs = append(errs, err)
				}
			}
		}
		clear(e.Secret)
	}
	return errors.Join(errs...)
}

// PendingCount returns the number of currently tracked pending saves.
func (t *PendingSaveTracker) PendingCount() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	return len(t.entries)
}
