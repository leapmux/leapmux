package browser

import (
	"context"
	"errors"
	goruntime "runtime"
	"slices"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/chromedp/cdproto/input"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
)

const (
	// inputHoldTimeout is how long a batch that arrives before an earlier one
	// waits for it; then the earlier one is skipped.
	inputHoldTimeout = 2 * time.Second
	// inputViewerIdle forgets the order of a viewer that sent nothing for this
	// long: each stream picks a new viewer id.
	inputViewerIdle = 10 * time.Minute
)

// inputState holds per-viewer input batch sequencing. inputMu guards inputs.
type inputState struct {
	inputMu sync.Mutex
	inputs  map[string]*viewerInput
}

// viewerInput is the order of one viewer's batches.
type viewerInput struct {
	// next is the lowest seq that has not been applied.
	next uint64
	// admitted holds the seqs from next up that arrived: waiting or applying.
	admitted map[uint64]bool
	// expiredThrough lets the viewer skip missing positions before this seq.
	expiredThrough uint64
	finished       bool
	// advanced is closed, and replaced, each time next moves.
	advanced chan struct{}
	lastUsed time.Time
}

func (v *viewerInput) advance(to uint64) {
	v.next = to
	close(v.advanced)
	v.advanced = make(chan struct{})
}

func (v *viewerInput) skipMissing() {
	if v.next >= v.expiredThrough || v.admitted[v.next] {
		return
	}
	next := v.expiredThrough
	for seq := range v.admitted {
		next = min(next, seq)
	}
	v.advance(next)
}

// codeKeyCodes maps a physical key (KeyboardEvent.code) to its virtual key
// code, for a key that the US table lacks under its key value.
var codeKeyCodes = func() map[string]int64 {
	codes := map[string]int64{}
	for _, def := range usKeys {
		codes[def.code] = def.keyCode
	}
	return codes
}()

// ApplyInput applies one batch of a viewer's input to the active page. It
// applies each (viewer, seq) once, in seq order: a seq is admitted before
// its batch applies, so a retried copy that arrives meanwhile is skipped, and
// a batch that arrives early waits up to 2 s for the ones before it. Only the
// user sends input, and only while the user controls the tab.
func (s *Session) ApplyInput(ctx context.Context, viewerID string, seq uint64, events []*leapmuxv1.BrowserInputEvent) error {
	if viewerID == "" || seq == 0 {
		return &ArgumentError{Message: "an input batch needs a viewer id and a seq from 1"}
	}
	vi, admitted := s.admitInput(viewerID, seq)
	if !admitted {
		return nil
	}
	if err := s.waitForTurn(ctx, vi, seq); err != nil {
		return err
	}
	defer func() {
		s.inputMu.Lock()
		delete(vi.admitted, seq)
		if seq == ^uint64(0) {
			vi.finished = true
		} else {
			vi.advance(seq + 1)
			vi.skipMissing()
		}
		s.inputMu.Unlock()
	}()
	return s.dispatchInput(ctx, viewerID, events)
}

// admitInput records a seq of a viewer, and reports false for one that was
// applied or admitted already.
func (s *Session) admitInput(viewerID string, seq uint64) (*viewerInput, bool) {
	now := s.m.clock.Now()
	s.inputMu.Lock()
	defer s.inputMu.Unlock()
	if s.inputs == nil {
		s.inputs = map[string]*viewerInput{}
	}
	for id, other := range s.inputs {
		if id != viewerID && now.Sub(other.lastUsed) > inputViewerIdle && len(other.admitted) == 0 {
			delete(s.inputs, id)
		}
	}
	vi := s.inputs[viewerID]
	if vi == nil {
		vi = &viewerInput{next: 1, admitted: map[uint64]bool{}, advanced: make(chan struct{})}
		s.inputs[viewerID] = vi
	}
	vi.lastUsed = now
	if vi.finished || seq < vi.next || vi.admitted[seq] {
		return vi, false
	}
	vi.admitted[seq] = true
	return vi, true
}

// waitForTurn waits for the earlier admitted batches to apply. Once the
// hold expires, missing positions before seq no longer delay a batch.
func (s *Session) waitForTurn(ctx context.Context, vi *viewerInput, seq uint64) error {
	var hold <-chan time.Time
	timerStarted := false
	for {
		s.inputMu.Lock()
		if err := ctx.Err(); err != nil {
			delete(vi.admitted, seq)
			vi.skipMissing()
			s.inputMu.Unlock()
			return err
		}
		if vi.next == seq {
			s.inputMu.Unlock()
			return nil
		}
		advanced := vi.advanced
		s.inputMu.Unlock()

		if !timerStarted {
			timer := s.m.clock.NewTimer(inputHoldTimeout, "browser", "input-hold")
			defer timer.Stop()
			hold = timer.C
			timerStarted = true
		}
		select {
		case <-advanced:
		case <-hold:
			hold = nil
			s.inputMu.Lock()
			vi.expiredThrough = max(vi.expiredThrough, seq)
			vi.skipMissing()
			s.inputMu.Unlock()
		case <-ctx.Done():
		}
	}
}

// dispatchInput sends a batch's events to the active page under the action
// lock, so no agent action runs between them.
func (s *Session) dispatchInput(ctx context.Context, viewerID string, events []*leapmuxv1.BrowserInputEvent) error {
	if err := s.actionMu.Lock(ctx); err != nil {
		return err
	}
	defer s.actionMu.Unlock()
	if s.Controller() != leapmuxv1.BrowserController_BROWSER_CONTROLLER_USER {
		return &RefusedError{Message: msgTakeControl}
	}
	if err := s.EnsureOpen(ctx); err != nil {
		return err
	}
	p, err := s.pageForInput()
	if err != nil {
		return err
	}
	// Only batches that use page coordinates wait for a capture. The wait can last for
	// all captures of a full-page screenshot, so it ends with ctx.
	usesCoordinates := slices.ContainsFunc(events, func(event *leapmuxv1.BrowserInputEvent) bool {
		return event.GetMouse() != nil || event.GetWheel() != nil
	})
	if usesCoordinates {
		unlock, err := p.lockLayout(ctx)
		if errors.Is(err, errDialogOpen) {
			return nil
		}
		if err != nil {
			return err
		}
		defer unlock()
		// The user can lose the control during the wait, and the page can close. The
		// coordinates belong to that page, so no other page gets them.
		if current, err := s.pageForInput(); err != nil || current != p {
			return err
		}
	}
	for _, event := range events {
		err := p.dispatchInputEvent(ctx, viewerID, event)
		if errors.Is(err, errDialogOpen) {
			// The input opened a dialog; the pane draws it from the state.
			return nil
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// pageForInput is the active page, which takes the input of a viewer while the user
// controls the tab.
func (s *Session) pageForInput() (*Page, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.controller != leapmuxv1.BrowserController_BROWSER_CONTROLLER_USER {
		return nil, &RefusedError{Message: msgTakeControl}
	}
	p := s.readyPageLocked(s.active)
	if p == nil {
		return nil, &NotFoundError{Message: msgNoPage}
	}
	return p, nil
}

func (p *Page) dispatchInputEvent(ctx context.Context, viewerID string, event *leapmuxv1.BrowserInputEvent) error {
	switch e := event.GetEvent().(type) {
	case *leapmuxv1.BrowserInputEvent_Mouse:
		return p.dispatchMouseInput(ctx, viewerID, e.Mouse)
	case *leapmuxv1.BrowserInputEvent_PickerPointerLeave:
		p.s.pickerPointerLeave(ctx, viewerID, e.PickerPointerLeave)
		return nil
	case *leapmuxv1.BrowserInputEvent_Wheel:
		w := e.Wheel
		return p.call(ctx, input.CommandDispatchMouseEvent, &wheelEventParams{
			Type: input.DispatchMouseEventTypeMouseWheel, X: w.GetX(), Y: w.GetY(), DeltaX: w.GetDeltaX(), DeltaY: w.GetDeltaY(), Modifiers: int64(w.GetModifiers()),
		}, nil)
	case *leapmuxv1.BrowserInputEvent_Key:
		key := keyInputEvent(e.Key, goruntime.GOOS)
		if key == nil {
			return nil
		}
		return p.call(ctx, input.CommandDispatchKeyEvent, key, nil)
	case *leapmuxv1.BrowserInputEvent_Composition:
		c := e.Composition
		return p.call(ctx, input.CommandImeSetComposition, &input.ImeSetCompositionParams{Text: c.GetText(), SelectionStart: int64(c.GetSelectionStart()), SelectionEnd: int64(c.GetSelectionEnd())}, nil)
	case *leapmuxv1.BrowserInputEvent_InsertText:
		return p.call(ctx, input.CommandInsertText, &input.InsertTextParams{Text: e.InsertText}, nil)
	default:
		return nil
	}
}

func (p *Page) dispatchMouseInput(ctx context.Context, viewerID string, m *leapmuxv1.BrowserMouseInput) error {
	var kind input.DispatchMouseEventType
	button := input.MouseButtonNone
	switch m.GetAction() {
	case leapmuxv1.BrowserMouseAction_BROWSER_MOUSE_ACTION_MOVE:
		kind = input.DispatchMouseEventTypeMouseMoved
		p.pickerPointer(ctx, viewerID, point{m.GetX(), m.GetY()})
	case leapmuxv1.BrowserMouseAction_BROWSER_MOUSE_ACTION_DOWN:
		kind = input.DispatchMouseEventTypeMousePressed
		button, _ = mouseButton(m.GetButton())
	case leapmuxv1.BrowserMouseAction_BROWSER_MOUSE_ACTION_UP:
		kind = input.DispatchMouseEventTypeMouseReleased
		button, _ = mouseButton(m.GetButton())
	default:
		return nil
	}
	return p.call(ctx, input.CommandDispatchMouseEvent, &input.DispatchMouseEventParams{
		Type: kind, X: m.GetX(), Y: m.GetY(), Button: button, Buttons: int64(m.GetButtons()), ClickCount: int64(m.GetClickCount()), Modifiers: int64(m.GetModifiers()),
	}, nil)
}

// keyInputEvent turns a viewer's key event into CDP's: a keyDown with text
// for a printable key with no Control or Meta held, a rawKeyDown otherwise,
// or a keyUp, with the virtual key code of keys.go.
func keyInputEvent(k *leapmuxv1.BrowserKeyInput, goos string) *input.DispatchKeyEventParams {
	var kind input.DispatchKeyEventType
	switch k.GetAction() {
	case leapmuxv1.BrowserKeyAction_BROWSER_KEY_ACTION_DOWN:
		kind = input.DispatchKeyEventTypeKeyDown
	case leapmuxv1.BrowserKeyAction_BROWSER_KEY_ACTION_UP:
		kind = input.DispatchKeyEventTypeKeyUp
	default:
		return nil
	}
	modifiers := int64(k.GetModifiers())
	event := &input.DispatchKeyEventParams{
		Type:      kind,
		Modifiers: modifiers,
		Key:       k.GetKey(),
		Code:      k.GetCode(),
		Location:  int64(k.GetLocation()),
	}
	if k.GetRepeat() {
		event.AutoRepeat = new(true)
	}
	def, known := usKeys[k.GetKey()]
	switch {
	case known:
		event.WindowsVirtualKeyCode = def.keyCode
	default:
		event.WindowsVirtualKeyCode = codeKeyCodes[k.GetCode()]
	}
	if kind != input.DispatchKeyEventTypeKeyDown {
		return event
	}
	text := def.text
	if !known && utf8.RuneCountInString(k.GetKey()) == 1 {
		if r, _ := utf8.DecodeRuneInString(k.GetKey()); unicode.IsPrint(r) {
			text = k.GetKey()
		}
	}
	if text == "" || modifiers&(modifierCtrl|modifierMeta) != 0 {
		event.Type = input.DispatchKeyEventTypeRawKeyDown
	} else {
		event.Text = text
		event.UnmodifiedText = text
	}
	if goos == "darwin" {
		event.Commands = macEditingCommands[commandKey(modifiers, k.GetCode())]
	}
	return event
}
