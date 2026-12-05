package browser

import (
	"context"
	"fmt"
	"strings"

	"github.com/chromedp/cdproto/cdp"
	cdpdom "github.com/chromedp/cdproto/dom"
	"github.com/chromedp/cdproto/runtime"
)

// The password guard (Design → Trust and evidence). A password field is an
// <input type="password">, or an element whose autocomplete attribute holds
// the token current-password or new-password. An agent types nothing into
// one and reads neither its value nor its value attribute; React keeps a
// controlled input's value attribute in step with its value, so the attribute
// holds the password too. A user is never refused.
//
// The page and DOM.describeNode use a case-insensitive input name and the
// HTML ASCII whitespace rule for autocomplete tokens.

const (
	passwordHandoffHint = "; ask the user with `leapmux browser handoff`"
	msgPasswordTyping   = "the agent may not type a password" + passwordHandoffHint
	msgPasswordWithheld = "the value of a password field is withheld from agents" + passwordHandoffHint
)

// passwordFieldJS declares isPasswordField(e), the page's spelling of the
// rule. It is a function declaration, for the body of another function.
const passwordFieldJS = `function isPasswordField(e) {
	if (!e || e.nodeType !== 1) return false;
	if (e.tagName.toLowerCase() === 'input' && (e.getAttribute('type') || '').toLowerCase() === 'password') return true;
	const tokens = (e.getAttribute('autocomplete') || '').toLowerCase().split(/[ \t\n\f\r]+/);
	return tokens.includes('current-password') || tokens.includes('new-password');
}`

// isPasswordAttributes is the rule for an element by its node name and its
// attributes, as name and value pairs in the order that DOM.describeNode
// lists them.
func isPasswordAttributes(nodeName string, attributes []string) bool {
	for i := 0; i+1 < len(attributes); i += 2 {
		name, value := strings.ToLower(attributes[i]), strings.ToLower(attributes[i+1])
		switch name {
		case "type":
			if strings.EqualFold(nodeName, "INPUT") && value == "password" {
				return true
			}
		case "autocomplete":
			for _, token := range strings.FieldsFunc(value, func(r rune) bool {
				return strings.ContainsRune(" \t\n\f\r", r)
			}) {
				if token == "current-password" || token == "new-password" {
					return true
				}
			}
		}
	}
	return false
}

// focusedElementJS finds the element that has the focus in a document,
// through every open shadow root; null when the document has none.
const focusedElementJS = `(() => {
	let e = document.activeElement;
	while (e && e.shadowRoot && e.shadowRoot.activeElement) e = e.shadowRoot.activeElement;
	return e;
})()`

// keyTargetFn reports whether an element is a password field, and whether it
// owns a frame, whose own document then holds the focus.
const keyTargetFn = `function() {
	` + passwordFieldJS + `
	const tag = this.tagName.toLowerCase();
	return {password: isPasswordField(this), frame: tag === 'iframe' || tag === 'frame'};
}`

// refuseKeysIntoPassword refuses an agent's text or keys when the element
// that has the focus, and so receives them, is a password field. The actions
// call it after they focus their element and before they send anything, so a
// focus that the element delegates or that a script moves is the one checked.
// A script that moves the focus while a slow `type` runs is the page's own
// doing, which this check cannot follow.
func (p *Page) refuseKeysIntoPassword(ctx context.Context, actor Actor) error {
	if actor.User {
		return nil
	}
	password, err := p.focusIsInPassword(ctx)
	if err != nil {
		return err
	}
	if password {
		return &RefusedError{Message: msgPasswordTyping}
	}
	return nil
}

// focusIsInPassword reports whether the focus ends in a password field. A
// focus deeper than any frame that LeapMux reads counts as one: a field that
// cannot be read is treated as a password.
func (p *Page) focusIsInPassword(ctx context.Context) (bool, error) {
	focus, err := p.followFocus(ctx)
	if err != nil {
		return false, err
	}
	return focus.password || focus.tooDeep, nil
}

// focusTarget is where the page's focus ends, and so where typed keys go.
type focusTarget struct {
	// frameID is the frame whose document holds the focused element, or the
	// frame whose document has no focused element; empty when tooDeep.
	frameID cdp.FrameID
	// password is true when the focused element is a password field.
	password bool
	// tooDeep is true when the focus is in a frame nested deeper than
	// maxFrameNesting, which LeapMux does not read.
	tooDeep bool
}

// followFocus follows the focus from the main frame's document into each
// frame that holds it, in LeapMux's world of each frame, where the page's
// own scripts cannot change what the reads report. A frame owner leads into
// its frame, out of process or not, so a cross-site login frame is followed
// too.
func (p *Page) followFocus(ctx context.Context) (focusTarget, error) {
	sessionID, frameID := p.sessionID, p.mainFrame()
	contextID, err := p.isolatedContext(ctx)
	if err != nil {
		return focusTarget{}, err
	}
	for range maxFrameNesting {
		var result runtime.EvaluateResult
		if err := p.callOn(ctx, sessionID, runtime.CommandEvaluate, &runtime.EvaluateParams{Expression: focusedElementJS, ContextID: contextID}, &result); err != nil {
			return focusTarget{}, err
		}
		if result.ExceptionDetails != nil {
			return focusTarget{}, fmt.Errorf("read the focused element: %s", exceptionText(result.ExceptionDetails))
		}
		if result.Result == nil || result.Result.ObjectID == "" {
			return focusTarget{frameID: frameID}, nil
		}
		focused := &element{p: p, sessionID: sessionID, objectID: result.Result.ObjectID, frameID: frameID}
		var target struct {
			Password bool `json:"password"`
			Frame    bool `json:"frame"`
		}
		if err := focused.callOn(ctx, keyTargetFn, &target); err != nil {
			return focusTarget{}, err
		}
		if target.Password || !target.Frame {
			return focusTarget{frameID: frameID, password: target.Password}, nil
		}
		var owner cdpdom.DescribeNodeResult
		if err := p.callOn(ctx, sessionID, cdpdom.CommandDescribeNode, &cdpdom.DescribeNodeParams{ObjectID: focused.objectID}, &owner); err != nil {
			return focusTarget{}, fmt.Errorf("read the focused frame: %w", err)
		}
		if owner.Node == nil || owner.Node.FrameID == "" {
			// A frame owner with no document, such as an iframe that has not
			// loaded, holds no field, and keys reach nothing in it.
			return focusTarget{frameID: frameID}, nil
		}
		frameID = owner.Node.FrameID
		sessionID, contextID, err = p.frameWorld(ctx, sessionID, frameID)
		if err != nil {
			return focusTarget{}, err
		}
	}
	return focusTarget{tooDeep: true}, nil
}

// frameWorld is the CDP session and LeapMux's world of a frame: an out-of-
// process frame's own session, or the session of the frame that owns it.
func (p *Page) frameWorld(ctx context.Context, ownerSessionID string, frameID cdp.FrameID) (string, runtime.ExecutionContextID, error) {
	sessionID := ownerSessionID
	if child := p.childOfFrame(frameID); child != "" {
		sessionID = child
	}
	contextID, ok := p.worldOf(ctx, sessionID, frameID)
	if !ok {
		return "", 0, fmt.Errorf("read the focus in frame %s: LeapMux has no world there", frameID)
	}
	return sessionID, contextID, nil
}
