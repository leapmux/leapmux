package browser_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/browser"
)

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
	res, _, err := l.s.Read(l.ctx, "", &leapmuxv1.BrowserReadQuery{Ref: ref, Field: field, Attribute: attribute}, actor)
	return res.GetValue(), err
}

func fillRequest(loc *leapmuxv1.BrowserLocator, text string) *leapmuxv1.ActOnBrowserRequest {
	return &leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Fill{Fill: &leapmuxv1.BrowserFillAction{Locator: loc, Text: text}}}
}

func TestHandoffOnARealPage(t *testing.T) {
	t.Parallel()
	l := newLoginHarness(t)
	require.NoError(t, l.act(l.agent, &leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Handoff{Handoff: &leapmuxv1.BrowserHandoff{Message: "Sign in, then hand back."}}}))
	state := l.s.State()
	require.Equal(t, leapmuxv1.BrowserController_BROWSER_CONTROLLER_USER, state.GetController())
	assert.Equal(t, "Sign in, then hand back.", state.GetHandoff().GetMessage())
	assert.Equal(t, "agent-tab", state.GetHandoff().GetAgentId())

	err := l.act(l.agent, fillRequest(refLocator(l.ref("User")), "would interrupt"))
	var refused *browser.RefusedError
	require.ErrorAs(t, err, &refused)
	require.Contains(t, refused.Message, "the user controls this browser tab")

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
		list, _, err := l.s.NetworkList(l.ctx, "", browser.UserCaller, &leapmuxv1.BrowserNetworkListQuery{IncludeRead: true, UrlContains: "/login"})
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

	query := &leapmuxv1.BrowserNetworkGetQuery{RequestId: login.GetRequestId(), IncludeBodies: true}
	got, _, err := l.s.NetworkGet(l.ctx, "", query)
	require.NoError(t, err)
	assert.Contains(t, string(got.GetRequestBody()), "hunter2")
	require.NoError(t, l.act(l.agent, fillRequest(refLocator(l.ref("Password")), "dev-test-password")))
	require.NoError(t, l.act(l.agent, fillRequest(refLocator(l.ref("New password")), "new-secret")))
	require.NoError(t, l.act(l.agent, fillRequest(refLocator(l.ref("Current")), "current-secret")))

	for _, name := range []string{"Password", "New password", "Current", "Controlled"} {
		ref := l.ref(name)
		_, err = l.read(l.agent, ref, leapmuxv1.BrowserReadField_BROWSER_READ_FIELD_VALUE, "")
		require.ErrorAs(t, err, &refused, "agent value read of %s must be refused", name)
		_, err = l.read(l.agent, ref, leapmuxv1.BrowserReadField_BROWSER_READ_FIELD_ATTRIBUTE, "value")
		require.ErrorAs(t, err, &refused, "agent lowercase value attribute read of %s must be refused", name)
		_, err = l.read(l.agent, ref, leapmuxv1.BrowserReadField_BROWSER_READ_FIELD_ATTRIBUTE, "VALUE")
		require.ErrorAs(t, err, &refused, "agent uppercase VALUE attribute read of %s must be refused", name)
	}
	id, err := l.read(l.agent, l.ref("Password"), leapmuxv1.BrowserReadField_BROWSER_READ_FIELD_ATTRIBUTE, "id")
	require.NoError(t, err)
	assert.Equal(t, "pw", id)

	value, err := l.read(l.user, l.ref("Password"), leapmuxv1.BrowserReadField_BROWSER_READ_FIELD_VALUE, "")
	require.NoError(t, err)
	assert.Equal(t, "dev-test-password", value)
	controlledAttr, err := l.read(l.user, l.ref("Controlled"), leapmuxv1.BrowserReadField_BROWSER_READ_FIELD_ATTRIBUTE, "value")
	require.NoError(t, err)
	assert.Equal(t, "react-secret", controlledAttr)

	snapshot, _, err := l.s.Snapshot(l.ctx, "", &leapmuxv1.BrowserSnapshotQuery{})
	require.NoError(t, err)
	assert.NotContains(t, snapshot.GetText(), "dev-test-password")
}
