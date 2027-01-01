package service

import (
	"bytes"
	"cmp"
	"encoding/json"
	"log/slog"
	"strings"
	"sync"
	"unicode/utf8"

	"google.golang.org/protobuf/proto"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/util/validate"
)

// The steps of one turn that the Worker saves. Beyond a limit, the answer continues without them.
const (
	maxSideChatSteps     = 200
	maxSideChatStepBytes = 4 << 20
)

// maxSideChatReasonBytes limits the error text of an agent that the user reads below a failed turn.
const maxSideChatReasonBytes = 4 << 10

// sideChatStepStore builds and saves the steps of one turn.
type sideChatStepStore struct {
	// build returns the message as the transcript of an agent holds it.
	build func(leapmuxv1.MessageSource, agent.MessageContent, agent.SpanInfo) *leapmuxv1.AgentChatMessage
	// save stores a step, or the newer form of a stored one.
	save func(*leapmuxv1.AgentChatMessage) error
}

// sideChatEnd says how the turn of a helper ended.
type sideChatEnd uint8

const (
	// sideChatEndNone means that the turn did not end yet.
	sideChatEndNone sideChatEnd = iota
	sideChatEndAnswered
	// sideChatEndFailed means that the agent reported an error or an interruption.
	sideChatEndFailed
	// sideChatEndOverflowed means that the answer passed the limit. It is final, so the result does not depend on which
	// goroutine reads it first.
	sideChatEndOverflowed
)

// sideChatSink receives the output of a helper. It keeps the text in memory and refuses every control
// request, so a helper never writes to a transcript and never waits for the user.
//
// The answer is the last message with a reply. A helper also writes remarks before its tool calls, and each
// one leaves the answer when the next message starts.
type sideChatSink struct {
	agent.NopServiceFacets
	plugin agent.Provider
	// changed wakes the one reader that waits for the end of the turn.
	changed chan struct{}
	// onChange tells the watches that the output changed.
	onChange func()
	steps    sideChatStepStore
	// stepWrites keeps the writes of the steps in the order of their changes, so a change never reaches the database
	// before its step. A holder can lock mu, and a holder of mu never waits for stepWrites or for a write.
	stepWrites sync.Mutex

	mu      sync.Mutex
	queue   agent.OutputQueue
	session string

	// running is the streamed text of the message that is not complete yet.
	running strings.Builder
	// toolFollows means that a tool call came after the running text, so the next text starts another message.
	toolFollows bool
	// last is the newest complete message with a reply, and lastStep its ordinal among the steps. Zero means that no
	// step holds it.
	last     string
	lastStep int64
	// lastRefused means that the limits left no room for last. It is a missing step only when last is not the answer.
	lastRefused bool
	// lastShown means that nothing came after last, so last is the answer until something does.
	lastShown bool
	// epoch grows when the shown text is no longer an extension of the text before.
	epoch uint64

	// saved holds the steps in their order. The watches encode them without the lock, so a change replaces a step and
	// never writes to it.
	saved []*leapmuxv1.AgentChatMessage
	// stepChanges counts the new steps and the newer forms, and changedAt holds the count at the last change of each step.
	stepChanges    uint64
	changedAt      []uint64
	savedBytes     int
	stepsTruncated bool

	// asked means that the agent has the question. An earlier error, such as an MCP server that did not start, is not the
	// cause of a failed answer.
	asked bool
	// notice is the newest error that the agent reported outside the end of its turn. Later output drops it, because the
	// agent then continued.
	notice string
	// turnSeq is the order of the last turn state of the provider.
	turnSeq uint64

	end   sideChatEnd
	final string
	// reason is the error text of the agent, for a turn that failed or that gave no answer.
	reason string
}

func newSideChatSink(plugin agent.Provider, steps sideChatStepStore, onChange func()) *sideChatSink {
	return &sideChatSink{plugin: plugin, steps: steps, changed: make(chan struct{}, 1), onChange: onChange}
}

// sideChatProgress is the state of a helper's turn at one moment.
type sideChatProgress struct {
	// text is the answer as far as it is known. While a tool runs, it is empty.
	text string
	// epoch changes when text replaces the text before, and does not extend it.
	epoch uint64
	end   sideChatEnd
	// reason is the error text of the agent. It can be empty also for a failed turn, and a turn without an answer can have
	// one.
	reason string
}

// sideChatResult is what the Worker stores at the end of a turn.
type sideChatResult struct {
	text string
	// answerStep is the step that holds the same text as the answer. Zero means that no step does.
	answerStep     int64
	stepsTruncated bool
}

func (s *sideChatSink) signal() {
	select {
	case s.changed <- struct{}{}:
	default:
	}
	s.onChange()
}

func (s *sideChatSink) shownLocked() string {
	switch {
	case s.end == sideChatEndAnswered, s.end == sideChatEndFailed:
		return s.final
	case s.running.Len() > 0:
		return s.running.String()
	case s.lastShown:
		// A complete message can pass the limit before the end of the turn reports it.
		return validate.TruncateToBytes(s.last, maxSideChatAnswerBytes)
	default:
		return ""
	}
}

// changeLocked runs change, and starts a new epoch when the shown text did not only grow.
func (s *sideChatSink) changeLocked(change func()) {
	before := s.shownLocked()
	change()
	if !strings.HasPrefix(s.shownLocked(), before) {
		s.epoch++
	}
}

// expectAnswer records that the agent gets the question now.
func (s *sideChatSink) expectAnswer() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.asked = true
}

// setNoticeLocked records the newest error of the agent. Output without an error drops it with an empty text.
func (s *sideChatSink) setNoticeLocked(text string) {
	if s.asked {
		s.notice = validate.TruncateToBytes(agent.TrimJavaScriptSpace(text), maxSideChatReasonBytes)
	}
}

// appendText receives the text of the running message.
func (s *sideChatSink) appendText(delta string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.end != sideChatEndNone || delta == "" {
		return
	}
	s.setNoticeLocked("")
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
		s.end = sideChatEndOverflowed
	} else {
		s.running.WriteString(delta)
	}
	s.signal()
}

func (s *sideChatSink) progress() sideChatProgress {
	s.mu.Lock()
	defer s.mu.Unlock()
	return sideChatProgress{text: s.shownLocked(), epoch: s.epoch, end: s.end, reason: s.reason}
}

// result returns what remains of a turn that ended, or that somebody stopped: the last message.
func (s *sideChatSink) result() sideChatResult {
	s.mu.Lock()
	defer s.mu.Unlock()
	result := sideChatResult{text: s.final, stepsTruncated: s.stepsTruncated}
	if s.end == sideChatEndNone || s.end == sideChatEndOverflowed {
		if result.text = s.running.String(); result.text == "" {
			result.text = s.last
		}
	}
	// A cut text is not the last message any more, so the complete message stays among the steps.
	result.text = validate.TruncateToBytes(result.text, maxSideChatAnswerBytes)
	if result.text != "" && agent.TrimJavaScriptSpace(result.text) == s.last {
		result.answerStep = s.lastStep
	} else if s.lastRefused {
		result.stepsTruncated = true
	}
	return result
}

// stepsAfter returns the steps that changed after the given count, each in its present form, and the present count.
func (s *sideChatSink) stepsAfter(count uint64) (steps []*leapmuxv1.AgentChatMessage, now uint64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i, changedAt := range s.changedAt {
		if changedAt > count {
			steps = append(steps, s.saved[i])
		}
	}
	return steps, s.stepChanges
}

func (s *sideChatSink) PublishControlRequest(agent.ControlRequest) error {
	return agent.ErrCatalogProbeControlRefused
}

func (s *sideChatSink) OutputQueue() *agent.OutputQueue { return &s.queue }

func (s *sideChatSink) MessageSessionID() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.session
}

func (s *sideChatSink) UpdateSessionID(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.session = id
}

// CaptureMessage gives a message its session and its owner. Without an owner, a wrapper of a provider that reads tool
// data from elsewhere never adds them to a row.
func (s *sideChatSink) CaptureMessage(content agent.MessageContent, _ agent.SpanInfo) agent.MessageContent {
	content = content.Clone()
	if content.AgentSessionID == "" {
		content.AgentSessionID = s.MessageSessionID()
	}
	if content.Publication == nil {
		content.Publication = sideChatPublication{sink: s}
	}
	return content
}

func (s *sideChatSink) PersistMessage(source leapmuxv1.MessageSource, content agent.MessageContent, span agent.SpanInfo) error {
	fromAgent := source == leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT
	// Without a tool call, a message of the user is the prompt, which the turn already holds. Some providers store
	// the result of a tool call as a message of the user.
	if !fromAgent && span.SpanID == "" {
		return nil
	}
	content = s.CaptureMessage(content, span)
	reply := ""
	if fromAgent {
		reply, _ = agent.ReplyText(s.plugin, content)
	}
	var failure string
	if reply == "" && span.SpanID == "" {
		parts := agent.SearchText(s.plugin, content, source)
		// The app hides a message without text, such as a thought that holds only its signature, so it is no step. A tool
		// call stays, because its row shows without text also.
		if len(parts) == 0 {
			return nil
		}
		failure = errorTextOf(parts)
	}
	var message *leapmuxv1.AgentChatMessage
	if s.keepsSteps() {
		message = s.steps.build(source, content, span)
	}
	s.stepWrites.Lock()
	defer s.stepWrites.Unlock()
	step := s.addMessage(reply, failure, message, span)
	if step == nil {
		return nil
	}
	s.saveStep(step)
	// The writer of late tool data finds the row by this sequence.
	content.WriteReceipt.RecordStoredMessage(step.GetSeq())
	content.WriteReceipt.RecordStoredWrite(true)
	return nil
}

// keepsSteps reports whether a message can still become a step. It saves the work to encode one that cannot.
func (s *sideChatSink) keepsSteps() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.end == sideChatEndNone && !s.stepsTruncated
}

// errorTextOf returns the last error of a message or a notice, and "" for one without an error.
func errorTextOf(parts []agent.SearchPart) (text string) {
	for _, part := range parts {
		if part.Field == agent.SearchFieldError {
			text = part.Text
		}
	}
	return text
}

// addMessage records a complete message, and returns the step to save. The limits leave none. failure is the error that
// the message reports, for example as Copilot does.
func (s *sideChatSink) addMessage(reply, failure string, message *leapmuxv1.AgentChatMessage, span agent.SpanInfo) *leapmuxv1.AgentChatMessage {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.end != sideChatEndNone {
		return nil
	}
	s.setNoticeLocked(failure)
	if s.lastRefused {
		// Something follows the refused message now, so it counts as a missing step. This message becomes no step either,
		// because a later step without the earlier one would mislead.
		s.stepsTruncated, s.lastRefused = true, false
	}
	var ordinal int64
	if message != nil && !s.stepsTruncated {
		message.Seq = int64(len(s.saved) + 1)
		size := proto.Size(message)
		if len(s.saved) >= maxSideChatSteps || size > maxSideChatStepBytes-s.savedBytes {
			s.lastRefused, s.stepsTruncated = reply != "", reply == ""
			message = nil
		} else {
			ordinal = message.Seq
			s.saved = append(s.saved, message)
			s.savedBytes += size
			s.stepChanges++
			s.changedAt = append(s.changedAt, s.stepChanges)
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

// saveStep writes a step. The caller holds stepWrites. A failed write costs the turn its complete list of steps, and
// not its answer.
func (s *sideChatSink) saveStep(step *leapmuxv1.AgentChatMessage) {
	if err := s.steps.save(step); err != nil {
		slog.Warn("save a step of a side chat", "error", err)
		s.mu.Lock()
		s.stepsTruncated = true
		s.mu.Unlock()
	}
}

// completeLocked ends a message with the text reply. The queue of a provider can deliver the message after the
// first text of the next one, so running can hold another text, or both.
func (s *sideChatSink) completeLocked(reply string, ordinal int64) {
	running := s.running.String()
	if s.lastStep == 0 && agent.TrimJavaScriptSpace(running) != "" {
		if rest, same := cutReply(s.last, reply); same && rest == "" {
			// The next text already moved this message out of running.
			s.last, s.lastStep = reply, ordinal
			return
		}
	}
	rest, _ := cutReply(running, reply)
	s.last, s.lastStep = reply, ordinal
	s.running.Reset()
	s.running.WriteString(rest)
	s.toolFollows = false
	s.lastShown = rest == ""
}

// cutReply returns what follows reply in text, without the white space before it. found reports whether text starts
// with reply. It ignores the white space of both, because a provider can join the text blocks of a message with an
// empty line that the deltas do not hold.
func cutReply(text, reply string) (rest string, found bool) {
	for {
		text, reply = strings.TrimLeftFunc(text, isTrimmedSpace), strings.TrimLeftFunc(reply, isTrimmedSpace)
		if reply == "" {
			return text, true
		}
		got, gotSize := utf8.DecodeRuneInString(text)
		want, wantSize := utf8.DecodeRuneInString(reply)
		if text == "" || got != want {
			return "", false
		}
		text, reply = text[gotSize:], reply[wantSize:]
	}
}

func isTrimmedSpace(r rune) bool { return agent.TrimJavaScriptSpace(string(r)) == "" }

// EnrichMessage gives a step late tool data, as the sink of an agent does for a row of its transcript. It refuses a
// change that starts from an old form, or that changes nothing.
//
// It accepts a change also when the limits leave no room for it or the write fails, and the steps then count as
// incomplete. A provider repeats a refused change at the head of its output queue, and the end of the turn waits behind
// it, so a refusal here would cost the user the answer.
func (s *sideChatSink) EnrichMessage(change agent.MessageEnrichment) (bool, error) {
	if err := agent.ValidateMessageCompletion(agent.MessageContent{Completion: change.Completion}); err != nil {
		return false, err
	}
	s.stepWrites.Lock()
	defer s.stepWrites.Unlock()
	step := s.lastStepOf(change.SpanID)
	if change.Seq != 0 {
		step = s.stepAt(change.Seq)
	}
	stored, err := storedSideChatStep(step)
	if err != nil || stored == nil {
		return false, err
	}
	if step.GetSpanId() != change.SpanID || stored.Revision != change.PreviousRevision || !bytes.Equal(stored.Content.Original, change.OriginalContent) {
		return false, nil
	}
	next, err := enrichedSideChatStep(step, stored.Content, change)
	if err != nil || next == nil {
		return false, err
	}
	if s.replaceStep(step, next) {
		s.saveStep(next)
	}
	change.WriteReceipt.RecordStoredEnrichment(change.PreviousRevision, next.GetSupplementalRevision(), change.SupplementalContent)
	return true, nil
}

// replaceStep puts next in the place of step. Without room for the new data, it keeps the old data and only raises the
// revision, because the caller starts its next change from it. It then returns false.
func (s *sideChatSink) replaceStep(step, next *leapmuxv1.AgentChatMessage) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	index := step.GetSeq() - 1
	grown := proto.Size(next) - proto.Size(step)
	if grown > maxSideChatStepBytes-s.savedBytes {
		s.stepsTruncated = true
		kept := proto.CloneOf(step)
		kept.SupplementalRevision = next.GetSupplementalRevision()
		s.saved[index] = kept
		return false
	}
	s.saved[index] = next
	s.savedBytes += grown
	s.stepChanges++
	s.changedAt[index] = s.stepChanges
	s.signal()
	return true
}

// stepAt returns the step with the sequence seq when the agent is its source, or nil.
func (s *sideChatSink) stepAt(seq int64) *leapmuxv1.AgentChatMessage {
	s.mu.Lock()
	defer s.mu.Unlock()
	if seq < 1 || seq > int64(len(s.saved)) || s.saved[seq-1].GetSource() != leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT {
		return nil
	}
	return s.saved[seq-1]
}

// stepsOf returns the steps of one tool call whose source is the agent.
func (s *sideChatSink) stepsOf(spanID string) (steps []*leapmuxv1.AgentChatMessage) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, step := range s.saved {
		if spanID != "" && step.GetSpanId() == spanID && step.GetSource() == leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT {
			steps = append(steps, step)
		}
	}
	return steps
}

func (s *sideChatSink) lastStepOf(spanID string) *leapmuxv1.AgentChatMessage {
	steps := s.stepsOf(spanID)
	if len(steps) == 0 {
		return nil
	}
	return steps[len(steps)-1]
}

func (s *sideChatSink) ReadToolRequest(spanID string) (*agent.StoredMessage, error) {
	steps := s.stepsOf(spanID)
	if len(steps) == 0 {
		return nil, nil
	}
	return storedSideChatStep(steps[0])
}

func (s *sideChatSink) ReadToolResult(spanID string) (*agent.StoredMessage, error) {
	return storedSideChatStep(s.lastStepOf(spanID))
}

func (s *sideChatSink) ReadToolResultBySeq(seq int64) (*agent.StoredMessage, error) {
	step := s.stepAt(seq)
	if step.GetSpanId() == "" {
		return nil, nil
	}
	return storedSideChatStep(step)
}

func (s *sideChatSink) ReadToolResultForSession(spanID, sessionID string) (*agent.StoredMessage, error) {
	step := s.lastStepOf(spanID)
	if step.GetAgentSessionId() != sessionID {
		return nil, nil
	}
	return storedSideChatStep(step)
}

func (s *sideChatSink) PersistTurnEnd(content agent.MessageContent, _ agent.SpanInfo) error {
	reply, _ := agent.ReplyText(s.plugin, content)
	text := agent.TrimJavaScriptSpace(s.plugin.TurnEndText(content))
	failed := content.Completion == agent.MessageCompletionError || content.Completion == agent.MessageCompletionInterrupted
	// A wrapper of a provider completes its turn only after a stored end.
	content.WriteReceipt.RecordStoredWrite(true)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.end == sideChatEndOverflowed {
		return nil
	}
	final := s.running.String()
	if final == "" && !failed {
		final = reply
	}
	if final == "" {
		final = s.last
	}
	reason := cmp.Or(validate.TruncateToBytes(text, maxSideChatReasonBytes), s.notice)
	switch {
	case !failed && final == "":
		final = text
	case failed && agent.TrimJavaScriptSpace(final) == cmp.Or(text, s.notice):
		// The CLI can also write its error as a message, and the error is no answer.
		final = ""
	}
	if len(final) > maxSideChatAnswerBytes {
		s.end = sideChatEndOverflowed
		s.signal()
		return nil
	}
	s.changeLocked(func() {
		s.end, s.final = sideChatEndAnswered, final
		if failed {
			s.end = sideChatEndFailed
		}
		if failed || final == "" {
			s.reason = reason
		}
	})
	s.signal()
	return nil
}

// SetTurnState ends a turn that the provider clears after an error and without a turn end, as an ACP provider does for a
// refused prompt. A cleared turn without an error ends nothing, because its answer can still come. For example, OpenCode
// reads the state of its session again after a lost event stream, and can clear a turn that its program starts later.
func (s *sideChatSink) SetTurnState(state agent.TurnState, seq uint64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if seq <= s.turnSeq {
		return
	}
	s.turnSeq = seq
	if state.Active || state.WakeupPending || s.notice == "" || s.end != sideChatEndNone {
		return
	}
	final := cmp.Or(s.running.String(), s.last)
	s.changeLocked(func() { s.end, s.final, s.reason = sideChatEndFailed, final, s.notice })
	s.signal()
}

// PersistNotification keeps no step of a notice. Some providers report the cause of a failure only there.
func (s *sideChatSink) PersistNotification(source leapmuxv1.MessageSource, content agent.MessageContent) (bool, error) {
	s.noteError(errorTextOf(agent.SearchText(s.plugin, content, source)))
	return false, nil
}

// PersistWorkerNotification does the same for a notice that LeapMux writes for the provider.
func (s *sideChatSink) PersistWorkerNotification(content agent.MessageContent) (bool, error) {
	var notice map[string]any
	if json.Unmarshal(content.Original, &notice) == nil {
		s.PersistLeapMuxNotification(notice)
	}
	return false, nil
}

func (s *sideChatSink) PersistLeapMuxNotification(notice map[string]any) {
	if notice[contracts.NotificationFieldType] != contracts.NotificationTypeAgentError {
		return
	}
	cause, _ := notice[contracts.NotificationFieldError].(string)
	text, _ := notice[contracts.NotificationFieldText].(string)
	s.noteError(cmp.Or(cause, text))
}

// noteError records the error of a notice. A notice without one changes nothing, because it is no output.
func (s *sideChatSink) noteError(text string) {
	if text == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.setNoticeLocked(text)
}

func (s *sideChatSink) PersistTurnEndUnpublished(content agent.MessageContent, span agent.SpanInfo) error {
	return s.PersistTurnEnd(content, span)
}

func (s *sideChatSink) TranscriptScopeFor(captured agent.CapturedTranscript) (agent.TranscriptScope, error) {
	writer := captured.TranscriptWriter()
	if writer == nil {
		writer = s
	}
	return sideChatTranscriptScope{writer: writer}, nil
}

func (s *sideChatSink) HistoricalTranscriptScopeFor(captured agent.CapturedTranscript) (agent.TranscriptScope, error) {
	return s.TranscriptScopeFor(captured)
}

func (*sideChatSink) GoalWriterFor(agent.CapturedTranscript) (agent.CapturedGoalWriter, error) {
	return sideChatGoalWriter{}, nil
}

type sideChatTranscriptScope struct {
	agent.NopServiceFacets
	writer agent.TranscriptServices
}

func (s sideChatTranscriptScope) CaptureTranscript(content agent.MessageContent, span agent.SpanInfo) (agent.CapturedTranscript, error) {
	if content.WriteReceipt != nil {
		return agent.CaptureTranscriptWithReceipt(s.writer, content, span)
	}
	return agent.CaptureTranscript(s.writer, content, span), nil
}

type sideChatGoalWriter struct{}

func (sideChatGoalWriter) UpsertGoal(agent.GoalUpdate) error { return nil }
func (sideChatGoalWriter) ClearGoal() error                  { return nil }

// sideChatPublication owns every message of a helper. A helper has one session and one turn, so its authority never
// ends. It shows no progress and no session info, because a side chat has neither.
type sideChatPublication struct{ sink *sideChatSink }

var _ agent.TranscriptFrameOwner = sideChatPublication{}

func (p sideChatPublication) Owner() agent.TranscriptOwner             { return p }
func (sideChatPublication) ReportProgress(agent.ProgressUpdate)        {}
func (sideChatPublication) IsCurrent() bool                            { return true }
func (sideChatPublication) IsSessionCurrent() bool                     { return true }
func (sideChatPublication) PublishSessionInfo(map[string]any) bool     { return false }
func (sideChatPublication) IsTranscriptFrameCurrent() bool             { return true }
func (p sideChatPublication) TranscriptFrameSpans() agent.SpanServices { return p.sink }
func (p sideChatPublication) SnapshotTranscriptFrame(agent.SpanInfo) agent.TranscriptPublication {
	return p
}
