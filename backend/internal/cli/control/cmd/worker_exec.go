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
	"time"

	"github.com/leapmux/leapmux/channelwire"
	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	rpc "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/logging"
	"github.com/leapmux/leapmux/util/atomicfile"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

const execCleanupScope = "On Unix, cleanup covers only the command and its observed descendants."

func newWorkerExecCommand() *cobra.Command {
	cmd := cli.NewLeaf(cli.Leaf{
		Use: "exec <worker> [flags] -- <program> [arg...]", Short: "Run a command without a terminal and return its exit status",
		Long:    "Provide a Worker or --ssh. Pass literal arguments after --. Use sh -c explicitly for shell syntax. Redirection is local. Raw output preserves both byte streams. With --json, each output chunk uses base64 and the last record gives the process outcome. " + execCleanupScope + " If a tab or relay loses the start reply, the Worker requests termination after 60 seconds of inactivity. Check before retrying.",
		Mutates: true, QuietUnsupported: true,
		Examples: []cli.Example{
			{Command: "leapmux worker exec self -- uname -m"},
			{Command: "leapmux worker exec name:build --stdin -- gzip -c < data > data.gz"},
			{Command: "leapmux worker exec --ssh build -- uname -m"},
		},
		Flags: func(f *pflag.FlagSet) {
			f.String("dir", "", "absolute directory on the Worker (default: home)")
			f.StringArray("env", nil, "environment assignment KEY=VALUE, repeatable")
			f.BoolP("stdin", "i", false, "forward standard input and close it at EOF")
			f.String("status-file", "", "save the process or transport result at a new local path")
			f.Duration("timeout", 0, "stop the remote process after this duration (maximum 24h)")
		}, Complete: completeTargets, Run: runWorkerExec})
	// An explicit SSH host supplies the required target. Cobra counts
	// program arguments after -- together with the positional Worker.
	validate := cmd.Args
	cmd.Args = func(cmd *cobra.Command, args []string) error {
		targets := cmd.ArgsLenAtDash()
		host, _ := explicitSsh(cmd)
		if targets > 1 || targets == 0 && host == "" {
			return cli.Usagef("select one Worker or pass --ssh")
		}
		if targets == 0 {
			args = append([]string{host}, args...)
		}
		return validate(cmd, args)
	}
	cli.DisallowInheritedFlags(cmd, "fields", "wide", "no-header")
	return withSshPolicy(cmd, commandSshPolicy{ambientWorker: true, temporary: temporarySshAllow})
}

func splitCommand(inv *cli.Invocation) ([]string, []string, error) {
	i := inv.Command.ArgsLenAtDash()
	if i < 0 || i >= len(inv.Args) || inv.Args[i] == "" {
		return nil, nil, cli.Usagef("put -- before the program and its arguments")
	}
	timeout := inv.Duration("timeout")
	if timeout < 0 || timeout > 24*time.Hour || timeout > 0 && timeout < time.Millisecond {
		return nil, nil, cli.Usagef("use a timeout between 1ms and 24h or zero")
	}
	return inv.Args[:i], inv.Args[i:], nil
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

func runWorkerExec(inv *cli.Invocation) (any, error) {
	targets, argv, err := splitCommand(inv)
	if err != nil {
		return nil, err
	}
	inv.Args = targets
	status := stringFlag(inv, "status-file")
	if inv.Printer.Format == cli.FormatTSV || inv.Changed("status-file") && (status == "" || inv.Printer.Format != cli.FormatText) {
		return nil, cli.Usagef("use text output with --status-file or use --json alone")
	}
	spec := &pb.ProcessSpec{Argv: argv, Dir: stringFlag(inv, "dir"), Env: inv.StringArray("env"), Stdin: boolFlag(inv, "stdin"), TimeoutMs: inv.Duration("timeout").Milliseconds()}
	if status != "" {
		return nil, runWorkerExecWithReceipt(inv, status, spec)
	}
	result, code, err := executeWorkerProcess(inv, spec)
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

func runWorkerExecWithReceipt(inv *cli.Invocation, status string, spec *pb.ProcessSpec) error {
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
		result, exitCode, runErr := executeWorkerProcess(&receiptInv, spec)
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

func executeWorkerProcess(inv *cli.Invocation, spec *pb.ProcessSpec) (workerExecResult, int, error) {
	var last pb.ExecuteProcessResponse
	s, err := openStreamSession(inv)
	if err == nil {
		defer s.Close()
		var worker string
		worker, err = s.resolveOptionalWorker(inv.Arg("worker"))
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

func streamProcess(ctx context.Context, inv *cli.Invocation, w workerCall, spec *pb.ProcessSpec, last *pb.ExecuteProcessResponse) error {
	const method = rpc.WorkerDevelopmentServiceExecuteProcessProcedure
	var first pb.ExecuteProcessResponse
	if err := w.Call(ctx, method, &pb.ExecuteProcessRequest{Start: spec}, &first); err != nil {
		return err
	}
	if first.Id == "" || first.ChunkLimit <= 0 || first.ChunkLimit > channelwire.MaxDevelopmentChunk {
		return errors.New("invalid process session")
	}
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	defer func() {
		if last.ExitCode == nil && !last.TimedOut && last.Failure == "" {
			cleanup, stop := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
			defer stop()
			_ = w.Call(cleanup, method, &pb.ExecuteProcessRequest{Id: first.Id, Cancel: true}, &pb.ExecuteProcessResponse{})
		}
	}()
	if inv.Printer.Format != cli.FormatText {
		if err := inv.Printer.Record(map[string]string{"kind": "started", "id": first.Id}); err != nil {
			return err
		}
	}
	if spec.Stdin {
		input, release := commandInput(ctx, inv.Stdin)
		finished := make(chan struct{})
		defer func() { cancel(nil); <-finished; release() }()
		go func() {
			defer close(finished)
			buf := make([]byte, first.ChunkLimit)
			for ctx.Err() == nil {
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
				req := &pb.ExecuteProcessRequest{Id: first.Id, Input: buf[:n], Eof: readErr == io.EOF}
				var ack pb.ExecuteProcessResponse
				if err := w.Call(ctx, method, req, &ack); err != nil {
					// Reading the final frame retires the session. A late
					// input call can see that before the final frame arrives.
					if cli.FromError(err).Code != cli.CodeNotFound {
						cancel(err)
					}
					return
				}
				if readErr != nil && readErr != io.EOF {
					cancel(readErr)
					return
				}
				if readErr == io.EOF || ack.Failure != "" {
					return
				}
			}
		}()
	}
	read := &pb.ExecuteProcessRequest{Id: first.Id}
	for {
		last.Reset()
		if err := w.Call(ctx, method, read, last); err != nil {
			if cause := context.Cause(ctx); cause != nil {
				return cause
			}
			return err
		}
		if last.ExitCode != nil || last.TimedOut || last.Failure != "" {
			return nil
		}
		if last.NextReadToken == "" || last.NextReadToken == read.ReadToken {
			return errors.New("invalid process output token")
		}
		read.ReadToken = last.NextReadToken
		data, out, kind := last.Stdout, invocationOutWriter(inv), "stdout"
		if len(last.Stderr) > 0 {
			data, out, kind = last.Stderr, invocationErrWriter(inv), "stderr"
		}
		if len(data) == 0 {
			continue
		}
		if inv.Printer.Format != cli.FormatText {
			if err := inv.Printer.Record(map[string]any{"kind": kind, "bytes": data}); err != nil {
				return err
			}
		} else if _, err := out.Write(data); err != nil {
			return err
		}
	}
}
