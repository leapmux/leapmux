package oskeyring

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"unicode/utf16"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/util/shellquote"
	"github.com/leapmux/leapmux/internal/util/testutil"
)

func TestDarwinSecurityInteractiveCommand(t *testing.T) {
	t.Parallel()

	secret := []byte("päss\n")
	cmdLine, err := formatDarwinSecurityAddCommand(Key{
		Service: "LeapMux SSH Credentials",
		Account: "pwd-v1:abc",
		Label:   "prod",
	}, secret)
	require.NoError(t, err)

	wantHex := hex.EncodeToString(secret)
	got := string(cmdLine)
	assert.Equal(t,
		`add-generic-password -U -s "LeapMux SSH Credentials" -a "pwd-v1:abc" -l "prod" -X `+wantHex+"\n",
		got,
	)
	assert.NotContains(t, got, " -A")
	assert.NotContains(t, got, "päss")

	for name, bad := range map[string]Key{
		"double quote in service": {Service: `bad"svc`, Account: "acct", Label: "lbl"},
		"backslash in account":    {Service: "svc", Account: `bad\acct`, Label: "lbl"},
		"newline in label":        {Service: "svc", Account: "acct", Label: "bad\nlbl"},
		"carriage return in svc":  {Service: "bad\rsvc", Account: "acct", Label: "lbl"},
		"control char in label":   {Service: "svc", Account: "acct", Label: "bad\x00lbl"},
		"empty service":           {Service: "", Account: "acct"},
		"empty account":           {Service: "svc", Account: ""},
	} {
		_, err := formatDarwinSecurityAddCommand(bad, secret)
		assert.Error(t, err, name)
	}
}

func TestDarwinAndLinuxSetGetDelete(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell fake executables do not run on Windows")
	}
	t.Parallel()

	t.Run("darwin fake security binary", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		fakeBin, argvLog := writeFakeDarwinSecurity(t, dir)

		key := Key{Service: "LeapMux SSH Credentials", Account: "pwd-v1:test", Label: "prod"}
		secret := []byte("lmx-b64-v1:c2VjcmV0LXZhbHVl")

		got, found, err := darwinGetWithBinary(t.Context(), fakeBin, key)
		require.NoError(t, err)
		assert.False(t, found)
		assert.Nil(t, got)

		require.NoError(t, darwinSetWithBinary(t.Context(), fakeBin, key, secret))

		got, found, err = darwinGetWithBinary(t.Context(), fakeBin, key)
		require.NoError(t, err)
		assert.True(t, found)
		assert.Equal(t, secret, got)

		require.NoError(t, darwinDeleteWithBinary(t.Context(), fakeBin, key))
		// Second delete hits exit 44 and must return nil.
		require.NoError(t, darwinDeleteWithBinary(t.Context(), fakeBin, key))

		got, found, err = darwinGetWithBinary(t.Context(), fakeBin, key)
		require.NoError(t, err)
		assert.False(t, found)
		assert.Nil(t, got)

		loggedArgv, err := os.ReadFile(argvLog)
		require.NoError(t, err)
		assert.NotContains(t, string(loggedArgv), string(secret), "secret must never appear in process argv")
		assert.NotContains(t, string(loggedArgv), hex.EncodeToString(secret), "encoded secret must never appear in process argv")
	})

	t.Run("linux fake secret-tool binary", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		storeFile := filepath.Join(dir, "secret.bin")
		argvLog := filepath.Join(dir, "argv.log")
		fakeBin := filepath.Join(dir, "secret-tool")

		script := `#!/bin/sh
set -eu
printf '%s\n' "$*" >> "` + argvLog + `"
case "${1:-}" in
  store)
    cat > "` + storeFile + `"
    exit 0
    ;;
  lookup)
    if [ ! -f "` + storeFile + `" ]; then
      exit 1
    fi
    cat "` + storeFile + `"
    exit 0
    ;;
  clear)
    rm -f "` + storeFile + `"
    exit 0
    ;;
esac
exit 2
`
		testutil.WriteExecutable(t, fakeBin, script)

		key := Key{Service: "LeapMux SSH Credentials", Account: "pwd-v1:test", Label: "prod"}
		secret := []byte("password")

		got, found, err := linuxGetWithBinary(t.Context(), fakeBin, key)
		require.NoError(t, err)
		assert.False(t, found)
		assert.Nil(t, got)

		require.NoError(t, linuxSetWithBinary(t.Context(), fakeBin, key, secret))

		got, found, err = linuxGetWithBinary(t.Context(), fakeBin, key)
		require.NoError(t, err)
		assert.True(t, found)
		assert.Equal(t, secret, got)

		// Empty secret must round-trip as present with zero bytes.
		require.NoError(t, linuxSetWithBinary(t.Context(), fakeBin, key, []byte{}))
		got, found, err = linuxGetWithBinary(t.Context(), fakeBin, key)
		require.NoError(t, err)
		assert.True(t, found)
		assert.Empty(t, got)

		require.NoError(t, linuxDeleteWithBinary(t.Context(), fakeBin, key))
		require.NoError(t, linuxDeleteWithBinary(t.Context(), fakeBin, key))

		got, found, err = linuxGetWithBinary(t.Context(), fakeBin, key)
		require.NoError(t, err)
		assert.False(t, found)
		assert.Nil(t, got)

		loggedArgv, err := os.ReadFile(argvLog)
		require.NoError(t, err)
		assert.NotContains(t, string(loggedArgv), string(secret), "secret must never appear in process argv")
	})
}

func TestLinuxCheckAvailability(t *testing.T) {
	t.Parallel()

	t.Run("missing secret-tool", func(t *testing.T) {
		t.Parallel()
		st := checkLinuxAvailabilityWith(t.Context(), linuxAvailabilityDeps{
			lookPath: func(string) (string, error) { return "", errors.New("not found") },
			getenv:   func(string) string { return "unix:path=/run/user/1000/bus" },
			stat:     os.Stat,
			getuid:   func() int { return 1000 },
			probeTool: func(context.Context, string) error {
				t.Fatal("probeTool must not run when secret-tool is missing")
				return nil
			},
		})
		assert.False(t, st.Available)
		assert.Equal(t, "Secret Service", st.Label)
		assert.NotEmpty(t, st.UnavailableReason)
	})

	t.Run("unreachable D-Bus session bus", func(t *testing.T) {
		t.Parallel()
		st := checkLinuxAvailabilityWith(t.Context(), linuxAvailabilityDeps{
			lookPath: func(string) (string, error) { return "/usr/bin/secret-tool", nil },
			getenv:   func(string) string { return "" },
			stat:     func(string) (os.FileInfo, error) { return nil, os.ErrNotExist },
			getuid:   func() int { return 1000 },
			probeTool: func(context.Context, string) error {
				t.Fatal("probeTool must not run when no D-Bus session bus exists")
				return nil
			},
		})
		assert.False(t, st.Available)
		assert.NotEmpty(t, st.UnavailableReason)
	})

	t.Run("D-Bus secret service daemon returns error", func(t *testing.T) {
		t.Parallel()
		st := checkLinuxAvailabilityWith(t.Context(), linuxAvailabilityDeps{
			lookPath: func(string) (string, error) { return "/usr/bin/secret-tool", nil },
			getenv:   func(string) string { return "unix:path=/run/user/1000/bus" },
			stat:     os.Stat,
			getuid:   func() int { return 1000 },
			probeTool: func(context.Context, string) error {
				return errors.New("org.freedesktop.secrets was not provided")
			},
		})
		assert.False(t, st.Available)
		assert.Contains(t, st.UnavailableReason, "org.freedesktop.secrets")
	})

	t.Run("available when secret-tool and D-Bus respond", func(t *testing.T) {
		t.Parallel()
		st := checkLinuxAvailabilityWith(t.Context(), linuxAvailabilityDeps{
			lookPath:  func(string) (string, error) { return "/usr/bin/secret-tool", nil },
			getenv:    func(string) string { return "unix:path=/run/user/1000/bus" },
			stat:      os.Stat,
			getuid:    func() int { return 1000 },
			probeTool: func(context.Context, string) error { return nil },
		})
		assert.True(t, st.Available)
		assert.Equal(t, "Secret Service", st.Label)
		assert.Empty(t, st.UnavailableReason)
	})
}

func TestDecodeWindowsCredentialBlob(t *testing.T) {
	t.Parallel()

	encoded := base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{0x42}, 32))
	require.Len(t, encoded, 43)

	// 43-char base64url UTF-8 key passes through untouched.
	assert.Equal(t, encoded, DecodeWindowsCredentialBlob([]byte(encoded)))

	// UTF-16LE encoded key (without and with trailing NUL) decodes cleanly.
	units := utf16.Encode([]rune(encoded))
	utf16Bytes := make([]byte, len(units)*2)
	for i, u := range units {
		binary.LittleEndian.PutUint16(utf16Bytes[i*2:], u)
	}
	assert.Equal(t, encoded, DecodeWindowsCredentialBlob(utf16Bytes))
	assert.Equal(t, encoded, DecodeWindowsCredentialBlob(append(append([]byte(nil), utf16Bytes...), 0, 0)))

	// Even-length UTF-8 secret `"password"` MUST stay raw bytes in Get/Set
	// (calling DecodeWindowsCredentialBlob on it would mis-decode as UTF-16LE,
	// which is why Get never calls DecodeWindowsCredentialBlob).
	evenSecret := []byte("password")
	assert.NotEqual(t, string(evenSecret), DecodeWindowsCredentialBlob(evenSecret))
	if runtime.GOOS != "windows" {
		dir := t.TempDir()
		storeFile := filepath.Join(dir, "raw.bin")
		fakeTool := filepath.Join(dir, "secret-tool")
		testutil.WriteExecutable(t, fakeTool, "#!/bin/sh\ncase \"$1\" in\nstore) cat > \""+storeFile+"\";;\nlookup) cat \""+storeFile+"\";;\nesac\n")
		key := Key{Service: "svc", Account: "acct"}
		require.NoError(t, linuxSetWithBinary(t.Context(), fakeTool, key, evenSecret))
		raw, found, err := linuxGetWithBinary(t.Context(), fakeTool, key)
		require.NoError(t, err)
		require.True(t, found)
		assert.Equal(t, evenSecret, raw)
	}
}

func TestOtherOSUnsupported(t *testing.T) {
	t.Parallel()

	key := Key{Service: "svc", Account: "acct"}
	got, found, err := unsupportedGet(t.Context(), key)
	assert.ErrorIs(t, err, ErrUnsupported)
	assert.False(t, found)
	assert.Nil(t, got)
	assert.ErrorIs(t, unsupportedSet(t.Context(), key, []byte("secret")), ErrUnsupported)
	assert.ErrorIs(t, unsupportedDelete(t.Context(), key), ErrUnsupported)
	st := unsupportedCheckAvailability(t.Context())
	assert.False(t, st.Available)
	assert.NotEmpty(t, st.UnavailableReason)
}

func TestEvaluateDarwinKeychainACLAndParseTrustedAppPath(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name     string
		unlocked bool
		acls     []darwinACLInfo
		want     AccessState
	}{
		{
			name:     "locked keychain always prompts even when allow-all ACL exists",
			unlocked: false,
			acls: []darwinACLInfo{{
				authorizations: []string{"ACLAuthorizationDecrypt"},
				allowAllApps:   true,
			}},
			want: AccessMayPrompt,
		},
		{
			name:     "unlocked with empty ACL list prompts",
			unlocked: true,
			acls:     nil,
			want:     AccessMayPrompt,
		},
		{
			name:     "unlocked with allow-all decrypt ACL is silent",
			unlocked: true,
			acls: []darwinACLInfo{{
				authorizations: []string{"ACLAuthorizationDecrypt"},
				allowAllApps:   true,
			}},
			want: AccessSilent,
		},
		{
			name:     "unlocked with trusted security binary decrypt ACL is silent",
			unlocked: true,
			acls: []darwinACLInfo{{
				authorizations:  []string{"ACLAuthorizationDecrypt"},
				trustedAppPaths: []string{darwinSecurityBinaryPath},
			}},
			want: AccessSilent,
		},
		{
			name:     "unlocked with ACLAuthorizationAny and trusted security binary is silent",
			unlocked: true,
			acls: []darwinACLInfo{{
				authorizations:  []string{"ACLAuthorizationAny"},
				trustedAppPaths: []string{darwinSecurityBinaryPath},
			}},
			want: AccessSilent,
		},
		{
			name:     "unlocked with unrelated authorization only prompts",
			unlocked: true,
			acls: []darwinACLInfo{{
				authorizations: []string{"ACLAuthorizationExportClear"},
				allowAllApps:   true,
			}},
			want: AccessMayPrompt,
		},
		{
			name:     "unlocked with unrelated trusted app path prompts",
			unlocked: true,
			acls: []darwinACLInfo{{
				authorizations:  []string{"ACLAuthorizationDecrypt"},
				trustedAppPaths: []string{"/Applications/Other.app"},
			}},
			want: AccessMayPrompt,
		},
		{
			name:     "unlocked with require-passphrase prompt selector prompts",
			unlocked: true,
			acls: []darwinACLInfo{{
				authorizations:  []string{"ACLAuthorizationDecrypt"},
				trustedAppPaths: []string{darwinSecurityBinaryPath},
				promptSelector:  kSecKeychainPromptRequirePassphase,
			}},
			want: AccessMayPrompt,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tc.want, evaluateDarwinKeychainACL(tc.unlocked, tc.acls))
		})
	}

	assert.Equal(t, "/usr/bin/security", parseDarwinTrustedAppPath([]byte("/usr/bin/security\x00")))
	assert.Equal(t, "/usr/bin/security", parseDarwinTrustedAppPath([]byte("/usr/bin/security")))
	assert.Empty(t, parseDarwinTrustedAppPath([]byte{0}))
	assert.Empty(t, parseDarwinTrustedAppPath(nil))
}

// TestFakeDarwinSecurityHelper is re-executed by fake macOS /usr/bin/security
// wrapper scripts to emulate Apple's security CLI faithfully across all 256
// byte values (including NUL, CR, LF, backslashes, quotes, and non-ASCII).
func TestFakeDarwinSecurityHelper(t *testing.T) {
	dir := os.Getenv("LEAPMUX_FAKE_SECURITY_DIR")
	if dir == "" {
		return
	}
	var args []string
	for i, arg := range os.Args {
		if arg == "--" {
			args = os.Args[i+1:]
			break
		}
	}
	os.Exit(runFakeDarwinSecurity(dir, args))
}

func runFakeDarwinSecurity(dir string, args []string) int {
	argvLog := filepath.Join(dir, "argv.log")
	storeFile := filepath.Join(dir, "store.bin")
	if f, err := os.OpenFile(argvLog, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600); err == nil {
		_, _ = fmt.Fprintln(f, strings.Join(args, " "))
		_ = f.Close()
	}
	if len(args) == 0 {
		return 2
	}
	switch args[0] {
	case "-i":
		raw, err := io.ReadAll(os.Stdin)
		if err != nil {
			_, _ = fmt.Fprintln(os.Stderr, err)
			return 1
		}
		line := strings.TrimRight(string(raw), "\r\n")
		tokens, ok := tokenizeSecurityInteractiveLine(line)
		if !ok || len(tokens) == 0 || tokens[0] != "add-generic-password" {
			_, _ = fmt.Fprintln(os.Stderr, "security: unknown interactive command")
			return 1
		}
		var secret []byte
		hasSecret := false
		for i := 1; i < len(tokens); i++ {
			switch tokens[i] {
			case "-U":
			case "-s", "-a", "-l":
				if i+1 >= len(tokens) {
					_, _ = fmt.Fprintln(os.Stderr, "Usage: add-generic-password")
					return 2
				}
				i++
			case "-X":
				if i+1 >= len(tokens) {
					// Real `/usr/bin/security -i` exits 2 when `-X` has no argument.
					_, _ = fmt.Fprintln(os.Stderr, "Usage: add-generic-password")
					return 2
				}
				i++
				decoded, decErr := hex.DecodeString(tokens[i])
				if decErr != nil {
					_, _ = fmt.Fprintln(os.Stderr, "security: invalid hex password")
					return 1
				}
				secret = decoded
				hasSecret = true
			case "-w":
				if i+1 >= len(tokens) {
					_, _ = fmt.Fprintln(os.Stderr, "Usage: add-generic-password")
					return 2
				}
				i++
				secret = []byte(tokens[i])
				hasSecret = true
			default:
				_, _ = fmt.Fprintf(os.Stderr, "security: unexpected token %q\n", tokens[i])
				return 2
			}
		}
		if !hasSecret {
			_, _ = fmt.Fprintln(os.Stderr, "Usage: add-generic-password")
			return 2
		}
		if err := os.WriteFile(storeFile, secret, 0o600); err != nil {
			_, _ = fmt.Fprintln(os.Stderr, err)
			return 1
		}
		return 0

	case "find-generic-password":
		data, err := os.ReadFile(storeFile)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				_, _ = fmt.Fprintln(os.Stderr, "security: SecKeychainSearchCopyNext: The specified item could not be found in the keychain.")
				return darwinSecurityErrItemNotFound
			}
			_, _ = fmt.Fprintln(os.Stderr, err)
			return 1
		}
		flagW, flagG := false, false
		for _, a := range args[1:] {
			switch a {
			case "-w":
				flagW = true
			case "-g":
				flagG = true
			}
		}
		if flagW {
			if isAllDarwinPrintableASCII(data, true) {
				_, _ = os.Stdout.Write(data)
				_, _ = os.Stdout.Write([]byte{'\n'})
			} else {
				_, _ = fmt.Fprintf(os.Stdout, "%s\n", hex.EncodeToString(data))
			}
			return 0
		}
		if flagG {
			_, _ = fmt.Fprint(os.Stdout, "keychain: \"/Users/test/Library/Keychains/login.keychain-db\"\nclass: \"genp\"\n")
			_, _ = fmt.Fprint(os.Stderr, "password: ")
			switch {
			case len(data) == 0:
				_, _ = os.Stderr.Write([]byte{'\n'})
			case isAllDarwinPrintableASCII(data, false):
				_, _ = os.Stderr.Write([]byte{'"'})
				_, _ = os.Stderr.Write(data)
				_, _ = os.Stderr.Write([]byte{'"', '\n'})
			default:
				_, _ = fmt.Fprintf(os.Stderr, "0x%s ", strings.ToUpper(hex.EncodeToString(data)))
				if hasPrintableASCII(data) {
					_, _ = os.Stderr.Write([]byte{' ', '"'})
					for _, b := range data {
						if b >= 0x20 && b <= 0x7e && b != '\\' {
							_, _ = os.Stderr.Write([]byte{b})
						} else {
							_, _ = fmt.Fprintf(os.Stderr, "\\%03o", b)
						}
					}
					_, _ = os.Stderr.Write([]byte{'"'})
				}
				_, _ = os.Stderr.Write([]byte{'\n'})
			}
			return 0
		}
		return 2

	case "delete-generic-password":
		if _, err := os.Stat(storeFile); errors.Is(err, os.ErrNotExist) {
			return darwinSecurityErrItemNotFound
		}
		if err := os.Remove(storeFile); err != nil {
			return 1
		}
		return 0
	}
	return 2
}

func tokenizeSecurityInteractiveLine(line string) ([]string, bool) {
	var tokens []string
	i := 0
	for i < len(line) {
		for i < len(line) && (line[i] == ' ' || line[i] == '\t') {
			i++
		}
		if i >= len(line) {
			break
		}
		if line[i] == '"' {
			i++
			start := i
			for i < len(line) && line[i] != '"' {
				i++
			}
			if i >= len(line) {
				return nil, false
			}
			tokens = append(tokens, line[start:i])
			i++
			continue
		}
		start := i
		for i < len(line) && line[i] != ' ' && line[i] != '\t' {
			i++
		}
		tokens = append(tokens, line[start:i])
	}
	return tokens, true
}

func isAllDarwinPrintableASCII(data []byte, allowBackslash bool) bool {
	for _, b := range data {
		if b < 0x20 || b > 0x7e || (!allowBackslash && b == '\\') {
			return false
		}
	}
	return true
}

func hasPrintableASCII(data []byte) bool {
	for _, b := range data {
		if b >= 0x20 && b <= 0x7e && b != '\\' {
			return true
		}
	}
	return false
}

func writeFakeDarwinSecurity(t *testing.T, dir string) (binPath, argvLog string) {
	t.Helper()
	exe, err := os.Executable()
	require.NoError(t, err)
	binPath = filepath.Join(dir, "security")
	argvLog = filepath.Join(dir, "argv.log")
	script := fmt.Sprintf("#!/bin/sh\nLEAPMUX_FAKE_SECURITY_DIR=%s exec %s -test.run='^TestFakeDarwinSecurityHelper$' -- \"$@\"\n",
		shellquote.POSIX.Quote(dir), shellquote.POSIX.Quote(exe))
	testutil.WriteExecutable(t, binPath, script)
	return binPath, argvLog
}

func TestDarwinSecurityInteractiveCommandEmptySecret(t *testing.T) {
	t.Parallel()

	cmdLine, err := formatDarwinSecurityAddCommand(Key{
		Service: "LeapMux SSH Credentials",
		Account: "pwd-v1:empty",
		Label:   "prod",
	}, []byte{})
	require.NoError(t, err)
	assert.Equal(t,
		`add-generic-password -U -s "LeapMux SSH Credentials" -a "pwd-v1:empty" -l "prod" -w ""`+"\n",
		string(cmdLine),
	)
}

func TestDarwinRawByteRoundTrip(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell fake executables do not run on Windows")
	}
	t.Parallel()

	cases := []struct {
		name   string
		secret []byte
	}{
		{"empty secret", []byte{}},
		{"plain ASCII", []byte("lmx-b64-v1:c2VjcmV0LXZhbHVl")},
		{"trailing carriage return", []byte("abc\r")},
		{"multiple trailing carriage returns", []byte("abc\r\r")},
		{"trailing newline", []byte("abc\n")},
		{"trailing CRLF", []byte("abc\r\n")},
		{"embedded newline", []byte("line1\nline2")},
		{"non-ASCII UTF-8", []byte("päss 日本語 🔐")},
		{"literal lowercase hex string deadbeef", []byte("deadbeef")},
		{"literal hex string 616263", []byte("616263")},
		{"literal hex string matching a-LF-b", []byte("610a62")},
		{"literal 0x-prefixed string", []byte("0xDEADBEEF")},
		{"raw bytes matching deadbeef", []byte{0xde, 0xad, 0xbe, 0xef}},
		{"raw NUL and high bytes", []byte{0x00, 0x01, 0x7f, 0x80, 0xff}},
		{"quotes and backslash", []byte(`a"b\c`)},
		{"single double quote", []byte(`"`)},
		{"leading and trailing spaces", []byte("  spaced  ")},
		{"tab character", []byte("a\tb")},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			fakeBin, argvLog := writeFakeDarwinSecurity(t, dir)
			key := Key{Service: "LeapMux SSH Credentials", Account: "acct", Label: "lbl"}

			require.NoError(t, darwinSetWithBinary(t.Context(), fakeBin, key, tc.secret))
			got, found, err := darwinGetWithBinary(t.Context(), fakeBin, key)
			require.NoError(t, err)
			require.True(t, found, "stored entry must be found")
			assert.Equal(t, tc.secret, got)

			loggedArgv, err := os.ReadFile(argvLog)
			require.NoError(t, err)
			if len(tc.secret) > 0 {
				assert.NotContains(t, string(loggedArgv), hex.EncodeToString(tc.secret))
			}
		})
	}
}

func TestWindowsCredBlobSizeLimit(t *testing.T) {
	t.Parallel()

	assert.Equal(t, 2560, windowsCredBlobMaxSizeBytes)
	assert.NoError(t, validateWindowsCredBlobSize(0))
	assert.NoError(t, validateWindowsCredBlobSize(2560))
	assert.Error(t, validateWindowsCredBlobSize(2561))
}

func TestParseDarwinSecurityPasswordEdgeCases(t *testing.T) {
	t.Parallel()

	t.Run("ignores preceding diagnostic lines", func(t *testing.T) {
		t.Parallel()
		got, err := parseDarwinSecurityPassword([]byte("security: warning: sample\npassword: \"ok\"\n"))
		require.NoError(t, err)
		assert.Equal(t, []byte("ok"), got)
	})

	t.Run("accepts hex without trailing space", func(t *testing.T) {
		t.Parallel()
		got, err := parseDarwinSecurityPassword([]byte("password: 0xDEADBEEF\n"))
		require.NoError(t, err)
		assert.Equal(t, []byte{0xde, 0xad, 0xbe, 0xef}, got)
	})

	t.Run("does not echo interactive stderr on darwinSetWithBinary error", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("POSIX shell fake executables do not run on Windows")
		}
		t.Parallel()
		dir := t.TempDir()
		fakeBin := filepath.Join(dir, "security")
		testutil.WriteExecutable(t, fakeBin, "#!/bin/sh\necho 'security: unknown command \"736563726574\"' >&2\nexit 0\n")
		err := darwinSetWithBinary(t.Context(), fakeBin, Key{Service: "svc", Account: "acct"}, []byte("secret"))
		require.Error(t, err)
		assert.NotContains(t, err.Error(), "736563726574")
	})

	for name, bad := range map[string][]byte{
		"missing password prefix": []byte("something else\n"),
		"unterminated quote":      []byte("password: \"unterminated\n"),
		"single quote char only":  []byte("password: \"\n"),
		"empty hex after 0x":      []byte("password: 0x \n"),
		"odd length hex":          []byte("password: 0xABC \n"),
		"non-hex bytes":           []byte("password: 0xZZZZ \n"),
		"bare unquoted word":      []byte("password: deadbeef\n"),
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			_, err := parseDarwinSecurityPassword(bad)
			assert.Error(t, err)
		})
	}
}

func TestLinuxProbeAccess(t *testing.T) {
	t.Parallel()

	key := Key{Service: "svc", Account: "acct"}
	search := func(unlocked, locked []string, err error) linuxSecretSearch {
		return func(context.Context, map[string]string) ([]string, []string, error) {
			return unlocked, locked, err
		}
	}

	cases := []struct {
		name     string
		unlocked []string
		locked   []string
		err      error
		want     AccessState
	}{
		{"an unlocked item reads silently", []string{"/item/1"}, nil, nil, AccessSilent},
		// secret-tool lookup reads the first unlocked match and unlocks
		// nothing, so a locked duplicate does not prompt.
		{"an unlocked item wins over a locked duplicate", []string{"/item/1"}, []string{"/item/2"}, nil, AccessSilent},
		{"an item only in a locked collection may prompt", nil, []string{"/item/2"}, nil, AccessMayPrompt},
		{"no matching item is not found", nil, nil, nil, AccessNotFound},
		{"a failed search may prompt", nil, nil, errors.New("no session bus"), AccessMayPrompt},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := linuxProbeAccessWith(t.Context(), key, search(tc.unlocked, tc.locked, tc.err))
			assert.Equal(t, tc.want, got)
		})
	}

	t.Run("searches the attributes that secret-tool lookup uses", func(t *testing.T) {
		t.Parallel()
		var got map[string]string
		record := func(_ context.Context, attrs map[string]string) ([]string, []string, error) {
			got = attrs
			return nil, nil, nil
		}
		linuxProbeAccessWith(t.Context(), Key{Service: "zcode", Account: "user", LinuxAccountAttr: "username"}, record)
		assert.Equal(t, map[string]string{"service": "zcode", "username": "user"}, got)
	})
}

func TestLinuxSessionBusAddress(t *testing.T) {
	t.Parallel()

	getuid := func() int { return 1000 }
	statOK := func(string) (os.FileInfo, error) { return nil, nil }
	statMissing := func(string) (os.FileInfo, error) { return nil, os.ErrNotExist }
	env := func(value string) func(string) string {
		return func(name string) string {
			if name == "DBUS_SESSION_BUS_ADDRESS" {
				return value
			}
			return ""
		}
	}

	t.Run("prefers the address in the environment", func(t *testing.T) {
		t.Parallel()
		got := linuxSessionBusAddress(env(" unix:path=/tmp/custom-bus "), getuid, statMissing)
		assert.Equal(t, "unix:path=/tmp/custom-bus", got)
	})

	t.Run("falls back to the systemd user bus socket", func(t *testing.T) {
		t.Parallel()
		var statted string
		stat := func(name string) (os.FileInfo, error) {
			statted = name
			return statOK(name)
		}
		got := linuxSessionBusAddress(env(""), getuid, stat)
		assert.Equal(t, "unix:path=/run/user/1000/bus", got)
		assert.Equal(t, "/run/user/1000/bus", statted)
	})

	t.Run("returns empty when no session bus exists", func(t *testing.T) {
		t.Parallel()
		assert.Empty(t, linuxSessionBusAddress(env(""), getuid, statMissing))
	})
}
