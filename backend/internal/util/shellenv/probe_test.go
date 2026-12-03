package shellenv

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/util/envprobe"
	"github.com/leapmux/leapmux/internal/util/testutil"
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

	shell := filepath.Join(t.TempDir(), "zsh")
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
			_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
			if pidLine, readErr := bufio.NewReader(conn).ReadString('\n'); readErr == nil && len(pidLine) > 1 {
				if pid, convErr := strconv.Atoi(pidLine[:len(pidLine)-1]); convErr == nil {
					if id, ok := procutil.IdentifyProcess(pid); ok {
						descendant = id
						assert.Eventually(t, func() bool { return !descendant.Runs() }, 10*time.Second, 10*time.Millisecond)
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

			cmd, ok := prepareProbeCommand(t.Context(), tc.shellPath, tc.loginShell, tc.executable, probeArgs)
			require.True(t, ok)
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
