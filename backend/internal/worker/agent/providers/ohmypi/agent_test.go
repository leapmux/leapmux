package ohmypi

import (
	"encoding/json"
	"fmt"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
	"github.com/leapmux/leapmux/internal/worker/bgtask"
	"github.com/leapmux/leapmux/internal/worker/uploads"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSendInputArmsTheTurnAndReturnsAReceipt(t *testing.T) {
	t.Parallel()
	r := newRig(t)

	delivery, err := r.agent.SendInput(agent.Input{Text: "say hello"})
	require.NoError(t, err)

	prompts := r.commandsOfType(CommandPrompt)
	require.Len(t, prompts, 1)
	assert.Equal(t, delivery.Receipt.InputID, prompts[0].ID)
	assert.NotEmpty(t, delivery.Receipt.SessionID)
	assert.Equal(t, "say hello", prompts[0].Payload["message"])
	assert.NotContains(t, prompts[0].Payload, "streamingBehavior",
		"a tracked prompt omits streamingBehavior so omp refuses if a background run started first")
	_, hasImages := prompts[0].Payload["images"]
	assert.False(t, hasImages, "a text prompt carries no image list")

	active, published := r.sink.LastTurnActive()
	require.True(t, published)
	assert.True(t, active, "the turn is armed until its run starts")
}

func TestSendInputRefusesABusyAgent(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.emit(`{"type":"agent_start"}`)

	err := agenttest.SendInput(r.agent, "second", nil)
	agenttest.AssertBusyRefusalRepublishesTheTurn(t, &r.sink.Sink, r.agent, err)
	assert.Empty(t, r.commandsOfType(CommandPrompt), "a refused input reaches omp not at all")
}

func TestPublishTurnActiveRisesItsToken(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	agenttest.AssertRisingTurnTokens(t, &r.sink.Sink, r.agent)
}

func TestSendInputForSessionRejectsMissingAndReplacedSessions(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	agenttest.AssertRejectsMissingAndReplacedSessions(t, r.agent)
	assert.Empty(t, r.commandsOfType(CommandPrompt))

	// The current session identity is the immutable session ID.
	r.agent.Mu.Lock()
	sessionID := r.agent.sessionIdentityLocked()
	r.agent.Mu.Unlock()
	delivery, err := r.agent.SendInputForSession(sessionID, agent.Input{Text: "for this session"})
	require.NoError(t, err)
	assert.Equal(t, sessionID, delivery.Receipt.SessionID)
	assert.NotEmpty(t, delivery.Receipt.InputID)
	assert.Len(t, r.commandsOfType(CommandPrompt), 1)
}

func TestSendInputInlinesTextAndSendsImages(t *testing.T) {
	t.Parallel()
	r := newRig(t)

	require.NoError(t, agenttest.SendInput(r.agent, "look", []*leapmuxv1.Attachment{
		{Filename: "notes.txt", MimeType: "text/plain", Data: []byte("attached text")},
		{Filename: "shot.png", MimeType: "image/png", Data: []byte{0x89, 0x50, 0x4e, 0x47}},
	}))

	prompt := r.commandsOfType(CommandPrompt)[0]
	message, _ := prompt.Payload["message"].(string)
	assert.Contains(t, message, "look")
	assert.Contains(t, message, "attached text", "a text attachment is inlined into the message")
	images, _ := prompt.Payload["images"].([]any)
	require.Len(t, images, 1)
	image, _ := images[0].(map[string]any)
	assert.Equal(t, "image", image["type"])
	assert.Equal(t, "image/png", image["mimeType"])
	assert.Equal(t, "iVBORw==", image["data"])
}

func TestSendInputReleasesTheArmForALocalCommand(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.respond(func(command recordedCommand) *rigReply {
		if command.Type == CommandPrompt {
			return &rigReply{Data: json.RawMessage(`{"agentInvoked":false}`)}
		}
		return nil
	})

	require.NoError(t, agenttest.SendInput(r.agent, "/model", nil))

	prompts := r.commandsOfType(CommandPrompt)
	require.Len(t, prompts, 1)
	assert.Equal(t, streamingBehaviorFollowUp, prompts[0].Payload["streamingBehavior"],
		"slash commands keep the native follow-up path")
	active, published := r.sink.LastTurnActive()
	require.True(t, published)
	assert.False(t, active, "a slash command omp answered itself starts no turn")
	assert.Equal(t, []bool{true, false}, r.sink.TurnActives(),
		"the dispatch settles with a publish, so the input queue does not hold its next message")
}

func TestSendInputReturnsARefusal(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.respond(func(command recordedCommand) *rigReply {
		if command.Type == CommandPrompt {
			return &rigReply{Error: "No models available."}
		}
		return nil
	})

	err := agenttest.SendInput(r.agent, "hello", nil)
	require.Error(t, err)
	var refused *commandError
	require.ErrorAs(t, err, &refused)
	assert.Equal(t, "No models available.", refused.Message)
	active, _ := r.sink.LastTurnActive()
	assert.False(t, active, "a refused prompt releases its arm")
}

func TestSendInputReportsAnUncertainDelivery(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	ctx := testutil.DeadlineContext(t)
	ack := r.clock.Trap().NewTimer(ompPromptAckTimerTag)
	defer ack.Close()
	r.respond(func(recordedCommand) *rigReply { return &rigReply{Skip: true} })

	result := make(chan error, 1)
	go func() { result <- agenttest.SendInput(r.agent, "hello", nil) }()
	assert.Equal(t, promptAckTimeout, testutil.WaitForTimer(t, ctx, ack))
	r.clock.Advance(promptAckTimeout - time.Nanosecond).MustWait(ctx)
	select {
	case err := <-result:
		t.Fatalf("the wait ended before its limit: %v", err)
	default:
	}
	active, _ := r.sink.LastTurnActive()
	assert.True(t, active, "the turn stays armed while omp can still acknowledge the prompt")

	r.clock.Advance(time.Nanosecond).MustWait(ctx)
	select {
	case err := <-result:
		assert.ErrorIs(t, err, agent.ErrDeliveryUncertain)
		assert.ErrorContains(t, err, "within 10s")
	case <-ctx.Done():
		t.Fatal("the wait did not end at its limit")
	}
	active, _ = r.sink.LastTurnActive()
	assert.False(t, active, "an unacknowledged prompt releases its arm; a run it starts later arms the turn again")
}

func TestSendInputOnAStoppedAgent(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.agent.SetStoppedForTest(true)
	assert.ErrorContains(t, agenttest.SendInput(r.agent, "hello", nil), "stopped")
	assert.Empty(t, r.sink.TurnActives(), "a stopped agent arms no turn")
}

// omp exits while the worker waits for the acknowledgement. The exit is a
// failure, not an uncertain delivery: no process is left to run the prompt.
func TestSendInputReleasesTheArmWhenOmpExitsBeforeItsAcknowledgement(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	// The mock clock never ends the acknowledgement wait: only the exit may.
	r.respond(func(command recordedCommand) *rigReply {
		if command.Type == CommandPrompt {
			return &rigReply{Skip: true}
		}
		return nil
	})
	result := make(chan error, 1)
	go func() { result <- agenttest.SendInput(r.agent, "hello", nil) }()
	r.waitForCommand(CommandPrompt, 1)

	r.exit()
	select {
	case err := <-result:
		require.Error(t, err)
		assert.NotErrorIs(t, err, agent.ErrDeliveryUncertain)
	case <-time.After(30 * time.Second):
		t.Fatal("the input still waits after omp exited")
	}
	active, _ := r.sink.LastTurnActive()
	assert.False(t, active, "the arm the prompt took is released")
}

func TestSendInputReleasesTheArmWhenThePromptCannotBeWritten(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	require.NoError(t, r.stdinW.Close())

	assert.ErrorContains(t, agenttest.SendInput(r.agent, "hello", nil), "write omp prompt")
	assert.Equal(t, []bool{true, false}, r.sink.TurnActives(),
		"the turn is armed before the write and released when the write fails")
}

// A steer that omp refused continues nothing, so an end with `isTerminal:
// false` that follows it still ends the turn.
func TestARefusedSteerContinuesNothing(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.respond(func(command recordedCommand) *rigReply {
		if command.Type == CommandPrompt {
			return &rigReply{Error: "the steer queue is full"}
		}
		return nil
	})
	r.emit(`{"type":"agent_start"}`)

	var refused *commandError
	require.ErrorAs(t, agenttest.SteerInput(r.agent, agent.SteerRequest{Content: "guide"}), &refused)
	active, _ := r.sink.LastTurnActive()
	assert.True(t, active, "a refused steer leaves the running turn alone")

	r.emit(`{"type":"agent_end","isTerminal":false,"messages":[]}`)
	active, _ = r.sink.LastTurnActive()
	assert.False(t, active)
	assert.Len(t, turnEndRows(r.sink.Messages()), 1)
}

func TestPromptInvokesAgent(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		data string
		want bool
	}{
		{name: "no data", data: "", want: true},
		{name: "a null", data: "null", want: true},
		{name: "a slash command omp answered itself", data: `{"agentInvoked":false}`, want: false},
		{name: "a prompt omp hands to the model", data: `{"agentInvoked":true}`, want: true},
		{name: "data that states nothing", data: `{}`, want: true},
		{name: "data of another shape", data: `["x"]`, want: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tc.want, promptInvokesAgent(json.RawMessage(tc.data)))
		})
	}
}

func TestPromptPayload(t *testing.T) {
	t.Parallel()
	text := &leapmuxv1.Attachment{Filename: "notes.txt", MimeType: "text/plain", Data: []byte("attached text")}
	other := &leapmuxv1.Attachment{Filename: "more.txt", MimeType: "text/plain", Data: []byte("more text")}
	image := &leapmuxv1.Attachment{Filename: "shot.png", MimeType: "image/png", Data: []byte{0x89, 0x50, 0x4e, 0x47}}
	pdf := &leapmuxv1.Attachment{Filename: "a.pdf", MimeType: "application/pdf", Data: []byte("%PDF")}
	binary := &leapmuxv1.Attachment{Filename: "a.bin", MimeType: "application/x-thing", Data: []byte{0xff, 0xfe}}
	block := func(attachment *leapmuxv1.Attachment) string {
		return providerkit.BuildInlineTextAttachmentBlock(agent.ClassifyAttachments([]*leapmuxv1.Attachment{attachment})[0])
	}

	t.Run("a text attachment with no message opens the message", func(t *testing.T) {
		t.Parallel()
		payload := promptPayload("", agent.ClassifyAttachments([]*leapmuxv1.Attachment{text}))
		assert.Equal(t, block(text), payload["message"], "no blank line precedes the first block")
		assert.NotContains(t, payload, "images")
	})

	t.Run("text attachments follow the message in order", func(t *testing.T) {
		t.Parallel()
		payload := promptPayload("look", agent.ClassifyAttachments([]*leapmuxv1.Attachment{text, nil, other}))
		assert.Equal(t, "look\n\n"+block(text)+"\n\n"+block(other), payload["message"])
	})

	t.Run("an image alone keeps the message empty", func(t *testing.T) {
		t.Parallel()
		payload := promptPayload("", agent.ClassifyAttachments([]*leapmuxv1.Attachment{image}))
		assert.Equal(t, "", payload["message"])
		images, ok := payload["images"].([]map[string]any)
		require.True(t, ok)
		require.Len(t, images, 1)
		assert.Equal(t, "iVBORw==", images[0]["data"])
	})

	t.Run("a PDF and a binary file never reach omp", func(t *testing.T) {
		t.Parallel()
		payload := promptPayload("hi", agent.ClassifyAttachments([]*leapmuxv1.Attachment{pdf, binary}))
		assert.Equal(t, "hi", payload["message"])
		assert.NotContains(t, payload, "images")
	})
}

func TestSteerInput(t *testing.T) {
	t.Parallel()

	t.Run("refuses when no turn runs", func(t *testing.T) {
		r := newRig(t)
		assert.ErrorIs(t, agenttest.SteerInput(r.agent, agent.SteerRequest{Content: "guide"}), agent.ErrNoActiveTurn)
		assert.Empty(t, r.commandsOfType(CommandPrompt))
	})

	t.Run("sends a steering prompt into the running turn", func(t *testing.T) {
		r := newRig(t)
		r.emit(`{"type":"agent_start"}`)
		before := len(r.sink.TurnActives())

		require.NoError(t, agenttest.SteerInput(r.agent, agent.SteerRequest{Content: "guide"}))

		prompts := r.commandsOfType(CommandPrompt)
		require.Len(t, prompts, 1)
		assert.Equal(t, streamingBehaviorSteer, prompts[0].Payload["streamingBehavior"])
		assert.Len(t, r.sink.TurnActives(), before, "a steer arms nothing: the turn already runs")
	})

	t.Run("supports steering", func(t *testing.T) {
		assert.True(t, (&Agent{}).SupportsSteering())
	})
}

func TestInterrupt(t *testing.T) {
	t.Parallel()

	t.Run("is a no-op with no turn", func(t *testing.T) {
		r := newRig(t)
		require.NoError(t, r.agent.Interrupt(agent.StopContext{}))
		assert.Empty(t, r.commandsOfType(CommandAbort))
	})

	t.Run("sends abort and does not wait for its answer", func(t *testing.T) {
		r := newRig(t)
		r.respond(func(command recordedCommand) *rigReply {
			if command.Type == CommandAbort {
				// omp answers an abort only after the run ended.
				return &rigReply{Skip: true}
			}
			return nil
		})
		r.emit(`{"type":"agent_start"}`)

		require.NoError(t, r.agent.Interrupt(agent.StopContext{}))
		r.waitForCommand(CommandAbort, 1)
	})

	t.Run("refuses a stopped agent", func(t *testing.T) {
		r := newRig(t)
		r.agent.SetStoppedForTest(true)
		assert.ErrorContains(t, r.agent.Interrupt(agent.StopContext{}), "stopped")
	})

	t.Run("wire format matches the provider classifier", func(t *testing.T) {
		r := newRig(t)
		r.emit(`{"type":"agent_start"}`)
		require.NoError(t, r.agent.Interrupt(agent.StopContext{}))
		abort := r.waitForCommand(CommandAbort, 1)[0]
		assert.True(t, ompProvider{}.IsInterrupt(string(abort.Raw)))
	})
}

func TestTheInterruptedTurnReadsAsInterrupted(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.emit(`{"type":"agent_start"}`)
	require.NoError(t, r.agent.Interrupt(agent.StopContext{}))

	// omp can end a stopped run on an error when a tool was still running.
	r.emit(`{"type":"agent_end","isTerminal":true,"messages":[{"role":"assistant","stopReason":"error","errorMessage":"This operation was aborted"}]}`)

	messages := r.sink.Messages()
	require.NotEmpty(t, messages)
	last := messages[len(messages)-1]
	assert.True(t, last.TurnEnd)
	assert.Equal(t, agent.MessageCompletionInterrupted, last.Completion)
}

func TestCompactContext(t *testing.T) {
	t.Parallel()

	t.Run("arms the turn and persists omp's answer", func(t *testing.T) {
		r := newRig(t)
		release := make(chan struct{})
		r.respond(func(command recordedCommand) *rigReply {
			if command.Type == contracts.OhMyPiCommandCompact {
				<-release
				return &rigReply{Data: json.RawMessage(`{"summary":"short","tokensBefore":60030}`)}
			}
			return nil
		})

		require.NoError(t, r.agent.CompactContext())
		active, _ := r.sink.LastTurnActive()
		assert.True(t, active, "the input queue holds the next message while omp compacts")
		assert.Empty(t, r.sink.Notifications(), "a compaction start is live state only")
		assert.Contains(t, r.sink.SessionInfos(), map[string]any{contracts.SessionInfoKeyCompaction: map[string]any{contracts.CompactionFieldTrigger: "manual"}})

		close(release)
		waitFor(t, func() bool {
			active, _ := r.sink.LastTurnActive()
			return !active && r.sink.NotificationCount() == 1
		})
		frame := r.sink.LastNotification().Content
		assert.Contains(t, string(frame), `"command":"compact"`)
		assert.Contains(t, string(frame), `"tokensBefore":60030`)
		assert.Equal(t, agent.NotificationKindCompactionBoundary, ompProvider{}.Classify(frame).Kind())
	})

	t.Run("persists a refusal as a boundary", func(t *testing.T) {
		r := newRig(t)
		r.respond(func(command recordedCommand) *rigReply {
			if command.Type == contracts.OhMyPiCommandCompact {
				return &rigReply{Error: "Nothing to compact (session too small)"}
			}
			return nil
		})
		require.NoError(t, r.agent.CompactContext())
		waitFor(t, func() bool { return r.sink.NotificationCount() == 1 })
		frame := r.sink.LastNotification().Content
		assert.Contains(t, string(frame), "Nothing to compact")
		assert.Equal(t, agent.NotificationKindCompactionBoundary, ompProvider{}.Classify(frame).Kind())
		waitFor(t, func() bool {
			active, _ := r.sink.LastTurnActive()
			return !active
		})
	})

	t.Run("refuses a busy agent", func(t *testing.T) {
		r := newRig(t)
		r.emit(`{"type":"agent_start"}`)
		assert.ErrorIs(t, r.agent.CompactContext(), agent.ErrAgentBusy)
		assert.Empty(t, r.commandsOfType(contracts.OhMyPiCommandCompact))
	})

	t.Run("refuses a stopped agent", func(t *testing.T) {
		r := newRig(t)
		r.agent.SetStoppedForTest(true)
		assert.ErrorContains(t, r.agent.CompactContext(), "stopped")
		assert.Empty(t, r.sink.TurnActives(), "a stopped agent arms no turn")
		assert.Empty(t, r.sink.Notifications(), "no compaction notice shows")
	})

	t.Run("an exit before omp answers persists the failure and releases the turn", func(t *testing.T) {
		r := newRig(t)
		r.respond(func(command recordedCommand) *rigReply {
			if command.Type == contracts.OhMyPiCommandCompact {
				return &rigReply{Skip: true}
			}
			return nil
		})
		require.NoError(t, r.agent.CompactContext())
		r.waitForCommand(contracts.OhMyPiCommandCompact, 1)

		r.exit()
		waitFor(t, func() bool {
			active, _ := r.sink.LastTurnActive()
			return !active
		})
		notifications := r.sink.Notifications()
		require.Len(t, notifications, 1)
		assert.Equal(t, contracts.NotificationTypeCompactionEnded, notifications[0][contracts.NotificationFieldType])
		assert.Equal(t, contracts.CompactionEndOutcomeFailed, notifications[0][contracts.NotificationFieldOutcome])
		assert.NotEmpty(t, notifications[0][contracts.NotificationFieldError])
		assert.Contains(t, r.sink.SessionInfos(), map[string]any{contracts.SessionInfoKeyCompaction: nil})
		assert.Zero(t, r.sink.NotificationCount(), "no omp frame answered the command")
	})
}

func TestStopPersistsTheUnfinishedOutput(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.emit(
		`{"type":"agent_start"}`,
		`{"type":"message_update","assistantMessageEvent":{"type":"text_delta","contentIndex":0,"delta":"Half a sen"}}`,
		`{"type":"tool_execution_start","toolCallId":"call_1","toolName":"bash","args":{"command":"sleep 9"}}`,
		`{"type":"tool_execution_update","toolCallId":"call_1","toolName":"bash","args":{"command":"sleep 9"},"partialResult":{"content":[{"type":"text","text":"partial\n"}],"details":{}}}`,
	)

	r.agent.Stop()

	assert.NotEmpty(t, r.commandsOfType(CommandAbort), "a running turn is aborted before stdin closes")
	var assembled, tool *agenttest.Message
	messages := r.sink.Messages()
	for i, message := range messages {
		switch {
		case message.Closing && message.SpanID == "call_1":
			tool = &messages[i]
		case strings.Contains(string(message.Content), "Half a sen"):
			assembled = &messages[i]
		}
	}
	require.NotNil(t, assembled, "the streamed text is kept")
	assert.Contains(t, string(assembled.Content), string(agent.MessageCompletionInterrupted),
		"the kept text states that the stop cut it short")
	require.NotNil(t, tool, "the running call is closed with its start frame")
	assert.Contains(t, string(tool.Content), `"type":"tool_execution_start"`)
	assert.Contains(t, string(tool.SupplementalContent), "partial")
	active, _ := r.sink.LastTurnActive()
	assert.False(t, active)
}

// omp answers an abort only after the run it stops has ended, so Stop waits for
// that answer at most abortWaitOnStop. The teardown then runs all the same, and
// the unfinished output is kept only after the wait, when no frame can follow.
func TestStopWaitsForTheAbortAtMostItsLimit(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	ctx := testutil.DeadlineContext(t)
	abort := r.clock.Trap().NewTimer(providerkit.AwaitResponseTimerTag, CommandAbort)
	defer abort.Close()
	r.respond(func(command recordedCommand) *rigReply {
		if command.Type == CommandAbort {
			return &rigReply{Skip: true}
		}
		return nil
	})
	r.emit(
		`{"type":"agent_start"}`,
		`{"type":"message_update","assistantMessageEvent":{"type":"text_delta","contentIndex":0,"delta":"Half a sen"}}`,
	)
	r.awaitStatsRead()

	stopped := make(chan struct{})
	go func() {
		r.agent.Stop()
		close(stopped)
	}()
	assert.Equal(t, abortWaitOnStop, testutil.WaitForTimer(t, ctx, abort))
	r.clock.Advance(abortWaitOnStop - time.Nanosecond).MustWait(ctx)
	select {
	case <-stopped:
		t.Fatal("Stop returned before the abort's limit")
	default:
	}
	assert.False(t, r.agent.IsStopped(), "stdin stays open while omp can still answer the abort")
	assert.Empty(t, r.sink.Messages())

	r.clock.Advance(time.Nanosecond).MustWait(ctx)
	select {
	case <-stopped:
	case <-ctx.Done():
		t.Fatal("Stop did not go on at the abort's limit")
	}
	assert.True(t, r.agent.IsStopped())
	assert.Len(t, r.commandsOfType(CommandAbort), 1)
	messages := r.sink.Messages()
	require.Len(t, messages, 1)
	assert.Contains(t, string(messages[0].Content), "Half a sen")
	assert.Contains(t, string(messages[0].Content), string(agent.MessageCompletionInterrupted))
}

func TestStopWithNoTurnSendsNoAbort(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.agent.Stop()
	assert.True(t, r.agent.IsStopped())
	assert.Empty(t, r.commandsOfType(CommandAbort), "nothing runs, so nothing is aborted")

	messages := len(r.sink.Messages())
	r.agent.Stop()
	assert.Len(t, r.sink.Messages(), messages, "a second stop persists nothing more")
}

// A stop before a restart discards the output, so the restarted agent does not
// find a copy of the unfinished text and calls in its transcript.
func TestAStopThatDiscardsTheOutputPersistsNoUnfinishedOutput(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.emit(
		`{"type":"agent_start"}`,
		`{"type":"message_update","assistantMessageEvent":{"type":"text_delta","contentIndex":0,"delta":"Half a sen"}}`,
		frameBashStart,
	)
	persisted := len(r.sink.Messages())

	r.agent.DiscardOutput()
	r.agent.Stop()

	assert.Len(t, r.sink.Messages(), persisted, "neither the streamed text nor the running call is persisted")
	active, _ := r.sink.LastTurnActive()
	assert.False(t, active)
}

// omp exits with nothing asking it to. Wait keeps what it left unfinished and
// states that the output ended on an error.
func TestAnUnexpectedExitKeepsTheUnfinishedOutputAsAnError(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.emit(
		`{"type":"agent_start"}`,
		`{"type":"message_update","assistantMessageEvent":{"type":"text_delta","contentIndex":0,"delta":"Half a sen"}}`,
		frameBashStart,
		frameTaskStart, frameStarted,
	)

	r.exit()
	require.NoError(t, r.agent.Wait())

	var assembled, tool *agenttest.Message
	messages := r.sink.Messages()
	for i, message := range messages {
		switch {
		case message.Closing && message.SpanID == "call_1":
			tool = &messages[i]
		case strings.Contains(string(message.Content), "Half a sen"):
			assembled = &messages[i]
		}
	}
	require.NotNil(t, assembled, "the streamed text is kept")
	assert.Equal(t, assembledTextRow("Half a sen", agent.MessageCompletionError), assembledRow(t, *assembled))
	require.NotNil(t, tool, "the running call is closed")
	assert.Equal(t, agent.MessageCompletionError, tool.Completion)
	assert.Equal(t, bgtask.StatusFailed, subagentRow(t, r, "Probe").Status, "the subagent ended with the process")
	active, _ := r.sink.LastTurnActive()
	assert.False(t, active)
}

type ompGateSink struct {
	agent.ProviderServices
	entered        chan struct{}
	release        chan struct{}
	d1Canceled     chan struct{}
	enterOnce      sync.Once
	cancelOnce     sync.Once
	inPersistStart atomic.Bool
	overlapped     atomic.Bool
}

func (s *ompGateSink) PersistMessage(source leapmuxv1.MessageSource, content agent.MessageContent, span agent.SpanInfo) error {
	if span.SpanID == "call_race" && !span.Closing {
		s.inPersistStart.Store(true)
		defer s.inPersistStart.Store(false)
		s.enterOnce.Do(func() { close(s.entered) })
		<-s.release
	} else if span.SpanID == "call_race" && span.Closing {
		if s.inPersistStart.Load() {
			s.overlapped.Store(true)
		}
	}
	return s.ProviderServices.PersistMessage(source, content, span)
}

func (s *ompGateSink) CancelControlRequest(requestID string) {
	s.ProviderServices.CancelControlRequest(requestID)
	if requestID == "dlg-idle" {
		s.cancelOnce.Do(func() { close(s.d1Canceled) })
	}
}

func TestOhMyPiIdleInterruptSerializedWithHandleFrame(t *testing.T) {
	t.Parallel()

	t.Run("idle interrupt cannot interleave with concurrent tool_execution_start", func(t *testing.T) {
		t.Parallel()
		for range 5 {
			r := newRig(t)
			var gate *ompGateSink
			r.agent.sink = agent.DecorateProviderServices(r.agent.sink, func(base agent.ProviderServices) agent.ProviderServices {
				gate = &ompGateSink{
					ProviderServices: base,
					entered:          make(chan struct{}),
					release:          make(chan struct{}),
					d1Canceled:       make(chan struct{}),
				}
				return gate
			})
			// Publish an idle dialog so Interrupt signals d1Canceled right before entering the idle cleanup section.
			r.emit(`{"type":"extension_ui_request","id":"dlg-idle","method":"confirm","title":"Continue?"}`)

			handleDone := make(chan struct{})
			go func() {
				defer close(handleDone)
				r.agent.HandleOutput([]byte(`{"type":"tool_execution_start","toolCallId":"call_race","toolName":"bash","args":{"command":"sleep 10"}}`))
			}()
			<-gate.entered

			interruptDone := make(chan error, 1)
			go func() {
				interruptDone <- r.agent.Interrupt(agent.StopContext{})
			}()
			<-gate.d1Canceled
			for range 64 {
				runtime.Gosched()
			}
			close(gate.release)
			<-handleDone
			require.NoError(t, <-interruptDone)

			assert.False(t, gate.overlapped.Load(), "idle interrupt must not overlap an in-flight handleFrame")
			assert.Contains(t, r.sink.ClosedSpans(), "call_race")
			assert.Empty(t, r.sink.GetSpanType("call_race"), "call_race must not remain orphaned in live span tracker after idle interrupt")
		}
	})

	t.Run("concurrent idle interrupt handleFrame and Stop have no race or deadlock", func(t *testing.T) {
		t.Parallel()
		r := newRig(t)
		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			for range 25 {
				r.agent.HandleOutput([]byte(`{"type":"agent_start"}`))
				r.agent.HandleOutput([]byte(`{"type":"tool_execution_start","toolCallId":"call_1","toolName":"bash","args":{"command":"echo ok"}}`))
				r.agent.HandleOutput([]byte(`{"type":"agent_end","messages":[{"role":"assistant","stopReason":"stop"}]}`))
			}
		}()
		go func() {
			defer wg.Done()
			for range 25 {
				_ = r.agent.Interrupt(agent.StopContext{})
			}
		}()
		wg.Wait()
		r.agent.Stop()
	})
}

func TestSendIdentifiedSteerLockedPaths(t *testing.T) {
	t.Parallel()

	enableBridge := func(r *rig) {
		r.agent.steerBridge = ompSteerBridge{Capability: "steer-ready", Prefix: "steer-prefix:"}
		r.emit(`{"type":"available_commands_update","commands":[{"name":"steer-ready","source":"extension"}]}`,
			`{"type":"agent_start"}`)
	}

	t.Run("timeout returns ErrDeliveryUncertain and preserves identifiedSteers", func(t *testing.T) {
		t.Parallel()
		r := newRig(t)
		enableBridge(r)
		r.awaitStatsRead()
		ctx := testutil.DeadlineContext(t)
		ack := r.clock.Trap().NewTimer(ompPromptAckTimerTag)
		defer ack.Close()
		r.respond(func(command recordedCommand) *rigReply {
			if command.Type == CommandPrompt {
				return &rigReply{Skip: true}
			}
			return nil
		})

		errCh := make(chan error, 1)
		go func() {
			errCh <- agenttest.SteerInput(r.agent, agent.SteerRequest{
				Content: "Slow steer.", InputID: "steer-to", AttemptID: "att-to",
			})
		}()
		assert.Equal(t, promptAckTimeout, testutil.WaitForTimer(t, ctx, ack))
		r.clock.Advance(promptAckTimeout).MustWait(ctx)

		err := <-errCh
		require.ErrorIs(t, err, agent.ErrDeliveryUncertain)
		assert.ErrorContains(t, err, "within 10s")

		cmds := r.waitForCommand(CommandPrompt, 1)
		require.Len(t, cmds, 1)
		r.agent.Mu.Lock()
		_, kept := r.agent.identifiedSteers[cmds[0].ID]
		r.agent.Mu.Unlock()
		assert.True(t, kept, "timeout must preserve identifiedSteers so a late echo can resolve it")

		r.emit(fmt.Sprintf(`{"type":"message_end","message":{"role":"user","steering":true,"leapmuxInputId":%q}}`, cmds[0].ID))
		resolutions := r.sink.SteerResolutions()
		require.Len(t, resolutions, 1)
		assert.Equal(t, agent.SteerOutcomeEchoed, resolutions[0].Outcome)
		assert.Equal(t, "steer-to", resolutions[0].InputID)
	})

	t.Run("explicit commandError refusal removes identifiedSteers and drops steer", func(t *testing.T) {
		t.Parallel()
		r := newRig(t)
		enableBridge(r)
		r.respond(func(command recordedCommand) *rigReply {
			if command.Type == CommandPrompt {
				return &rigReply{Error: "steer rejected"}
			}
			return nil
		})

		err := agenttest.SteerInput(r.agent, agent.SteerRequest{
			Content: "Refused steer.", InputID: "steer-ref", AttemptID: "att-ref",
		})
		var refused *commandError
		require.ErrorAs(t, err, &refused)
		assert.NotErrorIs(t, err, agent.ErrDeliveryUncertain)

		r.agent.Mu.Lock()
		assert.Empty(t, r.agent.identifiedSteers)
		assert.Empty(t, r.agent.turn.steers)
		assert.Zero(t, r.agent.turn.pendingSteers)
		r.agent.Mu.Unlock()

		r.emit(`{"type":"agent_end","isTerminal":false,"messages":[]}`)
		assert.False(t, r.agent.PublishTurnActive().Active)
	})

	t.Run("non-commandError ack error returns ErrDeliveryUncertain and preserves identifiedSteers", func(t *testing.T) {
		t.Parallel()
		r := newRig(t)
		enableBridge(r)
		r.respond(func(command recordedCommand) *rigReply {
			if command.Type == CommandPrompt {
				// Invalid type for "success" causes parseResponse to return a JSON decode error, not *commandError.
				return &rigReply{
					Skip:   true,
					Before: []string{fmt.Sprintf(`{"type":"response","id":%q,"command":"prompt","success":"not-a-bool"}`, command.ID)},
				}
			}
			return nil
		})

		err := agenttest.SteerInput(r.agent, agent.SteerRequest{
			Content: "Malformed ack steer.", InputID: "steer-bad-ack", AttemptID: "att-bad-ack",
		})
		require.ErrorIs(t, err, agent.ErrDeliveryUncertain)

		cmds := r.waitForCommand(CommandPrompt, 1)
		require.Len(t, cmds, 1)
		r.agent.Mu.Lock()
		_, kept := r.agent.identifiedSteers[cmds[0].ID]
		r.agent.Mu.Unlock()
		assert.True(t, kept, "non-refusal ack error must preserve identifiedSteers")
	})

	t.Run("write failure releases identifiedSteers and drops steer", func(t *testing.T) {
		t.Parallel()
		r := newRig(t)
		enableBridge(r)
		require.NoError(t, r.stdinW.Close())

		err := agenttest.SteerInput(r.agent, agent.SteerRequest{
			Content: "Write fail steer.", InputID: "steer-wf", AttemptID: "att-wf",
		})
		require.ErrorContains(t, err, "write omp prompt")

		r.agent.Mu.Lock()
		assert.Empty(t, r.agent.identifiedSteers)
		assert.Empty(t, r.agent.turn.steers)
		assert.Zero(t, r.agent.turn.pendingSteers)
		r.agent.Mu.Unlock()
	})

	t.Run("local command (agentInvoked false) emits echoed resolution, completed reply, and drops steer", func(t *testing.T) {
		t.Parallel()
		r := newRig(t)
		enableBridge(r)
		r.respond(func(command recordedCommand) *rigReply {
			if command.Type == CommandPrompt {
				return &rigReply{Data: json.RawMessage(`{"agentInvoked":false}`)}
			}
			return nil
		})

		require.NoError(t, agenttest.SteerInput(r.agent, agent.SteerRequest{
			Content: "Handled by local hook.", InputID: "steer-local", AttemptID: "att-local",
		}))

		cmds := r.waitForCommand(CommandPrompt, 1)
		require.Len(t, cmds, 1)
		expectedReceipt := agent.NativeInputReceipt{
			SessionID: r.agent.sessionID,
			InputID:   cmds[0].ID,
			TurnID:    cmds[0].ID,
		}
		assert.Equal(t, []agent.SteerResolution{{
			InputID:   "steer-local",
			AttemptID: "att-local",
			Outcome:   agent.SteerOutcomeEchoed,
			Receipt:   expectedReceipt,
		}}, r.sink.SteerResolutions())
		assert.Equal(t, []agent.NativeReplyTurn{{
			SessionID: expectedReceipt.SessionID,
			TurnID:    expectedReceipt.TurnID,
			Outcome:   leapmuxv1.AgentInputTurnOutcome_AGENT_INPUT_TURN_OUTCOME_COMPLETED,
			Inputs:    []agent.NativeReplyBoundary{{InputID: expectedReceipt.InputID, AfterOrdinal: 1}},
		}}, r.sink.NativeReplyTurns())

		r.agent.Mu.Lock()
		assert.Empty(t, r.agent.identifiedSteers)
		assert.Empty(t, r.agent.turn.steers)
		assert.Zero(t, r.agent.turn.pendingSteers)
		r.agent.Mu.Unlock()
	})
}

func TestSendLegacySteerLockedFailurePaths(t *testing.T) {
	t.Parallel()

	t.Run("write failure releases turn steer and legacy ledger", func(t *testing.T) {
		t.Parallel()
		r := newRig(t)
		r.emit(`{"type":"agent_start"}`)
		require.NoError(t, r.stdinW.Close())

		err := agenttest.SteerInput(r.agent, agent.SteerRequest{Content: "write fail"})
		require.ErrorContains(t, err, "write omp prompt")
		assert.Empty(t, r.agent.steers.Pending())
		r.agent.Mu.Lock()
		assert.Empty(t, r.agent.turn.steers)
		assert.Zero(t, r.agent.turn.pendingSteers)
		r.agent.Mu.Unlock()
	})

	t.Run("timeout returns ErrDeliveryUncertain and releases turn steer and legacy ledger", func(t *testing.T) {
		t.Parallel()
		r := newRig(t)
		r.emit(`{"type":"agent_start"}`)
		r.awaitStatsRead()
		ctx := testutil.DeadlineContext(t)
		ack := r.clock.Trap().NewTimer(ompPromptAckTimerTag)
		defer ack.Close()
		r.respond(func(command recordedCommand) *rigReply {
			if command.Type == CommandPrompt {
				return &rigReply{Skip: true}
			}
			return nil
		})

		errCh := make(chan error, 1)
		go func() {
			errCh <- agenttest.SteerInput(r.agent, agent.SteerRequest{Content: "timed out"})
		}()
		assert.Equal(t, promptAckTimeout, testutil.WaitForTimer(t, ctx, ack))
		r.clock.Advance(promptAckTimeout).MustWait(ctx)

		require.ErrorIs(t, <-errCh, agent.ErrDeliveryUncertain)
		assert.Empty(t, r.agent.steers.Pending())
		r.agent.Mu.Lock()
		assert.Empty(t, r.agent.turn.steers)
		assert.Zero(t, r.agent.turn.pendingSteers)
		r.agent.Mu.Unlock()
	})

	t.Run("process exit returns exit error and releases turn steer and legacy ledger", func(t *testing.T) {
		t.Parallel()
		r := newRig(t)
		r.emit(`{"type":"agent_start"}`)
		r.respond(func(command recordedCommand) *rigReply {
			if command.Type == CommandPrompt {
				return &rigReply{Skip: true}
			}
			return nil
		})

		errCh := make(chan error, 1)
		go func() {
			errCh <- agenttest.SteerInput(r.agent, agent.SteerRequest{Content: "exit steer"})
		}()
		r.waitForCommand(CommandPrompt, 1)
		r.exit()

		err := <-errCh
		require.Error(t, err)
		assert.NotErrorIs(t, err, agent.ErrDeliveryUncertain)
		assert.Empty(t, r.agent.steers.Pending())
		r.agent.Mu.Lock()
		assert.Empty(t, r.agent.turn.steers)
		assert.Zero(t, r.agent.turn.pendingSteers)
		r.agent.Mu.Unlock()
	})
}

func TestSendInputSteerRoutingFallsBackToLegacyWhenBridgeReady(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		req  agent.SteerRequest
	}{
		{name: "slash command", req: agent.SteerRequest{Content: "/status", InputID: "i1", AttemptID: "a1"}},
		{name: "leading-space slash command", req: agent.SteerRequest{Content: "  /status", InputID: "i2", AttemptID: "a2"}},
		{name: "empty InputID", req: agent.SteerRequest{Content: "guide", InputID: "", AttemptID: "a3"}},
		{name: "empty AttemptID", req: agent.SteerRequest{Content: "guide", InputID: "i4", AttemptID: ""}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			r := newRig(t)
			r.agent.steerBridge = ompSteerBridge{Capability: "steer-ready", Prefix: "steer-prefix:"}
			r.emit(`{"type":"available_commands_update","commands":[{"name":"steer-ready","source":"extension"}]}`,
				`{"type":"agent_start"}`)

			require.NoError(t, agenttest.SteerInput(r.agent, tc.req))
			cmds := r.commandsOfType(CommandPrompt)
			require.Len(t, cmds, 1)
			assert.Equal(t, tc.req.Content, cmds[0].Payload["message"], "fallback steer must not carry steerBridge.Prefix")
			assert.Equal(t, streamingBehaviorSteer, cmds[0].Payload["streamingBehavior"])
			r.agent.Mu.Lock()
			assert.Empty(t, r.agent.identifiedSteers)
			r.agent.Mu.Unlock()
			assert.Len(t, r.agent.steers.Pending(), 1)
		})
	}
}

func observeOMPPDF(r *rig, commandType, dir string) <-chan error {
	observed := make(chan error, 1)
	r.respond(func(command recordedCommand) *rigReply {
		if command.Type == commandType {
			text, _ := command.Payload["message"].(string)
			select {
			case observed <- agenttest.CheckPDFPrompt(dir, text):
			default:
				r.t.Error("Oh My Pi received an extra PDF input command")
			}
		}
		return nil
	})
	return observed
}

func TestPDFPathDelivery(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"send", "legacy", "bridge"} {
		for _, mixed := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/mixed=%t", mode, mixed), func(t *testing.T) {
				t.Parallel()
				r := newRig(t)
				r.agent.workingDir = t.TempDir()
				_, err := r.agent.SendInputForSession("old", agent.Input{Text: "", Attachments: []*leapmuxv1.Attachment{agenttest.PDFAttachment()}})
				require.ErrorIs(t, err, agent.ErrInputSessionChanged)
				if mode == "bridge" {
					r.agent.steerBridge = ompSteerBridge{Capability: "pdf", Prefix: "bridge:"}
					r.emit(`{"type":"available_commands_update","commands":[{"name":"pdf","source":"extension"}]}`)
				}
				if mode != "send" {
					r.emit(`{"type":"agent_start"}`)
				}
				observed := observeOMPPDF(r, CommandPrompt, r.agent.workingDir)
				agenttest.PDFDispatch(t, r.agent.workingDir, mixed, func(text string, files []*leapmuxv1.Attachment) error {
					var receipt agent.InputDelivery
					var err error
					if mode == "send" {
						receipt, err = r.agent.SendInputForSession(r.agent.sessionID, agent.Input{Text: text, Attachments: files})
					} else {
						receipt, err = r.agent.SteerInput(agent.SteerRequest{Content: text, Attachments: files, InputID: "input", AttemptID: "attempt"})
					}
					if err != nil {
						assert.Empty(t, receipt)
						assert.Empty(t, r.commandsOfType(CommandPrompt))
						r.agent.Mu.Lock()
						assert.Equal(t, mode != "send", r.agent.turn.active)
						assert.Empty(t, r.agent.turn.armedBy)
						assert.Empty(t, r.agent.turn.steers)
						assert.Empty(t, r.agent.replyPrompts)
						assert.Nil(t, r.agent.replyAwaiting)
						assert.Nil(t, r.agent.replyOutput)
						assert.Empty(t, r.agent.identifiedSteers)
						r.agent.Mu.Unlock()
						assert.Empty(t, r.agent.steers.Pending())
						assert.Empty(t, r.sink.SteerResolutions())
						assert.Empty(t, r.sink.SteerEchoReports())
					}
					return err
				})
				calls := r.commandsOfType(CommandPrompt)
				require.Len(t, calls, 1)
				require.Len(t, observed, 1)
				require.NoError(t, <-observed)
				text := calls[0].Payload["message"].(string)
				assert.Equal(t, mixed, strings.Contains(text, "KEEP_TEXT"))
				assert.Equal(t, mode == "bridge", strings.HasPrefix(text, "bridge:"))
			})
		}
	}
}

func TestPDFRootInputRequiresOriginalTurn(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		steer  bool
		frames []string
		err    error
	}{
		{name: "idle turn starts", frames: []string{`{"type":"agent_start"}`}, err: agent.ErrAgentBusy},
		{name: "idle turn starts and ends", frames: []string{`{"type":"agent_start"}`, `{"type":"agent_end","isTerminal":true,"messages":[]}`}, err: agent.ErrAgentBusy},
		{name: "active turn ends", steer: true, frames: []string{`{"type":"agent_end","isTerminal":true,"messages":[]}`}, err: agent.ErrNoActiveTurn},
		{name: "active turn is replaced", steer: true, frames: []string{`{"type":"agent_end","isTerminal":true,"messages":[]}`, `{"type":"agent_start"}`}, err: agent.ErrNoActiveTurn},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			r := newRig(t)
			a := r.agent
			a.workingDir = testutil.NewGitRepo(t)
			a.steerBridge = ompSteerBridge{Capability: "pdf", Prefix: "bridge:"}
			r.emit(`{"type":"available_commands_update","commands":[{"name":"pdf","source":"extension"}]}`)
			var steer *agent.SteerRequest
			pdf := []*leapmuxv1.Attachment{agenttest.PDFAttachment()}
			if tc.steer {
				r.emit(`{"type":"agent_start"}`)
				steer = &agent.SteerRequest{Attachments: pdf, InputID: "input", AttemptID: "attempt"}
			}
			t.Cleanup(uploads.BeforeUploadReturnsForTest(a.workingDir, func() {
				r.emit(tc.frames...)
			}))
			receipt, err := a.sendInput(nil, "", pdf, steer)
			assert.ErrorIs(t, err, tc.err)
			assert.Empty(t, receipt)
			assert.Empty(t, r.commandsOfType(CommandPrompt))
			a.Mu.Lock()
			assert.Empty(t, a.replyPrompts)
			assert.Empty(t, a.identifiedSteers)
			assert.Empty(t, a.turn.steers)
			a.Mu.Unlock()
			assert.Empty(t, a.steers.Pending())
			assert.Empty(t, r.sink.SteerResolutions())
		})
	}
}

func TestPDFUploadReleasesSessionMu(t *testing.T) {
	t.Parallel()

	t.Run("releases sessionMu during PDF upload", func(t *testing.T) {
		t.Parallel()
		r := newRig(t)
		a := r.agent
		a.workingDir = t.TempDir()
		lockedDuringUpload := true
		t.Cleanup(uploads.BeforeUploadReturnsForTest(a.workingDir, func() {
			if a.sessionMu.TryLock() {
				lockedDuringUpload = false
				a.sessionMu.Unlock()
			}
		}))
		_, err := a.sendInput(nil, "Read.", []*leapmuxv1.Attachment{agenttest.PDFAttachment()}, nil)
		require.NoError(t, err)
		assert.False(t, lockedDuringUpload, "PDF upload must not hold sessionMu")
	})

	t.Run("stop during PDF upload does not mask as ErrInputSessionChanged", func(t *testing.T) {
		t.Parallel()
		r := newRig(t)
		a := r.agent
		a.workingDir = t.TempDir()
		t.Cleanup(uploads.BeforeUploadReturnsForTest(a.workingDir, func() {
			a.SetStoppedForTest(true)
			a.Mu.Lock()
			a.sessionID = ""
			a.Mu.Unlock()
		}))
		_, err := a.sendInput(nil, "Read.", []*leapmuxv1.Attachment{agenttest.PDFAttachment()}, nil)
		require.ErrorContains(t, err, "agent is stopped")
		assert.NotErrorIs(t, err, agent.ErrInputSessionChanged)
	})
}
