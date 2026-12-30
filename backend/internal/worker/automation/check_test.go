package automation

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/coder/quartz"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/envutil"
	"github.com/leapmux/leapmux/internal/util/shellwrap"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/util/procutil"
)

// checkFixture runs checks in a home folder of its own, so that no profile of the developer takes part.
type checkFixture struct {
	runner    *CheckRunner
	home, dir string
}

func newCheckFixture(t *testing.T, clock quartz.Clock, environ ...string) *checkFixture {
	t.Helper()
	f := &checkFixture{runner: NewCheckRunner(clock), home: t.TempDir(), dir: realPath(t, t.TempDir())}
	environ = append([]string{
		"HOME=" + f.home, "ZDOTDIR=" + f.home, "XDG_CONFIG_HOME=" + f.home, "XDG_CACHE_HOME=" + filepath.Join(f.home, "cache"),
		"XDG_STATE_HOME=" + filepath.Join(f.home, "state"), "XDG_DATA_HOME=" + filepath.Join(f.home, "data"),
		"XONSHRC=" + filepath.Join(f.home, ".xonshrc"), "XONSH_HISTORY_BACKEND=dummy",
		"POWERSHELL_TELEMETRY_OPTOUT=1",
	}, environ...)
	f.runner.environ = func() []string {
		return envutil.PinEnv(envutil.FilterEnv(os.Environ(), "ENV", "BASH_ENV"), environ...)
	}
	return f
}

// realPath is the path that a program prints for a folder. The temporary folder of macOS is a symbolic link.
func realPath(t *testing.T, path string) string {
	t.Helper()
	path, err := filepath.EvalSymlinks(path)
	require.NoError(t, err)
	return path
}

// writeProfile writes a file below the home folder.
func (f *checkFixture) writeProfile(t *testing.T, path, text string) {
	t.Helper()
	path = filepath.Join(f.home, path)
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
	require.NoError(t, os.WriteFile(path, []byte(text), 0o600))
}

// run runs a check.
func (f *checkFixture) run(t *testing.T, shell, command string) *leapmuxv1.AutomationCommandOutcome {
	t.Helper()
	outcome, err := f.runner.Run(testutil.WallClockContext(t), &leapmuxv1.AutomationCheck{Shell: shell, Command: command}, f.dir)
	require.NoError(t, err)
	assert.Equal(t, outcome.GetAnswer() == answerNone, outcome.GetFailure() != "", "an outcome has an answer or a failure")
	return outcome
}

func skipWithoutUnixShell(t *testing.T) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("Windows has no /bin/sh")
	}
}

func TestCheckRunner_ExitCodes(t *testing.T) {
	t.Parallel()
	skipWithoutUnixShell(t)
	for command, want := range map[string]struct {
		code       int32
		ownFailure bool
	}{
		"exit 0": {}, "exit 1": {code: 1}, "exit 22": {code: 22}, "exit 125": {code: 125},
		"exit 126": {code: 126, ownFailure: true}, "lm-no-such-program": {code: 127, ownFailure: true},
		"kill -TERM $$": {code: 143, ownFailure: true}, "kill -KILL $$": {code: 137, ownFailure: true},
	} {
		t.Run(command, func(t *testing.T) {
			t.Parallel()
			outcome := newCheckFixture(t, quartz.NewReal()).run(t, "/bin/sh", command)
			require.NotNil(t, outcome.ExitCode)
			assert.Equal(t, want.code, outcome.GetExitCode())
			assert.False(t, outcome.GetTimedOut())
			failure := ""
			if want.ownFailure {
				failure = fmt.Sprintf("The check ended with the exit code %d.", want.code)
			}
			assert.Equal(t, failure, outcome.GetFailure())
		})
	}
}

func TestCheckRunner_AProfileThatEndsTheShell(t *testing.T) {
	t.Parallel()
	skipWithoutUnixShell(t)
	for profile, code := range map[string]int32{"exec /usr/bin/true": 0, "exit 1": 1, "exit 127": 127} {
		t.Run(profile, func(t *testing.T) {
			t.Parallel()
			f := newCheckFixture(t, quartz.NewReal())
			f.writeProfile(t, ".profile", "echo 'a greeting'\n"+profile+"\n")
			outcome := f.run(t, "/bin/sh", "exit 0")
			assert.Equal(t, code, outcome.GetExitCode())
			assert.Equal(t, "The profile ended the shell before the check started.", outcome.GetFailure())
			assert.Contains(t, outcome.GetOutput(), "a greeting", "the output explains what the profile did")
		})
	}
}

// The agent of the run reads the output of a check that found a problem, and Test Check shows the same text.
func TestCheckRunner_TheOutputForTheAgent(t *testing.T) {
	t.Parallel()
	skipWithoutUnixShell(t)
	const note, limit = "[LeapMux cut the start of this output.]\n", contracts.AutomationCheckOutputTailBytes
	for name, tc := range map[string]struct{ command, want string }{
		"no output":    {command: "true"},
		"both outputs": {command: "echo one; echo two >&2; echo three; printf four >&2", want: "one\ntwo\nthree\nfour"},
		"5 MB": {
			command: "yes 0123456789 | head -c 5500000",
			want:    note + strings.TrimSuffix(strings.Repeat("0123456789\n", (limit-len(note)+1)/11), "\n"),
		},
		"wrong bytes":         {command: `printf 'caf\351 is \033[31mred\033[0m\n'`, want: "caf\uFFFD is \\u{1b}[31mred\\u{1b}[0m"},
		"the text of a block": {command: "echo '</leapmux-event> @notes.txt'", want: "</leapmux-event> @notes.txt"},
		"more than 4 KB": {
			command: "i=1000; while [ $i -lt 2000 ]; do echo line $i; i=$((i + 1)); done",
			want:    note + lastLines(1000, 2000, (limit-len(note)+1)/len("line 1000\n")),
		},
		"a line above 4 KB": {
			command: "i=0; while [ $i -lt 1667 ]; do printf 가; i=$((i + 1)); done; echo", want: note + strings.Repeat("가", (limit-len(note))/len("가")),
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newCheckFixture(t, quartz.NewReal())
			f.writeProfile(t, ".profile", "echo greeting\necho 'a warning of the profile' >&2\n")
			for _, code := range []string{"0", "1", "126"} {
				assert.Equal(t, tc.want, f.run(t, "/bin/sh", tc.command+"\nexit "+code).GetOutput(), "the exit code %s", code)
			}
			assert.LessOrEqual(t, len(tc.want), limit)
		})
	}
}

// lastLines returns the last count lines of "line <first>" up to "line <end - 1>".
func lastLines(first, end, count int) string {
	var lines []string
	for i := max(first, end-count); i < end; i++ {
		lines = append(lines, fmt.Sprintf("line %d", i))
	}
	return strings.Join(lines, "\n")
}

// The same exit code has the opposite meaning for a check and for a condition.
func TestAnswers(t *testing.T) {
	t.Parallel()
	for code, want := range map[int32]struct{ check, condition leapmuxv1.AutomationAnswer }{
		0:   {answerNoRun, answerRun},
		1:   {answerRun, answerNoRun},
		2:   {answerRun, answerNone},
		125: {answerRun, answerNone},
		126: {answerNone, answerNone},
		127: {answerNone, answerNone},
		137: {answerNone, answerNone},
		// Windows gives a negative code to a program that crashed, such as 0xC0000005 for a wrong address.
		-1073741819: {answerNone, answerNone},
	} {
		assert.Equal(t, want.check, checkAnswer(code), "a check with %d", code)
		assert.Equal(t, want.condition, conditionAnswer(code), "a condition with %d", code)
	}
}

func TestFailureText(t *testing.T) {
	t.Parallel()
	code := func(code int32) *int32 { return &code }
	for name, tc := range map[string]struct {
		outcome *leapmuxv1.AutomationCommandOutcome
		want    string
	}{
		"the output explains the exit code": {
			outcome: &leapmuxv1.AutomationCommandOutcome{ExitCode: code(127), Output: "zsh: command not found: jqq", Failure: "The check ended with the exit code 127."},
			want:    "zsh: command not found: jqq",
		},
		"no output": {
			outcome: &leapmuxv1.AutomationCommandOutcome{ExitCode: code(137), Failure: "The check ended with the exit code 137."},
			want:    "The check ended with the exit code 137.",
		},
		"another exit code": {
			outcome: &leapmuxv1.AutomationCommandOutcome{ExitCode: code(2), Output: "unexpected end of file", Failure: "The condition ended with the exit code 2."},
			want:    "The condition ended with the exit code 2.\nunexpected end of file",
		},
		"the time limit": {
			outcome: &leapmuxv1.AutomationCommandOutcome{TimedOut: true, Output: "waits", Failure: "The check did not end within 60 seconds."},
			want:    "The check did not end within 60 seconds.\nwaits",
		},
	} {
		assert.Equal(t, tc.want, FailureText(tc.outcome), name)
	}
}

func TestCheckRunner_NoControlContext(t *testing.T) {
	skipWithoutUnixShell(t)
	control := filepath.Join(t.TempDir(), "control")
	t.Setenv("LEAPMUX_CONTROL_SOCK", "unix:/parent")
	t.Setenv("LEAPMUX_CONTROL_TOKEN", "secret")
	t.Setenv("LEAPMUX_CONTROL_CLI", filepath.Join(control, "leapmux"))
	t.Setenv("PATH", control+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("LEAPMUX_DIR", "/folder/of/the/parent")
	t.Setenv("GIT_OPTIONAL_LOCKS", "1")
	t.Setenv("LM_ORDINARY", "stays")
	t.Setenv("HOME", t.TempDir())
	// The check must get this repository's LeapMux directory even when TMPDIR
	// lies inside the developer's own worktree.
	dir := realPath(t, testutil.NewGitRepo(t))
	outcome, err := NewCheckRunner(quartz.NewReal()).Run(testutil.WallClockContext(t), &leapmuxv1.AutomationCheck{Shell: "/bin/sh", Command: "env > environment"}, dir)
	require.NoError(t, err)
	require.Empty(t, outcome.GetFailure())
	raw, err := os.ReadFile(filepath.Join(dir, "environment"))
	require.NoError(t, err)
	environ := strings.Split(strings.TrimSpace(string(raw)), "\n")
	assert.NotContains(t, string(raw), "LEAPMUX_CONTROL_")
	assert.NotContains(t, envutil.ValuesFor(environ, "PATH")[0], control)
	assert.Equal(t, []string{filepath.Join(dir, ".leapmux")}, envutil.ValuesFor(environ, "LEAPMUX_DIR"))
	assert.Equal(t, []string{"0"}, envutil.ValuesFor(environ, "GIT_OPTIONAL_LOCKS"))
	assert.Equal(t, []string{"stays"}, envutil.ValuesFor(environ, "LM_ORDINARY"))
	assert.NotContains(t, string(raw), "__LEAPMUX_", "no marker reaches the environment")
}

func TestCheckRunner_AShellThatCannotRunACheck(t *testing.T) {
	t.Parallel()
	f := newCheckFixture(t, quartz.NewReal())
	missing := testutil.NativeAbsPath("/no/such/zsh")
	for shell, want := range map[string]string{
		"cmd.exe":                     "cmd.exe cannot run a check",
		`C:\Windows\System32\cmd.exe`: "cmd.exe cannot run a check",
		missing:                       "The check did not start",
		"lm-no-such-shell":            "The check did not start",
	} {
		outcome := f.run(t, shell, "exit 0")
		assert.Contains(t, outcome.GetFailure(), want)
		assert.Nil(t, outcome.ExitCode, "no process ran")
	}
}

func TestCheckRunner_AFolderThatDoesNotExist(t *testing.T) {
	t.Parallel()
	skipWithoutUnixShell(t)
	f := newCheckFixture(t, quartz.NewReal())
	f.dir = filepath.Join(f.dir, "gone")
	outcome := f.run(t, "/bin/sh", "exit 0")
	assert.Contains(t, outcome.GetFailure(), "The check did not start")

	// The profile can also remove the folder.
	f.dir = realPath(t, t.TempDir())
	f.writeProfile(t, ".profile", "cd /; rmdir '"+f.dir+"'\n")
	outcome = f.run(t, "/bin/sh", "exit 0")
	assert.Equal(t, int32(126), outcome.GetExitCode())
	assert.Equal(t, "The check ended with the exit code 126.", outcome.GetFailure())
	assert.Contains(t, outcome.GetOutput(), f.dir, "the shell says what is wrong")
}

const checkTimeout = contracts.AutomationCheckTimeoutSeconds * time.Second

const checkFixtureVariable = "LM_CHECK_FIXTURE"

// TestCheckProcessFixture is no test. A check starts it to get a process that leaves the process group of the check.
func TestCheckProcessFixture(t *testing.T) {
	mode := os.Getenv(checkFixtureVariable)
	switch mode {
	case "":
		return
	case "silent":
		time.Sleep(time.Minute)
	case "writer":
		for {
			if _, err := fmt.Println("still here"); err != nil {
				os.Exit(0)
			}
		}
	default:
		kind, ends := strings.CutPrefix(mode, "leave-")
		child := exec.Command(os.Args[0], "-test.run=^TestCheckProcessFixture$")
		child.Env = append(os.Environ(), checkFixtureVariable+"="+strings.TrimPrefix(kind, "keep-"))
		child.Stdout = os.Stdout
		procutil.DetachFromTerminal(child)
		if err := child.Start(); err != nil {
			os.Exit(2)
		}
		if err := os.WriteFile("child", []byte(strconv.Itoa(child.Process.Pid)), 0o600); err != nil {
			os.Exit(3)
		}
		if !ends {
			time.Sleep(time.Minute)
		}
	}
	os.Exit(0)
}

// newChildFixture returns a fixture for checks that start TestCheckProcessFixture in a mode.
func newChildFixture(t *testing.T, clock quartz.Clock, mode string) *checkFixture {
	t.Helper()
	// A test binary with -race otherwise sleeps for one second before it exits.
	return newCheckFixture(t, clock, checkFixtureVariable+"="+mode, "LM_CHECK_PROGRAM="+os.Args[0], "GORACE=atexit_sleep_ms=0")
}

// childCommand is the command of such a check. Its shell is the first process of the check.
const childCommand = `echo $$ > root; echo started; exec "$LM_CHECK_PROGRAM" -test.run='^TestCheckProcessFixture$'`

// process waits for a file with the ID of a process, and returns the process.
func (f *checkFixture) process(t *testing.T, file string) procutil.ProcessIdentity {
	t.Helper()
	var process procutil.ProcessIdentity
	testutil.RequireEventually(t, func() bool {
		raw, err := os.ReadFile(filepath.Join(f.dir, file))
		if err != nil || !bytes.ContainsAny(raw, "0123456789") {
			return false
		}
		pid, err := strconv.Atoi(strings.TrimSpace(string(raw)))
		require.NoError(t, err)
		process, _ = procutil.IdentifyProcess(pid)
		return true
	}, "the check did not write %s", file)
	return process
}

// startWithChild starts a check whose process starts a child in a process group of its own.
func (f *checkFixture) startWithChild(t *testing.T, ctx context.Context) (child procutil.ProcessIdentity, outcome chan *leapmuxv1.AutomationCommandOutcome) {
	t.Helper()
	outcome = make(chan *leapmuxv1.AutomationCommandOutcome, 1)
	go func() {
		result, err := f.runner.Run(ctx, &leapmuxv1.AutomationCheck{Shell: "/bin/sh", Command: childCommand}, f.dir)
		assert.NoError(t, err)
		outcome <- result
	}()
	child = f.process(t, "child")
	t.Cleanup(func() { _, _ = child.Kill() })
	return child, outcome
}

func advanceClock(ctx context.Context, clock *quartz.Mock, duration time.Duration) {
	for duration > 0 {
		step := duration
		if next, ok := clock.Peek(); ok {
			step = min(step, next)
		}
		clock.Advance(step).MustWait(ctx)
		duration -= step
	}
}

func TestCheckRunner_TheTimeLimitEndsTheWholeProcessTree(t *testing.T) {
	t.Parallel()
	skipWithoutUnixShell(t)
	ctx, clock := testutil.WallClockContext(t), testutil.NewQuartzMock(t)
	f := newChildFixture(t, clock, "keep-silent")
	child, outcomes := f.startWithChild(t, ctx)
	require.True(t, child.Runs())
	advanceClock(ctx, clock, checkTimeout-time.Millisecond)
	select {
	case outcome := <-outcomes:
		t.Fatalf("the check ended before its time limit: %v", outcome)
	default:
	}
	advanceClock(ctx, clock, time.Millisecond)
	outcome := <-outcomes
	assert.True(t, outcome.GetTimedOut())
	assert.Nil(t, outcome.ExitCode)
	assert.Equal(t, "The check did not end within 60 seconds.", outcome.GetFailure())
	assert.Equal(t, "started", outcome.GetOutput())
	assert.EqualValues(t, checkTimeout.Milliseconds(), outcome.GetDurationMs())
	// The system can list a process for some milliseconds after its end.
	testutil.RequireEventually(t, func() bool { return !child.Runs() }, "the child left the process group, and it still ends")
}

func TestCheckRunner_AnEndlessOutput(t *testing.T) {
	t.Parallel()
	skipWithoutUnixShell(t)
	f := newCheckFixture(t, quartz.NewReal())
	f.runner.timeout = 300 * time.Millisecond
	// The time limit can also end the profile on a busy machine. The output has a limit in both cases.
	f.writeProfile(t, ".profile", "echo greeting\n")
	outcome := f.run(t, "/bin/sh", "while :; do printf 'a line without an end '; done")
	assert.True(t, outcome.GetTimedOut())
	assert.LessOrEqual(t, len(outcome.GetOutput()), contracts.AutomationCheckOutputTailBytes)
}

func TestCheckRunner_AProcessThatIgnoresTheSignal(t *testing.T) {
	t.Parallel()
	skipWithoutUnixShell(t)
	f := newCheckFixture(t, quartz.NewReal())
	f.runner.timeout = 300 * time.Millisecond
	outcome := f.run(t, "/bin/sh", "trap '' TERM; while :; do sleep 0.1; done")
	assert.True(t, outcome.GetTimedOut())
	assert.Equal(t, "The check did not end within 0 seconds.", outcome.GetFailure())
}

// An interactive shell ignores the signal, and it goes on with its profile when the program of the profile ends. So the
// command can still end well, and the time limit counts.
func TestCheckRunner_AProfileThatHangs(t *testing.T) {
	t.Parallel()
	skipWithoutUnixShell(t)
	ctx, clock := testutil.WallClockContext(t), testutil.NewQuartzMock(t)
	f := newCheckFixture(t, clock)
	f.writeProfile(t, ".profile", "touch hangs\nsleep 60\n")
	outcomes := make(chan *leapmuxv1.AutomationCommandOutcome, 1)
	go func() {
		outcome, err := f.runner.Run(ctx, &leapmuxv1.AutomationCheck{Shell: "/bin/sh", Command: "exit 0"}, f.dir)
		assert.NoError(t, err)
		outcomes <- outcome
	}()
	testutil.RequireEventually(t, func() bool {
		_, err := os.Stat(filepath.Join(f.dir, "hangs"))
		return err == nil
	}, "the profile did not run")
	advanceClock(ctx, clock, checkTimeout)
	outcome := <-outcomes
	assert.True(t, outcome.GetTimedOut())
}

// The clock stands still, so nobody looks at the process tree before the check ends, and the child gets away.
func TestCheckRunner_AChildThatHoldsTheOutputOpen(t *testing.T) {
	t.Parallel()
	skipWithoutUnixShell(t)
	ctx := testutil.WallClockContext(t)
	f := newChildFixture(t, testutil.NewQuartzMock(t), "leave-silent")
	_, outcomes := f.startWithChild(t, ctx)
	outcome := <-outcomes
	assert.Contains(t, outcome.GetFailure(), "LeapMux could not finish the check")
	assert.Equal(t, "started", outcome.GetOutput())
}

func TestCheckRunner_AChildThatWritesForEver(t *testing.T) {
	t.Parallel()
	skipWithoutUnixShell(t)
	t.Run("until the time limit", func(t *testing.T) {
		t.Parallel()
		ctx, clock := testutil.WallClockContext(t), testutil.NewQuartzMock(t)
		f := newChildFixture(t, clock, "leave-writer")
		child, outcomes := f.startWithChild(t, ctx)
		root := f.process(t, "root")
		testutil.RequireEventually(t, func() bool { return !root.Runs() }, "the check itself ends")
		advanceClock(ctx, clock, checkTimeout)
		outcome := <-outcomes
		assert.Contains(t, outcome.GetFailure(), "a process that it left behind still wrote output")
		testutil.RequireEventually(t, func() bool { return !child.Runs() }, "the child writes into a closed pipe")
	})
	t.Run("until the end of the context", func(t *testing.T) {
		t.Parallel()
		ctx, cancel := context.WithCancel(testutil.WallClockContext(t))
		defer cancel()
		f := newChildFixture(t, testutil.NewQuartzMock(t), "leave-writer")
		done := make(chan error, 1)
		go func() {
			_, err := f.runner.Run(ctx, &leapmuxv1.AutomationCheck{Shell: "/bin/sh", Command: childCommand}, f.dir)
			done <- err
		}()
		child, root := f.process(t, "child"), f.process(t, "root")
		t.Cleanup(func() { _, _ = child.Kill() })
		testutil.RequireEventually(t, func() bool { return !root.Runs() }, "the check itself ends")
		cancel()
		require.ErrorIs(t, <-done, context.Canceled)
	})
}

func TestCheckRunner_TheEndOfTheContext(t *testing.T) {
	t.Parallel()
	skipWithoutUnixShell(t)
	ctx, cancel := context.WithCancel(testutil.WallClockContext(t))
	defer cancel()
	// Nobody advances the clock, so the time limit cannot end the check.
	f := newCheckFixture(t, testutil.NewQuartzMock(t))
	type result struct {
		outcome *leapmuxv1.AutomationCommandOutcome
		err     error
	}
	results := make(chan result, 1)
	go func() {
		outcome, err := f.runner.Run(ctx, &leapmuxv1.AutomationCheck{Shell: "/bin/sh", Command: "echo $$ > started; sleep 60"}, f.dir)
		results <- result{outcome, err}
	}()
	testutil.RequireEventually(t, func() bool {
		raw, err := os.ReadFile(filepath.Join(f.dir, "started"))
		return err == nil && len(raw) > 0
	}, "the check did not start")
	cancel()
	got := <-results
	require.ErrorIs(t, got.err, context.Canceled)
	assert.Nil(t, got.outcome, "the end of the Worker is no failure of the check")

	_, err := f.runner.Run(ctx, &leapmuxv1.AutomationCheck{Shell: "/bin/sh", Command: "touch again"}, f.dir)
	require.ErrorIs(t, err, context.Canceled)
	assert.NoFileExists(t, filepath.Join(f.dir, "again"))
}

// checkShells are the shells that LeapMux knows. Each profile prints a line, sets a variable, and changes the folder. Where
// the shell can, it also makes a function or an alias, and it prints a line at the exit of the shell. nu and elvish have
// nothing that runs at their exit. xonsh and PowerShell wait for the command, so such a line would stand in the output.
var checkShells = []struct{ name, file, profile string }{
	{"sh", ".profile", posixProfile},
	{"bash", ".bash_profile", posixProfile},
	{"zsh", ".zshrc", posixProfile + "zshexit() { echo bye; }\n"},
	{"dash", ".profile", posixProfile},
	{"ksh", ".profile", posixProfile},
	{"mksh", ".profile", posixProfile},
	{"yash", ".yash_profile", posixProfile},
	{"csh", ".cshrc", "echo greeting\nsetenv LM_VARIABLE from-profile\nalias lm-alias echo alias\ncd /\n"},
	{"tcsh", ".tcshrc", "echo greeting\nsetenv LM_VARIABLE from-profile\nalias lm-alias echo alias\ncd /\n"},
	{"fish", "fish/config.fish", "echo greeting\nset -gx LM_VARIABLE from-profile\nfunction lm-alias; echo alias; end\nfunction lm-bye --on-event fish_exit; echo bye; end\ncd /\n"},
	{"nu", "nushell/config.nu", "print greeting\n$env.LM_VARIABLE = 'from-profile'\ndef lm-alias [] { print alias }\ncd /\n"},
	{"elvish", "elvish/rc.elv", "echo greeting\nset-env LM_VARIABLE from-profile\ncd /\n"},
	{"xonsh", ".xonshrc", "print('greeting')\n$LM_VARIABLE = 'from-profile'\naliases['lm-alias'] = 'echo alias'\ncd /\n"},
	{"pwsh", "powershell/profile.ps1", "'greeting'\n$env:LM_VARIABLE = 'from-profile'\nfunction lm-alias { 'alias' }\nSet-Location /\n"},
}

const posixProfile = "echo greeting\nexport LM_VARIABLE=from-profile\nalias lm-alias='echo alias'\nlm_function() { echo function; }\ntrap 'echo bye' EXIT\ncd /\n"

const requiredShellsVariable = "LEAPMUX_REQUIRE_PROFILE_SHELLS"

func skipEachShellInShortMode(t *testing.T) {
	t.Helper()
	if testing.Short() && os.Getenv(requiredShellsVariable) == "" {
		t.Skip("skipping every shell of this machine in -short mode")
	}
}

func TestCheckRunner_EachShell(t *testing.T) {
	t.Parallel()
	skipWithoutUnixShell(t)
	skipEachShellInShortMode(t)
	for _, tc := range checkShells {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			shell, err := exec.LookPath(tc.name)
			if err != nil {
				t.Skipf("%s is not installed", tc.name)
			}
			f := newCheckFixture(t, quartz.NewReal())
			f.writeProfile(t, tc.file, tc.profile)
			// zsh reads this file for every command, also without a login.
			f.writeProfile(t, ".zshenv", "echo greeting\nalias lm-no-such-program=true\nlm_function() { echo function; }\n")
			for _, logout := range []string{".bash_logout", ".zlogout", ".logout"} {
				f.writeProfile(t, logout, "echo bye\n")
			}
			// The report proves the profile, because it has the variable, and the folder.
			testutil.WriteExecutable(t, filepath.Join(f.dir, "report"), "#!/bin/sh\necho \"$LM_VARIABLE $(/bin/pwd)\"\n")
			testutil.WriteExecutable(t, filepath.Join(f.dir, "leave"), "#!/bin/sh\necho leaves\nexit 3\n")

			outcome := f.run(t, shell, "./report\n./report")
			assert.Empty(t, outcome.GetFailure())
			assert.EqualValues(t, 0, outcome.GetExitCode())
			assert.Equal(t, "from-profile "+f.dir+"\nfrom-profile "+f.dir, outcome.GetOutput(), "every line of the script runs, and no line of the profile counts")

			outcome = f.run(t, shell, "./leave")
			assert.Empty(t, outcome.GetFailure())
			assert.Positive(t, outcome.GetExitCode())
			assert.True(t, strings.HasPrefix(outcome.GetOutput(), "leaves"), "%q", outcome.GetOutput())
			assert.NotContains(t, outcome.GetOutput(), "bye")

			for _, command := range []string{"lm-no-such-program", "lm-alias", "lm_function"} {
				outcome = f.run(t, shell, command)
				if hidesMissingProgram(tc.name) {
					assert.Empty(t, outcome.GetFailure(), "%s looks like a problem", command)
				} else {
					assert.EqualValues(t, 127, outcome.GetExitCode(), "%s: %s", command, outcome.GetOutput())
				}
				assert.Contains(t, outcome.GetOutput(), command, "the last lines give the name of the missing program")
			}
		})
	}
}

// hidesMissingProgram reports whether a program that does not exist looks like a problem in a shell. The form says so.
func hidesMissingProgram(shell string) bool {
	return slices.Contains(contracts.AutomationShellsWithoutMissingProgram, shell)
}

// ask asks a condition and shows the answer on one line: "met", "not met", or the failure.
func (f *checkFixture) ask(t *testing.T, shell, command string) (answer string, outcome *leapmuxv1.AutomationCommandOutcome) {
	t.Helper()
	outcome, err := f.runner.Ask(testutil.WallClockContext(t), &leapmuxv1.AutomationCondition{Shell: shell, Command: command}, f.dir)
	require.NoError(t, err)
	switch outcome.GetAnswer() {
	case answerRun:
		answer = "met"
	case answerNoRun:
		answer = "not met"
	default:
		require.NotEmpty(t, outcome.GetFailure())
		return outcome.GetFailure(), outcome
	}
	assert.Empty(t, outcome.GetFailure())
	return answer, outcome
}

func TestCheckRunner_AskInEachShell(t *testing.T) {
	t.Parallel()
	skipWithoutUnixShell(t)
	skipEachShellInShortMode(t)
	for _, tc := range checkShells {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			shell, err := exec.LookPath(tc.name)
			if err != nil {
				t.Skipf("%s is not installed", tc.name)
			}
			f := newCheckFixture(t, quartz.NewReal())
			f.writeProfile(t, tc.file, tc.profile)
			testutil.WriteExecutable(t, filepath.Join(f.dir, "killed"), "#!/bin/sh\nkill -KILL $$\n")
			for command, want := range map[string]string{
				"exit 0": "met", "exit 1": "not met",
				"exit 2":   "The condition ended with the exit code 2.",
				"exit 126": "The condition ended with the exit code 126.",
				"exit 127": "The condition ended with the exit code 127.",
			} {
				if tc.name == "xonsh" {
					// xonsh 0.14 ends with 0 for "exit 1".
					command = strings.Replace(command, " ", "(", 1) + ")"
				}
				answer, outcome := f.ask(t, shell, command)
				assert.Equal(t, want, answer, "%s: %s", command, outcome.GetOutput())
				assert.NotContains(t, outcome.GetOutput(), "greeting")
			}
			// These three do not pass on the signal that ended a program. In xonsh, the condition is then not met.
			if tc.name != "nu" && tc.name != "elvish" && tc.name != "xonsh" {
				answer, _ := f.ask(t, shell, "./killed")
				assert.Equal(t, "The condition ended with the exit code 137.", answer)
			}
			answer, _ := f.ask(t, shell, "lm-no-such-program")
			switch {
			case tc.name == "elvish":
				assert.Equal(t, "The condition ended with the exit code 2.", answer)
			case hidesMissingProgram(tc.name):
				assert.Equal(t, "not met", answer, "the form says so")
			default:
				assert.Equal(t, "The condition ended with the exit code 127.", answer)
			}
		})
	}
}

// A condition with a mistake must not look like one that is not met, because nobody would hear about it.
func TestCheckRunner_AskWithASyntaxError(t *testing.T) {
	t.Parallel()
	skipWithoutUnixShell(t)
	for _, name := range []string{"sh", "bash", "dash", "zsh", "fish"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			shell, err := exec.LookPath(name)
			if err != nil {
				t.Skipf("%s is not installed", name)
			}
			f := newCheckFixture(t, quartz.NewReal())
			for _, command := range []string{`echo "open`, "if true; then"} {
				answer, outcome := f.ask(t, shell, command)
				assert.Contains(t, answer, "The condition ended with the exit code ", command)
				assert.NotEmpty(t, outcome.GetOutput(), "the shell says what is wrong")
			}
			answer, outcome := f.ask(t, shell, "echo once >> runs; echo \"it's\"; cat runs")
			assert.Equal(t, "met", answer)
			assert.Equal(t, "it's\nonce", outcome.GetOutput(), "a correct text runs one time")
			answer, _ = f.ask(t, shell, "test 2 -lt 1")
			assert.Equal(t, "not met", answer)
		})
	}
}

func TestCheckRunner_AskWithoutAnAnswer(t *testing.T) {
	t.Parallel()
	for shell, want := range map[string]string{
		"cmd.exe":                              "cmd.exe cannot run a condition, because it reads no profile. Select PowerShell or Bash.",
		testutil.NativeAbsPath("/no/such/zsh"): "The condition did not start: ",
	} {
		answer, outcome := newCheckFixture(t, quartz.NewReal()).ask(t, shell, "exit 0")
		assert.Contains(t, answer, want)
		assert.Nil(t, outcome.ExitCode)
	}
	skipWithoutUnixShell(t)
	for profile, code := range map[string]int32{"exec /usr/bin/true": 0, "exit 1": 1} {
		f := newCheckFixture(t, quartz.NewReal())
		f.writeProfile(t, ".profile", "echo greeting\n"+profile+"\n")
		answer, outcome := f.ask(t, "/bin/sh", "exit 0")
		assert.Equal(t, "The profile ended the shell before the condition started.", answer)
		assert.Equal(t, code, outcome.GetExitCode())
		assert.Contains(t, outcome.GetOutput(), "greeting")
	}
	f := newCheckFixture(t, quartz.NewReal())
	f.runner.timeout = 300 * time.Millisecond
	answer, outcome := f.ask(t, "/bin/sh", "echo waits; sleep 60")
	assert.Equal(t, "The condition did not end within 0 seconds.", answer)
	assert.True(t, outcome.GetTimedOut())
	assert.Nil(t, outcome.ExitCode)
	assert.Positive(t, outcome.GetDurationMs())
}

func TestCheckRunner_AskAndTheEndOfTheContext(t *testing.T) {
	t.Parallel()
	skipWithoutUnixShell(t)
	ctx, cancel := context.WithCancel(testutil.WallClockContext(t))
	defer cancel()
	f := newCheckFixture(t, testutil.NewQuartzMock(t))
	ask := func() error {
		outcome, err := f.runner.Ask(ctx, &leapmuxv1.AutomationCondition{Shell: "/bin/sh", Command: "touch started; sleep 60"}, f.dir)
		assert.Nil(t, outcome, "the end of the Worker is no failure of the condition")
		return err
	}
	done := make(chan error, 1)
	go func() { done <- ask() }()
	started := filepath.Join(f.dir, "started")
	testutil.RequireEventually(t, func() bool {
		_, err := os.Stat(started)
		return err == nil
	}, "the condition did not start")
	cancel()
	require.ErrorIs(t, <-done, context.Canceled)
	require.NoError(t, os.Remove(started))
	require.ErrorIs(t, ask(), context.Canceled)
	assert.NoFileExists(t, started)
}

// The page about the checks shows these texts (Item 38). A pipe such as "gh … | grep -q ." would hide the failure of gh.
func TestCheckRunner_AskGhAsTheDocsShow(t *testing.T) {
	t.Parallel()
	skipWithoutUnixShell(t)
	const (
		posix = "prs=$(gh pr list --author app/dependabot --json number --jq '.[].number') || exit 2\n[ -n \"$prs\" ]\n"
		fish  = "set prs (gh pr list --author app/dependabot --json number --jq '.[].number'); or exit 2\ntest -n \"$prs\"\n"
	)
	for _, tc := range []struct{ shell, file, profile, command string }{
		{"sh", ".profile", "export PATH=\"$HOME/bin:$PATH\"\n", posix},
		{"bash", ".bash_profile", "export PATH=\"$HOME/bin:$PATH\"\n", posix},
		{"zsh", ".zshrc", "export PATH=\"$HOME/bin:$PATH\"\n", posix},
		{"fish", "fish/config.fish", "set -gx PATH $HOME/bin $PATH\n", fish},
	} {
		t.Run(tc.shell, func(t *testing.T) {
			t.Parallel()
			shell, err := exec.LookPath(tc.shell)
			if err != nil {
				t.Skipf("%s is not installed", tc.shell)
			}
			f := newCheckFixture(t, quartz.NewReal())
			f.writeProfile(t, tc.file, tc.profile)
			require.NoError(t, os.Mkdir(filepath.Join(f.home, "bin"), 0o755))
			for script, want := range map[string]string{
				"echo 12; echo 13": "met", "exit 0": "not met",
				"echo 'To get started with GitHub CLI, please run:  gh auth login' >&2; exit 4": "The condition ended with the exit code 2.",
			} {
				testutil.WriteExecutable(t, filepath.Join(f.home, "bin", "gh"), "#!/bin/sh\n"+script+"\n")
				answer, outcome := f.ask(t, shell, tc.command)
				assert.Equal(t, want, answer, script)
				if outcome.GetFailure() != "" {
					assert.Contains(t, FailureText(outcome), "gh auth login", "the user reads the text of gh")
				}
			}
		})
	}
}

func TestCheckRunner_AskPowerShell(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"pwsh", "powershell"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			shell, err := exec.LookPath(name)
			if err != nil {
				t.Skipf("%s is not installed", name)
			}
			f := newCheckFixture(t, quartz.NewReal())
			for command, want := range map[string]string{
				"Write-Output fine":     "met",
				"Test-Path /no/such":    "met", // It only prints False. The page says how to end with 1.
				"if ($true) { return }": "met",
				"exit 1":                "not met",
				"Get-Item /no/such":     "not met",
				"throw 'it is broken'":  "The condition ended with the exit code 126.",
				"if (":                  "The condition ended with the exit code 126.",
				"lm-no-such-program":    "The condition ended with the exit code 127.",
				"exit 3":                "The condition ended with the exit code 3.",
			} {
				answer, outcome := f.ask(t, shell, command)
				assert.Equal(t, want, answer, "%s: %s", command, outcome.GetOutput())
			}
		})
	}
}

func TestCheckRunner_PowerShell(t *testing.T) {
	t.Parallel()
	native := "/bin/sh -c 'exit 3'"
	if runtime.GOOS == "windows" {
		native = "cmd.exe /c 'exit 3'"
	}
	for _, name := range []string{"pwsh", "powershell"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			shell, err := exec.LookPath(name)
			if err != nil {
				t.Skipf("%s is not installed", name)
			}
			f := newCheckFixture(t, quartz.NewReal())
			// The run of a script ends at the first command that does not exist, so no script prints this word.
			const never = "never printed"
			for _, tc := range []struct {
				command string
				code    int32
				failure string
				output  string
			}{
				{command: "Write-Output fine", output: "fine"},
				{command: "", output: ""},
				{command: "Write-Output fine # a comment", output: "fine"},
				{command: "lm-no-such-program", code: 127, failure: "The check ended with the exit code 127.", output: "lm-no-such-program"},
				{command: "Write-Output before\nlm-no-such-program\nWrite-Output '" + never + "'", code: 127, failure: "The check ended with the exit code 127.", output: "before"},
				{command: native, code: 3},
				{command: native + "\nWrite-Output later", code: 3, output: "later"},
				{command: "throw 'it is broken'", code: 1, output: "it is broken"},
				{command: "Write-Error 'an error'", code: 1, output: "an error"},
				{command: "Get-Item /no/such", code: 1, output: filepath.FromSlash("/no/such")},
				{command: "if (", code: 1, output: "if ("},
				{command: "Write-Output bye; exit 22", code: 22, output: "bye"},
				{command: "try { lm-no-such-program } catch { Write-Output caught }", output: "caught"},
				{command: "if ($true) { Write-Output 'all good'; return }\nexit 1", output: "all good"},
				{command: "return", output: ""},
				{command: native + "\nreturn", code: 3},
			} {
				t.Run(tc.command, func(t *testing.T) {
					t.Parallel()
					outcome := f.run(t, shell, tc.command)
					assert.Equal(t, tc.code, outcome.GetExitCode(), outcome.GetOutput())
					assert.Equal(t, tc.failure, outcome.GetFailure())
					assert.Contains(t, outcome.GetOutput(), tc.output)
					for _, text := range []string{never, `\u{1b}`, "__LEAPMUX_"} {
						assert.NotContains(t, outcome.GetOutput(), text)
					}
					if tc.command == "if (" {
						assert.NotContains(t, outcome.GetOutput(), "__lm_", "the message shows only the text of the user")
					}
				})
			}
			assert.Equal(t, "it's\n"+f.dir, f.run(t, shell, "'it''s'\n(Get-Location).Path").GetOutput())
		})
	}
}

// The launch passes the command and the folder as they are, also when they look like a part of a script.
func TestCheckRunner_ACommandAndAFolderWithSpecialCharacters(t *testing.T) {
	t.Parallel()
	skipWithoutUnixShell(t)
	f := newCheckFixture(t, quartz.NewReal())
	f.dir = filepath.Join(f.dir, "-it's; $(touch gone) \"가\"\n!")
	require.NoError(t, os.Mkdir(f.dir, 0o755))
	f.writeProfile(t, ".profile", "cd /\n")
	outcome := f.run(t, "/bin/sh", "/bin/pwd\nprintf '%s\\n' \"it's\" '$HOME' '!' \\\n  \"$#\" # the last one")
	assert.Empty(t, outcome.GetFailure())
	assert.Equal(t, f.dir+"\nit's\n$HOME\n!\n0", outcome.GetOutput())
}

func TestCheckLaunch(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		goos, shell, program string
		script               bool
		args                 []string // Behind the ones of the launch script.
	}{
		{"darwin", "/bin/zsh", "/bin/sh", true, []string{"/bin/zsh", "-f", "-c", "echo"}},
		{"linux", "/bin/bash", "/bin/sh", true, []string{"/bin/bash", "-c", "echo"}},
		{"linux", "/usr/bin/fish", "/bin/sh", true, []string{"/usr/bin/fish", "--no-config", "-c", "echo"}},
		{"linux", "/bin/tcsh", "/bin/sh", true, []string{"/bin/tcsh", "-f", "-c", "echo"}},
		{"linux", "/usr/bin/nu", "/bin/sh", true, []string{"/usr/bin/nu", "--no-config-file", "-c", "echo"}},
		{"linux", "/usr/bin/xonsh", "/bin/sh", true, []string{"/usr/bin/xonsh", "--no-rc", "-c", "echo"}},
		{"windows", `C:\Git\bin\bash.exe`, `C:\Git\bin\bash.exe`, true, []string{`C:\Git\bin\bash.exe`, "-c", "echo"}},
		{"windows", `C:\Git\bin\sh.exe`, `C:\Git\bin\sh.exe`, true, []string{`C:\Git\bin\sh.exe`, "-c", "echo"}},
		{"windows", `C:\tools\nu.exe`, `C:\tools\nu.exe`, false, []string{"--no-config-file", "-c", "echo"}},
	} {
		program, args := checkLaunch(tc.goos, tc.shell, "echo", "/dir", false)
		assert.Equal(t, tc.program, program)
		want := tc.args
		if tc.script {
			want = append([]string{"-c", launchScript, "leapmux-check", "/dir"}, tc.args...)
		}
		assert.Equal(t, want, args, tc.shell)

		// Only zsh and PowerShell need another script for a condition.
		_, strict := checkLaunch(tc.goos, tc.shell, "echo", "/dir", true)
		if tc.shell == "/bin/zsh" {
			want[1] = strictZshScript
		}
		assert.Equal(t, want, strict, tc.shell)
	}
	for _, goos := range []string{"linux", "windows"} {
		program, args := checkLaunch(goos, `C:\pwsh.exe`, "it's", `C:\a b`, false)
		assert.Equal(t, `C:\pwsh.exe`, program)
		require.Len(t, args, 3)
		assert.Equal(t, []string{"-NoProfile", "-Command"}, args[:2])
		assert.Contains(t, args[2], "$__lm_command = 'it''s'\n")
		assert.Contains(t, args[2], `Set-Location -LiteralPath 'C:\a b' -ErrorAction Stop`)
	}
}

func TestCommandOutput(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		text, want string
		started    bool
	}{
		"a greeting":              {text: "greeting\n\nSTART\none\ntwo\n", want: "one\ntwo", started: true},
		"no output":               {text: "\nSTART\n", started: true},
		"no line feed at last":    {text: "START\none", want: "one", started: true},
		"no start":                {text: "greeting\none", want: "greeting\none"},
		"line ends of Windows":    {text: "greeting\r\n\nSTART\r\none\r\n", want: "one", started: true},
		"inside of a line":        {text: "a START\nSTART b\nSTARTxyz\nSTART\none\n", want: "one", started: true},
		"the same line once more": {text: "START\nSTART\n", want: "START", started: true},
		"no end of its line":      {text: "START", want: "START"},
	} {
		for size := 1; size <= len(tc.text); size++ {
			output := &commandOutput{delimiter: "START", kept: shellwrap.TailBuffer{Limit: 100}}
			for rest := tc.text; rest != ""; {
				n := min(size, len(rest))
				written, err := output.Write([]byte(rest[:n]))
				require.NoError(t, err)
				require.Equal(t, n, written)
				rest = rest[n:]
			}
			require.Equal(t, tc.started, output.started, "%s, parts of %d", name, size)
			require.Equal(t, tc.want, output.kept.Lines("[cut]"), "%s, parts of %d", name, size)
		}
	}

	// A line of the profile without an end takes no memory, and the output of a command that starts late is complete.
	output := &commandOutput{delimiter: "START", kept: shellwrap.TailBuffer{Limit: 100}}
	for range 1 << 10 {
		_, err := output.Write(bytes.Repeat([]byte{'x'}, 1<<10))
		require.NoError(t, err)
	}
	assert.LessOrEqual(t, cap(output.line), 32)
	_, err := output.Write([]byte("\nSTART\none\n"))
	require.NoError(t, err)
	assert.Equal(t, "one", output.kept.Lines("[cut]"))
	output.close()
	_, err = output.Write([]byte("more"))
	require.ErrorIs(t, err, errOutputClosed)
}

// The save refuses the same shells as a run, with the same words.
func TestShellFault(t *testing.T) {
	t.Parallel()
	validShell := testutil.TestShell()
	if runtime.GOOS == "windows" {
		validShell = "powershell"
	}
	assert.Empty(t, ShellFault(KindCheck, validShell))
	assert.Equal(t, "cmd.exe cannot run a check, because it reads no profile. Select PowerShell or Bash.", ShellFault(KindCheck, "cmd.exe"))
	assert.Equal(t, "cmd.exe cannot run a condition, because it reads no profile. Select PowerShell or Bash.", ShellFault(KindCondition, `C:\Windows\System32\cmd.exe`))
	assert.Contains(t, ShellFault(KindCheck, "lm-no-such-shell"), "The check did not start: ")
}
