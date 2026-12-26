package cmd

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	"google.golang.org/protobuf/proto"

	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	rpc "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/logging"
	"github.com/leapmux/leapmux/util/atomicfile"
)

const execCleanupScope = "On Unix, cleanup covers only the command and its observed descendants."

// execStartTimeout caps how long worker exec waits for ProcessStarted after
// initiating the stream. Package tests may lower it to verify the timeout path.
var execStartTimeout = defaultInnerRPCTimeout

var errExecStartTimeout = errors.New("timed out waiting for process to start")

func newWorkerExecCommand() *cobra.Command {
	cmd := cli.NewLeaf(cli.Leaf{
		Use: "exec [worker] [flags] -- <program> [arg...]", Short: "Run a command without a terminal and return its exit status",
		Long: `Run one program on a Worker without a terminal, and exit with its exit status.

Select the Worker with the optional first argument, with --ssh, or omit it to use
the default Worker. Write the program and its arguments after "--". By default,
the Worker starts the program directly. Pass --shell (or --shell=<shell>) with a
single command string after "--" to evaluate shell syntax on the Worker. Your own
shell handles a redirection of the output on this machine.

The text output passes both output streams through as they are. With --json, the
command prints records: each output record holds base64 data, and exit_code of
the last record is the exit status of the program. The command itself then exits
1 for every program that failed.

A LeapMux failure also exits with a status, such as 7. To tell it from the exit
status of the program, pass --status-file and read the file.

` + execCleanupScope + ` When the connection breaks or you
cancel the command, the Worker stops the program right away. Check the Worker
before you run the command again.`,
		Mutates: true, QuietUnsupported: true,
		Examples: []cli.Example{
			{Command: "leapmux worker exec -- uname -m"},
			{Command: "leapmux worker exec self -- uname -m"},
			{Command: "leapmux worker exec --shell -- 'cd web && npm test'"},
			{Command: "leapmux worker exec name:build --stdin -- gzip -c < data > data.gz"},
			{Command: "leapmux worker exec --ssh build -- uname -m"},
		},
		Flags: func(f *pflag.FlagSet) {
			f.String("dir", "", "working directory on the Worker: "+workerPathForms+" (default: the home directory of its user)")
			f.StringArray("env", nil, "set an environment variable of the program, as KEY=VALUE")
			f.String("shell", "", "run the command string in a shell on the Worker (pass --shell for the Worker's default shell, or --shell=<shell> to pick one)")
			f.Lookup("shell").NoOptDefVal = "default"
			f.BoolP("stdin", "i", false, "forward standard input and close it at EOF")
			f.String("status-file", "", "write the result of the program, or the LeapMux failure, to this new local file")
			f.Duration("timeout", 0, "stop the program after this long, at most 24h; 0 sets no limit")
		},
		Complete:     completeTargets,
		FlagComplete: map[string]cobra.CompletionFunc{"shell": completeShellFlag},
		Run:          runWorkerExec,
	})
	defaultArgs := cmd.Args
	cmd.Args = func(cmd *cobra.Command, args []string) error {
		if err := defaultArgs(cmd, args); err != nil {
			return err
		}
		dash := cli.ArgsLenAtDash(cmd)
		post := args[dash:]
		if post[0] == "" {
			return cli.Usagef("put -- before the program and its arguments")
		}
		if cmd.Flags().Changed("shell") {
			shellVal, _ := cmd.Flags().GetString("shell")
			if strings.TrimSpace(shellVal) == "" {
				return cli.Usagef("--shell is empty")
			}
			if len(post) != 1 {
				return cli.Usagef("pass one shell command string after -- when using --shell")
			}
		}
		return nil
	}
	cli.DisallowInheritedFlags(cmd, "fields", "wide", "no-header")
	return withSshPolicy(cmd, commandSshPolicy{ambientWorker: true, temporary: temporarySshAllow})
}

func splitCommand(inv *cli.Invocation) ([]string, []string, error) {
	dash := cli.ArgsLenAtDash(inv.Command)
	if dash < 0 || dash >= len(inv.Args) || inv.Args[dash] == "" {
		return nil, nil, cli.Usagef("put -- before the program and its arguments")
	}
	timeout := inv.Duration("timeout")
	if timeout < 0 || timeout > 24*time.Hour || timeout > 0 && timeout < time.Millisecond {
		return nil, nil, cli.Usagef("use a timeout between 1ms and 24h or zero")
	}
	return inv.Args[:dash], inv.Args[dash:], nil
}

type workerExecResult struct {
	Kind        string          `json:"kind,omitempty"`
	Origin      string          `json:"origin"`
	Outcome     string          `json:"outcome,omitempty"`
	ExitCode    *int32          `json:"exit_code,omitempty"`
	Signal      int32           `json:"signal,omitempty"`
	Code        cli.Code        `json:"code,omitempty"`
	Message     string          `json:"message,omitempty"`
	Disposition string          `json:"disposition,omitempty"`
	Hints       []string        `json:"hints,omitempty"`
	Candidates  []cli.Candidate `json:"candidates,omitempty"`
	Diagnostics string          `json:"diagnostics,omitempty"`
}

type execStartedRecord struct {
	Kind string `json:"kind"`
	ID   string `json:"id"`
}

type execOutputRecord struct {
	Kind  string `json:"kind"`
	Bytes []byte `json:"bytes"`
}

func runWorkerExec(inv *cli.Invocation) (any, error) {
	_, argv, err := splitCommand(inv)
	if err != nil {
		return nil, err
	}
	workerSelector := inv.Arg("worker")
	status := stringFlag(inv, "status-file")
	if inv.Printer.Format == cli.FormatTSV || inv.Changed("status-file") && (status == "" || inv.Printer.Format != cli.FormatText) {
		return nil, cli.Usagef("use text output with --status-file or use --json alone")
	}
	shellVal := stringFlag(inv, "shell")
	useShell := inv.Changed("shell")
	if shellVal == "default" {
		shellVal = ""
	}
	spec := &pb.ProcessSpec{
		Dir:       stringFlag(inv, "dir"),
		Env:       inv.StringArray("env"),
		Stdin:     boolFlag(inv, "stdin"),
		TimeoutMs: inv.Duration("timeout").Milliseconds(),
	}
	if useShell {
		spec.Launch = &pb.ProcessSpec_Shell{
			Shell: &pb.ShellProcessCommand{Command: argv[0], Shell: shellVal},
		}
	} else {
		spec.Launch = &pb.ProcessSpec_Direct{
			Direct: &pb.DirectProcessCommand{Argv: argv},
		}
	}
	if status != "" {
		return nil, runWorkerExecWithReceipt(inv, workerSelector, status, spec)
	}
	result, code, err := executeWorkerProcess(inv, workerSelector, spec)
	if inv.Printer.Format != cli.FormatText {
		result.Kind = "result"
		if printErr := inv.Printer.Record(result); printErr != nil {
			return nil, printErr
		}
		if err == nil && code != 0 {
			code = cli.ExitFailure
		}
	} else if err != nil {
		return nil, err
	}
	if code != 0 {
		return nil, &cli.ExitStatus{Code: code}
	}
	return nil, nil
}

type execDiagnostics struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (d *execDiagnostics) Write(p []byte) (int, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.buf.Write(p)
}

func (d *execDiagnostics) text() string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return strings.TrimSuffix(d.buf.String(), "\n")
}

func runWorkerExecWithReceipt(inv *cli.Invocation, workerSelector, status string, spec *pb.ProcessSpec) error {
	lock, err := lockControlOutput(status, false)
	if err != nil {
		return err
	}
	defer lock.close()
	status = lock.path
	if _, err := os.Lstat(status); err == nil {
		return cli.Newf(cli.CodeConflict, "choose a new status file").WithExitCode(cli.ExitRefused)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	var code int
	var observed workerExecResult
	err = atomicfile.CreateStreamDurable(status, 0600, func(out io.Writer) error {
		var diagnostics execDiagnostics
		receiptInv, printer := *inv, *inv.Printer
		printer.NoticeOut = &diagnostics
		receiptInv.Printer = &printer
		receiptInv.Context = logging.WithLogger(inv.Context, slog.New(slog.NewTextHandler(&diagnostics, &slog.HandlerOptions{Level: logging.Level})))
		result, exitCode, runErr := executeWorkerProcess(&receiptInv, workerSelector, spec)
		observed = result
		code = exitCode
		result.Diagnostics = diagnostics.text()
		key := "data"
		if runErr != nil {
			key = "error"
			if result.Outcome == "unknown" {
				result.Outcome = ""
			}
		}
		return json.NewEncoder(out).Encode(map[string]workerExecResult{key: result})
	})
	if err != nil {
		if observed.ExitCode != nil {
			return fmt.Errorf("command exited with code %d, but status file publication failed: %w", *observed.ExitCode, err)
		}
		if observed.Outcome != "" {
			return fmt.Errorf("command outcome %s, but status file publication failed: %w", observed.Outcome, err)
		}
		return err
	}
	if code != 0 {
		return &cli.ExitStatus{Code: code}
	}
	return nil
}

func executeWorkerProcess(inv *cli.Invocation, workerSelector string, spec *pb.ProcessSpec) (workerExecResult, int, error) {
	var last pb.ProcessExited
	s, err := openStreamSession(inv)
	if err == nil {
		defer s.Close()
		var worker string
		worker, err = s.resolveOptionalWorker(workerSelector)
		if err == nil {
			err = withWorkerChannel(s.ctx, s.c, worker, func(w workerCall) error { return streamProcess(s.ctx, inv, w, spec, &last) })
		}
	}
	outcome := "unknown"
	if err == nil {
		switch {
		case last.TimedOut:
			outcome = "timed_out"
			message := "process timed out"
			if last.Failure != "" {
				message += ". " + last.Failure
			}
			err = cli.Newf(cli.CodeTimeout, "%s", message)
		case last.Failure != "":
			outcome = "failed"
			err = cli.Newf(cli.CodeInternal, "%s", last.Failure)
		}
	}
	result := workerExecResult{Origin: "child", Outcome: "exited", Message: execCleanupScope, ExitCode: last.ExitCode, Signal: last.Signal}
	code := int(last.GetExitCode())
	if err != nil {
		if cli.Interrupted(inv.Context) {
			err = cli.ErrInterrupted
		}
		problem := cli.FromError(err)
		code = problem.ExitCode()
		if cli.Interrupted(inv.Context) {
			code = cli.ExitInterrupted
		}
		result = workerExecResult{Origin: "leapmux", Outcome: outcome, Code: problem.Code, Message: problem.Message,
			Hints: problem.Hints, Candidates: problem.Candidates}
		if outcome == "unknown" {
			result.Disposition = "outcome_unknown"
		}
	}
	return result, code, err
}

func writeExecOutput(inv *cli.Invocation, kind string, data []byte) error {
	if len(data) == 0 {
		return nil
	}
	if inv.Printer.Format != cli.FormatText {
		return inv.Printer.Record(execOutputRecord{Kind: kind, Bytes: data})
	}
	out := invocationOutWriter(inv)
	if kind == "stderr" {
		out = invocationErrWriter(inv)
	}
	_, err := out.Write(data)
	return err
}

func streamProcess(ctx context.Context, inv *cli.Invocation, w workerCall, spec *pb.ProcessSpec, last *pb.ProcessExited) error {
	// The stream and the input goroutine share this context, so its cause
	// states what ended the command early: an interrupt or an input failure.
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	// streamError returns the error to report after a stream operation failed
	// with err. A canceled stream fails with a plain cancellation, so the cause
	// of the cancellation replaces it.
	streamError := func(err error) error {
		if cause := context.Cause(ctx); cause != nil {
			err = cause
		}
		return w.withVersion(ctx, rpc.WorkerDevelopmentServiceExecuteProcessProcedure, err)
	}

	// Bound both stream open (e.g. Connect StreamInner waiting for response
	// headers) and the wait for ProcessStarted, without capping the lifetime of
	// the running process once ProcessStarted arrives.
	var startedOnce atomic.Bool
	startTimer := time.AfterFunc(execStartTimeout, func() {
		if startedOnce.CompareAndSwap(false, true) {
			cancel(errExecStartTimeout)
		}
	})
	defer startTimer.Stop()

	stream, err := openExecProcessStream(ctx, w, &pb.ExecuteProcessRequest{Spec: spec})
	if err != nil {
		if errors.Is(context.Cause(ctx), errExecStartTimeout) {
			return cli.Newf(cli.CodeTimeout, "%s", errExecStartTimeout.Error())
		}
		return streamError(err)
	}
	exited := false
	defer func() {
		if !exited {
			stream.Cancel()
		}
	}()

	firstEvent, err := stream.Next(ctx)
	if startedOnce.CompareAndSwap(false, true) {
		startTimer.Stop()
	} else if err == nil {
		return cli.Newf(cli.CodeTimeout, "%s", errExecStartTimeout.Error())
	}
	if err != nil {
		if errors.Is(context.Cause(ctx), errExecStartTimeout) {
			return cli.Newf(cli.CodeTimeout, "%s", errExecStartTimeout.Error())
		}
		if errors.Is(err, io.EOF) {
			err = errors.New("process stream ended before start")
		}
		return streamError(err)
	}
	started := firstEvent.GetStarted()
	if started == nil {
		return errors.New("invalid process session")
	}
	if inv.Printer.Format != cli.FormatText {
		if err := inv.Printer.Record(execStartedRecord{Kind: "started", ID: started.Id}); err != nil {
			return err
		}
	}

	if spec.Stdin {
		input, release := commandInput(ctx, inv.Stdin)
		finished := make(chan struct{})
		defer func() {
			cancel(nil)
			<-finished
			release()
		}()
		go func() {
			defer close(finished)
			buf := make([]byte, started.ChunkLimit)
			for ctx.Err() == nil {
				if stream.InputEnded() {
					return
				}
				n, readErr := input.Read(buf)
				if n == 0 && readErr != io.EOF {
					if readErr != nil {
						cancel(readErr)
						return
					}
					continue
				}
				if ctx.Err() != nil {
					return
				}
				eof := readErr == io.EOF
				if err := stream.SendInput(ctx, buf[:n], eof); err != nil {
					if !errors.Is(err, errExecInputClosed) && ctx.Err() == nil {
						cancel(err)
					}
					return
				}
				if readErr != nil && readErr != io.EOF {
					cancel(readErr)
					return
				}
				if eof {
					return
				}
			}
		}()
	}

	for {
		ev, err := stream.Next(ctx)
		if err != nil {
			if errors.Is(err, io.EOF) {
				err = errors.New("process stream ended before exit")
			}
			return streamError(err)
		}
		switch kind := ev.Event.(type) {
		case *pb.ExecuteProcessEvent_Stdout:
			if err := writeExecOutput(inv, "stdout", kind.Stdout); err != nil {
				return err
			}
			if err := stream.AckOutput(ctx); err != nil {
				return streamError(err)
			}
		case *pb.ExecuteProcessEvent_Stderr:
			if err := writeExecOutput(inv, "stderr", kind.Stderr); err != nil {
				return err
			}
			if err := stream.AckOutput(ctx); err != nil {
				return streamError(err)
			}
		case *pb.ExecuteProcessEvent_Exited:
			if err := ctx.Err(); err != nil {
				return streamError(err)
			}
			proto.Reset(last)
			proto.Merge(last, kind.Exited)
			exited = true
			return nil
		default:
			return errors.New("unexpected process stream event")
		}
	}
}
