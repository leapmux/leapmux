package copilot

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// newCopilotOffReaderAgent builds an agent whose connection is present but stopped
// nowhere. offReader reads sessionMu and the stopped flag, and both resolve here.
func newCopilotOffReaderAgent() *Agent {
	return &Agent{
		copilotConnection: &copilotConnection{JSONRPCProcess: providerkit.JSONRPCProcess{
			Process: providerkit.NewProcessFrom(providerkit.ProcessConfig{Ctx: context.Background(), Stdin: agenttest.FailingStdin{}}),
		}},
		sink: agent.NewProviderServices(&agenttest.Sink{}), sessionID: "session",
	}
}

// A burst of change events must not start a request for each one. The runtime states
// that an axis moved and not what it became, so every request in the burst reads the
// same answer, and the order they finish in decides which answer stands.
func TestCopilotOffReaderKeepsOneRunOfAKeyInFlight(t *testing.T) {
	a := newCopilotOffReaderAgent()
	started := make(chan struct{})
	release := make(chan struct{})
	var runs atomic.Int64
	work := func() {
		if runs.Add(1) == 1 {
			close(started)
			<-release
		}
	}

	a.offReader(copilotReadSettings, work)
	<-started
	// Three more events arrive while the first read is in flight.
	for range 3 {
		a.offReader(copilotReadSettings, work)
	}
	assert.Equal(t, int64(1), runs.Load(), "a request that arrives mid-read starts no second read")
	close(release)

	// One more run follows, because a change that arrived mid-read can carry a state the
	// read already passed. Three requests still buy exactly one of them.
	require.Eventually(t, func() bool { return runs.Load() == 2 }, offReaderWait, time.Millisecond)
	// The runner deletes the entry after the work returns, so the count can reach
	// its end a moment before the entry goes.
	assert.Eventually(t, a.backgroundWork.Idle, offReaderWait, time.Millisecond, "a finished read leaves no entry behind")
}

// offReaderWait limits each wait for a background read. A wait that succeeds
// returns at once, so the limit is generous for a loaded machine.
const offReaderWait = 30 * time.Second

// A read that nobody interrupted runs exactly once.
func TestCopilotOffReaderRunsOnceForOneRequest(t *testing.T) {
	a := newCopilotOffReaderAgent()
	var runs atomic.Int64
	a.offReader(copilotReadGoal, func() { runs.Add(1) })
	require.Eventually(t, func() bool { return runs.Load() == 1 }, offReaderWait, time.Millisecond)
	assert.Eventually(t, a.backgroundWork.Idle, offReaderWait, time.Millisecond, "a finished read leaves no entry behind")
}

// The keys stand apart: an objective read and a settings read never wait for each other.
func TestCopilotOffReaderSeparatesItsKeys(t *testing.T) {
	a := newCopilotOffReaderAgent()
	goalRan := make(chan struct{})
	settingsRan := make(chan struct{})
	block := make(chan struct{})
	defer close(block)

	a.offReader(copilotReadGoal, func() {
		close(goalRan)
		<-block
	})
	<-goalRan
	a.offReader(copilotReadSettings, func() { close(settingsRan) })
	select {
	case <-settingsRan:
	case <-time.After(offReaderWait):
		t.Fatal("a settings read waited for the objective read")
	}
}

// A stopped process answers nothing, so the work never starts.
func TestCopilotOffReaderRefusesAStoppedProcess(t *testing.T) {
	a := newCopilotOffReaderAgent()
	a.SetStoppedForTest(true)
	var runs atomic.Int64
	a.offReader(copilotReadGoal, func() { runs.Add(1) })
	require.Eventually(t, a.backgroundWork.Idle, offReaderWait, time.Millisecond)
	assert.Zero(t, runs.Load())
}

// An inbound REQUEST needs an answer. The session configuration opts into
// requestPermission and requestElicitation, so the runtime can ask; without a reply it
// waits for its own timeout. The frame still reaches the transcript.
func TestCopilotAnswersAnUnsupportedRequest(t *testing.T) {
	sink := &agenttest.Sink{}
	written := &agenttest.Stdin{}
	a := &Agent{
		copilotConnection: &copilotConnection{JSONRPCProcess: providerkit.JSONRPCProcess{
			Process:      providerkit.NewProcessFrom(providerkit.ProcessConfig{Ctx: context.Background(), Stdin: agenttest.NopStdin(written)}),
			FrameMessage: frameCopilotJSON,
		}},
		sink: agent.NewProviderServices(sink), sessionID: "session",
	}

	raw := []byte(`{"jsonrpc":"2.0","id":9007199254740993,"method":"session/requestSomethingNew","params":{}}`)
	a.HandleOutput(raw)

	// The refusal is written on its OWN goroutine, so that a reply to a runtime
	// which is not draining its stdin cannot stall the read loop that must keep
	// draining the runtime's stdout -- and, here, cannot hold outputMu across the
	// write and leave Stop unable to close stdin and end the stall.
	var answer string
	require.Eventually(t, func() bool {
		answer = written.String()
		return strings.Contains(answer, `"code":-32601`)
	}, 2*time.Second, 5*time.Millisecond, "the unsupported request is answered")
	require.Contains(t, answer, `"code":-32601`)
	require.Contains(t, answer, "Method not supported: session/requestSomethingNew")
	assert.Contains(t, answer, `"id":9007199254740993`,
		"the identifier returns exactly as it arrived, above the range a float keeps")
	require.Len(t, sink.Messages(), 1, "the frame still reaches the transcript")
	assert.Equal(t, raw, sink.Messages()[0].Content)
}

// A NOTIFICATION carries no id and needs no answer. Writing one would put a response
// with a null identifier on the wire, which the runtime cannot route.
func TestCopilotAnswersNoNotification(t *testing.T) {
	written := &agenttest.Stdin{}
	a := &Agent{
		copilotConnection: &copilotConnection{JSONRPCProcess: providerkit.JSONRPCProcess{
			Process:      providerkit.NewProcessFrom(providerkit.ProcessConfig{Ctx: context.Background(), Stdin: agenttest.NopStdin(written)}),
			FrameMessage: frameCopilotJSON,
		}},
		sink: agent.NewProviderServices(&agenttest.Sink{}), sessionID: "session",
	}

	for _, raw := range []string{
		`{"jsonrpc":"2.0","method":"session/somethingHappened","params":{}}`,
		`{"jsonrpc":"2.0","id":null,"method":"session/somethingHappened","params":{}}`,
		`{"jsonrpc":"2.0","method":"session.lifecycle","params":{}}`,
	} {
		a.HandleOutput([]byte(raw))
	}
	// Never, not a bare Empty. RefuseUnsupportedRequest answers on its own goroutine,
	// so NOTHING is written on the calling goroutine for any input at all -- an Empty
	// assertion straight after a synchronous call is therefore true whether or not the
	// guard holds, and deleting the guard left this test green.
	require.Never(t, func() bool { return written.String() != "" },
		200*time.Millisecond, 5*time.Millisecond, "a notification draws no reply")

	// And the machinery is live rather than merely idle: one genuine unsupported
	// REQUEST is answered, exactly once, with no null identifier beside it.
	a.HandleOutput([]byte(`{"jsonrpc":"2.0","id":1,"method":"session/requestSomethingNew","params":{}}`))
	var answer string
	require.Eventually(t, func() bool {
		answer = written.String()
		return strings.Contains(answer, `"code":-32601`)
	}, 2*time.Second, 5*time.Millisecond, "the unsupported request is answered")
	assert.Equal(t, 1, strings.Count(answer, `"code":-32601`), "only the request draws a reply")
	assert.NotContains(t, answer, `"id":null`, "a reply with a null id cannot be routed")
}

// A response the correlator already declined must not draw an error reply: it carries
// no method, so it is nobody's request.
func TestCopilotAnswersNoOrphanResponse(t *testing.T) {
	written := &agenttest.Stdin{}
	a := &Agent{
		copilotConnection: &copilotConnection{JSONRPCProcess: providerkit.JSONRPCProcess{
			Process:      providerkit.NewProcessFrom(providerkit.ProcessConfig{Ctx: context.Background(), Stdin: agenttest.NopStdin(written)}),
			FrameMessage: frameCopilotJSON,
		}},
		sink: agent.NewProviderServices(&agenttest.Sink{}), sessionID: "session",
	}
	a.handleNativeOutput(&providerkit.ParsedLine{
		Raw: []byte(`{"jsonrpc":"2.0","id":7,"result":{}}`),
		ID:  json.RawMessage(`7`),
	})
	// Never, not a bare Empty: the reply travels on its own goroutine, so an Empty
	// assertion straight after this call cannot tell a held guard from an unscheduled
	// goroutine. See TestCopilotAnswersNoNotification.
	require.Never(t, func() bool { return written.String() != "" },
		200*time.Millisecond, 5*time.Millisecond, "a response is nobody's request and draws no reply")
}

type copilotSteerRequest struct {
	ID     int64           `json:"id"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params"`
}

type copilotSteerScript struct {
	removed        bool
	earlyEcho      bool
	echoOnWithdraw bool
	sendError      bool
	sendResult     json.RawMessage
	withdrawError  bool
	withdrawResult json.RawMessage
}

func testCopilotSteerRequest(content string) agent.SteerRequest {
	return agent.SteerRequest{InputID: "queued-steer", AttemptID: "steer-attempt", Content: content}
}

func testCopilotSteerResolution(outcome agent.SteerOutcome) agent.SteerResolution {
	resolution := agent.SteerResolution{InputID: "queued-steer", AttemptID: "steer-attempt", Outcome: outcome}
	if outcome == agent.SteerOutcomeEchoed {
		resolution.Receipt = agent.NativeInputReceipt{SessionID: "session-1", InputID: "native-steer", TurnID: "native-steer"}
	}
	return resolution
}

func copilotSteerEcho(t *testing.T, agentID, content string) []byte {
	t.Helper()
	return nativeCopilotEvent(t, agentID, "user.message", map[string]any{
		"content": content, "messageId": "native-steer", "interactionId": "steer-interaction",
	})
}

// copilotRuntimeHarness is an agent whose requests reach a fake runtime that
// answers each method from a table.
type copilotRuntimeHarness struct {
	agent *Agent
	sink  *agenttest.Sink
	// requests holds every request that reached the runtime, in order.
	requests *[]copilotSteerRequest
	// stop stops the process. The cleanup calls it too.
	stop func()
}

// copilotRuntimeResponseLost accepts a request and then stops the fake process
// without answering it.
const copilotRuntimeResponseLost = "response lost"

// copilotRuntimeEchoSessionID answers session.create with the requested ID.
const copilotRuntimeEchoSessionID = "echo session ID"

// newCopilotRuntimeHarness answers each request with answers[method], or with
// `{}` for a method that the table does not list. An answer that starts with
// `{"error"` answers with that error. before, when it is not nil, runs before
// each answer.
func newCopilotRuntimeHarness(t *testing.T, answers map[string]string, before func(a *Agent, method string)) copilotRuntimeHarness {
	t.Helper()
	a, sink := newNativeCopilotForEvents(t)
	var requests []copilotSteerRequest
	done := make(chan struct{})
	var once sync.Once
	finish := func() { once.Do(func() { close(done) }) }
	var stop func()
	writer := agenttest.WriterFunc(func(raw []byte) (int, error) {
		var request copilotSteerRequest
		if err := json.Unmarshal(raw, &request); err != nil {
			return 0, err
		}
		requests = append(requests, request)
		if before != nil {
			before(a, request.Method)
		}
		answer, known := answers[request.Method]
		if !known {
			answer = `{}`
		}
		if answer == copilotRuntimeResponseLost {
			finish()
			return len(raw), nil
		}
		if answer == copilotRuntimeEchoSessionID {
			var config copilotSessionConfig
			if err := json.Unmarshal(request.Params, &config); err != nil {
				return 0, err
			}
			encoded, err := json.Marshal(copilotSessionInfo{SessionID: config.SessionID})
			if err != nil {
				return 0, err
			}
			answer = string(encoded)
		}
		if strings.HasPrefix(answer, `{"error"`) {
			a.Deliver(request.ID, []byte(answer))
			return len(raw), nil
		}
		a.Deliver(request.ID, []byte(`{"result":`+answer+`}`))
		return len(raw), nil
	})
	a.Process = providerkit.NewProcessFrom(providerkit.ProcessConfig{Ctx: t.Context(), Stdin: agenttest.NopStdin(writer), ProcessDone: done})
	stop = func() { finish(); a.Process.Stop() }
	t.Cleanup(stop)
	return copilotRuntimeHarness{agent: a, sink: sink, requests: &requests, stop: stop}
}

// methods returns the method of each request that reached the runtime.
func (h copilotRuntimeHarness) methods() []string {
	methods := make([]string, 0, len(*h.requests))
	for _, request := range *h.requests {
		methods = append(methods, request.Method)
	}
	return methods
}

// lastParams decodes the parameters of the last request.
func (h copilotRuntimeHarness) lastParams(t *testing.T) map[string]any {
	t.Helper()
	require.NotEmpty(t, *h.requests)
	var params map[string]any
	require.NoError(t, json.Unmarshal((*h.requests)[len(*h.requests)-1].Params, &params))
	return params
}

func newCopilotSteeringAgent(t *testing.T, script copilotSteerScript) (*Agent, *agenttest.Sink, *[]copilotSteerRequest) {
	t.Helper()
	a, sink := newNativeCopilotForEvents(t)
	a.active = true
	done := make(chan struct{})
	var calls []copilotSteerRequest
	writer := agenttest.WriterFunc(func(raw []byte) (int, error) {
		var request copilotSteerRequest
		if err := json.Unmarshal(raw, &request); err != nil {
			return 0, err
		}
		calls = append(calls, request)
		result := json.RawMessage(`{}`)
		switch request.Method {
		case "session.send":
			if script.sendError {
				a.Deliver(request.ID, []byte(`{"error":{"code":-32603,"message":"send refused"}}`))
				return len(raw), nil
			}
			if script.earlyEcho {
				a.HandleOutput(copilotSteerEcho(t, "", providerkit.StringField(request.Params, "prompt")))
			}
			result = json.RawMessage(`{"messageId":"native-steer"}`)
			if script.sendResult != nil {
				result = script.sendResult
			}
		case "session.queue.withdrawMessage":
			if script.echoOnWithdraw {
				a.HandleOutput(copilotSteerEcho(t, "", providerkit.StringField(request.Params, "expectedPrompt")))
			}
			if script.withdrawError {
				a.Deliver(request.ID, []byte(`{"error":{"code":-32603,"message":"withdrawal refused"}}`))
				return len(raw), nil
			}
			encoded, err := json.Marshal(map[string]bool{"removed": script.removed})
			if err != nil {
				return 0, err
			}
			result = encoded
			if script.withdrawResult != nil {
				result = script.withdrawResult
			}
		}
		a.Deliver(request.ID, append(append([]byte(`{"result":`), result...), '}'))
		return len(raw), nil
	})
	a.Process = providerkit.NewProcessFrom(providerkit.ProcessConfig{Ctx: t.Context(), Stdin: agenttest.NopStdin(writer), ProcessDone: done})
	t.Cleanup(func() { close(done); a.Process.Stop() })
	return a, sink, &calls
}

// newCopilotFleetHarness starts a fake runtime that answers a send and a fleet
// request, with Fleet set to fleet.
func newCopilotFleetHarness(t *testing.T, fleet string, fleetAnswer string) copilotRuntimeHarness {
	t.Helper()
	h := newCopilotRuntimeHarness(t, map[string]string{
		"session.send":        `{"messageId":"message-1"}`,
		"session.fleet.start": fleetAnswer,
	}, nil)
	h.agent.options[copilotOptionFleet] = fleet
	return h
}

// While Fleet is on, each new turn goes through Copilot's fleet request, which
// tells the model to dispatch subagents in parallel. While it is off, a turn
// goes through the plain send.
func TestFleetSendsEachNewTurnAsAFleetRequest(t *testing.T) {
	t.Parallel()
	attachment := []*leapmuxv1.Attachment{{Filename: "notes.txt", MimeType: "text/plain", Data: []byte("notes")}}
	for _, test := range []struct {
		fleet  string
		method string
	}{
		{"true", "session.fleet.start"},
		{"false", "session.send"},
		{"", "session.send"},
	} {
		t.Run(fmt.Sprintf("fleet %q", test.fleet), func(t *testing.T) {
			t.Parallel()
			h := newCopilotFleetHarness(t, test.fleet, `{"started":true}`)
			require.NoError(t, agenttest.SendInput(h.agent, "Split the work.", attachment))
			assert.Equal(t, []string{test.method}, h.methods())
			params := h.lastParams(t)
			assert.Equal(t, "Split the work.", params["prompt"])
			assert.Equal(t, []any{map[string]any{
				"type": "blob", "displayName": "notes.txt", "mimeType": "text/plain", "data": "bm90ZXM=",
			}}, params["attachments"])
			active, published := h.sink.LastTurnActive()
			assert.True(t, published && active, "the turn runs")
		})
	}
}

// A fleet request that Copilot refuses or does not start ends the turn that the
// send began, so the queue keeps the message.
func TestFleetRequestFailures(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		name       string
		answer     string
		wantErr    error
		wantText   string
		wantActive bool
	}{
		{name: "not started", answer: `{"started":false}`, wantText: "did not start the fleet request"},
		{name: "refused", answer: `{"error":{"code":-32602,"message":"fleet refused"}}`, wantText: "fleet refused"},
		{name: "an answer without the outcome", answer: `{}`, wantErr: agent.ErrDeliveryUncertain, wantActive: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			h := newCopilotFleetHarness(t, "true", test.answer)
			err := agenttest.SendInput(h.agent, "Split the work.", nil)
			require.Error(t, err)
			if test.wantErr != nil {
				require.ErrorIs(t, err, test.wantErr)
			}
			assert.Contains(t, err.Error(), test.wantText)
			active, published := h.sink.LastTurnActive()
			require.True(t, published)
			assert.Equal(t, test.wantActive, active)
		})
	}
}

// A fleet request whose write transfers no bytes definitely did not start, so
// the turn returns to inactive just as it does after a JSON-RPC refusal.
func TestFleetPreWriteFailureRejectsTheTurn(t *testing.T) {
	t.Parallel()
	h := newCopilotFleetHarness(t, "true", `{"started":true}`)
	h.agent.SetStdinForTest(agenttest.FailingStdin{})
	err := agenttest.SendInput(h.agent, "Split the work.", nil)
	require.Error(t, err)
	require.NotErrorIs(t, err, agent.ErrDeliveryUncertain)
	assert.False(t, h.agent.PublishTurnActive().Active)
	active, published := h.sink.LastTurnActive()
	require.True(t, published)
	assert.False(t, active)
}

// A steer joins the running turn, so it uses the plain send while Fleet is on.
func TestFleetSteerUsesThePlainSend(t *testing.T) {
	t.Parallel()
	h := newCopilotFleetHarness(t, "true", `{"started":true}`)
	h.agent.active = true
	require.NoError(t, agenttest.SteerInput(h.agent, testCopilotSteerRequest("Also check the docs.")))
	assert.Equal(t, []string{"session.send"}, h.methods())
	assert.Equal(t, "immediate", h.lastParams(t)["mode"])
}

func TestSteerEchoAtUserMessage(t *testing.T) {
	for _, early := range []bool{false, true} {
		t.Run(fmt.Sprint(early), func(t *testing.T) {
			a, sink, _ := newCopilotSteeringAgent(t, copilotSteerScript{earlyEcho: early})
			require.NoError(t, agenttest.SteerInput(a, testCopilotSteerRequest("change direction")))
			if !early {
				assert.Empty(t, sink.SteerResolutions())
			}
			a.HandleOutput(copilotSteerEcho(t, "", "change direction"))
			assert.Equal(t, []agent.SteerResolution{testCopilotSteerResolution(agent.SteerOutcomeEchoed)}, sink.SteerResolutions())
			assert.Empty(t, sink.Messages(), "the queue owns the user transcript row")
		})
	}
}

func TestInterruptWithdrawsAPendingSteerAndReportsTheDrop(t *testing.T) {
	a, sink, calls := newCopilotSteeringAgent(t, copilotSteerScript{removed: true})
	require.NoError(t, agenttest.SteerInput(a, testCopilotSteerRequest("change direction")))
	require.NoError(t, a.Interrupt(agent.StopContext{}))
	require.Len(t, *calls, 3)
	assert.Equal(t, "session.queue.withdrawMessage", (*calls)[1].Method)
	assert.JSONEq(t, `{"sessionId":"session-1","messageId":"native-steer","expectedPrompt":"change direction"}`, string((*calls)[1].Params))
	assert.Equal(t, "session.abort", (*calls)[2].Method)
	assert.Equal(t, []agent.SteerResolution{testCopilotSteerResolution(agent.SteerOutcomeDropped)}, sink.SteerResolutions())
}

func TestInterruptKeepsASteerThatTheRuntimeAlreadyClaimed(t *testing.T) {
	a, sink, calls := newCopilotSteeringAgent(t, copilotSteerScript{})
	require.NoError(t, agenttest.SteerInput(a, testCopilotSteerRequest("change direction")))
	require.NoError(t, a.Interrupt(agent.StopContext{}))
	require.Len(t, *calls, 3)
	assert.Empty(t, sink.SteerResolutions())
	a.HandleOutput(copilotSteerEcho(t, "", "change direction"))
	assert.Equal(t, []agent.SteerResolution{testCopilotSteerResolution(agent.SteerOutcomeEchoed)}, sink.SteerResolutions())
}

func TestSteerDeclaresRowAtEchoAndSurvival(t *testing.T) {
	t.Parallel()
	a := &Agent{}
	echo, ok := any(a).(agent.SteerEchoReporter)
	require.True(t, ok)
	assert.True(t, echo.SteerRowAtEcho())
	survivor, ok := any(a).(agent.SteerSurvivor)
	require.True(t, ok)
	assert.True(t, survivor.SteerSurvivesTurnEnd())
}

func TestSteerContextReplacementReportsUnechoedDrops(t *testing.T) {
	a, sink, _ := newCopilotSteeringAgent(t, copilotSteerScript{})
	require.NoError(t, agenttest.SteerInput(a, testCopilotSteerRequest("change direction")))
	a.sessionMu.Lock()
	a.forgetNativeSessionState("replacement")
	a.sessionMu.Unlock()
	assert.Equal(t, []agent.SteerResolution{testCopilotSteerResolution(agent.SteerOutcomeDropped)}, sink.SteerResolutions())
	assert.Empty(t, a.pendingNativeSteerWithdrawals())
}

func TestSteerIgnoresAMalformedOrChildEcho(t *testing.T) {
	a, sink, _ := newCopilotSteeringAgent(t, copilotSteerScript{})
	require.NoError(t, agenttest.SteerInput(a, testCopilotSteerRequest("")))
	for _, data := range []map[string]any{
		{}, {"content": nil}, {"content": 7},
		{"content": "", "messageId": "foreign", "interactionId": "steer-interaction"},
		{"content": "", "messageId": "native-steer"},
	} {
		a.HandleOutput(nativeCopilotEvent(t, "", "user.message", data))
	}
	a.HandleOutput(copilotSteerEcho(t, "child", ""))
	assert.Empty(t, sink.SteerResolutions())
	a.HandleOutput(copilotSteerEcho(t, "", ""))
	assert.Equal(t, []agent.SteerResolution{testCopilotSteerResolution(agent.SteerOutcomeEchoed)}, sink.SteerResolutions())
}

func TestSteerFailedRequestForgetsItsEcho(t *testing.T) {
	for _, script := range []copilotSteerScript{{sendError: true}, {sendResult: json.RawMessage(`{}`), earlyEcho: true}} {
		a, sink, _ := newCopilotSteeringAgent(t, script)
		require.Error(t, agenttest.SteerInput(a, testCopilotSteerRequest("change direction")))
		a.HandleOutput(copilotSteerEcho(t, "", "change direction"))
		assert.Empty(t, sink.SteerResolutions())
		assert.Empty(t, a.pendingNativeSteerWithdrawals())
		assert.Empty(t, a.deferredSteerEvents)
	}
}

func TestInterruptAbortsEvenWhenSteerWithdrawalFails(t *testing.T) {
	for _, script := range []copilotSteerScript{{withdrawError: true}, {withdrawResult: json.RawMessage(`{}`)}} {
		a, sink, calls := newCopilotSteeringAgent(t, script)
		require.NoError(t, agenttest.SteerInput(a, testCopilotSteerRequest("change direction")))
		require.NoError(t, a.Interrupt(agent.StopContext{}))
		assert.Equal(t, "session.abort", (*calls)[len(*calls)-1].Method)
		assert.Empty(t, sink.SteerResolutions())
		a.HandleOutput(copilotSteerEcho(t, "", "change direction"))
		assert.Equal(t, []agent.SteerResolution{testCopilotSteerResolution(agent.SteerOutcomeEchoed)}, sink.SteerResolutions())
	}
}

func TestInterruptDoesNotDropASteerThatEchoedDuringWithdrawal(t *testing.T) {
	a, sink, _ := newCopilotSteeringAgent(t, copilotSteerScript{removed: true, echoOnWithdraw: true})
	require.NoError(t, agenttest.SteerInput(a, testCopilotSteerRequest("change direction")))
	require.NoError(t, a.Interrupt(agent.StopContext{}))
	assert.Equal(t, []agent.SteerResolution{testCopilotSteerResolution(agent.SteerOutcomeEchoed)}, sink.SteerResolutions())
}

func TestCopilotForkRefusesAnUnusableSession(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, reply, want string
	}{
		{"missing ID", `{}`, "invalid session ID"},
		{"invalid ID type", `{"sessionId":42}`, "invalid session ID"},
		{"source ID", `{"sessionId":"original"}`, "invalid session ID"},
		{"refused", `{"error":{"code":-32001,"message":"session busy"}}`, "session busy"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			h := newCopilotRuntimeHarness(t, map[string]string{"sessions.fork": tc.reply}, nil)
			id, err := h.agent.openingSessionID(agent.Options{Session: agent.ForkSession("original", "/repo")})
			require.ErrorContains(t, err, tc.want)
			assert.Empty(t, id)
			assert.Equal(t, []string{"sessions.fork"}, h.methods())
			assert.Equal(t, map[string]any{"sessionId": "original"}, h.lastParams(t))
		})
	}
}
