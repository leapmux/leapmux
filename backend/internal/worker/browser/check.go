package browser

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/leapmux/leapmux/internal/util/userid"
)

// The checks below serve `leapmux daemon worker browser check`, which CI and
// the -browser images run, and the real-browser tests of this package. They
// start a manager's browser as a BROWSER tab does, so they report what a tab
// would meet.

// Start starts the browser when none runs, and returns the product and the
// version that the running browser reports over CDP, such as
// "Chrome/158.0.8127.107". It fails with the error that the first BROWSER tab
// would meet: an *UnavailableError, whose Reason the tab shows, when the
// browser is missing, lacks libraries, or exits before it answers.
func (m *Manager) Start(ctx context.Context) (string, error) {
	proc, err := m.process(ctx)
	if err != nil {
		return "", err
	}
	return proc.version, nil
}

// StrayTrafficWindow is how long CheckStrayTraffic idles after the page loads.
// Chromium sends its own requests, such as the preconnects of the default
// search engine, within a few seconds of a new session.
const StrayTrafficWindow = 10 * time.Second

const (
	// strayTrafficTitle is the title of the loopback page. The idle window
	// starts when the page shows it.
	strayTrafficTitle = "LeapMux stray-traffic check"
	// strayTrafficReadHeaderTimeout limits the request header of a
	// connection to the loopback page.
	strayTrafficReadHeaderTimeout = 10 * time.Second
)

// strayTrafficUser owns the session of the check. No tab or person has this
// id.
var strayTrafficUser = userid.MustNew("leapmux-stray-traffic-check")

// StrayTrafficReport is what the egress proxy of a session saw during
// CheckStrayTraffic or CheckProfileStrayTraffic.
type StrayTrafficReport struct {
	// Page is the destination of the loopback page, "localhost:<port>".
	Page string
	// Seen lists each destination that the proxy saw, as host:port, in the
	// order of the connections.
	Seen []string
	// Allowed lists the hosts that the session may reach besides the page:
	// none for a session of the shared browser, and Chromium's own background
	// hosts for a profile's session (ProfileBackgroundHosts).
	Allowed []string
}

// ProfileBackgroundHosts are the hosts that Chromium contacts by itself from
// a profile: network time (clients2.google.com), the account listing
// (accounts.google.com), the Safe Browsing keys (www.gstatic.com), and the AI
// Mode eligibility check (www.google.com), as Probe results → Launch lists
// them. A profile's process uses its default browser context, whose proxy is
// the session's, so they leave through the session's egress proxy, as a
// desktop Chrome's do.
var ProfileBackgroundHosts = []string{
	"accounts.google.com",
	"clients2.google.com",
	"www.gstatic.com",
	"www.google.com",
}

// Stray lists the destinations of Seen other than Page and the Allowed
// hosts, each once, in the order of their first connection: the connections
// that the page did not make.
func (r StrayTrafficReport) Stray() []string {
	var stray []string
	for _, dest := range r.Seen {
		if dest == r.Page || slices.Contains(stray, dest) {
			continue
		}
		if host, _, err := net.SplitHostPort(dest); err == nil && slices.Contains(r.Allowed, strings.ToLower(host)) {
			continue
		}
		stray = append(stray, dest)
	}
	return stray
}

// Err returns nil when the proxy saw the page's connections and nothing else.
// A proxy that never saw the page proves nothing, because the page's traffic
// then took another path.
func (r StrayTrafficReport) Err() error {
	if stray := r.Stray(); len(stray) > 0 {
		return fmt.Errorf("the browser connected by itself to %s, beside the loopback page %s; a Chromium update may have added a request that the launch flags must turn off",
			strings.Join(stray, ", "), r.Page)
	}
	if !slices.Contains(r.Seen, r.Page) {
		return fmt.Errorf("the loopback page %s did not go through the egress proxy of its session, so the check saw none of the browser's traffic", r.Page)
	}
	return nil
}

// CheckStrayTraffic guards Design → Egress against a Chromium update that
// adds its own requests. A fresh session loads a loopback page through its
// egress proxy, then idles for window, and the report lists each destination
// that the proxy saw. Report.Err judges the result. The session and the page's
// server end before CheckStrayTraffic returns.
func (m *Manager) CheckStrayTraffic(ctx context.Context, window time.Duration) (StrayTrafficReport, error) {
	return m.checkStrayTraffic(ctx, window, "")
}

// CheckProfileStrayTraffic is CheckStrayTraffic for the session of a new
// profile, whose process sends Chromium's own requests through the session's
// proxy: the report allows ProfileBackgroundHosts, so Report.Err fails only on
// another host. The profile's directory is removed before the check returns.
func (m *Manager) CheckProfileStrayTraffic(ctx context.Context, window time.Duration) (StrayTrafficReport, error) {
	profile := "stray-" + randomID()
	defer func() {
		if err := m.DeleteProfile(profile, func() (bool, error) { return false, nil }); err != nil {
			var notFound *NotFoundError
			if !errors.As(err, &notFound) {
				slog.Warn("browser: remove the profile of the stray-traffic check", "profile", profile, "error", err)
			}
		}
	}()
	return m.checkStrayTraffic(ctx, window, profile)
}

// checkStrayTraffic runs the check on a session of profile; empty runs it on
// a session of the shared browser.
func (m *Manager) checkStrayTraffic(ctx context.Context, window time.Duration, profile string) (StrayTrafficReport, error) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return StrayTrafficReport{}, fmt.Errorf("listen for the loopback page: %w", err)
	}
	server := &http.Server{
		Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = fmt.Fprintf(w, "<title>%s</title>", strayTrafficTitle)
		}),
		ReadHeaderTimeout: strayTrafficReadHeaderTimeout,
	}
	serveDone := make(chan struct{})
	go func() {
		defer close(serveDone)
		_ = server.Serve(listener)
	}()
	defer func() {
		_ = server.Close()
		<-serveDone
	}()
	_, port, err := net.SplitHostPort(listener.Addr().String())
	if err != nil {
		return StrayTrafficReport{}, err
	}
	// The session's context sends loopback through its proxy too
	// (proxyBypassList "<-loopback>"), so the proxy sees the page's own
	// connections under this name.
	report := StrayTrafficReport{Page: net.JoinHostPort("localhost", port)}
	if profile != "" {
		report.Allowed = ProfileBackgroundHosts
	}

	user := strayTrafficUser
	tabID := "stray-traffic-check-" + randomID()
	s, err := m.Session(ctx, SessionKey{UserID: user, TabID: tabID, URL: AboutBlank, Profile: profile})
	if err != nil {
		return StrayTrafficReport{}, err
	}
	defer m.CloseSession(user, tabID)
	if err := s.EnsureOpen(ctx); err != nil {
		return StrayTrafficReport{}, err
	}
	proxy := s.Proxy()
	if proxy == nil {
		return StrayTrafficReport{}, errors.New("the session of the stray-traffic check closed while it opened")
	}
	var mu sync.Mutex
	var seen []string
	proxy.Observe(func(host string, port uint16) {
		mu.Lock()
		seen = append(seen, net.JoinHostPort(host, strconv.FormatUint(uint64(port), 10)))
		mu.Unlock()
	})
	if err := s.Navigate(ctx, "", "http://"+report.Page+"/"); err != nil {
		return StrayTrafficReport{}, fmt.Errorf("load the loopback page: %w", err)
	}
	if err := waitForActiveTitle(ctx, s, strayTrafficTitle); err != nil {
		return StrayTrafficReport{}, err
	}
	timer := m.clock.NewTimer(window, "browser", "stray-traffic")
	defer timer.Stop("browser", "stray-traffic")
	select {
	case <-timer.C:
	case <-ctx.Done():
		return StrayTrafficReport{}, fmt.Errorf("the stray-traffic check ended before its idle window: %w", context.Cause(ctx))
	}
	mu.Lock()
	report.Seen = slices.Clone(seen)
	mu.Unlock()
	return report, nil
}

// waitForActiveTitle waits until the active page of s shows title.
func waitForActiveTitle(ctx context.Context, s *Session, title string) error {
	// Subscribe before the first read, so a change between the read and the
	// wait still wakes the wait.
	changes, unsubscribe := s.Subscribe()
	defer unsubscribe()
	for {
		state := s.State()
		for _, page := range state.GetPages() {
			if page.GetPageId() == state.GetActivePageId() && page.GetTitle() == title {
				return nil
			}
		}
		select {
		case <-changes:
		case <-ctx.Done():
			return fmt.Errorf("wait for the loopback page to load: %w", context.Cause(ctx))
		}
	}
}
