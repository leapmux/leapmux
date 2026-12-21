package lifecycle

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/leapmux/leapmux/lifecycle/lifecycletest"
	"github.com/leapmux/leapmux/locallisten"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestControlRejectsInvalidEnvelopesBeforeShutdown(t *testing.T) {
	const body = `{"instance_id":"instance","attempt_id":"attempt"}`
	for _, test := range []struct {
		name, method, path, authorization, body string

		code int
	}{
		{"oversized trailing whitespace", http.MethodPost, controlStopPath, "Bearer secret", body + strings.Repeat(" ", controlMaxBody), http.StatusBadRequest},
		{"second JSON value", http.MethodPost, controlStopPath, "Bearer secret", body + `{}`, http.StatusBadRequest},
		{"trailing non-JSON data", http.MethodPost, controlStopPath, "Bearer secret", body + "x", http.StatusBadRequest},
		{"stop GET", http.MethodGet, controlStopPath, "Bearer secret", body, http.StatusMethodNotAllowed},
		{"status POST", http.MethodPost, controlStatusPath, "Bearer secret", "", http.StatusMethodNotAllowed},
		{"bare token", http.MethodPost, controlStopPath, "secret", body, http.StatusUnauthorized},
		{"extra bearer value", http.MethodPost, controlStopPath, "Bearer secret extra", body, http.StatusUnauthorized},
	} {
		t.Run(test.name, func(t *testing.T) {
			reporter := &stopCountingReporter{}
			server := &controlServer{reporter: reporter, token: "secret", liveID: RuntimeRecord{InstanceID: "instance", AttemptID: "attempt"}}
			request := httptest.NewRequest(test.method, test.path, strings.NewReader(test.body))
			request.Header.Set("Authorization", test.authorization)
			response := httptest.NewRecorder()
			if test.path == controlStopPath {
				server.handleStop(response, request)
			} else {
				server.handleStatus(response, request)
			}
			assert.Equal(t, test.code, response.Code, response.Body.String())
			assert.Zero(t, reporter.stops.Load())
		})
	}
}

// stopCountingReporter counts the shutdown calls a stop request causes;
// every refusal in this file must leave it at zero.
type stopCountingReporter struct {
	runtime *Runtime
	stops   atomic.Int32
}

func (s *stopCountingReporter) Status() Status {
	if s.runtime == nil {
		return Status{}
	}
	return s.runtime.Status()
}

func (s *stopCountingReporter) RequestStop() {
	s.stops.Add(1)
	if s.runtime != nil {
		s.runtime.RequestStop()
	}
}

// The endpoint authenticates every request, limits every body, and
// matches the stop request's instance and attempt identities against
// the live runtime before any shutdown call happens. A stale client --
// one that inspected an earlier attempt -- is refused with zero
// shutdown calls.
func TestControlAuthenticationAndGeneration(t *testing.T) {
	lifecycletest.IsolateRuntimeDir(t)
	root := t.TempDir()
	r := startTestRuntime(t, RoleWorker, root)
	reporter := &stopCountingReporter{runtime: r}
	token, err := ReadControlToken(r.Paths().ControlToken)
	require.NoError(t, err)
	require.NotEmpty(t, token)
	// Swap the running server's reporter for the counting one through a
	// direct client: the served endpoint keeps its own reporter; this
	// test drives the HANDLER shapes through a second endpoint whose
	// reporter it owns.
	record := r.Record()
	record.ControlURL = ControlURL(InstanceID(hashID(record.InstanceID, "test-auth")))
	require.NotEqual(t, r.Record().ControlURL, record.ControlURL)
	server, err := serveControl(record, token, reporter)
	require.NoError(t, err)
	t.Cleanup(func() { _ = server.Close() })

	client, err := newControlClient(record.ControlURL, token)
	require.NoError(t, err)
	ctx := context.Background()

	t.Run("a missing bearer is refused", func(t *testing.T) {
		unauthenticated, err := newControlClient(record.ControlURL, "")
		require.NoError(t, err)
		unauthenticated.token = ""
		_, err = unauthenticated.Status(ctx)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "401")
	})

	t.Run("a wrong bearer is refused", func(t *testing.T) {
		wrong, err := newControlClient(record.ControlURL, "wrong-token-value")
		require.NoError(t, err)
		_, err = wrong.Status(ctx)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "401")
	})

	t.Run("a stale attempt identity is refused with zero shutdown calls", func(t *testing.T) {
		_, err := client.RequestStop(ctx, StopRequest{InstanceID: record.InstanceID, AttemptID: "a9a0425886d148f68a8f94716ed47a78"})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "409")
		assert.Zero(t, reporter.stops.Load())
	})

	t.Run("a stale instance identity is refused", func(t *testing.T) {
		_, err := client.RequestStop(ctx, StopRequest{InstanceID: "0000000000000000", AttemptID: record.AttemptID})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "409")
		assert.Zero(t, reporter.stops.Load())
	})

	t.Run("an oversized body is refused", func(t *testing.T) {
		var resp StopResponse
		err := postRaw(ctx, client, strings.Repeat("x", controlMaxBody+1024), &resp)
		require.Error(t, err)
		assert.Zero(t, reporter.stops.Load())
	})

	t.Run("the live identities are accepted", func(t *testing.T) {
		resp, err := client.RequestStop(ctx, StopRequest{InstanceID: record.InstanceID, AttemptID: record.AttemptID})
		require.NoError(t, err)
		assert.True(t, resp.Accepted)
		assert.Equal(t, record.AttemptID, resp.AttemptID)
		assert.Equal(t, int32(1), reporter.stops.Load())
		assert.True(t, r.StopRequested())
	})

	t.Run("a repeated stop during the shutdown is accepted too", func(t *testing.T) {
		resp, err := client.RequestStop(ctx, StopRequest{InstanceID: record.InstanceID, AttemptID: record.AttemptID})
		require.NoError(t, err)
		assert.True(t, resp.Accepted)
		assert.Equal(t, record.AttemptID, resp.AttemptID)
		assert.Equal(t, int32(2), reporter.stops.Load())
		assert.True(t, r.StopRequested())
	})

	t.Run("status carries the model's shape", func(t *testing.T) {
		status, err := client.Status(ctx)
		require.NoError(t, err)
		assert.Equal(t, new(record.InstanceID), status.InstanceID)
		assert.Equal(t, new("worker"), status.Mode)
		assert.Equal(t, new(ExecutionForeground), status.Execution)
		assert.Equal(t, RegistrationNotApplicable, status.Registration.State)
		assert.Equal(t, ConnectionNotApplicable, status.Connection.State)
		assert.Empty(t, status.Diagnostics)
		raw, err := json.Marshal(status)
		require.NoError(t, err)
		assert.Contains(t, string(raw), `"diagnostics":[]`, "an absent diagnostic list is empty, not null")
	})
}

// postRaw posts an arbitrary body the handler must limit.
func postRaw(ctx context.Context, c *controlClient, body string, out *StopResponse) error {
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost,
		"http://leapmux.local"+controlStopPath, bytes.NewReader([]byte(body)))
	if err != nil {
		return err
	}
	httpReq.Header.Set("Authorization", "Bearer "+c.token)
	resp, err := c.http.Do(httpReq)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return &httpStatusError{code: resp.StatusCode}
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

// httpStatusError carries a refusal's status for the assertions above.
type httpStatusError struct{ code int }

func (e *httpStatusError) Error() string {
	return fmt.Sprintf("refused with HTTP %d", e.code)
}

func TestServeControl_ReportsAnOverlongSocketPath(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows uses named pipes")
	}
	lifecycletest.IsolateRuntimeDir(t)
	path := "/" + strings.Repeat("x", locallisten.MaxUnixSocketPathBytes())
	server, err := serveControl(RuntimeRecord{ControlURL: "unix:" + path}, "secret", &stopCountingReporter{})
	require.Nil(t, server)
	require.ErrorContains(t, err, "LEAPMUX_RUNTIME_DIR")
	assert.EqualError(t, err, controlSocketPathError(path).Error())
}

func TestControlReconnectEndpoint(t *testing.T) {
	lifecycletest.IsolateRuntimeDir(t)
	ctx := context.Background()

	t.Run("authenticated worker reconnect wakes signal and rejects mismatches, unauthenticated, stopping, and released lock", func(t *testing.T) {
		root := t.TempDir()
		r := startTestRuntime(t, RoleWorker, root)
		record := r.Record()
		token, err := ReadControlToken(r.Paths().ControlToken)
		require.NoError(t, err)

		// Unauthenticated POST returns 401.
		unauth, err := newControlClient(record.ControlURL, "wrong-token")
		require.NoError(t, err)
		_, err = unauth.RequestReconnect(ctx, ReconnectRequest{InstanceID: record.InstanceID, AttemptID: record.AttemptID})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "401")

		// Mismatched InstanceID / AttemptID returns 409.
		client, err := newControlClient(record.ControlURL, token)
		require.NoError(t, err)
		_, err = client.RequestReconnect(ctx, ReconnectRequest{InstanceID: record.InstanceID, AttemptID: "00000000000000000000000000000000"})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "409")
		_, err = client.RequestReconnect(ctx, ReconnectRequest{InstanceID: "wrong-instance", AttemptID: record.AttemptID})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "409")

		// Matching authenticated call succeeds and signals ReconnectSignal().
		resp, err := RequestReconnect(ctx, record)
		require.NoError(t, err)
		assert.True(t, resp.Accepted)
		assert.Equal(t, record.AttemptID, resp.AttemptID)
		select {
		case <-r.ReconnectSignal():
		default:
			t.Fatal("expected ReconnectSignal to fire")
		}

		// High-level lifecycle.ReconnectWithOptions delivers DisplayName before waking.
		var appliedName string
		r.SetDisplayNameHandler(func(_ context.Context, name string) error {
			appliedName = name
			return nil
		})
		ok, err := ReconnectWithOptions(ctx, RoleWorker, root, ReconnectOptions{DisplayName: "Renamed GPU"})
		require.NoError(t, err)
		assert.True(t, ok)
		assert.Equal(t, "Renamed GPU", appliedName)
		select {
		case <-r.ReconnectSignal():
		default:
			t.Fatal("expected ReconnectSignal to fire on lifecycle.ReconnectWithOptions")
		}

		// Stopping Worker refuses reconnect with Accepted=false / ErrInstanceStopping
		// and lifecycle.Reconnect never returns (true, nil).
		r.RequestStop()
		stopResp, err := RequestReconnect(ctx, record)
		require.ErrorIs(t, err, ErrInstanceStopping)
		assert.False(t, stopResp.Accepted)
		ok, err = Reconnect(ctx, RoleWorker, root)
		assert.False(t, ok)
		require.ErrorIs(t, err, ErrInstanceStopping)

		// Finish shutdown: stopped instance returns (false, nil).
		require.NoError(t, r.Finish(nil))
		ok, err = Reconnect(ctx, RoleWorker, root)
		require.NoError(t, err)
		assert.False(t, ok)
	})

	t.Run("instance releasing runtime.lock mid-retry returns (false, nil)", func(t *testing.T) {
		root := t.TempDir()
		r := startTestRuntime(t, RoleWorker, root)
		calls := 0
		ok, err := reconnectWithRequester(ctx, RoleWorker, root, func(_ context.Context, _ RuntimeRecord) (ReconnectResponse, error) {
			calls++
			// Release runtime lock after first retryable error.
			_ = r.Finish(nil)
			return ReconnectResponse{}, ErrUnresponsive
		})
		require.NoError(t, err)
		assert.False(t, ok)
		assert.Equal(t, 1, calls)
	})

	t.Run("non-worker role returns HTTP 501", func(t *testing.T) {
		root := t.TempDir()
		r := startTestRuntime(t, RoleHub, root)
		t.Cleanup(func() { _ = r.Finish(nil) })
		assert.Nil(t, r.ReconnectSignal())
		assert.False(t, r.RequestReconnect())

		_, err := RequestReconnect(ctx, r.Record())
		require.Error(t, err)
		assert.Contains(t, err.Error(), "501")
	})

	t.Run("contended OperationLock returns ErrOperationInUse", func(t *testing.T) {
		root := t.TempDir()
		release, err := OperationLock(root)
		require.NoError(t, err)
		defer release()

		_, err = OperationLock(root)
		require.ErrorIs(t, err, ErrOperationInUse)
	})
}

func TestWorkerLifecycleControlRefusal(t *testing.T) {
	t.Parallel()
	server := &controlServer{liveID: RuntimeRecord{Mode: RoleWorker, InstanceID: "instance", AttemptID: "attempt"}, token: "token"}
	const body = `{"instance_id":"instance","attempt_id":"attempt","worker_id":"worker","review_id":"review","action":"restart","stage_id":"","probe":true}`
	for _, tc := range []struct {
		method, token, input string
		code                 int
	}{
		{"POST", "wrong", body, 401}, {"GET", "token", body, 405}, {"POST", "token", body, 501},
		{"POST", "token", strings.Replace(body, "attempt\"", "changed\"", 1), 409},
		{"POST", "token", body + "{}", 400}, {"POST", "token", strings.Repeat("x", 4097), 400},
		{"POST", "token", strings.Replace(body, "restart", "stop", 1), 400},
		{"POST", "token", strings.Replace(body, `"probe":true`, `"probe":false,"probe":true`, 1), 400},
		{"POST", "token", strings.Replace(body, `"probe":true`, `"unexpected":true`, 1), 400},
	} {
		req := httptest.NewRequest(tc.method, workerLifecyclePath, strings.NewReader(tc.input))
		req.Header.Set("Authorization", "Bearer "+tc.token)
		w := httptest.NewRecorder()
		server.handleWorkerLifecycle(w, req)
		require.Equal(t, tc.code, w.Code)
		require.NotContains(t, w.Body.String(), "executable")
	}
}
