package browser

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"sync"

	"github.com/chromedp/cdproto/cdp"
	cdppage "github.com/chromedp/cdproto/page"
	"github.com/chromedp/cdproto/runtime"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	cdpconn "github.com/leapmux/leapmux/internal/worker/browser/cdp"
)

// isolatedWorldName names LeapMux's own world in a page. A script of the page
// cannot reach a world other than its own, so what LeapMux runs there neither
// sees nor changes the page's globals, and the page cannot call it.
const isolatedWorldName = "leapmux"

// selectBinding is the binding that LeapMux's world calls when a user opens
// a <select>. It exists in that world only.
const selectBinding = "__leapmuxSelect"

//go:embed isolated_world.js
var isolatedWorldScript string

// worldKey identifies an execution context: its id is unique only within
// its CDP session.
type worldKey struct {
	sessionID string
	contextID runtime.ExecutionContextID
}

// world is one of LeapMux's isolated worlds: one per document of a frame.
type world struct {
	modeMu   sync.Mutex
	key      worldKey
	uniqueID string
	frameID  cdp.FrameID
}

// installSteps install LeapMux's world on a page or a frame's session: the
// binding first, so it exists when the script runs, then the script for
// every new document and the documents that exist.
func installSteps() []cdpStep {
	return []cdpStep{
		{runtime.CommandAddBinding, &runtime.AddBindingParams{Name: selectBinding, ExecutionContextName: isolatedWorldName}},
		{cdppage.CommandAddScriptToEvaluateOnNewDocument, &cdppage.AddScriptToEvaluateOnNewDocumentParams{Source: isolatedWorldScript, WorldName: isolatedWorldName, RunImmediately: ptr(true)}},
	}
}

// worldAux is the auxData of an execution context.
type worldAux struct {
	FrameID cdp.FrameID `json:"frameId"`
}

// worldCreated records a LeapMux world that a session reports, and tells it
// who controls the tab.
func (p *Page) worldCreated(sessionID string, ev runtime.EventExecutionContextCreated) {
	if ev.Context == nil || ev.Context.Name != isolatedWorldName {
		return
	}
	var aux worldAux
	_ = json.Unmarshal(ev.Context.AuxData, &aux)
	w := &world{key: worldKey{sessionID, ev.Context.ID}, uniqueID: ev.Context.UniqueID, frameID: aux.FrameID}
	p.s.mu.Lock()
	p.worlds[w.key] = w
	p.s.mu.Unlock()
	go p.setWorldMode(w)
}

// worldDestroyed forgets a world whose document went away.
func (p *Page) worldDestroyed(sessionID, uniqueID string) {
	p.s.mu.Lock()
	changed := false
	for key, w := range p.worlds {
		if key.sessionID == sessionID && w.uniqueID == uniqueID {
			delete(p.worlds, key)
			changed = p.clearSelectPopupLocked(w) || changed
		}
	}
	p.s.mu.Unlock()
	if changed {
		p.s.changed()
	}
}

// worldsCleared forgets every world of a session.
func (p *Page) worldsCleared(sessionID string) {
	p.s.mu.Lock()
	changed := false
	for key, w := range p.worlds {
		if key.sessionID == sessionID {
			delete(p.worlds, key)
			changed = p.clearSelectPopupLocked(w) || changed
		}
	}
	p.s.mu.Unlock()
	if changed {
		p.s.changed()
	}
}

// setWorldMode tells one world whether the user controls the tab, which
// decides whether it intercepts a <select>.
func (p *Page) setWorldMode(w *world) {
	w.modeMu.Lock()
	defer w.modeMu.Unlock()
	p.s.mu.Lock()
	current := p.worlds[w.key] == w
	userControls := p.s.controller == leapmuxv1.BrowserController_BROWSER_CONTROLLER_USER
	p.s.mu.Unlock()
	if !current {
		return
	}
	ctx, cancel := context.WithTimeout(p.ctx, pageCallTimeout)
	defer cancel()
	expression := "globalThis.__leapmuxUserControls = " + strconv.FormatBool(userControls)
	if err := p.callOn(ctx, w.key.sessionID, runtime.CommandEvaluate, &runtime.EvaluateParams{Expression: expression, ContextID: w.key.contextID}, nil); err != nil {
		slog.Debug("browser: set the mode of LeapMux's world", "error", err)
	}
}

// setWorldModes tells every world of the session who controls the tab.
func (s *Session) setWorldModes() {
	s.mu.Lock()
	type target struct {
		p *Page
		w *world
	}
	var targets []target
	for _, p := range s.pages {
		for _, w := range p.worlds {
			targets = append(targets, target{p, w})
		}
	}
	s.mu.Unlock()
	for _, t := range targets {
		go t.p.setWorldMode(t.w)
	}
}

// isolatedContext returns the execution context of LeapMux's world in the
// main frame's current document, and creates it when the page has none yet.
func (p *Page) isolatedContext(ctx context.Context) (runtime.ExecutionContextID, error) {
	p.s.mu.Lock()
	main := p.mainFrameID
	for key, w := range p.worlds {
		if key.sessionID == p.sessionID && (w.frameID == main || main == "") {
			p.s.mu.Unlock()
			return key.contextID, nil
		}
	}
	p.s.mu.Unlock()
	if main == "" {
		var tree cdppage.GetFrameTreeResult
		if err := p.call(ctx, cdppage.CommandGetFrameTree, nil, &tree); err != nil || tree.FrameTree == nil || tree.FrameTree.Frame == nil {
			return 0, fmt.Errorf("read the page's main frame: %w", err)
		}
		main = tree.FrameTree.Frame.ID
	}
	var created cdppage.CreateIsolatedWorldResult
	if err := p.call(ctx, cdppage.CommandCreateIsolatedWorld, &cdppage.CreateIsolatedWorldParams{FrameID: main, WorldName: isolatedWorldName}, &created); err != nil {
		return 0, fmt.Errorf("create LeapMux's world in the page: %w", err)
	}
	return created.ExecutionContextID, nil
}

// isolatedEval evaluates an expression in LeapMux's world of the main frame
// and decodes its JSON value into out. A world that a navigation destroyed
// is looked up again once.
func (p *Page) isolatedEval(ctx context.Context, expression string, out any) error {
	for attempt := 0; ; attempt++ {
		contextID, err := p.isolatedContext(ctx)
		if err != nil {
			return err
		}
		var result runtime.EvaluateResult
		err = p.call(ctx, runtime.CommandEvaluate, &runtime.EvaluateParams{Expression: expression, ContextID: contextID, ReturnByValue: ptr(true), AwaitPromise: ptr(true)}, &result)
		var browserErr *cdpconn.Error
		if errors.As(err, &browserErr) && strings.Contains(browserErr.Message, "context") && attempt == 0 {
			p.forgetWorld(worldKey{p.sessionID, contextID})
			continue
		}
		if err != nil {
			return err
		}
		if result.ExceptionDetails != nil {
			return &ActionError{Message: exceptionText(result.ExceptionDetails)}
		}
		if out == nil || result.Result == nil || len(result.Result.Value) == 0 {
			return nil
		}
		return json.Unmarshal(result.Result.Value, out)
	}
}

func (p *Page) forgetWorld(key worldKey) {
	p.s.mu.Lock()
	delete(p.worlds, key)
	p.s.mu.Unlock()
}

// selectReport is what LeapMux's world reports when a user opens a <select>.
type selectReport struct {
	PopupID  string `json:"popupId"`
	Multiple bool   `json:"multiple"`
	Anchor   struct {
		X      float64 `json:"x"`
		Y      float64 `json:"y"`
		Width  float64 `json:"width"`
		Height float64 `json:"height"`
	} `json:"anchor"`
	Options []struct {
		Value    string `json:"value"`
		Label    string `json:"label"`
		Selected bool   `json:"selected"`
		Disabled bool   `json:"disabled"`
		Group    string `json:"group"`
	} `json:"options"`
}

// popup is the <select> popup that the user opened: where its element lives,
// and what the state shows.
type popup struct {
	page  *Page
	world *world
	state *leapmuxv1.BrowserSelectPopup
}

// clearSelectPopupLocked clears this page's popup when its world matches.
// A nil world clears any popup of the page.
func (p *Page) clearSelectPopupLocked(w *world) bool {
	popup := p.s.popup
	if popup == nil || popup.page != p || (w != nil && popup.world != w) {
		return false
	}
	p.s.popup = nil
	return true
}

func (p *Page) clearSelectPopupForFrameLocked(frameID cdp.FrameID) bool {
	popup := p.s.popup
	if popup == nil || popup.world == nil || popup.world.frameID != frameID {
		return false
	}
	return p.clearSelectPopupLocked(popup.world)
}

// onBindingCalled handles a call of LeapMux's binding. The binding exists only
// in LeapMux's world, so no script of the page can make this call.
func (p *Page) onBindingCalled(sessionID string, ev runtime.EventBindingCalled) {
	if ev.Name != selectBinding {
		return
	}
	var report selectReport
	if err := json.Unmarshal([]byte(ev.Payload), &report); err != nil || report.PopupID == "" {
		return
	}
	key := worldKey{sessionID, ev.ExecutionContextID}
	s := p.s
	s.mu.Lock()
	w := p.worlds[key]
	if w == nil || s.pages[s.active] != p || s.controller != leapmuxv1.BrowserController_BROWSER_CONTROLLER_USER {
		s.mu.Unlock()
		return
	}
	activeRevision := s.activeRevision
	controllerRevision := s.controllerRevision
	pageNavigation := p.navigations
	loaderID := p.frames[w.frameID]
	s.mu.Unlock()
	anchor := &leapmuxv1.BrowserRect{X: report.Anchor.X, Y: report.Anchor.Y, Width: report.Anchor.Width, Height: report.Anchor.Height}
	if sessionID != p.sessionID {
		// A <select> of an out-of-process iframe reports its box in the
		// iframe's own viewport.
		ctx, cancel := context.WithTimeout(p.ctx, pageCallTimeout)
		dx, dy := p.frameOffset(ctx, w.frameID)
		cancel()
		anchor.X += dx
		anchor.Y += dy
	}
	state := &leapmuxv1.BrowserSelectPopup{PopupId: report.PopupID, Multiple: report.Multiple, Anchor: anchor}
	for _, o := range report.Options {
		state.Options = append(state.Options, &leapmuxv1.BrowserSelectOption{Value: o.Value, Label: o.Label, Selected: o.Selected, Disabled: o.Disabled, Group: o.Group})
	}
	s.mu.Lock()
	if s.activeRevision != activeRevision || s.controllerRevision != controllerRevision || s.pages[s.active] != p ||
		p.navigations != pageNavigation || p.worlds[key] != w || p.frames[w.frameID] != loaderID {
		s.mu.Unlock()
		return
	}
	s.popup = &popup{page: p, world: w, state: state}
	s.mu.Unlock()
	s.changed()
}
