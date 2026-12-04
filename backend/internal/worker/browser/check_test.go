package browser

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/net/proxy"

	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/util/procutil"
)

func TestStrayTrafficReportJudgesWhatTheProxySaw(t *testing.T) {
	t.Parallel()
	const page = "localhost:4100"
	for _, tc := range []struct {
		name    string
		seen    []string
		allowed []string
		stray   []string
		err     []string
	}{
		{name: "only the page", seen: []string{page, page}},
		{
			name: "nothing at all", seen: nil,
			err: []string{"did not go through the egress proxy", page},
		},
		{
			name: "the page and the browser's own requests", seen: []string{"www.google.com:443", page, "www.google.com:443", "accounts.google.com:443"},
			stray: []string{"www.google.com:443", "accounts.google.com:443"},
			err:   []string{"www.google.com:443, accounts.google.com:443", "beside the loopback page " + page},
		},
		{
			name: "the browser's own requests without the page", seen: []string{"www.google.com:443"},
			stray: []string{"www.google.com:443"},
			err:   []string{"connected by itself to www.google.com:443"},
		},
		{
			name: "a profile's background hosts, on any port and in any case",
			seen: []string{page, "accounts.google.com:443", "WWW.Google.com:443", "clients2.google.com:80"}, allowed: ProfileBackgroundHosts,
		},
		{
			name: "a profile's own request to a host that is not allowed",
			seen: []string{page, "www.gstatic.com:443", "evil.example:443", "accounts.google.com.evil.example:443"}, allowed: ProfileBackgroundHosts,
			stray: []string{"evil.example:443", "accounts.google.com.evil.example:443"},
			err:   []string{"evil.example:443, accounts.google.com.evil.example:443"},
		},
		{
			name: "allowed hosts without the page", seen: []string{"www.gstatic.com:443"}, allowed: ProfileBackgroundHosts,
			err: []string{"did not go through the egress proxy", page},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			report := StrayTrafficReport{Page: page, Seen: tc.seen, Allowed: tc.allowed}
			assert.Equal(t, tc.stray, report.Stray())
			if len(tc.err) == 0 {
				assert.NoError(t, report.Err())
				return
			}
			require.Error(t, report.Err())
			for _, part := range tc.err {
				assert.Contains(t, report.Err().Error(), part)
			}
		})
	}
}

func TestManagerStartReportsTheVersionOfTheRunningBrowser(t *testing.T) {
	t.Parallel()
	f := newManagerFixture(t, fakeBehavior{}, nil, nil)
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	version, err := f.m.Start(ctx)
	require.NoError(t, err)
	assert.Equal(t, "FakeChrome/1.0", version, "the version comes from Browser.getVersion")
	again, err := f.m.Start(ctx)
	require.NoError(t, err)
	assert.Equal(t, version, again)
	assert.Len(t, f.runs(), 1, "a second Start reuses the running browser")
}

func TestManagerStartExplainsABrowserThatExits(t *testing.T) {
	t.Parallel()
	f := newManagerFixture(t, fakeBehavior{Mode: "exit-at-start", Stderr: "cannot open shared object file: libnss3.so"}, nil, nil)
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	_, err := f.m.Start(ctx)
	var unavailable *UnavailableError
	require.ErrorAs(t, err, &unavailable)
	assert.Contains(t, unavailable.Reason, "did not start")
	assert.Contains(t, unavailable.Reason, "libnss3.so", "the reason quotes the browser's last output")
}

func TestManagerStartAfterShutdownFails(t *testing.T) {
	t.Parallel()
	f := newManagerFixture(t, fakeBehavior{}, nil, nil)
	f.m.Shutdown(time.Second)
	_, err := f.m.Start(t.Context())
	require.ErrorIs(t, err, ErrShutdown)
	assert.Empty(t, f.runs(), "nothing starts after the shutdown began")
}

// answerStrayTrafficNavigate answers the navigate of the stray-traffic check
// as Chromium does for the loopback page: load runs first, with the URL of the
// page, and then the active page shows the check's title. The fake loads no
// page, so load stands in for what the page's load sends.
func answerStrayTrafficNavigate(f *sessionFixture, load func(page *url.URL) error) {
	f.server.hook("Page.navigate", func(params json.RawMessage) (any, error) {
		var p struct {
			URL string `json:"url"`
		}
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, err
		}
		page, err := url.Parse(p.URL)
		if err != nil {
			return nil, err
		}
		sessions := f.m.allSessions()
		if len(sessions) != 1 {
			return nil, errors.New("the check runs one session")
		}
		s := sessions[0]
		if err := load(page); err != nil {
			return nil, err
		}
		active, err := s.page("")
		if err != nil {
			return nil, err
		}
		f.server.emit("", "Target.targetInfoChanged", map[string]any{"targetInfo": map[string]any{
			"targetId": string(active.targetID), "type": "page", "title": strayTrafficTitle, "url": p.URL,
			"attached": true, "canAccessOpener": false, "browserContextId": contextOf(s),
		}})
		return map[string]any{"frameId": "frame-1", "loaderId": "loader-check"}, nil
	})
}

// The fake browser loads no page, so for a navigate it does what Chromium
// does: it connects to the page through the session's egress proxy, and
// reports the page's title. It also connects to a destination of its own,
// which the check must report.
func TestManagerCheckStrayTrafficReportsEachConnectionOfTheSession(t *testing.T) {
	t.Parallel()
	clock := testutil.NewQuartzMock(t)
	ctx := testutil.DeadlineContext(t)
	f := newSessionFixture(t, clock)
	newTimer, stopTimer := testutil.NewTimerTraps(t, clock, "stray-traffic")
	const ownRequest = "169.254.169.254:80"
	pageConnection := make(chan *bufio.Reader, 1)
	answerStrayTrafficNavigate(f, func(page *url.URL) error {
		// The fixture records the proxy that each browser context received.
		f.mu.Lock()
		proxies := slices.Clone(f.proxies)
		f.mu.Unlock()
		if len(proxies) != 1 {
			return errors.New("the check opens one browser context")
		}
		socks, err := proxy.SOCKS5("tcp", strings.TrimPrefix(proxies[0], "socks5://"), nil, proxy.Direct)
		if err != nil {
			return err
		}
		// The egress policy refuses a link-local address, so this dial
		// reaches no network; the proxy still sees it.
		if conn, err := socks.Dial("tcp", ownRequest); err == nil {
			_ = conn.Close()
		}
		conn, err := socks.Dial("tcp", page.Host)
		if err != nil {
			return err
		}
		if err := conn.Close(); err != nil {
			return err
		}

		// Keep a direct connection to this server. Another test can acquire
		// its port immediately after the check returns.
		var dialer net.Dialer
		direct, err := dialer.DialContext(ctx, "tcp", page.Host)
		if err != nil {
			return err
		}
		t.Cleanup(func() { _ = direct.Close() })
		deadline, _ := ctx.Deadline()
		if err := direct.SetDeadline(deadline); err != nil {
			return err
		}
		request := &http.Request{Method: http.MethodGet, URL: page}
		if err := request.Write(direct); err != nil {
			return err
		}
		reader := bufio.NewReader(direct)
		response, err := http.ReadResponse(reader, request)
		if err != nil {
			return err
		}
		_, readErr := io.Copy(io.Discard, response.Body)
		if err := errors.Join(readErr, response.Body.Close()); err != nil {
			return err
		}
		if response.Close {
			return errors.New("the loopback page did not keep its connection open")
		}
		pageConnection <- reader
		return nil
	})

	type outcome struct {
		report StrayTrafficReport
		err    error
	}
	done := make(chan outcome, 1)
	go func() {
		report, err := f.m.CheckStrayTraffic(ctx, StrayTrafficWindow)
		done <- outcome{report, err}
	}()
	assert.Equal(t, StrayTrafficWindow, testutil.WaitForTimer(t, ctx, newTimer), "the idle window starts after the page shows its title")
	testutil.AdvanceAndAwaitStop(t, ctx, clock, StrayTrafficWindow, stopTimer)
	var got outcome
	select {
	case got = <-done:
	case <-ctx.Done():
		t.Fatal("the check did not end after its idle window")
	}
	require.NoError(t, got.err)
	assert.True(t, strings.HasPrefix(got.report.Page, "localhost:"), got.report.Page)
	assert.Equal(t, []string{ownRequest, got.report.Page}, got.report.Seen)
	assert.Equal(t, []string{ownRequest}, got.report.Stray())
	require.ErrorContains(t, got.report.Err(), ownRequest)

	assert.Empty(t, f.m.allSessions(), "the check closes its session")
	select {
	case reader := <-pageConnection:
		_, err := reader.ReadByte()
		assert.ErrorIs(t, err, io.EOF, "the check closes the loopback page's connection")
	default:
		t.Fatal("the test did not connect directly to the loopback page")
	}
}

func TestManagerCheckStrayTrafficClosesItsSessionWhenTheContextEnds(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	navigated := make(chan struct{})
	// The page never shows its title: the check waits until its context
	// ends.
	f.server.hook("Page.navigate", func(json.RawMessage) (any, error) {
		close(navigated)
		return map[string]any{"frameId": "frame-1", "loaderId": "loader-check"}, nil
	})
	ctx, cancel := context.WithCancelCause(t.Context())
	defer cancel(nil)
	done := make(chan error, 1)
	go func() {
		_, err := f.m.CheckStrayTraffic(ctx, StrayTrafficWindow)
		done <- err
	}()
	select {
	case <-navigated:
	case <-time.After(30 * time.Second):
		t.Fatal("the check never loaded its page")
	}
	// Cancel only once the check waits for the title, so the error comes
	// from that wait and not from the navigate in flight.
	eventually(t, "the check to wait for the title", func() bool {
		for _, s := range f.m.allSessions() {
			s.mu.Lock()
			waiting := len(s.subscribers) > 0
			s.mu.Unlock()
			if waiting {
				return true
			}
		}
		return false
	})
	stop := errors.New("the operator stopped the check")
	cancel(stop)
	select {
	case err := <-done:
		require.ErrorIs(t, err, stop)
		assert.Contains(t, err.Error(), "wait for the loopback page to load")
	case <-time.After(30 * time.Second):
		t.Fatal("the check ignored the end of its context")
	}
	assert.Empty(t, f.m.allSessions(), "the check closes its session on failure too")
}

// A context that ends during the idle window ends the check with its cause,
// and the check still closes its session.
func TestManagerCheckStrayTrafficEndsWhenTheContextEndsDuringTheIdleWindow(t *testing.T) {
	t.Parallel()
	clock := testutil.NewQuartzMock(t)
	waitCtx := testutil.DeadlineContext(t)
	f := newSessionFixture(t, clock)
	newTimer := clock.Trap().NewTimer("stray-traffic")
	defer newTimer.Close()
	answerStrayTrafficNavigate(f, func(*url.URL) error { return nil })

	ctx, cancel := context.WithCancelCause(t.Context())
	defer cancel(nil)
	done := make(chan error, 1)
	go func() {
		_, err := f.m.CheckStrayTraffic(ctx, StrayTrafficWindow)
		done <- err
	}()
	assert.Equal(t, StrayTrafficWindow, testutil.WaitForTimer(t, waitCtx, newTimer), "the idle window starts after the page shows its title")
	stop := errors.New("the operator stopped the check")
	cancel(stop)
	select {
	case err := <-done:
		require.ErrorIs(t, err, stop)
		assert.Contains(t, err.Error(), "the stray-traffic check ended before its idle window")
	case <-waitCtx.Done():
		t.Fatal("the check ignored the end of its context")
	}
	assert.Empty(t, f.m.allSessions(), "the check closes its session")
}

// The profile check removes its profile when the check fails too, after its
// session stopped the profile's browser.
func TestManagerCheckProfileStrayTrafficRemovesItsProfileWhenItFails(t *testing.T) {
	t.Parallel()
	f := newManagerFixture(t, fakeBehavior{}, nil, nil)
	ctx, cancel := context.WithCancelCause(t.Context())
	defer cancel(nil)
	done := make(chan error, 1)
	go func() {
		_, err := f.m.CheckProfileStrayTraffic(ctx, StrayTrafficWindow)
		done <- err
	}()
	// The fake browser never shows the check's title, so the check waits for
	// it until its context ends.
	eventually(t, "the check to wait for the title", func() bool {
		for _, s := range f.m.allSessions() {
			s.mu.Lock()
			waiting := len(s.subscribers) > 0
			s.mu.Unlock()
			if waiting {
				return true
			}
		}
		return false
	})
	names, err := f.m.ListProfiles()
	require.NoError(t, err)
	require.Len(t, names, 1, "the check runs in a profile of its own")
	assert.True(t, strings.HasPrefix(names[0], "stray-"), names[0])
	runs := f.runs()
	require.Len(t, runs, 1, "only the profile's browser starts")
	assert.Equal(t, filepath.Join(ProfilesDir(f.dataDir), names[0]), flagValue(runs[0].Args, "user-data-dir"))

	stop := errors.New("the operator stopped the check")
	cancel(stop)
	select {
	case err := <-done:
		require.ErrorIs(t, err, stop)
	case <-time.After(30 * time.Second):
		t.Fatal("the check ignored the end of its context")
	}
	assert.Empty(t, f.m.allSessions(), "the check closes its session")
	assert.Empty(t, f.m.BrowserPIDs(), "the close stops the profile's browser")
	assert.Empty(t, mustList(t, f.m), "the check removes its profile")
	assert.NoDirExists(t, filepath.Join(ProfilesDir(f.dataDir), names[0]))
	eventually(t, "the profile's browser to exit", func() bool { return !procutil.ProcessRuns(runs[0].PID) })
}
