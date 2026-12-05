package browser_test

import (
	"context"
	"net"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/browser"
)

// An app page on localhost embeds a frame of public.test, which the test's
// dialer serves from the same local server. Chromium runs that cross-site
// frame in a process of its own, so the frame is reached through its own CDP
// session.
func TestTrustAFrameOfAnotherSiteOnARealPage(t *testing.T) {
	t.Parallel()
	srv := servePagesOnPort(t, func(port string) map[string]string {
		return map[string]string{
			"/": `<title>App</title>
<button onclick="this.textContent = 'Saved'">Save</button>
<iframe title="Widget" src="http://public.test:` + port + `/widget" style="position:absolute;left:0;top:100px;width:300px;height:200px;border:0"></iframe>`,
			"/widget": `<body style="margin:0">
<button style="width:300px;height:100px" onclick="this.textContent = 'Paid'">Pay</button>
<input aria-label="Card" style="width:300px;height:100px">
</body>`,
		}
	})
	_, port, err := net.SplitHostPort(srv.Listener.Addr().String())
	require.NoError(t, err)
	names := &publicNamesDialer{answers: map[string]netip.Addr{"public.test": netip.MustParseAddr("203.0.113.9")}}
	announced := make(chan *leapmuxv1.BrowserApproval, 8)
	h := newHarness(t, func(cfg *browser.ManagerConfig) {
		cfg.Dialer = names.dialer(srv.Listener.Addr().String())
		cfg.OnApproval = func(_ context.Context, _ string, approval *leapmuxv1.BrowserApproval) { announced <- approval }
	})
	ctx, cancel := context.WithTimeout(t.Context(), 5*integrationTimeout)
	defer cancel()
	appURL := "http://localhost:" + port + "/"
	frameOrigin := "http://public.test:" + port
	s, err := h.manager.Session(ctx, browser.SessionKey{UserID: userid.MustNew("user-1"), TabID: "tab-frames", URL: appURL, OwnerTabID: "agent-tab"})
	require.NoError(t, err)
	require.NoError(t, s.EnsureOpen(ctx))
	agent := browser.Actor{AgentTabID: "agent-tab"}

	// load opens a fresh copy of the app page and waits until the snapshot
	// reaches into the frame; it returns the ref of the frame's button.
	load := func() string {
		t.Helper()
		_, err := s.Act(ctx, agent, &leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_NavigateUrl{NavigateUrl: appURL}}, browser.ActionOptions{})
		require.NoError(t, err)
		var ref string
		eventually(t, "the frame's button", func() bool {
			ref = findRef(t, ctx, s, "button", "Pay")
			return ref != ""
		})
		return ref
	}
	// asks runs an agent's action that must wait for an approval of the
	// frame's origin, and gives that approval the answer.
	asks := func(req *leapmuxv1.ActOnBrowserRequest, decision leapmuxv1.BrowserApprovalDecision, why string) error {
		t.Helper()
		done := make(chan error, 1)
		go func() {
			_, err := s.Act(ctx, agent, req, browser.ActionOptions{})
			done <- err
		}()
		select {
		case approval := <-announced:
			assert.Equal(t, frameOrigin, approval.GetOrigin(), why)
			assert.Equal(t, leapmuxv1.BrowserApprovalKind_BROWSER_APPROVAL_KIND_ORIGIN_WRITE, approval.GetKind(), why)
			require.NoError(t, s.AnswerApproval(approval.GetApprovalId(), decision), why)
		case err := <-done:
			t.Fatalf("%s: the action ended without asking the user: %v", why, err)
		case <-time.After(integrationTimeout):
			t.Fatalf("%s: no approval was announced", why)
		}
		return <-done
	}
	requireDenied := func(err error, why string) {
		t.Helper()
		var refused *browser.RefusedError
		require.ErrorAs(t, err, &refused, why)
		assert.Equal(t, "the user denied this action", refused.Message, why)
	}
	deny := leapmuxv1.BrowserApprovalDecision_BROWSER_APPROVAL_DECISION_DENY
	paid := func() bool { return findRef(t, ctx, s, "button", "Paid") != "" }

	payRef := load()
	saveRef := findRef(t, ctx, s, "button", "Save")
	require.NotEmpty(t, saveRef)
	_, err = s.Act(ctx, agent, clickRequest(saveRef), browser.ActionOptions{})
	require.NoError(t, err, "a click in the app's own document runs at once")
	eventually(t, "the app's click", func() bool { return findRef(t, ctx, s, "button", "Saved") != "" })
	assert.Empty(t, announced, "the app's own document asks nobody")

	requireDenied(asks(clickRequest(payRef), deny, "a ref in the frame"), "a ref in the frame")
	selector := &leapmuxv1.BrowserLocator{Locator: &leapmuxv1.BrowserLocator_Selector{Selector: "iframe"}}
	requireDenied(asks(&leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Click{Click: &leapmuxv1.BrowserPointerAction{Locator: selector}}}, deny, "the <iframe> element"), "the <iframe> element")
	point := &leapmuxv1.BrowserLocator{Locator: &leapmuxv1.BrowserLocator_Point{Point: &leapmuxv1.BrowserPoint{X: 150, Y: 150}}}
	requireDenied(asks(&leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Click{Click: &leapmuxv1.BrowserPointerAction{Locator: point}}}, deny, "a point over the frame"), "a point over the frame")
	assert.False(t, paid(), "no denied click reached the frame")

	require.NoError(t, asks(clickRequest(payRef), leapmuxv1.BrowserApprovalDecision_BROWSER_APPROVAL_DECISION_ALLOW_ONCE, "an allowed ref in the frame"))
	eventually(t, "the approved click in the frame", paid)
	activity, err := s.Activity(&leapmuxv1.BrowserActivityQuery{Limit: 2})
	require.NoError(t, err)
	entries := activity.GetEntries()
	require.Len(t, entries, 2)
	assert.Equal(t, "approve origin write", entries[0].GetVerb())
	assert.Equal(t, frameOrigin, entries[0].GetOrigin())
	assert.Equal(t, "click", entries[1].GetVerb())
	assert.Equal(t, frameOrigin, entries[1].GetOrigin())
	assert.Equal(t, payRef, entries[1].GetRef())

	// The user puts the focus into the frame's field; the agent's keys with no
	// element follow it there.
	load()
	cardRef := findRef(t, ctx, s, "textbox", "Card")
	require.NotEmpty(t, cardRef)
	s.SetController(leapmuxv1.BrowserController_BROWSER_CONTROLLER_USER)
	_, err = s.Act(ctx, browser.Actor{User: true}, clickRequest(cardRef), browser.ActionOptions{})
	require.NoError(t, err, "a user's click is never gated")
	s.SetController(leapmuxv1.BrowserController_BROWSER_CONTROLLER_AGENT)
	press := &leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Press{Press: &leapmuxv1.BrowserPressAction{Keys: "a"}}}
	requireDenied(asks(press, deny, "keys into the focused frame"), "keys into the focused frame")
}

// A srcdoc frame runs with the origin of the document that made it, so the
// trust zones read the maker's site for it (frameOrigin): a click in an app
// page's own srcdoc frame runs at once, and a click in a public page's srcdoc
// frame asks about that public site, which is the site that an Allow for the
// site then covers. A name such as "about:srcdoc" would let one Allow cover
// the srcdoc frames of every site in the tab.
func TestTrustASrcdocFrameOnARealPageTakesItsMakersSite(t *testing.T) {
	t.Parallel()
	const page = `<title>Maker</title>
<iframe title="Inner" srcdoc="<body style='margin:0'><button style='width:300px;height:100px' onclick='this.textContent=&quot;Done&quot;'>Inner</button></body>" style="position:absolute;left:0;top:0;width:300px;height:100px;border:0"></iframe>`
	srv := servePages(t, map[string]string{
		"/":        page,
		"/sandbox": strings.Replace(page, `<iframe title="Inner"`, `<iframe sandbox="allow-scripts" title="Inner"`, 1),
	})
	_, port, err := net.SplitHostPort(srv.Listener.Addr().String())
	require.NoError(t, err)
	names := &publicNamesDialer{answers: map[string]netip.Addr{"public.test": netip.MustParseAddr("203.0.113.10")}}
	announced := make(chan *leapmuxv1.BrowserApproval, 8)
	h := newHarness(t, func(cfg *browser.ManagerConfig) {
		cfg.Dialer = names.dialer(srv.Listener.Addr().String())
		cfg.OnApproval = func(_ context.Context, _ string, approval *leapmuxv1.BrowserApproval) { announced <- approval }
	})
	ctx, cancel := context.WithTimeout(t.Context(), 5*integrationTimeout)
	defer cancel()
	appURL := "http://localhost:" + port + "/"
	s, err := h.manager.Session(ctx, browser.SessionKey{UserID: userid.MustNew("user-1"), TabID: "tab-srcdoc", URL: appURL, OwnerTabID: "agent-tab"})
	require.NoError(t, err)
	require.NoError(t, s.EnsureOpen(ctx))
	agent := browser.Actor{AgentTabID: "agent-tab"}
	inner := &leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Click{Click: &leapmuxv1.BrowserPointerAction{
		Locator: &leapmuxv1.BrowserLocator{Locator: &leapmuxv1.BrowserLocator_Point{Point: &leapmuxv1.BrowserPoint{X: 150, Y: 50}}},
	}}}
	// load opens a fresh copy of the page at url and waits for the frame's
	// button.
	load := func(url string) {
		t.Helper()
		_, err := s.Act(ctx, agent, &leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_NavigateUrl{NavigateUrl: url}}, browser.ActionOptions{})
		require.NoError(t, err)
		eventually(t, "the srcdoc frame's button", func() bool { return findRef(t, ctx, s, "button", "Inner") != "" })
	}
	// click runs the agent's click in the frame, and returns the approval
	// that it asked for, which it denies, or nil when the click ran at once.
	click := func() *leapmuxv1.BrowserApproval {
		t.Helper()
		done := make(chan error, 1)
		go func() {
			_, err := s.Act(ctx, agent, inner, browser.ActionOptions{})
			done <- err
		}()
		select {
		case approval := <-announced:
			require.NoError(t, s.AnswerApproval(approval.GetApprovalId(), leapmuxv1.BrowserApprovalDecision_BROWSER_APPROVAL_DECISION_DENY))
			var refused *browser.RefusedError
			require.ErrorAs(t, <-done, &refused)
			assert.Equal(t, "the user denied this action", refused.Message)
			return approval
		case err := <-done:
			require.NoError(t, err)
			return nil
		case <-time.After(integrationTimeout):
			t.Fatal("the click neither ran nor asked")
			return nil
		}
	}

	load(appURL)
	if approval := click(); approval != nil {
		assert.Failf(t, "the app's own srcdoc frame asked the user", "the approval named %q", approval.GetOrigin())
	}

	load("http://public.test:" + port + "/")
	approval := click()
	require.NotNil(t, approval, "a public page's srcdoc frame waits for the user")
	assert.Equal(t, "http://public.test:"+port, approval.GetOrigin(), "the approval names the maker's site")

	load(appURL + "sandbox")
	approval = click()
	require.NotNil(t, approval, "a sandboxed srcdoc frame waits for the user")
	assert.Empty(t, approval.GetOrigin(), "the sandboxed document has no site the user can allow")
}
