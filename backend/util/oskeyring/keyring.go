// Package oskeyring provides no-cgo read, write, delete, and silent access
// probing for OS credential stores (macOS Keychain, Linux Secret Service, and
// Windows Credential Manager). All methods keep raw byte semantics and never
// pass secrets on process command-line arguments.
package oskeyring

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"
	"time"
	"unicode/utf16"
)

const (
	darwinSecurityBinaryPath      = "/usr/bin/security"
	darwinSecurityErrItemNotFound = 44

	// kSecKeychainPromptRequirePassphase matches Apple's SecACL.h constant
	// (SecKeychainPromptSelector bit 0) requiring a password prompt even for a
	// trusted application.
	kSecKeychainPromptRequirePassphase uint16 = 0x0001

	linuxAvailabilityProbeTimeout = 2 * time.Second

	// windowsCredBlobMaxSizeBytes matches Win32 CRED_MAX_CREDENTIAL_BLOB_SIZE
	// (5 * 512 bytes in wincred.h).
	windowsCredBlobMaxSizeBytes = 2560
)

func validateWindowsCredBlobSize(size uint64) error {
	if size > windowsCredBlobMaxSizeBytes {
		return fmt.Errorf("credential blob exceeds Windows limit of %d bytes", windowsCredBlobMaxSizeBytes)
	}
	return nil
}

// ErrUnsupported reports that the current operating system has no supported OS
// keyring implementation.
var ErrUnsupported = errors.New("OS credential storage is not supported on this platform")

// AccessState reports whether reading an OS keyring item is expected to
// complete silently or trigger an interactive OS dialog.
type AccessState uint8

const (
	// AccessSilent means reading the item will not prompt the user.
	AccessSilent AccessState = iota
	// AccessNotFound means the silent probe confirmed no item exists.
	AccessNotFound
	// AccessMayPrompt means reading the item may show an interactive OS dialog.
	AccessMayPrompt
)

// Status describes whether the local OS keyring is available for use.
type Status struct {
	Available         bool
	Label             string
	UnavailableReason string
}

// Key identifies one entry in the OS keyring.
type Key struct {
	Service string
	Account string
	// Label is the human-readable item label stored alongside the entry.
	Label string
	// LinuxAccountAttr overrides the Secret Service account attribute name
	// (defaults to "account"; external tools like @napi-rs/keyring use "username").
	LinuxAccountAttr string
	// WindowsTargetName overrides the Windows Credential Manager target name
	// (defaults to Service + ":" + Account).
	WindowsTargetName string
}

func (k Key) validate() error {
	if k.Service == "" {
		return errors.New("OS keyring service name must not be empty")
	}
	if k.Account == "" {
		return errors.New("OS keyring account name must not be empty")
	}
	return nil
}

func (k Key) linuxAccountAttr() string {
	if k.LinuxAccountAttr != "" {
		return k.LinuxAccountAttr
	}
	return "account"
}

// Get reads the raw secret bytes for key from the OS keyring.
// It returns (nil, false, nil) when the entry does not exist.
func Get(ctx context.Context, key Key) ([]byte, bool, error) {
	if err := key.validate(); err != nil {
		return nil, false, err
	}
	return platformGet(ctx, key)
}

// Set stores raw secret bytes for key in the OS keyring, replacing any
// existing entry with the same key.
func Set(ctx context.Context, key Key, secret []byte) error {
	if err := key.validate(); err != nil {
		return err
	}
	return platformSet(ctx, key, secret)
}

// Delete removes key from the OS keyring. Deleting an absent key returns nil.
func Delete(ctx context.Context, key Key) error {
	if err := key.validate(); err != nil {
		return err
	}
	return platformDelete(ctx, key)
}

// ProbeAccess silently inspects whether reading key may show an interactive
// OS authorization dialog.
func ProbeAccess(key Key) AccessState {
	if key.Service == "" || key.Account == "" {
		return AccessSilent
	}
	return platformProbeAccess(key)
}

// CheckAvailability reports whether the local OS keyring is available.
func CheckAvailability(ctx context.Context) Status {
	return platformCheckAvailability(ctx)
}

// DecodeWindowsCredentialBlob decodes a Windows Credential Manager blob written
// by external UTF-16LE clients such as @napi-rs/keyring. Callers storing raw
// bytes with Set/Get must NOT call this helper.
func DecodeWindowsCredentialBlob(blob []byte) string {
	if len(blob) == 0 || len(blob)%2 != 0 {
		return string(blob)
	}
	units := make([]uint16, len(blob)/2)
	for i := range units {
		units[i] = binary.LittleEndian.Uint16(blob[i*2 : i*2+2])
	}
	if len(units) > 0 && units[len(units)-1] == 0 {
		units = units[:len(units)-1]
	}
	return string(utf16.Decode(units))
}

// validateDarwinInteractiveArg rejects characters that could break or inject
// arguments into a double-quoted `/usr/bin/security -i` command line.
func validateDarwinInteractiveArg(field, value string) error {
	for i := 0; i < len(value); i++ {
		b := value[i]
		if b == '"' || b == '\\' || b < 0x20 || b == 0x7f {
			return fmt.Errorf("invalid character in macOS Keychain %s", field)
		}
	}
	return nil
}

// formatDarwinSecurityAddCommand builds one stdin command line for
// `/usr/bin/security -i` so the secret hex never appears in process argv and
// `-A` (allow any application) is never granted.
func formatDarwinSecurityAddCommand(key Key, secret []byte) ([]byte, error) {
	if err := key.validate(); err != nil {
		return nil, err
	}
	if err := validateDarwinInteractiveArg("service", key.Service); err != nil {
		return nil, err
	}
	if err := validateDarwinInteractiveArg("account", key.Account); err != nil {
		return nil, err
	}
	if key.Label != "" {
		if err := validateDarwinInteractiveArg("label", key.Label); err != nil {
			return nil, err
		}
	}

	var buf bytes.Buffer
	buf.Grow(64 + len(key.Service) + len(key.Account) + len(key.Label) + hex.EncodedLen(len(secret)))
	buf.WriteString(`add-generic-password -U -s "`)
	buf.WriteString(key.Service)
	buf.WriteString(`" -a "`)
	buf.WriteString(key.Account)
	buf.WriteByte('"')
	if key.Label != "" {
		buf.WriteString(` -l "`)
		buf.WriteString(key.Label)
		buf.WriteByte('"')
	}
	if len(secret) == 0 {
		// `/usr/bin/security -i` rejects bare `-X` with no argument; `-w ""`
		// stores an empty secret cleanly without exposing any secret bytes.
		buf.WriteString(` -w ""`)
	} else {
		hexBuf := make([]byte, hex.EncodedLen(len(secret)))
		defer clear(hexBuf)
		hex.Encode(hexBuf, secret)
		buf.WriteString(" -X ")
		buf.Write(hexBuf)
	}
	buf.WriteByte('\n')
	return buf.Bytes(), nil
}

// parseDarwinSecurityPassword extracts the exact raw secret bytes from the
// stderr output of `/usr/bin/security find-generic-password -g`.
//
// Unlike `-w` (which prints lowercase hex without a prefix for non-printable
// bytes and is therefore ambiguous with literal hex strings such as
// "deadbeef"), `-g` formats the password line unambiguously:
//   - empty secret:            `password: `
//   - printable ASCII (no \):  `password: "<raw bytes>"`
//   - any other byte sequence: `password: 0x<HEX> ...`
func parseDarwinSecurityPassword(stderr []byte) ([]byte, error) {
	const prefix = "password: "
	lines := bytes.Split(stderr, []byte{'\n'})
	for _, line := range slices.Backward(lines) {
		line := bytes.TrimSuffix(line, []byte{'\r'})
		if !bytes.HasPrefix(line, []byte(prefix)) {
			continue
		}
		body := line[len(prefix):]
		if len(body) == 0 {
			return []byte{}, nil
		}
		if len(body) >= 2 && body[0] == '"' && body[len(body)-1] == '"' {
			raw := body[1 : len(body)-1]
			out := make([]byte, len(raw))
			copy(out, raw)
			return out, nil
		}
		if bytes.HasPrefix(body, []byte("0x")) {
			hexPart := body[2:]
			if sp := bytes.IndexByte(hexPart, ' '); sp >= 0 {
				hexPart = hexPart[:sp]
			}
			if len(hexPart) == 0 || len(hexPart)%2 != 0 {
				return nil, errors.New("malformed macOS Keychain hex password output")
			}
			out := make([]byte, hex.DecodedLen(len(hexPart)))
			n, err := hex.Decode(out, hexPart)
			if err != nil {
				clear(out)
				return nil, errors.New("malformed macOS Keychain hex password output")
			}
			return out[:n], nil
		}
		return nil, errors.New("unexpected macOS Keychain password format")
	}
	return nil, errors.New("missing password field in macOS Keychain output")
}

func darwinGetWithBinary(ctx context.Context, binaryPath string, key Key) ([]byte, bool, error) {
	cmd := exec.CommandContext(ctx, binaryPath, "find-generic-password", "-s", key.Service, "-a", key.Account, "-g")
	cmd.Stdin = nil
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	defer clear(stdout.Bytes())
	defer clear(stderr.Bytes())
	if ctx.Err() != nil {
		return nil, false, ctx.Err()
	}
	if err != nil {
		if exitErr, ok := errors.AsType[*exec.ExitError](err); ok {
			if exitErr.ExitCode() == darwinSecurityErrItemNotFound {
				return nil, false, nil
			}
			return nil, false, fmt.Errorf("read macOS Keychain item (exit %d)", exitErr.ExitCode())
		}
		return nil, false, fmt.Errorf("run %s: %w", binaryPath, err)
	}
	out, parseErr := parseDarwinSecurityPassword(stderr.Bytes())
	if parseErr != nil {
		return nil, false, parseErr
	}
	return out, true, nil
}

func darwinSetWithBinary(ctx context.Context, binaryPath string, key Key, secret []byte) error {
	line, err := formatDarwinSecurityAddCommand(key, secret)
	if err != nil {
		return err
	}
	defer clear(line)

	cmd := exec.CommandContext(ctx, binaryPath, "-i")
	cmd.Stdin = bytes.NewReader(line)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	runErr := cmd.Run()
	defer clear(stdout.Bytes())
	defer clear(stderr.Bytes())
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if runErr != nil {
		if exitErr, ok := errors.AsType[*exec.ExitError](runErr); ok {
			return fmt.Errorf("write macOS Keychain item (exit %d)", exitErr.ExitCode())
		}
		return fmt.Errorf("run %s: %w", binaryPath, runErr)
	}
	if len(bytes.TrimSpace(stderr.Bytes())) > 0 {
		return errors.New("write macOS Keychain item: interactive security command failed")
	}
	return nil
}

func darwinDeleteWithBinary(ctx context.Context, binaryPath string, key Key) error {
	cmd := exec.CommandContext(ctx, binaryPath, "delete-generic-password", "-s", key.Service, "-a", key.Account)
	cmd.Stdin = nil
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil {
		if exitErr, ok := errors.AsType[*exec.ExitError](err); ok {
			if exitErr.ExitCode() == darwinSecurityErrItemNotFound {
				return nil
			}
			return fmt.Errorf("delete macOS Keychain item (exit %d)", exitErr.ExitCode())
		}
		return fmt.Errorf("run %s: %w", binaryPath, err)
	}
	return nil
}

func linuxGetWithBinary(ctx context.Context, binaryPath string, key Key) ([]byte, bool, error) {
	cmd := exec.CommandContext(ctx, binaryPath, "lookup", "service", key.Service, key.linuxAccountAttr(), key.Account)
	cmd.Stdin = nil
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	defer clear(stdout.Bytes())
	if ctx.Err() != nil {
		return nil, false, ctx.Err()
	}
	if err != nil {
		if errors.Is(err, exec.ErrNotFound) {
			return nil, false, fmt.Errorf("secret-tool is not installed: %w", err)
		}
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) && exitErr.ExitCode() == 1 && strings.TrimSpace(stderr.String()) == "" {
			return nil, false, nil
		}
		return nil, false, fmt.Errorf("read Linux Secret Service item: %w", err)
	}
	raw := stdout.Bytes()
	out := make([]byte, len(raw))
	copy(out, raw)
	return out, true, nil
}

func linuxSetWithBinary(ctx context.Context, binaryPath string, key Key, secret []byte) error {
	label := key.Label
	if label == "" {
		label = key.Service
	}
	cmd := exec.CommandContext(ctx, binaryPath, "store", "--label="+label, "service", key.Service, key.linuxAccountAttr(), key.Account)
	cmd.Stdin = bytes.NewReader(secret)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil {
		if errors.Is(err, exec.ErrNotFound) {
			return fmt.Errorf("secret-tool is not installed: %w", err)
		}
		return fmt.Errorf("write Linux Secret Service item: %w", err)
	}
	return nil
}

func linuxDeleteWithBinary(ctx context.Context, binaryPath string, key Key) error {
	cmd := exec.CommandContext(ctx, binaryPath, "clear", "service", key.Service, key.linuxAccountAttr(), key.Account)
	cmd.Stdin = nil
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil {
		if errors.Is(err, exec.ErrNotFound) {
			return fmt.Errorf("secret-tool is not installed: %w", err)
		}
		return fmt.Errorf("delete Linux Secret Service item: %w", err)
	}
	return nil
}

// linuxSessionBusAddress returns the address of the D-Bus session bus:
// DBUS_SESSION_BUS_ADDRESS, or else the systemd user bus socket when it exists.
// It returns "" when neither is available. It starts no bus and changes no
// environment variable, unlike the session bus discovery of godbus.
func linuxSessionBusAddress(getenv func(string) string, getuid func() int, stat func(string) (os.FileInfo, error)) string {
	if addr := strings.TrimSpace(getenv("DBUS_SESSION_BUS_ADDRESS")); addr != "" {
		return addr
	}
	userBus := fmt.Sprintf("/run/user/%d/bus", getuid())
	if _, err := stat(userBus); err != nil {
		return ""
	}
	return "unix:path=" + userBus
}

type linuxAvailabilityDeps struct {
	lookPath  func(string) (string, error)
	getenv    func(string) string
	stat      func(string) (os.FileInfo, error)
	getuid    func() int
	probeTool func(ctx context.Context, binaryPath string) error
}

func checkLinuxAvailabilityWith(ctx context.Context, deps linuxAvailabilityDeps) Status {
	const label = "Secret Service"
	binPath, err := deps.lookPath("secret-tool")
	if err != nil {
		return Status{
			Available:         false,
			Label:             label,
			UnavailableReason: "secret-tool is not installed (install libsecret-tools)",
		}
	}
	if linuxSessionBusAddress(deps.getenv, deps.getuid, deps.stat) == "" {
		return Status{
			Available:         false,
			Label:             label,
			UnavailableReason: "D-Bus session bus is not available",
		}
	}
	probeCtx, cancel := context.WithTimeout(ctx, linuxAvailabilityProbeTimeout)
	defer cancel()
	if probeErr := deps.probeTool(probeCtx, binPath); probeErr != nil {
		return Status{
			Available:         false,
			Label:             label,
			UnavailableReason: fmt.Sprintf("Secret Service is unreachable: %v", probeErr),
		}
	}
	return Status{Available: true, Label: label}
}

func unsupportedGet(context.Context, Key) ([]byte, bool, error) {
	return nil, false, ErrUnsupported
}

func unsupportedSet(context.Context, Key, []byte) error {
	return ErrUnsupported
}

func unsupportedDelete(context.Context, Key) error {
	return ErrUnsupported
}

func unsupportedCheckAvailability(context.Context) Status {
	return Status{
		Available:         false,
		Label:             "OS Keyring",
		UnavailableReason: ErrUnsupported.Error(),
	}
}

type darwinACLInfo struct {
	authorizations  []string
	allowAllApps    bool
	trustedAppPaths []string
	promptSelector  uint16
}

func hasDarwinDecryptAuthorization(auths []string) bool {
	return slices.Contains(auths, "ACLAuthorizationDecrypt") ||
		slices.Contains(auths, "ACLAuthorizationAny")
}

func evaluateDarwinKeychainACL(unlocked bool, acls []darwinACLInfo) AccessState {
	if !unlocked {
		return AccessMayPrompt
	}
	for _, acl := range acls {
		if !hasDarwinDecryptAuthorization(acl.authorizations) {
			continue
		}
		if acl.promptSelector&kSecKeychainPromptRequirePassphase != 0 {
			continue
		}
		if acl.allowAllApps || slices.Contains(acl.trustedAppPaths, darwinSecurityBinaryPath) {
			return AccessSilent
		}
	}
	return AccessMayPrompt
}

func parseDarwinTrustedAppPath(raw []byte) string {
	if i := bytes.IndexByte(raw, 0); i >= 0 {
		raw = raw[:i]
	}
	return string(raw)
}

// linuxSecretSearch asks the Secret Service for the items that match attrs and
// returns their object paths, split into unlocked and locked items. It must not
// unlock anything, so it never prompts.
type linuxSecretSearch func(ctx context.Context, attrs map[string]string) (unlocked, locked []string, err error)

// linuxProbeAccessWith predicts whether `secret-tool lookup` prompts for key.
// That lookup reads the first unlocked match. It unlocks a locked match only
// when no unlocked match exists, and the unlock shows the keyring's password
// prompt. A failed search counts as a possible prompt, because a caller that
// must not prompt then skips the read.
func linuxProbeAccessWith(ctx context.Context, key Key, search linuxSecretSearch) AccessState {
	unlocked, locked, err := search(ctx, map[string]string{
		"service":              key.Service,
		key.linuxAccountAttr(): key.Account,
	})
	switch {
	case err != nil:
		return AccessMayPrompt
	case len(unlocked) > 0:
		return AccessSilent
	case len(locked) > 0:
		return AccessMayPrompt
	default:
		return AccessNotFound
	}
}
