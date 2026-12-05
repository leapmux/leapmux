package browser

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/coder/quartz"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/util/testutil"
	cdpconn "github.com/leapmux/leapmux/internal/worker/browser/cdp"
)

func TestFilterBrowserEnvKeepsOnlyTheAllowlist(t *testing.T) {
	t.Parallel()
	environ := []string{
		"PATH=/usr/bin",
		"LC_ALL=C.UTF-8",
		"FONTCONFIG_PATH=/etc/fonts",
		"LEAPMUX_CONTROL_SOCK=/run/s",
		"HTTPS_PROXY=http://proxy:3128",
		"SystemRoot=C:\\Windows",
		"LOCALAPPDATA=C:\\Users\\a\\AppData\\Local",
		// An entry without a value, one without a name, and one without "=".
		"HOME=",
		"=C:=C:\\",
		"NOEQUALS",
		// A prefix only counts at the start of the name.
		"XLC_ALL=C",
	}
	assert.Equal(t, []string{"PATH=/usr/bin", "LC_ALL=C.UTF-8", "FONTCONFIG_PATH=/etc/fonts", "HOME="},
		filterBrowserEnv(environ, false), "a Unix browser gets no Windows variable")
	assert.Equal(t, []string{
		"PATH=/usr/bin", "LC_ALL=C.UTF-8", "FONTCONFIG_PATH=/etc/fonts",
		"SystemRoot=C:\\Windows", "LOCALAPPDATA=C:\\Users\\a\\AppData\\Local", "HOME=",
	}, filterBrowserEnv(environ, true), "a Windows name matches in any case")
	for _, windows := range []bool{false, true} {
		assert.Equal(t, []string{}, filterBrowserEnv(nil, windows))
		assert.Equal(t, []string{}, filterBrowserEnv([]string{"UNRELATED=example"}, windows))
	}
	mixedCase := []string{"Path=C:\\Programs", "lc_all=C.UTF-8", "fontconfig_path=fonts"}
	assert.Equal(t, mixedCase, filterBrowserEnv(mixedCase, true))
	assert.Empty(t, filterBrowserEnv(mixedCase, false), "POSIX environment names are case-sensitive")
}

func TestTailBufferKeepsTheLastBytes(t *testing.T) {
	t.Parallel()
	b := newTailBuffer(8)
	n, err := b.Write([]byte("0123"))
	require.NoError(t, err)
	assert.Equal(t, 4, n)
	assert.Equal(t, "0123", b.String())

	n, err = b.Write([]byte("456789"))
	require.NoError(t, err)
	assert.Equal(t, 6, n, "a write reports every byte, also the ones that it drops")
	assert.Equal(t, "23456789", b.String())

	n, err = b.Write([]byte("a write longer than the limit"))
	require.NoError(t, err)
	assert.Equal(t, len("a write longer than the limit"), n)
	assert.Equal(t, "he limit", b.String())

	empty := newTailBuffer(0)
	n, err = empty.Write([]byte("abc"))
	require.NoError(t, err)
	assert.Equal(t, 3, n)
	assert.Empty(t, empty.String(), "a buffer of no bytes keeps nothing")
}

func TestTailBufferTakesConcurrentWrites(t *testing.T) {
	t.Parallel()
	b := newTailBuffer(64)
	var wg sync.WaitGroup
	for range 16 {
		wg.Go(func() {
			for range 100 {
				_, _ = b.Write([]byte("x"))
			}
		})
	}
	wg.Wait()
	assert.Equal(t, strings.Repeat("x", 64), b.String())
}

func TestLastLines(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		text string
		n    int
		want string
	}{
		{"a\nb\nc\n", 2, "b | c"},
		{"a\nb\nc", 3, "a | b | c"},
		{"a\nb", 8, "a | b"},
		{"only\n\n\n", 8, "only"},
		{"", 8, ""},
	} {
		assert.Equal(t, tc.want, lastLines(tc.text, tc.n), "%q, %d", tc.text, tc.n)
	}
}

func TestStartFailureQuotesTheLastLinesOfTheOutput(t *testing.T) {
	t.Parallel()
	cfg := processConfig{exe: Executable{Path: "/opt/chrome/chrome"}}
	proc := &browserProcess{stderr: newTailBuffer(stderrTailBytes)}
	for i := 1; i <= 10; i++ {
		_, _ = proc.stderr.Write([]byte("line " + strconv.Itoa(i) + "\n"))
	}
	err := startFailure(cfg, proc, errExitedBeforeAnswer)
	var unavailable *UnavailableError
	require.ErrorAs(t, err, &unavailable)
	assert.Equal(t, "The browser /opt/chrome/chrome did not start: the browser exited before it answered. "+
		"Its last output: line 3 | line 4 | line 5 | line 6 | line 7 | line 8 | line 9 | line 10", unavailable.Reason)
	assert.Equal(t, unavailable.Reason, err.Error())
	require.ErrorIs(t, err, errExitedBeforeAnswer, "the window mode reads the cause through the error")

	// A browser that printed nothing, or only blank lines, has no output to
	// quote.
	for _, output := range []string{"", "  \n\n"} {
		quiet := &browserProcess{stderr: newTailBuffer(stderrTailBytes)}
		_, _ = quiet.stderr.Write([]byte(output))
		err = startFailure(cfg, quiet, context.DeadlineExceeded)
		require.ErrorAs(t, err, &unavailable)
		assert.Equal(t, "The browser /opt/chrome/chrome did not start: context deadline exceeded.", unavailable.Reason, "output %q", output)
		require.ErrorIs(t, err, context.DeadlineExceeded)
		assert.NotErrorIs(t, err, errExitedBeforeAnswer)
	}
}

// runDirEntries lists the run directories under dataDir; none when the run
// directory itself is absent.
func runDirEntries(t *testing.T, dataDir string) []string {
	t.Helper()
	entries, err := os.ReadDir(RunDir(dataDir))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	require.NoError(t, err)
	var names []string
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	return names
}

// A browser that exits before its first answer fails the start with the last
// lines that it printed, and leaves no run directory.
func TestStartBrowserExplainsABrowserThatExits(t *testing.T) {
	t.Parallel()
	dataDir := t.TempDir()
	var stderr []string
	for i := 1; i <= 10; i++ {
		stderr = append(stderr, "fatal "+strconv.Itoa(i))
	}
	writeFakeBehavior(t, dataDir, fakeBehavior{Mode: "exit-at-start", Stderr: strings.Join(stderr, "\n")})
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	exe := testBinary(t)
	_, err := startBrowser(ctx, processConfig{exe: Executable{Path: exe}, dataDir: dataDir})
	require.ErrorIs(t, err, errExitedBeforeAnswer)
	var unavailable *UnavailableError
	require.ErrorAs(t, err, &unavailable)
	assert.Contains(t, unavailable.Reason, "The browser "+exe+" did not start")
	// The quote ends with the fake's last lines, unless a test binary built
	// with -cover adds its warning about GOCOVERDIR at exit, after them.
	// TestStartFailureQuotesTheLastLinesOfTheOutput pins the exact lines.
	_, quoted, found := strings.Cut(unavailable.Reason, "Its last output: ")
	require.True(t, found, unavailable.Reason)
	lines := strings.Split(quoted, " | ")
	assert.Len(t, lines, 8, "only the last eight lines are quoted: %q", quoted)
	assert.Contains(t, quoted, "fatal 9 | fatal 10")
	assert.NotContains(t, lines, "fatal 2")
	assert.Empty(t, runDirEntries(t, dataDir), "a failed start removes its run directory")
}

// A profile's start that fails keeps the profile's directory, which holds the
// user's sign-ins, and makes no run directory.
func TestStartBrowserOfAProfileThatFailsKeepsItsDirectory(t *testing.T) {
	t.Parallel()
	dataDir := t.TempDir()
	writeFakeBehavior(t, dataDir, fakeBehavior{Mode: "exit-at-start", Stderr: "no display"})
	profileDir := filepath.Join(ProfilesDir(dataDir), "work")
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	_, err := startBrowser(ctx, processConfig{exe: Executable{Path: testBinary(t)}, dataDir: dataDir, profileDir: profileDir, proxyServer: "socks5://127.0.0.1:1"})
	require.ErrorIs(t, err, errExitedBeforeAnswer)
	assert.DirExists(t, profileDir)
	assert.NoDirExists(t, RunDir(dataDir))
}

func TestStartBrowserOfAMissingExecutableLeavesNothing(t *testing.T) {
	t.Parallel()
	dataDir := t.TempDir()
	missing := filepath.Join(t.TempDir(), "absent-chrome")
	_, err := startBrowser(t.Context(), processConfig{exe: Executable{Path: missing}, dataDir: dataDir})
	require.ErrorContains(t, err, "start the browser "+missing)
	assert.Empty(t, runDirEntries(t, dataDir), "the run directory of a start that failed is removed")
}

func TestStartBrowserRefusesADataDirectoryItCannotCreate(t *testing.T) {
	t.Parallel()
	file := filepath.Join(t.TempDir(), "file")
	require.NoError(t, os.WriteFile(file, []byte("x"), 0o600))
	_, err := startBrowser(t.Context(), processConfig{exe: Executable{Path: testBinary(t)}, dataDir: file})
	require.ErrorContains(t, err, "create the browser's user data directory")
}

// A browser that runs but never answers fails the start at its timeout. The
// cause is the timeout, not an exit, so the window mode does not start it
// again headless.
func TestStartBrowserGivesUpOnABrowserThatNeverAnswers(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("the silent browser is a shell script")
	}
	silent := filepath.Join(t.TempDir(), "silent-chrome")
	testutil.WriteExecutable(t, silent, "#!/bin/sh\nexec sleep 600\n")
	dataDir := t.TempDir()
	// The timeout ends the wait; the browser never answers, so its length
	// decides nothing.
	_, err := startBrowser(t.Context(), processConfig{exe: Executable{Path: silent}, dataDir: dataDir, startTimeout: 100 * time.Millisecond})
	require.ErrorIs(t, err, context.DeadlineExceeded)
	assert.NotErrorIs(t, err, errExitedBeforeAnswer)
	var unavailable *UnavailableError
	require.ErrorAs(t, err, &unavailable)
	assert.Contains(t, unavailable.Reason, "did not start: context deadline exceeded")
	assert.Empty(t, runDirEntries(t, dataDir))
}

// A stop waits for the browser's exit for the smaller of closeGrace and the
// caller's budget; a budget of zero or less means closeGrace.
func TestBrowserProcessStopWaitsTheGraceThatTheBudgetAllows(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		budget time.Duration
		grace  time.Duration
	}{
		{0, closeGrace},
		{-time.Second, closeGrace},
		{time.Millisecond, time.Millisecond},
		{closeGrace - time.Second, closeGrace - time.Second},
		{closeGrace, closeGrace},
		{time.Hour, closeGrace},
	} {
		t.Run(tc.budget.String(), func(t *testing.T) {
			t.Parallel()
			clock := testutil.NewQuartzMock(t)
			ctx := testutil.DeadlineContext(t)
			server := newFakeCDPServer()
			server.ignoreClose = true
			closeReceived := make(chan struct{})
			var receivedOnce sync.Once
			server.observe("Browser.close", func(json.RawMessage) {
				receivedOnce.Do(func() { close(closeReceived) })
			})
			proc := inProcessBrowser(t, server, clock)
			proc.runDir = filepath.Join(t.TempDir(), "run")
			require.NoError(t, os.MkdirAll(proc.runDir, 0o700))
			refused := "socks5://" + proc.refuse.Addr().String()
			trap := clock.Trap().NewTimer("browser", "close")
			defer trap.Close()

			stopped := make(chan struct{})
			go func() {
				proc.stop(tc.budget)
				close(stopped)
			}()
			call := trap.MustWait(ctx)
			assert.Equal(t, tc.grace, call.Duration)
			call.MustRelease(ctx)
			select {
			case <-closeReceived:
			case <-ctx.Done():
				t.Fatal("Chromium did not receive Browser.close")
			}
			select {
			case <-stopped:
				t.Fatal("the stop did not wait for the browser that ignored Browser.close")
			default:
			}
			clock.Advance(tc.grace).MustWait(ctx)
			select {
			case <-stopped:
			case <-ctx.Done():
				t.Fatal("the stop did not end after its grace")
			}
			<-proc.conn.Done()
			assert.NoDirExists(t, proc.runDir, "the run directory goes even when the browser ignored the close")
			requirePortRefuses(t, refused)
			assert.Len(t, server.callLog("Browser.close"), 1)
		})
	}
}

// A browser that exits at Browser.close ends the stop at once, without the
// grace. Each later stop or kill releases nothing again.
func TestBrowserProcessStopsOnce(t *testing.T) {
	t.Parallel()
	clock := testutil.NewQuartzMock(t)
	ctx := testutil.DeadlineContext(t)
	server := newFakeCDPServer()
	proc := inProcessBrowser(t, server, clock)

	stopped := make(chan struct{})
	go func() {
		proc.stop(time.Minute)
		close(stopped)
	}()
	select {
	case <-stopped:
	case <-ctx.Done():
		t.Fatal("the stop waited for its grace although the browser exited")
	}
	<-proc.exited
	assert.Equal(t, 1, server.called("Browser.close"))

	// A second release would remove this directory.
	proc.runDir = filepath.Join(t.TempDir(), "run")
	require.NoError(t, os.MkdirAll(proc.runDir, 0o700))
	proc.stop(time.Minute)
	proc.kill()
	assert.DirExists(t, proc.runDir, "a later stop or kill releases nothing")
}

// A kill ends the browser without Browser.close.
func TestBrowserProcessKillSendsNoClose(t *testing.T) {
	t.Parallel()
	server := newFakeCDPServer()
	proc := inProcessBrowser(t, server, nil)
	refused := "socks5://" + proc.refuse.Addr().String()
	proc.kill()
	<-proc.conn.Done()
	<-proc.exited
	assert.Zero(t, server.called("Browser.close"))
	requirePortRefuses(t, refused)
}

func TestBrowserProcessStopKeepsGraceAfterControlPipeEnds(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		reader, peer := io.Pipe()
		conn := cdpconn.NewConn(reader, discardBrowserCommands{})
		exited := make(chan struct{})
		proc := &browserProcess{conn: conn, clock: quartz.NewReal(), exited: exited}
		stopped := make(chan struct{})
		go func() {
			proc.stop(closeGrace)
			close(stopped)
		}()
		synctest.Wait()
		require.NoError(t, peer.Close())
		<-conn.Done()
		joined := make(chan struct{})
		go func() {
			proc.stop(closeGrace)
			close(joined)
		}()
		synctest.Wait()
		for _, waiter := range []<-chan struct{}{stopped, joined} {
			select {
			case <-waiter:
				t.Error("a stop ended when the control pipe closed before the process exited")
			default:
			}
		}
		close(exited)
		<-stopped
		<-joined
	})
}

type discardBrowserCommands struct{}

func (discardBrowserCommands) Write(p []byte) (int, error) { return len(p), nil }
func (discardBrowserCommands) Close() error                { return nil }

func TestStartBrowserPreservesAProtocolError(t *testing.T) {
	t.Parallel()
	dataDir := t.TempDir()
	writeFakeBehavior(t, dataDir, fakeBehavior{Mode: "reject-version"})
	_, err := startBrowser(testutil.DeadlineContext(t), processConfig{
		exe: Executable{Path: testBinary(t)}, dataDir: dataDir,
	})
	var protocolError *cdpconn.Error
	require.ErrorAs(t, err, &protocolError)
	assert.Equal(t, "version query refused", protocolError.Message)
	assert.NotErrorIs(t, err, errExitedBeforeAnswer)
	assert.Empty(t, runDirEntries(t, dataDir))
}
