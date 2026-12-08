package browser

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/chromedp/cdproto/input"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/testutil"
)

// typed records the text that each batch inserts, in the order the fake
// received it.
type typed struct {
	mu    sync.Mutex
	texts []string
}

func recordInsertText(f *sessionFixture) *typed {
	r := &typed{}
	f.server.hook("Input.insertText", func(params json.RawMessage) (any, error) {
		var p struct {
			Text string `json:"text"`
		}
		_ = json.Unmarshal(params, &p)
		r.mu.Lock()
		r.texts = append(r.texts, p.Text)
		r.mu.Unlock()
		return nil, nil
	})
	return r
}

func (r *typed) get() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.texts...)
}

func textBatch(text string) []*leapmuxv1.BrowserInputEvent {
	return []*leapmuxv1.BrowserInputEvent{{Event: &leapmuxv1.BrowserInputEvent_InsertText{InsertText: text}}}
}

func TestApplyInputOrdersAndDeduplicatesBatches(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	got := recordInsertText(f)
	s := f.session("tab-input", "")
	f.open(s)

	require.NoError(t, s.ApplyInput(t.Context(), "viewer-a", 1, textBatch("1")))
	third := make(chan error, 1)
	go func() { third <- s.ApplyInput(t.Context(), "viewer-a", 3, textBatch("3")) }()
	eventually(t, "batch 3 to wait", func() bool {
		s.inputMu.Lock()
		defer s.inputMu.Unlock()
		return s.inputs["viewer-a"].admitted[3]
	})
	require.NoError(t, s.ApplyInput(t.Context(), "viewer-a", 2, textBatch("2")))
	require.NoError(t, <-third)
	assert.Equal(t, []string{"1", "2", "3"}, got.get())

	require.NoError(t, s.ApplyInput(t.Context(), "viewer-a", 2, textBatch("2 again")))
	assert.Equal(t, []string{"1", "2", "3"}, got.get(), "a repeated batch is skipped")

	// Another viewer keeps its own order.
	require.NoError(t, s.ApplyInput(t.Context(), "viewer-b", 1, textBatch("b1")))
	require.NoError(t, s.ApplyInput(t.Context(), "viewer-a", 4, textBatch("4")))
	require.NoError(t, s.ApplyInput(t.Context(), "viewer-b", 2, textBatch("b2")))
	assert.Equal(t, []string{"1", "2", "3", "b1", "4", "b2"}, got.get())

	var argErr *ArgumentError
	require.ErrorAs(t, s.ApplyInput(t.Context(), "", 1, nil), &argErr)
	require.ErrorAs(t, s.ApplyInput(t.Context(), "viewer-a", 0, nil), &argErr)
}

func TestApplyInputSkipsACopyThatArrivesWhileTheFirstApplies(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-input-copy", "")
	f.open(s)
	gate := make(chan struct{})
	entered := make(chan struct{}, 4)
	var applied sync.Map
	f.server.hook("Input.insertText", func(params json.RawMessage) (any, error) {
		var p struct {
			Text string `json:"text"`
		}
		_ = json.Unmarshal(params, &p)
		entered <- struct{}{}
		<-gate
		count, _ := applied.LoadOrStore(p.Text, new(int))
		*count.(*int)++
		return nil, nil
	})
	first := make(chan error, 1)
	go func() { first <- s.ApplyInput(t.Context(), "viewer", 1, textBatch("once")) }()
	<-entered
	require.NoError(t, s.ApplyInput(t.Context(), "viewer", 1, textBatch("once")), "the copy returns at once")
	close(gate)
	require.NoError(t, <-first)
	count, _ := applied.Load("once")
	assert.Equal(t, 1, *count.(*int))
	select {
	case <-entered:
		t.Fatal("the copy reached the page")
	default:
	}
}

func TestApplyInputAppliesAnEarlyBatchAfterTwoSeconds(t *testing.T) {
	t.Parallel()
	clock := testutil.NewQuartzMock(t)
	ctx := testutil.DeadlineContext(t)
	f := newSessionFixture(t, clock)
	got := recordInsertText(f)
	s := f.session("tab-input-hold", "")
	f.open(s)
	for seq := uint64(1); seq <= 3; seq++ {
		require.NoError(t, s.ApplyInput(t.Context(), "viewer", seq, textBatch(string(rune('0'+seq)))))
	}
	holds := clock.Trap().NewTimer("browser", "input-hold")
	defer holds.Close()
	fifth := make(chan error, 1)
	go func() { fifth <- s.ApplyInput(t.Context(), "viewer", 5, textBatch("5")) }()
	call := holds.MustWait(ctx)
	assert.Equal(t, inputHoldTimeout, call.Duration)
	call.MustRelease(ctx)
	clock.Advance(inputHoldTimeout - time.Millisecond).MustWait(ctx)
	assert.Equal(t, []string{"1", "2", "3"}, got.get(), "batch 5 waits for batch 4")
	clock.Advance(time.Millisecond).MustWait(ctx)
	require.NoError(t, <-fifth)
	assert.Equal(t, []string{"1", "2", "3", "5"}, got.get())
	require.NoError(t, s.ApplyInput(t.Context(), "viewer", 4, textBatch("4")))
	assert.Equal(t, []string{"1", "2", "3", "5"}, got.get(), "a batch that the hold skipped is not applied late")

	last := make(chan error, 1)
	go func() { last <- s.ApplyInput(ctx, "viewer", ^uint64(0), textBatch("last")) }()
	holds.MustWait(ctx).MustRelease(ctx)
	clock.Advance(inputHoldTimeout).MustWait(ctx)
	require.NoError(t, <-last)
	require.NoError(t, s.ApplyInput(ctx, "viewer", ^uint64(0), textBatch("duplicate")))
	assert.Equal(t, []string{"1", "2", "3", "5", "last"}, got.get())
}

func TestApplyInputNeedsTheUserInControl(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-input-agent", "agent-tab")
	f.open(s)
	err := s.ApplyInput(t.Context(), "viewer", 1, textBatch("x"))
	requireActionRefused(t, err, msgTakeControl)
	assert.Zero(t, f.server.called("Input.insertText"))
}

func TestApplyInputClearsOnlyTheDepartingPickersHighlight(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-picker-departure", "")
	f.open(s)
	page := pageOf(t, s, "p1")
	move := &leapmuxv1.BrowserInputEvent{Event: &leapmuxv1.BrowserInputEvent_Mouse{
		Mouse: &leapmuxv1.BrowserMouseInput{Action: leapmuxv1.BrowserMouseAction_BROWSER_MOUSE_ACTION_MOVE, X: 20, Y: 20},
	}}
	leave := func(activationID string) *leapmuxv1.BrowserInputEvent {
		return &leapmuxv1.BrowserInputEvent{Event: &leapmuxv1.BrowserInputEvent_PickerPointerLeave{PickerPointerLeave: activationID}}
	}
	apply := func(viewerID string, seq uint64, events ...*leapmuxv1.BrowserInputEvent) {
		t.Helper()
		require.NoError(t, s.ApplyInput(t.Context(), viewerID, seq, events))
	}

	require.NoError(t, s.SetPicker(t.Context(), true, "previous"))
	require.NoError(t, s.SetPicker(t.Context(), false, "previous"))
	require.NoError(t, s.SetPicker(t.Context(), true, "current"))
	startCalls := f.server.called("Overlay.setInspectMode")
	apply("first-viewer", 1, move, leave("previous"))
	apply("second-viewer", 1, leave("current"))
	assert.Equal(t, startCalls, f.server.called("Overlay.setInspectMode"), "stale and foreign departures leave the current highlight")

	apply("first-viewer", 2, leave("current"), leave("current"), move)
	apply("first-viewer", 2, leave("current"))
	apply("first-viewer", 3, leave("current"))
	calls := f.server.callLog("Input.dispatchMouseEvent", "Overlay.setInspectMode")[startCalls:]
	var methods []string
	for _, call := range calls {
		assert.Equal(t, page.sessionID, call.sessionID)
		methods = append(methods, call.method)
		if call.method == "Overlay.setInspectMode" {
			var params struct {
				Mode string `json:"mode"`
			}
			require.NoError(t, json.Unmarshal(call.params, &params))
			assert.Equal(t, "searchForNode", params.Mode)
		}
	}
	assert.Equal(t, []string{"Input.dispatchMouseEvent", "Overlay.setInspectMode", "Input.dispatchMouseEvent", "Overlay.setInspectMode"}, methods)
	assert.Equal(t, "current", s.State().GetPickerActivationId(), "leaving the page keeps the picker active")

	otherPage, err := s.openPage(t.Context(), AboutBlank, false)
	require.NoError(t, err)
	apply("first-viewer", 4, move)
	disableBefore := f.server.called("Overlay.disable")
	require.NoError(t, s.selectPage(otherPage.id))
	assert.Empty(t, s.State().GetPickerActivationId(), "switching pages stops the active picker")
	eventually(t, "Overlay.disable on the old page", func() bool {
		return f.server.called("Overlay.disable") > disableBefore
	})
	hidesBefore := len(f.server.callLog("Overlay.setInspectMode")[startCalls:])
	apply("first-viewer", 5, leave("current"))
	assert.Len(t, f.server.callLog("Overlay.setInspectMode")[startCalls:], hidesBefore, "a late departure after page-switch teardown is a no-op")
}

func TestApplyInputMapsEachEventKind(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-input-kinds", "")
	f.open(s)
	require.NoError(t, s.ApplyInput(t.Context(), "viewer", 1, []*leapmuxv1.BrowserInputEvent{
		{Event: &leapmuxv1.BrowserInputEvent_Mouse{Mouse: &leapmuxv1.BrowserMouseInput{Action: leapmuxv1.BrowserMouseAction_BROWSER_MOUSE_ACTION_MOVE, X: 4, Y: 5}}},
		{Event: &leapmuxv1.BrowserInputEvent_Mouse{Mouse: &leapmuxv1.BrowserMouseInput{Action: leapmuxv1.BrowserMouseAction_BROWSER_MOUSE_ACTION_DOWN, X: 5, Y: 6, Button: leapmuxv1.BrowserMouseButton_BROWSER_MOUSE_BUTTON_LEFT, Buttons: 1, ClickCount: 1}}},
		{Event: &leapmuxv1.BrowserInputEvent_Mouse{Mouse: &leapmuxv1.BrowserMouseInput{Action: leapmuxv1.BrowserMouseAction_BROWSER_MOUSE_ACTION_UP, X: 7, Y: 8, Button: leapmuxv1.BrowserMouseButton_BROWSER_MOUSE_BUTTON_RIGHT, ClickCount: 1, Modifiers: modifierCtrl}}},
		// An event that the Worker cannot map is dropped, and the rest of the
		// batch still applies.
		{Event: &leapmuxv1.BrowserInputEvent_Mouse{Mouse: &leapmuxv1.BrowserMouseInput{X: 1, Y: 1}}},
		{Event: &leapmuxv1.BrowserInputEvent_Key{Key: &leapmuxv1.BrowserKeyInput{Key: "a", Code: "KeyA"}}},
		{},
		{Event: &leapmuxv1.BrowserInputEvent_Wheel{Wheel: &leapmuxv1.BrowserWheelInput{X: 5, Y: 6, DeltaY: 120, Modifiers: modifierShift}}},
		{Event: &leapmuxv1.BrowserInputEvent_Key{Key: &leapmuxv1.BrowserKeyInput{Action: leapmuxv1.BrowserKeyAction_BROWSER_KEY_ACTION_DOWN, Key: "a", Code: "KeyA"}}},
		{Event: &leapmuxv1.BrowserInputEvent_Composition{Composition: &leapmuxv1.BrowserCompositionInput{Text: "한", SelectionStart: 1, SelectionEnd: 1}}},
		{Event: &leapmuxv1.BrowserInputEvent_InsertText{InsertText: "한글"}},
	}))
	var got []string
	for _, c := range f.server.callLog("Input.dispatchMouseEvent", "Input.dispatchKeyEvent", "Input.imeSetComposition", "Input.insertText") {
		got = append(got, c.method+" "+string(c.params))
	}
	want := []string{
		`Input.dispatchMouseEvent {"type":"mouseMoved","x":4,"y":5,"button":"none"}`,
		`Input.dispatchMouseEvent {"type":"mousePressed","x":5,"y":6,"button":"left","buttons":1,"clickCount":1}`,
		`Input.dispatchMouseEvent {"type":"mouseReleased","x":7,"y":8,"modifiers":2,"button":"right","clickCount":1}`,
		`Input.dispatchMouseEvent {"type":"mouseWheel","x":5,"y":6,"deltaX":0,"deltaY":120,"modifiers":8}`,
		`Input.dispatchKeyEvent {"type":"keyDown","text":"a","unmodifiedText":"a","code":"KeyA","key":"a","windowsVirtualKeyCode":65}`,
		`Input.imeSetComposition {"text":"한","selectionStart":1,"selectionEnd":1}`,
		`Input.insertText {"text":"한글"}`,
	}
	require.Len(t, got, len(want), "%v", got)
	for i := range want {
		method, params, _ := strings.Cut(want[i], " ")
		gotMethod, gotParams, _ := strings.Cut(got[i], " ")
		assert.Equal(t, method, gotMethod, "event %d", i)
		assert.JSONEq(t, params, gotParams, "event %d", i)
	}
}

// A batch that arrives early waits for the ones before it. When the hold of
// a later batch passes over a missing one, a batch that waits for that
// missing one is skipped, and it is not applied when it arrives again.
func TestApplyInputSkipsOnlyTheMissingBatch(t *testing.T) {
	t.Parallel()
	clock := testutil.NewQuartzMock(t)
	ctx := testutil.DeadlineContext(t)
	f := newSessionFixture(t, clock)
	got := recordInsertText(f)
	s := f.session("tab-input-passed", "")
	f.open(s)
	require.NoError(t, s.ApplyInput(t.Context(), "viewer", 1, textBatch("1")))
	holds := clock.Trap().NewTimer("browser", "input-hold")
	defer holds.Close()

	fourth := make(chan error, 1)
	go func() { fourth <- s.ApplyInput(t.Context(), "viewer", 4, textBatch("4")) }()
	holds.MustWait(ctx).MustRelease(ctx)
	clock.Advance(time.Second).MustWait(ctx)
	third := make(chan error, 1)
	go func() { third <- s.ApplyInput(t.Context(), "viewer", 3, textBatch("3")) }()
	holds.MustWait(ctx).MustRelease(ctx)
	// Batch 4's hold ends first. Sequence 2 is missing, but sequence 3
	// must still apply before sequence 4.
	clock.Advance(time.Second).MustWait(ctx)
	require.NoError(t, <-fourth)
	require.NoError(t, <-third)
	assert.Equal(t, []string{"1", "3", "4"}, got.get())

	for _, seq := range []uint64{2, 3} {
		require.NoError(t, s.ApplyInput(t.Context(), "viewer", seq, textBatch("late")))
	}
	require.NoError(t, s.ApplyInput(t.Context(), "viewer", 5, textBatch("5")))
	assert.Equal(t, []string{"1", "3", "4", "5"}, got.get(), "a missing or duplicate batch is not applied late")
}

func TestApplyInputKeepsItsCurrentBatchAcrossALaterHoldTimeout(t *testing.T) {
	t.Parallel()
	clock := testutil.NewQuartzMock(t)
	ctx := testutil.DeadlineContext(t)
	f := newSessionFixture(t, clock)
	s := f.session("tab-input-dispatch", "")
	f.open(s)
	entered, proceed := make(chan struct{}), make(chan struct{})
	release := sync.OnceFunc(func() { close(proceed) })
	defer release()
	f.server.hook("Input.insertText", func(params json.RawMessage) (any, error) {
		if string(params) == `{"text":"1"}` {
			close(entered)
			<-proceed
		}
		return nil, nil
	})
	first := make(chan error, 1)
	go func() { first <- s.ApplyInput(ctx, "viewer", 1, textBatch("1")) }()
	<-entered
	holds := clock.Trap().NewTimer("browser", "input-hold")
	defer holds.Close()
	fourth := make(chan error, 1)
	go func() { fourth <- s.ApplyInput(ctx, "viewer", 4, textBatch("4")) }()
	holds.MustWait(ctx).MustRelease(ctx)
	clock.Advance(time.Second).MustWait(ctx)
	third := make(chan error, 1)
	go func() { third <- s.ApplyInput(ctx, "viewer", 3, textBatch("3")) }()
	holds.MustWait(ctx).MustRelease(ctx)
	clock.Advance(time.Second).MustWait(ctx)
	release()
	require.NoError(t, <-first)
	require.NoError(t, <-third)
	require.NoError(t, <-fourth)
	var sent []string
	for _, call := range f.server.callLog("Input.insertText") {
		sent = append(sent, string(call.params))
	}
	assert.Equal(t, []string{`{"text":"1"}`, `{"text":"3"}`, `{"text":"4"}`}, sent)
}

// A batch whose context ends while it waits for an earlier one fails with the
// context's error and leaves no trace: the same seq applies when it arrives
// again in its turn.
func TestApplyInputForgetsABatchWhoseContextEndedWhileItWaited(t *testing.T) {
	t.Parallel()
	clock := testutil.NewQuartzMock(t)
	ctx := testutil.DeadlineContext(t)
	f := newSessionFixture(t, clock)
	got := recordInsertText(f)
	s := f.session("tab-input-cancel", "")
	f.open(s)
	require.NoError(t, s.ApplyInput(t.Context(), "viewer", 1, textBatch("1")))
	holds := clock.Trap().NewTimer("browser", "input-hold")
	defer holds.Close()

	waitCtx, cancel := context.WithCancel(t.Context())
	third := make(chan error, 1)
	go func() { third <- s.ApplyInput(waitCtx, "viewer", 3, textBatch("3")) }()
	holds.MustWait(ctx).MustRelease(ctx)
	cancel()
	require.ErrorIs(t, <-third, context.Canceled)
	assert.Equal(t, []string{"1"}, got.get())

	require.NoError(t, s.ApplyInput(t.Context(), "viewer", 2, textBatch("2")))
	require.NoError(t, s.ApplyInput(t.Context(), "viewer", 3, textBatch("3 again")))
	assert.Equal(t, []string{"1", "2", "3 again"}, got.get(), "the seq of the ended batch applies when it comes again")
}

// The order of a viewer that sent nothing for more than 10 minutes is
// forgotten when another viewer sends a batch: its seqs start again from 1.
// A viewer idle for exactly 10 minutes keeps its order.
func TestApplyInputForgetsAViewerIdleForMoreThanTenMinutes(t *testing.T) {
	t.Parallel()
	clock := testutil.NewQuartzMock(t)
	ctx := testutil.DeadlineContext(t)
	// The browser's own idle stop waits longer than the two idle windows
	// below, so the clock moves past neither.
	f := newSessionFixture(t, clock, func(cfg *ManagerConfig) { cfg.IdleTimeout = time.Hour })
	got := recordInsertText(f)
	s := f.session("tab-input-idle", "")
	f.open(s)
	apply := func(viewer string, seq uint64) {
		t.Helper()
		require.NoError(t, s.ApplyInput(t.Context(), viewer, seq, textBatch(fmt.Sprintf("%s%d", viewer, seq))))
	}
	apply("a", 1)
	apply("a", 2)

	clock.Advance(inputViewerIdle).MustWait(ctx)
	apply("b", 1)
	apply("a", 1)
	assert.Equal(t, []string{"a1", "a2", "b1"}, got.get(), "a viewer idle for exactly 10 minutes keeps its order")

	clock.Advance(inputViewerIdle + time.Millisecond).MustWait(ctx)
	apply("b", 2)
	s.inputMu.Lock()
	_, known := s.inputs["a"]
	s.inputMu.Unlock()
	assert.False(t, known, "the idle viewer's order is forgotten")
	apply("a", 1)
	assert.Equal(t, []string{"a1", "a2", "b1", "b2", "a1"}, got.get(), "the forgotten viewer starts again from 1")
}

// A batch whose event opens a JavaScript dialog stops there without an error:
// the pane draws the dialog from the state, and the rest of the batch does
// not reach a page that answers nothing until the dialog closes.
func TestApplyInputStopsABatchAtTheDialogThatItOpened(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-input-dialog", "")
	f.open(s)
	p1 := pageOf(t, s, "p1")
	gate := make(chan struct{})
	t.Cleanup(func() { close(gate) })
	f.server.hook("Input.dispatchMouseEvent", func(json.RawMessage) (any, error) {
		f.server.emit(p1.sessionID, "Page.javascriptDialogOpening", map[string]any{"url": "about:blank", "message": "Sure?", "type": "confirm", "hasBrowserHandler": false, "defaultPrompt": ""})
		// The page answers nothing while its dialog is open.
		<-gate
		return nil, nil
	})
	err := s.ApplyInput(t.Context(), "viewer", 1, []*leapmuxv1.BrowserInputEvent{
		{Event: &leapmuxv1.BrowserInputEvent_Mouse{Mouse: &leapmuxv1.BrowserMouseInput{Action: leapmuxv1.BrowserMouseAction_BROWSER_MOUSE_ACTION_DOWN, X: 5, Y: 6, Button: leapmuxv1.BrowserMouseButton_BROWSER_MOUSE_BUTTON_LEFT, Buttons: 1, ClickCount: 1}}},
		{Event: &leapmuxv1.BrowserInputEvent_InsertText{InsertText: "after"}},
	})
	require.NoError(t, err)
	assert.Zero(t, f.server.called("Input.insertText"), "the rest of the batch is dropped")
	require.NotNil(t, p1.Dialog())
	assert.Equal(t, "Sure?", p1.Dialog().GetMessage())
	s.inputMu.Lock()
	next := s.inputs["viewer"].next
	s.inputMu.Unlock()
	assert.Equal(t, uint64(2), next, "the batch counts as applied, so the next one takes its turn")
}

func TestKeyInputEvent(t *testing.T) {
	t.Parallel()
	down := func(key, code string, modifiers int32) *leapmuxv1.BrowserKeyInput {
		return &leapmuxv1.BrowserKeyInput{Action: leapmuxv1.BrowserKeyAction_BROWSER_KEY_ACTION_DOWN, Key: key, Code: code, Modifiers: modifiers}
	}
	a := keyInputEvent(down("a", "KeyA", 0), "linux")
	assert.Equal(t, input.DispatchKeyEventTypeKeyDown, a.Type)
	assert.Equal(t, "a", a.Text)
	assert.Equal(t, int64(65), a.WindowsVirtualKeyCode)

	ctrlA := keyInputEvent(down("a", "KeyA", modifierCtrl), "linux")
	assert.Equal(t, input.DispatchKeyEventTypeRawKeyDown, ctrlA.Type, "a shortcut types nothing")
	assert.Empty(t, ctrlA.Text)

	accent := keyInputEvent(down("é", "KeyE", 0), "linux")
	assert.Equal(t, "é", accent.Text, "a printable key outside the US table types itself")
	assert.Equal(t, int64(69), accent.WindowsVirtualKeyCode, "its code gives the virtual key")

	enter := keyInputEvent(down("Enter", "Enter", 0), "linux")
	assert.Equal(t, "\r", enter.Text)
	arrow := keyInputEvent(down("ArrowLeft", "ArrowLeft", 0), "linux")
	assert.Equal(t, input.DispatchKeyEventTypeRawKeyDown, arrow.Type)

	up := keyInputEvent(&leapmuxv1.BrowserKeyInput{Action: leapmuxv1.BrowserKeyAction_BROWSER_KEY_ACTION_UP, Key: "a", Code: "KeyA", Repeat: true}, "linux")
	assert.Equal(t, input.DispatchKeyEventTypeKeyUp, up.Type)
	assert.Empty(t, up.Text)

	selectAll := keyInputEvent(down("a", "KeyA", modifierMeta), "darwin")
	assert.Equal(t, []string{"selectAll"}, selectAll.Commands)
	assert.Nil(t, keyInputEvent(&leapmuxv1.BrowserKeyInput{Key: "a"}, "linux"), "an event with no action is dropped")
}

func TestKeyInputEventEdgeCases(t *testing.T) {
	t.Parallel()
	down := func(key, code string, modifiers int32) *leapmuxv1.BrowserKeyInput {
		return &leapmuxv1.BrowserKeyInput{Action: leapmuxv1.BrowserKeyAction_BROWSER_KEY_ACTION_DOWN, Key: key, Code: code, Modifiers: modifiers}
	}

	repeat := down("ArrowDown", "ArrowDown", 0)
	repeat.Repeat = true
	repeat.Location = 3
	held := keyInputEvent(repeat, "linux")
	require.NotNil(t, held.AutoRepeat)
	assert.True(t, *held.AutoRepeat, "a held key repeats")
	assert.Equal(t, int64(3), held.Location)
	assert.Nil(t, keyInputEvent(down("a", "KeyA", 0), "linux").AutoRepeat, "a first press is no repeat")

	option := keyInputEvent(down("å", "KeyA", modifierAlt), "linux")
	assert.Equal(t, input.DispatchKeyEventTypeKeyDown, option.Type, "Alt alone still types, as Option does on macOS")
	assert.Equal(t, "å", option.Text)
	assert.Equal(t, "å", option.UnmodifiedText)
	assert.Equal(t, int64(65), option.WindowsVirtualKeyCode)

	meta := keyInputEvent(down("x", "KeyX", modifierMeta), "linux")
	assert.Equal(t, input.DispatchKeyEventTypeRawKeyDown, meta.Type, "Meta makes a shortcut, which types nothing")
	assert.Empty(t, meta.Text)
	assert.Nil(t, meta.Commands, "only macOS needs editing commands")

	unknown := keyInputEvent(down("Unidentified", "", 0), "linux")
	assert.Equal(t, input.DispatchKeyEventTypeRawKeyDown, unknown.Type, "a key name of several characters types nothing")
	assert.Zero(t, unknown.WindowsVirtualKeyCode, "a key with no known name or code has no virtual key")

	bell := keyInputEvent(down("\a", "", 0), "linux")
	assert.Equal(t, input.DispatchKeyEventTypeRawKeyDown, bell.Type, "a control character types nothing")
	assert.Empty(t, bell.Text)

	mac := keyInputEvent(down("q", "KeyQ", 0), "darwin")
	assert.Nil(t, mac.Commands, "a key with no macOS editing command gets none")
	backspace := keyInputEvent(down("Backspace", "Backspace", modifierAlt), "darwin")
	assert.Equal(t, []string{"deleteWordBackward"}, backspace.Commands)

	assert.Nil(t, keyInputEvent(&leapmuxv1.BrowserKeyInput{Action: leapmuxv1.BrowserKeyAction(99), Key: "a"}, "linux"), "an action that the Worker does not know is dropped")
}
