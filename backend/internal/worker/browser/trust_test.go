package browser

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/quartz"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/util/userid"
)

// trustFixture is an agent's session whose page the fake browser moves to
// any URL. It collects the approvals that the session announces and the
// expressions that the page evaluates.
type trustFixture struct {
	*sessionFixture
	s         *Session
	agent     Actor
	announced chan *leapmuxv1.BrowserApproval

	evalMu    sync.Mutex
	evaluated []string
}

func newTrustFixture(t *testing.T, clock quartz.Clock, configure ...func(*ManagerConfig)) *trustFixture {
	t.Helper()
	announced := make(chan *leapmuxv1.BrowserApproval, 16)
	f := &trustFixture{agent: Actor{AgentTabID: "agent-tab"}, announced: announced}
	f.sessionFixture = newSessionFixture(t, clock, append([]func(*ManagerConfig){func(cfg *ManagerConfig) {
		cfg.OnApproval = func(_ context.Context, tabID string, approval *leapmuxv1.BrowserApproval) {
			assert.Equal(t, "tab-trust", tabID)
			announced <- approval
		}
	}}, configure...)...)
	f.server.hook("Runtime.evaluate", func(params json.RawMessage) (any, error) {
		var p struct {
			Expression string `json:"expression"`
		}
		_ = json.Unmarshal(params, &p)
		f.evalMu.Lock()
		f.evaluated = append(f.evaluated, p.Expression)
		f.evalMu.Unlock()
		return map[string]any{"result": map[string]any{"type": "number", "value": 2, "description": "2"}}, nil
	})
	f.s = f.session("tab-trust", "agent-tab")
	f.open(f.s)
	return f
}

// goTo moves the agent's page to url through an agent's navigation, which no
// approval gates.
func (f *trustFixture) goTo(url string) {
	f.t.Helper()
	_, err := f.s.Act(f.t.Context(), f.agent, navigate(url), ActionOptions{})
	require.NoError(f.t, err, "an agent's navigation requires no approval")
	require.Equal(f.t, url, pageOf(f.t, f.s, "").URL())
}

func evalRequest(expression string, timeoutMs int32) *leapmuxv1.ActOnBrowserRequest {
	return &leapmuxv1.ActOnBrowserRequest{
		Action:            &leapmuxv1.ActOnBrowserRequest_Eval{Eval: &leapmuxv1.BrowserEvalAction{Expression: expression}},
		ApprovalTimeoutMs: timeoutMs,
	}
}

// actAsync runs an action and delivers its error.
func (f *trustFixture) actAsync(ctx context.Context, actor Actor, req *leapmuxv1.ActOnBrowserRequest) <-chan error {
	done := make(chan error, 1)
	go func() {
		_, err := f.s.Act(ctx, actor, req, ActionOptions{})
		done <- err
	}()
	return done
}

// nextApproval waits for the session to announce an approval.
func (f *trustFixture) nextApproval() *leapmuxv1.BrowserApproval {
	f.t.Helper()
	select {
	case approval := <-f.announced:
		return approval
	case <-time.After(30 * time.Second):
		f.t.Fatal("no approval was announced")
		return nil
	}
}

func (f *trustFixture) result(done <-chan error) error {
	f.t.Helper()
	select {
	case err := <-done:
		return err
	case <-time.After(30 * time.Second):
		f.t.Fatal("the action did not end")
		return nil
	}
}

func (f *trustFixture) wasEvaluated(expression string) bool {
	f.evalMu.Lock()
	defer f.evalMu.Unlock()
	return slices.Contains(f.evaluated, expression)
}

func (f *trustFixture) answer(approvalID string, decision leapmuxv1.BrowserApprovalDecision) {
	f.t.Helper()
	require.NoError(f.t, f.s.AnswerApproval(approvalID, decision))
}

func approvalIDs(state *leapmuxv1.BrowserState) []string {
	var ids []string
	for _, a := range state.GetApprovals() {
		ids = append(ids, a.GetApprovalId())
	}
	return ids
}

func TestTrustClassifiesOriginsByTheRecordedClass(t *testing.T) {
	t.Parallel()
	own := &interfaceAddrs{
		list: func() ([]net.Addr, error) {
			return []net.Addr{&net.IPNet{IP: net.ParseIP("192.0.2.10"), Mask: net.CIDRMask(24, 32)}}, nil
		},
		now:     time.Now,
		refresh: time.Hour,
	}
	var mu sync.Mutex
	answers := map[string][]netip.Addr{
		"public.test": {netip.MustParseAddr("203.0.113.5")},
		"rebind.test": {netip.MustParseAddr("203.0.113.6")},
	}
	var conns []net.Conn
	t.Cleanup(func() {
		for _, c := range conns {
			_ = c.Close()
		}
	})
	dialer := &EgressDialer{
		Classify: func(addr netip.Addr) AddressClass { return classifyWith(own, addr) },
		LookupNetIP: func(_ context.Context, _, host string) ([]netip.Addr, error) {
			mu.Lock()
			defer mu.Unlock()
			if addrs, ok := answers[host]; ok {
				return addrs, nil
			}
			return nil, errors.New("no such host")
		},
		DialContext: func(context.Context, string, string) (net.Conn, error) {
			local, remote := net.Pipe()
			mu.Lock()
			conns = append(conns, local, remote)
			mu.Unlock()
			return local, nil
		},
	}
	f := newSessionFixture(t, nil, func(cfg *ManagerConfig) { cfg.Dialer = dialer })
	s := f.session("tab-zones", "agent-tab")
	f.open(s)
	proxy := s.Proxy()
	require.NotNil(t, proxy)
	for _, host := range []string{"127.0.0.1", "::1", "192.0.2.10", "192.168.1.20", "public.test", "rebind.test"} {
		conn, err := proxy.Dial(t.Context(), host, 80)
		require.NoError(t, err, "dial %s", host)
		_ = conn.Close()
	}

	for _, tc := range []struct {
		url, origin string
		app         bool
	}{
		{"http://localhost:3000/", "http://localhost:3000", true},
		{"http://app.localhost:3000/x", "http://app.localhost:3000", true},
		{"http://LOCALHOST./", "http://localhost.", true},
		{"http://127.0.0.1:3000/", "http://127.0.0.1:3000", true},
		{"http://[::1]:3000/", "http://[::1]:3000", true},
		{"http://192.0.2.10:8080/", "http://192.0.2.10:8080", true},
		{"http://192.168.1.20/", "http://192.168.1.20", false},
		{"https://public.test/a?b#c", "https://public.test", false},
		// A host that the session never dialed has no recorded class.
		{"http://127.0.0.2:3000/", "http://127.0.0.2:3000", false},
		{"https://never-dialed.test/", "https://never-dialed.test", false},
		{AboutBlank, AboutBlank, false},
	} {
		origin, host := originOf(tc.url)
		assert.Equal(t, tc.origin, origin, tc.url)
		assert.Equal(t, !tc.app, s.needsApproval(origin, host), "%s is an app origin: %v", tc.url, tc.app)
	}

	// A rebinding: the host's first dial reached a public address, and its
	// resolver now answers loopback. The second dial is refused, and the
	// origin stays read-only.
	mu.Lock()
	answers["rebind.test"] = []netip.Addr{netip.MustParseAddr("127.0.0.1")}
	mu.Unlock()
	_, err := proxy.Dial(t.Context(), "rebind.test", 80)
	var refused *EgressRefusedError
	require.ErrorAs(t, err, &refused)
	assert.Contains(t, refused.Reason, "moved from a public to a local address")
	assert.True(t, s.needsApproval(originOf("http://rebind.test/")), "a rebound host stays read-only")
}

func TestTrustAnAgentsWriteOnAnAppOriginRunsAtOnce(t *testing.T) {
	t.Parallel()
	f := newTrustFixture(t, nil)
	f.goTo("http://localhost:5173/")
	_, err := f.s.Act(t.Context(), f.agent, evalRequest("1+1", 0), ActionOptions{})
	require.NoError(t, err)
	assert.True(t, f.wasEvaluated("1+1"))
	assert.Empty(t, f.s.State().GetApprovals())
	assert.Empty(t, f.announced, "no approval was announced")
}

func TestTrustEachAnswer(t *testing.T) {
	t.Parallel()
	f := newTrustFixture(t, nil)
	f.goTo("https://example.test/repo")

	// ALLOW_ONCE runs the waiting action once.
	done := f.actAsync(t.Context(), f.agent, evalRequest("'once'", 0))
	approval := f.nextApproval()
	assert.Equal(t, leapmuxv1.BrowserApprovalKind_BROWSER_APPROVAL_KIND_ORIGIN_WRITE, approval.GetKind())
	assert.Equal(t, "agent-tab", approval.GetAgentId())
	assert.Equal(t, "https://example.test", approval.GetOrigin())
	assert.Equal(t, `eval "'once'"`, approval.GetSummary())
	assert.Positive(t, approval.GetTimeUnixMs())
	assert.Equal(t, []string{approval.GetApprovalId()}, approvalIDs(f.s.State()), "the state lists the waiting approval")
	assert.False(t, f.wasEvaluated("'once'"), "nothing runs before the answer")
	f.answer(approval.GetApprovalId(), leapmuxv1.BrowserApprovalDecision_BROWSER_APPROVAL_DECISION_ALLOW_ONCE)
	require.NoError(t, f.result(done))
	assert.True(t, f.wasEvaluated("'once'"))
	assert.Empty(t, f.s.State().GetApprovals(), "an answered approval leaves the state")

	// ALLOW_ONCE allowed nothing more: the next write waits again. DENY fails
	// it.
	done = f.actAsync(t.Context(), f.agent, evalRequest("'denied'", 0))
	approval = f.nextApproval()
	f.answer(approval.GetApprovalId(), leapmuxv1.BrowserApprovalDecision_BROWSER_APPROVAL_DECISION_DENY)
	requireActionRefused(t, f.result(done), msgApprovalDenied)
	assert.False(t, f.wasEvaluated("'denied'"))

	// ALLOW_ORIGIN runs the action and allows the origin for the tab.
	done = f.actAsync(t.Context(), f.agent, evalRequest("'site'", 0))
	approval = f.nextApproval()
	f.answer(approval.GetApprovalId(), leapmuxv1.BrowserApprovalDecision_BROWSER_APPROVAL_DECISION_ALLOW_ORIGIN)
	require.NoError(t, f.result(done))
	assert.True(t, f.wasEvaluated("'site'"))
	_, err := f.s.Act(t.Context(), f.agent, evalRequest("'allowed'", 0), ActionOptions{})
	require.NoError(t, err, "an allowed origin needs no approval")
	assert.True(t, f.wasEvaluated("'allowed'"))

	// The allowed set holds that origin only, and survives a suspension. The
	// reopened page loads the stored URL first; the fake answers calls in
	// parallel, so the test waits for that load before it navigates again.
	f.m.SuspendSession("tab-trust")
	f.open(f.s)
	eventually(t, "the reopened page", func() bool { return pageOf(t, f.s, "").URL() == "https://example.test/repo" })
	f.goTo("https://other.test/")
	done = f.actAsync(t.Context(), f.agent, evalRequest("'other'", 0))
	approval = f.nextApproval()
	assert.Equal(t, "https://other.test", approval.GetOrigin())
	f.answer(approval.GetApprovalId(), leapmuxv1.BrowserApprovalDecision_BROWSER_APPROVAL_DECISION_DENY)
	requireActionRefused(t, f.result(done), msgApprovalDenied)
	f.goTo("https://example.test/again")
	_, err = f.s.Act(t.Context(), f.agent, evalRequest("'back'", 0), ActionOptions{})
	require.NoError(t, err, "the allowed origin lasts until the tab closes")
	assert.Empty(t, f.announced)
}

func TestTrustAnApprovalTimesOut(t *testing.T) {
	t.Parallel()
	clock := testutil.NewQuartzMock(t)
	ctx := testutil.DeadlineContext(t)
	f := newTrustFixture(t, clock)
	f.goTo("https://example.test/")
	timers := clock.Trap().NewTimer("browser", "approval")
	defer timers.Close()

	done := f.actAsync(t.Context(), f.agent, evalRequest("'late'", 2000))
	call := timers.MustWait(ctx)
	assert.Equal(t, 2*time.Second, call.Duration)
	call.MustRelease(ctx)
	approval := f.nextApproval()
	clock.Advance(2 * time.Second).MustWait(ctx)
	requireActionRefused(t, f.result(done), "no answer within 2 s")
	assert.Empty(t, f.s.State().GetApprovals(), "a timed-out approval leaves the state")
	var notFound *NotFoundError
	require.ErrorAs(t, f.s.AnswerApproval(approval.GetApprovalId(), leapmuxv1.BrowserApprovalDecision_BROWSER_APPROVAL_DECISION_ALLOW_ONCE), &notFound)
	assert.False(t, f.wasEvaluated("'late'"))

	// 0 selects 60 s, and a fraction of a second reads as one.
	done = f.actAsync(t.Context(), f.agent, evalRequest("'default'", 0))
	call = timers.MustWait(ctx)
	assert.Equal(t, defaultApprovalTimeout, call.Duration)
	call.MustRelease(ctx)
	f.nextApproval()
	clock.Advance(defaultApprovalTimeout).MustWait(ctx)
	requireActionRefused(t, f.result(done), "no answer within 60 s")

	done = f.actAsync(t.Context(), f.agent, evalRequest("'fraction'", 1500))
	call = timers.MustWait(ctx)
	call.MustRelease(ctx)
	f.nextApproval()
	clock.Advance(1500 * time.Millisecond).MustWait(ctx)
	requireActionRefused(t, f.result(done), "no answer within 1.5 s")
}

func TestTrustApprovalTimeoutLimits(t *testing.T) {
	t.Parallel()
	f := newTrustFixture(t, nil)
	f.goTo("https://example.test/")
	for _, ms := range []int32{-1, 600_001} {
		_, err := f.s.Act(t.Context(), f.agent, evalRequest("1", ms), ActionOptions{})
		var argErr *ArgumentError
		require.ErrorAs(t, err, &argErr, "approval_timeout_ms %d", ms)
	}
	assert.Empty(t, f.announced, "an invalid request asks nobody")
	f.s.SetController(leapmuxv1.BrowserController_BROWSER_CONTROLLER_USER)
	for _, ms := range []int32{-1, 600_001} {
		_, err := f.s.Act(t.Context(), Actor{User: true}, evalRequest("1", ms), ActionOptions{})
		var argErr *ArgumentError
		require.ErrorAs(t, err, &argErr, "a user's request with %d is invalid too", ms)
	}
	assert.False(t, f.wasEvaluated("1"))
	assert.Equal(t, 600*time.Second, approvalTimeout(600_000), "600000 is the maximum")
}

func TestTrustACallerThatLeavesWithdrawsItsApproval(t *testing.T) {
	t.Parallel()
	f := newTrustFixture(t, nil)
	f.goTo("https://example.test/")
	ctx, cancel := context.WithCancel(t.Context())
	done := f.actAsync(ctx, f.agent, evalRequest("'gone'", 0))
	approval := f.nextApproval()
	cancel()
	require.ErrorIs(t, f.result(done), context.Canceled)
	assert.Empty(t, f.s.State().GetApprovals(), "the approval leaves the state with its caller")

	var notFound *NotFoundError
	require.ErrorAs(t, f.s.AnswerApproval(approval.GetApprovalId(), leapmuxv1.BrowserApprovalDecision_BROWSER_APPROVAL_DECISION_ALLOW_ONCE), &notFound)
	assert.False(t, f.wasEvaluated("'gone'"), "a later Allow runs nothing")
}

func TestTrustTakingControlWithdrawsEveryWaitingApproval(t *testing.T) {
	t.Parallel()
	f := newTrustFixture(t, nil)
	f.goTo("https://example.test/")
	first := f.actAsync(t.Context(), f.agent, evalRequest("'first'", 0))
	firstApproval := f.nextApproval()
	second := f.actAsync(t.Context(), f.agent, evalRequest("'second'", 0))
	f.nextApproval()
	require.Len(t, f.s.State().GetApprovals(), 2)

	f.s.SetController(leapmuxv1.BrowserController_BROWSER_CONTROLLER_USER)
	requireActionRefused(t, f.result(first), msgUserTookControl)
	requireActionRefused(t, f.result(second), msgUserTookControl)
	assert.Empty(t, f.s.State().GetApprovals())

	// An Allow after the take-over finds nothing, and even a hand-back does
	// not bring the action back.
	var notFound *NotFoundError
	require.ErrorAs(t, f.s.AnswerApproval(firstApproval.GetApprovalId(), leapmuxv1.BrowserApprovalDecision_BROWSER_APPROVAL_DECISION_ALLOW_ONCE), &notFound)
	f.s.SetController(leapmuxv1.BrowserController_BROWSER_CONTROLLER_AGENT)
	assert.False(t, f.wasEvaluated("'first'"))
	assert.False(t, f.wasEvaluated("'second'"))
}

func TestTrustAnAllowedActionRechecksTheControllerUnderTheLock(t *testing.T) {
	t.Parallel()
	f := newTrustFixture(t, nil)
	f.goTo("https://example.test/")
	// The test holds the action lock, as an action in flight does, while the
	// answer comes; the user takes control after the answer and before the
	// approved action takes the lock. The action is refused under the lock.
	f.s.actionMu.Lock()
	done := f.actAsync(t.Context(), f.agent, evalRequest("'raced'", 0))
	approval := f.nextApproval()
	f.answer(approval.GetApprovalId(), leapmuxv1.BrowserApprovalDecision_BROWSER_APPROVAL_DECISION_ALLOW_ONCE)
	f.s.SetController(leapmuxv1.BrowserController_BROWSER_CONTROLLER_USER)
	f.s.actionMu.Unlock()
	requireActionRefused(t, f.result(done), msgUserControls)
	assert.False(t, f.wasEvaluated("'raced'"))
}

func TestTrustAPageThatMovesBeforeTheActionRunsNothing(t *testing.T) {
	t.Parallel()
	f := newTrustFixture(t, nil)
	f.goTo("https://example.test/")
	p1 := pageOf(t, f.s, "")

	// The page redirects to another site while the approval waits.
	done := f.actAsync(t.Context(), f.agent, evalRequest("'moved'", 0))
	approval := f.nextApproval()
	f.server.emit(p1.sessionID, "Page.frameNavigated", map[string]any{"frame": map[string]any{
		"id": "frame-1", "loaderId": "loader-redirect", "url": "https://elsewhere.test/login", "securityOrigin": "https://elsewhere.test", "mimeType": "text/html",
	}})
	eventually(t, "the redirect", func() bool { return p1.URL() == "https://elsewhere.test/login" })
	f.answer(approval.GetApprovalId(), leapmuxv1.BrowserApprovalDecision_BROWSER_APPROVAL_DECISION_ALLOW_ONCE)
	requireActionRefused(t, f.result(done), "the page moved to https://elsewhere.test")
	assert.False(t, f.wasEvaluated("'moved'"))

	// An action that needed no approval at the check runs nothing when the
	// page moved to a read-only origin before the lock.
	f.goTo("http://localhost:3000/")
	req := evalRequest("'unchecked'", 0)
	checked, err := f.s.approveWrite(t.Context(), f.agent, req)
	require.NoError(t, err)
	assert.Empty(t, checked.approved)
	_, err = f.s.recheckWrite(t.Context(), checked, p1, req)
	require.NoError(t, err, "the page is still where the check saw it")
	_, err = f.s.recheckWrite(t.Context(), writeApproval{}, p1, req)
	require.NoError(t, err, "an ungated action is never rechecked")
	f.goTo("http://localhost:3001/")
	_, err = f.s.recheckWrite(t.Context(), checked, p1, req)
	assert.ErrorContains(t, err, "the page moved to http://localhost:3001")
	f.goTo("https://example.test/")
	_, err = f.s.recheckWrite(t.Context(), checked, p1, req)
	assert.ErrorContains(t, err, "the page moved to https://example.test")
	approved := writeApproval{
		initialFrames: []reachedFrame{{origin: "https://example.test"}},
		approved:      []string{"https://example.test"},
	}
	_, err = f.s.recheckWrite(t.Context(), approved, p1, req)
	require.NoError(t, err, "the approved origin runs")
	f.goTo("http://localhost:3000/")
	_, err = f.s.recheckWrite(t.Context(), approved, p1, req)
	assert.ErrorContains(t, err, "the page moved to http://localhost:3000", "an approval covers its own origin only")
}

func TestTrustALoopbackOriginMoveWhileAnActionWaitsForTheLock(t *testing.T) {
	t.Parallel()
	f := newTrustFixture(t, nil)
	f.goTo("http://localhost:3000/")
	p := pageOf(t, f.s, "")

	f.s.actionMu.Lock()
	unlock := sync.OnceFunc(f.s.actionMu.Unlock)
	defer unlock()
	checked := make(chan struct{})
	capture := sync.OnceFunc(func() { close(checked) })
	f.server.hook("Page.getFrameTree", func(json.RawMessage) (any, error) {
		tree := f.server.frameTree(p.sessionID)
		capture()
		return tree, nil
	})
	ctx := testutil.DeadlineContext(t)
	done := f.actAsync(ctx, f.agent, evalRequest("'stayed-put'", 0))
	select {
	case <-checked:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	f.server.emit(p.sessionID, "Page.frameNavigated", map[string]any{"frame": map[string]any{
		"id": "frame-1", "loaderId": "loopback-move", "url": "http://localhost:3001/",
		"securityOrigin": "http://localhost:3001", "mimeType": "text/html",
	}})
	eventually(t, "the new loopback origin", func() bool { return p.URL() == "http://localhost:3001/" })
	unlock()

	requireActionRefused(t, f.result(done), "the page moved to http://localhost:3001; the action did not run")
	assert.False(t, f.wasEvaluated("'stayed-put'"))
	assert.Empty(t, f.announced, "both origins ordinarily allow writes")
}

func TestTrustAUsersActionIsNeverGated(t *testing.T) {
	t.Parallel()
	f := newTrustFixture(t, nil)
	f.goTo("https://example.test/")
	f.s.SetController(leapmuxv1.BrowserController_BROWSER_CONTROLLER_USER)
	_, err := f.s.Act(t.Context(), Actor{User: true}, evalRequest("'user'", 0), ActionOptions{})
	require.NoError(t, err)
	assert.True(t, f.wasEvaluated("'user'"))
	assert.Empty(t, f.announced)
}

func TestTrustNavigationAndReadsAreNeverGated(t *testing.T) {
	t.Parallel()
	f := newTrustFixture(t, nil)
	f.goTo("https://example.test/")
	for _, req := range []*leapmuxv1.ActOnBrowserRequest{
		navigate("https://example.test/next"),
		{Action: &leapmuxv1.ActOnBrowserRequest_History{History: leapmuxv1.BrowserHistoryStep_BROWSER_HISTORY_STEP_STOP}},
		{Action: &leapmuxv1.ActOnBrowserRequest_Scroll{Scroll: &leapmuxv1.BrowserScrollAction{DeltaY: 100}}},
		{Action: &leapmuxv1.ActOnBrowserRequest_Hover{Hover: &leapmuxv1.BrowserPointerAction{Locator: &leapmuxv1.BrowserLocator{Locator: &leapmuxv1.BrowserLocator_Point{Point: &leapmuxv1.BrowserPoint{X: 5, Y: 5}}}}}},
		{Action: &leapmuxv1.ActOnBrowserRequest_Viewport{Viewport: &leapmuxv1.BrowserViewport{Width: 800, Height: 600}}},
	} {
		_, err := f.s.Act(t.Context(), f.agent, req, ActionOptions{})
		require.NoError(t, err, "%v", req.GetAction())
	}
	assert.Empty(t, f.announced)
}

func TestTrustTwoApprovalsWaitAtOnce(t *testing.T) {
	t.Parallel()
	f := newTrustFixture(t, nil)
	f.goTo("https://example.test/")
	first := f.actAsync(t.Context(), f.agent, evalRequest("'first'", 0))
	firstApproval := f.nextApproval()
	second := f.actAsync(t.Context(), f.agent, evalRequest("'second'", 0))
	secondApproval := f.nextApproval()
	assert.NotEqual(t, firstApproval.GetApprovalId(), secondApproval.GetApprovalId())
	assert.Equal(t, []string{firstApproval.GetApprovalId(), secondApproval.GetApprovalId()}, approvalIDs(f.s.State()), "the state lists them oldest first")

	f.answer(secondApproval.GetApprovalId(), leapmuxv1.BrowserApprovalDecision_BROWSER_APPROVAL_DECISION_ALLOW_ONCE)
	require.NoError(t, f.result(second))
	assert.True(t, f.wasEvaluated("'second'"))
	assert.Equal(t, []string{firstApproval.GetApprovalId()}, approvalIDs(f.s.State()), "the other one still waits")
	f.answer(firstApproval.GetApprovalId(), leapmuxv1.BrowserApprovalDecision_BROWSER_APPROVAL_DECISION_DENY)
	requireActionRefused(t, f.result(first), msgApprovalDenied)
	assert.False(t, f.wasEvaluated("'first'"))
}

func TestTrustAllowingASiteAnswersEveryApprovalOfIt(t *testing.T) {
	t.Parallel()
	f := newTrustFixture(t, nil)
	f.goTo("https://example.test/")
	first := f.actAsync(t.Context(), f.agent, evalRequest("'first'", 0))
	firstApproval := f.nextApproval()
	second := f.actAsync(t.Context(), f.agent, evalRequest("'second'", 0))
	f.nextApproval()
	f.answer(firstApproval.GetApprovalId(), leapmuxv1.BrowserApprovalDecision_BROWSER_APPROVAL_DECISION_ALLOW_ORIGIN)
	require.NoError(t, f.result(first))
	require.NoError(t, f.result(second), "the site's other approval needs no answer any more")
	assert.True(t, f.wasEvaluated("'second'"))
	assert.Empty(t, f.s.State().GetApprovals())
}

func TestTrustAnswerApprovalRefusesBadAnswers(t *testing.T) {
	t.Parallel()
	f := newTrustFixture(t, nil)
	f.goTo("https://example.test/")
	done := f.actAsync(t.Context(), f.agent, evalRequest("'answered'", 0))
	approval := f.nextApproval()

	var argErr *ArgumentError
	require.ErrorAs(t, f.s.AnswerApproval(approval.GetApprovalId(), leapmuxv1.BrowserApprovalDecision_BROWSER_APPROVAL_DECISION_UNSPECIFIED), &argErr)
	require.ErrorAs(t, f.s.AnswerApproval(approval.GetApprovalId(), leapmuxv1.BrowserApprovalDecision(9)), &argErr)
	require.ErrorAs(t, f.s.AnswerApproval("", leapmuxv1.BrowserApprovalDecision_BROWSER_APPROVAL_DECISION_DENY), &argErr)
	var notFound *NotFoundError
	require.ErrorAs(t, f.s.AnswerApproval("approval-999", leapmuxv1.BrowserApprovalDecision_BROWSER_APPROVAL_DECISION_DENY), &notFound)
	assert.Len(t, f.s.State().GetApprovals(), 1, "a bad answer leaves the approval waiting")

	f.answer(approval.GetApprovalId(), leapmuxv1.BrowserApprovalDecision_BROWSER_APPROVAL_DECISION_DENY)
	requireActionRefused(t, f.result(done), msgApprovalDenied)
	require.ErrorAs(t, f.s.AnswerApproval(approval.GetApprovalId(), leapmuxv1.BrowserApprovalDecision_BROWSER_APPROVAL_DECISION_ALLOW_ONCE), &notFound, "an approval ends once")
}

// An OPEN approval has no site either, but both of its Allow answers admit
// the agent (TestPolicyAdmitAgentAsksOnceForEachAgentInASession).
func TestTrustAnApprovalWithNoOriginTakesNoSite(t *testing.T) {
	t.Parallel()
	f := newTrustFixture(t, nil)
	done := make(chan error, 1)
	go func() {
		done <- f.s.awaitApproval(t.Context(), f.agent, leapmuxv1.BrowserApprovalKind_BROWSER_APPROVAL_KIND_ORIGIN_WRITE, "", "snapshot", time.Minute, true)
	}()
	approval := f.nextApproval()
	var argErr *ArgumentError
	require.ErrorAs(t, f.s.AnswerApproval(approval.GetApprovalId(), leapmuxv1.BrowserApprovalDecision_BROWSER_APPROVAL_DECISION_ALLOW_ORIGIN), &argErr)
	f.answer(approval.GetApprovalId(), leapmuxv1.BrowserApprovalDecision_BROWSER_APPROVAL_DECISION_ALLOW_ONCE)
	require.NoError(t, f.result(done))
}

func TestTrustARefusalOfTheActionAsksNobody(t *testing.T) {
	t.Parallel()
	f := newTrustFixture(t, nil)
	f.goTo("https://example.test/")

	_, err := f.s.Act(t.Context(), Actor{AgentTabID: "other-agent"}, evalRequest("1", 0), ActionOptions{})
	requireActionRefused(t, err, msgOtherAgent)

	req := evalRequest("1", 0)
	req.ExpectUrlPrefix = "https://elsewhere.test/"
	_, err = f.s.Act(t.Context(), f.agent, req, ActionOptions{})
	requireActionRefused(t, err, "does not start with")

	_, err = f.s.Act(t.Context(), f.agent, evalRequest("  ", 0), ActionOptions{})
	var argErr *ArgumentError
	require.ErrorAs(t, err, &argErr)

	onAbsentPage := evalRequest("1", 0)
	onAbsentPage.Target = &leapmuxv1.BrowserTarget{PageId: "p9"}
	_, err = f.s.Act(t.Context(), f.agent, onAbsentPage, ActionOptions{})
	var notFound *NotFoundError
	require.ErrorAs(t, err, &notFound)
	assert.Equal(t, "the browser tab has no page p9", notFound.Message)

	p1 := pageOf(t, f.s, "")
	f.server.emit(p1.sessionID, "Page.javascriptDialogOpening", map[string]any{"url": "https://example.test/", "message": "Sure?", "type": "confirm", "hasBrowserHandler": false, "defaultPrompt": ""})
	eventually(t, "the dialog", func() bool { return p1.Dialog() != nil })
	_, err = f.s.Act(t.Context(), f.agent, evalRequest("1", 0), ActionOptions{})
	requireActionRefused(t, err, `"Sure?"`)

	f.s.SetController(leapmuxv1.BrowserController_BROWSER_CONTROLLER_USER)
	_, err = f.s.Act(t.Context(), f.agent, evalRequest("1", 0), ActionOptions{})
	requireActionRefused(t, err, msgUserControls)

	assert.Empty(t, f.announced, "no refusal asked the user")
	assert.Empty(t, f.s.State().GetApprovals())
}

func TestTrustClosingTheTabEndsTheWait(t *testing.T) {
	t.Parallel()
	f := newTrustFixture(t, nil)
	f.goTo("https://example.test/")
	done := f.actAsync(t.Context(), f.agent, evalRequest("'closed'", 0))
	f.nextApproval()
	f.m.CloseSession(f.s.key.UserID, "tab-trust")
	require.ErrorIs(t, f.result(done), errSessionClosed)
	assert.False(t, f.wasEvaluated("'closed'"))
}

func TestTrustEveryEndOfAnApprovalIsReportedOnce(t *testing.T) {
	t.Parallel()
	ended := make(chan string, 16)
	f := newTrustFixture(t, nil, func(cfg *ManagerConfig) {
		cfg.OnApprovalEnded = func(userID userid.UserID, tabID, approvalID string) {
			assert.Equal(t, "user-1", userID.String())
			assert.Equal(t, "tab-trust", tabID)
			ended <- approvalID
		}
	})
	f.goTo("https://example.test/")
	nextEnd := func(how string) string {
		t.Helper()
		select {
		case approvalID := <-ended:
			return approvalID
		case <-time.After(30 * time.Second):
			t.Fatalf("no end was reported for %s", how)
			return ""
		}
	}

	done := f.actAsync(t.Context(), f.agent, evalRequest("'answered'", 0))
	approval := f.nextApproval()
	f.answer(approval.GetApprovalId(), leapmuxv1.BrowserApprovalDecision_BROWSER_APPROVAL_DECISION_DENY)
	requireActionRefused(t, f.result(done), msgApprovalDenied)
	assert.Equal(t, approval.GetApprovalId(), nextEnd("an answer"))

	ctx, cancel := context.WithCancel(t.Context())
	done = f.actAsync(ctx, f.agent, evalRequest("'left'", 0))
	approval = f.nextApproval()
	cancel()
	require.ErrorIs(t, f.result(done), context.Canceled)
	assert.Equal(t, approval.GetApprovalId(), nextEnd("a caller that left"))

	done = f.actAsync(t.Context(), f.agent, evalRequest("'taken'", 0))
	approval = f.nextApproval()
	f.s.SetController(leapmuxv1.BrowserController_BROWSER_CONTROLLER_USER)
	requireActionRefused(t, f.result(done), msgUserTookControl)
	assert.Equal(t, approval.GetApprovalId(), nextEnd("the user's taking control"))
	f.s.SetController(leapmuxv1.BrowserController_BROWSER_CONTROLLER_AGENT)

	done = f.actAsync(t.Context(), f.agent, evalRequest("'closed'", 0))
	approval = f.nextApproval()
	f.m.CloseSession(f.s.key.UserID, "tab-trust")
	require.ErrorIs(t, f.result(done), errSessionClosed)
	assert.Equal(t, approval.GetApprovalId(), nextEnd("the tab's close"))

	assert.Empty(t, ended, "each approval ends once")
}

func TestTrustSummaryNamesTheVerbAndTheElement(t *testing.T) {
	t.Parallel()
	f := newTrustFixture(t, nil)
	f.goTo("https://example.test/")
	// The fake page has a button "Sign in" at every point.
	f.server.hook("DOM.getNodeForLocation", func(json.RawMessage) (any, error) {
		return map[string]any{"backendNodeId": 7, "frameId": "frame-1"}, nil
	})
	f.server.hook("DOM.resolveNode", func(json.RawMessage) (any, error) {
		return map[string]any{"object": map[string]any{"type": "object", "objectId": "obj-7"}}, nil
	})
	f.server.hook("Accessibility.getPartialAXTree", func(json.RawMessage) (any, error) {
		return map[string]any{"nodes": []any{map[string]any{
			"nodeId": "1", "ignored": false, "backendDOMNodeId": 7,
			"role": map[string]any{"type": "role", "value": "button"},
			"name": map[string]any{"type": "computedString", "value": "Sign in"},
		}}}, nil
	})
	at := &leapmuxv1.BrowserLocator{Locator: &leapmuxv1.BrowserLocator_Point{Point: &leapmuxv1.BrowserPoint{X: 10, Y: 20}}}
	p := pageOf(t, f.s, "")
	for _, tc := range []struct {
		req  *leapmuxv1.ActOnBrowserRequest
		want string
	}{
		{&leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Click{Click: &leapmuxv1.BrowserPointerAction{Locator: at}}}, `click button "Sign in"`},
		{&leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Click{Click: &leapmuxv1.BrowserPointerAction{Locator: at, ClickCount: 2}}}, `dblclick button "Sign in"`},
		{&leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Click{Click: &leapmuxv1.BrowserPointerAction{Locator: at, ClickCount: 3}}}, `click button "Sign in"`},
		{&leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Fill{Fill: &leapmuxv1.BrowserFillAction{Locator: at, Text: "x"}}}, `fill button "Sign in"`},
		{&leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Type{Type: &leapmuxv1.BrowserTypeAction{Text: "x"}}}, `type the focused element`},
		{&leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Press{Press: &leapmuxv1.BrowserPressAction{Keys: "Enter"}}}, `press "Enter" on the focused element`},
		{&leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Select{Select: &leapmuxv1.BrowserSelectAction{Locator: at, Values: []string{"a"}}}}, `select button "Sign in"`},
		{&leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Check{Check: &leapmuxv1.BrowserCheckAction{Locator: at, Checked: true}}}, `check button "Sign in"`},
		{&leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Check{Check: &leapmuxv1.BrowserCheckAction{Locator: at}}}, `uncheck button "Sign in"`},
		{&leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Drag{Drag: &leapmuxv1.BrowserDragAction{From: at, To: at}}}, `drag button "Sign in" to button "Sign in"`},
		{&leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Upload{Upload: &leapmuxv1.BrowserUploadAction{Locator: at, Paths: []string{"/x"}}}}, `upload button "Sign in"`},
		{&leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Eval{Eval: &leapmuxv1.BrowserEvalAction{Expression: "el.click()", Element: at}}}, `eval "el.click()" on button "Sign in"`},
	} {
		intent := writeIntentOf(tc.req)
		require.NotEmpty(t, intent.verb, tc.want)
		summary, err := p.actionSummary(t.Context(), intent)
		require.NoError(t, err)
		assert.Equal(t, tc.want, summary)
	}

	// Long keys, a long expression, and a long name are cut to
	// maxSummaryLabelBytes with an ellipsis, so the state stays small. An
	// expression loses its surrounding space first.
	long := strings.Repeat("a", 4096)
	cut := strings.Repeat("a", maxSummaryLabelBytes-len("…")) + "…"
	summary, err := p.actionSummary(t.Context(), writeIntentOf(&leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Press{Press: &leapmuxv1.BrowserPressAction{Keys: long}}}))
	require.NoError(t, err)
	assert.Equal(t, `press "`+cut+`" on the focused element`, summary)
	summary, err = p.actionSummary(t.Context(), writeIntentOf(evalRequest("  \n"+long+"\t ", 0)))
	require.NoError(t, err)
	assert.Equal(t, `eval "`+cut+`"`, summary)
	f.server.hook("Accessibility.getPartialAXTree", func(json.RawMessage) (any, error) {
		return map[string]any{"nodes": []any{map[string]any{
			"nodeId": "1", "ignored": false, "backendDOMNodeId": 7,
			"role": map[string]any{"type": "role", "value": "button"},
			"name": map[string]any{"type": "computedString", "value": long},
		}}}, nil
	})
	summary, err = p.actionSummary(t.Context(), writeIntentOf(&leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Click{Click: &leapmuxv1.BrowserPointerAction{Locator: at}}}))
	require.NoError(t, err)
	assert.Equal(t, `click button "`+cut+`"`, summary)

	for _, req := range []*leapmuxv1.ActOnBrowserRequest{
		navigate("https://example.test/"),
		{Action: &leapmuxv1.ActOnBrowserRequest_Hover{Hover: &leapmuxv1.BrowserPointerAction{Locator: at}}},
		{Action: &leapmuxv1.ActOnBrowserRequest_Scroll{Scroll: &leapmuxv1.BrowserScrollAction{}}},
		{Action: &leapmuxv1.ActOnBrowserRequest_Dialog{Dialog: &leapmuxv1.BrowserDialogAnswer{}}},
		{Action: &leapmuxv1.ActOnBrowserRequest_Page{Page: &leapmuxv1.BrowserPageAction{}}},
	} {
		intent := writeIntentOf(req)
		assert.Empty(t, intent.verb, "%v requires no approval", req.GetAction())
	}
}

func TestTrustRefusalOfAMovedFrameStatesItsSite(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		frame reachedFrame
		want  string
	}{
		{reachedFrame{origin: "https://elsewhere.test", main: true}, "the page moved to https://elsewhere.test; the action did not run"},
		{reachedFrame{origin: "https://elsewhere.test"}, "a frame of the page moved to https://elsewhere.test; the action did not run"},
		{reachedFrame{main: true}, "the page moved to a document whose site is unknown; the action did not run"},
		{reachedFrame{}, "a frame of the page moved to a document whose site is unknown; the action did not run"},
	} {
		var refused *RefusedError
		require.ErrorAs(t, tc.frame.movedRefusal(), &refused)
		assert.Equal(t, tc.want, refused.Message)
	}
}

// writeIntentOf specifies which elements an agent's write reaches, and so which
// frames' sites the trust zones check.
func TestTrustWriteTargetsOfEachAction(t *testing.T) {
	t.Parallel()
	at := &leapmuxv1.BrowserLocator{Locator: &leapmuxv1.BrowserLocator_Ref{Ref: "e1"}}
	to := &leapmuxv1.BrowserLocator{Locator: &leapmuxv1.BrowserLocator_Ref{Ref: "e2"}}
	for _, tc := range []struct {
		name     string
		action   *leapmuxv1.ActOnBrowserRequest
		locators []*leapmuxv1.BrowserLocator
		focus    bool
	}{
		{"click", &leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Click{Click: &leapmuxv1.BrowserPointerAction{Locator: at}}}, []*leapmuxv1.BrowserLocator{at}, false},
		{"fill", &leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Fill{Fill: &leapmuxv1.BrowserFillAction{Locator: at}}}, []*leapmuxv1.BrowserLocator{at}, false},
		{"type into an element", &leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Type{Type: &leapmuxv1.BrowserTypeAction{Locator: at}}}, []*leapmuxv1.BrowserLocator{at}, false},
		{"type into the focus", &leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Type{Type: &leapmuxv1.BrowserTypeAction{Locator: &leapmuxv1.BrowserLocator{}}}}, nil, true},
		{"press on an element", &leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Press{Press: &leapmuxv1.BrowserPressAction{Locator: at}}}, []*leapmuxv1.BrowserLocator{at}, false},
		{"press on the focus", &leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Press{Press: &leapmuxv1.BrowserPressAction{}}}, nil, true},
		{"select", &leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Select{Select: &leapmuxv1.BrowserSelectAction{Locator: at}}}, []*leapmuxv1.BrowserLocator{at}, false},
		{"check", &leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Check{Check: &leapmuxv1.BrowserCheckAction{Locator: at}}}, []*leapmuxv1.BrowserLocator{at}, false},
		{"drag", &leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Drag{Drag: &leapmuxv1.BrowserDragAction{From: at, To: to}}}, []*leapmuxv1.BrowserLocator{at, to}, false},
		{"upload", &leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Upload{Upload: &leapmuxv1.BrowserUploadAction{Locator: at}}}, []*leapmuxv1.BrowserLocator{at}, false},
		{"eval on an element", &leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Eval{Eval: &leapmuxv1.BrowserEvalAction{Element: at}}}, []*leapmuxv1.BrowserLocator{at}, false},
		// An eval with no element runs in the main frame; it neither targets
		// an element nor follows the focus.
		{"eval on the page", &leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Eval{Eval: &leapmuxv1.BrowserEvalAction{}}}, nil, false},
		// A click with no locator keeps its missing locator, so its
		// resolution fails as the click's own would.
		{"click with no locator", &leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Click{Click: &leapmuxv1.BrowserPointerAction{}}}, []*leapmuxv1.BrowserLocator{nil}, false},
		{"a navigation", navigate("https://example.test/"), nil, false},
	} {
		intent := writeIntentOf(tc.action)
		locators, focus := intent.locators, intent.focus
		assert.Equal(t, tc.locators, locators, tc.name)
		assert.Equal(t, tc.focus, focus, tc.name)
	}
}

func TestTrustApprovalTimeoutBoundaries(t *testing.T) {
	t.Parallel()
	for _, ms := range []int32{0, 1, 600_000} {
		assert.NoError(t, validateApprovalTimeout(ms), ms)
	}
	for _, ms := range []int32{-1, 600_001, math.MaxInt32, math.MinInt32} {
		var argErr *ArgumentError
		require.ErrorAs(t, validateApprovalTimeout(ms), &argErr, ms)
		assert.Equal(t, "approval_timeout_ms must be between 0 and 600000", argErr.Message)
	}
	assert.Equal(t, defaultApprovalTimeout, approvalTimeout(0), "0 selects the default")
	assert.Equal(t, time.Millisecond, approvalTimeout(1))
}

func TestTrustOriginOfAURL(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		url, origin, host string
	}{
		{"https://example.test/a?b#c", "https://example.test", "example.test"},
		{"HTTPS://Example.TEST:8443/x", "https://example.test:8443", "Example.TEST"},
		// The user info of a URL is no part of its origin.
		{"http://ada:secret@example.test/", "http://example.test", "example.test"},
		{"http://[::1]:3000/", "http://[::1]:3000", "::1"},
		// A URL with no host is its own origin, and has no host to classify.
		{AboutBlank, AboutBlank, ""},
		{"data:text/html,<b>x</b>", "data:text/html,<b>x</b>", ""},
		{"", "", ""},
		// A URL that does not parse is its own origin too.
		{"http://[::1", "http://[::1", ""},
	} {
		origin, host := originOf(tc.url)
		assert.Equal(t, tc.origin, origin, tc.url)
		assert.Equal(t, tc.host, host, tc.url)
	}
}

// A session that has no egress proxy, such as one that never opened, has no
// recorded class: only a localhost name is an app origin then.
func TestTrustAnUnopenedSessionClassifiesByNameOnly(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-unopened", "agent-tab")
	require.Nil(t, s.Proxy())
	_, recorded := s.hostClass("127.0.0.1")
	assert.False(t, recorded, "no proxy recorded a class")
	assert.False(t, s.needsApproval(originOf("http://localhost:3000/")))
	assert.False(t, s.needsApproval(originOf("http://app.localhost/")))
	assert.True(t, s.needsApproval(originOf("http://127.0.0.1:3000/")), "an address literal needs a recorded class")
	assert.True(t, s.needsApproval(originOf(AboutBlank)), "a document with no host always waits")
}

// A read of the page that fails while the trust zones check an action ends the
// action before anyone is asked: the check cannot say which sites it reaches.
func TestTrustAFailedReadOfThePageAsksNobody(t *testing.T) {
	t.Parallel()
	point := &leapmuxv1.BrowserLocator{Locator: &leapmuxv1.BrowserLocator_Point{Point: &leapmuxv1.BrowserPoint{X: 10, Y: 20}}}
	for _, tc := range []struct {
		name  string
		setUp func(f *trustFixture)
		req   *leapmuxv1.ActOnBrowserRequest
		want  string
	}{
		{
			name: "the frame tree",
			setUp: func(f *trustFixture) {
				f.server.hook("Page.getFrameTree", func(json.RawMessage) (any, error) { return nil, errors.New("Frame tree unavailable") })
			},
			req:  evalRequest("'tree'", 0),
			want: "read the page's frames",
		},
		{
			name: "the target element",
			setUp: func(f *trustFixture) {
				answerPointHits(f.server, pageOf(f.t, f.s, ""))
				f.server.hook("DOM.describeNode", func(json.RawMessage) (any, error) { return nil, errors.New("Could not find node") })
			},
			req:  &leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Eval{Eval: &leapmuxv1.BrowserEvalAction{Expression: "'element'", Element: point}}},
			want: "read the target element",
		},
		{
			name: "the focus",
			setUp: func(f *trustFixture) {
				f.server.hook("Runtime.evaluate", func(params json.RawMessage) (any, error) {
					var p struct {
						Expression string `json:"expression"`
					}
					_ = json.Unmarshal(params, &p)
					if p.Expression != focusedElementJS {
						return nil, fmt.Errorf("unexpected evaluation %q", p.Expression)
					}
					return map[string]any{
						"result":           map[string]any{"type": "object"},
						"exceptionDetails": map[string]any{"exceptionId": 1, "text": "Uncaught", "lineNumber": 0, "columnNumber": 0},
					}, nil
				})
			},
			req:  &leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Press{Press: &leapmuxv1.BrowserPressAction{Keys: "Enter"}}},
			want: "read the focused element",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newTrustFixture(t, nil)
			f.goTo("https://example.test/")
			tc.setUp(f)
			_, err := f.s.Act(t.Context(), f.agent, tc.req, ActionOptions{})
			require.ErrorContains(t, err, tc.want)
			assert.Empty(t, f.announced, "nobody was asked")
			assert.Empty(t, f.s.State().GetApprovals())
			assert.Zero(t, f.server.called("Input.dispatchKeyEvent"), "no key reached the page")
			assert.False(t, f.wasEvaluated("'tree'") || f.wasEvaluated("'element'"), "no expression ran")
		})
	}
}

// The recheck under the action lock reads the frames again; a read that fails
// there runs nothing, although the user approved the action.
func TestTrustAFailedReadAtTheRecheckRunsNothing(t *testing.T) {
	t.Parallel()
	f := newTrustFixture(t, nil)
	f.goTo("https://example.test/")
	done := f.actAsync(t.Context(), f.agent, evalRequest("'approved'", 0))
	approval := f.nextApproval()
	f.server.hook("Page.getFrameTree", func(json.RawMessage) (any, error) { return nil, errors.New("Frame tree unavailable") })
	f.answer(approval.GetApprovalId(), leapmuxv1.BrowserApprovalDecision_BROWSER_APPROVAL_DECISION_ALLOW_ONCE)
	require.ErrorContains(t, f.result(done), "read the page's frames")
	assert.False(t, f.wasEvaluated("'approved'"))
}

// An approved action runs only while it reaches every origin that the user
// approved: an approval described an action there.
func TestTrustRecheckRefusesAnActionThatNoLongerReachesAnApprovedOrigin(t *testing.T) {
	t.Parallel()
	f := newTrustFixture(t, nil)
	f.goTo("https://example.test/")
	p := pageOf(t, f.s, "")
	req := evalRequest("'recheck'", 0)
	for _, tc := range []struct {
		approved []string
		want     string
	}{
		{[]string{"https://example.test", "https://other.test"}, "the action no longer reaches https://other.test, which the user approved; the action did not run"},
		{[]string{"https://example.test", ""}, "the action no longer reaches a document whose site is unknown, which the user approved; the action did not run"},
	} {
		w := writeApproval{
			initialFrames: []reachedFrame{{origin: tc.approved[0]}, {origin: tc.approved[1]}},
			approved:      tc.approved,
		}
		_, err := f.s.recheckWrite(t.Context(), w, p, req)
		var refused *RefusedError
		require.ErrorAs(t, err, &refused, tc.approved)
		assert.Equal(t, tc.want, refused.Message)
	}
	assert.False(t, f.wasEvaluated("'recheck'"))
}

// An approval never starts in a session that the user controls or that
// closed: the user's control withdrew every approval, and a closed tab can
// run nothing.
func TestTrustAnApprovalOfAnEndedWaitIsNeverAnnounced(t *testing.T) {
	t.Parallel()
	f := newTrustFixture(t, nil)
	f.goTo("https://example.test/")
	f.s.SetController(leapmuxv1.BrowserController_BROWSER_CONTROLLER_USER)
	err := f.s.awaitApproval(t.Context(), f.agent, leapmuxv1.BrowserApprovalKind_BROWSER_APPROVAL_KIND_ORIGIN_WRITE, "https://example.test", "eval \"1\"", time.Minute, true)
	requireActionRefused(t, err, msgUserTookControl)

	f.s.SetController(leapmuxv1.BrowserController_BROWSER_CONTROLLER_AGENT)
	f.m.CloseSession(f.s.key.UserID, "tab-trust")
	err = f.s.awaitApproval(t.Context(), f.agent, leapmuxv1.BrowserApprovalKind_BROWSER_APPROVAL_KIND_ORIGIN_WRITE, "https://example.test", "eval \"1\"", time.Minute, true)
	require.ErrorIs(t, err, errSessionClosed)
	assert.Empty(t, f.announced, "neither wait was announced")
	assert.Empty(t, f.s.State().GetApprovals())
}

// Two answers to one approval at once: one of them ends it, the other finds
// no approval, and the action runs as the winner said.
func TestTrustConcurrentAnswersEndAnApprovalOnce(t *testing.T) {
	t.Parallel()
	f := newTrustFixture(t, nil)
	f.goTo("https://example.test/")
	for i := range 8 {
		expression := fmt.Sprintf("'race %d'", i)
		done := f.actAsync(t.Context(), f.agent, evalRequest(expression, 0))
		approval := f.nextApproval()
		start := make(chan struct{})
		var wg sync.WaitGroup
		answers := map[leapmuxv1.BrowserApprovalDecision]error{}
		var mu sync.Mutex
		for _, decision := range []leapmuxv1.BrowserApprovalDecision{
			leapmuxv1.BrowserApprovalDecision_BROWSER_APPROVAL_DECISION_ALLOW_ONCE,
			leapmuxv1.BrowserApprovalDecision_BROWSER_APPROVAL_DECISION_DENY,
		} {
			wg.Go(func() {
				<-start
				err := f.s.AnswerApproval(approval.GetApprovalId(), decision)
				mu.Lock()
				answers[decision] = err
				mu.Unlock()
			})
		}
		close(start)
		wg.Wait()
		allowErr := answers[leapmuxv1.BrowserApprovalDecision_BROWSER_APPROVAL_DECISION_ALLOW_ONCE]
		denyErr := answers[leapmuxv1.BrowserApprovalDecision_BROWSER_APPROVAL_DECISION_DENY]
		require.NotEqual(t, allowErr == nil, denyErr == nil, "exactly one answer ends the approval: allow %v, deny %v", allowErr, denyErr)
		var notFound *NotFoundError
		err := f.result(done)
		if allowErr == nil {
			require.ErrorAs(t, denyErr, &notFound)
			require.NoError(t, err)
			assert.True(t, f.wasEvaluated(expression))
		} else {
			require.ErrorAs(t, allowErr, &notFound)
			requireActionRefused(t, err, msgApprovalDenied)
			assert.False(t, f.wasEvaluated(expression))
		}
		assert.Empty(t, f.s.State().GetApprovals())
	}
}

func TestTrustApprovalsOfSeparateSessionsHaveDistinctIDs(t *testing.T) {
	t.Parallel()
	approval := func() string {
		f := newTrustFixture(t, nil)
		f.goTo("https://example.test/")
		done := f.actAsync(t.Context(), f.agent, evalRequest("1", 0))
		id := f.nextApproval().GetApprovalId()
		f.answer(id, leapmuxv1.BrowserApprovalDecision_BROWSER_APPROVAL_DECISION_DENY)
		requireActionRefused(t, f.result(done), msgApprovalDenied)
		return id
	}

	assert.NotEqual(t, approval(), approval(), "recreating the same tab must issue a new approval ID")
}

// The trust state ends each approval once: an approval that no longer waits
// takes no second outcome, which would block on its buffer of one.
func TestTrustStateEndsEachApprovalOnce(t *testing.T) {
	t.Parallel()
	pending := func(id string) *pendingApproval {
		return &pendingApproval{approval: &leapmuxv1.BrowserApproval{ApprovalId: id, Summary: "click"}, outcome: make(chan approvalOutcome, 2)}
	}
	first, second := pending("approval-1"), pending("approval-2")
	f := newTrustFixture(t, nil)
	s := f.s
	state := &s.trust
	s.mu.Lock()
	state.waiting = []*pendingApproval{first, second}
	s.mu.Unlock()
	assert.Nil(t, (&trustState{}).approvalsLocked(), "no approval waits")

	s.mu.Lock()
	defer s.mu.Unlock()
	assert.True(t, s.resolveApprovalLocked(first, approvalOutcome{decision: leapmuxv1.BrowserApprovalDecision_BROWSER_APPROVAL_DECISION_ALLOW_ONCE}))
	assert.False(t, s.resolveApprovalLocked(first, approvalOutcome{decision: leapmuxv1.BrowserApprovalDecision_BROWSER_APPROVAL_DECISION_DENY}))
	require.Len(t, first.outcome, 1)
	assert.Equal(t, leapmuxv1.BrowserApprovalDecision_BROWSER_APPROVAL_DECISION_ALLOW_ONCE, (<-first.outcome).decision, "the first outcome wins")
	assert.Equal(t, uint64(1), s.activity.lastSeq(), "the second answer appends nothing")
	assert.False(t, state.removeLocked(first), "an ended approval no longer waits")
	assert.Nil(t, state.find("approval-1"))

	// The state lists copies: a change to a listed approval changes nothing
	// that waits.
	listed := state.approvalsLocked()
	require.Len(t, listed, 1)
	listed[0].Summary = "changed"
	assert.Equal(t, "click", state.find("approval-2").approval.GetSummary())

	stop := errors.New("the tab closed")
	s.withdrawAllApprovalsLocked(stop)
	assert.ErrorIs(t, (<-second.outcome).err, stop)
	assert.Empty(t, state.waiting)
	s.withdrawAllApprovalsLocked(stop)
	assert.Empty(t, second.outcome, "a withdrawal of nothing sends nothing")
	assert.Equal(t, uint64(2), s.activity.lastSeq(), "the withdrawal appends one entry")
}

// An element that the accessibility tree gives no role or name reads as its
// tag and text, and as "an element" when even that read fails.
func TestTrustSummaryOfAnElementWithNoAccessibleName(t *testing.T) {
	t.Parallel()
	f := newTrustFixture(t, nil)
	f.goTo("https://example.test/")
	p := pageOf(t, f.s, "")
	answerPointHits(f.server, p)
	click := &leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Click{Click: &leapmuxv1.BrowserPointerAction{
		Locator: &leapmuxv1.BrowserLocator{Locator: &leapmuxv1.BrowserLocator_Point{Point: &leapmuxv1.BrowserPoint{X: 10, Y: 20}}},
	}}}
	axNodeOf := func(role, name string, ignored bool) map[string]any {
		return map[string]any{
			"nodeId": "n-" + role, "ignored": ignored, "backendDOMNodeId": 7,
			"role": map[string]any{"type": "role", "value": role},
			"name": map[string]any{"type": "computedString", "value": name},
		}
	}
	describe := func(answer map[string]any, err error) {
		f.server.hook("Runtime.callFunctionOn", func(json.RawMessage) (any, error) { return answer, err })
	}
	for _, tc := range []struct {
		name     string
		ax       func(json.RawMessage) (any, error)
		describe map[string]any
		want     string
	}{
		{
			name: "the first node with a role, past ignored and generic ones",
			ax: func(json.RawMessage) (any, error) {
				return map[string]any{"nodes": []any{axNodeOf("button", "Hidden", true), axNodeOf("generic", "Wrapper", false), axNodeOf("none", "", false), axNodeOf("Link", "  ", false)}}, nil
			},
			want: "click link",
		},
		{
			name:     "a tree that the browser cannot read",
			ax:       func(json.RawMessage) (any, error) { return nil, errors.New("Node is not an element") },
			describe: map[string]any{"result": map[string]any{"type": "string", "value": `<div id="save"> "Save"`}},
			want:     `click <div id="save"> "Save"`,
		},
		{
			name: "only ignored nodes, and a description that throws",
			ax: func(json.RawMessage) (any, error) {
				return map[string]any{"nodes": []any{axNodeOf("button", "Hidden", true)}}, nil
			},
			describe: map[string]any{"result": map[string]any{"type": "object"}, "exceptionDetails": map[string]any{"exceptionId": 1, "text": "Uncaught", "lineNumber": 0, "columnNumber": 0}},
			want:     "click an element",
		},
		{
			name:     "no node and an empty description",
			ax:       func(json.RawMessage) (any, error) { return map[string]any{"nodes": []any{}}, nil },
			describe: map[string]any{"result": map[string]any{"type": "string", "value": ""}},
			want:     "click an element",
		},
	} {
		f.server.hook("Accessibility.getPartialAXTree", tc.ax)
		describe(tc.describe, nil)
		summary, err := p.actionSummary(t.Context(), writeIntentOf(click))
		require.NoError(t, err, tc.name)
		assert.Equal(t, tc.want, summary, tc.name)
	}
}

// A summary names elements that the action's own resolution found a moment
// before; an element that no longer resolves fails the summary, so no
// approval asks about an element that nobody can name.
func TestTrustSummaryOfAnElementThatDoesNotResolveFails(t *testing.T) {
	t.Parallel()
	f := newTrustFixture(t, nil)
	f.goTo("https://example.test/")
	p := pageOf(t, f.s, "")
	answerPointHits(f.server, p)
	good := &leapmuxv1.BrowserLocator{Locator: &leapmuxv1.BrowserLocator_Point{Point: &leapmuxv1.BrowserPoint{X: 10, Y: 20}}}
	gone := &leapmuxv1.BrowserLocator{Locator: &leapmuxv1.BrowserLocator_Ref{Ref: "e404"}}
	for _, tc := range []struct {
		name string
		verb string
		req  *leapmuxv1.ActOnBrowserRequest
	}{
		{"the start of a drag", "drag", &leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Drag{Drag: &leapmuxv1.BrowserDragAction{From: gone, To: good}}}},
		{"the end of a drag", "drag", &leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Drag{Drag: &leapmuxv1.BrowserDragAction{From: good, To: gone}}}},
		{"the element of a press", "press", &leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Press{Press: &leapmuxv1.BrowserPressAction{Keys: "Enter", Locator: gone}}}},
		{"the element of an eval", "eval", &leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Eval{Eval: &leapmuxv1.BrowserEvalAction{Expression: "1", Element: gone}}}},
		{"the element of a click", "click", &leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Click{Click: &leapmuxv1.BrowserPointerAction{Locator: gone}}}},
	} {
		summary, err := p.actionSummary(t.Context(), writeIntentOf(tc.req))
		require.Error(t, err, tc.name)
		assert.Empty(t, summary, tc.name)
	}
}
