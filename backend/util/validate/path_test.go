package validate

import (
	"errors"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type sanitizeCase struct {
	name    string
	input   string
	homeDir string
	want    string
	wantErr error // if non-nil, SanitizePath must return this sentinel (via errors.Is)
}

func runSanitizeCases(t *testing.T, cases []sanitizeCase) {
	t.Helper()
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			got, err := SanitizePath(tt.input, tt.homeDir)
			if tt.wantErr != nil {
				assert.Error(t, err)
				assert.True(t, errors.Is(err, tt.wantErr),
					"expected error %v, got %v", tt.wantErr, err)
				assert.Equal(t, "", got)
				return
			}
			assert.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
}

// TestSanitizePath_Empty covers cases that behave identically on every OS.
// OS-specific cases live in path_unix_test.go and path_windows_test.go.
func TestSanitizePath_Empty(t *testing.T) {
	cases := []sanitizeCase{
		{name: "empty string", input: "", wantErr: ErrEmptyPath},
		{name: "whitespace only", input: "   ", wantErr: ErrEmptyPath},
		{name: "control chars only", input: "\x01\x02\x03", wantErr: ErrEmptyPath},
	}
	runSanitizeCases(t, cases)
}

// assertSanitizePathDropsInvalidBytes pins the repair of the growth that this
// package removed from the name rule and left standing here.
//
// `for range` over a Go string yields U+FFFD for an invalid byte, and U+FFFD
// is not a control character, so the old loop wrote its full 3-byte encoding
// and returned a path LONGER than the one it received. A path has no byte
// limit for that growth to overflow today, so this repairs the mechanism
// rather than a reported failure -- and it stops the next reader from copying
// the pattern out of this file.
//
// It takes `dir` and `home` because SanitizePath refuses a path that is not
// absolute, and the two platforms disagree about what absolute means: the
// POSIX form this used to hardcode is ErrNotAbsolute on Windows, which failed
// the whole test there over its fixture rather than over its subject. The
// per-OS callers live in path_unix_test.go and path_windows_test.go, which is
// where this file's other OS-dependent cases already are.
func assertSanitizePathDropsInvalidBytes(t *testing.T, dir, home string) {
	t.Helper()

	got, err := SanitizePath(dir+"a\xffb", home)
	require.NoError(t, err)
	assert.True(t, utf8.ValidString(got), "the result must be valid UTF-8")
	assert.NotContains(t, got, "�", "an invalid byte is dropped, not grown into a replacement character")

	// The result never grows. 10 invalid bytes used to become 30.
	in := dir + strings.Repeat("\xff", 10)
	got, err = SanitizePath(in, home)
	require.NoError(t, err)
	assert.LessOrEqual(t, len(got), len(in), "SanitizePath must never grow the path it is given")

	// A U+FFFD the caller sent deliberately decodes with size 3 and survives,
	// so the case above tells the two apart by the ENCODING and not the rune.
	got, err = SanitizePath(dir+"a�b", home)
	require.NoError(t, err)
	assert.Contains(t, got, "�")
}

func TestCheckWindowsTrailingDotOrSpace(t *testing.T) {
	t.Parallel()
	// UNC FQDN hostnames may legitimately end in a DNS root dot; stripping the
	// volume prefix prevents rejecting the host segment.
	assert.NoError(t, checkWindowsPath(
		`\\fileserver.corp.example.\share\repo`,
		`\\fileserver.corp.example.\share`,
	))
	// Extended-length paths opt out of Win32 trailing-character stripping.
	assert.NoError(t, checkWindowsPath(`\\?\C:\dir.\file `, `\\?\C:`))
	// Normal components and pre-Clean "." components stay clean.
	assert.NoError(t, checkWindowsPath(`C:\Users\alice\repo`, `C:`))
	assert.NoError(t, checkWindowsPath(`C:\Users\.\alice`, `C:`))

	// Device namespace and trailing spaces or dots on non-volume components are rejected.
	assert.ErrorIs(t, checkWindowsPath(`\\.\pipe\leapmux`, `\\.\pipe`), ErrReservedName)
	assert.ErrorIs(t, checkWindowsPath(`C:\Users\alice \repo`, `C:`), ErrTrailingDotOrSpace)
	assert.ErrorIs(t, checkWindowsPath(`C:\Users\alice\repo.`, `C:`), ErrTrailingDotOrSpace)
	assert.ErrorIs(t, checkWindowsPath(`\\fileserver.corp.example.\share\repo.`, `\\fileserver.corp.example.\share`), ErrTrailingDotOrSpace)
}

func TestIsReservedDeviceName(t *testing.T) {
	t.Parallel()
	reserved := []string{
		"CON", "con", "Con.txt", "CON.", "con .log",
		"PRN", "prn.pdf", "AUX", "aux .bin", "NUL", "nul.tar.gz",
		"CONIN$", "conin$", "CONIN$.txt", "CONOUT$", "conout$ .log",
		"COM0", "com0.txt", "COM1", "com9.log", "COM¹", "com²", "COM³.txt",
		"LPT0", "lpt0.txt", "LPT1", "lpt9.log", "LPT¹", "lpt²", "LPT³.doc",
	}
	for _, name := range reserved {
		assert.True(t, IsReservedDeviceName(name), "expected %q to be reserved", name)
	}
	allowed := []string{
		"", ".", "..", "   ",
		"CONSOLE", "CONIN", "CONOUT", "CONIN$$", "NULL", "AUX1", "PRN1",
		"COM", "COM10", "COMa", "COM⁴",
		"LPT", "LPT10", "LPTx", "LPT⁰",
		"normal.txt", "my-con.md", "_con",
	}
	for _, name := range allowed {
		assert.False(t, IsReservedDeviceName(name), "expected %q to be allowed", name)
	}
}
