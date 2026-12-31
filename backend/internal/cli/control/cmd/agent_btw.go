package cmd

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"connectrpc.com/connect/v2"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	"google.golang.org/protobuf/proto"

	v1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	rpc "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/cli/control/innerstream"
	"github.com/leapmux/leapmux/util/termsanitize"
)

func newAgentBtwCommand() *cobra.Command {
	return cli.NewLeaf(cli.Leaf{
		Use:      "btw <agent> <question>",
		Short:    "Ask a read-only side question without interrupting the agent",
		Examples: []cli.Example{{Command: `leapmux agent btw 87a19d5f "What is this change testing?"`}},
		Flags: func(fs *pflag.FlagSet) {
			fs.Duration("timeout", 90*time.Second, "maximum time for the side question")
			addTargetWorkspaceFlag(fs)
		},
		Complete: completeTargets,
		Run:      runAgentBtw,
	})
}

type sideQuestionReply struct {
	Text       string `json:"text"`
	Provider   string `json:"provider"`
	Model      string `json:"model,omitempty"`
	DurationMS uint64 `json:"duration_ms"`
}

func runAgentBtw(inv *cli.Invocation) (any, error) {
	question := strings.TrimSpace(inv.Args[1])
	if question == "" {
		return nil, cli.Usagef("a side question cannot be empty")
	}
	timeout, err := inv.Command.Flags().GetDuration("timeout")
	if err != nil {
		return nil, err
	}
	if timeout < 5*time.Second || timeout > 5*time.Minute {
		return nil, cli.Usagef("--timeout must be between 5s and 5m")
	}
	s, setup, closeAll, err := openWaitableSession(inv, true)
	if err != nil {
		return nil, err
	}
	defer closeAll()
	target, err := resolveLiveAgentAttempt(setup, inv.Args[0])
	if err != nil {
		return nil, err
	}
	request := &v1.AskSideQuestionRequest{
		AgentId: target.ID, Question: question, TimeoutSeconds: uint32((timeout + time.Second - 1) / time.Second),
	}
	var done *v1.AskSideQuestionDone
	err = withWorkerChannel(setup.ctx, s.c, target.WorkerID, func(w workerCall) error {
		ctx, cancel := context.WithTimeout(s.ctx, timeout+5*time.Second)
		defer cancel()
		var streamErr error
		write := func(delta string) error {
			if inv.Printer.Format != cli.FormatText {
				return nil
			}
			_, err := fmt.Fprint(inv.Printer.Out, termsanitize.Text(delta))
			return err
		}
		done, streamErr = collectSideQuestion(ctx, w, request, write)
		if connect.CodeOf(streamErr) == connect.CodeFailedPrecondition {
			return cli.FromError(streamErr).WithExitCode(cli.ExitRefused)
		}
		return streamErr
	})
	if err != nil {
		return nil, err
	}
	if inv.Printer.Format == cli.FormatText {
		_, err := fmt.Fprintln(inv.Printer.Out)
		return nil, err
	}
	return sideQuestionReply{Text: done.GetFullText(), Provider: enumToken(done.GetProvider()), Model: done.GetModel(), DurationMS: done.GetDurationMs()}, nil
}

func collectSideQuestion(ctx context.Context, w workerCall, req *v1.AskSideQuestionRequest, write func(string) error) (*v1.AskSideQuestionDone, error) {
	payload, err := proto.Marshal(req)
	if err != nil {
		return nil, err
	}
	results := make(chan error, 1)
	var once sync.Once
	var done *v1.AskSideQuestionDone
	finish := func(err error) { once.Do(func() { results <- err }) }
	callbacks := innerstream.Callbacks{
		OnFrame: func(frame *v1.InnerStreamMessage) bool {
			if rejection := inBandRPCError(frame.GetError()); rejection != nil {
				finish(rejection)
				return true
			}
			var chunk v1.AskSideQuestionChunk
			if err := proto.Unmarshal(frame.GetPayload(), &chunk); err != nil {
				finish(err)
				return false
			}
			if text := chunk.GetTextDelta(); text != "" {
				if err := write(text); err != nil {
					finish(err)
					return false
				}
			}
			if frame.GetEnd() {
				done = chunk.GetDone()
				if done == nil {
					finish(errors.New("the Worker ended the side question without an answer"))
				} else {
					finish(nil)
				}
				return true
			}
			return false
		},
		OnRejected: func(err error) { finish(inBandError(err)) },
		OnClosed: func(err error) {
			if err == nil {
				err = errors.New("the side question stream closed before answering")
			}
			finish(err)
		},
		OnCancel: finish,
	}
	var stream *innerstream.Stream
	if w.ipc != nil {
		client, err := w.ipc.ControlIPCStreamService()
		if err != nil {
			return nil, err
		}
		stream, err = innerstream.OpenLocalIPC(ctx, client, w.workerID, rpc.WorkerAgentServiceAskSideQuestionProcedure, payload, callbacks)
		if err != nil {
			return nil, err
		}
	} else {
		stream, err = innerstream.OpenChannel(ctx, w.ch, rpc.WorkerAgentServiceAskSideQuestionProcedure, payload, callbacks)
		if err != nil {
			return nil, err
		}
	}
	defer stream.Cancel()
	select {
	case err := <-results:
		if err != nil {
			return nil, err
		}
		return done, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}
