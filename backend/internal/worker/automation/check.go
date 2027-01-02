package automation

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"runtime"
	"sync"
	"time"

	"github.com/coder/quartz"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/envutil"
	"github.com/leapmux/leapmux/internal/util/shellwrap"
	"github.com/leapmux/leapmux/internal/worker/controlenv"
	"github.com/leapmux/leapmux/internal/worker/gitutil"
	"github.com/leapmux/leapmux/internal/worker/terminal"
	"github.com/leapmux/leapmux/internal/worker/trackedproc"
	"github.com/leapmux/leapmux/util/repopaths"
)

// CheckRunner runs the commands of the checks and of the conditions. NewCheckRunner makes one.
type CheckRunner struct {
	clock   quartz.Clock
	environ func() []string
	timeout time.Duration
}

// NewCheckRunner returns a runner that measures the time limit of a command with clock.
func NewCheckRunner(clock quartz.Clock) *CheckRunner {
	return &CheckRunner{clock: clock, environ: os.Environ, timeout: contracts.AutomationCheckTimeoutSeconds * time.Second}
}

// Run runs a check once in dir, which is the folder of the launch, or the home folder with Scratch.
//
// The outcome has an answer, or a failure that says why the command gave none. Run returns an error only when ctx ended
// before the command did, because this says nothing about the command.
func (r *CheckRunner) Run(ctx context.Context, check *leapmuxv1.AutomationCheck, dir string) (*leapmuxv1.AutomationCommandOutcome, error) {
	return r.run(ctx, KindCheck, check.GetShell(), check.GetCommand(), dir, checkAnswer)
}

// Ask runs the condition of an Automation once in dir, as Run does for a check.
func (r *CheckRunner) Ask(ctx context.Context, condition *leapmuxv1.AutomationCondition, dir string) (*leapmuxv1.AutomationCommandOutcome, error) {
	return r.run(ctx, KindCondition, condition.GetShell(), condition.GetCommand(), dir, conditionAnswer)
}

const (
	answerNone  = leapmuxv1.AutomationAnswer_AUTOMATION_ANSWER_UNSPECIFIED
	answerNoRun = leapmuxv1.AutomationAnswer_AUTOMATION_ANSWER_NO_RUN
	answerRun   = leapmuxv1.AutomationAnswer_AUTOMATION_ANSWER_RUN
)

// checkAnswer says what the exit code of a check means: 0 for no problem, and 1 to 125 for a problem.
func checkAnswer(code int32) leapmuxv1.AutomationAnswer {
	switch {
	case couldNotRun(code):
		return answerNone
	case code == 0:
		return answerNoRun
	}
	return answerRun
}

// conditionAnswer says what the exit code of a condition means: 0 for met, and 1 for not met. This is the opposite of a
// check, so only these two functions look at an exit code.
func conditionAnswer(code int32) leapmuxv1.AutomationAnswer {
	switch code {
	case 0:
		return answerRun
	case 1:
		return answerNoRun
	}
	return answerNone
}

// couldNotRun reports whether an exit code says that the command could not do its work: 126 for a program that cannot run,
// 127 for a missing one, 128 and more for a signal, and a negative one for a crash on Windows.
func couldNotRun(code int32) bool { return code < 0 || code >= 126 }

// FailureText returns what the user reads about a command without an answer: the last lines of the output, with the
// reason before them when the exit code does not explain it.
func FailureText(outcome *leapmuxv1.AutomationCommandOutcome) string {
	switch {
	case outcome.GetOutput() == "":
		return outcome.GetFailure()
	case couldNotRun(outcome.GetExitCode()):
		return outcome.GetOutput()
	default:
		return outcome.GetFailure() + "\n" + outcome.GetOutput()
	}
}

// The kinds of a command. The texts for the user have these words.
const (
	KindCheck     = "check"
	KindCondition = "condition"
	KindTerminal  = "terminal command"
)

// ShellFault says why a command of a kind cannot start in a shell of this machine, or returns "". An empty shell is the
// default one.
func ShellFault(kind, shell string) string {
	_, fault := findShell(kind, shell)
	return shellwrap.CleanOutput([]byte(fault))
}

func findShell(kind, shell string) (program, fault string) {
	shell = cmp.Or(shell, terminal.ResolveDefaultShell())
	if kind != KindTerminal && terminal.ShellBaseName(shell) == "cmd" {
		return "", fmt.Sprintf("cmd.exe cannot run a %s, because it reads no profile. Select PowerShell or Bash.", kind)
	}
	program, err := exec.LookPath(shell)
	if err != nil {
		return "", notStarted(kind, err)
	}
	return program, ""
}

func notStarted(kind string, err error) string {
	return fmt.Sprintf("The %s did not start: %v.", kind, err)
}

// run runs a command of the user. answer says what an exit code means for its kind.
func (r *CheckRunner) run(ctx context.Context, kind, shell, command, dir string, answer func(code int32) leapmuxv1.AutomationAnswer) (*leapmuxv1.AutomationCommandOutcome, error) {
	started, output := r.clock.Now(), &commandOutput{kept: shellwrap.TailBuffer{Limit: contracts.AutomationCheckOutputTailBytes}}
	exited, failure := r.execute(ctx, kind, shell, command, dir, output)
	switch {
	case failure != "":
	case exited.GetTimedOut():
		failure = fmt.Sprintf("The %s did not end within %d seconds.", kind, int(r.timeout.Seconds()))
	case !output.started:
		failure = fmt.Sprintf("The profile ended the shell before the %s started.", kind)
	case exited.GetFailure() != "":
		failure = fmt.Sprintf("LeapMux could not finish the %s: %s.", kind, exited.GetFailure())
	}
	if failure != "" && ctx.Err() != nil {
		return nil, ctx.Err()
	}
	outcome := &leapmuxv1.AutomationCommandOutcome{
		TimedOut: exited.GetTimedOut(), DurationMs: uint32(r.clock.Since(started).Milliseconds()),
		Output: output.kept.Lines("[LeapMux cut the start of this output.]"),
	}
	if exited != nil {
		outcome.ExitCode = exited.ExitCode
	}
	if failure == "" {
		if outcome.Answer = answer(outcome.GetExitCode()); outcome.Answer == answerNone {
			failure = fmt.Sprintf("The %s ended with the exit code %d.", kind, outcome.GetExitCode())
		}
	}
	outcome.Failure = shellwrap.CleanOutput([]byte(failure))
	return outcome, nil
}

// execute returns how the process of a command ended, or why it did not start.
func (r *CheckRunner) execute(ctx context.Context, kind, shell, command, dir string, output *commandOutput) (exited *leapmuxv1.ProcessExited, failure string) {
	shell, failure = findShell(kind, shell)
	if failure != "" {
		return nil, failure
	}

	running, stop := context.WithCancelCause(ctx)
	defer stop(nil)
	limit := r.clock.AfterFunc(r.timeout, func() { stop(context.DeadlineExceeded) })
	defer limit.Stop()
	// A process that left the tree unseen can write for ever, and Wait reads the output until its end.
	defer context.AfterFunc(running, output.close)()

	launcher, args := checkLaunch(runtime.GOOS, shell, command, dir, kind == KindCondition)
	prepared, err := shellwrap.Wrap(running, shellwrap.WrapSpec{
		Shell: shell, LoginShell: true, Environment: childEnvironment(r.environ(), dir), WorkingDir: dir,
		Launch: shellwrap.Spec{Program: launcher}, BaseArgs: args,
	})
	if err != nil {
		return nil, notStarted(kind, err)
	}
	defer func() {
		if err := prepared.Close(); err != nil {
			slog.Warn("The Worker could not delete the files of a command that it ran for an Automation.", "error", err)
		}
	}()
	output.delimiter = prepared.Delimiter
	// One pipe for both outputs keeps their order.
	started, err := trackedproc.Start(prepared.Cmd, r.clock, output, nil)
	if err != nil {
		return nil, notStarted(kind, err)
	}
	exited, _ = started.Wait(running, nil)
	return exited, ""
}

// childEnvironment is the environment of a command. The command acts as the user, and not as the tab from which somebody
// started the Worker.
func childEnvironment(environ []string, dir string) []string {
	env := envutil.ScrubAppImageEnvSlice(envutil.PinEnv(environ, gitutil.GitOptionalLocksOff))
	return controlenv.Apply(repopaths.ApplyDirVariable(env, dir), nil)
}

// commandOutput keeps the last lines of a command, or of the profile while the command did not start.
type commandOutput struct {
	mu   sync.Mutex
	kept shellwrap.TailBuffer
	// delimiter is the line that stands before the command.
	delimiter string
	// line is the start of the present line of the profile. It is at most two bytes longer than the delimiter: one for the
	// return of a line end of Windows, and one that shows a longer line.
	line    []byte
	started bool
	closed  bool
}

var errOutputClosed = errors.New("a process that it left behind still wrote output")

// close makes each later write fail. This ends the copy of the output.
func (o *commandOutput) close() {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.closed = true
}

func (o *commandOutput) Write(data []byte) (int, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.closed {
		return 0, errOutputClosed
	}
	size := len(data)
	for !o.started && len(data) > 0 {
		part, rest, ended := bytes.Cut(data, []byte{'\n'})
		_, _ = o.kept.Write(data[:len(data)-len(rest)])
		o.line = append(o.line, part[:min(len(part), len(o.delimiter)+2-len(o.line))]...)
		if ended {
			o.started = string(bytes.TrimSuffix(o.line, []byte{'\r'})) == o.delimiter
			o.line = o.line[:0]
		}
		if o.started {
			o.kept = shellwrap.TailBuffer{Limit: o.kept.Limit}
		}
		data = rest
	}
	_, _ = o.kept.Write(data)
	return size, nil
}
