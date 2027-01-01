package cmd

import (
	"cmp"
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
	"github.com/leapmux/leapmux/internal/cli/control/resolve"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/util/termsanitize"
)

func newAgentBtwCommand() *cobra.Command {
	return cli.NewLeaf(cli.Leaf{
		Use:      "btw <agent> <question>",
		Short:    "Ask a read-only question in a side chat without interrupting the agent",
		Long:     "Ask a read-only question in a side chat without interrupting the agent.\n\nThe question and its answer appear in Side Chats in the app for 30 days.",
		Examples: []cli.Example{{Command: `leapmux agent btw 87a19d5f "What is this change testing?"`}},
		Flags: func(fs *pflag.FlagSet) {
			fs.Duration("timeout", 90*time.Second, "maximum time for the answer")
			addTargetWorkspaceFlag(fs)
		},
		Complete: completeTargets,
		Run:      runAgentBtw,
	})
}

type btwReply struct {
	Text       string `json:"text"`
	Provider   string `json:"provider"`
	Model      string `json:"model,omitempty"`
	DurationMS uint64 `json:"duration_ms"`
	SideChatID string `json:"side_chat_id"`
}

func runAgentBtw(inv *cli.Invocation) (any, error) {
	question := strings.TrimSpace(inv.Args[1])
	if question == "" {
		return nil, cli.Usagef("a question cannot be empty")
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
	target, err := setup.resolveTab(resolve.KindAgent, inv.Args[0], resolve.Need{WorkerID: true, WorkspaceID: true})
	if err != nil {
		return nil, err
	}
	request := &v1.AskSideChatRequest{
		ChatId: id.Generate(), TurnId: id.Generate(),
		AgentId: target.ID, Question: question, TimeoutSeconds: uint32((timeout + time.Second - 1) / time.Second),
	}
	var turn *v1.SideChatTurn
	err = withWorkerChannel(setup.ctx, s.c, target.WorkerID, func(w workerCall) error {
		info, err := readAgentInfo(func(method string, in, out proto.Message) error { return w.Call(setup.ctx, method, in, out) }, target.ID)
		if err != nil {
			return err
		}
		request.Create = &v1.SideChatCreation{
			WorkspaceId: target.WorkspaceID,
			Source: &v1.SideChatSource{Subject: &v1.SideChatSource_Unanchored{Unanchored: &v1.SideChatUnanchoredSource{
				Kind: v1.SideChatSourceKind_SIDE_CHAT_SOURCE_KIND_BTW, Label: "/btw in " + cmp.Or(info.GetTitle(), target.ID),
			}}},
		}
		// The Worker ends the turn at the timeout. The extra time lets its result arrive.
		ctx, cancel := context.WithTimeout(s.ctx, timeout+5*time.Second)
		defer cancel()
		write := func(delta string) error {
			if inv.Printer.Format != cli.FormatText {
				return nil
			}
			_, err := fmt.Fprint(inv.Printer.Out, termsanitize.Text(delta))
			return err
		}
		turn, err = askInSideChat(ctx, w, request, write)
		if connect.CodeOf(err) == connect.CodeFailedPrecondition {
			return cli.FromError(err).WithExitCode(cli.ExitRefused)
		}
		return err
	})
	if err != nil {
		return nil, err
	}
	if inv.Printer.Format == cli.FormatText {
		if _, err := fmt.Fprintln(inv.Printer.Out); err != nil {
			return nil, err
		}
	}
	switch turn.GetState() {
	case v1.SideChatTurnState_SIDE_CHAT_TURN_STATE_ANSWERED:
	case v1.SideChatTurnState_SIDE_CHAT_TURN_STATE_STOPPED:
		return nil, cli.Newf(cli.CodeConflict, "The answer was stopped.").WithExitCode(cli.ExitFailure)
	default:
		return nil, cli.Newf(cli.CodeUnavailable, "%s", turn.GetFailure()).WithExitCode(cli.ExitFailure)
	}
	if inv.Printer.Format == cli.FormatText {
		return nil, nil
	}
	return btwReply{
		Text: turn.GetAnswer(), Provider: enumToken(turn.GetAgentProvider()), Model: turn.GetModel(), DurationMS: turn.GetDurationMs(),
		SideChatID: request.GetChatId(),
	}, nil
}

// askInSideChat asks, and writes the answer as it grows until the turn ends. The Worker continues an answer
// whose reader went away, so the end of ctx stops the turn.
func askInSideChat(ctx context.Context, w workerCall, req *v1.AskSideChatRequest, write func(string) error) (*v1.SideChatTurn, error) {
	err := w.Call(ctx, rpc.WorkerAgentServiceAskSideChatProcedure, req, &v1.AskSideChatResponse{})
	var turn *v1.SideChatTurn
	if err == nil {
		turn, err = watchSideChatTurn(ctx, w, req.GetChatId(), req.GetTurnId(), write)
	}
	if ctx.Err() == nil {
		return turn, err
	}
	stopCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	// The command ends with the reason of ctx. A failed stop leaves an answer that ends at its own timeout.
	_ = w.Call(stopCtx, rpc.WorkerAgentServiceStopSideChatProcedure, &v1.StopSideChatRequest{ChatId: req.GetChatId(), TurnId: req.GetTurnId()}, &v1.StopSideChatResponse{})
	return nil, ctx.Err()
}

func watchSideChatTurn(ctx context.Context, w workerCall, chatID, turnID string, write func(string) error) (*v1.SideChatTurn, error) {
	payload, err := proto.Marshal(&v1.WatchSideChatRequest{ChatId: chatID})
	if err != nil {
		return nil, err
	}
	type result struct {
		turn *v1.SideChatTurn
		err  error
	}
	results := make(chan result, 1)
	var once sync.Once
	finish := func(turn *v1.SideChatTurn, err error) { once.Do(func() { results <- result{turn, err} }) }
	written := 0
	// apply writes the text of one event, and returns the turn when it ended.
	apply := func(event *v1.SideChatEvent) (*v1.SideChatTurn, error) {
		if delta := event.GetTextDelta(); delta.GetTurnId() == turnID {
			written += len(delta.GetText())
			return nil, write(delta.GetText())
		}
		for _, turn := range event.GetSnapshot().GetTurns() {
			if turn.GetId() != turnID {
				continue
			}
			// A snapshot repeats the text that the deltas brought.
			if answer := turn.GetAnswer(); len(answer) > written {
				rest := answer[written:]
				written = len(answer)
				if err := write(rest); err != nil {
					return nil, err
				}
			}
			if turn.GetState() != v1.SideChatTurnState_SIDE_CHAT_TURN_STATE_RUNNING {
				return turn, nil
			}
		}
		return nil, nil
	}
	callbacks := innerstream.Callbacks{
		OnFrame: func(frame *v1.InnerStreamMessage) bool {
			if rejection := inBandRPCError(frame.GetError()); rejection != nil {
				finish(nil, rejection)
				return true
			}
			var event v1.SideChatEvent
			if err := proto.Unmarshal(frame.GetPayload(), &event); err != nil {
				finish(nil, err)
				return false
			}
			if turn, err := apply(&event); turn != nil || err != nil {
				finish(turn, err)
			}
			return frame.GetEnd()
		},
		OnRejected: func(err error) { finish(nil, inBandError(err)) },
		OnClosed: func(err error) {
			if err == nil {
				err = errors.New("the side chat closed before the answer was complete")
			}
			finish(nil, err)
		},
		OnCancel: func(err error) { finish(nil, err) },
	}
	var stream *innerstream.Stream
	if w.ipc != nil {
		client, err := w.ipc.ControlIPCStreamService()
		if err != nil {
			return nil, err
		}
		stream, err = innerstream.OpenLocalIPC(ctx, client, w.workerID, rpc.WorkerAgentServiceWatchSideChatProcedure, payload, callbacks)
		if err != nil {
			return nil, err
		}
	} else {
		stream, err = innerstream.OpenChannel(ctx, w.ch, rpc.WorkerAgentServiceWatchSideChatProcedure, payload, callbacks)
		if err != nil {
			return nil, err
		}
	}
	defer stream.Cancel()
	select {
	case ended := <-results:
		return ended.turn, ended.err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}
