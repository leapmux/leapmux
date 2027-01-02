package computer

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	computeripcv1 "github.com/leapmux/leapmux/generated/proto/leapmux/computer_ipc/v1"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/locallisten/locallistentest"
)

// codecServer serves a library that has the pin.
type codecServer struct {
	pin    BinaryPin
	client *http.Client
	hits   atomic.Int32
	// hold, when it is set, delays each reply until the channel closes.
	hold chan struct{}
}

func newCodecServer(t *testing.T) *codecServer {
	t.Helper()
	library := []byte("fake-linux-library")
	sum := sha256.Sum256(library)
	s := &codecServer{}
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.hits.Add(1)
		if s.hold != nil {
			select {
			case <-s.hold:
			case <-r.Context().Done():
				return
			}
		}
		_, _ = w.Write(library)
	}))
	t.Cleanup(server.Close)
	s.client = server.Client()
	s.pin = BinaryPin{Name: "libopenh264.so", Version: "test", URL: server.URL + "/libopenh264.so", Size: int64(len(library)), SHA256: hex.EncodeToString(sum[:])}
	return s
}

func (s *codecServer) config(dir string) ManagerConfig {
	return ManagerConfig{OpenH264InstallDir: dir, OpenH264Pin: &s.pin, OpenH264HTTPClient: s.client, OpenH264TargetOS: "linux"}
}

func withoutEncoder() testHello {
	return testHello{&leapmuxv1.ComputerAvailability{Os: "linux"}}
}

func allowCodec(t *testing.T, m *Manager, allow bool) *leapmuxv1.ComputerAvailability {
	t.Helper()
	available, err := m.SetRemotePolicy(t.Context(), "viewer", &leapmuxv1.SetComputerPolicyRequest{PolicyMode: policyControl, AllowOpenh264Download: &allow})
	require.NoError(t, err)
	assert.Equal(t, allow, available.GetOpenh264DownloadAllowed())
	return available
}

func diagnostics(t *testing.T, m *Manager) string {
	t.Helper()
	return strings.Join(m.Availability(t.Context()).GetDiagnostics(), "\n")
}

func codecPath(m *Manager) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.openH264.path
}

func awaitCodec(t *testing.T, m *Manager, c *testCompanion) string {
	t.Helper()
	path := c.awaitRequest(t, func(e *computeripcv1.IpcEnvelope) bool { return e.GetUpdatePolicy().GetOpenh264Path() != "" }).GetUpdatePolicy().GetOpenh264Path()
	require.Eventually(t, func() bool { return codecPath(m) == path }, testWait, time.Millisecond)
	return path
}

func TestCodecDownloadNeedsConsentAndEachCompanionGetsTheLibrary(t *testing.T) {
	t.Parallel()
	server := newCodecServer(t)
	m := newTestManager(t, server.config(t.TempDir()))
	first := connectTestCompanion(t, m, withoutEncoder())
	require.Eventually(t, func() bool { return strings.Contains(diagnostics(t, m), "allow_openh264_download is disabled") }, testWait, time.Millisecond)
	assert.Zero(t, server.hits.Load())
	assert.Empty(t, codecPath(m))

	allowCodec(t, m, true)
	path := awaitCodec(t, m, first)
	content, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, "fake-linux-library", string(content))
	assert.True(t, m.Availability(t.Context()).GetOpenh264Available())
	update := first.awaitRequest(t, isPolicyUpdate).GetUpdatePolicy()
	assert.Equal(t, DefaultPanicHotkey, update.GetPanicHotkey(), "the library comes with the present policy")

	second := connectTestCompanion(t, m, withoutEncoder())
	assert.Equal(t, path, awaitCodec(t, m, second))

	allowCodec(t, m, false)
	third := connectTestCompanion(t, m, withoutEncoder())
	settle(t, m)
	assert.False(t, m.Availability(t.Context()).GetOpenh264Available(), "the new connection got no library")
	assert.Empty(t, third.requestsWhere(isPolicyUpdate))
	assert.EqualValues(t, 1, server.hits.Load())
}

func TestCodecDownloadDelaysNoPolicyAndStartsOnce(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		allow func(*testing.T, *Manager)
	}{
		{"consent of the settings page", func(t *testing.T, m *Manager) { allowCodec(t, m, true) }},
		{"consent of the enable command", func(t *testing.T, m *Manager) {
			// `leapmux daemon worker computer enable` writes the row and sends a reload.
			current := m.currentPolicy()
			current.allowOpenH264Download = true
			storePolicy(t, m, current)
			_, _, err := m.ReloadPolicy(t.Context())
			require.NoError(t, err)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			server := newCodecServer(t)
			server.hold = make(chan struct{})
			cfg := server.config(t.TempDir())
			cfg.Queries = openTestQueries(t)
			m := newTestManager(t, cfg)
			c := connectTestCompanion(t, m, withoutEncoder())
			openTestSession(t, m, "tab", "agent")

			allowed := inBackground(func() struct{} { tc.allow(t, m); tc.allow(t, m); return struct{}{} })
			await(t, allowed)
			require.Eventually(t, func() bool { return server.hits.Load() == 1 }, testWait, time.Millisecond)
			writeLocalPolicy(t, m, policyControl)
			_, _, err := m.ReloadPolicy(t.Context())
			require.NoError(t, err)

			close(server.hold)
			awaitCodec(t, m, c)
			assert.EqualValues(t, 1, server.hits.Load())
			assert.Equal(t, statusActive, m.SessionState("tab").GetStatus(), "the sessions continue without a restart of the companion")
			require.Eventually(t, func() bool { return strings.Count(auditDetails(t, m), "Installed the OpenH264 video encoder") == 1 }, testWait, time.Millisecond)
		})
	}
}

func TestCodecIsNotDownloadedForACompanionThatDoesNotNeedIt(t *testing.T) {
	t.Parallel()
	server := newCodecServer(t)
	m := newTestManager(t, server.config(t.TempDir()))
	allowCodec(t, m, true)
	await(t, idleCodecInstall(m))
	assert.Zero(t, server.hits.Load(), "nobody knows the encoders of the host without a companion")
	for _, available := range []*leapmuxv1.ComputerAvailability{
		{Os: "linux", HwEncoders: []string{"vaapi-h264"}},
		{Os: "linux", Openh264Available: true},
		{Os: "darwin"},
	} {
		connectTestCompanion(t, m, testHello{available})
		m.ensureOpenH264()
		await(t, idleCodecInstall(m))
	}
	assert.Zero(t, server.hits.Load())
}

// idleCodecInstall closes the channel when no goroutine installs the library.
func idleCodecInstall(m *Manager) <-chan struct{} {
	idle := make(chan struct{})
	go func() {
		defer close(idle)
		for {
			m.mu.Lock()
			running := m.openH264.running
			m.mu.Unlock()
			if !running {
				return
			}
			time.Sleep(time.Millisecond)
		}
	}()
	return idle
}

func TestWorkerRestartUsesTheInstalledCodecFromTheFirstStart(t *testing.T) {
	t.Parallel()
	server := newCodecServer(t)
	dir := t.TempDir()
	queries := openTestQueries(t)
	run := func() (*Manager, chan CompanionLaunchSpec) {
		launches := make(chan CompanionLaunchSpec, 8)
		cfg := server.config(dir)
		cfg.Queries = queries
		cfg.SocketURL = locallistentest.UniqueListenURL(t, "comp-codec")
		cfg.CompanionLauncher = func(_ context.Context, spec CompanionLaunchSpec) (CompanionProcess, error) {
			launches <- spec
			return newFakeSupervisedProc(), nil
		}
		m, err := startManager(cfg)
		require.NoError(t, err)
		t.Cleanup(func() { shutDown(m) })
		err = setLocalPolicy(t, m, policyControl)
		require.NoError(t, err)
		return m, launches
	}

	first, launches := run()
	assert.Empty(t, await(t, launches).OpenH264Path)
	c := connectTestCompanion(t, first, withoutEncoder())
	allowCodec(t, first, true)
	path := awaitCodec(t, first, c)
	assert.Empty(t, launches, "the running companion gets the library without a restart")
	shutDown(first)

	second, launches := run()
	assert.Equal(t, path, await(t, launches).OpenH264Path)
	connectTestCompanion(t, second, testHello{&leapmuxv1.ComputerAvailability{Os: "linux", Openh264Available: true}})
	openTestSession(t, second, "tab", "agent")
	await(t, idleCodecInstall(second))
	settle(t, second)
	assert.Empty(t, launches)
	assert.Equal(t, statusActive, second.SessionState("tab").GetStatus())
	assert.EqualValues(t, 1, server.hits.Load())
	assert.Equal(t, 1, strings.Count(auditDetails(t, second), "Installed the OpenH264 video encoder"), "only the download installs something")
}

func TestEachPinnedCodecHasItsOwnDirectory(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	install := func(server *codecServer) string {
		t.Helper()
		m := newTestManager(t, server.config(dir))
		c := connectTestCompanion(t, m, withoutEncoder())
		allowCodec(t, m, true)
		path := awaitCodec(t, m, c)
		assert.EqualValues(t, 1, server.hits.Load())
		return path
	}
	present, next := newCodecServer(t), newCodecServer(t)
	next.pin.Version = "test-2"
	path := install(present)
	assert.Equal(t, filepath.Join(dir, "test-"+present.pin.SHA256[:12], "libopenh264.so"), path)
	assert.Equal(t, filepath.Join(dir, "test-2-"+next.pin.SHA256[:12], "libopenh264.so"), install(next))
	assert.FileExists(t, path, "a Worker of the other version can still use it")
	entries, err := os.ReadDir(filepath.Dir(path))
	require.NoError(t, err)
	assert.Len(t, entries, 2, "the library and the lock file")
}

func TestIsInstalledLibraryFileAcceptsNonEmptySharedLibraryOnEveryOS(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	lib := filepath.Join(dir, "libopenh264.so")
	empty := filepath.Join(dir, "empty.so")
	require.NoError(t, os.WriteFile(lib, []byte("elf"), 0o600))
	require.NoError(t, os.WriteFile(empty, nil, 0o600))

	assert.True(t, isInstalledLibraryFile(lib))
	assert.False(t, isInstalledLibraryFile(empty))
	assert.False(t, isInstalledLibraryFile(dir))
	assert.False(t, isInstalledLibraryFile(filepath.Join(dir, "missing.so")))
}
