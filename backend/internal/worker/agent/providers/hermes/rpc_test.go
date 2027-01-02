package hermes

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/quartz"
	"github.com/coder/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
)

func TestTheHandshakeDeclaresWhatTheWorkerCanAnswer(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	assert.Equal(t, []string{methodCapabilities, methodDescribe, methodSessionCreate},
		r.gateway.order(methodCapabilities, methodDescribe, methodSessionCreate))
	assert.Equal(t, object{"server_requests": true}, r.gateway.called(methodCapabilities)[0])
}

func newTestClient(t *testing.T, gateway *fakeGateway, hooks gatewayHooks, timeout time.Duration) *gatewayClient {
	t.Helper()
	for _, hook := range []*func(gatewayEvent){&hooks.event} {
		if *hook == nil {
			*hook = func(gatewayEvent) {}
		}
	}
	client := newGatewayClient("agent-1", gateway.dial, hooks, testutil.NewQuartzMock(t), timeout)
	t.Cleanup(func() { client.close(); client.wait() })
	return client
}

type pausedJSON struct{ started, release chan struct{} }

func (p pausedJSON) MarshalJSON() ([]byte, error) {
	close(p.started)
	<-p.release
	return []byte("{}"), nil
}

func TestMutationStaysOnItsOriginalConnection(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	p := pausedJSON{make(chan struct{}), make(chan struct{})}
	done := make(chan error, 1)
	go func() { done <- r.agent.gateway.call(t.Context(), methodConfigSet, p, nil) }()
	<-p.started
	r.reconnect()
	close(p.release)
	require.ErrorIs(t, testutil.Receive(t, done, "mutation"), errGatewayLost)
	require.NoError(t, r.agent.gateway.call(t.Context(), methodPing, nil, nil))
	assert.Empty(t, r.gateway.called(methodConfigSet))
}

func TestUnansweredPingDropsOnlyItsConnection(t *testing.T) {
	t.Parallel()
	g := newFakeGateway(t)
	g.reply(methodPing, noReply{})
	client := newTestClient(t, g, gatewayHooks{}, 100*time.Millisecond)
	clock := client.clock.(*quartz.Mock)
	created := clock.Trap().NewTicker("hermes", "keep-alive")
	defer created.Close()
	require.NoError(t, client.start(t.Context(), testutil.WallClockContext(t)))
	created.MustWait(t.Context()).MustRelease(t.Context())
	clock.Advance(gatewayPingInterval).MustWait(t.Context())
	testutil.RequireEventually(t, func() bool { return len(g.called(methodPing)) == 1 })
	testutil.RequireEventually(t, func() bool { client.mu.Lock(); defer client.mu.Unlock(); return client.conn == nil })
}

func TestGatewayQueueTracksBytesUntilDispatch(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	c := newGatewayClient("queue", nil, gatewayHooks{}, testutil.NewQuartzMock(t), 0)
	dispatched := make(chan struct{})
	require.True(t, c.queueFrame(gatewayQueueBytes, func() { close(dispatched) }))
	require.False(t, c.queueFrame(1, func() { t.Error("an oversized queue retained the frame") }))
	done := make(chan struct{})
	go func() { defer close(done); c.runHandler(ctx) }()
	<-dispatched
	assert.True(t, c.queueFrame(1, func() {}))
	cancel()
	<-done
	c.close()
	assert.False(t, c.enqueue(func() {}))
}

func TestBusyHandlerDoesNotStopRPCResponses(t *testing.T) {
	t.Parallel()
	g := newFakeGateway(t)
	block := make(chan struct{})
	client := newTestClient(t, g, gatewayHooks{event: func(event gatewayEvent) {
		if event.Type == "busy" {
			<-block
		}
	}}, 3*time.Second)
	defer close(block)
	require.NoError(t, client.start(t.Context(), t.Context()))
	g.handle(methodModelOptions, func(object) any {
		for range 4098 {
			g.send(object{"type": "busy"})
		}
		return testModels()
	})
	require.NoError(t, client.call(t.Context(), methodModelOptions, nil, nil))
}

func TestAClientThatCannotStart(t *testing.T) {
	t.Parallel()
	cases := map[string]struct {
		prepare func(g *fakeGateway)
		want    string
	}{
		"the attach command fails": {func(g *fakeGateway) { g.failDial(errors.New("gateway stopped: port in use")) }, "port in use"},
		"an old gateway":           {func(g *fakeGateway) { g.refuse(methodDescribe, "method_not_found") }, "method_not_found"},
		"no session for local clients": {
			func(g *fakeGateway) {
				g.reply(methodDescribe, object{"session_create": object{"sources": []string{"acp"}}})
			}, "local terminal client",
		},
		"a refused declaration": {func(g *fakeGateway) { g.refuse(methodCapabilities, "invalid_params") }, "invalid_params"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			gateway := newFakeGateway(t)
			tc.prepare(gateway)
			client := newTestClient(t, gateway, gatewayHooks{}, 0)
			err := client.start(t.Context(), t.Context())
			require.ErrorContains(t, err, tc.want)
			client.close()
			client.wait()
			assert.ErrorIs(t, client.call(t.Context(), methodPing, nil, nil), errGatewayClosed)
		})
	}
}

func TestACallReportsItsFailure(t *testing.T) {
	t.Parallel()
	gateway := newFakeGateway(t)
	client := newTestClient(t, gateway, gatewayHooks{}, 0)
	require.NoError(t, client.start(t.Context(), t.Context()))

	gateway.refuse("a.refused", "not_now")
	err := client.call(t.Context(), "a.refused", nil, nil)
	reason, refused := refusalReason(err)
	assert.True(t, refused)
	assert.Equal(t, "not_now", reason)
	assert.EqualError(t, err, "Hermes refused a.refused: not_now")

	gateway.reply("a.number", 7)
	var text string
	require.ErrorContains(t, client.call(t.Context(), "a.number", nil, &text), "decode the Hermes result of a.number")
	require.NoError(t, client.call(t.Context(), "a.number", nil, nil), "a caller that needs no result reads none")

	require.ErrorContains(t, client.call(t.Context(), "a.call", func() {}, nil), "encode a Hermes gateway frame")

	gateway.reply("a.silent", noReply{})
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- client.call(ctx, "a.silent", nil, nil) }()
	testutil.RequireEventually(t, func() bool { return len(gateway.called("a.silent")) == 1 })
	cancel()
	err = testutil.Receive(t, done, "the result of a cancelled call")
	require.ErrorIs(t, err, context.Canceled)
	_, refused = refusalReason(err)
	assert.False(t, refused)
	client.mu.Lock()
	assert.Empty(t, client.pending, "a cancelled call leaves nothing behind")
	client.mu.Unlock()
	assert.ErrorIs(t, client.call(ctx, "a.number", nil, nil), context.Canceled)
}

func TestACallEndsAfterTheTimeoutOfTheClient(t *testing.T) {
	t.Parallel()
	gateway := newFakeGateway(t)
	client := newTestClient(t, gateway, gatewayHooks{}, 50*time.Millisecond)
	// The handshake has the deadline of its own context.
	require.NoError(t, client.start(t.Context(), testutil.WallClockContext(t)))
	gateway.reply("a.silent", noReply{})
	assert.ErrorIs(t, client.call(t.Context(), "a.silent", nil, nil), context.DeadlineExceeded)
}

func TestGatewayErrorText(t *testing.T) {
	t.Parallel()
	for want, raw := range map[string]string{
		"Hermes refused m: busy":            `{"message":"Busy","data":{"reason":"busy"}}`,
		"Hermes refused m: bad (cwd)":       `{"message":"Bad","data":{"reason":"bad","field":"cwd"}}`,
		"Hermes refused m: bad: no such id": `{"message":"Bad","data":{"reason":"bad","field":"cwd","detail":"no such id"}}`,
		"Hermes refused m: Only a message":  `{"code":-32000,"message":"Only a message"}`,
	} {
		var refused gatewayError
		require.NoError(t, json.Unmarshal([]byte(raw), &refused))
		refused.method = "m"
		assert.EqualError(t, &refused, want)
	}
	reason, refused := refusalReason(&gatewayError{Message: "Only a message"})
	assert.True(t, refused)
	assert.Equal(t, "Only a message", reason)
}

func TestFramesOfTheGatewayKeepTheirOrder(t *testing.T) {
	t.Parallel()
	gateway := newFakeGateway(t)
	var seen []string
	done := make(chan struct{})
	client := newTestClient(t, gateway, gatewayHooks{
		event: func(event gatewayEvent) {
			if event.Type != "gateway.ready" {
				seen = append(seen, event.Type)
			}
		},
		request: func(request gatewayRequest) {
			seen = append(seen, request.Method)
			if request.Method == "last" {
				close(done)
			}
		},
	}, 0)
	require.NoError(t, client.start(t.Context(), t.Context()))
	conn := gateway.connection()
	gateway.send(object{"type": "one"})
	_ = conn.Write(t.Context(), websocket.MessageText, []byte("not json"))
	gateway.send(object{"payload": object{}})
	gateway.write(conn, object{"jsonrpc": "2.0", "method": "a.notification"})
	gateway.write(conn, object{"jsonrpc": "2.0", "id": 9999, "result": object{}})
	gateway.write(conn, object{"jsonrpc": "2.0", "id": "text", "result": object{}})
	gateway.request("srq-1", "two", object{})
	gateway.send(object{"type": "three"})
	gateway.request("srq-2", "last", object{})
	<-done
	assert.Equal(t, []string{"one", "two", "three", "last"}, seen)

	require.NoError(t, client.respond(json.RawMessage(`"srq-1"`), object{"answers": object{}}))
	require.NoError(t, client.refuse(json.RawMessage(`"srq-2"`)))
	testutil.RequireEventually(t, func() bool { return len(gateway.answered()) == 2 })
	answers := gateway.answered()
	assert.JSONEq(t, `"srq-1"`, string(answers[0].ID))
	assert.JSONEq(t, `{"answers":{}}`, string(answers[0].Result))
	assert.JSONEq(t, `"srq-2"`, string(answers[1].ID))
	assert.Equal(t, rpcMethodNotFound, answers[1].Error.Code)
}

// The wait before each attempt doubles, up to a limit.
func TestAReconnectWaitsLongerAfterEachFailure(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.gateway.failDial(errors.New("no gateway"))
	start := r.clock.Trap().NewTimer("hermes", "reconnect")
	defer start.Close()
	again := r.clock.Trap().TimerReset("hermes", "reconnect")
	defer again.Close()
	r.gateway.drop()
	first := start.MustWait(t.Context())
	waits := []time.Duration{first.Duration}
	first.MustRelease(t.Context())
	for range 7 {
		r.advance(waits[len(waits)-1])
		next := again.MustWait(t.Context())
		waits = append(waits, next.Duration)
		next.MustRelease(t.Context())
	}
	assert.Equal(t, []time.Duration{
		250 * time.Millisecond, 500 * time.Millisecond, time.Second, 2 * time.Second, 4 * time.Second, 8 * time.Second, 10 * time.Second, 10 * time.Second,
	}, waits)
	// A request of the agent waits for the connection.
	done := make(chan error, 1)
	go func() { done <- r.agent.gateway.call(t.Context(), methodPing, nil, nil) }()
	r.gateway.failDial(nil)
	r.advance(waits[len(waits)-1])
	require.NoError(t, testutil.Receive(t, done, "the request that waited for the connection"))
}

func TestTheUsableConnectionFollowsTheState(t *testing.T) {
	t.Parallel()
	c := newGatewayClient("state", nil, gatewayHooks{}, testutil.NewQuartzMock(t), 0)
	opened := new(websocket.Conn)

	conn, ready, err := c.usableConnection()
	require.NoError(t, err)
	assert.Nil(t, conn, "no connection exists")

	c.conn = opened
	conn, _, err = c.usableConnection()
	require.NoError(t, err)
	assert.Nil(t, conn, "the handshake of the connection did not end")
	assert.False(t, isClosed(ready))

	c.markReady(opened)
	assert.True(t, isClosed(ready), "a request that waits continues")
	conn, _, err = c.usableConnection()
	require.NoError(t, err)
	assert.Same(t, opened, conn)

	lost := errors.New("the gateway is gone")
	c.giveUp(lost)
	conn, _, err = c.usableConnection()
	require.ErrorIs(t, err, lost)
	assert.Nil(t, conn, "the connection still exists, but the client gave up")

	c.failure, c.closed = nil, true
	conn, _, err = c.usableConnection()
	require.ErrorIs(t, err, errGatewayClosed)
	assert.Nil(t, conn)
}

// A request that starts while a connection becomes ready uses that connection, and
// never the absent connection of the moment before. Nothing can pause a request
// between its two reads of the state, so many short rounds look for the race.
func TestACallDuringTheEndOfAReconnectUsesTheNewConnection(t *testing.T) {
	t.Parallel()
	const callers, rounds = 4, 10_000
	gateway := newFakeGateway(t)
	client := newTestClient(t, gateway, gatewayHooks{}, 0)
	require.NoError(t, client.start(t.Context(), testutil.WallClockContext(t)))
	client.mu.Lock()
	conn := client.conn
	client.mu.Unlock()
	// JSON cannot encode a function. So the request fails after the client chose its
	// connection, and no round waits for the network.
	unsendable := func() {}
	done := make(chan error, callers)
	for range rounds {
		client.mu.Lock()
		client.conn, client.ready = nil, make(chan struct{})
		client.mu.Unlock()
		for range callers {
			go func() { done <- client.call(t.Context(), methodPing, unsendable, nil) }()
		}
		client.mu.Lock()
		client.conn = conn
		client.mu.Unlock()
		client.markReady(conn)
		for range callers {
			if err := <-done; errors.Is(err, errGatewayLost) {
				t.Fatalf("a request used the connection from before the reconnect: %v", err)
			} else if err == nil || !strings.Contains(err.Error(), "encode a Hermes gateway frame") {
				t.Fatalf("the request ended before it reached the new connection: %v", err)
			}
		}
	}
}

func TestTheAgentEndsWhenTheGatewayStaysUnreachable(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.prompt("Work.")
	r.gateway.failDial(errors.New("gateway stopped: port in use"))
	start := r.clock.Trap().NewTimer("hermes", "reconnect")
	defer start.Close()
	again := r.clock.Trap().TimerReset("hermes", "reconnect")
	defer again.Close()
	r.gateway.drop()
	call := start.MustWait(t.Context())
	wait := call.Duration
	call.MustRelease(t.Context())
	for waited := wait; ; waited += wait {
		r.advance(wait)
		if waited >= gatewayReconnectLimit {
			break
		}
		next := again.MustWait(t.Context())
		wait = next.Duration
		next.MustRelease(t.Context())
	}
	err := r.agent.Wait()
	require.ErrorContains(t, err, "port in use")
	assert.True(t, r.agent.IsStopped())
	require.Len(t, r.errorTexts(), 1)
	assert.Contains(t, r.errorTexts()[0], "lost the connection")
	ends := turnEnds(r.sink.Messages())
	require.Len(t, ends, 1)
	assert.Equal(t, agent.MessageCompletionError, ends[0].Completion)
	assert.Empty(t, r.gateway.called(methodSessionInterrupt), "nothing reaches a gateway that is gone")
	_, err = r.agent.SendInput(agent.Input{Text: "Hi"})
	assert.ErrorIs(t, err, errAgentStopped)
}

// Another client can delete the session while the connection is down.
func TestTheAgentEndsWhenItsSessionIsGone(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.gateway.refuse(methodSessionResume, "session_not_found")
	trap := r.clock.Trap().NewTimer("hermes", "reconnect")
	defer trap.Close()
	r.gateway.drop()
	trap.MustWait(t.Context()).MustRelease(t.Context())
	r.advance(gatewayFirstBackoff)
	require.ErrorContains(t, r.agent.Wait(), "session_not_found")
}

// A connection can fail again before its session is back.
func TestAReconnectThatFailsAgain(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	attempts := 0
	r.gateway.handle(methodSessionResume, func(map[string]any) any {
		attempts++
		if attempts == 1 {
			r.gateway.drop()
			return noReply{}
		}
		return testSnapshot()
	})
	trap := r.clock.Trap().NewTimer("hermes", "reconnect")
	defer trap.Close()
	r.gateway.drop()
	for _, want := range []time.Duration{gatewayFirstBackoff, 2 * gatewayFirstBackoff} {
		call := trap.MustWait(t.Context())
		assert.Equal(t, want, call.Duration, "a connection that did not carry the session renews no wait")
		call.MustRelease(t.Context())
		r.advance(call.Duration)
	}
	r.eventually(func() bool { return r.gateway.connected() == 3 && r.ready() }, "the client did not recover")
	require.NoError(t, r.agent.gateway.call(t.Context(), methodPing, nil, nil))
	assert.False(t, r.agent.IsStopped())
}

// A gateway that closes each new connection must not start the attach command
// without an end.
func TestTheAgentEndsWhenNoConnectionCarriesTheSession(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.gateway.handle(methodSessionResume, func(map[string]any) any {
		r.gateway.drop()
		return noReply{}
	})
	trap := r.clock.Trap().NewTimer("hermes", "reconnect")
	defer trap.Close()
	r.gateway.drop()
	ended := make(chan error, 1)
	go func() { ended <- r.agent.Wait() }()
	var waited time.Duration
	for waited < gatewayReconnectLimit {
		call := trap.MustWait(t.Context())
		call.MustRelease(t.Context())
		r.advance(call.Duration)
		waited += call.Duration
	}
	require.ErrorContains(t, testutil.Receive(t, ended, "the end of the agent"), "closes each new connection")
}

func TestDialGateway(t *testing.T) {
	t.Parallel()
	var protocols []string
	selected := gatewaySubprotocol
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/api/ws", r.URL.Path)
		assert.Empty(t, r.Header.Get("Origin"), "the gateway refuses an origin from a local client")
		protocols = strings.Split(r.Header.Get("Sec-WebSocket-Protocol"), ",")
		conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{selected}})
		if err == nil {
			_ = conn.CloseNow()
		}
	}))
	defer server.Close()
	url := "ws" + strings.TrimPrefix(server.URL, "http") + "/api/ws"
	dial := func(verdict string, err error) (*websocket.Conn, attachment, error) {
		cli := hermesCLI{run: func(context.Context, providerkit.CLIRun) ([]byte, error) { return []byte(verdict), err }}
		return dialGateway(cli, time.Second)(t.Context())
	}
	conn, verdict, err := dial(`{"url":"`+url+`","protocols":["hermes-gateway-v1","hermes-gateway-ticket.abc"],"endpoint":{"profile_id":"/home/u/.hermes","instance_id":"i1"}}`, nil)
	require.NoError(t, err)
	_ = conn.CloseNow()
	assert.Equal(t, "/home/u/.hermes", verdict.Endpoint.ProfileID)
	assert.Equal(t, []string{"hermes-gateway-v1", "hermes-gateway-ticket.abc"}, protocols)

	_, _, err = dial("", errors.New("gateway stopped: no port"))
	require.ErrorContains(t, err, "no port")

	selected = "something-else"
	_, _, err = dial(`{"url":"`+url+`","protocols":["hermes-gateway-v1","hermes-gateway-ticket.secret"]}`, nil)
	require.ErrorContains(t, err, "did not select")
	assert.NotContains(t, err.Error(), "secret")

	server.Close()
	_, _, err = dial(`{"url":"`+url+`","protocols":["hermes-gateway-v1","hermes-gateway-ticket.secret"]}`, nil)
	require.ErrorContains(t, err, "open the Hermes gateway connection")
	assert.NotContains(t, err.Error(), "secret", "an error must not hold the ticket")
}
