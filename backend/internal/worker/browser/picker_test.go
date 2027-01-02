package browser

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/chromedp/cdproto/cdp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/tabcreation"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/util/userid"
)

// hookPickAnswers makes the fake answer the calls of a pick, as Chromium
// does for a button.
func hookPickAnswers(f *sessionFixture) {
	f.server.hook("DOM.resolveNode", func(json.RawMessage) (any, error) {
		return map[string]any{"object": map[string]any{"type": "object", "subtype": "node", "objectId": "node-1"}}, nil
	})
	f.server.hook("Accessibility.getPartialAXTree", func(json.RawMessage) (any, error) {
		return map[string]any{"nodes": []any{map[string]any{"nodeId": "1", "ignored": false, "backendDOMNodeId": 42,
			"role": map[string]any{"type": "role", "value": "button"}, "name": map[string]any{"type": "computedString", "value": "Save"}}}}, nil
	})
	f.server.hook("Runtime.callFunctionOn", func(json.RawMessage) (any, error) {
		return map[string]any{"result": map[string]any{"type": "object", "value": map[string]any{
			"tag": "button", "text": "Save", "testAttr": "data-testid", "testId": "save", "cssPath": "button", "path": "main > button",
			"html": `<button data-testid="save">Save</button>`, "styles": [][]string{{"display", "inline-block"}},
		}}}, nil
	})
	f.server.hook("DOM.getBoxModel", func(json.RawMessage) (any, error) {
		quad := []float64{10, 20, 110, 20, 110, 50, 10, 50}
		return map[string]any{"model": map[string]any{"content": quad, "padding": quad, "border": quad, "margin": quad, "width": 100, "height": 30}}, nil
	})
	f.server.hook("Page.getLayoutMetrics", func(json.RawMessage) (any, error) {
		viewport := map[string]any{"offsetX": 0, "offsetY": 0, "pageX": 0, "pageY": 0, "clientWidth": 1280, "clientHeight": 800, "scale": 1}
		return map[string]any{"cssVisualViewport": viewport, "cssLayoutViewport": map[string]any{"pageX": 0, "pageY": 0, "clientWidth": 1280, "clientHeight": 800}, "cssContentSize": map[string]any{"x": 0, "y": 0, "width": 1280, "height": 800}}, nil
	})
}

// inspectModes records the inspect modes that the picker set.
type inspectModes struct {
	mu    sync.Mutex
	modes []string
}

func recordInspectModes(f *sessionFixture) *inspectModes {
	r := &inspectModes{}
	f.server.hook("Overlay.setInspectMode", func(params json.RawMessage) (any, error) {
		var p struct {
			Mode string `json:"mode"`
		}
		_ = json.Unmarshal(params, &p)
		r.mu.Lock()
		r.modes = append(r.modes, p.Mode)
		r.mu.Unlock()
		return nil, nil
	})
	f.server.hook("Overlay.disable", func(json.RawMessage) (any, error) {
		r.mu.Lock()
		r.modes = append(r.modes, "disabled")
		r.mu.Unlock()
		return nil, nil
	})
	return r
}

func (r *inspectModes) last() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.modes) == 0 {
		return ""
	}
	return r.modes[len(r.modes)-1]
}

func emitInspect(f *sessionFixture, p *Page) {
	f.server.emit(p.sessionID, "Overlay.inspectNodeRequested", map[string]any{"backendNodeId": 42})
}

func waitPick(t *testing.T, picks <-chan *leapmuxv1.BrowserPick) *leapmuxv1.BrowserPick {
	t.Helper()
	return testutil.Receive(t, picks, "a pick")
}

func TestPickerTakesControlAndGivesItBackAfterThePick(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	hookPickAnswers(f)
	modes := recordInspectModes(f)
	s := f.session("tab-pick", "agent-tab")
	f.open(s)
	picks, unsubscribe := s.SubscribePicks()
	defer unsubscribe()

	require.NoError(t, s.SetPicker(t.Context(), true, "activation-1"))
	assert.Equal(t, leapmuxv1.BrowserController_BROWSER_CONTROLLER_USER, s.Controller(), "the picker takes control from the agents")
	assert.True(t, s.PickerActive())
	assert.Equal(t, "activation-1", s.State().GetPickerActivationId())
	assert.Equal(t, "searchForNode", modes.last())

	emitInspect(f, pageOf(t, s, "p1"))
	pick := waitPick(t, picks)
	assert.Equal(t, "e1", pick.GetRef())
	assert.Equal(t, "button", pick.GetRole())
	assert.Equal(t, "Save", pick.GetName())
	assert.Equal(t, `css=[data-testid="save"]`, pick.GetLocator())
	assert.Contains(t, pick.GetBlock(), "```leapmux-browser-pick\n")
	assert.Contains(t, pick.GetBlock(), "element: button \"Save\" ref=e1")
	eventually(t, "control to return", func() bool {
		return s.Controller() == leapmuxv1.BrowserController_BROWSER_CONTROLLER_AGENT
	})
	assert.Empty(t, s.State().GetPickerActivationId())
	assert.Equal(t, "disabled", modes.last())
	assert.Equal(t, 1, f.server.called("Overlay.disable"), "the completed pick tears down Chromium's overlay layer")
	node, err := s.refs.Resolve(pick.GetRef())
	require.NoError(t, err, "the pick's ref is live for the agent's next command")
	assert.Equal(t, "p1", node.PageID)
}

func TestPickerCancelsTheAgentsActionInFlight(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-pick-busy", "agent-tab")
	f.open(s)
	started := make(chan struct{})
	gate := make(chan struct{})
	t.Cleanup(func() { close(gate) })
	f.server.hook("Page.navigate", func(json.RawMessage) (any, error) {
		close(started)
		<-gate
		return map[string]any{"frameId": "frame-1"}, nil
	})
	acted := make(chan error, 1)
	go func() {
		_, err := s.Act(t.Context(), Actor{AgentTabID: "agent-tab"}, navigate("https://example.com/"), ActionOptions{})
		acted <- err
	}()
	<-started
	require.NoError(t, s.SetPicker(t.Context(), true, "activation-1"))
	requireActionRefused(t, <-acted, msgUserTookControl)
}

func TestPickerKeepsAControlThatTheUserTookDuringThePick(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	hookPickAnswers(f)
	s := f.session("tab-pick-take", "agent-tab")
	f.open(s)
	picks, unsubscribe := s.SubscribePicks()
	defer unsubscribe()
	require.NoError(t, s.SetPicker(t.Context(), true, "activation-1"))
	s.SetController(leapmuxv1.BrowserController_BROWSER_CONTROLLER_USER)
	emitInspect(f, pageOf(t, s, "p1"))
	waitPick(t, picks)
	assert.Equal(t, leapmuxv1.BrowserController_BROWSER_CONTROLLER_USER, s.Controller(), "an explicit take keeps the control after the pick")
}

func TestPickerStopsWhenTheAgentsGetControl(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	hookPickAnswers(f)
	modes := recordInspectModes(f)
	s := f.session("tab-pick-back", "agent-tab")
	f.open(s)
	picks, unsubscribe := s.SubscribePicks()
	defer unsubscribe()
	require.NoError(t, s.SetPicker(t.Context(), true, "activation-1"))
	s.SetController(leapmuxv1.BrowserController_BROWSER_CONTROLLER_AGENT)
	assert.Empty(t, s.State().GetPickerActivationId())
	eventually(t, "the overlay to stop", func() bool { return modes.last() == "disabled" })
	// The event's handler runs in a goroutine; the call below runs the same
	// handler and returns when it is done.
	p1 := pageOf(t, s, "p1")
	emitInspect(f, p1)
	p1.onInspectNode(nil, p1.sessionID, 42)
	result, err := s.Picks(UserCaller, &leapmuxv1.BrowserPicksQuery{IncludeRead: true})
	require.NoError(t, err)
	assert.Empty(t, result.GetPicks(), "an agent's click became no pick")
	select {
	case pick := <-picks:
		t.Fatalf("an agent's click became a pick: %v", pick)
	default:
	}
	assert.Zero(t, f.server.called("Accessibility.getPartialAXTree"), "no pick was built")
}

func TestPickerStopsAtANavigation(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-pick-nav", "agent-tab")
	f.open(s)
	require.NoError(t, s.SetPicker(t.Context(), true, "activation-1"))
	p1 := pageOf(t, s, "p1")
	f.server.emit(p1.sessionID, "Page.frameNavigated", map[string]any{"frame": map[string]any{
		"id": "frame-1", "loaderId": "loader-9", "url": "https://example.com/next", "securityOrigin": "https://example.com", "mimeType": "text/html",
	}})
	eventually(t, "the picker to stop", func() bool { return !s.PickerActive() })
	eventually(t, "control to return", func() bool {
		return s.Controller() == leapmuxv1.BrowserController_BROWSER_CONTROLLER_AGENT
	})
}

func TestPickerDiscardsAnExtractingEventWhenTheDocumentNavigates(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	hookPickAnswers(f)
	s := f.session("tab-pick-navigate", "agent-tab")
	f.open(s)
	p := pageOf(t, s, "p1")
	started, proceed := make(chan struct{}), make(chan struct{})
	release := sync.OnceFunc(func() { close(proceed) })
	defer release()
	f.server.hook("Page.captureScreenshot", func(json.RawMessage) (any, error) {
		close(started)
		<-proceed
		return map[string]any{}, nil
	})
	require.NoError(t, s.SetPicker(t.Context(), true, "activation-1"))
	emitInspect(f, p)
	ctx := testutil.DeadlineContext(t)
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal("the pick did not reach its screenshot")
	}
	_, err := s.refs.Resolve("e1")
	require.NoError(t, err)
	p.frameNavigated(p.sessionID, &cdp.Frame{ID: "frame-1", LoaderID: "loader-next", URL: "https://example.com/next"}, false)
	_, err = s.refs.Resolve("e1")
	require.Error(t, err)
	release()
	eventually(t, "control to return", func() bool {
		return s.Controller() == leapmuxv1.BrowserController_BROWSER_CONTROLLER_AGENT
	})
	picks, err := s.Picks(UserCaller, &leapmuxv1.BrowserPicksQuery{IncludeRead: true})
	require.NoError(t, err)
	assert.Empty(t, picks.GetPicks(), "the previous document cannot publish a pick")
}

func TestPickerStopKeepsTheUsersControlDuringOverlayCleanup(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-pick-stop", "agent-tab")
	f.open(s)
	require.NoError(t, s.SetPicker(t.Context(), true, "activation-1"))
	started, proceed := make(chan struct{}), make(chan struct{})
	release := sync.OnceFunc(func() { close(proceed) })
	defer release()
	f.server.hook("Overlay.disable", func(json.RawMessage) (any, error) {
		close(started)
		<-proceed
		return nil, nil
	})
	ctx := testutil.DeadlineContext(t)
	done := make(chan error, 1)
	go func() { done <- s.SetPicker(ctx, false, "activation-1") }()
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal("the picker did not start cleaning up")
	}
	s.SetController(leapmuxv1.BrowserController_BROWSER_CONTROLLER_USER)
	release()
	select {
	case err := <-done:
		require.NoError(t, err)
	case <-ctx.Done():
		t.Fatal("the picker did not finish cleaning up")
	}
	assert.Equal(t, leapmuxv1.BrowserController_BROWSER_CONTROLLER_USER, s.Controller())
	assert.False(t, s.PickerActive())
}

func TestPickerStopAffectsOnlyTheRequestedActivation(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-picker-ownership", "agent-tab")
	f.open(s)
	require.NoError(t, s.SetPicker(t.Context(), true, "first"))
	require.NoError(t, s.SetPicker(t.Context(), true, "overlapping"))
	assert.Equal(t, "first", s.State().GetPickerActivationId())
	require.NoError(t, s.SetPicker(t.Context(), false, "overlapping"))
	assert.Equal(t, "first", s.State().GetPickerActivationId())

	require.NoError(t, s.SetPicker(t.Context(), false, "first"))
	require.NoError(t, s.SetPicker(t.Context(), true, "second"))
	require.NoError(t, s.SetPicker(t.Context(), false, "first"))
	assert.Equal(t, "second", s.State().GetPickerActivationId())
	assert.Equal(t, leapmuxv1.BrowserController_BROWSER_CONTROLLER_USER, s.Controller())
	require.NoError(t, s.SetPicker(t.Context(), false, "second"))
	assert.Empty(t, s.State().GetPickerActivationId())
	assert.Equal(t, leapmuxv1.BrowserController_BROWSER_CONTROLLER_AGENT, s.Controller())
}

func TestPickerTurnsOffAndKeepsTheUsersControl(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-pick-user", "")
	f.open(s)
	require.NoError(t, s.SetPicker(t.Context(), true, "activation-1"))
	require.NoError(t, s.SetPicker(t.Context(), false, "activation-1"))
	assert.False(t, s.PickerActive())
	assert.Equal(t, leapmuxv1.BrowserController_BROWSER_CONTROLLER_USER, s.Controller(), "a picker that took nothing gives nothing back")
}

// A cross-site frame that attaches while the picker starts must inspect too,
// or a click in it picks nothing.
func TestPickerInspectsAFrameThatAttachesWhileItStarts(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-picker-frame", "")
	f.open(s)
	p1 := pageOf(t, s, "p1")
	var (
		mu       sync.Mutex
		inspects int
		attached bool
	)
	// The picker's first call to the page attaches a frame at once: inside the
	// start, after the picker could list the page's frames.
	f.server.hook("Overlay.enable", func(json.RawMessage) (any, error) {
		mu.Lock()
		first := !attached
		attached = true
		mu.Unlock()
		if first {
			f.server.emit(p1.sessionID, "Target.attachedToTarget", map[string]any{
				"sessionId": "frame-session",
				"targetInfo": map[string]any{
					"targetId": "frame-target", "type": "iframe", "title": "", "url": "http://localhost:4000/frame",
					"attached": true, "canAccessOpener": false, "browserContextId": contextOf(s),
				},
				"waitingForDebugger": false,
			})
		}
		return nil, nil
	})
	f.server.hook("Overlay.setInspectMode", func(params json.RawMessage) (any, error) {
		var p struct {
			Mode string `json:"mode"`
		}
		_ = json.Unmarshal(params, &p)
		if p.Mode == "searchForNode" {
			mu.Lock()
			inspects++
			mu.Unlock()
		}
		return nil, nil
	})
	require.NoError(t, s.SetPicker(t.Context(), true, "activation-1"))
	eventually(t, "the page and the frame to inspect", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return inspects == 2
	})
}

// recordPick keeps a pick and sends it to every subscriber.
func (s *Session) recordPick(pick *leapmuxv1.BrowserPick) {
	s.mu.Lock()
	s.publishPickLocked(pick)
	s.mu.Unlock()
	s.changed()
}

func TestPickerIgnoresEventsFromAPreviousActivation(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	hookPickAnswers(f)
	s := f.session("tab-picker-activation", "agent-tab")
	f.open(s)
	p := pageOf(t, s, "p1")
	current := func() *pickerActivation {
		s.mu.Lock()
		defer s.mu.Unlock()
		return p.pickerForPageLocked()
	}
	require.NoError(t, s.SetPicker(t.Context(), true, "activation-1"))
	stale := current()
	require.NoError(t, s.SetPicker(t.Context(), false, "activation-1"))
	require.NoError(t, s.SetPicker(t.Context(), true, "activation-1"))
	active := current()
	require.NotSame(t, stale, active)

	// The event and navigation were dispatched before the first picker
	// stopped, but their handlers run after the replacement starts.
	p.onInspectNode(stale, p.sessionID, 42)
	_ = s.actionMu.Lock(context.Background())
	s.stopPicker(stale)
	s.actionMu.Unlock()
	assert.Same(t, active, current())
	assert.Zero(t, f.server.called("Accessibility.getPartialAXTree"))
	p.onInspectNode(active, p.sessionID, 42)
	p.onInspectNode(active, p.sessionID, 42)
	result, err := s.Picks(UserCaller, &leapmuxv1.BrowserPicksQuery{IncludeRead: true})
	require.NoError(t, err)
	assert.Len(t, result.GetPicks(), 1)
	assert.Equal(t, 1, f.server.called("Accessibility.getPartialAXTree"))
}

func TestSessionPicksQuery(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-picks", "")
	for i := 1; i <= maxPicks+2; i++ {
		s.recordPick(&leapmuxv1.BrowserPick{PickId: fmt.Sprintf("pick-%d", i)})
	}
	all, err := s.Picks(UserCaller, &leapmuxv1.BrowserPicksQuery{IncludeRead: true, Limit: maxPicks})
	require.NoError(t, err)
	require.Len(t, all.GetPicks(), maxPicks, "the session keeps the last 50")
	assert.Equal(t, "pick-3", all.GetPicks()[0].GetPickId())
	assert.False(t, all.GetTruncated())

	first, err := s.Picks("agent:a", &leapmuxv1.BrowserPicksQuery{})
	require.NoError(t, err)
	require.Len(t, first.GetPicks(), defaultPicksLimit)
	assert.True(t, first.GetTruncated(), "more picks remain")
	next, err := s.Picks("agent:a", &leapmuxv1.BrowserPicksQuery{})
	require.NoError(t, err)
	assert.Equal(t, fmt.Sprintf("pick-%d", 3+defaultPicksLimit), next.GetPicks()[0].GetPickId(), "the cursor moved past what it returned")

	for _, limit := range []int32{-1, maxPicksLimit + 1} {
		_, err := s.Picks(UserCaller, &leapmuxv1.BrowserPicksQuery{Limit: limit})
		var argErr *ArgumentError
		require.ErrorAs(t, err, &argErr)
	}
}

func TestSessionPicksQueryStopsBefore8MiB(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-picks-big", "")
	crop := make([]byte, 3<<20)
	for i := 1; i <= 4; i++ {
		s.recordPick(&leapmuxv1.BrowserPick{PickId: fmt.Sprintf("pick-%d", i), CropPng: crop})
	}
	res, err := s.Picks(UserCaller, &leapmuxv1.BrowserPicksQuery{Limit: 10})
	require.NoError(t, err)
	assert.Len(t, res.GetPicks(), 2, "two 3 MiB picks fit, a third would pass 8 MiB")
	assert.True(t, res.GetTruncated())
}

// cropCaptures makes the fake capture a PNG of the size that size gives for
// the clip, and records the scale of each capture.
type cropCaptures struct {
	mu     sync.Mutex
	scales []float64
}

// photoPNG is the size of a PNG of a photo, which grows with its pixel
// count: four bytes for each pixel of the clip at its scale.
func photoPNG(width, height, scale float64) int {
	return 4 * int(width*scale) * int(height*scale)
}

func hookCropCaptures(f *sessionFixture, size func(width, height, scale float64) int) *cropCaptures {
	c := &cropCaptures{}
	f.server.hook("Page.captureScreenshot", func(params json.RawMessage) (any, error) {
		var p struct {
			Clip struct {
				Width  float64 `json:"width"`
				Height float64 `json:"height"`
				Scale  float64 `json:"scale"`
			} `json:"clip"`
		}
		_ = json.Unmarshal(params, &p)
		c.mu.Lock()
		c.scales = append(c.scales, p.Clip.Scale)
		c.mu.Unlock()
		data := make([]byte, size(p.Clip.Width, p.Clip.Height, p.Clip.Scale))
		return map[string]any{"data": base64.StdEncoding.EncodeToString(data)}, nil
	})
	return c
}

func (c *cropCaptures) taken() []float64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Clone(c.scales)
}

func TestPickCropScalesDownUntilItFits(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	hookPickAnswers(f)
	captures := hookCropCaptures(f, photoPNG)
	s := f.session("tab-crop", "")
	f.open(s)
	p := pageOf(t, s, "")

	small := p.cropPNG(t.Context(), &leapmuxv1.BrowserRect{X: 10, Y: 20, Width: 100, Height: 30})
	assert.Len(t, small, 4*(100+2*pickCropMargin)*(30+2*pickCropMargin), "a small crop keeps its size")
	assert.Equal(t, []float64{1}, captures.taken(), "a crop that fits takes one capture")

	large := p.cropPNG(t.Context(), &leapmuxv1.BrowserRect{X: 0, Y: 0, Width: 2000, Height: 1500})
	require.NotEmpty(t, large, "a large element still gets a crop")
	assert.LessOrEqual(t, len(large), maxPickCropBytes)
	scales := captures.taken()[1:]
	require.NotEmpty(t, scales)
	assert.Less(t, scales[len(scales)-1], 1.0, "the crop was scaled down")
	for i := 1; i < len(scales); i++ {
		assert.Less(t, scales[i], scales[i-1], "each capture is smaller than the one before")
	}
}

func TestPickCropThatNeverFitsIsLeftOut(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	hookPickAnswers(f)
	// A PNG that no scale shrinks, such as one of noise at any size.
	captures := hookCropCaptures(f, func(float64, float64, float64) int { return maxPickCropBytes + 1 })
	s := f.session("tab-crop-never", "")
	f.open(s)
	p := pageOf(t, s, "")
	assert.Nil(t, p.cropPNG(t.Context(), &leapmuxv1.BrowserRect{Width: 2000, Height: 1500}), "a crop that no scale makes fit is left out, not sent too large")
	assert.Len(t, captures.taken(), maxCropCaptures, "the captures of one crop are capped")
}

func TestPickCropPausesViewerScreencast(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		err  error
	}{
		{name: "capture succeeds"},
		{name: "capture fails", err: errors.New("Unable to capture screenshot")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newSessionFixture(t, nil)
			hookPickAnswers(f)
			f.server.hook("Page.captureScreenshot", func(json.RawMessage) (any, error) {
				return map[string]any{"data": base64.StdEncoding.EncodeToString([]byte("crop"))}, tc.err
			})
			casts := recordScreencast(f)
			s := f.session("tab-crop-live", "")
			f.open(s)
			viewer := s.Watch(ViewSize{Width: 800, Height: 600, DPR: 1})
			defer viewer.Close()
			eventually(t, "the viewer screencast to start", func() bool { return casts.startCount() == 1 })
			p := pageOf(t, s, "")

			crop := p.cropPNG(t.Context(), &leapmuxv1.BrowserRect{X: 10, Y: 20, Width: 100, Height: 30})
			if tc.err == nil {
				assert.Equal(t, []byte("crop"), crop)
			} else {
				assert.Nil(t, crop)
			}
			calls := f.server.callLog("Page.startScreencast", "Page.stopScreencast", "Page.captureScreenshot")
			methods := make([]string, 0, len(calls))
			for _, call := range calls {
				methods = append(methods, call.method)
			}
			assert.Equal(t, []string{"Page.startScreencast", "Page.stopScreencast", "Page.captureScreenshot", "Page.startScreencast"}, methods)
			emitFrame(f, p, 1, "full viewport")
			assert.Equal(t, []byte("full viewport"), frameData(nextFrame(t, viewer)))
		})
	}
}

// A pick of an element whose every field is as large as a page can make it:
// a long URL, a long accessible name of control characters, a test id, a CSS
// path, an element path, and style values of 64 KiB, an outer HTML of
// backticks, a crop of a large element, and a console full of long errors.
// Every kept pick still fits one picks reply.
func TestAPickOfAMaximalElementFitsItsShareOfAReply(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	hookPickAnswers(f)
	hookCropCaptures(f, photoPNG)
	huge := strings.Repeat("a", 64<<10)
	controls := strings.Repeat("\x01", 64<<10)
	f.server.hook("Accessibility.getPartialAXTree", func(json.RawMessage) (any, error) {
		return map[string]any{"nodes": []any{map[string]any{"nodeId": "1", "ignored": false, "backendDOMNodeId": 42,
			"role": map[string]any{"type": "role", "value": huge}, "name": map[string]any{"type": "computedString", "value": controls}}}}, nil
	})
	styles := make([][]string, 0, len(pickStyleProperties))
	for _, name := range pickStyleProperties {
		styles = append(styles, []string{name, huge})
	}
	f.server.hook("Runtime.callFunctionOn", func(json.RawMessage) (any, error) {
		return map[string]any{"result": map[string]any{"type": "object", "value": map[string]any{
			"tag": "div", "text": huge, "testAttr": "data-testid", "testId": huge, "cssPath": huge, "path": huge,
			"html": strings.Repeat("`", 8192), "styles": styles,
		}}}, nil
	})
	f.server.hook("DOM.getBoxModel", func(json.RawMessage) (any, error) {
		quad := []float64{0, 0, 2000, 0, 2000, 1500, 0, 1500}
		return map[string]any{"model": map[string]any{"content": quad, "padding": quad, "border": quad, "margin": quad, "width": 2000, "height": 1500}}, nil
	})
	tabID := strings.Repeat("t", tabcreation.MaxTabIDBytes)
	s := f.session(tabID, "")
	f.open(s)
	_, err := s.Act(t.Context(), Actor{User: true}, navigate("http://localhost:3000/?q="+huge), ActionOptions{})
	require.NoError(t, err)
	p := pageOf(t, s, "")
	for range consoleRingSize {
		p.addConsole(leapmuxv1.BrowserConsoleLevel_BROWSER_CONSOLE_LEVEL_ERROR, controls, "http://localhost:3000/"+huge, 1)
	}

	pick, err := p.buildPick(t.Context(), p.sessionID, 42)
	require.NoError(t, err)
	require.NotEmpty(t, pick.GetCropPng(), "the large element still gets a crop")
	assert.LessOrEqual(t, proto.Size(pick), maxPicksBytes/maxPicks, "a pick fits its share of a full reply")

	for i := range maxPicks {
		kept := proto.CloneOf(pick)
		kept.PickId = fmt.Sprintf("pick-%d", i+1)
		s.recordPick(kept)
	}
	all, err := s.Picks(UserCaller, &leapmuxv1.BrowserPicksQuery{IncludeRead: true, Limit: maxPicksLimit})
	require.NoError(t, err)
	assert.Len(t, all.GetPicks(), maxPicks, "every kept pick fits one reply")
	assert.False(t, all.GetTruncated())
}

// limitPick keeps every field of a pick under maxPickFieldsBytes, with each
// field that the page fills at its worst: the longest text, of characters
// that the block's quoting widens, and an outer HTML of backticks, which
// widens the block's fence.
func TestLimitPickKeepsEveryFieldUnderItsBudget(t *testing.T) {
	t.Parallel()
	huge := strings.Repeat("\x01", 64<<10)
	pick := &leapmuxv1.BrowserPick{
		PickId:      "pick-9223372036854775807",
		PageId:      "p16",
		Url:         huge,
		Ref:         "e9223372036854775807",
		Role:        huge,
		Name:        huge,
		Locator:     strings.Repeat("a", maxPickLocatorBytes),
		ElementPath: huge,
		OuterHtml:   strings.Repeat("`", 8192),
		Box:         &leapmuxv1.BrowserRect{X: -1e300, Y: -1e300, Width: 1e300, Height: 1e300},
		Source: &leapmuxv1.BrowserSourceLocation{
			Framework: huge, Component: huge, File: strings.Repeat("f", maxPickSourceFileBytes),
			Line: math.MaxInt32, Column: math.MaxInt32, Approximate: true,
		},
		TimeUnixMs: math.MaxInt64,
	}
	for _, name := range pickStyleProperties {
		pick.Styles = append(pick.Styles, &leapmuxv1.BrowserStyle{Property: name, Value: huge})
	}
	for range consoleRingSize {
		pick.RecentErrors = append(pick.RecentErrors, &leapmuxv1.BrowserConsoleEntry{
			Seq: math.MaxUint64, Level: leapmuxv1.BrowserConsoleLevel_BROWSER_CONSOLE_LEVEL_ERROR, Text: huge, Url: huge, Line: math.MaxInt32, TimeUnixMs: math.MaxInt64,
		})
	}
	limitPick(pick)
	pick.Block = formatPickBlock(strings.Repeat("t", tabcreation.MaxTabIDBytes), pick)

	assert.LessOrEqual(t, proto.Size(pick), maxPickFieldsBytes, "the fields of a pick stay under their budget")
	assert.NotNil(t, pick.GetSource(), "a source file at its cap stays")
	assert.Len(t, pick.GetLocator(), maxPickLocatorBytes, "a locator at its cap stays")
	assert.Len(t, pick.GetRecentErrors(), maxPickErrors)
	pick.CropPng = make([]byte, maxPickCropBytes)
	assert.LessOrEqual(t, proto.Size(pick), maxPickBytes, "with the largest crop, the pick fits its share of a full reply")
	assert.LessOrEqual(t, maxPicks*maxPickBytes, maxPicksBytes)

	// A locator or a source file over its cap is left out: a cut one would
	// point nowhere.
	pick.Locator = strings.Repeat("a", maxPickLocatorBytes+1)
	pick.Source.File = strings.Repeat("f", maxPickSourceFileBytes+1)
	limitPick(pick)
	assert.Empty(t, pick.GetLocator())
	assert.Nil(t, pick.GetSource())
}

func TestLimitPickKeepsTheNewestErrors(t *testing.T) {
	t.Parallel()
	pick := &leapmuxv1.BrowserPick{}
	for i := range maxPickErrors + 2 {
		pick.RecentErrors = append(pick.RecentErrors, &leapmuxv1.BrowserConsoleEntry{Text: fmt.Sprintf("error %d", i)})
	}
	limitPick(pick)
	var texts []string
	for _, entry := range pick.GetRecentErrors() {
		texts = append(texts, entry.GetText())
	}
	assert.Equal(t, []string{"error 2", "error 3", "error 4", "error 5", "error 6"}, texts)
}

func TestPickLocatorTakesTheFirstThatFits(t *testing.T) {
	t.Parallel()
	long := strings.Repeat("x", maxPickLocatorBytes)
	info := pickInfo{TestAttr: "data-testid", TestID: "save", CSSPath: "main > button"}
	assert.Equal(t, `css=[data-testid="save"]`, pickLocator(info, "button", "Save"))
	info.TestID = long
	assert.Equal(t, `role=button[name="Save"]`, pickLocator(info, "button", "Save"), "a test id too long for the cap")
	assert.Equal(t, "css=main > button", pickLocator(info, "button", long), "a name too long for the cap")
	info.CSSPath = long
	assert.Empty(t, pickLocator(info, "button", long), "no candidate fits")
	assert.Empty(t, pickLocator(pickInfo{}, "", ""), "no candidate at all")
}

func TestCapUTF8(t *testing.T) {
	t.Parallel()
	assert.Equal(t, "abc", capUTF8("abc", 5))
	assert.Equal(t, "abc", capUTF8("abc", 3), "a text at its cap stays")
	assert.Equal(t, "a…", capUTF8("abcde", 4), "one byte over the cap cuts")
	cut := capUTF8("ééééé", 7)
	assert.LessOrEqual(t, len(cut), 7)
	assert.Equal(t, "éé…", cut)
	assert.Equal(t, "😀…", capUTF8("😀😀😀", 8), "a cut inside a four-byte character moves to its start")
	assert.Equal(t, "…", capUTF8("😀😀", 4), "no whole character fits before the ellipsis")
	for _, text := range []string{"aé😀b", strings.Repeat("😀é", 9), "\xff\xfe" + strings.Repeat("x", 9)} {
		for limit := len("…"); limit <= len(text)+1; limit++ {
			got := capUTF8(text, limit)
			assert.LessOrEqual(t, len(got), limit, "%q at %d", text, limit)
			if utf8.ValidString(text) {
				assert.True(t, utf8.ValidString(got), "%q at %d gives %q", text, limit, got)
			}
		}
	}
}

func TestLimitPickCutsTheStylesToTheListedProperties(t *testing.T) {
	t.Parallel()
	pick := &leapmuxv1.BrowserPick{}
	for i := range len(pickStyleProperties) + 5 {
		pick.Styles = append(pick.Styles, &leapmuxv1.BrowserStyle{Property: fmt.Sprintf("p%d", i), Value: "v"})
	}
	limitPick(pick)
	require.Len(t, pick.GetStyles(), len(pickStyleProperties))
	assert.Equal(t, "p0", pick.GetStyles()[0].GetProperty(), "the first styles stay")
	assert.Equal(t, fmt.Sprintf("p%d", len(pickStyleProperties)-1), pick.GetStyles()[len(pickStyleProperties)-1].GetProperty())
}

// A stream that does not read misses the picks past its buffer, and the picks
// query still returns every one. A stream that ended receives none.
func TestSessionPicksStreamThatFallsBehindMissesWhatTheQueryKeeps(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-picks-slow", "")
	slow, unsubscribeSlow := s.SubscribePicks()
	defer unsubscribeSlow()
	ended, unsubscribeEnded := s.SubscribePicks()
	unsubscribeEnded()
	for i := 1; i <= pickSubscriberBuffer+2; i++ {
		s.recordPick(&leapmuxv1.BrowserPick{PickId: fmt.Sprintf("pick-%d", i)})
	}
	require.Len(t, slow, pickSubscriberBuffer, "the stream holds its buffer and misses the rest")
	assert.Equal(t, "pick-1", (<-slow).GetPickId(), "the stream keeps the picks it took, in order")
	assert.Empty(t, ended, "an ended stream receives nothing")
	all, err := s.Picks(UserCaller, &leapmuxv1.BrowserPicksQuery{IncludeRead: true, Limit: maxPicksLimit})
	require.NoError(t, err)
	assert.Len(t, all.GetPicks(), pickSubscriberBuffer+2, "the query returns the picks that the stream missed")
}

// A picker that cannot start turns itself off and gives back the control
// that it took; one whose session cannot open takes nothing.
func TestPickerThatCannotStartGivesControlBack(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	f.server.hook("Overlay.enable", func(json.RawMessage) (any, error) { return nil, errors.New("Overlay is not available") })
	modes := recordInspectModes(f)
	s := f.session("tab-pick-fail", "agent-tab")
	f.open(s)
	err := s.SetPicker(t.Context(), true, "activation-1")
	require.ErrorContains(t, err, "start the picker (Overlay.enable)")
	assert.False(t, s.PickerActive())
	assert.Empty(t, s.State().GetPickerActivationId())
	assert.Equal(t, leapmuxv1.BrowserController_BROWSER_CONTROLLER_AGENT, s.Controller(), "the picker gives back the control that it took")
	assert.Equal(t, "disabled", modes.last(), "the failed start tears down the overlay")

	g := newSessionFixture(t, nil)
	g.server.hook("Target.createBrowserContext", func(json.RawMessage) (any, error) { return nil, errors.New("Failed to create a browser context") })
	closed := g.session("tab-pick-closed", "agent-tab")
	require.ErrorContains(t, closed.SetPicker(t.Context(), true, "activation-1"), "Failed to create a browser context")
	assert.False(t, closed.PickerActive())
	assert.Equal(t, leapmuxv1.BrowserController_BROWSER_CONTROLLER_AGENT, closed.Controller(), "a picker that never started takes nothing")
	assert.Zero(t, g.server.called("Overlay.enable"))
}

// A pick whose node the browser cannot read records no pick, and the picker
// still turns off and gives control back.
func TestPickerRecordsNoPickOfANodeThatCannotBeRead(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		method string
		answer func(json.RawMessage) (any, error)
	}{
		{"the node does not resolve", "DOM.resolveNode", func(json.RawMessage) (any, error) {
			return nil, errors.New("No node with given id found")
		}},
		{"the node is gone", "DOM.resolveNode", func(json.RawMessage) (any, error) {
			return map[string]any{"object": map[string]any{"type": "object", "subtype": "null"}}, nil
		}},
		{"the page's read throws", "Runtime.callFunctionOn", func(json.RawMessage) (any, error) {
			return map[string]any{"result": map[string]any{"type": "undefined"}, "exceptionDetails": map[string]any{
				"exceptionId": 1, "text": "Uncaught", "lineNumber": 0, "columnNumber": 0,
				"exception": map[string]any{"type": "object", "description": "TypeError: e.hasAttribute is not a function"},
			}}, nil
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newSessionFixture(t, nil)
			hookPickAnswers(f)
			f.server.hook(tc.method, tc.answer)
			s := f.session("tab-pick-unreadable", "agent-tab")
			f.open(s)
			picks, unsubscribe := s.SubscribePicks()
			defer unsubscribe()
			require.NoError(t, s.SetPicker(t.Context(), true, "activation-1"))
			emitInspect(f, pageOf(t, s, "p1"))
			eventually(t, "the picker to stop", func() bool { return !s.PickerActive() })
			// The handler holds the action lock until it returns, so the read
			// under the lock sees whatever it recorded.
			_ = s.actionMu.Lock(context.Background())
			result, err := s.Picks(UserCaller, &leapmuxv1.BrowserPicksQuery{IncludeRead: true})
			s.actionMu.Unlock()
			require.NoError(t, err)
			assert.Empty(t, result.GetPicks())
			assert.Empty(t, picks)
			assert.Equal(t, leapmuxv1.BrowserController_BROWSER_CONTROLLER_AGENT, s.Controller())
		})
	}
}

func TestPickUsesTheNestedFramesIsolatedWorld(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	hookPickAnswers(f)
	f.server.hook("Page.createIsolatedWorld", func(params json.RawMessage) (any, error) {
		var p struct {
			FrameID string `json:"frameId"`
		}
		_ = json.Unmarshal(params, &p)
		id := 10
		if p.FrameID == "nested-frame" {
			id = 20
		}
		return map[string]any{"executionContextId": id}, nil
	})
	f.server.hook("DOM.resolveNode", func(params json.RawMessage) (any, error) {
		var p struct {
			ExecutionContextID int64 `json:"executionContextId"`
		}
		_ = json.Unmarshal(params, &p)
		switch p.ExecutionContextID {
		case 0:
			return map[string]any{"object": map[string]any{"type": "object", "subtype": "node", "objectId": "page-node"}}, nil
		case 20:
			return map[string]any{"object": map[string]any{"type": "object", "subtype": "node", "objectId": "isolated-node"}}, nil
		default:
			return nil, errors.New("Node with given id does not belong to the document")
		}
	})
	f.server.hook("Runtime.callFunctionOn", func(params json.RawMessage) (any, error) {
		// Model a document whose main world replaces DOM methods. Its
		// isolated world still sees the document's original attributes.
		id := "nested"
		if strings.Contains(string(params), "page-node") {
			id = "from-the-page-world"
		}
		return map[string]any{"result": map[string]any{"type": "object", "value": map[string]any{
			"testAttr": "data-testid", "testId": id, "path": "main > input",
			"html": `<input type="password">`, "styles": [][]string{{"display", "inline-block"}},
		}}}, nil
	})
	s := f.session("tab-pick-nested", "")
	f.open(s)
	p := pageOf(t, s, "")
	f.server.emit(p.sessionID, "Page.frameNavigated", map[string]any{"frame": map[string]any{
		"id": "nested-frame", "parentId": "frame-1", "loaderId": "nested-loader",
		"url": "https://example.test/frame", "securityOrigin": "https://example.test", "mimeType": "text/html",
	}})
	pick, err := p.buildPick(t.Context(), p.sessionID, 42)
	require.NoError(t, err)
	assert.Equal(t, `css=[data-testid="nested"]`, pick.GetLocator())
	assert.Equal(t, "main > input", pick.GetElementPath())
	assert.Equal(t, `<input type="password">`, pick.GetOuterHtml())
	ref, err := s.refs.Resolve(pick.GetRef())
	require.NoError(t, err)
	assert.Equal(t, "nested-frame", string(ref.FrameID))
	assert.Equal(t, "nested-loader", string(ref.LoaderID))
}

func TestPickerDiscardsAnExtractingEventWhenTheUserHandsBack(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	hookPickAnswers(f)
	s := f.session("tab-pick-extract", "agent-tab")
	f.open(s)
	p := pageOf(t, s, "p1")
	started, proceed := make(chan struct{}), make(chan struct{})
	release := sync.OnceFunc(func() { close(proceed) })
	defer release()
	f.server.hook("Accessibility.getPartialAXTree", func(json.RawMessage) (any, error) {
		close(started)
		<-proceed
		return map[string]any{"nodes": []any{}}, nil
	})
	require.NoError(t, s.SetPicker(t.Context(), true, "activation-1"))
	s.mu.Lock()
	active := s.picker
	s.mu.Unlock()
	emitInspect(f, p)
	<-started
	s.SetController(leapmuxv1.BrowserController_BROWSER_CONTROLLER_AGENT)
	release()
	testutil.Receive(t, active.inspectDone, "extracting onInspectNode to finish")
	picks, err := s.Picks(UserCaller, &leapmuxv1.BrowserPicksQuery{IncludeRead: true})
	require.NoError(t, err)
	assert.Empty(t, picks.GetPicks(), "the hand-back invalidates the extracting event")
}

// The box of a pick is the bounding rectangle of its border quad, and the
// crop's clip adds a margin, clamped at the page's top left, and the visual
// viewport's scroll position.
func TestPickBoxAndTheClipOfItsCrop(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	hookPickAnswers(f)
	f.server.hook("DOM.getBoxModel", func(json.RawMessage) (any, error) {
		// A square turned by 45 degrees.
		diamond := []float64{50, 0, 100, 50, 50, 100, 0, 50}
		return map[string]any{"model": map[string]any{"content": diamond, "padding": diamond, "border": diamond, "margin": diamond, "width": 100, "height": 100}}, nil
	})
	f.server.hook("Page.getLayoutMetrics", func(json.RawMessage) (any, error) {
		viewport := map[string]any{"offsetX": 0, "offsetY": 0, "pageX": 30, "pageY": 500, "clientWidth": 1280, "clientHeight": 800, "scale": 1}
		return map[string]any{"cssVisualViewport": viewport, "cssLayoutViewport": map[string]any{"pageX": 30, "pageY": 500, "clientWidth": 1280, "clientHeight": 800}, "cssContentSize": map[string]any{"x": 0, "y": 0, "width": 1280, "height": 4000}}, nil
	})
	var mu sync.Mutex
	var clips []map[string]float64
	f.server.hook("Page.captureScreenshot", func(params json.RawMessage) (any, error) {
		var p struct {
			Clip map[string]float64 `json:"clip"`
		}
		_ = json.Unmarshal(params, &p)
		mu.Lock()
		clips = append(clips, p.Clip)
		mu.Unlock()
		return map[string]any{"data": base64.StdEncoding.EncodeToString([]byte("png"))}, nil
	})
	s := f.session("tab-pick-box", "")
	f.open(s)
	p := pageOf(t, s, "")

	pick, err := p.buildPick(t.Context(), p.sessionID, 42)
	require.NoError(t, err)
	assert.Equal(t, &leapmuxv1.BrowserRect{X: 0, Y: 0, Width: 100, Height: 100}, pick.GetBox())
	assert.Equal(t, []byte("png"), pick.GetCropPng())
	mu.Lock()
	require.Len(t, clips, 1)
	assert.Equal(t, map[string]float64{"x": 30, "y": 500, "width": 108, "height": 108, "scale": 1}, clips[0], "the margin stops at the page's edge")
	mu.Unlock()

	assert.Equal(t, []byte("png"), p.cropPNG(t.Context(), &leapmuxv1.BrowserRect{X: 20, Y: 40, Width: 10, Height: 5}))
	mu.Lock()
	assert.Equal(t, map[string]float64{"x": 42, "y": 532, "width": 26, "height": 21, "scale": 1}, clips[1])
	mu.Unlock()

	assert.Nil(t, p.cropPNG(t.Context(), &leapmuxv1.BrowserRect{Width: -20, Height: 10}), "a box narrower than its margins has no crop")
	mu.Lock()
	assert.Len(t, clips, 2, "a box with no area takes no capture")
	mu.Unlock()
}

// A pick whose box the browser cannot read has no box and no crop.
func TestPickWithNoBoxModelHasNoBoxAndNoCrop(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	hookPickAnswers(f)
	f.server.hook("DOM.getBoxModel", func(json.RawMessage) (any, error) {
		short := []float64{0, 0, 10, 0, 10, 10}
		return map[string]any{"model": map[string]any{"content": short, "padding": short, "border": short, "margin": short, "width": 10, "height": 10}}, nil
	})
	s := f.session("tab-pick-nobox", "")
	f.open(s)
	p := pageOf(t, s, "")
	pick, err := p.buildPick(t.Context(), p.sessionID, 42)
	require.NoError(t, err)
	assert.Nil(t, pick.GetBox())
	assert.Nil(t, pick.GetCropPng())
	assert.Zero(t, f.server.called("Page.captureScreenshot"))
	assert.NotContains(t, pick.GetBlock(), "box:")
	assert.Equal(t, "Save", pick.GetName(), "the rest of the pick stays")

	f.server.hook("DOM.getBoxModel", func(json.RawMessage) (any, error) { return nil, errors.New("Could not compute box model.") })
	pick, err = p.buildPick(t.Context(), p.sessionID, 42)
	require.NoError(t, err)
	assert.Nil(t, pick.GetBox())
	assert.Nil(t, pick.GetCropPng())
}

// A crop whose layout or capture fails is left out of the pick.
func TestPickCropThatTheBrowserCannotTakeIsLeftOut(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	hookPickAnswers(f)
	s := f.session("tab-crop-fail", "")
	f.open(s)
	p := pageOf(t, s, "")
	box := &leapmuxv1.BrowserRect{X: 10, Y: 20, Width: 100, Height: 30}

	f.server.hook("Page.getLayoutMetrics", func(json.RawMessage) (any, error) { return nil, errors.New("Target closed") })
	assert.Nil(t, p.cropPNG(t.Context(), box), "the layout's read failed")
	assert.Zero(t, f.server.called("Page.captureScreenshot"))

	hookPickAnswers(f)
	f.server.hook("Page.captureScreenshot", func(json.RawMessage) (any, error) { return nil, errors.New("Unable to capture screenshot") })
	assert.Nil(t, p.cropPNG(t.Context(), box), "the capture failed")
	assert.Equal(t, 1, f.server.called("Page.captureScreenshot"), "a failed capture is not tried again")
}

// The crop's first capture counts device pixels, so on a viewport of scale 2
// it starts at a quarter of the CSS area's cap.
func TestPickCropCountsDevicePixels(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	hookPickAnswers(f)
	captures := hookCropCaptures(f, func(float64, float64, float64) int { return 16 })
	s := f.session("tab-crop-scale", "")
	f.open(s)
	p := pageOf(t, s, "")
	box := &leapmuxv1.BrowserRect{Width: 1000, Height: 1000}
	require.NotNil(t, p.cropPNG(t.Context(), box))

	_, err := s.Act(t.Context(), Actor{User: true}, &leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Viewport{Viewport: &leapmuxv1.BrowserViewport{Width: 800, Height: 600, DeviceScaleFactor: 2}}}, ActionOptions{})
	require.NoError(t, err)
	require.NotNil(t, p.cropPNG(t.Context(), box))
	scales := captures.taken()
	require.Len(t, scales, 2)
	assert.InDelta(t, 1, scales[0], 0, "1008 x 1008 CSS px fit the cap at scale 1")
	assert.InDelta(t, 1024.0/(1008*2), scales[1], 1e-9, "at device scale 2 the same area takes four times the pixels")
}

// A pick lists the page's errors of the last minute, newest five, oldest
// first, and no entry of another level.
func TestPickListsOnlyTheRecentErrors(t *testing.T) {
	t.Parallel()
	clock := testutil.NewQuartzMock(t)
	now := time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC)
	clock.Set(now)
	f := newSessionFixture(t, clock)
	hookPickAnswers(f)
	s := f.session("tab-pick-errors", "")
	f.open(s)
	p := pageOf(t, s, "")
	add := func(level leapmuxv1.BrowserConsoleLevel, text string, at time.Time) {
		s.mu.Lock()
		p.console.add(&leapmuxv1.BrowserConsoleEntry{Level: level, Text: text, TimeUnixMs: at.UnixMilli()})
		s.mu.Unlock()
	}
	add(leapmuxv1.BrowserConsoleLevel_BROWSER_CONSOLE_LEVEL_ERROR, "too old", now.Add(-pickErrorWindow-time.Millisecond))
	add(leapmuxv1.BrowserConsoleLevel_BROWSER_CONSOLE_LEVEL_ERROR, "at the edge", now.Add(-pickErrorWindow))
	add(leapmuxv1.BrowserConsoleLevel_BROWSER_CONSOLE_LEVEL_WARNING, "a warning", now)
	add(leapmuxv1.BrowserConsoleLevel_BROWSER_CONSOLE_LEVEL_INFO, "an info", now)
	pick, err := p.buildPick(t.Context(), p.sessionID, 42)
	require.NoError(t, err)
	var texts []string
	for _, entry := range pick.GetRecentErrors() {
		texts = append(texts, entry.GetText())
	}
	assert.Equal(t, []string{"at the edge"}, texts)

	for i := range maxPickErrors + 2 {
		add(leapmuxv1.BrowserConsoleLevel_BROWSER_CONSOLE_LEVEL_ERROR, fmt.Sprintf("error %d", i), now)
	}
	pick, err = p.buildPick(t.Context(), p.sessionID, 42)
	require.NoError(t, err)
	texts = nil
	for _, entry := range pick.GetRecentErrors() {
		texts = append(texts, entry.GetText())
	}
	assert.Equal(t, []string{"error 2", "error 3", "error 4", "error 5", "error 6"}, texts, "the newest five, oldest first")
	assert.Equal(t, now.UnixMilli(), pick.GetTimeUnixMs(), "the pick's time comes from the manager's clock")
}

// A pick of an element in an out-of-process iframe takes its ref in the
// frame's own session and root frame, and its box in the page's viewport.
func TestPickOfAnElementInAnOutOfProcessFrame(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	hookPickAnswers(f)
	f.server.hook("DOM.getFrameOwner", func(json.RawMessage) (any, error) {
		return map[string]any{"backendNodeId": 77, "nodeId": 0}, nil
	})
	f.server.hook("DOM.getBoxModel", func(params json.RawMessage) (any, error) {
		var p struct {
			BackendNodeID int64 `json:"backendNodeId"`
		}
		_ = json.Unmarshal(params, &p)
		quad := []float64{10, 20, 110, 20, 110, 50, 10, 50}
		width, height := 100, 30
		if p.BackendNodeID == 77 {
			// The iframe element's content box in the page (unscaled 400x200).
			quad = []float64{300, 400, 700, 400, 700, 600, 300, 600}
			width, height = 400, 200
		}
		return map[string]any{"model": map[string]any{"content": quad, "padding": quad, "border": quad, "margin": quad, "width": width, "height": height}}, nil
	})
	s := f.session("tab-pick-oopif", "")
	f.open(s)
	p1 := pageOf(t, s, "p1")
	f.server.emit(p1.sessionID, "Target.attachedToTarget", map[string]any{
		"sessionId": "frame-session",
		"targetInfo": map[string]any{
			"targetId": "frame-target", "type": "iframe", "title": "", "url": "https://other.example/frame",
			"attached": true, "canAccessOpener": false, "browserContextId": contextOf(s),
		},
		"waitingForDebugger": false,
	})
	eventually(t, "the frame to attach", func() bool { return childSessionOfFrame(p1, "frame-target") == "frame-session" })
	f.server.emit("frame-session", "Page.frameNavigated", map[string]any{"frame": map[string]any{
		"id": "frame-target", "parentId": "frame-1", "loaderId": "loader-frame", "url": "https://other.example/frame", "securityOrigin": "https://other.example", "mimeType": "text/html",
	}})
	picks, unsubscribe := s.SubscribePicks()
	defer unsubscribe()
	require.NoError(t, s.SetPicker(t.Context(), true, "activation-1"))
	f.server.emit("frame-session", "Overlay.inspectNodeRequested", map[string]any{"backendNodeId": 42})
	pick := waitPick(t, picks)

	node, err := s.refs.Resolve(pick.GetRef())
	require.NoError(t, err)
	assert.Equal(t, "frame-session", node.SessionID, "the ref belongs to the frame's session")
	assert.Equal(t, "frame-target", string(node.FrameID))
	assert.Equal(t, "loader-frame", string(node.LoaderID))
	assert.Equal(t, "p1", node.PageID)
	assert.Equal(t, &leapmuxv1.BrowserRect{X: 310, Y: 420, Width: 100, Height: 30}, pick.GetBox(), "the frame's box moves by the iframe's offset")
	assert.Equal(t, "p1", pick.GetPageId())
}

// The picker clears the highlight of the frame that the pointer left: a
// session highlights only in its own frames.
func childSessionOfFrame(p *Page, frameID cdp.FrameID) string {
	p.s.mu.Lock()
	defer p.s.mu.Unlock()
	for sessionID, child := range p.children {
		if child.kind == "iframe" && cdp.FrameID(child.targetID) == frameID {
			return sessionID
		}
	}
	return ""
}

func TestPickerPointerHidesTheHighlightOfTheFrameItLeft(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-pick-pointer", "")
	f.open(s)
	p1 := pageOf(t, s, "p1")
	f.server.emit(p1.sessionID, "Target.attachedToTarget", map[string]any{
		"sessionId": "frame-session",
		"targetInfo": map[string]any{
			"targetId": "frame-target", "type": "iframe", "title": "", "url": "https://other.example/frame",
			"attached": true, "canAccessOpener": false, "browserContextId": contextOf(s),
		},
		"waitingForDebugger": false,
	})
	eventually(t, "the frame to attach", func() bool { return childSessionOfFrame(p1, "frame-target") == "frame-session" })
	var mu sync.Mutex
	overFrame := false
	f.server.hook("DOM.getNodeForLocation", func(json.RawMessage) (any, error) {
		return map[string]any{"backendNodeId": 5, "frameId": "frame-1"}, nil
	})
	f.server.hook("DOM.describeNode", func(json.RawMessage) (any, error) {
		mu.Lock()
		defer mu.Unlock()
		node := map[string]any{"nodeId": 0, "backendNodeId": 5, "nodeType": 1, "nodeName": "DIV", "localName": "div", "nodeValue": ""}
		if overFrame {
			node["nodeName"], node["localName"], node["frameId"] = "IFRAME", "iframe", "frame-target"
		}
		return map[string]any{"node": node}, nil
	})
	seq := uint64(0)
	move := func(frame bool) {
		t.Helper()
		mu.Lock()
		overFrame = frame
		mu.Unlock()
		seq++
		require.NoError(t, s.ApplyInput(t.Context(), "viewer", seq, []*leapmuxv1.BrowserInputEvent{{Event: &leapmuxv1.BrowserInputEvent_Mouse{Mouse: &leapmuxv1.BrowserMouseInput{
			Action: leapmuxv1.BrowserMouseAction_BROWSER_MOUSE_ACTION_MOVE, X: 20, Y: 20,
		}}}}))
	}
	move(false)
	assert.Zero(t, f.server.called("DOM.getNodeForLocation"), "with the picker off, a move hits nothing")
	require.NoError(t, s.SetPicker(t.Context(), true, "activation-1"))
	startCalls := f.server.called("Overlay.setInspectMode")
	s.mu.Lock()
	activation := s.picker
	s.mu.Unlock()
	p1.inspectAttachedChild(activation, "frame-session")
	assert.Equal(t, startCalls, f.server.called("Overlay.setInspectMode"), "late child setup must not restart its inspect tool")
	hides := func() []string {
		var sessions []string
		for _, call := range f.server.callLog("Overlay.setInspectMode")[startCalls:] {
			sessions = append(sessions, call.sessionID)
		}
		return sessions
	}
	move(true)
	assert.Empty(t, hides(), "the first frame under the pointer hides nothing")
	move(true)
	assert.Empty(t, hides(), "a move inside the same frame hides nothing")
	move(false)
	assert.Equal(t, []string{"frame-session"}, hides(), "leaving the frame hides its highlight")
	move(false)
	assert.Equal(t, []string{"frame-session"}, hides(), "a move inside the page hides nothing more")
	move(true)
	assert.Equal(t, []string{"frame-session", p1.sessionID}, hides(), "entering the frame hides the page's highlight")
	seq++
	require.NoError(t, s.ApplyInput(t.Context(), "viewer", seq, []*leapmuxv1.BrowserInputEvent{{
		Event: &leapmuxv1.BrowserInputEvent_PickerPointerLeave{PickerPointerLeave: "activation-1"},
	}}))
	assert.Equal(t, []string{"frame-session", p1.sessionID, "frame-session"}, hides(), "leaving the rendered page hides the child frame's highlight")
}

// sourcePick runs the session of a tab with a working directory, at an app
// page, and answers a pick's reads: the element is a button whose text is
// "Save", and the page's source reader returns report.
type sourcePick struct {
	f *sessionFixture
	s *Session
	p *Page

	mu     sync.Mutex
	report any
}

func newSourcePick(t *testing.T, workingDir, pageURL string) *sourcePick {
	t.Helper()
	f := newSessionFixture(t, nil)
	hookPickAnswers(f)
	sp := &sourcePick{f: f}
	f.server.hook("Runtime.callFunctionOn", func(params json.RawMessage) (any, error) {
		var p struct {
			FunctionDeclaration string `json:"functionDeclaration"`
		}
		_ = json.Unmarshal(params, &p)
		if p.FunctionDeclaration == pickSourceScript {
			sp.mu.Lock()
			defer sp.mu.Unlock()
			return map[string]any{"result": map[string]any{"type": "object", "value": sp.report}}, nil
		}
		return map[string]any{"result": map[string]any{"type": "object", "value": map[string]any{
			"tag": "button", "text": "Save", "testAttr": "", "testId": "", "cssPath": "main > button", "path": "main > button",
			"html": "<button>Save</button>", "styles": [][]string{{"display", "inline-block"}, {"color", ""}},
		}}}, nil
	})
	s, err := f.m.Session(t.Context(), SessionKey{UserID: userid.MustNew("user-1"), TabID: "tab-source", URL: AboutBlank, WorkingDir: workingDir})
	require.NoError(t, err)
	f.open(s)
	_, err = s.Act(t.Context(), Actor{User: true}, navigate(pageURL), ActionOptions{})
	require.NoError(t, err)
	p := pageOf(t, s, "")
	eventually(t, "the page to commit", func() bool { return p.URL() == pageURL })
	sp.s, sp.p = s, p
	return sp
}

// pick builds a pick whose source reader returns report.
func (sp *sourcePick) pick(t *testing.T, report any) *leapmuxv1.BrowserPick {
	t.Helper()
	sp.mu.Lock()
	sp.report = report
	sp.mu.Unlock()
	pick, err := sp.p.buildPick(t.Context(), sp.p.sessionID, 42)
	require.NoError(t, err)
	return pick
}

// hookLoadedScripts makes Debugger.enable report each script of scripts, a
// URL and its source map URL in pairs, on the page's session, as Chromium
// reports every loaded script before its answer.
func hookLoadedScripts(sp *sourcePick, scripts ...[2]string) {
	sp.f.server.hook("Debugger.enable", func(json.RawMessage) (any, error) {
		for i, script := range scripts {
			sp.f.server.emit(sp.p.sessionID, "Debugger.scriptParsed", map[string]any{
				"scriptId": fmt.Sprintf("script-%d", i), "url": script[0], "sourceMapURL": script[1],
				"startLine": 0, "startColumn": 0, "endLine": 10, "endColumn": 0, "executionContextId": 1, "hash": "h",
			})
		}
		return map[string]any{"debuggerId": "debugger-1"}, nil
	})
}

// sourceWorkingDir makes a working directory whose files hold the lines
// given, and returns its path with every link resolved.
func sourceWorkingDir(t *testing.T, files map[string][]string) string {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	for name, lines := range files {
		path := filepath.Join(root, filepath.FromSlash(name))
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
		require.NoError(t, os.WriteFile(path, []byte(strings.Join(lines, "\n")), 0o600))
	}
	return root
}

// saveBarLines is a component whose button opens on line 5.
var saveBarLines = []string{
	"export function SaveBar() {",
	"  return (",
	"    <div className=\"bar\">",
	"      <span>Ready</span>",
	"      <button type=\"submit\">",
	"        Save",
	"      </button>",
	"    </div>",
	"  )",
	"}",
}

// The Worker checks the location that the page reports against the file on
// disk, and drops a location outside the working directory.
func TestPickSourceChecksTheReportedLocation(t *testing.T) {
	t.Parallel()
	root := sourceWorkingDir(t, map[string][]string{"src/SaveBar.tsx": saveBarLines, "src/Other.tsx": {"export const x = 1", "export const y = 2"}})
	sp := newSourcePick(t, root, "http://localhost:5173/settings")
	abs := filepath.Join(root, "src", "SaveBar.tsx")
	for _, tc := range []struct {
		name   string
		report any
		want   *leapmuxv1.BrowserSourceLocation
	}{
		{
			"a line that opens the tag",
			map[string]any{"file": abs, "line": 5, "column": 7, "component": "SaveBar", "framework": "react"},
			&leapmuxv1.BrowserSourceLocation{Framework: "react", Component: "SaveBar", File: "src/SaveBar.tsx", Line: 5, Column: 7},
		},
		{
			"a stale line moves to the tag, and its column goes",
			map[string]any{"file": "/src/SaveBar.tsx", "line": 9, "column": 3, "component": "SaveBar", "framework": "vue"},
			&leapmuxv1.BrowserSourceLocation{Framework: "vue", Component: "SaveBar", File: "src/SaveBar.tsx", Line: 5},
		},
		{
			"a file that does not hold the element keeps the line, approximate",
			map[string]any{"file": "src/Other.tsx", "line": 2, "column": 4, "framework": "attribute"},
			&leapmuxv1.BrowserSourceLocation{Framework: "attribute", File: "src/Other.tsx", Line: 2, Column: 4, Approximate: true},
		},
		{
			"no line",
			map[string]any{"file": abs, "framework": "svelte"},
			&leapmuxv1.BrowserSourceLocation{Framework: "svelte", File: "src/SaveBar.tsx"},
		},
		{
			"negative numbers from the page",
			map[string]any{"file": abs, "line": -5, "column": -2, "framework": "react"},
			&leapmuxv1.BrowserSourceLocation{Framework: "react", File: "src/SaveBar.tsx"},
		},
		{"a file outside the working directory", map[string]any{"file": "/etc/hosts", "line": 1}, nil},
		{"a path that climbs out", map[string]any{"file": "../SaveBar.tsx", "line": 5}, nil},
		{"a report with no file", map[string]any{"line": 5}, nil},
		{"no report", nil, nil},
	} {
		pick := sp.pick(t, tc.report)
		assert.True(t, proto.Equal(tc.want, pick.GetSource()), "%s: got %v", tc.name, pick.GetSource())
		if tc.want == nil {
			assert.NotContains(t, pick.GetBlock(), "source:", tc.name)
		}
	}
	pick := sp.pick(t, map[string]any{"file": abs, "line": 5, "column": 7, "component": "SaveBar", "framework": "react"})
	assert.Contains(t, pick.GetBlock(), "\nsource: src/SaveBar.tsx:5:7 SaveBar (react)\n")
	require.Len(t, pick.GetStyles(), 1, "a style with no value is left out")
	assert.Equal(t, "display", pick.GetStyles()[0].GetProperty())
}

// Only an app page that the Worker serves, in a tab with a working directory,
// gets its source read.
func TestPickSourceIsReadOnlyOnAnAppPageWithAWorkingDirectory(t *testing.T) {
	t.Parallel()
	root := sourceWorkingDir(t, map[string][]string{"src/SaveBar.tsx": saveBarLines})
	report := map[string]any{"file": filepath.Join(root, "src", "SaveBar.tsx"), "line": 5, "column": 7, "framework": "react"}

	remote := newSourcePick(t, root, "https://example.com/settings")
	assert.Nil(t, remote.pick(t, report).GetSource(), "a page of another site")
	noDir := newSourcePick(t, "", "http://localhost:5173/settings")
	assert.Nil(t, noDir.pick(t, report).GetSource(), "a tab with no working directory")
	for _, sp := range []*sourcePick{remote, noDir} {
		for _, call := range sp.f.server.callLog("Runtime.callFunctionOn") {
			assert.NotContains(t, string(call.params), "__reactFiber$", "the page's source reader never runs")
		}
	}
	app := newSourcePick(t, root, "http://app.localhost:5173/settings")
	assert.NotNil(t, app.pick(t, report).GetSource(), "a name under localhost is an app")
}

// A relative path that two files end with resolves to the one whose reported
// line opens the element's tag, and to none when no file does.
func TestPickSourceConfirmsOneOfTwoFilesWithTheSamePath(t *testing.T) {
	t.Parallel()
	root := sourceWorkingDir(t, map[string][]string{
		"a/src/SaveBar.tsx": {"<button>Save</button>", "x", "x", "x", "x", "x", "x", "x", "x"},
		"b/src/SaveBar.tsx": {"x", "x", "x", "x", "<button>", "Save", "</button>"},
	})
	sp := newSourcePick(t, root, "http://localhost:5173/")
	source := sp.pick(t, map[string]any{"file": "src/SaveBar.tsx", "line": 5, "framework": "attribute"}).GetSource()
	require.NotNil(t, source)
	assert.Equal(t, "b/src/SaveBar.tsx", source.GetFile())
	assert.Equal(t, int32(5), source.GetLine())
	source = sp.pick(t, map[string]any{"file": "src/SaveBar.tsx", "line": 1, "framework": "attribute"}).GetSource()
	require.NotNil(t, source)
	assert.Equal(t, "a/src/SaveBar.tsx", source.GetFile())
	assert.Nil(t, sp.pick(t, map[string]any{"file": "src/SaveBar.tsx", "framework": "attribute"}).GetSource(), "with no line, neither file confirms")
	assert.Nil(t, sp.pick(t, map[string]any{"file": "src/SaveBar.tsx", "line": 7, "framework": "attribute"}).GetSource(), "a line that opens no tag in either file")
}

// saveBarMap maps generated line 3, column 5 (1-based) of a script to line 5,
// column 7 of /src/SaveBar.tsx.
func saveBarMap() string {
	return `{"version":3,"sources":["/src/SaveBar.tsx"],"names":[],"mappings":";;` + vlq(4, 0, 4, 6) + `"}`
}

// A React 19 stack frame maps through the source map of the exact script that
// ran. The debugger that reads the script's map skips every pause and stops
// again, and the map stays cached until the next navigation.
func TestPickSourceMapsAReact19StackFrameThroughTheScriptsSourceMap(t *testing.T) {
	t.Parallel()
	root := sourceWorkingDir(t, map[string][]string{"src/SaveBar.tsx": saveBarLines})
	sp := newSourcePick(t, root, "http://localhost:5173/")
	scriptURL := "http://localhost:5173/src/SaveBar.tsx?t=1"
	hookLoadedScripts(sp,
		[2]string{"http://localhost:5173/src/main.tsx", ""},
		[2]string{scriptURL, "data:application/json;base64," + base64.StdEncoding.EncodeToString([]byte(saveBarMap()))},
	)
	frame := map[string]any{"url": scriptURL, "line": 3, "column": 5, "component": "SaveBar", "framework": "react"}
	want := &leapmuxv1.BrowserSourceLocation{Framework: "react", Component: "SaveBar", File: "src/SaveBar.tsx", Line: 5, Column: 7}

	assert.True(t, proto.Equal(want, sp.pick(t, frame).GetSource()), "the frame maps to the component's line")
	assert.Equal(t, 1, sp.f.server.called("Debugger.enable"))
	skips := sp.f.server.callLog("Debugger.setSkipAllPauses")
	require.Len(t, skips, 1)
	assert.JSONEq(t, `{"skip":true}`, string(skips[0].params), "a debugger statement never stops the page")
	eventually(t, "the debugger to stop", func() bool { return sp.f.server.called("Debugger.disable") == 1 })

	assert.True(t, proto.Equal(want, sp.pick(t, frame).GetSource()))
	assert.Equal(t, 1, sp.f.server.called("Debugger.enable"), "the second pick reuses the decoded map")

	_, err := sp.s.Act(t.Context(), Actor{User: true}, navigate("http://localhost:5173/"), ActionOptions{})
	require.NoError(t, err)
	eventually(t, "the navigation to drop the maps", func() bool {
		sp.s.sourceMaps.mu.Lock()
		defer sp.s.sourceMaps.mu.Unlock()
		return len(sp.s.sourceMaps.byURL) == 0
	})
	assert.True(t, proto.Equal(want, sp.pick(t, frame).GetSource()))
	assert.Equal(t, 2, sp.f.server.called("Debugger.enable"), "a new document reads its script's map again")
}

// A stack frame of a script that no loaded script matches, or one that the
// map does not cover, has no source, and the failed map is not read again.
func TestPickSourceOfAFrameThatNoMapCoversIsNone(t *testing.T) {
	t.Parallel()
	root := sourceWorkingDir(t, map[string][]string{"src/SaveBar.tsx": saveBarLines})
	sp := newSourcePick(t, root, "http://localhost:5173/")
	mapped := "http://localhost:5173/src/SaveBar.tsx?t=1"
	hookLoadedScripts(sp,
		[2]string{mapped, "data:application/json;base64," + base64.StdEncoding.EncodeToString([]byte(saveBarMap()))},
		[2]string{"http://localhost:5173/src/plain.js", ""},
	)
	gone := map[string]any{"url": "http://localhost:5173/src/SaveBar.tsx?t=0", "line": 3, "column": 5, "framework": "react"}
	assert.Nil(t, sp.pick(t, gone).GetSource(), "no loaded script has the frame's URL")
	assert.Nil(t, sp.pick(t, gone).GetSource())
	assert.Equal(t, 1, sp.f.server.called("Debugger.enable"), "a script whose map failed is not read again")
	eventually(t, "the debugger to stop", func() bool { return sp.f.server.called("Debugger.disable") == 1 })

	plain := map[string]any{"url": "http://localhost:5173/src/plain.js", "line": 3, "column": 5, "framework": "react"}
	assert.Nil(t, sp.pick(t, plain).GetSource(), "a script with no source map")
	uncovered := map[string]any{"url": mapped, "line": 1, "column": 1, "framework": "react"}
	assert.Nil(t, sp.pick(t, uncovered).GetSource(), "a position that the map does not cover")
}

// A source map at its own URL is fetched through the session's egress proxy,
// as the page would reach it, and a map that does not come back whole is no
// source.
func TestPickSourceFetchesAnExternalSourceMapThroughTheEgressProxy(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/SaveBar.tsx.map":
			_, _ = io.WriteString(w, saveBarMap())
		case "/refused.map":
			// A valid map with an error status: the status alone refuses it.
			w.WriteHeader(http.StatusGone)
			_, _ = io.WriteString(w, saveBarMap())
		case "/huge.map":
			_, _ = w.Write(make([]byte, maxSourceMapBytes+1))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	_, port, err := net.SplitHostPort(srv.Listener.Addr().String())
	require.NoError(t, err)
	mapBase := "http://localhost:" + port
	root := sourceWorkingDir(t, map[string][]string{"src/SaveBar.tsx": saveBarLines})
	sp := newSourcePick(t, root, "http://localhost:5173/")
	script := func(name string) string { return "http://localhost:5173/src/SaveBar.tsx?t=" + name }
	hookLoadedScripts(sp,
		[2]string{script("ok"), mapBase + "/SaveBar.tsx.map"},
		[2]string{script("missing"), mapBase + "/missing.map"},
		[2]string{script("refused"), mapBase + "/refused.map"},
		[2]string{script("huge"), mapBase + "/huge.map"},
	)
	var mu sync.Mutex
	var seen []string
	sp.s.Proxy().Observe(func(host string, port uint16) {
		mu.Lock()
		seen = append(seen, net.JoinHostPort(host, strconv.Itoa(int(port))))
		mu.Unlock()
	})
	frame := func(name string) map[string]any {
		return map[string]any{"url": script(name), "line": 3, "column": 5, "framework": "react"}
	}

	source := sp.pick(t, frame("ok")).GetSource()
	require.NotNil(t, source)
	assert.Equal(t, "src/SaveBar.tsx", source.GetFile())
	assert.Equal(t, int32(5), source.GetLine())
	mu.Lock()
	assert.Contains(t, seen, "localhost:"+port, "the fetch went through the session's proxy")
	mu.Unlock()
	assert.Nil(t, sp.pick(t, frame("missing")).GetSource(), "a map that the server does not have")
	assert.Nil(t, sp.pick(t, frame("refused")).GetSource(), "a map whose answer is not 200 OK")
	assert.Nil(t, sp.pick(t, frame("huge")).GetSource(), "a map over 5 MB")
}

// A fetch through a session that closed fails before it dials.
func TestFetchThroughProxyOfAClosedSessionFails(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-fetch-closed", "")
	_, err := s.fetchThroughProxy(t.Context(), "http://localhost:1/x.map")
	require.ErrorIs(t, err, errSessionClosed, "a session that never opened has no proxy")
	f.open(s)
	f.m.CloseSession(s.UserID(), "tab-fetch-closed")
	_, err = s.fetchThroughProxy(t.Context(), "http://localhost:1/x.map")
	require.ErrorIs(t, err, errSessionClosed)
}

func TestPickByID(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-pick-by-id", "")
	s.mu.Lock()
	s.publishPickLocked(&leapmuxv1.BrowserPick{
		PickId:  "pick-1",
		PageId:  "p1",
		Url:     "http://localhost:5173/settings?token=abc",
		Role:    "button",
		Name:    "Save",
		CropPng: []byte{0x89, 'P', 'N', 'G'},
	})
	s.mu.Unlock()

	got, err := s.PickByID("pick-1")
	require.NoError(t, err)
	assert.Equal(t, "pick-1", got.GetPickId())
	assert.Equal(t, []byte{0x89, 'P', 'N', 'G'}, got.GetCropPng())
	assert.Zero(t, f.server.called("Target.createBrowserContext"), "PickByID must not call EnsureOpen")

	// PickByID must not advance any caller's unread pick cursor.
	unread, err := s.Picks("agent-1", &leapmuxv1.BrowserPicksQuery{})
	require.NoError(t, err)
	assert.Len(t, unread.GetPicks(), 1)

	var notFound *NotFoundError
	_, err = s.PickByID("pick-missing")
	require.ErrorAs(t, err, &notFound)
}

func TestPicksByIDDoesNotAdvanceUnreadCursor(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-picks-by-id", "")
	s.mu.Lock()
	s.publishPickLocked(&leapmuxv1.BrowserPick{PickId: "pick-1", PageId: "p1", Role: "button", Name: "First"})
	s.publishPickLocked(&leapmuxv1.BrowserPick{PickId: "pick-2", PageId: "p1", Role: "button", Name: "Second"})
	s.mu.Unlock()

	got, err := s.Picks("agent-1", &leapmuxv1.BrowserPicksQuery{PickId: "pick-2"})
	require.NoError(t, err)
	require.Len(t, got.GetPicks(), 1)
	assert.Equal(t, "pick-2", got.GetPicks()[0].GetPickId())
	assert.False(t, got.GetTruncated())

	missing, err := s.Picks("agent-1", &leapmuxv1.BrowserPicksQuery{PickId: "pick-missing"})
	require.NoError(t, err)
	assert.Empty(t, missing.GetPicks())

	// Neither targeted pick_id query may advance agent-1's unread cursor.
	unread, err := s.Picks("agent-1", &leapmuxv1.BrowserPicksQuery{})
	require.NoError(t, err)
	require.Len(t, unread.GetPicks(), 2)
	assert.Equal(t, "pick-1", unread.GetPicks()[0].GetPickId())
	assert.Equal(t, "pick-2", unread.GetPicks()[1].GetPickId())
}

func TestPickOfAnElementInScaledNestedOOPIF(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	hookPickAnswers(f)
	f.server.hook("DOM.getFrameOwner", func(params json.RawMessage) (any, error) {
		var p struct {
			FrameID string `json:"frameId"`
		}
		_ = json.Unmarshal(params, &p)
		switch p.FrameID {
		case "outer-frame":
			return map[string]any{"backendNodeId": 70, "nodeId": 0}, nil
		case "inner-frame":
			return map[string]any{"backendNodeId": 71, "nodeId": 0}, nil
		default:
			return nil, errors.New("unknown frame")
		}
	})
	f.server.hook("DOM.getBoxModel", func(params json.RawMessage) (any, error) {
		var p struct {
			BackendNodeID int64 `json:"backendNodeId"`
		}
		_ = json.Unmarshal(params, &p)
		switch p.BackendNodeID {
		case 70:
			// Outer OOPIF at (100, 200), scaled 2x (CSS 200x100 rendered as 400x200).
			quad := []float64{100, 200, 500, 200, 500, 400, 100, 400}
			return map[string]any{"model": map[string]any{"content": quad, "padding": quad, "border": quad, "margin": quad, "width": 200, "height": 100}}, nil
		case 71:
			// Inner OOPIF inside outer at (10, 20), unscaled (100x50).
			quad := []float64{10, 20, 110, 20, 110, 70, 10, 70}
			return map[string]any{"model": map[string]any{"content": quad, "padding": quad, "border": quad, "margin": quad, "width": 100, "height": 50}}, nil
		default:
			// Element inside inner OOPIF at (5, 10) size 20x15.
			// In outer: (15, 30) size 20x15. In page (scaled 2x + (100, 200)): (130, 260) size 40x30.
			quad := []float64{5, 10, 25, 10, 25, 25, 5, 25}
			return map[string]any{"model": map[string]any{"content": quad, "padding": quad, "border": quad, "margin": quad, "width": 20, "height": 15}}, nil
		}
	})
	s := f.session("tab-pick-nested-scaled", "")
	f.open(s)
	p1 := pageOf(t, s, "p1")
	f.server.emit(p1.sessionID, "Target.attachedToTarget", map[string]any{
		"sessionId": "outer-session",
		"targetInfo": map[string]any{
			"targetId": "outer-frame", "type": "iframe", "url": "https://outer.example/",
			"attached": true, "browserContextId": contextOf(s),
		},
		"waitingForDebugger": false,
	})
	eventually(t, "outer frame attach", func() bool { return childSessionOfFrame(p1, "outer-frame") == "outer-session" })
	f.server.emit("outer-session", "Target.attachedToTarget", map[string]any{
		"sessionId": "inner-session",
		"targetInfo": map[string]any{
			"targetId": "inner-frame", "type": "iframe", "url": "https://inner.example/",
			"attached": true, "browserContextId": contextOf(s),
		},
		"waitingForDebugger": false,
	})
	eventually(t, "inner frame attach", func() bool { return childSessionOfFrame(p1, "inner-frame") == "inner-session" })
	f.server.emit("outer-session", "Page.frameNavigated", map[string]any{"frame": map[string]any{
		"id": "outer-frame", "parentId": "frame-1", "loaderId": "l2", "url": "https://outer.example/", "securityOrigin": "https://outer.example", "mimeType": "text/html",
	}})
	f.server.emit("inner-session", "Page.frameNavigated", map[string]any{"frame": map[string]any{
		"id": "inner-frame", "parentId": "outer-frame", "loaderId": "l3", "url": "https://inner.example/", "securityOrigin": "https://inner.example", "mimeType": "text/html",
	}})
	picks, unsubscribe := s.SubscribePicks()
	defer unsubscribe()
	require.NoError(t, s.SetPicker(t.Context(), true, "act-nested"))
	f.server.emit("inner-session", "Overlay.inspectNodeRequested", map[string]any{"backendNodeId": 99})
	pick := waitPick(t, picks)
	assert.Equal(t, &leapmuxv1.BrowserRect{X: 130, Y: 260, Width: 40, Height: 30}, pick.GetBox())
}

func TestPickerPointerSkipsHitTestWithoutChildren(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-pick-no-children", "")
	f.open(s)
	p1 := pageOf(t, s, "p1")
	require.NoError(t, s.SetPicker(t.Context(), true, "act-fast-hover"))
	p1.pickerPointer(t.Context(), "viewer-1", point{x: 100, y: 200})
	assert.Zero(t, f.server.called("DOM.getNodeForLocation"), "no child frames means no hit-test RPC")
	assert.Zero(t, f.server.called("DOM.describeNode"))
}

func TestPickSourceClampsLineAndColumnToInt32AndReleasesRemoteObjects(t *testing.T) {
	t.Parallel()
	assert.Equal(t, int32(0), clampInt32(-5))
	assert.Equal(t, int32(0), clampInt32(0))
	assert.Equal(t, int32(42), clampInt32(42))
	assert.Equal(t, int32(math.MaxInt32), clampInt32(math.MaxInt32))
	assert.Equal(t, int32(math.MaxInt32), clampInt32(math.MaxInt))

	root := sourceWorkingDir(t, map[string][]string{"src/Other.tsx": {"export const x = 1"}})
	sp := newSourcePick(t, root, "http://localhost:5173/")
	pick := sp.pick(t, map[string]any{
		"file": "src/Other.tsx", "line": math.MaxInt, "column": math.MaxInt, "framework": "react",
	})
	require.NotNil(t, pick.GetSource())
	assert.Equal(t, int32(math.MaxInt32), pick.GetSource().GetLine())
	assert.Equal(t, int32(math.MaxInt32), pick.GetSource().GetColumn())
	assert.GreaterOrEqual(t, sp.f.server.called("Runtime.releaseObject"), 2, "both buildPick and pickSource release resolved remote objects")
}

func TestScriptSourceMapURLCachesAllParsedScriptsAndDisablesOnError(t *testing.T) {
	t.Parallel()
	root := sourceWorkingDir(t, map[string][]string{"src/SaveBar.tsx": saveBarLines})
	sp := newSourcePick(t, root, "http://localhost:5173/")
	mapURL := "data:application/json;base64," + base64.StdEncoding.EncodeToString([]byte(saveBarMap()))
	scriptA := "http://localhost:5173/src/A.tsx?t=1"
	scriptB := "http://localhost:5173/src/B.tsx?t=1"
	hookLoadedScripts(sp, [2]string{scriptA, mapURL}, [2]string{scriptB, mapURL})

	// Two picks across different scripts reuse the scriptURL -> sourceMapURL
	// map populated by a single Debugger.enable pass.
	assert.NotNil(t, sp.pick(t, map[string]any{"url": scriptA, "line": 3, "column": 5, "framework": "react"}).GetSource())
	assert.NotNil(t, sp.pick(t, map[string]any{"url": scriptB, "line": 3, "column": 5, "framework": "react"}).GetSource())
	assert.Equal(t, 1, sp.f.server.called("Debugger.enable"), "second script reuses cached scriptParsed URLs")
	assert.Equal(t, 1, sp.f.server.called("Debugger.disable"))

	// A navigation resets the scriptURL cache, and a failed Debugger.enable still disables.
	p1 := pageOf(t, sp.s, "p1")
	sp.s.sourceMaps.reset()
	sp.f.server.hook("Debugger.enable", func(json.RawMessage) (any, error) {
		return nil, errors.New("debugger unavailable")
	})
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	// StartContext rejects an already-canceled context without calling Debugger.disable.
	_, err := p1.scriptSourceMapURL(ctx, p1.sessionID, scriptA)
	require.ErrorIs(t, err, context.Canceled)
	assert.Equal(t, 1, sp.f.server.called("Debugger.disable"), "Debugger.disable does not run when StartContext fails")

	// With a live context, an error from enable.Wait still runs Debugger.disable.
	_, err = p1.scriptSourceMapURL(t.Context(), p1.sessionID, scriptA)
	require.Error(t, err)
	assert.Equal(t, 2, sp.f.server.called("Debugger.disable"), "Debugger.disable still runs after Debugger.enable error")
}

func TestScriptSourceMapURLPreservesNonEmptyMapURLOnDuplicateEvent(t *testing.T) {
	t.Parallel()
	root := sourceWorkingDir(t, map[string][]string{"src/SaveBar.tsx": saveBarLines})
	sp := newSourcePick(t, root, "http://localhost:5173/")
	mapURL := "data:application/json;base64," + base64.StdEncoding.EncodeToString([]byte(saveBarMap()))
	scriptA := "http://localhost:5173/src/A.tsx?t=1"
	p1 := pageOf(t, sp.s, "p1")
	sp.f.server.hook("Debugger.enable", func(json.RawMessage) (any, error) {
		sp.f.server.emit(p1.sessionID, "Debugger.scriptParsed", map[string]any{
			"scriptId": "1", "url": scriptA, "sourceMapURL": mapURL,
		})
		sp.f.server.emit(p1.sessionID, "Debugger.scriptParsed", map[string]any{
			"scriptId": "2", "url": scriptA, "sourceMapURL": "",
		})
		return map[string]any{"debuggerId": "dbg-1"}, nil
	})
	got, err := p1.scriptSourceMapURL(t.Context(), p1.sessionID, scriptA)
	require.NoError(t, err)
	assert.Equal(t, mapURL, got, "a duplicate Debugger.scriptParsed with empty sourceMapURL must not overwrite a non-empty one")
}

func TestScriptSourceMapURLFailsImmediatelyOnOpenDialog(t *testing.T) {
	t.Parallel()
	root := sourceWorkingDir(t, map[string][]string{"src/SaveBar.tsx": saveBarLines})
	sp := newSourcePick(t, root, "http://localhost:5173/")
	p1 := pageOf(t, sp.s, "p1")
	sp.f.server.emit(p1.sessionID, "Page.javascriptDialogOpening", map[string]any{"type": "alert", "message": "blocked"})
	eventually(t, "dialog active", func() bool { return p1.Dialog() != nil })

	// Hook Debugger.enable to block forever if called, proving dialogSignal aborts before/during Wait.
	blocked := make(chan struct{})
	defer close(blocked)
	sp.f.server.hook("Debugger.enable", func(json.RawMessage) (any, error) {
		<-blocked
		return map[string]any{"debuggerId": "dbg-1"}, nil
	})
	ctx, cancel := context.WithTimeout(t.Context(), 500*time.Millisecond)
	defer cancel()
	_, err := p1.scriptSourceMapURL(ctx, p1.sessionID, "http://localhost:5173/src/A.tsx")
	require.ErrorIs(t, err, errDialogOpen)
}

func TestFetchThroughProxyRefusesRedirectToNonAppHost(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-pick-redirect", "")
	f.open(s)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "https://external.example/stolen.map", http.StatusFound)
	}))
	defer srv.Close()
	_, err := s.fetchThroughProxy(t.Context(), srv.URL+"/app.js.map")
	require.Error(t, err)
	assert.ErrorContains(t, err, "redirect")
}

func TestPickLocatorDoesNotHTMLEscapeCSSSpecialChars(t *testing.T) {
	t.Parallel()
	got := pickLocator(pickInfo{TestAttr: "data-testid", TestID: "a&b<c>d"}, "button", "Save & Close")
	assert.Equal(t, `css=[data-testid="a&b<c>d"]`, got)

	gotRole := pickLocator(pickInfo{}, "button", "Save & <Close>")
	assert.Equal(t, `role=button[name="Save & <Close>"]`, gotRole)
}

func TestCropPNGSubtractsClippedNegativeMargin(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	hookPickAnswers(f)
	var mu sync.Mutex
	var clips []map[string]float64
	f.server.hook("Page.captureScreenshot", func(params json.RawMessage) (any, error) {
		var p struct {
			Clip map[string]float64 `json:"clip"`
		}
		_ = json.Unmarshal(params, &p)
		mu.Lock()
		clips = append(clips, p.Clip)
		mu.Unlock()
		return map[string]any{"data": base64.StdEncoding.EncodeToString([]byte("png"))}, nil
	})
	s := f.session("tab-pick-crop-clip", "")
	f.open(s)
	p := pageOf(t, s, "")

	assert.Equal(t, []byte("png"), p.cropPNG(t.Context(), &leapmuxv1.BrowserRect{X: 0, Y: 0, Width: 100, Height: 100}))
	mu.Lock()
	require.Len(t, clips, 1)
	assert.Equal(t, map[string]float64{"x": 0, "y": 0, "width": 108, "height": 108, "scale": 1}, clips[0])
	mu.Unlock()

	assert.Nil(t, p.cropPNG(t.Context(), &leapmuxv1.BrowserRect{X: -200, Y: 10, Width: 100, Height: 40}), "off-screen box past negative margin must not capture at x=0")
	mu.Lock()
	assert.Len(t, clips, 1, "off-screen box must not invoke captureScreenshot")
	mu.Unlock()
}

func TestCropPNGStaysWithinViewportToPreserveFixedLayout(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	hookPickAnswers(f)
	var mu sync.Mutex
	var beyondViewport []bool
	f.server.hook("Page.captureScreenshot", func(params json.RawMessage) (any, error) {
		var p struct {
			CaptureBeyondViewport bool `json:"captureBeyondViewport"`
		}
		_ = json.Unmarshal(params, &p)
		mu.Lock()
		beyondViewport = append(beyondViewport, p.CaptureBeyondViewport)
		mu.Unlock()
		return map[string]any{"data": base64.StdEncoding.EncodeToString([]byte("png"))}, nil
	})
	s := f.session("tab-pick-within-viewport", "")
	f.open(s)
	p := pageOf(t, s, "")

	assert.Equal(t, []byte("png"), p.cropPNG(t.Context(), &leapmuxv1.BrowserRect{X: 600, Y: 540, Width: 96, Height: 36}))
	mu.Lock()
	require.Len(t, beyondViewport, 1)
	assert.False(t, beyondViewport[0], "cropPNG must not set captureBeyondViewport, which hides scrollbars and shifts position:fixed right-aligned elements")
	mu.Unlock()
}

func TestPickerPointerSkipsHitTestForNonIframeChildren(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-pick-worker-child", "")
	f.open(s)
	p1 := pageOf(t, s, "p1")
	require.NoError(t, s.SetPicker(t.Context(), true, "activation-1"))
	f.server.emit(p1.sessionID, "Target.attachedToTarget", attachChildEvent(s, "worker-1", "worker", false))
	eventually(t, "worker child attached", func() bool { return len(ChildKindsForTest(s, "p1")) == 1 })

	p1.pickerPointer(t.Context(), "viewer-1", point{x: 50, y: 60})
	assert.Zero(t, f.server.called("DOM.getNodeForLocation"), "non-iframe worker children must not trigger hit-test RPCs on mousemove")
}

func TestPickerDoesNotHoldActionLockDuringBuildPick(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	hookPickAnswers(f)
	s := f.session("tab-pick-no-action-lock", "agent-tab")
	f.open(s)
	p := pageOf(t, s, "p1")
	started, proceed := make(chan struct{}), make(chan struct{})
	release := sync.OnceFunc(func() { close(proceed) })
	defer release()
	f.server.hook("Page.captureScreenshot", func(json.RawMessage) (any, error) {
		close(started)
		<-proceed
		return map[string]any{"data": base64.StdEncoding.EncodeToString([]byte("png"))}, nil
	})
	require.NoError(t, s.SetPicker(t.Context(), true, "activation-1"))
	emitInspect(f, p)
	testutil.Receive(t, started, "buildPick screenshot to start")

	locked := s.actionMu.TryLock()
	if locked {
		s.actionMu.Unlock()
	}
	assert.True(t, locked, "actionMu must not be held during buildPick I/O")
	release()
}

func TestPickerPointerClearHighlightSerializesWithSetPickerFalse(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	modes := recordInspectModes(f)
	s := f.session("tab-pick-highlight-race", "")
	f.open(s)
	p1 := pageOf(t, s, "p1")
	require.NoError(t, s.SetPicker(t.Context(), true, "activation-1"))

	// Record an initial highlighted session so pickerPointerLeave has work to clear.
	p1.pickerPointer(t.Context(), "viewer-1", point{x: 10, y: 10})

	// Race SetPicker(false) against pickerPointerLeave; Overlay.disable must always be final.
	stopDone := make(chan error, 1)
	leaveDone := make(chan struct{})
	go func() {
		stopDone <- s.SetPicker(t.Context(), false, "activation-1")
	}()
	go func() {
		s.pickerPointerLeave(t.Context(), "viewer-1", "activation-1")
		close(leaveDone)
	}()
	require.NoError(t, testutil.Receive(t, stopDone, "SetPicker(false) to finish"))
	testutil.Receive(t, leaveDone, "pickerPointerLeave to finish")
	assert.Equal(t, "disabled", modes.last(), "Overlay.disable must not be followed by a stale searchForNode")
}

func TestPickerPointerAddsScrollOffsetToHitTest(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-pick-scroll-hit", "")
	f.open(s)
	p1 := pageOf(t, s, "p1")
	f.server.emit(p1.sessionID, "Target.attachedToTarget", attachChildEvent(s, "frame-session", "iframe", false))
	eventually(t, "iframe attached", func() bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		return p1.children["frame-session"] != nil
	})
	f.server.hook("Page.getLayoutMetrics", func(json.RawMessage) (any, error) {
		return layoutMetricsAnswer(40, 250, 800, 600, 1200, 2000), nil
	})
	var gotX, gotY int64
	f.server.hook("DOM.getNodeForLocation", func(raw json.RawMessage) (any, error) {
		var p struct {
			X int64 `json:"x"`
			Y int64 `json:"y"`
		}
		require.NoError(t, json.Unmarshal(raw, &p))
		gotX, gotY = p.X, p.Y
		return map[string]any{"backendNodeId": 10}, nil
	})
	require.NoError(t, s.SetPicker(t.Context(), true, "activation-scroll"))
	p1.pickerPointer(t.Context(), "viewer-1", point{x: 100, y: 120})
	assert.Equal(t, int64(140), gotX, "pickerPointer must add CSSLayoutViewport.PageX")
	assert.Equal(t, int64(370), gotY, "pickerPointer must add CSSLayoutViewport.PageY")
}

func TestBuildPickSanitizesOfflineDocumentURL(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	hookPickAnswers(f)
	s := f.session("tab-pick-offline-doc", "")
	f.open(s)
	p1 := pageOf(t, s, "p1")
	s.mu.Lock()
	p1.url = DocumentURL("doc-secret123")
	s.mu.Unlock()

	pick, err := p1.buildPick(t.Context(), p1.sessionID, 42)
	require.NoError(t, err)
	assert.Empty(t, pick.GetUrl(), "offline document synthetic URL must not leak into BrowserPick.Url")
	assert.NotContains(t, pick.GetBlock(), "doc.leapmux.invalid", "offline document synthetic host must not leak into BrowserPick.Block")
}

// Switching active pages while the picker holds temporary user control stops
// the picker on the departing page, clears PickerActivationId, and returns
// control to the agent.
func TestSwitchActivePageStopsPickerAndRestoresAgentControl(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-pick-switch-page", "agent-tab")
	f.open(s)
	p1 := pageOf(t, s, "p1")
	p2, err := s.openPage(t.Context(), AboutBlank, false)
	require.NoError(t, err)

	s.SetController(leapmuxv1.BrowserController_BROWSER_CONTROLLER_AGENT)
	require.Equal(t, leapmuxv1.BrowserController_BROWSER_CONTROLLER_AGENT, s.State().GetController())

	require.NoError(t, s.SetPicker(t.Context(), true, "act-switch"))
	assert.Equal(t, "act-switch", s.State().GetPickerActivationId())
	assert.Equal(t, leapmuxv1.BrowserController_BROWSER_CONTROLLER_USER, s.State().GetController())

	disableBefore := f.server.called("Overlay.disable")
	require.NoError(t, s.selectPage(p2.id))
	assert.Equal(t, p2.id, s.ActivePageID())
	assert.Empty(t, s.State().GetPickerActivationId())
	eventually(t, "Overlay.disable on departing page and restored agent control", func() bool {
		calls := f.server.callLog("Overlay.disable")
		return len(calls) > disableBefore &&
			calls[len(calls)-1].sessionID == p1.sessionID &&
			s.State().GetController() == leapmuxv1.BrowserController_BROWSER_CONTROLLER_AGENT
	})
}

// pickerPointer skips readIframePlacement for a 1-level OOPIF (zero extra round
// trips) and descends recursively through nested OOPIFs using frame placement
// coordinate translation.
func TestPickerPointerDescendsNestedOOPIFsAndSkipsPlacementForSingleLevel(t *testing.T) {
	t.Parallel()
	t.Run("single-level OOPIF makes no placement round trips", func(t *testing.T) {
		t.Parallel()
		f := newSessionFixture(t, nil)
		s := f.session("tab-pick-1lvl", "")
		f.open(s)
		p1 := pageOf(t, s, "p1")
		f.server.emit(p1.sessionID, "Target.attachedToTarget", map[string]any{
			"sessionId": "outer-session",
			"targetInfo": map[string]any{
				"targetId": "outer-frame", "type": "iframe", "url": "https://outer.example/",
				"attached": true, "browserContextId": contextOf(s),
			},
			"waitingForDebugger": false,
		})
		eventually(t, "outer frame attach", func() bool { return childSessionOfFrame(p1, "outer-frame") == "outer-session" })
		f.server.hook("DOM.getNodeForLocation", func(json.RawMessage) (any, error) {
			return map[string]any{"backendNodeId": 11, "frameId": "frame-1"}, nil
		})
		f.server.hook("DOM.describeNode", func(json.RawMessage) (any, error) {
			return map[string]any{"node": map[string]any{
				"nodeId": 0, "backendNodeId": 11, "nodeType": 1, "nodeName": "IFRAME", "localName": "iframe", "frameId": "outer-frame",
			}}, nil
		})
		require.NoError(t, s.SetPicker(t.Context(), true, "act-1lvl"))
		p1.pickerPointer(t.Context(), "viewer-1", point{x: 150, y: 120})
		assert.Zero(t, f.server.called("DOM.getFrameOwner"), "leaf OOPIF must not query frame owner")
		assert.Zero(t, f.server.called("DOM.getBoxModel"), "leaf OOPIF must not query box model")
		s.mu.Lock()
		gotSession := s.picker.highlightedSessionID
		s.mu.Unlock()
		assert.Equal(t, "outer-session", gotSession)
	})

	t.Run("two-level nested OOPIF translates coordinates and highlights inner session", func(t *testing.T) {
		t.Parallel()
		f := newSessionFixture(t, nil)
		s := f.session("tab-pick-2lvl", "")
		f.open(s)
		p1 := pageOf(t, s, "p1")
		f.server.emit(p1.sessionID, "Target.attachedToTarget", map[string]any{
			"sessionId": "outer-session",
			"targetInfo": map[string]any{
				"targetId": "outer-frame", "type": "iframe", "url": "https://outer.example/",
				"attached": true, "browserContextId": contextOf(s),
			},
			"waitingForDebugger": false,
		})
		eventually(t, "outer frame attach", func() bool { return childSessionOfFrame(p1, "outer-frame") == "outer-session" })
		f.server.emit("outer-session", "Target.attachedToTarget", map[string]any{
			"sessionId": "inner-session",
			"targetInfo": map[string]any{
				"targetId": "inner-frame", "type": "iframe", "url": "https://inner.example/",
				"attached": true, "browserContextId": contextOf(s),
			},
			"waitingForDebugger": false,
		})
		eventually(t, "inner frame attach", func() bool { return childSessionOfFrame(p1, "inner-frame") == "inner-session" })

		f.server.hook("Page.getLayoutMetrics", func(json.RawMessage) (any, error) {
			return layoutMetricsAnswer(0, 0, 1280, 800, 1280, 800), nil
		})
		f.server.hook("DOM.getFrameOwner", func(raw json.RawMessage) (any, error) {
			var p struct {
				FrameID string `json:"frameId"`
			}
			_ = json.Unmarshal(raw, &p)
			if p.FrameID == "outer-frame" {
				return map[string]any{"backendNodeId": 100}, nil
			}
			return nil, errors.New("unexpected frame owner query")
		})
		f.server.hook("DOM.getBoxModel", func(json.RawMessage) (any, error) {
			// Outer iframe sits at (100, 50) with size 400x300.
			quad := []float64{100, 50, 500, 50, 500, 350, 100, 350}
			return map[string]any{"model": map[string]any{
				"content": quad, "padding": quad, "border": quad, "margin": quad, "width": 400, "height": 300,
			}}, nil
		})
		var mu sync.Mutex
		var outerHit point
		f.server.hook("DOM.getNodeForLocation", func(raw json.RawMessage) (any, error) {
			calls := f.server.callLog("DOM.getNodeForLocation")
			sess := calls[len(calls)-1].sessionID
			var p struct {
				X int64 `json:"x"`
				Y int64 `json:"y"`
			}
			_ = json.Unmarshal(raw, &p)
			if sess == p1.sessionID {
				return map[string]any{"backendNodeId": 100, "frameId": "frame-1"}, nil
			}
			mu.Lock()
			outerHit = point{x: float64(p.X), y: float64(p.Y)}
			mu.Unlock()
			return map[string]any{"backendNodeId": 200, "frameId": "outer-frame"}, nil
		})
		f.server.hook("DOM.describeNode", func(raw json.RawMessage) (any, error) {
			var p struct {
				BackendNodeID int64 `json:"backendNodeId"`
			}
			_ = json.Unmarshal(raw, &p)
			if p.BackendNodeID == 100 {
				return map[string]any{"node": map[string]any{
					"nodeId": 0, "backendNodeId": 100, "nodeType": 1, "nodeName": "IFRAME", "localName": "iframe", "frameId": "outer-frame",
				}}, nil
			}
			return map[string]any{"node": map[string]any{
				"nodeId": 0, "backendNodeId": 200, "nodeType": 1, "nodeName": "IFRAME", "localName": "iframe", "frameId": "inner-frame",
			}}, nil
		})

		require.NoError(t, s.SetPicker(t.Context(), true, "act-2lvl"))
		p1.pickerPointer(t.Context(), "viewer-1", point{x: 160, y: 120})
		mu.Lock()
		gotOuterHit := outerHit
		mu.Unlock()
		assert.Equal(t, point{x: 60, y: 70}, gotOuterHit, "point must be translated into outer-session coordinates")
		s.mu.Lock()
		gotSession := s.picker.highlightedSessionID
		s.mu.Unlock()
		assert.Equal(t, "inner-session", gotSession, "picker must descend into inner OOPIF")
	})
}

func TestBuildPickResolvesSourceBeforeCropCapture(t *testing.T) {
	t.Parallel()
	root := sourceWorkingDir(t, map[string][]string{
		"src/Button.svelte": {"<script></script>", "<button>Save</button>"},
	})
	sp := newSourcePick(t, root, "http://localhost:5173/svelte.html")
	sp.mu.Lock()
	sp.report = map[string]any{
		"file": "src/Button.svelte", "line": 2, "column": 1, "component": "Button", "framework": "svelte",
	}
	sp.mu.Unlock()

	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	var captureCalled bool
	// Simulate a slow Page.captureScreenshot exhausting pickTimeout: once
	// cropPNG runs out of budget, pickSource must already have completed so
	// the pick still reports its framework source.
	sp.f.server.hook("Page.captureScreenshot", func(json.RawMessage) (any, error) {
		captureCalled = true
		cancel()
		return nil, context.DeadlineExceeded
	})

	pick, err := sp.p.buildPick(ctx, sp.p.sessionID, 42)
	require.NoError(t, err)
	assert.True(t, captureCalled, "Page.captureScreenshot must have been invoked")
	require.NotNil(t, pick.GetSource(), "a timed-out crop capture must not starve framework source extraction")
	assert.Equal(t, "src/Button.svelte", pick.GetSource().GetFile())
	assert.Equal(t, "svelte", pick.GetSource().GetFramework())
}
