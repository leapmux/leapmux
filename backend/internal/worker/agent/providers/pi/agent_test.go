package pi

import (
	"bufio"
	"cmp"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/quartz"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/optionids"
	"github.com/leapmux/leapmux/internal/util/optionmap"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
	"github.com/leapmux/leapmux/internal/worker/uploads"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// piRecordedRequest is one JSONL command written to Pi's stdin.
type piRecordedRequest struct {
	ID      string
	Type    string
	Payload map[string]any
}

// piRequestTypes lists the `type` of each recorded stdin line, in order.
func piRequestTypes(requests []piRecordedRequest) []string {
	types := make([]string, 0, len(requests))
	for _, request := range requests {
		types = append(types, request.Type)
	}
	return types
}

// piTestRig wires an Agent to an in-memory pipe pair and a fake peer that
// echoes responses for the requests it sees. The peer also records every
// request so tests can assert wire format.
type piTestRig struct {
	agent         *Agent
	requests      func() []piRecordedRequest
	cleanup       func()
	cancel        context.CancelFunc
	readPipe      *os.File
	writePipe     *os.File
	respondMu     sync.Mutex
	responder     func(req piRecordedRequest) (data json.RawMessage, success bool, errMsg string)
	holdMethod    string
	holdReply     <-chan struct{}
	stdoutPipe    *os.File
	recordingDone chan struct{}
	// events returns the event lines that the peer writes before its response to a request,
	// as Pi writes thinking_level_changed before it answers the command that moved the level.
	events func(req piRecordedRequest) []string
	// emit writes one line that answers no request, as Pi announces a change that an
	// extension made.
	emit func(line string)
}

// newPiTestRig sets up an Agent suitable for unit tests. The agent's stdin is
// captured by a goroutine that decodes JSONL commands and either lets the
// supplied responder craft a response, or replies with an option success.
func newPiTestRig(t *testing.T, sink agent.ProviderServices) *piTestRig {
	t.Helper()
	return newPiTestRigWithClock(t, sink, nil)
}

func newPiTestRigWithClock(t *testing.T, sink agent.ProviderServices, clock quartz.Clock) *piTestRig {
	t.Helper()

	ctx, cancel := context.WithCancel(context.Background())
	stdinReader, stdinWriter, err := os.Pipe()
	require.NoError(t, err)
	stdoutReader, stdoutWriter, err := os.Pipe()
	require.NoError(t, err)

	a := &Agent{
		Process: providerkit.NewProcessFrom(providerkit.ProcessConfig{
			AgentID:      "test-agent",
			ProviderName: "pi",
			Stdin:        stdinWriter,
			Ctx:          ctx,
			Cancel:       cancel,
			ProcessDone:  make(chan struct{}),
			StderrDone:   make(chan struct{}),
			APITimeout:   2 * time.Second,
			Clock:        clock,
		}),
		sink:        sink,
		provider:    DefaultProvider,
		model:       DefaultModel,
		sessionFile: "/tmp/pi-test.jsonl",
	}
	a.SkipStderr()

	rig := &piTestRig{
		agent:         a,
		cancel:        cancel,
		readPipe:      stdinReader,
		writePipe:     stdinWriter,
		stdoutPipe:    stdoutWriter,
		recordingDone: make(chan struct{}),
	}

	var (
		mu       sync.Mutex
		captured []piRecordedRequest
		stdoutMu sync.Mutex
	)

	go func() {
		defer close(rig.recordingDone)
		scanner := bufio.NewScanner(stdinReader)
		scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
		for scanner.Scan() {
			var raw map[string]any
			if err := json.Unmarshal(scanner.Bytes(), &raw); err != nil {
				continue
			}
			id, _ := raw["id"].(string)
			method, _ := raw["type"].(string)
			rec := piRecordedRequest{ID: id, Type: method, Payload: raw}
			mu.Lock()
			captured = append(captured, rec)
			mu.Unlock()

			rig.respondMu.Lock()
			responder := rig.responder
			events := rig.events
			hold := rig.holdMethod == method && rig.holdReply != nil
			release := rig.holdReply
			rig.respondMu.Unlock()

			data := json.RawMessage(`null`)
			success := true
			errMsg := ""
			if responder != nil {
				data, success, errMsg = responder(rec)
			}
			var eventLines []string
			if events != nil {
				eventLines = events(rec)
			}

			resp := map[string]any{
				"type":    "response",
				"id":      id,
				"command": method,
				"success": success,
			}
			if data != nil {
				resp["data"] = data
			}
			if errMsg != "" {
				resp["error"] = errMsg
			}
			respBytes, _ := json.Marshal(resp)
			respBytes = append(respBytes, '\n')
			writeResponse := func() error {
				stdoutMu.Lock()
				defer stdoutMu.Unlock()
				for _, line := range eventLines {
					if _, err := stdoutWriter.Write([]byte(line + "\n")); err != nil {
						return err
					}
				}
				_, err := stdoutWriter.Write(respBytes)
				return err
			}
			if hold {
				go func() {
					select {
					case <-release:
						_ = writeResponse()
					case <-ctx.Done():
					}
				}()
				continue
			}
			if err := writeResponse(); err != nil {
				return
			}
		}
	}()

	// Drive the agent's read loop from the fake stdout. We do not call
	// Process.ReadOutput here because it ends with cmd.Wait(), which
	// nil-derefs when no exec.Cmd is attached (rig has no real subprocess).
	go func() {
		scanner := bufio.NewScanner(stdoutReader)
		scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
		for scanner.Scan() {
			line := providerkit.ParseLine(append([]byte(nil), scanner.Bytes()...))
			if a.handlePiResponse(line) {
				continue
			}
			a.handleOutput(line)
		}
	}()

	rig.emit = func(line string) {
		stdoutMu.Lock()
		defer stdoutMu.Unlock()
		_, _ = stdoutWriter.Write([]byte(line + "\n"))
	}

	rig.requests = func() []piRecordedRequest {
		mu.Lock()
		defer mu.Unlock()
		out := make([]piRecordedRequest, len(captured))
		copy(out, captured)
		return out
	}

	rig.cleanup = func() {
		cancel()
		// Close the write ends first. On Windows, os.Pipe is backed by a
		// synchronous anonymous pipe whose pending ReadFile cannot be
		// canceled by closing the read handle — File.Close would block in
		// runtime_Semacquire waiting for the read to drain. Closing the
		// write end first makes the read return EOF, the scanner loop
		// exit, and the subsequent read-end close complete promptly.
		_ = stdinWriter.Close()
		_ = stdoutWriter.Close()
		_ = stdinReader.Close()
		_ = stdoutReader.Close()
	}
	t.Cleanup(rig.cleanup)
	return rig
}

func (r *piTestRig) setResponder(fn func(req piRecordedRequest) (json.RawMessage, bool, string)) {
	r.respondMu.Lock()
	defer r.respondMu.Unlock()
	r.responder = fn
}

// holdResponse leaves one command reply pending while later commands still reach the fake peer.
func (r *piTestRig) holdResponse(method string, release <-chan struct{}) {
	r.respondMu.Lock()
	defer r.respondMu.Unlock()
	r.holdMethod, r.holdReply = method, release
}

func TestPi_SendPiCommand_RoundTripsResponse(t *testing.T) {
	t.Parallel()

	rig := newPiTestRig(t, agenttest.Nop())
	rig.setResponder(func(req piRecordedRequest) (json.RawMessage, bool, string) {
		assert.Equal(t, "ping", req.Type)
		return json.RawMessage(`{"hello":"world"}`), true, ""
	})

	data, err := rig.agent.sendPiCommand("ping", map[string]any{"x": 1}, time.Second)
	require.NoError(t, err)
	assert.JSONEq(t, `{"hello":"world"}`, string(data))

	reqs := rig.requests()
	require.Len(t, reqs, 1)
	assert.Equal(t, "ping", reqs[0].Type)
	assert.NotEmpty(t, reqs[0].ID, "command must mint a non-empty id")
	assert.Equal(t, float64(1), reqs[0].Payload["x"])
}

func TestPi_SendPiCommand_FailureReturnsError(t *testing.T) {
	t.Parallel()

	rig := newPiTestRig(t, agenttest.Nop())
	rig.setResponder(func(req piRecordedRequest) (json.RawMessage, bool, string) {
		return nil, false, "model not found"
	})

	_, err := rig.agent.sendPiCommand("set_model", map[string]any{
		"provider": "openai-codex",
		"modelId":  "ghost",
	}, time.Second)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "model not found")
}

func TestPi_SendPiCommand_TimeoutReturnsError(t *testing.T) {
	t.Parallel()

	rig := newPiTestRig(t, agenttest.Nop())
	rig.setResponder(func(req piRecordedRequest) (json.RawMessage, bool, string) {
		// Hold the response forever to force a timeout.
		select {}
	})

	_, err := rig.agent.sendPiCommand(CommandGetState, nil, 50*time.Millisecond)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "timeout")
}

func TestPi_SendPiCommand_AssignsUniqueStringIDs(t *testing.T) {
	t.Parallel()

	rig := newPiTestRig(t, agenttest.Nop())
	rig.setResponder(func(req piRecordedRequest) (json.RawMessage, bool, string) {
		return json.RawMessage(`{}`), true, ""
	})

	for range 5 {
		_, err := rig.agent.sendPiCommand("noop", nil, time.Second)
		require.NoError(t, err)
	}

	seen := map[string]bool{}
	for _, r := range rig.requests() {
		assert.NotEmpty(t, r.ID, "every command must mint a non-empty id")
		assert.False(t, seen[r.ID], "ids must be unique: %s", r.ID)
		seen[r.ID] = true
	}
}

func TestPi_HandlePiResponse_RoutesByStringID(t *testing.T) {
	t.Parallel()

	a := &Agent{
		Process: providerkit.NewProcessFrom(providerkit.ProcessConfig{AgentID: "test-agent"}),
	}
	ch, release, registerErr := a.Register("leapmux-1")
	require.NoError(t, registerErr)
	defer release()

	consumed := a.handlePiResponse(providerkit.ParseLine([]byte(
		`{"type":"response","id":"leapmux-1","command":"prompt","success":true}`,
	)))
	require.True(t, consumed, "response with pending id should be consumed")

	select {
	case raw := <-ch:
		assert.Contains(t, string(raw), `"id":"leapmux-1"`)
	case <-time.After(time.Second):
		t.Fatal("response was not delivered to pending channel")
	}
}

func TestPi_HandlePiResponse_IgnoresUnknownIDs(t *testing.T) {
	t.Parallel()

	a := &Agent{Process: providerkit.NewProcessFrom(providerkit.ProcessConfig{AgentID: "test-agent"})}
	consumed := a.handlePiResponse(providerkit.ParseLine([]byte(
		`{"type":"response","id":"unknown","command":"prompt","success":true}`,
	)))
	assert.False(t, consumed, "unknown ids should not be consumed")
}

func TestPi_HandlePiResponse_IgnoresNonResponseLines(t *testing.T) {
	t.Parallel()

	a := &Agent{Process: providerkit.NewProcessFrom(providerkit.ProcessConfig{AgentID: "test-agent"})}
	consumed := a.handlePiResponse(providerkit.ParseLine([]byte(`{"type":"agent_start"}`)))
	assert.False(t, consumed)
}

func TestPi_SendInput_FreshTurnSendsFollowUp(t *testing.T) {
	t.Parallel()

	rig := newPiTestRig(t, agenttest.Nop())
	gotPayload := make(chan map[string]any, 1)
	rig.setResponder(func(req piRecordedRequest) (json.RawMessage, bool, string) {
		if req.Type == "prompt" {
			gotPayload <- req.Payload
		}
		return nil, true, ""
	})

	require.NoError(t, agenttest.SendInput(rig.agent, "hello", nil))

	select {
	case payload := <-gotPayload:
		assert.Equal(t, "hello", payload["message"])
		assert.Equal(t, "followUp", payload["streamingBehavior"])
	case <-time.After(2 * time.Second):
		t.Fatal("prompt command never reached the fake peer")
	}
}

func TestPiPromptRefusalRepublishesTheTurn(t *testing.T) {
	t.Parallel()
	sink := &agenttest.Sink{}
	rig := newPiTestRig(t, agent.NewProviderServices(sink))
	rig.setResponder(func(req piRecordedRequest) (json.RawMessage, bool, string) {
		// Native preflight refusal from .tmp/verify-c29/pi/run2/frames.jsonl.
		return nil, false, "Agent is already processing. Specify streamingBehavior ('steer' or 'followUp') to queue the message."
	})
	require.NoError(t, agenttest.SendInput(rig.agent, "next prompt", nil))
	require.Eventually(t, func() bool {
		active, published := sink.LastTurnActive()
		return published && !active
	}, 30*time.Second, time.Millisecond)
	assert.Len(t, sink.LeapMuxNotifications(), 1)
}

func TestPiHandledPromptRepublishesTheTurn(t *testing.T) {
	t.Parallel()
	sink := &agenttest.Sink{}
	rig := newPiTestRig(t, agent.NewProviderServices(sink))
	rig.setResponder(func(req piRecordedRequest) (json.RawMessage, bool, string) {
		return json.RawMessage(`{"disposition":"handled"}`), true, ""
	})
	require.NoError(t, agenttest.SendInput(rig.agent, "handled prompt", nil))
	require.Eventually(t, func() bool {
		active, published := sink.LastTurnActive()
		return published && !active
	}, 30*time.Second, time.Millisecond)
	assert.Empty(t, sink.LeapMuxNotifications())
}

func TestPiManualCompactUsesNativeRPCCommand(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name         string
		input        string
		instructions string
	}{
		{name: "plain", input: "/compact"},
		{name: "custom instructions", input: "/compact Keep the test findings.", instructions: "Keep the test findings."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rig := newPiTestRig(t, agenttest.Nop())
			got := make(chan piRecordedRequest, 1)
			rig.setResponder(func(req piRecordedRequest) (json.RawMessage, bool, string) {
				got <- req
				return nil, true, ""
			})
			require.NoError(t, agenttest.SendInput(rig.agent, tc.input, nil))
			select {
			case request := <-got:
				assert.Equal(t, "compact", request.Type)
				if tc.instructions == "" {
					assert.NotContains(t, request.Payload, "customInstructions")
				} else {
					assert.Equal(t, tc.instructions, request.Payload["customInstructions"])
				}
			case <-time.After(2 * time.Second):
				t.Fatal("the compact command never reached the fake peer")
			}
		})
	}
}

func TestPiManualCompactRefusesAttachments(t *testing.T) {
	t.Parallel()
	rig := newPiTestRig(t, agenttest.Nop())
	attachment := &leapmuxv1.Attachment{Filename: "note.txt", MimeType: "text/plain", Data: []byte("note")}
	assert.ErrorContains(t, agenttest.SendInput(rig.agent, "/compact", []*leapmuxv1.Attachment{attachment}), "attachments")
	assert.Empty(t, rig.requests())
}

func TestPiManualCompactLeavesSimilarPromptsAndSteeringAlone(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		input string
		steer bool
	}{
		{name: "longer command", input: "/compaction"},
		{name: "leading space", input: " /compact"},
		{name: "steer text", input: "/compact", steer: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rig := newPiTestRig(t, agenttest.Nop())
			if tc.steer {
				rig.agent.Mu.Lock()
				rig.agent.currentTurnActive = true
				rig.agent.Mu.Unlock()
			}
			got := make(chan piRecordedRequest, 1)
			rig.setResponder(func(req piRecordedRequest) (json.RawMessage, bool, string) {
				got <- req
				return nil, true, ""
			})
			var err error
			if tc.steer {
				err = agenttest.SteerInput(rig.agent, agent.SteerRequest{Content: tc.input})
			} else {
				err = agenttest.SendInput(rig.agent, tc.input, nil)
			}
			require.NoError(t, err)
			select {
			case request := <-got:
				assert.Equal(t, CommandPrompt, request.Type)
				assert.Equal(t, tc.input, request.Payload["message"])
			case <-time.After(2 * time.Second):
				t.Fatal("the prompt never reached the fake peer")
			}
		})
	}
}

func TestPiManualCompactReturnsTheNativeError(t *testing.T) {
	t.Parallel()
	rig := newPiTestRig(t, agenttest.Nop())
	rig.setResponder(func(req piRecordedRequest) (json.RawMessage, bool, string) {
		if req.Type == CommandCompact {
			return nil, false, "the session has no conversation to compact"
		}
		return nil, true, ""
	})
	assert.ErrorContains(t, agenttest.SendInput(rig.agent, "/compact", nil), "the session has no conversation to compact")
}

func TestPi_SteerInput_DuringTurnSetsSteer(t *testing.T) {
	t.Parallel()

	rig := newPiTestRig(t, agenttest.Nop())
	rig.agent.Mu.Lock()
	rig.agent.currentTurnActive = true
	rig.agent.Mu.Unlock()

	gotPayload := make(chan map[string]any, 1)
	rig.setResponder(func(req piRecordedRequest) (json.RawMessage, bool, string) {
		if req.Type == "prompt" {
			gotPayload <- req.Payload
		}
		return nil, true, ""
	})

	require.NoError(t, agenttest.SteerInput(rig.agent, agent.SteerRequest{Content: "steer this"}))

	select {
	case payload := <-gotPayload:
		assert.Equal(t, "steer", payload["streamingBehavior"])
	case <-time.After(2 * time.Second):
		t.Fatal("prompt command never reached the fake peer")
	}
}

func TestPi_SendInput_StoppedAgentReturnsError(t *testing.T) {
	t.Parallel()

	rig := newPiTestRig(t, agenttest.Nop())
	rig.agent.SetStoppedForTest(true)

	err := agenttest.SendInput(rig.agent, "hello", nil)
	require.Error(t, err)
}

func TestPi_SendInput_WithImageAttachment_BuildsImagesArray(t *testing.T) {
	t.Parallel()

	rig := newPiTestRig(t, agenttest.Nop())
	gotPayload := make(chan map[string]any, 1)
	rig.setResponder(func(req piRecordedRequest) (json.RawMessage, bool, string) {
		if req.Type == "prompt" {
			gotPayload <- req.Payload
		}
		return nil, true, ""
	})

	att := &leapmuxv1.Attachment{
		Filename: "shot.png",
		MimeType: "image/png",
		Data:     []byte("\x89PNGfake"),
	}
	require.NoError(t, agenttest.SendInput(rig.agent, "describe", []*leapmuxv1.Attachment{att}))

	select {
	case payload := <-gotPayload:
		images, ok := payload["images"].([]any)
		require.True(t, ok, "images must be an array")
		require.Len(t, images, 1)
		image, ok := images[0].(map[string]any)
		require.True(t, ok)
		assert.Equal(t, "image", image["type"])
		assert.Equal(t, "image/png", image["mimeType"])
		assert.NotEmpty(t, image["data"])
	case <-time.After(2 * time.Second):
		t.Fatal("prompt command never reached the fake peer")
	}
}

func TestPi_ApplySessionStats_SkipsStaleResponses(t *testing.T) {
	t.Parallel()

	a := &Agent{
		Process:            providerkit.NewProcessFrom(providerkit.ProcessConfig{AgentID: "test-agent"}),
		sessionCostUsd:     1.23,
		sessionCostKnown:   true,
		latestContextUsage: map[string]any{"context_tokens": int64(100)},
		usageGeneration:    2,
	}

	_, applied := a.applyPiSessionStats(piSessionStats{Cost: 0.42}, 1, "")

	assert.False(t, applied)
	a.Mu.Lock()
	defer a.Mu.Unlock()
	assert.Equal(t, 1.23, a.sessionCostUsd)
	assert.Equal(t, int64(100), a.latestContextUsage["context_tokens"])
}

func TestPi_RefreshSessionStats_BroadcastsCostAndContextUsage(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name                    string
		initialSessionID        string
		expectedRequests        []string
		expectedIdentityUpdates int
	}{
		{name: "existing session", initialSessionID: "sess-1", expectedRequests: []string{CommandGetSessionStats}},
		{name: "discovered session", expectedRequests: []string{CommandGetSessionStats, CommandGetCommands}, expectedIdentityUpdates: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			sink := &agenttest.Sink{}
			rig := newPiTestRig(t, agent.NewProviderServices(sink))
			rig.agent.Mu.Lock()
			rig.agent.sessionID = tc.initialSessionID
			rig.agent.Mu.Unlock()
			rig.setResponder(func(req piRecordedRequest) (json.RawMessage, bool, string) {
				switch req.Type {
				case CommandGetSessionStats:
					return json.RawMessage(`{
						"sessionFile":"/tmp/pi-test.jsonl",
						"sessionId":"sess-1",
						"tokens":{"input":1000,"output":100,"cacheRead":200,"cacheWrite":50,"total":1350},
						"cost":0.42,
						"contextUsage":{"tokens":60000,"contextWindow":200000,"percent":30}
					}`), true, ""
				case CommandGetCommands:
					return json.RawMessage(`{"commands":[]}`), true, ""
				default:
					return nil, false, "unexpected command"
				}
			})

			snap, ok := rig.agent.refreshPiSessionStats(time.Second)
			require.True(t, ok)
			assert.True(t, snap.HasTotalCost)
			assert.Equal(t, 0.42, snap.TotalCostUsd)
			if tc.initialSessionID == "" {
				// New identity discovery refreshes the catalog before any optional goal RPC.
				// Its empty catalog makes completion explicit without starting a goal read.
				require.Eventually(t, func() bool {
					rig.agent.Mu.Lock()
					defer rig.agent.Mu.Unlock()
					return rig.agent.extensionCommands != nil
				}, 30*time.Second, time.Millisecond)
			}
			assert.Equal(t, tc.expectedRequests, piRequestTypes(rig.requests()))
			assert.Equal(t, tc.expectedIdentityUpdates, sink.SessionIDCount())
			require.Equal(t, 1, sink.SessionInfoCount())
			info := sink.LastSessionInfo()
			assert.Equal(t, 0.42, info["total_cost_usd"])
			usage, ok := info["context_usage"].(map[string]any)
			require.True(t, ok)
			assert.Equal(t, int64(60000), usage["context_tokens"])
			assert.Equal(t, int64(200000), usage["context_window"])

			rig.agent.Mu.Lock()
			defer rig.agent.Mu.Unlock()
			assert.Equal(t, "sess-1", rig.agent.sessionID)
			assert.True(t, rig.agent.sessionCostKnown)
			assert.Equal(t, 0.42, rig.agent.sessionCostUsd)
		})
	}
}

func TestPi_ApplyStateResponse_PopulatesFields(t *testing.T) {
	t.Parallel()

	a := &Agent{Process: providerkit.NewProcessFrom(providerkit.ProcessConfig{AgentID: "test-agent"})}
	raw := json.RawMessage(`{
		"model": {"id":"gpt-5.5","provider":"openai-codex"},
		"thinkingLevel":"high",
		"sessionId":"sess-1",
		"sessionFile":"/tmp/foo.jsonl"
	}`)
	a.applyStateResponse(raw)

	assert.Equal(t, "gpt-5.5", a.model)
	assert.Equal(t, "openai-codex", a.provider)
	assert.Empty(t, a.thinkingLevel, "nobody chose a level, so the reported one is observed only")
	assert.Equal(t, "high", a.effectiveThinkingLevel)
	assert.Equal(t, "sess-1", a.sessionID)
	assert.Equal(t, "/tmp/foo.jsonl", a.sessionFile)
}

// The state read keeps a selected Auto. Pi reports the level that Auto runs, which is not a
// level that the user chose.
func TestPi_ApplyStateResponse_KeepsAuto(t *testing.T) {
	t.Parallel()

	a := &Agent{Process: providerkit.NewProcessFrom(providerkit.ProcessConfig{AgentID: "test-agent"}), thinkingLevel: agent.EffortAuto}
	a.applyStateResponse(json.RawMessage(`{"model":{"id":"gpt-5.5","provider":"openai"},"thinkingLevel":"off"}`))

	assert.Equal(t, agent.EffortAuto, a.thinkingLevel)
	assert.Equal(t, ThinkingOff, a.effectiveThinkingLevel)
}

func TestPi_ApplyAvailableModels_BuildsCatalog(t *testing.T) {
	t.Parallel()

	a := &Agent{Process: providerkit.NewProcessFrom(providerkit.ProcessConfig{AgentID: "test-agent"})}
	raw := json.RawMessage(`{
		"models":[
			{"id":"gpt-5.5","name":"GPT 5.5","provider":"openai-codex","reasoning":true,"contextWindow":272000},
			{"id":"non-thinking","name":"Plain","provider":"openai","reasoning":false,"contextWindow":128000}
		]
	}`)
	require.NoError(t, a.applyAvailableModels(raw))

	require.Len(t, a.availableModels, 2)
	assert.Equal(t, "gpt-5.5", a.availableModels[0].Id)
	assert.Equal(t, "GPT 5.5", a.availableModels[0].DisplayName)
	assert.Equal(t, int64(272000), a.availableModels[0].ContextWindow)

	// Reasoning=true model should expose Auto + the full thinking ladder.
	got := make([]string, 0, len(a.availableModels[0].SupportedEfforts))
	for _, e := range a.availableModels[0].SupportedEfforts {
		got = append(got, e.Id)
	}
	assert.Contains(t, got, agent.EffortAuto)
	assert.Contains(t, got, ThinkingHigh)
	assert.Contains(t, got, ThinkingXHigh)

	// Non-reasoning model collapses to Auto + Off.
	got = got[:0]
	for _, e := range a.availableModels[1].SupportedEfforts {
		got = append(got, e.Id)
	}
	assert.ElementsMatch(t, []string{agent.EffortAuto, ThinkingOff}, got)
}

// TestPi_ApplyAvailableModels_EmptyResponseKeepsCatalog guards the robustness fix: a response
// that parses but yields no usable model (an empty list, or every entry missing an id) carries
// no information, so it must leave the previously-built catalog intact rather than wiping it to
// an empty list (which would blank the model picker until the next non-empty response).
func TestPi_ApplyAvailableModels_EmptyResponseKeepsCatalog(t *testing.T) {
	t.Parallel()

	a := &Agent{Process: providerkit.NewProcessFrom(providerkit.ProcessConfig{AgentID: "test-agent"})}
	require.NoError(t, a.applyAvailableModels(json.RawMessage(`{"models":[{"id":"gpt-5.5","name":"GPT 5.5","provider":"openai-codex","reasoning":true}]}`)))
	require.Len(t, a.availableModels, 1, "the first non-empty response builds the catalog")

	for _, tc := range []struct {
		raw     string
		wantErr bool
	}{
		{raw: `{"models":[]}`},
		{raw: `{"models":[{"id":"","name":"No ID"}]}`},
		{raw: `{}`, wantErr: true},
	} {
		err := a.applyAvailableModels(json.RawMessage(tc.raw))
		if tc.wantErr {
			require.Error(t, err, "missing models field %q must report a decode error", tc.raw)
		} else {
			require.NoError(t, err, "valid empty list %q must not report a decode error", tc.raw)
		}
		require.Len(t, a.availableModels, 1, "an empty/all-empty-id response %q leaves the catalog intact", tc.raw)
		assert.Equal(t, "gpt-5.5", a.availableModels[0].Id)
	}
}

func TestPi_CurrentSettings_ReflectsLocalState(t *testing.T) {
	t.Parallel()

	a := &Agent{
		Process:       providerkit.NewProcessFrom(providerkit.ProcessConfig{AgentID: "test-agent"}),
		model:         "gpt-5.5",
		thinkingLevel: "medium",
		provider:      "openai-codex",
		availableModels: []*agent.ModelInfo{{
			Id:          "gpt-5.5",
			DisplayName: "GPT-5.5",
			SupportedEfforts: []*agent.EffortInfo{
				{Id: "low", Name: "Low"},
				{Id: "medium", Name: "Medium"},
			},
		}},
	}
	groups := a.OptionGroups()
	assert.Equal(t, "gpt-5.5", optionids.CurrentValue(groups, agent.OptionIDModel))
	assert.Equal(t, "medium", optionids.CurrentValue(groups, agent.OptionIDEffort))
	// The provider is a Pi-internal field carried in the persisted settings refresh,
	// not surfaced as an option group.
	assert.Equal(t, "openai-codex", a.provider)
}

func TestPi_AvailableOptionGroups_IsNilWithoutCatalog(t *testing.T) {
	t.Parallel()

	a := &Agent{Process: providerkit.NewProcessFrom(providerkit.ProcessConfig{AgentID: "test-agent"})}
	assert.Nil(t, a.OptionGroups())
}

func TestPi_UpdateSettings_AppliesModelAndThinking(t *testing.T) {
	t.Parallel()

	rig := newPiTestRig(t, agent.NewProviderServices(&agenttest.Sink{}))
	rig.agent.thinkingLevel = "low"
	rig.agent.model = "gpt-5.4"

	rig.setResponder(func(req piRecordedRequest) (json.RawMessage, bool, string) {
		return nil, true, ""
	})

	ok := rig.agent.UpdateSettings(map[string]string{
		agent.OptionIDModel:  "gpt-5.5",
		agent.OptionIDEffort: "high",
	})
	assert.True(t, ok.AppliedLive)

	// Wait briefly for the goroutine writes — UpdateSettings is synchronous
	// so the requests must be observable immediately.
	reqs := rig.requests()
	methodSeen := func(name string) bool {
		for _, r := range reqs {
			if r.Type == name {
				return true
			}
		}
		return false
	}
	assert.True(t, methodSeen("set_model"), "set_model should have been sent")
	assert.True(t, methodSeen("set_thinking_level"), "set_thinking_level should have been sent")

	rig.agent.Mu.Lock()
	defer rig.agent.Mu.Unlock()
	assert.Equal(t, "gpt-5.5", rig.agent.model)
	assert.Equal(t, "high", rig.agent.thinkingLevel)
}

// Auto applies live. Pi has no Auto level, so the agent sends Pi's built-in default and keeps
// Auto selected while Pi reports that level. The user's settings state Low, which Auto ignores.
func TestPi_UpdateSettings_AppliesAutoLive(t *testing.T) {
	t.Parallel()

	rig, sink, peer := newPiThinkingRigWithPeer(t, ThinkingLow, ThinkingLow, noClamp)

	result := rig.agent.UpdateSettings(map[string]string{agent.OptionIDEffort: agent.EffortAuto})
	require.True(t, result.AppliedLive, "Auto needs no restart")

	assert.Equal(t, []string{DefaultThinkingLevel}, thinkingLevelCommands(rig.requests()), "Auto sends Pi's built-in default")
	assert.Equal(t, DefaultThinkingLevel, peer.runningLevel())
	assert.Equal(t, agent.EffortAuto, result.ConfirmedOptions()[agent.OptionIDEffort])
	require.Equal(t, 1, sink.SettingsRefreshCount(), "the level that Pi announces is not published in place of Auto")
	assert.Equal(t, agent.EffortAuto, sink.LastSettingsRefresh().Effort)
	rig.agent.Mu.Lock()
	defer rig.agent.Mu.Unlock()
	assert.Equal(t, agent.EffortAuto, rig.agent.thinkingLevel)
	assert.Equal(t, DefaultThinkingLevel, rig.agent.effectiveThinkingLevel)
}

// set_model takes the level of the Pi settings for the new model, so a held Auto is sent again
// after the switch. The Worker sends the full option map on a settings edit, and a plan sends
// only its own axes, so both shapes of the request keep Auto.
func TestPi_UpdateSettings_StatesAutoAgainAfterAModelSwitch(t *testing.T) {
	t.Parallel()

	for name, options := range map[string]map[string]string{
		"the request carries Auto":  {agent.OptionIDModel: "gpt-5.5", agent.OptionIDEffort: agent.EffortAuto},
		"the request has no effort": {agent.OptionIDModel: "gpt-5.5"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			rig, sink, peer := newPiThinkingRigWithPeer(t, agent.EffortAuto, ThinkingLow, noClamp)

			result := rig.agent.UpdateSettings(options)
			require.True(t, result.AppliedLive)

			assert.Equal(t, []string{CommandSetModel, CommandGetState, CommandSetThinkingLevel, CommandGetState}, piRequestTypes(rig.requests()))
			assert.Equal(t, []string{DefaultThinkingLevel}, thinkingLevelCommands(rig.requests()))
			assert.Equal(t, DefaultThinkingLevel, peer.runningLevel(), "Pi runs Auto's level, not the level of the settings")
			assert.Equal(t, agent.EffortAuto, result.ConfirmedOptions()[agent.OptionIDEffort])
			require.Equal(t, 1, sink.SettingsRefreshCount(), "the level of the settings is never published in place of Auto")
			assert.Equal(t, agent.EffortAuto, sink.LastSettingsRefresh().Effort)
		})
	}
}

// A held Auto with no model switch needs no command.
func TestPi_UpdateSettings_SendsNothingForAHeldAuto(t *testing.T) {
	t.Parallel()

	rig, _ := newPiThinkingRig(t, agent.EffortAuto, ThinkingLow, noClamp)

	result := rig.agent.UpdateSettings(map[string]string{agent.OptionIDEffort: agent.EffortAuto})
	require.True(t, result.AppliedLive)
	assert.Empty(t, rig.requests())
	assert.Equal(t, agent.EffortAuto, result.ConfirmedOptions()[agent.OptionIDEffort])
}

// A level after Auto is sent and reported as itself.
func TestPi_UpdateSettings_AppliesALevelAfterAuto(t *testing.T) {
	t.Parallel()

	for _, level := range []string{ThinkingLow, DefaultThinkingLevel} {
		t.Run(level, func(t *testing.T) {
			t.Parallel()
			rig, sink := newPiThinkingRig(t, agent.EffortAuto, "", noClamp)

			result := rig.agent.UpdateSettings(map[string]string{agent.OptionIDEffort: level})
			require.True(t, result.AppliedLive)

			assert.Equal(t, []string{level}, thinkingLevelCommands(rig.requests()), "the level is sent even when Pi already runs it")
			assert.Equal(t, level, result.ConfirmedOptions()[agent.OptionIDEffort])
			assert.Equal(t, level, sink.LastSettingsRefresh().Effort)
		})
	}
}

// On a model switch, the Worker drops a held level that the new model does not offer, so the
// request carries no effort. The agent states no level, and the level that Pi then runs is the
// selection.
func TestPi_UpdateSettings_LetsPiDecideWhenTheWorkerClearsTheLevel(t *testing.T) {
	t.Parallel()

	plain := func(model, level string) string {
		if model == "plain" {
			return ThinkingOff
		}
		return level
	}
	rig, sink := newPiThinkingRig(t, ThinkingLow, "", plain)

	result := rig.agent.UpdateSettings(map[string]string{agent.OptionIDModel: "plain"})
	require.True(t, result.AppliedLive)

	assert.Empty(t, thinkingLevelCommands(rig.requests()), "the cleared level is not stated again")
	assert.Empty(t, result.ConfirmedOptions()[agent.OptionIDEffort], "the cleared level leaves no selection")
	assert.Empty(t, sink.LastSettingsRefresh().Effort)
	effort := optionids.GroupByID(rig.agent.OptionGroups(), agent.OptionIDEffort)
	assert.Empty(t, effort.GetCurrentValue())
	assert.Equal(t, ThinkingOff, effort.GetObservedValue(), "the level that Pi runs is observed")
}

// A model switch keeps an effort that nobody chose unset: the agent states no level, Pi takes the
// level of its settings for the new model, and the agent observes that level without storing it.
func TestPi_UpdateSettings_KeepsAnUnsetEffortUnsetAcrossAModelSwitch(t *testing.T) {
	t.Parallel()

	rig, sink := newPiThinkingRig(t, DefaultThinkingLevel, ThinkingLow, noClamp)
	rig.agent.thinkingLevel = ""

	result := rig.agent.UpdateSettings(map[string]string{agent.OptionIDModel: "gpt-5.5"})
	require.True(t, result.AppliedLive)

	assert.Empty(t, thinkingLevelCommands(rig.requests()), "an unset effort is never stated")
	assert.Empty(t, result.ConfirmedOptions()[agent.OptionIDEffort])
	require.Equal(t, 1, sink.SettingsRefreshCount())
	assert.Empty(t, sink.LastSettingsRefresh().Effort, "nothing is stored for the effort")
	effort := optionids.GroupByID(rig.agent.OptionGroups(), agent.OptionIDEffort)
	assert.Empty(t, effort.GetCurrentValue())
	assert.Equal(t, ThinkingLow, effort.GetObservedValue(), "the observed level follows the new model")
}

// A plan sends only its own axes, so a model switch can carry no effort for a held level that the
// new model offers. set_model takes the level of the settings, so the held level is stated again:
// no readback replaces it with the level that the settings set.
func TestPi_UpdateSettings_StatesAHeldLevelAgainForASwitchWithoutEffort(t *testing.T) {
	t.Parallel()

	rig, sink, peer := newPiThinkingRigWithPeer(t, ThinkingHigh, ThinkingLow, noClamp)

	result := rig.agent.UpdateSettings(map[string]string{agent.OptionIDModel: "gpt-5.5"})
	require.True(t, result.AppliedLive)

	assert.Equal(t, []string{ThinkingHigh}, thinkingLevelCommands(rig.requests()))
	assert.Equal(t, ThinkingHigh, peer.runningLevel())
	assert.Equal(t, ThinkingHigh, result.ConfirmedOptions()[agent.OptionIDEffort])
	assert.Equal(t, ThinkingHigh, sink.LastSettingsRefresh().Effort)
}

// The effort group reports the selection as its current value, and the level that Pi runs as the
// observed value only while nobody chose an effort.
func TestPi_OptionGroups_ReportsTheRunningLevelOfAnUnsetEffort(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		selection, current, observed string
	}{
		{selection: "", current: "", observed: ThinkingLow},
		{selection: ThinkingHigh, current: ThinkingHigh, observed: ""},
		{selection: agent.EffortAuto, current: agent.EffortAuto, observed: ""},
	} {
		t.Run(tc.selection, func(t *testing.T) {
			t.Parallel()
			rig, _ := newPiThinkingRig(t, ThinkingLow, "", noClamp)
			rig.agent.thinkingLevel = tc.selection

			effort := optionids.GroupByID(rig.agent.OptionGroups(), agent.OptionIDEffort)
			assert.Equal(t, tc.current, effort.GetCurrentValue())
			assert.Equal(t, tc.observed, effort.GetObservedValue())
			assert.Equal(t, tc.current, rig.agent.SettingsSnapshot().ConfirmedOptions()[agent.OptionIDEffort])
		})
	}
}

// A refused Auto takes the existing failure path: a restart, with the prior level in place
// until it runs. Auto is never reported for a level that Pi did not take.
func TestPi_UpdateSettings_RefusedAutoRequestsRestart(t *testing.T) {
	t.Parallel()

	rig, sink, peer := newPiThinkingRigWithPeer(t, ThinkingLow, "", noClamp)
	peer.refuseLevel = true

	result := rig.agent.UpdateSettings(map[string]string{agent.OptionIDEffort: agent.EffortAuto})
	assert.False(t, result.AppliedLive)
	assert.Zero(t, sink.SettingsRefreshCount())
	rig.agent.Mu.Lock()
	defer rig.agent.Mu.Unlock()
	assert.Equal(t, ThinkingLow, rig.agent.thinkingLevel)
}

// A live apply that fails must signal a restart (return false) rather than silently
// reporting success, which would strand the UI on the requested value while the running
// agent keeps the old one. The caller relaunches with the requested settings so the
// change actually takes effect.
func TestPi_UpdateSettings_FailedApplyRequestsRestart(t *testing.T) {
	t.Parallel()

	rig := newPiTestRig(t, agent.NewProviderServices(&agenttest.Sink{}))
	rig.agent.thinkingLevel = "low"
	rig.agent.model = "gpt-5.5"

	// Fail set_thinking_level; everything else succeeds.
	rig.setResponder(func(req piRecordedRequest) (json.RawMessage, bool, string) {
		if req.Type == "set_thinking_level" {
			return nil, false, "thinking level rejected"
		}
		return nil, true, ""
	})

	ok := rig.agent.UpdateSettings(map[string]string{agent.OptionIDEffort: "high"})
	assert.False(t, ok.AppliedLive, "a failed live apply must signal a restart, not report success")
}

// TestPi_UpdateSettings_PartialApplyRollsBack guards S5: when a combined model+effort change applies
// the model live (set_model lands) but the thinking-level apply is rejected, UpdateSettings must
// signal a restart AND roll the in-memory model/effort/provider back to their pre-change values, so
// no half-applied pair (new model + old thinking level) is observable before the caller's restart
// relaunches with the full requested settings.
func TestPi_UpdateSettings_PartialApplyRollsBack(t *testing.T) {
	t.Parallel()

	rig := newPiTestRig(t, agent.NewProviderServices(&agenttest.Sink{}))
	rig.agent.model = "gpt-5.4"
	rig.agent.thinkingLevel = "low"
	rig.agent.provider = "openai"

	// set_model succeeds; set_thinking_level is rejected.
	rig.setResponder(func(req piRecordedRequest) (json.RawMessage, bool, string) {
		if req.Type == "set_thinking_level" {
			return nil, false, "thinking level rejected"
		}
		return nil, true, ""
	})

	ok := rig.agent.UpdateSettings(map[string]string{
		agent.OptionIDModel:  "gpt-5.5",
		agent.OptionIDEffort: "high",
	})
	assert.False(t, ok.AppliedLive, "a partial live apply must signal a restart")

	rig.agent.Mu.Lock()
	defer rig.agent.Mu.Unlock()
	assert.Equal(t, "gpt-5.4", rig.agent.model, "model rolled back to its pre-change value, not left half-applied")
	assert.Equal(t, "low", rig.agent.thinkingLevel, "thinking level unchanged")
	assert.Equal(t, "openai", rig.agent.provider, "provider unchanged")
}

func TestPi_Stop_SendsAbortBeforeClosingStdin(t *testing.T) {
	t.Parallel()

	rig := newPiTestRig(t, agent.NewProviderServices(&agenttest.Sink{}))

	abortSeen := make(chan struct{}, 1)
	rig.setResponder(func(req piRecordedRequest) (json.RawMessage, bool, string) {
		if req.Type == "abort" {
			select {
			case abortSeen <- struct{}{}:
			default:
			}
		}
		return nil, true, ""
	})

	// Stop only sends abort when a turn is in flight; mark the rig as active
	// so the abort path runs.
	rig.agent.Mu.Lock()
	rig.agent.currentTurnActive = true
	rig.agent.Mu.Unlock()

	// The fake process exits when Stop closes stdin.
	// The native abort acknowledgement must arrive before that close.
	rig.agent.SetStdinForTest(&piExitOnCloseWriter{WriteCloser: rig.writePipe, exit: rig.agent.SimulateExitForTest})
	rig.agent.Stop()

	select {
	case <-abortSeen:
	case <-time.After(2 * time.Second):
		t.Fatal("Stop did not send abort before tearing down stdin")
	}

	rig.agent.Mu.Lock()
	stopped := rig.agent.StoppedLocked()
	rig.agent.Mu.Unlock()
	assert.True(t, stopped, "Stop must mark the agent as stopped")
}

func TestPi_Stop_SkipsAbortWhenIdle(t *testing.T) {
	t.Parallel()

	rig := newPiTestRig(t, agent.NewProviderServices(&agenttest.Sink{}))

	abortSeen := make(chan struct{}, 1)
	rig.setResponder(func(req piRecordedRequest) (json.RawMessage, bool, string) {
		if req.Type == "abort" {
			select {
			case abortSeen <- struct{}{}:
			default:
			}
		}
		return nil, true, ""
	})

	// currentTurnActive defaults to false; Stop should skip abort entirely so
	// idle agents tear down without burning a 1s timeout each.
	rig.agent.SetStdinForTest(&piExitOnCloseWriter{WriteCloser: rig.writePipe, exit: rig.agent.SimulateExitForTest})
	rig.agent.Stop()
	awaitPiWrite(t, rig.recordingDone)
	assert.Empty(t, rig.requests(), "an idle stop closes the recorder without an abort command")
}

func TestPi_ClearContext_RoundtripsNewSessionAndGetState(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{}
	rig := newPiTestRig(t, agent.NewProviderServices(sink))

	rig.setResponder(func(req piRecordedRequest) (json.RawMessage, bool, string) {
		switch req.Type {
		case "new_session":
			return json.RawMessage(`{"cancelled":false}`), true, ""
		case "get_state":
			return json.RawMessage(`{
				"model":{"id":"gpt-5.5","provider":"openai-codex"},
				"thinkingLevel":"medium",
				"sessionId":"new-sess",
				"sessionFile":"/tmp/pi-new.jsonl"
			}`), true, ""
		}
		return nil, true, ""
	})

	rig.agent.currentTurnActive = true
	rig.agent.turnStartedAt = time.Now().Add(-time.Hour)
	rig.agent.sessionCostUsd = 1.23
	rig.agent.sessionCostKnown = true
	rig.agent.latestContextUsage = map[string]any{"input_tokens": int64(100)}
	id, clearErr := rig.agent.ClearContext("")
	assert.NoError(t, clearErr, "ClearContext should report success")
	assert.Equal(t, "new-sess", id, "returns the new immutable session ID")

	// Confirm the RPCs were issued in order: the new session, the selected model again
	// (a new session runs the model of the Pi settings), and the state read. The agent
	// held no level, so none is sent.
	reqs := rig.requests()
	require.GreaterOrEqual(t, len(reqs), 3)
	assert.Equal(t, []string{CommandNewSession, CommandSetModel, CommandGetState}, piRequestTypes(reqs)[:3])

	// Local state was refreshed and the sink saw both the new session ID and resume handle.
	rig.agent.Mu.Lock()
	defer rig.agent.Mu.Unlock()
	assert.Equal(t, "new-sess", rig.agent.sessionID)
	assert.Equal(t, "/tmp/pi-new.jsonl", rig.agent.sessionFile)
	assert.False(t, rig.agent.currentTurnActive, "ClearContext clears the turn flag")
	// agent_start only takes a mark when none is held, so a mark left behind by
	// the replaced session would inflate the NEXT turn's reported duration.
	assert.True(t, rig.agent.turnStartedAt.IsZero(), "ClearContext drops the turn's start mark")
	assert.False(t, rig.agent.sessionCostKnown, "ClearContext resets Pi usage state")
	assert.Equal(t, 0.0, rig.agent.sessionCostUsd)
	assert.Nil(t, rig.agent.latestContextUsage)
	assert.Contains(t, sink.SessionIDs(), "new-sess")
	assert.Contains(t, sink.ResumeHandles(), "/tmp/pi-new.jsonl")
}

// new_session starts a session at the model and the level of the Pi settings, so ClearContext
// states the selected model and level again before it reads the new session. Auto sends Pi's
// built-in default.
func TestPi_ClearContext_StatesTheSelectionAgain(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		held, sent string
	}{
		{held: agent.EffortAuto, sent: DefaultThinkingLevel},
		{held: ThinkingHigh, sent: ThinkingHigh},
	} {
		t.Run(tc.held, func(t *testing.T) {
			t.Parallel()
			rig, sink, peer := newPiThinkingRigWithPeer(t, tc.held, ThinkingLow, noClamp)

			id, err := rig.agent.ClearContext("")
			require.NoError(t, err)
			assert.Equal(t, "pi-session-1", id)

			types := piRequestTypes(rig.requests())
			require.GreaterOrEqual(t, len(types), 4)
			assert.Equal(t, []string{CommandNewSession, CommandSetModel, CommandSetThinkingLevel, CommandGetState}, types[:4])
			assert.Equal(t, []string{tc.sent}, thinkingLevelCommands(rig.requests()))
			assert.Equal(t, tc.sent, peer.runningLevel(), "the new session runs the selection, not the level of the settings")
			assert.Zero(t, sink.SettingsRefreshCount(), "the selection did not change")
			rig.agent.Mu.Lock()
			defer rig.agent.Mu.Unlock()
			assert.Equal(t, tc.held, rig.agent.thinkingLevel)
			assert.Equal(t, tc.sent, rig.agent.effectiveThinkingLevel)
		})
	}
}

// A restatement that Pi refuses leaves the new session at the level of the Pi settings. The
// agent then reports that level, and never a selection that Pi does not run.
func TestPi_ClearContext_ReportsPisLevelWhenTheRestatementFails(t *testing.T) {
	t.Parallel()

	rig, sink, peer := newPiThinkingRigWithPeer(t, agent.EffortAuto, ThinkingLow, noClamp)
	peer.refuseLevel = true
	recorder := recordPiRefreshes(rig.agent, sink)

	_, err := rig.agent.ClearContext("")
	require.NoError(t, err, "the session was replaced, so the context clear succeeded")

	require.Equal(t, 1, sink.SettingsRefreshCount())
	effortValue, stated := recorder.recorded()[0][agent.OptionIDEffort]
	assert.True(t, stated && effortValue == "", "the refused Auto is dropped on purpose, so the refresh deletes it")
	effort := optionids.GroupByID(rig.agent.OptionGroups(), agent.OptionIDEffort)
	assert.Empty(t, effort.GetCurrentValue())
	assert.Equal(t, ThinkingLow, effort.GetObservedValue())
}

// A new session of an agent that nobody chose an effort for runs the level of the Pi settings.
// ClearContext states no level, observes that level, and publishes no effort.
func TestPi_ClearContext_StatesNoLevelForAnUnsetEffort(t *testing.T) {
	t.Parallel()

	rig, sink, peer := newPiThinkingRigWithPeer(t, DefaultThinkingLevel, ThinkingLow, noClamp)
	rig.agent.thinkingLevel = ""

	_, err := rig.agent.ClearContext("")
	require.NoError(t, err)

	assert.Empty(t, thinkingLevelCommands(rig.requests()))
	assert.Equal(t, ThinkingLow, peer.runningLevel(), "the new session runs the level of the settings")
	require.Equal(t, 1, sink.SettingsRefreshCount(), "the observed level moved, so the Worker broadcasts it")
	assert.Empty(t, sink.LastSettingsRefresh().Effort, "nothing is stored for the effort")
	effort := optionids.GroupByID(rig.agent.OptionGroups(), agent.OptionIDEffort)
	assert.Empty(t, effort.GetCurrentValue())
	assert.Equal(t, ThinkingLow, effort.GetObservedValue())
}

// new_session starts a session on the default model of the Pi settings, so ClearContext states
// the selected model again, before the level, because set_model takes the level of the settings.
func TestPi_ClearContext_StatesTheModelAgain(t *testing.T) {
	t.Parallel()

	rig, sink, peer := newPiThinkingRigWithPeer(t, ThinkingHigh, ThinkingLow, noClamp)
	rig.agent.model = "gpt-5.5"
	peer.model = "gpt-5.5"
	peer.settingsModel = "gpt-5.4"

	_, err := rig.agent.ClearContext("")
	require.NoError(t, err)

	types := piRequestTypes(rig.requests())
	require.GreaterOrEqual(t, len(types), 4)
	assert.Equal(t, []string{CommandNewSession, CommandSetModel, CommandSetThinkingLevel, CommandGetState}, types[:4])
	setModel := rig.requests()[1].Payload
	assert.Equal(t, "gpt-5.5", setModel["modelId"])
	assert.Equal(t, "openai", setModel["provider"])
	assert.Equal(t, "gpt-5.5", peer.runningModel(), "the new session runs the selected model, not the one of the settings")
	assert.Equal(t, ThinkingHigh, peer.runningLevel())
	assert.Zero(t, sink.SettingsRefreshCount(), "nothing that the agent shows changed, not even for a moment")
	rig.agent.Mu.Lock()
	defer rig.agent.Mu.Unlock()
	assert.Equal(t, "gpt-5.5", rig.agent.model)
	assert.Equal(t, ThinkingHigh, rig.agent.thinkingLevel)
}

// A model that Pi refuses for the new session leaves the session on the model of the settings.
// The agent then shows and publishes that model, never the one that Pi does not run.
func TestPi_ClearContext_ReportsPisModelWhenTheModelIsRefused(t *testing.T) {
	t.Parallel()

	rig, sink, peer := newPiThinkingRigWithPeer(t, ThinkingHigh, "", noClamp)
	rig.agent.model = "gpt-5.5"
	peer.model = "gpt-5.5"
	peer.settingsModel = "gpt-5.4"
	peer.refuseModel = true

	_, err := rig.agent.ClearContext("")
	require.NoError(t, err, "the session was replaced, so the context clear succeeded")

	require.Equal(t, 1, sink.SettingsRefreshCount())
	assert.Equal(t, "gpt-5.4", sink.LastSettingsRefresh().Model)
	assert.Equal(t, ThinkingHigh, peer.runningLevel(), "the level is still stated for the model that runs")
	rig.agent.Mu.Lock()
	defer rig.agent.Mu.Unlock()
	assert.Equal(t, "gpt-5.4", rig.agent.model)
}

// waitForAutoRestate waits until the agent ran every restatement of Auto that it scheduled.
func waitForAutoRestate(t *testing.T, a *Agent) {
	t.Helper()
	require.Eventually(t, a.autoRestate.Idle, 10*time.Second, time.Millisecond)
}

// An extension that switches the model makes Pi take the level of its settings, and Pi announces
// only that level. Auto is then stated again, so the agent keeps running what it shows.
func TestPi_RestatesAutoAfterANativeLevelChange(t *testing.T) {
	t.Parallel()

	rig, sink, peer := newPiThinkingRigWithPeer(t, agent.EffortAuto, ThinkingLow, noClamp)
	for _, line := range peer.switchModelNatively("gpt-5.5") {
		rig.emit(line)
	}

	require.Eventually(t, func() bool {
		return peer.runningLevel() == DefaultThinkingLevel
	}, 10*time.Second, time.Millisecond, "Auto is stated again")
	waitForAutoRestate(t, rig.agent)
	assert.Equal(t, []string{DefaultThinkingLevel}, thinkingLevelCommands(rig.requests()))
	require.Equal(t, 1, sink.SettingsRefreshCount(), "the agent publishes the model that runs now, once")
	assert.Equal(t, "gpt-5.5", sink.LastSettingsRefresh().Model)
	assert.Empty(t, sink.LastSettingsRefresh().Effort, "the selection did not move, so the refresh holds no effort")
	rig.agent.Mu.Lock()
	defer rig.agent.Mu.Unlock()
	assert.Equal(t, agent.EffortAuto, rig.agent.thinkingLevel)
	assert.Equal(t, DefaultThinkingLevel, rig.agent.effectiveThinkingLevel)
	assert.Equal(t, "gpt-5.5", rig.agent.model, "the state read after the restatement records the model that runs")
}

// A Pi build that announces a model change in a session entry gets the same restatement.
func TestPi_RestatesAutoAfterANativeModelChange(t *testing.T) {
	t.Parallel()

	rig, sink, peer := newPiThinkingRigWithPeer(t, agent.EffortAuto, ThinkingLow, noClamp)
	peer.switchModelNatively("gpt-5.5")
	rig.emit(`{"type":"entry_appended","entry":{"type":"model_change","provider":"openai","modelId":"gpt-5.5"}}`)

	require.Eventually(t, func() bool {
		return peer.runningLevel() == DefaultThinkingLevel
	}, 10*time.Second, time.Millisecond, "Auto is stated again")
	waitForAutoRestate(t, rig.agent)
	assert.Equal(t, []string{DefaultThinkingLevel}, thinkingLevelCommands(rig.requests()))
	require.Equal(t, 1, sink.SettingsRefreshCount(), "the entry publishes the model; the restatement moves nothing more")
	assert.Equal(t, "gpt-5.5", sink.LastSettingsRefresh().Model)
	rig.agent.Mu.Lock()
	defer rig.agent.Mu.Unlock()
	assert.Equal(t, agent.EffortAuto, rig.agent.thinkingLevel)
}

// A chosen level follows a native change, as before, and nothing is sent for it.
func TestPi_KeepsAChosenLevelAfterANativeLevelChange(t *testing.T) {
	t.Parallel()

	rig, sink, peer := newPiThinkingRigWithPeer(t, ThinkingHigh, ThinkingLow, noClamp)
	for _, line := range peer.switchModelNatively("gpt-5.5") {
		rig.emit(line)
	}

	require.Eventually(t, func() bool {
		return sink.SettingsRefreshCount() > 0
	}, 10*time.Second, time.Millisecond)
	assert.Equal(t, ThinkingLow, sink.LastSettingsRefresh().Effort)
	assert.True(t, rig.agent.autoRestate.Idle())
	assert.Empty(t, rig.requests())
}

// The restatement serves a change that LeapMux did not make. A model switch that LeapMux makes
// states Auto itself, once, and the level that set_model announces on the way is not published.
func TestPi_UpdateSettings_StatesAutoOnceForItsOwnModelSwitch(t *testing.T) {
	t.Parallel()

	rig, sink := newPiThinkingRig(t, agent.EffortAuto, ThinkingLow, noClamp)

	result := rig.agent.UpdateSettings(map[string]string{agent.OptionIDModel: "gpt-5.5", agent.OptionIDEffort: agent.EffortAuto})
	require.True(t, result.AppliedLive)
	waitForAutoRestate(t, rig.agent)

	assert.Equal(t, []string{DefaultThinkingLevel}, thinkingLevelCommands(rig.requests()))
	require.Equal(t, 1, sink.SettingsRefreshCount())
	assert.Equal(t, agent.EffortAuto, sink.LastSettingsRefresh().Effort)
}

// A level that set_model announces for a chosen level on a LeapMux switch is not published either:
// the switch publishes once, after it states the chosen level again.
func TestPi_UpdateSettings_PublishesOnceForItsOwnModelSwitch(t *testing.T) {
	t.Parallel()

	rig, sink := newPiThinkingRig(t, ThinkingHigh, ThinkingLow, noClamp)

	result := rig.agent.UpdateSettings(map[string]string{agent.OptionIDModel: "gpt-5.5", agent.OptionIDEffort: ThinkingHigh})
	require.True(t, result.AppliedLive)

	require.Equal(t, 1, sink.SettingsRefreshCount(), "the settings level that set_model announced is not published")
	assert.Equal(t, ThinkingHigh, sink.LastSettingsRefresh().Effort)
}

func TestPiClearContextPreservesTheSessionWhenCancelled(t *testing.T) {
	t.Parallel()
	sink := &agenttest.Sink{}
	rig := newPiTestRig(t, agent.NewProviderServices(sink))
	rig.agent.currentTurnActive = true
	rig.agent.sessionCostKnown = true
	rig.agent.sessionCostUsd = 4
	originalSession := rig.agent.sessionFile
	rig.setResponder(func(req piRecordedRequest) (json.RawMessage, bool, string) {
		if req.Type == "new_session" {
			return json.RawMessage(`{"cancelled":true}`), true, ""
		}
		return json.RawMessage(`{"sessionId":"same-session"}`), true, ""
	})
	_, clearErr := rig.agent.ClearContext("")
	assert.ErrorIs(t, clearErr, agent.ErrContextClearCancelled)
	assert.Len(t, rig.requests(), 1)
	rig.agent.Mu.Lock()
	defer rig.agent.Mu.Unlock()
	assert.Equal(t, originalSession, rig.agent.sessionFile)
	assert.True(t, rig.agent.currentTurnActive)
	assert.True(t, rig.agent.sessionCostKnown)
	assert.Equal(t, float64(4), rig.agent.sessionCostUsd)
}

func TestPiAgentStartRecoversAnExtensionSessionReplacement(t *testing.T) {
	t.Parallel()
	sink := &agenttest.Sink{}
	rig := newPiTestRig(t, agent.NewProviderServices(sink))
	rig.agent.Mu.Lock()
	rig.agent.sessionID = "old-session"
	rig.agent.Mu.Unlock()
	rig.setResponder(func(req piRecordedRequest) (json.RawMessage, bool, string) {
		if req.Type != CommandGetSessionStats {
			return nil, false, "Unexpected command"
		}
		return json.RawMessage(`{"sessionId":"new-session","sessionFile":"/project/new-session.jsonl","cost":2}`), true, ""
	})
	rig.agent.HandleOutput([]byte(`{"type":"agent_start"}`))
	require.Eventually(t, func() bool {
		return sink.LastSessionID() == "new-session" && sink.LastResumeHandle() == "/project/new-session.jsonl"
	}, time.Second, time.Millisecond)
	rig.agent.Mu.Lock()
	defer rig.agent.Mu.Unlock()
	assert.Equal(t, "new-session", rig.agent.sessionID)
	assert.Equal(t, "/project/new-session.jsonl", rig.agent.sessionFile)
	assert.True(t, rig.agent.currentTurnActive)
}

func TestPiSessionStatsRecoverTheNativeSessionIdentity(t *testing.T) {
	t.Parallel()
	sink := &agenttest.Sink{}
	rig := newPiTestRig(t, agent.NewProviderServices(sink))
	rig.agent.Mu.Lock()
	rig.agent.sessionID = "old-session"
	rig.agent.Mu.Unlock()
	rig.setResponder(func(req piRecordedRequest) (json.RawMessage, bool, string) {
		return json.RawMessage(`{"sessionId":"new-session","sessionFile":"/project/new-session.jsonl","cost":2}`), true, ""
	})
	_, ok := rig.agent.refreshPiSessionStats(time.Second)
	require.True(t, ok)
	assert.Equal(t, "new-session", sink.LastSessionID())
	assert.Equal(t, "/project/new-session.jsonl", sink.LastResumeHandle())
	rig.agent.Mu.Lock()
	defer rig.agent.Mu.Unlock()
	assert.Equal(t, "new-session", rig.agent.sessionID)
}

func TestPiSessionStatsCannotRestoreAReplacedSession(t *testing.T) {
	t.Parallel()
	sink := &agenttest.Sink{}
	a := &Agent{sink: agent.NewProviderServices(sink), sessionID: "new-session", sessionFile: "/project/new.jsonl", sessionCostUsd: 3}
	_, applied := a.applyPiSessionStats(piSessionStats{SessionID: "old-session", SessionFile: "/project/old.jsonl", Cost: 9}, 0, "old-session")
	assert.False(t, applied)
	assert.Equal(t, "new-session", a.sessionID)
	assert.Equal(t, float64(3), a.sessionCostUsd)
	assert.Zero(t, sink.SessionIDCount())
}

func TestPiExtensionCommandPublishesIdleBeforeSendReturns(t *testing.T) {
	t.Parallel()
	sink := &agenttest.Sink{}
	rig := newPiTestRig(t, agent.NewProviderServices(sink))
	rig.setResponder(func(req piRecordedRequest) (json.RawMessage, bool, string) {
		if req.Type == CommandGetCommands {
			return json.RawMessage(`{"commands":[{"name":"plan","source":"extension"}]}`), true, ""
		}
		return nil, true, ""
	})
	rig.agent.refreshPiCommands(time.Second)
	require.NoError(t, agenttest.SendInput(rig.agent, "/plan start", nil))
	active, observed := sink.LastTurnActive()
	assert.True(t, observed, "the queue needs a completion signal for an extension command")
	assert.False(t, active)
}

func TestPi_UpdateSettings_BroadcastsRefreshedSettings(t *testing.T) {
	t.Parallel()

	sink := &agenttest.Sink{}
	rig := newPiTestRig(t, agent.NewProviderServices(sink))
	rig.agent.thinkingLevel = "low"
	rig.agent.model = "gpt-5.4"

	rig.setResponder(func(req piRecordedRequest) (json.RawMessage, bool, string) {
		return nil, true, ""
	})

	ok := rig.agent.UpdateSettings(map[string]string{
		agent.OptionIDModel:  "gpt-5.5",
		agent.OptionIDEffort: "high",
		OptionProvider:       "openai-codex",
	})
	require.True(t, ok.AppliedLive)

	require.Equal(t, 1, sink.SettingsRefreshCount(), "settings refresh should be broadcast once")
	last := sink.LastSettingsRefresh()
	assert.Equal(t, "gpt-5.5", last.Model)
	assert.Equal(t, "high", last.Effort)
	assert.Equal(t, "openai-codex", last.Options[OptionProvider])
}

// A set_model round trip is not a model report. Pi decides what the session
// settles on, so the answer comes from Pi's own state and never from the
// request LeapMux sent.
//
// get_state is the ONE route to that answer. Pi has no `model_changed` event,
// and the `model_change` session entry it appends reaches no `entry_appended`
// event either, so nothing else tells this worker what the session holds. A
// LeapMux that recorded its own request kept a model the running agent had
// already left, and the model segment then showed it for the rest of the
// session.
func TestPi_UpdateSettings_TakesTheModelFromPiOwnState(t *testing.T) {
	t.Parallel()

	rig := newPiTestRig(t, agent.NewProviderServices(&agenttest.Sink{}))
	rig.agent.model = "gpt-5.4"
	rig.agent.provider = "openai"
	rig.agent.thinkingLevel = "low"

	// Pi accepts the switch and settles on a different pair, and it clamps the
	// thinking level for the model it chose.
	rig.setResponder(func(req piRecordedRequest) (json.RawMessage, bool, string) {
		if req.Type == CommandGetState {
			return json.RawMessage(`{"model":{"id":"gpt-5.5-turbo","provider":"openai-next"},"thinkingLevel":"medium"}`), true, ""
		}
		return nil, true, ""
	})

	ok := rig.agent.UpdateSettings(map[string]string{agent.OptionIDModel: "gpt-5.5"})
	require.True(t, ok.AppliedLive)

	rig.agent.Mu.Lock()
	defer rig.agent.Mu.Unlock()
	assert.Equal(t, "gpt-5.5-turbo", rig.agent.model, "the model comes from Pi's state, not from the request")
	assert.Equal(t, "openai-next", rig.agent.provider, "the provider comes from Pi's state too")
	assert.Equal(t, "medium", rig.agent.thinkingLevel, "set_model clamps the thinking level, and the state read carries it back")
}

// A get_state that fails after an ACCEPTED set_model leaves the requested pair
// in place. set_model succeeded, so the prior model is certainly wrong, and the
// requested one is the best answer left.
func TestPi_UpdateSettings_KeepsTheRequestedModelWhenTheStateReadFails(t *testing.T) {
	t.Parallel()

	rig := newPiTestRig(t, agent.NewProviderServices(&agenttest.Sink{}))
	rig.agent.model = "gpt-5.4"
	rig.agent.provider = "openai"

	rig.setResponder(func(req piRecordedRequest) (json.RawMessage, bool, string) {
		if req.Type == CommandGetState {
			return nil, false, "state unavailable"
		}
		return nil, true, ""
	})

	ok := rig.agent.UpdateSettings(map[string]string{agent.OptionIDModel: "gpt-5.5"})
	require.True(t, ok.AppliedLive, "set_model landed, so the change applied live")

	rig.agent.Mu.Lock()
	defer rig.agent.Mu.Unlock()
	assert.Equal(t, "gpt-5.5", rig.agent.model)
	assert.Equal(t, "openai", rig.agent.provider)
}

// piThinkingPeer answers the commands that touch Pi's thinking level the way Pi does. An
// isolated-agent-dir probe verified each rule against Pi 1.0.0, and the source of Pi 1.7.0
// (dist/core/agent-session.js, dist/core/sdk.js) states the same rules:
//   - set_model takes the level from settings.defaultThinkingLevel when the user configured one,
//     and keeps the current level otherwise (AgentSession._getThinkingLevelForModelSwitch);
//   - set_thinking_level clamps the level to what the model supports (xhigh becomes high);
//   - a level that moves is announced in a thinking_level_changed event before the response;
//   - new_session starts a session at the settings level, or at Pi's built-in medium;
//   - get_state reports the level that results.
//
// settingsDefault is "" when the user configured no default. clamp maps (model, level) to the
// level that the model runs. refuseLevel makes set_thinking_level fail, and refuseModel makes
// set_model fail. settingsModel is the default model of the settings, which a new session runs.
type piThinkingPeer struct {
	mu              sync.Mutex
	model           string
	level           string
	settingsDefault string
	settingsModel   string
	clamp           func(model, level string) string
	refuseLevel     bool
	refuseModel     bool
	// sessions counts new_session, which names each new session.
	sessions int
	// pending holds the events of the request that respond answered last.
	pending []string
}

func (p *piThinkingPeer) respond(req piRecordedRequest) (json.RawMessage, bool, string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.pending = nil
	switch req.Type {
	case CommandSetModel:
		if p.refuseModel {
			return nil, false, "model not found"
		}
		model, _ := req.Payload["modelId"].(string)
		p.switchModelLocked(model)
	case CommandSetThinkingLevel:
		if p.refuseLevel {
			return nil, false, "thinking level rejected"
		}
		level, _ := req.Payload["level"].(string)
		p.moveLocked(level)
	case CommandNewSession:
		p.sessions++
		// A new session announces nothing: it starts at the model and the level of the settings.
		p.model = cmp.Or(p.settingsModel, p.model)
		p.level = p.clamp(p.model, cmp.Or(p.settingsDefault, DefaultThinkingLevel))
		return json.RawMessage(`{"cancelled":false}`), true, ""
	case CommandGetState:
		state := map[string]any{
			"model":         map[string]any{"id": p.model, "provider": "openai"},
			"thinkingLevel": p.level,
		}
		if p.sessions > 0 {
			state["sessionId"] = fmt.Sprintf("pi-session-%d", p.sessions)
		}
		encoded, _ := json.Marshal(state)
		return encoded, true, ""
	}
	return nil, true, ""
}

// switchModelLocked switches the model as Pi's setModel does: the level comes from the
// settings when they state one, else the current level stays, clamped to the new model.
func (p *piThinkingPeer) switchModelLocked(model string) {
	p.model = model
	if p.settingsDefault != "" {
		p.moveLocked(p.settingsDefault)
	} else {
		p.moveLocked(p.level)
	}
}

// switchModelNatively switches the model as an extension does, which LeapMux did not request,
// and returns the events that Pi announces for it.
func (p *piThinkingPeer) switchModelNatively(model string) []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.pending = nil
	p.switchModelLocked(model)
	return p.pending
}

// runningModel returns the model that the peer runs.
func (p *piThinkingPeer) runningModel() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.model
}

// moveLocked clamps level to the model and announces it when the level moves.
func (p *piThinkingPeer) moveLocked(level string) {
	level = p.clamp(p.model, level)
	if level == p.level {
		return
	}
	p.level = level
	p.pending = append(p.pending, fmt.Sprintf(`{"type":"thinking_level_changed","level":%q}`, level))
}

// events returns the events of the request that respond answered last.
func (p *piThinkingPeer) events(piRecordedRequest) []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.pending
}

// runningLevel returns the level that the peer runs.
func (p *piThinkingPeer) runningLevel() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.level
}

// thinkingLevelCommands returns the set_thinking_level levels that the peer received, in order.
func thinkingLevelCommands(reqs []piRecordedRequest) []string {
	var levels []string
	for _, r := range reqs {
		if r.Type == CommandSetThinkingLevel {
			level, _ := r.Payload["level"].(string)
			levels = append(levels, level)
		}
	}
	return levels
}

func noClamp(_, level string) string { return level }

// xhighClamp models a model that lacks xhigh: Pi runs it at high.
func xhighClamp(_, level string) string {
	if level == ThinkingXHigh {
		return ThinkingHigh
	}
	return level
}

// piRefreshRecorder records each settings refresh as the agent sent it. The Worker merges a
// refresh as a delta: an empty value deletes the stored option, and an absent key keeps it. So a
// test must tell an absent effort from an empty one, which agenttest.Sink cannot.
type piRefreshRecorder struct {
	*agenttest.Sink
	mu        sync.Mutex
	refreshes []optionmap.Map
}

func (r *piRefreshRecorder) PersistSettingsRefresh(refresh optionmap.Map) {
	r.mu.Lock()
	r.refreshes = append(r.refreshes, refresh.Clone())
	r.mu.Unlock()
	r.Sink.PersistSettingsRefresh(refresh)
}

// recorded returns the refreshes that the agent sent, in order.
func (r *piRefreshRecorder) recorded() []optionmap.Map {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.refreshes)
}

// recordPiRefreshes routes the settings refreshes of a through a recorder on sink.
func recordPiRefreshes(a *Agent, sink *agenttest.Sink) *piRefreshRecorder {
	recorder := &piRefreshRecorder{Sink: sink}
	a.sink = agent.NewProviderServices(recorder)
	return recorder
}

// assertNoEmptyEffort fails for a refresh that states an empty effort. Such a refresh deletes the
// stored effort, which can be a level that the Worker wrote for a request a moment earlier.
func assertNoEmptyEffort(t *testing.T, refreshes []optionmap.Map) {
	t.Helper()
	for index, refresh := range refreshes {
		effort, stated := refresh[agent.OptionIDEffort]
		assert.False(t, stated && effort == "", "refresh %d states an empty effort: %v", index, refresh)
	}
}

// An effort that nobody chose is absent from every refresh: an empty effort would delete a level
// that the Worker stored for a request before it called the agent. A refresh whose only change is
// the observed level carries no axis at all; the Worker still broadcasts the changed catalog.
func TestPi_UnsetEffortPublishesNoEmptyEffort(t *testing.T) {
	t.Parallel()

	t.Run("an announced level", func(t *testing.T) {
		t.Parallel()
		rig, sink, peer := newPiThinkingRigWithPeer(t, DefaultThinkingLevel, ThinkingLow, noClamp)
		rig.agent.thinkingLevel = ""
		recorder := recordPiRefreshes(rig.agent, sink)
		for _, line := range peer.switchModelNatively("gpt-5.5") {
			rig.emit(line)
		}
		require.Eventually(t, func() bool { return len(recorder.recorded()) > 0 }, 10*time.Second, time.Millisecond)
		assertNoEmptyEffort(t, recorder.recorded())
		assert.Empty(t, recorder.recorded()[0], "the observed level moved, and no axis did")
	})
	t.Run("a model switch", func(t *testing.T) {
		t.Parallel()
		rig, sink, _ := newPiThinkingRigWithPeer(t, DefaultThinkingLevel, ThinkingLow, noClamp)
		rig.agent.thinkingLevel = ""
		recorder := recordPiRefreshes(rig.agent, sink)
		require.True(t, rig.agent.UpdateSettings(map[string]string{agent.OptionIDModel: "gpt-5.5"}).AppliedLive)
		require.NotEmpty(t, recorder.recorded())
		assertNoEmptyEffort(t, recorder.recorded())
	})
	t.Run("a context clear", func(t *testing.T) {
		t.Parallel()
		rig, sink, _ := newPiThinkingRigWithPeer(t, DefaultThinkingLevel, ThinkingLow, noClamp)
		rig.agent.thinkingLevel = ""
		recorder := recordPiRefreshes(rig.agent, sink)
		_, err := rig.agent.ClearContext("")
		require.NoError(t, err)
		require.NotEmpty(t, recorder.recorded(), "the observed level moved, so the Worker broadcasts the catalog")
		assertNoEmptyEffort(t, recorder.recorded())
	})
}

// piThinkingCatalog is the get_available_models answer of the thinking rig: two models that
// reason, and one that does not.
const piThinkingCatalog = `{"models":[` +
	`{"id":"gpt-5.4","provider":"openai","reasoning":true},` +
	`{"id":"gpt-5.5","provider":"openai","reasoning":true},` +
	`{"id":"plain","provider":"openai","reasoning":false}]}`

// newPiThinkingRig returns a rig whose agent runs gpt-5.4 at heldLevel against a peer that follows
// Pi's thinking-level rules.
func newPiThinkingRig(t *testing.T, heldLevel, settingsDefault string, clamp func(model, level string) string) (*piTestRig, *agenttest.Sink) {
	t.Helper()
	rig, sink, _ := newPiThinkingRigWithPeer(t, heldLevel, settingsDefault, clamp)
	return rig, sink
}

// newPiThinkingRigWithPeer is newPiThinkingRig that also returns the peer. heldLevel is the
// level that the agent selected; the peer runs it, or Pi's built-in medium for Auto.
func newPiThinkingRigWithPeer(t *testing.T, heldLevel, settingsDefault string, clamp func(model, level string) string) (*piTestRig, *agenttest.Sink, *piThinkingPeer) {
	t.Helper()
	sink := &agenttest.Sink{}
	rig := newPiTestRig(t, agent.NewProviderServices(sink))
	require.NoError(t, rig.agent.applyAvailableModels(json.RawMessage(piThinkingCatalog)))
	rig.agent.model = "gpt-5.4"
	rig.agent.provider = "openai"
	rig.agent.thinkingLevel = heldLevel
	running := nativeThinkingLevel(heldLevel)
	rig.agent.effectiveThinkingLevel = running
	peer := &piThinkingPeer{model: "gpt-5.4", level: running, settingsDefault: settingsDefault, clamp: clamp}
	rig.setResponder(peer.respond)
	rig.respondMu.Lock()
	rig.events = peer.events
	rig.respondMu.Unlock()
	return rig, sink, peer
}

// TestPi_UpdateSettings_KeepsTheHeldLevelAcrossAModelSwitch is the regression guard for a model
// switch that moves Pi's level without the user asking. The worker keeps the held level when the
// new model offers it, so the request carries that level next to the model. Pi takes the level for
// the new model from settings.defaultThinkingLevel before it takes the current level, so a user
// who set that default saw the level fall to it. UpdateSettings compared the kept level with the
// level that the agent held BEFORE the switch, found them equal, and sent nothing.
func TestPi_UpdateSettings_KeepsTheHeldLevelAcrossAModelSwitch(t *testing.T) {
	t.Parallel()

	rig, sink := newPiThinkingRig(t, ThinkingHigh, ThinkingLow, noClamp)

	result := rig.agent.UpdateSettings(map[string]string{
		agent.OptionIDModel:  "gpt-5.5",
		agent.OptionIDEffort: ThinkingHigh,
	})
	require.True(t, result.AppliedLive)

	assert.Equal(t, []string{ThinkingHigh}, thinkingLevelCommands(rig.requests()), "the kept level is applied after the switch moved it")
	rig.agent.Mu.Lock()
	defer rig.agent.Mu.Unlock()
	assert.Equal(t, "gpt-5.5", rig.agent.model)
	assert.Equal(t, ThinkingHigh, rig.agent.thinkingLevel, "Pi runs the kept level")
	assert.Equal(t, ThinkingHigh, sink.LastSettingsRefresh().Effort, "the persisted level is the kept one")
}

// TestPi_UpdateSettings_SendsNoLevelWhenTheSwitchKeepsIt covers the usual case: Pi keeps the
// current level across a model switch, so the held level needs no command.
func TestPi_UpdateSettings_SendsNoLevelWhenTheSwitchKeepsIt(t *testing.T) {
	t.Parallel()

	rig, sink := newPiThinkingRig(t, ThinkingHigh, "", noClamp)

	result := rig.agent.UpdateSettings(map[string]string{
		agent.OptionIDModel:  "gpt-5.5",
		agent.OptionIDEffort: ThinkingHigh,
	})
	require.True(t, result.AppliedLive)

	assert.Empty(t, thinkingLevelCommands(rig.requests()))
	rig.agent.Mu.Lock()
	defer rig.agent.Mu.Unlock()
	assert.Equal(t, ThinkingHigh, rig.agent.thinkingLevel)
	assert.Equal(t, ThinkingHigh, sink.LastSettingsRefresh().Effort)
}

// TestPi_UpdateSettings_TakesPisClampOfTheKeptLevel guards the other side of the same rule. The
// catalog offers xhigh for every reasoning model, but Pi clamps xhigh to high on a model that lacks
// it. The agent then holds the level that Pi runs, not the level that the request names.
func TestPi_UpdateSettings_TakesPisClampOfTheKeptLevel(t *testing.T) {
	t.Parallel()

	rig, sink := newPiThinkingRig(t, ThinkingXHigh, "", xhighClamp)

	result := rig.agent.UpdateSettings(map[string]string{
		agent.OptionIDModel:  "gpt-5.5",
		agent.OptionIDEffort: ThinkingXHigh,
	})
	require.True(t, result.AppliedLive)

	rig.agent.Mu.Lock()
	defer rig.agent.Mu.Unlock()
	assert.Equal(t, ThinkingHigh, rig.agent.thinkingLevel, "Pi's level, not the request")
	assert.Equal(t, ThinkingHigh, sink.LastSettingsRefresh().Effort)
}

// TestPi_UpdateSettings_TakesTheLevelFromPiOwnState guards a level change without a model change.
// set_thinking_level answers no level, and Pi clamps the request, so the answer comes from Pi's own
// state, as it does for a model switch.
func TestPi_UpdateSettings_TakesTheLevelFromPiOwnState(t *testing.T) {
	t.Parallel()

	rig, sink := newPiThinkingRig(t, ThinkingMedium, "", xhighClamp)

	result := rig.agent.UpdateSettings(map[string]string{agent.OptionIDEffort: ThinkingXHigh})
	require.True(t, result.AppliedLive)

	assert.Equal(t, []string{ThinkingXHigh}, thinkingLevelCommands(rig.requests()))
	rig.agent.Mu.Lock()
	defer rig.agent.Mu.Unlock()
	assert.Equal(t, ThinkingHigh, rig.agent.thinkingLevel, "Pi clamped xhigh, and the agent holds what Pi runs")
	assert.Equal(t, ThinkingHigh, sink.LastSettingsRefresh().Effort)
}

// A get_state that fails after an ACCEPTED set_thinking_level leaves the requested level in place,
// as it does for set_model: the command succeeded, so the prior level is certainly wrong.
func TestPi_UpdateSettings_KeepsTheRequestedLevelWhenTheStateReadFails(t *testing.T) {
	t.Parallel()

	rig, _ := newPiThinkingRig(t, ThinkingMedium, "", noClamp)
	peer := &piThinkingPeer{model: "gpt-5.4", level: ThinkingMedium, clamp: noClamp}
	// Only get_state fails. The peer answers everything else, so the responder replaces the rig's.
	rig.setResponder(func(req piRecordedRequest) (json.RawMessage, bool, string) {
		if req.Type == CommandGetState {
			return nil, false, "state unavailable"
		}
		return peer.respond(req)
	})

	result := rig.agent.UpdateSettings(map[string]string{agent.OptionIDEffort: ThinkingHigh})
	require.True(t, result.AppliedLive, "set_thinking_level landed, so the change applied live")

	rig.agent.Mu.Lock()
	defer rig.agent.Mu.Unlock()
	assert.Equal(t, ThinkingHigh, rig.agent.thinkingLevel)
}

func TestPi_HandlePiResponse_RoutesNumericIDLeftoverFromJSONRPCMix(t *testing.T) {
	t.Parallel()

	// Sanity check that the IDString helper handles numeric ids too — even
	// though Pi mints string ids itself, defensive callers should not break
	// when a server emits a JSON-RPC-shaped numeric id.
	a := &Agent{Process: providerkit.NewProcessFrom(providerkit.ProcessConfig{AgentID: "test-agent"})}
	ch, release, registerErr := a.Register("42")
	require.NoError(t, registerErr)
	defer release()

	consumed := a.handlePiResponse(providerkit.ParseLine([]byte(
		`{"type":"response","id":42,"command":"prompt","success":true}`,
	)))
	assert.True(t, consumed)
	select {
	case <-ch:
	case <-time.After(time.Second):
		t.Fatal("numeric id response was not delivered")
	}
}

func TestPi_ProviderForModel_LooksUpCatalog(t *testing.T) {
	t.Parallel()

	a := &Agent{
		Process:  providerkit.NewProcessFrom(providerkit.ProcessConfig{AgentID: "test-agent"}),
		provider: "openai-codex",
		modelProviders: map[string]string{
			"gpt-5.5":    "openai-codex",
			"claude-3.5": "anthropic",
		},
	}
	assert.Equal(t, "openai-codex", a.providerForModel("gpt-5.5"))
	assert.Equal(t, "anthropic", a.providerForModel("claude-3.5"))
	assert.Equal(t, "openai-codex", a.providerForModel("unknown"), "fallback to current provider")
}

// TestPiLaunchDefaults pins the pair Pi is launched on, and the fallback
// catalog entry that describes it.
//
// The pair is a LAUNCH default, not a label: applyModel sends
// {provider, modelId} together, so a pair Pi does not carry fails set_model at
// every startup and the agent then answers nothing. No unit test can ask the
// installed Pi whether the pair exists -- that is what the E2E specs do -- so
// this pins the half that IS checkable: the constants and the entry that
// describes them cannot drift apart.
func TestPiLaunchDefaults(t *testing.T) {
	t.Parallel()

	t.Run("the fallback catalog describes the default model", func(t *testing.T) {
		require.Len(t, piDefaultModels, 1, "the fallback stands in for one model until Pi reports its catalog")
		entry := piDefaultModels[0]
		assert.Equal(t, DefaultModel, entry.Id)
		assert.True(t, entry.IsDefault)
		assert.Equal(t, DefaultThinkingLevel, entry.DefaultEffort)
		assert.Equal(t, piDefaultEfforts, entry.SupportedEfforts)
	})

	// The display name is hand-written beside the id, so it is the half that
	// goes stale when the id moves: the picker would show "GPT-5.5" for a
	// glm-5.3 agent. Compared case-insensitively, because the label
	// capitalizes what the id spells in lower case.
	t.Run("the display name identifies the default model", func(t *testing.T) {
		assert.True(t, strings.EqualFold(piDefaultModels[0].DisplayName, DefaultModel),
			"display name %q must identify model %q", piDefaultModels[0].DisplayName, DefaultModel)
	})

	// A cold agent -- no catalog yet, no provider chosen -- is the state every
	// launch starts in, and it is the state the failing pair was sent from.
	t.Run("a cold agent resolves the default provider", func(t *testing.T) {
		cold := &Agent{Process: providerkit.NewProcessFrom(providerkit.ProcessConfig{AgentID: "test-agent"})}
		assert.Equal(t, DefaultProvider, cold.providerForModel(DefaultModel))
		assert.Equal(t, DefaultProvider, cold.providerForModel("anything-else"))
	})

	// Once Pi reports its catalog, the catalog wins -- the default is only a
	// fallback, so a real model's own provider must override it.
	t.Run("the reported catalog overrides the default provider", func(t *testing.T) {
		warm := &Agent{
			Process:        providerkit.NewProcessFrom(providerkit.ProcessConfig{AgentID: "test-agent"}),
			modelProviders: map[string]string{"some-model": "some-provider"},
		}
		assert.Equal(t, "some-provider", warm.providerForModel("some-model"))
		assert.Equal(t, DefaultProvider, warm.providerForModel("absent-model"))
	})
}

func TestPiSessionIdentityReplacesTheFileWhenTheIDChanges(t *testing.T) {
	t.Parallel()
	a := &Agent{sessionID: "old", sessionFile: "/project/old.jsonl"}
	a.Mu.Lock()
	defer a.Mu.Unlock()
	// A reply that states a NEW id and no file must not retain the old path: the
	// worker would persist a resume handle for the session Pi replaced.
	update := a.applyPiSessionIdentityLocked("new", "")
	assert.True(t, update.changed())
	assert.True(t, update.sessionChanged)
	assert.True(t, update.handleChanged)
	assert.Equal(t, "new", a.sessionID)
	assert.Empty(t, a.sessionFile)
	assert.Equal(t, "new", a.sessionIdentityLocked())
	// A reply for the SAME session that adds a path adopts it without replacing session identity.
	update = a.applyPiSessionIdentityLocked("new", "/project/new.jsonl")
	assert.True(t, update.changed())
	assert.False(t, update.sessionChanged)
	assert.True(t, update.handleChanged)
	assert.Equal(t, "/project/new.jsonl", a.sessionFile)
	// A reply that states a path alone adopts it and keeps the id.
	update = a.applyPiSessionIdentityLocked("", "/project/newer.jsonl")
	assert.True(t, update.changed())
	assert.False(t, update.sessionChanged)
	assert.True(t, update.handleChanged)
	assert.Equal(t, "new", a.sessionID)
	assert.Equal(t, "/project/newer.jsonl", a.sessionFile)
	// A reply that repeats what the agent holds changes nothing.
	assert.False(t, a.applyPiSessionIdentityLocked("new", "/project/newer.jsonl").changed())
	assert.Equal(t, "/project/newer.jsonl", a.sessionFile)
}

func TestPiClearContextRereadsTheExtensionCatalog(t *testing.T) {
	t.Parallel()
	rig := newPiTestRig(t, agent.NewProviderServices(&agenttest.Sink{}))
	rig.setResponder(func(req piRecordedRequest) (json.RawMessage, bool, string) {
		switch req.Type {
		case CommandNewSession:
			return json.RawMessage(`{"cancelled":false}`), true, ""
		case CommandGetState:
			return json.RawMessage(`{"sessionId":"new-sess","sessionFile":"/tmp/pi-new.jsonl"}`), true, ""
		case CommandGetCommands:
			return json.RawMessage(`{"commands":[{"name":"goal-pause","source":"extension"}]}`), true, ""
		}
		return nil, true, ""
	})
	_, err := rig.agent.ClearContext("")
	require.NoError(t, err)
	// The replacement session can load a different extension set, so goal control
	// follows the session rather than the process.
	require.Eventually(t, func() bool {
		return len(rig.agent.SupportedGoalActions()) == 1
	}, time.Second, time.Millisecond)
	assert.Equal(t, []agent.GoalAction{agent.GoalActionPause}, rig.agent.SupportedGoalActions())
}

func TestPiPrepareInputEdgeCases(t *testing.T) {
	t.Parallel()

	t.Run("SteerInput when idle returns ErrNoActiveTurn", func(t *testing.T) {
		t.Parallel()
		rig := newPiTestRig(t, agenttest.Nop())
		_, err := rig.agent.SteerInput(agent.SteerRequest{Content: "steer while idle", InputID: "in-1", AttemptID: "att-1"})
		assert.ErrorIs(t, err, agent.ErrNoActiveTurn)
		assert.Empty(t, rig.requests())
	})

	t.Run("SendInput when idle but replyPending is set returns ErrAgentBusy", func(t *testing.T) {
		t.Parallel()
		rig := newPiTestRig(t, agenttest.Nop())
		rig.agent.replyPending = agent.NativeInputReceipt{SessionID: rig.agent.sessionFile, InputID: "pending-1", TurnID: "pending-1"}
		_, err := rig.agent.SendInput(agent.Input{Text: "blocked by pending"})
		assert.ErrorIs(t, err, agent.ErrAgentBusy)
		assert.Empty(t, rig.requests())
	})

	t.Run("SendInput when idle but replyRun is set returns ErrAgentBusy", func(t *testing.T) {
		t.Parallel()
		rig := newPiTestRig(t, agenttest.Nop())
		rig.agent.replyRun = newPiReplyRun(agent.NativeInputReceipt{SessionID: rig.agent.sessionFile, InputID: "run-1", TurnID: "run-1"}, true)
		_, err := rig.agent.SendInput(agent.Input{Text: "blocked by replyRun"})
		assert.ErrorIs(t, err, agent.ErrAgentBusy)
		assert.Empty(t, rig.requests())
	})

	t.Run("SendInput with empty sessionID uses detached command handling", func(t *testing.T) {
		t.Parallel()

		t.Run("error calls handlePiPromptFailure", func(t *testing.T) {
			t.Parallel()
			sink := &agenttest.Sink{}
			rig := newPiTestRig(t, agent.NewProviderServices(sink))
			rig.agent.sessionFile = ""
			rig.agent.sessionID = ""
			rig.setResponder(func(piRecordedRequest) (json.RawMessage, bool, string) {
				return nil, false, "detached prompt refused"
			})
			delivery, err := rig.agent.SendInput(agent.Input{Text: "hello"})
			require.NoError(t, err)
			assert.Empty(t, delivery.Receipt)
			require.Eventually(t, func() bool {
				active, published := sink.LastTurnActive()
				return published && !active && len(sink.LeapMuxNotifications()) == 1
			}, 30*time.Second, time.Millisecond)
			assert.Contains(t, sink.LeapMuxNotifications()[0]["error"], "detached prompt refused")
		})

		t.Run("handled publishes idle turn without error", func(t *testing.T) {
			t.Parallel()
			sink := &agenttest.Sink{}
			rig := newPiTestRig(t, agent.NewProviderServices(sink))
			rig.agent.sessionFile = ""
			rig.agent.sessionID = ""
			rig.setResponder(func(piRecordedRequest) (json.RawMessage, bool, string) {
				return json.RawMessage(`{"disposition":"handled"}`), true, ""
			})
			delivery, err := rig.agent.SendInput(agent.Input{Text: "handled"})
			require.NoError(t, err)
			assert.Empty(t, delivery.Receipt)
			require.Eventually(t, func() bool {
				active, published := sink.LastTurnActive()
				return published && !active
			}, 30*time.Second, time.Millisecond)
			assert.Empty(t, sink.LeapMuxNotifications())
		})

		for _, disposition := range []string{"started", "queued"} {
			t.Run(disposition+" publishes neither turn active nor error", func(t *testing.T) {
				t.Parallel()
				sink := &agenttest.Sink{}
				rig := newPiTestRig(t, agent.NewProviderServices(sink))
				rig.agent.sessionFile = ""
				rig.agent.sessionID = ""
				rig.setResponder(func(req piRecordedRequest) (json.RawMessage, bool, string) {
					if req.Type == CommandPrompt {
						return json.RawMessage(`{"disposition":"` + disposition + `"}`), true, ""
					}
					return json.RawMessage(`{}`), true, ""
				})
				delivery, err := rig.agent.SendInput(agent.Input{Text: "detached " + disposition})
				require.NoError(t, err)
				assert.Empty(t, delivery.Receipt)
				// A synchronous sentinel over the same pipe guarantees the prompt response was delivered.
				_, err = rig.agent.sendPiCommand(CommandGetState, nil, time.Second)
				require.NoError(t, err)
				assert.Empty(t, sink.TurnActives())
				assert.Empty(t, sink.LeapMuxNotifications())
			})
		}
	})

	t.Run("identifiedSteer falls back to legacy steer when preconditions are missing", func(t *testing.T) {
		t.Parallel()
		for _, tc := range []struct {
			name        string
			bridgeReady bool
			sessionFile string
			req         agent.SteerRequest
		}{
			{
				name: "bridge not ready", bridgeReady: false, sessionFile: "sess",
				req: agent.SteerRequest{Content: "guide", InputID: "in-1", AttemptID: "att-1"},
			},
			{
				name: "empty sessionID", bridgeReady: true, sessionFile: "",
				req: agent.SteerRequest{Content: "guide", InputID: "in-1", AttemptID: "att-1"},
			},
			{
				name: "empty InputID", bridgeReady: true, sessionFile: "sess",
				req: agent.SteerRequest{Content: "guide", InputID: "", AttemptID: "att-1"},
			},
			{
				name: "empty AttemptID", bridgeReady: true, sessionFile: "sess",
				req: agent.SteerRequest{Content: "guide", InputID: "in-1", AttemptID: ""},
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				sink := &agenttest.Sink{}
				rig := newPiTestRig(t, agent.NewProviderServices(sink))
				rig.agent.currentTurnActive = true
				rig.agent.sessionFile = tc.sessionFile
				rig.agent.sessionID = ""
				rig.agent.steerBridgeReady = tc.bridgeReady
				rig.agent.steerBridge = &piSteerBridge{Prefix: "leapmux-steer:nonce:", IDLength: 48}
				rig.setResponder(func(piRecordedRequest) (json.RawMessage, bool, string) {
					return json.RawMessage(`{"disposition":"queued"}`), true, ""
				})
				_, err := rig.agent.SteerInput(tc.req)
				require.NoError(t, err)

				reqs := rig.requests()
				require.Len(t, reqs, 1)
				assert.Equal(t, "guide", reqs[0].Payload["message"], "legacy fallback must send unprefixed text")
				assert.Equal(t, StreamingBehaviorSteer, reqs[0].Payload["streamingBehavior"])

				rig.agent.Mu.Lock()
				assert.Empty(t, rig.agent.identifiedSteers)
				rig.agent.Mu.Unlock()

				rig.agent.HandleOutput([]byte(`{"type":"message_end","message":{"role":"user","content":"guide"}}`))
				assert.Equal(t, []agenttest.SteerEchoReport{{Outcome: agent.SteerOutcomeEchoed, Count: 1}}, sink.SteerEchoReports())
			})
		}
	})
}

func TestPiPromptPayloadAttachments(t *testing.T) {
	t.Parallel()

	textAtt := &leapmuxv1.Attachment{Filename: "note.txt", MimeType: "text/plain", Data: []byte("hello text")}

	t.Run("text attachment with non-empty content appends separator", func(t *testing.T) {
		t.Parallel()
		payload, text := piPromptPayload("Read this:", agent.ClassifyAttachments([]*leapmuxv1.Attachment{textAtt}), false)
		assert.True(t, strings.HasPrefix(text, "Read this:\n\n"))
		assert.Contains(t, text, "hello text")
		assert.Equal(t, text, payload["message"])
		assert.NotContains(t, payload, "images")
		assert.Equal(t, StreamingBehaviorFollowUp, payload["streamingBehavior"])
	})

	t.Run("text attachment with empty content has no leading separator", func(t *testing.T) {
		t.Parallel()
		payload, text := piPromptPayload("", agent.ClassifyAttachments([]*leapmuxv1.Attachment{textAtt}), true)
		assert.False(t, strings.HasPrefix(text, "\n"))
		assert.Contains(t, text, "hello text")
		assert.Equal(t, text, payload["message"])
		assert.NotContains(t, payload, "images")
		assert.Equal(t, StreamingBehaviorSteer, payload["streamingBehavior"])
	})

	t.Run("pdf binary and audio attachments are omitted", func(t *testing.T) {
		t.Parallel()
		unsupported := []*leapmuxv1.Attachment{
			{Filename: "doc.pdf", MimeType: "application/pdf", Data: []byte("%PDF-1.7")},
			{Filename: "blob.bin", MimeType: "application/octet-stream", Data: []byte{0x00, 0xff}},
			{Filename: "clip.mp3", MimeType: "audio/mpeg", Data: []byte("ID3")},
		}
		payload, text := piPromptPayload("keep only text", agent.ClassifyAttachments(unsupported), false)
		assert.Equal(t, "keep only text", text)
		assert.Equal(t, "keep only text", payload["message"])
		assert.NotContains(t, payload, "images")
	})

	t.Run("argument-free skill command inserts space before text attachment separator", func(t *testing.T) {
		t.Parallel()
		payload, text := piPromptPayload("/skill:review", agent.ClassifyAttachments([]*leapmuxv1.Attachment{textAtt}), false)
		assert.True(t, strings.HasPrefix(text, "/skill:review \n\n"), "got %q", text)
		assert.Contains(t, text, "hello text")
		assert.Equal(t, text, payload["message"])
	})

	t.Run("image-only attachment with empty content sends empty message and images array", func(t *testing.T) {
		t.Parallel()
		imgBytes := []byte("\x89PNGimage")
		imgAtt := &leapmuxv1.Attachment{Filename: "shot.png", MimeType: "image/png", Data: imgBytes}
		payload, text := piPromptPayload("", agent.ClassifyAttachments([]*leapmuxv1.Attachment{imgAtt}), false)
		assert.Empty(t, text)
		assert.Equal(t, "", payload["message"])
		images, ok := payload["images"].([]map[string]any)
		require.True(t, ok)
		require.Len(t, images, 1)
		assert.Equal(t, map[string]any{
			"type":     "image",
			"data":     base64.StdEncoding.EncodeToString(imgBytes),
			"mimeType": "image/png",
		}, images[0])
	})
}

func TestPiCompactAndExtensionCommandLifecycle(t *testing.T) {
	t.Parallel()

	t.Run("preparePiCompact write error does not publish turn active", func(t *testing.T) {
		t.Parallel()
		sink := &agenttest.Sink{}
		a := newPiAgentWithSink(agent.NewProviderServices(sink))
		writeErr := errors.New("stdin broken")
		setPiInterruptWriter(a, func([]byte) (int, error) { return 0, writeErr })
		_, err := a.SendInput(agent.Input{Text: "/compact"})
		require.ErrorIs(t, err, writeErr)
		assert.Empty(t, sink.TurnActives())
	})

	t.Run("preparePiCompact success publishes idle turn", func(t *testing.T) {
		t.Parallel()
		sink := &agenttest.Sink{}
		rig := newPiTestRig(t, agent.NewProviderServices(sink))
		rig.setResponder(func(req piRecordedRequest) (json.RawMessage, bool, string) {
			assert.Equal(t, CommandCompact, req.Type)
			return json.RawMessage(`{}`), true, ""
		})
		_, err := rig.agent.SendInput(agent.Input{Text: "/compact"})
		require.NoError(t, err)
		assert.Equal(t, []bool{false}, sink.TurnActives())
	})

	t.Run("preparePiExtensionCommand write error does not publish turn active", func(t *testing.T) {
		t.Parallel()
		sink := &agenttest.Sink{}
		a := newPiAgentWithSink(agent.NewProviderServices(sink))
		a.extensionCommands = map[string]bool{"local": true}
		writeErr := errors.New("stdin broken")
		setPiInterruptWriter(a, func([]byte) (int, error) { return 0, writeErr })
		_, err := a.SendInput(agent.Input{Text: "/local"})
		require.ErrorIs(t, err, writeErr)
		assert.Empty(t, sink.TurnActives())
	})

	t.Run("preparePiExtensionCommand wait error publishes idle turn and returns error", func(t *testing.T) {
		t.Parallel()
		sink := &agenttest.Sink{}
		rig := newPiTestRig(t, agent.NewProviderServices(sink))
		rig.agent.extensionCommands = map[string]bool{"local": true}
		rig.setResponder(func(req piRecordedRequest) (json.RawMessage, bool, string) {
			assert.Equal(t, CommandPrompt, req.Type)
			return nil, false, "extension failed"
		})
		_, err := rig.agent.SendInput(agent.Input{Text: "/local"})
		require.ErrorContains(t, err, "extension failed")
		assert.Equal(t, []bool{false}, sink.TurnActives())
	})
}

func TestPiSessionStatsHandleUpdatePreservesOpenSpans(t *testing.T) {
	t.Parallel()
	sink := &agenttest.Sink{}
	a := newPiAgentWithSink(agent.NewProviderServices(sink))
	a.Mu.Lock()
	a.sessionID = "session-1"
	a.sessionFile = "/sessions/session-1.jsonl"
	a.Mu.Unlock()
	sink.UpdateSessionID("session-1")
	sink.UpdateSessionHandle("/sessions/session-1.jsonl")
	sink.OpenSpan("tool-1", "")

	// Same sessionID with a relocated sessionFile updates resumeHandle and preserves open tool spans.
	_, applied := a.applyPiSessionStats(piSessionStats{
		SessionID:   "session-1",
		SessionFile: "/sessions/moved-session-1.jsonl",
	}, 0, "session-1")
	require.True(t, applied)
	assert.Equal(t, "session-1", sink.LastSessionID())
	assert.Equal(t, "/sessions/moved-session-1.jsonl", sink.LastResumeHandle())
	require.NoError(t, sink.PersistMessage(leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT, agent.MessageContent{Original: []byte(`{"probe":1}`)}, agent.SpanInfo{}))
	msgs := sink.Messages()
	require.Len(t, msgs, 1)
	assert.Equal(t, []agenttest.SpanOpen{{SpanID: "tool-1"}}, msgs[0].SpansOpenAtPersist)

	// New sessionID replaces the session and resets open tool spans.
	_, applied = a.applyPiSessionStats(piSessionStats{
		SessionID:   "session-2",
		SessionFile: "/sessions/session-2.jsonl",
	}, 0, "session-1")
	require.True(t, applied)
	assert.Equal(t, "session-2", sink.LastSessionID())
	assert.Equal(t, "/sessions/session-2.jsonl", sink.LastResumeHandle())
	require.NoError(t, sink.PersistMessage(leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT, agent.MessageContent{Original: []byte(`{"probe":2}`)}, agent.SpanInfo{}))
	msgs = sink.Messages()
	require.Len(t, msgs, 2)
	assert.Empty(t, msgs[1].SpansOpenAtPersist)
}

func TestPDFPathDelivery(t *testing.T) {
	t.Parallel()
	for _, entry := range []string{"send", "legacy", "identified"} {
		for _, mixed := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/mixed=%t", entry, mixed), func(t *testing.T) {
				t.Parallel()
				sink := &agenttest.Sink{}
				rig := newPiTestRig(t, agent.NewProviderServices(sink))
				a := rig.agent
				a.workingDir = t.TempDir()
				a.sessionFile = "session"
				a.extensionCommands = map[string]bool{"local": true}
				a.currentTurnActive = entry != "send"
				a.steerBridgeReady = entry == "identified"
				a.steerBridge = &piSteerBridge{Prefix: "leapmux-steer:nonce:", IDLength: 48}
				observed := make(chan error, 1)
				rig.setResponder(func(req piRecordedRequest) (json.RawMessage, bool, string) {
					text, _ := req.Payload["message"].(string)
					observed <- agenttest.CheckPDFPrompt(a.workingDir, text)
					return json.RawMessage(`{"disposition":"started"}`), true, ""
				})
				send := func(text string, files []*leapmuxv1.Attachment) error {
					var receipt agent.InputDelivery
					var err error
					if entry == "send" {
						receipt, err = a.SendInputForSession("session", agent.Input{Text: text, Attachments: files})
					} else {
						receipt, err = a.SteerInput(agent.SteerRequest{Content: text, Attachments: files, InputID: "in", AttemptID: "att"})
					}
					if err != nil {
						assert.Empty(t, receipt)
						assert.Empty(t, rig.requests())
						a.Mu.Lock()
						assert.Empty(t, a.identifiedSteers)
						assert.Empty(t, a.replyPending)
						assert.Nil(t, a.replyRun)
						a.Mu.Unlock()
						assert.Empty(t, a.steers.Pending())
						assert.Empty(t, sink.SteerResolutions())
						assert.Empty(t, sink.SteerEchoReports())
					}
					return err
				}
				pdf := []*leapmuxv1.Attachment{agenttest.PDFAttachment()}
				_, err := a.SendInputForSession("stale", agent.Input{Text: "", Attachments: pdf})
				require.ErrorIs(t, err, agent.ErrInputSessionChanged)
				for _, command := range []string{"/local", "/local arg"} {
					require.ErrorContains(t, send(command, pdf), "paper.PDF")
					assert.NoDirExists(t, filepath.Join(a.workingDir, ".leapmux"))
				}
				agenttest.PDFDispatch(t, a.workingDir, mixed, send)
				require.NoError(t, <-observed)
				require.Len(t, rig.requests(), 1)
				text := rig.requests()[0].Payload["message"].(string)

				assert.Equal(t, mixed, strings.Contains(text, "KEEP_TEXT"))
				assert.Equal(t, entry == "identified", strings.HasPrefix(text, a.steerBridge.Prefix))
				if entry == "send" {
					return
				}

				emitUserEcho := func(text, nativeID string) {
					message := map[string]any{
						"role":    "user",
						"content": []map[string]string{{"type": "text", "text": text}},
					}
					if nativeID != "" {
						message[piSteerMessageIDField] = nativeID
					}
					frame, err := json.Marshal(map[string]any{"type": "message_end", "message": message})
					require.NoError(t, err)
					a.HandleOutput(frame)
				}
				require.Empty(t, sink.SteerResolutions())
				require.Empty(t, sink.SteerEchoReports(), "the response alone does not resolve the steer")
				if entry == "legacy" {
					require.Len(t, a.steers.Pending(), 1)
					emitUserEcho("different text", "")
					require.Empty(t, sink.SteerEchoReports())
					emitUserEcho(text, "")
					assert.Equal(t, []agenttest.SteerEchoReport{{Outcome: agent.SteerOutcomeEchoed, Count: 1}}, sink.SteerEchoReports())
					assert.Empty(t, a.steers.Pending())
					assert.Empty(t, sink.SteerResolutions())
				} else {
					marker, echoText, found := strings.Cut(text, "\n")
					require.True(t, found)
					nativeID := strings.TrimPrefix(marker, a.steerBridge.Prefix)
					require.Len(t, nativeID, a.steerBridge.IDLength)
					emitUserEcho(echoText, "another-native-input-id")
					require.Empty(t, sink.SteerResolutions())
					emitUserEcho(echoText, nativeID)
					assert.Equal(t, []agent.SteerResolution{{
						InputID: "in", AttemptID: "att", Outcome: agent.SteerOutcomeEchoed,
						Receipt: agent.NativeInputReceipt{SessionID: "session", InputID: nativeID, TurnID: nativeID},
					}}, sink.SteerResolutions())
					a.Mu.Lock()
					assert.Empty(t, a.identifiedSteers)
					a.Mu.Unlock()
					assert.Empty(t, sink.SteerEchoReports())
				}
				assert.Empty(t, sink.Messages(), "the provider must leave user row ownership with the Worker")
			})
		}
	}
}

func TestPDFSteerRequiresOriginalTurn(t *testing.T) {
	t.Parallel()
	for _, identify := range []bool{false, true} {
		for _, replacement := range []bool{false, true} {
			t.Run(fmt.Sprintf("identify=%t/replacement=%t", identify, replacement), func(t *testing.T) {
				t.Parallel()
				sink := &agenttest.Sink{}
				rig := newPiTestRig(t, agent.NewProviderServices(sink))
				a := rig.agent
				a.workingDir = testutil.NewGitRepo(t)
				a.steerBridgeReady = identify
				a.steerBridge = &piSteerBridge{Prefix: "leapmux-steer:nonce:", IDLength: 48}
				rig.setResponder(func(piRecordedRequest) (json.RawMessage, bool, string) {
					return json.RawMessage(`{"disposition":"queued"}`), true, ""
				})
				a.HandleOutput([]byte(`{"type":"agent_start"}`))
				request := agent.SteerRequest{Attachments: []*leapmuxv1.Attachment{agenttest.PDFAttachment()}, InputID: "in", AttemptID: "att"}
				t.Cleanup(uploads.BeforeUploadReturnsForTest(a.workingDir, func() {
					a.HandleOutput([]byte(`{"type":"agent_settled"}`))
					if replacement {
						a.HandleOutput([]byte(`{"type":"agent_start"}`))
					}
				}))
				delivery, err := a.SteerInput(request)
				assert.ErrorIs(t, err, agent.ErrNoActiveTurn)
				assert.Empty(t, delivery.Receipt)
				assert.NotContains(t, piRequestTypes(rig.requests()), CommandPrompt)
				a.Mu.Lock()
				assert.Empty(t, a.identifiedSteers)
				a.Mu.Unlock()
				assert.Empty(t, a.steers.Pending())
				assert.Empty(t, sink.SteerResolutions())
				assert.Empty(t, sink.SteerEchoReports())
			})
		}
	}
}

func TestPDFSendRequiresUnchangedTurn(t *testing.T) {
	t.Parallel()
	rig := newPiTestRig(t, agent.NewProviderServices(&agenttest.Sink{}))
	a := rig.agent
	a.workingDir = testutil.NewGitRepo(t)
	pdf := []*leapmuxv1.Attachment{agenttest.PDFAttachment()}
	t.Cleanup(uploads.BeforeUploadReturnsForTest(a.workingDir, func() {
		a.HandleOutput([]byte(`{"type":"agent_start"}`))
		a.HandleOutput([]byte(`{"type":"agent_settled"}`))
	}))
	delivery, err := a.SendInput(agent.Input{Text: "", Attachments: pdf})
	assert.ErrorIs(t, err, agent.ErrAgentBusy)
	assert.Empty(t, delivery.Receipt)
	assert.NotContains(t, piRequestTypes(rig.requests()), CommandPrompt)
}

func TestPDFInputRejectsExtensionRegisteredDuringUpload(t *testing.T) {
	t.Parallel()
	for _, steer := range []bool{false, true} {
		for _, command := range []string{"/local", "/local arg"} {
			t.Run(fmt.Sprintf("steer=%t/%s", steer, command), func(t *testing.T) {
				t.Parallel()
				rig := newPiTestRig(t, agent.NewProviderServices(&agenttest.Sink{}))
				a := rig.agent
				a.workingDir = testutil.NewGitRepo(t)
				a.currentTurnActive = steer
				a.sessionFile = "session"
				rig.setResponder(func(piRecordedRequest) (json.RawMessage, bool, string) {
					return json.RawMessage(`{"disposition":"handled"}`), true, ""
				})
				t.Cleanup(uploads.BeforeUploadReturnsForTest(a.workingDir, func() {
					a.Mu.Lock()
					a.extensionCommands = map[string]bool{"local": true}
					a.Mu.Unlock()
				}))
				files := []*leapmuxv1.Attachment{agenttest.PDFAttachment()}
				var err error
				if steer {
					_, err = a.SteerInput(agent.SteerRequest{Content: command, Attachments: files})
				} else {
					_, err = a.SendInput(agent.Input{Text: command, Attachments: files})
				}
				assert.ErrorContains(t, err, "paper.PDF")
				assert.Empty(t, rig.requests())
				assert.Empty(t, a.steers.Pending())
			})
		}
	}
}

func TestPDFUploadReleasesSessionMuAndRechecksStop(t *testing.T) {
	t.Parallel()

	t.Run("releases sessionMu during PDF upload", func(t *testing.T) {
		t.Parallel()
		rig := newPiTestRig(t, agent.NewProviderServices(&agenttest.Sink{}))
		a := rig.agent
		a.workingDir = t.TempDir()
		a.sessionFile = "session"
		rig.setResponder(func(piRecordedRequest) (json.RawMessage, bool, string) {
			return json.RawMessage(`{"disposition":"started"}`), true, ""
		})
		lockedDuringUpload := true
		t.Cleanup(uploads.BeforeUploadReturnsForTest(a.workingDir, func() {
			if a.sessionMu.TryLock() {
				lockedDuringUpload = false
				a.sessionMu.Unlock()
			}
		}))
		_, err := a.SendInput(agent.Input{Text: "Read.", Attachments: []*leapmuxv1.Attachment{agenttest.PDFAttachment()}})
		require.NoError(t, err)
		assert.False(t, lockedDuringUpload, "PDF upload must not hold sessionMu")
	})

	t.Run("stop during PDF upload does not mask as ErrInputSessionChanged", func(t *testing.T) {
		t.Parallel()
		rig := newPiTestRig(t, agent.NewProviderServices(&agenttest.Sink{}))
		a := rig.agent
		a.workingDir = t.TempDir()
		a.sessionFile = "session-1"
		t.Cleanup(uploads.BeforeUploadReturnsForTest(a.workingDir, func() {
			a.SetStoppedForTest(true)
			a.Mu.Lock()
			a.sessionFile = ""
			a.Mu.Unlock()
		}))
		_, err := a.SendInput(agent.Input{Text: "Read.", Attachments: []*leapmuxv1.Attachment{agenttest.PDFAttachment()}})
		require.ErrorContains(t, err, "agent is stopped")
		assert.NotErrorIs(t, err, agent.ErrInputSessionChanged)
	})
}

func TestPiExtensionCommandRejectsAllAttachments(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		file *leapmuxv1.Attachment
	}{
		{name: "text", file: &leapmuxv1.Attachment{Filename: "note.txt", MimeType: "text/plain", Data: []byte("hello")}},
		{name: "image", file: &leapmuxv1.Attachment{Filename: "shot.png", MimeType: "image/png", Data: []byte{0x89, 'P', 'N', 'G'}}},
		{name: "pdf", file: agenttest.PDFAttachment()},
	} {
		for _, command := range []string{"/local", "/local arg"} {
			t.Run(tc.name+"/"+command, func(t *testing.T) {
				t.Parallel()
				rig := newPiTestRig(t, agent.NewProviderServices(&agenttest.Sink{}))
				a := rig.agent
				a.workingDir = t.TempDir()
				a.extensionCommands = map[string]bool{"local": true}
				_, err := a.SendInput(agent.Input{Text: command, Attachments: []*leapmuxv1.Attachment{tc.file}})
				require.ErrorContains(t, err, tc.file.GetFilename())
				assert.Empty(t, rig.requests())
				assert.NoDirExists(t, filepath.Join(a.workingDir, ".leapmux"))
			})
		}
	}
}
