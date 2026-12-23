package modelcatalog

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/quartz"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/internal/util/testutil"
)

const (
	catalogOfDay1 = "2030-01-01T06:00:00Z"
	catalogOfDay2 = "2030-01-02T06:00:00Z"
)

// fakeServer publishes one catalog, as leapmux.dev does.
type fakeServer struct {
	*httptest.Server
	mu       sync.Mutex
	status   int
	body     []byte
	etag     string
	requests []*http.Request
}

func newFakeServer(t *testing.T) *fakeServer {
	t.Helper()
	f := &fakeServer{}
	f.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.requests = append(f.requests, r)
		if f.status != 0 {
			w.WriteHeader(f.status)
			return
		}
		w.Header().Set("ETag", f.etag)
		if f.etag != "" && r.Header.Get("If-None-Match") == f.etag {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		_, _ = w.Write(f.body)
	}))
	t.Cleanup(f.Close)
	return f
}

func (f *fakeServer) publish(t *testing.T, updatedAt string) {
	t.Helper()
	f.answer(0, catalogOf(t, updatedAt, `{"a/b":{"limits":{"context":1}}}`, `{}`), `"`+updatedAt+`"`)
}

func (f *fakeServer) answer(status int, body []byte, etag string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.status, f.body, f.etag = status, body, etag
}

func (f *fakeServer) requestCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.requests)
}

// catalogDir returns a directory that does not exist yet, as at the first start of a Worker.
func catalogDir(t *testing.T) string {
	t.Helper()
	return filepath.Join(t.TempDir(), "model-catalog")
}

func newTestService(t *testing.T, server *fakeServer, dir string) (*Service, *quartz.Mock) {
	t.Helper()
	clock := quartz.NewMock(t)
	clock.Set(time.Date(2030, 1, 1, 12, 0, 0, 0, time.UTC))
	return NewService(Config{Dir: dir, Settings: Settings{Refresh: true, URL: server.URL}, Clock: clock}), clock
}

func statusOf(s *Service) Status {
	_, status := s.Current()
	return status
}

func refresh(t *testing.T, s *Service) Status {
	t.Helper()
	status, err := s.Refresh(t.Context())
	require.NoError(t, err)
	return status
}

func TestServiceStartsWithTheEmbeddedCatalog(t *testing.T) {
	t.Parallel()

	server := newFakeServer(t)
	s, _ := newTestService(t, server, catalogDir(t))
	assert.Same(t, embeddedCatalog(), s.Catalog())
	assert.Equal(t, Status{Version: embeddedCatalog().Version(), UpdatedAt: embeddedCatalog().UpdatedAt(), RefreshEnabled: true}, statusOf(s))
	assert.Zero(t, server.requestCount())
}

func TestServiceDownloadsAndKeepsANewerCatalog(t *testing.T) {
	t.Parallel()

	server := newFakeServer(t)
	server.publish(t, catalogOfDay1)
	dir := catalogDir(t)
	s, clock := newTestService(t, server, dir)

	status := refresh(t, s)
	assert.Equal(t, "v-"+catalogOfDay1, status.Version)
	assert.Equal(t, clock.Now().UTC(), status.CheckedAt)
	assert.Empty(t, status.LastError)
	assert.Equal(t, int64(1), s.Catalog().ContextWindow("", "a/b"))
	assert.Equal(t, server.body, s.Catalog().Data())

	// The request identifies neither the Worker nor its user.
	request := server.requests[0]
	assert.Equal(t, "identity", request.Header.Get("Accept-Encoding"))
	assert.NotContains(t, request.Header, "Authorization")
	assert.NotContains(t, request.Header, "Cookie")
	assert.Empty(t, request.URL.RawQuery)

	// The next run of the Worker starts with it, and asks for a newer one only.
	next, _ := newTestService(t, server, dir)
	assert.Equal(t, "v-"+catalogOfDay1, next.Catalog().Version())
	assert.Equal(t, status.CheckedAt, statusOf(next).CheckedAt)
	refresh(t, next)
	assert.Equal(t, `"`+catalogOfDay1+`"`, server.requests[1].Header.Get("If-None-Match"))
	assert.Equal(t, "v-"+catalogOfDay1, next.Catalog().Version())
}

func TestServiceChecksAgainOnlyAfterTheCooldown(t *testing.T) {
	t.Parallel()

	server := newFakeServer(t)
	server.publish(t, catalogOfDay1)
	s, clock := newTestService(t, server, catalogDir(t))
	checkedAt := clock.Now()
	assert.Equal(t, checkedAt.Add(ForceCooldown), refresh(t, s).RetryAt)

	server.publish(t, catalogOfDay2)
	clock.Set(checkedAt.Add(ForceCooldown - time.Millisecond))
	assert.Equal(t, "v-"+catalogOfDay1, refresh(t, s).Version)
	assert.Equal(t, 1, server.requestCount())

	clock.Set(checkedAt.Add(ForceCooldown))
	assert.Zero(t, statusOf(s).RetryAt)
	assert.Equal(t, "v-"+catalogOfDay2, refresh(t, s).Version)
	assert.Equal(t, 2, server.requestCount())
}

func TestServiceKeepsItsCatalogWhenACheckFails(t *testing.T) {
	t.Parallel()

	server := newFakeServer(t)
	server.publish(t, catalogOfDay1)
	dir := catalogDir(t)
	s, clock := newTestService(t, server, dir)
	checkedAt := refresh(t, s).CheckedAt

	for name, tc := range map[string]struct {
		status int
		body   []byte
		want   string
	}{
		"an error of the server": {http.StatusBadGateway, nil, "502 Bad Gateway"},
		"a page":                 {0, []byte("<html>"), "unpack the model catalog"},
		"a later schema":         {0, compress(t, `{"schemaVersion":2,"version":"v","updatedAt":"`+catalogOfDay2+`","models":{"a/b":{}}}`), "schema version 2"},
		"a file that is too big": {0, make([]byte, maxCompressedBytes+1), "larger than 16 MB"},
	} {
		server.answer(tc.status, tc.body, "")
		clock.Advance(ForceCooldown)
		status := refresh(t, s)
		assert.Contains(t, status.LastError, tc.want, name)
		assert.Equal(t, "v-"+catalogOfDay1, status.Version, name)
		assert.Equal(t, checkedAt, status.CheckedAt, name)
		assert.False(t, status.RetryAt.IsZero(), name)
	}
	next, _ := newTestService(t, server, dir)
	assert.Equal(t, "v-"+catalogOfDay1, next.Catalog().Version(), "a failed check stores nothing")

	server.publish(t, catalogOfDay2)
	clock.Advance(ForceCooldown)
	status := refresh(t, s)
	assert.Empty(t, status.LastError)
	assert.Equal(t, "v-"+catalogOfDay2, status.Version)
}

func TestServiceIgnoresAnOlderCatalog(t *testing.T) {
	t.Parallel()

	server := newFakeServer(t)
	server.publish(t, "2020-01-01T06:00:00Z")
	dir := catalogDir(t)
	s, _ := newTestService(t, server, dir)
	status := refresh(t, s)
	assert.Equal(t, embeddedCatalog().Version(), status.Version)
	assert.Empty(t, status.LastError)

	// The next run still prefers the embedded one, and remembers the check.
	next, _ := newTestService(t, server, dir)
	assert.Same(t, embeddedCatalog(), next.Catalog())
	assert.Equal(t, status.CheckedAt, statusOf(next).CheckedAt)
}

func TestServiceRecoversFromABrokenDirectory(t *testing.T) {
	t.Parallel()

	server := newFakeServer(t)
	server.publish(t, catalogOfDay1)
	for name, breakDirectory := range map[string]func(dir string){
		"a broken catalog": func(dir string) {
			require.NoError(t, os.WriteFile(filepath.Join(dir, catalogFile), []byte("broken"), 0o600))
		},
		"a missing catalog": func(dir string) { require.NoError(t, os.Remove(filepath.Join(dir, catalogFile))) },
		"a broken state": func(dir string) {
			require.NoError(t, os.WriteFile(filepath.Join(dir, stateFile), []byte("broken"), 0o600))
		},
		"a missing state": func(dir string) { require.NoError(t, os.Remove(filepath.Join(dir, stateFile))) },
	} {
		dir := catalogDir(t)
		first, _ := newTestService(t, server, dir)
		refresh(t, first)
		breakDirectory(dir)

		s, _ := newTestService(t, server, dir)
		assert.Same(t, embeddedCatalog(), s.Catalog(), name)
		assert.Zero(t, statusOf(s).CheckedAt, name)
		// The ETag of the lost file must not make the server answer that nothing changed.
		assert.Equal(t, "v-"+catalogOfDay1, refresh(t, s).Version, name)
	}
}

func TestServiceForgetsTheStateOfAnotherServer(t *testing.T) {
	t.Parallel()

	first, second := newFakeServer(t), newFakeServer(t)
	first.publish(t, catalogOfDay1)
	second.publish(t, catalogOfDay2)
	dir := catalogDir(t)
	s, _ := newTestService(t, first, dir)
	refresh(t, s)

	moved, _ := newTestService(t, second, dir)
	assert.Equal(t, "v-"+catalogOfDay1, moved.Catalog().Version(), "the catalog of the first server is still good")
	assert.Zero(t, statusOf(moved).CheckedAt)
	assert.Equal(t, "v-"+catalogOfDay2, refresh(t, moved).Version)
	assert.Empty(t, second.requests[0].Header.Get("If-None-Match"))
}

func TestServiceNeverContactsTheServerWithoutPermission(t *testing.T) {
	t.Parallel()

	server := newFakeServer(t)
	server.publish(t, catalogOfDay1)
	s := NewService(Config{Dir: catalogDir(t), Settings: Settings{URL: server.URL}})
	assert.Equal(t, Status{Version: embeddedCatalog().Version(), UpdatedAt: embeddedCatalog().UpdatedAt()}, refresh(t, s))
	select {
	case <-s.Start(t.Context()):
	case <-t.Context().Done():
		t.Fatal("the loop of a Service without permission did not stop")
	}
	assert.Zero(t, server.requestCount())
}

func TestServiceSharesOneCheck(t *testing.T) {
	t.Parallel()

	started, release := make(chan struct{}), make(chan struct{})
	body := catalogOf(t, catalogOfDay1, `{"a/b":{}}`, `{}`)
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if requests.Add(1) == 1 {
			close(started)
			<-release
		}
		_, _ = w.Write(body)
	}))
	t.Cleanup(server.Close)
	s := NewService(Config{Dir: catalogDir(t), Settings: Settings{Refresh: true, URL: server.URL}, Clock: quartz.NewMock(t)})

	versions := make(chan string, 2)
	check := func() {
		status, err := s.Refresh(t.Context())
		assert.NoError(t, err)
		versions <- status.Version
	}
	go check()
	<-started
	// A caller that leaves does not wait for the check of another one.
	left, cancel := context.WithCancel(t.Context())
	cancel()
	_, err := s.Refresh(left)
	assert.ErrorIs(t, err, context.Canceled)
	go check()
	close(release)
	assert.Equal(t, "v-"+catalogOfDay1, <-versions)
	assert.Equal(t, "v-"+catalogOfDay1, <-versions)
	assert.Equal(t, int32(1), requests.Load())
}

func TestServiceForgetsACheckWhoseCallerLeft(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(t.Context())
	body := catalogOf(t, catalogOfDay1, `{"a/b":{}}`, `{}`)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if ctx.Err() == nil {
			cancel()
			<-r.Context().Done()
			return
		}
		_, _ = w.Write(body)
	}))
	t.Cleanup(server.Close)
	s := NewService(Config{Dir: catalogDir(t), Settings: Settings{Refresh: true, URL: server.URL}, Clock: quartz.NewMock(t)})
	_, err := s.Refresh(ctx)
	require.ErrorIs(t, err, context.Canceled)
	assert.Empty(t, statusOf(s).LastError)
	assert.Zero(t, statusOf(s).RetryAt)
	assert.Equal(t, "v-"+catalogOfDay1, refresh(t, s).Version)
}

func TestServiceChecksOnceADay(t *testing.T) {
	t.Parallel()

	server := newFakeServer(t)
	server.publish(t, catalogOfDay1)
	s, clock := newTestService(t, server, catalogDir(t))
	start := clock.Now()
	assert.True(t, s.due(), "a new Worker has never checked")
	refresh(t, s)

	for after, want := range map[time.Duration]bool{
		0:                             false,
		RefreshInterval - time.Second: false,
		RefreshInterval:               true,
		-time.Hour:                    true, // The clock was set back.
	} {
		clock.Set(start.Add(after))
		assert.Equal(t, want, s.due(), after)
	}

	// After a failure, the next check comes sooner.
	clock.Set(start.Add(RefreshInterval))
	server.answer(http.StatusBadGateway, nil, "")
	refresh(t, s)
	assert.False(t, s.due())
	clock.Advance(RetryInterval)
	assert.True(t, s.due())
}

func TestSettingsValidate(t *testing.T) {
	t.Parallel()

	assert.NoError(t, DefaultSettings().Validate())
	assert.NoError(t, Settings{Refresh: true, URL: "http://127.0.0.1:8080/catalog.gz"}.Validate())
	assert.NoError(t, Settings{URL: "unused"}.Validate(), "a Worker that never downloads needs no address")
	for _, invalid := range []string{"", "leapmux.dev/catalog", "file:///etc/passwd", "https://", "ftp://host/file", "http://a b"} {
		assert.ErrorContains(t, Settings{Refresh: true, URL: invalid}.Validate(), "model_catalog_url", invalid)
	}
}

func TestServiceChecksByItselfAfterItRanForAWhile(t *testing.T) {
	t.Parallel()

	server := newFakeServer(t)
	server.publish(t, catalogOfDay1)
	s, clock := newTestService(t, server, catalogDir(t))
	// The race detector makes the first load slow, so it must not count against the wait below.
	s.Catalog()
	tickers, jitters := clock.Trap().NewTicker(), clock.Trap().NewTimer()
	defer tickers.Close()
	defer jitters.Close()
	ctx, stop := context.WithCancel(t.Context())
	stopped := s.Start(ctx)
	assert.Equal(t, pollInterval, testutil.WaitForTimer(t, t.Context(), tickers))
	assert.Zero(t, server.requestCount(), "a new Worker contacts no server at once")

	poll := func() {
		clock.Advance(pollInterval - clock.Now().Sub(clock.Now().Truncate(pollInterval))).MustWait(t.Context())
		clock.Advance(testutil.WaitForTimer(t, t.Context(), jitters)).MustWait(t.Context())
	}
	poll()
	require.Eventually(t, func() bool { return statusOf(s).Version == "v-"+catalogOfDay1 }, 10*time.Second, time.Millisecond)
	poll()
	stop()
	<-stopped
	assert.Equal(t, 1, server.requestCount(), "the second poll finds a fresh catalog")
}
