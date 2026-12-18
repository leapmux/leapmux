package devin

import (
	"bufio"
	"context"
	"encoding/json"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/generated/contracts"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/acp"
)

// devinTestSession is the session that the test peer attaches.
const devinTestSession = "session-1"

// devinTestWait limits each wait for work that another goroutine does, and devinTestPoll is the time between two checks.
const (
	devinTestWait = 30 * time.Second
	devinTestPoll = time.Millisecond
)

// peerRequest is one request that the agent wrote.
type peerRequest struct {
	ID     int64
	Method string
	Params map[string]any
}

// meta returns one `_meta` entry of the request.
func (r peerRequest) meta(key string) any {
	metadata, _ := r.Params["_meta"].(map[string]any)
	return metadata[key]
}

// devinPeer stands in for a Devin process. Unlike the shared peer of acptest, it holds back the reply of each request that
// Devin answers only when its turn ends, so a test feeds the updates of a turn between the request and the reply.
type devinPeer struct {
	t     *testing.T
	agent *Agent
	sink  *agenttest.ControlSink

	mu       sync.Mutex
	requests []peerRequest
	seen     map[string]int
	arrived  chan struct{}
	// answer replaces the reply `{}` of a request that the peer answers at once. A nil function keeps it.
	answer func(peerRequest) (reply agenttest.RPCReply, replaced bool)
}

// devinHeldMethods lists the requests whose reply ends a turn.
var devinHeldMethods = map[string]bool{
	acp.MethodSessionPrompt: true,
	devinGoalSetMethod:      true,
	devinGoalResumeMethod:   true,
}

// newDevinPeer starts an agent over a fake peer, with the hooks of a real start and a home directory without a store.
func newDevinPeer(t *testing.T, answer func(peerRequest) (agenttest.RPCReply, bool)) *devinPeer {
	t.Helper()
	return newDevinPeerWithHome(t, t.TempDir(), answer)
}

func newDevinPeerWithHome(t *testing.T, home string, answer func(peerRequest) (agenttest.RPCReply, bool)) *devinPeer {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	readPipe, writePipe, err := os.Pipe()
	require.NoError(t, err)

	p := &devinPeer{t: t, agent: &Agent{homeDir: home}, sink: &agenttest.ControlSink{}, seen: make(map[string]int), arrived: make(chan struct{}, 1), answer: answer}
	p.agent.AttachPeerForTest(ctx, cancel, writePipe, "test-agent", devinTestSession)
	services := agent.NewProviderServices(p.sink)
	services.UpdateSessionID(devinTestSession)
	hooks := p.agent.configure(ctx, services)
	*p.agent.HooksForTest() = hooks
	p.agent.SetSinkForTest(hooks.Sink)

	go p.serve(readPipe)
	t.Cleanup(func() {
		cancel()
		// The write end closes first. On Windows, a close of the read end waits for the read that is in flight.
		_ = writePipe.Close()
		_ = readPipe.Close()
	})
	return p
}

// recordTo sends every later row to sink. A ControlSink keeps the notices of LeapMux in a collection of its own, where a
// shared suite does not look.
func (p *devinPeer) recordTo(sink *agenttest.Sink) {
	services := agent.NewProviderServices(sink)
	services.UpdateSessionID(devinTestSession)
	p.agent.SetSinkForTest(services)
}

func (p *devinPeer) serve(input *os.File) {
	scanner := bufio.NewScanner(input)
	for scanner.Scan() {
		var line struct {
			ID     *int64         `json:"id"`
			Method string         `json:"method"`
			Params map[string]any `json:"params"`
		}
		if json.Unmarshal(scanner.Bytes(), &line) != nil {
			continue
		}
		request := peerRequest{Method: line.Method, Params: line.Params}
		if line.ID != nil {
			request.ID = *line.ID
		}
		p.mu.Lock()
		p.requests = append(p.requests, request)
		p.mu.Unlock()
		select {
		case p.arrived <- struct{}{}:
		default:
		}
		if line.ID == nil || line.Method == "" || devinHeldMethods[line.Method] {
			continue
		}
		reply := agenttest.RPCReply{Result: json.RawMessage(`{}`)}
		if p.answer != nil {
			if replaced, ok := p.answer(request); ok {
				reply = replaced
			}
		}
		p.agent.Deliver(request.ID, agenttest.JSONRPCResponse(request.ID, reply))
	}
}

// await returns the next request of one method that no earlier await returned.
func (p *devinPeer) await(method string) peerRequest {
	p.t.Helper()
	deadline := time.After(devinTestWait)
	for {
		p.mu.Lock()
		skip := p.seen[method]
		for _, request := range p.requests {
			if request.Method != method {
				continue
			}
			if skip == 0 {
				p.seen[method]++
				p.mu.Unlock()
				return request
			}
			skip--
		}
		p.mu.Unlock()
		select {
		case <-p.arrived:
		case <-deadline:
			require.FailNowf(p.t, "no request arrived", "the agent wrote no further %s", method)
		}
	}
}

// sent returns every request of one method, after the peer read all that the agent wrote before the call.
func (p *devinPeer) sent(method string) []peerRequest {
	p.t.Helper()
	_, err := p.agent.SendRequest("test/sync", nil, devinTestWait)
	require.NoError(p.t, err)
	p.mu.Lock()
	defer p.mu.Unlock()
	var out []peerRequest
	for _, request := range p.requests {
		if request.Method == method {
			out = append(out, request)
		}
	}
	return out
}

// reply answers a request that the peer holds.
func (p *devinPeer) reply(request peerRequest, result string) {
	p.agent.Deliver(request.ID, agenttest.JSONRPCResponse(request.ID, agenttest.RPCReply{Result: json.RawMessage(result)}))
}

// refuse answers a request that the peer holds with an error.
func (p *devinPeer) refuse(request peerRequest, code int, message string) {
	encoded := agenttest.MustJSON(p.t, map[string]any{"code": code, "message": message})
	p.agent.Deliver(request.ID, agenttest.JSONRPCResponse(request.ID, agenttest.RPCReply{Error: encoded}))
}

// notify feeds one notification of the agent.
func (p *devinPeer) notify(method string, params map[string]any) {
	p.t.Helper()
	p.agent.HandleOutput(devinNotification(p.t, method, params))
}

// update feeds one session update of the root session.
func (p *devinPeer) update(update map[string]any) {
	p.t.Helper()
	p.notify("session/update", map[string]any{"sessionId": devinTestSession, "update": update})
}

// text feeds one text chunk of the model.
func (p *devinPeer) text(text string, metadata map[string]any) {
	p.t.Helper()
	p.update(withMeta(map[string]any{
		"sessionUpdate": "agent_message_chunk", "content": map[string]any{"type": "text", "text": text},
	}, metadata))
}

// echo feeds the echo of one user message, which Devin sends when the model reads the message.
func (p *devinPeer) echo(messageID, text string) {
	p.t.Helper()
	p.update(withMeta(map[string]any{
		"sessionUpdate": "user_message_chunk", "content": map[string]any{"type": "text", "text": text},
	}, map[string]any{devinMetaClientMessageID: messageID}))
}

// working feeds the state that opens a turn.
func (p *devinPeer) working() {
	p.t.Helper()
	p.update(withMeta(map[string]any{"sessionUpdate": "session_info_update"},
		map[string]any{devinMetaSessionStatus: map[string]any{"state": "working"}}))
}

// stopped feeds the end of one turn.
func (p *devinPeer) stopped(cause, errorMessage string) {
	p.t.Helper()
	params := map[string]any{"sessionId": devinTestSession, "cause": cause, "stats": map[string]any{"toolCalls": 0}}
	if errorMessage != "" {
		params["errorMessage"] = errorMessage
	}
	p.notify(contracts.DevinMethodAgentStopped, params)
}

// compaction feeds one state of a compaction.
func (p *devinPeer) compaction(status string) {
	p.t.Helper()
	p.notify(contracts.DevinMethodCompaction, map[string]any{"sessionId": devinTestSession, "status": status})
}

// prompt sends one message of the user and returns the request of its turn.
func (p *devinPeer) prompt(content string) peerRequest {
	p.t.Helper()
	_, err := p.agent.SendInput(content, nil)
	require.NoError(p.t, err)
	return p.await(acp.MethodSessionPrompt)
}

// finish answers the prompt of a turn and waits for the end of the turn.
func (p *devinPeer) finish(request peerRequest, stopReason string) {
	p.t.Helper()
	p.reply(request, `{"stopReason":"`+stopReason+`"}`)
	p.idle()
}

// idle waits until no turn runs.
func (p *devinPeer) idle() {
	p.t.Helper()
	require.Eventually(p.t, func() bool { return !p.agent.PromptActive() }, devinTestWait, time.Millisecond)
}

// eventually waits for a condition that another goroutine makes true.
func (p *devinPeer) eventually(condition func() bool, message string) {
	p.t.Helper()
	require.Eventually(p.t, condition, devinTestWait, time.Millisecond, message)
}

// texts returns the assistant texts of the root transcript.
func (p *devinPeer) texts() []string {
	return assembledTexts(&p.sink.Sink, agent.AssembledMessageKindText)
}

func assembledTexts(sink *agenttest.Sink, wanted agent.AssembledMessageKind) []string {
	var texts []string
	for _, message := range sink.Messages() {
		if kind, text, _, ok := agenttest.DecodeAssembledMessage(message.Content); ok && kind == wanted {
			texts = append(texts, text)
		}
	}
	return texts
}

// turnEnds returns the turn-end rows of one transcript.
func turnEnds(sink *agenttest.Sink) []agenttest.Message {
	var ends []agenttest.Message
	for _, message := range sink.Messages() {
		if message.TurnEnd {
			ends = append(ends, message)
		}
	}
	return ends
}

func withMeta(update, metadata map[string]any) map[string]any {
	if metadata != nil {
		update["_meta"] = metadata
	}
	return update
}

// ownedBy returns the `_meta` that states the subagent that owns an update.
func ownedBy(agentID string) map[string]any {
	return map[string]any{devinMetaSubagentContext: map[string]any{"parentAgentId": agentID}}
}

func devinNotification(t *testing.T, method string, params map[string]any) []byte {
	t.Helper()
	return agenttest.MustJSON(t, map[string]any{"jsonrpc": "2.0", "method": method, "params": params})
}

// toolCall builds one `tool_call` of a tool.
func toolCall(id, tool string, input any, metadata map[string]any) map[string]any {
	merged := map[string]any{contracts.DevinMetaInferenceToolName: tool}
	for key, value := range metadata {
		merged[key] = value
	}
	return map[string]any{"sessionUpdate": "tool_call", "toolCallId": id, "title": tool, "rawInput": input, "_meta": merged}
}

// toolUpdate builds one `tool_call_update`. An empty status leaves the status out.
func toolUpdate(id, status string, metadata map[string]any) map[string]any {
	update := map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": id}
	if status != "" {
		update["status"] = status
	}
	return withMeta(update, metadata)
}
