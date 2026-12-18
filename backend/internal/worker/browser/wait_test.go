package browser

import (
	"context"
	"encoding/json"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/testutil"
	cdpconn "github.com/leapmux/leapmux/internal/worker/browser/cdp"
)

type testWaitOutcome struct {
	response *leapmuxv1.WaitForBrowserResponse
	err      error
}

func TestWaitForTextThatAppearsLater(t *testing.T) {
	t.Parallel()
	clock := testutil.NewQuartzMock(t)
	ctx := testutil.DeadlineContext(t)
	f := newSessionFixture(t, clock)
	s := f.session("tab-wait-text", "")
	f.open(s)
	// The text appears at the fourth check: after three polls of 100 ms.
	var checks atomic.Int32
	f.server.hook("Runtime.evaluate", func(json.RawMessage) (any, error) {
		return map[string]any{"result": map[string]any{"type": "boolean", "value": checks.Add(1) >= 4}}, nil
	})
	polls := clock.Trap().NewTimer("browser", "wait-poll")
	defer polls.Close()
	done := make(chan testWaitOutcome, 1)
	go func() {
		resp, err := s.Wait(t.Context(), &leapmuxv1.WaitForBrowserRequest{Condition: &leapmuxv1.WaitForBrowserRequest_Text{Text: "Saved"}})
		done <- testWaitOutcome{response: resp, err: err}
	}()
	for range 3 {
		polls.MustWait(ctx).MustRelease(ctx)
		clock.Advance(waitPoll).MustWait(ctx)
	}
	outcome := testutil.Receive(t, done, "the browser wait result")
	require.NoError(t, outcome.err)
	resp := outcome.response
	assert.True(t, resp.GetMet())
	assert.Equal(t, int64(300), resp.GetElapsedMs())
	assert.Equal(t, int32(4), checks.Load())
	assert.Equal(t, "p1", resp.GetTarget().GetPageId())
}

func TestWaitTimesOutDuringAnEvaluation(t *testing.T) {
	t.Parallel()
	clock := testutil.NewQuartzMock(t)
	ctx := testutil.DeadlineContext(t)
	f := newSessionFixture(t, clock)
	s := f.session("tab-wait-evaluation", "")
	f.open(s)
	started, release := make(chan struct{}), make(chan struct{})
	f.server.hook("Runtime.evaluate", func(json.RawMessage) (any, error) {
		close(started)
		<-release
		return map[string]any{"result": map[string]any{"type": "boolean", "value": true}}, nil
	})
	defer close(release)
	done := make(chan *leapmuxv1.WaitForBrowserResponse, 1)
	go func() {
		resp, err := s.Wait(ctx, &leapmuxv1.WaitForBrowserRequest{
			TimeoutMs: 100,
			Condition: &leapmuxv1.WaitForBrowserRequest_Text{Text: "Saved"},
		})
		assert.NoError(t, err)
		done <- resp
	}()
	testutil.Receive(t, started, "the evaluation to start")
	clock.Advance(100 * time.Millisecond).MustWait(ctx)
	var resp *leapmuxv1.WaitForBrowserResponse
	select {
	case resp = <-done:
	case <-ctx.Done():
		t.Fatal("the wait did not return while Chromium still held its reply")
	}
	require.NotNil(t, resp)
	assert.False(t, resp.GetMet(), "an evaluation that finishes after the deadline cannot satisfy the wait")
	assert.Equal(t, int64(100), resp.GetElapsedMs())
}

func TestWaitTimeoutDefaultsAndLimits(t *testing.T) {
	t.Parallel()
	clock := testutil.NewQuartzMock(t)
	ctx := testutil.DeadlineContext(t)
	f := newSessionFixture(t, clock)
	s := f.session("tab-wait-timeout", "")
	f.open(s)
	deadlines := clock.Trap().NewTimer("browser", "wait")
	defer deadlines.Close()
	done := make(chan testWaitOutcome, 1)
	go func() {
		resp, err := s.Wait(t.Context(), &leapmuxv1.WaitForBrowserRequest{Condition: &leapmuxv1.WaitForBrowserRequest_UrlContains{UrlContains: "/never"}})
		done <- testWaitOutcome{response: resp, err: err}
	}()
	call := deadlines.MustWait(ctx)
	assert.Equal(t, defaultWaitTimeout, call.Duration, "timeout_ms 0 selects 30 s")
	call.MustRelease(ctx)
	clock.Advance(defaultWaitTimeout).MustWait(ctx)
	outcome := testutil.Receive(t, done, "the browser wait result")
	require.NoError(t, outcome.err)
	resp := outcome.response
	assert.False(t, resp.GetMet(), "a timeout is met = false, not an error")
	assert.Equal(t, defaultWaitTimeout.Milliseconds(), resp.GetElapsedMs())

	for _, ms := range []int32{-1, 200_000} {
		_, err := s.Wait(t.Context(), &leapmuxv1.WaitForBrowserRequest{TimeoutMs: ms, Condition: &leapmuxv1.WaitForBrowserRequest_UrlContains{UrlContains: "x"}})
		var argErr *ArgumentError
		require.ErrorAs(t, err, &argErr, "timeout_ms %d", ms)
	}
	for _, req := range []*leapmuxv1.WaitForBrowserRequest{
		{},
		{Condition: &leapmuxv1.WaitForBrowserRequest_Text{}},
		{Condition: &leapmuxv1.WaitForBrowserRequest_Selector{Selector: " "}},
		{Condition: &leapmuxv1.WaitForBrowserRequest_AgentControl{}},
		{Condition: &leapmuxv1.WaitForBrowserRequest_DelayMs{DelayMs: -5}},
	} {
		_, err := s.Wait(t.Context(), req)
		var argErr *ArgumentError
		require.ErrorAs(t, err, &argErr, "request %v", req)
	}
}

// A wait for the agents' control ends unmet at its timeout while the user
// controls, and ends met at the hand-back, without opening a browser.
func TestWaitForAgentControl(t *testing.T) {
	t.Parallel()
	clock := testutil.NewQuartzMock(t)
	ctx := testutil.DeadlineContext(t)
	f := newSessionFixture(t, clock)
	s := f.session("tab-wait-control", "agent-tab")
	s.SetController(leapmuxv1.BrowserController_BROWSER_CONTROLLER_USER)
	deadlines := clock.Trap().NewTimer("browser", "wait")
	defer deadlines.Close()
	wait := func(timeoutMs int32) <-chan *leapmuxv1.WaitForBrowserResponse {
		done := make(chan *leapmuxv1.WaitForBrowserResponse, 1)
		go func() {
			resp, err := s.Wait(t.Context(), &leapmuxv1.WaitForBrowserRequest{TimeoutMs: timeoutMs, Condition: &leapmuxv1.WaitForBrowserRequest_AgentControl{AgentControl: true}})
			assert.NoError(t, err)
			done <- resp
		}()
		return done
	}
	result := func(done <-chan *leapmuxv1.WaitForBrowserResponse) *leapmuxv1.WaitForBrowserResponse {
		t.Helper()
		select {
		case resp := <-done:
			return resp
		case <-ctx.Done():
			t.Fatal("the wait did not end")
			return nil
		}
	}

	done := wait(1000)
	deadlines.MustWait(ctx).MustRelease(ctx)
	clock.Advance(time.Second).MustWait(ctx)
	resp := result(done)
	assert.False(t, resp.GetMet(), "the user still controls at the timeout")
	assert.Equal(t, int64(1000), resp.GetElapsedMs())
	assert.Equal(t, "tab-wait-control", resp.GetTarget().GetTabId())
	assert.Empty(t, resp.GetTarget().GetPageId(), "a wait for control reads no page")

	done = wait(0)
	deadlines.MustWait(ctx).MustRelease(ctx)
	s.SetController(leapmuxv1.BrowserController_BROWSER_CONTROLLER_AGENT)
	resp = result(done)
	assert.True(t, resp.GetMet())
	assert.Zero(t, resp.GetElapsedMs(), "the hand-back ends the wait at once")
	assert.Equal(t, "tab-wait-control", resp.GetTarget().GetTabId())
	assert.Zero(t, f.server.called("Target.createBrowserContext"), "a wait for control opens no browser")
}

func TestWaitForTheLoadStateAndTheURL(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-wait-load", "")
	f.open(s)
	_, err := s.Act(t.Context(), Actor{User: true}, navigate("https://example.com/done"), ActionOptions{})
	require.NoError(t, err)
	for _, req := range []*leapmuxv1.WaitForBrowserRequest{
		{Condition: &leapmuxv1.WaitForBrowserRequest_Load{Load: leapmuxv1.BrowserLoadState_BROWSER_LOAD_STATE_DOM_CONTENT_LOADED}},
		{Condition: &leapmuxv1.WaitForBrowserRequest_Load{}},
		{Condition: &leapmuxv1.WaitForBrowserRequest_UrlContains{UrlContains: "/done"}},
	} {
		resp, err := s.Wait(t.Context(), req)
		require.NoError(t, err)
		assert.True(t, resp.GetMet(), "request %v", req)
	}
}

func TestWaitDelay(t *testing.T) {
	t.Parallel()
	clock := testutil.NewQuartzMock(t)
	ctx := testutil.DeadlineContext(t)
	f := newSessionFixture(t, clock)
	s := f.session("tab-wait-delay", "")
	for _, tc := range []struct {
		delay, timeout int32
		met            bool
		elapsed        time.Duration
	}{
		{delay: 500, met: true, elapsed: 500 * time.Millisecond},
		{delay: 2000, timeout: 1000, met: false, elapsed: time.Second},
	} {
		trap := clock.Trap().NewTimer("browser", "wait")
		done := make(chan testWaitOutcome, 1)
		go func() {
			resp, err := s.Wait(t.Context(), &leapmuxv1.WaitForBrowserRequest{TimeoutMs: tc.timeout, Condition: &leapmuxv1.WaitForBrowserRequest_DelayMs{DelayMs: tc.delay}})
			done <- testWaitOutcome{response: resp, err: err}
		}()
		call := trap.MustWait(ctx)
		assert.Equal(t, tc.elapsed, call.Duration)
		call.MustRelease(ctx)
		trap.Close()
		clock.Advance(tc.elapsed).MustWait(ctx)
		outcome := testutil.Receive(t, done, "the browser wait result")
		require.NoError(t, outcome.err)
		resp := outcome.response
		assert.Equal(t, tc.met, resp.GetMet())
		assert.Equal(t, tc.elapsed.Milliseconds(), resp.GetElapsedMs())
	}
	assert.Zero(t, f.server.called("Target.createBrowserContext"), "a delay opens no browser")
}

// A read of the page's text that fails, as one during a navigation does,
// counts as not met: the wait polls again and reads the new document. A
// wait for text to go ends when the text is gone.
func TestWaitForTextChecksAgainAfterAFailedRead(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		req     *leapmuxv1.WaitForBrowserRequest
		answers []any
	}{
		{"text", &leapmuxv1.WaitForBrowserRequest{Condition: &leapmuxv1.WaitForBrowserRequest_Text{Text: "Saved"}}, []any{errors.New("Inspected target navigated or closed"), false, true}},
		{"text gone", &leapmuxv1.WaitForBrowserRequest{Condition: &leapmuxv1.WaitForBrowserRequest_TextGone{TextGone: "Saving"}}, []any{true, errors.New("Inspected target navigated or closed"), false}},
		{"selector", &leapmuxv1.WaitForBrowserRequest{Condition: &leapmuxv1.WaitForBrowserRequest_Selector{Selector: "#done"}}, []any{false, errors.New("Inspected target navigated or closed"), true}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			clock := testutil.NewQuartzMock(t)
			ctx := testutil.DeadlineContext(t)
			f := newSessionFixture(t, clock)
			s := f.session("tab-wait-retry", "")
			f.open(s)
			var reads atomic.Int32
			f.server.hook("Runtime.evaluate", func(json.RawMessage) (any, error) {
				answer := tc.answers[min(int(reads.Add(1))-1, len(tc.answers)-1)]
				if err, ok := answer.(error); ok {
					return nil, err
				}
				return map[string]any{"result": map[string]any{"type": "boolean", "value": answer}}, nil
			})
			polls := clock.Trap().NewTimer("browser", "wait-poll")
			defer polls.Close()
			done := make(chan *leapmuxv1.WaitForBrowserResponse, 1)
			go func() {
				resp, err := s.Wait(t.Context(), tc.req)
				assert.NoError(t, err)
				done <- resp
			}()
			for range len(tc.answers) - 1 {
				polls.MustWait(ctx).MustRelease(ctx)
				clock.Advance(waitPoll).MustWait(ctx)
			}
			select {
			case resp := <-done:
				assert.True(t, resp.GetMet())
				assert.Equal(t, int64(len(tc.answers)-1)*waitPoll.Milliseconds(), resp.GetElapsedMs())
			case <-ctx.Done():
				t.Fatal("the wait did not end")
			}
			assert.Equal(t, int32(len(tc.answers)), reads.Load())
		})
	}
}

// An invalid selector fails the wait with an argument error at once; any
// other exception of the check reads as not met.
func TestWaitForASelectorRefusesAnInvalidSelector(t *testing.T) {
	t.Parallel()
	clock := testutil.NewQuartzMock(t)
	ctx := testutil.DeadlineContext(t)
	f := newSessionFixture(t, clock)
	s := f.session("tab-wait-selector", "")
	f.open(s)
	exception := func(description string) map[string]any {
		return map[string]any{
			"result":           map[string]any{"type": "object", "subtype": "error"},
			"exceptionDetails": map[string]any{"exceptionId": 1, "text": "Uncaught", "lineNumber": 0, "columnNumber": 0, "exception": map[string]any{"type": "object", "subtype": "error", "description": description}},
		}
	}
	var reads atomic.Int32
	f.server.hook("Runtime.evaluate", func(json.RawMessage) (any, error) {
		if reads.Add(1) == 1 {
			return exception("TypeError: Cannot read properties of null"), nil
		}
		return exception("SyntaxError: Failed to execute 'querySelector' on 'Document': '##bad' is not a valid selector."), nil
	})
	polls := clock.Trap().NewTimer("browser", "wait-poll")
	defer polls.Close()
	done := make(chan error, 1)
	go func() {
		_, err := s.Wait(t.Context(), &leapmuxv1.WaitForBrowserRequest{Condition: &leapmuxv1.WaitForBrowserRequest_Selector{Selector: "##bad"}})
		done <- err
	}()
	polls.MustWait(ctx).MustRelease(ctx)
	clock.Advance(waitPoll).MustWait(ctx)
	select {
	case err := <-done:
		var argErr *ArgumentError
		require.ErrorAs(t, err, &argErr)
		assert.Contains(t, argErr.Message, "the selector ##bad is not valid: SyntaxError")
	case <-ctx.Done():
		t.Fatal("the wait did not end")
	}
	assert.Equal(t, int32(2), reads.Load(), "the TypeError read as not met, and the next poll read the SyntaxError")
}

// A wait whose context ends fails with the context's error, not with an
// unmet result.
func TestWaitEndsWithItsContext(t *testing.T) {
	t.Parallel()
	clock := testutil.NewQuartzMock(t)
	ctx := testutil.DeadlineContext(t)
	f := newSessionFixture(t, clock)
	s := f.session("tab-wait-ended", "")
	f.open(s)
	deadlines := clock.Trap().NewTimer("browser", "wait")
	defer deadlines.Close()
	waitCtx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() {
		resp, err := s.Wait(waitCtx, &leapmuxv1.WaitForBrowserRequest{Condition: &leapmuxv1.WaitForBrowserRequest_UrlContains{UrlContains: "/never"}})
		assert.Nil(t, resp)
		done <- err
	}()
	deadlines.MustWait(ctx).MustRelease(ctx)
	cancel()
	select {
	case err := <-done:
		require.ErrorIs(t, err, context.Canceled)
	case <-ctx.Done():
		t.Fatal("the wait ignored the end of its context")
	}
}

// timeout_ms takes 1 ms up to 120 s; a delay as long as its timeout is met.
func TestWaitTimeoutBoundaries(t *testing.T) {
	t.Parallel()
	clock := testutil.NewQuartzMock(t)
	ctx := testutil.DeadlineContext(t)
	f := newSessionFixture(t, clock)
	s := f.session("tab-wait-limits", "")
	for _, tc := range []struct {
		timeout, delay int32
		pause          time.Duration
		met            bool
	}{
		{timeout: int32(maxWaitTimeout.Milliseconds()), delay: int32(maxWaitTimeout.Milliseconds()), pause: maxWaitTimeout, met: true},
		{timeout: 1, delay: 1, pause: time.Millisecond, met: true},
		{timeout: 1, delay: 2, pause: time.Millisecond, met: false},
		{timeout: 0, delay: 0, pause: 0, met: true},
	} {
		trap := clock.Trap().NewTimer("browser", "wait")
		done := make(chan *leapmuxv1.WaitForBrowserResponse, 1)
		go func() {
			resp, err := s.Wait(t.Context(), &leapmuxv1.WaitForBrowserRequest{TimeoutMs: tc.timeout, Condition: &leapmuxv1.WaitForBrowserRequest_DelayMs{DelayMs: tc.delay}})
			assert.NoError(t, err)
			done <- resp
		}()
		call := trap.MustWait(ctx)
		assert.Equal(t, tc.pause, call.Duration, "timeout %d, delay %d", tc.timeout, tc.delay)
		call.MustRelease(ctx)
		trap.Close()
		clock.Advance(tc.pause).MustWait(ctx)
		select {
		case resp := <-done:
			assert.Equal(t, tc.met, resp.GetMet(), "timeout %d, delay %d", tc.timeout, tc.delay)
			assert.Equal(t, tc.pause.Milliseconds(), resp.GetElapsedMs())
		case <-ctx.Done():
			t.Fatalf("the delay of %d ms did not end", tc.delay)
		}
	}
	_, err := s.Wait(t.Context(), &leapmuxv1.WaitForBrowserRequest{TimeoutMs: int32(maxWaitTimeout.Milliseconds()) + 1, Condition: &leapmuxv1.WaitForBrowserRequest_DelayMs{DelayMs: 1}})
	var argErr *ArgumentError
	require.ErrorAs(t, err, &argErr, "one millisecond past 120 s")
	assert.Equal(t, "timeout_ms must be between 1 and 120000", argErr.Message)
}

// A wait for the network to idle waits for that stage of the load, which
// comes after load.
func TestWaitForNetworkIdle(t *testing.T) {
	t.Parallel()
	clock := testutil.NewQuartzMock(t)
	ctx := testutil.DeadlineContext(t)
	f := newSessionFixture(t, clock)
	s := f.session("tab-wait-idle", "")
	f.open(s)
	deadlines := clock.Trap().NewTimer("browser", "wait")
	defer deadlines.Close()
	done := make(chan *leapmuxv1.WaitForBrowserResponse, 1)
	go func() {
		resp, err := s.Wait(t.Context(), &leapmuxv1.WaitForBrowserRequest{Condition: &leapmuxv1.WaitForBrowserRequest_Load{Load: leapmuxv1.BrowserLoadState_BROWSER_LOAD_STATE_NETWORK_IDLE}})
		assert.NoError(t, err)
		done <- resp
	}()
	deadlines.MustWait(ctx).MustRelease(ctx)
	p1 := pageOf(t, s, "p1")
	f.server.emit(p1.sessionID, "Page.lifecycleEvent", map[string]any{"frameId": "frame-1", "loaderId": "loader-1", "name": "load", "timestamp": 1})
	eventually(t, "the load stage", func() bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		return p1.lifecycle["load"]
	})
	select {
	case <-done:
		t.Fatal("the wait for the network to idle ended at load")
	default:
	}
	f.server.emit(p1.sessionID, "Page.lifecycleEvent", map[string]any{"frameId": "frame-1", "loaderId": "loader-1", "name": "networkIdle", "timestamp": 2})
	select {
	case resp := <-done:
		assert.True(t, resp.GetMet())
	case <-ctx.Done():
		t.Fatal("the wait missed the network's idle")
	}
}

func TestWaitOnAPageThatTheTabDoesNotHoldFails(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-wait-page", "")
	_, err := s.Wait(t.Context(), &leapmuxv1.WaitForBrowserRequest{Target: &leapmuxv1.BrowserTarget{PageId: "p9"}, Condition: &leapmuxv1.WaitForBrowserRequest_UrlContains{UrlContains: "x"}})
	var notFound *NotFoundError
	require.ErrorAs(t, err, &notFound)
}

func TestWaitEndsWhenItsPageRetires(t *testing.T) {
	t.Parallel()
	clock := testutil.NewQuartzMock(t)
	ctx := testutil.DeadlineContext(t)
	f := newSessionFixture(t, clock)
	s := f.session("tab-wait-for-retired-page", "")
	f.open(s)
	p := pageOf(t, s, "p1")
	started, release := make(chan struct{}), make(chan struct{})
	defer close(release)
	f.server.hook("Runtime.evaluate", func(json.RawMessage) (any, error) {
		close(started)
		<-release
		return map[string]any{"result": map[string]any{"type": "boolean", "value": false}}, nil
	})
	result := make(chan testWaitOutcome, 1)
	go func() {
		response, err := s.Wait(ctx, &leapmuxv1.WaitForBrowserRequest{
			Target:    &leapmuxv1.BrowserTarget{PageId: p.id},
			Condition: &leapmuxv1.WaitForBrowserRequest_Text{Text: "Ready"},
		})
		result <- testWaitOutcome{response: response, err: err}
	}()
	testutil.Receive(t, started, "the text evaluation to start")
	p.stop()
	outcome := testutil.Receive(t, result, "the wait to end on page retirement")
	var closed *NotFoundError
	require.ErrorAs(t, outcome.err, &closed)
	assert.Nil(t, outcome.response)
}

func TestWaitReturnsMetAndNonTimeoutErrorsWhenElapsedReachesTimeout(t *testing.T) {
	t.Parallel()
	t.Run("met right at timeout returns met true", func(t *testing.T) {
		t.Parallel()
		clock := testutil.NewQuartzMock(t)
		ctx := testutil.DeadlineContext(t)
		f := newSessionFixture(t, clock)
		s := f.session("tab-wait-met-edge", "")
		f.open(s)
		waitTimer := clock.Trap().NewTimer("browser", "wait")
		defer waitTimer.Close()
		evalEntered := make(chan struct{})
		evalRelease := make(chan struct{})
		f.server.hook("Runtime.evaluate", func(json.RawMessage) (any, error) {
			close(evalEntered)
			<-evalRelease
			return map[string]any{"result": map[string]any{"type": "boolean", "value": true}}, nil
		})
		outcomeCh := make(chan testWaitOutcome, 1)
		go func() {
			resp, err := s.Wait(ctx, &leapmuxv1.WaitForBrowserRequest{
				TimeoutMs: 500,
				Condition: &leapmuxv1.WaitForBrowserRequest_Text{Text: "Done"},
			})
			outcomeCh <- testWaitOutcome{response: resp, err: err}
		}()
		call := waitTimer.MustWait(ctx)
		// Advance the clock past the timeout BEFORE releasing the deadline
		// timer, so check completes with elapsed >= timeout.
		clock.Advance(500 * time.Millisecond).MustWait(ctx)
		call.MustRelease(ctx)
		testutil.Receive(t, evalEntered, "check evaluation to start")
		close(evalRelease)
		outcome := testutil.Receive(t, outcomeCh, "wait to return")
		require.NoError(t, outcome.err)
		assert.True(t, outcome.response.GetMet(), "met=true must not be overwritten by elapsed >= timeout")
	})

	t.Run("non-timeout error right at timeout is returned", func(t *testing.T) {
		t.Parallel()
		clock := testutil.NewQuartzMock(t)
		ctx := testutil.DeadlineContext(t)
		f := newSessionFixture(t, clock)
		s := f.session("tab-wait-err-edge", "")
		f.open(s)
		waitTimer := clock.Trap().NewTimer("browser", "wait")
		defer waitTimer.Close()
		evalEntered := make(chan struct{})
		evalRelease := make(chan struct{})
		f.server.hook("Runtime.evaluate", func(json.RawMessage) (any, error) {
			close(evalEntered)
			<-evalRelease
			return map[string]any{
				"exceptionDetails": map[string]any{
					"text":      "Uncaught",
					"exception": map[string]any{"description": "SyntaxError: Failed to execute 'querySelectorAll'"},
				},
			}, nil
		})
		outcomeCh := make(chan testWaitOutcome, 1)
		go func() {
			resp, err := s.Wait(ctx, &leapmuxv1.WaitForBrowserRequest{
				TimeoutMs: 500,
				Condition: &leapmuxv1.WaitForBrowserRequest_Selector{Selector: "div["},
			})
			outcomeCh <- testWaitOutcome{response: resp, err: err}
		}()
		call := waitTimer.MustWait(ctx)
		clock.Advance(500 * time.Millisecond).MustWait(ctx)
		call.MustRelease(ctx)
		testutil.Receive(t, evalEntered, "selector evaluation to start")
		close(evalRelease)
		outcome := testutil.Receive(t, outcomeCh, "wait to return")
		var argErr *ArgumentError
		require.ErrorAs(t, outcome.err, &argErr, "non-timeout error must not be masked by elapsed >= timeout")
	})
}

func TestWaitRejectsEmptyUrlContains(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-wait-empty-url", "")
	f.open(s)
	_, err := s.Wait(t.Context(), &leapmuxv1.WaitForBrowserRequest{
		Condition: &leapmuxv1.WaitForBrowserRequest_UrlContains{UrlContains: ""},
	})
	var argErr *ArgumentError
	require.ErrorAs(t, err, &argErr)
}

func TestWaitForAgentControlEndsWhenSessionCloses(t *testing.T) {
	t.Parallel()
	clock := testutil.NewQuartzMock(t)
	ctx := testutil.DeadlineContext(t)
	f := newSessionFixture(t, clock)
	s := f.session("tab-wait-control-close", "agent-tab")
	s.SetController(leapmuxv1.BrowserController_BROWSER_CONTROLLER_USER)
	deadlines := clock.Trap().NewTimer("browser", "wait")
	defer deadlines.Close()

	done := make(chan testWaitOutcome, 1)
	go func() {
		resp, err := s.Wait(ctx, &leapmuxv1.WaitForBrowserRequest{
			Condition: &leapmuxv1.WaitForBrowserRequest_AgentControl{AgentControl: true},
		})
		done <- testWaitOutcome{response: resp, err: err}
	}()
	deadlines.MustWait(ctx).MustRelease(ctx)
	s.close()

	outcome := testutil.Receive(t, done, "wait for agent_control to end when session closes")
	require.ErrorIs(t, outcome.err, errSessionClosed)
	assert.Nil(t, outcome.response)
}

func TestWaitTextAndSelectorPropagateDialogAndClosedErrors(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		req  *leapmuxv1.WaitForBrowserRequest
	}{
		{"text", &leapmuxv1.WaitForBrowserRequest{Condition: &leapmuxv1.WaitForBrowserRequest_Text{Text: "Done"}}},
		{"selector", &leapmuxv1.WaitForBrowserRequest{Condition: &leapmuxv1.WaitForBrowserRequest_Selector{Selector: "#done"}}},
	} {
		t.Run(tc.name+"/dialog", func(t *testing.T) {
			t.Parallel()
			clock := testutil.NewQuartzMock(t)
			ctx := testutil.DeadlineContext(t)
			f := newSessionFixture(t, clock)
			s := f.session("tab-wait-dialog-"+tc.name, "")
			f.open(s)
			p := pageOf(t, s, "p1")
			f.server.emit(p.sessionID, "Page.javascriptDialogOpening", map[string]any{"type": "alert", "message": "hi"})
			eventually(t, "dialog state", func() bool {
				return s.State().GetDialog() != nil
			})
			done := make(chan testWaitOutcome, 1)
			go func() {
				resp, err := s.Wait(ctx, tc.req)
				done <- testWaitOutcome{response: resp, err: err}
			}()
			outcome := testutil.Receive(t, done, "wait to fail immediately on open dialog")
			require.ErrorIs(t, outcome.err, errDialogOpen)
		})
		t.Run(tc.name+"/cdp-closed", func(t *testing.T) {
			t.Parallel()
			f := newSessionFixture(t, nil)
			s := f.session("tab-wait-closed-"+tc.name, "")
			f.open(s)
			p := pageOf(t, s, "p1")
			cond, err := conditionOf(tc.req)
			require.NoError(t, err)
			require.NoError(t, p.proc.conn.Close())
			met, err := cond.check(t.Context(), s, p)
			assert.False(t, met, "a closed connection does not satisfy the wait")
			if errors.Is(err, cdpconn.ErrClosed) {
				return
			}
			// The manager retires the page when the pipe closes. A check that
			// runs after that sees the cancelled page context. Wait ends
			// through that context, so a transient cancellation is not a match.
			require.Error(t, p.ctx.Err())
			if err != nil {
				require.ErrorIs(t, err, context.Canceled)
			}
		})
	}
}
