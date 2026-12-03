package oskeyring

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"unicode/utf16"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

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
		storeFile := filepath.Join(dir, "store.txt")
		argvLog := filepath.Join(dir, "argv.log")
		fakeBin := filepath.Join(dir, "security")

		// POSIX-portable hex decoder (macOS BSD awk lacks strtonum).
		script := `#!/bin/sh
set -eu
printf '%s\n' "$*" >> "` + argvLog + `"
case "${1:-}" in
  -i)
    line=$(cat)
    case "$line" in
      add-generic-password*)
        hexval=$(printf '%s\n' "$line" | sed -n 's/.* -X \([0-9a-fA-F]*\)$/\1/p')
        printf '%s' "$hexval" > "` + storeFile + `"
        exit 0
        ;;
    esac
    echo "unexpected command: $line" >&2
    exit 1
    ;;
  find-generic-password)
    if [ ! -f "` + storeFile + `" ]; then
      exit 44
    fi
    hexval=$(cat "` + storeFile + `")
    i=1
    len=${#hexval}
    while [ "$i" -le "$len" ]; do
      pair=$(printf '%s' "$hexval" | cut -c "$i-$((i+1))")
      oct=$(printf '%03o' "0x$pair")
      printf "\\$oct"
      i=$((i + 2))
    done
    printf '\n'
    exit 0
    ;;
  delete-generic-password)
    if [ ! -f "` + storeFile + `" ]; then
      exit 44
    fi
    rm -f "` + storeFile + `"
    exit 0
    ;;
esac
exit 2
`
		testutil.WriteExecutable(t, fakeBin, script)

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
