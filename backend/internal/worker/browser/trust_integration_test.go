package browser_test

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/browser"
)

// publicTestPrefix is TEST-NET-3: an address in it classifies as PUBLIC, and
// the test's dialer sends it to the local test server.
var publicTestPrefix = netip.MustParsePrefix("203.0.113.0/24")

// publicNamesDialer resolves each name of answers to its address, and dials
// every public test address at serverAddr, so a page that the local server
// serves under such a name reads as a public origin. A test changes an
// answer with set.
type publicNamesDialer struct {
	mu      sync.Mutex
	answers map[string]netip.Addr
}

func (d *publicNamesDialer) set(host string, addr netip.Addr) {
	d.mu.Lock()
	d.answers[host] = addr
	d.mu.Unlock()
}

func (d *publicNamesDialer) dialer(serverAddr string) *browser.EgressDialer {
	return &browser.EgressDialer{
		LookupNetIP: func(_ context.Context, _, host string) ([]netip.Addr, error) {
			d.mu.Lock()
			defer d.mu.Unlock()
			addr, ok := d.answers[host]
			if !ok {
				return nil, errors.New("no such host")
			}
			return []netip.Addr{addr}, nil
		},
		DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
			if host, _, err := net.SplitHostPort(address); err == nil {
				if addr, err := netip.ParseAddr(host); err == nil && publicTestPrefix.Contains(addr) {
					address = serverAddr
				}
			}
			var dialer net.Dialer
			return dialer.DialContext(ctx, network, address)
		},
	}
}

func clickRequest(ref string) *leapmuxv1.ActOnBrowserRequest {
	return &leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Click{Click: &leapmuxv1.BrowserPointerAction{Locator: refLocator(ref)}}}
}

// findRef returns the ref of the element with a role and an exact name, or ""
// when the page has none.
func findRef(t *testing.T, ctx context.Context, s *browser.Session, role, name string) string {
	t.Helper()
	found, _, err := s.Find(ctx, "", &leapmuxv1.BrowserFindQuery{Text: name, Role: role})
	require.NoError(t, err)
	for _, e := range found.GetElements() {
		if e.GetName() == name {
			return e.GetRef()
		}
	}
	return ""
}

func TestTrustOnARealPage(t *testing.T) {
	t.Parallel()
	srv := servePages(t, map[string]string{"/": `<title>Trust</title><button onclick="this.textContent = 'Saved'">Save</button>`})
	_, port, err := net.SplitHostPort(srv.Listener.Addr().String())
	require.NoError(t, err)
	names := &publicNamesDialer{answers: map[string]netip.Addr{
		"public.test": netip.MustParseAddr("203.0.113.7"),
		"rebind.test": netip.MustParseAddr("203.0.113.8"),
	}}
	announced := make(chan *leapmuxv1.BrowserApproval, 8)
	h := newHarness(t, func(cfg *browser.ManagerConfig) {
		cfg.Dialer = names.dialer(srv.Listener.Addr().String())
		cfg.OnApproval = func(_ context.Context, tabID string, approval *leapmuxv1.BrowserApproval) {
			assert.Equal(t, "tab-trust", tabID)
			announced <- approval
		}
	})
	ctx, cancel := context.WithTimeout(t.Context(), 5*integrationTimeout)
	defer cancel()
	publicURL := "http://public.test:" + port + "/"
	s, err := h.manager.Session(ctx, browser.SessionKey{UserID: userid.MustNew("user-1"), TabID: "tab-trust", URL: publicURL, OwnerTabID: "agent-tab"})
	require.NoError(t, err)
	require.NoError(t, s.EnsureOpen(ctx))
	agent := browser.Actor{AgentTabID: "agent-tab"}

	// goTo loads a fresh copy of the page and returns the ref of its button.
	goTo := func(url string) string {
		t.Helper()
		_, err := s.Act(ctx, agent, &leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_NavigateUrl{NavigateUrl: url}}, browser.ActionOptions{})
		require.NoError(t, err, "an agent's navigation to %s is never gated", url)
		var ref string
		eventually(t, "the button of "+url, func() bool {
			ref = findRef(t, ctx, s, "button", "Save")
			return ref != ""
		})
		return ref
	}
	nextApproval := func() *leapmuxv1.BrowserApproval {
		t.Helper()
		select {
		case approval := <-announced:
			return approval
		case <-time.After(integrationTimeout):
			t.Fatal("no approval was announced")
			return nil
		}
	}
	clickAsync := func(ref string) <-chan error {
		done := make(chan error, 1)
		go func() {
			_, err := s.Act(ctx, agent, clickRequest(ref), browser.ActionOptions{})
			done <- err
		}()
		return done
	}
	saved := func() bool { return findRef(t, ctx, s, "button", "Saved") != "" }

	t.Run("a public origin waits for the user's approval", func(t *testing.T) {
		ref := goTo(publicURL)
		done := clickAsync(ref)
		approval := nextApproval()
		assert.Equal(t, leapmuxv1.BrowserApprovalKind_BROWSER_APPROVAL_KIND_ORIGIN_WRITE, approval.GetKind())
		assert.Equal(t, "http://public.test:"+port, approval.GetOrigin())
		assert.Equal(t, `click button "Save"`, approval.GetSummary())
		assert.Equal(t, "agent-tab", approval.GetAgentId())
		assert.False(t, saved(), "nothing ran before the answer")
		require.NoError(t, s.AnswerApproval(approval.GetApprovalId(), leapmuxv1.BrowserApprovalDecision_BROWSER_APPROVAL_DECISION_ALLOW_ONCE))
		require.NoError(t, <-done)
		eventually(t, "the approved click", saved)
	})
	t.Run("a loopback literal and localhost are app origins", func(t *testing.T) {
		for _, url := range []string{"http://127.0.0.1:" + port + "/", "http://localhost:" + port + "/"} {
			_, err := s.Act(ctx, agent, clickRequest(goTo(url)), browser.ActionOptions{})
			require.NoError(t, err, url)
			eventually(t, "the click on "+url, saved)
		}
		assert.Empty(t, announced, "an app origin asks nobody")
	})
	t.Run("a rebound host stays read-only", func(t *testing.T) {
		ref := goTo("http://rebind.test:" + port + "/")
		names.set("rebind.test", netip.MustParseAddr("127.0.0.1"))
		_, err := s.Proxy().Dial(ctx, "rebind.test", mustPort(t, port))
		var refused *browser.EgressRefusedError
		require.ErrorAs(t, err, &refused, "the dial after the rebinding is refused")
		assert.Contains(t, refused.Reason, "moved from a public to a local address")

		done := clickAsync(ref)
		approval := nextApproval()
		assert.Equal(t, "http://rebind.test:"+port, approval.GetOrigin())
		require.NoError(t, s.AnswerApproval(approval.GetApprovalId(), leapmuxv1.BrowserApprovalDecision_BROWSER_APPROVAL_DECISION_DENY))
		err = <-done
		var denied *browser.RefusedError
		require.ErrorAs(t, err, &denied)
		assert.Equal(t, "the user denied this action", denied.Message)
		assert.False(t, saved())
	})
}

func mustPort(t *testing.T, port string) uint16 {
	t.Helper()
	addr, err := netip.ParseAddrPort("127.0.0.1:" + port)
	require.NoError(t, err)
	return addr.Port()
}
