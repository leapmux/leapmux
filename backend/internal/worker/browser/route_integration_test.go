package browser_test

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/browser"
)

// loopbackRoute stands in for a network Worker: it dials every destination at
// serverAddr, the test's loopback server, and states LOCAL, as a network
// Worker states its own loopback.
type loopbackRoute struct {
	serverAddr string

	mu    sync.Mutex
	hosts map[string]bool

	done chan struct{}
	once sync.Once
}

func (r *loopbackRoute) Dial(ctx context.Context, host string, _ uint16, _ browser.EgressPin) (net.Conn, browser.EgressPin, error) {
	r.mu.Lock()
	r.hosts[host] = true
	r.mu.Unlock()
	var dialer net.Dialer
	conn, err := dialer.DialContext(ctx, "tcp", r.serverAddr)
	if err != nil {
		return nil, browser.EgressPin{}, err
	}
	return conn, browser.EgressPin{
		Class:           browser.ClassLocal,
		LoopbackAddress: conn.RemoteAddr().(*net.TCPAddr).AddrPort().Addr(),
	}, nil
}

func (r *loopbackRoute) Done() <-chan struct{} { return r.done }

func (r *loopbackRoute) Close() { r.once.Do(func() { close(r.done) }) }

func (r *loopbackRoute) dialed(host string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.hosts[host]
}

// Every request of a routed page passes through its route: the page itself, a
// cross-site iframe, a dedicated worker, and a service worker. None leaves
// from the session's own Worker.
func TestRoutedSessionLoadsEveryKindOfRequestThroughItsRoute(t *testing.T) {
	t.Parallel()
	srv := servePagesOnPort(t, func(port string) map[string]string {
		return map[string]string{
			"/": `<title>route-start</title>
<body>
<script>
const results = {};
function done(kind, value) {
  results[kind] = value;
  if (results.frame && results.worker && results.sw)
    document.title = 'route:' + results.frame + ',' + results.worker + ',' + results.sw;
  else
    document.title = 'route-progress:' + JSON.stringify(results);
}
const frame = document.createElement('iframe');
window.addEventListener('message', (e) => {
  if (e.source === frame.contentWindow) done('frame', e.data);
});
frame.src = 'http://localhost:` + port + `/child';
document.body.append(frame);
const worker = new Worker('/worker.js');
worker.onmessage = (e) => done('worker', e.data);
worker.onerror = (e) => { document.title = 'route-error:worker: ' + e.message; };
navigator.serviceWorker.register('/sw.js')
  .then(() => navigator.serviceWorker.ready)
  .then(({ active }) => {
    const channel = new MessageChannel();
    channel.port1.onmessage = (e) => {
      channel.port1.close();
      done('sw', e.data);
    };
    active.postMessage('fetch', [channel.port2]);
  })
  .catch((e) => { document.title = 'route-error:' + e; });
</script>`,
			"/child":     `<script>fetch('/data.txt').then((r) => r.text()).then((t) => parent.postMessage('frame-' + t, '*'));</script>`,
			"/worker.js": `fetch('/data.txt').then((r) => r.text()).then((t) => postMessage('worker-' + t));`,
			"/sw.js": `self.addEventListener('install', () => self.skipWaiting());
self.addEventListener('message', (e) => {
  e.waitUntil(fetch('/data.txt')
    .then((r) => r.text())
    .then((text) => e.ports[0].postMessage('sw-' + text))
    .catch((err) => e.ports[0].postMessage('error: ' + err)));
});`,
			"/data.txt": `payload`,
		}
	})
	serverAddr := strings.TrimPrefix(srv.URL, "http://")

	route := &loopbackRoute{serverAddr: serverAddr, hosts: map[string]bool{}, done: make(chan struct{})}
	var opens, localDials atomic.Int32
	h := newHarness(t, func(cfg *browser.ManagerConfig) {
		cfg.OpenRoute = func(_ context.Context, _ userid.UserID, networkWorkerID string) (browser.Route, error) {
			opens.Add(1)
			assert.Equal(t, "worker-net", networkWorkerID)
			return route, nil
		}
		cfg.Dialer = &browser.EgressDialer{
			LookupNetIP: func(context.Context, string, string) ([]netip.Addr, error) {
				localDials.Add(1)
				return nil, errors.New("a routed session resolved a name on its own Worker")
			},
			DialContext: func(context.Context, string, string) (net.Conn, error) {
				localDials.Add(1)
				return nil, errors.New("a routed session dialed from its own Worker")
			},
		}
	})
	s, err := h.manager.Session(t.Context(), browser.SessionKey{
		UserID: userid.MustNew("user-1"), TabID: "tab-route", URL: srv.URL + "/", NetworkWorkerID: "worker-net",
	})
	require.NoError(t, err)
	ctx, cancel := context.WithTimeout(t.Context(), integrationTimeout)
	defer cancel()
	require.NoError(t, s.EnsureOpen(ctx))

	// The page sets its title after the workers finish. Chromium can finish
	// the load and report the target's title before those responses arrive.
	eventually(t, "every request of the page", func() bool {
		title := evalJSONOn(t, ctx, s, "document.title")
		if strings.HasPrefix(title, `"route-error:`) {
			t.Fatalf("a routed request failed: %s", title)
		}
		return title == `"route:frame-payload,worker-payload,sw-payload"`
	})
	assert.True(t, route.dialed("127.0.0.1"), "the page and its workers came through the route")
	assert.Equal(t, "127.0.0.1", activePage(s.State()).GetLoopbackAddress())
	assert.True(t, route.dialed("localhost"), "the cross-site iframe came through the route")
	assert.Equal(t, int32(1), opens.Load())
	assert.Zero(t, localDials.Load(), "no request left from the session's own Worker")

	h.manager.CloseSession(userid.MustNew("user-1"), "tab-route")
	select {
	case <-route.Done():
	case <-time.After(integrationTimeout):
		t.Fatal("the session's close did not close its route")
	}
}
