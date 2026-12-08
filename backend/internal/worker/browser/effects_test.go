package browser

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/chromedp/cdproto/network"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/testutil"
)

// The wait for an action's effects ends 300 ms after the last request, or 2 s
// after the action in any case, and reports each request that failed.
func TestActEffectsEndAtTheirLimitWhileRequestsContinue(t *testing.T) {
	t.Parallel()
	clock := testutil.NewQuartzMock(t)
	ctx := testutil.DeadlineContext(t)
	f := newSessionFixture(t, clock)
	s := f.session("tab-effects-limit", "")
	f.open(s)
	p1 := pageOf(t, s, "p1")
	limit := clock.Trap().NewTimer("browser", "effects")
	defer limit.Close()
	quiet := clock.Trap().NewTimer("browser", "effects-quiet")
	defer quiet.Close()
	resets := clock.Trap().TimerReset("browser", "effects-quiet")
	defer resets.Close()

	done, outcome := actInBackground(ctx, s, Actor{User: true}, &leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Eval{Eval: &leapmuxv1.BrowserEvalAction{Expression: "1"}}})
	limit.MustWait(ctx).MustRelease(ctx)
	quiet.MustWait(ctx).MustRelease(ctx)
	request := func(n int) {
		t.Helper()
		id := fmt.Sprintf("r-%d", n)
		f.server.emit(p1.sessionID, "Network.requestWillBeSent", requestEvent(id, "https://example.com/poll", map[string]any{}))
		f.server.emit(p1.sessionID, "Network.loadingFailed", map[string]any{"requestId": id, "timestamp": 11.0, "type": "Fetch", "errorText": "net::ERR_FAILED", "canceled": false})
		eventually(t, "the page to record "+id, func() bool {
			s.mu.Lock()
			defer s.mu.Unlock()
			return p1.requests[network.RequestID(id)] != nil && p1.requests[network.RequestID(id)].failed()
		})
	}
	// A request in each quiet period keeps the wait going.
	for n := 1; n <= 6; n++ {
		request(n)
		clock.Advance(effectsQuiet).MustWait(ctx)
		resets.MustWait(ctx).MustRelease(ctx)
	}
	select {
	case <-done:
		t.Fatal("the wait ended while requests continued")
	default:
	}
	request(7)
	clock.Advance(effectsLimit - 6*effectsQuiet).MustWait(ctx)
	got := outcome()
	require.NoError(t, got.err)
	assert.Len(t, got.resp.GetEffects().GetFailedRequests(), 7, "the effects report every failed request of the wait")
}

// The effects report what the action caused: the console errors and the
// failed requests after its start, not the warnings, the requests that
// succeeded, or what the page logged before.
func TestActEffectsReportOnlyWhatTheActionCaused(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-effects-caused", "")
	f.open(s)
	p1 := pageOf(t, s, "p1")
	consoleEvent := func(level, text string) map[string]any {
		return map[string]any{"type": level, "args": []any{map[string]any{"type": "string", "value": text}}, "executionContextId": 1, "timestamp": 1}
	}
	f.server.emit(p1.sessionID, "Runtime.consoleAPICalled", consoleEvent("error", "before the action"))
	f.server.emit(p1.sessionID, "Network.requestWillBeSent", requestEvent("r-before", "https://example.com/before", map[string]any{}))
	f.server.emit(p1.sessionID, "Network.loadingFailed", map[string]any{"requestId": "r-before", "timestamp": 11.0, "type": "Fetch", "errorText": "net::ERR_FAILED", "canceled": false})
	eventually(t, "the page to record what came before", func() bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		return p1.requests["r-before"] != nil && p1.requests["r-before"].failed() && p1.console.lastSeq() > 0
	})
	f.server.hook("Runtime.evaluate", func(json.RawMessage) (any, error) {
		f.server.emit(p1.sessionID, "Runtime.consoleAPICalled", consoleEvent("warning", "a warning"))
		f.server.emit(p1.sessionID, "Runtime.consoleAPICalled", consoleEvent("error", "an error"))
		f.server.emit(p1.sessionID, "Network.requestWillBeSent", requestEvent("r-ok", "https://example.com/ok", map[string]any{}))
		f.server.emit(p1.sessionID, "Network.loadingFinished", map[string]any{"requestId": "r-ok", "timestamp": 12.0, "encodedDataLength": 10})
		f.server.emit(p1.sessionID, "Network.requestWillBeSent", requestEvent("r-bad", "https://example.com/bad", map[string]any{}))
		f.server.emit(p1.sessionID, "Network.loadingFailed", map[string]any{"requestId": "r-bad", "timestamp": 12.5, "type": "Fetch", "errorText": "net::ERR_CONNECTION_REFUSED", "canceled": false})
		return map[string]any{"result": map[string]any{"type": "number", "value": 1}}, nil
	})
	resp, err := s.Act(t.Context(), Actor{User: true}, &leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Eval{Eval: &leapmuxv1.BrowserEvalAction{Expression: "work()"}}}, ActionOptions{})
	require.NoError(t, err)
	effects := resp.GetEffects()
	var errorsSeen []string
	for _, e := range effects.GetErrors() {
		errorsSeen = append(errorsSeen, e.GetText())
	}
	assert.Equal(t, []string{"an error"}, errorsSeen)
	var failed []string
	for _, r := range effects.GetFailedRequests() {
		failed = append(failed, r.GetUrl()+" "+r.GetFailure())
	}
	assert.Equal(t, []string{"https://example.com/bad net::ERR_CONNECTION_REFUSED"}, failed)
	assert.False(t, effects.GetNavigated())
	assert.Empty(t, effects.GetOpenedPageIds())
	assert.Nil(t, effects.GetDialog())
}

func TestSleepEndsWithItsContextOrItsTimer(t *testing.T) {
	t.Parallel()
	clock := testutil.NewQuartzMock(t)
	ctx := testutil.DeadlineContext(t)
	trap := clock.Trap().NewTimer("browser", "nap")
	defer trap.Close()

	done := make(chan error, 1)
	go func() { done <- sleep(ctx, clock, time.Second, "browser", "nap") }()
	call := trap.MustWait(ctx)
	assert.Equal(t, time.Second, call.Duration)
	call.MustRelease(ctx)
	clock.Advance(time.Second).MustWait(ctx)
	require.NoError(t, <-done)

	ended, cancel := context.WithCancel(ctx)
	go func() { done <- sleep(ended, clock, time.Hour, "browser", "nap") }()
	trap.MustWait(ctx).MustRelease(ctx)
	cancel()
	require.ErrorIs(t, <-done, context.Canceled, "the end of the context ends the sleep before its timer")
}

// A chained dialog opened immediately after answering the first dialog must
// appear in effects.Dialog instead of being hidden by mark.dialog.
func TestCollectEffectsReportsChainedDialog(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-effects-chained-dialog", "")
	f.open(s)
	p1 := pageOf(t, s, "p1")

	s.mu.Lock()
	p1.setDialogLocked(&leapmuxv1.BrowserDialog{Kind: leapmuxv1.BrowserDialogKind_BROWSER_DIALOG_KIND_ALERT, Message: "first"})
	s.mu.Unlock()

	mark := p1.markEffects()

	s.mu.Lock()
	p1.setDialogLocked(nil)
	p1.setDialogLocked(&leapmuxv1.BrowserDialog{Kind: leapmuxv1.BrowserDialogKind_BROWSER_DIALOG_KIND_CONFIRM, Message: "second"})
	s.mu.Unlock()

	effects := s.collectEffects(p1, mark)
	require.NotNil(t, effects.GetDialog(), "a chained dialog that replaced the previous dialog must be reported")
	assert.Equal(t, "second", effects.GetDialog().GetMessage())
}

// settleEffects must return immediately when the page stops, instead of
// stalling for the full 300ms effectsQuiet timer.
func TestSettleEffectsReturnsImmediatelyWhenPageStops(t *testing.T) {
	t.Parallel()
	clock := testutil.NewQuartzMock(t)
	ctx := testutil.DeadlineContext(t)
	f := newSessionFixture(t, clock)
	s := f.session("tab-effects-stopped", "")
	f.open(s)
	p1 := pageOf(t, s, "p1")

	mark := p1.markEffects()
	limit := clock.Trap().NewTimer("browser", "effects")
	defer limit.Close()
	quiet := clock.Trap().NewTimer("browser", "effects-quiet")
	defer quiet.Close()

	done := make(chan *leapmuxv1.BrowserEffects, 1)
	go func() {
		done <- s.settleEffects(ctx, p1, mark)
	}()
	limit.MustWait(ctx).MustRelease(ctx)
	quiet.MustWait(ctx).MustRelease(ctx)

	s.mu.Lock()
	retire := p1.retireLocked()
	s.mu.Unlock()
	retire()
	s.changed()

	// Without advancing the mock clock at all, settleEffects must finish.
	select {
	case effects := <-done:
		require.NotNil(t, effects)
	case <-time.After(2 * time.Second):
		t.Fatal("settleEffects stalled waiting on effectsQuiet after the page stopped")
	}
}
