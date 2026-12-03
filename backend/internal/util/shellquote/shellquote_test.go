package shellquote

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestForOS(t *testing.T) {
	assert.Equal(t, PowerShell, ForOS("windows"))
	for _, goos := range []string{"darwin", "linux", "freebsd", ""} {
		assert.Equal(t, POSIX, ForOS(goos), goos)
	}
}

// Quote quotes every value, a literal one too, so a generated script never
// depends on which characters a shell reads literally.
func TestQuote(t *testing.T) {
	for _, tc := range []struct {
		value, posix, powerShell, nu, elvish, fish, csh string
	}{
		{
			value: "hello", posix: "'hello'", powerShell: "'hello'",
			nu: `"hello"`, elvish: "'hello'", fish: "'hello'", csh: "'hello'",
		},
		{
			value: "", posix: "''", powerShell: "''",
			nu: `""`, elvish: "''", fish: "''", csh: "''",
		},
		{
			value: "it's", posix: `'it'\''s'`, powerShell: "'it''s'",
			nu: `"it's"`, elvish: "'it''s'", fish: `'it\'s'`, csh: `'it'\''s'`,
		},
		{
			value: `say "hi"`, posix: `'say "hi"'`, powerShell: `'say "hi"'`,
			nu: `"say \"hi\""`, elvish: `'say "hi"'`, fish: `'say "hi"'`, csh: `'say "hi"'`,
		},
		{
			value: "it\u2018s", posix: "'it\u2018s'", powerShell: "'it\u2018\u2018s'",
			nu: "\"it\u2018s\"", elvish: "'it\u2018s'", fish: "'it\u2018s'", csh: "'it\u2018s'",
		},
		{
			value: "\u201ait\u201b", posix: "'\u201ait\u201b'", powerShell: "'\u201a\u201ait\u201b\u201b'",
			nu: "\"\u201ait\u201b\"", elvish: "'\u201ait\u201b'", fish: "'\u201ait\u201b'", csh: "'\u201ait\u201b'",
		},
		{
			value: `C:\dir`, posix: `'C:\dir'`, powerShell: `'C:\dir'`,
			nu: `"C:\\dir"`, elvish: `'C:\dir'`, fish: `'C:\\dir'`, csh: `'C:\dir'`,
		},
		{
			value: `trail\`, posix: `'trail\'`, powerShell: `'trail\'`,
			nu: `"trail\\"`, elvish: `'trail\'`, fish: `'trail\\'`, csh: `'trail'\\`,
		},
		{
			value: `two\\`, posix: `'two\\'`, powerShell: `'two\\'`,
			nu: `"two\\\\"`, elvish: `'two\\'`, fish: `'two\\\\'`, csh: `'two'\\\\`,
		},
		{
			value: `\`, posix: `'\'`, powerShell: `'\'`,
			nu: `"\\"`, elvish: `'\'`, fish: `'\\'`, csh: `''\\`,
		},
		{
			value: `a\'b\`, posix: `'a\'\''b\'`, powerShell: `'a\''b\'`,
			nu: `"a\\'b\\"`, elvish: `'a\''b\'`, fish: `'a\\\'b\\'`, csh: `'a'\\\''b'\\`,
		},
		{
			value: "a!b", posix: "'a!b'", powerShell: "'a!b'",
			nu: `"a!b"`, elvish: "'a!b'", fish: "'a!b'", csh: `'a\!b'`,
		},
		{
			value: "a\nb", posix: "'a\nb'", powerShell: "'a\nb'",
			nu: "\"a\nb\"", elvish: "'a\nb'", fish: "'a\nb'", csh: "'a\\\nb'",
		},
		{
			value: "a\n'b!\\", posix: "'a\n'\\''b!\\'", powerShell: "'a\n''b!\\'",
			nu: "\"a\n'b!\\\\\"", elvish: "'a\n''b!\\'", fish: "'a\n\\'b!\\\\'", csh: "'a\\\n'\\''b\\!'\\\\",
		},
	} {
		assert.Equal(t, tc.posix, POSIX.Quote(tc.value), "POSIX %q", tc.value)
		assert.Equal(t, tc.powerShell, PowerShell.Quote(tc.value), "PowerShell %q", tc.value)
		assert.Equal(t, tc.nu, Nushell.Quote(tc.value), "Nushell %q", tc.value)
		assert.Equal(t, tc.elvish, Elvish.Quote(tc.value), "Elvish %q", tc.value)
		assert.Equal(t, tc.fish, Fish.Quote(tc.value), "Fish %q", tc.value)
		assert.Equal(t, tc.csh, Csh.Quote(tc.value), "Csh %q", tc.value)
	}
}

func TestArg(t *testing.T) {
	for _, tc := range []struct {
		name, value, posix, powerShell string
	}{
		{"a plain path", "/home/alice/.config/leapmux/hub", "/home/alice/.config/leapmux/hub", "/home/alice/.config/leapmux/hub"},
		{"a flag", "--data-dir", "--data-dir", "--data-dir"},
		{"an empty value", "", "''", "''"},
		{"a space", "/srv/my data", "'/srv/my data'", "'/srv/my data'"},
		{"an apostrophe", "/srv/alice's data", `'/srv/alice'\''s data'`, "'/srv/alice''s data'"},
		{"a typographic quote", "/srv/alice\u2019s", "'/srv/alice\u2019s'", "'/srv/alice\u2019\u2019s'"},
		{"a Windows path", `C:\Users\alice\leapmux`, `'C:\Users\alice\leapmux'`, `C:\Users\alice\leapmux`},
		{"a dollar sign", "/srv/$HOME", "'/srv/$HOME'", "'/srv/$HOME'"},
		{"a comma", "a,b", "a,b", "'a,b'"},
		{"a non-ASCII letter", "/srv/données", "'/srv/données'", "'/srv/données'"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.posix, POSIX.Arg(tc.value))
			assert.Equal(t, tc.powerShell, PowerShell.Arg(tc.value))
			// Nushell, Elvish, Fish, and Csh always quote via Quote and never
			// fall through to PowerShell's unquoted literal branch.
			for _, shell := range []Shell{Nushell, Elvish, Fish, Csh} {
				assert.Equal(t, shell.Quote(tc.value), shell.Arg(tc.value), "shell=%d value=%q", shell, tc.value)
			}
		})
	}
}

func TestCommand(t *testing.T) {
	assert.Equal(t, "leapmux hub start --data-dir '/srv/my data'",
		POSIX.Command("leapmux", "hub", "start", "--data-dir", "/srv/my data"))
	assert.Equal(t, "'/opt/my tools/leapmux' hub status",
		POSIX.Command("/opt/my tools/leapmux", "hub", "status"))
	assert.Equal(t, `C:\tools\leapmux.exe hub status`,
		PowerShell.Command(`C:\tools\leapmux.exe`, "hub", "status"),
		"an unquoted program runs without the call operator")
	assert.Equal(t, `& 'C:\Program Files\leapmux.exe' hub status --data-dir 'C:\my data'`,
		PowerShell.Command(`C:\Program Files\leapmux.exe`, "hub", "status", "--data-dir", `C:\my data`))
	assert.Equal(t, `^"/opt/my tools/leapmux" "hub" "say \"hi\""`,
		Nushell.Command("/opt/my tools/leapmux", "hub", `say "hi"`))
	assert.Equal(t, `^"leapmux" "status"`,
		Nushell.Command("leapmux", "status"))
	assert.Equal(t, `'/opt/it''s/leapmux' 'hub' 'a''b'`,
		Elvish.Command("/opt/it's/leapmux", "hub", "a'b"))
	assert.Equal(t, `'/opt/my\\tools/leapmux' 'hub' 'a\'b'`,
		Fish.Command(`/opt/my\tools/leapmux`, "hub", "a'b"))
	assert.Equal(t, `'/opt/my tools/leapmux' 'hub' 'a\!b' 'trail'\\`,
		Csh.Command("/opt/my tools/leapmux", "hub", "a!b", `trail\`))
}

// PythonString writes printable ASCII only, and each escape has a fixed
// length. A byte that is not valid UTF-8 becomes the surrogate that Python
// decodes the byte to, so a program receives the byte again.
func TestPythonString(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		value string
		want  string
	}{
		{"an empty string", "", `""`},
		{"plain text", "plain text", `"plain text"`},
		{"a quote", `a"b`, `"a\"b"`},
		{"an apostrophe", "a'b", `"a'b"`},
		{"a backslash", `a\b`, `"a\\b"`},
		{"text that spells an escape", `\x80 \U0000dc80`, `"\\x80 \\U0000dc80"`},
		{"xonsh syntax", "$HOME ${HOME} {a,b} @(x) !(y) $(z) `glob` ~ *", "\"$HOME ${HOME} {a,b} @(x) !(y) $(z) `glob` ~ *\""},
		{"a NUL", "\x00", `"\x00"`},
		{"control characters", "\t\n\r\x1b\x7f", `"\x09\x0a\x0d\x1b\x7f"`},
		{"a hex digit after a short escape", "\x012", `"\x012"`},
		{"characters outside ASCII", "é한😀", `"\U000000e9\U0000d55c\U0001f600"`},
		{"a hex digit after a long escape", "é1", `"\U000000e91"`},
		{"the character U+0080", "\u0080", `"\U00000080"`},
		{"the replacement character", "\ufffd", `"\U0000fffd"`},
		{"bytes that are not valid UTF-8", "a\x80\xffb", `"a\U0000dc80\U0000dcffb"`},
		{"a truncated sequence", "\xe2\x82", `"\U0000dce2\U0000dc82"`},
		{"an encoded surrogate", "\xed\xa0\x80", `"\U0000dced\U0000dca0\U0000dc80"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tc.want, PythonString(tc.value))
		})
	}
}

// A POSIX shell must read each rendered argument back as the original value.
func TestPOSIXArgRoundTripsThroughAShell(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows has no POSIX shell to read the arguments back")
	}
	shell, err := exec.LookPath("sh")
	require.NoError(t, err)
	values := []string{"", "plain", "/srv/my data", "alice's", "'", `back\slash`, "$HOME", "`date`", "a\nb", "tab\there", "*", "~", "!", "données"}
	words := make([]string, len(values))
	for i, value := range values {
		words[i] = POSIX.Arg(value)
	}
	output, err := exec.Command(shell, "-c", `printf '%s\0' `+strings.Join(words, " ")).Output()
	require.NoError(t, err)
	got := strings.Split(strings.TrimSuffix(string(output), "\x00"), "\x00")
	assert.Equal(t, values, got)
}

func TestDialectCommandRoundTripsThroughInstalledShells(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX printer fixture does not execute on Windows")
	}
	t.Parallel()

	stubDir := filepath.Join(t.TempDir(), "my tools")
	require.NoError(t, os.MkdirAll(stubDir, 0o700))
	stub := filepath.Join(stubDir, "print-null-args")
	testutil.WriteExecutable(t, stub, "#!/bin/sh\nprintf '%s\\0' \"$@\"\n")

	values := []string{
		"", "plain", "/srv/my data", "alice's", "'", `say "hi"`,
		`back\slash`, `trail\`, `two\\`, "$HOME", "`date`",
		"a\nb", "tab\there", "*", "~", "!", "données",
	}

	for _, tc := range []struct {
		name  string
		bin   string
		flags []string
		shell Shell
	}{
		{"nu", "nu", []string{"-c"}, Nushell},
		{"elvish", "elvish", []string{"-c"}, Elvish},
		{"fish", "fish", []string{"-c"}, Fish},
		{"tcsh", "tcsh", []string{"-fc"}, Csh},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			shellPath, err := exec.LookPath(tc.bin)
			if err != nil {
				t.Skipf("%s is not installed", tc.bin)
			}
			cmdLine := tc.shell.Command(stub, values...)
			ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
			defer cancel()
			args := append(append([]string{}, tc.flags...), cmdLine)
			output, runErr := exec.CommandContext(ctx, shellPath, args...).Output()
			require.NoError(t, runErr, "command failed for %s: %s", tc.name, cmdLine)
			got := strings.Split(strings.TrimSuffix(string(output), "\x00"), "\x00")
			assert.Equal(t, values, got)
		})
	}
}
