//go:build setup_e2e

package hermes

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/agenttest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestGatewayFixtureIsolation(t *testing.T) {
	// Registration reads the process environment, so t.Setenv precludes t.Parallel.
	ctx := t.Context()
	dir := t.TempDir()
	record := filepath.Join(dir, "called")
	t.Setenv("PATH", dir)
	t.Setenv("HERMES_CALL_RECORD", record)
	testutil.WriteExecutable(t, filepath.Join(dir, "hermes"), "#!/bin/sh\n: > \"$HERMES_CALL_RECORD\"\nexit 1\n")
	var restarts, redirects atomic.Int32
	var unavailable atomic.Bool
	var response atomic.Value
	token := strings.Repeat("a", 64)
	response.Store("REVIEWED_SYSTEMD_SHARED")
	redirectTarget := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		redirects.Add(1)
		_, _ = io.WriteString(w, "READY")
	}))
	defer redirectTarget.Close()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "Bearer "+token, r.Header.Get("Authorization"))
		assert.Equal(t, http.MethodPost, r.Method)
		assert.Zero(t, r.ContentLength)
		switch r.URL.Path {
		case "/review":
			if response.Load().(string) == "redirect" {
				http.Redirect(w, r, redirectTarget.URL, http.StatusTemporaryRedirect)
				return
			}
			if response.Load().(string) == "unavailable" {
				panic(http.ErrAbortHandler)
			}
			_, _ = io.WriteString(w, response.Load().(string))
		case "/restart":
			restarts.Add(1)
			if unavailable.Load() {
				panic(http.ErrAbortHandler)
			}
			_, _ = io.WriteString(w, "READY")
		default:
			t.Error("unexpected request")
		}
	}))
	defer server.Close()
	env := map[string]string{fixtureMarker: "1", fixtureEndpoint: server.URL, fixtureToken: token, fixtureInstance: strings.Repeat("b", 32)}
	unset := func(t *testing.T, k string) {
		t.Helper()
		t.Setenv(k, "")
		require.NoError(t, os.Unsetenv(k))
	}
	for k := range env {
		unset(t, k)
	}
	reg := Registration()
	require.IsType(t, hermesProvider{}, reg.Plugin)
	_, err := reg.SharedGateway.Review(ctx, agent.Options{})
	require.ErrorIs(t, err, agent.ErrGatewayUnsupported)
	for _, missing := range []string{"marker-only", fixtureMarker, fixtureEndpoint, fixtureToken, fixtureInstance, "malformed", "valid"} {
		t.Run(missing, func(t *testing.T) {
			for k, v := range env {
				if k != missing && (missing != "marker-only" || k == fixtureMarker) {
					t.Setenv(k, v)
				}
			}
			if missing == "malformed" {
				t.Setenv(fixtureEndpoint, "http://127.0.0.1:80/bad")
			}
			r := Registration()
			require.IsType(t, fixtureHermesProvider{}, r.Plugin)
			registry, err := agent.NewRegistry(r)
			require.NoError(t, err)
			providers, complete := registry.ListAvailable(ctx, filepath.Join(dir, "missing-shell"), false)
			assert.True(t, complete)
			sessions, err := r.Plugin.ListStoredSessions(ctx, agent.StoredSessionQuery{Getenv: func(string) string { t.Error("unexpected environment read"); return "" }})
			require.NoError(t, err)
			assert.Empty(t, sessions)
			opts := agent.Options{AgentID: "fixture", WorkingDir: "ops"}
			probe, probeErr := r.ProbeCatalog(ctx, opts, agent.NewProbeProviderServices())
			sink := agent.NewProviderServices(&agenttest.Sink{})
			review, reviewErr := r.SharedGateway.Review(ctx, opts)
			viewer, startErr := r.Start(ctx, opts, sink)
			if missing != "valid" {
				assert.Empty(t, providers)
				require.ErrorIs(t, probeErr, agent.ErrGatewayUnsupported)
				require.ErrorIs(t, startErr, agent.ErrGatewayUnsupported)
				require.ErrorIs(t, reviewErr, agent.ErrGatewayUnsupported)
				err := r.SharedGateway.Restart(ctx, opts, review, func() error {
					t.Error("an invalid fixture cannot reach admission")
					return nil
				})
				require.ErrorIs(t, err, agent.ErrGatewayUnsupported)
				assert.Zero(t, restarts.Load())
				assert.NoFileExists(t, record)
				return
			}
			require.Equal(t, []leapmuxv1.AgentProvider{r.Provider}, providers)
			require.NoError(t, probeErr)
			require.NotEmpty(t, probe.OptionGroups)
			require.NoError(t, startErr)
			defer viewer.Stop()
			binding, ok := viewer.(agent.GatewayViewer).GatewayBinding()
			require.True(t, ok)
			require.NoError(t, reviewErr)
			assert.Equal(t, review.InstanceKey, binding.InstanceID)
			assert.Equal(t, "ops", binding.ProfileID)
			opts.WorkingDir = "failed"
			_, err = r.Start(ctx, opts, sink)
			require.Error(t, err)
			admit := func() error { return nil }
			for _, changed := range []string{"REVIEWED_SYSTEMD_PRIVATE", "REVIEWED_LAUNCH_AGENT"} {
				response.Store(changed)
				assert.ErrorIs(t, r.SharedGateway.Restart(ctx, opts, review, admit), agent.ErrGatewayStale)
			}
			for _, refused := range []string{"redirect", "unavailable"} {
				response.Store(refused)
				rejected, err := r.SharedGateway.Review(ctx, opts)
				require.ErrorIs(t, err, agent.ErrGatewayUnverified)
				assert.Empty(t, rejected.InstanceKey)
				err = r.SharedGateway.Restart(ctx, opts, review, func() error {
					t.Error("an unavailable or redirected review cannot reach admission")
					return nil
				})
				require.ErrorIs(t, err, agent.ErrGatewayUnverified)
				assert.Zero(t, restarts.Load())
				assert.Zero(t, redirects.Load())
				assert.NoFileExists(t, record)
			}
			response.Store("REVIEWED_SYSTEMD_SHARED")
			assert.ErrorIs(t, r.SharedGateway.Restart(ctx, opts, review, func() error { return context.Canceled }), context.Canceled)
			assert.Zero(t, restarts.Load())
			require.NoError(t, r.SharedGateway.Restart(ctx, opts, review, admit))
			assert.EqualValues(t, 1, restarts.Load())
			unavailable.Store(true)
			require.ErrorIs(t, r.SharedGateway.Restart(ctx, opts, review, admit), agent.ErrGatewayUnconfirmed)
			assert.EqualValues(t, 2, restarts.Load(), "an unavailable controller receives one confirmation attempt")
			viewer.Stop()
			require.NoError(t, viewer.Wait())
			assert.True(t, viewer.IsStopped())
		})
	}
	assert.NoFileExists(t, record)
	assert.Zero(t, redirects.Load())
}
