package service

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"

	v1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	rpc "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/util/msgcodec"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/channel"
)

const stepRemark, stepAnswer = "Let me check the code.", "The handler stops after attempt 10."

var stepCall = agent.SpanInfo{SpanID: "call", SpanType: "Read"}

func claudeText(t testing.TB, text string) agent.MessageContent {
	t.Helper()
	raw, err := json.Marshal(text)
	require.NoError(t, err)
	return agent.MessageContent{Original: []byte(`{"type":"assistant","message":{"content":[{"type":"text","text":` + string(raw) + `}]}}`)}
}

func claudeToolUse(id string) agent.MessageContent {
	return agent.MessageContent{Original: []byte(`{"type":"assistant","message":{"content":[{"type":"tool_use","id":"` + id + `","name":"Read","input":{"file_path":"a.go"}}]}}`)}
}

func claudeToolResult(id, text string) agent.MessageContent {
	return agent.MessageContent{Original: []byte(`{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"` + id + `","content":"` + text + `"}]}}`)}
}

func persistStep(t *testing.T, sink agent.TranscriptServices, content agent.MessageContent, span agent.SpanInfo) {
	t.Helper()
	require.NoError(t, sink.PersistMessage(v1.MessageSource_MESSAGE_SOURCE_AGENT, content, span))
}

// stepSink keeps the steps in saved, or refuses each one with saveErr.
type stepSink struct {
	*sideChatSink
	saved   []*v1.AgentChatMessage
	saveErr error
	// built counts the messages that the sink encoded.
	built int
}

func newStepSink() *stepSink {
	return newStepSinkOf(testRegistry.Plugin(v1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE))
}

// newTestSideChatSink returns a sink whose steps the test does not read.
func newTestSideChatSink(plugin agent.Provider) *sideChatSink {
	return newStepSinkOf(plugin).sideChatSink
}

func newStepSinkOf(plugin agent.Provider) *stepSink {
	s := &stepSink{}
	s.sideChatSink = newSideChatSink(plugin, sideChatStepStore{
		build: func(source v1.MessageSource, content agent.MessageContent, span agent.SpanInfo) *v1.AgentChatMessage {
			s.built++
			return &v1.AgentChatMessage{
				Source: source, SpanId: span.SpanID, AgentSessionId: content.AgentSessionID,
				Content: content.Original, ContentCompression: v1.ContentCompression_CONTENT_COMPRESSION_NONE,
			}
		},
		save: func(message *v1.AgentChatMessage) error {
			if s.saveErr == nil {
				s.saved = append(s.saved, message)
			}
			return s.saveErr
		},
	}, func() {})
	return s
}

func (s *stepSink) end(t *testing.T) {
	t.Helper()
	require.NoError(t, s.PersistTurnEnd(agent.MessageContent{Completion: agent.MessageCompletionComplete}, agent.SpanInfo{}))
}

func TestSideChatSinkSeparatesTheAnswerFromTheSteps(t *testing.T) {
	t.Parallel()

	t.Run("a remark leaves the answer at the next tool call", func(t *testing.T) {
		t.Parallel()
		s := newStepSink()
		s.appendText(stepRemark)
		first := s.progress()
		assert.Equal(t, stepRemark, first.text)
		persistStep(t, s, claudeText(t, stepRemark), agent.SpanInfo{})
		assert.Equal(t, first, s.progress(), "the complete message holds the same text")
		persistStep(t, s, claudeToolUse("call"), stepCall)
		during := s.progress()
		assert.Empty(t, during.text)
		assert.NotEqual(t, first.epoch, during.epoch)
		s.appendText("The handler")
		assert.Equal(t, "The handler", s.progress().text)
	})

	t.Run("text after text starts a new message", func(t *testing.T) {
		t.Parallel()
		s := newStepSink()
		s.appendText(stepRemark)
		persistStep(t, s, claudeText(t, stepRemark), agent.SpanInfo{})
		before := s.progress().epoch
		s.appendText(stepAnswer)
		assert.Equal(t, stepAnswer, s.progress().text)
		assert.NotEqual(t, before, s.progress().epoch)
		persistStep(t, s, claudeText(t, stepAnswer), agent.SpanInfo{})
		s.end(t)
		assert.Equal(t, sideChatResult{text: stepAnswer, answerStep: 2}, s.result())
	})

	t.Run("a tool call after the last text", func(t *testing.T) {
		t.Parallel()
		s := newStepSink()
		s.appendText(stepAnswer)
		persistStep(t, s, claudeText(t, stepAnswer), agent.SpanInfo{})
		persistStep(t, s, claudeToolUse("call"), stepCall)
		persistStep(t, s, claudeToolResult("call", "package a"), stepCall)
		s.end(t)
		assert.Equal(t, stepAnswer, s.progress().text)
		assert.Equal(t, sideChatResult{text: stepAnswer, answerStep: 1}, s.result())
		assert.Len(t, s.saved, 3)
	})

	t.Run("a stop during a remark keeps its text", func(t *testing.T) {
		t.Parallel()
		s := newStepSink()
		s.appendText("Let me")
		assert.Equal(t, sideChatResult{text: "Let me"}, s.result())
	})

	t.Run("a stop during a tool call keeps the last message", func(t *testing.T) {
		t.Parallel()
		s := newStepSink()
		persistStep(t, s, claudeText(t, stepRemark), agent.SpanInfo{})
		persistStep(t, s, claudeToolUse("call"), stepCall)
		assert.Empty(t, s.progress().text)
		assert.Equal(t, sideChatResult{text: stepRemark, answerStep: 1}, s.result())
	})

	// The queue of a provider can hold a complete message back while the text of the next one already arrives.
	t.Run("a late message", func(t *testing.T) {
		t.Parallel()
		s := newStepSink()
		s.appendText(stepRemark + "\n")
		s.appendText("The handler")
		persistStep(t, s, claudeText(t, stepRemark), agent.SpanInfo{})
		s.appendText(" stops after attempt 10.")
		persistStep(t, s, claudeText(t, stepAnswer), agent.SpanInfo{})
		s.end(t)
		assert.Equal(t, sideChatResult{text: stepAnswer, answerStep: 2}, s.result())
	})

	// Pi joins the text blocks of a message with an empty line that its deltas do not hold.
	t.Run("a late message of two text blocks", func(t *testing.T) {
		t.Parallel()
		s := newStepSink()
		for _, delta := range []string{"First.", "Second.", "The ans"} {
			s.appendText(delta)
		}
		persistStep(t, s, claudeText(t, "First.\n\nSecond."), agent.SpanInfo{})
		s.appendText("wer is 42.")
		assert.Equal(t, "The answer is 42.", s.progress().text)
		s.end(t)
		assert.Equal(t, "The answer is 42.", s.result().text)
	})

	t.Run("a message of two text blocks that arrives after its tool call", func(t *testing.T) {
		t.Parallel()
		s := newStepSink()
		s.appendText("First.Second.")
		persistStep(t, s, claudeToolUse("call"), stepCall)
		s.appendText("The handler")
		persistStep(t, s, claudeText(t, "First.\n\nSecond."), agent.SpanInfo{})
		assert.Equal(t, "The handler", s.progress().text)
	})

	t.Run("a message that arrives after its tool call", func(t *testing.T) {
		t.Parallel()
		s := newStepSink()
		s.appendText(stepRemark)
		persistStep(t, s, claudeToolUse("call"), stepCall)
		s.appendText("The handler")
		persistStep(t, s, claudeText(t, stepRemark), agent.SpanInfo{})
		assert.Equal(t, "The handler", s.progress().text)
		s.appendText(" stops after attempt 10.")
		s.end(t)
		assert.Equal(t, sideChatResult{text: stepAnswer}, s.result())
	})

	// Claude Code stores the result of a tool call as a message of the user.
	t.Run("a tool result with the source of the user", func(t *testing.T) {
		t.Parallel()
		s := newStepSink()
		persistStep(t, s, claudeToolUse("call"), stepCall)
		require.NoError(t, s.PersistMessage(v1.MessageSource_MESSAGE_SOURCE_USER, claudeToolResult("call", "package a"), stepCall))
		assert.Len(t, s.saved, 2)
		assert.Empty(t, s.progress().text)
	})

	t.Run("the prompt and late output are no steps", func(t *testing.T) {
		t.Parallel()
		s := newStepSink()
		require.NoError(t, s.PersistMessage(v1.MessageSource_MESSAGE_SOURCE_USER, agent.MessageContent{Original: []byte(`{"content":"prompt"}`)}, agent.SpanInfo{}))
		s.appendText(stepAnswer)
		s.end(t)
		persistStep(t, s, claudeToolUse("call"), stepCall)
		assert.Empty(t, s.saved)
	})
}

func claudeThought(text string) agent.MessageContent {
	return agent.MessageContent{Original: []byte(`{"type":"assistant","message":{"content":[{"type":"thinking","thinking":"` + text + `","signature":"c2lnbmF0dXJl"}]}}`)}
}

// Claude Code can send a thought that holds only its signature. The app shows nothing for it.
func TestSideChatSinkLeavesOutMessagesWithoutText(t *testing.T) {
	t.Parallel()
	s := newStepSink()
	persistStep(t, s, claudeThought(""), agent.SpanInfo{})
	assert.Empty(t, s.saved)
	assert.Zero(t, s.built)
	persistStep(t, s, claudeThought("The delay comes first."), agent.SpanInfo{})
	persistStep(t, s, claudeToolUse("call"), stepCall)
	persistStep(t, s, claudeToolResult("call", ""), stepCall)
	assert.Len(t, s.saved, 3, "the row of a tool call shows without text also")
}

func TestSideChatCountsNoMessageWithoutText(t *testing.T) {
	t.Parallel()
	f := newSideChatFixture(t)
	f.mustAsk(firstQuestion("chat", "turn", "question"))
	helper, _ := f.nextHelper()
	watch := f.watch("chat")
	persistStep(t, helper.sink, claudeThought(""), agent.SpanInfo{})
	persistStep(t, helper.sink, claudeText(t, stepAnswer), agent.SpanInfo{})
	helper.finish(t)
	f.awaitEnd("turn")
	ended := lastTurn(watch.await(t, "the end", func(c *v1.SideChat) bool { return lastTurn(c).GetState() == sideChatAnswered }))
	assert.Equal(t, stepAnswer, ended.GetAnswer())
	assert.Zero(t, ended.GetStepCount())
	assert.Zero(t, f.count("side_chat_steps"))
}

func TestSideChatSinkLimitsTheSteps(t *testing.T) {
	t.Parallel()
	answer := func(t *testing.T, s *stepSink, truncated bool) {
		t.Helper()
		persistStep(t, s, claudeText(t, stepAnswer), agent.SpanInfo{})
		s.end(t)
		assert.Equal(t, sideChatResult{text: stepAnswer, stepsTruncated: truncated}, s.result())
	}
	full := func(t *testing.T) *stepSink {
		t.Helper()
		s := newStepSink()
		for i := range maxSideChatSteps {
			persistStep(t, s, claudeToolUse(fmt.Sprint(i)), agent.SpanInfo{SpanID: fmt.Sprint(i)})
		}
		require.Len(t, s.saved, maxSideChatSteps)
		return s
	}

	t.Run("201 steps", func(t *testing.T) {
		t.Parallel()
		s := full(t)
		assert.False(t, s.result().stepsTruncated)
		persistStep(t, s, claudeToolUse("one more"), stepCall)
		assert.Len(t, s.saved, maxSideChatSteps)
		answer(t, s, true)
	})

	// The answer is no step, so nothing is missing.
	t.Run("200 steps and the answer", func(t *testing.T) {
		t.Parallel()
		answer(t, full(t), false)
	})

	t.Run("200 steps, a remark, and one more tool call", func(t *testing.T) {
		t.Parallel()
		s := full(t)
		persistStep(t, s, claudeText(t, stepRemark), agent.SpanInfo{})
		persistStep(t, s, claudeToolUse("one more"), stepCall)
		answer(t, s, true)
	})

	t.Run("200 steps, a remark, and the streamed answer", func(t *testing.T) {
		t.Parallel()
		s := full(t)
		persistStep(t, s, claudeText(t, stepRemark), agent.SpanInfo{})
		s.appendText(stepAnswer)
		s.end(t)
		assert.Equal(t, sideChatResult{text: stepAnswer, stepsTruncated: true}, s.result())
	})

	t.Run("4 MiB and one byte more", func(t *testing.T) {
		t.Parallel()
		sized := func(size int) agent.MessageContent {
			message := &v1.AgentChatMessage{
				Source: v1.MessageSource_MESSAGE_SOURCE_AGENT, Seq: 1, SpanId: stepCall.SpanID,
				ContentCompression: v1.ContentCompression_CONTENT_COMPRESSION_NONE,
			}
			message.Content = make([]byte, size-proto.Size(message)-5)
			require.Equal(t, size, proto.Size(message))
			return agent.MessageContent{Original: message.Content}
		}
		s := newStepSink()
		persistStep(t, s, sized(maxSideChatStepBytes), stepCall)
		assert.Len(t, s.saved, 1)
		answer(t, s, false)

		s = newStepSink()
		persistStep(t, s, sized(maxSideChatStepBytes+1), stepCall)
		assert.Empty(t, s.saved)
		answer(t, s, true)
	})

	t.Run("no output is encoded that the limits leave out", func(t *testing.T) {
		t.Parallel()
		s := full(t)
		persistStep(t, s, claudeToolUse("one more"), stepCall)
		built := s.built
		persistStep(t, s, claudeToolResult("one more", "package a"), stepCall)
		assert.Equal(t, built, s.built)

		ended := newStepSink()
		ended.end(t)
		persistStep(t, ended, claudeToolUse("late"), stepCall)
		assert.Zero(t, ended.built)
	})

	t.Run("a failed write", func(t *testing.T) {
		t.Parallel()
		s := newStepSink()
		s.saveErr = errors.New("the disk is full")
		persistStep(t, s, claudeToolUse("call"), stepCall)
		s.saveErr = nil
		persistStep(t, s, claudeToolResult("call", "package a"), stepCall)
		assert.Empty(t, s.saved, "a later step without the earlier one would mislead")
		answer(t, s, true)
	})
}

// stepEvents returns the steps that a watch got, in the order of their events.
func (w sideChatWatch) stepEvents(t *testing.T) (steps []*v1.AgentChatMessage) {
	t.Helper()
	for _, frame := range w.writer.streamsSnapshot() {
		event := &v1.SideChatEvent{}
		require.NoError(t, proto.Unmarshal(frame.GetPayload(), event))
		if step := event.GetStep(); step != nil {
			steps = append(steps, step.GetMessage())
		}
	}
	return steps
}

func supplementOf(t *testing.T, step *v1.AgentChatMessage) string {
	t.Helper()
	raw, err := msgcodec.Decompress(step.GetSupplementalContent(), step.GetSupplementalContentCompression())
	require.NoError(t, err)
	content, err := agent.DecodeMessageSupplement(nil, raw)
	require.NoError(t, err)
	return string(content.Supplemental)
}

// A provider repeats a refused supplement at the head of its output queue, and the end of the turn waits behind it. So
// the sink accepts each supplement that starts from the present form of a step, also when it cannot keep the data.
func TestSideChatSinkTakesSupplements(t *testing.T) {
	t.Parallel()
	change := func(original agent.MessageContent, revision int64, supplement string) agent.MessageEnrichment {
		return agent.MessageEnrichment{
			SpanID: "call", OriginalContent: original.Original, PreviousRevision: revision,
			SupplementalContent: []byte(supplement), WriteReceipt: agent.NewMessageEnrichmentReceipt(),
		}
	}
	// accepted applies change, and requires that the sink reports it as stored under the next revision.
	accepted := func(t *testing.T, s *stepSink, change agent.MessageEnrichment) {
		t.Helper()
		written, err := s.EnrichMessage(change)
		require.NoError(t, err)
		assert.True(t, written)
		_, revision, _, committed := change.WriteReceipt.CommittedEnrichment()
		assert.True(t, committed)
		assert.Equal(t, change.PreviousRevision+1, revision)
	}
	refused := func(t *testing.T, s *stepSink, change agent.MessageEnrichment) {
		t.Helper()
		written, err := s.EnrichMessage(change)
		require.NoError(t, err)
		assert.False(t, written)
	}

	t.Run("a change of the present form", func(t *testing.T) {
		t.Parallel()
		s := newStepSink()
		use := claudeToolUse("call")
		persistStep(t, s, use, stepCall)
		first, count := s.stepsAfter(0)
		require.Len(t, first, 1)
		accepted(t, s, change(use, 0, `{"a":1}`))
		refused(t, s, change(use, 0, `{"a":2}`))
		refused(t, s, change(use, 1, `{ "a": 1 }`))
		refused(t, s, change(claudeToolUse("other"), 1, `{"a":2}`))
		accepted(t, s, change(use, 1, `{"a":2}`))

		// A watch gets each step once, in its present form. An earlier watch can still encode the first form.
		changed, now := s.stepsAfter(count)
		require.Len(t, changed, 1)
		assert.JSONEq(t, `{"a":2}`, supplementOf(t, changed[0]))
		assert.EqualValues(t, 2, changed[0].GetSupplementalRevision())
		assert.Zero(t, first[0].GetSupplementalRevision())
		none, _ := s.stepsAfter(now)
		assert.Empty(t, none)
		require.Len(t, s.saved, 3, "each form reaches the database")
		assert.False(t, s.result().stepsTruncated)
	})

	t.Run("a change of the completion alone", func(t *testing.T) {
		t.Parallel()
		s := newStepSink()
		use := claudeToolUse("call")
		persistStep(t, s, use, stepCall)
		interrupted := change(use, 0, "")
		interrupted.Completion = agent.MessageCompletionInterrupted
		accepted(t, s, interrupted)
		changed, _ := s.stepsAfter(1)
		require.Len(t, changed, 1)
		assert.Equal(t, v1.MessageCompletion_MESSAGE_COMPLETION_INTERRUPTED, changed[0].GetCompletion())
		interrupted.PreviousRevision, interrupted.WriteReceipt = 1, agent.NewMessageEnrichmentReceipt()
		refused(t, s, interrupted)
	})

	t.Run("an unknown step", func(t *testing.T) {
		t.Parallel()
		s := newStepSink()
		persistStep(t, s, claudeText(t, stepRemark), agent.SpanInfo{})
		refused(t, s, change(claudeToolUse("call"), 0, `{"a":1}`))
		for _, seq := range []int64{-1, 2} {
			unknown := change(claudeToolUse("call"), 0, `{"a":1}`)
			unknown.Seq = seq
			refused(t, s, unknown)
		}
	})

	t.Run("no room for the data", func(t *testing.T) {
		t.Parallel()
		s := newStepSink()
		use := agent.MessageContent{Original: make([]byte, maxSideChatStepBytes-200)}
		persistStep(t, s, use, stepCall)
		require.Len(t, s.saved, 1)
		var random []string // It does not compress below the room that is left.
		for range 20 {
			random = append(random, rand.Text())
		}
		accepted(t, s, change(use, 0, `{"a":"`+strings.Join(random, "")+`"}`))
		assert.True(t, s.result().stepsTruncated)
		stored, err := s.ReadToolResult("call")
		require.NoError(t, err)
		assert.Empty(t, stored.Content.Supplemental)
		assert.EqualValues(t, 1, stored.Revision, "the next change starts from the revision that the provider saw")
		accepted(t, s, change(use, 1, `{"a":1}`))
		stored, err = s.ReadToolResult("call")
		require.NoError(t, err)
		assert.JSONEq(t, `{"a":1}`, string(stored.Content.Supplemental))
	})

	t.Run("a failed write", func(t *testing.T) {
		t.Parallel()
		s := newStepSink()
		use := claudeToolUse("call")
		persistStep(t, s, use, stepCall)
		s.saveErr = errors.New("the disk is full")
		accepted(t, s, change(use, 0, `{"a":1}`))
		assert.True(t, s.result().stepsTruncated)
	})
}

// The wrappers of some providers read these facts of a stored row before they add its late data.
func TestSideChatSinkReadsItsSteps(t *testing.T) {
	t.Parallel()
	s := newStepSink()
	s.UpdateSessionID("session")
	use, result := claudeToolUse("call"), claudeToolResult("call", "package a")
	persistStep(t, s, claudeText(t, stepRemark), agent.SpanInfo{})
	persistStep(t, s, use, stepCall)
	persistStep(t, s, result, stepCall)
	require.NoError(t, s.PersistMessage(v1.MessageSource_MESSAGE_SOURCE_USER, result, stepCall))

	for name, tc := range map[string]struct {
		read func() (*agent.StoredMessage, error)
		want int64
	}{
		"the request":                        {func() (*agent.StoredMessage, error) { return s.ReadToolRequest("call") }, 2},
		"the result":                         {func() (*agent.StoredMessage, error) { return s.ReadToolResult("call") }, 3},
		"the result of the session":          {func() (*agent.StoredMessage, error) { return s.ReadToolResultForSession("call", "session") }, 3},
		"the result of another session":      {func() (*agent.StoredMessage, error) { return s.ReadToolResultForSession("call", "other") }, 0},
		"a row by its sequence":              {func() (*agent.StoredMessage, error) { return s.ReadToolResultBySeq(2) }, 2},
		"a row without a tool call":          {func() (*agent.StoredMessage, error) { return s.ReadToolResultBySeq(1) }, 0},
		"a row of the user":                  {func() (*agent.StoredMessage, error) { return s.ReadToolResultBySeq(4) }, 0},
		"a sequence before the first row":    {func() (*agent.StoredMessage, error) { return s.ReadToolResultBySeq(0) }, 0},
		"a sequence after the last row":      {func() (*agent.StoredMessage, error) { return s.ReadToolResultBySeq(5) }, 0},
		"the request of an unknown call":     {func() (*agent.StoredMessage, error) { return s.ReadToolRequest("other") }, 0},
		"the result of a call without an ID": {func() (*agent.StoredMessage, error) { return s.ReadToolResult("") }, 0},
	} {
		stored, err := tc.read()
		require.NoError(t, err, name)
		if tc.want == 0 {
			assert.Nil(t, stored, name)
			continue
		}
		require.NotNil(t, stored, name)
		assert.Equal(t, tc.want, stored.Seq, name)
		assert.Equal(t, "session", stored.Content.AgentSessionID, name)
	}
}

func TestSideChatSinkOwnsItsMessages(t *testing.T) {
	t.Parallel()
	s := newStepSink()
	s.UpdateSessionID("session")
	captured := s.CaptureMessage(claudeToolUse("call"), stepCall)
	assert.Equal(t, "session", captured.AgentSessionID)
	require.NotNil(t, captured.Publication)
	assert.True(t, captured.Publication.Owner().IsCurrent())
	assert.True(t, captured.Publication.Owner().IsSessionCurrent())
	assert.True(t, agent.TranscriptFrameIsCurrent(captured))

	// Claude Code captures each frame with the authority of its publication.
	captured.WriteReceipt = agent.NewTranscriptWriteReceipt()
	frame, err := agent.CaptureTranscriptFrame(s, captured, stepCall)
	require.NoError(t, err)
	require.NoError(t, frame.PersistMessage(v1.MessageSource_MESSAGE_SOURCE_AGENT))
	seq, stored := captured.WriteReceipt.StoredMessageSequence()
	assert.True(t, stored)
	assert.EqualValues(t, 1, seq)

	// A message that is no step has no row to change.
	full := newStepSink()
	persistStep(t, full, agent.MessageContent{Original: make([]byte, maxSideChatStepBytes)}, stepCall)
	refused := claudeToolResult("call", "package a")
	refused.WriteReceipt = agent.NewTranscriptWriteReceipt()
	persistStep(t, full, refused, stepCall)
	_, stored = refused.WriteReceipt.StoredMessageSequence()
	assert.False(t, stored)
}

// Some providers send the input or the output of a tool call after its row. The step then shows it as the chat does.
func TestSideChatStepsTakeLateToolData(t *testing.T) {
	t.Parallel()
	f := newSideChatFixture(t)
	f.mustAsk(firstQuestion("chat", "turn", "question"))
	helper, _ := f.nextHelper()
	receipt := agent.NewTranscriptWriteReceipt()
	use := claudeToolUse("call")
	use.WriteReceipt = receipt
	persistStep(t, helper.sink, claudeText(t, stepRemark), agent.SpanInfo{})
	persistStep(t, helper.sink, use, stepCall)
	seq, stored := receipt.StoredMessageSequence()
	require.True(t, stored, "the writer of a late supplement looks for the row by this sequence")
	assert.EqualValues(t, 2, seq)
	watch := f.watch("chat")
	eventuallyTrue(t, "the steps", func() bool { return len(watch.stepEvents(t)) == 2 })

	request, err := helper.sink.ReadToolRequest("call")
	require.NoError(t, err)
	require.NotNil(t, request)
	change := agent.MessageEnrichment{SpanID: "call", OriginalContent: request.Content.Original, SupplementalContent: []byte(`{"path":"late.go"}`)}
	written, err := helper.sink.EnrichMessage(change)
	require.NoError(t, err)
	assert.True(t, written)
	eventuallyTrue(t, "the newer form", func() bool { return len(watch.stepEvents(t)) == 3 })
	newer := watch.stepEvents(t)[2]
	assert.EqualValues(t, 2, newer.GetSeq())
	assert.EqualValues(t, 1, newer.GetSupplementalRevision())
	assert.JSONEq(t, `{"path":"late.go"}`, supplementOf(t, newer))

	change.SupplementalContent = []byte(`{"path":"other.go"}`)
	written, err = helper.sink.EnrichMessage(change)
	require.NoError(t, err)
	assert.False(t, written, "the change starts from an old revision")

	helper.answer(t, stepAnswer)
	f.awaitEnd("turn")
	page := decodeResponse(t, f.stepsOf(f.caller, &v1.ListSideChatStepsRequest{ChatId: "chat", TurnId: "turn"}), &v1.ListSideChatStepsResponse{})
	require.Len(t, page.GetMessages(), 2)
	assert.JSONEq(t, `{"path":"late.go"}`, supplementOf(t, page.GetMessages()[1]))
}

func (f *sideChatFixture) stepsOf(caller channel.Caller, req *v1.ListSideChatStepsRequest) *testResponseWriter {
	return f.callAs(caller, rpc.WorkerAgentServiceListSideChatStepsProcedure, req)
}

func TestSideChatSteps(t *testing.T) {
	t.Parallel()
	f := newSideChatFixture(t)
	f.mustAsk(firstQuestion("chat", "turn", "question"))
	helper, _ := f.nextHelper()
	helper.write(stepRemark)
	persistStep(t, helper.sink, claudeText(t, stepRemark), agent.SpanInfo{})
	persistStep(t, helper.sink, claudeToolUse("call"), stepCall)

	// A watch that joins now gets the earlier steps, and each step once.
	watch := f.watch("chat")
	stepsSeen := func() (seqs []int64) {
		for _, frame := range watch.writer.streamsSnapshot() {
			event := &v1.SideChatEvent{}
			require.NoError(t, proto.Unmarshal(frame.GetPayload(), event))
			if step := event.GetStep(); step != nil {
				assert.Equal(t, "turn", step.GetTurnId())
				seqs = append(seqs, step.GetMessage().GetSeq())
			}
		}
		return seqs
	}
	eventuallyTrue(t, "the earlier steps", func() bool { return len(stepsSeen()) == 2 })
	persistStep(t, helper.sink, claudeToolResult("call", "package a"), stepCall)
	helper.write(stepAnswer)
	watch.await(t, "the answer without the remark", func(c *v1.SideChat) bool { return lastTurn(c).GetAnswer() == stepAnswer })
	persistStep(t, helper.sink, claudeText(t, stepAnswer), agent.SpanInfo{})
	eventuallyTrue(t, "every step", func() bool { return len(stepsSeen()) == 4 })
	assert.Equal(t, []int64{1, 2, 3, 4}, stepsSeen())
	helper.finish(t)

	ended := lastTurn(watch.await(t, "the end", func(c *v1.SideChat) bool { return lastTurn(c).GetState() == sideChatAnswered }))
	assert.Equal(t, stepAnswer, ended.GetAnswer())
	assert.EqualValues(t, 2, ended.GetStepCount(), "the remark, and the tool call with its result")
	assert.False(t, ended.GetStepsTruncated())

	page := decodeResponse(t, f.stepsOf(f.caller, &v1.ListSideChatStepsRequest{ChatId: "chat", TurnId: "turn"}), &v1.ListSideChatStepsResponse{})
	require.Len(t, page.GetMessages(), 3, "the card shows the answer already")
	assert.False(t, page.GetHasMore())
	call := page.GetMessages()[1]
	assert.Equal(t, "call", call.GetSpanId())
	assert.Equal(t, "Read", call.GetSpanType())
	assert.Equal(t, v1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE, call.GetAgentProvider())
	content, err := msgcodec.Decompress(call.GetContent(), call.GetContentCompression())
	require.NoError(t, err)
	assert.Contains(t, string(content), `"tool_use"`)
	rest := decodeResponse(t, f.stepsOf(f.caller, &v1.ListSideChatStepsRequest{ChatId: "chat", TurnId: "turn", AfterOrdinal: 2}), &v1.ListSideChatStepsResponse{})
	require.Len(t, rest.GetMessages(), 1)
	assert.EqualValues(t, 3, rest.GetMessages()[0].GetSeq())

	// Only the owner of the chat reads them.
	notFound := func(w *testResponseWriter) {
		t.Helper()
		require.Len(t, w.errors, 1)
		assert.EqualValues(t, codes.NotFound, w.errors[0].code)
	}
	notFound(f.stepsOf(f.caller, &v1.ListSideChatStepsRequest{ChatId: "another", TurnId: "turn"}))
	notFound(f.stepsOf(f.caller, &v1.ListSideChatStepsRequest{ChatId: "chat", TurnId: "absent"}))
	f.svc.SetRegisteredBy(userid.MustNew("user-2"))
	other := channel.NewCaller(userid.MustNew("user-2"), mustScopes("agent:read").Close())
	other.ChannelLifetime = channel.NewChannelLifetime(t.Context())
	notFound(f.stepsOf(other, &v1.ListSideChatStepsRequest{ChatId: "chat", TurnId: "turn"}))
	f.svc.SetRegisteredBy(userid.MustNew("user-1"))

	f.delete("chat")
	assert.Zero(t, f.count("side_chat_steps"))
}

// The app watches a chat again after a lost connection, but not after a frame that is too large.
func TestSideChatWatchLeavesOutAStepThatNoFrameHolds(t *testing.T) {
	t.Parallel()
	const budget = 2000
	f := newSideChatFixture(t)
	f.mustAsk(firstQuestion("chat", "turn", "question"))
	helper, _ := f.nextHelper()
	var random strings.Builder // It does not compress below the budget.
	for random.Len() < 5000 {
		random.WriteString(rand.Text())
	}
	persistStep(t, helper.sink, claudeToolResult("call", random.String()), stepCall)
	persistStep(t, helper.sink, claudeToolUse("next"), agent.SpanInfo{SpanID: "next", SpanType: "Read"})
	helper.write(stepAnswer)

	writer := newTestWriter()
	watch := sideChatWatch{writer: writer, done: f.watchOn(&budgetedWatchWriter{testResponseWriter: writer, budget: budget}, "chat")}
	watch.await(t, "the answer", func(c *v1.SideChat) bool { return lastTurn(c).GetAnswer() == stepAnswer })
	steps := watch.stepEvents(t)
	require.Len(t, steps, 1)
	assert.EqualValues(t, 2, steps[0].GetSeq())

	helper.finish(t)
	f.awaitEnd("turn")
	assert.Equal(t, 2, f.count("side_chat_steps"), "the Worker stores the large step also")
}

func TestSideChatStepPages(t *testing.T) {
	t.Parallel()
	f := newSideChatFixture(t)
	f.mustAsk(firstQuestion("chat", "turn", "question"))
	helper, _ := f.nextHelper()
	const count = sideChatStepPage + 5
	for i := range count {
		persistStep(t, helper.sink, claudeToolUse(fmt.Sprint(i)), agent.SpanInfo{SpanID: fmt.Sprint(i)})
	}
	read := func(budget int) (seqs []int64, pages int) {
		t.Helper()
		req := &v1.ListSideChatStepsRequest{ChatId: "chat", TurnId: "turn"}
		for {
			page, err := listSideChatSteps(t.Context(), f.svc.Queries, userid.MustNew("user-1"), req, budget)
			require.NoError(t, err)
			pages++
			if budget > 0 {
				assert.LessOrEqual(t, proto.Size(page), budget)
			}
			for _, message := range page.GetMessages() {
				seqs = append(seqs, message.GetSeq())
			}
			if !page.GetHasMore() {
				return seqs, pages
			}
			req.AfterOrdinal = uint32(seqs[len(seqs)-1])
		}
	}
	want := make([]int64, count)
	for i := range want {
		want[i] = int64(i + 1)
	}
	seqs, pages := read(0)
	assert.Equal(t, want, seqs)
	assert.Equal(t, 2, pages)
	seqs, pages = read(2000)
	assert.Equal(t, want, seqs)
	assert.Greater(t, pages, 2)
	seqs, _ = read(sideChatDeltaOverhead + 1)
	assert.Empty(t, seqs, "a step that no page can hold must not repeat the same page")
	helper.answer(t, "answer")
	f.awaitEnd("turn")
}

func TestSideChatAnswersWithoutItsSteps(t *testing.T) {
	t.Parallel()
	f := newSideChatFixture(t)
	_, err := f.svc.DB.ExecContext(t.Context(), "CREATE TRIGGER refuse_step BEFORE INSERT ON side_chat_steps BEGIN SELECT RAISE(ABORT, 'fixture'); END")
	require.NoError(t, err)
	f.mustAsk(firstQuestion("chat", "turn", "question"))
	helper, _ := f.nextHelper()
	persistStep(t, helper.sink, claudeToolUse("call"), stepCall)
	helper.answer(t, "answer")
	turn := f.awaitEnd("turn")
	assert.Equal(t, sideChatAnswered, turn.State)
	assert.Equal(t, "answer", turn.Answer)
	assert.EqualValues(t, 1, turn.StepsTruncated)
}

func TestSideChatFollowUpLeavesTheRemarksOut(t *testing.T) {
	t.Parallel()
	f := newSideChatFixture(t)
	f.mustAsk(firstQuestion("chat", "turn-1", "question"))
	helper, _ := f.nextHelper()
	persistStep(t, helper.sink, claudeText(t, stepRemark), agent.SpanInfo{})
	persistStep(t, helper.sink, claudeToolUse("call"), stepCall)
	helper.answer(t, stepAnswer)
	f.awaitEnd("turn-1")
	f.mustAsk(followUp("chat", "turn-2", "and then?"))
	second, prompt := f.nextHelper()
	assert.Contains(t, prompt, stepAnswer)
	assert.NotContains(t, prompt, strings.TrimSuffix(stepRemark, "."))
	second.answer(t, "done")
	f.awaitEnd("turn-2")
}
