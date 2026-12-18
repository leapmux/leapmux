package hermes

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/quartz"
	"github.com/coder/websocket"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
)

// The identities of the fake gateway.
const (
	testSession  = "local-1"
	testEpoch    = "epoch-1"
	testTicket   = "ticket"
	testInstance = "instance-1"
)

// gatewayCall is one request that the fake gateway received.
type gatewayCall struct {
	method string
	params map[string]any
}

// fakeRefusal is the error of a refused request.
type fakeRefusal struct{ reason string }

// fakeReply answers one method. A fakeRefusal refuses the request, and noReply
// leaves it without an answer.
type fakeReply func(params map[string]any) any

type noReply struct{}

// fakeGateway speaks hermes-gateway-v1 to one agent. The default answers hold a
// new session with two models.
type fakeGateway struct {
	t      *testing.T
	server *httptest.Server

	mu       sync.Mutex
	conn     *websocket.Conn
	connects int
	dialErr  error
	replies  map[string]fakeReply
	calls    []gatewayCall
	// answers holds the responses to the gateway's own requests.
	answers []gatewayFrame
	epoch   string
	seq     int64
}

func newFakeGateway(t *testing.T) *fakeGateway {
	t.Helper()
	g := &fakeGateway{t: t, replies: map[string]fakeReply{}, epoch: testEpoch}
	g.reply(methodDescribe, map[string]any{"session_create": map[string]any{"sources": []string{"tui", "acp"}}})
	g.reply(methodSessionCreate, testSnapshot())
	g.reply(methodSessionResume, testSnapshot())
	g.reply(methodModelOptions, testModels())
	g.reply(methodSubagentList, map[string]any{"subagents": []any{}})
	g.reply(methodProcessList, map[string]any{"processes": []any{}})
	g.replySwitches("0", serviceTierNormal)
	g.reply(methodTranscript, map[string]any{"rows": []any{}})
	g.reply(methodSessionEvents, map[string]any{"events": []any{}})
	g.server = httptest.NewServer(http.HandlerFunc(g.serve))
	t.Cleanup(g.server.Close)
	return g
}

// testSnapshot is the state of an idle session. Each call returns a new object.
func testSnapshot() map[string]any {
	return map[string]any{
		"session_id": testSession, "subscription_id": "sub-1", "replay_epoch": testEpoch, "last_sequence": 0,
		"revision": 1, "execution_generation": 0, "running": false, "message_count": 0,
		"messages": []any{}, "pending": []any{}, "prompts": []any{}, "open_requests": []any{},
		"info": map[string]any{"model": "fast-1", "provider": "acme", "reasoning_effort": "medium", "service_tier": "", "yolo": false},
	}
}

// snapshotWith returns the snapshot with other values.
func snapshotWith(values map[string]any) map[string]any {
	snapshot := testSnapshot()
	for name, value := range values {
		snapshot[name] = value
	}
	return snapshot
}

func testModels() map[string]any {
	return map[string]any{"model": "fast-1", "provider": "acme", "providers": []any{
		map[string]any{"slug": "acme", "name": "Acme", "models": []string{"fast-1", "plain-1"}, "capabilities": map[string]any{
			"fast-1":  map[string]any{"fast": true, "reasoning": true, "reasoning_efforts": []string{"high", "medium", "low"}, "can_disable_reasoning": true, "context_window": 128000},
			"plain-1": map[string]any{"fast": false, "reasoning": false, "context_window": 64000},
		}},
	}}
}

// reply sets one answer for every request of a method.
func (g *fakeGateway) reply(method string, result any) {
	g.handle(method, func(map[string]any) any { return result })
}

// replySwitches sets the YOLO and the fast mode that config.get states. Each value
// can be a fakeRefusal.
func (g *fakeGateway) replySwitches(yolo, fast any) {
	g.handle(methodConfigGet, func(params map[string]any) any {
		value := fast
		if params["key"] == configKeyYolo {
			value = yolo
		}
		if refusal, refused := value.(fakeRefusal); refused {
			return refusal
		}
		return map[string]any{"key": params["key"], "value": value}
	})
}

// refuse refuses every request of a method.
func (g *fakeGateway) refuse(method, reason string) { g.reply(method, fakeRefusal{reason}) }

// replyOnce answers the next requests in order, and keeps the last answer.
func (g *fakeGateway) replyOnce(method string, results ...any) {
	var mu sync.Mutex
	g.handle(method, func(map[string]any) any {
		mu.Lock()
		defer mu.Unlock()
		result := results[0]
		if len(results) > 1 {
			results = results[1:]
		}
		return result
	})
}

func (g *fakeGateway) handle(method string, reply fakeReply) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.replies[method] = reply
}

// attachment is the verdict of the attach command for this gateway.
func (g *fakeGateway) attachment() attachment {
	verdict := attachment{
		URL:       "ws" + strings.TrimPrefix(g.server.URL, "http") + "/api/ws",
		Protocols: []string{gatewaySubprotocol, "hermes-gateway-ticket." + testTicket},
	}
	verdict.Endpoint.InstanceID, verdict.Endpoint.ProfileID = testInstance, g.t.TempDir()
	return verdict
}

// dial opens a connection as dialGateway does, without the attach command.
func (g *fakeGateway) dial(ctx context.Context) (*websocket.Conn, attachment, error) {
	g.mu.Lock()
	err := g.dialErr
	g.mu.Unlock()
	if err != nil {
		return nil, attachment{}, err
	}
	verdict := g.attachment()
	conn, _, err := websocket.Dial(ctx, verdict.URL, &websocket.DialOptions{Subprotocols: verdict.Protocols})
	return conn, verdict, err
}

func (g *fakeGateway) failDial(err error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.dialErr = err
}

func (g *fakeGateway) serve(w http.ResponseWriter, r *http.Request) {
	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{gatewaySubprotocol}})
	if err != nil {
		return
	}
	conn.SetReadLimit(gatewayReadLimit)
	g.mu.Lock()
	g.conn = conn
	g.connects++
	g.mu.Unlock()
	defer func() { _ = conn.CloseNow() }()
	g.send(map[string]any{"type": "gateway.ready", "payload": map[string]any{}})
	for {
		_, data, err := conn.Read(r.Context())
		if err != nil {
			return
		}
		g.receive(conn, data)
	}
}

func (g *fakeGateway) receive(conn *websocket.Conn, data []byte) {
	var frame struct {
		ID     json.RawMessage `json:"id"`
		Method string          `json:"method"`
		Params map[string]any  `json:"params"`
	}
	if json.Unmarshal(data, &frame) != nil {
		g.t.Errorf("the agent sent a frame that is not JSON: %s", data)
		return
	}
	g.mu.Lock()
	if frame.Method == "" {
		var answer gatewayFrame
		_ = json.Unmarshal(data, &answer)
		g.answers = append(g.answers, answer)
		g.mu.Unlock()
		return
	}
	g.calls = append(g.calls, gatewayCall{method: frame.Method, params: frame.Params})
	reply := g.replies[frame.Method]
	g.mu.Unlock()
	// A reply can block until the test continues, so it must not hold the reader.
	go func() {
		var result any = map[string]any{}
		if reply != nil {
			result = reply(frame.Params)
		}
		answer := map[string]any{"jsonrpc": "2.0", "id": frame.ID, "result": result}
		switch result := result.(type) {
		case noReply:
			return
		case fakeRefusal:
			delete(answer, "result")
			answer["error"] = map[string]any{"code": 4000, "message": "refused", "data": map[string]any{"reason": result.reason}}
		}
		g.write(conn, answer)
	}()
}

func (g *fakeGateway) write(conn *websocket.Conn, frame any) {
	data, err := json.Marshal(frame)
	if err != nil {
		g.t.Errorf("encode a frame of the fake gateway: %v", err)
		return
	}
	_ = conn.Write(context.Background(), websocket.MessageText, data)
}

func (g *fakeGateway) connection() *websocket.Conn {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.conn
}

// send writes one event without a sequence number.
func (g *fakeGateway) send(params map[string]any) {
	g.write(g.connection(), map[string]any{"jsonrpc": "2.0", "method": "event", "params": params})
}

// request sends a request of the gateway.
func (g *fakeGateway) request(id, method string, params any) {
	g.write(g.connection(), map[string]any{"jsonrpc": "2.0", "id": id, "method": method, "params": params})
}

// drop ends the connection without a close handshake.
func (g *fakeGateway) drop() { _ = g.connection().CloseNow() }

// called returns the parameters of each request of a method.
func (g *fakeGateway) called(method string) []map[string]any {
	g.mu.Lock()
	defer g.mu.Unlock()
	var found []map[string]any
	for _, call := range g.calls {
		if call.method == method {
			found = append(found, call.params)
		}
	}
	return found
}

// order returns the methods in the order of their arrival, without the ones that
// every connection and every test causes.
func (g *fakeGateway) order(methods ...string) []string {
	g.mu.Lock()
	defer g.mu.Unlock()
	var order []string
	for _, call := range g.calls {
		if slices.Contains(methods, call.method) {
			order = append(order, call.method)
		}
	}
	return order
}

func (g *fakeGateway) answered() []gatewayFrame {
	g.mu.Lock()
	defer g.mu.Unlock()
	return slices.Clone(g.answers)
}

func (g *fakeGateway) connected() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.connects
}

// next returns the parameters of one event of the session, with the next
// sequence number.
func (g *fakeGateway) next(eventType, admission string, payload any) map[string]any {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.seq++
	params := map[string]any{
		"type": eventType, "session_id": testSession, "replay_epoch": g.epoch, "seq": g.seq, "payload": payload,
	}
	if admission != "" {
		params["admission_id"], params["execution_generation"] = admission, 1
	}
	return params
}

// rig is one agent with its gateway and its recording sink.
type rig struct {
	t       *testing.T
	gateway *fakeGateway
	agent   *Agent
	sink    *agenttest.ControlSink
	clock   *quartz.Mock
}

// newRig starts an agent on a new session.
func newRig(t *testing.T) *rig {
	t.Helper()
	return newRigWith(t, newFakeGateway(t), agent.Options{})
}

func newRigWith(t *testing.T, gateway *fakeGateway, opts agent.Options) *rig {
	t.Helper()
	r, err := startRig(t, gateway, opts)
	require.NoError(t, err)
	return r
}

// startRig does the work of Start, with the fake gateway in place of the attach
// command and of the user's shell.
func startRig(t *testing.T, gateway *fakeGateway, opts agent.Options) (*rig, error) {
	t.Helper()
	if opts.AgentID == "" {
		opts.AgentID = "agent-1"
	}
	if opts.WorkingDir == "" {
		opts.WorkingDir = t.TempDir()
	}
	r := &rig{t: t, gateway: gateway, sink: &agenttest.ControlSink{}, clock: testutil.NewQuartzMock(t)}
	r.sink.Plugin = hermesProvider{}
	r.agent = newAgent(opts, agent.NewProviderServices(r.sink), hermesCLI{}, r.clock)
	r.agent.gateway = newGatewayClient(opts.AgentID, gateway.dial, gatewayHooks{
		event: r.agent.handleEvent, request: r.agent.handleRequest, resumed: r.agent.resumeConnection, failed: r.agent.failConnection,
	}, r.clock, 0)
	ctx := testutil.WallClockContext(t)
	require.NoError(t, r.agent.gateway.start(r.agent.ctx, ctx))
	t.Cleanup(r.agent.Stop)
	if err := r.agent.begin(ctx, opts, nil); err != nil {
		return r, err
	}
	r.settle()
	return r, nil
}

// settle waits until no background read runs.
func (r *rig) settle() {
	r.t.Helper()
	r.eventually(r.agent.work.Idle, "the background reads of the agent did not end")
}

// expectWarning waits for the text that Hermes states before it takes a model.
func (r *rig) expectWarning(text string) {
	r.t.Helper()
	r.eventually(func() bool {
		notices := r.sink.PersistedNotifications()
		return len(notices) > 0 && strings.Contains(string(notices[len(notices)-1].Content), text)
	}, "the warning of the model did not appear")
}

// advance moves the clock, and stops at each timer on the way. The mock refuses
// to pass over one.
func (r *rig) advance(d time.Duration) {
	r.t.Helper()
	for {
		next, waiting := r.clock.Peek()
		if !waiting || next > d {
			r.clock.Advance(d).MustWait(r.t.Context())
			return
		}
		r.clock.Advance(next).MustWait(r.t.Context())
		d -= next
	}
}

func (r *rig) eventually(condition func() bool, message string) {
	r.t.Helper()
	testutil.RequireEventually(r.t, condition, message)
}

// emit handles one event of the session in the calling goroutine.
func (r *rig) emit(eventType, admission string, payload any) {
	r.t.Helper()
	r.agent.HandleOutput(eventFrame(r.t, r.gateway.next(eventType, admission, payload)))
}

func eventFrame(t *testing.T, params map[string]any) []byte {
	t.Helper()
	return agenttest.MustJSON(t, map[string]any{"jsonrpc": "2.0", "method": "event", "params": params})
}

// object is a JSON object of a test.
type object = map[string]any

// prompt sends one message of the user, and starts its turn.
func (r *rig) prompt(text string) (admission string) {
	r.t.Helper()
	receipt, err := r.submit(text)
	require.NoError(r.t, err)
	r.emit("message.start", receipt.TurnID, object{"turn_id": "turn-" + receipt.TurnID})
	return receipt.TurnID
}

// submit sends one message of the user. The gateway accepts it.
func (r *rig) submit(text string) (agent.NativeInputReceipt, error) {
	r.t.Helper()
	r.acceptPrompts()
	return r.agent.SendInput(text, nil)
}

// acceptPrompts gives each prompt its own admission.
func (r *rig) acceptPrompts() {
	r.gateway.handle(methodPromptSubmit, func(map[string]any) any {
		return object{"admission_id": fmt.Sprintf("admission-%d", len(r.gateway.called(methodPromptSubmit))), "status": "queued"}
	})
}

// finish ends a turn.
func (r *rig) finish(admission, outcome string, values object) {
	r.t.Helper()
	payload := object{"admission_id": admission, "outcome": outcome, "text": ""}
	for name, value := range values {
		payload[name] = value
	}
	r.emit("message.complete", admission, payload)
}

// texts returns the assembled replies of a transcript.
func texts(rows []agenttest.Message) []string {
	var found []string
	for _, row := range rows {
		if kind, text, _, ok := agenttest.DecodeAssembledMessage(row.Content); ok && kind == agent.AssembledMessageKindText {
			found = append(found, text)
		}
	}
	return found
}

// rowsWithKey returns the rows whose idempotency key has the prefix.
func rowsWithKey(rows []agenttest.Message, prefix string) []agenttest.Message {
	var found []agenttest.Message
	for _, row := range rows {
		if strings.HasPrefix(row.IdempotencyKey, prefix) {
			found = append(found, row)
		}
	}
	return found
}

// turnEnds returns the turn-end rows.
func turnEnds(rows []agenttest.Message) []agenttest.Message {
	var found []agenttest.Message
	for _, row := range rows {
		if row.TurnEnd {
			found = append(found, row)
		}
	}
	return found
}

// errorTexts returns the errors that the agent reported to the user.
func (r *rig) errorTexts() []string { return agenttest.AgentErrorTexts(r.sink.Notifications()) }
