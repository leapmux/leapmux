package browser_test

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/browser"
)

// msgPasswordTyping is the password guard's refusal of an agent's text.
const msgPasswordTyping = "the agent may not type a password; ask the user with `leapmux browser handoff`"

// loginPages are a sign-in form and the fields that the password rule
// covers: an <input type="password">, text fields whose autocomplete marks a
// password, a field whose value attribute a script keeps (as React does), a
// password field in a shadow root, and one in a cross-site frame.
func loginPages(port string) map[string]string {
	return map[string]string{
		"/": `<title>Login</title>
<form id="login" onsubmit="event.preventDefault(); fetch('/login', {method: 'POST', body: new URLSearchParams({user: document.getElementById('user').value, password: document.getElementById('pw').value})});">
<input id="user" aria-label="User">
<input id="pw" type="password" aria-label="Password">
<button>Sign in</button>
</form>
<input id="np" type="text" autocomplete="new-password" aria-label="New password">
<input id="cp" autocomplete="username current-password" aria-label="Current">
<input id="controlled" type="password" aria-label="Controlled">
<div id="host"></div>
<iframe title="frame" src="http://localhost:` + port + `/frame" style="width:300px;height:80px"></iframe>
<script>
document.getElementById('controlled').setAttribute('value', 'react-secret');
const root = document.getElementById('host').attachShadow({mode: 'open', delegatesFocus: true});
root.innerHTML = '<input type="password" aria-label="Shadow password">';
</script>`,
		"/frame": `<input type="password" aria-label="Frame password">`,
		"/login": `ok`,
	}
}

type loginHarness struct {
	t     *testing.T
	ctx   context.Context
	s     *browser.Session
	agent browser.Actor
	user  browser.Actor
}

func newLoginHarness(t *testing.T) *loginHarness {
	t.Helper()
	srv := servePagesOnPort(t, loginPages)
	h := newHarness(t)
	ctx, cancel := context.WithTimeout(t.Context(), 5*integrationTimeout)
	t.Cleanup(cancel)
	// The agent's tab on a loopback address: an app origin, so no approval
	// stands between the agent and the guard.
	s, err := h.manager.Session(ctx, browser.SessionKey{UserID: userid.MustNew("user-1"), TabID: "tab-login", URL: srv.URL + "/", OwnerTabID: "agent-tab"})
	require.NoError(t, err)
	require.NoError(t, s.EnsureOpen(ctx))
	l := &loginHarness{t: t, ctx: ctx, s: s, agent: browser.Actor{AgentTabID: "agent-tab"}, user: browser.Actor{User: true}}
	eventually(t, "the frame's field", func() bool { return findRef(t, ctx, s, "textbox", "Frame password") != "" })
	return l
}

func (l *loginHarness) ref(name string) string {
	l.t.Helper()
	ref := findRef(l.t, l.ctx, l.s, "textbox", name)
	require.NotEmpty(l.t, ref, "no textbox %q", name)
	return ref
}

func (l *loginHarness) act(actor browser.Actor, req *leapmuxv1.ActOnBrowserRequest) error {
	_, err := l.s.Act(l.ctx, actor, req, browser.ActionOptions{})
	return err
}

func (l *loginHarness) read(actor browser.Actor, ref string, field leapmuxv1.BrowserReadField, attribute string) (string, error) {
	res, _, err := l.s.Read(l.ctx, actor, "", &leapmuxv1.BrowserReadQuery{Ref: ref, Field: field, Attribute: attribute})
	return res.GetValue(), err
}

func (l *loginHarness) asUser(fn func()) {
	l.s.SetController(leapmuxv1.BrowserController_BROWSER_CONTROLLER_USER)
	defer l.s.SetController(leapmuxv1.BrowserController_BROWSER_CONTROLLER_AGENT)
	fn()
}

func fillRequest(loc *leapmuxv1.BrowserLocator, text string) *leapmuxv1.ActOnBrowserRequest {
	return &leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Fill{Fill: &leapmuxv1.BrowserFillAction{Locator: loc, Text: text}}}
}

func typeRequest(loc *leapmuxv1.BrowserLocator, text string) *leapmuxv1.ActOnBrowserRequest {
	return &leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Type{Type: &leapmuxv1.BrowserTypeAction{Locator: loc, Text: text}}}
}

func pressRequest(loc *leapmuxv1.BrowserLocator, keys string) *leapmuxv1.ActOnBrowserRequest {
	return &leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Press{Press: &leapmuxv1.BrowserPressAction{Locator: loc, Keys: keys}}}
}

func requireRefused(t *testing.T, err error, message string) {
	t.Helper()
	var refused *browser.RefusedError
	require.ErrorAs(t, err, &refused)
	assert.Equal(t, message, refused.Message)
}

func TestPasswordGuardOnARealPage(t *testing.T) {
	t.Parallel()
	l := newLoginHarness(t)
	pw := l.ref("Password")

	t.Run("fill and type into a password field are refused", func(t *testing.T) {
		requireRefused(t, l.act(l.agent, fillRequest(refLocator(pw), "hunter2")), msgPasswordTyping)
		requireRefused(t, l.act(l.agent, typeRequest(refLocator(pw), "hunter2")), msgPasswordTyping)
		requireRefused(t, l.act(l.agent, pressRequest(refLocator(pw), "a")), msgPasswordTyping)
		for _, name := range []string{"New password", "Current"} {
			requireRefused(t, l.act(l.agent, fillRequest(refLocator(l.ref(name)), "hunter2")), msgPasswordTyping)
		}
		l.asUser(func() {
			value, err := l.read(l.user, pw, leapmuxv1.BrowserReadField_BROWSER_READ_FIELD_VALUE, "")
			require.NoError(t, err)
			assert.Empty(t, value, "the agent typed nothing")
		})
	})
	t.Run("text into a focused password field is refused", func(t *testing.T) {
		require.NoError(t, l.act(l.agent, clickRequest(pw)), "a click into the field is no text")
		requireRefused(t, l.act(l.agent, typeRequest(nil, "hunter2")), msgPasswordTyping)
		requireRefused(t, l.act(l.agent, pressRequest(nil, "Enter")), msgPasswordTyping)

		// The focused element decides, not the last one that the agent named.
		require.NoError(t, l.act(l.agent, fillRequest(refLocator(l.ref("User")), "ada")), "a text field takes the agent's text")
		require.NoError(t, l.act(l.agent, typeRequest(nil, "!")), "the focus is in the user name")
		// The user leaves the focus in the password field and hands back.
		l.asUser(func() {
			require.NoError(t, l.act(l.user, clickRequest(pw)))
		})
		requireRefused(t, l.act(l.agent, typeRequest(nil, "hunter2")), msgPasswordTyping)
		requireRefused(t, l.act(l.agent, pressRequest(nil, "Control+V")), msgPasswordTyping)
		l.asUser(func() {
			value, err := l.read(l.user, l.ref("User"), leapmuxv1.BrowserReadField_BROWSER_READ_FIELD_VALUE, "")
			require.NoError(t, err)
			assert.Equal(t, "ada!", value)
			value, err = l.read(l.user, pw, leapmuxv1.BrowserReadField_BROWSER_READ_FIELD_VALUE, "")
			require.NoError(t, err)
			assert.Empty(t, value, "the agent typed nothing into the password field")
		})
	})
	t.Run("a password field in a shadow root is followed", func(t *testing.T) {
		shadow := l.ref("Shadow password")
		requireRefused(t, l.act(l.agent, typeRequest(refLocator(shadow), "hunter2")), msgPasswordTyping)
		require.NoError(t, l.act(l.agent, clickRequest(shadow)))
		requireRefused(t, l.act(l.agent, typeRequest(nil, "hunter2")), msgPasswordTyping)
	})
	t.Run("a password field in a cross-site frame is refused", func(t *testing.T) {
		frame := l.ref("Frame password")
		requireRefused(t, l.act(l.agent, typeRequest(refLocator(frame), "hunter2")), msgPasswordTyping)
		require.NoError(t, l.act(l.agent, clickRequest(frame)))
		requireRefused(t, l.act(l.agent, typeRequest(nil, "hunter2")), msgPasswordTyping)
	})
	t.Run("a user types into a password field", func(t *testing.T) {
		l.asUser(func() {
			require.NoError(t, l.act(l.user, fillRequest(refLocator(pw), "hunter2")))
			value, err := l.read(l.user, pw, leapmuxv1.BrowserReadField_BROWSER_READ_FIELD_VALUE, "")
			require.NoError(t, err)
			assert.Equal(t, "hunter2", value)
		})
	})
	t.Run("reads keep a password and its value attribute from agents", func(t *testing.T) {
		controlled := l.ref("Controlled")
		for _, tc := range []struct {
			ref       string
			field     leapmuxv1.BrowserReadField
			attribute string
		}{
			{pw, leapmuxv1.BrowserReadField_BROWSER_READ_FIELD_VALUE, ""},
			{controlled, leapmuxv1.BrowserReadField_BROWSER_READ_FIELD_ATTRIBUTE, "value"},
			{controlled, leapmuxv1.BrowserReadField_BROWSER_READ_FIELD_ATTRIBUTE, "Value"},
			{l.ref("New password"), leapmuxv1.BrowserReadField_BROWSER_READ_FIELD_VALUE, ""},
			{l.ref("Current"), leapmuxv1.BrowserReadField_BROWSER_READ_FIELD_ATTRIBUTE, "value"},
		} {
			_, err := l.read(l.agent, tc.ref, tc.field, tc.attribute)
			requireRefused(t, err, "the value of a password field is withheld from agents; ask the user with `leapmux browser handoff`")
		}
		value, err := l.read(l.user, controlled, leapmuxv1.BrowserReadField_BROWSER_READ_FIELD_ATTRIBUTE, "value")
		require.NoError(t, err)
		assert.Equal(t, "react-secret", value, "a user's read is answered")
		value, err = l.read(l.user, controlled, leapmuxv1.BrowserReadField_BROWSER_READ_FIELD_VALUE, "")
		require.NoError(t, err)
		assert.Equal(t, "react-secret", value)
		id, err := l.read(l.agent, pw, leapmuxv1.BrowserReadField_BROWSER_READ_FIELD_ATTRIBUTE, "id")
		require.NoError(t, err)
		assert.Equal(t, "pw", id, "an agent reads the field's other attributes")
	})
	t.Run("the snapshot and the reads apply one rule", func(t *testing.T) {
		l.asUser(func() {
			require.NoError(t, l.act(l.user, fillRequest(refLocator(l.ref("New password")), "s3cret")))
		})
		snap, _, err := l.s.Snapshot(l.ctx, "", &leapmuxv1.BrowserSnapshotQuery{})
		require.NoError(t, err)
		assert.NotContains(t, snap.GetText(), "s3cret", "a snapshot never shows a password value")
		for name, password := range map[string]bool{"User": false, "Password": true, "New password": true, "Current": true, "Controlled": true} {
			marked := false
			for _, line := range strings.Split(snap.GetText(), "\n") {
				if strings.Contains(line, `textbox "`+name+`"`) {
					marked = strings.Contains(line, "[password]")
				}
			}
			assert.Equal(t, password, marked, "the snapshot's mark of %q", name)
			_, err := l.read(l.agent, l.ref(name), leapmuxv1.BrowserReadField_BROWSER_READ_FIELD_VALUE, "")
			assert.Equal(t, password, err != nil, "an agent's read of %q is refused: %v", name, err)
		}
	})
}

func TestHandoffOnARealPage(t *testing.T) {
	t.Parallel()
	l := newLoginHarness(t)
	require.NoError(t, l.act(l.agent, &leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Handoff{Handoff: &leapmuxv1.BrowserHandoff{Message: "Sign in, then hand back."}}}))
	state := l.s.State()
	require.Equal(t, leapmuxv1.BrowserController_BROWSER_CONTROLLER_USER, state.GetController())
	assert.Equal(t, "Sign in, then hand back.", state.GetHandoff().GetMessage())
	assert.Equal(t, "agent-tab", state.GetHandoff().GetAgentId())

	// The user signs in during the hand-off.
	require.NoError(t, l.act(l.user, fillRequest(refLocator(l.ref("User")), "ada")))
	require.NoError(t, l.act(l.user, fillRequest(refLocator(l.ref("Password")), "hunter2")))
	signIn := findRef(t, l.ctx, l.s, "button", "Sign in")
	require.NotEmpty(t, signIn)
	require.NoError(t, l.act(l.user, clickRequest(signIn)))
	// The state reads no title that a script sets after the load, so the
	// test waits for the request itself.
	var login *leapmuxv1.BrowserNetworkEntry
	eventually(t, "the sign-in request", func() bool {
		list, _, err := l.s.NetworkList("", browser.UserCaller, &leapmuxv1.BrowserNetworkListQuery{IncludeRead: true, UrlContains: "/login"})
		require.NoError(t, err)
		for _, entry := range list.GetEntries() {
			if entry.GetStatus() == 200 {
				login = entry
			}
		}
		return login != nil
	})
	assert.Equal(t, "POST", login.GetMethod())
	l.s.SetController(leapmuxv1.BrowserController_BROWSER_CONTROLLER_AGENT)
	assert.Nil(t, l.s.State().GetHandoff(), "the hand-back clears the hand-off")

	agentKey := l.agent.CallerKey()
	query := &leapmuxv1.BrowserNetworkGetQuery{RequestId: login.GetRequestId(), IncludeBodies: true}
	got, _, err := l.s.NetworkGet(l.ctx, "", agentKey, query)
	require.NoError(t, err)
	assert.True(t, got.GetWithheld(), "the user's sign-in stays the user's")
	assert.Empty(t, got.GetRequestBody())
	assert.Empty(t, got.GetResponseBody())
	for _, header := range got.GetRequestHeaders() {
		assert.Equal(t, "[redacted]", header.GetValue(), header.GetName())
	}
	mine, _, err := l.s.NetworkGet(l.ctx, "", browser.UserCaller, query)
	require.NoError(t, err)
	assert.False(t, mine.GetWithheld())
	assert.Contains(t, string(mine.GetRequestBody()), "hunter2", "the user reads the body")
}
