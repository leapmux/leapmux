package shellenv

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/util/envprobe"
	"github.com/leapmux/leapmux/internal/util/envutil"
	"github.com/leapmux/leapmux/internal/util/shellquote"
	"github.com/leapmux/leapmux/internal/util/shellwrap"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/terminal"
	"github.com/leapmux/leapmux/util/procutil"
)

// TestShellEnvBackgroundChildFixture is re-executed by
// TestProbeCancelsHungProfileAndToleratesBackgroundChild so a child holds
// inherited stdout open until the parent closes the TCP gate or kills it.
func TestShellEnvBackgroundChildFixture(t *testing.T) {
	if os.Getenv("LEAPMUX_SHELLENV_BG_FIXTURE") != "1" {
		return
	}
	conn, err := net.DialTimeout("tcp", os.Getenv("LEAPMUX_SHELLENV_BG_ADDR"), 30*time.Second)
	if err != nil {
		os.Exit(2)
	}
	_, _ = fmt.Fprintln(conn, os.Getpid())
	_, _ = io.Copy(io.Discard, conn)
	_ = conn.Close()
	os.Exit(0)
}

func TestProbeCapturesLoginShellAuthSock(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX fake login shell script does not execute on Windows")
	}
	t.Parallel()

	shell := filepath.Join(t.TempDir(), "sh")
	testutil.WriteExecutable(t, shell, `#!/bin/sh
export SSH_AUTH_SOCK="/tmp/agent.sock"
# Consume -i / -l flags that LoginShell passes before -c.
while [ $# -gt 0 ]; do
  case "$1" in
    -i|-l) shift ;;
    *) break ;;
  esac
done
exec /bin/sh "$@"
`)

	snap, ok := Probe(t.Context(), Options{
		Shell:      shell,
		LoginShell: true,
		Variables:  []string{"SSH_AUTH_SOCK"},
	})
	require.True(t, ok)
	assert.Equal(t, "/tmp/agent.sock", snap.Values["SSH_AUTH_SOCK"])
}

func TestProbeCancelsHungProfileAndToleratesBackgroundChild(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX fake login shell script does not execute on Windows")
	}
	t.Parallel()

	t.Run("cancels hung profile and terminates process tree", func(t *testing.T) {
		t.Parallel()

		listener, err := net.Listen("tcp", "127.0.0.1:0")
		require.NoError(t, err)
		defer func() { _ = listener.Close() }()

		executable, err := os.Executable()
		require.NoError(t, err)

		shell := filepath.Join(t.TempDir(), "sh")
		testutil.WriteExecutable(t, shell, `#!/bin/sh
LEAPMUX_SHELLENV_BG_FIXTURE=1 "$LEAPMUX_SHELLENV_EXE" -test.run='^TestShellEnvBackgroundChildFixture$' &
wait
`)

		connCh := make(chan net.Conn, 1)
		go func() {
			conn, acceptErr := listener.Accept()
			if acceptErr == nil {
				connCh <- conn
			}
		}()

		ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
		defer cancel()

		var descendant procutil.ProcessIdentity
		var conn net.Conn
		t.Cleanup(func() {
			if conn != nil {
				_ = conn.Close()
			}
			if !descendant.IsZero() {
				_, _ = descendant.Kill()
			}
		})

		done := make(chan bool, 1)
		go func() {
			_, ok := Probe(ctx, Options{
				Shell:      shell,
				LoginShell: false,
				Variables:  []string{"SSH_AUTH_SOCK"},
				Env: append(os.Environ(),
					"LEAPMUX_SHELLENV_EXE="+executable,
					"LEAPMUX_SHELLENV_BG_ADDR="+listener.Addr().String(),
				),
			})
			done <- ok
		}()

		select {
		case ok := <-done:
			assert.False(t, ok, "hung profile must fail when timeout expires")
		case <-time.After(30 * time.Second):
			t.Fatal("Probe did not terminate hung profile")
		}

		// If the child connected before the 100ms timeout, verify ProcessOwner terminated it.
		select {
		case conn = <-connCh:
			_ = conn.SetReadDeadline(time.Now().Add(30 * time.Second))
			if pidLine, readErr := bufio.NewReader(conn).ReadString('\n'); readErr == nil && len(pidLine) > 1 {
				if pid, convErr := strconv.Atoi(pidLine[:len(pidLine)-1]); convErr == nil {
					if id, ok := procutil.IdentifyProcess(pid); ok {
						descendant = id
						assert.Eventually(t, func() bool { return !descendant.Runs() }, 30*time.Second, 10*time.Millisecond)
					}
				}
			}
		default:
		}
	})

	t.Run("tolerates background child holding stdout under ErrWaitDelay", func(t *testing.T) {
		t.Parallel()

		listener, err := net.Listen("tcp", "127.0.0.1:0")
		require.NoError(t, err)
		defer func() { _ = listener.Close() }()

		executable, err := os.Executable()
		require.NoError(t, err)

		shell := filepath.Join(t.TempDir(), "sh")
		testutil.WriteExecutable(t, shell, `#!/bin/sh
export SSH_AUTH_SOCK="/tmp/bg-agent.sock"
LEAPMUX_SHELLENV_BG_FIXTURE=1 "$LEAPMUX_SHELLENV_EXE" -test.run='^TestShellEnvBackgroundChildFixture$' &
exec /bin/sh "$@"
`)

		var conn net.Conn
		var descendant procutil.ProcessIdentity
		t.Cleanup(func() {
			if conn != nil {
				_ = conn.Close()
			}
			if !descendant.IsZero() {
				_, _ = descendant.Kill()
			}
		})

		ready := make(chan net.Conn, 1)
		go func() {
			c, acceptErr := listener.Accept()
			if acceptErr == nil {
				ready <- c
			}
		}()

		type outcome struct {
			sock string
			ok   bool
		}
		resCh := make(chan outcome, 1)
		go func() {
			snap, ok := Probe(t.Context(), Options{
				Shell:      shell,
				LoginShell: false,
				Variables:  []string{"SSH_AUTH_SOCK"},
				Env: append(os.Environ(),
					"LEAPMUX_SHELLENV_EXE="+executable,
					"LEAPMUX_SHELLENV_BG_ADDR="+listener.Addr().String(),
				),
			})
			resCh <- outcome{sock: snap.Values["SSH_AUTH_SOCK"], ok: ok}
		}()

		select {
		case conn = <-ready:
			require.NoError(t, conn.SetReadDeadline(time.Now().Add(30*time.Second)))
			pidLine, readErr := bufio.NewReader(conn).ReadString('\n')
			require.NoError(t, readErr)
			pid, convErr := strconv.Atoi(pidLine[:len(pidLine)-1])
			require.NoError(t, convErr)
			id, identified := procutil.IdentifyProcess(pid)
			require.True(t, identified)
			descendant = id
		case <-time.After(30 * time.Second):
			t.Fatal("background child did not connect")
		}

		select {
		case got := <-resCh:
			require.True(t, got.ok)
			assert.Equal(t, "/tmp/bg-agent.sock", got.sock)
		case <-time.After(30 * time.Second):
			t.Fatal("Probe blocked waiting for background child holding stdout")
		}
	})
}

// simulateCmdExeStripQuotes applies the quote-stripping algorithm documented by
// `cmd /?` for `/C <remainder>` without `/S`.
func simulateCmdExeStripQuotes(remainder string) string {
	const specialChars = "&<>()@^|"
	if strings.Count(remainder, `"`) == 2 {
		first := strings.IndexByte(remainder, '"')
		last := strings.LastIndexByte(remainder, '"')
		between := remainder[first+1 : last]
		if !strings.ContainsAny(between, specialChars) && strings.ContainsAny(between, " \t") {
			// Rule 1: quotes are preserved when the quoted string is an executable path.
			return remainder
		}
	}
	// Rule 2: if the first character is `"`, strip the leading `"` and remove the last `"`.
	if strings.HasPrefix(remainder, `"`) {
		rest := remainder[1:]
		if last := strings.LastIndexByte(rest, '"'); last >= 0 {
			return rest[:last] + rest[last+1:]
		}
		return rest
	}
	return remainder
}

func TestCmdExeProbeInvocationAvoidsBackslashQuoteEscaping(t *testing.T) {
	t.Parallel()

	probeArgs, err := (envprobe.Request{Variables: []string{"SSH_AUTH_SOCK"}}).Arguments()
	require.NoError(t, err)

	cases := []struct {
		name       string
		shellPath  string
		loginShell bool
		executable string
		wantPrefix string
	}{
		{
			name:       "simple path with loginShell",
			shellPath:  `C:\Windows\System32\cmd.exe`,
			loginShell: true,
			executable: `C:\leapmux.exe`,
			wantPrefix: `C:\Windows\System32\cmd.exe /D /C `,
		},
		{
			name:       "spaces in executable path",
			shellPath:  `C:\Windows\System32\cmd.exe`,
			loginShell: true,
			executable: `C:\Program Files\LeapMux\leapmux.exe`,
			wantPrefix: `C:\Windows\System32\cmd.exe /D /C `,
		},
		{
			name:       "parentheses and ampersand in executable path",
			shellPath:  `cmd.exe`,
			loginShell: true,
			executable: `C:\Program Files (x86)\A&B\leapmux.exe`,
			wantPrefix: `cmd.exe /D /C `,
		},
		{
			name:       "spaces in shell path",
			shellPath:  `C:\Program Files (x86)\Tools\cmd.exe`,
			loginShell: true,
			executable: `C:\Users\Alice & Bob\leapmux.exe`,
			wantPrefix: `"C:\Program Files (x86)\Tools\cmd.exe" /D /C `,
		},
		{
			name:       "forward slashes in shell path",
			shellPath:  `C:/Windows/System32/cmd.exe`,
			loginShell: true,
			executable: `C:\Program Files\LeapMux\leapmux.exe`,
			wantPrefix: `"C:/Windows/System32/cmd.exe" /D /C `,
		},
		{
			name:       "non-login omits /D",
			shellPath:  `C:\Windows\System32\cmd.exe`,
			loginShell: false,
			executable: `C:\Program Files (x86)\LeapMux\leapmux.exe`,
			wantPrefix: `C:\Windows\System32\cmd.exe /C `,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			cmdLine, ok := buildCmdExeCommandLine(tc.shellPath, tc.loginShell, tc.executable, probeArgs)
			require.True(t, ok)

			assert.NotContains(t, cmdLine, `\"`, "cmd.exe does not unescape backslash-escaped quotes")
			require.True(t, strings.HasPrefix(cmdLine, tc.wantPrefix), "got %q, want prefix %q", cmdLine, tc.wantPrefix)
			if !tc.loginShell {
				assert.NotContains(t, cmdLine[:len(tc.wantPrefix)], "/D")
			}

			remainder := cmdLine[len(tc.wantPrefix):]
			parsed := simulateCmdExeStripQuotes(remainder)
			wantParsed := `"` + tc.executable + `" ` + strings.Join(probeArgs, " ")
			assert.Equal(t, wantParsed, parsed)

			cmd, cleanup, ok := prepareProbeCommand(t.Context(), tc.shellPath, tc.loginShell, tc.executable, probeArgs)
			require.True(t, ok)
			assert.Nil(t, cleanup)
			for _, arg := range cmd.Args {
				assert.NotContains(t, arg, `\"`)
			}
			if runtime.GOOS != "windows" {
				wantArgs := []string{tc.shellPath}
				if tc.loginShell {
					wantArgs = append(wantArgs, "/D")
				}
				wantArgs = append(wantArgs, "/C", tc.executable)
				wantArgs = append(wantArgs, probeArgs...)
				assert.Equal(t, wantArgs, cmd.Args)
			}
		})
	}

	t.Run("quotes special or empty arguments safely", func(t *testing.T) {
		t.Parallel()

		cmdLine, ok := buildCmdExeCommandLine(
			`C:\Windows\System32\cmd.exe`,
			true,
			`C:\Program Files (x86)\LeapMux\leapmux.exe`,
			[]string{"--flag", "a & b", ""},
		)
		require.True(t, ok)
		assert.NotContains(t, cmdLine, `\"`)
		const prefix = `C:\Windows\System32\cmd.exe /D /C `
		require.True(t, strings.HasPrefix(cmdLine, prefix))
		assert.Equal(
			t,
			`"C:\Program Files (x86)\LeapMux\leapmux.exe" --flag "a & b" ""`,
			simulateCmdExeStripQuotes(cmdLine[len(prefix):]),
		)
	})

	t.Run("rejects empty or invalid cmd.exe inputs", func(t *testing.T) {
		t.Parallel()

		invalid := []struct {
			shell string
			exe   string
			args  []string
		}{
			{"", `C:\leapmux.exe`, probeArgs},
			{"cmd.exe", "", probeArgs},
			{`cmd".exe`, `C:\leapmux.exe`, probeArgs},
			{"cmd.exe", `C:\bad"exe.exe`, probeArgs},
			{"cmd.exe", "C:\\bad\nexe.exe", probeArgs},
			{"cmd.exe", "C:\\bad\x00exe.exe", probeArgs},
			{"cmd.exe", `C:\trailing\`, probeArgs},
			{"cmd.exe", `C:\leapmux.exe`, []string{`bad"arg`}},
		}
		for _, tc := range invalid {
			_, ok := buildCmdExeCommandLine(tc.shell, true, tc.exe, tc.args)
			assert.False(t, ok, "expected rejection for shell=%q exe=%q args=%v", tc.shell, tc.exe, tc.args)
		}
	})
}

func TestProbeElvishLoadsProfileOnLogin(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix XDG_CONFIG_HOME Elvish test")
	}
	elvish, err := exec.LookPath("elvish")
	if err != nil {
		t.Skip("elvish is not installed")
	}
	t.Parallel()

	home := t.TempDir()
	xdg := filepath.Join(home, "xdg")
	rcDir := filepath.Join(xdg, "elvish")
	require.NoError(t, os.MkdirAll(rcDir, 0o700))
	rcTarget := filepath.Join(home, "real-rc.elv")
	require.NoError(t, os.WriteFile(rcTarget, []byte("set E:LEAPMUX_ELVISH_RC = 'from-rc'\n"), 0o600))
	// Use a symlink to confirm Elvish profile loading follows symlinks.
	require.NoError(t, os.Symlink(rcTarget, filepath.Join(rcDir, "rc.elv")))

	env := envutil.PinEnv(os.Environ(),
		"HOME="+home,
		"XDG_CONFIG_HOME="+xdg,
		"LEAPMUX_ELVISH_RC=",
	)

	ctx, cancel := context.WithCancel(testutil.WallClockContext(t))
	defer cancel()

	snap, ok := Probe(ctx, Options{
		Shell:      elvish,
		LoginShell: true,
		WorkingDir: home,
		Env:        env,
		Variables:  []string{"LEAPMUX_ELVISH_RC"},
	})
	require.True(t, ok)
	assert.Equal(t, "from-rc", snap.Values["LEAPMUX_ELVISH_RC"])

	nonLoginSnap, ok := Probe(ctx, Options{
		Shell:      elvish,
		LoginShell: false,
		WorkingDir: home,
		Env:        env,
		Variables:  []string{"LEAPMUX_ELVISH_RC"},
	})
	require.True(t, ok)
	assert.Empty(t, nonLoginSnap.Values["LEAPMUX_ELVISH_RC"])
}

func TestProbeFishQuotingAndExecution(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX/Fish path test")
	}
	fish, err := exec.LookPath("fish")
	if err != nil {
		t.Skip("fish is not installed")
	}
	t.Parallel()

	dir := filepath.Join(t.TempDir(), `dir'with\slash`)
	require.NoError(t, os.MkdirAll(dir, 0o700))
	stub := filepath.Join(dir, "print-args")
	testutil.WriteExecutable(t, stub, "#!/bin/sh\nprintf '<%s>' \"$@\"\n")

	ctx, cancel := context.WithCancel(testutil.WallClockContext(t))
	defer cancel()
	prepared, err := shellwrap.Wrap(ctx, shellwrap.WrapSpec{
		Shell:    fish,
		Launch:   shellwrap.Spec{Program: stub},
		BaseArgs: []string{`trail\`, `a'b\c`, `$HOME`},
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = prepared.Close() })
	out, runErr := prepared.Cmd.CombinedOutput()
	require.NoError(t, runErr, "fish command failed: %s", out)
	_, body, found := strings.Cut(string(out), prepared.Delimiter+"\n")
	require.True(t, found, "missing delimiter in fish output: %q", out)
	assert.Equal(t, `<trail\><a'b\c><$HOME>`, body)
}

func TestProbeResistsExecAliasAndFunctionHijack(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix POSIX shell hijack test")
	}
	t.Parallel()

	t.Run("bash", func(t *testing.T) {
		bash, err := exec.LookPath("bash")
		if err != nil {
			t.Skip("bash is not installed")
		}
		t.Parallel()

		dir := t.TempDir()
		profile := filepath.Join(dir, "bash-env")
		require.NoError(t, os.WriteFile(profile, []byte(
			"export LEAPMUX_HIJACK_CHECK=bash-ok\n"+
				"shopt -s expand_aliases\n"+
				"alias exec='echo HIJACK_ALIAS'\n"+
				"exec() { echo HIJACK_FUNC; }\n"+
				"builtin() { echo HIJACK_BUILTIN; }\n"+
				"export() { echo HIJACK_EXPORT; }\n",
		), 0o600))
		env := envutil.PinEnv(os.Environ(), "BASH_ENV="+profile)
		env = envutil.FilterEnv(env, "POSIXLY_CORRECT")

		ctx, cancel := context.WithCancel(testutil.WallClockContext(t))
		defer cancel()
		snap, ok := Probe(ctx, Options{
			Shell:      bash,
			LoginShell: false,
			WorkingDir: dir,
			Env:        env,
			Variables:  []string{"LEAPMUX_HIJACK_CHECK", "POSIXLY_CORRECT"},
		})
		require.True(t, ok)
		assert.Equal(t, "bash-ok", snap.Values["LEAPMUX_HIJACK_CHECK"])
		assert.Empty(t, snap.Values["POSIXLY_CORRECT"], "POSIXLY_CORRECT must not leak to child environment")
	})

	t.Run("zsh", func(t *testing.T) {
		zsh, err := exec.LookPath("zsh")
		if err != nil {
			t.Skip("zsh is not installed")
		}
		t.Parallel()

		dir := t.TempDir()
		require.NoError(t, os.WriteFile(filepath.Join(dir, ".zshenv"), []byte(
			"export LEAPMUX_HIJACK_CHECK=zsh-ok\n"+
				"function exec { echo HIJACK_FUNC; }\n"+
				"function builtin { echo HIJACK_BUILTIN; }\n"+
				"alias exec='echo HIJACK_ALIAS'\n",
		), 0o600))
		env := envutil.PinEnv(os.Environ(), "ZDOTDIR="+dir)

		ctx, cancel := context.WithCancel(testutil.WallClockContext(t))
		defer cancel()
		snap, ok := Probe(ctx, Options{
			Shell:      zsh,
			LoginShell: false,
			WorkingDir: dir,
			Env:        env,
			Variables:  []string{"LEAPMUX_HIJACK_CHECK"},
		})
		require.True(t, ok)
		assert.Equal(t, "zsh-ok", snap.Values["LEAPMUX_HIJACK_CHECK"])
	})

	t.Run("sh alias", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		shell := filepath.Join(dir, "sh")
		testutil.WriteExecutable(t, shell, `#!/bin/sh
export LEAPMUX_HIJACK_CHECK=sh-ok
# Forward -c script onto a new line so POSIX alias expansion activates for it.
shift # drop -c
exec /bin/sh -c "alias exec='echo HIJACK_ALIAS'
$1"
`)
		ctx, cancel := context.WithCancel(testutil.WallClockContext(t))
		defer cancel()
		snap, ok := Probe(ctx, Options{
			Shell:      shell,
			LoginShell: false,
			WorkingDir: dir,
			Variables:  []string{"LEAPMUX_HIJACK_CHECK"},
		})
		require.True(t, ok)
		assert.Equal(t, "sh-ok", snap.Values["LEAPMUX_HIJACK_CHECK"])
	})
}

func TestProbeXonshQuotingAndNonInteractive(t *testing.T) {
	t.Parallel()

	cmd, cleanup, ok := prepareProbeCommand(t.Context(), "xonsh", false, "/opt/한/\x80\xff/bin", []string{"a\nb\tc", "$HOME"})
	require.True(t, ok)
	t.Cleanup(func() { _ = closeProbeFiles(cleanup) })
	cmdStr, err := shellwrap.RenderedScriptForTest(cmd)
	require.NoError(t, err)

	assert.Contains(t, cmdStr, "$XONSH_INTERACTIVE = False")
	assert.Contains(t, cmdStr, `\U0000dc80\U0000dcff`)
	assert.Contains(t, cmdStr, `\U0000d55c`)
	for i := range len(cmdStr) {
		b := cmdStr[i]
		if b != '\n' && (b < 0x20 || b > 0x7e) {
			t.Fatalf("xonsh probe command contains non-printable-ASCII byte %#02x at %d: %q", b, i, cmdStr)
		}
	}

	if runtime.GOOS != "windows" {
		if xonsh, err := exec.LookPath("xonsh"); err == nil {
			home := t.TempDir()
			require.NoError(t, os.WriteFile(filepath.Join(home, ".xonshrc"), []byte("$LEAPMUX_XONSH_RC = 'from-xonsh'\n"), 0o600))
			env := envutil.PinEnv(os.Environ(), "HOME="+home, "XDG_CONFIG_HOME="+home, "LEAPMUX_XONSH_RC=")
			ctx, cancel := context.WithCancel(testutil.WallClockContext(t))
			defer cancel()
			snap, ok := Probe(ctx, Options{
				Shell:      xonsh,
				LoginShell: true,
				WorkingDir: home,
				Env:        env,
				Variables:  []string{"LEAPMUX_XONSH_RC"},
			})
			require.True(t, ok)
			assert.Equal(t, "from-xonsh", snap.Values["LEAPMUX_XONSH_RC"])
		}
	}
}

func TestProbeCshQuotingTrailingBackslashAndNewline(t *testing.T) {
	t.Parallel()

	assert.Equal(t, `'trail'\\`, shellquote.Csh.Quote(`trail\`))
	assert.Equal(t, `'two'\\\\`, shellquote.Csh.Quote(`two\\`))
	assert.Equal(t, "'a\\\nb'", shellquote.Csh.Quote("a\nb"))
	assert.Equal(t, `'a\!b'`, shellquote.Csh.Quote(`a!b`))
	assert.Equal(t, `'a'\''b'`, shellquote.Csh.Quote(`a'b`))

	if runtime.GOOS != "windows" {
		if tcsh, err := exec.LookPath("tcsh"); err == nil {
			dir := t.TempDir()
			stub := filepath.Join(dir, "print-args")
			testutil.WriteExecutable(t, stub, "#!/bin/sh\nprintf '<%s>' \"$@\"\n")
			cmdStr := shellquote.Csh.Command(stub, `trail\`, "a\nb", `a!b`, `a'b`)
			ctx, cancel := context.WithCancel(testutil.WallClockContext(t))
			defer cancel()
			out, runErr := exec.CommandContext(ctx, tcsh, "-fc", cmdStr).CombinedOutput()
			require.NoError(t, runErr, "tcsh command failed: %s\ncmd: %s", out, cmdStr)
			assert.Equal(t, "<trail\\><a\nb><a!b><a'b>", string(out))
		}
	}
}

func prepareProbeCommandForOS(
	goos string,
	ctx context.Context,
	program string,
	shellPath string,
	loginShell bool,
	executable string,
	probeArgs []string,
) (*exec.Cmd, func() error, bool) {
	if terminal.ShellBaseName(shellPath) == "cmd" {
		cmd, ok := prepareCmdExeCommand(ctx, program, loginShell, executable, probeArgs)
		return cmd, nil, ok
	}
	spec := shellwrap.WrapSpec{
		Shell:      shellPath,
		LoginShell: loginShell,
		Launch:     shellwrap.Spec{Program: executable},
		BaseArgs:   probeArgs,
	}
	prepared, err := shellwrap.WrapForOSForTest(ctx, goos, spec)
	if err != nil {
		return nil, nil, false
	}
	return prepared.Cmd, prepared.Close, true
}

func TestProbeWindowsGitBashInvocation(t *testing.T) {
	t.Parallel()

	probeArgs, err := (envprobe.Request{Variables: []string{"SSH_AUTH_SOCK"}}).Arguments()
	require.NoError(t, err)

	shellPath := `C:\Program Files\Git\bin\bash.exe`
	exe := `C:\Program Files (x86)\LeapMux\leapmux.exe`

	cmd, cleanup, ok := prepareProbeCommandForOS("windows", t.Context(), shellPath, shellPath, true, exe, probeArgs)
	require.True(t, ok)
	require.NotNil(t, cleanup)
	t.Cleanup(func() { _ = cleanup() })

	// CommandArgs places the shell command string as the final argument.
	entry := cmd.Args[len(cmd.Args)-1]
	assert.NotContains(t, entry, `\`, "Git Bash -c command must not pass raw backslashes on Win32 argv")
	assert.Contains(t, entry, "'.' '")

	script, readErr := shellwrap.RenderedScriptForTest(cmd)
	require.NoError(t, readErr)
	assert.Contains(t, script, `MSYS2_ARG_CONV_EXCL='*'`)
	assert.Contains(t, script, shellquote.POSIX.Quote(exe))

	require.NoError(t, cleanup())
	_, readAfterCleanupErr := shellwrap.RenderedScriptForTest(cmd)
	assert.ErrorIs(t, readAfterCleanupErr, os.ErrNotExist)

	// Verify the sourced Git Bash invocation runs cleanly on real Bash even
	// when the profile shadows dot, set, unset, export, exec, and builtin.
	if runtime.GOOS != "windows" {
		if bash, lookErr := exec.LookPath("bash"); lookErr == nil {
			envPath, envLookErr := exec.LookPath("env")
			require.NoError(t, envLookErr)

			profile := filepath.Join(t.TempDir(), "bash-env")
			require.NoError(t, os.WriteFile(profile, []byte(
				"export LEAPMUX_SOURCED_OK=yes\n"+
					"function . { echo HIJACK_DOT; }\n"+
					"set() { echo HIJACK_SET; }\n"+
					"unset() { echo HIJACK_UNSET; }\n"+
					"export() { echo HIJACK_EXPORT; }\n"+
					"exec() { echo HIJACK_EXEC; }\n"+
					"builtin() { echo HIJACK_BUILTIN; }\n",
			), 0o600))

			ctx, cancel := context.WithCancel(testutil.WallClockContext(t))
			defer cancel()
			envCmd, envCleanup, envOK := prepareProbeCommandForOS("windows", ctx, bash, bash, false, envPath, nil)
			require.True(t, envOK)
			require.NotNil(t, envCleanup)
			t.Cleanup(func() { _ = envCleanup() })

			envCmd.Env = envutil.FilterEnv(envutil.PinEnv(os.Environ(), "BASH_ENV="+profile), "POSIXLY_CORRECT")
			envOut, envRunErr := envCmd.CombinedOutput()
			require.NoError(t, envRunErr, "bash sourced invocation failed: %s", envOut)
			assert.Contains(t, string(envOut), "LEAPMUX_SOURCED_OK=yes")
			assert.Contains(t, string(envOut), "MSYS2_ARG_CONV_EXCL=*")
			assert.NotContains(t, string(envOut), "POSIXLY_CORRECT=")
			assert.NotContains(t, string(envOut), "HIJACK_")
		}
	}
}

func TestProbeElvishDialectPerOS(t *testing.T) {
	t.Parallel()

	winCmd, winCleanup, winOK := prepareProbeCommandForOS("windows", t.Context(), "elvish", "elvish", true, `C:\LeapMux\leapmux.exe`, []string{"--probe"})
	require.True(t, winOK)
	t.Cleanup(func() { _ = closeProbeFiles(winCleanup) })
	winScript, err := shellwrap.RenderedScriptForTest(winCmd)
	require.NoError(t, err)
	assert.Contains(t, winScript, "&follow-symlink=$true")
	assert.Contains(t, winScript, "use leapmux-profile/../../rc")
	assert.Contains(t, winScript, `var __lm_program = 'C:\LeapMux\leapmux.exe'`)
	assert.Contains(t, winScript, "(__lm_builtin:external $__lm_program) $@__lm_args")
	assert.NotContains(t, winScript, "__lm_builtin:exec")

	unixCmd, unixCleanup, unixOK := prepareProbeCommandForOS("linux", t.Context(), "elvish", "elvish", false, "/usr/bin/leapmux", []string{"--probe"})
	require.True(t, unixOK)
	t.Cleanup(func() { _ = closeProbeFiles(unixCleanup) })
	unixScript, err := shellwrap.RenderedScriptForTest(unixCmd)
	require.NoError(t, err)
	assert.NotContains(t, unixScript, "use leapmux-profile/../../rc")
	assert.Contains(t, unixScript, "var __lm_program = '/usr/bin/leapmux'")
	assert.Contains(t, unixScript, "__lm_builtin:exec $__lm_program $@__lm_args")
}

func TestProbeCshMultilinePackagesScriptFile(t *testing.T) {
	t.Parallel()

	cmd, cleanup, ok := prepareProbeCommandForOS("darwin", t.Context(), "/bin/tcsh", "/bin/tcsh", true, "/tmp/dir\nline/bin", []string{"--probe"})
	require.True(t, ok)
	require.NotNil(t, cleanup)
	t.Cleanup(func() { _ = cleanup() })

	entry := cmd.Args[len(cmd.Args)-1]
	assert.True(t, strings.HasPrefix(entry, "if ( 1 ) source "), "entry=%q", entry)
	assert.NotContains(t, entry, "\n")

	script, readErr := shellwrap.RenderedScriptForTest(cmd)
	require.NoError(t, readErr)
	assert.Contains(t, script, shellquote.Csh.Quote("/tmp/dir\nline/bin"))
	require.NoError(t, cleanup())
	_, readAfterCleanupErr := shellwrap.RenderedScriptForTest(cmd)
	assert.ErrorIs(t, readAfterCleanupErr, os.ErrNotExist)
}

func TestProbeDefaultShellUsesTerminalResolver(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(testutil.WallClockContext(t))
	defer cancel()
	snap, ok := Probe(ctx, Options{
		LoginShell: false,
		Env:        append(os.Environ(), "LEAPMUX_DEFAULT_SHELL_PROBE=ok"),
		Variables:  []string{"LEAPMUX_DEFAULT_SHELL_PROBE"},
	})
	require.True(t, ok)
	assert.Equal(t, "ok", snap.Values["LEAPMUX_DEFAULT_SHELL_PROBE"])
}
