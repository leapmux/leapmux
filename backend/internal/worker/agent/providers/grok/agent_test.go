package grok

import (
	"encoding/json"
	"testing"
	"time"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/acp"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/acp/acptest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// grokTestSession is the session id that the test peer attaches.
const grokTestSession = "session-1"

// newGrokAgent builds a Grok agent over a fake peer that answers each request
// through respond, with Grok's own hooks and a recording sink.
func newGrokAgent(t *testing.T, opts agent.Options, respond func(agenttest.RecordedRequest) agenttest.RPCReply) (*Agent, *agenttest.ControlSink, func() []agenttest.RecordedRequest) {
	t.Helper()
	if respond == nil {
		respond = func(agenttest.RecordedRequest) agenttest.RPCReply {
			return agenttest.RPCReply{Result: json.RawMessage(`{}`)}
		}
	}
	a, requests := acptest.NewAgentForRPCWithRequestResponder(t,
		func() *Agent { return &Agent{} },
		func(a *Agent) *acp.Base { return &a.Base },
		respond,
	)
	sink := &agenttest.ControlSink{}
	services := agent.NewProviderServices(sink)
	services.UpdateSessionID(grokTestSession)
	a.SetSinkForTest(services)
	*a.HooksForTest() = a.configure(opts)
	return a, sink, requests
}

// openingSession answers session/new with sessionID and every other request
// with `{}`, so a test can clear the context.
func openingSession(sessionID string) func(agenttest.RecordedRequest) agenttest.RPCReply {
	return func(request agenttest.RecordedRequest) agenttest.RPCReply {
		if request.Method == acp.MethodSessionNew {
			return agenttest.RPCReply{Result: json.RawMessage(`{"sessionId":"` + sessionID + `"}`)}
		}
		return agenttest.RPCReply{Result: json.RawMessage(`{}`)}
	}
}

// sessionIDs returns the sessionId of each recorded request.
func sessionIDs(requests []agenttest.RecordedRequest) []string {
	var out []string
	for _, request := range requests {
		sessionID, _ := request.Params["sessionId"].(string)
		out = append(out, sessionID)
	}
	return out
}

// frame encodes one JSON-RPC message that the agent reads.
func frame(t *testing.T, message map[string]any) []byte {
	t.Helper()
	message["jsonrpc"] = "2.0"
	data, err := json.Marshal(message)
	require.NoError(t, err)
	return data
}

// notification encodes one Grok session notification.
func notification(t *testing.T, sessionID string, update map[string]any) []byte {
	t.Helper()
	return frame(t, map[string]any{
		"method": "_x.ai/session_notification",
		"params": map[string]any{"sessionId": sessionID, "update": update},
	})
}

// sessionUpdate encodes one standard ACP session update.
func sessionUpdate(t *testing.T, sessionID string, update map[string]any) []byte {
	t.Helper()
	return frame(t, map[string]any{
		"method": "session/update",
		"params": map[string]any{"sessionId": sessionID, "update": update},
	})
}

// syncPeer returns once the peer recorded every line that the agent wrote
// before the call. The peer reads the lines in order and answers this request
// only after it recorded each line before it, so a test that asserts that a
// line is ABSENT does not pass only because the peer did not read it yet.
func syncPeer(t *testing.T, a *Agent) {
	t.Helper()
	_, err := a.SendRequest("test/sync", nil, 30*time.Second)
	require.NoError(t, err)
}

// requestsFor returns the recorded requests of one method.
func requestsFor(requests []agenttest.RecordedRequest, method string) []agenttest.RecordedRequest {
	var out []agenttest.RecordedRequest
	for _, request := range requests {
		if request.Method == method {
			out = append(out, request)
		}
	}
	return out
}

func TestGrokSteerInputSendsAnInterjection(t *testing.T) {
	t.Parallel()
	a, _, requests := newGrokAgent(t, agent.Options{}, nil)
	a.SetPromptActiveForTest(true)

	require.NoError(t, agenttest.SteerInput(a, agent.SteerRequest{Content: "also mention bananas"}))
	syncPeer(t, a)

	sent := requestsFor(requests(), grokInterjectMethod)
	require.Len(t, sent, 1)
	params := sent[0].Params
	assert.Equal(t, grokTestSession, params["sessionId"])
	assert.Equal(t, "also mention bananas", params["text"])
	assert.NotEmpty(t, params["interjectionId"], "each steer carries its own id")
	assert.NotContains(t, params, "content", "a text steer needs no content blocks")
}

// pngAttachment is a small image that the steer can carry as an image block.
func pngAttachment() *leapmuxv1.Attachment {
	return &leapmuxv1.Attachment{Filename: "shot.png", MimeType: "image/png", Data: []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}}
}

func TestGrokSteerInputCarriesAnImageAsAContentBlock(t *testing.T) {
	t.Parallel()
	a, _, requests := newGrokAgent(t, agent.Options{}, nil)
	a.SetPromptActiveForTest(true)

	require.NoError(t, agenttest.SteerInput(a, agent.SteerRequest{Content: "look at this", Attachments: []*leapmuxv1.Attachment{pngAttachment()}}))
	syncPeer(t, a)

	sent := requestsFor(requests(), grokInterjectMethod)
	require.Len(t, sent, 1)
	assert.Equal(t, "look at this", sent[0].Params["text"])
	blocks, ok := sent[0].Params["content"].([]any)
	require.True(t, ok, "the steer states its blocks")
	require.Len(t, blocks, 2)
	assert.Equal(t, map[string]any{"type": "text", "text": "look at this"}, blocks[0])
	assert.Equal(t, "image", blocks[1].(map[string]any)["type"])
}

// Grok's interjection reads its text and its image blocks, and nothing else.
// A text attachment therefore rides inside the text, where the model reads it.
// As a `resource` block, Grok answered `queued` and the model never saw the
// file.
func TestGrokSteerInputInlinesATextAttachment(t *testing.T) {
	t.Parallel()
	a, _, requests := newGrokAgent(t, agent.Options{}, nil)
	a.SetPromptActiveForTest(true)

	require.NoError(t, agenttest.SteerInput(a, agent.SteerRequest{Content: "see the log", Attachments: []*leapmuxv1.Attachment{
		{Filename: "build.log", MimeType: "text/plain", Data: []byte("error: boom\n")},
		pngAttachment(),
	}}))
	syncPeer(t, a)

	sent := requestsFor(requests(), grokInterjectMethod)
	require.Len(t, sent, 1)
	want := "see the log\n\n" +
		"<attached-file name=\"build.log\" mime-type=\"text/plain\">\nerror: boom\n</attached-file>"
	assert.Equal(t, want, sent[0].Params["text"])
	blocks, ok := sent[0].Params["content"].([]any)
	require.True(t, ok)
	var types []string
	for _, block := range blocks {
		types = append(types, block.(map[string]any)["type"].(string))
	}
	assert.Equal(t, []string{"text", "image"}, types, "no block that Grok cannot read")
	assert.Equal(t, want, blocks[0].(map[string]any)["text"], "the text block, which Grok prefers, carries the file too")
}

func TestGrokSteerInputWithOnlyATextAttachmentNeedsNoBlocks(t *testing.T) {
	t.Parallel()
	a, _, requests := newGrokAgent(t, agent.Options{}, nil)
	a.SetPromptActiveForTest(true)

	require.NoError(t, agenttest.SteerInput(a, agent.SteerRequest{Content: "", Attachments: []*leapmuxv1.Attachment{{Filename: "notes.md", MimeType: "text/markdown", Data: []byte("# Notes")}}}))
	syncPeer(t, a)

	sent := requestsFor(requests(), grokInterjectMethod)
	require.Len(t, sent, 1)
	assert.Equal(t, "<attached-file name=\"notes.md\" mime-type=\"text/markdown\">\n# Notes\n</attached-file>", sent[0].Params["text"])
	assert.NotContains(t, sent[0].Params, "content")
}

// The agent refuses an attachment that Grok's interjection cannot read in
// either form as an unsupported steer, and the steer sends nothing. The queue
// then sends the input as the next turn, whose prompt carries the file as a
// resource that Grok reads.
func TestGrokSteerInputRefusesAnAttachmentThatTheInterjectionCannotCarry(t *testing.T) {
	t.Parallel()
	for name, attachment := range map[string]*leapmuxv1.Attachment{
		"pdf":    {Filename: "spec.pdf", MimeType: "application/pdf", Data: []byte("%PDF-1.7")},
		"binary": {Filename: "blob.bin", MimeType: "application/octet-stream", Data: []byte{0x00, 0xff, 0x10}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			a, _, requests := newGrokAgent(t, agent.Options{}, nil)
			a.SetPromptActiveForTest(true)

			err := agenttest.SteerInput(a, agent.SteerRequest{Content: "read this", Attachments: []*leapmuxv1.Attachment{pngAttachment(), attachment}})

			require.ErrorIs(t, err, agent.ErrSteeringUnsupported, "the queue keeps the input and sends it as the next turn")
			assert.Contains(t, err.Error(), attachment.Filename)
			assert.NotErrorIs(t, err, agent.ErrNoActiveTurn, "the turn still runs")
			syncPeer(t, a)
			assert.Empty(t, requestsFor(requests(), grokInterjectMethod), "a steer that loses a file is not sent")
		})
	}
}

func TestGrokSteerInputRefusesAnIdleSession(t *testing.T) {
	t.Parallel()
	a, _, requests := newGrokAgent(t, agent.Options{}, nil)

	assert.ErrorIs(t, agenttest.SteerInput(a, agent.SteerRequest{Content: "late"}), agent.ErrNoActiveTurn)
	syncPeer(t, a)
	assert.Empty(t, requestsFor(requests(), grokInterjectMethod), "nothing reaches Grok when no turn runs")
}

func TestGrokSteerInputMapsAnEndedTurn(t *testing.T) {
	t.Parallel()
	a, _, _ := newGrokAgent(t, agent.Options{}, func(req agenttest.RecordedRequest) agenttest.RPCReply {
		if req.Method == grokInterjectMethod {
			return agenttest.RPCReply{Error: json.RawMessage(`{"code":-32602,"message":"no active turn"}`)}
		}
		return agenttest.RPCReply{Result: json.RawMessage(`{}`)}
	})
	a.SetPromptActiveForTest(true)

	assert.ErrorIs(t, agenttest.SteerInput(a, agent.SteerRequest{Content: "late"}), agent.ErrNoActiveTurn)
}

func TestGrokSteerInputReportsAnotherFailure(t *testing.T) {
	t.Parallel()
	a, _, _ := newGrokAgent(t, agent.Options{}, func(req agenttest.RecordedRequest) agenttest.RPCReply {
		if req.Method == grokInterjectMethod {
			return agenttest.RPCReply{Error: json.RawMessage(`{"code":-32603,"message":"boom"}`)}
		}
		return agenttest.RPCReply{Result: json.RawMessage(`{}`)}
	})
	a.SetPromptActiveForTest(true)

	err := agenttest.SteerInput(a, agent.SteerRequest{Content: "late"})
	require.Error(t, err)
	assert.NotErrorIs(t, err, agent.ErrNoActiveTurn, "an internal error is not an ended turn")
}

func TestGrokCompactContextSendsTheCompactCommand(t *testing.T) {
	t.Parallel()
	a, _, requests := newGrokAgent(t, agent.Options{}, nil)

	require.NoError(t, a.CompactContext())

	// The prompt runs detached, so it reaches the peer after the call returns.
	testutil.RequireEventually(t, func() bool { return len(requestsFor(requests(), acp.MethodSessionPrompt)) == 1 })
	prompts := requestsFor(requests(), acp.MethodSessionPrompt)
	blocks, ok := prompts[0].Params["prompt"].([]any)
	require.True(t, ok)
	require.Len(t, blocks, 1)
	assert.Equal(t, grokCompactCommand, blocks[0].(map[string]any)["text"])
}

func TestGrokSteersEveryTurn(t *testing.T) {
	t.Parallel()
	a, _, _ := newGrokAgent(t, agent.Options{}, nil)

	assert.True(t, a.SupportsSteering(), "Grok steers through its own interjection, which no handshake advertises")
}

// Grok Build 2.0 refuses an interjection without text ("empty interjection").
// A steer of an image alone is refused as unsupported, and the steer sends
// nothing. The queue keeps the input and sends it as the next turn.
func TestGrokSteerInputRefusesAnImageWithoutText(t *testing.T) {
	t.Parallel()
	a, _, requests := newGrokAgent(t, agent.Options{}, nil)
	a.SetPromptActiveForTest(true)

	err := agenttest.SteerInput(a, agent.SteerRequest{Content: " \n", Attachments: []*leapmuxv1.Attachment{pngAttachment()}})

	require.ErrorIs(t, err, agent.ErrSteeringUnsupported, "the queue keeps the input and sends it as the next turn")
	assert.Contains(t, err.Error(), "needs text")
	assert.NotErrorIs(t, err, agent.ErrNoActiveTurn, "the turn still runs")
	syncPeer(t, a)
	assert.Empty(t, requestsFor(requests(), grokInterjectMethod))
}

// Each steer states an id of its own, so Grok can tell two steers with the
// same text apart.
func TestGrokSteerInputStatesAFreshIDEachTime(t *testing.T) {
	t.Parallel()
	a, _, requests := newGrokAgent(t, agent.Options{}, nil)
	a.SetPromptActiveForTest(true)

	require.NoError(t, agenttest.SteerInput(a, agent.SteerRequest{Content: "again"}))
	require.NoError(t, agenttest.SteerInput(a, agent.SteerRequest{Content: "again"}))
	syncPeer(t, a)

	sent := requestsFor(requests(), grokInterjectMethod)
	require.Len(t, sent, 2)
	assert.NotEqual(t, sent[0].Params["interjectionId"], sent[1].Params["interjectionId"])
}

// Grok Build 1.0.46 answers a prompt whose model request failed with an
// internal error, and states the cause only in the error's data. The probe
// against a mock that answered HTTP 400 read
// {"code":-32603,"message":"Internal error","data":{"message":"API error (status 400 Bad Request): invalid_request_error: <message>","http_status":400}}.
// The failure note states that cause, so the reader learns why the turn failed.
func TestGrokFailedPromptStatesTheNativeCause(t *testing.T) {
	t.Parallel()
	a, sink, _ := newGrokAgent(t, agent.Options{}, func(request agenttest.RecordedRequest) agenttest.RPCReply {
		if request.Method == acp.MethodSessionPrompt {
			return agenttest.RPCReply{Error: json.RawMessage(`{"code":-32603,"message":"Internal error","data":{"message":"API error (status 400 Bad Request): invalid_request_error: NATIVEERRORprobe123","http_status":400}}`)}
		}
		return agenttest.RPCReply{Result: json.RawMessage(`{}`)}
	})

	require.NoError(t, agenttest.SendInput(a, "Run the native model error probe.", nil))
	testutil.RequireEventually(t, func() bool { return !a.PromptActive() })

	texts := agenttest.AgentErrorTexts(sink.Notifications())
	require.Len(t, texts, 1)
	assert.Contains(t, texts[0], "invalid_request_error: NATIVEERRORprobe123")
}

// Grok Build 2.0 states no point at which the model reads an interjection, so
// LeapMux cannot prove which reply answers a steer. Each steer that Grok
// queued is unproved at once, and a steer that Grok refused is not.
func TestGrokSteerIsUnprovedOnceGrokQueuesIt(t *testing.T) {
	t.Parallel()
	a, sink, requests := newGrokAgent(t, agent.Options{}, nil)
	a.SetPromptActiveForTest(true)

	delivery, err := a.SteerInput(agent.SteerRequest{Content: "also mention bananas", InputID: "queued-input"})
	require.NoError(t, err)
	syncPeer(t, a)

	sent := requestsFor(requests(), grokInterjectMethod)
	require.Len(t, sent, 1)
	assert.Equal(t, agent.NativeInputReceipt{SessionID: grokTestSession, InputID: sent[0].Params["interjectionId"].(string)}, delivery.Receipt)
	assert.Equal(t, map[agent.NativeInputReceipt]leapmuxv1.AgentInputTurnOutcome{
		delivery.Receipt: leapmuxv1.AgentInputTurnOutcome_AGENT_INPUT_TURN_OUTCOME_UNPROVED,
	}, sink.NativeReplyRetirements())
}

func TestGrokSteerThatGrokRefusesIsNotRetired(t *testing.T) {
	t.Parallel()
	a, sink, _ := newGrokAgent(t, agent.Options{}, func(req agenttest.RecordedRequest) agenttest.RPCReply {
		if req.Method == grokInterjectMethod {
			return agenttest.RPCReply{Error: json.RawMessage(`{"code":-32603,"message":"native refusal"}`)}
		}
		return agenttest.RPCReply{Result: json.RawMessage(`{}`)}
	})
	a.SetPromptActiveForTest(true)

	_, err := a.SteerInput(agent.SteerRequest{Content: "also mention bananas", InputID: "queued-input"})
	require.Error(t, err)
	assert.Empty(t, sink.NativeReplyRetirements())
}

// A steer without a queue input has no receipt, so nothing retires it.
func TestGrokSteerWithoutAQueueInputHasNoReceipt(t *testing.T) {
	t.Parallel()
	a, sink, _ := newGrokAgent(t, agent.Options{}, nil)
	a.SetPromptActiveForTest(true)

	delivery, err := a.SteerInput(agent.SteerRequest{Content: "also mention bananas"})
	require.NoError(t, err)
	assert.Equal(t, agent.NativeInputReceipt{}, delivery.Receipt)
	assert.Empty(t, sink.NativeReplyRetirements())
}

func TestGrokForkUsesTheSourceDirectoryAndRequiresANewID(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, from, want, reply string
		refused                 bool
	}{
		{"different worktree", "/repo", "/repo", `{"newSessionId":"branch"}`, false},
		{"implicit directory", "", "/new tree", `{"newSessionId":"branch"}`, false},
		{"missing fork identity", "/repo", "/repo", `{"sessionId":"source"}`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			opts := agent.Options{Session: agent.ForkSession("source", tc.from), WorkingDir: "/new tree"}
			a, _, requests := newGrokAgent(t, opts, func(agenttest.RecordedRequest) agenttest.RPCReply {
				return agenttest.RPCReply{Result: json.RawMessage(tc.reply)}
			})
			require.True(t, a.SupportsNativeFork())
			fork := a.HooksForTest().ForkSession
			require.NotNil(t, fork)
			id, err := fork(opts)
			if tc.refused {
				require.ErrorContains(t, err, "no session ID")
				assert.Empty(t, id)
			} else {
				require.NoError(t, err)
				assert.Equal(t, "branch", id)
			}
			got := requests()
			require.Len(t, got, 1)
			assert.Equal(t, "_x.ai/session/fork", got[0].Method)
			assert.Equal(t, map[string]any{"sourceSessionId": "source", "sourceCwd": tc.want, "newCwd": opts.WorkingDir}, got[0].Params)
		})
	}
}
