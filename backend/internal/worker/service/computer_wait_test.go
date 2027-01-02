package service

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/coder/quartz"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/emptypb"

	computeripcv1 "github.com/leapmux/leapmux/generated/proto/leapmux/computer_ipc/v1"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/channel"
	"github.com/leapmux/leapmux/internal/worker/computer"
)

const waitTabID = "comp-wait"

// setupComputerWait gives a Computer tab with a live session on a mock clock.
func setupComputerWait(t *testing.T) (*Service, *testServiceDispatcher, *fakeServiceCompanion, *quartz.Mock) {
	t.Helper()
	clock := testutil.NewQuartzMock(t)
	svc, td, _ := setupTestService(t, withClock(clock))
	fake := installTestComputerManager(t, svc, true)
	seedOwnedComputerAgent(t, svc, "user-1", "agent-1", false, false)
	registerTestComputerTab(t, svc, waitTabID, "agent-1")
	ensureComputer(t, svc, waitTabID, physicalMode, "agent-1")
	return svc, td, fake, clock
}

// passTime moves the clock from event to event, because the manager also has timers.
func passTime(t *testing.T, clock *quartz.Mock, duration time.Duration) {
	t.Helper()
	ctx := testutil.DeadlineContext(t)
	for duration > 0 {
		step := duration
		if next, scheduled := clock.Peek(); scheduled {
			step = min(step, next)
		}
		clock.Advance(step).MustWait(ctx)
		duration -= step
	}
}

// foundElements is the answer of a search that found elements with these names.
func foundElements(truncated bool, names ...string) *leapmuxv1.InspectComputerResponse {
	found := &leapmuxv1.ComputerSnapshot{Truncated: truncated}
	for _, name := range names {
		found.Elements = append(found.Elements, &leapmuxv1.ComputerElement{RefId: "e1", Role: "button", Name: name})
	}
	return &leapmuxv1.InspectComputerResponse{Result: &leapmuxv1.InspectComputerResponse_Find{Find: found}}
}

// Each of these waits for at most timeout. 0 selects the default.

func waitForText(text string, timeout time.Duration) *leapmuxv1.WaitForComputerRequest {
	return &leapmuxv1.WaitForComputerRequest{TabId: waitTabID, TimeoutMs: uint32(timeout.Milliseconds()), Condition: &leapmuxv1.WaitForComputerRequest_Text{Text: text}}
}

func waitForNoText(text string, timeout time.Duration) *leapmuxv1.WaitForComputerRequest {
	return &leapmuxv1.WaitForComputerRequest{TabId: waitTabID, TimeoutMs: uint32(timeout.Milliseconds()), Condition: &leapmuxv1.WaitForComputerRequest_TextGone{TextGone: text}}
}

func waitForControl(timeout time.Duration) *leapmuxv1.WaitForComputerRequest {
	return &leapmuxv1.WaitForComputerRequest{TabId: waitTabID, TimeoutMs: uint32(timeout.Milliseconds()), Condition: &leapmuxv1.WaitForComputerRequest_AgentControl{AgentControl: &emptypb.Empty{}}}
}

// catchCalls gives the calls of a trap through a channel, until ctx ends.
func catchCalls(ctx context.Context, trap *quartz.Trap) <-chan *quartz.Call {
	calls := make(chan *quartz.Call)
	go func() {
		for {
			call, err := trap.Wait(ctx)
			if err != nil {
				return
			}
			select {
			case calls <- call:
			case <-ctx.Done():
				return
			}
		}
	}()
	return calls
}

// waitRun is a finished wait and the timers that it used.
type waitRun struct {
	*testResponseWriter
	limit  time.Duration
	pauses []time.Duration
}

// runWait runs a wait to its end. It catches each timer of the wait, and it moves the
// clock only while the wait sleeps, so no timer appears during a move.
func runWait(t *testing.T, td *testServiceDispatcher, clock *quartz.Mock, req *leapmuxv1.WaitForComputerRequest) waitRun {
	t.Helper()
	ctx, cancel := context.WithCancel(testutil.DeadlineContext(t))
	defer cancel()
	limitTrap, pauseTrap := clock.Trap().AfterFunc("computer", "wait"), clock.Trap().NewTimer("wait-pause")
	defer limitTrap.Close()
	defer pauseTrap.Close()
	limits, pauses := catchCalls(ctx, limitTrap), catchCalls(ctx, pauseTrap)
	done := startComputerCall(td, computerAgentCaller("agent-1"), waitForComputer, req)
	var run waitRun
	var passed time.Duration
	for {
		select {
		case run.testResponseWriter = <-done:
			return run
		case call := <-limits:
			run.limit = call.Duration
			call.MustRelease(ctx)
		case call := <-pauses:
			run.pauses = append(run.pauses, call.Duration)
			call.MustRelease(ctx)
			step := min(call.Duration, run.limit-passed)
			passTime(t, clock, step)
			passed += step
		case <-ctx.Done():
			require.FailNow(t, "timed out waiting for the wait to end")
		}
	}
}

// openWaits are waits that run at the same time. The clock moves only while each of them
// sleeps, so no timer appears during a move.
type openWaits struct {
	t      *testing.T
	ctx    context.Context
	clock  *quartz.Mock
	pauses <-chan *quartz.Call
	ends   chan endedWait
	// awake counts the waits that neither ended nor sleep.
	awake int
	// wakeAt holds the end of each sleep.
	wakeAt  []time.Time
	answers map[string]*testResponseWriter
}

type endedWait struct {
	name   string
	answer *testResponseWriter
}

func newOpenWaits(t *testing.T, clock *quartz.Mock) *openWaits {
	t.Helper()
	ctx, cancel := context.WithCancel(testutil.DeadlineContext(t))
	trap := clock.Trap().NewTimer("wait-pause")
	t.Cleanup(func() {
		cancel()
		trap.Close()
	})
	return &openWaits{t: t, ctx: ctx, clock: clock, pauses: catchCalls(ctx, trap), ends: make(chan endedWait), answers: map[string]*testResponseWriter{}}
}

func (w *openWaits) start(td *testServiceDispatcher, name string, caller channel.Caller, req *leapmuxv1.WaitForComputerRequest) {
	done := startComputerCall(td, caller, waitForComputer, req)
	w.awake++
	go func() {
		select {
		case w.ends <- endedWait{name, <-done}:
		case <-w.ctx.Done():
		}
	}()
}

// settle returns when each wait that is awake ended or sleeps again.
func (w *openWaits) settle() {
	w.t.Helper()
	for ; w.awake > 0; w.awake-- {
		select {
		case end := <-w.ends:
			w.answers[end.name] = end.answer
		case call := <-w.pauses:
			call.MustRelease(w.ctx)
			w.wakeAt = append(w.wakeAt, w.clock.Now().Add(call.Duration))
		case <-w.ctx.Done():
			require.FailNow(w.t, "timed out waiting for a wait to end or to sleep")
		}
	}
}

// pass moves the clock to the end of the next sleep.
func (w *openWaits) pass() {
	w.t.Helper()
	w.settle()
	require.NotEmpty(w.t, w.wakeAt, "no wait runs")
	next := slices.MinFunc(w.wakeAt, time.Time.Compare)
	passTime(w.t, w.clock, next.Sub(w.clock.Now()))
	sleeps := len(w.wakeAt)
	w.wakeAt = slices.DeleteFunc(w.wakeAt, next.Equal)
	w.awake = sleeps - len(w.wakeAt)
	w.settle()
}

// answerOf moves the clock until the wait ended.
func (w *openWaits) answerOf(name string) *testResponseWriter {
	w.t.Helper()
	for w.answers[name] == nil {
		w.pass()
	}
	return w.answers[name]
}

func TestComputerWaitComparesTheTextOfTheScreen(t *testing.T) {
	t.Parallel()
	windows := &leapmuxv1.InspectComputerResponse{Result: &leapmuxv1.InspectComputerResponse_Windows{Windows: &leapmuxv1.ComputerWindowList{Windows: []*leapmuxv1.ComputerWindow{
		{AppId: "com.example.vault", AppName: "Vault", Title: "Keys"},
		{AppId: "com.example.browser", AppName: "Browser", Title: "Release Notes", Focused: true, Pid: 7},
	}}}}
	recognized := func(truncated bool, blocks ...*leapmuxv1.ComputerTextBlock) *leapmuxv1.InspectComputerResponse {
		return &leapmuxv1.InspectComputerResponse{Result: &leapmuxv1.InspectComputerResponse_Ocr{Ocr: &leapmuxv1.ComputerRecognizedText{Blocks: blocks, Truncated: truncated}}}
	}
	// The companion gives only the lines with the text. Its comparison can find more than an exact one.
	line := &leapmuxv1.ComputerTextBlock{Text: "Bui1d succeeded"}
	app := func(text string) *leapmuxv1.WaitForComputerRequest {
		return &leapmuxv1.WaitForComputerRequest{Condition: &leapmuxv1.WaitForComputerRequest_App{App: text}}
	}
	window := func(text string) *leapmuxv1.WaitForComputerRequest {
		return &leapmuxv1.WaitForComputerRequest{Condition: &leapmuxv1.WaitForComputerRequest_Window{Window: text}}
	}
	ocr := func(text string) *leapmuxv1.WaitForComputerRequest {
		return &leapmuxv1.WaitForComputerRequest{Condition: &leapmuxv1.WaitForComputerRequest_Ocr{Ocr: text}}
	}
	for name, tc := range map[string]struct {
		request *leapmuxv1.WaitForComputerRequest
		query   string
		reply   *leapmuxv1.InspectComputerResponse
		matched bool
		// unread is true when the text can still be on the screen.
		unread bool
	}{
		"an application by its name":               {app("browser"), "windows", windows, true, false},
		"an application by its ID":                 {app("com.example.browser"), "windows", windows, true, false},
		"a title is not an application":            {app("Notes"), "windows", windows, false, false},
		"a window by its title":                    {window("release notes"), "windows", windows, true, false},
		"an application is not a title":            {window("Browser"), "windows", windows, false, false},
		"a text that the search found":             {waitForText("save", 0), "find", foundElements(false, "Save title"), true, false},
		"a text that an incomplete search found":   {waitForText("save", 0), "find", foundElements(true, "Save title"), true, false},
		"a text that the search did not find":      {waitForText("save", 0), "find", foundElements(false), false, false},
		"a text that is on the screen is not gone": {waitForNoText("Amount", 0), "find", foundElements(false, "Amount"), false, false},
		"a text that no search found is gone":      {waitForNoText("Amount", 0), "find", foundElements(false), true, false},
		"an incomplete search proves no absence":   {waitForNoText("Amount", 0), "find", foundElements(true), false, false},
		"a recognized text":                        {ocr("build succeeded"), "ocr", recognized(false, line), true, false},
		"a text in an incomplete recognition":      {ocr("build succeeded"), "ocr", recognized(true, line), true, false},
		"a text that no line holds":                {ocr("build failed"), "ocr", recognized(false), false, false},
		"an incomplete recognition without it":     {ocr("build failed"), "ocr", recognized(true), false, true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			_, td, fake, clock := setupComputerWait(t)
			fake.setInspection(tc.query, tc.reply)
			tc.request.TabId, tc.request.TimeoutMs = waitTabID, 1000
			w := runWait(t, td, clock, tc.request)
			answer := decodeComputerResponse(t, w.testResponseWriter, &leapmuxv1.WaitForComputerResponse{})
			assert.Equal(t, tc.matched, answer.GetMatched())
			assert.Equal(t, tc.unread, answer.GetTruncated())
			if tc.query == "windows" && !tc.matched {
				assert.Equal(t, "Release Notes", answer.GetFocusedWindow().GetTitle())
			}
			for _, request := range fake.inspectRequests() {
				assert.Equal(t, tc.query, computerQueryName(request))
				assert.NotZero(t, request.GetExpectedSessionGeneration())
				if tc.query != "windows" {
					assert.True(t, request.GetFind().GetPreserveRefs() || request.GetOcr().GetPreserveRefs(), "the agent still holds the refs of its last snapshot")
				}
			}
		})
	}
}

// The control can go only to the new agent, and everybody else continues.
func TestAnotherAgentEndsOnlyTheWaitOfTheOldAgentForItsControl(t *testing.T) {
	t.Parallel()
	svc, td, _, clock := setupComputerWait(t)
	seedOwnedComputerAgent(t, svc, "user-1", "agent-2", false, false)
	waits := newOpenWaits(t, clock)
	waits.start(td, "the old agent for its control", computerAgentCaller("agent-1"), waitForControl(time.Minute))
	waits.start(td, "the new agent for its control", computerAgentCaller("agent-2"), waitForControl(time.Minute))
	waits.start(td, "the user for the agent", computerDirectCaller(), waitForControl(time.Minute))
	waits.start(td, "the old agent for a text", computerAgentCaller("agent-1"), waitForText("Saved", time.Minute))
	waits.settle()
	require.Empty(t, callComputer(td, computerDirectCaller(), bindComputer, &leapmuxv1.BindComputerTabRequest{TabId: waitTabID, BoundAgentId: "agent-2"}).rejections())
	refusal := requireComputerRefusal(t, waits.answerOf("the old agent for its control"), codes.PermissionDenied, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_COMPUTER_LEASE_HELD)
	assert.Equal(t, "You are not the agent of this Computer tab any more. Somebody selected another agent for it, or none.", refusal.message)
	for range 10 {
		waits.pass()
	}
	assert.Len(t, waits.answers, 1, "each other wait continues")
	giveComputerControl(t, svc, waitTabID, agentController, "", false)
	for _, waiter := range []string{"the new agent for its control", "the user for the agent"} {
		assert.True(t, decodeComputerResponse(t, waits.answerOf(waiter), &leapmuxv1.WaitForComputerResponse{}).GetMatched(), waiter)
	}
}

func TestAWaitWhoseOnlyRecognitionDidNotEndSaysThatItReadNothing(t *testing.T) {
	t.Parallel()
	_, td, fake, clock := setupComputerWait(t)
	arrived := make(chan struct{}, 1)
	fake.interceptRequests(func(request *computeripcv1.IpcEnvelope, _ func()) bool {
		if request.GetInspect() == nil {
			return false
		}
		arrived <- struct{}{}
		return true // The recognition takes longer than the wait.
	})
	done := startComputerCall(td, computerAgentCaller("agent-1"), waitForComputer, &leapmuxv1.WaitForComputerRequest{
		TabId: waitTabID, TimeoutMs: 1000, Condition: &leapmuxv1.WaitForComputerRequest_Ocr{Ocr: "Saved"},
	})
	testutil.Receive(t, arrived, "the recognition")
	passTime(t, clock, time.Second)
	answer := decodeComputerResponse(t, testutil.Receive(t, done, "the end of the wait"), &leapmuxv1.WaitForComputerResponse{})
	assert.False(t, answer.GetMatched())
	assert.True(t, answer.GetTruncated())
}

func TestAnInterruptionIsNoIncompleteRecognition(t *testing.T) {
	t.Parallel()
	_, td, fake, clock := setupComputerWait(t)
	fake.interrupted(100)
	run := runWait(t, td, clock, &leapmuxv1.WaitForComputerRequest{TabId: waitTabID, TimeoutMs: 1000, Condition: &leapmuxv1.WaitForComputerRequest_Ocr{Ocr: "Saved"}})
	answer := decodeComputerResponse(t, run.testResponseWriter, &leapmuxv1.WaitForComputerResponse{})
	assert.False(t, answer.GetMatched())
	assert.False(t, answer.GetTruncated(), "a smaller window does not help")
}

// The companion compares each element of the window, and a snapshot holds only some of them.
func TestComputerWaitGivesTheTextToTheSearchOfTheCompanion(t *testing.T) {
	t.Parallel()
	for name, request := range map[string]*leapmuxv1.WaitForComputerRequest{"text": waitForText(" Save All ", 300*time.Millisecond), "text_gone": waitForNoText(" Save All ", 300*time.Millisecond)} {
		_, td, fake, clock := setupComputerWait(t)
		runWait(t, td, clock, request)
		require.NotEmpty(t, fake.inspectRequests(), name)
		for _, sent := range fake.inspectRequests() {
			assert.Equal(t, " Save All ", sent.GetFind().GetText(), name)
			assert.EqualValues(t, 1, sent.GetFind().GetLimit(), "%s: one match is enough", name)
		}
	}
	_, td, fake, clock := setupComputerWait(t)
	runWait(t, td, clock, &leapmuxv1.WaitForComputerRequest{TabId: waitTabID, TimeoutMs: 1000, Condition: &leapmuxv1.WaitForComputerRequest_Ocr{Ocr: " Save All "}})
	require.NotEmpty(t, fake.inspectRequests())
	for _, sent := range fake.inspectRequests() {
		assert.Equal(t, " Save All ", sent.GetOcr().GetText())
		assert.True(t, sent.GetOcr().GetPreserveRefs())
	}
}

func TestComputerWaitRefusesAConditionThatItCannotCheck(t *testing.T) {
	t.Parallel()
	_, td, fake, _ := setupComputerWait(t)
	for name, req := range map[string]*leapmuxv1.WaitForComputerRequest{
		"no condition":  {},
		"an empty text": waitForText("", 0),
		"a blank text":  waitForNoText("  ", 0),
		"an empty app":  {Condition: &leapmuxv1.WaitForComputerRequest_App{}},
	} {
		req.TabId = waitTabID
		requireComputerRefusal(t, callComputer(td, computerAgentCaller("agent-1"), waitForComputer, req), codes.InvalidArgument, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_UNSPECIFIED)
		assert.Empty(t, fake.inspectRequests(), name)
	}
}

// An unreadable answer says nothing about the screen, so the text is not gone.
func TestComputerWaitReportsAReplyThatItCannotRead(t *testing.T) {
	t.Parallel()
	for name, reply := range map[string]*leapmuxv1.InspectComputerResponse{
		"no result":      {},
		"another result": {Result: &leapmuxv1.InspectComputerResponse_Snapshot{Snapshot: &leapmuxv1.ComputerSnapshot{}}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			_, td, fake, _ := setupComputerWait(t)
			fake.setInspection("find", reply)
			w := callComputer(td, computerAgentCaller("agent-1"), waitForComputer, waitForNoText("Saved", time.Second))
			requireComputerRefusal(t, w, codes.Internal, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_COMPUTER_UNAVAILABLE)
		})
	}
}

func TestComputerWaitThatExpiresDuringAnInspectionIsNotAnError(t *testing.T) {
	t.Parallel()
	_, td, fake, clock := setupComputerWait(t)
	held, release := fake.holdReplies(func(request *computeripcv1.IpcEnvelope) bool { return request.GetInspect() != nil })
	defer release()
	done := startComputerCall(td, computerAgentCaller("agent-1"), waitForComputer, waitForText("Saved", 700*time.Millisecond))
	testutil.Receive(t, held, "the inspection to reach the companion")
	passTime(t, clock, 700*time.Millisecond)
	assert.False(t, decodeComputerResponse(t, testutil.Receive(t, done, "the wait to end"), &leapmuxv1.WaitForComputerResponse{}).GetMatched())
}

// The companion serves one request at a time, so each inspection delays the live
// picture and the input.
func TestComputerWaitChecksTheScreenLessOftenWithTime(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		request *leapmuxv1.WaitForComputerRequest
		most    int
	}{
		"the elements":        {waitForText("Saved", 10*time.Second), 15},
		"the text of the OCR": {&leapmuxv1.WaitForComputerRequest{TabId: waitTabID, TimeoutMs: 10_000, Condition: &leapmuxv1.WaitForComputerRequest_Ocr{Ocr: "Saved"}}, 11},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			_, td, fake, clock := setupComputerWait(t)
			run := runWait(t, td, clock, tc.request)
			assert.False(t, decodeComputerResponse(t, run.testResponseWriter, &leapmuxv1.WaitForComputerResponse{}).GetMatched())
			for _, pause := range run.pauses {
				assert.Positive(t, pause)
				assert.LessOrEqual(t, pause, time.Second, "the wait must still notice a change soon")
			}
			count := len(fake.inspectRequests())
			assert.LessOrEqual(t, count, tc.most)
			assert.GreaterOrEqual(t, count, 9)
		})
	}
}

func TestComputerWaitForADelay(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		delayMs uint32
		passes  time.Duration
		matched bool
	}{
		"ends after the delay":                 {300, 300 * time.Millisecond, true},
		"holds when the delay is the timeout":  {1000, time.Second, true},
		"fails when the delay is longer":       {1001, time.Second, false},
		"holds at once for a delay of nothing": {0, 0, true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			svc, td, fake, clock := setupComputerWait(t)
			run := runWait(t, td, clock, &leapmuxv1.WaitForComputerRequest{TabId: waitTabID, TimeoutMs: 1000, Condition: &leapmuxv1.WaitForComputerRequest_DelayMs{DelayMs: tc.delayMs}})
			assert.Equal(t, tc.passes, run.limit)
			response := decodeComputerResponse(t, run.testResponseWriter, &leapmuxv1.WaitForComputerResponse{})
			assert.Equal(t, tc.matched, response.GetMatched())
			assert.Equal(t, svc.Computer.SessionState(waitTabID).GetSessionGeneration(), response.GetSessionGeneration())
			assert.Empty(t, fake.inspectRequests(), "a delay reads no screen")
		})
	}
}

// loseComputerAuthority pauses the session, as the stop shortcut does, and then ends
// the pause on the host.
func loseComputerAuthority(t *testing.T, svc *Service, fake *fakeServiceCompanion, tabID string) {
	t.Helper()
	generation := svc.Computer.SessionState(tabID).GetSessionGeneration()
	for _, available := range []bool{false, true} {
		reason := leapmuxv1.ComputerBlockedReason_COMPUTER_BLOCKED_REASON_LOCAL_KILL_SWITCH
		if available {
			reason = leapmuxv1.ComputerBlockedReason_COMPUTER_BLOCKED_REASON_UNSPECIFIED
		}
		require.NoError(t, fake.write(&computeripcv1.IpcEnvelope{Body: &computeripcv1.IpcEnvelope_SessionAuthorityEvent{
			SessionAuthorityEvent: &computeripcv1.SessionAuthorityEvent{
				TabId: tabID, SessionGeneration: generation, Reason: reason, AuthorityAvailable: available,
			},
		}}))
		eventuallyTrue(t, "the pause of the session", func() bool {
			return svc.Computer.SessionState(tabID).GetStatus() == leapmuxv1.ComputerSessionStatus_COMPUTER_SESSION_STATUS_AWAITING_HANDBACK
		})
	}
}

func handBackComputer(svc *Service, tabID string) error {
	_, err := svc.Computer.SetControl(context.Background(), "user-1", &leapmuxv1.SetComputerControlRequest{
		TabId: tabID, SessionGeneration: svc.Computer.SessionState(tabID).GetSessionGeneration(), Controller: agentController, ExplicitHandback: true,
	})
	return err
}

// interrupted answers the first count actions and reads with the error of an interruption.
func (f *fakeServiceCompanion) interrupted(count int) {
	f.interceptRequests(func(request *computeripcv1.IpcEnvelope, _ func()) bool {
		if (request.GetInspect() == nil && request.GetExecuteAction() == nil) || count == 0 {
			return false
		}
		count--
		_ = f.write(&computeripcv1.IpcEnvelope{RequestId: request.GetRequestId(), Body: &computeripcv1.IpcEnvelope_ErrorResp{ErrorResp: &computeripcv1.IpcErrorResponse{
			Code: int32(codes.FailedPrecondition), Reason: leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_COMPUTER_INTERRUPTED, Message: "The display of this Mac sleeps.",
		}}})
		return true
	})
}

func TestComputerWaitContinuesDuringAnInterruption(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		interrupted int
		matched     bool
	}{
		"and matches after it":            {2, true},
		"and passes its timeout in it":    {1000, false},
		"and matches without one as ever": {0, true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			_, td, fake, clock := setupComputerWait(t)
			fake.setInspection("find", foundElements(false, "Saved"))
			fake.interrupted(tc.interrupted)
			run := runWait(t, td, clock, waitForText("Saved", 3*time.Second))
			assert.Equal(t, tc.matched, decodeComputerResponse(t, run.testResponseWriter, &leapmuxv1.WaitForComputerResponse{}).GetMatched())
		})
	}
}

func TestARequestDuringAnInterruptionTellsItsReason(t *testing.T) {
	t.Parallel()
	svc, td, fake, _ := setupComputerWait(t)
	giveComputerControl(t, svc, waitTabID, agentController, "", false)
	generation := svc.Computer.SessionState(waitTabID).GetSessionGeneration()
	require.NoError(t, fake.write(&computeripcv1.IpcEnvelope{Body: &computeripcv1.IpcEnvelope_SessionInterruptionEvent{
		SessionInterruptionEvent: &computeripcv1.SessionInterruptionEvent{TabId: waitTabID, SessionGeneration: generation, Message: "The display of this Mac sleeps."},
	}}))
	state := func() *leapmuxv1.ComputerState {
		tabID := waitTabID
		listed := decodeComputerResponse(t, callComputer(td, computerAgentCaller("agent-1"), listComputers, &leapmuxv1.ListComputerSessionsRequest{TabId: &tabID}), &leapmuxv1.ListComputerSessionsResponse{})
		require.Len(t, listed.GetSessions(), 1)
		return listed.GetSessions()[0]
	}
	eventuallyTrue(t, "the interruption", func() bool { return state().GetInterruption() != "" })
	assert.Equal(t, leapmuxv1.ComputerSessionStatus_COMPUTER_SESSION_STATUS_ACTIVE, state().GetStatus())
	assert.Equal(t, agentController, state().GetController())

	fake.interrupted(2)
	for method, request := range map[string]proto.Message{
		inspectComputer: computerQuery(waitTabID, "screenshot"),
		actOnComputer:   &leapmuxv1.ActOnComputerRequest{TabId: waitTabID, SessionGeneration: generation, Actions: []*leapmuxv1.ComputerAction{computerClick(0, 0)}},
	} {
		refusal := requireComputerRefusal(t, callComputer(td, computerAgentCaller("agent-1"), method, request), codes.FailedPrecondition, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_COMPUTER_INTERRUPTED)
		assert.Equal(t, "The display of this Mac sleeps.", refusal.message)
	}
}

// The skill tells an agent to use this wait after a handoff.
func TestWaitForAgentControlAcceptsAPausedSession(t *testing.T) {
	t.Parallel()
	t.Run("and ends at the handback", func(t *testing.T) {
		t.Parallel()
		svc, td, fake, clock := setupComputerWait(t)
		before := svc.Computer.SessionState(waitTabID).GetSessionGeneration()
		loseComputerAuthority(t, svc, fake, waitTabID)
		pauses := clock.Trap().NewTimer("wait-pause")
		defer pauses.Close()
		request := waitForControl(time.Minute)
		request.ExpectedSessionGeneration = before
		done := startComputerCall(td, computerAgentCaller("agent-1"), waitForComputer, request)
		pause := testutil.WaitForTimer(t, testutil.DeadlineContext(t), pauses)
		eventuallyTrue(t, "the handback", func() bool { return handBackComputer(svc, waitTabID) == nil })
		passTime(t, clock, pause)
		response := decodeComputerResponse(t, testutil.Receive(t, done, "the wait to end"), &leapmuxv1.WaitForComputerResponse{})
		assert.True(t, response.GetMatched())
		assert.Equal(t, svc.Computer.SessionState(waitTabID).GetSessionGeneration(), response.GetSessionGeneration())
	})
	t.Run("and does not match without a handback", func(t *testing.T) {
		t.Parallel()
		svc, td, fake, clock := setupComputerWait(t)
		loseComputerAuthority(t, svc, fake, waitTabID)
		w := runWait(t, td, clock, waitForControl(time.Second))
		assert.False(t, decodeComputerResponse(t, w.testResponseWriter, &leapmuxv1.WaitForComputerResponse{}).GetMatched())
	})
	t.Run("but a wait for a text does not", func(t *testing.T) {
		t.Parallel()
		svc, td, fake, _ := setupComputerWait(t)
		loseComputerAuthority(t, svc, fake, waitTabID)
		w := callComputer(td, computerAgentCaller("agent-1"), waitForComputer, waitForText("Saved", 0))
		requireComputerRefusal(t, w, codes.FailedPrecondition, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_COMPUTER_AWAITING_HANDBACK)
		assert.Empty(t, fake.inspectRequests())
	})
}

// The manual tells a user to start Private Entry for the sign-in that a handoff asks for.
func TestWaitForAgentControlContinuesDuringPrivateEntry(t *testing.T) {
	t.Parallel()
	for name, privateAtStart := range map[string]bool{
		"that begins during the wait":    false,
		"that began before the wait did": true,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			svc, td, fake, clock := setupComputerWait(t)
			watchComputerAs(t, svc, waitTabID, "owner")
			giveComputerControl(t, svc, waitTabID, viewerController, "owner", privateAtStart)
			waits := newOpenWaits(t, clock)
			waits.start(td, "the agent", computerAgentCaller("agent-1"), waitForControl(time.Minute))
			waits.settle()
			if !privateAtStart {
				giveComputerControl(t, svc, waitTabID, viewerController, "owner", true)
			}
			require.True(t, svc.Computer.SessionState(waitTabID).GetPrivateEntry())
			waits.pass()

			giveComputerControl(t, svc, waitTabID, viewerController, "owner", false)
			require.False(t, svc.Computer.SessionState(waitTabID).GetPrivateEntry())
			waits.pass()
			require.Empty(t, waits.answers, "the wait ended before the handback")

			giveComputerControl(t, svc, waitTabID, agentController, "", false)
			waits.pass()
			require.Contains(t, waits.answers, "the agent", "the next check finds the control")
			response := decodeComputerResponse(t, waits.answers["the agent"], &leapmuxv1.WaitForComputerResponse{})
			assert.True(t, response.GetMatched())
			assert.Equal(t, svc.Computer.SessionState(waitTabID).GetSessionGeneration(), response.GetSessionGeneration())
			assert.Empty(t, fake.inspectRequests(), "the wait reads no screen")
		})
	}
}

// A delay returns nothing that the screen shows, so no state of the screen refuses it.
func TestComputerDelayPassesWhileTheScreenIsHidden(t *testing.T) {
	t.Parallel()
	for name, hide := range map[string]func(*testing.T, *Service, *fakeServiceCompanion){
		"during a pause": func(t *testing.T, svc *Service, fake *fakeServiceCompanion) {
			loseComputerAuthority(t, svc, fake, waitTabID)
		},
		"during Private Entry": func(t *testing.T, svc *Service, _ *fakeServiceCompanion) {
			watchComputerAs(t, svc, waitTabID, "owner")
			giveComputerControl(t, svc, waitTabID, viewerController, "owner", true)
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			svc, td, fake, clock := setupComputerWait(t)
			hide(t, svc, fake)
			run := runWait(t, td, clock, &leapmuxv1.WaitForComputerRequest{TabId: waitTabID, Condition: &leapmuxv1.WaitForComputerRequest_DelayMs{DelayMs: 300}})
			assert.True(t, decodeComputerResponse(t, run.testResponseWriter, &leapmuxv1.WaitForComputerResponse{}).GetMatched())
			assert.Empty(t, fake.inspectRequests())
		})
	}
}

// An agent that waits sends no action, but it still uses its control.
func TestWaitingAgentKeepsItsControl(t *testing.T) {
	t.Parallel()
	svc, td, _, clock := setupComputerWait(t)
	giveComputerControl(t, svc, waitTabID, agentController, "", false)
	const lease = computer.DefaultAgentLeaseTTL
	for range 3 {
		w := runWait(t, td, clock, waitForText("Saved", computerWaitMaxTimeout))
		require.Empty(t, w.rejections())
	}
	assert.Equal(t, agentController, svc.Computer.SessionState(waitTabID).GetController(), "three waits take longer than the lease")

	passTime(t, clock, lease+time.Second)
	eventuallyTrue(t, "an agent that does nothing to lose its control", func() bool {
		return svc.Computer.SessionState(waitTabID).GetController() == localController
	})
}

func TestComputerWaitRefusesAMatchThatIsTooOld(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		afterMatch func(t *testing.T, svc *Service, fake *fakeServiceCompanion)
		reason     leapmuxv1.RpcErrorReason
	}{
		"the session has another generation": {func(t *testing.T, svc *Service, fake *fakeServiceCompanion) {
			loseComputerAuthority(t, svc, fake, waitTabID)
			eventuallyTrue(t, "the handback", func() bool { return handBackComputer(svc, waitTabID) == nil })
		}, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_COMPUTER_GENERATION_STALE},
		"the user is in Private Entry": {func(t *testing.T, svc *Service, _ *fakeServiceCompanion) {
			giveComputerControl(t, svc, waitTabID, viewerController, "owner", true)
		}, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_COMPUTER_HOST_PAUSED},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			svc, _, fake, _ := setupComputerWait(t)
			watchComputerAs(t, svc, waitTabID, "owner")
			call, err := svc.resolveComputerCall(t.Context(), computerAgentCaller("agent-1"), waitTabID)
			require.NoError(t, err)
			defer call.release()
			_, err = svc.waitForComputer(call, "agent-1", computerWait{tabID: waitTabID, timeout: computerWaitMaxTimeout, query: computerQuery("", "snapshot"), met: func(*leapmuxv1.InspectComputerResponse) bool {
				tc.afterMatch(t, svc, fake)
				return true
			}})
			require.Error(t, err)
			assert.Equal(t, tc.reason, computerRPCError(err).reason)
		})
	}
}

func TestComputerWaitReturnsTheSearchThatMatched(t *testing.T) {
	t.Parallel()
	_, td, fake, clock := setupComputerWait(t)
	reply := foundElements(true, "Amber")
	reply.GetFind().Elements[0].RefId = "e18"
	fake.setInspection("find", reply)
	q := &leapmuxv1.ComputerFindQuery{Text: "Amber", Role: "ListItem", Limit: 2}
	w := runWait(t, td, clock, &leapmuxv1.WaitForComputerRequest{TabId: waitTabID, TimeoutMs: 1000, Condition: &leapmuxv1.WaitForComputerRequest_Find{Find: q}})
	answer := decodeComputerResponse(t, w.testResponseWriter, &leapmuxv1.WaitForComputerResponse{})
	require.True(t, answer.GetMatched())
	assert.True(t, answer.GetTruncated())
	require.Len(t, answer.GetFind().GetElements(), 1)
	assert.Equal(t, "e18", answer.Find.Elements[0].GetRefId())
	requests := fake.inspectRequests()
	require.Len(t, requests, 1)
	assert.Equal(t, "ListItem", requests[0].GetFind().GetRole())
	assert.False(t, requests[0].GetFind().GetPreserveRefs())
	assert.True(t, requests[0].GetFind().GetWaiting())
}

func TestComputerWaitRequiresFocusOnlyOnRequest(t *testing.T) {
	t.Parallel()
	_, td, fake, clock := setupComputerWait(t)
	windows := &leapmuxv1.ComputerWindowList{Windows: []*leapmuxv1.ComputerWindow{{AppName: "Kate"}, {AppName: "Browser", Focused: true}}}
	fake.setInspection("windows", &leapmuxv1.InspectComputerResponse{Result: &leapmuxv1.InspectComputerResponse_Windows{Windows: windows}})
	req := &leapmuxv1.WaitForComputerRequest{TabId: waitTabID, TimeoutMs: 1000, Focused: true, Condition: &leapmuxv1.WaitForComputerRequest_App{App: "Kate"}}
	w := runWait(t, td, clock, req)
	answer := decodeComputerResponse(t, w.testResponseWriter, &leapmuxv1.WaitForComputerResponse{})
	assert.False(t, answer.GetMatched())
	assert.Equal(t, "Browser", answer.GetFocusedWindow().GetAppName())
}
