package browser

import (
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/chromedp/cdproto/cdp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// focusLevel is one document on the way of the page's focus: what has the
// focus in it.
type focusLevel struct {
	// none is a document where no element has the focus.
	none bool
	// password and frame are what keyTargetFn reports for the focused
	// element: a password field, or the owner of a frame.
	password, frame bool
	// noDocument is a frame owner whose frame has no document yet.
	noDocument bool
	// throws makes the read of the focus throw.
	throws bool
}

// passwordFocus answers the reads of followFocus on the fake from levels.
// Level 0 is the main frame "frame-1"; the owner at level k leads into the
// frame "level-<k+1>". LeapMux's world of level k is the context 500+k. A
// frame named "no-world" takes no world.
type passwordFocus struct {
	mu     sync.Mutex
	levels []focusLevel
	// contexts lists the context of each read of the focus, in order.
	contexts []int
}

func scriptPasswordFocus(f *sessionFixture, levels ...focusLevel) *passwordFocus {
	pf := &passwordFocus{levels: levels}
	f.server.hook("Page.createIsolatedWorld", func(params json.RawMessage) (any, error) {
		var p struct {
			FrameID string `json:"frameId"`
		}
		_ = json.Unmarshal(params, &p)
		switch {
		case p.FrameID == "frame-1":
			return map[string]any{"executionContextId": 500}, nil
		case strings.HasPrefix(p.FrameID, "level-"):
			k, _ := strconv.Atoi(strings.TrimPrefix(p.FrameID, "level-"))
			return map[string]any{"executionContextId": 500 + k}, nil
		default:
			return nil, errors.New("No frame for given id found")
		}
	})
	f.server.hook("Runtime.evaluate", func(params json.RawMessage) (any, error) {
		var p struct {
			Expression string `json:"expression"`
			ContextID  int    `json:"contextId"`
		}
		_ = json.Unmarshal(params, &p)
		if p.Expression != focusedElementJS {
			return map[string]any{"result": map[string]any{"type": "undefined"}}, nil
		}
		pf.mu.Lock()
		pf.contexts = append(pf.contexts, p.ContextID)
		k := p.ContextID - 500
		level := pf.levels[min(k, len(pf.levels)-1)]
		pf.mu.Unlock()
		switch {
		case level.throws:
			return map[string]any{
				"result":           map[string]any{"type": "object", "subtype": "error"},
				"exceptionDetails": map[string]any{"exceptionId": 1, "text": "Uncaught", "lineNumber": 0, "columnNumber": 0, "exception": map[string]any{"type": "object", "subtype": "error", "description": "SecurityError: Blocked a frame"}},
			}, nil
		case level.none:
			return map[string]any{"result": map[string]any{"type": "object", "subtype": "null", "value": nil}}, nil
		}
		return map[string]any{"result": map[string]any{"type": "object", "subtype": "node", "objectId": fmt.Sprintf("focus-%d", k)}}, nil
	})
	f.server.hook("Runtime.callFunctionOn", func(params json.RawMessage) (any, error) {
		var p struct {
			ObjectID            string `json:"objectId"`
			FunctionDeclaration string `json:"functionDeclaration"`
		}
		_ = json.Unmarshal(params, &p)
		if p.FunctionDeclaration != keyTargetFn {
			return map[string]any{"result": map[string]any{"type": "undefined"}}, nil
		}
		k, _ := strconv.Atoi(strings.TrimPrefix(p.ObjectID, "focus-"))
		pf.mu.Lock()
		level := pf.levels[min(k, len(pf.levels)-1)]
		pf.mu.Unlock()
		return map[string]any{"result": map[string]any{"type": "object", "value": map[string]any{"password": level.password, "frame": level.frame}}}, nil
	})
	f.server.hook("DOM.describeNode", func(params json.RawMessage) (any, error) {
		var p struct {
			ObjectID string `json:"objectId"`
		}
		_ = json.Unmarshal(params, &p)
		k, _ := strconv.Atoi(strings.TrimPrefix(p.ObjectID, "focus-"))
		pf.mu.Lock()
		level := pf.levels[min(k, len(pf.levels)-1)]
		pf.mu.Unlock()
		node := map[string]any{"nodeId": 0, "backendNodeId": 100 + k, "nodeType": 1, "nodeName": "IFRAME", "localName": "iframe", "nodeValue": ""}
		if !level.noDocument {
			node["frameId"] = fmt.Sprintf("level-%d", k+1)
		}
		return map[string]any{"node": node}, nil
	})
	return pf
}

func (pf *passwordFocus) reads() []int {
	pf.mu.Lock()
	defer pf.mu.Unlock()
	return append([]int(nil), pf.contexts...)
}

// newPasswordFocusPage opens a session's page for the password guard.
func newPasswordFocusPage(t *testing.T) (*sessionFixture, *Page) {
	t.Helper()
	f := newSessionFixture(t, nil)
	s := f.session("tab-password-focus", "agent-tab")
	f.open(s)
	return f, pageOf(t, s, "p1")
}

var passwordGuardAgent = Actor{AgentTabID: "agent-tab"}

// The guard follows the focus from the main frame through each frame that
// holds it, in LeapMux's world of each frame, and refuses an agent's keys
// when the focus ends in a password field. A user is never refused, and the
// guard reads nothing for the user.
func TestRefuseKeysIntoPasswordFollowsTheFocusThroughFrames(t *testing.T) {
	t.Parallel()
	f, p := newPasswordFocusPage(t)
	pf := scriptPasswordFocus(f, focusLevel{frame: true}, focusLevel{frame: true}, focusLevel{password: true})

	require.NoError(t, p.refuseKeysIntoPassword(t.Context(), Actor{User: true}))
	assert.Empty(t, pf.reads(), "the guard reads nothing for the user")

	err := p.refuseKeysIntoPassword(t.Context(), passwordGuardAgent)
	var refused *RefusedError
	require.ErrorAs(t, err, &refused)
	assert.Equal(t, msgPasswordTyping, refused.Message)
	assert.Equal(t, []int{500, 501, 502}, pf.reads(), "one read in each frame's world, from the main frame in")

	focus, err := p.followFocus(t.Context())
	require.NoError(t, err)
	assert.Equal(t, focusTarget{frameID: "level-2", password: true}, focus)
}

func TestFollowFocusEndsWhereTheFocusEnds(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		levels []focusLevel
		want   focusTarget
		reads  []int
	}{
		{"a text field in a frame", []focusLevel{{frame: true}, {}}, focusTarget{frameID: "level-1"}, []int{500, 501}},
		{"no focused element", []focusLevel{{none: true}}, focusTarget{frameID: "frame-1"}, []int{500}},
		{"a frame owner with no document", []focusLevel{{frame: true, noDocument: true}}, focusTarget{frameID: "frame-1"}, []int{500}},
		{"a password field in the main frame", []focusLevel{{password: true}}, focusTarget{frameID: "frame-1", password: true}, []int{500}},
		{"a password field that owns a frame", []focusLevel{{password: true, frame: true}}, focusTarget{frameID: "frame-1", password: true}, []int{500}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f, p := newPasswordFocusPage(t)
			pf := scriptPasswordFocus(f, tc.levels...)
			focus, err := p.followFocus(t.Context())
			require.NoError(t, err)
			assert.Equal(t, tc.want, focus)
			assert.Equal(t, tc.reads, pf.reads())
			err = p.refuseKeysIntoPassword(t.Context(), passwordGuardAgent)
			if tc.want.password {
				var refused *RefusedError
				require.ErrorAs(t, err, &refused)
			} else {
				require.NoError(t, err)
			}
		})
	}
}

// LeapMux reads the focus through at most maxFrameNesting documents. A focus
// that the last of them still passes into a frame counts as a password
// field, because LeapMux cannot read it.
func TestFollowFocusTreatsAFocusDeeperThanItReadsAsAPassword(t *testing.T) {
	t.Parallel()
	frames := func(n int) []focusLevel {
		levels := make([]focusLevel, n)
		for i := range levels {
			levels[i] = focusLevel{frame: true}
		}
		return levels
	}

	t.Run("a field at the deepest document that LeapMux reads", func(t *testing.T) {
		t.Parallel()
		f, p := newPasswordFocusPage(t)
		pf := scriptPasswordFocus(f, append(frames(maxFrameNesting-1), focusLevel{})...)
		focus, err := p.followFocus(t.Context())
		require.NoError(t, err)
		assert.Equal(t, focusTarget{frameID: cdp.FrameID(fmt.Sprintf("level-%d", maxFrameNesting-1))}, focus)
		assert.Len(t, pf.reads(), maxFrameNesting)
		require.NoError(t, p.refuseKeysIntoPassword(t.Context(), passwordGuardAgent))
	})
	t.Run("a frame past it", func(t *testing.T) {
		t.Parallel()
		f, p := newPasswordFocusPage(t)
		pf := scriptPasswordFocus(f, frames(maxFrameNesting+1)...)
		focus, err := p.followFocus(t.Context())
		require.NoError(t, err)
		assert.Equal(t, focusTarget{tooDeep: true}, focus, "a focus too deep has no frame")
		assert.Len(t, pf.reads(), maxFrameNesting, "the guard stops reading at its limit")
		password, err := p.focusIsInPassword(t.Context())
		require.NoError(t, err)
		assert.True(t, password)
		var refused *RefusedError
		require.ErrorAs(t, p.refuseKeysIntoPassword(t.Context(), passwordGuardAgent), &refused)
	})
}

// A read that fails fails the guard, and so the agent's action: the guard
// never lets keys through a focus that it could not follow.
func TestRefuseKeysIntoPasswordFailsWhenItCannotFollowTheFocus(t *testing.T) {
	t.Parallel()
	t.Run("the read of the focus throws", func(t *testing.T) {
		t.Parallel()
		f, p := newPasswordFocusPage(t)
		scriptPasswordFocus(f, focusLevel{frame: true}, focusLevel{throws: true})
		err := p.refuseKeysIntoPassword(t.Context(), passwordGuardAgent)
		require.EqualError(t, err, "read the focused element: SecurityError: Blocked a frame")
	})
	t.Run("the frame owner cannot be described", func(t *testing.T) {
		t.Parallel()
		f, p := newPasswordFocusPage(t)
		scriptPasswordFocus(f, focusLevel{frame: true})
		f.server.hook("DOM.describeNode", func(json.RawMessage) (any, error) {
			return nil, errors.New("Could not find node with given id")
		})
		err := p.refuseKeysIntoPassword(t.Context(), passwordGuardAgent)
		require.ErrorContains(t, err, "read the focused frame: ")
		assert.Contains(t, err.Error(), "Could not find node with given id")
	})
	t.Run("the frame takes no world", func(t *testing.T) {
		t.Parallel()
		f, p := newPasswordFocusPage(t)
		scriptPasswordFocus(f, focusLevel{frame: true})
		f.server.hook("DOM.describeNode", func(json.RawMessage) (any, error) {
			return map[string]any{"node": map[string]any{"nodeId": 0, "backendNodeId": 7, "nodeType": 1, "nodeName": "IFRAME", "localName": "iframe", "nodeValue": "", "frameId": "no-world"}}, nil
		})
		err := p.refuseKeysIntoPassword(t.Context(), passwordGuardAgent)
		require.EqualError(t, err, "read the focus in frame no-world: LeapMux has no world there")
	})
	t.Run("the main frame takes no world", func(t *testing.T) {
		t.Parallel()
		f, p := newPasswordFocusPage(t)
		scriptPasswordFocus(f, focusLevel{})
		f.server.hook("Page.createIsolatedWorld", func(json.RawMessage) (any, error) {
			return nil, errors.New("Frame is detached")
		})
		err := p.refuseKeysIntoPassword(t.Context(), passwordGuardAgent)
		require.ErrorContains(t, err, "create LeapMux's world in the page")
	})
}
