package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"runtime/debug"
	"strings"
	"sync"
	"time"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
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
	timeout     time.Duration
	askedAt     time.Time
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
	// stopLaunch ends the context that the process started with.
	stopLaunch context.CancelFunc
}

func (h *sideChatHelper) started(process agent.Agent) {
	h.process, h.exited = process, make(chan struct{})
	go func() {
		defer close(h.exited)
		_ = process.Wait()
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
	changed, err := svc.Queries.SettleSideChatTurn(bgCtx(), db.SettleSideChatTurnParams{
		ID:         req.run.turnID,
		State:      outcome.state,
		Answer:     strings.ToValidUTF8(req.run.sink.progress().text, "\uFFFD"),
		Failure:    outcome.failure,
		Model:      req.run.modelName(),
		DurationMs: max(0, svc.Clock.Now().Sub(req.askedAt).Milliseconds()),
		Running:    leapmuxv1.SideChatTurnState_SIDE_CHAT_TURN_STATE_RUNNING,
	})
	if err != nil {
		// The next question of this chat marks the turn as failed.
		slog.Error("store the end of a side chat turn", "turn_id", req.run.turnID, "error", err)
	}
	svc.sideChats.release(req.run)
	// A deleted chat has no row, and its delete already told everybody.
	if changed > 0 {
		svc.PrivateEvents.PublishSideChatChanged(req.owner, req.run.chatID, req.workspaceID, false)
		svc.sideChats.turnsChanged(req.run.chatID)
	}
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

	registry := svc.Agents.Registry()
	opts := svc.baseAgentOptions("side-chat-"+run.turnID, req.agent.WorkingDir, req.agent.AgentProvider)
	opts.Options = loadOptions(registry, req.agent.Options, req.agent.AgentProvider)
	opts.SideQuestionText = run.sink.appendText
	launchCtx, stopLaunch := context.WithCancel(ctx)
	helper.stopLaunch = stopLaunch
	process, err := svc.Agents.StartSideQuestion(launchCtx, opts, agent.NewProviderServices(run.sink))
	if err != nil {
		if ctx.Err() != nil {
			return sideChatOutcomeOf(context.Cause(ctx))
		}
		return sideChatFailure(svc.Agents.RedactProbeError(ctx, req.agent.AgentProvider, opts, err))
	}
	helper.started(process)
	if ctx.Err() != nil {
		return sideChatOutcomeOf(context.Cause(ctx))
	}
	model := agent.CurrentOptions(process.OptionGroups())[agent.OptionIDModel]
	run.model.Store(&model)
	if _, err := process.SendInput(agent.Input{Text: prompt}); err != nil {
		if ctx.Err() != nil {
			return sideChatOutcomeOf(context.Cause(ctx))
		}
		return sideChatFailure(sideChatFailedPrompt)
	}

	exited := false
	for {
		progress := run.sink.progress()
		switch {
		case progress.overflow:
			return sideChatFailure(sideChatFailedOverflow)
		case progress.settled && !progress.failed && progress.text != "":
			// A complete answer wins against a stop that arrives at the same time.
			return sideChatOutcome{state: leapmuxv1.SideChatTurnState_SIDE_CHAT_TURN_STATE_ANSWERED}
		case ctx.Err() != nil:
			return sideChatOutcomeOf(context.Cause(ctx))
		case progress.settled:
			return sideChatFailure(sideChatFailedEmpty)
		case exited:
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

// sideQuerySink receives the output of a helper. It keeps the text in memory and refuses every control
// request, so a helper never writes to a transcript and never waits for the user.
type sideQuerySink struct {
	agent.NopServiceFacets
	plugin agent.Provider
	// changed wakes the one reader that waits for the end of the turn.
	changed chan struct{}
	// onText tells the watches that the text grew. It can be nil.
	onText func()

	mu           sync.Mutex
	queue        agent.OutputQueue
	text         strings.Builder
	fallbackText string
	session      string
	settled      bool
	failed       bool
	overflow     bool
}

func newSideQuerySink(plugin agent.Provider, onText func()) *sideQuerySink {
	return &sideQuerySink{plugin: plugin, changed: make(chan struct{}, 1), onText: onText}
}

// sideQueryProgress is the state of a helper's turn at one moment.
type sideQueryProgress struct {
	text string
	// settled means that the turn ended, and failed that it ended without a complete answer.
	settled, failed bool
	// overflow means that the answer passed the limit. Such a turn is always settled and failed, so the
	// result does not depend on which goroutine reads it first.
	overflow bool
}

func (s *sideQuerySink) signal() {
	select {
	case s.changed <- struct{}{}:
	default:
	}
	if s.onText != nil {
		s.onText()
	}
}

func (s *sideQuerySink) recordOverflowLocked() {
	s.settled, s.failed, s.overflow = true, true, true
}

func (s *sideQuerySink) appendText(delta string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.settled {
		return
	}
	if len(delta) > maxSideChatAnswerBytes-s.text.Len() {
		s.recordOverflowLocked()
	} else {
		s.text.WriteString(delta)
	}
	s.signal()
}

func (s *sideQuerySink) progress() sideQueryProgress {
	s.mu.Lock()
	defer s.mu.Unlock()
	return sideQueryProgress{text: s.text.String(), settled: s.settled, failed: s.failed, overflow: s.overflow}
}

func (s *sideQuerySink) PublishControlRequest(agent.ControlRequest) error {
	return agent.ErrCatalogProbeControlRefused
}

func (s *sideQuerySink) OutputQueue() *agent.OutputQueue { return &s.queue }

func (s *sideQuerySink) MessageSessionID() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.session
}

func (s *sideQuerySink) UpdateSessionID(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.session = id
}

func (s *sideQuerySink) PersistMessage(source leapmuxv1.MessageSource, content agent.MessageContent, _ agent.SpanInfo) error {
	if source == leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT && s.plugin != nil && len(content.Original) > 0 {
		if text, ok := agent.ReplyText(s.plugin, content); ok && text != "" {
			s.mu.Lock()
			if !s.settled {
				s.fallbackText = text
			}
			s.mu.Unlock()
		}
	}
	return nil
}

func (s *sideQuerySink) PersistTurnEnd(content agent.MessageContent, _ agent.SpanInfo) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.overflow {
		return nil
	}
	s.settled = true
	s.failed = content.Completion == agent.MessageCompletionError || content.Completion == agent.MessageCompletionInterrupted
	var resultFrame struct {
		IsError bool   `json:"is_error"`
		Result  string `json:"result"`
	}
	if len(content.Original) > 0 && json.Unmarshal(content.Original, &resultFrame) == nil && resultFrame.IsError {
		s.failed = true
	}
	if !s.failed && s.text.Len() == 0 {
		fallback := ""
		if s.plugin != nil && len(content.Original) > 0 {
			if text, ok := agent.ReplyText(s.plugin, content); ok && text != "" {
				fallback = text
			}
		}
		if fallback == "" {
			fallback = s.fallbackText
		}
		if fallback == "" {
			fallback = resultFrame.Result
		}
		if len(fallback) > maxSideChatAnswerBytes {
			s.recordOverflowLocked()
		} else {
			s.text.WriteString(fallback)
		}
	}
	s.signal()
	return nil
}

func (s *sideQuerySink) PersistTurnEndUnpublished(content agent.MessageContent, span agent.SpanInfo) error {
	return s.PersistTurnEnd(content, span)
}

func (s *sideQuerySink) TranscriptScopeFor(captured agent.CapturedTranscript) (agent.TranscriptScope, error) {
	writer := captured.TranscriptWriter()
	if writer == nil {
		writer = s
	}
	return sideQueryTranscriptScope{writer: writer}, nil
}

func (s *sideQuerySink) HistoricalTranscriptScopeFor(captured agent.CapturedTranscript) (agent.TranscriptScope, error) {
	return s.TranscriptScopeFor(captured)
}

func (*sideQuerySink) GoalWriterFor(agent.CapturedTranscript) (agent.CapturedGoalWriter, error) {
	return sideQueryGoalWriter{}, nil
}

type sideQueryTranscriptScope struct {
	agent.NopServiceFacets
	writer agent.TranscriptServices
}

func (s sideQueryTranscriptScope) CaptureTranscript(content agent.MessageContent, span agent.SpanInfo) (agent.CapturedTranscript, error) {
	if content.WriteReceipt != nil {
		return agent.CaptureTranscriptWithReceipt(s.writer, content, span)
	}
	return agent.CaptureTranscript(s.writer, content, span), nil
}

type sideQueryGoalWriter struct{}

func (sideQueryGoalWriter) UpsertGoal(agent.GoalUpdate) error { return nil }
func (sideQueryGoalWriter) ClearGoal() error                  { return nil }
