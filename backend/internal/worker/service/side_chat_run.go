package service

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"runtime/debug"
	"strings"
	"time"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/logging"
	"github.com/leapmux/leapmux/internal/util/ptrconv"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/agent"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
)

// maxSideChatAnswerBytes limits the answer of one turn.
const maxSideChatAnswerBytes = 256 << 10

// The sentences that the user reads below a failed turn.
const (
	sideChatFailedTimeout  = "The answer took too long and was stopped."
	sideChatFailedOverflow = "The answer is too long. Ask a narrower question."
	sideChatFailedOwner    = "The Worker has a new owner, so the answer was stopped."
	sideChatFailedFolder   = "LeapMux started to delete the folder of the agent, so the answer was stopped."
	sideChatFailedWorker   = "The Worker stopped before the answer was complete."
	sideChatFailedExit     = "The agent stopped before the answer was complete."
	sideChatFailedEmpty    = "The agent ended without an answer."
	sideChatFailedPrompt   = "The agent did not accept the question."
	sideChatFailedInternal = "The Worker could not finish the answer."
)

// sideChatTurnRequest holds what one run needs. Nothing in it belongs to the call that asked.
type sideChatTurnRequest struct {
	run         *sideChatRun
	owner       userid.UserID
	workspaceID string
	agent       db.Agent
	source      *leapmuxv1.SideChatSource
	question    string
	// settings are the provider and the options of the helper. The agent gives only its directory and its messages.
	settings sideChatSettings
	timeout  time.Duration
	askedAt  time.Time
}

type sideChatOutcome struct {
	state   leapmuxv1.SideChatTurnState
	failure string
}

func sideChatFailure(sentence string) sideChatOutcome {
	return sideChatOutcome{state: leapmuxv1.SideChatTurnState_SIDE_CHAT_TURN_STATE_FAILED, failure: sentence}
}

// sideChatOutcomeOf translates the cause that canceled a run.
func sideChatOutcomeOf(cause error) sideChatOutcome {
	switch {
	case errors.Is(cause, errSideChatStopped), errors.Is(cause, errSideChatDeleted):
		return sideChatOutcome{state: leapmuxv1.SideChatTurnState_SIDE_CHAT_TURN_STATE_STOPPED}
	case errors.Is(cause, context.DeadlineExceeded):
		return sideChatFailure(sideChatFailedTimeout)
	case errors.Is(cause, errSideChatOwnerChanged):
		return sideChatFailure(sideChatFailedOwner)
	case errors.Is(cause, errSideChatFolderDeleted):
		return sideChatFailure(sideChatFailedFolder)
	case errors.Is(cause, errSideChatShutdown):
		return sideChatFailure(sideChatFailedWorker)
	default:
		return sideChatFailure(sideChatFailedInternal)
	}
}

// sideChatHelper is the isolated agent process of one turn.
type sideChatHelper struct {
	process agent.Agent
	exited  chan struct{}
	// waitErr is the error of the exit. Read it only after exited closed.
	waitErr error
	// stopLaunch ends the context that the process started with.
	stopLaunch context.CancelFunc
}

func (h *sideChatHelper) started(process agent.Agent) {
	h.process, h.exited = process, make(chan struct{})
	go func() {
		defer close(h.exited)
		h.waitErr = process.Wait()
	}()
}

// stop ends the process and waits for it.
func (h *sideChatHelper) stop() {
	if h.process != nil {
		h.process.Stop()
		<-h.exited
	}
	if h.stopLaunch != nil {
		h.stopLaunch()
	}
}

// runSideChat answers one turn and stores the result. The turn ends before the helper does, because a
// helper can take seconds to exit, and a follow-up to a complete answer must not wait for it.
func (svc *Service) runSideChat(ctx context.Context, req sideChatTurnRequest) {
	defer svc.Cleanup.Done()
	defer req.run.cancel(nil)
	defer svc.sideChats.helperExited(req.run)
	helper := &sideChatHelper{}
	defer helper.stop()
	outcome := sideChatFailure(sideChatFailedInternal)
	defer func() {
		// The dispatcher recovers only inside a handler, so a panic here would end the Worker.
		if recovered := recover(); recovered != nil {
			// The value of the panic can quote the question, so only its type goes to the log.
			slog.Error("side chat turn panicked", "turn_id", req.run.turnID, "panic_type", fmt.Sprintf("%T", recovered), "stack", string(debug.Stack()))
			outcome = sideChatFailure(sideChatFailedInternal)
		}
		svc.settleSideChat(req, outcome)
	}()
	outcome = svc.answerSideChat(ctx, req, helper)
}

func (svc *Service) settleSideChat(req sideChatTurnRequest, outcome sideChatOutcome) {
	changed, err := svc.storeSideChatEnd(req, outcome)
	if err != nil {
		// The next question of this chat marks the turn as failed.
		slog.Error("store the end of a side chat turn", "turn_id", req.run.turnID, "error", err)
	}
	svc.sideChats.release(req.run)
	// A deleted chat has no row, and its delete already told everybody.
	if changed {
		svc.PrivateEvents.PublishSideChatChanged(req.owner, req.run.chatID, req.workspaceID)
		svc.sideChats.turnsChanged(req.run.chatID)
	}
}

// storeSideChatEnd stores the result of a turn. The step that repeats the answer goes away with it.
func (svc *Service) storeSideChatEnd(req sideChatTurnRequest, outcome sideChatOutcome) (bool, error) {
	result := req.run.sink.result()
	ctx := bgCtx()
	tx, err := svc.DB.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback() }()
	q := svc.Queries.WithTx(tx)
	changed, err := q.SettleSideChatTurn(ctx, db.SettleSideChatTurnParams{
		ID:             req.run.turnID,
		State:          outcome.state,
		Answer:         strings.ToValidUTF8(result.text, "\uFFFD"),
		Failure:        strings.ToValidUTF8(outcome.failure, "\uFFFD"),
		Options:        marshalOptions(req.run.options()),
		StepsTruncated: ptrconv.BoolToInt64(result.stepsTruncated),
		DurationMs:     max(0, svc.Clock.Now().Sub(req.askedAt).Milliseconds()),
		Running:        leapmuxv1.SideChatTurnState_SIDE_CHAT_TURN_STATE_RUNNING,
	})
	if err != nil || changed == 0 {
		return false, err
	}
	if result.answerStep > 0 {
		if err := q.DeleteSideChatStep(ctx, db.DeleteSideChatStepParams{TurnID: req.run.turnID, Ordinal: result.answerStep}); err != nil {
			return false, err
		}
	}
	return true, tx.Commit()
}

// answerSideChat starts the helper, gives it the prompt, and waits for the end of its turn.
func (svc *Service) answerSideChat(ctx context.Context, req sideChatTurnRequest, helper *sideChatHelper) sideChatOutcome {
	run := req.run
	timer := svc.Clock.AfterFunc(req.timeout, func() { run.cancel(context.DeadlineExceeded) }, "side chat")
	defer timer.Stop("side chat")

	prompt, err := svc.sideChatPrompt(ctx, req)
	if ctx.Err() != nil {
		return sideChatOutcomeOf(context.Cause(ctx))
	}
	if err != nil {
		slog.Error("read the context of a side chat turn", "turn_id", run.turnID, "error", err)
		return sideChatFailure(sideChatFailedInternal)
	}

	opts := svc.baseAgentOptions("side-chat-"+run.turnID, req.agent.WorkingDir, req.settings.provider)
	opts.Options = req.settings.options
	opts.SideQuestionText = run.sink.appendText
	launchCtx, stopLaunch := context.WithCancel(ctx)
	helper.stopLaunch = stopLaunch
	process, err := svc.Agents.StartSideQuestion(launchCtx, opts, agent.NewProviderServices(run.sink))
	if err != nil {
		if ctx.Err() != nil {
			return sideChatOutcomeOf(context.Cause(ctx))
		}
		return sideChatFailure(svc.Agents.RedactProbeError(ctx, req.settings.provider, opts, err))
	}
	helper.started(process)
	if ctx.Err() != nil {
		return sideChatOutcomeOf(context.Cause(ctx))
	}
	if started := startedSideChatOptions(svc.Agents.Registry(), req.settings, process.OptionGroups()); !maps.Equal(started, run.planned) {
		run.started.Store(&started)
		// Only a snapshot carries the options, and the card already shows the planned ones.
		svc.sideChats.turnsChanged(run.chatID)
	}
	run.sink.expectAnswer()
	if _, err := process.SendInput(agent.Input{Text: prompt}); err != nil {
		if ctx.Err() != nil {
			return sideChatOutcomeOf(context.Cause(ctx))
		}
		slog.Warn("a side chat helper refused the question", "turn_id", run.turnID, "provider", req.settings.provider, "error", err)
		return sideChatFailure(sideChatFailedPrompt)
	}

	exited := false
	for {
		progress := run.sink.progress()
		switch {
		case progress.end == sideChatEndOverflowed:
			return sideChatFailure(sideChatFailedOverflow)
		case progress.end == sideChatEndAnswered && progress.text != "":
			// A complete answer wins against a stop that arrives at the same time.
			return sideChatOutcome{state: leapmuxv1.SideChatTurnState_SIDE_CHAT_TURN_STATE_ANSWERED}
		case ctx.Err() != nil:
			return sideChatOutcomeOf(context.Cause(ctx))
		case progress.end == sideChatEndFailed:
			return sideChatFailure(cmp.Or(progress.reason, sideChatFailedExit))
		case progress.end == sideChatEndAnswered:
			return sideChatFailure(cmp.Or(progress.reason, sideChatFailedEmpty))
		case exited:
			// The standard error is the text of another program. It can quote the conversation.
			slog.Warn("a side chat helper exited before the end of its turn", "turn_id", run.turnID, "provider", req.settings.provider,
				"error", helper.waitErr, "stderr", logging.ConsoleOnly(process.Stderr()))
			return sideChatFailure(sideChatFailedExit)
		}
		select {
		case <-ctx.Done():
		case <-run.sink.changed:
		case <-helper.exited:
			// The provider can append output between the last read and the exit, so read once more.
			exited = true
		}
	}
}
