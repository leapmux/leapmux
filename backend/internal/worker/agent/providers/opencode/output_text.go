package opencode

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
)

type openCodeTextIdentity struct {
	messageID string
	ordinal   int
	kind      agent.AssembledMessageKind
}
type openCodeTextSegment struct {
	scopeID  string
	kind     agent.AssembledMessageKind
	buffer   providerkit.GenerationBuffer
	order    int
	ended    bool
	finished bool
	// stored says that the transcript holds the row of a finished segment,
	// written or queued. A discarded or empty segment has no row.
	stored bool
}

// openCodeTextStreams belongs to one session and runs on its ordered event dispatcher.
// A replacement connection reconciles projected text before accepting buffered live events.
type openCodeTextStreams struct {
	sessionID   string
	sink        providerkit.GenerationServices
	segments    map[openCodeTextIdentity]*openCodeTextSegment
	onTextDelta func(string)
}

func newOpenCodeTextStreams(sessionID string, sink providerkit.GenerationServices) *openCodeTextStreams {
	return &openCodeTextStreams{sessionID: sessionID, sink: sink, segments: make(map[openCodeTextIdentity]*openCodeTextSegment)}
}

func (s *openCodeTextStreams) segment(messageID string, ordinal int, kind agent.AssembledMessageKind) (*openCodeTextSegment, error) {
	if messageID == "" || ordinal < 0 {
		return nil, errors.New("OpenCode text requires a message ID and nonnegative ordinal")
	}
	key := openCodeTextIdentity{messageID: messageID, ordinal: ordinal, kind: kind}
	segment := s.segments[key]
	if segment != nil {
		return segment, nil
	}
	segment = &openCodeTextSegment{scopeID: openCodeTextScopeID(messageID, kind, ordinal), kind: kind, order: len(s.segments)}
	s.segments[key] = segment
	return segment, nil
}

func openCodeTextScopeID(messageID string, kind agent.AssembledMessageKind, ordinal int) string {
	return fmt.Sprintf("opencode:%s:%s:%d", messageID, kind, ordinal)
}

func (s *openCodeTextStreams) append(segment *openCodeTextSegment, text string) {
	s.appendText(segment, text, true)
}

func (s *openCodeTextStreams) appendText(segment *openCodeTextSegment, text string, emitSideQuestion bool) {
	segment.buffer.Append(segment.scopeID, segment.kind, text, providerkit.JoinVerbatim)
	if text != "" {
		s.sink.ReportProgress(agent.ModelTextProgress(segment.scopeID, text))
		if emitSideQuestion && segment.kind == agent.AssembledMessageKindText && s.onTextDelta != nil {
			s.onTextDelta(text)
		}
	}
}

func (s *openCodeTextStreams) replace(segment *openCodeTextSegment, text string) {
	segment.buffer.Discard(segment.scopeID)
	s.sink.ReportProgress(agent.ResetModelScopeProgress(segment.scopeID))
	s.appendText(segment, text, false)
}

func (s *openCodeTextStreams) persist(segment *openCodeTextSegment, completion agent.MessageCompletion) error {
	if segment.finished {
		// This segment already owns its queued write. A concurrent drainer
		// leaves no work for this observer and must not stop the next one.
		err := segment.buffer.OutputQueue().Flush()
		if err == agent.ErrOutputInFlight { //nolint:errorlint // Only the bare value means that another flush runs. A failed write returns a wrapped one.
			return nil
		}
		return err
	}
	written, err := segment.buffer.PersistScopeTo(segment.scopeID, completion, s.sink, agent.MessageContent{
		AgentSessionID: s.sessionID, IdempotencyKey: segment.scopeID,
	}, agent.SpanInfo{})
	var pending *agent.PendingOutputError
	if err == nil || errors.As(err, &pending) {
		segment.finished = true
		segment.stored = written
		s.sink.ReportProgress(agent.CompleteModelProgress(segment.scopeID))
	}
	return err
}

// recover settles one stored assistant as the final attempt of its execution.
func (s *openCodeTextStreams) recover(message openCodeStoredMessage) error {
	snapshot, err := readOpenCodeAssistantSnapshot(message)
	if err != nil || snapshot == nil {
		return err
	}
	attempt, err := readOpenCodeAttempt(snapshot, true)
	if err != nil {
		return err
	}
	_, err = s.recoverSnapshotWithTextKeys(message.ID, snapshot, attempt)
	return err
}

type openCodeRecoveredPart struct {
	Type string  `json:"type"`
	Text *string `json:"text"`
	Time struct {
		Completed *float64 `json:"completed"`
	} `json:"time"`
}

// openCodeAttempt is how one stored assistant attempt ended.
type openCodeAttempt struct {
	completion agent.MessageCompletion
	// failed says that the attempt has an error. An interruption is one too.
	failed bool
	// retried says that OpenCode replaced the attempt with a new one, so the
	// text of the attempt belongs to no reply.
	retried bool
}

// readOpenCodeAttempt reads how a stored attempt ended. failedEndingFollows
// says that the failed ending of the execution is the next stored record.
//
// OpenCode 2.5.1 sets `retry` on a failed attempt only while the retry waits.
// The next attempt, a shutdown, or the end of the execution clears it. A
// failure that OpenCode does not retry ends the execution at once, so only
// the failed ending directly after the attempt proves that the failure is
// final. OpenCode never retries an interrupted attempt.
func readOpenCodeAttempt(snapshot *openCodeAssistantSnapshot, failedEndingFollows bool) (openCodeAttempt, error) {
	attempt := openCodeAttempt{completion: agent.MessageCompletionComplete, failed: providerkit.RawPresent(snapshot.Error)}
	if attempt.failed {
		var nativeError struct {
			Type string `json:"type"`
		}
		if err := json.Unmarshal(snapshot.Error, &nativeError); err != nil {
			return openCodeAttempt{}, err
		}
		attempt.completion = agent.MessageCompletionError
		if nativeError.Type == "aborted" {
			attempt.completion = agent.MessageCompletionInterrupted
		}
	}
	attempt.retried = providerkit.RawPresent(snapshot.Retry) || attempt.completion == agent.MessageCompletionError && !failedEndingFollows
	return attempt, nil
}

// recoverSnapshotWithTextKeys settles the text of a stored attempt. It
// returns the keys of the text rows that the transcript holds, because a
// reply item must name a stored row. A write that the queue retains still
// holds a row, so the keys come with the first retained error.
func (s *openCodeTextStreams) recoverSnapshotWithTextKeys(messageID string, snapshot *openCodeAssistantSnapshot, attempt openCodeAttempt) ([]string, error) {
	ordinals := make(map[string]int)
	var textKeys []string
	var retained openCodeRetainedOutput
	for _, raw := range *snapshot.Content {
		var part openCodeRecoveredPart
		if err := json.Unmarshal(raw, &part); err != nil {
			return nil, err
		}
		ordinal := ordinals[part.Type]
		ordinals[part.Type]++
		segment, err := s.recoverPart(messageID, ordinal, part, snapshot, attempt)
		if err := retained.failure(err); err != nil {
			return nil, err
		}
		if !attempt.retried && segment != nil && segment.kind == agent.AssembledMessageKindText && segment.stored {
			textKeys = append(textKeys, segment.scopeID)
		}
	}
	return textKeys, retained.first
}

// recoverPart settles one text or reasoning part. It returns the segment of
// the part, or nil for another kind of part. It also returns the segment
// with an error, because the queue can retain the write that failed.
func (s *openCodeTextStreams) recoverPart(messageID string, ordinal int, part openCodeRecoveredPart, snapshot *openCodeAssistantSnapshot, attempt openCodeAttempt) (*openCodeTextSegment, error) {
	kind := agent.AssembledMessageKindText
	switch part.Type {
	case "text":
	case "reasoning":
		kind = agent.AssembledMessageKindReasoning
	default:
		return nil, nil
	}
	if part.Text == nil {
		return nil, errors.New("the OpenCode text part has no text value")
	}
	segment, err := s.segment(messageID, ordinal, kind)
	if err != nil {
		return nil, err
	}
	if attempt.retried {
		s.discardMessage(messageID)
		return segment, nil
	}
	if segment.finished {
		return segment, segment.buffer.OutputQueue().Flush()
	}
	// Native text becomes nonempty only at text.ended. Reasoning also
	// records its completion time. An empty unfinished projection cannot
	// replace live deltas, and an unrelated later part cannot end this one.
	completed := snapshot.Time.Completed != nil || attempt.failed || part.Time.Completed != nil || part.Type == "text" && *part.Text != ""
	if completed || *part.Text != "" {
		s.replace(segment, *part.Text)
	}
	if completed {
		return segment, s.persist(segment, attempt.completion)
	}
	return segment, nil
}

func (s *openCodeTextStreams) discardMessage(messageID string) {
	for key, segment := range s.segments {
		if key.messageID == messageID && !segment.finished {
			segment.buffer.Discard(segment.scopeID)
			segment.finished = true
			s.sink.ReportProgress(agent.ResetModelScopeProgress(segment.scopeID))
		}
	}
}

func (s *openCodeTextStreams) flushEnded(messageID string) error {
	return s.persistMatching(agent.MessageCompletionComplete, func(key openCodeTextIdentity, segment *openCodeTextSegment) bool {
		return segment.ended && (messageID == "" || key.messageID == messageID)
	})
}

func (s *openCodeTextStreams) finish(completion agent.MessageCompletion) error {
	return s.persistMatching(completion, func(openCodeTextIdentity, *openCodeTextSegment) bool { return true })
}

// persistMatching persists each matching segment in content order. It returns
// the first retained write after it persists every segment.
func (s *openCodeTextStreams) persistMatching(completion agent.MessageCompletion, matches func(openCodeTextIdentity, *openCodeTextSegment) bool) error {
	segments := make([]*openCodeTextSegment, 0, len(s.segments))
	for key, segment := range s.segments {
		if matches(key, segment) {
			segments = append(segments, segment)
		}
	}
	slices.SortFunc(segments, func(left, right *openCodeTextSegment) int { return left.order - right.order })
	// A row that the output queue holds does not stop the rows after it: the queue
	// writes each of them in order. The result reports the first held row.
	var retained openCodeRetainedOutput
	for _, segment := range segments {
		if err := retained.failure(s.persist(segment, completion)); err != nil {
			return err
		}
	}
	return retained.first
}
