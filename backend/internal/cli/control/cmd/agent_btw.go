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
	"github.com/leapmux/leapmux/internal/util/optionids"
	"github.com/leapmux/leapmux/util/termsanitize"
)

func newAgentBtwCommand() *cobra.Command {
	return cli.NewLeaf(cli.Leaf{
		Use:   "btw <agent> <question>",
		Short: "Ask a read-only question in a side chat without interrupting the agent",
		Long:  "Ask a read-only question in a side chat without interrupting the agent.\n\nAnother provider, model, or effort can answer. The settings of the agent do not change, and the answer uses the plan or the credit of the provider that answers.\n\nThe question and its answer appear in Side Chats in the app for 30 days.",
		Examples: []cli.Example{
			{Command: `leapmux agent btw 87a19d5f "What is this change testing?"`},
			{Comment: "Let another model answer, and leave the model of the agent as it is.", Command: `leapmux agent btw 87a19d5f "Is this lock order safe?" --provider codex --effort high`},
		},
		Flags: func(fs *pflag.FlagSet) {
			fs.Duration("timeout", 90*time.Second, "maximum time for the answer")
			fs.String("provider", "", "agent provider that answers (default: the provider of the agent; necessary when that provider cannot answer in a side chat)")
			fs.String("model", "", "model that answers (default: the model of the agent, or the default of another provider)")
			fs.String("effort", "", "reasoning effort of the answer")
			for _, name := range []string{"provider", "model", "effort"} {
				cli.SetFlagGroup(fs, name, "Agent")
			}
			addTargetWorkspaceFlag(fs)
		},
		Complete:     completeTargets,
		FlagComplete: map[string]cobra.CompletionFunc{"provider": completeProviderFlag},
		Run:          runAgentBtw,
	})
}

type btwReply struct {
	Text       string `json:"text"`
	Provider   string `json:"provider"`
	Model      string `json:"model,omitempty"`
	Effort     string `json:"effort,omitempty"`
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
	provider, err := parseProviderFlag(stringFlag(inv, "provider"))
	if err != nil {
		return nil, err
	}
	options := map[string]string{}
	for _, name := range []string{optionids.Model, optionids.Effort} {
		value := strings.TrimSpace(stringFlag(inv, name))
		if value != "" {
			options[name] = value
		} else if inv.Changed(name) {
			return nil, cli.Usagef("--%s is empty", name)
		}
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
		AgentId: target.ID, Question: question, Provider: provider, Options: options, TimeoutSeconds: uint32((timeout + time.Second - 1) / time.Second),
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
		// A remark before a tool call is no part of the answer, so stdout waits for the end of the turn.
		spinner := cli.StartSpinner(inv.Printer, "Asking")
		defer spinner.Stop()
		turn, err = askInSideChat(ctx, w, request, spinner.Update)
		if connect.CodeOf(err) == connect.CodeFailedPrecondition {
			return cli.FromError(err).WithExitCode(cli.ExitRefused)
		}
		return err
	})
	if err != nil {
		return nil, err
	}
	switch turn.GetState() {
	case v1.SideChatTurnState_SIDE_CHAT_TURN_STATE_ANSWERED:
	case v1.SideChatTurnState_SIDE_CHAT_TURN_STATE_STOPPED:
		return nil, unansweredError(cli.CodeConflict, "The answer was stopped.", turn, request.GetChatId())
	default:
		return nil, unansweredError(cli.CodeUnavailable, turn.GetFailure(), turn, request.GetChatId())
	}
	if inv.Printer.Format == cli.FormatText {
		_, err := fmt.Fprintln(inv.Printer.Out, termsanitize.Text(turn.GetAnswer()))
		return nil, err
	}
	return btwReply{
		Text: turn.GetAnswer(), Provider: enumToken(turn.GetAgentProvider()), DurationMS: turn.GetDurationMs(),
		Model: turn.GetOptions()[optionids.Model], Effort: turn.GetOptions()[optionids.Effort],
		SideChatID: request.GetChatId(),
	}, nil
}

// unansweredError reports a turn that ended without a complete answer. Only a complete answer goes to stdout, so a hint
// says where the user can read the partial one.
func unansweredError(code cli.Code, sentence string, turn *v1.SideChatTurn, chatID string) error {
	err := cli.Newf(code, "%s", sentence).WithExitCode(cli.ExitFailure)
	if turn.GetAnswer() != "" {
		err = err.WithHint("The partial answer is in Side Chats in the app, in the side chat %s.", chatID)
	}
	return err
}

// btwActivity describes a step of the helper. The app draws the same step in full, from the format of its provider.
func btwActivity(step *v1.AgentChatMessage) string {
	switch {
	case step.GetAssembledKind() == v1.AssembledMessageKind_ASSEMBLED_MESSAGE_KIND_REASONING:
		return "Thinking"
	case step.GetSpanType() != "":
		return "Running " + step.GetSpanType()
	default:
		return ""
	}
}

// askInSideChat asks, and reports what the helper does until the turn ends. The Worker continues an answer
// whose reader went away, so the end of ctx stops the turn.
func askInSideChat(ctx context.Context, w workerCall, req *v1.AskSideChatRequest, activity func(string)) (*v1.SideChatTurn, error) {
	err := w.Call(ctx, rpc.WorkerAgentServiceAskSideChatProcedure, req, &v1.AskSideChatResponse{})
	var turn *v1.SideChatTurn
	if err == nil {
		turn, err = watchSideChatTurn(ctx, w, req.GetChatId(), req.GetTurnId(), activity)
	}
	// The deadline of ctx travels with the stream, so the other end can report it before ctx ends here.
	timedOut := errors.Is(err, context.DeadlineExceeded) || connect.CodeOf(err) == connect.CodeDeadlineExceeded
	if ctx.Err() == nil && !timedOut {
		return turn, err
	}
	stopCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	// The command ends with the reason of ctx. A failed stop leaves an answer that ends at its own timeout.
	_ = w.Call(stopCtx, rpc.WorkerAgentServiceStopSideChatProcedure, &v1.StopSideChatRequest{ChatId: req.GetChatId(), TurnId: req.GetTurnId()}, &v1.StopSideChatResponse{})
	return nil, cmp.Or(ctx.Err(), err)
}

// watchedSideChatTurn follows the events of one turn.
type watchedSideChatTurn struct {
	turnID   string
	activity func(string)
	lastStep int64
}

// apply reports the activity of one event, and returns the turn when it ended.
func (w *watchedSideChatTurn) apply(event *v1.SideChatEvent) *v1.SideChatTurn {
	// An empty replacement follows the start of a tool call, which the activity shows already.
	if delta := event.GetTextDelta(); delta.GetTurnId() == w.turnID && delta.GetText() != "" {
		w.activity("Answering")
	}
	// The newer form of an earlier step says nothing about the present activity.
	if step := event.GetStep(); step.GetTurnId() == w.turnID && step.GetMessage().GetSeq() > w.lastStep {
		w.lastStep = step.GetMessage().GetSeq()
		if label := btwActivity(step.GetMessage()); label != "" {
			w.activity(label)
		}
	}
	for _, turn := range event.GetSnapshot().GetTurns() {
		if turn.GetId() == w.turnID && turn.GetState() != v1.SideChatTurnState_SIDE_CHAT_TURN_STATE_RUNNING {
			return turn
		}
	}
	return nil
}

var errSideChatClosed = errors.New("the side chat closed before the answer was complete")

func watchSideChatTurn(ctx context.Context, w workerCall, chatID, turnID string, activity func(string)) (*v1.SideChatTurn, error) {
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
	watched := watchedSideChatTurn{turnID: turnID, activity: activity}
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
			if turn := watched.apply(&event); turn != nil {
				finish(turn, nil)
			}
			if frame.GetEnd() {
				// The stream reports an end to this callback alone. A finished turn in the same frame wins.
				finish(nil, errSideChatClosed)
				return true
			}
			return false
		},
		OnRejected: func(err error) { finish(nil, inBandError(err)) },
		OnClosed: func(err error) {
			finish(nil, cmp.Or(err, errSideChatClosed))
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
