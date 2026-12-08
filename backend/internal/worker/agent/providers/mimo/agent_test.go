package mimo

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"sync"
	"testing"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/optionmap"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Every prompt states the agent, the model and the variant, because MiMo keeps
// no current selection for a session.
func TestSendInputStatesTheSettings(t *testing.T) {
	t.Parallel()
	a, server := newTestAgent(t, nil)
	a.effort = "high"

	require.NoError(t, agenttest.SendInput(a, "hello", nil))
	requests := server.requestsTo("POST /session/ses_test/prompt_async")
	require.Len(t, requests, 1)
	assert.JSONEq(t, `{"parts":[{"type":"text","text":"hello"}],"agent":"build","model":{"providerID":"mock","modelID":"alpha"},"variant":"high"}`,
		string(requests[0].Body))

	a.effort = agent.EffortAuto
	require.NoError(t, agenttest.SendInput(a, "auto", nil))
	requests = server.requestsTo("POST /session/ses_test/prompt_async")
	require.Len(t, requests, 2)
	assert.JSONEq(t, `{"parts":[{"type":"text","text":"auto"}],"agent":"build","model":{"providerID":"mock","modelID":"alpha"},"variant":"default"}`,
		string(requests[1].Body), "Auto states the default variant, so MiMo applies no agent variant of its configuration")

	a.effort = ""
	require.NoError(t, agenttest.SendInput(a, "configured", nil))
	requests = server.requestsTo("POST /session/ses_test/prompt_async")
	require.Len(t, requests, 3)
	assert.JSONEq(t, `{"parts":[{"type":"text","text":"configured"}],"agent":"build","model":{"providerID":"mock","modelID":"alpha"}}`,
		string(requests[2].Body), "no effort sends no variant, so MiMo's configuration decides")

	a.model, a.effort, a.mode = "mock/beta", agent.EffortAuto, contracts.MiMoModePlan
	require.NoError(t, agenttest.SendInput(a, "again", nil))
	requests = server.requestsTo("POST /session/ses_test/prompt_async")
	require.Len(t, requests, 4)
	assert.JSONEq(t, `{"parts":[{"type":"text","text":"again"}],"agent":"plan","model":{"providerID":"mock","modelID":"beta"}}`,
		string(requests[3].Body), "a model with no variant sends no variant")
}

func TestAudioInputRequiresTheExactRequestModelBeforeAnyHTTPWrite(t *testing.T) {
	t.Parallel()
	for _, steer := range []bool{false, true} {
		t.Run(fmt.Sprintf("steer=%t", steer), func(t *testing.T) {
			t.Parallel()
			a, server := newTestAgent(t, nil)
			a.turnActive = steer
			attachments := []*leapmuxv1.Attachment{{Filename: "voice.wav", MimeType: "audio/wav", Data: []byte{0, 255}}}
			deliver := func() error {
				if steer {
					return agenttest.SteerInput(a, agent.SteerRequest{Content: "Listen to the recording.", Attachments: attachments})
				}
				return agenttest.SendInputForSession(a, testSessionID, "Listen to the recording.", attachments)
			}
			for _, model := range []string{"mock/alpha", "unknown/model", ""} {
				a.model = model
				assert.ErrorContains(t, deliver(), "does not accept audio attachments")
				assert.Empty(t, server.allRequests())
				assert.Empty(t, a.inputSends)
				assert.False(t, a.manualFollowupSending)
			}
			a.model = "mock/alpha"
			model := agent.FindAvailableModel(a.catalog.models, a.model)
			require.NotNil(t, model)
			model.SupportsAudioInput = true
			require.NoError(t, deliver())
			requests := server.requestsTo("POST /session/ses_test/prompt_async")
			require.Len(t, requests, 1)
			assert.JSONEq(t, `{"parts":[{"type":"text","text":"Listen to the recording."},{"type":"file","mime":"audio/wav","url":"data:audio/wav;base64,AP8=","filename":"voice.wav"}],"agent":"build","model":{"providerID":"mock","modelID":"alpha"}}`, string(requests[0].Body))
		})
	}
}

func TestAudioInputKeepsItsValidatedModelDuringAConcurrentSettingsChange(t *testing.T) {
	t.Parallel()
	a, server := newTestAgent(t, nil)
	model := agent.FindAvailableModel(a.catalog.models, a.model)
	require.NotNil(t, model)
	model.SupportsAudioInput = true
	arrived, release := make(chan struct{}), make(chan struct{})
	releaseInput := sync.OnceFunc(func() { close(release) })
	defer releaseInput()
	var observe sync.Once
	server.handle("POST /session/ses_test/prompt_async", func(w http.ResponseWriter, _ *http.Request, _ []byte) {
		observe.Do(func() { close(arrived) })
		<-release
		w.WriteHeader(http.StatusNoContent)
	})
	attachments := []*leapmuxv1.Attachment{{Filename: "voice.wav", MimeType: "audio/wav", Data: []byte{0, 255}}}
	result := make(chan error, 1)
	go func() { result <- agenttest.SendInput(a, "Listen to the recording.", attachments) }()
	ctx, cancel := context.WithCancel(testutil.WallClockContext(t))
	defer cancel()
	select {
	case <-arrived:
	case err := <-result:
		require.NoError(t, err, "the supported recording must reach the native route")
		t.Fatal("the audio send ended before the native route observed it")
	case <-ctx.Done():
		t.Fatal("the native route did not receive the audio request")
	}
	a.UpdateSettings(optionmap.Map{agent.OptionIDModel: "mock/beta"})
	releaseInput()
	select {
	case err := <-result:
		require.NoError(t, err)
	case <-ctx.Done():
		t.Fatal("the accepted audio request did not return")
	}
	assert.ErrorContains(t, agenttest.SendInput(a, "Listen again.", attachments), "does not accept audio attachments")
	requests := server.requestsTo("POST /session/ses_test/prompt_async")
	require.Len(t, requests, 1)
	assert.Equal(t, map[string]any{"providerID": "mock", "modelID": "alpha"}, decodeBody(t, requests[0])["model"])
}

func TestSendInputWithoutAModelLetsTheServerPick(t *testing.T) {
	t.Parallel()
	a, server := newTestAgent(t, nil)
	a.model = ""

	require.NoError(t, agenttest.SendInput(a, "hello", nil))
	assert.JSONEq(t, `{"parts":[{"type":"text","text":"hello"}],"agent":"build"}`,
		string(server.requestsTo("POST /session/ses_test/prompt_async")[0].Body))
}

func TestSendInputRefusesWhileATurnRuns(t *testing.T) {
	t.Parallel()
	a, sink, server := newSinkTestAgent(t)
	feed(a, statusEvent(t, contracts.MiMoStatusTypeBusy))

	err := agenttest.SendInput(a, "wait for it", nil)
	agenttest.AssertBusyRefusalRepublishesTheTurn(t, sink, a, err)
	assert.Empty(t, server.requestsTo("POST /session/ses_test/prompt_async"), "the queue holds the message for the next turn")
}

func TestSteerInput(t *testing.T) {
	t.Parallel()
	a, server := newTestAgent(t, nil)
	assert.True(t, a.SupportsSteering())

	assert.ErrorIs(t, agenttest.SteerInput(a, agent.SteerRequest{Content: "nothing runs"}), agent.ErrNoActiveTurn)
	assert.Empty(t, server.requestsTo("POST /session/ses_test/prompt_async"))

	feed(a, statusEvent(t, contracts.MiMoStatusTypeBusy))
	require.NoError(t, agenttest.SteerInput(a, agent.SteerRequest{Content: "also check the tests"}))
	requests := server.requestsTo("POST /session/ses_test/prompt_async")
	require.Len(t, requests, 1, "a prompt that reaches a running loop joins it")
	assert.Equal(t, "also check the tests", decodeBody(t, requests[0])["parts"].([]any)[0].(map[string]any)["text"])
}

func TestSendInputForSession(t *testing.T) {
	t.Parallel()
	a, server := newTestAgent(t, nil)

	agenttest.AssertRejectsMissingAndReplacedSessions(t, a)
	assert.Empty(t, server.requestsTo("POST /session/ses_test/prompt_async"))

	require.NoError(t, agenttest.SendInputForSession(a, testSessionID, "for this session", nil))
	assert.Len(t, server.requestsTo("POST /session/ses_test/prompt_async"), 1)
}

func TestSendInputRefusesAnAttachmentItCannotSend(t *testing.T) {
	t.Parallel()
	a, server := newTestAgent(t, nil)

	err := agenttest.SendInput(a, "run this", []*leapmuxv1.Attachment{{Filename: "tool.bin", MimeType: "application/octet-stream", Data: []byte{0xff, 0x00}}})
	assert.ErrorContains(t, err, "tool.bin")
	assert.Empty(t, server.allRequests())
}

func TestSendInputOnAStoppedAgent(t *testing.T) {
	t.Parallel()
	a, server := newTestAgent(t, nil)
	a.SetStoppedForTest(true)

	assert.ErrorContains(t, agenttest.SendInput(a, "hello", nil), "stopped")
	assert.ErrorContains(t, a.SendRawInput(agent.RawInput{Data: []byte(`{}`)}), "stopped")
	assert.Empty(t, server.allRequests())
}

func TestSendInputWithoutASession(t *testing.T) {
	t.Parallel()
	a, server := newTestAgent(t, nil)
	a.sessionID = ""

	assert.ErrorContains(t, agenttest.SendInput(a, "hello", nil), "no MiMo session")
	assert.Empty(t, server.allRequests())
}

func TestSendInputReportsARefusal(t *testing.T) {
	t.Parallel()
	a, server := newTestAgent(t, nil)
	server.respond("POST /session/ses_test/prompt_async", http.StatusBadRequest, `{"name":"BadRequest"}`)

	err := agenttest.SendInput(a, "hello", nil)
	require.Error(t, err)
	assert.NotErrorIs(t, err, agent.ErrDeliveryUncertain, "a status reply is the server's own answer")
	assert.True(t, providerkit.IsHTTPStatus(err, http.StatusBadRequest))
}

// MiMo limits its prompt route to 20 requests a minute for the whole server,
// and it answers the 21st with 429. The refusal states the limit, so the user
// knows why the message failed and when to send it again. It is no busy
// refusal: no turn end would deliver the message, and an idle agent would
// dispatch it again at once, into the same limit.
func TestSendInputStatesMiMosRateLimit(t *testing.T) {
	t.Parallel()
	a, server := newTestAgent(t, nil)
	server.handle("POST /session/ses_test/prompt_async", func(w http.ResponseWriter, _ *http.Request, _ []byte) {
		w.Header().Set("Retry-After", "37")
		writeJSON(w, http.StatusTooManyRequests, `{"error":"Too many requests"}`)
	})

	err := agenttest.SendInput(a, "hello", nil)
	require.ErrorIs(t, err, errPromptRateLimited)
	assert.ErrorContains(t, err, "20 messages a minute")
	assert.NotErrorIs(t, err, agent.ErrDeliveryUncertain, "a status reply is the server's own answer")
	assert.NotErrorIs(t, err, agent.ErrAgentBusy)
	assert.True(t, providerkit.IsHTTPStatus(err, http.StatusTooManyRequests), "the cause stays in the chain")

	steerAgent, steerServer := newTestAgent(t, nil)
	steerServer.respond("POST /session/ses_test/prompt_async", http.StatusTooManyRequests, `{"error":"Too many requests"}`)
	feed(steerAgent, statusEvent(t, contracts.MiMoStatusTypeBusy))
	assert.ErrorIs(t, agenttest.SteerInput(steerAgent, agent.SteerRequest{Content: "also this"}), errPromptRateLimited, "a steer uses the same route")
}

// A connection that closes after the server read the request leaves the
// delivery unknown, and the queue must not send the text again as if it never
// arrived.
func TestSendInputReportsAnUncertainDelivery(t *testing.T) {
	t.Parallel()
	a, server := newTestAgent(t, nil)
	server.handle("POST /session/ses_test/prompt_async", func(w http.ResponseWriter, _ *http.Request, _ []byte) {
		// The handler runs on the server's goroutine, where a failed require
		// cannot stop the test; a failed hijack answers with a status instead,
		// which the assertion below then reports.
		hijacker, ok := w.(http.Hijacker)
		if !ok {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		conn, _, err := hijacker.Hijack()
		if err != nil {
			return
		}
		_ = conn.Close()
	})

	assert.ErrorIs(t, agenttest.SendInput(a, "hello", nil), agent.ErrDeliveryUncertain)
}

func TestClassifyDeliveryError(t *testing.T) {
	t.Parallel()

	status := &providerkit.HTTPStatusError{Method: "POST", Path: "/x", StatusCode: 500, Status: "500 Internal Server Error"}
	assert.NotErrorIs(t, classifyDeliveryError("prompt", status), agent.ErrDeliveryUncertain)
	assert.NotErrorIs(t, classifyDeliveryError("prompt", status), errPromptRateLimited, "only a 429 states the limit")

	limited := &providerkit.HTTPStatusError{Method: "POST", Path: "/x", StatusCode: http.StatusTooManyRequests, Status: "429 Too Many Requests"}
	assert.ErrorIs(t, classifyDeliveryError("subagent message", limited), errPromptRateLimited)
	assert.NotErrorIs(t, classifyDeliveryError("subagent message", limited), agent.ErrDeliveryUncertain)

	dial := &net.OpError{Op: "dial", Net: "tcp", Err: errors.New("connection refused")}
	assert.NotErrorIs(t, classifyDeliveryError("prompt", dial), agent.ErrDeliveryUncertain, "a refused dial never sent the request")

	read := &net.OpError{Op: "read", Net: "tcp", Err: errors.New("connection reset")}
	err := classifyDeliveryError("prompt", read)
	assert.ErrorIs(t, err, agent.ErrDeliveryUncertain)
	assert.ErrorIs(t, err, read, "the cause stays in the chain")
}

// Prompt delivery cannot prove that a later unidentifiable failure repeats an old failure.
// Both rejected and accepted input preserve the next native observation.
func TestSendInputClearsTheRepeatGuardOnDelivery(t *testing.T) {
	t.Parallel()
	a, sink, server := newSinkTestAgent(t)
	failure := sessionErrorEvent(t, "APIError", "The native failure after prompt delivery.")
	feed(a, statusEvent(t, contracts.MiMoStatusTypeBusy), failure,
		failedMessageEvent(t, "msg_delivery_failure", mainActorID, "APIError", "The native failure after prompt delivery."),
		statusEvent(t, contracts.MiMoStatusTypeIdle))
	server.respond("POST /session/ses_test/prompt_async", http.StatusBadRequest, `{}`)

	require.Error(t, agenttest.SendInput(a, "hello", nil))
	feed(a, failure)
	require.Equal(t, 1, sink.NotificationCount())
	assert.Equal(t, string(failure), string(sink.LastNotification().Content))

	server.handle("POST /session/ses_test/prompt_async", func(w http.ResponseWriter, _ *http.Request, _ []byte) {
		w.WriteHeader(http.StatusNoContent)
	})
	require.NoError(t, agenttest.SendInput(a, "hello", nil))
	feed(a, failure)
	assert.Equal(t, 2, sink.NotificationCount())
	assert.Equal(t, string(failure), string(sink.LastNotification().Content))
	rows := sink.Messages()
	require.Len(t, rows, 1)
	assert.True(t, rows[0].TurnEnd)
	assert.Equal(t, string(failure), string(rows[0].Content))
}

// The worker's own calls run on goroutines other than the stream's. Each call
// and each handler takes a.Mu for its own steps, so the race detector reports
// a field that one of them reads or writes without the lock. The turns that the
// stream reports stay whole whatever the calls do between their events.
func TestConcurrentCallsAndEvents(t *testing.T) {
	t.Parallel()
	a, sink, _ := newControlTestAgent(t)
	const rounds = 40
	input := map[string]any{"command": "ls"}
	events := [][]byte{messageEvent(t, "msg_1", roleAssistant, mainActorID, false)}
	for i := range rounds {
		callID := fmt.Sprintf("call-%d", i)
		events = append(events,
			statusEvent(t, contracts.MiMoStatusTypeBusy),
			toolPartEvent(t, "prt_"+callID, "msg_1", contracts.MiMoToolBash, callID, toolState{Status: contracts.MiMoToolStatusRunning, Input: input}),
			toolPartEvent(t, "prt_"+callID, "msg_1", contracts.MiMoToolBash, callID, toolState{Status: contracts.MiMoToolStatusCompleted,
				Input: input, Output: "ok"}),
			statusEvent(t, contracts.MiMoStatusTypeIdle),
		)
	}
	efforts := []string{"high", "low"}

	var wg sync.WaitGroup
	wg.Go(func() { feed(a, events...) })
	wg.Go(func() {
		for range rounds {
			_ = agenttest.SendInput(a, "hello", nil)
			_ = agenttest.SteerInput(a, agent.SteerRequest{Content: "also this"})
		}
	})
	wg.Go(func() {
		for i := range rounds {
			a.UpdateSettings(optionmap.Map{agent.OptionIDEffort: efforts[i%len(efforts)]})
			_ = a.OptionGroups()
		}
	})
	wg.Go(func() {
		for range rounds {
			_ = a.SupportedGoalActions()
			_ = a.PublishTurnActive()
			_ = a.usageSnapshot()
		}
	})
	wg.Wait()

	turnEnds, closers := 0, 0
	for _, message := range sink.Messages() {
		if message.TurnEnd {
			turnEnds++
		}
		if message.Closing {
			closers++
		}
	}
	assert.Equal(t, rounds, turnEnds, "each busy and idle pair is one turn")
	assert.Equal(t, rounds, closers, "each call closes once")
	assert.False(t, a.turnActive)
	assert.Contains(t, efforts, a.effort, "the last settings update stays whole")
}

func TestSendRawInputRefusesAnUnknownRequest(t *testing.T) {
	t.Parallel()
	a, server := newTestAgent(t, nil)
	assert.ErrorContains(t, a.SendRawInput(agent.RawInput{Data: allowEnvelope("mimo-permission:per_9")}), "no pending request")
	assert.Empty(t, server.allRequests())
}
