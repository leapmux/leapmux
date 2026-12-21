package lifecycle

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/locallisten"
	"github.com/leapmux/leapmux/locallisten/locallistentest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Every persistence step of a shutdown starts by ShutdownDrainTimeout, and the
// service managers send SIGKILL at ShutdownTimeout. The gap is what those steps
// have, so a change to either constant must keep it at a minute or more.
func TestShutdownDrainTimeoutLeavesAMinuteBeforeTheKill(t *testing.T) {
	assert.Positive(t, ShutdownDrainTimeout, "a shutdown must have time to wait for its work")
	assert.GreaterOrEqual(t, ShutdownTimeout-ShutdownDrainTimeout, time.Minute,
		"the persistence steps must have at least one minute before SIGKILL")
}

func TestStopWaitsForStartingControlEndpoint(t *testing.T) {
	ctx := testutil.DeadlineContext(t)
	runtime, err := StartRuntime(RuntimeConfig{
		Mode: RoleWorker, DataDir: t.TempDir(), Execution: ExecutionForeground,
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = runtime.Finish(nil) })
	record := runtime.Record()
	record.ControlURL = locallistentest.UniqueListenURL(t, "lmx-delayed-control")
	require.NoError(t, WriteRuntimeRecord(runtime.Paths().RuntimeRecord, record))
	firstAttempt := make(chan error, 1)
	release := make(chan struct{})
	t.Cleanup(func() {
		select {
		case <-release:
		default:
			close(release)
		}
	})
	stopped := make(chan error, 1)
	go func() {
		first := true
		_, err := stopWithRequester(ctx, record.Mode, record.DataDir, func(ctx context.Context, record RuntimeRecord) (StopResponse, error) {
			response, err := RequestStop(ctx, record)
			if first {
				first = false
				firstAttempt <- err
				select {
				case <-release:
				case <-ctx.Done():
				}
			}
			return response, err
		})
		stopped <- err
	}()
	select {
	case err := <-firstAttempt:
		require.Error(t, err, "the initial request must reach the not-yet-published endpoint")
	case <-ctx.Done():
		t.Fatal("stop never attempted the starting control endpoint")
	}
	listener, err := locallisten.Listen(record.ControlURL)
	require.NoError(t, err)
	token, err := ReadControlToken(runtime.Paths().ControlToken)
	require.NoError(t, err)
	finished := make(chan error, 1)
	server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		var body StopRequest
		if request.Header.Get("Authorization") != "Bearer "+token || json.NewDecoder(request.Body).Decode(&body) != nil ||
			body.InstanceID != record.InstanceID || body.AttemptID != record.AttemptID {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		runtime.RequestStop()
		if err := json.NewEncoder(w).Encode(StopResponse{Accepted: true, AttemptID: record.AttemptID}); err != nil {
			t.Errorf("write stop response: %v", err)
		}
		finished <- runtime.Finish(nil)
	})}
	served := make(chan error, 1)
	go func() { served <- server.Serve(listener) }()
	t.Cleanup(func() {
		_ = server.Close()
		require.ErrorIs(t, <-served, http.ErrServerClosed)
	})
	close(release)
	select {
	case err := <-stopped:
		require.NoError(t, err)
	case <-ctx.Done():
		t.Fatal("stop did not finish after the control endpoint became ready")
	}
	select {
	case err := <-finished:
		require.NoError(t, err)
	case <-ctx.Done():
		t.Fatal("the controlled runtime did not finish")
	}
}

func TestStopAttempt(t *testing.T) {
	t.Parallel()
	ctx := testutil.DeadlineContext(t)
	first, err := StartRuntime(RuntimeConfig{Mode: RoleWorker, DataDir: t.TempDir(), Execution: ExecutionForeground})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, first.Finish(nil)) })
	record := first.Record()
	record.ControlURL = locallistentest.UniqueListenURL(t, "lmx-lost-stop")
	require.NoError(t, WriteRuntimeRecord(first.Paths().RuntimeRecord, record))
	listener, err := locallisten.Listen(record.ControlURL)
	require.NoError(t, err)
	replacement := make(chan *Runtime, 1)
	server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body StopRequest
		if json.NewDecoder(r.Body).Decode(&body) != nil || body.AttemptID != record.AttemptID {
			http.Error(w, "wrong attempt", 400)
			return
		}
		if err := first.Finish(nil); err != nil {
			t.Error(err)
			return
		}
		next, err := StartRuntime(RuntimeConfig{Mode: record.Mode, DataDir: record.DataDir, Execution: ExecutionForeground})
		if err != nil {
			t.Error(err)
			return
		}
		replacement <- next
		panic(http.ErrAbortHandler)
	})}
	served := make(chan error, 1)
	go func() { served <- server.Serve(listener) }()
	t.Cleanup(func() { _ = server.Close(); require.ErrorIs(t, <-served, http.ErrServerClosed) })
	result := make(chan error, 1)
	go func() { _, err := StopAttempt(ctx, record.Mode, record.DataDir, record.AttemptID); result <- err }()
	select {
	case next := <-replacement:
		defer func() { require.NoError(t, next.Finish(nil)) }()
		select {
		case <-next.StopSignal():
			t.Fatal("the replacement received the first attempt's stop")
		case err := <-result:
			require.ErrorContains(t, err, "attempt")
			require.False(t, next.StopRequested())
			for _, id := range []string{"", record.AttemptID} {
				_, err := StopAttempt(ctx, record.Mode, record.DataDir, id)
				require.ErrorContains(t, err, "attempt")
				require.False(t, next.StopRequested())
			}
			go func() {
				_, err := StopAttempt(ctx, record.Mode, record.DataDir, next.Record().AttemptID)
				result <- err
			}()
			select {
			case <-next.StopSignal():
			case <-ctx.Done():
				t.Fatal("the correct attempt did not receive stop")
			}
			select {
			case err := <-result:
				t.Fatalf("stop returned before release: %v", err)
			default:
			}
			require.NoError(t, next.Finish(nil))
			require.NoError(t, <-result)
			active, err := StopAttempt(ctx, record.Mode, record.DataDir, record.AttemptID)
			require.NoError(t, err)
			require.False(t, active)
		case <-ctx.Done():
			t.Fatal("stop did not refuse the replacement")
		}
	case err := <-result:
		t.Fatalf("stop did not reach the first attempt: %v", err)
	case <-ctx.Done():
		t.Fatal("missing replacement")
	}
}
