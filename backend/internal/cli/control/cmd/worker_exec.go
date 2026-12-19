package cmd

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"time"

	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	rpc "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/util/atomicfile"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

func newWorkerExecCommand() *cobra.Command {
	cmd := cli.NewLeaf(cli.Leaf{
		Use: "exec [worker] -- <program> [arg...]", Short: "Run a command without a terminal and return its exit status",
		Long:    "Provide a Worker or --ssh. Pass literal arguments after --. Use sh -c explicitly for shell syntax. Redirection is local. Raw output preserves both byte streams. With --json, each output chunk uses base64 and the last record gives the process outcome.",
		Mutates: true, QuietUnsupported: true,
		Examples: []cli.Example{{Command: "leapmux worker exec self -- uname -m"}, {Command: "leapmux worker exec name:build --stdin -- gzip -c < data > data.gz"}},
		Flags: func(f *pflag.FlagSet) {
			f.String("dir", "", "absolute directory on the Worker (default: home)")
			f.StringArray("env", nil, "environment assignment KEY=VALUE, repeatable")
			f.BoolP("stdin", "i", false, "forward standard input and close it at EOF")
			f.String("status-file", "", "save the process or transport result at a new local path")
			f.Duration("timeout", 0, "stop the remote process after this duration (maximum 24h)")
		}, Complete: completeTargets, Run: runWorkerExec})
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

func runWorkerExec(inv *cli.Invocation) (any, error) {
	targets, argv, err := splitCommand(inv)
	if err != nil {
		return nil, err
	}
	if len(targets) > 1 || len(targets) == 0 && !inv.Changed("ssh") {
		return nil, cli.Usagef("select one Worker or pass --ssh")
	}
	inv.Args = targets
	status := stringFlag(inv, "status-file")
	if inv.Printer.Format == cli.FormatTSV || inv.Changed("status-file") && (status == "" || inv.Printer.Format != cli.FormatText) {
		return nil, cli.Usagef("use text output with --status-file or use --json alone")
	}
	if status != "" {
		if _, err = os.Lstat(status); !errors.Is(err, fs.ErrNotExist) {
			return nil, cli.Newf(cli.CodeConflict, "choose a new status file").WithExitCode(cli.ExitRefused)
		}
	}
	spec := &pb.ProcessSpec{Argv: argv, Dir: stringFlag(inv, "dir"), Env: inv.StringArray("env"), Stdin: boolFlag(inv, "stdin"), TimeoutMs: inv.Duration("timeout").Milliseconds()}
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
	var receipt any
	code := 0
	switch {
	case err != nil || last.TimedOut || last.Failure != "":
		if err == nil {
			if last.TimedOut {
				err = cli.Newf(cli.CodeTimeout, "process timed out")
			} else {
				err = cli.Newf(cli.CodeInternal, "%s", last.Failure)
			}
		}
		problem := cli.FromError(err)
		if status == "" {
			return nil, err
		}
		code = problem.ExitCode()
		receipt = map[string]any{"error": map[string]any{"origin": "leapmux", "code": problem.Code, "message": problem.Message, "disposition": "outcome_unknown"}}
	default:
		code = int(last.GetExitCode())
		result := map[string]any{"origin": "child", "outcome": "exited", "exit_code": code, "signal": last.Signal}
		receipt = map[string]any{"data": result}
		if inv.Printer.Format != cli.FormatText {
			if err = inv.Printer.Record(result); err != nil {
				return nil, err
			}
			if code != 0 {
				code = cli.ExitFailure
			}
		}
	}
	if status != "" {
		data, err := json.Marshal(receipt)
		if err != nil {
			return nil, err
		}
		if err = atomicfile.CreateFileDurable(status, append(data, '\n'), 0600); err != nil {
			return nil, err
		}
	}
	if code != 0 {
		return nil, &cli.ExitStatus{Code: code}
	}
	return nil, nil
}

func streamProcess(ctx context.Context, inv *cli.Invocation, w workerCall, spec *pb.ProcessSpec, last *pb.ExecuteProcessResponse) error {
	const method = rpc.WorkerDevelopmentServiceExecuteProcessProcedure
	var first pb.ExecuteProcessResponse
	if err := w.Call(ctx, method, &pb.ExecuteProcessRequest{Start: spec}, &first); err != nil {
		return err
	}
	if first.Id == "" || first.ChunkLimit <= 0 || first.ChunkLimit > 64<<10 {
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
		go func() {
			buf := make([]byte, first.ChunkLimit)
			for ctx.Err() == nil {
				n, readErr := inv.Stdin.Read(buf)
				if readErr != nil && readErr != io.EOF {
					cancel(readErr)
					return
				}
				if ctx.Err() != nil {
					return
				}
				req := &pb.ExecuteProcessRequest{Id: first.Id, Input: buf[:n], Eof: readErr == io.EOF}
				if err := w.Call(ctx, method, req, &pb.ExecuteProcessResponse{}); err != nil {
					cancel(err)
					return
				}
				if readErr == io.EOF {
					return
				}
			}
		}()
	}
	for {
		// An idle read has an empty protobuf payload. WorkerCall skips decoding it.
		last.Reset()
		if err := w.Call(ctx, method, &pb.ExecuteProcessRequest{Id: first.Id}, last); err != nil {
			if cause := context.Cause(ctx); cause != nil {
				return cause
			}
			return err
		}
		if last.ExitCode != nil || last.TimedOut || last.Failure != "" {
			return nil
		}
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
