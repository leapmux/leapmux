package service

import (
	"log/slog"
	"strings"
	"sync"

	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/agent"
)

// The steps of one turn that the Worker saves. Beyond a limit, the answer continues without them.
const (
	maxSideChatSteps     = 200
	maxSideChatStepBytes = 4 << 20
)

// sideChatStepStore builds and saves the steps of one turn. A sink without one keeps no steps.
type sideChatStepStore struct {
	// build returns the message as the transcript of an agent holds it.
	build func(leapmuxv1.MessageSource, agent.MessageContent, agent.SpanInfo) *leapmuxv1.AgentChatMessage
	save  func(*leapmuxv1.AgentChatMessage) error
}

// sideQuerySink receives the output of a helper. It keeps the text in memory and refuses every control
// request, so a helper never writes to a transcript and never waits for the user.
//
// The answer is the last message with a reply. A helper also writes remarks before its tool calls, and each
// one leaves the answer when the next message starts.
type sideQuerySink struct {
	agent.NopServiceFacets
	plugin agent.Provider
	// changed wakes the one reader that waits for the end of the turn.
	changed chan struct{}
	// onText tells the watches that the output changed. It can be nil.
	onText func()
	steps  sideChatStepStore

	mu      sync.Mutex
	queue   agent.OutputQueue
	session string

	// running is the streamed text of the message that is not complete yet.
	running strings.Builder
	// toolFollows means that a tool call came after the running text, so the next text starts another message.
	toolFollows bool
	// last is the newest complete message with a reply, and lastStep its ordinal among the steps.
	last     string
	lastStep int64
	// lastShown means that nothing came after last, so last is the answer until something does.
	lastShown bool
	// epoch grows when the shown text is no longer an extension of the text before.
	epoch uint64

	saved          []*leapmuxv1.AgentChatMessage
	savedBytes     int
	stepsTruncated bool

	settled  bool
	failed   bool
	overflow bool
	final    string
}

func newSideQuerySink(plugin agent.Provider, onText func()) *sideQuerySink {
	return &sideQuerySink{plugin: plugin, changed: make(chan struct{}, 1), onText: onText}
}

// sideQueryProgress is the state of a helper's turn at one moment.
type sideQueryProgress struct {
	// text is the answer as far as it is known. While a tool runs, it is empty.
	text string
	// epoch changes when text replaces the text before, and does not extend it.
	epoch uint64
	// settled means that the turn ended, and failed that it ended without a complete answer.
	settled, failed bool
	// overflow means that the answer passed the limit. Such a turn is always settled and failed, so the
	// result does not depend on which goroutine reads it first.
	overflow bool
}

// sideQueryResult is what the Worker stores at the end of a turn.
type sideQueryResult struct {
	text string
	// answerStep is the step that holds the same text as the answer. Zero means that no step does.
	answerStep     int64
	stepsTruncated bool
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

func (s *sideQuerySink) shownLocked() string {
	switch {
	case s.settled && !s.overflow:
		return s.final
	case s.running.Len() > 0:
		return s.running.String()
	case s.lastShown:
		return s.last
	default:
		return ""
	}
}

// changeLocked runs change, and starts a new epoch when the shown text did not only grow.
func (s *sideQuerySink) changeLocked(change func()) {
	before := s.shownLocked()
	change()
	if !strings.HasPrefix(s.shownLocked(), before) {
		s.epoch++
	}
}

func (s *sideQuerySink) recordOverflowLocked() {
	s.settled, s.failed, s.overflow = true, true, true
}

// appendText receives the text of the running message.
func (s *sideQuerySink) appendText(delta string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.settled || delta == "" {
		return
	}
	if s.toolFollows || s.lastShown {
		s.changeLocked(func() {
			if s.running.Len() > 0 {
				s.last, s.lastStep = agent.TrimJavaScriptSpace(s.running.String()), 0
				s.running.Reset()
			}
			s.toolFollows, s.lastShown = false, false
		})
	}
	if len(delta) > maxSideChatAnswerBytes-s.running.Len() {
		s.recordOverflowLocked()
	} else {
		s.running.WriteString(delta)
	}
	s.signal()
}

func (s *sideQuerySink) progress() sideQueryProgress {
	s.mu.Lock()
	defer s.mu.Unlock()
	return sideQueryProgress{text: s.shownLocked(), epoch: s.epoch, settled: s.settled, failed: s.failed, overflow: s.overflow}
}

// result returns what remains of a turn that ended, or that somebody stopped: the last message.
func (s *sideQuerySink) result() sideQueryResult {
	s.mu.Lock()
	defer s.mu.Unlock()
	result := sideQueryResult{text: s.final, stepsTruncated: s.stepsTruncated}
	if !s.settled || s.overflow {
		if result.text = s.running.String(); result.text == "" {
			result.text = s.last
		}
	}
	if result.text != "" && agent.TrimJavaScriptSpace(result.text) == s.last {
		result.answerStep = s.lastStep
	}
	return result
}

// stepsAfter returns the saved steps after the first n.
func (s *sideQuerySink) stepsAfter(n int) []*leapmuxv1.AgentChatMessage {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.saved[min(n, len(s.saved)):]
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

func (s *sideQuerySink) replyText(content agent.MessageContent) string {
	if s.plugin == nil || len(content.Original) == 0 {
		return ""
	}
	text, _ := agent.ReplyText(s.plugin, content)
	return text
}

// turnEndText returns the text of a turn end, for a turn whose messages held no reply.
func (s *sideQuerySink) turnEndText(content agent.MessageContent) string {
	if s.plugin == nil || len(content.Original) == 0 {
		return ""
	}
	return s.plugin.TurnEndText(content)
}

func (s *sideQuerySink) PersistMessage(source leapmuxv1.MessageSource, content agent.MessageContent, span agent.SpanInfo) error {
	fromAgent := source == leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT
	// Without a tool call, a message of the user is the prompt, which the turn already holds. Some providers store
	// the result of a tool call as a message of the user.
	if !fromAgent && span.SpanID == "" {
		return nil
	}
	reply := ""
	if fromAgent {
		reply = s.replyText(content)
	}
	var message *leapmuxv1.AgentChatMessage
	if s.steps.build != nil {
		if content.AgentSessionID == "" {
			content.AgentSessionID = s.MessageSessionID()
		}
		message = s.steps.build(source, content, span)
	}
	if step := s.addMessage(reply, message, span); step != nil {
		// A slow write must not hold back the text, so it happens outside the lock.
		if err := s.steps.save(step); err != nil {
			slog.Warn("save a step of a side chat", "error", err)
			s.mu.Lock()
			s.stepsTruncated = true
			s.mu.Unlock()
		}
	}
	return nil
}

// addMessage records a complete message, and returns the step to save. The limits leave none.
func (s *sideQuerySink) addMessage(reply string, message *leapmuxv1.AgentChatMessage, span agent.SpanInfo) *leapmuxv1.AgentChatMessage {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.settled {
		return nil
	}
	var ordinal int64
	if message != nil && !s.stepsTruncated {
		message.Seq = int64(len(s.saved) + 1)
		size := proto.Size(message)
		if len(s.saved) >= maxSideChatSteps || size > maxSideChatStepBytes-s.savedBytes {
			s.stepsTruncated = true
			message = nil
		} else {
			ordinal = message.Seq
			s.saved = append(s.saved, message)
			s.savedBytes += size
		}
	} else {
		message = nil
	}
	s.changeLocked(func() {
		switch {
		case reply != "":
			s.completeLocked(reply, ordinal)
		case span.SpanID != "":
			s.toolFollows = s.running.Len() > 0
			s.lastShown = false
		}
	})
	s.signal()
	return message
}

// completeLocked ends a message with the text reply. The queue of a provider can deliver the message after the
// first text of the next one, so running can hold another text, or both.
func (s *sideQuerySink) completeLocked(reply string, ordinal int64) {
	running := strings.TrimLeftFunc(s.running.String(), isTrimmedSpace)
	if running != "" && s.lastStep == 0 && reply == s.last {
		// The next text already moved this message out of running.
		s.lastStep = ordinal
		return
	}
	s.last, s.lastStep = reply, ordinal
	s.running.Reset()
	s.toolFollows = false
	rest := ""
	if after, found := strings.CutPrefix(running, reply); found {
		rest = after
	}
	s.lastShown = agent.TrimJavaScriptSpace(rest) == ""
	if !s.lastShown {
		s.running.WriteString(rest)
	}
}

func isTrimmedSpace(r rune) bool { return agent.TrimJavaScriptSpace(string(r)) == "" }

func (s *sideQuerySink) PersistTurnEnd(content agent.MessageContent, _ agent.SpanInfo) error {
	reply := s.replyText(content)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.overflow {
		return nil
	}
	s.failed = content.Completion == agent.MessageCompletionError || content.Completion == agent.MessageCompletionInterrupted
	final := s.running.String()
	if final == "" && !s.failed {
		final = reply
	}
	if final == "" {
		final = s.last
	}
	if final == "" && !s.failed {
		final = s.turnEndText(content)
	}
	if len(final) > maxSideChatAnswerBytes {
		s.recordOverflowLocked()
	} else {
		s.changeLocked(func() { s.settled, s.final = true, final })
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
