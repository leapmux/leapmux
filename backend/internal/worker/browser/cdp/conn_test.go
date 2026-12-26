package cdp

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakeBrowser speaks the NUL-terminated framing on the far side of two
// in-process pipes. It hands each command to the test and writes whatever
// the test sends back.
type fakeBrowser struct {
	t        *testing.T
	commands chan map[string]any
	toConn   *io.PipeWriter
	fromConn *io.PipeReader
	writeMu  sync.Mutex
}

func newFake(t *testing.T, maxMessage int) (*fakeBrowser, *Conn) {
	t.Helper()
	connReads, fakeWrites := io.Pipe()
	fakeReads, connWrites := io.Pipe()
	f := &fakeBrowser{t: t, commands: make(chan map[string]any, 64), toConn: fakeWrites, fromConn: fakeReads}
	go func() {
		reader := bufio.NewReader(fakeReads)
		for {
			raw, err := reader.ReadBytes(0)
			if err != nil {
				close(f.commands)
				return
			}
			var cmd map[string]any
			if err := json.Unmarshal(raw[:len(raw)-1], &cmd); err != nil {
				close(f.commands)
				return
			}
			f.commands <- cmd
		}
	}()
	conn := newConn(connReads, connWrites, maxMessage)
	t.Cleanup(func() {
		_ = conn.Close()
		_ = fakeWrites.Close()
		_ = fakeReads.Close()
	})
	return f, conn
}

func (f *fakeBrowser) next(t *testing.T) map[string]any {
	t.Helper()
	select {
	case cmd, ok := <-f.commands:
		require.True(t, ok, "the connection closed its write side")
		return cmd
	case <-time.After(30 * time.Second):
		t.Fatal("no command arrived")
		return nil
	}
}

func (f *fakeBrowser) send(t *testing.T, msg any) {
	t.Helper()
	raw, err := json.Marshal(msg)
	if !assert.NoError(t, err) {
		return
	}
	f.writeMu.Lock()
	defer f.writeMu.Unlock()
	_, err = f.toConn.Write(append(raw, 0))
	assert.NoError(t, err)
}

func idOf(cmd map[string]any) int64 { return int64(cmd["id"].(float64)) }

type echoResult struct {
	Value string `json:"value"`
}

func TestConnCallReceivesItsResponse(t *testing.T) {
	t.Parallel()
	fake, conn := newFake(t, MaxMessageBytes)
	done := make(chan error, 1)
	var got echoResult
	go func() {
		done <- conn.Call(t.Context(), "S1", "Page.navigate", map[string]string{"url": "about:blank"}, &got)
	}()
	cmd := fake.next(t)
	assert.Equal(t, "Page.navigate", cmd["method"])
	assert.Equal(t, "S1", cmd["sessionId"])
	assert.Equal(t, map[string]any{"url": "about:blank"}, cmd["params"])
	fake.send(t, map[string]any{"id": idOf(cmd), "result": map[string]string{"value": "ok"}})
	require.NoError(t, <-done)
	assert.Equal(t, "ok", got.Value)
}

func TestConnCallOmitsAnAbsentSessionAndParams(t *testing.T) {
	t.Parallel()
	fake, conn := newFake(t, MaxMessageBytes)
	go func() { _ = conn.Call(t.Context(), "", "Browser.getVersion", nil, nil) }()
	cmd := fake.next(t)
	_, hasSession := cmd["sessionId"]
	_, hasParams := cmd["params"]
	assert.False(t, hasSession)
	assert.False(t, hasParams)
}

func TestConnConcurrentCallsGetTheirOwnResults(t *testing.T) {
	t.Parallel()
	fake, conn := newFake(t, MaxMessageBytes)
	results := make([]echoResult, 2)
	errs := make(chan error, 2)
	for i := range 2 {
		go func() {
			errs <- conn.Call(t.Context(), "", fmt.Sprintf("M.%d", i), nil, &results[i])
		}()
	}
	first, second := fake.next(t), fake.next(t)
	// Answer in reverse order of arrival.
	fake.send(t, map[string]any{"id": idOf(second), "result": map[string]string{"value": second["method"].(string)}})
	fake.send(t, map[string]any{"id": idOf(first), "result": map[string]string{"value": first["method"].(string)}})
	require.NoError(t, <-errs)
	require.NoError(t, <-errs)
	assert.Equal(t, "M.0", results[0].Value)
	assert.Equal(t, "M.1", results[1].Value)
}

func TestConnErrorResponseBecomesACDPError(t *testing.T) {
	t.Parallel()
	fake, conn := newFake(t, MaxMessageBytes)
	done := make(chan error, 1)
	go func() { done <- conn.Call(t.Context(), "", "DOM.resolveNode", nil, nil) }()
	cmd := fake.next(t)
	fake.send(t, map[string]any{"id": idOf(cmd), "error": map[string]any{"code": -32000, "message": "No node with given id found"}})
	err := <-done
	var cdpErr *Error
	require.ErrorAs(t, err, &cdpErr)
	assert.Equal(t, int64(-32000), cdpErr.Code)
	assert.Equal(t, "No node with given id found", cdpErr.Message)
}

func TestConnErrorResponseAcceptsNonStringDataWithoutFailingConn(t *testing.T) {
	t.Parallel()
	fake, conn := newFake(t, MaxMessageBytes)
	cases := []struct {
		label string
		data  any
		want  string
	}{
		{"object", map[string]any{"reason": "blocked"}, `{"reason":"blocked"}`},
		{"number", 42, "42"},
		{"array", []int{1, 2}, "[1,2]"},
		{"null", nil, ""},
		{"string", "detail", "detail"},
	}
	for _, tc := range cases {
		done := make(chan error, 1)
		go func() { done <- conn.Call(t.Context(), "", "DOM.resolveNode", nil, nil) }()
		cmd := fake.next(t)
		fake.send(t, map[string]any{"id": idOf(cmd), "error": map[string]any{"code": -32000, "message": "failed", "data": tc.data}})
		err := <-done
		var cdpErr *Error
		require.ErrorAs(t, err, &cdpErr, tc.label)
		assert.Equal(t, tc.want, cdpErr.Data, tc.label)
		assert.NoError(t, conn.Err(), "connection must stay alive after %s error.data", tc.label)
	}
}

func TestConnLateResponseNeverReachesAnotherCall(t *testing.T) {
	t.Parallel()
	fake, conn := newFake(t, MaxMessageBytes)
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- conn.Call(ctx, "", "Slow.call", nil, nil) }()
	slow := fake.next(t)
	cancel()
	require.ErrorIs(t, <-done, context.Canceled)

	var got echoResult
	go func() { done <- conn.Call(t.Context(), "", "Next.call", nil, &got) }()
	next := fake.next(t)
	assert.NotEqual(t, idOf(slow), idOf(next), "ids never repeat")
	// The late answer to the cancelled call arrives first; it must be dropped.
	fake.send(t, map[string]any{"id": idOf(slow), "result": map[string]string{"value": "late"}})
	fake.send(t, map[string]any{"id": idOf(next), "result": map[string]string{"value": "mine"}})
	require.NoError(t, <-done)
	assert.Equal(t, "mine", got.Value)
}

func TestConnCallCancelsWhileWritingOrWaitingForTheWriter(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		connReads, fakeWrites := io.Pipe()
		fakeReads, connWrites := io.Pipe()
		conn := NewConn(connReads, connWrites)
		defer func() { _ = fakeWrites.Close() }()
		defer func() { _ = fakeReads.Close() }()
		defer func() { _ = conn.Close() }()

		for i, method := range []string{"First.call", "Second.call"} {
			ctx, cancel := context.WithCancel(t.Context())
			done := make(chan error, 1)
			go func() { done <- conn.Call(ctx, "", method, nil, nil) }()
			synctest.Wait()
			cancel()
			synctest.Wait()
			select {
			case err := <-done:
				assert.ErrorIs(t, err, context.Canceled)
			default:
				t.Fatalf("call %d still waits after cancellation", i+1)
			}
			conn.mu.Lock()
			assert.Empty(t, conn.pending)
			conn.mu.Unlock()
		}

		reader := bufio.NewReader(fakeReads)
		message, err := reader.ReadBytes(0)
		require.NoError(t, err)
		assert.Contains(t, string(message), "First.call", "finish writing the frame that already began")
		go func() { _ = conn.Call(t.Context(), "", "Third.call", nil, nil) }()
		message, err = reader.ReadBytes(0)
		require.NoError(t, err)
		assert.Contains(t, string(message), "Third.call", "skip the cancelled call that never began writing")
	})
}

func TestConnEventsReachOnlyTheirSessionInOrder(t *testing.T) {
	t.Parallel()
	fake, conn := newFake(t, MaxMessageBytes)
	stalled := conn.Subscribe("A")
	t.Cleanup(stalled.Close)
	active := conn.Subscribe("B")
	t.Cleanup(active.Close)

	// Session A's subscriber reads nothing while 10,000 events arrive for it;
	// session B still receives its own events in order.
	const flood = 10_000
	go func() {
		for i := range flood {
			fake.send(t, map[string]any{"method": "Flood.event", "sessionId": "A", "params": map[string]int{"n": i}})
			if i%1000 == 0 {
				fake.send(t, map[string]any{"method": "Mark.event", "sessionId": "B", "params": map[string]int{"n": i}})
			}
		}
	}()
	for want := 0; want < flood; want += 1000 {
		event, ok := active.Next(t.Context())
		require.True(t, ok)
		assert.Equal(t, "B", event.SessionID)
		assert.Equal(t, "Mark.event", event.Method)
		var params struct{ N int }
		require.NoError(t, json.Unmarshal(event.Params, &params))
		assert.Equal(t, want, params.N)
	}
	for want := range flood {
		event, ok := stalled.Next(t.Context())
		require.True(t, ok)
		var params struct{ N int }
		require.NoError(t, json.Unmarshal(event.Params, &params))
		require.Equal(t, want, params.N)
	}
}

func TestConnSeveralStreamsOfOneSessionEachGetEveryEvent(t *testing.T) {
	t.Parallel()
	fake, conn := newFake(t, MaxMessageBytes)
	one, two := conn.Subscribe(""), conn.Subscribe("")
	fake.send(t, map[string]any{"method": "Target.targetCreated", "params": map[string]any{}})
	for _, s := range []*EventStream{one, two} {
		event, ok := s.Next(t.Context())
		require.True(t, ok)
		assert.Equal(t, "Target.targetCreated", event.Method)
	}
	one.Close()
	fake.send(t, map[string]any{"method": "Target.targetDestroyed", "params": map[string]any{}})
	event, ok := two.Next(t.Context())
	require.True(t, ok)
	assert.Equal(t, "Target.targetDestroyed", event.Method)
	_, ok = one.Next(t.Context())
	assert.False(t, ok, "a closed stream returns nothing")
}

func TestConnOversizedMessageFailsTheConnection(t *testing.T) {
	t.Parallel()
	const limit = 1024
	fake, conn := newFake(t, limit)
	done := make(chan error, 1)
	go func() { done <- conn.Call(t.Context(), "", "Pending.call", nil, nil) }()
	fake.next(t)
	events := conn.Subscribe("")

	// Written without a NUL, so the connection must stop at its cap. The
	// reader checks the size each time its 64 KiB buffer fills, so the write
	// is larger than that buffer.
	big := make([]byte, 200<<10)
	for i := range big {
		big[i] = 'x'
	}
	go func() {
		_, _ = fake.toConn.Write(big)
	}()
	err := <-done
	require.Error(t, err)
	assert.Contains(t, err.Error(), "larger than 1024 bytes")
	select {
	case <-conn.Done():
	case <-time.After(30 * time.Second):
		t.Fatal("Done did not close")
	}
	_, ok := events.Next(t.Context())
	assert.False(t, ok, "the end of the connection ends every stream")
	assert.Error(t, conn.Call(t.Context(), "", "After.end", nil, nil))
}

func TestConnAMessageExactlyAtTheCapIsAccepted(t *testing.T) {
	t.Parallel()
	const limit = 1024
	fake, conn := newFake(t, limit)
	stream := conn.Subscribe("")
	prefix := `{"method":"Big.event","params":{"v":"`
	suffix := `"}}`
	padding := make([]byte, limit-len(prefix)-len(suffix))
	for i := range padding {
		padding[i] = 'y'
	}
	go func() {
		_, _ = fake.toConn.Write(append([]byte(prefix+string(padding)+suffix), 0))
	}()
	event, ok := stream.Next(t.Context())
	require.True(t, ok)
	assert.Equal(t, "Big.event", event.Method)
}

func TestConnPeerCloseFailsEveryPendingCall(t *testing.T) {
	t.Parallel()
	fake, conn := newFake(t, MaxMessageBytes)
	done := make(chan error, 2)
	for range 2 {
		go func() { done <- conn.Call(t.Context(), "", "Pending.call", nil, nil) }()
	}
	fake.next(t)
	fake.next(t)
	require.NoError(t, fake.toConn.Close())
	for range 2 {
		err := <-done
		require.Error(t, err)
		assert.ErrorIs(t, err, ErrClosed, "got %v", err)
	}
	<-conn.Done()
	require.NoError(t, conn.Close())
	require.NoError(t, conn.Close(), "Close twice must not panic")
}

// TestConnStartWritesInOrderBeforeAnyAnswer models a target that waits for
// its debugger: it answers the first call only after the last one arrives,
// which a caller that waits for each answer in turn never sends.
func TestConnStartWritesInOrderBeforeAnyAnswer(t *testing.T) {
	t.Parallel()
	f, conn := newFake(t, MaxMessageBytes)
	first, err := conn.Start("child", "Runtime.enable", nil)
	require.NoError(t, err)
	second, err := conn.Start("child", "Runtime.runIfWaitingForDebugger", nil)
	require.NoError(t, err)

	enable := f.next(t)
	resume := f.next(t)
	assert.Equal(t, "Runtime.enable", enable["method"])
	assert.Equal(t, "Runtime.runIfWaitingForDebugger", resume["method"], "both calls are written before any answer")
	assert.Equal(t, "child", resume["sessionId"])

	f.send(t, map[string]any{"id": idOf(resume), "sessionId": "child", "result": map[string]any{}})
	f.send(t, map[string]any{"id": idOf(enable), "sessionId": "child", "result": map[string]any{"ok": true}})
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	var result struct {
		OK bool `json:"ok"`
	}
	require.NoError(t, first.Wait(ctx, &result))
	assert.True(t, result.OK)
	require.NoError(t, second.Wait(ctx, nil))
}

func TestConnStartAfterCloseFails(t *testing.T) {
	t.Parallel()
	_, conn := newFake(t, MaxMessageBytes)
	require.NoError(t, conn.Close())
	_, err := conn.Start("", "Browser.getVersion", nil)
	require.ErrorIs(t, err, ErrClosed)
}

func TestConnPendingWaitEndsWithItsContext(t *testing.T) {
	t.Parallel()
	f, conn := newFake(t, MaxMessageBytes)
	pending, err := conn.Start("", "Browser.getVersion", nil)
	require.NoError(t, err)
	cmd := f.next(t)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	require.ErrorIs(t, pending.Wait(ctx, nil), context.Canceled)
	// The forgotten id's late answer reaches no other call.
	f.send(t, map[string]any{"id": idOf(cmd), "result": map[string]any{"product": "late"}})
	next, err := conn.Start("", "Browser.getVersion", nil)
	require.NoError(t, err)
	cmd2 := f.next(t)
	f.send(t, map[string]any{"id": idOf(cmd2), "result": map[string]any{"product": "mine"}})
	var result struct {
		Product string `json:"product"`
	}
	require.NoError(t, next.Wait(t.Context(), &result))
	assert.Equal(t, "mine", result.Product)
}

// nextEvent reads the next message of a stream, or fails the test.
func nextEvent(t *testing.T, s *EventStream) Event {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	event, ok := s.Next(ctx)
	require.True(t, ok, "the stream ended or the wait timed out")
	return event
}

// TestConnStartToKeepsTheResponseInOrderWithTheEvents is the reason StartTo
// exists: a relay that reads a response from one channel and the events from
// another can pass on a response before the events that the browser sent
// first. A CDP client then sees, for example, an execution context of a frame
// that the frame tree it asked for does not hold yet.
func TestConnStartToKeepsTheResponseInOrderWithTheEvents(t *testing.T) {
	t.Parallel()
	f, conn := newFake(t, MaxMessageBytes)
	stream := conn.Subscribe("S1")
	t.Cleanup(stream.Close)
	id, err := conn.StartTo(t.Context(), stream, "S1", "Runtime.enable", json.RawMessage(`{"a":1}`))
	require.NoError(t, err)
	cmd := f.next(t)
	assert.Equal(t, id, idOf(cmd))
	assert.Equal(t, map[string]any{"a": float64(1)}, cmd["params"], "raw params are written as they are")

	f.send(t, map[string]any{"method": "Runtime.executionContextCreated", "sessionId": "S1", "params": map[string]any{"n": 1}})
	f.send(t, map[string]any{"id": id, "sessionId": "S1", "result": map[string]any{"done": true}})
	f.send(t, map[string]any{"method": "Runtime.consoleAPICalled", "sessionId": "S1", "params": map[string]any{"n": 2}})

	first := nextEvent(t, stream)
	assert.Equal(t, "Runtime.executionContextCreated", first.Method)
	assert.False(t, first.IsResponse())
	response := nextEvent(t, stream)
	require.True(t, response.IsResponse())
	assert.Equal(t, id, response.ID)
	assert.Equal(t, "S1", response.SessionID)
	assert.JSONEq(t, `{"done":true}`, string(response.Result))
	assert.Nil(t, response.Err)
	assert.Equal(t, "Runtime.consoleAPICalled", nextEvent(t, stream).Method)
}

func TestConnStartToDeliversABrowserError(t *testing.T) {
	t.Parallel()
	f, conn := newFake(t, MaxMessageBytes)
	stream := conn.Subscribe("")
	t.Cleanup(stream.Close)
	id, err := conn.StartTo(t.Context(), stream, "S9", "DOM.resolveNode", nil)
	require.NoError(t, err)
	cmd := f.next(t)
	_, hasParams := cmd["params"]
	assert.False(t, hasParams, "nil params are left out")
	f.send(t, map[string]any{"id": id, "sessionId": "S9", "error": map[string]any{"code": -32000, "message": "No node", "data": "detail"}})
	// The stream follows only the browser's session, but the response of its
	// own call reaches it whatever session the call went to.
	response := nextEvent(t, stream)
	require.True(t, response.IsResponse())
	require.NotNil(t, response.Err)
	assert.Equal(t, &Error{Code: -32000, Message: "No node", Data: "detail"}, response.Err)
	assert.Empty(t, response.Result)
}

func TestEventStreamFollowsSeveralSessions(t *testing.T) {
	t.Parallel()
	f, conn := newFake(t, MaxMessageBytes)
	stream := conn.Subscribe("")
	t.Cleanup(stream.Close)
	stream.Follow("A")
	stream.Follow("A") // a second Follow of one session adds nothing
	f.send(t, map[string]any{"method": "Root.event"})
	f.send(t, map[string]any{"method": "A.event", "sessionId": "A"})
	f.send(t, map[string]any{"method": "B.event", "sessionId": "B"})
	f.send(t, map[string]any{"method": "A.second", "sessionId": "A"})
	assert.Equal(t, "Root.event", nextEvent(t, stream).Method)
	a := nextEvent(t, stream)
	assert.Equal(t, "A.event", a.Method)
	assert.Equal(t, "A", a.SessionID)
	assert.Equal(t, "A.second", nextEvent(t, stream).Method, "an event of a session that the stream does not follow is skipped, and a session followed twice delivers once")

	stream.Unfollow("A")
	f.send(t, map[string]any{"method": "A.third", "sessionId": "A"})
	f.send(t, map[string]any{"method": "Root.second"})
	assert.Equal(t, "Root.second", nextEvent(t, stream).Method, "Unfollow stops the session's events")
}

func TestEventStreamCloseDropsTheResponsesOfItsCalls(t *testing.T) {
	t.Parallel()
	f, conn := newFake(t, MaxMessageBytes)
	stream := conn.Subscribe("")
	id, err := conn.StartTo(t.Context(), stream, "", "Slow.call", nil)
	require.NoError(t, err)
	f.next(t)
	stream.Close()
	stream.Follow("late") // a closed stream follows nothing
	conn.mu.Lock()
	_, pending := conn.pending[id]
	_, followed := conn.streams["late"]
	conn.mu.Unlock()
	assert.False(t, pending, "the close forgets the stream's calls")
	assert.False(t, followed, "a closed stream follows no session")

	// The late response reaches no other call.
	var got echoResult
	done := make(chan error, 1)
	go func() { done <- conn.Call(t.Context(), "", "Next.call", nil, &got) }()
	next := f.next(t)
	f.send(t, map[string]any{"id": id, "result": map[string]string{"value": "late"}})
	f.send(t, map[string]any{"id": idOf(next), "result": map[string]string{"value": "mine"}})
	require.NoError(t, <-done)
	assert.Equal(t, "mine", got.Value)
}

func TestConnEndEndsAStreamWithACallInFlight(t *testing.T) {
	t.Parallel()
	f, conn := newFake(t, MaxMessageBytes)
	stream := conn.Subscribe("S1")
	_, err := conn.StartTo(t.Context(), stream, "S1", "Pending.call", nil)
	require.NoError(t, err)
	f.next(t)
	require.NoError(t, conn.Close())
	_, ok := stream.Next(t.Context())
	assert.False(t, ok, "the end of the connection ends the stream")
	stream.Follow("S2") // the connection ended; Follow must not panic
	stream.Close()
	_, err = conn.StartTo(t.Context(), stream, "S1", "After.end", nil)
	require.ErrorIs(t, err, ErrClosed)
}

func TestErrorFormatsItsMessageCodeAndData(t *testing.T) {
	t.Parallel()
	assert.Equal(t, "cdp: No node (-32000)", (&Error{Code: -32000, Message: "No node"}).Error())
	assert.Equal(t, "cdp: No node (-32000): detail", (&Error{Code: -32000, Message: "No node", Data: "detail"}).Error())
}

func TestDecodeEventReadsTheParams(t *testing.T) {
	t.Parallel()
	var got struct {
		FrameID string `json:"frameId"`
		Name    string `json:"name"`
	}
	require.NoError(t, DecodeEvent(Event{Method: "Page.lifecycleEvent", Params: json.RawMessage(`{"frameId":"F1","name":"load"}`)}, &got))
	assert.Equal(t, "F1", got.FrameID)
	assert.Equal(t, "load", got.Name)
	assert.Error(t, DecodeEvent(Event{Params: json.RawMessage(`{"frameId":`)}, &got), "truncated params")
}

// failingWriter is the Worker's end of a pipe whose reader went away.
type failingWriter struct{ err error }

func (w failingWriter) Write([]byte) (int, error) { return 0, w.err }
func (failingWriter) Close() error                { return nil }

func TestConnWriteFailureEndsTheConnection(t *testing.T) {
	t.Parallel()
	reads, writes := io.Pipe()
	t.Cleanup(func() { _ = writes.Close() })
	broken := errors.New("broken pipe")
	conn := newConn(reads, failingWriter{err: broken}, MaxMessageBytes)
	stream := conn.Subscribe("")

	err := conn.Call(t.Context(), "", "Browser.getVersion", nil, nil)
	require.ErrorIs(t, err, broken)
	assert.Contains(t, err.Error(), "cdp: write:")
	select {
	case <-conn.Done():
	case <-time.After(30 * time.Second):
		t.Fatal("a write that failed did not end the connection")
	}
	require.ErrorIs(t, conn.Err(), broken, "Err states why the connection ended")
	_, ok := stream.Next(t.Context())
	assert.False(t, ok, "the end of the connection ends every stream")
	_, err = conn.Start("", "Browser.getVersion", nil)
	require.ErrorIs(t, err, broken, "a later call fails with the same cause")
	conn.mu.Lock()
	assert.Empty(t, conn.pending, "the failed call left no pending id")
	conn.mu.Unlock()
}

// A call whose params cannot be encoded fails alone: nothing reaches the
// browser, its id is forgotten, and the connection keeps working.
func TestConnCallWithParamsThatDoNotEncodeFailsAlone(t *testing.T) {
	t.Parallel()
	f, conn := newFake(t, MaxMessageBytes)
	_, err := conn.Start("", "Runtime.evaluate", map[string]any{"bad": make(chan int)})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "cdp: encode Runtime.evaluate")
	conn.mu.Lock()
	assert.Empty(t, conn.pending)
	conn.mu.Unlock()
	assert.NoError(t, conn.Err(), "the connection still runs")

	done := make(chan error, 1)
	var got echoResult
	go func() { done <- conn.Call(t.Context(), "", "Next.call", nil, &got) }()
	cmd := f.next(t)
	assert.Equal(t, "Next.call", cmd["method"], "the call that failed to encode never reached the browser")
	f.send(t, map[string]any{"id": idOf(cmd), "result": map[string]string{"value": "ok"}})
	require.NoError(t, <-done)
	assert.Equal(t, "ok", got.Value)
}

func TestPendingWaitReportsAResultThatDoesNotDecode(t *testing.T) {
	t.Parallel()
	f, conn := newFake(t, MaxMessageBytes)
	pending, err := conn.Start("", "Browser.getVersion", nil)
	require.NoError(t, err)
	cmd := f.next(t)
	f.send(t, map[string]any{"id": idOf(cmd), "result": map[string]any{"value": 42}})
	var got echoResult
	err = pending.Wait(t.Context(), &got)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "cdp: decode the result of Browser.getVersion")
	assert.NoError(t, conn.Err(), "a result that does not decode fails only its call")
}

func TestPendingWaitWithANilResultIgnoresTheResult(t *testing.T) {
	t.Parallel()
	f, conn := newFake(t, MaxMessageBytes)
	pending, err := conn.Start("", "Browser.getVersion", nil)
	require.NoError(t, err)
	cmd := f.next(t)
	f.send(t, map[string]any{"id": idOf(cmd), "result": map[string]any{"value": 42}})
	require.NoError(t, pending.Wait(t.Context(), nil))
}

func TestPendingWaitUntilEndsWhenItsStopCloses(t *testing.T) {
	t.Parallel()
	f, conn := newFake(t, MaxMessageBytes)
	pending, err := conn.Start("", "Slow.call", nil)
	require.NoError(t, err)
	slow := f.next(t)
	stop := make(chan struct{})
	close(stop)
	require.ErrorIs(t, pending.WaitUntil(t.Context(), stop, nil), ErrStopped)
	conn.mu.Lock()
	_, waiting := conn.pending[idOf(slow)]
	conn.mu.Unlock()
	assert.False(t, waiting, "a stopped wait forgets its id")

	// The late answer to the stopped call reaches no other call.
	next, err := conn.Start("", "Next.call", nil)
	require.NoError(t, err)
	cmd := f.next(t)
	f.send(t, map[string]any{"id": idOf(slow), "result": map[string]string{"value": "late"}})
	f.send(t, map[string]any{"id": idOf(cmd), "result": map[string]string{"value": "mine"}})
	var got echoResult
	require.NoError(t, next.WaitUntil(t.Context(), make(chan struct{}), &got))
	assert.Equal(t, "mine", got.Value)
}

func TestConnSubscribeAfterTheEndReturnsAnEndedStream(t *testing.T) {
	t.Parallel()
	_, conn := newFake(t, MaxMessageBytes)
	require.NoError(t, conn.Close())
	stream := conn.Subscribe("S1")
	// Next returns at once, with no context that ends.
	_, ok := stream.Next(context.Background())
	assert.False(t, ok)
	stream.Unfollow("S1") // the connection ended; Unfollow must not panic
	stream.Close()
	conn.mu.Lock()
	assert.Nil(t, conn.streams, "an ended connection lists no stream")
	conn.mu.Unlock()
}

// A message longer than the reader's 64 KiB buffer arrives whole, and a
// message that grew the buffer past 1 MiB does not corrupt the next one.
func TestConnReassemblesAMessageLargerThanTheReadBuffer(t *testing.T) {
	t.Parallel()
	f, conn := newFake(t, 4<<20)
	stream := conn.Subscribe("")
	t.Cleanup(stream.Close)
	for _, size := range []int{200 << 10, 2 << 20} {
		value := strings.Repeat("z", size)
		f.send(t, map[string]any{"method": "Big.event", "params": map[string]any{"v": value}})
		f.send(t, map[string]any{"method": "Small.event", "params": map[string]any{"v": "s"}})
		big := nextEvent(t, stream)
		assert.Equal(t, "Big.event", big.Method)
		var params struct{ V string }
		require.NoError(t, json.Unmarshal(big.Params, &params))
		assert.Len(t, params.V, size)
		small := nextEvent(t, stream)
		assert.Equal(t, "Small.event", small.Method)
		assert.JSONEq(t, `{"v":"s"}`, string(small.Params))
	}
}

func TestConnMessageThatIsNotJSONFailsTheConnection(t *testing.T) {
	t.Parallel()
	f, conn := newFake(t, MaxMessageBytes)
	done := make(chan error, 1)
	go func() { done <- conn.Call(t.Context(), "", "Pending.call", nil, nil) }()
	f.next(t)
	_, err := f.toConn.Write([]byte("not json\x00"))
	require.NoError(t, err)
	err = <-done
	require.Error(t, err)
	assert.Contains(t, err.Error(), "cdp: decode a message")
	<-conn.Done()
	assert.Contains(t, conn.Err().Error(), "cdp: decode a message")
}

// A message with neither an id nor a method is skipped; the connection
// delivers the next one.
func TestConnSkipsAMessageWithNoIDAndNoMethod(t *testing.T) {
	t.Parallel()
	f, conn := newFake(t, MaxMessageBytes)
	stream := conn.Subscribe("")
	t.Cleanup(stream.Close)
	f.send(t, map[string]any{"params": map[string]any{"n": 1}})
	f.send(t, map[string]any{"method": "After.event"})
	assert.Equal(t, "After.event", nextEvent(t, stream).Method)
	assert.NoError(t, conn.Err())
}

func TestEventStreamUnfollowOfASessionItDoesNotFollowChangesNothing(t *testing.T) {
	t.Parallel()
	f, conn := newFake(t, MaxMessageBytes)
	stream := conn.Subscribe("A")
	t.Cleanup(stream.Close)
	other := conn.Subscribe("B")
	t.Cleanup(other.Close)
	stream.Unfollow("B")
	conn.mu.Lock()
	assert.Len(t, conn.streams["B"], 1, "the other stream still follows B")
	conn.mu.Unlock()
	f.send(t, map[string]any{"method": "A.event", "sessionId": "A"})
	f.send(t, map[string]any{"method": "B.event", "sessionId": "B"})
	assert.Equal(t, "A.event", nextEvent(t, stream).Method)
	assert.Equal(t, "B.event", nextEvent(t, other).Method)
}

func TestEventStreamNextEndsWithItsContext(t *testing.T) {
	t.Parallel()
	_, conn := newFake(t, MaxMessageBytes)
	stream := conn.Subscribe("")
	t.Cleanup(stream.Close)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, ok := stream.Next(ctx)
	assert.False(t, ok)
	assert.NoError(t, conn.Err(), "the end of a wait does not end the connection")
}

func TestEventStreamTryNextNeverWaits(t *testing.T) {
	t.Parallel()
	f, conn := newFake(t, MaxMessageBytes)
	stream := conn.Subscribe("")
	t.Cleanup(stream.Close)
	_, ok := stream.TryNext()
	assert.False(t, ok, "an empty queue")

	marker := conn.Subscribe("")
	t.Cleanup(marker.Close)
	for _, method := range []string{"First.event", "Second.event"} {
		f.send(t, map[string]any{"method": method})
	}
	// The reader pushes each event to every stream before it reads the next
	// message, so once the marker stream holds the second event, so does the
	// stream under test.
	nextEvent(t, marker)
	nextEvent(t, marker)
	first, ok := stream.TryNext()
	require.True(t, ok)
	assert.Equal(t, "First.event", first.Method)
	second, ok := stream.TryNext()
	require.True(t, ok)
	assert.Equal(t, "Second.event", second.Method)
	_, ok = stream.TryNext()
	assert.False(t, ok, "the queue is empty again")
}

// A push that reaches a stream after its close, as the reader's copy of the
// stream list allows, queues nothing.
func TestEventStreamDropsAPushAfterItsClose(t *testing.T) {
	t.Parallel()
	_, conn := newFake(t, MaxMessageBytes)
	stream := conn.Subscribe("")
	stream.Close()
	stream.push(Event{Method: "Late.event"})
	_, ok := stream.TryNext()
	assert.False(t, ok)
}

func TestConnCloseWakesAStreamThatUnfollowedAllSessions(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		_, conn := newFake(t, MaxMessageBytes)
		stream := conn.Subscribe("A")
		defer stream.Close()
		stream.Unfollow("A")
		result := make(chan bool, 1)
		go func() {
			_, ok := stream.Next(t.Context())
			result <- ok
		}()
		synctest.Wait()
		require.NoError(t, conn.Close())
		synctest.Wait()
		select {
		case ok := <-result:
			assert.False(t, ok)
		default:
			t.Fatal("Next still waits after the connection closed")
		}
	})
}

func TestConnStartToRefusesAnUnavailableEventStream(t *testing.T) {
	t.Parallel()
	fake, conn := newFake(t, MaxMessageBytes)
	_, otherConn := newFake(t, MaxMessageBytes)
	foreign := otherConn.Subscribe("")
	defer foreign.Close()
	closed := conn.Subscribe("")
	closed.Close()
	for _, stream := range []*EventStream{nil, foreign, closed} {
		_, err := conn.StartTo(t.Context(), stream, "", "Unavailable.call", nil)
		require.Error(t, err)
	}
	stream := conn.Subscribe("")
	defer stream.Close()
	id, err := conn.StartTo(t.Context(), stream, "", "Live.call", nil)
	require.NoError(t, err)
	cmd := fake.next(t)
	assert.Equal(t, "Live.call", cmd["method"])
	fake.send(t, map[string]any{"id": id, "result": map[string]any{}})
	assert.Equal(t, id, nextEvent(t, stream).ID)
}

func TestUnreadCDPStreamLimitsItsQueuedEvents(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		label      string
		maxMessage int
		event      string
		count      int
	}{
		{"bytes", 1024, `{"method":"Page.event","params":{"data":"` + strings.Repeat("a", 700) + `"}}`, 2},
		{"count", MaxMessageBytes, `{"method":"Page.event"}`, maxQueuedEvents + 1},
	} {
		t.Run(tc.label, func(t *testing.T) {
			t.Parallel()
			_, conn := newFake(t, tc.maxMessage)
			stream := conn.Subscribe("")
			defer stream.Close()
			for range tc.count - 1 {
				conn.dispatch([]byte(tc.event))
			}
			require.NoError(t, conn.Err())
			conn.dispatch([]byte(tc.event))
			require.ErrorContains(t, conn.Err(), "event stream queue limit exceeded")
			_, ok := stream.TryNext()
			assert.False(t, ok, "the overflow releases the unread events")
		})
	}
}

func TestConnReportsThePeerClosingItsCommandPipe(t *testing.T) {
	t.Parallel()
	pipes, err := NewPipes()
	require.NoError(t, err)
	t.Cleanup(pipes.Close)
	conn := pipes.Conn()
	t.Cleanup(func() { _ = conn.Close() })
	// The reader of commands ends while the response pipe stays open.
	require.NoError(t, pipes.childReader.Close())
	// A process that a parallel test forks holds a copy of the closed end until
	// its exec. A command in that time reaches the pipe, and no response arrives.
	// Repeat the command until the copy is gone.
	require.Eventually(t, func() bool {
		ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
		defer cancel()
		err = conn.Call(ctx, "", "Browser.getVersion", nil, nil)
		return !errors.Is(err, context.DeadlineExceeded)
	}, 30*time.Second, time.Millisecond)
	require.ErrorIs(t, err, ErrClosed)
	var writeError *os.PathError
	require.ErrorAs(t, err, &writeError)
	assert.Equal(t, "write", writeError.Op)
}

func TestEventStreamRingBufferOrderAndZeroAllocSteadyState(t *testing.T) {
	_, conn := newFake(t, MaxMessageBytes)
	stream := conn.Subscribe("")
	defer stream.Close()

	// Exercise FIFO ordering across wrap-around and dynamic growth.
	for i := range 20 {
		require.True(t, stream.push(Event{Method: fmt.Sprintf("m-%d", i)}))
	}
	for i := range 10 {
		ev, ok := stream.TryNext()
		require.True(t, ok)
		assert.Equal(t, fmt.Sprintf("m-%d", i), ev.Method)
	}
	for i := 20; i < 60; i++ {
		require.True(t, stream.push(Event{Method: fmt.Sprintf("m-%d", i)}))
	}
	for i := 10; i < 60; i++ {
		ev, ok := stream.TryNext()
		require.True(t, ok)
		assert.Equal(t, fmt.Sprintf("m-%d", i), ev.Method)
	}
	_, ok := stream.TryNext()
	assert.False(t, ok)

	// Prime the steady-state buffer, then verify 1-in-1-out allocates 0 times.
	ev := Event{Method: "Page.frameNavigated"}
	require.True(t, stream.push(ev))
	_, ok = stream.TryNext()
	require.True(t, ok)
	allocs := testing.AllocsPerRun(1000, func() {
		stream.push(ev)
		stream.TryNext()
	})
	assert.Zero(t, allocs, "steady-state 1-in-1-out must not allocate per event")

	// Oversized burst buffer is released once drained.
	for i := range maxRetainedEventQueueCap + 32 {
		require.True(t, stream.push(Event{Method: fmt.Sprintf("b-%d", i)}))
	}
	for range maxRetainedEventQueueCap + 32 {
		_, ok := stream.TryNext()
		require.True(t, ok)
	}
	stream.mu.Lock()
	assert.Nil(t, stream.queue, "oversized burst buffer should be released after drain")
	stream.mu.Unlock()
}

func TestSubscribeWithOverflowClosesOnlyTheStalledStream(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		label      string
		maxMessage int
		event      string
		count      int
	}{
		{"bytes", 1024, `{"method":"Page.event","params":{"data":"` + strings.Repeat("a", 700) + `"}}`, 2},
		{"count", MaxMessageBytes, `{"method":"Page.event"}`, maxQueuedEvents + 1},
	} {
		t.Run(tc.label, func(t *testing.T) {
			t.Parallel()
			_, conn := newFake(t, tc.maxMessage)
			overflowed := make(chan struct{}, 2)
			slow := conn.SubscribeWithOverflow("", func() {
				overflowed <- struct{}{}
			})
			defer slow.Close()
			healthy := conn.Subscribe("")
			defer healthy.Close()

			for range tc.count - 1 {
				conn.dispatch([]byte(tc.event))
				_, ok := healthy.TryNext()
				require.True(t, ok)
			}
			assert.False(t, slow.Overflowed())
			require.NoError(t, conn.Err())

			// One more event overflows slow only; healthy still gets it and conn survives.
			conn.dispatch([]byte(tc.event))
			ev, ok := healthy.TryNext()
			require.True(t, ok, "healthy stream must still receive the event that overflowed slow")
			assert.Equal(t, "Page.event", ev.Method)

			assert.True(t, slow.Overflowed())
			_, ok = slow.TryNext()
			assert.False(t, ok, "overflow drops slow's queued events")
			_, ok = slow.Next(t.Context())
			assert.False(t, ok, "Next returns false after overflow")
			require.NoError(t, conn.Err(), "shared connection must remain open")

			select {
			case <-overflowed:
			case <-t.Context().Done():
				t.Fatal("onOverflow callback did not run")
			}

			// Further events keep reaching healthy without re-invoking onOverflow.
			conn.dispatch([]byte(`{"method":"Page.after"}`))
			ev, ok = healthy.TryNext()
			require.True(t, ok)
			assert.Equal(t, "Page.after", ev.Method)
			select {
			case <-overflowed:
				t.Fatal("onOverflow must run at most once")
			default:
			}
		})
	}
}
