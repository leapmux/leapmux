package service

import (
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
	*sideQuerySink
	saved   []*v1.AgentChatMessage
	saveErr error
}

func newStepSink() *stepSink {
	s := &stepSink{sideQuerySink: newSideQuerySink(testRegistry.Plugin(v1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE), nil)}
	s.steps = sideChatStepStore{
		build: func(source v1.MessageSource, content agent.MessageContent, span agent.SpanInfo) *v1.AgentChatMessage {
			return &v1.AgentChatMessage{Source: source, Content: content.Original, SpanId: span.SpanID}
		},
		save: func(message *v1.AgentChatMessage) error {
			if s.saveErr == nil {
				s.saved = append(s.saved, message)
			}
			return s.saveErr
		},
	}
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
		assert.Equal(t, sideQueryResult{text: stepAnswer, answerStep: 2}, s.result())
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
		assert.Equal(t, sideQueryResult{text: stepAnswer, answerStep: 1}, s.result())
		assert.Len(t, s.saved, 3)
	})

	t.Run("a stop during a remark keeps its text", func(t *testing.T) {
		t.Parallel()
		s := newStepSink()
		s.appendText("Let me")
		assert.Equal(t, sideQueryResult{text: "Let me"}, s.result())
	})

	t.Run("a stop during a tool call keeps the last message", func(t *testing.T) {
		t.Parallel()
		s := newStepSink()
		persistStep(t, s, claudeText(t, stepRemark), agent.SpanInfo{})
		persistStep(t, s, claudeToolUse("call"), stepCall)
		assert.Empty(t, s.progress().text)
		assert.Equal(t, sideQueryResult{text: stepRemark, answerStep: 1}, s.result())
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
		assert.Equal(t, sideQueryResult{text: stepAnswer, answerStep: 2}, s.result())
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
		assert.Equal(t, sideQueryResult{text: stepAnswer}, s.result())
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

func TestSideChatSinkLimitsTheSteps(t *testing.T) {
	t.Parallel()
	answer := func(t *testing.T, s *stepSink) {
		t.Helper()
		persistStep(t, s, claudeText(t, stepAnswer), agent.SpanInfo{})
		s.end(t)
		assert.Equal(t, sideQueryResult{text: stepAnswer, stepsTruncated: true}, s.result())
	}

	t.Run("201 steps", func(t *testing.T) {
		t.Parallel()
		s := newStepSink()
		for i := range maxSideChatSteps {
			persistStep(t, s, claudeToolUse(fmt.Sprint(i)), agent.SpanInfo{SpanID: fmt.Sprint(i)})
		}
		assert.False(t, s.result().stepsTruncated)
		persistStep(t, s, claudeToolUse("one more"), stepCall)
		assert.Len(t, s.saved, maxSideChatSteps)
		answer(t, s)
	})

	t.Run("4 MiB and one byte more", func(t *testing.T) {
		t.Parallel()
		sized := func(size int) agent.MessageContent {
			message := &v1.AgentChatMessage{Source: v1.MessageSource_MESSAGE_SOURCE_AGENT, Seq: 1}
			message.Content = make([]byte, size-proto.Size(message)-5)
			require.Equal(t, size, proto.Size(message))
			return agent.MessageContent{Original: message.Content}
		}
		s := newStepSink()
		persistStep(t, s, sized(maxSideChatStepBytes), agent.SpanInfo{})
		assert.Len(t, s.saved, 1)
		answer(t, s)

		s = newStepSink()
		persistStep(t, s, sized(maxSideChatStepBytes+1), agent.SpanInfo{})
		assert.Empty(t, s.saved)
		answer(t, s)
	})

	t.Run("a failed write", func(t *testing.T) {
		t.Parallel()
		s := newStepSink()
		s.saveErr = errors.New("the disk is full")
		persistStep(t, s, claudeToolUse("call"), stepCall)
		s.saveErr = nil
		persistStep(t, s, claudeToolResult("call", "package a"), stepCall)
		assert.Empty(t, s.saved, "a later step without the earlier one would mislead")
		answer(t, s)
	})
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
			page, err := listSideChatSteps(t.Context(), f.svc.Queries, "user-1", req, budget)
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
